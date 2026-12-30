package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
)

// clearSearchEnv unsets every variable that sets a search setting, so .env
// files in the test take effect: godotenv leaves a variable that is set, even
// to "", alone.
func clearSearchEnv(t *testing.T) {
	t.Helper()
	clearProviderEnv(t)
	for _, k := range []string{"SEARXNG_URL", "FIRECRAWL_URL", "FIRECRAWL_API_KEY", "EXA_API_KEY", "TAVILY_API_KEY", "BRAVE_API_KEY", "DEGOOG_URL", "DEGOOG_API_KEY", "DEEP_RESEARCH_DEGOOG_URL", "DEEP_RESEARCH_DEGOOG_API_KEY",
		"OPENSERP_URL", "DEEP_RESEARCH_OPENSERP_URL", "DEEP_RESEARCH_OPENSERP_ENGINES",
		"DEEP_RESEARCH_SEARCH_ENGINE", "DEEP_RESEARCH_SCRAPER", "DEEP_RESEARCH_SEARXNG_URL", "DEEP_RESEARCH_FIRECRAWL_URL",
		"DEEP_RESEARCH_EXA_API_KEY", "DEEP_RESEARCH_TAVILY_API_KEY", "DEEP_RESEARCH_BRAVE_API_KEY", "DEEP_RESEARCH_FIRECRAWL_API_KEY"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	old := startEnv
	startEnv = map[string]string{}
	t.Cleanup(func() { startEnv = old })
}

// TestPatchYAMLKeepsTheRest: setup changes the keys it owns and no other
// byte of a file the reader wrote and commented.
func TestPatchYAMLKeepsTheRest(t *testing.T) {
	in := "# my settings\nparallelism: 6\n\nsearxng_url: http://old:8888 # the old box\n" +
		"# scraper: firecrawl\nmodel_call_timeout: 300s\n"
	out, err := patchYAML(in, [][2]string{{"searxng_url", "auto"}, {"scraper", "none"}, {"search_engine", "off"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "# my settings\nparallelism: 6\n\nsearxng_url: \"auto\"\n" +
		"scraper: \"none\"\nmodel_call_timeout: 300s\nsearch_engine: \"off\"\n"
	if out != want {
		t.Errorf("patched:\n%s\nwant:\n%s", out, want)
	}
}

// A list with an item per line stayed below the value that replaced it, and
// the file no longer parsed.
func TestPatchYAMLReplacesAWholeList(t *testing.T) {
	for name, list := range map[string]string{
		"indented": "model_fallback:\n  - nvidia\n  # not now\n\n  - google-ai-studio:gemini-3.5-flash\n",
		"flush":    "model_fallback:\n- nvidia\n  # not now\n\n-\n  ollama:m\n",
		"flow":     "model_fallback: [nvidia,\n  # not now\n\n  ollama:m\n]\n",
	} {
		out, err := patchYAML("concurrency: 2\n"+list+"# next\nharness: Pi\npdf_font:\n  - a.ttf\n", [][2]string{{"model_fallback", "off"}}, true)
		want := "concurrency: 2\nmodel_fallback: \"off\"\n  # not now\n\n# next\nharness: Pi\npdf_font:\n  - a.ttf\n"
		if err != nil || out != want {
			t.Errorf("%s: %v\n%s\nwant:\n%s", name, err, out, want)
		}
	}
}

// setup model --fallback deleted what the reader had noted beside the value.
func TestPatchYAMLKeepsNotes(t *testing.T) {
	for in, want := range map[string]string{
		"model_fallback: nvidia # free tier only\n":          "model_fallback: \"off\" # free tier only\n",
		"model_fallback: 'it''s #1, a' \t# don't \"drop\"\n": "model_fallback: \"off\" # don't \"drop\"\n",
		"model_fallback: \"a \\\" # b\" # c\n":               "model_fallback: \"off\" # c\n",
		"model_fallback: don't#1\n":                          "model_fallback: \"off\"\n",
		"model_fallback: # mine\n  - nvidia # free\n  # later\n  - 'a #1'\n  - ollama:m   # local\nharness: Pi # x\n": "model_fallback: \"off\" # mine\n  # free\n  # later\n  # local\nharness: Pi # x\n",
		"model_fallback: [nvidia, # free\n  ollama:m # local\n] # end\nharness: Pi\n":                                 "model_fallback: \"off\" # free\n  # local\n  # end\nharness: Pi\n",
	} {
		if out, err := patchYAML(in, [][2]string{{"model_fallback", "off"}}, true); err != nil || out != want {
			t.Errorf("%q: %v\n%s\nwant:\n%s", in, err, out, want)
		}
	}
}

// TestSearchFileStartsFromTheDefaults: with no config.yaml, setup writes the
// default one with its examples turned into the settings chosen.
func TestSearchFileStartsFromTheDefaults(t *testing.T) {
	dir := t.TempDir()
	p, err := SearchFile(dir, SearchSettings{Engine: "searxng", SearXNGURL: "http://localhost:8888"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Write(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"\nsearxng_url: \"http://localhost:8888\"\n", "\nsearch_engine: \"searxng\"\n", "concurrency: 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("config.yaml lacks %q", want)
		}
	}
	if strings.Contains(got, "# searxng_url:") {
		t.Error("the example line was kept beside the setting")
	}
}

func TestSearchFileRefusesABrokenFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.yaml"), "parallelism: [3\n")
	if _, err := SearchFile(dir, SearchSettings{Engine: "off"}); err == nil || !strings.Contains(err.Error(), "does not parse") {
		t.Errorf("err = %v", err)
	}
}

// TestStoredServiceKeyBeatsTheEnvironment: a key setup stored is the one
// meant; EXA_API_KEY is the fallback, as OPENAI_API_KEY is for the model.
func TestStoredServiceKeyBeatsTheEnvironment(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("EXA_API_KEY", "exa-env")
	t.Setenv("TAVILY_API_KEY", "tavily-env")
	// Exa searches and Tavily reads pages, so both keys are used.
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "exa")
	t.Setenv("DEEP_RESEARCH_SCRAPER", "tavily")
	cfg := loginIn(t, nil, map[string]auth.Credential{
		auth.ServiceID("exa"): {Type: auth.TypeService, Key: "exa-stored", BaseURL: agent.ExaURL}})
	if cfg.ExaAPIKey != "exa-stored" || cfg.TavilyAPIKey != "tavily-env" {
		t.Errorf("exa %q, tavily %q", cfg.ExaAPIKey, cfg.TavilyAPIKey)
	}
	if cfg.OpenAIAPIKey != "" {
		t.Errorf("a service key reached the model: %q", cfg.OpenAIAPIKey)
	}
}

// TestStoredBraveKeyIsUsedOnBrave: setup stores Brave's key like Exa's,
// for Brave's address, and a run on Brave takes it over BRAVE_API_KEY.
func TestStoredBraveKeyIsUsedOnBrave(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("BRAVE_API_KEY", "brave-env")
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "brave")
	cfg := loginIn(t, nil, map[string]auth.Credential{
		auth.ServiceID("brave"): {Type: auth.TypeService, Key: "brave-stored", BaseURL: agent.BraveURL}})
	if cfg.BraveAPIKey != "brave-stored" {
		t.Errorf("brave %q", cfg.BraveAPIKey)
	}
	if cfg.ServiceFallbackKey("brave", agent.BraveURL) != "brave-env" {
		t.Errorf("fallback %q", cfg.ServiceFallbackKey("brave", agent.BraveURL))
	}
}

// TestBraveAsScraperResolvesNoKey: scraper: brave is refused as a setting;
// a stored Brave key behind a command that fails must not be run first.
func TestBraveAsScraperResolvesNoKey(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("DEEP_RESEARCH_SCRAPER", "brave")
	cfg := loginIn(t, nil, map[string]auth.Credential{
		auth.ServiceID("brave"): {Type: auth.TypeService, Key: "!exit 1", BaseURL: agent.BraveURL}})
	if cfg.BraveAPIKey != "" {
		t.Errorf("brave key resolved: %q", cfg.BraveAPIKey)
	}
}

// TestFirecrawlKeyStaysWithItsAddress: a hosted Firecrawl key is not sent to
// a FIRECRAWL_URL pointed at another server.
func TestFirecrawlKeyStaysWithItsAddress(t *testing.T) {
	clearSearchEnv(t)
	creds := map[string]auth.Credential{
		auth.ServiceID("firecrawl"): {Type: auth.TypeService, Key: "fc-stored", BaseURL: agent.FirecrawlURL}}
	t.Setenv("FIRECRAWL_URL", agent.FirecrawlURL)
	if cfg := loginIn(t, nil, creds); cfg.FirecrawlAPIKey != "fc-stored" {
		t.Errorf("hosted: key %q", cfg.FirecrawlAPIKey)
	}
	t.Setenv("FIRECRAWL_URL", "http://elsewhere:3002")
	cfg := loginIn(t, nil, creds)
	if cfg.FirecrawlAPIKey != "" {
		t.Errorf("the hosted key went to another server: %q", cfg.FirecrawlAPIKey)
	}
	// And the same holds for a draft that moves Firecrawl.
	store, _ := auth.Load(os.Getenv("DEEP_RESEARCH_CONFIG_DIR"), nil)
	_ = store.SetService("firecrawl", "fc-stored", agent.FirecrawlURL)
	t.Setenv("FIRECRAWL_URL", "")
	draft, err := cfg.WithSearch(SearchSettings{Engine: "searxng", SearXNGURL: "auto", Scraper: "firecrawl",
		FirecrawlURL: "http://mine:3002"}, nil, store)
	if err != nil || draft.FirecrawlAPIKey != "" || draft.FirecrawlURL != "http://mine:3002" {
		t.Errorf("draft: %q at %q, %v", draft.FirecrawlAPIKey, draft.FirecrawlURL, err)
	}
}

// TestWithSearchKeepsWhatTheEnvironmentSets: a draft is checked as a run
// would resolve it, so an override in the environment is what is checked.
func TestWithSearchKeepsWhatTheEnvironmentSets(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("SEARXNG_URL", "http://env:8888")
	cfg := loginIn(t, nil, nil)
	draft, err := cfg.WithSearch(SearchSettings{Engine: "searxng", SearXNGURL: "auto", Scraper: "exa"},
		map[string]auth.Credential{"exa": {Key: "typed", BaseURL: agent.ExaURL}}, auth.Empty())
	if err != nil {
		t.Fatal(err)
	}
	if draft.SearXNGURL != "http://env:8888" || draft.Scraper != "exa" || draft.ExaAPIKey != "typed" {
		t.Errorf("draft = %q %q %q", draft.SearXNGURL, draft.Scraper, draft.ExaAPIKey)
	}
}

// TestOverridesNameTheirFile: a SEARXNG_URL from the config dir's .env, as
// init --docker wrote it, is named with that file, so the reader knows which
// line to remove; one setting what was chosen is no override.
func TestOverridesNameTheirFile(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	writeFile(t, filepath.Join(dir, ".env"), "SEARXNG_URL=http://localhost:8888\n")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	got := SearchOverrides(SearchSettings{Engine: "searxng", SearXNGURL: "auto"})
	if len(got) != 1 || got[0].Var != "SEARXNG_URL" || got[0].Source != filepath.Join(dir, ".env") {
		t.Fatalf("overrides = %+v", got)
	}
	if got := SearchOverrides(SearchSettings{Engine: "searxng", SearXNGURL: "http://localhost:8888/"}); len(got) != 0 {
		t.Errorf("the same address counted as an override: %+v", got)
	}
	if got := SearchOverrides(SearchSettings{Engine: "exa"}); len(got) != 0 {
		t.Errorf("a SearXNG address overrides nothing once Exa searches: %+v", got)
	}
	t.Setenv("OPENAI_MODEL", "x/y")
	sel := auth.Selection{Provider: "openrouter", Transport: "openai", BaseURL: "https://openrouter.ai/api/v1", Model: "a/b"}
	if got := ModelOverrides(sel); len(got) != 1 || got[0].Var != "OPENAI_MODEL" || got[0].Source != "the environment" {
		t.Errorf("model overrides = %+v", got)
	}
}

// TestTypedKeyStaysWithItsAddress: a hosted Firecrawl key typed in setup is
// not sent, by setup's check, to a FIRECRAWL_URL the environment points
// elsewhere; a run would not send the stored key there either.
func TestTypedKeyStaysWithItsAddress(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("FIRECRAWL_URL", "http://elsewhere:3002")
	cfg := loginIn(t, nil, nil)
	draft, err := cfg.WithSearch(SearchSettings{Engine: "searxng", SearXNGURL: "auto", Scraper: "firecrawl",
		FirecrawlURL: agent.FirecrawlURL}, map[string]auth.Credential{"firecrawl": {Key: "fc-typed", BaseURL: agent.FirecrawlURL}},
		auth.Empty())
	if err != nil {
		t.Fatal(err)
	}
	if draft.FirecrawlURL != "http://elsewhere:3002" || draft.FirecrawlAPIKey == "fc-typed" {
		t.Errorf("the typed key went to %s: %q", draft.FirecrawlURL, draft.FirecrawlAPIKey)
	}
}

// TestTypedKeyCommandIsRun: a "!command" typed in setup is checked with what
// it prints, as a run uses it; sent as typed it is a certain 401.
func TestTypedKeyCommandIsRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	clearSearchEnv(t)
	cfg := loginIn(t, nil, nil)
	draft, err := cfg.WithSearch(SearchSettings{Engine: "exa"}, map[string]auth.Credential{"exa": {Key: "!echo exa-1", BaseURL: agent.ExaURL}},
		auth.Empty())
	if err != nil || draft.ExaAPIKey != "exa-1" {
		t.Errorf("key %q, %v", draft.ExaAPIKey, err)
	}
}

// TestUnusedServiceKeyIsNotRun: a stored key whose command fails stops only
// a run that uses its service; one on SearXNG never runs it.
func TestUnusedServiceKeyIsNotRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	clearSearchEnv(t)
	creds := map[string]auth.Credential{
		auth.ServiceID("tavily"): {Type: auth.TypeService, Key: "!exit 1", BaseURL: agent.TavilyURL}}
	loginIn(t, nil, creds) // Fatal when Load fails
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "tavily")
	if _, err := Load(); err == nil {
		t.Error("a run on Tavily loaded without its key")
	}
}

