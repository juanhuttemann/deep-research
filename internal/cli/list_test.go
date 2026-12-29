package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

func execList(t *testing.T, dataFile string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	d := Deps{Config: config.Config{DataFile: dataFile}}
	cmd := New(func() (Deps, error) { return d, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"list"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func saveTestRecords(t *testing.T, dataFile string, recs ...store.ResearchResult) {
	t.Helper()
	st := store.Open(dataFile)
	for i := range recs {
		r := recs[i]
		if err := st.Save(&r); err != nil {
			t.Fatalf("save record %d: %v", i, err)
		}
	}
}

func TestRunRecordsJSONPathAndDepthInHistory(t *testing.T) {
	dir := t.TempDir()
	reportsDir := filepath.Join(dir, "reports")
	dataFile := filepath.Join(dir, "runs.jsonl")
	deps := Deps{
		Assistant: always(stub{}),
		Config: config.Config{
			DataFile: dataFile,
			Config:   agent.Config{ModelCallTimeout: time.Second},
		},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "how do ocean tides work", "--silent", "--mode", "quick", "--reports", reportsDir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("run: %v", err)
	}

	var saved []store.ResearchResult
	skipped, err := store.Open(dataFile).Each(func(r store.ResearchResult) { saved = append(saved, r) })
	if err != nil || skipped != 0 || len(saved) != 1 {
		t.Fatalf("history: len=%d skipped=%d err=%v", len(saved), skipped, err)
	}
	rec := saved[0]
	if rec.Depth != "quick" {
		t.Errorf("depth = %q, want quick", rec.Depth)
	}
	if !filepath.IsAbs(rec.JSONPath) {
		t.Errorf("json_path = %q, want absolute path", rec.JSONPath)
	}
	if _, err := ui.LoadMeta(rec.JSONPath); err != nil {
		t.Errorf("saved json_path %q is not loadable by LoadMeta (drsh ask): %v", rec.JSONPath, err)
	}

	out, _, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, want := range []string{"Depth: quick", "Report: " + rec.JSONPath} {
		if !strings.Contains(out, want) {
			t.Errorf("list output missing %q:\n%s", want, out)
		}
	}
}

func TestListShowsModelDepthDurationAndPath(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	insidePath := filepath.Join(cwd, "reports", "inside.json")
	if err := os.MkdirAll(filepath.Dir(insidePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(insidePath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "outside.json")
	if err := os.WriteFile(outsidePath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	dataFile := filepath.Join(workDir, "runs.jsonl")
	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 3, 10, 0, 0, 0, time.UTC)
	saveTestRecords(t, dataFile,
		store.ResearchResult{
			ID: "r1",
			ResearchResult: agent.ResearchResult{
				Question:  "older instant run",
				Timestamp: t1,
				Instant:   true,
				Summary:   &agent.Summary{Confidence: "unchecked"},
			},
		},
		store.ResearchResult{
			ID:       "r2",
			JSONPath: outsidePath,
			Depth:    "deep",
			ResearchResult: agent.ResearchResult{
				Question:  "external report question",
				Title:     "External Report Title",
				Model:     "anthropic/claude-sonnet",
				Timestamp: t2,
				Tokens:    12000,
				Findings:  []agent.Finding{{Status: "ok"}, {Status: "degraded"}},
				Summary:   &agent.Summary{Confidence: "high"},
				Stages:    []agent.StageStats{{Name: "Plan", WallMS: 12000}, {Name: "Research", WallMS: 90000}},
			},
		},
		store.ResearchResult{
			ID:       "r3",
			JSONPath: insidePath,
			Depth:    "standard",
			ResearchResult: agent.ResearchResult{
				Question:  "local report question",
				Model:     "openai/gpt-4o",
				Timestamp: t3,
				Tokens:    4500,
				Findings:  []agent.Finding{{Status: "ok"}},
				Summary:   &agent.Summary{Confidence: "medium"},
				Stages:    []agent.StageStats{{Name: "Research", WallMS: 42000}},
			},
		},
	)

	out, stderr, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if stderr != "" {
		t.Errorf("unexpected stderr: %q", stderr)
	}

	// Newest first: r3 before r2 before r1.
	i3 := strings.Index(out, "local report question")
	i2 := strings.Index(out, "External Report Title")
	i1 := strings.Index(out, "older instant run")
	if i3 < 0 || i2 < 0 || i1 < 0 || i3 >= i2 || i2 >= i1 {
		t.Fatalf("entries out of newest-first order:\n%s", out)
	}
	for _, want := range []string{
		"Model: openai/gpt-4o | Depth: standard | Duration: 42s",
		"Report: " + filepath.Join("reports", "inside.json"),
		"Model: anthropic/claude-sonnet | Depth: deep | Duration: 1m42s",
		"Report: " + outsidePath,
		"Depth: instant",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func execListJSON(t *testing.T, dataFile string, args ...string) (listOutput, string) {
	t.Helper()
	raw, stderr, err := execList(t, dataFile, append(args, "--json")...)
	if err != nil {
		t.Fatalf("list %v --json: %v", args, err)
	}
	var got listOutput
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, raw)
	}
	return got, stderr
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListHidesDeletedReportsByDefaultAndShowsWithAll(t *testing.T) {
	dir := t.TempDir()
	existingPath := filepath.Join(dir, "kept.json")
	mustWriteFile(t, existingPath, `{}`)
	missingPath := filepath.Join(dir, "deleted.json")
	dataFile := filepath.Join(dir, "runs.jsonl")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "legacy", ResearchResult: agent.ResearchResult{Question: "legacy no path", Timestamp: now}},
		store.ResearchResult{ID: "gone", JSONPath: missingPath, Depth: "quick", ResearchResult: agent.ResearchResult{Question: "deleted run", Timestamp: now}},
		store.ResearchResult{ID: "kept", JSONPath: existingPath, Depth: "standard", ResearchResult: agent.ResearchResult{Question: "existing run", Timestamp: now}},
	)

	out, _, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Contains(out, "deleted run") || !strings.Contains(out, "existing run") || !strings.Contains(out, "legacy no path") {
		t.Errorf("default list wrong:\n%s", out)
	}

	outAll, _, err := execList(t, dataFile, "--all")
	if err != nil {
		t.Fatalf("list --all: %v", err)
	}
	if !strings.Contains(outAll, "deleted run [deleted]") || !strings.Contains(outAll, "Report: "+missingPath) {
		t.Errorf("list --all wrong:\n%s", outAll)
	}

	got, _ := execListJSON(t, dataFile, "--all")
	if got.Total != 3 || len(got.Runs) != 3 {
		t.Fatalf("got total=%d len=%d, want 3", got.Total, len(got.Runs))
	}
	if got.Runs[0].Deleted || !got.Runs[1].Deleted || got.Runs[2].Deleted {
		t.Errorf("deleted flags = [%v, %v, %v], want [false, true, false]",
			got.Runs[0].Deleted, got.Runs[1].Deleted, got.Runs[2].Deleted)
	}
}

// A rerun takes the file name a deleted run left, and the history then listed
// the deleted run again, with the new one's report as its own.
func TestListKeepsADeletedRunHiddenOnceItsNameIsTaken(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 6, 1, 12, 0, 0, 123456789, time.FixedZone("", 7200))
	path, err := saveMeta(ui.Meta{Question: "q", Report: "new", Timestamp: at.Add(time.Hour)}, dir)
	if err != nil {
		t.Fatal(err)
	}
	dataFile := filepath.Join(dir, "runs.jsonl")
	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "old", JSONPath: path, ResearchResult: agent.ResearchResult{Question: "q", Timestamp: at}},
		store.ResearchResult{ID: "new", JSONPath: path, ResearchResult: agent.ResearchResult{Question: "q", Timestamp: at.Add(time.Hour)}},
	)
	if got, _ := execListJSON(t, dataFile); len(got.Runs) != 1 || got.Runs[0].ID != "new" {
		t.Errorf("listed %+v, want the new run alone", got.Runs)
	}
	if got, _ := execListJSON(t, dataFile, "--all"); len(got.Runs) != 2 || got.Runs[0].Deleted || !got.Runs[1].Deleted {
		t.Errorf("listed with --all %+v, want the old run marked deleted", got.Runs)
	}
}

func TestListAllDeletedHintsAboutAllFlag(t *testing.T) {
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "runs.jsonl")
	saveTestRecords(t, dataFile, store.ResearchResult{
		ID:             "gone",
		JSONPath:       filepath.Join(dir, "missing.json"),
		Depth:          "quick",
		ResearchResult: agent.ResearchResult{Question: "gone run", Timestamp: time.Now()},
	})

	out, _, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out, "1 hidden") || !strings.Contains(out, "--all") {
		t.Errorf("expected hint about hidden deleted run and --all, got: %q", out)
	}

	rawJSON, _, err := execList(t, dataFile, "--json")
	if err != nil {
		t.Fatalf("list --json: %v", err)
	}
	var got listOutput
	if err := json.Unmarshal([]byte(rawJSON), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Total != 0 || got.Runs == nil || len(got.Runs) != 0 {
		t.Errorf("expected empty non-nil runs slice, got: %+v", got)
	}
}

