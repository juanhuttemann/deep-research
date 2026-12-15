//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package replay

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"golang.org/x/sys/unix"
)

const (
	sharedHelperModeEnv = "DRSH_TEST_SHARED_MODE"
	sharedHelperPathEnv = "DRSH_TEST_SHARED_PATH"
	rewrittenTopicName  = "UpdatedByCreator"
)

func TestSharedDirHelperProcess(t *testing.T) {
	mode := os.Getenv(sharedHelperModeEnv)
	path := os.Getenv(sharedHelperPathEnv)
	if mode == "" || path == "" {
		return
	}
	switch mode {
	case "creator-hold":
		runCreatorHoldHelper(path)
	case "creator-new-save":
		runCreatorNewSaveHelper(path)
	case "creator-crash-before-share":
		runCreatorCrashBeforeShareHelper(path)
	case "creator-expect-save-err":
		runCreatorExpectSaveErrHelper(path)
	case "creator-expect-lock-err":
		runCreatorExpectLockErrHelper(path)
	case "creator-expect-chmod-err":
		runCreatorExpectChmodErrHelper(path)
	case "creator-chmod-eperm-world-read":
		runCreatorChmodEPERMWorldReadHelper(path)
	case "creator-expect-chown-err":
		runCreatorExpectChownErrHelper(path)
	case "creator-expect-link-err":
		runCreatorExpectLinkErrHelper(path)
	case "reader-load":
		runReaderLoadHelper(path)
	case "peer-contend":
		runPeerContendHelper(path)
	case "peer-recover":
		runPeerRecoverHelper(path)
	}
	os.Exit(0)
}

func runCreatorHoldHelper(path string) {
	unix.Umask(0o077)
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "creator LockExistingCheckpoint: %v\n", err)
		os.Exit(2)
	}
	tr, err := lk.Load()
	if err != nil {
		lk.Release()
		fmt.Fprintf(os.Stderr, "creator Load: %v\n", err)
		os.Exit(2)
	}
	rec := Record(&live{}, tr.Question, "standard", 0)
	rec.CheckpointWithLock(path, lk, nil)
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: rewrittenTopicName}}, PlanSettings{})
	_, _ = fmt.Fprintln(os.Stdout, "LOCKED")
	_, _ = bufio.NewReader(os.Stdin).ReadByte()
	rec.Close()
}

func runCreatorNewSaveHelper(path string) {
	unix.Umask(0o077)
	rec := Record(&live{}, "fresh", "standard", 0)
	rec.Checkpoint(path, nil)
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: rewrittenTopicName}}, PlanSettings{})
	rec.Close()
}

func runCreatorCrashBeforeShareHelper(path string) {
	unix.Umask(0o077)
	beforeCompanionShare = func(*os.Root, string, string) {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	_, _ = LockExistingCheckpoint(path)
	os.Exit(9)
}

func runCreatorExpectSaveErrHelper(path string) {
	unix.Umask(0o077)
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "creator LockExistingCheckpoint: %v\n", err)
		os.Exit(10)
	}
	var saveErr error
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk, func(e error) { saveErr = e })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: rewrittenTopicName}}, PlanSettings{})
	rec.Close()
	if saveErr == nil {
		fmt.Fprintln(os.Stderr, "creator save unexpectedly succeeded without preserving checkpoint group")
		os.Exit(11)
	}
}

func runCreatorExpectLockErrHelper(path string) {
	unix.Umask(0o077)
	if lk, err := LockExistingCheckpoint(path); err == nil {
		lk.Release()
		fmt.Fprintln(os.Stderr, "creator lock unexpectedly succeeded without establishing peer access")
		os.Exit(14)
	}
}

func runCreatorExpectChmodErrHelper(path string) {
	chmodFile = func(*os.File, os.FileMode) error { return syscall.EPERM }
	runCreatorExpectLockErrHelper(path)
}

// runCreatorChmodEPERMWorldReadHelper creates the companion under umask 0022
// (mode 0644) while chmod fails with EPERM, as on a vfat mount with
// dmask=0002,fmask=0022: other-read already grants peers access, so the lock
// must succeed.
func runCreatorChmodEPERMWorldReadHelper(path string) {
	unix.Umask(0o022)
	chmodFile = func(*os.File, os.FileMode) error { return syscall.EPERM }
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "creator lock failed with other-read companion and chmod EPERM: %v\n", err)
		os.Exit(15)
	}
	lk.Release()
}

