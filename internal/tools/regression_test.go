package tools

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/juanhuttemann/deep-research/internal/limit"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// Live Firecrawl returned HTTP 200 and success:true for a target page that
// returned 404. The target's metadata.statusCode must govern source quality.
func TestFirecrawlTargetErrorsKeepOnlySearchSnippet(t *testing.T) {
	for _, code := range []int{403, 404, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			sx := newSearXNGServer(t, []map[string]any{{"title": "Original result", "url": "https://example.com/missing", "content": "Search snippet"}})
			defer sx.Close()
			fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"success":true,"data":{"markdown":"Error page","metadata":{"title":"Error","statusCode":%d,"error":"Target failed"}}}`, code)
			}))
			defer fc.Close()
			got, err := newSearchTools(sx.URL, fc.URL, 0).Search(context.Background(), "q", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Signals) != 1 || got.Signals[0].Status != "degraded" || got.Signals[0].Code != fmt.Sprint(code) {
				t.Errorf("target failure counted as fetched: %+v", got.Signals)
			}
			if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Title != "Original result" {
				t.Errorf("error page replaced search evidence: %+v", got.Findings)
			}
		})
	}
}

// The per-query budget used to be applied to the engines' own ranking, so a
// run whose top results were noise spent every slot before reaching the pages
// that answered the question — and then scraped, counted and cited the noise.
func TestSearchSpendsBudgetOnRelevantResults(t *testing.T) {
	sx := newSearXNGServer(t, []map[string]any{
		{"title": "Wholesale nursery price list", "url": "https://viveros.example/1", "content": "Average wholesale prices for cut stems, updated weekly"},
		{"title": "Woodworking channel uploads", "url": "https://clips.example/2", "content": "Short builds filmed in a small garage workshop"},
		{"title": "The sync package, end to end", "url": "https://gosnippets.example/3", "content": "sync.Mutex and sync.RWMutex explained"},
		{"title": "Locking in Go, with examples", "url": "https://gophernotes.example/4", "content": "sync.RWMutex allows many readers"},
	})
	fc := newFirecrawlServer(t)
	tools := newSearchTools(sx.URL, fc.URL, 0)
	tools.MaxURLsPerQuery = 2

	got, err := tools.Search(context.Background(), "What are the trade-offs between sync.Mutex and sync.RWMutex in Go?",
		[]string{"Mutex", "RWMutex"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Findings) != 2 {
		t.Fatalf("fetched %d sources, want the 2-source budget: %+v", len(got.Findings), got.Findings)
	}
	for _, f := range got.Findings {
		if f.URL != "https://gosnippets.example/3" && f.URL != "https://gophernotes.example/4" {
			t.Errorf("budget spent on off-topic source %s", f.URL)
		}
	}
	// The noise must be reported, not silently dropped: a run that quietly
	// discards most of what it found looks identical to one that found little.
	if len(got.Skipped) != 2 {
		t.Fatalf("skipped %d off-topic results, want 2: %+v", len(got.Skipped), got.Skipped)
	}
	for _, s := range got.Skipped {
		if s.URL != "https://viveros.example/1" && s.URL != "https://clips.example/2" {
			t.Errorf("relevant source reported as off-topic: %s", s.URL)
		}
		if s.Domain == "" {
			t.Errorf("skipped source has no domain: %+v", s)
		}
	}
	if len(got.Signals) != len(got.Findings) {
		t.Errorf("signals no longer align with findings: %d vs %d", len(got.Signals), len(got.Findings))
	}
}

// Firecrawl fetches whatever URL a search result — or, in LLM-search mode, a
// model — hands it, from inside the network that runs it. Without a check on
// the target, search results are an input channel to the scraper's own
// loopback interface, its LAN and the cloud metadata service.
func TestScraperRefusesNonPublicTargets(t *testing.T) {
	var requested int
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested++
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"secret"}}`)
	}))
	defer fc.Close()
	client := &FirecrawlClient{BaseURL: fc.URL, HTTPClient: fc.Client(), ContentLimit: 1000}

	for _, target := range []string{
		"http://127.0.0.1/admin",
		"http://localhost:8080/",
		"http://[::1]/",
		"http://169.254.169.254/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://10.0.0.5/internal",
		"http://192.168.1.1/",
		"file:///etc/passwd",
		"gopher://example.com/",
		// Integer-encoded 127.0.0.1, and an intranet name a search engine
		// could never have returned.
		"http://2130706433/",
		"http://0x7f000001/",
		"http://jenkins/job/deploy",
		// Short and octal dotted forms: not an IP to net.ParseIP, but the
		// scraper's URL parser normalises each to a private address.
		"http://127.1/",
		"http://127.0.1/",
		"http://10.1/",
		"http://192.168.1/",
		"http://0177.0.0.1/",
		"http://127.0.0.0x1/",
	} {
		t.Run(target, func(t *testing.T) {
			_, err := client.ScrapeURL(context.Background(), target)
			if err == nil {
				t.Fatalf("scraped %s", target)
			}
			if code := scrapeCode(err); code != "blocked" {
				t.Errorf("signal code %q, want \"blocked\" — a target that never reached the network has no HTTP status", code)
			}
		})
	}
	if requested != 0 {
		t.Errorf("%d blocked target(s) still reached the scraper", requested)
	}
}

// The filter must not touch ordinary pages: a public URL is scraped exactly
// as before.
func TestScraperStillFetchesPublicTargets(t *testing.T) {
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"page text","metadata":{"title":"Page"}}}`)
	}))
	defer fc.Close()
	client := &FirecrawlClient{BaseURL: fc.URL, HTTPClient: fc.Client(), ContentLimit: 1000}
	got, err := client.ScrapeURL(context.Background(), "https://example.com/article")
	if err != nil {
		t.Fatalf("public target refused: %v", err)
	}
	if got.Content != "page text" || got.Title != "Page" {
		t.Errorf("unexpected scrape result: %+v", got)
	}
}

// Firecrawl answers success:true with empty markdown for JS-only pages, PDFs
// and paywalls. The empty body replaced the search snippet and the source was
// labelled a clean fetch.
func TestBlankScrapeKeepsTheSnippet(t *testing.T) {
	sx := newSearXNGServer(t, []map[string]any{{"title": "T", "url": "https://example.com/js", "content": "Search snippet"}})
	defer sx.Close()
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"  \n","metadata":{"title":"Loading…","statusCode":200}}}`)
	}))
	defer fc.Close()
	got, err := newSearchTools(sx.URL, fc.URL, 0).Search(context.Background(), "q", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Findings) != 1 || got.Findings[0].Content != "Search snippet" || got.Findings[0].Title != "T" {
		t.Errorf("blank scrape replaced the snippet: %+v", got.Findings)
	}
	if len(got.Signals) != 1 || got.Signals[0].Status != "degraded" || got.Signals[0].Code != "empty" {
		t.Errorf("blank scrape signal = %+v, want degraded/empty", got.Signals)
	}
}

// Relevance was scored on the query's own words, split by an ASCII pattern and
// filtered through an English stopword list. A Japanese question glued to an
// English facet was judged on the facet's words alone, so every Japanese page
// was off-topic and the run came back empty; a query in Japanese alone yielded
// no terms and was never judged at all. Planner terms need no word boundaries.
func TestRelevanceJudgesCJKResults(t *testing.T) {
	in := []SearchResult{
		{Title: "東京の天気予報", URL: "https://weather.example/tokyo", Content: "今日は晴れ、明日は雨の予報です。"},
		{Title: "量子誤り訂正の現状", URL: "https://qc.example/qec", Content: "表面符号のしきい値と実機での課題を解説します。"},
	}
	kept, skipped := rankByRelevance(in, []string{"量子誤り訂正", "表面符号"})
	if len(kept) != 1 || kept[0].URL != "https://qc.example/qec" {
		t.Errorf("kept %+v, want only the error-correction page", kept)
	}
	if len(skipped) != 1 || skipped[0].URL != "https://weather.example/tokyo" {
		t.Errorf("skipped %+v, want the weather page", skipped)
	}
}

// The ASCII pattern split "energía" into "energ" and "España" into "espa",
// and page titles routinely drop accents altogether: a Spanish question
// matched its own sources on fragments, or not at all.
func TestRelevanceMatchesAcrossAccents(t *testing.T) {
	terms := []string{"energía nuclear", "España"}
	for _, title := range []string{
		"Cuales Son Las Ventajas De La Energia Nuclear En Espana",
		"ENERGÍA NUCLEAR EN ESPAÑA",
	} {
		if got := relevance(foldAll(terms), title, ""); got != 1 {
			t.Errorf("%q scored %.2f against %q, want 1", title, got, terms)
		}
	}
}

// A documentation page scraped to Markdown opened with ~5 KB of cookie dialog
// and navigation, and the prompt kept the page's opening: the model got the
// consent text and never the section that answered the query.
func TestExcerptReachesPastAPagesOpeningBoilerplate(t *testing.T) {
	cookie := "We use essential cookies and similar tools that are necessary to provide our site and services.\n\n"
	answer := "WidgetDB integrates with Application Auto Scaling to add and remove nodes automatically."
	page := strings.Repeat(cookie, 60) + "## Scaling\n\n" + answer + "\n\n" + strings.Repeat("See also the release notes.\n\n", 40)

	got := ExcerptFor(page, []string{"WidgetDB automatic node scaling"}, nil, 1500)
	if !strings.Contains(got, answer) {
		t.Errorf("excerpt missed the answering passage:\n%s", got)
	}
	if strings.Contains(got, "cookies") {
		t.Errorf("excerpt kept the cookie dialog:\n%s", got)
	}
	if len(got) > 1500 {
		t.Errorf("excerpt is %d bytes, over the 1500 limit", len(got))
	}
}

// A price from a pricing page's durability section reached the model as a
// price for every engine: the section heading ("Durability") and the sentence
// under it that names the one engine it applies to were cut away, and the
// report quoted it as a cost of another engine.
func TestExcerptKeepsThePassagesSectionScope(t *testing.T) {
	filler := strings.Repeat("General notes about the service and its console.\n\n", 30)
	page := filler +
		"On-demand nodes\n---------------\n\nEngineB nodes are billed per node-hour.\n\n" + filler +
		"Durability\n----------\n\n" +
		"Durability is a feature available with EngineA 9.0, allowing you to use the cache as a persistent" +
		" data store with microsecond read latency, and it is described at length in the guide for" +
		" operators who plan capacity for write-heavy workloads across several availability zones.\n\n" +
		"**Pricing**  \nSynchronous writes are priced at 18% on top of the standard node-hour price.\n\n" + filler

	got := ExcerptFor(page, []string{"EngineB node pricing synchronous writes"}, nil, 1500)
	if !strings.Contains(got, "18%") {
		t.Fatalf("excerpt missed the priced passage:\n%s", got)
	}
	if !strings.Contains(got, "Durability is a feature available with EngineA 9.0") {
		t.Errorf("the 18%% price came without the sentence naming its engine:\n%s", got)
	}
	if len(got) > 1500 {
		t.Errorf("excerpt is %d bytes, over the limit", len(got))
	}
}

// A page another search had already read was scraped again and took one of
// this search's slots, so the search came back one new page short.
func TestSearchSkipsPagesTheRunHasBeforeTheBudget(t *testing.T) {
	sx := newSearXNGServer(t, []map[string]any{
		{"url": "https://a.example/1", "title": "A", "content": "a"},
		{"url": "https://b.example/2", "title": "B", "content": "b"},
		{"url": "https://c.example/3", "title": "C", "content": "c"},
	})
	var mu sync.Mutex
	var scraped []string
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL string `json:"url"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		scraped = append(scraped, req.URL)
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"markdown": "body", "title": "T"}})
	}))
	defer fc.Close()

	st := newSearchTools(sx.URL, fc.URL, 5*time.Second)
	st.MaxURLsPerQuery = 2
	st.Skip = func(url string) bool { return url == "https://a.example/1" }
	res, err := st.Search(context.Background(), "q", nil)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(scraped)
	if !slices.Equal(scraped, []string{"https://b.example/2", "https://c.example/3"}) {
		t.Errorf("scraped %v, want the two pages the run does not have", scraped)
	}
	if len(res.Known) != 1 || res.Known[0].URL != "https://a.example/1" {
		t.Errorf("known = %+v, want the skipped page reported", res.Known)
	}
}

func TestTransientDiscoveryFailureDoesNotPoisonLaterQueries(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"instances":{"https://search.example":{"network_type":"normal","http":{"status_code":200},"timing":{"search":{"success_percentage":100}}}}}`)
	}))
	defer srv.Close()
	c := NewSearXNGClient("auto", time.Second)
	c.discover = func(ctx context.Context) ([]string, error) { return DiscoverInstances(ctx, c.HTTPClient, srv.URL) }
	if _, err := c.candidates(context.Background()); err == nil {
		t.Fatalf("first discovery should fail")
	}
	for range 2 {
		got, err := c.candidates(context.Background())
		if err != nil || len(got) != 1 || got[0].url != "https://search.example" {
			t.Fatalf("later discovery: %v, %v", got, err)
		}
	}
	if attempts != 2 {
		t.Fatalf("discovery attempts = %d, want 2 with success cached", attempts)
	}
}

func TestCancelledDiscoveryDoesNotPoisonLaterQueries(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		c := NewSearXNGClient("auto", time.Second)
		attempts := 0
		c.discover = func(context.Context) ([]string, error) {
			attempts++
			if attempts == 1 {
				return nil, cause
			}
			return []string{"https://search.example"}, nil
		}
		if _, err := c.candidates(context.Background()); !errors.Is(err, cause) {
			t.Fatalf("lost discovery cancellation: %v", err)
		}
		if _, err := c.candidates(context.Background()); err != nil {
			t.Fatalf("later query still failed: %v", err)
		}
	}
}

func TestCanonicalURLDoesNotCountDefaultPortsAsDifferentSources(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"HTTP://EXAMPLE.COM:80/x", "https://example.com/x"},
		{"HTTPS://EXAMPLE.COM:443/x", "https://example.com/x"},
		{"http://example.com:443/x", "http://example.com:443/x"},
		{"https://example.com:8443/x", "https://example.com:8443/x"},
		{"http://[2001:db8::1]:80/x", "https://[2001:db8::1]/x"},
		{"https://[2001:db8::1]:443/x", "https://[2001:db8::1]/x"},
		{"https://[2001:db8::1]:8443/x", "https://[2001:db8::1]:8443/x"},
	} {
		if got := CanonicalURL(tc.raw); got != tc.want {
			t.Errorf("CanonicalURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFirecrawlTrailingSlashDoesNotProduceADoubledAPIPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/scrape" {
			t.Errorf("scrape path = %q, want /v2/scrape", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"page text","metadata":{"statusCode":200}}}`)
	}))
	defer srv.Close()
	for _, suffix := range []string{"", "/", "///"} {
		c := NewFirecrawlClient(srv.URL+suffix, time.Second)
		got, err := c.ScrapeURL(context.Background(), "https://example.com")
		if err != nil || got.Content != "page text" {
			t.Fatalf("suffix %q scrape: %+v, %v", suffix, got, err)
		}
	}
}

type queryDeadlineTransport func(*http.Request) (*http.Response, error)

func (f queryDeadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSearchFallbackDoesNotResetTheWholeQueryDeadline(t *testing.T) {
	c := NewSearXNGClient("https://first.example,https://second.example", time.Second)
	var deadlines []time.Time
	c.HTTPClient = &http.Client{Transport: queryDeadlineTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatalf("search request has no whole-query deadline")
		}
		deadlines = append(deadlines, deadline)
		status, body := http.StatusServiceUnavailable, "unavailable"
		if len(deadlines) == 2 {
			status, body = http.StatusOK, `{"results":[{"title":"Result","url":"https://source.example","content":"text"}]}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	got, err := c.Search(context.Background(), "q")
	if err != nil || len(got) != 1 {
		t.Fatalf("fallback search: %v, %v", got, err)
	}
	if len(deadlines) != 2 || !deadlines[0].Equal(deadlines[1]) {
		t.Fatalf("fallback reset query deadline: %v", deadlines)
	}
	if time.Until(deadlines[0]) > maxQueryTimeout {
		t.Fatalf("query exceeded its total budget: %v", deadlines[0])
	}
}

func TestSearchDiscoveryUsesTheShorterCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	c := NewSearXNGClient("auto", time.Second)
	c.discover = func(ctx context.Context) ([]string, error) {
		if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
			t.Fatalf("discovery deadline = %v, want caller deadline %v", got, want)
		}
		return nil, context.DeadlineExceeded
	}
	if _, err := c.Search(ctx, "q"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("discovery lost timeout: %v", err)
	}
}

