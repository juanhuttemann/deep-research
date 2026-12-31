package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// ---- test doubles ---------------------------------------------------------

// fakeAssistant is a deterministic, offline assistant whose behaviour can be
// scripted per query. It drives the driver and renderer without any network.
type fakeAssistant struct {
	// planTopics are returned by Plan; nil => Local-style default.
	planTopics []agent.SubTopic
	// findings maps a query to the findings/signals to return. When a query is
	// absent, a single default finding with an "ok" signal is returned.
	findings map[string][]agent.Finding
	signals  map[string][]agent.SourceSignal
	// skipped maps a query to results the search tools rejected as off-topic.
	skipped map[string][]agent.SkippedSource
	summary string
	// analyzed captures the prompt Analyze was called with.
	analyzed string
	// followUps are what FollowUps answers.
	followUps []agent.FollowUpQuery
	// tokensPerCall is added to the running usage total by every model call,
	// standing in for what a provider reports.
	tokensPerCall int
	tokens        atomic.Int64
	// questions are what Clarify asks; clarifies counts its calls, and
	// readings are the reading each Plan call was given.
	questions []agent.Question
	clarifies int
	readings  [][]agent.Clarification
	breadths  []agent.Breadth
	// answer is what Answer returns, answered the prompt it was given and
	// slow the calls an instant run should not make: Analyze, FactCheck and
	// Summarize.
	answer   string
	answered string
	slow     atomic.Int32
}

func (f *fakeAssistant) Clarify(context.Context, string) ([]agent.Question, error) {
	f.clarifies++
	return f.questions, nil
}

func (f *fakeAssistant) Plan(ctx context.Context, question string, b agent.Breadth, reading []agent.Clarification) (agent.Outline, error) {
	f.readings = append(f.readings, reading)
	f.breadths = append(f.breadths, b)
	if f.planTopics != nil {
		return agent.Outline{SubTopics: f.planTopics}, nil
	}
	return agent.Outline{SubTopics: []agent.SubTopic{
		{ID: "1", Name: "Alpha", Notes: "first branch"},
		{ID: "2", Name: "Beta", Notes: "second branch"},
	}}, nil
}

func (f *fakeAssistant) ResearchDetail(ctx context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	f.call()
	// The default finding's URL carries the query: distinct queries return
	// distinct pages, as a real search does, so the run's cross-sub-agent
	// deduplication is not silently collapsing every sub-agent's result.
	url := "https://example.com/x?q=" + url.QueryEscape(query)
	fs := f.findings[query]
	if fs == nil {
		fs = []agent.Finding{{Query: query, Title: "Finding for " + query, Content: "content", URL: url}}
	}
	ss := f.signals[query]
	if ss == nil {
		ss = []agent.SourceSignal{{URL: url, Domain: "example.com", Status: "ok"}}
	}
	return &agent.ResearchDetail{Findings: fs, Signals: ss, Skipped: f.skipped[query]}, nil
}

// FollowUps answers with followUps, none unless a test sets them.
func (f *fakeAssistant) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	f.call()
	return f.followUps, nil
}

func (f *fakeAssistant) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	f.call()
	f.slow.Add(1)
	f.analyzed = prompt
	return &agent.Analysis{Answer: "synthesized answer", Confidence: "high"}, nil
}

func (f *fakeAssistant) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	f.call()
	f.slow.Add(1)
	return &agent.FactCheckResult{Verified: []agent.VerifiedClaim{{Claim: claims, Verified: true, Evidence: "e"}}}, nil
}

func (f *fakeAssistant) Answer(ctx context.Context, prompt string) (*agent.Summary, error) {
	f.call()
	f.answered = prompt
	return &agent.Summary{Report: f.answer, Executive: "exec"}, nil
}

func (f *fakeAssistant) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	f.call()
	f.slow.Add(1)
	if f.summary != "" {
		return &agent.Summary{Report: f.summary, Executive: "exec"}, nil
	}
	return &agent.Summary{Report: prompt, Executive: "exec summary"}, nil
}

// Research delegates to ResearchDetail for interface completeness.
func (f *fakeAssistant) Research(ctx context.Context, query string) ([]agent.Finding, error) {
	det, err := f.ResearchDetail(ctx, query, nil)
	if err != nil {
		return nil, err
	}
	return det.Findings, nil
}

func (f *fakeAssistant) SetSourceBudget(int)           {}
func (f *fakeAssistant) SkipSources(func(string) bool) {}
func (f *fakeAssistant) SetProgress(func(string))      {}
func (f *fakeAssistant) TokensUsed() int               { return int(f.tokens.Load()) }

// call records one model call's worth of reported usage.
func (f *fakeAssistant) call() { f.tokens.Add(int64(f.tokensPerCall)) }
func newTestPlan(depthDepth string, topics []agent.SubTopic) *Plan {
	depth := depthMode(depthDepth)
	return &Plan{
		Question:   "How will solid-state batteries commercialize by 2030?",
		Depth:      depth,
		MaxSources: 12,
		SubTopics:  topics,
	}
}

func testResult() *agent.ResearchResult {
	return &agent.ResearchResult{
		Question: "How will solid-state batteries commercialize by 2030?",
		Findings: []agent.Finding{
			{Query: "q", Title: "ArXiv Paper", Content: "c", URL: "https://arxiv.org/abs/1234", Confidence: "high"},
			{Query: "q", Title: "Nature Article", Content: "c", URL: "https://www.nature.com/articles/1", Confidence: "high"},
			{Query: "q", Title: "SEC Filing", Content: "c", URL: "https://www.sec.gov/edd/1", Confidence: "medium"},
			{Query: "q", Title: "TechCrunch", Content: "c", URL: "https://techcrunch.com/2026/01/01/x", Confidence: "low"},
		},
		Analysis: &agent.Analysis{Answer: "synthesized answer", Confidence: "high"},
		FactCheck: &agent.FactCheckResult{
			Verified: []agent.VerifiedClaim{{Claim: "c", Verified: true, Evidence: "e"}},
		},
		Summary:   &agent.Summary{Report: "# Report\n\nSolid-state batteries will commercialize.", Executive: "Exec summary", Confidence: "high"},
		Timestamp: time.Now(),
	}
}

// ---- renderer tests -------------------------------------------------------

func TestRenderBrief(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: true})
	plan := newTestPlan("deep", []agent.SubTopic{
		{ID: "1", Name: "Anode materials", Notes: "silicon vs graphite"},
		{ID: "2", Name: "Market timelines"},
	})
	r.RenderBrief(plan)

	out := buf.String()
	for _, want := range []string{"RESEARCH BRIEF", "How will solid-state", "Anode materials", "Market timelines", "[enter]", "launch"} {
		if !strings.Contains(out, want) {
			t.Errorf("brief output missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "\x1b[") {
		t.Error("expected ANSI colour when theme enabled")
	}

	// With colour disabled the same frame must be free of ANSI escapes.
	var plain bytes.Buffer
	rp := NewRenderer(&plain, Theme{Enabled: false})
	rp.RenderBrief(plan)
	if strings.Contains(plain.String(), "\x1b[") {
		t.Error("did not expect ANSI when theme disabled")
	}
}

func TestRenderTreeFromEvents(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Chemistry", Notes: "n"}})
	r.RenderBrief(plan) // start in brief
	// emit events that move the renderer into the supervisor tree
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "running"})
	r.Emit(Event{Type: Search, Query: "silicon anode", SubID: "1", Line: "Searching: silicon anode"})
	r.Emit(Event{Type: Read, URL: "https://example.com", Domain: "example.com", SubID: "1", Line: "Read example.com"})

	out := buf.String()
	for _, want := range []string{"Research", "Chemistry", "Searching: silicon anode", "Read example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("tree output missing %q:\n%s", want, out)
		}
	}
}

func TestRenderReport(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	r.RenderReport(testResult(), 7, 1200)

	out := buf.String()
	for _, want := range []string{"RESEARCH COMPLETE", "Source Breakdown", "Academic", "Financial", "News"} {
		if !strings.Contains(out, want) {
			t.Errorf("report output missing %q:\n%s", want, out)
		}
	}
	// counts: 2 academic (arXiv, Nature), 1 financial (SEC), 1 news
	if !strings.Contains(out, "Academic / Pre-prints: 2") {
		t.Errorf("expected academic count 2 in:\n%s", out)
	}
	if !strings.Contains(out, "Financial / Filings: 1") {
		t.Errorf("expected financial count 1 in:\n%s", out)
	}
	if !strings.Contains(out, "News / Media: 1") {
		t.Errorf("expected news count 1 in:\n%s", out)
	}
}

func TestVerifyLabels(t *testing.T) {
	cases := []struct {
		sig agent.SourceSignal
		out string
	}{
		{agent.SourceSignal{Domain: "nature.com", Status: "ok"}, "✓ nature.com 200 OK"},
		{agent.SourceSignal{Domain: "paywalled.com", Status: "degraded"}, "! paywalled.com snippet only"},
		{agent.SourceSignal{Code: "404", Status: "dropped"}, "✗ 404 dropped"},
		{agent.SourceSignal{Domain: "invented.example", Status: "unverified"}, "~ invented.example unverified"},
	}
	for _, c := range cases {
		if got := verifyLabel(c.sig); got != c.out {
			t.Errorf("verifyLabel(%+v) = %q, want %q", c.sig, got, c.out)
		}
	}
}

// ---- driver tests ---------------------------------------------------------

func TestDriverRunsEndToEnd(t *testing.T) {
	ctx := context.Background()
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, NewByteReader(nil), 3)
	d.now = func() time.Time { return time.Now() }

	plan := newTestPlan("standard", []agent.SubTopic{
		{ID: "1", Name: "Alpha", Notes: "alpha notes"},
		{ID: "2", Name: "Beta", Notes: "beta notes"},
	})
	res, err := d.Run(ctx, plan)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Findings) == 0 {
		t.Fatal("expected findings")
	}
	// Each sub-topic searches its name (never its prose notes), so two
	// sub-topics yield one finding each from the fake assistant.
	if len(res.Findings) < 2 {
		t.Errorf("expected >=2 findings, got %d", len(res.Findings))
	}
	if res.Summary == nil || res.Summary.Report == "" {
		t.Error("expected a populated summary")
	}
	if len(sink.Timeline) == 0 {
		t.Error("expected a populated event timeline")
	}

	// The timeline must contain the phase markers and a report event.
	var sawPhase, sawReport bool
	for _, e := range sink.Timeline {
		if e.Type == Phase {
			sawPhase = true
		}
		if e.Type == Report {
			sawReport = true
		}
	}
	if !sawPhase || !sawReport {
		t.Errorf("timeline missing phase/report events: sawPhase=%v sawReport=%v", sawPhase, sawReport)
	}
}

func TestDriverTracksTokenAndSourceCounters(t *testing.T) {
	ctx := context.Background()
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{tokensPerCall: 120}, sink, NewByteReader(nil), 3)

	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Solo", Notes: "s"}})
	if _, err := d.Run(ctx, plan); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var lastToken Event
	var sawToken bool
	for _, e := range sink.Timeline {
		if e.Type == Token {
			lastToken, sawToken = e, true
		}
	}
	if !sawToken {
		t.Fatal("expected at least one Token event")
	}
	if lastToken.Tokens <= 0 {
		t.Errorf("expected positive token count, got %d", lastToken.Tokens)
	}
	if lastToken.Sources == 0 {
		t.Errorf("expected source count > 0, got %d", lastToken.Sources)
	}
}

func TestDriverCancelViaEsc(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled => Run should short-circuit
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, NewByteReader(nil), 3)
	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
	if _, err := d.Run(ctx, plan); err == nil {
		t.Error("expected an error when the context is already cancelled")
	}
}

// ---- confirmBrief tests ---------------------------------------------------

func TestConfirmBriefLaunchesOnEnter(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
	_, action, _ := waitBrief(NewByteReader([]byte("\r")), r, plan)
	if action != actionLaunch {
		t.Errorf("expected launch action, got %d", action)
	}
}

func TestConfirmBriefCancels(t *testing.T) {
	for name, key := range map[string]string{"q": "q", "esc": "\x1b"} {
		var buf bytes.Buffer
		r := NewRenderer(&buf, Theme{Enabled: false})
		plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
		_, action, _ := waitBrief(NewByteReader([]byte(key)), r, plan)
		if action != actionCancel {
			t.Errorf("%s: expected cancel action, got %d", name, action)
		}
	}
}

func TestConfirmBriefCyclesDepth(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})

	// Two presses: quick -> standard -> deep, then launch.
	got, action, _ := waitBrief(NewByteReader([]byte("dd\r")), r, base)
	if action != actionLaunch {
		t.Errorf("expected launch after cycling, got %d", action)
	}
	if got.Depth.Key != "deep" {
		t.Errorf("expected depth cycled to deep, got %q", got.Depth.Key)
	}
	// Cycling re-budgets; it must not drop the decomposition or re-plan.
	if len(got.SubTopics) != len(base.SubTopics) {
		t.Errorf("cycling depth changed the sub-topics: %#v", got.SubTopics)
	}
	if quick := base.WithDepth(depthMode("quick")); got.MaxSources <= quick.MaxSources {
		t.Errorf("depth change did not re-budget: deep sources=%d, quick=%d",
			got.MaxSources, quick.MaxSources)
	}
}

func TestConfirmBriefEditsSubtopic(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
	got, action, _ := waitBrief(NewByteReader([]byte("eNew added topic\n\r")), r, base)
	if action != actionLaunch {
		t.Errorf("expected launch, got %d", action)
	}
	found := false
	for _, s := range got.SubTopics {
		if s.Name == "New added topic" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected injected sub-topic, got %#v", got.SubTopics)
	}
	// The key that did it has to be advertised in the brief.
	if !strings.Contains(buf.String(), "[e] add") {
		t.Errorf("no add hint in the brief:\n%s", buf.String())
	}
}

func TestConfirmBriefRenamesSubtopic(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{
		{ID: "1", Name: "First", Notes: "n"}, {ID: "2", Name: "Second", Notes: "n"}})
	// "r" then "2" picks the second topic; the prompt starts seeded with the
	// current name, so six backspaces clear "Second" before the new one.
	got, _, _ := waitBrief(NewByteReader([]byte("r2\n\x7f\x7f\x7f\x7f\x7f\x7fRenamed\n\r")), r, base)
	if got.SubTopics[1].Name != "Renamed" || got.SubTopics[0].Name != "First" {
		t.Errorf("rename hit the wrong topic: %#v", got.SubTopics)
	}
}

// A renamed branch is the reader's facet, not the planner's: the planner's
// query and terms would keep searching and ranking for the name it replaced.
func TestConfirmBriefRenameDropsThePlannersQuery(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{
		{ID: "1", Name: "Memory", Query: "sync.Mutex memory overhead", Terms: []string{"Mutex", "memory"}},
		{ID: "2", Name: "Same", Query: "kept query", Terms: []string{"kept", "terms"}}})
	// "Memory" is six backspaces; the second rename confirms the seeded name.
	got, _, _ := waitBrief(NewByteReader([]byte("r1\n\x7f\x7f\x7f\x7f\x7f\x7fFairness\nr2\n\n\r")), r, base)
	if s := got.SubTopics[0]; s.Name != "Fairness" || s.Query != "" || s.Terms != nil {
		t.Errorf("renamed topic kept the planner's search: %#v", s)
	}
	if s := got.SubTopics[1]; s.Query != "kept query" || len(s.Terms) != 2 {
		t.Errorf("an unchanged name lost the planner's search: %#v", s)
	}
}

func TestConfirmBriefDeletesSubtopic(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{
		{ID: "1", Name: "First", Notes: "n"}, {ID: "2", Name: "Second", Notes: "n"}})
	got, _, _ := waitBrief(NewByteReader([]byte("x1\n\r")), r, base)
	if len(got.SubTopics) != 1 || got.SubTopics[0].Name != "Second" {
		t.Errorf("delete removed the wrong topic: %#v", got.SubTopics)
	}
	if got.SubTopics[0].ID != "1" {
		t.Errorf("IDs must be renumbered after a delete: %#v", got.SubTopics)
	}
}

func TestConfirmBriefKeepsTheLastSubtopicAndIgnoresBadPicks(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Only", Notes: "n"}})
	got, _, _ := waitBrief(NewByteReader([]byte("x1\nx9\nrzz\n\r")), r, base)
	if len(got.SubTopics) != 1 || got.SubTopics[0].Name != "Only" {
		t.Errorf("plan must keep one sub-topic: %#v", got.SubTopics)
	}
}

func TestConfirmBriefEscapeAbandonsAnEdit(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	base := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
	got, _, _ := waitBrief(NewByteReader([]byte("ehalf typed\x1b\r")), r, base)
	if len(got.SubTopics) != 1 {
		t.Errorf("Esc must abandon the edit, got %#v", got.SubTopics)
	}
}

func TestReadPromptEditing(t *testing.T) {
	// Backspace deletes a whole rune, not a byte.
	got, ok := readPromptSeeded(NewByteReader([]byte("ab名\x7f\x7fc\r")), "", nil)
	if !ok || got != "ac" {
		t.Errorf("readPrompt = %q (ok=%v), want \"ac\"", got, ok)
	}
	// Every keystroke is echoed so the reader sees what they are typing.
	var seen []string
	if _, _ = readPromptSeeded(NewByteReader([]byte("hi\r")), "", func(s string, _ int) {
		seen = append(seen, s)
	}); strings.Join(seen, "|") != "|h|hi" {
		t.Errorf("echo sequence = %q, want \"|h|hi\"", strings.Join(seen, "|"))
	}
}

// ---- end-to-end Run tests -------------------------------------------------

