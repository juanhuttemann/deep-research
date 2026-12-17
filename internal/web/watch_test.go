package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/live"
)

// watchServer is a server on its own reports folder with live_runs on, and
// the spool folder it watches.
func watchServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	spool := filepath.Join(t.TempDir(), "live")
	s, closeRoot, err := NewDir(context.Background(), t.TempDir(), func(context.Context, Request, io.Writer) {}, Hooks{LiveDir: spool})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); _ = closeRoot() })
	return s, srv, spool
}

// harnessRun is a run a harness started: its reports folder, holding a
// finished run's .json, and its spool.
func harnessRun(t *testing.T, spool, question string) (*live.Spool, string) {
	t.Helper()
	reports := t.TempDir()
	run := `{"version":"1","question":"` + question + `","timestamp":"2026-01-01T00:00:00Z","report":"## Tides\n\nThe moon pulls the sea."}`
	if err := os.WriteFile(filepath.Join(reports, "tides.json"), []byte(run), 0o600); err != nil {
		t.Fatal(err)
	}
	sp, err := live.Start(spool, live.Manifest{Reports: reports, Question: question})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sp.Close() })
	return sp, reports
}

// buffered waits until the buffer holds a line for which done is true, and
// returns every line of the current run.
func buffered(t *testing.T, s *Server, done func(string) bool) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		lines, _, _, _, _ := s.since(-1)
		var out []string
		for _, l := range lines {
			out = append(out, string(l))
		}
		for _, l := range out {
			if done(l) {
				return out
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("buffer never got the line waited for: %q", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func idle(t *testing.T, s *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		busy := s.cancel != nil
		s.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch never let go of the run slot")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func getStatus(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// An idle serve attaches to the one live run in the spool by itself: a start
// line with the run's question and spool id, then the run's own events as
// they are written, through its done line; launches are refused while it
// watches, and the run's files are served under live/<id>/ once it is done.
func TestServeWatchesTheOneLiveRun(t *testing.T) {
	s, srv, spool := watchServer(t)
	sp, _ := harnessRun(t, spool, "how do tides work")
	_, _ = sp.Write([]byte(`{"type":"phase","phase":"Research"}` + "\n"))
	s.autoAttach()
	lines := buffered(t, s, func(l string) bool { return strings.Contains(l, `"phase":"Research"`) })
	var start struct{ Type, Question, Watch, Launch string }
	if json.Unmarshal([]byte(lines[0]), &start) != nil || start.Type != "start" || start.Question != "how do tides work" ||
		start.Watch != sp.ID() || start.Launch != watchedLaunch(sp.ID()) {
		t.Fatalf("first line = %s; want the watched run's start", lines[0])
	}
	if code := launch(t, srv.URL); code != http.StatusConflict {
		t.Errorf("launch while watching = %d, want 409", code)
	}
	// The JSONL sink writes a line in two pieces.
	_, _ = sp.Write([]byte(`{"type":"done","status":"complete","artifacts":["/x/tides.json"]}`))
	_, _ = sp.Write([]byte("\n"))
	buffered(t, s, func(l string) bool { return strings.Contains(l, `"status":"complete"`) })
	idle(t, s)
	_ = sp.Close()

	name := "live%2F" + sp.ID() + "%2Ftides.json"
	if code, body := getStatus(t, srv.URL+"/reports/"+name); code != http.StatusOK || !strings.Contains(body, "how do tides work") {
		t.Errorf("watched run's .json = %d %q", code, body)
	}
	if code, body := getStatus(t, srv.URL+"/api/report/"+name); code != http.StatusOK || !strings.Contains(body, "The moon pulls the sea.") {
		t.Errorf("watched run's report = %d %q", code, body)
	}
	// Done, it is not attached to again.
	s.autoAttach()
	s.mu.Lock()
	busy := s.cancel != nil
	s.mu.Unlock()
	if busy {
		t.Error("serve attached again to a run it already watched")
	}
}

// Only a folder the spool registered is served, and only a bare file in it:
// another id, a path out of the folder or into a sub-folder is refused.
func TestWatchedFilesStayInTheRegisteredFolder(t *testing.T) {
	_, srv, spool := watchServer(t)
	sp, reports := harnessRun(t, spool, "q")
	if err := os.WriteFile(filepath.Join(filepath.Dir(reports), "secret.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"live%2F" + strings.Repeat("0", 32) + "%2Ftides.json",
		"live%2F" + sp.ID() + "%2F..%2Fsecret.json",
		"live%2F" + sp.ID() + "%2F..",
		"live%2F..%2Ftides.json",
	} {
		if code, _ := getStatus(t, srv.URL+"/api/report/"+name); code == http.StatusOK {
			t.Errorf("report %s served", name)
		}
		if code, body := getStatus(t, srv.URL+"/reports/"+name); code == http.StatusOK && body != "" {
			t.Errorf("file %s served: %q", name, body)
		}
	}
	for _, path := range []string{"ask", "edit"} {
		resp, err := http.Post(srv.URL+"/api/"+path, "application/json",
			strings.NewReader(`{"run":"live/`+sp.ID()+`/tides.json","question":"q","action":"save"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%s on a watched run = %d, want refused", path, resp.StatusCode)
		}
	}
}

// Stop watching ends the watch with a "left" done line, not the run, and
// serve does not attach to that run again by itself.
func TestStopWatchingLeavesTheRun(t *testing.T) {
	s, srv, spool := watchServer(t)
	sp, _ := harnessRun(t, spool, "q")
	if code := watchRun(t, srv.URL, `{"id":"`+sp.ID()+`"}`); code != http.StatusAccepted {
		t.Fatalf("watch = %d", code)
	}
	if code := cancelRun(t, srv.URL, "?launch="+watchedLaunch(sp.ID())); code != http.StatusAccepted {
		t.Fatalf("stop watching = %d", code)
	}
	buffered(t, s, func(l string) bool { return strings.Contains(l, `"status":"left"`) })
	idle(t, s)
	if !live.Live(spool, sp.ID()) {
		t.Error("stop watching ended the run")
	}
	s.autoAttach()
	s.mu.Lock()
	busy := s.cancel != nil
	s.mu.Unlock()
	if busy {
		t.Error("serve attached again to the run the page left")
	}
}

// A run whose process ended without a done line (killed) is said to have
// failed, so the page does not wait on it for good.
func TestAWatchedRunThatDiesEndsFailed(t *testing.T) {
	s, srv, spool := watchServer(t)
	sp, _ := harnessRun(t, spool, "q")
	_, _ = sp.Write([]byte(`{"type":"phase","phase":"Research"}` + "\n"))
	if code := watchRun(t, srv.URL, `{"id":"`+sp.ID()+`"}`); code != http.StatusAccepted {
		t.Fatalf("watch = %d", code)
	}
	_ = sp.Close()
	lines := buffered(t, s, func(l string) bool { return strings.Contains(l, `"type":"done"`) })
	if last := lines[len(lines)-1]; !strings.Contains(last, `"status":"failed"`) {
		t.Errorf("last line = %s, want a failed done", last)
	}
	idle(t, s)
}

// With two live runs serve attaches to neither: the page lists both.
func TestSeveralLiveRunsAreListedNotAttached(t *testing.T) {
	s, srv, spool := watchServer(t)
	harnessRun(t, spool, "first")
	harnessRun(t, spool, "second")
	s.autoAttach()
	s.mu.Lock()
	busy := s.cancel != nil
	s.mu.Unlock()
	if busy {
		t.Fatal("serve attached with two runs live")
	}
	code, body := getStatus(t, srv.URL+"/api/live")
	var runs []liveRun
	if code != http.StatusOK || json.Unmarshal([]byte(body), &runs) != nil || len(runs) != 2 {
		t.Fatalf("live = %d %s; want both runs", code, body)
	}
}

// With live_runs off nothing is listed and a watch is refused.
func TestWatchingIsOffWithoutTheSpool(t *testing.T) {
	srv := httptest.NewServer(New(context.Background(), nil, nil).Handler())
	defer srv.Close()
	if code, body := getStatus(t, srv.URL+"/api/live"); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Errorf("live = %d %q, want []", code, body)
	}
	if code := watchRun(t, srv.URL, `{"id":"`+strings.Repeat("a", 32)+`"}`); code != http.StatusNotImplemented {
		t.Errorf("watch = %d, want 501", code)
	}
}

func watchRun(t *testing.T, url, body string) int {
	t.Helper()
	resp, err := http.Post(url+"/api/watch", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
