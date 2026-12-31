package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// write pre-creates files in dir so tests can simulate an existing setup.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestInitReportsOnlyCreatedFiles ensures `init` is honest: it must report
// exactly the files it actually created, and must not claim to have written
// files that already existed.
func TestInitReportsOnlyCreatedFiles(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()

	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	// Simulate a setup where the config dir already has its yaml files.
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "model_call_retries: 2\n")
	writeFile(t, filepath.Join(cfgDir, "agent.yaml"), "researcher_instructions: x\n")

	_, created, err := Init()
	if err != nil {
		t.Fatalf("Init: %v", err)
	}

	// The only thing init should report is the .env beside them.
	if len(created) != 1 {
		t.Fatalf("expected only 1 created file, got %d: %v", len(created), created)
	}
	if want := filepath.Join(cfgDir, ".env"); created[0] != want {
		t.Errorf("expected created[0] == %q, got %q (created = %v)", want, created[0], created)
	}
	// It must never claim to have written the already-present yaml files.
	for _, c := range created {
		if strings.HasSuffix(c, "config.yaml") || strings.HasSuffix(c, "agent.yaml") {
			t.Errorf("init must not report already-existing %q as newly created", c)
		}
	}
}

// TestInitReportsFreshCreation checks that on a clean setup `init` reports all
// the files it writes (config yaml files + .env).
func TestInitReportsFreshCreation(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()

	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	_, created, err := Init()
	if err != nil {
		t.Fatalf("Init: %v", err)
	}

	want := map[string]bool{
		filepath.Join(cfgDir, "config.yaml"): false,
		filepath.Join(cfgDir, ".env"):        false,
	}
	for _, c := range created {
		if _, ok := want[c]; ok {
			want[c] = true
		} else {
			t.Errorf("unexpected created file: %q", c)
		}
	}
	for p, seen := range want {
		if !seen {
			t.Errorf("expected init to create %q", p)
		}
	}
}

// providerEnv names the variables, outside DEEP_RESEARCH_*, that override
// the config file by design.
var providerEnv = []string{
	"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL",
	"OPENROUTER_API_KEY", "OPENROUTER_BASE_URL", "OPENROUTER_MODEL",
	"SEARXNG_URL", "FIRECRAWL_URL", "FIRECRAWL_API_KEY",
	"EXA_API_KEY", "TAVILY_API_KEY", "BRAVE_API_KEY", "LITEPARSE_PATH",
	"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL",
}

// TestMain starts the package from a clean environment. Every config.yaml key
// resolves from DEEP_RESEARCH_<KEY> over the file, so a developer who
// exported one (DEEP_RESEARCH_UPDATE_CHECK=false is a documented opt-out)
// failed every test that asserts that key's default. Matching the prefix
// rather than listing keys keeps a new key from bringing the leak back.
// Unset, not set empty: an empty variable still counts as set to
// os.LookupEnv (the max_depth fallback) and to godotenv, which never
// overrides one. Tests set what they need with t.Setenv.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); overridesConfig(k) {
			_ = os.Unsetenv(k)
		}
	}
	os.Exit(m.Run())
}

// overridesConfig reports whether an inherited variable can override the
// config file. Names match in any case: Windows looks variables up
// case-insensitively, so a deep_research_update_check set there still reaches
// Viper. On unix a lowercase name is merely unset needlessly.
func overridesConfig(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, EnvPrefix+"_") || slices.Contains(providerEnv, name)
}

// The shell's own variables are cleared by TestMain whatever case Windows
// stored them in, and nothing unrelated to the config is touched.
func TestOverridesConfigMatchesAnyCase(t *testing.T) {
	for name, want := range map[string]bool{
		"DEEP_RESEARCH_UPDATE_CHECK": true,
		"deep_research_update_check": true,
		"Deep_Research_Harness":      true,
		"OPENAI_BASE_URL":            true,
		"openai_api_key":             true,
		"DEEP_RESEARCHER":            false,
		"PATH":                       false,
		"OPENAI_ORG":                 false,
	} {
		if got := overridesConfig(name); got != want {
			t.Errorf("overridesConfig(%q) = %v, want %v", name, got, want)
		}
	}
}

// clearProviderEnv resets, within one test, the variables a test may have set
// earlier to override the file. The developer's own shell is already cleared
// by TestMain.
func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, k := range slices.Concat(providerEnv, []string{
		"DEEP_RESEARCH_SEARCH_ENGINE", "DEEP_RESEARCH_SEARCH_FALLBACK", "DEEP_RESEARCH_SCRAPER",
		"DEEP_RESEARCH_PROVIDER", "DEEP_RESEARCH_CLAUDE_MODEL", "DEEP_RESEARCH_REASONING_EFFORT",
		"DEEP_RESEARCH_REASONING_EFFORT_PLAN", "DEEP_RESEARCH_REASONING_EFFORT_ANALYZE",
		"DEEP_RESEARCH_REASONING_EFFORT_FACT_CHECK", "DEEP_RESEARCH_REASONING_EFFORT_SUMMARIZE",
		"DEEP_RESEARCH_REASONING_EFFORT_VISION",
	}) {
		t.Setenv(k, "")
	}
}

// loadIn loads a config from a temp dir holding the given config.yaml.
func loadIn(t *testing.T, yaml string) Config {
	t.Helper()
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), yaml)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

