package config

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// inspectDir is an empty config directory in a clean environment.
func inspectDir(t *testing.T) string {
	t.Helper()
	clearSearchEnv(t)
	for _, k := range configKeys() {
		for _, n := range append([]string{envVar(k.key)}, k.env...) {
			t.Setenv(n, "")
			_ = os.Unsetenv(n)
		}
	}
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	return dir
}

func inspect(t *testing.T) Inspection {
	t.Helper()
	in, err := Inspect()
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	return in
}

// A key added to config.yaml and not to configKeys would be missing from
// drsh config, whose reader takes what it lists for everything there is.
func TestInspectKnowsEveryConfigKey(t *testing.T) {
	known := map[string]bool{"reasoning_effort": true, "models": true}
	for _, k := range configKeys() {
		known[k.key] = true
	}
	key := regexp.MustCompile(`(?m)^(?:# )?([a-z]+(?:_[a-z]+)*):(?: \S+)?$`)
	found := 0
	for _, m := range key.FindAllStringSubmatch(embeddedConfig("config.yaml"), -1) {
		found++
		if !known[m[1]] {
			t.Errorf("config.yaml's %s is not in configKeys", m[1])
		}
	}
	if found < 30 {
		t.Errorf("found %d keys in config.yaml: the pattern no longer matches it", found)
	}
}

// The origin is worked out without the key, so it can drift from the one
// Load goes by.
func TestInspectKeyOriginIsLoads(t *testing.T) {
	const or, other = "https://openrouter.ai/api/v1", "https://llm.example/v1"
	for name, c := range map[string]struct {
		stored, yaml string
		env          map[string]string
		variable     string
	}{
		"stored":             {stored: "sk-stored"},
		"stored and env":     {stored: "sk-stored", env: map[string]string{"OPENAI_API_KEY": "sk-env"}},
		"stored elsewhere":   {stored: "sk-stored", env: map[string]string{"OPENAI_BASE_URL": other}},
		"env where it goes":  {stored: "sk-stored", env: map[string]string{"OPENAI_BASE_URL": other, "OPENAI_API_KEY": "sk-env"}, variable: "OPENAI_API_KEY"},
		"legacy env":         {env: map[string]string{"OPENROUTER_API_KEY": "sk-env"}, variable: "OPENROUTER_API_KEY"},
		"file":               {yaml: "openai_api_key: sk-file\n"},
		"blank stored":       {stored: "  ", yaml: "openai_api_key: sk-file\n"},
		"claude":             {yaml: "provider: claude\n", env: map[string]string{"ANTHROPIC_API_KEY": "sk-env"}, variable: "ANTHROPIC_API_KEY"},
		"claude, openai key": {yaml: "provider: claude\n", env: map[string]string{"OPENAI_API_KEY": "sk-env"}},
		"none":               {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), c.yaml)
			if c.stored != "" {
				store, err := auth.Load(dir, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.Set("openrouter", auth.Credential{Key: c.stored, BaseURL: or}); err != nil {
					t.Fatal(err)
				}
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			got := inspect(t).Key
			want := cfg.KeySource
			switch want {
			case "":
				want = KeyNone
			case agent.KeyFromEnv:
				want = "the environment"
			}
			if got.Source != want || got.Variable != c.variable {
				t.Errorf("origin = %+v, want %s %s", got, want, c.variable)
			}
		})
	}
}

