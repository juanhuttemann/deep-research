package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/viper"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
)

// Service names: each one's auth.json entry, and its engine or scraper name.
const (
	ServiceExa       = "exa"
	ServiceTavily    = "tavily"
	ServiceBrave     = "brave"
	ServiceDegoog    = "degoog"
	ServiceFirecrawl = "firecrawl"

	// EngineOpenSERP is an engine with no key, so no entry in auth.json.
	EngineOpenSERP = "openserp"
)

// SearchSettings are the config.yaml keys `drsh setup` writes. Engine is
// searxng, degoog, openserp, exa, tavily, brave or off; SearXNGURL "auto" or
// one or more URLs; DegoogURL and OpenSERPURL one URL;
// Scraper direct, none, firecrawl, exa or tavily, or "" when nothing chose one.
//
// Fallback is the engines asked when Engine fails, comma-separated; "off"
// clears it, and "" leaves it as it is.
type SearchSettings struct {
	Engine, Fallback, SearXNGURL, DegoogURL, OpenSERPURL, Scraper, FirecrawlURL string
	// SearXNGSet says that SearXNGURL was chosen: an "auto" can also be only
	// what an unset one reads as, which is no address for a fallback.
	SearXNGSet bool
}

// Search is the search a run on c uses, in the words setup writes. An empty
// scraper with a Firecrawl address is Firecrawl, as the run reads it.
func (c Config) Search() SearchSettings {
	s := SearchSettings{Engine: strings.ToLower(c.SearchEngine), Fallback: c.SearchFallback, SearXNGURL: c.SearXNGURL, DegoogURL: c.DegoogURL, OpenSERPURL: c.OpenSERPURL,
		Scraper: strings.ToLower(c.Scraper), FirecrawlURL: c.FirecrawlURL}
	if s.Engine == "" {
		s.Engine = "searxng"
	}
	// searxng_url: off is how search was turned off before search_engine.
	if s.Engine == "searxng" && s.SearXNGURL == "" {
		s.Engine, s.SearXNGURL = "off", "auto"
	}
	if s.Scraper == "" && s.FirecrawlURL != "" {
		s.Scraper = ServiceFirecrawl
	}
	return s
}

// Uses reports whether a run on s searches with engine, first or as a
// fallback.
func (s SearchSettings) Uses(engine string) bool {
	return s.Engine == engine || s.Engine != "off" && slices.Contains(agent.FallbackNames(s.Fallback, s.Engine), engine)
}

// fallbackList is a search_fallback as a run asks it (agent.FallbackNames).
func fallbackList(list, engine string) string {
	return strings.Join(agent.FallbackNames(list, engine), ",")
}

// isFallbackOff reports whether raw explicitly turns search_fallback off
// ("off" or "none"), suppressing public SearXNG's automatic public degoog
// fallback.
func isFallbackOff(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s == "off" || s == "none"
}

// searchSetting is one key setup writes, with the environment variables that
// override it, in the order a run reads them.
type searchSetting struct {
	key string
	env []string
	get func(SearchSettings) string
	// used reports whether the setting matters to s: a SEARXNG_URL left in
	// .env overrides nothing once Exa is the engine.
	used func(SearchSettings) bool
}

var searchSettings = []searchSetting{
	{"search_engine", nil, func(s SearchSettings) string { return s.Engine },
		func(SearchSettings) bool { return true }},
	{"search_fallback", nil, func(s SearchSettings) string { return s.Fallback },
		func(s SearchSettings) bool { return s.Engine != "off" }},
	{"searxng_url", []string{"SEARXNG_URL"}, func(s SearchSettings) string { return s.SearXNGURL },
		func(s SearchSettings) bool { return s.Uses("searxng") }},
	{"degoog_url", []string{"DEGOOG_URL"}, func(s SearchSettings) string { return s.DegoogURL },
		func(s SearchSettings) bool { return s.Uses(ServiceDegoog) }},
	{"openserp_url", []string{"OPENSERP_URL"}, func(s SearchSettings) string { return s.OpenSERPURL },
		func(s SearchSettings) bool { return s.Uses(EngineOpenSERP) }},
	{"scraper", nil, func(s SearchSettings) string { return s.Scraper },
		func(s SearchSettings) bool { return s.Engine != "off" }},
	{"firecrawl_url", []string{"FIRECRAWL_URL"}, func(s SearchSettings) string { return s.FirecrawlURL },
		func(s SearchSettings) bool { return s.Engine != "off" && s.Scraper == ServiceFirecrawl }},
}

