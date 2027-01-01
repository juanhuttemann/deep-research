package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/openai/openai-go/v3"
)

// scriptedServer answers call n (from 1) with reply(n): "" sends the headers
// and then nothing until the client hangs up, "preamble" the same after a
// role-only chunk, "think" one piece of reasoning and then nothing, "fail" is a 500, "limited" a 429, "json" the whole answer unstreamed after
// delay ("json-empty" one with no content, "headers" only its headers), "empty"
// a stream that finishes with no output, "stall" sends
// one piece and goes quiet, "blank" streams line breaks without end, "steady" streams until steadyRelease closes (or 1s if nil), and anything else is streamed as the answer after
// delay. It records how many calls were open when each arrived.
type scriptedServer struct {
	*httptest.Server
	reply         func(n int) string
	delay         time.Duration
	steadyRelease <-chan struct{}

	mu         sync.Mutex
	open, sent int
	openAt     []int
}

func newScriptedServer(t *testing.T, reply func(n int) string) *scriptedServer {
	t.Helper()
	s := &scriptedServer{reply: reply}
	s.Server = newChatServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *scriptedServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sent++
	n := s.sent
	s.openAt = append(s.openAt, s.open)
	s.open++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.open--
		s.mu.Unlock()
	}()
	reply := s.reply(n)
	if s.serveWhole(w, r, reply) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.(http.Flusher).Flush()
	if reply == "" {
		<-r.Context().Done()
		return
	}
	for reply == "blank" {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\\n\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}
	if reply == "empty" {
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		return
	}
	if delta, ok := map[string]string{"preamble": `"content":""`, "think": `"reasoning":"hm"`,
		"tool": `"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{"}}]`}[reply]; ok {
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",%s}}]}\n\n", delta)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	select {
	case <-time.After(s.delay):
	case <-r.Context().Done():
		return
	}
	fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q}}]}\n\n", reply)
	w.(http.Flusher).Flush()
	if reply == "stall" {
		<-r.Context().Done()
		return
	}
	if reply == "steady" && !s.serveSteady(w, r) {
		return
	}
	fmt.Fprint(w, "data: [DONE]\n\n") // sent once open is counted down
}

// serveSteady streams keepalive chunks until steadyRelease closes (or for 1s
// when steadyRelease is nil) and reports whether the client stayed connected.
func (s *scriptedServer) serveSteady(w http.ResponseWriter, r *http.Request) bool {
	release := s.steadyRelease
	if release == nil {
		done := make(chan struct{})
		time.AfterFunc(time.Second, func() { close(done) })
		release = done
	}
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-release:
			return true
		case <-r.Context().Done():
			return false
		case <-tick.C:
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\".\"}}]}\n\n")
			w.(http.Flusher).Flush()
		}
	}
}

// serveWhole answers the replies that are no stream, and reports whether reply
// is one.
func (s *scriptedServer) serveWhole(w http.ResponseWriter, r *http.Request, reply string) bool {
	if reply == "fail" {
		http.Error(w, `{"error":{"message":"Engine protocol predict request failed: fetch failed"}}`, http.StatusInternalServerError)
		return true
	}
	if reply == "headers" {
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return true
	}
	if reply == "json" || reply == "json-empty" {
		select {
		case <-time.After(s.delay):
		case <-r.Context().Done():
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		content := map[string]string{"json": "whole"}[reply]
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, content)
		return true
	}
	if reply == "limited" {
		w.Header().Set("Retry-After", "1")
		http.Error(w, `{"error":{"message":"overloaded","code":429}}`, http.StatusTooManyRequests)
		return true
	}
	return false
}

func (s *scriptedServer) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

func (s *scriptedServer) openCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

// script replies with each of replies in turn, and the last from then on.
func script(replies ...string) func(int) string {
	return func(n int) string { return replies[min(n, len(replies))-1] }
}

