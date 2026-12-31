package config

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/viper"
	"golang.org/x/mod/modfile"

	embedcfg "github.com/juanhuttemann/deep-research/config"
	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Config holds all configuration for the deep research agent. The embedded
// agent.Config is the LLM/search half, passed straight to agent.New.
type Config struct {
	agent.Config
	DataFile string
	// RunTimeout is the deadline for a whole run. It covers searching and
	// scraping, which dominate wall-clock time and are not model calls, so it
	// is its own setting rather than a multiple of ModelCallTimeout.
	RunTimeout      time.Duration
	SourcesPerTopic int // sources per sub-agent; 0 => the --mode tier decides
	SubTopics       int // exact sub-topics per plan; 0 => the planner chooses up to the --mode tier's
	// NoFollowUps skips the follow-up round between research and analysis
	// (follow_ups: false). A negative, so that a Config built without Load
	// runs the round as the default does.
	NoFollowUps bool
	// Report is the shape reports are written in (report_format,
	// report_words, report_pages, report_tables), normalized: the standard report is the
	// zero value.
	Report agent.ReportSpec
	// ResolveConflicts is the conflict round's setting (resolve_conflicts):
	// "" for auto, else on or off.
	ResolveConflicts string
	// Academic is the paper search setting (academic): "" for auto, else on
	// or off.
	Academic string
	// NoClarify asks no clarifying questions before planning (clarify:
	// off). A negative, as NoFollowUps is.
	NoClarify bool
	// Concurrency is how many sub-agents search at once. Every other budget
	// in the tool is configurable; this one used to be a literal 3 in the UI,
	// so a deep run with six sub-topics could not be widened or, on a rate-
	// limited provider, narrowed.
	Concurrency int
	// NoUpdateCheck turns off the daily look for a newer release behind the
	// start screen's and serve's "is available" line (update_check: false).
	// A negative, as NoFollowUps is, so a Config built without Load checks
	// as the default does.
	NoUpdateCheck bool
	// Inline draws a bare drsh's start screen, pickers and brief at the
	// cursor under the shell's output (fullscreen: false) instead of on the
	// terminal's alternate screen. A negative, as NoFollowUps is, so a
	// Config built without Load takes the screen as the default does.
	Inline bool
	// LiveRuns has every --jsonl research run also copy its events to the
	// live spool (live_runs), where drsh serve finds it to watch. Off by
	// default: it writes a file per run the user may never look at.
	LiveRuns bool
	// PDFFonts are font files (pdf_font) the PDF export draws the
	// characters its bundled fonts lack from, before the system's, ~
	// expanded.
	PDFFonts []string
	// ModelFallback is the raw model_fallback setting (comma-separated
	// provider or provider:model entries), resolved into ModelFallbacks.
	ModelFallback string
	// phaseSettings are the models.<phase> settings as written, resolved into
	// PhaseModels.
	phaseSettings []phaseSetting
	// searchRatesSet are the rates search_pricing itself gives, for drsh
	// config to tell from the defaults in SearchPricing.
	searchRatesSet map[string]map[string]float64
	// FactCheckMaxCalls is the most calls the fact-check is split into
	// (fact_check_max_calls); 0 leaves it to the check.
	FactCheckMaxCalls int
	// fallback is the key from the environment or config.yaml for each
	// transport, with the endpoint it goes with: the one the environment and
	// config.yaml name, before `drsh login`'s choice. See
	// FallbackKey.
	fallback map[string]fallbackKey
	// customBase is the address the stored custom key was entered for, ""
	// for none. See backupProviders.
	customBase string
	// serviceFallback is each search service's key from the environment or
	// config.yaml, before a stored one replaced it: what a service falls back
	// to when setup points it at an address its stored key is not for.
	serviceFallback map[string]string
	// degoog is degoog's part of it, by where each key is.
	degoog DegoogKeys
}

type fallbackKey struct{ baseURL, key, source string }

// FallbackKey returns the environment's (or config.yaml's) key for a
// transport ("openai", "claude") and the endpoint it is for. That key is
// only ever sent there: OPENAI_API_KEY set for OpenRouter is no key for
// DeepSeek, which login then asks for.
func (c Config) FallbackKey(transport string) (baseURL, key string) {
	f := c.fallback[transport]
	return f.baseURL, f.key
}

// EnvTemplate is the default contents written to a root .env file by `init`.
// The entries are commented out on purpose so users fill in their own values,
// or export the matching environment variables for a session.
const EnvTemplate = `# Environment overrides for deep-research, for CI and one-off changes.
# The easy way is "drsh setup": it picks the model, web search and page
# extraction and stores the keys (auth.json, readable only by you). The keys
# below are the fallback; every other setting below overrides what setup saved.
# Get a free OpenRouter key (no card): https://openrouter.ai/keys
# OPENAI_API_KEY=
# OPENAI_BASE_URL=https://openrouter.ai/api/v1
# OPENAI_MODEL=openrouter/free
# Optional backup OpenAI-compatible providers tried in order when the primary
# provider fails or hits a daily cap (store each provider's key with
# "drsh login --keep-model", which leaves your model as it is). Unset,
# no backup provider is called:
# DEEP_RESEARCH_MODEL_FALLBACK=nvidia,google-ai-studio
# Optional model for one phase, its provider's key stored the same way. Unset,
# every phase uses OPENAI_MODEL:
# DEEP_RESEARCH_MODEL_FACT_CHECK=google-ai-studio:gemini-3.5-flash
# Or Claude: your subscription via Claude Code (claude auth login), with this
# key as the fallback.
# DEEP_RESEARCH_PROVIDER=claude
# ANTHROPIC_API_KEY=
# SEARXNG_URL=http://localhost:8888
# FIRECRAWL_URL and DEEP_RESEARCH_SCRAPER choose what reads the pages; which
# reader each setup uses: docs/configuration.md, "Research modes".
# FIRECRAWL_URL=http://localhost:3002
# FIRECRAWL_API_KEY=
# degoog, a self-hosted alternative to SearXNG (docs/services.md). The key is
# only for one that protects its search routes:
# DEEP_RESEARCH_SEARCH_ENGINE=degoog
# DEGOOG_URL=http://localhost:4444
# DEGOOG_API_KEY=
# OpenSERP, another one, which loads result pages in a browser:
# DEEP_RESEARCH_SEARCH_ENGINE=openserp
# OPENSERP_URL=http://localhost:7000
# Hosted search instead of SearXNG (page text comes with each result):
# DEEP_RESEARCH_SEARCH_ENGINE=exa
# EXA_API_KEY=
# DEEP_RESEARCH_SEARCH_ENGINE=tavily
# TAVILY_API_KEY=
# Brave searches its own index and returns snippets; the page reader reads
# the pages unless DEEP_RESEARCH_SCRAPER=none:
# DEEP_RESEARCH_SEARCH_ENGINE=brave
# BRAVE_API_KEY=
# Other engines to ask, in order, when that one is refused or down; each needs
# its own address or key. Unset, none is asked:
# DEEP_RESEARCH_SEARCH_FALLBACK=degoog,openserp
# LiteParse's lit command reads PDFs, whatever the scraper (docs/services.md):
# LITEPARSE_PATH=lit
# A local Chromium-family browser renders pages only scripts fill in
# (docs/services.md):
# DEEP_RESEARCH_BROWSER_PATH=chromium
# Unpaywall, which finds open copies of paywalled papers, wants an email with
# each request. It goes to Unpaywall alone; unset, Unpaywall is not asked:
# UNPAYWALL_EMAIL=
`

// DefaultModel is the model a fresh checkout uses.
const DefaultModel = "openrouter/free"

