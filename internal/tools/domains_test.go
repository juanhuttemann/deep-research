package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// An empty probe's wait for a throttled engine is real time; no test double
// throttles.
func init() { probeRetryWait = 0 }

func TestParseDomainsNormalisesEachEntry(t *testing.T) {
	got, err := ParseDomains([]string{"Go.dev, https://www.pkg.go.dev/std?x=1", "go.dev\nexample.com/docs/", "  "})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"go.dev", "pkg.go.dev", "example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("ParseDomains = %v, want %v", got, want)
	}
	if got, err := ParseDomains(nil); err != nil || got != nil {
		t.Errorf("an empty list = %v, %v; want nothing and no error", got, err)
	}
}

// The scraper behind the list may sit inside a private network, so the list
// is held to the rule a scrape target is.
func TestParseDomainsRefusesWhatIsNotAPublicName(t *testing.T) {
	for _, in := range []string{"localhost", "127.0.0.1", "10.0.0.5", "jenkins", "metadata.google.internal", "http://127.1/", "ftp://", "[::1]"} {
		if _, err := ParseDomains([]string{in}); !errors.Is(err, ErrSearchConfig) {
			t.Errorf("ParseDomains(%q) err = %v, want a search setting error", in, err)
		}
	}
}

func TestParseDomainsCapsTheList(t *testing.T) {
	var many []string
	for i := range maxDomains + 1 {
		many = append(many, strings.Repeat("a", i+1)+".com")
	}
	if _, err := ParseDomains(many); err == nil {
		t.Errorf("%d domains accepted; SearXNG would scope to only the first few", len(many))
	}
}

func TestInDomainsMatchesSubdomainsNotLookAlikes(t *testing.T) {
	d := []string{"example.com"}
	for u, want := range map[string]bool{
		"https://example.com/a":         true,
		"https://docs.example.com/a":    true,
		"https://EXAMPLE.com:8443/":     true,
		"https://notexample.com/":       false,
		"https://example.com.evil.net/": false,
		"not a url":                     false,
		"https://evil.net/?example.com": false,
	} {
		if got := InDomains(u, d); got != want {
			t.Errorf("InDomains(%q) = %v, want %v", u, got, want)
		}
	}
}

// recordingEngine answers every query with the same results and keeps the
// queries it was sent.
type recordingEngine struct {
	name    string // searxng when empty
	mu      sync.Mutex
	queries []string
	results []SearchResult
	err     error
}

func (e *recordingEngine) Name() string {
	if e.name != "" {
		return e.name
	}
	return "searxng"
}

func (e *recordingEngine) Search(_ context.Context, q string) ([]SearchResult, error) {
	e.mu.Lock()
	e.queries = append(e.queries, q)
	e.mu.Unlock()
	return e.results, e.err
}

func TestSearchScopesTheQueryAndDropsResultsOffTheList(t *testing.T) {
	eng := &recordingEngine{results: []SearchResult{
		{Title: "Generics tutorial", URL: "https://go.dev/doc/tutorial/generics", Content: "generics type parameters"},
		{Title: "Generics in Go", URL: "https://blog.example.net/generics", Content: "generics type parameters"},
		{Title: "Constraints", URL: "https://pkg.go.dev/golang.org/x/exp/constraints", Content: "generics type parameters"},
	}}
	st := &SearchTools{Engine: eng, MaxURLsPerQuery: 5, Domains: []string{"go.dev"}}
	res, err := st.Search(context.Background(), "go generics", []string{"generics"})
	if err != nil {
		t.Fatal(err)
	}
	if q := eng.queries[0]; q != "go generics site:go.dev" {
		t.Errorf("query = %q, want the site: operator appended", q)
	}
	for _, f := range res.Findings {
		if !InDomains(f.URL, st.Domains) {
			t.Errorf("finding %s is off the domain list", f.URL)
		}
	}
	if len(res.Findings) != 2 {
		t.Errorf("findings = %d, want the two on go.dev and its subdomain", len(res.Findings))
	}
	// Off the list is not off-topic: reporting it so would rest a healthy
	// SearXNG instance for answering the open web.
	if len(res.Skipped) != 0 {
		t.Errorf("skipped = %+v, want none", res.Skipped)
	}
}

func TestSiteFilterGroupsSeveralDomains(t *testing.T) {
	if got := siteFilter([]string{"a.com", "b.org"}); got != "(site:a.com OR site:b.org)" {
		t.Errorf("siteFilter = %q", got)
	}
}

