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

// burstOf8Taking2 sends 8 calls at a limit of 8 and has the resource
// refuse 6 of them, the 2 it took still running; it returns those 2.
func burstOf8Taking2(t *testing.T, l *Limiter) []*Slot {
	t.Helper()
	slots := make([]*Slot, 8)
	for i := range slots {
		slots[i] = acquire(t, l)
	}
	for _, s := range slots[2:] {
		s.Done(RateLimited, 0)
	}
	return slots[:2]
}

// A burst of 8 calls with 6 refused shows the resource takes two: the
// first 429 opens one decrease, the others trim the limit to what the burst
// showed. Applied once per burst, the limit took four bursts and four
// pauses to get from 8 to 2. The burst's 2 accepted calls ending after it
// do not raise it again: counted as a run of 2 successes at 2, they took it
// to 3, and the next round drew a 429 the burst had already shown.
func TestBurstOf429sLowersToWhatItShowedInOneDecrease(t *testing.T) {
	var changes []Change
	l := New(Options{Name: "model", Ceiling: 8, Clock: newClock(), OnChange: func(c Change) { changes = append(changes, c) }})
	took := burstOf8Taking2(t, l)
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit after a burst of 8 with 6 429s = %d, want 2 (8 − 6)", got)
	}
	if l.burst != 1 || l.epoch != 1 {
		t.Errorf("one burst opened %d bursts and %d decreases, want 1 of each (the rest are its trims)", l.burst, l.epoch)
	}
	if st := l.Stats(); st.RateLimited != 6 {
		t.Errorf("RateLimited = %d, want every 429 counted", st.RateLimited)
	}
	took[0].Done(Success, 0)
	took[1].Done(Success, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit after the burst's 2 accepted calls ended = %d, want 2 (they are no new evidence)", got)
	}
	if len(changes) == 0 || changes[0].From != 8 || changes[0].To != 6 {
		t.Fatalf("changes = %+v, want the decrease 8 → 6 first", changes)
	}
	for _, c := range changes {
		if c.Reason != ReasonRateLimited || c.To >= c.From {
			t.Errorf("change %+v: want only decreases", c)
		}
	}
}

// After the trim, calls admitted since count toward recovery as before, and
// a 429 of one starts a new decrease.
func TestCallsAfterATrimRecoverAndANewCallLowersAgain(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	for _, s := range burstOf8Taking2(t, l) {
		s.Done(Success, 0)
	}
	clk.Advance(DefaultCooldown)
	acquire(t, l).Done(Success, 0)
	acquire(t, l).Done(Success, 0)
	if got := l.Limit(); got != 3 {
		t.Fatalf("limit after 2 successes admitted after the trim = %d, want 3 (recovery)", got)
	}
	acquire(t, l).Done(RateLimited, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("limit 3 after a 429 of a later call = %d, want 2 (a new decrease)", got)
	}
}

