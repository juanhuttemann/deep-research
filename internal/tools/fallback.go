package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// engineChain is the run's search engine and the ones search_fallback names,
// in the order they are asked: a query goes to the first that is not resting
// and moves on when it fails. Nil without a fallback.
//
// It sits above the search limit rather than being a Searcher of its own,
// since each engine has a limit of its own: a 429 of one says nothing about
// how many searches the next one takes.
type engineChain struct {
	members []*chainMember
	// now is the clock rests are measured on; nil is time.Now.
	now func() time.Time

	mu sync.Mutex
	// said is the engine the run's log last said it searches with.
	said int
}

type chainMember struct {
	engine  Searcher
	limiter *limit.Limiter

	mu        sync.Mutex
	restUntil time.Time
	refusal   error
	// told is whether the run's log has said why the engine rests
	// (EngineFailure.Tell). Each rest has its own.
	told *atomic.Bool
	// up ends when the engine is benched, and with it the wait of every query
	// queued for its limit (isUp).
	up   context.Context
	down context.CancelFunc
}

// newEngineChain is main and what it falls back to, nil without a fallback.
func newEngineChain(main Searcher, fallbacks []Searcher) *engineChain {
	if len(fallbacks) == 0 {
		return nil
	}
	c := &engineChain{}
	for _, e := range append([]Searcher{main}, fallbacks...) {
		m := &chainMember{engine: e}
		m.up, m.down = context.WithCancel(context.Background())
		c.members = append(c.members, m)
	}
	return c
}

func (c *engineChain) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// resting reports the failure that still benches the engine at now, if any.
func (m *chainMember) resting(now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Before(m.restUntil) {
		return m.refusal
	}
	return nil
}

// rest benches the engine for err, unless it rests already: a query sent
// before it was benched learned nothing newer. It returns the mark of the rest
// err began, nil when it began none.
func (m *chainMember) rest(now time.Time, err error) *atomic.Bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Before(m.restUntil) {
		return nil
	}
	m.restUntil, m.refusal, m.told = now.Add(engineRest(err)), err, &atomic.Bool{}
	m.down()
	m.up, m.down = context.WithCancel(context.Background())
	return m.told
}

// restTold is the mark of the engine's last rest.
func (m *chainMember) restTold() *atomic.Bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.told
}

// engineRest is how long an engine that failed with err rests: restFor, and as
// long as a refusal for one whose own upstream engines were all refused.
// SearXNG and degoog say that in an answer with status 200, whose own status is
// "unavailable".
//
// A pool rests that long only when each of its instances would: it can search
// again as soon as the first one does. Rested by its status, one
// challenged instance kept the run off another that
// was back after a restart.
func engineRest(err error) time.Duration {
	if pe, ok := errors.AsType[*poolError](err); ok {
		if len(pe.errs) == 0 || len(pe.errs) < pe.total || slices.ContainsFunc(pe.errs, func(e error) bool { return engineRest(e) != refusalRest }) {
			return loadRest
		}
		return refusalRest
	}
	if upstreamRefused(err) {
		return refusalRest
	}
	return restFor(err)
}

// upstreamRefused reports whether every engine behind err met a CAPTCHA or a
// block. With one that only timed out or was rate-limited among them, a search
// can work again as soon as that one does.
func upstreamRefused(err error) bool {
	ed, ok := errors.AsType[*enginesDownError](err)
	return ok && ed.refused > 0 && ed.refused == len(ed.engines) && len(ed.silent) == 0
}

// isUp is a context that ends when the engine is benched. Queries queued for
// its limit otherwise sat out the pause of the 429 that benched it, only to
// find it resting.
func (m *chainMember) isUp() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.up
}

// gated is ctx with each request sent only while the engine is not resting:
// a query's second request waits for the limit again (admitRequest).
func (c *engineChain) gated(ctx context.Context, m *chainMember) context.Context {
	return WithReady(ctx, func(send func() bool) (bool, error) {
		if why := m.resting(c.clock()); why != nil {
			return false, &benchedError{why: why}
		}
		return send(), nil
	})
}

