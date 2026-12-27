package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// runAt is runCLI with concurrency configured at ceiling.
func runAt(t *testing.T, dir string, ceiling int, args ...string) (string, error) {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: ceiling,
		Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(stub{}), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func planAt(t *testing.T, path string) *ui.Plan {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var p ui.Plan
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// The configured concurrency is a ceiling a run, or an agent driving one,
// may only stay under: a flag above it is refused before any call, with
// what to change to allow more; one under it goes on the plan, so a run of
// that plan keeps it; 0 is the configured value, as scripts that pass it
// expect.
func TestConcurrencyFlagIsHeldUnderTheConfiguredCeiling(t *testing.T) {
	dir := t.TempDir()
	_, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency", "3", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "at most 2, the configured concurrency") ||
		!strings.Contains(err.Error(), "DEEP_RESEARCH_CONCURRENCY") {
		t.Fatalf("--concurrency 3 at ceiling 2: %v", err)
	}
	plan := filepath.Join(dir, "plan.json")
	if _, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency", "1", "-o", plan, "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if p := planAt(t, plan); p.Concurrency != 1 {
		t.Errorf("plan concurrency = %d, want the flag's 1", p.Concurrency)
	}
	if _, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency=0", "-o", plan, "--reports", dir); err != nil {
		t.Errorf("--concurrency=0 was refused: %v", err)
	}
	if _, err := runAt(t, dir, 6, "-p", "q", "--plan-only", "--concurrency", "6", "--reports", dir); err != nil {
		t.Errorf("--concurrency 6 at ceiling 6: %v", err)
	}
}

// A plan is input like a flag: one asking for more than the configured
// concurrency is refused, unless a flag under the ceiling replaces it.
func TestPlanConcurrencyAboveTheCeilingIsRefused(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan.json")
	if _, err := runAt(t, dir, 6, "-p", "q", "--plan-only", "--concurrency", "5", "-o", plan, "--reports", dir); err != nil {
		t.Fatal(err)
	}
	_, err := runAt(t, dir, 3, "--plan", plan, "--silent", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "the plan's concurrency 5") {
		t.Fatalf("a plan at 5 under ceiling 3: %v", err)
	}
	if _, err := runAt(t, dir, 3, "--plan", plan, "--concurrency", "2", "--silent", "--reports", dir); err != nil {
		t.Errorf("a flag under the ceiling did not replace the plan's: %v", err)
	}
}

// A replay runs its sub-agents one at a time to see the same evidence twice;
// a concurrency given with it would say otherwise, so it is refused.
func TestConcurrencyIsRefusedWithReplay(t *testing.T) {
	dir := t.TempDir()
	_, err := runAt(t, dir, 3, "--replay", filepath.Join(dir, "x.trace.json"), "--concurrency", "2", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "concurrency") {
		t.Errorf("--concurrency with --replay: %v", err)
	}
}

// The serve page and the terminal's /concurrency take the setting through
// the configured settings: at the defaults a config's 6 was refused and its
// 2 not held.
func TestServeAndSessionHoldConcurrencyToTheConfig(t *testing.T) {
	for _, c := range []struct {
		ceiling int
		value   string
		ok      bool
	}{{2, "2", true}, {2, "3", false}, {6, "6", true}, {6, "7", false}, {6, "0", false}} {
		cfg := config.Config{Concurrency: c.ceiling}
		args, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"concurrency": c.value}}, "reports", cfg)
		if ok := err == nil; ok != c.ok {
			t.Errorf("serve, ceiling %d, %s: err %v", c.ceiling, c.value, err)
		}
		if c.ok && !strings.Contains(strings.Join(args, " "), "--concurrency="+c.value) {
			t.Errorf("serve, ceiling %d, %s: args %q", c.ceiling, c.value, args)
		}
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		if ok := setSetting(cmd, cfg, "concurrency", c.value) == nil; ok != c.ok {
			t.Errorf("/concurrency, ceiling %d, %s: took it = %v", c.ceiling, c.value, ok)
		}
	}
}

// Typing /concurrency above the ceiling on the start screen, or sending an
// out-of-range count from the serve page, explains the ceiling or numeric
// bounds instead of reporting "not one of its choices".
func TestStartScreenAndServeExplainCountSettingErrors(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"/concurrency 5", "error: concurrency: 5 exceeds the configured ceiling of 3 (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)"},
		{"/concurrency 0", "error: concurrency: must be between 1 and 3"},
		{"/concurrency auto", `error: concurrency: "auto" is not a whole number`},
		{"/topics 9", fmt.Sprintf("error: sub-topics: must be between 0 and %d", ui.MaxSubTopics)},
		{"/sources -1", "error: pages per topic: must be at least 0"},
		{"/words 7000", "error: words: must be between 0 and 6000"},
	} {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		s := &session{cmd: cmd, home: true}
		s.chooseSetting(tc.line)
		if s.note != tc.want {
			t.Errorf("chooseSetting(%q) note = %q, want %q", tc.line, s.note, tc.want)
		}
	}
	_, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"concurrency": "5"}}, "reports", config.Config{})
	want := "concurrency: 5 exceeds the configured ceiling of 3 (raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more)"
	if err == nil || err.Error() != want {
		t.Errorf("webArgs concurrency 5 = %v, want %q", err, want)
	}
}

// The setting's default (ui.DefaultConcurrency) is what the config gives a
// run with nothing set: apart, the start screen and the page showed the
// configured value as a change from a default it was not.
func TestConfigDefaultConcurrencyIsTheSettingsDefault(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "")
	os.Unsetenv("DEEP_RESEARCH_CONCURRENCY")
	t.Chdir(t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Concurrency != ui.DefaultConcurrency {
		t.Errorf("config default %d, setting default %d", cfg.Concurrency, ui.DefaultConcurrency)
	}
}

// throttleLog is what a run told its assistant's limits.
type throttleLog struct {
	started []agent.Throttling
	lowered [][2]int
	closed  int
}

// throttleStub is the stub assistant with limits that record their settings.
type throttleStub struct {
	stub
	log *throttleLog
}

func (s throttleStub) Throttle(t agent.Throttling) { s.log.started = append(s.log.started, t) }
func (s throttleStub) LowerLimits(model, search int) {
	s.log.lowered = append(s.log.lowered, [2]int{model, search})
}
func (s throttleStub) CloseLimits() { s.log.closed++ }

// limitsOf runs drsh with args at the configured ceiling and returns what
// it started the assistant's limits with.
func limitsOf(t *testing.T, dir string, ceiling int, args ...string) agent.Throttling {
	t.Helper()
	log := &throttleLog{}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: ceiling,
		Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(throttleStub{log: log}), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append(args, "--silent", "--reports", dir))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if len(log.started) != 1 {
		t.Fatalf("%v: limits started %d times", args, len(log.started))
	}
	return log.started[0]
}

