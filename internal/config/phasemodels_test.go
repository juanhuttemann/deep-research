package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

func phaseModels(t *testing.T) map[string]agent.PhaseModel {
	t.Helper()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	out := map[string]agent.PhaseModel{}
	for _, pm := range cfg.PhaseModels {
		out[pm.Phase] = pm
	}
	return out
}

func TestPhaseModelsFromFileAndEnvironment(t *testing.T) {
	dir := inspectDir(t)
	seedFallbackKeys(t, dir)
	if got := phaseModels(t); len(got) != 0 {
		t.Fatalf("default PhaseModels = %+v, want none", got)
	}
	writeFile(t, filepath.Join(dir, "config.yaml"),
		"models:\n  plan: ollama:qwen3:32b\n  analyze: nvidia\n  fact_check: nvidia\n  recheck: openrouter:openrouter/free\n")
	// The documented variable wins over the one every key has, and both over
	// the file.
	t.Setenv("DEEP_RESEARCH_MODELS_ANALYZE", "google-ai-studio")
	t.Setenv("DEEP_RESEARCH_MODELS_FACT_CHECK", "nvidia:other/model")
	t.Setenv("DEEP_RESEARCH_MODEL_FACT_CHECK", "google-ai-studio:gemini-x")
	got := phaseModels(t)
	for phase, want := range map[string]agent.ModelFallback{
		"plan":       {Provider: "ollama", Model: "qwen3:32b", APIKey: auth.NoKey},
		"analyze":    {Provider: catalog.GoogleAIStudioID, Model: "gemini-3.5-flash", APIKey: "goog-test"},
		"fact_check": {Provider: catalog.GoogleAIStudioID, Model: "gemini-x", APIKey: "goog-test"},
	} {
		if g := got[phase]; g.Provider != want.Provider || g.Model != want.Model || g.APIKey != want.APIKey || g.Main {
			t.Errorf("%s = %+v, want %+v", phase, g, want)
		}
	}
	// The main model named for a phase needs no key of its own, and still
	// turns the recheck on.
	if g := got["recheck"]; !g.Main {
		t.Errorf("recheck = %+v, want the main model", g)
	}
	if len(got) != 4 {
		t.Errorf("PhaseModels = %+v, want 4", got)
	}
}

func TestPhaseModelsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, env, value, want string }{
		"bare model":          {yaml: "models:\n  plan: gpt-6\n", want: "unknown provider"},
		"bare model, slash":   {yaml: "models:\n  plan: vendor/model:free\n", want: "unknown provider"},
		"unknown phase":       {yaml: "models:\n  factcheck: nvidia\n", want: "models.factcheck: no such phase"},
		"chat":                {yaml: "models:\n  chat: nvidia\n", want: "no such phase"},
		"unknown in the env":  {env: "DEEP_RESEARCH_MODEL_FACTCHECK", value: "nvidia", want: "DEEP_RESEARCH_MODEL_FACTCHECK: no such phase"},
		"unknown, long name":  {env: "DEEP_RESEARCH_MODELS_VISION", value: "nvidia", want: "no such phase"},
		"one for all":         {yaml: "models: nvidia\n", want: "want a model per phase"},
		"list":                {env: "DEEP_RESEARCH_MODEL_PLAN", value: "nvidia:a/b,ollama:c", want: "takes no list"},
		"claude":              {yaml: "models:\n  fact_check: anthropic:claude-opus-5-6\n", want: "no OpenAI-compatible provider"},
		"no key":              {yaml: "models:\n  fact_check: nvidia\n", want: "models.fact_check: nvidia has no stored API key"},
		"main on claude":      {yaml: "provider: claude\nmodels:\n  plan: ollama:qwen3\n", want: "OpenAI-compatible providers only"},
		"calls below":         {yaml: "fact_check_max_calls: 2\n", want: "want 0 for the default, or 3 to 8"},
		"calls above":         {env: "DEEP_RESEARCH_FACT_CHECK_MAX_CALLS", value: "9", want: "3 to 8"},
		"calls not a number":  {yaml: "fact_check_max_calls: few\n", want: "3 to 8"},
		"password in a model": {yaml: "models:\n  plan: nvidia:https://u:hush@h.example/m\n", want: "an address is no model"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			// A key for another endpoint is no key for the phase's.
			t.Setenv("OPENAI_API_KEY", "sk-openrouter-only")
			if tc.yaml != "" {
				writeFile(t, filepath.Join(dir, "config.yaml"), tc.yaml)
			}
			if tc.env != "" {
				t.Setenv(tc.env, tc.value)
			}
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "hush") {
				t.Errorf("Load = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFactCheckMaxCallsLoads(t *testing.T) {
	dir := inspectDir(t)
	writeFile(t, filepath.Join(dir, "config.yaml"), "fact_check_max_calls: 4\n")
	if cfg, err := Load(); err != nil || cfg.FactCheckMaxCalls != 4 {
		t.Errorf("file: %d, %v", cfg.FactCheckMaxCalls, err)
	}
	t.Setenv("DEEP_RESEARCH_FACT_CHECK_MAX_CALLS", "3")
	if cfg, err := Load(); err != nil || cfg.FactCheckMaxCalls != 3 {
		t.Errorf("environment: %d, %v", cfg.FactCheckMaxCalls, err)
	}
}

func TestInspectPhaseModels(t *testing.T) {
	dir := inspectDir(t)
	seedFallbackKeys(t, dir)
	writeFile(t, filepath.Join(dir, "config.yaml"), "models:\n  plan: nvidia\n  fact_check: google-ai-studio\n")
	// The same model written out replaces nothing.
	t.Setenv("DEEP_RESEARCH_MODEL_PLAN", "nvidia:z-ai/glm-5.3-flash")
	t.Setenv("DEEP_RESEARCH_MODEL_FACT_CHECK", "ollama:qwen3")
	in := inspect(t)
	if len(in.PhaseModelKeys) != 2 || in.PhaseModelKeys[0].Phase != "plan" || in.PhaseModelKeys[0].Source != agent.KeyFromLogin ||
		in.PhaseModelKeys[1].Model != "ollama:qwen3" || in.PhaseModelKeys[1].Source != KeyNone {
		t.Errorf("PhaseModelKeys = %+v", in.PhaseModelKeys)
	}
	replaced := map[string]string{}
	for _, e := range in.Environment {
		if e.Replaces != nil {
			replaced[e.Variable] = e.Replaces.Value
		}
	}
	if len(replaced) != 1 || replaced["DEEP_RESEARCH_MODEL_FACT_CHECK"] != "google-ai-studio" {
		t.Errorf("replaced = %v", replaced)
	}
}
