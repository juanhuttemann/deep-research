package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

// cappedProvider is an OpenAI-compatible server that answers 429 to any call
// arriving while cap are already in flight, as a provider's concurrency limit
// does, and streams a fact-check answer to the others after delay.
type cappedProvider struct {
	cap, inFlight, peak, limited, calls atomic.Int64
	delay                               time.Duration
	retryAfter                          string
	body                                string
	// burst, when non-zero, holds the first burst arrivals in ServeHTTP
	// until all burst calls have reached the server so they overlap in one
	// burst instead of racing goroutine startup under load.
	burst     int64
	burstOnce sync.Once
	burstCh   chan struct{}
}

func (p *cappedProvider) waitBurst(ctx context.Context, call int64) {
	if p.burst <= 0 {
		return
	}
	if call >= p.burst {
		p.burstOnce.Do(func() { close(p.burstCh) })
		return
	}
	select {
	case <-p.burstCh:
	case <-ctx.Done():
	}
}

func (p *cappedProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := p.calls.Add(1)
	n := p.inFlight.Add(1)
	defer p.inFlight.Add(-1)
	for {
		peak := p.peak.Load()
		if n <= peak || p.peak.CompareAndSwap(peak, n) {
			break
		}
	}
	p.waitBurst(r.Context(), call)
	if n > p.cap.Load() {
		p.limited.Add(1)
		if p.retryAfter != "" {
			w.Header().Set("Retry-After", p.retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, cmpBody(p.body, `{"error":{"message":"Too Many Requests","code":429}}`))
		return
	}
	time.Sleep(p.delay)
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"verdicts\\\":[{\\\"id\\\":\\\"c1\\\",\\\"status\\\":\\\"supported\\\"}]}\"},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func cmpBody(b, def string) string {
	if b != "" {
		return b
	}
	return def
}

// throttled is an assistant on srv, its model limit started at ceiling 8
// (the fact-check's fan-out) and its changes collected.
func throttled(t *testing.T, srv *httptest.Server, timeout time.Duration, store limit.Store) (*impl, *[]Throttle, *sync.Mutex) {
	t.Helper()
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: timeout, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	// A run sets its logger before any call; without one, lines are kept
	// for the first logger, which parallel calls must not do.
	im.SetProgress(func(string) {})
	var (
		mu  sync.Mutex
		got []Throttle
	)
	im.SetThrottle(func(th Throttle) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, th)
	})
	im.Throttle(Throttling{ModelCeiling: 8, ModelTop: 8, Store: store})
	return im, &got, &mu
}

// factCheckAtOnce runs n fact-check calls at once, as checkAll does, and
// returns how many failed.
func factCheckAtOnce(ctx context.Context, a Assistant, n int) int {
	var wg sync.WaitGroup
	var failed atomic.Int64
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.FactCheck(WithPart(ctx, fmt.Sprintf("part %d", i)), "claims"); err != nil {
				failed.Add(1)
			}
		}()
	}
	wg.Wait()
	return int(failed.Load())
}

// The fact-check sends its parts at once. Against a provider that takes two
// at a time, today's run sent every retry back into the same burst and
// exhausted its attempts; under the model limit every part finishes, each
// 429 burst lowers the limit once, and a call that waited for its turn is
// not killed as silent although it waited longer than its timeout.
func TestFactCheckPartsFinishUnderAProviderCap(t *testing.T) {
	p := &cappedProvider{delay: 30 * time.Millisecond, retryAfter: "1", burst: 8, burstCh: make(chan struct{})}
	p.cap.Store(2)
	srv := newChatServer(p)
	defer srv.Close()
	a, changes, mu := throttled(t, srv, 300*time.Millisecond, limit.Store{})
	stage := NewStage("Fact-Check", time.Now())
	if failed := factCheckAtOnce(WithStage(context.Background(), stage), a, 8); failed != 0 {
		t.Fatalf("%d of 8 parts failed under the limit", failed)
	}
	mu.Lock()
	defer mu.Unlock()
	var decreases int
	for _, c := range *changes {
		if c.Reason == limit.ReasonRateLimited {
			decreases++
		}
	}
	limited := int(p.limited.Load())
	if decreases == 0 || decreases >= limited {
		t.Errorf("%d decreases for %d 429s: want at least one, and fewer than the 429s (one per burst)", decreases, limited)
	}
	st := stage.Stats()
	if st.ModelCalls != 8 || st.RateLimited != int64(limited) || st.Retries != st.Attempts-8 {
		t.Errorf("stage = %+v; want 8 calls, %d 429s, retries = attempts - calls", st, limited)
	}
	if st.QueuedMS == 0 || st.LimitMin >= st.LimitMax {
		t.Errorf("stage = %+v; want time queued and the limit's range", st)
	}
	if st.InputTokens != 800 || st.OutputTokens != 160 || st.WastedTokens != 0 {
		t.Errorf("tokens = in %d out %d wasted %d; want the 8 answers' and no waste (a 429 bills nothing)",
			st.InputTokens, st.OutputTokens, st.WastedTokens)
	}
}

