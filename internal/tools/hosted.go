package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// hostedTimeout bounds one request to a hosted search or extract API. A
// search with page text attached is one request for ten pages, and both
// services answer it in a few seconds; an extract that misses their cache
// crawls the page live, which Firecrawl is given a minute for.
const hostedTimeout = scrapeWait

// hostedContentLimit caps a page's text from a hosted engine, as
// FirecrawlClient.ContentLimit caps a scrape and for the same reason: the
// prompts take the passages that match the query, wherever they sit.
const hostedContentLimit = 40000

// hostedBodyLimit bounds a response read. A search that returns ten pages'
// text is well past the 2 MB a single scrape is allowed, and Tavily does not
// cap raw_content on its side.
const hostedBodyLimit = 16 * 1024 * 1024

// maxJSONString is the most of one string a response decode keeps (see
// cappedJSON): far past any page limit here, which is applied after.
const maxJSONString = 1 << 20

// Tavily's own statuses for a key out of credits: 432 is the plan's limit,
// 433 the pay-as-you-go cap the account set.
const (
	tavilyPlanLimit = 432
	tavilyKeyLimit  = 433
)

// hostedClient is what Exa, Tavily, Brave and a self-hosted degoog or
// OpenSERP share: a request, with a key where there is one, whose failures
// are classified the same way as SearXNG's and Firecrawl's.
type hostedClient struct {
	service    string
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	setAuth    func(req *http.Request, key string)
	// status maps a failed answer's status and body to the status drsh
	// reads it as, for a service whose status alone does not say (Brave
	// answers both its per-second limit and its monthly quota with 429).
	// Nil keeps the status.
	status func(code int, body string) int
	// refusal reads a failed answer's body for what its status does not say,
	// and is nil when there is nothing more (OpenSERP names the search
	// engines that failed). Such an answer is no 429 to the search limit,
	// whatever its status. Nil reads none.
	refusal func(body []byte) error
	// answer reports whether a 2xx body is a search's answer, which the
	// run's search limit counts as a success. Nil is hasResults, the
	// top-level results list Exa and Tavily answer with.
	answer func(b []byte) bool
}

func newHostedClient(service, baseURL, apiKey string, timeout time.Duration, setAuth func(*http.Request, string)) hostedClient {
	if timeout <= 0 {
		timeout = hostedTimeout
	}
	return hostedClient{
		service: service,
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  strings.TrimSpace(apiKey),
		// No redirect is followed. Go drops Authorization on a redirect to
		// another host but not Exa's x-api-key, and neither API redirects:
		// a 3xx here is a proxy or a portal, and reads as the failure it is.
		HTTPClient: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		setAuth: setAuth,
	}
}

// post sends body to path as JSON and decodes the answer into out.
func (c *hostedClient) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("create %s request: %w", c.service, err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.send(req, out)
}

// get asks path with params and decodes the answer into out.
func (c *hostedClient) get(ctx context.Context, path string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+path+"?"+params.Encode(), nil)
	if err != nil {
		return fmt.Errorf("create %s request: %w", c.service, err)
	}
	req.Header.Set("Accept", "application/json")
	return c.send(req, out)
}

func (c *hostedClient) send(req *http.Request, out any) error {
	ctx := req.Context()
	req.Header.Set("User-Agent", "deep-research-agent/1.0")
	c.setAuth(req, c.APIKey)
	if err := admitRequest(ctx); err != nil { // a search's one request
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		if reason, ok := DialFailure(err); ok {
			return &unreachableError{service: c.service, url: limit.Endpoint(c.BaseURL), reason: reason, err: err}
		}
		return fmt.Errorf("%s request failed: %w", c.service, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if c.status == nil && c.refusal == nil {
			// The status says it all: a 429's pause starts now, before a
			// slow error body holds back the searches it should stop.
			sawResponse(ctx, resp)
			_, err := c.failed(resp)
			return err
		}
		code, err := c.failed(resp)
		// The limit sees the status the body says, not the one sent: Brave's
		// spent monthly quota comes as a 429, and taken as one it cut the
		// run's searches and saved that cut for a day, when fewer searches
		// at once would not bring the quota back. OpenSERP sends a search
		// site's CAPTCHA as one too.
		seen := *resp
		seen.StatusCode = code
		sawResponse(ctx, &seen)
		return err
	}
	sawResponse(ctx, resp)
	b, err := readJSON(resp.Body, maxJSONString, hostedBodyLimit, out)
	if err != nil {
		return &misread{err: fmt.Errorf("decode %s response: %w", c.service, err), kind: kindOfBody(b, err)}
	}
	answer := c.answer
	if answer == nil {
		answer = hasResults
	}
	if answer(b) { // a search's answer; a page read has no limit to tell
		readAnswer(ctx)
	}
	return nil
}

// failed reads a failed answer into its error. A service whose status alone
// does not say what failed (status) has its body read past what the error
// shows: Brave's says what its 429 is at the end of a body that already runs
// to 341 bytes. Any other is read no further than shown, so a body that
// never ends holds the failure no longer than its first 512 bytes take.
//
// It returns the status drsh reads the answer as, with the error.
func (c *hostedClient) failed(resp *http.Response) (int, error) {
	read := int64(512)
	switch {
	case c.refusal != nil:
		read = openserpErrorBody
	case c.status != nil:
		read = 4096
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, read))
	if c.refusal != nil {
		if err := c.refusal(msg); err != nil {
			return http.StatusBadGateway, fmt.Errorf("%s: %w", c.service, err)
		}
	}
	body := strings.TrimSpace(string(msg))
	code := resp.StatusCode
	if c.status != nil {
		code = c.status(code, body)
	}
	return code, fmt.Errorf("%s: %w", c.service, &httpError{Code: code, Body: truncateUTF8(body, 512), Keyed: true, Service: true})
}

// cappedJSON is r, a JSON document, with every string in it cut to max
// bytes, and what is left read to at most limit bytes. A page is cut to its
// limit only once decoded, and a body past the read limit failed the decode
// whole: one huge raw_content lost a search all ten of its results, one huge
// page its scrape. Cut on the way in, the document stays whole, and limit
// bounds only the rest of it; a cut through a character decodes as U+FFFD,
// which the page limit cuts off anyway.
func cappedJSON(r io.Reader, max, limit int64) io.Reader {
	return io.LimitReader(&stringCapper{r: r, max: max}, limit)
}

// stringCapper is cappedJSON's reader. esc is the bytes of an escape still
// to come, -1 for the one after its backslash; an escape is kept or dropped
// whole, so a cut never leaves half of one.
type stringCapper struct {
	r        io.Reader
	max, n   int64
	in, kept bool
	esc      int
}

func (c *stringCapper) Read(p []byte) (int, error) {
	for {
		n, err := c.r.Read(p)
		w := 0
		for _, b := range p[:n] {
			if c.keep(b) {
				p[w] = b
				w++
			}
		}
		if w > 0 || err != nil {
			return w, err
		}
	}
}

func (c *stringCapper) keep(b byte) bool {
	switch {
	case !c.in:
		c.in, c.n = b == '"', 0
		return true
	case c.esc == -1:
		c.esc = 0
		if b == 'u' {
			c.esc = 4
		}
		return c.kept
	case c.esc > 0:
		c.esc--
		return c.kept
	case b == '"':
		c.in = false
		return true
	case b == '\\':
		c.esc, c.kept = -1, c.n < c.max
		c.n += 2
		return c.kept
	}
	c.n++
	return c.n <= c.max
}