// localRun is an assistant on srv with the given silence and calls at once.
func localRun(t *testing.T, srv *scriptedServer, silence time.Duration, ceiling int) (*impl, *[]string) {
	t.Helper()
	as, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		ModelCallTimeout: silence, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	a := as.(*impl)
	a.Throttle(Throttling{ModelCeiling: ceiling, ModelTop: ceiling,
		Store: limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}})
	var mu sync.Mutex
	var lines []string
	a.logf = func(s string) { mu.Lock(); lines = append(lines, s); mu.Unlock() }
	return a, &lines
}

// A local server that took a call and never started it was sent the call
// again twice more, each on top of the cancelled one, and the reader was told
// only that the model sent nothing.
func TestSilentLocalServerIsAskedOnceMore(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	a, lines := localRun(t, srv, 40*time.Millisecond, 8)
	_, err := a.summarizer(context.Background(), "p")
	if !errors.Is(err, errSilent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want silence reported as a deadline", err)
	}
	for _, want := range []string{"the local model server stopped answering (nothing for 80ms)",
		"reload the model or restart the server, then use --concurrency 1 (concurrency: 1 in config.yaml)", "model_call_timeout"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if n := srv.calls(); n != 2 {
		t.Errorf("sent %d times, want 2", n)
	}
	if l := strings.Join(*lines, "\n"); !strings.Contains(l, "attempt 2 of 2") || !strings.Contains(l, "one at a time") {
		t.Errorf("the retry line does not say what changed:\n%s", l)
	}

	// The next call is tried once, and fails or not on its own.
	if _, err := a.summarizer(context.Background(), "p"); err == nil || srv.calls() != 3 {
		t.Errorf("a later call: err %v after %d calls in all, want a failure after 3", err, srv.calls())
	}
}

// Advice to lower the concurrency is no help to a run already at 1.
func TestSilentLocalServerAtConcurrencyOne(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	a, lines := localRun(t, srv, 20*time.Millisecond, 1)
	_, err := a.summarizer(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "stopped answering") || strings.Contains(err.Error(), "--concurrency") {
		t.Errorf("err = %v, want no concurrency advice", err)
	}
	if l := strings.Join(*lines, "\n"); strings.Contains(l, "one at a time") {
		t.Errorf("a run already at one call at a time was said to change:\n%s", l)
	}
}

func TestSlowLocalModelStartsOnTheRetry(t *testing.T) {
	srv := newScriptedServer(t, script("the report"))
	srv.delay = 300 * time.Millisecond // over one wait, under the doubled one
	a, _ := localRun(t, srv, 200*time.Millisecond, 8)
	out, err := a.summarizer(context.Background(), "p")
	if err != nil || out != "the report" {
		t.Fatalf("got %q, %v", out, err)
	}
	if n := srv.calls(); n != 2 {
		t.Errorf("sent %d times, want 2", n)
	}
}

// Parallel calls that all went unanswered are asked again one by one, never
// together, and the first to fail its retry ends the others' too.
func TestSilentParallelCallsRetryAlone(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	a, _ := localRun(t, srv, 200*time.Millisecond, 8)
	errs := make([]error, 3)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = a.summarizer(context.Background(), "p") })
	}
	wg.Wait()
	for _, err := range errs {
		if err == nil || !strings.Contains(err.Error(), "stopped answering") {
			t.Errorf("err = %v", err)
		}
	}
	if n := srv.calls(); n != 4 {
		t.Errorf("sent %d calls, want the 3 and one retry", n)
	}
	if n := a.limits.model.Limit(); n != 1 {
		t.Errorf("limit %d, want 1", n)
	}
}

