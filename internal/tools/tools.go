package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// FirecrawlClient wraps the Firecrawl API for webpage scraping
type FirecrawlClient struct {
	BaseURL    string
	HTTPClient *http.Client
	// APIKey authenticates against hosted Firecrawl, which rejects an
	// unauthenticated scrape with 401. A self-hosted instance needs no key, so
	// an empty value sends no Authorization header at all.
	APIKey       string
	ContentLimit int
}

// scrapeTimeout is how long Firecrawl is given for one page, said in each
// request so that it gives up first and says so. Not 30 s: Firecrawl's
// default proxy mode reads exactly 30000 as "unset" and raises it to two
// minutes. 60 s is what it allows a page when told nothing.
const scrapeTimeout = 60 * time.Second

// scrapeWait bounds one scrape request from this side, for a Firecrawl that
// accepts the connection and never answers. A run's scraper used to get the
// model-call timeout instead, two minutes by default and more when raised
// for a slow model, and held each stalled scrape that long.
const scrapeWait = scrapeTimeout + 10*time.Second

// Name is "firecrawl".
func (c *FirecrawlClient) Name() string { return ScraperFirecrawl }

// NewFirecrawlClient creates a new Firecrawl client
func NewFirecrawlClient(baseURL string, timeout time.Duration) *FirecrawlClient {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &FirecrawlClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		HTTPClient: &http.Client{Timeout: timeout},
		// Generous, because the prompts no longer take a page's opening: they
		// take the passages that match the query (see ExcerptFor), and the answer
		// to a query sits anywhere in the page. At 5000 bytes a documentation
		// page was cut before its first section.
		ContentLimit: 40000,
	}
}

// ScrapedContent is the result of scraping a URL
type ScrapedContent struct {
	URL     string
	Title   string
	Content string
	// FinalURL is where the reader's redirects ended, when it knows: the
	// page the text came from. "" for a reader that does not say.
	FinalURL string
	// Reader names what produced Content (see the Reader* names): two
	// readings compare only when the same versioned reader made both.
	Reader string
	// Links are the pages the text links to (see PageLink). They travel
	// beside Content, which holds no link targets from the built-in reader.
	Links []PageLink
	// ImageLinks holds bounded Commons file-page URLs linked from the page,
	// retained separately from Links so image URLs stay out of follow-up reads.
	ImageLinks []string
	// DOI is the page's own as its metadata gives it, "" for a page that names
	// none and for a reader that does not say.
	DOI string
	// PageDates are read from an HTML page's metadata by the built-in reader
	// and the browser; the other readers leave them empty.
	PageDates
	// fromData marks a built-in reading taken from the page's data because
	// its markup held no text (see readPageData). A rendering scraper sees
	// the page a browser shows, so a read that can use one prefers it.
	fromData bool
}

// Readers, as a finding and the run's .json name them. Only the built-in
// reader's are versioned (DirectReader), and only its readings are ever
// compared: a hosted service can change what it extracts at any time.
const (
	ReaderFirecrawl     = "firecrawl"
	ReaderExaSearch     = "exa/search"
	ReaderExaContents   = "exa/contents"
	ReaderTavilySearch  = "tavily/search"
	ReaderTavilyExtract = "tavily/extract"
)

// DirectReaderVersion numbers the built-in reader's output rules: how it
// picks, prunes and converts a page, cleans the text, handles UTF-8 and
// cuts at the cap. Two readings of a page compare only at the same
// version, so any change to the bytes it returns for a page (its code, or
// the converter it depends on) bumps it, with a new golden set beside the
// old (TestDirectReaderOutputIsPinned).
const DirectReaderVersion = 3

// DirectReader is the built-in reader's name at its version.
func DirectReader() string { return ScraperDirect + "/" + strconv.Itoa(DirectReaderVersion) }

// IsDirectReader reports a reader name of the built-in reader, at any
// version.
func IsDirectReader(reader string) bool { return strings.HasPrefix(reader, ScraperDirect+"/") }

// errBlockedTarget marks a URL the scraper is not allowed to fetch.
var errBlockedTarget = errors.New("blocked scrape target")

// errEmptyScrape marks a scrape that succeeded but returned no text.
var errEmptyScrape = errors.New("scrape returned no content")

// errNoScraper marks a search run with no scrape service configured: the
// search snippet is all there is, and the source is labelled that way.
var errNoScraper = errors.New("no scrape service configured")

// errPageChallenge marks a bot check served in place of the page. Its code
// is "challenge", not "scrape_failed": a site that challenges one page
// challenges every page, and asking it again wastes the fetch (Refused).
var errPageChallenge = errors.New("page challenge")

// errUnsupportedContentType marks a response whose media type the built-in
// reader does not parse (neither HTML, plain text nor a supported PDF).
var errUnsupportedContentType = errors.New("unsupported content type")

// freshScrapeKey marks a scrape that must bypass any scraper cache (--revisit).
type freshScrapeKey struct{}

// withFreshScrape asks a hosted scraper called under ctx to fetch live rather
// than serving a cached copy.
func withFreshScrape(ctx context.Context) context.Context {
	return context.WithValue(ctx, freshScrapeKey{}, true)
}

func freshScrape(ctx context.Context) bool {
	v, _ := ctx.Value(freshScrapeKey{}).(bool)
	return v
}

// checkScrapeTarget vets a URL before it is handed to Firecrawl.
//
// The URLs come from search results — and, in LLM-search mode, from a model —
// so they are attacker-influenceable input to a server-side fetcher. A
// self-hosted Firecrawl sits inside the network that runs it, which makes an
// unfiltered scrape a way to reach anything that instance can reach: cloud
// metadata endpoints, admin ports on the loopback interface, hosts on the LAN.
// Only http(s) to a public address is scraped.
//
// Names are not resolved here. A resolution decided in this function is not
// the one the scraper's own DNS lookup will make, so it would buy a check the
// fetch can still slip (DNS rebinding) at the cost of a lookup per URL. This
// blocks the literal forms that reach a private address with no DNS at all,
// and the trust boundary is documented in the README for the rest.
func checkScrapeTarget(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("%w: unparseable url", errBlockedTarget)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q", errBlockedTarget, u.Scheme)
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("%w: no host", errBlockedTarget)
	}
	if blockedHosts[host] || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("%w: host %q", errBlockedTarget, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || inReserved(ip) {
			return fmt.Errorf("%w: address %s", errBlockedTarget, ip)
		}
		return nil
	}
	// A single-label host is never a page on the public web. It is either an
	// intranet name the fetcher can resolve and a search engine cannot
	// ("jenkins", "gitlab"), or an integer-encoded address — http://2130706433/
	// and http://0x7f000001/ both reach 127.0.0.1 without parsing as an IP.
	if !strings.Contains(host, ".") {
		return fmt.Errorf("%w: host %q is not a public name", errBlockedTarget, host)
	}
	// The short and octal dotted forms do not parse as an IP either, yet the
	// fetcher reads them as one: http://127.1/, http://10.1/ and
	// http://0177.0.0.1/ all reach a private address. A URL parser takes a
	// host as IPv4 whenever its last label is a number, and no real TLD is.
	if numericLabel(host[strings.LastIndex(host, ".")+1:]) {
		return fmt.Errorf("%w: host %q is a numeric address", errBlockedTarget, host)
	}
	// Anything else is a name, left to the scraper's own resolver.
	return nil
}

