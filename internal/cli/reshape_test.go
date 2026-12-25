package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// reshapeStub counts every call a reshape must not make, and keeps the
// report call's prompts.
type reshapeStub struct {
	stub
	others  int
	prompts []string
	effort  string
}

func (r *reshapeStub) Plan(ctx context.Context, q string, b agent.Breadth, c []agent.Clarification) (agent.Outline, error) {
	r.others++
	return r.stub.Plan(ctx, q, b, c)
}

func (r *reshapeStub) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	r.others++
	return r.stub.Analyze(ctx, p)
}

func (r *reshapeStub) FactCheck(ctx context.Context, p string) (*agent.FactCheckResult, error) {
	r.others++
	return r.stub.FactCheck(ctx, p)
}

func (r *reshapeStub) ResearchDetail(ctx context.Context, q string, t []string) (*agent.ResearchDetail, error) {
	r.others++
	return r.stub.ResearchDetail(ctx, q, t)
}

func (r *reshapeStub) Summarize(_ context.Context, p string) (*agent.Summary, error) {
	r.prompts = append(r.prompts, p)
	return &agent.Summary{Report: "## Why\n\nThe rewritten report."}, nil
}

func (r *reshapeStub) CapEffort(level string) { r.effort = level }

// checkedRun saves a checked run and returns its path with the deps and
// history file a command on it uses.
func checkedRun(t *testing.T, change func(*ui.Meta)) (path string, a *reshapeStub, deps Deps) {
	t.Helper()
	m := ui.Meta{Version: "1", Question: "Is Acme worth it?", Depth: "quick", Confidence: "high", Report: "## Why\n\nAcme is fast.",
		ReportSpec: ui.ReportSpec{Format: "detailed", Tables: "many"},
		Analysis: &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "Acme is fast", Status: "supported", Sources: []string{"https://a.example/"}}},
			Conclusions: []agent.Recommendation{{Statement: "Acme is worth it", Claims: []string{"c1"}}}},
		FactCheck: &agent.FactCheckResult{}, Sources: 1,
		Citations: []ui.MetaCitation{{Title: "Acme", URL: "https://a.example/", Status: "ok"}},
		Pages:     map[string]string{"https://a.example/": "Acme is fast."}}
	if change != nil {
		change(&m)
	}
	path, err := saveMeta(m, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a = &reshapeStub{}
	return path, a, Deps{Assistant: always(a), Config: config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"),
		Config: agent.Config{ModelCallTimeout: time.Second}}}
}

// rewriteOf is where the nth run of checkedRun's question is saved in the
// reports directory of the run at path: in a folder of its own.
func rewriteOf(path string, n int) string {
	stem := ui.Stem("Is Acme worth it?") + "-" + strconv.Itoa(n)
	return filepath.Join(ui.ReportsDir(path), stem, stem+".json")
}

func TestReshapeCommand(t *testing.T) {
	path, a, deps := checkedRun(t, nil)
	var out, errOut bytes.Buffer
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"reshape", path, "--format", "brief", "--words=400", "--effort", "low", "--silent"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if len(a.prompts) != 1 || a.others != 0 || a.effort != "low" {
		t.Errorf("report calls %d, other calls %d, effort %q", len(a.prompts), a.others, a.effort)
	}
	if !strings.Contains(out.String(), "The rewritten report.") {
		t.Errorf("printed %q", out.String())
	}
	saved := rewriteOf(path, 2)
	m, err := ui.LoadMeta(saved)
	if err != nil {
		t.Fatal(err)
	}
	// --tables was not given: the run's own stays.
	if want := (ui.ReportSpec{Format: "brief", Words: 400, Tables: "many"}); m.ReportSpec != want {
		t.Errorf("report_spec = %+v, want %+v", m.ReportSpec, want)
	}
	hist, err := os.ReadFile(deps.Config.DataFile)
	var rec store.ResearchResult
	if err != nil || json.Unmarshal(bytes.TrimSpace(hist), &rec) != nil || rec.JSONPath != saved || rec.Depth != "quick" {
		t.Errorf("history record = %q %q (%v), want the new report's", rec.JSONPath, rec.Depth, err)
	}
}

