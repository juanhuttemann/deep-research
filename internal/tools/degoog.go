package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// degoogIndex is the engine degoog itself is: the pages it saw in earlier
// searches, not the web. It is the one engine a new install has.
const degoogIndex = "Degoog"

// maxEngineReason bounds what an engine's own error adds to a message: it is
// written by a store extension, which can put a whole page in it.
const maxEngineReason = 160

// DegoogClient searches through a self-hosted degoog, which asks several web
// engines at once and merges their answers. It returns titles, URLs and
// snippets, not page text, so a scraper reads the pages as behind SearXNG. A
// search scoped to some domains goes through the query's site: operators
// (searchIn).
type DegoogClient struct {
	hostedClient
	ResultLimit int
}

// NewDegoogClient creates a client for the degoog at baseURL. apiKey is only
// needed by one whose search routes are protected; "" sends none.
func NewDegoogClient(baseURL, apiKey string, timeout time.Duration) *DegoogClient {
	return &DegoogClient{
		hostedClient: newHostedClient("degoog", strings.TrimSpace(baseURL), apiKey, timeout, func(r *http.Request, key string) {
			if key != "" {
				r.Header.Set("Authorization", "Bearer "+key)
			}
		}),
		ResultLimit: 10,
	}
}

// Name is "degoog".
func (c *DegoogClient) Name() string { return EngineDegoog }

// Address is where the instance answers, without credentials the URL carries.
func (c *DegoogClient) Address() string { return limit.Endpoint(c.BaseURL) }

// degoogTiming is how one of degoog's engines did on a query.
type degoogTiming struct {
	Name        string `json:"name"`
	ResultCount int    `json:"resultCount"`
	Status      string `json:"status"` // ok, rate_limited, blocked, interstitial, …
	ErrorReason string `json:"errorReason"`
}

// Search runs query and returns each result with its snippet as Content and
// the engine that found it as Engine.
func (c *DegoogClient) Search(ctx context.Context, query string) ([]SearchResult, error) {
	res, err := c.search(ctx, query)
	if err != nil {
		return nil, &degoogError{err: err, keyed: c.APIKey != ""}
	}
	return res, nil
}

func (c *DegoogClient) search(ctx context.Context, query string) ([]SearchResult, error) {
	// Pointers tell an absent list from an empty one: another server's JSON
	// at this address would read as a degoog with no engine.
	var data struct {
		Results *[]struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Source  string `json:"source"`
		} `json:"results"`
		Timings *[]degoogTiming `json:"engineTimings"`
	}
	if err := c.get(ctx, "/api/search", url.Values{"q": {query}}, &data); err != nil {
		if he, ok := errors.AsType[*httpError](err); ok && he.Code == http.StatusNotFound {
			// Another server, whose whole error page the message held.
			return nil, fmt.Errorf("degoog at %s: %w (status 404)", c.Address(), errNotDegoog)
		} else if ok {
			// Which degoog refused: a DEGOOG_URL can name another than the
			// one the reader has in mind.
			return nil, fmt.Errorf("degoog at %s: %w", c.Address(), he)
		}
		if m, ok := errors.AsType[*misread](err); ok {
			return nil, m.at("degoog at "+c.Address(), err, errNotDegoog)
		}
		return nil, err
	}
	if data.Results == nil || data.Timings == nil {
		return nil, fmt.Errorf("degoog at %s: %w", c.Address(), errNotDegoog)
	}
	out := make([]SearchResult, 0, len(*data.Results))
	for _, r := range *data.Results {
		out = append(out, SearchResult{Title: r.Title, URL: r.URL, Content: r.Snippet, Engine: cmp.Or(r.Source, EngineDegoog)})
	}
	if len(out) == 0 {
		if err := degoogEmpty(*data.Timings); err != nil {
			return nil, fmt.Errorf("degoog at %s: %w", c.Address(), err)
		}
	}
	return capResults(out, c.ResultLimit), nil
}

