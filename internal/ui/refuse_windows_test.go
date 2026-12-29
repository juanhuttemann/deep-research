package ui

import (
	"testing"

	"golang.org/x/sys/windows"
)

// refuseReplace makes replacing the file at path fail until allow is called:
// it is open in a program that shares it for reading only, as a PDF viewer
// does. Windows writes through a read-only directory.
func refuseReplace(t *testing.T, path string) (allow func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(h) }
}
