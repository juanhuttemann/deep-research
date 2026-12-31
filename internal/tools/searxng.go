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
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/html"
)

// SearxSpaceURL is the public SearXNG instance list "auto" discovers from.
const SearxSpaceURL = "https://searx.space/data/instances.json"

// maxAutoInstances bounds how many discovered instances a query may try.
// Public instances are donated capacity; a query that fails everywhere should
// give up rather than walk the whole list.
const maxAutoInstances = 10

// maxSearchTimeout caps one request to one instance. SearXNG answers within
// its own engine timeouts or not at all, and with several instances to try, a
// dead one must not hold a query for the model call's two minutes.
const maxSearchTimeout = 30 * time.Second

// A query may try multiple instances, but slow ones must not multiply its
// wall time by the full candidate count. One minute allows two full request
// timeouts and covers discovery and JSON/HTML fallback under one deadline.
const maxQueryTimeout = 2 * maxSearchTimeout

// An instance in a pool that refused a query rests before it is asked again.
// Without this every query walked the whole list: once public instances
// started answering with challenges, each search spent its full deadline
// (one slow instance alone holds a request timeout) relearning that all ten
// refuse. A challenge, a 403 or an address that does not answer is how that
// instance treats this client and outlasts a run, so it rests long; a limiter
// or a timeout is load, and passes.
const (
	refusalRest = 10 * time.Minute
	loadRest    = 2 * time.Minute
)

// errChallenge marks an instance that answered with a bot challenge instead
// of results.
var errChallenge = errors.New("bot challenge instead of results")

// errNotSearXNG is what errChallenge is in a search with fallbacks when the page
// is another server's (inChain).
var errNotSearXNG = errors.New("the answer is not a SearXNG's")

// errNotJSON marks a JSON request answered with something else.
var errNotJSON = errors.New("response is not JSON")

// SearXNGClient searches one or more SearXNG instances. With several, a query
// goes to the instance that answered last and moves on when one refuses; an
// instance that refuses the JSON API is read through its HTML page instead.
type SearXNGClient struct {
	HTTPClient  *http.Client
	ResultLimit int
	// Public marks the instances as third parties' donated capacity, whose
	// refusal the run explains differently from the reader's own servers
	// failing. "auto" sets it.
	Public bool

	// badList is set when the address reads as one that a comma in its
	// password or query cut into pieces (splitList).
	badList bool

	mu        sync.Mutex
	instances []*searxInstance
	// now is the clock rest periods are measured on; nil is time.Now.
	now func() time.Time
	// Discovery is cached only after success, so a transient failure or a
	// cancelled query cannot poison every later search in the run.
	discover func(ctx context.Context) ([]string, error)
	// discovering is the discovery under way, if any: the queries that
	// arrive while it runs wait for it rather than each starting their own.
	discovering *discovery
}

// discovery is one attempt at the public instance list, shared by every
// query that asks while it runs.
type discovery struct {
	done chan struct{}
	err  error
}

type searxInstance struct {
	url string
	// html is set once the instance refused format=json. The JSON API is off
	// by default and most public instances never enable it, but their HTML
	// page serves the same results.
	html atomic.Bool

	mu sync.Mutex
	// restUntil is when the instance may be asked again after refusing, and
	// refusal what it said, so a query that skips it can still say why.
	restUntil time.Time
	refusal   error
}

// resting reports the refusal that still benches the instance at now, if any.
func (in *searxInstance) resting(now time.Time) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	if now.Before(in.restUntil) {
		return in.refusal
	}
	return nil
}

func (in *searxInstance) rest(now time.Time, err error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.restUntil, in.refusal = now.Add(restFor(err)), err
}

// restFor is how long an instance of a pool that failed with err rests.
func restFor(err error) time.Duration {
	switch SearchStatus(err) {
	case "challenge", "blocked", "unreachable":
		return refusalRest
	}
	return loadRest
}

// NewSearXNGClient creates a client for baseURL: one instance, a
// comma-separated list, or "auto" for public instances listed on searx.space.
func NewSearXNGClient(baseURL string, timeout time.Duration) *SearXNGClient {
	if timeout <= 0 || timeout > maxSearchTimeout {
		timeout = maxSearchTimeout
	}
	c := &SearXNGClient{HTTPClient: &http.Client{Timeout: timeout}, ResultLimit: 10}
	if strings.EqualFold(strings.TrimSpace(baseURL), "auto") {
		c.Public = true
		c.discover = func(ctx context.Context) ([]string, error) {
			return DiscoverInstances(ctx, c.HTTPClient, SearxSpaceURL)
		}
		return c
	}
	c.badList = splitList(baseURL)
	for u := range strings.SplitSeq(baseURL, ",") {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			c.instances = append(c.instances, &searxInstance{url: u})
		}
	}
	return c
}

// splitList reports whether baseURL reads as one address whose password or
// query holds a comma, not as a list: a part is no address of its own.
func splitList(baseURL string) bool {
	if !strings.ContainsAny(baseURL, "@?") {
		return false
	}
	for u := range strings.SplitSeq(baseURL, ",") {
		if u = strings.TrimSpace(u); u != "" && !strings.Contains(u, "://") {
			return strings.Contains(baseURL, ",")
		}
	}
	return false
}

// shown is the instance at u as messages name it, without the credentials
// its address can carry, or its path: they reach the terminal, a CI log and a run's saved
// record.
func (c *SearXNGClient) shown(u string) string {
	if c.badList {
		return BadAddress
	}
	return ServiceAddress(u)
}

