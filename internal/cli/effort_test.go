package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

type effortStub struct {
	stub
	capped []string
}

func (e *effortStub) CapEffort(level string) {
	e.capped = append(e.capped, level)
}

// runWithEffortStub executes the root CLI with a fresh effortStub and returns
// the recorded CapEffort calls alongside any error.
func runWithEffortStub(t *testing.T, dir string, args ...string) ([]string, error) {
	t.Helper()
	es := &effortStub{}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(es), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return es.capped, err
}

// An invalid --effort fails in checkRun before the assistant is built.
func TestEffortFlagRejectsInvalidBeforeBuildingAssistant(t *testing.T) {
	dir := t.TempDir()
	built := false
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl")}
	cmd := New(func() (Deps, error) {
		return Deps{
			Assistant: func() (agent.Assistant, error) { built = true; return stub{}, nil },
			Config:    cfg,
		}, nil
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"-p", "q", "--effort", "turbo", "--reports", dir})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--effort") {
		t.Fatalf("err = %v, want --effort validation error", err)
	}
	if built {
		t.Error("assistant was built despite invalid --effort")
	}
}

// --effort caps the assistant on a fresh run, stamps the plan written by
// --plan-only, survives --plan and --refine, and can be overridden (or cleared
// with --effort auto).
func TestEffortPropagatesThroughPlanAndRefine(t *testing.T) {
	dir := t.TempDir()
	planPath := filepath.Join(dir, "plan.json")

	capped, err := runWithEffortStub(t, dir, "-p", "q", "--plan-only", "--effort", "low", "-o", planPath, "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"low"}) {
		t.Fatalf("--plan-only --effort low: capped=%v err=%v", capped, err)
	}
	if p := planAt(t, planPath); p.Effort != "low" {
		t.Fatalf("plan.Effort = %q, want low", p.Effort)
	}

	capped, err = runWithEffortStub(t, dir, "--plan", planPath, "--silent", "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"low"}) {
		t.Errorf("--plan: capped=%v err=%v, want [low]", capped, err)
	}

	capped, err = runWithEffortStub(t, dir, "--plan", planPath, "--effort", "auto", "--silent", "--reports", dir)
	if err != nil || len(capped) != 0 {
		t.Errorf("--plan --effort auto: capped=%v err=%v, want none", capped, err)
	}

	refinedPath := filepath.Join(dir, "refined.json")
	capped, err = runWithEffortStub(t, dir, "--plan", planPath, "--refine", "narrow scope", "--effort", "medium", "-o", refinedPath, "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"medium"}) {
		t.Fatalf("--refine --effort medium: capped=%v err=%v", capped, err)
	}
	if p := planAt(t, refinedPath); p.Effort != "medium" {
		t.Errorf("refined plan.Effort = %q, want medium", p.Effort)
	}
}

// --resume keeps the checkpoint's effort unless --effort overrides it;
// --replay uses current config unless --effort caps it.
func TestEffortPropagatesThroughResumeAndReplay(t *testing.T) {
	dir := t.TempDir()
	tr := replay.Trace{
		Version:  1,
		Question: "q",
		Mode:     "quick",
		Effort:   "low",
		Plan:     []agent.SubTopic{{ID: "1", Name: "a", Query: "qa"}},
		Searches: []replay.Search{{Query: "qa", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://example.com", Title: "t", Content: "c", Status: "ok"}}}}},
	}
	raw, _ := json.Marshal(tr)
	partialPath := filepath.Join(dir, "run.abc.partial.json")
	tracePath := filepath.Join(dir, "run.trace.json")
	if err := os.WriteFile(partialPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tracePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	capped, err := runWithEffortStub(t, dir, "--resume", partialPath, "--silent", "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"low"}) {
		t.Errorf("--resume: capped=%v err=%v, want [low]", capped, err)
	}

	if err := os.WriteFile(partialPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	capped, err = runWithEffortStub(t, dir, "--resume", partialPath, "--effort", "high", "--silent", "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"high"}) {
		t.Errorf("--resume --effort high: capped=%v err=%v, want [high]", capped, err)
	}

	capped, err = runWithEffortStub(t, dir, "--replay", tracePath, "--silent", "--reports", dir)
	if err != nil || len(capped) != 0 {
		t.Errorf("--replay without flag: capped=%v err=%v, want none", capped, err)
	}

	capped, err = runWithEffortStub(t, dir, "--replay", tracePath, "--effort", "minimal", "--silent", "--reports", dir)
	if err != nil || !slices.Equal(capped, []string{"minimal"}) {
		t.Errorf("--replay --effort minimal: capped=%v err=%v, want [minimal]", capped, err)
	}
}

// A replay with --effort stamps the cap on both its emitted JSONL plan event
// and its saved replay trace; one without --effort uses current config and
// records no cap even when the source trace carried one.
func TestReplayEffortStampedOnEmittedPlanAndTrace(t *testing.T) {
	src := replay.Trace{
		Version:  1,
		Question: "q",
		Mode:     "quick",
		Effort:   "low",
		Plan:     []agent.SubTopic{{ID: "1", Name: "a", Query: "qa"}},
		Searches: []replay.Search{{Query: "qa", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://example.com", Title: "t", Content: "c", Status: "ok"}}}}},
	}
	raw, _ := json.Marshal(src)
	checkReplayEffort(t, raw, "minimal", "minimal")
	checkReplayEffort(t, raw, "", "")
}

func checkReplayEffort(t *testing.T, traceJSON []byte, effortFlag, want string) {
	t.Helper()
	dir := t.TempDir()
	tracePath := filepath.Join(dir, "in.trace.json")
	if err := os.WriteFile(tracePath, traceJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	es := &effortStub{}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(es), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	args := []string{"--replay", tracePath, "--jsonl", "--trace", "--reports", dir}
	if effortFlag != "" {
		args = append(args, "--effort", effortFlag)
	}
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("replay (flag=%q): %v", effortFlag, err)
	}
	var wantCapped []string
	if want != "" {
		wantCapped = []string{want}
	}
	if !slices.Equal(es.capped, wantCapped) {
		t.Errorf("flag=%q: capped=%v, want %v", effortFlag, es.capped, wantCapped)
	}
	gotPlanEffort, savedTrace := replayPlanAndTrace(out.String())
	if gotPlanEffort != want {
		t.Errorf("flag=%q: emitted plan.Effort = %q, want %q", effortFlag, gotPlanEffort, want)
	}
	tr, err := replay.Load(savedTrace)
	if err != nil {
		t.Fatalf("flag=%q: load replay trace %q: %v", effortFlag, savedTrace, err)
	}
	if tr.Effort != want {
		t.Errorf("flag=%q: saved trace.Effort = %q, want %q", effortFlag, tr.Effort, want)
	}
}

func replayPlanAndTrace(jsonl string) (planEffort, tracePath string) {
	for line := range strings.SplitSeq(strings.TrimSpace(jsonl), "\n") {
		var ev ui.Event
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Type == ui.PlanReady && ev.Plan != nil {
			planEffort = ev.Plan.Effort
		}
		for _, p := range ev.Artifacts {
			if strings.HasSuffix(p, ".trace.json") {
				tracePath = p
			}
		}
	}
	return planEffort, tracePath
}

// webArgs turns the page's effort setting into --effort=<val> and rejects
// values ui.Settings does not offer.
func TestWebArgsMapsEffortSetting(t *testing.T) {
	args, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"effort": "low"}}, "reports", config.Config{})
	if err != nil {
		t.Fatalf("webArgs(low): %v", err)
	}
	if !slices.Contains(args, "--effort=low") {
		t.Errorf("args = %v, want --effort=low", args)
	}
	if _, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"effort": "turbo"}}, "reports", config.Config{}); err == nil {
		t.Error("webArgs accepted invalid effort")
	}
}