func TestRunEndToEndWritesArtifacts(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	res, err := Run(context.Background(), Options{
		Question:  "How will solid-state batteries commercialize?",
		Assistant: &fakeAssistant{summary: "Solid-state batteries will dominate."},
		DepthMode: "standard",
		OutDir:    dir,
		Stdout:    &stdout,
		Stderr:    &stderr,
		KeyScript: "\r", // press Enter to launch
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Report == nil {
		t.Fatal("expected a report")
	}
	for _, p := range []string{res.MDPath, res.PDFPath, res.JSONPath} {
		if p == "" {
			t.Error("expected a generated artifact path")
			continue
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("artifact missing: %s: %v", p, err)
		}
	}
	// The markdown file must contain the report body.
	md, err := os.ReadFile(res.MDPath)
	if err != nil {
		t.Fatalf("read md: %v", err)
	}
	if !strings.Contains(string(md), "commercialize") {
		t.Errorf("markdown missing question term:\n%s", md)
	}
	// The JSON metadata must contain citations.
	metaData, err := os.ReadFile(res.JSONPath)
	if err != nil {
		t.Fatalf("read json: %v", err)
	}
	var meta Meta
	if err := json.Unmarshal(metaData, &meta); err != nil {
		t.Fatalf("json metadata invalid: %v", err)
	}
	if len(meta.Citations) == 0 {
		t.Error("expected citations in metadata")
	}
	if len(meta.Timeline) == 0 {
		t.Error("expected a populated timeline")
	}
}

func TestRunCancelSkipsReport(t *testing.T) {
	dir := t.TempDir()
	var stdout bytes.Buffer
	_, err := Run(context.Background(), Options{
		Question:  "q",
		Assistant: &fakeAssistant{},
		OutDir:    dir,
		Stdout:    &stdout,
		KeyScript: "q", // cancel at the brief
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("expected no artifacts for a cancelled run, got %d", len(entries))
	}
}

func TestRunJSONLStreamToStdout(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if _, err := Run(context.Background(), Options{
		Question:  "q",
		Assistant: &fakeAssistant{},
		DepthMode: "quick",
		OutDir:    dir,
		JSONL:     true,
		Stdout:    &stdout,
		Stderr:    &stderr,
		KeyScript: "\r",
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 5 {
		t.Fatalf("expected multiple JSONL lines, got %d: %q", len(lines), stdout.String())
	}
	for _, ln := range lines {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("JSONL line not valid json: %q: %v", ln, err)
		}
		if ev.Type == "" {
			t.Errorf("JSONL event missing type: %q", ln)
		}
	}
}

func TestRunQuietPrintsReportToStdout(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	summary := "Quiet summary line."
	if _, err := Run(context.Background(), Options{
		Question:  "q",
		Assistant: &fakeAssistant{summary: summary},
		OutDir:    dir,
		Quiet:     true,
		Stdout:    &stdout,
		Stderr:    &stderr,
		KeyScript: "\r",
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(stdout.String(), summary) {
		t.Errorf("quiet stdout should carry the report:\n%s", stdout.String())
	}
}

// ---- pure helper tests ----------------------------------------------------

func TestDepthModeSelection(t *testing.T) {
	cases := map[string]string{
		"quick":    "quick",
		"deep":     "deep",
		"standard": "standard",
		"":         "standard",
		"bogus":    "standard",
	}
	for in, want := range cases {
		if got := depthMode(in); got.Key != want {
			t.Errorf("depthMode(%q) = %q, want %q", in, got.Key, want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0:00"},
		{90 * time.Second, "1:30"},
		{3*time.Hour + 5*time.Minute + 9*time.Second, "3:05:09"},
	}
	for _, c := range cases {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("formatDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// ---- export / pdf tests ---------------------------------------------------

func TestMarkdownReportFormat(t *testing.T) {
	md := MarkdownReport(testResult())
	if !strings.Contains(md, "# How will") {
		t.Errorf("markdown missing title:\n%s", md)
	}
	if !strings.Contains(md, "Executive Summary") {
		t.Errorf("markdown missing executive summary:\n%s", md)
	}
	if !strings.Contains(md, "Citations (4)") {
		t.Errorf("markdown expected 4 citations:\n%s", md)
	}
	// Citations are deduplicated by URL and numbered.
	if !strings.Contains(md, "1. [ArXiv Paper](https://arxiv.org/abs/1234)") {
		t.Errorf("markdown missing citation #1:\n%s", md)
	}
}

func TestBuildMetaSortsCitationsAndCapturesTimeline(t *testing.T) {
	meta := BuildMeta(testResult(), []Event{
		{Type: SubAgent, SubID: "1", SubName: "Alpha", SubState: "done", Progress: 100, Line: "complete"},
		{Type: Search, Query: "q", Terms: []string{"Memcached"}, Line: "Searching q"},
	}, "standard", 42, 8)
	if meta.Sources != 8 || meta.Tokens != 42 {
		t.Errorf("unexpected counters: %+v", meta)
	}
	if len(meta.Citations) != 4 {
		t.Errorf("expected 4 citations, got %d", len(meta.Citations))
	}
	// sorted ascending by URL
	if meta.Citations[0].URL != "https://arxiv.org/abs/1234" {
		t.Errorf("citations not sorted: %q", meta.Citations[0].URL)
	}
	if len(meta.Notes) != 1 || meta.Notes[0].SubName != "Alpha" {
		t.Errorf("expected sub-agent note, got %+v", meta.Notes)
	}
	if len(meta.Timeline) != 2 {
		t.Fatalf("expected 2 timeline entries, got %d", len(meta.Timeline))
	}
	// The terms are what explains an off-topic verdict after the run.
	if got := meta.Timeline[1].Terms; len(got) != 1 || got[0] != "Memcached" {
		t.Errorf("search terms not exported: %v", got)
	}
}

func TestWriteExportsToTempDir(t *testing.T) {
	dir := t.TempDir()
	mdPath, err := saveMarkdown(testResult(), dir)
	if err != nil {
		t.Fatalf("WriteMarkdown: %v", err)
	}
	pdfPath, err := savePDF(testResult(), dir)
	if err != nil {
		t.Fatalf("WritePDF: %v", err)
	}
	meta := BuildMeta(testResult(), nil, "standard", 10, 3)
	jsonPath, err := saveMeta(meta, dir)
	if err != nil {
		t.Fatalf("WriteMetadata: %v", err)
	}
	for _, p := range []string{mdPath, pdfPath, jsonPath} {
		if filepath.Ext(p) == "" {
			t.Errorf("expected an extension in %q", p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if len(data) == 0 {
			t.Errorf("empty file: %s", p)
		}
	}
	// The PDF must start with the magic header and close with a trailer.
	pdf, err := os.ReadFile(pdfPath)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	if !strings.HasPrefix(string(pdf), "%PDF-") {
		t.Errorf("PDF missing header:\n%s", string(pdf))
	}
	if !strings.Contains(string(pdf), "trailer") {
		t.Errorf("PDF missing trailer:\n%s", string(pdf))
	}
}

func TestBuildPDFFormsValidStructure(t *testing.T) {
	pdf := buildReportPDF("Title line\n\nSecond paragraph that is a bit longer to exercise wrapping logic here.\n\nThird line", "", nil)
	s := string(pdf)
	if !strings.HasPrefix(s, "%PDF-1.4") {
		t.Fatalf("bad header: %q", s[:8])
	}
	for _, marker := range []string{
		"/Type /Catalog", "/Type /Pages", "/Type /Page ",
		"/BaseFont /Helvetica", "stream\n", "\nendstream", "endobj", "trailer", "startxref",
	} {
		if !strings.Contains(s, marker) {
			t.Errorf("PDF missing %q", marker)
		}
	}
	checkPDFXref(t, pdf)
}

// checkPDFXref walks the trailer -> startxref -> xref table and asserts that
// every object the table lists is actually present at the offset it names, and
// that /Root points at one of them. A PDF whose xref marks reserved-but-never-
// written objects as free is unreadable, which is exactly what this catches.
func checkPDFXref(t *testing.T, pdf []byte) {
	t.Helper()
	s := string(pdf)

	i := strings.LastIndex(s, "startxref")
	if i < 0 {
		t.Fatal("no startxref")
	}
	var xrefOff int
	if _, err := fmt.Sscanf(s[i:], "startxref\n%d", &xrefOff); err != nil {
		t.Fatalf("unparseable startxref: %v", err)
	}
	if xrefOff <= 0 || xrefOff >= len(s) {
		t.Fatalf("startxref %d out of range (len %d)", xrefOff, len(s))
	}

	var count int
	if _, err := fmt.Sscanf(s[xrefOff:], "xref\n0 %d", &count); err != nil {
		t.Fatalf("no xref table at %d: %v", xrefOff, err)
	}
	// Entries are fixed 20-byte records following the "xref\n0 N\n" preamble.
	body := s[xrefOff+len(fmt.Sprintf("xref\n0 %d\n", count)):]
	for n := 1; n < count; n++ {
		if len(body) < 20*(n+1) {
			t.Fatalf("xref truncated at entry %d", n)
		}
		entry := body[20*n : 20*n+20]
		var off int
		var gen int
		var kind string
		if _, err := fmt.Sscanf(entry, "%d %d %s", &off, &gen, &kind); err != nil {
			t.Fatalf("bad xref entry %d %q: %v", n, entry, err)
		}
		if kind != "n" {
			t.Errorf("object %d listed as free in the xref, but the trailer's document needs it", n)
			continue
		}
		if want := fmt.Sprintf("%d 0 obj", n); !strings.HasPrefix(s[off:], want) {
			t.Errorf("xref points object %d at %d, which holds %q", n, off, s[off:min(off+16, len(s))])
		}
	}

	var root int
	if _, err := fmt.Sscanf(s[strings.LastIndex(s, "/Root"):], "/Root %d 0 R", &root); err != nil {
		t.Fatalf("unparseable /Root: %v", err)
	}
	if root < 1 || root >= count {
		t.Fatalf("/Root %d is outside the xref (size %d)", root, count)
	}
}

// TestBuildPDFStreamLengthIsAccurate guards the one number a PDF reader trusts
// blindly: a /Length that disagrees with the bytes between stream and
// endstream makes the page render empty or the file fail to parse.
func TestBuildPDFStreamLengthIsAccurate(t *testing.T) {
	s := string(buildReportPDF("alpha\n\nbeta (with parens) and a \\\\ backslash", "", nil))
	rest := s
	found := 0
	for {
		i := strings.Index(rest, "/Length ")
		if i < 0 {
			break
		}
		var declared int
		if _, err := fmt.Sscanf(rest[i:], "/Length %d", &declared); err != nil {
			t.Fatalf("unparseable /Length: %v", err)
		}
		start := strings.Index(rest[i:], "stream\n")
		end := strings.Index(rest[i:], "\nendstream")
		if start < 0 || end < 0 {
			t.Fatal("stream keywords missing around /Length")
		}
		if got := end - (start + len("stream\n")); got != declared {
			t.Errorf("/Length %d but stream holds %d bytes", declared, got)
		}
		found++
		rest = rest[i+end:]
	}
	if found == 0 {
		t.Fatal("no content stream in the PDF")
	}
}

// TestBuildPDFPaginates keeps a long report from being clipped: a single page
// holds ~48 lines, so 200 paragraphs must produce several page objects and
// still contain every one.
func TestBuildPDFPaginates(t *testing.T) {
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%03d", i)
	}
	s := string(buildReportPDF(strings.Join(lines, "\n\n"), "", nil))
	if n := strings.Count(s, "/Type /Page "); n < 2 {
		t.Errorf("200 lines produced %d page objects, want several", n)
	}
	for _, ln := range []string{"line-000", "line-100", "line-199"} {
		if !strings.Contains(s, "("+ln+") Tj") {
			t.Errorf("line %q dropped from the PDF", ln)
		}
	}
	checkPDFXref(t, []byte(s))
}

// TestBuildPDFEncodesNonASCII keeps the report's typographic characters (…, —,
// •) from emitting raw UTF-8, which a WinAnsi-encoded font renders as mojibake.
func TestBuildPDFEncodesNonASCII(t *testing.T) {
	s := string(buildReportPDF("an em—dash, an ellipsis… and a bullet •\n\narrow → ok", "", nil))
	body := s[strings.Index(s, "stream\n"):]
	for _, r := range body {
		if r > 0x7f {
			t.Fatalf("raw non-ASCII rune %q left in the content stream", r)
		}
	}
	if !strings.Contains(s, `\227`) { // em dash in WinAnsi is 0x97
		t.Error("em dash was not mapped to its WinAnsi slot")
	}
}

func TestJSONLSinkProducesValidLines(t *testing.T) {
	var buf bytes.Buffer
	j := JSONL{W: &buf}
	j.Emit(Event{Type: Search, Query: "a b"})
	j.Emit(Event{Type: Token, Tokens: 5})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(lines))
	}
	for _, ln := range lines {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("invalid jsonl: %v", err)
		}
	}
}

// A plan without a planner query — the fallback plan, or a model that
// skipped the field — still searches, anchored on the question.
func TestSubQueriesAnchorOnQuestion(t *testing.T) {
	const q = "widget 2.5 vs gadget 1.5 model"
	got := subQueries(q, agent.SubTopic{Name: "Performance Benchmarks", Notes: "Compare scores."})
	want := []string{q + " Performance Benchmarks"}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The planner's query names the subject in the question's language, so it is
// searched first; the question anchored on the facet is the fallback. Notes
// is a sentence for the reader and is never searched.
func TestSubQueriesPlannerQueryFirst(t *testing.T) {
	const q = "¿Cuáles son las ventajas de la energía nuclear en España?"
	sub := agent.SubTopic{Name: "Nuclear Advantages", Notes: "Investigate the current advantages.",
		Query: "ventajas energía nuclear España"}
	got := subQueries(q, sub)
	want := []string{sub.Query, anchoredQuery(q, sub.Name)}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, s := range got {
		if strings.Contains(s, "Investigate") {
			t.Errorf("note prose leaked into a search query: %q", s)
		}
	}
}

// A fallback identical to the planner's query is not a second query:
// re-issuing the same search would spend the budget twice.
func TestSubQueriesSkipsUselessFollowUp(t *testing.T) {
	got := subQueries("q", agent.SubTopic{Name: "Facet", Query: "Q facet"})
	if len(got) != 1 || got[0] != "Q facet" {
		t.Errorf("got %q, want the planner query once", got)
	}
}

func TestSubQueriesCapsLength(t *testing.T) {
	q := strings.Repeat("a", 60)
	got := subQueries(q, agent.SubTopic{Name: strings.Repeat("facet ", 20)})
	if len(got) != 1 {
		t.Fatalf("got %q", got)
	}
	if len(got[0]) > maxQueryLen {
		t.Errorf("query %d chars, want <= %d: %q", len(got[0]), maxQueryLen, got[0])
	}
	if !strings.HasPrefix(got[0], q) {
		t.Errorf("question was trimmed instead of the facet: %q", got[0])
	}
}

// failingFactChecker answers every phase normally except FactCheck.
type failingFactChecker struct{ agent.Assistant }

func (f *failingFactChecker) FactCheck(context.Context, string) (*agent.FactCheckResult, error) {
	return nil, errors.New("boom")
}

func TestFactCheckFailureStillProducesReport(t *testing.T) {
	ctx := context.Background()
	sink := &MultiSink{}
	d := NewDriver(&failingFactChecker{&fakeAssistant{}}, sink, NewByteReader(nil), 3)
	d.now = time.Now

	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Alpha", Notes: "n"}})
	res, err := d.Run(ctx, plan)
	if err != nil {
		t.Fatalf("a fact-check failure must not sink the run: %v", err)
	}
	if res.Summary == nil || res.Summary.Report == "" {
		t.Error("expected a report despite the fact-check failure")
	}
	var sawError bool
	for _, e := range sink.Timeline {
		if e.Type == Error {
			sawError = true
		}
	}
	if !sawError {
		t.Error("the fact-check failure should be surfaced as an Error event")
	}
}

func TestSummarizePromptCarriesFactCheck(t *testing.T) {
	fc := &agent.FactCheckResult{
		Verified:   []agent.VerifiedClaim{{Claim: "sky is blue", Evidence: "src1"}},
		Unverified: []string{"grass is purple"},
	}
	got := summarizePrompt("q", &agent.Analysis{Answer: "a"}, fc, nil, true)
	for _, want := range []string{"sky is blue", "src1", "grass is purple"} {
		if !strings.Contains(got, want) {
			t.Errorf("fact-check result %q missing from the summarizer prompt", want)
		}
	}
}

func TestRendererEmitsNoEscapesToAPipe(t *testing.T) {
	// A pipe is an *os.File but not a terminal; it must get clean text.
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()

	done := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(rd)
		done <- b
	}()

	r := NewRenderer(wr, Theme{Enabled: false})
	r.RenderReport(testResult(), 7, 1200)
	wr.Close()

	out := string(<-done)
	if strings.Contains(out, "\x1b[") {
		t.Errorf("ANSI escape leaked into piped output: %q", out)
	}
	if !strings.Contains(out, "sources  7") {
		t.Errorf("totals missing from the completion card: %q", out)
	}
}

// countingAssistant records how many ResearchDetail calls overlap.
type countingAssistant struct {
	agent.Assistant
	mu       sync.Mutex
	inFlight int
	maxSeen  int
}

func (c *countingAssistant) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	c.mu.Lock()
	c.inFlight++
	if c.inFlight > c.maxSeen {
		c.maxSeen = c.inFlight
	}
	c.mu.Unlock()

	time.Sleep(20 * time.Millisecond)

	c.mu.Lock()
	c.inFlight--
	c.mu.Unlock()
	return c.Assistant.ResearchDetail(ctx, q, terms)
}

func (c *countingAssistant) peak() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxSeen
}

func TestDriverRespectsConcurrency(t *testing.T) {
	subs := make([]agent.SubTopic, 6)
	for i := range subs {
		subs[i] = agent.SubTopic{ID: strconv.Itoa(i + 1), Name: "topic " + strconv.Itoa(i+1)}
	}

	ca := &countingAssistant{Assistant: &fakeAssistant{}}
	d := NewDriver(ca, &MultiSink{}, NewByteReader(nil), 2)
	d.now = time.Now

	if _, err := d.Run(context.Background(), newTestPlan("standard", subs)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if peak := ca.peak(); peak > 2 {
		t.Errorf("%d sub-agents searched at once, Concurrency is 2", peak)
	} else if peak < 2 {
		t.Errorf("sub-agents did not run in parallel: peak %d", peak)
	}
}

func TestWaitBriefDrawsBriefBeforeBlocking(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{Enabled: false})
	plan := newTestPlan("standard", []agent.SubTopic{
		{ID: "1", Name: "Anode materials", Notes: "silicon vs graphite"},
	})

	// An immediate Enter: the brief must already have been drawn.
	got, action, _ := waitBrief(NewByteReader([]byte("\r")), r, plan)
	if action != actionLaunch {
		t.Errorf("action = %d, want actionLaunch", action)
	}
	if got != plan {
		t.Error("plan changed unexpectedly")
	}
	out := buf.String()
	for _, want := range []string{"RESEARCH BRIEF", "Anode materials", "[enter]", "launch"} {
		if !strings.Contains(out, want) {
			t.Errorf("brief missing %q; drew:\n%s", want, out)
		}
	}
}

// TestDriverReportsRealTokenUsage: the counters the UI shows and the metadata
// exports must come from what the provider reported, not from a synthetic
// per-source formula. Two sub-topics x one source each is 2 search calls plus
// follow-ups + analyze + fact-check + summarize = 6 calls.
func TestDriverReportsRealTokenUsage(t *testing.T) {
	fa := &fakeAssistant{tokensPerCall: 40}
	sink := &MultiSink{}
	d := NewDriver(fa, sink, NewByteReader(nil), 1)

	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Alpha"}, {ID: "2", Name: "Beta"}})
	plan.MaxSources = 2
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if want := fa.TokensUsed(); d.tokens != want {
		t.Errorf("driver tokens = %d, assistant reported %d", d.tokens, want)
	}
	if d.tokens != 240 {
		t.Errorf("tokens = %d, want 240 (6 calls x 40)", d.tokens)
	}

	// No Token event may claim a total the assistant never reported.
	for _, e := range sink.Timeline {
		if e.Type == Token && e.Tokens > 200 {
			t.Errorf("Token event reports %d tokens, more than the run used", e.Tokens)
		}
	}
}

// TestExportsCarryPerSourceStatus: a source the scraper only got a snippet
// from, or one the model invented, must not be exported as a cleanly fetched
// citation. Both the .md and the .json read the finding's own status.
func TestExportsCarryPerSourceStatus(t *testing.T) {
	res := testResult()
	res.Findings = []agent.Finding{
		{Query: "q", Title: "Scraped", URL: "https://a.example/1", Confidence: "high", Status: "ok"},
		{Query: "q", Title: "Snippet", URL: "https://b.example/2", Confidence: "low", Status: "degraded"},
		{Query: "q", Title: "Invented", URL: "https://c.example/3", Confidence: "low", Status: "unverified"},
		{Query: "q", Title: "Unlabelled", URL: "https://d.example/4", Confidence: "low"},
	}

	meta := BuildMeta(res, nil, "deep", 0, 0)
	want := map[string]string{
		"https://a.example/1": "ok",
		"https://b.example/2": "degraded",
		"https://c.example/3": "unverified",
		// A finding with no signal was never confirmed fetched either.
		"https://d.example/4": "unverified",
	}
	for _, c := range meta.Citations {
		if got := c.Status; got != want[c.URL] {
			t.Errorf("citation %s status = %q, want %q", c.URL, got, want[c.URL])
		}
	}

	md := MarkdownReport(res)
	if !strings.Contains(md, "snippet only") || !strings.Contains(md, "never fetched") {
		t.Errorf("markdown citations hide the source status:\n%s", md)
	}
}

// TestBuildMetaRecordsDepth: the depth tier is known at plan time and belongs
// in the trace; it used to be written as an empty string.
func TestBuildMetaRecordsDepth(t *testing.T) {
	if got := BuildMeta(testResult(), nil, "quick", 0, 0).Depth; got != "quick" {
		t.Errorf("Depth = %q, want %q", got, "quick")
	}
}

// TestWriteArtifactsReportsFailures: an export that cannot be written must say
// so. Silently dropping it from the "Saved to" list looks like success.
func TestWriteArtifactsReportsFailures(t *testing.T) {
	// A file where the reports directory should be makes every write fail.
	blocked := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	var stderr bytes.Buffer
	o := Options{OutDir: blocked, Stderr: &stderr}.withDefaults()
	o.Stderr = &stderr

	md, pdf, meta, _ := o.writeArtifacts(testResult(), BuildMeta(testResult(), nil, "quick", 0, 0))
	if md != "" || pdf != "" || meta != "" {
		t.Errorf("failed writes reported paths: md=%q pdf=%q meta=%q", md, pdf, meta)
	}
	if !strings.Contains(stderr.String(), "warning") {
		t.Errorf("no warning for failed exports; stderr was:\n%s", stderr.String())
	}
}

type verifiedAssistant struct{ *fakeAssistant }

func (v *verifiedAssistant) ResearchDetail(ctx context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	u := "https://example.com/x?q=" + url.QueryEscape(query)
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: query, Title: "Finding", Content: "Solid-state cells reach 400 Wh/kg.", URL: u, Status: "ok"}},
		Signals:  []agent.SourceSignal{{URL: u, Domain: "example.com", Status: "ok"}},
	}, nil
}

func (v *verifiedAssistant) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{
		Answer:      "synthesized answer",
		Confidence:  "high",
		Claims:      []agent.Claim{{ID: "c1", Text: "Solid-state cells reach 400 Wh/kg.", Sources: []string{"1"}}},
		Conclusions: []agent.Recommendation{{Statement: "Solid-state cells reach 400 Wh/kg.", Claims: []string{"c1"}}},
	}, nil
}

func (v *verifiedAssistant) FactCheck(_ context.Context, claims string) (*agent.FactCheckResult, error) {
	if strings.Contains(claims, "Recommendations and conclusions") {
		return &agent.FactCheckResult{Inferences: follows("k1")}, nil
	}
	if strings.Contains(claims, "Cross-source contradiction") {
		return &agent.FactCheckResult{}, nil
	}
	return &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c1", "supported", "1", "Solid-state cells reach 400 Wh/kg.")}}, nil
}

// TestDriverFillsSummaryConfidence: the summarizer writes prose, not JSON, so
// it reports no confidence of its own. Left empty the .md printed a bare
// "**Confidence:**" line and the .json/history carried "". The analyzer's
// confidence is the run's, so it is what carries through.
func TestDriverFillsSummaryConfidence(t *testing.T) {
	d := NewDriver(&verifiedAssistant{&fakeAssistant{}}, &MultiSink{}, NewByteReader(nil), 1)
	res, err := d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Alpha"}}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Summary.Confidence == "" {
		t.Error("summary confidence is empty; the report prints a blank Confidence line")
	}
	if res.Summary.Confidence != res.Analysis.Confidence {
		t.Errorf("summary confidence %q does not match the analysis' %q",
			res.Summary.Confidence, res.Analysis.Confidence)
	}
}

// TestSlugDistinguishesQuestions: slug() strips every non-alphanumeric rune, so
// "What is X?" and "What is X" produced identical filenames and the second run
// silently overwrote the first's .md/.pdf/.json. Distinct questions must get
// distinct names; the same question re-run keeps overwriting its own files.
func TestSlugDistinguishesQuestions(t *testing.T) {
	pairs := [][2]string{
		{"What is X?", "What is X"},
		{"a-b", "a b"},
		{"Cost: 2024", "Cost 2024"},
	}
	for _, p := range pairs {
		if slug(p[0]) == slug(p[1]) {
			t.Errorf("slug(%q) == slug(%q) == %q: one run overwrites the other",
				p[0], p[1], slug(p[0]))
		}
	}
	q := "What is X?"
	if slug(q) != slug("What is "+"X?") {
		t.Error("slug is not deterministic; a re-run would pile up files")
	}
	if !strings.HasPrefix(slug("What is X?"), "What-is-X") {
		t.Errorf("slug lost its readable stem: %q", slug("What is X?"))
	}
	if s := slug("dev boards (arduino, esp32, etc"); !strings.HasPrefix(s, "dev-boards-arduino-esp32-etc-") {
		t.Errorf("slug kept a dash per separator: %q", s)
	}
	if slug("") == "" {
		t.Error("an empty question still needs a filename")
	}
}

// The model writes sources and claim IDs freely: an invented URL, a page the
// run never fetched or a repeated ID would reach the report looking sourced.
// A source given as the prompt's entry number is the finding at that number.
func TestCheckAnalysisHoldsReferencesToWhatWasRetrieved(t *testing.T) {
	findings := []agent.Finding{
		{URL: "https://a.example/doc", Status: "ok"},
		{URL: "https://b.example/pricing", Status: "degraded"},
		{URL: "https://model.example/recalled", Status: "unverified"},
		{URL: "/", Status: "ok"},
	}
	a := &agent.Analysis{
		Claims: []agent.Claim{
			// "//" names no page; neither does the hostless result above.
			{ID: "c1", Text: "t", Sources: []string{"https://a.example/doc/", "https://invented.example", "1", "//"}},
			{ID: "c2", Text: "t", Sources: []string{"2", "#9"}},
			{ID: "c3", Text: "t", Sources: []string{"https://model.example/recalled"}},
			{ID: "c1", Text: "a second claim reusing an ID"},
		},
		Conflicts: []agent.Conflict{{Claims: []string{"c2", "c8"}, Resolution: "c2 holds"}},
	}
	checkAnalysis(a, findings)
	// Once, under the URL it was fetched as: the model's spelling and the
	// entry number name the same page, which the citations list as fetched.
	if got := a.Claims[0].Sources; len(got) != 1 || got[0] != "https://a.example/doc" {
		t.Errorf("c1 sources = %v, want only the retrieved page, as it was fetched", got)
	}
	if got := a.Claims[1].Sources; len(got) != 1 || got[0] != "https://b.example/pricing" {
		t.Errorf("c2 sources = %v, want entry 2 resolved and entry 9 dropped", got)
	}
	if c := a.Claims[2]; len(c.Sources) != 0 || c.Status != statusUnsourced {
		t.Errorf("c3 = %+v, want unsourced: the run fetched pages, and this one it never did", c)
	}
	if a.Claims[3].ID == "c1" {
		t.Error("a repeated claim ID was kept, leaving every reference to it ambiguous")
	}
	if got := a.Conflicts[0].Claims; len(got) != 1 || got[0] != "c2" {
		t.Errorf("conflict claims = %v, want the dangling c8 dropped", got)
	}
}

// decisionFixture is a checked-evidence setup: one fetched page whose text
// holds the passages the verdicts quote.
func decisionFixture() ([]agent.Finding, *agent.Analysis) {
	page := "## Pricing\n\nServerless is **billed per GB-hour** of data stored.\n\n" +
		"Reserved nodes save up to 55% on a [3-year term](https://p.example/ri)."
	findings := []agent.Finding{{URL: "https://p.example/pricing", Status: "ok", Content: page}}
	a := &agent.Analysis{
		Answer: "UNCHECKED PROSE",
		Claims: []agent.Claim{
			{ID: "c1", Text: "Serverless bills per GB-hour", Sources: []string{"https://p.example/pricing"}},
			{ID: "c2", Text: "Reserved nodes save 90%", Sources: []string{"https://p.example/pricing"}},
			{ID: "c3", Text: "Serverless has no minimum", Sources: []string{"https://p.example/pricing"}},
		},
		Recommendations: []agent.Recommendation{
			{Choose: "Serverless", When: "traffic is spiky", Claims: []string{"c1"}},
			{Choose: "Node-based", When: "traffic is steady", Claims: []string{"c1", "c2"}},
			{Choose: "Serverless, small caches", When: "data is tiny", Claims: []string{"c3"}},
		},
	}
	return findings, a
}

// follows judges each named recommendation to follow from its claims.
func follows(ids ...string) []agent.Inference {
	var out []agent.Inference
	for _, id := range ids {
		out = append(out, agent.Inference{ID: id, Follows: true})
	}
	return out
}

func verdict(id, status, source, quote string) agent.Verdict {
	return agent.Verdict{ID: id, Status: status, Reason: "r", Evidence: []agent.Evidence{{Source: source, Quote: quote}}}
}

// Every claim a recommendation names is a premise: one that fails blocks the
// recommendation, even when another it named passed. Keeping it on what was
// left let an incidental fact carry a conclusion whose deciding claim failed.
// A "supported" verdict whose quote is not in the page does not count.
func TestRecommendationStandsOnlyOnSupportedPremises(t *testing.T) {
	findings, a := decisionFixture()
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "https://p.example/pricing", "Serverless is billed per GB-hour of data stored."),
		verdict("c2", "contradicted", "https://p.example/pricing", "save up to 55%"),
		verdict("c3", "supported", "https://p.example/pricing", "Serverless has no minimum charge."),
	}, Inferences: follows("r1", "r2", "r3")}
	governAll(a, fc, nil, findings)
	if ok := approvedUnits(a); len(ok) != 1 || ok[0].Choose != "Serverless" {
		t.Fatalf("approved = %+v, want only the one resting on c1", ok)
	}
	if b := a.Recommendations[1].Blocked; !strings.Contains(b, "c2 contradicted") {
		t.Errorf("node-based blocked = %q, want it to name the failed c2", b)
	}
	if b := a.Recommendations[2].Blocked; !strings.Contains(b, "quote_not_located") {
		t.Errorf("c3's recommendation blocked = %q, want the unlocated quote named", b)
	}
	p := summarizePrompt("q", a, fc, findings, true)
	if strings.Contains(p, "UNCHECKED PROSE") {
		t.Error("the analyzer's unchecked answer prose reached the summarizer")
	}
	if !strings.Contains(p, "Not established") || !strings.Contains(p, "choose Node-based when traffic is steady") {
		t.Errorf("the blocked recommendation is not marked as not concluded:\n%s", p)
	}
	sum := withAnswer(&agent.Summary{Report: "# q\n\n## Answer\n\nNode-based wins.\n\n## Comparison\n\ntable"}, a)
	if !strings.HasPrefix(sum.Report, "## Answer\n\n- **Serverless**: traffic is spiky.\n") ||
		strings.Contains(sum.Report, "Node-based wins") || strings.Contains(sum.Report, "# q") {
		t.Errorf("report = %q, want the rendered answer in place of the summarizer's", sum.Report)
	}
}