func TestHostedEnginesScopeThroughTheirOwnParameter(t *testing.T) {
	for name, tc := range map[string]struct {
		search func(url string) DomainSearcher
		key    string
	}{
		"exa":    {func(u string) DomainSearcher { return NewExaClient(u, "k", 0) }, "includeDomains"},
		"tavily": {func(u string) DomainSearcher { return NewTavilyClient(u, "k", 0) }, "include_domains"},
	} {
		sv, bodies, _ := newHostedServer(t, http.StatusOK, map[string]string{"/search": `{"results":[]}`})
		if _, err := tc.search(sv.URL).SearchIn(context.Background(), "q", []string{"go.dev"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, _ := json.Marshal((*bodies)[0][tc.key])
		if string(got) != `["go.dev"]` {
			t.Errorf("%s: %s = %s, want [\"go.dev\"]", name, tc.key, got)
		}
		if q := (*bodies)[0]["query"]; q != "q" {
			t.Errorf("%s: query = %v, want it untouched", name, q)
		}
	}
}

// pageScraper answers each URL from a table: text, or an error.
type pageScraper map[string]any

func (p pageScraper) Name() string { return "pages" }

func (p pageScraper) ScrapeURL(_ context.Context, u string) (*ScrapedContent, error) {
	switch v := p[u].(type) {
	case string:
		return &ScrapedContent{URL: u, Content: v}, nil
	case error:
		return nil, v
	}
	return nil, &httpError{Code: http.StatusNotFound}
}

func TestCheckDomainsClassifiesEachDomain(t *testing.T) {
	long := strings.Repeat("documentation ", 40)
	eng := &recordingEngine{results: []SearchResult{
		{URL: "https://good.com/a", Content: "snippet"},
		{URL: "https://walled.com/a", Content: "snippet"},
		{URL: "https://thin.com/a"},
	}}
	sc := pageScraper{
		"https://good.com/a":   long,
		"https://walled.com/a": &httpError{Code: http.StatusForbidden},
		"https://thin.com/a":   "Please enable JavaScript",
		"https://unseen.com/":  long,
	}
	st := &SearchTools{Engine: eng, Scraper: sc, ScrapeParallelism: 2}
	got := st.CheckDomains(context.Background(), []string{"good.com", "walled.com", "thin.com", "unseen.com"})
	// walled.com refuses the scraper but its snippet survives, as a run keeps
	// it; thin.com has no snippet to fall back on.
	want := []string{DomainOK, DomainSnippetOnly, DomainUnreadable, DomainUnindexed}
	for i, c := range got {
		if c.Status != want[i] {
			t.Errorf("%s: status %q (%s), want %q", c.Domain, c.Status, c.Detail, want[i])
		}
	}
	if !got[0].Usable() || got[0].Pages != 1 || got[0].Sample != "https://good.com/a" || got[0].Chars < minExtracted {
		t.Errorf("good.com = %+v", got[0])
	}
	if !strings.Contains(got[1].Detail, "403") {
		t.Errorf("walled.com detail = %q, want the status", got[1].Detail)
	}
	if !strings.Contains(got[3].Detail, "home page loads") {
		t.Errorf("unseen.com detail = %q, want it told apart from a site that is down", got[3].Detail)
	}
	for _, q := range eng.queries {
		if !strings.Contains(q, "site:") {
			t.Errorf("probe %q was not scoped to its domain", q)
		}
	}
}

func TestCheckDomainsWithoutAScraperIsSnippetOnly(t *testing.T) {
	eng := &recordingEngine{results: []SearchResult{{URL: "https://go.dev/doc", Content: "snippet"}}}
	got := (&SearchTools{Engine: eng}).CheckDomains(context.Background(), []string{"go.dev"})
	if got[0].Status != DomainSnippetOnly || !got[0].Usable() {
		t.Errorf("check = %+v, want a usable snippet-only domain", got[0])
	}
}

func TestCheckDomainsReportsAFailedSearch(t *testing.T) {
	eng := &recordingEngine{err: &httpError{Code: http.StatusTooManyRequests}}
	got := (&SearchTools{Engine: eng}).CheckDomains(context.Background(), []string{"go.dev"})
	if got[0].Status != DomainSearchFail || got[0].Usable() {
		t.Errorf("check = %+v, want an unusable search failure", got[0])
	}
}

// A real SearXNG receives the scoped query in q.
func TestSearXNGReceivesTheSiteOperator(t *testing.T) {
	var q string
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	t.Cleanup(sv.Close)
	st := newSearchTools(sv.URL, "", 0)
	st.Domains = []string{"a.com", "b.org"}
	if _, err := st.Search(context.Background(), "heat pumps", nil); err != nil {
		t.Fatal(err)
	}
	if q != "heat pumps (site:a.com OR site:b.org)" {
		t.Errorf("q = %q", q)
	}
}

// Leads is the planner's look at the web: it must not read pages, must keep
// to the source list, and must stop at n.
func TestLeadsReadsNoPageAndKeepsToTheList(t *testing.T) {
	eng := &recordingEngine{results: []SearchResult{
		{Title: "a", URL: "https://go.dev/a"},
		{Title: "a again", URL: "https://go.dev/a"},
		{Title: "off", URL: "https://blog.example.net/b"},
		{Title: "b", URL: "https://go.dev/b"},
		{Title: "c", URL: "https://go.dev/c"},
	}}
	st := &SearchTools{Engine: eng, Domains: []string{"go.dev"}}
	got, err := st.Leads(context.Background(), "go", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].URL != "https://go.dev/a" || got[1].URL != "https://go.dev/b" {
		t.Errorf("leads = %+v, want a and b", got)
	}
}

// newPartialSearXNGServer serves SearXNG JSON responses where unresponsive
// upstream engines always appear alongside results from healthy engines (by
// query substring). It records every q received.
func newPartialSearXNGServer(t *testing.T, bySite map[string][]map[string]any, unresponsive [][]string) (*httptest.Server, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var queries []string
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		results := []map[string]any{}
		for site, res := range bySite {
			if strings.Contains(q, "site:"+site) {
				results = res
				break
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results":              results,
			"unresponsive_engines": unresponsive,
		})
	}))
	t.Cleanup(sv.Close)
	return sv, &queries, &mu
}

