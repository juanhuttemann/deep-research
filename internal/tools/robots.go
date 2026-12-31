package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// userAgent is what the built-in reader calls itself, and robotsAgent the
// name in it that a robots.txt group is matched against.
const (
	robotsAgent = "deep-research-agent"
	userAgent   = robotsAgent + "/1.0"
)

const (
	// robotsWait is how long a site has to answer for its robots.txt.
	robotsWait = 5 * time.Second
	// robotsLimit is how much of a robots.txt is read, the least RFC 9309
	// has a crawler read.
	robotsLimit = 500 << 10
	// robotsTTL is how long one is kept, and robotsRetry how long the lack of
	// one a site failed to give: asked for again at every page, a site that
	// never answers would cost each of them robotsWait.
	robotsTTL   = time.Hour
	robotsRetry = 5 * time.Minute
)

// errRobots is a page its site's robots.txt disallows, under respect_robots.
var errRobots = errors.New("disallowed by the site's robots.txt (respect_robots)")

// CodeRobots is the signal of a page not fetched because of errRobots.
const CodeRobots = "robots"

// siteRobots is the cache every built-in reader in the process shares, as they
// share pageHosts.
var siteRobots = &robotsCache{}

// robotsCache keeps each origin's robots.txt, by origin and domain list.
type robotsCache struct {
	mu    sync.Mutex
	sites map[string]*robotsEntry
}

// robotsEntry is one origin's; rules and expires are set once done is closed.
type robotsEntry struct {
	done    chan struct{}
	rules   *robotsRules
	expires time.Time
}

func (e *robotsEntry) expired(now time.Time) bool {
	select {
	case <-e.done:
		return !now.Before(e.expires)
	default:
		return false
	}
}

