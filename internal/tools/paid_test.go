package tools

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// countingMeter records what it is told, and refuses all once refuse is set.
type countingMeter struct {
	calls  []PaidCall
	refuse error
}

func (m *countingMeter) AdmitPaid(PaidCall) error               { return m.refuse }
func (m *countingMeter) PaidDone(_ context.Context, c PaidCall) { m.calls = append(m.calls, c) }

var errCap = errors.New("cap reached")

// Every answered request to a hosted service is counted once, by what it is
// billed for, and one the service refused or a page it could not read is not.
func TestPaidRequestsAreCounted(t *testing.T) {
	const page = "https://93.184.216.34/a"
	results := map[string]string{
		"/search":     `{"results":[]}`,
		"/web/search": `{"type":"search","web":{"results":[]}}`,
		"/contents":   `{"results":[{"url":"` + page + `","text":"t"}]}`,
		"/extract":    `{"results":[{"url":"` + page + `","raw_content":"t"}]}`,
	}
	failed := map[string]string{
		"/contents": `{"results":[],"statuses":[{"status":"error","error":{"httpStatusCode":404,"tag":"x"}}]}`,
		"/extract":  `{"results":[],"failed_results":[{"error":"404 page not found"}]}`,
	}
	search := func(e func(url string) Searcher) func(context.Context, string) error {
		return func(ctx context.Context, url string) error { _, err := e(url).Search(ctx, "q"); return err }
	}
	read := func(s func(url string) Scraper) func(context.Context, string) error {
		return func(ctx context.Context, url string) error { _, err := s(url).ScrapeURL(ctx, page); return err }
	}
	for name, c := range map[string]struct {
		do     func(ctx context.Context, url string) error
		status int
		body   map[string]string
		want   []PaidCall
	}{
		"exa search":     {search(func(u string) Searcher { return NewExaClient(u, "k", 0) }), 200, results, []PaidCall{{Service: EngineExa}}},
		"tavily search":  {search(func(u string) Searcher { return NewTavilyClient(u, "k", 0) }), 200, results, []PaidCall{{Service: EngineTavily}}},
		"brave search":   {search(func(u string) Searcher { return NewBraveClient(u, "k", 0) }), 200, results, []PaidCall{{Service: EngineBrave}}},
		"exa page":       {read(func(u string) Scraper { return NewExaClient(u, "k", 0) }), 200, results, []PaidCall{{Service: EngineExa, Page: true}}},
		"tavily page":    {read(func(u string) Scraper { return NewTavilyClient(u, "k", 0) }), 200, results, []PaidCall{{Service: EngineTavily, Page: true}}},
		"refused search": {search(func(u string) Searcher { return NewExaClient(u, "k", 0) }), 429, results, nil},
		"exa bad page":   {read(func(u string) Scraper { return NewExaClient(u, "k", 0) }), 200, failed, nil},
		"tavily no page": {read(func(u string) Scraper { return NewTavilyClient(u, "k", 0) }), 200, failed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			sv, bodies, _ := newAnyServer(t, c.status, c.body)
			m := &countingMeter{}
			ctx := context.WithValue(t.Context(), paidMeterKey{}, m)
			_ = c.do(ctx, sv.URL)
			if !slices.Equal(m.calls, c.want) {
				t.Errorf("counted %+v, want %+v", m.calls, c.want)
			}
			sent := *bodies
			m.refuse = errCap
			if err := c.do(ctx, sv.URL); !errors.Is(err, ErrPaidRefused) || !errors.Is(err, errCap) {
				t.Errorf("past the cap: %v, want ErrPaidRefused with its reason", err)
			}
			if *bodies != sent {
				t.Error("a refused request was sent")
			}
			// Outside a run there is no meter, and nothing refuses.
			if err := c.do(t.Context(), sv.URL); errors.Is(err, ErrPaidRefused) {
				t.Errorf("refused with no meter: %v", err)
			}
		})
	}
}

// newAnyServer answers each path with its body and counts the requests.
func newAnyServer(t *testing.T, status int, answers map[string]string) (*httptest.Server, *int, http.Handler) {
	t.Helper()
	n := new(int)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*n++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answers[r.URL.Path]))
	})
	sv := httptest.NewServer(h)
	t.Cleanup(sv.Close)
	return sv, n, h
}