// What reaches the assistant's limits from each source of the concurrency:
// at the default, model calls keep the fact-check's 8 and searches 3; a
// gentler config, flag or approved plan caps model calls too; a replay runs
// one search at a time and leaves the search limit and its saved entry
// alone. (That a ceiling bounds the calls in flight is the limiter's own
// test, TestModelCeilingBoundsCallsInFlight.)
func TestConcurrencyReachesTheLimits(t *testing.T) {
	run := func(ceiling int, args ...string) agent.Throttling {
		t.Helper()
		return limitsOf(t, t.TempDir(), ceiling, args...)
	}
	for _, c := range []struct {
		name          string
		ceiling       int
		args          []string
		model, search int
	}{
		{"default", 3, []string{"-p", "q"}, 8, 3},
		{"config 6", 6, []string{"-p", "q"}, 8, 6},
		{"config 2", 2, []string{"-p", "q"}, 2, 2},
		{"flag 1", 3, []string{"-p", "q", "--concurrency", "1"}, 1, 1},
	} {
		got := run(c.ceiling, c.args...)
		if got.ModelCeiling != c.model || got.SearchCeiling != c.search || got.NoSearch {
			t.Errorf("%s: model %d, search %d, no search %v; want %d and %d", c.name, got.ModelCeiling, got.SearchCeiling, got.NoSearch, c.model, c.search)
		}
		if got.ModelTop != ui.ModelCeiling(c.ceiling) || got.SearchTop != c.ceiling {
			t.Errorf("%s: tops %d/%d, want the configured value's", c.name, got.ModelTop, got.SearchTop)
		}
	}

}

// An approved plan's concurrency reaches the limits, and a replay leaves the
// search limit and its saved entry alone while running one search at a time.
func TestPlanAndReplayConcurrencyReachTheLimits(t *testing.T) {
	dir := t.TempDir()
	if _, err := runAt(t, dir, 3, "-p", "q", "--plan-only", "--concurrency", "2", "-o", filepath.Join(dir, "plan.json"), "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if got := limitsOf(t, t.TempDir(), 3, "--plan", filepath.Join(dir, "plan.json")); got.ModelCeiling != 2 || got.SearchCeiling != 2 {
		t.Errorf("an approved plan at 2: model %d, search %d; want 2 and 2", got.ModelCeiling, got.SearchCeiling)
	}

	traced := t.TempDir()
	if got := limitsOf(t, traced, 3, "-p", "q", "--trace", "--mode", "quick"); got.NoSearch {
		t.Fatal("a traced run left its search limit off")
	}
	traces, _ := filepath.Glob(filepath.Join(traced, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces %v", traces)
	}
	if got := limitsOf(t, t.TempDir(), 3, "--replay", traces[0]); !got.NoSearch || got.SearchCeiling != 1 || got.ModelCeiling != 8 {
		t.Errorf("replay: no search %v, search %d, model %d; want the search limit left alone, 1 and 8", got.NoSearch, got.SearchCeiling, got.ModelCeiling)
	}
}

// throttledFailingSummary is the throttle stub whose report call fails.
type throttledFailingSummary struct{ throttleStub }

func (throttledFailingSummary) Summarize(context.Context, string) (*agent.Summary, error) {
	return nil, errors.New("provider down")
}

// Only a run that finished settles its saved limits: closed after a failed
// run, a saved limit of 7 was raised or removed by a run that never got
// an answer.
func TestOnlyACleanRunSettlesItsLimits(t *testing.T) {
	run := func(a agent.Assistant) error {
		dir := t.TempDir()
		cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 3, Config: agent.Config{ModelCallTimeout: time.Second}}
		cmd := New(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir})
		return cmd.Execute()
	}
	ok := &throttleLog{}
	if err := run(throttleStub{log: ok}); err != nil || ok.closed != 1 {
		t.Errorf("a clean run: %v, limits settled %d times; want once", err, ok.closed)
	}
	bad := &throttleLog{}
	if err := run(throttledFailingSummary{throttleStub{log: bad}}); err == nil || bad.closed != 0 {
		t.Errorf("a failed run: %v, limits settled %d times; want an error and none", err, bad.closed)
	}
}

// An instant plan saved before plans carried a concurrency opens its limits
// at 1. Read as the configured 3, they opened at 3 searches and 8 model
// calls, and everything before the final plan lowered them (a --domains
// check of its sites) ran under those; the limits open before ui.Run.
func TestLegacyInstantPlanOpensItsLimitsAtOne(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	legacy := `{"question":"q","instant":true,"depth":{"key":"instant"},"sub_topics":[{"id":"1","name":"q","query":"q"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got := limitsOf(t, dir, 3, "--plan", path)
	if got.SearchCeiling != 1 || got.ModelCeiling != 1 {
		t.Errorf("a legacy instant plan opened its limits at search %d, model %d; want 1 and 1", got.SearchCeiling, got.ModelCeiling)
	}
}

// An instant plan carrying a higher concurrency (a serve brief switched to
// instant kept its 3) still opens its limits at 1, the limits its domains
// are then checked under, and so does one handed a --concurrency within the
// ceiling. (This harness has no web search to check domains with.)
func TestInstantPlanOpensItsLimitsAtOneWhateverItCarries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	plan := `{"question":"q","instant":true,"concurrency":3,"depth":{"key":"instant"},"sub_topics":[{"id":"1","name":"q","query":"q"}]}`
	if err := os.WriteFile(path, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--plan", path}, {"--plan", path, "--concurrency", "3"}} {
		got := limitsOf(t, dir, 3, args...)
		if got.SearchCeiling != 1 || got.ModelCeiling != 1 {
			t.Errorf("%v: an instant plan at 3 opened its limits at search %d, model %d; want 1 and 1", args, got.SearchCeiling, got.ModelCeiling)
		}
	}
}

// The same, end to end on the real assistant: an imported instant plan at 3
// with four sites checks them one search at a time, with and without a
// --concurrency of 3. Its limits opened at 3, the four probes went to the
// engine three at once.
func TestInstantPlanChecksItsDomainsOneSearchAtATime(t *testing.T) {
	for _, extra := range [][]string{nil, {"--concurrency", "3"}} {
		peak, probes := domainProbePeak(t, extra...)
		if probes < 4 || peak != 1 {
			t.Errorf("%v: %d probes reached the engine, at most %d at once; want 4 or more, 1 at once", extra, probes, peak)
		}
	}
}

// domainProbePeak runs an instant plan at concurrency 3 over four sites on
// the real assistant, against a search engine that answers each probe after
// 50ms, and returns the most requests the engine had at once and how many
// it got. The model and the scraper answer 500.
func domainProbePeak(t *testing.T, extra ...string) (peak, probes int) {
	t.Helper()
	var mu sync.Mutex
	inFlight := 0
	sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		probes++
		peak = max(peak, inFlight)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"results":[`+
			`{"title":"a","url":"https://a.example/p","content":"x"},{"title":"b","url":"https://b.example/p","content":"x"},`+
			`{"title":"c","url":"https://c.example/p","content":"x"},{"title":"d","url":"https://d.example/p","content":"x"}]}`)
	}))
	t.Cleanup(sx.Close)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	t.Cleanup(down.Close)
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	plan := `{"question":"q","instant":true,"concurrency":3,"depth":{"key":"instant"},` +
		`"domains":["a.example","b.example","c.example","d.example"],"sub_topics":[{"id":"1","name":"q","query":"q"}]}`
	if err := os.WriteFile(path, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 3,
		Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: down.URL, OpenAIModel: "m",
			SearXNGURL: sx.URL, FirecrawlURL: down.URL, ModelCallTimeout: time.Second}}
	real := func() (agent.Assistant, error) { return agent.New(cfg.Config) }
	cmd := New(func() (Deps, error) { return Deps{Assistant: real, Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"--plan", path, "--silent", "--reports", dir}, extra...))
	// The run then fails at its first model call: no model answers here.
	if err := cmd.Execute(); err == nil {
		t.Fatalf("%v: the run succeeded with no model to answer", extra)
	}
	mu.Lock()
	defer mu.Unlock()
	return peak, probes
}