// A list that showed some runs and hid others behind deleted report files
// said nothing about the hidden ones, so it read as the whole history.
func TestListShownRunsEndWithHiddenDeletedHint(t *testing.T) {
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "runs.jsonl")
	now := time.Now()
	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "kept", ResearchResult: agent.ResearchResult{Question: "tidal power", Timestamp: now}},
		store.ResearchResult{ID: "gone", JSONPath: filepath.Join(dir, "missing.json"),
			ResearchResult: agent.ResearchResult{Question: "geothermal wells", Timestamp: now.Add(time.Hour)}},
	)

	out, _, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := "\n\n1 hidden with deleted report files; pass --all to include them\n"
	if !strings.Contains(out, "tidal power") || !strings.HasSuffix(out, want) {
		t.Errorf("want the shown run and a closing hint %q, got: %q", want, out)
	}

	out, _, err = execList(t, dataFile, "--all")
	if err != nil {
		t.Fatalf("list --all: %v", err)
	}
	if strings.Contains(out, "hidden") {
		t.Errorf("--all hides nothing, so it should not hint: %q", out)
	}

	rawJSON, _, err := execList(t, dataFile, "--json")
	if err != nil {
		t.Fatalf("list --json: %v", err)
	}
	if strings.Contains(rawJSON, "hidden") {
		t.Errorf("--json should carry no hint: %q", rawJSON)
	}
}

