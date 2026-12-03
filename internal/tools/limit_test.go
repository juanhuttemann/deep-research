package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

type searchCounts struct {
	mu           sync.Mutex
	searches, rl int
	queued       time.Duration
}

func (c *searchCounts) SearchWaited(queued time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queued += queued
}

func (c *searchCounts) SearchDone(queued time.Duration, rateLimited int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.searches++
	c.rl += rateLimited
	c.queued += queued
}

// The engine's own 429 is what the search limit adapts to: a SearXNG that
// says too many requests lowers it, and the stage hears of the 429.
func TestSearXNG429LowersTheSearchLimit(t *testing.T) {
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"Too Many Requests"}`))
	}))
	t.Cleanup(sv.Close)
	st := newSearchTools(sv.URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
	var seen searchCounts
	ctx := WithSearchObserver(context.Background(), &seen)
	if _, err := st.Search(ctx, "heat pumps", nil); SearchStatus(err) != "rate-limited" {
		t.Fatalf("err = %v, want the engine's 429", err)
	}
	// Its JSON answered 429 (3 → 2), and its HTML page, asked only once
	// the query was admitted again after the pause, answered 429 too: a
	// refusal after the pause, which lowers it again (2 → 1).
	if got := st.Limiter.Limit(); got != 1 {
		t.Errorf("limit = %d after a 429 at 3 and another after its pause, want 1", got)
	}
	if seen.searches != 1 || seen.rl != 2 {
		t.Errorf("observed %d searches, %d 429s; want 1 and 2", seen.searches, seen.rl)
	}
}

// A page read refused with 429 is one site's answer (or the scraper's), not
// the engine's capacity: the search limit stays where it was.
func TestPageRead429LeavesTheSearchLimit(t *testing.T) {
	searx := newSearXNGServer(t, []map[string]any{
		{"title": "T", "url": "https://example.com/a", "content": "heat pumps snippet", "engine": "google", "score": 1.0},
	})
	reader := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
	}))
	t.Cleanup(reader.Close)
	st := newSearchTools(searx.URL, reader.URL, 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
	if _, err := st.Search(context.Background(), "heat pumps", nil); err != nil {
		t.Fatal(err)
	}
	if got := st.Limiter.Limit(); got != 3 {
		t.Errorf("limit = %d after a page read's 429, want 3", got)
	}
}

// A SearXNG whose upstream engines are suspended answers 200 with no
// results, and SearchStatus says "rate-limited". That is Google's verdict
// on the instance, not this run's load on it: taken as a 429 it held a real
// run's searches at one at a time, each paused and each failing anyway, and
// saved that limit for a day.
func TestUpstreamSuspensionLeavesTheSearchLimit(t *testing.T) {
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["duckduckgo","CAPTCHA"],["google cse","Suspended: too many requests"]]}`))
	}))
	t.Cleanup(sv.Close)
	st := newSearchTools(sv.URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 2})
	var seen searchCounts
	_, err := st.Search(WithSearchObserver(context.Background(), &seen), "tcp congestion control", nil)
	if SearchStatus(err) != "rate-limited" {
		t.Fatalf("err = %v (%q), want the suspension reported as it is", err, SearchStatus(err))
	}
	if got := st.Limiter.Limit(); got != 2 {
		t.Errorf("limit = %d after an upstream suspension, want 2", got)
	}
	if seen.rl != 0 {
		t.Errorf("the stage counted %d 429s for a suspension", seen.rl)
	}
}

// Each fresh 429 the engine sends counts, whatever the query ends with, and
// nothing else does. A pool whose first instance refused (Retry-After 1,
// its JSON and then its HTML) and whose second answered ended in success,
// so the 429s went unseen; the
// next query skipped the refusing instance while it rested, and its cached
// refusal could count as a new 429 though nothing was asked of it.
func TestSearchCountsFreshEngine429sOnly(t *testing.T) {
	var hitsA int
	var at []time.Time
	var mu sync.Mutex
	firstHit := make(chan struct{})
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsA++
		at = append(at, time.Now())
		if hitsA == 1 {
			close(firstHit)
		}
		mu.Unlock()
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
	}))
	t.Cleanup(a.Close)
	b := newSearXNGServer(t, []map[string]any{
		{"title": "T", "url": "https://example.com/a", "content": "heat pumps snippet", "engine": "google", "score": 1.0},
	})
	st := newSearchTools(a.URL+","+b.URL, "", 0)
	var changes []limit.Change
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3, OnChange: func(c limit.Change) {
		mu.Lock()
		changes = append(changes, c)
		mu.Unlock()
	}})
	var seen searchCounts
	ctx := WithSearchObserver(context.Background(), &seen)
	done := make(chan error, 1)
	go func() {
		_, err := st.Search(ctx, "heat pumps", nil)
		done <- err
	}()
	<-firstHit
	time.Sleep(100 * time.Millisecond) // the 429 on its way back to the client
	// The 429 holds the limit as it arrives: another query waits, though
	// the one that got it has not finished.
	short, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	if slot, err := st.Limiter.Acquire(short); err == nil {
		slot.Done(limit.Success, 0)
		t.Error("another query was admitted inside the 429's Retry-After")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("first query: %v, want the second instance's answer", err)
	}
	ended := time.Now()
	// The query ended on an answer: its end starts no pause of its own.
	admittedAtOnce(t, st.Limiter)
	// The JSON's 429 (3 → 2), then the HTML page's, asked after the pause
	// under the lower limit (2 → 1).
	if got := st.Limiter.Limit(); got != 1 || seen.rl != 2 {
		t.Fatalf("after two 429s then an answer: limit %d, %d 429s observed; want 1 and 2", got, seen.rl)
	}
	mu.Lock()
	pausedBetween(t, at, ended)
	mu.Unlock()
	if len(changes) != 2 || changes[0].RetryAfter != time.Second || changes[1].RetryAfter != time.Second {
		t.Errorf("changes %+v, want two decreases, each holding for its 429's Retry-After of 1s", changes)
	}
	mu.Lock()
	asked := hitsA
	mu.Unlock()
	if _, err := st.Search(ctx, "heat pumps again", nil); err != nil {
		t.Fatalf("second query: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hitsA != asked || seen.rl != 2 {
		t.Errorf("second query: the resting instance asked %d more times, %d 429s observed in all; want 0 and 2", hitsA-asked, seen.rl)
	}
}

