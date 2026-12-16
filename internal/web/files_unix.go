//go:build unix

package web

import (
	"os"
	"syscall"
)

// openNoWait opens name for reading without waiting: O_NONBLOCK makes the
// open of a named pipe with no writer return at once, and changes nothing
// for a regular file or a directory.
func openNoWait(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