// The fixture above without a limit, as runs went before it: the retries
// rejoin the burst, and parts fail. Without this the test above could pass
// against a provider that never refused enough to matter.
func TestFactCheckPartsFailUnderAProviderCapWithoutALimit(t *testing.T) {
	base := &cappedProvider{delay: 30 * time.Millisecond, retryAfter: "1", burst: 8, burstCh: make(chan struct{})}
	base.cap.Store(2)
	bsrv := newChatServer(base)
	defer bsrv.Close()
	b, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: bsrv.URL, OpenAIModel: "m", ModelCallTimeout: 300 * time.Millisecond, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	b.SetProgress(func(string) {})
	if failed := factCheckAtOnce(context.Background(), b, 8); failed == 0 {
		t.Errorf("unlimited: no part failed (%d 429s); the fixture should show what the limit fixes", base.limited.Load())
	}
}

// OpenRouter's daily cap on free models is a 429 too, but a final one: it
// must end the call at once, and lower nothing, since it is not congestion.
func TestDailyCapIsFinalAndLowersNothing(t *testing.T) {
	p := &cappedProvider{body: `{"error":{"message":"Rate limit exceeded: free-models-per-day","code":429}}`}
	p.cap.Store(0)
	srv := newChatServer(p)
	defer srv.Close()
	a, changes, mu := throttled(t, srv, time.Second, limit.Store{})
	_, err := a.FactCheck(context.Background(), "claims")
	if err == nil || !strings.Contains(err.Error(), "daily request limit") {
		t.Fatalf("err = %v, want the daily cap's final error", err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Errorf("%d calls: the daily cap was retried", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*changes) != 0 || a.limits.model.Limit() != 8 {
		t.Errorf("limit %d, changes %+v: the daily cap lowered it", a.limits.model.Limit(), *changes)
	}
}

// A 429 that arrives in the stream after a 200 (the Pi bridge sends one when
// the provider refuses after the headers went out) is a rate limit too.
func TestMidStream429IsARateLimit(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &ssestream.StreamError{Message: "received error while streaming",
		Event: ssestream.Event{Data: []byte(`{"error":{"message":"429 Too Many Requests","type":"api_error","code":429}}`)}})
	if o, _ := outcome(err); o != limit.RateLimited {
		t.Errorf("mid-stream 429 = %v, want RateLimited", o)
	}
	other := &ssestream.StreamError{Event: ssestream.Event{Data: []byte(`{"error":{"message":"bad gateway","code":502}}`)}}
	if o, _ := outcome(other); o != limit.Other {
		t.Errorf("mid-stream 502 = %v, want Other", o)
	}
	if o, _ := outcome(errors.New("the model said 429 times")); o != limit.Other {
		t.Errorf("a 429 in prose = %v, want Other", o)
	}
}

// The model limit's saved entry is keyed by the harness and the model behind
// a harness: the Pi bridge listens on a new port every run, so keyed by its
// address the entry was never found again.
func TestModelKeyBehindAHarnessIgnoresThePort(t *testing.T) {
	key := func(url, harness string) string {
		a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: url, OpenAIModel: "vendor/m", Harness: harness})
		if err != nil {
			t.Fatal(err)
		}
		return a.(*impl).modelKey()
	}
	if a, b := key("http://127.0.0.1:41001/v1", "Pi"), key("http://127.0.0.1:52002/v1", "Pi"); a != b {
		t.Errorf("two bridge runs: %q and %q, want one key", a, b)
	}
	direct := key("https://user:secret@api.example.com/v1?key=abc", "")
	if strings.Contains(direct, "secret") || strings.Contains(direct, "abc") || !strings.Contains(direct, "api.example.com/v1") {
		t.Errorf("direct key = %q: want the endpoint without credentials or query", direct)
	}
}