// Search runs query on the first instance that answers.
func (c *SearXNGClient) Search(ctx context.Context, query string) ([]SearchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, maxQueryTimeout)
	defer cancel()
	insts, err := c.candidates(ctx)
	if err != nil {
		return nil, err
	}
	// A single instance is the reader's own server: benching it would turn a
	// restart into minutes of searches that never ask.
	pool := len(insts) > 1
	failed := &poolError{total: len(insts), public: c.Public}
	// An answer with no results is kept only until another instance has
	// results: taken as a success and preferred, an instance answering
	// every query empty was asked first for the rest of the run, and a
	// healthy one behind it never.
	var empty []SearchResult
	answered := false
	for _, in := range insts {
		if why := in.resting(c.clock()); pool && why != nil {
			failed.skipped++
			failed.add(c.shown(in.url), fmt.Errorf("%s: %w", c.shown(in.url), why))
			continue
		}
		res, err := c.searchOne(c.readyFor(ctx, in, pool), in, query)
		if failed.benched(c.shown(in.url), err) {
			continue
		}
		if err == nil && (len(res) > 0 || !pool) {
			c.prefer(in)
			return res, nil
		}
		if err == nil {
			empty, answered = res, true
			continue
		}
		if pe, paused := errors.AsType[*pausedError](err); paused {
			// One limit covers every instance: none is asked during a pause.
			if answered {
				return empty, nil
			}
			return nil, pe.afterPool(failed)
		}
		if ctx.Err() != nil {
			// The query's deadline, not the instance's answer.
			failed.add(c.shown(in.url), fmt.Errorf("%s: %w", c.shown(in.url), err))
			break
		}
		failed.add(c.shown(in.url), c.failed(ctx, in, pool, err))
	}
	if answered {
		return empty, nil
	}
	return nil, failed.one()
}

// one is e, or the failure of the only instance, asked, as it came.
func (e *poolError) one() error {
	if len(e.errs) == 1 && e.skipped == 0 {
		return e.errs[0]
	}
	return e
}

// afterPool is e, with what the instances of a pool answered before it.
func (e *pausedError) afterPool(p *poolError) error {
	said := make([]string, len(p.errs))
	for i, err := range p.errs {
		said[i] = err.Error()
	}
	return &pausedError{left: e.left, public: p.public, after: strings.Join(said, "; ")}
}

// benchedError is a pool member another query benched while this one waited
// to send to it (WithReady): no request went out.
type benchedError struct{ why error }

func (e *benchedError) Error() string { return "resting: " + e.why.Error() }
func (e *benchedError) Unwrap() error { return e.why }

// readyFor is ctx with in's requests sent only while it is not resting, for
// a pool: one benched by another query while this one waited its turn is
// skipped as a resting one is, never asked.
func (c *SearXNGClient) readyFor(ctx context.Context, in *searxInstance, pool bool) context.Context {
	if !pool {
		return ctx
	}
	ctx = context.WithValue(ctx, benchKey{}, func(err error) { in.rest(c.clock(), err) })
	return WithReady(ctx, func(send func() bool) (bool, error) {
		return in.dispatch(c.clock(), send)
	})
}

// dispatch decides, under in's lock, whether a request goes to in: never
// while it rests at now (benchedError), else as send decides. A rest set
// first stops it; one set after it was sent rests in for the next query.
// The request itself goes out after, outside the lock.
func (in *searxInstance) dispatch(now time.Time, send func() bool) (bool, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if now.Before(in.restUntil) {
		return false, &benchedError{why: in.refusal}
	}
	return send(), nil
}

type benchKey struct{}

// benchNow rests ctx's pool instance (readyFor) at once, for a 429 to its
// HTML page, the last request this query makes to it, and reports whether
// it did (not outside a pool). Rested only once the
// query was over, after its error body had been read, it took new requests
// while that body was still open: another query that queued behind the
// 429's pause found it free when the pause ended, and got a 429 of its own.
func benchNow(ctx context.Context, err error) bool {
	bench, ok := ctx.Value(benchKey{}).(func(error))
	if ok && bench != nil {
		bench(err)
	}
	return ok && bench != nil
}

// restedAlready is an instance that refused this query, whose rest is
// already set: by another query, which benched it before this one's HTML
// page could be asked after its JSON request was refused, or by this
// refusal's own headers (benchNow). A failure of this query; rested again
// for it, the tail of an old answer replaced a newer, longer rest another
// query had set meanwhile.
type restedAlready struct{ err error }

func (e *restedAlready) Error() string { return e.err.Error() }
func (e *restedAlready) Unwrap() error { return e.err }

// benched records err, when another query benched the instance shown as at
// while this one waited to send to it, and reports whether it did: as a skip
// if this query sent it nothing, else as this query's failure, without resting it again.
func (e *poolError) benched(at string, err error) bool {
	if ab, ok := errors.AsType[*restedAlready](err); ok {
		e.add(at, fmt.Errorf("%s: %w", at, ab.err))
		return true
	}
	be, ok := errors.AsType[*benchedError](err)
	if ok {
		e.skipped++
		e.add(at, fmt.Errorf("%s: %w", at, be.why))
	}
	return ok
}

// failed rests an instance of a pool that failed a query with err, and
// returns err naming the instance.
//
// An instance that answered with no results and its upstream engines down
// is not rested: its own service answered, as one with an empty answer
// does, and the next query may reach engines that work. Rested, one
// unindexed site: probe benched the whole pool, so the --domains check's
// retry and its canary asked no instance, and a site no engine indexes
// stayed "search-failed" where a lone instance called it unindexed.
//
// In a search with fallbacks it rests for what that search takes err as
// (inChain): an outage rested as the challenge it reads as kept the pool, and
// the run, off it for ten minutes instead of two.
func (c *SearXNGClient) failed(ctx context.Context, in *searxInstance, pool bool, err error) error {
	if taken := inChain(err); inFallbacks(ctx) && taken != err {
		if pool {
			in.rest(c.clock(), taken)
		}
		return taken // it names the instance
	}
	ed, down := errors.AsType[*enginesDownError](err)
	if pool && !down {
		in.rest(c.clock(), err)
	}
	if down {
		ed.public = c.Public
	}
	// An unreachable instance already names itself.
	if _, named := errors.AsType[*unreachableError](err); !named {
		err = fmt.Errorf("%s: %w", c.shown(in.url), err)
	}
	return err
}