// The hidden count once included deleted runs a -q or --model filter would
// have dropped, so the hint was suppressed under filters; it now counts
// only the deleted runs that match.
func TestListHiddenDeletedHintCountsOnlyFilterMatches(t *testing.T) {
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "runs.jsonl")
	now := time.Now()
	missing := filepath.Join(dir, "missing.json")
	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "kept", ResearchResult: agent.ResearchResult{Question: "tidal power", Model: "openai/gpt-4o", Timestamp: now}},
		store.ResearchResult{ID: "gone-tidal", JSONPath: missing,
			ResearchResult: agent.ResearchResult{Question: "tidal barrages", Model: "openai/gpt-4o", Timestamp: now.Add(time.Hour)}},
		store.ResearchResult{ID: "gone-other", JSONPath: missing,
			ResearchResult: agent.ResearchResult{Question: "geothermal wells", Model: "anthropic/claude", Timestamp: now.Add(2 * time.Hour)}},
	)

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-q", "tidal"}, "\n\n1 hidden with deleted report files; pass --all to include them\n"},
		{[]string{"--model", "claude"}, "no matching research runs (1 hidden with deleted report files; pass --all to include them)\n"},
		{[]string{"-q", "geothermal", "--model", "openai"}, "no matching research runs\n"},
		{nil, "\n\n2 hidden with deleted report files; pass --all to include them\n"},
	}
	for _, c := range cases {
		out, _, err := execList(t, dataFile, c.args...)
		if err != nil {
			t.Fatalf("list %v: %v", c.args, err)
		}
		if !strings.HasSuffix(out, c.want) {
			t.Errorf("list %v = %q, want it to end with %q", c.args, out, c.want)
		}
	}
}

func seedFilterHistory(t *testing.T) string {
	t.Helper()
	dataFile := filepath.Join(t.TempDir(), "runs.jsonl")
	now := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "1", Depth: "quick", ResearchResult: agent.ResearchResult{
			Question: "compare wind turbines in 2026", Title: "Offshore Wind Outlook", Model: "openai/gpt-4o", Timestamp: now,
		}},
		store.ResearchResult{ID: "2", Depth: "standard", ResearchResult: agent.ResearchResult{
			Question: "solar battery storage costs", Title: "Grid Storage Economics", Model: "anthropic/claude-sonnet", Timestamp: now.Add(time.Hour),
		}},
		store.ResearchResult{ID: "3", Depth: "deep", ResearchResult: agent.ResearchResult{
			Question: "offshore solar and wind hybrid farms", Title: "Hybrid Renewables", Model: "openai/gpt-5", Timestamp: now.Add(2 * time.Hour),
		}},
	)
	return dataFile
}

