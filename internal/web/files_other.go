//go:build !unix

package web

import "os"

// openNoWait is a plain open: a directory here holds no named pipe to wait
// on (Windows keeps its pipes outside the file system).
func openNoWait(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}
