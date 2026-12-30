package cli

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// fallbackEnv is setupEnv with keys stored for two backups. NVIDIA's is a
// command that fails: setup only has to see that there is one.
func fallbackEnv(t *testing.T) (dir string) {
	t.Helper()
	dir, _ = setupEnv(t)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for id, c := range map[string]auth.Credential{
		catalog.NvidiaID:         {Key: "!exit 1", BaseURL: catalog.NvidiaBaseURL},
		catalog.GoogleAIStudioID: {Key: "goog-test", BaseURL: catalog.GoogleAIStudioBaseURL},
	} {
		if err := store.Set(id, c); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// setModelFallback saves list unchecked: most of these backups are on hosted
// providers.
func setModelFallback(t *testing.T, list string) (string, error) {
	t.Helper()
	return runLoginCLI(t, "", "setup", "model", "--fallback", list, "--no-check")
}

// configFiles is each file of dir with its content.
func configFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(b)
	}
	return files
}

func TestSetupModelFallbackSavesOnlyTheList(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "# mine\nconcurrency: 2 # slow box\nmodel_fallback: # backups\n  - nvidia # free\n  # later\n  - ollama:m\n\n# pages\nscraper: none\n")
	writeSetupFile(t, dir, "model.json", `{"provider":"openrouter","transport":"openai","base_url":"https://openrouter.ai/api/v1","model":"some/model"}`)
	before := configFiles(t, dir)
	for _, c := range []struct{ list, saved, says string }{
		{"nvidia, google-ai-studio", "nvidia,google-ai-studio", "model_fallback in config.yaml: some/model, then nvidia:z-ai/glm-5.3-flash, then google-ai-studio:gemini-3.5-flash"},
		{"google-ai-studio:gemini-x,ollama:qwen3:32b", "google-ai-studio:gemini-x,ollama:qwen3:32b", "some/model, then google-ai-studio:gemini-x, then ollama:qwen3:32b"},
		{"off", "off", "off in config.yaml: no backup provider is called"},
		{"None", "off", "model_fallback is off"},
	} {
		out, err := setModelFallback(t, c.list)
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.list, err, out)
		}
		if !strings.Contains(out, c.says) || strings.Contains(out, "overrides") {
			t.Errorf("%s: output:\n%s", c.list, out)
		}
		want := "# mine\nconcurrency: 2 # slow box\nmodel_fallback: \"" + c.saved + "\" # backups\n  # free\n  # later\n\n# pages\nscraper: none\n"
		after := configFiles(t, dir)
		if after["config.yaml"] != want {
			t.Errorf("%s: config.yaml:\n%s\nwant:\n%s", c.list, after["config.yaml"], want)
		}
		for _, f := range []string{"model.json", "auth.json"} {
			if after[f] != before[f] {
				t.Errorf("%s changed %s", c.list, f)
			}
		}
	}
}

func TestSetupModelFallbackRefusals(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia\n")
	const keep = "--keep-model"
	for list, want := range map[string][]string{
		"":                       {"names no provider", keep},
		" , ":                    {"names no provider", keep},
		"nvidai":                 {`"nvidai"`, "unknown provider", keep},
		"nvidia,off":             {`"off"`, "unknown provider", keep},
		"custom":                 {"no default model", keep},
		"custom:m":               {"custom has no stored API key", "drsh login --provider custom --model m --base-url <url> --key-stdin --keep-model"},
		"anthropic":              {"OpenAI-compatible providers only", keep},
		"nvidia:":                {"want <provider>", keep},
		"nvidia,openai:gpt-x":    {"openai has no stored API key", "drsh login --provider openai --model gpt-x --key-stdin --keep-model"},
		"nvidia:u:s3cret@host/v": {"an address, not a model ID"},
		"http://u:s3cret@host/v": {"unknown provider", keep},
	} {
		out, err := setModelFallback(t, list)
		if err == nil {
			t.Errorf("%q was saved:\n%s", list, out)
			continue
		}
		for _, w := range append(want, "nothing saved") {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%q: %v, want %q", list, err, w)
			}
		}
		if strings.Contains(err.Error()+out, "s3cret") {
			t.Errorf("%q: shows the password: %v", list, err)
		}
	}
	t.Setenv("OPENAI_API_KEY", "sk-or")
	if _, err := setModelFallback(t, "openrouter:"+config.DefaultModel); err == nil || !strings.Contains(err.Error(), "which runs use now") {
		t.Errorf("the model runs use as its own backup: %v", err)
	}
	t.Setenv("DEEP_RESEARCH_PROVIDER", "claude")
	if _, err := setModelFallback(t, "nvidia"); err == nil || !strings.Contains(err.Error(), "provider: claude") {
		t.Errorf("under claude: %v", err)
	}
	if got := readConfig(t, dir); got != "model_fallback: nvidia\n" {
		t.Errorf("a refusal changed config.yaml:\n%s", got)
	}
	if out, err := setModelFallback(t, "off"); err != nil {
		t.Errorf("off under claude: %v\n%s", err, out)
	}
}

