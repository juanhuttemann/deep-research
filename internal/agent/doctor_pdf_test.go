package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// fakeLitVersionEnv makes the test binary print its value and exit, as
// lit --version does, so the PDF check runs a real process.
const fakeLitVersionEnv = "DEEP_RESEARCH_FAKE_LIT_VERSION"

func TestMain(m *testing.M) {
	if mode, ok := os.LookupEnv(fakeDoctorBrowserEnv); ok {
		os.Exit(fakeDoctorBrowser(mode))
	}
	if v, ok := os.LookupEnv(fakeLitVersionEnv); ok {
		fmt.Println(v)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// With liteparse_path set doctor runs lit, and names the scraper that reads
// the other pages.
func TestDiagnosePDFReader(t *testing.T) {
	// No key, a search address nothing listens on and no scraper: the
	// other checks make no request beyond the local port.
	offline := Config{SearXNGURL: "http://127.0.0.1:1", Scraper: "none"}
	if c := checkNamed(t, Diagnose(context.Background(), offline, nil), "pdf"); !c.OK || c.Warn {
		t.Errorf("an unset liteparse_path is no problem: %+v", c)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLitVersionEnv, "2.22.0")
	installed := offline
	installed.LiteParsePath = self
	if c := checkNamed(t, Diagnose(context.Background(), installed, nil), "pdf"); !c.OK || c.Warn || !strings.Contains(c.Detail, "liteparse 2.22.0") {
		t.Errorf("installed lit: %+v", c)
	}
	fc := Config{Scraper: "firecrawl", FirecrawlURL: "http://127.0.0.1:1", LiteParsePath: self}
	if c := checkPDF(context.Background(), fc); !c.OK || c.Warn || c.Fix != "" || c.Detail != "liteparse 2.22.0 reads PDFs; firecrawl reads other pages" {
		t.Errorf("lit beside another scraper: %+v", c)
	}
	// A program that runs and prints no version is not taken for lit.
	t.Setenv(fakeLitVersionEnv, "  ")
	if c := checkNamed(t, Diagnose(context.Background(), installed, nil), "pdf"); c.OK || !strings.Contains(c.Detail, "no version") {
		t.Errorf("silent program: %+v", c)
	}
	missing := offline
	missing.LiteParsePath = "deep-research-no-such-lit"
	if c := checkNamed(t, Diagnose(context.Background(), missing, nil), "pdf"); c.OK || !strings.Contains(c.Fix, "@llamaindex/liteparse") {
		t.Errorf("missing lit: %+v", c)
	}
}

// Doctor printed no pdf line without liteparse_path, so nobody learned that
// PDFs were read, or by what. It names the reader, and an unset LiteParse is
// never a warning or a failure.
func TestDoctorNamesThePDFReader(t *testing.T) {
	for _, c := range []struct {
		name string
		cfg  Config
		want []string
	}{
		{"direct", Config{}, []string{"built-in reader reads text PDFs", "LiteParse (optional)", "#reading-pdfs-with-liteparse"}},
		{"firecrawl", Config{FirecrawlURL: "http://127.0.0.1:1"}, []string{"firecrawl reads PDFs"}},
		{"exa", Config{Scraper: "exa", ExaAPIKey: "k"}, []string{"exa reads PDFs"}},
		{"tavily", Config{Scraper: "tavily", TavilyAPIKey: "k"}, []string{"tavily reads PDFs"}},
		{"none", Config{Scraper: "none", SearXNGURL: "http://127.0.0.1:1"}, []string{"built-in reader", "URLs the model names", "not read, only their search snippets"}},
		{"none, inline text", Config{SearchEngine: "exa", ExaAPIKey: "k"}, []string{"not read, only the text exa returns"}},
		{"none, search off", Config{Scraper: "none", SearchEngine: "off"}, []string{"built-in reader reads text PDFs; for better"}},
	} {
		got := checkPDF(context.Background(), c.cfg)
		if !got.OK || got.Warn || got.Fix != "" {
			t.Errorf("%s: %+v", c.name, got)
		}
		for _, w := range c.want {
			if !strings.Contains(got.Detail, w) {
				t.Errorf("%s: no %q in %q", c.name, w, got.Detail)
			}
		}
	}
}

// A scraper that cannot be set up fails on its own line; the pdf line, once
// left out here, still shows.
func TestDoctorShowsThePDFLineBesideABrokenScraper(t *testing.T) {
	checks := Diagnose(context.Background(), Config{SearXNGURL: "http://127.0.0.1:1", Scraper: "exa"}, nil)
	if got := checkNamed(t, checks, "pdf"); !got.OK || got.Warn || !strings.Contains(got.Detail, "cannot be read until the scraper is fixed") {
		t.Errorf("a scraper with no key: %+v", got)
	}
	if got := checkNamed(t, checks, "scraper"); got.OK || !strings.Contains(got.Detail, "EXA_API_KEY") {
		t.Errorf("the scraper's own failure: %+v", got)
	}
}

func TestDoctorNamesLiteParseWithNoScraper(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeLitVersionEnv, "2.22.0")
	got := checkPDF(context.Background(), Config{Scraper: "none", SearXNGURL: "http://127.0.0.1:1", LiteParsePath: self})
	if !got.OK || got.Warn || !strings.HasPrefix(got.Detail, "liteparse 2.22.0 reads PDFs at URLs the model names; PDFs in search results are not read") {
		t.Errorf("lit with no scraper: %+v", got)
	}
}

// doctor --pdf through a scraper: its name on success, and on failure both
// its reason and LiteParse's, asked first.
func TestCheckPDFThroughAScraper(t *testing.T) {
	status := http.StatusOK
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"Widget output."}}`)
	}))
	defer fc.Close()
	cfg := Config{FirecrawlURL: fc.URL}
	// .invalid never resolves, so LiteParse's direct download fails here.
	const u = "http://docs.invalid/widget.pdf"
	c, text := CheckPDF(context.Background(), cfg, u)
	if !c.OK || c.Warn || !strings.HasPrefix(c.Detail, "firecrawl read it: 14 characters in ") || text != "Widget output." {
		t.Errorf("firecrawl: %+v, text %q", c, text)
	}
	cfg.LiteParsePath = "lit"
	if c, _ = CheckPDF(context.Background(), cfg, u); !c.OK || !c.Warn || !strings.Contains(c.Detail, "firecrawl read it") || !strings.Contains(c.Detail, "LiteParse, asked first, did not: ") {
		t.Errorf("lit left it to firecrawl: %+v", c)
	}
	status = http.StatusInternalServerError
	if c, text = CheckPDF(context.Background(), cfg, u); c.OK || text != "" || !strings.Contains(c.Detail, "firecrawl could not read it") || !strings.Contains(c.Detail, "LiteParse, asked first") {
		t.Errorf("nothing read it: %+v, text %q", c, text)
	}
}
