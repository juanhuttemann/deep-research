package cli

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// A named pipe in a chat log's place blocked whoever read it, and the lists
// of past runs read every log: one stalled them both.
func TestAPipeInAChatLogsPlaceHoldsNothingUp(t *testing.T) {
	url, _ := toolProvider(t, [2]string{"", "the answer"})
	path, _ := editCmdRun(t)
	if err := unix.Mkfifo(ui.ChatLog(path), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	listed := make(chan int, 1)
	go func() {
		sessions, _ := ui.Sessions(filepath.Dir(path), nil)
		listed <- len(sessions)
	}()
	select {
	case n := <-listed:
		if n != 1 {
			t.Errorf("/resume lists %d runs, want 1", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("/resume's list waits on the pipe")
	}
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return Deps{}, nil }, nil)
	client := http.Client{Timeout: 5 * time.Second}
	r, err := client.Get(base + "/api/runs")
	if err != nil {
		t.Fatalf("Recent runs: %v", err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Errorf("Recent runs = %d", r.StatusCode)
	}
	checkLogRefused(t, editCmdDeps(url), path)
	// The file server opened whatever had the name.
	r, err = client.Get(base + "/reports/" + filepath.Base(ui.ChatLog(path)))
	if err != nil {
		t.Fatalf("/reports/: %v", err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Errorf("/reports/ gives the pipe %d, want 404", r.StatusCode)
	}
}