// The checker returned verdicts for claims it was not given, several for one
// claim, and none for another. None of those may support a claim.
func TestMalformedVerdictsNeverSupportAClaim(t *testing.T) {
	findings, a := decisionFixture()
	quote := "Serverless is billed per GB-hour of data stored."
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c2", "supported", "1", "save up to 55%"),
		verdict("c2", "contradicted", "1", "save up to 55%"),
		verdict("c9", "supported", "1", quote),
		verdict("c3", "true", "1", quote),
	}}
	unknown := governAll(a, fc, nil, findings)
	if len(unknown) != 1 || unknown[0] != "c9" {
		t.Errorf("unknown = %v, want the invented c9", unknown)
	}
	for _, c := range a.Claims {
		if c.Status != statusInsufficient {
			t.Errorf("%s = %s (%s), want insufficient", c.ID, c.Status, c.Note)
		}
	}
	if len(approvedUnits(a)) != 0 {
		t.Error("a recommendation was approved on malformed verdicts")
	}
	if len(fc.Unverified) != 3 || len(fc.Verified) != 0 {
		t.Errorf("report lists = %d unverified, %d verified; want the three claims unverified", len(fc.Unverified), len(fc.Verified))
	}
}

// A fact-check that did not run approves nothing, and the summarizer is told
// so, without the candidates being called wrong.
func TestFailedFactCheckApprovesNothing(t *testing.T) {
	findings, a := decisionFixture()
	governAll(a, nil, errors.New("deadline exceeded"), findings)
	if len(approvedUnits(a)) != 0 {
		t.Error("a recommendation was approved with no fact-check")
	}
	if !strings.Contains(a.Claims[0].Note, "fact_check_unavailable: deadline exceeded") {
		t.Errorf("note = %q, want the failure named", a.Claims[0].Note)
	}
	if p := summarizePrompt("q", a, nil, findings, true); !strings.Contains(p, "could not be completed") {
		t.Errorf("the summarizer is not told the check failed:\n%s", p)
	}
}

// A quote is located through Markdown presentation, but not through a
// paraphrase, a changed number or changed case.
func TestLocateQuoteThroughMarkdownOnly(t *testing.T) {
	page := "Reserved nodes save **up to 55%** on a [3-year term](https://x) — see `cache.r7g`."
	for quote, want := range map[string]bool{
		"save **up to 55%** on a": true,
		"Reserved nodes save up to 55% on a 3-year term - see cache.r7g.": true,
		"Reserved nodes save up to 60% on a 3-year term":                  false,
		"reserved nodes save up to 55%":                                   false,
		"Reserved nodes can save as much as 55%":                          false,
		"":                                                                false,
	} {
		if got := newPageText(page).locate(quote); got != want {
			t.Errorf("locate(%q) = %v, want %v", quote, got, want)
		}
	}
}

// The report's own fallback printed the analyzer's answer prose when the
// summary could not be written, skipping the fact-check the summary is held
// to. A checked analysis falls back to its approved decision instead.
func TestFailedSummaryDeliversTheCheckedDecision(t *testing.T) {
	findings, a := decisionFixture()
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
	}, Inferences: follows("r1")}
	governAll(a, fc, nil, findings)
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	res, err := d.partial(context.Background(), newTestPlan("quick", nil), findings, a, fc, nil, "report writing failed", errors.New("500"))
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Summary.Report; strings.Contains(r, "UNCHECKED PROSE") || !strings.Contains(r, "- **Serverless**: traffic is spiky") {
		t.Errorf("fallback report = %q, want the approved decision and not the prose", r)
	}
}

// With search off nothing is fetched and every finding is the model's own;
// holding claims to fetched pages there would strip every source.
func TestCheckAnalysisKeepsModelFindingsWhenNothingWasFetched(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "t", Sources: []string{"https://model.example/a"}}}}
	checkAnalysis(a, []agent.Finding{{URL: "https://model.example/a", Status: "unverified"}})
	if len(a.Claims[0].Sources) != 1 {
		t.Errorf("sources = %v, want the model's finding kept", a.Claims[0].Sources)
	}
}

// ---- review of the verdict pass: each test names the hole it closes ------

// With every recommendation blocked, the summarizer's own answer section went
// through untouched, and it could state a blocked choice.
func TestNoApprovedRecommendationReplacesTheSummarizersAnswer(t *testing.T) {
	findings, a := decisionFixture()
	governAll(a, &agent.FactCheckResult{}, nil, findings)
	sum := withAnswer(&agent.Summary{Report: "## Answer\n\nChoose Node-based.\n\n## Why\n\nx"}, a)
	if strings.Contains(sum.Report, "Choose Node-based") || !strings.Contains(sum.Report, englishLabels[noApprovalEvidence]) {
		t.Errorf("report = %q, want the no-approval answer in place of the summarizer's", sum.Report)
	}
}

// Recommendations with no claims skipped the check and counted as approved,
// and a prose verdict's invented quote was listed as confirmed.
func TestAnalysisWithoutClaimsApprovesNothing(t *testing.T) {
	findings, _ := decisionFixture()
	a := &agent.Analysis{Recommendations: []agent.Recommendation{{Choose: "X", When: "w"}}}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "p1", Claim: "X is cheap", Status: "supported", Evidence: []agent.Evidence{{Source: "1", Quote: "not on the page"}}},
	}}
	governAll(a, fc, nil, findings)
	if len(approvedUnits(a)) != 0 {
		t.Error("a recommendation naming no claim was approved")
	}
	if len(fc.Verified) != 0 || len(fc.Unverified) != 1 {
		t.Errorf("verified %v, unverified %v: an invented quote was confirmed", fc.Verified, fc.Unverified)
	}
}

// With search off the findings are the model's own; a quote "located" in
// them verified the model against itself.
func TestModelFindingsCannotSupportAClaim(t *testing.T) {
	findings, a := decisionFixture()
	findings[0].Status = "unverified"
	checkAnalysis(a, findings)
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
	}}
	governAll(a, fc, nil, findings)
	if a.Claims[0].Status == statusSupported || len(approvedUnits(a)) != 0 {
		t.Errorf("c1 = %s (%s): a claim was supported by the model's own recollection", a.Claims[0].Status, a.Claims[0].Note)
	}
}

// Deleting every underscore, asterisk and backslash matched quotes the page
// does not contain, and a link whose target held parentheses never matched.
func TestLocateRemovesOnlyMarkup(t *testing.T) {
	for _, tc := range []struct {
		page, quote string
		want        bool
	}{
		{"Use `cache_size` here.", "Use cachesize here.", false},
		{"Use `cache_size` here.", "Use cache_size here.", true},
		{"Price is 2*3 dollars.", "Price is 23 dollars.", false},
		{"See [pricing](https://example.com/a_(b)) for rates.", "See pricing for rates.", true},
		{"It is _very_ fast and **cheap**.", "It is very fast and cheap.", true},
		{`A literal \*star\* here.`, "A literal *star* here.", true},
	} {
		if got := newPageText(tc.page).locate(tc.quote); got != tc.want {
			t.Errorf("locate(%q, %q) = %v, want %v", tc.page, tc.quote, got, tc.want)
		}
	}
}

// "## Answer ##", an indented heading and sub-headings inside the section all
// kept the summarizer's answer in the report.
func TestDropAnswerSectionVariants(t *testing.T) {
	for _, report := range []string{
		"## Answer ##\n\nChoose Blocked.\n\n## Why\n\nkept",
		"  ## Answer\n\nChoose Blocked.\n\n## Why\n\nkept",
		"## Answer\n\n### Detail\n\nChoose Blocked.\n\n## Why\n\nkept",
	} {
		if got := dropAnswerSection(report, "Answer"); strings.Contains(got, "Blocked") || !strings.Contains(got, "kept") {
			t.Errorf("dropAnswerSection(%q) = %q", report, got)
		}
	}
}

// A checker that answered in the older list shape left its "verified" list in
// the report beside claims this pass had rejected for having no verdict.
func TestOlderVerdictListsDoNotOutliveTheCheck(t *testing.T) {
	findings, a := decisionFixture()
	fc := &agent.FactCheckResult{Verified: []agent.VerifiedClaim{{Claim: "c1", Verified: true}}}
	governAll(a, fc, nil, findings)
	if len(fc.Verified) != 0 {
		t.Errorf("verified = %v, want none: no claim had a verdict", fc.Verified)
	}
}

// One genuine quote beside an invented one left the verdict standing on the
// invented passage.
func TestEveryQuotedPassageMustBeLocated(t *testing.T) {
	findings, a := decisionFixture()
	v := verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored.")
	v.Evidence = append(v.Evidence, agent.Evidence{Source: "1", Quote: "and it is free under 1 GB"})
	governAll(a, &agent.FactCheckResult{Verdicts: []agent.Verdict{v}}, nil, findings)
	if a.Claims[0].Status == statusSupported {
		t.Error("a verdict with an invented passage stood on the genuine one")
	}
}

// The fallback report kept the analyzer's high confidence after a fact-check
// that did not run.
func TestFallbackAfterFailedCheckIsLowConfidence(t *testing.T) {
	findings, a := decisionFixture()
	a.Confidence = "high"
	governAll(a, nil, errors.New("timeout"), findings)
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	res, _ := d.partial(context.Background(), newTestPlan("quick", nil), findings, a, nil, nil, "report writing failed", errors.New("500"))
	if res.Summary.Confidence != "low" || !strings.Contains(res.Summary.Report, englishLabels[noApprovalUnchecked]) {
		t.Errorf("fallback = %q, %q; want low confidence and no approval", res.Summary.Confidence, res.Summary.Report)
	}
}

// A quote copied with a decomposed accent (e + combining acute) is the same
// text as the page's precomposed one.
func TestLocateIgnoresUnicodeNormalForm(t *testing.T) {
	if !newPageText("Le caf\u00e9 est ouvert.").locate("Le cafe\u0301 est ouvert.") {
		t.Error("a quote differing only in normal form was not located")
	}
}

// Research sources are often PDFs and wikis: a sentence split by a hyphen at
// a line end, a citation marker inside it, a ligature character. Each lost a
// correct claim on a history question.
func TestLocateThroughPDFAndWikiArtifacts(t *testing.T) {
	for _, tc := range []struct{ page, quote string }{
		{"put aside  capital  re-\nserves as a cushion", "put aside capital reserves as a cushion"},
		{"derivatives markets.[\\[43\\]](https://w.example/x#cite_note-43)\n These markets", "derivatives markets. These markets"},
		{"markets.[43] These", "markets. These"},
		{"the \ufb01nancial system", "the financial system"},
		{"a well-\nknown case", "a well-known case"},
		{"due to the securitization of _subprime_ _mortgages_ into *mortgage-backed* *securities*", "due to the securitization of subprime mortgages into mortgage-backed securities"},
		{"1.  Reply false if term &lt; currentTerm (§5.1)", "1. Reply false if term < currentTerm (§5.1)"},
		{"| HP Split Systems  <br>(Ducted) | ≥ 8.1 HSPF2 |", "| HP Split Systems \n(Ducted) | ≥ 8.1 HSPF2 |"},
	} {
		if !newPageText(tc.page).locate(tc.quote) {
			t.Errorf("locate(%q, %q) = false", tc.page, tc.quote)
		}
	}
	// The number is what the quote is evidence of: text whose digits the PDF
	// did not encode readably cannot vouch for one.
	if newPageText("more than \uf653\uf644 billion").locate("more than 180 billion") {
		t.Error("a number the page does not show was located")
	}
}

// Supported premises do not make a recommendation follow: the check judges
// the inference too, and a recommendation it does not find following, or
// does not judge, is blocked.
func TestRecommendationMustFollowFromItsClaims(t *testing.T) {
	quote := "Serverless is billed per GB-hour of data stored."
	for _, tc := range []struct {
		name string
		inf  []agent.Inference
		want bool
	}{
		{"follows", follows("r1"), true},
		{"does not follow", []agent.Inference{{ID: "r1", Follows: false, Reason: "billing says nothing about traffic"}}, false},
		{"not judged", nil, false},
		{"judged twice", append(follows("r1"), agent.Inference{ID: "r1", Follows: false}), false},
	} {
		findings, a := decisionFixture()
		a.Recommendations = a.Recommendations[:1]
		fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c1", "supported", "1", quote)}, Inferences: tc.inf}
		governAll(a, fc, nil, findings)
		if got := len(approvedUnits(a)) == 1; got != tc.want {
			t.Errorf("%s: approved = %v (%s), want %v", tc.name, got, a.Recommendations[0].Blocked, tc.want)
		}
	}
	findings, a := decisionFixture()
	fc := &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "r9", Follows: true}}}
	if unknown := governAll(a, fc, nil, findings); !slices.Contains(unknown, "r9") {
		t.Errorf("unknown = %v, want the invented recommendation r9", unknown)
	}
}

// With one option approved and the other blocked, the answer read as a win
// for the one; the other is now named as not established, with the claim
// that failed.
func TestAnswerNamesTheOptionsNotEstablished(t *testing.T) {
	findings, a := decisionFixture()
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
		verdict("c2", "partial", "1", "save up to 55%"),
	}, Inferences: follows("r1", "r2", "r3")}
	governAll(a, fc, nil, findings)
	got := renderAnswer(a)
	// The blocked option is named, in the reader's words; why the check
	// held it back is the audit's.
	if !strings.Contains(got, "Not confirmed by the sources") ||
		!strings.Contains(got, "- Node-based\n") || strings.Contains(got, "partial") {
		t.Errorf("answer does not name the blocked option alone:\n%s", got)
	}
	governAll(a, nil, errors.New("timeout"), findings)
	if got := renderAnswer(a); strings.Contains(got, "Not confirmed") {
		t.Errorf("with no fact-check there is no per-option reason to give:\n%s", got)
	}
}

// Told the program writes the answer, the summarizer still restated it in a
// paragraph above its first heading.
func TestRestatedAnswerAboveTheFirstHeadingIsDropped(t *testing.T) {
	findings, a := decisionFixture()
	governAll(a, &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
	}, Inferences: follows("r1")}, nil, findings)
	sum := withAnswer(&agent.Summary{Report: "Serverless is the pick for everyone.\n\n## How billing works\n\nx"}, a)
	if strings.Contains(sum.Report, "pick for everyone") || !strings.Contains(sum.Report, "## How billing works") {
		t.Errorf("report = %q, want the restatement dropped and the explanation kept", sum.Report)
	}
	if got := dropLeadingProse("no headings at all"); got != "no headings at all" {
		t.Errorf("a report with no heading lost its text: %q", got)
	}
}