// Each service's key is reported from where a run takes it, and only for the
// services the run uses.
func TestInspectServiceKeys(t *testing.T) {
	dir := inspectDir(t)
	writeFile(t, filepath.Join(dir, "config.yaml"),
		"search_engine: exa\nsearch_fallback: [tavily, degoog, brave]\ndegoog_url: http://localhost:4444\ntavily_api_key: tv-file\ndegoog_api_key: dg-file\nfirecrawl_api_key: fc-file\n")
	t.Setenv("EXA_API_KEY", "exa-env")
	t.Setenv("DEEP_RESEARCH_BRAVE_API_KEY", "br-env")
	t.Setenv("FIRECRAWL_API_KEY", "fc-env")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetService(ServiceExa, "exa-stored", agent.ExaURL); err != nil {
		t.Fatal(err)
	}
	in := inspect(t)
	want := []ServiceKey{
		{ServiceExa, KeyOrigin{Source: "auth.json"}},
		{ServiceTavily, KeyOrigin{Source: "config.yaml"}},
		{ServiceBrave, KeyOrigin{Source: "the environment", Variable: "DEEP_RESEARCH_BRAVE_API_KEY"}},
		{ServiceDegoog, KeyOrigin{Source: "config.yaml"}},
	}
	if !slices.Equal(in.ServiceKeys, want) {
		t.Errorf("service keys = %+v\nwant %+v", in.ServiceKeys, want)
	}
	for _, e := range in.Environment {
		if e.KeyUsed == nil || *e.KeyUsed != (e.Setting == "brave_api_key") {
			t.Errorf("%s: used = %v", e.Variable, e.KeyUsed)
		}
	}
	if len(in.Environment) != 3 {
		t.Errorf("environment = %+v, want three keys", in.Environment)
	}
}

// A variable is marked only where a file has another value, however each
// spells it, and names the file a run would have gone by.
func TestInspectReplacedValues(t *testing.T) {
	for _, c := range []struct{ name, yaml, variable, value, file, old string }{
		{"other", "concurrency: 3\n", "DEEP_RESEARCH_CONCURRENCY", "6", "config.yaml", "3"},
		{"same duration", "run_timeout: 120s\n", "DEEP_RESEARCH_RUN_TIMEOUT", "2m", "", ""},
		{"same bool", "live_runs: true\n", "DEEP_RESEARCH_LIVE_RUNS", "1", "", ""},
		{"same list", "search_fallback: [degoog, exa]\n", "DEEP_RESEARCH_SEARCH_FALLBACK", "degoog, exa", "", ""},
		{"other list", "search_fallback: [degoog, exa]\n", "DEEP_RESEARCH_SEARCH_FALLBACK", "exa", "config.yaml", "degoog,exa"},
		{"same address", "firecrawl_url: http://fc:3002/\n", "FIRECRAWL_URL", "http://fc:3002", "", ""},
		{"browser in another case", "browser_path: /opt/Chromium\n", "DEEP_RESEARCH_BROWSER_PATH", "/opt/chromium", "config.yaml", "/opt/Chromium"},
		{"same browser", "browser_path: /opt/chromium\n", "DEEP_RESEARCH_BROWSER_PATH", " /opt/chromium", "", ""},
		{"lit in another case", "liteparse_path: Lit\n", "LITEPARSE_PATH", "lit", "config.yaml", "Lit"},
		{"engine in another case", "search_engine: Exa\n", "DEEP_RESEARCH_SEARCH_ENGINE", "exa", "", ""},
		{"host in another case", "firecrawl_url: http://FC:3002\n", "FIRECRAWL_URL", "http://fc:3002", "", ""},
		{"address path in another case", "firecrawl_url: http://fc/A\n", "FIRECRAWL_URL", "http://fc/a", "config.yaml", "http://fc/A"},
		{"not in the file", "", "DEEP_RESEARCH_CONCURRENCY", "6", "", ""},
		{"old name in the file", "parallelism: 2\n", "DEEP_RESEARCH_CONCURRENCY", "6", "config.yaml", "2"},
		{"old name outside", "sources_per_topic: 4\n", "DEEP_RESEARCH_MAX_DEPTH", "9", "config.yaml", "4"},
		{"effort", "reasoning_effort:\n  analyze: high\n", "DEEP_RESEARCH_REASONING_EFFORT_ANALYZE", "low", "config.yaml", "high"},
		{"same effort", "reasoning_effort:\n  analyze: Default\n", "DEEP_RESEARCH_REASONING_EFFORT_ANALYZE", "default", "", ""},
		// What the load made of each is compared, not the text.
		{"bool the load cannot read", "update_check: true\n", "DEEP_RESEARCH_UPDATE_CHECK", "true ", "config.yaml", "true"},
		{"bool the load reads as off", "live_runs: \"true \"\n", "DEEP_RESEARCH_LIVE_RUNS", "false", "", ""},
		{"number the load cannot read", "concurrency: 6\n", "DEEP_RESEARCH_CONCURRENCY", "6 ", "config.yaml", "6"},
		{"number read as the file's default", "concurrency: 3\n", "DEEP_RESEARCH_CONCURRENCY", "x", "", ""},
		{"the default spelt out", "liteparse_max_pages: 0\n", "DEEP_RESEARCH_LITEPARSE_MAX_PAGES", "50", "", ""},
		{"the default duration spelt out", "run_timeout: 0\n", "DEEP_RESEARCH_RUN_TIMEOUT", "30m", "", ""},
		{"blank duration", "run_timeout: 1h\n", "DEEP_RESEARCH_RUN_TIMEOUT", "  ", "config.yaml", "1h"},
		{"same cap", "max_cost_usd: $2\n", "DEEP_RESEARCH_MAX_COST_USD", "2.0", "", ""},
		{"path with a space", "data_file: /tmp/a\n", "DEEP_RESEARCH_DATA_FILE", "/tmp/a ", "config.yaml", "/tmp/a"},
		{"saved model", "openai_model: file/model\n", "OPENAI_MODEL", "env/model", "model.json", "saved/model"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), c.yaml)
			if err := auth.SaveSelection(dir, auth.Selection{Provider: "openrouter", Transport: "openai",
				BaseURL: "https://openrouter.ai/api/v1", Model: "saved/model"}); err != nil {
				t.Fatal(err)
			}
			t.Setenv(c.variable, c.value)
			env := inspect(t).Environment
			if len(env) != 1 || env[0].Variable != c.variable {
				t.Fatalf("environment = %+v, want %s alone", env, c.variable)
			}
			got := Replaced{}
			if env[0].Replaces != nil {
				got = *env[0].Replaces
			}
			if got != (Replaced{File: c.file, Value: c.old}) {
				t.Errorf("replaces %+v, want %s %s", got, c.file, c.old)
			}
		})
	}
}

