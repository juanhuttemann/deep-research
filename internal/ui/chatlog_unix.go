//go:build unix

package ui

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// openNoFollow opens the file log, a bare name in root, and fails when that
// is a symlink. os.Root follows one that stays in it, whatever flags it is
// given, so this opens under root's directory itself. It does not wait for a
// named pipe's other end either; for a regular file that changes nothing.
func openNoFollow(root *os.Root, log string, flag int) (*os.File, error) {
	if log != filepath.Base(log) {
		return nil, &fs.PathError{Op: "open", Path: log, Err: fs.ErrInvalid}
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	for {
		fd, err := unix.Openat(int(dir.Fd()), log, flag|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: log, Err: err}
		}
		return os.NewFile(uintptr(fd), filepath.Join(root.Name(), log)), nil
	}
}

// flockChat is tryLockChat by flock, as fcntl's locks would let two opens in
// one process both have it. ENOLCK is a lock that failed, not a disk without
// them: the system gives it when it has run out of locks too.
func flockChat(f *os.File) (unlock func(), err error) { return flock(f, false) }

// flock takes the system's lock on f without waiting: one shared with others
// that share it, or one nothing else holds.
func flock(f *os.File, shared bool) (unlock func(), err error) {
	fd, how := int(f.Fd()), unix.LOCK_EX
	if shared {
		how = unix.LOCK_SH
	}
	switch err := unix.Flock(fd, how|unix.LOCK_NB); err {
	case nil:
		return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, nil
	case unix.EWOULDBLOCK, unix.EINTR:
		return nil, errChatLocked
	default:
		return nil, err
	}
}
