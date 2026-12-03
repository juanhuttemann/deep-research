// Package limit holds the adaptive concurrency limit a run puts in front of
// each external resource it fans out to: the model provider and the search
// engine. The limit is additive increase, multiplicative decrease (AIMD) on
// HTTP 429, after NVIDIA NeMo Data Designer's limiter, adapted to drsh's small
// integer limits and short runs (see Limiter).
//
// The package decides only when a call may start. How many calls a run makes
// is the plan's, and in what order the Driver's.
package limit

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Clock is the time a Limiter runs on; the wall clock unless a test injects
// another.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f once d has passed.
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a pending AfterFunc.
type Timer interface{ Stop() bool }

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }
func (wallClock) AfterFunc(d time.Duration, f func()) Timer {
	return time.AfterFunc(d, f)
}

// Outcome is how an admitted call ended, as the limit learns from it.
type Outcome int

const (
	// Other is a call that failed for any reason but a 429, or was
	// abandoned: it says nothing about the resource's capacity.
	Other Outcome = iota
	// Success is a call the resource answered.
	Success
	// RateLimited is a 429 from the resource itself.
	RateLimited
)

// Reasons a limit changes, on Change.
const (
	ReasonRateLimited = "rate-limited"
	ReasonRecovered   = "recovered"
	// ReasonSaved is a run starting below its ceiling because an earlier
	// run was rate-limited (see Store).
	ReasonSaved = "saved"
)

// Change is the limit moving, said to the run so a lowered limit is never
// silent.
type Change struct {
	// Resource is the limiter's name: "model" or "search".
	Resource string
	From, To int
	Reason   string
	// RetryAfter is the cooldown a 429 started (ReasonRateLimited).
	RetryAfter time.Duration
	// Since is how long ago the saved limit was learned (ReasonSaved).
	Since time.Duration
}

const (
	// DefaultCooldown is how long nothing new is admitted after a 429 that
	// named no Retry-After.
	DefaultCooldown = 2 * time.Second
	// MaxCooldown bounds a Retry-After, as the model call's retry does: a
	// provider asking for an hour would stall the run past its deadline.
	MaxCooldown = time.Minute
)

// Options configure a Limiter.
type Options struct {
	// Name is the resource, as Change names it.
	Name string
	// Ceiling is the most calls at once, ever; at least 1.
	Ceiling int
	// Start is the limit the run begins at, 0 for the ceiling. It is
	// clamped to 1..Ceiling.
	Start int
	// Clock is the wall clock when nil.
	Clock Clock
	// OnChange, when set, is told of every change of the limit. It is
	// called outside the limiter's lock, from the goroutine that caused it.
	OnChange func(Change)
}

// Limiter admits calls to one resource, at most Limit at once.
//
//   - The first 429 of a burst multiplies the limit by 0.75, rounded down,
//     never below 1 (3→2→1; halving dropped 3 to 1 at once), and starts a
//     new epoch: only a call admitted after it can start another decrease.
//   - The burst's other 429s, from calls admitted before that decrease,
//     lower the limit to what the burst showed the resource takes: its
//     calls less its refusals (8 sent, 6 refused: 2), never below 1. NeMo
//     counts them without applying them, so the limit learned a provider
//     that takes 2 in four bursts (8→6→4→3→2), each with its refusals and
//     its pause, and a run came out slower than one with no limit that
//     dropped the parts it could not retry. Cutting by one per 429 instead
//     took 8 to 1 on one burst; counting successes as ending the burst cut
//     a mixed one again and again (against Exa, 64 to 20). The burst's
//     count is its own calls, a success included, so a mixed one lowers it
//     no further than its successes: Exa's 64 with 34 refused gives 30,
//     what it took.
//   - A 429 also holds every new admission for its Retry-After, or
//     DefaultCooldown, at most MaxCooldown.
//   - Each run of Limit successes in a row raises the limit by one, up to
//     the ceiling. NeMo waits for 25, which a run of twenty model calls
//     never reaches.
//   - After a 429 at limit L, recovery in this run stops at L−1. NeMo stops
//     at 110% of L, which at drsh's limits of 2 or 3 rounds to L and climbs
//     straight back into the 429.
//
// A lowered limit binds as calls finish: the ones already in flight run on.
type Limiter struct {
	name     string
	clock    Clock
	onChange func(Change)

	mu       sync.Mutex
	ceiling  int
	limit    int
	start    int
	cap      int
	inFlight int
	// streak is the successes since the last 429 or raise.
	streak int
	// epoch counts the decreases; a slot carries the one it was admitted
	// in, and only a 429 of the current epoch lowers the limit.
	epoch int
	// burst counts, per epoch, the calls admitted in it and the ones of
	// those refused with a 429.
	burst   map[int]*[2]int
	until   time.Time
	timer   Timer
	waiters []*waiter
	used    bool
	limited int
	lowest  int
}