// reservedNets are ranges IsPrivate leaves out that are still no public
// address: shared address space (100.64.0.0/10, carrier NAT and Tailscale,
// where a tailnet's machines sit), IETF protocol assignments, benchmarking,
// and the reserved class E. A model-supplied http://100.x.y.z/ was scraped.
var reservedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// inReserved reports whether ip is in one of reservedNets.
func inReserved(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	return slices.ContainsFunc(reservedNets, func(p netip.Prefix) bool { return p.Contains(a) })
}

// numericLabel reports whether a host label is a number as a URL parser reads
// one: decimal, octal with a leading 0, or hex with a leading 0x.
func numericLabel(s string) bool {
	digits := "0123456789"
	if hex, ok := strings.CutPrefix(s, "0x"); ok {
		s, digits = hex, "0123456789abcdef"
	}
	return strings.Trim(s, digits) == ""
}

// blockedHosts are the names that reach the fetcher's own host or the cloud
// metadata service without a public DNS answer.
var blockedHosts = map[string]bool{
	"localhost":                true,
	"metadata":                 true,
	"metadata.google.internal": true,
}

// ScrapeURL fetches and extracts content from a URL via Firecrawl.
// Firecrawl v2 exposes scrape as a POST endpoint.
func (c *FirecrawlClient) ScrapeURL(ctx context.Context, fetchURL string) (*ScrapedContent, error) {
	if err := checkScrapeTarget(fetchURL); err != nil {
		return nil, err
	}
	call, hosted := PaidCall{Service: ScraperFirecrawl, Page: true}, hostedFirecrawl(c.BaseURL)
	if hosted {
		if err := admitPaid(ctx, call); err != nil {
			return nil, err
		}
	}
	payload := map[string]any{
		"url":     fetchURL,
		"formats": []string{"markdown"},
		"timeout": scrapeTimeout.Milliseconds(),
	}
	if freshScrape(ctx) {
		// Bypass Firecrawl's cache and do not store a live revisit capture back
		// into the shared cache.
		payload["maxAge"] = 0
		payload["storeInCache"] = false
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", c.BaseURL+"/v2/scrape", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create scrape request: %w", requestError(c.BaseURL, ServiceAddress(c.BaseURL), err))
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(c.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("scrape request failed: %w", requestError(c.BaseURL, ServiceAddress(c.BaseURL), err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("scrape failed: %w", &httpError{Code: resp.StatusCode, Body: withoutSecrets(c.BaseURL, string(b)), Service: true})
	}

	// Firecrawl v2 reports the page title under data.metadata.title; older
	// responses put it at data.title. Both are read so neither shape loses it.
	var data struct {
		Success bool `json:"success"`
		Data    struct {
			Markdown string `json:"markdown"`
			Title    string `json:"title"`
			Metadata struct {
				Title      string `json:"title"`
				URL        string `json:"url"`
				SourceURL  string `json:"sourceURL"`
				StatusCode int    `json:"statusCode"`
				Error      string `json:"error"`
				pageDOI
			} `json:"metadata"`
		} `json:"data"`
	}

	if err := json.NewDecoder(cappedJSON(resp.Body, maxJSONString, 2*1024*1024)).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode scrape response: %w", err)
	}

	if !data.Success {
		return nil, fmt.Errorf("scrape failed for %s", fetchURL)
	}
	if hosted && firecrawlCharged(data.Data.Metadata.StatusCode) {
		paidDone(ctx, call)
	}
	// The API call can succeed while the target page returns an error.
	// Preserve the target status so callers fall back to a search snippet
	// instead of counting a 404/error page as successfully fetched evidence.
	if status := data.Data.Metadata.StatusCode; status >= http.StatusBadRequest {
		return nil, fmt.Errorf("target page failed: %w", &httpError{Code: status, Body: data.Data.Metadata.Error})
	}

	title := data.Data.Title
	if title == "" {
		title = data.Data.Metadata.Title
	}

	return &ScrapedContent{
		URL:      fetchURL,
		FinalURL: cmp.Or(strings.TrimSpace(data.Data.Metadata.URL), strings.TrimSpace(data.Data.Metadata.SourceURL)),
		Title:    title,
		Content:  truncateUTF8(data.Data.Markdown, c.ContentLimit),
		Reader:   ReaderFirecrawl,
		DOI:      data.Data.Metadata.doi(),
	}, nil
}

// truncateUTF8 caps s at limit bytes without splitting a rune. The cap is a
// byte offset into a UTF-8 string, so slicing it directly turned any
// multi-byte rune straddling the boundary into invalid UTF-8, which then
// reached the report and the exports as U+FFFD.
func truncateUTF8(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// SearchResult is one result a search engine returned.
type SearchResult struct {
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Content string  `json:"content"`
	Engine  string  `json:"engine"`
	Score   float64 `json:"score"`
	// Body is the page's full text when the engine returned it with the
	// result (Exa, Tavily). A result that has it is not scraped: the text is
	// already here, and a second fetch would cost another request per page.
	Body string `json:"-"`
	// instance is the SearXNG instance that answered, so a result set that
	// is all noise can be traced to it and the instance rested.
	instance string
	// other is the page's result under the other of http and https when the
	// results held both (see dedupeResults): the page is ranked by the
	// better of the two and read at the other's URL when its own fails.
	other *SearchResult
	// paper is set for an academic paper in a search that looks for them
	// (see WithPapers); nil for any other page.
	paper *paperHit
}

// Searcher is a web search engine: SearXNG, degoog, OpenSERP, Exa, Tavily or Brave.
type Searcher interface {
	Search(ctx context.Context, query string) ([]SearchResult, error)
	// Name is the engine as search_engine spells it.
	Name() string
}

// Scraper fetches one page's text: Firecrawl, Exa or Tavily.
type Scraper interface {
	ScrapeURL(ctx context.Context, url string) (*ScrapedContent, error)
	// Name is the scraper as the scraper setting spells it.
	Name() string
}

// SearchTools provides real web search and webpage scraping capabilities.
type SearchTools struct {
	Engine Searcher
	// chain is Engine and what search_fallback names, nil without a fallback.
	chain *engineChain
	// OnSwitch receives each switch between the engines of chain made by a
	// search before the research (saySwitch); nil logs it like any other line.
	OnSwitch func(string)
	// Meter counts the run's requests to paid services; nil counts none.
	Meter PaidMeter
	// Scraper is nil when none is configured, and every result without a Body
	// then keeps its search snippet.
	Scraper         Scraper
	MaxURLsPerQuery int
	// ScrapeParallelism bounds how many pages are scraped concurrently within
	// a single search. Zero or less means sequential.
	ScrapeParallelism int
	// Limiter, when set, is the run's limit on queries to the engine at
	// once, lowered by its 429s. Page reads are not under it: they go to
	// many sites, none of which is the engine.
	Limiter *limit.Limiter
	// logf, when set, receives a line per search: what it returned and from
	// where. Each page's outcome is the run's to report, on its SourceSignal;
	// a line here too showed every page twice.
	logf func(string)
	// Skip, when set, names pages the run already has in full. They are not
	// fetched again and take no slot of the budget: a page another search
	// already read cost a second download and left this search one new page
	// short.
	Skip func(url string) bool
	// Domains, when set, is the source list: every search is scoped to these
	// sites and anything the engine returns from elsewhere is dropped. It is
	// set before the run's searches start and not changed during them.
	Domains []string

	// Papers finds and reads academic papers for the searches made
	// WithPapers. Nil is a run without them.
	Papers *Papers
	// OwnEngine is set when the search engine is one the user runs: its
	// queries go to no public index unless the run asks for papers outright.
	OwnEngine bool

	// queries are the engine's answers to this run's searches (engineSearch).
	queries queryCache

	// env is Options.Env, for the readers made on first use.
	env *Env

	// flights are the scrapes in progress, by canonical URL (see
	// scrapeShared).
	flightsMu sync.Mutex
	flights   map[string]*flight

	// Named fetches the URLs a model suggested when Scraper is nil: they have no
	// snippet to keep, so with scraper none every one was dropped, and a run
	// whose search failed ended as if nothing had been tried. Nil means the
	// built-in reader, made on first use (namedReader).
	Named     Scraper
	namedOnce sync.Once
	// Direct reads every revisit (see revisitRead). Nil means one made on
	// first use.
	Direct     *DirectClient
	directOnce sync.Once
	// PDFs, when set, downloads a page whose URL names a PDF and reads it
	// with LiteParse before Scraper is asked for it (see litPDF).
	PDFs *DirectClient

	// litDown has the run say once that lit did not start (noteLitDown).
	litDown sync.Once
}

// directReader is the primary reader of a revisit: it fetches HTML, plain
// text, and PDFs (with LiteParse when configured and able to start, else the
// built-in pure-Go parser) directly under dial-time SSRF and hop-by-hop redirect checks.
func (s *SearchTools) directReader() *DirectClient {
	s.directOnce.Do(func() {
		if s.Direct == nil {
			s.Direct = newBuiltinReader(s.env)
		}
	})
	return s.Direct
}

// newBuiltinReader is the built-in reader with nothing configured: HTML, plain
// text, and PDFs in pure Go.
func newBuiltinReader(env *Env) *DirectClient {
	c := directClientIn(env, 0)
	c.BuiltinPDF = DefaultDirectPDF()
	return c
}

// NewDirectReader is newBuiltinReader for a caller that has settings of its own
// to give it.
func NewDirectReader() *DirectClient { return newBuiltinReader(nil) }

// namedReader is what reads a page a model named.
func (s *SearchTools) namedReader() Scraper {
	if s.Scraper != nil {
		return s.Scraper
	}
	s.namedOnce.Do(func() {
		if s.Named == nil {
			s.Named = newBuiltinReader(s.env)
		}
	})
	return s.Named
}

// flight is one scrape in progress that other searches can wait on.
type flight struct {
	done chan struct{}
	page *ScrapedContent
	err  error
	// waiters counts the searches that joined the scrape, under flightsMu:
	// the tests wait on it, where a sleep raced a slow runner.
	waiters int
	// retry is the scrape made again for those who waited on this one when
	// its own search stopped it (scrapeShared), under flightsMu.
	retry *flight
}

// SetLogger wires the progress logger so each sub-step reports the source
// (where) and the query or URL (what).
func (s *SearchTools) SetLogger(logf func(string)) {
	s.logf = logf
}

func (s *SearchTools) log(msg string) {
	if s.logf != nil {
		s.logf(msg)
	}
}

// searchLogKey carries the function WithSearchLog gives a search.
type searchLogKey struct{}

// WithSearchLog has the searches made under ctx report their lines (what the
// engine returned and from where) to logf instead of the tools' logger. The
// tools' logger is shared by every sub-agent, so its lines named no topic, and
// a caller that groups the run's lines by topic could not place them.
func WithSearchLog(ctx context.Context, logf func(string)) context.Context {
	return context.WithValue(ctx, searchLogKey{}, logf)
}

// LogIn reports msg among the lines of the search running under ctx (see
// WithSearchLog), so a caller's line about a search sits with the search's
// own under its topic: logged to the run, it was printed below every topic.
func (s *SearchTools) LogIn(ctx context.Context, msg string) { s.logIn(ctx, msg) }

// scrapeLog has the reads made under ctx report to the tools' logger when
// the search gave them no log of its own, so a reader's line (a browser
// that would not start) reaches the run either way.
func (s *SearchTools) scrapeLog(ctx context.Context) context.Context {
	if s.logf == nil {
		return ctx
	}
	if logf, ok := ctx.Value(searchLogKey{}).(func(string)); ok && logf != nil {
		return ctx
	}
	return WithSearchLog(ctx, s.logf)
}

// litDownKey carries the function told that lit did not start and that the
// built-in parser reads the PDF.
type litDownKey struct{}

// withLitNotice has the built-in reader's reads under ctx tell this run when
// lit did not start. A run holds several built-in readers, so the notice is
// kept to one here and not in them.
func (s *SearchTools) withLitNotice(ctx context.Context) context.Context {
	return context.WithValue(ctx, litDownKey{}, func(err *litStartError) { s.noteLitDown(ctx, err, "the built-in reader") })
}

func reportLitDown(ctx context.Context, err *litStartError) {
	if report, ok := ctx.Value(litDownKey{}).(func(*litStartError)); ok {
		report(err)
	}
}

// noteLitDown logs, once per run, that lit did not start and what reads PDFs
// in its place: every PDF of the run meets the same failure. The domain check
// says nothing and leaves the notice to the run's own reads: it comes before
// the run's log, and under the live UI or --jsonl its lines go nowhere, so the
// one notice was spent where nobody saw it.
func (s *SearchTools) noteLitDown(ctx context.Context, err *litStartError, reader string) {
	if ctx.Value(domainCheckKey{}) != nil {
		return
	}
	s.litDown.Do(func() {
		s.logIn(ctx, fmt.Sprintf("  liteparse did not start (%v); PDFs read with %s", err.reason, reader))
	})
}

// logIn reports msg for the search running under ctx.
func (s *SearchTools) logIn(ctx context.Context, msg string) {
	if logf, ok := ctx.Value(searchLogKey{}).(func(string)); ok && logf != nil {
		logf(msg)
		return
	}
	s.log(msg)
}

// httpError is a non-2xx response from a service. The status travels on the
// error itself rather than inside its message: re-mining a code out of the
// text classified a 403 whose body happened to contain "404" as a 404, and any
// message carrying a bare "404" (a URL ending in /404-page, say) panicked the
// scrape goroutine and took the run down with it.
type httpError struct {
	Code int
	Body string
	// Keyed is set for a service that takes an API key (Exa, Tavily, Brave, degoog). Only
	// there is a 401 a key to fix or a 402 credit to buy: a public SearXNG
	// instance behind basic auth answers 401 too, and has no key of yours.
	Keyed bool
	// Service is set when the status is the scraping service's own answer
	// (Firecrawl, Exa, Tavily), not the page's: a Firecrawl key rejected
	// with 401 is no word on the page, and taken for one it named an
	// unrelated site as refusing readers (Refused) or a page as gone.
	Service bool
	// OwnSearXNG is set when one of the reader's own SearXNG addresses gave
	// the status: a 404 there is an address to fix (notFoundSearXNG).
	OwnSearXNG bool
}

func (e *httpError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("status %d", e.Code)
	}
	return fmt.Sprintf("status %d: %s", e.Code, e.Body)
}

// scrapeCode extracts a short status token from a scrape error: the HTTP
// status when the failure carried one, and otherwise a generic classification.
func scrapeCode(err error) string {
	if err == nil {
		return ""
	}
	// A blocked target never reached the network, so it has no HTTP status and
	// saying "scrape_failed" would read as a page that would not load.
	if errors.Is(err, errBlockedTarget) {
		return "blocked"
	}
	if errors.Is(err, errEmptyScrape) {
		return "empty"
	}
	if errors.Is(err, errOffScope) {
		return CodeOffScope
	}
	if errors.Is(err, errRobots) {
		return CodeRobots
	}
	if errors.Is(err, ErrPaidRefused) {
		return "spending_cap"
	}
	if errors.Is(err, errNoScraper) {
		return "noservice"
	}
	if errors.Is(err, errPageChallenge) {
		return "challenge"
	}
	var he *httpError
	if errors.As(err, &he) {
		if he.Service {
			return "scraper_" + strconv.Itoa(he.Code)
		}
		return strconv.Itoa(he.Code)
	}
	return "scrape_failed"
}

// DomainOf extracts the host of a URL for compact display in logs and for
// grouping citations. It is the one host extractor in the codebase: the agent
// and the UI both call it rather than keeping their own near-copies.
//
// Scheme-less input ("example.com/x") is common in model-supplied URLs, and
// url.Parse files all of it under Path, so that case is trimmed by hand.
//
// A web URL with no host ("http:///x") has no domain, "": trimmed by hand, it
// was shown and cited as a site called "http:".
func DomainOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	u = strings.TrimPrefix(u, "//")
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if s := strings.TrimSpace(u); strings.EqualFold(s, "http:") || strings.EqualFold(s, "https:") {
		return ""
	}
	return u
}

