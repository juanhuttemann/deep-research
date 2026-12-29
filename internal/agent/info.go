package agent

import (
	"cmp"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Setup is what a run will use, as the browser page shows it. It is read from
// the configuration, not from a connection, so it never spends a request or
// starts Claude Code to find out.
type Setup struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Search   string `json:"search"`
	Pages    string `json:"pages"`
	// Harness is Config.Harness, and Line the model as ModelLine names it,
	// so a page shows what the report will say without composing it.
	Harness string `json:"harness,omitempty"`
	Line    string `json:"line"`
	// CostNote warns about limits on cost-cap enforcement, shown beside
	// the model before any run starts.
	CostNote string `json:"cost_note,omitempty"`
	// MaxTokens and MaxCostUSD are the caps a run started now takes, 0 for
	// none. CostCapNote is what CostNote would say under any dollar cap, for
	// a page to warn with as soon as one is typed.
	MaxTokens   int64   `json:"max_tokens"`
	MaxCostUSD  float64 `json:"max_cost_usd"`
	CostCapNote string  `json:"cost_cap_note,omitempty"`
}

// ErrSearchConfig marks a search setting that cannot work as written, for
// callers that do not import tools: it is not the model's key to fix.
var ErrSearchConfig = tools.ErrSearchConfig

// Fallbacks are the engines a run asks when its first fails, in order: none
// with search off, or without search_fallback.
func (c Config) Fallbacks() []string {
	if !c.SearchEnabled() {
		return nil
	}
	return tools.FallbackNames(c.SearchFallback, c.SearchEngine)
}

// FallbackNames is tools.FallbackNames, for callers that do not import tools.
func FallbackNames(list, main string) []string { return tools.FallbackNames(list, main) }

// Describe is the run's model, provider, search engine and page source.
func (c Config) Describe() Setup {
	s := Setup{}
	s.Model, s.Provider = c.describeModel()
	s.Harness = c.harness()
	s.Line = ModelLine(s.Model, s.Provider, s.Harness)
	s.Search, s.Pages = c.describeSearch()
	s.CostNote = c.costNote()
	s.MaxTokens, s.MaxCostUSD = c.Budget.MaxTokens, c.Budget.MaxCostUSD
	c.Budget.MaxCostUSD = 1 // any cap: the note does not depend on its size
	s.CostCapNote = c.costNote()
	return s
}

// describeModel names the provider by host, the way a run's record does
// (ModelInfo), never by the full URL: a base URL can carry credentials.
func (c Config) describeModel() (model, provider string) {
	if c.Provider == "claude" {
		if useClaudeCode(c) {
			// Which of the two answers is decided when a run starts.
			return c.ClaudeModel, "Claude Code, else " + host(c.AnthropicBaseURL)
		}
		return c.ClaudeModel, host(c.AnthropicBaseURL)
	}
	if h := c.harness(); h != "" || isLoopback(hostname(c.OpenAIBaseURL)) {
		return c.OpenAIModel, providerName(c.OpenAIModel, h, hostname(c.OpenAIBaseURL))
	}
	return c.OpenAIModel, host(c.OpenAIBaseURL)
}

// describeSearch names the engine and where each source's text comes from.
// A setting the run would refuse says so here too: the page showed a healthy
// setup for a search_engine it did not know, and every launch then failed.
func (c Config) describeSearch() (search, pages string) {
	o := c.SearchOptions()
	if !c.SearchEnabled() {
		// The model suggests URLs; the scraper fetches them, and
		// with none the built-in reader does.
		const off = "off (model suggests URLs)"
		switch scraper, err := tools.NewScraper(o, 0); {
		case err != nil:
			return off, "not usable: " + err.Error()
		case scraper == nil:
			return off, tools.ScraperDirect
		default:
			return off, shownScraper(c, scraper)
		}
	}
	engine, err := tools.NewEngine(o, 0)
	if err != nil {
		return "not usable: " + err.Error(), "none"
	}
	fallbacks, err := tools.NewFallbacks(o, 0)
	if err != nil {
		return "not usable: " + err.Error(), "none"
	}
	search = c.shownEngine(engine)
	for _, e := range fallbacks {
		search += ", then " + c.shownEngine(e)
	}
	scraper, err := tools.NewScraper(o, 0)
	switch {
	case err != nil:
		pages = "not usable: " + err.Error()
	case scraper != nil:
		pages = shownScraper(c, scraper)
	case tools.AllInlineText(o):
		pages = "page text included"
	default:
		pages = "snippets only"
	}
	return search, pages
}

