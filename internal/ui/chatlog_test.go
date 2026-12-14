package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// checkSwapRefused checks that a chat log found to be a regular file, in
// whose place swap has put something else since, is opened neither to read
// nor to write. The file itself is moved to moved.jsonl.
func checkSwapRefused(t *testing.T, swap func(path string) error) {
	t.Helper()
	const log = "q-abc.chat.jsonl"
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(log, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	was, err := root.Lstat(log)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename(log, "moved.jsonl"); err != nil {
		t.Fatal(err)
	}
	if err := swap(filepath.Join(root.Name(), log)); err != nil {
		t.Skip(err)
	}
	for how, flag := range map[string]int{"read": os.O_RDONLY, "write": os.O_RDWR | os.O_APPEND} {
		opened := make(chan error, 1)
		go func() {
			f, err := openSame(root, log, flag, was)
			if err == nil {
				_ = f.Close()
			}
			opened <- err
		}()
		select {
		case err := <-opened:
			if err == nil {
				t.Errorf("%s: it was opened as the log", how)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the open waits on it", how)
		}
	}
}

// A symlink to where the log went passed the check that it is still the same
// file, as the open had followed it there.
func TestAChatLogSwappedForALinkIsRefused(t *testing.T) {
	checkSwapRefused(t, func(path string) error { return os.Symlink("moved.jsonl", path) })
}

// checkUnsavedWhenMoved checks that write, given a run's chat log open as f
// that is then removed, or replaced, says it saved nothing and leaves alone
// what is in its place.
func checkUnsavedWhenMoved(t *testing.T, write func(root *os.Root, name string, f *os.File) error) {
	for name, replace := range map[string]string{"removed": "", "replaced": "\n"} {
		t.Run(name, func(t *testing.T) {
			run := filepath.Join(t.TempDir(), "q-abc.json")
			if err := appendTurn(run, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(filepath.Dir(run))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			f, err := openChat(root, filepath.Base(run), os.O_RDWR|os.O_APPEND)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if err := os.Rename(ChatLog(run), filepath.Join(filepath.Dir(run), "moved.jsonl")); err != nil {
				t.Fatal(err)
			}
			if replace != "" {
				if err := os.WriteFile(ChatLog(run), []byte(replace), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := write(root, filepath.Base(run), f); err == nil {
				t.Error("it was said to be saved")
			}
			got, err := os.ReadFile(ChatLog(run))
			if string(got) != replace || (replace == "") != errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the log now holds %q, %v", got, err)
			}
		})
	}
}

// A log removed or replaced between the look for a question and the note's
// write got a note on no question, and the note was said to be saved.
func TestANoteStaysWithTheLogItsQuestionIsIn(t *testing.T) {
	checkUnsavedWhenMoved(t, func(root *os.Root, name string, f *os.File) error {
		noted, err := noteIn(root, name, f, func() (string, error) { return "", nil }, Note{Edit: "undid revision 1"}, nil)
		if noted {
			t.Error("the note was said to be on a question")
		}
		return err
	})
}

// A question written to a log removed or replaced since it was opened was
// said to be saved, and was gone when the run was next opened.
func TestAQuestionInALogNoLongerTheRunsIsNotSaved(t *testing.T) {
	checkUnsavedWhenMoved(t, func(root *os.Root, name string, f *os.File) error {
		return turnIn(root, name, f, func() (string, error) { return "", nil }, agent.Turn{Question: "q2", Answer: "a2"}, "", nil)
	})
}

// Two servers given one note at once both looked before either wrote, and
// both wrote it. Many writers here, in the two ways a note is written.
func TestANoteSentToManyWritersAtOnceIsSavedOnce(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if err := appendTurn(run, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := appendTurn(run, agent.Turn{Question: "again", Answer: "a"}, "", Note{"n1", "the note"}); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if noted, err := noteEdit(run, Note{Edit: "undid revision 1"}, Note{"n1", "the note"}); !noted || err != nil {
				t.Errorf("NoteEdit = %v, %v", noted, err)
			}
		})
	}
	wg.Wait()
	data, err := os.ReadFile(ChatLog(run))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "the note"); n != 1 {
		t.Errorf("the note is in the log %d times:\n%s", n, data)
	}
}

// A log being written can be read: the page and the past runs' listing read
// it at any time.
func TestALockedChatLogCanBeRead(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if err := appendTurn(run, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(ChatLog(run), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	unlock, _, err := lockChat(f)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if turns, err := LoadTurns(run, ""); err != nil || len(turns) != 1 {
		t.Errorf("LoadTurns = %+v, %v", turns, err)
	}
}

// withLock has every lock of a chat log fail with err until the test ends or
// the returned func is called.
func withLock(t *testing.T, err error) (restore func()) {
	restore = func() { tryLockChat = flockChat }
	tryLockChat = func(*os.File) (func(), error) { return nil, err }
	t.Cleanup(restore)
	return restore
}

// A lock that failed was taken for one that was held, and two writers could
// then save a note twice.
func TestAChatLogWhoseLockFailsIsNotWritten(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	if err := appendTurn(run, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	was, err := os.ReadFile(ChatLog(run))
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("input/output error")
	withLock(t, failed)
	if err := appendTurn(run, agent.Turn{Question: "q2", Answer: "a2"}, ""); !errors.Is(err, failed) {
		t.Errorf("AppendTurn = %v, want the lock's error", err)
	}
	if noted, err := noteEdit(run, Note{"n1", "undid revision 1"}); noted || !errors.Is(err, failed) {
		t.Errorf("NoteEdit = %v, %v; want the lock's error", noted, err)
	}
	if now, _ := os.ReadFile(ChatLog(run)); string(now) != string(was) {
		t.Errorf("the log now holds %s", now)
	}
}

// On a disk with no locks a note that could be saved twice waits, and one
// that waited kept every later question of its conversation from being saved.
func TestOnADiskWithoutLocksOnlyTheNoteWaits(t *testing.T) {
	run := filepath.Join(t.TempDir(), "q-abc.json")
	restore := withLock(t, errors.ErrUnsupported)
	ask := func(q string, before ...Note) error {
		return appendTurn(run, agent.Turn{Question: q, Answer: "a"}, "", before...)
	}
	n1, n2 := Note{"n1", "undid revision 1"}, Note{"n2", "undid revision 2"}
	if err := ask("q1"); err != nil {
		t.Errorf("with no notes: %v", err)
	}
	waits := func(err error) bool {
		var wait *NotesWait
		return errors.As(err, &wait) && slices.Equal(wait.IDs, []string{"n1"})
	}
	if err := ask("q2", n1); !waits(err) {
		t.Errorf("with a note: %v, want it said to wait", err)
	}
	if noted, err := noteEdit(run, n2, n1); !noted || !waits(err) {
		t.Errorf("an edit with a note waiting: %v, %v, want that alone said to wait", noted, err)
	}
	if err := ask("q2b", n1, n2); !waits(err) {
		t.Errorf("with that and a note the log has: %v, want the first alone said to wait", err)
	}
	if err := ask("q3", n2); err != nil {
		t.Errorf("with a note the log has: %v", err)
	}
	restore()
	if err := ask("q4", n1, n2); err != nil {
		t.Errorf("with a lock again: %v", err)
	}
	turns, err := LoadTurns(run, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, turn := range turns {
		got = append(got, turn.Question+" "+turn.Edit)
	}
	want := []string{"q1 ", "q2 undid revision 2", "q2b ", "q3 ", "q4 before it, undid revision 1"}
	if !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
}

// appendTurn is AppendTurnInRoot for the run at path, whichever it is.
func appendTurn(path string, t agent.Turn, id string, before ...Note) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(AppendTurnInRoot(root, filepath.Base(path), func() (string, error) { return "", nil }, t, id, before...), root.Close())
}

// noteEdit is NoteEditInRoot for the run at path, whichever it is.
func noteEdit(path string, did Note, before ...Note) (bool, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	noted, err := NoteEditInRoot(root, filepath.Base(path), func() (string, error) { return "", nil }, did, before...)
	return noted, errors.Join(err, root.Close())
}
