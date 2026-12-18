package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// deletePage serves a directory with one run, and returns its name, its
// .json's path and a function that asks the page's server to delete it.
func deletePage(t *testing.T) (talks *webTalks, root *os.Root, run string, del func(loaded string, written time.Time) error) {
	t.Helper()
	dir := t.TempDir()
	path, err := saveMeta(ui.Meta{Question: "How do tide pools recover?", Report: "Barnacles first.", Timestamp: time.Now()}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if root, err = os.OpenRoot(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	talks, run = newWebTalks(nil, dir, io.Discard), filepath.Base(path)
	return talks, root, run, func(loaded string, written time.Time) error { return talks.delete(root, run, loaded, written) }
}

// statusOf is the status the server answers err with.
func statusOf(err error) int {
	var se *web.StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return http.StatusInternalServerError
}

func wantConflict(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil || statusOf(err) != http.StatusConflict {
		t.Errorf("%s: %v, want a 409", what, err)
	}
}

// The editor kept of a run is let go with it, and not by a delete that was
// refused: it holds the edit a tab was just offered.
func TestDeletingARunLetsItsEditorGo(t *testing.T) {
	talks, root, run, del := deletePage(t)
	tk, err := talks.talk(root, run, "")
	if err != nil {
		t.Fatal(err)
	}
	wantConflict(t, "while it is asked about", del("", time.Time{}))
	tk.mu.Unlock()
	wantConflict(t, "another run by ID", del("another", time.Time{}))
	wantConflict(t, "another run by time", del("", time.Unix(1, 0)))
	if tk.ed == nil || talks.runs[run] != tk {
		t.Fatal("a refused delete let the editor go")
	}
	if err := del(ui.RunID(tk.m), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if tk.ed != nil || talks.runs[run] != nil {
		t.Error("the deleted run's editor is still kept")
	}
	if _, _, err := talks.edit(context.Background(), run, nil, "undo", ""); err == nil {
		t.Error("the deleted run was edited")
	}
	if code := statusOf(del("", time.Time{})); code != http.StatusNotFound {
		t.Errorf("deleted twice: status %d, want 404", code)
	}
	assertNotExist(t, filepath.Join(talks.reports, run), ui.EditsPath(filepath.Join(talks.reports, run)))
}

// Through the server: the list's time and the report's ID each name the run,
// and a run written in its place since is kept.
func TestServeDeletesTheRunThePageShows(t *testing.T) {
	dir := t.TempDir()
	m := ui.Meta{Question: "How do tide pools recover?", Report: "Barnacles first.", Timestamp: time.Now()}
	path, err := saveMeta(m, dir)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := startServeWithDone(t, dir, nil, nil)
	del := func(query string) int {
		t.Helper()
		req, _ := http.NewRequest("DELETE", base+"/api/runs/"+filepath.Base(path)+query, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	listed := func() string {
		t.Helper()
		var runs []struct{ Written string }
		getJSON(t, base+"/api/runs", &runs)
		if len(runs) != 1 || runs[0].Written == "" {
			t.Fatalf("listed %+v, want the run with its time", runs)
		}
		return "?written=" + url.QueryEscape(runs[0].Written)
	}
	old := listed()
	m.Report = "Limpets first."
	if path, err = saveMeta(m, dir); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if code := del(old); code != http.StatusConflict {
		t.Errorf("delete of the run replaced = %d, want 409", code)
	}
	if code := del("?loaded=another"); code != http.StatusConflict {
		t.Errorf("delete of another run by ID = %d, want 409", code)
	}
	if code := del(listed()); code != http.StatusNoContent {
		t.Errorf("delete of the run listed = %d, want 204", code)
	}
	assertNotExist(t, path)
}

// A run saved in a folder of its own is listed, read and deleted by the page
// under its name there, "<stem>/<stem>.json", and its delete takes the
// folder; a run saved flat beside it, as runs once were, is left. Names
// leading out of the directory are refused.
func TestServeDeletesARunInItsFolder(t *testing.T) {
	dir := t.TempDir()
	flat, err := saveMeta(ui.Meta{Question: "How do tide pools recover?", Report: "Barnacles first.", Timestamp: time.Now()}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, t.TempDir(), stub{}, "-p", "How do tide pools recover?", "--silent", "--reports", dir, "--trace"); err != nil {
		t.Fatal(err)
	}
	stem := ui.Stem("How do tide pools recover?") + "-2"
	name := stem + "/" + stem + ".json"
	if _, err := os.Stat(filepath.Join(dir, stem, stem+".trace.json")); err != nil {
		t.Fatalf("the run's trace is not in its folder: %v", err)
	}
	base, _ := startServeWithDone(t, dir, nil, nil)
	var runs []struct{ Name string }
	getJSON(t, base+"/api/runs", &runs)
	if len(runs) != 2 || runs[0].Name != name {
		t.Fatalf("listed %+v, want %s first", runs, name)
	}
	for _, bad := range []string{"..%2F" + filepath.Base(flat), stem + "%2F..%2F" + filepath.Base(flat), stem + "%2Fother.json"} {
		if code := statusAt(t, base+"/api/revision/"+bad); code == http.StatusOK {
			t.Errorf("revision of %s served", bad)
		}
	}
	if code := statusAt(t, base+"/api/revision/"+url.PathEscape(name)); code != http.StatusOK {
		t.Errorf("revision of %s = %d, want 200", name, code)
	}
	req, _ := http.NewRequest("DELETE", base+"/api/runs/"+url.PathEscape(name), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete of %s = %d, want 204", name, resp.StatusCode)
	}
	assertNotExist(t, filepath.Join(dir, stem))
	if _, err := os.Stat(flat); err != nil {
		t.Errorf("the run saved flat went with it: %v", err)
	}
	if _, err := readInRoot(nil, dir, "../"+filepath.Base(dir)+"/"+filepath.Base(flat)); err == nil {
		t.Error("a run named through the parent directory was read")
	}
}

// drsh ask and the server are separate processes: a delete from the page took
// the run from under a question the terminal was still waiting on.
func TestAQuestionFromTheTerminalHoldsOffADelete(t *testing.T) {
	talks, _, run, del := deletePage(t)
	asked, reply := make(chan struct{}), make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-reply
		http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
	}))
	defer model.Close()
	d := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: model.URL, OpenAIModel: "m", ModelCallTimeout: 10 * time.Second}}}
	chat, err := chatAbout(d, filepath.Join(talks.reports, run), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.history.close()
	// An open conversation holds nothing: only a question under way does.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = chat.ask(context.Background(), "Which came first?")
	}()
	<-asked
	wantConflict(t, "while the terminal's question is answered", del("", time.Time{}))
	close(reply)
	<-done
	if err := del("", time.Time{}); err != nil {
		t.Errorf("delete after the answer: %v", err)
	}
}