// The stages a run measured reach both of its files as they were recorded:
// the .json beside the report and the trace.
func TestStagesReachTheRunJSONAndTheTrace(t *testing.T) {
	dir := t.TempDir()
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--trace", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	run, trace := stagesIn(t, dir)
	if len(run) == 0 || !reflect.DeepEqual(run, trace) {
		t.Errorf("run .json stages %+v, trace stages %+v; want the same, and some", run, trace)
	}
}

// billedStub is the stub whose fact-check is the real assistant's, against
// a provider that bills an attempt (300 in, 40 out) and fails it mid-stream,
// then answers the retry (100 in, 20 out) with no verdict at all.
type billedStub struct {
	stub
	real agent.Assistant
}

func (b billedStub) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "stub", Confidence: "low",
		Claims: []agent.Claim{{ID: "c1", Text: "a claim", Sources: []string{"https://a.example/p"}}}}, nil
}

func (b billedStub) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	return b.real.FactCheck(ctx, prompt)
}

// A fact-check attempt billed and failed, then retried into unusable
// answers, is in the run's files with every billed token in and out, and
// all of them wasted once (400, 60 and 460 for the first two requests):
// both the .json and the trace, from the Driver's own stage. Checked only on
// the agent's stage, a double count could have reached the files unseen. An
// answer whose verdicts are all for claims its part was not asked about is
// as unusable: the Driver drops every one, and its tokens were counted as
// used.
func TestBilledFailureReachesTheRunJSONAndTheTrace(t *testing.T) {
	for _, tc := range []struct {
		name string
		// answer is what the provider streams after the failed attempt.
		answer string
	}{
		{"no verdicts", "I could not check these claims."},
		{"verdicts for another part's claims", `{"verdicts":[{"id":"c9","status":"supported","reason":"r"}],"inferences":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked, run, trace := billedRun(t, tc.answer)
			in, out := 300+100*(asked-1), 40+20*(asked-1)
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				fc := stageNamed(stages, "Fact-Check")
				if fc == nil || fc.InputTokens != in || fc.OutputTokens != out || fc.WastedTokens != in+out {
					t.Errorf("%s Fact-Check stage %+v after %d requests; want %d in, %d out, all %d wasted once", name, fc, asked, in, out, in+out)
				}
			}
		})
	}
}

// billedRun runs a quick research whose fact-check is the real assistant's
// against a provider that bills its first request (300 in, 40 out) and
// fails it mid-stream, then answers each later one with answer (100 in, 20
// out). It returns how many requests the provider got and the stages of
// the run's .json and trace.
func billedRun(t *testing.T, answer string) (asked int64, run, trace []agent.StageStats) {
	t.Helper()
	var n atomic.Int32
	chunk := func(content string) string {
		b, _ := json.Marshal(content)
		return `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":` + string(b) + `},"finish_reason":null}]}` + "\n\n"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if n.Add(1) == 1 {
			fmt.Fprint(w, chunk("I could not"))
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":300,\"completion_tokens\":40,\"total_tokens\":340}}\n\n")
			fmt.Fprint(w, "data: {\"error\":{\"message\":\"upstream reset\",\"code\":502}}\n\n")
			return
		}
		fmt.Fprint(w, chunk(answer))
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := runCLI(t, dir, billedStub{real: real}, "-p", "q", "--trace", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	// The Driver asks again for a part that came back with nothing it can
	// use: each later request is billed 100 in and 20 out, and is unusable
	// too.
	asked = int64(n.Load())
	if asked < 2 {
		t.Fatalf("the provider got %d fact-check requests, want the failed attempt and a retry", asked)
	}
	run, trace = stagesIn(t, dir)
	return asked, run, trace
}

// planningStub plans as stub does, and makes each clarifier and planner
// call through the real assistant as well, against a provider that bills
// every request 100 in and 20 out: what those calls cost is recorded in the
// step's stage as a live run's would be.
type planningStub struct {
	stub
	real agent.Assistant
}

func (p planningStub) Clarify(ctx context.Context, q string) ([]agent.Question, error) {
	_, _ = p.real.Clarify(ctx, q)
	return []agent.Question{{ID: "q1", Text: "Which one?", Options: []string{"a", "b"}}}, nil
}

func (p planningStub) Plan(ctx context.Context, q string, b agent.Breadth, c []agent.Clarification) (agent.Outline, error) {
	_, _ = p.real.Plan(ctx, q, b, c)
	return p.stub.Plan(ctx, q, b, c)
}

// A reviewed run's plan is made in steps before it, each its own process
// (the page's review, Pi's): the questions, the plan for the answers, a
// change asked in words. The run of the reviewed plan counts all of their
// calls in its Plan stage, in its .json and its trace, and none of the time
// between the steps, when the reader was answering and reviewing.
func TestReviewedRunCountsThePlanningBeforeIt(t *testing.T) {
	a, requests := planningAssistant(t)
	dir := t.TempDir()
	const reading = 150 * time.Millisecond
	began := time.Now()
	step := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, dir, a, append(args, "--reports", dir)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		// The reader answering or reviewing before the next step.
		time.Sleep(reading)
		return out
	}
	refined := planInSteps(t, step)
	step("--plan", refined, "--trace", "--silent")
	took := time.Since(began)
	run, trace := stagesIn(t, dir)
	for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
		ps := stageNamed(stages, "Plan")
		if ps == nil || ps.ModelCalls != 3 || ps.InputTokens != 100*requests.Load() || ps.OutputTokens != 20*requests.Load() {
			t.Errorf("%s Plan stage %+v; want the 3 planning calls, %d requests' tokens", name, ps, requests.Load())
			continue
		}
		// Each step's stage is no longer than the step, so with the
		// reader's time left out the sum is under what the steps took.
		if limit := took - 4*reading; time.Duration(ps.WallMS)*time.Millisecond > limit {
			t.Errorf("%s Plan stage took %dms, over the steps' own %v: the reader's time was counted", name, ps.WallMS, limit)
		}
	}
}

// planInSteps makes a plan as a review does, each step through step: the
// questions, the plan for an answer, a change in words. It checks the cost
// each step hands on and returns the changed plan's file.
func planInSteps(t *testing.T, step func(args ...string) string) string {
	t.Helper()
	// The steps' files are kept out of the reports directory, which holds
	// the run's alone.
	files := t.TempDir()
	asked := filepath.Join(files, "asked.json")
	out := step("-p", "q", "--clarify-only", "--jsonl", "-o", asked)
	if !strings.Contains(out, `"type":"clarify"`) || !strings.Contains(out, `"cost":{"name":"Plan"`) {
		t.Errorf("the clarify event carries no cost: %s", out)
	}
	var c ui.Clarified
	if b, err := os.ReadFile(asked); err != nil || json.Unmarshal(b, &c) != nil || c.Cost == nil || c.Cost.ModelCalls != 1 {
		t.Fatalf("--clarify-only wrote %+v (%v); want its one call as the cost", c, err)
	}
	c.Answers = []ui.Clarification{{Question: "Which one?", Answer: "a"}}
	answers, _ := json.Marshal(c)
	planned, refined := filepath.Join(files, "plan.json"), filepath.Join(files, "refined.json")
	step("-p", "q", "--mode", "quick", "--answers", string(answers), "--plan-only", "-o", planned)
	step("--plan", planned, "--refine", "cover b too", "-o", refined)
	for path, calls := range map[string]int64{planned: 2, refined: 3} {
		p, err := readPlanAt(path)
		if err != nil || p.Cost == nil || p.Cost.ModelCalls != calls {
			t.Errorf("%s carries %+v (%v); want the %d calls made so far", filepath.Base(path), p, err, calls)
		}
	}
	return refined
}