// The retry waits for a call still streaming, long past its own pause.
func TestSilentLocalRetryWaitsForTheOtherCall(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	stopSteady := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(stopSteady)

	srv := newScriptedServer(t, script("steady", "", "ok"))
	srv.steadyRelease = release
	a, _ := localRun(t, srv, 500*time.Millisecond, 8)
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := a.summarizer(context.Background(), "p"); err != nil {
			t.Errorf("the streaming call: %v", err)
		}
	})
	for srv.calls() == 0 {
		time.Sleep(time.Millisecond)
	}
	go func() {
		for {
			// Hold the first call open until the second call's silent attempt
			// has closed and its retry is queued behind the lowered limit.
			if a.limits.model.Stats().Queued > 0 && srv.openCount() == 1 {
				stopSteady()
				return
			}
			select {
			case <-t.Context().Done():
				stopSteady()
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	if out, err := a.summarizer(context.Background(), "p"); err != nil || out != "ok" {
		t.Errorf("got %q, %v", out, err)
	}
	wg.Wait()
	if want := []int{0, 1, 0}; !slices.Equal(srv.openAt, want) {
		t.Errorf("calls open at each arrival %v, want %v", srv.openAt, want)
	}
}

// Nothing is saved for the next run: silence is not a rate limit.
func TestSilenceSavesNoLimit(t *testing.T) {
	srv := newScriptedServer(t, script("", "the report"))
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
	a.Throttle(Throttling{ModelCeiling: 8, ModelTop: 8, Store: store})
	if _, err := a.summarizer(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	a.CloseLimits()
	if e, ok := store.Get(a.modelKey()); ok {
		t.Errorf("saved %+v", e)
	}
}

// Once the server answers a call, the ones after it have their retries back.
func TestLocalServerThatAnswersAgainGetsRetries(t *testing.T) {
	srv := newScriptedServer(t, script("", "", "back", "fail", "fail", "done"))
	a, _ := localRun(t, srv, 200*time.Millisecond, 8)
	for i, want := range []string{"", "back", "done"} {
		out, err := a.summarizer(context.Background(), "p")
		if out != want || (err == nil) != (want != "") {
			t.Fatalf("call %d: %q, %v; want %q", i, out, err, want)
		}
	}
	if n := srv.calls(); n != 6 {
		t.Errorf("sent %d calls, want 6", n)
	}
}

// The engine dying under the retry is the same failure, not a new one to
// retry: the error keeps both.
func TestLocalEngineDyingOnTheRetryIsFinal(t *testing.T) {
	srv := newScriptedServer(t, script("", "fail"))
	a, _ := localRun(t, srv, 150*time.Millisecond, 8)
	_, err := a.summarizer(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "nothing for 150ms, then: ") || !strings.Contains(err.Error(), "fetch failed") {
		t.Errorf("err = %v", err)
	}
	if n := srv.calls(); n != 2 {
		t.Errorf("sent %d times, want 2", n)
	}
}

// Pi's bridge sends a role-only chunk once its upstream returns headers. It
// was taken for an answer, and a model that then hung kept every retry.
func TestPreambleIsNotAnAnswer(t *testing.T) {
	srv := newScriptedServer(t, script("preamble"))
	a, _ := localRun(t, srv, 60*time.Millisecond, 8)
	_, err := a.summarizer(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "stopped answering (nothing for 120ms)") {
		t.Errorf("err = %v", err)
	}
	if n := srv.calls(); n != 2 || a.limits.model.Limit() != 1 {
		t.Errorf("sent %d times at limit %d, want 2 at 1", n, a.limits.model.Limit())
	}
}

// Pi reports an overloaded upstream as a 429, which is requeued up to eight
// times: after silence that sent a stuck server call after call. The limit
// still takes the 429 as one.
func TestRateLimitAfterSilenceIsNotRequeued(t *testing.T) {
	srv := newScriptedServer(t, script("", "limited"))
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	for i, want := range []string{"stopped answering (nothing for 100ms, then: ", "stopped answering ("} {
		_, err := a.summarizer(context.Background(), "p")
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "overloaded") ||
			!strings.Contains(err.Error(), "--concurrency 1") {
			t.Errorf("call %d: err = %v, want %q and the 429 kept", i, err, want)
		}
		if n, limited := srv.calls(), a.limits.model.Stats().RateLimited; n != 2+i || limited != 1+i {
			t.Errorf("call %d: %d requests and %d rate limits so far, want %d and %d", i, n, limited, 2+i, 1+i)
		}
	}
}

// Pi ends a stream cleanly, with nothing in it, for a model that stops at
// once. After silence that was taken for an answer: the call was sent a third
// time, unstreamed, with every retry again.
func TestEmptyStreamAfterSilenceIsFinal(t *testing.T) {
	srv := newScriptedServer(t, script("", "empty"))
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	for i, want := range []string{"stopped answering (nothing for 100ms, then: an empty answer)", "stopped answering (an empty answer)"} {
		_, err := a.summarizer(context.Background(), "p")
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "--concurrency 1") {
			t.Errorf("call %d: err = %v, want %q", i, err, want)
		}
		if n := srv.calls(); n != 2+i {
			t.Errorf("call %d: %d requests so far, want %d", i, n, 2+i)
		}
	}
}

// The same from a server that ignores stream:true: a JSON completion with no
// content, or headers whose body never comes, is no answer either.
func TestJSONWithoutOutputAfterSilenceIsFinal(t *testing.T) {
	for reply, want := range map[string]string{
		"json-empty": "stopped answering (nothing for 100ms, then: an empty answer)",
		"headers":    "stopped answering (nothing for 200ms)",
	} {
		t.Run(reply, func(t *testing.T) {
			srv := newScriptedServer(t, script("", reply))
			a, _ := localRun(t, srv, 100*time.Millisecond, 8)
			for i, want := range []string{want, "stopped answering ("} {
				_, err := a.summarizer(context.Background(), "p")
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("call %d: err = %v, want %q", i, err, want)
				}
				if n := srv.calls(); n != 2+i {
					t.Errorf("call %d: %d requests so far, want %d", i, n, 2+i)
				}
			}
		})
	}
}

