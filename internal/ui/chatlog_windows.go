package ui

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// openNoFollow opens the file log in root. A symlink there is opened itself,
// not what it leads to: the caller, which checks that it has the file it
// looked at, then refuses it.
func openNoFollow(root *os.Root, log string, flag int) (*os.File, error) {
	return root.OpenFile(log, flag|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// flockChat is tryLockChat by LockFileEx. Its lock stops others reading what
// it covers, so it covers a byte no log reaches.
func flockChat(f *os.File) (unlock func(), err error) {
	h, at := windows.Handle(f.Fd()), windows.Overlapped{OffsetHigh: 1 << 30}
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &at)
	switch {
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return nil, errChatLocked
	case errors.Is(err, windows.ERROR_INVALID_FUNCTION): // a disk without locks
		return nil, errors.ErrUnsupported
	case err != nil:
		return nil, err
	}
	return func() {
		at := windows.Overlapped{OffsetHigh: 1 << 30}
		_ = windows.UnlockFileEx(h, 0, 1, 0, &at)
	}, nil
}