// A burst that meets a rate window as it resets: 1 of 8 taken, 7 refused,
// the limit trimmed to 1. Held at what the burst took, it stayed at 1 for
// the rest of the run while every later call went through; calls admitted
// after the pause raise it again, up to one below the limit that got the
// 429.
func TestBurstAtARateWindowRecoversOnLaterCalls(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	slots := make([]*Slot, 8)
	for i := range slots {
		slots[i] = acquire(t, l)
	}
	for _, s := range slots[1:] {
		s.Done(RateLimited, 0)
	}
	slots[0].Done(Success, 0)
	if got := l.Limit(); got != 1 {
		t.Fatalf("1 of 8 taken: limit %d, want 1", got)
	}
	clk.Advance(DefaultCooldown)
	for range 100 {
		acquire(t, l).Done(Success, 0)
	}
	if got := l.Limit(); got != 7 {
		t.Fatalf("after 100 successes past the window: limit %d, want 7 (one below the 8 that got the 429)", got)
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

// A run's decreases are saved from the goroutines that saw them, after the
// limiter's lock is let go. Two that overlapped could each read the file
// before the other wrote it, and the later rename won: a 6 saved over the 2
// saved just before, and the next run started at 6 against a resource
// that takes 2. Whatever the order, the lowest saved stands.
func TestOverlappingDecreasesSaveTheLowest(t *testing.T) {
	for range 20 {
		clk := newClock()
		store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
		r := Open(store, "k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
		var wg sync.WaitGroup
		for n := 7; n >= 1; n-- {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.lowered(n)
			}()
		}
		wg.Wait()
		if e, ok := store.Get("k"); !ok || e.Limit != 1 {
			t.Fatalf("after overlapping saves of 7…1 the entry is %+v, %v; want 1", e, ok)
		}
	}
}

// Two runs in one process (serve's research run and a question about an
// older report) share the model's entry. The research run opened it at 7;
// the other run's 429 lowered it to 5 while the first was still going. The
// first then ended clean and, from the 7 it had read, stepped the entry to
// 8, the ceiling, and removed it: the 5 the provider had just taught was
// gone for the next run.
func TestCleanRunLeavesAnEntryAnotherRunLowered(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("k", 7)
	research := Open(store, "k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	clk.Advance(time.Minute)
	ask := Open(store, "k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	acquire(t, ask.Limiter).Done(RateLimited, 0) // 7 → 5, saved
	acquire(t, research.Limiter).Done(Success, 0)
	research.Close()
	if e, ok := store.Get("k"); !ok || e.Limit != 5 {
		t.Fatalf("after a clean run opened at 7 ended, the entry is %+v, %v; want the 5 saved meanwhile", e, ok)
	}
	// With nothing changed since it opened, a clean run still steps it up.
	again := Open(store, "k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	acquire(t, again.Limiter).Done(Success, 0)
	again.Close()
	if e, _ := store.Get("k"); e.Limit != 6 {
		t.Errorf("a clean run from an unchanged 5 left %d, want 6", e.Limit)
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

// A burst of 8 against a resource that takes 2, with one of the 2 ending
// before the last refusal comes back. Counted from the calls still in
// flight, that last refusal found 1 and cut the limit to 1; the burst
// showed 2, and its accepted call is counted whether it is still running
// or done.
func TestInterleavedBurstCountsTheCallsItTookAfterTheyEnd(t *testing.T) {
	l := New(Options{Name: "model", Ceiling: 8, Clock: newClock()})
	slots := make([]*Slot, 8)
	for i := range slots {
		slots[i] = acquire(t, l)
	}
	took, refused := slots[:2], slots[2:]
	refused[0].Done(RateLimited, 0)
	refused[1].Done(RateLimited, 0)
	took[0].Done(Success, 0)
	for _, s := range refused[2:5] {
		s.Done(RateLimited, 0)
	}
	took[1].Done(Success, 0)
	refused[5].Done(RateLimited, 0)
	if got := l.Limit(); got != 2 {
		t.Fatalf("burst of 8, 2 taken (one ended mid-burst), 6 refused: limit %d, want 2", got)
	}
}

// One burst of 64 searches against an engine that takes about 30: 30 go
// through, 34 are refused. Cut by a quarter once per burst, the limit went
// 64→48→36→27→20 over four bursts, well under what the engine takes. The
// burst's refusals must land it at the 30 it took, and never below on the
// way, whether the accepted calls are still running when the refusals come
// back or some ended first.
func TestBurstOf64Against30LandsAt30(t *testing.T) {
	for _, endedFirst := range []int{0, 15, 30} {
		lowest := 64
		l := New(Options{Name: "search", Ceiling: 64, Clock: newClock(), OnChange: func(c Change) { lowest = min(lowest, c.To) }})
		slots := make([]*Slot, 64)
		for i := range slots {
			slots[i] = acquire(t, l)
		}
		took, refused := slots[:30], slots[30:]
		for _, s := range took[:endedFirst] {
			s.Done(Success, 0)
		}
		for _, s := range refused {
			s.Done(RateLimited, 0)
		}
		for _, s := range took[endedFirst:] {
			s.Done(Success, 0)
		}
		if got := l.Limit(); got != 30 {
			t.Errorf("%d of the 30 taken ended before the refusals: limit %d, want 30", endedFirst, got)
		}
		if lowest < 30 {
			t.Errorf("%d of the 30 taken ended before the refusals: limit fell to %d on the way", endedFirst, lowest)
		}
	}
}

// One refusal in a burst the resource otherwise took is no evidence that it
// takes much less: the limit is cut by a quarter, not to the calls that
// went through nor below. (The successes after it may raise it again.)
func TestOneRefusalAmongManySuccessesCutsAQuarterAtMost(t *testing.T) {
	for _, at := range []int{0, 10, 19} { // the refusal's place among the ends
		lowest := 20
		l := New(Options{Name: "search", Ceiling: 20, Clock: newClock(), OnChange: func(c Change) { lowest = min(lowest, c.To) }})
		slots := make([]*Slot, 20)
		for i := range slots {
			slots[i] = acquire(t, l)
		}
		for i, s := range slots {
			if i == at {
				s.Done(RateLimited, 0)
				continue
			}
			s.Done(Success, 0)
		}
		if lowest != 15 {
			t.Errorf("one refusal among 20, after %d ends: limit fell to %d, want 15 (20 × 3/4)", at, lowest)
		}
	}
}

// A call sent before the first cut that is still waiting for its answer
// when a later burst begins stays in the first burst. Moved into the later
// one, its first 429, arriving late, cut that burst for a load it was never
// part of (8 → 6 → 4, then 2). A second 429 of a call already refused (a
// search going on to its fallback) changes nothing either.
func TestRefusalFromAnEarlierBurstLeavesTheLaterOne(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	a, b := acquire(t, l), acquire(t, l)
	a.RateLimited(0) // burst 1 (a, b): 8 → 6
	clk.Advance(DefaultCooldown)
	c, d, e := acquire(t, l), acquire(t, l), acquire(t, l)
	c.Done(RateLimited, 0) // burst 2 (c, d, e): 6 → 4
	if got := l.Limit(); got != 4 {
		t.Fatalf("after the second burst's first 429: limit %d, want 4", got)
	}
	b.Done(RateLimited, 0) // b, sent before the first cut, refused late
	a.RateLimited(0)       // a's fallback refused too
	a.Done(Other, 0)
	if got := l.Limit(); got != 4 {
		t.Errorf("calls of the earlier burst lowered the later one to %d, want 4", got)
	}
	if st := l.Stats(); st.RateLimited != 4 {
		t.Errorf("RateLimited = %d, want every 429 counted", st.RateLimited)
	}
	d.Done(RateLimited, 0)
	if got := l.Limit(); got != 1 {
		t.Errorf("the later burst's second refusal (3 calls, 2 refused): limit %d, want 1", got)
	}
	e.Done(Success, 0)
}

// Calls of an earlier burst still running through a later one hold slots of
// the resource all along, and count as calls it took. Left out, a resource
// that takes 2, holding two accepted calls through the second burst, refused
// all four of its new calls, and the burst cut the limit, and the saved
// entry, to 1.
func TestCallsHeldThroughALaterBurstCountAsTaken(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	a, b, c := acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter)
	c.Done(RateLimited, 0) // burst 1 (a, b, c): 8 → 6; a and b run on
	if got := r.Limit(); got != 6 {
		t.Fatalf("after the first 429: limit %d, want 6", got)
	}
	clk.Advance(DefaultCooldown)
	d, e, f, g := acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter)
	for _, s := range []*Slot{d, e, f, g} {
		s.Done(RateLimited, 0) // a and b hold both of the resource's slots
	}
	if got := r.Limit(); got != 2 {
		t.Errorf("a burst refused in full while two calls ran: limit %d, want 2", got)
	}
	a.Done(Success, 0)
	b.Done(Success, 0)
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v), want limit 2", e, ok)
	}
}

// A call that held a slot while a later burst was sent counts even when its
// own answer arrives before the burst's first 429 does: the resource was
// serving it when it refused the burst. Counted only while still running,
// a's success landing first left b alone held, and the four refusals cut a
// resource that takes 2, and the saved entry, to 1.
func TestCallThatEndedBeforeTheBurstsFirst429StillHeldASlot(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	a, b, c := acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter)
	c.Done(RateLimited, 0) // burst 1: 8 → 6; a and b run on
	clk.Advance(DefaultCooldown)
	d, e, f, g := acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter)
	a.Done(Success, 0) // a's answer reaches the client first
	for _, s := range []*Slot{d, e, f, g} {
		s.Done(RateLimited, 0)
	}
	if got := r.Limit(); got != 2 {
		t.Errorf("limit %d, want 2: a and b held the resource's two slots", got)
	}
	b.Done(Success, 0)
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v), want limit 2", e, ok)
	}
}

