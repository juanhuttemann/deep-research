package perf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// The rate-limit benchmark runs the captured run's pipeline with its model
// phases (the analysis, the fact-check's parts, the report) sent to a fake
// provider through the real assistant, so each call takes the real path:
// admission under the model limit, the attempt's timers, retries and 429s.
// The plan and the research stay the stub's: they search, and what is
// measured is the model limit.
//
// The provider takes a fixed overhead plus a cost per output token for each
// call, the shape a study of black-box LLM APIs found (Yuan et al., arXiv
// 2604.06970), and answers 429 with a Retry-After to any call arriving while
// cap are already in flight. Each case runs twice: as runs go now, under the
// model limit, and as they went before it, with no limit started (a 429 is
// then one of the call's retries, which wait out its Retry-After and rejoin
// the burst).

// role is the marker each agent's instructions carry here, which the fake
// provider answers by.
const role = "ROLE:"

// fakeProvider answers the agents a run's model phases call.
type fakeProvider struct {
	cap                    int64 // 0 is none
	inFlight, peak, served atomic.Int64
	// wave, when set, is the run's opening wave: the fact-check requests
	// that go out at once before any 429 can come back. Each is held, its
	// answer or its refusal, until all of them have arrived (or waveWait
	// passes, and short says the wave never filled), so no request
	// admitted after a cut can arrive among them, and none ends before the
	// last decides: the first wave fact-check arrivals are the wave, and
	// exactly cap of them are taken.
	wave     int64
	waveWait time.Duration
	waveIn   chan struct{}
	waveOnce sync.Once
	short    atomic.Bool
	// released counts the requests let past the wave's hold; decided those
	// past the point where the wave's last request opens it.
	released, decided atomic.Int64
	checks            atomic.Int64
	// truncateSweep cuts every contradiction-sweep answer off at the
	// output limit (finish_reason "length"): billed, failed, not retried.
	// sweeps counts them.
	truncateSweep bool
	sweeps        atomic.Int64
	// gate, when set, holds every request the provider takes until it is
	// closed (a test's synchronization; set under mu).
	gate chan struct{}
	// refused holds each refused request's fact-check number (its place
	// among the fact-check arrivals), 0 for another agent's.
	mu      sync.Mutex
	refused []int64
	answers map[string]string
	usage   map[string][2]int // input, output tokens
}

const (
	callOverhead  = 40 * time.Millisecond
	perOutputTok  = 50 * time.Microsecond
	retryAfterSec = "1"
	// sweepMarker opens the contradiction sweep's prompt (ui's
	// contradictionSweepPrefix).
	sweepMarker = "Cross-source contradiction check."
	// fixtureParts is the captured run's fact-check parts, all sent at
	// once under the model ceiling (8): the opening wave.
	fixtureParts = 7
)

