package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// DefaultOpenSERPEngines is the order an OpenSERP's engines are asked in when
// openserp_engines names none. Bing is not among them: it answered with
// unrelated pages in half of the queries it was tried on.
const DefaultOpenSERPEngines = "duckduckgo,google"

// OpenSERPTimeout is how long one request to an OpenSERP may take: just over
// the 90 seconds it gives a search itself (its mega_timeout), so its answer
// naming the engines that failed comes before drsh gives up on it.
const OpenSERPTimeout = 95 * time.Second

// openserpErrorBody bounds a failed answer read for how the engine failed.
const openserpErrorBody = 16 << 10

// OpenSERPClient searches through a self-hosted OpenSERP, which loads search
// engines' result pages in a browser. They are asked in order until one has
// results. It returns titles, URLs and snippets, not page text, so a scraper
// reads the pages as behind SearXNG. A search scoped to some domains goes
// through the query's site: operators (SearchIn).
type OpenSERPClient struct {
	hostedClient
	// Engines are the search engines to ask, in order.
	Engines     []string
	ResultLimit int
}

// NewOpenSERPClient creates a client for the OpenSERP at baseURL. engines is
// a comma-separated order; empty means DefaultOpenSERPEngines.
func NewOpenSERPClient(baseURL, engines string, timeout time.Duration) *OpenSERPClient {
	if timeout <= 0 {
		timeout = OpenSERPTimeout
	}
	c := &OpenSERPClient{
		hostedClient: newHostedClient("OpenSERP", strings.TrimSpace(baseURL), "", timeout, func(*http.Request, string) {}),
		Engines:      openserpEngines(engines),
		ResultLimit:  10,
	}
	c.refusal = openserpRefusal
	return c
}

// openserpEngines is a comma-separated order as a list, each engine once:
// "duck" and "ddg" are OpenSERP's other names for DuckDuckGo.
func openserpEngines(order string) []string {
	var out []string
	for name := range strings.SplitSeq(strings.ToLower(order), ",") {
		name = strings.TrimSpace(name)
		if name == "duck" || name == "ddg" {
			name = "duckduckgo"
		}
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return strings.Split(DefaultOpenSERPEngines, ",")
	}
	return out
}

// Name is "openserp".
func (c *OpenSERPClient) Name() string { return EngineOpenSERP }

// Address is where the instance answers, without credentials the URL carries.
func (c *OpenSERPClient) Address() string { return limit.Endpoint(c.BaseURL) }

