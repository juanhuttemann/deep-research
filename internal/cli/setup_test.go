package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// setupEnv is loginEnv with the search settings cleared too, a SearXNG that
// answers every query, and no way off the machine (localOnly).
func setupEnv(t *testing.T) (dir, searxng string) {
	t.Helper()
	dir, _ = loginEnv(t, "sk-good")
	localOnly(t)
	for _, k := range []string{"SEARXNG_URL", "FIRECRAWL_URL", "FIRECRAWL_API_KEY", "EXA_API_KEY", "TAVILY_API_KEY", "BRAVE_API_KEY", "DEGOOG_URL", "DEGOOG_API_KEY", "DEEP_RESEARCH_DEGOOG_URL", "DEEP_RESEARCH_DEGOOG_API_KEY",
		"OPENSERP_URL", "DEEP_RESEARCH_OPENSERP_URL", "DEEP_RESEARCH_OPENSERP_ENGINES",
		"DEEP_RESEARCH_SEARCH_ENGINE", "DEEP_RESEARCH_SEARCH_FALLBACK", "DEEP_RESEARCH_SCRAPER", "DEEP_RESEARCH_SEARXNG_URL", "DEEP_RESEARCH_FIRECRAWL_URL",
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

// scraperPage is where doctor's scraper check reads its page.
const scraperPage = "example.com:443"

// localOnly serves scraperPage from this machine and fails the test if it
// connects anywhere else off it. It works through the default transport, which
// tools.Transport clones. The page reader and the model client replace the
// clone's DialContext, so what keeps them here is DialTLSContext, which
// net/http prefers for https: it returns a plain connection to a plain
// server, and no certificate is needed for the name. The one thing it does not
// see is a model endpoint off the machine at a plain http address.
func localOnly(t *testing.T) {
	t.Helper()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><head><title>Example</title></head><body><p>This page is for use in examples.</p></body></html>`)
	}))
	t.Cleanup(page.Close)
	var mu sync.Mutex
	var left []string
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		if len(left) > 0 {
			t.Errorf("the test tried to connect off the machine: %v", left)
		}
	})
	refuse := func(addr string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		left = append(left, addr)
		return nil, fmt.Errorf("%s is off this machine", addr)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	tr := old.(*http.Transport).Clone()
	tr.Proxy = nil // a proxy would be asked for the page instead
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); host != "localhost" && !ip.IsLoopback() {
			return refuse(addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	tr.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != scraperPage {
			return refuse(addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, page.Listener.Addr().String())
	}
	http.DefaultTransport = tr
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

// newDegoog is a degoog that finds one page, and with key set refuses a
// search without it.
func newDegoog(t *testing.T, key string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"You shall not pass!"}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"url":"https://a.example/x","title":"Metasearch","snippet":"s","source":"Bing"}],
			"engineTimings":[{"name":"Bing","resultCount":1,"status":"ok"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestScriptedDegoogSearch: an open degoog needs its address alone.
func TestScriptedDegoogSearch(t *testing.T) {
	dir, _ := setupEnv(t)
	if _, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog"); err == nil || !strings.Contains(err.Error(), "needs --url") {
		t.Fatalf("no address: %v", err)
	}
	open := newDegoog(t, "")
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", open+"/")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cfg := readConfig(t, dir)
	if !strings.Contains(cfg, "search_engine: \"degoog\"") || !strings.Contains(cfg, "degoog_url: \""+open+"\"") {
		t.Errorf("config.yaml:\n%s", cfg)
	}
	if !strings.Contains(out, "degoog at "+open+" answered") || strings.Contains(out, "public instance") {
		t.Errorf("check:\n%s", out)
	}

}

// TestScriptedProtectedDegoog: a degoog that protects its searches fails the
// check saying it wants its key, which is stored for that address and never
// printed.
func TestScriptedProtectedDegoog(t *testing.T) {
	dir, _ := setupEnv(t)
	locked := newDegoog(t, "dg-secret")
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", locked)
	if err == nil || !strings.Contains(err.Error(), "--key-stdin") || !strings.Contains(out, "asks for an API key") {
		t.Fatalf("locked: %v\n%s", err, out)
	}
	out, err = runLoginCLI(t, "dg-secret\n", "setup", "search", "--engine", "degoog", "--url", locked, "--key-stdin")
	if err != nil {
		t.Fatalf("with its key: %v\n%s", err, out)
	}
	if strings.Contains(out, "dg-secret") || strings.Contains(readConfig(t, dir), "dg-secret") {
		t.Error("the key was printed or written to config.yaml")
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := store.Service("degoog"); !ok || c.Key != "dg-secret" || c.BaseURL != locked {
		t.Errorf("stored for %q, %v", c.BaseURL, ok)
	}
	// The address and the stored key are kept by a later rerun.
	if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog"); err != nil {
		t.Errorf("rerun: %v\n%s", err, out)
	}
}

// newKeyRecorder is a degoog that answers with status and records the
// Authorization headers it was sent.
func newKeyRecorder(t *testing.T, status int) (string, func() string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"results":[{"url":"https://a.example/x","title":"t"}],"engineTimings":[{"name":"Bing","resultCount":1}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(seen, "|")
	}
}

// TestDegoogKeyDoesNotFollowANewAddress: with DEGOOG_API_KEY exported for the
// configured degoog, setup --url for another sent that key to the new one, in
// its check and in every run after the save.
func TestDegoogKeyDoesNotFollowANewAddress(t *testing.T) {
	setupEnv(t)
	first := newDegoog(t, "old-key")
	t.Setenv("DEGOOG_API_KEY", "old-key")
	// The first address set up takes the variable: it is for no other.
	if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", first); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	second, sent := newKeyRecorder(t, http.StatusOK)
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", second)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(strings.Join(strings.Fields(out), " "), "is kept for "+first+" and is not sent") || strings.Contains(out, "old-key") {
		t.Errorf("output:\n%s", out)
	}
	if got := sent(); got != "" {
		t.Errorf("the check sent %q to the new address", got)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DegoogURL != second || cfg.DegoogAPIKey != "" {
		t.Errorf("a run would send %q to %s", cfg.DegoogAPIKey, cfg.DegoogURL)
	}
	// A key given for the new address is used, and logout goes back to the
	// variable.
	if out, err := runLoginCLI(t, "new-key\n", "setup", "search", "--engine", "degoog", "--key-stdin"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := sent(); got != "|Bearer new-key" && got != "Bearer new-key" {
		t.Errorf("sent %q, want the new key", got)
	}
	if _, err := runLoginCLI(t, "", "logout", "degoog"); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := config.Load(); cfg.DegoogAPIKey != "old-key" {
		t.Errorf("after logout: %q", cfg.DegoogAPIKey)
	}
}

// TestEditingBackKeepsTheDegoogKey: a draft moved to another degoog and back
// uses the environment's key at the first again, and says it is withheld only
// while no other key is for the second.
func TestEditingBackKeepsTheDegoogKey(t *testing.T) {
	setupEnv(t)
	t.Setenv("DEGOOG_API_KEY", "old-key")
	t.Setenv("DEEP_RESEARCH_DEGOOG_URL", "http://a:4444")
	st, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := setup.Services{SearchAsked: true, Engine: "degoog", DegoogURL: "http://b:4444"}
	if degoogKeyStays(st, s) == "" || keyMark(st, "degoog", s.DegoogURL) != "" {
		t.Error("moved: the key is offered for the new address")
	}
	s.Keys = map[string]auth.Credential{"degoog": {Key: "b-key", BaseURL: "http://b:4444"}}
	if note := degoogKeyStays(st, s); note != "" {
		t.Errorf("with a key typed for it: %s", note)
	}
	s.Keys, s.DegoogURL = nil, "http://a:4444/"
	if degoogKeyStays(st, s) != "" || keyMark(st, "degoog", s.DegoogURL) != setup.MarkEnv {
		t.Error("moved back: the key is withheld from its own address")
	}
}

// moveDegoog runs setup search for the degoog at url, and returns the key a
// run would send there once it is saved.
func moveDegoog(t *testing.T, url string) string {
	t.Helper()
	if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", url); err != nil {
		t.Fatalf("move to %s: %v\n%s", url, err, out)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DegoogURL != url {
		t.Fatalf("degoog at %s, want %s", cfg.DegoogURL, url)
	}
	return cfg.DegoogAPIKey
}

// TestMovingDegoogKeepsItsStoredKey: withholding DEGOOG_API_KEY from a new
// degoog replaced the key stored for the old one, which was gone on return.
func TestMovingDegoogKeepsItsStoredKey(t *testing.T) {
	dir, _ := setupEnv(t)
	first := newDegoog(t, "stored-key")
	if out, err := runLoginCLI(t, "stored-key\n", "setup", "search", "--engine", "degoog", "--url", first, "--key-stdin"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("DEGOOG_API_KEY", "env-key")
	second, sentSecond := newKeyRecorder(t, http.StatusOK)
	third, sentThird := newKeyRecorder(t, http.StatusOK)
	for _, url := range []string{second, third} {
		if key := moveDegoog(t, url); key != "" {
			t.Errorf("a run would send %q to a new address", key)
		}
	}
	if sentSecond() != "" || sentThird() != "" {
		t.Errorf("the checks sent %q and %q", sentSecond(), sentThird())
	}
	if key := moveDegoog(t, first); key != "stored-key" {
		t.Errorf("back at the first: %q", key)
	}
	// With the stored key gone, the variable's still belongs to the first.
	moveDegoog(t, second)
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(auth.ServiceID("degoog")); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := config.Load(); cfg.DegoogAPIKey != "" {
		t.Errorf("at the second: %q", cfg.DegoogAPIKey)
	}
	if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", first, "--no-check"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg, _ := config.Load(); cfg.DegoogAPIKey != "env-key" {
		t.Errorf("back at the first with no stored key: %q", cfg.DegoogAPIKey)
	}
}

// TestDegoogKeyOfAnotherTerminalStays: setup run where DEGOOG_API_KEY is not
// exported recorded nothing, and the terminal that has it sent it to the new
// degoog. A DEGOOG_URL set only for setup's shell does not hide the address
// config.yaml had.
func TestDegoogKeyOfAnotherTerminalStays(t *testing.T) {
	for name, envURL := range map[string]bool{"address in config.yaml": false, "DEGOOG_URL already the new one": true} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			first, second := newDegoog(t, "old-key"), newDegoog(t, "")
			writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+first+"\n")
			if envURL {
				t.Setenv("DEGOOG_URL", second)
			}
			out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", second)
			if err != nil || strings.Contains(out, "degoog key") {
				t.Fatalf("%v\n%s", err, out)
			}
			t.Setenv("DEGOOG_URL", "")
			t.Setenv("DEGOOG_API_KEY", "old-key")
			if cfg, err := config.Load(); err != nil || cfg.DegoogURL != second || cfg.DegoogAPIKey != "" {
				t.Errorf("a run would send %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
			}
			if key := moveDegoog(t, first); key != "old-key" {
				t.Errorf("back at the first: %q", key)
			}
		})
	}
}

// TestDegoogURLForOneShellMovesNoKey: with DEGOOG_URL set to the new degoog
// for setup's shell, the old one's key was taken as the new one's: the check
// sent it there, and so did every run after the variable was gone.
func TestDegoogURLForOneShellMovesNoKey(t *testing.T) {
	for _, where := range []string{"config.yaml", ".env", "shell"} {
		t.Run(where, func(t *testing.T) {
			dir, _ := setupEnv(t)
			// One of its own: the .env's, read before, would be taken for it.
			oldKey := "old-key-" + where
			first := newDegoog(t, oldKey)
			second, sent := newKeyRecorder(t, http.StatusOK)
			file := "search_engine: degoog\ndegoog_url: " + first + "\n"
			switch where {
			case "config.yaml":
				file += "degoog_api_key: " + oldKey + "\n"
			case ".env":
				writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY="+oldKey+"\n")
			case "shell":
				t.Setenv("DEGOOG_API_KEY", oldKey)
			}
			writeSetupFile(t, dir, "config.yaml", file)
			t.Setenv("DEGOOG_URL", second)
			moveDegoog(t, second)
			t.Setenv("DEGOOG_URL", "")
			cfg, err := config.Load()
			if err != nil || cfg.DegoogURL != second || cfg.DegoogAPIKey != "" {
				t.Errorf("a run would send %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
			}
			if got := sent(); got != "" {
				t.Errorf("the check sent %q", got)
			}
			if key := moveDegoog(t, first); key != oldKey {
				t.Errorf("back at the first: %q", key)
			}
		})
	}
}

// TestDegoogInDotEnvKeepsItsKey: with the old degoog's address and key both
// in .env, a DEGOOG_URL set to the new one for setup's shell hid that address,
// and the key went to the new one. An older address left in config.yaml is
// not the key's either.
func TestDegoogInDotEnvKeepsItsKey(t *testing.T) {
	for name, stale := range map[string]bool{"config.yaml has none": false, "config.yaml has the new address": true} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			oldKey := "dotenv-key-" + name
			first := newDegoog(t, oldKey)
			second, sent := newKeyRecorder(t, http.StatusOK)
			writeSetupFile(t, dir, ".env", "DEGOOG_URL="+first+"\nDEGOOG_API_KEY=\""+oldKey+"\"\n")
			if stale {
				writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+second+"\n")
			}
			t.Setenv("DEGOOG_URL", second)
			moveDegoog(t, second)
			// The .env still names the first: its key goes there.
			_ = os.Unsetenv("DEGOOG_URL")
			if cfg, err := config.Load(); err != nil || cfg.DegoogURL != first || cfg.DegoogAPIKey != oldKey {
				t.Errorf("with the .env as it was: %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
			}
			// Without that line the saved address is used, and not the key.
			writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY=\""+oldKey+"\"\n")
			if cfg, err := config.Load(); err != nil || cfg.DegoogURL != second || cfg.DegoogAPIKey != "" {
				t.Errorf("a run would send %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
			}
			if got := sent(); got != "" {
				t.Errorf("the check sent %q", got)
			}
		})
	}
}

// TestEachDegoogKeyKeepsItsAddress: with one degoog's address and key in .env
// and another's in config.yaml, setup bound both keys to one address. The
// .env's key, the one a run uses, went to config.yaml's degoog; that one's
// own key is for it.
func TestEachDegoogKeyKeepsItsAddress(t *testing.T) {
	dir, _ := setupEnv(t)
	inDotEnv, inFile := newDegoog(t, "key-in-dotenv"), newDegoog(t, "key-in-file")
	third, sent := newKeyRecorder(t, http.StatusOK)
	writeSetupFile(t, dir, ".env", "DEGOOG_URL="+inDotEnv+"\nDEGOOG_API_KEY=key-in-dotenv\n")
	writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+inFile+"\ndegoog_api_key: key-in-file\n")
	if cfg, err := config.Load(); err != nil || cfg.DegoogURL != inDotEnv || cfg.DegoogAPIKey != "key-in-dotenv" {
		t.Fatalf("before: %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
	}
	// The check fails unless config.yaml's degoog gets its own key, and
	// moveDegoog returns the one a run sends.
	t.Setenv("DEGOOG_URL", inFile)
	if key := moveDegoog(t, inFile); key != "key-in-file" {
		t.Errorf("at config.yaml's: %q", key)
	}
	// Later runs, with .env as it was and then without its address.
	_ = os.Unsetenv("DEGOOG_URL")
	if cfg, err := config.Load(); err != nil || cfg.DegoogURL != inDotEnv || cfg.DegoogAPIKey != "key-in-dotenv" {
		t.Errorf("at .env's: %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
	}
	writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY=key-in-dotenv\n")
	if cfg, err := config.Load(); err != nil || cfg.DegoogURL != inFile || cfg.DegoogAPIKey != "key-in-file" {
		t.Errorf("without .env's address: %q to %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
	}
	// Neither follows to a third, and each is back at its own.
	if key := moveDegoog(t, third); key != "" || sent() != "" {
		t.Errorf("at a third: a run would send %q, the check sent %q", key, sent())
	}
	if key := moveDegoog(t, inDotEnv); key != "key-in-dotenv" {
		t.Errorf("back at .env's: %q", key)
	}
	if key := moveDegoog(t, inFile); key != "key-in-file" {
		t.Errorf("back at config.yaml's: %q", key)
	}
}

// TestMoveBindsTheNewDegoogsKeyToo: a move to the degoog config.yaml's key is
// for recorded only the address left behind, and a DEGOOG_URL set by hand
// afterwards took that key to a third one.
func TestMoveBindsTheNewDegoogsKeyToo(t *testing.T) {
	dir, _ := setupEnv(t)
	inFile := newDegoog(t, "key-in-file")
	third, sent := newKeyRecorder(t, http.StatusOK)
	writeSetupFile(t, dir, ".env", "DEGOOG_URL="+newDegoog(t, "key-in-dotenv")+"\nDEGOOG_API_KEY=key-in-dotenv\n")
	writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+inFile+"\ndegoog_api_key: key-in-file\n")
	t.Setenv("DEGOOG_URL", inFile)
	moveDegoog(t, inFile)

	t.Setenv("DEGOOG_URL", third)
	doctorReaches(t, third)
	if got := sent(); got != "" {
		t.Errorf("doctor sent %q to a third degoog", got)
	}
}

// doctorReaches runs drsh doctor --only search on the configuration as it is
// saved, and expects the degoog at url to answer.
func doctorReaches(t *testing.T, url string) {
	t.Helper()
	cmd := New(func() (Deps, error) {
		cfg, err := config.Load()
		return Deps{Config: cfg}, err
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"doctor", "--only", "search"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "degoog at "+url+" answered") {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}
}

// TestKeepingADegoogUnderAnOverride: setup run to keep the configured degoog
// while DEGOOG_URL named another checked that one without the key and
// recorded nothing, so the next run sent it the key.
func TestKeepingADegoogUnderAnOverride(t *testing.T) {
	for _, where := range []string{"config.yaml", ".env"} {
		t.Run(where, func(t *testing.T) {
			dir, _ := setupEnv(t)
			key := "kept-key-" + where
			kept := newDegoog(t, key)
			other, sent := newKeyRecorder(t, http.StatusOK)
			file := "search_engine: degoog\ndegoog_url: " + kept + "\n"
			if where == ".env" {
				writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY="+key+"\n")
			} else {
				file += "degoog_api_key: " + key + "\n"
			}
			writeSetupFile(t, dir, "config.yaml", file)
			t.Setenv("DEGOOG_URL", other)
			if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", kept); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			doctorReaches(t, other)
			if got := strings.Trim(sent(), "|"); got != "" {
				t.Errorf("the other degoog was sent %q", got)
			}
			// Without the variable the kept one gets its key: it refuses
			// a search without it.
			t.Setenv("DEGOOG_URL", "")
			doctorReaches(t, kept)
		})
	}
}

// TestAnotherEngineUnderADegoogOverride: with the environment choosing degoog
// and its address, setup of another engine checked that degoog without the
// configured one's key and recorded nothing, so the next run sent it the key.
func TestAnotherEngineUnderADegoogOverride(t *testing.T) {
	for _, args := range [][]string{{"searxng"}, {"off"}, {"exa", "--key-stdin"}} {
		t.Run(args[0], func(t *testing.T) {
			dir, _ := setupEnv(t)
			kept := newDegoog(t, "kept-key")
			other, sent := newKeyRecorder(t, http.StatusOK)
			writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+kept+"\ndegoog_api_key: kept-key\n")
			t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "degoog")
			t.Setenv("DEGOOG_URL", other)
			if out, err := runLoginCLI(t, "exa-key\n", append([]string{"setup", "search", "--engine"}, args...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			doctorReaches(t, other)
			if got := strings.Trim(sent(), "|"); got != "" {
				t.Errorf("the other degoog was sent %q", got)
			}
			t.Setenv("DEGOOG_URL", "")
			doctorReaches(t, kept)
		})
	}
}

// TestLockedKeyChecksTheOverridingDegoog: with the model's key locked, setup
// checked the engine picked and not the degoog the environment sends runs to.
func TestLockedKeyChecksTheOverridingDegoog(t *testing.T) {
	for name, tc := range map[string]struct {
		engine string
		other  bool // DEGOOG_URL names another than config.yaml's
	}{
		"off, DEGOOG_URL":               {"off", true},
		"searxng, DEGOOG_URL":           {"searxng", true},
		"off, config.yaml's address":    {"off", false},
		"searxng, config.yaml's degoog": {"searxng", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir, searxng := setupEnv(t)
			reached := newDegoog(t, "kept-key")
			sent := func() string { return "" }
			writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: "+reached+"\ndegoog_api_key: kept-key\n")
			t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "degoog")
			if tc.other {
				reached, sent = newKeyRecorder(t, http.StatusOK)
				t.Setenv("DEGOOG_URL", reached)
			}
			args := []string{"setup", "search", "--engine", tc.engine}
			if tc.engine == "searxng" {
				args = append(args, "--url", searxng)
			}
			unlock := lockModelKey(t, dir, "https://openrouter.ai/api/v1")
			out, err := runLoginCLI(t, "", args...)
			if err != nil || !strings.Contains(out, "degoog at "+reached+" answered") || strings.Contains(out, searxng+" answered") {
				t.Fatalf("%v\n%s", err, out)
			}
			unlock()
			doctorReaches(t, reached)
			if got := strings.Trim(sent(), "|"); got != "" {
				t.Errorf("the other degoog was sent %q", got)
			}
		})
	}
}

// TestLockedKeyScraperSetupSendsNoWithheldKey: after a move, setup of the
// scraper with the model's key locked checked on settings read without the
// recorded addresses, and sent the new degoog the old one's key.
func TestLockedKeyScraperSetupSendsNoWithheldKey(t *testing.T) {
	dir, _ := setupEnv(t)
	t.Setenv("DEGOOG_API_KEY", "old-key")
	moveDegoog(t, newDegoog(t, "old-key"))
	second, sent := newKeyRecorder(t, http.StatusOK)
	moveDegoog(t, second)
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "degoog")
	unlock := lockModelKey(t, dir, "https://openrouter.ai/api/v1")
	out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "direct")
	if err != nil || !strings.Contains(out, "degoog at "+second+" answered") {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg, err := config.LoadSettings(); err != nil || cfg.DegoogURL != second || cfg.DegoogAPIKey != "" {
		t.Errorf("the settings hold %q for %s, %v", cfg.DegoogAPIKey, cfg.DegoogURL, err)
	}
	unlock()
	doctorReaches(t, second)
	if got := strings.Trim(sent(), "|"); got != "" {
		t.Errorf("the second degoog was sent %q", got)
	}
}

// TestScraperSetupKeepsTheDegoogKey: a scraper's setup moves no degoog, so
// its check searches with the key a run sends, also with a DEGOOG_URL that is
// not config.yaml's.
func TestScraperSetupKeepsTheDegoogKey(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: http://old.example:4444\n")
	inEnv := newDegoog(t, "env-key")
	t.Setenv("DEGOOG_URL", inEnv)
	t.Setenv("DEGOOG_API_KEY", "env-key")
	if out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "direct"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg, err := config.Load(); err != nil || cfg.DegoogAPIKey != "env-key" {
		t.Errorf("a run would send %q, %v", cfg.DegoogAPIKey, err)
	}
}

// TestDegoogKeyRetryKeepsTheScraper: a key typed after a refused search is
// saved with the search alone, not with this shell's scraper.
func TestDegoogKeyRetryKeepsTheScraper(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "scraper: direct\n")
	t.Setenv("DEEP_RESEARCH_SCRAPER", "none")
	st, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := currentServices(st)
	s.SearchAsked, s.Engine, s.DegoogURL = true, "degoog", newDegoog(t, "k")
	m, _ := setup.NewDegoogKey(s).Update(tea.PasteMsg{Content: "k"})
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	s, ok := m.(setup.ServicesModel).Result()
	if !ok || s.Keys["degoog"].Key != "k" {
		t.Fatalf("%+v, %v", s.Keys, ok)
	}
	d := setupDraft{services: s, asked: sections{search: true}}
	if ok, _ := checkServices(t.Context(), io.Discard, st, d); !ok {
		t.Fatal("the check failed with the key")
	}
	if err := saveSetup(io.Discard, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); !strings.Contains(got, "scraper: direct\n") || !strings.Contains(got, "search_engine: \"degoog\"") {
		t.Errorf("config.yaml:\n%s", got)
	}
}

// TestLogoutFreesTheDegoogVariable: with nothing stored but where
// DEGOOG_API_KEY belongs, logout degoog lets it go to the degoog in use.
func TestLogoutFreesTheDegoogVariable(t *testing.T) {
	setupEnv(t)
	t.Setenv("DEGOOG_API_KEY", "env-key")
	moveDegoog(t, newDegoog(t, "env-key"))
	if key := moveDegoog(t, newDegoog(t, "")); key != "" {
		t.Fatalf("moved: %q", key)
	}
	if out, err := runLoginCLI(t, "", "logout", "degoog"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if cfg, _ := config.Load(); cfg.DegoogAPIKey != "env-key" {
		t.Errorf("after logout: %q", cfg.DegoogAPIKey)
	}
	if _, err := runLoginCLI(t, "", "logout", "degoog"); err == nil {
		t.Error("a second logout found something to remove")
	}
}

// TestDegoogKeyStaysWhenTheConfigDoesNotLoad: a locked vault on the model's
// key left setup with an empty configuration, so it saw no old degoog and no
// key to keep from the new one. Unlocked, the next run sent it there.
func TestDegoogKeyStaysWhenTheConfigDoesNotLoad(t *testing.T) {
	for name, oldSettings := range map[string]string{
		"key in the environment": "",
		"key in config.yaml":     "degoog_api_key: old-key\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: http://old.example:4444\n"+oldSettings)
			if oldSettings == "" {
				writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY=old-key\n")
			}
			cfg, err := config.Load()
			if err != nil || cfg.DegoogAPIKey != "old-key" {
				t.Fatalf("before: %q, %v", cfg.DegoogAPIKey, err)
			}
			unlock := lockModelKey(t, dir, cfg.OpenAIBaseURL)
			second, sent := newKeyRecorder(t, http.StatusOK)
			if out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", second); err != nil || !strings.Contains(strings.Join(strings.Fields(out), " "), "is kept for http://old.example:4444") {
				t.Fatalf("%v\n%s", err, out)
			}
			unlock()
			cfg, err = config.Load()
			if err != nil || cfg.DegoogURL != second || cfg.DegoogAPIKey != "" || sent() != "" {
				t.Errorf("unlocked: a run would send %q to %s, the check sent %q, %v", cfg.DegoogAPIKey, cfg.DegoogURL, sent(), err)
			}
		})
	}
}

// TestUnreadableEnvSavesNoDegoog: with a .env that does not parse, nothing
// says which degoog a key in it is for.
func TestUnreadableEnvSavesNoDegoog(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, ".env", "DEGOOG_API_KEY=\"old-key\n")
	second, _ := newKeyRecorder(t, http.StatusOK)
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", second)
	if err == nil || !strings.Contains(err.Error(), "nothing saved: cannot tell which degoog") || strings.Contains(err.Error()+out, "old-key") {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readConfig(t, dir); got != "" {
		t.Errorf("config.yaml was written:\n%s", got)
	}
}

// lockModelKey stores a key for base whose command fails, so that no
// configuration loads until unlock is called.
func lockModelKey(t *testing.T, dir, base string) (unlock func()) {
	t.Helper()
	open := func() *auth.Store {
		store, err := auth.Load(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	if err := open().Set("locked", auth.Credential{Key: "!exit 1", BaseURL: base}); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil {
		t.Fatal("the vault is not locked")
	}
	return func() {
		t.Helper()
		if _, err := open().Delete("locked"); err != nil {
			t.Fatal(err)
		}
	}
}

func writeSetupFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestDegoogURLOverrideIsNotAskedForAKey: with DEGOOG_URL naming a protected
// degoog, its 401 asked for a key that was bound to the address typed in
// setup, so no key entered ever passed the check.
func TestDegoogURLOverrideIsNotAskedForAKey(t *testing.T) {
	dir, _ := setupEnv(t)
	inEnv := newDegoog(t, "env-key")
	t.Setenv("DEGOOG_URL", inEnv)
	chosen, sent := newKeyRecorder(t, http.StatusOK)
	out, err := runLoginCLI(t, "b-key\n", "setup", "search", "--engine", "degoog", "--url", chosen, "--key-stdin")
	if err == nil || strings.Contains(err.Error(), "--key-stdin") {
		t.Fatalf("err = %v", err)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"degoog at " + inEnv + ": status 401", "The degoog at " + inEnv + " answered, not your choice here: DEGOOG_URL,", "unset it"} {
		if !strings.Contains(flat, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if sent() != "" || readConfig(t, dir) != "" {
		t.Error("the chosen degoog was asked, or a failed check saved")
	}
	// The interactive loop asks for a key only when checkServices says so.
	st, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := setupDraft{services: setup.Services{SearchAsked: true, Engine: "degoog", DegoogURL: chosen}}
	if ok, needsKey := checkServices(t.Context(), io.Discard, st, d); ok || needsKey {
		t.Errorf("ok %v, needsKey %v with an override in the way", ok, needsKey)
	}
	d.services.DegoogURL = inEnv
	if ok, needsKey := checkServices(t.Context(), io.Discard, st, d); ok || !needsKey {
		t.Errorf("ok %v, needsKey %v for the instance that answered", ok, needsKey)
	}
}

// TestScriptedOpenSERPSearch: an OpenSERP needs its address alone, and a
// failed check saves nothing.
func TestScriptedOpenSERPSearch(t *testing.T) {
	dir, _ := setupEnv(t)
	status, body := http.StatusOK, `{"meta":{"engines_responded":["duckduckgo"]},"results":[{"type":"organic","url":"https://a.example/x","title":"Metasearch","engine":"duckduckgo"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	setupTo := func(args ...string) (string, error) {
		return runLoginCLI(t, "k", append([]string{"setup", "search", "--engine", "openserp"}, args...)...)
	}
	if _, err := setupTo(); err == nil || !strings.Contains(err.Error(), "needs --url") {
		t.Fatalf("no address: %v", err)
	}
	if _, err := setupTo("--url", srv.URL, "--key-stdin"); err == nil || !strings.Contains(err.Error(), "takes no key") {
		t.Errorf("a key: %v", err)
	}
	status, body = http.StatusBadGateway, `{"error":"all_engines_failed","meta":{"engine_errors":[{"engine":"duckduckgo","error":"captcha_detected"}]}}`
	out, err := setupTo("--url", srv.URL)
	if err == nil || !strings.Contains(out, "duckduckgo (captcha detected)") || strings.Contains(readConfig(t, dir), "\nsearch_engine:") {
		t.Errorf("engines refused: %v\n%s", err, out)
	}
	status, body = http.StatusOK, `{"meta":{"engines_responded":["duckduckgo"]},"results":[{"type":"organic","url":"https://a.example/x","title":"Metasearch","engine":"duckduckgo"}]}`
	if out, err = setupTo("--url", srv.URL+"/"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cfg := readConfig(t, dir)
	if !strings.Contains(cfg, "search_engine: \"openserp\"") || !strings.Contains(cfg, "openserp_url: \""+srv.URL+"\"") {
		t.Errorf("config.yaml:\n%s", cfg)
	}
	if !strings.Contains(out, "OpenSERP at "+srv.URL+" answered") || strings.Contains(out, "public instance") {
		t.Errorf("check:\n%s", out)
	}
}

// TestSetupChecksOpenSERPsNextEngine: the check goes on to the next engine as
// a run does, when the first is refused.
func TestSetupChecksOpenSERPsNextEngine(t *testing.T) {
	setupEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("engines") != "google" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"all_engines_failed","meta":{"engine_errors":[{"engine":"duckduckgo","error":"captcha_detected"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"meta":{"engines_responded":["google"]},"results":[{"type":"organic","url":"https://a.example/x","title":"Metasearch","engine":"google"}]}`))
	}))
	t.Cleanup(srv.Close)
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "openserp", "--url", srv.URL)
	if err != nil || !strings.Contains(out, "OpenSERP at "+srv.URL+" answered (1 result)") {
		t.Errorf("%v\n%s", err, out)
	}
}

// --fallback takes engines that have what they need already.
func TestScriptedFallback(t *testing.T) {
	_, searxng := setupEnv(t)
	t.Setenv("SEARXNG_URL", searxng)
	set := func(args ...string) (string, error) {
		return runLoginCLI(t, "", append([]string{"setup", "search"}, args...)...)
	}
	for list, want := range map[string]string{"degoog": "needs degoog_url", "openserp": "needs openserp_url", "exa": "needs its key",
		"bing": "want searxng", "searxng": "names no engine besides searxng", "": "names no engine"} {
		if _, err := set("--fallback", list); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("--fallback %q: %v, want %q", list, err, want)
		}
	}
	if _, err := set("--fallback", "off", "--url", "http://x:1"); err == nil || !strings.Contains(err.Error(), "--url goes with --engine") {
		t.Errorf("--url: %v", err)
	}
}

// It is checked and saved with the first engine left as it is; off clears it.
func TestScriptedFallbackSaves(t *testing.T) {
	dir, searxng := setupEnv(t)
	t.Setenv("SEARXNG_URL", searxng)
	t.Setenv("DEGOOG_URL", newDegoog(t, ""))
	set := func(list string) (string, error) {
		return runLoginCLI(t, "", "setup", "search", "--fallback", list)
	}
	out, err := set("degoog")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cfg := readConfig(t, dir)
	if !strings.Contains(cfg, `search_fallback: "degoog"`) || strings.Contains(cfg, "\nsearch_engine:") || strings.Contains(cfg, "\ndegoog_url:") {
		t.Errorf("config.yaml:\n%s", cfg)
	}
	if !strings.Contains(out, "fallback") || !strings.Contains(out, ", then degoog (") {
		t.Errorf("output:\n%s", out)
	}
	t.Setenv("DEGOOG_URL", "http://127.0.0.1:1")
	if out, err := set("degoog"); err == nil || !strings.Contains(err.Error(), "nothing saved") {
		t.Errorf("a fallback that does not answer was saved: %v\n%s", err, out)
	}
	if out, err := set("off"); err != nil || !strings.Contains(readConfig(t, dir), `search_fallback: "off"`) || strings.Contains(out, ", then") {
		t.Errorf("off: %v\n%s", err, out)
	}
}

// On public SearXNG, --fallback off was saved as auto, which kept the public
// degoog fallback the user had just turned off.
func TestScriptedFallbackOffWithPublicSearXNG(t *testing.T) {
	for _, args := range [][]string{
		{"--fallback", "off"},
		{"--fallback", "none"},
		{"--engine", "searxng", "--fallback", "off"},
		{"--engine", "searxng", "--fallback", "none"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir, _ := setupEnv(t)
			set := func(args ...string) string {
				t.Helper()
				out, err := runLoginCLI(t, "", append([]string{"setup", "search", "--no-check"}, args...)...)
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				return out
			}
			out := set(args...)
			if cfg := readConfig(t, dir); !strings.Contains(cfg, `search_fallback: "off"`) {
				t.Errorf("config.yaml:\n%s", cfg)
			}
			if !strings.Contains(out, "searxng (public instances)") || strings.Contains(out, "degoog") {
				t.Errorf("output:\n%s", out)
			}
			// Naming an engine turns it back on.
			t.Setenv("DEGOOG_URL", "http://dg.example:4444")
			out = set("--fallback", "degoog")
			if cfg := readConfig(t, dir); !strings.Contains(cfg, `search_fallback: "degoog"`) || !strings.Contains(out, ", then degoog (") {
				t.Errorf("degoog after off:\n%s\nconfig.yaml:\n%s", out, cfg)
			}
		})
	}
}

// publicSearch stands in for the internet, after setupEnv: every connection
// but the one to scraperPage goes to one local server, which is searx.space's
// list and its one instance, degoog's list and its one instance, dg.example
// and own.example, a degoog and a SearXNG of the reader's own, and Exa, which
// takes "exa-key". contacted returns the hosts asked since its last call. The
// SearXNG instance answers until refuse is set, which is when a run goes to a
// fallback.
func publicSearch(t *testing.T) (refuse *atomic.Bool, contacted func() []string) {
	t.Helper()
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(k, "")
	}
	refuse = &atomic.Bool{}
	var mu sync.Mutex
	asked := map[string]bool{}
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.Host] = true
		mu.Unlock()
		switch r.Host {
		case "searx.space":
			_, _ = io.WriteString(w, `{"instances":{"https://sx.example/":{"network_type":"normal","http":{"status_code":200},"timing":{"search":{"success_percentage":100}}}}}`)
		case "sx.example":
			if refuse.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<div id="urls"><article class="result"><h3><a href="https://a.example/x">open source metasearch engine</a></h3></article></div>`)
		case "raw.githubusercontent.com":
			_, _ = io.WriteString(w, `{"instances":[{"clearnet":["https://public-dg.example"]}]}`)
		case "public-dg.example", "dg.example:4444":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example/x","title":"open source metasearch engine","snippet":"s","source":"Bing"}],
				"engineTimings":[{"name":"Bing","resultCount":1,"status":"ok"}]}`)
		case "own.example:8888":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example/x","title":"open source metasearch engine","content":"c"}]}`)
		case "api.exa.ai":
			if r.Header.Get("x-api-key") != "exa-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"url":"https://a.example/x","title":"open source metasearch engine","text":"t"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(answer)
	t.Cleanup(srv.Close)
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	tr := old.(*http.Transport).Clone()
	pageDial := tr.DialTLSContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	tr.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == scraperPage {
			return pageDial(ctx, network, addr)
		}
		return tr.DialContext(ctx, network, addr)
	}
	http.DefaultTransport = tr
	return refuse, func() []string {
		mu.Lock()
		defer mu.Unlock()
		hosts := slices.Sorted(maps.Keys(asked))
		clear(asked)
		return hosts
	}
}

// Turned off, the public degoog instances get no query, neither from setup's
// check nor from a run on what it saved, whose public SearXNG refuses. The
// flag left out keeps what was chosen before.
func TestScriptedFallbackOffAsksNoPublicDegoog(t *testing.T) {
	const named = "search_fallback: degoog\ndegoog_url: http://dg.example:4444\n"
	const off = "search_fallback: off\ndegoog_url: http://dg.example:4444\n"
	searxng := []string{"searx.space", "sx.example"}
	public := []string{"public-dg.example", "raw.githubusercontent.com", "searx.space", "sx.example"}
	own := []string{"dg.example:4444", "searx.space", "sx.example"}
	for _, tc := range []struct {
		name, config, args string
		saved              string
		fallback           string
		off                bool
		asks               []string
	}{
		{"fresh", "", "--fallback off", `search_fallback: "off"`, "", true, searxng},
		{"fresh, none", "", "--fallback none", `search_fallback: "off"`, "", true, searxng},
		{"fresh, engine", "", "--engine searxng --fallback off", `search_fallback: "off"`, "", true, searxng},
		{"fresh, engine, none", "", "--engine searxng --fallback none", `search_fallback: "off"`, "", true, searxng},
		{"named", named, "--fallback off", `search_fallback: "off"`, "", true, searxng},
		{"named, none", named, "--fallback none", `search_fallback: "off"`, "", true, searxng},
		{"named, engine", named, "--engine searxng --fallback off", `search_fallback: "off"`, "", true, searxng},
		{"named, engine, none", named, "--engine searxng --fallback none", `search_fallback: "off"`, "", true, searxng},
		{"another engine before", "search_engine: degoog\n" + named, "--engine searxng --fallback off", `search_fallback: "off"`, "", true, searxng},
		{"left out, unset", "", "--engine searxng", "", "", false, public},
		{"left out, off", off, "--engine searxng", "search_fallback: off", "", true, searxng},
		{"left out, named", named, "--engine searxng", "search_fallback: degoog", "degoog", false, own},
		{"a list after off", off, "--engine searxng --fallback degoog", `search_fallback: "degoog"`, "degoog", false, own},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			writeSetupFile(t, dir, "config.yaml", "scraper: none\n"+tc.config)
			refuse, contacted := publicSearch(t)
			out, err := runLoginCLI(t, "", append([]string{"setup", "search"}, strings.Fields(tc.args)...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := contacted(); !slices.Equal(got, tc.asks) {
				t.Errorf("the check asked %v, want %v\n%s", got, tc.asks, out)
			}
			if saved := readConfig(t, dir); !strings.Contains(saved, tc.saved) {
				t.Errorf("config.yaml lacks %s:\n%s", tc.saved, saved)
			}
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SearchFallback != tc.fallback || cfg.SearchFallbackOff != tc.off {
				t.Errorf("reloaded: fallback %q, off %v; want %q, %v", cfg.SearchFallback, cfg.SearchFallbackOff, tc.fallback, tc.off)
			}
			search, err := tools.NewSearchToolsFrom(cfg.SearchOptions(), 0)
			if err != nil {
				t.Fatal(err)
			}
			refuse.Store(true)
			_, err = search.Search(t.Context(), "open source metasearch engine", nil)
			if got := contacted(); !slices.Equal(got, tc.asks) {
				t.Errorf("a run asked %v, want %v (%v)", got, tc.asks, err)
			}
		})
	}
}

// The list can be cleared while search is off, with no engine checked; naming
// an engine then still says to turn search on.
func TestFallbackOffWithSearchOff(t *testing.T) {
	dir, _ := setupEnv(t)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("search_engine: off\nsearch_fallback: degoog\ndegoog_url: http://127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runLoginCLI(t, "", "setup", "search", "--fallback", "degoog"); err == nil || !strings.Contains(err.Error(), "search is off") {
		t.Errorf("naming one: %v", err)
	}
	out, err := runLoginCLI(t, "", "setup", "search", "--fallback", "off")
	cfg := readConfig(t, dir)
	if err != nil || strings.Contains(out, "checking:") || strings.Contains(cfg, "search_fallback: degoog") || !strings.Contains(cfg, "search_engine: off") {
		t.Errorf("%v\n%s\nconfig.yaml:\n%s", err, out, cfg)
	}
}

// Turning search off checks nothing, so the page reader's stored key, which
// runs still use then, does not have to be readable to save it.
func TestScriptedSearchOffWithALockedReaderKey(t *testing.T) {
	dir, _ := setupEnv(t)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("search_engine: searxng\nscraper: tavily\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetService(config.ServiceTavily, "!exit 1", agent.TavilyURL); err != nil {
		t.Fatal(err)
	}
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "off")
	if cfg := readConfig(t, dir); err != nil || !strings.Contains(cfg, `search_engine: "off"`) {
		t.Errorf("%v\n%s\nconfig.yaml:\n%s", err, out, cfg)
	}
}

// searxng_url: off, the old way to turn search off, is no address for a
// fallback, with --no-check too: the next run refused what was saved. auto is
// one, since it was written on purpose.
func TestScriptedFallbackNeedsASearXNGAddress(t *testing.T) {
	dir, _ := setupEnv(t)
	t.Setenv("DEGOOG_URL", "http://dg.example:4444")
	path := filepath.Join(dir, "config.yaml")
	for name, tc := range map[string]struct {
		config string
		args   []string
		ok     bool
	}{
		"off":             {"search_engine: degoog\nsearxng_url: off\n", nil, false},
		"none":            {"search_engine: degoog\nsearxng_url: none\n", nil, false},
		"off, new engine": {"searxng_url: off\n", []string{"--engine", "degoog"}, false},
		"unset":           {"search_engine: degoog\n", nil, false},
		"auto":            {"search_engine: degoog\nsearxng_url: auto\n", nil, true},
		"an address":      {"search_engine: degoog\nsearxng_url: http://box.example:8888\n", nil, true},
	} {
		if err := os.WriteFile(path, []byte(tc.config), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runLoginCLI(t, "", append([]string{"setup", "search", "--fallback", "searxng", "--no-check"}, tc.args...)...)
		saved := readConfig(t, dir)
		if tc.ok != (err == nil) || tc.ok != strings.Contains(saved, "search_fallback") || !tc.ok && (!strings.Contains(err.Error(), "needs searxng_url") || saved != tc.config) {
			t.Errorf("%s: %v\n%s\nconfig.yaml:\n%s", name, err, out, saved)
		}
	}
}

// pickSearXNGFallback is setup search as a person goes through it: the degoog
// of config.yaml kept, then SearXNG as its fallback, at the address typed.
func pickSearXNGFallback(t *testing.T, st loginState, typed string) setup.Services {
	t.Helper()
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	keys := []tea.Msg{enter, enter, tea.KeyPressMsg{Code: tea.KeyDown}, enter}
	for _, r := range typed {
		keys = append(keys, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	var m tea.Model = setup.NewServices(serviceOptions(st, currentServices(st), sections{search: true}))
	for _, k := range append(keys, enter) {
		m, _ = m.Update(k)
	}
	s, ok := m.(setup.ServicesModel).Result()
	if !ok || s.Engine != "degoog" || s.Fallback != "searxng" {
		t.Fatalf("picked %+v, %v; screen:\n%s", s, ok, m.View().Content)
	}
	return s
}

// An auto typed or kept for the fallback passes setup's check, which took it
// for the default of an unset address, and runs once saved.
func TestPickedPublicSearXNGFallback(t *testing.T) {
	for name, tc := range map[string]struct{ config, typed string }{
		"typed, none set before": {"", "auto"},
		"typed over off":         {"searxng_url: off\n", "auto"},
		"kept":                   {"searxng_url: auto\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			t.Setenv("OPENAI_API_KEY", "sk-good")
			writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: http://dg.example:4444\n"+tc.config)
			st, err := loadLoginState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			d := setupDraft{services: pickSearXNGFallback(t, st, tc.typed), asked: sections{search: true}}
			full, _ := settings(d.services)
			draft, err := st.search.WithSearch(full, nil, st.store)
			if err != nil {
				t.Fatal(err)
			}
			// New asks no engine: it refuses a fallback with no address.
			if _, err := agent.New(draft.Config); err != nil {
				t.Errorf("the draft: %v", err)
			}
			if err := saveSetup(io.Discard, st, d); err != nil {
				t.Fatal(err)
			}
			saved, err := loadLoginState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := agent.New(saved.search.Config); err != nil {
				t.Errorf("once saved: %v\n%s", err, readConfig(t, dir))
			}
		})
	}
}

// dockerDraft is `drsh setup search` with "local SearXNG in Docker" chosen,
// its container's address being url: the real one is a fixed port, which the
// machine running the tests may use.
func dockerDraft(t *testing.T, url string) (loginState, setupDraft) {
	t.Helper()
	st, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := currentServices(st)
	s.SearchAsked, s.Engine, s.SearXNGURL, s.Docker = true, "searxng", url, true
	return st, setupDraft{services: s, asked: sections{search: true}}
}

// deadServer is an address nothing listens at.
func deadServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

// TestFirstDockerSetupIsNoFailure: the first setup of the local Docker SearXNG
// failed its own check, since the command that starts it is printed after
// saving, and only "save anyway" wrote the files.
func TestFirstDockerSetupIsNoFailure(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "scraper: none\n")
	st, d := dockerDraft(t, deadServer(t))
	var out bytes.Buffer
	// Settled without a prompt: a failed check would ask on a terminal.
	if got := checkUntilSettled(t.Context(), &out, st, &d); got != "save" {
		t.Fatalf("settled as %q, want save:\n%s", got, out.String())
	}
	if text := out.String(); !strings.Contains(text, "not running yet") || strings.Contains(text, "✗") || strings.Contains(text, "unreachable") {
		t.Errorf("the check reads as a failure:\n%s", text)
	}
	out.Reset()
	if err := saveSetup(&out, st, d); err != nil {
		t.Fatal(err)
	}
	compose := filepath.Join(dir, "docker-compose.yml")
	if _, err := os.Stat(compose); err != nil {
		t.Errorf("no compose file: %v", err)
	}
	for _, want := range []string{"docker compose -f " + compose + " up -d", "check that it answers: drsh doctor"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// TestDockerSetupStillFailsOtherChecks: only a local Docker SearXNG that is
// not started yet is excused.
func TestDockerSetupStillFailsOtherChecks(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	t.Cleanup(refusing.Close)
	for _, tc := range []struct {
		name string
		url  string
		edit func(t *testing.T, s *setup.Services)
		want string // the line that fails
	}{
		{"a server that refuses the search", refusing.URL, func(*testing.T, *setup.Services) {}, "✗ search"},
		{"the reader's own SearXNG", deadServer(t), func(_ *testing.T, s *setup.Services) { s.Docker = false }, "✗ search"},
		{"another address set in the environment", deadServer(t), func(t *testing.T, _ *setup.Services) {
			t.Setenv("SEARXNG_URL", deadServer(t))
		}, "✗ search"},
		{"another engine set in the environment", deadServer(t), func(t *testing.T, _ *setup.Services) {
			t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "degoog")
			t.Setenv("DEGOOG_URL", deadServer(t))
		}, "✗ search"},
		{"the page reader", deadServer(t), func(t *testing.T, s *setup.Services) {
			s.ScraperAsked, s.Scraper, s.FirecrawlURL = true, "firecrawl", deadServer(t)
		}, "✗ scraper"},
		{"the fallback", deadServer(t), func(t *testing.T, s *setup.Services) {
			s.FallbackAsked, s.Fallback, s.DegoogURL = true, "degoog", deadServer(t)
		}, "✗ fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			writeSetupFile(t, dir, "config.yaml", "scraper: none\n")
			st, d := dockerDraft(t, tc.url)
			tc.edit(t, &d.services)
			var out bytes.Buffer
			ok, _ := checkServices(t.Context(), &out, st, d)
			if ok || !strings.Contains(ansi.Strip(out.String()), tc.want) {
				t.Errorf("ok = %v, want a failed %q:\n%s", ok, tc.want, out.String())
			}
		})
	}
}

// TestDockerSetupChecksARunningServer: one already up is asked a query.
func TestDockerSetupChecksARunningServer(t *testing.T) {
	dir, searxng := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "scraper: none\n")
	st, d := dockerDraft(t, searxng)
	var out bytes.Buffer
	if ok, _ := checkServices(t.Context(), &out, st, d); !ok || !strings.Contains(ansi.Strip(out.String()), "✓ search") {
		t.Errorf("ok = %v:\n%s", ok, out.String())
	}
}

// lockedKeyEngines are configurations whose model key is locked, each with
// the only host a check of its search may ask.
var lockedKeyEngines = map[string]struct{ config, env, asks string }{
	"searxng":                     {"search_engine: searxng\nsearxng_url: http://own.example:8888\n", "", "own.example:8888"},
	"degoog":                      {"search_engine: degoog\ndegoog_url: http://dg.example:4444\n", "", "dg.example:4444"},
	"exa, key in the file":        {"search_engine: exa\nexa_api_key: exa-key\n", "", "api.exa.ai"},
	"exa, key in the environment": {"search_engine: exa\n", "exa-key", "api.exa.ai"},
}

// TestLockedKeyScraperSetupChecksTheConfiguredEngine: with the model's key
// locked, setup of the scraper started from the defaults, and its check sent
// a query to public SearXNG instead of asking the engine runs use.
func TestLockedKeyScraperSetupChecksTheConfiguredEngine(t *testing.T) {
	for name, tc := range lockedKeyEngines {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			writeSetupFile(t, dir, "config.yaml", tc.config)
			if tc.env != "" {
				t.Setenv("EXA_API_KEY", tc.env)
			}
			lockModelKey(t, dir, "https://openrouter.ai/api/v1")
			_, contacted := publicSearch(t)
			out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "none")
			if err != nil {
				t.Errorf("%v\n%s", err, out)
			}
			if got := contacted(); !slices.Equal(got, []string{tc.asks}) {
				t.Errorf("the check asked %v, want only %s\n%s", got, tc.asks, out)
			}
			if got := readConfig(t, dir); !strings.HasPrefix(got, tc.config) || !strings.Contains(got, `scraper: "none"`) {
				t.Errorf("config.yaml:\n%s", got)
			}
		})
	}
}