// truncateUTF8Bare was the one truncation helper without a guard on its
// limit, so the exported ExcerptFor sliced with a negative index and panicked
// instead of returning an empty excerpt.
func TestExcerptForNonPositiveLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		if got := ExcerptFor("", nil, nil, limit); got != "" {
			t.Errorf("ExcerptFor(limit %d) = %q, want empty", limit, got)
		}
	}
}

// allocated is how many bytes f allocates on the heap.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// The fact-check excerpts every page by every claim. Each claim re-folded
// every block of the page, so building one prompt for a wide run (fifty
// 40 KB pages, thirty-six claims) took twelve seconds of CPU before the
// model call even started, silent and deaf to Esc. The page is folded once
// per excerpt, whatever the number of claims.
func TestExcerptFoldsThePageOncePerCall(t *testing.T) {
	var page strings.Builder
	for i := range 400 {
		fmt.Fprintf(&page, "Paragraph %d about Café latency, throughput and the replication lag of node %d.\n\n", i, i%7)
	}
	var claims []string
	for i := range 36 {
		claims = append(claims, fmt.Sprintf("Claim %d: replication lag on node %d stays under %d ms", i, i%7, i*10))
	}
	content := page.String()
	one := allocated(func() { ExcerptFor(content, claims[:1], nil, 1500) })
	all := allocated(func() { ExcerptFor(content, claims[:2], claims[2:], 1500) })
	// Folding per claim made 36 claims cost 36 times one; folded once per
	// excerpt, the claims add only their own scores.
	if all > 4*one {
		t.Errorf("an excerpt for %d claims allocated %d bytes, %.1f times one claim's %d",
			len(claims), all, float64(all)/float64(one), one)
	}
}

// gatedDiscovery is a discovery that signals started when an attempt
// begins and ends it with result once release is closed or its context
// ends. It counts its attempts.
type gatedDiscovery struct {
	attempts atomic.Int32
	started  chan struct{}
	release  chan struct{}
	result   func(n int32) ([]string, error)
}

func newGatedDiscovery(result func(n int32) ([]string, error)) *gatedDiscovery {
	return &gatedDiscovery{started: make(chan struct{}, 8), release: make(chan struct{}), result: result}
}

func (g *gatedDiscovery) discover(ctx context.Context) ([]string, error) {
	n := g.attempts.Add(1)
	g.started <- struct{}{}
	select {
	case <-g.release:
		return g.result(n)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// waitFor fails the test unless ch delivers within a second.
func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// candidates ran the searx.space discovery while holding the client's mutex,
// so concurrent sub-agent searches queued behind it and, when it failed,
// each ran its own discovery in turn: N queries cost N discoveries, back to
// back. Concurrent queries share one attempt and its outcome.
func TestConcurrentQueriesShareOneDiscovery(t *testing.T) {
	g := newGatedDiscovery(func(int32) ([]string, error) { return nil, errors.New("searx.space unavailable") })
	c := NewSearXNGClient("auto", time.Second)
	c.discover = g.discover
	errs := make(chan error, 3)
	search := func() { _, err := c.Search(context.Background(), "q"); errs <- err }
	go search()
	waitFor(t, g.started, "the first discovery")
	go search()
	go search()
	// The other two have nothing to do but reach the wait; give them the
	// time before the attempt they would share ends.
	time.Sleep(100 * time.Millisecond)
	close(g.release)
	for range 3 {
		if err := waitFor(t, errs, "a query"); err == nil {
			t.Error("search succeeded with no instance")
		}
	}
	if n := g.attempts.Load(); n != 1 {
		t.Errorf("3 concurrent queries ran %d discoveries, one after another; want 1 shared", n)
	}
}

// Sharing must not hand one query's cancellation to the others: a query
// whose own deadline ends its discovery leaves the queries waiting on it to
// discover again.
func TestACancelledDiscoveryIsNotSharedWithItsWaiters(t *testing.T) {
	g := newGatedDiscovery(func(int32) ([]string, error) { return []string{"https://search.example"}, nil })
	c := NewSearXNGClient("auto", time.Second)
	c.discover = g.discover
	short, cancel := context.WithCancel(context.Background())
	go func() { _, _ = c.candidates(short) }()
	waitFor(t, g.started, "the short query's discovery")
	got := make(chan error, 1)
	go func() { _, err := c.candidates(context.Background()); got <- err }()
	time.Sleep(50 * time.Millisecond) // the waiter reaches the wait
	cancel()
	waitFor(t, g.started, "the waiter's own discovery")
	close(g.release)
	if err := waitFor(t, got, "the waiting query"); err != nil {
		t.Errorf("the waiting query inherited another's cancellation: %v", err)
	}
}

// A query that waits for another's discovery waited on a sync.Mutex, which
// no deadline reaches: its own one-minute budget ran out while it was
// blocked. Waiting ends with the waiter's own context.
func TestAQueryWaitingOnDiscoveryKeepsItsOwnDeadline(t *testing.T) {
	g := newGatedDiscovery(func(int32) ([]string, error) { return nil, errors.New("released") })
	defer close(g.release)
	c := NewSearXNGClient("auto", time.Second)
	c.discover = g.discover
	go func() { _, _ = c.Search(context.Background(), "first") }()
	waitFor(t, g.started, "the first discovery")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Search(ctx, "second"); done <- err }()
	if err := waitFor(t, done, "the waiting query to keep its deadline"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting query ended with %v, want its own deadline", err)
	}
}

// The scraper was handed the model-call timeout, two minutes by default and
// more when configured, so a Firecrawl that accepts the connection and never
// answers held every scrape that long. Firecrawl is told how long it has,
// and the client gives up a little after it, whatever the model timeout.
func TestScrapeDeadlineDoesNotFollowTheModelCallTimeout(t *testing.T) {
	var body struct {
		Timeout int `json:"timeout"`
	}
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"page text","metadata":{"statusCode":200}}}`)
	}))
	defer fc.Close()
	var client time.Duration
	for _, model := range []time.Duration{2 * time.Minute, 10 * time.Minute} {
		got := newSearchTools("http://searx.invalid", fc.URL, model).Scraper.(*FirecrawlClient).HTTPClient.Timeout
		if got >= 2*time.Minute || (client != 0 && got != client) {
			t.Errorf("model timeout %v gave the scraper %v", model, got)
		}
		client = got
	}
	if _, err := NewFirecrawlClient(fc.URL, time.Hour).ScrapeURL(context.Background(), "https://example.com/page"); err != nil {
		t.Fatal(err)
	}
	// Firecrawl's default proxy mode reads exactly 30000 as "unset" and
	// raises it to two minutes.
	if body.Timeout == 30000 {
		t.Error("Firecrawl rewrites a 30000 ms timeout to 120000 under its default proxy")
	}
	if limit := time.Duration(body.Timeout) * time.Millisecond; limit <= 0 || limit >= client {
		t.Errorf("Firecrawl was given %v to scrape and the client %v: the server must give up first", limit, client)
	}
}

// challengeServer refuses every query the way public instances refused a
// real run: a challenge page, or ctq.ro's 418 with a cookie script.
func challengeServer(t *testing.T, teapot bool, hits *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if teapot {
			w.WriteHeader(http.StatusTeapot)
			fmt.Fprint(w, `<script>document.cookie = "Yogsototh_opens_the_door=1; Path=/;"; window.location.reload();</script>`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Once the public instances started challenging, every query walked all ten
// again and spent 37 seconds learning what the last query had: a sub-agent
// stalled for its whole deadline per search. An instance that refused now
// rests, and a query whose every instance is resting fails at once.
func TestRefusingInstancesAreNotAskedAgainAtOnce(t *testing.T) {
	var hits atomic.Int32
	a, b := challengeServer(t, false, &hits), challengeServer(t, true, &hits)
	now := time.Unix(0, 0)
	c := NewSearXNGClient(a+","+b, 0)
	c.now = func() time.Time { return now }

	if _, err := c.Search(context.Background(), "q"); err == nil {
		t.Fatal("a pool of challenges answered")
	}
	asked := hits.Load()
	_, err := c.Search(context.Background(), "q")
	if err == nil || hits.Load() != asked {
		t.Fatalf("second query asked %d more times (err %v), want resting instances skipped", hits.Load()-asked, err)
	}
	if SearchStatus(err) != "challenge" || !SearchResting(err) || !strings.HasPrefix(err.Error(), "not searched") {
		t.Errorf("a query of resting instances lost why they rest, or read as fresh failures: %v", err)
	}

	now = now.Add(refusalRest + time.Second)
	_, _ = c.Search(context.Background(), "q")
	if hits.Load() == asked {
		t.Error("an instance was never asked again after its rest")
	}
}

// The reader's own server has no other instance to move to: benching it
// would turn a restart into minutes of searches that never ask it.
func TestASingleInstanceNeverRests(t *testing.T) {
	var hits atomic.Int32
	c := NewSearXNGClient(challengeServer(t, false, &hits), 0)
	for range 2 {
		_, _ = c.Search(context.Background(), "q")
	}
	if hits.Load() < 2 {
		t.Errorf("a lone instance was asked %d times in two queries", hits.Load())
	}
}

// Ten instances' errors joined made one event line of URLs, challenge
// scripts and timeouts. The run's line counts the failures by kind instead,
// and only the public pool's refusal reads as public.
func TestPoolFailureIsCountedNotDumped(t *testing.T) {
	var hits atomic.Int32
	a, b, d := challengeServer(t, false, &hits), challengeServer(t, false, &hits), challengeServer(t, true, &hits)

	listed := NewSearXNGClient(a+","+b+","+d, 0)
	_, err := listed.Search(context.Background(), "q")
	if err == nil {
		t.Fatal("a pool of challenges answered")
	}
	msg := err.Error()
	if msg != "all 3 SearXNG instances failed: 3 challenged" {
		t.Errorf("pool error = %q", msg)
	}
	if PublicSearchRefused(err) {
		t.Error("the reader's own instances were reported as the public pool")
	}

	auto := NewSearXNGClient("auto", 0)
	auto.discover = func(context.Context) ([]string, error) { return []string{a, b, d}, nil }
	_, err = auto.Search(context.Background(), "q")
	if !PublicSearchRefused(err) || !strings.Contains(err.Error(), "public SearXNG") {
		t.Errorf("public pool refusal not recognised: %v", err)
	}
	if strings.Contains(err.Error(), "<script") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("pool error still dumps each instance: %q", err)
	}
}

// resultsServer answers every query with one SearXNG result page titled
// title, counting the queries it gets.
func resultsServer(t *testing.T, title string, hits *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><body><div id="urls"><article class="result"><h3><a href="https://%s.example/">%s</a></h3>`+
			`<p class="content">%s</p></article></div></body></html>`, strings.ReplaceAll(title, " ", ""), title, title)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// One public instance answered every query with results for its first word
// alone — ruby hotels for "Ruby on Rails …", chatbot homepages for "AI …" —
// and, counted as an answer, was asked first every time. An answer with
// nothing on the subject now rests the instance like a refusal, and the
// search's line names the instance, so junk can be traced to where it came
// from.
func TestAnInstanceAnsweringOffTopicIsRested(t *testing.T) {
	var junkHits, goodHits atomic.Int32
	junk := resultsServer(t, "Ruby Hotels Berlin", &junkHits)
	good := resultsServer(t, "Rails 8 release notes", &goodHits)
	var lines []string
	st := &SearchTools{Engine: NewSearXNGClient(junk+","+good, 0), MaxURLsPerQuery: 5, ScrapeParallelism: 1}
	st.SetLogger(func(s string) { lines = append(lines, s) })

	res, err := st.Search(context.Background(), "Ruby on Rails 2026", []string{"Rails", "2026"})
	if err != nil || len(res.Findings) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("first search: findings %d skipped %d err %v", len(res.Findings), len(res.Skipped), err)
	}
	if len(lines) == 0 || !strings.Contains(lines[0], "1 results from "+DomainOf(junk)) {
		t.Errorf("search line does not name the instance: %q", lines)
	}
	asked := junkHits.Load()
	res, err = st.Search(context.Background(), "Ruby on Rails 2026", []string{"Rails", "2026"})
	if err != nil || len(res.Findings) != 1 {
		t.Fatalf("second search: findings %v err %v", res, err)
	}
	if junkHits.Load() != asked {
		t.Errorf("the off-topic instance was asked again (%d more requests)", junkHits.Load()-asked)
	}
}

// A query whose deadline ended the walk said "all 10 SearXNG instances
// failed" over the few it had asked.
func TestPoolFailureCutShortSaysHowManyWereAsked(t *testing.T) {
	e := &poolError{total: 10, errs: []error{errChallenge, errChallenge, context.DeadlineExceeded}}
	if got := e.Error(); !strings.HasPrefix(got, "3 of 10 SearXNG instances failed before the query's deadline") {
		t.Errorf("pool error = %q", got)
	}
}

// Exa answered the probe for pkg.go.dev with its home page first, 165
// characters of navigation, and the site was dropped as unreadable although
// every other page on it was text. A site is judged on several of its pages.
func TestDomainCheckTriesMoreThanTheFirstPage(t *testing.T) {
	eng := &recordingEngine{results: []SearchResult{
		{URL: "https://pkg.go.dev/", Body: "Search packages"},
		{URL: "https://pkg.go.dev/fmt", Body: strings.Repeat("Package fmt implements formatted I/O. ", 20)},
	}}
	got := (&SearchTools{Engine: eng}).CheckDomains(context.Background(), []string{"pkg.go.dev"})[0]
	if got.Status != DomainOK || got.Sample != "https://pkg.go.dev/fmt" {
		t.Errorf("check = %+v, want ok on the second page", got)
	}
}

// Tavily sent one site's results without their page text, and the check
// said "no scraper configured", which on Tavily reads as a setup mistake: it
// needs none. It names the engine that sent no text.
func TestSnippetOnlyOnAHostedEngineBlamesTheEngine(t *testing.T) {
	eng := &recordingEngine{name: EngineTavily, results: []SearchResult{{URL: "https://research.swtch.com/x", Content: "snippet"}}}
	got := (&SearchTools{Engine: eng}).CheckDomains(context.Background(), []string{"research.swtch.com"})[0]
	if got.Status != DomainSnippetOnly || !strings.Contains(got.Detail, "tavily sent no page text") {
		t.Errorf("check = %+v", got)
	}
}

// flakyEngine answers its first query empty, as SearXNG does when an
// upstream engine throttles a burst, and every later one with results.
type flakyEngine struct {
	mu    sync.Mutex
	calls int
	res   []SearchResult
}

func (f *flakyEngine) Name() string { return EngineSearXNG }

func (f *flakyEngine) Search(context.Context, string) ([]SearchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls == 1 {
		return nil, nil
	}
	return f.res, nil
}