// scrape fetches a page's text, or reports that there is no scraper.
func (s *SearchTools) scrape(ctx context.Context, url string) (*ScrapedContent, error) {
	if s.Scraper == nil {
		return nil, errNoScraper
	}
	if s.PDFs != nil && namesPDF(url) {
		if page, err := s.litPDF(ctx, url); page != nil || err != nil {
			return page, err
		}
	}
	return s.Scraper.ScrapeURL(s.metered(ctx), url)
}

// litPDF is url's text as LiteParse read it, or nil with no error when the
// scraper is to read the page instead: the site refused the download, lit
// could not read the file, or the URL served something other than a PDF. The
// errors it returns are ones asking the scraper cannot help, or must not. A stopped
// search has no time left for it. A redirect off the domain list was seen
// here, where a scraper that reports no final URL would follow it and have
// the other site's text cited as the listed page's. Nor is the scraper sent for
// a file the site's robots.txt disallows.
func (s *SearchTools) litPDF(ctx context.Context, url string) (*ScrapedContent, error) {
	page, err := s.PDFs.ScrapeURL(ctx, url)
	if err == nil && page.Reader == ReaderLiteParse {
		return page, nil
	}
	// The context is asked, not err: the download's own timeout is a
	// deadline error too, and the scraper may still get the file.
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, errOffScope) || errors.Is(err, errRobots) {
		return nil, err
	}
	reportLitSkipped(ctx, err)
	var down *litStartError
	if errors.As(err, &down) {
		s.noteLitDown(ctx, down, s.Scraper.Name())
	}
	return nil, nil
}