// A query whose JSON was refused with a 403 (not a 429) while another
// query's 429 had started a pause sent its HTML page at once, under the slot
// it took before the pause: only a 429 of its own sent it back to the gate.
// The same went for a query moving on to the pool's next instance after an
// error. Every request after a query's first waits out the pause, whoever
// started it.
func TestFallbackWaitsForAnotherQuerysPause(t *testing.T) {
	for _, tc := range []struct {
		name string
		// first answers query b's first request: refused JSON, or an
		// instance failing so the pool moves on.
		first int
		pool  bool
	}{
		{"html after a 403", http.StatusForbidden, false},
		{"next instance after a 500", http.StatusInternalServerError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var at429, atNext time.Time
			waitFallback(t, tc.first, tc.pool, &at429, &atNext)
			if atNext.IsZero() {
				t.Fatal("query b never sent its second request")
			}
			if d := atNext.Sub(at429); d < 900*time.Millisecond {
				t.Errorf("query b's second request went %v after query a's 429, want its Retry-After of 1s", d)
			}
		})
	}
}

// waitFallback runs query b, whose first request is held until query a has
// got a 429 (Retry-After 1), then answered with first; it records when a's
// 429 was sent and when b's next request (its HTML, or the next instance)
// arrived.
func waitFallback(t *testing.T, first int, pool bool, at429, atNext *time.Time) {
	t.Helper()
	var mu sync.Mutex
	var refusedOnce, cutOnce, freeOnce sync.Once
	// cut closes when the limiter has applied a's 429 (3→2); free when the
	// test ends, so a held handler never outlives it.
	bAsked, cut, free := make(chan struct{}), make(chan struct{}), make(chan struct{})
	bFirst := true
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "a" {
			// Every request of query a is refused; the first starts the pause.
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			refusedOnce.Do(func() {
				mu.Lock()
				*at429 = time.Now()
				mu.Unlock()
			})
			return
		}
		mu.Lock()
		isFirst := bFirst
		bFirst = false
		if !isFirst {
			*atNext = time.Now()
		}
		mu.Unlock()
		if isFirst {
			close(bAsked)
			select {
			case <-cut: // a's 429 reached its client and was applied
			case <-free:
				return
			case <-time.After(10 * time.Second):
				t.Error("query a's 429 was never applied")
			}
			http.Error(w, "no", first)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	one := httptest.NewServer(h)
	t.Cleanup(one.Close)
	urls := one.URL
	if pool {
		two := httptest.NewServer(h)
		t.Cleanup(two.Close)
		urls += "," + two.URL
	}
	t.Cleanup(func() { freeOnce.Do(func() { close(free) }) }) // before the servers close
	st := newSearchTools(urls, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3, OnChange: func(c limit.Change) {
		if c.From == 3 && c.To == 2 {
			cutOnce.Do(func() { close(cut) })
		}
	}})
	// Both queries run on their own and end by the deadline; the test
	// waits for each with the deadline beside it, so neither can hold it
	// even if stuck where the context cannot reach.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	search := func(q string) chan struct{} {
		done := make(chan struct{})
		go func() {
			_, _ = st.Search(ctx, q, nil)
			close(done)
		}()
		return done
	}
	wait := func(done chan struct{}, what string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("query %s did not end by its deadline", what)
		}
	}
	bDone := search("b")
	select {
	case <-bAsked:
	case <-bDone:
		t.Fatal("query b ended before its first request reached the engine")
	case <-time.After(15 * time.Second):
		t.Fatal("query b's first request never reached the engine")
	}
	wait(search("a"), "a")
	wait(bDone, "b")
	mu.Lock()
	defer mu.Unlock()
}