// Three probes at once had Google CSE throttle one, SearXNG answered it with
// no results, and pkg.go.dev was dropped as unindexed. An empty probe asks
// again before the site is judged.
func TestEmptyProbeIsAskedAgainBeforeTheSiteIsUnindexed(t *testing.T) {
	defer func(w time.Duration) { probeRetryWait = w }(probeRetryWait)
	probeRetryWait = 0
	eng := &flakyEngine{res: []SearchResult{{URL: "https://pkg.go.dev/fmt", Content: "snippet"}}}
	got := (&SearchTools{Engine: eng}).CheckDomains(context.Background(), []string{"pkg.go.dev"})[0]
	if got.Status != DomainSnippetOnly || eng.calls != 2 {
		t.Errorf("check = %+v after %d searches, want it found on the second", got, eng.calls)
	}
}

// After a burst of searches got its Google engine suspended, a local SearXNG
// answered every query with a 200, no results and the engines that failed.
// Taken as an empty answer, it had every site of a --domains list reported
// as one no engine indexes. It is a search failure that names the engines.
func TestSearXNGEmptyAnswerWithFailedEnginesIsAnError(t *testing.T) {
	body := `{"results":[],"unresponsive_engines":[["google cse","Suspended: too many requests"],["duckduckgo","CAPTCHA"]]}`
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(sv.Close)
	_, err := NewSearXNGClient(sv.URL, 0).Search(context.Background(), "go.dev site:go.dev")
	if err == nil || !strings.Contains(err.Error(), "google cse (Suspended: too many requests)") {
		t.Fatalf("err = %v, want the failed engines named", err)
	}
	if s := SearchStatus(err); s != "rate-limited" {
		t.Errorf("status = %q, want rate-limited", s)
	}
	st := newSearchTools(sv.URL, "", 0)
	if c := st.CheckDomains(context.Background(), []string{"go.dev"})[0]; c.Status != DomainSearchFail {
		t.Errorf("domain check = %+v, want search-failed, not unindexed", c)
	}

	// No results with every engine answering is an empty answer, as before.
	body = `{"results":[],"unresponsive_engines":[]}`
	if res, err := NewSearXNGClient(sv.URL, 0).Search(context.Background(), "q"); err != nil || len(res) != 0 {
		t.Errorf("an honest empty answer = %v, %v", res, err)
	}
}

// A snippet kept a site in the check only when no scraper was configured, so
// adding Firecrawl dropped every site it was refused on, although a run keeps
// a refused page's snippet as a degraded source.
func TestScraperRefusalKeepsASiteWithSnippets(t *testing.T) {
	eng := &recordingEngine{results: []SearchResult{{URL: "https://walled.com/a", Content: "snippet"}}}
	sc := pageScraper{"https://walled.com/a": &httpError{Code: http.StatusForbidden}}
	got := (&SearchTools{Engine: eng, Scraper: sc}).CheckDomains(context.Background(), []string{"walled.com"})[0]
	if got.Status != DomainSnippetOnly || !strings.Contains(got.Detail, "403") {
		t.Errorf("check = %+v, want snippet-only naming the refusal", got)
	}
}

// Public instances are read through their HTML page, which says its engines
// failed in the engines_msg table rather than in JSON. Only the JSON form was
// read, so an instance whose Google was suspended passed doctor with "0
// results" and answered a run with nothing. The page is SearXNG's simple
// theme with its engines down: the empty urls list, the no-results dialog
// and one failed and one answering engine.
func TestSearXNGEmptyPageWithFailedEnginesIsAnError(t *testing.T) {
	page := `<html><body><div id="results"><div id="sidebar"><div id="engines_msg"><details open>` +
		`<table class="engine-stats" id="engines_msg-table">` +
		`<tr><td class="engine-name"><a href="/stats?engine=google">google</a></td><td class="response-error">Suspended: too many requests</td></tr>` +
		`<tr><td class="engine-name"><a href="/stats?engine=wikipedia">wikipedia</a></td><td class="response-time"><div class="bar-chart-value">0.4</div></td></tr>` +
		`</table></details></div></div><div id="urls" role="main"><div class="dialog-error-block" role="alert">` +
		`<p><strong>Sorry!</strong></p><p>No results were found.</p></div></div></div></body></html>`
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.WriteHeader(http.StatusTooManyRequests) // as public instances answer JSON
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(sv.Close)
	_, err := NewSearXNGClient(sv.URL, 0).Search(context.Background(), "q")
	if err == nil || !strings.Contains(err.Error(), "google (Suspended: too many requests)") || strings.Contains(err.Error(), "wikipedia") {
		t.Fatalf("err = %v, want only the failed engine named", err)
	}
	if s := SearchStatus(err); s != "rate-limited" {
		t.Errorf("status = %q, want rate-limited", s)
	}

	// The same page with every engine answering is an honest empty answer.
	page = strings.Replace(page, `<td class="response-error">Suspended: too many requests</td>`, `<td class="response-time">0.2</td>`, 1)
	if res, err := NewSearXNGClient(sv.URL, 0).Search(context.Background(), "q"); err != nil || len(res) != 0 {
		t.Errorf("an honest empty page = %v, %v", res, err)
	}
}