// TestSourcesPerTopicKey: the setting has always meant "sources gathered per
// sub-agent", so the key says that. The old max_depth spelling keeps working
// for config files already on disk.
func TestSourcesPerTopicKey(t *testing.T) {
	if got := loadIn(t, "sources_per_topic: 7\n").SourcesPerTopic; got != 7 {
		t.Errorf("sources_per_topic: got %d, want 7", got)
	}
	if got := loadIn(t, "max_depth: 5\n").SourcesPerTopic; got != 5 {
		t.Errorf("legacy max_depth: got %d, want 5", got)
	}
	if got := loadIn(t, "model_call_retries: 2\n").SourcesPerTopic; got != 0 {
		t.Errorf("unset: got %d, want 0 (the --mode tier decides)", got)
	}
}

// The provider settings belong in config.yaml like every other setting.
// Reading them only from the environment meant a user who wrote openai_model:
// in the natural place was silently ignored.
func TestOpenAISettingsComeFromTheConfigFile(t *testing.T) {
	cfg := loadIn(t, "openai_base_url: http://localhost:18080/v1\nopenai_model: qwen3.8-27b\n")
	if cfg.OpenAIBaseURL != "http://localhost:18080/v1" {
		t.Errorf("openai_base_url: got %q", cfg.OpenAIBaseURL)
	}
	if cfg.OpenAIModel != "qwen3.8-27b" {
		t.Errorf("openai_model: got %q", cfg.OpenAIModel)
	}
}

// The environment still wins: it is where a machine-specific override, and the
// API key, belong.
func TestEnvironmentOverridesTheConfigFile(t *testing.T) {
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"),
		"openai_base_url: http://from-file/v1\nopenai_model: from-file\n")
	t.Setenv("OPENAI_BASE_URL", "http://from-env/v1")
	t.Setenv("OPENAI_MODEL", "from-env-model")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.OpenAIBaseURL != "http://from-env/v1" || cfg.OpenAIModel != "from-env-model" {
		t.Errorf("env did not win: base=%q model=%q", cfg.OpenAIBaseURL, cfg.OpenAIModel)
	}
}

// Claude is opt-in: a checkout that names no provider keeps the
// OpenAI-compatible endpoint it always had.
func TestProviderDefaultsToOpenAI(t *testing.T) {
	cfg := loadIn(t, "")
	if cfg.Provider != "openai" {
		t.Errorf("provider: got %q, want openai", cfg.Provider)
	}
	if cfg.ClaudeModel != "claude-opus-5-5" || cfg.AnthropicBaseURL != "https://api.anthropic.com" {
		t.Errorf("claude defaults: model=%q base=%q", cfg.ClaudeModel, cfg.AnthropicBaseURL)
	}
}

// An unknown provider ran as OpenAI: "provider: anthropic" asked for
// OPENAI_API_KEY with an OpenRouter link instead of naming the typo.
func TestUnknownProviderIsAnError(t *testing.T) {
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "provider: anthropic\n")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "openai or claude") {
		t.Errorf("err = %v, want the providers there are", err)
	}
}

// The Claude settings resolve like every other key: the file holds them, the
// environment overrides them.
func TestClaudeSettingsComeFromFileAndEnv(t *testing.T) {
	cfg := loadIn(t, "provider: claude\nclaude_model: claude-sonnet-5-5\n"+
		"anthropic_api_key: sk-file\nanthropic_base_url: http://from-file\n")
	if cfg.Provider != "claude" || cfg.ClaudeModel != "claude-sonnet-5-5" ||
		cfg.AnthropicAPIKey != "sk-file" || cfg.AnthropicBaseURL != "http://from-file" {
		t.Errorf("from file: %+v", cfg.Config)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "provider: openai\nclaude_model: from-file\n")
	t.Setenv("DEEP_RESEARCH_PROVIDER", "claude")
	t.Setenv("DEEP_RESEARCH_CLAUDE_MODEL", "claude-haiku-5-5")
	t.Setenv("ANTHROPIC_API_KEY", "sk-env")
	t.Setenv("ANTHROPIC_BASE_URL", "http://from-env")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Provider != "claude" || cfg.ClaudeModel != "claude-haiku-5-5" ||
		cfg.AnthropicAPIKey != "sk-env" || cfg.AnthropicBaseURL != "http://from-env" {
		t.Errorf("env did not win: %+v", cfg.Config)
	}
}

// Hosted Firecrawl needs a bearer token, and there was no way to supply one.
func TestFirecrawlAPIKeyIsConfigurable(t *testing.T) {
	if got := loadIn(t, "firecrawl_api_key: fc-from-file\n").FirecrawlAPIKey; got != "fc-from-file" {
		t.Errorf("firecrawl_api_key from file: got %q", got)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "firecrawl_api_key: fc-from-file\n")
	t.Setenv("FIRECRAWL_API_KEY", "fc-from-env")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.FirecrawlAPIKey != "fc-from-env" {
		t.Errorf("FIRECRAWL_API_KEY should win: got %q", cfg.FirecrawlAPIKey)
	}
}

