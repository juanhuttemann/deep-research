package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// namedPageReader is the built-in reader answering every public-looking URL
// from pages by its path: a path missing from it is a 404, one under
// "/walled" is a 403, and "/slow" never answers before the reader gives up.
func namedPageReader(t *testing.T, pages map[string]string) *tools.DirectClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			return
		}
		if strings.HasPrefix(r.URL.Path, "/walled") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c := tools.NewDirectClient(200 * time.Millisecond)
	// Only this test transport sends the public hostname to the local double.
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	return c
}

// namingModel answers every search call with findings naming urls, each
// described in words no page holds.
func namingModel(prompts *[]string, urls ...string) runFunc {
	return func(_ context.Context, prompt string) (string, error) {
		if prompts != nil {
			*prompts = append(*prompts, unmarked.Replace(prompt))
		}
		var items []string
		for _, u := range urls {
			items = append(items, fmt.Sprintf(`{"title":"remembered","content":"invented evidence","url":%q}`, u))
		}
		return `{"findings":[` + strings.Join(items, ",") + `]}`, nil
	}
}

type refusingEngine struct{}

func (refusingEngine) Name() string { return "searxng" }
func (refusingEngine) Search(context.Context, string) ([]tools.SearchResult, error) {
	return nil, errors.New("search unavailable")
}

type offTopicEngine struct{}

func (offTopicEngine) Name() string { return "searxng" }
func (offTopicEngine) Search(context.Context, string) ([]tools.SearchResult, error) {
	return []tools.SearchResult{{Title: "Ruby hotels", URL: "https://hotels.example/ruby", Content: "rooms"}}, nil
}

const tidalPage = `<html><title>Tidal study</title><main><p>Measured tidal storage of 4 GWh.</p></main></html>`

