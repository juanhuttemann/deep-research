package config

import (
	"cmp"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Inspection is the configuration a run started now would take, and where it
// comes from, for `drsh config`. It holds no secret: a key is only its source,
// and an address has lost its credentials (tools.SafeEndpoint).
type Inspection struct {
	Dir   string
	Files []ConfigFile
	// Unread are the working directory's files that hold deep-research
	// settings no run reads (StrayFiles).
	Unread []string

	Provider, Endpoint, Model, Harness string
	ModelFallback                      []string
	Key                                KeyOrigin
	// ModelFallbackKeys are the keys of ModelFallback's entries, in its order.
	ModelFallbackKeys []ModelFallbackKey
	// PhaseModelKeys are the phases with a model of their own and its key.
	PhaseModelKeys []PhaseModelKey
	// ClaudeCodeFirst says a run tries Claude Code's sign-in before Endpoint
	// and Key, which are then the fallback. Whether it is signed in is not
	// looked at.
	ClaudeCodeFirst bool
	// ServiceKeys are the search services a run uses that take a key.
	ServiceKeys []ServiceKey

	// Settings is every other setting, each in its Group.
	Settings []ResolvedSetting
	// Environment is each variable that sets a config.yaml key.
	Environment []EnvironmentSetting
}

// ConfigFile is one file of the config directory.
type ConfigFile struct {
	Name  string
	Found bool
}

// KeyNone is a KeyOrigin with no key.
const KeyNone = "none"

// KeyOrigin is where a key comes from, never the key.
type KeyOrigin struct {
	// Source is auth.json, config.yaml, KeyNone, or for a variable where it
	// was set: "your shell" or the .env's path.
	Source string `json:"source"`
	// Variable is the environment variable that holds the key.
	Variable string `json:"variable,omitempty"`
	// Command says the key is what a stored "!command" prints. It is not run.
	Command bool `json:"command,omitempty"`
}

// ServiceKey is the key of the service called Name.
type ServiceKey struct {
	Name string
	KeyOrigin
}

// ModelFallbackKey is the key of the model_fallback entry shown as Fallback.
type ModelFallbackKey struct {
	Fallback string `json:"fallback"`
	KeyOrigin
}

// The groups of Inspection.Settings, in the order they are shown.
const (
	GroupSearch = "search"
	GroupRun    = "run"
	GroupModels = "models"
	GroupLimits = "limits"
	GroupApp    = "app"
	GroupEffort = "reasoning_effort"
)

// ResolvedSetting is a setting with the value a run takes: a string, bool,
// int, int64, float64, []string, ModelPrices or ServiceRates.
type ResolvedSetting struct {
	Key, Group string
	Value      any
}

// EnvironmentSetting is a variable that sets a config.yaml key.
type EnvironmentSetting struct {
	Setting  string `json:"setting"`
	Variable string `json:"variable"`
	// Source is where the variable was set, as in Override.
	Source string `json:"source"`
	// Value is what the setting came to; nil for a key.
	Value any `json:"value,omitempty"`
	// KeyUsed is set for a key only: whether a run sends it. A key stored by
	// setup or login wins over it, and it goes to no other endpoint.
	KeyUsed *bool `json:"key_used,omitempty"`
	// Fallback is set for a key used only after Claude Code's sign-in.
	Fallback bool `json:"fallback,omitempty"`
	// Replaces is the different value it wins over, if a file has one.
	Replaces *Replaced `json:"replaces,omitempty"`
}

// Replaced is a file's value that a variable wins over; no Value for a key.
type Replaced struct {
	File  string `json:"file"`
	Value string `json:"value,omitempty"`
}

// valueKind is how a setting's text is compared and shown.
type valueKind int

const (
	kindText  valueKind = iota // a name the load reads in any case
	kindExact                  // a command or a model, used as written
	kindList
	kindAddress
	kindAddresses // comma-separated
	kindPaths     // joined as pdfFonts reads them
	kindEffort
	kindSecret
)

// configKey is one config.yaml key: what sets it, and what it came to.
type configKey struct {
	key, group string // no group: shown elsewhere, or a key
	kind       valueKind
	env        []string // its variables besides DEEP_RESEARCH_<KEY>
	old        string   // its former name, still read
	value      func(Config) any
	saved      func(auth.Selection) string // model.json's value
	// same compares two values where kind alone cannot.
	same func(c Config, a, b string) bool
	// redact is a file's value as it may be printed, where kind alone cannot
	// tell. A key with it has a value that is redacted already.
	redact func(string) string
	// read is what a run takes from config.yaml's value, for a key whose text
	// the load converts. That is compared with what the run did take: "true "
	// is false to the load and "6 " no number, which the text does not show.
	read func(file *viper.Viper, name string) any
	// firstOnly: the load reads the first variable that is not empty and no
	// other (degoogKeys).
	firstOnly bool
}

// configKeys is every config.yaml key Load reads.
// TestInspectKnowsEveryConfigKey fails on one config.yaml has and this lacks.
func configKeys() []configKey {
	openai := func(sel auth.Selection) auth.Selection { return savedFor(sel, "openai") }
	claude := func(sel auth.Selection) auth.Selection { return savedFor(sel, "claude") }
	keys := []configKey{
		{key: "provider", value: func(c Config) any { return c.Provider }, saved: func(s auth.Selection) string { return s.Transport }},
		{key: "openai_base_url", kind: kindAddress, env: []string{"OPENAI_BASE_URL", "OPENROUTER_BASE_URL"},
			value: func(c Config) any { return tools.SafeAddress(c.OpenAIBaseURL) }, saved: func(s auth.Selection) string { return openai(s).BaseURL }},
		{key: "openai_model", kind: kindExact, env: []string{"OPENAI_MODEL", "OPENROUTER_MODEL"},
			value: func(c Config) any { return c.OpenAIModel }, saved: func(s auth.Selection) string { return openai(s).Model }},
		{key: "model_fallback", kind: kindList, redact: safeModelFallback,
			value: func(c Config) any { return safeFallbackNames(c.ModelFallbackNames()) }, same: sameModelFallbacks},
		{key: "openai_api_key", kind: kindSecret, env: []string{"OPENAI_API_KEY", "OPENROUTER_API_KEY"}},
		{key: "anthropic_base_url", kind: kindAddress, env: []string{"ANTHROPIC_BASE_URL"},
			value: func(c Config) any { return tools.SafeAddress(c.AnthropicBaseURL) }, saved: func(s auth.Selection) string { return claude(s).BaseURL }},
		{key: "claude_model", kind: kindExact, value: func(c Config) any { return c.ClaudeModel }, saved: func(s auth.Selection) string { return claude(s).Model }},
		{key: "anthropic_api_key", kind: kindSecret, env: []string{"ANTHROPIC_API_KEY"}},
		{key: "harness", kind: kindExact, value: func(c Config) any { return c.Harness }},
		{key: "upstream_endpoint", kind: kindAddress, value: func(c Config) any { return tools.SafeAddress(c.UpstreamEndpoint) }},
		{key: "upstream_transport", kind: kindExact, value: func(c Config) any { return c.UpstreamTransport }},
		{key: "harness_costs", read: readBool, value: func(c Config) any { return c.HarnessCosts }},

		{key: "search_engine", group: GroupSearch, value: func(c Config) any { return c.Search().Engine }},
		{key: "search_fallback", group: GroupSearch, kind: kindList, value: func(c Config) any { return nonNil(c.Fallbacks()) }, same: sameFallbacks},
		{key: "searxng_url", group: GroupSearch, kind: kindAddresses, env: []string{"SEARXNG_URL"},
			value: func(c Config) any { return cmp.Or(tools.SafeEndpoint(c.SearXNGURL), "off") }},
		{key: "degoog_url", group: GroupSearch, kind: kindAddress, env: []string{"DEGOOG_URL"},
			value: func(c Config) any { return tools.SafeAddress(c.DegoogURL) }},
		{key: "openserp_url", group: GroupSearch, kind: kindAddress, env: []string{"OPENSERP_URL"},
			value: func(c Config) any { return tools.SafeAddress(c.OpenSERPURL) }},
		{key: "openserp_engines", group: GroupSearch, kind: kindList,
			value: func(c Config) any { return splitList(cmp.Or(c.OpenSERPEngines, tools.DefaultOpenSERPEngines), ",") }},
		{key: "scraper", group: GroupSearch, value: func(c Config) any { return effectiveScraper(c) }},
		{key: "firecrawl_url", group: GroupSearch, kind: kindAddress, env: []string{"FIRECRAWL_URL"},
			value: func(c Config) any { return tools.SafeAddress(c.FirecrawlURL) }},
		{key: "exa_api_key", kind: kindSecret, env: []string{"EXA_API_KEY"}},
		{key: "tavily_api_key", kind: kindSecret, env: []string{"TAVILY_API_KEY"}},
		{key: "brave_api_key", kind: kindSecret, env: []string{"BRAVE_API_KEY"}},
		{key: "degoog_api_key", kind: kindSecret, firstOnly: true, env: []string{"DEGOOG_API_KEY"}},
		{key: "firecrawl_api_key", kind: kindSecret, env: []string{"FIRECRAWL_API_KEY"}},
		{key: "liteparse_path", kind: kindExact, group: GroupSearch, env: []string{"LITEPARSE_PATH"}, value: func(c Config) any { return c.LiteParsePath }},
		{key: "liteparse_max_pages", group: GroupSearch,
			read:  readInt(func(n int) int { return cmp.Or(max(n, 0), tools.DefaultLiteParseMaxPages) }),
			value: func(c Config) any { return cmp.Or(c.LiteParseMaxPages, tools.DefaultLiteParseMaxPages) }},
		{key: "liteparse_timeout", group: GroupSearch, read: readDuration(tools.DefaultLiteParseTimeout),
			value: func(c Config) any { return positive(c.LiteParseTimeout, tools.DefaultLiteParseTimeout).String() }},
		{key: "browser_path", kind: kindExact, group: GroupSearch, value: func(c Config) any { return c.BrowserPath }},
		{key: "respect_robots", group: GroupSearch, read: readBool, value: func(c Config) any { return c.RespectRobots }},
		// Whether it is set, not the address: this output is pasted in issues.
		{key: "unpaywall_email", env: []string{"UNPAYWALL_EMAIL"}, kind: kindExact, group: GroupSearch, redact: setOrNot,
			value: func(c Config) any { return setOrNot(c.UnpaywallEmail) }},

		{key: "sub_topics", group: GroupRun, read: readInt(atLeastZero), value: func(c Config) any { return c.SubTopics }},
		{key: "sources_per_topic", old: "max_depth", group: GroupRun, read: readInt(asWritten), value: func(c Config) any { return c.SourcesPerTopic }},
		{key: "follow_ups", group: GroupRun, read: readBool, value: func(c Config) any { return !c.NoFollowUps }},
		{key: "resolve_conflicts", group: GroupRun, value: func(c Config) any { return cmp.Or(c.ResolveConflicts, "auto") }},
		{key: "academic", group: GroupRun, value: func(c Config) any { return cmp.Or(c.Academic, "auto") }},
		{key: "clarify", group: GroupRun, value: func(c Config) any { return onOff(!c.NoClarify, "auto") }},
		{key: "concurrency", old: "parallelism", group: GroupRun, read: readInt(someConcurrency),
			value: func(c Config) any { return c.Concurrency }},
		{key: "fact_check_max_calls", group: GroupRun, read: readInt(asWritten), value: func(c Config) any { return c.FactCheckMaxCalls }},
		{key: "report_format", group: GroupRun, value: func(c Config) any { return cmp.Or(c.Report.Format, "standard") }},
		{key: "report_words", group: GroupRun, read: readInt(asWritten), value: func(c Config) any { return c.Report.Words }},
		{key: "report_pages", group: GroupRun, read: readInt(asWritten), value: func(c Config) any { return c.Report.Pages }},
		{key: "report_tables", group: GroupRun, value: func(c Config) any { return cmp.Or(c.Report.Tables, "auto") }},
		{key: "report_images", group: GroupRun, value: func(c Config) any { return onOff(c.Report.Images, "on") }},

		{key: "run_timeout", group: GroupLimits, read: readDuration(DefaultRunTimeout),
			value: func(c Config) any { return positive(c.RunTimeout, DefaultRunTimeout).String() }},
		{key: "model_call_timeout", group: GroupLimits, read: readDuration(agent.DefaultModelCallTimeout),
			value: func(c Config) any { return positive(c.ModelCallTimeout, agent.DefaultModelCallTimeout).String() }},
		{key: "model_call_retries", group: GroupLimits, read: readInt(atLeastZero), value: func(c Config) any { return max(c.ModelCallRetries, 0) }},
		{key: "max_tokens", group: GroupLimits,
			read:  readCap(func(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }),
			value: func(c Config) any { return c.Budget.MaxTokens }},
		{key: "max_cost_usd", group: GroupLimits,
			read:  readCap(func(s string) (float64, error) { return strconv.ParseFloat(strings.TrimPrefix(s, "$"), 64) }),
			value: func(c Config) any { return c.Budget.MaxCostUSD }},
		{key: modelPricingKey, group: GroupLimits, value: func(c Config) any { return c.shownModelPrices() }, same: sameRates},
		{key: searchPricingKey, group: GroupLimits, value: func(c Config) any { return c.shownSearchRates() }, same: sameRates},

		{key: "data_file", group: GroupApp, read: readPath, value: func(c Config) any { return c.DataFile }},
		{key: "pdf_font", group: GroupApp, kind: kindPaths, value: func(c Config) any { return nonNil(c.PDFFonts) }},
		{key: "live_runs", group: GroupApp, read: readBool, value: func(c Config) any { return c.LiveRuns }},
		{key: "fullscreen", group: GroupApp, read: readBool, value: func(c Config) any { return !c.Inline }},
		{key: "update_check", group: GroupApp, read: readBool, value: func(c Config) any { return !c.NoUpdateCheck }},
	}
	for _, phase := range agent.ModelPhases {
		keys = append(keys, configKey{key: "models." + phase, group: GroupModels, kind: kindExact, env: []string{phaseVar(phase)},
			value: func(c Config) any { return c.phaseModelName(phase) }, same: samePhaseModel(phase), redact: safeModelFallback})
	}
	for _, p := range effortPhases {
		keys = append(keys, configKey{key: "reasoning_effort." + p.key, group: GroupEffort, kind: kindEffort,
			value: func(c Config) any { return cmp.Or(*p.field(&c.Effort), "default") }})
	}
	return keys
}

// setOrNot says whether a private value is set, and not what it is.
func setOrNot(v string) string {
	if v == "" {
		return ""
	}
	return "set"
}

func readBool(file *viper.Viper, name string) any { return file.GetBool(name) }

// readInt is a number with the bounds the load puts on it.
func readInt(bounded func(int) int) func(*viper.Viper, string) any {
	return func(file *viper.Viper, name string) any { return bounded(file.GetInt(name)) }
}

func asWritten(n int) int { return n }

func atLeastZero(n int) int { return max(n, 0) }

func someConcurrency(n int) int {
	if n <= 0 {
		return defaultConcurrency
	}
	return n
}

// readDuration is a duration, def for none. Text that is not one is nil,
// which no run takes.
func readDuration(def time.Duration) func(*viper.Viper, string) any {
	return func(file *viper.Viper, name string) any {
		d, err := duration(file, name)
		if err != nil {
			return nil
		}
		return positive(d, def).String()
	}
}

// readCap is a spending cap, nil for text that is not one.
func readCap[T int64 | float64](parse func(string) (T, error)) func(*viper.Viper, string) any {
	return func(file *viper.Viper, name string) any {
		n, err := parse(strings.TrimSpace(file.GetString(name)))
		if err != nil {
			return nil
		}
		return n
	}
}

func readPath(file *viper.Viper, name string) any {
	p, err := expandHome(file.GetString(name))
	if err != nil {
		return nil
	}
	return p
}

// Inspect resolves the configuration as a run would, without running a stored
// key's command or asking anything of the network.
func Inspect() (Inspection, error) {
	cfg, err := LoadSettings()
	if err != nil {
		return Inspection{}, withoutValue(err)
	}
	in := Inspection{Unread: nonNil(StrayFiles()), Harness: safeText(cfg.Harness), Provider: cfg.Provider,
		Endpoint: tools.SafeAddress(cfg.OpenAIBaseURL), Model: safeText(cfg.OpenAIModel),
		ModelFallback: safeFallbackNames(cfg.ModelFallbackNames())}
	if cfg.Provider == "claude" {
		in.Endpoint, in.Model = tools.SafeAddress(cfg.AnthropicBaseURL), safeText(cfg.ClaudeModel)
	}
	store, sel, file := auth.Empty(), auth.Selection{}, viper.New()
	for _, dir := range Dirs() {
		in.Dir = dir
		for _, name := range []string{"config.yaml", "agent.yaml", ".env", auth.ModelFile, auth.AuthFile} {
			_, err := os.Stat(filepath.Join(dir, name))
			in.Files = append(in.Files, ConfigFile{Name: name, Found: err == nil})
		}
		// The load above warned about who can read it.
		if store, err = auth.Load(dir, nil); err != nil {
			return Inspection{}, err
		}
		if sel, _, err = auth.LoadSelection(dir); err != nil {
			return Inspection{}, err
		}
		// The built-in config.yaml is no file whose value could be replaced.
		if in.Files[0].Found {
			if file, err = readConfigYAML([]string{dir}); err != nil {
				return Inspection{}, err
			}
		}
	}
	in.Key = cfg.modelKeyOrigin(store, sel)
	for i, fb := range cfg.ModelFallbacks {
		in.ModelFallbackKeys = append(in.ModelFallbackKeys, ModelFallbackKey{Fallback: in.ModelFallback[i],
			KeyOrigin: cfg.keyOriginAt(store, fb.BaseURL, fb.Provider, "openai", "openai_api_key")})
	}
	in.PhaseModelKeys = cfg.phaseModelKeys(store, in.Key)
	in.ClaudeCodeFirst = cfg.Provider == "claude" && !claudeAPIOnly(sel, cfg.AnthropicBaseURL, in.Key.Source != KeyNone)
	in.ServiceKeys = cfg.serviceKeyOrigins(store)
	for _, k := range configKeys() {
		if k.group != "" {
			in.Settings = append(in.Settings, ResolvedSetting{Key: k.key, Group: k.group, Value: safeValue(k.value(cfg))})
		}
		if e, ok := k.environment(cfg, file, sel); ok {
			if k.kind == kindSecret {
				in.markKey(&e)
			}
			in.Environment = append(in.Environment, e)
		}
	}
	return in, nil
}

// markKey says whether a run sends the key e holds, and when.
func (in Inspection) markKey(e *EnvironmentSetting) {
	model := in.Key.Variable == e.Variable
	used := model || slices.ContainsFunc(in.ServiceKeys, func(s ServiceKey) bool { return s.Variable == e.Variable }) ||
		slices.ContainsFunc(in.ModelFallbackKeys, func(f ModelFallbackKey) bool { return f.Variable == e.Variable }) ||
		slices.ContainsFunc(in.PhaseModelKeys, func(p PhaseModelKey) bool { return p.Variable == e.Variable })
	e.KeyUsed, e.Fallback = &used, model && in.ClaudeCodeFirst
}

// modelKeyOrigin is where applyKeys takes the model's key from.
func (c Config) modelKeyOrigin(store *auth.Store, sel auth.Selection) KeyOrigin {
	base, transport, name := c.OpenAIBaseURL, "openai", "openai_api_key"
	if c.Provider == "claude" {
		base, transport, name = c.AnthropicBaseURL, "claude", "anthropic_api_key"
	}
	return c.keyOriginAt(store, base, sel.Provider, transport, name)
}

// keyOriginAt is where applyKeys and fallbackAPIKey take provider's key for
// base from: a stored one, else the transport's setting called name if that
// goes to base.
func (c Config) keyOriginAt(store *auth.Store, base, provider, transport, name string) KeyOrigin {
	if cred, _, ok := store.CredentialFor(base, provider); ok && strings.TrimSpace(cred.Key) != "" {
		return storedOrigin(cred)
	}
	fb := c.fallback[transport]
	if fb.key == "" || !auth.SameEndpoint(fb.baseURL, base) {
		return KeyOrigin{Source: KeyNone}
	}
	return outsideOrigin(name)
}

// serviceKeyOrigins is where applyServiceKeys takes each used service's key
// from.
func (c Config) serviceKeyOrigins(store *auth.Store) []ServiceKey {
	var out []ServiceKey
	for _, s := range c.serviceSlots() {
		if !c.usesService(s.name) {
			continue
		}
		o := KeyOrigin{Source: KeyNone}
		cred, ok := store.Service(s.name)
		switch {
		case ok && strings.TrimSpace(cred.Key) != "" && auth.SameEndpoint(cred.BaseURL, s.baseURL):
			o = storedOrigin(cred)
		case s.name == ServiceDegoog && *s.dst != "":
			// The environment's goes to one address, config.yaml's to another.
			o = KeyOrigin{Source: agent.KeyFromConfig}
			if c.degoog.Env.goesTo(s.baseURL) {
				o = outsideOrigin("degoog_api_key")
			}
		case *s.dst != "":
			o = outsideOrigin(s.name + "_api_key")
		}
		out = append(out, ServiceKey{Name: s.name, KeyOrigin: o})
	}
	return out
}

func storedOrigin(c auth.Credential) KeyOrigin {
	return KeyOrigin{Source: agent.KeyFromLogin, Command: strings.HasPrefix(strings.TrimSpace(c.Key), "!")}
}

// outsideOrigin is a key's origin outside auth.json: the environment, else
// config.yaml.
func outsideOrigin(key string) KeyOrigin {
	all := configKeys()
	if i := slices.IndexFunc(all, func(k configKey) bool { return k.key == key }); i >= 0 {
		if name, ok := all[i].variable(""); ok {
			return KeyOrigin{Source: envSource(name), Variable: name}
		}
	}
	return KeyOrigin{Source: agent.KeyFromConfig}
}

// variable is the environment variable the load takes k from, if any, with
// saved as model.json's value (takenVariable).
func (k configKey) variable(saved string) (string, bool) {
	if n, _, ok := takenVariable(os.Getenv, saved != "" || k.firstOnly, k.key, k.env...); ok {
		return n, true
	}
	if k.firstOnly {
		return "", false
	}
	_, set := os.LookupEnv(envVar(k.key))
	// As sourcesPerTopic and concurrency read a former name.
	if k.old != "" && !set {
		if _, err := strconv.Atoi(strings.TrimSpace(os.Getenv(envVar(k.old)))); err == nil {
			return envVar(k.old), true
		}
	}
	return "", false
}

func envVar(key string) string {
	return EnvPrefix + "_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// environment is the variable that sets k, with the value of model.json or
// config.yaml it replaces.
func (k configKey) environment(cfg Config, file *viper.Viper, sel auth.Selection) (EnvironmentSetting, bool) {
	from, old := auth.ModelFile, ""
	if k.saved != nil {
		old = strings.TrimSpace(k.saved(sel))
	}
	name, ok := k.variable(old)
	if !ok {
		return EnvironmentSetting{}, false
	}
	e := EnvironmentSetting{Setting: k.key, Variable: name, Source: envSource(name)}
	if k.value != nil {
		e.Value = k.value(cfg)
		if k.redact == nil {
			e.Value = safeValue(e.Value)
		}
	}
	if old == "" {
		from, old = agent.KeyFromConfig, k.inFile(file)
	}
	if old != "" && !k.unchanged(cfg, file, os.Getenv(name), old) {
		shown := k.kind.shown
		if k.redact != nil {
			shown = k.redact
		}
		e.Replaces = &Replaced{File: from, Value: shown(old)}
	}
	return e, true
}

// unchanged reports whether a run that takes set from a variable goes as one
// with old, the value of model.json or config.yaml, would.
func (k configKey) unchanged(cfg Config, file *viper.Viper, set, old string) bool {
	switch {
	case k.read != nil:
		return k.read(file, k.fileName(file)) == k.value(cfg)
	case k.same != nil:
		return k.same(cfg, set, old)
	}
	return k.kind.same(set, old)
}

// fileName is the name config.yaml has k's value under.
func (k configKey) fileName(file *viper.Viper) string {
	// max_depth is an alias, whose value the load moves over the new name's;
	// parallelism is read only when the new name is not there.
	if k.old != "" && file.IsSet(k.old) && (k.old == "max_depth" || !file.IsSet(k.key)) {
		return k.old
	}
	return k.key
}

// inFile is k's value in config.yaml as text, "" when it has none.
func (k configKey) inFile(file *viper.Viper) string {
	name := k.fileName(file)
	if m, ok := file.Get(name).(map[string]any); ok {
		b, err := json.Marshal(m)
		if err != nil {
			return ""
		}
		return string(b)
	}
	if _, ok := file.Get(name).([]any); !ok {
		return strings.TrimSpace(file.GetString(name))
	}
	sep := ","
	if k.kind == kindPaths {
		sep = string(filepath.ListSeparator)
	}
	return strings.Join(file.GetStringSlice(name), sep)
}

// sameModelFallbacks reports whether two model_fallback settings resolve to
// the same backup targets for c (so "nvidia" and "nvidia:z-ai/glm-5.3-flash"
// compare equal, and duplicates or primary entries are ignored).
func sameModelFallbacks(c Config, a, b string) bool {
	return slices.Equal(resolvedFallbackNames(c, a), resolvedFallbackNames(c, b))
}

func safeFallbackNames(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		prov, model, _ := strings.Cut(n, ":")
		out[i] = prov + ":" + tools.SafeModel(model)
	}
	return out
}

// sameFallbacks reports whether a run on c asks the same engines with a as
// its search_fallback as with b.
func sameFallbacks(c Config, a, b string) bool {
	chain := func(list string) []string {
		c.SearchFallback = fallbackList(list, c.SearchEngine)
		c.SearchFallbackOff = isFallbackOff(list)
		if tools.PublicSearchFallback(c.SearchOptions()) {
			return []string{tools.EngineDegoog}
		}
		return c.Fallbacks()
	}
	return slices.Equal(chain(a), chain(b))
}

// same reports whether a run reads a and b as one value.
func (k valueKind) same(a, b string) bool {
	switch k {
	case kindSecret, kindExact:
		return strings.TrimSpace(a) == strings.TrimSpace(b)
	case kindAddress:
		return normalAddress(a) == normalAddress(b)
	case kindAddresses:
		return slices.EqualFunc(splitList(a, ","), splitList(b, ","), func(x, y string) bool { return normalAddress(x) == normalAddress(y) })
	case kindEffort:
		x, _ := agent.ParseEffort(a)
		y, _ := agent.ParseEffort(b)
		return x == y
	case kindPaths:
		return slices.Equal(homePaths(a), homePaths(b))
	case kindList:
		return slices.EqualFunc(splitList(a, ","), splitList(b, ","), func(x, y string) bool {
			return strings.EqualFold(normalSetting(x), normalSetting(y))
		})
	}
	return strings.EqualFold(normalSetting(a), normalSetting(b))
}

// shown is a file's value as it may be printed.
func (k valueKind) shown(v string) string {
	switch k {
	case kindSecret:
		return ""
	case kindAddress:
		return tools.SafeAddress(v)
	case kindAddresses:
		return tools.SafeEndpoint(v)
	}
	return safeText(v)
}

// normalAddress is an address with what does not change where it goes taken
// out: the case of its scheme and host, and a trailing slash.
func normalAddress(v string) string {
	v = normalSetting(v)
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return strings.ToLower(v) // auto, off
	}
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

// safeText is a setting that is not an address. A URL put there by mistake
// brings its credentials.
func safeText(v string) string {
	if strings.Contains(v, "://") {
		return tools.SafeEndpoint(v)
	}
	return v
}

// safeValue is safeText for a resolved value.
func safeValue(v any) any {
	switch v := v.(type) {
	case string:
		return safeText(v)
	case []string:
		// A URL here was cut at each separator, its password with it.
		for _, sep := range []string{",", string(filepath.ListSeparator)} {
			if whole := strings.Join(v, sep); strings.Contains(whole, "://") {
				return []string{safeText(whole)}
			}
		}
	}
	return v
}

func homePaths(list string) []string {
	var out []string
	for _, p := range filepath.SplitList(list) {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if full, err := expandHome(p); err == nil {
			p = full
		}
		out = append(out, p)
	}
	return out
}

func splitList(list, sep string) []string {
	out := []string{}
	for p := range strings.SplitSeq(list, sep) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// effectiveScraper is the page reader tools.NewScraper picks.
func effectiveScraper(c Config) string {
	switch s := c.Search().Scraper; {
	case s == "off":
		return "none"
	case s != "":
		return s
	case tools.AllInlineText(c.SearchOptions()):
		return "none"
	}
	return tools.ScraperDirect
}

func onOff(on bool, name string) string {
	if on {
		return name
	}
	return "off"
}

func positive(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