func (c *SearXNGClient) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// poolError is a query every instance of a pool failed. Its message counts
// the failures by kind: the instances' own errors joined made a wall of ten
// URLs, challenge scripts and timeouts in which the one fact the reader needs
// — the public instances refuse this client — was lost. Unwrap keeps every
// instance's error for errors.Is and SearchStatus. The reader's own instances
// are named where the counts would not tell which one to see to (byInstance).
type poolError struct {
	total, skipped int
	public         bool
	engine         string
	errs           []error
	at             []string // the address of each of errs, as messages show it
}

// add records err as the failure of the instance shown as at.
func (e *poolError) add(at string, err error) {
	e.at, e.errs = append(e.at, at), append(e.errs, err)
}

func (e *poolError) Error() string {
	counts := map[string]int{}
	var kinds []string
	for _, err := range e.errs {
		k := failureKind(err)
		if counts[k] == 0 {
			kinds = append(kinds, k)
		}
		counts[k]++
	}
	slices.SortStableFunc(kinds, func(a, b string) int { return cmp.Compare(counts[b], counts[a]) })
	parts := make([]string, len(kinds))
	for i, k := range kinds {
		parts[i] = fmt.Sprintf("%d %s", counts[k], k)
	}
	eng := cmp.Or(e.engine, "SearXNG")
	who := eng + " instances"
	if e.public {
		who = "public " + eng + " instances"
	}
	summary := strings.Join(parts, ", ")
	if !e.public && e.onlyEnginesDown() {
		// The reader's own instances are all up: counted as "2 rate-limited",
		// they read as the ones refusing, and no engine was named.
		summary = "no results, and their engines did not answer: " + strings.Join(e.downEngines(), ", ")
	} else if each := e.byInstance(); each != "" {
		summary = each
	}
	// A query that asked nothing did not fail anywhere: saying "all failed"
	// for it read as ten fresh refusals each time.
	if e.skipped == e.total {
		return fmt.Sprintf("not searched: every one of %d %s refused within the last minutes (%s)", e.total, who, summary)
	}
	msg := fmt.Sprintf("all %d %s failed: %s", e.total, who, summary)
	if len(e.errs) < e.total {
		// The query's deadline ended the walk: "all ten failed" over three
		// counted failures claimed refusals from instances never asked.
		msg = fmt.Sprintf("%d of %d %s failed before the query's deadline: %s", len(e.errs), e.total, who, summary)
	}
	if e.skipped > 0 {
		msg += fmt.Sprintf(" (%d not asked again, having refused within the last minutes)", e.skipped)
	}
	return msg
}

func (e *poolError) Unwrap() []error { return e.errs }

// byInstance is each of the reader's own instances with its failure, or ""
// where the counts say as much: for the public pool, and for instances that
// all failed alike. Unreachable ones are named even then, since the next step
// is to start the one at that address.
func (e *poolError) byInstance() string {
	if e.public || len(e.at) != len(e.errs) {
		return ""
	}
	parts, differ := make([]string, len(e.errs)), len(e.unreachable()) > 0
	first := ""
	for i, err := range e.errs {
		how := instanceFailure(e.at[i], err)
		if i == 0 {
			first = how
		}
		differ = differ || how != first
		parts[i] = e.at[i] + ": " + how
	}
	if !differ {
		return ""
	}
	return strings.Join(parts, "; ")
}

// unreachable are the addresses of the instances nothing answered at.
func (e *poolError) unreachable() []string {
	var out []string
	for i, err := range e.errs {
		if _, ok := errors.AsType[*unreachableError](err); ok && i < len(e.at) && !slices.Contains(out, e.at[i]) {
			out = append(out, e.at[i])
		}
	}
	return out
}

// instanceFailure is how the instance shown as at failed, in a few words and
// without its address. An error page's body is left out: it can be a script.
//
// The Pi extension takes "its engines did not answer" for a search whose every
// SearXNG is running (refusedEngines in integrations/pi/src/services.ts), so
// one among others that failed is worded differently.
func instanceFailure(at string, err error) string {
	if ue, ok := errors.AsType[*unreachableError](err); ok {
		return "unreachable (" + ue.reason + ")"
	}
	if ed, ok := errors.AsType[*enginesDownError](err); ok && len(ed.engines) > 0 {
		return "running, but its search engines gave no answer: " + strings.Join(ed.engines, ", ")
	}
	if kind := failureKind(err); kind != "failed otherwise" {
		return kind
	}
	if he, ok := errors.AsType[*httpError](err); ok {
		return fmt.Sprintf("status %d", he.Code)
	}
	why := strings.TrimPrefix(err.Error(), at+": ")
	return strings.TrimPrefix(why, "SearXNG at "+at+": ")
}

// PublicSearchUnreachable reports whether err is the public SearXNG pool
// failing with instances nothing answered at. Its message counts them, so a
// fix has no address to point to.
func PublicSearchUnreachable(err error) bool {
	pe, ok := errors.AsType[*poolError](err)
	return ok && pe.public && UnreachableService(err) == "SearXNG" && SearchStatus(err) == "unreachable"
}