// A replay served from its own directory has a bare name like any run's.
func TestServeKeepsReplays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "replay")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	paths := map[string]string{}
	for q, said := range map[string]*bool{"said": &yes, "older": nil, "ordinary": &no} {
		p, err := saveMeta(ui.Meta{Question: q, Report: "x", Timestamp: time.Now(), Replay: said}, dir)
		if err != nil {
			t.Fatal(err)
		}
		paths[q] = p
	}
	base, _ := startServeWithDone(t, dir, nil, nil)
	var runs []struct {
		Name   string
		Replay bool
	}
	getJSON(t, base+"/api/runs", &runs)
	listed := map[string]bool{}
	for _, r := range runs {
		listed[r.Name] = r.Replay
	}
	for q, replay := range map[string]bool{"said": true, "older": true, "ordinary": false} {
		name := filepath.Base(paths[q])
		if got, ok := listed[name]; !ok || got != replay {
			t.Errorf("%s: listed %v as a replay %v, want %v", q, ok, got, replay)
		}
		resp, err := http.Get(base + "/reports/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := resp.Header.Get("X-Drsh-Replay") != ""; got != replay {
			t.Errorf("%s: served as a replay %v, want %v", q, got, replay)
		}
		req, _ := http.NewRequest("DELETE", base+"/api/runs/"+name, nil)
		if resp, err = http.DefaultClient.Do(req); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		want := http.StatusNoContent
		if replay {
			want = http.StatusBadRequest
		}
		if resp.StatusCode != want {
			t.Errorf("%s: delete = %d, want %d", q, resp.StatusCode, want)
		}
		if _, err := os.Stat(paths[q]); (err == nil) != replay {
			t.Errorf("%s: after the delete: %v", q, err)
		}
	}
}

