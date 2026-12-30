package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/live"
)

// stemOf is a stem as ui's claimStem names one: a slug ending in a 32-digit
// digest, and a rerun's "-N".
const stemOf = "Sample-question-0123456789abcdef0123456789abcdef"

// A run is named by its .json in the reports directory: bare, as runs were
// once saved, or in a folder of its own named after it. One level, never a
// path elsewhere, a checkpoint, a trace, a replay's or a watched run's.
func TestIsRunNameTakesOneRunFolder(t *testing.T) {
	for name, want := range map[string]bool{
		"q.json":                     true,
		"q/q.json":                   true,
		"q-2/q-2.json":               true,
		"q/r.json":                   false,
		"q/q.trace.json":             false,
		"q/q.verify.json":            false,
		"q/q/q.json":                 false,
		"../q.json":                  false,
		"../../q.json":               false,
		"./q.json":                   false,
		"q/../q.json":                false,
		"/q/q.json":                  false,
		`q\q.json`:                   false,
		".q/.q.json":                 false,
		"replay/replay.json":         false,
		"live/live.json":             false,
		"q.ab12.partial.json":        false,
		"q/q.ab12.partial.json":      false,
		"q.ab12/q.ab12.partial.json": false,
		"q/q.md":                     false,
	} {
		if got := isRunName(name); got != want {
			t.Errorf("isRunName(%q) = %v, want %v", name, got, want)
		}
	}
	for name, want := range map[string]bool{
		"replay/q.json":   true,
		"replay/q/q.json": false,
		"q/q.json":        true,
	} {
		if got := IsReportName(name); got != want {
			t.Errorf("IsReportName(%q) = %v, want %v", name, got, want)
		}
	}
}

// folderServer serves a reports directory holding a run saved flat, a rerun
// of its question saved in a folder of its own with a chart, and folders
// that are no run's: one whose .json is not named after it, one holding a
// trace alone, a link to a folder outside the directory, and one whose
// .json links to a run inside it.
func folderServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rerun := stemOf + "-2"
	write(stemOf+".json", sampleRunJSON)
	write(rerun+"/"+rerun+".json", sampleRunJSON)
	write(rerun+"/"+rerun+".md", []byte("# Sample"))
	write(rerun+"/chart-0123456789abcdef.svg", []byte("<svg/>"))
	write("stray/other.json", sampleRunJSON)
	write("traced/traced.trace.json", sampleCheckpointJSON)
	outside := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "out.json"), sampleRunJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Skip("no symlinks here")
	}
	if err := os.MkdirAll(filepath.Join(dir, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", stemOf+".json"), filepath.Join(dir, "linked", "linked.json")); err != nil {
		t.Fatal(err)
	}
	s, closeRoot, err := NewDir(context.Background(), dir, func(context.Context, Request, io.Writer) {}, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); _ = closeRoot() })
	return srv, dir
}

// Recent runs lists a run saved in its own folder beside one saved flat, and
// numbers a question's runs across both; a folder that is no run's is not
// listed.
func TestRunsListRunsInFolders(t *testing.T) {
	srv, _ := folderServer(t)
	got := listRuns(t, srv.URL+"/api/runs")
	numbers := map[string]int{}
	for _, r := range got {
		numbers[r.Name] = r.Number
	}
	rerun := stemOf + "-2/" + stemOf + "-2.json"
	if len(numbers) != 2 || numbers[stemOf+".json"] != 1 || numbers[rerun] != 2 {
		t.Errorf("runs = %v, want %s as 1 and %s as 2", numbers, stemOf+".json", rerun)
	}
}

// A run in its folder is read by its name, one path segment escaped, and its
// files by their path; a name that leads out of the directory, or names a
// file in a folder not named after it, is refused, and a link to a folder
// outside is not followed.
func TestAFolderRunIsServed(t *testing.T) {
	srv, _ := folderServer(t)
	rerun := stemOf + "-2"
	if code, body := getReport(t, srv.URL, url.PathEscape(rerun+"/"+rerun+".json")); code != http.StatusOK || !strings.Contains(body, "Sample report.") {
		t.Errorf("report of the run in its folder = %d %q", code, body)
	}
	if code, body := getStatus(t, srv.URL+"/reports/"+url.PathEscape(rerun+"/"+rerun+".json")); code != http.StatusOK || !strings.Contains(body, "Sample question?") {
		t.Errorf("the run's .json = %d %q", code, body)
	}
	resp, err := http.Get(srv.URL + "/reports/" + rerun + "/chart-0123456789abcdef.svg")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("the run's chart = %d, CSP %q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}
	for _, name := range []string{"..%2F" + stemOf + ".json", "stray%2Fother.json", "out%2Fout.json", rerun + "%2F..%2F" + stemOf + ".json"} {
		if code, _ := getReport(t, srv.URL, name); code == http.StatusOK {
			t.Errorf("report %s served", name)
		}
	}
	if code, body := getStatus(t, srv.URL+"/reports/out/out.json"); code == http.StatusOK {
		t.Errorf("a file through a link out of the directory was served: %q", body)
	}
}

// A watched run's files are named in its registered folder, and in a run's
// own folder there: one level, validated as a run's folder in the reports
// directory is.
func TestLiveNameTakesARunFolder(t *testing.T) {
	id := strings.Repeat("a", 32)
	if !live.ValidID(id) {
		t.Fatal("the test's id is not one")
	}
	for name, want := range map[string]string{
		"live/" + id + "/q.json":                 "q.json",
		"live/" + id + "/q/q.json":               "q/q.json",
		"live/" + id + "/q/chart-0a.svg":         "q/chart-0a.svg",
		"live/" + id + "/q/r/q.json":             "",
		"live/" + id + "/../q.json":              "",
		"live/" + id + "/q/..":                   "",
		"live/" + id + "/replay/q.json":          "",
		"live/" + id + "/.hidden/q.json":         "",
		"live/" + id + `/q\q.json`:               "",
		"live/" + strings.Repeat("g", 32) + "/q": "",
	} {
		_, file, ok := liveName(name)
		if ok != (want != "") || file != want {
			t.Errorf("liveName(%q) = %q, %v; want %q", name, file, ok, want)
		}
	}
}
