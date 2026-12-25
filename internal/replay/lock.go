package replay

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrCheckpointLocked is returned when trying to resume or discard a checkpoint
// whose lock is held by an active run.
var ErrCheckpointLocked = errors.New("checkpoint is in use by an active run")

// ErrCheckpointSymlink is returned when a checkpoint path is a symbolic link
// rather than a regular file.
var ErrCheckpointSymlink = errors.New("checkpoint must be a regular file, not a symlink")

// Test seams for deterministic interleaving tests.
var (
	lockExistingBeforeAcquire func(root *os.Root, name string)
	lockExistingBeforeCleanup func(root *os.Root, name string)
	beforeLockAfterOpen       func(root *os.Root, lockName string)
	beforeCompanionShare      func(root *os.Root, lockName, tmpName string)
	probeBeforeOpenInRoot     func(root *os.Root, lockName string)
	linkLockFile              = func(root *os.Root, tmp, lockName string) error { return root.Link(tmp, lockName) }
)

var errCompanionChanged = errors.New("companion lock changed during open")

// CheckpointLock holds the OS file lock for an active checkpoint until Release
// is called (or the process exits). It also retains an open os.Root for the
// checkpoint's parent directory so reads, atomic saves, existence checks, and
// discard stay bound to that directory inode even if the path is renamed or
// replaced on disk.
type CheckpointLock struct {
	root     *os.Root
	ownsRoot bool
	name     string
	f        *os.File
	unlock   func()
}

// RootBound reports whether l is bound to an open os.Root directory handle.
func (l *CheckpointLock) RootBound() bool {
	return l != nil && l.root != nil && l.name != ""
}

// Load reads and parses the checkpoint bound to l's open os.Root.
func (l *CheckpointLock) Load() (*Trace, error) {
	if !l.RootBound() {
		return nil, errors.New("checkpoint lock is not bound to a root")
	}
	if err := checkRegularCheckpoint(l.root, l.name); err != nil {
		return nil, err
	}
	b, err := l.root.ReadFile(l.name)
	if err != nil {
		return nil, err
	}
	return parseTrace(b, l.name)
}

func checkRegularCheckpoint(root *os.Root, name string) error {
	fi, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", name, ErrCheckpointSymlink)
	}
	return nil
}

func (l *CheckpointLock) exists() bool {
	if !l.RootBound() {
		return false
	}
	_, err := l.root.Stat(l.name)
	return err == nil
}

func (l *CheckpointLock) pathMatches(path string) bool {
	if !l.RootBound() {
		return true
	}
	a, err := l.root.Lstat(l.name)
	if err != nil {
		return false
	}
	b, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
}

// ServedRoot returns the externally-owned os.Root bound to l (such as
// drsh serve's open reports root), or nil for CLI-owned locks.
func (l *CheckpointLock) ServedRoot() *os.Root {
	if !l.RootBound() || l.ownsRoot {
		return nil
	}
	return l.root
}

func (l *CheckpointLock) writeAtomic(b []byte) error {
	existing, existErr := l.root.Lstat(l.name)
	f, tmp, err := createTempInRoot(l.root, l.name, 0o644)
	if err != nil {
		return err
	}
	if existErr == nil {
		err = preserveCheckpointMode(l.root, f, existing)
	} else {
		// Match prior writeAtomic behavior: new checkpoints stay readable
		// across a shared directory even under a restrictive umask.
		_ = f.Chmod(0o644)
		alignFileGroupWithDir(l.root, f)
	}
	if err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = l.root.Rename(tmp, l.name)
	}
	if err != nil {
		_ = l.root.Remove(tmp)
	}
	return err
}

