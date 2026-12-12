package tools

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// lit was looked up by the process's PATH at each PDF, so an edit to the
// .env that serve followed took the reader from a run going on.
func TestLiteParseKeepsTheEnvironmentOfItsRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake lit is a shell script")
	}
	readers := map[string]string{}
	for _, name := range []string{"old", "new"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "lit"), []byte("#!/bin/sh\necho "+name+" $LIT_MARK_FOR_TEST\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		readers[name] = dir
	}
	run := func(name string) *LiteParse {
		return NewLiteParse(Options{LiteParsePath: "lit", LiteParseTimeout: 10 * time.Second,
			Env: NewEnv([]string{"PATH=" + readers[name], "LIT_MARK_FOR_TEST=env-" + name})})
	}
	reads := func(p *LiteParse, want string) {
		t.Helper()
		got, err := p.Parse(context.Background(), []byte("%PDF-"))
		if err != nil || strings.TrimSpace(got) != want {
			t.Errorf("read = %q, %v, want %q", got, err, want)
		}
	}
	first := run("old")
	reads(first, "old env-old")
	t.Setenv("PATH", readers["new"])
	reads(first, "old env-old")
	reads(run("new"), "new env-new")
}

func TestLookPathInSkipsRelativeEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the program is a shell script")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("tool", []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := LookPathIn("tool", []string{"PATH=.:"}); err == nil {
		t.Errorf("found %s by a relative PATH entry", got)
	}
	if got, err := LookPathIn("tool", []string{"PATH=" + dir}); err != nil || got != filepath.Join(dir, "tool") {
		t.Errorf("LookPathIn = %q, %v", got, err)
	}
}

// httpClientOf is the HTTP client a search engine or scraper calls with.
func httpClientOf(t *testing.T, v any, err error) *http.Client {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	switch c := v.(type) {
	case *SearXNGClient:
		return c.HTTPClient
	case *ExaClient:
		return c.HTTPClient
	case *TavilyClient:
		return c.HTTPClient
	case *BraveClient:
		return c.HTTPClient
	case *FirecrawlClient:
		return c.HTTPClient
	}
	t.Fatalf("no HTTP client known for %T", v)
	return nil
}

// proxyOf is the proxy c reaches u through, "" for none.
func proxyOf(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Transport.(*http.Transport).Proxy(req)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		return ""
	}
	return p.String()
}

// Go reads the proxy variables once per process, so a proxy changed in the
// .env that serve follows never reached search.
func TestSearchGoesThroughItsEnvironmentsProxy(t *testing.T) {
	for _, proxy := range []string{"http://one.invalid:1", "http://two.invalid:2"} {
		o := Options{SearXNGURL: "https://search.invalid", ExaAPIKey: "k", TavilyAPIKey: "k", BraveAPIKey: "k",
			FirecrawlURL: "https://crawl.invalid", Env: NewEnv([]string{"https_proxy=" + proxy, "NO_PROXY=skip.invalid"})}
		clients := map[string]*http.Client{}
		for _, o.Engine = range []string{EngineSearXNG, EngineExa, EngineTavily, EngineBrave} {
			s, err := NewEngine(o, time.Second)
			clients[o.Engine] = httpClientOf(t, s, err)
		}
		for _, o.Scraper = range []string{ScraperFirecrawl, EngineExa, EngineTavily} {
			s, err := NewScraper(o, time.Second)
			clients["scraper "+o.Scraper] = httpClientOf(t, s, err)
		}
		for name, c := range clients {
			if got := proxyOf(t, c, "https://host.invalid"); got != proxy {
				t.Errorf("%s goes through %q, want %q", name, got, proxy)
			}
			if got := proxyOf(t, c, "https://skip.invalid"); got != "" {
				t.Errorf("%s: NO_PROXY's host goes through %q", name, got)
			}
		}
	}
}