func (p *fakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	who := roleOf(body)
	check, refuse, gate := p.admit(who)
	defer p.inFlight.Add(-1)
	// The wave's last request lets the others go once it has decided, and
	// every earlier one decided before it took its number (admit): released
	// sooner, a held refusal could end and leave a later one room to be
	// taken.
	if p.wave > 0 && check == p.wave {
		p.waveOnce.Do(func() { close(p.waveIn) })
	}
	p.decided.Add(1)
	p.holdForWave(check)
	p.released.Add(1)
	if refuse {
		w.Header().Set("Retry-After", retryAfterSec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"Too Many Requests","code":429}}`)
		return
	}
	if gate != nil {
		<-gate
	}
	u := p.usage[who]
	time.Sleep(callOverhead + time.Duration(u[1])*perOutputTok)
	p.served.Add(1)
	text, _ := json.Marshal(p.answers[who])
	finish := "stop"
	if p.truncateSweep && bytes.Contains(body, []byte(sweepMarker)) {
		p.sweeps.Add(1)
		finish = "length"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%s},\"finish_reason\":%q}]}\n\n", text, finish)
	fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n", u[0], u[1], u[0]+u[1])
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// admit numbers a fact-check request (0 for another agent's), counts it in
// flight and decides whether the provider takes it, all at once: numbered
// apart from its decision, a request could take the wave's last number and
// release the wave before an earlier one had decided.
func (p *fakeProvider) admit(who string) (check int64, refuse bool, gate chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if who == "fact_checker" {
		check = p.checks.Add(1)
	}
	n := p.inFlight.Add(1)
	p.peak.Store(max(p.peak.Load(), n))
	refuse = p.cap > 0 && n > p.cap
	if refuse {
		p.refused = append(p.refused, check)
		return check, true, nil
	}
	return check, false, p.gate
}

// holdForWave keeps a request of the opening wave, taken or refused, from
// ending before the whole wave has arrived.
func (p *fakeProvider) holdForWave(check int64) {
	if p.wave == 0 || check == 0 || check > p.wave {
		return
	}
	select {
	case <-p.waveIn:
	case <-time.After(p.waveWait):
		p.short.Store(true)
	}
}

// roleOf is the agent a request is from, by the marker in its instructions.
func roleOf(body []byte) string {
	s := string(body)
	i := strings.Index(s, role)
	if i < 0 {
		return ""
	}
	s = s[i+len(role):]
	end := strings.IndexAny(s, "\"\\ ")
	if end < 0 {
		return s
	}
	return s[:end]
}

func newFakeProvider(tb testing.TB, s *stubAssistant, cap, wave int64) *fakeProvider {
	tb.Helper()
	analysis, err := json.Marshal(s.analysis)
	if err != nil {
		tb.Fatal(err)
	}
	check, err := json.Marshal(s.check)
	if err != nil {
		tb.Fatal(err)
	}
	return &fakeProvider{
		cap: cap, wave: wave, waveWait: 10 * time.Second, waveIn: make(chan struct{}),
		answers: map[string]string{
			"analyzer": string(analysis), "fact_checker": string(check), "summarizer": s.summary.Report,
		},
		// The captured run's sizes, roughly: what each call is billed.
		usage: map[string][2]int{
			"analyzer": {20000, 4000}, "fact_checker": {3000, 600}, "summarizer": {12000, 2000},
		},
	}
}

// providerAssistant is the stub with its model phases answered by a real
// assistant on the fake provider.
type providerAssistant struct {
	*stubAssistant
	real      agent.Assistant
	decreases atomic.Int64
	// lowest is the lowest model limit a decrease reached, 0 for none.
	lowest atomic.Int64
}

func (p *providerAssistant) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	return p.real.Analyze(ctx, prompt)
}

func (p *providerAssistant) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	return p.real.FactCheck(ctx, claims)
}

func (p *providerAssistant) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	return p.real.Summarize(ctx, prompt)
}

func (p *providerAssistant) TokensUsed() int { return p.real.TokensUsed() }

func (p *providerAssistant) SetProgress(logf func(string)) {
	p.stubAssistant.SetProgress(logf)
	p.real.SetProgress(logf)
}

// outcome is one run of a case.
type outcome struct {
	err       error
	stages    []agent.StageStats
	decreases int
	lowest    int64
	limited   int64
	// late are the 429s after the fact-check's opening wave: to a later
	// fact-check request or to another agent's.
	late int64
	// opening are the 429s to the opening wave.
	opening int64
	// checkFailed says a fact-check part ended without an answer (the
	// phase's error or a part's failed call), leaving its claims
	// unverified; callFailed says a part's call failed, phaseError that the
	// phase reported an error.
	callFailed, phaseError bool
	// leaving its claims unverified.
	checkFailed bool
	peak        int64
	wall        time.Duration
}

// runCapped runs the pipeline once against a provider capped at cap calls at
// once (0 for none), with the model limit (limited) or without it. A limited
// run keeps its learned limit in store (limit.Store), as runs do between
// them; the zero Store keeps none.
// wave is the opening wave the provider holds its refusals for (0 for
// none: a run that starts below it sends no such wave).
// tweaks change the provider before the run.
func runCapped(tb testing.TB, cap int64, limited bool, store limit.Store, wave int64, tweaks ...func(*fakeProvider)) outcome {
	tb.Helper()
	s := newStub(tb)
	prov := newFakeProvider(tb, s, cap, wave)
	for _, f := range tweaks {
		f(prov)
	}
	srv := httptest.NewServer(prov)
	defer srv.Close()
	a, err := agent.New(agent.Config{
		// Each run's server has a port of its own: under a harness name the
		// saved limit is keyed by it and the model, as the Pi bridge's is.
		OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "fake", Harness: "bench",
		ModelCallTimeout: 10 * time.Second, ModelCallRetries: 2,
		AnalyzerInstructions: role + "analyzer", FactCheckerInstructions: role + "fact_checker",
		SummarizerInstructions: role + "summarizer", FollowUpInstructions: role + "follow_up",
	})
	if err != nil {
		tb.Fatal(err)
	}
	pa := &providerAssistant{stubAssistant: s, real: a}
	// runResearch sets both before any call; a quiet run's Driver sets
	// neither.
	a.SetProgress(func(string) {})
	a.(interface{ SetThrottle(func(agent.Throttle)) }).SetThrottle(func(t agent.Throttle) {
		if t.Reason == limit.ReasonRateLimited {
			pa.decreases.Add(1)
			for lo := pa.lowest.Load(); lo == 0 || int64(t.To) < lo; lo = pa.lowest.Load() {
				if pa.lowest.CompareAndSwap(lo, int64(t.To)) {
					break
				}
			}
		}
	})
	if limited {
		// As cli.throttle starts it at the default concurrency.
		top := ui.ModelCeiling(ui.DefaultConcurrency)
		th := a.(interface {
			Throttle(agent.Throttling)
			CloseLimits()
		})
		th.Throttle(agent.Throttling{ModelCeiling: top, ModelTop: top, Store: store, NoSearch: true})
		defer th.CloseLimits()
	}
	events := &lockedBuffer{}
	began := time.Now()
	res, err := ui.Run(context.Background(), ui.Options{
		Question:        "How do Go 1.23 range-over-func iterators work?",
		Assistant:       pa,
		DepthMode:       "standard",
		SourcesPerTopic: 5,
		Concurrency:     ui.DefaultConcurrency,
		Quiet:           true,
		// The events say when a fact-check part failed, whatever failed
		// it: counting attempts that were not 429s as answered took a
		// billed answer that came back unusable for a checked part.
		JSONL:   true,
		NoColor: true,
		OutDir:  tb.TempDir(),
		Stdout:  events,
		Stderr:  io.Discard,
	})
	o := outcome{err: err, decreases: int(pa.decreases.Load()), lowest: pa.lowest.Load(), peak: prov.peak.Load(), wall: time.Since(began)}
	if err == nil && res.Report != nil {
		o.stages = res.Report.Stages
		if res.Report.Error != "" {
			o.err = fmt.Errorf("incomplete: %s", res.Report.Error)
		}
	}
	// Every handler has returned once Close does: none appends after, and
	// the total and the late count are read from the same records.
	srv.Close()
	prov.mu.Lock()
	o.limited = int64(len(prov.refused))
	o.late = lateRefusals(prov.refused, wave)
	o.opening = o.limited - o.late
	o.callFailed, o.phaseError = factCheckFailures(tb, events.String())
	o.checkFailed = o.callFailed || o.phaseError
	prov.mu.Unlock()
	if err := waveErr(prov); err != nil && o.err == nil {
		o.err = err
	}
	return o
}

// waveErr fails a run whose opening wave never filled: its late count could
// not be trusted.
func waveErr(p *fakeProvider) error {
	if p.short.Load() {
		return fmt.Errorf("the opening wave never reached %d fact-check requests", p.wave)
	}
	return nil
}

// lockedBuffer is the run's event stream: the sink may write from more than
// one goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// factCheckFailures reads the run's events for a Fact-Check part that
// ended without an answer: a part's failed call (all a failed contradiction
// sweep leaves), and the phase's error.
func factCheckFailures(tb testing.TB, stream string) (callFailed, phaseError bool) {
	tb.Helper()
	for line := range strings.Lines(stream) {
		var e struct {
			Type, Phase string
			Call        *struct{ State string }
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			tb.Fatalf("event %q: %v", line, err)
		}
		if e.Phase != "Fact-Check" {
			continue
		}
		phaseError = phaseError || e.Type == string(ui.Error)
		callFailed = callFailed || (e.Type == string(ui.Call) && e.Call != nil && e.Call.State == agent.CallFailed)
	}
	return callFailed, phaseError
}

// lateRefusals counts the refusals outside the opening wave: a fact-check
// request after its first wave, or another agent's (0).
func lateRefusals(refused []int64, wave int64) (n int64) {
	for _, at := range refused {
		if at == 0 || at > wave {
			n++
		}
	}
	return n
}

// newWaveProvider is a fake provider with a wave of 7 at cap 2, for the
// tests of the opening-wave hold, and its server, closed (its held handlers
// released first) when the test ends, failed or not.
func newWaveProvider(t *testing.T, waveWait time.Duration) (*fakeProvider, *httptest.Server) {
	t.Helper()
	p := &fakeProvider{cap: 2, wave: 7, waveWait: waveWait, waveIn: make(chan struct{}),
		answers: map[string]string{"fact_checker": "{}"}, usage: map[string][2]int{"fact_checker": {1, 1}}}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return p, srv
}

// setGate holds every request p takes from now until the test calls the
// returned func, or ends: a failed assertion leaves no handler blocked.
func setGate(t *testing.T, p *fakeProvider) (open func()) {
	gate := make(chan struct{})
	var once sync.Once
	open = func() { once.Do(func() { close(gate) }) }
	p.mu.Lock()
	p.gate = gate
	p.mu.Unlock()
	t.Cleanup(open) // runs before the server's Close, registered earlier
	return open
}

// post sends n fact-check requests and returns their wait; done counts the
// answers received.
// When the test ends, failed or not, they are cancelled and waited for: no
// request outlives it.
func post(t *testing.T, srv *httptest.Server, n int, done *atomic.Int64) *sync.WaitGroup {
	// Longer than any wave's hold here, short enough that a hold that never
	// ends fails the test instead of hanging it.
	client := &http.Client{Timeout: 20 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() }) // before the gate opens and the server closes
	for range n {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"m":"`+role+`fact_checker"}`))
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				if ctx.Err() == nil {
					t.Error(err)
				}
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			done.Add(1)
		})
	}
	return &wg
}