// Checking an unindexed domain on SearXNG while one upstream engine was
// suspended and others were healthy returned 0 results alongside
// unresponsive_engines, which CheckDomains misdiagnosed as search-failed
// (rate-limited) instead of unindexed. When a site: canary proves other
// engines still answer, the domain is unindexed; when the canary also fails,
// it stays search-failed.
func TestSearXNGPartialUnresponsiveReportsUnindexedNotRateLimited(t *testing.T) {
	// Partial JSON failure: canary answers, unindexed domain has no pages.
	partial, _, _ := newPartialSearXNGServer(t,
		map[string][]map[string]any{
			"w3.org": {{"title": "W3C", "url": "https://www.w3.org/", "content": "standards"}},
		},
		[][]string{{"google", "Suspended: too many requests"}},
	)
	got := newSearchTools(partial.URL, "", 0).CheckDomains(context.Background(), []string{"nowhere.example"})[0]
	if got.Status != DomainUnindexed || got.SearchErr() != nil {
		t.Errorf("partial JSON: check = %+v (searchErr=%v), want unindexed", got, got.SearchErr())
	}

	// All engines down on HTML too: canary also fails, so CheckDomains still
	// reports search-failed (rate-limited), never blaming the site.
	allDownHTML := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><div id="results"><div id="sidebar"><div id="engines_msg"><details open>` +
			`<table class="engine-stats" id="engines_msg-table">` +
			`<tr><td class="engine-name"><a href="/stats?engine=google">google</a></td><td class="response-error">Suspended: too many requests</td></tr>` +
			`<tr><td class="engine-name"><a href="/stats?engine=wikipedia">wikipedia</a></td><td class="response-time">0.4</td></tr>` +
			`</table></details></div></div><div id="urls" role="main"><p>No results were found.</p></div></div></body></html>`))
	}))
	t.Cleanup(allDownHTML.Close)
	gotDown := newSearchTools(allDownHTML.URL, "", 0).CheckDomains(context.Background(), []string{"go.dev"})[0]
	if gotDown.Status != DomainSearchFail || SearchStatus(gotDown.SearchErr()) != "rate-limited" {
		t.Errorf("all-down HTML: check = %+v (status=%q), want search-failed rate-limited", gotDown, SearchStatus(gotDown.SearchErr()))
	}
}

// Each page's outcome was logged here as well as reported by the run, so the
// activity tail showed "ok en.wikipedia.org" under the row that already said
// so, and a page fetched past the budget, never used, got a line too. The
// search's own line is the only one left.
func TestSearchLogsNoLinePerPage(t *testing.T) {
	sx := newSearXNGServer(t, []map[string]any{
		{"title": "A", "url": "https://a.example/test", "content": "test query a", "engine": "google", "score": 1.0},
		{"title": "B", "url": "https://b.example/test", "content": "test query b", "engine": "bing", "score": 0.9},
		{"title": "C", "url": "https://c.example/known", "content": "test query c", "engine": "bing", "score": 0.8},
	})
	st := newSearchTools(sx.URL, newFirecrawlServer(t).URL, 0)
	st.Skip = func(url string) bool { return strings.Contains(url, "known") }
	var mu sync.Mutex
	var lines []string
	st.SetLogger(func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, msg)
	})
	if _, err := st.Search(context.Background(), "test query", nil); err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	for _, l := range lines {
		if strings.Contains(l, ".example") {
			t.Errorf("logged a page: %q", l)
		}
	}
}

// An answer with no results was a success: the instance was preferred and
// asked first for every later query, and a healthy instance behind it was
// never asked, so a whole run found nothing.
func TestEmptyAnswerDoesNotWinThePool(t *testing.T) {
	empty := newSearXNGServer(t, nil)
	var goodHits atomic.Int32
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"url": "https://a.example/", "title": "A", "content": "c"}}})
	}))
	t.Cleanup(good.Close)
	c := NewSearXNGClient(empty.URL+","+good.URL, 0)
	for range 3 {
		res, err := c.Search(context.Background(), "q")
		if err != nil || len(res) != 1 {
			t.Fatalf("Search = %d results, %v; want the healthy instance's one", len(res), err)
		}
	}
	if c.Preferred() != good.URL {
		t.Errorf("preferred %q, want the instance with results", c.Preferred())
	}
	alone := NewSearXNGClient(empty.URL+","+empty.URL+"/x", 0)
	if res, err := alone.Search(context.Background(), "q"); err != nil || len(res) != 0 {
		t.Errorf("all empty = %d results, %v; want an empty answer", len(res), err)
	}
}

// A model writes URLs without their scheme, and url.Parse files all of it
// under Path: "go.dev/doc/x" was its own identity beside the fetched
// https://go.dev/doc/x, and a claim citing it lost its source.
func TestCanonicalURLReadsASchemelessURLAsTheFetchedPage(t *testing.T) {
	want := CanonicalURL("https://go.dev/doc/x")
	for _, raw := range []string{"go.dev/doc/x", "go.dev/doc/x/", "//go.dev/doc/x", " GO.dev/doc/x"} {
		if got := CanonicalURL(raw); got != want {
			t.Errorf("CanonicalURL(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, raw := range []string{"not a url", "/relative/path", ""} {
		if got := CanonicalURL(raw); got != strings.TrimRight(raw, "/") {
			t.Errorf("CanonicalURL(%q) = %q, want it as written", raw, got)
		}
	}
}

// An international name was kept as typed, and engines return it as
// punycode: no page of bücher.de was ever in its own scope.
func TestInternationalDomainMatchesItsPunycodePages(t *testing.T) {
	ds, err := ParseDomains([]string{"bücher.de"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"https://xn--bcher-kva.de/x", "https://www.bücher.de/y"} {
		if !InDomains(u, ds) {
			t.Errorf("InDomains(%q, %q) = false", u, ds)
		}
	}
	if InDomains("https://example.de/", ds) {
		t.Error("another site matched")
	}
}

// Whether to read an instance through HTML was looked at again after its
// JSON answer: a refusal another query got meanwhile threw this query's
// good JSON answer away for an HTML request, which could fail it.
func TestJSONAnswerSurvivesAConcurrentRefusal(t *testing.T) {
	release := make(chan struct{})
	var htmlForA atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, asJSON := r.URL.Query().Get("q"), r.URL.Query().Get("format") == "json"
		switch {
		case q == "b" && asJSON:
			w.WriteHeader(http.StatusForbidden)
		case q == "a" && asJSON:
			<-release
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"url": "https://a.example/", "title": "A", "content": "c"}}})
		default:
			if q == "a" {
				htmlForA.Add(1)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewSearXNGClient(srv.URL, 0)
	done := make(chan error, 1)
	go func() {
		res, err := c.Search(context.Background(), "a")
		if err == nil && len(res) != 1 {
			err = fmt.Errorf("%d results", len(res))
		}
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_, _ = c.Search(context.Background(), "b") // refuses JSON: the instance is read through HTML from now on
	close(release)
	if err := <-done; err != nil || htmlForA.Load() != 0 {
		t.Errorf("query a: %v after %d HTML requests; want its JSON answer", err, htmlForA.Load())
	}
}

// A body past the read limit failed the decode whole, though each page is
// cut to its limit once decoded: one huge page lost a search all its
// results. Strings are cut on the way in, and the document stays whole.
func TestOversizedPageTextIsCutNotFatal(t *testing.T) {
	huge := strings.Repeat("é\\\"x", 1<<20)
	doc := `{"results":[{"url":"https://a.example/","raw_content":"` + huge + `"},{"url":"https://b.example/","raw_content":"short"}]}`
	var out struct {
		Results []struct {
			URL        string `json:"url"`
			RawContent string `json:"raw_content"`
		} `json:"results"`
	}
	// The limit is far below the document, as a body past it was.
	if err := json.NewDecoder(cappedJSON(strings.NewReader(doc), 1000, 4096)).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Results) != 2 || out.Results[1].RawContent != "short" || len(out.Results[0].RawContent) > 1000 {
		t.Errorf("results = %d, first %d bytes, second %q", len(out.Results), len(out.Results[0].RawContent), out.Results[1].RawContent)
	}
	if !strings.HasPrefix(out.Results[0].RawContent, "é\"x") {
		t.Errorf("cut text starts %q", out.Results[0].RawContent[:10])
	}
}

// IsPrivate leaves out shared address space, where carrier NAT and a
// tailnet's machines sit: a model-supplied http://100.101.102.103/ was
// scraped though only a public address may be.
func TestScrapeTargetRefusesSharedAndReservedAddresses(t *testing.T) {
	for _, u := range []string{"http://100.101.102.103/", "http://192.0.0.8/", "http://198.18.0.1/", "http://240.0.0.1/", "http://[::ffff:100.64.0.1]/"} {
		if err := checkScrapeTarget(u); err == nil {
			t.Errorf("checkScrapeTarget(%q) passed", u)
		}
	}
	if err := checkScrapeTarget("http://100.0.0.1/"); err != nil {
		t.Errorf("a public address was refused: %v", err)
	}
}

// Searching a run's pages built a transformer per page per question; the
// scorer built once for the question judges every page as before.
func TestPageScorerJudgesAsASearchResult(t *testing.T) {
	sc := NewPageScorer("énergie nucléaire coûts")
	for _, page := range []string{"Les coûts de l'énergie nucléaire — en hausse", "nothing here", "ENERGIE nucleaire couts", ""} {
		if got, want := sc.Score(page), relevance(queryWords(newFolder(), "énergie nucléaire coûts"), "", page); got != want {
			t.Errorf("Score(%q) = %v, want %v", page, got, want)
		}
	}
}

// The selected passage fits the budget, but its section lead previously
// consumed the space first and the final prefix cut removed the target row.
func TestExcerptKeepsSelectedRegistryRowsWithinBudget(t *testing.T) {
	data, err := os.ReadFile("testdata/http-status-codes.csv")
	if err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var table strings.Builder
	for _, r := range records {
		if r[0] >= "400" && r[0] <= "429" && len(r[0]) == 3 {
			table.WriteString(strings.Join(r, ","))
			table.WriteByte('\n')
		}
	}
	lead := "1xx: Informational - Request received, continuing process\n" +
		"2xx: Success - The action was successfully received, understood, and accepted\n" +
		"3xx: Redirection - Further action must be taken in order to complete the request\n" +
		"4xx: Client Error - The request contains bad syntax or cannot be fulfilled"
	page := "## HTTP Status Codes\n\n" + lead + "\n\n" + table.String()
	if len(table.String())+len(elision) > 1500 || len(page) <= 1500 || len(lead) > maxLeadBytes {
		t.Fatal("fixture must have a fitting table but overflowing context")
	}
	got := ExcerptFor(page, []string{"429 Too Many Requests"}, nil, 1500)
	if !strings.Contains(got, lead) {
		t.Error("lost the registry classification notes")
	}
	if !strings.Contains(got, "429,Too Many Requests") {
		t.Error("selected table lost its requested status-code row")
	}
	if !strings.Contains(got, "## HTTP Status Codes") {
		t.Error("lost the section heading")
	}
	if len(got) > 1500 {
		t.Fatalf("excerpt grew to %d bytes", len(got))
	}
}

func TestExcerptKeepsRequestedRowsInTheFullPublicRegistry(t *testing.T) {
	data, err := os.ReadFile("testdata/http-status-codes.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"429,Too Many Requests", "503,Service Unavailable"} {
		t.Run(entry, func(t *testing.T) {
			got := ExcerptFor(string(data), []string{strings.ReplaceAll(entry, ",", " ")}, nil, 1500)
			if !strings.Contains(got, entry) {
				t.Errorf("lost requested public registry row %q", entry)
			}
			if !strings.HasPrefix(got, "Value,Description,Reference") {
				t.Error("lost the column header")
			}
			if len(got) > 1500 {
				t.Fatalf("excerpt grew to %d bytes", len(got))
			}
		})
	}
}

// A single long line still uses a conservative prefix; preserving its scope
// takes priority over recovering evidence at the end of that line.
func TestExcerptKeepsScopeWhenSingleLineEvidenceCannotFit(t *testing.T) {
	heading := "## Retry behavior"
	qualifier := "These rules apply only to authenticated requests."
	body := strings.Repeat("Request metadata is described here; ", 40) + "HTTP 429 means Too Many Requests."
	page := heading + "\n\n" + qualifier + "\n\n" + body + "\n\n" + strings.Repeat("Appendix.\n\n", 50)
	if len(body) > 1500 || len(heading)+len(qualifier)+len(body) <= 1500 {
		t.Fatal("fixture must fit the passage but overflow with scope")
	}
	got := ExcerptFor(page, []string{"429"}, nil, 1500)
	if !strings.Contains(got, qualifier) {
		t.Fatal("lost the qualifying scope to preserve a matching tail")
	}
	if !strings.Contains(got, heading) {
		t.Fatal("lost the heading")
	}
}

func TestLaterExcerptPassageIsNotAdmittedWithoutItsContext(t *testing.T) {
	blocks := []string{"Primary requested evidence.", "## Conditional behavior", strings.Repeat("These rules apply only to authenticated requests; ", 4), "Secondary requested evidence."}
	kinds := []int{notHeading, sectionHeading, notHeading, notHeading}
	keep := pickBlocks(blocks, kinds, []float64{3, 0, 0, 2}, 150, blocks)
	if !keep[0] {
		t.Fatal("lost the first requested passage")
	}
	if keep[3] {
		t.Fatal("admitted a later passage whose qualifying context does not fit")
	}
}

func TestExcerptKeepsHeadingsInsideADenseBlock(t *testing.T) {
	page := "# HTTP responses\nAuthenticated requests only.\n" + strings.Repeat("General response metadata.\n", 70) + "## Legacy behavior\nDiscontinued; not available for new requests.\n429,Too Many Requests\n" + strings.Repeat("Other metadata.\n", 20)
	got := ExcerptFor(page, []string{"429 Too Many Requests"}, nil, 1500)
	for _, required := range []string{"# HTTP responses", "## Legacy behavior", "Discontinued; not available for new requests.", "429,Too Many Requests"} {
		if !strings.Contains(got, required) {
			t.Errorf("lost required context or evidence %q:\n%s", required, got)
		}
	}
}

func TestExcerptKeepsScopeAndAnEarlyMatchWhenContextOverflows(t *testing.T) {
	qualifier := "These rules apply only to authenticated requests."
	fact := "HTTP 429 means Too Many Requests."
	body := fact + strings.Repeat("Request metadata is described here; ", 40)
	page := "## Retry behavior\n\n" + qualifier + "\n\n" + body + "\n\n" + strings.Repeat("Appendix.\n\n", 50)
	got := ExcerptFor(page, []string{"429"}, nil, 1500)
	for _, required := range []string{qualifier, fact} {
		if !strings.Contains(got, required) {
			t.Errorf("lost scope or existing matching evidence: %q", required)
		}
	}
}

// Official names were present in the fetched registry but absent from the
// checker input: treating the entire table as one passage hid matching rows.
func TestExcerptSelectsPublicRegistryRowsForClaims(t *testing.T) {
	data, err := os.ReadFile("testdata/http-status-codes.md")
	if err != nil {
		t.Fatal(err)
	}
	claims := []string{
		"The IANA registry assigns 506 with the description Variant Also Negotiates.",
		"The IANA registry assigns 507 with the description Insufficient Storage.",
		"The IANA registry assigns 508 with the description Loop Detected.",
		"The IANA registry assigns 511 with the description Network Authentication Required.",
	}
	got := ExcerptFor(string(data), claims, nil, 1500)
	for _, row := range []string{"| 506 | Variant Also Negotiates |", "| 507 | Insufficient Storage |", "| 508 | Loop Detected |", "| 511 | Network Authentication Required |"} {
		if !strings.Contains(got, row) {
			t.Errorf("omitted needed registry row %q:\n%s", row, got)
		}
	}
	if !strings.Contains(got, "Value") || !strings.Contains(got, "Description") {
		t.Fatal("lost registry columns")
	}
	if len(got) > 1500 {
		t.Fatalf("excerpt grew to %d bytes", len(got))
	}
}

func TestExcerptDoesNotCombineUnrelatedLineMatchesIntoEvidence(t *testing.T) {
	bulky := strings.Repeat("widget\nnode\nscaling\n", 100)
	focused := "Widget nodes support scheduled scaling."
	page := strings.Repeat("General reference information.\n\n", 20) + bulky + "\n\n" + focused + "\n\n" + strings.Repeat("Other reference information.\n\n", 20)
	got := ExcerptFor(page, []string{"widget node scaling"}, nil, 300)
	if !strings.Contains(got, focused) {
		t.Errorf("unrelated one-word lines displaced the actual passage:\n%s", got)
	}
}

func TestExcerptSharesBudgetBetweenLongTableAndProse(t *testing.T) {
	data, err := os.ReadFile("testdata/http-status-codes.md")
	if err != nil {
		t.Fatal(err)
	}
	prose := "The server MAY send a Retry-After header field to suggest an appropriate amount of time for the client to wait before retrying the request."
	page := string(data) + "\n\n## Retry-After\n\n" + prose
	queries := []string{"IANA assigns 507 with the description Insufficient Storage.", "A server may send Retry-After to suggest the time for a client to wait before retrying."}
	for _, firstTable := range []bool{true, false} {
		first, second := queries, []string(nil)
		if !firstTable {
			first, second = queries[1:], queries[:1]
		}
		got := ExcerptFor(page, first, second, 1500)
		for _, required := range []string{"| 507 | Insufficient Storage |", prose, "| Value | Description | Reference |"} {
			if !strings.Contains(got, required) {
				t.Errorf("one passage displaced another (table priority %v): %q\n%s", firstTable, required, got)
			}
		}
		if len(got) > 1500 {
			t.Fatalf("excerpt grew to %d bytes", len(got))
		}
	}
}

func TestExcerptRegistryRowsWithReferences(t *testing.T) {
	data, err := os.ReadFile("testdata/http-status-codes.md")
	if err != nil {
		t.Fatal(err)
	}
	claims := []string{
		"The IANA HTTP Status Code Registry cites RFC 9110 Section 16.2.1 for its registration procedure.",
		"The 5xx class means Server Error: the server failed to fulfill an apparently valid request.",
		"IANA registers 500 as 'Internal Server Error' with reference RFC 9110 Section 15.6.1.",
		"IANA registers 501 as 'Not Implemented' with reference RFC 9110 Section 15.6.2.",
		"IANA registers 511 as 'Network Authentication Required' with reference RFC 6585.",
		"The IANA registry lists 509 as Unassigned.",
		"The IANA registry lists 510 as Not Extended (OBSOLETED) with reference RFC 2774.",

		"IANA registers 502 as 'Bad Gateway' with reference RFC 9110 Section 15.6.3.",
		"IANA registers 503 as 'Service Unavailable' with reference RFC 9110 Section 15.6.4.",
		"IANA registers 504 as 'Gateway Timeout' with reference RFC 9110 Section 15.6.5.",
		"IANA registers 505 as 'HTTP Version Not Supported' with reference RFC 9110 Section 15.6.6.",
		"IANA registers 506 as 'Variant Also Negotiates' with reference RFC 2295.",
		"IANA registers 507 as 'Insufficient Storage' with reference RFC 4918.",
		"IANA registers 508 as 'Loop Detected' with reference RFC 5842.",
	}
	got := ExcerptFor(string(data), claims, nil, 1500)
	for _, row := range []string{"| 502 | Bad Gateway |", "| 506 | Variant Also Negotiates |", "| 507 | Insufficient Storage |", "| 508 | Loop Detected |"} {
		if !strings.Contains(got, row) {
			t.Errorf("missing %q:\n%s", row, got)
		}
	}
}

func TestExcerptTieBreakKeepsCitedQueryPriority(t *testing.T) {
	blocks := []string{"Alpha bravo evidence.", "Charlie delta evidence.", "Unrelated reference."}
	first := []string{"alpha", "bravo", "charlie"}
	second := []string{"delta", "delta", "delta", "delta"}
	scores := bestScores(blocks, first, second, 1500)
	if scores[0] <= scores[1] {
		t.Fatalf("uncited queries changed cited priority: %v", scores)
	}
}

// A US cities run fetched the Census Bureau's Vintage 2024 release, whose
// "Table 2" lists the 2024 population of New York, Houston, Los Angeles,
// Chicago and Phoenix, and the analysis said no retrieved text stated them:
// the table, four times the page's average block, was scored down for its
// length, and the excerpt went to a prose sentence naming three cities, a
// "Subscribe" heading and a "Press Kit" link.
func TestExcerptKeepsTheTableRowsAQueryNames(t *testing.T) {
	data, err := os.ReadFile("testdata/census-vintage-2024-cities.md")
	if err != nil {
		t.Fatal(err)
	}
	// Each city's row, in whichever of the page's tables gives its 2024
	// population: the release's Table 3 (the most populous cities) is the
	// one a reader would want, its Table 2 (numeric gains) has them too.
	cities := map[string]string{"New York city": "8,478,072", "Los Angeles city": "3,878,704",
		"Chicago city": "2,721,308", "Houston city": "2,390,125", "Phoenix city": "1,673,164"}
	for name, got := range map[string]string{
		// As the analyzer sees the page: by the search that found it.
		"search": ExcerptFor(string(data), []string{"Census 2024 estimates New York Los Angeles Chicago Houston Phoenix population"}, nil, 1500),
		// As the fact-check saw it in a run: the analyzer's own claims, each
		// naming one city. Every row of the cities' table shares "city", and
		// counted as answering, they let a table of regional averages win.
		"run claims": ExcerptFor(string(data), []string{
			"The U.S. Census Bureau's Vintage 2024 Population Estimates report New York city's July 1, 2024 resident population as 8,478,072.",
			"The U.S. Census Bureau's Vintage 2024 Population Estimates report Los Angeles city's July 1, 2024 resident population as 3,878,704.",
			"The U.S. Census Bureau's Vintage 2024 Population Estimates report Chicago city's July 1, 2024 resident population as 2,721,308.",
			"The U.S. Census Bureau's Vintage 2024 Population Estimates report Houston city's July 1, 2024 resident population as 2,390,125.",
			"The U.S. Census Bureau's Vintage 2024 Population Estimates report Phoenix city's July 1, 2024 resident population as 1,673,164.",
			"The Census Bureau's Vintage 2024 Table 3 ranks New York city, Los Angeles city, Chicago city, Houston city and Phoenix city as the five most populous U.S. cities on July 1, 2024.",
			"The combined July 1, 2024 population of New York, Los Angeles, Chicago, Houston and Phoenix was 19,141,373, the sum of their Vintage 2024 estimates.",
		}, nil, 1500),
		// As the fact-check sees it: by the claims that cite it.
		"claims": ExcerptFor(string(data), []string{
			"New York City's 2024 population estimate was 8,478,072.",
			"Los Angeles's 2024 population estimate was 3,878,704.",
			"Chicago's 2024 population estimate was 2,721,308.",
			"Houston's 2024 population estimate was 2,390,125.",
			"Phoenix's 2024 population estimate was 1,673,164.",
		}, nil, 1500),
	} {
		for city, population := range cities {
			if !slices.ContainsFunc(strings.Split(got, "\n"), func(line string) bool {
				return strings.HasPrefix(line, "|") && strings.Contains(line, city) && strings.Contains(line, population)
			}) {
				t.Errorf("%s: omitted a row giving %s's %s:\n%s", name, city, population, got)
			}
		}
		if !strings.Contains(got, "2024 Total Population") {
			t.Errorf("%s: lost the table's columns:\n%s", name, got)
		}
		if len(got) > 1500 {
			t.Errorf("%s: excerpt grew to %d bytes", name, len(got))
		}
	}
}

// The counterpart: a table is scored by its rows that answer, so one whose
// rows name none of what was asked, only its header the quantity, does not
// outrank the sentence that answers.
func TestExcerptPrefersTheAnsweringProseToATableThatOnlyHeadsTheQuantity(t *testing.T) {
	var table strings.Builder
	table.WriteString("| City | Population 2024 |\n| --- | --- |\n")
	for _, c := range []string{"London", "Berlin", "Madrid", "Rome", "Vienna", "Warsaw", "Prague", "Lisbon"} {
		table.WriteString("| " + c + " | 1,000,000 |\n")
	}
	answer := "Paris had 2,102,650 inhabitants on 1 January 2024, according to INSEE's population estimates."
	page := strings.Repeat("General notes on European capitals and their growth.\n\n", 15) +
		table.String() + "\n" + answer + "\n\n" + strings.Repeat("Further reading about city statistics.\n\n", 15)
	got := ExcerptFor(page, []string{"Paris population 2024 INSEE"}, nil, 400)
	if !strings.Contains(got, answer) {
		t.Errorf("the answering sentence lost to a table that names none of what was asked:\n%s", got)
	}
}

// The same release has two tables of the same cities, Table 2 (numeric
// gains) and Table 3 (most populous). Shown whole, the first filled the
// budget and the second was cut to its heading, so a run's claim that Table
// 3 ranks the five cities was judged on a table whose rows were missing.
// Tables are now shown as they are scored: header and answering rows.
func TestExcerptShowsBothTablesARankingClaimNeeds(t *testing.T) {
	data, err := os.ReadFile("testdata/census-vintage-2024-cities.md")
	if err != nil {
		t.Fatal(err)
	}
	got := ExcerptFor(string(data), []string{
		"The Census Bureau's Vintage 2024 Table 3 ranks New York City, Los Angeles, Chicago, Houston, and Phoenix as the five most populous U.S. cities on July 1, 2024, in that order.",
		"New York City's total population was estimated at 8,478,072 on July 1, 2024.",
		"Los Angeles's total population was estimated at 3,878,704 on July 1, 2024.",
		"Chicago's total population was estimated at 2,721,308 on July 1, 2024.",
		"Houston's total population was estimated at 2,390,125 on July 1, 2024.",
		"Phoenix's total population was estimated at 1,673,164 on July 1, 2024.",
		// The run's claim of the five cities' combined population is computed,
		// decided by the program, and no part of what the fact-check excerpts.
	}, nil, 1500)
	table3 := []string{
		"| 1   | New York city | New York | 8,478,072 |",
		"| 2   | Los Angeles city | California | 3,878,704 |",
		"| 3   | Chicago city | Illinois | 2,721,308 |",
		"| 4   | Houston city | Texas | 2,390,125 |",
		"| 5   | Phoenix city | Arizona | 1,673,164 |",
	}
	if !strings.Contains(got, "Table 3. The 15 Most Populous Cities on July 1, 2024") {
		t.Errorf("lost Table 3's heading:\n%s", got)
	}
	for _, row := range table3 {
		if !strings.Contains(got, row) {
			t.Errorf("Table 3 lost the row %q:\n%s", row, got)
		}
	}
	if len(got) > 1500 {
		t.Errorf("excerpt grew to %d bytes", len(got))
	}
}

func TestACompactTableKeepsItsHeaderAndMarksWhatItLeavesOut(t *testing.T) {
	block := "| Rank | City | Population |\n| --- | --- | --- |\n| 1 | A | 10 |\n| 2 | B | 9 |\n| 3 | C | 8 |\n| 4 | D | 7 |"
	got := compactTable(block, []bool{false, false, true, false, false, true})
	want := "| Rank | City | Population |\n| --- | --- | --- |\n| 1 | A | 10 |\n| … |\n| 4 | D | 7 |"
	if got != want {
		t.Errorf("compactTable =\n%s\nwant\n%s", got, want)
	}
	if got := compactTable(block, make([]bool, 6)); got != block {
		t.Error("a table no row of which answers was changed")
	}
}

// Codex's counterexamples to the compact tables: a line folding to nothing
// shifted every row after it; a sub-header part-way down was dropped, so a
// row's area read as its population; and a heading tied with its table was
// chosen first and the table did not fit after it.
func TestCompactTablesKeepRowsAlignedAndSubHeaders(t *testing.T) {
	filler := strings.Repeat("Unrelated notes about weather and travel.\n\n", 6)
	aligned := "\u0301\n| Name |\n| --- |\n| Dallas |\n| Boston |\n| Austin |"
	if got := ExcerptFor(filler+aligned+"\n\n"+filler, []string{"Boston"}, nil, 120); !strings.Contains(got, "| Boston |") || strings.Contains(got, "| Dallas |") {
		t.Errorf("the row kept is not the row that answers:\n%s", got)
	}
	sub := "| City | Population |\n| --- | --- |\n| Paris | 200 |\n| City | Area |\n| --- | --- |\n| Dallas | 300 |\n| Lyon | 100 |"
	got := ExcerptFor(filler+sub+"\n\n"+filler, []string{"Dallas"}, nil, 200)
	if !strings.Contains(got, "| City | Area |\n| --- | --- |\n| Dallas | 300 |") {
		t.Errorf("Dallas lost the sub-header that says its figure is an area:\n%s", got)
	}
	headed := "# Target\n\n| Name |\n| --- |\n| alpha long value |\n| beta long value |"
	if got := ExcerptFor(filler+headed+"\n\n"+filler, []string{"Target"}, nil, 60); !strings.Contains(got, "| Name |") {
		t.Errorf("the heading was kept without its table:\n%s", got)
	}
}

// A planner shown guides that still recommended an archived project planned
// research on it. What the repository itself says (archived, last push) is
// asked of GitHub, for a repository URL only, never GitHub's own pages.
func TestGitHubRepoStatus(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/example/old-gen":           "example/old-gen",
		"https://www.github.com/example/old-gen.git":   "example/old-gen",
		"https://github.com/example/old-gen/issues/12": "example/old-gen",
		"https://github.com/topics/static-site":        "",
		"https://github.com/example":                   "",
		"https://gitlab.com/example/old-gen":           "",
		"https://github.com.evil.example/example/repo": "",
	} {
		owner, repo, ok := GitHubRepo(raw)
		if got := owner + "/" + repo; ok != (want != "") || ok && got != want {
			t.Errorf("GitHubRepo(%q) = %q %v, want %q", raw, got, ok, want)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/example/old-gen" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"archived":true,"pushed_at":"2025-01-02T10:00:00Z"}`)
	}))
	defer srv.Close()
	c := NewGitHubClient(time.Second)
	c.BaseURL = srv.URL
	st, err := c.Repo(context.Background(), "example", "old-gen")
	if err != nil || !st.Archived || st.PushedAt.Format("2006-01-02") != "2025-01-02" {
		t.Errorf("Repo = %+v, %v; want archived, pushed 2025-01-02", st, err)
	}
	if _, err := c.Repo(context.Background(), "example", "gone"); err == nil {
		t.Error("a missing repository was not an error")
	}
}

