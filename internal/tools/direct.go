package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
)

// DirectClient reads public HTML without a separate extraction service. It
// runs no JavaScript itself: a page a script builds is read from the data it
// carries (readPageData), else rendered by Browser when one is set, else
// falls back to the search snippet through SearchTools, and so do PDFs
// unless Docs or BuiltinPDF is set.
type DirectClient struct {
	HTTPClient *http.Client
	// Docs reads the PDFs this client downloads with LiteParse; it takes
	// precedence over BuiltinPDF when set and able to start. Its pages are named ReaderLiteParse,
	// never DirectReader, so the built-in HTML reader's pinned output does not
	// change with it.
	Docs *LiteParse
	// BuiltinPDF reads PDFs with the built-in pure-Go fallback when Docs is
	// nil or its lit did not start, tagging pages ReaderDirectPDF. Left nil on NewDirectClient so bare
	// callers stay HTML-only unless opted in; newDirect, namedReader, and
	// directReader set it by default.
	BuiltinPDF *DirectPDF
	// Browser renders an HTML page whose markup and data hold no text, the
	// page a script builds after load; nil leaves such a page to its
	// snippet. Its pages are named ReaderBrowser.
	Browser *Browser
	// RespectRobots has every page and redirect checked against its site's
	// robots.txt first (respect_robots). Off, none is asked for.
	RespectRobots bool
	// hosts and robots are the limits and rules the process's readers share
	// (pageHosts, siteRobots) unless a test gives its own.
	hosts  *hostGate
	robots *robotsCache
}

func (c *DirectClient) readsPDF() bool { return c.Docs != nil || c.BuiltinPDF != nil }

func NewDirectClient(timeout time.Duration) *DirectClient { return directClientIn(nil, timeout) }

// directClientIn is NewDirectClient trusting the certificates env names.
func directClientIn(env *Env, timeout time.Duration) *DirectClient {
	if timeout <= 0 || timeout > 20*time.Second {
		timeout = 20 * time.Second
	}
	transport := Transport(env)
	// Resolve and dial the checked address ourselves: checking the hostname
	// alone would let a redirect or DNS rebinding reach a private service.
	transport.Proxy = nil
	transport.DialContext = dialPublicPage
	return &DirectClient{HTTPClient: &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many page redirects")
		}
		// A read held to a domain list (WithRedirectScope) is held to it
		// at every hop, before the hop is requested: a page on the list
		// that redirects off it would have its text read as the listed
		// page's.
		if domains := redirectScope(req.Context()); len(domains) > 0 && !InDomains(req.URL.String(), domains) {
			return errOffScope
		}
		return checkScrapeTarget(req.URL.String())
	}}}
}

func dialPublicPage(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, ip := range ips {
		target := net.JoinHostPort(ip.IP.String(), port)
		if err := checkScrapeTarget("http://" + target); err != nil {
			last = err
			continue
		}
		conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, target)
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		last = fmt.Errorf("no public address for %s", host)
	}
	return nil, last
}

func (c *DirectClient) Name() string { return ScraperDirect }

func (c *DirectClient) ScrapeURL(ctx context.Context, target string) (*ScrapedContent, error) {
	if err := checkScrapeTarget(target); err != nil {
		return nil, err
	}
	accept := "text/html,text/plain;q=0.9"
	if c.readsPDF() {
		accept += ",application/pdf;q=0.8"
	}
	clock := &readClock{start: time.Now(), limit: c.HTTPClient.Timeout}
	resp, err := c.get(ctx, target, accept, clock, c.turn)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpError{Code: resp.StatusCode}
	}
	kind, doc, err := c.route(ctx, target, resp)
	if doc != nil || err != nil {
		return doc, err
	}
	const bodyLimit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > bodyLimit {
		return nil, fmt.Errorf("page exceeds extraction limit")
	}
	page := &ScrapedContent{URL: target, Content: string(body)}
	if strings.Contains(kind, "text/html") {
		page, err = extractHTML(string(body), resp.Request.URL)
		if errors.Is(err, errEmptyScrape) && c.Browser != nil {
			return c.render(ctx, target, resp.Request.URL, clock)
		}
		if err != nil {
			return nil, err
		}
		page.URL = target
	}
	page.FinalURL, page.Reader = resp.Request.URL.String(), DirectReader()
	if strings.TrimSpace(page.Content) == "" {
		return nil, errEmptyScrape
	}
	page.Content = truncateUTF8Bare(page.Content, hostedContentLimit)
	return page, nil
}

