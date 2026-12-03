package limit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock a test moves by hand; timers fire on Advance.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	c    *fakeClock
	at   time.Time
	f    func()
	done bool
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.done && !t.at.After(c.now) {
			t.done = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
}

func acquire(t *testing.T, l *Limiter) *Slot {
	t.Helper()
	s, err := l.Acquire(context.Background())
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	return s
}

// pending starts an Acquire and returns a channel that gets its slot.
func pending(l *Limiter, ctx context.Context) chan *Slot {
	ch := make(chan *Slot, 1)
	go func() {
		s, err := l.Acquire(ctx)
		if err != nil {
			close(ch)
			return
		}
		ch <- s
	}()
	return ch
}

// waitQueued waits until n callers are queued.
func waitQueued(t *testing.T, l *Limiter, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		q := len(l.waiters)
		l.mu.Unlock()
		if q == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("never saw %d queued", n)
}

func admitted(ch chan *Slot) bool {
	select {
	case s := <-ch:
		if s != nil {
			ch <- s
			return true
		}
		return false
	case <-time.After(20 * time.Millisecond):
		return false
	}
}

func TestDecreaseIsThreeQuartersWithFloorOne(t *testing.T) {
	for _, tc := range []struct{ from, want int }{{8, 6}, {6, 4}, {4, 3}, {3, 2}, {2, 1}, {1, 1}} {
		clk := newClock()
		l := New(Options{Name: "model", Ceiling: tc.from, Clock: clk})
		acquire(t, l).Done(RateLimited, 0)
		if got := l.Limit(); got != tc.want {
			t.Errorf("limit %d after a 429 = %d, want %d", tc.from, got, tc.want)
		}
	}
}

// A burst of 8 calls with 7 refused shows the resource takes one: the
// first 429 starts the decrease, the others take the limit to what the
// burst showed. Applied once per burst, the limit took four bursts and four
// pauses to get from 8 to 2. A 429 of a call admitted after that starts a
// new decrease.
func TestBurstOf429sLowersToWhatItShowedAndANewCallLowersAgain(t *testing.T) {
	clk := newClock()
	var changes []Change
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk, OnChange: func(c Change) { changes = append(changes, c) }})
	slots := make([]*Slot, 8)
	for i := range slots {
		slots[i] = acquire(t, l)
	}
	for _, s := range slots[:7] {
		s.Done(RateLimited, 0)
	}
	if got := l.Limit(); got != 1 {
		t.Fatalf("limit after a burst of 8 with 7 429s = %d, want 1 (8 − 7)", got)
	}
	if st := l.Stats(); st.RateLimited != 7 {
		t.Errorf("RateLimited = %d, want every 429 counted", st.RateLimited)
	}
	slots[7].Done(Success, 0)
	clk.Advance(DefaultCooldown)
	acquire(t, l).Done(Success, 0) // a run of `limit` (1) successes raises it
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit after a success at 1 = %d, want 2", got)
	}
	acquire(t, l).Done(RateLimited, 0)
	if got := l.Limit(); got != 1 {
		t.Fatalf("limit 2 after a 429 of a later call = %d, want 1 (a new decrease)", got)
	}
	if len(changes) < 2 || changes[0].Reason != ReasonRateLimited || changes[0].From != 8 || changes[0].To != 6 {
		t.Errorf("changes = %+v", changes)
	}
	for _, c := range changes {
		if c.Reason == ReasonRateLimited && c.To >= c.From {
			t.Errorf("rate-limited change %+v does not lower the limit", c)
		}
	}
}

func TestRaisesAfterLimitSuccessesNeverAboveCeiling(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "search", Ceiling: 3, Start: 1, Clock: clk})
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit 1 after 1 success = %d, want 2", got)
	}
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit 2 after 1 success = %d, want 2", got)
	}
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 3 {
		t.Fatalf("limit 2 after 2 successes = %d, want 3", got)
	}
	for range 10 {
		acquire(t, l).Done(Success, 0)
	}
	if got := l.Limit(); got != 3 {
		t.Fatalf("limit = %d, past its ceiling of 3", got)
	}
}

func TestRecoveryStopsBelowTheLimitThatGotA429(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	acquire(t, l).Done(RateLimited, 0) // 8 → 6, recovery stops at 7
	clk.Advance(DefaultCooldown)
	for range 100 {
		acquire(t, l).Done(Success, 0)
	}
	if got := l.Limit(); got != 7 {
		t.Fatalf("recovered to %d, want 7 (one below the limit that got the 429)", got)
	}
}