// TestLockedEngineKeyIsNamed: an engine whose own key is locked cannot be
// checked. Setup says so, and asks no other engine in its place.
func TestLockedEngineKeyIsNamed(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "search_engine: exa\n")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetService("exa", "!exit 1", agent.ExaURL); err != nil {
		t.Fatal(err)
	}
	_, contacted := publicSearch(t)
	out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "none")
	if err == nil || !strings.Contains(err.Error(), "nothing saved") || !strings.Contains(out, "stored exa key") {
		t.Errorf("%v\n%s", err, out)
	}
	if got := contacted(); len(got) != 0 {
		t.Errorf("asked %v", got)
	}
	if out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "none", "--no-check"); err != nil {
		t.Errorf("--no-check: %v\n%s", err, out)
	}
}

// TestLockedKeyScraperSetupWithSearchOff: a locked model key hid that search
// is off, and the scraper was checked with public SearXNG and saved.
func TestLockedKeyScraperSetupWithSearchOff(t *testing.T) {
	for _, off := range []string{"search_engine: off\n", "searxng_url: off\n"} {
		dir, _ := setupEnv(t)
		writeSetupFile(t, dir, "config.yaml", off)
		lockModelKey(t, dir, "https://openrouter.ai/api/v1")
		_, contacted := publicSearch(t)
		out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "direct")
		if err == nil || !strings.Contains(err.Error(), "search is off") {
			t.Errorf("%q: %v\n%s", off, err, out)
		}
		if got := contacted(); len(got) != 0 || readConfig(t, dir) != off {
			t.Errorf("%q: asked %v, config.yaml:\n%s", off, got, readConfig(t, dir))
		}
	}
}

