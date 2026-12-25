package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if err := os.WriteFile(filepath.Join(root, "torn.json"), []byte(`{"q`), 0o644); err != nil {
		t.Fatal(err)
	}
	check("no saved runs in " + root + ", but 1 file(s) could not be read")
	writeJSON(t, filepath.Join(root, "a.json"), sidecar())
	check("no failed runs in "+root+" (1 in other states), but 1 file(s) could not be read", "--state", "failed")
}

// A usage error prints no JSON, and an unset shell variable as the state is
// one: ignored, it would list every run as if it matched.
func TestKBListRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--state", "done"}, {"--state", ""}, {"--limit", "0"}, {"--limit", "101"}, {"a question"},
	} {
		out, _, err := kbRun(t, append([]string{"list", "--json", "--reports", t.TempDir()}, args...)...)
		if err == nil || strings.Contains(out, `"kb"`) {
			t.Errorf("kb list %q = %q (%v), want a usage error", args, out, err)
		}
	}
}