func TestCooldownHoldsNewAdmissionsCappedAtAMinute(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 4, Clock: clk})
	acquire(t, l).Done(RateLimited, time.Hour)
	ch := pending(l, context.Background())
	waitQueued(t, l, 1)
	clk.Advance(59 * time.Second)
	if admitted(ch) {
		t.Fatal("admitted during the cooldown")
	}
	clk.Advance(time.Second)
	if !admitted(ch) {
		t.Fatal("not admitted once a minute passed: Retry-After is capped at a minute")
	}
}

func TestDefaultCooldownWithoutRetryAfter(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 4, Clock: clk})
	acquire(t, l).Done(RateLimited, 0)
	ch := pending(l, context.Background())
	waitQueued(t, l, 1)
	clk.Advance(DefaultCooldown - time.Millisecond)
	if admitted(ch) {
		t.Fatal("admitted before the default cooldown ended")
	}
	clk.Advance(time.Millisecond)
	if !admitted(ch) {
		t.Fatal("not admitted after the default cooldown")
	}
}

func TestCancelWhileQueuedTakesNoSlot(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 1, Clock: clk})
	held := acquire(t, l)
	ctx, cancel := context.WithCancel(context.Background())
	ch := pending(l, ctx)
	waitQueued(t, l, 1)
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("a cancelled Acquire returned a slot")
	}
	waitQueued(t, l, 0)
	held.Done(Success, 0)
	s := acquire(t, l)
	if l.inFlight != 1 {
		t.Errorf("in flight = %d, want 1: the cancelled wait must not hold a slot", l.inFlight)
	}
	s.Done(Success, 0)
	if _, err := l.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Acquire on a cancelled ctx = %v", err)
	}
}

func TestLoweringBindsAsCallsDrain(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 4, Clock: clk})
	slots := []*Slot{acquire(t, l), acquire(t, l), acquire(t, l), acquire(t, l)}
	slots[0].Done(RateLimited, 0) // 4 → 3, three still in flight
	clk.Advance(DefaultCooldown)
	ch := pending(l, context.Background())
	waitQueued(t, l, 1)
	if admitted(ch) {
		t.Fatal("admitted with 3 in flight at a limit of 3")
	}
	slots[1].Done(Other, 0)
	if !admitted(ch) {
		t.Fatal("not admitted once a call finished below the lowered limit")
	}
}

func TestQueuedCallsStartInOrder(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 1, Clock: clk})
	held := acquire(t, l)
	first := pending(l, context.Background())
	waitQueued(t, l, 1)
	second := pending(l, context.Background())
	waitQueued(t, l, 2)
	held.Done(Success, 0)
	if !admitted(first) || admitted(second) {
		t.Fatal("the first queued call did not start first")
	}
}

