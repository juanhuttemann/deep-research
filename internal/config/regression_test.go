package config

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"cmp"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// chdirTemp points config discovery at fresh directories and returns the
// config dir, so a test never reads or writes the developer's real config.
func chdirTemp(t *testing.T) string {
	t.Helper()
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	t.Chdir(t.TempDir())
	return cfgDir
}

// `init` listed the files it wrote by ranging a map, so two identical runs
// reported them in different orders — output that cannot be diffed, scripted
// against, or trusted to mean the same thing twice.
func TestInitListsCreatedFilesInAFixedOrder(t *testing.T) {
	want := []string{"config.yaml", ".env"}
	for range 20 {
		chdirTemp(t)
		_, created, err := Init()
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if len(created) != len(want) {
			t.Fatalf("created %v, want %d files", created, len(want))
		}
		for i, name := range want {
			if filepath.Base(created[i]) != name {
				t.Fatalf("created = %v, want the order %v", created, want)
			}
		}
	}
}

// Sub-agent concurrency is a budget like every other one, and on a rate-limited
// provider it is the one that has to come down. It used to be a literal 3 in
// the UI with no way to reach it.
func TestConcurrencyIsConfigurable(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		env  string
		want int
	}{
		{name: "default when unset", yaml: "model_call_retries: 2\n", want: 3},
		{name: "from the config file", yaml: "concurrency: 6\n", want: 6},
		{name: "environment overrides the file", yaml: "concurrency: 6\n", env: "2", want: 2},
		// 0 or a negative number would otherwise mean "no sub-agent runs".
		{name: "zero falls back", yaml: "concurrency: 0\n", want: 3},
		{name: "negative falls back", yaml: "concurrency: -4\n", want: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgDir := chdirTemp(t)
			writeFile(t, filepath.Join(cfgDir, "config.yaml"), tc.yaml)
			if tc.env != "" {
				t.Setenv("DEEP_RESEARCH_CONCURRENCY", tc.env)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Concurrency != tc.want {
				t.Errorf("Concurrency = %d, want %d", cfg.Concurrency, tc.want)
			}
		})
	}
}

// Every config.yaml key can be overridden as DEEP_RESEARCH_<KEY>. That is a
// documented channel now (README + config.yaml), so it is also a contract:
// these keys must keep resolving from the environment, and the environment
// must keep winning over the file.
func TestDocumentedEnvOverridesApply(t *testing.T) {
	cfgDir := chdirTemp(t)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"),
		"sources_per_topic: 2\nrun_timeout: 30m\n")
	t.Setenv("DEEP_RESEARCH_SOURCES_PER_TOPIC", "9")
	t.Setenv("DEEP_RESEARCH_RUN_TIMEOUT", "90s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SourcesPerTopic != 9 {
		t.Errorf("SourcesPerTopic = %d, want 9", cfg.SourcesPerTopic)
	}
	if cfg.RunTimeout.String() != "1m30s" {
		t.Errorf("RunTimeout = %s, want 1m30s", cfg.RunTimeout)
	}
}

// The override prefix is what the README and config.yaml tell people to type.
// Renaming it would break every documented DEEP_RESEARCH_* variable at once.
func TestEnvPrefixMatchesTheDocumentedName(t *testing.T) {
	if EnvPrefix != "DEEP_RESEARCH" {
		t.Errorf("EnvPrefix = %q, but the docs promise DEEP_RESEARCH_<KEY>", EnvPrefix)
	}
}

// The shipped default pointed a fresh checkout at a paid model. The first run
// should cost nothing, so the default is OpenRouter's free router.
func TestDefaultModelIsFree(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").OpenAIModel; got != "openrouter/free" {
		t.Errorf("default model = %q, want openrouter/free", got)
	}
	if !strings.Contains(EnvTemplate, "OPENAI_MODEL=openrouter/free") {
		t.Errorf(".env template does not name the free model:\n%s", EnvTemplate)
	}
}

// A fresh checkout had no search at all: the model invented its sources. The
// default is now public SearXNG instances; "off" keeps the old LLM search.
func TestSearchDefaultsToPublicInstances(t *testing.T) {
	if got := loadIn(t, "model_call_retries: 2\n").SearXNGURL; got != "auto" {
		t.Errorf("default searxng_url = %q, want auto", got)
	}
	for _, off := range []string{"off", "OFF", "none"} {
		if got := loadIn(t, "searxng_url: "+off+"\n").SearXNGURL; got != "" {
			t.Errorf("searxng_url: %s resolved to %q, want LLM search", off, got)
		}
	}
	if got := loadIn(t, "searxng_url: http://localhost:8888\n").SearXNGURL; got != "http://localhost:8888" {
		t.Errorf("a pinned instance became %q", got)
	}
}

