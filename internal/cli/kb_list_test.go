package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// kbListJSON runs kb list --json and decodes its envelope.
func kbListJSON(t *testing.T, args ...string) (kb.ListResult, map[string]json.RawMessage) {
	t.Helper()
	out, _, err := kbRun(t, append([]string{"list", "--json"}, args...)...)
	var res kb.ListResult
	var raw map[string]json.RawMessage
	if err != nil || json.Unmarshal([]byte(out), &res) != nil || json.Unmarshal([]byte(out), &raw) != nil {
		t.Fatalf("kb list %q = %s (%v)", args, out, err)
	}
	return res, raw
}

// Runs saved outside this machine's history had no command that listed them
// without a query or a question. kb list reads the folder, whatever each run
// asked, and holds real run files to the shapes kb check does.
func TestKBListListsTheFoldersRuns(t *testing.T) {
	root := checkRoot(t)
	res, raw := kbListJSON(t, "--reports", root)
	var got []string
	for _, r := range res.Runs {
		got = append(got, r.Path+" "+r.State)
	}
	want := "e.abc1.partial.json stopped, c.json complete, pi-run/b.json complete, d.json failed, a.json complete, g.json complete"
	if strings.Join(got, ", ") != want || res.Total != 6 {
		t.Errorf("runs %q of %d, want %s", got, res.Total, want)
	}
	for _, k := range []string{"kb", "root", "runs", "total", "skipped", "unread", "error"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("no %q in the envelope", k)
		}
	}
	if len(raw) != 7 || string(raw["error"]) != "null" || string(raw["kb"]) != "1" {
		t.Errorf("envelope = %s", mustJSON(t, raw))
	}
	res, _ = kbListJSON(t, "--reports", root, "--state", "failed")
	if res.Total != 1 || len(res.Runs) != 1 || res.Runs[0].Path != "d.json" {
		t.Errorf("--state failed = %+v", res)
	}
	res, _ = kbListJSON(t, "--reports", root, "--limit", "2")
	if res.Total != 6 || len(res.Runs) != 2 {
		t.Errorf("--limit 2: %d of %d, want 2 of 6", len(res.Runs), res.Total)
	}
}

// A report reshaped from a finished run is that run again; those reshaped
// from one failed run count once, beside it.
func TestKBListCountsReshapedReportsOnce(t *testing.T) {
	root := t.TempDir()
	writeJSON(t, filepath.Join(root, "a.json"), sidecar())
	for name, from := range map[string]ui.ReshapeSource{
		"a.r1.json": {Run: "a.json", ID: "1"},
		"b1.json":   {Run: "b.json", ID: "2", Failed: true},
		"b2.json":   {Run: "b.json", ID: "2", Failed: true},
	} {
		m := sidecar()
		m.ReshapedFrom = &from
		writeJSON(t, filepath.Join(root, name), m)
	}
	res, _ := kbListJSON(t, "--reports", root)
	if res.Total != 2 || res.Runs[0].Path != "a.json" || res.Runs[1].Path != "b1.json" {
		t.Errorf("runs = %+v, want a.json and b1.json", res.Runs)
	}
}

func TestKBListText(t *testing.T) {
	root := t.TempDir()
	m := judged()
	m.Title = "Glacial\n  fjords"
	writeJSON(t, filepath.Join(root, "a.json"), m)
	untitled := sidecar()
	untitled.Title, untitled.Timestamp = "", m.Timestamp.AddDate(0, 0, -2)
	writeJSON(t, filepath.Join(root, "b.json"), untitled)
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	date := m.Timestamp.Local().Format("2006-01-02")
	out, _, err := kbRun(t, "list", "--reports", root, "--limit", "1")
	want := "skipped torn.json: invalid_json\n" + date + "  complete  a.json  Glacial fjords  (standard · medium confidence · 2 blocked)\nand 1 older\n"
	if err != nil || out != want {
		t.Errorf("text = %q (%v), want %q", out, err, want)
	}
	out, _, err = kbRun(t, "list", "--reports", root)
	if err != nil || !strings.Contains(out, "b.json  "+untitled.Question) || strings.Contains(out, "older") {
		t.Errorf("an untitled run is not named by its question: %q (%v)", out, err)
	}
}