// DefaultClaudeModel is the model provider claude uses unless told otherwise.
const DefaultClaudeModel = "claude-opus-5-5"

// EnvPrefix is the prefix for the per-key environment overrides: any
// config.yaml key resolves from DEEP_RESEARCH_<KEY> when that variable is set.
const EnvPrefix = "DEEP_RESEARCH"

// DefaultRunTimeout is a run's deadline when run_timeout is 0.
const DefaultRunTimeout = 30 * time.Minute

// defaultConcurrency is how many sub-agents search concurrently when nothing
// says otherwise. Three keeps a plan moving without flooding a search backend
// or a rate-limited model provider.
const defaultConcurrency = 3

// Dirs returns the config directory: $DEEP_RESEARCH_CONFIG_DIR, else the
// per-user one. It used to start with the working directory's config/, so a
// run started inside any project with a config/config.yaml (a Rails app, a
// Node service) read that project's file as its own settings, and the same
// command behaved differently in every folder.
func Dirs() []string {
	if d, err := AuthDir(); err == nil {
		return []string{d}
	}
	return nil
}

// Init writes the default config files. It returns the config directory and
// the list of files it actually created (relative to the current working
// directory), so callers can report honestly what happened.
func Init() (dir string, created []string, err error) {
	dir, err = writeDir()
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}

	// config.yaml lives in the config dir and is user-editable; only write it
	// when missing so we never clobber existing config. agent.yaml is not
	// written: a copy froze the prompts at install time, so later releases'
	// prompt changes never reached it. The binary carries them, and an
	// agent.yaml a user creates overrides only the blocks it has.
	//
	// The list is a slice, not a map: ranging a map gave "wrote 2 file(s)" a
	// different order on every run, so two identical inits disagreed about
	// what they had done.
	for _, f := range []struct{ name, content string }{
		{"config.yaml", embeddedConfig("config.yaml")},
	} {
		p := filepath.Join(dir, f.name)
		if _, statErr := os.Stat(p); statErr == nil {
			continue
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", nil, statErr
		}
		if werr := os.WriteFile(p, []byte(f.content), 0o644); werr != nil {
			return "", nil, werr
		}
		created = append(created, p)
	}

	// The .env sits beside config.yaml, where every run reads it. It was
	// written to the working directory, which a run started from anywhere
	// else never read.
	envPath := filepath.Join(dir, ".env")
	if _, statErr := os.Stat(envPath); statErr == nil {
		// existing .env left as-is
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", nil, statErr
	} else if werr := os.WriteFile(envPath, []byte(EnvTemplate), 0o600); werr != nil {
		return "", nil, werr
	} else {
		created = append(created, envPath)
	}

	return dir, created, nil
}

// dockerCompose runs SearXNG on localhost only: it is a search endpoint for
// this machine, not a public instance.
const dockerCompose = `# Local SearXNG for deep-research. Start it with: docker compose up -d
# Full page text is read by the built-in HTML and PDF reader by default.
# Optional Firecrawl (for JS-rendered pages and complex PDFs) runs from its own repository:
# https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md
services:
  searxng:
    image: docker.io/searxng/searxng:latest
    container_name: searxng
    restart: unless-stopped
    ports:
      - "127.0.0.1:8888:8080"
    environment:
      # Without it the container takes ownership of ./searxng and later
      # edits to settings.yml need sudo.
      - FORCE_OWNERSHIP=false
    volumes:
      # :z relabels the mount for SELinux hosts (Fedora, RHEL), where the
      # container is otherwise denied its own settings file; hosts without
      # SELinux ignore it.
      - ./searxng:/etc/searxng:z
`

// searxngSettings enables the JSON API, which SearXNG ships disabled, and
// more web engines than its default three (Brave, DuckDuckGo, Google CSE).
// Engines limit by IP address, so a local SearXNG is throttled like any
// client: with three, a run's searches suspended all of them within a dozen
// queries and the rest of the run found nothing, while with these Yahoo and
// Bing still answered once the default three refused.
const searxngSettings = `use_default_settings: true

server:
  secret_key: "%s"

search:
  formats:
    - html
    - json

# More engines spread a run's queries, so one engine's rate limit does not
# leave a search with no answer. Each is SearXNG's own definition, switched on.
engines:
  - name: bing
    disabled: false
  - name: google
    disabled: false
  - name: yahoo
    disabled: false
  - name: qwant
    disabled: false
`

// InitDocker writes a docker-compose.yml and searxng/settings.yml into dir
// for a local SearXNG, returning the files it created. Existing files are
// left alone, so a second run changes nothing — including the secret.
func InitDocker(dir string) ([]string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	var created []string
	for _, f := range []struct {
		path, content string
		mode          fs.FileMode
	}{
		{filepath.Join(dir, "docker-compose.yml"), dockerCompose, 0o644},
		{filepath.Join(dir, "searxng", "settings.yml"), fmt.Sprintf(searxngSettings, hex.EncodeToString(secret)), 0o600},
	} {
		if _, err := os.Stat(f.path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return created, err
		}
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			return created, err
		}
		if err := os.WriteFile(f.path, []byte(f.content), f.mode); err != nil {
			return created, err
		}
		created = append(created, f.path)
	}
	return created, nil
}

func writeDir() (string, error) {
	return AuthDir()
}

// userConfigDir is os.UserConfigDir, without the XDG_CONFIG_HOME a .env set.
// d.mu is held.
func (d *dotEnvVars) userConfigDir() (string, error) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || !d.set("XDG_CONFIG_HOME") {
		return os.UserConfigDir()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config"), nil
}

// firstEnv returns the first non-empty environment variable among names. The
// OPENAI_* names are canonical; the legacy OPENROUTER_* names are still read
// so existing .env files keep working.
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

