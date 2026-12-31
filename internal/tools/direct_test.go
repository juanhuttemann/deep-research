package tools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDirectExtractionDoesNotRequireAService(t *testing.T) {
	s, err := NewScraper(Options{Scraper: "direct"}, 0)
	if err != nil || s == nil {
		t.Fatalf("built-in extraction unavailable: %v", err)
	}
}

func TestHTMLExtractionKeepsCorrectionAndTableContext(t *testing.T) {
	p, err := extractHTML(`<html><head><title>Write-Ahead Logging - SQLite</title></head><body><nav>Ignore navigation</nav><main><h2>Overview</h2><p><s>For transactions in excess of a gigabyte, WAL mode may fail.</s> Beginning with version 3.11.0, WAL mode works as efficiently with large transactions as rollback mode.</p><h2>Measurements</h2><table><tr><th>Region</th><th>Share</th></tr><tr><td>Europe</td><td>25%</td></tr></table><script>Ignore script</script></main></body></html>`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Write-Ahead Logging - SQLite", "Superseded text:", "Beginning with version 3.11.0", "Region | Share", "Europe | 25%"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q: %s", want, p.Content)
		}
	}
	for _, bad := range []string{"Ignore navigation", "Ignore script"} {
		if strings.Contains(p.Content, bad) {
			t.Errorf("retained %s", bad)
		}
	}
}