// Under --jsonl every outcome ends on a done line, a refusal included, and
// one that refuses a run or a flag makes no call.
func TestReshapeCommandEndsOnDone(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*ui.Meta)
		args   []string
		status string
		calls  int
	}{
		"complete":   {nil, nil, "complete", 1},
		"instant":    {func(m *ui.Meta) { m.Instant, m.Analysis = true, nil }, nil, "failed", 0},
		"bad format": {nil, []string{"--format=poem"}, "failed", 0},
		"bad effort": {nil, []string{"--effort=huge"}, "failed", 0},
		"thin run":   {func(m *ui.Meta) { m.Error = "incomplete research: 3 of 4 searches gave nothing" }, nil, "incomplete", 1},
	} {
		t.Run(name, func(t *testing.T) {
			path, a, deps := checkedRun(t, tc.change)
			var out bytes.Buffer
			cmd := New(func() (Deps, error) { return deps, nil })
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"reshape", path, "--jsonl"}, tc.args...))
			if err := cmd.Execute(); (err == nil) != (tc.status == "complete") {
				t.Errorf("error = %v", err)
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			var done ui.Event
			for _, l := range lines {
				if err := json.Unmarshal([]byte(l), &done); err != nil {
					t.Fatalf("not an event: %q", l)
				}
			}
			if done.Type != ui.Done || done.Status != tc.status || len(a.prompts) != tc.calls {
				t.Errorf("ended on %s %q after %d report calls, want done %q after %d", done.Type, done.Status, len(a.prompts), tc.status, tc.calls)
			}
		})
	}
}

func reshapeSession(t *testing.T, deps Deps) (*session, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetContext(context.Background())
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	return newSession(cmd, deps, false), &out, &errOut
}

func TestSessionReshapeTyped(t *testing.T) {
	path, a, deps := checkedRun(t, nil)
	s, out, errOut := reshapeSession(t, deps)
	original := filepath.Join(t.TempDir(), "out.md")
	if err := os.WriteFile(original, []byte("the first report"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = s.cmd.Flags().Set("output", original)

	s.reshape(" brief")
	if len(a.prompts) != 0 || !strings.Contains(errOut.String(), "open one with /resume first") {
		t.Errorf("with no report open: %d calls, said %q", len(a.prompts), errOut.String())
	}
	s.run = path
	s.reshape(" sonnet")
	if len(a.prompts) != 0 || !strings.Contains(errOut.String(), `"sonnet" is not a report shape`) {
		t.Errorf("a bad shape: %d calls, said %q", len(a.prompts), errOut.String())
	}
	s.reshape(" none 400 BRIEF")
	if len(a.prompts) != 1 || a.others != 0 {
		t.Fatalf("report calls %d, other calls %d: %s", len(a.prompts), a.others, errOut.String())
	}
	m, err := ui.LoadMeta(rewriteOf(path, 2))
	if err != nil || m.ReportSpec != (ui.ReportSpec{Format: "brief", Words: 400, Tables: "none"}) {
		t.Errorf("saved %+v, %v", m, err)
	}
	if !strings.Contains(out.String(), "The rewritten report.") {
		t.Errorf("the new report was not printed:\n%s", out.String())
	}
	// -o is the file of the run the command line asked for.
	if got, _ := os.ReadFile(original); string(got) != "the first report" {
		t.Errorf("-o's file became %q", got)
	}
	if got, _ := s.cmd.Flags().GetString("output"); got != original {
		t.Errorf("-o was left at %q", got)
	}
}

// Each picker opens on the report's own value, a length it does not offer
// included, and leaving one rewrites nothing.
func TestSessionReshapePicked(t *testing.T) {
	path, a, deps := checkedRun(t, func(m *ui.Meta) { m.ReportSpec.Words = 450 })
	s, _, errOut := reshapeSession(t, deps)
	s.run = path
	var opened []string
	answers := []string{"brief", "450", "auto", "none"}
	s.pickShape = func(o ui.PickOptions) ui.PickResult {
		set, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), ui.ShapeSettings[len(opened)])
		if o.Help != set.Help {
			t.Errorf("%s picker help = %q, want %q", set.Key, o.Help, set.Help)
		}
		opened = append(opened, o.Rows[o.At].Title)
		i := slices.IndexFunc(o.Rows, func(c ui.Choice) bool { return c.Title == answers[len(opened)-1] })
		return ui.PickResult{Row: i, OK: i >= 0}
	}
	s.reshape("")
	if want := []string{"detailed", "450", "auto", "many"}; !slices.Equal(opened, want) {
		t.Errorf("pickers opened on %v, want %v", opened, want)
	}
	m, err := ui.LoadMeta(rewriteOf(path, 2))
	if err != nil || m.ReportSpec != (ui.ReportSpec{Format: "brief", Words: 450, Tables: "none"}) {
		t.Fatalf("saved %+v, %v: %s", m, err, errOut.String())
	}
	s.run = path
	s.pickShape = func(ui.PickOptions) ui.PickResult { return ui.PickResult{Row: -1} }
	s.reshape("")
	if len(a.prompts) != 1 {
		t.Errorf("leaving the picker made a call")
	}
}