// UnreachableInstances names, for a fix, the addresses nothing answered at
// when several of the reader's own SearXNG instances failed, or is "" for any
// other failure.
func UnreachableInstances(err error) string {
	pe, ok := errors.AsType[*poolError](err)
	if !ok || pe.public {
		return ""
	}
	down := pe.unreachable()
	if slices.Contains(down, BadAddress) {
		return "each address in searxng_url (SEARXNG_URL)"
	}
	return strings.Join(down, " and ")
}

// onlyEnginesDown reports whether every instance of the pool answered this
// query with no results and its engines down: at least one was asked, the
// walk reached them all, and each one resting gave that answer as its
// refusal (an engines-down answer no longer rests an instance, see failed,
// so a resting one has in practice refused). One that refused with a 403, a
// limit or a challenge, now or when it was rested, never searched the site.
func (e *poolError) onlyEnginesDown() bool {
	if e.skipped >= e.total || len(e.errs) < e.total {
		return false
	}
	for _, err := range e.errs {
		if _, ok := errors.AsType[*enginesDownError](err); !ok {
			return false
		}
	}
	return true
}

// unsearched reports whether no instance that answered had an engine that
// may have searched: each said every one of its own refused. One that had is
// enough for the pool, as one engine is for an instance.
func (e *poolError) unsearched() bool {
	return !slices.ContainsFunc(e.errs, func(err error) bool {
		ed, ok := errors.AsType[*enginesDownError](err)
		return ok && !ed.unsearched
	})
}

