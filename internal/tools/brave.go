package tools

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// BraveURL is Brave's Search API.
const BraveURL = "https://api.search.brave.com/res/v1"

// braveMaxCount is the most web results Brave answers one request with.
const braveMaxCount = 20

// braveMaxQuery is the longest q Brave takes, in characters: a longer one
// is refused with 422, so a search scoped to many sites never ran.
const braveMaxQuery = 600

// BraveClient searches through Brave's own web index. Its answer is titles,
// URLs and snippets, not page text, so a run on Brave reads the pages with a
// scraper as one on SearXNG does; there is no Brave scraper.
//
// Brave takes no list of domains: a search scoped to some goes through the
// query's site: operators, which Brave honours (SearchIn).
type BraveClient struct {
	hostedClient
	ResultLimit int
}

// NewBraveClient creates a client for Brave at baseURL with apiKey.
func NewBraveClient(baseURL, apiKey string, timeout time.Duration) *BraveClient {
	c := newHostedClient("Brave", baseURL, apiKey, timeout, func(r *http.Request, key string) {
		r.Header.Set("X-Subscription-Token", key)
	})
	c.status = braveStatus
	c.answer = braveIsAnswer
	return &BraveClient{hostedClient: c, ResultLimit: 10}
}

// Name is "brave".
func (c *BraveClient) Name() string { return EngineBrave }

// Search runs query and returns each result with its snippets as Content.
func (c *BraveClient) Search(ctx context.Context, query string) ([]SearchResult, error) {
	var data struct {
		Web struct {
			Results []struct {
				Title         string   `json:"title"`
				URL           string   `json:"url"`
				Description   string   `json:"description"`
				ExtraSnippets []string `json:"extra_snippets"`
			} `json:"results"`
		} `json:"web"`
	}
	params := url.Values{
		"q":     {cutQuery(query, braveMaxQuery)},
		"count": {strconv.Itoa(min(max(c.ResultLimit, 1), braveMaxCount))},
		// Plain text: by default the snippets mark the query's words with
		// <strong>, which the relevance ranker and the prompts would read.
		"text_decorations": {"false"},
	}
	call := PaidCall{Service: EngineBrave}
	if err := admitPaid(ctx, call); err != nil {
		return nil, err
	}
	if err := c.get(ctx, "/web/search", params, &data); err != nil {
		return nil, err
	}
	paidDone(ctx, call)
	out := make([]SearchResult, 0, len(data.Web.Results))
	for _, r := range data.Web.Results {
		out = append(out, SearchResult{
			Title:   html.UnescapeString(r.Title),
			URL:     r.URL,
			Content: braveSnippet(r.Description, r.ExtraSnippets),
			Engine:  EngineBrave,
		})
	}
	return out, nil
}

// SearchIn runs query on domains only, through site: operators in the
// query. A list whose operators make the query longer than Brave takes is
// split across several searches, each under the limit, and their results
// joined. One that fails fails the whole search: kept as a success, the
// results of the sites before it read as all the list had.
func (c *BraveClient) SearchIn(ctx context.Context, query string, domains []string) ([]SearchResult, error) {
	if len(domains) == 0 {
		return c.Search(ctx, query)
	}
	var out []SearchResult
	seen := map[string]bool{}
	for i, q := range braveScoped(query, domains) {
		res, err := c.Search(ctx, q)
		if i > 0 && SearchStatus(err) == "rate-limited" {
			// The searches before it went out within the same second, and
			// Brave's per-second limit refused this one. Its window is one
			// second and it sends no Retry-After: one more try after it.
			if res, err = c.retry(ctx, q); err != nil {
				return nil, err
			}
		}
		if err != nil {
			return nil, err
		}
		for _, r := range res {
			if !seen[r.URL] {
				seen[r.URL] = true
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// braveRetryWait is how long a split search's refused part waits before it
// is sent again: Brave's per-second window. A test sets it to zero.
var braveRetryWait = time.Second

func (c *BraveClient) retry(ctx context.Context, q string) ([]SearchResult, error) {
	t := time.NewTimer(braveRetryWait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
	}
	return c.Search(ctx, q)
}

// braveScoped is query once for each group of domains whose site: operators
// fit with it in braveMaxQuery characters. The query is cut first to leave
// room for the longest one alone.
func braveScoped(query string, domains []string) []string {
	room := 0
	for _, d := range domains {
		room = max(room, utf8.RuneCountInString(siteFilter([]string{d}))+1)
	}
	query = cutQuery(query, braveMaxQuery-room)
	var out []string
	var group []string
	for _, d := range domains {
		next := append(append([]string(nil), group...), d)
		if len(group) > 0 && utf8.RuneCountInString(query+" "+siteFilter(next)) > braveMaxQuery {
			out = append(out, query+" "+siteFilter(group))
			next = []string{d}
		}
		group = next
	}
	return append(out, query+" "+siteFilter(group))
}

// cutQuery is q cut to at most max characters, at a word where it has one.
func cutQuery(q string, max int) string {
	if utf8.RuneCountInString(q) <= max {
		return q
	}
	r := []rune(q)[:max]
	if i := strings.LastIndex(string(r), " "); i > 0 {
		return strings.TrimSpace(string(r)[:i])
	}
	return string(r)
}

// braveSnippet is a result's description and the extra snippets plans that
// include them send, joined as Exa's highlights are: with no scraper they
// are all of the page a claim can be checked against.
func braveSnippet(desc string, extra []string) string {
	parts := make([]string, 0, 1+len(extra))
	for _, p := range append([]string{desc}, extra...) {
		if p = strings.TrimSpace(html.UnescapeString(p)); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " … ")
}

// Brave's error codes for a key out of requests: QUOTA_LIMITED is the plan's
// monthly quota, sent with 429 like its per-second limit; CREDIT_EXHAUSTED
// and USAGE_LIMIT_EXCEEDED (a cap the account set) come with 402.
var braveQuotaCodes = map[string]bool{
	"QUOTA_LIMITED": true, "CREDIT_EXHAUSTED": true, "USAGE_LIMIT_EXCEEDED": true,
}

// braveStatus reads Brave's error body, {"type":"ErrorResponse","error":
// {"code":...}}, for what its status leaves out. A monthly quota is a 402:
// read as the 429 it came with, it reported a busy moment that waiting out
// would fix, and a split search sent it again. A rejected key is a 401 whatever status
// carried it, so the run names the key rather than a refusal.
func braveStatus(code int, body string) int {
	var e struct {
		Error struct {
			Code string `json:"code"`
			Meta struct {
				QuotaLimit   int `json:"quota_limit"`
				QuotaCurrent int `json:"quota_current"`
			} `json:"meta"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &e) != nil {
		return code
	}
	m := e.Error.Meta
	switch c := strings.ToUpper(e.Error.Code); {
	case braveQuotaCodes[c]:
		return http.StatusPaymentRequired
	case strings.HasPrefix(c, "SUBSCRIPTION_TOKEN"):
		// An invalid key comes with 422.
		return http.StatusUnauthorized
	case code == http.StatusTooManyRequests && m.QuotaLimit > 0 && m.QuotaCurrent >= m.QuotaLimit:
		// Its rate-limit answer counts the month's requests too.
		return http.StatusPaymentRequired
	}
	return code
}

// braveIsAnswer reports whether b is Brave's answer to a search: an object
// of type "search". Its results sit under web, which Brave leaves out when
// it found nothing, so hasResults' top-level list never matched it, and no
// Brave search counted toward raising a lowered limit again.
func braveIsAnswer(b []byte) bool {
	var env struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(b, &env) == nil && env.Type == "search"
}
