package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
)

// loginEnv isolates login from the developer's config, environment and
// Catwalk, and serves a custom OpenAI-compatible endpoint that accepts key.
func loginEnv(t *testing.T, key string) (dir, base string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	for _, k := range []string{"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL", "OPENROUTER_API_KEY",
		"OPENROUTER_BASE_URL", "OPENROUTER_MODEL", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL",
		"DEEP_RESEARCH_PROVIDER", "DEEP_RESEARCH_CLAUDE_MODEL"} {
		t.Setenv(k, "")
	}
	old := loadCatalog
	loadCatalog = func(context.Context) []catalog.Provider { return catalog.Embedded() }
	t.Cleanup(func() { loadCatalog = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen"},{"id":"other"}]}`))
	}))
	t.Cleanup(srv.Close)
	return dir, srv.URL + "/v1"
}

func runLoginCLI(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := New(func() (Deps, error) { t.Fatal("login loaded the run config"); return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestScriptedLogin(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	out, err := runLoginCLI(t, "sk-good\n", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if strings.Contains(out, "sk-good") {
		t.Errorf("output shows the key:\n%s", out)
	}
	store, _ := auth.Load(dir, nil)
	if c, ok := store.Get("custom"); !ok || c.Key != "sk-good" || c.BaseURL != base {
		t.Errorf("stored = %+v, %v", c, ok)
	}
	sel, ok, _ := auth.LoadSelection(dir)
	if !ok || sel.Model != "qwen" || sel.Transport != "openai" {
		t.Errorf("selection = %+v", sel)
	}
	if fi, err := os.Stat(filepath.Join(dir, auth.AuthFile)); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v", fi.Mode().Perm())
	}
}

// TestRejectedKeyIsNotSaved: the check runs before anything is written.
func TestRejectedKeyIsNotSaved(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	_, err := runLoginCLI(t, "sk-bad\n", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin")
	if err == nil || strings.Contains(err.Error(), "sk-bad") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, auth.AuthFile)); err == nil {
		t.Error("a rejected key was stored")
	}
}

func TestLoginWarnsWhenTheEnvironmentOverrides(t *testing.T) {
	_, base := loginEnv(t, "sk-good")
	t.Setenv("OPENAI_MODEL", "from-env")
	out, err := runLoginCLI(t, "sk-good", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin")
	if err != nil || !strings.Contains(out, "overrides") {
		t.Errorf("err = %v, out:\n%s", err, out)
	}
}

func TestLogout(t *testing.T) {
	dir, base := loginEnv(t, "k")
	if _, err := runLoginCLI(t, "k", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
		t.Fatal(err)
	}
	out, err := runLoginCLI(t, "", "logout")
	if err != nil || !strings.Contains(out, "removed the custom key") {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	store, _ := auth.Load(dir, nil)
	if len(store.Providers()) != 0 {
		t.Error("key still stored")
	}
}

func TestPickerNeedsATerminal(t *testing.T) {
	loginEnv(t, "k")
	_, err := runLoginCLI(t, "", "login")
	if err == nil || !strings.Contains(err.Error(), "--key-stdin") {
		t.Errorf("err = %v", err)
	}
}

// TestScriptedLoginResolvesACommandKey: the "!command" form is checked with
// the key it prints, not sent to the provider as typed.
func TestScriptedLoginResolvesACommandKey(t *testing.T) {
	dir, base := loginEnv(t, "sk-resolved")
	out, err := runLoginCLI(t, "!echo sk-resolved", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	store, _ := auth.Load(dir, nil)
	if c, _ := store.Get("custom"); c.Key != "!echo sk-resolved" {
		t.Errorf("stored %q, want the command itself", c.Key)
	}
}

// TestScriptedKeylessCustomLogin: the documented way to script a local
// server that takes no key.
func TestScriptedKeylessCustomLogin(t *testing.T) {
	dir, base := loginEnv(t, setup.NoKey)
	out, err := runLoginCLI(t, "\n", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	store, _ := auth.Load(dir, nil)
	if c, _ := store.Get("custom"); c.Key != setup.NoKey {
		t.Errorf("stored %q", c.Key)
	}
	if _, err := runLoginCLI(t, "", "login", "--provider", "openrouter", "--model", "x", "--key-stdin"); err == nil {
		t.Error("an empty key was accepted for a provider that needs one")
	}
}

// TestScriptedSwitchUsesTheStoredKey: switching models by script needs no
// key on stdin when one is stored; with none anywhere the check refuses.
func TestScriptedSwitchUsesTheStoredKey(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	if _, err := runLoginCLI(t, "sk-good", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
		t.Fatal(err)
	}
	out, err := runLoginCLI(t, "", "login", "--provider", "custom", "--base-url", base, "--model", "other")
	if err != nil {
		t.Fatalf("switch: %v\n%s", err, out)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel.Model != "other" {
		t.Errorf("selection = %+v", sel)
	}
	_, err = runLoginCLI(t, "", "login", "--provider", "deepseek", "--model", "deepseek-v4-pro")
	if err == nil || !strings.Contains(err.Error(), "nothing saved") {
		t.Errorf("no key anywhere: err = %v", err)
	}
}

// TestScriptedLoginRefusesAnUnlistedModel: any model ID was saved once the
// endpoint answered, over a selection that worked.
func TestScriptedLoginRefusesAnUnlistedModel(t *testing.T) {
	dir, base := loginEnv(t, setup.NoKey)
	login := func(model string) error {
		_, err := runLoginCLI(t, "\n", "login", "--provider", "custom", "--base-url", base, "--model", model, "--key-stdin")
		return err
	}
	if err := login("qwen"); err != nil {
		t.Fatal(err)
	}
	before, _, _ := auth.LoadSelection(dir)
	err := login("missing-model")
	if err == nil || !strings.Contains(err.Error(), "check failed, nothing saved: missing-model is not in the model list of 127.0.0.1, which has qwen, other;"+
		" pull or load the model on that server, or pick another with: drsh model") {
		t.Errorf("err = %v", err)
	}
	if after, ok, _ := auth.LoadSelection(dir); !ok || after != before {
		t.Errorf("selection = %+v, want %+v kept", after, before)
	}
}

// TestPickerCheckMarksAMissingModel: the picker offers to save after a
// failed check unless the error says the model is not there.
func TestPickerCheckMarksAMissingModel(t *testing.T) {
	_, base := loginEnv(t, "sk-good")
	st, err := loadLoginState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	check := pickerOptions(st, setup.Result{}).Check
	sel := auth.Selection{Provider: "custom", Transport: "openai", BaseURL: base, Model: "missing-model"}
	if _, err := check(context.Background(), sel, "sk-good"); !errors.Is(err, setup.ErrModelMissing) {
		t.Errorf("missing model: err = %v", err)
	}
	if _, err := check(context.Background(), sel, "sk-bad"); err == nil || errors.Is(err, setup.ErrModelMissing) {
		t.Errorf("rejected key: err = %v", err)
	}
}

// TestDoctorAfterTheModelIsRemoved: a model removed from its server after
// login still got "answers" from doctor.
func TestDoctorAfterTheModelIsRemoved(t *testing.T) {
	loginEnv(t, "")
	var removed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/completions"):
			// The key's check, which names no model and so runs none.
			if body, _ := io.ReadAll(r.Body); string(body) != "{}" {
				t.Errorf("asked %s for %s, want no completion", r.URL.Path, body)
			}
			w.WriteHeader(http.StatusBadRequest)
		case r.URL.Path != "/v1/models":
			http.NotFound(w, r)
		case removed.Load():
			_, _ = w.Write([]byte(`{"data":[{"id":"other"}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"},{"id":"other"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	if out, err := runLoginCLI(t, "\n", "login", "--provider", "custom", "--base-url", srv.URL+"/v1", "--model", "qwen", "--key-stdin"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	sel, key := auth.Selection{Transport: "openai", BaseURL: srv.URL + "/v1", Model: "qwen"}, setup.NoKey
	doctor := func() (string, error) {
		cfg := selectionConfig(sel, key)
		cfg.SearchEngine, cfg.Scraper = "off", "none"
		cmd := doctorOn(t, func() (Deps, error) { return Deps{Config: config.Config{Config: cfg}}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"doctor"})
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := doctor(); err != nil || !strings.Contains(out, "✓ model    127.0.0.1 lists qwen; whether a run needs a key was not verified") {
		t.Errorf("listed: err = %v\n%s", err, out)
	}
	removed.Store(true)
	out, err := doctor()
	if err == nil || !strings.Contains(out, "✗ model    qwen is not in the model list of 127.0.0.1, which has other") || !strings.Contains(out, "drsh model") {
		t.Errorf("removed: err = %v\n%s", err, out)
	}
}

// ollamaAt puts the Ollama preset at base, the test server, in place of the
// port a developer's own Ollama may be using.
func ollamaAt(t *testing.T, base string) {
	t.Helper()
	ps := catalog.Embedded()
	for i := range ps {
		if ps[i].ID == catalog.Ollama {
			ps[i].BaseURL = base
		}
	}
	loadCatalog = func(context.Context) []catalog.Provider { return ps } // loginEnv restores it
}

// storedKey is the key auth.json in dir holds for provider id.
func storedKey(t *testing.T, dir, id string) string {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := store.Get(id)
	return c.Key
}

// TestScriptedOllamaLogin: provider and model are enough, and a run then
// finds a key without OPENAI_API_KEY.
func TestScriptedOllamaLogin(t *testing.T) {
	dir, base := loginEnv(t, setup.NoKey)
	ollamaAt(t, base)
	out, err := runLoginCLI(t, "", "login", "--provider", "ollama", "--model", "qwen")
	if err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	want := auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: base, Model: "qwen", Keyless: true}
	if sel, _, _ := auth.LoadSelection(dir); sel != want {
		t.Errorf("selection = %+v, want %+v", sel, want)
	}
	if k := storedKey(t, dir, "ollama"); k != "" {
		t.Errorf("stored %q, a key nobody gave", k)
	}
	cfg, err := config.Load()
	if err != nil || cfg.OpenAIAPIKey != setup.NoKey || cfg.OpenAIBaseURL != base || cfg.OpenAIModel != "qwen" {
		t.Errorf("a run gets key %q, %s at %s (err %v)", cfg.OpenAIAPIKey, cfg.OpenAIModel, cfg.OpenAIBaseURL, err)
	}
}

// TestScriptedOllamaBaseURL: --base-url moves the preset to another address.
func TestScriptedOllamaBaseURL(t *testing.T) {
	dir, base := loginEnv(t, setup.NoKey)
	if out, err := runLoginCLI(t, "", "login", "--provider", "ollama", "--base-url", base+"/", "--model", "qwen"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel.Provider != "ollama" || sel.BaseURL != base {
		t.Errorf("selection = %+v, want ollama at %s", sel, base)
	}
}

// TestScriptedBaseURLFixedEndpoint: a provider of the catalog refuses
// --base-url before any request, the catalog's own included. It was dropped
// silently, and the key went to the provider instead of the proxy named.
func TestScriptedBaseURLFixedEndpoint(t *testing.T) {
	for _, id := range []string{catalog.OpenRouterID, catalog.AnthropicID, catalog.ClaudeSubscription} {
		t.Run(id, func(t *testing.T) {
			dir, _ := loginEnv(t, "sk-good")
			var requests, loads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
			}))
			t.Cleanup(srv.Close)
			loadCatalog = func(context.Context) []catalog.Provider {
				loads.Add(1)
				ps := catalog.Embedded()
				for i := range ps {
					ps[i].BaseURL = srv.URL
				}
				return ps
			}
			out, err := runLoginCLI(t, "sk-good\n", "login", "--provider", id, "--base-url", srv.URL+"/v1", "--model", "qwen", "--key-stdin")
			if err == nil || !strings.Contains(err.Error(), "--base-url") || !strings.Contains(err.Error(), "--provider custom") {
				t.Errorf("err = %v, want --base-url refused naming --provider custom\n%s", err, out)
			}
			if requests.Load() != 0 || loads.Load() != 0 {
				t.Errorf("%d requests and %d catalog loads before refusing, want none", requests.Load(), loads.Load())
			}
			if files, _ := os.ReadDir(dir); len(files) != 0 {
				t.Errorf("saved %v, want nothing", files)
			}
		})
	}
}

// TestScriptedOllamaKey: --key-stdin gives a proxy's key, or none when it
// is empty; without it a key already there for the address is used, whoever
// it was stored for, and never replaced by "none".
func TestScriptedOllamaKey(t *testing.T) {
	login := []string{"login", "--provider", "ollama", "--model", "qwen"}
	t.Run("stdin", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-proxy")
		ollamaAt(t, base)
		if out, err := runLoginCLI(t, "sk-proxy\n", append(login, "--key-stdin")...); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if out, err := runLoginCLI(t, "", login...); err != nil {
			t.Fatalf("again, without the key: %v\n%s", err, out)
		}
		if k := storedKey(t, dir, "ollama"); k != "sk-proxy" {
			t.Errorf("stored %q", k)
		}
	})
	t.Run("empty stdin", func(t *testing.T) {
		dir, base := loginEnv(t, setup.NoKey)
		ollamaAt(t, base)
		if out, err := runLoginCLI(t, "\n", append(login, "--key-stdin")...); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if k := storedKey(t, dir, "ollama"); k != setup.NoKey {
			t.Errorf("stored %q", k)
		}
	})
	t.Run("stored under custom", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-proxy")
		ollamaAt(t, base)
		if _, err := runLoginCLI(t, "sk-proxy", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
			t.Fatal(err)
		}
		if out, err := runLoginCLI(t, "", login...); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if k := storedKey(t, dir, "ollama"); k != "" {
			t.Errorf("stored %q under ollama, want custom's key left to serve", k)
		}
	})
	t.Run("environment", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-proxy")
		ollamaAt(t, base)
		t.Setenv("OPENAI_API_KEY", "sk-proxy")
		t.Setenv("OPENAI_BASE_URL", base)
		if out, err := runLoginCLI(t, "", login...); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if k := storedKey(t, dir, "ollama"); k != "" {
			t.Errorf("stored %q, want the environment's key left to serve", k)
		}
	})
}

// TestModelListUsesTheStoredKey: the picker's list was asked for with no key
// when one was stored, so a local server behind a key listed nothing.
func TestModelListUsesTheStoredKey(t *testing.T) {
	_, base := loginEnv(t, "sk-proxy")
	if _, err := runLoginCLI(t, "sk-proxy", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
		t.Fatal(err)
	}
	st, err := loadLoginState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "!echo sk-proxy"} {
		ids, err := modelLister(st)(context.Background(), auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: base}, key)
		if err != nil || strings.Join(ids, ",") != "qwen,other" {
			t.Errorf("key %q: models = %v, %v", key, ids, err)
		}
	}
}

// TestOllamaWithNoModels: a fresh Ollama answers with an empty list. The
// picker's list and the check before saving both say so and nothing is
// saved, where the check passed for any model ID typed. A custom endpoint
// may serve models it does not list, so there an empty list is no error.
func TestOllamaWithNoModels(t *testing.T) {
	for _, body := range []string{`{"object":"list","data":[]}`, `{"object":"list","data":null}`} {
		dir, _ := loginEnv(t, setup.NoKey)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		base := srv.URL + "/v1"
		ollamaAt(t, base)

		_, err := runLoginCLI(t, "", "login", "--provider", "ollama", "--model", "qwen")
		if err == nil || !strings.Contains(err.Error(), "no models installed") || !strings.Contains(err.Error(), "nothing saved") {
			t.Errorf("%s: login err = %v", body, err)
		}
		if _, ok, _ := auth.LoadSelection(dir); ok || storedKey(t, dir, "ollama") != "" {
			t.Errorf("%s: a failed check saved something", body)
		}
		st, err := loadLoginState(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		sel := auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: base}
		if _, err := modelLister(st)(context.Background(), sel, setup.NoKey); !errors.Is(err, errNoOllamaModels) {
			t.Errorf("%s: list err = %v, want %v", body, err, errNoOllamaModels)
		}
		if out, err := runLoginCLI(t, "\n", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
			t.Errorf("%s: custom endpoint refused: %v\n%s", body, err, out)
		}
	}
}

// TestKeylessLoginDoesNotMaskAKey: the "none" a keyless Ollama login saved
// by itself won over the key of a proxy put at the same address later, in the
// next login, the picker's list and runs. A "none" the user gave stays.
func TestKeylessLoginDoesNotMaskAKey(t *testing.T) {
	login := []string{"login", "--provider", "ollama", "--model", "qwen"}
	// keyless logs in to an Ollama without a key, which then starts asking
	// for sk-proxy at the same address.
	keyless := func(t *testing.T, args ...string) (base string) {
		t.Helper()
		loginEnv(t, "")
		var locked atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if locked.Load() && r.Header.Get("Authorization") != "Bearer sk-proxy" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
		}))
		t.Cleanup(srv.Close)
		base = srv.URL + "/v1"
		ollamaAt(t, base)
		if out, err := runLoginCLI(t, "", append(login, args...)...); err != nil {
			t.Fatalf("keyless login: %v\n%s", err, out)
		}
		locked.Store(true)
		return base
	}
	// works checks the three places that look the key up.
	works := func(t *testing.T, base string) {
		t.Helper()
		if cfg, err := config.Load(); err != nil || cfg.OpenAIAPIKey != "sk-proxy" {
			t.Errorf("a run sends %q (err %v)", cfg.OpenAIAPIKey, err)
		}
		if out, err := runLoginCLI(t, "", login...); err != nil {
			t.Errorf("login again: %v\n%s", err, out)
		}
		st, err := loadLoginState(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		sel := auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: base}
		if ids, err := modelLister(st)(context.Background(), sel, ""); err != nil || len(ids) != 1 {
			t.Errorf("the picker lists %v, %v", ids, err)
		}
	}
	t.Run("environment key", func(t *testing.T) {
		base := keyless(t)
		t.Setenv("OPENAI_BASE_URL", base)
		t.Setenv("OPENAI_API_KEY", "sk-proxy")
		works(t, base)
	})
	t.Run("key stored under custom", func(t *testing.T) {
		base := keyless(t)
		if out, err := runLoginCLI(t, "sk-proxy", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"); err != nil {
			t.Fatalf("custom login: %v\n%s", err, out)
		}
		works(t, base)
	})
	t.Run("none given on stdin", func(t *testing.T) {
		base := keyless(t, "--key-stdin")
		t.Setenv("OPENAI_BASE_URL", base)
		t.Setenv("OPENAI_API_KEY", "sk-proxy")
		if cfg, err := config.Load(); err != nil || cfg.OpenAIAPIKey != setup.NoKey {
			t.Errorf("a run sends %q (err %v), want the stored none", cfg.OpenAIAPIKey, err)
		}
	})
}

// TestLocalOllamaKeepsAProxysKey: picking the local Ollama after one behind
// a proxy at another address replaced the proxy's key with "none", so
// switching back needed the key again.
func TestLocalOllamaKeepsAProxysKey(t *testing.T) {
	dir, proxy := loginEnv(t, "sk-proxy")
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+setup.NoKey {
			t.Errorf("the local Ollama was sent %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
	}))
	t.Cleanup(local.Close)
	ollamaAt(t, local.URL+"/v1")
	runs := func(base, key string) {
		t.Helper()
		if cfg, err := config.Load(); err != nil || cfg.OpenAIBaseURL != base || cfg.OpenAIAPIKey != key {
			t.Errorf("a run sends %q to %s (err %v), want %q to %s", cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, err, key, base)
		}
	}
	atProxy := []string{"login", "--provider", "ollama", "--model", "qwen", "--base-url", proxy}
	if out, err := runLoginCLI(t, "sk-proxy", append(atProxy, "--key-stdin")...); err != nil {
		t.Fatalf("proxy login: %v\n%s", err, out)
	}
	runs(proxy, "sk-proxy")
	if out, err := runLoginCLI(t, "", "login", "--provider", "ollama", "--model", "qwen"); err != nil {
		t.Fatalf("local login: %v\n%s", err, out)
	}
	runs(local.URL+"/v1", setup.NoKey)
	if out, err := runLoginCLI(t, "", atProxy...); err != nil {
		t.Fatalf("back to the proxy: %v\n%s", err, out)
	}
	runs(proxy, "sk-proxy")
	if k := storedKey(t, dir, "ollama"); k != "sk-proxy" {
		t.Errorf("stored %q, want the proxy's key kept", k)
	}
}

// TestSetupMarksAKeylessOllama: `drsh setup` saves on its own path, and must
// mark a keyless pick as login does; one a key is there for is not marked.
func TestSetupMarksAKeylessOllama(t *testing.T) {
	for _, tc := range []struct {
		name, typed, env string
		want             bool
	}{
		{"no key", "", "", true},
		{"none typed", setup.NoKey, "", true},
		{"key typed", "sk-proxy", "", false},
		{"key in the environment", "", "sk-proxy", false},
		{"none in the environment", "", setup.NoKey, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := loginEnv(t, setup.NoKey)
			if tc.env != "" {
				t.Setenv("OPENAI_BASE_URL", base)
				t.Setenv("OPENAI_API_KEY", tc.env)
			}
			st, err := loadLoginState(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			sel := auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: base, Model: "qwen"}
			d := setupDraft{model: setup.Result{Selection: sel, Key: tc.typed}, asked: sections{model: true}}
			if err := saveSetup(io.Discard, st, d); err != nil {
				t.Fatal(err)
			}
			if got, _, _ := auth.LoadSelection(dir); got.Keyless != tc.want || got.Model != "qwen" {
				t.Errorf("saved %+v, want keyless %v", got, tc.want)
			}
		})
	}
}

// publicList serves its models to anyone and completions only with key, as a
// proxy in front of a model server can; with no key it takes any request.
func publicList(t *testing.T, key string) (base string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
		case key != "" && r.Header.Get("Authorization") != "Bearer "+key:
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// TestLoginWithAPublicModelList: a server that lists its models to anyone
// passed the check with a wrong key, which login stored, and with none.
func TestLoginWithAPublicModelList(t *testing.T) {
	for _, tc := range []struct{ name, provider, serverKey, typed, want string }{
		{"wrong key", "custom", "sk-good", "sk-bad", "refused the key"},
		{"empty key", "custom", "sk-good", "\n", "needs a key"},
		{"right key", "custom", "sk-good", "sk-good", "note: the key was not verified\n"},
		{"keyless custom", "custom", "", "\n", "note: whether a run needs a key was not verified\n"},
		{"keyless Ollama", "ollama", "", "", "note: whether a run needs a key was not verified\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := loginEnv(t, "")
			args := []string{"login", "--provider", tc.provider, "--base-url", publicList(t, tc.serverKey), "--model", "qwen"}
			if tc.typed != "" {
				args = append(args, "--key-stdin")
			}
			out, err := runLoginCLI(t, tc.typed, args...)
			saves := strings.HasPrefix(tc.want, "note: ")
			if (err == nil) != saves || !strings.Contains(out+fmt.Sprint(err), tc.want) {
				t.Errorf("err = %v, want %q in:\n%s", err, tc.want, out)
			}
			for _, f := range []string{auth.AuthFile, auth.ModelFile} {
				if _, statErr := os.Stat(filepath.Join(dir, f)); !saves && statErr == nil {
					t.Errorf("%s was written by a failed login", f)
				}
			}
		})
	}
}

// TestLoggedOutOllamaProxyIsNotKeyless: after `drsh logout ollama`, a login
// without a key passed at a proxy with a public list and marked the model
// keyless, so the serve page went on offering it. With the proxy gone, the
// same command makes the address keyless.
func TestLoggedOutOllamaProxyIsNotKeyless(t *testing.T) {
	dir, _ := loginEnv(t, "")
	var open atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen"}]}`))
		case !open.Load() && r.Header.Get("Authorization") != "Bearer sk-proxy":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	login := []string{"login", "--provider", "ollama", "--base-url", srv.URL + "/v1", "--model", "qwen"}
	if out, err := runLoginCLI(t, "sk-proxy", append(login, "--key-stdin")...); err != nil {
		t.Fatalf("login with the key: %v\n%s", err, out)
	}
	if out, err := runLoginCLI(t, "", "logout", "ollama"); err != nil {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	if _, err := runLoginCLI(t, "", login...); err == nil || !strings.Contains(err.Error(), "needs a key") {
		t.Errorf("login without the key: err = %v", err)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel.Keyless {
		t.Errorf("saved %+v as keyless", sel)
	}
	open.Store(true)
	if out, err := runLoginCLI(t, "", login...); err != nil {
		t.Fatalf("login with the proxy gone: %v\n%s", err, out)
	}
	if sel, _, _ := auth.LoadSelection(dir); !sel.Keyless {
		t.Errorf("saved %+v, want it keyless", sel)
	}
}

// TestSetupSaysTheKeyWasNotVerified: setup saves on its own path, and must
// pass the check's note on as login does.
func TestSetupSaysTheKeyWasNotVerified(t *testing.T) {
	loginEnv(t, "")
	st, err := loadLoginState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sel := auth.Selection{Provider: "custom", Transport: "openai", BaseURL: publicList(t, "sk-good"), Model: "qwen"}
	note, err := pickerOptions(st, setup.Result{}).Check(context.Background(), sel, "sk-good")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	d := setupDraft{model: setup.Result{Selection: sel, Key: "sk-good", Note: note}, asked: sections{model: true}}
	if err := saveSetup(&out, st, d); err != nil || !strings.Contains(out.String(), "note: the key was not verified\n") {
		t.Errorf("err = %v:\n%s", err, out.String())
	}
}

// backupAt adds a catalog provider "backup" at base, whose default model is
// model, and returns the bytes of a model.json holding another selection.
func backupAt(t *testing.T, dir, base, model string) (before []byte) {
	t.Helper()
	ps := append(catalog.Embedded(), catalog.Provider{ID: "backup", Name: "Backup", Transport: catalog.TransportOpenAI,
		BaseURL: base, DefaultModel: model, Models: []catalog.Model{{ID: model}}})
	loadCatalog = func(context.Context) []catalog.Provider { return ps } // loginEnv restores it
	if err := auth.SaveSelection(dir, auth.Selection{Provider: catalog.OpenRouterID, Transport: catalog.TransportOpenAI,
		BaseURL: "https://openrouter.ai/api/v1", Model: "openrouter/free"}); err != nil {
		t.Fatal(err)
	}
	return modelJSON(t, dir)
}

// modelJSON is model.json as it is on disk; nil when there is none.
func modelJSON(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, auth.ModelFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return b
}

// TestScriptedKeepModel: storing a backup provider's key made that provider
// the one runs use.
func TestScriptedKeepModel(t *testing.T) {
	login := []string{"login", "--provider", "backup", "--key-stdin", "--keep-model"}
	t.Run("stores the key only", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-good")
		before := backupAt(t, dir, base, "qwen")
		t.Setenv("OPENAI_MODEL", "from-env")
		out, err := runLoginCLI(t, "sk-good\n", login...)
		if err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if k := storedKey(t, dir, "backup"); k != "sk-good" {
			t.Errorf("stored %q", k)
		}
		if after := modelJSON(t, dir); !bytes.Equal(after, before) {
			t.Errorf("model.json = %s, want %s", after, before)
		}
		if !strings.Contains(out, "model selection is unchanged") || strings.Contains(out, "using ") || strings.Contains(out, "overrides") {
			t.Errorf("out:\n%s", out)
		}
	})
	t.Run("no selection before", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-good")
		if out, err := runLoginCLI(t, "sk-good", "login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin", "--keep-model"); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		if b := modelJSON(t, dir); b != nil || storedKey(t, dir, "custom") != "sk-good" {
			t.Errorf("model.json = %s, want none and the key stored", b)
		}
	})
	t.Run("no new key", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-good")
		before := backupAt(t, dir, base, "qwen")
		if _, err := runLoginCLI(t, "sk-good", login...); err != nil {
			t.Fatal(err)
		}
		out, err := runLoginCLI(t, "", "login", "--provider", "backup", "--keep-model")
		if err != nil || !strings.Contains(out, "nothing was stored") || !bytes.Equal(modelJSON(t, dir), before) {
			t.Errorf("err = %v, out:\n%s", err, out)
		}
	})
}

// TestScriptedKeepModelRefusals: nothing is written when the key, the
// provider or the model does not hold up.
func TestScriptedKeepModelRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, key, model, want string
		args                   []string
	}{
		{"rejected key", "sk-bad", "qwen", "nothing saved", []string{"--provider", "backup"}},
		{"default model not served", "sk-good", "gone", "nothing saved", []string{"--provider", "backup"}},
		{"given model not served", "sk-good", "qwen", "nothing saved", []string{"--provider", "backup", "--model", "gone"}},
		{"unknown provider", "sk-good", "qwen", `unknown provider "nope"`, []string{"--provider", "nope"}},
		{"no default model", "sk-good", "qwen", "needs --model", []string{"--provider", "ollama"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := loginEnv(t, "sk-good")
			before := backupAt(t, dir, base, tc.model)
			_, err := runLoginCLI(t, tc.key, append([]string{"login", "--key-stdin", "--keep-model"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, auth.AuthFile)); err == nil {
				t.Error("auth.json was written")
			}
			if after := modelJSON(t, dir); !bytes.Equal(after, before) {
				t.Errorf("model.json = %s, want %s", after, before)
			}
		})
	}
	loginEnv(t, "k")
	if _, err := runLoginCLI(t, "k", "login", "--provider", "nvidia", "--key-stdin"); err == nil || !strings.Contains(err.Error(), "needs --model") {
		t.Errorf("without --keep-model: err = %v, want --model required", err)
	}
}

// TestKeepModelLeavesTheKeptModelItsKey: auth.json holds one key per
// provider, so a key for a second custom address would take the first one's
// place and leave the kept model with none. Its own address takes a new key.
func TestKeepModelLeavesTheKeptModelItsKey(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	custom := func(base string, more ...string) error {
		_, err := runLoginCLI(t, "sk-good", append([]string{"login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"}, more...)...)
		return err
	}
	if err := custom(base); err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(base, "127.0.0.1", "localhost", 1)
	if err := custom(other, "--keep-model"); err == nil || !strings.Contains(err.Error(), "nothing saved") {
		t.Errorf("another address: err = %v, want it refused", err)
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := store.Get("custom"); c.BaseURL != base {
		t.Errorf("the key is now for %s, want %s", c.BaseURL, base)
	}
	if err := custom(base, "--keep-model"); err != nil {
		t.Errorf("the same address: %v", err)
	}
}

// TestKeepModelLeavesTheKeyInUse: only the saved selection's key was kept, so
// with the endpoint named by the environment or config.yaml a key for another
// address took its place, and runs were left with none.
func TestKeepModelLeavesTheKeyInUse(t *testing.T) {
	env := func(vars ...string) func(*testing.T, string, string) {
		return func(t *testing.T, _, base string) {
			for _, name := range vars {
				t.Setenv(name, base)
			}
		}
	}
	saved := func(provider, base string) auth.Selection {
		return auth.Selection{Provider: provider, Transport: catalog.TransportOpenAI, BaseURL: base, Model: "qwen"}
	}
	for _, tc := range []struct {
		name, provider string
		selection      auth.Selection
		choose         func(t *testing.T, dir, base string)
	}{
		{"environment", "custom", auth.Selection{}, env("OPENAI_BASE_URL")},
		{"config.yaml", "custom", auth.Selection{}, func(t *testing.T, dir, base string) {
			writeSetupFile(t, dir, "config.yaml", "openai_base_url: "+base+"\nopenai_model: qwen\n")
		}},
		{"environment over a saved selection", "custom", saved(catalog.OpenRouterID, "https://openrouter.ai/api/v1"), env("OPENAI_BASE_URL")},
		{"environment over the same provider", "custom", saved("custom", "http://127.0.0.1:1/v1"), env("OPENAI_BASE_URL")},
		{"ollama proxy", "ollama", auth.Selection{}, env("OPENAI_BASE_URL")},
		{"ollama proxy over the local one", "ollama", saved("ollama", "http://localhost:11434/v1"), env("OPENAI_BASE_URL")},
		{"claude transport", "custom", auth.Selection{}, func(t *testing.T, dir, base string) {
			t.Setenv("DEEP_RESEARCH_PROVIDER", "claude")
			env("ANTHROPIC_BASE_URL")(t, dir, base)
		}},
		{"backup key missing", "custom", auth.Selection{}, func(t *testing.T, dir, base string) {
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia")
			env("OPENAI_BASE_URL")(t, dir, base)
		}},
		{"configuration does not load", "custom", auth.Selection{}, func(t *testing.T, dir, base string) {
			t.Setenv("DEEP_RESEARCH_RUN_TIMEOUT", "soon")
			env("OPENAI_BASE_URL")(t, dir, base)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := loginEnv(t, "sk-good")
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
			if tc.selection.Model != "" {
				if err := auth.SaveSelection(dir, tc.selection); err != nil {
					t.Fatal(err)
				}
			}
			tc.choose(t, dir, base)
			login := func(base string) (string, error) {
				return runLoginCLI(t, "sk-good", "login", "--provider", tc.provider, "--base-url", base, "--model", "qwen", "--key-stdin", "--keep-model")
			}
			if out, err := login(base); err != nil {
				t.Fatalf("first login: %v\n%s", err, out)
			}
			before := authJSON(t, dir)
			out, err := login(strings.Replace(base, "127.0.0.1", "localhost", 1))
			if err == nil || !strings.Contains(err.Error(), "nothing saved") {
				t.Errorf("another address: err = %v, want it refused\n%s", err, out)
			}
			if after := authJSON(t, dir); !bytes.Equal(after, before) {
				t.Errorf("auth.json = %s, want %s", after, before)
			}
			if out, err := login(base); err != nil {
				t.Errorf("the same address: %v\n%s", err, out)
			}
		})
	}
}

// TestKeepModelLeavesAnOverriddenSelectionItsKey: the environment's endpoint
// is for this shell; the saved model needs its key again without it. A key no
// model uses may still be replaced.
func TestKeepModelLeavesAnOverriddenSelectionItsKey(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	other := strings.Replace(base, "127.0.0.1", "localhost", 1)
	login := func(base string, more ...string) error {
		_, err := runLoginCLI(t, "sk-good", append([]string{"login", "--provider", "custom", "--base-url", base, "--model", "qwen", "--key-stdin"}, more...)...)
		return err
	}
	if err := login(base); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_BASE_URL", "https://openrouter.ai/api/v1")
	if err := login(other, "--keep-model"); err == nil || !strings.Contains(err.Error(), "the saved model selection needs") {
		t.Errorf("err = %v, want the saved selection's key kept", err)
	}
	if err := os.Remove(filepath.Join(dir, auth.ModelFile)); err != nil {
		t.Fatal(err)
	}
	if err := login(other, "--keep-model"); err != nil {
		t.Errorf("a key nothing uses: %v", err)
	}
}

// storeKeyAt stores key in dir for provider at base.
func storeKeyAt(t *testing.T, dir, provider, key, base string) {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(provider, auth.Credential{Key: key, BaseURL: base}); err != nil {
		t.Fatal(err)
	}
}

// TestKeepModelLeavesABackupItsKey: only the keys of the model in use and the
// saved selection were kept, so a key for another Ollama address took the one
// a model_fallback backup used, and runs called the backup with none.
func TestKeepModelLeavesABackupItsKey(t *testing.T) {
	inYAML := func(list string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			writeSetupFile(t, dir, "config.yaml", "model_fallback: "+list+"\n")
		}
	}
	inEnv := func(list string) func(*testing.T, string) {
		return func(t *testing.T, _ string) { t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", list) }
	}
	for _, tc := range []struct {
		name, provider, home string // home is the address the backup is called at
		choose               func(t *testing.T, dir string)
		backup               string // the backup that needs the key; "" for none
		loads                bool   // whether the configuration loads with its keys
	}{
		{"config.yaml", "ollama", catalog.OllamaBaseURL, inYAML("ollama:demo"), "ollama", true},
		{"environment", "ollama", catalog.OllamaBaseURL, inEnv("ollama:demo"), "ollama", true},
		{"another backup's key missing", "ollama", catalog.OllamaBaseURL, inEnv("nvidia,ollama:demo"), "ollama", false},
		{"a custom key at the backup's address", "custom", catalog.NvidiaBaseURL, inEnv("nvidia"), "nvidia", true},
		{"no backup uses it", "ollama", catalog.OllamaBaseURL, inEnv("off"), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, other := loginEnv(t, "sk-good")
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
			t.Setenv("OPENAI_API_KEY", "sk-primary")
			storeKeyAt(t, dir, tc.provider, "sk-backup", tc.home)
			tc.choose(t, dir)
			before := authJSON(t, dir)
			out, err := runLoginCLI(t, "sk-good", "login", "--provider", tc.provider, "--base-url", other, "--model", "qwen", "--key-stdin", "--keep-model")
			if tc.backup == "" {
				if err != nil || storedKey(t, dir, tc.provider) != "sk-good" {
					t.Errorf("a key nothing uses: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "nothing saved") || !strings.Contains(err.Error(), "the model_fallback backup "+tc.backup+" needs") {
				t.Errorf("err = %v, want it refused for the backup\n%s", err, out)
			}
			if after := authJSON(t, dir); !bytes.Equal(after, before) {
				t.Errorf("auth.json = %s, want %s", after, before)
			}
			cfg, err := config.Load()
			if !tc.loads {
				if err == nil {
					t.Error("the configuration loads, so the load without keys was not tested")
				}
				return
			}
			if err != nil || len(cfg.ModelFallbacks) != 1 || cfg.ModelFallbacks[0].APIKey != "sk-backup" {
				t.Errorf("backups = %+v, %v, want the stored key", cfg.ModelFallbacks, err)
			}
		})
	}
}

// TestKeepModelRotatesABackupsKey: a new key for the backup's own address
// replaces the old one; that is how a rejected key is repaired.
func TestKeepModelRotatesABackupsKey(t *testing.T) {
	dir, _ := loginEnv(t, "")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "ollama:demo")
	storeKeyAt(t, dir, "ollama", "sk-old", catalog.OllamaBaseURL)
	st, err := loadLoginState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res := setup.Result{Key: "sk-new", Selection: auth.Selection{Provider: "ollama", Transport: catalog.TransportOpenAI,
		BaseURL: catalog.OllamaBaseURL + "/", Model: "demo"}}
	if err := saveKeyOnly(io.Discard, io.Discard, st, res); err != nil {
		t.Fatal(err)
	}
	if k := storedKey(t, dir, "ollama"); k != "sk-new" {
		t.Errorf("stored %q, want the new key", k)
	}
}

// authJSON is auth.json as it is on disk.
func authJSON(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, auth.AuthFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