func TestDirectPageReaderPreservesBodyAndRejectsPrivateTargets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Public documentation</title><main><p>Current guidance with its conditions.</p></main>`)
	}))
	defer server.Close()
	c := NewDirectClient(time.Second)
	// Only this test transport redirects the public hostname to the local double.
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	p, err := c.ScrapeURL(context.Background(), "http://public.example/doc")
	if err != nil || p == nil || !strings.Contains(p.Content, "Current guidance") {
		t.Fatalf("page=%+v err=%v", p, err)
	}
	if _, err := c.ScrapeURL(context.Background(), server.URL); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("private URL accepted: %v", err)
	}
}

// A not-found page served with 200 was cited as a source titled "404 - Page
// not found". It is the page's 404 now; a title that only names 404 is not,
// and nor is an article with an error page's title and an article's text.
func TestSoftNotFoundIsThePages404(t *testing.T) {
	article := "<title>Page Not Found — How to Fix It</title><main><p>" + strings.Repeat("Check the link, the redirect and the server logs. ", 60) + "</p></main>"
	if _, err := extractHTML(article, nil); err != nil {
		t.Errorf("an article titled as an error page was dropped: %v", err)
	}
	for _, title := range []string{"404 - Page not found | Animal Web", "Page Not Found", "Error 404", "Not Found (404)",
		"Example Site | Page not found", "404", "Error 404 | Example Site"} {
		_, err := extractHTML("<title>"+title+"</title><main><p>Sorry.</p></main>", nil)
		if sig := (SourceSignal{Code: scrapeCode(err)}); !PageGone(sig) {
			t.Errorf("%q: code %q, want a 404", title, sig.Code)
		}
	}
	for _, title := range []string{"404 Media", "Not found in the archive: a history", "HTTP status codes explained",
		"How to Fix Error 404", "Error 404 pages that work | UX Blog", "Error | Example",
		"404 - What the HTTP status code means", "404 | Media Site"} {
		if _, err := extractHTML("<title>"+title+"</title><main><p>Article text.</p></main>", nil); err != nil {
			t.Errorf("%q taken for a not-found page: %v", title, err)
		}
	}
}

func TestHTMLChallengeIsNotSourceEvidence(t *testing.T) {
	_, err := extractHTML(`<title>Just a moment...</title><p>Checking your browser</p>`, nil)
	if err == nil {
		t.Fatal("challenge treated as evidence")
	}
	// Its own code, so the site is taken for one that refuses readers and
	// the model is asked for pages elsewhere.
	if code := scrapeCode(err); code != "challenge" || !Refused(SourceSignal{Code: code}) {
		t.Errorf("code = %q, want a refusal", code)
	}
	for _, code := range []string{"404", "scrape_failed", "empty", "blocked"} {
		if Refused(SourceSignal{Code: code}) {
			t.Errorf("%s taken for a site that refuses readers", code)
		}
	}
}

func TestDirectRedirectCannotReadPrivateService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/private", http.StatusFound)
	}))
	defer server.Close()
	c := NewDirectClient(time.Second)
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	if _, err := c.ScrapeURL(context.Background(), "http://public.example/redirect"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("private redirect accepted: %v", err)
	}
	if _, err := dialPublicPage(context.Background(), "tcp", "localhost:80"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("private DNS resolution accepted: %v", err)
	}
}

// DRS-396: adjacent metadata/disclosure elements (<time><span>, <span><details><summary>)
// must not glue together without whitespace in converted Markdown, while inline
// formatting inside words (<b>foo</b>bar, Brand<sup>®</sup>) stays intact.
func TestHTMLExtractionPreservesSpaceBetweenMetadataElements(t *testing.T) {
	raw := `<html><head><title>Release Notes</title></head><body><main>` +
		`<div><time>March 20, 2024</time><span>16 minute read</span></div>` +
		`<div><span>Added in: v17.5.0, v16.15.0</span><details><summary>History</summary><p>v21.0.0 stable.</p></details></div>` +
		`<p>Inline <b>foo</b>bar and Acme<sup>®</sup> stay joined.</p>` +
		`</main></body></html>`
	p, err := extractHTML(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Content, "202416") {
		t.Errorf("<time> and <span> glued together: %q", p.Content)
	}
	if strings.Contains(p.Content, "v16.15.0History") {
		t.Errorf("<span> and <details><summary> glued together: %q", p.Content)
	}
	for _, want := range []string{"March 20, 2024", "16 minute read", "v16.15.0", "History", "**foo**bar", "Acme®"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in %q", want, p.Content)
		}
	}
}

func TestExtractedCorrectionSurvivesQueryExcerpt(t *testing.T) {
	body := `<title>SQLite WAL</title><main>` + strings.Repeat(`<p>Unrelated introductory material about databases and applications.</p>`, 100) + `<p><s>For transactions in excess of a gigabyte, WAL mode may fail with an I/O or disk-full error.</s> Beginning with version 3.11.0, WAL mode works as efficiently with large transactions as does rollback mode.</p></main>`
	p, err := extractHTML(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	excerpt := ExcerptFor(p.Content, []string{"WAL transactions gigabyte fail"}, nil, 600)
	if !strings.Contains(excerpt, "Superseded text") || !strings.Contains(excerpt, "Beginning with version 3.11.0") {
		t.Fatalf("warning lost correction: %s", excerpt)
	}
}

// The built-in reader wrote a table's cells with no header row or separator,
// so the excerpts, which score a Markdown table by its header and answering
// rows, never saw a table on a page it read. It now writes Markdown: tables,
// nested lists and code as the page has them, and a link as its words alone.
func TestHTMLExtractionWritesMarkdown(t *testing.T) {
	p, err := extractHTML(`<title>Guide</title><main><p>See <a href="https://x.example/a">the guide</a> for C++ <img src="a.png" alt="chart"></p>`+
		`<ul><li>one<ul><li>nested</li></ul></li></ul><pre><code>go build ./...
  indented</code></pre>`+
		`<table><thead><tr><th>Region</th><th>Share</th></tr></thead><tbody><tr><td>Europe</td><td>25%</td></tr></tbody></table></main>`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"See the guide for C++", "- one\n", "  - nested", "```\ngo build ./...\n  indented\n```", "| Region | Share |\n|---|---|\n| Europe | 25% |"} {
		if !strings.Contains(p.Content, want) {
			t.Errorf("missing %q in:\n%s", want, p.Content)
		}
	}
	for _, bad := range []string{"x.example", "a.png", `C\+\+`} {
		if strings.Contains(p.Content, bad) {
			t.Errorf("kept %q in:\n%s", bad, p.Content)
		}
	}
}

// revisitServer serves docs.example, which redirects within its domain
// and off it, and counts the requests that reach any other host.
func revisitServer(t *testing.T) (*DirectClient, *int) {
	t.Helper()
	offScope := new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Host == "docs.example" && r.URL.Path == "/moved":
			http.Redirect(w, r, "http://www.docs.example/new", http.StatusFound)
		case r.Host == "docs.example" && r.URL.Path == "/away":
			http.Redirect(w, r, "http://elsewhere.example/page", http.StatusFound)
		case r.Host == "www.docs.example":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>New home</title><main><p>Glaciers move by internal deformation and basal sliding.</p></main>`)
		default:
			*offScope++
		}
	}))
	t.Cleanup(server.Close)
	direct := NewDirectClient(time.Second)
	direct.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	return direct, offScope
}

