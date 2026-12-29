package replay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

const lockHelperEnv = "DRSH_TEST_CHECKPOINT_LOCK_PATH"

func CheckpointLockPath(checkpoint string) string {
	if checkpoint == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(checkpoint), CheckpointLockName(filepath.Base(checkpoint)))
}

func TestCheckpointLockLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.ab12.partial.json")
	lockPath := CheckpointLockPath(path)
	if filepath.Base(lockPath) != ".q.ab12.partial.json.lock" {
		t.Fatalf("CheckpointLockPath = %q, want hidden dotfile .q.ab12.partial.json.lock", lockPath)
	}
	assertUnlockedNoFile(t, path, lockPath)

	rec := Record(&live{}, "q", "standard", 0)
	defer rec.Close()
	rec.Checkpoint(path, func(err error) { t.Errorf("unexpected save warning: %v", err) })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Alpha"}}, PlanSettings{Mode: "quick", Sources: 2})

	assertCheckpointContended(t, path)

	// Close releases the lock while keeping the checkpoint for resume.
	rec.Close()
	if CheckpointLocked(path) {
		t.Fatal("checkpoint still locked after Close")
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Close: %v", err)
	}

	assertResumedDiscardCleansLock(t, path, lockPath, tr)
}

func assertUnlockedNoFile(t *testing.T, path, lockPath string) {
	t.Helper()
	if CheckpointLocked(path) {
		t.Fatal("missing checkpoint reported as locked")
	}
	if _, err := os.Stat(lockPath); err == nil {
		t.Fatal("CheckpointLocked created a lock file")
	}
}

func assertCheckpointContended(t *testing.T, path string) {
	t.Helper()
	if !CheckpointLocked(path) {
		t.Fatal("active recorder checkpoint should report locked")
	}
	if _, err := LockCheckpoint(path); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("LockCheckpoint while held = %v, want ErrCheckpointLocked", err)
	}
	var warned error
	other := Record(&live{}, "other", "standard", 0)
	defer other.Close()
	other.Checkpoint(path, func(err error) { warned = err })
	other.SetPlan([]agent.SubTopic{{ID: "1", Name: "Beta"}}, PlanSettings{Mode: "quick", Sources: 2})
	if !errors.Is(warned, ErrCheckpointLocked) {
		t.Fatalf("contending recorder warning = %v, want ErrCheckpointLocked", warned)
	}
	// Calling Discard on a contending recorder that never acquired the lock
	// must leave the active owner's checkpoint and lock file intact.
	if err := other.Discard(); err != nil {
		t.Fatalf("contending recorder Discard: %v", err)
	}
	if !CheckpointLocked(path) {
		t.Fatal("contending recorder Discard broke active owner's lock")
	}
	if _, err := os.Stat(CheckpointLockPath(path)); err != nil {
		t.Fatalf("contending recorder Discard removed lock file: %v", err)
	}
	if tr, err := Load(path); err != nil || tr.Plan[0].Name != "Alpha" {
		t.Fatalf("checkpoint overwritten or removed by contending recorder: %+v, %v", tr, err)
	}
}

func assertResumedDiscardCleansLock(t *testing.T, path, lockPath string, tr *Trace) {
	t.Helper()
	lk, err := LockCheckpoint(path)
	if err != nil {
		t.Fatalf("LockCheckpoint after Close: %v", err)
	}
	resumed := Record(&live{}, "q", "standard", 0)
	resumed.Seed(tr)
	resumed.CheckpointWithLock(path, lk, func(err error) { t.Errorf("unexpected save warning: %v", err) })
	if !CheckpointLocked(path) {
		t.Fatal("resumed checkpoint should report locked")
	}
	if _, err := resumed.ResearchDetail(context.Background(), "alpha", nil); err != nil {
		t.Fatal(err)
	}
	if err := resumed.Discard(); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if CheckpointLocked(path) {
		t.Fatal("checkpoint still locked after Discard")
	}
	for _, p := range []string{path, lockPath} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("Discard left %s behind", filepath.Base(p))
		}
	}
}

// TestCheckpointLockHelperProcess is invoked as a subprocess by
// TestCheckpointLockCrossProcessAndCrash to hold a checkpoint lock across OS
// process boundaries.
func TestCheckpointLockHelperProcess(t *testing.T) {
	path := os.Getenv(lockHelperEnv)
	if path == "" {
		return
	}
	lk, err := LockCheckpoint(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper lock failed: %v\n", err)
		os.Exit(2)
	}
	defer lk.Release()
	fmt.Println("LOCKED")
	_, _ = io.ReadAll(os.Stdin)
}