// A rate-limited run writes its lowered limit at once, under the model's key.
func TestRateLimitedRunSavesItsLimit(t *testing.T) {
	p := &cappedProvider{delay: 10 * time.Millisecond, retryAfter: "1"}
	p.cap.Store(1)
	srv := newChatServer(p)
	defer srv.Close()
	store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
	a, _, _ := throttled(t, srv, time.Second, store)
	if failed := factCheckAtOnce(context.Background(), a, 3); failed != 0 {
		t.Fatalf("%d parts failed", failed)
	}
	e, ok := store.Get(a.modelKey())
	if !ok || e.Limit >= 8 {
		t.Fatalf("saved entry = %+v, %v; want the lowered limit", e, ok)
	}
}

// A 429 under a model limit is not one of the call's retries: counted as
// one, a call ran out of attempts before the limit had come down to what the
// provider takes. It has its own bound, and without a limit (a follow-up
// question, Chat) it is a retry as before.
func TestRateLimitedTriesAreNotRetries(t *testing.T) {
	rl := fmt.Errorf("x: %w", &ssestream.StreamError{Event: ssestream.Event{Data: []byte(`{"error":{"code":429}}`)}})
	var tr tries
	for i := range maxRateLimited - 1 {
		if !tr.next(rl, true, 2) {
			t.Fatalf("429 %d under a limit ended the call", i+1)
		}
	}
	// The 429s took none of the two retries other failures get.
	for i, want := range []bool{true, true, false} {
		if got := tr.next(errSilent, true, 2); got != want {
			t.Errorf("failure %d after the 429s: another attempt = %v, want %v (%+v)", i+1, got, want, tr)
		}
	}
	tr = tries{limited: maxRateLimited - 1}
	if tr.next(rl, true, 2) {
		t.Errorf("429 %d went on: the bound is %d", maxRateLimited, maxRateLimited)
	}
	tr = tries{}
	if !tr.next(rl, false, 1) || tr.next(rl, false, 1) {
		t.Errorf("without a limit a 429 must use a retry: %+v", tr)
	}
	got := retryNotice("fact_checker part 1", 0, time.Minute, true, 2, maxRateLimited, true, errors.New("429"))
	if want := "retrying fact_checker part 1 once the model limit has room (rate-limited, try 2 of 8): 429"; got != want {
		t.Errorf("notice = %q\nwant     %q", got, want)
	}
}

// The throttle's words are both surfaces' and Pi's: each reason reads as
// what happened, and a 429 at the floor, which lowers nothing, does not
// claim a decrease.
func TestThrottleTextSaysWhatHappened(t *testing.T) {
	for _, c := range []struct {
		th   Throttle
		want string
	}{
		{Throttle{Resource: "model", From: 8, To: 6, Reason: limit.ReasonRateLimited, RetryAfterMS: 2000},
			"model calls: 6 at once, down from 8 (rate-limited; pausing 2s)"},
		{Throttle{Resource: "search", From: 1, To: 1, Reason: limit.ReasonRateLimited, RetryAfterMS: 2000},
			"searches: 1 at once (rate-limited; pausing 2s)"},
		{Throttle{Resource: "search", Engine: "searxng", From: 3, To: 2, Reason: limit.ReasonRateLimited, RetryAfterMS: 60000},
			"searxng searches: 2 at once, down from 3 (rate-limited; pausing 1m)"},
		{Throttle{Resource: "model", From: 4, To: 5, Reason: limit.ReasonRecovered}, "model calls: 5 at once, up from 4"},
		{Throttle{Resource: "model", From: 8, To: 2, Reason: limit.ReasonSaved, SinceS: 3 * 3600},
			"model calls: 2 at once (rate-limited 3 h ago)"},
	} {
		if got := c.th.Text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.th, got, c.want)
		}
	}
}

// Retry-After may be an HTTP date. That form fell back to the 2 s default,
// so a provider asking for a longer pause got hit again early.
func TestRetryAfterReadsBothForms(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for h, want := range map[string]time.Duration{
		"7":                             7 * time.Second,
		"Thu, 01 Jan 2026 12:00:30 GMT": 30 * time.Second,
		"Thu, 01 Jan 2026 11:00:00 GMT": 0,
		"soon":                          0,
		"":                              0,
	} {
		if got := limit.RetryAfter(h, now); got != want {
			t.Errorf("RetryAfter(%q) = %v, want %v", h, got, want)
		}
	}
}

