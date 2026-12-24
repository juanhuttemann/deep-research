package tools

import (
	"context"
	"errors"
	"github.com/juanhuttemann/deep-research/internal/limit"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// braveAnswer is a search's answer in Brave's shape, trimmed to what the
// client reads and the query echo every answer carries.
const braveAnswer = `{"type":"search","query":{"original":"heat pumps","more_results_available":true},
	"web":{"type":"search","results":[
		{"title":"Heat pumps &amp; you","url":"https://example.com/a","description":"heat pumps snippet",
		 "extra_snippets":["second passage","  "]},
		{"title":"B","url":"https://example.com/b","description":"only a description"}]}}`

// newBraveServer answers every request with status and body, recording the
// last request's query and headers.
func newBraveServer(t *testing.T, status int, body string) (*httptest.Server, *url.Values, *http.Header) {
	t.Helper()
	var q url.Values
	var hdr http.Header
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/web/search" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		q, hdr = r.URL.Query(), r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(sv.Close)
	return sv, &q, &hdr
}

func TestBraveSearchReadsSnippets(t *testing.T) {
	sv, q, hdr := newBraveServer(t, http.StatusOK, braveAnswer)
	got, err := NewBraveClient(sv.URL, "brave-k", 0).Search(context.Background(), "heat pumps")
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Get("X-Subscription-Token") != "brave-k" {
		t.Errorf("key not sent in X-Subscription-Token: %v", *hdr)
	}
	if q.Get("q") != "heat pumps" || q.Get("count") != "10" || q.Get("text_decorations") != "false" {
		t.Errorf("query = %v", *q)
	}
	if len(got) != 2 || got[0].Title != "Heat pumps & you" || got[0].Engine != "brave" {
		t.Fatalf("results = %+v", got)
	}
	// The extra snippets are more of the page to check a claim against; a
	// blank one adds nothing.
	if got[0].Content != "heat pumps snippet … second passage" || got[1].Content != "only a description" {
		t.Errorf("snippets = %q, %q", got[0].Content, got[1].Content)
	}
	// No page text: the scraper reads the pages.
	if got[0].Body != "" {
		t.Errorf("Body = %q", got[0].Body)
	}
}

// Brave answers at most 20 results a request; asked for more it refuses
// the whole search.
func TestBraveCountStaysInRange(t *testing.T) {
	sv, q, _ := newBraveServer(t, http.StatusOK, braveAnswer)
	c := NewBraveClient(sv.URL, "k", 0)
	c.ResultLimit = 50
	if _, err := c.Search(context.Background(), "q"); err != nil {
		t.Fatal(err)
	}
	if q.Get("count") != "20" {
		t.Errorf("count = %q", q.Get("count"))
	}
}

// Brave says what failed in its error body's code, not its status: a
// rejected key comes with 422, and the month's quota with the same 429 as
// its per-second limit.
func TestBraveErrorsAreReadByTheirCode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"rejected key", 401, `{"type":"ErrorResponse","error":{"status":401,"code":"UNAUTHORIZED"}}`, "unauthorized"},
		{"invalid key", 422, `{"type":"ErrorResponse","error":{"status":422,"detail":"The provided API key is invalid.","code":"SUBSCRIPTION_TOKEN_INVALID"}}`, "unauthorized"},
		{"per-second limit", 429, `{"type":"ErrorResponse","error":{"status":429,"meta":{"rate_limit":1,"quota_limit":2000,"quota_current":4},"code":"RATE_LIMITED"}}`, "rate-limited"},
		{"monthly quota", 429, `{"type":"ErrorResponse","error":{"status":429,"code":"QUOTA_LIMITED"}}`, "quota"},
		{"quota spent, other code", 429, `{"type":"ErrorResponse","error":{"status":429,"meta":{"quota_limit":2000,"quota_current":2000},"code":"RATE_LIMITED"}}`, "quota"},
		{"credit", 402, `{"type":"ErrorResponse","error":{"status":402,"code":"CREDIT_EXHAUSTED"}}`, "quota"},
		{"usage cap", 402, `{"type":"ErrorResponse","error":{"status":402,"code":"USAGE_LIMIT_EXCEEDED"}}`, "quota"},
		{"not JSON", 429, `slow down`, "rate-limited"},
	} {
		sv, _, _ := newBraveServer(t, tc.status, tc.body)
		_, err := NewBraveClient(sv.URL, "k", 0).Search(context.Background(), "q")
		if got := SearchStatus(err); got != tc.want {
			t.Errorf("%s: status %q, want %q (%v)", tc.name, got, tc.want, err)
		}
	}
}