// Every way a credential is written into an address.
func TestSafeAddressDropsCredentials(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                 "",
		"auto":                             "auto",
		"localhost:8888":                   "localhost:8888",
		"https://openrouter.ai/api/v1":     "https://openrouter.ai/api/v1",
		"https://user:hush@h.example/v1":   "https://h.example/v1",
		"https://user:hu,sh@h.example/v1":  "https://h.example/v1",
		"https://user:1,hush@h.example/v1": "https://h.example/v1",
		"user:hush@h.example:8888":         "h.example:8888",
		"https:/user:hush@h.example":       tools.BadAddress,
		"https://h.example/v1?key=hush,sh": "https://h.example/v1?redacted",
	} {
		if got := tools.SafeAddress(raw); got != want {
			t.Errorf("tools.SafeAddress(%q) = %q, want %q", raw, got, want)
		}
	}
	for raw, want := range map[string]string{
		"http://a:1, http://u:hush@b:2":   "http://a:1,http://b:2",
		"a:1,b:2":                         "a:1,b:2",
		"http://u:hu,sh@b:2":              "http://b:2",
		"http://a:1,http://b:2?k=hu,hush": tools.BadAddress,
	} {
		if got := tools.SafeEndpoint(raw); got != want {
			t.Errorf("tools.SafeEndpoint(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The YAML parser quotes what it could not read, which can be a key.
func TestConfigYAMLErrorQuotesNoKey(t *testing.T) {
	dir := inspectDir(t)
	for _, yaml := range []string{
		"sk-hush-hush\n",
		"openai_api_key: *sk-hush-hush\n",
		"\"sk-hush\\\"hush\": 1\n\"sk-hush\\\"hush\": 2\n",
	} {
		writeFile(t, filepath.Join(dir, "config.yaml"), yaml)
		_, err := Load()
		if err == nil || strings.Contains(err.Error(), "sk-") || strings.Contains(err.Error(), "hush") {
			t.Errorf("%q: error = %v, want one that quotes nothing", yaml, err)
		}
	}
}

// Any setting can hold a URL meant for another one, password included. Where
// the load refuses the value, and where it takes it, drsh config shows none
// of it.
func TestInspectShowsNoMisplacedCredentials(t *testing.T) {
	const url = "https://me:hush,hush@proxy.example/v1"
	check := func(t *testing.T, key string) {
		in, err := Inspect()
		if err != nil {
			if root, _, _ := strings.Cut(key, "."); strings.Contains(err.Error(), "hush") || !strings.Contains(err.Error(), root) {
				t.Errorf("error = %v, want one that names %s and not its value", err, root)
			}
			return
		}
		if got := fmt.Sprintf("%+v", in); strings.Contains(got, "hush") {
			t.Errorf("shown: %s", got)
		}
		for _, e := range in.Environment {
			if got := fmt.Sprintf("%v %+v", e.Value, e.Replaces); strings.Contains(got, "hush") {
				t.Errorf("shown: %s", got)
			}
		}
	}
	for _, k := range configKeys() {
		t.Run(k.key+" in the environment", func(t *testing.T) {
			inspectDir(t)
			t.Setenv(envVar(k.key), url)
			check(t, k.key)
		})
		t.Run(k.key+" in the file", func(t *testing.T) {
			dir := inspectDir(t)
			yaml := k.key + ": " + url + "\n"
			if phase, ok := strings.CutPrefix(k.key, "reasoning_effort."); ok {
				yaml = "reasoning_effort:\n  " + phase + ": " + url + "\n"
			}
			if phase, ok := strings.CutPrefix(k.key, "models."); ok {
				yaml = "models:\n  " + phase + ": " + url + "\n"
			}
			writeFile(t, filepath.Join(dir, "config.yaml"), yaml)
			check(t, k.key)
		})
	}
	for _, yaml := range []string{
		"reasoning_effort: " + url, "reasoning_effort: [\"" + url + "\"]", "reasoning_effort:\n  \"" + url + "\": low",
		"models: " + url, "models: [\"" + url + "\"]", "models:\n  \"" + url + "\": nvidia", "models:\n  plan: [\"" + url + "\"]",
		"pdf_font: {a: \"" + url + "\"}", "pdf_font: [{a: \"" + url + "\"}]",
	} {
		dir := inspectDir(t)
		writeFile(t, filepath.Join(dir, "config.yaml"), yaml+"\n")
		if _, err := Inspect(); err == nil || strings.Contains(err.Error(), "hush") {
			t.Errorf("%s: error = %v, want one without the value", yaml, err)
		}
	}
}

// A run's own errors still quote the value: it is how a typo is seen.
func TestLoadErrorStillQuotesTheValue(t *testing.T) {
	inspectDir(t)
	t.Setenv("DEEP_RESEARCH_PROVIDER", "cluade")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), `"cluade"`) {
		t.Errorf("Load error = %v, want the value", err)
	}
}

// With search off the page reader still reads the URLs the model names. Its
// stored key was left out: the environment's went in its place or, with none,
// the reader had no key.
func TestInspectScraperKeyWithSearchOff(t *testing.T) {
	for _, c := range []struct{ scraper, variable string }{
		{ServiceFirecrawl, "FIRECRAWL_API_KEY"}, {ServiceExa, "EXA_API_KEY"}, {ServiceTavily, "TAVILY_API_KEY"},
	} {
		dir := inspectDir(t)
		writeFile(t, filepath.Join(dir, "config.yaml"), "search_engine: off\nscraper: "+c.scraper+"\nfirecrawl_url: https://fc.example\n")
		store, err := auth.Load(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		base := map[string]string{ServiceFirecrawl: "https://fc.example", ServiceExa: agent.ExaURL, ServiceTavily: agent.TavilyURL}[c.scraper]
		if err := store.SetService(c.scraper, "stored", base); err != nil {
			t.Fatal(err)
		}
		check := func(when, key string, origin KeyOrigin) Inspection {
			t.Helper()
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.FirecrawlAPIKey + cfg.ExaAPIKey + cfg.TavilyAPIKey; got != key {
				t.Errorf("%s, %s: a run sends %q, want %q", c.scraper, when, got, key)
			}
			in := inspect(t)
			if want := []ServiceKey{{c.scraper, origin}}; !slices.Equal(in.ServiceKeys, want) {
				t.Errorf("%s, %s: %+v, want %+v", c.scraper, when, in.ServiceKeys, want)
			}
			return in
		}
		check("stored key alone", "stored", KeyOrigin{Source: agent.KeyFromLogin})

		t.Setenv(c.variable, "from-env")
		in := check("both keys", "stored", KeyOrigin{Source: agent.KeyFromLogin})
		if len(in.Environment) != 1 || *in.Environment[0].KeyUsed {
			t.Errorf("%s: environment = %+v, want the key not used", c.scraper, in.Environment)
		}

		// Entered for another address, the stored key does not go to this one.
		if err := store.SetService(c.scraper, "stored", "https://other.example"); err != nil {
			t.Fatal(err)
		}
		in = check("stored for another address", "from-env", KeyOrigin{Source: "the environment", Variable: c.variable})
		if len(in.Environment) != 1 || !*in.Environment[0].KeyUsed {
			t.Errorf("%s: environment = %+v, want the key used", c.scraper, in.Environment)
		}
	}
}

// Whether Claude Code comes first is the load's own answer.
func TestInspectClaudeCodeFirst(t *testing.T) {
	for name, c := range map[string]struct {
		provider, base, key string
		want                bool
	}{
		"nothing picked":               {key: "sk", want: true},
		"nothing picked, no key":       {want: true},
		"subscription":                 {provider: "claude-subscription", key: "sk", want: true},
		"API picked":                   {provider: "anthropic", key: "sk"},
		"other endpoint":               {base: "https://kimi.example/anthropic", key: "sk"},
		"subscription, keyless proxy":  {provider: "claude-subscription", base: "https://proxy.example", want: true},
		"subscription, proxy with key": {provider: "claude-subscription", base: "https://proxy.example", key: "sk"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), "provider: claude\n")
			if c.provider != "" {
				if err := auth.SaveSelection(dir, auth.Selection{Provider: c.provider, Transport: "claude",
					BaseURL: "https://api.anthropic.com", Model: "claude-x"}); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("ANTHROPIC_BASE_URL", c.base)
			t.Setenv("ANTHROPIC_API_KEY", c.key)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got := inspect(t).ClaudeCodeFirst; got != c.want || got == cfg.ClaudeAPIOnly {
				t.Errorf("ClaudeCodeFirst = %v, want %v; Load's ClaudeAPIOnly = %v", got, c.want, cfg.ClaudeAPIOnly)
			}
		})
	}
}