// A revision may cite only claims that passed and must revise a blocked
// recommendation; the pass cannot add more than maxRevisions.
func TestAcceptRevisionsOnlyOnSupportedClaims(t *testing.T) {
	findings, a := decisionFixture()
	governAll(a, &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
		verdict("c2", "partial", "1", "save up to 55%"),
	}, Inferences: follows("r1", "r2", "r3")}, nil, findings)
	added := acceptRevisions(a, &agent.Analysis{Recommendations: []agent.Recommendation{
		{Revises: "r2", Choose: "Node-based", When: "billing by the hour suits you", Claims: []string{"c1"}},
		{Revises: "r2", Choose: "Node-based", When: "you want 90% off", Claims: []string{"c2"}},
		{Revises: "r1", Choose: "Serverless", When: "again", Claims: []string{"c1"}},
		{Revises: "r2", Choose: "Node-based", When: "no claim"},
	}})
	if u, _ := unitByID(a, added[0]); len(added) != 1 || u.r.When != "billing by the hour suits you" {
		t.Errorf("accepted %v, want only the revision of a blocked recommendation on supported claims", added)
	}
	_, fresh := decisionFixture()
	governAll(fresh, &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
	}}, nil, findings)
	var many []agent.Recommendation
	for range 10 {
		fresh.Recommendations = append(fresh.Recommendations, agent.Recommendation{Choose: "x", Blocked: "unsupported"})
		many = append(many, agent.Recommendation{Revises: fmt.Sprintf("r%d", len(fresh.Recommendations)), Choose: "x", When: "y", Claims: []string{"c1"}})
	}
	if got := acceptRevisions(fresh, &agent.Analysis{Recommendations: many}); len(got) != maxRevisions {
		t.Errorf("accepted %d revisions, want the cap of %d", len(got), maxRevisions)
	}
}

// An approved revision takes its original's place in the answer; a revision
// that was blocked too leaves the original named as not established.
func TestApprovedRevisionReplacesItsOriginal(t *testing.T) {
	findings, a := decisionFixture()
	a.Recommendations = a.Recommendations[:2]
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
		verdict("c2", "partial", "1", "save up to 55%"),
	}, Inferences: follows("r1", "r2")}
	governAll(a, fc, nil, findings)
	added := acceptRevisions(a, &agent.Analysis{Recommendations: []agent.Recommendation{{Revises: "r2", Choose: "Node-based", When: "hourly billing suits you", Claims: []string{"c1"}}}})
	judgeRevisions(a, added, fc, &agent.FactCheckResult{Inferences: follows("r3")})
	got := renderAnswer(a)
	if !strings.Contains(got, "- **Node-based**: hourly billing suits you") || strings.Contains(got, "Not confirmed") {
		t.Errorf("answer does not show the revision in place of the original:\n%s", got)
	}
	a.Recommendations[2].Blocked = "it does not follow from its claims: r"
	if got := renderAnswer(a); !strings.Contains(got, "Not confirmed") || !strings.Contains(got, "Node-based") {
		t.Errorf("with the revision blocked the original should be named as not established:\n%s", got)
	}
}

// A Spanish report read "Not established in this run" and "partial" between
// Spanish sentences. The analysis gives the program's words in the
// question's language; one that could break the report's Markdown is not
// used, and a missing one falls back to English.
func TestAnswerUsesTheAnalysisLabels(t *testing.T) {
	findings, a := decisionFixture()
	a.Labels = map[string]string{"answer": "Respuesta", "not_established": "No establecido en esta ejecuci\u00f3n",
		"partial": "parcial", "does_not_follow": "## injected"}
	governAll(a, &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
		verdict("c2", "partial", "1", "save up to 55%"),
	}, Inferences: follows("r1", "r2", "r3")}, nil, findings)
	got := renderAnswer(a)
	for _, want := range []string{"## Respuesta\n", "No establecido en esta ejecuci\u00f3n:"} {
		if !strings.Contains(got, want) {
			t.Errorf("answer lacks %q:\n%s", want, got)
		}
	}
	if label(a, "does_not_follow") != englishLabels["does_not_follow"] {
		t.Error("a label carrying Markdown was used")
	}
	sum := withAnswer(&agent.Summary{Report: "## Respuesta\n\nPython gana.\n\n## Por qu\u00e9\n\nx"}, a)
	if strings.Contains(sum.Report, "Python gana") {
		t.Errorf("the summarizer's localized answer section was kept:\n%s", sum.Report)
	}
}

// ---- checker eval cases (testdata/checker) --------------------------------

// checkerCase is a frozen analysis with the outcome a correct fact-check and
// governance should reach. make eval-replay runs the live checker on them;
// here they are only held to being well formed.
type checkerCase struct {
	Name            string
	About           string                 `json:"about"`
	Question        string                 `json:"question,omitempty"`
	Findings        []agent.Finding        `json:"findings"`
	Claims          []agent.Claim          `json:"claims"`
	Recommendations []agent.Recommendation `json:"recommendations"`
	Conclusions     []agent.Recommendation `json:"conclusions"`
	Computations    []agent.Computation    `json:"computations"`
	Expect          struct {
		Supported    []string `json:"supported"`
		NotSupported []string `json:"not_supported"`
		Approved     []string `json:"approved"`
		Blocked      []string `json:"blocked"`
		// Revised are blocked units whose revision is judged too.
		Revised []wantRevision `json:"revised,omitempty"`
	} `json:"expect"`
}

// wantRevision is what the approved revision of a blocked unit must do: write
// each figure of Keeps, cite a claim of each group of Cites, and have a word
// that starts with one of each group of Says: a statement can cite the claims
// for a finding and leave the finding out.
type wantRevision struct {
	Of    string     `json:"of"`
	Keeps []string   `json:"keeps"`
	Cites [][]string `json:"cites"`
	Says  [][]string `json:"says"`
}

const revisedAsAsked = "revised"

// outcome is revisedAsAsked, or what is wrong with the revision a has.
func (w wantRevision) outcome(a *agent.Analysis) string {
	out := "not revised"
	for _, u := range units(a) {
		if u.r.Revises != w.Of {
			continue
		}
		if out = w.fault(*u.r); out == revisedAsAsked {
			return out
		}
	}
	return out
}

func (w wantRevision) fault(r agent.Recommendation) string {
	if r.Blocked != "" {
		return "blocked: " + r.Blocked
	}
	for _, figure := range w.Keeps {
		if len(compute.Unstated(figure, statement(r))) > 0 {
			return "drops " + figure + ": " + statement(r)
		}
	}
	for _, any := range w.Cites {
		if !slices.ContainsFunc(any, func(id string) bool { return slices.Contains(r.Claims, id) }) {
			return "cites none of " + strings.Join(any, ", ") + ": " + statement(r)
		}
	}
	for _, any := range w.Says {
		if !slices.ContainsFunc(words(statement(r)), func(word string) bool {
			return slices.ContainsFunc(any, func(start string) bool { return strings.HasPrefix(word, start) })
		}) {
			return "says none of " + strings.Join(any, ", ") + ": " + statement(r)
		}
	}
	return revisedAsAsked
}

func loadCheckerCases(t *testing.T) []checkerCase {
	t.Helper()
	paths, _ := filepath.Glob("testdata/checker/*.json")
	if len(paths) == 0 {
		t.Fatal("no checker cases in testdata/checker")
	}
	var out []checkerCase
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var c checkerCase
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		c.Name = strings.TrimSuffix(filepath.Base(p), ".json")
		for i := range c.Findings {
			c.Findings[i].Status = "ok"
		}
		out = append(out, c)
	}
	return out
}

// A case whose expectation names a claim or recommendation it does not have,
// or cites a page it does not hold, would score nonsense.
func TestCheckerCasesAreWellFormed(t *testing.T) {
	for _, c := range loadCheckerCases(t) {
		pages, claims := map[string]bool{}, map[string]bool{}
		for _, f := range c.Findings {
			pages[f.URL] = true
		}
		for _, cl := range c.Claims {
			claims[cl.ID] = true
			for _, s := range cl.Sources {
				if !pages[s] {
					t.Errorf("%s: %s cites %s, not one of its pages", c.Name, cl.ID, s)
				}
			}
		}
		for _, id := range append(c.Expect.Supported, c.Expect.NotSupported...) {
			if !claims[id] {
				t.Errorf("%s: expectation names claim %s it does not have", c.Name, id)
			}
		}
		a := &agent.Analysis{Recommendations: c.Recommendations, Conclusions: c.Conclusions}
		for _, id := range append(c.Expect.Approved, c.Expect.Blocked...) {
			if _, ok := unitByID(a, id); !ok {
				t.Errorf("%s: expectation names %s, which it does not have", c.Name, id)
			}
		}
		if c.About == "" || len(c.Expect.Supported)+len(c.Expect.Approved) == 0 {
			t.Errorf("%s: a case needs what it tests and a positive expectation", c.Name)
		}
	}
}

// An expected revision needs a unit expected blocked, the question the repair
// pass is given, and claims the case has.
func TestCheckerCaseRevisionsAreWellFormed(t *testing.T) {
	for _, c := range loadCheckerCases(t) {
		ids := claimIDs(c.Claims)
		for _, w := range c.Expect.Revised {
			if !slices.Contains(c.Expect.Blocked, w.Of) || c.Question == "" {
				t.Errorf("%s: a revision of %s needs it expected blocked, and the question", c.Name, w.Of)
			}
			for _, id := range slices.Concat(w.Cites...) {
				if !slices.Contains(ids, id) {
					t.Errorf("%s: the revision of %s is to cite %s, not a claim", c.Name, w.Of, id)
				}
			}
		}
	}
}

// ---- conclusions: the answer of a question that asks for no choice --------

// conclusionFixture is an explanatory answer on one fetched page.
func conclusionFixture() ([]agent.Finding, *agent.Analysis) {
	page := "Raft elects a leader when a follower's election timeout expires. A candidate needs votes from a majority of servers."
	findings := []agent.Finding{{URL: "https://raft.example/paper", Status: "ok", Content: page}}
	a := &agent.Analysis{
		Answer: "UNCHECKED PROSE",
		Claims: []agent.Claim{
			{ID: "c1", Text: "A follower starts an election when its election timeout expires.", Sources: []string{"https://raft.example/paper"}},
			{ID: "c2", Text: "A candidate needs votes from a majority of servers.", Sources: []string{"https://raft.example/paper"}},
			{ID: "c3", Text: "Elections always finish within one round.", Sources: []string{"https://raft.example/paper"}},
		},
		Conclusions: []agent.Recommendation{
			{Statement: "An election starts on a follower's timeout and is won with a majority of votes.", Claims: []string{"c1", "c2"}},
			{Statement: "An election always settles within a single round.", Claims: []string{"c3"}},
		},
	}
	return findings, a
}

// An explanatory answer was unchecked prose while a choice was held to its
// premises: conclusions are governed the same way, by k IDs.
func TestConclusionsAreGovernedLikeRecommendations(t *testing.T) {
	findings, a := conclusionFixture()
	governAll(a, &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Raft elects a leader when a follower's election timeout expires."),
		verdict("c2", "supported", "1", "A candidate needs votes from a majority of servers."),
		verdict("c3", "insufficient", "1", "A candidate needs votes"),
	}, Inferences: follows("k1", "k2")}, nil, findings)
	got := renderAnswer(a)
	if !strings.Contains(got, "- An election starts on a follower's timeout and is won with a majority of votes.") {
		t.Errorf("the approved conclusion is not the answer:\n%s", got)
	}
	if !strings.Contains(got, "Not confirmed by the sources") || strings.Contains(got, "always settles") {
		t.Errorf("the blocked conclusion is not named as not established:\n%s", got)
	}
	if p := unmarked.Replace(claimsToCheck(a)); !strings.Contains(p, "k1: conclude: An election starts") || !strings.Contains(p, "premise c2:") {
		t.Errorf("the fact-check is not given the conclusion with its premises:\n%s", p)
	}
	if p := summarizePrompt("q", a, &agent.FactCheckResult{}, findings, true); strings.Contains(p, "UNCHECKED PROSE") {
		t.Error("the analyzer's prose reached the summarizer beside its checked conclusions")
	}
}

// An analysis with claims and no conclusion at all used to get the
// summarizer's unchecked answer; the answer now says nothing was concluded.
func TestNoConclusionStatedIsSaid(t *testing.T) {
	findings, a := conclusionFixture()
	a.Conclusions = nil
	governAll(a, &agent.FactCheckResult{}, nil, findings)
	sum := withAnswer(&agent.Summary{Report: "## Answer\n\nRaft is simple.\n\n## How it works\n\nx"}, a)
	if strings.Contains(sum.Report, "Raft is simple") || !strings.Contains(sum.Report, englishLabels["no_conclusion"]) {
		t.Errorf("report = %q, want the no-conclusion answer in place of the summarizer's", sum.Report)
	}
}

// The repair pass revises a blocked conclusion as it does a recommendation,
// and only as a conclusion.
func TestRepairRevisesAConclusion(t *testing.T) {
	findings, a := conclusionFixture()
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", "1", "Raft elects a leader when a follower's election timeout expires."),
		verdict("c2", "supported", "1", "A candidate needs votes from a majority of servers."),
	}, Inferences: []agent.Inference{{ID: "k1", Follows: false, Reason: "says nothing of ties"}, {ID: "k2", Follows: true}}}
	governAll(a, fc, nil, findings)
	added := acceptRevisions(a, &agent.Analysis{
		Conclusions:     []agent.Recommendation{{Revises: "k1", Statement: "A follower whose timeout expires stands for election.", Claims: []string{"c1"}}},
		Recommendations: []agent.Recommendation{{Revises: "k1", Choose: "x", When: "y", Claims: []string{"c1"}}},
	})
	if len(added) != 1 || added[0] != "k3" {
		t.Fatalf("added %v, want only the conclusion revising k1, as k3", added)
	}
	judgeRevisions(a, added, fc, &agent.FactCheckResult{Inferences: follows("k3")})
	got := renderAnswer(a)
	if !strings.Contains(got, "- A follower whose timeout expires stands for election.") || strings.Contains(got, "won with a majority") {
		t.Errorf("the revision does not replace the original conclusion:\n%s", got)
	}
}

// Claim IDs the analyzer wrote into a statement reached the answer:
// "... two deployment options (c1), and ... (c3)".
func TestAnswerStatementsCarryNoClaimIDs(t *testing.T) {
	for in, want := range map[string]string{
		"two deployment options (c1), and fixed needs (c3)": "two deployment options, and fixed needs",
		"up to 300 nodes (c9, c10); scaling (c9 and c11)":   "up to 300 nodes; scaling",
		"a figure (in c1 units) stays":                      "a figure (in c1 units) stays",
	} {
		if got := readerText(in); got != want {
			t.Errorf("readerText(%q) = %q, want %q", in, got, want)
		}
	}
}

// The page shows a claim's quote inside the page text the check located it
// in, so the sidecar carries that text and resolves each quote's source the
// way governance does: "#1" is the first finding, a URL matches canonically,
// and a page the run only saw in a search result has no stored text.
func TestMetaResolvesQuotesToStoredPages(t *testing.T) {
	res := testResult()
	res.Findings = []agent.Finding{
		{Title: "A", URL: "https://example.com/a", Content: "The cell reached 400 Wh/kg in tests.", Status: "ok"},
		{Title: "B", URL: "https://example.com/b", Content: "snippet", Status: "unverified"},
		// Hostless: its canonical URL is "", the key a source naming no page
		// looks up, so it must back nothing.
		{Title: "C", URL: "/", Content: "hostless text", Status: "ok"},
	}
	res.FactCheck = &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: "supported", Evidence: []agent.Evidence{
			{Source: "#1", Quote: "reached 400 Wh/kg"},
			{Source: "https://EXAMPLE.com/a/", Quote: "an invented sentence"},
		}},
		{ID: "c2", Status: "supported", Evidence: []agent.Evidence{{Source: "https://example.com/b", Quote: "snippet"}}},
		{ID: "c3", Status: "supported", Evidence: []agent.Evidence{{Source: "//", Quote: "hostless text"}}},
	}}
	m := BuildMeta(res, nil, "quick", 0, 0)
	if m.Pages["https://example.com/a"] != res.Findings[0].Content || len(m.Pages) != 1 {
		t.Errorf("pages = %v, want only the fetched page's text", m.Pages)
	}
	want := []MetaPassage{
		{Verdict: 0, Page: "https://example.com/a", Quote: "reached 400 Wh/kg", Located: true},
		{Verdict: 0, Page: "https://example.com/a", Quote: "an invented sentence"},
		{Verdict: 1, Quote: "snippet"},
		{Verdict: 2, Quote: "hostless text"},
	}
	if !slices.Equal(m.Passages, want) {
		t.Errorf("passages =\n%+v\nwant\n%+v", m.Passages, want)
	}
	// The sidecar reports what governance concluded, so governance must not
	// locate the quote either.
	if quotesLocated(res.FactCheck.Verdicts[2].Evidence, res.Findings, fetchedPages(res.Findings)) {
		t.Error("governance located a quote whose source names no page in a hostless page")
	}
}

// The browser page reads the sidecar by its JSON keys: a renamed struct tag
// would blank a panel with no test failing. Every key the page reads is here.
func TestMetaKeepsTheKeysTheAuditPageReads(t *testing.T) {
	res := testResult()
	res.Findings = []agent.Finding{{Title: "A", URL: "https://example.com/a", Content: "The cell reached 400 Wh/kg.", Status: "ok"}}
	unit := agent.Recommendation{Choose: "x", When: "y", Statement: "s", Claims: []string{"c1"}, Blocked: "b", Failed: []string{"c1"}, Revises: "r1"}
	res.Analysis = &agent.Analysis{
		Interpretation:  "i",
		Claims:          []agent.Claim{{ID: "c1", Text: "t", Option: "o", Criterion: "c", Scope: "s", Sources: []string{"https://example.com/a"}, Status: "supported", Note: "n"}},
		Conclusions:     []agent.Recommendation{unit},
		Recommendations: []agent.Recommendation{unit},
	}
	res.FactCheck = &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: "supported", Reason: "r", Evidence: []agent.Evidence{{Source: "#1", Quote: "reached 400 Wh/kg"}}},
	}}
	res.Error = "e"
	b, err := json.Marshal(BuildMeta(res, nil, "quick", 10, 1))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	unitKeys := []string{"statement", "choose", "when", "claims", "blocked", "failed", "revises"}
	paths := []string{"question", "sources", "tokens", "depth", "timestamp", "error", "pages",
		"analysis.interpretation", "fact_check.verdicts.0.id", "fact_check.verdicts.0.status", "fact_check.verdicts.0.reason",
		"passages.0.verdict", "passages.0.page", "passages.0.quote", "passages.0.located",
		"citations.0.url", "citations.0.title", "citations.0.status", "citations.0.cited"}
	for _, k := range []string{"id", "claim", "status", "note", "option", "criterion", "scope", "sources"} {
		paths = append(paths, "analysis.claims.0."+k)
	}
	for _, k := range unitKeys {
		paths = append(paths, "analysis.conclusions.0."+k, "analysis.recommendations.0."+k)
	}
	for _, p := range paths {
		var v any = doc
		for _, k := range strings.Split(p, ".") {
			switch n := v.(type) {
			case map[string]any:
				v = n[k]
			case []any:
				i, _ := strconv.Atoi(k)
				if i >= len(n) {
					v = nil
					break
				}
				v = n[i]
			default:
				v = nil
			}
		}
		if v == nil {
			t.Errorf("sidecar has no %s, which the audit page reads", p)
		}
	}
}

// A run whose search server is down said only "every search failed
// (unavailable)" and a transport error; it now says what to check.
func TestSearchFailureSaysWhatToCheck(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := "http://" + ln.Addr().String()
	_ = ln.Close()
	_, searchErr := tools.NewSearXNGClient(addr, time.Second).Search(context.Background(), "q")
	d := &Driver{searchErr: searchErr}
	got := d.searchFailure(nil).Error()
	for _, want := range []string{"no search answered", "cannot reach SearXNG at " + addr, "SEARXNG_URL", "doctor"} {
		if !strings.Contains(got, want) {
			t.Errorf("run error %q does not mention %q", got, want)
		}
	}
	if strings.Contains(got, "dial tcp") {
		t.Errorf("run error still carries the raw transport error: %q", got)
	}
}

// A hosted engine nothing answered at has no address to fix: pointing at
// SEARXNG_URL sent the reader to a setting the run did not use.
func TestHostedSearchFailureDoesNotBlameSearXNG(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := "http://" + ln.Addr().String()
	_ = ln.Close()
	_, searchErr := tools.NewExaClient(addr, "k", time.Second).Search(context.Background(), "q")
	got := (&Driver{searchErr: searchErr}).searchFailure(nil).Error()
	if !strings.Contains(got, "cannot reach Exa") || strings.Contains(got, "SEARXNG_URL") {
		t.Errorf("run error = %q", got)
	}
}