func runCreatorExpectChownErrHelper(path string) {
	chownFile = func(*os.File, int, int) error { return syscall.EPERM }
	runCreatorExpectLockErrHelper(path)
}

func runCreatorExpectLinkErrHelper(path string) {
	linkLockFile = func(*os.Root, string, string) error { return errors.ErrUnsupported }
	runCreatorExpectLockErrHelper(path)
}

func runReaderLoadHelper(path string) {
	tr, err := Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reader Load: %v\n", err)
		os.Exit(12)
	}
	if len(tr.Plan) == 0 || tr.Plan[0].Name != "A" {
		fmt.Fprintf(os.Stderr, "reader saw unexpected plan: %+v\n", tr.Plan)
		os.Exit(13)
	}
}

func runPeerContendHelper(path string) {
	if !CheckpointLocked(path) {
		fmt.Fprintln(os.Stderr, "peer CheckpointLocked = false while creator holds lock")
		os.Exit(3)
	}
	if lk, err := LockExistingCheckpoint(path); !errors.Is(err, ErrCheckpointLocked) {
		if lk != nil {
			lk.Release()
		}
		fmt.Fprintf(os.Stderr, "peer LockExistingCheckpoint = %v, want ErrCheckpointLocked\n", err)
		os.Exit(4)
	}
}

func runPeerRecoverHelper(path string) {
	if CheckpointLocked(path) {
		fmt.Fprintln(os.Stderr, "peer CheckpointLocked = true after creator released")
		os.Exit(5)
	}
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "peer LockExistingCheckpoint after release: %v\n", err)
		os.Exit(6)
	}
	tr, err := lk.Load()
	if err != nil {
		lk.Release()
		fmt.Fprintf(os.Stderr, "peer Load: %v\n", err)
		os.Exit(7)
	}
	if len(tr.Plan) == 0 || tr.Plan[0].Name != rewrittenTopicName {
		lk.Release()
		fmt.Fprintf(os.Stderr, "peer loaded stale plan: %+v\n", tr.Plan)
		os.Exit(7)
	}
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk, nil)
	if err := rec.Discard(); err != nil {
		fmt.Fprintf(os.Stderr, "peer Discard: %v\n", err)
		os.Exit(8)
	}
}

func TestSharedDirectoryCompanionRecovery(t *testing.T) {
	t.Run("group-alignment-and-rewrite-under-restrictive-umask", testSharedDirGroupAlignment)
	t.Run("checkpoint-modes-preserved-under-umask-0077", testCheckpointModesUnderRestrictiveUmask)
	t.Run("rewrite-refuses-group-loss-on-chown-failure", testRewriteRefusesGroupLoss)
	t.Run("share-setup-failure-does-not-publish-private-companion", testShareSetupFailureDoesNotPublishCompanion)
	t.Run("chmod-eperm-tolerated-only-with-other-read", testChmodEPERMToleratedWithOtherRead)
	t.Run("crash-before-share-leaves-checkpoint-recoverable", testCrashBeforeShareRecoverable)
	t.Run("readonly-companion-probe-resume-discard", testReadOnlyCompanionRecovery)
	t.Run("second-account-different-effective-group", testSecondAccountSharedDirRecovery)
}

func testSharedDirGroupAlignment(t *testing.T) {
	altGid, ok := distinctSupplementaryGroup()
	if !ok {
		t.Skip("current test process has no supplementary group distinct from egid")
	}
	dir := t.TempDir()
	if err := os.Chown(dir, -1, altGid); err != nil {
		t.Skipf("cannot chown temp dir to supplementary group %d: %v", altGid, err)
	}
	// Explicitly omit setgid to exercise Linux's non-setgid shared-dir behavior.
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	path := writeSampleCheckpoint(t, dir, "shared-group.ab12.partial.json")
	if err := os.Chown(path, -1, altGid); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	release := startSharedHelperHold(t, os.Args[0], path, nil)
	defer release()

	assertFileGroupAndPerm(t, CheckpointLockPath(path), altGid, 0o060, 0o060)
	assertFileGroupAndPerm(t, path, altGid, 0o777, 0o640)
	if !CheckpointLocked(path) {
		t.Fatal("CheckpointLocked = false while helper holds lock")
	}
	release()
	if CheckpointLocked(path) {
		t.Fatal("CheckpointLocked = true after helper released")
	}
	tr, err := Load(path)
	if err != nil || len(tr.Plan) == 0 || tr.Plan[0].Name != rewrittenTopicName {
		t.Fatalf("Load after rewrite = %+v, %v; want %q", tr, err, rewrittenTopicName)
	}
}