// A reshaped report holds its source run's pages: read as a run of its own,
// it listed each of them twice. One made of a failed run, which the
// knowledge base passes over, is the only record of them.
func TestKnowledgeBaseReadsReshapedPagesOnce(t *testing.T) {
	for _, failed := range []bool{false, true} {
		m := sidecar()
		m.ReshapedFrom = &ui.ReshapeSource{Run: "q.json", Failed: failed}
		data := mustJSON(t, m)
		_, derr := decodeRun(data)
		_, herr := readHead(bytes.NewReader(data), false)
		for what, err := range map[string]error{"search": derr, "check": herr} {
			if ignored := errors.Is(err, kb.ErrIgnored); ignored == failed || failed && err != nil {
				t.Errorf("source failed %v: %s got %v", failed, what, err)
			}
		}
	}
}

// The page's reshape is the command on the named run in its directory.
func TestWebReshapeRunsTheCommand(t *testing.T) {
	path, a, deps := checkedRun(t, nil)
	var out bytes.Buffer
	run := webRun(func() (Deps, error) { return deps, nil }, filepath.Dir(path), io.Discard)
	run(t.Context(), web.Request{Reshape: filepath.Base(path), Settings: map[string]string{"format": "table", "words": "0", "tables": "auto"}}, &out)
	if len(a.prompts) != 1 || a.others != 0 || !strings.Contains(out.String(), `"status":"complete"`) {
		t.Fatalf("report calls %d, other calls %d:\n%s", len(a.prompts), a.others, out.String())
	}
	m, err := ui.LoadMeta(rewriteOf(path, 2))
	if err != nil || m.ReportSpec != (ui.ReportSpec{Format: "table"}) {
		t.Errorf("saved %+v, %v", m, err)
	}
}