// A Firecrawl key rejected with 401 was reported as the page's 401, and with
// search off the page's site was taken for one that refuses readers. The
// service's own status carries its own code.
func TestScraperServiceStatusIsNotThePages(t *testing.T) {
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid key", http.StatusUnauthorized)
	}))
	defer fc.Close()
	r, err := NewReader(Options{Engine: "off", FirecrawlURL: fc.URL})
	if err != nil || r == nil {
		t.Fatalf("reader = %v, err = %v", r, err)
	}
	got := r.Read(context.Background(), "q", []SearchResult{{Title: "t", URL: "https://public.example/page"}})
	if len(got.Signals) != 1 || got.Signals[0].Code != "scraper_401" || Refused(got.Signals[0]) || PageGone(got.Signals[0]) {
		t.Errorf("signals = %+v, want the scraper's own code, neither refused nor gone", got.Signals)
	}
}

// Brave answers its spent monthly quota with the same 429 as its per-second
// limit; only its body tells them apart. Seen by the search limit as the
// 429 it was sent with, a spent quota cut the run's searches and saved that
// cut for a day, though fewer searches at once never bring a quota back.
// Its per-second 429 still lowers the limit.
func TestBraveQuotaLeavesTheSearchLimit(t *testing.T) {
	for _, tc := range []struct {
		name, body, status string
		want               int
	}{
		{"monthly quota", `{"type":"ErrorResponse","error":{"status":429,"code":"QUOTA_LIMITED"}}`, "quota", 3},
		{"per-second limit", `{"type":"ErrorResponse","error":{"status":429,"meta":{"rate_limit":1,"quota_limit":2000,"quota_current":4},"code":"RATE_LIMITED"}}`, "rate-limited", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			st := newSearchTools(srv.URL, "", 0)
			st.Engine = NewBraveClient(srv.URL, "k", 0)
			st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
			if _, err := st.Search(context.Background(), "heat pumps", nil); SearchStatus(err) != tc.status {
				t.Fatalf("err = %v (%q), want %q", err, SearchStatus(err), tc.status)
			}
			if got := st.Limiter.Limit(); got != tc.want {
				t.Errorf("limit = %d, want %d", got, tc.want)
			}
		})
	}
}

// Brave answers a search with {"type":"search","web":{"results":[...]}},
// and leaves web out when it found nothing. The search limit took only a
// top-level results list as an answer, so no Brave search counted as a
// success, and a limit a 429 had lowered never grew back during the run.
func TestBraveAnswersRaiseALoweredSearchLimit(t *testing.T) {
	for _, body := range []string{braveAnswer, `{"type":"search","query":{"original":"heat pumps"}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		st := newSearchTools(srv.URL, "", 0)
		st.Engine = NewBraveClient(srv.URL, "k", 0)
		st.Limiter = limit.New(limit.Options{Name: "search", Start: 1, Ceiling: 3})
		for range 6 {
			if _, err := st.Search(context.Background(), "heat pumps", nil); err != nil {
				t.Fatal(err)
			}
		}
		if got := st.Limiter.Limit(); got == 1 {
			t.Errorf("limit still 1 after six answered Brave searches (%.40s…)", body)
		}
	}
}

// Exa's and Tavily's 429 says all it means in its status. Its pause starts
// when the status arrives: applied only once its error body was read, a
// body slow to come let the run send more searches into the refusal.
func TestHosted429PausesBeforeItsBodyIsRead(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		w.(http.Flusher).Flush()
		<-release
		_, _ = w.Write([]byte(`{"error":"Too Many Requests"}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	st := newSearchTools(srv.URL, "", 0)
	st.Engine = NewTavilyClient(srv.URL, "k", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
	go func() { _, _ = st.Search(context.Background(), "heat pumps", nil) }()
	deadline := time.Now().Add(2 * time.Second)
	for st.Limiter.Limit() == 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := st.Limiter.Limit(); got == 3 {
		t.Error("the 429 lowered nothing while its body was still coming")
	}
}

// SearXNG returned host-less redirects ("http:///go/v1/<token>") with a
// snippet. Each took a place in the query's budget and was kept as a
// snippet-only source at an address that leads nowhere, the same page several
// times over, as its token is new in every result.
func TestUnfetchableResultsTakeNoPlaceInASearch(t *testing.T) {
	var results []map[string]any
	for i := range 12 {
		results = append(results, map[string]any{
			"url": fmt.Sprintf("http:///go/v1/token%d", i), "title": "Heat pumps", "content": "heat pumps explained"})
	}
	results = append(results,
		map[string]any{"url": "http://192.168.1.4/wiki", "title": "Heat pumps", "content": "heat pumps explained"},
		map[string]any{"url": "https://a.example.com/x", "title": "Heat pumps", "content": "heat pumps explained"},
		map[string]any{"url": "https://b.example.com/x", "title": "Heat pumps", "content": "heat pumps explained"})
	st := newSearchTools(newSearXNGServer(t, results).URL, "", 0)
	st.Scraper = nil
	st.MaxURLsPerQuery = 2
	var mu sync.Mutex
	var began []string
	ctx := WithFetchStart(context.Background(), func(u string) {
		mu.Lock()
		defer mu.Unlock()
		began = append(began, u)
	})
	want := []string{"https://a.example.com/x", "https://b.example.com/x"}

	res, err := st.Search(ctx, "heat pumps", []string{"heat", "pumps"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.URLsFound, want) {
		t.Errorf("URLs = %v, want %v", res.URLsFound, want)
	}
	if len(res.Skipped) != 0 || len(res.Known) != 0 {
		t.Errorf("skipped %v, known %v, want neither", res.Skipped, res.Known)
	}
	slices.Sort(began)
	if !slices.Equal(began, want) {
		t.Errorf("reads began for %v, want %v", began, want)
	}

	leads, err := st.Leads(context.Background(), "heat pumps", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(leads) != 2 || leads[0].URL != want[0] || leads[1].URL != want[1] {
		t.Errorf("leads = %+v, want %v", leads, want)
	}
}

// refusingScraper refuses every page as the built-in reader does one whose
// name resolves to a private address.
type refusingScraper struct{}

func (refusingScraper) Name() string { return "refusing" }
func (refusingScraper) ScrapeURL(context.Context, string) (*ScrapedContent, error) {
	return nil, fmt.Errorf("%w: address 198.18.0.9", errBlockedTarget)
}

// A result whose own URL may not be fetched was kept on its snippet. A public
// page refused during the fetch still is: behind a proxy that answers DNS with
// reserved addresses that is every page, and dropping them left no source.
func TestBlockedURLKeepsNoSnippetButARefusedPublicPageDoes(t *testing.T) {
	st := &SearchTools{Scraper: refusingScraper{}}
	for _, c := range []struct{ url, status, content string }{
		{"http:///go/v1/abc", "dropped", ""},
		{"http://127.0.0.1/x", "dropped", ""},
		{"https://example.com/x", "degraded", "the snippet"},
	} {
		f, sig := st.fetch(context.Background(), SearchResult{URL: c.url, Title: "t", Content: "the snippet"})
		if sig.Status != c.status || sig.Code != "blocked" || f.Content != c.content {
			t.Errorf("%s: %s %s with %q, want %s blocked with %q", c.url, sig.Status, sig.Code, f.Content, c.status, c.content)
		}
	}
}

// Under --domains the built-in reader holds an HTML page's redirects to the
// list, with no PDF reader set either: a listed page that redirected off it
// had the unlisted site's text read and cited under the listed URL.
func TestHTMLRedirectOffTheDomainListIsNeverRequested(t *testing.T) {
	var unlisted atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.Host, "unlisted.example"):
			unlisted.Add(1)
		case r.URL.Path == "/off":
			http.Redirect(w, r, "http://unlisted.example/page", http.StatusFound)
			return
		case r.URL.Path == "/in":
			http.Redirect(w, r, "http://docs.listed.example/page", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Moved</title><main><p>The page text after the redirect.</p></main>")
	}))
	defer server.Close()
	results := []SearchResult{
		{Title: "Off", URL: "http://listed.example/off", Content: "Off snippet"},
		{Title: "In", URL: "http://listed.example/in", Content: "In snippet"},
	}
	check := func(name string, got *SearchResults, offStatus, offContent string) {
		t.Helper()
		if n := unlisted.Load(); n != 0 {
			t.Errorf("%s: the unlisted host was requested %d times", name, n)
		}
		if len(got.Findings) != 2 {
			t.Fatalf("%s: findings = %+v", name, got.Findings)
		}
		if sig := got.Signals[0]; sig.Status != offStatus || sig.Code != CodeOffScope || got.Findings[0].Content != offContent {
			t.Errorf("%s: off-list redirect: finding %+v, signal %+v", name, got.Findings[0], sig)
		}
		if sig := got.Signals[1]; sig.Status != "ok" || !strings.Contains(got.Findings[1].Content, "after the redirect") {
			t.Errorf("%s: in-list redirect: finding %+v, signal %+v", name, got.Findings[1], sig)
		}
	}
	for name, reader := range map[string]*DirectClient{
		"html only": publicDirect(server, nil),
		"with pdf":  publicDirectBuiltinPDF(server, DefaultDirectPDF()),
	} {
		st := &SearchTools{Domains: []string{"listed.example"}, Scraper: reader, MaxURLsPerQuery: 3}
		fs, sg, _ := st.fetchAll(context.Background(), results)
		check(name+", search", &SearchResults{Findings: fs, Signals: sg}, "degraded", "Off snippet")
		st = &SearchTools{Domains: []string{"listed.example"}, Named: reader, MaxURLsPerQuery: 3}
		check(name+", named", st.Read(context.Background(), "q", results), "dropped", "")
	}
}

// A hosted scraper follows redirects on its own side, so the final URL it
// reports is checked on search and model-named reads as on --revisit: an
// unlisted site's text entered a --domains run under the listed URL.
func TestHostedScraperFinalURLIsHeldToTheDomainList(t *testing.T) {
	scrapers := map[string]func(*testing.T, string) Scraper{
		"firecrawl": func(t *testing.T, final string) Scraper {
			sv, _, _ := newHostedServer(t, http.StatusOK, map[string]string{"/v2/scrape": fmt.Sprintf(
				`{"success":true,"data":{"markdown":"Scraped text","metadata":{"url":%q,"statusCode":200}}}`, final)})
			return NewFirecrawlClient(sv.URL, time.Second)
		},
		"exa": func(t *testing.T, final string) Scraper {
			sv, _, _ := newHostedServer(t, http.StatusOK, map[string]string{"/contents": fmt.Sprintf(
				`{"results":[{"url":%q,"text":"Scraped text"}],"statuses":[{"status":"success"}]}`, final)})
			return NewExaClient(sv.URL, "k", time.Second)
		},
		"tavily": func(t *testing.T, final string) Scraper {
			sv, _, _ := newHostedServer(t, http.StatusOK, map[string]string{"/extract": fmt.Sprintf(
				`{"results":[{"url":%q,"raw_content":"Scraped text"}]}`, final)})
			return NewTavilyClient(sv.URL, "k", time.Second)
		},
	}
	listed := []string{"docs.example"}
	cases := []struct {
		name, final string
		domains     []string
		code        string // "" is a page read
	}{
		{"off the list", "https://other.example/away", listed, CodeOffScope},
		{"on the list", "https://www.docs.example/new", listed, ""},
		{"none reported", "", listed, ""},
		{"elsewhere without a list", "https://other.example/away", nil, ""},
		{"private without a list", "http://127.0.0.1/admin", nil, "blocked"},
	}
	for service, newScraper := range scrapers {
		for _, tc := range cases {
			t.Run(service+"/"+tc.name, func(t *testing.T) {
				st := &SearchTools{Scraper: newScraper(t, tc.final), Domains: tc.domains, MaxURLsPerQuery: 3}
				r := SearchResult{Title: "Old", URL: "https://docs.example/old", Content: "Old snippet"}
				f, sig := st.fetch(context.Background(), r)
				named := st.Read(context.Background(), "q", []SearchResult{r})
				if len(named.Findings) != 1 {
					t.Fatalf("named findings = %+v", named.Findings)
				}
				if tc.code == "" {
					checkRead(t, "search", f, sig, "Scraped text", "ok", "")
					checkRead(t, "named", named.Findings[0], named.Signals[0], "Scraped text", "ok", "")
					return
				}
				checkRead(t, "search", f, sig, "Old snippet", "degraded", tc.code)
				checkRead(t, "named", named.Findings[0], named.Signals[0], "", "dropped", tc.code)
			})
		}
	}
}

// checkRead compares one read of https://docs.example/old with what it should
// have kept and how its signal should name it.
func checkRead(t *testing.T, name string, f SearchFinding, sig SourceSignal, content, status, code string) {
	t.Helper()
	if f.Content != content || f.URL != "https://docs.example/old" || sig.Status != status || sig.Code != code {
		t.Errorf("%s: finding %+v, signal %+v; want content %q, status %q, code %q", name, f, sig, content, status, code)
	}
}

// The --domains check reads a site as the run will, before the run's list is
// stored: a hosted scraper's text from an unlisted site proved a listed one
// readable.
func TestDomainCheckRejectsAHostedRedirectOffTheList(t *testing.T) {
	for final, want := range map[string]string{
		"https://other.example/away":   DomainSnippetOnly,
		"https://www.docs.example/new": DomainOK,
	} {
		sx := newSearXNGServer(t, []map[string]any{{"title": "Old", "url": "https://docs.example/old", "content": "Old snippet"}})
		defer sx.Close()
		st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: &fallbackRecordingScraper{
			resp: &ScrapedContent{Content: strings.Repeat("Scraped text. ", 40), FinalURL: final, Reader: ReaderFirecrawl}}}
		if got := st.CheckDomains(context.Background(), []string{"docs.example"})[0]; got.Status != want {
			t.Errorf("final URL %s: check = %+v, want %s", final, got, want)
		}
	}
}