func assertFileGroupAndPerm(t *testing.T, path string, wantGid int, mask, wantPerm os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", filepath.Base(path), err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("Stat_t unavailable")
	}
	if int(st.Gid) != wantGid {
		t.Errorf("%s gid = %d, want %d", filepath.Base(path), st.Gid, wantGid)
	}
	if got := fi.Mode().Perm() & mask; got != wantPerm {
		t.Errorf("%s perm & %#o = %#o (full %#o), want %#o", filepath.Base(path), mask, got, fi.Mode().Perm(), wantPerm)
	}
}

func testCheckpointModesUnderRestrictiveUmask(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "fresh.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-new-save", fresh, nil)
	fi, err := os.Stat(fresh)
	if err != nil {
		t.Fatalf("Stat fresh checkpoint: %v", err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("new checkpoint mode under umask 0077 = %#o, want 0644", fi.Mode().Perm())
	}

	existing := writeSampleCheckpoint(t, dir, "existing.ab12.partial.json")
	if err := os.Chmod(existing, 0o640); err != nil {
		t.Fatal(err)
	}
	release := startSharedHelperHold(t, os.Args[0], existing, nil)
	release()
	fi, err = os.Stat(existing)
	if err != nil {
		t.Fatalf("Stat rewritten checkpoint: %v", err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("rewritten checkpoint mode under umask 0077 = %#o, want 0640", fi.Mode().Perm())
	}
}

func testRewriteRefusesGroupLoss(t *testing.T) {
	altGid, ok := distinctSupplementaryGroup()
	if !ok {
		t.Skip("current test process has no supplementary group distinct from egid")
	}
	dir := t.TempDir()
	// 0640 checkpoint owned by altGid (group-only read access): if Chown to
	// altGid fails with EPERM, writeAtomic must keep the previous checkpoint
	// untouched and surface the error rather than revoking altGid's read access.
	path := writeSampleCheckpoint(t, dir, "ro-group.ab12.partial.json")
	if err := os.Chown(path, -1, altGid); err != nil {
		t.Skipf("cannot chown checkpoint to supplementary group %d: %v", altGid, err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	origBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	prevChown := chownFile
	chownFile = func(*os.File, int, int) error { return syscall.EPERM }
	t.Cleanup(func() { chownFile = prevChown })

	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	var saveErr error
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk, func(e error) { saveErr = e })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: rewrittenTopicName}}, PlanSettings{})
	rec.Close()

	if !errors.Is(saveErr, syscall.EPERM) {
		t.Fatalf("saveErr = %v, want EPERM when group-only read access cannot be preserved", saveErr)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(origBytes) {
		t.Fatalf("checkpoint modified after group-preservation failure: %q, %v", got, err)
	}
	assertFileGroupAndPerm(t, path, altGid, 0o777, 0o640)

	// Contrast: a 0644 checkpoint (other already has read) still succeeds even
	// when Chown to the prior group fails, because no reader loses access.
	worldPath := writeSampleCheckpoint(t, dir, "world-read.ab12.partial.json")
	if err := os.Chown(worldPath, -1, altGid); err != nil {
		t.Fatal(err)
	}
	lk2, err := LockExistingCheckpoint(worldPath)
	if err != nil {
		t.Fatal(err)
	}
	var worldErr error
	rec2 := Record(&live{}, "shared", "standard", 0)
	rec2.CheckpointWithLock(worldPath, lk2, func(e error) { worldErr = e })
	rec2.SetPlan([]agent.SubTopic{{ID: "1", Name: rewrittenTopicName}}, PlanSettings{})
	rec2.Close()
	if worldErr != nil {
		t.Fatalf("0644 checkpoint rewrite failed when Chown returned EPERM: %v", worldErr)
	}
}