// downEngines are the upstream engines the pool's instances named, with their
// reasons, each said once: instances on one machine are refused alike.
func (e *poolError) downEngines() []string {
	var out []string
	for _, err := range e.errs {
		ed, ok := errors.AsType[*enginesDownError](err)
		if !ok {
			continue
		}
		for _, name := range ed.engines {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// failureKind names one instance's failure for the pool's summary, as a
// participle that reads after a count: "9 challenged, 1 timed out".
func failureKind(err error) string {
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return "timed out"
	}
	if errors.Is(err, errOffTopic) {
		return "off-topic only"
	}
	switch s := SearchStatus(err); s {
	case "challenge":
		return "challenged"
	case "unavailable":
		return "failed otherwise"
	default:
		return s
	}
}

// SearchResting reports whether err is a query that asked no instance and no
// fallback engine at all, every one still resting from a refusal. More queries now fail the same
// way until a rest ends, so a caller has no reason to send them.
func SearchResting(err error) bool {
	if r := recorded(err); r != nil {
		return r.Resting
	}
	if ce, ok := errors.AsType[*chainError](err); ok {
		return ce.allResting()
	}
	pe, ok := errors.AsType[*poolError](err)
	return ok && pe.skipped == pe.total
}

// ServicesDoc is where running SearXNG and Firecrawl is explained. A link,
// not a repo path: most readers have the binary and no checkout to look in.
const ServicesDoc = "https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md"

// SearchFix is the way out when public SearXNG will not answer: SearXNG of
// the reader's own in Docker first, since it is free and keeps queries on
// this machine, else a hosted engine. Each names the exact step, since "set
// search_engine" left the reader to find out where and to what.
const SearchFix = "run SearXNG in Docker: drsh setup search sets it up and prints the one command" +
	" that starts it (" + ServicesDoc + "). Without Docker, choose a hosted engine there: Exa, Tavily or Brave"

// PublicSearchRefused reports whether err is every public SearXNG instance
// refusing a query with a challenge, a block or a limiter: not a fault to fix
// in the reader's setup, but the sign that the public pool will not serve
// this run and a search of their own would.
func PublicSearchRefused(err error) bool {
	if r := recorded(err); r != nil {
		return r.PublicRefused
	}
	if fs := EngineFailures(err); fs != nil {
		return slices.ContainsFunc(fs, func(f EngineFailure) bool { return PublicSearchRefused(f.Err) })
	}
	if pe, ok := errors.AsType[*pausedError](err); ok {
		return pe.public
	}
	pe, ok := errors.AsType[*poolError](err)
	if !ok || !pe.public {
		return false
	}
	switch SearchStatus(err) {
	case "challenge", "blocked", "rate-limited", "unauthorized":
		return true
	}
	return false
}

// EnginesDownFix is the next step when the reader's own SearXNG answered but
// its upstream engines refused it, or "" for any other failure. Starting or
// installing a SearXNG does not help there: one is running. The status does
// not tell the case apart, as it is "rate-limited" for some refusals and
// "unavailable" for others, such as a CAPTCHA. Doctor and a stopped run both
// give it (EngineFix). A degoog and an OpenSERP fail with the same
// enginesDownError and have their own next steps: they have no settings.yml.
func EnginesDownFix(err error) string {
	if DegoogFix(err) != "" || OpenSERPFix(err) != "" {
		return ""
	}
	if pe, ok := errors.AsType[*poolError](err); ok {
		if pe.public || !pe.onlyEnginesDown() {
			return ""
		}
	} else if ed, ok := errors.AsType[*enginesDownError](err); !ok || ed.public {
		return ""
	}
	return "wait a few minutes and try again, enable more engines in SearXNG's settings.yml," +
		" or choose another engine: drsh setup search"
}

// notFoundSearXNG reports whether the reader's own SearXNG address answered
// 404, which a SearXNG never does to a search: the port or the path is wrong.
// Of several addresses all must, since one that failed otherwise has its own
// next step.
func notFoundSearXNG(err error) bool {
	if pe, ok := errors.AsType[*poolError](err); ok {
		return len(pe.errs) > 0 && len(pe.errs) == pe.total &&
			!slices.ContainsFunc(pe.errs, func(e error) bool { return !notFoundSearXNG(e) })
	}
	he, ok := errors.AsType[*httpError](err)
	return ok && he.OwnSearXNG && he.Code == http.StatusNotFound
}

// EngineFix is the next step after a failed search that the engine in use has
// one of its own for, or "". Doctor and a stopped run both give it.
func EngineFix(err error) string {
	if r := recorded(err); r != nil {
		return r.Fix
	}
	if errors.Is(err, errNotSearXNG) || notFoundSearXNG(err) {
		return "check that searxng_url (SEARXNG_URL) is a SearXNG's address and that its page searches"
	}
	return cmp.Or(DegoogFix(err), OpenSERPFix(err), EnginesDownFix(err))
}

// candidates is the instance list in the order to try, discovering it first
// for "auto".
//
// Discovery used to run under c.mu. Concurrent sub-agent queries then queued
// on a lock no deadline reaches, and when it failed each ran its own attempt
// in turn: N queries cost N discoveries back to back. Now one query runs it
// outside the lock and the others wait for its outcome, each until its own
// context ends. A failure is shared with the queries that waited for it and
// no further: a query that comes later tries again.
func (c *SearXNGClient) candidates(ctx context.Context) ([]*searxInstance, error) {
	for {
		c.mu.Lock()
		if c.discover == nil {
			defer c.mu.Unlock()
			if len(c.instances) == 0 {
				return nil, errors.New("no SearXNG instance configured")
			}
			return slices.Clone(c.instances), nil
		}
		d := c.discovering
		if d == nil {
			d = &discovery{done: make(chan struct{})}
			c.discovering = d
			c.mu.Unlock()
			c.runDiscovery(ctx, d)
		} else {
			c.mu.Unlock()
		}
		select {
		case <-d.done:
		case <-ctx.Done():
			return nil, fmt.Errorf("discover public SearXNG instances: %w", ctx.Err())
		}
		// A nil d.err means the list is in place and the loop returns it; an
		// attempt its own query cancelled is retried by whoever still waits.
		if d.err != nil && !errors.Is(d.err, errDiscoveryCancelled) {
			return nil, d.err
		}
		if d.err != nil && ctx.Err() != nil {
			return nil, fmt.Errorf("discover public SearXNG instances: %w", ctx.Err())
		}
	}
}

// errDiscoveryCancelled marks an attempt that ended because the query
// running it was cancelled or ran out of time: not an answer about
// searx.space, so the queries waiting on it discover again.
var errDiscoveryCancelled = errors.New("discovery cancelled")

// runDiscovery runs one attempt for every query waiting on d.
func (c *SearXNGClient) runDiscovery(ctx context.Context, d *discovery) {
	urls, err := c.discover(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(d.done)
	c.discovering = nil
	switch {
	case err != nil && ctx.Err() != nil:
		d.err = fmt.Errorf("discover public SearXNG instances: %w: %w", errDiscoveryCancelled, err)
	case err != nil:
		d.err = fmt.Errorf("discover public SearXNG instances: %w", err)
	default:
		c.discover = nil
		for _, u := range urls {
			// Public instances are read through HTML from the start: measured,
			// almost none serve JSON, and asking first doubles every query.
			in := &searxInstance{url: u}
			in.html.Store(true)
			c.instances = append(c.instances, in)
		}
	}
}

// Name is "searxng".
func (c *SearXNGClient) Name() string { return EngineSearXNG }

// Preferred is the instance the next query goes to first: after a success,
// the one that answered. It is for display, without credentials.
func (c *SearXNGClient) Preferred() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.instances) == 0 {
		return ""
	}
	return c.shown(c.instances[0].url)
}

// prefer moves the instance that just answered to the front, so the next
// query skips the ones that refused.
func (c *SearXNGClient) prefer(in *searxInstance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.Index(c.instances, in); i > 0 {
		c.instances = slices.Insert(slices.Delete(c.instances, i, i+1), 0, in)
	}
}

// searchOne queries one instance, through JSON unless it has refused it, and
// tags the results with it.
func (c *SearXNGClient) searchOne(ctx context.Context, in *searxInstance, query string) ([]SearchResult, error) {
	var res []SearchResult
	var err error
	// Decided once, from what was known when the query started: read again
	// after the JSON answer, a refusal another query got meanwhile threw this
	// query's good JSON answer away for an HTML request.
	html := in.html.Load()
	var jsonErr error
	if !html {
		res, err = c.searchJSON(ctx, in.url, query)
		if _, benched := errors.AsType[*benchedError](err); benched {
			// Nothing was sent: the rest it carries is another query's
			// refusal, not this one's to fall back from.
			return nil, err
		}
		if html = refusedJSON(err); html {
			in.html.Store(true)
			jsonErr = err
		}
	}
	if html {
		res, err = c.searchHTML(ctx, in.url, query)
		if _, benched := errors.AsType[*benchedError](err); benched && jsonErr != nil {
			// The JSON request went out: the instance was searched, and
			// its refusal is this query's answer from it, not a skip. The
			// rest another query gave it stands: rested again for this
			// 403, an instance whose HTML page had just said 429 was
			// blocked for ten minutes rather than two.
			err = &restedAlready{err: jsonErr}
		}
		if _, paused := errors.AsType[*pausedError](err); paused && SearchStatus(jsonErr) == "rate-limited" {
			err = jsonErr // the 429 that paused it says more
		}
	}
	for i := range res {
		res[i].instance = in.url
	}
	return res, err
}

// errOffTopic is an instance whose answer held nothing on the query's
// subject. Two runs got the same ten results for different queries — ruby
// hotels for any query starting "Ruby", chatbot homepages for "AI" — from
// an instance that searched the first word alone; counting that as an answer
// let it be asked first every time.
var errOffTopic = errors.New("answered with only off-topic results")

// restOffTopic rests instance after an answer that was all off-topic, as
// for a load failure: a healthy instance can miss on a niche query. The
// reader's lone instance never rests, as in Search.
func (c *SearXNGClient) restOffTopic(instance string) {
	c.mu.Lock()
	pool := len(c.instances) > 1
	i := slices.IndexFunc(c.instances, func(in *searxInstance) bool { return in.url == instance })
	var in *searxInstance
	if i >= 0 {
		in = c.instances[i]
		// Off the front, so the next query does not go to it first.
		c.instances = append(slices.Delete(c.instances, i, i+1), in)
	}
	c.mu.Unlock()
	if pool && in != nil {
		in.rest(c.clock(), errOffTopic)
	}
}

// refusedJSON reports whether err is an instance declining the JSON API or
// its limiter refusing it, either of which its HTML page may still serve.
func refusedJSON(err error) bool {
	var he *httpError
	if errors.As(err, &he) {
		return he.Code == http.StatusForbidden || he.Code == http.StatusTooManyRequests || he.Code == http.StatusTeapot
	}
	return errors.Is(err, errNotJSON)
}

func (c *SearXNGClient) get(ctx context.Context, base, query string, asJSON bool) (*http.Response, error) {
	u := base + "/search?q=" + url.QueryEscape(query) + "&categories=general"
	if asJSON {
		u += "&format=json"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create search request: %w", requestError(base, c.shown(base), err))
	}
	// An honest, stable User-Agent; the Accept headers are what SearXNG's bot
	// detection checks a browser-like request for.
	req.Header.Set("User-Agent", "deep-research-agent/1.0")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if asJSON {
		req.Header.Set("Accept", "application/json")
	} else {
		req.Header.Set("Accept", "text/html")
	}
	// Every request is admitted under the run's search limit; one limit
	// covers the engine's instances, its JSON and its HTML pages.
	if err := admitRequest(ctx); err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		if reason, ok := DialFailure(err); ok {
			return nil, &unreachableError{url: c.shown(base), reason: reason, err: err}
		}
		return nil, fmt.Errorf("search request failed: %w", requestError(base, c.shown(base), err))
	}
	// Before the limiter is told (its save and event can wait) and before
	// the body is read; a JSON page's 429 still leaves the instance's HTML
	// page to ask.
	rested := resp.StatusCode == http.StatusTooManyRequests && !asJSON &&
		benchNow(ctx, &httpError{Code: resp.StatusCode})
	sawResponse(ctx, resp)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		var err error = &httpError{Code: resp.StatusCode, Body: withoutSecrets(base, strings.TrimSpace(string(body))), OwnSearXNG: !c.Public}
		if rested {
			err = &restedAlready{err: err}
		}
		return nil, err
	}
	return resp, nil
}

