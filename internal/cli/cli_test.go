package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// TestInitReportsCreatedFiles checks that `init` reports every artifact it
// creates (the config dir *and* the .env secrets file), rather than only the
// config dir.
func TestInitReportsCreatedFiles(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()

	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"init"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute init: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, cfgDir) {
		t.Errorf("output should mention the config dir %q; got:\n%s", cfgDir, out)
	}
	if !strings.Contains(out, ".env") {
		t.Errorf("output should report the .env file that was created; got:\n%s", out)
	}
	// The first run needs a key; init names the one place to get a free one.
	if !strings.Contains(out, "https://openrouter.ai/keys") {
		t.Errorf("init does not say where to get a key; got:\n%s", out)
	}
	env, err := os.ReadFile(filepath.Join(cfgDir, ".env"))
	if err != nil || !strings.Contains(string(env), "OPENAI_MODEL=openrouter/free") {
		t.Errorf(".env template does not default to the free model: %v\n%s", err, env)
	}
}

// A missing key used to print a warning and fall back to offline mode, so the
// reader got a RESEARCH COMPLETE card, three artifacts and a history record
// for a run that researched nothing. It is now an error that says how to fix
// it, and writes nothing.
func TestMissingKeyIsAHardError(t *testing.T) {
	dir := t.TempDir()
	deps := Deps{
		Assistant: func() (agent.Assistant, error) { return nil, errors.New("no API key (set OPENAI_API_KEY)") },
		Config:    config.Config{DataFile: filepath.Join(dir, "runs.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "why is the sky blue", "--silent", "--reports", dir})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("a run with no API key succeeded")
	}
	for _, want := range []string{"drsh setup", "https://openrouter.ai/keys"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not say %q: %v", want, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a failed run wrote files: %v", entries)
	}
}

// Provider claude has its own ways in, which its error already names; the
// OpenRouter recipe under it pointed at the wrong provider.
func TestClaudeErrorHasNoOpenRouterHint(t *testing.T) {
	deps := Deps{
		Assistant: func() (agent.Assistant, error) { return nil, errors.New("provider claude needs ANTHROPIC_API_KEY") },
		Config:    config.Config{Config: agent.Config{Provider: "claude"}},
	}
	_, err := pickAssistant(deps)
	if err == nil || strings.Contains(err.Error(), "openrouter") || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Errorf("err = %v, want the claude error alone", err)
	}
}