func TestListFiltersByQueryModelAndLimit(t *testing.T) {
	dataFile := seedFilterHistory(t)

	// Multi-word query spanning title/question and model, case-insensitive.
	out, _, err := execList(t, dataFile, "-q", "OFFSHORE gpt-4o")
	if err != nil {
		t.Fatalf("list -q: %v", err)
	}
	if !strings.Contains(out, "Offshore Wind Outlook") || strings.Contains(out, "Hybrid Renewables") || strings.Contains(out, "Grid Storage") {
		t.Errorf("query mismatch:\n%s", out)
	}

	// --model matches model substring only.
	out, _, err = execList(t, dataFile, "--model", "CLAUDE")
	if err != nil {
		t.Fatalf("list --model: %v", err)
	}
	if !strings.Contains(out, "Grid Storage Economics") || strings.Contains(out, "Offshore Wind") {
		t.Errorf("--model mismatch:\n%s", out)
	}

	// -n / --limit caps newest-first; --json keeps full matched count in total.
	got, _ := execListJSON(t, dataFile, "--model", "openai", "-n", "1")
	if got.Total != 2 || len(got.Runs) != 1 || got.Runs[0].ID != "3" {
		t.Errorf("limit json = %+v, want total=2 and newest run id=3", got)
	}

	out, _, err = execList(t, dataFile, "--query", "quantum")
	if err != nil || !strings.Contains(out, "no matching research runs") {
		t.Errorf("no-match: out=%q err=%v", out, err)
	}
}

// seedOutcomeHistory saves runs that differ in tier, confidence, blocked
// statements and error; "gone" matches what "deep-low" does, its file deleted.
func seedOutcomeHistory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "runs.jsonl")
	at := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	run := func(id, depth, confidence string, blocked bool, runErr string) store.ResearchResult {
		at = at.Add(time.Hour)
		r := store.ResearchResult{ID: id, Depth: depth, ResearchResult: agent.ResearchResult{
			Question: "question " + id, Timestamp: at, Error: runErr,
		}}
		if confidence != "" {
			r.Summary = &agent.Summary{Confidence: confidence}
		}
		// Fact-checked, as all but the legacy and instant runs are.
		if depth != "" {
			r.FactCheck = &agent.FactCheckResult{}
			r.Analysis = &agent.Analysis{Conclusions: []agent.Recommendation{{}}}
			if blocked {
				r.Analysis.Conclusions[0].Blocked = "not supported"
			}
		}
		return r
	}
	gone := run("gone", "deep", "low", true, "budget reached")
	gone.JSONPath = filepath.Join(dir, "missing.json")
	instant := run("instant", "", "unchecked", false, "")
	instant.Instant = true
	saveTestRecords(t, dataFile,
		gone,
		run("legacy", "", "medium", false, ""),
		instant,
		run("standard", "standard", "High", false, ""),
		run("deep-low", "deep", "low", true, "budget reached"),
		run("deep-blocked", "deep", "medium", true, ""),
		run("quick-failed", "quick", "", false, "provider gave up"),
	)
	return dataFile
}

func TestListFiltersByModeConfidenceAndOutcome(t *testing.T) {
	dataFile := seedOutcomeHistory(t)
	cases := []struct {
		args   string
		want   string // ids, newest first
		hidden bool   // whether the deleted run matches too
	}{
		{"--mode deep", "deep-blocked deep-low", true},
		{"--mode DEEP", "deep-blocked deep-low", true},
		// The legacy run recorded no tier, and is not taken for a standard one.
		{"--mode standard", "standard", false},
		{"--mode instant", "instant", false},
		{"--confidence low", "deep-low", true},
		{"--confidence high", "standard", false},
		{"--confidence Unchecked", "instant", false},
		{"--confidence unknown", "quick-failed", false},
		{"--blocked", "deep-blocked deep-low", true},
		{"--incomplete", "quick-failed deep-low", true},
		{"--blocked --incomplete", "deep-low", true},
		{"--mode deep --confidence medium", "deep-blocked", false},
		{"--mode deep -q deep-low", "deep-low", false},
		{"--mode quick --blocked", "", false},
		{"--mode deep --all", "deep-blocked deep-low gone", false},
	}
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			args := strings.Fields(c.args)
			got, _ := execListJSON(t, dataFile, args...)
			ids := make([]string, len(got.Runs))
			for i, r := range got.Runs {
				ids[i] = r.ID
			}
			if strings.Join(ids, " ") != c.want || got.Total != len(ids) {
				t.Errorf("json ids = %v total = %d, want %q", ids, got.Total, c.want)
			}

			assertListText(t, dataFile, args, ids, c.hidden)
		})
	}

	// --limit cuts what is shown, not the total.
	got, _ := execListJSON(t, dataFile, "--mode", "deep", "-n", "1")
	if got.Total != 2 || len(got.Runs) != 1 || got.Runs[0].ID != "deep-blocked" {
		t.Errorf("limited = %+v, want total=2 and the newest deep run", got)
	}
}