// applyEnvDefaults fills in LLM provider and search-service settings:
// environment variables win over the selection saved by `drsh
// login`, which wins over the config file; built-in defaults fill the gap.
func applyEnvDefaults(cfg *Config, v *viper.Viper, sel auth.Selection) {
	// Every setting resolves the same way: the environment, then the saved
	// selection, then the config file, then a built-in default. The provider
	// settings used to skip the file entirely, so an openai_model: written in
	// the one place every other setting lives was silently ignored.
	//
	// The environment is read here, not through viper: viper merges
	// DEEP_RESEARCH_<KEY> with the file, and the saved selection has to sit
	// between the two.
	pick := func(key, saved, fallback string, envNames ...string) string {
		envNames = append(envNames, EnvPrefix+"_"+strings.ToUpper(key))
		for _, s := range []string{firstEnv(envNames...), saved, v.GetString(key)} {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
		return fallback
	}
	openaiSel, claudeSel := savedFor(sel, "openai"), savedFor(sel, "claude")
	cfg.OpenAIBaseURL = pick("openai_base_url", openaiSel.BaseURL, "https://openrouter.ai/api/v1",
		"OPENAI_BASE_URL", "OPENROUTER_BASE_URL")
	// OpenRouter's free router, not a pinned ":free" id: pinned free models
	// are retired regularly, and the first run should cost nothing.
	cfg.OpenAIModel = pick("openai_model", openaiSel.Model, DefaultModel,
		"OPENAI_MODEL", "OPENROUTER_MODEL")
	rawModelFallback := pick("model_fallback", "", strings.Join(v.GetStringSlice("model_fallback"), ","))
	cfg.ModelFallback = parseModelFallbackRaw(rawModelFallback)
	// Claude is chosen, never inferred from which keys happen to be exported.
	// Its model has no bare ANTHROPIC_MODEL name: Claude Code reads that one,
	// often set to an alias the API does not know.
	cfg.Provider = strings.ToLower(pick("provider", sel.Transport, "openai"))
	cfg.ClaudeModel = pick("claude_model", claudeSel.Model, DefaultClaudeModel)
	cfg.AnthropicBaseURL = pick("anthropic_base_url", claudeSel.BaseURL, "https://api.anthropic.com", "ANTHROPIC_BASE_URL")
	// Set by the program that runs drsh on its own endpoint (the Pi
	// extension's bridge), never by setup: drsh alone has no harness.
	cfg.Harness = pick("harness", "", "")
	cfg.UpstreamEndpoint = pick("upstream_endpoint", "", "")
	cfg.UpstreamTransport = pick("upstream_transport", "", "")
	cfg.HarnessCosts = v.GetBool("harness_costs")
	// Where a key from the environment or config.yaml goes: the endpoint
	// they name, not the one login chose.
	cfg.fallback = map[string]fallbackKey{
		"openai": fallbackFor(fallbackKey{baseURL: pick("openai_base_url", "", "https://openrouter.ai/api/v1", "OPENAI_BASE_URL", "OPENROUTER_BASE_URL")},
			v, "openai_api_key", "OPENAI_API_KEY", "OPENROUTER_API_KEY"),
		"claude": fallbackFor(fallbackKey{baseURL: pick("anthropic_base_url", "", "https://api.anthropic.com", "ANTHROPIC_BASE_URL")},
			v, "anthropic_api_key", "ANTHROPIC_API_KEY"),
	}
	// Public instances out of the box ("auto"); "off" is the model-as-search
	// mode that used to be the default, kept for runs that want no search.
	cfg.SearXNGURL = pick("searxng_url", "", "", "SEARXNG_URL")
	if cfg.SearXNGURL == "" {
		cfg.SearXNGURL, cfg.SearXNGUnset = "auto", true
	}
	if strings.EqualFold(cfg.SearXNGURL, "off") || strings.EqualFold(cfg.SearXNGURL, "none") {
		cfg.SearXNGURL = ""
	}
	cfg.FirecrawlURL = pick("firecrawl_url", "", "", "FIRECRAWL_URL")
	cfg.FirecrawlAPIKey = pick("firecrawl_api_key", "", "", "FIRECRAWL_API_KEY")
	// The engine is chosen, never inferred from an exported key: a key alone
	// would quietly send every query to a paid third party.
	cfg.SearchEngine = strings.ToLower(pick("search_engine", "", "searxng"))
	if cfg.SearchEngine == "none" {
		cfg.SearchEngine = "off"
	}
	// A YAML list reads as no string (see openserp_engines below).
	rawFallback := pick("search_fallback", "", strings.Join(v.GetStringSlice("search_fallback"), ","))
	cfg.SearchFallback = fallbackList(rawFallback, cfg.SearchEngine)
	cfg.SearchFallbackOff = isFallbackOff(rawFallback)
	cfg.Scraper = strings.ToLower(pick("scraper", "", ""))
	cfg.ExaAPIKey = pick("exa_api_key", "", "", "EXA_API_KEY")
	cfg.TavilyAPIKey = pick("tavily_api_key", "", "", "TAVILY_API_KEY")
	cfg.BraveAPIKey = pick("brave_api_key", "", "", "BRAVE_API_KEY")
	cfg.DegoogURL = pick("degoog_url", "", "", "DEGOOG_URL")
	cfg.DegoogAPIKey = pick("degoog_api_key", "", "", "DEGOOG_API_KEY")
	cfg.OpenSERPURL = pick("openserp_url", "", "", "OPENSERP_URL")
	// No OPENSERP_ENGINES: that prefix is OpenSERP's own. A YAML list reads as
	// no string, and was dropped for the default without a word.
	cfg.OpenSERPEngines = pick("openserp_engines", "", strings.Join(v.GetStringSlice("openserp_engines"), ","))
	cfg.LiteParsePath = pick("liteparse_path", "", "", "LITEPARSE_PATH")
	cfg.BrowserPath = pick("browser_path", "", "")
	cfg.RespectRobots = v.GetBool("respect_robots")
	cfg.UnpaywallEmail = pick("unpaywall_email", "", "", "UNPAYWALL_EMAIL")
}

// savedFor is the saved selection when it is for transport, else nothing:
// a saved Claude model is no OpenAI model.
func savedFor(sel auth.Selection, transport string) auth.Selection {
	if sel.Transport != transport {
		return auth.Selection{}
	}
	return sel
}

// applyKeys picks the key for the endpoint the settings resolved to: a key
// stored by `drsh login` for that endpoint, else the environment's,
// else the config file's. Every key is bound to an endpoint: a stored one to
// the endpoint it was entered for, the environment's to the one the
// environment and config file name. So an OPENAI_BASE_URL pointed elsewhere
// for one run never receives the stored OpenRouter key, and a DeepSeek chosen
// in login never receives the OPENAI_API_KEY meant for OpenRouter.
func applyKeys(cfg *Config, store *auth.Store, sel auth.Selection) error {
	base, transport := cfg.OpenAIBaseURL, "openai"
	if cfg.Provider == "claude" {
		base, transport = cfg.AnthropicBaseURL, "claude"
	}
	key, from, err := store.KeyFor(base, sel.Provider)
	if err != nil {
		return fmt.Errorf("stored key for %s in %s: %w", from, store.Path(), err)
	}
	source := agent.KeyFromLogin
	if fb := cfg.fallback[transport]; key == "" && auth.SameEndpoint(fb.baseURL, base) {
		key, source = fb.key, fb.source
	}
	if key == "" {
		source = ""
		if sel.Provider == catalogOllama && auth.SameEndpoint(sel.BaseURL, base) {
			// Ollama takes no key. This is not stored at login: there it
			// would hide the key of a proxy put before Ollama since, or
			// replace the one of an Ollama at another address.
			key = auth.NoKey
		}
	}
	cfg.KeySource = source
	if cfg.Provider == "claude" {
		cfg.AnthropicAPIKey = key
		cfg.ClaudeAPIOnly = claudeAPIOnly(sel, base, key != "")
		return nil
	}
	cfg.OpenAIAPIKey = key
	return nil
}

// claudeAPIOnly reports whether a run on provider claude stays off the Claude
// Code sign-in, with base as the endpoint and hasKey a key for it.
//
// The API was picked over the subscription: a run must not go through Claude
// Code and bill the plan instead. The choice decides it, not the endpoint: an
// ANTHROPIC_BASE_URL overriding it for a run (a proxy) is still the API, and
// claude -p would ignore that URL. An endpoint other than Anthropic's is the
// choice too, when nothing else was chosen or when it has a key: set up from
// the environment, a Kimi or MiniMax URL and key were dropped for claude -p,
// which billed the subscription and sent their model's name to Anthropic.
// A subscription with no key for such a URL keeps the subscription.
func claudeAPIOnly(sel auth.Selection, base string, hasKey bool) bool {
	picked := sel.Transport == "claude"
	elsewhere := !anthropicHost(base) && (!picked || hasKey)
	return picked && sel.Provider != catalogClaudeSubscription || elsewhere
}

// anthropicHost reports whether base is Anthropic's own API.
func anthropicHost(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	return err == nil && strings.EqualFold(u.Hostname(), "api.anthropic.com")
}

// ServiceKeyError is a load stopped by a search service's stored key, which
// says nothing about the model: LoadModel does not meet it.
type ServiceKeyError struct{ Err error }

func (e ServiceKeyError) Error() string { return e.Err.Error() }
func (e ServiceKeyError) Unwrap() error { return e.Err }

// applyServiceKeys puts a key `drsh setup` stored for a search service in
// place of the environment's and config.yaml's. Setup asked for it, so it is
// the one meant; the environment's stays the fallback, as for model keys. Each
// stored key goes only to the address it was entered for, and is resolved
// only for a service uses names.
func applyServiceKeys(cfg *Config, store *auth.Store, uses func(name string) bool) error {
	for _, s := range cfg.serviceSlots() {
		*s.dst = cfg.ServiceFallbackKey(s.name, s.baseURL)
		if !uses(s.name) {
			continue
		}
		key, err := store.ServiceKey(s.name, s.baseURL)
		if err != nil {
			return ServiceKeyError{fmt.Errorf("stored %s key in %s: %w", s.name, store.Path(), err)}
		}
		if key != "" {
			*s.dst = key
		}
	}
	return nil
}

// fallbackFor fills in f's key: the environment's, else the config file's.
func fallbackFor(f fallbackKey, v *viper.Viper, keyName string, envNames ...string) fallbackKey {
	f.key, f.source = strings.TrimSpace(firstEnv(append(envNames, EnvPrefix+"_"+strings.ToUpper(keyName))...)), agent.KeyFromEnv
	if f.key == "" {
		// The API key is a secret and belongs in auth.json, .env or the
		// environment; it is still read from the file for symmetry.
		f.key, f.source = strings.TrimSpace(v.GetString(keyName)), agent.KeyFromConfig
	}
	return f
}

// catalogClaudeSubscription is catalog.ClaudeSubscription; config does not
// import the catalog for one string.
const catalogClaudeSubscription = "claude-subscription"

// catalogOllama is catalog.Ollama, for the same reason.
const catalogOllama = "ollama"

// catalogCustom is catalog.Custom, for the same reason.
const catalogCustom = "custom"

// AuthDir is the config directory, where `drsh login` keeps auth.json and
// model.json too: DEEP_RESEARCH_CONFIG_DIR when set, else the per-user one.
// Never the project's config/ directory, which sits in a checkout.
//
// A .env has no say in it: that file was found in this directory, and going
// by what it set, the next load looked in another, did not find it there,
// dropped what it had set and came back, over and over under `drsh serve`.
func AuthDir() (string, error) {
	dotEnv.mu.Lock()
	defer dotEnv.mu.Unlock()
	if d := os.Getenv("DEEP_RESEARCH_CONFIG_DIR"); d != "" && !dotEnv.set("DEEP_RESEARCH_CONFIG_DIR") {
		return d, nil
	}
	base, err := dotEnv.userConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: user config dir: %w", err)
	}
	return filepath.Join(base, "deep-research"), nil
}

