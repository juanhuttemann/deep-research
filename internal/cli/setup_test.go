package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/auth"
)

// setupEnv is loginEnv with the search settings cleared too, and a SearXNG
// that answers every query.
func setupEnv(t *testing.T) (dir, searxng string) {
	t.Helper()
	dir, _ = loginEnv(t, "sk-good")
	for _, k := range []string{"SEARXNG_URL", "FIRECRAWL_URL", "FIRECRAWL_API_KEY", "EXA_API_KEY", "TAVILY_API_KEY", "BRAVE_API_KEY",
		"DEEP_RESEARCH_SEARCH_ENGINE", "DEEP_RESEARCH_SCRAPER", "DEEP_RESEARCH_SEARXNG_URL", "DEEP_RESEARCH_FIRECRAWL_URL",
		"DEEP_RESEARCH_EXA_API_KEY", "DEEP_RESEARCH_TAVILY_API_KEY", "DEEP_RESEARCH_BRAVE_API_KEY", "DEEP_RESEARCH_FIRECRAWL_API_KEY"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"url": "https://a.example/x", "title": "Metasearch", "content": "an open source metasearch engine"}}})
	}))
	t.Cleanup(srv.Close)
	return dir, srv.URL
}

func readConfig(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestScriptedSetupSearch(t *testing.T) {
	dir, searxng := setupEnv(t)
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", searxng)
	if err != nil {
		t.Fatalf("setup search: %v\n%s", err, out)
	}
	cfg := readConfig(t, dir)
	for _, want := range []string{"search_engine: \"searxng\"", "searxng_url: \"" + searxng + "\""} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "\nscraper:") {
		t.Error("setup search wrote the scraper, which it did not ask about")
	}
	if !strings.Contains(out, "A run now uses:") {
		t.Errorf("no summary:\n%s", out)
	}
}

// TestFailedSetupCheckSavesNothing: a Firecrawl that does not answer is not
// saved as the scraper, unless the script says --no-check.
func TestFailedSetupCheckSavesNothing(t *testing.T) {
	dir, searxng := setupEnv(t)
	t.Setenv("SEARXNG_URL", searxng)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "firecrawl", "--url", dead.URL)
	if err == nil || !strings.Contains(err.Error(), "nothing saved") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if cfg := readConfig(t, dir); cfg != "" {
		t.Errorf("config.yaml written after a failed check:\n%s", cfg)
	}
	if _, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "firecrawl", "--url", dead.URL, "--no-check"); err != nil {
		t.Fatalf("--no-check: %v", err)
	}
	if cfg := readConfig(t, dir); !strings.Contains(cfg, "firecrawl_url: \""+dead.URL+"\"") {
		t.Errorf("--no-check did not save:\n%s", cfg)
	}
}

// TestScriptedHostedEngineNeedsAKey: Exa with no key anywhere fails before
// any request, and a key on stdin is stored for Exa's address alone.
func TestScriptedHostedEngineNeedsAKey(t *testing.T) {
	dir, _ := setupEnv(t)
	if _, err := runLoginCLI(t, "", "setup", "search", "--engine", "exa"); err == nil || !strings.Contains(err.Error(), "needs a key") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runLoginCLI(t, "exa-1\n", "setup", "search", "--engine", "exa", "--key-stdin", "--no-check"); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := store.Service("exa"); !ok || c.Key != "exa-1" || c.BaseURL != "https://api.exa.ai" {
		t.Errorf("stored %+v, %v", c, ok)
	}
	out, err := runLoginCLI(t, "", "logout", "exa")
	if err != nil || !strings.Contains(out, "EXA_API_KEY") {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	store, _ = auth.Load(dir, nil)
	if _, ok := store.Service("exa"); ok {
		t.Error("the Exa key is still stored")
	}
}

// TestScriptedBraveSearch: Brave takes its key like Exa, and is an engine
// only: no --scraper brave.
func TestScriptedBraveSearch(t *testing.T) {
	dir, _ := setupEnv(t)
	if _, err := runLoginCLI(t, "", "setup", "search", "--engine", "brave", "--no-check"); err == nil || !strings.Contains(err.Error(), "needs a key") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runLoginCLI(t, "brave-1\n", "setup", "search", "--engine", "brave", "--key-stdin", "--no-check"); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := store.Service("brave"); !ok || c.Key != "brave-1" || c.BaseURL != "https://api.search.brave.com/res/v1" {
		t.Errorf("stored %+v, %v", c, ok)
	}
	if _, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "brave"); err == nil || !strings.Contains(err.Error(), "want direct, none, firecrawl, exa or tavily") {
		t.Errorf("--scraper brave: %v", err)
	}
}