// rules are u's origin's, fetched with get when they are not in the cache.
// Pages that ask at once share the fetch, which a page that gives up does not
// end for the rest. The only error is ctx's: a robots.txt that cannot be had
// allows everything.
//
// Reads held to different domain lists (WithRedirectScope) are kept apart: one
// list can refuse the redirect another follows to the rules.
func (c *robotsCache) rules(ctx context.Context, u *url.URL, get func(context.Context, string) (*robotsRules, error)) (*robotsRules, error) {
	origin := strings.ToLower(u.Scheme + "://" + u.Host)
	key := origin + " " + strings.Join(redirectScope(ctx), " ")
	c.mu.Lock()
	e := c.sites[key]
	if e == nil || e.expired(time.Now()) {
		c.forgetExpiredLocked()
		e = &robotsEntry{done: make(chan struct{})}
		c.sites[key] = e
		go func() {
			rules, err := get(context.WithoutCancel(ctx), origin+"/robots.txt")
			keep := robotsTTL
			if err != nil {
				rules, keep = &robotsRules{}, robotsRetry
			}
			e.rules, e.expires = rules, time.Now().Add(keep)
			close(e.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.rules, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *robotsCache) forgetExpiredLocked() {
	if c.sites == nil {
		c.sites = map[string]*robotsEntry{}
	}
	now := time.Now()
	for key, e := range c.sites {
		if e.expired(now) {
			delete(c.sites, key)
		}
	}
}

// fetchRobots reads a robots.txt. A 4xx means the site has none, which allows
// everything (RFC 9309, 2.3.1.3). A 5xx is an error, and so allows it too,
// where the RFC would have a crawler stay away: a reader of a few pages a
// person asked for should not lose a site to one broken file.
//
// Its time is robotsWait, not counting waits for a turn: counted, a robots.txt
// kept waiting by its host's other fetches would have been taken for missing
// and the pages it disallows read.
func (c *DirectClient) fetchRobots(ctx context.Context, address string) (*robotsRules, error) {
	clock := &readClock{start: time.Now(), limit: robotsWait}
	if t := c.HTTPClient.Timeout; t > 0 {
		clock.limit = min(clock.limit, t)
	}
	resp, err := c.get(ctx, address, "", clock, c.hostTurn)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, &httpError{Code: resp.StatusCode}
	case resp.StatusCode != http.StatusOK:
		return &robotsRules{}, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, robotsLimit))
	if err != nil {
		return nil, err
	}
	return parseRobots(string(body)), nil
}

// robotsFor says whether u may be read and how far apart its host's fetches
// are to start: errRobots, or ctx's error. With respect_robots off nothing is
// asked and everything may be read.
func (c *DirectClient) robotsFor(ctx context.Context, u *url.URL) (time.Duration, error) {
	if !c.RespectRobots {
		return 0, nil
	}
	cache := c.robots
	if cache == nil {
		cache = siteRobots
	}
	rules, err := cache.rules(ctx, u, c.fetchRobots)
	if err != nil {
		return 0, err
	}
	if !rules.allows(u) {
		return 0, fmt.Errorf("%w: %s", errRobots, u.Host)
	}
	return rules.delay, nil
}

// robotsRules are the rules a robots.txt has for this reader. The zero value
// allows everything.
type robotsRules struct {
	rules []robotsRule
	delay time.Duration
}

type robotsRule struct {
	allow bool
	path  string // normalized, its * and closing $ kept
}

// parseRobots reads the groups that name this reader, or those for every
// crawler (*) when none does. Groups for the same crawler are one (RFC 9309,
// 2.2.1).
func parseRobots(body string) *robotsRules {
	var own, all robotsRules
	named := false
	// The groups the lines being read belong to. A user-agent line after a
	// rule opens a new group; ones in a row share theirs.
	forOwn, forAll, inRules := false, false, false
	for line := range strings.Lines(strings.TrimPrefix(body, "\ufeff")) {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		if key == "user-agent" {
			if inRules {
				forOwn, forAll, inRules = false, false, false
			}
			name, _, _ := strings.Cut(value, "/")
			if strings.EqualFold(strings.TrimSpace(name), robotsAgent) {
				forOwn, named = true, true
			}
			forAll = forAll || name == "*"
			continue
		}
		if key != "allow" && key != "disallow" && key != "crawl-delay" {
			continue // Sitemap and the like belong to no group
		}
		inRules = true
		if forOwn {
			own.add(key, value)
		}
		if forAll {
			all.add(key, value)
		}
	}
	if named {
		return &own
	}
	return &all
}

func (r *robotsRules) add(key, value string) {
	if key == "crawl-delay" {
		if secs, err := strconv.ParseFloat(value, 64); err == nil && secs > 0 && !math.IsInf(secs, 0) {
			// Capped before the conversion, which a huge number overflows.
			d := time.Duration(min(secs, maxHostWait.Seconds()) * float64(time.Second))
			r.delay = max(r.delay, d)
		}
		return
	}
	// "Disallow:" with no path disallows nothing.
	if value != "" {
		r.rules = append(r.rules, robotsRule{allow: key == "allow", path: normalizeRobotsPath(value)})
	}
}

// allows reports whether u may be read: the longest rule that matches it
// decides, an allow over a disallow of the same length.
func (r *robotsRules) allows(u *url.URL) bool {
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	path = normalizeRobotsPath(path)
	allowed, longest := true, -1
	for _, rule := range r.rules {
		if n := len(rule.path); (n > longest || n == longest && rule.allow) && matchRobotsPath(rule.path, path) {
			allowed, longest = rule.allow, n
		}
	}
	return allowed
}

// matchRobotsPath reports whether pattern matches the start of path, * being
// any characters and a closing $ the path's end. Each piece between stars is
// taken at its first place, so a pattern of many stars costs no backtracking.
func matchRobotsPath(pattern, path string) bool {
	pattern, toEnd := strings.CutSuffix(pattern, "$")
	pieces := strings.Split(pattern, "*")
	rest, ok := strings.CutPrefix(path, pieces[0])
	if !ok {
		return false
	}
	if len(pieces) == 1 {
		return !toEnd || rest == ""
	}
	last := len(pieces) - 1
	for _, piece := range pieces[1:last] {
		if _, rest, ok = strings.Cut(rest, piece); !ok {
			return false
		}
	}
	if toEnd {
		return strings.HasSuffix(rest, pieces[last])
	}
	return strings.Contains(rest, pieces[last])
}

// normalizeRobotsPath writes a path one way, so that a rule and an address
// that escape it differently compare equal: characters outside ASCII escaped,
// escaped letters, digits and -._~ plain, escapes in capitals.
func normalizeRobotsPath(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c, escaped := s[i], false
		if c == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				c, escaped = byte(n), true
				i += 2
			}
		}
		if c <= ' ' || c >= 0x7f || escaped && !unreservedByte(c) {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&15])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func unreservedByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0
}
