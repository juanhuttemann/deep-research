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
	"math"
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
	// Applied ends a call whose 429 was already applied (Slot.RateLimited):
	// it changes nothing more. Ended as Other, the one 429 reset the run of
	// successes a second time, wiping those that came between.
	Applied
	// Unsent ends a call that never reached the resource (a search whose
	// every instance was resting): it says nothing of the resource and
	// changes nothing. Ended as Other, cached refusals reset the run of
	// successes the resource had earned.
	Unsent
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
	// OnChange, when set, is told of every change of the limit, one at a
	// time and in the order they were made. It is called outside the
	// limiter's lock, from the goroutine that caused the change or from one
	// still telling an earlier change, which tells the later ones after it.
	OnChange func(Change)
	// Save, when set, is told of every change of the limit at once, by the
	// goroutine that made it, outside the lock and before OnChange, which
	// is not told the change until Save returns: never behind an earlier
	// change's telling, so in no set order. It is for
	// what must not wait and does not depend on order, as saving a lowered
	// limit (Store.Lower keeps the least) does. Saved through OnChange, a
	// decrease waited for the event of the one before it, and a run killed
	// meanwhile left the higher limit for the next run.
	Save func(Change)
	// Deferred says a slot's call may not go out at admission: it is part
	// of what the resource holds only from Slot.Sent. A search admitted
	// before it looks at its pool can find every instance resting and send
	// nothing; counted from admission, it raised what a burst's refusals
	// showed the resource took, and the limit saved for the next run, while
	// it was still deciding.
	Deferred bool
}

// Limiter admits calls to one resource, at most Limit at once.
//
//   - The first 429 of a burst multiplies the limit by 0.75, rounded down,
//     never below 1 (3→2→1; halving dropped 3 to 1 at once), and starts a
//     new epoch: only a call admitted after it can start another decrease.
//     The burst is the calls in flight at that moment that had not been
//     refused yet, the refused call among them.
//   - Each later 429 of one of the burst's calls lowers the limit to what
//     the resource took while it refused the burst, never below 1: for each
//     of the burst's refused calls, the most calls not refused (so far)
//     that were in flight at one moment of its life, admitted before it or
//     after, still running or ended since, even before its first 429 came
//     back; the largest of these. NeMo counts these 429s
//     without applying them, so the limit learned a resource that takes 2
//     in four bursts (8→6→4→3→2), each with its refusals and its pause.
//     Counting every call since the last decrease took in a run's earlier
//     calls (plan, analysis) and stopped at 3; counting only the calls
//     still in flight forgot an accepted call that ended before the last
//     refusal came back, and cut to 1 a burst that showed 2. Cutting by
//     one per 429 took 8 to 1 on one burst; counting successes as ending
//     the burst cut a mixed one again and again (against Exa, 64 to 20).
//     Left out, two accepted calls held through a second burst's pause
//     made every one of its four refused, and cut a resource that takes 2
//     to 1. Counting every call that overlapped a refused one, at any time,
//     took calls that ran one after another on the same slot for several,
//     and left a resource that takes 2 at 6. A 429 of a call outside the
//     current burst changes nothing, but that call no longer counts as one
//     the resource took.
//   - A 429 also holds every new admission for its Retry-After, or
//     DefaultCooldown, at most MaxCooldown.
//   - Each run of Limit successes in a row raises the limit by one, up to
//     the ceiling. NeMo waits for 25, which a run of twenty model calls
//     never reaches.
//   - Only a success of a call admitted since the last cut counts toward
//     recovery: a burst's accepted calls ending after its trim are no
//     evidence the trimmed limit can grow.
//   - After a 429 at limit L, recovery in this run stops at L−1. NeMo stops
//     at 110% of L, which at drsh's limits of 2 or 3 rounds to L and climbs
//     straight back into the 429. Recovery is not held at what a burst
//     took: a burst that met a rate window as it reset would pin the run
//     there (7 of 8 refused: 1 for the rest of the run).
//
// A lowered limit binds as calls finish: the ones already in flight run on.
type Limiter struct {
	name     string
	clock    Clock
	onChange func(Change)
	save     func(Change)
	deferred bool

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
	// cuts counts every lowering by a 429, a burst's first and each trim
	// of it after (the epoch moves only at the first). A Deferred slot
	// admitted before a cut may not send (Slot.Sent).
	cuts int
	// live are the slots in flight.
	live map[*Slot]struct{}
	// burst numbers the bursts; refusedIn are the current one's calls that
	// got a 429.
	burst     int
	refusedIn []*Slot
	// seq numbers admissions and ends, to tell which calls were in flight
	// at once (Slot.from, Slot.to).
	seq     uint64
	until   time.Time
	timer   Timer
	waiters []*waiter
	// pending are the changes not yet told to onChange, in the order they
	// were made; publishing is set while one goroutine tells them.
	pending    []*told
	publishing bool
	used       bool
	limited    int
	lowest     int
}