// A call that ended before any of a burst's calls was sent held no slot
// while the resource refused it, and does not count.
func TestCallEndedBeforeTheBurstWasSentDoesNotCount(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk})
	a, b, c := acquire(t, l), acquire(t, l), acquire(t, l)
	c.Done(RateLimited, 0) // 8 → 6
	a.Done(Success, 0)
	b.Done(Success, 0)
	clk.Advance(DefaultCooldown)
	d, e, f := acquire(t, l), acquire(t, l), acquire(t, l)
	d.Done(RateLimited, 0) // 6 → 4
	e.Done(RateLimited, 0)
	if got := l.Limit(); got != 1 {
		t.Errorf("limit %d, want 1: of three calls sent alone, the resource took one", got)
	}
	f.Done(Success, 0)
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

// Changes are told in the order they were made, though each is told outside
// the lock: a decrease to 2 made while the decrease to 6 was still being
// told (its file being written, its event sent) waits behind it. Told by
// the goroutine that made it, 6→2 could come first, and both surfaces then
// replaced their line with 6. Admission does not wait on the telling.
func TestChangesAreToldInTheOrderTheyWereMade(t *testing.T) {
	clk := newClock()
	hold, held := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var told []Change
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk, OnChange: func(c Change) {
		if c.From == 8 {
			close(held)
			<-hold // the first change's telling is slow
		}
		mu.Lock()
		told = append(told, c)
		mu.Unlock()
	}})
	a, b, c, d := acquire(t, l), acquire(t, l), acquire(t, l), acquire(t, l)
	first := make(chan struct{})
	go func() {
		a.Done(RateLimited, 0) // 8 → 6, told slowly
		close(first)
	}()
	<-held
	b.Done(RateLimited, 0) // burst of four, two refused: 6 → 2
	c.Done(Success, 0)     // leaves room under 2
	mu.Lock()
	early := len(told)
	mu.Unlock()
	if early != 0 {
		t.Errorf("%d later changes told before the first", early)
	}
	clk.Advance(DefaultCooldown)
	short, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if s, err := l.Acquire(short); err != nil {
		t.Errorf("admission waited on the telling: %v", err)
	} else {
		s.Done(Other, 0)
	}
	close(hold)
	<-first
	d.Done(Success, 0)
	mu.Lock()
	defer mu.Unlock()
	if len(told) == 0 || told[0].From != 8 || told[len(told)-1].To != l.Limit() {
		t.Fatalf("told %+v, want 8→… first and the current limit %d last", told, l.Limit())
	}
	for i := 1; i < len(told); i++ {
		if told[i].From != told[i-1].To {
			t.Errorf("told %+v: change %d does not follow from the one before", told, i)
		}
	}
}