// assertListText checks that the text list shows the runs ids names, and says
// a deleted run matched only when hidden.
func assertListText(t *testing.T, dataFile string, args, ids []string, hidden bool) {
	t.Helper()
	const hint = "1 hidden with deleted report files"
	out, _, err := execList(t, dataFile, args...)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "Confidence: "); n != len(ids) {
		t.Errorf("text lists %d runs, want %d:\n%s", n, len(ids), out)
	}
	for _, id := range ids {
		if !strings.Contains(out, "question "+id+"\n") && !strings.Contains(out, "question "+id+" [deleted]\n") {
			t.Errorf("text is missing %s:\n%s", id, out)
		}
	}
	if strings.Contains(out, hint) != hidden {
		t.Errorf("hidden-deleted hint shown = %v, want %v:\n%s", !hidden, hidden, out)
	}
	if len(ids) == 0 && out != "no matching research runs\n" {
		t.Errorf("no match = %q", out)
	}
}

func TestListRejectsUnknownFilterValues(t *testing.T) {
	dataFile := seedOutcomeHistory(t)
	_, modeErr := ui.ParseDepthMode("deeep")
	const levels = "(want high | medium | low | unchecked | unknown)"
	cases := []struct{ flag, value, want string }{
		{"--mode", "deeep", modeErr.Error()},
		{"--mode", "", `unknown mode "" (want quick | standard | deep | instant)`},
		{"--confidence", "lowish", `unknown confidence "lowish" ` + levels},
		{"--confidence", "", `unknown confidence "" ` + levels},
	}
	for _, c := range cases {
		out, _, err := execList(t, dataFile, c.flag, c.value, "--json")
		if err == nil || err.Error() != c.want {
			t.Errorf("%s %q: err = %v, want %s", c.flag, c.value, err, c.want)
		}
		if out != "" {
			t.Errorf("%s %q printed to stdout: %q", c.flag, c.value, out)
		}
	}
}

// seedDatedHistory saves runs around 10 March 2026 local time, one with no
// timestamp, and one made an hour ago.
func seedDatedHistory(t *testing.T) string {
	t.Helper()
	dataFile := filepath.Join(t.TempDir(), "runs.jsonl")
	run := func(id string, at time.Time) store.ResearchResult {
		return store.ResearchResult{ID: id, ResearchResult: agent.ResearchResult{
			Question: "question " + id, Timestamp: at, Tokens: 100}}
	}
	day := func(d, h, m, s, ns int) time.Time { return time.Date(2026, 3, d, h, m, s, ns, time.Local) }
	saveTestRecords(t, dataFile,
		run("undated", time.Time{}),
		run("eve", day(9, 23, 59, 59, 999_999_999)),
		run("first", day(10, 0, 0, 0, 0)),
		run("noon", day(10, 12, 0, 0, 0)),
		run("last", day(10, 23, 59, 59, 999_999_999)),
		run("next", day(11, 0, 0, 0, 0)),
		run("recent", time.Now().Add(-time.Hour)),
	)
	return dataFile
}

func TestListFiltersByTimeRange(t *testing.T) {
	dataFile := seedDatedHistory(t)
	noon := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
	cases := []struct {
		args string
		want string // ids, newest first
	}{
		{"", "recent next last noon first eve undated"},
		{"--since 2026-03-10", "recent next last noon first"},
		{"--until 2026-03-10", "last noon first eve"},
		{"--since 2026-03-10 --until 2026-03-10", "last noon first"},
		{"--since " + noon + " --until 2026-03-11", "next last noon"},
		{"--until " + noon, "noon first eve"},
		{"--since " + noon + " --until " + noon, "noon"},
		{"--since 2h", "recent"},
		{"--since 1d", "recent"},
		{"--since 1d --until 2h", ""},
		{"--since 2026-03-10 --until 2026-03-10 -q noon", "noon"},
	}
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			args := strings.Fields(c.args)
			got, _ := execListJSON(t, dataFile, append(args, "--totals")...)
			ids := make([]string, len(got.Runs))
			for i, r := range got.Runs {
				ids[i] = r.ID
			}
			if strings.Join(ids, " ") != c.want || got.Total != len(ids) {
				t.Errorf("json ids = %v total = %d, want %q", ids, got.Total, c.want)
			}
			if want := (listTotals{Runs: len(ids), Tokens: int64(100 * len(ids))}); got.Totals == nil || *got.Totals != want {
				t.Errorf("totals = %+v, want %+v", got.Totals, want)
			}
			assertListText(t, dataFile, args, ids, false)
		})
	}

	// --limit cuts what is shown, not the period's totals.
	args := []string{"--since", "2026-03-10", "--until", "2026-03-10", "-n", "1", "--totals"}
	got, _ := execListJSON(t, dataFile, args...)
	if len(got.Runs) != 1 || got.Runs[0].ID != "last" || got.Total != 3 || got.Totals.Runs != 3 {
		t.Errorf("limited = %+v totals = %+v, want the newest of 3", got, got.Totals)
	}
	out, _, err := execList(t, dataFile, args...)
	if err != nil || !strings.HasSuffix(out, "\nTotal: 3 runs | Tokens: 300\n") {
		t.Errorf("text totals: err=%v out=%q", err, out)
	}
}