// planningAssistant is a planningStub over a provider that bills every
// request 100 in and 20 out, with the count of requests it got.
func planningAssistant(t *testing.T) (planningStub, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		// The clarifier's call is not streamed, the planner's is.
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return planningStub{real: real}, &requests
}

// The serve page's review is the same steps as requests: the questions,
// the plan for the answers, a change in words, the launch. Each hands on
// the cost the page carries (the clarify event's with the answers, the
// plan's own), and the run's .json counts every planning call.
func TestServedReviewCountsThePlanningBeforeIt(t *testing.T) {
	a, requests := planningAssistant(t)
	dir := t.TempDir()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	launch := func(r web.Request) map[string]json.RawMessage {
		t.Helper()
		var out bytes.Buffer
		webRun(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil }, dir, io.Discard)(context.Background(), r, &out)
		got := map[string]json.RawMessage{}
		for _, ln := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			var e map[string]json.RawMessage
			if json.Unmarshal([]byte(ln), &e) == nil {
				var typ string
				_ = json.Unmarshal(e["type"], &typ)
				got[typ] = []byte(ln)
			}
		}
		return got
	}
	var asked struct {
		Questions []ui.Question     `json:"questions"`
		Cost      *agent.StageStats `json:"cost"`
	}
	if err := json.Unmarshal(launch(web.Request{Question: "q", ClarifyOnly: true})["clarify"], &asked); err != nil || asked.Cost == nil {
		t.Fatalf("the clarify event: %+v, %v; want its cost", asked, err)
	}
	// As the page's launchPlan sends them.
	answers, _ := json.Marshal(ui.Clarified{Questions: asked.Questions, Answers: []ui.Clarification{{Question: "Which one?", Answer: "a"}}, Cost: asked.Cost})
	plan := planEvent(t, launch(web.Request{Question: "q", Settings: map[string]string{"mode": "quick"}, PlanOnly: true, Answers: answers}))
	plan = planEvent(t, launch(web.Request{Plan: plan, Refine: "cover b too"}))
	if done := launch(web.Request{Plan: plan})["done"]; !strings.Contains(string(done), `"complete"`) {
		t.Fatalf("the reviewed run ended on %s", done)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	if len(files) != 1 {
		t.Fatalf("reports: %v; want the run's .json alone", files)
	}
	b, _ := os.ReadFile(files[0])
	var run struct {
		Stages []agent.StageStats `json:"stages"`
	}
	_ = json.Unmarshal(b, &run)
	if ps := stageNamed(run.Stages, "Plan"); ps == nil || ps.ModelCalls != 3 || ps.InputTokens != 100*requests.Load() {
		t.Errorf("the served run's Plan stage %+v; want the 3 planning calls, %d requests' tokens", ps, requests.Load())
	}
}

// planEvent is the plan a launch's plan event carried, as the page keeps it.
func planEvent(t *testing.T, events map[string]json.RawMessage) json.RawMessage {
	t.Helper()
	var e struct {
		Plan json.RawMessage `json:"plan"`
	}
	if err := json.Unmarshal(events["plan"], &e); err != nil || len(e.Plan) == 0 {
		t.Fatalf("no plan event: %v", events)
	}
	return e.Plan
}

// A reviewed run stopped after its checkpoint and resumed counts the
// planning its plan carried once, in the completed report: the checkpoint
// keeps the plan's cost, and the resumed run starts its Plan stage from it.
// A checkpoint written before it kept the cost still resumes, with no Plan
// stage, as before.
func TestResumedReviewedRunCountsItsPlanningOnce(t *testing.T) {
	dir := t.TempDir()
	checkpoint := stoppedReviewedRun(t, dir)
	old := t.TempDir()
	oldCheckpoint := withoutPlanCost(t, checkpoint, old)
	for _, tc := range []struct {
		checkpoint, reports string
		want                *agent.StageStats
	}{
		{checkpoint, dir, &agent.StageStats{ModelCalls: 3, InputTokens: 300, OutputTokens: 60}},
		{oldCheckpoint, old, nil},
	} {
		if _, err := runCLI(t, tc.reports, stub{}, "--resume", tc.checkpoint, "--silent", "--reports", tc.reports); err != nil {
			t.Fatalf("resume %s: %v", tc.checkpoint, err)
		}
		ps := stageNamed(runStages(t, tc.reports), "Plan")
		switch {
		case tc.want == nil && ps != nil:
			t.Errorf("the older checkpoint's run recorded %+v; want no Plan stage", ps)
		case tc.want != nil && (ps == nil || ps.ModelCalls != tc.want.ModelCalls || ps.InputTokens != tc.want.InputTokens ||
			ps.OutputTokens != tc.want.OutputTokens || ps.WallMS < 4000):
			t.Errorf("the resumed run's Plan stage %+v; want the plan's 3 calls once, 300/60 tokens, its 4000ms and up", ps)
		}
	}
}