// The Docker setup existed only as prose to copy. init --docker writes it:
// a compose file and a SearXNG settings file with the JSON API enabled and a
// fresh secret, never clobbering files already there.
func TestInitDockerWritesALocalSearXNG(t *testing.T) {
	dir := t.TempDir()
	created, err := InitDocker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 {
		t.Fatalf("created %v, want the compose file and the settings file", created)
	}
	compose, _ := os.ReadFile(filepath.Join(dir, "docker-compose.yml"))
	settings, _ := os.ReadFile(filepath.Join(dir, "searxng", "settings.yml"))
	if !strings.Contains(string(compose), "127.0.0.1:8888:8080") {
		t.Errorf("compose does not publish SearXNG on localhost only:\n%s", compose)
	}
	if !strings.Contains(string(settings), "- json") || strings.Contains(string(settings), "CHANGE") {
		t.Errorf("settings lack the JSON format or a generated secret:\n%s", settings)
	}
	if again, err := InitDocker(dir); err != nil || len(again) != 0 {
		t.Errorf("second init --docker: created=%v err=%v, want nothing overwritten", again, err)
	}
	if s2, _ := os.ReadFile(filepath.Join(dir, "searxng", "settings.yml")); string(s2) != string(settings) {
		t.Error("settings changed on a second run")
	}
}

func TestStalePromptFilesDoNotSilentlyOverrideCurrentSchemas(t *testing.T) {
	complete := "analyzer_instructions: custom analysis\nfact_checker_instructions: legacy checker\nsummarizer_instructions: custom summary\nsearch_instructions: custom search\nplanner_instructions: custom planner\n"
	for _, tc := range []struct {
		name, yaml string
		warn       bool
	}{
		{"missing version", complete, true},
		{"old version", "prompts_version: -1\n" + complete, true},
		// A missing phase falls back to the current prompt, so it is not stale.
		{"missing phase", "prompts_version: 1\n" + strings.ReplaceAll(complete, "planner_instructions: custom planner\n", ""), false},
		{"current custom prompts", "prompts_version: 1\n" + complete, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, warning := loadWithPromptWarning(t, tc.yaml)
			if strings.Contains(warning, "is not prompts_version") != tc.warn {
				t.Fatalf("warning = %q, expected warning %v", warning, tc.warn)
			}
			if cfg.FactCheckerInstructions != "legacy checker" {
				t.Fatalf("custom prompt overwritten: %q", cfg.FactCheckerInstructions)
			}
			if cfg.PlanningInstructions == "" {
				t.Fatalf("missing phase did not fall back")
			}
			// Every agent.yaml written before the chat existed lacks its prompt.
			if cfg.ChatInstructions == "" {
				t.Fatalf("an agent.yaml without chat_instructions left the chat with no prompt")
			}
		})
	}
}

func loadWithPromptWarning(t *testing.T, yaml string) (Config, string) {
	t.Helper()
	dir := chdirTemp(t)
	writeFile(t, filepath.Join(dir, "agent.yaml"), yaml)
	var cfg Config
	warning := captureStderr(t, func() {
		var err error
		if cfg, err = Load(); err != nil {
			t.Fatalf("Load: %v", err)
		}
	})
	return cfg, warning
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	defer out.Close()
	previous := os.Stderr
	os.Stderr = out
	defer func() { os.Stderr = previous }()
	fn()
	b, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatalf("read stderr: %v", err)
	}
	return string(b)
}

// The stale-prompt warning said only "agent.yaml", and three directories can
// hold the one that is read. A user who ran it from their home directory went
// looking in the repo's config/, found the current version there, and could
// not tell which file the warning meant or what to do about it.
func TestStalePromptWarningNamesTheFileAndTheFix(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", "cfg")
	t.Chdir(t.TempDir())
	writeFile(t, filepath.Join("cfg", "agent.yaml"), "planner_instructions: old planner\n")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	warning := captureStderr(t, func() {
		if _, err := Load(); err != nil {
			t.Fatalf("Load: %v", err)
		}
	})
	if want := filepath.Join(cwd, "cfg", "agent.yaml"); !strings.Contains(warning, want) {
		t.Errorf("warning = %q, want it to name %s", warning, want)
	}
	if !strings.Contains(warning, "move it aside") {
		t.Errorf("warning = %q, want it to say how to get the current prompts", warning)
	}
}

// init copied every prompt into the config dir, where the copy froze: prompt
// changes in later releases never reached that install, and once the schema
// moved, every run warned while init said "already configured". The prompts
// are built into the binary; agent.yaml is only for the ones a user changes.
func TestInitLeavesPromptsToTheBinary(t *testing.T) {
	dir := chdirTemp(t)
	if _, _, err := Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.yaml")); !os.IsNotExist(err) {
		t.Fatalf("init wrote agent.yaml (stat err %v); the prompts belong to the binary", err)
	}
	var cfg Config
	warning := captureStderr(t, func() {
		var err error
		if cfg, err = Load(); err != nil {
			t.Fatalf("Load: %v", err)
		}
	})
	if warning != "" {
		t.Errorf("a fresh init warned: %s", warning)
	}
	if cfg.AnalyzerInstructions == "" || cfg.ChatInstructions == "" {
		t.Errorf("a fresh init left phases without the built-in prompts")
	}
}