// An empty list says why: nothing saved, nothing in that state, or files
// that could not be read.
func TestKBListSaysWhyItIsEmpty(t *testing.T) {
	root := t.TempDir()
	check := func(want string, args ...string) {
		t.Helper()
		out, _, err := kbRun(t, append([]string{"list", "--reports", root}, args...)...)
		if err != nil || !strings.HasSuffix(out, want+"\n") {
			t.Errorf("kb list %q = %q (%v), want %q", args, out, err, want)
		}
	}
	check("no saved runs in "+root, "--state", "failed")
	// No filter emptied this list, so none is named.
	check("no saved runs in "+root, "--since", "7d", "--until", "24h")
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	check("no saved runs in " + root + ", but 1 file(s) could not be read")
	writeJSON(t, filepath.Join(root, "a.json"), sidecar())
	check("no failed runs in "+root+" (1 in other states), but 1 file(s) could not be read", "--state", "failed")
	check("no matching runs in "+root+" (only --state complete, --query basalt, --model Atlas, --mode deep, --confidence low, --blocked; 1 saved), but 1 file(s) could not be read",
		"--state", "complete", "-q", " basalt ", "--model", " Atlas ", "--mode", "deep", "--confidence", "low", "--blocked")
	check("no matching runs in "+root+" (only --since 7d, --until 24h; 1 saved), but 1 file(s) could not be read",
		"--since", " 7d ", "--until", "24h")
	check("no matching runs in "+root+" (only --state complete, --until 2001-01-31; 1 saved), but 1 file(s) could not be read",
		"--state", "complete", "--until", "2001-01-31")
}

// A usage error prints no JSON, and an unset shell variable as the state,
// tier or confidence is one: ignored, it would list every run as if it matched.
func TestKBListRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--state", "done"}, {"--state", ""}, {"--mode", "fast"}, {"--mode", ""},
		{"--confidence", "certain"}, {"--confidence", ""}, {"--limit", "0"}, {"--limit", "101"}, {"a question"},
		{"--since", ""}, {"--until", ""}, {"--since", "yesterday"}, {"--until", "2026-02-30"},
		{"--since", "2026-03-11", "--until", "2026-03-10"}, {"--since", "1h", "--until", "2h"},
	} {
		out, _, err := kbRun(t, append([]string{"list", "--json", "--reports", t.TempDir()}, args...)...)
		if err == nil || out != "" {
			t.Errorf("kb list %q = %q (%v), want a usage error", args, out, err)
		}
	}
}

func TestKBListModel(t *testing.T) {
	root := t.TempDir()
	m := sidecar()
	m.Model = "vendor/Atlas-2"
	writeJSON(t, filepath.Join(root, "a.json"), m)
	writeJSON(t, filepath.Join(root, "b.json"), sidecar())
	writeJSON(t, filepath.Join(root, "c.abc1.partial.json"),
		map[string]any{"version": 1, "question": "What is slate?", "plan": []any{map[string]any{"title": "x"}}})

	res, raw := kbListJSON(t, "--reports", root)
	if res.Total != 3 || strings.Count(string(raw["runs"]), `"model":`) != 1 ||
		res.Runs[1].Model == nil || *res.Runs[1].Model != m.Model {
		t.Fatalf("kb list model metadata = %s", raw["runs"])
	}
	out, _, err := kbRun(t, "list", "--reports", root, "--model", "TLAs")
	if err != nil || !strings.Contains(out, "a.json  Glacial fjords  (vendor/Atlas-2)") || strings.Contains(out, "b.json") || strings.Contains(out, "partial.json") {
		t.Fatalf("kb list --model TLAs = %q (%v)", out, err)
	}
}