func TestListRejectsInvalidTimeRange(t *testing.T) {
	dataFile := seedDatedHistory(t)
	for _, flag := range []string{"--since", "--until"} {
		for _, bad := range []string{"", "yesterday", "2026-02-30", "2026-3-1", "2026-03-01T10:00",
			"2026-03-10T12:00:00+05:60", "2026-03-10T12:00:00+24:00", "2026-03-10T1:00:00Z", "2026-03-10T12:00:00,5Z",
			"7", "d", "-7d", "-24h", "1.5d", "99999999999d"} {
			for _, extra := range [][]string{{"--json"}, {"--totals"}} {
				out, _, err := execList(t, dataFile, append([]string{flag + "=" + bad}, extra...)...)
				if want := fmt.Sprintf("invalid %s %q (want YYYY-MM-DD", flag, bad); err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Errorf("%s=%q: err = %v, want %s", flag, bad, err, want)
				}
				if out != "" {
					t.Errorf("%s=%q printed to stdout: %q", flag, bad, out)
				}
			}
		}
	}

	for _, c := range [][2]string{
		{"2026-03-11", "2026-03-10"},
		{"1h", "2h"},
		{"2026-03-10T12:00:01Z", "2026-03-10T12:00:00Z"},
		{"24h", "2026-03-10"},
	} {
		out, _, err := execList(t, dataFile, "--since", c[0], "--until", c[1], "--json")
		if want := "--since " + c[0] + " is after --until " + c[1]; err == nil || err.Error() != want {
			t.Errorf("%v: err = %v, want %s", c, err, want)
		}
		if out != "" {
			t.Errorf("%v printed to stdout: %q", c, out)
		}
	}
}

func TestParseTimeBound(t *testing.T) {
	cairo, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		t.Skipf("no time zone data: %v", err)
	}
	// Cairo's clocks went from 00:00 to 01:00 on 26 April 2024, so that day has
	// 23 hours and no midnight.
	now := time.Date(2024, 4, 27, 15, 0, 0, 0, cairo)
	cases := []struct {
		in       string
		endOfDay bool
		want     string // UTC
	}{
		{"2024-04-25", false, "2024-04-24T22:00:00Z"},
		{"2024-04-25", true, "2024-04-25T21:59:59.999999999Z"},
		{"2024-04-26", false, "2024-04-25T22:00:00Z"},
		{"2024-04-26", true, "2024-04-26T20:59:59.999999999Z"},
		{"2024-04-26T10:00:00+05:00", true, "2024-04-26T05:00:00Z"},
		{"2024-04-26T10:00:00.25-23:59", false, "2024-04-27T09:59:00.25Z"},
		{"90m", false, "2024-04-27T10:30:00Z"},
		// Days keep the clock time; hours are elapsed time.
		{"2d", false, "2024-04-25T13:00:00Z"},
		{"48h", false, "2024-04-25T12:00:00Z"},
	}
	for _, c := range cases {
		got, err := parseTimeBound(c.in, now, c.endOfDay)
		if err != nil || got.UTC().Format(time.RFC3339Nano) != c.want {
			t.Errorf("parseTimeBound(%q, end %v) = %v, %v, want %s", c.in, c.endOfDay, got.UTC(), err, c.want)
		}
	}
}

func TestListRejectsInvalidLimit(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "runs.jsonl")
	for _, bad := range []string{"0", "-2"} {
		out, _, err := execList(t, dataFile, "--limit", bad, "--json")
		if err == nil {
			t.Errorf("--limit %s should fail", bad)
		}
		if out != "" {
			t.Errorf("--limit %s should print nothing to stdout, got: %q", bad, out)
		}
	}
}