// chainSearch is a query to the first engine of s.chain that answers, and
// which one did. An answer with no results is an answer.
func (s *SearchTools) chainSearch(ctx context.Context, query string, domains []string) ([]SearchResult, Searcher, error) {
	c := s.chain
	failed := &chainError{}
	var last Searcher
	for i, m := range c.members {
		last = m.engine
		if why := m.resting(c.clock()); why != nil {
			failed.addResting(m, why)
			continue
		}
		s.sayMoved(ctx, i, failed)
		res, err := s.memberSearch(ctx, i, query, domains)
		if err == nil {
			s.sayBack(ctx, i)
			return res, m.engine, nil
		}
		if ctx.Err() != nil || errors.Is(err, ErrPaidRefused) {
			// The run's own end, not the engine's answer.
			return nil, m.engine, err
		}
		if FoundNothing(err) {
			s.sayBack(ctx, i)
			return nil, m.engine, nil
		}
		if be, benched := errors.AsType[*benchedError](err); benched && m.resting(c.clock()) != nil {
			failed.addResting(m, be.why)
			continue
		}
		failed.add(EngineFailure{Engine: m.engine.Name(), Err: err})
		if SettingFailure(err) {
			stop := &settingError{err: failed.one()}
			if i+1 < len(c.members) {
				stop.unasked = c.members[i+1].engine.Name()
			}
			return nil, last, stop
		}
		if benches(ctx, err) {
			failed.failures[len(failed.failures)-1].told = m.rest(c.clock(), err)
		}
	}
	return nil, last, failed.one()
}

// FoundNothing reports whether err is an OpenSERP one of whose search engines
// searched and found no page, whatever the others did. A search with
// fallbacks takes that as its answer, and so does doctor's check of one.
func FoundNothing(err error) bool {
	oe, ok := errors.AsType[*openserpError](err)
	return ok && oe.empty
}

// settingError is a search with fallbacks that ended on a setting to fix. It
// matches ErrSearchConfig, so that no URL suggested by the model stands in for
// the search either.
type settingError struct {
	err error
	// unasked is the engine that would have been asked next, "" after the last.
	unasked string
}

func (e *settingError) Error() string   { return e.err.Error() }
func (e *settingError) Unwrap() []error { return []error{ErrSearchConfig, e.err} }

// SettingStopped reports whether err is a search that a setting to fix ended
// though there are other engines to ask.
func SettingStopped(err error) bool {
	if r := recorded(err); r != nil {
		return r.SettingStopped
	}
	_, ok := errors.AsType[*settingError](err)
	return ok
}

// SettingStopNote says that the search ended at a setting to fix instead of
// going on to the next engine, or is "" for any other failure and for a
// setting of the last engine, after which there was none to ask. Without it, a
// working fallback read as one that was tried or forgotten.
func SettingStopNote(err error) string {
	if r := recorded(err); r != nil {
		return r.SettingStopNote
	}
	se, ok := errors.AsType[*settingError](err)
	if !ok || se.unasked == "" {
		return ""
	}
	return "A run stops at a setting to fix instead of falling back, so " + se.unasked + " was not asked"
}

// memberSearch is a query to member i. It waits out a pause of that engine's
// limit only when none after it could be asked instead, and with a deadline
// on ctx it leaves those an even share of the time: an engine that hung took
// all of the planner's, and the next was never asked.
func (s *SearchTools) memberSearch(ctx context.Context, i int, query string, domains []string) ([]SearchResult, error) {
	c := s.chain
	m := c.members[i]
	after := 0
	for _, o := range c.members[i+1:] {
		if o.resting(c.clock()) == nil {
			after++
		}
	}
	t := &turn{wait: m.isUp(), moveOn: after > 0}
	end, timed := ctx.Deadline()
	if !timed || after == 0 {
		return s.searchOn(c.gated(ctx, m), t, m.engine, m.limiter, query, domains)
	}
	share := time.Until(end) / time.Duration(after+1)
	mctx, cancel := context.WithTimeout(ctx, share)
	defer cancel()
	res, err := s.searchOn(c.gated(mctx, m), t, m.engine, m.limiter, query, domains)
	if err != nil && mctx.Err() != nil && ctx.Err() == nil {
		err = fmt.Errorf("no answer within %s: %w", share.Round(100*time.Millisecond), err)
	}
	return res, err
}

