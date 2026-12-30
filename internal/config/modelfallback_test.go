package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

func seedFallbackKeys(t *testing.T, dir string) {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(catalog.NvidiaID, auth.Credential{Key: "nvapi-test", BaseURL: catalog.NvidiaBaseURL}); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(catalog.GoogleAIStudioID, auth.Credential{Key: "goog-test", BaseURL: catalog.GoogleAIStudioBaseURL}); err != nil {
		t.Fatal(err)
	}
}

func TestModelFallbackDefaultsAndYAML(t *testing.T) {
	dir := inspectDir(t)
	seedFallbackKeys(t, dir)

	// Default: no model fallback.
	cfg, err := Load()
	if err != nil {
		t.Fatalf("default Load: %v", err)
	}
	if len(cfg.ModelFallbacks) != 0 {
		t.Fatalf("default ModelFallbacks = %+v, want empty", cfg.ModelFallbacks)
	}

	// config.yaml list form: explicit model + provider default + dedup.
	writeFile(t, filepath.Join(dir, "config.yaml"),
		"model_fallback:\n  - nvidia:moonshotai/kimi-k3.1-pro\n  - google-ai-studio\n  - nvidia:moonshotai/kimi-k3.1-pro\n  - openrouter:openrouter/free\n")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("yaml Load: %v", err)
	}
	if len(cfg.ModelFallbacks) != 2 {
		t.Fatalf("ModelFallbacks = %+v, want 2 (duplicate and primary-duplicate skipped)", cfg.ModelFallbacks)
	}
	fb0, fb1 := cfg.ModelFallbacks[0], cfg.ModelFallbacks[1]
	if fb0.Provider != catalog.NvidiaID || fb0.Model != "moonshotai/kimi-k3.1-pro" || fb0.APIKey != "nvapi-test" {
		t.Errorf("fallback[0] = %+v", fb0)
	}
	if fb1.Provider != catalog.GoogleAIStudioID || fb1.Model != "gemini-3.5-flash" || fb1.APIKey != "goog-test" {
		t.Errorf("fallback[1] = %+v", fb1)
	}
}

func TestModelFallbackEnvOverridesAndOff(t *testing.T) {
	dir := inspectDir(t)
	seedFallbackKeys(t, dir)
	writeFile(t, filepath.Join(dir, "config.yaml"), "model_fallback: nvidia\n")

	// Environment overrides config.yaml, including colon in model ID (ollama:qwen3:32b).
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "google-ai-studio:gemini-3.5-flash, ollama:qwen3:32b")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("env Load: %v", err)
	}
	wantNames := []string{"google-ai-studio:gemini-3.5-flash", "ollama:qwen3:32b"}
	if got := cfg.ModelFallbackNames(); !slices.Equal(got, wantNames) {
		t.Fatalf("ModelFallbackNames = %v, want %v", got, wantNames)
	}
	if cfg.ModelFallbacks[1].APIKey != auth.NoKey {
		t.Errorf("ollama fallback key = %q, want %q", cfg.ModelFallbacks[1].APIKey, auth.NoKey)
	}
	if got := inspect(t).ModelFallback; !slices.Equal(got, wantNames) {
		t.Errorf("Inspect ModelFallback = %v, want %v", got, wantNames)
	}

	// "off" disables config.yaml's fallback list.
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "off")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("off Load: %v", err)
	}
	if len(cfg.ModelFallbacks) != 0 {
		t.Fatalf("off ModelFallbacks = %+v, want empty", cfg.ModelFallbacks)
	}
}

func TestModelFallbackInspectRedactsAndComparesResolved(t *testing.T) {
	dir := inspectDir(t)
	writeFile(t, filepath.Join(dir, "config.yaml"), "model_fallback: nvidia\n")
	// Explicit default model resolves to the same target: not reported as replacing file.
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia:z-ai/glm-5.3-flash")
	in := inspect(t)
	for _, e := range in.Environment {
		if e.Setting == "model_fallback" && e.Replaces != nil {
			t.Errorf("equivalent model_fallback reported as replacing: %+v", e.Replaces)
		}
	}
	// A URL with credentials pasted as a model ID is redacted in Inspect.
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia:https://user:topsecret@example.org/model")
	in = inspect(t)
	if len(in.ModelFallback) != 1 || strings.Contains(in.ModelFallback[0], "topsecret") {
		t.Errorf("Inspect ModelFallback leaked secret: %v", in.ModelFallback)
	}
}

