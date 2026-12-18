package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// chartedResult is a run whose analysis drew a chart.
func chartedResult() *agent.ResearchResult {
	a, findings := velmarAnalysis(), velmarFindings()
	checkAnalysis(a, findings)
	governAll(a, quarterVerdicts(quarterQuotes), nil, findings)
	res := testResult()
	res.Analysis = a
	return res
}

// A run is saved in a folder of its own, named by its stem, holding its
// report, PDF, .json and charts under the names they always had. Its charts
// are its own, so a delete holding the directory's charts lock (which a run
// saved flat waits for) does not hold it up.
func TestARunIsSavedInAFolderOfItsOwn(t *testing.T) {
	res := chartedResult()
	stem := slug(res.Question)
	for _, inRoot := range []bool{false, true} {
		dir := t.TempDir()
		o := Options{OutDir: dir}.withDefaults()
		if inRoot {
			o.OutRoot = openRoot(t, dir)
		}
		var md, pdf, meta string
		var charts []string
		if err := lockFile(filepath.Join(dir, chartsLock), time.Second, func() error {
			md, pdf, meta, charts = o.writeArtifacts(res, BuildMeta(res, nil, "quick", 0, 0))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		base := filepath.Join(dir, stem, stem)
		if md != base+".md" || pdf != base+".pdf" || meta != base+".json" {
			t.Errorf("in root %v: saved %s, %s, %s; want them at %s", inRoot, md, pdf, meta, base)
		}
		chart := res.Analysis.Charts[0].File
		if !slices.Equal(charts, []string{filepath.Join(dir, stem, chart)}) {
			t.Errorf("in root %v: charts %v, want the chart in the run's folder", inRoot, charts)
		}
		if got := left(t, dir); !slices.Equal(got, []string{stem}) {
			t.Errorf("in root %v: the reports directory holds %v, want the run's folder alone", inRoot, got)
		}
		want := []string{stem + ".json", stem + ".md", stem + ".pdf", chart}
		slices.Sort(want)
		if got := left(t, filepath.Join(dir, stem)); !slices.Equal(got, want) {
			t.Errorf("in root %v: the run's folder holds %v, want %v", inRoot, got, want)
		}
	}
}

// A run's folder is the first stem no run holds: neither a folder nor an
// older run's flat files, a revision's export among them, so a new run
// never shares a stem, and so a name, with one saved before folders.
func TestARunsFolderPassesOverStemsTaken(t *testing.T) {
	dir := t.TempDir()
	base := slug("q")
	writeFiles(t, dir, "{}", base+".md")
	writeFiles(t, dir, "x", base+"-3.r1.md")
	if err := os.Mkdir(filepath.Join(dir, base+"-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := claimRunDir(dir, "q", func(name string) error { got = name; return nil }); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base+"-4", base+"-4"); got != want {
		t.Errorf("claimed %s, want %s", got, want)
	}
	if fi, err := os.Stat(filepath.Join(dir, base+"-4")); err != nil || !fi.IsDir() {
		t.Errorf("the folder was not made: %v", err)
	}
	var inRoot string
	if err := claimRunDirInRoot(openRoot(t, dir), "q", func(name string) error { inRoot = name; return nil }); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base+"-5", base+"-5"); inRoot != want {
		t.Errorf("claimed in root %s, want %s", inRoot, want)
	}
}

// Deleting a run in a folder takes every file of its own there, its charts
// with them, and then the folder; a run saved flat beside it, naming a chart
// of the same name, keeps its own. A file put in the folder by hand is
// left, and the folder with it.
func TestDeleteRunTakesItsFolder(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		dir := t.TempDir()
		savedRun(t, dir, "flat.json", []string{ownChart})
		folder := filepath.Join(dir, "q")
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		savedRun(t, folder, "q.json", []string{ownChart},
			"q.md", "q.pdf", "q.chat.jsonl", "q.edits", "q.trace.json", "q.r1.md", "q.r1.pdf")
		if foreign {
			writeFiles(t, folder, "mine", "notes.txt")
		}
		if err := DeleteRun(openRoot(t, dir), "q/q.json", Expected{}); err != nil {
			t.Fatal(err)
		}
		if got := left(t, dir); !slices.Equal(got, map[bool][]string{false: {ownChart, "flat.json"}, true: {ownChart, "flat.json", "q"}}[foreign]) {
			t.Errorf("foreign file %v: the reports directory holds %v", foreign, got)
		}
		if foreign {
			if got := left(t, folder); !slices.Equal(got, []string{"notes.txt"}) {
				t.Errorf("the folder holds %v, want the file put there by hand alone", got)
			}
		}
	}
}

// The run picker lists runs saved in folders beside those saved flat, and
// numbers a question's runs across both. A folder whose .json is not named
// after it, and a link to a folder, are not runs.
func TestSessionsListRunsInFolders(t *testing.T) {
	dir := t.TempDir()
	m := Meta{Question: "How do tide pools recover?", Report: "They do.", Timestamp: time.Now()}
	flat, err := saveMeta(m, dir)
	if err != nil {
		t.Fatal(err)
	}
	stem := slug(m.Question) + "-2"
	if err := os.Mkdir(filepath.Join(dir, stem), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := saveMeta(m, filepath.Join(dir, stem)); err != nil {
		t.Fatal(err)
	}
	inFolder := filepath.Join(dir, stem, stem+".json")
	if err := os.Rename(filepath.Join(dir, stem, slug(m.Question)+".json"), inFolder); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(dir, "stray")
	if err := os.Mkdir(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := saveMeta(m, stray); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, stem), filepath.Join(dir, "linked")); err != nil {
		t.Skip("no symlinks here")
	}
	got, err := Sessions(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	numbers := map[string]int{}
	for _, s := range got {
		numbers[s.Path] = s.Number
	}
	if want := map[string]int{flat: 1, inFolder: 2}; len(numbers) != 2 || numbers[flat] != 1 || numbers[inFolder] != 2 {
		t.Errorf("listed %v, want %v", numbers, want)
	}
}

func TestRunNames(t *testing.T) {
	for _, tc := range []struct {
		path, name, reports string
		inDir               bool
	}{
		{filepath.Join("r", "q-1", "q-1.json"), "q-1/q-1.json", "r", true},
		{filepath.Join("q-1", "q-1.json"), "q-1/q-1.json", ".", true},
		{filepath.Join("r", "q-1.json"), "q-1.json", "r", false},
		{filepath.Join("r", "replay", "q-1.json"), "q-1.json", filepath.Join("r", "replay"), false},
		{filepath.Join("r", "other", "q-1.json"), "q-1.json", filepath.Join("r", "other"), false},
		{"q.json", "q.json", ".", false},
	} {
		if InRunDir(tc.path) != tc.inDir || RunName(tc.path) != tc.name || ReportsDir(tc.path) != tc.reports {
			t.Errorf("%s: in a folder %v, named %s, in %s; want %v, %s, %s",
				tc.path, InRunDir(tc.path), RunName(tc.path), ReportsDir(tc.path), tc.inDir, tc.name, tc.reports)
		}
	}
}

// A run's files are written through the served directory's root in its
// folder: the staging file went to ".<stem>/…", a folder that is not there.
func TestAtomicWriteInARootFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "q"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	if err := writeAtomicInRoot(root, filepath.Join("q", "q.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := left(t, filepath.Join(dir, "q")); !slices.Equal(got, []string{"q.json"}) {
		t.Errorf("the folder holds %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".q")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a staging folder was made: %v", err)
	}
}