// loadLogin reads what `drsh login` saved. With no user config
// directory there is nothing saved, which is not an error.
func loadLogin() (*auth.Store, auth.Selection, error) {
	dir, err := AuthDir()
	if err != nil {
		return auth.Empty(), auth.Selection{}, nil
	}
	store, err := auth.Load(dir, os.Stderr)
	if err != nil {
		return nil, auth.Selection{}, err
	}
	sel, _, err := auth.LoadSelection(dir)
	return store, sel, err
}

// loadMu keeps loads apart: each puts the .env in the environment and reads
// it back, and serve may load for a run and a question at once.
var loadMu sync.Mutex

// Load resolves configuration via the Dirs chain.
func Load() (Config, error) { return load(allKeys) }

// LoadSettings is Load without the stored keys, so no key command runs: for
// a question about the configuration that a locked vault must not stop. It
// is not a configuration to run on.
func LoadSettings() (Config, error) { return load(noKeys) }

// LoadModel is Load without the search services' stored keys: for a check
// that asks only the model, which a vault locked on the search key must
// neither stop nor hold up. It is not a configuration to search with.
func LoadModel() (Config, error) { return load(modelKey) }

// LoadScraper is Load with no stored key but the one of the service that
// reads pages: for a check of page reading alone, which a vault locked on the
// model's or a search engine's key must neither stop nor hold up. It is not a
// configuration to run on.
func LoadScraper() (Config, error) { return load(scraperKey) }

// storedKeys is which of the keys login and setup stored a load resolves,
// each of which may run a command.
type storedKeys int

const (
	noKeys storedKeys = iota
	modelKey
	scraperKey
	allKeys
	// noFallbacks is noKeys with model_fallback left unresolved: setup replaces
	// it, so one that is refused must not stop the load.
	noFallbacks
)

// readConfigYAML reads config.yaml alone, without the environment.
func readConfigYAML(dirs []string) (*viper.Viper, error) {
	_, cfgYAML, err := readFile(dirs, "config.yaml", embeddedConfig("config.yaml"))
	if err != nil {
		return nil, err
	}
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(cfgYAML)); err != nil {
		return nil, fmt.Errorf("read config.yaml: %w", quotelessError(err))
	}
	return v, nil
}

// rejectedValue is a load stopped by a setting's value. Its text quotes the
// value, for a typo to be seen; safe is the same without it, for drsh config,
// whose output is made to be shared and where a URL under the wrong key would
// bring its password.
type rejectedValue struct {
	error
	safe string
}

func (e rejectedValue) Unwrap() error { return e.error }

// withoutValue is err without a value it rejects.
func withoutValue(err error) error {
	if r, ok := errors.AsType[rejectedValue](err); ok {
		return errors.New(r.safe)
	}
	return err
}

// fileQuote is text of the file a YAML error quotes.
var fileQuote = regexp.MustCompile("(?s)`.*`|\".{2,}\"|'.{2,}'")

// quotelessError is a config.yaml parse error without what it quotes of the
// file, which can be a key: serve shows a failed load in the browser, and
// drsh config's output is pasted into issues. The line number stays.
func quotelessError(err error) error {
	return errors.New(fileQuote.ReplaceAllString(err.Error(), "…"))
}