// A plan handed back with --plan was written or edited by hand. It cannot
// ask for a tier that does not exist, run with no sub-topics, or claim a
// budget larger than its tier and sub-topic count allow.
func TestReadPlanMakesAnEditedPlanSafeToRun(t *testing.T) {
	for name, in := range map[string]string{
		"not json":      "{",
		"no question":   `{"depth":{"key":"quick"},"sub_topics":[{"name":"a"}]}`,
		"unknown tier":  `{"question":"q","depth":{"key":"deeep"},"sub_topics":[{"name":"a"}]}`,
		"no sub-topics": `{"question":"q","sub_topics":[{"name":"  "}]}`,
	} {
		if _, err := ReadPlan(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	long := strings.Repeat("long sub-topic name ", 4)
	p, err := ReadPlan(strings.NewReader(`{"question":"q","depth":{"key":"standard","max_sources":99},
		"max_sources":999,"sub_topics":[{"id":"x","name":"a","query":"qa"},{"id":"x","name":"` + long + `"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	// A planner name runs past the brief's cap, and the fallback search
	// sends it: it must come back whole.
	if p.SubTopics[1].Name != strings.TrimSpace(long) {
		t.Errorf("name = %q, want it whole", p.SubTopics[1].Name)
	}
	if p.SubTopics[0].ID != "1" || p.SubTopics[1].ID != "2" || p.SubTopics[0].Query != "qa" {
		t.Errorf("sub-topics = %+v, want renumbered 1, 2 with their queries kept", p.SubTopics)
	}
	if p.Depth.MaxSources != 4 || p.MaxSources != 8 {
		t.Errorf("budget = tier %d, run %d; want the standard tier's 4 per sub-topic, 8 in all", p.Depth.MaxSources, p.MaxSources)
	}
}

// The browser's plan review showed the per-topic budget from hand copies of
// the tiers and the run cap, which drifted from DepthModes. It now has the
// server work the budget out (/api/plan) and draws its settings from
// ui.Settings, so no copy may come back. Follow-up rows are still ordered
// by their ID prefix, which the page cannot import.
func TestBrowserPageCopiesMatch(t *testing.T) {
	page := webPage(t)
	if want := `id.startsWith("` + followUpPrefix + `")`; !strings.Contains(page, want) {
		t.Errorf("the serve page does not have %s", want)
	}
	for _, copied := range []string{"TIER_SOURCES", "RUN_SOURCES", `value="quick"`, `value="deep"`} {
		if strings.Contains(page, copied) {
			t.Errorf("the serve page has its own copy of the tiers again: %s", copied)
		}
	}
}

// askMeta is a finished run's sidecar: one long page whose pricing passage
// lies past the excerpt a run's prompt showed, and one unrelated page.
func askMeta() *Meta {
	filler := strings.Repeat("The project began as a hobby and grew a community over the years. ", 60)
	return &Meta{
		Question: "Is Acme worth it?",
		Report:   "## Answer\n\nAcme is fast.",
		Analysis: &agent.Analysis{Interpretation: "worth it for a small team", Claims: []agent.Claim{
			{ID: "c1", Text: "Acme is fast", Status: "supported", Sources: []string{"https://a.example/acme"}},
			{ID: "c2", Text: "Acme is cheap", Status: "insufficient"},
		}},
		Citations: []MetaCitation{
			{Title: "Acme docs", URL: "https://a.example/acme", Status: "ok"},
			{Title: "Weather", URL: "https://b.example/", Status: "degraded"},
		},
		Pages: map[string]string{
			"https://a.example/acme": filler + "\n\n## Pricing\n\nAcme costs 12 euros per seat per month.\n\n" + filler,
			"https://b.example/":     "It will rain tomorrow.",
		},
	}
}

func callTool(t *testing.T, m *Meta, name, args string) string {
	t.Helper()
	for _, tl := range SourceTools(m) {
		if tl.Name() == name {
			out, err := tl.(interface {
				Call(context.Context, string) (any, error)
			}).Call(context.Background(), args)
			if err != nil {
				t.Fatalf("%s(%s): %v", name, args, err)
			}
			return fmt.Sprint(out)
		}
	}
	t.Fatalf("no tool %q", name)
	return ""
}

// A follow-up is answered from the run's pages in full, not from the 1500
// characters a run's prompt showed of each: the passage it asks about can be
// anywhere in the page, and the page is named however the model spells it.
func TestSourceToolsReadTheSidecar(t *testing.T) {
	m := askMeta()
	if got := callTool(t, m, "read_source", `{"url":"https://A.example/acme/","about":"pricing per seat"}`); !strings.Contains(got, "12 euros per seat") {
		t.Errorf("read_source did not return the pricing passage:\n%.300s", got)
	}
	if got := callTool(t, m, "read_source", `{"url":"https://elsewhere.example/","about":"x"}`); !strings.Contains(got, "https://a.example/acme") {
		t.Errorf("an unknown URL should be answered with the run's sources, got %q", got)
	}
	// Runs before 0.5 saved no page text: the model is told so, not handed
	// an empty list of pages to choose from.
	old := &Meta{Question: "q", Citations: m.Citations}
	for _, call := range [][2]string{{"read_source", `{"url":"https://a.example/acme","about":"x"}`}, {"search_sources", `{"query":"acme"}`}} {
		if got := callTool(t, old, call[0], call[1]); !strings.Contains(got, "saved no page text") {
			t.Errorf("%s on a run without pages = %q", call[0], got)
		}
	}
	got := callTool(t, m, "search_sources", `{"query":"acme pricing seat"}`)
	if !strings.Contains(got, "https://a.example/acme") || strings.Contains(got, "https://b.example/") {
		t.Errorf("search_sources should find the Acme page and not the weather:\n%s", got)
	}
}

// The model is told up front what the run decided, claim by claim: a claim
// the fact-check did not pass must not come back as fact in a follow-up.
func TestRunOverviewCarriesClaimStatus(t *testing.T) {
	o := RunOverview(askMeta())
	for _, want := range []string{"Is Acme worth it?", "Acme is fast.", "c2", "Acme is cheap", "insufficient", "Acme docs", "https://a.example/acme", "worth it for a small team"} {
		if !strings.Contains(o, want) {
			t.Errorf("overview lacks %q:\n%s", want, o)
		}
	}
}

// LoadMeta reads back the sidecar WriteMetadata wrote.
func TestLoadMetaReadsTheSidecar(t *testing.T) {
	path, err := saveMeta(*askMeta(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := LoadMeta(path)
	if err != nil || m.Pages["https://b.example/"] != "It will rain tomorrow." {
		t.Fatalf("LoadMeta = %v, %v", m, err)
	}
	if _, err := LoadMeta(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing sidecar loaded")
	}
}

func TestDecodeMetaRejectsNonRunsAndAcceptsLegacyRuns(t *testing.T) {
	planJSON, err := json.Marshal(Plan{
		Question:   "How do tide pools recover after storms?",
		Depth:      DepthModes[1],
		MaxSources: 16,
		SubTopics:  []SubTopic{{ID: "1", Name: "Barnacles", Query: "intertidal barnacles"}},
		Report:     ReportSpec{Format: "brief", Words: 500},
	})
	if err != nil {
		t.Fatal(err)
	}
	clarifyJSON, err := json.Marshal(Clarified{
		Questions: []Question{{ID: "q1", Text: "Which coast?", Options: []string{"Pacific", "Atlantic"}}},
		Answers:   []Clarification{{Question: "Which coast?", Answer: "Pacific"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"plan.json", planJSON},
		{"minimal-plan.json", []byte(`{"question":"q?","sub_topics":[{"name":"a"}]}`)},
		{"questions.json", clarifyJSON},
		{"answers.json", []byte(`{"questions":[],"answers":[{"question":"a","answer":"b"}]}`)},
		{"trace.json", []byte(`{"version":1,"question":"q?","mode":"quick","plan":[{"name":"a"}]}`)},
		{"empty-object.json", []byte(`{}`)},
		{"null.json", []byte(`null`)},
		{"array.json", []byte(`[]`)},
		{"corrupt.json", []byte(`not json`)},
		{"blank-question.json", []byte(`{"question":"   ","timestamp":"2026-01-01T00:00:00Z"}`)},
		{"null-timestamp.json", []byte(`{"question":"q?","timestamp":null}`)},
		{"empty-report-only.json", []byte(`{"question":"q?","report":""}`)},
	} {
		if _, err := DecodeMeta(tc.body, tc.name); err == nil {
			t.Errorf("DecodeMeta(%s) succeeded, want rejection", tc.name)
		} else if !errors.Is(err, ErrNotARun) {
			t.Errorf("DecodeMeta(%s) err = %v, want ErrNotARun", tc.name, err)
		}
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{"legacy-v010.json", `{"version":"1","question":"Legacy question?","timestamp":"2026-01-01T00:00:00Z","depth":"standard","confidence":"high","tokens":100,"sources":1,"executive_summary":"sum","report":"Body.","citations":[{"url":"https://a.example"}],"sub_agent_notes":[],"timeline":[]}`},
		{"empty-summarizer.json", `{"version":"1","question":"Summarizer failed?","timestamp":"2026-01-01T00:00:00Z","report":"","citations":[]}`},
		{"minimal-report.json", `{"question":"Minimal run?","report":"Answer."}`},
		{"minimal-citations.json", `{"question":"Minimal citations?","citations":null}`},
	} {
		if m, err := DecodeMeta([]byte(tc.body), tc.name); err != nil || m == nil {
			t.Errorf("DecodeMeta(%s) = %v, %v; want valid Meta", tc.name, m, err)
		}
	}
}

// thinkingDuringAnalyze sends reasoning from inside Analyze, the way the real
// assistant does while the analysis streams.
type thinkingDuringAnalyze struct {
	*fakeAssistant
	think func(string, bool)
}

func (s *thinkingDuringAnalyze) SetThinking(f func(string, string, bool)) {
	s.think = func(text string, first bool) { f(text, "", first) }
}

func (s *thinkingDuringAnalyze) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	if s.think != nil {
		s.think("Weigh c3\n", true)
		s.think("against c5", false)
	}
	return s.fakeAssistant.Analyze(ctx, prompt)
}

// The page builds its thinking block from these events, so they carry the
// reasoning whole, filed under the phase that thought it.
func TestJSONLCarriesThinking(t *testing.T) {
	fa := &thinkingDuringAnalyze{fakeAssistant: &fakeAssistant{}}
	var stdout bytes.Buffer
	if _, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "quick",
		JSONL: true, OutDir: t.TempDir(), Stdout: &stdout, Stderr: io.Discard}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var got []Event
	for _, ln := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err == nil && ev.Type == Thinking {
			got = append(got, ev)
		}
	}
	if len(got) != 2 {
		t.Fatalf("thinking events = %+v, want 2", got)
	}
	if got[0].Status != "start" || got[1].Status != "" {
		t.Errorf("statuses = %q, %q; want only the first marked start", got[0].Status, got[1].Status)
	}
	if got[0].Phase != "Analyze" || got[0].Detail+got[1].Detail != "Weigh c3\nagainst c5" {
		t.Errorf("thinking = %+v, want the Analyze reasoning whole", got)
	}
}

// usageDuringAnalyze reports a call's usage from inside Analyze, as the real
// assistant does when a call after the research phase ends.
type usageDuringAnalyze struct {
	*fakeAssistant
	usage func(int)
}

func (s *usageDuringAnalyze) SetUsage(f func(int)) { s.usage = f }

func (s *usageDuringAnalyze) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	if s.usage != nil {
		s.usage(4321)
	}
	return s.fakeAssistant.Analyze(ctx, prompt)
}

// The token count froze when research ended: Token events went out only
// with each new source, and the phases after it sent none until the run's
// end. A call's usage is a Token event now, in the phase that spent it.
func TestTokenTotalMovesAfterResearch(t *testing.T) {
	fa := &usageDuringAnalyze{fakeAssistant: &fakeAssistant{}}
	var stdout bytes.Buffer
	if _, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "quick",
		JSONL: true, OutDir: t.TempDir(), Stdout: &stdout, Stderr: io.Discard}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, ln := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err == nil && ev.Type == Token && ev.Tokens == 4321 {
			if ev.Phase != "Analyze" {
				t.Errorf("the total went out in phase %q, want Analyze", ev.Phase)
			}
			return
		}
	}
	t.Errorf("no token event carried the analysis's total:\n%s", stdout.String())
}

// ---- start screen ---------------------------------------------------------

func TestAskQuestion(t *testing.T) {
	cases := []struct{ name, keys, want string }{
		{"tab takes the example", "\t\r", "what is inside a neutron star?"},
		{"typed, trimmed", "  why is the sky blue \r", "why is the sky blue"},
		// An empty Enter is no question: the planner would refuse it after
		// the screen had gone.
		{"empty enter waits", "\r\rabc\r", "abc"},
		{"esc quits", "half typed\x1b", ""},
		{"ctrl-c quits", "half typed\x03", ""},
		// An arrow key is a sequence starting with Esc; it quit the screen,
		// and the question typed so far with it. Left now moves the cursor.
		{"arrow is not esc", "ab\x1b[Dc\r", "acb"},
		// The command menu: Tab completes the highlighted command, the
		// arrows move among those matching, and Enter on the start of one
		// runs it rather than an unknown "/r".
		{"tab completes a command", "/r\t\r", "/resume"},
		{"enter runs the start of one", "/m\r", "/model"},
		{"down moves the highlight", "/\x1b[B\t\r", "/model"},
		{"typing resets the highlight", "/\x1b[Bm\x1b[A\t\r", "/model"},
		{"no match is left as typed", "/x\t\r", "/x"},
		{"a space ends the command", "/r x\t\r", "/r x"},
	}
	for _, c := range cases {
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		got := askQuestion(NewByteReader([]byte(c.keys)), r, agent.Setup{}, nil, "what is inside a neutron star?", "", nil)
		if got != c.want {
			t.Errorf("%s: askQuestion = %q, want %q", c.name, got, c.want)
		}
	}
}

// The start screen is the live frame's: its title with the page's model and
// search chips, the page's "research ▸" label, the example dimmed in the
// empty box, and key hints like the brief's.
func TestStartScreenFrame(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	r.RenderStart(agent.Setup{Model: "m1", Provider: "p1", Search: "searxng (localhost:8888)", Pages: "firecrawl (localhost:3002)"}, nil, "an example?", "research failed: no key")
	frame := strings.Join(r.frameLines(), "\n")
	for _, want := range []string{"DEEP RESEARCH", "model m1 · search searxng + firecrawl",
		"research ▸ █an example?", "[enter] research   [ctrl+j] new line   [/] settings",
		// Why the last run ended is said on the screen, where it is read.
		"research failed: no key"} {
		if !strings.Contains(frame, want) {
			t.Errorf("start screen lacks %q:\n%s", want, frame)
		}
	}
	r.SetPrompt("research", "typed")
	if frame := strings.Join(r.frameLines(), "\n"); strings.Contains(frame, "an example?") {
		t.Errorf("the example stays once something is typed:\n%s", frame)
	}
}

// A newer release is one quiet line under the screen: the arrow in cyan, the
// text dim, not the yellow of a step that went wrong, and no question to
// answer. It sits beside a failure note without taking its colour.
func TestStartScreenUpdateNotice(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{Enabled: true})
	r.width, r.rows, r.plain = 100, 30, false
	note := "error: research failed: no key\n" + UpdateNote("v0.47.0", "v0.48.0", "drsh update")
	r.RenderStart(agent.Setup{}, nil, "an example?", note)
	frame := strings.Join(r.frameLines(), "\n")
	line := "drsh v0.48.0 is available (you have v0.47.0): run drsh update"
	if !strings.Contains(frame, cCyan+"↑ "+cReset+cDim+line+cReset) {
		t.Errorf("start screen lacks the dim notice with a cyan arrow:\n%q", frame)
	}
	if strings.Contains(frame, cYellow+line) || strings.Contains(frame, "[y/n]") {
		t.Errorf("notice drawn as a warning or a prompt:\n%q", frame)
	}
	if !strings.Contains(frame, "research failed: no key") {
		t.Errorf("the failure note is lost beside the notice:\n%s", frame)
	}
}

// The settings row names what is set away from its default and counts the
// rest: all eight at auto, on and standard overran the screen's width saying
// nothing was chosen. The depth at its default was shown too, and read as
// fixed until the brief, which shows it again and changes it.
func TestStartSettingsRowShowsChanges(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	r.RenderStart(agent.Setup{}, Settings(RunSettings{}), "an example?", "")
	if got := strings.Join(r.startSettingsRows(), "\n"); got != "" {
		t.Errorf("default row = %q, want none", got)
	}
	r.RenderStart(agent.Setup{}, Settings(RunSettings{Mode: "deep", Report: ReportSpec{Words: 1000}}), "an example?", "")
	row := strings.Join(r.startSettingsRows(), "\n")
	for _, want := range []string{"depth deep", "words 1000", "+12 more"} {
		if !strings.Contains(row, want) {
			t.Errorf("row lacks %q: %q", want, row)
		}
	}
	for _, hidden := range []string{"sub-topics", "follow-ups", "clarify", "effort"} {
		if strings.Contains(row, hidden) {
			t.Errorf("row shows default %q: %q", hidden, row)
		}
	}
}

// Typing a "/" opens the command menu under the box: the commands it can
// still become, what is typed of each bold, the first highlighted, and the
// menu's keys in place of the screen's.
func TestStartScreenCommandMenu(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{Enabled: true})
	r.width, r.rows, r.plain = 100, 30, false
	r.RenderStart(agent.Setup{}, nil, "an example?", "")
	r.SetCommand("/r", 0, 2)
	frame := strings.Join(r.frameLines(), "\n")
	for _, want := range []string{"▸ ", cBold + "/r" + cReset + "esume", "past runs", "complete"} {
		if !strings.Contains(frame, want) {
			t.Errorf("menu lacks %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "/model") || strings.Contains(frame, "[enter] research") {
		t.Errorf("menu shows /model or the screen's keys for /r:\n%s", frame)
	}
	r.SetCommand("why /r", 0, 6)
	if frame := strings.Join(r.frameLines(), "\n"); strings.Contains(frame, "complete") {
		t.Errorf("menu shown for a question:\n%s", frame)
	}
}

// The picker narrows its rows to those holding every word typed, arrows
// move the highlight, Enter takes it, Esc and Ctrl-C go back.
func TestPick(t *testing.T) {
	rows := []Choice{{Title: "Is fusion power close?"}, {Title: "Who designed Malmö's Turning Torso?", Note: "stopped"}, {Title: "Fusion vs fission costs"}}
	cases := []struct {
		name, keys string
		want       int
	}{
		{"enter takes the first", "\r", 0},
		{"every word must match", "fusion costs\r", 2},
		{"case and accents as typed", "malmö\r", 1},
		{"down moves", "\x1b[B\x1b[B\r", 2},
		{"up stops at the top", "\x1b[A\r", 0},
		{"down stays inside the filter", "fusion\x1b[B\x1b[B\x1b[B\r", 2},
		{"typing resets the highlight", "\x1b[Bf\r", 0},
		{"no match takes nothing", "zzz\r\x1b", -1},
		{"esc goes back", "fus\x1b", -1},
		{"ctrl-c goes back", "\x03", -1},
	}
	for _, c := range cases {
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		if got := pick(NewByteReader([]byte(c.keys)), r, "RESUME", "resume", rows); got != c.want {
			t.Errorf("%s: pick = %d, want %d", c.name, got, c.want)
		}
	}
}

// The picker is drawn as the start screen is: its title, the filter box,
// the rows with the highlighted one marked, and key hints.
func TestPickFrame(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	sp := pickSpec{title: "RESUME", label: "resume", rows: []Choice{{Title: "first run", Note: "2h ago"}, {Title: "second run"}}}
	r.RenderPick(sp, "", 0, []int{0, 1}, 1)
	frame := strings.Join(r.frameLines(), "\n")
	for _, want := range []string{"RESUME", "resume ▸ █", "    first run", "  ▸ second run", "2h ago",
		"[enter] open   [↑↓] move   [esc] back"} {
		if !strings.Contains(frame, want) {
			t.Errorf("picker lacks %q:\n%s", want, frame)
		}
	}
}

// A session's questions and answers outlive the process, beside its .json;
// a torn line (a crash mid-write) loses that turn, not the conversation.
func TestTurnsPersist(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if got, err := LoadTurns(run, ""); len(got) != 0 || err != nil {
		t.Fatalf("LoadTurns before any = %+v, %v", got, err)
	}
	for _, turn := range []agent.Turn{{Question: "q1", Answer: "a1"}, {Question: "q2", Answer: "a2"}} {
		if err := appendTurn(run, turn, ""); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(ChatLog(run), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"question":"q3","ans`)
	_ = f.Close()
	// The next turn is not glued to the torn one.
	if err := appendTurn(run, agent.Turn{Question: "q4", Answer: "a4"}, ""); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTurns(run, "")
	if err != nil || len(got) != 3 || got[0].Answer != "a1" || got[1].Question != "q2" || got[2].Question != "q4" {
		t.Fatalf("LoadTurns = %+v, %v", got, err)
	}
	if ChatLog(run) != strings.TrimSuffix(run, ".json")+".chat.jsonl" {
		t.Errorf("ChatLog = %s", ChatLog(run))
	}
}

// An edit made with no question is a line of its note alone, read back on
// the turn before it; with none before it there is nothing to note it on.
func TestAnEditWithNoQuestionGoesOnTheTurnBefore(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if noted, err := noteEdit(run, Note{Edit: "undid revision 1"}); noted || err != nil {
		t.Fatalf("NoteEdit before any question = %v, %v", noted, err)
	}
	if _, err := os.Stat(ChatLog(run)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run never asked about has a chat log: %v", err)
	}
	if err := appendTurn(run, agent.Turn{Question: "q1", Answer: "a1", Edit: "proposed an edit"}, ""); err != nil {
		t.Fatal(err)
	}
	if noted, err := noteEdit(run, Note{Edit: "saved revision 1"}); !noted || err != nil {
		t.Fatalf("NoteEdit = %v, %v", noted, err)
	}
	got, err := LoadTurns(run, "")
	if err != nil || len(got) != 1 || got[0].Edit != "proposed an edit; saved revision 1" {
		t.Fatalf("LoadTurns = %+v, %v", got, err)
	}
	if data, _ := os.ReadFile(ChatLog(run)); !strings.HasSuffix(string(data), "\n"+`{"edit":"saved revision 1"}`+"\n") {
		t.Errorf("the edit's line holds more than its note:\n%s", data)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lastAskedAt is LastAsked of the run at path, made when there is none.
func lastAskedAt(t *testing.T, path string) time.Time {
	t.Helper()
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if _, err := os.Stat(path); err != nil {
		writeFile(t, path, `{"question":"q"}`)
	}
	return LastAsked(root, filepath.Base(path))
}

// A run is dated by its last question's own time, whatever has touched the
// file since. A question saved with no time goes by the file's, kept by the
// edits noted after it.
func TestLastAskedIsTheLastQuestions(t *testing.T) {
	const old, undone = `{"question":"q","answer":"a"}` + "\n", `{"edit":"undid revision 1","asked":"2026-01-02T00:00:00Z"}` + "\n"
	const timed = `{"question":"q","answer":"a","asked":"2026-01-03T00:00:00Z"}` + "\n"
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		log  string
		want time.Time
	}{
		"none":                          {"", time.Time{}},
		"timed":                         {timed, day(3)},
		"timed, then an edit":           {timed + `{"edit":"undid revision 1"}` + "\n", day(3)},
		"untimed":                       {old, day(9)},
		"untimed, then an edit":         {old + undone, day(2)},
		"asked while an edit was noted": {old + timed + undone, day(3)},
		"an older version asks last":    {timed + old, day(9)},
	} {
		run := filepath.Join(t.TempDir(), "q-abc.json")
		if err := os.WriteFile(ChatLog(run), []byte(tc.log), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(ChatLog(run), day(9), day(9)); err != nil {
			t.Fatal(err)
		}
		if got := lastAskedAt(t, run); !got.Equal(tc.want) {
			t.Errorf("%s: LastAsked = %v, want %v", name, got, tc.want)
		}
		if tc.log == "" {
			continue
		}
		if _, err := noteEdit(run, Note{Edit: "undid revision 2"}); err != nil {
			t.Fatal(err)
		}
		if got := lastAskedAt(t, run); !got.Equal(tc.want) {
			t.Errorf("%s, after another edit: LastAsked = %v, want %v", name, got, tc.want)
		}
	}
}

// A run put back over its replacement was dated, and sorted, by what was asked
// of the replacement.
func TestARunIsDatedByItsOwnQuestions(t *testing.T) {
	const first, second = `{"version":"1","question":"q","timestamp":"2026-01-01T00:00:00Z","report":"a","pages":{}}`,
		`{"question":"q","timestamp":"2026-01-04T00:00:00Z","report":"b"}`
	ids := make([]string, 2)
	for i, data := range []string{first, second} {
		m, err := DecodeMeta([]byte(data), "")
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = RunID(m)
		if got, err := runIDOf(func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data)), nil }); got != ids[i] || err != nil {
			t.Errorf("runIDOf = %q, %v; want RunID's %q", got, err, ids[i])
		}
	}
	dir := t.TempDir()
	run := filepath.Join(dir, "q-abc.json")
	line := func(id string, n int) string {
		return fmt.Sprintf(`{"question":"q","answer":"a","run":%q,"asked":"2026-01-%02dT00:00:00Z"}`+"\n", id, n)
	}
	writeFile(t, ChatLog(run), line(ids[0], 3)+line(ids[1], 5))
	for _, tc := range []struct {
		json string
		day  int
	}{{first, 3}, {second, 5}} {
		writeFile(t, run, tc.json)
		made, want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, tc.day, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(run, made, made); err != nil {
			t.Fatal(err)
		}
		if got := lastAskedAt(t, run); !got.Equal(want) {
			t.Errorf("LastAsked = %v, want %v", got, want)
		}
		if all, err := Sessions(dir, nil); err != nil || len(all) != 1 || !all[0].Modified.Equal(want) {
			t.Errorf("Sessions = %+v, %v; want it dated %v", all, err, want)
		}
	}
	// A question that does not say when goes by the file's time, which the
	// other run's questions moved.
	writeFile(t, run, first)
	writeFile(t, ChatLog(run), `{"question":"q","answer":"a","run":"`+ids[0]+`"}`+"\n"+line(ids[1], 5))
	if got := lastAskedAt(t, run); !got.IsZero() {
		t.Errorf("LastAsked = %v, want none known", got)
	}
}

// The past runs' listing read a run's name its own way, and did not count the
// questions of a run the two read differently.
func TestARunHasOneNameHoweverItIsRead(t *testing.T) {
	const pages = `"pages":{"u":"text"}`
	for name, json := range map[string]string{
		"as written":                  `{"version":"1","question":"q","timestamp":"2026-01-01T00:00:00Z","report":"a",` + pages + `}`,
		"no timestamp":                `{"question":"q","report":"a",` + pages + `}`,
		"null timestamp":              `{"question":"q","timestamp":null,"report":"a",` + pages + `}`,
		"keys in any case":            `{"question":"q","report":"a","Timestamp":"2026-01-01T00:00:00Z",` + pages + `}`,
		"timestamp last":              `{"question":"q","report":"a",` + pages + `,"timestamp":"2026-01-01T00:00:00Z"}`,
		"timestamp again after pages": `{"question":"q","timestamp":"2026-01-01T00:00:00Z","report":"a",` + pages + `,"timestamp":"2026-01-02T00:00:00Z"}`,
		"report again after pages":    `{"question":"q","timestamp":"2026-01-01T00:00:00Z","report":"a",` + pages + `,"Report":"b"}`,
		"null again after pages":      `{"question":"q","timestamp":"2026-01-01T00:00:00Z","report":"a",` + pages + `,"question":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			m, err := DecodeMeta([]byte(json), "")
			if err != nil {
				t.Fatal(err)
			}
			got, err := runIDOf(func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(json)), nil })
			if err != nil || got != RunID(m) {
				t.Errorf("listed as %q (%v), saved as %q", got, err, RunID(m))
			}
			run := filepath.Join(t.TempDir(), "q-abc.json")
			writeFile(t, run, json)
			writeFile(t, ChatLog(run), `{"question":"q","answer":"a","run":"`+RunID(m)+`","asked":"2026-01-03T00:00:00Z"}`+"\n")
			if at := lastAskedAt(t, run); at.IsZero() {
				t.Error("its question is not counted")
			}
		})
	}
}

// Two runs of one question with one report, made at different times, are two,
// wherever the .json says when.
func TestRunsMadeAtDifferentTimesHaveDifferentNames(t *testing.T) {
	for _, head := range []string{"", `"timestamp":"2026-01-01T00:00:00Z",`} {
		name := func(day string) string {
			m, err := DecodeMeta([]byte(`{"question":"q",`+head+`"report":"a","pages":{},"timestamp":"2026-01-`+day+`T00:00:00Z"}`), "")
			if err != nil {
				t.Fatal(err)
			}
			return RunID(m)
		}
		if name("02") == name("03") {
			t.Errorf("both have the same name, after %q", head)
		}
	}
}

// What Copy gives is made from the .json, and is the .md the run was saved with.
func TestASavedRunsMarkdownIsItsMD(t *testing.T) {
	snippets := testResult()
	for i := range snippets.Findings {
		snippets.Findings[i].Status = "degraded"
	}
	told := testResult()
	told.Title, told.Domains, told.Model, told.Provider, told.ServedBy = "A title", []string{"go.dev"}, "m", "p", []string{"m2"}
	told.Analysis = claimed(statusContradicted, statusSupported).Analysis
	for name, res := range map[string]*agent.ResearchResult{"plain": testResult(), "snippets": snippets, "told": told, "empty": {Question: "q"}} {
		data, err := json.Marshal(BuildMeta(res, nil, "", 0, 0))
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeMeta(data, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := MetaMarkdown(m), MarkdownReport(res); got != want {
			t.Errorf("%s: from the .json\n%s\nwant the .md's\n%s", name, got, want)
		}
	}
}

// A chat log from before lines named their run has nothing to tell apart, and
// the .json beside it, which may have to be read whole, is not read.
func TestARunWithAnOldChatLogIsDatedWithoutItsJSON(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	writeFile(t, ChatLog(run), `{"question":"q","answer":"a","asked":"2026-01-03T00:00:00Z"}`+"\n")
	root, err := os.OpenRoot(filepath.Dir(run))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	at := lastAsked(root, filepath.Base(run), func() (io.ReadCloser, error) {
		t.Error("the .json was read")
		return nil, os.ErrNotExist
	})
	if at.IsZero() {
		t.Error("its question is not counted")
	}
}

// loggedLines reads a chat log line by line: when its last question says it
// was asked, and how many edits are noted. Every line must parse.
func loggedLines(t *testing.T, run string) (asked time.Time, notes int) {
	t.Helper()
	data, err := os.ReadFile(ChatLog(run))
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.Lines(data) {
		var l chatLine
		if err := json.Unmarshal(line, &l); err != nil {
			t.Fatal(err)
		}
		if l.Question != "" {
			asked = l.Asked
		} else {
			notes++
		}
	}
	return asked, notes
}

// Questions and edits saved at once, by the page and a terminal, lose
// neither a line nor the last question's time.
func TestLastAskedUnderConcurrentSaves(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if err := appendTurn(run, agent.Turn{Question: "first", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	const each = 40
	var wg sync.WaitGroup
	for i := range each {
		wg.Go(func() {
			if err := appendTurn(run, agent.Turn{Question: fmt.Sprint("q", i), Answer: "a"}, ""); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if noted, err := noteEdit(run, Note{Edit: "undid revision 1"}); err != nil || !noted {
				t.Errorf("NoteEdit = %v, %v", noted, err)
			}
		})
	}
	wg.Wait()
	turns, err := LoadTurns(run, "")
	if err != nil || len(turns) != each+1 {
		t.Fatalf("%d turns, %v; want %d", len(turns), err, each+1)
	}
	want, notes := loggedLines(t, run)
	if notes != each {
		t.Errorf("%d edits noted, want %d", notes, each)
	}
	if got := lastAskedAt(t, run); want.IsZero() || !got.Equal(want) {
		t.Errorf("LastAsked = %v, want the last question's %v", got, want)
	}
}

// Sessions are the reports directory's runs and interrupted runs, titled by
// their question, the last asked about first.
func TestSessions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write("old-1.json", `{"version":"1","question":"Old run?","timestamp":"2026-01-01T00:00:00Z","pages":{"u":"x"}}`, 3*time.Hour)
	write("new-2.json", `{"version":"1","question":"New run?","timestamp":"2026-01-02T00:00:00Z"}`, 2*time.Hour)
	write("cut-3.abc.partial.json", `{"version":1,"question":"Cut short?","plan":[{"name":"topic"}]}`, time.Hour)
	write("new-2.trace.json", `{"question":"a trace"}`, 0)
	write("notes.md", "x", 0)
	if err := os.Mkdir(filepath.Join(dir, "replay"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Asked about a minute ago: the oldest run is the latest session.
	if err := appendTurn(old, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	got, err := Sessions(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, s := range got {
		titles = append(titles, fmt.Sprintf("%s %v", s.Title, s.Interrupted))
	}
	want := []string{"Old run? false", "Cut short? true", "New run? false"}
	if !slices.Equal(titles, want) {
		t.Fatalf("Sessions = %q, want %q", titles, want)
	}
	if got[0].Path != old {
		t.Errorf("Path = %s, want %s", got[0].Path, old)
	}
}

func TestSessionsOmitsLockedCheckpoints(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	done := write("done-1.json", `{"question":"Done?","timestamp":"2026-01-01T00:00:00Z"}`)
	stopped := write("stopped-2.abc.partial.json", `{"version":1,"question":"Stopped?","plan":[{"name":"topic"}]}`)
	active := write("active-3.def.partial.json", `{"version":1,"question":"Active?","plan":[{"name":"topic"}]}`)

	got, err := Sessions(dir, func(path string) bool { return path == active })
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, s := range got {
		paths = append(paths, s.Path)
	}
	if slices.Contains(paths, active) {
		t.Fatalf("Sessions included active locked checkpoint: %v", paths)
	}
	if !slices.Contains(paths, done) || !slices.Contains(paths, stopped) {
		t.Fatalf("Sessions = %v, want both %s and %s", paths, done, stopped)
	}
}

func TestPickRowPreservesNoteInNarrowTerminal(t *testing.T) {
	note := "Dec 6 12:00 · run 2 · stopped"
	longTitle := "What is the long-term impact of coastal lighthouse automation on maritime navigation logs across Europe?"
	shortTitle := "Short question"

	for _, colored := range []bool{false, true} {
		for _, at := range []bool{false, true} {
			for _, width := range []int{50, 60, 80} {
				r := NewRenderer(&bytes.Buffer{}, Theme{Enabled: colored})
				r.width, r.rows, r.plain = width, 24, false
				row := r.pickRow(Choice{Title: longTitle, Note: note}, at)
				if w := dispWidth(row); w > width-1 {
					t.Errorf("colored=%v at=%v width=%d: row width %d exceeds %d: %q", colored, at, width, w, width-1, stripANSI(row))
				}
				plain := stripANSI(row)
				if !strings.HasSuffix(plain, "  "+note) {
					t.Errorf("colored=%v at=%v width=%d: note truncated or missing in %q", colored, at, width, plain)
				}
				if !strings.Contains(plain, "…  "+note) {
					t.Errorf("colored=%v at=%v width=%d: title not clipped with ellipsis before note in %q", colored, at, width, plain)
				}
			}
		}
	}

	// Short title is not truncated.
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 80, 24, false
	shortRow := r.pickRow(Choice{Title: shortTitle, Note: note}, true)
	if want := "  ▸ " + shortTitle + "  " + note; shortRow != want {
		t.Errorf("short row = %q, want %q", shortRow, want)
	}

	// Extremely narrow terminal (narrower than prefix + note) does not panic
	// and frameLines clamps it to terminal width.
	r.width = 20
	sp := pickSpec{title: "RESUME", label: "resume", rows: []Choice{{Title: longTitle, Note: note}}}
	r.RenderPick(sp, "", 0, []int{0}, 0)
	for _, line := range r.frameLines() {
		if w := dispWidth(line); w > r.width {
			t.Errorf("narrow frame line width %d > %d: %q", w, r.width, line)
		}
	}
}

func TestPickRowNarrowBoundaries(t *testing.T) {
	note := "Dec 6 12:00 · stopped" // 21 display columns
	title := "Long question title that overflows narrow terminals"
	cases := []struct {
		name  string
		width int
		at    bool
		want  string
	}{
		// width 29 => avail 28, room 24, title budget = 24 - 2 - 21 = 1 column.
		{"one-col-title-at", 29, true, "  ▸ …  Dec 6 12:00 · stopped"},
		{"one-col-title-plain", 29, false, "    …  Dec 6 12:00 · stopped"},
		// width 28 => avail 27, room 23, title budget = 0: drop title, keep full note.
		{"zero-col-title-at", 28, true, "  ▸ Dec 6 12:00 · stopped"},
		{"zero-col-title-plain", 28, false, "    Dec 6 12:00 · stopped"},
		// width 20 => avail 19, room 15 (< 21): prioritize status badge intact.
		{"status-priority", 20, true, "  ▸ · stopped"},
		// width 10 => avail 9, room 5 (< 9): clip status badge within width-1.
		{"ultra-narrow", 10, true, "  ▸ · st…"},
	}
	for _, tc := range cases {
		for _, colored := range []bool{false, true} {
			r := NewRenderer(&bytes.Buffer{}, Theme{Enabled: colored})
			r.width, r.rows, r.plain = tc.width, 24, false
			row := r.pickRow(Choice{Title: title, Note: note}, tc.at)
			if w := dispWidth(row); w > tc.width-1 {
				t.Errorf("%s colored=%v: width %d > %d: %q", tc.name, colored, w, tc.width-1, stripANSI(row))
			}
			if got := stripANSI(row); got != tc.want {
				t.Errorf("%s colored=%v: got %q, want %q", tc.name, colored, got, tc.want)
			}
		}
	}
}

// The ask box is the start screen's: the label between rules, the keys
// under it, and the cursor left after the label, where the terminal echoes
// what is typed. A key may hold a space.
func TestAskBox(t *testing.T) {
	var b bytes.Buffer
	AskBox(&b, true, "new research")
	// A blank row under the keys, as the start screen ends.
	want := "\n  " + strings.Repeat("─", 77) + "\n  ask ▸ \n  " + strings.Repeat("─", 77) +
		"\n  [enter] ask   [empty enter] new research   [/resume] past runs" + "\n\x1b[3A\r  ask ▸ "
	if b.String() != want {
		t.Errorf("AskBox = %q, want %q", b.String(), want)
	}
	th := Theme{Enabled: true}
	if got := th.hints("[empty enter] back"); got != "[empty enter]"+th.gray(" back") {
		t.Errorf("hints = %q", got)
	}
}

// The ask ▸ box offers the edit commands first, then every session command,
// which work there too; the research box, with no report to edit, does not
// offer them.
func TestAskCommandsOfferTheEditCommands(t *testing.T) {
	ask := AskCommandNames()
	if !slices.Equal(ask[:4], []string{"/save", "/discard", "/undo", "/diff"}) || !slices.Equal(ask[4:], CommandNames()) {
		t.Errorf("ask commands = %v", ask)
	}
	if m := askCompletions("/di"); len(m) != 2 || m[0].Title != "/discard" || m[1].Title != "/diff" {
		t.Errorf("askCompletions(/di) = %+v", m)
	}
	if slices.Contains(CommandNames(), "/save") || len(completions("/sav")) != 0 {
		t.Error("the research box offers /save")
	}
}

// The ask ▸ box reads a key at a time, as the start screen does, so its
// commands complete. Esc goes back as an empty line does; Ctrl-C and Ctrl-D
// end the questions, as they did when the terminal read the line.
func TestAskBoxRead(t *testing.T) {
	cases := []struct {
		name, keys, want string
		ok               bool
	}{
		{"a question", "  why so fast \r", "why so fast", true},
		{"tab completes a command", "/r\t\r", "/resume", true},
		{"enter runs the start of one", "/m\r", "/model", true},
		{"down moves the highlight", "/\x1b[B\r", "/discard", true},
		{"enter runs the start of an edit command", "/sa\r", "/save", true},
		{"empty enter goes back", "\r", "", true},
		{"esc goes back", "half\x1b", "", true},
		{"ctrl-c ends", "half\x03", "", false},
		{"ctrl-d ends", "\x04", "", false},
		{"tab has no example here", "\tq\r", "q", true},
		{"a letter that lowers to fewer bytes", "/dİff\r", "/dİff", true},
	}
	for _, c := range cases {
		// The size of a screen, so each key paints the box and its menu.
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		r.rows, r.width = 24, 80
		b := newAskBox(r, "new research", nil)
		if got, ok := b.read(NewByteReader([]byte(c.keys))); got != c.want || ok != c.ok {
			t.Errorf("%s: read = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// The box is the start screen's: the menu under it while a command is
// typed, keys without /resume otherwise, which the menu offers, and a blank
// row under them. A question longer than the row wraps under its first
// column, where the terminal's own line wrapped it.
func TestAskBoxLines(t *testing.T) {
	b := newAskBox(NewRenderer(&bytes.Buffer{}, Theme{}), "new research", nil)
	b.r.width = 40
	plain := b.lines("", 0, 0)
	if got := plain[len(plain)-2]; got != "  [enter] ask   [ctrl+j] new line   [empty enter] new research" || plain[len(plain)-1] != "" {
		t.Errorf("keys = %q, want them without /resume and a blank row under them", plain[len(plain)-2:])
	}
	if frame := strings.Join(b.lines("/r", 0, 2), "\n"); !strings.Contains(frame, "▸ /resume  past runs") || strings.Contains(frame, "/model") {
		t.Errorf("menu for /r:\n%s", frame)
	}
	rows := b.prompt(strings.Repeat("x", 40), 40)
	if len(rows) != 2 || !strings.HasPrefix(rows[1], strings.Repeat(" ", 8)+"x") || !strings.HasSuffix(rows[1], "█") {
		t.Errorf("long question rows = %q, want two, the second under the first's text", rows)
	}
	for _, r := range rows {
		if w := dispWidth(r); w > 40 {
			t.Errorf("row %q is %d columns wide", r, w)
		}
	}
}

// queuedInput is a terminal whose bytes are all waiting, which a scripted
// byteReader does not report until its buffer is first filled.
type queuedInput struct {
	Input
	b []byte
}

func (q *queuedInput) Next() (byte, error) { return q.NextWithin(0) }

func (q *queuedInput) NextWithin(time.Duration) (byte, error) {
	if len(q.b) == 0 {
		return 0, io.EOF
	}
	c := q.b[0]
	q.b = q.b[1:]
	return c, nil
}

// The box asks the terminal where the cursor is, and the keys typed before
// the answer are the reader's: they ate the "r" of "/r" typed quickly.
func TestCursorRowKeepsKeys(t *testing.T) {
	for _, c := range []struct {
		name, in string
		row      int
		kept     string
	}{
		{"keys before the answer", "r\x1b[12;5Rx", 12, "rx"},
		{"an arrow before the answer", "\x1b[A\x1b[3;1R", 3, "\x1b[A"},
		{"no answer", "ab", 0, "ab"},
	} {
		k := &keptInput{Input: &queuedInput{Input: NewByteReader(nil), b: []byte(c.in)}}
		row := cursorRow(k, func(string) {})
		var rest []byte
		for {
			b, err := k.Next()
			if err != nil {
				break
			}
			rest = append(rest, b)
		}
		if row != c.row || string(rest) != c.kept {
			t.Errorf("%s: row %d, keys %q; want %d, %q", c.name, row, rest, c.row, c.kept)
		}
	}
}

// A region draws each row at the position the terminal reported, asks again
// only when taking rows scrolls the screen, and leaves the cursor where it
// began once cleared. Moving back up by a count of rows landed a row short
// in Warp, and the ask box's label was drawn twice.
func TestRegionDrawsWhereTheTerminalSays(t *testing.T) {
	var out strings.Builder
	asked, at := 0, 22
	g := newRegion(func(s string) { out.WriteString(s) }, 24, 80, func() int { asked++; return at })

	g.paint([]string{"a", "b", "c"})
	if s := out.String(); asked != 1 || !strings.Contains(s, "\x1b[20;1H"+eraseRow+"a") || !strings.Contains(s, "\x1b[22;1H"+eraseRow+"c") {
		t.Fatalf("asked %d times; first paint %q, want rows 20-22 drawn at their positions", asked, s)
	}
	out.Reset()
	g.paint([]string{"a", "b", "c", "d"}) // row 23 is on the screen
	if asked != 1 || !strings.Contains(out.String(), "\x1b[23;1H"+eraseRow+"d") {
		t.Errorf("asked %d times for a row the screen had; paint %q", asked, out.String())
	}
	out.Reset()
	at = 24 // two more rows scroll the screen by one
	g.paint([]string{"a", "b", "c", "d", "e", "f"})
	if asked != 2 || !strings.Contains(out.String(), "\x1b[19;1H"+eraseRow+"a") {
		t.Errorf("asked %d times after scrolling; paint %q, want the region found again at 19", asked, out.String())
	}
	out.Reset()
	g.paint(nil)
	if s := out.String(); s != "\x1b[19;1H"+eraseToEnd {
		t.Errorf("clear = %q, want the cursor where the region began and what was under it erased", s)
	}
}

// A terminal that does not say where the cursor is gets moves relative to
// the row the region left it on, and is not asked again.
func TestRegionWithoutAnAnswer(t *testing.T) {
	var out strings.Builder
	asked := 0
	g := newRegion(func(s string) { out.WriteString(s) }, 24, 80, func() int { asked++; return 0 })
	g.paint([]string{"a", "b", "c"})
	g.paint([]string{"a", "b", "c", "d"})
	if asked != 1 {
		t.Errorf("asked %d times, want once", asked)
	}
	e := eraseRow
	want := "\r\n\n" + "\r\x1b[2A" + e + "a" + "\r\x1b[1B" + e + "b" + "\r\x1b[1B" + e + "c" +
		"\r\n" + "\r\x1b[3A" + e + "a" + "\r\x1b[1B" + e + "b" + "\r\x1b[1B" + e + "c" + "\r\x1b[1B" + e + "d"
	if out.String() != want {
		t.Errorf("relative paint = %q\nwant %q", out.String(), want)
	}
}

// Fixing a typo early in a long question meant deleting everything after
// it: the line had no cursor, and the arrows did nothing. Every box (the
// start screen, ask ▸, the brief's prompts, the pickers) reads through the
// same editor, which now moves and edits at a cursor.
func TestLineEditorMovesAndEditsAtTheCursor(t *testing.T) {
	cases := []struct{ name, keys, want string }{
		{"left then insert", "helo\x1b[Dl\r", "hello"},
		{"right after left", "ab\x1b[D\x1b[Cc\r", "abc"},
		{"home and end", "bc\x1b[Ha\x1b[Fd\r", "abcd"},
		{"ctrl-a and ctrl-e", "bc\x01a\x05d\r", "abcd"},
		{"backspace mid-line", "abxc\x1b[D\x7f\r", "abc"},
		{"delete key", "abxc\x1b[D\x1b[D\x1b[3~\r", "abc"},
		{"ctrl-left by word", "one three\x1b[1;5Dtwo \r", "one two three"},
		{"alt-b by word (macOS option-left)", "one three\x1bbtwo \r", "one two three"},
		{"ctrl-right by word", "one two\x01\x1b[1;5C!\r", "one! two"},
		{"ctrl-w deletes the word before", "one two\x17three\r", "one three"},
		{"ctrl-u deletes to the start", "abc\x1b[D\x15x\r", "xc"},
		{"ctrl-k deletes to the end", "abc\x1b[D\x1b[D\x0b\r", "a"},
		{"multi-byte rune moved over whole", "a名c\x1b[D\x1b[D\x1b[Db\r", "ba名c"},
		{"left stops at the start", "a\x1b[D\x1b[D\x1b[Db\r", "ba"},
		{"tab puts the cursor at the end", "\x1b[D\tx\r", "examplex"},
	}
	for _, c := range cases {
		got, ok := readPromptRaw(NewByteReader([]byte(c.keys)), nil, nil, promptOpts{tab: func(s string) string {
			if s == "" {
				return "example"
			}
			return s
		}})
		if !ok || got != c.want {
			t.Errorf("%s: got %q (ok=%v), want %q", c.name, got, ok, c.want)
		}
	}
	// The cursor reaches the screen: the character under it is inverted in
	// colour, the block stands before it without, and sits after the text at
	// its end.
	r := NewRenderer(&bytes.Buffer{}, Theme{Enabled: true})
	if got := r.withCursor("abc", 1); got != "a"+cInverse+"b"+cReset+"c" {
		t.Errorf("colour cursor = %q", got)
	}
	plain := NewRenderer(&bytes.Buffer{}, Theme{})
	if got := plain.withCursor("abc", 1); got != "a█bc" {
		t.Errorf("plain cursor = %q", got)
	}
	if got := plain.withCursor("abc", 3); got != "abc█" {
		t.Errorf("end cursor = %q", got)
	}
}

// The ask box wraps a long question; the cursor is drawn in its cell after
// the wrap, on whichever row it falls.
func TestAskBoxDrawsTheCursorWhereItIs(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width = 20
	b := newAskBox(r, "finish", nil)
	rows := b.prompt("abcdefghijklmnopqrstuvwxyz", 13)
	joined := strings.Join(rows, "\n")
	if !strings.Contains(joined, "█n") || strings.Count(joined, "█") != 1 {
		t.Errorf("cursor before n not drawn once:\n%s", joined)
	}
	// Without colour the block takes a column of its own; put in after the
	// wrap it made a row one column too wide, and its last letter was cut.
	for _, row := range rows {
		if dispWidth(row) > r.width {
			t.Errorf("row %q is %d columns, wider than %d", row, dispWidth(row), r.width)
		}
	}
	if !strings.Contains(strings.ReplaceAll(strings.Join(rows, ""), " ", ""), "ask▸abcdefghijklm█nopqrstuvwxyz") {
		t.Errorf("a letter was lost around the cursor:\n%s", joined)
	}
	if end := strings.Join(b.prompt("abc", 3), ""); !strings.HasSuffix(end, "abc█") {
		t.Errorf("end cursor: %q", end)
	}
	if none := strings.Join(b.prompt("abc", -1), ""); strings.Contains(none, "█") {
		t.Errorf("a kept question drew a cursor: %q", none)
	}
}

// ---- instant runs ------------------------------------------------------------

// instantRun runs q as an instant run of topics sub-topics on fa, as the
// stream a script reads.
func instantRun(t *testing.T, fa *fakeAssistant, q string, topics int) RunResult {
	t.Helper()
	res, err := Run(context.Background(), Options{Question: q, Assistant: fa, DepthMode: ModeInstant, SubTopics: topics,
		SourcesPerTopic: 2, NoFollowUps: true, OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || res.Report == nil {
		t.Fatalf("instant run: %+v, %v", res, err)
	}
	return res
}

// An instant run is the search and one answer call: no planner, no
// analysis, fact-check or report call. Its report says it was not checked,
// and the program's quote check still unquotes what no page says.
func TestInstantRunAnswersInOneCall(t *testing.T) {
	q := "How much did the telescope cost?"
	fa := &fakeAssistant{
		answer: `It "cost ten billion dollars over two decades" ([page](https://example.com/a)). ` +
			`It "was paid for entirely by one private donor" ([page](https://example.com/a)).`,
		findings: map[string][]agent.Finding{q: {{Query: q, Title: "Cost", URL: "https://example.com/a",
			Content: "The telescope cost ten billion dollars over two decades.", Status: "ok"}}},
	}
	res := instantRun(t, fa, q, 1)
	if len(fa.readings) != 0 || fa.slow.Load() != 0 {
		t.Errorf("instant run made %d plan and %d analyze, check or report calls; want none", len(fa.readings), fa.slow.Load())
	}
	if !strings.Contains(fa.answered, q) || !strings.Contains(fa.answered, "ten billion dollars over two decades") {
		t.Errorf("the answer call was not given the question and the findings:\n%s", fa.answered)
	}
	if !res.Plan.Instant || len(res.Plan.SubTopics) != 1 || res.Plan.SubTopics[0].Query != q {
		t.Errorf("plan = %+v, want one instant sub-topic searching the question", res.Plan)
	}
	checkInstantResult(t, res)
	if r := res.Report.Summary.Report; !strings.Contains(r, `"cost ten billion dollars over two decades"`) ||
		strings.Contains(r, `"was paid for entirely by one private donor"`) {
		t.Errorf("quote check: a found quote must keep its marks and an unfound one lose them:\n%s", r)
	}
}

// checkInstantResult checks that res is marked instant and unchecked, in
// the result and in its .json export, with no analysis or check.
func checkInstantResult(t *testing.T, res RunResult) {
	t.Helper()
	r := res.Report
	if !r.Instant || r.Summary.Confidence != ConfidenceUnchecked || r.Analysis != nil || r.FactCheck != nil {
		t.Errorf("result: instant %v, confidence %q, analysis %v, check %v", r.Instant, r.Summary.Confidence, r.Analysis, r.FactCheck)
	}
	if !strings.HasPrefix(r.Summary.Report, "_Instant answer") || !strings.Contains(r.Summary.Report, "not fact-checked") {
		t.Errorf("report does not open with the instant note:\n%s", r.Summary.Report)
	}
	raw, err := os.ReadFile(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta Meta
	if err := json.Unmarshal(raw, &meta); err != nil || !meta.Instant || meta.Confidence != ConfidenceUnchecked {
		t.Errorf("json export: instant %v, confidence %q, %v", meta.Instant, meta.Confidence, err)
	}
}

// --mode instant --topics 3 asked for three sub-topics: the planner makes them,
// and the run still ends in the one answer call.
func TestInstantRunWithTopicsPlansThem(t *testing.T) {
	fa := &fakeAssistant{answer: "answer"}
	res := instantRun(t, fa, "q", 2)
	if len(fa.readings) != 1 || !res.Plan.Instant || fa.answered == "" || fa.slow.Load() != 0 {
		t.Errorf("plans %d, plan instant %v, answered %v, slow calls %d; want one plan and the answer call",
			len(fa.readings), res.Plan.Instant, fa.answered != "", fa.slow.Load())
	}
}

// A thin search marks any report incomplete, and a checked one low; an
// instant one keeps "unchecked", since no check rated it.
func TestThinInstantRunStaysUnchecked(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	d.searchesOK, d.searchesEmpty = 2, 2
	res := d.finish(&agent.ResearchResult{Instant: true, Summary: &agent.Summary{Report: "r", Confidence: ConfidenceUnchecked}})
	if res.Summary.Confidence != ConfidenceUnchecked {
		t.Errorf("confidence = %q, want %q", res.Summary.Confidence, ConfidenceUnchecked)
	}
}

// A plan written with --plan-only or kept in a page's review keeps its
// instant bit through ReadPlan, which rebuilds the plan from its parts.
func TestReadPlanKeepsInstant(t *testing.T) {
	raw, _ := json.Marshal(InstantPlan("q", depthMode(ModeInstant), 2))
	p, err := ReadPlan(bytes.NewReader(raw))
	if err != nil || !p.Instant || p.PerTopic() != 2 {
		t.Errorf("read plan = %+v, %v; want instant, 2 per topic", p, err)
	}
}

// Quick is the smallest checked run, as it was before the instant tier:
// a quick run plans, analyses and fact-checks, and a quick plan written
// before instant existed reads back checked.
func TestQuickStaysChecked(t *testing.T) {
	fa := &fakeAssistant{summary: "report"}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "quick",
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || res.Plan.Instant || res.Report.Instant || len(fa.readings) != 1 || fa.slow.Load() == 0 || fa.answered != "" {
		t.Errorf("quick run: instant %v/%v, plans %d, checked calls %d, answer call %v, %v",
			res.Plan.Instant, res.Report.Instant, len(fa.readings), fa.slow.Load(), fa.answered != "", err)
	}
	old := `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"a"}]}`
	if p, err := ReadPlan(strings.NewReader(old)); err != nil || p.Instant || p.Depth.Key != "quick" {
		t.Errorf("an old quick plan = %+v, %v; want quick and checked", p, err)
	}
}

// In the brief, d up to instant and Enter launch the instant run: one
// answer call, no analysis, check or report call.
func TestBriefInstantRunsTheAnswerCall(t *testing.T) {
	fa := &fakeAssistant{answer: "answer"}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "standard",
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, KeyScript: "dd\r"})
	if err != nil || res.Report == nil {
		t.Fatalf("run: %+v, %v", res, err)
	}
	if !res.Plan.Instant || len(res.Plan.SubTopics) != 1 || fa.answered == "" || fa.slow.Load() != 0 || !res.Report.Instant {
		t.Errorf("plan instant %v with %d sub-topics, answer call %v, checked calls %d",
			res.Plan.Instant, len(res.Plan.SubTopics), fa.answered != "", fa.slow.Load())
	}
	_, err = Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{}, DepthMode: "standard", SearchOff: true,
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, KeyScript: "dd\r"})
	if err == nil || !strings.Contains(err.Error(), "search is off") {
		t.Errorf("instant chosen in the brief with search off: %v, want it refused", err)
	}
}

// An instant plan is launched at its least whatever was edited on the way:
// a plan file or the page's review with three sub-topics and a detailed
// report still searches the question once and answers in one call.
func TestEditedInstantPlanLaunchesAtItsLeast(t *testing.T) {
	p := InstantPlan("q", depthMode(ModeInstant), 2)
	p.SubTopics = append(p.SubTopics, SubTopic{ID: "2", Name: "b"}, SubTopic{ID: "3", Name: "c"})
	p.NoFollowUps, p.Report = false, ReportSpec{Format: "detailed"}
	fa := &fakeAssistant{answer: "answer"}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: fa, Plan: p,
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || len(res.Plan.SubTopics) != 1 || !res.Plan.NoFollowUps || res.Plan.Report.Format != "brief" || fa.slow.Load() != 0 {
		t.Errorf("edited instant plan ran as %+v (checked calls %d), %v", res.Plan, fa.slow.Load(), err)
	}
}

// In the brief, d through instant and on to quick launches the planned
// sub-topics with follow-ups on again, checked.
func TestBriefPastInstantRunsThePlanChecked(t *testing.T) {
	fa := &fakeAssistant{summary: "report"}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "standard",
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, KeyScript: "ddd\r"})
	if err != nil || res.Plan.Instant || res.Plan.Depth.Key != "quick" || len(res.Plan.SubTopics) != 2 || res.Plan.NoFollowUps ||
		fa.answered != "" || fa.slow.Load() == 0 {
		t.Errorf("standard → deep → instant → quick ran %+v (answer call %v, checked calls %d), %v",
			res.Plan, fa.answered != "", fa.slow.Load(), err)
	}
}