// admittedAtOnce fails t when l does not admit a call within 300ms.
func admittedAtOnce(t *testing.T, l *limit.Limiter) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	slot, err := l.Acquire(ctx)
	if err != nil {
		t.Errorf("a query right after the first ended waited: %v; want none once the first has waited out its pauses", err)
		return
	}
	slot.Done(limit.Success, 0)
}

// pausedBetween checks the refusing instance's two requests (JSON, then
// HTML) and the query's end were each a Retry-After (1s) apart: the HTML
// page and the pool's next instance, the same engine's, were asked only
// once the query was admitted again after the 429 before them.
func pausedBetween(t *testing.T, at []time.Time, ended time.Time) {
	t.Helper()
	if len(at) != 2 {
		t.Fatalf("the refusing instance was asked %d times, want 2 (JSON, then HTML)", len(at))
	}
	if d := at[1].Sub(at[0]); d < 900*time.Millisecond {
		t.Errorf("the HTML fallback asked %v after the JSON's 429, want its Retry-After of 1s", d)
	}
	if d := ended.Sub(at[1]); d < 900*time.Millisecond {
		t.Errorf("the second instance answered %v after the HTML's 429, want its Retry-After of 1s first", d)
	}
}

// A query's wait for the search limit is the run's time whether or not it
// is admitted in the end. A query whose deadline ended while it queued,
// before its first request or before its HTML fallback, recorded no queued
// time at all.
func TestCancelledSearchWaitIsQueuedTime(t *testing.T) {
	t.Run("before its first request", func(t *testing.T) {
		st := newSearchTools("http://127.0.0.1:1", "", 0)
		st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 1})
		held, err := st.Limiter.Acquire(context.Background()) // the gate is full
		if err != nil {
			t.Fatal(err)
		}
		defer held.Done(limit.Success, 0)
		seen := waitedFor(t, st, 300*time.Millisecond)
		if seen.searches != 0 || seen.queued < 250*time.Millisecond {
			t.Errorf("%d searches, %v queued; want none made and the 300ms wait recorded", seen.searches, seen.queued)
		}
	})
	t.Run("before its fallback", func(t *testing.T) {
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		}))
		t.Cleanup(sv.Close)
		st := newSearchTools(sv.URL, "", 0)
		st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
		seen := waitedFor(t, st, 500*time.Millisecond)
		if seen.searches != 1 || seen.queued < 400*time.Millisecond {
			t.Errorf("%d searches, %v queued; want the one search and its fallback's wait until the deadline", seen.searches, seen.queued)
		}
	})
}

// waitedFor runs one query with a deadline of d and returns what its stage
// was told.
func waitedFor(t *testing.T, st *SearchTools, d time.Duration) *searchCounts {
	t.Helper()
	seen := &searchCounts{}
	ctx, cancel := context.WithTimeout(WithSearchObserver(context.Background(), seen), d)
	defer cancel()
	if _, err := st.Search(ctx, "heat pumps", nil); err == nil {
		t.Fatal("the query succeeded; want it to end at its deadline")
	}
	seen.mu.Lock()
	defer seen.mu.Unlock()
	return seen
}