// A pool instance that answered a site: probe with no results and its
// upstream engines down was rested as if it had refused. One probe of a
// site no engine indexes benched the whole pool, so the --domains check's
// retry and its canary asked no instance, and the site stayed search-failed
// ("every one of 2 instances refused") where a lone instance called it
// unindexed. Both proofs that site: works are covered: a listed sibling
// with pages, and the canary alone.
func TestEnginesDownPoolReportsTheSiteUnindexed(t *testing.T) {
	down := [][]string{{"google", "CAPTCHA"}}
	cases := []struct {
		name    string
		indexed string
		domains []string
	}{
		{"sibling proves site: works", "indexed.example", []string{"indexed.example", "unseen.example"}},
		{"canary proves site: works", "w3.org", []string{"unseen.example"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := map[string][]map[string]any{tc.indexed: {{"title": "I", "url": "https://" + tc.indexed + "/a", "content": "snippet"}}}
			a, _, _ := newPartialSearXNGServer(t, site, down)
			b, _, _ := newPartialSearXNGServer(t, site, down)
			got := newSearchTools(a.URL+","+b.URL, "", 0).CheckDomains(context.Background(), tc.domains)
			last := got[len(got)-1]
			if last.Domain != "unseen.example" || last.Status != DomainUnindexed {
				t.Errorf("unseen.example = %+v (searchErr=%v), want unindexed", last, last.SearchErr())
			}
		})
	}
}

// DRS-67's rule holds on a real pool: an instance that refused the probe
// never searched the site, so an engines-down answer from the other does
// not make it unindexed, sibling or no sibling.
func TestEnginesDownPoolWithARefusalStaysSearchFailed(t *testing.T) {
	site := map[string][]map[string]any{"indexed.example": {{"title": "I", "url": "https://indexed.example/a", "content": "snippet"}}}
	for _, code := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			partial, _, _ := newPartialSearXNGServer(t, site, [][]string{{"google", "CAPTCHA"}})
			refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Query().Get("q"), "site:indexed.example") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"results":[{"title":"I","url":"https://indexed.example/a","content":"snippet"}]}`))
					return
				}
				w.WriteHeader(code)
			}))
			t.Cleanup(refusing.Close)
			got := newSearchTools(refusing.URL+","+partial.URL, "", 0).
				CheckDomains(context.Background(), []string{"indexed.example", "unseen.example"})
			if got[1].Status != DomainSearchFail {
				t.Errorf("unseen.example = %+v, want search-failed", got[1])
			}
		})
	}
}

// An engines-down answer is not a refusal: the instance answered, and the
// next query asks it again, as one that answered empty. A refusal still
// rests its instance.
func TestEnginesDownAnswerDoesNotRestThePoolInstance(t *testing.T) {
	var downHits, blockedHits atomic.Int32
	downSv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		downHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["google","Suspended: too many requests"]]}`))
	}))
	t.Cleanup(downSv.Close)
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		blockedHits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(blocked.Close)
	c := NewSearXNGClient(downSv.URL+","+blocked.URL, 0)
	for range 2 {
		if _, err := c.Search(context.Background(), "q"); err == nil {
			t.Fatal("Search succeeded, want every instance failing")
		}
	}
	if n := downHits.Load(); n != 2 {
		t.Errorf("engines-down instance asked %d times, want 2 (not rested)", n)
	}
	// One JSON request and its HTML fallback, then rested.
	if n := blockedHits.Load(); n != 2 {
		t.Errorf("refusing instance hit %d times, want 2 (one query, then rested)", n)
	}
}

// The check's retry could find every instance of a pool resting from
// refusals other probes drew meanwhile. It asked nothing, yet its resting
// error replaced the first probe's answers from instances that did search
// the site, and the check could no longer judge them.
func TestRestingRetryKeepsTheFirstProbesAnswer(t *testing.T) {
	first := &poolError{total: 2, errs: []error{
		newEnginesDown([][]string{{"google", "CAPTCHA"}}), newEnginesDown([][]string{{"google", "CAPTCHA"}}),
	}}
	resting := &poolError{total: 2, skipped: 2, errs: []error{&httpError{Code: http.StatusForbidden}, &httpError{Code: http.StatusForbidden}}}
	var mu sync.Mutex
	unseen := 0
	st := &SearchTools{Engine: scriptedEngine{fn: func(q string) ([]SearchResult, error) {
		if strings.Contains(q, "site:indexed.example") {
			return []SearchResult{{URL: "https://indexed.example/a", Content: "snippet"}}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if unseen++; unseen == 1 {
			return nil, first
		}
		return nil, resting
	}}}
	got := st.CheckDomains(context.Background(), []string{"indexed.example", "unseen.example"})
	if got[1].Status != DomainUnindexed {
		t.Errorf("unseen.example = %+v (searchErr=%v), want unindexed from the first probe's answers", got[1], got[1].SearchErr())
	}
}

// A rendered page's browser sent its own requests (network time, component
// updates and their downloads, sign-in and search services) out through the
// read's proxy, which forwarded anything public. The proxy refuses them all
// itself, whichever hosts a browser version picks: a 502 here would mean it
// tried to connect.
func TestPageProxyRefusesTheBrowsersOwnRequests(t *testing.T) {
	p, err := startPageProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, target := range []string{"update.googleapis.com:443", "accounts.google.com:443", "vendor.example:443", "127.0.0.1:443"} {
		if code := proxyConnect(t, p.Addr(), target); code != http.StatusForbidden {
			t.Errorf("CONNECT %s answered %d", target, code)
		}
	}
	client := proxiedClient(p.Addr())
	for _, target := range []string{"http://clients2.google.com/time/1/current", "http://vendor.example/", "http://127.0.0.1/"} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s answered %d", target, resp.StatusCode)
		}
	}
}

// lit wrote a placeholder line for every picture of a PDF. In a slide deck
// one stood right under a heading, where an excerpt looks for the line that
// opens the section, so the model got the placeholder and not that line.
func TestPDFPicturesDoNotDisplaceASectionsFirstLine(t *testing.T) {
	server := newPDFServer(t, "application/pdf", inventedPDF)
	p, err := publicDirect(server.Server, fakeLitParser(t, "slides")).ScrapeURL(context.Background(), "http://public.example/slides.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Content, "![](") {
		t.Errorf("the page text holds image placeholders:\n%s", p.Content)
	}
	got := ExcerptFor(p.Content, []string{"widget output units per shift"}, nil, 600)
	for _, want := range []string{"## Coastal plant", "Figures cover the pilot line only.", "412 units per shift"} {
		if !strings.Contains(got, want) {
			t.Errorf("excerpt misses %q:\n%s", want, got)
		}
	}
}

// lostLits are the ways lit does not start: its path is gone, or (npm's lit
// is a "#!/usr/bin/env node" script) its Node is.
func lostLits(t *testing.T) map[string]*LiteParse {
	t.Helper()
	lits := map[string]*LiteParse{
		"path gone": {Path: filepath.Join(t.TempDir(), "gone", "lit"), MaxPages: 1, Timeout: time.Second},
		"not found": {Path: "deep-research-no-such-lit", MaxPages: 1, Timeout: time.Second},
	}
	if runtime.GOOS != "windows" {
		for _, mode := range []string{"nonode", "norun"} {
			lit := fakeLitParser(t, mode)
			lit.Env = append(os.Environ(), fakeLitEnv+"="+mode)
			lits[mode] = lit
		}
	}
	return lits
}

func widgetPDFServer(t *testing.T) *pdfServer {
	t.Helper()
	return newPDFServer(t, "application/pdf", buildTestPDF(t, "Widget", [][]string{{"BT /F1 12 Tf 72 720 Td (Widget output reached 412 units.) Tj ET"}}, false))
}

// litNotices has st log to a list of its lines about lit; the returned
// function reads it.
func litNotices(st *SearchTools) func() []string {
	var mu sync.Mutex
	var notices []string
	st.SetLogger(func(m string) {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(m, "liteparse") {
			notices = append(notices, strings.TrimSpace(m))
		}
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(notices)
	}
}

// A lit that did not start left every PDF to its search snippet, though the
// built-in parser reads them with liteparse_path unset. The run says so once,
// whichever of its readers met the failure, and not once per PDF.
func TestLostLitLeavesPDFsToTheBuiltInParser(t *testing.T) {
	for name, lit := range lostLits(t) {
		t.Run(name, func(t *testing.T) {
			server := widgetPDFServer(t)
			reader := func() *DirectClient {
				c := publicDirect(server.Server, lit)
				c.BuiltinPDF = DefaultDirectPDF()
				return c
			}
			var results []map[string]any
			for _, u := range []string{"a", "b", "c"} {
				results = append(results, map[string]any{"title": "Widget", "url": "http://public.example/" + u + ".pdf", "content": "Search snippet"})
			}
			sx := newSearXNGServer(t, results)
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), Scraper: reader(), Direct: reader(), MaxURLsPerQuery: 3, ScrapeParallelism: 3}
			notices := litNotices(st)
			got, err := st.Search(context.Background(), "widget", nil)
			if err != nil || len(got.Findings) != 3 {
				t.Fatalf("results %+v, err %v; want 3 findings", got, err)
			}
			for _, f := range got.Findings {
				if f.Reader != ReaderDirectPDF || !strings.Contains(f.Content, "412 units") {
					t.Errorf("finding %+v", f)
				}
			}
			for _, read := range []func(context.Context, string) (*SearchFinding, SourceSignal){st.Revisit, st.ReadLinked} {
				if f, sig := read(context.Background(), "http://public.example/again.pdf"); f == nil || f.Reader != ReaderDirectPDF {
					t.Errorf("read again %+v, signal %+v", f, sig)
				}
			}
			said := notices()
			if len(said) != 1 || !strings.HasPrefix(said[0], "liteparse did not start (") || !strings.HasSuffix(said[0], "); PDFs read with the built-in reader") {
				t.Errorf("notices %q, want one", said)
			}
		})
	}
}

// doctor --pdf, and the read of a URL a model names with no scraper: the
// built-in parser reads the PDF and the reason lit did not is kept.
func TestCheckPDFSaysLitDidNotStart(t *testing.T) {
	for name, lit := range lostLits(t) {
		reader := publicDirect(widgetPDFServer(t).Server, lit)
		reader.BuiltinPDF = DefaultDirectPDF()
		read, err := (&SearchTools{Named: reader}).CheckPDF(context.Background(), checkedPDF)
		if err != nil || read.Page.Reader != ReaderDirectPDF || read.LiteParse == nil {
			t.Errorf("%s: read %+v, err %v", name, read, err)
			continue
		}
		// The missing program is named, without the control characters.
		if want := "exit status 127: env: 'node': No such file or directory[2J"; name == "nonode" && read.LiteParse.Error() != "liteparse: "+want {
			t.Errorf("reason %q, want %q", read.LiteParse, want)
		}
	}
}

// Beside another scraper a lost lit leaves PDFs to that scraper, as with
// liteparse_path unset; the notice names it.
func TestLostLitBesideAScraperIsSaidOnce(t *testing.T) {
	for name, lit := range lostLits(t) {
		sc := &scrapeRecorder{}
		st := &SearchTools{Scraper: sc, PDFs: publicDirect(widgetPDFServer(t).Server, lit)}
		notices := litNotices(st)
		for _, u := range []string{"http://public.example/a.pdf", "http://public.example/b.pdf"} {
			if page, err := st.body(context.Background(), SearchResult{URL: u}); err != nil || page.Reader != ReaderFirecrawl {
				t.Errorf("%s: page %+v, err %v", name, page, err)
			}
		}
		if said := notices(); len(said) != 1 || !strings.HasSuffix(said[0], "; PDFs read with "+sc.Name()) {
			t.Errorf("%s: notices %q", name, said)
		}
	}
}

// Only a lit that did not start is replaced: one that failed on the file or
// ran out of time is the PDF's failure, and a stopped run starts no other
// parser and says nothing.
func TestBuiltInParserDoesNotReplaceALitThatRan(t *testing.T) {
	server := widgetPDFServer(t)
	parse := func(ctx context.Context, lit *LiteParse) error {
		c := publicDirect(server.Server, lit)
		c.BuiltinPDF = &DirectPDF{extract: func(context.Context, []byte, int) (string, string, error) {
			t.Error("the built-in parser was started")
			return "", "text", nil
		}}
		st := &SearchTools{}
		st.SetLogger(func(m string) { t.Errorf("logged %q", m) })
		_, _, _, err := c.parsePDF(st.withLitNotice(ctx), inventedPDF)
		return err
	}
	for mode, want := range map[string]string{"fail": "invalid PDF format", "slow": "gave up after"} {
		lit := fakeLitParser(t, mode)
		if mode == "slow" {
			lit.Timeout = 300 * time.Millisecond
		}
		if err := parse(context.Background(), lit); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", mode, err, want)
		}
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	for name, lit := range lostLits(t) {
		if err := parse(stopped, lit); !errors.Is(err, context.Canceled) {
			t.Errorf("%s, stopped: err = %v", name, err)
		}
	}
}