// TestUseLocalSearXNGSwitchesCleanlyWithSearchFile: init --docker writes to
// config.yaml rather than .env, so a later setup search change takes effect
// on Load without a stale SEARXNG_URL in .env shadowing it.
func TestUseLocalSearXNGSwitchesCleanlyWithSearchFile(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	writeFile(t, filepath.Join(dir, "config.yaml"), embeddedConfig("config.yaml"))
	writeFile(t, filepath.Join(dir, ".env"), EnvTemplate)
	if wrote, err := UseLocalSearXNG(dir); err != nil || !wrote {
		t.Fatalf("UseLocalSearXNG: wrote=%v err=%v", wrote, err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SearchEngine != "searxng" || cfg.SearXNGURL != LocalSearXNG {
		t.Fatalf("after UseLocalSearXNG: engine=%q url=%q", cfg.SearchEngine, cfg.SearXNGURL)
	}
	p, err := SearchFile(dir, SearchSettings{Engine: "searxng", SearXNGURL: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Write(); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SearchEngine != "searxng" || cfg.SearXNGURL != "auto" {
		t.Errorf("after switching to auto: engine=%q url=%q, want searxng auto", cfg.SearchEngine, cfg.SearXNGURL)
	}
	if got := SearchOverrides(SearchSettings{Engine: "searxng", SearXNGURL: "auto"}); len(got) != 0 {
		t.Errorf("unexpected overrides after switching: %+v", got)
	}
}

// TestSearchOverridesInReadsDotEnvWithoutMutatingEnv: init --docker has not
// called Load, so SearchOverridesIn reads dir's .env directly without setting
// process env vars, lets shell vars win over .env, and skips unset fields.
func TestSearchOverridesInReadsDotEnvWithoutMutatingEnv(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	writeFile(t, envPath, "SEARXNG_URL=http://other.example:8888\nDEEP_RESEARCH_SCRAPER=firecrawl\n")

	want := SearchSettings{Engine: "searxng", SearXNGURL: LocalSearXNG}
	got, err := SearchOverridesIn(dir, want)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Var != "SEARXNG_URL" || got[0].Value != "http://other.example:8888" || got[0].Source != envPath {
		t.Fatalf("SearchOverridesIn = %+v, want SEARXNG_URL from %s (and no scraper false positive)", got, envPath)
	}
	if _, exists := os.LookupEnv("SEARXNG_URL"); exists {
		t.Error("SearchOverridesIn mutated process env")
	}

	// Process env wins over .env, just as Load does.
	t.Setenv("SEARXNG_URL", "http://shell.example:8888")
	got, err = SearchOverridesIn(dir, want)
	if err != nil || len(got) != 1 || got[0].Value != "http://shell.example:8888" || got[0].Source != "the environment" {
		t.Errorf("with env set: SearchOverridesIn = %+v, %v", got, err)
	}
}

// Windows ignores case in names, so a lower-case searxng_url in the .env
// takes effect in a run there; init --docker did not warn about it.
func TestSearchOverridesInFollowsTheSystemsNameCase(t *testing.T) {
	ignoresCase := envIgnoresCase
	t.Cleanup(func() { envIgnoresCase = ignoresCase })
	clearSearchEnv(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	writeFile(t, envPath, "searxng_url=http://other.example:8080\n")
	before := os.Environ()
	want := SearchSettings{Engine: "searxng", SearXNGURL: LocalSearXNG}

	envIgnoresCase = true
	got, err := SearchOverridesIn(dir, want)
	if o := (Override{Setting: "searxng_url", Var: "SEARXNG_URL", Value: "http://other.example:8080", Source: envPath}); err != nil || len(got) != 1 || got[0] != o {
		t.Errorf("ignoring case: SearchOverridesIn = %+v, %v; want %+v", got, err, o)
	}
	envIgnoresCase = false
	if got, err := SearchOverridesIn(dir, want); err != nil || len(got) != 0 {
		t.Errorf("minding case: SearchOverridesIn = %+v, %v; want none", got, err)
	}
	if !slices.Equal(before, os.Environ()) {
		t.Error("SearchOverridesIn changed the process environment")
	}

	envIgnoresCase = true
	t.Setenv("SEARXNG_URL", "http://shell.example:8888")
	if got, err := SearchOverridesIn(dir, want); err != nil || len(got) != 1 || got[0].Value != "http://shell.example:8888" || got[0].Source == envPath {
		t.Errorf("with the shell's set: SearchOverridesIn = %+v, %v", got, err)
	}
}

// A .env the load refuses was ignored without a word. Its error is returned,
// without the file's content, and the shell's variables are still checked.
func TestSearchOverridesInReportsAnUnreadableDotEnv(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	writeFile(t, envPath, "OPENAI_API_KEY=\"sk-secret\n")
	t.Setenv("SEARXNG_URL", "http://shell.example:8888")
	got, err := SearchOverridesIn(dir, SearchSettings{Engine: "searxng", SearXNGURL: LocalSearXNG})
	if err == nil || !strings.Contains(err.Error(), envPath) || strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("err = %v, want one naming %s and none of its content", err, envPath)
	}
	if len(got) != 1 || got[0].Value != "http://shell.example:8888" {
		t.Errorf("SearchOverridesIn = %+v, want the shell's", got)
	}
}

// TestDegoogSettingsThroughEveryChannel: degoog's address and key come from
// config.yaml, and from the environment under either name, which wins.
func TestDegoogSettingsThroughEveryChannel(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	want := func(url, key string) {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DegoogURL != url || cfg.DegoogAPIKey != key {
			t.Errorf("url %q, key %q; want %q, %q", cfg.DegoogURL, cfg.DegoogAPIKey, url, key)
		}
	}
	want("", "")
	writeFile(t, filepath.Join(dir, "config.yaml"), "search_engine: degoog\ndegoog_url: http://file:4444\ndegoog_api_key: file-key\n")
	want("http://file:4444", "file-key")
	t.Setenv("DEEP_RESEARCH_DEGOOG_URL", "http://prefixed:4444")
	t.Setenv("DEEP_RESEARCH_DEGOOG_API_KEY", "prefixed-key")
	want("http://prefixed:4444", "prefixed-key")
	t.Setenv("DEGOOG_URL", "http://env:4444")
	t.Setenv("DEGOOG_API_KEY", "env-key")
	want("http://env:4444", "env-key")
}

// TestDegoogHomes: a key belongs to a saved address, the one beside it or the
// one runs send it to, and never to one only this shell has.
func TestDegoogHomes(t *testing.T) {
	for _, tc := range []struct{ file, dotEnv, shell, env, config string }{
		{"", "", "", "", ""},
		{"", "", "new", "new", "new"},
		{"file", "", "new", "file", "file"},
		{"", "dotenv", "new", "dotenv", "dotenv"},
		{"file", "dotenv", "new", "dotenv", "file"},
	} {
		if env, config := degoogHomes(tc.file, tc.dotEnv, tc.shell); env != tc.env || config != tc.config {
			t.Errorf("config.yaml %q, .env %q, shell %q: %q, %q; want %q, %q", tc.file, tc.dotEnv, tc.shell, env, config, tc.env, tc.config)
		}
	}
}

// TestDegoogKeysAt: at an address only a key for it is used, the
// environment's first, and one with no address goes anywhere.
func TestDegoogKeysAt(t *testing.T) {
	env, file := BoundKey{"env", "http://a"}, BoundKey{"file", "http://b"}
	for name, tc := range map[string]struct {
		keys            DegoogKeys
		base, key, held string
	}{
		"the environment's":       {DegoogKeys{env, file}, "http://a/", "env", ""},
		"config.yaml's":           {DegoogKeys{env, file}, "http://b", "file", ""},
		"neither's":               {DegoogKeys{env, file}, "http://c", "", "http://a"},
		"config.yaml's alone":     {DegoogKeys{BoundKey{"", "http://a"}, file}, "http://c", "", "http://b"},
		"no address":              {DegoogKeys{BoundKey{"env", ""}, BoundKey{"file", ""}}, "http://c", "env", ""},
		"an address without keys": {DegoogKeys{BoundKey{"", "http://a"}, BoundKey{"", "http://a"}}, "http://c", "", ""},
	} {
		if key, held := tc.keys.At(tc.base), tc.keys.HeldFor(tc.base); key != tc.key || held != tc.held {
			t.Errorf("%s: %q, held for %q; want %q, %q", name, key, held, tc.key, tc.held)
		}
	}
}

// TestDegoogKeyStaysWithItsAddress: a key stored for one degoog is not sent
// to another, and scraper: degoog, refused as a setting, resolves none.
func TestDegoogKeyStaysWithItsAddress(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "degoog")
	creds := map[string]auth.Credential{
		auth.ServiceID("degoog"): {Type: auth.TypeService, Key: "dg-stored", BaseURL: "http://localhost:4444"}}
	t.Setenv("DEGOOG_URL", "http://localhost:4444/")
	if cfg := loginIn(t, nil, creds); cfg.DegoogAPIKey != "dg-stored" {
		t.Errorf("key %q", cfg.DegoogAPIKey)
	}
	t.Setenv("DEGOOG_URL", "http://elsewhere:4444")
	if cfg := loginIn(t, nil, creds); cfg.DegoogAPIKey != "" {
		t.Errorf("sent elsewhere: %q", cfg.DegoogAPIKey)
	}
	t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", "searxng")
	t.Setenv("DEEP_RESEARCH_SCRAPER", "degoog")
	t.Setenv("DEGOOG_URL", "http://localhost:4444")
	if cfg := loginIn(t, nil, creds); cfg.DegoogAPIKey != "" {
		t.Errorf("resolved for a scraper: %q", cfg.DegoogAPIKey)
	}
}

// TestOpenSERPSettingsThroughEveryChannel: OpenSERP's address and engine
// order come from config.yaml, the order as a string or a list, and from the
// environment, which wins. OPENSERP_ENGINES is not one of drsh's names.
func TestOpenSERPSettingsThroughEveryChannel(t *testing.T) {
	clearSearchEnv(t)
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	want := func(url, engines string) {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.OpenSERPURL != url || cfg.OpenSERPEngines != engines {
			t.Errorf("url %q, engines %q; want %q, %q", cfg.OpenSERPURL, cfg.OpenSERPEngines, url, engines)
		}
	}
	t.Setenv("OPENSERP_ENGINES", "yandex")
	want("", "")
	writeFile(t, filepath.Join(dir, "config.yaml"), "openserp_url: http://file:7000\nopenserp_engines: [bing, google]\n")
	want("http://file:7000", "bing,google")
	writeFile(t, filepath.Join(dir, "config.yaml"), "openserp_url: http://file:7000\nopenserp_engines: google,bing\n")
	want("http://file:7000", "google,bing")
	t.Setenv("DEEP_RESEARCH_OPENSERP_URL", "http://prefixed:7000")
	t.Setenv("DEEP_RESEARCH_OPENSERP_ENGINES", "ecosia")
	want("http://prefixed:7000", "ecosia")
	t.Setenv("OPENSERP_URL", "http://env:7000")
	want("http://env:7000", "ecosia")
	// Setup's check asks where a run would.
	cfg, err := Config{}.WithSearch(SearchSettings{Engine: "openserp", OpenSERPURL: "http://chosen:7000"}, nil, auth.Empty())
	if err != nil || cfg.OpenSERPURL != "http://env:7000" {
		t.Errorf("checked at %q, %v", cfg.OpenSERPURL, err)
	}
	if o := SearchOverrides(SearchSettings{Engine: "openserp", OpenSERPURL: "http://chosen:7000"}); len(o) != 1 || o[0].Var != "OPENSERP_URL" {
		t.Errorf("overrides = %+v", o)
	}
}

// search_fallback comes from the environment, config.yaml (as text or a
// list) or nowhere, and a stored key of an engine it names is used.
func TestSearchFallbackSetting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	for _, k := range []string{"DEEP_RESEARCH_SEARCH_FALLBACK", "DEEP_RESEARCH_SEARCH_ENGINE", "SEARXNG_URL", "DEEP_RESEARCH_SEARXNG_URL"} {
		t.Setenv(k, "")
	}
	for _, tc := range []struct {
		yaml, env, want string
		unset           bool
	}{
		{"", "", "", true},
		{"search_fallback: Degoog, openserp\nsearxng_url: auto\n", "", "degoog,openserp", false},
		{"search_fallback: [degoog, openserp]\n", "", "degoog,openserp", true},
		{"search_fallback: degoog\n", "off", "", true},
		{"search_fallback: degoog\n", "exa", "exa", true},
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEEP_RESEARCH_SEARCH_FALLBACK", tc.env)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SearchFallback != tc.want || cfg.SearXNGUnset != tc.unset || cfg.SearXNGURL != "auto" {
			t.Errorf("%q with %q: %q, unset %v, url %q", tc.yaml, tc.env, cfg.SearchFallback, cfg.SearXNGUnset, cfg.SearXNGURL)
		}
		if got := cfg.usesService("exa"); got != (tc.want == "exa") {
			t.Errorf("%q: uses exa %v", tc.want, got)
		}
	}
}

// TestSearchOffResolvesOnlyTheReadersKey: with search off a run needs the
// reader's stored key alone. One that cannot be read stops it; a vault locked
// on any other service's, a fallback engine's included, does not.
func TestSearchOffResolvesOnlyTheReadersKey(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk")
	const locked = "!exit 1"
	for _, tc := range []struct {
		name, off, exa, tavily string
		wantErr                bool
	}{
		{"others locked", "search_engine: off\n", locked, "tavily-stored", false},
		{"others locked, searxng_url off", "searxng_url: off\n", locked, "tavily-stored", false},
		{"reader locked", "search_engine: off\n", "exa-stored", locked, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
			writeFile(t, filepath.Join(dir, "config.yaml"), tc.off+"search_fallback: exa,brave\nscraper: tavily\n")
			store, err := auth.Load(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []struct{ name, key, base string }{
				{ServiceExa, tc.exa, agent.ExaURL}, {ServiceTavily, tc.tavily, agent.TavilyURL}, {ServiceBrave, locked, agent.BraveURL},
			} {
				if err := store.SetService(s.name, s.key, s.base); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := Load()
			if tc.wantErr {
				if _, ok := errors.AsType[ServiceKeyError](err); !ok || !strings.Contains(err.Error(), "tavily") {
					t.Fatalf("Load error = %v, want one about the tavily key", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TavilyAPIKey != "tavily-stored" || cfg.ExaAPIKey != "" || cfg.BraveAPIKey != "" {
				t.Errorf("tavily %q, exa %q, brave %q; want tavily's alone", cfg.TavilyAPIKey, cfg.ExaAPIKey, cfg.BraveAPIKey)
			}
		})
	}
}

// TestLoadScraperResolvesOnlyTheReadersKey: a check of page reading runs no
// key command but its own service's, and reads the others from nowhere.
func TestLoadScraperResolvesOnlyTheReadersKey(t *testing.T) {
	clearSearchEnv(t)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "https://model.example/v1")
	creds := map[string]auth.Credential{
		"custom":                 {Type: "api_key", Key: "model-stored", BaseURL: "https://model.example/v1"},
		auth.ServiceID("exa"):    {Type: auth.TypeService, Key: "exa-stored", BaseURL: agent.ExaURL},
		auth.ServiceID("tavily"): {Type: auth.TypeService, Key: "tavily-stored", BaseURL: agent.TavilyURL},
	}
	for _, tc := range []struct{ engine, scraper, exa, tavily string }{
		{"exa", "tavily", "", "tavily-stored"},
		{"exa", "exa", "exa-stored", ""},
		{"exa", "", "", ""},
		{"exa", "direct", "", ""},
		// With search off the reader reads the URLs the model names.
		{"off", "tavily", "", "tavily-stored"},
		{"off", "exa", "exa-stored", ""},
		{"off", "direct", "", ""},
	} {
		t.Setenv("DEEP_RESEARCH_SEARCH_ENGINE", tc.engine)
		t.Setenv("DEEP_RESEARCH_SCRAPER", tc.scraper)
		full := loginIn(t, nil, creds)
		if full.OpenAIAPIKey != "model-stored" {
			t.Fatalf("a run's model key = %q", full.OpenAIAPIKey)
		}
		if tc.scraper == "tavily" && full.TavilyAPIKey != tc.tavily {
			t.Errorf("%s: a run reads pages with key %q, the check with %q", tc.engine, full.TavilyAPIKey, tc.tavily)
		}
		cfg, err := LoadScraper()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ExaAPIKey != tc.exa || cfg.TavilyAPIKey != tc.tavily || cfg.OpenAIAPIKey != "" {
			t.Errorf("%s, scraper %q: exa %q, tavily %q, model %q", tc.engine, tc.scraper, cfg.ExaAPIKey, cfg.TavilyAPIKey, cfg.OpenAIAPIKey)
		}
	}
}