// Calls run on their own after admission, so the provider can get them in
// another order. Six admitted first and two admitted last: the provider
// takes the last two, answers them before the client hears of any refusal,
// and refuses the six. Counted only when admitted before a burst's call,
// the two were in no overlap of the six, and the refusals cut a resource
// that takes 2, and the saved entry, to 1.
func TestCallsAdmittedAfterTheBurstsCallsStillHeldSlots(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	var refused []*Slot
	for range 6 {
		refused = append(refused, acquire(t, r.Limiter))
	}
	a, b := acquire(t, r.Limiter), acquire(t, r.Limiter)
	a.Done(Success, 0) // answered before any 429 reaches the client
	b.Done(Success, 0)
	for _, s := range refused {
		s.Done(RateLimited, 0)
	}
	if got := r.Limit(); got != 2 {
		t.Errorf("limit %d, want 2: the provider was serving a and b", got)
	}
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v), want limit 2", e, ok)
	}
}

// A decrease is saved the moment it is made, whatever the earlier change's
// event is doing. Saved through the ordered telling, 6→2 waited for 8→6's
// event to be delivered, the file held 6 meanwhile, and a run killed then
// sent the next one into the 429s at 6. The events still come in order.
func TestDecreaseIsSavedWhileAnEarlierEventIsHeld(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	hold, held := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var told []Change
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk, OnChange: func(c Change) {
		if c.From == 8 {
			close(held)
			<-hold // the 8→6 event's delivery blocks
		}
		mu.Lock()
		told = append(told, c)
		mu.Unlock()
	}}, nil)
	a, b, c, d := acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter), acquire(t, r.Limiter)
	first := make(chan struct{})
	go func() {
		a.Done(RateLimited, 0) // 8 → 6
		close(first)
	}()
	<-held
	b.Done(RateLimited, 0) // burst of four, two refused: 6 → 2
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v) while 8→6's event was held, want 2", e, ok)
	}
	close(hold)
	<-first
	c.Done(Other, 0)
	d.Done(Other, 0)
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 2 || told[0].From != 8 || told[0].To != 6 || told[1].From != 6 || told[1].To != 2 {
		t.Errorf("told %+v, want 8→6 then 6→2", told)
	}
}