// namesPDF reports a URL whose path ends in .pdf. A PDF at any other address
// is left to the scraper: telling it apart would take a request per page.
func namesPDF(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".pdf")
}

// SearchResults is the full result of a search query.
type SearchResults struct {
	Query string
	// Engine is the engine that answered.
	Engine string
	// Backend is Engine where search_fallback gave the run others to ask, ""
	// without one.
	Backend   string
	Findings  []SearchFinding
	URLsFound []string
	// Signals records the source-quality outcome for each attempted fetch,
	// in the same order as Findings. The UI renders these as quality
	// indicators (fetched, degraded, dropped).
	Signals []SourceSignal
	// Skipped are results the engines returned that were judged off-topic and
	// never fetched. They are reported rather than discarded: a run that
	// quietly throws away most of what it found is indistinguishable from one
	// that found little, and the difference matters to whoever reads it.
	Skipped []SkippedSource
	// Known are relevant results that Skip said the run already has. They
	// were not fetched, but this query found them, which the run records.
	Known []SkippedSource
	// EngineErr is the web search's failure when papers were found without it.
	EngineErr error
}

// SkippedSource is a search result rejected before it was fetched.
type SkippedSource struct {
	URL    string  `json:"url"`
	Domain string  `json:"domain"`
	Title  string  `json:"title,omitempty"`
	Score  float64 `json:"score"`
	// Paper is set for a paper, which the run may have under another address.
	Paper *Paper `json:"paper,omitempty"`
}

// skippedSource is r as a result that was not fetched.
func skippedSource(r ScoredResult) SkippedSource {
	out := SkippedSource{URL: r.URL, Domain: DomainOf(r.URL), Title: r.Title, Score: r.Score}
	if r.paper != nil {
		p := r.paper.Paper
		p.Coverage = ""
		out.Paper = &p
	}
	return out
}

// SourceSignal is the quality/availability outcome of fetching a single URL.
type SourceSignal struct {
	URL    string `json:"url"`
	Domain string `json:"domain"`
	// Status is one of: ok (fetched and scraped cleanly), degraded (the scrape
	// failed but the search snippet survives) or dropped (nothing was
	// retrieved at all).
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	// FetchCode is why the read of URL itself failed, where Code can be about
	// another copy of the paper cited there; "" otherwise.
	FetchCode string `json:"fetch_code,omitempty"`
}

// SearchFinding is a verified finding from web search + scraping.
type SearchFinding struct {
	Title      string
	Content    string
	URL        string
	Engine     string
	Confidence string
	// Reader names what produced Content, "" for a search snippet.
	Reader string
	// Links are the fetched page's links, none for a search snippet.
	Links []PageLink
	// ImageLinks holds bounded Commons file-page URLs linked from the page.
	ImageLinks []string
	// Paper is set for an academic paper, with how much of it was read.
	Paper *Paper
	// PageDates are the fetched page's, none for a search snippet.
	PageDates
}

// readable drops the results whose own URL no reader may fetch
// (checkScrapeTarget). It comes before deduplicating and the budget: SearXNG
// was seen returning host-less redirects ("http:///go/v1/<token>"), a new
// token each time, so one page took several of a query's places and was cited
// from its snippet under an address that leads nowhere.
func readable(in []SearchResult) []SearchResult {
	out := make([]SearchResult, 0, len(in))
	for _, r := range in {
		if checkScrapeTarget(r.URL) == nil {
			out = append(out, r)
		}
	}
	return out
}

// dedupeResults keeps the first result for each distinct URL, in search order.
// One found at both http and https keeps the second result beside it, as
// only one of the two addresses may answer. Their words are left apart for
// the ranking: one's title and the other's snippet, scored together, beat
// pages that matched more on their own.
func dedupeResults(in []SearchResult) []SearchResult {
	at := make(map[string]int, len(in))
	out := make([]SearchResult, 0, len(in))
	for _, r := range in {
		key := CanonicalURL(r.URL)
		if key == "" {
			continue
		}
		i, seen := at[key]
		if !seen {
			at[key] = len(out)
			out = append(out, r)
			continue
		}
		if first := &out[i]; first.other == nil && overHTTP(first.URL) != overHTTP(r.URL) {
			first.other = &r
			first.Body = cmp.Or(first.Body, r.Body)
		}
	}
	return out
}