func load(keys storedKeys) (Config, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	dirs := Dirs()
	if err := loadDotEnv(dirs); err != nil {
		return Config{}, err
	}
	for _, f := range StrayFiles() {
		_, _ = fmt.Fprintf(os.Stderr, "warning: %s holds deep-research settings, which are read only from %s now; move them there\n",
			f, strings.Join(dirs, ", "))
	}

	v, err := readConfigYAML(dirs)
	if err != nil {
		return Config{}, err
	}
	// Read before the environment covers it.
	degoog := degoogKeys(v)
	// Every config.yaml key can also be set as DEEP_RESEARCH_<KEY>, e.g.
	// DEEP_RESEARCH_SOURCES_PER_TOPIC=9. This is documented in docs/configuration.md and in config.yaml:
	// an override channel nobody has written down is indistinguishable from
	// the tool ignoring its own config file.
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	v.SetDefault("data_file", "~/.deep-research/research.jsonl")
	v.SetDefault("model_call_timeout", "120s")
	v.SetDefault("model_call_retries", 2)
	v.SetDefault("run_timeout", "30m")
	v.SetDefault("sources_per_topic", 0)
	v.SetDefault("concurrency", defaultConcurrency)
	v.SetDefault("sub_topics", 0)
	v.SetDefault("follow_ups", true)
	v.SetDefault("resolve_conflicts", "auto")
	v.SetDefault("academic", "auto")
	v.SetDefault("report_format", "standard")
	v.SetDefault("report_words", 0)
	v.SetDefault("report_pages", 0)
	v.SetDefault("report_tables", "auto")
	v.SetDefault("report_images", "off")
	v.SetDefault("clarify", "auto")
	v.SetDefault("update_check", true)
	v.SetDefault("fullscreen", true)
	v.SetDefault("live_runs", false)
	v.SetDefault("harness_costs", false)
	v.SetDefault("pdf_font", []string{})
	v.SetDefault("fact_check_max_calls", 0)
	v.SetDefault("max_tokens", 0)
	v.SetDefault("max_cost_usd", 0)
	v.SetDefault("respect_robots", false)
	v.SetDefault("liteparse_max_pages", 50)
	v.SetDefault("liteparse_timeout", "60s")
	// The setting was originally spelled max_depth back when it capped a run's
	// total sources. Config files on disk still use that name, so it keeps
	// resolving to the same value.
	v.RegisterAlias("max_depth", "sources_per_topic")

	cfg, err := runKeys(v)
	if err != nil {
		return Config{}, err
	}
	cfg.degoog = degoog
	if err := loadModelCalls(&cfg, v); err != nil {
		return Config{}, err
	}

	if cfg.DataFile, err = expandHome(cfg.DataFile); err != nil {
		return Config{}, err
	}
	if cfg.PDFFonts, err = pdfFonts(v); err != nil {
		return Config{}, err
	}

	if err := applyLogin(&cfg, v, keys); err != nil {
		return Config{}, err
	}
	if cfg.Provider != "openai" && cfg.Provider != "claude" {
		const want = "want openai or claude (provider in config.yaml, or DEEP_RESEARCH_PROVIDER)"
		return Config{}, rejectedValue{fmt.Errorf("provider %q: %s", cfg.Provider, want), "provider: " + want}
	}

	agentPath, agentYAML, err := readFile(dirs, "agent.yaml", embeddedConfig("agent.yaml"))
	if err != nil {
		return Config{}, err
	}
	a := viper.New()
	a.SetConfigType("yaml")
	if err := a.ReadConfig(strings.NewReader(agentYAML)); err != nil {
		return Config{}, rejectedValue{fmt.Errorf("read agent.yaml: %w", err), "read agent.yaml: " + quotelessError(err).Error()}
	}
	if err := loadAgentConfig(&cfg, a, agentPath); err != nil {
		return Config{}, err
	}
	// Under loadMu, so it goes with the settings read above.
	cfg.Env = tools.NewEnv(os.Environ())

	return cfg, nil
}

// applyLogin settles the provider and search settings on what login saved,
// and the stored keys asked for.
func applyLogin(cfg *Config, v *viper.Viper, keys storedKeys) error {
	store, sel, err := loadLogin()
	if err != nil {
		return err
	}
	applyEnvDefaults(cfg, v, sel)
	// In every kind of load: setup checks a draft on settings read without
	// the stored keys, and reported these as missing.
	cfg.serviceFallback = map[string]string{
		ServiceExa: cfg.ExaAPIKey, ServiceTavily: cfg.TavilyAPIKey, ServiceBrave: cfg.BraveAPIKey,
		ServiceFirecrawl: cfg.FirecrawlAPIKey,
	}
	// In every kind of load: settings read without the stored keys had
	// degoog's other key for any address, and setup's check sent it.
	cfg.degoog.Env.Home = store.FallbackHome(ServiceDegoog, auth.FromEnv)
	cfg.degoog.Config.Home = store.FallbackHome(ServiceDegoog, auth.FromConfig)
	cfg.DegoogAPIKey = cfg.degoog.At(cfg.DegoogURL)
	if c, ok := store.Get(catalogCustom); ok {
		cfg.customBase = c.BaseURL
	}
	switch keys {
	case noFallbacks:
		return nil
	case noKeys:
		return applyOtherModels(cfg, store, keys)
	case scraperKey:
		return applyServiceKeys(cfg, store, cfg.scrapesWith)
	case allKeys:
		if err := applyServiceKeys(cfg, store, cfg.usesService); err != nil {
			return err
		}
	}
	if err := applyKeys(cfg, store, sel); err != nil {
		return err
	}
	return applyOtherModels(cfg, store, keys)
}

// applyOtherModels resolves the models a run can call besides the main one.
func applyOtherModels(cfg *Config, store *auth.Store, keys storedKeys) error {
	if err := applyModelFallbacks(cfg, store, keys); err != nil {
		return err
	}
	return applyPhaseModels(cfg, store, keys)
}

// pdfFonts reads pdf_font: a list of paths in config.yaml, or one string
// of paths joined by the system's list separator (":", ";" on Windows), as
// the environment gives it. Split on that, not on spaces as viper's string
// slices are: a font path often has a space in it.
func pdfFonts(v *viper.Viper) ([]string, error) {
	var raw []string
	switch val := v.Get("pdf_font").(type) {
	case nil:
	case string:
		raw = filepath.SplitList(val)
	case []string:
		raw = val
	case []any:
		for _, item := range val {
			s, ok := item.(string)
			if !ok {
				return nil, rejectedValue{fmt.Errorf("config: pdf_font: %v is not a path (pdf_font in config.yaml, or %s_PDF_FONT)", item, EnvPrefix),
					"config: pdf_font: an item is not a path (pdf_font in config.yaml, or " + EnvPrefix + "_PDF_FONT)"}
			}
			raw = append(raw, s)
		}
	default:
		return nil, rejectedValue{fmt.Errorf("config: pdf_font: want a path or a list of paths, not %v (pdf_font in config.yaml, or %s_PDF_FONT)", val, EnvPrefix),
			"config: pdf_font: want a path or a list of paths (pdf_font in config.yaml, or " + EnvPrefix + "_PDF_FONT)"}
	}
	var out []string
	for _, p := range raw {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		p, err := expandHome(p)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// expandHome expands a leading ~ in path to the home directory.
func expandHome(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand home: %w", err)
	}
	return filepath.Join(home, path[1:]), nil
}

// runKeys are the keys that shape a run: where it is saved, its deadline,
// its breadth and budget, and its report.
func runKeys(v *viper.Viper) (Config, error) {
	runTimeout, err := duration(v, "run_timeout")
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		DataFile:        v.GetString("data_file"),
		RunTimeout:      runTimeout,
		SourcesPerTopic: sourcesPerTopic(v),
		SubTopics:       max(v.GetInt("sub_topics"), 0),
		NoFollowUps:     !v.GetBool("follow_ups"),
		Concurrency:     concurrency(v),
		NoUpdateCheck:   !v.GetBool("update_check"),
		Inline:          !v.GetBool("fullscreen"),
		LiveRuns:        v.GetBool("live_runs"),
	}
	// A file or env var setting this to 0 or a negative number would
	// otherwise mean "no sub-agent runs at all".
	cfg.VisionCacheDir, _ = AuthDir()
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = defaultConcurrency
	}
	// A misspelt format is an error here, where the key that holds it can be
	// named, rather than in the middle of a run that already planned.
	images := v.GetString("report_images")
	if images != "on" && images != "off" {
		return Config{}, fmt.Errorf("config: report_images must be on or off")
	}
	if cfg.Report, err = (agent.ReportSpec{Format: v.GetString("report_format"), Words: v.GetInt("report_words"),
		Tables: v.GetString("report_tables"), Pages: v.GetInt("report_pages"), Images: images == "on"}).Normalized(); err != nil {
		if errors.Is(err, agent.ErrTwoLengths) {
			return Config{}, fmt.Errorf("config: report_words and report_pages are both set: a report takes one length; set" +
				" one to 0 (in config.yaml, or DEEP_RESEARCH_REPORT_WORDS / DEEP_RESEARCH_REPORT_PAGES)")
		}
		return Config{}, rejectedValue{fmt.Errorf("config: %w", err), reportProblem(v)}
	}
	switch c := strings.ToLower(strings.TrimSpace(v.GetString("clarify"))); c {
	case "auto", "off":
		cfg.NoClarify = c == "off"
	default:
		const want = "want auto or off (clarify in config.yaml, or DEEP_RESEARCH_CLARIFY)"
		return Config{}, rejectedValue{fmt.Errorf("config: clarify %q: %s", c, want), "config: clarify: " + want}
	}
	raw := v.GetString("resolve_conflicts")
	if cfg.ResolveConflicts, err = agent.ParseResolveConflicts(raw); err != nil {
		const want = "want auto, on or off (resolve_conflicts in config.yaml, or DEEP_RESEARCH_RESOLVE_CONFLICTS)"
		return Config{}, rejectedValue{fmt.Errorf("config: resolve_conflicts %q: %s", raw, want), "config: resolve_conflicts: " + want}
	}
	raw = v.GetString("academic")
	if cfg.Academic, err = agent.ParseAcademic(raw); err != nil {
		const want = "want auto, on or off (academic in config.yaml, or DEEP_RESEARCH_ACADEMIC)"
		return Config{}, rejectedValue{fmt.Errorf("config: academic %q: %s", raw, want), "config: academic: " + want}
	}
	return cfg, nil
}