// envNames is the variables that set key, in the order pick reads them.
func envNames(key string, names ...string) []string {
	return append(append([]string(nil), names...), envVar(key))
}

// takenVariable is the variable a load takes key's value from, if any, and
// that value, trimmed. names are key's variables besides DEEP_RESEARCH_<KEY>,
// and getenv reads one, "" when it is not set.
//
// The load stops at the first variable that is not empty (firstEnv). One of
// spaces alone sets nothing and hides those after it. model.json's value is
// next, which saved says there is, then viper's: DEEP_RESEARCH_<KEY> again,
// before config.yaml. A blank one taken there hides config.yaml's value, so
// the setting has its default, and value is "".
func takenVariable(getenv func(string) string, saved bool, key string, names ...string) (name, value string, ok bool) {
	for _, n := range envNames(key, names...) {
		raw := getenv(n)
		if v := strings.TrimSpace(raw); v != "" {
			return n, v, true
		}
		if raw != "" {
			break
		}
	}
	name = envVar(key)
	if raw := getenv(name); raw != "" && !saved {
		return name, strings.TrimSpace(raw), true
	}
	return "", "", false
}

// ServiceFallbackKey is the named service's key from the environment or
// config.yaml, the one used at base when no stored key is for it.
func (c Config) ServiceFallbackKey(name, base string) string {
	if name == ServiceDegoog {
		return c.degoog.At(base)
	}
	return c.serviceFallback[name]
}

// WithDegoogKeys is c with k as degoog's fallback keys, as a load after setup
// saves another address would have them.
func (c Config) WithDegoogKeys(k DegoogKeys) Config {
	c.degoog = k
	return c
}

// DegoogKeys are degoog's keys outside auth.json, each with the one address
// it may go to.
type DegoogKeys struct{ Env, Config BoundKey }

// BoundKey is a key and its address, "" for any.
type BoundKey struct{ Key, Home string }

func (k BoundKey) goesTo(base string) bool {
	return k.Key != "" && (k.Home == "" || auth.SameEndpoint(k.Home, base))
}

// At is the key sent to the degoog at base: the environment's, else
// config.yaml's, of those that may go there.
func (k DegoogKeys) At(base string) string {
	for _, b := range []BoundKey{k.Env, k.Config} {
		if b.goesTo(base) {
			return b.Key
		}
	}
	return ""
}

// Leaves reports whether a degoog at base is another than the one either key
// is for, though the key is not there to see.
func (k DegoogKeys) Leaves(base string) bool {
	left := func(home string) bool { return home != "" && !auth.SameEndpoint(home, base) }
	return left(k.Env.Home) || left(k.Config.Home)
}

// HeldFor is the address of a key there is and that is not sent to base, or
// "" when one is sent or there is none.
func (k DegoogKeys) HeldFor(base string) string {
	switch {
	case k.At(base) != "":
		return ""
	case k.Env.Key != "":
		return k.Env.Home
	case k.Config.Key != "":
		return k.Config.Home
	}
	return ""
}

// degoogKeys are the keys the environment, the .env included, and file, the
// config.yaml without the environment, hold, for any address.
func degoogKeys(file *viper.Viper) DegoogKeys {
	return DegoogKeys{
		Env:    BoundKey{Key: strings.TrimSpace(firstEnv(envNames("degoog_api_key", "DEGOOG_API_KEY")...))},
		Config: BoundKey{Key: strings.TrimSpace(file.GetString("degoog_api_key"))},
	}
}