// Exa and Tavily are chosen by search_engine and scraper and take their keys
// from the usual three places; nothing changes for a config that names neither.
func TestHostedSearchSettings(t *testing.T) {
	def := loadIn(t, "model_call_retries: 2\n")
	if def.SearchEngine != "searxng" || def.Scraper != "" || !def.SearchEnabled() {
		t.Errorf("defaults changed: engine %q scraper %q enabled %v", def.SearchEngine, def.Scraper, def.SearchEnabled())
	}
	cfg := loadIn(t, "search_engine: Exa\nscraper: tavily\nexa_api_key: e-file\ntavily_api_key: t-file\n")
	if cfg.SearchEngine != "exa" || cfg.Scraper != "tavily" || cfg.ExaAPIKey != "e-file" || cfg.TavilyAPIKey != "t-file" {
		t.Errorf("file settings not read: %+v", cfg.Config)
	}
	for _, off := range []string{"search_engine: off\n", "search_engine: none\n", "searxng_url: off\n"} {
		if loadIn(t, off).SearchEnabled() {
			t.Errorf("%q left search on", off)
		}
	}

	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "search_engine: exa\nexa_api_key: e-file\n")
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "tavily")
	t.Setenv("EXA_API_KEY", "e-env")
	t.Setenv("DEEP_RESEARCH_TAVILY_API_KEY", "t-env")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SearchEngine != "tavily" || cfg.ExaAPIKey != "e-env" || cfg.TavilyAPIKey != "t-env" {
		t.Errorf("the environment should win: %+v", cfg.Config)
	}
}

// Brave's key comes from the same three places: config.yaml, then
// DEEP_RESEARCH_BRAVE_API_KEY, then BRAVE_API_KEY over both.
func TestBraveSearchSettings(t *testing.T) {
	if cfg := loadIn(t, "search_engine: Brave\nbrave_api_key: b-file\n"); cfg.SearchEngine != "brave" || cfg.BraveAPIKey != "b-file" {
		t.Errorf("file settings not read: %+v", cfg.Config)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "search_engine: brave\nbrave_api_key: b-file\n")
	t.Setenv("DEEP_RESEARCH_BRAVE_API_KEY", "b-prefixed")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BraveAPIKey != "b-prefixed" {
		t.Errorf("DEEP_RESEARCH_BRAVE_API_KEY should win over the file: %q", cfg.BraveAPIKey)
	}
	t.Setenv("BRAVE_API_KEY", "b-env")
	if cfg, err = Load(); err != nil || cfg.BraveAPIKey != "b-env" {
		t.Errorf("BRAVE_API_KEY should win: %q, %v", cfg.BraveAPIKey, err)
	}
	if o := cfg.SearchOptions(); o.Engine != "brave" || o.BraveAPIKey != "b-env" {
		t.Errorf("search options %+v", o)
	}
}

// The whole-run deadline used to be an arbitrary 10x the per-model-call
// timeout, a number unrelated to how long a plan's searches and scrapes take.
func TestRunTimeoutIsItsOwnSetting(t *testing.T) {
	if got := loadIn(t, "run_timeout: 12m\n").RunTimeout; got != 12*time.Minute {
		t.Errorf("run_timeout: got %v, want 12m", got)
	}
	if got := loadIn(t, "model_call_retries: 2\n").RunTimeout; got != 30*time.Minute {
		t.Errorf("default run_timeout: got %v, want 30m", got)
	}
}

// researcher_instructions was a required key that nothing ever read: agent.New
// builds search, analyzer, fact_checker, summarizer and planner agents only.
// A config file without it must load.
func TestAgentConfigDoesNotRequireTheDeadResearcherPrompt(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "model_call_retries: 2\n")
	writeFile(t, filepath.Join(cfgDir, "agent.yaml"), strings.Join([]string{
		"analyzer_instructions: analyze",
		"fact_checker_instructions: check",
		"summarizer_instructions: summarize",
		"search_instructions: search",
		"planner_instructions: plan",
	}, "\n")+"\n")
	if _, err := Load(); err != nil {
		t.Fatalf("Load without researcher_instructions: %v", err)
	}
}

// Settings were read from the working directory's config/ and the nearest
// .env above it, so a run inside a project took that project's
// config/config.yaml as its own and its .env's OPENAI_API_KEY over the key
// deep-research was set up with. Only the config directory is read now, and
// a project's files that hold deep-research settings are named, not dropped
// in silence.
func TestSettingsComeOnlyFromTheConfigDir(t *testing.T) {
	// Set, then unset, so the test restores it while .env can still fill it
	// in: godotenv never overrides a variable that exists, even empty.
	t.Setenv("OPENAI_MODEL", "")
	_ = os.Unsetenv("OPENAI_MODEL")
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	project := t.TempDir()
	t.Chdir(project)
	writeFile(t, filepath.Join(project, ".env"), "OPENAI_MODEL=from-the-project\nSEARXNG_URL=http://project:8888\n")
	writeFile(t, filepath.Join(project, "config", "config.yaml"), "sources_per_topic: 99\n")
	writeFile(t, filepath.Join(cfgDir, ".env"), "OPENAI_MODEL=from-the-config-dir\n")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.OpenAIModel != "from-the-config-dir" {
		t.Errorf("model = %q, want the config dir's", cfg.OpenAIModel)
	}
	if cfg.SourcesPerTopic == 99 {
		t.Error("the project's config/config.yaml was read")
	}
	if got := StrayFiles(); len(got) != 2 {
		t.Errorf("StrayFiles() = %v, want the project's config.yaml and .env", got)
	}
}

// Run in the config directory, or in the one above a config directory called
// config, a command was told that the file it had just read is not read.
func TestAFileTheLoadReadsIsNotStray(t *testing.T) {
	for file, dir := range map[string]string{".env": ".", filepath.Join("config", "config.yaml"): "config"} {
		root := t.TempDir()
		t.Chdir(root)
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", filepath.Join(root, dir))
		writeFile(t, file, "DEEP_RESEARCH_MAX_TOKENS=5000\n")
		if got := StrayFiles(); len(got) != 0 {
			t.Errorf("%s: StrayFiles() = %v, want none", file, got)
		}
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
		if got := StrayFiles(); len(got) != 1 {
			t.Errorf("%s, another config directory: StrayFiles() = %v, want it", file, got)
		}
	}
}

