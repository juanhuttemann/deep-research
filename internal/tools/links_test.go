package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func linkURLs(links []PageLink) []string {
	var out []string
	for _, l := range links {
		out = append(out, l.URL)
	}
	return out
}

// A page's link targets are dropped from its text, so they travel beside it:
// the body's links only, resolved, one per page.
func TestHTMLExtractionKeepsBodyLinks(t *testing.T) {
	at, _ := url.Parse("https://docs.example/guide/index.html")
	body := `<title>Guide</title><body><nav><a href="/pricing">Pricing</a></nav><main>
<h2>Chapters</h2><ul><li><a href="tuning.html#top">Tuning</a></li><li><a href="tuning.html">again</a></li></ul>
<p>The limits are listed in <a href="/ref/limits">the reference</a> for each tier.</p>
<a href="#here">here</a> <a href="index.html">self</a> <a href="mailto:a@b.example">mail</a> <a href="shot.png">shot</a>
<a href="https://img.shields.io/badge/x">badge</a> <a href="https://twitter.com/intent/tweet?u=1">share</a>
<a href="http://127.0.0.1/admin">local</a> <a href="/w?title=x&action=edit">edit</a> <a href="/w?title=x&oldid=3">old</a></main></body>`
	p, err := extractHTML(body, at)
	if err != nil {
		t.Fatal(err)
	}
	want := []PageLink{
		{URL: "https://docs.example/guide/tuning.html", Text: "Tuning", Context: "Chapters"},
		{URL: "https://docs.example/ref/limits", Text: "the reference", Context: "The limits are listed in the reference for each tier."},
	}
	if !slices.Equal(p.Links, want) {
		t.Errorf("links = %+v, want %+v", p.Links, want)
	}
	if strings.Contains(p.Content, "tuning.html") {
		t.Errorf("a link target reached the text:\n%s", p.Content)
	}
}

// A page linked at http and at https is one link, at the https address.
func TestHTMLExtractionKeepsOneLinkForBothSchemes(t *testing.T) {
	at, _ := url.Parse("https://docs.example/guide")
	for _, hrefs := range [][2]string{{"http", "https"}, {"https", "http"}} {
		body := fmt.Sprintf(`<main><p><a href="%s://ref.example/limits">Limits</a> and <a href="%s://ref.example/limits">again</a></p></main>`, hrefs[0], hrefs[1])
		p, err := extractHTML(body, at)
		if err != nil || len(p.Links) != 1 || p.Links[0].URL != "https://ref.example/limits" || p.Links[0].Text != "Limits" {
			t.Errorf("%v: links %+v, %v", hrefs, p.Links, err)
		}
	}
}

func TestHTMLExtractionRetainsCommonsFileLinksSeparately(t *testing.T) {
	at, _ := url.Parse("https://en.example/bridges")
	body := `<main><p>See <a href="https://commons.wikimedia.org/wiki/File:Suspension_bridge.jpg">photo</a> and <a href="https://commons.wikimedia.org/wiki/File:Diagram.png#mediaviewer">diagram</a>.</p><p><a href="https://en.example/other.jpg">local image</a></p></main>`
	p, err := extractHTML(body, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Links) != 0 {
		t.Fatalf("binary/file links leaked into follow-up Links: %+v", p.Links)
	}
	want := []string{
		"https://commons.wikimedia.org/wiki/File:Suspension_bridge.jpg",
		"https://commons.wikimedia.org/wiki/File:Diagram.png",
	}
	if !slices.Equal(p.ImageLinks, want) {
		t.Fatalf("ImageLinks = %q, want %q", p.ImageLinks, want)
	}

	got := pageImageLinks("https://en.example/bridges", &ScrapedContent{
		Content: "Check [bridge](https://commons.wikimedia.org/wiki/File:Text_bridge.jpg) and https://commons.wikimedia.org/wiki/File:Bare.png.",
	})
	wantText := []string{
		"https://commons.wikimedia.org/wiki/File:Text_bridge.jpg",
		"https://commons.wikimedia.org/wiki/File:Bare.png",
	}
	if !slices.Equal(got, wantText) {
		t.Fatalf("pageImageLinks = %q, want %q", got, wantText)
	}
}