// kb list took only --state: in a folder of more runs than --limit allows,
// those on a topic, of a tier or with blocked claims could not be found.
func TestKBListFilters(t *testing.T) {
	root := t.TempDir()
	m := judged()
	m.Model, m.Depth, m.Confidence = "vendor/Atlas-2", "deep", "low"
	writeJSON(t, filepath.Join(root, "old.json"), m)
	m = sidecar()
	m.Timestamp, m.Depth, m.Confidence = m.Timestamp.AddDate(0, 0, 1), "standard", "high"
	writeJSON(t, filepath.Join(root, "new.json"), m)
	m = sidecar()
	m.Question, m.Title, m.Depth, m.Confidence = "What is basalt?", "Cooled lava", "instant", ui.ConfidenceUnchecked
	m.Timestamp, m.Analysis, m.FactCheck = m.Timestamp.AddDate(0, 0, 2), nil, nil
	writeJSON(t, filepath.Join(root, "instant.json"), m)
	writeJSON(t, filepath.Join(root, "s.abc1.partial.json"),
		map[string]any{"version": 1, "question": "What is slate?", "plan": []any{map[string]any{"title": "x"}}})
	for _, tc := range []struct {
		args  []string
		want  string
		total int
	}{
		{[]string{"-q", "GLACIAL carve"}, "new.json old.json", 2},
		{[]string{"--query", "glaciers", "--limit", "1"}, "new.json", 2},
		{[]string{"--query", ""}, "s.abc1.partial.json instant.json new.json old.json", 4},
		{[]string{"--model", " TLAs "}, "old.json", 1},
		{[]string{"--model", "atlas", "--state", "stopped"}, "", 0},
		{[]string{"--model", "atlas", "--confidence", "high"}, "", 0},
		{[]string{"--mode", "Deep"}, "old.json", 1},
		{[]string{"--mode", "instant"}, "instant.json", 1},
		{[]string{"--confidence", "unchecked"}, "instant.json", 1},
		{[]string{"--confidence", "unknown"}, "s.abc1.partial.json", 1},
		{[]string{"--blocked"}, "old.json", 1},
		{[]string{"--state", "stopped", "-q", "slate"}, "s.abc1.partial.json", 1},
		{[]string{"--state", "complete", "-q", "fjords", "--model", "atlas", "--mode", "deep", "--confidence", "low", "--blocked"}, "old.json", 1},
		{[]string{"--state", "failed", "--blocked"}, "", 0},
	} {
		res, raw := kbListJSON(t, append([]string{"--reports", root}, tc.args...)...)
		var got []string
		for _, r := range res.Runs {
			got = append(got, r.Path)
		}
		if strings.Join(got, " ") != tc.want || res.Total != tc.total || len(raw) != 7 || string(raw["runs"]) == "null" {
			t.Errorf("kb list %q = %q of %d, want %q of %d", tc.args, got, res.Total, tc.want, tc.total)
		}
	}
}

// kb list refused --since and --until, which drsh list takes: the runs of a
// period could not be listed where they are not in this machine's history.
func TestKBListFiltersByTimeRange(t *testing.T) {
	root := t.TempDir()
	at := func(d, h, m, s, ns int) time.Time { return time.Date(2026, 3, d, h, m, s, ns, time.Local) }
	for name, when := range map[string]time.Time{
		"undated.json": {},
		"eve.json":     at(9, 23, 59, 59, 999_999_999),
		"first.json":   at(10, 0, 0, 0, 0),
		"last.json":    at(10, 23, 59, 59, 999_999_999),
		"next.json":    at(11, 0, 0, 0, 0),
		"recent.json":  time.Now().Add(-time.Hour),
	} {
		m := sidecar()
		m.Timestamp = when
		writeJSON(t, filepath.Join(root, name), m)
	}
	// Written at noon on the 10th.
	stopped := filepath.Join(root, "s.abc1.partial.json")
	writeJSON(t, stopped, map[string]any{"version": 1, "question": "What is slate?", "plan": []any{map[string]any{"title": "x"}}})
	noon := at(10, 12, 0, 0, 0)
	if err := os.Chtimes(stopped, noon, noon); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args  string
		want  string
		total int
	}{
		{"", "recent next last s.abc1.partial first eve undated", 7},
		{"--since 2026-03-10", "recent next last s.abc1.partial first", 5},
		{"--until 2026-03-10", "last s.abc1.partial first eve", 4},
		{"--since 2026-03-10 --until 2026-03-10", "last s.abc1.partial first", 3},
		{"--since 2026-03-10 --until 2026-03-10 --limit 1", "last", 3},
		{"--since " + noon.UTC().Format(time.RFC3339) + " --until 2026-03-10", "last s.abc1.partial", 2},
		{"--since 2h", "recent", 1},
		{"--since 7d --until 2h", "", 0},
		{"--state stopped --since 2026-03-10", "s.abc1.partial", 1},
	} {
		res, _ := kbListJSON(t, append([]string{"--reports", root}, strings.Fields(tc.args)...)...)
		var got []string
		for _, r := range res.Runs {
			got = append(got, strings.TrimSuffix(r.Path, ".json"))
		}
		if strings.Join(got, " ") != tc.want || res.Total != tc.total || res.Unread != 1 || len(res.Skipped) != 1 {
			t.Errorf("kb list %s = %q of %d (unread %d), want %q of %d", tc.args, got, res.Total, res.Unread, tc.want, tc.total)
		}
	}
}
