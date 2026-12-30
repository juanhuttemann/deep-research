package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

// configEnv is an empty config directory, with no setting in the environment.
func configEnv(t *testing.T) string {
	t.Helper()
	dir, _ := setupEnv(t)
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "DEEP_RESEARCH_") && name != "DEEP_RESEARCH_CONFIG_DIR" {
			t.Setenv(name, "")
			_ = os.Unsetenv(name)
		}
	}
	t.Chdir(t.TempDir())
	return dir
}

// runConfig runs drsh config. The other commands' load is an error: it runs
// the commands that print the stored keys.
func runConfig(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) {
		t.Error("drsh config loaded the keys")
		return Deps{}, errors.New("loaded")
	})
	var out, log bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&log)
	cmd.SetArgs(append([]string{"config"}, args...))
	err = cmd.Execute()
	return out.String(), log.String(), err
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// configInEffect is a config directory with a value in each place one can be,
// two of them replaced by a variable.
func configInEffect(t *testing.T) string {
	t.Helper()
	dir := configEnv(t)
	put(t, filepath.Join(dir, "config.yaml"), "concurrency: 2\nmax_cost_usd: 1.5\n")
	put(t, filepath.Join(dir, ".env"), "DEEP_RESEARCH_MAX_TOKENS=5000\n")
	put(t, ".env", "SEARXNG_URL=http://localhost:1\n")
	if err := auth.SaveSelection(dir, auth.Selection{Provider: "openrouter", Transport: "openai",
		BaseURL: "https://openrouter.ai/api/v1", Model: "saved/model"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_MODEL", "env/model")
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "4")
	return dir
}

func TestConfigPrintsWhatIsInEffect(t *testing.T) {
	dir := configInEffect(t)
	out, _, err := runConfig(t)
	if err != nil {
		t.Fatalf("drsh config with no key: %v", err)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		"config directory: " + dir, "config.yaml found", "agent.yaml not there", "model.json found", "auth.json not there",
		"holds deep-research settings but is not read",
		"provider openai", "endpoint https://openrouter.ai/api/v1", "model env/model", "key none",
		"searxng_url auto", "scraper direct", "browser_path not set",
		"concurrency 4", "sub_topics 0 (the planner chooses)", "run_timeout 30m0s", "max_tokens 5000", "max_cost_usd 1.5",
		"fact_check default",
		"OPENAI_MODEL, set in the environment: openai_model = env/model; replaces saved/model in model.json",
		"DEEP_RESEARCH_CONCURRENCY, set in the environment: concurrency = 4; replaces 2 in config.yaml",
		"DEEP_RESEARCH_MAX_TOKENS, set in " + filepath.Join(dir, ".env") + ": max_tokens = 5000",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

}

func TestConfigJSON(t *testing.T) {
	dir := configInEffect(t)
	out, _, err := runConfig(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		ConfigDir string   `json:"config_dir"`
		Unread    []string `json:"unread_files"`
		Model     struct {
			Model string
			Key   struct{ Source string }
		}
		Search      map[string]any
		Run         map[string]any
		Limits      map[string]any
		App         map[string]any
		Effort      map[string]string `json:"reasoning_effort"`
		Environment []struct {
			Setting, Variable, Source string
			Value                     any
			Replaces                  *struct{ File, Value string }
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	for name, v := range map[string][2]any{
		"config_dir":            {got.ConfigDir, dir},
		"unread_files":          {len(got.Unread), 1},
		"model":                 {got.Model.Model, "env/model"},
		"key":                   {got.Model.Key.Source, "none"},
		"search.scraper":        {got.Search["scraper"], "direct"},
		"run.concurrency":       {got.Run["concurrency"], 4.0},
		"limits.max_tokens":     {got.Limits["max_tokens"], 5000.0},
		"app.fullscreen":        {got.App["fullscreen"], true},
		"reasoning_effort.plan": {got.Effort["plan"], "low"},
	} {
		if v[0] != v[1] {
			t.Errorf("%s = %v, want %v in:\n%s", name, v[0], v[1], out)
		}
	}
	if len(got.Environment) != 3 || got.Environment[0].Replaces == nil || got.Environment[0].Replaces.File != "model.json" {
		t.Errorf("environment = %+v", got.Environment)
	}
}

// Neither output holds a key or an address's credentials, and a stored
// command that prints a key is named, not run.
func TestConfigPrintsNoSecret(t *testing.T) {
	dir := configEnv(t)
	ran := filepath.Join(t.TempDir(), "ran")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("openrouter", auth.Credential{Key: "!echo hush > '" + ran + "'", BaseURL: "https://openrouter.ai/api/v1"}); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "config.yaml"), "search_engine: tavily\nfirecrawl_url: https://me:hush-file@fc.example\nexa_api_key: hush-exa-file\n")
	for k, v := range map[string]string{
		"OPENAI_API_KEY": "sk-hush-openai", "ANTHROPIC_API_KEY": "sk-hush-anthropic", "EXA_API_KEY": "hush-exa",
		"TAVILY_API_KEY": "hush-tavily", "BRAVE_API_KEY": "hush-brave", "DEGOOG_API_KEY": "hush-degoog", "FIRECRAWL_API_KEY": "hush-fc",
		"FIRECRAWL_URL": "https://me:hush,env@fc.example/v1?token=hush", "SEARXNG_URL": "http://me:hush@a:1,http://b:2",
		"DEGOOG_URL": "me:hush@degoog.example", "OPENSERP_URL": "http://hush@serp.example",
		"ANTHROPIC_BASE_URL": "https://me:hush@proxy.example",
	} {
		t.Setenv(k, v)
	}
	for _, args := range [][]string{nil, {"--json"}} {
		out, log, err := runConfig(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out+log, "hush") {
			t.Errorf("%v printed a secret:\n%s%s", args, out, log)
		}
		for _, want := range []string{"fc.example", "TAVILY_API_KEY", "ANTHROPIC_API_KEY", "auth.json"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: no %s in:\n%s", args, want, out)
			}
		}
	}
	out, _, _ := runConfig(t)
	for _, want := range []string{"auth.json (command, not run)", "openai_api_key (not used)", "exa_api_key (not used); replaces another in config.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the key command ran (stat: %v)", err)
	}
}