func TestListJSONEnvelopeAndSkippedCount(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	reportPath := filepath.Join(workDir, "reports", "kept.json")
	mustWriteFile(t, reportPath, `{}`)

	emptyJSON, stderr, err := execList(t, filepath.Join(workDir, "missing.jsonl"), "--json")
	if err != nil || stderr != "" || !strings.Contains(emptyJSON, `"runs": []`) {
		t.Fatalf("empty list --json: err=%v stderr=%q out=%s", err, stderr, emptyJSON)
	}

	dataFile := filepath.Join(workDir, "runs.jsonl")
	want := listed{
		ID:         "ok-1",
		Timestamp:  time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		Question:   "sample question",
		Title:      "Sample Title",
		Model:      "openai/gpt-4o",
		Provider:   "openrouter.ai",
		Depth:      "standard",
		Confidence: "high",
		Findings:   2,
		Fetched:    1,
		Tokens:     1234,
		DurationMS: 4000,
		JSONPath:   reportPath,
		Error:      "partial timeout",
	}
	saveTestRecords(t, dataFile, store.ResearchResult{
		ID: want.ID, JSONPath: reportPath, Depth: want.Depth,
		ResearchResult: agent.ResearchResult{
			Question: want.Question, Title: want.Title, Model: want.Model, Provider: want.Provider,
			Tokens: want.Tokens, Findings: []agent.Finding{{Status: "ok"}, {Status: "degraded"}},
			Summary:   &agent.Summary{Confidence: want.Confidence},
			Stages:    []agent.StageStats{{Name: "Plan", WallMS: 1500}, {Name: "Research", WallMS: 2500}},
			Timestamp: want.Timestamp, Error: want.Error,
		},
	})
	f, err := os.OpenFile(dataFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{corrupt\n")
	_ = f.Close()

	got, stderr := execListJSON(t, dataFile)
	if stderr != "" {
		t.Errorf("json mode should not print warning to stderr, got: %q", stderr)
	}
	if got.Total != 1 || got.Skipped != 1 || len(got.Runs) != 1 {
		t.Fatalf("envelope = %+v", got)
	}
	if got.Runs[0] != want {
		t.Errorf("json run entry = %+v, want %+v", got.Runs[0], want)
	}
}

// The history kept each run's estimated cost and list never showed it. A run
// with no known price has none, which must not read as free.
func TestListShowsEstimatedCostWhenKnown(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "runs.jsonl")
	at := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		id   string
		cost float64
		line string
	}{
		{"unpriced", 0, "Tokens: 1000"},
		{"priced", 0.1449, "Tokens: 1000 | Cost: ~$0.14"},
		{"under-a-cent", 0.004, "Tokens: 1000 | Cost: <$0.01"},
	}
	for _, c := range cases {
		saveTestRecords(t, dataFile, store.ResearchResult{ID: c.id, ResearchResult: agent.ResearchResult{
			Question: c.id, Timestamp: at, Tokens: 1000, CostUSD: c.cost}})
	}

	out, _, err := execList(t, dataFile)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, c := range cases {
		want := "[2026-09-01] " + c.id + "\nConfidence: unknown | Findings: 0 | Fetched: 0/0 | " + c.line + "\n"
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	raw, _, err := execList(t, dataFile, "--json")
	if err != nil {
		t.Fatalf("list --json: %v", err)
	}
	var got struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, raw)
	}
	if len(got.Runs) != len(cases) {
		t.Fatalf("listed %d runs, want %d", len(got.Runs), len(cases))
	}
	for i, c := range cases {
		run := got.Runs[len(cases)-1-i] // newest first
		cost, ok := run["cost_usd"]
		if ok != (c.cost > 0) || (ok && cost != c.cost) {
			t.Errorf("%s: cost_usd = %v (present %v), want %v", c.id, cost, ok, c.cost)
		}
	}
}

// seedTotalsHistory saves three runs on "acme/one", the oldest unpriced, and
// one unpriced on "acme/two" whose report was deleted.
func seedTotalsHistory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dataFile := filepath.Join(dir, "runs.jsonl")
	at := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	run := func(id, model, path string, tokens int, cost float64, ms int64) store.ResearchResult {
		at = at.Add(time.Hour)
		return store.ResearchResult{ID: id, JSONPath: path, ResearchResult: agent.ResearchResult{
			Question: id, Model: model, Timestamp: at, Tokens: tokens, CostUSD: cost,
			Stages: []agent.StageStats{{Name: "Plan", WallMS: ms}}}}
	}
	saveTestRecords(t, dataFile,
		run("unpriced", "acme/one", "", 1000, 0, 60_000),
		run("priced", "acme/one", "", 2000, 0.25, 30_000),
		run("newest", "acme/one", "", 4000, 0.5, 12_000),
		run("gone", "acme/two", filepath.Join(dir, "gone.json"), 8000, 0, 0),
	)
	return dataFile
}

