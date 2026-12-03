package tools

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// SearchObserver is told of every query sent to the search engine: the
// run's stage records it (agent.Stage).
type SearchObserver interface {
	SearchDone(queued time.Duration, rateLimited int)
}

type observerKey struct{}

// WithSearchObserver has the searches made under ctx reported to o.
func WithSearchObserver(ctx context.Context, o SearchObserver) context.Context {
	return context.WithValue(ctx, observerKey{}, o)
}

// engineSearch is every query to the engine, behind the run's search limit.
// Only the engine's own HTTP 429 lowers it, applied where each response
// arrives (saw429): the query's final error can be a cached refusal from a
// resting pool member this query never asked, or hide a fresh 429 behind an
// HTML fallback or another instance that answered. A site refusing a page
// read is that site's, not the engine's capacity, and never comes through
// here.
func (s *SearchTools) engineSearch(ctx context.Context, query string, domains []string) ([]SearchResult, error) {
	slot, err := s.Limiter.Acquire(ctx) // a nil Limiter admits at once
	if err != nil {
		return nil, err
	}
	seen := &refusals{lim: s.Limiter, slot: slot}
	if slot != nil {
		seen.queued = slot.Queued
	}
	res, err := searchIn(context.WithValue(ctx, refusalsKey{}, seen), s.Engine, query, domains)
	n, slot, queued := seen.result()
	switch {
	case n > 0:
		// Each 429 was applied when it came (Slot.RateLimited); reported
		// again here, its pause started over from the query's end.
		slot.Done(limit.Other, 0)
	case err == nil:
		slot.Done(limit.Success, 0)
	default:
		slot.Done(limit.Other, 0)
	}
	observe(ctx, queued, n)
	return res, err
}

// refusals are the engine's 429s during one query, and the slot the query
// holds now. SearchStatus also says "rate-limited" for a SearXNG that
// answered 200 with its upstream engines suspended or behind a CAPTCHA: that
// is Google's verdict on the instance, which lasts minutes to hours and which
// fewer searches at once from this run do not lift. Taken as a 429, it held
// a run's searches at one at a time, each after a pause and each failing all
// the same, and saved that limit for the next day's runs. Only an HTTP 429
// is recorded here, each one counted.
//
// A 429 is applied to the limit when it arrives, and the query's next
// request (its HTML page, another instance) waits to be admitted again
// (readmit): applied only when the query was over, the pause let the
// query's own fallbacks reach the engine inside the Retry-After it asked
// for, under a slot taken before the limit fell.
type refusals struct {
	lim    *limit.Limiter
	mu     sync.Mutex
	slot   *limit.Slot
	n      int
	queued time.Duration
	// fresh is a 429 since the slot was admitted: the next request waits.
	fresh bool
}

type refusalsKey struct{}

func (r *refusals) result() (int, *limit.Slot, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n, r.slot, r.queued
}

// readmit is called before a query sends another request after one of its
// requests got a 429: it gives its slot back and waits for a new one, under
// the lowered limit and after the pause, whichever request set it.
func readmit(ctx context.Context) error {
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok || r.lim == nil {
		return nil
	}
	r.mu.Lock()
	if !r.fresh {
		r.mu.Unlock()
		return nil
	}
	r.fresh = false
	old := r.slot
	r.slot = nil
	r.mu.Unlock()
	old.Done(limit.Other, 0)
	slot, err := r.lim.Acquire(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.slot = slot
	if slot != nil {
		r.queued += slot.Queued
	}
	return err
}

// saw429 records resp when it is a 429 answering a query engineSearch sent,
// and applies it to the search limit at once.
func saw429(ctx context.Context, resp *http.Response) {
	if resp.StatusCode != http.StatusTooManyRequests {
		return
	}
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok {
		return
	}
	wait := min(limit.RetryAfter(resp.Header.Get("Retry-After"), time.Now()), limit.MaxCooldown)
	r.mu.Lock()
	r.n++
	r.fresh = true
	slot := r.slot
	r.mu.Unlock()
	slot.RateLimited(wait)
}

func observe(ctx context.Context, queued time.Duration, limited int) {
	if o, ok := ctx.Value(observerKey{}).(SearchObserver); ok && o != nil {
		o.SearchDone(queued, limited)
	}
}

// EngineName is the engine as the search_engine setting spells it.
func (s *SearchTools) EngineName() string { return s.engineName() }

// EngineURL is where the engine answers, as the saved search limit is keyed:
// the SearXNG instances without credentials or query, "auto" for the public
// pool, and "" for a hosted API, which has one address.
func (s *SearchTools) EngineURL() string {
	c, ok := s.Engine.(*SearXNGClient)
	if !ok {
		return ""
	}
	if c.Public {
		return "auto"
	}
	urls := make([]string, 0, len(c.instances))
	for _, in := range c.instances {
		urls = append(urls, limit.Endpoint(in.url))
	}
	return strings.Join(urls, ",")
}