// A project's own .env (an API key, a database URL) is the project's, and
// must not be reported as misplaced deep-research settings.
func TestAProjectsOwnEnvIsNotStray(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, ".env", "OPENAI_API_KEY=sk-project\nDATABASE_URL=postgres://x\n# SEARXNG_URL=commented\n")
	// The deep-research repo's config/config.yaml is the embedded defaults'
	// source; running from a checkout must not warn about it.
	writeFile(t, filepath.Join("config", "config.yaml"), embeddedConfig("config.yaml"))
	if got := StrayFiles(); len(got) != 0 {
		t.Errorf("StrayFiles() = %v, want none", got)
	}
}

// init --docker writes local SearXNG settings into config.yaml (not .env),
// once, leaving an existing search choice in config.yaml and .env alone.
func TestUseLocalSearXNG(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".env"), "OPENAI_MODEL=m\n")
	writeFile(t, filepath.Join(dir, "config.yaml"), embeddedConfig("config.yaml"))
	for i, want := range []bool{true, false} {
		wrote, err := UseLocalSearXNG(dir)
		if err != nil || wrote != want {
			t.Fatalf("call %d: wrote=%v err=%v, want %v", i+1, wrote, err, want)
		}
	}
	envBytes, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if string(envBytes) != "OPENAI_MODEL=m\n" {
		t.Errorf(".env modified: %q", envBytes)
	}
	cfgBytes, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	for _, want := range []string{"search_engine: \"searxng\"", "searxng_url: \"" + LocalSearXNG + "\""} {
		if !strings.Contains(string(cfgBytes), want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, cfgBytes)
		}
	}

	// An existing explicit search_engine in config.yaml is left alone.
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "config.yaml"), "search_engine: exa\n")
	if wrote, err := UseLocalSearXNG(other); err != nil || wrote {
		t.Fatalf("existing search_engine: wrote=%v err=%v, want false", wrote, err)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "config.yaml")); string(b) != "search_engine: exa\n" {
		t.Errorf("existing search_engine overwritten: %q", b)
	}
}

// PointsAtLocalSearXNG tells init --docker's own settings from another
// search choice, so a re-run can say which it found.
func TestPointsAtLocalSearXNG(t *testing.T) {
	cases := map[string]bool{
		"":                                     false,
		"search_engine: searxng\n":             false,
		"searxng_url: http://localhost:8888\n": true,
		"search_engine: SearXNG\nsearxng_url: http://localhost:8888/\n": true,
		"search_engine: exa\nsearxng_url: http://localhost:8888\n":      false,
		"searxng_url: http://searx.example:8080\n":                      false,
	}
	for body, want := range cases {
		dir := t.TempDir()
		if body != "" {
			writeFile(t, filepath.Join(dir, "config.yaml"), body)
		}
		if got, err := PointsAtLocalSearXNG(dir); err != nil || got != want {
			t.Errorf("config.yaml %q: got %v err %v, want %v", body, got, err, want)
		}
	}
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "config.yaml"), "search_engine: [\n")
	if _, err := PointsAtLocalSearXNG(bad); err == nil {
		t.Error("unparsable config.yaml: no error")
	}
}

// Reasoning effort lowers only the phases accuracy does not rest on, unless
// told otherwise: the analysis, the fact-check and the report keep the
// provider's default.
func TestReasoningEffortDefaults(t *testing.T) {
	got := loadIn(t, "").Effort
	want := agent.Effort{Plan: "low", Clarify: "low", FollowUp: "low", Vision: "low", Chat: "medium"}
	if got != want {
		t.Errorf("effort = %+v, want %+v", got, want)
	}
}

// Each phase is set on its own, from the file or the environment, and a file
// naming one phase keeps the others' defaults: a config.yaml on disk replaces
// the embedded one whole.
func TestReasoningEffortComesFromFileAndEnv(t *testing.T) {
	// config.yaml alone overrides the embedded follow_up default (low).
	if got := loadIn(t, "reasoning_effort:\n  follow_up: high\n").Effort.FollowUp; got != "high" {
		t.Errorf("config.yaml follow_up = %q, want high", got)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"),
		"reasoning_effort:\n  follow_up: medium\n  analyze: Medium\n  fact_check: high\n  summarize: low\n")
	t.Setenv("DEEP_RESEARCH_REASONING_EFFORT_FACT_CHECK", "low")
	t.Setenv("DEEP_RESEARCH_REASONING_EFFORT_PLAN", "default")
	t.Setenv("DEEP_RESEARCH_REASONING_EFFORT_FOLLOW_UP", "minimal")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := agent.Effort{Clarify: "low", FollowUp: "minimal", Analyze: "medium", FactCheck: "low", Summarize: "low", Vision: "low", Chat: "medium"}
	if cfg.Effort != want {
		t.Errorf("effort = %+v, want %+v", cfg.Effort, want)
	}
}

