//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package replay

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	chownFile = func(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }
	chmodFile = func(f *os.File, mode os.FileMode) error { return f.Chmod(mode) }
)

// lockFile takes flock's exclusive lock on f without blocking. flock, not
// fcntl's record locks, because a record lock belongs to the process: two
// goroutines, or two opens in one process, would both get it.
func lockFile(f *os.File) (unlock func(), ok bool, err error) {
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, true, nil
}

// preserveCheckpointMode keeps an existing checkpoint's effective group and
// read permissions across atomic rename replacement, even when the writer runs
// under a restrictive umask such as 0077. If the existing checkpoint grants
// group-only access (not covered by other bits) to a group the writer cannot
// retain via Chown, it returns the permission error so writeAtomic keeps the
// previous checkpoint intact instead of silently revoking that group's access.
func preserveCheckpointMode(root *os.Root, f *os.File, existing fs.FileInfo) error {
	existingPerm := existing.Mode().Perm()
	groupOnly := ((existingPerm >> 3) &^ existingPerm) & 0o6
	if err := preserveCheckpointGroup(root, f, existing, groupOnly != 0); err != nil {
		return err
	}
	return f.Chmod(existingPerm | 0o600)
}

func preserveCheckpointGroup(root *os.Root, f *os.File, existing fs.FileInfo, requireGroup bool) error {
	existingSt, ok := existing.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	fileSt, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || fileSt.Gid == existingSt.Gid {
		return nil
	}
	if err := chownFile(f, -1, int(existingSt.Gid)); err != nil {
		if requireGroup {
			return fmt.Errorf("preserve checkpoint group %d: %w", existingSt.Gid, err)
		}
		alignFileGroupWithDir(root, f)
	}
	return nil
}

func alignFileGroupWithDir(root *os.Root, f *os.File) {
	dirInfo, err := root.Stat(".")
	if err != nil || dirInfo.Mode()&0o020 == 0 {
		return
	}
	dirSt, ok1 := dirInfo.Sys().(*syscall.Stat_t)
	fi, err := f.Stat()
	if err != nil {
		return
	}
	fileSt, ok2 := fi.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 || fileSt.Gid == dirSt.Gid {
		return
	}
	_ = f.Chown(-1, int(dirSt.Gid))
}

// shareCompanionWithGroup aligns a newly created companion lock file with a
// group-writable shared reports directory (even without setgid or under a
// restrictive umask) by setting its group to the directory's group and
// granting group read/write. Only called on a freshly created temporary file
// before it is linked at the companion name. If peer access cannot be
// established safely, it returns an error so the caller aborts without
// publishing a private companion.
func shareCompanionWithGroup(root *os.Root, f *os.File) error {
	dirInfo, err := root.Stat(".")
	if err != nil {
		return err
	}
	if dirInfo.Mode()&0o020 == 0 {
		return nil
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	dirSt, ok1 := dirInfo.Sys().(*syscall.Stat_t)
	fileSt, ok2 := fi.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return nil
	}
	mode := fi.Mode().Perm()
	if fileSt.Gid != dirSt.Gid {
		if err := chownFile(f, -1, int(dirSt.Gid)); err != nil {
			// If other-read is already granted (e.g. /tmp under umask 0022),
			// peers can still probe, resume, and discard via O_RDONLY flock.
			if mode&0o004 != 0 {
				return nil
			}
			return fmt.Errorf("share companion lock with group %d: %w", dirSt.Gid, err)
		}
	}
	if mode&0o060 != 0o060 {
		if err := chmodFile(f, mode|0o060); err != nil {
			// FAT/vfat mounts (dmask=0002,fmask=0022) present a group-writable
			// directory but reject chmod with EPERM; other-read already lets
			// peers probe, resume, and discard, as in the chown branch above.
			if mode&0o004 != 0 {
				return nil
			}
			return fmt.Errorf("chmod companion lock: %w", err)
		}
	}
	return nil
}

// companionAccessibleOnCreate reports whether a freshly O_CREATE|O_EXCL-created
// companion already grants peer access without post-create Chown/Chmod. When
// true, falling back to O_CREATE|O_EXCL on filesystems without hard links
// (such as FAT32/exFAT) has no crash window that could hide a checkpoint.
func companionAccessibleOnCreate(root *os.Root, fi fs.FileInfo) bool {
	dirInfo, err := root.Stat(".")
	if err != nil {
		return false
	}
	if dirInfo.Mode()&0o020 == 0 {
		return true
	}
	mode := fi.Mode().Perm()
	if mode&0o004 != 0 {
		return true
	}
	dirSt, ok1 := dirInfo.Sys().(*syscall.Stat_t)
	fileSt, ok2 := fi.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && fileSt.Gid == dirSt.Gid && mode&0o040 != 0
}

// openExistingLockFileInRoot opens an existing companion lock file inside root.
// On Unix flock works on a read-only descriptor too, so a peer account in a
// shared reports directory can probe, resume, or discard a checkpoint even
// with read-only permission on the companion, while unreadable files (e.g.
// mode 0000) still fail. Because Go's os.Root.OpenFile resolves in-root
// symlinks even when O_NOFOLLOW is passed, callers verify the opened
// descriptor against root.Lstat via verifiedRegularOpenInRoot before locking
// or probing.
func openExistingLockFileInRoot(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDWR, 0)
	if err != nil && errors.Is(err, fs.ErrPermission) {
		return root.OpenFile(name, os.O_RDONLY, 0)
	}
	return f, err
}

func openProbeFileInRoot(root *os.Root, name string) (*os.File, error) {
	return openExistingLockFileInRoot(root, name)
}