func reshapeOnce(t *testing.T, deps Deps, path, format string) {
	t.Helper()
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"reshape", path, "--format", format, "--silent"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

// captures is how many saved copies of the page about Acme a knowledge base
// search of dir finds, and runs how many runs of its question a check does.
func captures(t *testing.T, dir string) (captures, runs int) {
	t.Helper()
	out, _, err := kbRun(t, "search", "Acme", "--reports", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var found kb.SearchResult
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		t.Fatal(err)
	}
	for _, g := range found.Results {
		captures += g.CapturesTotal
	}
	if out, _, err = kbRun(t, "check", "Is Acme worth it?", "--reports", dir, "--json"); err != nil {
		t.Fatal(err)
	}
	var asked kb.CheckResult
	if err := json.Unmarshal([]byte(out), &asked); err != nil {
		t.Fatal(err)
	}
	return captures, asked.Total
}

// Two reports made from one failed run are both kept, and share its pages:
// the knowledge base counts one of them, whichever are on disk. A mark in
// the file could not say which: two written at once would both have it, and
// deleting the one marked would lose the pages.
func TestKnowledgeBaseCountsOneReshapeOfAFailedRun(t *testing.T) {
	path, _, deps := checkedRun(t, func(m *ui.Meta) { m.Error = "report writing failed: timeout" })
	dir := filepath.Dir(path)
	if n, _ := captures(t, dir); n != 0 {
		t.Fatalf("the failed run's page is found %d times, want 0", n)
	}
	reshapeOnce(t, deps, path, "brief")
	reshapeOnce(t, deps, path, "table")
	// The failed run itself is listed by check as a failed one.
	if n, runs := captures(t, dir); n != 1 || runs != 2 {
		t.Errorf("two reshapes: the page is found %d times over %d runs, want 1 over 2", n, runs)
	}
	for _, gone := range []string{rewriteOf(path, 2), rewriteOf(path, 3)} {
		saved, err := os.ReadFile(gone)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(gone); err != nil {
			t.Fatal(err)
		}
		if n, runs := captures(t, dir); n != 1 || runs != 2 {
			t.Errorf("without %s: the page is found %d times over %d runs, want 1 over 2", gone, n, runs)
		}
		if err := os.WriteFile(gone, saved, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A replay's rewrite is a replay, and is kept out of the history, which
// holds none. The run says which it is, whatever its directory is called and
// whichever history is in use: --reports replay saves runs in one of that
// name. A run of an earlier version does not say: its Plan call
// does, or the history.
func TestReshapeOfAReplayStaysAReplay(t *testing.T) {
	yes, no := true, false
	for name, tc := range map[string]struct {
		says                  *bool
		planned, listed, want bool
	}{
		"replay": {says: &yes, want: true},
		"run in a directory named replay, not in this history":            {says: &no},
		"replay of an earlier version":                                    {want: true},
		"run of an earlier version, moved or not in this history":         {planned: true},
		"run of an earlier version given its plan, listed in the history": {listed: true},
	} {
		t.Run(name, func(t *testing.T) {
			path, _, deps := checkedRun(t, func(m *ui.Meta) {
				m.Replay, m.Stages = tc.says, []agent.StageStats{{Name: "Analyze"}, {Name: "Summarize"}}
				if tc.planned {
					m.Stages = append([]agent.StageStats{{Name: "Plan"}}, m.Stages...)
				}
			})
			moved := filepath.Join(filepath.Dir(path), "replay", filepath.Base(path))
			if err := os.Mkdir(filepath.Dir(moved), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, moved); err != nil {
				t.Fatal(err)
			}
			if tc.listed {
				if err := saveRun(deps, &agent.ResearchResult{Question: "Is Acme worth it?"}, moved, "quick"); err != nil {
					t.Fatal(err)
				}
			}
			wantReshapeListed(t, deps, moved, !tc.want)
			// The rewrite's own rewrite, under a history with neither.
			deps.Config.DataFile = filepath.Join(t.TempDir(), "other.jsonl")
			// A replay's is kept flat beside it; any other run's goes in a
			// folder of its own, whatever its directory is called.
			next := rewriteOf(moved, 2)
			if tc.want {
				next = strings.TrimSuffix(moved, ".json") + "-2.json"
			}
			wantReshapeListed(t, deps, next, !tc.want)
		})
	}
}

func wantReshapeListed(t *testing.T, deps Deps, path string, want bool) {
	t.Helper()
	before := historyLen(deps)
	reshapeOnce(t, deps, path, "brief")
	if added := historyLen(deps) > before; added != want {
		t.Errorf("the rewrite of %s is in the history: %v, want %v", filepath.Base(path), added, want)
	}
}

func historyLen(deps Deps) int {
	n := 0
	_, _ = store.Open(deps.Config.DataFile).Each(func(store.ResearchResult) { n++ })
	return n
}

// The reports directory is moved, and another made at its path, while the
// page's reshape is in its model call: the report goes where the page reads,
// as a resumed run's does, not into the new directory.
func TestWebReshapeStaysInTheServedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not allow renaming a directory while an os.Root handle is open")
	}
	path, _, deps := checkedRun(t, nil)
	reports := filepath.Dir(path)
	moved := reports + "-moved"
	deps.Assistant = always(swapOnSummarize{report: "## Why\n\nRewritten in place.", onSummarize: func() {
		if err := errors.Join(os.Rename(reports, moved), os.Mkdir(reports, 0o755)); err != nil {
			t.Error(err)
		}
	}})
	load := func() (Deps, error) { return deps, nil }
	baseURL, waitDone := startServeWithDone(t, reports, load, webRun(load, reports, io.Discard))
	assertPostStatus(t, baseURL, `{"reshape":"`+filepath.Base(path)+`"}`, http.StatusAccepted)
	out := waitDone()
	name := doneArtifactJSON(t, out)
	assertReportServed(t, baseURL, name, "Rewritten in place.")
	checkMovedArtifacts(t, moved, lastDone(t, out).Artifacts)
	if files, err := os.ReadDir(reports); err != nil || len(files) != 0 {
		t.Errorf("the new directory holds %v, %v; want nothing", files, err)
	}
}