// snippet is the result's own, else the one its page came with at the
// other address.
func (r SearchResult) snippet() string {
	if strings.TrimSpace(r.Content) == "" && r.other != nil {
		return r.other.Content
	}
	return r.Content
}

// overHTTP reports an http address.
func overHTTP(raw string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(raw), "://")
	return ok && strings.EqualFold(scheme, "http")
}

// CanonicalURL is the identity a URL is deduplicated under: scheme and host
// are case-insensitive and a trailing slash, on any path, is not a distinct
// page, so "https://go.dev" and "https://go.dev/", "/doc/x" and "/doc/x/" are
// one source. A site could serve different pages at the two, but they
// practically never do (one redirects to the other), while an engine's
// result and the model's citation of it differ by that slash all the time:
// told apart, the claim citing the page lost its source.
//
// It is exported because the same identity has to hold at two levels: within
// one search, where SearXNG returns a page once per engine, and across the
// run's sub-agents, which all search the same question and are handed the same
// pages back.
//
// A model often writes a URL without its scheme ("go.dev/doc/x"), which
// url.Parse files under Path: kept as written, the page it names had a
// second identity, and a claim citing it lost its source. It is read as
// https, the scheme the pages it names are fetched with nearly always.
//
// http on its default port is read as https too: a site serves one page at
// both, and told apart its two addresses were two sources, analyzed and
// cited twice. With a port of its own an address keeps its scheme, as the
// two would be different servers. The result is an identity only: what is
// fetched and linked is the address as found.
func CanonicalURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "" && u.Host == "" && bareHost(raw) {
		u, err = url.Parse("https://" + strings.TrimPrefix(raw, "//"))
	}
	if err != nil || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	if u.Scheme == "" {
		u.Scheme = "https"
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	// A default port names the same page as no port; trimming the suffix
	// keeps an IPv6 host's brackets.
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	if u.Scheme == "http" && u.Port() == "" {
		u.Scheme = "https"
	}
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

// bareHost reports whether raw, which has no scheme, opens with a host name:
// a dotted first segment with no space in it.
func bareHost(raw string) bool {
	host := strings.TrimPrefix(raw, "//")
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	return strings.Contains(host, ".") && !strings.ContainsAny(host, " \t") && !strings.HasPrefix(host, ".")
}

// Search performs a real web search and enriches each result with the page's
// full text — the body the engine returned with it, or a scrape — so findings
// carry the actual page text (quotable content) rather than just a snippet. The snippet
// is kept as a fallback when scraping a URL fails, so a slow scraper
// never drops an otherwise good result. terms rank the results; see
// rankByRelevance.
func (s *SearchTools) Search(ctx context.Context, query string, terms []string) (*SearchResults, error) {
	// Returned as it is: every caller says "search failed" itself, and the
	// prefix here printed it twice in every error line.
	if _, on := s.paperScope(ctx); on {
		ctx, _ = s.withTerms(ctx, terms)
	}
	papers := s.findPapers(ctx, query, terms)
	searchResults, engine, err := s.engineSearch(ctx, query, s.Domains)
	found := <-papers
	if err != nil && (len(found) == 0 || errors.Is(err, ErrSearchConfig) || ctx.Err() != nil) {
		return nil, err
	}

	// SearXNG fans a query out to several engines, so the same page can come
	// back once per engine. Deduplicating before the budget is applied stops a
	// duplicate from being scraped twice, cited twice, and from consuming a
	// slot a distinct source could have taken.
	// Rank before budgeting. Applying the budget to the engines' own order
	// spent every slot on whatever they ranked first, which on a long
	// technical question is routinely unrelated to it; the pages that answer
	// the question are usually present but buried below them.
	inScope := s.withPapers(ctx, s.inScope(ctx, dedupeResults(readable(searchResults))), found)
	ranked, offTopic := s.rank(ctx, inScope, terms)
	ranked, known := s.splitKnown(ranked)
	// Results past the budget were not rejected, only not reached, so they
	// are not reported as off-topic.
	ranked = ranked[:s.takeFetches(ctx, len(ranked))]
	candidates := make([]SearchResult, len(ranked))
	for i, r := range ranked {
		candidates[i] = r.SearchResult
	}
	var skipped []SkippedSource
	for _, r := range offTopic {
		skipped = append(skipped, skippedSource(r))
	}
	if err != nil {
		return s.papersAlone(ctx, query, err, candidates, skipped, known), nil
	}
	s.logResults(ctx, engine, searchResults)
	if len(searchResults) > 0 && len(candidates) == 0 && len(known) == 0 && len(offTopic) > 0 {
		// Nothing a page could answer from: an instance that does this was
		// seen answering every query with results for its first word alone.
		s.queries.forget(query, s.Domains)
		if r, ok := engine.(offTopicRester); ok {
			r.restOffTopic(searchResults[0].instance)
		}
	}

	fs, sg, us := s.fetchAll(ctx, candidates)
	backend := ""
	if s.chain != nil {
		backend = engine.Name()
	}
	return &SearchResults{Query: query, Engine: engine.Name(), Backend: backend, Findings: fs, URLsFound: us, Signals: sg, Skipped: skipped, Known: known}, nil
}

// rank orders results by relevance to terms and splits off those that are off
// the subject.
func (s *SearchTools) rank(ctx context.Context, in []SearchResult, terms []string) (kept, offTopic []ScoredResult) {
	if _, on := s.paperScope(ctx); on {
		return s.rankPapers(ctx, in, terms)
	}
	if anyTermMatch(ctx) {
		return rankByRelevanceAny(in, terms)
	}
	return rankByRelevance(in, terms)
}

// fetchAll reads each candidate's page. Scraping dominates a search's
// wall-clock time, so pages are fetched concurrently. Results are written
// into fixed slots and assembled after the wait, which keeps findings and
// signals in candidate order and index-aligned with each other regardless of
// completion order.
func (s *SearchTools) fetchAll(ctx context.Context, candidates []SearchResult) ([]SearchFinding, []SourceSignal, []string) {
	findings := make([]SearchFinding, len(candidates))
	signals := make([]SourceSignal, len(candidates))
	urls := make([]string, len(candidates))

	limit := s.ScrapeParallelism
	if limit <= 0 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup

	for i, r := range candidates {
		wg.Add(1)
		go func(i int, r SearchResult) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			urls[i] = r.URL
			findings[i], signals[i] = s.fetch(ctx, r)
		}(i, r)
	}
	wg.Wait()

	// A cancelled context leaves unfilled slots; drop them so no zero-valued
	// finding reaches the model.
	var fs []SearchFinding
	var sg []SourceSignal
	var us []string
	for i := range findings {
		if findings[i].URL == "" {
			continue
		}
		fs = append(fs, findings[i])
		sg = append(sg, signals[i])
		us = append(us, urls[i])
	}

	return fs, sg, us
}

// EngineModel is the Engine a page carries when a model suggested it
// rather than a search engine returning it (see Read).
const EngineModel = "model"