// Each request a query sends is settled by its own answer. Settled by the
// query's outcome, a pool whose instances both answered empty pages gave the
// first one's slot back as a failure before every second one's answer, and
// a search limit lowered to 2 never grew back.
func TestPoolOfEmptyAnswersRecoversTheSearchLimit(t *testing.T) {
	var asked atomic.Int32
	empty := func() *httptest.Server {
		sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[]}`))
		}))
		t.Cleanup(sv.Close)
		return sv
	}
	st := newSearchTools(empty().URL+","+empty().URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 4, Start: 2})
	for _, q := range []string{"heat pumps", "heat pumps cost"} {
		_, _ = st.Search(context.Background(), q, nil) // nothing found is not an error of the engine's
	}
	if asked.Load() != 4 {
		t.Fatalf("the instances were asked %d times, want both per query", asked.Load())
	}
	if got := st.Limiter.Limit(); got != 3 {
		t.Errorf("limit %d after four answered requests at 2, want 3", got)
	}
}

// An HTML page that answered after its JSON request's 429 is a success of
// its own. Settled as the query's 429, it broke the run of successes the
// limit recovers on.
func TestHTMLAnswerAfterA429CountsTowardRecovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "json" {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(htmlResultsPage))
	}))
	t.Cleanup(srv.Close)
	st := newSearchTools(srv.URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 8})
	// The JSON's 429 lowers 8 to 6; its HTML page and five more queries,
	// read as HTML from then on, are six successes in a row: 6 → 7.
	for i := range 6 {
		if _, err := st.Search(context.Background(), fmt.Sprintf("go programming language %d", i), nil); err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
	}
	if got := st.Limiter.Limit(); got != 7 {
		t.Errorf("limit %d after a 429 at 8 and six answered requests, want 7", got)
	}
}

// One 429 resets the search limit's run of successes once. Applied when it
// arrived and its slot then ended as a failure, it reset the run a second
// time: five searches that succeeded while the refusal's body was still
// being read were lost, and its own HTML page's success, the sixth after
// the only 429, left the limit at 6. The five are admitted after the cut:
// a call admitted before it is no evidence the lowered limit can grow, and
// counts for no recovery.
func TestOne429ResetsTheRecoveryOnce(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.CompareAndSwap(false, true) {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			w.(http.Flusher).Flush()
			<-release // the refusal's body is still on its way
			_, _ = w.Write([]byte("Too Many Requests"))
			return
		}
		w.Header().Set("Content-Type", "text/html") // the refused query's HTML page
		_, _ = w.Write([]byte(htmlResultsPage))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(free) // runs first: srv.Close waits for the held handler
	cut := make(chan struct{})
	st := newSearchTools(srv.URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 8, OnChange: func(c limit.Change) {
		if c.From == 8 && c.To == 6 {
			close(cut)
		}
	}})
	done := make(chan struct{})
	go func() {
		_, _ = st.Search(context.Background(), "heat pumps", nil)
		close(done)
	}()
	select {
	case <-cut: // its 429 applied, its body not yet read
	case <-time.After(10 * time.Second):
		t.Fatal("the 429 was never applied")
	}
	// Five searches admitted after the cut, once its pause is over,
	// answered while the refusal's body is still on its way.
	for range 5 {
		s, err := st.Limiter.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		s.Done(limit.Success, 0)
	}
	free()
	<-done // its HTML page, after the pause, is the sixth success
	if got := st.Limiter.Limit(); got != 7 {
		t.Errorf("limit %d after six successes following the only 429, want 7", got)
	}
	if st := st.Limiter.Stats(); st.RateLimited != 1 {
		t.Errorf("%d 429s counted, want 1", st.RateLimited)
	}
}

// A 200 is a success only once its whole body is read as an answer: an
// object whose results are a list, empty or not. Credited on its headers,
// a 200 whose JSON was cut off raised a saved limit of 2 to 3 though the
// search failed; decoded as a stream, a body cut short after one object,
// `null` or an error envelope read as an empty answer and did the same.
func TestSearchSuccessCountsOnlyOnceItsBodyIsRead(t *testing.T) {
	const good = `{"results":[{"title":"Heat pumps","url":"https://example.com/a","content":"heat pumps snippet"}]}`
	for _, engine := range []string{"searxng", "tavily"} {
		for _, tc := range []struct {
			name string
			// second answers the second search's JSON request.
			second func(w http.ResponseWriter)
			want   int
		}{
			{"a cut-off answer", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"results":[{"title":"Heat pu`)) }, 2},
			// Decodable as a stream, then the connection closes short
			// of the length it declared.
			{"a body cut short after a whole object", func(w http.ResponseWriter) {
				w.Header().Set("Content-Length", "200")
				_, _ = w.Write([]byte(`{"results":[]}`))
			}, 2},
			{"an error envelope", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"error":"upstream unavailable"}`)) }, 2},
			{"null", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`null`)) }, 2},
			{"a valid empty answer", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"results":[]}`)) }, 3},
			// Whole up to the read cap, and junk past it: cut at the cap,
			// it read as a whole empty answer.
			{"an answer padded past the read cap", nil, 2},
		} {
			t.Run(engine+"/"+tc.name, func(t *testing.T) {
				var n atomic.Int64
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if n.Add(1) == 1 {
						_, _ = w.Write([]byte(good))
						return
					}
					if engine == "searxng" && r.URL.Query().Get("format") != "json" {
						w.WriteHeader(http.StatusServiceUnavailable) // no HTML page to fall back on
						return
					}
					if tc.second == nil {
						cap := 2 * 1024 * 1024
						if engine == "tavily" {
							cap = hostedBodyLimit
						}
						body := `{"results":[]}`
						_, _ = w.Write([]byte(body + strings.Repeat(" ", cap-len(body)) + "junk"))
						return
					}
					tc.second(w)
				}))
				t.Cleanup(srv.Close)
				st := newSearchTools(srv.URL, "", 0)
				if engine == "tavily" {
					st.Engine = NewTavilyClient(srv.URL, "k", 0)
				}
				st.Limiter = limit.New(limit.Options{Name: "search", Start: 2, Ceiling: 4})
				if _, err := st.Search(context.Background(), "heat pumps", nil); err != nil {
					t.Fatal(err)
				}
				_, _ = st.Search(context.Background(), "heat pumps cost", nil)
				if got := st.Limiter.Limit(); got != tc.want {
					t.Errorf("limit %d, want %d", got, tc.want)
				}
			})
		}
	}
}

