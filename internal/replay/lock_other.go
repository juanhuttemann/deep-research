//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package replay

import (
	"io/fs"
	"os"
)

// lockFile is a no-op where the OS exposes no non-blocking handle lock:
// checkpoints remain resumable rather than appearing permanently locked.
func lockFile(*os.File) (unlock func(), ok bool, err error) {
	return func() {}, true, nil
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
