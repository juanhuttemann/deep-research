package ui

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

const (
	ownChart    = "chart-00000000000000aa.svg"
	sharedChart = "chart-00000000000000bb.svg"
)

// savedRun writes a run's .json naming charts, and each of files, into dir.
func savedRun(t *testing.T, dir, name string, charts []string, files ...string) *Meta {
	t.Helper()
	m := &Meta{Question: "How do tide pools recover?", Report: name, Timestamp: time.Now(), Analysis: &agent.Analysis{}}
	for _, c := range charts {
		m.Analysis.Charts = append(m.Analysis.Charts, agent.Chart{File: c})
		files = append(files, c)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, "x", files...)
	writeFiles(t, dir, string(data), name)
	return m
}

func writeFiles(t *testing.T, dir, data string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

// left are the names in dir.
func left(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestDeleteRunTakesItsFilesAndNoOthers(t *testing.T) {
	dir := t.TempDir()
	savedRun(t, dir, "q-2.json", []string{sharedChart}, "q-2.md", "q-2.r1.md", "q-2.trace.json")
	writeFiles(t, dir, "{}", "q.ab12.partial.json", "q.notes.md", "q.r1.txt")
	want := left(t, dir)
	m := savedRun(t, dir, "q.json", []string{ownChart, sharedChart},
		"q.md", "q.pdf", "q.chat.jsonl", "q.edits", "q.trace.json", "q.r1.md", "q.r1.pdf", "q.r12.md")
	fi, err := os.Stat(filepath.Join(dir, "q.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteRun(openRoot(t, dir), "q.json", Expected{ID: RunID(m), Written: fi.ModTime()}); err != nil {
		t.Fatal(err)
	}
	if got := left(t, dir); !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	// The chart goes with the last run that names it.
	if err := DeleteRun(openRoot(t, dir), "q-2.json", Expected{}); err != nil {
		t.Fatal(err)
	}
	if got, want := left(t, dir), []string{"q.ab12.partial.json", "q.notes.md", "q.r1.txt"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}

// A .json can come from anywhere: a chart it names that is no chart's name is
// another file, not one to delete.
func TestDeleteRunDeletesNoFileNamedAsAChart(t *testing.T) {
	dir := t.TempDir()
	savedRun(t, dir, "q.json", []string{"other.md"})
	if err := DeleteRun(openRoot(t, dir), "q.json", Expected{}); err != nil {
		t.Fatal(err)
	}
	if got := left(t, dir); !slices.Equal(got, []string{"other.md"}) {
		t.Errorf("left %v, want other.md", got)
	}
}

// A run that cannot be read may name the chart, and one whose .json is
// damaged still shows it.
func TestDeleteRunKeepsAChartAnUnreadableRunMayShow(t *testing.T) {
	for name, other := range map[string]func(dir string) error{
		"unreadable": func(dir string) error { return os.Symlink("nowhere.json", filepath.Join(dir, "other.json")) },
		"damaged": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "other.json"), []byte(`{"file":"`+ownChart+`"`), 0o644)
		},
	} {
		dir := t.TempDir()
		savedRun(t, dir, "q.json", []string{ownChart})
		if err := other(dir); err != nil {
			t.Skip(err) // no symlinks here
		}
		if err := DeleteRun(openRoot(t, dir), "q.json", Expected{}); err != nil {
			t.Fatal(err)
		}
		if got := left(t, dir); !slices.Equal(got, []string{ownChart, "other.json"}) {
			t.Errorf("%s: left %v, want the chart and the other run", name, got)
		}
	}
}

// What is refused deletes nothing, and leaves no lock behind.
func TestDeleteRunRefusals(t *testing.T) {
	outside := t.TempDir()
	savedRun(t, outside, "secret.json", nil)
	dir := t.TempDir()
	m := savedRun(t, dir, "q.json", []string{ownChart}, "q.md")
	writeFiles(t, dir, `{"question":"q","sub_topics":[]}`, "plan.json")
	root := openRoot(t, dir)
	before := left(t, dir)
	for _, c := range []struct {
		name string
		want Expected
		err  error
	}{
		{"q.json", Expected{ID: "another"}, ErrReplaced},
		{"q.json", Expected{ID: RunID(m), Written: time.Unix(1, 0)}, ErrReplaced},
		{"plan.json", Expected{}, ErrNotARun},
		{"gone.json", Expected{}, fs.ErrNotExist},
		{"../" + filepath.Base(outside) + "/secret.json", Expected{}, nil},
	} {
		err := DeleteRun(root, c.name, c.want)
		if err == nil || c.err != nil && !errors.Is(err, c.err) {
			t.Errorf("DeleteRun(%s, %+v) = %v, want %v", c.name, c.want, err, c.err)
		}
		if got := left(t, dir); !slices.Equal(got, before) {
			t.Fatalf("%s: left %v, want %v", c.name, got, before)
		}
	}
	if os.Symlink(filepath.Join(outside, "secret.json"), filepath.Join(dir, "link.json")) == nil {
		if err := DeleteRun(root, "link.json", Expected{}); err == nil {
			t.Error("a link out of the directory was deleted as a run")
		}
	}
	if got := left(t, outside); !slices.Equal(got, []string{"secret.json"}) {
		t.Errorf("outside: %v", got)
	}
}

// A delete waited for a save under way in another session, and then took the
// revision it had just saved. A run being written with its charts is another
// lock, and not waited for either: an edit can be saved meanwhile.
func TestDeleteRunDoesNotWaitOutASave(t *testing.T) {
	dir := t.TempDir()
	savedRun(t, dir, "q.json", nil, "q.md")
	root := openRoot(t, dir)
	for _, lock := range []string{EditsPath("q.json") + ".lock", chartsLock} {
		held, saved := make(chan struct{}), make(chan error, 1)
		go func() {
			saved <- lockFile(filepath.Join(dir, lock), time.Second, func() error {
				close(held)
				time.Sleep(300 * time.Millisecond)
				return os.WriteFile(filepath.Join(dir, "q.r1.md"), []byte("edited"), 0o644)
			})
		}()
		<-held
		if err := DeleteRun(root, "q.json", Expected{}); !errors.Is(err, ErrEditsBusy) {
			t.Errorf("%s: delete during a save = %v, want ErrEditsBusy", lock, err)
		}
		if err := <-saved; err != nil {
			t.Fatal(err)
		}
		if got := left(t, dir); !slices.Equal(got, []string{"q.json", "q.md", "q.r1.md"}) {
			t.Errorf("%s: left %v, want the run and the edit saved", lock, got)
		}
	}
}

// A question holds its run, with others, wherever it is asked: each opening of
// the .json is another holder to the system, as another process's is.
func TestDeleteRunWaitsForTheQuestionsAboutIt(t *testing.T) {
	dir := t.TempDir()
	savedRun(t, dir, "q.json", nil, "q.md")
	root := openRoot(t, dir)
	first, err := HoldRun(root, "q.json")
	if err != nil {
		t.Fatal(err)
	}
	second, err := HoldRun(openRoot(t, dir), "q.json")
	if err != nil {
		t.Fatalf("a second question was refused: %v", err)
	}
	first()
	if err := DeleteRun(root, "q.json", Expected{}); !errors.Is(err, ErrAsked) {
		t.Errorf("delete during a question = %v, want ErrAsked", err)
	}
	if got := left(t, dir); !slices.Equal(got, []string{"q.json", "q.md"}) {
		t.Errorf("left %v", got)
	}
	second()
	alone, err := lockRun(root, "q.json", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HoldRun(root, "q.json"); !errors.Is(err, errDeleting) {
		t.Errorf("a question during a delete = %v, want errDeleting", err)
	}
	alone()
	if err := DeleteRun(root, "q.json", Expected{}); err != nil {
		t.Fatal(err)
	}
	// Gone: the question goes on to say so itself.
	if release, err := HoldRun(root, "q.json"); err != nil {
		t.Errorf("holding a run that is gone: %v", err)
	} else {
		release()
	}
}

// A run that draws a chart already there leaves the file as it is. Deleting
// the run it came from, before the new one's .json named it, took the chart
// from the new report: both hold the charts lock. Only runs saved flat (a
// replay's) share a directory's charts; one in a folder of its own has its
// own (TestARunInAFolderHasItsOwnCharts).
func TestARunsChartsAreWrittenUnderTheChartsLock(t *testing.T) {
	a, findings := velmarAnalysis(), velmarFindings()
	checkAnalysis(a, findings)
	governAll(a, quarterVerdicts(quarterQuotes), nil, findings)
	res := testResult()
	res.Analysis = a
	for _, inRoot := range []bool{false, true} {
		dir := t.TempDir()
		o := Options{OutDir: dir, Flat: true}.withDefaults()
		if inRoot {
			o.OutRoot = openRoot(t, dir)
		}
		done := make(chan string)
		if err := lockFile(filepath.Join(dir, chartsLock), time.Second, func() error {
			go func() {
				_, _, meta, _ := o.writeArtifacts(res, BuildMeta(res, nil, "quick", 0, 0))
				done <- meta
			}()
			time.Sleep(150 * time.Millisecond)
			if got := left(t, dir); !slices.Equal(got, []string{chartsLock}) {
				t.Errorf("written while a delete held the lock: %v", got)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if <-done == "" {
			t.Error("the run was not saved once the lock was let go")
		}
		if got := left(t, dir); !slices.Contains(got, a.Charts[0].File) || slices.Contains(got, chartsLock) {
			t.Errorf("left %v, want the chart and no lock", got)
		}
	}
}