// stoppedReviewedRun runs a reviewed plan, one that carries 3 planning
// calls, and stops it at its second search; it returns the checkpoint left
// in dir.
func stoppedReviewedRun(t *testing.T, dir string) string {
	t.Helper()
	planFile := filepath.Join(t.TempDir(), "plan.json")
	plan := `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"Alpha"},{"name":"Beta"},{"name":"Gamma"}],` +
		`"cost":{"name":"Plan","wall_ms":4000,"model_calls":3,"attempts":3,"input_tokens":300,"output_tokens":60}}`
	if err := os.WriteFile(planFile, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 1, Config: agent.Config{ModelCallTimeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := New(func() (Deps, error) {
		return Deps{Assistant: always(&stopsAt{at: 2, cancel: cancel}), Config: cfg}, nil
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--plan", planFile, "--silent", "--reports", dir})
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("the stopped run: %v", err)
	}
	checkpoints, _ := filepath.Glob(filepath.Join(dir, "*.partial.json"))
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %v, want the stopped run's", checkpoints)
	}
	return checkpoints[0]
}

// withoutPlanCost is checkpoint as a drsh older than plan_cost wrote it,
// copied into dir.
func withoutPlanCost(t *testing.T, checkpoint, dir string) string {
	t.Helper()
	raw, _ := os.ReadFile(checkpoint)
	var legacy map[string]json.RawMessage
	if err := json.Unmarshal(raw, &legacy); err != nil || legacy["plan_cost"] == nil {
		t.Fatalf("the checkpoint kept no plan cost: %v", err)
	}
	delete(legacy, "plan_cost")
	path := filepath.Join(dir, filepath.Base(checkpoint))
	b, _ := json.Marshal(legacy)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// runStages are the stages of the one run .json in dir, in its folder.
func runStages(t *testing.T, dir string) []agent.StageStats {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	var run []string
	for _, f := range files {
		if !strings.HasSuffix(f, ".partial.json") && !strings.HasSuffix(f, ".trace.json") {
			run = append(run, f)
		}
	}
	if len(run) != 1 {
		t.Fatalf("run files in %s: %v", dir, files)
	}
	b, err := os.ReadFile(run[0])
	if err != nil {
		t.Fatal(err)
	}
	var into struct {
		Stages []agent.StageStats `json:"stages"`
	}
	if err := json.Unmarshal(b, &into); err != nil {
		t.Fatal(err)
	}
	return into.Stages
}

// failingPlanner bills each planner call through the real assistant, then
// fails it, as a planner whose answer gave no plan does.
type failingPlanner struct{ planningStub }

func (f failingPlanner) Plan(ctx context.Context, q string, b agent.Breadth, c []agent.Clarification) (agent.Outline, error) {
	_, _ = f.real.Plan(ctx, q, b, c)
	return agent.Outline{}, errors.New("the planner gave no changed plan")
}

// A change asked at the review can bill its call and still give no plan.
// The step says what it took, the cost it was handed included, so the
// review keeps it on the plan it still has, and the run of that plan counts
// the failed call with the rest.
func TestFailedRefineStillCounts(t *testing.T) {
	a, requests := planningAssistant(t)
	dir, files := t.TempDir(), t.TempDir()
	planFile := filepath.Join(files, "plan.json")
	plan := `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"Alpha"}],` +
		`"cost":{"name":"Plan","wall_ms":2000,"model_calls":2,"attempts":2,"input_tokens":200,"output_tokens":40}}`
	if err := os.WriteFile(planFile, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, dir, failingPlanner{a}, "--plan", planFile, "--refine", "cover b too", "--jsonl", "--reports", dir)
	if err == nil {
		t.Fatal("the failed change ended without an error")
	}
	var spent *agent.StageStats
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		var e struct {
			Type string
			Cost *agent.StageStats
		}
		if json.Unmarshal([]byte(ln), &e) == nil && e.Type == "cost" {
			spent = e.Cost
		}
	}
	if spent == nil || spent.ModelCalls != 3 || spent.InputTokens != 200+100*requests.Load() {
		t.Fatalf("the failed change sent %+v; want the plan's 2 calls and its own, %d requests billed", spent, requests.Load())
	}
	// The review keeps the plan, with what the failed change took.
	var kept map[string]any
	_ = json.Unmarshal([]byte(plan), &kept)
	kept["cost"] = spent
	b, _ := json.Marshal(kept)
	if err := os.WriteFile(planFile, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, stub{}, "--plan", planFile, "--silent", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if ps := stageNamed(runStages(t, dir), "Plan"); ps == nil || ps.ModelCalls != 3 || ps.InputTokens != spent.InputTokens {
		t.Errorf("the run's Plan stage %+v; want the failed change counted with the rest: %+v", ps, spent)
	}
}

// A cost past what a count can hold, as a hand-edited plan may give, is
// held at agent.MaxCount through a change, the largest the page and Pi
// read exactly: wrapped negative, or rounded up by them past int64, drsh
// refused the plan it had written itself.
func TestHugeCarriedCostRoundTrips(t *testing.T) {
	a, _ := planningAssistant(t)
	dir, files := t.TempDir(), t.TempDir()
	planFile, refined := filepath.Join(files, "plan.json"), filepath.Join(files, "refined.json")
	plan := `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"Alpha"}],` +
		`"cost":{"name":"Plan","model_calls":1,"input_tokens":9223372036854775807,"wall_ms":9223372036854775807,"cached_tokens":9223372036854775807}}`
	if err := os.WriteFile(planFile, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, a, "--plan", planFile, "--refine", "cover b too", "-o", refined, "--reports", dir); err != nil {
		t.Fatalf("refine: %v", err)
	}
	p, err := readPlanAt(refined)
	if err != nil || p.Cost == nil || p.Cost.InputTokens != agent.MaxCount || p.Cost.WallMS != agent.MaxCount || *p.Cost.CachedTokens != agent.MaxCount || p.Cost.ModelCalls != 2 {
		t.Fatalf("the changed plan read back as %+v (cost %+v), %v; want its counts held at agent.MaxCount", p, p.Cost, err)
	}
	if _, err := runCLI(t, dir, stub{}, "--plan", refined, "--silent", "--reports", dir); err != nil {
		t.Errorf("drsh refused the plan it wrote: %v", err)
	}
}

// A provider's usage is input: a cut-off planner answer billed at the
// largest int64, through the real assistant, used to wrap the call's bill
// negative, so the failed change reported its thrown-away answer as no
// waste. Its cost holds at agent.MaxCount, the optional cached count too,
// and a plan carrying it runs.
func TestAbsurdProviderUsageStaysReadable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		usage := `"usage":{"prompt_tokens":9223372036854775807,"completion_tokens":2,"total_tokens":9223372036854775807,"prompt_tokens_details":{"cached_tokens":9223372036854775807}}`
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"{\"subt"},"finish_reason":"length"}],`+usage+`}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"{\"subt"},"finish_reason":"length"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[],`+usage+`}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	dir, files := t.TempDir(), t.TempDir()
	planFile := filepath.Join(files, "plan.json")
	plan := `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"Alpha"}]}`
	if err := os.WriteFile(planFile, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := runCLI(t, dir, real, "--plan", planFile, "--refine", "cover b too", "--jsonl", "--reports", dir)
	spent := stepCost(out)
	if spent == nil || spent.InputTokens != agent.MaxCount || spent.WastedTokens != agent.MaxCount ||
		spent.CachedTokens == nil || *spent.CachedTokens != agent.MaxCount {
		t.Fatalf("the cut-off change's cost %+v; want input, wasted and cached held at agent.MaxCount\n%s", spent, out)
	}
	var kept map[string]any
	_ = json.Unmarshal([]byte(plan), &kept)
	kept["cost"] = spent
	b, _ := json.Marshal(kept)
	if err := os.WriteFile(planFile, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, stub{}, "--plan", planFile, "--silent", "--reports", dir); err != nil {
		t.Errorf("drsh refused the plan carrying the cost it reported: %v", err)
	}
}

// stepCost is what a plan step's --jsonl output says it took: its cost
// event, or its plan's cost.
func stepCost(out string) *agent.StageStats {
	var spent *agent.StageStats
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		var e struct {
			Type string
			Cost *agent.StageStats
			Plan *ui.Plan
		}
		switch {
		case json.Unmarshal([]byte(ln), &e) != nil:
		case e.Type == "cost":
			spent = e.Cost
		case e.Type == "plan" && e.Plan != nil:
			spent = e.Plan.Cost
		}
	}
	return spent
}

// readPlanAt reads the plan file at path.
func readPlanAt(path string) (*ui.Plan, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ui.ReadPlan(f)
}

func stageNamed(stages []agent.StageStats, name string) *agent.StageStats {
	for i := range stages {
		if stages[i].Name == name {
			return &stages[i]
		}
	}
	return nil
}