// reportProblem says which report setting ReportSpec.Normalized refuses, and
// what it takes, without the value.
func reportProblem(v *viper.Viper) string {
	if _, err := (agent.ReportSpec{Format: v.GetString("report_format")}).Normalized(); err != nil {
		return "config: report_format: want one of " + strings.Join(agent.ReportFormats, ", ")
	}
	if _, err := (agent.ReportSpec{Tables: v.GetString("report_tables")}).Normalized(); err != nil {
		return "config: report_tables: want one of " + strings.Join(agent.ReportTables, ", ")
	}
	return fmt.Sprintf("config: want report_words from 0 to %d and report_pages from 0 to %d", agent.MaxReportWords, agent.MaxReportPages)
}

// duration reads a duration key, refusing text that is not one. A bare
// number is refused too: viper reads it as
// nanoseconds, so run_timeout: 1800, meant as seconds, was 1.8µs, and every
// run failed with a deadline that named no key.
func duration(v *viper.Viper, key string) (time.Duration, error) {
	raw := strings.TrimSpace(v.GetString(key))
	if _, err := strconv.ParseFloat(raw, 64); err == nil && raw != "0" {
		return 0, rejectedKey(key, raw, "give a unit, as in 30m or 300s")
	}
	if raw == "" {
		return 0, nil
	}
	// Parsed here, not by viper's GetDuration, which drops the error: text
	// it could not read ("nonsense", "30 min") was 0, the default, and the
	// deadline the reader set was ignored without a word.
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, rejectedKey(key, strconv.Quote(raw), "not a duration; give one as in 30m or 300s")
	}
	return d, nil
}

// rejectedKey refuses key's value, as shown, for the reason why.
func rejectedKey(key, shown, why string) error {
	why = fmt.Sprintf("%s (%s in config.yaml, or %s_%s)", why, key, EnvPrefix, strings.ToUpper(key))
	return rejectedValue{fmt.Errorf("config: %s %s: %s", key, shown, why), "config: " + key + ": " + why}
}

// sourcesPerTopic reads sources_per_topic, or its older max_depth spelling.
// The alias makes viper look the env var up under the new name only, so
// DEEP_RESEARCH_MAX_DEPTH, a documented spelling, was silently ignored; it
// is read by hand, below the new name's own variable.
func sourcesPerTopic(v *viper.Viper) int {
	if _, set := os.LookupEnv(EnvPrefix + "_SOURCES_PER_TOPIC"); !set {
		if raw, set := os.LookupEnv(EnvPrefix + "_MAX_DEPTH"); set {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				return n
			}
		}
	}
	return v.GetInt("sources_per_topic")
}

// concurrency reads the setting that was spelled parallelism until the
// per-run setting: a lower value only slows a run, which "parallelism" did
// not say. Config files and scripts with the old name keep working. Not a
// viper alias: registering one moves the old key's file value over the new
// one, so a file with both would take the old. Here the environment beats
// the file, and within each the new name beats the old.
func concurrency(v *viper.Viper) int {
	if _, set := os.LookupEnv(EnvPrefix + "_CONCURRENCY"); set {
		return v.GetInt("concurrency")
	}
	if raw, set := os.LookupEnv(EnvPrefix + "_PARALLELISM"); set {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			return n
		}
	}
	if !v.InConfig("concurrency") && v.InConfig("parallelism") {
		return v.GetInt("parallelism")
	}
	return v.GetInt("concurrency")
}

// loadModelCalls reads what every model call is given: its deadline, its
// retries and each phase's reasoning effort.
func loadModelCalls(cfg *Config, v *viper.Viper) (err error) {
	if cfg.ModelCallTimeout, err = duration(v, "model_call_timeout"); err != nil {
		return err
	}
	cfg.ModelCallRetries = v.GetInt("model_call_retries")
	cfg.LiteParseMaxPages = max(v.GetInt("liteparse_max_pages"), 0)
	if cfg.LiteParseTimeout, err = duration(v, "liteparse_timeout"); err != nil {
		return err
	}
	if cfg.Budget, err = loadBudget(v); err != nil {
		return err
	}
	if err := loadPricing(cfg, v); err != nil {
		return err
	}
	if cfg.phaseSettings, err = loadPhaseModels(v); err != nil {
		return err
	}
	if cfg.FactCheckMaxCalls, err = factCheckMaxCalls(v); err != nil {
		return err
	}
	cfg.Effort, err = loadEffort(v)
	return err
}

// loadBudget reads a run's spending caps, max_tokens and max_cost_usd, 0
// for none. Text that is not a number is refused rather than read as 0, as
// viper reads it: a cap typed wrong would be no cap, and nothing said.
func loadBudget(v *viper.Viper) (agent.Budget, error) {
	tokens, err := budgetKey(v, "max_tokens", func(s string) (float64, error) {
		n, err := strconv.ParseInt(s, 10, 64)
		return float64(n), err
	})
	if err != nil {
		return agent.Budget{}, err
	}
	cost, err := budgetKey(v, "max_cost_usd", func(s string) (float64, error) {
		return strconv.ParseFloat(strings.TrimPrefix(s, "$"), 64)
	})
	if err != nil {
		return agent.Budget{}, err
	}
	return agent.Budget{MaxTokens: int64(tokens), MaxCostUSD: cost}, nil
}

// budgetKey reads one cap with parse, refusing a negative one.
func budgetKey(v *viper.Viper, key string, parse func(string) (float64, error)) (float64, error) {
	raw := strings.TrimSpace(v.GetString(key))
	if raw == "" {
		return 0, nil
	}
	n, err := parse(raw)
	// "inf" parses, and as a cap would stop every run at its first call.
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, rejectedKey(key, strconv.Quote(raw), "want a number, 0 for no cap")
	}
	return n, nil
}