// SetupDegoogKeys are degoog's fallback keys as setup finds them, each kept
// to the address recorded for it in store, else to the one it goes with in
// the current configuration (degoogHomes). A key that is not there has its
// address too: it may be exported only in the terminal that runs the
// research, and would follow degoog from there.
//
// It reads the .env and config.yaml alone: a load stopped by a locked vault
// or another setting must not hide what setup is about to replace.
func SetupDegoogKeys(store *auth.Store) (DegoogKeys, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	dirs := Dirs()
	vars, err := readDotEnv(dirs)
	if err != nil {
		return DegoogKeys{}, err
	}
	if err := dotEnv.apply(vars); err != nil {
		return DegoogKeys{}, err
	}
	file, err := readConfigYAML(dirs)
	if err != nil {
		return DegoogKeys{}, err
	}
	names := envNames("degoog_url", "DEGOOG_URL")
	env, config := degoogHomes(strings.TrimSpace(file.GetString("degoog_url")), firstOf(vars, names), strings.TrimSpace(firstEnv(names...)))
	k := degoogKeys(file)
	k.Env.Home = cmp.Or(store.FallbackHome(ServiceDegoog, auth.FromEnv), env)
	k.Config.Home = cmp.Or(store.FallbackHome(ServiceDegoog, auth.FromConfig), config)
	return k, nil
}

// degoogHomes are the addresses the environment's key and config.yaml's go
// with. config.yaml's goes with the address beside it. The environment's goes
// where a run sends it: to the .env's address, else config.yaml's. A
// DEGOOG_URL of the shell comes last for both: set for one command, to the
// new degoog, it would make the old one's key the new one's.
func degoogHomes(file, dotEnv, shell string) (env, config string) {
	return cmp.Or(dotEnv, file, shell), cmp.Or(file, dotEnv, shell)
}

// firstOf is the first of names that vars sets to something.
func firstOf(vars map[string]string, names []string) string {
	for _, n := range names {
		if v := strings.TrimSpace(vars[n]); v != "" {
			return v
		}
	}
	return ""
}

// InEffect is s as a run in this environment uses it once saved: a setting a
// variable sets has that value, as in WithSearch, and one a blank variable
// hides has the default.
func (s SearchSettings) InEffect() SearchSettings {
	s, _ = s.inEffect(os.Getenv)
	return s
}

// inEffect is InEffect with getenv as the environment, and the keys a blank
// variable hides: an empty setting alone does not say whether it was cleared
// or only left out.
func (s SearchSettings) inEffect(getenv func(string) string) (_ SearchSettings, blank map[string]bool) {
	dst := map[string]*string{"search_engine": &s.Engine, "search_fallback": &s.Fallback, "searxng_url": &s.SearXNGURL, "degoog_url": &s.DegoogURL, "openserp_url": &s.OpenSERPURL,
		"scraper": &s.Scraper, "firecrawl_url": &s.FirecrawlURL}
	blank = map[string]bool{}
	for _, st := range searchSettings {
		if _, v, ok := takenVariable(getenv, false, st.key, st.env...); ok {
			*dst[st.key] = v
			blank[st.key] = v == ""
		}
	}
	// The defaults that are not empty, as a load and Search have them.
	if blank["search_engine"] {
		s.Engine = "searxng"
	}
	if blank["searxng_url"] {
		s.SearXNGURL, s.SearXNGSet = "auto", false
	}
	if blank["scraper"] && s.FirecrawlURL != "" {
		s.Scraper = ServiceFirecrawl
	}
	s.Engine, s.Scraper = strings.ToLower(s.Engine), strings.ToLower(s.Scraper)
	if s.Engine == "none" { // as a load reads it
		s.Engine = "off"
	}
	return s, blank
}

