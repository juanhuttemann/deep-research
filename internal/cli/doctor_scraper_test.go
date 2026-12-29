package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
)

// scraperEnv configures a run whose pages a local Firecrawl reads, answering
// with status, and whose model, with images on, and search engine are at an
// address no check of the scraper may ask.
func scraperEnv(t *testing.T, status int) (dir, firecrawl string) {
	t.Helper()
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor --only scraper called %s", r.URL)
	}))
	t.Cleanup(other.Close)
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, `{"success":true,"data":{"markdown":"Example text","metadata":{"title":"Example","sourceURL":"https://example.com","statusCode":200}}}`)
	}))
	t.Cleanup(fc.Close)
	dir = t.TempDir()
	for k, v := range map[string]string{
		"DEEP_RESEARCH_CONFIG_DIR": dir, "OPENAI_API_KEY": "k", "OPENAI_BASE_URL": other.URL, "OPENAI_MODEL": "test",
		"DEEP_RESEARCH_PROVIDER": "openai", "DEEP_RESEARCH_REPORT_IMAGES": "on",
		"DEEP_RESEARCH_SEARCH_ENGINE": "searxng", "SEARXNG_URL": other.URL, "DEEP_RESEARCH_SEARCH_FALLBACK": "off",
		"DEEP_RESEARCH_SCRAPER": "firecrawl", "FIRECRAWL_URL": fc.URL, "FIRECRAWL_API_KEY": "",
		"LITEPARSE_PATH": "", "DEEP_RESEARCH_LITEPARSE_PATH": "", "DEEP_RESEARCH_BROWSER_PATH": "",
	} {
		t.Setenv(k, v)
	}
	return dir, fc.URL
}

func runScraperOnly(t *testing.T) (string, error) {
	t.Helper()
	cmd := New(LoadDeps)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"doctor", "--only", "scraper"})
	err := cmd.Execute()
	return out.String(), err
}

func checkNames(r doctorReport) []string {
	var names []string
	for _, c := range r.Checks {
		names = append(names, c.Name)
	}
	return names
}

// What reads pages could be checked only by a full doctor, which also asks
// the model and searches.
func TestDoctorOnlyScraperChecksPageReadingAlone(t *testing.T) {
	_, fc := scraperEnv(t, http.StatusOK)
	got, err := runScraperOnly(t)
	want := "✓ scraper  " + fc + " scraped a page\n✓ pdf      firecrawl reads PDFs\n"
	if err != nil || got != want {
		t.Errorf("err = %v, printed:\n%s\nwant:\n%s", err, got, want)
	}
}

func TestDoctorOnlyScraperJSON(t *testing.T) {
	scraperEnv(t, http.StatusOK)
	r, raw, err := execDoctorJSON(t, New(LoadDeps), "--only", "scraper")
	if err != nil || !r.Ready || r.Problems != 0 || !slices.Equal(checkNames(r), []string{"scraper", "pdf"}) {
		t.Errorf("err = %v, %+v", err, r)
	}
	for _, k := range []string{"config", "budget", "error"} {
		if _, ok := raw[k]; ok {
			t.Errorf("%q is the full doctor's or a failed load's, got %s", k, raw[k])
		}
	}
}

// Each of the three checks fails the command by itself.
func TestDoctorOnlyScraperFails(t *testing.T) {
	for _, tc := range []struct {
		name, variable, check string
		status                int
	}{
		{"scraper", "", "scraper", http.StatusForbidden},
		{"pdf", "LITEPARSE_PATH", "pdf", http.StatusOK},
		{"browser", "DEEP_RESEARCH_BROWSER_PATH", "browser", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scraperEnv(t, tc.status)
			if tc.variable != "" {
				t.Setenv(tc.variable, "drsh-no-such-program")
			}
			r, _, err := execDoctorJSON(t, New(LoadDeps), "--only", "scraper")
			if err == nil || r.Ready || r.Problems != 1 || checkNamed(t, r, tc.check).OK {
				t.Errorf("json: err = %v, %+v", err, r)
			}
			if got, err := runScraperOnly(t); err == nil || !strings.Contains(got, fmt.Sprintf("✗ %-8s ", tc.check)) {
				t.Errorf("text: err = %v, printed:\n%s", err, got)
			}
		})
	}
}

// lockKey stores a key for the named service, or for the model at base with
// no name, whose command writes the file it returns and fails.
func lockKey(t *testing.T, dir, service, base string) (ran string) {
	t.Helper()
	ran = filepath.Join(dir, "ran")
	t.Setenv("DRSH_TEST_RAN", ran)
	store, err := auth.Load(dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	const locked = `!echo > "$DRSH_TEST_RAN"; exit 1`
	if service == "" {
		err = store.Set("custom", auth.Credential{Type: "api_key", Key: locked, BaseURL: base})
	} else {
		err = store.SetService(service, locked, base)
	}
	if err != nil {
		t.Fatal(err)
	}
	return ran
}

// A key the page reader does not use, missing or in a locked password
// manager, says nothing about reading pages.
func TestDoctorOnlyScraperIgnoresOtherKeys(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		scraperEnv(t, http.StatusOK)
		t.Setenv("OPENAI_API_KEY", "")
		t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "exa")
		t.Setenv("EXA_API_KEY", "")
		if got, err := runScraperOnly(t); err != nil || !strings.HasPrefix(got, "✓ scraper ") {
			t.Errorf("err = %v, printed:\n%s", err, got)
		}
	})
	for _, name := range []string{"model", "search"} {
		t.Run("locked "+name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("uses sh")
			}
			dir, _ := scraperEnv(t, http.StatusOK)
			service, base := "", os.Getenv("OPENAI_BASE_URL")
			if name == "search" {
				service, base = "exa", agent.ExaURL
				t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "exa")
				t.Setenv("EXA_API_KEY", "")
			}
			ran := lockKey(t, dir, service, base)
			if got, err := runScraperOnly(t); err != nil || !strings.HasPrefix(got, "✓ scraper ") {
				t.Errorf("err = %v, printed:\n%s", err, got)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the key's command ran")
			}
			// The same key does stop a run's load, or this proves nothing.
			if _, err := LoadDeps(); err == nil {
				t.Error("a run's load passed with the key locked")
			}
		})
	}
}

// The scraper's own locked key is a failed scraper line.
func TestDoctorOnlyScraperNeedsItsOwnKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	dir, fc := scraperEnv(t, http.StatusOK)
	lockKey(t, dir, "firecrawl", fc)
	if got, err := runScraperOnly(t); err == nil || !strings.HasPrefix(got, "✗ scraper  stored firecrawl key") {
		t.Errorf("err = %v, printed:\n%s", err, got)
	}
	r, _, err := execDoctorJSON(t, New(LoadDeps), "--only", "scraper")
	if err == nil || r.Error == "" || r.Problems != 1 || checkNamed(t, r, "scraper").OK {
		t.Errorf("json: err = %v, %+v", err, r)
	}
}