// Only the calls in flight with a refused call show the resource was busy
// when it refused. A long call a ran while five short ones came and went on
// the resource's other slot; then b was taken and six more refused, with a
// and b running. Counted from a's company, the five, ended before anything
// was refused, made seven calls taken, and the limit and the saved entry
// stayed at 6 against a resource that takes 2.
func TestShortCallsBeforeTheBurstDoNotCount(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	a := acquire(t, r.Limiter)
	for range 5 {
		acquire(t, r.Limiter).Done(Success, 0)
	}
	b := acquire(t, r.Limiter)
	var refused []*Slot
	for range 6 {
		refused = append(refused, acquire(t, r.Limiter))
	}
	for _, s := range refused {
		s.Done(RateLimited, 0)
	}
	if got := r.Limit(); got != 2 {
		t.Errorf("limit %d, want 2: a and b were all the resource took", got)
	}
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v), want limit 2", e, ok)
	}
	a.Done(Success, 0)
	b.Done(Success, 0)
}

// A change is told only once it is saved. With 8→6's event held and 6→2's
// save slow, releasing the event told 6→2 at once while the file still held
// 6, and a run stopped then started the next at 6.
func TestChangeIsToldOnlyOnceSaved(t *testing.T) {
	clk := newClock()
	holdEvent, eventHeld := make(chan struct{}), make(chan struct{})
	holdSave, saveHeld := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var told []Change
	saved := 0
	l := New(Options{Name: "model", Ceiling: 8, Clock: clk,
		OnChange: func(c Change) {
			if c.From == 8 {
				close(eventHeld)
				<-holdEvent
			}
			mu.Lock()
			told = append(told, c)
			mu.Unlock()
		},
		Save: func(c Change) {
			if c.To == 2 {
				close(saveHeld)
				<-holdSave
			}
			mu.Lock()
			saved = c.To
			mu.Unlock()
		}})
	a, b, c, d := acquire(t, l), acquire(t, l), acquire(t, l), acquire(t, l)
	first, second := make(chan struct{}), make(chan struct{})
	go func() { a.Done(RateLimited, 0); close(first) }() // 8 → 6, its event held
	<-eventHeld
	go func() { b.Done(RateLimited, 0); close(second) }() // 6 → 2, its save held
	<-saveHeld
	close(holdEvent)
	<-first
	mu.Lock()
	if len(told) != 1 {
		t.Errorf("told %+v while 6→2 was still being saved, want 8→6 alone", told)
	}
	mu.Unlock()
	close(holdSave)
	<-second
	c.Done(Other, 0)
	d.Done(Other, 0)
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 2 || told[1].To != 2 || saved != 2 {
		t.Errorf("told %+v, saved %d; want 8→6 then 6→2, and 2 saved", told, saved)
	}
}