// WithSearch is c as a run would resolve it once s is saved: a setting the
// environment sets keeps the environment's value, one a blank variable hides
// has the default, and one s leaves empty keeps c's. keys are keys typed in
// setup, by service, each with the address it was typed for; a service without
// one for the address it now has gets its stored key there, else the
// environment's or config.yaml's.
func (c Config) WithSearch(s SearchSettings, keys map[string]auth.Credential, store *auth.Store) (Config, error) {
	// The variables' values too, not left as c has them: c is empty when the
	// configuration did not load, and the check then went to another engine
	// than the run.
	s, blank := s.inEffect(os.Getenv)
	c.setSearch(s)
	c.clearSearch(blank)
	for _, sv := range c.serviceSlots() {
		*sv.dst = c.ServiceFallbackKey(sv.name, sv.baseURL)
		if !c.usesService(sv.name) {
			continue
		}
		key, err := draftKey(sv, keys[sv.name].Key, keys[sv.name].BaseURL, store)
		if err != nil {
			return c, err
		}
		if key != "" {
			*sv.dst = key
		}
	}
	return c, nil
}

// setSearch sets each setting s has; one it leaves empty stays.
func (c *Config) setSearch(s SearchSettings) {
	for _, st := range searchSettings {
		v := st.get(s)
		if v == "" {
			continue
		}
		switch st.key {
		case "search_engine":
			c.SearchEngine = v
		case "search_fallback":
			c.SearchFallback = fallbackList(v, s.Engine)
			c.SearchFallbackOff = isFallbackOff(v)
		case "searxng_url":
			c.SearXNGUnset = c.SearXNGUnset && !s.SearXNGSet && strings.EqualFold(v, "auto")
			c.SearXNGURL = v
		case "degoog_url":
			c.DegoogURL = v
		case "openserp_url":
			c.OpenSERPURL = v
		case "scraper":
			c.Scraper = v
		case "firecrawl_url":
			c.FirecrawlURL = v
		}
	}
	if strings.EqualFold(c.SearXNGURL, "off") || strings.EqualFold(c.SearXNGURL, "none") {
		c.SearXNGURL = ""
	}
}

// clearSearch gives each setting in blank what a load gives one that is not
// set. setSearch cannot: it takes an empty setting for one left out, and kept
// the saved address that a blank variable hides from the run. The engine is
// not here, as its default is a value setSearch sets.
func (c *Config) clearSearch(blank map[string]bool) {
	if blank["search_fallback"] {
		c.SearchFallback, c.SearchFallbackOff = "", false
	}
	if blank["searxng_url"] {
		c.SearXNGURL, c.SearXNGUnset = "auto", true
	}
	for key, dst := range map[string]*string{"degoog_url": &c.DegoogURL, "openserp_url": &c.OpenSERPURL, "scraper": &c.Scraper, "firecrawl_url": &c.FirecrawlURL} {
		if blank[key] {
			*dst = ""
		}
	}
}

// draftKey is the key a service gets in a draft: the one typed in setup when
// it was typed for the address the service now has, else the stored one for
// that address. A FIRECRAWL_URL in the environment keeps the address, and a
// hosted key typed in setup is not sent there. A "!command" is run, as a run
// would run it.
func draftKey(sv serviceSlot, typed, typedFor string, store *auth.Store) (string, error) {
	if typed != "" && auth.SameEndpoint(typedFor, sv.baseURL) {
		key, err := auth.Resolve(typed)
		if err != nil {
			return "", fmt.Errorf("%s key: %w", sv.name, err)
		}
		return key, nil
	}
	key, err := store.ServiceKey(sv.name, sv.baseURL)
	if err != nil {
		return "", fmt.Errorf("stored %s key in %s: %w", sv.name, store.Path(), err)
	}
	return key, nil
}

// serviceSlot is one search service's key in a Config, and the address it
// goes to.
type serviceSlot struct {
	name, baseURL string
	dst           *string
}

func (c *Config) serviceSlots() []serviceSlot {
	return []serviceSlot{
		{ServiceExa, agent.ExaURL, &c.ExaAPIKey},
		{ServiceTavily, agent.TavilyURL, &c.TavilyAPIKey},
		{ServiceBrave, agent.BraveURL, &c.BraveAPIKey},
		{ServiceDegoog, c.DegoogURL, &c.DegoogAPIKey},
		{ServiceFirecrawl, c.FirecrawlURL, &c.FirecrawlAPIKey},
	}
}

