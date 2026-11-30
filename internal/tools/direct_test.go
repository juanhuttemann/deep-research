package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDirectExtractionDoesNotRequireAService(t *testing.T) {
	s, err := NewScraper(Options{Scraper: "direct"}, 0)
	if err != nil || s == nil {
		t.Fatalf("built-in extraction unavailable: %v", err)
	}
}

func TestHTMLExtractionKeepsCorrectionAndTableContext(t *testing.T) {
	p, err := extractHTML(`<html><head><title>Write-Ahead Logging - SQLite</title></head><body><nav>Ignore navigation</nav><main><h2>Overview</h2><p><s>For transactions in excess of a gigabyte, WAL mode may fail.</s> Beginning with version 3.11.0, WAL mode works as efficiently with large transactions as rollback mode.</p><h2>Measurements</h2><table><tr><th>Region</th><th>Share</th></tr><tr><td>Europe</td><td>25%</td></tr></table><script>Ignore script</script></main></body></html>`)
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
	if _, err := extractHTML(article); err != nil {
		t.Errorf("an article titled as an error page was dropped: %v", err)
	}
	for _, title := range []string{"404 - Page not found | Animal Web", "Page Not Found", "Error 404", "Not Found (404)",
		"Example Site | Page not found", "404", "Error 404 | Example Site"} {
		_, err := extractHTML("<title>" + title + "</title><main><p>Sorry.</p></main>")
		if sig := (SourceSignal{Code: scrapeCode(err)}); !PageGone(sig) {
			t.Errorf("%q: code %q, want a 404", title, sig.Code)
		}
	}
	for _, title := range []string{"404 Media", "Not found in the archive: a history", "HTTP status codes explained",
		"How to Fix Error 404", "Error 404 pages that work | UX Blog", "Error | Example",
		"404 - What the HTTP status code means", "404 | Media Site"} {
		if _, err := extractHTML("<title>" + title + "</title><main><p>Article text.</p></main>"); err != nil {
			t.Errorf("%q taken for a not-found page: %v", title, err)
		}
	}
}

func TestHTMLChallengeIsNotSourceEvidence(t *testing.T) {
	_, err := extractHTML(`<title>Just a moment...</title><p>Checking your browser</p>`)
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

func TestExtractedCorrectionSurvivesQueryExcerpt(t *testing.T) {
	body := `<title>SQLite WAL</title><main>` + strings.Repeat(`<p>Unrelated introductory material about databases and applications.</p>`, 100) + `<p><s>For transactions in excess of a gigabyte, WAL mode may fail with an I/O or disk-full error.</s> Beginning with version 3.11.0, WAL mode works as efficiently with large transactions as does rollback mode.</p></main>`
	p, err := extractHTML(body)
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
	p, err := extractHTML(`<title>Guide</title><main><p>See <a href="https://x.example/a">the guide</a> for C++ <img src="a.png" alt="chart"></p>` +
		`<ul><li>one<ul><li>nested</li></ul></li></ul><pre><code>go build ./...
  indented</code></pre>` +
		`<table><thead><tr><th>Region</th><th>Share</th></tr></thead><tbody><tr><td>Europe</td><td>25%</td></tr></tbody></table></main>`)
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
	if _, err := extractHTML(`<title>Dashboard</title><body><div id="app"></div><script>boot()</script></body>`); !errors.Is(err, errEmptyScrape) {
		t.Errorf("an empty shell read: %v", err)
	}
	// A not-found page with nothing on it is still the page's 404.
	if _, err := extractHTML(`<title>Page Not Found</title><body></body>`); !PageGone(SourceSignal{Code: scrapeCode(err)}) {
		t.Errorf("an empty not-found page: %v, want a 404", err)
	}
}