// Each part of a query split over a long site list is a request Brave bills.
func TestSplitBraveQueryCountsEachPart(t *testing.T) {
	sv, sent, _ := newAnyServer(t, 200, map[string]string{"/web/search": `{"type":"search","web":{"results":[]}}`})
	var domains []string
	for _, c := range "abcdefghijklmnopqrstuvwxyz" {
		domains = append(domains, strings.Repeat(string(c), 40)+".example")
	}
	m := &countingMeter{}
	ctx := context.WithValue(t.Context(), paidMeterKey{}, m)
	if _, err := NewBraveClient(sv.URL, "k", 0).SearchIn(ctx, "q", domains); err != nil {
		t.Fatal(err)
	}
	if *sent < 2 || len(m.calls) != *sent {
		t.Errorf("%d requests sent, %d counted; want the same, 2 or more", *sent, len(m.calls))
	}
}

// toServer sends every request to a test server, whatever its address.
type toServer struct{ h http.Handler }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// Only Firecrawl's own service charges, and it charges for error pages but not
// for refusals.
func TestFirecrawlCountsOnlyTheHostedService(t *testing.T) {
	for _, c := range []struct {
		base, page string
		want       int
	}{
		{"https://api.firecrawl.dev", "200", 1},
		{"https://api.firecrawl.dev", "404", 1},
		{"https://api.firecrawl.dev", "403", 0},
		{"http://localhost:3002", "200", 0},
		{"https://firecrawl.dev.example", "200", 0},
	} {
		_, _, h := newAnyServer(t, 200, map[string]string{
			"/v2/scrape": `{"success":true,"data":{"markdown":"t","metadata":{"statusCode":` + c.page + `}}}`})
		fc := NewFirecrawlClient(c.base, 0)
		fc.HTTPClient.Transport = toServer{h}
		m := &countingMeter{}
		_, _ = fc.ScrapeURL(context.WithValue(t.Context(), paidMeterKey{}, m), "https://93.184.216.34/a")
		if len(m.calls) != c.want {
			t.Errorf("%s, page %s: %d counted, want %d", c.base, c.page, len(m.calls), c.want)
		}
	}
}

// A search refused at the cap does not go on to the next engine, nor bench
// the one that was never asked.
func TestRefusedSearchDoesNotFallBack(t *testing.T) {
	sv, _, _ := newAnyServer(t, 200, map[string]string{"/search": `{"results":[]}`})
	exa, tavily := NewExaClient(sv.URL, "k", 0), NewTavilyClient(sv.URL, "k", 0)
	s := &SearchTools{Engine: exa, chain: newEngineChain(exa, []Searcher{tavily}), Meter: &countingMeter{refuse: errCap}}
	_, engine, err := s.engineSearch(t.Context(), "q", nil)
	if !errors.Is(err, ErrPaidRefused) || engine != Searcher(exa) {
		t.Errorf("engine %v, err %v; want exa's refusal", engine, err)
	}
	if why := s.chain.members[0].resting(s.chain.clock()); why != nil {
		t.Errorf("exa benched: %v", why)
	}
}

func TestPays(t *testing.T) {
	rates := DefaultPaidRates()
	free := map[string]PaidRates{EngineBrave: {}}
	for name, c := range map[string]struct {
		o      Options
		search bool
		rates  map[string]PaidRates
		want   bool
	}{
		"brave":                 {Options{Engine: "brave", BraveAPIKey: "k"}, true, rates, true},
		"brave at 0":            {Options{Engine: "brave", BraveAPIKey: "k"}, true, free, false},
		"own searxng":           {Options{SearXNGURL: "http://localhost:8080"}, true, rates, false},
		"exa as a fallback":     {Options{SearXNGURL: "http://localhost:8080", Fallback: "exa", ExaAPIKey: "k"}, true, rates, true},
		"hosted firecrawl":      {Options{SearXNGURL: "http://localhost:8080", FirecrawlURL: "https://api.firecrawl.dev"}, true, rates, true},
		"own firecrawl":         {Options{SearXNGURL: "http://localhost:8080", FirecrawlURL: "http://localhost:3002"}, true, rates, false},
		"search off, exa reads": {Options{Engine: "off", Scraper: "exa", ExaAPIKey: "k"}, false, rates, true},
		"search off":            {Options{Engine: "brave"}, false, rates, false},
	} {
		if got := Pays(c.o, c.search, c.rates); got != c.want {
			t.Errorf("%s: Pays = %v", name, got)
		}
	}
}