// The offer to ask about a finished run is extra: a chat that cannot start
// (provider claude without ANTHROPIC_API_KEY) used to fail the run that had
// just been delivered, exiting 1 after a complete report.
func TestAskOfferThatCannotStartDoesNotFailTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	if err := os.WriteFile(path, []byte(`{"question":"q","report":"r"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var errBuf bytes.Buffer
	cmd.SetErr(&errBuf)
	d := Deps{Config: config.Config{Config: agent.Config{Provider: "claude", ClaudeModel: "m"}}}
	if err := askAfter(cmd, d, path, true, false); err != nil {
		t.Fatalf("askAfter = %v, want the run to stand", err)
	}
	if !strings.Contains(errBuf.String(), "ANTHROPIC_API_KEY") {
		t.Errorf("stderr = %q, want why questions are unavailable", errBuf.String())
	}
}

// TestSourcesFlagAndDeprecatedDepthAlias: the flag budgets sources per
// sub-agent, so it is named --sources. --depth still works for scripts and
// docs written against the old name.
func TestSourcesFlagAndDeprecatedDepthAlias(t *testing.T) {
	for _, flag := range []string{"--sources", "--depth"} {
		var got int
		deps := Deps{
			Assistant: always(newRecording(&got)),
			Config:    config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}},
		}
		cmd := New(func() (Deps, error) { return deps, nil })
		dir := t.TempDir()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir, flag, "6"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", flag, err)
		}
		if got != 6 {
			t.Errorf("%s 6 gave a per-sub-agent budget of %d", flag, got)
		}
	}
}

// recordingAssistant is the stub assistant plus a record of the source
// budget the CLI handed down.
type recordingAssistant struct {
	agent.Assistant
	sources *int
}

func newRecording(sources *int) *recordingAssistant {
	return &recordingAssistant{Assistant: stub{}, sources: sources}
}

func (r *recordingAssistant) SetSourceBudget(n int)         { *r.sources = n }
func (r *recordingAssistant) SkipSources(func(string) bool) {}

// A typo in --mode used to be accepted silently: anything that was not quick
// or deep mapped to standard, so "--mode deeep" ran a standard-depth study
// while the reader believed they had asked for a deep one.
func TestUnknownModeIsRejected(t *testing.T) {
	deps := Deps{
		Assistant: always(stub{}),
		Config:    config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	var errBuf bytes.Buffer
	cmd.SetOut(io.Discard)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", t.TempDir(), "--mode", "deeep"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("--mode deeep was accepted")
	}
	if !strings.Contains(err.Error(), "deeep") || !strings.Contains(err.Error(), "deep") {
		t.Errorf("error should name the bad value and the valid ones: %v", err)
	}
}

// Every valid tier still runs.
func TestKnownModesAreAccepted(t *testing.T) {
	for _, mode := range []string{"quick", "standard", "deep"} {
		deps := Deps{
			Assistant: always(stub{}),
			Config:    config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}},
		}
		cmd := New(func() (Deps, error) { return deps, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", t.TempDir(), "--mode", mode})
		if err := cmd.Execute(); err != nil {
			t.Errorf("--mode %s: %v", mode, err)
		}
	}
}

// The whole-run deadline used to be 10x the per-model-call timeout, a number
// unrelated to the searching and scraping that dominate a run's wall clock.
// It is now its own setting, and a run must be given that budget.
func TestRunDeadlineComesFromRunTimeout(t *testing.T) {
	rec := &deadlineRecorder{Assistant: stub{}}
	deps := Deps{
		Assistant: always(rec),
		Config: config.Config{
			DataFile:   filepath.Join(t.TempDir(), "r.jsonl"),
			Config:     agent.Config{ModelCallTimeout: time.Second},
			RunTimeout: 25 * time.Minute,
		},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", t.TempDir()})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if rec.budget < 20*time.Minute {
		t.Errorf("run deadline was %v, want roughly the configured 25m", rec.budget)
	}
}

// deadlineRecorder records how much time the run's context was given.
type deadlineRecorder struct {
	agent.Assistant
	budget time.Duration
}

func (d *deadlineRecorder) Plan(ctx context.Context, q string, b agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	if dl, ok := ctx.Deadline(); ok {
		d.budget = time.Until(dl)
	}
	return d.Assistant.Plan(ctx, q, b, nil)
}

// stub is an assistant that makes no network call, so a test can drive the
// whole pipeline through the CLI.
type stub struct{}

func (stub) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) { return nil, nil }
func (stub) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "stub", Confidence: "low"}, nil
}

func (stub) FactCheck(context.Context, string) (*agent.FactCheckResult, error) {
	return &agent.FactCheckResult{}, nil
}

func (stub) Summarize(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "stub report", Executive: "stub", Confidence: "low"}, nil
}

func (stub) Answer(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "stub answer", Executive: "stub"}, nil
}

func (stub) Clarify(context.Context, string) ([]agent.Question, error) { return nil, nil }

func (stub) Plan(_ context.Context, question string, _ agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{SubTopics: []agent.SubTopic{{ID: "1", Name: question}}}, nil
}

func (stub) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: query, Title: "stub", Content: "stub", Confidence: "low"}}}, nil
}

func (stub) SetSourceBudget(int)           {}
func (stub) SkipSources(func(string) bool) {}
func (stub) SetProgress(func(string))      {}
func (stub) TokensUsed() int               { return 0 }

func always(a agent.Assistant) func() (agent.Assistant, error) {
	return func() (agent.Assistant, error) { return a, nil }
}

// searchCounter is the stub assistant counting the searches it runs.
type searchCounter struct {
	stub
	searches *int
}

func (s searchCounter) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	*s.searches++
	return s.stub.ResearchDetail(ctx, q, terms)
}

// wantReplayMark fails unless the run at path says it is a replay.
func wantReplayMark(t *testing.T, path string) {
	t.Helper()
	if m, err := ui.LoadMeta(path); err != nil || m.Replay == nil || !*m.Replay {
		t.Errorf("the replay is not recorded as one: %v", err)
	}
}

// A prompt or model change could not be told apart from a change in what the
// web returned: every live run searched again and planned differently. A
// traced run is replayed on its recorded plan and searches, without
// searching, into its own directory, and is not saved to the history twice.
func TestTracedRunReplaysWithoutSearching(t *testing.T) {
	dir := t.TempDir()
	history := filepath.Join(dir, "r.jsonl")
	var searches int
	deps := Deps{
		Assistant: always(searchCounter{searches: &searches}),
		Config:    config.Config{DataFile: history, Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	run := func(args ...string) {
		t.Helper()
		cmd := New(func() (Deps, error) { return deps, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	run("-p", "q", "--silent", "--reports", dir, "--trace", "--mode", "quick")
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(traces) != 1 || searches == 0 {
		t.Fatalf("traced run wrote %v after %d searches", traces, searches)
	}
	saved, _ := os.ReadFile(history)

	searches = 0
	run("--replay", traces[0], "--silent", "--reports", dir)
	if searches != 0 {
		t.Errorf("the replay searched %d times", searches)
	}
	// Two replays of one trace are there to be compared: the second replaced
	// the first, with the questions asked about it and the edits of it.
	jsons, _ := filepath.Glob(filepath.Join(dir, "replay", "*.json"))
	if len(jsons) != 1 {
		t.Fatalf("replay wrote %v, want one run under replay/", jsons)
	}
	wantReplayMark(t, jsons[0])
	stem := strings.TrimSuffix(jsons[0], ".json")
	first := map[string]string{}
	for _, suffix := range []string{".json", ".md", ".chat.jsonl", ".edits"} {
		first[stem+suffix] = "the first replay's " + suffix
		if err := os.WriteFile(stem+suffix, []byte(first[stem+suffix]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("--replay", traces[0], "--silent", "--reports", dir)
	for path, want := range first {
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("the second replay changed %s", filepath.Base(path))
		}
	}
	for _, suffix := range []string{"-2.json", "-2.md", "-2.pdf"} {
		if _, err := os.Stat(stem + suffix); err != nil {
			t.Errorf("the second replay: %v", err)
		}
	}
	if after, _ := os.ReadFile(history); len(after) != len(saved) {
		t.Error("the replay was saved to the history")
	}
}

// blockingPlan holds the plan call until the run is cancelled.
type blockingPlan struct {
	stub
	started chan struct{}
}

func (b blockingPlan) Plan(ctx context.Context, _ string, _ agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	close(b.started)
	<-ctx.Done()
	return agent.Outline{}, ctx.Err()
}

// A launch from the page must end on a done line like any --jsonl run, and
// the page's cancel button can press while the plan call is still out: that
// is a cancellation, which ui.Run reported as a failed plan.
func TestWebRunEndsOnDone(t *testing.T) {
	for _, status := range []string{"complete", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var a agent.Assistant = stub{}
			if status == "cancelled" {
				started := make(chan struct{})
				a = blockingPlan{started: started}
				go func() { <-started; cancel() }()
			}
			dir := t.TempDir()
			deps := Deps{Assistant: always(a), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
				Config: agent.Config{ModelCallTimeout: time.Second}}}
			var out bytes.Buffer
			// A question that starts with a dash is still the question.
			run := webRun(func() (Deps, error) { return deps, nil }, dir, io.Discard)
			run(ctx, web.Request{Question: "-why is the sky blue", Settings: map[string]string{"mode": "quick"}}, &out)
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			var done struct{ Type, Status, Detail string }
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &done); err != nil || done.Type != "done" {
				t.Fatalf("last line is not a done event: %q", lines[len(lines)-1])
			}
			if done.Status != status {
				t.Errorf("done = %+v, want %s", done, status)
			}
		})
	}
}

// handedPlan is the stub assistant for a run handed its plan: it notes what
// it searched, and any planning call fails, since the plan was already made.
type handedPlan struct {
	stub
	mu      *sync.Mutex
	queries *[]string
}

func (h handedPlan) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{}, errors.New("planned again")
}

func (h handedPlan) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	h.mu.Lock()
	*h.queries = append(*h.queries, q)
	h.mu.Unlock()
	return h.stub.ResearchDetail(ctx, q, terms)
}

// runCLI runs the command with a, against a history in dir, and returns
// stdout; err is the command's.
func runCLI(t *testing.T, dir string, a agent.Assistant, args ...string) (string, error) {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// The plan is the reader's to shape, and in the CLI only the interactive
// brief could do it. A plan-only run prints the plan and stops: no search,
// no report, no history record. -o takes the plan as it takes a report, and
// without a question it asks for one rather than showing the help.
func TestPlanOnlyStopsAtThePlan(t *testing.T) {
	dir := t.TempDir()
	var searches int
	out, err := runCLI(t, dir, searchCounter{searches: &searches}, "-p", "q", "--plan-only", "--jsonl", "--reports", dir)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var ev struct {
		Type, Status string
		Plan         *ui.Plan
		Artifacts    []string
	}
	if json.Unmarshal([]byte(lines[0]), &ev) != nil || ev.Type != "plan" || ev.Plan == nil {
		t.Fatalf("plan-only --jsonl did not open with the plan event: %q (%v)", lines[0], err)
	}
	if json.Unmarshal([]byte(lines[len(lines)-1]), &ev) != nil || ev.Status != "complete" || len(ev.Artifacts) != 0 || searches != 0 {
		t.Errorf("plan-only ended on %q after %d searches, want done/complete, no artifacts, no search", lines[len(lines)-1], searches)
	}
	if _, err := os.Stat(filepath.Join(dir, "r.jsonl")); err == nil {
		t.Error("a plan-only run was saved to the history")
	}
	plan := filepath.Join(dir, "plan.json")
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--plan-only", "-o", plan, "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(plan); err != nil || json.Unmarshal(b, &ui.Plan{}) != nil {
		t.Errorf("--plan-only -o wrote no plan: %v", err)
	}
	if _, err := runCLI(t, dir, stub{}, "--plan-only"); err == nil || !strings.Contains(err.Error(), "question is empty") {
		t.Errorf("--plan-only alone = %v, want the empty question", err)
	}
}

// Edited and handed back with --plan, a plan runs as written, without
// planning again, and a trace of that run keeps the plan it ran with the
// plan's own tier and budget, not the flags' defaults.
func TestPlanRunsTheEditedPlan(t *testing.T) {
	dir := t.TempDir()
	out, err := runCLI(t, dir, stub{}, "-p", "q", "--plan-only", "--reports", dir)
	var plan ui.Plan
	if err != nil || json.Unmarshal([]byte(out), &plan) != nil {
		t.Fatalf("plan-only did not print a plan: %v", err)
	}
	plan.SubTopics = append(plan.SubTopics, agent.SubTopic{Name: "Added by hand"})
	plan.Depth, plan.PinnedPerTopic = ui.DepthMode{Key: "deep"}, 5
	edited, _ := json.Marshal(plan)
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}

	var queries []string
	if _, err := runCLI(t, dir, handedPlan{mu: &sync.Mutex{}, queries: &queries}, "--plan", path, "--silent", "--trace", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(queries, func(q string) bool { return strings.Contains(q, "Added by hand") }) {
		t.Errorf("the added sub-topic was never searched: %q", queries)
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces = %v", traces)
	}
	tr, err := replay.Load(traces[0])
	if err != nil || len(tr.Plan) != 2 || tr.Mode != "deep" || tr.Sources != 5 {
		t.Errorf("trace = %v, %+v; want the two sub-topics at deep with 5 sources", err, tr)
	}
}

// A replay ran its recorded plan through the planner, which cuts a plan to
// the tier's sub-topic count: a sub-topic added in the brief was dropped, and
// the replay answered from less evidence than the run it reproduces.
func TestReplayRunsTheRecordedPlanWhole(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	if err := cmd.ParseFlags([]string{"--mode=quick"}); err != nil {
		t.Fatal(err)
	}
	four := []agent.SubTopic{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "added"}}
	plan, _, err := givenPlan(cmd, Deps{}, &replay.Trace{Question: "q", Plan: four}, "")
	if err != nil || len(plan.SubTopics) != 4 {
		t.Errorf("replay plan = %+v, %v; want all four sub-topics", plan, err)
	}
}

// The page edits the plan as the CLI's brief does: it asks for the plan
// alone, then hands the edited plan back, and that run plans nothing and
// researches what the page left in it.
func TestWebRunPlansThenRunsTheEditedPlan(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	launch := func(a agent.Assistant, r web.Request) []string {
		var out bytes.Buffer
		webRun(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil }, dir, io.Discard)(context.Background(), r, &out)
		return strings.Split(strings.TrimSpace(out.String()), "\n")
	}
	var plan ui.Plan
	// The plan-only launch is the page's first half: it must not research.
	// Run in full, it bills a whole run before the reader saw the plan.
	var searches int
	for _, ln := range launch(searchCounter{searches: &searches}, web.Request{Question: "q", Settings: map[string]string{"mode": "quick"}, PlanOnly: true}) {
		var e struct {
			Type string
			Plan *ui.Plan
		}
		if json.Unmarshal([]byte(ln), &e) == nil && e.Type == "plan" {
			plan = *e.Plan
		}
	}
	if len(plan.SubTopics) == 0 || searches != 0 {
		t.Fatalf("the plan-only launch emitted %d sub-topics after %d searches, want a plan and none", len(plan.SubTopics), searches)
	}
	plan.SubTopics = append(plan.SubTopics, agent.SubTopic{Name: "Added in the page"})
	edited, _ := json.Marshal(plan)

	var queries []string
	lines := launch(handedPlan{mu: &sync.Mutex{}, queries: &queries}, web.Request{Plan: edited})
	var done struct{ Type, Status, Detail string }
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &done); err != nil || done.Status != "complete" {
		t.Fatalf("the edited plan's run ended on %q", lines[len(lines)-1])
	}
	if !slices.ContainsFunc(queries, func(q string) bool { return strings.Contains(q, "Added in the page") }) {
		t.Errorf("the sub-topic added in the page was never searched: %q", queries)
	}
}

// stopsAt plans three sub-topics and stops the run at its nth search, as a
// kill or the Cancel button would.
type stopsAt struct {
	stub
	n, at  int
	cancel context.CancelFunc
}

func (s *stopsAt) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{SubTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}, {ID: "2", Name: "Beta"}, {ID: "3", Name: "Gamma"}}}, nil
}

func (s *stopsAt) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	if s.n++; s.n == s.at {
		s.cancel()
		return nil, context.Canceled
	}
	return s.stub.ResearchDetail(ctx, q, terms)
}

// A run stopped part-way lost every search it had made: there was nothing
// to continue from. It leaves a checkpoint; --resume runs the same plan,
// searches only what was not finished, and removes the checkpoint once the
// run completes.
func TestInterruptedRunResumes(t *testing.T) {
	dir := t.TempDir()
	// One sub-agent at a time, so the stop falls on a known search.
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 1,
		Config: agent.Config{ModelCallTimeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopping := &stopsAt{at: 2, cancel: cancel}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(stopping), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir})
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("the stopped run: %v", err)
	}
	checkpoints, _ := filepath.Glob(filepath.Join(dir, "*.partial.json"))
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %v, want the stopped run's", checkpoints)
	}
	tr, err := replay.Load(checkpoints[0])
	if err != nil || len(tr.Plan) != 3 || len(tr.Searches) < 2 || tr.Searches[0].Error != "" {
		t.Fatalf("checkpoint = %v, %+v; want the plan and the first search finished", err, tr)
	}
	done := tr.Searches[0].Query

	// A report of the question saved since is kept, and the resumed run is
	// saved beside it under the name done reports.
	stem := filepath.Join(dir, ui.Stem("q"))
	for _, ext := range []string{".json", ".md"} {
		if err := os.WriteFile(stem+ext, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var queries []string
	out, err := runCLI(t, dir, handedPlan{mu: &sync.Mutex{}, queries: &queries}, "--resume", checkpoints[0], "--jsonl", "--reports", dir)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	savedBeside(t, out, stem)
	if slices.Contains(queries, done) || len(queries) == 0 {
		t.Errorf("resumed searches = %q; want the unfinished ones, not %q again", queries, done)
	}
	if _, err := os.Stat(checkpoints[0]); err == nil {
		t.Error("the completed resume left its checkpoint")
	}
	if _, err := os.Stat(checkpointLockPath(checkpoints[0])); err == nil {
		t.Error("the completed resume left its companion lock file")
	}
}

func stopRunForCheckpoint(t *testing.T, dir string) string {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 1,
		Config: agent.Config{ModelCallTimeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopping := &stopsAt{at: 2, cancel: cancel}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(stopping), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir})
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("stopped run: %v", err)
	}
	checkpoints, _ := filepath.Glob(filepath.Join(dir, "*.partial.json"))
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %v, want 1", checkpoints)
	}
	return checkpoints[0]
}

func assertWebCheckpointLocked(t *testing.T, dir, cp string) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if !webCheckpointLocked(root, filepath.Base(cp)) {
		t.Error("webCheckpointLocked = false while locked")
	}
	if _, _, busy, err := webCheckpointLock(root, filepath.Base(cp)); !busy || err != nil {
		t.Errorf("webCheckpointLock while locked = busy:%v err:%v; want busy:true err:nil", busy, err)
	}
}

func TestResumeRefusesLockedCheckpointAndReleasesOnStop(t *testing.T) {
	dir := t.TempDir()
	cp := stopRunForCheckpoint(t, dir)

	// After an in-process cancelled run returns, its lock must already be
	// released so /resume and drsh serve see it immediately as stopped.
	if replay.CheckpointLocked(cp) {
		t.Fatal("checkpoint still locked after cancelled run returned")
	}
	sessions, err := ui.Sessions(dir, replay.CheckpointLocked)
	if err != nil || len(sessions) != 1 || !sessions[0].Interrupted || sessions[0].Path != cp {
		t.Fatalf("sessions after stop = %+v, %v; want stopped checkpoint", sessions, err)
	}

	// While another run holds the checkpoint lock, /resume omits it, serve hooks
	// report it busy, and direct --resume refuses it cleanly.
	lk, err := replay.LockCheckpoint(cp)
	if err != nil {
		t.Fatalf("LockCheckpoint: %v", err)
	}
	defer lk.Release()

	if sessions, err := ui.Sessions(dir, replay.CheckpointLocked); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions while locked = %+v, %v; want empty", sessions, err)
	}
	assertWebCheckpointLocked(t, dir, cp)
	var queries []string
	if _, err := runCLI(t, dir, handedPlan{mu: &sync.Mutex{}, queries: &queries}, "--resume", cp, "--jsonl", "--reports", dir); !errors.Is(err, replay.ErrCheckpointLocked) {
		t.Fatalf("--resume while locked = %v, want ErrCheckpointLocked", err)
	}

	// Releasing the lock lets --resume finish and clean up both files.
	lk.Release()
	if _, err := runCLI(t, dir, handedPlan{mu: &sync.Mutex{}, queries: &queries}, "--resume", cp, "--jsonl", "--reports", dir); err != nil {
		t.Fatalf("--resume after unlock: %v", err)
	}
	if _, err := os.Stat(checkpointLockPath(cp)); err == nil {
		t.Error("completed resume left companion lock file")
	}
}

// startServeWithDone launches a directory-backed web.Server on httptest.Server
// wrapping run so each run's JSONL output and completion are observable and
// the server and its os.Root are cleanly closed before TempDir cleanup.
func startServeWithDone(t *testing.T, reports string, load func() (Deps, error), run web.RunFunc) (baseURL string, waitDone func() string) {
	t.Helper()
	var mu sync.Mutex
	var buf bytes.Buffer
	done := make(chan struct{}, 1)
	wrapped := func(ctx context.Context, r web.Request, w io.Writer) {
		defer func() { done <- struct{}{} }()
		run(ctx, r, io.MultiWriter(w, &lockedWriter{mu: &mu, w: &buf}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	talks := newWebTalks(load, reports, io.Discard)
	s, closeRoot, err := web.NewDir(ctx, reports, wrapped, web.Hooks{
		Ask:        talks.ask,
		Chat:       talks.turns,
		LastAsked:  ui.LastAsked,
		RunFilters: web.RunFilters{Modes: depthTiers(), Confidences: listConfidences},
		RunID:      webRunID,
		Edit:       talks.edit,
		Active:     talks.active,
		Delete:     talks.delete,
		Locked:     webCheckpointLocked,
		Lock:       webCheckpointLock,
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	srv := newChatServer(s.Handler())
	t.Cleanup(func() {
		cancel()
		srv.Close()
		_ = closeRoot()
	})
	return srv.URL, func() string {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for web run to complete")
		}
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func assertNotExist(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Stat(%s) = %v, want os.ErrNotExist", filepath.Base(p), err)
		}
	}
}

func checkpointLockPath(p string) string {
	return filepath.Join(filepath.Dir(p), replay.CheckpointLockName(filepath.Base(p)))
}

func replaceReportsWithLockedCopy(t *testing.T, reports, moved, name, body string) (replCP string, release func()) {
	t.Helper()
	if err := os.Rename(reports, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	replCP = filepath.Join(reports, name)
	if err := os.WriteFile(replCP, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	lk, err := replay.LockCheckpoint(replCP)
	if err != nil {
		t.Fatal(err)
	}
	return replCP, lk.Release
}

func assertDeleteConflict(t *testing.T, baseURL, name, origCP string) {
	t.Helper()
	origLock, err := replay.LockCheckpoint(origCP)
	if err != nil {
		t.Fatal(err)
	}
	defer origLock.Release()
	delReq, err := http.NewRequest(http.MethodDelete, baseURL+"/api/runs/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusConflict {
		t.Fatalf("DELETE after dir replacement = %d, want 409", delResp.StatusCode)
	}
	if _, err := os.Stat(origCP); err != nil {
		t.Fatalf("locked checkpoint in original directory was deleted: %v", err)
	}
}

// swapOnSummarize wraps handedPlan and invokes onSummarize right before export
// runs (after POST /api/run has accepted the resume and searches finished).
type swapOnSummarize struct {
	handedPlan
	report      string
	err         error
	onSummarize func()
}

func (s swapOnSummarize) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	if s.onSummarize != nil {
		s.onSummarize()
	}
	if s.err != nil {
		return nil, s.err
	}
	return &agent.Summary{Report: s.report, Executive: s.report}, nil
}

// If the reports directory path is moved and replaced while serve is running,
// serve's lock probe, DELETE, missing-checkpoint check, and a real web resume
// (even when the directory swaps mid-run right before export!) all stay bound
// to serve's open os.Root: replacement files stay untouched and the same
// server serves the finished report.
func TestServeLockFollowsOpenRootAfterDirReplacement(t *testing.T) {
	parent := t.TempDir()
	reports := filepath.Join(parent, "reports")
	if err := os.MkdirAll(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	movable(t, reports)
	cp := stopRunForCheckpoint(t, reports)
	name := filepath.Base(cp)
	otherName := "other.1234.partial.json"
	if err := os.WriteFile(filepath.Join(reports, otherName), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "reports-moved")
	replBody := `{"version":1,"question":"replacement active run","plan":[{"id":"1","name":"R"}]}`

	var queries []string
	var replCP string
	var releaseRepl func()
	var swapOnce sync.Once
	reportBody := "resumed report written to open root"
	cfg := config.Config{DataFile: filepath.Join(parent, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	load := func() (Deps, error) {
		a := swapOnSummarize{
			handedPlan: handedPlan{mu: &sync.Mutex{}, queries: &queries},
			report:     reportBody,
			onSummarize: func() {
				swapOnce.Do(func() {
					replCP, releaseRepl = replaceReportsWithLockedCopy(t, reports, moved, name, replBody)
				})
			},
		}
		return Deps{Assistant: always(a), Config: cfg}, nil
	}
	baseURL, waitDone := startServeWithDone(t, reports, load, webRun(load, reports, io.Discard))
	t.Cleanup(func() {
		if releaseRepl != nil {
			releaseRepl()
		}
	})

	// Part 1: while the checkpoint is locked, DELETE returns 409 and leaves it.
	assertDeleteConflict(t, baseURL, name, cp)

	// Part 2: POST resume for a checkpoint absent from serve's open root fails
	// with 404 before launch.
	assertPostStatus(t, baseURL, `{"resume":"missing.cd34.partial.json"}`, http.StatusNotFound)

	// Part 3: POST resume succeeds; Summarize swaps reports -> moved mid-run
	// right before export. Artifacts must land in serve's open root (moved),
	// the replacement dir's checkpoint/lock stay untouched, and the same server
	// serves the completed report.
	assertPostStatus(t, baseURL, `{"resume":"`+name+`"}`, http.StatusAccepted)
	out := waitDone()
	jsonName := doneArtifactJSON(t, out)
	checkMovedArtifacts(t, moved, lastDone(t, out).Artifacts)

	origCP := filepath.Join(moved, name)
	assertNotExist(t, origCP, checkpointLockPath(origCP))
	assertReplacementUntouched(t, reports, replCP, replBody, jsonName)
	assertReportServed(t, baseURL, jsonName, reportBody)
	assertAskAndEditRejectAfterSwap(t, baseURL, reports, jsonName)

	// Part 4: after the swap, DELETE of a locked original checkpoint in moved
	// still returns 409, and a checkpoint present only in the replacement dir
	// is rejected with 404 before launch and left intact.
	assertDeleteConflict(t, baseURL, otherName, filepath.Join(moved, otherName))
	onlyRepl := filepath.Join(reports, "only-repl.ef56.partial.json")
	if err := os.WriteFile(onlyRepl, []byte(replBody), 0o644); err != nil {
		t.Fatal(err)
	}
	assertPostStatus(t, baseURL, `{"resume":"only-repl.ef56.partial.json"}`, http.StatusNotFound)
	if got, err := os.ReadFile(onlyRepl); err != nil || string(got) != replBody {
		t.Fatalf("replacement-only checkpoint modified or removed: %q, %v", got, err)
	}
}

func assertReplacementUntouched(t *testing.T, replDir, replCP, replBody, jsonName string) {
	t.Helper()
	if got, err := os.ReadFile(replCP); err != nil || string(got) != replBody {
		t.Fatalf("replacement checkpoint modified or removed: %q, %v", got, err)
	}
	if !replay.CheckpointLocked(replCP) {
		t.Fatal("replacement checkpoint's lock was disturbed")
	}
	if _, err := os.Stat(filepath.Join(replDir, jsonName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("export leaked %s into replacement directory: Stat = %v", jsonName, err)
	}
}

func assertReportServed(t *testing.T, baseURL, jsonName, wantText string) {
	t.Helper()
	resp, err := http.Get(baseURL + "/api/report/" + url.PathEscape(jsonName))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), wantText) {
		t.Fatalf("GET /api/report/%s = %d %q, want 200 containing %q", jsonName, resp.StatusCode, string(body), wantText)
	}
	rev, err := http.Get(baseURL + "/api/revision/" + url.PathEscape(jsonName))
	if err != nil {
		t.Fatal(err)
	}
	_ = rev.Body.Close()
	if rev.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/revision/%s = %d, want 200", jsonName, rev.StatusCode)
	}
}

// After a reports-directory swap, Ask and Edit must reject requests with 409
// rather than reading or mutating a same-named report in the replacement dir.
func assertAskAndEditRejectAfterSwap(t *testing.T, baseURL, replDir, jsonName string) {
	t.Helper()
	replReport := filepath.Join(replDir, jsonName)
	replJSON := `{"version":"1","question":"replacement","report":"replacement report"}`
	if err := os.MkdirAll(filepath.Dir(replReport), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replReport, []byte(replJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	askResp, err := http.Post(baseURL+"/api/ask", "application/json",
		strings.NewReader(`{"run":"`+jsonName+`","question":"what changed?"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = askResp.Body.Close()
	if askResp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /api/ask after dir swap = %d, want 409", askResp.StatusCode)
	}
	editResp, err := http.Post(baseURL+"/api/edit", "application/json",
		strings.NewReader(`{"run":"`+jsonName+`","action":"undo"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = editResp.Body.Close()
	if editResp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /api/edit after dir swap = %d, want 409", editResp.StatusCode)
	}
	if got, err := os.ReadFile(replReport); err != nil || string(got) != replJSON {
		t.Fatalf("replacement report modified: %q, %v", got, err)
	}
	if _, err := os.Stat(ui.EditsPath(replReport)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("edit wrote to replacement dir: Stat = %v, want os.ErrNotExist", err)
	}
}

// When a web resume ends incomplete after the reports directory path has been
// swapped out from under serve, neither done.checkpoint nor the error hint may
// point at the stale original path (which now holds a replacement checkpoint).
func TestServeRetainedCheckpointAfterDirSwapOmitsStalePath(t *testing.T) {
	parent := t.TempDir()
	reports := filepath.Join(parent, "reports")
	if err := os.MkdirAll(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	movable(t, reports)
	cp := stopRunForCheckpoint(t, reports)
	name := filepath.Base(cp)
	moved := filepath.Join(parent, "reports-moved")
	replBody := `{"version":1,"question":"replacement active run","plan":[{"id":"1","name":"R"}]}`

	var queries []string
	var replCP string
	var releaseRepl func()
	var swapOnce sync.Once
	cfg := config.Config{DataFile: filepath.Join(parent, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	load := func() (Deps, error) {
		a := swapOnSummarize{
			handedPlan: handedPlan{mu: &sync.Mutex{}, queries: &queries},
			err:        errors.New("summarizer failed"),
			onSummarize: func() {
				swapOnce.Do(func() {
					replCP, releaseRepl = replaceReportsWithLockedCopy(t, reports, moved, name, replBody)
				})
			},
		}
		return Deps{Assistant: always(a), Config: cfg}, nil
	}
	baseURL, waitDone := startServeWithDone(t, reports, load, webRun(load, reports, io.Discard))
	t.Cleanup(func() {
		if releaseRepl != nil {
			releaseRepl()
		}
	})

	assertPostStatus(t, baseURL, `{"resume":"`+name+`"}`, http.StatusAccepted)
	ev := doneEventFromJSONL(t, waitDone())
	if ev.Status != "incomplete" {
		t.Fatalf("done status = %q, want incomplete (detail=%q)", ev.Status, ev.Detail)
	}
	if ev.Checkpoint != "" {
		t.Errorf("done.checkpoint = %q after dir swap, want empty", ev.Checkpoint)
	}
	if strings.Contains(ev.Detail, "drsh --resume") || strings.Contains(ev.Detail, filepath.Join(reports, name)) {
		t.Errorf("done.detail leaked stale resume command/path: %q", ev.Detail)
	}
	if !strings.Contains(ev.Detail, "resume it from the page") {
		t.Errorf("done.detail = %q, want hint to resume from the page", ev.Detail)
	}
	if _, err := os.Stat(filepath.Join(moved, name)); err != nil {
		t.Errorf("original checkpoint in moved dir missing: %v", err)
	}
	if got, err := os.ReadFile(replCP); err != nil || string(got) != replBody || !replay.CheckpointLocked(replCP) {
		t.Errorf("replacement checkpoint or lock disturbed: body=%q err=%v locked=%v", got, err, replay.CheckpointLocked(replCP))
	}
}

func doneEventFromJSONL(t *testing.T, jsonl string) ui.Event {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(jsonl), "\n") {
		var ev ui.Event
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == ui.Done {
			return ev
		}
	}
	t.Fatalf("no done event in:\n%s", jsonl)
	return ui.Event{}
}

// When a checkpoint's companion lock file cannot be opened (probe error), both
// /resume (ui.Sessions) and drsh serve (/api/runs) fail closed and omit it.
func TestUnreadableLockOmittedFromBothPickers(t *testing.T) {
	dir := t.TempDir()
	cp := stopRunForCheckpoint(t, dir)
	name := filepath.Base(cp)
	lockPath := checkpointLockPath(cp)
	_ = os.Remove(lockPath)
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if sessions, err := ui.Sessions(dir, replay.CheckpointLocked); err != nil || len(sessions) != 0 {
		t.Fatalf("Sessions with unreadable lock = %+v, %v; want empty", sessions, err)
	}
	load := func() (Deps, error) { return Deps{}, nil }
	baseURL, _ := startServeWithDone(t, dir, load, func(context.Context, web.Request, io.Writer) {})
	resp, err := http.Get(baseURL + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(body), name) {
		t.Fatalf("GET /api/runs listed checkpoint with unreadable lock: %s", body)
	}
}

func assertServeRejectsSymlink(t *testing.T, dir, activeName, aliasName string) {
	t.Helper()
	load := func() (Deps, error) { return Deps{}, nil }
	baseURL, _ := startServeWithDone(t, dir, load, func(context.Context, web.Request, io.Writer) {})
	runsResp, err := http.Get(baseURL + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	runsBody, _ := io.ReadAll(runsResp.Body)
	_ = runsResp.Body.Close()
	if strings.Contains(string(runsBody), aliasName) || strings.Contains(string(runsBody), activeName) {
		t.Fatalf("GET /api/runs listed active or symlink checkpoint: %s", runsBody)
	}
	assertPostStatus(t, baseURL, `{"resume":"`+aliasName+`"}`, http.StatusBadRequest)
	delReq, err := http.NewRequest(http.MethodDelete, baseURL+"/api/runs/"+aliasName, nil)
	if err != nil {
		t.Fatal(err)
	}
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("DELETE symlink checkpoint = %d, want 400", delResp.StatusCode)
	}
}

// A same-directory symlink pointing to an active checkpoint must not appear as
// stopped in /resume or drsh serve and must be rejected by direct CLI resume,
// POST /api/run, and DELETE /api/runs/{name}, leaving the live checkpoint and
// its lock intact.
func TestSymlinkCheckpointRejectedEverywhere(t *testing.T) {
	dir := t.TempDir()
	cp := stopRunForCheckpoint(t, dir)
	activeName := filepath.Base(cp)
	aliasName := "alias.cd34.partial.json"
	aliasPath := filepath.Join(dir, aliasName)
	if err := os.Symlink(activeName, aliasPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows: %v", err)
		}
		t.Fatal(err)
	}
	lk, err := replay.LockCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()

	if sessions, err := ui.Sessions(dir, replay.CheckpointLocked); err != nil || len(sessions) != 0 {
		t.Fatalf("Sessions with active + symlink = %+v, %v; want empty", sessions, err)
	}
	var queries []string
	if _, err := runCLI(t, dir, handedPlan{mu: &sync.Mutex{}, queries: &queries}, "--resume", aliasPath, "--jsonl", "--reports", dir); !errors.Is(err, replay.ErrCheckpointSymlink) {
		t.Fatalf("CLI --resume symlink = %v, want ErrCheckpointSymlink", err)
	}
	assertServeRejectsSymlink(t, dir, activeName, aliasName)
	if !replay.CheckpointLocked(cp) {
		t.Fatal("active checkpoint lock disturbed")
	}
	if _, err := os.Stat(cp); err != nil {
		t.Fatalf("active checkpoint removed: %v", err)
	}
}

func assertPostStatus(t *testing.T, baseURL, body string, want int) {
	t.Helper()
	resp, err := http.Post(baseURL+"/api/run", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("POST /api/run %s = %d, want %d", body, resp.StatusCode, want)
	}
}

func doneArtifactJSON(t *testing.T, jsonl string) string {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(jsonl), "\n") {
		var ev ui.Event
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == ui.Done {
			if ev.Status != "complete" {
				t.Fatalf("done status = %q, want complete:\n%s", ev.Status, jsonl)
			}
			for _, a := range ev.Artifacts {
				if strings.HasSuffix(a, ".json") {
					// By its name in the reports directory, as the page
					// names it: "<stem>/<stem>.json".
					return ui.RunName(a)
				}
			}
		}
	}
	t.Fatalf("no complete done event with .json artifact in:\n%s", jsonl)
	return ""
}

// A resume launched through drsh serve acquires the checkpoint lock
// synchronously, transfers ownership to the in-process --resume command,
// cleans up both checkpoint and lock on completion, and serves the finished
// report from the same server.
func TestWebResumeTransfersHeldLockToRecorder(t *testing.T) {
	dir := t.TempDir()
	cp := stopRunForCheckpoint(t, dir)
	name := filepath.Base(cp)

	var queries []string
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	load := func() (Deps, error) {
		return Deps{Assistant: always(handedPlan{mu: &sync.Mutex{}, queries: &queries}), Config: cfg}, nil
	}
	baseURL, waitDone := startServeWithDone(t, dir, load, webRun(load, dir, io.Discard))

	assertPostStatus(t, baseURL, `{"resume":"`+name+`"}`, http.StatusAccepted)
	out := waitDone()
	jsonName := doneArtifactJSON(t, out)
	assertNotExist(t, cp, checkpointLockPath(cp))

	resp, err := http.Get(baseURL + "/api/report/" + url.PathEscape(jsonName))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/report/%s = %d, want 200", jsonName, resp.StatusCode)
	}
}

// savedBeside checks that a run's done line (in out) names files saved as
// stem-2, and that the report already at stem is untouched.
func savedBeside(t *testing.T, out, stem string) {
	t.Helper()
	// In a folder of its own: the earlier run's flat files took the stem.
	folder := filepath.Join(stem+"-2", filepath.Base(stem)+"-2")
	if !strings.Contains(out, strconv.Quote(folder+".md")) || !strings.Contains(out, strconv.Quote(folder+".json")) {
		t.Errorf("done does not name the run's %s-2 files:\n%s", stem, out)
	}
	if data, _ := os.ReadFile(stem + ".md"); string(data) != "{}" {
		t.Error("the run wrote over the report saved before it")
	}
}

// fakeProvider is an OpenAI-compatible endpoint that answers every request
// with answer(n), n counting from 1, and keeps each request body.
func fakeProvider(t *testing.T, answer func(n int) string) (url string, bodies *[]string) {
	t.Helper()
	var mu sync.Mutex
	bodies = &[]string{}
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		*bodies = append(*bodies, string(b))
		n := len(*bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": answer(n)}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, bodies
}

// askRun writes a finished run's sidecar and returns the command that asks
// about it, against the provider at url.
func askRun(t *testing.T, url string, in string, args ...string) (*bytes.Buffer, error) {
	t.Helper()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast.",
		Pages: map[string]string{"https://a.example/acme": "Acme costs 12 euros."}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
		OpenAIModel: "test", ChatInstructions: "answer from the run", ModelCallTimeout: 5 * time.Second}}}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(in))
	cmd.SetArgs(append([]string{"ask", path, "--no-color"}, args...))
	return &out, cmd.Execute()
}

// A finished run is asked about without researching again: the answer comes
// from a model that is given the run's report and reads its pages.
func TestAskAnswersFromARun(t *testing.T) {
	url, bodies := fakeProvider(t, func(int) string { return "It costs 12 euros." })
	out, err := askRun(t, url, "", "-p", "How much is it?")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if !strings.Contains(out.String(), "It costs 12 euros.") {
		t.Errorf("output = %q", out)
	}
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "Is Acme worth it?") || !strings.Contains((*bodies)[0], "How much is it?") {
		t.Errorf("the request lacks the run or the question: %v", *bodies)
	}
}

// Without -p the questions are read one per line, and each carries the
// conversation so far: "and in dollars?" means nothing on its own.
func TestAskReadsQuestionsUntilEOF(t *testing.T) {
	url, bodies := fakeProvider(t, func(n int) string { return "answer " + strconv.Itoa(n) })
	out, err := askRun(t, url, "How much is it?\nAnd in dollars?\n\nnot asked\n")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if len(*bodies) != 2 {
		t.Fatalf("%d requests, want two: an empty line ends the conversation", len(*bodies))
	}
	if second := (*bodies)[1]; !strings.Contains(second, "How much is it?") || !strings.Contains(second, "answer 1") {
		t.Errorf("the second question does not carry the first turn: %s", second)
	}
	if !strings.Contains(out.String(), "answer 1") || !strings.Contains(out.String(), "answer 2") {
		t.Errorf("output = %q", out)
	}
}

// A file that is not a run's .json (corrupt JSON, plan, clarifying questions,
// answers, or an arbitrary object) is refused before any model is asked.
func TestAskRefusesWhatIsNotARun(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"notes.json":        "not json",
		"plan.json":         `{"question":"How do tide pools recover after storms?","depth":{"key":"standard","label":"Standard"},"sub_topics":[{"name":"Barnacles"}],"report":{"format":"brief"}}`,
		"plan-refined.json": `{"question":"How do tide pools recover after storms?","sub_topics":[{"name":"Barnacles"}]}`,
		"questions.json":    `{"questions":[{"id":"q1","text":"Which coast?"}],"answers":[]}`,
		"answers.json":      `{"questions":[],"answers":[{"question":"Which coast?","answer":"Pacific"}]}`,
		"arbitrary.json":    `{}`,
	}
	for name, body := range cases {
		bad := filepath.Join(dir, name)
		if err := os.WriteFile(bad, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"ask", bad, "-p", "q"})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "not a run's .json") {
			t.Errorf("ask %s: err = %v, want not a run's .json", name, err)
		}
	}
}

// A question from the page is about a run in the serve's reports directory,
// and carries the conversation the page shows.
func TestWebAskCarriesTheConversation(t *testing.T) {
	url, bodies := fakeProvider(t, func(int) string { return "In dollars, 13." })
	dir := t.TempDir()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, dir)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
		OpenAIModel: "test", ModelCallTimeout: 5 * time.Second}}}
	got, _, _, err := newWebTalks(func() (Deps, error) { return deps, nil }, dir, io.Discard).ask(context.Background(),
		filepath.Base(path), []web.Turn{{Question: "How much?", Answer: "12 euros"}}, nil, "", "And in dollars?")
	if err != nil || got != "In dollars, 13." {
		t.Fatalf("webAsk = %q, %v", got, err)
	}
	if b := (*bodies)[0]; !strings.Contains(b, "Is Acme worth it?") || !strings.Contains(b, "12 euros") || !strings.Contains(b, "And in dollars?") {
		t.Errorf("the request lacks the run, the earlier turn or the question: %s", b)
	}
}

// scopingStub is the stub whose search can be confined to a domain list; every
// domain passes the preflight.
type scopingStub struct {
	stub
	scoped *[]string
}

func (s scopingStub) CheckDomains(_ context.Context, domains []string) ([]agent.DomainCheck, error) {
	out := make([]agent.DomainCheck, len(domains))
	for i, d := range domains {
		out[i] = agent.DomainCheck{Domain: d, Status: "ok", Pages: 1, Chars: 500, Sample: "https://" + d + "/"}
	}
	return out, nil
}

func (s scopingStub) ScopeTo(domains []string) { *s.scoped = domains }

// --domains reaches the search, through the recorder that wraps it, and the
// trace keeps it so a resumed run searches the same sites.
func TestDomainsScopeTheRunAndAreTraced(t *testing.T) {
	dir := t.TempDir()
	var scoped []string
	if _, err := runCLI(t, dir, scopingStub{scoped: &scoped}, "-p", "q", "--silent", "--trace", "--reports", dir, "--domains", "https://www.Go.dev/doc,pkg.go.dev"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"go.dev", "pkg.go.dev"}; !slices.Equal(scoped, want) {
		t.Errorf("scoped to %v, want %v", scoped, want)
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces = %v", traces)
	}
	tr, err := replay.Load(traces[0])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tr.Domains, scoped) {
		t.Errorf("trace domains = %v, want %v", tr.Domains, scoped)
	}
}

// A resumed run checks and searches the sites its checkpoint was made on.
func TestResumeKeepsTheDomains(t *testing.T) {
	dir := t.TempDir()
	cp := filepath.Join(dir, "q.abc.partial.json")
	b, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Plan: []agent.SubTopic{{ID: "1", Name: "A"}}, Domains: []string{"go.dev"}})
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var scoped []string
	if _, err := runCLI(t, dir, scopingStub{scoped: &scoped}, "--resume", cp, "--silent", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(scoped, []string{"go.dev"}) {
		t.Errorf("resumed run scoped to %v, want go.dev", scoped)
	}
}

// A private host in the list is refused before any model call is made.
func TestPrivateDomainIsRejected(t *testing.T) {
	var scoped []string
	_, err := runCLI(t, t.TempDir(), scopingStub{scoped: &scoped}, "-p", "q", "--silent", "--domains", "go.dev,localhost")
	if err == nil || !strings.Contains(err.Error(), "localhost") {
		t.Fatalf("err = %v, want localhost refused", err)
	}
	if scoped != nil {
		t.Errorf("the run went on to scope %v", scoped)
	}
}

// An edited plan carries its own list, as it carries its own depth.
func TestDomainsAndPlanAreExclusive(t *testing.T) {
	if _, err := runCLI(t, t.TempDir(), stub{}, "--plan", "x.json", "--domains", "go.dev"); err == nil {
		t.Error("--plan with --domains was accepted")
	}
}

func TestWebArgsPassDomains(t *testing.T) {
	args, _, _ := webArgs(web.Request{Question: "q", Domains: []string{"go.dev", "pkg.go.dev"}}, "reports", config.Config{})
	if !slices.Contains(args, "--domains=go.dev,pkg.go.dev") {
		t.Errorf("args = %v, want --domains", args)
	}
}

func TestDoctorRefusesABadDomainList(t *testing.T) {
	_, err := runCLI(t, t.TempDir(), stub{}, "doctor", "--domains", "127.0.0.1")
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("err = %v, want the private address refused", err)
	}
}

// skillDir is the agent skill shipped from the repo root (skills/), which
// agents follow to drive the binary.
var skillDir = filepath.Join("..", "..", "skills", "deep-research")

// skillFrontmatter returns the single-line `key: value` fields of SKILL.md.
func skillFrontmatter(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(raw), "---\n", 3)
	if len(parts) < 3 || parts[0] != "" {
		t.Fatal("SKILL.md does not start with a --- frontmatter block")
	}
	fields := map[string]string{}
	for _, line := range strings.Split(parts[1], "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			fields[k] = strings.TrimSpace(v)
		}
	}
	return fields
}

// TestSkillFrontmatterFollowsTheSpec pins the Agent Skills rules a loader
// enforces: a name that differs from its directory, or a description over
// 1024 characters, is refused or truncated by some agents and never shows
// up as an error here.
func TestSkillFrontmatterFollowsTheSpec(t *testing.T) {
	f := skillFrontmatter(t)
	if f["name"] != filepath.Base(skillDir) {
		t.Errorf("name = %q, want the directory name %q", f["name"], filepath.Base(skillDir))
	}
	if n := len(f["description"]); n == 0 || n > 1024 {
		t.Errorf("description is %d characters, want 1-1024", n)
	}
	if n := len(f["compatibility"]); n > 500 {
		t.Errorf("compatibility is %d characters, want at most 500", n)
	}
	// claude.ai and the Skills API refuse a skill with any other field.
	allowed := []string{"name", "description", "license", "compatibility", "metadata", "allowed-tools"}
	for k := range f {
		if !slices.Contains(allowed, k) {
			t.Errorf("frontmatter field %q is not in the Agent Skills spec", k)
		}
	}
}

// TestSkillFlagsExist keeps the skill from teaching agents a flag the CLI
// no longer has: a renamed flag would fail every run an agent starts from
// it, and nothing else reads the skill's Markdown.
func TestSkillFlagsExist(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(skillDir, "*", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, filepath.Join(skillDir, "SKILL.md"))
	root := New(func() (Deps, error) { return Deps{}, nil })
	// main sets Version, which is what gives the binary --version.
	root.Version = "test"
	root.InitDefaultVersionFlag()
	flag := regexp.MustCompile("(?:^|[\\s`(])--([a-z][a-z0-9-]*)")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range flag.FindAllStringSubmatch(string(raw), -1) {
			if !hasFlag(root, m[1]) {
				t.Errorf("%s mentions --%s, which no command defines", filepath.Base(path), m[1])
			}
		}
	}
}

