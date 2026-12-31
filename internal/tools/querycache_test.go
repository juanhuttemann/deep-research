package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countedSearXNG answers with what answer returns for each request's number,
// and counts the requests.
func countedSearXNG(t *testing.T, answer func(n int32) (status int, results []map[string]any)) (*SearchTools, *atomic.Int32) {
	t.Helper()
	asked := &atomic.Int32{}
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		status, results := answer(asked.Add(1))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
	t.Cleanup(sv.Close)
	return newSearchTools(sv.URL, "", 0), asked
}

func glacierPage(int32) (int, []map[string]any) {
	return http.StatusOK, []map[string]any{{"url": "https://example.com/ice", "title": "Glacier", "content": "glacier melt"}}
}

type countingObserver struct{ done atomic.Int32 }

func (o *countingObserver) SearchDone(time.Duration, int) { o.done.Add(1) }
func (o *countingObserver) SearchWaited(time.Duration)    {}

func TestRepeatedQueryAsksTheEngineOnce(t *testing.T) {
	st, asked := countedSearXNG(t, glacierPage)
	var lines []string
	st.SetLogger(func(l string) { lines = append(lines, l) })
	o := &countingObserver{}
	ctx := WithSearchObserver(context.Background(), o)
	for _, q := range []string{"Glacier melt", "  glacier   MELT ", "glacier melt"} {
		res, err := st.Search(ctx, q, []string{"glacier"})
		if err != nil || len(res.Findings) != 1 || res.Engine != EngineSearXNG {
			t.Fatalf("%q: %+v, %v", q, res, err)
		}
	}
	// The planner's search is one of the run's too.
	if leads, err := st.Leads(ctx, "glacier melt", 5); err != nil || len(leads) != 1 {
		t.Fatalf("leads %v, %v", leads, err)
	}
	if asked.Load() != 1 || o.done.Load() != 1 {
		t.Errorf("engine asked %d times, %d searches counted, want 1 and 1", asked.Load(), o.done.Load())
	}
	if n := grepLines(lines, "same search as before"); n != 3 {
		t.Errorf("%d reuse lines, want 3: %q", n, lines)
	}
	st.Domains = []string{"example.com"}
	if _, err := st.Search(ctx, "glacier melt", nil); err != nil || asked.Load() != 2 {
		t.Errorf("another domain list: asked %d times, %v", asked.Load(), err)
	}
}

func TestQueryKeyKeepsWhatChangesASearch(t *testing.T) {
	same := [][2]string{{"Ice  Melt", "ice melt"}, {" ice melt\n", "ice melt"}}
	for _, p := range same {
		if queryKey(p[0], nil) != queryKey(p[1], nil) {
			t.Errorf("%q and %q are told apart", p[0], p[1])
		}
	}
	for _, p := range [][2]string{{`"ice melt"`, "ice melt"}, {"melt ice", "ice melt"}, {"ice OR melt", "ice or melt"},
		{"(ice OR melt)", "(ice or melt)"}, {"ice NOT melt", "ice not melt"}, {"ice -melt", "ice melt"}} {
		if queryKey(p[0], nil) == queryKey(p[1], nil) {
			t.Errorf("%q and %q are one search", p[0], p[1])
		}
	}
	if queryKey("ice", []string{"B.example", "a.example"}) != queryKey("ice", []string{"a.example", "b.example"}) {
		t.Error("the order of the sites tells two searches apart")
	}
}

// A failure and an empty answer say nothing of the next try.
func TestFailedAndEmptyAnswersAreNotKept(t *testing.T) {
	st, asked := countedSearXNG(t, func(n int32) (int, []map[string]any) {
		switch n {
		case 1:
			return http.StatusInternalServerError, nil
		case 2:
			return http.StatusOK, nil
		}
		return glacierPage(n)
	})
	if _, err := st.Search(context.Background(), "glacier", nil); err == nil {
		t.Fatal("no error from a failed engine")
	}
	for want := range 2 {
		res, err := st.Search(context.Background(), "glacier", nil)
		if err != nil || len(res.Findings) != want {
			t.Fatalf("%+v, %v; want %d findings", res, err, want)
		}
	}
	if asked.Load() != 3 {
		t.Errorf("asked %d times, want 3", asked.Load())
	}
}

// Results that are all off the subject rest a pool's instance; kept, they
// answered the query again with no instance asked.
func TestOffTopicAnswerIsNotKept(t *testing.T) {
	st, asked := countedSearXNG(t, func(n int32) (int, []map[string]any) {
		if n == 1 {
			return http.StatusOK, []map[string]any{{"url": "https://example.com/shoes", "title": "Shoes", "content": "running shoes"}}
		}
		return glacierPage(n)
	})
	terms := []string{"glacier", "melt"}
	for want := range 2 {
		res, err := st.Search(context.Background(), "glacier melt", terms)
		if err != nil || len(res.Findings) != want {
			t.Fatalf("%+v, %v; want %d findings", res, err, want)
		}
	}
	if asked.Load() != 2 {
		t.Errorf("asked %d times, want 2", asked.Load())
	}
}

func TestSearchesAtOnceShareOneRequest(t *testing.T) {
	entered, release := make(chan struct{}, 8), make(chan struct{})
	st, asked := countedSearXNG(t, func(n int32) (int, []map[string]any) {
		entered <- struct{}{}
		<-release
		return glacierPage(n)
	})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() {
			res, err := st.Search(context.Background(), "glacier", nil)
			if err == nil && len(res.Findings) != 1 {
				err = fmt.Errorf("%d findings", len(res.Findings))
			}
			errs[i] = err
		})
	}
	<-entered
	time.Sleep(20 * time.Millisecond) // let the others reach the wait; the count holds either way
	close(release)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if asked.Load() != 1 {
		t.Errorf("asked %d times, want 1", asked.Load())
	}
}

// A search stopped while it asks leaves the ones waiting on it to ask for
// themselves, and a stopped waiter does not wait on.
func TestStoppedSearchDoesNotFailTheOnesWaiting(t *testing.T) {
	entered, release := make(chan struct{}, 8), make(chan struct{})
	st, asked := countedSearXNG(t, func(n int32) (int, []map[string]any) {
		entered <- struct{}{}
		if n == 1 {
			<-release
		}
		return glacierPage(n)
	})
	defer close(release)
	first, stopFirst := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() { _, err := st.Search(first, "glacier", nil); firstErr <- err }()
	<-entered
	gone, stop := context.WithCancel(context.Background())
	stop()
	if _, err := st.Search(gone, "glacier", nil); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("a stopped waiter: %v", err)
	}
	waited := make(chan error, 1)
	go func() { _, err := st.Search(context.Background(), "glacier", nil); waited <- err }()
	stopFirst()
	if err := <-firstErr; err == nil {
		t.Error("the stopped search did not fail")
	}
	if err := <-waited; err != nil || asked.Load() != 2 {
		t.Errorf("waiting search: %v; asked %d times, want 2", err, asked.Load())
	}
}