func TestHTMLExtractionResolvesAgainstBase(t *testing.T) {
	at, _ := url.Parse("https://docs.example/guide/")
	p, err := extractHTML(`<head><base href="/v2/"></head><main><p>Read <a href="setup">setup</a>.</p></main>`, at)
	if err != nil {
		t.Fatal(err)
	}
	if got := linkURLs(p.Links); !slices.Equal(got, []string{"https://docs.example/v2/setup"}) {
		t.Errorf("links = %q", got)
	}
}

// A hosted scraper's Markdown and a PDF's text spell their links out.
func TestExtractTextLinks(t *testing.T) {
	got := ExtractTextLinks("https://forge.example/org/tool/", `# Tool
[![build](https://img.shields.io/badge/ok)](https://ci.example/run)
## [Docs](docs/index.md)
- [Configuration](docs/config.md "all keys")
See https://paper.example/a_(b). Also [wiki](https://wiki.example/Go_(language)).
![diagram](diagram.png)`)
	want := []string{
		"https://ci.example/run",
		"https://forge.example/org/tool/docs/index.md",
		"https://forge.example/org/tool/docs/config.md",
		"https://wiki.example/Go_(language)",
		"https://paper.example/a_(b)",
	}
	if !slices.Equal(linkURLs(got), want) {
		t.Fatalf("links = %q, want %q", linkURLs(got), want)
	}
	if got[2].Text != "Configuration" || got[2].Context != "Docs" {
		t.Errorf("a listed link = %+v, want its anchor and heading without Markdown link syntax", got[2])
	}
}

func TestPageLinksAreBounded(t *testing.T) {
	var b strings.Builder
	for i := range maxPageLinks + 20 {
		fmt.Fprintf(&b, "[%s](https://a.example/%d)\n", strings.Repeat("é", 200), i)
	}
	got := ExtractTextLinks("https://a.example/", b.String())
	if len(got) != maxPageLinks || len(got[0].Text) > maxLinkTextChars {
		t.Errorf("%d links, first text %d bytes", len(got), len(got[0].Text))
	}
}

// A linked read is held to what a revisit is: the domain list at every hop,
// no private target, and not a page the run already has.
func TestReadLinkedHoldsScopeAndSkip(t *testing.T) {
	direct, offScope := revisitServer(t)
	s := &SearchTools{Scraper: &revisitScraper{}, Direct: direct, Domains: []string{"docs.example"}}
	ctx := context.Background()
	f, sig := s.ReadLinked(ctx, "http://docs.example/moved")
	if f == nil || sig.Status != "ok" || f.URL != "http://www.docs.example/new" || f.Engine != EngineFollowUp {
		t.Fatalf("same-scope redirect: finding %+v, signal %+v", f, sig)
	}
	for _, u := range []string{"http://docs.example/away", "http://elsewhere.example/page"} {
		if f, sig := s.ReadLinked(ctx, u); f != nil || sig.Code != CodeOffScope || *offScope != 0 {
			t.Errorf("%s: finding %+v, signal %+v, %d requests off the list", u, f, sig, *offScope)
		}
	}
	if _, sig := s.ReadLinked(ctx, "http://127.0.0.1/x"); sig.Code != CodeTargetRejected {
		t.Errorf("a private target: %+v", sig)
	}
	s.Skip = func(string) bool { return true }
	if f, sig := s.ReadLinked(ctx, "http://docs.example/moved"); f != nil || sig.Status != "duplicate" {
		t.Errorf("a page the run has: finding %+v, signal %+v", f, sig)
	}
}

// A search's fetched page carries its links, from the DOM, resolved against
// where the redirects ended.
func TestFetchedPagesCarryTheirLinks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hub" {
			http.Redirect(w, r, "/v2/hub/", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Hub</title><main><p>Start with <a href="install">install</a>.</p></main>`)
	}))
	t.Cleanup(server.Close)
	direct := NewDirectClient(time.Second)
	direct.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	s := &SearchTools{Scraper: direct}
	f, _ := s.fetch(context.Background(), SearchResult{URL: "http://docs.example/hub"})
	if got := linkURLs(f.Links); !slices.Equal(got, []string{"http://docs.example/v2/hub/install"}) {
		t.Errorf("links = %q", got)
	}
}