func TestModelFallbackValidationAndKeyIsolation(t *testing.T) {
	dir := inspectDir(t)
	// OpenRouter key in env must NOT satisfy NVIDIA NIM's fallback key requirement.
	t.Setenv("OPENAI_API_KEY", "sk-openrouter-only")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "no stored API key") {
		t.Fatalf("missing fallback key err = %v, want missing stored API key", err)
	} else if want := `echo "$KEY" | drsh login --provider nvidia --model z-ai/glm-5.3-flash --key-stdin --keep-model`; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want the command %s", err, want)
	}
	// LoadSettings (used by drsh config) still succeeds without keys.
	cfg, err := LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings without fallback key: %v", err)
	}
	if got := cfg.ModelFallbackNames(); !slices.Equal(got, []string{"nvidia:z-ai/glm-5.3-flash"}) {
		t.Errorf("LoadSettings ModelFallbackNames = %v", got)
	}

	cases := []struct {
		name, yaml, env, wantSub string
	}{
		{"unknown provider", "", "does-not-exist", "unknown provider"},
		{"non-openai transport", "", "anthropic", "OpenAI-compatible"},
		{"custom without model", "", "custom", "no default model"},
		{"custom with an address", "", "custom:http://localhost:8000/v1", "not an address"},
		{"ollama without model", "", "ollama", "no default model"},
		{"empty model after colon", "", "nvidia:", "want <provider> or <provider>:<model>"},
		{"claude primary", "provider: claude\n", "nvidia", "OpenAI-compatible providers only"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := inspectDir(t)
			if tc.yaml != "" {
				writeFile(t, filepath.Join(d, "config.yaml"), tc.yaml)
			}
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", tc.env)
			_, err := LoadSettings()
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
	_ = dir
}

// The command for a missing backup key named the model as it was set, with the
// password and token of an address pasted there by mistake.
func TestMissingFallbackKeyHidesAnAddress(t *testing.T) {
	inspectDir(t)
	const bare = `echo "$KEY" | drsh login --provider nvidia --key-stdin --keep-model`
	for name, tc := range map[string]struct{ model, want string }{
		"address":           {"https://user:dummysecret@example.invalid/model?token=dummyquery", bare},
		"no scheme":         {"user:dummysecret@example.invalid/model", bare},
		"no scheme, query":  {"example.invalid/model?token=dummyquery", bare},
		"comma in password": {"https://user:dummysecret,dummyquery@example.invalid/model", bare},
		"no scheme, comma":  {"user:dummysecret,dummyquery@example.invalid/model", bare},
		"model with an @":   {"@cf/meta/llama", "--provider nvidia --model @cf/meta/llama --key-stdin --keep-model"},
		"model with a tag":  {"qwen3:32b", "--provider nvidia --model qwen3:32b --key-stdin --keep-model"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia:"+tc.model)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "nvidia has no stored API key") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want the missing key and %q", err, tc.want)
			}
			for _, secret := range []string{"dummysecret", "dummyquery"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error shows %s: %v", secret, err)
				}
			}
		})
	}
	// login needs --model for a provider with no default.
	err := missingFallbackKey(catalog.Provider{ID: "backup"}, "https://user:dummysecret@example.invalid/", true)
	if got := err.Error(); !strings.Contains(got, "--provider backup --model <id> --key-stdin --keep-model") || strings.Contains(got, "dummysecret") {
		t.Errorf("no default model: %v", err)
	}
}