// TestSkillListsEveryRefusedFlag keeps the skill's lists of what --plan and
// --resume refuse equal to the CLI's. The lists had fallen behind it, so an
// agent following them put --domains on a --plan run, which failed.
func TestSkillListsEveryRefusedFlag(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	skill := strings.Join(strings.Fields(string(raw)), " ")
	root := New(func() (Deps, error) { return Deps{}, nil })
	for _, tc := range []struct {
		list  string   // what the skill's list follows, up to its full stop
		flags []string // the flags it is about
	}{
		{"so it takes no ", []string{"plan"}},
		{"so `--resume` and `--resume-latest` take no ", []string{"resume", "resume-latest"}},
	} {
		_, rest, ok := strings.Cut(skill, tc.list)
		if !ok {
			t.Errorf("SKILL.md has no list after %q", tc.list)
			continue
		}
		list, _, _ := strings.Cut(rest, ".")
		var listed []string
		for _, m := range regexp.MustCompile("`--([a-z-]+)`").FindAllStringSubmatch(list, -1) {
			listed = append(listed, m[1])
		}
		slices.Sort(listed)
		for _, name := range tc.flags {
			// The other flags of the same list are its subject, not in it.
			want := slices.DeleteFunc(refusedBeside(root, name), func(f string) bool { return slices.Contains(tc.flags, f) })
			if !slices.Equal(listed, want) {
				t.Errorf("SKILL.md lists as refused beside --%s:\n%v\nthe CLI refuses:\n%v", name, listed, want)
			}
		}
	}
}