// benches reports whether err rests the engine that failed with it. A query
// that never got its turn learned nothing of it. A domain check's probe that
// found nothing with an engine down can be a site nobody indexes: benched for
// it, a working engine was kept from the run's first searches.
func benches(ctx context.Context, err error) bool {
	if (EngineFailure{Err: err}).queued() {
		return false
	}
	return ctx.Value(domainCheckKey{}) == nil || !enginesDownOnly(err)
}

// saySwitch logs line, a switch between the engines. One made by a search
// before the research, the planner's or the domain check's, goes to OnSwitch:
// the lines of those are a passing status in the live terminal, or go nowhere.
func (s *SearchTools) saySwitch(ctx context.Context, line string) {
	early := ctx.Value(domainCheckKey{}) != nil || ctx.Value(leadsKey{}) != nil
	if early && s.OnSwitch != nil {
		s.OnSwitch(line)
		return
	}
	s.logIn(ctx, "  "+line)
}

// leadsKey marks the planner's searches (Leads).
type leadsKey struct{}

// sayMoved logs, once per switch, that the run now searches with engine i and
// how the one before it failed. A query that asked the next engine and benched
// none has not moved the run (see benches), and says where it went for itself
// (sayAside): the next engine can be a hosted one, which no query goes to
// unsaid.
func (s *SearchTools) sayMoved(ctx context.Context, i int, failed *chainError) {
	c := s.chain
	c.mu.Lock()
	from := c.said
	if i <= from || c.members[from].resting(c.clock()) == nil {
		c.mu.Unlock()
		if i > from {
			s.sayAside(ctx, c.members[i].engine.Name(), failed)
		}
		return
	}
	c.said = i
	c.mu.Unlock()
	s.saySwitch(ctx, fmt.Sprintf("%s · searching with %s", failed.failures[from].label(), c.members[i].engine.Name()))
}

// sayAside logs one query that asks engine while the run stays where it is. A
// site check says it once for all its queries: each site has two, and a list of
// sites repeated one line for every one.
func (s *SearchTools) sayAside(ctx context.Context, engine string, failed *chainError) {
	line := failed.labels() + " · this search goes to " + engine
	if said, ok := ctx.Value(domainCheckKey{}).(*sync.Map); ok {
		line = failed.labels() + " · the site check also asks " + engine
		if _, again := said.LoadOrStore(line, true); again {
			return
		}
	}
	s.saySwitch(ctx, line)
}

// sayBack logs that an engine before the one the run moved to answers again.
// One that rests answered a query sent before it was benched.
func (s *SearchTools) sayBack(ctx context.Context, i int) {
	c := s.chain
	m := c.members[i]
	if m.resting(c.clock()) != nil {
		return
	}
	c.mu.Lock()
	back := i < c.said
	if back {
		c.said = i
	}
	c.mu.Unlock()
	if back {
		s.saySwitch(ctx, fmt.Sprintf("%s answers again · searching with it", m.engine.Name()))
	}
}

// SettingFailure reports a failure that is the reader's setting to fix, which
// asking another engine would hide: a key the engine rejects, an address that
// is not that service's, or a service with no engine to ask.
func SettingFailure(err error) bool {
	if r := recorded(err); r != nil {
		return r.SettingFailure
	}
	if pe, ok := errors.AsType[*poolError](err); ok {
		return !pe.public && len(pe.errs) == pe.total && !slices.ContainsFunc(pe.errs, func(e error) bool { return !SettingFailure(e) })
	}
	for _, is := range []error{ErrSearchConfig, errNotSearXNG, errNotDegoog, errNoWebEngine, errNotOpenSERP, errNoSuchEngine} {
		if errors.Is(err, is) {
			return true
		}
	}
	he, ok := errors.AsType[*httpError](err)
	// A SearXNG has no answer of its own to a search with 404.
	return ok && (he.Code == http.StatusNotFound || he.Code == http.StatusUnauthorized && he.Keyed)
}

// EngineFailure is how one engine of a search with fallbacks failed.
type EngineFailure struct {
	Engine string
	Err    error
	// resting is an engine not asked: Err is how it failed before.
	resting bool
	// told is the mark of the rest Err began, nil when it began none.
	told *atomic.Bool
}