// A revisit held to a domain list read a page on the list that redirected
// off it, and its text was cited as the listed page's. The direct reader
// now refuses the hop before requesting it; one within the list is
// followed, and the finding names where the text came from.
func TestRevisitHoldsRedirectsToTheDomainList(t *testing.T) {
	direct, offScope := revisitServer(t)
	s := &SearchTools{Scraper: &revisitScraper{}, Direct: direct, Domains: []string{"docs.example"}}
	f, sig := s.Revisit(context.Background(), "http://docs.example/moved")
	if f == nil || sig.Status != "ok" || f.URL != "http://www.docs.example/new" || f.Engine != EngineRevisit || !strings.Contains(f.Content, "basal sliding") {
		t.Fatalf("same-scope redirect: finding %+v, signal %+v", f, sig)
	}
	for _, u := range []string{"http://docs.example/away", "http://elsewhere.example/page"} {
		if f, sig := s.Revisit(context.Background(), u); f != nil || sig.Code != CodeOffScope || *offScope != 0 {
			t.Errorf("%s: finding %+v, signal %+v, %d requests off the list", u, f, sig, *offScope)
		}
	}
	if _, sig := s.Revisit(context.Background(), "http://127.0.0.1/x"); sig.Code != CodeTargetRejected {
		t.Errorf("a private target: %+v", sig)
	}
}

// A hosted reader may answer from its cache and follows redirects out of
// sight, so a revisit never goes through it: the reader asked for the
// page as it is now, and where it is.
func TestRevisitReader(t *testing.T) {
	direct, _ := revisitServer(t)
	hosted := &revisitScraper{}
	s := &SearchTools{Scraper: hosted, Direct: direct}
	f, sig := s.Revisit(context.Background(), "http://docs.example/moved")
	if f == nil || sig.Status != "ok" || f.URL != "http://www.docs.example/new" || hosted.n != 0 {
		t.Errorf("finding %+v, signal %+v, hosted reads %d", f, sig, hosted.n)
	}
}

// A read the run's stop cut short is the stop's, not the page's: a resume
// reads it again.
func TestARevisitStoppedMidReadIsCancelled(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	direct := NewDirectClient(5 * time.Second)
	direct.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if f, sig := (&SearchTools{Direct: direct}).Revisit(ctx, "http://slow.example/p"); f != nil || sig.Code != CodeCancelled {
		t.Errorf("finding %+v, signal %+v, want it cancelled", f, sig)
	}
}

// revisitScraper is a hosted reader that counts its reads.
type revisitScraper struct{ n int }

func (c *revisitScraper) Name() string { return "hosted" }

func (c *revisitScraper) ScrapeURL(_ context.Context, url string) (*ScrapedContent, error) {
	c.n++
	return &ScrapedContent{URL: url, Content: "live text"}, nil
}