func (c *SearXNGClient) searchJSON(ctx context.Context, base, query string) ([]SearchResult, error) {
	resp, err := c.get(ctx, base, query, true)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// Some instances ignore format=json and serve their HTML page with 200.
	if strings.Contains(resp.Header.Get("Content-Type"), "html") {
		return nil, errNotJSON
	}
	var data struct {
		Results      []SearchResult `json:"results"`
		Unresponsive [][]string     `json:"unresponsive_engines"`
	}
	b, err := readJSON(resp.Body, maxJSONString, 2*1024*1024, &data)
	if err != nil {
		m := &misread{err: fmt.Errorf("decode search response: %w", err), kind: kindOfBody(b, err)}
		return nil, m.at("SearXNG at "+c.shown(base), m.err, errNotSearXNG)
	}
	// The instance answered, even if its own engines did not.
	if hasResults(b) {
		readAnswer(ctx)
	} else if inFallbacks(ctx) {
		// Another server's JSON. A search of one engine takes it as an empty
		// answer; here that kept the wrong address from ever being said.
		m := &misread{err: errNotSearXNG, kind: othersAnswer}
		return nil, m.at("SearXNG at "+c.shown(base), errNotSearXNG, errNotSearXNG)
	}
	if len(data.Results) == 0 && len(data.Unresponsive) > 0 {
		return nil, newEnginesDown(data.Unresponsive)
	}
	return capResults(data.Results, c.ResultLimit), nil
}

// enginesDownError is an instance that answered with no results while its
// own upstream engines failed. SearXNG says so with a 200, and taking it as
// an empty answer told a run that nothing on the web matched: after a burst
// of searches got Google suspended, every site of a --domains list was
// reported as one no engine indexes.
type enginesDownError struct {
	engines []string // "google cse (Suspended: too many requests)"
	limited bool     // one of them was rate-limited or suspended
	// refused counts the engines that met a CAPTCHA or a block, which outlast
	// a rate limit (see upstreamRefused).
	refused int
	// silent are engines that said they answered and gave no result, where
	// that can be a refusal too (see degoogEmpty and OpenSERPClient.Search).
	silent []string
	// unsearched is set when the engines are known to have told nothing of
	// whether the pages asked for exist: degoog and OpenSERP say which of them
	// refused, and here none gave an empty answer, or one of OpenSERP's had
	// links it could not read.
	unsearched bool
	public     bool // the instance is a public one, not the reader's own
}

func newEnginesDown(unresponsive [][]string) *enginesDownError {
	e := &enginesDownError{}
	for _, u := range unresponsive {
		if len(u) == 0 {
			continue
		}
		name, why := u[0], ""
		if len(u) > 1 {
			why = u[1]
		}
		e.engines = append(e.engines, fmt.Sprintf("%s (%s)", name, why))
		low := strings.ToLower(why)
		e.limited = e.limited || strings.Contains(low, "too many requests") || strings.Contains(low, "suspended")
		if strings.Contains(low, "captcha") || strings.Contains(low, "access denied") {
			e.refused++
		}
	}
	return e
}