// The code comes after the meta Brave fills its error with: cut at the 512
// bytes an error shows, a quota read as a rate limit.
func TestBraveCodeIsReadPastWhatTheErrorShows(t *testing.T) {
	body := `{"type":"ErrorResponse","error":{"status":429,"detail":"` + strings.Repeat("x", 600) + `","code":"QUOTA_LIMITED"}}`
	sv, _, _ := newBraveServer(t, http.StatusTooManyRequests, body)
	_, err := NewBraveClient(sv.URL, "k", 0).Search(context.Background(), "q")
	if SearchStatus(err) != "quota" {
		t.Errorf("status %q", SearchStatus(err))
	}
	if len(err.Error()) > 700 {
		t.Errorf("error carries the whole body: %d bytes", len(err.Error()))
	}
}

// Brave takes no domain list; a scoped search goes through site: in the
// query, which Brave honours.
func TestBraveScopesThroughTheQuery(t *testing.T) {
	sv, q, _ := newBraveServer(t, http.StatusOK, braveAnswer)
	if _, err := searchIn(context.Background(), NewBraveClient(sv.URL, "k", 0), "range funcs", []string{"go.dev", "pkg.go.dev"}); err != nil {
		t.Fatal(err)
	}
	if got := q.Get("q"); got != "range funcs (site:go.dev OR site:pkg.go.dev)" {
		t.Errorf("q = %q", got)
	}
}

// Brave refuses a q over 600 characters with 422, and twenty sites' site:
// operators run past it: every scoped search failed. A long list is split
// across searches that each fit, and their results joined once each.
func TestBraveSplitsALongSiteList(t *testing.T) {
	var qs []string
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		qs = append(qs, q)
		if len([]rune(q)) > braveMaxQuery {
			w.WriteHeader(422)
			return
		}
		_, _ = w.Write([]byte(braveAnswer))
	}))
	defer sv.Close()
	var domains []string
	for i := range 20 {
		domains = append(domains, "docs"+strings.Repeat("x", 10)+string(rune('a'+i))+".example.org")
	}
	got, err := NewBraveClient(sv.URL, "k", 0).SearchIn(context.Background(), strings.Repeat("long query ", 20), domains)
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) < 2 {
		t.Fatalf("one search for twenty sites: %q", qs)
	}
	sites := 0
	for _, q := range qs {
		sites += strings.Count(q, "site:")
		if !strings.HasPrefix(q, "long query") {
			t.Errorf("a search lost the query: %q", q)
		}
	}
	if sites != 20 {
		t.Errorf("%d sites searched, want 20", sites)
	}
	if len(got) != 2 {
		t.Errorf("the same results counted %d times over", len(got))
	}
}