// A page with a title and no text, an app's shell a browser fills in, was
// read as its title alone.
func TestATitleAloneIsNoPage(t *testing.T) {
	if _, err := extractHTML(`<title>Dashboard</title><body><div id="app"></div><script>boot()</script></body>`, nil); !errors.Is(err, errEmptyScrape) {
		t.Errorf("an empty shell read: %v", err)
	}
	// A not-found page with nothing on it is still the page's 404.
	if _, err := extractHTML(`<title>Page Not Found</title><body></body>`, nil); !PageGone(SourceSignal{Code: scrapeCode(err)}) {
		t.Errorf("an empty not-found page: %v, want a 404", err)
	}
}

// directGolden is the page the built-in reader's output is pinned on: a
// title, navigation and a footer to prune, a table and a list to convert,
// and a code block.
const directGolden = `<!doctype html><html><head><title>Glacier flow | Ice Notes</title></head><body>
<nav><a href="/">Home</a> <a href="/about">About</a></nav>
<main><h1>How glaciers flow</h1>
<p>Glaciers move by <strong>internal deformation</strong> and <em>basal sliding</em>, faster where the bed is wet.</p>
<table><tr><th>Glacier</th><th>Speed (m/day)</th></tr><tr><td>Fast outlet</td><td>40</td></tr><tr><td>Valley</td><td>0.5</td></tr></table>
<ul><li>Deformation: ice creeps under its own weight.</li><li>Sliding: meltwater lubricates the bed.</li></ul>
<pre><code>speed = deformation + sliding</code></pre>
</main><footer>© Ice Notes</footer></body></html>`

// TestDirectReaderOutputIsPinned pins the bytes the built-in reader
// returns, at its version: a revisit compares two of its readings only at
// one version, so output that changes under the same version would report
// a page's text as differing when only the reader did. When this fails
// because the output rules changed on purpose, bump DirectReaderVersion
// and write the new version's goldens (UPDATE_DIRECT_GOLDEN=1); never
// rewrite an existing version's.
func TestDirectReaderOutputIsPinned(t *testing.T) {
	// Past the 40000-byte cap, which falls inside a three-byte 氷: the cut
	// is at the rune before it, not the byte.
	long := "8 bytes " + strings.Repeat("Glaciers flow downhill, é and 氷 included. ", 1300)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plain" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, long)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// From version 3 a page with no text is read from its data
		// (readPageData).
		page := map[string]string{"/next": nextShell, "/linked": linkedShell}[r.URL.Path]
		fmt.Fprint(w, cmp.Or(page, directGolden))
	}))
	defer server.Close()
	c := NewDirectClient(time.Second)
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	dir := filepath.Join("testdata", fmt.Sprintf("direct-%d", DirectReaderVersion))
	pages := map[string]string{"page.md": "http://ice.example/flow", "plain.sha256": "http://ice.example/plain"}
	if DirectReaderVersion >= 3 {
		pages["next.md"], pages["linked.md"] = "http://ice.example/next", "http://ice.example/linked"
	}
	for name, url := range pages {
		p, err := c.ScrapeURL(context.Background(), url)
		if err != nil {
			t.Fatalf("%s: %v", url, err)
		}
		if p.Reader != DirectReader() {
			t.Errorf("%s: reader %q, want %q", url, p.Reader, DirectReader())
		}
		got := p.Content
		if !utf8.ValidString(got) {
			t.Errorf("%s: the cut split a character", url)
		}
		if strings.HasSuffix(name, ".sha256") {
			sum := sha256.Sum256([]byte(p.Content))
			got = fmt.Sprintf("%x %d\n", sum, len(p.Content))
		}
		path := filepath.Join(dir, name)
		if os.Getenv("UPDATE_DIRECT_GOLDEN") == "1" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v: the reader is at version %d with no goldens for it", err, DirectReaderVersion)
		}
		if got != string(want) {
			t.Errorf("%s: the built-in reader's output changed at version %d; bump DirectReaderVersion if that is meant:\n%s", name, DirectReaderVersion, got)
		}
	}
}