// Read fetches URLs a model suggested for query, with no search
// engine: the one used when there is none, or when it refused. Each is read
// as a search's result would be, within the same budget, the domain list and
// Skip, but it carries no snippet: whatever the model wrote about the page is
// not the page, so one that does not load is dropped, never kept on the
// model's word. What to make of a dropped page is the caller's. With no
// scraper each is fetched by Named, since a snippet-only search keeps nothing
// of a page that has no snippet.
func (s *SearchTools) Read(ctx context.Context, query string, named []SearchResult) *SearchResults {
	var pages []SearchResult
	for _, r := range s.inScope(ctx, dedupeResults(readable(named))) {
		pages = append(pages, SearchResult{Title: r.Title, URL: r.URL, Engine: EngineModel, other: r.other})
	}
	pages, skipped := s.namedPapers(ctx, pages)
	scored := make([]ScoredResult, len(pages))
	for i, r := range pages {
		scored[i] = ScoredResult{SearchResult: r, Score: 1}
	}
	fresh, known := s.splitKnown(scored)
	fresh = fresh[:s.takeFetches(ctx, len(fresh))]
	candidates := make([]SearchResult, len(fresh))
	for i, r := range fresh {
		candidates[i] = r.SearchResult
	}
	unit := "URLs"
	if len(candidates) == 1 {
		unit = "URL"
	}
	s.logIn(ctx, fmt.Sprintf("  %-9s suggested %d %s", EngineModel, len(candidates), unit))
	fs, sg, us := s.fetchAll(ctx, candidates)
	return &SearchResults{Query: query, Engine: EngineModel, Findings: fs, URLsFound: us, Signals: sg, Skipped: skipped, Known: known}
}

// EngineRevisit labels a page the reader chose to read again (--revisit):
// neither a search's result nor a model's suggestion.
const EngineRevisit = "revisit"

// Signal codes a revisit can end with besides a fetch's own.
const (
	// CodeOffScope is a page outside the run's domain list, or one that
	// redirected off it.
	CodeOffScope = "off_scope"
	// CodeTargetRejected is a URL the reader may not fetch (a private
	// address, a non-web scheme).
	CodeTargetRejected = "target_rejected"
	// CodeCancelled is a read the run's stop cut short.
	CodeCancelled = "cancelled"
)

// Revisit reads url again, live, with no model and no search: a page the
// reader chose from an earlier run. Nothing the earlier run kept of it is
// used, not even its title. It tries the direct reader first (see
// revisitRead): HTML, plain text and PDFs, with the target checked at dial
// time and, under the run's domain list, every redirect hop checked against
// it before it is followed. When that read fails in a way a scraper may get
// past (an empty script shell, a bot challenge, a content type it cannot
// read, a 401, 403, 429 or 451 refusal) and an external scraper is
// configured, it reads the page through that scraper instead, asking it not
// to answer from its cache. That scraper follows redirects on its own, so
// only the final URL it reports is checked against the target rules and the
// domain list. The one signal says how it went, with url as the page asked
// for; the finding, on a read, carries the URL the text came from.
func (s *SearchTools) Revisit(ctx context.Context, url string) (*SearchFinding, SourceSignal) {
	return s.directRead(ctx, url, EngineRevisit, true)
}

// EngineFollowUp labels a page the follow-up round read because a page the
// run had read links to it.
const EngineFollowUp = "follow_up"

// ReadLinked reads url, a link found on a fetched page, with no search: the
// follow-up round's read. It is held to everything Revisit is, and to Skip,
// but a scraper may answer from its cache, since nothing compares the text
// with an earlier reading.
func (s *SearchTools) ReadLinked(ctx context.Context, url string) (*SearchFinding, SourceSignal) {
	if s.Skip != nil && s.Skip(url) {
		return nil, SourceSignal{URL: url, Domain: DomainOf(url), Status: "duplicate"}
	}
	if f, sig, ok := s.readLinkedPaper(ctx, url); ok {
		return f, sig
	}
	return s.directRead(ctx, url, EngineFollowUp, false)
}

// directRead is the read Revisit and ReadLinked share. fresh asks a fallback
// scraper not to answer from its cache.
func (s *SearchTools) directRead(ctx context.Context, url, engine string, fresh bool) (*SearchFinding, SourceSignal) {
	sig := SourceSignal{URL: url, Domain: DomainOf(url), Status: "dropped"}
	if checkScrapeTarget(url) != nil {
		sig.Code = CodeTargetRejected
		return nil, sig
	}
	if len(s.Domains) > 0 && !InDomains(url, s.Domains) {
		sig.Code = CodeOffScope
		return nil, sig
	}
	if onStart, ok := ctx.Value(fetchStartKey{}).(func(string)); ok {
		onStart(url)
	}
	s.logIn(ctx, fmt.Sprintf("  %-9s reading %s", engine, sig.Domain))
	page, err := s.revisitRead(ctx, url, fresh)
	if err == nil && strings.TrimSpace(page.Content) == "" {
		err = errEmptyScrape
	}
	if err != nil {
		// A target the reader refused mid-read (a redirect to a private
		// address) is the same refusal as one refused before it.
		switch sig.Code = scrapeCode(err); {
		case sig.Code == "blocked":
			sig.Code = CodeTargetRejected
		case ctx.Err() != nil:
			// The run's stop, not the page: a resume reads it again.
			sig.Code = CodeCancelled
		}
		return nil, sig
	}
	sig.Status = "ok"
	final := cmp.Or(strings.TrimSpace(page.FinalURL), url)
	if engine == EngineFollowUp {
		if f, sig, ok := s.pagePaper(ctx, SearchResult{URL: final, Engine: engine}, page, url); ok {
			if sig.Status == "dropped" {
				return nil, sig
			}
			return &f, sig
		}
	}
	return &SearchFinding{Title: page.Title, Content: page.Content, URL: final, Engine: engine, Reader: page.Reader, Links: pageLinks(final, page), ImageLinks: pageImageLinks(final, page), Paper: s.paperOn(ctx, page, final), PageDates: page.PageDates}, sig
}

// revisitRead is directRead's fetch. It always tries the built-in direct reader
// first so static HTML pages stay on DirectReader (deterministic diffing) and
// PDFs, dial-time SSRF checks, and hop-by-hop --domains redirect checks run
// locally. When direct reading fails with an empty shell, bot challenge,
// unsupported content type, or site refusal (401/403/429/451) and an external
// scraper is configured, it falls back to that scraper (with fresh/uncached
// options when fresh) and checks any reported FinalURL against target safety and Domains.
// A page read from its data alone (an app's shell) goes to that scraper too,
// and keeps its data reading only when the scraper fails.
func (s *SearchTools) revisitRead(ctx context.Context, url string, fresh bool) (*ScrapedContent, error) {
	directCtx := s.withLitNotice(s.scrapeLog(ctx))
	if len(s.Domains) > 0 {
		directCtx = WithRedirectScope(directCtx, s.Domains)
	}
	page, err := s.directReader().ScrapeURL(directCtx, url)
	if err == nil && (page == nil || strings.TrimSpace(page.Content) == "") {
		err = errEmptyScrape
	}
	fallback := s.revisitFallbackScraper()
	if err == nil && page.fromData && fallback != nil {
		// The page's data is a thinner reading than the page a rendering
		// scraper shows, so it is kept only when that scraper fails.
		if rendered, fErr := s.revisitFallback(ctx, fallback, url, fresh); fErr == nil {
			return rendered, nil
		}
		return page, nil
	}
	if err == nil || ctx.Err() != nil || !revisitFallbackEligible(err) || fallback == nil {
		return page, err
	}
	return s.revisitFallback(ctx, fallback, url, fresh)
}