// The vision effort takes all three channels, the environment over the file
// over the built-in low.
func TestVisionEffortComesFromDefaultFileAndEnv(t *testing.T) {
	if got := loadIn(t, "").Effort.Vision; got != "low" {
		t.Errorf("built-in vision effort = %q, want low", got)
	}
	const file = "reasoning_effort:\n  vision: high\n"
	if got := loadIn(t, file).Effort.Vision; got != "high" {
		t.Errorf("config.yaml vision effort = %q, want high", got)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), file)
	t.Setenv("DEEP_RESEARCH_REASONING_EFFORT_VISION", "medium")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Effort.Vision; got != "medium" {
		t.Errorf("vision effort from the environment = %q, want medium", got)
	}
}

// A level or a phase the tool does not know is an error naming it, not a
// setting quietly ignored; so is one level for every phase.
func TestReasoningEffortRejectsWhatItCannotUse(t *testing.T) {
	for _, c := range []struct{ yaml, env, want string }{
		{yaml: "reasoning_effort:\n  analyze: hgih\n", want: `reasoning_effort.analyze (DEEP_RESEARCH_REASONING_EFFORT_ANALYZE): "hgih"`},
		{yaml: "reasoning_effort:\n  analyse: low\n", want: "reasoning_effort.analyse: no such phase"},
		{yaml: "reasoning_effort: low\n", want: "give a level per phase"},
		{env: "low", want: "give a level per phase"},
		{yaml: "reasoning_effort:\n  analyze: [high]\n", want: "reasoning_effort.analyze"},
		{yaml: "reasoning_effort:\n  analyze: 2\n", want: "reasoning_effort.analyze"},
		{yaml: "reasoning_effort: false\n", want: "want a level per phase"},
	} {
		clearProviderEnv(t)
		cfgDir := t.TempDir()
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
		writeFile(t, filepath.Join(cfgDir, "config.yaml"), c.yaml)
		t.Setenv("DEEP_RESEARCH_REASONING_EFFORT", c.env)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("yaml %q env %q: err = %v, want %q", c.yaml, c.env, err, c.want)
		}
	}
}

// sub_topics and follow_ups shape the plan, so they take all three channels
// every key does: the embedded default, config.yaml and the environment.
func TestBreadthAndFollowUpKeys(t *testing.T) {
	cfg := loadIn(t, "model_call_retries: 2\n")
	if cfg.SubTopics != 0 || cfg.NoFollowUps {
		t.Errorf("defaults: sub_topics %d, follow-ups off=%v; want 0 and on", cfg.SubTopics, cfg.NoFollowUps)
	}
	cfg = loadIn(t, "sub_topics: 5\nfollow_ups: false\n")
	if cfg.SubTopics != 5 || !cfg.NoFollowUps {
		t.Errorf("config.yaml: sub_topics %d, follow-ups off=%v; want 5 and off", cfg.SubTopics, cfg.NoFollowUps)
	}
	if got := loadIn(t, "sub_topics: -3\n").SubTopics; got != 0 {
		t.Errorf("negative sub_topics: got %d, want 0 (the planner chooses)", got)
	}
	t.Setenv("DEEP_RESEARCH_SUB_TOPICS", "2")
	t.Setenv("DEEP_RESEARCH_FOLLOW_UPS", "true")
	cfg = loadIn(t, "sub_topics: 5\nfollow_ups: false\n")
	if cfg.SubTopics != 2 || cfg.NoFollowUps {
		t.Errorf("env: sub_topics %d, follow-ups off=%v; want 2 and on", cfg.SubTopics, cfg.NoFollowUps)
	}
}

// resolve_conflicts takes all three channels, and a value it does not know is
// refused rather than read as auto.
func TestResolveConflictsKey(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").ResolveConflicts; got != "" {
		t.Errorf("default = %q, want auto", got)
	}
	if got := loadIn(t, "resolve_conflicts: on\n").ResolveConflicts; got != "on" { // YAML reads a bare on as text or a boolean
		t.Errorf("config.yaml on = %q", got)
	}
	if got := loadIn(t, "resolve_conflicts: off\n").ResolveConflicts; got != "off" {
		t.Errorf("config.yaml off = %q", got)
	}
	t.Setenv("DEEP_RESEARCH_RESOLVE_CONFLICTS", "off")
	if got := loadIn(t, "resolve_conflicts: on\n").ResolveConflicts; got != "off" {
		t.Errorf("env = %q, want off", got)
	}
	t.Setenv("DEEP_RESEARCH_RESOLVE_CONFLICTS", "sometimes")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "resolve_conflicts") {
		t.Errorf("err = %v, want the key named", err)
	}
}

// academic takes all three channels, and a value it does not know is refused
// rather than read as auto.
func TestAcademicKey(t *testing.T) {
	for file, want := range map[string]string{"": "", "academic: auto\n": "", "academic: on\n": "on", "academic: off\n": "off", embeddedConfig("config.yaml"): ""} {
		if got := loadIn(t, file).Academic; got != want {
			t.Errorf("config.yaml %.20q = %q, want %q", file, got, want)
		}
	}
	t.Setenv("DEEP_RESEARCH_ACADEMIC", "off")
	if got := loadIn(t, "academic: on\n").Academic; got != "off" {
		t.Errorf("env = %q, want off", got)
	}
	t.Setenv("DEEP_RESEARCH_ACADEMIC", "sometimes")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "academic") {
		t.Errorf("err = %v, want the key named", err)
	}
}

