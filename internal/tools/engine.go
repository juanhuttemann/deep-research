package tools

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Engine and scraper names, as the search_engine and scraper settings spell
// them.
const (
	EngineSearXNG    = "searxng"
	EngineExa        = "exa"
	EngineTavily     = "tavily"
	EngineBrave      = "brave"
	EngineDegoog     = "degoog"
	EngineOpenSERP   = "openserp"
	ScraperFirecrawl = "firecrawl"
	ScraperNone      = "none"
	ScraperDirect    = "direct"
)

// Options selects the search engine and the scraper, and carries what each
// needs to reach its service.
type Options struct {
	// Engine is searxng (the default when empty), degoog, openserp, exa, tavily or brave.
	Engine string
	// Fallback is the engines to ask, in order and separated by commas, when
	// Engine fails (see engineChain); empty uses the built-in public degoog
	// fallback behind public SearXNG ("auto") unless FallbackOff is set.
	Fallback    string
	FallbackOff bool
	SearXNGURL  string
	// SearXNGUnset is set when SearXNGURL is only the default: searxng as a
	// fallback then has no address to go to.
	SearXNGUnset bool
	DegoogURL    string
	// DegoogAPIKey is for a degoog that protects its search routes; most
	// need none.
	DegoogAPIKey string
	OpenSERPURL  string
	// OpenSERPEngines is the order an OpenSERP asks its engines in, separated
	// by commas; empty means DefaultOpenSERPEngines.
	OpenSERPEngines string
	// Scraper is direct, firecrawl, exa, tavily or none. Empty means Firecrawl when
	// FirecrawlURL is set, else direct HTML extraction.
	Scraper         string
	FirecrawlURL    string
	FirecrawlAPIKey string
	ExaAPIKey       string
	TavilyAPIKey    string
	BraveAPIKey     string
	// LiteParsePath is the lit command that reads PDFs, for the built-in
	// reader and ahead of any other scraper (see SearchTools.PDFs); "" leaves
	// them to the scraper. Zero max pages and timeout mean the LiteParse
	// defaults.
	LiteParsePath     string
	LiteParseMaxPages int
	LiteParseTimeout  time.Duration
	// BrowserPath is a Chromium-family browser the built-in reader renders
	// a page with when its HTML holds no text (see Browser); "" never looks
	// for one.
	BrowserPath string
	// RespectRobots has the built-in reader keep to each site's robots.txt.
	RespectRobots bool
	// UnpaywallEmail is sent to Unpaywall with each lookup, as it requires;
	// "" leaves Unpaywall out.
	UnpaywallEmail string
	// Env is the environment lit runs in, and whose proxies and trusted
	// certificates the search and page clients use; nil for this process's.
	Env *Env
}

// ErrSearchConfig marks a search setting that cannot work as written: an
// unknown engine or scraper, or one chosen without what it needs. It is the
// reader's search setting to fix, not the model's key.
var ErrSearchConfig = errors.New("search setting")

// errNoKey marks a hosted service chosen without its key. Exa, Tavily and
// Brave refuse every request then, so it is said before any is made.
var errNoKey = errors.New("no API key")

// NewEngine builds the configured search engine. timeout bounds one SearXNG
// request; degoog, which waits for its slowest engine, OpenSERP and the hosted
// engines use their own.
func NewEngine(o Options, timeout time.Duration) (Searcher, error) {
	return newEngine(o, "search_engine", strings.ToLower(strings.TrimSpace(o.Engine)), timeout)
}