// stagesIn reads the stages of the one run in dir from its .json and from
// its trace.
func stagesIn(t *testing.T, dir string) (run, trace []agent.StageStats) {
	t.Helper()
	read := func(pattern string) []agent.StageStats {
		t.Helper()
		// The run's files are in its folder.
		files, _ := filepath.Glob(filepath.Join(dir, "*", pattern))
		var kept []string
		for _, f := range files {
			if !strings.HasSuffix(f, ".trace.json") || pattern == "*.trace.json" {
				kept = append(kept, f)
			}
		}
		if len(kept) != 1 {
			t.Fatalf("%s: %v", pattern, files)
		}
		b, err := os.ReadFile(kept[0])
		if err != nil {
			t.Fatal(err)
		}
		var into struct {
			Stages []agent.StageStats `json:"stages"`
		}
		if err := json.Unmarshal(b, &into); err != nil {
			t.Fatal(err)
		}
		return into.Stages
	}
	return read("*.json"), read("*.trace.json")
}

// sweepStub is the stub whose research brings back two fetched pages, each
// the source of one claim and mentioning the other's, so the fact-check has a
// contradiction sweep; its fact-check is the real assistant's.
type sweepStub struct {
	stub
	real agent.Assistant
}

func (sweepStub) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "stub", Confidence: "low", Claims: []agent.Claim{
		{ID: "c1", Text: "heat pumps cut heating bills", Sources: []string{"https://a.example/p"}},
		{ID: "c2", Text: "heat pumps work in cold winters", Sources: []string{"https://b.example/q"}},
	}}, nil
}

func (sweepStub) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	page := "Heat pumps cut heating bills. Heat pumps work in cold winters."
	return &agent.ResearchDetail{Findings: []agent.Finding{
		{Query: query, URL: "https://a.example/p", Title: "a", Content: page, Status: "ok", Confidence: "high"},
		{Query: query, URL: "https://b.example/q", Title: "b", Content: page, Status: "ok", Confidence: "high"},
	}, Signals: []agent.SourceSignal{
		{URL: "https://a.example/p", Domain: "a.example", Status: "ok"},
		{URL: "https://b.example/q", Domain: "b.example", Status: "ok"},
	}}, nil
}

func (s sweepStub) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	return s.real.FactCheck(ctx, prompt)
}

// SetProgress reaches the real assistant, as a run's does: unset, its parts
// running at once kept their lines in one buffer.
func (s sweepStub) SetProgress(f func(string)) { s.real.SetProgress(f) }

// A contradiction sweep that found nothing, answered as it was asked, is a
// used answer; prose, JSON without a verdicts list, or verdicts only for
// claims it was not given are billed and unusable, and are waste in the
// run's .json and trace, each sweep request's tokens once. Exempted on its
// part's name, a sweep's unusable reply was counted as used.
func TestSweepAnswersReachTheRunsWasteOnce(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		wasted       bool
		c1           string // the support check's status for c1
	}{
		{"nothing conflicts", `{"inferences":[],"verdicts":[]}`, false, ""},
		{"prose", "Nothing here conflicts with anything.", true, ""},
		{"JSON without verdicts", `{"notes":"none found"}`, true, ""},
		{"verdicts for claims it was not given", `{"inferences":[],"verdicts":[{"id":"c9","status":"contradicted","reason":"r"}]}`, true, ""},
		// Kept by its ID, then rejected by the quote check: no page holds
		// the quote, and the run used nothing of the answer.
		{"a contradiction quoting what no page says", `{"inferences":[],"verdicts":[{"id":"c1","status":"contradicted","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps raise heating bills."}]}]}`, true, ""},
		{"a contradiction the page holds", `{"inferences":[],"verdicts":[{"id":"c1","status":"contradicted","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}]}`, false, ""},
		// Kept by its ID, and nothing to use: the sweep is asked for
		// contradictions only, and a claim it calls supported changes no
		// verdict.
		{"a claim it calls supported", `{"inferences":[],"verdicts":[{"id":"c1","status":"supported","reason":"r"}]}`, true, ""},
		// Located, but c1 is already not supported: it overrides nothing.
		{"a contradiction of a claim already not supported", `{"inferences":[],"verdicts":[{"id":"c1","status":"contradicted","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}]}`, true, "unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sweeps, run, trace := sweepRun(t, tc.answer, cmp.Or(tc.c1, "supported"))
			if sweeps == 0 {
				t.Fatal("the run made no contradiction sweep")
			}
			want := int64(0)
			if tc.wasted {
				want = 120 * sweeps
			}
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				if fc := stageNamed(stages, "Fact-Check"); fc == nil || fc.WastedTokens != want {
					t.Errorf("%s Fact-Check stage %+v after %d sweep requests; want %d wasted", name, fc, sweeps, want)
				}
			}
		})
	}
}

// sweepRun runs a quick research with sweepStub against a provider that
// answers the contradiction sweep with answer (100 in, 20 out) and each
// support check with verdicts for both claims, c1's status c1 (10 in, 2
// out). It returns how
// many sweep requests the provider got and the stages of the run's files.
func sweepRun(t *testing.T, answer, c1 string) (sweeps int64, run, trace []agent.StageStats) {
	t.Helper()
	var n atomic.Int64
	run, trace = providerRun(t, func(body string) (string, int, int, int) {
		if strings.Contains(body, "Cross-source contradiction check.") {
			n.Add(1)
			return answer, 100, 20, http.StatusOK
		}
		return `{"verdicts":[{"id":"c1","status":"` + c1 + `","reason":"r"},{"id":"c2","status":"supported","reason":"r"}],"inferences":[]}`, 10, 2, http.StatusOK
	})
	return n.Load(), run, trace
}

// providerRun runs a quick research with sweepStub against a provider whose
// every model call answer decides from the request body: its content, the
// tokens billed in and out, and the HTTP status (an error status sends no
// answer and no bill). It returns the stages of the run's .json and trace.
func providerRun(t *testing.T, answer func(body string) (content string, in, out, status int)) (run, trace []agent.StageStats) {
	t.Helper()
	return runWith(t, sweepStub{real: providerServer(t, answer)})
}

// providerServer is the real assistant against a provider whose every model
// call answer decides from the request body (see providerRun).
func providerServer(t *testing.T, answer func(body string) (content string, in, out, status int)) agent.Assistant {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		content, in, out, status := answer(string(body))
		if status != http.StatusOK {
			http.Error(w, `{"error":{"message":"bad request"}}`, status)
			return
		}
		b, _ := json.Marshal(content)
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, b, in, out, in+out)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":`+string(b)+`},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n", in, out, in+out)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// runWith runs a quick research with a and returns the stages of the run's
// .json and trace.
func runWith(t *testing.T, a agent.Assistant) (run, trace []agent.StageStats) {
	t.Helper()
	dir := t.TempDir()
	if _, err := runCLI(t, dir, a, "-p", "q", "--trace", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	return stagesIn(t, dir)
}

// wastedIn fails t unless the Fact-Check stage of both the run's .json and
// its trace counts want tokens wasted.
func wastedIn(t *testing.T, run, trace []agent.StageStats, want int64) {
	t.Helper()
	for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
		if fc := stageNamed(stages, "Fact-Check"); fc == nil || fc.WastedTokens != want {
			t.Errorf("%s Fact-Check stage %+v; want %d wasted", name, fc, want)
		}
	}
}