// unpaywall_email comes through every channel, empty by default, reaches the
// search options, and is never shown by drsh config.
func TestUnpaywallEmailKey(t *testing.T) {
	for _, k := range []string{"UNPAYWALL_EMAIL", "DEEP_RESEARCH_UNPAYWALL_EMAIL"} {
		t.Setenv(k, "")
	}
	for _, file := range []string{"", embeddedConfig("config.yaml")} {
		if got := loadIn(t, file).SearchOptions().UnpaywallEmail; got != "" {
			t.Errorf("default = %q, want none", got)
		}
	}
	if got := loadIn(t, "unpaywall_email: file@lab.example\n").SearchOptions().UnpaywallEmail; got != "file@lab.example" {
		t.Errorf("config.yaml = %q", got)
	}
	for _, k := range []string{"UNPAYWALL_EMAIL", "DEEP_RESEARCH_UNPAYWALL_EMAIL"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "env@lab.example")
			if got := loadIn(t, "unpaywall_email: file@lab.example\n").UnpaywallEmail; got != "env@lab.example" {
				t.Errorf("got %q, want the environment's", got)
			}
			in, err := Inspect()
			if err != nil {
				t.Fatal(err)
			}
			if out, _ := json.Marshal(in); strings.Contains(string(out), "lab.example") || !strings.Contains(string(out), k) {
				t.Errorf("drsh config names the address, or not its variable:\n%s", out)
			}
		})
	}
}

// update_check takes all three channels: on by default, off from
// config.yaml, and the environment over the file either way.
func TestUpdateCheckKey(t *testing.T) {
	if loadIn(t, "model_call_retries: 2\n").NoUpdateCheck {
		t.Error("default: update check off, want on")
	}
	if !loadIn(t, "update_check: false\n").NoUpdateCheck {
		t.Error("config.yaml update_check: false: check still on")
	}
	t.Setenv("DEEP_RESEARCH_UPDATE_CHECK", "true")
	if loadIn(t, "update_check: false\n").NoUpdateCheck {
		t.Error("env true over config.yaml false: check off, want on")
	}
	t.Setenv("DEEP_RESEARCH_UPDATE_CHECK", "false")
	if !loadIn(t, "model_call_retries: 2\n").NoUpdateCheck {
		t.Error("env false: check still on")
	}
}

// fullscreen takes all three channels: on by default, off from config.yaml,
// and the environment over the file either way.
func TestFullscreenKey(t *testing.T) {
	if loadIn(t, "model_call_retries: 2\n").Inline {
		t.Error("default: inline, want fullscreen")
	}
	if !loadIn(t, "fullscreen: false\n").Inline {
		t.Error("config.yaml fullscreen: false: still fullscreen")
	}
	t.Setenv("DEEP_RESEARCH_FULLSCREEN", "true")
	if loadIn(t, "fullscreen: false\n").Inline {
		t.Error("env true over config.yaml false: inline, want fullscreen")
	}
	t.Setenv("DEEP_RESEARCH_FULLSCREEN", "false")
	if !loadIn(t, "model_call_retries: 2\n").Inline {
		t.Error("env false: still fullscreen")
	}
}

// live_runs takes all three channels: off by default, on from config.yaml,
// and the environment over the file either way.
func TestLiveRunsKey(t *testing.T) {
	if loadIn(t, "model_call_retries: 2\n").LiveRuns {
		t.Error("default: live runs on, want off")
	}
	if !loadIn(t, "live_runs: true\n").LiveRuns {
		t.Error("config.yaml live_runs: true: still off")
	}
	t.Setenv("DEEP_RESEARCH_LIVE_RUNS", "false")
	if loadIn(t, "live_runs: true\n").LiveRuns {
		t.Error("env false over config.yaml true: on, want off")
	}
	t.Setenv("DEEP_RESEARCH_LIVE_RUNS", "true")
	if !loadIn(t, "model_call_retries: 2\n").LiveRuns {
		t.Error("env true: still off")
	}
}

// pdf_font takes all three channels: none by default, a list (or one path)
// from config.yaml, and the environment's path list over the file, with ~
// expanded and a space inside a path kept.
func TestPDFFontKey(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").PDFFonts; len(got) != 0 {
		t.Errorf("default: %q, want none", got)
	}
	home, _ := os.UserHomeDir()
	got := loadIn(t, "pdf_font:\n  - ~/fonts/My Font.ttf\n  - /usr/share/fonts/b.ttc\n").PDFFonts
	if want := []string{filepath.Join(home, "fonts/My Font.ttf"), "/usr/share/fonts/b.ttc"}; !slices.Equal(got, want) {
		t.Errorf("config.yaml list: %q, want %q", got, want)
	}
	if got := loadIn(t, "pdf_font: /one/font.ttf\n").PDFFonts; !slices.Equal(got, []string{"/one/font.ttf"}) {
		t.Errorf("config.yaml string: %q", got)
	}
	t.Setenv("DEEP_RESEARCH_PDF_FONT", "/env/a b.ttf"+string(os.PathListSeparator)+"/env/c.otf")
	if got := loadIn(t, "pdf_font: /one/font.ttf\n").PDFFonts; !slices.Equal(got, []string{"/env/a b.ttf", "/env/c.otf"}) {
		t.Errorf("env over config.yaml: %q", got)
	}
}

// The harness is set by the program drsh runs inside, through the
// environment; config.yaml takes it too, and drsh alone has none.
func TestHarnessKey(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").Harness; got != "" {
		t.Errorf("default: harness %q, want none", got)
	}
	if got := loadIn(t, "harness: Pi\n").Harness; got != "Pi" {
		t.Errorf("config.yaml: harness %q, want Pi", got)
	}
	t.Setenv("DEEP_RESEARCH_HARNESS", "Other")
	t.Setenv("DEEP_RESEARCH_UPSTREAM_ENDPOINT", "https://api.example.com/v1")
	t.Setenv("DEEP_RESEARCH_UPSTREAM_TRANSPORT", "openai-completions")
	got := loadIn(t, "harness: Pi\n")
	if got.Harness != "Other" || got.UpstreamEndpoint != "https://api.example.com/v1" || got.UpstreamTransport != "openai-completions" {
		t.Errorf("env over config.yaml: %+v", got)
	}
}

