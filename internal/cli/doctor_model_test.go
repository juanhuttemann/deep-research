package cli

import (
	"bytes"
	"context"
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
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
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

// The cap on the fact-check and the recheck change what a run spends: the
// model's check says how much, as the full doctor does, without a search
// (modelEnv fails on one).
func TestDoctorOnlyModelCountsChangedRequests(t *testing.T) {
	for name, c := range map[string]struct {
		calls   string
		recheck bool
		want    int
	}{
		"default":          {"", false, 0},
		"cap":              {"3", false, ui.MaxRunCalls - 5},
		"recheck":          {"", true, ui.MaxRunCalls + 1},
		"cap and recheck":  {"3", true, ui.MaxRunCalls - 4},
		"cap at the usual": {"8", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			url, _ := lmStudio(t, 32768)
			dir := modelEnv(t, url)
			store, err := auth.Load(dir, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Set(catalog.Custom, auth.Credential{Key: "k", BaseURL: url}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEEP_RESEARCH_FACT_CHECK_MAX_CALLS", c.calls)
			if c.recheck {
				t.Setenv("DEEP_RESEARCH_MODEL_RECHECK", "custom:test")
			}
			want := ""
			if c.want != 0 {
				want = callBudget(true, c.want, resolvesAt(config.Config{}))
			}
			got, err := runModelOnly(t)
			if err != nil {
				t.Fatalf("%v:\n%s", err, got)
			}
			if line := "\n  budget   " + want + "\n"; want != "" && !strings.HasSuffix(got, line) || want == "" && strings.Contains(got, "budget") {
				t.Errorf("want budget %q in:\n%s", want, got)
			}
			r, raw, err := execDoctorJSON(t, New(LoadDeps), "--only", "model")
			if _, ok := raw["budget"]; err != nil || r.Budget != want || ok != (want != "") {
				t.Errorf("err = %v, budget %q, want %q", err, r.Budget, want)
			}
		})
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

// seedBackups gives the catalog and auth.json of dir two providers on one
// server, backup-a with a key it takes and backup-b with one it refuses.
func seedBackups(t *testing.T, dir string) {
	t.Helper()
	for _, k := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(k, dir)
	}
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"b"}]}`)
	}))
	t.Cleanup(backup.Close)
	store, err := auth.Load(dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for id, key := range map[string]string{"backup-a": "good", "backup-b": "expired"} {
		base := backup.URL + "/" + id + "/v1"
		entries = append(entries, fmt.Sprintf(`{"id":%q,"name":"B","type":"openai-compat","api_endpoint":%q,"api_key":"$K","default_large_model_id":"b","models":[{"id":"b"}]}`, id, base))
		if err := store.Set(id, auth.Credential{Key: key, BaseURL: base}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(catalog.CacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(catalog.CacheDir(), "catalog.json"), []byte("["+strings.Join(entries, ",")+"]"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A backup with a rejected key was found only by the run that needed it.
func TestDoctorShowsModelFallbacks(t *testing.T) {
	url, _ := lmStudio(t, 32768)
	dir := modelEnv(t, url)
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "1")
	seedBackups(t, dir)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "backup-a,backup-b")

	got, err := runModelOnly(t)
	if err != nil {
		t.Errorf("err = %v", err)
	}
	for _, want := range []string{"\n✓ fallback backup-a: b via 127.0.0.1 answers", "\n! fallback backup-b: b via 127.0.0.1: ",
		`→ replace it with: echo "$KEY" | drsh login --provider backup-b --model b --key-stdin --keep-model`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	r, _, err := execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if err != nil || !r.Ready || r.Warnings != 1 || len(r.Checks) != 4 {
		t.Fatalf("err = %v, %+v", err, r)
	}
	if a, b := r.Checks[2], r.Checks[3]; a.Name != "fallback" || a.Warn || b.Name != "fallback" || !b.Warn || b.Fix == "" {
		t.Errorf("fallback checks = %+v, %+v", a, b)
	}
}

// The fix for a rejected backup key named login --new-key, which --provider
// ignores: it checked the rejected key again and replaced nothing.
func TestDoctorFixReplacesARejectedBackupKey(t *testing.T) {
	url, _ := lmStudio(t, 32768)
	dir := modelEnv(t, url)
	seedBackups(t, dir)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "backup-b")
	old := loadCatalog
	loadCatalog = func(context.Context) []catalog.Provider { return catalog.Cached(catalog.CacheDir()) }
	t.Cleanup(func() { loadCatalog = old })

	r, _, err := execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if err != nil {
		t.Fatal(err)
	}
	_, command, ok := strings.Cut(checkNamed(t, r, "fallback").Fix, `echo "$KEY" | drsh `)
	if !ok {
		t.Fatalf("no command in the fix: %+v", r.Checks)
	}
	if out, err := runLoginCLI(t, "good\n", strings.Fields(command)...); err != nil {
		t.Fatalf("drsh %s: %v\n%s", command, err, out)
	}
	r, _, err = execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if c := checkNamed(t, r, "fallback"); err != nil || !c.OK || c.Warn {
		t.Errorf("after the fix: err = %v, %+v", err, c)
	}
}

// A load that fails on a missing backup key is printed whole, so an address
// pasted as the backup's model showed its password and token.
func TestDoctorHidesAnAddressSetAsBackupModel(t *testing.T) {
	url, asked := lmStudio(t, 32768)
	dir := modelEnv(t, url)
	for _, k := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(k, dir)
	}
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia:https://user:dummysecret@example.invalid/model?token=dummyquery")
	check := func(what, got string) {
		t.Helper()
		if !strings.Contains(got, "nvidia has no stored API key") || !strings.Contains(got, "--provider nvidia --key-stdin --keep-model") {
			t.Errorf("%s does not say how to store the key:\n%s", what, got)
		}
		if strings.Contains(got, "dummysecret") || strings.Contains(got, "dummyquery") {
			t.Errorf("%s shows the credentials:\n%s", what, got)
		}
	}
	got, err := runModelOnly(t)
	if err == nil {
		t.Error("the text doctor passed")
	}
	check("text", got)
	r, _, err := execDoctorJSON(t, New(LoadDeps), "--only", "model")
	if err == nil || r.Ready {
		t.Errorf("err = %v, %+v", err, r)
	}
	check("JSON detail", checkNamed(t, r, "model").Detail)
	check("JSON error", r.Error)
	if a := asked(); len(a) != 0 {
		t.Errorf("the model server got %v", a)
	}
}

// Doctor and config showed the password of an address set as a backup's model
// when it had no scheme, or a comma that cut the setting in two.
func TestBackupModelAddressIsNotShown(t *testing.T) {
	url, _ := lmStudio(t, 32768)
	for name, model := range map[string]string{
		"no scheme":           "user:dummysecret@example.invalid/model",
		"comma":               "https://user:dummy,secret@example.invalid/model",
		"no scheme, comma":    "user:dummy,secret@example.invalid/model",
		"provider":            "https://user:dummy,ollama:secret@example.invalid/model",
		"no scheme, provider": "user:dummy,ollama:secret@example.invalid/model",
	} {
		t.Run(name, func(t *testing.T) {
			dir := modelEnv(t, url)
			seedBackups(t, dir)
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "backup-a:"+model)
			check := func(what, got string) {
				t.Helper()
				if got == "" || strings.Contains(got, "dummy") || strings.Contains(got, "secret") {
					t.Errorf("%s is empty or shows the password:\n%s", what, got)
				}
			}
			text, _ := runModelOnly(t)
			check("doctor", text)
			r, _, _ := execDoctorJSON(t, New(LoadDeps), "--only", "model")
			check("doctor --json", fmt.Sprintf("%+v", r))
			for _, args := range [][]string{nil, {"--json"}} {
				out, log, err := runConfig(t, args...)
				check(fmt.Sprintf("config %v", args), out+log+fmt.Sprint(err))
			}
		})
	}
}