func startLockHelper(t *testing.T, path string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCheckpointLockHelperProcess$")
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		t.Fatalf("helper failed to signal lock: line=%q err=%v", line, err)
	}
	return cmd, stdin
}

func TestCheckpointLockCrossProcessAndCrash(t *testing.T) {
	for _, crash := range []bool{false, true} {
		name := "clean-exit"
		if crash {
			name = "crash-kill"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "run.ab12.partial.json")
			if err := os.WriteFile(path, []byte(`{"version":1,"question":"q","plan":[{"id":"1","name":"A"}]}`), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd, stdin := startLockHelper(t, path)

			if !CheckpointLocked(path) {
				t.Fatal("CheckpointLocked = false while child process holds lock")
			}
			if _, err := LockCheckpoint(path); !errors.Is(err, ErrCheckpointLocked) {
				t.Fatalf("LockCheckpoint while child holds lock = %v, want ErrCheckpointLocked", err)
			}

			if crash {
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				_ = cmd.Wait()
			} else {
				_ = stdin.Close()
				if err := cmd.Wait(); err != nil {
					t.Fatalf("helper clean exit failed: %v", err)
				}
			}

			if CheckpointLocked(path) {
				t.Fatal("CheckpointLocked = true after child process ended")
			}
			lk, err := LockCheckpoint(path)
			if err != nil {
				t.Fatalf("LockCheckpoint after child ended: %v", err)
			}
			lk.Release()
		})
	}
}

// Once a recorder acquires its checkpoint lock (lazily on first save or
// upfront via LockExistingCheckpoint), renaming and replacing the parent
// directory must keep subsequent saves and Discard bound to the original
// directory inode rather than overwriting or deleting a same-named checkpoint
// in the replacement directory.
func swapDirWithLockedReplacement(t *testing.T, dir, moved, path, body string) func() {
	t.Helper()
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	lk, err := LockCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	return lk.Release
}

// movable lets the directory dir be moved while drsh has it open, which
// Windows refuses: there dir becomes a junction to where its files are.
// Moving the junction and putting a directory at its path does what moving
// the open directory does elsewhere: the path names another directory, and
// the one opened has the run.
func movable(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	target := dir + "-files"
	if err := os.Rename(dir, target); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", dir, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

func TestRecorderLockStaysBoundAfterDirSwap(t *testing.T) {
	for _, lazy := range []bool{true, false} {
		mode := "resumed"
		if lazy {
			mode = "lazy"
		}
		t.Run(mode, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "reports")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			movable(t, dir)
			name := "run.ab12.partial.json"
			path := filepath.Join(dir, name)
			rec := startRecorderForSwap(t, path, lazy)
			defer rec.Close()

			moved := filepath.Join(parent, "reports-moved")
			replBody := `{"version":1,"question":"replacement","plan":[{"id":"1","name":"R"}]}`
			releaseRepl := swapDirWithLockedReplacement(t, dir, moved, path, replBody)
			defer releaseRepl()

			// Save and Discard on rec must target moved, leaving dir untouched.
			if _, err := rec.ResearchDetail(context.Background(), "alpha", nil); err != nil {
				t.Fatal(err)
			}
			if !rec.CheckpointExists() {
				t.Fatal("CheckpointExists = false after save in moved dir")
			}
			if err := rec.Discard(); err != nil {
				t.Fatalf("Discard: %v", err)
			}
			for _, p := range []string{filepath.Join(moved, name), CheckpointLockPath(filepath.Join(moved, name))} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("Stat(%s) = %v, want os.ErrNotExist", p, err)
				}
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != replBody {
				t.Fatalf("replacement checkpoint modified or removed: %q, %v", got, err)
			}
			if !CheckpointLocked(path) {
				t.Fatal("replacement checkpoint lock was disturbed")
			}
		})
	}
}

func startRecorderForSwap(t *testing.T, path string, lazy bool) *Recorder {
	t.Helper()
	rec := Record(&live{}, "orig", "standard", 0)
	if lazy {
		rec.Checkpoint(path, func(err error) { t.Errorf("unexpected save warning: %v", err) })
		rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Orig"}}, PlanSettings{Mode: "quick", Sources: 2})
		return rec
	}
	seed := Record(&live{}, "orig", "standard", 0)
	seed.Checkpoint(path, func(err error) { t.Errorf("seed warning: %v", err) })
	seed.SetPlan([]agent.SubTopic{{ID: "1", Name: "Orig"}}, PlanSettings{Mode: "quick", Sources: 2})
	seed.Close()
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := lk.Load()
	if err != nil {
		lk.Release()
		t.Fatal(err)
	}
	rec.Seed(tr)
	rec.CheckpointWithLock(path, lk, func(err error) { t.Errorf("unexpected save warning: %v", err) })
	return rec
}