// The --domains check reads sample pages before the run has a log: with the
// live UI and --jsonl its lines are dropped, and a sampled PDF used up the
// run's one notice there. The run's own first PDF read says it, once.
func TestDomainCheckLeavesTheLostLitNoticeToTheRun(t *testing.T) {
	for _, reader := range []string{"the built-in reader", ScraperFirecrawl} {
		t.Run(reader, func(t *testing.T) {
			server := widgetPDFServer(t)
			pdfs := publicDirect(server.Server, &LiteParse{Path: "deep-research-no-such-lit", MaxPages: 1, Timeout: time.Second})
			sx := newSearXNGServer(t, []map[string]any{
				{"title": "Widget", "url": "http://public.example/a.pdf", "content": "Search snippet"},
				{"title": "Widget", "url": "http://public.example/b.pdf", "content": "Search snippet"},
			})
			st := &SearchTools{Engine: NewSearXNGClient(sx.URL, time.Second), MaxURLsPerQuery: 3, ScrapeParallelism: 2}
			if reader == ScraperFirecrawl {
				st.Scraper, st.PDFs = &scrapeRecorder{}, pdfs
			} else {
				pdfs.BuiltinPDF = DefaultDirectPDF()
				st.Scraper = pdfs
			}
			dropped := litNotices(st)
			if checks := st.CheckDomains(context.Background(), []string{"public.example"}); !checks[0].Usable() || server.hits.Load() == 0 {
				t.Fatalf("the check read no PDF: %+v, %d downloads", checks, server.hits.Load())
			}
			var mu sync.Mutex
			var said []string
			ctx := WithSearchLog(context.Background(), func(m string) {
				mu.Lock()
				defer mu.Unlock()
				if strings.Contains(m, "liteparse") {
					said = append(said, m)
				}
			})
			if _, err := st.Search(ctx, "widget", nil); err != nil {
				t.Fatal(err)
			}
			if len(said) != 1 || !strings.HasSuffix(said[0], "; PDFs read with "+reader) || len(dropped()) != 0 {
				t.Errorf("run said %q, check said %q; want one notice, in the run", said, dropped())
			}
		})
	}
}

// The serve page finds a revisited page's saved text by drsh's own rule for
// one page (canonicalURL, web/static/js/util.js). Without a table both are
// held to, the page took "/wiki/Café" and "/wiki/Caf%C3%A9" for two and the
// text did not open.
func TestCanonicalURLMatchesThePagesTable(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "web", "browser", "testdata", "canonical-urls.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table [][2]string
	if err := json.Unmarshal(raw, &table); err != nil || len(table) == 0 {
		t.Fatalf("%d addresses: %v", len(table), err)
	}
	for _, c := range table {
		if got := CanonicalURL(c[0]); got != c[1] {
			t.Errorf("CanonicalURL(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

// enginesDownServer is a SearXNG that is up and whose engines all refuse it.
func enginesDownServer(t *testing.T, unresponsive string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":` + unresponsive + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A SearXNG that was up with its engines refusing it failed with no next
// step, and several of them read "2 rate-limited", as if they had refused:
// no engine was named.
func TestEnginesDownNamesTheEnginesAndTheNextStep(t *testing.T) {
	limited := enginesDownServer(t, `[["engine a","CAPTCHA"],["engine b","Suspended: too many requests"]]`)
	captcha := enginesDownServer(t, `[["engine a","CAPTCHA"]]`)
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	t.Cleanup(blocked.Close)
	for _, tc := range []struct {
		name, urls string
		public     bool
		want       string // the end of the message
		fix        bool
	}{
		{"one", limited, false, "no results, and its engines did not answer: engine a (CAPTCHA), engine b (Suspended: too many requests)", true},
		{"one, a CAPTCHA alone", captcha, false, "its engines did not answer: engine a (CAPTCHA)", true},
		{"several, each engine once", limited + "," + captcha, false, "all 2 SearXNG instances failed: no results, and their engines did not answer: engine a (CAPTCHA), engine b (Suspended: too many requests)", true},
		{"one of them refusing itself", captcha + "," + blocked.URL, false, "all 2 SearXNG instances failed: " + captcha + ": running, but its search engines gave no answer: engine a (CAPTCHA); " + blocked.URL + ": blocked", false},
		{"blocked", blocked.URL, false, "", false},
		{"public", limited + "," + captcha, true, "all 2 public SearXNG instances failed: 1 rate-limited, 1 failed otherwise", false},
		{"the only public one", captcha, true, "its engines did not answer: engine a (CAPTCHA)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewSearXNGClient(tc.urls, 0)
			c.Public = tc.public
			_, err := c.Search(context.Background(), "q")
			if err == nil || !strings.HasSuffix(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to end %q", err, tc.want)
			}
			fix := EnginesDownFix(err)
			if (fix != "") != tc.fix {
				t.Errorf("fix = %q, want one: %v", fix, tc.fix)
			}
			if tc.fix && (!strings.Contains(fix, "wait a few minutes") || !strings.Contains(fix, "settings.yml") || !strings.Contains(fix, "drsh setup search")) {
				t.Errorf("fix = %q", fix)
			}
		})
	}
}

// Of the reader's own instances, one down and one refused by its engines were
// "1 rate-limited, 1 unreachable": neither the address to see to nor the
// engines were named.
func TestOwnInstancesThatFailDifferentlyAreNamed(t *testing.T) {
	refused := enginesDownServer(t, `[["engine a","CAPTCHA"],["engine b","Suspended: too many requests"]]`)
	captcha := enginesDownServer(t, `[["engine a","CAPTCHA"]]`)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "<script>error page</script>")
	}))
	t.Cleanup(broken.Close)
	gone := func() string {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		return srv.URL
	}
	dead, dead2 := gone(), gone()
	withLogin := strings.Replace(dead, "http://", "http://someone:hunter2hunter2@", 1) + "/sk-pathkey"
	const engines = ": running, but its search engines gave no answer: engine a (CAPTCHA)"
	for _, tc := range []struct {
		name, urls string
		public     bool
		want       []string
		down       string // UnreachableInstances
	}{
		{"one down, one refused", refused + "," + dead, false, []string{"all 2 SearXNG instances failed: " + refused + engines + ", engine b (Suspended: too many requests); " + dead + ": unreachable ("}, dead},
		{"credentials", refused + "," + withLogin, false, []string{"; " + dead + ": unreachable ("}, dead},
		{"both down", dead + "," + dead2, false, []string{dead + ": unreachable (", "; " + dead2 + ": unreachable ("}, dead + " and " + dead2},
		{"one kind, two causes", captcha + "," + broken.URL, false, []string{captcha + engines + "; " + broken.URL + ": status 502"}, ""},
		{"alike", broken.URL + "," + broken.URL + "/x", false, []string{"all 2 SearXNG instances failed: 2 failed otherwise"}, ""},
		{"public", refused + "," + dead, true, []string{"all 2 public SearXNG instances failed: 1 rate-limited, 1 unreachable"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewSearXNGClient(tc.urls, 0)
			c.Public = tc.public
			_, err := c.Search(context.Background(), "q")
			_, again := c.Search(context.Background(), "q") // the down ones rest now
			for _, err := range []error{err, again} {
				if err == nil {
					t.Fatal("the search passed")
				}
				msg := err.Error()
				for _, secret := range []string{"hunter2", "someone", "pathkey", "<script>"} {
					if strings.Contains(msg, secret) {
						t.Errorf("%q holds %q", msg, secret)
					}
				}
				if got := UnreachableInstances(err); got != tc.down {
					t.Errorf("unreachable = %q, want %q", got, tc.down)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %q, want %q in it", err, want)
				}
				if !tc.public && tc.down != "" && !strings.Contains(again.Error(), want) {
					t.Errorf("resting: err = %q, want %q in it", again, want)
				}
			}
		})
	}
}

// A documentation page structured as parameter term headings (`name` (`type`) #)
// followed by description paragraphs that do not repeat the identifier (such as
// PostgreSQL 17's runtime-config-resource.html for shared_buffers and
// vacuum_buffer_usage_limit) kept only the bare parameter line and dropped its
// default value ("128MB") from the excerpt because queryWords split snake_case
// identifiers on '_' and term headings did not lift their following definition.
func TestExcerptKeepsDefinitionParagraphAfterTermHeading(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Server Configuration: Resource Consumption\n\n## 19.4.1. Memory\n\n")
	sb.WriteString("`shared_buffers` (`integer`) #\n\n")
	sb.WriteString("Sets the amount of memory the database server uses for shared memory buffers. The default is typically 128 megabytes (`128MB`), but might be less if your kernel settings will not support it.\n\n")
	for i := range 25 {
		fmt.Fprintf(&sb, "`pg_cache_%d_buffers` (`integer`) #\n\n", i)
		fmt.Fprintf(&sb, "Specifies the amount of shared memory to use to cache buffer contents for subsystem %d during vacuum maintenance operations, with documented defaults and behavior.\n\n", i)
	}
	sb.WriteString("`vacuum_buffer_usage_limit` (`integer`) #\n\n")
	sb.WriteString("Specifies the size of the Buffer Access Strategy used by the `VACUUM` and `ANALYZE` commands. The default value is `2MB`.\n\n")
	sb.WriteString("`huge_pages` (`enum`) #\n\n")
	sb.WriteString("Enables or disables the use of huge pages on operating systems that support them.\n")

	query := "Find the documented defaults and behavior of shared_buffers and vacuum_buffer_usage_limit in PostgreSQL 17"
	got := ExcerptNumbered(sb.String(), []string{query}, nil, 1600, 11)
	if !strings.Contains(got, "128 megabytes (`128MB`)") {
		t.Errorf("excerpt dropped shared_buffers default paragraph:\n%s", got)
	}
	if !strings.Contains(got, "Buffer Access Strategy used by the `VACUUM`") {
		t.Errorf("excerpt dropped vacuum_buffer_usage_limit description paragraph:\n%s", got)
	}
	// Control: unqueried parameter must not enter the tight excerpt, and budget stays bounded.
	if strings.Contains(got, "huge pages") {
		t.Errorf("control: unqueried huge_pages definition entered tight excerpt:\n%s", got)
	}
	if len(got) > 2100 {
		t.Errorf("control: excerpt exceeded reasonable tagged budget: %d bytes", len(got))
	}
}

// When a claim paraphrases a plural/agent noun ("repeaters") while the long
// fetched paper uses the root ("repeat takers"), lexical excerpting missed the
// supporting passage deep in the paper because "repeaters" is not a substring
// of "repeat takers".
func TestExcerptWithRefsFindsMorphologicalVariantOfQueryTerm(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Bar Exam Re-Evaluation\n\n")
	sb.WriteString("Abstract: February estimates are heavily skewed toward test-takers who failed earlier administrations.\n\n")
	for i := range 45 {
		fmt.Fprintf(&sb, "Section %d discusses general psychometric scaling, February bar administration dates, and examinee score distributions across jurisdictions without addressing who retakes the test.\n\n", i)
	}
	sb.WriteString("This bias arises because the majority of those who take the February exam are repeat takers who failed the July exam, and repeat takers score much lower than first-timers.\n\n")
	for i := range 25 {
		fmt.Fprintf(&sb, "Appendix %d lists supplementary tables of essay grading rubrics and test taker counts by state.\n\n", i)
	}

	claim := "Martinez argues that measuring against February test takers gave an unfair advantage because February test takers are mostly repeaters who tend to score lower than first-timers."
	got := ExcerptWithRefs(sb.String(), "GPT-4 bar exam percentile", 2000, []string{claim}, nil, 2000)
	if !strings.Contains(got, "majority of those who take the February exam are repeat takers") {
		t.Errorf("excerpt omitted supporting 'repeat takers' passage:\n%s", got)
	}
	// Control: unrelated appendix noise must not displace the supporting passage and limit holds.
	if len(got) > 2050 {
		t.Errorf("control: excerpt exceeded limit: %d bytes", len(got))
	}
}

// A long page none of whose blocks matched was shown to the analyzer under
// one [source.1] tag, so a claim taken from its second paragraph named the
// page's heading. Every tag must name the block it stands before.
func TestExcerptNumberedTagsEachBlockWhenNoneMatches(t *testing.T) {
	lead := "The unit supports 4096 concurrent connections. " + strings.Repeat("It ships in a plain grey box. ", 12)
	page := "# Widget guide\n\n" + lead + "\n \n\n\n" + strings.Repeat("The box is grey and has a round lid – nothing else.\n\n", 300)
	for _, limit := range []int{0, 5, 40, 1500, 1501, 1502, 1503, 8000} {
		got := ExcerptNumbered(page, []string{"operating limits"}, nil, limit, 7)
		if len(got) > limit || !utf8.ValidString(got) {
			t.Errorf("limit %d: %d bytes, valid UTF-8 %v", limit, len(got), utf8.ValidString(got))
		}
		if limit < 1500 {
			continue
		}
		if len(got) < limit-20 {
			t.Errorf("limit %d: only %d bytes of the page's start shown", limit, len(got))
		}
		parts := strings.Split(got, "[7.")[1:]
		if len(parts) < 5 {
			t.Fatalf("limit %d: %d tagged blocks:\n%s", limit, len(parts), got)
		}
		for i, part := range parts {
			num, text, _ := strings.Cut(part, "] ")
			n, err := strconv.Atoi(num)
			if err != nil {
				t.Fatalf("limit %d: tag %q", limit, num)
			}
			text = strings.TrimSpace(text)
			want := BlockPassage(page, n, "", len(page))
			// Only the last block shown may be clipped.
			if text == "" || text != want && (i < len(parts)-1 || !strings.HasPrefix(want, text)) {
				t.Errorf("limit %d: [7.%d] shows %q, resolves to %q", limit, n, text, want)
			}
		}
		if !strings.HasPrefix(got, "[7.1] # Widget guide\n\n[7.2] The unit supports 4096 concurrent connections.") {
			t.Errorf("limit %d: starts %q", limit, got[:100])
		}
	}
}

// A page that is one long block keeps its start under its only tag.
func TestExcerptNumberedTagsAnUnbrokenPageThatDoesNotMatch(t *testing.T) {
	page := strings.Repeat("The box is grey. ", 100)
	got := ExcerptNumbered(page, []string{"operating limits"}, nil, 200, 2)
	if len(got) != 200 || got != "[2.1] "+page[:194] {
		t.Errorf("excerpt = %q", got)
	}
}

// A pool's errors, which a run writes to its events and its saved record,
// named each instance with the password in its address.
func TestSearXNGPoolErrorsCarryNoCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no "+r.RequestURI, http.StatusBadGateway)
	}))
	defer srv.Close()
	host := srv.Listener.Addr().String()
	c := NewSearXNGClient("http://annuser:dummy-pw@"+host+",http://"+host+"/sk-dummy-pw-1234,http://annuser:dummy-pw@127.0.0.1:1", time.Second)
	for range 2 { // the second finds them resting
		_, err := c.Search(context.Background(), "q")
		pe, ok := errors.AsType[*poolError](err)
		if !ok {
			t.Fatalf("err = %v, want a pool's", err)
		}
		all := pe.Error() + " " + errors.Join(pe.errs...).Error()
		if strings.Contains(all, "dummy") || strings.Contains(all, "annuser") || !strings.Contains(all, "http://"+host+": ") {
			t.Errorf("errors = %s", all)
		}
	}
	if got := c.Preferred(); got != "http://"+host {
		t.Errorf("Preferred() = %q", got)
	}
}