// Conclusions the evidence supported were blocked because the analyzer
// rounded a claim's figure, or mentioned a specification without naming the
// claim that states it: the instructions warned of neither.
func TestAnalyzerPromptForbidsRoundingAndUncitedDetails(t *testing.T) {
	chdirTemp(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// The block's line breaks are layout, not wording.
	prompt := strings.Join(strings.Fields(cfg.AnalyzerInstructions), " ")
	for _, want := range []string{
		"Copy each number exactly as the cited claim writes it and never round it",
		`Every figure, specification or scope they mention must be stated by a claim named in "claims"`,
		"a rounded figure counts as one no claim states",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the analyzer's instructions lack %q", want)
		}
	}
}

func TestInitDoesNotCreateWorldReadableSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are not supported on Windows")
	}
	dir := chdirTemp(t)
	if _, _, err := Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	dockerDir := t.TempDir()
	if _, err := InitDocker(dockerDir); err != nil {
		t.Fatalf("InitDocker: %v", err)
	}
	for _, tc := range []struct {
		path string
		mode os.FileMode
	}{
		{filepath.Join(dir, ".env"), 0o600},
		{filepath.Join(dockerDir, "searxng", "settings.yml"), 0o600},
		{filepath.Join(dir, "config.yaml"), 0o644},
		{filepath.Join(dockerDir, "docker-compose.yml"), 0o644},
	} {
		fi, err := os.Stat(tc.path)
		if err != nil {
			t.Fatalf("stat %s: %v", tc.path, err)
		}
		if fi.Mode().Perm() != tc.mode {
			t.Errorf("%s permissions = %o, want %o", tc.path, fi.Mode().Perm(), tc.mode)
		}
	}
}

// A bare number is nanoseconds to viper: run_timeout: 1800, meant as
// seconds, was 1.8µs, and every run failed with a deadline naming no key.
func TestBareNumberDurationIsRefusedNamingItsKey(t *testing.T) {
	for _, tc := range []struct{ yaml, env, key string }{
		{yaml: "run_timeout: 1800\n", key: "run_timeout"},
		{yaml: "model_call_timeout: 300\n", key: "model_call_timeout"},
		{env: "1800", key: "run_timeout"},
	} {
		cfgDir := chdirTemp(t)
		writeFile(t, filepath.Join(cfgDir, "config.yaml"), tc.yaml+"model_call_retries: 2\n")
		if tc.env != "" {
			t.Setenv("DEEP_RESEARCH_RUN_TIMEOUT", tc.env)
		}
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%q / env %q: Load = %v, want an error naming %s", tc.yaml, tc.env, err, tc.key)
		}
	}
}

// Text that is not a duration was 0 to viper's GetDuration, which drops the
// error, and 0 is the default: model_call_timeout: nonsense ran with the
// default deadline, the one set ignored without a word. It is refused,
// naming its key; a duration and an explicit 0 still load.
func TestUnreadableDurationIsRefusedNamingItsKey(t *testing.T) {
	for _, tc := range []struct{ yaml, env, key string }{
		{yaml: "model_call_timeout: nonsense\n", key: "model_call_timeout"},
		{yaml: "run_timeout: 30 min\n", key: "run_timeout"},
		{env: "soon", key: "run_timeout"},
	} {
		t.Run(tc.key+tc.env, func(t *testing.T) { // the env var is the case's only
			cfgDir := chdirTemp(t)
			writeFile(t, filepath.Join(cfgDir, "config.yaml"), tc.yaml+"model_call_retries: 2\n")
			if tc.env != "" {
				t.Setenv("DEEP_RESEARCH_RUN_TIMEOUT", tc.env)
			}
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("%q / env %q: Load = %v, want an error naming %s", tc.yaml, tc.env, err, tc.key)
			}
		})
	}
	cfgDir := chdirTemp(t)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "model_call_timeout: 90s\nrun_timeout: 0\n")
	cfg, err := Load()
	if err != nil || cfg.ModelCallTimeout != 90*time.Second {
		t.Errorf("Load = %+v, %v; want 90s and an explicit 0 accepted", cfg.ModelCallTimeout, err)
	}
}

// max_depth is an alias, and viper looks an alias's env var up under the
// new name only: DEEP_RESEARCH_MAX_DEPTH, the documented older spelling,
// was silently ignored.
func TestLegacyMaxDepthEnvApplies(t *testing.T) {
	cfgDir := chdirTemp(t)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "max_depth: 5\n")
	t.Setenv("DEEP_RESEARCH_MAX_DEPTH", "7")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SourcesPerTopic != 7 {
		t.Errorf("SourcesPerTopic = %d, want the env's 7", cfg.SourcesPerTopic)
	}
	t.Setenv("DEEP_RESEARCH_SOURCES_PER_TOPIC", "3")
	if cfg, _ = Load(); cfg.SourcesPerTopic != 3 {
		t.Errorf("SourcesPerTopic = %d, want the new name's 3 over the old", cfg.SourcesPerTopic)
	}
}