func TestListTotalsCoverEveryMatch(t *testing.T) {
	dataFile := seedTotalsHistory(t)
	hint := "\n" + hiddenDeletedHint(1) + "\n"
	cases := []struct {
		args string
		line string // the text line, empty when nothing matches
		tail string
		want listTotals
	}{
		{"", "Total: 3 runs | Tokens: 7000 | Cost: ~$0.75 (2 of 3 runs priced) | Duration: 1m42s", hint,
			listTotals{Runs: 3, PricedRuns: 2, Tokens: 7000, CostUSD: 0.75, DurationMS: 102_000}},
		{"--model one -n 1", "Total: 3 runs | Tokens: 7000 | Cost: ~$0.75 (2 of 3 runs priced) | Duration: 1m42s", "",
			listTotals{Runs: 3, PricedRuns: 2, Tokens: 7000, CostUSD: 0.75, DurationMS: 102_000}},
		{"-q newest", "Total: 1 run | Tokens: 4000 | Cost: ~$0.50 | Duration: 12s", "",
			listTotals{Runs: 1, PricedRuns: 1, Tokens: 4000, CostUSD: 0.5, DurationMS: 12_000}},
		{"-q unpriced", "Total: 1 run | Tokens: 1000 | Duration: 1m00s", "",
			listTotals{Runs: 1, Tokens: 1000, DurationMS: 60_000}},
		{"--model two --all", "Total: 1 run | Tokens: 8000", "",
			listTotals{Runs: 1, Tokens: 8000}},
		{"-q nothing", "", "", listTotals{}},
	}
	for _, c := range cases {
		t.Run(c.args, func(t *testing.T) {
			args := strings.Fields(c.args)
			plain, _, err := execList(t, dataFile, args...)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			out, _, err := execList(t, dataFile, append(args, "--totals")...)
			if err != nil {
				t.Fatalf("list --totals: %v", err)
			}
			want := plain
			if c.line != "" {
				want = strings.TrimSuffix(plain, c.tail) + "\n" + c.line + "\n" + c.tail
			}
			if out != want {
				t.Errorf("text =\n%s\nwant\n%s", out, want)
			}
			got, _ := execListJSON(t, dataFile, append(args, "--totals")...)
			if got.Totals == nil || *got.Totals != c.want || got.Total != c.want.Runs {
				t.Errorf("totals = %+v (total %d), want %+v", got.Totals, got.Total, c.want)
			}
		})
	}
}

// Scripts read the envelope: a key they never asked for must not appear, and
// an unknown cost must be absent, not 0.
func TestListTotalsJSONKeys(t *testing.T) {
	dataFile := seedTotalsHistory(t)
	keys := func(args ...string) (envelope, totals map[string]json.RawMessage) {
		t.Helper()
		raw, _, err := execList(t, dataFile, append(args, "--json")...)
		if err != nil {
			t.Fatalf("list %v: %v", args, err)
		}
		if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope["totals"] != nil {
			if err := json.Unmarshal(envelope["totals"], &totals); err != nil {
				t.Fatal(err)
			}
		}
		return envelope, totals
	}
	if envelope, _ := keys(); len(envelope) != 3 || envelope["totals"] != nil {
		t.Errorf("without --totals the envelope has %d keys, totals %s", len(envelope), envelope["totals"])
	}
	_, totals := keys("--totals", "-q", "nothing")
	for _, k := range []string{"runs", "priced_runs", "tokens", "duration_ms"} {
		if string(totals[k]) != "0" {
			t.Errorf("totals.%s = %q, want 0", k, totals[k])
		}
	}
	if cost, ok := totals["cost_usd"]; ok {
		t.Errorf("cost_usd = %s with no priced run, want it absent", cost)
	}
}

func TestListRejectsPositionalArgs(t *testing.T) {
	_, _, err := execList(t, filepath.Join(t.TempDir(), "runs.jsonl"), "unexpected")
	if err == nil {
		t.Fatal("expected positional arg to be rejected")
	}
}

func TestFormatListDuration(t *testing.T) {
	cases := []struct {
		ms   int64
		want string
	}{
		{450, "450ms"},
		{1000, "1s"},
		{1499, "1s"},
		{1500, "2s"},
		{59499, "59s"},
		{59500, "1m00s"},
		{102000, "1m42s"},
		{3661000, "1h01m01s"},
	}
	for _, tc := range cases {
		if got := formatListDuration(tc.ms); got != tc.want {
			t.Errorf("formatListDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	// The root is of a drive on Windows, where a path without one is relative.
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	cwd := filepath.Join(root, "work", "proj")
	cases := []struct {
		p, want string
	}{
		{filepath.Join(cwd, "reports", "a.json"), filepath.Join("reports", "a.json")},
		{filepath.Join(root, "work", "proj2", "a.json"), filepath.Join(root, "work", "proj2", "a.json")},
		{filepath.Join(root, "other", "a.json"), filepath.Join(root, "other", "a.json")},
		{"reports/rel.json", "reports/rel.json"},
	}
	for _, tc := range cases {
		if got := displayPath(tc.p, cwd); got != tc.want {
			t.Errorf("displayPath(%q, %q) = %q, want %q", tc.p, cwd, got, tc.want)
		}
	}
}