// Two search_fallback lists replace nothing of each other when a run asks the
// same engines for both; the variable is still listed.
func TestInspectComparesFallbackChains(t *testing.T) {
	for _, c := range []struct {
		name, yaml, value string
		replaces          bool
	}{
		{"first engine left out", "search_engine: exa\nsearch_fallback: exa,tavily\n", "tavily", false},
		{"repeated", "search_engine: exa\nsearch_fallback: [tavily, brave]\n", "Tavily,brave,tavily", false},
		{"none", "search_engine: exa\nsearch_fallback: exa\n", "off", false},
		{"search off", "search_engine: off\nsearch_fallback: exa\n", "tavily", false},
		{"other order", "search_engine: exa\nsearch_fallback: tavily,brave\n", "brave,tavily", true},
		{"other engine", "search_engine: exa\nsearch_fallback: exa,tavily\n", "brave", true},
		{"public searxng off replaces auto", "search_engine: searxng\nsearxng_url: auto\nsearch_fallback: searxng\n", "off", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), c.yaml)
			t.Setenv("DEEP_RESEARCH_SEARCH_FALLBACK", c.value)
			env := inspect(t).Environment
			if len(env) != 1 || env[0].Setting != "search_fallback" {
				t.Fatalf("environment = %+v, want search_fallback alone", env)
			}
			if got := env[0].Replaces != nil; got != c.replaces {
				t.Errorf("replaces = %+v, want one: %v", env[0].Replaces, c.replaces)
			}
		})
	}
}

