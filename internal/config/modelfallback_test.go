package config

import (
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
		{"custom provider", "", "custom:foo", "fixed endpoint"},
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
	err := missingFallbackKey(catalog.Provider{ID: "backup"}, "https://user:dummysecret@example.invalid/")
	if got := err.Error(); !strings.Contains(got, "--provider backup --model <id> --key-stdin --keep-model") || strings.Contains(got, "dummysecret") {
		t.Errorf("no default model: %v", err)
	}
}