// A first run whose opening wave fell short, 5 fact-check requests where 7
// were due, then 2 retries: numbered by arrival, the retries take numbers 6
// and 7, inside the wave, and the late count cannot see them. Nothing of
// the short wave comes back before the wave's hold runs out, so a retry can
// only come after it, and the provider says the wave never filled: the run
// fails (waveErr) whatever the late count says. The 2 taken requests are
// held at a gate, so the 5 refusals are exactly 3 to 7.
func TestShortOpeningWaveIsCaught(t *testing.T) {
	p, srv := newWaveProvider(t, 50*time.Millisecond)
	open := setGate(t, p)
	var done atomic.Int64
	first := post(t, srv, 5, &done) // 1 and 2 taken and held, 3 to 5 refused
	waitRefused(t, p, 3)
	waitFor(t, "the short wave's hold to run out", p.short.Load)
	retries := post(t, srv, 2, &done) // 1 and 2 still running: refused
	waitRefused(t, p, 5)
	open()
	first.Wait()
	retries.Wait()
	if want := []int64{3, 4, 5, 6, 7}; !slices.Equal(sorted(p.refused), want) {
		t.Fatalf("refusals %v, want %v", p.refused, want)
	}
	if late := lateRefusals(p.refused, p.wave); late != 0 {
		t.Fatalf("late = %d: the retries no longer take the wave's numbers, so the case is not exercised", late)
	}
	if waveErr(p) == nil {
		t.Fatal("a wave of 5 where 7 were due, its retries numbered inside it, was not caught: the run would pass")
	}
}