// titlingPlanner answers the plan with a headline, as the planner does.
type titlingPlanner struct {
	*fakeAssistant
	title string
}

func (f *titlingPlanner) Plan(ctx context.Context, question string, b agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	out, err := f.fakeAssistant.Plan(ctx, question, b, nil)
	out.Title = f.title
	return out, err
}

// The planner's headline titles the run's report, its .json and its card,
// with the question in full under it; the files are still named after the
// question.
func TestPlannerTitleHeadsTheReport(t *testing.T) {
	q := "What share of the EU's electricity came from wind and solar in 2024, according to Ember?"
	a := &titlingPlanner{fakeAssistant: &fakeAssistant{}, title: "EU Wind and Solar Share 2024"}
	var stdout, stderr bytes.Buffer
	res, err := Run(context.Background(), Options{
		Question: q, Assistant: a, DepthMode: "quick", OutDir: t.TempDir(), JSONL: true, Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Plan.Title != a.title || res.Report.Title != a.title {
		t.Fatalf("plan title %q, result title %q, want %q", res.Plan.Title, res.Report.Title, a.title)
	}
	md := MarkdownReport(res.Report)
	if want := "# " + a.title + "\n\n*" + q + "*\n\n**Confidence:**"; !strings.HasPrefix(md, want) {
		t.Errorf("report opens\n%.200s\nwant\n%s", md, want)
	}
	if !strings.Contains(res.MDPath, "share") {
		t.Errorf("md path %s is no longer named after the question", res.MDPath)
	}
	raw, err := os.ReadFile(res.JSONPath)
	if err != nil || !strings.Contains(string(raw), `"title": "`+a.title+`"`) {
		t.Errorf("the .json lacks the title (%v)", err)
	}
}

// ReportTitle falls back to the question for a run with no headline, or
// one that only repeats the question.
func TestReportTitleFallsBackToTheQuestion(t *testing.T) {
	for _, c := range []struct{ title, question, head, sub string }{
		{"", "What is X?\nreally", "What is X? really", ""},
		{"what is x? REALLY", "What is X? really", "What is X? really", ""},
		{"X Explained", "What is X?", "X Explained", "What is X?"},
	} {
		if h, s := ReportTitle(c.title, c.question); h != c.head || s != c.sub {
			t.Errorf("ReportTitle(%q, %q) = %q, %q; want %q, %q", c.title, c.question, h, s, c.head, c.sub)
		}
	}
	md := MarkdownReport(&agent.ResearchResult{Question: "Is *this* a_b [x]?", Title: "A_b *X*"})
	if !strings.HasPrefix(md, "# A\\_b \\*X\\*\n\n*Is \\*this\\* a\\_b \\[x\\]?*\n\n") {
		t.Errorf("title and question not escaped:\n%.120s", md)
	}
}

// The question under the title is drawn smaller and grey in the PDF, and
// a revision's italic note after a title with no question under it keeps
// the body's size.
func TestPDFSubtitleIsSmallerThanTheTitle(t *testing.T) {
	sizes := func(pdf []byte) map[string]float64 {
		out := map[string]float64{}
		for _, tx := range pdfTexts(t, pdf) {
			out[strings.Fields(tx.text)[0]] = tx.size
		}
		return out
	}
	got := sizes(buildReportPDF("# Headline\n\n*Question asked here?*\n\nBody.", "Question asked here?", nil))
	if got["Headline"] != pdfHeadingSizes[1] || got["Question"] != pdfSubtitleSize || got["Body."] != pdfBodySize {
		t.Errorf("sizes = %v, want title %v, question %v, body %v", got, pdfHeadingSizes[1], pdfSubtitleSize, pdfBodySize)
	}
	if got := sizes(buildReportPDF("# Question?\n\n_Revision 1, edited._\n\nBody.", "", nil)); got["Revision"] != pdfBodySize {
		t.Errorf("a revision note after an untitled heading drawn at %v, want the body's %v", got["Revision"], pdfBodySize)
	}
}

// The completion card is headed by the run's title, the question under it.
func TestCompletionCardShowsTheTitle(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows = 100, 40
	r.result = &agent.ResearchResult{Title: "RSA-2048 Quantum Threat Timeline", Question: "When could a quantum computer break RSA-2048?"}
	card := r.reportLines()
	at := func(s string) int {
		return slices.IndexFunc(card, func(l string) bool { return strings.Contains(l, s) })
	}
	if ti, qi := at("RSA-2048 Quantum Threat Timeline"), at("When could a quantum computer"); ti < 0 || qi != ti+1 {
		t.Errorf("card does not head with the title over the question:\n%s", strings.Join(card, "\n"))
	}
}

// The source list took a page and a half: each title was followed by its
// whole URL. The PDF sets the list smaller, title and site on one line,
// with no URL printed; the body keeps its size and its links.
func TestPDFSourceListIsCompact(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("Body cites [Guide](https://example.com/guide).\n\n")
	writeCitations(&sb, []MetaCitation{{Title: "Guide", URL: "https://example.com/guide", Domain: "www.example.com", Status: "degraded"}})
	pdf := buildReportPDF(sb.String(), "", nil)
	var body, ref float64
	for _, tx := range pdfTexts(t, pdf) {
		switch {
		case strings.HasPrefix(tx.text, "Body"):
			body = tx.size
		case strings.HasPrefix(tx.text, "example.com"), strings.Contains(tx.text, "snippet"):
			ref = tx.size
		case strings.Contains(tx.text, "https://example.com/guide"):
			t.Errorf("a URL is printed: %q", tx.text)
		}
	}
	if body != pdfBodySize || ref != pdfRefSize {
		t.Errorf("body at %v, source list at %v; want %v and %v", body, ref, pdfBodySize, pdfRefSize)
	}
	if !bytes.Contains(pdf, []byte("/URI (https://example.com/guide)")) {
		t.Error("the title no longer links to its page")
	}
}

// A blocked statement's reason reached the summarizer with "explain them
// under the limits", and came back in the report as the checker's words.
// It is still given, so the limits can say what the sources lack, but as
// context to put in the reader's terms.
func TestSummarizerStatesLimitsInTheReadersTerms(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Text: "Brick kilns cost $81/unit", Status: statusPartial}},
		Conclusions: []agent.Recommendation{{Statement: "Brick was cheaper than slate in 2024", Claims: []string{"c1"},
			Blocked: "it does not follow from its claims: it states 2024, which none of its claims states"}},
	}
	p := summarizePrompt("q", a, &agent.FactCheckResult{}, nil, true)
	if !strings.Contains(p, "in the reader's terms") || !strings.Contains(p, "never mention the fact-check") {
		t.Errorf("the summarizer is not told to put the limits in the reader's terms:\n%s", p)
	}
	if strings.Contains(p, "Explain them under the limits") {
		t.Errorf("the summarizer is still told to explain the checker's reasons:\n%s", p)
	}
}

