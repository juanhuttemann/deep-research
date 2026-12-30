package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// sidecar is a finished run's .json as ui writes it, on an invented subject.
func sidecar() ui.Meta {
	return ui.Meta{
		Version: "1", Question: "How do glaciers carve fjords?", Title: "Glacial fjords",
		Timestamp: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC), Report: "Glaciers carve fjords. https://ice.example/fjord",
		Citations: []ui.MetaCitation{
			{URL: "https://ice.example/fjord", Title: "Fjord formation", Status: "ok", Cited: true, Query: "fjord glacier erosion", Reader: "direct/1"},
			{URL: "https://snow.example/x", Title: "Snow notes", Status: "degraded"},
		},
		Pages: map[string]string{
			"https://ice.example/fjord": "A fjord forms where a glacier erodes a valley below sea level.",
			"https://snow.example/x":    "glacier erodes snippet",
		},
		FactCheck: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "supported",
			Evidence: []agent.Evidence{{Source: "#1", Quote: "a glacier erodes a valley"}}}}},
		Analysis: &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "Glaciers carve fjords", Status: "supported"}}},
		Passages: []ui.MetaPassage{{Verdict: 0, Page: "https://ice.example/fjord", Quote: "a glacier erodes a valley", Located: true}},
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func rejectReason(err error) string {
	var r *kb.Reject
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

func TestDecodeRunEligibility(t *testing.T) {
	good, _ := json.Marshal(sidecar())
	errored := sidecar()
	errored.Error = "the summary call failed"
	erroredJSON, _ := json.Marshal(errored)
	for _, c := range []struct {
		name, data, want string
	}{
		{"invalid", `{"question":`, kb.SkipInvalidJSON},
		{"null", `null`, kb.SkipNotARun},
		{"array", `[1]`, kb.SkipNotARun},
		{"unrelated object", `{"sub_topics":[]}`, kb.SkipNotARun},
		{"blank report", `{"question":"q","report":"  ","citations":[]}`, kb.SkipNotARun},
		{"no citations key", `{"question":"q","report":"r"}`, kb.SkipUnsupported},
		{"future version", `{"version":"2","question":"q","report":"r","citations":[]}`, kb.SkipUnsupported},
		{"malformed timestamp", `{"question":"q","report":"r","citations":[],"timestamp":"yesterday"}`, kb.SkipUnsupported},
		{"mistyped field", `{"question":"q","report":"r","citations":"none"}`, kb.SkipUnsupported},
		{"errored", string(erroredJSON), kb.SkipErroredRun},
		{"good", string(good), ""},
		{"null citations", `{"question":"q","report":"r","citations":null}`, ""},
	} {
		_, err := decodeRun([]byte(c.data))
		if got := rejectReason(err); got != c.want || (c.want == "" && err != nil) {
			t.Errorf("%s: %v (reason %q), want %q", c.name, err, got, c.want)
		}
	}
}

func TestDecodeRunKeepsLegacyFieldsUnknown(t *testing.T) {
	rec, err := decodeRun([]byte(`{"question":"q","report":"r","citations":[{"url":"https://a.example/","status":"ok"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !rec.RunDate.IsZero() || rec.Citations[0].Cited != nil || rec.HasPassages {
		t.Fatalf("legacy record: date %v cited %v passages %v, want unknown", rec.RunDate, rec.Citations[0].Cited, rec.HasPassages)
	}
	rec, err = decodeRun(mustJSON(t, sidecar()))
	if err != nil {
		t.Fatal(err)
	}
	if c := rec.Citations[0]; c.Cited == nil || !*c.Cited || !rec.HasPassages || !rec.FactChecked {
		t.Fatalf("current record: %+v", rec)
	}
}

func TestDecodeRunTreatsNullsAsUnknown(t *testing.T) {
	rec, err := decodeRun([]byte(`{"question":"q","report":"r","citations":[{"url":"https://a.example/","cited":null}],
		"passages":[{"page":"https://a.example/","quote":"x","verdict":null}],"fact_check":{"verdicts":[{"id":"c1","status":"supported"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Citations[0].Cited != nil {
		t.Errorf("cited: null decoded as %v, want unknown", *rec.Citations[0].Cited)
	}
	if rec.Passages[0].Verdict != -1 {
		t.Errorf("a passage naming no verdict points at verdict %d", rec.Passages[0].Verdict)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// kbRun runs drsh kb with args against a config loader that
// fails the test: the knowledge base must work without one.
func kbRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	// The search index goes in the user's cache folder: never the real one.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	cmd := New(func() (Deps, error) { t.Fatal("kb loaded the config"); return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"kb"}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestKBSearchRun(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "ice")
	file := filepath.Join(folder, "ice.json")
	writeJSON(t, file, sidecar())
	writeJSON(t, filepath.Join(root, "other.json"), sidecar())
	out, _, err := kbRun(t, "search", "--reports", root, "--run", folder, "--json")
	var res kb.SearchResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Results) != 2 || res.Query != "" {
		t.Fatalf("listing: %v %s", err, out)
	}
	for _, g := range res.Results {
		if g.Best.Run.Path != "ice/ice.json" || g.Best.ID == nil || g.Best.ShortID == nil || g.CapturesTotal != 1 {
			t.Fatalf("unexpected capture: %+v", g)
		}
	}
	hit := res.Results[0].Best
	for _, id := range []string{*hit.ID, *hit.ShortID} {
		if _, _, err := kbRun(t, "show", "--reports", root, id); err != nil {
			t.Fatal(err)
		}
	}
	testKBSearchRunFilters(t, root, file, *hit.ID)
}

func testKBSearchRunFilters(t *testing.T, root, file, id string) {
	t.Helper()
	for _, flags := range [][]string{{"--cited"}, {"--full-text"}, {"--domains", "ice.example"}, {"--limit", "1"}, {"fjord"}} {
		args := append([]string{"search", "--reports", root, "--run", file, "--full-ids"}, flags...)
		out, _, err := kbRun(t, args...)
		if err != nil || !strings.Contains(out, id) || strings.Contains(out, "Snow notes") || strings.Contains(out, "partial match") {
			t.Errorf("%v: %v %s", flags, err, out)
		}
	}
}

func TestKBSearchRunRejectsBeforeIndexing(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.json")
	writeJSON(t, outside, sidecar())
	writeJSON(t, filepath.Join(root, "bad.json"), map[string]string{"question": "unfinished"})
	writeJSON(t, filepath.Join(root, "run.partial.json"), sidecar())
	cache := t.TempDir()
	for _, path := range []string{"", outside, filepath.Join(root, "bad.json"), filepath.Join(root, "run.partial.json"), filepath.Join(root, "missing.json")} {
		out, _, err := kbRunWithCache(t, cache, "search", "--reports", root, "--run", path, "--json", "fjord")
		if err == nil || !strings.Contains(err.Error(), "--run") || out != "" {
			t.Errorf("%q: %v %s", path, err, out)
		}
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
		t.Fatalf("cache touched: %v %v", entries, err)
	}
}

// putKBRun saves m under root, last modified the given hours into a fixed day.
func putKBRun(t *testing.T, root, name string, hour int, m any) string {
	t.Helper()
	path := filepath.Join(root, name)
	writeJSON(t, path, m)
	at := time.Date(2026, 3, 2, hour, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestKBSearchLatest(t *testing.T) {
	t.Chdir(t.TempDir())
	root := "reports"
	putKBRun(t, root, "old.json", 1, sidecar())
	newest := putKBRun(t, root, "ice/ice.json", 2, sidecar())
	// Newer files the search cannot read: a report reshaped from a finished
	// run, a failed run, a checkpoint and a truncated run.
	reshaped, failed := sidecar(), sidecar()
	reshaped.ReshapedFrom = &ui.ReshapeSource{Run: "ice"}
	failed.Error = "the report call failed"
	putKBRun(t, root, "ice-2/ice-2.json", 3, reshaped)
	putKBRun(t, root, "failed.json", 4, failed)
	putFile(t, root, "cut.partial.json", `{"version":1,"question":"Cut short?","plan":[{"name":"topic"}]}`)
	putFile(t, root, "broken.json", `{"question":"Broken?","timestamp":"2026-01-02T03:04:05Z",`)
	for _, flags := range [][]string{
		nil, {"--json"}, {"--reports", root}, {"--limit", "1"}, {"--cited", "--full-ids"}, {"--full-text"},
		{"--domains", "snow.example"}, {"fjord"}, {"fjord", "--json"}, {"nothing"},
	} {
		want, _, err := kbRun(t, append([]string{"search", "--run", newest}, flags...)...)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := kbRun(t, append([]string{"search", "--latest"}, flags...)...)
		if err != nil || got != want || !strings.Contains(filepath.ToSlash(got), "ice/ice.json") {
			t.Errorf("%v: %v\n%s\nwant\n%s", flags, err, got, want)
		}
	}
}

func TestKBSearchLatestWithNothingToSearch(t *testing.T) {
	unusable := t.TempDir()
	reshaped := sidecar()
	reshaped.ReshapedFrom = &ui.ReshapeSource{Run: "ice"}
	writeJSON(t, filepath.Join(unusable, "ice-2.json"), reshaped)
	putFile(t, unusable, "cut.partial.json", `{"version":1,"question":"Cut short?","plan":[{"name":"topic"}]}`)
	empty := t.TempDir()
	for _, root := range []string{empty, filepath.Join(empty, "missing"), unusable} {
		out, _, err := kbRun(t, "search", "--latest", "--json", "--reports", root)
		if err == nil || !strings.Contains(err.Error(), "no finished runs to search in") || out != "" {
			t.Errorf("%s: %v %q", root, err, out)
		}
	}
}

func TestKBSearchTextPartialCoverage(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "run.json"), sidecar())
	out, _, err := kbRun(t, "search", "glacier", "erodes", "valley", "--reports", root)
	if err != nil {
		t.Fatal(err)
	}
	full, partial, found := strings.Cut(out, "\n2. Snow notes\n")
	if !found || !strings.Contains(full, "1. Fjord formation") || strings.Contains(full, "partial match") ||
		!strings.Contains(partial, "\n   partial match · 67% of query terms · missing: valley\n") {
		t.Fatalf("search text: %s", out)
	}
}

func TestKBSearchAndShowJSON(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "run-1", "How-do-glaciers.json"), sidecar())
	out, _, err := kbRun(t, "search", "glacier", "valley", "--reports", root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	// The snippet says only one of the two words.
	if res.KB != kb.Version || len(res.Results) != 1 || res.Error != nil {
		t.Fatalf("search = %+v", res)
	}
	best := res.Results[0].Best
	if *best.URL != "https://ice.example/fjord" || best.Excerpt == nil || !best.Match.Page {
		t.Fatalf("best = %+v", best)
	}
	out, _, err = kbRun(t, "show", *best.ID, "--reports", root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var shown kb.ShowResult
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	c := shown.Capture
	if c == nil || len(c.Passages) != 1 || c.Passages[0].Claim == nil || c.Passages[0].Verdict.Status != "supported" {
		t.Fatalf("show = %+v", shown)
	}
}

func TestKBErrorsKeepStdoutParseable(t *testing.T) {
	out, _, err := kbRun(t, "show", "nonsense", "--reports", t.TempDir(), "--json")
	if err == nil {
		t.Fatal("an invalid ID succeeded")
	}
	var shown kb.ShowResult
	if json.Unmarshal([]byte(out), &shown) != nil || shown.Error == nil || shown.Error.Code != kb.CodeInvalidID {
		t.Fatalf("stdout = %q", out)
	}
}

// A usage error prints nothing on stdout: an empty stdout is how the Pi
// extension tells it from the knowledge base's answer.
func TestKBUsageErrorsPrintNoJSON(t *testing.T) {
	for _, args := range [][]string{
		{"search", "?!", "--json"},
		{"search", strings.Repeat("granite ", 200), "--json"},
		{"search", "x", "--limit", "0", "--json"},
		{"search", "x", "--domains", "localhost", "--json"},
		{"search", "x", "--domains", "ice.example,192.168.0.1", "--json"},
		{"search", "x", "--domains", "", "--json"},
		{"search", "x", "--domains", ",", "--json"},
		{"search", "--json"},
		{"search", "--latest=false", "--json"},
		{"search", "--latest", "--run", "ice.json", "--json"},
		{"search", "fjord", "--latest", "--run", "", "--json"},
		{"search", "--latest", "?!", "--json"},
		{"check", "--json"},
		{"check", "  ", "--json"},
		{"check", "x", "--limit", "101", "--json"},
	} {
		out, _, err := kbRun(t, append(args, "--reports", t.TempDir())...)
		if err == nil || strings.TrimSpace(out) != "" {
			t.Errorf("%v: err %v stdout %q, want an error and no stdout", args, err, out)
		}
	}
}

func TestKBTextShowsSnippetKind(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "a.json"), sidecar())
	out, _, err := kbRun(t, "search", "glacier snippet", "--reports", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "search snippet only") || !strings.Contains(out, "How do glaciers carve fjords?") {
		t.Fatalf("text output:\n%s", out)
	}
}

// The Pi extension reads drsh kb's JSON, and its tests read these
// fixtures as that output. Generated here from a known run, so a change to
// the output's fields fails until the fixtures, and the extension, follow.
// UPDATE_PI_FIXTURES=1 rewrites them.
func TestKBPiFixturesMatchTheOutput(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "run-1", "How-do-glaciers.json"), sidecar())
	search, _, err := kbRun(t, "search", "glacier", "valley", "erodes", "--reports", root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(search), &res); err != nil {
		t.Fatal(err)
	}
	show, _, err := kbRun(t, "show", *res.Results[0].Best.ID, "--reports", root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	check, _, err := kbRun(t, "check", "--reports", root, "--json", "--", sidecar().Question)
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := kbRun(t, "list", "--reports", root, "--json", "--limit=20")
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(root)
	for name, out := range map[string]string{"kb-search.json": search, "kb-show.json": show, "kb-check.json": check, "kb-list.json": list} {
		got := strings.ReplaceAll(out, string(quoted), `"REPORTS"`)
		path := filepath.Join("..", "..", "integrations", "pi", "test", "fixtures", name)
		if os.Getenv("UPDATE_PI_FIXTURES") == "1" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (UPDATE_PI_FIXTURES=1 writes it)", err)
		}
		if got != string(want) {
			t.Errorf("%s differs from drsh kb's output: update the extension, then rerun with UPDATE_PI_FIXTURES=1\n%s", name, got)
		}
	}
}

// checkRoot is a reports directory holding the question's runs as the
// CLI, the skill and Pi save them, and files a check must pass over.
func checkRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	q := sidecar().Question
	at := func(m ui.Meta, d int) ui.Meta { m.Timestamp = time.Date(2026, 3, d, 10, 0, 0, 0, time.UTC); return m }
	writeJSON(t, filepath.Join(root, "a.json"), at(sidecar(), 1))
	again := at(sidecar(), 5)
	again.Question = "  how do GLACIERS\tcarve fjords? "
	writeJSON(t, filepath.Join(root, "pi-run", "b.json"), again)
	failed := at(sidecar(), 3)
	failed.Error = "the fact-check failed"
	writeJSON(t, filepath.Join(root, "d.json"), failed)
	undated := sidecar()
	undated.Timestamp = time.Time{}
	writeJSON(t, filepath.Join(root, "g.json"), undated)
	// Not the same question: one word, and the opposite.
	other := at(sidecar(), 9)
	other.Question = "How do glaciers not carve fjords?"
	writeJSON(t, filepath.Join(root, "c.json"), other)
	writeJSON(t, filepath.Join(root, "e.abc1.partial.json"), map[string]any{"version": 1, "question": q, "plan": []any{map[string]any{"title": "x"}}})
	// Never runs of their own: a replay, a trace.
	writeJSON(t, filepath.Join(root, "replay", "r.json"), at(sidecar(), 20))
	writeJSON(t, filepath.Join(root, "a.trace.json"), map[string]any{"question": q, "plan": []any{"x"}})
	return root
}

// A question asked again was researched afresh with no word of the runs
// already saved. kb check lists them: the same question once case and
// spacing are set aside, newest first and the undated last, finished,
// failed and stopped ones each said so.
func TestKBCheckListsTheSameQuestionsRuns(t *testing.T) {
	root := checkRoot(t)
	out, _, err := kbRun(t, "check", "--reports", root, "--json", "--", sidecar().Question)
	if err != nil {
		t.Fatalf("check: %v\n%s", err, out)
	}
	var res kb.CheckResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range res.Runs {
		got = append(got, r.Path+" "+r.State)
	}
	want := []string{"e.abc1.partial.json stopped", "pi-run/b.json complete", "d.json failed", "a.json complete", "g.json complete"}
	if !slices.Equal(got, want) || res.Total != 5 || res.Error != nil {
		t.Errorf("runs %q total %d error %v, want %q", got, res.Total, res.Error, want)
	}
}

func TestKBCheckTextModel(t *testing.T) {
	root := t.TempDir()
	run := sidecar()
	writeJSON(t, filepath.Join(root, "old.json"), run)
	run.Model, run.Depth, run.Confidence = "vendor/Atlas-2", "deep", "high"
	writeJSON(t, filepath.Join(root, "new.json"), run)
	out, _, err := kbRun(t, "check", "--reports", root, "--", run.Question)
	if err != nil || !strings.Contains(out, "new.json  (deep · vendor/Atlas-2 · high confidence)\n") ||
		!strings.Contains(out, "old.json\n") {
		t.Fatalf("check text = %q (%v)", out, err)
	}
}

// --limit cuts the runs listed, not total; no match, and no reports
// directory, are no runs, said as such.
func TestKBCheckLimitAndNoMatch(t *testing.T) {
	root := checkRoot(t)
	var res kb.CheckResult
	out, _, err := kbRun(t, "check", "--reports", root, "--json", "--limit", "2", "--", sidecar().Question)
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || len(res.Runs) != 2 || res.Total != 5 {
		t.Errorf("--limit 2: %d runs of %d (%v), want 2 of 5", len(res.Runs), res.Total, err)
	}
	out, _, err = kbRun(t, "check", "--reports", root, "Why is the sea salty?")
	if err != nil || !strings.Contains(out, "not researched before") {
		t.Errorf("no match: %q (%v)", out, err)
	}
	out, _, err = kbRun(t, "check", "--reports", filepath.Join(root, "missing"), "--json", "q")
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || res.Runs == nil || res.Total != 0 {
		t.Errorf("missing root: %q (%v), want no runs, listed as []", out, err)
	}
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// A check reads each file's head, not its pages: megabytes per run, read
// for nothing. A run as ui writes it is read up to its citations.
func TestKBCheckReadsOnlyTheHead(t *testing.T) {
	full := sidecar()
	full.Model = "vendor/Atlas-2"
	full.Pages = map[string]string{"https://ice.example/fjord": strings.Repeat("ice ", 1<<20)}
	// These two are saved with no analysis, which is no sign of a reordering.
	instant, failed := full, full
	instant.Instant, instant.Analysis = true, nil
	failed.Error, failed.Analysis = "the analysis failed", nil
	for name, m := range map[string]ui.Meta{"full": full, "instant": instant, "failed": failed} {
		r := &countingReader{r: bytes.NewReader(mustJSON(t, m))}
		h, err := readHead(r, false)
		state := kb.StateComplete
		if m.Error != "" {
			state = kb.StateFailed
		}
		if err != nil || h.Question != m.Question || h.Title != m.Title || h.State != state || !h.RunDate.Equal(m.Timestamp) {
			t.Errorf("%s: head = %+v (%v)", name, h, err)
		}
		if r.n > 64<<10 {
			t.Errorf("%s: read %d bytes of a %d-byte run, want its head only", name, r.n, len(mustJSON(t, m)))
		}
	}
	tr := replay.Trace{Version: 1, Question: "q", Mode: "standard", Plan: []agent.SubTopic{{Name: "a"}},
		Searches: []replay.Search{}, Pages: full.Pages}
	r := &countingReader{r: bytes.NewReader(mustJSON(t, tr))}
	if _, err := readHead(r, true); err != nil || r.n > 64<<10 {
		t.Errorf("checkpoint: read %d bytes (%v), want its head only", r.n, err)
	}
}

// moveLast is v's JSON with key written after every other one.
func moveLast(t *testing.T, v any, key string) []byte {
	t.Helper()
	var raw map[string]json.RawMessage
	data := mustJSON(t, v)
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	member := append(append(mustJSON(t, key), ':'), raw[key]...)
	at := bytes.Index(data, member)
	if raw[key] == nil || at < 0 {
		t.Fatalf("no %s in %s", key, data)
	}
	// With its comma: no key moved here is the last.
	rest := append(slices.Clone(data[:at]), data[at+len(member)+1:]...)
	return slices.Concat(rest[:len(rest)-1], []byte(","), member, []byte("}"))
}

// savedRuns is what kb list, or kb check with a question, lists of root.
func savedRuns(t *testing.T, root string, args ...string) []kb.Asked {
	t.Helper()
	var res struct{ Runs []kb.Asked }
	out, _, err := kbRun(t, append([]string{args[0], "--reports", root, "--json"}, args[1:]...)...)
	if err != nil || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("%q: %v\n%s", args, err, out)
	}
	return res.Runs
}

// rootWith is a reports directory holding data as its one run.
func rootWith(t *testing.T, data []byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// A run whose file had its model, or another key every run has, after its
// sources was listed without it, and a filter on it passed the run over:
// the keys before the sources came in the writer's order, so nothing after
// them was read.
func TestKBListReadsKeysMovedAfterTheSources(t *testing.T) {
	run := sidecar()
	run.Model, run.Depth, run.Confidence = "vendor/Atlas-2", "deep", "high"
	run.Analysis = &agent.Analysis{Conclusions: []agent.Recommendation{{Blocked: "not supported"}}}
	filters := [][]string{{"--model", "TLAS"}, {"--mode", "deep"}, {"--confidence", "high"}, {"--blocked"}, {"--since", "2026-02-01"}}
	plain := rootWith(t, mustJSON(t, run))
	wantList, wantCheck := savedRuns(t, plain, "list"), savedRuns(t, plain, "check", run.Question)
	if len(wantList) != 1 || len(wantCheck) != 1 || wantList[0].Model == nil || wantList[0].Blocked == nil || *wantList[0].Blocked != 1 {
		t.Fatalf("in the writer's order: list %+v, check %+v", wantList, wantCheck)
	}
	for _, key := range []string{"model", "depth", "confidence", "timestamp", "analysis"} {
		root := rootWith(t, moveLast(t, run, key))
		if got := savedRuns(t, root, "list"); !reflect.DeepEqual(got, wantList) {
			t.Errorf("%s last: list = %+v, want %+v", key, got, wantList)
		}
		if got := savedRuns(t, root, "check", run.Question); !reflect.DeepEqual(got, wantCheck) {
			t.Errorf("%s last: check = %+v, want %+v", key, got, wantCheck)
		}
		for _, f := range filters {
			if got := savedRuns(t, root, append([]string{"list"}, f...)...); len(got) != 1 {
				t.Errorf("%s last: %q lists %d runs, want 1", key, f, len(got))
			}
		}
	}
	// A short file by another program, its model after its sources.
	root := rootWith(t, []byte(`{"version":"1","question":"How do glaciers form?","report":"Snow compacts.","citations":[],"model":"vendor/Atlas-2"}`))
	if got := savedRuns(t, root, "list", "--model", "TLAS"); len(got) != 1 {
		t.Errorf("short file: --model lists %d runs, want 1", len(got))
	}
}

// A check holds a run to the shape search does, whatever order its keys
// come in: a file in another order is read to the end, so an error
// written after the sources still makes the run failed.
func TestKBCheckHeadShapes(t *testing.T) {
	for in, want := range map[string]string{
		`{"citations":[],"question":"q","report":"r","error":"x"}`:   kb.StateFailed,
		`{"citations":[],"question":"q","report":"r"}`:               kb.StateComplete,
		`{"citations":[],"question":"q","report":"r"`:                kb.SkipInvalidJSON,
		`{"version":"2","question":"q","report":"r","citations":[]}`: kb.SkipUnsupported,
		`{"question":"q","report":"r"}`:                              kb.SkipUnsupported,
		`{"question":"q","report":"","citations":[]}`:                kb.SkipNotARun,
		`{"name":"x","items":[1,2]}`:                                 kb.SkipNotARun,
		`{"question":1,"report":"r","citations":[]}`:                 kb.SkipUnsupported,
		// A field of the wrong type ahead of the question does not decide it.
		`{"timestamp":"x","question":"q","report":"r","citations":[]}`: kb.SkipUnsupported,
		`{"title":1,"question":"q"}`:                                   kb.SkipNotARun,
		`{"question":1}`:                                               kb.SkipNotARun,
		`[1]`:                                                          kb.SkipNotARun,
		`not json`:                                                     kb.SkipInvalidJSON,
		`{"question":`:                                                 kb.SkipInvalidJSON,
		// Cut short after its head: a check stops before what is missing
		// (a save is atomic, so only a hand edit leaves one).
		`{"version":"1","question":"q","timestamp":"2026-03-01T10:00:00Z","depth":"deep","model":"m","confidence":"high","tokens":1,"sources":1,"executive_summary":"s","report":"r","analysis":{},"citations":[]`: kb.StateComplete,
		// Without the keys every run has, it is read on, to where it breaks off.
		`{"question":"q","report":"r","citations":[]`: kb.SkipInvalidJSON,
	} {
		h, err := readHead(strings.NewReader(in), false)
		if got := cmpStr(rejectReason(err), h.State); got != want {
			t.Errorf("%s: %q (%v), want %q", in, got, err, want)
		}
	}
}

// A check counted every file it passed over as one that could not be read,
// so beside files that are not runs a new question was never just "not
// researched before". Only a file that may be a run counts.
func TestKBCheckCountsOnlyWhatMayBeARun(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("other.json", `{"name":"x"}`)
	write("run.abc.partial.json", `{}`)
	out, _, err := kbRun(t, "check", "--reports", root, "--", "new one?")
	if err != nil || !strings.Contains(out, "not researched before") {
		t.Errorf("beside files that are not runs: %q (%v)", out, err)
	}
	write("newer.json", `{"version":"2","question":"q","report":"r","citations":[]}`)
	out, _, err = kbRun(t, "check", "--reports", root, "--", "new one?")
	if err != nil || !strings.Contains(out, "but 1 file(s) could not be read") {
		t.Errorf("beside a run of another version: %q (%v)", out, err)
	}
	out, _, err = kbRun(t, "check", "--reports", root, "--json", "--", "new one?")
	var res kb.CheckResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || res.Unread != 1 || len(res.Skipped) != 3 {
		t.Errorf("--json: unread %d, skipped %v (%v)", res.Unread, res.Skipped, err)
	}
}

// A checkpoint is read as the recorder writes it: its "report" is the
// report's shape, an object, which read as a run's report string made
// every checkpoint with report settings not a run.
func TestKBCheckReadsARecordedCheckpoint(t *testing.T) {
	tr := replay.Trace{Version: 1, Question: "q", Title: "t", Plan: []agent.SubTopic{{Name: "a"}},
		Report: agent.ReportSpec{Format: "brief", Words: 300}, Searches: []replay.Search{}}
	h, err := readHead(bytes.NewReader(mustJSON(t, tr)), true)
	if err != nil || h.Question != "q" || h.Title != "t" {
		t.Errorf("checkpoint head = %+v (%v)", h, err)
	}
	h, err = readHead(strings.NewReader(`{"question":"q","plan":[{"name":"a"}],"searches":[],"title":"t"}`), true)
	if err != nil || h.Title != "t" {
		t.Errorf("title after the searches: head = %+v (%v)", h, err)
	}
	for in, want := range map[string]string{
		`{}`: kb.SkipNotARun, `{"question":"q","plan":[]}`: kb.SkipNotARun, `{"question":"q"}`: kb.SkipNotARun,
		`{"question":"q","plan":[42]}`: kb.SkipUnsupported,
	} {
		if _, err := readHead(strings.NewReader(in), true); rejectReason(err) != want {
			t.Errorf("%s: %v, want %s, not a checkpoint --resume reads", in, err, want)
		}
	}
}

func TestHelperSchemasIgnoredInDecodeAndHead(t *testing.T) {
	planFull := mustJSON(t, ui.Plan{
		Question:   "How do glaciers carve fjords?",
		Depth:      ui.DepthModes[1],
		MaxSources: 16,
		SubTopics:  []ui.SubTopic{{ID: "1", Name: "Erosion", Query: "glacier fjord erosion"}},
		Report:     ui.ReportSpec{Format: "brief", Words: 300},
	})
	planInstant := mustJSON(t, ui.InstantPlan("How do glaciers carve fjords?", ui.DepthModes[3], 2))
	clarifiedFull := mustJSON(t, ui.Clarified{
		Questions: []ui.Question{{ID: "q1", Text: "Which region?", Options: []string{"Norway", "Alaska"}}},
		Answers:   []ui.Clarification{{Question: "Which region?", Answer: "Norway"}},
		Cost:      &agent.StageStats{Name: "Clarify", ModelCalls: 1},
	})
	clarifiedEmpty := mustJSON(t, ui.Clarified{})
	settingsJSON := mustJSON(t, struct {
		Settings     []ui.Setting `json:"settings"`
		SearchSource string       `json:"search_source"`
	}{ui.Settings(ui.RunSettings{Mode: "standard"}), "searxng"})

	ignored := map[string]string{
		"full plan with report spec":  string(planFull),
		"instant plan":                string(planInstant),
		"minimal plan":                `{"question":"q?","sub_topics":[{"name":"a"}]}`,
		"empty sub_topics with depth": `{"question":"q?","depth":{"key":"standard","label":"Standard"},"sub_topics":[]}`,
		"clarified with cost":         string(clarifiedFull),
		"empty clarified":             string(clarifiedEmpty),
		"answers only":                `{"answers":[{"question":"Which coast?","answer":"West"}]}`,
		"empty answers":               `{"answers":[]}`,
		"instruction answer":          `{"answers":[{"answer":"focus on alpine valleys"}]}`,
		"drsh settings":               string(settingsJSON),
		"drsh settings with caps":     strings.TrimSuffix(string(settingsJSON), "}") + `,"max_tokens":40000,"max_cost_usd":0.5}`,
		"drsh settings as printed":    printedSettings(t),
	}
	for name, data := range ignored {
		if _, err := decodeRun([]byte(data)); !errors.Is(err, kb.ErrIgnored) {
			t.Errorf("decodeRun(%s) = %v, want kb.ErrIgnored", name, err)
		}
		if _, err := readHead(strings.NewReader(data), false); !errors.Is(err, kb.ErrIgnored) {
			t.Errorf("readHead(%s) = %v, want kb.ErrIgnored", name, err)
		}
	}

	notIgnored := map[string]string{
		"corrupt plan":               `{"question":"q?","sub_topics":[`,
		"ad-hoc options":             `{"mode":"standard"}`,
		"unrelated sub_topics":       `{"sub_topics":[]}`,
		"empty sub_topics no depth":  `{"question":"q?","sub_topics":[]}`,
		"string depth with plan key": `{"question":"q?","depth":"standard","sub_topics":[{"name":"a"}]}`,
		"string report with plan":    `{"question":"q?","report":"body","sub_topics":[{"name":"a"}]}`,
		"clarified extra key":        `{"questions":[],"other":1}`,
		"clarified unknown item key": `{"questions":[{"foo":"bar"}]}`,
		"cost only":                  `{"cost":{"name":"Clarify"}}`,
		"empty settings":             `{"settings":[],"search_source":"searxng"}`,
		"settings unknown key":       `{"settings":[{"foo":"bar"}],"search_source":"searxng"}`,
		"settings cap not a number":  strings.TrimSuffix(string(settingsJSON), "}") + `,"max_tokens":"many"}`,
		"settings null cap":          strings.TrimSuffix(string(settingsJSON), "}") + `,"max_cost_usd":null}`,
		"empty object":               `{}`,
	}
	for name, data := range notIgnored {
		if _, err := decodeRun([]byte(data)); err == nil || errors.Is(err, kb.ErrIgnored) {
			t.Errorf("decodeRun(%s) = %v, want rejection (not ignored)", name, err)
		}
		if _, err := readHead(strings.NewReader(data), false); err == nil || errors.Is(err, kb.ErrIgnored) {
			t.Errorf("readHead(%s) = %v, want rejection (not ignored)", name, err)
		}
	}
}

// printedSettings is what drsh settings prints now, whichever fields it has:
// saved among the runs, it is not a run that could not be read.
func printedSettings(t *testing.T) string {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"settings"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// kbRunWithCache runs drsh kb using the given cache root so consecutive calls
// exercise the same on-disk search index.
func kbRunWithCache(t *testing.T, cache string, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	cmd := New(func() (Deps, error) { t.Fatal("kb loaded the config"); return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"kb"}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func writeHelperFixtures(t *testing.T, root string) {
	t.Helper()
	writeJSON(t, filepath.Join(root, "run-1", "How-do-glaciers.json"), sidecar())
	writeJSON(t, filepath.Join(root, "plan.json"), ui.Plan{
		Question:  sidecar().Question,
		Depth:     ui.DepthModes[1],
		SubTopics: []ui.SubTopic{{ID: "1", Name: "Erosion"}},
	})
	writeJSON(t, filepath.Join(root, "plan2.json"), ui.Plan{
		Question:  sidecar().Question,
		Depth:     ui.DepthModes[2],
		SubTopics: []ui.SubTopic{{ID: "1", Name: "Erosion"}, {ID: "2", Name: "Moraines"}},
		Report:    ui.ReportSpec{Format: "brief", Words: 300},
	})
	writeJSON(t, filepath.Join(root, "run-1", "refine.json"), ui.Plan{
		Question:  sidecar().Question,
		Depth:     ui.DepthModes[1],
		SubTopics: []ui.SubTopic{{ID: "1", Name: "Fjords"}},
	})
	writeJSON(t, filepath.Join(root, "answers.json"), ui.Clarified{
		Answers: []ui.Clarification{{Question: "Which region?", Answer: "Norway"}},
	})
	writeJSON(t, filepath.Join(root, "questions-v2.json"), ui.Clarified{
		Questions: []ui.Question{{ID: "q1", Text: "Which region?", Options: []string{"Norway"}}},
	})
	writeJSON(t, filepath.Join(root, "my-settings.json"), struct {
		Settings     []ui.Setting `json:"settings"`
		SearchSource string       `json:"search_source"`
	}{ui.Settings(ui.RunSettings{Mode: "standard"}), "searxng"})
	writeJSON(t, filepath.Join(root, "settings-fallback.json"), struct {
		Settings       []ui.Setting `json:"settings"`
		SearchSource   string       `json:"search_source"`
		SearchFallback []string     `json:"search_fallback"`
	}{ui.Settings(ui.RunSettings{Mode: "standard"}), "public_searxng", []string{"degoog"}})
}

func skipMap(skips []kb.Skip) map[string]string {
	m := make(map[string]string, len(skips))
	for _, s := range skips {
		m[s.Path] = s.Reason
	}
	return m
}

func TestKBSearchIgnoresRenamedHelperFiles(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	writeHelperFixtures(t, root)

	// Cold and warm searches against the same index cache: zero skipped warnings.
	for _, pass := range []string{"cold", "warm"} {
		out, _, err := kbRunWithCache(t, cache, "search", "glacier", "valley", "--reports", root, "--json")
		var res kb.SearchResult
		if err != nil || json.Unmarshal([]byte(out), &res) != nil {
			t.Fatalf("%s search --json: %v\n%s", pass, err, out)
		}
		if len(res.Results) != 1 || len(res.Skipped) != 0 || res.Unread != 0 {
			t.Errorf("%s search --json: results=%d skipped=%+v unread=%d", pass, len(res.Results), res.Skipped, res.Unread)
		}
	}
	if out, _, err := kbRunWithCache(t, cache, "search", "glacier", "valley", "--reports", root); err != nil || strings.Contains(out, "skipped ") {
		t.Errorf("search text: err=%v out=%q", err, out)
	}
}

func TestKBCheckIgnoresRenamedHelperFiles(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	writeHelperFixtures(t, root)

	checkOut, _, err := kbRunWithCache(t, cache, "check", "--reports", root, "--json", "--", sidecar().Question)
	var cres kb.CheckResult
	if err != nil || json.Unmarshal([]byte(checkOut), &cres) != nil {
		t.Fatalf("check --json: %v\n%s", err, checkOut)
	}
	if cres.Total != 1 || len(cres.Skipped) != 0 || cres.Unread != 0 {
		t.Errorf("check --json: total=%d skipped=%+v unread=%d", cres.Total, cres.Skipped, cres.Unread)
	}
	if out, _, err := kbRunWithCache(t, cache, "check", "--reports", root, "--", sidecar().Question); err != nil || strings.Contains(out, "skipped ") {
		t.Errorf("check text: err=%v out=%q", err, out)
	}
}

func TestKBSearchAndCheckStillWarnOnCorruptAndUnrelatedJSON(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	writeHelperFixtures(t, root)
	if err := os.WriteFile(filepath.Join(root, "plan.json"), []byte(`{"question":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "options.json"), []byte(`{"mode":"standard"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := kbRunWithCache(t, cache, "search", "glacier", "valley", "--reports", root, "--json")
	var sres kb.SearchResult
	if err != nil || json.Unmarshal([]byte(out), &sres) != nil {
		t.Fatalf("search --json: %v\n%s", err, out)
	}
	got := skipMap(sres.Skipped)
	if len(got) != 2 || got["plan.json"] != kb.SkipInvalidJSON || got["options.json"] != kb.SkipNotARun || sres.Unread != 1 {
		t.Errorf("search skips = %+v (unread %d), want plan.json=invalid_json and options.json=not_a_run", sres.Skipped, sres.Unread)
	}
	checkOut, _, err := kbRunWithCache(t, cache, "check", "--reports", root, "--json", "--", sidecar().Question)
	var cres kb.CheckResult
	if err != nil || json.Unmarshal([]byte(checkOut), &cres) != nil {
		t.Fatalf("check --json: %v\n%s", err, checkOut)
	}
	got = skipMap(cres.Skipped)
	if len(got) != 2 || got["plan.json"] != kb.SkipInvalidJSON || got["options.json"] != kb.SkipNotARun || cres.Unread != 1 {
		t.Errorf("check skips = %+v (unread %d), want plan.json=invalid_json and options.json=not_a_run", cres.Skipped, cres.Unread)
	}
}

func setupTwoCaptureKB(t *testing.T) (root string, best kb.Hit, other kb.Other) {
	t.Helper()
	root = t.TempDir()
	m1 := sidecar()
	m2 := sidecar()
	m2.Timestamp = m1.Timestamp.Add(24 * time.Hour)
	writeJSON(t, filepath.Join(root, "run-1", "a.json"), m1)
	writeJSON(t, filepath.Join(root, "run-2", "b.json"), m2)

	jsonOut, _, err := kbRun(t, "search", "glacier", "valley", "--reports", root, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(jsonOut), &res); err != nil {
		t.Fatalf("search --json: %v\n%s", err, jsonOut)
	}
	if res.KB != 1 || len(res.Results) == 0 || len(res.Results[0].Others) != 1 {
		t.Fatalf("unexpected search result: %+v", res)
	}
	best, other = res.Results[0].Best, res.Results[0].Others[0]
	if best.ID == nil || best.ShortID == nil || len(*best.ShortID) != 12 || len(other.ShortID) != 12 {
		t.Fatalf("best=(%v, %v) other=(%q, %q)", best.ID, best.ShortID, other.ID, other.ShortID)
	}
	return root, best, other
}

func TestKBSearchTextPrintsShortIDsAndFullIDsFlag(t *testing.T) {
	root, best, other := setupTwoCaptureKB(t)

	textOut, _, err := kbRun(t, "search", "glacier", "valley", "--reports", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOut, "id: "+*best.ShortID) || !strings.Contains(textOut, other.ShortID) {
		t.Errorf("default text output missing short IDs:\n%s", textOut)
	}
	if strings.Contains(textOut, "a1.") {
		t.Errorf("default text output should not print full a1.* IDs:\n%s", textOut)
	}

	fullOut, _, err := kbRun(t, "search", "glacier", "valley", "--reports", root, "--full-ids")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fullOut, "id: "+*best.ID) || !strings.Contains(fullOut, other.ID) {
		t.Errorf("--full-ids output missing full IDs:\n%s", fullOut)
	}
}

func TestKBShowResolvesShortIDAndPrefix(t *testing.T) {
	root, best, _ := setupTwoCaptureKB(t)

	for _, arg := range []string{*best.ShortID, (*best.ShortID)[:8]} {
		showOut, _, err := kbRun(t, "show", arg, "--reports", root, "--json")
		if err != nil {
			t.Fatalf("show %q: %v", arg, err)
		}
		var shown kb.ShowResult
		if err := json.Unmarshal([]byte(showOut), &shown); err != nil || shown.Capture == nil {
			t.Fatalf("show %q JSON: %v\n%s", arg, err, showOut)
		}
		if shown.Capture.ID != *best.ID || shown.Capture.ShortID != *best.ShortID {
			t.Errorf("show %q = (%q, %q), want (%q, %q)", arg, shown.Capture.ID, shown.Capture.ShortID, *best.ID, *best.ShortID)
		}
	}

	missingOut, _, err := kbRun(t, "show", "00000000", "--reports", root, "--json")
	if err == nil {
		t.Fatal("unknown short ID succeeded")
	}
	var missing kb.ShowResult
	if json.Unmarshal([]byte(missingOut), &missing) != nil || missing.Error == nil || missing.Error.Code != kb.CodeNotFound {
		t.Fatalf("unknown short ID stdout = %q", missingOut)
	}
}

func TestKBCheckRelatedTextOutput(t *testing.T) {
	root := checkRoot(t)
	multi := sidecar()
	multi.Timestamp = time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	multi.Question = "Glacier carving\nof deep fjords"
	multi.Model = "vendor/Atlas-2"
	writeJSON(t, filepath.Join(root, "multi.json"), multi)

	textOut, _, err := kbRun(t, "check", "--reports", root, "--", "How do glaciers form fjords?")
	if err != nil {
		t.Fatalf("check paraphrase text: %v\n%s", err, textOut)
	}
	for _, want := range []string{
		"not researched before in " + root,
		"related past runs:\n",
		"2026-03-09  complete  c.json  How do glaciers not carve fjords?",
		"2026-03-03  failed    d.json  How do glaciers carve fjords?",
		"e.abc1.partial.json  How do glaciers carve fjords?",
		"2026-03-02  complete  multi.json  Glacier carving of deep fjords  (vendor/Atlas-2)",
	} {
		if !strings.Contains(textOut, want) {
			t.Errorf("text output missing %q:\n%s", want, textOut)
		}
	}

	// With unread files and no exact match, text still notes unread files AND prints related past runs.
	if err := os.WriteFile(filepath.Join(root, "newer.json"), []byte(`{"version":"2","question":"q","report":"r","citations":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	unreadOut, _, err := kbRun(t, "check", "--reports", root, "--", "How do glaciers form fjords?")
	if err != nil {
		t.Fatalf("check unread text: %v\n%s", err, unreadOut)
	}
	if !strings.Contains(unreadOut, "but 1 file(s) could not be read\nrelated past runs:\n") {
		t.Errorf("unread text output should include both unread warning and related runs:\n%s", unreadOut)
	}
}

func TestKBCheckRelatedWithExactMatchAndJSON(t *testing.T) {
	root := checkRoot(t)
	multi := sidecar()
	multi.Timestamp = time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	multi.Question = "Glacier carving of deep fjords"
	writeJSON(t, filepath.Join(root, "multi.json"), multi)

	// Exact match: text output stays uncluttered (no related section), while JSON still populates both runs and related.
	exactText, _, err := kbRun(t, "check", "--reports", root, "--", sidecar().Question)
	if err != nil {
		t.Fatalf("check exact text: %v\n%s", err, exactText)
	}
	if !strings.Contains(exactText, "researched before: 5 run(s)") || strings.Contains(exactText, "related past runs:") {
		t.Errorf("exact text output should not include related section:\n%s", exactText)
	}
	exactJSON, _, err := kbRun(t, "check", "--reports", root, "--json", "--", sidecar().Question)
	if err != nil {
		t.Fatalf("check exact json: %v\n%s", err, exactJSON)
	}
	var res kb.CheckResult
	if err := json.Unmarshal([]byte(exactJSON), &res); err != nil {
		t.Fatal(err)
	}
	if res.Total != 5 || len(res.Related) != 2 || res.Related[0].Path != "c.json" {
		t.Errorf("exact json: total=%d related=%+v", res.Total, res.Related)
	}

	// Non-match JSON still emits "related": [] (never null).
	noneJSON, _, err := kbRun(t, "check", "--reports", root, "--json", "--", "Why is the sea salty?")
	if err != nil {
		t.Fatalf("check non-match json: %v\n%s", err, noneJSON)
	}
	if !strings.Contains(noneJSON, `"related": []`) {
		t.Errorf("expected empty related array in JSON:\n%s", noneJSON)
	}
}

// kbURLs runs a search in both outputs and returns the JSON's URLs, checking
// that the text lists the same pages.
func kbURLs(t *testing.T, args ...string) []string {
	t.Helper()
	out, _, err := kbRun(t, append(args, "--json")...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	var res kb.SearchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: stdout is not JSON: %v\n%s", args, err, out)
	}
	urls, listed := []string{}, []string{}
	for _, g := range res.Results {
		urls = append(urls, *g.Best.URL)
	}
	text, _, err := kbRun(t, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "https://") {
			listed = append(listed, l)
		}
	}
	if !slices.Equal(urls, listed) {
		t.Errorf("%v: JSON lists %q, text %q", args, urls, listed)
	}
	return urls
}

func TestKBSearchFilters(t *testing.T) {
	const fjord, moraine, snow = "https://ice.example/fjord", "https://docs.ice.example/moraine", "https://snow.example/x"
	root := t.TempDir()
	m := sidecar()
	m.Citations = append(m.Citations, ui.MetaCitation{URL: moraine, Title: "Moraines", Status: "ok"})
	m.Pages[moraine] = "A glacier leaves a moraine."
	writeJSON(t, filepath.Join(root, "a.json"), m)
	for _, c := range []struct {
		flags []string
		want  []string
	}{
		{nil, []string{fjord, moraine, snow}},
		{[]string{"--domains", "ice.example"}, []string{fjord, moraine}},
		{[]string{"--domains", "https://www.docs.ice.example/any,snow.example"}, []string{moraine, snow}},
		{[]string{"--domains", "docs.ice.example", "--domains", "snow.example"}, []string{moraine, snow}},
		{[]string{"--cited"}, []string{fjord}},
		{[]string{"--full-text"}, []string{fjord, moraine}},
		{[]string{"--domains", "ice.example", "--cited", "--full-text"}, []string{fjord}},
		{[]string{"--domains", "snow.example", "--limit", "1"}, []string{snow}},
	} {
		got := kbURLs(t, append([]string{"search", "glacier", "--reports", root}, c.flags...)...)
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) {
			t.Errorf("%v: got %q, want %q", c.flags, got, c.want)
		}
	}
}

func TestKBSearchNamesTheFiltersWhenNothingPasses(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "a.json"), sidecar())
	for want, flags := range map[string][]string{
		`mentions "glacier" (only --domains snow.example, --cited, --full-text)`: {"glacier", "--domains", "www.snow.example", "--cited", "--full-text"},
		`mentions "glacier" (only --cited, --since 7d, --until 2h)`:              {"glacier", "--cited", "--since", " 7d ", "--until", "2h"},
		"mentions \"basalt\"\n": {"basalt"},
	} {
		out, _, err := kbRun(t, append([]string{"search", "--reports", root}, flags...)...)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%v: err %v, output %q, want %q in it", flags, err, out, want)
		}
	}
}

// periodKBRuns saves a run on each side of 10 March 2026, local time, one an
// hour old and one with no date, each with its own page about glaciers.
func periodKBRuns(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, when := range map[string]time.Time{
		"undated": {},
		"eve":     time.Date(2026, 3, 9, 23, 59, 59, 999_999_999, time.Local),
		"first":   time.Date(2026, 3, 10, 0, 0, 0, 0, time.Local),
		"last":    time.Date(2026, 3, 10, 23, 59, 59, 999_999_999, time.Local),
		"next":    time.Date(2026, 3, 11, 0, 0, 0, 0, time.Local),
		"recent":  time.Now().Add(-time.Hour),
	} {
		url := "https://ice.example/" + name
		m := sidecar()
		m.Timestamp = when
		m.Citations = []ui.MetaCitation{{URL: url, Title: "Glaciers", Status: "ok"}}
		m.Pages = map[string]string{url: "A glacier moves."}
		writeJSON(t, filepath.Join(root, name+".json"), m)
	}
	return root
}

// pageNames are periodKBRuns' names in urls, sorted.
func pageNames(urls []string) string {
	names := []string{}
	for _, u := range urls {
		names = append(names, strings.TrimPrefix(u, "https://ice.example/"))
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func TestKBSearchFiltersByRunDate(t *testing.T) {
	root := periodKBRuns(t)
	for flags, want := range map[string]string{
		"":                                      "eve first last next recent undated",
		"--since 2026-03-10":                    "first last next recent",
		"--until 2026-03-10":                    "eve first last",
		"--since 2026-03-10 --until 2026-03-10": "first last",
		"--since 2h":                            "recent",
		"--since 7d --until 2h":                 "",
		"--since " + time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local).UTC().Format(time.RFC3339) + " --until 2026-03-10": "last",
		"--latest --since 100000h --until 2020-01-01":                                                                   "",
	} {
		got := pageNames(kbURLs(t, append([]string{"search", "glacier", "--reports", root}, strings.Fields(flags)...)...))
		if got != want {
			t.Errorf("%q: got %q, want %q", flags, got, want)
		}
	}
	// With no query too, one run's captures pass or not.
	one := []string{"search", "--reports", root, "--run", filepath.Join(root, "eve.json")}
	if got := pageNames(kbURLs(t, append(one, "--until", "2026-03-09")...)); got != "eve" {
		t.Errorf("run in the period: got %q", got)
	}
	out, _, err := kbRun(t, append(one, "--since", "2026-03-10")...)
	if err != nil || !strings.Contains(out, "eve.json (only --since 2026-03-10)") {
		t.Errorf("run out of the period: err %v, output %q", err, out)
	}
}

func TestKBSearchRefusesABadPeriodWithNoJSON(t *testing.T) {
	for _, c := range []struct{ flags, want string }{
		{"--since=", "invalid --since"},
		{"--since=yesterday", "invalid --since"},
		{"--until=2026-02-30", "invalid --until"},
		{"--since=2026-03-11 --until=2026-03-10", "--since 2026-03-11 is after --until 2026-03-10"},
		{"--since=1h --until=2h", "--since 1h is after --until 2h"},
	} {
		out, _, err := kbRun(t, append([]string{"search", "glacier", "--json", "--reports", t.TempDir()}, strings.Fields(c.flags)...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) || out != "" {
			t.Errorf("%s: err %v, stdout %q, want %q and no output", c.flags, err, out, c.want)
		}
	}
}
