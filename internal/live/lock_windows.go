//go:build windows

package live

import (
	"os"

	"golang.org/x/sys/windows"
)

// canLock is whether this platform can tell a live run from an ended one.
const canLock = true

// lockFile locks f's first byte exclusively without waiting. The lock
// belongs to the handle, so a second open, even in the same process, is
// refused, as flock refuses it on unix.
func lockFile(f *os.File) (unlock func(), ok bool) {
	h := windows.Handle(f.Fd())
	if windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped)) != nil {
		return nil, false
	}
	return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, new(windows.Overlapped)) }, true
}