// cutOffProvider answers every call with a fact-check cut off at the output
// limit, billed 100 in and 20 out.
func cutOffProvider(t *testing.T) *httptest.Server {
	t.Helper()
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"verdicts\\\":[{\\\"claim_id\\\":\"},\"finish_reason\":\"length\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A fact-check answer cut off at the output limit is billed and thrown away,
// yet its stage recorded it as useful tokens and no waste. A cut-off report
// is kept, and is not waste.
func TestDiscardedCutOffAnswerIsWaste(t *testing.T) {
	a, _, _ := throttled(t, cutOffProvider(t), 5*time.Second, limit.Store{})
	fc := NewStage("Fact-Check", time.Now())
	if _, err := a.FactCheck(WithStage(context.Background(), fc), "claims"); err == nil {
		t.Fatal("a cut-off fact-check was taken as an answer")
	}
	if st := fc.Stats(); st.WastedTokens != 120 || st.InputTokens != 100 || st.OutputTokens != 20 {
		t.Errorf("fact-check stage %+v; want 100 in, 20 out, all 120 wasted", st)
	}
	sum := NewStage("Summarize", time.Now())
	if _, err := a.Summarize(WithStage(context.Background(), sum), "findings"); err != nil {
		t.Fatalf("a cut-off report: %v, want it kept", err)
	}
	if st := sum.Stats(); st.WastedTokens != 0 || st.InputTokens != 100 {
		t.Errorf("summarize stage %+v; want the kept report's tokens and no waste", st)
	}
}

// The stage's limit range takes every value the limit had around its calls:
// a 429 in the stage's last call lowered the limit after the last admission,
// and the range sampled at admission never showed the decrease.
func TestStageRangeShowsADecreaseAfterItsLastAdmission(t *testing.T) {
	p := &cappedProvider{}
	p.cap.Store(0) // every call gets a 429
	srv := newChatServer(p)
	t.Cleanup(srv.Close)
	a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
	st := NewStage("Analyze", time.Now())
	ctx, cancel := context.WithTimeout(WithStage(context.Background(), st), 300*time.Millisecond)
	defer cancel()
	_, _ = a.FactCheck(ctx, "claims") // the 429's 2 s cooldown outlasts ctx: one attempt
	if s := st.Stats(); s.LimitMax != 8 || s.LimitMin != 6 {
		t.Errorf("limit range %d..%d, want 6..8: the 429 lowered it from 8", s.LimitMin, s.LimitMax)
	}
}

// once429 answers its first call 429 (Retry-After 1) and the rest with an
// unstreamed answer, as a chat's calls are.
func once429(t *testing.T) *httptest.Server {
	t.Helper()
	var calls atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"Too Many Requests","code":429}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"an answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The questions asked about a finished run (ask) went to the provider
// outside any model limit: a 429 used up one of the call's retries, and
// with none left the question failed. Under the limit it waits out the
// cooldown, and the lowered limit is saved for the next run.
func TestChatIsUnderTheModelLimit(t *testing.T) {
	cfg := Config{OpenAIAPIKey: "k", OpenAIBaseURL: once429(t).URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second}
	c, err := NewChat(cfg, "overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.impl.SetProgress(func(string) {})
	store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
	c.Throttle(Throttling{ModelCeiling: 8, ModelTop: 8, Store: store})
	if a, err := c.Ask(context.Background(), "what did it find?"); err != nil || a != "an answer" {
		t.Fatalf("Ask = %q, %v; want the answer after the 429's cooldown", a, err)
	}
	if e, ok := store.Get(c.impl.modelKey()); !ok || e.Limit != 6 {
		t.Errorf("saved %+v, %v; want the limit lowered to 6", e, ok)
	}
	plain, err := NewChat(Config{OpenAIAPIKey: "k", OpenAIBaseURL: once429(t).URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second}, "overview", nil)
	if err != nil {
		t.Fatal(err)
	}
	plain.impl.SetProgress(func(string) {})
	if _, err := plain.Ask(context.Background(), "what did it find?"); err == nil {
		t.Error("without the limit a 429 with no retries left still answered: the test proves nothing")
	}
}

// The model ceiling is the most calls in flight, and at the default the
// fact-check still sends all 8 parts at once: a provider with no cap saw a
// peak of exactly the ceiling, 8, 2 or 1.
func TestModelCeilingBoundsCallsInFlight(t *testing.T) {
	for _, ceiling := range []int{8, 2, 1} {
		p := &cappedProvider{delay: 50 * time.Millisecond}
		p.cap.Store(100)
		srv := newChatServer(p)
		a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
		a.Throttle(Throttling{ModelCeiling: ceiling, ModelTop: 8})
		if failed := factCheckAtOnce(context.Background(), a, 8); failed != 0 {
			t.Fatalf("ceiling %d: %d parts failed", ceiling, failed)
		}
		if peak := p.peak.Load(); peak != int64(ceiling) {
			t.Errorf("ceiling %d: peak in flight %d", ceiling, peak)
		}
		srv.Close()
	}
}

// A call cancelled while it waited for the model limit spent that wait in
// its stage, though no attempt was made: dropped, a stage stuck behind a
// cooldown showed no queueing at all.
func TestCancelledWaitIsQueuedTime(t *testing.T) {
	p := &cappedProvider{}
	p.cap.Store(100)
	srv := newChatServer(p)
	t.Cleanup(srv.Close)
	a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
	a.Throttle(Throttling{ModelCeiling: 1, ModelTop: 8})
	hold, err := a.limits.model.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Done(limit.Success, 0)
	st := NewStage("Fact-Check", time.Now())
	var clockMu sync.Mutex
	cur := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return cur
	}
	ctx, cancel := context.WithCancel(WithStage(context.Background(), st))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.FactCheck(ctx, "claims")
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for a.limits.model.Stats().Queued == 0 {
		if time.Now().After(deadline) {
			t.Fatal("call did not queue behind held slot")
		}
		time.Sleep(time.Millisecond)
	}
	clockMu.Lock()
	cur = cur.Add(150 * time.Millisecond)
	clockMu.Unlock()
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a call that never got a slot answered")
	}
	if s := st.Stats(); s.QueuedMS < 150 || s.Attempts != 0 || p.calls.Load() != 0 {
		t.Errorf("stage %+v, provider calls %d; want ≥150 ms queued and no attempt", s, p.calls.Load())
	}
}