type waiter struct {
	ch       chan struct{}
	admitted bool
	epoch    int
	limit    int
}

// New returns a Limiter for o.
func New(o Options) *Limiter {
	ceiling := max(o.Ceiling, 1)
	start := o.Start
	if start <= 0 || start > ceiling {
		start = ceiling
	}
	clock := o.Clock
	if clock == nil {
		clock = wallClock{}
	}
	return &Limiter{name: o.Name, clock: clock, onChange: o.OnChange,
		ceiling: ceiling, limit: start, start: start, cap: ceiling, lowest: start}
}

// Name is the resource the limiter is for.
func (l *Limiter) Name() string { return l.name }

// Slot is one admitted call. Done must be called once it ends.
type Slot struct {
	l     *Limiter
	once  sync.Once
	epoch int
	// refused is set once the slot's call got a 429: a call refused twice
	// (a search's JSON and then its HTML page) is one refusal of its burst.
	refused bool
	// Limit is the limit the call was admitted under; Before and After are
	// the limit as Done found it and as Done left it. All three are read
	// under the limiter's lock: read from Limit() around the call, another
	// call's outcome could change it in between.
	Limit, Before, After int
	// Queued is how long the call waited for admission.
	Queued time.Duration
}

// Acquire waits until a call may start: fewer than Limit are in flight, no
// cooldown is running, and every call queued before it has started. A ctx
// that ends first returns its error and takes no slot.
func (l *Limiter) Acquire(ctx context.Context) (*Slot, error) {
	if l == nil {
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.used = true
	began := l.clock.Now()
	if len(l.waiters) == 0 && l.admits(began) {
		l.inFlight++
		l.countAdmitted(l.epoch)
		slot := &Slot{l: l, epoch: l.epoch, Limit: l.limit}
		l.mu.Unlock()
		return slot, nil
	}
	w := &waiter{ch: make(chan struct{})}
	l.waiters = append(l.waiters, w)
	l.pumpLocked()
	l.mu.Unlock()
	select {
	case <-w.ch:
		return &Slot{l: l, epoch: w.epoch, Limit: w.limit, Queued: l.clock.Now().Sub(began)}, nil
	case <-ctx.Done():
		l.mu.Lock()
		if w.admitted {
			// Admitted as the context ended: the slot goes to the next.
			l.inFlight--
		} else {
			l.waiters = slices.DeleteFunc(l.waiters, func(o *waiter) bool { return o == w })
		}
		l.pumpLocked()
		l.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Done ends the call with its outcome. retryAfter is a 429's Retry-After,
// zero when it named none. A second call does nothing.
func (s *Slot) Done(o Outcome, retryAfter time.Duration) {
	if s == nil {
		return
	}
	s.once.Do(func() { s.l.release(o, retryAfter, s) })
}

// RateLimited applies a 429 the slot's call got now, while the call goes on
// (a search falling back to another request): the pause starts when the 429
// arrived, and the decrease is made then, not when the call ends. End the
// call with Done(Other) afterwards: Done(RateLimited) would start the pause
// again from its end.
func (s *Slot) RateLimited(retryAfter time.Duration) {
	if s == nil {
		return
	}
	l := s.l
	l.mu.Lock()
	ch := l.rateLimitedLocked(retryAfter, s)
	l.pumpLocked()
	l.mu.Unlock()
	if ch != nil && l.onChange != nil {
		l.onChange(*ch)
	}
}

func (l *Limiter) release(o Outcome, retryAfter time.Duration, s *Slot) {
	l.mu.Lock()
	s.Before = l.limit
	l.inFlight--
	var ch *Change
	switch o {
	case Success:
		ch = l.succeededLocked()
	case RateLimited:
		ch = l.rateLimitedLocked(retryAfter, s)
	default:
		// Recovery counts consecutive successes: a failure between two of
		// them breaks the run.
		l.streak = 0
	}
	s.After = l.limit
	l.pumpLocked()
	l.mu.Unlock()
	if ch != nil && l.onChange != nil {
		l.onChange(*ch)
	}
}

func (l *Limiter) succeededLocked() *Change {
	l.streak++
	if l.streak < l.limit || l.limit >= min(l.ceiling, l.cap) {
		return nil
	}
	l.streak = 0
	l.limit++
	return &Change{Resource: l.name, From: l.limit - 1, To: l.limit, Reason: ReasonRecovered}
}

func (l *Limiter) rateLimitedLocked(retryAfter time.Duration, s *Slot) *Change {
	epoch := s.epoch
	l.limited++
	l.streak = 0
	wait := retryAfter
	if wait <= 0 {
		wait = DefaultCooldown
	}
	wait = min(wait, MaxCooldown)
	if until := l.clock.Now().Add(wait); until.After(l.until) {
		l.until = until
	}
	b := l.burstOf(epoch)
	if !s.refused {
		s.refused = true
		b[1]++
	}
	if epoch != l.epoch {
		return l.toObservedLocked(epoch, b, wait)
	}
	l.epoch++
	from := l.limit
	l.cap = max(1, from-1)
	l.limit = max(1, from*3/4)
	l.lowest = min(l.lowest, l.limit)
	return &Change{Resource: l.name, From: from, To: l.limit, Reason: ReasonRateLimited, RetryAfter: wait}
}

func (l *Limiter) burstOf(epoch int) *[2]int {
	if l.burst == nil {
		l.burst = map[int]*[2]int{}
	}
	b := l.burst[epoch]
	if b == nil {
		b = &[2]int{}
		l.burst[epoch] = b
	}
	return b
}

func (l *Limiter) countAdmitted(epoch int) { l.burstOf(epoch)[0]++ }

// toObservedLocked lowers the limit to what the burst that caused the last
// decrease showed the resource takes: its calls less its refusals.
func (l *Limiter) toObservedLocked(epoch int, b *[2]int, wait time.Duration) *Change {
	if epoch != l.epoch-1 {
		return nil
	}
	took := max(1, b[0]-b[1])
	if took >= l.limit {
		return nil
	}
	from := l.limit
	l.limit = took
	l.lowest = min(l.lowest, l.limit)
	return &Change{Resource: l.name, From: from, To: l.limit, Reason: ReasonRateLimited, RetryAfter: wait}
}

func (l *Limiter) admits(now time.Time) bool {
	return l.inFlight < l.limit && !now.Before(l.until)
}

// pumpLocked admits waiters in order while there is room, and arms a timer
// for the end of a cooldown that holds them.
func (l *Limiter) pumpLocked() {
	now := l.clock.Now()
	for len(l.waiters) > 0 && l.admits(now) {
		w := l.waiters[0]
		l.waiters = l.waiters[1:]
		w.admitted, w.epoch, w.limit = true, l.epoch, l.limit
		l.inFlight++
		l.countAdmitted(l.epoch)
		close(w.ch)
	}
	if len(l.waiters) == 0 || !now.Before(l.until) || l.timer != nil {
		return
	}
	l.timer = l.clock.AfterFunc(l.until.Sub(now), func() {
		l.mu.Lock()
		l.timer = nil
		l.pumpLocked()
		l.mu.Unlock()
	})
}

// Stats are what a limiter saw over a run.
type Stats struct {
	// Used is whether any call asked for admission.
	Used bool
	// RateLimited counts the 429s, dampened or not.
	RateLimited int
	// Start, Limit and Lowest are the limit at the start, now, and at its
	// lowest; Ceiling is the most it may reach.
	Start, Limit, Lowest, Ceiling int
}

// Stats is what the limiter saw so far.
func (l *Limiter) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return Stats{Used: l.used, RateLimited: l.limited, Start: l.start, Limit: l.limit, Lowest: l.lowest, Ceiling: l.ceiling}
}

// Limit is the current limit.
// Lower brings the ceiling down to n, and the limit with it when it is
// above; what the limiter learned (a lower limit, its cooldown, the cap
// after a 429) stands. A run lowers it once its final plan asks for fewer
// calls at once than the run was started with: a brief switched to
// instant, or an instant plan from before plans carried their concurrency.
// It never raises.
func (l *Limiter) Lower(n int) {
	if l == nil || n < 1 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if n >= l.ceiling {
		return
	}
	l.ceiling = n
	l.limit = min(l.limit, n)
	l.lowest = min(l.lowest, l.limit)
}

func (l *Limiter) Limit() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limit
}

// RetryAfter reads a Retry-After header in either of its forms, seconds or
// an HTTP date (RFC 9110 10.2.3); zero when it names no wait.
func RetryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if secs, err := strconv.Atoi(h); err == nil {
		return max(time.Duration(secs)*time.Second, 0)
	}
	if at, err := http.ParseTime(h); err == nil {
		return max(at.Sub(now), 0)
	}
	return 0
}