// shownEngine is a search engine for display, with where it answers.
func (c Config) shownEngine(e tools.Searcher) string {
	switch name := e.Name(); {
	case name == tools.EngineDegoog:
		if _, pub := e.(*tools.DegoogPool); pub || strings.EqualFold(strings.TrimSpace(c.DegoogURL), "auto") {
			return "degoog (public instances)"
		}
		return "degoog (" + host(c.DegoogURL) + ")"
	case name == tools.EngineOpenSERP:
		return "openserp (" + host(c.OpenSERPURL) + ")"
	case name != tools.EngineSearXNG:
		return name
	case strings.EqualFold(c.SearXNGURL, "auto"):
		return "searxng (public instances)"
	}
	return "searxng (" + hosts(c.SearXNGURL) + ")"
}

// shownScraper is the scraper for display: Firecrawl, which runs anywhere,
// with its address.
func shownScraper(c Config, s tools.Scraper) string {
	if s.Name() == tools.ScraperFirecrawl {
		return "firecrawl (" + host(c.FirecrawlURL) + ")"
	}
	return s.Name()
}

// host is the address's host for display, never its userinfo.
func host(raw string) string {
	return cmp.Or(tools.DomainOf(strings.TrimSpace(raw)), "[unset]")
}

func hosts(list string) string {
	var out []string
	for u := range strings.SplitSeq(list, ",") {
		if strings.TrimSpace(u) != "" {
			out = append(out, host(u))
		}
	}
	return strings.Join(out, ", ")
}

// Search sources, as SearchSource names them: where a run's searches go,
// read from the configuration alone.
const (
	SearchOff          = "off"
	SearchPublic       = "public_searxng"
	SearchPublicDegoog = "public_degoog"
	SearchConfigured   = "configured_searxng"
	SearchDegoog       = "configured_degoog"
	SearchOpenSERP     = "configured_openserp"
	SearchHosted       = "hosted"
	SearchInvalid      = "invalid"
)

// SearchSource is where a run's searches go, from the configuration alone,
// for a program deciding what to offer (the Pi extension's local-search
// offer): it spends no request, where doctor's query against public
// instances took up to its whole 40s. A configured SearXNG, degoog or
// OpenSERP may be on this machine or another, so whether it answers is doctor's to say. A setting
// the engine refuses (an unknown engine, a hosted one with no key) is
// invalid, not a SearXNG to set up. With fallbacks it is the first engine's.
func (c Config) SearchSource() string {
	if !c.SearchEnabled() {
		return SearchOff
	}
	engine, err := tools.NewEngine(c.SearchOptions(), 0)
	_, fallbackErr := tools.NewFallbacks(c.SearchOptions(), 0)
	switch {
	case err != nil || fallbackErr != nil:
		return SearchInvalid
	case engine.Name() == tools.EngineDegoog:
		if strings.EqualFold(strings.TrimSpace(c.DegoogURL), "auto") {
			return SearchPublicDegoog
		}
		return SearchDegoog
	case engine.Name() == tools.EngineOpenSERP:
		return SearchOpenSERP
	case engine.Name() != tools.EngineSearXNG:
		return SearchHosted
	case strings.EqualFold(strings.TrimSpace(c.SearXNGURL), "auto"):
		return SearchPublic
	}
	return SearchConfigured
}