// A run of a plan made elsewhere (--plan, the serve page's review) plans
// nothing: its stages begin with the research. It recorded a Plan stage of
// no time and no calls, which read as planning that took nothing.
func TestHandedInPlanRecordsNoPlanStage(t *testing.T) {
	p := PlanFor("q", depthMode("quick"), []SubTopic{{ID: "1", Name: "a", Query: "a"}}, 0)
	res, err := Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{summary: "report"}, Plan: p,
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || res.Report == nil {
		t.Fatalf("run: %v", err)
	}
	for _, s := range res.Report.Stages {
		if s.Name == "Plan" {
			t.Errorf("a handed-in plan recorded %+v", s)
		}
	}
	res, err = Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{summary: "report"}, DepthMode: "quick",
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || res.Report == nil || len(res.Report.Stages) == 0 || res.Report.Stages[0].Name != "Plan" {
		t.Errorf("a run that planned: %v, stages %+v", err, res.Report)
	}
}

// The final plan's concurrency is the run's. A brief switched to instant,
// or an instant plan saved before plans carried a concurrency, said 1
// while the Driver and the limits ran at what the run started with.
func TestFinalPlanLowersTheRunsConcurrency(t *testing.T) {
	var lowered []int
	fa := &fakeAssistant{answer: "answer"}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "standard", Concurrency: 3,
		OnConcurrency: func(n int) { lowered = append(lowered, n) },
		OutDir:        t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, KeyScript: "dd\r"})
	if err != nil || !res.Plan.Instant || res.Plan.Concurrency != 1 {
		t.Fatalf("brief to instant: plan %+v, %v", res.Plan, err)
	}
	if !slices.Equal(lowered, []int{1}) {
		t.Errorf("brief to instant lowered the limits to %v, want [1]", lowered)
	}
	old, err := ReadPlan(strings.NewReader(`{"question":"q","instant":true,"depth":{"key":"instant"},"sub_topics":[{"name":"q","query":"q"}]}`))
	if err != nil || old.Concurrency != 0 {
		t.Fatalf("legacy instant plan: %+v, %v", old, err)
	}
	lowered = nil
	if _, err := Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{answer: "answer"}, Plan: old, Concurrency: 3,
		OnConcurrency: func(n int) { lowered = append(lowered, n) },
		OutDir:        t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lowered, []int{1}) {
		t.Errorf("legacy instant plan lowered the limits to %v, want [1]", lowered)
	}
	if n := (Options{Concurrency: 1}).finalConcurrency(&Plan{Concurrency: 3}); n != 1 {
		t.Errorf("a replay's 1 under a plan's 3 ran at %d", n)
	}
}