// A fact-check answered with nothing the run can use (no verdict, no
// inference) is billed all the same, and its part is lost: that was
// recorded as useful tokens.
func TestUnusableFactCheckIsWaste(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"I could not check these claims.\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
	st := NewStage("Fact-Check", time.Now())
	fc, err := a.FactCheck(WithPart(WithStage(context.Background(), st), "part 1"), "claims")
	if err != nil || len(fc.Verdicts) != 0 {
		t.Fatalf("FactCheck = %+v, %v; want an empty answer", fc, err)
	}
	if s := st.Stats(); s.WastedTokens != 120 {
		t.Errorf("stage %+v; want the 120 billed tokens wasted", s)
	}
}

// A replay's model calls are live and its searches are not: under the
// replay's limits (NoSearch), a clean run moves the saved model entry and
// leaves the saved search entry as it was.
func TestReplayUpdatesTheModelEntryOnly(t *testing.T) {
	p := &cappedProvider{}
	p.cap.Store(100)
	srv := newChatServer(p)
	t.Cleanup(srv.Close)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second,
		SearXNGURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	im.SetProgress(func(string) {})
	if im.searchTools == nil {
		t.Fatal("no search tools: the search entry would be untouched for nothing")
	}
	store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
	store.Set(im.modelKey(), 5)
	store.Set(limit.Key("search", "searxng", "http://127.0.0.1:1"), 1)
	im.Throttle(Throttling{ModelCeiling: 8, ModelTop: 8, SearchCeiling: 1, SearchTop: 3, Store: store, NoSearch: true})
	if _, err := im.FactCheck(context.Background(), "claims"); err != nil {
		t.Fatal(err)
	}
	im.CloseLimits()
	if e, ok := store.Get(im.modelKey()); !ok || e.Limit != 6 {
		t.Errorf("model entry %+v, %v; want the clean replay's 5+1", e, ok)
	}
	if e, ok := store.Get(limit.Key("search", "searxng", "http://127.0.0.1:1")); !ok || e.Limit != 1 {
		t.Errorf("search entry %+v, %v; want the 1 it had", e, ok)
	}
}