// TestLockedKeyFallbackKeepsTheEngine: --fallback alone, with the model's key
// locked, took public SearXNG for the engine and did not see the addresses
// and keys already there.
func TestLockedKeyFallbackKeepsTheEngine(t *testing.T) {
	dir, _ := setupEnv(t)
	writeSetupFile(t, dir, "config.yaml", "search_engine: searxng\nsearxng_url: http://own.example:8888\ndegoog_url: http://dg.example:4444\n")
	t.Setenv("EXA_API_KEY", "exa-key")
	lockModelKey(t, dir, "https://openrouter.ai/api/v1")
	_, contacted := publicSearch(t)
	out, err := runLoginCLI(t, "", "setup", "search", "--fallback", "degoog,exa")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := contacted(), []string{"api.exa.ai", "dg.example:4444", "own.example:8888"}; !slices.Equal(got, want) {
		t.Errorf("the check asked %v, want %v\n%s", got, want, out)
	}
	if got := readConfig(t, dir); !strings.Contains(got, "searxng_url: http://own.example:8888\n") || !strings.Contains(got, `search_fallback: "degoog,exa"`) {
		t.Errorf("config.yaml:\n%s", got)
	}
}

// TestLoadNoteSaysWhatSetupStartsFrom: the steps open on the saved engine
// when only a key is locked, and on the defaults when no setting loads.
func TestLoadNoteSaysWhatSetupStartsFrom(t *testing.T) {
	for name, tc := range map[string]struct{ config, note, engine string }{
		"locked key":  {"search_engine: degoog\ndegoog_url: http://dg.example:4444\n", "setup starts from the settings that do", "degoog"},
		"bad setting": {"search_engine: degoog\nclarify: maybe\n", "setup starts from the defaults", "searxng"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			writeSetupFile(t, dir, "config.yaml", tc.config)
			lockModelKey(t, dir, "https://openrouter.ai/api/v1")
			st, err := loadSetupState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := loadNote(st); !strings.HasPrefix(got, "note: the current configuration does not load (") || !strings.HasSuffix(got, tc.note) {
				t.Errorf("note: %s", got)
			}
			if got := currentServices(st).Engine; got != tc.engine {
				t.Errorf("setup starts on %s, want %s", got, tc.engine)
			}
		})
	}
}

