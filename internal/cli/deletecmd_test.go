package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

const stoppedRun = `{"question":"How do tide pools recover?","plan":[{"name":"Barnacles"}]}`

// deleteRunCmd runs drsh delete with stdin no terminal, where loading the
// configuration fails the test.
func deleteRunCmd(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) { t.Error("drsh delete loaded the configuration"); return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader("y\n"))
	cmd.SetArgs(append([]string{"delete"}, args...))
	err = cmd.Execute()
	return out.String(), err
}

func wantRefused(t *testing.T, err error, says string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), says) {
		t.Errorf("error = %v, want one with %q", err, says)
	}
}

func wantKept(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("%s was not kept: %v", filepath.Base(path), err)
	}
}

// folderRun saves a run in a folder of its own, with files beside its .json.
func folderRun(t *testing.T, dir, stem string, at time.Time) string {
	t.Helper()
	folder := filepath.Join(dir, stem)
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	saved, err := saveMeta(ui.Meta{Question: "How do tide pools recover?", Report: "Barnacles first.", Timestamp: at}, folder)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(folder, stem+".json")
	if err := os.Rename(saved, path); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".md", ".pdf", ".chat.jsonl", ".edits", ".trace.json"} {
		mustWriteFile(t, filepath.Join(folder, stem+suffix), "x")
	}
	return path
}

func TestDeleteRemovesARunAndItsFolder(t *testing.T) {
	dir, at := t.TempDir(), time.Now()
	path, other := folderRun(t, dir, "tides", at), folderRun(t, dir, "tides-2", at)
	history := filepath.Join(t.TempDir(), "runs.jsonl")
	saveTestRecords(t, history, store.ResearchResult{ID: "a", JSONPath: path,
		ResearchResult: agent.ResearchResult{Question: "How do tide pools recover?", Timestamp: at}})

	out, err := deleteRunCmd(t, path, "--yes")
	if err != nil || out != "deleted "+path+"\n" {
		t.Fatalf("delete: %q, %v", out, err)
	}
	assertNotExist(t, filepath.Dir(path))
	wantKept(t, other)
	if got, _ := execListJSON(t, history); len(got.Runs) != 0 {
		t.Errorf("listed %+v after the delete", got.Runs)
	}
	if got, _ := execListJSON(t, history, "--all"); len(got.Runs) != 1 || !got.Runs[0].Deleted {
		t.Errorf("listed with --all %+v, want the run marked deleted", got.Runs)
	}
}

// Named from inside its folder, "tides.json" does not say it is in one.
func TestDeleteFromInsideTheRunsFolder(t *testing.T) {
	path := folderRun(t, t.TempDir(), "tides", time.Now())
	t.Chdir(filepath.Dir(path))
	_, err := deleteRunCmd(t, "tides.json", "-y")
	if err != nil {
		t.Fatal(err)
	}
	assertNotExist(t, path, strings.TrimSuffix(path, ".json")+".md")
}

// The page refuses a replay; here the user named the file.
func TestDeleteTakesAFlatRunAndAReplay(t *testing.T) {
	for _, folder := range []string{"reports", "replay"} {
		dir := filepath.Join(t.TempDir(), folder)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		replayed := folder == "replay"
		path, err := saveMeta(ui.Meta{Question: "q", Report: "x", Timestamp: time.Now(), Replay: &replayed}, dir)
		if err != nil {
			t.Fatal(err)
		}
		beside := filepath.Join(dir, "notes.md")
		mustWriteFile(t, beside, "mine")
		if _, err := deleteRunCmd(t, path, "--yes"); err != nil {
			t.Errorf("%s: %v", folder, err)
		}
		assertNotExist(t, path)
		wantKept(t, beside)
	}
}