// Windows ignores case in names. A key was said to come from the environment
// when the .env spelled it in lower case, and from the .env when the shell
// that set it spelled it another way.
func TestInspectKeySourceIgnoresCaseOnWindows(t *testing.T) {
	ignoresCase, start := envIgnoresCase, startEnv
	t.Cleanup(func() { envIgnoresCase, startEnv = ignoresCase, start })
	envIgnoresCase = true

	check := func(t *testing.T, source string) {
		t.Helper()
		in := inspect(t)
		if want := (KeyOrigin{Source: source, Variable: "OPENAI_API_KEY"}); in.Key != want {
			t.Errorf("key = %+v, want %+v", in.Key, want)
		}
		if len(in.Environment) != 1 || in.Environment[0].Source != source {
			t.Errorf("environment = %+v, want one from %s", in.Environment, source)
		}
	}
	t.Run("lower case in .env", func(t *testing.T) {
		dir := inspectDir(t)
		startEnv = nonEmptyEnv(nil)
		writeFile(t, filepath.Join(dir, ".env"), "openai_api_key=sk-file\n")
		check(t, filepath.Join(dir, ".env"))
	})
	t.Run("mixed case in the shell", func(t *testing.T) {
		dir := inspectDir(t)
		startEnv = nonEmptyEnv([]string{"OpenAI_Api_Key=sk-shell"})
		t.Setenv("OPENAI_API_KEY", "sk-shell")
		writeFile(t, filepath.Join(dir, ".env"), "OPENAI_API_KEY=sk-file\n")
		check(t, "your shell")
	})
	t.Run("set after the start, with a line in .env", func(t *testing.T) {
		dir := inspectDir(t)
		startEnv = nonEmptyEnv(nil)
		t.Setenv("OPENAI_API_KEY", "sk-other")
		writeFile(t, filepath.Join(dir, ".env"), "openai_api_key=sk-file\n")
		check(t, "the environment")
	})
}