func testShareSetupFailureDoesNotPublishCompanion(t *testing.T) {
	// 1. Chmod failure under umask 0077 in a group-writable directory must not
	// publish a 0600 companion; the checkpoint stays visible and recoverable.
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	path := writeSampleCheckpoint(t, dir, "chmod-fail.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-expect-chmod-err", path, nil)
	assertUnpublishedAndRecoverable(t, dir, path)

	// 2. Chown failure under umask 0077 in a non-setgid directory whose group
	// differs from the creator's primary group must not publish a 0600 companion.
	altGid, ok := distinctSupplementaryGroup()
	if !ok {
		return
	}
	dir2 := t.TempDir()
	if err := os.Chown(dir2, -1, altGid); err != nil {
		return
	}
	if err := os.Chmod(dir2, 0o775); err != nil {
		t.Fatal(err)
	}
	path2 := writeSampleCheckpoint(t, dir2, "chown-fail.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-expect-chown-err", path2, nil)
	assertUnpublishedAndRecoverable(t, dir2, path2)

	// 3. Hard-link failure under umask 0077 in a group-writable directory must
	// refuse the O_CREATE|O_EXCL fallback rather than opening a crash window
	// that could publish a private 0600 companion.
	dir3 := t.TempDir()
	if err := os.Chmod(dir3, 0o775); err != nil {
		t.Fatal(err)
	}
	path3 := writeSampleCheckpoint(t, dir3, "link-fail-0077.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-expect-link-err", path3, nil)
	assertUnpublishedAndRecoverable(t, dir3, path3)
}

// testChmodEPERMToleratedWithOtherRead pins that a group-writable directory
// whose filesystem rejects chmod (vfat with dmask=0002,fmask=0022) still gets
// a companion lock when the file is created 0644, while a 0600 companion
// under umask 0077 is still refused rather than published private.
func testChmodEPERMToleratedWithOtherRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	path := writeSampleCheckpoint(t, dir, "chmod-eperm-0644.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-chmod-eperm-world-read", path, nil)
	fi, err := os.Stat(CheckpointLockPath(path))
	if err != nil {
		t.Fatalf("companion not published with other-read and chmod EPERM: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o644 {
		t.Errorf("companion mode = %#o, want 0644 (chmod failed, umask 0022)", got)
	}
	if CheckpointLocked(path) {
		t.Fatal("checkpoint still locked after the creator released it")
	}

	dir2 := t.TempDir()
	if err := os.Chmod(dir2, 0o775); err != nil {
		t.Fatal(err)
	}
	path2 := writeSampleCheckpoint(t, dir2, "chmod-eperm-0600.ab12.partial.json")
	runSharedHelperCheck(t, os.Args[0], "creator-expect-chmod-err", path2, nil)
	assertUnpublishedAndRecoverable(t, dir2, path2)
}

func assertUnpublishedAndRecoverable(t *testing.T, dir, path string) {
	t.Helper()
	if _, err := os.Stat(CheckpointLockPath(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private companion published after setup failure: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind after setup failure: %s", e.Name())
		}
	}
	if CheckpointLocked(path) {
		t.Fatal("checkpoint hidden after failed companion setup")
	}
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("recovery LockExistingCheckpoint: %v", err)
	}
	if _, err := lk.Load(); err != nil {
		lk.Release()
		t.Fatalf("recovery Load: %v", err)
	}
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk, nil)
	if err := rec.Discard(); err != nil {
		t.Fatalf("recovery Discard: %v", err)
	}
}

func testCrashBeforeShareRecoverable(t *testing.T) {
	dir := t.TempDir()
	name := "crash-init.ab12.partial.json"
	path := writeSampleCheckpoint(t, dir, name)

	runSharedHelperExpectKilled(t, os.Args[0], "creator-crash-before-share", path, nil)
	if _, err := os.Stat(CheckpointLockPath(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("companion lock became visible before permission setup: Stat = %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if CheckpointLocked(path) || CheckpointLockedInRoot(root, name) {
		t.Fatal("checkpoint hidden after crash before companion permission setup")
	}
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("LockExistingCheckpoint after crash: %v", err)
	}
	if _, err := lk.Load(); err != nil {
		lk.Release()
		t.Fatalf("Load after crash: %v", err)
	}
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk, nil)
	if err := rec.Discard(); err != nil {
		t.Fatalf("Discard after crash: %v", err)
	}
}

