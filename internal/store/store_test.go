package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func tempStore(t *testing.T) *Store {
	t.Helper()
	return Open(filepath.Join(t.TempDir(), "nested", "research.jsonl"))
}

// TestSaveAppendsAndCreatesDir: the data file lives under ~/.deep-research,
// which may not exist yet, and every run appends one line to it.
func TestSaveAppendsAndCreatesDir(t *testing.T) {
	s := tempStore(t)
	for i, q := range []string{"first question", "second question"} {
		if err := s.Save(&ResearchResult{
			ID: NewID(), ResearchResult: agent.ResearchResult{Question: q, Timestamp: time.Now(),
				Summary:  &agent.Summary{Confidence: "high"},
				Findings: []agent.Finding{{Query: q, Title: "t", URL: "https://e.example/" + q}}},
		}); err != nil {
			t.Fatalf("Save %d: %v", i, err)
		}
	}

	got, _, err := list(s)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("List returned %d runs, want 2", len(got))
	}
	if got[0].Question != "first question" || got[1].Question != "second question" {
		t.Errorf("runs out of order: %q, %q", got[0].Question, got[1].Question)
	}
	if len(got[0].Findings) != 1 || got[0].Findings[0].URL == "" {
		t.Errorf("findings did not round-trip: %+v", got[0].Findings)
	}
}

// TestListSkipsCorruptLines: an append interrupted mid-write leaves a partial
// line. That must cost the reader that one run, not the whole history.
func TestListSkipsCorruptLines(t *testing.T) {
	s := tempStore(t)
	if err := s.Save(&ResearchResult{ID: "1", ResearchResult: agent.ResearchResult{Question: "good one"}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	f.WriteString("{\"id\":\"2\",\"question\":\"trunc\n\n   \n")
	f.Close()
	if err := s.Save(&ResearchResult{ID: "3", ResearchResult: agent.ResearchResult{Question: "good two"}}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, _, err := list(s)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("List returned %d runs, want the 2 intact ones", len(got))
	}
	if got[0].Question != "good one" || got[1].Question != "good two" {
		t.Errorf("wrong runs survived: %q, %q", got[0].Question, got[1].Question)
	}
}

// TestListMissingFileIsEmpty: `list` before the first run is not an error.
func TestListMissingFileIsEmpty(t *testing.T) {
	got, _, err := list(tempStore(t))
	if err != nil {
		t.Fatalf("List on a missing file: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no runs, got %d", len(got))
	}
}

// TestNewIDIsUnique: findings and runs are keyed by it.
func TestNewIDIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := NewID()
		if id == "" || seen[id] {
			t.Fatalf("NewID returned a duplicate or empty id: %q", id)
		}
		seen[id] = true
	}
}