// Only a model with "://" was redacted, and a comma in the password cut the
// address in two, the second half quoted as an unknown provider.
func TestModelFallbackHidesAPastedAddress(t *testing.T) {
	for i, entry := range []string{
		"nvidia:user:dummysecret@example.invalid/model",
		"nvidia:https://user:dummysecret@example.invalid/model",
		"nvidia:https://user:12,dummysecret@example.invalid/model",
		"nvidia:https://user:dummysecret,dummyquery@example.invalid/model",
		"nvidia:user:dummysecret,dummyquery@example.invalid/model",
		"nvidia:user:a,dummysecret,b@example.invalid/model",
		"nvidia:user:a,:dummysecret@example.invalid/model",
		"nvidia:user:a,dummysecret:@example.invalid/model",
		"nvidia:example.invalid/model?token=a,dummysecret",
		"nvidia:qwen3:32b,user:dummysecret@example.invalid/model",
		"nvidia:user:dummy,ollama:dummysecret@example.invalid/model",
		"nvidia:https://user:dummy,ollama:dummysecret@example.invalid/model",
		"nvidia:https://user:dummy,ollama:dummysecret@localhost",
		"nvidia:user:dummy,nvidia,ollama:dummysecret,b@example.invalid/model",
		"nvidia:user:dummy,ollama:x:dummysecret@example.invalid/model",
		"nvidia:example.invalid/model?token=a,ollama:dummysecret",
		"nvidia:user,ollama:dummysecret@example.invalid/model",
		"ollama:user:dummy,NVIDIA:dummysecret@example.invalid/model",
		":user:dummysecret@example.invalid/model",
		"user:dummysecret@example.invalid/model",
		"https://user:dummysecret@example.invalid/model",
		"https://dummysecret@example.invalid/model",
		"dummysecret@example.invalid/model",
		"dummysecret,b@example.invalid/model",
		"example.invalid/model?token=dummysecret",
	} {
		t.Run(fmt.Sprint("entry ", i), func(t *testing.T) {
			dir := inspectDir(t)
			seedFallbackKeys(t, dir)
			hidden := func(what, got string) {
				t.Helper()
				if strings.Contains(got, "dummy") {
					t.Errorf("%s: %s shows the credentials: %s", entry, what, got)
				}
			}
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", entry)
			if _, err := Load(); err != nil {
				hidden("the load error", err.Error())
			}
			if in, err := Inspect(); err != nil {
				hidden("the Inspect error", err.Error())
			} else {
				hidden("Inspect", fmt.Sprintf("%+v", in))
			}
			// The same in config.yaml, where a variable replaces it.
			writeFile(t, filepath.Join(dir, "config.yaml"), fmt.Sprintf("model_fallback: %q\n", entry))
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia")
			replaced := false
			for _, e := range inspect(t).Environment {
				if e.Setting == "model_fallback" && e.Replaces != nil {
					replaced = true
					hidden("the replaced value", e.Replaces.Value)
				}
			}
			if !replaced {
				t.Error("no replaced value")
			}
		})
	}
}

func TestModelFallbackShowsOrdinaryModels(t *testing.T) {
	dir := inspectDir(t)
	want := []string{"ollama:qwen3:32b", "nvidia:@cf/meta/llama", "google-ai-studio:claude@20250101", "ollama:qwen3:8b"}
	writeFile(t, filepath.Join(dir, "config.yaml"), "model_fallback: ollama:other:7b,nvidia:@cf/meta/llama\n")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", strings.Join(want, ","))
	in := inspect(t)
	if !slices.Equal(in.ModelFallback, want) {
		t.Errorf("ModelFallback = %v, want %v", in.ModelFallback, want)
	}
	for _, e := range in.Environment {
		if e.Setting != "model_fallback" {
			continue
		}
		if got, _ := e.Value.([]string); !slices.Equal(got, want) {
			t.Errorf("environment value = %v, want %v", e.Value, want)
		}
		if e.Replaces == nil || e.Replaces.Value != "ollama:other:7b,nvidia:@cf/meta/llama" {
			t.Errorf("replaces = %+v", e.Replaces)
		}
	}
}

func TestModelFallbackNamesAMistypedProvider(t *testing.T) {
	for entry, want := range map[string]string{
		"nvidai":                                `"nvidai": unknown provider`,
		"nvidai:https://user:dummy@example.com": `"nvidai": unknown provider`,
		"ollama:qwen3:32b,nvidai":               `"nvidai": unknown provider`,
		"ollama:qwen3:32b,nvidai:some/model:1":  `"nvidai": unknown provider`,
		"ollama:qwen3:32b,nvidai:@cf/meta/x":    `"nvidai": unknown provider`,
		"ollama:claude@1,nvidai":                `"nvidai": unknown provider`,
		"ollama:qwen3:32b,:foo":                 `":foo": want <provider>`,
		"ollama:a:1,ollama:u:dummy,b@host/m":    `entry 3 (not shown: it looks like part of an address): unknown provider`,
		"ollama:u:dummy,ollama:x@host/m":        `entry 2 (not shown: it looks like part of an address): an address is no model; want <provider>`,
	} {
		inspectDir(t)
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", entry)
		if _, err := LoadSettings(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %s", entry, err, want)
		}
	}
}