// With no backup there is nothing of their keys.
func TestConfigWithoutModelFallbackHasNoFallbackKeys(t *testing.T) {
	configEnv(t)
	for _, fallback := range []string{"", "off"} {
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", fallback)
		for _, args := range [][]string{nil, {"--json"}} {
			out, _, err := runConfig(t, args...)
			if err != nil || strings.Contains(out, "fallback key") || strings.Contains(out, "fallback_keys") {
				t.Errorf("model_fallback %q, %v (err %v):\n%s", fallback, args, err, out)
			}
		}
	}
}

// configWithBackups runs drsh config with three backups: a stored command's
// key, a variable's and none. The main model is elsewhere, so the variable's
// key, for OpenRouter by default, is a backup's alone. Neither a secret may be
// printed nor the command run.
func configWithBackups(t *testing.T, args ...string) string {
	t.Helper()
	dir := configEnv(t)
	ran := filepath.Join(t.TempDir(), "ran")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("nvidia", auth.Credential{Key: "!echo hush > '" + ran + "'", BaseURL: catalog.NvidiaBaseURL}); err != nil {
		t.Fatal(err)
	}
	if err := auth.SaveSelection(dir, auth.Selection{Provider: catalog.Custom, Transport: "openai", BaseURL: "https://llm.example/v1", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "sk-hush")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia:a/b,openrouter:c/d,google-ai-studio:https://me:hush@x.example/m")
	out, log, err := runConfig(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out+log, "hush") {
		t.Errorf("printed a secret:\n%s%s", out, log)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the key command ran (stat: %v)", err)
	}
	return out
}

func TestConfigNamesModelFallbackKeys(t *testing.T) {
	out := configWithBackups(t)
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		"fallback nvidia:a/b, openrouter:c/d, google-ai-studio:https://x.example/m",
		"key none fallback key nvidia:a/b: auth.json (command, not run)" +
			" fallback key openrouter:c/d: OPENAI_API_KEY, set in the environment" +
			" fallback key google-ai-studio:https://x.example/m: none",
		"OPENAI_API_KEY, set in the environment: openai_api_key",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(not used)") {
		t.Errorf("a backup's key is marked unused:\n%s", out)
	}
}