type openserpResult struct {
	Type    string `json:"type"` // organic, ad, …
	Engine  string `json:"engine"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// openserpAnswer is a search that some engine answered. Responded is a
// pointer to tell an absent list from an empty one: another server's JSON at
// this address would read as an answer with no results.
type openserpAnswer struct {
	Meta struct {
		Responded *[]string `json:"engines_responded"`
	} `json:"meta"`
	Results []openserpResult `json:"results"`
}

// Search runs query and returns each organic result with its snippet as
// Content and the engine that found it as Engine.
//
// Each engine is asked in a request of its own, in order, until one has a
// result a run can use; an ordinary search is one request. OpenSERP can walk
// a list itself, but it stops at an engine that succeeds with no result, and
// caches an answer under the list's names sorted: asked for Google and then
// DuckDuckGo, it served what it had cached for the opposite order.
func (c *OpenSERPClient) Search(ctx context.Context, query string) ([]SearchResult, error) {
	return c.search(ctx, query, nil)
}

// SearchIn is Search held to domains by the query's site: operators. An
// engine that ignores them and answers from elsewhere has found nothing here:
// its pages are dropped before it is decided whether to ask the next engine,
// since dropped later (inScope) they had kept that one from being asked.
func (c *OpenSERPClient) SearchIn(ctx context.Context, query string, domains []string) ([]SearchResult, error) {
	return c.search(ctx, query+" "+siteFilter(domains), domains)
}

func (c *OpenSERPClient) search(ctx context.Context, query string, domains []string) ([]SearchResult, error) {
	down := &enginesDownError{}
	unknown, empty, hidden := 0, false, false
	for _, engine := range c.Engines {
		ans, err := c.ask(ctx, query, engine)
		refused, ok := errors.AsType[*openserpRefused](err)
		switch {
		case ok:
			down.engines = append(down.engines, fmt.Sprintf("%s (%s)", engine, refused.why()))
			// Its word for a search site's own 429, reported as "blocked".
			down.limited = down.limited || strings.Contains(refused.Message, "rate_limited")
			continue
		case errors.Is(err, errNoSuchEngine):
			unknown++
			down.engines = append(down.engines, engine+" (not an engine of this OpenSERP)")
			continue
		case err != nil:
			return nil, &openserpError{err}
		}
		found, why, links := usableOpenSERP(ans.Results, domains)
		if len(found) > 0 {
			return capResults(found, c.ResultLimit), nil
		}
		empty, hidden = empty || !links, hidden || links
		down.silent = append(down.silent, engine+why)
	}
	if unknown == len(c.Engines) {
		return nil, &openserpError{fmt.Errorf("OpenSERP at %s: %w: %s", c.Address(), errNoSuchEngine, strings.Join(c.Engines, ", "))}
	}
	down.unsearched = !empty || hidden
	return nil, &openserpError{fmt.Errorf("OpenSERP at %s: %w", c.Address(), down)}
}

// ask is one request for engine's results.
func (c *OpenSERPClient) ask(ctx context.Context, query, engine string) (openserpAnswer, error) {
	var ans openserpAnswer
	err := c.get(ctx, "/mega/search", url.Values{"text": {query}, "mode": {"any"},
		"engines": {engine}, "limit": {strconv.Itoa(c.ResultLimit)}}, &ans)
	he, status := errors.AsType[*httpError](err)
	switch {
	case status && he.Code == http.StatusNotFound:
		// Another server, whose whole error page the message held.
		return ans, fmt.Errorf("OpenSERP at %s: %w (status 404)", c.Address(), errNotOpenSERP)
	case status:
		return ans, fmt.Errorf("OpenSERP at %s: %w", c.Address(), he)
	case notJSON(err):
		// A web page: another server's, or a proxy's own.
		return ans, fmt.Errorf("OpenSERP at %s: %w (not JSON)", c.Address(), errNotOpenSERP)
	case err != nil:
		return ans, err
	case ans.Meta.Responded == nil:
		return ans, fmt.Errorf("OpenSERP at %s: %w", c.Address(), errNotOpenSERP)
	}
	return ans, nil
}

// notJSON reports whether err is a body that is not the JSON asked for.
func notJSON(err error) bool {
	_, syntax := errors.AsType[*json.SyntaxError](err)
	_, shape := errors.AsType[*json.UnmarshalTypeError](err)
	return syntax || shape
}

// usableOpenSERP are the results a run can read, on domains when there are
// any. With none, why says what was dropped, in brackets, or is "" for an
// empty answer. Dropped are ads and the page's other blocks, and Google's
// google.com/goto links that OpenSERP could not resolve (links reports any):
// asked for without a browser those answer a page of Google's own, which was
// then read and cited as the source.
func usableOpenSERP(res []openserpResult, domains []string) (out []SearchResult, why string, links bool) {
	for _, r := range res {
		switch {
		case r.Type != "organic":
			why = " (nothing a run can read)"
		case googleGoto(r.URL):
			links = true
		case checkScrapeTarget(r.URL) != nil:
			// SearchTools drops it later: kept here, it stopped the search at
			// an engine that had nothing else.
			why = " (nothing a run can read)"
		case len(domains) > 0 && !InDomains(r.URL, domains):
			why = " (nothing on the sites asked for)"
		default:
			out = append(out, SearchResult{Title: r.Title, URL: r.URL, Content: r.Snippet, Engine: cmp.Or(r.Engine, EngineOpenSERP)})
		}
	}
	if links {
		why = " (only unresolved google.com/goto links)"
	}
	return out, why, links
}

// googleGoto reports whether raw is a Google redirect link, on google.com or
// a country's Google, or with no host: read without a browser (raw_requests),
// Google's page has them as "/goto?url=…", and OpenSERP passes them on so.
func googleGoto(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || strings.TrimRight(u.Path, "/") != "/goto" {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	return host == "" || strings.HasPrefix(host, "google.")
}

var (
	errNotOpenSERP  = errors.New("the answer is not an OpenSERP's")
	errNoSuchEngine = errors.New("it has none of the engines in openserp_engines")
)

// openserpRefused is the search engine asked failing, as OpenSERP reports it.
type openserpRefused struct {
	Code    string `json:"error"` // captcha_detected, blocked, search_timeout, …
	Message string `json:"message"`
}

func (e *openserpRefused) Error() string { return "the search engine failed: " + e.why() }

// why is the failure on one line: its code in words, then what the message
// adds to it.
func (e *openserpRefused) why() string {
	code := strings.ReplaceAll(e.Code, "_", " ")
	msg := strings.Join(strings.Fields(e.Message), " ")
	if msg == "" || strings.EqualFold(msg, code) {
		return code
	}
	return code + ": " + truncateUTF8(msg, maxEngineReason)
}

// openserpRefusal reads a failed answer whose body says that the search
// engine failed, or that OpenSERP has none by that name, and is nil for any
// other. An engine's CAPTCHA or block can come as a 429, which is the search
// site's verdict on this address and not OpenSERP's capacity: taken as one,
// it lowered the run's searches at once and saved that for a day (see
// refusals). A request_timeout is OpenSERP giving up on the engine; the next
// one may answer.
func openserpRefusal(body []byte) error {
	var data struct {
		openserpRefused
		Reason string `json:"reason"`
		Meta   struct {
			Errors []openserpRefused `json:"engine_errors"`
		} `json:"meta"`
	}
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	switch {
	case data.Reason == "NO_ENGINES":
		return errNoSuchEngine
	case len(data.Meta.Errors) > 0:
		return &data.Meta.Errors[0]
	case slices.Contains([]string{"captcha_detected", "blocked", "search_timeout", "request_timeout"}, data.Code):
		return &data.openserpRefused
	}
	return nil
}

// openserpError is a failed search of an OpenSERP. It says nothing of its
// own; it marks whose failure err is, for OpenSERPFix.
type openserpError struct{ err error }

func (e *openserpError) Error() string { return e.err.Error() }
func (e *openserpError) Unwrap() error { return e.err }

// OpenSERPFix is the next step after a failed search of an OpenSERP, by how
// it failed, or "" when err is not one.
func OpenSERPFix(err error) string {
	if _, ok := errors.AsType[*openserpError](err); !ok {
		return ""
	}
	_, down := errors.AsType[*enginesDownError](err)
	switch {
	case down:
		return "wait a few minutes and try again, name more engines in openserp_engines, or give OpenSERP a proxy (" + openserpDoc + ")"
	case errors.Is(err, errNoSuchEngine):
		return "set openserp_engines to engines this OpenSERP has, such as " + DefaultOpenSERPEngines
	case SearchStatus(err) == "unreachable":
		return "check that OpenSERP is running at that address (docker start openserp), or choose another: drsh setup search"
	}
	return "check that openserp_url (OPENSERP_URL) is an OpenSERP's address and that it searches (" + openserpDoc + ")"
}

const openserpDoc = ServicesDoc + "#using-openserp-instead-of-searxng"