// readerScraper is a scraper whose pages name their reader, or fail.
type readerScraper struct{ fail bool }

func (readerScraper) Name() string { return "hosted" }

func (r readerScraper) ScrapeURL(_ context.Context, url string) (*ScrapedContent, error) {
	if r.fail {
		return nil, errEmptyScrape
	}
	return &ScrapedContent{URL: url, Content: "page", Reader: ReaderFirecrawl}, nil
}

// A finding names what produced its text: the scraper that read it, the
// engine whose search sent the body, and nothing for a snippet kept when
// the page could not be read.
func TestAFindingNamesItsReader(t *testing.T) {
	ctx := context.Background()
	s := &SearchTools{Scraper: readerScraper{}}
	if f, _ := s.fetch(ctx, SearchResult{URL: "https://a.example/", Engine: EngineSearXNG}); f.Reader != ReaderFirecrawl {
		t.Errorf("scraped: reader %q", f.Reader)
	}
	if f, _ := s.fetch(ctx, SearchResult{URL: "https://a.example/", Engine: EngineExa, Body: "body"}); f.Reader != ReaderExaSearch {
		t.Errorf("engine body: reader %q", f.Reader)
	}
	s.Scraper = readerScraper{fail: true}
	if f, sig := s.fetch(ctx, SearchResult{URL: "https://a.example/", Engine: EngineSearXNG, Content: "snippet"}); f.Reader != "" || sig.Status != "degraded" {
		t.Errorf("snippet: reader %q, status %q", f.Reader, sig.Status)
	}
}

// fallbackRecordingScraper records whether freshScrape was requested and
// returns a configured ScrapedContent or error.
type fallbackRecordingScraper struct {
	calls int
	fresh []bool
	resp  *ScrapedContent
	err   error
}

func (f *fallbackRecordingScraper) Name() string { return "fallback" }

func (f *fallbackRecordingScraper) ScrapeURL(ctx context.Context, url string) (*ScrapedContent, error) {
	f.calls++
	f.fresh = append(f.fresh, freshScrape(ctx))
	if f.err != nil {
		return nil, f.err
	}
	if f.resp != nil {
		cp := *f.resp
		if cp.URL == "" {
			cp.URL = url
		}
		return &cp, nil
	}
	return &ScrapedContent{URL: url, Content: "rendered page", Reader: ReaderFirecrawl}, nil
}

// directRevisitTestClient returns a DirectClient routed to srv while keeping
// NewDirectClient's redirect scope and private-target checks intact.
func directRevisitTestClient(srv *httptest.Server) *DirectClient {
	c := NewDirectClient(time.Second)
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	c.hosts = &hostGate{} // a 429 in one test is not to hold up another
	return c
}

// When directReader fails with an empty JS shell, bot challenge, unsupported
// content type, or site refusal (401/403/429/451), Revisit falls back to a
// configured external scraper with freshScrape enabled.
func TestRevisitFallsBackToConfiguredScraper(t *testing.T) {
	cases := map[string]func(http.ResponseWriter){
		"empty_js_shell": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>App</title><body><div id="root"></div><script>boot()</script></body>`)
		},
		"challenge": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Just a moment...</title><body>Checking your browser</body>`)
		},
		"unsupported_type": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/vnd.ms-excel")
			fmt.Fprint(w, `binary`)
		},
		"401": func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) },
		"403": func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"429": func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		"451": func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnavailableForLegalReasons) },
	}
	for name, handle := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { handle(w) }))
			defer srv.Close()
			fb := &fallbackRecordingScraper{resp: &ScrapedContent{
				Title:    "Rendered",
				Content:  "Rendered JS content.",
				FinalURL: "http://docs.example/rendered",
				Reader:   ReaderFirecrawl,
			}}
			st := &SearchTools{Direct: directRevisitTestClient(srv), Scraper: fb}
			f, sig := st.Revisit(context.Background(), "http://docs.example/app")
			if f == nil || sig.Status != "ok" || f.Reader != ReaderFirecrawl || f.URL != "http://docs.example/rendered" || f.Content != "Rendered JS content." {
				t.Fatalf("finding=%+v signal=%+v", f, sig)
			}
			if fb.calls != 1 || !fb.fresh[0] {
				t.Errorf("fallback calls=%d fresh=%v, want 1 fresh call", fb.calls, fb.fresh)
			}
		})
	}
}