// effortPhases are the reasoning_effort keys, each with the field it sets and
// its default. The defaults lower only the phases accuracy does not rest on:
// the planner writes search queries, a follow-up question reads a finished
// run. The analysis, the fact-check and the report keep the provider's own
// default, which differs by model (DeepSeek's reasons as at high, Claude Opus
// 5.5's is medium), so one level for all would slow some down. Search left
// to its default too: without a search engine that call writes the findings.
var effortPhases = []struct {
	key, def string
	field    func(*agent.Effort) *string
}{
	{"plan", "low", func(e *agent.Effort) *string { return &e.Plan }},
	// The check reads one question and asks at most three things.
	{"clarify", "low", func(e *agent.Effort) *string { return &e.Clarify }},
	{"search", "default", func(e *agent.Effort) *string { return &e.Search }},
	// Follow-ups only pick up to three search queries for gaps in the findings.
	{"follow_up", "low", func(e *agent.Effort) *string { return &e.FollowUp }},
	{"analyze", "default", func(e *agent.Effort) *string { return &e.Analyze }},
	{"fact_check", "default", func(e *agent.Effort) *string { return &e.FactCheck }},
	{"summarize", "default", func(e *agent.Effort) *string { return &e.Summarize }},
	// An instant run's one call: the report, written from the findings.
	{"answer", "default", func(e *agent.Effort) *string { return &e.Answer }},
	// Never "default": behind Pi a call with no level runs with thinking off,
	// and a model that reads images well while thinking misreads them then.
	{"vision", "low", func(e *agent.Effort) *string { return &e.Vision }},
	{"chat", "medium", func(e *agent.Effort) *string { return &e.Chat }},
}

// loadEffort reads reasoning_effort, one level per phase. Each leaf is read on
// its own, so DEEP_RESEARCH_REASONING_EFFORT_ANALYZE overrides one phase, and
// defaulted on its own, because a config.yaml on disk replaces the embedded
// one whole and would otherwise drop every phase it does not name.
func loadEffort(v *viper.Viper) (agent.Effort, error) {
	var e agent.Effort
	// One level for every phase, or a value of another type, reads as a
	// setting and would be ignored: GetString turns what is not a string into
	// "", which is the provider's default.
	switch root := v.Get("reasoning_effort").(type) {
	case nil, map[string]any:
	case string:
		if root != "" {
			const want = "give a level per phase (reasoning_effort.analyze: medium, or DEEP_RESEARCH_REASONING_EFFORT_ANALYZE)"
			return e, rejectedValue{fmt.Errorf("reasoning_effort %q: %s", root, want), "reasoning_effort: " + want}
		}
	default:
		return e, rejectedValue{fmt.Errorf("reasoning_effort: want a level per phase, got %v", root), "reasoning_effort: want a level per phase"}
	}
	known := map[string]bool{}
	for _, p := range effortPhases {
		known[p.key] = true
		key := "reasoning_effort." + p.key
		v.SetDefault(key, p.def)
		level, err := effortLevel(v.Get(key))
		if err != nil {
			where := fmt.Sprintf("%s (DEEP_RESEARCH_%s): ", key, strings.ToUpper(strings.ReplaceAll(key, ".", "_")))
			return e, rejectedValue{fmt.Errorf("%s%w", where, err), where + "want default, " + strings.Join(agent.EffortLevels, ", ")}
		}
		*p.field(&e) = level
	}
	for k := range v.GetStringMap("reasoning_effort") {
		if !known[k] {
			const want = "no such phase (want plan, clarify, search, follow_up, analyze, fact_check, summarize, answer, vision or chat)"
			return e, rejectedValue{fmt.Errorf("reasoning_effort.%s: %s", k, want), "reasoning_effort: " + want}
		}
	}
	return e, nil
}

// effortLevel is one phase's configured level; a list or a number is not one.
func effortLevel(raw any) (string, error) {
	s, ok := raw.(string)
	if !ok && raw != nil {
		return "", fmt.Errorf("%v is not an effort level", raw)
	}
	return agent.ParseEffort(s)
}

// loadAgentConfig reads the prompts from a, the agent.yaml at path ("" for
// the embedded copy).
func loadAgentConfig(cfg *Config, a *viper.Viper, path string) error {
	embedded := viper.New()
	embedded.SetConfigType("yaml")
	if err := embedded.ReadConfig(strings.NewReader(embeddedConfig("agent.yaml"))); err != nil {
		return fmt.Errorf("read embedded agent.yaml: %w", err)
	}
	// The per-key fallback cannot catch a stale file: its old prompts are all
	// present, and they win. Only the version says they predate the parsers.
	// A missing key is not stale — it falls back to the current prompt.
	// The path is absolute because three directories can hold the file read.
	if v := embedded.GetInt("prompts_version"); a.GetInt("prompts_version") != v {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		_, _ = fmt.Fprintf(os.Stderr, "warning: %s is not prompts_version %d; its prompts may not produce what"+
			" this release parses — move it aside to use the built-in prompts, or update it from this"+
			" release's config/agent.yaml\n", path, v)
	}
	for _, in := range []struct {
		key string
		dst *string
	}{
		{"analyzer_instructions", &cfg.AnalyzerInstructions},
		{"follow_up_instructions", &cfg.FollowUpInstructions},
		{"fact_checker_instructions", &cfg.FactCheckerInstructions},
		{"summarizer_instructions", &cfg.SummarizerInstructions},
		{"answerer_instructions", &cfg.AnswererInstructions},
		{"search_instructions", &cfg.SearchInstructions},
		{"planner_instructions", &cfg.PlanningInstructions},
		{"clarifier_instructions", &cfg.ClarifierInstructions},
		{"chat_instructions", &cfg.ChatInstructions},
	} {
		s := strings.TrimRight(a.GetString(in.key), " \t\r\n")
		if s == "" {
			s = strings.TrimRight(embedded.GetString(in.key), " \t\r\n")
		}
		if s == "" {
			return fmt.Errorf("agent.yaml: missing required key %s", in.key)
		}
		*in.dst = s
	}
	return nil
}