// A piece of the password that starts with a known provider was read as a
// backup of its own, and both halves of the password were shown.
func TestAddressCutBeforeAProviderIsNotShown(t *testing.T) {
	for _, scheme := range []string{"", "https://"} {
		inspectDir(t)
		raw := "nvidia:" + scheme + "user:dummy,ollama:secret@example.invalid/model"
		hidden := func(what, got string) {
			t.Helper()
			if got == "" || strings.Contains(got, "dummy") || strings.Contains(got, "secret") {
				t.Errorf("%s: %s is empty or shows the password: %s", raw, what, got)
			}
		}
		_, err := DraftModelFallback(raw)
		hidden("setup's refusal", fmt.Sprint(err))
		if err == nil {
			t.Errorf("setup takes %s", raw)
		}
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", raw)
		_, err = Load()
		hidden("the missing key", fmt.Sprint(err))
		if err == nil || !strings.Contains(err.Error(), "nvidia has no stored API key") {
			t.Errorf("err = %v, want the missing key", err)
		}
		d, err := DraftModelFallback("off")
		if err != nil || len(d.Overrides) != 1 {
			t.Fatalf("draft = %+v, %v; want one override", d, err)
		}
		hidden("the override", d.Overrides[0].Value)
	}
	const list = "nvidia,ollama:qwen3:8b,openrouter:vendor/model:free,nvidia:@cf/meta/llama"
	if got := safeModelFallback(list); got != list {
		t.Errorf("safeModelFallback(%s) = %s", list, got)
	}
}

// customBackup is the one backup of a load, which must be on the custom
// endpoint.
func customBackup(t *testing.T) (base, key string) {
	t.Helper()
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ModelFallbackNames(); !slices.Equal(got, []string{"custom:served"}) {
		t.Fatalf("ModelFallbackNames = %v", got)
	}
	return cfg.ModelFallbacks[0].BaseURL, cfg.ModelFallbacks[0].APIKey
}

func TestCustomBackupIsAtItsKeysAddress(t *testing.T) {
	inspectDir(t)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "custom:served")
	t.Setenv("OPENAI_API_KEY", "sk-env")

	// The key goes to OpenRouter, a catalog provider: no custom endpoint. The
	// settings still load, or login could not store one.
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "--provider custom --model served --base-url <url>") {
		t.Errorf("no custom endpoint: %v", err)
	}
	if _, err := LoadSettings(); err != nil {
		t.Errorf("LoadSettings: %v", err)
	}
	t.Setenv("OPENAI_BASE_URL", "http://env.invalid/v1")
	if base, key := customBackup(t); base != "http://env.invalid/v1" || key != "sk-env" {
		t.Errorf("environment's endpoint: %s, %s", base, key)
	}
	// A harness's bridge is not the user's server.
	t.Setenv("DEEP_RESEARCH_HARNESS", "Pi")
	if _, err := Load(); err == nil {
		t.Error("the harness's endpoint was taken as the custom one")
	}
}

func TestCustomBackupPrefersTheStoredEndpoint(t *testing.T) {
	dir := inspectDir(t)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "custom:served")
	t.Setenv("OPENAI_API_KEY", "sk-env")
	t.Setenv("OPENAI_BASE_URL", "http://env.invalid/v1")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(catalog.Custom, auth.Credential{Key: "stored", BaseURL: "http://stored.invalid/v1"}); err != nil {
		t.Fatal(err)
	}
	if base, key := customBackup(t); base != "http://stored.invalid/v1" || key != "stored" {
		t.Errorf("stored endpoint: %s, %s", base, key)
	}
	if got := inspect(t).ModelFallbackKeys; len(got) != 1 || got[0].Fallback != "custom:served" || got[0].Source != "auth.json" {
		t.Errorf("ModelFallbackKeys = %+v", got)
	}
	// The model runs use first is no backup of itself, another there is.
	t.Setenv("OPENAI_BASE_URL", "http://stored.invalid/v1/")
	t.Setenv("OPENAI_MODEL", "served")
	if cfg, err := Load(); err != nil || len(cfg.ModelFallbacks) != 0 {
		t.Errorf("the primary as its own backup: %+v, %v", cfg.ModelFallbacks, err)
	}
	t.Setenv("OPENAI_MODEL", "other")
	customBackup(t)
}