// newEngine is the engine called name, which setting names.
func newEngine(o Options, setting, name string, timeout time.Duration) (Searcher, error) {
	switch name {
	case "", EngineSearXNG:
		if err := checkSearXNGURLs(o); err != nil {
			return nil, err
		}
		c := NewSearXNGClient(o.SearXNGURL, timeout)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineDegoog:
		if strings.EqualFold(strings.TrimSpace(o.DegoogURL), "auto") {
			c := NewPublicDegoogClient(timeout)
			c.HTTPClient.Transport = Transport(o.Env)
			return c, nil
		}
		if err := cmp.Or(checkOneURL(setting, EngineDegoog, "degoog_url", o.DegoogURL), checkBaseURL(o, "degoog_url", o.DegoogURL)); err != nil {
			return nil, err
		}
		c := NewDegoogClient(o.DegoogURL, o.DegoogAPIKey, 0)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineOpenSERP:
		if err := cmp.Or(checkOneURL(setting, EngineOpenSERP, "openserp_url", o.OpenSERPURL), checkBaseURL(o, "openserp_url", o.OpenSERPURL)); err != nil {
			return nil, err
		}
		c := NewOpenSERPClient(o.OpenSERPURL, o.OpenSERPEngines, 0)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineExa:
		if o.ExaAPIKey == "" {
			return nil, fmt.Errorf("%w: %s exa: %w: set EXA_API_KEY", ErrSearchConfig, setting, errNoKey)
		}
		c := NewExaClient(ExaURL, o.ExaAPIKey, 0)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineTavily:
		if o.TavilyAPIKey == "" {
			return nil, fmt.Errorf("%w: %s tavily: %w: set TAVILY_API_KEY", ErrSearchConfig, setting, errNoKey)
		}
		c := NewTavilyClient(TavilyURL, o.TavilyAPIKey, 0)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineBrave:
		if o.BraveAPIKey == "" {
			return nil, fmt.Errorf("%w: %s brave: %w: set BRAVE_API_KEY", ErrSearchConfig, setting, errNoKey)
		}
		c := NewBraveClient(BraveURL, o.BraveAPIKey, 0)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	default:
		return nil, fmt.Errorf("%w: %s: unknown %q (want searxng, degoog, openserp, exa, tavily, brave or off)", ErrSearchConfig, setting, name)
	}
}

// checkOneURL refuses an address the self-hosted engine cannot be asked at.
// It is not quoted: a URL can carry a password. key is its setting, whose
// variable is the same name in capitals.
func checkOneURL(setting, engine, key, raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("%w: %s %s: set %s", ErrSearchConfig, setting, engine, strings.ToUpper(key))
	}
	if !httpAddress(raw) || strings.Contains(raw, ",") {
		return fmt.Errorf("%w: %s: want one http:// or https:// address", ErrSearchConfig, key)
	}
	return nil
}

// httpAddress reports whether raw is a URL a request can go to.
func httpAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}

// NewScraper builds the configured scraper, or nil for none.
func NewScraper(o Options, timeout time.Duration) (Scraper, error) {
	name := strings.ToLower(strings.TrimSpace(o.Scraper))
	if name == "" && strings.TrimSpace(o.FirecrawlURL) == "" && AllInlineText(o) {
		return nil, nil
	}
	if name == "" {
		name = ScraperDirect
		if strings.TrimSpace(o.FirecrawlURL) != "" {
			name = ScraperFirecrawl
		}
	}
	switch name {
	case ScraperDirect:
		return newDirect(o, timeout), nil
	case ScraperNone, "off":
		return nil, nil
	case ScraperFirecrawl:
		if strings.TrimSpace(o.FirecrawlURL) == "" {
			return nil, fmt.Errorf("%w: scraper firecrawl: set FIRECRAWL_URL", ErrSearchConfig)
		}
		fc := NewFirecrawlClient(o.FirecrawlURL, timeout)
		fc.APIKey = o.FirecrawlAPIKey
		fc.HTTPClient.Transport = Transport(o.Env)
		return fc, nil
	case EngineExa:
		if o.ExaAPIKey == "" {
			return nil, fmt.Errorf("%w: scraper exa: %w: set EXA_API_KEY", ErrSearchConfig, errNoKey)
		}
		c := NewExaClient(ExaURL, o.ExaAPIKey, timeout)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineTavily:
		if o.TavilyAPIKey == "" {
			return nil, fmt.Errorf("%w: scraper tavily: %w: set TAVILY_API_KEY", ErrSearchConfig, errNoKey)
		}
		c := NewTavilyClient(TavilyURL, o.TavilyAPIKey, timeout)
		c.HTTPClient.Transport = Transport(o.Env)
		return c, nil
	case EngineBrave, EngineDegoog, EngineOpenSERP:
		// They answer with snippets and read no page.
		who := map[string]string{EngineBrave: "Brave", EngineDegoog: "degoog", EngineOpenSERP: "OpenSERP"}[name]
		return nil, fmt.Errorf("%w: scraper %s: %s searches but reads no pages (want direct, firecrawl, exa, tavily or none)", ErrSearchConfig, name, who)
	default:
		return nil, fmt.Errorf("%w: scraper: unknown %q (want direct, firecrawl, exa, tavily or none)", ErrSearchConfig, name)
	}
}

// InlineText reports whether the engine returns each result's page text with
// the search, which leaves a scraper nothing to do but cover a result that
// came back without it.
func InlineText(engine string) bool {
	e := strings.ToLower(strings.TrimSpace(engine))
	return e == EngineExa || e == EngineTavily
}