// A search that failed gave the run nothing, however well the model knew
// where the answer was. The pages it names are now read, and only what
// loads is kept: never its words about them.
func TestRefusedSearchFetchesURLsTheModelSuggests(t *testing.T) {
	var prompts []string
	a := &impl{
		searchTools: &tools.SearchTools{
			Engine:  refusingEngine{},
			Scraper: namedPageReader(t, map[string]string{"/study": tidalPage}), MaxURLsPerQuery: 3,
			Domains: []string{"public.example"},
		},
		search: namingModel(&prompts, "http://public.example/study", "http://public.example/missing", "http://elsewhere.example/study"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", []string{"tidal", "storage"})
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "public.example") {
		t.Errorf("prompts = %q, want one naming the source list", prompts)
	}
	if det.SearchErr == nil || det.SearchStatus != tools.SearchStatus(det.SearchErr) {
		t.Error("the search's failure was not carried for the run to count")
	}
	statuses := map[string]string{}
	for i, s := range det.Signals {
		statuses[s.URL] = s.Status
		if strings.Contains(det.Findings[i].Content, "invented evidence") {
			t.Errorf("the model's description of %s became evidence", s.URL)
		}
	}
	want := map[string]string{"http://public.example/study": "ok", "http://public.example/missing": "dropped"}
	if fmt.Sprint(statuses) != fmt.Sprint(want) {
		t.Errorf("statuses = %v, want %v (a page off the source list is not read)", statuses, want)
	}
	if !det.Usable() || !strings.Contains(det.Findings[0].Content, "Measured tidal storage") {
		t.Errorf("findings = %+v, want the page's text", det.Findings)
	}
}

// A search that answered with nothing on the subject is followed the same
// way, and what it did report off-topic is still reported.
func TestOffTopicSearchFetchesURLsTheModelSuggests(t *testing.T) {
	a := &impl{
		searchTools: &tools.SearchTools{Engine: offTopicEngine{}, Scraper: namedPageReader(t, map[string]string{"/study": tidalPage}), MaxURLsPerQuery: 3},
		search:      namingModel(nil, "http://public.example/study"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", []string{"tidal", "storage"})
	if err != nil {
		t.Fatal(err)
	}
	if len(det.Skipped) != 1 || !det.Usable() || det.SearchErr != nil || det.SearchStatus != "" || !det.SearchEmpty {
		t.Errorf("det = %+v, want the off-topic result reported and the named page read", det)
	}
}

type listingEngine struct{ paths []string }

func (listingEngine) Name() string { return "searxng" }
func (e listingEngine) Search(context.Context, string) ([]tools.SearchResult, error) {
	var out []tools.SearchResult
	for _, p := range e.paths {
		out = append(out, tools.SearchResult{Title: "Tidal storage", URL: "http://public.example" + p})
	}
	return out, nil
}

// A fetch limit holds the search and the pages suggested in its place
// together, and no pages are asked for when none could be fetched.
func TestFetchLimitHoldsTheSearchAndItsFallback(t *testing.T) {
	for _, tc := range []struct {
		results []string
		asked   int
	}{{[]string{"/gone1", "/gone2", "/gone3"}, 0}, {[]string{"/gone1", "/gone2"}, 1}} {
		var prompts []string
		a := &impl{
			searchTools: &tools.SearchTools{Engine: listingEngine{tc.results}, Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3},
			search:      namingModel(&prompts, "http://public.example/x1", "http://public.example/x2", "http://public.example/x3"),
		}
		var fetched atomic.Int32
		ctx := tools.WithFetchStart(tools.WithFetchLimit(t.Context(), 3), func(string) { fetched.Add(1) })
		if _, err := a.ResearchDetail(ctx, "tidal storage", []string{"tidal", "storage"}); err != nil {
			t.Fatal(err)
		}
		if fetched.Load() != 3 || len(prompts) != tc.asked {
			t.Errorf("%d results: %d pages fetched and %d suggestion calls, want 3 and %d", len(tc.results), fetched.Load(), len(prompts), tc.asked)
		}
	}
}

// When the model suggests nothing that can be fetched, the answer is the search's
// own error, as it was with no fallback.
func TestRefusedSearchWithNothingReadableIsTheSearchError(t *testing.T) {
	a := &impl{
		searchTools: &tools.SearchTools{Engine: refusingEngine{}, Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3},
		search:      namingModel(nil, "https://127.0.0.1/admin", "not a url"),
	}
	det, err := a.ResearchDetail(context.Background(), "q", []string{"a", "b"})
	if err == nil || err.Error() != "search unavailable" || det != nil {
		t.Errorf("det=%+v err=%v, want the search's error", det, err)
	}
}

// With search off every finding was the model's word, even for a page any
// fetch would have read. Each named page is now read: one that loads is a
// source, one its server says does not exist is dropped, and one that could
// not be read for another reason stays as before, unverified, so a run with
// no network beyond the model still answers.
func TestSearchOffFetchesURLsTheModelSuggests(t *testing.T) {
	a := &impl{
		reader: &tools.SearchTools{Scraper: namedPageReader(t, map[string]string{"/study": tidalPage}), MaxURLsPerQuery: 3},
		search: namingModel(nil, "http://public.example/study", "http://public.example/missing", "http://public.example/slow"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, s := range det.Signals {
		got = append(got, s.Status+" "+det.Findings[i].Content)
	}
	want := []string{"ok # Tidal study\n\nMeasured tidal storage of 4 GWh.", "dropped ", "unverified invented evidence"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// The page read names its reader; the model's word names none.
	if det.Findings[0].Reader != tools.DirectReader() || det.Findings[1].Reader != "" || det.Findings[2].Reader != "" {
		t.Errorf("readers %q %q %q", det.Findings[0].Reader, det.Findings[1].Reader, det.Findings[2].Reader)
	}
}

// With search off a page's text was kept and the dates it gives were not, so
// the analyzer, the citations and the stale-conflict check had none.
func TestSearchOffKeepsAReadPagesDates(t *testing.T) {
	const dated = `<html><head><title>Tidal study</title><meta property="article:published_time" content="2021-03-04T10:00:00Z">` +
		`<meta property="article:modified_time" content="2022-05-06"></head><main><p>Measured tidal storage of 4 GWh.</p></main></html>`
	a := &impl{
		reader: &tools.SearchTools{Scraper: namedPageReader(t, map[string]string{"/study": dated}), MaxURLsPerQuery: 2},
		search: namingModel(nil, "http://public.example/study", "http://public.example/slow"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := PageDates{Published: "2021-03-04", Modified: "2022-05-06"}
	if len(det.Findings) != 2 || det.Findings[0].PageDates != want || det.Findings[1].PageDates != (PageDates{}) {
		t.Errorf("findings = %+v, want the read page dated %+v and the unread one not", det.Findings, want)
	}

	// A paper's index knows its date better than the page does.
	const url = "http://public.example/study"
	res := &tools.SearchResults{
		Findings: []tools.SearchFinding{{URL: url, Content: "text", PageDates: want, Paper: &Paper{Published: "2020-11"}}},
		Signals:  []SourceSignal{{URL: url, Status: "ok"}},
	}
	if got := recalled([]Finding{{URL: url}}, res).Findings[0].Published; got != "2020-11" {
		t.Errorf("a paper's date = %q, want its index's", got)
	}
}

// With scraper none (snippets only) every URL the model suggested was
// dropped, having no snippet to keep, and a run whose SearXNG was down still
// ended "no search answered". A suggested URL is fetched by the built-in
// reader when no scraper is set, with search on or off.
func TestSuggestedURLsAreFetchedWithScraperNone(t *testing.T) {
	reader := namedPageReader(t, map[string]string{"/study": tidalPage})
	a := &impl{
		searchTools: &tools.SearchTools{Engine: refusingEngine{}, Named: reader, MaxURLsPerQuery: 3},
		search:      namingModel(nil, "http://public.example/study"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", nil)
	if err != nil || !det.Usable() || det.Signals[0].Status != "ok" {
		t.Fatalf("det=%+v err=%v, want the suggested URL fetched", det, err)
	}
	r, err := tools.NewReader(tools.Options{Engine: "off", Scraper: "none"})
	if err != nil || r == nil {
		t.Fatalf("reader = %v, err = %v, want one with search off and scraper none", r, err)
	}
	r.Named = reader
	a = &impl{reader: r, search: namingModel(nil, "http://public.example/study")}
	if det, err := a.ResearchDetail(context.Background(), "tidal storage", nil); err != nil || det.Signals[0].Status != "ok" {
		t.Fatalf("search off: det=%+v err=%v, want the suggested URL fetched", det, err)
	}
}

// Asked for each sub-topic alone, the model suggested the same best-known
// paper and nothing else every time, and every topic after the first added
// no evidence. Each request now lists the pages suggested before and asks
// for others beside them; a known page may be named again, since it costs
// nothing and carries the topic's query onto the page.
func TestSuggestionsListThePagesAlreadySuggested(t *testing.T) {
	var prompts []string
	a := &impl{
		searchTools: &tools.SearchTools{Engine: refusingEngine{}, Scraper: namedPageReader(t, map[string]string{"/study": tidalPage}), MaxURLsPerQuery: 3},
		search:      namingModel(&prompts, "http://public.example/study", "http://public.example/study/"),
	}
	for range 2 {
		if _, err := a.ResearchDetail(context.Background(), "tidal storage", nil); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(prompts[0], "already has") {
		t.Errorf("first prompt lists known pages: %q", prompts[0])
	}
	if !strings.Contains(prompts[1], "these pages:\n- http://public.example/study\n") || strings.Count(prompts[1], "public.example/study") != 1 ||
		!strings.Contains(prompts[1], "pages not in this list") {
		t.Errorf("second prompt = %q, want the suggested URL listed once and new pages asked for", prompts[1])
	}
}

// With search off, two papers named on a publisher behind a bot check were
// cited unread, and the model went on naming pages on the same site. A
// replacement asks once for other pages, saying which could not be read and
// why; only what loads comes back; and every later suggestion is told the
// site refused. A page on that site is still tried: it may be an abstract.
func TestUnreadPagesAreReplacedFromOtherSites(t *testing.T) {
	var prompts []string
	a := &impl{
		reader: &tools.SearchTools{Scraper: namedPageReader(t, map[string]string{"/copy": tidalPage}), MaxURLsPerQuery: 3},
		search: namingModel(&prompts, "http://walled.example/walled/paper"),
	}
	det, err := a.ResearchDetail(context.Background(), "tidal storage", nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := det.Signals[0]; s.Status != "unverified" || s.Code != "403" {
		t.Fatalf("signal = %+v, want the refused page kept unverified with its code", s)
	}
	a.search = namingModel(&prompts, "http://walled.example/other", "http://copies.example/copy", "http://copies.example/missing")
	rep, err := a.ReplaceUnread(context.Background(), "tidal storage", det.Signals)
	if err != nil || rep == nil {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if !strings.Contains(prompts[1], "http://walled.example/walled/paper (403)") || !strings.Contains(prompts[1], "open copy") {
		t.Errorf("replacement prompt = %q, want the unread page, its code, and an open copy asked for", prompts[1])
	}
	var got []string
	for i, s := range rep.Signals {
		got = append(got, s.URL+" "+s.Status)
		if strings.Contains(rep.Findings[i].Content, "invented evidence") {
			t.Errorf("the model's description of %s became evidence", s.URL)
		}
	}
	want := []string{"http://walled.example/other dropped", "http://copies.example/copy ok", "http://copies.example/missing dropped"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := a.ResearchDetail(context.Background(), "tidal history", nil); err != nil {
		t.Fatal(err)
	}
	if last := prompts[len(prompts)-1]; !strings.Contains(last, "refused automated reading of pages this research named: walled.example") {
		t.Errorf("later prompt = %q, want the refusing site named", last)
	}
}

// Replacements that all fail say how each read ended. They were discarded, and
// a site that refused two of them had no failure on record.
func TestReplacementWithNothingReadableKeepsTheFailures(t *testing.T) {
	a := &impl{
		reader: &tools.SearchTools{Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3},
		search: namingModel(nil, "http://walled.example/walled/again", "http://walled.example/walled/more"),
	}
	unread := []SourceSignal{{URL: "http://walled.example/walled/x", Domain: "walled.example", Status: "unverified", Code: "403"}}
	rep, err := a.ReplaceUnread(context.Background(), "q", unread)
	if err != nil || rep == nil || len(rep.Signals) != 2 || rep.Usable() {
		t.Fatalf("rep=%+v err=%v, want two failed reads and no evidence", rep, err)
	}
	for _, s := range rep.Signals {
		if s.Status != "dropped" || s.Code != "403" {
			t.Errorf("signal = %+v, want dropped with 403", s)
		}
	}
}

// A resumed run is served its recorded searches, so the sites they found
// refusing reach the assistant through NoteSignals instead.
func TestNotedSignalsNameTheRefusingSites(t *testing.T) {
	var prompts []string
	a := &impl{reader: &tools.SearchTools{Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3}, search: namingModel(&prompts)}
	a.NoteSignals([]SourceSignal{
		{URL: "https://walled.example/x", Domain: "walled.example", Status: "unverified", Code: "challenge"},
		{URL: "https://keyless.example/x", Domain: "keyless.example", Status: "unverified", Code: "scraper_401"},
	})
	_, _ = a.ResearchDetail(context.Background(), "q", nil)
	if len(prompts) != 1 || !strings.Contains(prompts[0], "named: walled.example.") {
		t.Errorf("prompts = %q, want the refusing site alone named (a scraper's own 401 is no word on the site)", prompts)
	}
}

// fallbackAgent searches degoog and then a SearXNG, with the bodies they
// answer; a finding is a snippet, and asked counts the SearXNG's queries.
func fallbackAgent(t *testing.T, degoog, searx string, prompts *[]string) (a *impl, asked *atomic.Int32) {
	t.Helper()
	asked = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			_, _ = w.Write([]byte(degoog))
			return
		}
		asked.Add(1)
		_, _ = w.Write([]byte(searx))
	}))
	t.Cleanup(srv.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{Engine: "degoog", DegoogURL: srv.URL, Fallback: "searxng", SearXNGURL: srv.URL, Scraper: "none"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return &impl{searchTools: st, search: namingModel(prompts, "http://public.example/study")}, asked
}

// A setting to fix ends the search: neither the next engine nor URLs the
// model suggests stand in for it, or the run ends with nobody told.
func TestSettingFailureAsksNeitherTheNextEngineNorTheModel(t *testing.T) {
	var prompts []string
	a, asked := fallbackAgent(t, `{"results":[],"engineTimings":[]}`, `{"results":[]}`, &prompts)
	det, err := a.ResearchDetail(context.Background(), "tidal storage", nil)
	if det != nil || !tools.SettingStopped(err) || !strings.Contains(err.Error(), "no web engine is installed") {
		t.Errorf("det %+v, err %v", det, err)
	}
	if asked.Load() != 0 || len(prompts) != 0 {
		t.Errorf("asked the next engine %d times and the model %d", asked.Load(), len(prompts))
	}
}

// A finding keeps the engine that found it, apart from its page's reader.
func TestFindingNamesTheEngineThatFoundIt(t *testing.T) {
	a, _ := fallbackAgent(t, `{"results":[],"engineTimings":[{"name":"X","status":"blocked"}]}`,
		`{"results":[{"title":"Tidal storage","url":"https://a.example/1","content":"tidal storage","engine":"google"}]}`, nil)
	det, err := a.ResearchDetail(context.Background(), "tidal storage", []string{"tidal", "storage"})
	if err != nil || len(det.Findings) != 1 || det.Findings[0].SearchEngine != "searxng" {
		t.Errorf("%+v, %v", det, err)
	}
}

// Each engine's own reason is said before the model's URLs stand in for the
// search: once one loads, nothing else shows the failure. That holds when
// planning's search put the engines to rest, and the research asked neither.
func TestFailuresAreSaidBeforeSuggestedURLs(t *testing.T) {
	for name, planned := range map[string]bool{"research alone": false, "after planning": true} {
		t.Run(name, func(t *testing.T) { failuresAreSaid(t, planned) })
	}
}

// refusedAgent searches a SearXNG that is down and then a degoog whose engine is
// blocked; the URL its model names loads. asked counts the requests of both.
func refusedAgent(t *testing.T) (a *impl, asked *atomic.Int32) {
	t.Helper()
	asked = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"engineTimings":[{"name":"X","status":"blocked"}]}`))
	}))
	t.Cleanup(srv.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{SearXNGURL: srv.URL, Fallback: "degoog", DegoogURL: srv.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	st.Scraper = namedPageReader(t, map[string]string{"/study": tidalPage})
	plan := func(context.Context, string) (string, error) { return `{"subtopics":[{"name":"A","query":"a"}]}`, nil }
	return &impl{searchTools: st, search: namingModel(nil, "http://public.example/study"), plan: plan}, asked
}

func failuresAreSaid(t *testing.T, planned bool) {
	t.Helper()
	a, asked := refusedAgent(t)
	if planned {
		if _, err := a.Plan(context.Background(), "How do tides work?", Breadth{Max: 3}, nil); err != nil {
			t.Fatal(err)
		}
	}
	before := asked.Load()
	var lines []string
	ctx := tools.WithSearchLog(context.Background(), func(l string) { lines = append(lines, l) })
	for range 2 {
		if det, err := a.ResearchDetail(ctx, "tidal storage", nil); err != nil || !det.Usable() {
			t.Fatalf("%+v, %v", det, err)
		}
	}
	log := strings.Join(lines, "\n")
	first, _, _ := strings.Cut(log, "model suggesting URLs")
	if !strings.Contains(first, "searxng failed: ") || !strings.Contains(first, "502") || !strings.Contains(first, "degoog failed: ") || !strings.Contains(first, "X (blocked)") {
		t.Errorf("before the suggestion:\n%s", first)
	}
	if planned && (before == 0 || asked.Load() != before) {
		t.Errorf("%d requests while planning, %d after the research; want both engines at rest by then", before, asked.Load())
	}
	// The second query asked neither: their reasons are not repeated.
	if strings.Count(log, "searxng failed: ") != 1 || strings.Count(log, "degoog failed: ") != 1 {
		t.Errorf("log:\n%s", log)
	}
}

// Planning and the clarifying check stop on a setting to fix before their
// model call. Any other failed search leaves them to go on without results.
func TestPlanningStopsOnASettingFailure(t *testing.T) {
	const bare, blocked = `{"results":[],"engineTimings":[]}`, `{"results":[],"engineTimings":[{"name":"X","status":"blocked"}]}`
	const refused = `{"results":[],"unresponsive_engines":[["g","CAPTCHA"]]}`
	for degoog, stops := range map[string]bool{bare: true, blocked: false} {
		a, asked := fallbackAgent(t, degoog, refused, nil)
		calls := 0
		a.plan = func(context.Context, string) (string, error) {
			calls++
			return `{"subtopics":[{"name":"A","query":"a"}]}`, nil
		}
		a.clarify = func(context.Context, string) (string, error) { calls++; return `{"questions":[]}`, nil }
		_, clarifyErr := a.Clarify(context.Background(), "How do tides work?")
		_, planErr := a.Plan(context.Background(), "How do tides work?", Breadth{Max: 3}, nil)
		if tools.SettingStopped(clarifyErr) != stops || tools.SettingStopped(planErr) != stops {
			t.Errorf("%s: clarify %v, plan %v", degoog, clarifyErr, planErr)
		}
		if stops && (calls != 0 || asked.Load() != 0) || !stops && (calls != 2 || clarifyErr != nil || planErr != nil) {
			t.Errorf("%s: %d model calls, next engine asked %d times; %v, %v", degoog, calls, asked.Load(), clarifyErr, planErr)
		}
	}
}
