//go:build windows

package replay

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// lockFile locks f's first byte exclusively without waiting. The lock
// belongs to the handle, so a second open, even in the same process, is
// refused, as flock refuses it on unix.
func lockFile(f *os.File) (unlock func(), ok bool, err error) {
	h := windows.Handle(f.Fd())
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, new(windows.Overlapped)) }, true, nil
}

func preserveCheckpointMode(*os.Root, *os.File, fs.FileInfo) error { return nil }
func alignFileGroupWithDir(*os.Root, *os.File)                     {}
func shareCompanionWithGroup(*os.Root, *os.File) error             { return nil }
func companionAccessibleOnCreate(*os.Root, fs.FileInfo) bool       { return true }

func openExistingLockFileInRoot(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDWR, 0)
}

func openProbeFileInRoot(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDWR, 0)
}