// A server's answer is read only so far, which can cut the key it repeats.
func TestWithoutSecretsTakesOutAKeyCutShort(t *testing.T) {
	const at = "http://sx.example/sk-dummy-1234567"
	for text, want := range map[string]string{
		"Cannot GET /sk-dummy-1234567/search": "Cannot GET /redacted/search",
		"Cannot GET /sk-dummy-12":             "Cannot GET /redacted",
		"Cannot GET /search":                  "Cannot GET /search",
	} {
		if got := withoutSecrets(at, text); got != want {
			t.Errorf("withoutSecrets(%q) = %q, want %q", text, got, want)
		}
	}
	const digits = "http://sx.example/12345678901234567890"
	if got := withoutSecrets(digits, "Cannot GET /1234567"); got != "Cannot GET redacted" {
		t.Errorf("a cut path of digits: %q", got)
	}
}

// cmapTestPDF is a one-page PDF whose only font maps two-byte codes to text
// through the given ToUnicode program, and whose page shows codes 1 to 4.
func cmapTestPDF(t *testing.T, cmap string) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, body := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type0 /BaseFont /Invented /Encoding /Identity-H /ToUnicode 5 0 R >>",
		pdfStreamObj(t, cmap, true),
		pdfStreamObj(t, "BT /F1 12 Tf 72 720 Td <0001000200030004> Tj ET", true),
	} {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}

// The built-in reader did not know dup, which the usual CIDSystemInfo preamble
// of a character map uses, and gave up on the whole PDF with "def of non-name".
// Other dictionary operators it could not follow lost the document the same way.
func TestDirectPDFReadsCharacterMapDictionaries(t *testing.T) {
	const mapping = `1 begincodespacerange <0001> <0004> endcodespacerange
2 beginbfchar <0001> <0054> <0002> <0061> endbfchar
1 beginbfrange <0003> <0004> <0072> endbfrange
`
	for name, cmap := range map[string]string{
		"dup": `/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
/CIDSystemInfo 3 dict dup begin
  /Registry (invented) def
  /Ordering (Invented-UCMap) def
  /Supplement 0 def
end def
/CMapName /Invented-UCMap def
/CMapType 2 def
` + mapping + `endcmap
CMapName currentdict /CMap defineresource pop
end
end
`,
		"def of a non-name":  "1 dict begin (key) 1 def\n" + mapping + "end",
		"def without a dict": "/Key 1 def\n" + mapping,
		"begin of a number":  "1 dict begin 7 begin /Key 1 def end /Key 2 def end\n" + mapping,
		"end without begin":  "end currentdict pop\n" + mapping,
	} {
		t.Run(name, func(t *testing.T) {
			_, text, err := DefaultDirectPDF().Parse(context.Background(), cmapTestPDF(t, cmap))
			if err != nil || text != "Tars" {
				t.Fatalf("text = %q, err = %v, want %q", text, err, "Tars")
			}
		})
	}
}

// Skipping what a character map gets wrong must not skip the limits.
func TestDirectPDFCharacterMapKeepsItsLimits(t *testing.T) {
	for want, cmap := range map[string]string{
		"dict stack overflow":        strings.Repeat("7 begin ", 65),
		"interpreter stack overflow": "1 " + strings.Repeat("dup ", 65536),
		"interpreter op limit":       strings.Repeat("end ", 500_000),
	} {
		_, _, err := DefaultDirectPDF().Parse(context.Background(), cmapTestPDF(t, cmap))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

// A 404 from the reader's own SearXNG stopped a run with fallbacks and gave no
// next step. Only their own address is theirs to check: a public instance's is
// not, nor is another service's 404, nor a pool where one failed otherwise.
func TestOwnSearXNG404SaysWhichAddressToCheck(t *testing.T) {
	missing := newFakeEngine(t, http.StatusNotFound, "nope")
	limited := newFakeEngine(t, http.StatusTooManyRequests, "")
	const fix = "searxng_url (SEARXNG_URL)"
	for name, tc := range map[string]struct {
		urls   string
		public bool
		want   bool
	}{
		"one":               {missing.URL, false, true},
		"all of several":    {missing.URL + "," + missing.URL + "/x", false, true},
		"one of several":    {missing.URL + "," + limited.URL, false, false},
		"a public instance": {missing.URL, true, false},
		"public instances":  {missing.URL + "," + missing.URL + "/x", true, false},
	} {
		c := NewSearXNGClient(tc.urls, 0)
		c.Public = tc.public
		_, err := c.Search(context.Background(), "q")
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		if got := EngineFix(err); strings.Contains(got, fix) != tc.want {
			t.Errorf("%s: fix %q for %v", name, got, err)
		}
	}
	if got := EngineFix(&httpError{Code: http.StatusNotFound, Keyed: true, Service: true}); got != "" {
		t.Errorf("a hosted engine's 404: fix %q", got)
	}
}

// The note that a run did not fall back names the engine left unasked, and
// is absent where there was none left or the failure was no setting.
func TestSettingStopNoteNamesTheEngineNotAsked(t *testing.T) {
	missing, down := newFakeEngine(t, http.StatusNotFound, "nope"), newFakeEngine(t, http.StatusBadGateway, "")
	for name, tc := range map[string]struct {
		o    Options
		want string
	}{
		"first":      {Options{SearXNGURL: missing.URL, Fallback: "degoog", DegoogURL: down.URL}, "degoog was not asked"},
		"last":       {Options{Engine: "degoog", DegoogURL: down.URL, Fallback: "searxng", SearXNGURL: missing.URL}, ""},
		"no setting": {Options{SearXNGURL: down.URL, Fallback: "degoog", DegoogURL: down.URL}, ""},
	} {
		st, err := NewSearchToolsFrom(tc.o, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.Search(context.Background(), "q", nil)
		if got := SettingStopNote(err); err == nil || (got == "") != (tc.want == "") || !strings.HasSuffix(got, tc.want) {
			t.Errorf("%s: note %q for %v", name, got, err)
		}
	}
}

// schemeScraper reads only the addresses it holds text for.
type schemeScraper struct {
	mu    sync.Mutex
	pages map[string]string
	asked []string
}

func (*schemeScraper) Name() string { return "stub" }

func (s *schemeScraper) ScrapeURL(_ context.Context, url string) (*ScrapedContent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, url)
	text, ok := s.pages[url]
	if !ok {
		return nil, errors.New("connection refused")
	}
	return &ScrapedContent{URL: url, Content: text, Reader: "stub"}, nil
}

// A search returns a page at http and at https, one source: when only the
// second address answers, the page is read there and not left a snippet.
func TestSearchReadsAPageAtItsOtherScheme(t *testing.T) {
	const plain, secure = "http://tides.example/atlas", "https://tides.example/atlas"
	long := strings.Repeat("tides turn twice a day ", 20)
	for name, tc := range map[string]struct {
		pages  map[string]string
		status string
		text   string
		asked  []string
	}{
		"first answers":  {map[string]string{plain: long, secure: long + "at https"}, "ok", long, []string{plain}},
		"first is thin":  {map[string]string{plain: "tides moved", secure: long}, "ok", long, []string{plain, secure}},
		"both are thin":  {map[string]string{plain: "tides moved", secure: "tides"}, "ok", "tides moved", []string{plain, secure}},
		"first fails":    {map[string]string{secure: "tides, see [ports](/ports)"}, "ok", "tides, see [ports](/ports)", []string{plain, secure}},
		"first is empty": {map[string]string{plain: " ", secure: "tides at https"}, "ok", "tides at https", []string{plain, secure}},
		"neither":        {nil, "degraded", "tides snippet", []string{plain, secure}},
	} {
		t.Run(name, func(t *testing.T) {
			server := newSearXNGServer(t, []map[string]any{
				{"title": "Tides", "url": plain, "content": "", "engine": "a"},
				{"title": "Tides", "url": secure, "content": "tides snippet", "engine": "b"},
			})
			st := newSearchTools(server.URL, "", time.Second)
			scraper := &schemeScraper{pages: tc.pages}
			st.Scraper = scraper
			res, err := st.Search(t.Context(), "tides", []string{"tides"})
			if err != nil || len(res.Findings) != 1 {
				t.Fatalf("%+v, %v, want one finding", res, err)
			}
			f := res.Findings[0]
			if f.URL != plain || f.Content != tc.text || res.Signals[0].Status != tc.status || !slices.Equal(scraper.asked, tc.asked) {
				t.Errorf("%s: %q, %s, after asking %v", f.URL, f.Content, res.Signals[0].Status, scraper.asked)
			}
			if name == "first fails" && !slices.Equal(linkURLs(f.Links), []string{"https://tides.example/ports"}) {
				t.Errorf("links %v, want them resolved where the page was read", linkURLs(f.Links))
			}
		})
	}
}

// Two searches at once, one given the page at http and one at https: the
// http scrape's failure is not the https one's.
func TestAnHTTPScrapeIsNotSharedWithHTTPS(t *testing.T) {
	if flightKey("http://tides.example/a/") == flightKey("https://tides.example/a") {
		t.Error("one flight reads both addresses")
	}
	if flightKey("http://tides.example:80/a/") != flightKey("HTTP://tides.example/a") {
		t.Error("one address took two flights")
	}
}

// Two engines return a page at http and at https, each with its own snippet:
// judged by the first's alone, a page the second showed to be on the
// subject was dropped as off-topic without a read.
func TestSearchRanksAPageByTheBetterOfItsTwoResults(t *testing.T) {
	const plain, secure = "http://tides.example/atlas", "https://tides.example/atlas"
	home := map[string]any{"title": "Atlas", "content": "Home", "engine": "a"}
	about := map[string]any{"title": "Atlas of the coast", "content": "Tides in estuaries, by month", "engine": "b"}
	titled := map[string]any{"title": "Tides and estuaries", "content": "", "engine": "b"}
	at := func(u string, r map[string]any) map[string]any {
		r = maps.Clone(r)
		r["url"] = u
		return r
	}
	terms := []string{"tides", "estuaries"}
	for name, tc := range map[string]struct {
		results []map[string]any
		instant bool
		pages   map[string]string
		text    string
	}{
		"second is relevant":            {[]map[string]any{at(plain, home), at(secure, about)}, false, map[string]string{plain: "the page"}, "the page"},
		"first is relevant":             {[]map[string]any{at(plain, about), at(secure, home)}, false, nil, "Tides in estuaries, by month"},
		"second is relevant, no read":   {[]map[string]any{at(plain, home), at(secure, about)}, false, nil, "Tides in estuaries, by month"},
		"second is only a title":        {[]map[string]any{at(plain, home), at(secure, titled)}, false, nil, "Home"},
		"second is relevant, instantly": {[]map[string]any{at(plain, home), at(secure, about)}, true, map[string]string{secure: "the page"}, "the page"},
	} {
		t.Run(name, func(t *testing.T) {
			st := newSearchTools(newSearXNGServer(t, tc.results).URL, "", time.Second)
			st.Scraper = &schemeScraper{pages: tc.pages}
			ctx := t.Context()
			if tc.instant {
				ctx = WithAnyTermMatch(ctx)
			}
			res, err := st.Search(ctx, "tides estuaries", terms)
			if err != nil || len(res.Findings) != 1 || len(res.Skipped) != 0 {
				t.Fatalf("%+v, %v, want the page kept", res, err)
			}
			if f := res.Findings[0]; f.URL != plain || f.Content != tc.text {
				t.Errorf("%s: %q, want %q at the first address", f.URL, f.Content, tc.text)
			}
		})
	}
	st := newSearchTools(newSearXNGServer(t, []map[string]any{at(plain, home), at(secure, home)}).URL, "", time.Second)
	if res, err := st.Search(t.Context(), "tides estuaries", terms); err != nil || len(res.Findings) != 0 || len(res.Skipped) != 1 {
		t.Errorf("%+v, %v, want a page neither result shows relevant skipped once", res, err)
	}
}

// One result's title and the other's snippet matched a term each, and scored
// together they took the budget's last place from a page that beat both.
func TestAPagesTwoResultsAreScoredApart(t *testing.T) {
	const plain, secure, rival = "http://tides.example/atlas", "https://tides.example/atlas", "https://rival.example/"
	server := newSearXNGServer(t, []map[string]any{
		{"title": "Tides", "url": plain, "content": "", "engine": "a"},
		{"title": "Atlas", "url": secure, "content": "estuaries by month", "engine": "b"},
		{"title": "Coast", "url": rival, "content": "tides, estuaries", "engine": "a"},
	})
	st := newSearchTools(server.URL, "", time.Second)
	st.Scraper, st.MaxURLsPerQuery = &schemeScraper{}, 1
	res, err := st.Search(t.Context(), "tides", []string{"tides", "estuaries", "moorings"})
	if err != nil || len(res.Findings) != 1 || res.Findings[0].URL != rival {
		t.Errorf("%+v, %v, want the one place given to %s", res, err, rival)
	}
}

// The planner's leads are not ranked, and are shown the snippet either
// address came with.
func TestALeadTakesItsOtherAddresssSnippet(t *testing.T) {
	server := newSearXNGServer(t, []map[string]any{
		{"title": "Atlas", "url": "http://tides.example/atlas", "content": "", "engine": "a"},
		{"title": "Atlas", "url": "https://tides.example/atlas", "content": "tides by month", "engine": "b"},
	})
	res, err := newSearchTools(server.URL, "", time.Second).Leads(t.Context(), "tides", 5)
	if err != nil || len(res) != 1 || res[0].Content != "tides by month" {
		t.Errorf("%+v, %v", res, err)
	}
}

// The --domains check reads a page's two addresses as a run does: judged by
// the first alone, a site a run could use stopped it before planning.
func TestCheckDomainsUsesAPagesOtherAddress(t *testing.T) {
	const plain, secure = "http://tides.example/atlas", "https://tides.example/atlas"
	long := strings.Repeat("tides turn twice a day ", 20)
	server := newSearXNGServer(t, []map[string]any{
		{"title": "Atlas", "url": plain, "content": "", "engine": "a"},
		{"title": "Atlas", "url": secure, "content": "tides by month", "engine": "b"},
	})
	for name, tc := range map[string]struct {
		pages map[string]string
		want  string
	}{
		"neither can be read":   {nil, DomainSnippetOnly},
		"the second can":        {map[string]string{secure: long}, DomainOK},
		"the first gives a bit": {map[string]string{plain: "moved", secure: long}, DomainOK},
	} {
		t.Run(name, func(t *testing.T) {
			st := newSearchTools(server.URL, "", time.Second)
			st.Scraper = &schemeScraper{pages: tc.pages}
			got := st.CheckDomains(t.Context(), []string{"tides.example"})[0]
			if got.Status != tc.want || !got.Usable() || got.Pages != 1 {
				t.Errorf("%+v, want %s from one page", got, tc.want)
			}
		})
	}
}

// When the parent context ends, dialWebSocket's AfterFunc can close the
// connection before renderPage's child context is marked done; the read
// must still report the context timeout as the page not settling rather than
// a lost browser connection.
func TestRenderPageReportsTimeoutWhenSocketClosesFirst(t *testing.T) {
	for range 10 {
		f := newFakeCDP(t)
		f.html["https://tides.example/app"] = []string{appShell}
		f.html["https://tides.example/next"] = []string{renderedTide}
		f.scriptNav = "https://tides.example/next"
		f.scriptNavNoLoad = true
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		// Extra child contexts stretch parent.children iteration so
		// dialWebSocket's AfterFunc runs before renderPage's child is cancelled.
		cancels := make([]context.CancelFunc, 2000)
		for i := range cancels {
			_, cancels[i] = context.WithCancel(ctx)
		}
		page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
		cancel()
		for _, c := range cancels {
			c()
		}
		if page != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("page %+v, err %v; want context.DeadlineExceeded", page, err)
		}
	}
}