func TestStoreKeepsLoweredLimitAndRecoversPerCleanRun(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	key := Key("model", "harness pi", "m")

	// A run rate-limited from 3 saves 2 the moment the limit falls.
	r := Open(store, key, 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(RateLimited, 0)
	if e, ok := store.Get(key); !ok || e.Limit != 2 {
		t.Fatalf("after a 429 the entry is %+v, %v; want 2", e, ok)
	}
	r.Close()

	// One more in a later run: 2 → 1.
	var notices []Change
	r = Open(store, key, 3, Options{Name: "model", Ceiling: 3, Clock: clk}, func(c Change) { notices = append(notices, c) })
	if r.Limit() != 2 || len(notices) != 1 || notices[0].Reason != ReasonSaved || notices[0].To != 2 {
		t.Fatalf("second run starts at %d with notices %+v; want 2 and one saved notice", r.Limit(), notices)
	}
	acquire(t, r.Limiter).Done(RateLimited, 0)
	r.Close()

	// At ceiling 3, a saved 1 becomes 2 after one clean run, and is gone
	// after the second.
	r = Open(store, key, 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(Success, 0)
	r.Close()
	if e, _ := store.Get(key); e.Limit != 2 {
		t.Fatalf("after a clean run from 1 the entry is %d, want 2", e.Limit)
	}
	r = Open(store, key, 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(Success, 0)
	r.Close()
	if e, ok := store.Get(key); ok {
		t.Fatalf("entry %+v survived a clean run reaching the ceiling", e)
	}
	if _, err := os.Stat(store.Path); !os.IsNotExist(err) {
		t.Errorf("an empty store left its file: %v", err)
	}
}

func TestCancelledRunKeepsItsLoweredLimit(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "k", 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(RateLimited, 0)
	// No Close: the run was killed.
	if e, ok := store.Get("k"); !ok || e.Limit != 2 {
		t.Fatalf("entry = %+v, %v; want the 2 saved at the 429", e, ok)
	}
}

func TestSavedLimitExpiresAfterADay(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("k", 1)
	clk.Advance(MaxAge + time.Second)
	r := Open(store, "k", 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	if r.Limit() != 3 {
		t.Fatalf("an expired entry started the run at %d, want the ceiling", r.Limit())
	}
}

func TestBrokenStoreStartsAtTheCeiling(t *testing.T) {
	path := filepath.Join(t.TempDir(), StoreFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := Open(Store{Path: path}, "k", 3, Options{Name: "model", Ceiling: 3}, nil)
	if r.Limit() != 3 {
		t.Fatalf("a broken file started the run at %d", r.Limit())
	}
	// And a store with no path keeps nothing, quietly.
	r = Open(Store{}, "k", 3, Options{Name: "model", Ceiling: 3}, nil)
	acquire(t, r.Limiter).Done(RateLimited, 0)
	r.Close()
}

func TestUnusedResourceLeavesItsEntry(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("search", 1)
	r := Open(store, "search", 3, Options{Name: "search", Ceiling: 3, Clock: clk}, nil)
	r.Close()
	if e, _ := store.Get("search"); e.Limit != 1 {
		t.Fatalf("a run that never searched changed the entry to %d", e.Limit)
	}
}

func TestLowerSettingWinsAndLeavesTheEntry(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("k", 2)
	r := Open(store, "k", 8, Options{Name: "model", Ceiling: 1, Clock: clk}, nil)
	if r.Limit() != 1 {
		t.Fatalf("--concurrency 1 under a saved 2 started at %d", r.Limit())
	}
	acquire(t, r.Limiter).Done(Success, 0)
	r.Close()
	if e, _ := store.Get("k"); e.Limit != 2 {
		t.Fatalf("a run held under the entry by its own setting changed it to %d", e.Limit)
	}
}

func TestGentleRunDoesNotRemoveTheEntryAtItsOwnCeiling(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("k", 2)
	r := Open(store, "k", 8, Options{Name: "model", Ceiling: 2, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(Success, 0)
	r.Close()
	if e, ok := store.Get("k"); !ok || e.Limit != 3 {
		t.Fatalf("entry = %+v, %v; want 3: removal is at the configured ceiling, not a gentle run's", e, ok)
	}
}

func TestEndpointDropsCredentialsAndQuery(t *testing.T) {
	got := Endpoint("https://user:secret@api.example.com:8443/v1/?key=abc#frag")
	if got != "https://api.example.com:8443/v1" {
		t.Fatalf("Endpoint = %q", got)
	}
	if strings.Contains(got, "secret") || strings.Contains(got, "abc") {
		t.Fatal("credential kept")
	}
}

// Recovery counts consecutive successes. At limit 2 a success, a 500 and a
// success raised the limit, as if the failure had not happened.
func TestFailureBreaksTheRecoveryStreak(t *testing.T) {
	l := New(Options{Name: "model", Ceiling: 3, Start: 2, Clock: newClock()})
	acquire(t, l).Done(Success, 0)
	acquire(t, l).Done(Other, 0)
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("success, failure, success raised the limit to %d, want 2", got)
	}
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 3 {
		t.Fatalf("two successes in a row left the limit at %d, want 3", got)
	}
}

// A 429 at the floor saves nothing. A run held at 1 by its own setting
// that took one wrote a shared limit of 1 for runs that start at 8.
func TestRateLimitAtTheFloorSavesNothing(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "k", 8, Options{Name: "model", Ceiling: 1, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(RateLimited, 0)
	if e, ok := store.Get("k"); ok {
		t.Fatalf("a 429 at the floor saved %+v", e)
	}
}

// A saved-limits file holding null decoded to a nil map, and the first 429
// that saved a limit panicked writing into it.
func TestNullStoreFileIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), StoreFile)
	if err := os.WriteFile(path, []byte("null"), 0o644); err != nil {
		t.Fatal(err)
	}
	clk := newClock()
	store := Store{Path: path, Now: clk.Now}
	r := Open(store, "k", 3, Options{Name: "model", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(RateLimited, 0)
	if e, ok := store.Get("k"); !ok || e.Limit != 2 {
		t.Fatalf("entry after a 429 = %+v, %v; want 2", e, ok)
	}
}

// A burst's answers come back mixed. Each success between its 429s opened
// a new burst, and against Exa one burst of 64 searches took the limit from
// 64 to 20 in four steps. A burst's refusals come back at once and the
// calls the resource took run on: its limit ends at those, and only a call
// admitted after that may lower it again.
func TestMixedBurstLowersToTheCallsItTook(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "search", Ceiling: 8, Clock: clk})
	slots := make([]*Slot, 8)
	for i := range slots {
		slots[i] = acquire(t, l)
	}
	for _, s := range slots[:4] {
		s.Done(RateLimited, 0)
	}
	if got := l.Limit(); got != 4 {
		t.Fatalf("4 of 8 refused, 4 still running: limit %d, want 4", got)
	}
	for _, s := range slots[4:] {
		s.Done(Success, 0)
	}
	clk.Advance(DefaultCooldown)
	acquire(t, l).Done(RateLimited, 0)
	if got := l.Limit(); got != 3 {
		t.Fatalf("a 429 of a call admitted after the decrease left the limit at %d, want 3", got)
	}
}

// A live run against a provider that takes 2: the plan and the analysis
// had gone through, then the fact-check sent 5 parts, the provider took 2
// and refused 3. Counted from every call since the last decrease (the
// earlier ones too), the limit stopped at 3; the 3 retries went out beside
// the 2 still running, were all refused, and that burst read as one that
// took none: 1. Taken from the calls still in flight, it is 2, and the
// retries wait for one of those 2 to end.
func TestBurstAfterEarlierCallsLowersToTheCallsInFlight(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	for range 3 { // plan, follow-ups, analysis, one after another
		acquire(t, l).Done(Success, 0)
	}
	parts := make([]*Slot, 5)
	for i := range parts {
		parts[i] = acquire(t, l)
	}
	for _, s := range parts[2:] {
		s.Done(RateLimited, 0)
	}
	if got := l.Limit(); got != 2 {
		t.Fatalf("5 parts, 3 refused, 2 running: limit %d, want 2", got)
	}
	clk.Advance(DefaultCooldown)
	retry := pending(l, context.Background())
	waitQueued(t, l, 1)
	if admitted(retry) {
		t.Fatal("a retry went out beside the 2 calls the provider is running")
	}
	parts[0].Done(Success, 0)
	if !admitted(retry) {
		t.Fatal("the retry was not admitted once one of the 2 ended")
	}
}

// A slot says the limit it was admitted under and the limit around its own
// outcome, read under the lock. Read from Limit() after the fact, a call
// admitted at 8 that saw another call's 429 recorded only the lowered 6.
func TestSlotRecordsTheLimitsAroundIt(t *testing.T) {
	l := New(Options{Name: "model", Ceiling: 8, Clock: newClock()})
	a, b := acquire(t, l), acquire(t, l)
	b.Done(RateLimited, 0)
	a.Done(Success, 0)
	if a.Limit != 8 || b.Limit != 8 {
		t.Errorf("admitted under %d and %d, want 8 and 8", a.Limit, b.Limit)
	}
	if b.Before != 8 || b.After != 6 {
		t.Errorf("the 429's slot saw %d → %d, want 8 → 6", b.Before, b.After)
	}
	if a.Before != 6 || a.After != 6 {
		t.Errorf("the later success saw %d → %d, want 6 → 6", a.Before, a.After)
	}
}

// A 429 that came back in the middle of a call (a search falling back to
// another request) holds new admissions from when it arrived, for the
// longest pause any call has asked for; the call ending afterwards does not
// start the pause again. Applied at the call's end, the pause let the call's
// own fallbacks through, and started over once it ended.
func TestRateLimitedHoldsFromArrivalAndTheEndAddsNoPause(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "search", Ceiling: 4, Clock: clk})
	a, b := acquire(t, l), acquire(t, l)
	a.RateLimited(time.Second)
	b.RateLimited(3 * time.Second) // another call's longer pause
	if got := l.Limit(); got != 1 {
		t.Fatalf("limit after both calls of a burst got 429s = %d, want 1 (none went through)", got)
	}
	clk.Advance(500 * time.Millisecond)
	// Their fallbacks answered, inside the pause. Done(RateLimited) here
	// started the pause over, from now.
	a.Done(Other, 0)
	b.Done(Other, 0)
	ch := pending(l, context.Background())
	waitQueued(t, l, 1)
	clk.Advance(time.Second)
	if admitted(ch) {
		t.Fatal("admitted when the shorter pause ended, inside the longer one")
	}
	clk.Advance(1500 * time.Millisecond)
	if !admitted(ch) {
		t.Fatal("not admitted when the longest pause, counted from its 429, ended")
	}
	if st := l.Stats(); st.RateLimited != 2 {
		t.Errorf("RateLimited = %d, want the two 429s", st.RateLimited)
	}
}
