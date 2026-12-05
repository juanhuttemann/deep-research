//go:build windows

package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// gone reports whether the process pid has ended (or never was).
func gone(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == windows.WAIT_OBJECT_0
}

// npm's lit.cmd runs node as cmd.exe's child, and killing cmd.exe alone
// left node parsing after the timeout. The wrapper and its child are in
// lit's job, and the timeout ends both.
func TestTimeoutEndsTheParserChildOnWindows(t *testing.T) {
	lp := fakeLitParser(t, "wrapper")
	lp.Timeout = 500 * time.Millisecond
	marker := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv(fakeLitMarkerEnv, marker)
	if _, err := lp.Parse(context.Background(), inventedPDF); err == nil || !strings.Contains(err.Error(), "gave up") {
		t.Fatalf("err = %v, want the timeout", err)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the wrapper started no child: %v", err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !gone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("the parser child %d is still running after the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A lit that cannot be put in its job never runs: resumed outside it, its
// child would outlive the timeout. The parse fails at once and lit is gone.
func TestLitOutsideItsJobNeverRuns(t *testing.T) {
	refused := errors.New("job refused")
	saved := assignToJob
	assignToJob = func(windows.Handle, windows.Handle) error { return refused }
	t.Cleanup(func() { assignToJob = saved })
	lp := fakeLitParser(t, "wrapper")
	marker := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv(fakeLitMarkerEnv, marker)
	start := time.Now()
	if _, err := lp.Parse(context.Background(), inventedPDF); !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the refused job", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the refused job held the parse for %s", took)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("lit ran and started its parser outside the job")
	}
}
