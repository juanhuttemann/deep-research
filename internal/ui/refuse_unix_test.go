//go:build !windows

package ui

import (
	"os"
	"path/filepath"
	"testing"
)

// refuseReplace makes replacing the file at path fail until allow is called:
// its directory is read-only.
func refuseReplace(t *testing.T, path string) (allow func()) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Chmod(dir, 0o755) }
}