func (e *enginesDownError) Error() string {
	silent := strings.Join(e.silent, ", ")
	if len(e.engines) == 0 {
		return "no results from " + silent + ", which can be a refusal they did not report"
	}
	msg := "no results, and its engines did not answer: " + strings.Join(e.engines, ", ")
	if silent != "" {
		msg += "; no results from " + silent
	}
	return msg
}

func (c *SearXNGClient) searchHTML(ctx context.Context, base, query string) ([]SearchResult, error) {
	resp, err := c.get(ctx, base, query, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const htmlLimit = 4 * 1024 * 1024
	b, err := io.ReadAll(io.LimitReader(resp.Body, htmlLimit+1))
	if err != nil {
		// Cut off by the connection: a failed search, and the pool asks the
		// next instance. Parsed from what came, a page with a result
		// passed for an answer and the failed instance was preferred.
		return nil, fmt.Errorf("read search page: %w", err)
	}
	// A page past the cap is parsed for what fits, as it always was, but is
	// no answer the limit recovers on: read through a LimitReader, the cap
	// hid what came after it, and a page that never finished raised the
	// limit.
	whole := len(b) <= htmlLimit
	res, err := parseResultsHTML(bytes.NewReader(b[:min(len(b), htmlLimit)]))
	var down *enginesDownError
	if whole && (err == nil || errors.As(err, &down)) {
		readAnswer(ctx) // a results page, as searchJSON's answer
	}
	if errors.Is(err, errChallenge) {
		err = c.notResults(b, base)
	}
	if err != nil {
		return nil, err
	}
	return capResults(res, c.ResultLimit), nil
}

// notResults is errChallenge for b, a page of the instance at base with no
// results list, marked where a search with fallbacks takes it for something
// else: an outage, or another server's page. One of SearXNG's own without the
// list is its failure, and a public instance's address is nobody's setting.
func (c *SearXNGClient) notResults(b []byte, base string) error {
	kind := kindOfPage(b)
	if kind == outageAnswer || kind == othersAnswer && !c.Public && !searxngPage(b) {
		m := &misread{kind: kind}
		return m.at("SearXNG at "+c.shown(base), errChallenge, errNotSearXNG)
	}
	return errChallenge
}

// capResults caps an answer at n results. Results with a URL no reader may fetch
// go last: SearchTools drops them, and cut in the instance's order they took
// the places of pages that could be read.
func capResults(res []SearchResult, n int) []SearchResult {
	if len(res) > n {
		dead := func(r SearchResult) int {
			if checkScrapeTarget(r.URL) != nil {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(res, func(a, b SearchResult) int { return dead(a) - dead(b) })
		return res[:n]
	}
	return res
}

// parseResultsHTML reads SearXNG's own result markup: each article.result
// holds an h3 > a[href] with the title and a p.content with the snippet. A
// page with no results list at all (id="urls") is not a search that found
// nothing — it is a challenge or an error page. An empty list beside engines
// that failed (engines_msg's td.response-error rows) is the HTML form of
// JSON's unresponsive_engines, and fails the same way: read as "no results",
// a public instance whose Google was suspended passed doctor with 0 results
// and kept answering a run with nothing.
func parseResultsHTML(r io.Reader) ([]SearchResult, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, fmt.Errorf("parse search page: %w", err)
	}
	var out []SearchResult
	var unresponsive [][]string
	found := false
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		if attr(n, "id") == "urls" {
			found = true
		}
		switch {
		case n.Data == "article" && hasClass(n, "result"):
			if res, ok := parseArticle(n); ok {
				out = append(out, res)
			}
		case n.Data == "tr":
			if row := engineFailure(n); row != nil {
				unresponsive = append(unresponsive, row)
			}
		}
	}
	if !found {
		return nil, errChallenge
	}
	if len(out) == 0 && len(unresponsive) > 0 {
		return nil, newEnginesDown(unresponsive)
	}
	return out, nil
}

// engineFailure reads one engines_msg row naming an engine that failed, as
// [name, reason]; rows of engines that answered carry a response time
// instead and give nil.
func engineFailure(tr *html.Node) []string {
	var name, why string
	failed := false
	for td := tr.FirstChild; td != nil; td = td.NextSibling {
		switch {
		case td.Type != html.ElementNode || td.Data != "td":
		case hasClass(td, "engine-name"):
			name = text(td)
		case hasClass(td, "response-error"):
			why, failed = text(td), true
		}
	}
	if !failed || name == "" {
		return nil
	}
	return []string{name, why}
}

func parseArticle(article *html.Node) (SearchResult, bool) {
	var res SearchResult
	for n := range article.Descendants() {
		switch {
		case n.Type != html.ElementNode:
		case n.Data == "a" && res.URL == "" && n.Parent != nil && n.Parent.Data == "h3":
			res.URL, res.Title = attr(n, "href"), text(n)
		case n.Data == "p" && hasClass(n, "content") && res.Content == "":
			res.Content = text(n)
		}
	}
	return res, res.URL != ""
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	return slices.Contains(strings.Fields(attr(n, "class")), class)
}

// text is n's visible text with whitespace collapsed.
func text(n *html.Node) string {
	var sb strings.Builder
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			sb.WriteString(d.Data)
			sb.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

// DialFailure reports whether err failed before any server answered, and why
// in a few words. A dial error's Op is "dial" only while the connection is
// being established, exactly the window where no server was reached: that
// covers connection refused, no route to host and network unreachable on
// every platform, without naming platform-specific errno values.
func DialFailure(err error) (reason string, ok bool) {
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return "host not found", true
	}
	opErr, ok := errors.AsType[*net.OpError](err)
	if !ok || opErr.Op != "dial" {
		return "", false
	}
	if opErr.Err == nil {
		return "connection failed", true
	}
	// "connect: connection refused" -> "connection refused"; Windows names
	// its call connectex and ends its reason, a sentence, with a period.
	reason = strings.TrimPrefix(opErr.Err.Error(), "connect: ")
	return strings.TrimSuffix(strings.TrimPrefix(reason, "connectex: "), "."), true
}

// unreachableError is an instance nothing answered at. The raw error is a
// URL-escaped query and a syscall ("Get \"…&format=json\": dial tcp [::1]:8888:
// connect: connection refused"); what the reader acts on is which server and
// why.
type unreachableError struct {
	// service names what was not reached; empty reads as SearXNG.
	service     string
	url, reason string
	err         error
}

func (e *unreachableError) Error() string {
	return fmt.Sprintf("cannot reach %s at %s (%s)", cmp.Or(e.service, "SearXNG"), e.url, e.reason)
}

func (e *unreachableError) Unwrap() error { return e.err }

// UnreachableService names the service err could not reach — "SearXNG",
// "degoog", "OpenSERP", "Exa", "Tavily" or "Brave" — or "" when err is not a
// failure to reach one. The hint that follows a failed run depends on it: SEARXNG_URL is no help when the
// service nothing answered at was Exa.
func UnreachableService(err error) string {
	if r := recorded(err); r != nil {
		return r.Unreachable
	}
	if ue, ok := errors.AsType[*unreachableError](err); ok {
		return cmp.Or(ue.service, "SearXNG")
	}
	return ""
}

// SearchStatus names how a search failed, for the run's events: a limiter or
// a challenge is a state to report, not an info line.
func SearchStatus(err error) string {
	if r := recorded(err); r != nil {
		return r.Status
	}
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrPaidRefused) {
		return "stopped at the spending cap"
	}
	if ce, ok := errors.AsType[*chainError](err); ok {
		return ce.status()
	}
	if _, ok := errors.AsType[*pausedError](err); ok {
		return "rate-limited"
	}
	if errors.Is(err, errChallenge) {
		return "challenge"
	}
	if he, ok := errors.AsType[*httpError](err); ok {
		if status := he.status(); status != "" {
			return status
		}
	}
	if _, ok := errors.AsType[*unreachableError](err); ok {
		return "unreachable"
	}
	if ed, ok := errors.AsType[*enginesDownError](err); ok && ed.limited {
		return "rate-limited"
	}
	return "unavailable"
}