// Revisit never falls back when Scraper is DirectClient or nil (even when
// Engine is Exa/Tavily).
func TestRevisitSkipsFallbackWhenNoExternalScraper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	// Scraper is DirectClient: no redundant second direct read.
	var secondHits int
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits++
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv2.Close()
	stDirect := &SearchTools{Direct: directRevisitTestClient(srv), Scraper: directRevisitTestClient(srv2)}
	if f, sig := stDirect.Revisit(context.Background(), "http://docs.example/blocked"); f != nil || sig.Code != "403" {
		t.Errorf("direct scraper: finding=%+v signal=%+v", f, sig)
	}
	if secondHits != 0 {
		t.Errorf("DirectClient Scraper was called %d times on fallback, want 0", secondHits)
	}

	// Scraper is nil with Exa Engine: never spends Exa /contents credits implicitly.
	exaSrv, bodies, _ := newHostedServer(t, http.StatusOK, map[string]string{"/contents": `{"results":[{"url":"http://docs.example/blocked","text":"ok"}]}`})
	stNil := &SearchTools{Direct: directRevisitTestClient(srv), Engine: NewExaClient(exaSrv.URL, "k", 0)}
	if f, sig := stNil.Revisit(context.Background(), "http://docs.example/blocked"); f != nil || sig.Code != "403" {
		t.Errorf("nil scraper: finding=%+v signal=%+v", f, sig)
	}
	if len(*bodies) != 0 {
		t.Errorf("Exa Engine was called %d times with Scraper=nil, want 0", len(*bodies))
	}
}