func TestDeleteRefusesABusyRun(t *testing.T) {
	path := folderRun(t, t.TempDir(), "tides", time.Now())
	if err := ui.BesideRun(path, func() error {
		_, err := deleteRunCmd(t, path, "--yes")
		wantRefused(t, err, "another session")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	release, err := ui.HoldRun(root, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = deleteRunCmd(t, path, "--yes")
	release()
	wantRefused(t, err, "under way")
	wantKept(t, path)
	if _, err := deleteRunCmd(t, path, "--yes"); err != nil {
		t.Errorf("delete once it is free: %v", err)
	}
}

// A run saved under the name while the question waits is not the one shown.
func TestDeleteKeepsARunSavedWhileItAsks(t *testing.T) {
	path := folderRun(t, t.TempDir(), "tides", time.Now())
	_, err := deleteFinished(path, func(string, string) bool {
		if err := os.Rename(writeRun(t, &ui.Meta{Question: "q", Report: "Limpets first.", Timestamp: time.Now()}), path); err != nil {
			t.Fatal(err)
		}
		return true
	})
	wantRefused(t, err, "it was kept")
	wantKept(t, path)
}

func TestDeleteRemovesAStoppedCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tides.ab12.partial.json")
	mustWriteFile(t, path, stoppedRun)
	lk, err := replay.LockCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = deleteRunCmd(t, path, "--yes")
	wantRefused(t, err, "in use by an active run")
	wantKept(t, path)
	lk.Release()

	if out, err := deleteRunCmd(t, path, "--yes"); err != nil || out != "deleted "+path+"\n" {
		t.Fatalf("delete: %q, %v", out, err)
	}
	assertNotExist(t, path, checkpointLockPath(path))
}

// A run could resume the checkpoint, and save more to it, while the answer
// was awaited.
func TestDeleteHoldsTheCheckpointWhileItAsks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tides.ab12.partial.json")
	mustWriteFile(t, path, stoppedRun)
	deleted, err := deleteCheckpoint(path, func(_, question string) bool {
		if question != "How do tide pools recover?" {
			t.Errorf("asked about %q", question)
		}
		if !replay.CheckpointLocked(path) {
			t.Error("the checkpoint can be resumed while the answer is awaited")
		}
		return false
	})
	if deleted || err != nil {
		t.Errorf("answered no: deleted %v, %v", deleted, err)
	}
	wantKept(t, path)
	if replay.CheckpointLocked(path) {
		t.Error("the checkpoint is still locked")
	}
}

func TestDeleteWithoutATerminalNeedsYes(t *testing.T) {
	dir := t.TempDir()
	run, stopped := folderRun(t, dir, "tides", time.Now()), filepath.Join(dir, "tides.ab12.partial.json")
	mustWriteFile(t, stopped, stoppedRun)
	for _, path := range []string{run, stopped} {
		out, err := deleteRunCmd(t, path)
		wantRefused(t, err, "--yes")
		if out != "" {
			t.Errorf("refused, and printed %q", out)
		}
		wantKept(t, path)
	}
	assertNotExist(t, checkpointLockPath(stopped))
}

func TestDeleteRefusesWhatIsNoRun(t *testing.T) {
	dir := t.TempDir()
	run := folderRun(t, dir, "tides", time.Now())
	for name, body := range map[string]string{
		"plan.json":            `{"question":"q","sub_topics":[{"name":"a"}]}`,
		"q.trace.json":         stoppedRun,
		"broken.json":          `{`,
		"empty.a.partial.json": `{}`,
		"notes.md":             "mine",
	} {
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, body)
		_, err := deleteRunCmd(t, path, "--yes")
		wantRefused(t, err, deleteTakes)
		wantKept(t, path)
	}
	assertNotExist(t, checkpointLockPath(filepath.Join(dir, "empty.a.partial.json")))
	_, err := deleteRunCmd(t, filepath.Dir(run), "--yes")
	wantRefused(t, err, deleteTakes)
	_, err = deleteRunCmd(t, filepath.Join(dir, "none.json"), "--yes")
	wantRefused(t, err, "no file at")
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(run, link); err != nil {
		t.Skipf("no links here: %v", err)
	}
	_, err = deleteRunCmd(t, link, "--yes")
	wantRefused(t, err, "is a link")
	wantKept(t, run)
}
