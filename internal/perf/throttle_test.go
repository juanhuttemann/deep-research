package perf

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	cap                             int64 // 0 is none
	inFlight, peak, limited, served atomic.Int64
	answers                         map[string]string
	usage                           map[string][2]int // input, output tokens
}

const (
	callOverhead  = 40 * time.Millisecond
	perOutputTok  = 50 * time.Microsecond
	retryAfterSec = "1"
)

func (p *fakeProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	who := roleOf(body)
	n := p.inFlight.Add(1)
	defer p.inFlight.Add(-1)
	for peak := p.peak.Load(); n > peak && !p.peak.CompareAndSwap(peak, n); peak = p.peak.Load() {
	}
	if p.cap > 0 && n > p.cap {
		p.limited.Add(1)
		w.Header().Set("Retry-After", retryAfterSec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"Too Many Requests","code":429}}`)
		return
	}
	u := p.usage[who]
	time.Sleep(callOverhead + time.Duration(u[1])*perOutputTok)
	p.served.Add(1)
	text, _ := json.Marshal(p.answers[who])
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%s},\"finish_reason\":\"stop\"}]}\n\n", text)
	fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n", u[0], u[1], u[0]+u[1])
	fmt.Fprint(w, "data: [DONE]\n\n")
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

func newFakeProvider(tb testing.TB, s *stubAssistant, cap int64) *fakeProvider {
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
		cap: cap,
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
	peak      int64
	wall      time.Duration
}

// runCapped runs the pipeline once against a provider capped at cap calls at
// once (0 for none), with the model limit (limited) or without it. A limited
// run keeps its learned limit in store (limit.Store), as runs do between
// them; the zero Store keeps none.
func runCapped(tb testing.TB, cap int64, limited bool, store limit.Store) outcome {
	tb.Helper()
	s := newStub(tb)
	prov := newFakeProvider(tb, s, cap)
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
	began := time.Now()
	res, err := ui.Run(context.Background(), ui.Options{
		Question:        "How do Go 1.23 range-over-func iterators work?",
		Assistant:       pa,
		DepthMode:       "standard",
		SourcesPerTopic: 5,
		Concurrency:     ui.DefaultConcurrency,
		Quiet:           true,
		NoColor:         true,
		OutDir:          tb.TempDir(),
		Stdout:          io.Discard,
		Stderr:          io.Discard,
	})
	o := outcome{err: err, decreases: int(pa.decreases.Load()), lowest: pa.lowest.Load(), limited: prov.limited.Load(), peak: prov.peak.Load(), wall: time.Since(began)}
	if err == nil && res.Report != nil {
		o.stages = res.Report.Stages
		if res.Report.Error != "" {
			o.err = fmt.Errorf("incomplete: %s", res.Report.Error)
		}
	}
	return o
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
	for _, c := range []struct {
		name string
		cap  int64
	}{{"no cap", 0}, {"cap 4", 4}, {"cap 2", 2}} {
		t.Run(c.name, func(t *testing.T) {
			store := limit.Store{Path: filepath.Join(t.TempDir(), limit.StoreFile)}
			now, before := runCapped(t, c.cap, true, store), runCapped(t, c.cap, false, limit.Store{})
			next := runCapped(t, c.cap, true, store)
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
			checkCapped(t, c.cap, now, next, before)
		})
	}
}

// checkUncapped: with no cap a run takes no 429 and its limit holds.
func checkUncapped(t *testing.T, now outcome) {
	t.Helper()
	fc := stage(now, "Fact-Check")
	if now.limited != 0 || fc.Retries != 0 || fc.LimitMin != fc.LimitMax {
		t.Errorf("with no cap: %d 429s, %d retries, limit %d..%d; want none and a steady limit",
			now.limited, fc.Retries, fc.LimitMin, fc.LimitMax)
	}
}

// checkCapped holds a capped case's runs to what the limit promises: the
// first under it (now), the next from the limit it saved, and the same run
// without a limit (before).
func checkCapped(t *testing.T, limitCap int64, now, next, before outcome) {
	t.Helper()
	// Lowered, and never below what the provider takes: a live run against
	// a provider that took 2 was cut to 1, and went one call at a time.
	if now.decreases == 0 || now.lowest < limitCap {
		t.Errorf("%d decreases to a lowest limit of %d against a provider taking %d: want at least one, never below it",
			now.decreases, now.lowest, limitCap)
	}
	if f := failedChecks(now); f != 0 {
		t.Errorf("%d fact-check parts failed under the limit", f)
	}
	// The first run's opening burst is the same with or without a
	// limit: the parts go at once, at 8. What a limit saves is the
	// bursts after it, and the next run's, which starts at the
	// limit the first one learned.
	if now.limited > before.limited {
		t.Errorf("429s: %d under the limit, %d without: want no more", now.limited, before.limited)
	}
	if next.err != nil || next.limited >= now.limited || failedChecks(next) != 0 {
		t.Errorf("next run: %d 429s (first: %d), %d failed parts, err %v; want fewer 429s and none failed",
			next.limited, now.limited, failedChecks(next), next.err)
	}
	if wasted(now) > wasted(before) {
		t.Errorf("wasted tokens: %d under the limit, %d without: want no more", wasted(now), wasted(before))
	}
}

func report(t *testing.T, arm string, o outcome) {
	t.Helper()
	t.Logf("%-8s wall %6s  429s %3d  peak in flight %d  limit decreases %d  lowest %d  failed fact-check parts %d  wasted tokens %d  err %v",
		arm, o.wall.Round(10*time.Millisecond), o.limited, o.peak, o.decreases, o.lowest, failedChecks(o), wasted(o), o.err)
	for _, s := range o.stages {
		if s.ModelCalls == 0 {
			continue
		}
		t.Logf("%-8s   %-10s wall %6dms  calls %2d  attempts %2d  429s %2d  queued %6dms  in %6d  out %5d  wasted %d  limit %d..%d",
			arm, s.Name, s.WallMS, s.ModelCalls, s.Attempts, s.RateLimited, s.QueuedMS,
			s.InputTokens, s.OutputTokens, s.WastedTokens, s.LimitMin, s.LimitMax)
	}
}
