package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// sidecar is a finished run's .json as ui writes it, on an invented subject.
func sidecar() ui.Meta {
	return ui.Meta{
		Version: "1", Question: "How do glaciers carve fjords?", Title: "Glacial fjords",
		Timestamp: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC), Report: "Glaciers carve fjords. https://ice.example/fjord",
		Citations: []ui.MetaCitation{
			{URL: "https://ice.example/fjord", Title: "Fjord formation", Status: "ok", Cited: true, Query: "fjord glacier erosion"},
			{URL: "https://snow.example/x", Title: "Snow notes", Status: "degraded"},
		},
		Pages: map[string]string{
			"https://ice.example/fjord": "A fjord forms where a glacier erodes a valley below sea level.",
			"https://snow.example/x":    "glacier snippet",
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
		{"no citations key", `{"question":"q","report":"r"}`, kb.SkipNotARun},
		{"future version", `{"version":"2","question":"q","report":"r","citations":[]}`, kb.SkipNotARun},
		{"malformed timestamp", `{"question":"q","report":"r","citations":[],"timestamp":"yesterday"}`, kb.SkipNotARun},
		{"mistyped field", `{"question":"q","report":"r","citations":"none"}`, kb.SkipNotARun},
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
	// The snippet says one of the two words, enough at half coverage, and
	// ranks below the page that says both.
	if res.KB != kb.Version || len(res.Results) != 2 || res.Error != nil {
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
		{"search", "--json"},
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

// The Pi extension reads drsh kb's JSON, and its tests read these two
// fixtures as that output. Generated here from a known run, so a change to
// the output's fields fails until the fixtures, and the extension, follow.
// UPDATE_PI_FIXTURES=1 rewrites them.
func TestKBPiFixturesMatchTheOutput(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "run-1", "How-do-glaciers.json"), sidecar())
	search, _, err := kbRun(t, "search", "glacier", "valley", "--reports", root, "--json")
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
	quoted, _ := json.Marshal(root)
	for name, out := range map[string]string{"kb-search.json": search, "kb-show.json": show} {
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