func testReadOnlyCompanionRecovery(t *testing.T) {
	dir := t.TempDir()
	name := "readonly-peer.ab12.partial.json"
	path := writeSampleCheckpoint(t, dir, name)
	lk, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("LockExistingCheckpoint: %v", err)
	}
	lockPath := CheckpointLockPath(path)
	t.Cleanup(func() {
		lk.Release()
		_ = os.Chmod(lockPath, 0o644)
	})
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	// Mode 0444 forces O_RDWR to fail with EACCES on non-root Unix, exercising
	// the exact permission path a peer account hits on an owner-writable file.
	if err := os.Chmod(lockPath, 0o444); err != nil {
		t.Fatal(err)
	}
	if !CheckpointLocked(path) || !CheckpointLockedInRoot(root, name) {
		t.Fatal("read-only probe missed active lock while held")
	}
	if _, err := LockExistingCheckpoint(path); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("LockExistingCheckpoint on 0444 locked companion = %v, want ErrCheckpointLocked", err)
	}
	if _, err := LockCheckpointInRoot(root, name); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("LockCheckpointInRoot on 0444 locked companion = %v, want ErrCheckpointLocked", err)
	}
	lk.Release()
	assertReadOnlyUnlockedRecovery(t, root, name, path, lockPath)
}