func TestCompletionHasOutput(t *testing.T) {
	for body, want := range map[string]bool{
		`{"choices":[{"message":{"content":"x"}}]}`:                   true,
		`{"choices":[{"message":{"content":null,"reasoning":"x"}}]}`:  true,
		`{"choices":[{"message":{"content":"","tool_calls":[{}]}}]}`:  true,
		`{"choices":[{"message":{"content":null,"refusal":"no"}}]}`:   true,
		`{"choices":[{"message":{"content":" \n","tool_calls":[]}}]}`: false,
		`{"choices":[]}`:                  false,
		`{"error":{"message":"crashed"}}`: false,
		`{"choices":[{"message":{"con`:    false,
	} {
		if got := completionHasOutput([]byte(body)); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

// With no silence before it, an empty stream is asked again unstreamed.
func TestEmptyStreamAloneIsAskedUnstreamed(t *testing.T) {
	srv := newScriptedServer(t, script("empty", "json"))
	a, _ := localRun(t, srv, time.Second, 8)
	if out, err := a.summarizer(context.Background(), "p"); err != nil || out != "whole" {
		t.Errorf("got %q, %v", out, err)
	}
	if n := srv.calls(); n != 2 {
		t.Errorf("sent %d times, want 2", n)
	}
}

// A slow server that ignores stream:true is silent until its whole answer,
// which the stream reads as empty: it answered, and is asked unstreamed.
func TestSlowUnstreamedLocalServerStillCompletes(t *testing.T) {
	srv := newScriptedServer(t, script("json"))
	srv.delay = 300 * time.Millisecond // over one wait, under the doubled one
	a, _ := localRun(t, srv, 200*time.Millisecond, 8)
	if out, err := a.summarizer(context.Background(), "p"); err != nil || out != "whole" {
		t.Errorf("got %q, %v", out, err)
	}
}

// A 429 from before the server stopped is waiting its turn when another call
// gives up on it, and must not be sent.
func TestQueuedRateLimitIsDroppedOnceTheServerStops(t *testing.T) {
	a, _ := localRun(t, newScriptedServer(t, script("")), time.Second, 8)
	req := httptest.NewRequest(http.MethodPost, "/chat/completions", nil)
	limited := &openai.Error{StatusCode: http.StatusTooManyRequests, Request: req,
		Response: &http.Response{StatusCode: http.StatusTooManyRequests}}
	call := tries{}
	if err := a.localOutcome(context.Background(), &call, nil, false, limited); err != limited {
		t.Fatalf("an ordinary 429 became %v", err)
	}
	call.n++
	if err := a.refuseAdmitted(context.Background(), &call); err != nil {
		t.Fatalf("refused while the server answers: %v", err)
	}
	a.server.stopped.Store(true)
	if _, ok := errors.AsType[*serverStopped](a.refuseAdmitted(context.Background(), &call)); !ok {
		t.Error("the queued call was let through")
	}
}

// A model caught in line breaks never goes quiet, and held the run until the
// stream ceiling without a hint. A hosted one still does: its silence is
// measured from the last update of any kind.
func TestBlankDeltasAreStillSilence(t *testing.T) {
	srv := newScriptedServer(t, script("blank"))
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	_, err := a.summarizer(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "stopped answering (nothing for 200ms)") || !strings.Contains(err.Error(), "--concurrency 1") {
		t.Errorf("err = %v", err)
	}
	if n := srv.calls(); n != 2 {
		t.Errorf("sent %d times, want 2", n)
	}

	hosted, _ := localRun(t, srv, 100*time.Millisecond, 8)
	hosted.contextEndpoint = "https://api.example.com/v1"
	if _, err := hosted.summarizer(context.Background(), "p"); !errors.Is(err, errStillStreaming) {
		t.Errorf("hosted: err = %v, want the ceiling", err)
	}
}

// A hung call took the preamble of another hung call for streaming, and waited
// on behind it.
func TestPreambleDoesNotHoldSiblings(t *testing.T) {
	const wait = 500 * time.Millisecond
	srv := newScriptedServer(t, script("preamble"))
	a, _ := localRun(t, srv, wait, 8)
	began, first := time.Now(), make(chan time.Duration, 8)
	a.logf = func(s string) {
		if strings.HasPrefix(s, "retrying") {
			first <- time.Since(began)
		}
	}
	ctx := WithSiblingTracker(context.Background(), NewSiblingTracker())
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			// The second preamble comes in the middle of the first's wait.
			time.Sleep(time.Duration(i) * 300 * time.Millisecond)
			_, _ = a.summarizer(ctx, "p")
		})
	}
	wg.Wait()
	if got := <-first; got >= wait+200*time.Millisecond {
		t.Errorf("given up on after %s, want about %s", got, wait)
	}
}

