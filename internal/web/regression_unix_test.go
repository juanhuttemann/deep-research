//go:build unix

package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// pipeServer serves a reports directory holding a report, a named pipe under
// a report's name at the top and in a subdirectory, a Unix socket, a link to
// the pipe, one to the socket and one to the report.
func pipeServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "r.md"), []byte("# r"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"any.md", "q-1.json", "sub/chart.svg"} {
		if err := syscall.Mkfifo(filepath.Join(dir, p), 0o644); err != nil {
			t.Skipf("no named pipe here: %v", err)
		}
	}
	// A socket's path is short on some systems; the directory is not.
	l, err := net.Listen("unix", filepath.Join(dir, "sock.md"))
	if err != nil {
		t.Skipf("no socket here: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	for link, to := range map[string]string{"to-pipe.md": "any.md", "to-sock.md": "sock.md", "same.md": "r.md"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	s, closeRoot, err := NewDir(context.Background(), dir, nil, Hooks{RunID: func([]byte) string { return "id" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRoot() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

// A named pipe in the reports directory, opened by the file server, waited
// for a writer: the request never answered and its handler stayed blocked.
// It is refused at once now, by every route that reads the directory, a link
// to it included, while a link to a report is still followed. A socket,
// whose open fails outright, is missing too, not a server error.
func TestReportsRefuseANamedPipeAtOnce(t *testing.T) {
	url := pipeServer(t)
	client := &http.Client{Timeout: 2 * time.Second}
	for path, want := range map[string]int{
		"/reports/any.md": 404, "/reports/to-pipe.md": 404, "/reports/sub/chart.svg": 404,
		"/reports/sock.md": 404, "/reports/to-sock.md": 404,
		"/reports/q-1.json": 404, "/api/report/q-1.json": 404,
		"/reports/r.md": 200, "/reports/same.md": 200,
	} {
		resp, err := client.Get(url + path)
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
		if want == 200 && string(body) != "# r" {
			t.Errorf("GET %s = %q, want the report", path, body)
		}
	}
}