// The load stops at the first variable that is not empty, spaces included,
// so one after it may set nothing. Each value names where it was put, which
// is what Load has to come to for the variable reported.
func TestInspectNamesTheVariableTheLoadTook(t *testing.T) {
	const first, legacy, own = "OPENAI_MODEL", "OPENROUTER_MODEL", "DEEP_RESEARCH_OPENAI_MODEL"
	for name, c := range map[string]struct {
		blank []string
		set   []string
		saved bool
		want  string // the variable, "" for none
	}{
		"blank, then legacy, saved":        {blank: []string{first}, set: []string{legacy}, saved: true},
		"blank, then legacy":               {blank: []string{first}, set: []string{legacy}},
		"blank, then own, saved":           {blank: []string{first}, set: []string{own}, saved: true},
		"blank, then own":                  {blank: []string{first}, set: []string{own}, want: own},
		"blank, then both":                 {blank: []string{first}, set: []string{legacy, own}, want: own},
		"blank legacy after the first":     {blank: []string{legacy}, set: []string{first}, saved: true, want: first},
		"blank legacy, then own, saved":    {blank: []string{legacy}, set: []string{own}, saved: true},
		"legacy, nothing before it, saved": {set: []string{legacy, own}, saved: true, want: legacy},
		"blank own, saved":                 {blank: []string{own}, saved: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), "openai_model: file\n")
			source := "file"
			if c.saved {
				source = "saved"
				if err := auth.SaveSelection(dir, auth.Selection{Provider: "openrouter", Transport: "openai",
					BaseURL: "https://openrouter.ai/api/v1", Model: "saved"}); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range c.blank {
				t.Setenv(v, "  ")
			}
			for _, v := range c.set {
				t.Setenv(v, v)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if want := cmp.Or(c.want, source); cfg.OpenAIModel != want {
				t.Fatalf("Load took %q, want %q", cfg.OpenAIModel, want)
			}
			got := ""
			for _, e := range inspect(t).Environment {
				got += e.Variable
			}
			if got != c.want {
				t.Errorf("reported %q, want %q", got, c.want)
			}
		})
	}
}