// streamingSibling keeps a sibling of ctx's calls streaming until stop.
func streamingSibling(ctx context.Context) (_ context.Context, stop func()) {
	tr := NewSiblingTracker()
	id, done := tr.Enter(), make(chan struct{})
	tr.NoteDelta(id)
	go func() {
		defer tr.Leave(id)
		for {
			select {
			case <-time.After(5 * time.Millisecond):
				tr.NoteDelta(id)
			case <-done:
				return
			}
		}
	}()
	return WithSiblingTracker(ctx, tr), sync.OnceFunc(func() { close(done) })
}

// A call that never started while its siblings streamed was stopped at the
// ceiling as "still streaming": no retry, no hint.
func TestSilentBesideStreamingSiblingIsRetried(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	ctx, stop := streamingSibling(context.Background())
	defer stop()
	logf := a.logf
	a.logf = func(s string) {
		logf(s)
		if strings.HasPrefix(s, "retrying") {
			stop()
		}
	}
	_, err := a.summarizer(ctx, "p")
	if err == nil || !strings.Contains(err.Error(), "stopped answering (nothing for 200ms)") || !strings.Contains(err.Error(), "--concurrency 1") {
		t.Errorf("err = %v", err)
	}
	if n := srv.calls(); n != 2 || a.limits.model.Limit() != 1 {
		t.Errorf("sent %d times at limit %d, want 2 at 1", n, a.limits.model.Limit())
	}
}