// The run's .json lists it before its trace is written. A delete in between
// left the trace on its own, and the name taken by it.
func TestADeletedRunsTraceIsNotWritten(t *testing.T) {
	talks, _, run, del := deletePage(t)
	path := filepath.Join(talks.reports, run)
	trace := strings.TrimSuffix(path, ".json") + ".trace.json"
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.Flags().Bool("trace", true, "")
	cmd.SetErr(&out)
	write := func() ui.RunResult {
		out.Reset()
		res := ui.RunResult{JSONPath: path, Report: &agent.ResearchResult{Timestamp: m.Timestamp}}
		writeTrace(cmd, &replay.Recorder{}, &res)
		return res
	}
	if res := write(); res.TracePath != trace {
		t.Fatalf("a saved run's trace is at %q, want %q (%s)", res.TracePath, trace, out.String())
	}
	// While it is being written, the run is not deleted.
	if err := ui.BesideRun(path, func() error {
		wantConflict(t, "while the trace is written", del("", time.Time{}))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := del("", time.Time{}); err != nil {
		t.Fatal(err)
	}
	gone := func(when string) {
		t.Helper()
		if res := write(); res.TracePath != "" || !strings.Contains(out.String(), "the run was deleted") {
			t.Errorf("%s: trace %q, said %q", when, res.TracePath, out.String())
		}
		assertNotExist(t, trace)
	}
	gone("deleted")
	// Another run has the name by then: the trace is not its.
	if _, err := saveMeta(ui.Meta{Question: m.Question, Report: "Limpets first.", Timestamp: m.Timestamp.Add(time.Minute)}, talks.reports); err != nil {
		t.Fatal(err)
	}
	gone("replaced")
}

// proposed is a terminal conversation about a run in dir with an edit pending,
// after one question, so the chat log is there to note the save in.
func proposed(t *testing.T, dir, run string) *talk {
	t.Helper()
	url, _ := toolProvider(t,
		[2]string{"edit_report", `{"edits":[{"find":"Barnacles first.","with":"Limpets first."}]}`},
		[2]string{"", "Here is the edit."})
	d := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url, OpenAIModel: "m", ModelCallTimeout: 10 * time.Second}}}
	chat, err := chatAbout(d, filepath.Join(dir, run), false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chat.history.close)
	if _, o, err := chat.ask(context.Background(), "Say limpets"); err != nil || !o.Pending {
		t.Fatalf("the edit was not proposed: %+v, %v", o, err)
	}
	return chat
}

// /save wrote the revision, let its lock go and then noted the save in the
// conversation. A delete in between took the revision, and /save said it was
// saved.
func TestASaveHoldsOffADeleteUntilItIsNoted(t *testing.T) {
	talks, _, run, del := deletePage(t)
	chat := proposed(t, talks.reports, run)
	note, noting := chat.saveNote, false
	chat.saveNote = func(did ui.Note, before []ui.Note) (bool, error) {
		noting = true
		if e, err := runEdits(filepath.Join(talks.reports, run)); err != nil || e.Active() == nil {
			t.Errorf("the revision is not saved yet: %+v, %v", e, err)
		}
		wantConflict(t, "while the save is noted", del("", time.Time{}))
		return note(did, before)
	}
	if _, _, err := chat.edit("save"); err != nil || chat.unsaved != nil || !noting {
		t.Fatalf("save: %v, its note: %v (asked for %v)", err, chat.unsaved, noting)
	}
	if err := del("", time.Time{}); err != nil {
		t.Errorf("delete after the save: %v", err)
	}
}

// statusAt is the status a GET of url answers.
func statusAt(t *testing.T, u string) int {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