// With every claim call failed, the check returns nothing, and a sweep that
// found a located contradiction is thrown away with it. Its bill stayed
// counted as used: the merge dropped it before the Driver could settle it.
func TestSweepDroppedWithAFailedClaimCheckIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name, sweep string
		wasted      int64
	}{
		{"a located contradiction", `{"inferences":[],"verdicts":[{"id":"c1","status":"contradicted","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}]}`, 120},
		{"nothing conflicts", `{"inferences":[],"verdicts":[]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, trace := providerRun(t, func(body string) (string, int, int, int) {
				if strings.Contains(body, "Cross-source contradiction check.") {
					return tc.sweep, 100, 20, http.StatusOK
				}
				return "", 0, 0, http.StatusBadRequest // every claim call fails
			})
			wastedIn(t, run, trace, tc.wasted)
		})
	}
}

// A quote rescue is billed like any check. One that judged only claims it
// was not asked about changes nothing, and its bill stayed counted as used;
// one that replaces the verdict it was asked for is used.
func TestQuoteRescueOfOtherClaimsIsWaste(t *testing.T) {
	const rescuePrompt = "You judged the following claim(s) supported, but"
	for _, tc := range []struct {
		name, rescue string
		wasted       int64
	}{
		{"a verdict for a claim it was not asked about", `{"inferences":[],"verdicts":[{"id":"c9","status":"supported","reason":"r","evidence":[{"source":"https://a.example/p","quote":"Heat pumps cut heating bills."}]}]}`, 55},
		{"only a judgement of a recommendation", `{"verdicts":[],"inferences":[{"id":"r1","follows":true}]}`, 55},
		{"the verdict it was asked for", `{"inferences":[],"verdicts":[{"id":"c1","status":"supported","reason":"r","evidence":[{"source":"https://a.example/p","quote":"Heat pumps cut heating bills."}]}]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rescues atomic.Int64
			run, trace := providerRun(t, func(body string) (string, int, int, int) {
				switch {
				case strings.Contains(body, rescuePrompt):
					rescues.Add(1)
					return tc.rescue, 50, 5, http.StatusOK
				case strings.Contains(body, "Cross-source contradiction check."):
					return `{"inferences":[],"verdicts":[]}`, 100, 20, http.StatusOK
				}
				// c1 supported on a quote no page holds: it goes to the rescue.
				return `{"verdicts":[{"id":"c1","status":"supported","reason":"r","evidence":[{"source":"https://a.example/p","quote":"Heat pumps halve heating bills."}]},{"id":"c2","status":"supported","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}],"inferences":[]}`, 10, 2, http.StatusOK
			})
			if rescues.Load() != 1 {
				t.Fatalf("%d quote rescues, want 1", rescues.Load())
			}
			wastedIn(t, run, trace, tc.wasted)
		})
	}
}

// reviseStub is sweepStub with a recommendation the check blocks and a
// repair pass that revises it, so the run rechecks the revision (r2).
type reviseStub struct {
	sweepStub
	analyzed *atomic.Int64
}

func (s reviseStub) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	a, _ := s.sweepStub.Analyze(ctx, prompt)
	if s.analyzed.Add(1) == 1 {
		a.Recommendations = []agent.Recommendation{{Choose: "the original choice", When: "always", Claims: []string{"c1"}}}
		return a, nil
	}
	a.Recommendations = []agent.Recommendation{{Choose: "the revised choice", When: "always", Claims: []string{"c1"}, Revises: "r1"}}
	return a, nil
}

// A recheck of the revisions is billed like any check. One that judged
// only revisions it was not asked about leaves every revision blocked, and
// its bill stayed counted as used in the Revise stage.
func TestRevisionRecheckOfOtherIDsIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name, recheck string
		wasted        int64 // per recheck request
	}{
		{"a judgement of a revision it was not asked about", `{"verdicts":[],"inferences":[{"id":"r99","follows":true}]}`, 55},
		{"the judgement it was asked for", `{"verdicts":[],"inferences":[{"id":"r2","follows":true}]}`, 0},
		// Counted where it was parsed, once a request (an empty answer is
		// asked again), and not again by the Driver.
		{"no judgement at all", `{"verdicts":[],"inferences":[]}`, 55},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rechecks atomic.Int64
			srv := providerServer(t, func(body string) (string, int, int, int) {
				switch {
				case strings.Contains(body, "the revised choice"):
					rechecks.Add(1)
					return tc.recheck, 50, 5, http.StatusOK
				case strings.Contains(body, "Cross-source contradiction check."):
					return `{"inferences":[],"verdicts":[]}`, 100, 20, http.StatusOK
				case strings.Contains(body, "the original choice"):
					return `{"verdicts":[],"inferences":[{"id":"r1","follows":false,"reason":"does not follow"}]}`, 10, 2, http.StatusOK
				}
				// Both claims supported on quotes the pages hold.
				return `{"verdicts":[{"id":"c1","status":"supported","reason":"r","evidence":[{"source":"https://a.example/p","quote":"Heat pumps cut heating bills."}]},{"id":"c2","status":"supported","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}],"inferences":[]}`, 10, 2, http.StatusOK
			})
			run, trace := runWith(t, reviseStub{sweepStub: sweepStub{real: srv}, analyzed: &atomic.Int64{}})
			if rechecks.Load() == 0 {
				t.Fatal("the run never rechecked the revision")
			}
			want := tc.wasted * rechecks.Load()
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				if st := stageNamed(stages, "Revise"); st == nil || st.WastedTokens != want {
					t.Errorf("%s Revise stage %+v after %d rechecks; want %d wasted", name, st, rechecks.Load(), want)
				}
			}
		})
	}
}

// analyzeStub is sweepStub whose analysis is the real assistant's, against
// the provider.
type analyzeStub struct{ sweepStub }

func (s analyzeStub) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	return s.real.Analyze(ctx, prompt)
}

// repairStub is reviseStub whose repair pass is the real assistant's.
type repairStub struct{ reviseStub }

func (s repairStub) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	if s.analyzed.Load() == 0 {
		return s.reviseStub.Analyze(ctx, prompt)
	}
	return s.real.Analyze(ctx, prompt)
}

// checkAnswer answers the run's fact-check calls: both claims supported on
// located quotes, r1 not following, the sweep empty, and r2 (a revision)
// following. ok is false for any other call.
func checkAnswer(body string) (content string, in, out int, ok bool) {
	switch {
	case strings.Contains(body, "Cross-source contradiction check."):
		return `{"inferences":[],"verdicts":[]}`, 100, 20, true
	case strings.Contains(body, "Judge only whether") && strings.Contains(body, "the revised choice"):
		return `{"verdicts":[],"inferences":[{"id":"r2","follows":true}]}`, 50, 5, true
	case strings.Contains(body, "Judge only whether"):
		return `{"verdicts":[],"inferences":[{"id":"r1","follows":false,"reason":"does not follow"}]}`, 10, 2, true
	case strings.Contains(body, "Verify these claims"):
		return `{"verdicts":[{"id":"c1","status":"supported","reason":"r","evidence":[{"source":"https://a.example/p","quote":"Heat pumps cut heating bills."}]},{"id":"c2","status":"supported","reason":"r","evidence":[{"source":"https://b.example/q","quote":"Heat pumps work in cold winters."}]}],"inferences":[]}`, 10, 2, true
	}
	return "", 0, 0, false
}