// minRenderTime is the least of the read's time a browser is started with:
// a browser takes most of a second to start, so with less left it could
// only fail.
const minRenderTime = time.Second

// render reads target, which the built-in reader found empty at at, with
// the browser, in what is left of the read's time on clock: the HTML fetch
// and the render share one timeout. A browser that fails is the
// page's empty read, with the reason in the search's log; a refusal by the
// target rules or the domain list, or an error status, keeps its own code,
// as the built-in reader's would.
//
// The first document's turn is taken before the browser starts, so that the
// wait for it is off the clock too. Its Crawl-delay counts from the fetch.
func (c *DirectClient) render(ctx context.Context, target string, at *url.URL, clock *readClock) (*ScrapedContent, error) {
	if clock.limit <= 0 {
		clock.limit = 20 * time.Second
	}
	release, err := c.hostTurn(ctx, at, clock)
	if err != nil {
		return nil, err
	}
	ctx, end := c.withDocumentTurns(ctx, at, release)
	defer end()
	var page *ScrapedContent
	err = fmt.Errorf("no time left of the %s read", clock.limit)
	if left := clock.left(); left >= minRenderTime {
		page, err = c.Browser.Read(ctx, at.String(), left)
	}
	if err != nil {
		return nil, c.renderFailed(ctx, target, err)
	}
	page.URL = target
	page.Content = truncateUTF8Bare(page.Content, hostedContentLimit)
	return page, nil
}

// renderFailed is the error a failed render returns, logged.
func (c *DirectClient) renderFailed(ctx context.Context, target string, err error) error {
	if stoppedErr(err) {
		return err
	}
	logScrape(ctx, fmt.Sprintf("  %-9s %s: %v", "browser", DomainOf(target), err))
	var he *httpError
	if errors.Is(err, errOffScope) || errors.Is(err, errBlockedTarget) || errors.Is(err, errRobots) || errors.As(err, &he) {
		return err
	}
	return fmt.Errorf("%w (browser: %v)", errEmptyScrape, err)
}

// logScrape reports msg to the search log on ctx (WithSearchLog), if any.
func logScrape(ctx context.Context, msg string) {
	if logf, ok := ctx.Value(searchLogKey{}).(func(string)); ok && logf != nil {
		logf(msg)
	}
}

// route is the response's content type when the reader extracts it as HTML
// or text, or the document read from a PDF, or why neither.
func (c *DirectClient) route(ctx context.Context, target string, resp *http.Response) (string, *ScrapedContent, error) {
	kind := strings.ToLower(resp.Header.Get("Content-Type"))
	if c.readsPDF() {
		var doc *ScrapedContent
		var err error
		if kind, doc, err = c.routeDocument(ctx, target, resp, kind); doc != nil || err != nil {
			return kind, doc, err
		}
	}
	if !strings.Contains(kind, "text/html") && !strings.Contains(kind, "text/plain") {
		return kind, nil, fmt.Errorf("%w: direct extraction does not support %q", errUnsupportedContentType, kind)
	}
	return kind, nil, nil
}

// errorTitle matches one part of a title that is nothing but a not-found
// page's words ("404", "Page not found", "Error 404", "Not Found (404)").
// A title that only mentions them, "How to fix error 404" or "404 Media",
// is an article's.
var errorTitle = regexp.MustCompile(`(?i)^(?:(?:error|404|page not found|file not found|not found)[\s\-–—:()]*)+$`)

// titleParts splits a page title at the separators sites put between the
// page's name and theirs.
var titleParts = regexp.MustCompile(`\s+[|\-–—·:]+\s+`)

// softNotFound reports a title naming a not-found page: the whole title is
// "404", or one of its parts is nothing but a not-found page's words and
// says "not found" or "error 404". A lone "404" part is not enough, since an
// article titled "404 - what the status code means" opens with one, nor is
// a lone "Error", which may be any error.
func softNotFound(title string) bool {
	title = strings.TrimSpace(title)
	if title == "404" {
		return true
	}
	for _, part := range titleParts.Split(title, -1) {
		lower := strings.ToLower(part)
		named := strings.Contains(lower, "not found") || strings.Contains(lower, "404") && strings.Contains(lower, "error")
		if named && errorTitle.MatchString(part) {
			return true
		}
	}
	return false
}