// Tell reports whether the run's log has yet to say Err, and marks it said. A
// rest's reason is told once, by the first query that fails for good on it:
// that can be one that asked no engine, when planning's search began the rest.
func (f EngineFailure) Tell() bool {
	return f.told == nil || f.told.CompareAndSwap(false, true)
}

// queued reports a query that never got its turn at the engine.
func (f EngineFailure) queued() bool {
	_, ok := errors.AsType[*queuedError](f.Err)
	return ok
}

func (f EngineFailure) label() string {
	if f.queued() {
		return f.Engine + " queue timed out"
	}
	return f.Engine + " " + SearchStatus(f.Err)
}

// chainError is a query that every engine asked failed. Unwrap keeps each
// one's error.
type chainError struct{ failures []EngineFailure }

func (e *chainError) add(f EngineFailure) { e.failures = append(e.failures, f) }

// addResting adds an engine not asked, for the failure why that rests it.
func (e *chainError) addResting(m *chainMember, why error) {
	e.add(EngineFailure{Engine: m.engine.Name(), Err: why, resting: true, told: m.restTold()})
}

// one is e, or the only failure in it as it came.
func (e *chainError) one() error {
	if len(e.failures) == 1 {
		return e.failures[0].Err
	}
	return e
}

func (e *chainError) Error() string {
	parts := make([]string, len(e.failures))
	for i, f := range e.failures {
		parts[i] = f.label() + ": " + f.Err.Error()
	}
	all := strings.Join(parts, "; ")
	if e.allResting() {
		return "not searched: every engine failed within the last minutes (" + all + ")"
	}
	return all
}

func (e *chainError) Unwrap() []error {
	out := make([]error, len(e.failures))
	for i, f := range e.failures {
		out[i] = f.Err
	}
	return out
}

func (e *chainError) allResting() bool {
	return !slices.ContainsFunc(e.failures, func(f EngineFailure) bool { return !f.resting })
}

// status is the failure the run goes by: a setting to fix, where that ended
// the search, else the first engine's, the one the reader chose.
func (e *chainError) status() string {
	if last := e.failures[len(e.failures)-1].Err; SettingFailure(last) {
		return SearchStatus(last)
	}
	return SearchStatus(e.failures[0].Err)
}

// enginesDownOnly is the function of that name for every engine.
func (e *chainError) enginesDownOnly() bool {
	return !e.allResting() && !slices.ContainsFunc(e.failures, func(f EngineFailure) bool { return !enginesDownOnly(f.Err) })
}

// EngineFailures are the failures of a search that tried several engines, in
// the order they were asked, or nil for a search of one.
func EngineFailures(err error) []EngineFailure {
	if r := recorded(err); r != nil {
		return r.engines()
	}
	if ce, ok := errors.AsType[*chainError](err); ok {
		return ce.failures
	}
	return nil
}

// FailedLabel names what failed and how, for the run's log: "searxng
// rate-limited", each engine in turn where there are fallbacks.
func (s *SearchTools) FailedLabel(err error) string {
	if ce, ok := errors.AsType[*chainError](err); ok {
		return ce.labels()
	}
	return fmt.Sprintf("%-9s %s", s.engineName(), SearchStatus(err))
}

// labels is each failure's label, in the order the engines were asked.
func (e *chainError) labels() string {
	out := make([]string, len(e.failures))
	for i, f := range e.failures {
		out[i] = f.label()
	}
	return strings.Join(out, ", ")
}

// FallsBack reports whether s has another engine to ask when Engine fails.
func (s *SearchTools) FallsBack() bool { return s.chain != nil }

// SetLimiters gives each engine of the run its search limit, which open makes
// for the engine's name and address (engineURL).
func (s *SearchTools) SetLimiters(open func(name, url string) *limit.Limiter) {
	s.Limiter = open(s.engineName(), engineURL(s.Engine))
	if s.chain == nil {
		return
	}
	s.chain.members[0].limiter = s.Limiter
	for _, m := range s.chain.members[1:] {
		m.limiter = open(m.engine.Name(), engineURL(m.engine))
	}
}