// A real assistant built by agent.New receives the --effort cap on the wire:
// a phase configured lower (plan: low) stays low under --effort high, and
// drops to minimal under --effort minimal.
func TestEffortFlagCapsRealAssistantRequests(t *testing.T) {
	var mu sync.Mutex
	var efforts []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		efforts = append(efforts, body["reasoning_effort"])
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := `{"id":"1","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"content":"{\"subtopics\":[{\"name\":\"a\",\"query\":\"qa\"}]}"},"finish_reason":"stop"}]}`
		_, _ = io.WriteString(w, "data: "+chunk+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	run := func(effortFlag string) {
		dir := t.TempDir()
		cfg := config.Config{
			DataFile: filepath.Join(dir, "r.jsonl"),
			Config: agent.Config{
				OpenAIAPIKey:     "k",
				OpenAIBaseURL:    srv.URL,
				OpenAIModel:      "test",
				ModelCallTimeout: 5 * time.Second,
				Effort:           agent.Effort{Plan: "low", Clarify: "low", FollowUp: "low", Chat: "medium"},
			},
		}
		cmd := New(func() (Deps, error) {
			return Deps{Assistant: func() (agent.Assistant, error) { return agent.New(cfg.Config) }, Config: cfg}, nil
		})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", "q", "--clarify=off", "--plan-only", "--effort", effortFlag, "--reports", dir})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("--effort %s: %v", effortFlag, err)
		}
	}

	run("high")
	run("minimal")
	mu.Lock()
	defer mu.Unlock()
	if len(efforts) != 2 || efforts[0] != "low" || efforts[1] != "minimal" {
		t.Errorf("plan reasoning_effort sent = %v, want [low minimal]", efforts)
	}
}

// /resume in an interactive session uses the checkpoint's effort rather than
// the start screen's /effort, and restores the session's /effort afterwards.
func TestSessionResumeKeepsCheckpointEffortAndRestoresSessionFlag(t *testing.T) {
	dir := t.TempDir()
	tr := replay.Trace{
		Version:  1,
		Question: "q",
		Mode:     "quick",
		Effort:   "low",
		Plan:     []agent.SubTopic{{ID: "1", Name: "a", Query: "qa"}},
		Searches: []replay.Search{{Query: "qa", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://example.com", Title: "t", Content: "c", Status: "ok"}}}}},
	}
	raw, _ := json.Marshal(tr)
	partialPath := filepath.Join(dir, "run.abc.partial.json")
	if err := os.WriteFile(partialPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	es := &effortStub{}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	d := Deps{Assistant: always(es), Config: cfg}
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	_ = cmd.Flags().Set("reports", dir)
	_ = cmd.Flags().Set("silent", "true")
	_ = cmd.Flags().Set("effort", "high")

	s := newSession(cmd, d, true)
	s.resumeRun(partialPath)
	if !slices.Equal(es.capped, []string{"low"}) {
		t.Errorf("resumed run capped = %v, want checkpoint's [low]", es.capped)
	}
	if rs := runSettings(cmd, d); rs.Effort != "high" {
		t.Errorf("session effort after resume = %q, want high restored", rs.Effort)
	}
	if f := cmd.Flags().Lookup("effort"); !f.Changed {
		t.Error("session effort Changed flag was not restored")
	}
	if _, ok := ui.SettingFor(ui.Settings(runSettings(cmd, d)), ui.SettingEffort); !ok {
		t.Error("effort missing from ui.Settings")
	}
}