// The same for keys, whose origin is shown too.
func TestInspectKeyAfterABlankVariable(t *testing.T) {
	for name, c := range map[string]struct {
		variable string
		want     KeyOrigin
	}{
		"legacy name": {"OPENROUTER_API_KEY", KeyOrigin{Source: "config.yaml"}},
		"own name":    {"DEEP_RESEARCH_OPENAI_API_KEY", KeyOrigin{Source: "the environment", Variable: "DEEP_RESEARCH_OPENAI_API_KEY"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"), "openai_api_key: file\n")
			t.Setenv("OPENAI_API_KEY", " ")
			t.Setenv(c.variable, "env")
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if fromEnv := cfg.OpenAIAPIKey == "env"; fromEnv != (c.want.Variable != "") {
				t.Fatalf("Load took %q", cfg.OpenAIAPIKey)
			}
			in := inspect(t)
			if in.Key != c.want {
				t.Errorf("key = %+v, want %+v", in.Key, c.want)
			}
			if listed := len(in.Environment) == 1; listed != (c.want.Variable != "") {
				t.Errorf("environment = %+v", in.Environment)
			}
		})
	}
}

// degoog takes its key from the first variable that is not empty and reads no
// other: one of spaces alone leaves config.yaml's in use.
func TestInspectIgnoredDegoogVariable(t *testing.T) {
	const own = "DEEP_RESEARCH_DEGOOG_API_KEY"
	for name, env := range map[string]map[string]string{
		"blank, then own": {"DEGOOG_API_KEY": "  ", own: "dg-env"},
		"blank own":       {own: "  "},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			writeFile(t, filepath.Join(dir, "config.yaml"),
				"search_engine: degoog\ndegoog_url: http://localhost:4444\ndegoog_api_key: dg-file\n")
			for k, v := range env {
				t.Setenv(k, v)
			}
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DegoogAPIKey != "dg-file" {
				t.Fatalf("a run sends %q, want the file's key", cfg.DegoogAPIKey)
			}
			in := inspect(t)
			want := []ServiceKey{{ServiceDegoog, KeyOrigin{Source: "config.yaml"}}}
			if !slices.Equal(in.ServiceKeys, want) {
				t.Errorf("service keys = %+v, want %+v", in.ServiceKeys, want)
			}
			if len(in.Environment) != 0 {
				t.Errorf("environment = %+v, want none", in.Environment)
			}
		})
	}
}

func storeKey(t *testing.T, dir, provider, key, baseURL string) {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(provider, auth.Credential{Key: key, BaseURL: baseURL}); err != nil {
		t.Fatal(err)
	}
}