// A query that asks no instance, all of them resting, sends nothing: it is
// not a search, and it says nothing of the engine. Counted and ended as a
// failure, cached refusals took a search off the run of successes that
// raises the limit, and the stage counted work never sent.
func TestQueryThatSendsNothingIsNotASearch(t *testing.T) {
	var calls atomic.Int64
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Heat pumps","url":"https://example.com/a","content":"heat pumps snippet"}]}`))
	})
	one, two := httptest.NewServer(h), httptest.NewServer(h)
	t.Cleanup(one.Close)
	t.Cleanup(two.Close)
	now := time.Now()
	st := newSearchTools(one.URL+","+two.URL, "", 0)
	c := st.Engine.(*SearXNGClient)
	c.now = func() time.Time { return now }
	st.Limiter = limit.New(limit.Options{Name: "search", Start: 2, Ceiling: 4})
	counts := &searchCounts{}
	ctx := WithSearchObserver(context.Background(), counts)
	if _, err := st.Search(ctx, "heat pumps", nil); err != nil { // one success of the two that raise 2
		t.Fatal(err)
	}
	for _, in := range c.instances {
		in.rest(now, errors.New("load"))
	}
	before := calls.Load()
	if _, err := st.Search(ctx, "heat pumps cost", nil); err == nil {
		t.Fatal("a query with every instance resting succeeded")
	}
	if got := calls.Load() - before; got != 0 {
		t.Fatalf("%d requests sent with every instance resting, want 0", got)
	}
	if counts.searches != 1 {
		t.Errorf("%d searches counted, want 1: the second sent nothing", counts.searches)
	}
	now = now.Add(time.Hour) // the instances are asked again
	if _, err := st.Search(ctx, "heat pumps price", nil); err != nil {
		t.Fatal(err)
	}
	if got := st.Limiter.Limit(); got != 3 {
		t.Errorf("limit %d after two successes around a query that sent nothing, want 3", got)
	}
}

// A request that went out and found nothing listening was sent: the query
// is a search, whatever came of it.
func TestDialFailureIsStillASearch(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close()
	st := newSearchTools(url, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3})
	counts := &searchCounts{}
	if _, err := st.Search(WithSearchObserver(context.Background(), counts), "heat pumps", nil); err == nil {
		t.Fatal("a search of a closed server succeeded")
	}
	if counts.searches != 1 {
		t.Errorf("%d searches counted, want 1", counts.searches)
	}
}

// A search's slot is part of the engine's load once its request goes out
// (limit.Options.Deferred, Slot.Sent): two searches the engine is serving and
// two it refuses together lower the limit to the 2 it took. Never marked
// sent, the served ones counted as nothing, and the limit fell to 1.
func TestSentSearchesAreTheEnginesLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var n atomic.Int64
	// stop frees every held handler, whatever went wrong: srv.Close waits
	// for them.
	stop, served, refuse := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var stopOnce, serveOnce, refuseOnce sync.Once
	wait := func(ch chan struct{}) {
		select {
		case <-ch:
		case <-stop:
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(htmlResultsPage))
			return
		}
		switch k := n.Add(1); {
		case k <= 2:
			wait(served)
		default:
			if k == 4 {
				refuseOnce.Do(func() { close(refuse) })
			}
			wait(refuse) // both refusals belong to one burst
			w.Header().Set("Retry-After", "0")
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { stopOnce.Do(func() { close(stop) }) }) // runs first
	var mu sync.Mutex
	var to []int
	st := newSearchTools(srv.URL, "", 0)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 8, Deferred: true, OnChange: func(c limit.Change) {
		mu.Lock()
		to = append(to, c.To)
		mu.Unlock()
	}})
	var wg sync.WaitGroup
	search := func(q string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = st.Search(ctx, q, nil)
		}()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("%s never happened", what)
			case <-time.After(time.Millisecond):
			}
		}
	}
	search("heat pumps a")
	search("heat pumps b")
	until("the two served requests", func() bool { return n.Load() >= 2 })
	search("heat pumps c")
	search("heat pumps d")
	until("the burst's two limit changes", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(to) >= 2
	})
	mu.Lock()
	got := slices.Clone(to)
	mu.Unlock()
	serveOnce.Do(func() { close(served) })
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the searches never finished")
	}
	if got[0] != 6 || got[1] != 2 {
		t.Errorf("limit changes %v, want 6 then 2: the engine was serving 2", got)
	}
}

// An HTML results page is an answer only once it has been read whole,
// within its 4 MiB cap. Read through a LimitReader, a page cut off by its
// connection at the cap, or with more past it, parsed as a page and raised
// a saved limit of 2 to 3.
func TestHTMLPageCountsOnlyOnceReadWhole(t *testing.T) {
	const limit4 = 4 * 1024 * 1024
	for _, tc := range []struct {
		name   string
		second func(w http.ResponseWriter)
		want   int
	}{
		{"a whole page (control)", func(w http.ResponseWriter) { _, _ = w.Write([]byte(htmlResultsPage)) }, 3},
		{"a page cut off by its connection at the cap", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", strconv.Itoa(limit4+100))
			_, _ = w.Write([]byte(htmlResultsPage + strings.Repeat(" ", limit4-len(htmlResultsPage))))
		}, 2},
		{"a page past the cap", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(htmlResultsPage + strings.Repeat(" ", limit4)))
		}, 2},
		{"a page cut off by its connection below the cap", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", strconv.Itoa(len(htmlResultsPage)+100))
			_, _ = w.Write([]byte(htmlResultsPage))
		}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				if n.Add(1) == 1 {
					_, _ = w.Write([]byte(htmlResultsPage))
					return
				}
				tc.second(w)
			}))
			t.Cleanup(srv.Close)
			st := newSearchTools(srv.URL, "", 0)
			st.Engine.(*SearXNGClient).instances[0].html.Store(true) // read as HTML from the start
			st.Limiter = limit.New(limit.Options{Name: "search", Start: 2, Ceiling: 4})
			if _, err := st.Search(context.Background(), "go programming language", nil); err != nil {
				t.Fatal(err)
			}
			_, _ = st.Search(context.Background(), "go programming language tour", nil)
			if got := st.Limiter.Limit(); got != tc.want {
				t.Errorf("limit %d, want %d", got, tc.want)
			}
		})
	}
}