// A later part of a split search refused by Brave's per-second limit is
// asked again; one that fails again fails the search. Returned as a
// success, the first part's results read as all the sites had.
func TestBraveSplitSearchFailsWhole(t *testing.T) {
	defer func(w time.Duration) { braveRetryWait = w }(braveRetryWait)
	braveRetryWait = 0
	for _, tc := range []struct {
		name    string
		refuse  int // how many times the second part is refused
		wantErr bool
	}{{"refused once", 1, false}, {"refused twice", 2, true}} {
		var second atomic.Int32
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Query().Get("q"), "site:b") && int(second.Add(1)) <= tc.refuse {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"type":"ErrorResponse","error":{"status":429,"code":"RATE_LIMITED"}}`))
				return
			}
			_, _ = w.Write([]byte(braveAnswer))
		}))
		a, b := "a"+strings.Repeat("x", 300)+".example", "b"+strings.Repeat("x", 300)+".example"
		got, err := NewBraveClient(sv.URL, "k", 0).SearchIn(context.Background(), "q", []string{a, b})
		if (err != nil) != tc.wantErr || (err == nil && len(got) == 0) {
			t.Errorf("%s: %d results, %v", tc.name, len(got), err)
		}
		sv.Close()
	}
}

// Exa's and Tavily's error is read no further than it is shown: a body
// that never ends must not hold the failure until the request times out.
func TestHostedErrorReadsOnlyWhatItShows(t *testing.T) {
	release := make(chan struct{})
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("x", 600)))
		w.(http.Flusher).Flush()
		<-release
	}))
	defer sv.Close()
	defer close(release)
	done := make(chan error, 1)
	go func() {
		_, err := NewTavilyClient(sv.URL, "k", 0).Search(context.Background(), "q")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a 502 read as a search")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the error waited for its body to end")
	}
}

func TestCutQuery(t *testing.T) {
	for _, tc := range []struct {
		q    string
		max  int
		want string
	}{
		{"short", 10, "short"},
		{"one two three", 9, "one two"},
		{"onetwothree", 5, "onetw"},
		{"ñañañ ñ", 6, "ñañañ"},
	} {
		if got := cutQuery(tc.q, tc.max); got != tc.want {
			t.Errorf("cutQuery(%q, %d) = %q, want %q", tc.q, tc.max, got, tc.want)
		}
	}
}

func TestBraveKeyIsNotSentThroughARedirect(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		leaked.Store(r.Header.Get("X-Subscription-Token") != "")
	}))
	defer other.Close()
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/web/search", http.StatusTemporaryRedirect)
	}))
	defer sv.Close()
	if _, err := NewBraveClient(sv.URL, "secret", 0).Search(context.Background(), "q"); err == nil {
		t.Error("a redirect read as a search")
	}
	if leaked.Load() {
		t.Error("the key followed the redirect")
	}
}

// Brave is an engine only: it needs its key, reads no pages, and leaves the
// pages to the scraper a run on SearXNG would use.
func TestBraveIsAnEngineOnly(t *testing.T) {
	if _, err := NewEngine(Options{Engine: "brave"}, 0); !errors.Is(err, errNoKey) {
		t.Errorf("no key: %v", err)
	}
	e, err := NewEngine(Options{Engine: "Brave", BraveAPIKey: "k"}, 0)
	if err != nil || e.Name() != EngineBrave {
		t.Fatalf("engine %v, %v", e, err)
	}
	if _, err := NewScraper(Options{Scraper: "brave", BraveAPIKey: "k"}, 0); !errors.Is(err, ErrSearchConfig) || !strings.Contains(err.Error(), "reads no pages") {
		t.Errorf("brave scraper: %v", err)
	}
	if InlineText("brave") || !Hosted("brave") || Hosted("searxng") {
		t.Error("brave is hosted, and brings no page text")
	}
	s, err := NewScraper(Options{Engine: "brave", BraveAPIKey: "k"}, 0)
	if err != nil || s == nil || s.Name() != ScraperDirect {
		t.Errorf("default scraper behind brave: %v, %v", s, err)
	}
}

// A split search's later part refused by Brave's per-second limit goes
// through the run's search limit (engineSearch, under Search) like any
// request: the 429 lowers the limit,
// the part is sent again only after the limit's pause (2 s, as Brave sends
// no Retry-After), and the search
// returns the results of both parts.
func TestBraveSplitRetryWaitsForTheSearchLimit(t *testing.T) {
	defer func(w time.Duration) { braveRetryWait = w }(braveRetryWait)
	braveRetryWait = 0 // only the limit's pause is left to wait
	var refused atomic.Bool
	var refusedAt, retriedAt atomic.Int64
	var mu sync.Mutex
	var sent []string
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query().Get("q")
		mu.Lock()
		sent = append(sent, q)
		mu.Unlock()
		if strings.Contains(q, "site:b") {
			if refused.CompareAndSwap(false, true) {
				refusedAt.Store(time.Now().UnixNano())
				// Brave sends no Retry-After: the limit's own pause applies.
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"type":"ErrorResponse","error":{"status":429,"meta":{"rate_limit":1,"quota_limit":2000,"quota_current":4},"code":"RATE_LIMITED"}}`))
				return
			}
			retriedAt.Store(time.Now().UnixNano())
			_, _ = w.Write([]byte(`{"type":"search","web":{"results":[{"title":"B","url":"https://b.example/1","description":"heat pumps from b"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"type":"search","web":{"results":[{"title":"A","url":"https://a.example/1","description":"heat pumps from a"}]}}`))
	}))
	t.Cleanup(sv.Close)
	st := newSearchTools(sv.URL, "", 0)
	st.Engine = NewBraveClient(sv.URL, "k", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
	a, b := "a"+strings.Repeat("x", 300)+".example", "b"+strings.Repeat("x", 300)+".example"
	// engineSearch is where Search meets the limit, with the domains it
	// scopes the run to.
	got, _, err := st.engineSearch(context.Background(), "heat pumps", []string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	urls := map[string]bool{}
	for _, r := range got {
		urls[r.URL] = true
	}
	if !urls["https://a.example/1"] || !urls["https://b.example/1"] {
		t.Errorf("results %v, want both parts'", urls)
	}
	if retriedAt.Load() == 0 {
		t.Fatal("the refused part was never sent again")
	}
	if wait := time.Duration(retriedAt.Load() - refusedAt.Load()); wait < 1900*time.Millisecond {
		t.Errorf("the refused part was sent again after %v, inside the limit's 2s pause", wait)
	}
	if got := st.Limiter.Limit(); got >= 3 {
		t.Errorf("limit = %d after Brave's 429, want it lowered", got)
	}
	// Three requests: part a, part b refused, the same part b once more.
	if len(sent) != 3 || sent[2] != sent[1] || !strings.Contains(sent[1], "site:b") || !strings.Contains(sent[0], "site:a") {
		t.Errorf("queries sent %q, want part a, part b, and part b again unchanged", sent)
	}
}