// Calls that ran one after another on one slot of the resource are one
// slot. a and b1 were taken, six more refused, and their 429s came back
// late: meanwhile b1 ended and b2 to b5 used its slot in turn. Counted as
// every call that overlapped a refused one, the five b calls and a made
// six taken, and the limit and the saved entry stayed at 6 against a
// resource that takes 2.
func TestCallsInTurnOnOneSlotCountOnce(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	r := Open(store, "model k", 8, Options{Name: "model", Ceiling: 8, Clock: clk}, nil)
	a, b := acquire(t, r.Limiter), acquire(t, r.Limiter)
	var refused []*Slot
	for range 6 {
		refused = append(refused, acquire(t, r.Limiter))
	}
	for range 4 { // b1 ends, b2..b5 take its slot in turn
		b.Done(Success, 0)
		b = acquire(t, r.Limiter)
	}
	b.Done(Success, 0)
	for _, s := range refused {
		s.Done(RateLimited, 0)
	}
	if got := r.Limit(); got != 2 {
		t.Errorf("limit %d, want 2: a and one b at a time were all the resource took", got)
	}
	if e, ok := store.Get("model k"); !ok || e.Limit != 2 {
		t.Errorf("saved %+v (found %v), want limit 2", e, ok)
	}
	a.Done(Success, 0)
}

// A call that never reached the resource (Unsent: a search whose every
// instance was resting) is no clean run. Admission set Used, and a run
// whose searches all sent nothing raised the saved limit by one.
func TestRunThatSentNothingLeavesItsEntry(t *testing.T) {
	clk := newClock()
	store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
	store.Set("search", 1)
	r := Open(store, "search", 3, Options{Name: "search", Ceiling: 3, Clock: clk}, nil)
	acquire(t, r.Limiter).Done(Unsent, 0)
	r.Close()
	if e, _ := store.Get("search"); e.Limit != 1 {
		t.Fatalf("a run that sent no request changed the entry to %d", e.Limit)
	}
}

// Nor is a call that has not gone out yet part of the resource's load when
// a burst comes (Options.Deferred), whether it ends unsent before the
// burst's refusals or after them. Counted from admission, a query still
// looking at its pool raised what the refusals showed the resource took to
// 3, and that was saved, for a resource that took 2.
func TestUnsentCallIsNotPartOfABurstsLoad(t *testing.T) {
	for _, unsentFirst := range []bool{true, false} {
		clk := newClock()
		store := Store{Path: filepath.Join(t.TempDir(), StoreFile), Now: clk.Now}
		r := Open(store, "search", 8, Options{Name: "search", Ceiling: 8, Clock: clk, Deferred: true}, nil)
		sent := func() *Slot {
			s := acquire(t, r.Limiter)
			s.Sent()
			return s
		}
		a, b, u := sent(), sent(), acquire(t, r.Limiter)
		var refused []*Slot
		for range 5 {
			refused = append(refused, sent())
		}
		if unsentFirst {
			u.Done(Unsent, 0)
		}
		for _, s := range refused {
			s.Done(RateLimited, 0)
		}
		if !unsentFirst {
			u.Done(Unsent, 0)
		}
		if got := r.Limit(); got != 2 {
			t.Errorf("unsent first %v: limit %d, want 2: a and b were all the resource took", unsentFirst, got)
		}
		if e, ok := store.Get("search"); !ok || e.Limit != 2 {
			t.Errorf("unsent first %v: saved %+v (found %v), want limit 2", unsentFirst, e, ok)
		}
		a.Done(Success, 0)
		b.Done(Success, 0)
	}
}