func createTempInRoot(root *os.Root, prefix string, perm os.FileMode) (*os.File, string, error) {
	var buf [8]byte
	for range 32 {
		_, _ = rand.Read(buf[:])
		tmp := prefix + "." + hex.EncodeToString(buf[:]) + ".tmp"
		f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
		if err == nil {
			return f, tmp, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", errors.New("could not create temporary file in root")
}

// Discard deletes the checkpoint and its companion lock file, and lets the
// lock go: whether or not the delete worked, l is done with.
func (l *CheckpointLock) Discard() error {
	root, name, owns := l.root, l.name, l.ownsRoot
	// Keep root open until after the companion lock file is removed.
	l.ownsRoot = false
	err := root.Remove(name)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err == nil {
		removeCompanionLock(root, CheckpointLockName(name), l.Release)
	} else {
		l.Release()
	}
	if owns {
		_ = root.Close()
	}
	return err
}

// removeCompanionLock unlinks lockName while the caller still holds the OS
// lock, then releases the lock. Both Unix (flock) and Windows (Go's
// os.Root.OpenFile sets FILE_SHARE_DELETE and os.Root.Remove uses POSIX delete
// semantics) support unlinking while open, so cleanup can never unlink a
// companion acquired by a successor; LockCheckpointInRoot verifies
// sameOpenFile under the lock so a waiter that opened the unlinked file
// retries on a fresh entry.
func removeCompanionLock(root *os.Root, lockName string, release func()) {
	_ = root.Remove(lockName)
	release()
}

// ReleaseAndRemoveLock removes the companion lock file while holding the OS
// lock and releases the lock without touching the checkpoint file itself.
func (l *CheckpointLock) ReleaseAndRemoveLock() {
	if l == nil {
		return
	}
	root, name, owns := l.root, l.name, l.ownsRoot
	l.ownsRoot = false
	if root != nil && name != "" {
		removeCompanionLock(root, CheckpointLockName(name), l.Release)
	} else {
		l.Release()
	}
	if owns && root != nil {
		_ = root.Close()
	}
}

// Release drops the OS lock without deleting the lock file: deleting a lock
// file while the checkpoint stays on disk would let two processes lock two
// different inodes of that name.
func (l *CheckpointLock) Release() {
	if l == nil {
		return
	}
	if l.unlock != nil {
		l.unlock()
		l.unlock = nil
	}
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	if l.ownsRoot && l.root != nil {
		_ = l.root.Close()
		l.root = nil
		l.ownsRoot = false
	}
}

// CheckpointLockName is the hidden companion lock filename for a bare
// checkpoint filename inside a reports directory. A companion file is used
// because the checkpoint itself is replaced by atomic rename on every save,
// which would orphan a unix flock on the old inode and fail rename over an
// open handle on Windows.
func CheckpointLockName(name string) string {
	if name == "" {
		return ""
	}
	return "." + name + ".lock"
}

// LockCheckpoint acquires an exclusive non-blocking OS lock for checkpoint,
// retaining an open os.Root for its parent directory. Returns an error wrapping
// ErrCheckpointLocked when another active run holds it.
func LockCheckpoint(checkpoint string) (*CheckpointLock, error) {
	if checkpoint == "" {
		return nil, errors.New("empty checkpoint path")
	}
	root, err := os.OpenRoot(filepath.Dir(checkpoint))
	if err != nil {
		return nil, err
	}
	lk, err := LockCheckpointInRoot(root, filepath.Base(checkpoint))
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	lk.ownsRoot = true
	return lk, nil
}

// LockExistingCheckpoint acquires an exclusive non-blocking OS lock for
// checkpoint only if checkpoint already exists as a regular file in its parent
// directory, binding stat, lock, load, saves, and discard to that directory's
// os.Root.
func LockExistingCheckpoint(checkpoint string) (*CheckpointLock, error) {
	if checkpoint == "" {
		return nil, errors.New("empty checkpoint path")
	}
	root, err := os.OpenRoot(filepath.Dir(checkpoint))
	if err != nil {
		return nil, err
	}
	name := filepath.Base(checkpoint)
	if err := checkRegularCheckpoint(root, name); err != nil {
		_ = root.Close()
		return nil, err
	}
	if lockExistingBeforeAcquire != nil {
		lockExistingBeforeAcquire(root, name)
	}
	lk, err := LockCheckpointInRoot(root, name)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	lk.ownsRoot = true
	// Revalidate under the lock in case a concurrent discard removed the
	// checkpoint between the initial check and lock acquisition. Clean up only
	// the companion lock file (never the checkpoint name itself) on ErrNotExist.
	if err := checkRegularCheckpoint(root, name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if lockExistingBeforeCleanup != nil {
				lockExistingBeforeCleanup(root, name)
			}
			lk.ReleaseAndRemoveLock()
		} else {
			lk.Release()
		}
		return nil, err
	}
	return lk, nil
}

// LockCheckpointInRoot acquires an exclusive non-blocking OS lock for a bare
// checkpoint filename inside root, ensuring lock and checkpoint operations
// target the exact directory inode root holds even if its path is replaced on
// disk. It verifies under the lock that the locked file descriptor still
// corresponds to lockName's current directory entry so an unlink race can never
// let two callers hold locks on different inodes.
func LockCheckpointInRoot(root *os.Root, name string) (*CheckpointLock, error) {
	lockName := CheckpointLockName(name)
	if root == nil || lockName == "" {
		return nil, errors.New("empty checkpoint root or name")
	}
	for range 16 {
		f, err := openOrCreateLockFileInRoot(root, lockName)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errCompanionChanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if beforeLockAfterOpen != nil {
			beforeLockAfterOpen(root, lockName)
		}
		lk, err := acquireLockFile(f, name)
		if err != nil {
			return nil, err
		}
		if sameOpenFile(root, lockName, f) {
			lk.root, lk.name = root, name
			return lk, nil
		}
		lk.Release()
	}
	return nil, fmt.Errorf("%s: %w", name, ErrCheckpointLocked)
}

// openOrCreateLockFileInRoot validates and opens an existing regular companion
// lock file, or publishes a new one whose shared group/permissions are set
// before it becomes visible at lockName.
func openOrCreateLockFileInRoot(root *os.Root, lockName string) (*os.File, error) {
	if _, err := checkRegularCompanion(root, lockName); err == nil {
		return openExistingVerifiedLockFile(root, lockName)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return createPublishedLockFileInRoot(root, lockName)
}

// createPublishedLockFileInRoot creates a temporary companion file, sets its
// shared group and permissions BEFORE linking it at lockName via root.Link,
// and removes the temp name. A crash before permission setup leaves no private
// lockName behind, and root.Link never overwrites an existing entry or follows
// a symlink. On filesystems without hard-link support (such as FAT32/exFAT),
// it falls back to O_CREATE|O_EXCL only when a freshly created file already
// grants peer access without post-create Chown/Chmod, preserving crash safety.
func createPublishedLockFileInRoot(root *os.Root, lockName string) (*os.File, error) {
	f, tmp, err := createTempInRoot(root, lockName, 0o666)
	if err != nil {
		return nil, err
	}
	initialInfo, statErr := f.Stat()
	if beforeCompanionShare != nil {
		beforeCompanionShare(root, lockName, tmp)
	}
	if err := shareCompanionWithGroup(root, f); err != nil {
		_ = f.Close()
		_ = root.Remove(tmp)
		return nil, err
	}
	linkErr := linkLockFile(root, tmp, lockName)
	_ = root.Remove(tmp)
	if linkErr == nil {
		return f, nil
	}
	_ = f.Close()
	if errors.Is(linkErr, fs.ErrExist) {
		return openExistingVerifiedLockFile(root, lockName)
	}
	if statErr != nil || !companionAccessibleOnCreate(root, initialInfo) {
		return nil, linkErr
	}
	return openCreateExclFallback(root, lockName)
}

func openCreateExclFallback(root *os.Root, lockName string) (*os.File, error) {
	f, err := root.OpenFile(lockName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o666)
	if err == nil {
		_ = shareCompanionWithGroup(root, f)
		return f, nil
	}
	if errors.Is(err, fs.ErrExist) {
		return openExistingVerifiedLockFile(root, lockName)
	}
	return nil, err
}

func checkRegularCompanion(root *os.Root, lockName string) (fs.FileInfo, error) {
	fi, err := root.Lstat(lockName)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: companion lock must be a regular file", lockName)
	}
	return fi, nil
}

// openExistingVerifiedLockFile opens an existing regular companion lock file
// inside root and verifies that the opened descriptor still matches lockName's
// current regular (non-symlink) directory entry, rejecting any mid-open swap
// (including an in-root symlink followed by os.Root.OpenFile).
func openExistingVerifiedLockFile(root *os.Root, lockName string) (*os.File, error) {
	before, err := checkRegularCompanion(root, lockName)
	if err != nil {
		return nil, err
	}
	f, err := openExistingLockFileInRoot(root, lockName)
	if err != nil {
		return nil, err
	}
	if verifiedRegularOpenInRoot(root, lockName, before, f) {
		return f, nil
	}
	_ = f.Close()
	if _, err := checkRegularCompanion(root, lockName); err != nil {
		return nil, err
	}
	return nil, errCompanionChanged
}

func verifiedRegularOpenInRoot(root *os.Root, lockName string, before fs.FileInfo, f *os.File) bool {
	fdInfo, err := f.Stat()
	if err != nil || !fdInfo.Mode().IsRegular() || !os.SameFile(before, fdInfo) {
		return false
	}
	pathInfo, err := root.Lstat(lockName)
	if err != nil || pathInfo.Mode()&fs.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() {
		return false
	}
	return os.SameFile(fdInfo, pathInfo)
}

func sameOpenFile(root *os.Root, name string, f *os.File) bool {
	fdInfo, err := f.Stat()
	if err != nil || !fdInfo.Mode().IsRegular() {
		return false
	}
	pathInfo, err := root.Lstat(name)
	if err != nil || pathInfo.Mode()&fs.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() {
		return false
	}
	return os.SameFile(fdInfo, pathInfo)
}

func acquireLockFile(f *os.File, label string) (*CheckpointLock, error) {
	unlock, ok, err := lockFile(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !ok {
		_ = f.Close()
		return nil, fmt.Errorf("%s: %w", label, ErrCheckpointLocked)
	}
	return &CheckpointLock{f: f, unlock: unlock}, nil
}

// CheckpointLocked reports whether an active run holds the lock for checkpoint,
// or whether its lock state cannot be determined. It opens checkpoint's parent
// directory as an os.Root and delegates to CheckpointLockedInRoot so both
// terminal and web probes use handle-backed identity checks and Windows
// FILE_SHARE_DELETE semantics.
func CheckpointLocked(checkpoint string) bool {
	if checkpoint == "" {
		return false
	}
	root, err := os.OpenRoot(filepath.Dir(checkpoint))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	defer func() { _ = root.Close() }()
	return CheckpointLockedInRoot(root, filepath.Base(checkpoint))
}

// CheckpointLockedInRoot reports whether an active run holds the lock for a
// bare checkpoint filename inside root, failing closed on unreadable, swapped,
// or non-regular companions or failed probes without creating a lock file.
func CheckpointLockedInRoot(root *os.Root, name string) bool {
	lockName := CheckpointLockName(name)
	if root == nil || lockName == "" {
		return false
	}
	before, err := root.Lstat(lockName)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	if before.Mode()&fs.ModeSymlink != 0 || !before.Mode().IsRegular() {
		return true
	}
	if probeBeforeOpenInRoot != nil {
		probeBeforeOpenInRoot(root, lockName)
	}
	f, err := openProbeFileInRoot(root, lockName)
	if err != nil {
		// Lstat already observed a companion; any open failure (including
		// ENOENT from disappearance or a dangling in-root symlink) is indeterminate.
		return true
	}
	if !verifiedRegularOpenInRoot(root, lockName, before, f) {
		_ = f.Close()
		return true
	}
	return probeLockFileVerified(f, func() bool {
		return verifiedRegularOpenInRoot(root, lockName, before, f)
	})
}

func probeLockFileVerified(f *os.File, stillSame func() bool) bool {
	defer func() { _ = f.Close() }()
	unlock, ok, err := lockFile(f)
	if err != nil || !ok {
		return true
	}
	same := stillSame()
	unlock()
	return !same
}