// revisitFallback is revisitRead's read by the configured external scraper.
func (s *SearchTools) revisitFallback(ctx context.Context, fallback Scraper, url string, fresh bool) (*ScrapedContent, error) {
	if fresh {
		ctx = withFreshScrape(ctx)
	}
	page, fErr := fallback.ScrapeURL(s.metered(ctx), url)
	if fErr != nil {
		return nil, fErr
	}
	if page == nil || strings.TrimSpace(page.Content) == "" {
		return nil, errEmptyScrape
	}
	if err := checkFinalURL(page.FinalURL, s.Domains); err != nil {
		return nil, err
	}
	return page, nil
}

// revisitFallbackScraper is the configured external scraper a failed direct
// revisit may fall back to, or nil when none is configured or when Scraper is
// already DirectClient.
func (s *SearchTools) revisitFallbackScraper() Scraper {
	if s.Scraper == nil {
		return nil
	}
	if _, isDirect := s.Scraper.(*DirectClient); isDirect {
		return nil
	}
	return s.Scraper
}

// revisitFallbackEligible reports direct-reader failures that an external
// scraper may overcome: empty JS shells, bot challenges, unsupported content
// types, and HTTP refusals (401, 403, 429, 451). Missing pages (404/410),
// scope violations, blocked targets, pages robots.txt disallows, server errors,
// and cancellations never fall back.
func revisitFallbackEligible(err error) bool {
	if errors.Is(err, errEmptyScrape) || errors.Is(err, errPageChallenge) || errors.Is(err, errUnsupportedContentType) {
		return true
	}
	var he *httpError
	if errors.As(err, &he) && !he.Service {
		switch he.Code {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusUnavailableForLegalReasons:
			return true
		}
	}
	return false
}

// checkFinalURL validates the final URL a scraper reports against target
// safety rules and the domain list, when there is one. Hosted scrapers follow
// redirects on their own infrastructure and cannot enforce per-hop scope, so
// rejecting an off-scope or non-public final URL keeps its text out of the
// run. A scraper that reports none is taken at its word.
func checkFinalURL(finalURL string, domains []string) error {
	finalURL = strings.TrimSpace(finalURL)
	if finalURL == "" {
		return nil
	}
	if err := checkScrapeTarget(finalURL); err != nil {
		return err
	}
	if len(domains) > 0 && !InDomains(finalURL, domains) {
		return errOffScope
	}
	return nil
}

// Refused reports a signal for a page whose site turned the reader away: an
// authentication wall, a block, a rate limit or a bot check. Unlike a page
// that timed out, another page on that site would most likely be refused
// too, so the model is asked for pages elsewhere (see agent.Replacer).
func Refused(sig SourceSignal) bool {
	switch sig.Code {
	case "401", "403", "429", "451", "challenge":
		return true
	}
	return false
}

// PageGone reports a signal for a page whose server answered that it does not
// exist. A model that suggests such a URL misremembered or invented
// it, and nothing about the page is worth keeping.
func PageGone(sig SourceSignal) bool {
	return sig.Code == strconv.Itoa(http.StatusNotFound) || sig.Code == strconv.Itoa(http.StatusGone)
}

// fetchLimitKey carries the allowance of WithFetchLimit.
type fetchLimitKey struct{}

// fetchLimit is how many pages the searches sharing a context may still fetch.
type fetchLimit struct {
	mu   sync.Mutex
	left int
}

// WithFetchLimit holds every search and read made under ctx to n pages
// between them. MaxURLsPerQuery holds each alone, so a search followed by
// pages the model suggests in its place could fetch twice that.
func WithFetchLimit(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, fetchLimitKey{}, &fetchLimit{left: max(n, 0)})
}

// FetchesSpent reports whether ctx has a fetch limit with nothing left, when
// asking for more pages would fetch none.
func FetchesSpent(ctx context.Context) bool {
	l, ok := ctx.Value(fetchLimitKey{}).(*fetchLimit)
	if !ok {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.left == 0
}

// takeFetches is how many of n pages a query may fetch, taken from ctx's
// limit when it has one.
func (s *SearchTools) takeFetches(ctx context.Context, n int) int {
	n = min(n, max(s.MaxURLsPerQuery, 0))
	if l, ok := ctx.Value(fetchLimitKey{}).(*fetchLimit); ok {
		l.mu.Lock()
		defer l.mu.Unlock()
		n = min(n, l.left)
		l.left -= n
	}
	return n
}

// fetchStartKey carries the function WithFetchStart gives a search.
type fetchStartKey struct{}

// WithFetchStart has the searches made under ctx call onStart with each
// page's URL as its fetch begins, from the fetch's own goroutine. A scrape
// takes seconds, and a page announced only once read was never seen being
// read.
func WithFetchStart(ctx context.Context, onStart func(url string)) context.Context {
	return context.WithValue(ctx, fetchStartKey{}, onStart)
}

type anyTermMatchKey struct{}

// WithAnyTermMatch marks a search context whose relevance terms come from raw
// question tokens (instant mode) rather than a planner's two to five curated
// terms. Search still ranks by share of matched terms and drops zero-overlap
// results, but keeps any positive match even when six or more terms were
// extracted.
func WithAnyTermMatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, anyTermMatchKey{}, true)
}

func anyTermMatch(ctx context.Context) bool {
	v, _ := ctx.Value(anyTermMatchKey{}).(bool)
	return v
}

// offTopicRester is an engine that can rest the instance whose answer was
// all off-topic, as it rests one that refused.
type offTopicRester interface {
	restOffTopic(instance string)
}

// logResults is the search's one line: how many results and from which
// instance, so a run's junk can be traced to where it came from. Off-topic
// results are the run's to report, once per search; each used to get a
// line here as well.
func (s *SearchTools) logResults(ctx context.Context, engine Searcher, res []SearchResult) {
	line := fmt.Sprintf("  %-9s %d results", engine.Name(), len(res))
	if len(res) > 0 && res[0].instance != "" {
		line += " from " + DomainOf(res[0].instance)
	}
	s.logIn(ctx, line)
}

// splitKnown separates the results Skip says the run already has, before the
// budget is applied, so the budget goes to pages the run has not read.
func (s *SearchTools) splitKnown(ranked []ScoredResult) (fresh []ScoredResult, known []SkippedSource) {
	if s.Skip == nil {
		return ranked, nil
	}
	for _, r := range ranked {
		if !s.Skip(r.URL) && !slices.ContainsFunc(r.paperKeys(), s.Skip) {
			fresh = append(fresh, r)
			continue
		}
		known = append(known, skippedSource(r))
	}
	return fresh, known
}

// body is the result's full text, read at its other address when its own
// gives none, or too little to be a page's (minExtracted): the longer stays.
func (s *SearchTools) body(ctx context.Context, r SearchResult) (*ScrapedContent, error) {
	page, err := s.bodyAt(ctx, r)
	got := 0
	if err == nil {
		if got = len(strings.TrimSpace(page.Content)); got == 0 {
			err = errEmptyScrape
		}
	}
	if got >= minExtracted || r.other == nil || ctx.Err() != nil {
		return page, err
	}
	other := r
	other.URL, other.Body = r.other.URL, r.other.Body
	found, otherErr := s.bodyAt(ctx, other)
	if otherErr != nil || len(strings.TrimSpace(found.Content)) <= got {
		return page, err
	}
	// Its links are relative to where it was read. A copy: the scrape is
	// shared with other searches.
	read := *found
	read.FinalURL = cmp.Or(read.FinalURL, other.URL)
	return &read, nil
}

