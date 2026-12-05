//go:build unix

package tools

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A lit that is a wrapper, as npm's lit.cmd is on Windows, ran its parser
// as a child, and the timeout killed only the wrapper: the parser went on.
// The timeout ends the wrapper's whole process group.
//
// The child's end is seen through a FIFO it holds open, not by its pid: an
// orphan nobody reaps stays a zombie that signal 0 still finds, though the
// kill worked. Its open files close when it dies, reaped or not.
func TestTimeoutEndsTheParserChild(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "child.fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	lp := fakeLitParser(t, "wrapper")
	lp.Timeout = 500 * time.Millisecond
	t.Setenv(fakeLitMarkerEnv, filepath.Join(dir, "child.pid"))
	t.Setenv(fakeLitFIFOEnv, fifo)
	// The read end opens once the child opens the write end, and reads to
	// EOF once the child has ended.
	ended := make(chan error, 1)
	go func() {
		f, err := os.Open(fifo)
		if err != nil {
			ended <- err
			return
		}
		defer f.Close()
		_, err = io.Copy(io.Discard, f)
		ended <- err
	}()
	if _, err := lp.Parse(context.Background(), inventedPDF); err == nil || !strings.Contains(err.Error(), "gave up") {
		t.Fatalf("err = %v, want the timeout", err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		// Free the reader should the child never have opened the FIFO.
		if w, err := os.OpenFile(fifo, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
		t.Fatal("the parser child is still running after the timeout")
	}
}
