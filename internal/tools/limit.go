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
// Only the engine's own HTTP 429 lowers it, counted where each response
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
	seen := &refusals{lim: s.Limiter}
	res, err := searchIn(context.WithValue(ctx, refusalsKey{}, seen), s.Engine, query, domains)
	n, wait := seen.result()
	switch {
	case n > 0:
		slot.Done(limit.RateLimited, wait)
	case err == nil:
		slot.Done(limit.Success, 0)
	default:
		slot.Done(limit.Other, 0)
	}
	var queued time.Duration
	if slot != nil {
		queued = slot.Queued
	}
	observe(ctx, queued, n)
	return res, err
}

// refusals are the engine's 429s during one query, with the longest
// Retry-After any of them named. SearchStatus also says "rate-limited" for
// a SearXNG that answered 200 with its upstream engines suspended or behind
// a CAPTCHA: that is Google's verdict on the instance, which lasts minutes
// to hours and which fewer searches at once from this run do not lift.
// Taken as a 429, it held a run's searches at one at a time, each after a
// pause and each failing all the same, and saved that limit for the next
// day's runs. Only an HTTP 429 is recorded here, each one counted, and each
// holds the search limit at once (Limiter.Hold): applied only when the
// query was over, the pause let the query's own fallback and other queued
// queries go to the engine inside its Retry-After.
type refusals struct {
	lim  *limit.Limiter
	mu   sync.Mutex
	n    int
	wait time.Duration
	last time.Duration
}

type refusalsKey struct{}

func (r *refusals) result() (int, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n, r.wait
}

// waitOut429 sleeps out the Retry-After of the 429 the query just got, before
// it asks the same instance again another way (its HTML page): asked at
// once, the engine got a second request inside the pause it asked for.
func waitOut429(ctx context.Context) {
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok {
		return
	}
	r.mu.Lock()
	d := r.last
	r.mu.Unlock()
	if d <= 0 {
		d = limit.DefaultCooldown
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// saw429 records resp when it is a 429 answering a query engineSearch sent.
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
	r.wait, r.last = max(r.wait, wait), wait
	r.mu.Unlock()
	r.lim.Hold(wait)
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