func assertReadOnlyUnlockedRecovery(t *testing.T, root *os.Root, name, path, lockPath string) {
	t.Helper()
	if CheckpointLocked(path) || CheckpointLockedInRoot(root, name) {
		t.Fatal("read-only probe reported locked after owner released")
	}
	lk2, err := LockExistingCheckpoint(path)
	if err != nil {
		t.Fatalf("LockExistingCheckpoint on 0444 unlocked companion: %v", err)
	}
	if _, err := lk2.Load(); err != nil {
		lk2.Release()
		t.Fatalf("Load via read-only locked companion: %v", err)
	}
	rec := Record(&live{}, "shared", "standard", 0)
	rec.CheckpointWithLock(path, lk2, nil)
	if err := rec.Discard(); err != nil {
		t.Fatalf("Discard with 0444 companion: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("checkpoint remains after Discard: %v", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("0444 companion remains after Discard: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := os.WriteFile(lockPath, nil, 0o000); err != nil {
			t.Fatal(err)
		}
		if !CheckpointLocked(path) || !CheckpointLockedInRoot(root, name) {
			t.Fatal("mode 0000 companion failed open, want fail-closed (true)")
		}
	}
}

func testSecondAccountSharedDirRecovery(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root (CAP_SETUID/CAP_SETGID) to run a second UID/GID credential")
	}
	const sharedGID = 2000
	base, dir := setupSharedRootDir(t, sharedGID)
	creatorCred := &syscall.Credential{Uid: 1001, Gid: 1001, Groups: []uint32{sharedGID}}
	peerCred := &syscall.Credential{Uid: 1002, Gid: 1002, Groups: []uint32{sharedGID}}
	bin := copyTestBinary(t, base)

	// 1. Creator loads and rewrites the checkpoint under umask 0077; peer sees
	// omission while locked, then loads the rewritten checkpoint and discards.
	path := seedSharedCheckpoint(t, dir, "peer-account.ab12.partial.json", sharedGID)
	release := startSharedHelperHold(t, bin, path, creatorCred)
	defer release()
	runSharedHelperCheck(t, bin, "peer-contend", path, peerCred)
	release()
	runSharedHelperCheck(t, bin, "peer-recover", path, peerCred)

	// 2. Creator crashes before companion permission setup under umask 0077;
	// peer still sees the legacy checkpoint as stopped and can recover it.
	crashPath := seedSharedCheckpoint(t, dir, "peer-crash.ab12.partial.json", sharedGID)
	runSharedHelperExpectKilled(t, bin, "creator-crash-before-share", crashPath, creatorCred)
	if _, err := os.Stat(CheckpointLockPath(crashPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("companion became visible before permission setup: %v", err)
	}
	release2 := startSharedHelperHold(t, bin, crashPath, peerCred)
	release2()
	runSharedHelperCheck(t, bin, "peer-recover", crashPath, peerCred)

	// 3. Admin assigns a 0640 checkpoint to a read-only group distinct from
	// the reports directory group; owner (in sharedGID only, not readOnlyGID)
	// cannot silently revoke readOnlyGID's access on save, and a reader in
	// readOnlyGID retains read access.
	const readOnlyGID = 3000
	roPath := writeSampleCheckpoint(t, dir, "ro-group-cred.ab12.partial.json")
	if err := os.Chown(roPath, 1001, readOnlyGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roPath, 0o640); err != nil {
		t.Fatal(err)
	}
	readerCred := &syscall.Credential{Uid: 1003, Gid: 1003, Groups: []uint32{readOnlyGID}}
	runSharedHelperCheck(t, bin, "creator-expect-save-err", roPath, creatorCred)
	assertFileGroupAndPerm(t, roPath, readOnlyGID, 0o777, 0o640)
	runSharedHelperCheck(t, bin, "reader-load", roPath, readerCred)

	// 4. Owner of a non-setgid 0775 reports directory who lost membership in
	// sharedGID runs under umask 0077: companion setup fails without publishing
	// a 0600 companion, and peer in sharedGID can still see and recover it.
	if err := os.Chown(dir, 1001, sharedGID); err != nil {
		t.Fatal(err)
	}
	exMemberCred := &syscall.Credential{Uid: 1001, Gid: 1001}
	exPath := seedSharedCheckpoint(t, dir, "ex-member.ab12.partial.json", sharedGID)
	runSharedHelperCheck(t, bin, "creator-expect-lock-err", exPath, exMemberCred)
	if _, err := os.Stat(CheckpointLockPath(exPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private companion published by non-member owner: %v", err)
	}
	release3 := startSharedHelperHold(t, bin, exPath, peerCred)
	release3()
	runSharedHelperCheck(t, bin, "peer-recover", exPath, peerCred)
}

func setupSharedRootDir(t *testing.T, sharedGID int) (base, dir string) {
	t.Helper()
	base, err := os.MkdirTemp("", "drsh-shared-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(base, "reports")
	if err := os.Mkdir(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, 0, sharedGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	return base, dir
}

func seedSharedCheckpoint(t *testing.T, dir, name string, sharedGID int) string {
	t.Helper()
	path := writeSampleCheckpoint(t, dir, name)
	if err := os.Chown(path, 0, sharedGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func copyTestBinary(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "replay.test")
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func distinctSupplementaryGroup() (int, bool) {
	groups, err := os.Getgroups()
	if err != nil {
		return 0, false
	}
	egid := os.Getegid()
	for _, g := range groups {
		if g != egid && g != 65534 {
			return g, true
		}
	}
	return 0, false
}

func writeSampleCheckpoint(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	body := `{"version":1,"question":"shared","plan":[{"id":"1","name":"A"}]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func startSharedHelperHold(t *testing.T, bin, path string, cred *syscall.Credential) func() {
	t.Helper()
	cmd := exec.Command(bin, "-test.run=^TestSharedDirHelperProcess$")
	cmd.Env = append(os.Environ(), sharedHelperModeEnv+"=creator-hold", sharedHelperPathEnv+"="+path)
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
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
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "LOCKED" {
		_ = stdin.Close()
		_ = cmd.Wait()
		t.Fatalf("helper failed to acquire lock: %q (%v)", line, err)
	}
	done := false
	return func() {
		if done {
			return
		}
		done = true
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("creator helper wait: %v", err)
		}
	}
}

func runSharedHelperCheck(t *testing.T, bin, mode, path string, cred *syscall.Credential) {
	t.Helper()
	cmd := exec.Command(bin, "-test.run=^TestSharedDirHelperProcess$")
	cmd.Env = append(os.Environ(), sharedHelperModeEnv+"="+mode, sharedHelperPathEnv+"="+path)
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper %s failed: %v\n%s", mode, err, out)
	}
}

func runSharedHelperExpectKilled(t *testing.T, bin, mode, path string, cred *syscall.Credential) {
	t.Helper()
	cmd := exec.Command(bin, "-test.run=^TestSharedDirHelperProcess$")
	cmd.Env = append(os.Environ(), sharedHelperModeEnv+"="+mode, sharedHelperPathEnv+"="+path)
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("helper %s = %v, want ExitError from SIGKILL", mode, err)
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("helper %s wait status = %v, want SIGKILL", mode, exitErr)
	}
}