// loadedFallbackKey is the key Load takes for the first backup, "" when it
// stops for want of one.
func loadedFallbackKey(t *testing.T) string {
	t.Helper()
	cfg, err := Load()
	if err != nil {
		if !strings.Contains(err.Error(), "no stored API key") {
			t.Fatal(err)
		}
		return ""
	}
	return cfg.ModelFallbacks[0].APIKey
}

// A backup's key origin is worked out without the key, so it can drift from
// the one Load goes by; and a variable only a backup uses was "not used".
func TestInspectModelFallbackKeys(t *testing.T) {
	const main, toNvidia = "https://llm.example/v1", "openai_base_url: " + catalog.NvidiaBaseURL + "\n"
	env := func(name string) KeyOrigin { return KeyOrigin{Source: "the environment", Variable: name} }
	stored, none := KeyOrigin{Source: "auth.json"}, KeyOrigin{Source: KeyNone}
	for name, c := range map[string]struct {
		key, keyAt, yaml, variable string
		fallback                   string // nvidia unless set
		want                       KeyOrigin
		loads                      string // the key Load takes, "" for its error
	}{
		"stored":                     {key: "sk-stored", want: stored, loads: "sk-stored"},
		"stored over a variable":     {key: "sk-stored", yaml: toNvidia, variable: "OPENAI_API_KEY", want: stored, loads: "sk-stored"},
		"stored for another address": {key: "sk-stored", keyAt: "https://other.example/v1", want: none},
		"variable":                   {yaml: toNvidia, variable: "OPENAI_API_KEY", want: env("OPENAI_API_KEY"), loads: "sk-env"},
		"legacy variable":            {yaml: toNvidia, variable: "OPENROUTER_API_KEY", want: env("OPENROUTER_API_KEY"), loads: "sk-env"},
		"blank stored":               {key: "  ", yaml: toNvidia, variable: "OPENAI_API_KEY", want: env("OPENAI_API_KEY"), loads: "sk-env"},
		"variable for another":       {variable: "OPENAI_API_KEY", want: none},
		"file":                       {yaml: toNvidia + "openai_api_key: sk-file\n", want: KeyOrigin{Source: "config.yaml"}, loads: "sk-file"},
		"none":                       {want: none},
		"ollama":                     {fallback: "ollama:qwen3:8b", want: none, loads: auth.NoKey},
	} {
		t.Run(name, func(t *testing.T) {
			dir := inspectDir(t)
			fallback := cmp.Or(c.fallback, "nvidia:some/model")
			writeFile(t, filepath.Join(dir, "config.yaml"), c.yaml+"model_fallback: "+fallback+"\n")
			if err := auth.SaveSelection(dir, auth.Selection{Provider: catalog.Custom, Transport: "openai", BaseURL: main, Model: "m"}); err != nil {
				t.Fatal(err)
			}
			storeKey(t, dir, catalog.Custom, "sk-main", main)
			if c.key != "" {
				storeKey(t, dir, catalog.NvidiaID, c.key, cmp.Or(c.keyAt, catalog.NvidiaBaseURL))
			}
			if c.variable != "" {
				t.Setenv(c.variable, "sk-env")
			}

			if loaded := loadedFallbackKey(t); loaded != c.loads {
				t.Errorf("Load took %q, want %q", loaded, c.loads)
			}
			in := inspect(t)
			if want := []ModelFallbackKey{{fallback, c.want}}; !slices.Equal(in.ModelFallbackKeys, want) {
				t.Errorf("fallback keys = %+v, want %+v", in.ModelFallbackKeys, want)
			}
			if in.Key != stored {
				t.Errorf("main key = %+v, want %+v", in.Key, stored)
			}
			for _, e := range in.Environment {
				if used := c.want.Variable == e.Variable; e.KeyUsed == nil || *e.KeyUsed != used {
					t.Errorf("%s: used = %v, want %v", e.Variable, e.KeyUsed, used)
				}
			}
		})
	}
}