// The environment's key counts for the endpoint it goes to, and no other.
func TestSetupModelFallbackTakesTheEnvironmentsKey(t *testing.T) {
	fallbackEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-or")
	if out, err := setModelFallback(t, "openrouter:some/model"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := setModelFallback(t, "openai:gpt-x"); err == nil || !strings.Contains(err.Error(), "no stored API key") {
		t.Errorf("OpenRouter's key was taken for OpenAI's: %v", err)
	}
}

// A model_fallback that stops every run is what this command is for.
func TestSetupModelFallbackRepairsABrokenList(t *testing.T) {
	dir := fallbackEnv(t)
	for _, list := range []string{"google-ai-studio", "off"} {
		writeSetupFile(t, dir, "config.yaml", "model_fallback: [nvidai, custom]\n")
		if _, err := config.LoadSettings(); err == nil {
			t.Fatal("the broken list loads")
		}
		if out, err := setModelFallback(t, list); err != nil {
			t.Errorf("%s: %v\n%s", list, err, out)
		}
		if _, err := config.Load(); err != nil {
			t.Errorf("%s: still does not load: %v", list, err)
		}
	}
}

func TestSetupModelFallbackWarnsOfAnOverride(t *testing.T) {
	dir := fallbackEnv(t)
	for _, c := range []struct{ env, list, want string }{
		{"google-ai-studio", "nvidia", "DEEP_RESEARCH_MODEL_FALLBACK=google-ai-studio"},
		{"google-ai-studio", "off", "DEEP_RESEARCH_MODEL_FALLBACK=google-ai-studio"},
		{"off", "nvidia", "DEEP_RESEARCH_MODEL_FALLBACK=off"},
		{"  ", "nvidia", "DEEP_RESEARCH_MODEL_FALLBACK is blank"},
		{"nvidia:u:s3cret@host/v", "nvidia", "DEEP_RESEARCH_MODEL_FALLBACK=nvidia:"},
		{"nvidia:z-ai/glm-5.3-flash", "nvidia", ""},
		{"none", "off", ""},
		{"  ", "off", ""},
	} {
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", c.env)
		out, err := setModelFallback(t, c.list)
		if err != nil {
			t.Fatalf("%+v: %v\n%s", c, err, out)
		}
		if !strings.Contains(out, c.want) || strings.Contains(out, "overrides") != (c.want != "") || strings.Contains(out, "s3cret") {
			t.Errorf("%+v: output:\n%s", c, out)
		}
		// What a run does, and what doctor checks, is the variable's list then.
		for _, claim := range []string{"is called", "drsh doctor"} {
			if c.want != "" && strings.Contains(out, claim) {
				t.Errorf("%+v: says %q under an override:\n%s", c, claim, out)
			}
		}
		if !strings.Contains(readConfig(t, dir), `model_fallback: "`+c.list+`"`) {
			t.Errorf("%+v: not saved:\n%s", c, readConfig(t, dir))
		}
	}
	// A .env is named as the file to edit.
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
	_ = os.Unsetenv("DEEP_RESEARCH_MODEL_FALLBACK")
	writeSetupFile(t, dir, ".env", "DEEP_RESEARCH_MODEL_FALLBACK=google-ai-studio\n")
	if out, err := setModelFallback(t, "nvidia"); err != nil || !strings.Contains(out, filepath.Join(dir, ".env")) {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestSetupModelFallbackChecksBeforeSaving: a backup that could not answer was
// saved, and a run was the first to find out.
func TestSetupModelFallbackChecksBeforeSaving(t *testing.T) {
	const refused = "check failed, nothing saved (--no-check saves without it)"
	for _, c := range []struct {
		name, key, list string
		says            []string // no refusal among them: it is saved
	}{
		{"answers", "k", "custom:served", []string{"✓ fallback custom: served via 127.0.0.1 answers"}},
		{"rejected key", "stale", "custom:served", []string{"✗ fallback custom: ", refused}},
		{"model not listed", "k", "custom:absent", []string{"✗ fallback custom: absent", refused}},
		{"unreadable key", "k", "custom:served, nvidia", []string{"✓ fallback custom: served", "✗ fallback nvidia: stored key", refused}},
	} {
		// Under a variable too, the list checked is the one being saved.
		for _, env := range []string{"", "google-ai-studio"} {
			t.Run(c.name+"/"+env, func(t *testing.T) {
				dir := fallbackEnv(t)
				t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", env)
				base, hits := modelServer(t, func() string { return "k" })
				storeKeyIn(t, dir, catalog.Custom, c.key, base)
				writeSetupFile(t, dir, "config.yaml", "concurrency: 2\n")
				before := configFiles(t, dir)
				out, err := runLoginCLI(t, "", "setup", "model", "--fallback", c.list)
				if err != nil {
					out += err.Error()
				}
				for _, want := range c.says {
					if !strings.Contains(out, want) {
						t.Errorf("output lacks %q:\n%s", want, out)
					}
				}
				if hits.Load() == 0 {
					t.Error("the backup was not asked")
				}
				if strings.Contains(out, "overrides") != (env != "") || strings.Contains(out, "drsh doctor --only model") {
					t.Errorf("output:\n%s", out)
				}
				fails := strings.Contains(strings.Join(c.says, ""), refused)
				if (err != nil) != fails {
					t.Errorf("err = %v", err)
				}
				if fails && !maps.Equal(before, configFiles(t, dir)) {
					t.Error("a failed check saved something")
				}
				if !fails && !strings.Contains(readConfig(t, dir), `model_fallback: "`+c.list+`"`) {
					t.Errorf("not saved:\n%s", readConfig(t, dir))
				}
			})
		}
	}
}

// With --no-check, and for off, no server is asked and no key's command runs.
func TestSetupModelFallbackWithoutACheck(t *testing.T) {
	for _, c := range []struct {
		saved string
		args  []string
	}{
		{"custom:absent", []string{"custom:absent", "--no-check"}},
		{"off", []string{"off"}},
		{"off", []string{"none"}},
		{"off", []string{"off", "--no-check"}},
	} {
		dir := fallbackEnv(t)
		ran := filepath.Join(t.TempDir(), "ran")
		base, hits := modelServer(t, func() string { return "k" })
		storeKeyIn(t, dir, catalog.Custom, keyCommand(ran), base)
		writeSetupFile(t, dir, "config.yaml", "model_fallback: custom:served\n")
		out, err := runLoginCLI(t, "", append([]string{"setup", "model", "--fallback"}, c.args...)...)
		if err != nil {
			t.Errorf("%q: %v\n%s", c.args, err, out)
		}
		if _, err := os.Stat(ran); err == nil || hits.Load() != 0 {
			t.Errorf("%q: something was checked", c.args)
		}
		if !strings.Contains(readConfig(t, dir), `model_fallback: "`+c.saved+`"`) {
			t.Errorf("%q: not saved:\n%s", c.args, readConfig(t, dir))
		}
		if strings.Contains(out, "drsh doctor --only model") != (c.saved != "off") {
			t.Errorf("%q: output:\n%s", c.args, out)
		}
	}
}

func TestSetupModelNoCheckNeedsFallback(t *testing.T) {
	fallbackEnv(t)
	if _, err := runLoginCLI(t, "", "setup", "model", "--no-check"); err == nil || !strings.Contains(err.Error(), "--no-check goes with --fallback") {
		t.Errorf("err = %v", err)
	}
}