// status is SearchStatus of the response, "" for one that says no more than
// that it failed.
func (he *httpError) status() string {
	switch he.Code {
	case http.StatusTooManyRequests:
		return "rate-limited"
	case http.StatusUnauthorized:
		// A missing or wrong key, which no retry or other instance will
		// fix — when the service takes one.
		if he.Keyed {
			return "unauthorized"
		}
	case http.StatusPaymentRequired, tavilyPlanLimit, tavilyKeyLimit:
		if he.Keyed {
			return "quota"
		}
	case http.StatusForbidden:
		return "blocked"
	case http.StatusTeapot, http.StatusAccepted:
		return "challenge"
	}
	return ""
}

// discoveryError marks a non-200 answer from an instance registry (searx.space
// or degoog's instances.json). It is intentionally not an *httpError so a
// registry 404 is never treated as a user SettingFailure.
type discoveryError struct {
	source string
	code   int
}

func (e *discoveryError) Error() string {
	return fmt.Sprintf("%s returned status %d", e.source, e.code)
}

// DiscoverInstances reads the searx.space list and returns the instances worth
// a probe: normal network, reachable, no analytics, some search success —
// best first. It is a candidate list, not a working one: searx.space's own
// checker is whitelisted by most limiters, so only a real query proves an
// instance will answer this client.
func DiscoverInstances(ctx context.Context, client *http.Client, listURL string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", listURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "deep-research-agent/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &discoveryError{source: "searx.space", code: resp.StatusCode}
	}
	var data struct {
		Instances map[string]struct {
			NetworkType string `json:"network_type"`
			Analytics   any    `json:"analytics"`
			HTTP        struct {
				StatusCode int `json:"status_code"`
			} `json:"http"`
			Timing struct {
				Search struct {
					SuccessPercentage float64 `json:"success_percentage"`
				} `json:"search"`
			} `json:"timing"`
		} `json:"instances"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8*1024*1024)).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode instance list: %w", err)
	}
	type cand struct {
		url     string
		success float64
	}
	var cands []cand
	for u, in := range data.Instances {
		if in.NetworkType != "normal" || in.HTTP.StatusCode != http.StatusOK ||
			in.Timing.Search.SuccessPercentage <= 0 || (in.Analytics != nil && in.Analytics != false) {
			continue
		}
		cands = append(cands, cand{strings.TrimRight(u, "/"), in.Timing.Search.SuccessPercentage})
	}
	slices.SortFunc(cands, func(a, b cand) int {
		return cmp.Or(cmp.Compare(b.success, a.success), strings.Compare(a.url, b.url))
	})
	out := make([]string, 0, min(len(cands), maxAutoInstances))
	for _, c := range cands[:min(len(cands), maxAutoInstances)] {
		out = append(out, c.url)
	}
	if len(out) == 0 {
		return nil, errors.New("searx.space lists no usable instance")
	}
	return out, nil
}