// Hosted reports whether the engine is a paid third-party API: every query
// goes to it, and each one answered spends its credit. Brave is one without the page text.
func Hosted(engine string) bool {
	e := strings.ToLower(strings.TrimSpace(engine))
	return InlineText(e) || e == EngineBrave
}

// NewSearchToolsFrom builds SearchTools from o. SearXNG.URL is one instance,
// a comma-separated list, or "auto" (see NewSearXNGClient). With no scraper
// every result without a Body keeps its search snippet and is labelled
// snippet-only, which is still real search.
func NewSearchToolsFrom(o Options, timeout time.Duration) (*SearchTools, error) {
	engine, err := NewEngine(o, timeout)
	if err != nil {
		return nil, err
	}
	scraper, err := NewScraper(o, scrapeWait)
	if err != nil {
		return nil, err
	}
	fallbacks, err := NewFallbacks(o, timeout)
	if err != nil {
		return nil, err
	}
	return &SearchTools{env: o.Env, Papers: NewPapers(o.Env, o.UnpaywallEmail), OwnEngine: OwnEngine(o), Engine: engine, chain: newEngineChain(engine, fallbacks), Scraper: scraper, Named: namedDirect(o, scraper), Direct: revisitDirect(o), PDFs: pdfDirect(o, scraper), MaxURLsPerQuery: 3, ScrapeParallelism: 4}, nil
}

// OwnEngine reports whether o's search engine is one at an address the user
// gave, rather than a public pool or a hosted service.
func OwnEngine(o Options) bool {
	own := func(address string) bool { return !strings.EqualFold(strings.TrimSpace(address), "auto") }
	switch strings.ToLower(strings.TrimSpace(o.Engine)) {
	case "", EngineSearXNG:
		return own(o.SearXNGURL)
	case EngineDegoog:
		return own(o.DegoogURL)
	case EngineOpenSERP:
		return true
	}
	return false
}

// NewReader builds the tools that fetch the URLs a model suggests with web
// search off: the scraper, or with none the built-in reader (see Read). It
// has no Engine; only Read is called on it.
func NewReader(o Options) (*SearchTools, error) {
	scraper, err := NewScraper(o, scrapeWait)
	if err != nil {
		return nil, err
	}
	return &SearchTools{env: o.Env, Scraper: scraper, Named: namedDirect(o, scraper), Direct: revisitDirect(o), PDFs: pdfDirect(o, scraper), MaxURLsPerQuery: 3, ScrapeParallelism: 4}, nil
}

// newDirect is the built-in reader: HTML/plain text plus PDF extraction
// (LiteParse when o names it, else the built-in pure-Go parser).
func newDirect(o Options, timeout time.Duration) *DirectClient {
	c := directClientIn(o.Env, timeout)
	c.Docs = NewLiteParse(o)
	c.BuiltinPDF = DefaultDirectPDF()
	c.Browser = NewBrowser(o)
	c.RespectRobots = o.RespectRobots
	return c
}

// customDirect reports options that change what the built-in reader does
// beyond its defaults (LiteParse, a browser, robots.txt), so SearchTools must be handed
// a reader made from them rather than make a default one.
func customDirect(o Options) bool {
	return NewLiteParse(o) != nil || NewBrowser(o) != nil || o.RespectRobots
}

// namedDirect is the built-in reader for the URLs a model names when there
// is no scraper, made here only when customDirect says so: nil leaves
// SearchTools to make its built-in PDF-capable reader on first use.
func namedDirect(o Options, scraper Scraper) Scraper {
	if scraper != nil || !customDirect(o) {
		return nil
	}
	return newDirect(o, 0)
}

// revisitDirect is the built-in reader for --revisit when customDirect
// says so: nil leaves SearchTools.directReader to build its pure-Go
// PDF-capable client on first use. Its PDF reads are tagged liteparse or
// direct-pdf/1, never DirectReader, so HTML revisit diffing stays untouched.
func revisitDirect(o Options) *DirectClient {
	if !customDirect(o) {
		return nil
	}
	return newDirect(o, 0)
}

// pdfDirect is what reads PDFs with LiteParse ahead of an external scraper,
// or nil when there is none to come before (the built-in reader runs lit
// itself, and with no scraper no page is read) or no lit command. It has no
// browser: a page that turns out to be HTML is the scraper's to read.
func pdfDirect(o Options, scraper Scraper) *DirectClient {
	docs := NewLiteParse(o)
	if _, direct := scraper.(*DirectClient); scraper == nil || direct || docs == nil {
		return nil
	}
	c := directClientIn(o.Env, 0)
	c.Docs, c.RespectRobots = docs, o.RespectRobots
	return c
}