func TestConfigJSONModelFallbackKeys(t *testing.T) {
	out := configWithBackups(t, "--json")
	type key struct {
		Fallback, Source, Variable string
		Command                    bool
	}
	var got struct {
		Model struct {
			Fallback []string
			Keys     []key `json:"fallback_keys"`
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := []key{
		{Fallback: "nvidia:a/b", Source: "auth.json", Command: true},
		{Fallback: "openrouter:c/d", Source: "the environment", Variable: "OPENAI_API_KEY"},
		{Fallback: "google-ai-studio:https://x.example/m", Source: "none"},
	}
	if !slices.Equal(got.Model.Keys, want) {
		t.Errorf("fallback_keys = %+v, want %+v", got.Model.Keys, want)
	}
	if names := []string{want[0].Fallback, want[1].Fallback, want[2].Fallback}; !slices.Equal(got.Model.Fallback, names) {
		t.Errorf("fallback = %v, want %v", got.Model.Fallback, names)
	}
}

// A configuration no run could start on is an error, and stdout stays empty
// for a program that reads the JSON.
func TestConfigRefusesAnInvalidConfiguration(t *testing.T) {
	for name, c := range map[string]struct{ file, content, want string }{
		"yaml":       {"config.yaml", "openai_api_key: *sk-hush\n", "config.yaml"},
		"value":      {"config.yaml", "max_tokens: lots\n", "max_tokens"},
		"provider":   {"config.yaml", "provider: nobody\n", "provider"},
		"misplaced":  {"config.yaml", "provider: https://me:hush@proxy.example/v1\n", "provider"},
		"env file":   {".env", "OPENAI_API_KEY=\"sk-hush\nX\n", ".env"},
		"auth.json":  {"auth.json", `{"openrouter": sk-hush`, "auth.json"},
		"model.json": {"model.json", `{"model": `, "model.json"},
	} {
		t.Run(name, func(t *testing.T) {
			put(t, filepath.Join(configEnv(t), c.file), c.content)
			for _, args := range [][]string{nil, {"--json"}} {
				out, log, err := runConfig(t, args...)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("%v: error = %v, want one naming %s", args, err, c.want)
				}
				// The log ends with the error, as Cobra prints it.
				if out != "" || log == "" || strings.Contains(log, "hush") {
					t.Errorf("%v: stdout %q, stderr %q", args, out, log)
				}
			}
		})
	}
}

// Claude Code's sign-in comes before the API key, so neither the endpoint nor
// the key may read as what a run uses.
func TestConfigNamesClaudeCodeFirst(t *testing.T) {
	configEnv(t)
	t.Setenv("DEEP_RESEARCH_PROVIDER", "claude")
	t.Setenv("ANTHROPIC_API_KEY", "sk-hush")
	out, _, err := runConfig(t)
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"first Claude Code, when it is signed in", "endpoint https://api.anthropic.com (fallback)",
		"key ANTHROPIC_API_KEY, set in the environment (fallback)", "anthropic_api_key (fallback to Claude Code)"} {
		if !strings.Contains(flat, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	out, _, err = runConfig(t, "--json")
	if err != nil || !strings.Contains(out, `"claude_code_first": true`) || !strings.Contains(out, `"fallback": true`) {
		t.Errorf("--json (%v) = %s", err, out)
	}
}

// Run in the config directory, the .env is a setting's source, and neither
// output nor the load's warning on stderr may call it unread.
func TestConfigInItsOwnDirectory(t *testing.T) {
	dir := configEnv(t)
	put(t, filepath.Join(dir, ".env"), "DEEP_RESEARCH_MAX_TOKENS=5000\n")
	run := func(args ...string) (stdout, stderr string) {
		t.Helper()
		f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		previous := os.Stderr
		os.Stderr = f
		defer func() { os.Stderr = previous }()
		stdout, _, err = runConfig(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return stdout, string(b)
	}

	t.Chdir(dir)
	out, warned := run()
	if strings.Contains(out, "not read") || !strings.Contains(out, "DEEP_RESEARCH_MAX_TOKENS, set in "+filepath.Join(dir, ".env")) || warned != "" {
		t.Errorf("stderr %q, stdout:\n%s", warned, out)
	}
	out, warned = run("--json")
	if !strings.Contains(out, `"unread_files": []`) || !strings.Contains(out, `"variable": "DEEP_RESEARCH_MAX_TOKENS"`) || warned != "" {
		t.Errorf("--json: stderr %q, stdout:\n%s", warned, out)
	}

	// Another directory's is still warned about.
	t.Chdir(t.TempDir())
	put(t, ".env", "DEEP_RESEARCH_MAX_TOKENS=1\n")
	if out, warned = run(); !strings.Contains(out, "not read") || !strings.Contains(warned, "warning: ") {
		t.Errorf("stray: stderr %q, stdout:\n%s", warned, out)
	}
}