// concurrency was spelled parallelism until it became a per-run setting.
// Config files and scripts with the old name keep working, the new name
// winning when both are set.
func TestLegacyParallelismStillSetsConcurrency(t *testing.T) {
	cfgDir := chdirTemp(t)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "parallelism: 5\n")
	if cfg, err := Load(); err != nil || cfg.Concurrency != 5 {
		t.Fatalf("parallelism: 5 in the file: %d, %v", cfg.Concurrency, err)
	}
	t.Setenv("DEEP_RESEARCH_PARALLELISM", "2")
	if cfg, _ := Load(); cfg.Concurrency != 2 {
		t.Errorf("DEEP_RESEARCH_PARALLELISM=2: %d", cfg.Concurrency)
	}
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "4")
	if cfg, _ := Load(); cfg.Concurrency != 4 {
		t.Errorf("both env names: %d, want the new name's 4", cfg.Concurrency)
	}
}

// A file with both names takes the new one. A viper alias registered after
// the file was read moved the old key's value over the new, so a file with
// concurrency: 1 and a leftover parallelism: 6 ran at a ceiling of 6.
func TestNewConcurrencyKeyBeatsTheOldInOneFile(t *testing.T) {
	cfgDir := chdirTemp(t)
	writeFile(t, filepath.Join(cfgDir, "config.yaml"), "concurrency: 1\nparallelism: 6\n")
	if cfg, err := Load(); err != nil || cfg.Concurrency != 1 {
		t.Fatalf("both keys in the file: %d, %v; want the new key's 1", cfg.Concurrency, err)
	}
	t.Setenv("DEEP_RESEARCH_PARALLELISM", "2")
	if cfg, _ := Load(); cfg.Concurrency != 2 {
		t.Errorf("the old env name over the file: %d, want 2 (env beats file)", cfg.Concurrency)
	}
}

// A .env value stayed in the environment after its line was edited or
// removed, so a process that loads the configuration again kept the first.
func TestLoadFollowsAnEditedDotEnv(t *testing.T) {
	clearSearchEnv(t)
	for _, k := range []string{"OPENAI_MODEL", "OPENAI_BASE_URL"} {
		_ = os.Unsetenv(k) // clearSearchEnv restores it
	}
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	t.Setenv("SEARXNG_URL", "http://shell:1")
	env := filepath.Join(dir, ".env")
	for _, c := range []struct{ file, model string }{
		{"OPENAI_MODEL=first\nSEARXNG_URL=http://file:1\n", "first"},
		{"OPENAI_MODEL=second\nSEARXNG_URL=http://file:2\n", "second"},
		{"SEARXNG_URL=http://file:2\n", DefaultModel},
		{"OPENAI_MODEL=third\n", "third"},
	} {
		writeFile(t, env, c.file)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.OpenAIModel != c.model {
			t.Errorf(".env %q: model = %q, want %q", c.file, cfg.OpenAIModel, c.model)
		}
		if cfg.SearXNGURL != "http://shell:1" {
			t.Errorf(".env %q: searxng = %q, want the shell's", c.file, cfg.SearXNGURL)
		}
	}
	if err := os.Remove(env); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(); err != nil || cfg.OpenAIModel != DefaultModel {
		t.Errorf("no .env: model = %q, %v", cfg.OpenAIModel, err)
	}
}

func TestFingerprintFollowsEveryFileLoadReads(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	last := Fingerprint()
	for _, f := range []string{".env", "config.yaml", "agent.yaml", "auth.json", "model.json"} {
		for _, content := range []string{"", "a", "b"} {
			writeFile(t, filepath.Join(dir, f), content)
			got := Fingerprint()
			if got == last {
				t.Errorf("%s written as %q: the fingerprint did not change", f, content)
			}
			if got != Fingerprint() {
				t.Errorf("%s: the fingerprint changes by itself", f)
			}
			last = got
		}
	}
}

// The .env parser's error quotes the file, and serve shows a failed load in
// the browser.
func TestABrokenDotEnvDoesNotShowItsKeys(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	for _, content := range []string{"OPENAI_API_KEY=\"dummy-secret\n", "OPENAI_API_KEY='dummy-secret\n", "dummy-secret\n", "A=1\ndummy secret = dummy-secret\n"} {
		writeFile(t, filepath.Join(dir, ".env"), content)
		_, err := Load()
		if err == nil {
			continue // a line the parser takes
		}
		if strings.Contains(err.Error(), "dummy") || !strings.Contains(err.Error(), filepath.Join(dir, ".env")) {
			t.Errorf("%q: %v, want the file named and nothing from it", content, err)
		}
	}
}