// harness_costs takes the three channels, and is off by default: only the
// harness knows whether it prices its calls.
func TestHarnessCostsKey(t *testing.T) {
	if loadIn(t, "harness: Pi\n").HarnessCosts {
		t.Error("default: harness_costs is on")
	}
	if !loadIn(t, "harness_costs: true\n").HarnessCosts {
		t.Error("config.yaml: harness_costs: true: still off")
	}
	t.Setenv("DEEP_RESEARCH_HARNESS_COSTS", "false")
	if loadIn(t, "harness_costs: true\n").HarnessCosts {
		t.Error("env false over config.yaml: still on")
	}
	t.Setenv("DEEP_RESEARCH_HARNESS_COSTS", "true")
	if !loadIn(t, "harness_costs: false\n").HarnessCosts {
		t.Error("env true over config.yaml: still off")
	}
}

// report_pages takes the three channels; beside report_words it is refused
// at load, naming both keys, since a report takes one length.
func TestReportPagesKey(t *testing.T) {
	if got := loadIn(t, "report_pages: 10\n").Report; got != (agent.ReportSpec{Pages: 10}) {
		t.Errorf("config.yaml: report %+v, want 10 pages", got)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_PAGES", "15")
	if got := loadIn(t, "report_pages: 10\n").Report; got != (agent.ReportSpec{Pages: 15}) {
		t.Errorf("env: report %+v, want 15 pages", got)
	}
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "report_words: 1000\n")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "report_words and report_pages") {
		t.Errorf("words and pages loaded: %v", err)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_PAGES", "21")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "pages 21") {
		t.Errorf("21 pages loaded: %v", err)
	}
}

// The report keys take the three channels too, are stored normalized (the
// standard report is the zero spec whichever channel named it), and a
// misspelt format fails the load rather than a run.
func TestReportKeys(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").Report; got != (agent.ReportSpec{}) {
		t.Errorf("defaults: report %+v, want the zero (standard) spec", got)
	}
	want := agent.ReportSpec{Format: "brief", Words: 400, Tables: "none"}
	if got := loadIn(t, "report_format: Brief\nreport_words: 400\nreport_tables: none\n").Report; got != want {
		t.Errorf("config.yaml: report %+v, want %+v", got, want)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_FORMAT", "table")
	t.Setenv("DEEP_RESEARCH_REPORT_TABLES", "auto")
	if got := loadIn(t, "report_format: brief\nreport_tables: none\n").Report; got != (agent.ReportSpec{Format: "table"}) {
		t.Errorf("env: report %+v, want table with the format's tables", got)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_IMAGES", "on")
	if got := loadIn(t, "report_images: \"off\"\n").Report; !got.Images {
		t.Errorf("env DEEP_RESEARCH_REPORT_IMAGES=on: report %+v, want Images=true", got)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_IMAGES", "maybe")
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "model_call_retries: 2\n")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "report_images") {
		t.Errorf("invalid report_images loaded: %v", err)
	}
	t.Setenv("DEEP_RESEARCH_REPORT_IMAGES", "")
	t.Setenv("DEEP_RESEARCH_REPORT_FORMAT", "breif")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "breif") {
		t.Errorf("a misspelt format loaded: %v", err)
	}
}

// An instant run's answer call has its own reasoning effort, and the
// answerer its own instructions.
func TestAnswerEffortAndInstructions(t *testing.T) {
	clearProviderEnv(t)
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("DEEP_RESEARCH_REASONING_EFFORT_ANSWER", "low")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Effort.Answer != "low" || cfg.AnswererInstructions == "" {
		t.Errorf("answer effort %q, answerer instructions %d bytes", cfg.Effort.Answer, len(cfg.AnswererInstructions))
	}
}

// The PDF reader's three settings come from the embedded defaults, then
// config.yaml, then DEEP_RESEARCH_<KEY>, and the path from LITEPARSE_PATH
// over all of them. Unset, the path is empty, which leaves PDFs to their
// snippets.
func TestLiteParseSettings(t *testing.T) {
	cfg := loadIn(t, "")
	if cfg.LiteParsePath != "" || cfg.LiteParseMaxPages != 50 || cfg.LiteParseTimeout != 60*time.Second {
		t.Errorf("defaults: path %q, pages %d, timeout %s", cfg.LiteParsePath, cfg.LiteParseMaxPages, cfg.LiteParseTimeout)
	}
	cfg = loadIn(t, "liteparse_path: /opt/lit\nliteparse_max_pages: 10\nliteparse_timeout: 2m\n")
	if cfg.LiteParsePath != "/opt/lit" || cfg.LiteParseMaxPages != 10 || cfg.LiteParseTimeout != 2*time.Minute {
		t.Errorf("file: path %q, pages %d, timeout %s", cfg.LiteParsePath, cfg.LiteParseMaxPages, cfg.LiteParseTimeout)
	}
}