// TestReviewFitsTheTerminal: the review wrote each sentence on one line and
// the terminal cut it, so at 80 columns "a hosted service may charge" and how
// to clear an override were gone before Enter spent the check.
func TestReviewFitsTheTerminal(t *testing.T) {
	setupEnv(t)
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "exa")
	t.Setenv("SEARXNG_URL", "https://search.example.com/"+strings.Repeat("a-long-path/", 8))
	st, d := dockerDraft(t, config.LocalSearXNG)
	d.asked.model = true
	d.model.Selection = auth.Selection{Provider: "openrouter", Model: "example/a-model-with-a-rather-long-name-for-one-row"}
	d.model.Key = "k"

	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	for _, width := range []int{60, 80, 100} {
		m, _ := setup.NewPrompt(func(w int) string { return review(st, d, w) }, nil).
			Update(tea.WindowSizeMsg{Width: width, Height: 40})
		screen := ansi.Strip(m.View().Content)
		for row := range strings.SplitSeq(screen, "\n") {
			if w := ansi.StringWidth(row); w > width {
				t.Errorf("width %d: row is %d wide, so its end is cut: %q", width, w, row)
			}
		}
		for _, want := range []string{
			"openrouter · example/a-model-with-a-rather-long-name-for-one-row → model.json, key → auth.json",
			"docker-compose.yml and searxng/settings.yml → " + st.dir + "; start it after saving",
			"DEEP_RESEARCH_SEARCH_ENGINE=exa, set in the environment — unset it",
			"SEARXNG_URL=" + os.Getenv("SEARXNG_URL") + ", set in the environment — unset it",
			"Saving checks it first: one query to each search engine and one page read (a hosted service may charge).",
		} {
			if !strings.Contains(squash(screen), squash(want)) {
				t.Errorf("width %d: review lost part of %q:\n%s", width, want, screen)
			}
		}
		if width == 80 && !strings.Contains(screen, "\n  hosted service may charge).") {
			t.Errorf("the charge warning's second row is not indented:\n%s", screen)
		}
	}
}