// extractHTML reads a page's HTML, or, when its markup holds no text, the
// text its data carries (readPageData).
func extractHTML(body string, at *url.URL) (*ScrapedContent, error) {
	page, err := readMarkup(body, at)
	if errors.Is(err, errEmptyScrape) {
		if data := readPageData(body); data != nil {
			return data, nil
		}
	}
	return page, err
}

// readMarkup reads a page's markup. A page that looks like a shell is read
// once more with its aria-hidden blocks kept: a code forge shows a file's
// text in one, since it offers screen readers another copy that a script
// fills in. A shell that holds no text there either is not read.
func readMarkup(body string, at *url.URL) (*ScrapedContent, error) {
	read, err := convertHTML(body, at, prunePage)
	if err != nil {
		return nil, err
	}
	if !read.shell {
		return read.page, nil
	}
	if read, err = convertHTML(body, at, pruneShell); err != nil {
		return nil, err
	}
	if read.shell || !read.hasText {
		return nil, errEmptyScrape
	}
	return read.page, nil
}

// htmlReading is one reading of a page: whether it looks like a shell, and
// whether it holds text beside its headings, links and controls.
type htmlReading struct {
	page           *ScrapedContent
	shell, hasText bool
}

// convertHTML reads a page once, pruned by prune.
func convertHTML(body string, at *url.URL, prune func(*html.Node)) (*htmlReading, error) {
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	page := &ScrapedContent{DOI: metaDOI(root), PageDates: pageDates(root, time.Now())}
	if n := firstElement(root, "title"); n != nil {
		page.Title = strings.Join(strings.Fields(nodeText(n)), " ")
	}
	// A challenge page is not article evidence even when the server says 200.
	if containsAny(strings.ToLower(page.Title), challengeTitles) {
		return nil, fmt.Errorf("%w: %s", errPageChallenge, page.Title)
	}
	content := root
	for _, tag := range []string{"main", "article", "body"} {
		if n := firstElement(root, tag); n != nil {
			content = n
			break
		}
	}
	data := scriptData(root)
	prune(content)
	hasText := holdsText(content)
	// Collected from the pruned tree, so navigation is already gone, and
	// before the conversion, which drops every link's target.
	page.Links, page.ImageLinks = htmlLinks(root, content, at)
	md, err := pageConverter.ConvertNode(content)
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	if page.Title != "" {
		fmt.Fprintf(&b, "# %s\n\n", page.Title)
	}
	b.Write(md)
	page.Content = cleanPageText(b.String())
	// Nor is a not-found page served with 200, a "soft 404": one was cited
	// as a source titled "404 - Page not found". It is the page's 404, so a
	// model-named URL that lands on one is dropped like any missing page.
	// The title alone is not enough, since an article can be titled "Page
	// not found: how to fix it"; a not-found page also has next to no text.
	if softNotFound(page.Title) && len(md) < softNotFoundText {
		return nil, &httpError{Code: http.StatusNotFound, Body: page.Title}
	}
	// A page with a title and no text (an app's empty shell, which a
	// browser fills in) is not read: with the title written above it, the
	// title alone was taken for the page.
	text := cleanPageText(string(md))
	if text == "" {
		return nil, errEmptyScrape
	}
	return &htmlReading{page: page, shell: looksLikeShell(text, hasText, data), hasText: hasText}, nil
}

// softNotFoundText is the most text, in bytes of Markdown, that a page with
// a not-found title can hold and still be taken for a not-found page. Such a
// page is a sentence and a few links once its navigation is pruned; an
// article about the error runs to thousands.
const softNotFoundText = 1500

// pageConverter turns a page's content into Markdown. Tables matter most:
// the excerpts score a Markdown table by its header and answering rows (see
// ExcerptFor), and the hand-written renderer this replaced wrote cells with no
// header row or separator, so no page it read had a table to score. Escaping
// is off because the page text is evidence quoted back against itself: a
// "C\+\+" the page never wrote would fail the quote check.
var pageConverter = converter.NewConverter(
	converter.WithEscapeMode(converter.EscapeModeDisabled),
	converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		table.NewTablePlugin(table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal)),
		pagePlugin{},
	),
)

