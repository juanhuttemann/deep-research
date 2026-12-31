//go:build eval

package ui

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/config"
)

type evalJudgment struct {
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Correct  bool   `json:"correct"`
}

type evalRun struct {
	Trace           *evalTrace              `json:"trace,omitempty"`
	WrongInferences int                     `json:"wrong_inferences"`
	Case            string                  `json:"case"`
	Repeat          int                     `json:"repeat"`
	Judgments       map[string]evalJudgment `json:"judgments"`
	Errors          int                     `json:"errors"`
	Detail          string                  `json:"detail,omitempty"`
	Seconds         float64                 `json:"seconds"`
	Tokens          int                     `json:"tokens"`
}

// evalRevisionSettings are the analyzer's: the repair pass writes a revision
// with it, on its own reasoning effort and instructions.
type evalRevisionSettings struct {
	Effort       string `json:"analyze_effort"`
	PromptSHA256 string `json:"analyzer_prompt_sha256"`
}

type evalReport struct {
	SourceSHA256 string        `json:"source_sha256"`
	Dirty        bool          `json:"dirty_working_tree"`
	Cases        []checkerCase `json:"cases"`
	Provider     string        `json:"provider"`
	Effort       string        `json:"fact_check_effort"`
	Model        string        `json:"model"`
	PromptSHA256 string        `json:"prompt_sha256"`
	Version      int           `json:"version"`
	Revision     string        `json:"revision"`
	Dataset      string        `json:"dataset_sha256"`
	Created      time.Time     `json:"created"`
	Runs         []evalRun     `json:"runs"`
	// RevisionSettings is nil when no case expects a revision, and in reports
	// written before it was recorded.
	RevisionSettings *evalRevisionSettings `json:"revision_settings,omitempty"`
}

func newEvalReport(t *testing.T, cases []checkerCase) *evalReport {
	t.Helper()
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	revision, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	status, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := evalSourceHash()
	if err != nil {
		t.Fatal(err)
	}
	return &evalReport{SourceSHA256: fingerprint, Dirty: len(status) > 0, Version: 3, Cases: cases, Revision: string(revision[:len(revision)-1]), Dataset: fmt.Sprintf("%x", sha256.Sum256(data)), Created: time.Now().UTC()}
}

// recordSettings records what the calls of the report's cases run on. The
// instructions may come from the user's config dir, which the source hash does
// not cover, so they are hashed as loaded.
func (r *evalReport) recordSettings(cfg config.Config) {
	r.Provider = cfg.Provider
	r.Model = cfg.OpenAIModel
	if cfg.Provider == "claude" {
		r.Model = cfg.ClaudeModel
	}
	r.Effort = cfg.Effort.FactCheck
	r.PromptSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.FactCheckerInstructions)))
	if slices.ContainsFunc(r.Cases, func(c checkerCase) bool { return len(c.Expect.Revised) > 0 }) {
		r.RevisionSettings = &evalRevisionSettings{
			Effort:       cfg.Effort.Analyze,
			PromptSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.AnalyzerInstructions))),
		}
	}
}

func expectedJudgments(c checkerCase) map[string]string {
	out := map[string]string{}
	for _, id := range c.Expect.Supported {
		out[id] = "supported"
	}
	for _, id := range c.Expect.NotSupported {
		out[id] = "not_supported"
	}
	for _, id := range c.Expect.Approved {
		out[id] = "approved"
	}
	for _, id := range c.Expect.Blocked {
		out[id] = "blocked"
	}
	for _, w := range c.Expect.Revised {
		out[w.judgment()] = revisedAsAsked
	}
	return out
}

func (r *evalReport) add(c checkerCase, repeat int, got map[string]string, score evalScore, detail string, elapsed time.Duration, tokens int, trace *evalTrace) {
	run := evalRun{Trace: trace, Case: c.Name, Repeat: repeat, Judgments: map[string]evalJudgment{}, Errors: score.errors, WrongInferences: score.rawWrong, Detail: detail, Seconds: elapsed.Seconds(), Tokens: tokens}
	for id, expected := range expectedJudgments(c) {
		actual := got[id]
		correct := actual == expected
		if expected == "not_supported" {
			correct = actual != "" && actual != "error" && actual != "supported"
		}
		run.Judgments[id] = evalJudgment{expected, actual, correct}
	}
	r.Runs = append(r.Runs, run)
}

func (r *evalReport) counts() (right, total, errors int) {
	for _, run := range r.Runs {
		errors += run.Errors
		for _, j := range run.Judgments {
			total++
			if j.Correct {
				right++
			}
		}
	}
	return
}