const goodAnalysis = `{"answer":"Heat pumps cut bills.","confidence":"medium","claims":[{"id":"c1","claim":"heat pumps cut heating bills","sources":["https://a.example/p"]},{"id":"c2","claim":"heat pumps work in cold winters","sources":["https://b.example/q"]}]}`

// An analysis the Driver throws away whole is waste. A malformed one asked
// again and replaced, or a second malformed one dropped for the first, was
// billed and counted as used.
func TestDiscardedAnalysisIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name           string
		answers        []string // the analyzer's, in order: 30+3 billed, then 40+4
		calls          int64
		wasted         int64
		wantIncomplete bool
	}{
		{"a malformed analysis replaced", []string{`{"answer":""}`, goodAnalysis}, 2, 33, false},
		{"a second malformed analysis dropped", []string{`{"answer":""}`, `{"answer":""}`}, 2, 44, true},
		{"a well-formed analysis", []string{goodAnalysis}, 1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			srv := providerServer(t, func(body string) (string, int, int, int) {
				if c, in, out, ok := checkAnswer(body); ok {
					return c, in, out, http.StatusOK
				}
				n := calls.Add(1)
				return tc.answers[min(int(n), len(tc.answers))-1], 30 + 10*int(n-1), 3 + int(n-1), http.StatusOK
			})
			dir := t.TempDir()
			_, err := runCLI(t, dir, analyzeStub{sweepStub{real: srv}}, "-p", "q", "--trace", "--silent", "--mode", "quick", "--reports", dir)
			if tc.wantIncomplete {
				if err == nil || !strings.Contains(err.Error(), "incomplete research:") {
					t.Fatalf("err = %v, want incomplete research", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			run, trace := stagesIn(t, dir)
			if calls.Load() != tc.calls {
				t.Fatalf("%d analyzer calls, want %d", calls.Load(), tc.calls)
			}
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				if st := stageNamed(stages, "Analyze"); st == nil || st.WastedTokens != tc.wasted {
					t.Errorf("%s Analyze stage %+v; want %d wasted", name, st, tc.wasted)
				}
			}
		})
	}
}

// A repair pass is billed like any analysis. One that offers no revision the
// run can use is dropped whole, and its bill stayed counted as used.
func TestUnusableRepairIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name, repair string
		wasted       int64
	}{
		{"a revision of nothing blocked", `{"answer":"x","recommendations":[{"choose":"another choice","when":"always","claims":["c1"],"revises":"r9"}]}`, 66},
		{"a revision of the blocked recommendation", `{"answer":"x","recommendations":[{"choose":"the revised choice","when":"always","claims":["c1"],"revises":"r1"}]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var repairs atomic.Int64
			srv := providerServer(t, func(body string) (string, int, int, int) {
				if c, in, out, ok := checkAnswer(body); ok {
					return c, in, out, http.StatusOK
				}
				repairs.Add(1)
				return tc.repair, 60, 6, http.StatusOK
			})
			run, trace := runWith(t, repairStub{reviseStub{sweepStub: sweepStub{real: srv}, analyzed: &atomic.Int64{}}})
			if repairs.Load() != 1 {
				t.Fatalf("%d repair calls, want 1", repairs.Load())
			}
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				if st := stageNamed(stages, "Revise"); st == nil || st.WastedTokens != tc.wasted {
					t.Errorf("%s Revise stage %+v; want %d wasted", name, st, tc.wasted)
				}
			}
		})
	}
}

// An empty stream is asked again without streaming. Its tokens were billed
// for nothing: kept in the analysis's bill, they went for used with the
// answer that replaced it, and when that answer was dropped too they were
// never counted at all.
func TestEmptyStreamIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name string
		// fallback is the analyzer's non-streamed answer, 40+4 billed;
		// a streamed analysis after it is well formed, 50+5.
		fallback string
		wasted   int64
	}{
		{"its fallback kept", goodAnalysis, 33},
		{"its fallback dropped as malformed", `{"answer":""}`, 77},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var streamed atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				body := string(raw)
				content, in, out, ok := checkAnswer(body)
				stream := strings.Contains(body, `"stream":true`)
				switch {
				case ok:
				case !stream:
					content, in, out = tc.fallback, 40, 4
				case streamed.Add(1) == 1:
					content, in, out = "", 30, 3
				default:
					content, in, out = goodAnalysis, 50, 5
				}
				b, _ := json.Marshal(content)
				if !stream {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":"1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, b, in, out, in+out)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if content != "" {
					fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":`+string(b)+`},"finish_reason":null}]}`+"\n\n")
				}
				fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
				fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n", in, out, in+out)
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(srv.Close)
			real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second, ModelCallRetries: 2})
			if err != nil {
				t.Fatal(err)
			}
			run, trace := runWith(t, analyzeStub{sweepStub{real: real}})
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				if st := stageNamed(stages, "Analyze"); st == nil || st.WastedTokens != tc.wasted {
					t.Errorf("%s Analyze stage %+v; want %d wasted", name, st, tc.wasted)
				}
			}
		})
	}
}

// followUpStub is sweepStub whose follow-up call is the real assistant's.
type followUpStub struct{ sweepStub }

func (s followUpStub) FollowUps(ctx context.Context, prompt string) ([]agent.FollowUpQuery, error) {
	return s.real.FollowUps(ctx, prompt)
}

// A follow-up reply with no query the run can use — prose, or an object
// without a list or whose entries hold no query — is billed and thrown
// away: the run goes on with no follow-up round, and its tokens were
// counted as used. An explicit empty list is an answer, nothing left open.
func TestMalformedFollowUpIsWaste(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		wasted      int64
	}{
		{"prose", "The findings look complete to me.", 55},
		{"an object with no query", `{"follow_up_queries":[{"name":"Evidence gap"}]}`, 55},
		{"an object with no list", `{"open":"none"}`, 55},
		{"no query in the list read, an empty list beside it", `{"follow_up":[{"name":"Evidence gap"}],"follow_up_queries":[]}`, 55},
		{"an empty list beside one with no query", `{"follow_up":[],"follow_up_queries":[{"name":"Evidence gap"}]}`, 55},
		{"an empty follow_up list", `{"follow_up":[]}`, 0},
		{"an empty follow_up_queries list", `{"follow_up_queries":[]}`, 0},
		{"a usable query", `{"follow_up_queries":[{"name":"Cold climates","query":"heat pump efficiency below freezing"}]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Int64
			srv := providerServer(t, func(body string) (string, int, int, int) {
				if c, in, out, ok := checkAnswer(body); ok {
					return c, in, out, http.StatusOK
				}
				asked.Add(1)
				return tc.reply, 50, 5, http.StatusOK
			})
			run, trace := runWith(t, followUpStub{sweepStub{real: srv}})
			if asked.Load() != 1 {
				t.Fatalf("%d follow-up calls, want 1", asked.Load())
			}
			for name, stages := range map[string][]agent.StageStats{"run .json": run, "trace": trace} {
				st := stageNamed(stages, "Follow-ups")
				if st == nil || st.WastedTokens != tc.wasted || st.InputTokens != 50 || st.OutputTokens != 5 {
					t.Errorf("%s Follow-ups stage %+v; want 50+5 billed, %d wasted", name, st, tc.wasted)
				}
			}
		})
	}
}