// pagePlugin keeps a link's words and drops its target, and drops images. A
// source reaches a prompt as 1500 characters of excerpt, and a documentation
// page's link targets would spend most of them on URLs no claim cites.
type pagePlugin struct{}

func (pagePlugin) Name() string { return "deep-research-page" }

func (pagePlugin) Init(conv *converter.Converter) error {
	conv.Register.RendererFor("a", converter.TagTypeInline, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		ctx.RenderChildNodes(ctx, w, n)
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	conv.Register.RendererFor("time", converter.TagTypeInline, func(ctx converter.Context, w converter.Writer, n *html.Node) converter.RenderStatus {
		ctx.RenderChildNodes(ctx, w, n)
		if nextNeedsSpace(n.NextSibling) {
			_, _ = w.WriteString(" ")
		}
		return converter.RenderSuccess
	}, converter.PriorityEarly)
	conv.Register.TagType("img", converter.TagTypeRemove, converter.PriorityEarly)
	return nil
}

// nextNeedsSpace reports whether an adjacent sibling element after a metadata
// tag (<time>) starts with word text rather than whitespace or punctuation,
// preventing scraped bylines like "<time>March 20, 2024</time><span>16 minute
// read</span>" from gluing together.
func nextNeedsSpace(next *html.Node) bool {
	if next == nil || next.Type != html.ElementNode {
		return false
	}
	text := nodeText(next)
	if text == "" {
		return false
	}
	return !strings.ContainsRune(" \t\r\n,.;:!?)]}", rune(text[0]))
}

// prunePage removes what is not the page's text (scripts, navigation, hidden
// elements) and spells out struck text. A struck sentence is usually a
// correction the page made, and as Markdown's ~~ it read as current text to a
// model that skims the markers.
func prunePage(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case c.Type != html.ElementNode:
		case skipPageNode(c):
			n.RemoveChild(c)
		case c.Data == "del" || c.Data == "s" || c.Data == "strike":
			text := " [Superseded text: " + strings.Join(strings.Fields(nodeText(c)), " ") + "] "
			n.InsertBefore(&html.Node{Type: html.TextNode, Data: text}, c)
			n.RemoveChild(c)
		default:
			prunePage(c)
		}
		c = next
	}
}

func firstElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := firstElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func nodeText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(nodeText(c))
	}
	return b.String()
}

func skipPageNode(n *html.Node) bool {
	switch n.Data {
	case "script", "style", "nav", "footer", "header", "form", "aside", "noscript", "svg", "template":
		return true
	}
	for _, a := range n.Attr {
		if a.Key == "hidden" || a.Key == "aria-hidden" && a.Val == "true" {
			return true
		}
	}
	return false
}

// cleanPageText collapses the blank-line runs and the spacing inside each
// line that page markup leaves, keeping a line's indentation, which nests a
// Markdown list, and a fenced code block as the page wrote it.
func cleanPageText(s string) string {
	var lines []string
	fenced := false
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
		} else if fenced {
			lines = append(lines, strings.TrimRight(line, " \t"))
			continue
		}
		if trimmed == "" {
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
		lines = append(lines, indent+strings.Join(strings.Fields(trimmed), " "))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// errOffScope is a redirect off the domain list a read was held to.
var errOffScope = errors.New("redirected outside the domain list")

// redirectScopeKey carries the domain list WithRedirectScope gives a read.
type redirectScopeKey struct{}

// WithRedirectScope holds the direct reads made under ctx to domains at
// every redirect hop (see NewDirectClient).
func WithRedirectScope(ctx context.Context, domains []string) context.Context {
	return context.WithValue(ctx, redirectScopeKey{}, domains)
}

func redirectScope(ctx context.Context) []string {
	d, _ := ctx.Value(redirectScopeKey{}).([]string)
	return d
}

// AtReadCap reports whether text is as long as the built-in reader's cap
// lets a page be, so that the page may go on past it.
func AtReadCap(text string) bool { return len(text) > hostedContentLimit-utf8.UTFMax }
