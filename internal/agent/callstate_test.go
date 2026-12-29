package agent

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"
)

// A tracked call's states are sent when they change, each with the clock it
// starts from, and not once a second as the status line is: each one is kept
// in the run's timeline.
func TestCallTrackerSendsEachStateOnce(t *testing.T) {
	var got []CallState
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := t0
	track := newCallTracker(2, 2, entriesUnit("judged", "judged", "status"), func() time.Time { return now },
		func(s CallState) { got = append(got, s) })
	step := func(d time.Duration, partial, thinking string) {
		now = t0.Add(d)
		track(partial, thinking)
	}
	step(0, "", "")
	step(5*time.Second, "", "")
	step(7*time.Second, "", "hm")
	step(8*time.Second, "", "hmm")
	step(9*time.Second, `{"verdicts":[`, "hmm")
	step(11*time.Second, `{"verdicts":[{"status":"supported"}`, "hmm")
	step(15*time.Second, `{"verdicts":[{"status":"supported"}`, "hmm")
	step(21*time.Second, `{"verdicts":[{"status":"supported"}`, "hmm")
	step(22*time.Second, `{"verdicts":[{"status":"supported"}`, "hmm")
	step(23*time.Second, `{"verdicts":[{"status":"supported"},{"status":"supported"}`, "hmm")
	step(25*time.Second, `{"verdicts":[{"status":"supported"},{"status":"supported"},{"status":"supported"}`, "hmm")
	want := []CallState{
		{State: CallWaiting, Attempt: 2},
		{State: CallThinking, Attempt: 2, Seconds: 7},
		{State: CallWriting, Attempt: 2, Seconds: 9},
		{State: CallWriting, Attempt: 2, Judged: 1, Seconds: 11},
		{State: CallStalled, Attempt: 2, Judged: 1, Seconds: 10},
		{State: CallWriting, Attempt: 2, Judged: 2, Seconds: 23},
	}
	if !slices.Equal(got, want) {
		t.Errorf("states:\n%+v\nwant:\n%+v", got, want)
	}
}

// A call retried says so and is waiting again; one that is not tracked
// (the recheck of the revisions, a one-call check) reports no state, and the
// status line stays its own.
func TestRetriedCallReportsItsAttempt(t *testing.T) {
	// The first attempt fails with a 500, not a timeout: one short enough for a
	// test could run out on a busy machine before the request was sent.
	var requests atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "upstream boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const verdicts = `{"verdicts":[{"id":"c1","status":"supported"},{"id":"c1","status":"supported"}]}`
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", verdicts)
	}))
	defer srv.Close()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []CallState
	a.(interface {
		SetCalls(func(string, CallState))
	}).SetCalls(func(part string, s CallState) {
		mu.Lock()
		defer mu.Unlock()
		if part != "claim c1" {
			t.Errorf("state of %q, want claim c1", part)
		}
		s.Seconds = 0 // how long the machine took, not what this checks
		got = append(got, s)
	})
	ctx := WithPart(context.Background(), "claim c1")
	if _, err := a.FactCheck(WithAsked(ctx, 1), "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	want := []CallState{
		{State: CallWaiting, Attempt: 1, Attempts: 2, Asked: 1},
		{State: CallRetrying, Attempt: 2, Attempts: 2, Asked: 1},
		{State: CallWaiting, Attempt: 2, Attempts: 2, Asked: 1},
		{State: CallWriting, Attempt: 2, Attempts: 2, Judged: 1, Asked: 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("states:\n%+v\nwant:\n%+v", got, want)
	}
	got = nil
	mu.Unlock()
	if n := requests.Load(); n != 2 {
		t.Errorf("want 1 attempt + 1 retry = 2 requests, got %d", n)
	}
	if _, err := a.FactCheck(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 0 {
		t.Errorf("an untracked call reported %+v", got)
	}
}

// The unstreamed call behind a server that ignores stream:true reports
// nothing itself: its retry read "retrying" for as long as it ran.
func TestUnstreamedRetryIsWaitingAgain(t *testing.T) {
	var got []string
	a := &impl{retries: 2, callf: func(_ string, s CallState) { got = append(got, s.State) }}
	ctx := WithAsked(WithPart(context.Background(), "claim c1"), 1)
	if !a.beforeRetry(ctx, "fact_checker claim c1", false, tries{n: 1, failed: 1}, time.Minute, errSilent) {
		t.Fatal("the retry was not wanted")
	}
	if want := []string{CallRetrying, CallWaiting}; !slices.Equal(got, want) {
		t.Errorf("states %q, want %q", got, want)
	}
}

// Two calls that end together sent their totals in either order, and the
// count on screen went back.
func TestTokenTotalsNeverGoBack(t *testing.T) {
	last := 0
	a := &impl{usagef: func(total int) {
		if total < last {
			t.Errorf("total went from %d back to %d", last, total)
		}
		time.Sleep(time.Millisecond)
		last = total
	}}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			r := &agent.Response{}
			r.Update(&agent.ResponseUpdate{Contents: message.Contents{&message.UsageContent{Details: message.UsageDetails{TotalTokenCount: 10}}}})
			a.addUsage(context.Background(), r, false)
		})
	}
	wg.Wait()
	if last != 200 {
		t.Errorf("last total %d, want 200", last)
	}
}
