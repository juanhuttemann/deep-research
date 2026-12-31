package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"

	"github.com/openai/openai-go/v3/packages/ssestream"
)

// Throttling is how many calls a run sends at once to each resource, and
// where the limits 429s taught earlier runs are kept (see limit.Store).
type Throttling struct {
	// ModelCeiling is the most model calls at once; ModelTop is that
	// ceiling at the configured concurrency, where a saved limit that
	// recovered to it is removed.
	ModelCeiling, ModelTop int
	// SearchCeiling and SearchTop are the same for the search engine.
	SearchCeiling, SearchTop int
	Store                    limit.Store
	// NoSearch leaves the search limit and its saved entry alone: a replay
	// searches nothing.
	NoSearch bool
}

// Throttle is one change of a run's limit, as the run reports it.
type Throttle struct {
	// Resource is "model", "search" or "papers".
	Resource string `json:"resource"`
	// Engine is the search engine whose limit it is, in a run with
	// search_fallback: each engine has its own. For papers it is the API's
	// name.
	Engine string `json:"engine,omitempty"`
	// Model is the phase model (models.<phase>) whose limit it is, which has
	// one of its own; empty for the main model's.
	Model string `json:"model,omitempty"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	// Reason is rate-limited, recovered or saved (limit.Reason*).
	Reason string `json:"reason"`
	// RetryAfterMS is the pause a 429 started.
	RetryAfterMS int64 `json:"retry_after_ms,omitempty"`
	// SinceS is how long ago a saved limit was learned, in seconds.
	SinceS int64 `json:"since_s,omitempty"`
}

func throttleOf(c limit.Change) Throttle {
	return Throttle{Resource: c.Resource, From: c.From, To: c.To, Reason: c.Reason,
		RetryAfterMS: c.RetryAfter.Milliseconds(), SinceS: int64(c.Since / time.Second)}
}

// Text is the throttle as both surfaces say it, the terminal and the page
// alike: the page shows this text rather than composing its own.
func (t Throttle) Text() string {
	what := map[string]string{"model": "model calls", "search": "searches", "papers": "requests"}[t.Resource]
	what = cmp.Or(what, t.Resource)
	if t.Model != "" {
		what = t.Model + " calls"
	}
	if t.Engine != "" {
		what = t.Engine + " " + what
	}
	switch t.Reason {
	case limit.ReasonRateLimited:
		s := fmt.Sprintf("%s: %d at once, down from %d (rate-limited", what, t.To, t.From)
		if t.To == t.From {
			// A 429 at 1 lowers nothing, but still pauses the resource: "1 at
			// once, down from 1" claimed a decrease that did not happen.
			s = fmt.Sprintf("%s: %d at once (rate-limited", what, t.To)
		}
		if t.RetryAfterMS > 0 {
			s += "; pausing " + roundDuration(time.Duration(t.RetryAfterMS)*time.Millisecond)
		}
		return s + ")"
	case limit.ReasonSaved:
		return fmt.Sprintf("%s: %d at once (rate-limited %s ago)", what, t.To, ago(time.Duration(t.SinceS)*time.Second))
	default:
		return fmt.Sprintf("%s: %d at once, up from %d", what, t.To, t.From)
	}
}

// ago is a duration as "3 h", "12 min" or "40 s".
func ago(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	case d >= time.Minute:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return fmt.Sprintf("%d s", int(d/time.Second))
}

// throttles is a run's limiters and who hears of their changes.
type throttles struct {
	model *limit.Remembered
	// phases are the phase models' limits (throttlePhases).
	phases map[string]*limit.Remembered
	// search has one limit for each engine, the run's and its fallbacks', and
	// one for each paper API.
	search []*limit.Remembered

	mu sync.Mutex
	f  func(Throttle)
	// early are the changes said before anyone listened: a run's saved
	// limits are known before the UI is wired.
	early []Throttle
}

// Throttle starts the run's limiters. Until it is called the assistant sends
// every call at once, as it did before limits existed: a follow-up question
// about a finished run, and the tests, have none.
func (a *impl) Throttle(t Throttling) {
	notify := func(c limit.Change) { a.throttled(throttleOf(c)) }
	a.limits.model = limit.Open(t.Store, a.modelKey(), t.ModelTop,
		limit.Options{Name: "model", Ceiling: t.ModelCeiling, OnChange: notify}, notify)
	a.throttlePhases(t)
	st := a.searchTools
	if st == nil || t.NoSearch {
		return
	}
	main := true
	st.SetLimiters(func(engine, url string) *limit.Limiter {
		notify := func(c limit.Change) {
			th := throttleOf(c)
			// Unnamed, the pause of an engine that a 429 benched read as the
			// next one's, which was answering.
			if st.FallsBack() {
				th.Engine = engine
			}
			a.throttled(th)
		}
		said := notify
		if !main {
			// A fallback's saved limit is no news while the run does not use it.
			said = func(limit.Change) {}
		}
		main = false
		l := limit.Open(t.Store, limit.Key("search", engine, url), t.SearchTop,
			limit.Options{Name: "search", Ceiling: t.SearchCeiling, OnChange: notify, Deferred: true}, said)
		a.limits.search = append(a.limits.search, l)
		return l.Limiter
	})
	if st.Papers != nil {
		st.Papers.SetLimiters(func(api, url string) *limit.Limiter { return a.paperLimit(t.Store, api, url) })
	}
}

// paperLimit is the run's limit on a paper API. One request at once is all
// their terms allow, so a 429 pauses it and lowers nothing.
func (a *impl) paperLimit(store limit.Store, api, url string) *limit.Limiter {
	notify := func(c limit.Change) {
		th := throttleOf(c)
		th.Engine = api
		a.throttled(th)
	}
	l := limit.Open(store, limit.Key("papers", api, url), 1, limit.Options{Name: "papers", Ceiling: 1, OnChange: notify}, notify)
	a.limits.search = append(a.limits.search, l)
	return l.Limiter
}

// LowerLimits brings the run's limits down to model and search calls at
// once, for a final plan that asks for fewer than the run started with;
// 0 leaves one as it is. What the limits learned stands.
func (a *impl) LowerLimits(model, search int) {
	if a.limits.model != nil {
		a.limits.model.Lower(model)
	}
	for _, l := range a.limits.phases {
		l.Lower(model)
	}
	for _, l := range a.limits.search {
		l.Lower(search)
	}
}

// CloseLimits settles the saved limits once the run is over (see
// limit.Remembered.Close).
func (a *impl) CloseLimits() {
	a.limits.model.Close()
	for _, l := range a.limits.phases {
		l.Close()
	}
	for _, l := range a.limits.search {
		l.Close()
	}
}

// SetThrottle receives each change of the run's limits, those said before
// it was set first.
func (a *impl) SetThrottle(f func(Throttle)) {
	a.limits.mu.Lock()
	a.limits.f = f
	early := a.limits.early
	a.limits.early = nil
	a.limits.mu.Unlock()
	for _, t := range early {
		f(t)
	}
}

// SetSwitch receives each switch between the search engines of
// search_fallback made before the research (tools.SearchTools.OnSwitch).
func (a *impl) SetSwitch(f func(string)) {
	if a.searchTools != nil {
		a.searchTools.OnSwitch = f
	}
}

func (a *impl) throttled(t Throttle) {
	a.limits.mu.Lock()
	f := a.limits.f
	if f == nil {
		a.limits.early = append(a.limits.early, t)
	}
	a.limits.mu.Unlock()
	if f != nil {
		f(t)
		return
	}
	// A plain run has no events: the line goes to its log.
	a.log(t.Text())
}

// modelKey names the model limit's saved entry. Behind a harness the
// endpoint is the harness's own loopback address on a port chosen per run
// (the Pi bridge), which would never match again: the harness and the model
// name it instead.
func (a *impl) modelKey() string {
	switch {
	case a.harness != "":
		return limit.Key("model", "harness "+a.harness, a.model)
	case a.via == "claude-code" || a.baseURL == "":
		return limit.Key("model", "claude", a.model)
	}
	return limit.Key("model", limit.Endpoint(a.baseURL), a.model)
}

// acquireModel waits for the model limit before an attempt. Its timers start
// after it, so time spent queued never counts as the model's silence.
func (a *impl) acquireModel(ctx context.Context) (*limit.Slot, error) {
	l := a.limiterFor(ctx)
	if l == nil {
		return nil, ctx.Err()
	}
	return l.Acquire(ctx)
}

// outcome is what an attempt's error teaches the model limit. Only the
// provider's own 429 (or 529, Anthropic's "overloaded") lowers it; the daily
// cap of a free model is a 429 too, but a final one, not congestion.
func outcome(err error) (limit.Outcome, time.Duration) {
	if err == nil {
		return limit.Success, 0
	}
	if strings.Contains(err.Error(), dailyLimitMarker) || errors.Is(err, context.Canceled) {
		return limit.Other, 0
	}
	status, resp := apiResponse(err)
	if status != http.StatusTooManyRequests && status != 529 && !midStream429(err) {
		return limit.Other, 0
	}
	var wait time.Duration
	if resp != nil {
		wait = limit.RetryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	return limit.RateLimited, wait
}

// midStream429 reports a rate limit that arrived after the response began.
// A server that has sent its 200 can say it only in an error event in the
// stream (the Pi bridge does: errorBody's code), which the SDK hands back as
// a StreamError with the event's data and no status.
func midStream429(err error) bool {
	se, ok := errors.AsType[*ssestream.StreamError](err)
	if !ok {
		return false
	}
	var body struct {
		Error struct {
			Code json.RawMessage `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(se.Event.Data, &body) != nil {
		return false
	}
	code := strings.Trim(string(body.Error.Code), `"`)
	return code == "429" || code == "529"
}
