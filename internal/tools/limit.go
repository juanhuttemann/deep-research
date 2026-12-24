package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// SearchObserver is told of every query sent to the search engine: the
// run's stage records it (agent.Stage). A query whose wait for the search
// limit ended before it was admitted (its deadline, a cancelled run) is
// told as SearchWaited: no search was made, but the run waited for it.
type SearchObserver interface {
	SearchDone(queued time.Duration, rateLimited int)
	SearchWaited(queued time.Duration)
}

type observerKey struct{}

// WithSearchObserver has the searches made under ctx reported to o.
func WithSearchObserver(ctx context.Context, o SearchObserver) context.Context {
	return context.WithValue(ctx, observerKey{}, o)
}

// engineSearch is every query to the engine, behind the run's search limit.
// Only the engine's own HTTP 429 lowers it, applied where each response
// arrives (sawResponse): the query's final error can be a cached refusal from a
// resting pool member this query never asked, or hide a fresh 429 behind an
// HTML fallback or another instance that answered. A site refusing a page
// read is that site's, not the engine's capacity, and never comes through
// here.
func (s *SearchTools) engineSearch(ctx context.Context, query string, domains []string) ([]SearchResult, error) {
	began := time.Now()
	slot, err := s.Limiter.Acquire(ctx) // a nil Limiter admits at once
	if err != nil {
		if o, ok := ctx.Value(observerKey{}).(SearchObserver); ok && o != nil {
			o.SearchWaited(time.Since(began))
		}
		return nil, err
	}
	seen := &refusals{lim: s.Limiter, slot: slot}
	if slot != nil {
		seen.queued = slot.Queued
	}
	res, err := searchIn(context.WithValue(ctx, refusalsKey{}, seen), s.Engine, query, domains)
	n, slot, queued, last, answered, sent, carried := seen.result()
	switch {
	case !sent && err != nil:
		// Failed with no request sent (every instance resting): nothing
		// to count, nothing learned of the engine. The wait for the limit
		// was real. An engine that answers without sending through
		// admitRequest still counts below.
		slot.Done(limit.Unsent, 0)
		if o, ok := ctx.Value(observerKey{}).(SearchObserver); ok && o != nil {
			o.SearchWaited(queued)
		}
		return res, err
	case sent && !carried:
		// The slot it holds now never carried a request (its instance
		// was benched while it waited): earlier requests settled theirs.
		slot.Done(limit.Unsent, 0)
	case answered:
		// The last request's own answer settles its slot; a 429 among them
		// was applied when it came (Slot.RateLimited), and reported again
		// here its pause would start over from the query's end.
		slot.Done(last, 0)
	case err == nil:
		// An engine that reports no response: the query's outcome is its
		// one request's.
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
// A 429 is applied to the limit when it arrives (sawResponse), and every
// request after a query's first (its HTML page, another instance) gives the
// query's slot back and waits to be admitted again (admitRequest), whatever
// the request before it got: a 429 from another query holds this one's
// fallback as well. Admitted again only after a 429 of its own, a query
// whose JSON was refused with a 403 sent its HTML page under its old slot,
// inside the pause another query's 429 had started.
//
// Each slot is settled by its own request's answer: a 2xx a success, a 429
// as already applied (limit.Applied, which changes nothing more), any other
// answer as a failure. Settled by the query's outcome
// instead, a pool whose first instance answered an empty page released that
// slot as a failure before every second instance's success, and a limit
// lowered to 2 never grew back; an HTML page that answered after its JSON
// request's 429 was not counted a success either.
type refusals struct {
	lim    *limit.Limiter
	mu     sync.Mutex
	slot   *limit.Slot
	n      int
	queued time.Duration
	// sent is set once the query has sent a request, and carried once the
	// slot it holds now has: the next request waits for a new slot.
	sent, carried bool
	// last is the answer to the request the slot carries, and answered
	// whether it came (sawResponse); a request with no answer (a dial
	// failure, a cancelled call) is settled as Other.
	last     limit.Outcome
	answered bool
	// ok is a 2xx answer not yet read: a success only once its body is
	// (readAnswer).
	ok bool
}

type refusalsKey struct{}

func (r *refusals) result() (n int, slot *limit.Slot, queued time.Duration, last limit.Outcome, answered, sent, carried bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n, r.slot, r.queued, r.last, r.answered, r.sent, r.carried
}

// admitRequest is called before each request engineSearch's query sends to
// the engine. The first goes under the slot the query was admitted with;
// each later one gives that slot back and waits for a new one, under the
// limit and after any pause as they stand now. A slot a 429 overtook before
// its request went out (Slot.Sent) is given back unsent the same way: sent
// then, the request went out inside the 429's pause.
//
// Once admitted, the request goes out only if the instance it is for may
// still be asked (WithReady): a pool member another query benched while
// this one waited its turn answers the error, and the query keeps its slot,
// unsent, for its next instance. Sent anyway, a fallback that queued behind
// a 429's pause asked the instance that had just refused, got another 429,
// and held every search of the run a second time.
func admitRequest(ctx context.Context) error {
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok {
		_, err := dispatch(ctx, func() bool { return true })
		return err
	}
	r.mu.Lock()
	if r.lim == nil {
		r.mu.Unlock()
		if _, err := dispatch(ctx, func() bool { return true }); err != nil {
			return err
		}
		r.mu.Lock()
		r.sent = true // counted as a search even with no limit
		r.mu.Unlock()
		return nil
	}
	for {
		last := limit.Other
		if !r.carried {
			slot := r.slot
			r.mu.Unlock()
			sent, err := dispatch(ctx, func() bool {
				if sending, ok := ctx.Value(sendingKey{}).(func()); ok {
					sending()
				}
				return slot.Sent()
			})
			if err != nil {
				return err // the slot stays the query's, unsent
			}
			if sent {
				r.mu.Lock()
				r.sent, r.carried = true, true
				r.mu.Unlock()
				return nil
			}
			r.mu.Lock()
			last = limit.Unsent
		} else if r.answered {
			last = r.last
		}
		old := r.slot
		r.slot, r.answered, r.ok, r.carried = nil, false, false, false
		r.mu.Unlock()
		old.Done(last, 0)
		if requeued, ok := ctx.Value(requeuedKey{}).(func(context.Context)); ok {
			requeued(ctx)
		}
		began := time.Now()
		slot, err := r.lim.Acquire(ctx)
		r.mu.Lock()
		r.slot = slot
		if slot == nil {
			// Cancelled while queued: the wait was real, and the query's
			// observation (engineSearch) carries it.
			r.queued += time.Since(began)
			r.mu.Unlock()
			return err
		}
		r.queued += slot.Queued
	}
}

// requeuedKey holds, in a test query's context, a func told each time the
// query's request goes back to wait for admission: the test holds that one
// query there rather than sleeping and hoping it has got that far. Kept in
// the query's context, not a package variable, so a test that times out
// leaves no hook for the next test's queries.
type requeuedKey struct{}

// sendingKey holds, in a test query's context, a func told as the query's
// request decides to go out (Slot.Sent), inside its instance's gate.
type sendingKey struct{}

type readyKey struct{}

// WithReady has the requests sent under ctx decide to go out through gate
// (admitRequest): gate calls send, the request's own decision, only while
// the instance it is for may be asked, and answers why not otherwise. The
// check and the decision are one step under the instance's own lock: made
// apart, a rest another query's 429 set between them went unseen, and the
// request went out into that 429's pause.
func WithReady(ctx context.Context, gate func(send func() bool) (bool, error)) context.Context {
	return context.WithValue(ctx, readyKey{}, gate)
}

// dispatch is send, through ctx's gate (WithReady) when it has one.
func dispatch(ctx context.Context, send func() bool) (bool, error) {
	if gate, ok := ctx.Value(readyKey{}).(func(func() bool) (bool, error)); ok && gate != nil {
		return gate(send)
	}
	return send(), nil
}

// sawResponse records resp, the answer to a request of a query engineSearch
// sent, as the outcome of the slot that carried it. A 429 is counted and
// applied to the search limit at once. A 2xx is a failure until its body is
// read as an answer (readAnswer): credited on its headers, a 200 whose body
// timed out or did not decode raised the limit, at a saved 2, to 3.
func sawResponse(ctx context.Context, resp *http.Response) {
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok {
		return
	}
	r.mu.Lock()
	r.answered = true
	slot := r.slot
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		r.n++
		r.last = limit.Applied // applied below; its end changes nothing more
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		r.last, r.ok = limit.Other, true
	default:
		r.last = limit.Other
	}
	r.mu.Unlock()
	if resp.StatusCode == http.StatusTooManyRequests {
		slot.RateLimited(min(limit.RetryAfter(resp.Header.Get("Retry-After"), time.Now()), limit.MaxCooldown))
	}
}

// readAnswer marks the 2xx answer of the request ctx's query last sent as
// read: its body decoded into an answer, empty or not, and its slot ends a
// success the limit recovers on.
func readAnswer(ctx context.Context) {
	r, ok := ctx.Value(refusalsKey{}).(*refusals)
	if !ok {
		return
	}
	r.mu.Lock()
	if r.answered && r.ok {
		r.last = limit.Success
	}
	r.mu.Unlock()
}

// readJSON reads all of body, its strings cut to max bytes (cappedJSON),
// into out. The whole body must arrive, within limit bytes, and be one JSON
// value: decoded as a stream, a body cut short after its first object, or
// with more after it, read as an answer and credited the limit a success it
// was not. A body past limit is refused rather than cut there: cut, an
// answer padded to the cap read as whole, whatever came after it, junk or a
// read error.
func readJSON(body io.Reader, max, limit int64, out any) ([]byte, error) {
	b, err := io.ReadAll(cappedJSON(body, max, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response over %d bytes", limit)
	}
	return b, json.Unmarshal(b, out)
}

// hasResults reports whether b, a whole JSON body, is a search's answer: an
// object whose results are a list, empty or not. `null`, or an object
// saying {"error": ...}, decodes as an empty answer, and is not one.
func hasResults(b []byte) bool {
	var env struct {
		Results json.RawMessage `json:"results"`
	}
	if json.Unmarshal(b, &env) != nil {
		return false
	}
	r := bytes.TrimSpace(env.Results)
	return len(r) > 0 && r[0] == '['
}

func observe(ctx context.Context, queued time.Duration, limited int) {
	if o, ok := ctx.Value(observerKey{}).(SearchObserver); ok && o != nil {
		o.SearchDone(queued, limited)
	}
}

// EngineName is the engine as the search_engine setting spells it.
func (s *SearchTools) EngineName() string { return s.engineName() }

// EngineURL is where the engine answers, as the saved search limit is keyed:
// the SearXNG, degoog or OpenSERP without credentials or query, "auto" for the public
// pool, and "" for a hosted API, which has one address.
func (s *SearchTools) EngineURL() string {
	if c, ok := s.Engine.(interface{ Address() string }); ok {
		return c.Address()
	}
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