// An attempt billed and then failed mid-stream is waste once, when it
// fails. When the retry's answer was unusable too, the discard added the
// failed attempt's tokens a second time.
func TestFailedThenUnusableFactCheckIsWastedOnce(t *testing.T) {
	var n atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"I could not check these claims.\"},\"finish_reason\":null}]}\n\n")
		if n.Add(1) == 1 {
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":300,\"completion_tokens\":40,\"total_tokens\":340}}\n\n")
			fmt.Fprint(w, "data: {\"error\":{\"message\":\"upstream reset\",\"code\":502}}\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
	st := NewStage("Fact-Check", time.Now())
	fc, err := a.FactCheck(WithPart(WithStage(context.Background(), st), "part 1"), "claims")
	if err != nil || len(fc.Verdicts) != 0 || n.Load() != 2 {
		t.Fatalf("FactCheck = %+v, %v after %d requests; want an empty answer on the second", fc, err, n.Load())
	}
	s := st.Stats()
	if s.Attempts != 2 || s.InputTokens != 400 || s.OutputTokens != 60 || s.WastedTokens != 460 {
		t.Errorf("stage %+v; want 2 attempts, 400 in, 60 out, all 460 wasted once", s)
	}
}

// A kept cut-off answer takes back only the waste it added. Billed at
// MaxCount, its waste clipped against what the stage already held, and
// taking back its whole bill also erased the empty stream's 100 tokens
// thrown away before it.
func TestKeptCutOffAtMaxCountKeepsEarlierWaste(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			// A stream that yields no text, billed 100.
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":20,\"total_tokens\":100}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"# Report\n\nMost of a report"},"finish_reason":"length"}],"usage":{"prompt_tokens":%d,"completion_tokens":0,"total_tokens":%d}}`, int64(MaxCount), int64(MaxCount))
	}))
	t.Cleanup(srv.Close)
	a, _, _ := throttled(t, srv, 5*time.Second, limit.Store{})
	st := NewStage("Summarize", time.Now())
	sum, err := a.Summarize(WithStage(context.Background(), st), "findings")
	if err != nil || !strings.Contains(sum.Report, "Most of a report") {
		t.Fatalf("Summarize = %+v, %v; want the cut-off report kept", sum, err)
	}
	if s := st.Stats(); s.WastedTokens < 100 {
		t.Errorf("stage %+v; want the empty stream's 100 tokens still wasted", s)
	}
}

// A paper API's 429 is said as the search engine's is, with the API's name.
func TestPaperThrottleNamesItsAPI(t *testing.T) {
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIModel: "m", SearXNGURL: "https://search.example"})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	var got []Throttle
	im.SetThrottle(func(th Throttle) { got = append(got, th) })
	im.Throttle(Throttling{ModelCeiling: 1, ModelTop: 1, SearchCeiling: 1, SearchTop: 1})
	if len(im.limits.search) != 4 {
		t.Errorf("%d limits, want the engine's and three paper APIs'", len(im.limits.search))
	}
	slot, err := im.paperLimit(limit.Store{}, "arxiv", "https://arxiv.example").Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	slot.Done(limit.RateLimited, 10*time.Second)
	if len(got) != 1 || got[0].Resource != "papers" || got[0].Text() != "arxiv requests: 1 at once (rate-limited; pausing 10s)" {
		t.Errorf("throttles = %+v", got)
	}
}

// Each engine of a run with fallbacks has a limit of its own, and a change of
// one says whose it is. With one engine there is nothing to tell apart.
func TestSearchThrottleNamesItsEngine(t *testing.T) {
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"results":[{"url":"https://b.example","title":"b"}],"engineTimings":[]}`)
			return
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	for fallback, want := range map[string]string{"degoog": "searxng searches: 2 at once, down from 3", "": "searches: 2 at once, down from 3"} {
		a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", SearXNGURL: srv.URL, DegoogURL: srv.URL, SearchFallback: fallback})
		if err != nil {
			t.Fatal(err)
		}
		im := a.(*impl)
		var mu sync.Mutex
		var got []Throttle
		im.SetThrottle(func(th Throttle) {
			mu.Lock()
			got = append(got, th)
			mu.Unlock()
		})
		im.Throttle(Throttling{ModelCeiling: 1, ModelTop: 1, SearchCeiling: 3, SearchTop: 3})
		_, err = im.searchTools.Leads(context.Background(), "q", 5)
		if (err == nil) != (fallback != "") {
			t.Errorf("fallback %q: %v", fallback, err)
		}
		mu.Lock()
		if len(got) == 0 || !strings.HasPrefix(got[0].Text(), want) || (got[0].Engine != "") != (fallback != "") {
			t.Errorf("fallback %q: %+v", fallback, got)
		}
		mu.Unlock()
	}
}