var (
	errNotDegoog   = errors.New("the answer is not a degoog's")
	errNoWebEngine = errors.New("no web engine is installed or switched on")
)

// degoogEmpty is why a search came back empty, or nil when its engines did
// find pages and the instance's own domain rules dropped them.
//
// An engine that says ok with no results is not taken at its word: in a
// burst DuckDuckGo said so for queries that have results, being refused. Read
// as an answer, it told a run that nothing on the web matched, and the
// --domains check that a site is not indexed. When not even one said so, no
// engine searched, and that check must not conclude anything (unsearched).
func degoogEmpty(timings []degoogTiming) error {
	e := &enginesDownError{}
	web := false
	for _, t := range timings {
		if t.Name == degoogIndex {
			continue
		}
		web = true
		switch {
		case t.ResultCount > 0:
			return nil
		case t.Status == "" || t.Status == "ok":
			e.silent = append(e.silent, t.Name)
		default:
			e.engines = append(e.engines, fmt.Sprintf("%s (%s)", t.Name, t.why()))
			e.limited = e.limited || t.Status == "rate_limited"
			if slices.Contains([]string{"blocked", "captcha", "interstitial"}, t.Status) {
				e.refused++
			}
		}
	}
	if !web {
		return errNoWebEngine
	}
	e.unsearched = len(e.silent) == 0
	return e
}

// why is an engine's failure on one line: its status, then what it said.
func (t degoogTiming) why() string {
	status := strings.ReplaceAll(t.Status, "_", " ")
	reason := strings.Join(strings.Fields(t.ErrorReason), " ")
	if reason == "" {
		return status
	}
	return status + ": " + truncateUTF8(reason, maxEngineReason)
}

// degoogError is a failed search of a degoog. It says nothing of its own; it
// marks whose failure err is, and whether a key was sent, for DegoogFix.
type degoogError struct {
	err   error
	keyed bool
}

func (e *degoogError) Error() string { return e.err.Error() }
func (e *degoogError) Unwrap() error { return e.err }

// DegoogNeedsKey reports whether err is a degoog refusing a search for want
// of its API key, or for a wrong one. Public degoog pools never ask the user
// for an API key.
func DegoogNeedsKey(err error) bool {
	if pe, ok := errors.AsType[*poolError](err); ok && pe.public {
		return false
	}
	_, ok := errors.AsType[*degoogError](err)
	return ok && SearchStatus(err) == "unauthorized"
}

// DegoogFix is the next step after a failed search of a degoog, by how it
// failed, or "" when err is not one. Doctor and a stopped run both give it.
func DegoogFix(err error) string {
	if pe, ok := errors.AsType[*poolError](err); ok && pe.public {
		return ""
	}
	de, ok := errors.AsType[*degoogError](err)
	if !ok {
		return ""
	}
	_, down := errors.AsType[*enginesDownError](err)
	switch status := SearchStatus(err); {
	case errors.Is(err, errNoWebEngine):
		return "install a web engine in degoog: Settings, Store, Engines (" + degoogDoc + ")"
	case down:
		return "wait a few minutes, or install more engines in degoog (Settings, Store, Engines): they cover for each other"
	case status == "unreachable":
		return "check that degoog is running at that address (docker start degoog), or choose another: drsh setup search"
	case status == "unauthorized" && de.keyed:
		return "degoog did not take the API key: copy it again from its Settings, Server, API key into drsh setup search"
	case status == "unauthorized":
		// A DEGOOG_API_KEY that is set and was not sent is one setup keeps for
		// the address before this one.
		return "this degoog asks for an API key: copy it from its Settings, Server, API key into drsh setup search. If DEGOOG_API_KEY is set, it is kept for the degoog used before this one; drsh logout degoog lets it go here"
	case status == "rate-limited":
		return "degoog's own rate limit refused the search: wait, or raise it in its Settings, Server, Rate limit"
	}
	return "check that degoog_url (DEGOOG_URL) is a degoog's address and that its page searches"
}

const degoogDoc = ServicesDoc + "#using-degoog-instead-of-searxng"
