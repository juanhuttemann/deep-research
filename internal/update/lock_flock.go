//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package update

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockFile takes flock's exclusive lock on f without blocking. flock, not
// fcntl's record locks, because a record lock belongs to the process: two
// goroutines, or two opens in one process, would both get it.
func lockFile(f *os.File) (unlock func(), ok bool) {
	fd := int(f.Fd())
	if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, false
	}
	return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, true
}
