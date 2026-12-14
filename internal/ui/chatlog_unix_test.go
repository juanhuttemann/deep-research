//go:build unix

package ui

import (
	"testing"

	"golang.org/x/sys/unix"
)

// A named pipe in the log's place blocked the open, so the check that it is
// still the same file never ran.
func TestAChatLogSwappedForAPipeIsRefused(t *testing.T) {
	checkSwapRefused(t, func(path string) error { return unix.Mkfifo(path, 0o644) })
}