// A plan's cost is the planning before the run that will count it: read
// from the file and named for the Plan stage, kept when the review changes
// a setting or switches to instant, refused when no stage could have
// recorded it, and absent from a plan written before it existed.
func TestPlanCostIsReadCheckedAndKept(t *testing.T) {
	const topics = `"depth":{"key":"standard"},"sub_topics":[{"name":"a","query":"a"}]`
	p, err := ReadPlan(strings.NewReader(`{"question":"q",` + topics + `,"cost":{"name":"x","wall_ms":900,"model_calls":2,"input_tokens":50}}`))
	if err != nil || p.Cost == nil || p.Cost.Name != "Plan" || p.Cost.ModelCalls != 2 || p.Cost.WallMS != 900 {
		t.Fatalf("read cost %+v, %v", p, err)
	}
	for _, key := range []struct{ k, v string }{{SettingMode, "instant"}, {SettingFormat, "brief"}} {
		np, err := ApplyToPlan(p, key.k, key.v)
		if err != nil || np.Cost == nil || !reflect.DeepEqual(*np.Cost, *p.Cost) {
			t.Errorf("%s=%s: cost %+v, %v; want it kept", key.k, key.v, np, err)
		}
	}
	if _, err := ReadPlan(strings.NewReader(`{"question":"q",` + topics + `,"cost":{"model_calls":-1}}`)); err == nil {
		t.Error("a negative cost was read")
	}
	old, err := ReadPlan(strings.NewReader(`{"question":"q",` + topics + `}`))
	if err != nil || old.Cost != nil {
		t.Errorf("a plan without a cost: %+v, %v", old, err)
	}
}

// Answers carry the clarifier's cost as a plan carries its own: named for
// the Plan stage, and refused when negative.
func TestAnswersCostIsReadAndChecked(t *testing.T) {
	c, err := ParseAnswers(`{"questions":[],"answers":[],"cost":{"model_calls":1,"output_tokens":7}}`)
	if err != nil || c.Cost == nil || c.Cost.Name != "Plan" || c.Cost.OutputTokens != 7 {
		t.Errorf("answers' cost %+v, %v", c, err)
	}
	if _, err := ParseAnswers(`{"questions":[],"answers":[],"cost":{"wall_ms":-5}}`); err == nil {
		t.Error("answers with a negative cost were read")
	}
}

// The planning a plan carries is its run's Plan stage, added to what the
// run's own process did, with no time of its own between them.
func TestHandedInCostSeedsThePlanStage(t *testing.T) {
	p := PlanFor("q", depthMode("quick"), []SubTopic{{ID: "1", Name: "a", Query: "a"}}, 0)
	p.Cost = &agent.StageStats{Name: "Plan", WallMS: 1234, ModelCalls: 3, Attempts: 3, InputTokens: 300}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{summary: "report"}, Plan: p,
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true})
	if err != nil || res.Report == nil || len(res.Report.Stages) == 0 {
		t.Fatalf("run: %v", err)
	}
	if s := res.Report.Stages[0]; s.Name != "Plan" || s.ModelCalls != 3 || s.InputTokens != 300 || s.WallMS < 1234 {
		t.Errorf("Plan stage %+v; want the carried 3 calls, 300 tokens, 1234ms and up", s)
	}
}

// Every count in a cost is int64 on the wire and in drsh, so a plan a
// 64-bit drsh wrote, counts past 2^31 included, reads the same on a 32-bit
// one: its calls and limits were int there, and the plan was refused.
func TestCostCountsReadOnEveryArchitecture(t *testing.T) {
	p, err := ReadPlan(strings.NewReader(`{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"a"}],` +
		`"cost":{"model_calls":2147483648,"attempts":9007199254740991,"searches":4294967296,"limit_min":2147483648,"limit_max":9007199254740991}}`))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if c := p.Cost; c.ModelCalls != 2147483648 || c.Attempts != agent.MaxCount || c.Searches != 4294967296 || c.LimitMax != agent.MaxCount {
		t.Errorf("cost read as %+v", c)
	}
}

func TestCleanAnswerTextStripsInternalTagsOutsideCodeAndLinks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "inline and adjacent passage tags",
			in:   "The bridge cost 420M [1.1]. It opened in 2024 [1.2, 2.1] and held steady [2.2][2.3].",
			want: "The bridge cost 420M. It opened in 2024 and held steady.",
		},
		{
			name: "paragraph boundary and list items preserved",
			in:   "First paragraph [1.1].\n\n[1.2] Second paragraph.\n\n- [2.1] Bullet item\n  [2.2] Indented line",
			want: "First paragraph.\n\nSecond paragraph.\n\n- Bullet item\n  Indented line",
		},
		{
			name: "claim and finding refs stripped",
			in:   "Throughput doubled (c1, c2) according to the report (finding 2).",
			want: "Throughput doubled according to the report.",
		},
		{
			name: "inline link and resolved reference link with definition kept",
			in:   "See [1.1](https://acme.example/spec) and [spec][1.1], not [2.1].\n\n[1.1]: https://aero.example/spec",
			want: "See [1.1](https://acme.example/spec) and [spec][1.1], not.\n\n[1.1]: https://aero.example/spec",
		},
		{
			name: "unresolved bracketed reference strips stray tag",
			in:   "See [draft][1.1] before release.",
			want: "See [draft] before release.",
		},
		{
			name: "inline code and unmatched backticks preserved",
			in:   "Keep `[1.1]` and `` `[2.1]` `` in code, and `` before `[3.1]` [4.1].",
			want: "Keep `[1.1]` and `` `[2.1]` `` in code, and `` before `[3.1]`.",
		},
		{
			name: "fenced code blocks preserved",
			in:   "Before [1.1].\n\n```go\n// [1.1] and (c1) stay inside fences\n```\n\n~~~\n[2.1] stays too\n~~~\n\nAfter [2.2].",
			want: "Before.\n\n```go\n// [1.1] and (c1) stay inside fences\n```\n\n~~~\n[2.1] stays too\n~~~\n\nAfter.",
		},
		{
			name: "indented code block preserved verbatim",
			in:   "Intro [1.1].\n\n    [2.1] indented code stays\n\nOutro [3.1].",
			want: "Intro.\n\n    [2.1] indented code stays\n\nOutro.",
		},
		{
			name: "fenced code inside blockquote and indented code inside list preserved",
			in:   "> Quoted [1.1].\n>\n> ```\n> [1.2] inside blockquote fence\n> ```\n\n- List item [2.1]\n\n      [2.2] indented code in list",
			want: "> Quoted.\n>\n> ```\n> [1.2] inside blockquote fence\n> ```\n\n- List item\n\n      [2.2] indented code in list",
		},
		{
			name: "emphasis opening or containing only a tag stays valid markdown",
			in:   "**[1.1] Lift limit.** *[1.2] Wing load.* **[2.1]** Note **[2.2]** here.",
			want: "**Lift limit.** *Wing load.* Note here.",
		},
		{
			name: "nested emphasis wrapping only a tag and closing emphasis before tag",
			in:   "**_[1.1]_** **Lift**[1.2] limit.",
			want: "**Lift** limit.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanAnswerText(tc.in, nil); got != tc.want {
				t.Errorf("cleanAnswerText:\ngot:  %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestCleanAnswerTextPreservesRenderedMarkdownEmphasis(t *testing.T) {
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))
	render := func(src string) string {
		var buf bytes.Buffer
		if err := md.Convert([]byte(src), &buf); err != nil {
			t.Fatalf("goldmark convert %q: %v", src, err)
		}
		return strings.TrimSpace(buf.String())
	}
	cases := []struct {
		in       string
		wantHTML string
	}{
		{"**[1.1] Lift limit.**", "<p><strong>Lift limit.</strong></p>"},
		{"*[1.1] Lift limit.*", "<p><em>Lift limit.</em></p>"},
		{"~~[1.1] Lift limit.~~", "<p><del>Lift limit.</del></p>"},
		{"**[1.1]** Lift limit.", "<p>Lift limit.</p>"},
		{"Text **[1.1]** more.", "<p>Text more.</p>"},
		{"**Lift**[1.1] more.", "<p><strong>Lift</strong> more.</p>"},
		{"**Lift!**[1.1] Next.", "<p><strong>Lift!</strong> Next.</p>"},
		{"*(note)*[1.1] Next.", "<p><em>(note)</em> Next.</p>"},
		{"**The *lift!*[1.1] limit.**", "<p><strong>The <em>lift!</em> limit.</strong></p>"},
		{"**The *[1.1]* limit.**", "<p><strong>The limit.</strong></p>"},
		{"**_[1.1]_ Lift.**", "<p><strong>Lift.</strong></p>"},
		{"***[1.1]* Lift.**", "<p><strong>Lift.</strong></p>"},
		{"***[1.1]** Lift.*", "<p><em>Lift.</em></p>"},
		{"**[1.1]\nLift.**", "<p><strong>Lift.</strong></p>"},
		{"**[1.1]\r\nLift.**", "<p><strong>Lift.</strong></p>"},
		{"> **[1.1]\n> Lift.**", "<blockquote>\n<p><strong>Lift.</strong></p>\n</blockquote>"},
		{"**Lift limit\n[1.1]**", "<p><strong>Lift limit</strong></p>"},
		{"**Lift limit\r\n[1.1]**", "<p><strong>Lift limit</strong></p>"},
		{"> **Lift limit\n> [1.1]**", "<blockquote>\n<p><strong>Lift limit</strong></p>\n</blockquote>"},
		{"**Lift limit\n[1.1]\n[1.2]**", "<p><strong>Lift limit</strong></p>"},
		{"**Lift limit\r\n[1.1]\r\n[1.2]**", "<p><strong>Lift limit</strong></p>"},
		{"> **Lift limit\n> [1.1]\n> [1.2]**", "<blockquote>\n<p><strong>Lift limit</strong></p>\n</blockquote>"},
		{"**Lift limit\\\n[1.1]**", "<p><strong>Lift limit</strong></p>"},
		{"**Lift limit\\\r\n[1.1]**", "<p><strong>Lift limit</strong></p>"},
		{"**Lift limit\\ \n[1.1]**", "<p><strong>Lift limit\\</strong></p>"},
		{"**Lift limit\\ [1.1]**", "<p><strong>Lift limit\\</strong></p>"},
		{"> **Lift limit\\\n> [1.1]**", "<blockquote>\n<p><strong>Lift limit</strong></p>\n</blockquote>"},
		{"**[1.1]\\\nLift.**", "<p><strong>Lift.</strong></p>"},
		{"- > **[1.1]\n  > Lift.**", "<ul>\n<li>\n<blockquote>\n<p><strong>Lift.</strong></p>\n</blockquote>\n</li>\n</ul>"},
		{"**[1.1]\n[1.2]\nLift.**", "<p><strong>Lift.</strong></p>"},
	}
	for _, tc := range cases {
		cleaned := cleanAnswerText(tc.in, nil)
		if got := render(cleaned); got != tc.wantHTML {
			t.Errorf("in=%q cleaned=%q rendered=%q, want %q", tc.in, cleaned, got, tc.wantHTML)
		}
	}
}

func TestKBCommandAndPickWith(t *testing.T) {
	if !slices.Contains(CommandNames(), "/kb") {
		t.Fatalf("CommandNames() = %v, want /kb included", CommandNames())
	}
	if m := completions("/k"); len(m) != 1 || m[0].Title != "/kb" {
		t.Fatalf("completions(/k) = %+v, want [/kb]", m)
	}

	// PromptRow lets the user type a query (row == -1, typed set) or arrow to a listed row.
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	got := pickOptions(NewByteReader([]byte("glacier\r")), r, PickOptions{
		Title:     "KNOWLEDGE BASE",
		PromptRow: "search",
		Rows:      []Choice{{Title: "staged page"}},
	})
	if !got.OK || got.Row != -1 || got.Typed != "glacier" {
		t.Fatalf("typed query = %+v, want (-1, glacier, true)", got)
	}
	got = pickOptions(NewByteReader([]byte("\x1b[B\r")), r, PickOptions{
		Title:     "KNOWLEDGE BASE",
		PromptRow: "search",
		Rows:      []Choice{{Title: "staged page"}, {Title: "another"}},
	})
	if !got.OK || got.Row != 0 || got.Typed != "" {
		t.Fatalf("picked row = %+v, want (0, '', true)", got)
	}

	// NoFilter + Body renders preview lines and selects actions without a filter box.
	r.width, r.rows, r.plain = 80, 24, false
	sp := pickSpec{
		title:    "SAVED CAPTURE",
		right:    "staged 1/10",
		lead:     "Fjord Geology",
		body:     []string{"https://ice.example/fjord", "verdict c1 supported"},
		rows:     []Choice{{Title: "Stage for revisit"}, {Title: "Back"}},
		noFilter: true,
	}
	r.RenderPick(sp, "", 0, []int{0, 1}, 0)
	frame := strings.Join(r.frameLines(), "\n")
	for _, want := range []string{"SAVED CAPTURE", "staged 1/10", "Fjord Geology", "https://ice.example/fjord", "verdict c1 supported", "▸ Stage for revisit"} {
		if !strings.Contains(frame, want) {
			t.Errorf("NoFilter body frame missing %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "type to filter") {
		t.Errorf("NoFilter frame unexpectedly showed filter box:\n%s", frame)
	}
}

// The sites a run is confined to show in the start screen's settings row,
// as the serve page names them beside its settings button: two hosts by
// name, a longer list by its first and a count, so the row stays one line.
func TestStartSettingsRowShowsSites(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	cases := []struct {
		domains []string
		want    string
	}{
		{[]string{"go.dev"}, "sites go.dev "},
		{[]string{"go.dev", "pkg.go.dev"}, "sites go.dev, pkg.go.dev "},
		{[]string{"go.dev", "pkg.go.dev", "example.com", "example.org"}, "sites go.dev +3 "},
	}
	for _, c := range cases {
		r.startDomains = c.domains
		r.RenderStart(agent.Setup{}, Settings(RunSettings{}), "an example?", "")
		if row := strings.Join(r.startSettingsRows(), "\n"); !strings.Contains(row, c.want) || !strings.Contains(row, "more") {
			t.Errorf("%v: row = %q, want %q and the settings counted", c.domains, row, c.want)
		}
	}
	r.startDomains = nil
	r.RenderStart(agent.Setup{}, Settings(RunSettings{}), "an example?", "")
	if row := strings.Join(r.startSettingsRows(), "\n"); row != "" {
		t.Errorf("whole web: row = %q, want none", row)
	}
}

// /domains is in the command menu, and "/d" completes to it alone.
func TestDomainsCommand(t *testing.T) {
	if !slices.Contains(CommandNames(), "/domains") {
		t.Fatalf("CommandNames() = %v, want /domains included", CommandNames())
	}
	if m := completions("/d"); len(m) != 1 || m[0].Title != "/domains" || m[0].Note != "limit research to sites" {
		t.Fatalf("completions(/d) = %+v, want [/domains]", m)
	}
}

// A row wider than the screen is clipped at its end, so the sites come
// first: at 80 columns, with every start setting changed, a run confined to
// some sites still says so.
func TestStartSettingsRowKeepsSitesOnNarrowScreen(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 80, 30, false
	r.startDomains = []string{"go.dev", "pkg.go.dev"}
	settings := Settings(RunSettings{})
	for i, s := range settings {
		if s.Start {
			settings[i].Value = s.Next(s.Default)
		}
	}
	r.RenderStart(agent.Setup{}, settings, "an example?", "")
	row := strings.Join(r.startSettingsRows(), "\n")
	if dispWidth(row) <= r.width {
		t.Fatalf("row %q fits %d columns; the test needs one that is clipped", row, r.width)
	}
	if shown := clip(row, r.width); !strings.Contains(shown, "sites go.dev, pkg.go.dev") {
		t.Errorf("shown row = %q, want the sites in it", shown)
	}
}

// Two hosts too long to share the row are said as the first and a count,
// and one longer than the screen is clipped before its count: the row never
// ends without saying how many sites there are.
func TestSitesLabelFitsItsRoom(t *testing.T) {
	long1 := strings.Repeat("a", 30) + ".example.com"
	long2 := strings.Repeat("b", 30) + ".example.org"
	cases := []struct {
		domains []string
		room    int
		want    string
	}{
		{[]string{"go.dev", "pkg.go.dev"}, 70, "go.dev, pkg.go.dev"},
		{[]string{long1, long2}, 70, long1 + " +1"},
		{[]string{long1, long2}, 20, "+1"},
		{[]string{long1}, 20, "…"},
	}
	for _, c := range cases {
		got := sitesLabel(c.domains, c.room)
		if !strings.HasSuffix(got, c.want) && got != c.want {
			t.Errorf("sitesLabel(%v, %d) = %q, want it to end %q", c.domains, c.room, got, c.want)
		}
		if dispWidth(got) > c.room {
			t.Errorf("sitesLabel(%v, %d) = %q, %d columns", c.domains, c.room, got, dispWidth(got))
		}
	}
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 80, 30, false
	r.startDomains = []string{long1, long2}
	r.RenderStart(agent.Setup{}, Settings(RunSettings{}), "an example?", "")
	if shown := clip(strings.Join(r.startSettingsRows(), "\n"), r.width); !strings.Contains(shown, "+1") {
		t.Errorf("80 columns, two long hosts: shown row = %q, want the count", shown)
	}
}

// StartNoteFits measures the start screen as drawn: on 80x24 a two-line
// note fits, and twenty hosts of forty columns, one to a line, do not.
func TestStartNoteFits(t *testing.T) {
	var buf bytes.Buffer
	if !StartNoteFits(&buf, agent.Setup{}, Settings(RunSettings{}), []string{"go.dev"}, "only these sites: go.dev") {
		t.Errorf("a one-line note does not fit 80x24")
	}
	var hosts []string
	for i := range 20 {
		hosts = append(hosts, fmt.Sprintf("cloudformation-fips.region-%02d.example.com", i))
	}
	if StartNoteFits(&buf, agent.Setup{}, Settings(RunSettings{}), hosts, "only these sites: "+strings.Join(hosts, ", ")) {
		t.Errorf("twenty long hosts fit 80x24")
	}
}

// A statement that already ends keeps its ending, in any script and inside a
// closing quote, bracket or emphasis mark; one that does not gets its own
// script's.
func TestEndSentence(t *testing.T) {
	for in, want := range map[string]string{
		"weight matters":              "weight matters.",
		"weight matters,":             "weight matters.",
		"weight matters (under 2 kg)": "weight matters (under 2 kg).",
		"does weight matter?":         "does weight matter?",
		"it said \"never again.\"":    "it said \"never again.\"",
		"it said “never again”":       "it said “never again”.",
		"it dries out (or cracks!)":   "it dries out (or cracks!)",
		"**weight matters.**":         "**weight matters.**",
		"and so on…":                  "and so on…",
		"重量が重要な場合":                    "重量が重要な場合。",
		"阳台使用 Fabric Pot":             "阳台使用 Fabric Pot。",
		"重量很重要。":                      "重量很重要。",
		"the word 花盆 means pot":       "the word 花盆 means pot.",
		"वज़न मायने रखता है।":         "वज़न मायने रखता है।",
		"هل الوزن مهم؟":               "هل الوزن مهم؟",
		"무게가 중요할 때":                   "무게가 중요할 때.",
		"เมื่อน้ำหนักสำคัญ":           "เมื่อน้ำหนักสำคัญ",
	} {
		if got := endSentence(in); got != want {
			t.Errorf("endSentence(%q) = %q, want %q", in, got, want)
		}
	}
}