// readFile returns the first dirs/name that exists, with its path so a
// warning about it can say which one was read; path is "" for embedded.
func readFile(dirs []string, name, embedded string) (path, content string, err error) {
	for _, d := range dirs {
		p := filepath.Join(d, name)
		b, err := os.ReadFile(p)
		if err == nil {
			return p, string(b), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
	}
	return "", embedded, nil
}

// embeddedConfig returns the bundled default config file by name.
func embeddedConfig(name string) string {
	b, err := embedcfg.ConfigFS.ReadFile(name)
	if err != nil {
		return ""
	}
	return string(b)
}

// loadDotEnv reads the config directory's .env. A project's own .env is not
// read: most hold an OPENAI_API_KEY of their own, which silently replaced
// the one deep-research was set up with whenever a run started there.
//
// Each load reads the file anew: a variable an earlier load took from it
// follows an edit and goes when its line does, as `drsh serve` loads the
// configuration again while it runs. Variables set outside the file are
// never touched.
func loadDotEnv(dirs []string) error {
	vars, err := readDotEnv(dirs)
	if err != nil {
		return err
	}
	return dotEnv.apply(vars)
}

var errDotEnvNotValid = errors.New("not valid: look for a quote left open or a line that is not NAME=value")

// readDotEnv is what the .env files say, the first of dirs winning, also for
// a variable the shell overrides.
func readDotEnv(dirs []string) (map[string]string, error) {
	vars := map[string]string{}
	for _, d := range dirs {
		p := filepath.Join(d, ".env")
		got, err := godotenv.Read(p)
		if err == nil && hasKey(got, "") {
			// The parser takes some lines that are not NAME=value, such as a
			// last one with no "=" and no newline, as a variable with no name.
			err = errDotEnvNotValid
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			// The parser's own error quotes the rest of the file, keys
			// included, and serve shows a failed load in the browser.
			var pathErr *fs.PathError
			if !errors.As(err, &pathErr) {
				err = errDotEnvNotValid
			}
			return nil, fmt.Errorf("load %s: %w", p, err)
		}
		for _, k := range slices.Sorted(maps.Keys(got)) {
			if name := envName(k); !hasKey(vars, name) {
				vars[name] = got[k]
			}
		}
	}
	return vars, nil
}

// envIgnoresCase is a variable for the tests alone.
var envIgnoresCase = runtime.GOOS == "windows"

// envName is the one spelling a variable is kept under. Windows ignores case
// in names, and one written in lower case was set there but not known for
// the .env's when asked for by the name drsh uses.
func envName(k string) string {
	if envIgnoresCase {
		return strings.ToUpper(k)
	}
	return k
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// dotEnvVars are the variables the last load put in the environment.
type dotEnvVars struct {
	mu   sync.Mutex
	vars map[string]string
}

var dotEnv = dotEnvVars{vars: map[string]string{}}

// apply makes the environment hold vars where nothing else set them, in
// place of what the last call put there.
func (d *dotEnvVars) apply(vars map[string]string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	loadShellRoots(vars)
	before := maps.Clone(d.vars)
	// A key command sees these variables: what it printed for the old ones
	// is not the key for the new.
	defer func() {
		if !maps.Equal(before, d.vars) {
			auth.ForgetCommands()
		}
	}()
	for k, old := range d.vars {
		_, kept := vars[k]
		switch cur, set := os.LookupEnv(k); {
		case !set || cur != old:
			// Changed since by someone else, whose it now is.
		case kept:
			continue
		default:
			if err := os.Unsetenv(k); err != nil {
				return err
			}
		}
		delete(d.vars, k)
	}
	for k, v := range vars {
		cur, set := os.LookupEnv(k)
		if _, ours := d.vars[k]; set && !ours {
			continue
		}
		if !set || cur != v {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
		d.vars[k] = v
	}
	return nil
}

// loadShellRoots makes Go load its trusted certificates before vars change
// which those are. It does so once per process, and loaded by a .env's they
// stayed trusted after the .env dropped them; what the .env adds goes to the
// clients instead (tools.Transport). macOS and Windows have the system's
// loaded by now (tools.loadPlatformRoots).
func loadShellRoots(vars map[string]string) {
	if vars["SSL_CERT_FILE"] != "" || vars["SSL_CERT_DIR"] != "" {
		_, _ = x509.SystemCertPool()
	}
}

// set reports whether name holds the value a .env gave it. d.mu is held.
func (d *dotEnvVars) set(name string) bool {
	v, ours := d.vars[name]
	return ours && v == os.Getenv(name)
}

// Fingerprint is the same for as long as every file Load reads holds the
// same content. What only shows the configuration loads again only when it
// changes: a load runs the stored "!command" keys, which may prompt for a
// password.
func Fingerprint() string {
	var paths []string
	for _, d := range Dirs() {
		for _, f := range []string{".env", "config.yaml", "agent.yaml"} {
			paths = append(paths, filepath.Join(d, f))
		}
	}
	if dir, err := AuthDir(); err == nil {
		paths = append(paths, filepath.Join(dir, auth.AuthFile), filepath.Join(dir, auth.ModelFile))
	}
	h := sha256.New()
	for _, p := range paths {
		b, err := os.ReadFile(p)
		// Lengths and the error keep a missing file apart from an empty one,
		// and one file's end apart from the next one's start.
		_, _ = fmt.Fprintf(h, "%s %d %v\n", p, len(b), err)
		_, _ = h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// strayKeys mark a working-directory file as deep-research's own: names no
// other tool uses. OPENAI_API_KEY is not one of them, since a project's .env
// holding it is the project's.
var strayKeys = []string{
	"DEEP_RESEARCH_", "SEARXNG_URL", "FIRECRAWL_URL", "FIRECRAWL_API_KEY", "EXA_API_KEY", "TAVILY_API_KEY", "BRAVE_API_KEY", "UNPAYWALL_EMAIL",
	"DEGOOG_URL", "DEGOOG_API_KEY", "degoog_url", "OPENSERP_URL", "openserp_url", "openserp_engines",
	"sources_per_topic", "searxng_url", "firecrawl_url", "model_call_timeout", "model_fallback", "search_engine", "search_fallback",
}

// StrayFiles lists the working directory's config/config.yaml and .env when
// they hold deep-research settings. Both were read before settings moved to
// the config directory alone; dropping them without a word would leave a
// setup that "stopped working" with nothing to say why.
//
// A file the load reads is none, for a command run in the config directory or
// in the one above it.
func StrayFiles() []string {
	var out []string
	for _, p := range []string{filepath.Join("config", "config.yaml"), ".env"} {
		if isRead(p) {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil || (p != ".env" && isDefaultsSource(b)) {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if slices.ContainsFunc(strayKeys, func(k string) bool { return strings.HasPrefix(line, k) }) {
				if abs, err := filepath.Abs(p); err == nil {
					p = abs
				}
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// modulePath is drsh's own module, as its go.mod declares it.
const modulePath = "github.com/juanhuttemann/deep-research"

// isDefaultsSource reports whether b, the working directory's
// config/config.yaml, is the embedded defaults' source and not settings
// anyone wrote. Its text alone cannot tell: a checkout at another version than
// the binary holds other defaults, so any file beside drsh's own go.mod is one.
// Line endings are ignored, since Git for Windows may have made them CRLF.
func isDefaultsSource(b []byte) bool {
	if strings.ReplaceAll(string(b), "\r\n", "\n") == embeddedConfig("config.yaml") {
		return true
	}
	mod, err := os.ReadFile("go.mod")
	return err == nil && modfile.ModulePath(mod) == modulePath
}

// isRead reports whether p is the config directory's file of that name.
func isRead(p string) bool {
	info, err := os.Stat(p)
	return err == nil && slices.ContainsFunc(Dirs(), func(dir string) bool {
		read, err := os.Stat(filepath.Join(dir, filepath.Base(p)))
		return err == nil && os.SameFile(info, read)
	})
}

// LocalSearXNG is the address init --docker's SearXNG answers at.
const LocalSearXNG = "http://localhost:8888"

// UseLocalSearXNG points dir's config.yaml at the SearXNG init --docker sets
// up, unless config.yaml already configures search: the reader's own choice is
// left alone. It reports whether it updated config.yaml.
func UseLocalSearXNG(dir string) (bool, error) {
	engine, url, err := configuredSearch(dir)
	if err != nil {
		return false, err
	}
	if url != "" || engine != "" {
		return false, nil
	}
	f, err := SearchFile(dir, SearchSettings{Engine: "searxng", SearXNGURL: LocalSearXNG})
	if err != nil {
		return false, err
	}
	if err := f.Write(); err != nil {
		return false, err
	}
	return true, nil
}

// PointsAtLocalSearXNG reports whether dir's config.yaml already sends search
// to the SearXNG init --docker sets up, so a second init --docker can say so
// rather than read as if another choice were in the way. An unset engine
// counts: searxng is the default.
func PointsAtLocalSearXNG(dir string) (bool, error) {
	engine, url, err := configuredSearch(dir)
	if err != nil {
		return false, err
	}
	return (engine == "" || strings.EqualFold(engine, "searxng")) &&
		strings.EqualFold(normalSetting(url), LocalSearXNG), nil
}

// configuredSearch reads search_engine and searxng_url from dir's
// config.yaml, both empty when the file is missing.
func configuredSearch(dir string) (engine, url string, err error) {
	p := filepath.Join(dir, "config.yaml")
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(string(b))); err != nil {
		return "", "", fmt.Errorf("%s does not parse (%w)", p, err)
	}
	return strings.TrimSpace(v.GetString("search_engine")), strings.TrimSpace(v.GetString("searxng_url")), nil
}
