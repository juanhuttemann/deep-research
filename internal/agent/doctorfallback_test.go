package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// keyedModels is an endpoint that lists models and refuses any key but key.
func keyedModels(t *testing.T, key string, models ...string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"data":[{"id":"%s"}]}`, strings.Join(models, `"},{"id":"`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

func diagnoseFallbacks(t *testing.T, cfg Config) (primary Check, fallbacks []Check) {
	t.Helper()
	checks := DiagnoseModel(context.Background(), cfg, func(string) {})
	for _, c := range checks {
		if c.Name == "fallback" {
			fallbacks = append(fallbacks, c)
		}
	}
	if len(fallbacks) != len(cfg.ModelFallbacks) {
		t.Fatalf("%d fallback lines for %d entries: %+v", len(fallbacks), len(cfg.ModelFallbacks), checks)
	}
	return checks[0], fallbacks
}

// brokenBackups is a primary and backups: one that passes, then one for each
// way a backup fails, in the order of the checks below.
func brokenBackups(t *testing.T) Config {
	t.Helper()
	closed := httptest.NewServer(http.NotFoundHandler())
	gone := closed.URL + "/v1"
	closed.Close()
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(busy.Close)
	return Config{OpenAIAPIKey: "main", OpenAIBaseURL: keyedModels(t, "main", "m"), OpenAIModel: "m", KeySource: "auth.json",
		ModelFallbacks: []ModelFallback{
			{Provider: "good", BaseURL: keyedModels(t, "backup", "b"), APIKey: "backup", Model: "b"},
			{Provider: "badkey", BaseURL: keyedModels(t, "backup", "b"), APIKey: "expired", Model: "b"},
			{Provider: "gone", BaseURL: gone, APIKey: "k", Model: "b"},
			{Provider: "unpulled", BaseURL: keyedModels(t, "none", "other"), APIKey: "none", Model: "b"},
			{Provider: "busy", BaseURL: busy.URL + "/v1", APIKey: "k", Model: "b"},
		}}
}

// Doctor checked only the primary model and said "ready to run" of a backup
// with a rejected key, which the run found out when it needed it.
func TestDoctorChecksEachModelFallback(t *testing.T) {
	primary, got := diagnoseFallbacks(t, brokenBackups(t))
	if !primary.OK || strings.Contains(primary.Detail, "fallback") {
		t.Errorf("primary = %+v", primary)
	}
	if want := (Check{Name: "fallback", OK: true, Detail: "good: b via 127.0.0.1 answers"}); got[0] != want {
		t.Errorf("good = %+v, want %+v", got[0], want)
	}
	for i, want := range []struct{ detail, fix string }{
		{"badkey: ", `echo "$KEY" | drsh login --provider badkey --model b --key-stdin --keep-model`},
		{"gone: ", "check that 127.0.0.1 is running"},
		{"unpulled: b is not in the model list", "pull or load the model"},
		{"busy: ", "try again later"},
	} {
		c := got[i+1]
		if !c.OK || !c.Warn || !c.Down {
			t.Errorf("%s%+v, want a warning", want.detail, c)
		}
		if !strings.HasPrefix(c.Detail, want.detail) || !strings.Contains(c.Fix, want.fix) {
			t.Errorf("%s%+v, want fix %q", want.detail, c, want.fix)
		}
	}
}

// With the primary down, nothing excuses a backup that fails too, and the
// primary's line names the one that passed.
func TestDoctorModelFallbacksWithThePrimaryDown(t *testing.T) {
	cfg := brokenBackups(t)
	cfg.OpenAIAPIKey = "expired"
	primary, got := diagnoseFallbacks(t, cfg)
	if primary.OK || !strings.HasSuffix(primary.Detail, "; its fallback good:b passed") {
		t.Errorf("primary = %+v", primary)
	}
	if !got[0].OK || got[1].OK || got[1].Down || got[1].Fix == "" {
		t.Errorf("fallbacks = %+v", got)
	}
}

// Behind a harness the primary is its bridge, which has no context to ask
// for and whose key is not looked at; a backup is called directly.
func TestDoctorReportsALocalFallbackContext(t *testing.T) {
	local, asked := modelServer(t, ollamaRoutes(4096, ""))
	cfg := Config{OpenAIAPIKey: "main", OpenAIBaseURL: keyedModels(t, "main", "m"), OpenAIModel: "m", Harness: "Pi", ModelCallTimeout: time.Second,
		ModelFallbacks: []ModelFallback{{Provider: "ollama", BaseURL: local.OpenAIBaseURL, APIKey: "none", Model: "small:3b"}}}
	primary, got := diagnoseFallbacks(t, cfg)
	c := got[0]
	if !primary.OK || !c.OK || !c.Warn || c.Down || !strings.Contains(c.Detail, "; context: 4096 tokens in Ollama: too small") ||
		!strings.Contains(c.Fix, "OLLAMA_CONTEXT_LENGTH") {
		t.Errorf("fallback = %+v", c)
	}
	// Neither request generates: one names no model, the other has no prompt.
	for _, a := range asked() {
		if strings.HasPrefix(a, "POST /v1/") && a != "POST /v1/chat/completions {}" {
			t.Errorf("asked %s", a)
		}
	}
	if want := `POST /api/generate {"model":"small:3b","stream":false}`; !slices.Contains(asked(), want) {
		t.Errorf("asked %q, want %q", asked(), want)
	}
}

// A new Ollama lists no models, which read as a server that does not say what
// it has, and a backup nobody had pulled passed.
func TestDoctorModelFallbackOnAnEmptyOllama(t *testing.T) {
	tags := func(body string) map[string]string { return map[string]string{"GET /api/tags": body} }
	for name, tc := range map[string]struct {
		routes map[string]string
		model  string
		down   bool
	}{
		"no models":            {tags(`{"models":[]}`), "small:3b", true},
		"a cloud model":        {tags(`{"models":[]}`), "big:cloud", false},
		"not Ollama":           {nil, "small:3b", false},
		"LM Studio's 200":      {tags(`{"error":"Unexpected endpoint"}`), "small:3b", false},
		"has some, not in /v1": {tags(`{"models":[{"name":"small:3b"}]}`), "small:3b", false},
	} {
		t.Run(name, func(t *testing.T) {
			local, _ := modelServer(t, tc.routes)
			cfg := Config{OpenAIAPIKey: "main", OpenAIBaseURL: keyedModels(t, "main", "m"), OpenAIModel: "m",
				ModelFallbacks: []ModelFallback{{Provider: "ollama", BaseURL: local.OpenAIBaseURL, APIKey: "none", Model: tc.model}}}
			primary, got := diagnoseFallbacks(t, cfg)
			c := got[0]
			if !primary.OK || !c.OK || c.Warn != tc.down || c.Down != tc.down || c.Missing != tc.down {
				t.Errorf("primary = %+v, fallback = %+v", primary, c)
			}
			if tc.down && (c.Detail != "ollama: small:3b is not in Ollama at 127.0.0.1, which has no models" || !strings.HasPrefix(c.Fix, "pull or load the model")) {
				t.Errorf("fallback = %+v", c)
			}
		})
	}
}

func TestDoctorModelFallbackRedactsCredentials(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer down.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	gone := strings.Replace(closed.URL, "://", "://user:hunter2secret@", 1) + "/v1"
	closed.Close()
	cfg := Config{OpenAIAPIKey: "main", OpenAIBaseURL: keyedModels(t, "main", "m"), OpenAIModel: "m",
		ModelFallbacks: []ModelFallback{
			{Provider: "a", BaseURL: strings.Replace(down.URL, "://", "://user:hunter2secret@", 1) + "/v1", APIKey: "key-topsecret", Model: "b"},
			{Provider: "b", BaseURL: gone, APIKey: "key-topsecret", Model: "http://user:hunter2secret@host/m"},
		}}
	for _, key := range []string{"main", "expired"} {
		cfg.OpenAIAPIKey = key
		primary, got := diagnoseFallbacks(t, cfg)
		for _, c := range append(got, primary) {
			if s := c.Detail + c.Fix; strings.Contains(s, "secret") {
				t.Errorf("a credential is on the line: %+v", c)
			}
		}
	}
}