func TestCheckDomainsDisambiguatesPartialUnresponsiveJSON(t *testing.T) {
	sv, queries, mu := newPartialSearXNGServer(t,
		map[string][]map[string]any{
			"w3.org": {{"title": "W3C", "url": "https://www.w3.org/standards/", "content": "web standards"}},
		},
		[][]string{
			{"google", "Suspended: too many requests"},
			{"duckduckgo", "CAPTCHA"},
		},
	)
	st := newSearchTools(sv.URL, "", 0)
	st.Scraper = pageScraper{
		"https://unseen1.example/": strings.Repeat("page text ", 30),
	}
	st.ScrapeParallelism = 2

	got := st.CheckDomains(context.Background(), []string{"unseen1.example", "unseen2.example"})
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	for i, c := range got {
		if c.Status != DomainUnindexed || c.SearchErr() != nil {
			t.Errorf("got[%d] = %+v (searchErr=%v), want unindexed with nil searchErr", i, c, c.SearchErr())
		}
		if !strings.Contains(c.Detail, "asked twice (2 upstream engines unresponsive)") {
			t.Errorf("got[%d].Detail = %q, want unresponsive engine count note", i, c.Detail)
		}
	}
	if !strings.Contains(got[0].Detail, "though its home page loads") {
		t.Errorf("unseen1 detail = %q, want home page loads note", got[0].Detail)
	}
	if !strings.Contains(got[1].Detail, "home page did not load") {
		t.Errorf("unseen2 detail = %q, want home page failed note", got[1].Detail)
	}

	mu.Lock()
	defer mu.Unlock()
	canaryHits := 0
	for _, q := range *queries {
		if strings.Contains(q, "site:w3.org") {
			canaryHits++
		}
	}
	if canaryHits != 1 {
		t.Errorf("canary hits = %d (queries: %v), want exactly 1", canaryHits, *queries)
	}
	if len(*queries) != 5 {
		t.Errorf("total queries = %d (%v), want 2 per unindexed domain + 1 canary", len(*queries), *queries)
	}
}

