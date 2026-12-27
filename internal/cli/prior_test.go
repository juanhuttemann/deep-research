package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// judged is sidecar() with a tier, a confidence and two of its three units
// blocked by the fact-check.
func judged() ui.Meta {
	m := sidecar()
	m.Depth, m.Confidence = "standard", "medium"
	m.Analysis.Recommendations = []agent.Recommendation{{Statement: "Visit in summer", Claims: []string{"c1"}, Blocked: "c1 is about winter"}}
	m.Analysis.Conclusions = []agent.Recommendation{{Statement: "Fjords are deep", Claims: []string{"c1"}},
		{Statement: "Fjords are new", Claims: []string{"c1"}, Blocked: "does not follow"}}
	return m
}

// kb check says each run's tier, confidence and blocked count: in JSON,
// null where the file does not say, and in text after the path.
func TestKBCheckCarriesQuality(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "a.json"), judged())
	older := sidecar()
	older.Timestamp = older.Timestamp.Add(-time.Hour)
	older.Analysis = nil
	writeJSON(t, filepath.Join(root, "b.json"), older)
	out, _, err := kbRun(t, "check", "--reports", root, "--json", "--", sidecar().Question)
	if err != nil {
		t.Fatal(err)
	}
	var res kb.CheckResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Runs) != 2 {
		t.Fatalf("check = %s (%v)", out, err)
	}
	a, b := res.Runs[0], res.Runs[1]
	if a.Depth == nil || *a.Depth != "standard" || a.Confidence == nil || *a.Confidence != "medium" || a.Blocked == nil || *a.Blocked != 2 {
		t.Errorf("a.json = %+v, want standard, medium, 2 blocked", a)
	}
	if b.Depth != nil || b.Confidence != nil || b.Blocked != nil {
		t.Errorf("b.json = %+v, want nulls for what its file does not say", b)
	}
	text, _, err := kbRun(t, "check", "--reports", root, "--", sidecar().Question)
	if err != nil || !strings.Contains(text, "a.json  (standard · medium confidence · 2 blocked)") {
		t.Errorf("text = %q (%v)", text, err)
	}
}

// A confidence, depth or analysis of another shape is left out; the run is
// listed still, as before they were read.
func TestKBCheckKeepsARunWithMistypedQuality(t *testing.T) {
	root := t.TempDir()
	b, _ := json.Marshal(sidecar())
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["confidence"], m["depth"], m["analysis"] = 7, []any{1}, "the answer"
	writeJSON(t, filepath.Join(root, "a.json"), m)
	out, _, err := kbRun(t, "check", "--reports", root, "--json", "--", sidecar().Question)
	var res kb.CheckResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || res.Total != 1 || len(res.Skipped) != 0 {
		t.Fatalf("check = %s (%v)", out, err)
	}
	if r := res.Runs[0]; r.Confidence != nil || r.Depth != nil || r.Blocked != nil {
		t.Errorf("run = %+v", r)
	}
}

// drsh list says how many units a fact-checked run had blocked; a run never
// fact-checked (legacy, instant) says nothing of it.
func TestListShowsBlockedCount(t *testing.T) {
	dataFile := filepath.Join(t.TempDir(), "runs.jsonl")
	m := judged()
	saveTestRecords(t, dataFile,
		store.ResearchResult{ID: "r1", ResearchResult: agent.ResearchResult{Question: "checked run", Timestamp: m.Timestamp,
			Analysis: m.Analysis, FactCheck: m.FactCheck, Summary: &agent.Summary{Confidence: "medium"}}},
		store.ResearchResult{ID: "r2", ResearchResult: agent.ResearchResult{Question: "legacy run", Timestamp: m.Timestamp.Add(-time.Hour),
			Analysis: &agent.Analysis{Answer: "text"}}},
	)
	out, _, err := execList(t, dataFile)
	if err != nil || !strings.Contains(out, "Confidence: medium | Blocked: 2 | Findings") || strings.Count(out, "Blocked:") != 1 {
		t.Errorf("list = %s (%v)", out, err)
	}
	js, _, err := execList(t, dataFile, "--json")
	var got struct{ Runs []map[string]any }
	if err != nil || json.Unmarshal([]byte(js), &got) != nil || len(got.Runs) != 2 {
		t.Fatalf("list --json = %s (%v)", js, err)
	}
	for _, r := range got.Runs {
		b, ok := r["blocked"]
		if r["id"] == "r1" && b != float64(2) || r["id"] == "r2" && ok {
			t.Errorf("run = %+v, want 2 blocked for r1 and none for r2", r)
		}
	}
}