// usesService reports whether a run on c sends anything to the named
// service. A stored key of a service it does not use is never resolved: a
// password manager locked on the Tavily entry must not stop a run that
// searches with SearXNG.
func (c Config) usesService(name string) bool {
	return c.Search().Uses(name) || c.scrapesWith(name)
}

// scrapesWith reports whether a run on c reads pages with the named service:
// those its searches find or, with search off, those the model names.
func (c Config) scrapesWith(name string) bool {
	// Brave and degoog read no pages: either as the scraper is refused for
	// that, not after a key nothing would use was resolved.
	reads := name != ServiceBrave && name != ServiceDegoog
	return c.Search().Scraper == name && reads
}

// Override is an environment variable that wins over what setup saves. Value
// is "" for one of spaces alone, which hides the saved value and sets none.
type Override struct {
	Setting, Var, Value string
	// Source is where the variable was set: "your shell", or the .env file.
	Source string
}

// SearchOverrides lists the variables that will override s once it is saved,
// each only when it sets a value s does not have.
func SearchOverrides(s SearchSettings) []Override {
	return searchOverrides(s, "", nil)
}

// SearchOverridesIn is SearchOverrides for a command (such as `init --docker`)
// that has not called Load: it also checks dir's .env without mutating the
// process environment, matching how Load lets shell variables win over .env.
// The error is the one Load stops at when that .env cannot be read; the
// shell's overrides are returned with it.
func SearchOverridesIn(dir string, s SearchSettings) ([]Override, error) {
	vars, err := readDotEnv([]string{dir})
	return searchOverrides(s, filepath.Join(dir, ".env"), vars), err
}

func searchOverrides(s SearchSettings, envPath string, dotEnv map[string]string) []Override {
	// As the load applies a .env: a variable the shell has, empty or not, wins.
	getenv := func(n string) string {
		if v, exists := os.LookupEnv(n); exists {
			return v
		}
		return dotEnv[n]
	}
	inEffect, _ := s.inEffect(getenv)
	var out []Override
	for _, st := range searchSettings {
		want := st.get(s)
		// An empty setting is not saved (WithSearch keeps the old value
		// for it too), so a variable set for it overrides nothing that
		// setup wrote; reporting it would warn about a conflict that is
		// not there.
		if !st.used(s) || want == "" {
			continue
		}
		name, v, ok := takenVariable(getenv, false, st.key, st.env...)
		if !ok {
			continue
		}
		got := v
		if v == "" {
			got = unsetValue(st, s, inEffect)
		}
		if strings.EqualFold(normalSetting(got), normalSetting(want)) {
			continue
		}
		src := envPath
		if _, exists := os.LookupEnv(name); exists {
			src = envSource(name)
		}
		out = append(out, Override{Setting: st.key, Var: name, Value: v, Source: src})
	}
	return out
}

// unsetValue is what a run on s, the settings in effect, does for st when a
// blank variable hides its value in saved, in the words setup saves: a default
// that comes to the same as saved's is no override.
func unsetValue(st searchSetting, saved, s SearchSettings) string {
	want := st.get(saved)
	switch st.key {
	case "searxng_url":
		// Unset reads as auto, but as a fallback it is no address and is
		// refused, which a chosen auto is not (tools.NewFallback).
		if saved.SearXNGSet && slices.Contains(agent.FallbackNames(s.Fallback, s.Engine), "searxng") {
			return ""
		}
	case "search_fallback":
		// Off or automatic is one thing except on public SearXNG
		// (tools.PublicSearchFallback).
		public := s.Engine == "searxng" && strings.EqualFold(s.SearXNGURL, "auto")
		if !public && len(agent.FallbackNames(want, s.Engine)) == 0 {
			return want
		}
		return "auto"
	case "scraper":
		var c Config
		c.setSearch(s)
		return effectiveScraper(c)
	}
	return st.get(s)
}

