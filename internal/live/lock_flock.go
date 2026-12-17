//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package live

import (
	"os"

	"golang.org/x/sys/unix"
)

// canLock is whether this platform can tell a live run from an ended one.
const canLock = true

// lockFile takes flock's exclusive lock on f without blocking. flock, not
// fcntl's record locks: a record lock belongs to the process, so serve
// probing a run it started itself would always find it free.
func lockFile(f *os.File) (unlock func(), ok bool) {
	fd := int(f.Fd())
	if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, false
	}
	return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, true
}