// told is a change waiting to be told to onChange; ready once Save has
// saved it.
type told struct {
	c     Change
	ready bool
}

type waiter struct {
	ch   chan struct{}
	slot *Slot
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
	return &Limiter{name: o.Name, clock: clock, onChange: o.OnChange, save: o.Save, deferred: o.Deferred,
		ceiling: ceiling, limit: start, start: start, cap: ceiling, lowest: start,
		live: map[*Slot]struct{}{}}
}

// Name is the resource the limiter is for.
func (l *Limiter) Name() string { return l.name }

// Slot is one admitted call. Done must be called once it ends.
type Slot struct {
	l     *Limiter
	once  sync.Once
	epoch int
	// cuts is the limiter's cuts at admission.
	cuts int
	// burst is the burst the call belongs to, 0 for none; refused is set
	// once the call got a 429, and void when it was admitted as its caller
	// gave up, and never sent.
	burst         int
	refused, void bool
	// unsent is a Deferred limiter's slot whose call has not gone out yet
	// (Sent).
	unsent bool
	// from and to are the limiter's seq at admission and at the end, to 0
	// while the call runs.
	from, to uint64
	// overlap are the calls in flight at the same time as this one, admitted
	// before it or after: those the resource may have been serving when it
	// got this call, whichever reached it first. Callers run on their own
	// after admission, so a call admitted later can reach the resource,
	// and be answered, before one admitted earlier is refused. Dropped once
	// the call ends, unless it is a refused call of the current burst,
	// whose company is counted again at each of the burst's refusals.
	overlap []*Slot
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
	began := l.clock.Now()
	if len(l.waiters) == 0 && l.admits(began) {
		slot := l.admitLocked()
		l.mu.Unlock()
		return slot, nil
	}
	w := &waiter{ch: make(chan struct{})}
	l.waiters = append(l.waiters, w)
	l.pumpLocked()
	l.mu.Unlock()
	select {
	case <-w.ch:
		// Written before ch closed, and read only by this goroutine.
		w.slot.Queued = l.clock.Now().Sub(began)
		return w.slot, nil
	case <-ctx.Done():
		l.mu.Lock()
		if w.slot != nil {
			// Admitted as the context ended: the slot goes to the next.
			l.inFlight--
			delete(l.live, w.slot)
			w.slot.void = true
			w.slot.overlap = nil
			l.seq++
			w.slot.to = l.seq
		} else {
			l.waiters = slices.DeleteFunc(l.waiters, func(o *waiter) bool { return o == w })
		}
		l.pumpLocked()
		l.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Paused is how much longer a 429 holds every admission, 0 when none does.
func (l *Limiter) Paused() time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(l.until.Sub(l.clock.Now()), 0)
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
// call with Done(Applied) afterwards, which changes nothing more:
// Done(RateLimited) would start the pause again from its end, and
// Done(Other) would reset the run of successes a second time.
func (s *Slot) RateLimited(retryAfter time.Duration) {
	if s == nil {
		return
	}
	l := s.l
	l.mu.Lock()
	ch := l.rateLimitedLocked(retryAfter, s)
	t := l.queueLocked(ch)
	l.pumpLocked()
	l.mu.Unlock()
	l.settle(ch, t)
}

func (l *Limiter) release(o Outcome, retryAfter time.Duration, s *Slot) {
	l.mu.Lock()
	s.Before = l.limit
	l.inFlight--
	delete(l.live, s)
	l.seq++
	s.to = l.seq
	var ch *Change
	switch o {
	case Success:
		// Only a call admitted since the last cut says the resource takes
		// the limit as it stands. A burst's accepted calls, ending after
		// its trim, made a run of `limit` successes at once and raised the
		// limit straight back into the next 429 (2→3 against a provider
		// taking 2). Not counted toward recovery, they break no run either.
		if s.cuts == l.cuts {
			ch = l.succeededLocked()
		}
	case RateLimited:
		ch = l.rateLimitedLocked(retryAfter, s)
	case Applied:
	case Unsent:
		// Never reached the resource: no part of its load, at this
		// burst's later refusals or any other's (busiest).
		s.void = true
	default:
		// Recovery counts consecutive successes: a failure between two of
		// them breaks the run.
		l.streak = 0
	}
	if o != Unsent {
		l.used = true
	}
	s.After = l.limit
	if !s.refused || s.burst != l.burst || s.burst == 0 {
		s.overlap = nil // see Slot.overlap
	}
	t := l.queueLocked(ch)
	l.pumpLocked()
	l.mu.Unlock()
	l.settle(ch, t)
}

// settle saves ch, made by this goroutine, at once (Save), marks its place
// in the queue ready, and tells what is ready. A change is told only once
// it is saved: told first, its event could show 2 while the file still
// held 6, and a run stopped then started the next at 6.
func (l *Limiter) settle(ch *Change, t *told) {
	if ch != nil && l.save != nil {
		l.save(*ch)
	}
	if t != nil {
		l.mu.Lock()
		t.ready = true
		l.mu.Unlock()
	}
	l.publish()
}

// queueLocked adds ch, made under the lock, to the changes to tell, so they
// are told in the order they were made; it is not ready until saved.
func (l *Limiter) queueLocked(ch *Change) *told {
	if ch == nil || l.onChange == nil {
		return nil
	}
	t := &told{c: *ch}
	l.pending = append(l.pending, t)
	return t
}

// publish tells onChange the queued changes in order, outside the lock, so
// admission never waits on what onChange does (a saved file, a surface's
// event). One goroutine tells them at a time; one that finds another at it
// leaves its change to it. Told by the goroutine that made each, a change
// could overtake an earlier one: 6→2 told before 8→6 left both surfaces
// showing 6 and the event stream going backwards.
func (l *Limiter) publish() {
	l.mu.Lock()
	if l.publishing {
		l.mu.Unlock()
		return
	}
	l.publishing = true
	// The first change not yet saved holds the rest back; its own
	// goroutine tells it, and those after it, once saved (settle).
	for len(l.pending) > 0 && l.pending[0].ready {
		c := l.pending[0].c
		l.pending = l.pending[1:]
		l.mu.Unlock()
		l.onChange(c)
		l.mu.Lock()
	}
	l.publishing = false
	l.mu.Unlock()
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
	first := !s.refused
	s.refused = true
	if epoch == l.epoch {
		l.startBurstLocked(s)
		from := l.limit
		l.cap = max(1, from-1)
		l.limit = max(1, from*3/4)
		l.cuts++
		l.lowest = min(l.lowest, l.limit)
		return &Change{Resource: l.name, From: from, To: l.limit, Reason: ReasonRateLimited, RetryAfter: wait}
	}
	if !first || s.burst != l.burst || s.burst == 0 {
		return nil
	}
	l.refusedIn = append(l.refusedIn, s)
	return l.toBurstLocked(wait)
}

// startBurstLocked opens a burst at s's 429: s, and every call in flight
// that belongs to no burst yet, whose later refusals lower the limit to
// what the resource took. A call already in a burst keeps it: moved into
// the new one, a call sent before the first cut that was refused late cut
// the new burst for a load it was never part of.
func (l *Limiter) startBurstLocked(s *Slot) {
	l.epoch++
	l.burst++
	s.burst = l.burst
	for _, r := range l.refusedIn {
		if r.to != 0 {
			r.overlap = nil // ended, and its burst is over
		}
	}
	l.refusedIn = []*Slot{s}
	for o := range l.live {
		if o != s && o.burst == 0 && !o.refused {
			o.burst = l.burst
		}
	}
}

// toBurstLocked lowers the limit to what the resource took while it refused
// the burst: the most calls not refused that were in flight at one moment
// of the life of one of the burst's refused calls.
func (l *Limiter) toBurstLocked(wait time.Duration) *Change {
	took := 1
	for _, m := range l.refusedIn {
		took = max(took, busiest(m))
	}
	if took >= l.limit {
		return nil
	}
	from := l.limit
	l.limit = took
	l.cuts++
	l.lowest = min(l.lowest, l.limit)
	return &Change{Resource: l.name, From: from, To: l.limit, Reason: ReasonRateLimited, RetryAfter: wait}
}

// busiest is the most calls, not refused and sent, in flight at one moment
// while m was: the resource held them all at once, and m was refused then
// or later. Not their count: calls that ran one after another on one slot
// of the resource are one slot.
func busiest(m *Slot) int {
	type span struct{ from, to uint64 }
	var spans []span
	for _, o := range m.overlap {
		if o.refused || o.void || o.unsent {
			continue
		}
		spans = append(spans, span{max(o.from, m.from), min(endOf(o), endOf(m))})
	}
	most := 0
	// Calls in flight together all are at the latest of their starts, so
	// the most is reached at some call's start.
	for _, at := range spans {
		n := 0
		for _, sp := range spans {
			if sp.from <= at.from && at.from < sp.to {
				n++
			}
		}
		most = max(most, n)
	}
	return most
}

// Sent is called just before s's call goes out to the resource
// (Options.Deferred), and reports whether it may. From then on the call is
// part of the resource's load. It may not when a 429 came while the slot
// waited to send: any cut since its admission (a burst's first, or a trim
// of it, which leaves the epoch), or a pause running. Admitted before it,
// the call would go out inside the pause and be taken for one of the
// burst, or go out above a limit a trim had lowered under it. The caller
// ends s as Unsent and asks for a new slot. A nil slot, or one already
// sent, may.
func (s *Slot) Sent() bool {
	if s == nil {
		return true
	}
	l := s.l
	l.mu.Lock()
	defer l.mu.Unlock()
	if !s.unsent || s.to != 0 {
		return true
	}
	if s.cuts != l.cuts || l.clock.Now().Before(l.until) {
		return false
	}
	s.unsent = false
	l.seq++
	s.from = l.seq
	return true
}

// endOf is s's end, or past every seq while it runs.
func endOf(s *Slot) uint64 {
	if s.to == 0 {
		return math.MaxUint64
	}
	return s.to
}

// admitLocked starts a call. Its slot is made here, under the lock, so a
// burst that begins before its caller wakes counts it.
func (l *Limiter) admitLocked() *Slot {
	l.inFlight++
	l.seq++
	s := &Slot{l: l, epoch: l.epoch, cuts: l.cuts, Limit: l.limit, from: l.seq, unsent: l.deferred}
	for o := range l.live {
		s.overlap = append(s.overlap, o)
		o.overlap = append(o.overlap, s)
	}
	l.live[s] = struct{}{}
	return s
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
		w.slot = l.admitLocked()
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
	// Used is whether any call reached the resource: ended other than
	// Unsent. Set on admission, a run whose searches all found every
	// instance resting closed as a clean run, and raised the saved limit.
	Used bool
	// RateLimited counts the 429s, dampened or not.
	RateLimited int
	// Start, Limit and Lowest are the limit at the start, now, and at its
	// lowest; Ceiling is the most it may reach; Queued is waiters in line.
	Start, Limit, Lowest, Ceiling, Queued int
}

// Stats is what the limiter saw so far.
func (l *Limiter) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return Stats{Used: l.used, RateLimited: l.limited, Start: l.start, Limit: l.limit, Lowest: l.lowest, Ceiling: l.ceiling, Queued: len(l.waiters)}
}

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

// Limit is the current limit.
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
