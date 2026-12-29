//go:build unix

package kb

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSymlinksAndSpecialFilesAreNotFollowed(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	text := "marble quarry"
	writeRun(t, filepath.Join(outside, "o.json"), run("q", day(1), text, "https://out.example/"))
	writeRun(t, filepath.Join(root, "real.json"), run("q", day(2), text, "https://in.example/"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(filepath.Join(outside, "o.json"), filepath.Join(root, "out.json")))
	must(os.Symlink(filepath.Join(root, "real.json"), filepath.Join(root, "in.json")))
	must(os.Symlink(outside, filepath.Join(root, "linkdir")))
	must(syscall.Mkfifo(filepath.Join(root, "fifo.json"), 0o644))
	res := search(t, root, "marble", 10)
	if len(res.Results) != 1 || res.Results[0].Best.Run.Path != "real.json" {
		t.Fatalf("results %+v, want only real.json", res.Results)
	}
	sum := strings.Repeat("0", 64)
	for _, p := range []string{"in.json", "out.json", "linkdir/o.json", "fifo.json"} {
		if _, err := showID(t, root, captureID(p, sum, "https://in.example/")); code(err) != CodeCaptureUnreadable {
			t.Errorf("show %s: %v, want it refused", p, err)
		}
	}
}

func TestUnlistableRootIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	_, err := Base{Root: root, Decode: testDecode}.SearchFiltered(t.Context(), "anything", 10, Filter{})
	if code(err) != CodeRootUnreadable {
		t.Fatalf("got %v, want root_unreadable", err)
	}
}