// The plan's review names the newest run of the question, with its quality
// and how to open it from where the run was started; with none, the
// closest related run; never the run's own checkpoint.
func TestPriorRunForThePlansReview(t *testing.T) {
	root := t.TempDir()
	exact := judged()
	exact.Model = "vendor/Atlas-2"
	writeJSON(t, filepath.Join(root, "a.json"), exact)
	nested := sidecar()
	nested.Timestamp = nested.Timestamp.Add(-time.Hour)
	writeJSON(t, filepath.Join(root, "pi-run", "b.json"), nested)
	related := sidecar()
	related.Question, related.Title = "How do glaciers carve fjords in Norway?", "Norwegian fjords"
	writeJSON(t, filepath.Join(root, "c.json"), related)
	own := filepath.Join(root, "own.ab12.partial.json")
	writeJSON(t, own, map[string]any{"version": 1, "question": sidecar().Question, "plan": []any{map[string]any{"name": "x"}}})
	if err := os.Chtimes(own, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	ownPath := func() string { return own }

	p, ok := priorRun(withSession(context.Background()), root, ownPath)(sidecar().Question)
	if !ok || p.Related || p.Runs != 3 || p.Title != "Glacial fjords" || p.Open != "Esc, then /resume to open it" ||
		p.Model != exact.Model || ui.QualityNote(p.Quality) != "medium confidence · 2 blocked" {
		t.Errorf("session prior = %+v, ok %v", p, ok)
	}
	p, _ = priorRun(context.Background(), root, ownPath)(sidecar().Question)
	if want := "Esc, then drsh ask " + filepath.Join(root, "a.json") + " opens it"; p.Open != want {
		t.Errorf("-p open = %q, want %q", p.Open, want)
	}
	p, ok = priorRun(withSession(context.Background()), root, ownPath)("Why do fjords in Norway form from glaciers?")
	if !ok || !p.Related || p.Title != "Norwegian fjords" || p.Model != "" {
		t.Errorf("related prior = %+v, ok %v", p, ok)
	}
	if _, ok := priorRun(context.Background(), root, ownPath)("Why is the sea salty?"); ok {
		t.Error("an unrelated question named a prior run")
	}
}

// /resume lists the reports directory's own runs, flat or in their folder:
// the session's hint names it for those, and for nothing below them.
func TestOpenHintNamesResumeForARunInItsFolder(t *testing.T) {
	ctx, root := withSession(context.Background()), t.TempDir()
	for path, want := range map[string]string{
		"b.json":          "Esc, then /resume to open it",
		"b-2/b-2.json":    "Esc, then /resume to open it",
		"pi-run/b.json":   "",
		"pi-run/b/b.json": "",
	} {
		if hint := openHint(ctx, root, kb.Asked{Path: path, State: kb.StateComplete}); hint != want {
			t.Errorf("openHint(%s) = %q, want %q", path, hint, want)
		}
	}
}

// The run's own checkpoint is the only run of its question: no hint.
func TestPriorRunSkipsTheRunsOwnCheckpoint(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "own.ab12.partial.json")
	writeJSON(t, own, map[string]any{"version": 1, "question": "Why do glaciers move?", "plan": []any{map[string]any{"name": "x"}}})
	if p, ok := priorRun(context.Background(), root, func() string { return own })("Why do glaciers move?"); ok {
		t.Errorf("named its own checkpoint: %+v", p)
	}
	if p, ok := priorRun(context.Background(), root, func() string { return "" })("Why do glaciers move?"); !ok || !p.Stopped {
		t.Errorf("another run's checkpoint = %+v, ok %v, want it named as stopped", p, ok)
	}
}