// A server that takes one call at a time leaves the others silent while it
// streams: that is a queue, not a server that stopped.
func TestQueuedBehindStreamingSiblingIsNotSilence(t *testing.T) {
	srv := newScriptedServer(t, script("ok"))
	srv.delay = 350 * time.Millisecond // over three waits, under the ceiling
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	ctx, stop := streamingSibling(context.Background())
	defer stop()
	if out, err := a.summarizer(ctx, "p"); err != nil || out != "ok" {
		t.Errorf("got %q, %v", out, err)
	}
	if n := srv.calls(); n != 1 || a.limits.model.Limit() != 8 {
		t.Errorf("sent %d times at limit %d, want 1 at 8", n, a.limits.model.Limit())
	}
}

// A server whose process exits after going silent refuses the retry. That
// read as a wrong provider address, without the silence before it.
func TestLocalServerGoneAfterSilence(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	a, lines := localRun(t, srv, 100*time.Millisecond, 8)
	logf := a.logf
	a.logf = func(s string) {
		logf(s)
		if strings.HasPrefix(s, "retrying") {
			_ = srv.Listener.Close()
			srv.CloseClientConnections()
		}
	}
	for i, want := range []string{"stopped answering (nothing for 100ms, then: ", "stopped answering ("} {
		_, err := a.summarizer(context.Background(), "p")
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "refused") ||
			!strings.Contains(err.Error(), "--concurrency 1") || !unreachable(err) {
			t.Errorf("call %d: err = %v, want %q and the refusal kept", i, err, want)
		}
	}
	if n := strings.Count(strings.Join(*lines, "\n"), "retrying"); n != 1 {
		t.Errorf("%d retries, want 1", n)
	}
}

// Nothing listening from the start is a wrong address or a server not
// running, which the usual error says.
func TestLocalServerNeverThere(t *testing.T) {
	srv := newScriptedServer(t, script(""))
	srv.Close()
	a, _ := localRun(t, srv, 100*time.Millisecond, 8)
	if _, err := a.summarizer(context.Background(), "p"); err == nil || !strings.Contains(err.Error(), "cannot reach the model provider") {
		t.Errorf("err = %v", err)
	}
}

// A stream that started is a server that answers, and a hosted provider is
// not one machine: both keep every retry.
func TestOtherSilenceKeepsItsRetries(t *testing.T) {
	for _, tc := range []struct {
		name, reply, endpoint string
	}{
		{"stalled partway", "stall", ""},
		{"stalled while reasoning", "think", ""},
		{"stalled in a tool call", "tool", ""},
		{"hosted", "", "https://api.example.com/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newScriptedServer(t, script(tc.reply))
			a, _ := localRun(t, srv, 40*time.Millisecond, 8)
			if tc.endpoint != "" {
				a.contextEndpoint = tc.endpoint
			}
			_, err := a.summarizer(context.Background(), "p")
			if !errors.Is(err, errSilent) || strings.Contains(err.Error(), "stopped answering") {
				t.Errorf("err = %v", err)
			}
			if n := srv.calls(); n != 3 {
				t.Errorf("sent %d times, want 3", n)
			}
			if got := a.limits.model.Limit(); got != 8 {
				t.Errorf("limit %d, want 8", got)
			}
		})
	}
}

// The view reads "attempt 2 of N" from the call's state: N is 2 while the
// server stays silent, and model_call_retries' again once it sends something.
func TestSilentLocalRetryStatesItsAttempts(t *testing.T) {
	srv := newScriptedServer(t, script("", "stall", "ok"))
	a, _ := localRun(t, srv, 200*time.Millisecond, 8)
	var mu sync.Mutex
	var got []string
	a.callf = func(_ string, s CallState) {
		mu.Lock()
		got = append(got, fmt.Sprintf("%s %d/%d", s.State, s.Attempt, s.Attempts))
		mu.Unlock()
	}
	if _, err := a.FactCheck(WithAsked(WithPart(context.Background(), "claim c1"), 1), "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"waiting 1/3", "retrying 2/2", "waiting 2/2", "writing 2/3", "retrying 3/3", "waiting 3/3", "writing 3/3"}
	if !slices.Equal(got, want) {
		t.Errorf("states %q, want %q", got, want)
	}
}