// ModelOverrides lists the variables that will override sel once it is
// saved: the provider, the endpoint or the model.
func ModelOverrides(sel auth.Selection) []Override {
	type want struct {
		key, value string
		env        []string
		same       func(a, b string) bool
	}
	eq := func(a, b string) bool { return strings.EqualFold(a, b) }
	same := func(a, b string) bool { return auth.SameEndpoint(a, b) }
	wants := []want{{"provider", sel.Transport, nil, eq}}
	if sel.Transport == "claude" {
		wants = append(wants, want{"claude_model", sel.Model, nil, eq},
			want{"anthropic_base_url", sel.BaseURL, []string{"ANTHROPIC_BASE_URL"}, same})
	} else {
		wants = append(wants, want{"openai_model", sel.Model, []string{"OPENAI_MODEL", "OPENROUTER_MODEL"}, eq},
			want{"openai_base_url", sel.BaseURL, []string{"OPENAI_BASE_URL", "OPENROUTER_BASE_URL"}, same})
	}
	var out []Override
	for _, w := range wants {
		// Blank, it hides config.yaml's value and none that setup saves here.
		if name, v, ok := takenVariable(os.Getenv, w.value != "", w.key, w.env...); ok && v != "" && !w.same(v, w.value) {
			out = append(out, Override{Setting: w.key, Var: name, Value: v, Source: envSource(name)})
		}
	}
	return out
}

// normalSetting compares search settings the way a run reads them.
func normalSetting(v string) string {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if strings.EqualFold(v, "none") {
		return "off"
	}
	return v
}

// startEnv is the non-empty environment the process started with, variables
// of spaces alone included as they can hide a setting, before a
// .env was loaded into it. Once loaded, a .env's variables look like the
// shell's, and setup has to say which file to edit.
var startEnv = nonEmptyEnv(os.Environ())

func nonEmptyEnv(environ []string) map[string]string {
	m := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && v != "" {
			m[envName(k)] = v
		}
	}
	return m
}

// envSource says where the variable name was set. A .env is named only for a
// variable the load took from it: one that also has a line there can have
// been set elsewhere, which wins.
func envSource(name string) string {
	if v, ok := startEnv[envName(name)]; ok && v == os.Getenv(name) {
		return "your shell"
	}
	dotEnv.mu.Lock()
	ours := dotEnv.set(envName(name))
	dotEnv.mu.Unlock()
	if ours {
		for _, d := range Dirs() {
			if vars, err := readDotEnv([]string{d}); err == nil && vars[envName(name)] != "" {
				return filepath.Join(d, ".env")
			}
		}
	}
	return "the environment"
}

// PendingFile is a file ready to be written: its whole content was built and
// checked before anything is written, so a setting that cannot be saved is
// found before another file has changed.
type PendingFile struct {
	Path string
	data []byte
	mode fs.FileMode
}

// Write replaces the file atomically, keeping its mode.
func (p PendingFile) Write() error {
	dir := filepath.Dir(p.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p.Path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // a no-op once renamed
	_, err = tmp.Write(p.data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), p.mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p.Path)
}

// SearchFile is dir's config.yaml with s written into it. Only the keys
// setup owns change: every other line, comment and blank line is kept. A
// missing file starts from the default one, whose commented-out examples
// become the settings.
func SearchFile(dir string, s SearchSettings) (PendingFile, error) {
	var kv [][2]string
	for _, st := range searchSettings {
		if v := st.get(s); v != "" {
			kv = append(kv, [2]string{st.key, v})
		}
	}
	return settingsFile(dir, kv, false)
}