// The environment wins over config.yaml for all three, LITEPARSE_PATH over
// DEEP_RESEARCH_LITEPARSE_PATH, and a timeout without a unit fails the load.
func TestLiteParseSettingsFromEnv(t *testing.T) {
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "liteparse_path: /opt/lit\nliteparse_max_pages: 10\nliteparse_timeout: 2m\n")
	t.Setenv("DEEP_RESEARCH_LITEPARSE_PATH", "lit-prefixed")
	t.Setenv("DEEP_RESEARCH_LITEPARSE_MAX_PAGES", "7")
	t.Setenv("DEEP_RESEARCH_LITEPARSE_TIMEOUT", "5s")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LiteParsePath != "lit-prefixed" || cfg.LiteParseMaxPages != 7 || cfg.LiteParseTimeout != 5*time.Second {
		t.Errorf("env: path %q, pages %d, timeout %s", cfg.LiteParsePath, cfg.LiteParseMaxPages, cfg.LiteParseTimeout)
	}
	t.Setenv("LITEPARSE_PATH", "lit-env")
	if cfg, err = Load(); err != nil || cfg.LiteParsePath != "lit-env" {
		t.Errorf("LITEPARSE_PATH should win: %q, %v", cfg.LiteParsePath, err)
	}
	if o := cfg.SearchOptions(); o.LiteParsePath != "lit-env" || o.LiteParseMaxPages != 7 || o.LiteParseTimeout != 5*time.Second {
		t.Errorf("search options %+v", o)
	}
	t.Setenv("DEEP_RESEARCH_LITEPARSE_TIMEOUT", "60")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "liteparse_timeout") {
		t.Errorf("a timeout with no unit was accepted: %v", err)
	}
}

// browser_path is off unless named: empty by default, then config.yaml, then
// DEEP_RESEARCH_BROWSER_PATH over it, and it reaches the search options.
func TestBrowserPathSetting(t *testing.T) {
	if cfg := loadIn(t, ""); cfg.BrowserPath != "" {
		t.Errorf("default browser_path = %q, want empty", cfg.BrowserPath)
	}
	cfg := loadIn(t, "browser_path: /opt/invented-chromium\n")
	if cfg.BrowserPath != "/opt/invented-chromium" || cfg.SearchOptions().BrowserPath != "/opt/invented-chromium" {
		t.Errorf("file: %q, options %q", cfg.BrowserPath, cfg.SearchOptions().BrowserPath)
	}
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "browser_path: /opt/invented-chromium\n")
	t.Setenv("DEEP_RESEARCH_BROWSER_PATH", "chromium-from-env")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.BrowserPath != "chromium-from-env" {
		t.Errorf("env: %q", got.BrowserPath)
	}
}

// respect_robots comes through every channel, off by default, and reaches the
// readers' options.
func TestRespectRobotsSetting(t *testing.T) {
	if cfg := loadIn(t, ""); cfg.RespectRobots || cfg.SearchOptions().RespectRobots {
		t.Error("on with nothing set")
	}
	if cfg := loadIn(t, embeddedConfig("config.yaml")); cfg.RespectRobots {
		t.Error("the embedded default is on")
	}
	if cfg := loadIn(t, "respect_robots: true\n"); !cfg.RespectRobots || !cfg.SearchOptions().RespectRobots {
		t.Error("config.yaml does not turn it on")
	}
	t.Setenv("DEEP_RESEARCH_RESPECT_ROBOTS", "false")
	if cfg, err := Load(); err != nil || cfg.RespectRobots {
		t.Errorf("the environment does not turn it off: %v", err)
	}
	loadIn(t, "")
	t.Setenv("DEEP_RESEARCH_RESPECT_ROBOTS", "true")
	if cfg, err := Load(); err != nil || !cfg.RespectRobots {
		t.Errorf("the environment does not turn it on: %v", err)
	}
}

// The spending caps come through every channel: the embedded default (no
// cap), config.yaml, and the environment over the file.
func TestBudgetKeys(t *testing.T) {
	if b := loadIn(t, "model_call_retries: 2\n").Budget; b != (agent.Budget{}) {
		t.Errorf("default caps = %+v, want none", b)
	}
	if b := loadIn(t, "max_tokens: 200000\nmax_cost_usd: 1.5\n").Budget; b != (agent.Budget{MaxTokens: 200000, MaxCostUSD: 1.5}) {
		t.Errorf("config.yaml caps = %+v", b)
	}
	t.Setenv("DEEP_RESEARCH_MAX_TOKENS", "50000")
	t.Setenv("DEEP_RESEARCH_MAX_COST_USD", "$0.25")
	clearProviderEnv(t)
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "max_tokens: 200000\nmax_cost_usd: 1.5\n")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Budget != (agent.Budget{MaxTokens: 50000, MaxCostUSD: 0.25}) {
		t.Errorf("environment caps = %+v, want them over the file's", cfg.Budget)
	}
}

// A cap that is not a number would be read as 0, no cap at all, with
// nothing said: it is refused, naming the key.
func TestBudgetKeysRefuseNonsense(t *testing.T) {
	for _, yaml := range []string{"max_tokens: lots\n", "max_tokens: -5\n", "max_cost_usd: five\n", "max_cost_usd: -1\n", "max_cost_usd: inf\n", "max_cost_usd: nan\n"} {
		clearProviderEnv(t)
		cfgDir := t.TempDir()
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
		writeFile(t, filepath.Join(cfgDir, "config.yaml"), yaml)
		key := strings.SplitN(yaml, ":", 2)[0]
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%q: err = %v, want one naming %s", strings.TrimSpace(yaml), err, key)
		}
	}
}