// A full wave: nothing comes back, taken or refused, until the 7th request
// has been admitted and decided, so no request sent after a 429 can arrive
// among the wave. The wave's hold is long here: an answer before the 7th
// would be the hold failing, not running out.
func TestFullWaveIsHeldUntilItsLastIsDecided(t *testing.T) {
	p, srv := newWaveProvider(t, 10*time.Second)
	var done atomic.Int64
	six := post(t, srv, 6, &done)
	waitRefused(t, p, 4)
	// Every one of the 6 is past the point where the wave's last request
	// opens the hold: had one of them opened it, it is open now.
	waitFor(t, "the 6 requests to pass the wave's opening point", func() bool { return p.decided.Load() == 6 })
	select {
	case <-p.waveIn:
		t.Fatal("the wave's hold opened before its 7th request")
	default:
	}
	// Counted where the hold ends, in the handlers: an answer on its way
	// to a client that has not read it yet still counts.
	if n := p.released.Load(); n != 0 {
		t.Fatalf("%d requests released before the wave's 7th", n)
	}
	last := post(t, srv, 1, &done)
	six.Wait()
	last.Wait()
	if want := []int64{3, 4, 5, 6, 7}; !slices.Equal(sorted(p.refused), want) {
		t.Fatalf("refusals %v, want %v: 2 of the wave taken, the rest refused", p.refused, want)
	}
	if p.short.Load() || lateRefusals(p.refused, p.wave) != 0 {
		t.Fatalf("a full wave read as short (%v) or with late refusals", p.short.Load())
	}
}