// If a concurrent discard deletes the checkpoint between LockExistingCheckpoint's
// initial regular-file check and lock acquisition, LockExistingCheckpoint
// revalidates under the lock, cleans up the companion lock it created, and
// returns ErrNotExist without leaving an orphan lock file.
func TestLockExistingCleansUpWhenRemovedBeforeAcquire(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "raced.ab12.partial.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"question":"q","plan":[{"id":"1","name":"A"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := lockExistingBeforeAcquire
	lockExistingBeforeAcquire = func(root *os.Root, name string) {
		_ = root.Remove(name)
	}
	t.Cleanup(func() { lockExistingBeforeAcquire = prev })

	if _, err := LockExistingCheckpoint(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LockExistingCheckpoint after concurrent remove = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(CheckpointLockPath(path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan lock file left behind: Stat = %v, want os.ErrNotExist", err)
	}
}

// Interleaving cleanup with a competing lock acquisition must never let two
// callers hold locks on different inodes for the same checkpoint, and the
// missing-checkpoint cleanup path must never delete a checkpoint restored after
// the missing-file check.
func TestLockProtocolPreventsUnlinkRace(t *testing.T) {
	t.Run("cleanup-races-competing-acquire", func(t *testing.T) {
		dir := t.TempDir()
		name := "raced.ab12.partial.json"
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })

		lk1, err := LockCheckpointInRoot(root, name)
		if err != nil {
			t.Fatalf("first LockCheckpointInRoot: %v", err)
		}
		defer lk1.Release()

		// Simulate Holder 2 opening the companion before Holder 1's actual
		// ReleaseAndRemoveLock cleanup unlinks it under lock and releases it.
		var racedOnce bool
		prev := beforeLockAfterOpen
		beforeLockAfterOpen = func(*os.Root, string) {
			if !racedOnce {
				racedOnce = true
				lk1.ReleaseAndRemoveLock()
			}
		}
		t.Cleanup(func() { beforeLockAfterOpen = prev })

		lk2, err := LockCheckpointInRoot(root, name)
		if err != nil {
			t.Fatalf("competing LockCheckpointInRoot after cleanup race: %v", err)
		}
		if !racedOnce {
			t.Fatal("cleanup race seam did not fire")
		}
		if _, err := LockCheckpointInRoot(root, name); !errors.Is(err, ErrCheckpointLocked) {
			lk2.Release()
			t.Fatalf("third LockCheckpointInRoot = %v, want ErrCheckpointLocked", err)
		}
		lk2.ReleaseAndRemoveLock()
		if _, err := os.Stat(CheckpointLockPath(filepath.Join(dir, name))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("companion lock left after lk2 cleanup: Stat = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("missing-file-cleanup-preserves-restored-checkpoint", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "restored.ab12.partial.json")
		restored := `{"version":1,"question":"restored","plan":[{"id":"1","name":"R"}]}`
		if err := os.WriteFile(path, []byte(`{"version":1,"question":"old","plan":[{"id":"1","name":"O"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		prevAcq, prevClean := lockExistingBeforeAcquire, lockExistingBeforeCleanup
		lockExistingBeforeAcquire = func(r *os.Root, name string) { _ = r.Remove(name) }
		lockExistingBeforeCleanup = func(r *os.Root, name string) { _ = r.WriteFile(name, []byte(restored), 0o644) }
		t.Cleanup(func() {
			lockExistingBeforeAcquire, lockExistingBeforeCleanup = prevAcq, prevClean
		})

		if _, err := LockExistingCheckpoint(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LockExistingCheckpoint = %v, want os.ErrNotExist", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != restored {
			t.Fatalf("restored checkpoint was deleted or modified: %q, %v", got, err)
		}
		if _, err := os.Stat(CheckpointLockPath(path)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("orphan lock left behind: Stat = %v", err)
		}
	})
}

// When the companion lock file cannot be opened (for example another account's
// mode-0600 file or a non-file entry), both probes fail closed so pickers omit
// the checkpoint instead of labelling a possibly-active run as stopped.
func TestUnreadableCompanionTreatedAsLocked(t *testing.T) {
	dir := t.TempDir()
	name := "shared.ab12.partial.json"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(CheckpointLockPath(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if !CheckpointLocked(path) {
		t.Error("CheckpointLocked = false for unreadable companion, want true")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if !CheckpointLockedInRoot(root, name) {
		t.Error("CheckpointLockedInRoot = false for unreadable companion, want true")
	}
}

// When the companion lock entry is a symlink (even pointing to a regular file
// inside a group-writable reports directory), lock acquisition rejects it
// without widening the target file's permissions, and probes fail closed.
func TestCompanionSymlinkRejectedWithoutWideningTarget(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o775); err != nil {
			t.Fatal(err)
		}
	}
	name := "symlink-companion.ab12.partial.json"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(`{"version":1,"question":"q","plan":[{"id":"1","name":"A"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(target), CheckpointLockPath(path)); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows without privilege: %v", err)
		}
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	assertSymlinkLockRejected(t, root, name, path, target)
}

func assertSymlinkLockRejected(t *testing.T, root *os.Root, name, path, target string) {
	t.Helper()
	if lk, err := LockCheckpoint(path); err == nil {
		lk.Release()
		t.Fatal("LockCheckpoint succeeded on symlink companion")
	}
	if lk, err := LockCheckpointInRoot(root, name); err == nil {
		lk.Release()
		t.Fatal("LockCheckpointInRoot succeeded on symlink companion")
	}
	if lk, err := LockExistingCheckpoint(path); err == nil {
		lk.Release()
		t.Fatal("LockExistingCheckpoint succeeded on symlink companion")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("symlink target permissions changed to %#o, want 0600", fi.Mode().Perm())
		}
	}
	if !CheckpointLocked(path) || !CheckpointLockedInRoot(root, name) {
		t.Error("probes failed open on symlink companion, want fail-closed (true)")
	}
}

// If the companion lock entry changes between pre-open Lstat validation and
// OpenFile (including replacement by an in-root symlink that os.Root.OpenFile
// follows), both root-bound and path-bound probes verify the opened descriptor
// against the directory entry and fail closed so pickers never list it as
// stopped.
func TestProbeFailsClosedWhenCompanionSwappedBeforeOpen(t *testing.T) {
	t.Run("root-probe-swapped-to-in-root-symlink", testRootProbeSwappedToSymlink)
	t.Run("root-probe-swapped-to-dangling-symlink", testRootProbeSwappedToDanglingSymlink)
	t.Run("root-probe-removed-before-open", testRootProbeRemovedBeforeOpen)
	t.Run("root-probe-swapped-to-different-regular-file", testRootProbeSwappedToRegular)
	t.Run("path-probe-swapped-to-symlink", testPathProbeSwappedToSymlink)
	t.Run("path-probe-swapped-to-dangling-symlink", testPathProbeSwappedToDanglingSymlink)
	t.Run("path-probe-removed-before-open", testPathProbeRemovedBeforeOpen)
	t.Run("path-probe-swapped-to-different-regular-file", testPathProbeSwappedToRegular)
}

// On filesystems without hard-link support (such as FAT32 and exFAT), new
// checkpoint saves, lock contention, resume, and both completing-run and
// serve-style discard still work via the O_CREATE|O_EXCL fallback when the
// newly created companion already grants peer access.
func TestUnsupportedHardLinkPreservesSaveResumeDiscard(t *testing.T) {
	dir := t.TempDir()
	name := "fat32.ab12.partial.json"
	path := filepath.Join(dir, name)
	prev := linkLockFile
	linkLockFile = func(*os.Root, string, string) error { return errors.ErrUnsupported }
	t.Cleanup(func() { linkLockFile = prev })

	// 1. New run saves its first checkpoint and holds exclusive lock.
	var saveErr error
	rec := Record(&live{}, "fat32", "standard", 0)
	rec.Checkpoint(path, func(e error) { saveErr = e })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Topic"}}, PlanSettings{})
	if saveErr != nil {
		rec.Close()
		t.Fatalf("save without hard-link support: %v", saveErr)
	}
	if !CheckpointLocked(path) {
		rec.Close()
		t.Fatal("CheckpointLocked = false while active run holds fallback lock")
	}
	if _, err := LockExistingCheckpoint(path); !errors.Is(err, ErrCheckpointLocked) {
		rec.Close()
		t.Fatalf("contending LockExistingCheckpoint = %v, want ErrCheckpointLocked", err)
	}
	rec.Close()

	// 2. Stopped checkpoint becomes visible, resumes, and discards cleanly.
	assertUnsupportedHardLinkResumeAndDiscard(t, dir, name, path)
}

func assertUnsupportedHardLinkResumeAndDiscard(t *testing.T, dir, name, path string) {
	t.Helper()
	if CheckpointLocked(path) {
		t.Fatal("CheckpointLocked = true after owner released")
	}
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("resume LockExistingCheckpoint without hard links: %v", err)
	}
	tr, err := lk.Load()
	if err != nil || len(tr.Plan) != 1 || tr.Plan[0].Name != "Topic" {
		lk.Release()
		t.Fatalf("Load resumed trace = %+v, %v", tr, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		lk.Release()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if _, err := LockCheckpointInRoot(root, name); !errors.Is(err, ErrCheckpointLocked) {
		lk.Release()
		t.Fatalf("contending LockCheckpointInRoot = %v, want ErrCheckpointLocked", err)
	}
	rec2 := Record(&live{}, "fat32", "standard", 0)
	rec2.CheckpointWithLock(path, lk, nil)
	if err := rec2.Discard(); err != nil {
		t.Fatalf("Discard without hard links: %v", err)
	}
	assertNoCheckpointOrLock(t, path)

	// 3. Serve-style discard on a legacy checkpoint without a companion yet.
	legacyName := "legacy-fat32.cd34.partial.json"
	legacyPath := filepath.Join(dir, legacyName)
	if err := os.WriteFile(legacyPath, []byte(`{"version":1,"question":"legacy","plan":[{"id":"1","name":"L"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lk3, err := LockCheckpointInRoot(root, legacyName)
	if err != nil {
		t.Fatalf("LockCheckpointInRoot for legacy discard without hard links: %v", err)
	}
	if err := root.Remove(legacyName); err != nil {
		lk3.Release()
		t.Fatalf("root.Remove(legacy): %v", err)
	}
	lk3.ReleaseAndRemoveLock()
	assertNoCheckpointOrLock(t, legacyPath)
}

func assertNoCheckpointOrLock(t *testing.T, path string) {
	t.Helper()
	for _, p := range []string{path, CheckpointLockPath(path)} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Stat(%s) = %v, want os.ErrNotExist", filepath.Base(p), err)
		}
	}
}

func testRootProbeSwappedToSymlink(t *testing.T) {
	dir := t.TempDir()
	name := "swap-sym.ab12.partial.json"
	path := filepath.Join(dir, name)
	lockPath := CheckpointLockPath(path)
	target := filepath.Join(dir, "unlocked-target.txt")
	for _, p := range []string{path, lockPath, target} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	var swapped bool
	var symErr error
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		swapped = true
		_ = os.Remove(filepath.Join(dir, lockName))
		symErr = os.Symlink(filepath.Base(target), filepath.Join(dir, lockName))
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	locked := CheckpointLockedInRoot(root, name)
	if symErr != nil && runtime.GOOS == "windows" {
		t.Skipf("symlinks unavailable on Windows without privilege: %v", symErr)
	}
	if symErr != nil {
		t.Fatalf("Symlink: %v", symErr)
	}
	if !swapped || !locked {
		t.Errorf("swapped=%v locked=%v, want true, true (fail-closed)", swapped, locked)
	}
}

func testRootProbeSwappedToDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	name := "swap-dangling.ab12.partial.json"
	path := filepath.Join(dir, name)
	lockPath := CheckpointLockPath(path)
	for _, p := range []string{path, lockPath} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	var swapped bool
	var symErr error
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		swapped = true
		p := filepath.Join(dir, lockName)
		_ = os.Remove(p)
		symErr = os.Symlink("nonexistent-target.txt", p)
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	locked := CheckpointLockedInRoot(root, name)
	if symErr != nil && runtime.GOOS == "windows" {
		t.Skipf("symlinks unavailable on Windows without privilege: %v", symErr)
	}
	if symErr != nil {
		t.Fatalf("Symlink: %v", symErr)
	}
	if !swapped || !locked {
		t.Errorf("swapped=%v locked=%v, want true, true (fail-closed)", swapped, locked)
	}
}

func testRootProbeRemovedBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	name := "swap-gone.ab12.partial.json"
	path := filepath.Join(dir, name)
	lockPath := CheckpointLockPath(path)
	for _, p := range []string{path, lockPath} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	var removed bool
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		removed = true
		_ = os.Remove(filepath.Join(dir, lockName))
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	if !CheckpointLockedInRoot(root, name) || !removed {
		t.Errorf("CheckpointLockedInRoot did not fail closed after disappearance (removed=%v)", removed)
	}
}

func testRootProbeSwappedToRegular(t *testing.T) {
	runRegularSwapProbeTest(t, false)
}

func testPathProbeSwappedToRegular(t *testing.T) {
	runRegularSwapProbeTest(t, true)
}

func runRegularSwapProbeTest(t *testing.T, viaPath bool) {
	t.Helper()
	dir := t.TempDir()
	name := "swap-reg.ab12.partial.json"
	path := filepath.Join(dir, name)
	lockName := CheckpointLockName(name)
	lockPath := CheckpointLockPath(path)
	replacement := filepath.Join(dir, "replacement.tmp")
	for _, p := range []string{path, lockPath, replacement} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	// Capture handle-backed metadata via root.Lstat BEFORE the rename so
	// Windows populates the file ID eagerly instead of lazily reopening the
	// replaced path when os.SameFile runs.
	origInfo, err := root.Lstat(lockName)
	if err != nil {
		t.Fatal(err)
	}

	var swapped bool
	var renameErr error
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, ln string) {
		swapped = true
		renameErr = os.Rename(replacement, filepath.Join(dir, ln))
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	var locked bool
	if viaPath {
		locked = CheckpointLocked(path)
	} else {
		locked = CheckpointLockedInRoot(root, name)
	}
	if renameErr != nil {
		t.Fatalf("Rename replacement over companion: %v", renameErr)
	}
	afterInfo, err := root.Lstat(lockName)
	if err != nil {
		t.Fatalf("root.Lstat swapped companion: %v", err)
	}
	if os.SameFile(origInfo, afterInfo) {
		t.Fatal("replacement file has the same identity as original companion")
	}
	if !locked || !swapped {
		t.Errorf("probe did not fail closed after swap to new inode (viaPath=%v locked=%v swapped=%v)", viaPath, locked, swapped)
	}
}

func testPathProbeSwappedToSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap-path.ab12.partial.json")
	lockPath := CheckpointLockPath(path)
	target := filepath.Join(dir, "unlocked-target.txt")
	for _, p := range []string{path, lockPath, target} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var swapped bool
	var symErr error
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		swapped = true
		p := filepath.Join(dir, lockName)
		_ = os.Remove(p)
		symErr = os.Symlink(filepath.Base(target), p)
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	locked := CheckpointLocked(path)
	if symErr != nil && runtime.GOOS == "windows" {
		t.Skipf("symlinks unavailable on Windows without privilege: %v", symErr)
	}
	if symErr != nil {
		t.Fatalf("Symlink: %v", symErr)
	}
	if !swapped || !locked {
		t.Errorf("swapped=%v locked=%v, want true, true (fail-closed)", swapped, locked)
	}
}

func testPathProbeSwappedToDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap-path-dangling.ab12.partial.json")
	lockPath := CheckpointLockPath(path)
	for _, p := range []string{path, lockPath} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var swapped bool
	var symErr error
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		swapped = true
		p := filepath.Join(dir, lockName)
		_ = os.Remove(p)
		symErr = os.Symlink("nonexistent-target.txt", p)
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	locked := CheckpointLocked(path)
	if symErr != nil && runtime.GOOS == "windows" {
		t.Skipf("symlinks unavailable on Windows without privilege: %v", symErr)
	}
	if symErr != nil {
		t.Fatalf("Symlink: %v", symErr)
	}
	if !swapped || !locked {
		t.Errorf("swapped=%v locked=%v, want true, true (fail-closed)", swapped, locked)
	}
}

func testPathProbeRemovedBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap-path-gone.ab12.partial.json")
	lockPath := CheckpointLockPath(path)
	for _, p := range []string{path, lockPath} {
		if err := os.WriteFile(p, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var removed bool
	prev := probeBeforeOpenInRoot
	probeBeforeOpenInRoot = func(_ *os.Root, lockName string) {
		removed = true
		_ = os.Remove(filepath.Join(dir, lockName))
	}
	t.Cleanup(func() { probeBeforeOpenInRoot = prev })

	if !CheckpointLocked(path) || !removed {
		t.Errorf("CheckpointLocked did not fail closed after disappearance (removed=%v)", removed)
	}
}