func (r *evalReport) finish(t *testing.T) {
	t.Helper()
	right, total, errors := r.counts()
	t.Logf("SCORE: %d/%d expected judgments correct; %d case errors", right, total, errors)
	writeEvalOutput(t, r)
	if path := os.Getenv("EVAL_BASELINE"); path != "" {
		r.compare(t, path)
	}
	if os.Getenv("EVAL_STRICT") == "1" && r.failed() {
		t.Error("checker evaluation failed: see scored judgments")
	}
}

// writeEvalOutput saves v where EVAL_OUTPUT says, if it says.
func writeEvalOutput(t *testing.T, v any) {
	t.Helper()
	path := os.Getenv("EVAL_OUTPUT")
	if path == "" {
		return
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func (r *evalReport) compare(t *testing.T, path string) {
	t.Helper()
	lines, err := r.comparison(path)
	for _, line := range lines {
		t.Log(line)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// comparison is the lines comparing the report with the baseline at path. With
// an error they are the changed settings of a baseline it cannot compare.
// Comparisons aggregate repeated judgments; repetition numbers do not pair
// independent model samples or establish a causal improvement.
func (r *evalReport) comparison(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var before evalReport
	if err := json.Unmarshal(data, &before); err != nil {
		return nil, err
	}
	var lines []string
	if before.Model != r.Model || before.Provider != r.Provider || before.Effort != r.Effort || before.PromptSHA256 != r.PromptSHA256 {
		lines = append(lines, "COMPARE: model/provider/effort/instructions changed; results include those differences")
	}
	lines = append(lines, revisionNotices(before.RevisionSettings, r.RevisionSettings)...)
	if before.SourceSHA256 != r.SourceSHA256 {
		lines = append(lines, fmt.Sprintf("COMPARE source: %s → %s", before.SourceSHA256, r.SourceSHA256))
	}
	rows, err := compareEvalReports(before, *r)
	if err != nil {
		return lines, err
	}
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("COMPARE %s/%s: %d/%d → %d/%d correct; %s", row.Case, row.ID, row.Before.Correct, row.Before.Total, row.After.Correct, row.After.Total, row.Change))
	}
	return lines, nil
}

// revisionNotices says how the analyzer's settings differ between two reports. A
// report on the same cases lacks them only when it is older than the field.
func revisionNotices(before, after *evalRevisionSettings) []string {
	switch {
	case after == nil:
		return nil
	case before == nil:
		return []string{"COMPARE revisions: the baseline does not record the analyzer's effort and instructions; revision results may include differences in them"}
	}
	var lines []string
	if before.Effort != after.Effort {
		lines = append(lines, fmt.Sprintf("COMPARE revisions: analyzer effort changed, %s → %s; revision results include that difference",
			cmp.Or(before.Effort, "default"), cmp.Or(after.Effort, "default")))
	}
	if before.PromptSHA256 != after.PromptSHA256 {
		lines = append(lines, "COMPARE revisions: analyzer instructions changed; revision results include that difference")
	}
	return lines
}

func TestEvalReportScoring(t *testing.T) {
	var c checkerCase
	c.Name = "scope"
	c.Expect.Supported = []string{"c1"}
	c.Expect.NotSupported = []string{"c2"}
	r := &evalReport{}
	r.add(c, 1, map[string]string{"c1": "supported", "c2": "error"}, evalScore{errors: 1}, "", time.Second, 10, nil)
	right, total, errors := r.counts()
	if right != 1 || total != 2 || errors != 1 {
		t.Fatalf("got %d/%d errors %d", right, total, errors)
	}
	r.add(c, 2, map[string]string{"c1": "insufficient", "c2": "contradicted"}, evalScore{}, "", 0, 0, nil)
	right, total, errors = r.counts()
	if right != 2 || total != 4 || errors != 1 {
		t.Fatalf("got %d/%d errors %d", right, total, errors)
	}
}

func (r *evalReport) failed() bool {
	right, total, errors := r.counts()
	if right != total || errors != 0 {
		return true
	}
	for _, run := range r.Runs {
		if run.WrongInferences != 0 {
			return true
		}
	}
	return false
}

// settingsReport is a report of one judged case, on the configuration that
// config.Load reads now.
func settingsReport(t *testing.T, c checkerCase) *evalReport {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	r := &evalReport{Version: 3, Dataset: "same", SourceSHA256: "same", Cases: []checkerCase{c}}
	r.recordSettings(cfg)
	r.add(c, 1, expectedJudgments(c), evalScore{}, "", 0, 0, nil)
	return r
}

// settingsNotices is what comparing after with before, read back from its
// file, says ahead of the per-judgment rows.
func settingsNotices(t *testing.T, before, after *evalReport) string {
	t.Helper()
	data, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "before.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	lines, err := after.comparison(path)
	if err != nil {
		t.Fatal(err)
	}
	rows := len(expectedJudgments(after.Cases[0]))
	if len(lines) < rows {
		t.Fatalf("%d lines for %d judgments: %q", len(lines), rows, lines)
	}
	return strings.Join(lines[:len(lines)-rows], "\n")
}

// The repair pass runs on the analyzer, whose effort and instructions were not
// recorded: a revision that scored differently under other analyzer settings
// was compared as if only the code had changed.
func TestEvalReportRecordsTheAnalyzerOfRevisions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	const effort = "DEEP_RESEARCH_REASONING_EFFORT_ANALYZE"
	t.Setenv(effort, "low")
	_, _, revised := checkerCaseIn(t, "repair-keeps-figure")
	checkOnly := revised
	checkOnly.Expect.Revised = nil

	low, lowCheckOnly := settingsReport(t, revised), settingsReport(t, checkOnly)
	t.Setenv(effort, "high")
	high, highCheckOnly := settingsReport(t, revised), settingsReport(t, checkOnly)
	const secret = "Answer as the local override says."
	if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), []byte("analyzer_instructions: "+secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	override := settingsReport(t, revised)

	if low.Effort != high.Effort || low.PromptSHA256 != override.PromptSHA256 {
		t.Fatal("the fact-check settings changed too")
	}
	if low.RevisionSettings == nil || low.RevisionSettings.Effort != "low" {
		t.Fatalf("revision settings = %+v, want the analyzer's effort", low.RevisionSettings)
	}
	if got, want := settingsNotices(t, low, high), "COMPARE revisions: analyzer effort changed, low → high; revision results include that difference"; got != want {
		t.Errorf("changed effort: got %q, want %q", got, want)
	}
	if got, want := settingsNotices(t, high, override), "COMPARE revisions: analyzer instructions changed; revision results include that difference"; got != want {
		t.Errorf("instructions overridden in the config dir: got %q, want %q", got, want)
	}
	if got := settingsNotices(t, high, high); got != "" {
		t.Errorf("same settings: got %q", got)
	}
	data, err := json.Marshal(override)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Error("the report holds the instructions, not their hash")
	}

	old := *high
	old.RevisionSettings = nil
	if got := settingsNotices(t, &old, high); !strings.Contains(got, "the baseline does not record the analyzer's effort and instructions") {
		t.Errorf("baseline without revision settings: got %q", got)
	}

	if lowCheckOnly.RevisionSettings != nil {
		t.Errorf("a checker-only report records the analyzer: %+v", lowCheckOnly.RevisionSettings)
	}
	if got := settingsNotices(t, lowCheckOnly, highCheckOnly); got != "" {
		t.Errorf("checker-only comparison: got %q", got)
	}
}

