package ui

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// wslLink makes link what ln -s makes on a Windows disk from WSL: a link to a
// file, which unlike Windows's own takes no privilege to make.
func wslLink(target, link string) error {
	if err := os.WriteFile(link, nil, 0o644); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	const lxSymlink = 0xa000001d // IO_REPARSE_TAG_LX_SYMLINK
	data := append(binary.LittleEndian.AppendUint32(nil, 2), target...)
	buf := binary.LittleEndian.AppendUint32(nil, lxSymlink)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(data))) // with the reserved half
	buf = append(buf, data...)
	var n uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
}

// The open followed a link in the log's place, and only a second look refused
// what it led to. Making a Windows symlink takes a privilege or developer
// mode, without which that case is skipped; the other links need neither.
func TestAChatLogsOpenStopsAtALink(t *testing.T) {
	read, add := os.O_RDONLY, os.O_RDWR|os.O_APPEND
	for name, tc := range map[string]struct {
		target string
		link   func(target, link string) error
		flags  []int
	}{
		"symlink to a file":     {"file", os.Symlink, []int{read, add}},
		"WSL symlink to a file": {"file", wslLink, []int{read, add}},
		// A directory is never opened to write.
		"junction": {"dir", func(target, link string) error {
			return exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(filepath.Dir(link), target)).Run()
		}, []int{read}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "file"), []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := tc.link(tc.target, filepath.Join(dir, "log")); err != nil {
				t.Skip(err)
			}
			for _, flag := range tc.flags {
				checkOpensLink(t, dir, flag)
			}
		})
	}
}

// checkOpensLink checks that openNoFollow opens the link log in dir itself.
func checkOpensLink(t *testing.T, dir string, flag int) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	was, err := root.Lstat("log")
	if err != nil {
		t.Fatal(err)
	}
	f, err := openNoFollow(root, "log", flag)
	if err != nil {
		t.Fatalf("flag %#x: %v", flag, err)
	}
	defer func() { _ = f.Close() }()
	if is, err := f.Stat(); err != nil || !os.SameFile(was, is) || is.Mode().IsRegular() {
		t.Errorf("flag %#x: the open went past the link: %v, %v", flag, is, err)
	}
}