func TestCheckDomainsDisambiguatesPartialUnresponsiveHTML(t *testing.T) {
	var mu sync.Mutex
	var htmlQueries []string
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		q := r.URL.Query().Get("q")
		mu.Lock()
		htmlQueries = append(htmlQueries, q)
		mu.Unlock()
		urlsBlock := `<div class="dialog-error-block" role="alert"><p>No results were found.</p></div>`
		if strings.Contains(q, "site:w3.org") {
			urlsBlock = `<article class="result"><h3><a href="https://www.w3.org/standards/">W3C</a></h3><p class="content">standards</p></article>`
		}
		page := `<html><body><div id="results"><div id="sidebar"><div id="engines_msg"><details open>` +
			`<table class="engine-stats" id="engines_msg-table">` +
			`<tr><td class="engine-name"><a href="/stats?engine=google">google</a></td><td class="response-error">Suspended: too many requests</td></tr>` +
			`<tr><td class="engine-name"><a href="/stats?engine=yahoo">yahoo</a></td><td class="response-time"><div class="bar-chart-value">0.3</div></td></tr>` +
			`</table></details></div></div><div id="urls" role="main">` + urlsBlock + `</div></div></body></html>`
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(sv.Close)

	st := newSearchTools(sv.URL, "", 0)
	got := st.CheckDomains(context.Background(), []string{"unseen.example"})
	if got[0].Status != DomainUnindexed || got[0].SearchErr() != nil {
		t.Fatalf("check = %+v (searchErr=%v), want unindexed", got[0], got[0].SearchErr())
	}
	if !strings.Contains(got[0].Detail, "asked twice (1 upstream engine unresponsive)") {
		t.Errorf("detail = %q, want singular unresponsive engine note", got[0].Detail)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(htmlQueries) != 3 {
		t.Errorf("html queries = %v, want 2 domain probes + 1 canary", htmlQueries)
	}
}

func TestCheckDomainsSiblingSuccessSkipsCanary(t *testing.T) {
	sv, queries, mu := newPartialSearXNGServer(t,
		map[string][]map[string]any{
			"indexed.example": {{"title": "Docs", "url": "https://indexed.example/docs", "content": "snippet"}},
		},
		// Non-rate-limited upstream failure (CAPTCHA only): still retried once
		// and disambiguated via sibling success without spending a canary.
		[][]string{{"duckduckgo", "CAPTCHA"}},
	)
	st := newSearchTools(sv.URL, "", 0)
	got := st.CheckDomains(context.Background(), []string{"indexed.example", "unseen.example"})
	if got[0].Status != DomainSnippetOnly || got[0].Pages != 1 {
		t.Errorf("indexed.example = %+v, want snippet-only with 1 page", got[0])
	}
	if got[1].Status != DomainUnindexed || got[1].SearchErr() != nil {
		t.Errorf("unseen.example = %+v, want unindexed", got[1])
	}
	if !strings.Contains(got[1].Detail, "(1 upstream engine unresponsive)") {
		t.Errorf("unseen.example detail = %q, want 1 upstream engine note", got[1].Detail)
	}

	mu.Lock()
	defer mu.Unlock()
	unseenHits := 0
	for _, q := range *queries {
		if strings.Contains(q, "site:w3.org") || strings.Contains(q, "site:iana.org") {
			t.Errorf("unexpected canary query %q when sibling succeeded", q)
		}
		if strings.Contains(q, "site:unseen.example") {
			unseenHits++
		}
	}
	if unseenHits != 2 {
		t.Errorf("unseen.example probed %d times, want 2 (retried on CAPTCHA enginesDownError)", unseenHits)
	}
}

func TestCheckDomainsCanaryRejectsOffDomainResults(t *testing.T) {
	// If only a non-site: engine (like Wikipedia) answers the canary with an
	// off-domain URL while web engines are suspended, the canary must fail and
	// the checked domain must stay search-failed.
	sv, _, _ := newPartialSearXNGServer(t,
		map[string][]map[string]any{
			"w3.org": {{"title": "W3C", "url": "https://en.wikipedia.org/wiki/W3C", "content": "wiki"}},
		},
		[][]string{{"google", "Suspended: too many requests"}},
	)
	st := newSearchTools(sv.URL, "", 0)
	got := st.CheckDomains(context.Background(), []string{"indexed.example"})
	if got[0].Status != DomainSearchFail || SearchStatus(got[0].SearchErr()) != "rate-limited" {
		t.Errorf("check = %+v (status=%q), want search-failed rate-limited", got[0], SearchStatus(got[0].SearchErr()))
	}
}

func TestCheckDomainsCanaryFallbackWhenPrimaryInBatch(t *testing.T) {
	sv, queries, mu := newPartialSearXNGServer(t,
		map[string][]map[string]any{
			"iana.org": {{"title": "IANA", "url": "https://www.iana.org/domains", "content": "domains"}},
		},
		[][]string{{"google", "Suspended: too many requests"}},
	)
	st := newSearchTools(sv.URL, "", 0)
	got := st.CheckDomains(context.Background(), []string{"w3.org"})
	if got[0].Status != DomainUnindexed {
		t.Fatalf("check = %+v, want unindexed via fallback canary iana.org", got[0])
	}
	mu.Lock()
	ianaHits := 0
	for _, q := range *queries {
		if strings.Contains(q, "site:iana.org") {
			ianaHits++
		}
	}
	mu.Unlock()
	if ianaHits != 1 {
		t.Errorf("iana.org canary hits = %d, want 1", ianaHits)
	}

	// When every canary domain is itself in the failing batch, no canary runs
	// and all stay search-failed.
	svDown, queriesDown, muDown := newPartialSearXNGServer(t, nil, [][]string{{"google", "Suspended: too many requests"}})
	stDown := newSearchTools(svDown.URL, "", 0)
	gotDown := stDown.CheckDomains(context.Background(), []string{"w3.org", "iana.org"})
	for i, c := range gotDown {
		if c.Status != DomainSearchFail {
			t.Errorf("gotDown[%d] = %+v, want search-failed", i, c)
		}
	}
	muDown.Lock()
	defer muDown.Unlock()
	if len(*queriesDown) != 4 {
		t.Errorf("queries = %v, want 2 probes per domain and 0 canary probes", *queriesDown)
	}
}

type scriptedEngine struct {
	fn func(query string) ([]SearchResult, error)
}

func (e scriptedEngine) Name() string { return EngineSearXNG }

func (e scriptedEngine) Search(_ context.Context, query string) ([]SearchResult, error) {
	return e.fn(query)
}

func TestCheckDomainsDoesNotReclassifyRestingPoolError(t *testing.T) {
	resting := &poolError{
		total:   2,
		skipped: 2,
		errs:    []error{newEnginesDown([][]string{{"google", "Suspended: too many requests"}})},
	}
	st := &SearchTools{
		Engine: scriptedEngine{fn: func(q string) ([]SearchResult, error) {
			if strings.Contains(q, "site:indexed.example") {
				return []SearchResult{{URL: "https://indexed.example/a", Content: "snippet"}}, nil
			}
			return nil, resting
		}},
	}
	got := st.CheckDomains(context.Background(), []string{"indexed.example", "skipped.example"})
	if got[0].Status != DomainSnippetOnly {
		t.Fatalf("indexed.example = %+v, want snippet-only", got[0])
	}
	if got[1].Status != DomainSearchFail || !SearchResting(got[1].SearchErr()) {
		t.Errorf("skipped.example = %+v (resting=%v), want search-failed with resting error", got[1], SearchResting(got[1].SearchErr()))
	}
}

// A pool holding one engines-down answer among other failures never searched
// the site on most instances: the domain stays search-failed, even with a
// sibling that found pages. Only a pool whose every instance answered with its
// engines down is reclassified, as a single instance is.
func TestCheckDomainsReclassifiesOnlyAnAllEnginesDownPool(t *testing.T) {
	down := func() error { return newEnginesDown([][]string{{"google", "Suspended: too many requests"}}) }
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"one down, others refused", &poolError{total: 3, errs: []error{
			down(), &httpError{Code: http.StatusForbidden}, &httpError{Code: http.StatusTooManyRequests},
		}}, DomainSearchFail},
		{"one down, one resting from a refusal", &poolError{total: 2, skipped: 1, errs: []error{
			down(), &httpError{Code: http.StatusForbidden},
		}}, DomainSearchFail},
		{"deadline before the last instance", &poolError{total: 3, errs: []error{down(), down()}}, DomainSearchFail},
		{"every instance down", &poolError{total: 2, errs: []error{down(), down()}}, DomainUnindexed},
		{"down, one resting from being down", &poolError{total: 2, skipped: 1, errs: []error{down(), down()}}, DomainUnindexed},
		{"single instance down", down(), DomainUnindexed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &SearchTools{
				Engine: scriptedEngine{fn: func(q string) ([]SearchResult, error) {
					if strings.Contains(q, "site:indexed.example") {
						return []SearchResult{{URL: "https://indexed.example/a", Content: "snippet"}}, nil
					}
					return nil, tc.err
				}},
			}
			got := st.CheckDomains(context.Background(), []string{"indexed.example", "unseen.example"})
			if got[0].Status != DomainSnippetOnly {
				t.Fatalf("indexed.example = %+v, want snippet-only", got[0])
			}
			if got[1].Status != tc.want {
				t.Errorf("unseen.example = %+v, want %s", got[1], tc.want)
			}
			if tc.want == DomainSearchFail && got[1].SearchErr() != tc.err {
				t.Errorf("unseen.example searchErr = %v, want the pool's error kept", got[1].SearchErr())
			}
		})
	}
}