// waitFor waits for cond, at most 5 seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 5s for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// waitRefused waits until the provider has refused n requests in all.
func waitRefused(t *testing.T, p *fakeProvider, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		got := len(p.refused)
		p.mu.Unlock()
		if got == n {
			return
		}
		if got > n || time.Now().After(deadline) {
			t.Fatalf("%d requests refused, want %d", got, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// A contradiction sweep cut off at the output limit is billed and fails its
// part without a retry, and as a sweep it leaves no error for the phase:
// only its call's failed event. Counted from attempts, a reference run that
// lost its sweep this way passed as clean. Run through the real assistant
// and Driver; the reference's own check must reject it on that event alone.
func TestTruncatedSweepFailsTheRun(t *testing.T) {
	var prov *fakeProvider
	o := runCapped(t, 0, true, limit.Store{}, 0, func(p *fakeProvider) { p.truncateSweep, prov = true, p })
	if prov.sweeps.Load() == 0 {
		t.Fatal("the fixture's fact-check sent no contradiction sweep: the case is not exercised")
	}
	fc := stage(o, "Fact-Check")
	if fc.Retries != 0 || failedChecks(o) != 0 || o.phaseError || o.err != nil {
		t.Fatalf("retries %d, parts failed by attempts %d, phase error %v, err %v: the case no longer rests on the call event alone",
			fc.Retries, failedChecks(o), o.phaseError, o.err)
	}
	if !o.callFailed {
		t.Fatal("the sweep's failed call is not in the events")
	}
	var r recorder
	checkUncapped(&r, o)
	if len(r.errs) == 0 {
		t.Fatal("the uncapped check passed a run whose sweep was cut off")
	}
	// The control: the same run with the failed call cleared passes, so
	// that call is what rejected it.
	clean := o
	clean.callFailed, clean.checkFailed = false, false
	var c recorder
	checkUncapped(&c, clean)
	if len(c.errs) != 0 {
		t.Fatalf("the run with its failed call cleared is still rejected, so the call is not what rejects it: %v", c.errs)
	}
}

func sorted(s []int64) []int64 { return slices.Sorted(slices.Values(s)) }

// The benchmark's failed-part check reads the run's events: a part's failed
// call (a contradiction sweep's leaves no phase error) and the phase's error
// both count; done calls and other phases' errors do not.
func TestFactCheckFailedReadsTheEvents(t *testing.T) {
	for _, c := range []struct {
		name, line string
		want       bool
	}{
		{"done call", `{"type":"call","phase":"Fact-Check","call":{"state":"done"}}`, false},
		{"failed call", `{"type":"call","phase":"Fact-Check","call":{"state":"failed"}}`, true},
		{"phase error", `{"type":"error","phase":"Fact-Check","detail":"x"}`, true},
		{"another phase", `{"type":"error","phase":"Summarize","detail":"x"}`, false},
	} {
		call, phase := factCheckFailures(t, c.line+"\n")
		if got := call || phase; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLateRefusalsCountsWhatFollowsTheWave(t *testing.T) {
	// 5 of the wave of 7 refused, then fact-check requests 8 and 9 and an
	// analysis request (0).
	if got := lateRefusals([]int64{3, 4, 5, 6, 7, 8, 9, 0}, 7); got != 3 {
		t.Fatalf("late = %d, want 3", got)
	}
}

func stage(o outcome, name string) agent.StageStats {
	for _, s := range o.stages {
		if s.Name == name {
			return s
		}
	}
	return agent.StageStats{Name: name}
}

func wasted(o outcome) (n int64) {
	for _, s := range o.stages {
		n += s.WastedTokens
	}
	return n
}

// failedChecks are the fact-check parts that ended without an answer: their
// attempts ran out. The run still finishes, its claims unchecked.
func failedChecks(o outcome) int {
	fc := stage(o, "Fact-Check")
	return fc.ModelCalls - int(okCalls(fc))
}

// okCalls is a stage's calls that were answered: every attempt that was not
// a 429 here is answered, and each call is answered once at most.
func okCalls(s agent.StageStats) int64 { return int64(s.Attempts - s.RateLimited) }

// TestRateLimitBenchmark is the hermetic benchmark of the model limit (make
// perf). It asserts counts, never times; the times are logged for the
// write-up (docs/evaluation.md).
func TestRateLimitBenchmark(t *testing.T) {
	if os.Getenv("DRSH_PERF") == "" {
		t.Skip("the rate-limit benchmark takes about a minute: make perf")
	}
	// The same run with no cap: what a capped run's waste is held to. The
	// baseline under a cap gives fact-check parts up, and an answer never
	// given is never thrown away, so it reads as wasting less for doing
	// less.
	free := runCapped(t, 0, true, limit.Store{}, 0)
	// A first run, with or without the limit, sends the fact-check's parts
	// at once; the next run starts at the limit the first saved, below it.
	wave := int64(min(fixtureParts, ui.ModelCeiling(ui.DefaultConcurrency)))
	// The reference must be the whole run done cleanly: one that lost or
	// retried a part would waste less for doing less, and hide a capped
	// run's waste.
	checkUncapped(t, free)
	for _, c := range []struct {
		name string
		cap  int64
	}{{"no cap", 0}, {"cap 4", 4}, {"cap 2", 2}} {
		t.Run(c.name, func(t *testing.T) {
			store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
			now, before := runCapped(t, c.cap, true, store, wave), runCapped(t, c.cap, false, limit.Store{}, wave)
			next := runCapped(t, c.cap, true, store, 0)
			report(t, "limited", now)
			report(t, "next run", next)
			report(t, "baseline", before)
			if now.err != nil {
				t.Fatalf("the run under the limit did not finish: %v", now.err)
			}
			if c.cap == 0 {
				checkUncapped(t, now)
				return
			}
			checkCapped(t, c.cap, now, next, before, free)
		})
	}
}

// checkUncapped: with no cap a run takes no 429 and its limit holds.
func checkUncapped(t reporter, now outcome) {
	t.Helper()
	fc := stage(now, "Fact-Check")
	if now.err != nil || now.limited != 0 || fc.Retries != 0 || fc.LimitMin != fc.LimitMax {
		t.Errorf("with no cap: err %v, %d 429s, %d retries, limit %d..%d; want none and a steady limit",
			now.err, now.limited, fc.Retries, fc.LimitMin, fc.LimitMax)
	}
	for _, st := range now.stages {
		if st.Retries != 0 || st.RateLimited != 0 {
			t.Errorf("with no cap: %s took %d retries and %d 429s; want none in any stage", st.Name, st.Retries, st.RateLimited)
		}
	}
	if fc.ModelCalls != fixtureParts || now.checkFailed {
		t.Errorf("with no cap: %d fact-check calls, a part failed: %v; want all %d answered", fc.ModelCalls, now.checkFailed, fixtureParts)
	}
}

// reporter is what the checks report through: a test, or a recorder that
// shows a check rejects a run.
type reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// recorder is a reporter that keeps what was reported.
type recorder struct{ errs []string }

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

// checkCapped holds a capped case's runs to what the limit promises: the
// first under it (now), the next from the limit it saved, the same run
// without a limit (before), and with a limit and no cap (free).
func checkCapped(t *testing.T, limitCap int64, now, next, before, free outcome) {
	t.Helper()
	checkOpeningWave(t, limitCap, now, before)
	checkFirstRun(t, limitCap, now, before)
	checkNextRun(t, now, next)
	if wasted(now) > wasted(free) {
		t.Errorf("wasted tokens: %d under the cap, %d with no cap: want no more", wasted(now), wasted(free))
	}
}

// checkOpeningWave: the fixture holds the opening wave until it is all in,
// so the provider takes cap of it and refuses the rest, with the limit or
// without.
func checkOpeningWave(t *testing.T, limitCap int64, now, before outcome) {
	t.Helper()
	if before.err != nil {
		t.Errorf("the run without a limit: %v", before.err)
	}
	for _, o := range []outcome{now, before} {
		if want := max(0, int64(fixtureParts)-limitCap); o.opening != want {
			t.Errorf("opening wave: %d 429s, want %d (%d parts, cap %d)", o.opening, want, fixtureParts, limitCap)
		}
	}
	if fc := stage(now, "Fact-Check"); fc.ModelCalls != fixtureParts {
		t.Errorf("the fixture's fact-check made %d calls, want %d (fixtureParts)", fc.ModelCalls, fixtureParts)
	}
}

// checkFirstRun holds the first run under the limit to what it promises.
func checkFirstRun(t *testing.T, limitCap int64, now, before outcome) {
	t.Helper()
	// Lowered, and never below what the provider takes: a live run against
	// a provider that took 2 was cut to 1, and went one call at a time.
	if now.decreases == 0 || now.lowest < limitCap {
		t.Errorf("%d decreases to a lowest limit of %d against a provider taking %d: want at least one, never below it",
			now.decreases, now.lowest, limitCap)
	}
	if f := failedChecks(now); f != 0 || now.checkFailed {
		t.Errorf("%d fact-check parts out of attempts under the limit, a part failed: %v", f, now.checkFailed)
	}
	// The first run's opening wave is the same with or without a limit:
	// the parts go at once, at the ceiling, and all but what the provider
	// takes are refused. The limit learns from those refusals; after them
	// it may probe one step up once calls admitted since go through, and
	// take one 429 for it. What it saves is the bursts after the first,
	// and the next run's.
	if now.late > 1 || now.limited > before.limited {
		t.Errorf("429s: %d under the limit, %d after its opening wave, %d without: want one probe at most after the opening wave",
			now.limited, now.late, before.limited)
	}
}

// checkNextRun: the next run starts at the limit the first one saved, and
// takes at most its probe's 429.
func checkNextRun(t *testing.T, now, next outcome) {
	t.Helper()
	if got := firstLimit(next); got != now.lowest {
		t.Errorf("next run started at %d, want the %d the first run saved", got, now.lowest)
	}
	if next.err != nil || next.limited > 1 || failedChecks(next) != 0 || next.checkFailed {
		t.Errorf("next run: %d 429s, %d failed parts, err %v; want one 429 at most and none failed",
			next.limited, failedChecks(next), next.err)
	}
}

// firstLimit is the model limit the run's first model stage ran under (the
// plan and the research here are stubbed: they call no model).
func firstLimit(o outcome) int64 {
	for _, s := range o.stages {
		if s.LimitMax > 0 {
			return int64(s.LimitMin)
		}
	}
	return 0
}

func report(t *testing.T, arm string, o outcome) {
	t.Helper()
	t.Logf("%-8s wall %6s  429s %3d (late %d)  peak in flight %d  limit decreases %d  lowest %d  failed fact-check parts %d (a part failed: %v)  wasted tokens %d  err %v",
		arm, o.wall.Round(10*time.Millisecond), o.limited, o.late, o.peak, o.decreases, o.lowest, failedChecks(o), o.checkFailed, wasted(o), o.err)
	for _, s := range o.stages {
		if s.ModelCalls == 0 {
			continue
		}
		t.Logf("%-8s   %-10s wall %6dms  calls %2d  attempts %2d  429s %2d  queued %6dms  in %6d  out %5d  wasted %d  limit %d..%d",
			arm, s.Name, s.WallMS, s.ModelCalls, s.Attempts, s.RateLimited, s.QueuedMS,
			s.InputTokens, s.OutputTokens, s.WastedTokens, s.LimitMin, s.LimitMax)
	}
}