func TestScraperNeedsSearch(t *testing.T) {
	setupEnv(t)
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "off")
	if _, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "none"); err == nil || !strings.Contains(err.Error(), "search is off") {
		t.Errorf("err = %v", err)
	}
}

func TestSetupWithoutATerminalNamesTheScripts(t *testing.T) {
	setupEnv(t)
	_, err := runLoginCLI(t, "", "setup")
	if err == nil || !strings.Contains(err.Error(), "drsh setup search --engine") || !strings.Contains(err.Error(), "drsh login --provider") {
		t.Errorf("err = %v", err)
	}
}

// TestScriptedSetupSearchWarnsOnDotEnvOverride: a SEARXNG_URL left in .env
// shadows a later `drsh setup search` change to config.yaml; scripted setup
// warns before checking (and with --no-check), naming the var and .env path.
func TestScriptedSetupSearchWarnsOnDotEnvOverride(t *testing.T) {
	dir, searxng := setupEnv(t)
	envPath := filepath.Join(dir, ".env")
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if err := os.WriteFile(envPath, []byte("SEARXNG_URL="+dead.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Even when the check fails against the overridden URL, the warning names
	// the overriding .env variable so the failure makes sense.
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", searxng)
	if err == nil {
		t.Fatalf("expected check against dead overridden URL to fail:\n%s", out)
	}
	for _, want := range []string{"The environment overrides part of this", "SEARXNG_URL=" + dead.URL, envPath, "remove that line"} {
		if !strings.Contains(out, want) {
			t.Errorf("failed-check output lacks %q:\n%s", want, out)
		}
	}

	// With --no-check, it saves config.yaml and still prints the warning.
	out, err = runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", "auto", "--no-check")
	if err != nil {
		t.Fatalf("setup search --no-check: %v\n%s", err, out)
	}
	for _, want := range []string{"The environment overrides part of this", "SEARXNG_URL=" + dead.URL, envPath, "remove that line"} {
		if !strings.Contains(out, want) {
			t.Errorf("--no-check output lacks %q:\n%s", want, out)
		}
	}
}

// TestScriptedSetupScraperWarnsOnDotEnvOverride: FIRECRAWL_URL or
// DEEP_RESEARCH_SCRAPER in .env shadowing `drsh setup scraper` is reported
// with the exact .env file path.
func TestScriptedSetupScraperWarnsOnDotEnvOverride(t *testing.T) {
	dir, _ := setupEnv(t)
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("FIRECRAWL_URL=http://old-fc.example:3002\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "firecrawl", "--url", "http://new-fc.example:3002", "--no-check")
	if err != nil {
		t.Fatalf("setup scraper firecrawl: %v\n%s", err, out)
	}
	for _, want := range []string{"The environment overrides part of this", "FIRECRAWL_URL=http://old-fc.example:3002", envPath, "remove that line"} {
		if !strings.Contains(out, want) {
			t.Errorf("firecrawl override output lacks %q:\n%s", want, out)
		}
	}

	// Shell/env DEEP_RESEARCH_SCRAPER overriding `--scraper none`.
	t.Setenv("DEEP_RESEARCH_SCRAPER", "firecrawl")
	out, err = runLoginCLI(t, "", "setup", "scraper", "--scraper", "none", "--no-check")
	if err != nil {
		t.Fatalf("setup scraper none: %v\n%s", err, out)
	}
	for _, want := range []string{"The environment overrides part of this", "DEEP_RESEARCH_SCRAPER=firecrawl"} {
		if !strings.Contains(out, want) {
			t.Errorf("scraper env override output lacks %q:\n%s", want, out)
		}
	}
}