// refusingEngine sends each query's one request through admitRequest and
// gets a 429 for it; the query named park waits at parked before sending.
type refusingEngine struct {
	park           string
	parked, resume chan struct{}
	mu             sync.Mutex
	sentAt         map[string]time.Time
}

func (e *refusingEngine) Name() string { return "searxng" }

func (e *refusingEngine) Search(ctx context.Context, q string) ([]SearchResult, error) {
	if q == e.park {
		close(e.parked)
		select {
		case <-e.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := admitRequest(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.sentAt[q] = time.Now()
	e.mu.Unlock()
	resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"1"}}}
	sawResponse(ctx, resp)
	return nil, errors.New("rate-limited")
}

// A search admitted before another's 429, and not yet sent, waits out the
// 429's pause and sends under a new admission. Sent on its old slot, it
// went out inside the pause, and its own 429 was taken for one of the
// burst the first began: 6 then 1, where a burst of its own makes 6 then 4.
func TestSearchParkedBeforeSendingWaitsOutAnothersPause(t *testing.T) {
	e := &refusingEngine{park: "b", parked: make(chan struct{}), resume: make(chan struct{}), sentAt: map[string]time.Time{}}
	var mu sync.Mutex
	var to []int
	st := newSearchTools("http://127.0.0.1:1", "", 0)
	st.Engine = e
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 8, Deferred: true, OnChange: func(c limit.Change) {
		mu.Lock()
		to = append(to, c.To)
		mu.Unlock()
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b := make(chan struct{})
	go func() {
		defer close(b)
		_, _ = st.Search(ctx, "b", nil)
	}()
	select {
	case <-e.parked:
	case <-ctx.Done():
		t.Fatal("b was never admitted")
	}
	a := make(chan struct{})
	go func() {
		defer close(a)
		_, _ = st.Search(ctx, "a", nil) // a's 429 cuts 8 to 6 and pauses a second
	}()
	select {
	case <-a:
	case <-ctx.Done():
		t.Fatal("a never finished")
	}
	close(e.resume)
	select {
	case <-b:
	case <-ctx.Done():
		t.Fatal("b never finished")
	}
	e.mu.Lock()
	gap := e.sentAt["b"].Sub(e.sentAt["a"])
	e.mu.Unlock()
	if gap < 900*time.Millisecond {
		t.Errorf("b sent %v after a's 429, inside its 1s pause", gap)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(to) != 2 || to[0] != 6 || to[1] != 4 {
		t.Errorf("limit changes %v, want 6 then 4: b's 429 began a burst of its own", to)
	}
}

// A results page cut off by its connection is a failed search, and a pool
// asks its next instance. Parsed from what came, a page with a result in
// it passed for an answer, and the instance that failed was preferred.
func TestCutOffPageFallsBackToTheNextInstance(t *testing.T) {
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Length", strconv.Itoa(len(htmlResultsPage)+100))
		_, _ = w.Write([]byte(htmlResultsPage))
	}))
	t.Cleanup(cut.Close)
	var asked atomic.Int64
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(htmlResultsPage))
	}))
	t.Cleanup(good.Close)
	st := newSearchTools(cut.URL+","+good.URL, "", 0)
	c := st.Engine.(*SearXNGClient)
	for _, in := range c.instances {
		in.html.Store(true)
	}
	res, err := c.Search(context.Background(), "go programming language")
	if err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 || len(res) == 0 {
		t.Errorf("the second instance asked %d times, %d results; want its answer", asked.Load(), len(res))
	}
}

// holdRequeue returns ctx with the n-th time its query's request goes back
// to wait for admission (requeuedKey) stopped until release is closed or
// ctx ends; held is closed when it gets there.
func holdRequeue(ctx context.Context, n int, held, release chan struct{}) context.Context {
	var mu sync.Mutex
	seen := 0
	return context.WithValue(ctx, requeuedKey{}, func(ctx context.Context) {
		mu.Lock()
		seen++
		k := seen
		mu.Unlock()
		if k != n {
			return
		}
		close(held)
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
}

// A fallback admitted after its instance was benched does not go to it: it
// skips it, as a resting instance is skipped before the query starts. Sent
// anyway, a fallback that queued behind a 429's pause asked the instance
// that had just refused, and its 429 held every search a second time. The
// bench comes once the fallback is past the query's own check and waiting
// to be admitted.
func TestFallbackSkipsAnInstanceBenchedWhileItWaited(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	empty := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}
	first := httptest.NewServer(http.HandlerFunc(empty))
	var asked atomic.Int64
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		empty(w, r)
	}))
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	held, release := make(chan struct{}), make(chan struct{})
	qctx := holdRequeue(ctx, 1, held, release) // the fallback to the second instance
	st := newSearchTools(first.URL+","+second.URL, "", 0)
	c := st.Engine.(*SearXNGClient)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 2, Deferred: true})
	done := make(chan error, 1)
	go func() {
		_, err := st.Search(qctx, "heat pumps", nil)
		done <- err
	}()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("the fallback never went back to wait for admission")
	}
	for _, in := range c.instances {
		if in.url == second.URL {
			in.rest(time.Now(), errors.New("Too Many Requests"))
		}
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("search failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the search never finished")
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the benched instance was asked %d times", n)
	}
}