// FallbackNames is a search_fallback as a list: lower-case, each engine once,
// without main, which is asked first already. "off", "none", "auto" and ""
// name no explicit engines.
func FallbackNames(list, main string) []string {
	main = cmp.Or(strings.ToLower(strings.TrimSpace(main)), EngineSearXNG)
	var out []string
	for name := range strings.SplitSeq(strings.ToLower(list), ",") {
		if name = strings.TrimSpace(name); name != "" && name != main && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 1 && (out[0] == "off" || out[0] == ScraperNone || out[0] == "auto") {
		return nil
	}
	return out
}

// PublicSearchFallback reports whether o's public SearXNG pool gets the
// built-in public degoog pool as an automatic fallback: only when using
// public SearXNG ("auto") with no explicit search_fallback ("" or "auto") and
// not explicitly turned off ("off"/"none"). Self-hosted SearXNG never falls
// back to third-party public degoog instances.
func PublicSearchFallback(o Options) bool {
	e := strings.ToLower(strings.TrimSpace(o.Engine))
	if e != "" && e != EngineSearXNG {
		return false
	}
	raw := strings.TrimSpace(o.SearXNGURL)
	if raw != "" && !strings.EqualFold(raw, "auto") {
		return false
	}
	fb := strings.ToLower(strings.TrimSpace(o.Fallback))
	return (fb == "" || fb == "auto") && !o.FallbackOff
}

// NewFallbacks builds the engines search_fallback names, or the automatic
// public degoog pool behind public SearXNG (PublicSearchFallback). One that
// cannot be asked as set up is an error (ErrSearchConfig), found before the
// run rather than when the first engine fails.
func NewFallbacks(o Options, timeout time.Duration) ([]Searcher, error) {
	if PublicSearchFallback(o) {
		c := NewPublicDegoogClient(timeout)
		c.HTTPClient.Transport = Transport(o.Env)
		return []Searcher{c}, nil
	}
	var out []Searcher
	for _, name := range FallbackNames(o.Fallback, o.Engine) {
		e, err := NewFallback(o, name, timeout)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// NewFallback builds the one engine of search_fallback called name.
func NewFallback(o Options, name string, timeout time.Duration) (Searcher, error) {
	if name == EngineSearXNG && (o.SearXNGUnset || strings.TrimSpace(o.SearXNGURL) == "") {
		// Its default is the public instances: queries must not go to
		// third parties that nobody named.
		return nil, fmt.Errorf("%w: search_fallback searxng: set SEARXNG_URL to your instance, or to auto for public ones", ErrSearchConfig)
	}
	return newEngine(o, "search_fallback", name, timeout)
}

// checkSearXNGURLs refuses, in a search with fallbacks, a searxng_url that no
// request can go to. Taken for a server that is down, a typo sent every query
// to the next engine. Without a fallback the failed search says it itself.
func checkSearXNGURLs(o Options) error {
	raw := strings.TrimSpace(o.SearXNGURL)
	if len(FallbackNames(o.Fallback, o.Engine)) == 0 || strings.EqualFold(raw, "auto") {
		return nil
	}
	n := 0
	for u := range strings.SplitSeq(raw, ",") {
		if u = strings.TrimSpace(u); u == "" {
			continue // NewSearXNGClient skips it too
		}
		if n++; !httpAddress(u) {
			n = 0
			break
		}
	}
	if n == 0 {
		// Not quoted: a URL can carry a password.
		return fmt.Errorf("%w: searxng_url: want auto, or http:// or https:// addresses separated by commas", ErrSearchConfig)
	}
	return checkBaseURL(o, "searxng_url", raw)
}

// checkBaseURL refuses, in a search with fallbacks, an address of key with a
// query or a fragment, as copied from a browser: the search's path, added to
// its end, became part of that, and the service answered its home page.
func checkBaseURL(o Options, key, raw string) error {
	if len(FallbackNames(o.Fallback, o.Engine)) > 0 && strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("%w: %s: want the service's address alone, without the ? or # and what follows", ErrSearchConfig, key)
	}
	return nil
}

// AllInlineText reports whether every engine of o returns page text with its
// results (InlineText).
func AllInlineText(o Options) bool {
	return InlineText(o.Engine) && !slices.ContainsFunc(FallbackNames(o.Fallback, o.Engine), func(n string) bool { return !InlineText(n) })
}