// A run confined to a domain list records it; a record from before the field
// existed still loads, as a run on the open web.
func TestDomainsRoundTripBesideLegacyRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	legacy := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}`
	if err := os.WriteFile(path, []byte(legacy+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "new", ResearchResult: agent.ResearchResult{Question: "q1", Domains: []string{"go.dev"}}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 2 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Domains != nil || runs[0].Analysis == nil {
		t.Errorf("legacy record = %+v", runs[0])
	}
	if d := runs[1].Domains; len(d) != 1 || d[0] != "go.dev" {
		t.Errorf("domains = %v, want [go.dev]", d)
	}
}

// An instant record has no analysis or fact-check and says it is instant;
// it loads beside a checked record and the oldest schema, neither of which
// is instant.
func TestInstantRecordsLoadBesideOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	legacy := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}`
	if err := os.WriteFile(path, []byte(legacy+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	checked := agent.ResearchResult{Question: "q1", Analysis: &agent.Analysis{Answer: "a"}, FactCheck: &agent.FactCheckResult{}}
	instant := agent.ResearchResult{Question: "q2", Instant: true, Summary: &agent.Summary{Report: "r", Confidence: "unchecked"}}
	for _, r := range []agent.ResearchResult{checked, instant} {
		if err := st.Save(&ResearchResult{ID: NewID(), ResearchResult: r}); err != nil {
			t.Fatal(err)
		}
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	for _, r := range runs {
		if r.Instant != (r.Question == "q2") {
			t.Errorf("%s: instant = %v", r.Question, r.Instant)
		}
	}
	if r := runs[2]; r.Analysis != nil || r.FactCheck != nil || r.Summary == nil || r.Summary.Confidence != "unchecked" {
		t.Errorf("instant record = %+v", r)
	}
}

// list is every record Each hands over, as the history held them.
func list(s *Store) (results []ResearchResult, skipped int, err error) {
	skipped, err = s.Each(func(r ResearchResult) { results = append(results, r) })
	return results, skipped, err
}

// A record with computations and charts round-trips beside the string-
// analysis legacy schema and an object analysis from before computations.
func TestComputedRecordsLoadBesideOlderSchemas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"mid","question":"q1","analysis":{"answer":"b","claims":[{"id":"c1","claim":"x"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	a := &agent.Analysis{Answer: "c",
		Claims:       []agent.Claim{{ID: "c1", Text: "x", Value: "61,200", Unit: "containers"}, {ID: "c2", Text: "over 39 million", Value: "39", Unit: "million", Qualifier: "over"}},
		Computations: []agent.Computation{{ID: "m1", Op: "sum", Inputs: []string{"c1", "c1"}, Result: "122400", Valid: true}},
		Charts:       []agent.Chart{{ID: "g1", Title: "t", File: "chart-0123456789abcdef.svg", Points: []agent.ChartPoint{{Label: "Q1", Ref: "c1", Value: "61200"}}}}}
	if err := st.Save(&ResearchResult{ID: "new", ResearchResult: agent.ResearchResult{Question: "q2", Analysis: a}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Analysis == nil || runs[0].Analysis.Answer != "a" || runs[1].Analysis.Computations != nil {
		t.Errorf("older records = %+v, %+v", runs[0].Analysis, runs[1].Analysis)
	}
	got := runs[2].Analysis
	checkQualifierHistory(t, got.Claims[1], runs[1].Analysis.Claims[0])
	if got.Claims[0].Value != "61,200" || len(got.Computations) != 1 || !got.Computations[0].Valid ||
		got.Charts[0].File != "chart-0123456789abcdef.svg" || got.Charts[0].Points[0].Value != "61200" {
		t.Errorf("computed record = %+v", got)
	}
}

func checkQualifierHistory(t *testing.T, current, older agent.Claim) {
	t.Helper()
	if current.Qualifier != "over" || older.Qualifier != "" {
		t.Fatalf("numeric qualifiers lost or invented: current=%+v older=%+v", current, older)
	}
}

// Up in the start screen's empty box brings back the questions asked
// before: the newest first, each once, at most as many as asked for.
func TestQuestionsAreNewestFirstAndOnce(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "h.jsonl"))
	for i, q := range []string{"first?", "second?", "first?", " third? ", ""} {
		if err := s.Save(&ResearchResult{ID: fmt.Sprint(i), ResearchResult: agent.ResearchResult{Question: q}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Questions(10); !slices.Equal(got, []string{"third?", "first?", "second?"}) {
		t.Errorf("Questions = %q", got)
	}
	if got := s.Questions(2); !slices.Equal(got, []string{"third?", "first?"}) {
		t.Errorf("Questions(2) = %q", got)
	}
	if got := Open(filepath.Join(t.TempDir(), "none.jsonl")).Questions(5); len(got) != 0 {
		t.Errorf("no history: %q", got)
	}
}

// New runs record their .json artifact path and depth tier; legacy records
// (both string-analysis and earlier structured records) still decode cleanly
// without them, and empty fields stay omitted from the JSONL line.
func TestJSONPathAndDepthRoundTripBesideLegacyRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"mid","question":"q1","analysis":{"answer":"b"}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	jsonPath := filepath.Join(t.TempDir(), "q2-deadbeef.json")
	for _, r := range []ResearchResult{
		{ID: "new", JSONPath: jsonPath, Depth: "deep", ResearchResult: agent.ResearchResult{Question: "q2", Model: "openai/gpt-4o"}},
		{ID: "bare", ResearchResult: agent.ResearchResult{Question: "q3"}},
	} {
		if err := st.Save(&r); err != nil {
			t.Fatal(err)
		}
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 4 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	assertLegacyAnalysis(t, runs[0], "a")
	assertLegacyAnalysis(t, runs[1], "b")
	if runs[2].JSONPath != jsonPath || runs[2].Depth != "deep" || runs[2].Model != "openai/gpt-4o" {
		t.Errorf("new record = %+v, want json_path=%q depth=deep", runs[2], jsonPath)
	}
	if runs[3].JSONPath != "" || runs[3].Depth != "" {
		t.Errorf("bare record should keep empty json_path/depth: %+v", runs[3])
	}
	assertBareLineOmits(t, path, `"id":"bare"`, `"json_path"`, `"depth"`)
}

// assertBareLineOmits finds the saved JSONL line holding marker and fails
// if any of keys appears in it: decoding alone cannot tell an omitted key
// from an empty one.
func assertBareLineOmits(t *testing.T, path, marker string, keys ...string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, marker) {
			continue
		}
		for _, k := range keys {
			if strings.Contains(line, k) {
				t.Errorf("saved line should omit %s: %s", k, line)
			}
		}
		return
	}
	t.Fatalf("no saved line holds %s", marker)
}

func assertLegacyAnalysis(t *testing.T, r ResearchResult, wantAnswer string) {
	t.Helper()
	if r.Analysis == nil || r.Analysis.Answer != wantAnswer || r.JSONPath != "" || r.Depth != "" {
		t.Errorf("legacy record = %+v, want answer=%q and empty json_path/depth", r, wantAnswer)
	}
}