// Missing pages (404/410, soft 404), server errors (5xx), off-scope redirects,
// private redirects, and cancelled contexts never fall back to the scraper.
func TestRevisitDoesNotFallBackOnNonEligibleFailures(t *testing.T) {
	cases := []struct {
		name     string
		domains  []string
		wantCode string
		handle   func(http.ResponseWriter, *http.Request)
	}{
		{"404", nil, "404", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }},
		{"410", nil, "410", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) }},
		{"soft_404", nil, "404", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Page Not Found</title><body><p>Nothing here.</p></body>`)
		}},
		{"500", nil, "500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }},
		{"off_scope", []string{"docs.example"}, CodeOffScope, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://other.example/p", http.StatusFound)
		}},
		{"private_redirect", nil, CodeTargetRejected, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1/admin", http.StatusFound)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(tc.handle))
			defer srv.Close()
			fb := &fallbackRecordingScraper{}
			st := &SearchTools{Direct: directRevisitTestClient(srv), Scraper: fb, Domains: tc.domains}
			if f, sig := st.Revisit(context.Background(), "http://docs.example/p"); f != nil || sig.Code != tc.wantCode {
				t.Errorf("finding=%+v signal=%+v, want code %q", f, sig, tc.wantCode)
			}
			if fb.calls != 0 {
				t.Errorf("fallback called %d times, want 0", fb.calls)
			}
		})
	}
}

// Fallback scrapers have their reported FinalURL validated against target
// safety rules and --domains, rejecting off-scope or private destinations.
func TestRevisitFallbackChecksFinalURLAndDomains(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	cases := []struct {
		name     string
		finalURL string
		wantOK   bool
		wantCode string
		wantURL  string
	}{
		{"in_scope_redirect", "https://sub.docs.example/new", true, "", "https://sub.docs.example/new"},
		{"empty_final_url", "", true, "", "http://docs.example/p"},
		{"off_scope_redirect", "https://other.example/elsewhere", false, CodeOffScope, ""},
		{"private_final_url", "http://127.0.0.1/admin", false, CodeTargetRejected, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := &fallbackRecordingScraper{resp: &ScrapedContent{
				Content:  "fallback text",
				FinalURL: tc.finalURL,
				Reader:   ReaderFirecrawl,
			}}
			st := &SearchTools{Direct: directRevisitTestClient(srv), Scraper: fb, Domains: []string{"docs.example"}}
			f, sig := st.Revisit(context.Background(), "http://docs.example/p")
			if tc.wantOK {
				if f == nil || sig.Status != "ok" || f.URL != tc.wantURL {
					t.Fatalf("finding=%+v signal=%+v, want ok url %q", f, sig, tc.wantURL)
				}
				return
			}
			if f != nil || sig.Code != tc.wantCode {
				t.Fatalf("finding=%+v signal=%+v, want dropped code %q", f, sig, tc.wantCode)
			}
		})
	}
}

// Firecrawl, Exa, and Tavily fallback revisits send fresh/uncached options,
// populate FinalURL from response metadata, and enforce --domains on FinalURL.
func TestRevisitFallbackFreshOptionsFirecrawl(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer blocked.Close()

	fcSrv, bodies, _ := newHostedServer(t, http.StatusOK, map[string]string{
		"/v2/scrape": `{"success":true,"data":{"markdown":"Fresh Firecrawl text","metadata":{"title":"Doc","url":"https://www.docs.example/new","sourceURL":"http://docs.example/old","statusCode":200}}}`,
	})
	fc := NewFirecrawlClient(fcSrv.URL, time.Second)
	// Normal scrape omits cache-bypass flags.
	if p, err := fc.ScrapeURL(context.Background(), "http://docs.example/old"); err != nil || p.FinalURL != "https://www.docs.example/new" {
		t.Fatalf("normal scrape: %+v, %v", p, err)
	}
	if _, hasMaxAge := (*bodies)[0]["maxAge"]; hasMaxAge {
		t.Errorf("normal Firecrawl scrape sent maxAge: %v", (*bodies)[0])
	}

	// Revisit fallback sends maxAge: 0 and storeInCache: false.
	st := &SearchTools{Direct: directRevisitTestClient(blocked), Scraper: fc, Domains: []string{"docs.example"}}
	f, sig := st.Revisit(context.Background(), "http://docs.example/old")
	if f == nil || sig.Status != "ok" || f.Reader != ReaderFirecrawl || f.URL != "https://www.docs.example/new" {
		t.Fatalf("firecrawl revisit: finding=%+v signal=%+v", f, sig)
	}
	req := (*bodies)[1]
	if req["maxAge"] != float64(0) || req["storeInCache"] != false {
		t.Errorf("firecrawl revisit payload = %v, want maxAge=0 storeInCache=false", req)
	}

	// sourceURL fallback when metadata.url is absent, and off-scope rejection.
	fcOff, _, _ := newHostedServer(t, http.StatusOK, map[string]string{
		"/v2/scrape": `{"success":true,"data":{"markdown":"Off-scope","metadata":{"sourceURL":"https://other.example/away","statusCode":200}}}`,
	})
	st.Scraper = NewFirecrawlClient(fcOff.URL, time.Second)
	if f, sig := st.Revisit(context.Background(), "http://docs.example/old"); f != nil || sig.Code != CodeOffScope {
		t.Errorf("firecrawl off-scope sourceURL: finding=%+v signal=%+v", f, sig)
	}
}

func TestRevisitFallbackFreshOptionsExa(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer blocked.Close()

	// Exa: normal scrape uses livecrawl=fallback; revisit sends maxAgeHours=0 without livecrawl.
	exaSrv, exaBodies, _ := newHostedServer(t, http.StatusOK, map[string]string{
		"/contents": `{"results":[{"url":"https://www.docs.example/exa-final","title":"Exa Doc","text":"Fresh Exa text"}],"statuses":[{"status":"success"}]}`,
	})
	exa := NewExaClient(exaSrv.URL, "k", time.Second)
	if p, err := exa.ScrapeURL(context.Background(), "http://docs.example/old"); err != nil || p.FinalURL != "https://www.docs.example/exa-final" {
		t.Fatalf("normal exa scrape: %+v, %v", p, err)
	}
	if (*exaBodies)[0]["livecrawl"] != "fallback" {
		t.Errorf("normal exa payload = %v, want livecrawl=fallback", (*exaBodies)[0])
	}
	stExa := &SearchTools{Direct: directRevisitTestClient(blocked), Scraper: exa, Domains: []string{"docs.example"}}
	f, sig := stExa.Revisit(context.Background(), "http://docs.example/old")
	if f == nil || sig.Status != "ok" || f.Reader != ReaderExaContents || f.URL != "https://www.docs.example/exa-final" {
		t.Fatalf("exa revisit: finding=%+v signal=%+v", f, sig)
	}
	if (*exaBodies)[1]["maxAgeHours"] != float64(0) {
		t.Errorf("exa revisit payload = %v, want maxAgeHours=0", (*exaBodies)[1])
	}
	if _, hasLivecrawl := (*exaBodies)[1]["livecrawl"]; hasLivecrawl {
		t.Errorf("exa revisit sent deprecated livecrawl alongside maxAgeHours: %v", (*exaBodies)[1])
	}
}

func TestRevisitFallbackFreshOptionsTavily(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer blocked.Close()

	// Tavily: populates FinalURL and rejects off-scope FinalURL under --domains.
	tavSrv, _, _ := newHostedServer(t, http.StatusOK, map[string]string{
		"/extract": `{"results":[{"url":"https://other.example/redirected","raw_content":"Tavily text"}]}`,
	})
	stTav := &SearchTools{Direct: directRevisitTestClient(blocked), Scraper: NewTavilyClient(tavSrv.URL, "k", time.Second), Domains: []string{"docs.example"}}
	if f, sig := stTav.Revisit(context.Background(), "http://docs.example/old"); f != nil || sig.Code != CodeOffScope {
		t.Errorf("tavily off-scope FinalURL: finding=%+v signal=%+v", f, sig)
	}
	tavOK, _, _ := newHostedServer(t, http.StatusOK, map[string]string{
		"/extract": `{"results":[{"url":"https://www.docs.example/tav-final","raw_content":"Tavily live text"}]}`,
	})
	stTav.Scraper = NewTavilyClient(tavOK.URL, "k", time.Second)
	if f, sig := stTav.Revisit(context.Background(), "http://docs.example/old"); f == nil || sig.Status != "ok" || f.Reader != ReaderTavilyExtract || f.URL != "https://www.docs.example/tav-final" {
		t.Errorf("tavily revisit: finding=%+v signal=%+v", f, sig)
	}
}

func TestRevisitFallbackFailureReporting(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer blocked.Close()

	// Fallback returns a service error -> reported as scraper_500.
	fbErr := &fallbackRecordingScraper{err: fmt.Errorf("scrape failed: %w", &httpError{Code: http.StatusInternalServerError, Service: true})}
	st := &SearchTools{Direct: directRevisitTestClient(blocked), Scraper: fbErr}
	if f, sig := st.Revisit(context.Background(), "http://docs.example/app"); f != nil || sig.Code != "scraper_500" {
		t.Errorf("service error: finding=%+v signal=%+v", f, sig)
	}

	// Fallback returns whitespace-only content -> reported as empty.
	st.Scraper = &fallbackRecordingScraper{resp: &ScrapedContent{Content: "   \n  ", Reader: ReaderFirecrawl}}
	if f, sig := st.Revisit(context.Background(), "http://docs.example/app"); f != nil || sig.Code != "empty" {
		t.Errorf("empty fallback: finding=%+v signal=%+v", f, sig)
	}
}
