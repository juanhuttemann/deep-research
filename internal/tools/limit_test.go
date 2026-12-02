package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

type searchCounts struct {
	mu           sync.Mutex
	searches, rl int
}

func (c *searchCounts) SearchDone(_ time.Duration, rateLimited bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.searches++
	if rateLimited {
		c.rl++
	}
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
	if got := st.Limiter.Limit(); got != 2 {
		t.Errorf("limit = %d after a 429 at 3, want 2", got)
	}
	if seen.searches != 1 || seen.rl != 1 {
		t.Errorf("observed %d searches, %d rate-limited; want 1 and 1", seen.searches, seen.rl)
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
	var mu sync.Mutex
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsA++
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
	if _, err := st.Search(ctx, "heat pumps", nil); err != nil {
		t.Fatalf("first query: %v, want the second instance's answer", err)
	}
	if got := st.Limiter.Limit(); got != 2 || seen.rl != 1 {
		t.Fatalf("after a 429 then an answer: limit %d, %d 429s observed; want 2 and 1", got, seen.rl)
	}
	if len(changes) != 1 || changes[0].RetryAfter != time.Second {
		t.Errorf("changes %+v, want one decrease holding for the 429's Retry-After of 1s", changes)
	}
	mu.Lock()
	asked := hitsA
	mu.Unlock()
	if _, err := st.Search(ctx, "heat pumps again", nil); err != nil {
		t.Fatalf("second query: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hitsA != asked || seen.rl != 1 {
		t.Errorf("second query: the resting instance asked %d more times, %d 429s observed in all; want 0 and 1", hitsA-asked, seen.rl)
	}
}
