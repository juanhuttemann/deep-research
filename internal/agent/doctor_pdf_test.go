package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/tools"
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

// doctor says nothing of PDFs unless liteparse_path is set; set, it runs
// lit, and names the scraper that reads the other pages.
func TestDiagnosePDFReader(t *testing.T) {
	// No key, a search address nothing listens on and no scraper: the
	// other checks make no request beyond the local port.
	offline := Config{SearXNGURL: "http://127.0.0.1:1", Scraper: "none"}
	for _, c := range Diagnose(context.Background(), offline, nil) {
		if c.Name == "pdf" {
			t.Errorf("a pdf check without liteparse_path: %+v", c)
		}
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
	if c := checkPDF(context.Background(), fc, tools.NewLiteParse(fc.SearchOptions())); !c.OK || c.Warn || c.Fix != "" || c.Detail != "liteparse 2.22.0 reads PDFs; firecrawl reads other pages" {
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