// settingsFile is dir's config.yaml with the top-level keys of kv set in it.
// keepNotes is patchYAML's.
func settingsFile(dir string, kv [][2]string, keepNotes bool) (PendingFile, error) {
	p := PendingFile{Path: filepath.Join(dir, "config.yaml"), mode: 0o644}
	content := embeddedConfig("config.yaml")
	b, err := os.ReadFile(p.Path)
	switch {
	case err == nil:
		content = string(b)
		if fi, err := os.Stat(p.Path); err == nil {
			p.mode = fi.Mode().Perm()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return p, err
	}
	if err := parseYAML(content); err != nil {
		return p, fmt.Errorf("%s does not parse (%w); fix it, then run drsh setup again", p.Path, err)
	}
	out, err := patchYAML(content, kv, keepNotes)
	if err != nil {
		return p, fmt.Errorf("%s: %w", p.Path, err)
	}
	p.data = []byte(out)
	return p, nil
}

func parseYAML(content string) error {
	v := viper.New()
	v.SetConfigType("yaml")
	return v.ReadConfig(strings.NewReader(content))
}

// patchYAML sets each top-level key of kv in content: in place on the line
// that sets it, else on its commented-out example, else at the end. The
// result is read back, so a line this got wrong is an error, not a setting
// quietly lost. With keepNotes, a comment beside a replaced value stays too.
func patchYAML(content string, kv [][2]string, keepNotes bool) (string, error) {
	lines := strings.Split(content, "\n")
	for _, p := range kv {
		// JSON strings are YAML double-quoted strings, so "off" stays a
		// string and a URL with a # in it stays whole.
		q, _ := json.Marshal(p[1])
		line := p[0] + ": " + string(q)
		switch i := keyLine(lines, p[0]); {
		case i >= 0:
			if !strings.HasPrefix(lines[i], "#") {
				lines = dropValueLines(lines, i+1, keepNotes)
				if note := inlineComment(lines[i]); keepNotes && note != "" {
					line += " " + note
				}
			}
			lines[i] = line
		default:
			if len(lines) > 0 && lines[len(lines)-1] == "" {
				lines = lines[:len(lines)-1]
			}
			lines = append(lines, line, "")
		}
	}
	out := strings.Join(lines, "\n")
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(out)); err != nil {
		return "", fmt.Errorf("would not parse once changed: %w", err)
	}
	for _, p := range kv {
		if got := v.GetString(p[0]); got != p[1] {
			return "", fmt.Errorf("%s would read back as %q, not %q", p[0], got, p[1])
		}
	}
	return out, nil
}

// dropValueLines is lines without the rest of the value set on the line before
// from: a list with an item per line stayed below the new value, and the file
// no longer parsed. Comments and blank lines among the items are kept, and with
// keepNotes a comment beside an item, on a line of its own.
func dropValueLines(lines []string, from int, keepNotes bool) []string {
	out := slices.Clone(lines[:from])
	for i, l := range lines[from:] {
		text := strings.TrimSpace(l)
		switch {
		case text == "" || text[0] == '#':
			out = append(out, l)
		case l[0] == ' ' || l[0] == '\t' || text == "-" || strings.HasPrefix(l, "- ") || strings.Trim(inlineValue(text), "]}, \t") == "":
			if note := inlineComment(l); keepNotes && note != "" {
				out = append(out, "  "+note)
			}
		default:
			return append(out, lines[from+i:]...)
		}
	}
	return out
}

// inlineComment is the comment at the end of a line of YAML, from its #, or "".
func inlineComment(line string) string {
	return strings.TrimSpace(line[len(inlineValue(line)):])
}

// yamlComment matches a line of YAML up to its comment, then the comment. A #
// starts one only after a space and outside quotes, and a quote opens only
// where a value can start: the one in don't is a letter.
var yamlComment = regexp.MustCompile(`^((?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*'|[^\s\[{,"'#][^\s\[{,]*|[\s\[{,])*?)((?:^|\s)#.*)$`)

// inlineValue is a line of YAML up to its comment.
func inlineValue(line string) string {
	if m := yamlComment.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return line
}

// keyLine is the line that sets key at the top level, else the first
// commented-out example of it ("# searxng_url: ..."), else -1.
func keyLine(lines []string, key string) int {
	set := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `\s*:`)
	example := regexp.MustCompile(`^#\s*` + regexp.QuoteMeta(key) + `\s*:`)
	for _, re := range []*regexp.Regexp{set, example} {
		for i, l := range lines {
			if re.MatchString(l) {
				return i
			}
		}
	}
	return -1
}