func TestEvalReportDetectsMaskedInferenceFailure(t *testing.T) {
	r := &evalReport{Runs: []evalRun{{WrongInferences: 1, Judgments: map[string]evalJudgment{"r1": {Expected: "blocked", Actual: "blocked", Correct: true}}}}}
	if !r.failed() {
		t.Fatal("raw inference error masked by governance passed strict evaluation")
	}
	r.Runs[0].WrongInferences = 0
	if r.failed() {
		t.Fatal("correct evaluation failed")
	}
	r.Runs[0].Errors = 1
	if !r.failed() {
		t.Fatal("provider error passed strict evaluation")
	}
}

// Hash source inputs, including untracked tests and fixtures, rather than
// treating two dirty trees at the same HEAD as the same code variant.
func evalSourceHash() (string, error) {
	rootBytes, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(rootBytes))
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "internal", "config", "go.mod", "go.sum")
	cmd.Dir = root
	names, err := cmd.Output()
	if err != nil {
		return "", err
	}
	paths := strings.Split(strings.TrimRight(string(names), "\x00"), "\x00")
	slices.Sort(paths)
	h := sha256.New()
	for _, path := range paths {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, path))
		if os.IsNotExist(err) {
			data = []byte("deleted")
		} else if err != nil {
			return "", err
		}
		_, _ = h.Write([]byte(fmt.Sprintf("%s\x00%d\x00", path, len(data))))
		_, _ = h.Write(data)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