// TestOverrideFixFitsTheTerminal: the fix for a variable set in the shell is
// the longest, and a test's own variables never count as the shell's, so
// TestReviewFitsTheTerminal does not reach it.
func TestOverrideFixFitsTheTerminal(t *testing.T) {
	o := []config.Override{{Var: "DEEP_RESEARCH_SEARCH_ENGINE", Value: "exa", Source: "your shell"}}
	for width, want := range map[int]string{
		60: "  The environment overrides part of this, so a run will not\n  use it as chosen:\n" +
			"    DEEP_RESEARCH_SEARCH_ENGINE=exa, set in your shell —\n      unset it (and remove it from your shell profile)\n",
		80: "  The environment overrides part of this, so a run will not use it as chosen:\n" +
			"    DEEP_RESEARCH_SEARCH_ENGINE=exa, set in your shell — unset it (and remove\n      it from your shell profile)\n",
	} {
		var b strings.Builder
		writeOverrides(&b, "  ", o, width)
		if b.String() != want {
			t.Errorf("width %d: got\n%s\nwant\n%s", width, b.String(), want)
		}
	}
}

// TestScraperSetupChecksPastABlankAddress: with a DEEP_RESEARCH_FIRECRAWL_URL
// of spaces alone the next run has no address, so the check fails without
// asking the Firecrawl given to setup.
func TestScraperSetupChecksPastABlankAddress(t *testing.T) {
	dir, searxng := setupEnv(t)
	var asked atomic.Int32
	firecrawl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true,"data":{"markdown":"# Example Domain\n\nThis domain is for use in documentation examples."}}`)
	}))
	t.Cleanup(firecrawl.Close)
	before := "search_engine: searxng\nsearxng_url: " + searxng + "\nfirecrawl_url: " + firecrawl.URL + "\n"
	writeSetupFile(t, dir, "config.yaml", before)
	args := []string{"setup", "scraper", "--scraper", "firecrawl", "--url", firecrawl.URL}

	t.Setenv("DEEP_RESEARCH_FIRECRAWL_URL", "  ")
	out, err := runLoginCLI(t, "", args...)
	if err == nil || !strings.Contains(err.Error(), "nothing saved") || !strings.Contains(out, "set FIRECRAWL_URL") {
		t.Errorf("blank: %v\n%s", err, out)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("blank: Firecrawl was asked %d times", n)
	}
	if got := readConfig(t, dir); got != before {
		t.Errorf("blank: config.yaml changed:\n%s", got)
	}

	if out, err := runLoginCLI(t, "", append(args, "--no-check")...); err != nil || readConfig(t, dir) == before {
		t.Errorf("--no-check: %v\n%s", err, out)
	}

	// And with no variable the same Firecrawl passes, so it was the variable.
	writeSetupFile(t, dir, "config.yaml", before)
	_ = os.Unsetenv("DEEP_RESEARCH_FIRECRAWL_URL")
	if out, err := runLoginCLI(t, "", args...); err != nil || asked.Load() == 0 {
		t.Errorf("unset: %v, asked %d times\n%s", err, asked.Load(), out)
	}
}