// The parser takes a last line with no "=" and no newline, and one with
// nothing before its "=", as a variable with no name. The load stopped on it
// with "setenv: invalid argument" alone, and init --docker saw no error.
func TestADotEnvLineWithoutANameIsNotValid(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	envPath := filepath.Join(dir, ".env")
	want := "load " + envPath + ": not valid: look for a quote left open or a line that is not NAME=value"
	for _, content := range []string{"OPENAI_API_KEY dummysecret", "OPENAI_API_KEY dummysecret\n", "A=1\nOPENAI_API_KEY dummysecret", " =dummysecret", " =dummysecret\n", "=dummysecret\nA=1\n"} {
		writeFile(t, envPath, content)
		if _, err := Load(); err == nil || err.Error() != want {
			t.Errorf("%q: Load: %v, want %s", content, err, want)
		}
		if _, err := SearchOverridesIn(dir, SearchSettings{Engine: "searxng", SearXNGURL: LocalSearXNG}); err == nil || err.Error() != want {
			t.Errorf("%q: SearchOverridesIn: %v, want %s", content, err, want)
		}
	}
}

// A key command reads the .env's variables. Its answer was kept for five
// minutes by the command's text alone, so an edit that pointed it at
// another entry went on sending the old key.
func TestAnEditedDotEnvRunsTheKeyCommandAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is a sh one")
	}
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	const base = "https://keys.example/v1"
	if err := auth.SaveSelection(dir, auth.Selection{Provider: "p", Transport: "openai", BaseURL: base, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(dir, "ran")
	if err := store.Set("p", auth.Credential{Key: "!echo x >> '" + ran + "'; echo key-$KEY_ENTRY_FOR_TEST", BaseURL: base}); err != nil {
		t.Fatal(err)
	}
	runs := 0
	for _, entry := range []string{"one", "two"} {
		writeFile(t, filepath.Join(dir, ".env"), "KEY_ENTRY_FOR_TEST="+entry+"\n")
		runs++
		for range 2 {
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.OpenAIAPIKey != "key-"+entry {
				t.Errorf("entry %s: key = %q", entry, cfg.OpenAIAPIKey)
			}
		}
		if b, _ := os.ReadFile(ran); strings.Count(string(b), "x") != runs {
			t.Errorf("entry %s: the command ran %d times, want %d: an unchanged .env keeps its answer", entry, strings.Count(string(b), "x"), runs)
		}
	}
	// The variable goes with the file, not into the next test.
	writeFile(t, filepath.Join(dir, ".env"), "")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

// A run's programs were given the process's environment when they started,
// by when serve may have loaded an edited .env for another tab.
func TestALoadKeepsItsOwnEnvironment(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	load := func(token string) Config {
		writeFile(t, filepath.Join(dir, ".env"), "TOKEN_FOR_TEST="+token+"\n")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	first, second := load("a"), load("b")
	for token, cfg := range map[string]Config{"a": first, "b": second} {
		if !slices.Contains(cfg.Env.Vars(), "TOKEN_FOR_TEST="+token) {
			t.Errorf("the load of token %s does not carry it", token)
		}
	}
	writeFile(t, filepath.Join(dir, ".env"), "")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

// Go keeps the certificates it loads first for the whole process: loaded
// with a .env's SSL_CERT_FILE set, they stayed trusted once it was removed.
func TestADotEnvsCertificatesAreNotTheProcesss(t *testing.T) {
	clearSearchEnv(t)
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if os.Getenv(name) != "" {
			t.Skip("the shell sets " + name)
		}
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	ca := filepath.Join(dir, "ca.pem")
	writeFile(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	trusts := func() bool {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (&http.Client{Transport: tools.Transport(cfg.Env)}).Get(srv.URL)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	}
	writeFile(t, filepath.Join(dir, ".env"), "SSL_CERT_FILE='"+ca+"'\n")
	if !trusts() {
		t.Error("the .env's certificate is not trusted")
	}
	// A default client's first handshake, as an update check makes.
	_, _ = srv.Certificate().Verify(x509.VerifyOptions{})
	writeFile(t, filepath.Join(dir, ".env"), "")
	if trusts() {
		t.Error("the certificate is trusted after the .env dropped it")
	}
}

// A .env that set where configuration lives, for a program drsh starts for
// example, sent the next load to the other directory, which has no .env; the
// one after came back. serve alternated between the two with no file edited.
func TestADotEnvDoesNotMoveTheConfigDirectory(t *testing.T) {
	names := []string{"XDG_CONFIG_HOME", "DEEP_RESEARCH_CONFIG_DIR"}
	if runtime.GOOS == "windows" {
		names = append(names, "deep_research_config_dir") // the same one there
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			clearSearchEnv(t)
			for _, k := range []string{"XDG_CONFIG_HOME", "DEEP_RESEARCH_CONFIG_DIR", "OPENAI_MODEL", "OPENAI_BASE_URL"} {
				t.Setenv(k, "")
				_ = os.Unsetenv(k)
			}
			other := filepath.ToSlash(t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("AppData", t.TempDir())
			dir := authDir(t)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, ".env"), name+"="+other+"\nOPENAI_MODEL=from-env\n")
			mark := Fingerprint()
			for range 4 {
				cfg, err := Load()
				if err != nil {
					t.Fatal(err)
				}
				if v, _ := tools.LookupEnv(cfg.Env.Vars(), name); cfg.OpenAIModel != "from-env" || v != other {
					t.Errorf("model %q, want the .env's, and %s for the programs", cfg.OpenAIModel, name)
				}
				if got := append(Dirs(), authDir(t)); !slices.Equal(got, []string{dir, dir}) {
					t.Errorf("directories %q, want %q", got, dir)
				}
				if Fingerprint() != mark {
					t.Error("the fingerprint changed with no edit")
				}
			}
			writeFile(t, filepath.Join(dir, ".env"), "")
			if _, err := Load(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func authDir(t *testing.T) string {
	t.Helper()
	dir, err := AuthDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// The repo's config/config.yaml was known only by being byte for byte the
// binary's copy, so a checkout with CRLF line endings, or at another version
// than the binary, was told to move the defaults to the config directory.
func TestACheckoutsDefaultsAreNotStray(t *testing.T) {
	const otherVersion = "sources_per_topic: 7\nsearch_engine: \"\"\n"
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	drshMod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	otherMod := "module example.com/other\n\nrequire github.com/juanhuttemann/deep-research v0.1.0\n"
	for _, tc := range []struct {
		name, goMod, yaml string
		stray             bool
	}{
		{"checkout with CRLF", crlf(string(drshMod)), crlf(embeddedConfig("config.yaml")), false},
		{"checkout at another version", string(drshMod), otherVersion, false},
		{"checkout at another version with CRLF", crlf(string(drshMod)), crlf(otherVersion), false},
		{"defaults with CRLF and no go.mod", "", crlf(embeddedConfig("config.yaml")), false},
		{"settings and no go.mod", "", otherVersion, true},
		{"settings in another module", otherMod, otherVersion, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chdirTemp(t)
			if tc.goMod != "" {
				writeFile(t, "go.mod", tc.goMod)
			}
			yaml := filepath.Join("config", "config.yaml")
			writeFile(t, yaml, tc.yaml)
			// A checkout's .env is still one somebody wrote.
			writeFile(t, ".env", "SEARXNG_URL=http://localhost:8888\n")
			var want []string
			for _, f := range []string{yaml, ".env"} {
				if f == yaml && !tc.stray {
					continue
				}
				abs, err := filepath.Abs(f)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, abs)
			}
			if got := StrayFiles(); !slices.Equal(got, want) {
				t.Errorf("StrayFiles() = %v, want %v", got, want)
			}
		})
	}
}

// savedSearch is a config directory whose config.yaml setup wrote s to.
func savedSearch(t *testing.T, s SearchSettings) string {
	t.Helper()
	clearSearchEnv(t)
	t.Setenv("DEEP_RESEARCH_SEARCH_FALLBACK", "")
	_ = os.Unsetenv("DEEP_RESEARCH_SEARCH_FALLBACK")
	dir := chdirTemp(t)
	// Else a later test's variable of the same value is taken for this .env's.
	t.Cleanup(func() { _ = dotEnv.apply(nil) })
	p, err := SearchFile(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Write(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Setup skipped a variable of spaces alone and warned about the next one, which
// a run ignores, and said nothing when a blank DEEP_RESEARCH_<KEY> hid what it
// saved. The variables are set in the shell, then in the .env, and what is
// warned about and in effect has to be what Load comes to.
func TestSearchOverridesFollowTheLoadPastABlankVariable(t *testing.T) {
	const ownURL = "DEEP_RESEARCH_SEARXNG_URL"
	searxng := SearchSettings{Engine: "searxng", Fallback: "exa", SearXNGURL: "http://saved:1", Scraper: "tavily"}
	exa := SearchSettings{Engine: "exa", Fallback: "off", Scraper: "direct"}
	fallback := SearchSettings{Engine: "degoog", DegoogURL: "http://saved:3", Fallback: "searxng", SearXNGURL: "auto", SearXNGSet: true, Scraper: "direct"}
	public := SearchSettings{Engine: "searxng", Fallback: "off", SearXNGURL: "auto", SearXNGSet: true, Scraper: "direct"}
	firecrawl := SearchSettings{Engine: "searxng", Fallback: "off", SearXNGURL: "auto", Scraper: "firecrawl", FirecrawlURL: "http://saved:2"}
	for name, c := range map[string]struct {
		saved SearchSettings
		env   map[string]string
		want  string // the variable warned about, "" for none
		value string
	}{
		"blank first":                 {searxng, map[string]string{"SEARXNG_URL": "  "}, "", ""},
		"blank, then own":             {searxng, map[string]string{"SEARXNG_URL": "  ", ownURL: "http://own:1"}, ownURL, "http://own:1"},
		"blank, then blank own":       {searxng, map[string]string{"SEARXNG_URL": "  ", ownURL: "  "}, ownURL, ""},
		"first, then blank own":       {searxng, map[string]string{"SEARXNG_URL": "http://first:1", ownURL: "  "}, "SEARXNG_URL", "http://first:1"},
		"blank own address":           {searxng, map[string]string{ownURL: "  "}, ownURL, ""},
		"blank, a fallback's auto":    {fallback, map[string]string{ownURL: "  "}, ownURL, ""},
		"blank, the engine's auto":    {public, map[string]string{ownURL: "  "}, "", ""},
		"blank engine":                {exa, map[string]string{"DEEP_RESEARCH_SEARCH_ENGINE": "  "}, "DEEP_RESEARCH_SEARCH_ENGINE", ""},
		"blank engine, the default":   {searxng, map[string]string{"DEEP_RESEARCH_SEARCH_ENGINE": "  "}, "", ""},
		"blank fallback":              {searxng, map[string]string{"DEEP_RESEARCH_SEARCH_FALLBACK": "  "}, "DEEP_RESEARCH_SEARCH_FALLBACK", ""},
		"blank fallback, off":         {exa, map[string]string{"DEEP_RESEARCH_SEARCH_FALLBACK": "  "}, "", ""},
		"blank fallback, public, off": {firecrawl, map[string]string{"DEEP_RESEARCH_SEARCH_FALLBACK": "  "}, "DEEP_RESEARCH_SEARCH_FALLBACK", ""},
		"blank scraper":               {searxng, map[string]string{"DEEP_RESEARCH_SCRAPER": "  "}, "DEEP_RESEARCH_SCRAPER", ""},
		"blank scraper, its address":  {firecrawl, map[string]string{"DEEP_RESEARCH_SCRAPER": "  "}, "", ""},
		"blank scraper, inline text":  {exa, map[string]string{"DEEP_RESEARCH_SCRAPER": "  "}, "DEEP_RESEARCH_SCRAPER", ""},
		"blank scraper address":       {firecrawl, map[string]string{"DEEP_RESEARCH_FIRECRAWL_URL": "  "}, "DEEP_RESEARCH_FIRECRAWL_URL", ""},
	} {
		check := func(t *testing.T, got []Override, source string) {
			t.Helper()
			var want []Override
			if c.want != "" {
				want = []Override{{Var: c.want, Value: c.value, Source: source}}
			}
			for i := range got {
				got[i].Setting = ""
			}
			if !slices.Equal(got, want) {
				t.Errorf("overrides = %+v, want %+v", got, want)
			}
		}
		loaded := func(t *testing.T) {
			t.Helper()
			cfg, err := LoadSettings()
			if err != nil {
				t.Fatal(err)
			}
			got, want := c.saved.InEffect(), cfg.Search()
			if cfg.SearXNGUnset && got.SearXNGSet {
				t.Error("InEffect has an address chosen, Load has none")
			}
			got.SearXNGSet = false // Search does not say
			got.Fallback = fallbackList(got.Fallback, got.Engine)
			got.SearXNGURL = cmp.Or(got.SearXNGURL, "auto") // not saved, so not in it
			if got != want {
				t.Errorf("InEffect = %+v, Load takes %+v", got, want)
			}
		}
		t.Run(name+"/shell", func(t *testing.T) {
			dir := savedSearch(t, c.saved)
			var environ []string
			for k, v := range c.env {
				t.Setenv(k, v)
				environ = append(environ, k+"="+v)
			}
			startEnv = nonEmptyEnv(environ)
			loaded(t)
			check(t, SearchOverrides(c.saved), "your shell")
			got, err := SearchOverridesIn(dir, c.saved)
			if err != nil {
				t.Fatal(err)
			}
			check(t, got, "your shell")
		})
		t.Run(name+"/.env", func(t *testing.T) {
			dir := savedSearch(t, c.saved)
			var lines strings.Builder
			for k, v := range c.env {
				lines.WriteString(k + "=\"" + v + "\"\n")
			}
			writeFile(t, filepath.Join(dir, ".env"), lines.String())
			// Before a load, as init --docker asks, then after one.
			got, err := SearchOverridesIn(dir, c.saved)
			if err != nil {
				t.Fatal(err)
			}
			check(t, got, filepath.Join(dir, ".env"))
			loaded(t)
			check(t, SearchOverrides(c.saved), filepath.Join(dir, ".env"))
		})
	}
}

// searchLoaded is every setting of c that setup's draft resolves, as the
// configuration has it: Search words some of them, and leaves out the flags.
type searchLoaded struct {
	engine, fallback, searxng, degoog, openserp, scraper, firecrawl string
	fallbackOff, searxngUnset                                       bool
}

func loadedSearch(c Config) searchLoaded {
	return searchLoaded{engine: c.SearchEngine, fallback: c.SearchFallback, searxng: c.SearXNGURL, degoog: c.DegoogURL, openserp: c.OpenSERPURL,
		scraper: c.Scraper, firecrawl: c.FirecrawlURL, fallbackOff: c.SearchFallbackOff, searxngUnset: c.SearXNGUnset}
}

// A draft kept its base's value of a setting that a blank variable hides, an
// address or a flag the next run does not have. The draft of the
// saved settings has to be what a load with the same variables comes to.
func TestDraftFollowsTheLoadPastABlankVariable(t *testing.T) {
	full := SearchSettings{Engine: "degoog", Fallback: "searxng,openserp", SearXNGURL: "http://saved:1", SearXNGSet: true, DegoogURL: "http://saved:2",
		OpenSERPURL: "http://saved:3", Scraper: "firecrawl", FirecrawlURL: "http://saved:4"}
	direct := full
	direct.Scraper = "direct"
	public := SearchSettings{Engine: "searxng", Fallback: "off", SearXNGURL: "auto", SearXNGSet: true, Scraper: "direct"}
	for name, c := range map[string]struct {
		saved SearchSettings
		blank []string
	}{
		"engine":                         {full, []string{"SEARCH_ENGINE"}},
		"fallback":                       {full, []string{"SEARCH_FALLBACK"}},
		"fallback, public SearXNG's off": {public, []string{"SEARCH_FALLBACK"}},
		"SearXNG's address":              {full, []string{"SEARXNG_URL"}},
		"SearXNG's chosen auto":          {public, []string{"SEARXNG_URL"}},
		"degoog's address":               {full, []string{"DEGOOG_URL"}},
		"OpenSERP's address":             {full, []string{"OPENSERP_URL"}},
		"scraper":                        {direct, []string{"SCRAPER"}},
		"scraper, no Firecrawl address":  {public, []string{"SCRAPER"}},
		"Firecrawl's address":            {full, []string{"FIRECRAWL_URL"}},
		"scraper and its address":        {full, []string{"SCRAPER", "FIRECRAWL_URL"}},
		"all": {full, []string{"SEARCH_ENGINE", "SEARCH_FALLBACK", "SEARXNG_URL", "DEGOOG_URL",
			"OPENSERP_URL", "SCRAPER", "FIRECRAWL_URL"}},
	} {
		t.Run(name, func(t *testing.T) {
			savedSearch(t, c.saved)
			before, err := LoadSettings()
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range c.blank {
				t.Setenv(EnvPrefix+"_"+k, "  ")
			}
			run, err := LoadSettings()
			if err != nil {
				t.Fatal(err)
			}
			// Over a configuration that has the values, that never loaded,
			// and that was loaded with the variables.
			for from, base := range map[string]Config{"saved": before, "empty": {}, "loaded": run} {
				draft, err := base.WithSearch(c.saved, nil, auth.Empty())
				if err != nil {
					t.Fatal(err)
				}
				if got, want := loadedSearch(draft), loadedSearch(run); got != want {
					t.Errorf("from %s: the draft searches with %+v, Load with %+v", from, got, want)
				}
			}
		})
	}
}

// With no variable, a setting the draft leaves empty is one setup did not ask
// about, not a cleared one.
func TestDraftKeepsASettingLeftOut(t *testing.T) {
	savedSearch(t, SearchSettings{Engine: "degoog", Fallback: "openserp", SearXNGURL: "http://saved:1", DegoogURL: "http://saved:2",
		OpenSERPURL: "http://saved:3", Scraper: "firecrawl", FirecrawlURL: "http://saved:4"})
	cfg, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	draft, err := cfg.WithSearch(SearchSettings{}, nil, auth.Empty())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := loadedSearch(draft), loadedSearch(cfg); got != want {
		t.Errorf("draft = %+v, want %+v", got, want)
	}
}

// The same for the model: with OPENAI_MODEL of spaces alone, a run uses the
// saved model while setup said that OPENROUTER_MODEL overrides it.
func TestModelOverridesFollowTheLoadPastABlankVariable(t *testing.T) {
	const own = "DEEP_RESEARCH_OPENAI_MODEL"
	for name, c := range map[string]struct {
		env  map[string]string
		want string // the variable warned about, "" for none
	}{
		"blank, then legacy": {map[string]string{"OPENAI_MODEL": "  ", "OPENROUTER_MODEL": "x/legacy"}, ""},
		"blank, then own":    {map[string]string{"OPENAI_MODEL": "  ", own: "x/own"}, ""},
		"blank own":          {map[string]string{own: "  "}, ""},
		"legacy, then own":   {map[string]string{"OPENROUTER_MODEL": "x/legacy", own: "x/own"}, "OPENROUTER_MODEL"},
	} {
		t.Run(name, func(t *testing.T) {
			clearSearchEnv(t)
			dir := chdirTemp(t)
			sel := auth.Selection{Provider: "openrouter", Transport: "openai", BaseURL: "https://openrouter.ai/api/v1", Model: "x/saved"}
			if err := auth.SaveSelection(dir, sel); err != nil {
				t.Fatal(err)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			cfg, err := LoadSettings()
			if err != nil {
				t.Fatal(err)
			}
			if want := cmp.Or(c.env[c.want], "x/saved"); cfg.OpenAIModel != want {
				t.Fatalf("Load took %q, want %q", cfg.OpenAIModel, want)
			}
			got := ""
			for _, o := range ModelOverrides(sel) {
				got += o.Var
			}
			if got != c.want {
				t.Errorf("warned about %q, want %q", got, c.want)
			}
		})
	}
}