// A slot a 429 overtook before its call went out may not send
// (Options.Deferred): it waits for a new admission, after the pause, and
// its call is no part of the burst the 429 began. Sent anyway, it went out
// inside the pause, and its own 429 was read as the burst's, lowering 6 to
// what that burst took, 1, instead of starting a decrease of its own.
func TestSlotOvertakenByA429BeforeSendingWaits(t *testing.T) {
	clk := newClock()
	var to []int
	l := New(Options{Name: "search", Ceiling: 8, Clock: clk, Deferred: true, OnChange: func(c Change) { to = append(to, c.To) }})
	a := acquire(t, l)
	if !a.Sent() {
		t.Fatal("a fresh slot may not send")
	}
	b := acquire(t, l) // admitted, not sent yet
	a.Done(RateLimited, time.Second)
	if b.Sent() {
		t.Fatal("a slot admitted before the 429 sent inside its pause")
	}
	b.Done(Unsent, 0)
	got := make(chan *Slot)
	go func() { got <- acquire(t, l) }()
	select {
	case <-got:
		t.Fatal("admitted inside the pause")
	case <-time.After(20 * time.Millisecond):
	}
	clk.Advance(time.Second)
	var c *Slot
	select {
	case c = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("never admitted after the pause")
	}
	if !c.Sent() {
		t.Fatal("a slot admitted after the pause may not send")
	}
	c.Done(RateLimited, 0)
	if len(to) != 2 || to[0] != 6 || to[1] != 4 {
		t.Errorf("limit changes %v, want 6 then 4: the resent call began a burst of its own", to)
	}
}

// A trim of a burst cuts the limit without moving its epoch, and a slot
// admitted between the burst's first cut and the trim may not send either:
// let through on the epoch alone, it went out next to the one call the trim
// had left room for, at a limit of 1.
func TestSlotAdmittedBeforeATrimWaits(t *testing.T) {
	clk := newClock()
	l := New(Options{Name: "search", Ceiling: 8, Clock: clk, Deferred: true})
	sent := func() *Slot {
		s := acquire(t, l)
		if !s.Sent() {
			t.Fatal("a fresh slot may not send")
		}
		return s
	}
	a, r1, r2 := sent(), sent(), sent()
	r1.Done(RateLimited, time.Second) // 8 → 6, a pause
	clk.Advance(time.Second)
	b := acquire(t, l)                // admitted at 6, not sent yet
	r2.Done(RateLimited, time.Second) // the burst took a alone: 6 → 1
	if got := l.Limit(); got != 1 {
		t.Fatalf("limit %d after the trim, want 1", got)
	}
	clk.Advance(time.Second)
	if b.Sent() {
		t.Fatal("a slot admitted before the trim sent next to a, at a limit of 1")
	}
	b.Done(Unsent, 0)
	got := make(chan *Slot, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		s, err := l.Acquire(ctx)
		if err == nil {
			got <- s
		}
	}()
	select {
	case <-got:
		t.Fatal("admitted while a holds the one slot")
	case <-time.After(20 * time.Millisecond):
	}
	a.Done(Success, 0)
	select {
	case c := <-got:
		if !c.Sent() {
			t.Error("a slot admitted after the trim may not send")
		}
		c.Done(Success, 0)
	case <-ctx.Done():
		t.Fatal("never admitted once a ended")
	}
}
