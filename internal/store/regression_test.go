package store

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func TestLegacyHistoryStillLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	legacy := `{"id":"old-run","question":"old question","analysis":"old answer","gaps":["old gap"],"confidence":"low","findings":[{"id":"old-finding","title":"old source","url":"https://example.com"}]}`
	if err := os.WriteFile(path, []byte(legacy+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runs, _, err := list(Open(path))
	if err != nil || len(runs) != 1 {
		t.Fatalf("old history unreadable: %+v, %v", runs, err)
	}
	raw, err := json.Marshal(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	var result agent.ResearchResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("legacy record not migrated to result schema: %v", err)
	}
	if result.Analysis == nil || result.Analysis.Answer != "old answer" || len(result.Analysis.Gaps) != 1 || result.Summary == nil || result.Summary.Confidence != "low" {
		t.Fatalf("legacy fields lost: %s", raw)
	}
	if len(result.Findings) != 1 || result.Findings[0].Status != "" || result.FactCheck != nil {
		t.Fatalf("invented verification for legacy result: %s", raw)
	}
}

// A run killed part-way through Save leaves a torn last line. That record can
// never be parsed again, and List used to drop it without a word, so the
// history under-reported with nothing to explain the missing run.
func TestListReportsUnreadableRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	good := `{"id":"complete","question":"answered"}`
	torn := `{"id":"killed-mid-write","question":"half a rec`
	if err := os.WriteFile(path, []byte(good+"\n"+torn), 0600); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(Open(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != "complete" {
		t.Fatalf("readable record lost: %+v", runs)
	}
	if skipped != 1 {
		t.Errorf("skipped = %d, want 1: a torn record must be reported, not swallowed", skipped)
	}
}

// Blank padding between records is not corruption — an empty trailing line is
// what every write leaves behind — so it must not be counted as skipped.
func TestListDoesNotCountBlankLinesAsCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := os.WriteFile(path, []byte(`{"id":"a"}`+"\n\n"+`{"id":"b"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(Open(path))
	if err != nil || len(runs) != 2 || skipped != 0 {
		t.Fatalf("runs=%d skipped=%d err=%v, want 2/0/nil", len(runs), skipped, err)
	}
}

// Every run appended the full text of every source it read to one JSONL file
// that `list` reads back in its entirety, so the history grew without bound
// and the index that prints two lines per run paid for all of it. The full
// text stays in that run's artifacts under reports/.
func TestHistoryBoundsStoredSourceText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	long := strings.Repeat("é", maxStoredContentChars)
	result := &ResearchResult{ID: "1", ResearchResult: agent.ResearchResult{
		Question: "q",
		Findings: []agent.Finding{{Title: "T", URL: "https://a.example", Content: long,
			Links: []agent.PageLink{{URL: "https://a.example/next"}}}},
	}}
	if err := Open(path).Save(result); err != nil {
		t.Fatal(err)
	}
	// The caller still holds the full text: it has a report to write.
	if result.Findings[0].Content != long {
		t.Error("Save truncated the caller's own findings")
	}
	if len(result.Findings[0].Links) != 1 {
		t.Error("Save dropped the caller's own links")
	}
	runs, skipped, err := list(Open(path))
	if err != nil || skipped != 0 || len(runs) != 1 {
		t.Fatalf("list: %v runs, %d skipped, %v", len(runs), skipped, err)
	}
	if len(runs[0].Findings[0].Links) != 0 {
		t.Error("the history kept a page's links")
	}
	stored := runs[0].Findings[0].Content
	if len(stored) > maxStoredContentChars+len(" …[truncated]") {
		t.Errorf("stored content is %d bytes, want it bounded", len(stored))
	}
	if !strings.HasSuffix(stored, "…[truncated]") {
		t.Error("a truncated source does not say it was truncated")
	}
	if !utf8.ValidString(stored) {
		t.Error("truncation split a UTF-8 rune")
	}
}

// Content that fits is stored whole, and a torn final line is still counted
// rather than ending the read.
func TestHistoryKeepsShortSourcesAndCountsTornRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "1", ResearchResult: agent.ResearchResult{
		Question: "q", Findings: []agent.Finding{{Title: "T", Content: "short"}},
	}}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// A run killed mid-write leaves a final line with no newline at all.
	if _, err := f.WriteString(`{"id":"2","question":`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || skipped != 1 {
		t.Fatalf("got %d runs and %d skipped, want 1 and 1", len(runs), skipped)
	}
	if runs[0].Findings[0].Content != "short" {
		t.Errorf("short content was altered: %q", runs[0].Findings[0].Content)
	}
}

// The model, provider, harness and incomplete-run error are new optional fields: a new
// record keeps them, and records written before them still load.
func TestModelAndErrorFieldsRoundTripBesideLegacyRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	legacy := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}`
	if err := os.WriteFile(path, []byte(legacy+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "new", ResearchResult: agent.ResearchResult{
		Question: "q1", Model: "openrouter/free", Provider: "openrouter.ai", Harness: "Pi", Error: "report writing failed: 500",
	}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 2 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Analysis == nil || runs[0].Analysis.Answer != "a" || runs[0].Model != "" || runs[0].Harness != "" {
		t.Errorf("legacy record = %+v", runs[0])
	}
	if r := runs[1]; r.Model != "openrouter/free" || r.Provider != "openrouter.ai" || r.Harness != "Pi" || r.Error == "" {
		t.Errorf("new record lost fields: %+v", r)
	}
}

// The clarifying answers are kept with a run's history record, and a record
// from before they existed, legacy or not, still loads without them.
func TestClarificationsRoundTripBesideOlderRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"mid","question":"q1","analysis":{"answer":"b"}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	cs := []agent.Clarification{{Question: "Which market?", Answer: "the US"}}
	if err := st.Save(&ResearchResult{ID: "new", ResearchResult: agent.ResearchResult{Question: "q2", Clarifications: cs}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Clarifications != nil || runs[1].Clarifications != nil || runs[0].Analysis == nil {
		t.Errorf("older records = %+v, %+v", runs[0], runs[1])
	}
	if got := runs[2].Clarifications; len(got) != 1 || got[0] != cs[0] {
		t.Errorf("clarifications = %v, want %v", got, cs)
	}
}

// Save appended straight after a torn final line, so the next run was glued
// to it and both were one unreadable line: the new run was lost as well.
func TestSaveAfterATornTailKeepsTheNewRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := os.WriteFile(path, []byte(`{"id":"1","question":"torn`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "2", ResearchResult: agent.ResearchResult{Question: "kept"}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != "2" || skipped != 1 {
		t.Fatalf("got %+v and %d skipped, want run 2 and 1 skipped", runs, skipped)
	}
}

// null and {} parse without error into a blank record: list showed them as
// runs and the unreadable count stayed at zero, hiding the corruption.
func TestBlankHistoryLinesCountAsUnreadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := os.WriteFile(path, []byte("null\n{}\n"+`{"id":"a","question":"q"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(Open(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || skipped != 2 {
		t.Fatalf("got %d runs and %d skipped, want 1 and 2", len(runs), skipped)
	}
}

// Listing the history kept every run whole, its findings and report, to
// print six fields of each. Each hands the records over one at a time, in
// order, both schemas read, the unreadable counted.
func TestEachStreamsBothSchemas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	legacy := `{"id":"old-run","question":"old question","analysis":"old answer","confidence":"low","findings":[{"title":"s","url":"https://example.com"}]}`
	current := `{"id":"new-run","question":"new question","findings":[],"summary":{"confidence":"high"}}`
	if err := os.WriteFile(path, []byte(legacy+"\nnot json\n"+current+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var questions []string
	skipped, err := Open(path).Each(func(r ResearchResult) { questions = append(questions, r.Question) })
	if err != nil || skipped != 1 || strings.Join(questions, "|") != "old question|new question" {
		t.Errorf("Each = %q, skipped %d, %v; want both runs in order and one skipped", questions, skipped, err)
	}
}

// A record from before headlines, legacy or structured, loads with no
// title; a titled one keeps it.
func TestTitleRoundTripsBesideOlderRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"legacy","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"structured","question":"q1","analysis":{"answer":"b"}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "titled", ResearchResult: agent.ResearchResult{Question: "q2", Title: "Headline"}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Title != "" || runs[1].Title != "" || runs[2].Title != "Headline" {
		t.Errorf("titles = %q, %q, %q", runs[0].Title, runs[1].Title, runs[2].Title)
	}
}

// What each stage of a run took is kept with its history record, and the
// records from before it, in either schema, still load without it.
func TestStagesRoundTripBesideOlderRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"old","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"mid","question":"q1","analysis":{"answer":"b"}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	stages := []agent.StageStats{fullStage()}
	if err := st.Save(&ResearchResult{ID: "new", ResearchResult: agent.ResearchResult{Question: "q2", Stages: stages}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].Stages != nil || runs[1].Stages != nil || runs[0].Analysis == nil || runs[1].Analysis == nil {
		t.Errorf("older records = %+v, %+v", runs[0], runs[1])
	}
	if got := runs[2].Stages; !reflect.DeepEqual(got, stages) {
		t.Errorf("stages = %+v, want %+v", got, stages)
	}
}

// fullStage has every field set and none at its zero value: a field lost on
// the way to the file only shows when it was not zero to begin with.
func fullStage() agent.StageStats {
	reasoning, cached := int64(900), int64(12000)
	return agent.StageStats{Name: "Fact-Check", WallMS: 5200, ModelCalls: 8, Attempts: 10, Retries: 2, RateLimited: 2,
		QueuedMS: 2100, CallMS: 31000, InputTokens: 41000, OutputTokens: 6200, ReasoningTokens: &reasoning,
		CachedTokens: &cached, WastedTokens: 3100, Searches: 4, SearchRateLimited: 1, SearchQueuedMS: 800,
		LimitMin: 2, LimitMax: 8}
}

// A run's cost is kept in the history, and a record from before it was
// kept, or of a model with no price, loads with none.
func TestHistoryKeepsTheCost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	s := Open(path)
	if err := s.Save(&ResearchResult{ID: "priced", ResearchResult: agent.ResearchResult{Question: "q", Tokens: 10, CostUSD: 0.42}}); err != nil {
		t.Fatal(err)
	}
	old := `{"id":"old","question":"q","tokens":10}`
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(old + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	runs, _, err := list(Open(path))
	if err != nil || len(runs) != 2 {
		t.Fatalf("history: %+v, %v", runs, err)
	}
	if runs[0].CostUSD != 0.42 || runs[1].CostUSD != 0 {
		t.Errorf("costs = %v and %v, want 0.42 and none", runs[0].CostUSD, runs[1].CostUSD)
	}
	raw, _ := json.Marshal(runs[1])
	if strings.Contains(string(raw), "cost_usd") {
		t.Errorf("a record with no cost was written with one: %s", raw)
	}
}

// A run's PDF page count, page target and cut-off report are kept with its
// history record, and records from before them, in either schema, load
// without them.
func TestPageCountRoundTripsBesideOlderRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	older := `{"id":"legacy","question":"q0","analysis":"a","confidence":"low"}` + "\n" +
		`{"id":"structured","question":"q1","analysis":{"answer":"b"},"summary":{"report":"r","executive_summary":"e","confidence":"high"}}` + "\n"
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Open(path)
	if err := st.Save(&ResearchResult{ID: "paged", ResearchResult: agent.ResearchResult{Question: "q2", PDFPages: 9,
		Summary: &agent.Summary{Report: "r", PagesAsked: 10, CutOff: true}}}); err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := list(st)
	if err != nil || skipped != 0 || len(runs) != 3 {
		t.Fatalf("runs=%d skipped=%d err=%v", len(runs), skipped, err)
	}
	if runs[0].PDFPages != 0 || runs[1].PDFPages != 0 || runs[1].Summary.CutOff || runs[1].Summary.PagesAsked != 0 {
		t.Errorf("older records: %+v, %+v", runs[0].ResearchResult, runs[1].ResearchResult)
	}
	if s := runs[2].Summary; runs[2].PDFPages != 9 || s == nil || s.PagesAsked != 10 || !s.CutOff {
		t.Errorf("new record: pages %d, summary %+v", runs[2].PDFPages, s)
	}
}