// bodyAt is the text at the result's URL: the one the engine sent with it,
// else a scrape.
func (s *SearchTools) bodyAt(ctx context.Context, r SearchResult) (*ScrapedContent, error) {
	if strings.TrimSpace(r.Body) != "" {
		return &ScrapedContent{URL: r.URL, Content: r.Body, Reader: r.Engine + "/search"}, nil
	}
	ctx = s.withLitNotice(s.scrapeLog(holdToDomains(ctx, s.Domains)))
	var page *ScrapedContent
	var err error
	if r.Engine == EngineModel && s.Scraper == nil {
		page, err = s.namedReader().ScrapeURL(ctx, r.URL)
	} else {
		page, err = s.scrapeShared(ctx, r.URL)
	}
	if err != nil {
		return nil, err
	}
	// A hosted scraper follows redirects where the scope on ctx cannot
	// stop it: a listed URL that redirected off the list had an unlisted
	// site's text read and cited under the listed URL.
	if err := checkFinalURL(page.FinalURL, redirectScope(ctx)); err != nil {
		return nil, err
	}
	return page, nil
}

// holdToDomains holds the reads made under ctx to domains: the built-in
// reader at every redirect hop (see WithRedirectScope), a hosted scraper at
// the final URL it reports (see checkFinalURL). A scope the caller already
// set wins: the --domains check holds its reads to the list it was given,
// not to a list stored earlier.
func holdToDomains(ctx context.Context, domains []string) context.Context {
	if len(domains) == 0 || len(redirectScope(ctx)) > 0 {
		return ctx
	}
	return WithRedirectScope(ctx, domains)
}

// scrapeShared scrapes url once for every search that asks for it while it
// is being scraped. The run's searches run at once and are handed the same
// pages; Skip names only pages already read, so two searches fetching one
// page both downloaded it, spending the time and the scraper's credits
// twice. A search that is stopped stops waiting, and leaves the scrape to
// the others; one whose scrape was stopped by the search that began it,
// while it still runs, joins the scrape's retry (see retryOf). A failure is
// shared: the page failed, and asked again at once it would fail again.
func (s *SearchTools) scrapeShared(ctx context.Context, url string) (*ScrapedContent, error) {
	key := flightKey(url)
	s.flightsMu.Lock()
	f, joined := s.flights[key]
	if joined {
		f.waiters++
	} else {
		f = s.startFlightLocked(key)
	}
	s.flightsMu.Unlock()
	lead := !joined
	for {
		if lead {
			return s.fly(ctx, url, key, f)
		}
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if ctx.Err() != nil || !stoppedErr(f.err) {
			return f.page, f.err
		}
		f, lead = s.retryOf(key, f)
	}
}

// flightKey is what one scrape reads: the page, at http or at https. The two
// are one source but two fetches, and one's failure is not the other's.
func flightKey(url string) string {
	key := CanonicalURL(url)
	if rest, ok := strings.CutPrefix(key, "https://"); ok && overHTTP(url) {
		return "http://" + rest
	}
	return key
}

// retryOf is the flight that scrapes again for those who waited on f, a
// scrape its own search stopped, and whether the caller is to fly it. The
// first of them to wake starts it, or joins a scrape begun meanwhile; the
// rest join it, even once it is over. Each used to look for a scrape in
// progress, and one that woke after the retry had ended found none and
// downloaded the page again.
func (s *SearchTools) retryOf(key string, f *flight) (*flight, bool) {
	s.flightsMu.Lock()
	defer s.flightsMu.Unlock()
	if f.retry != nil {
		f.retry.waiters++
		return f.retry, false
	}
	if cur, ok := s.flights[key]; ok {
		cur.waiters++
		f.retry = cur
		return cur, false
	}
	f.retry = s.startFlightLocked(key)
	return f.retry, true
}

// startFlightLocked registers a scrape of key; flightsMu is held.
func (s *SearchTools) startFlightLocked(key string) *flight {
	f := &flight{done: make(chan struct{})}
	if s.flights == nil {
		s.flights = map[string]*flight{}
	}
	s.flights[key] = f
	return f
}

// fly scrapes url for f and hands the result to those waiting on it.
func (s *SearchTools) fly(ctx context.Context, url, key string, f *flight) (*ScrapedContent, error) {
	page, err := s.scrape(ctx, url)
	s.flightsMu.Lock()
	f.page, f.err = page, err
	if s.flights[key] == f {
		delete(s.flights, key)
	}
	s.flightsMu.Unlock()
	close(f.done)
	return page, err
}

// stoppedErr is a scrape ended by its search's cancel or deadline, not by
// the page: the page may still be read.
func stoppedErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// fetch scrapes one search result and labels how its content was obtained.
func (s *SearchTools) fetch(ctx context.Context, r SearchResult) (SearchFinding, SourceSignal) {
	if r.paper != nil {
		return s.fetchPaper(ctx, r)
	}
	// A URL that may not be fetched is no source, whatever its snippet says.
	// Only the result's own URL is judged: a public page the reader refuses
	// on the way (its name resolves to a private address behind a proxy or a
	// DNS blocker, or it redirects to one) keeps its snippet below.
	if err := checkScrapeTarget(r.URL); err != nil {
		return SearchFinding{Title: r.Title, URL: r.URL, Engine: r.Engine},
			SourceSignal{URL: r.URL, Domain: DomainOf(r.URL), Status: "dropped", Code: scrapeCode(err)}
	}
	if onStart, ok := ctx.Value(fetchStartKey{}).(func(string)); ok {
		onStart(r.URL)
	}
	title, content, reader := r.Title, r.snippet(), ""
	var links []PageLink
	var imageLinks []string
	var dates PageDates
	signal := SourceSignal{URL: r.URL, Domain: DomainOf(r.URL), Status: "ok"}
	scraped, err := s.body(ctx, r)
	// A 200 with an empty body is a page the scraper could not read (JS-only,
	// PDF, paywall), not a page with nothing on it. Taking it as a fetch threw
	// away the snippet and labelled a blank source a clean 200.
	if err == nil && strings.TrimSpace(scraped.Content) == "" {
		err = errEmptyScrape
	}
	if err == nil {
		if f, sig, ok := s.pagePaper(ctx, r, scraped, r.URL); ok {
			return f, sig
		}
	}
	switch {
	case err == nil:
		if scraped.Title != "" {
			title = scraped.Title
		}
		content, reader, dates = scraped.Content, scraped.Reader, scraped.PageDates
		links = pageLinks(r.URL, scraped)
		imageLinks = pageImageLinks(r.URL, scraped)
	case strings.TrimSpace(content) != "":
		// Scraping failed but the search snippet survives: keep it and flag
		// the source as degraded rather than dropping it.
		signal.Status, signal.Code = "degraded", scrapeCode(err)
	default:
		// Nothing was scraped and there is no snippet either, so this source
		// contributed no content at all. Saying "degraded" would claim a body
		// the finding does not have.
		signal.Status, signal.Code = "dropped", scrapeCode(err)
	}
	// No confidence is claimed: every fetched source was labelled "high", a
	// snippet-only one included, and the report printed it beside each
	// citation. How the source was obtained is the signal's status; how far
	// it can be trusted depends on the claim it is cited for.
	return SearchFinding{Title: title, Content: content, URL: r.URL, Engine: r.Engine, Reader: reader, Links: links, ImageLinks: imageLinks, PageDates: dates}, signal
}