// A 429 to an instance's HTML page benches a pool's instance as its headers
// arrive, before the limiter is told (its save and its event can wait) and
// before the body is read. Benched only once its error body had been read,
// or after a throttle event the run was slow to take, an instance that had
// just refused took the next query's fallback, which got a 429 of its own.
func TestHTML429BenchesTheInstanceBeforeItsBodyIsRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	told, body := make(chan struct{}), make(chan struct{})
	var bodyOnce, toldOnce sync.Once
	free := func() { bodyOnce.Do(func() { close(body) }) }
	page := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><body><div id="results"><div id="urls"></div></div></body></html>`))
	}
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { page(w) }))
	var bAsked atomic.Int64
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "query a" {
			bAsked.Add(1)
			page(w)
			return
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		w.(http.Flusher).Flush()
		select { // the 429's body stays open past its pause
		case <-body:
		case <-ctx.Done():
		}
		_, _ = w.Write([]byte("Too Many Requests"))
	}))
	t.Cleanup(second.Close)
	t.Cleanup(first.Close)
	t.Cleanup(free) // runs first: second.Close waits for the held handler
	st := newSearchTools(first.URL+","+second.URL, "", 0)
	for _, in := range st.Engine.(*SearXNGClient).instances {
		in.html.Store(true)
	}
	// The cut a's 429 makes is told to a run that holds it until b is done.
	cut := make(chan struct{})
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 3, Deferred: true,
		OnChange: func(limit.Change) {
			toldOnce.Do(func() {
				close(told)
				select {
				case <-cut:
				case <-ctx.Done():
				}
			})
		}})
	a := make(chan struct{})
	go func() {
		defer close(a)
		_, _ = st.Search(ctx, "query a", nil)
	}()
	select {
	case <-told:
	case <-ctx.Done():
		t.Fatal("a's 429 never cut the limit")
	}
	// b is admitted once the pause ends, while a is still held in the
	// limiter's event and its 429 body is open, and falls back from the
	// first instance's empty page to the second.
	if _, err := st.Search(ctx, "query b", nil); err != nil {
		t.Fatalf("query b failed: %v", err)
	}
	if n := bAsked.Load(); n != 0 {
		t.Errorf("the instance that had refused a was asked %d times by b", n)
	}
	// Another query's 403 blocks the instance longer while a's 429 body is
	// still open; the tail of a's answer leaves that block as it is.
	refusing := instanceAt(t, st.Engine.(*SearXNGClient), second.URL)
	blocked := &httpError{Code: http.StatusForbidden}
	refusing.rest(time.Now(), blocked)
	until := refusing.snapshotRest()
	close(cut)
	free()
	select {
	case <-a:
	case <-ctx.Done():
		t.Fatal("query a never finished")
	}
	wantRest(t, refusing, blocked, until)
}

// instanceAt is c's instance at url.
func instanceAt(t *testing.T, c *SearXNGClient, url string) *searxInstance {
	t.Helper()
	for _, in := range c.instances {
		if in.url == url {
			return in
		}
	}
	t.Fatalf("no instance %s", url)
	return nil
}

// wantRest fails t unless in rests for why until end.
func wantRest(t *testing.T, in *searxInstance, why error, end time.Time) {
	t.Helper()
	in.mu.Lock()
	got, until := in.refusal, in.restUntil
	in.mu.Unlock()
	if got != why || !until.Equal(end) {
		t.Errorf("the instance rests for %v until %v; want %v until %v", got, until, why, end)
	}
}

// A JSON fallback benched while it waited for admission sends nothing and
// is a skip, even when the rest it finds is a 429: read as this query's own
// refused JSON, the cached 429 sent it on to the HTML page and counted the
// instance as one that answered.
func TestQueuedJSONFallbackOnACached429IsASkip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	var asked atomic.Int64
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(failing.Close)
	t.Cleanup(second.Close)
	held, release := make(chan struct{}), make(chan struct{})
	qctx := holdRequeue(ctx, 1, held, release) // the JSON fallback to the second instance
	st := newSearchTools(failing.URL+","+second.URL, "", 0)
	c := st.Engine.(*SearXNGClient)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 2, Deferred: true})
	done := make(chan error, 1)
	go func() {
		_, err := st.Search(qctx, "heat pumps", nil)
		done <- err
	}()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("the fallback never went back to wait for admission")
	}
	for _, in := range c.instances {
		if in.url == second.URL {
			in.rest(time.Now(), &httpError{Code: http.StatusTooManyRequests})
		}
	}
	close(release)
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		t.Fatal("the search never finished")
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the benched instance was asked %d times", n)
	}
	pe, ok := errors.AsType[*poolError](err)
	if !ok || pe.skipped != 1 {
		t.Errorf("error %v; want a pool error with the benched instance skipped", err)
	}
}

// A rest another query sets is either seen by a request's decision to go
// out or set after it: never between the check and the decision. Checked
// apart, a fallback past the check whose instance another query's 429
// rested before it marked its slot sent went out into that 429's pause.
// The test tries to set the rest at the decision; it can only when the two
// are apart, and then the request must not go.
func TestRestCannotSlipBetweenTheCheckAndTheSend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	empty := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	}
	first := httptest.NewServer(http.HandlerFunc(empty))
	var asked atomic.Int64
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		empty(w, r)
	}))
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	st := newSearchTools(first.URL+","+second.URL, "", 0)
	refusing := instanceAt(t, st.Engine.(*SearXNGClient), second.URL)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 2, Deferred: true})
	decisions, slipped := 0, false
	qctx := context.WithValue(ctx, sendingKey{}, func() {
		if decisions++; decisions != 2 || !refusing.mu.TryLock() {
			return // the first instance's, or the instance's gate holds it
		}
		refusing.restUntil, refusing.refusal = time.Now().Add(time.Minute), &httpError{Code: http.StatusTooManyRequests}
		refusing.mu.Unlock()
		slipped = true
	})
	if _, err := st.Search(qctx, "heat pumps", nil); err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if decisions != 2 {
		t.Fatalf("%d send decisions, want 2", decisions)
	}
	if slipped {
		t.Error("a rest was set between the fallback's check and its decision to send")
	}
	if n := asked.Load(); slipped && n != 0 {
		t.Errorf("the fallback went to the instance rested before it was sent, %d times", n)
	}
}

// jsonRefusingPool runs one search on a pool of a resting instance and one
// that refuses JSON with a 403, benching every instance either before the
// query or, as another query's HTML 429 would, once its HTML page waits to
// be admitted after the 403. It returns the 403 instance's request count,
// whether its rest after the query is the one it was benched with, and the
// search's error.
func jsonRefusingPool(t *testing.T, benchFirst bool) (int64, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var asked atomic.Int64
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	t.Cleanup(refuse.Close)
	resting := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(resting.Close)
	held, release := make(chan struct{}), make(chan struct{})
	qctx := holdRequeue(ctx, 1, held, release) // the HTML page after the JSON 403
	st := newSearchTools(resting.URL+","+refuse.URL, "", 0)
	c := st.Engine.(*SearXNGClient)
	st.Limiter = limit.New(limit.Options{Name: "search", Ceiling: 2, Deferred: true})
	limited := &httpError{Code: http.StatusTooManyRequests}
	var refusing *searxInstance
	bench := func(all bool) {
		for _, in := range c.instances {
			switch {
			case in.url == resting.URL:
				in.rest(time.Now(), errors.New("load"))
			case all:
				refusing = in
				in.rest(time.Now(), limited)
			}
		}
	}
	bench(benchFirst)
	done := make(chan error, 1)
	go func() {
		_, err := st.Search(qctx, "heat pumps", nil)
		done <- err
	}()
	if !benchFirst {
		select {
		case <-held:
		case <-ctx.Done():
			t.Fatal("the HTML page never went back to wait for admission")
		}
		bench(true)
	}
	until := refusing.snapshotRest()
	close(release)
	select {
	case err := <-done:
		after := refusing.snapshotRest()
		return asked.Load(), after.Equal(until) && refusing.refusal == error(limited), err
	case <-ctx.Done():
		t.Fatal("the search never finished")
	}
	return 0, false, nil
}

// snapshotRest is when in's rest ends.
func (in *searxInstance) snapshotRest() time.Time {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.restUntil
}

// An instance this query sent its JSON request to was searched, even if it
// was benched before its HTML page could be asked. Counted as skipped, its
// refusal was dropped and the pool said it searched nothing at all.
func TestInstanceAskedForJSONIsNotSkipped(t *testing.T) {
	asked, kept, err := jsonRefusingPool(t, false)
	if asked != 1 {
		t.Fatalf("JSON requests %d, want 1", asked)
	}
	if !kept {
		t.Error("the query's 403 replaced the rest another query's 429 gave the instance")
	}
	if SearchResting(err) {
		t.Errorf("an instance asked for JSON reported as not searched: %v", err)
	}
	if he, ok := errors.AsType[*httpError](err); !ok || he.Code != http.StatusForbidden {
		t.Errorf("error %v does not keep the JSON refusal", err)
	}
}

// The control: every instance resting before the query is not searched,
// and none is asked.
func TestPoolAllRestingIsNotSearched(t *testing.T) {
	asked, _, err := jsonRefusingPool(t, true)
	if !SearchResting(err) || asked != 0 {
		t.Errorf("all resting: resting %v, asked %d; want true, 0", SearchResting(err), asked)
	}
}