// refusedBeside is the flags cobra refuses beside name, sorted, whichever of
// the two the exclusion was declared under.
func refusedBeside(root *cobra.Command, name string) []string {
	var out []string
	for _, group := range root.Flags().Lookup(name).Annotations["cobra_annotation_mutually_exclusive"] {
		for _, f := range strings.Fields(group) {
			if f != name {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// hasFlag reports whether the root command or any subcommand, at any
// depth, defines name, as its own flag or one its subcommands inherit
// (drsh kb's --json and --reports).
func hasFlag(c *cobra.Command, name string) bool {
	if c.Flags().Lookup(name) != nil || c.PersistentFlags().Lookup(name) != nil {
		return true
	}
	return slices.ContainsFunc(c.Commands(), func(sub *cobra.Command) bool { return hasFlag(sub, name) })
}

// serve opens the page with whatever opens a URL where it runs, and with
// nothing where nothing could show it.
func TestBrowserCommand(t *testing.T) {
	const url = "http://localhost:7777"
	found := func(string) (string, error) { return "/usr/bin/wslview", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	for _, tc := range []struct {
		name string
		goos string
		env  map[string]string
		look func(string) (string, error)
		want []string
	}{
		{"macOS", "darwin", nil, missing, []string{"open", url}},
		{"Windows", "windows", nil, missing, []string{"rundll32", "url.dll,FileProtocolHandler", url}},
		{"Linux desktop", "linux", map[string]string{"DISPLAY": ":0"}, missing, []string{"xdg-open", url}},
		{"Wayland", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, missing, []string{"xdg-open", url}},
		{"SSH session", "linux", nil, missing, nil},
		{"WSL with wslu", "linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, found, []string{"wslview", url}},
		{"WSL without wslu", "linux", map[string]string{"WSL_INTEROP": "/run/WSL/1_interop"}, missing, []string{"explorer.exe", url}},
		{"BROWSER first of a list", "linux", map[string]string{"BROWSER": "firefox:chromium"}, missing, []string{"firefox", url}},
		// Taken whole as a program's name, these opened nothing.
		{"BROWSER with %s", "linux", map[string]string{"BROWSER": "firefox %s"}, missing, []string{"firefox", url}},
		{"BROWSER with flags", "linux", map[string]string{"BROWSER": "firefox --new-window"}, missing, []string{"firefox", "--new-window", url}},
		{"BROWSER a Windows path", "windows", map[string]string{"BROWSER": `C:\Program Files\Mozilla Firefox\firefox.exe`}, found,
			[]string{`C:\Program Files\Mozilla Firefox\firefox.exe`, url}},
		{"FreeBSD desktop", "freebsd", nil, missing, []string{"xdg-open", url}},
	} {
		name, args := browserCommand(tc.goos, func(k string) string { return tc.env[k] }, tc.look, url)
		var got []string
		if name != "" {
			got = append([]string{name}, args...)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A browser that cannot be opened leaves serve running and says where the
// page is.
func TestOpenPageFailureNamesTheURL(t *testing.T) {
	saved := openBrowser
	t.Cleanup(func() { openBrowser = saved })
	for _, tc := range []struct {
		opened bool
		err    error
		want   string
	}{
		{true, nil, ""},
		{false, nil, "  no display to open a browser on; open http://localhost:1\n"},
		{false, errors.New("exec: \"xdg-open\": not found"), "  could not open a browser (exec: \"xdg-open\": not found); open http://localhost:1\n"},
	} {
		openBrowser = func(string) (bool, error) { return tc.opened, tc.err }
		var log strings.Builder
		openPage("http://localhost:1", &log)
		if log.String() != tc.want {
			t.Errorf("logged %q, want %q", log.String(), tc.want)
		}
	}
}

// planCounter is the stub counting its planner calls.
type planCounter struct {
	stub
	plans *int
}

func (p planCounter) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	*p.plans++
	return p.stub.Plan(ctx, q, b, r)
}

// An instant run answers from a web search; with search off the model
// would write the findings it then answers from, unchecked.
func TestInstantRefusesARunWithSearchOff(t *testing.T) {
	_, err := runCLI(t, t.TempDir(), stub{}, "-p", "q", "--mode", "instant", "--silent", "--reports", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "search is off") {
		t.Errorf("instant run with search off: %v, want it refused", err)
	}
}

// --mode instant on its own makes no planner call: the plan is the question,
// and the stream says the plan is instant.
func TestInstantRunMakesNoPlannerCall(t *testing.T) {
	dir := t.TempDir()
	var plans int
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
		Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(planCounter{plans: &plans}), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--mode", "instant", "--jsonl", "--reports", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("instant run: %v", err)
	}
	if plans != 0 || !strings.Contains(out.String(), `"instant":true`) {
		t.Errorf("planner calls %d, stream with instant plan %v; want none and an instant plan",
			plans, strings.Contains(out.String(), `"instant":true`))
	}
}

// A flag instant holds at its least is said to be ignored, and the run goes
// on without it.
func TestInstantRunWarnsOfAnIgnoredFlagAndRuns(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
		Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(stub{}), Config: cfg}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--mode", "instant", "--format", "detailed", "--jsonl", "--reports", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("instant run: %v", err)
	}
	if n := strings.Count(errOut.String(), "ignoring --format\n"); n != 1 {
		t.Errorf("--format named as ignored %d times, want once: %q", n, errOut.String())
	}
	if !strings.Contains(out.String(), `"instant":true`) {
		t.Errorf("no instant plan in the stream: %q", out.String())
	}
}

// --mode instant is every option at its least, over the config's values
// and over a flag given beside it, in either order; the flag is said to be
// ignored.
func TestInstantModeHoldsEveryOptionAtItsLeast(t *testing.T) {
	d := Deps{Config: config.Config{SourcesPerTopic: 6, Report: agent.ReportSpec{Format: "detailed"}}}
	for _, args := range [][]string{{"--mode", "instant", "--format", "table"}, {"--format", "table", "--mode", "instant"}} {
		cmd := New(func() (Deps, error) { return d, nil })
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		rs := runSettings(cmd, d)
		if !rs.Instant() || rs.Report.Format != "brief" || rs.Sources != 2 || rs.SubTopics != 1 || !rs.NoFollowUps || !rs.NoClarify {
			t.Errorf("%v: settings %+v", args, rs)
		}
		var errOut bytes.Buffer
		cmd.SetErr(&errOut)
		warnInstantIgnores(cmd, Deps{Config: config.Config{Config: agent.Config{SearXNGURL: "http://x"}}}, start{})
		if !strings.Contains(errOut.String(), "ignoring --format") {
			t.Errorf("%v: no word that --format is ignored: %q", args, errOut.String())
		}
	}
	cmd := New(func() (Deps, error) { return d, nil })
	if rs := runSettings(cmd, d); rs.Instant() || rs.Sources != 6 || rs.Report.Format != "detailed" {
		t.Errorf("without --mode instant the config's settings changed: %+v", rs)
	}
}

// A saved run ends as it ran: the trace's instant bit decides, not the
// tier a replay is asked at, so a checked run is never replayed unchecked.
func TestReplayAtInstantOfACheckedRunStaysChecked(t *testing.T) {
	tr := &replay.Trace{Question: "q", Mode: "quick", Plan: []agent.SubTopic{{Name: "a"}, {Name: "b"}}}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	if err := cmd.ParseFlags([]string{"--replay=x", "--mode=instant"}); err != nil {
		t.Fatal(err)
	}
	plan, _, err := givenPlan(cmd, Deps{}, tr, "")
	if err != nil || plan.Instant || len(plan.SubTopics) != 2 {
		t.Errorf("checked trace replayed at --mode instant: %+v, %v; want it checked, both sub-topics kept", plan, err)
	}
}

// A trace's instant bit reaches the plan a resume or replay runs, and the
// plan's reaches the trace.
func TestTraceCarriesInstant(t *testing.T) {
	tr := &replay.Trace{Question: "q", Plan: []agent.SubTopic{{Name: "q"}}, Instant: true}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	plan, _, err := givenPlan(cmd, Deps{}, tr, "")
	if err != nil || !plan.Instant {
		t.Errorf("plan from an instant trace: %+v, %v", plan, err)
	}
	if !tracedSettings(plan).Instant {
		t.Error("the traced settings lost the plan's instant bit")
	}
}

// toolProvider is fakeProvider for a model that calls tools: each step is
// either the answer's text or a tool call, {name, arguments}.
func toolProvider(t *testing.T, steps ...[2]string) (url string, bodies *[]string) {
	t.Helper()
	var mu sync.Mutex
	bodies = &[]string{}
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		*bodies = append(*bodies, string(b))
		n := len(*bodies)
		mu.Unlock()
		step := steps[min(n, len(steps))-1]
		msg := map[string]any{"role": "assistant", "content": step[1]}
		reason := "stop"
		if step[0] != "" {
			msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
				"id": "call_" + strconv.Itoa(n), "type": "function",
				"function": map[string]any{"name": step[0], "arguments": step[1]}}}}
			reason = "tool_calls"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": reason, "message": msg}}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, bodies
}

// "Cut the first sentence and save it" edits the report and saves it in one
// turn: the diff and the save are shown in the application's words, and the
// revision is written beside the run, which is left as it was.
func TestAskEditsAndSavesTheReport(t *testing.T) {
	url, _ := toolProvider(t,
		[2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is quick."}],"note":"reword"}`},
		[2]string{"save_edit", `{}`},
		[2]string{"", "Done: it now says quick."})
	out, err := askRun(t, url, "", "-p", "Say quick instead of fast and save it")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- Acme is fast.", "+ Acme is quick.", "Proposed an edit; saved revision 1.", "Done: it now says quick."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The diff comes ahead of the reply, which says what it changed.
	if strings.Index(out.String(), "+ Acme is quick.") > strings.Index(out.String(), "Done:") {
		t.Errorf("the diff is under the reply:\n%s", out)
	}
	if strings.Contains(out.String(), "Not saved") {
		t.Errorf("a saved edit is said to be pending:\n%s", out)
	}
}

// The page's conversation keeps its proposal on the server between
// questions, and Apply saves it; the report served is then the revision.
func TestWebEditIsAppliedByTheButton(t *testing.T) {
	url, bodies := toolProvider(t,
		[2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is quick."}]}`},
		[2]string{"", "Here is the edit."})
	dir := t.TempDir()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, dir)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
		OpenAIModel: "test", ModelCallTimeout: 5 * time.Second}}}
	talks := newWebTalks(func() (Deps, error) { return deps, nil }, dir, io.Discard)
	run := filepath.Base(path)
	_, got, _, err := talks.ask(context.Background(), run, nil, nil, "", "Say quick instead")
	page, ok := got.(outcomePage)
	o := page.Outcome
	if err != nil || !ok || !o.Pending || o.Proposal == "" {
		t.Fatalf("ask = %+v, %v; want a pending edit\n%s", got, err, (*bodies)[len(*bodies)-1])
	}
	checkRenderedBlocks(t, page.Blocks)
	// A button shown with another edit than the one pending saves nothing.
	if _, _, err := talks.edit(context.Background(), run, nil, "save", "an older edit"); !errors.Is(err, ui.ErrNotShown) {
		t.Errorf("apply of an edit no longer pending = %v, want ErrNotShown", err)
	}
	if md, _, _, _ := talks.active(nil, run); md != "Acme is fast." {
		t.Errorf("a proposal changed the report served: %q", md)
	}
	if _, _, err := talks.edit(context.Background(), run, nil, "save", o.Proposal); err != nil {
		t.Fatal(err)
	}
	md, info, _, err := talks.active(nil, run)
	if rv, _ := info.(revisionView); err != nil || md != "Acme is quick." || rv.Revision != 1 || rv.MD == "" {
		t.Errorf("after apply: %q %+v %v", md, info, err)
	}
	if _, _, err := talks.edit(context.Background(), run, nil, "save", o.Proposal); err == nil {
		t.Error("apply with nothing pending succeeded")
	}
}

// The page shows a removed line as its words and the added text rendered,
// as the report is.
func checkRenderedBlocks(t *testing.T, b []diffBlock) {
	t.Helper()
	if len(b) != 2 || b[0].Op != "-" || b[0].Text != "Acme is fast." || b[1].HTML != "<p>Acme is quick.</p>\n" {
		t.Errorf("blocks = %+v, want the removed line and the added one rendered", b)
	}
}
