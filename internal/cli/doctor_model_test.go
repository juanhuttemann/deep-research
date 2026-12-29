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
	"sync"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
)

// lmStudio is a local server with the model "test" loaded with size tokens
// and four calls at once. asked is what it was asked.
func lmStudio(t *testing.T, size int) (url string, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test"}]}`)
		case "/api/v1/models":
			fmt.Fprintf(w, `{"models":[{"key":"test","max_context_length":131072,"loaded_instances":[{"id":"test","config":{"context_length":%d,"parallel":4}}]}]}`, size)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(paths) }
}

// modelEnv configures a run on the model server at url, with images on and a
// search engine and scraper at an address no check of the model may ask.
func modelEnv(t *testing.T, url string) (dir string) {
	t.Helper()
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor --only model called %s", r.URL)
	}))
	t.Cleanup(other.Close)
	dir = t.TempDir()
	for k, v := range map[string]string{
		"DEEP_RESEARCH_CONFIG_DIR": dir, "OPENAI_API_KEY": "k", "OPENAI_BASE_URL": url, "OPENAI_MODEL": "test",
		"DEEP_RESEARCH_PROVIDER": "openai", "DEEP_RESEARCH_REPORT_IMAGES": "on", "DEEP_RESEARCH_CONCURRENCY": "3",
		"DEEP_RESEARCH_SEARCH_ENGINE": "searxng", "SEARXNG_URL": other.URL,
		"DEEP_RESEARCH_SCRAPER": "firecrawl", "FIRECRAWL_URL": other.URL,
	} {
		t.Setenv(k, v)
	}
	return dir
}

func runModelOnly(t *testing.T) (string, error) {
	t.Helper()
	cmd := New(LoadDeps)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"doctor", "--only", "model"})
	err := cmd.Execute()
	return out.String(), err
}

// The model and a local server's context could be checked only by a full
// doctor, which also searches and reads a page.
func TestDoctorOnlyModelChecksTheModelAlone(t *testing.T) {
	url, asked := lmStudio(t, 4096)
	modelEnv(t, url)
	got, err := runModelOnly(t)
	if err != nil {
		t.Errorf("err = %v", err)
	}
	if !strings.HasPrefix(got, "✓ model    127.0.0.1 lists test; the key was not verified") ||
		!strings.Contains(got, "\n! context  4096 tokens in LM Studio: too small") ||
		!strings.Contains(got, "drsh's concurrency is 3") || strings.Count(got, "\n") != 3 {
		t.Errorf("printed:\n%s", got)
	}
	for _, a := range asked() {
		// The empty POST checks the key: it names no model.
		if !strings.HasPrefix(a, "GET ") && a != "POST /v1/chat/completions {}" {
			t.Errorf("the model server got %s: no check here may run the model", a)
		}
	}
}

// A model that fails its check gets no context line.
func TestDoctorOnlyModelFails(t *testing.T) {
	url, _ := lmStudio(t, 32768)
	modelEnv(t, url)
	t.Setenv("OPENAI_MODEL", "absent")
	got, err := runModelOnly(t)
	if err == nil || !strings.HasPrefix(got, "✗ model    absent is not in the model list") || strings.Contains(got, "context") {
		t.Errorf("err = %v, printed:\n%s", err, got)
	}
}

func TestDoctorOnlyModelJSON(t *testing.T) {
	url, _ := lmStudio(t, 32768)
	modelEnv(t, url)
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "1")
	r, raw, err := execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if err != nil || len(r.Checks) != 2 || !checkNamed(t, r, "model").OK || !checkNamed(t, r, "context").OK || r.Warnings != 0 {
		t.Errorf("err = %v, %+v", err, r)
	}
	for _, k := range []string{"config", "budget", "error"} {
		if _, ok := raw[k]; ok {
			t.Errorf("%q is the full doctor's or a failed load's, got %s", k, raw[k])
		}
	}
	t.Setenv("OPENAI_MODEL", "absent")
	r, _, err = execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if c := checkNamed(t, r, "model"); err == nil || r.Problems != 1 || len(r.Checks) != 1 || c.OK || c.Fix == "" {
		t.Errorf("a model not listed: err = %v, %+v", err, r)
	}
}

// Search settings no run could start with, or a search key in a locked
// password manager, say nothing about the model.
func TestDoctorOnlyModelIgnoresBrokenSearch(t *testing.T) {
	check := func(t *testing.T) {
		t.Helper()
		if got, err := runModelOnly(t); err != nil || !strings.HasPrefix(got, "✓ model ") {
			t.Errorf("err = %v, printed:\n%s", err, got)
		}
	}
	for name, engine := range map[string]string{"engine without a key": "exa", "unknown engine": "nonsense"} {
		t.Run(name, func(t *testing.T) {
			url, _ := lmStudio(t, 32768)
			modelEnv(t, url)
			t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", engine)
			t.Setenv("EXA_API_KEY", "")
			check(t)
		})
	}
	t.Run("locked key", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("uses sh")
		}
		url, _ := lmStudio(t, 32768)
		dir := modelEnv(t, url)
		ran := filepath.Join(dir, "ran")
		t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "exa")
		t.Setenv("EXA_API_KEY", "")
		t.Setenv("DRSH_TEST_RAN", ran)
		store, err := auth.Load(dir, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetService("exa", `!echo > "$DRSH_TEST_RAN"; exit 1`, agent.ExaURL); err != nil {
			t.Fatal(err)
		}
		check(t)
		if _, err := os.Stat(ran); err == nil {
			t.Error("the search key's command ran")
		}
		// The same key does stop a run's load, or this proves nothing.
		if _, err := LoadDeps(); err == nil {
			t.Error("a run's load passed with the key locked")
		}
	})
}
