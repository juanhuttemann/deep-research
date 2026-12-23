package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// askOnce runs `drsh ask <run.json>` with args and no input.
func askOnce(t *testing.T, d Deps, path string, args ...string) (stdout, stderr string) {
	t.Helper()
	cmd := New(func() (Deps, error) { return d, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"ask", path}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String()
}

// conversation is chatAbout, closed with the test: Windows cannot remove a
// directory that is open.
func conversation(t *testing.T, d Deps, path string, fresh bool) *talk {
	t.Helper()
	chat, err := chatAbout(d, path, fresh, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chat.history.close)
	return chat
}

func savedTurns(t *testing.T, path string) []agent.Turn {
	t.Helper()
	turns, err := ui.LoadTurns(path, "")
	if err != nil {
		t.Fatal(err)
	}
	return turns
}

// webChat reads a run's conversation as the page does.
func webChat(t *testing.T, base, run string) (code int, turns []web.Turn) {
	t.Helper()
	r, err := http.Get(base + "/api/chat/" + run)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	if r.StatusCode == http.StatusOK {
		if err := json.NewDecoder(r.Body).Decode(&turns); err != nil {
			t.Fatal(err)
		}
	}
	return r.StatusCode, turns
}

func webPost(t *testing.T, url, body string) string {
	t.Helper()
	r, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d %s", url, r.StatusCode, b)
	}
	return string(b)
}

// A question asked in one place was unknown in the others: only the
// terminal session read and wrote the run's chat log.
func TestAConversationGoesFromOneSurfaceToTheNext(t *testing.T) {
	url, bodies := toolProvider(t, [2]string{"", "answer one"}, [2]string{"", "answer two"}, [2]string{"", "answer three"})
	path, _ := editCmdRun(t)
	d := editCmdDeps(url)
	run := filepath.Base(path)
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return d, nil }, nil)

	if _, errOut := askOnce(t, d, path, "-p", "First?"); errOut != "" {
		t.Errorf("stderr = %q, want nothing", errOut)
	}
	code, shown := webChat(t, base, run)
	if code != http.StatusOK || len(shown) != 1 || shown[0].Question != "First?" || shown[0].Answer != "answer one" {
		t.Fatalf("the page is given %d %+v, want the question drsh ask answered", code, shown)
	}
	turns, _ := json.Marshal(shown)
	webPost(t, base+"/api/ask", `{"run":"`+run+`","question":"Second?","turns":`+string(turns)+`}`)
	out, _ := sessionLines(t, d, path, "Third?")
	if !strings.Contains(out, "First?") || !strings.Contains(out, "answer two") {
		t.Errorf("the reopened session does not show the earlier questions:\n%s", out)
	}
	wantRequest(t, *bodies, 2, []string{"First?", "answer one", "Second?", "answer two", "Third?"}, nil)
	if got := savedTurns(t, path); len(got) != 3 {
		t.Errorf("%d turns saved, want each question once: %+v", len(got), got)
	}
}

// --fresh leaves the earlier questions out of the request, not out of the
// log, and the new one goes after them.
func TestAskFreshKeepsTheLog(t *testing.T) {
	url, bodies := toolProvider(t, [2]string{"", "an answer"})
	path, _ := editCmdRun(t)
	d := editCmdDeps(url)
	askOnce(t, d, path, "-p", "First?")
	askOnce(t, d, path, "--fresh", "-p", "Second?")
	askOnce(t, d, path, "-p", "Third?")
	wantRequest(t, *bodies, 1, []string{"Second?"}, []string{"First?"})
	wantRequest(t, *bodies, 2, []string{"First?", "Second?"}, nil)
	if got := savedTurns(t, path); len(got) != 3 || got[0].Question != "First?" {
		t.Errorf("turns = %+v, want all three", got)
	}
}

// The page's buttons ask the model nothing, so what they did was known to
// the tab alone.
func TestWebEditButtonsAreSavedWithTheQuestion(t *testing.T) {
	url, _ := toolProvider(t, proposeStep, [2]string{"", "Proposed."})
	path, m := editCmdRun(t)
	run := filepath.Base(path)
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)

	// With no question to note it on, nothing is written.
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is slow.", ""); err != nil {
		t.Fatal(err)
	}
	webPost(t, base+"/api/edit", `{"run":"`+run+`","action":"undo"}`)
	assertNotExist(t, ui.ChatLog(path))

	var got struct {
		Edit struct {
			Proposal string `json:"proposal"`
		} `json:"edit"`
	}
	if err := json.Unmarshal([]byte(webPost(t, base+"/api/ask", `{"run":"`+run+`","question":"Say quick"}`)), &got); err != nil {
		t.Fatal(err)
	}
	webPost(t, base+"/api/edit", `{"run":"`+run+`","action":"save","proposal":"`+got.Edit.Proposal+`"}`)
	turns := savedTurns(t, path)
	if len(turns) != 1 || !strings.HasPrefix(turns[0].Edit, "proposed an edit; saved revision ") {
		t.Errorf("turns = %+v, want the save noted on the question", turns)
	}
}

// A question that saved an edit and then failed has no answer to keep, but
// its edit is in effect: it is noted on the turn before, not logged as a
// question with an empty answer.
func TestAFailedQuestionsEditIsNoted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	path, m := editCmdRun(t)
	url, _ := toolProvider(t, [2]string{"", "First."})
	chat := conversation(t, editCmdDeps(url), path, false)
	if _, _, err := chat.ask(ctx, "First?"); err != nil {
		t.Fatal(err)
	}
	// The second question finds its pending edit dropped by another
	// session's save, and is then cancelled.
	if _, err := chat.ed.Propose([]ui.Replace{{Find: "Acme is fast.", With: "Acme is quick."}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is slow.", ""); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, o, err := chat.ask(ctx, "Second?"); err == nil || o.Note == "" {
		t.Fatalf("ask = %+v, %v; want a failure that did something", o, err)
	}
	turns := savedTurns(t, path)
	if len(turns) != 1 || !strings.Contains(turns[0].Edit, "dropped the proposed edit") || turns[0].Edit != chat.chat.Turns[0].Edit {
		t.Errorf("saved %+v, in memory %+v; want the note on the first question in both", turns, chat.chat.Turns)
	}
}

// A chat log that is a symlink is neither read nor written, from the page or
// the terminal, and costs no answer: one out of the reports directory, and
// one in it, to another run's log or a run's own record.
func TestALinkedChatLogIsRefused(t *testing.T) {
	const secret = `{"question":"secret question","answer":"secret answer"}` + "\n"
	for name, target := range map[string]func(t *testing.T, dir string) string{
		"outside":           func(t *testing.T, _ string) string { return filepath.Join(t.TempDir(), "outside.jsonl") },
		"another run's log": func(_ *testing.T, dir string) string { return filepath.Join(dir, "other.chat.jsonl") },
		"a run's .json":     func(_ *testing.T, dir string) string { return filepath.Join(dir, "other.json") },
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := toolProvider(t, [2]string{"", "the answer"})
			path, _ := editCmdRun(t)
			file := target(t, filepath.Dir(path))
			if err := os.WriteFile(file, []byte(secret), 0o644); err != nil {
				t.Fatal(err)
			}
			link, err := filepath.Rel(filepath.Dir(path), file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(link, ui.ChatLog(path)); err != nil {
				t.Skipf("symlink: %v", err)
			}
			checkLogRefused(t, editCmdDeps(url), path)
			if b := strings.Join(*bodies, "\n"); strings.Contains(b, "secret") {
				t.Error("the linked file was sent to the model")
			}
			if got, _ := os.ReadFile(file); string(got) != secret {
				t.Errorf("the linked file was written: %q", got)
			}
		})
	}
}

// checkLogRefused asks about the run at path from the page and the terminal,
// whose chat log neither may use: both answer, and say so.
func checkLogRefused(t *testing.T, d Deps, path string) {
	t.Helper()
	run := filepath.Base(path)
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return d, nil }, nil)
	if code, turns := webChat(t, base, run); code != http.StatusInternalServerError || len(turns) != 0 {
		t.Errorf("GET /api/chat = %d %+v, want a refusal", code, turns)
	}
	if got := webPost(t, base+"/api/ask", `{"run":"`+run+`","question":"q?"}`); !strings.Contains(got, "the answer") {
		t.Errorf("the page's question went unanswered: %s", got)
	}
	out, errOut := askOnce(t, d, path, "-p", "q?")
	if !strings.Contains(out, "the answer") || !strings.Contains(errOut, "could not be read") || !strings.Contains(errOut, "could not save") {
		t.Errorf("stdout = %q, stderr = %q; want the answer and both warnings", out, errOut)
	}
}

// A --fresh conversation that had asked nothing kept its /undo to itself,
// though the log had a question to note it on. The note is saved there, once,
// and the fresh conversation's own model is still told of it.
func TestAFreshConversationsEditIsNotedInTheLog(t *testing.T) {
	url, bodies := toolProvider(t, [2]string{"", "an answer"})
	path, m := editCmdRun(t)
	d := editCmdDeps(url)
	askOnce(t, d, path, "-p", "First?")
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader("/undo\nSecond?\nThird?\n"))
	cmd.SetArgs([]string{"ask", path, "--fresh"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	turns := savedTurns(t, path)
	if len(turns) != 3 || !strings.HasPrefix(turns[0].Edit, "undid revision 1") || turns[1].Edit != "" {
		t.Errorf("turns = %+v, want the undo on the first question alone", turns)
	}
	wantRequest(t, *bodies, 1, []string{"Before this question", "undid revision 1"}, []string{"First?"})
	wantRequest(t, *bodies, 2, []string{"before it, undid revision 1"}, []string{"First?"})
}

// A tab opened before another surface asked the first question sends no
// turns. Its question that edits the report and then fails was noted nowhere.
func TestAFailedPageQuestionIsNotedOnATurnTheTabLacks(t *testing.T) {
	path, _ := editCmdRun(t)
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) > 1 {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{"id": "c", "type": "function", "function": map[string]any{"name": proposeStep[0], "arguments": proposeStep[1]}}}}}}})
	}))
	defer srv.Close()
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(srv.URL), nil }, nil)
	if got := webPost(t, base+"/api/ask", `{"run":"`+filepath.Base(path)+`","question":"Say quick"}`); !strings.Contains(got, `"error"`) {
		t.Fatalf("the question did not fail: %s", got)
	}
	if turns := savedTurns(t, path); len(turns) != 1 || turns[0].Edit != "proposed an edit" {
		t.Errorf("turns = %+v, want the edit noted on the first question", turns)
	}
}

// checkListedLast checks that both lists of past runs in dir end with the
// run at path, dated asked.
func checkListedLast(t *testing.T, base, path string, asked time.Time) {
	t.Helper()
	sessions, err := ui.Sessions(filepath.Dir(path), nil)
	if err != nil || len(sessions) != 2 || sessions[1].Path != path || !sessions[1].Modified.Equal(asked) {
		t.Errorf("/resume lists %+v, %v", sessions, err)
	}
	r, err := http.Get(base + "/api/runs")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	var runs []struct {
		Name     string
		Modified time.Time
	}
	if err := json.NewDecoder(r.Body).Decode(&runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[1].Name != filepath.Base(path) || !runs[1].Modified.Equal(asked) {
		t.Errorf("Recent runs lists %+v", runs)
	}
}

// An edit asked nothing, so it must not move the run in Recent runs or
// /resume, which date it by its last question.
func TestAnEditLeavesTheRunsPlaceInTheLists(t *testing.T) {
	path, m := editCmdRun(t)
	dir := filepath.Dir(path)
	other, err := saveMeta(ui.Meta{Question: "Is Bolt worth it?", Report: "Bolt is slow."}, dir)
	if err != nil {
		t.Fatal(err)
	}
	// Saved by a version that wrote no time: the file's is all there is.
	if err := os.WriteFile(ui.ChatLog(path), []byte(`{"question":"First?","answer":"a"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for head, report := range []string{"Acme is quick.", "Acme is slow."} {
		if _, _, err := ui.SaveRevision(path, m, head, report, ""); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Truncate(time.Second)
	asked := now.Add(-2 * time.Hour)
	for p, when := range map[string]time.Time{path: now.Add(-3 * time.Hour), ui.ChatLog(path): asked, other: now.Add(-time.Hour)} {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	base, _ := startServeWithDone(t, dir, func() (Deps, error) { return Deps{}, nil }, nil)
	webPost(t, base+"/api/edit", `{"run":"`+filepath.Base(path)+`","action":"undo"}`)
	checkListedLast(t, base, path, asked)
	askLines(t, editCmdDeps("http://127.0.0.1:0"), path, "/undo")
	checkListedLast(t, base, path, asked)
	if turns := savedTurns(t, path); len(turns) != 1 || strings.Count(turns[0].Edit, "undid revision") != 2 {
		t.Errorf("turns = %+v, want both undos noted", turns)
	}
}

// What was done in a tab with no turns goes with its first question: the
// model is told, and the saved turn has it unless the log already does.
func TestAPageQuestionCarriesWhatWasDoneBeforeIt(t *testing.T) {
	for name, tc := range map[string]struct {
		inLog bool
		saved string
	}{
		"not in the log": {false, "before it, undid revision 1"},
		"in the log":     {true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := toolProvider(t, [2]string{"", "an answer"})
			path, _ := editCmdRun(t)
			if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
				t.Fatal(err)
			}
			if tc.inLog {
				if noted, err := noteEdit(path, ui.Note{ID: "n1", Edit: "undid revision 1"}); !noted || err != nil {
					t.Fatal(noted, err)
				}
			}
			base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)
			webPost(t, base+"/api/ask", `{"run":"`+filepath.Base(path)+`","question":"What was undone?","before":[{"id":"n1","edit":"undid revision 1"}]}`)
			wantRequest(t, *bodies, 0, []string{"Before this question", "undid revision 1"}, nil)
			if turns := savedTurns(t, path); len(turns) != 2 || turns[1].Edit != tc.saved {
				t.Errorf("turns = %+v, want the edit %q", turns, tc.saved)
			}
		})
	}
}

// The page learns from a button whether its note is in the log.
func TestAButtonSaysWhetherItsNoteWasLogged(t *testing.T) {
	path, m := editCmdRun(t)
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return Deps{}, nil }, nil)
	for head, report := range []string{"Acme is quick.", "Acme is slow."} {
		if _, _, err := ui.SaveRevision(path, m, head, report, ""); err != nil {
			t.Fatal(err)
		}
	}
	undo := func() string {
		t.Helper()
		return webPost(t, base+"/api/edit", `{"run":"`+filepath.Base(path)+`","action":"undo"}`)
	}
	if got := undo(); strings.Contains(got, `"waiting":[]`) {
		t.Errorf("with no question in the log: %s", got)
	}
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := undo(); !strings.Contains(got, `"waiting":[]`) {
		t.Errorf("with a question in the log: %s", got)
	}
}

// readOnlyLog saves a question about the run at path, then makes its chat
// log one that can be read and not written, until the returned func is
// called.
func readOnlyLog(t *testing.T, path string) (writable func()) {
	t.Helper()
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	mode := func(m os.FileMode) {
		t.Helper()
		if err := os.Chmod(ui.ChatLog(path), m); err != nil {
			t.Fatal(err)
		}
	}
	mode(0o444)
	if f, err := os.OpenFile(ui.ChatLog(path), os.O_RDWR, 0); err == nil {
		_ = f.Close()
		t.Skip("file modes do not hold for this user")
	}
	return func() { mode(0o644) }
}

// checkUndoSavedOnce checks that the undo no line could be written for is on
// the question asked after it, and nowhere else.
func checkUndoSavedOnce(t *testing.T, path string) {
	t.Helper()
	turns := savedTurns(t, path)
	if len(turns) != 2 || turns[0].Edit != "" || turns[1].Edit != "before it, "+undid1 {
		t.Errorf("turns = %+v, want the undo on the second question alone", turns)
	}
}

const undid1 = "undid revision 1; the original report is in effect"

// unwritableRun is a run with a revision to undo and a question in its chat
// log, which cannot be written until writable is called.
func unwritableRun(t *testing.T) (d Deps, path string, writable func()) {
	t.Helper()
	url, _ := toolProvider(t, [2]string{"", "an answer"})
	path, m := editCmdRun(t)
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
		t.Fatal(err)
	}
	return editCmdDeps(url), path, readOnlyLog(t, path)
}

// A note whose write failed was taken for logged, or forgotten once it was on
// a turn of the conversation, which the log's copy of that turn never got: it
// was nowhere. It waits for the next question, with or without earlier turns.
func TestANoteThatCouldNotBeWrittenIsSavedWithTheNextQuestion(t *testing.T) {
	for name, fresh := range map[string]bool{"continued": false, "--fresh": true} {
		t.Run(name, func(t *testing.T) {
			d, path, writable := unwritableRun(t)
			chat := conversation(t, d, path, fresh)
			if _, _, err := chat.edit("undo"); err != nil || chat.unsaved == nil {
				t.Fatalf("undo: %v, unsaved %v; want it done and not saved", err, chat.unsaved)
			}
			// A question that cannot be saved either leaves it waiting.
			if _, _, err := chat.ask(t.Context(), "Lost?"); err != nil || chat.unsaved == nil {
				t.Fatalf("ask: %v, unsaved %v; want an answer, not saved", err, chat.unsaved)
			}
			writable()
			for _, q := range []string{"Second?", "Third?"} {
				if _, _, err := chat.ask(t.Context(), q); err != nil || chat.unsaved != nil {
					t.Fatal(err, chat.unsaved)
				}
			}
			turns := savedTurns(t, path)
			if len(turns) != 3 || turns[0].Edit != "" || turns[1].Edit != "before it, "+undid1 || turns[2].Edit != "" {
				t.Errorf("turns = %+v, want the undo on the second question alone", turns)
			}
		})
	}
}

// The next write that succeeds may be another edit's.
func TestANoteThatCouldNotBeWrittenIsSavedWithTheNextEdit(t *testing.T) {
	d, path, writable := unwritableRun(t)
	chat := conversation(t, d, path, false)
	chat.note("first")
	writable()
	chat.note("second")
	if _, _, err := chat.ask(t.Context(), "Second?"); err != nil {
		t.Fatal(err)
	}
	turns := savedTurns(t, path)
	if len(turns) != 2 || turns[0].Edit != "first; second" || turns[1].Edit != "" {
		t.Errorf("turns = %+v, want both edits on the first question alone", turns)
	}
}

// The page is told whether the log has what it waits to have saved, and sends
// back what it has not, whatever turns it shows.
func TestThePageHandsBackANoteThatCouldNotBeWritten(t *testing.T) {
	setup := func(t *testing.T) (base, run, path string, before []web.Before, writable func()) {
		d, path, writable := unwritableRun(t)
		run = filepath.Base(path)
		base, _ = startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return d, nil }, nil)
		var got struct {
			Edit    struct{ Note, NoteID string }
			Waiting []string
		}
		if err := json.Unmarshal([]byte(webPost(t, base+"/api/edit", `{"run":"`+run+`","action":"undo"}`)), &got); err != nil {
			t.Fatal(err)
		}
		if got.Edit.Note != undid1 || got.Edit.NoteID == "" || !slices.Equal(got.Waiting, []string{got.Edit.NoteID}) {
			t.Fatalf("undo = %+v, want a note that is not logged", got)
		}
		return base, run, path, []web.Before{{ID: got.Edit.NoteID, Edit: got.Edit.Note, Told: true}}, writable
	}
	body := func(v map[string]any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	t.Run("with a question", func(t *testing.T) {
		base, run, path, before, writable := setup(t)
		req := body(map[string]any{"run": run, "question": "Second?", "before": before,
			"turns": []web.Turn{{Question: "First?", Answer: "a", Edit: undid1}}})
		if got := webPost(t, base+"/api/ask", req); !strings.Contains(got, `"waiting":["`) {
			t.Errorf("a question that could not be saved: %s", got)
		}
		writable()
		if got := webPost(t, base+"/api/ask", req); !strings.Contains(got, `"waiting":[]`) {
			t.Errorf("a question that was saved: %s", got)
		}
		checkUndoSavedOnce(t, path)
	})
	t.Run("with an edit", func(t *testing.T) {
		base, run, path, before, writable := setup(t)
		writable()
		m, err := ui.LoadMeta(path)
		if err != nil {
			t.Fatal(err)
		}
		edits, err := ui.LoadEdits(path, m)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := ui.SaveRevision(path, m, edits.Head, "Acme is slow.", ""); err != nil {
			t.Fatal(err)
		}
		if got := webPost(t, base+"/api/edit", body(map[string]any{"run": run, "action": "undo", "before": before})); !strings.Contains(got, `"waiting":[]`) {
			t.Errorf("an edit that was saved: %s", got)
		}
		if turns := savedTurns(t, path); len(turns) != 1 || !strings.HasPrefix(turns[0].Edit, undid1+"; undid revision 2") {
			t.Errorf("turns = %+v, want both undos on the question, once", turns)
		}
	})
}

// A page whose reply was lost sends again the note that was saved with it,
// which was then saved twice: by the server that saved it, or by the one
// started after that stopped.
func TestANoteSentAgainAfterALostReplyIsSavedOnce(t *testing.T) {
	for _, first := range []string{"ask", "edit"} {
		for name, restart := range map[string]bool{"same server": false, "restarted": true} {
			t.Run(first+"/"+name, func(t *testing.T) { checkSentAgain(t, first, restart) })
		}
	}
}

// checkSentAgain sends a note with a request of the kind first, whose reply
// the page is taken never to see, and again with a question.
func checkSentAgain(t *testing.T, first string, restart bool) {
	t.Helper()
	url, bodies := toolProvider(t, [2]string{"", "an answer"})
	path, m := editCmdRun(t)
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
		t.Fatal(err)
	}
	serve := func() string {
		base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)
		return base
	}
	rest := `"run":"` + filepath.Base(path) + `","before":[{"id":"n1","edit":"discarded the edit"}]}`
	send := map[string]string{"ask": `{"question":"Again?",` + rest, "edit": `{"action":"undo",` + rest}
	base := serve()
	webPost(t, base+"/api/"+first, send[first])
	if restart {
		base = serve()
	}
	if got := webPost(t, base+"/api/ask", send["ask"]); !strings.Contains(got, `"waiting":[]`) {
		t.Errorf("the page is not told that the note is saved: %s", got)
	}
	all := ""
	for _, turn := range savedTurns(t, path) {
		all += turn.Edit + "\n"
	}
	if strings.Count(all, "discarded the edit") != 1 {
		t.Errorf("edits saved:\n%s\nwant the note once", all)
	}
	// The page has it on no turn yet, so the model is still told.
	wantRequest(t, *bodies, len(*bodies)-1, []string{"discarded the edit"}, nil)
}

// modelDuring is a model that calls during before each answer.
func modelDuring(t *testing.T, during func()) (url string) {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		during()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "an answer"}}}})
	}))
	t.Cleanup(model.Close)
	return model.URL
}

// notedServer is a run with a question in its chat log, asked about with a
// model that calls during before each answer.
func notedServer(t *testing.T, during func(path string)) (path string, serve func() string) {
	t.Helper()
	path, _ = editCmdRun(t)
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	url := modelDuring(t, func() { during(path) })
	return path, func() string {
		base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)
		return base
	}
}

// checkNotedOnce checks that the note n1 is in the log at path once.
func checkNotedOnce(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(ui.ChatLog(path))
	if n := strings.Count(string(data), "discarded the edit"); err != nil || n != 1 {
		t.Errorf("the note is in the log %d times, %v:\n%s", n, err, data)
	}
}

// The log was searched for the note before the model answered, so one
// replaced meanwhile was said to have a note it never got.
func TestALogReplacedDuringTheAnswerGetsTheNote(t *testing.T) {
	var calls atomic.Int32
	path, serve := notedServer(t, func(path string) {
		if calls.Add(1) != 2 {
			return
		}
		if err := replaceLog(path); err != nil {
			t.Error(err)
		}
	})
	base := serve()
	req := `{"run":"` + filepath.Base(path) + `","question":"Again?","before":[{"id":"n1","edit":"discarded the edit"}]}`
	for range 2 {
		if got := webPost(t, base+"/api/ask", req); !strings.Contains(got, `"waiting":[]`) {
			t.Errorf("the page is not told that the note is saved: %s", got)
		}
	}
	if turns := savedTurns(t, path); len(turns) != 2 || turns[0].Question != "Other?" {
		t.Fatalf("turns = %+v, want the replaced log and the question", turns)
	}
	checkNotedOnce(t, path)
}

// Two servers answering the same retry at once both found the note missing,
// and both wrote it.
func TestANoteSentToTwoServersAtOnceIsSavedOnce(t *testing.T) {
	var both sync.WaitGroup
	both.Add(2)
	path, serve := notedServer(t, func(string) { both.Done(); both.Wait() })
	req := `{"run":"` + filepath.Base(path) + `","question":"Again?","before":[{"id":"n1","edit":"discarded the edit"}]}`
	var asked sync.WaitGroup
	for _, base := range []string{serve(), serve()} {
		asked.Go(func() {
			r, err := http.Post(base+"/api/ask", "application/json", strings.NewReader(req))
			if err != nil {
				t.Error(err)
				return
			}
			_ = r.Body.Close()
		})
	}
	asked.Wait()
	if turns := savedTurns(t, path); len(turns) != 3 {
		t.Errorf("turns = %+v, want both questions after the first", turns)
	}
	checkNotedOnce(t, path)
}

// replaceLog puts a chat log with another question in the place of path's.
func replaceLog(path string) error {
	next := path + ".next"
	return errors.Join(os.WriteFile(next, []byte(`{"question":"Other?","answer":"b"}`+"\n"), 0o644),
		os.Rename(next, ui.ChatLog(path)))
}

// An undo in a tab with no turns, saved on another's question, was then
// taken for saved for good: a log replaced before the tab's first question
// was written got the question without it.
func TestALogReplacedAfterANoteWasSavedGetsIt(t *testing.T) {
	path, serve := notedServer(t, func(path string) {
		if err := replaceLog(path); err != nil {
			t.Error(err)
		}
	})
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
		t.Fatal(err)
	}
	base, run := serve(), filepath.Base(path)
	var undo struct {
		Edit    struct{ Note, NoteID string }
		Waiting []string
	}
	if err := json.Unmarshal([]byte(webPost(t, base+"/api/edit", `{"run":"`+run+`","action":"undo"}`)), &undo); err != nil {
		t.Fatal(err)
	}
	if len(undo.Waiting) > 0 || undo.Edit.NoteID == "" {
		t.Fatalf("undo = %+v, want it saved, with an ID", undo)
	}
	req, _ := json.Marshal(map[string]any{"run": run, "question": "Second?",
		"before": []web.Before{{ID: undo.Edit.NoteID, Edit: undo.Edit.Note}}})
	if got := webPost(t, base+"/api/ask", string(req)); !strings.Contains(got, `"waiting":[]`) {
		t.Errorf("the page is not told that the note is saved: %s", got)
	}
	turns := savedTurns(t, path)
	if len(turns) != 2 || turns[0].Question != "Other?" || turns[1].Edit != "before it, "+undid1 {
		t.Errorf("turns = %+v, want the undo with the question in the new log", turns)
	}
}

// The same in a terminal's --fresh conversation.
func TestALogReplacedAfterAFreshNoteWasSavedGetsIt(t *testing.T) {
	d, path, writable := unwritableRun(t)
	writable()
	chat := conversation(t, d, path, true)
	if _, _, err := chat.edit("undo"); err != nil || len(chat.waiting) > 0 {
		t.Fatalf("undo: %v, waiting %v", err, chat.waiting)
	}
	if err := replaceLog(path); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"Second?", "Third?"} {
		if _, _, err := chat.ask(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	turns := savedTurns(t, path)
	if len(turns) != 3 || turns[1].Edit != "before it, "+undid1 || turns[2].Edit != "" {
		t.Errorf("turns = %+v, want the undo with the first question in the new log alone", turns)
	}
}

// replaceDir moves the directory of the run at path away and puts another
// there, with a run of the same name whose report and question are its own.
// It returns where the first went. Windows does not move a directory that is
// open, as a conversation's is: moved is then false and nothing has changed.
func replaceDir(t *testing.T, path string) (to string, moved bool) {
	t.Helper()
	dir := filepath.Dir(path)
	to = dir + "-moved"
	if err := os.Rename(dir, to); err != nil {
		if runtime.GOOS != "windows" {
			t.Error(err)
		}
		return dir, false
	}
	if err := errors.Join(os.Mkdir(dir, 0o755),
		os.WriteFile(path, []byte(`{"question":"Other run?","report":"Bolt is slow."}`), 0o644),
		appendTurn(path, agent.Turn{Question: "Other?", Answer: "b"}, "")); err != nil {
		t.Error(err)
	}
	return to, true
}

// checkDirs checks the questions saved with the run at path, in the directory
// it was moved to, and that one put in its place has its own alone.
func checkDirs(t *testing.T, path, to string, moved bool, want ...string) {
	t.Helper()
	questions := func(path string) (qs []string) {
		for _, turn := range savedTurns(t, path) {
			qs = append(qs, turn.Question)
		}
		return qs
	}
	if got := questions(filepath.Join(to, filepath.Base(path))); !slices.Equal(got, want) {
		t.Errorf("the run's directory has %q, want %q", got, want)
	}
	if got := questions(path); moved && !slices.Equal(got, []string{"Other?"}) {
		t.Errorf("the other directory has %q, want its own question alone", got)
	}
}

// The run's directory was opened by its path for each save, so one put in
// its place while the model was answering got the answer.
func TestAnAnswerStaysWithTheDirectoryItsRunWasReadIn(t *testing.T) {
	path, _ := editCmdRun(t)
	var to string
	var moved bool
	url := modelDuring(t, func() { to, moved = replaceDir(t, path) })
	if out, errOut := askOnce(t, editCmdDeps(url), path, "-p", "First?"); !strings.Contains(out, "an answer") || errOut != "" {
		t.Errorf("stdout = %q, stderr = %q", out, errOut)
	}
	checkDirs(t, path, to, moved, "First?")
}

// The report in effect is read by the run's path for each question: one
// asked after another directory was put there was about that one's report,
// and saved with the run's own questions.
func TestAQuestionAfterTheDirectoryWasReplacedIsRefused(t *testing.T) {
	path, _ := editCmdRun(t)
	calls := 0
	url := modelDuring(t, func() { calls++ })
	chat := conversation(t, editCmdDeps(url), path, false)
	if _, _, err := chat.ask(t.Context(), "First?"); err != nil {
		t.Fatal(err)
	}
	to, moved := replaceDir(t, path)
	if !moved {
		t.Skip("an open directory cannot be moved here")
	}
	if _, _, err := chat.ask(t.Context(), "Second?"); err == nil || !strings.Contains(err.Error(), "moved or replaced") {
		t.Errorf("ask = %v, want it refused", err)
	}
	if _, _, err := chat.edit("undo"); err == nil || !strings.Contains(err.Error(), "moved or replaced") {
		t.Errorf("undo = %v, want it refused", err)
	}
	if calls != 1 {
		t.Errorf("the model was asked %d times, want once", calls)
	}
	checkDirs(t, path, to, moved, "First?")
}

// The page's question was checked against the served directory and the run
// then read by its path: one replaced in between was answered about, and the
// answer saved with the served run's questions.
func TestAPageQuestionAboutAReplacedDirectoryIsRefused(t *testing.T) {
	path, _ := editCmdRun(t)
	calls := 0
	d := editCmdDeps(modelDuring(t, func() { calls++ }))
	var to string
	moved := false
	// The settings are loaded after the check and before the run is read.
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) {
		to, moved = replaceDir(t, path)
		return d, nil
	}, nil)
	r, err := http.Post(base+"/api/ask", "application/json", strings.NewReader(`{"run":"`+filepath.Base(path)+`","question":"First?"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if !moved {
		t.Skip("an open directory cannot be moved here")
	}
	if r.StatusCode == http.StatusOK || !strings.Contains(string(body), "moved or replaced") || calls != 0 {
		t.Errorf("ask = %d %s after %d model calls, want it refused", r.StatusCode, body, calls)
	}
	checkDirs(t, path, to, moved)
}

// On a disk with no locks one note that waits had every later one, saved with
// its question, taken to wait too.
func TestOnlyTheNotesNotSavedWait(t *testing.T) {
	tk := &talk{before: []web.Before{{ID: "old", Edit: "a"}, {ID: "saved", Edit: "b"}, {ID: "untold", Edit: "c"}},
		unsaved: &ui.NotesWait{IDs: []string{"old"}}}
	tk.before[0].Told, tk.before[1].Told = true, true
	tk.settle(false, false)
	if !slices.Equal(tk.waiting, []string{"old"}) {
		t.Errorf("waiting = %v, want the one not saved", tk.waiting)
	}
	if len(tk.before) != 2 || tk.before[0].ID != "old" || tk.before[1].ID != "untold" {
		t.Errorf("kept %+v, want the one not saved and the one not told", tk.before)
	}
}

// replaceRun writes another run over the one at path, with its own chat log.
func replaceRun(t *testing.T, path string) {
	t.Helper()
	if err := errors.Join(os.WriteFile(path, []byte(`{"question":"Other run?","report":"Bolt is slow."}`), 0o644), replaceLog(path)); err != nil {
		t.Error(err)
	}
}

// checkOther checks that the run replaceRun put at path has its own question
// alone.
func checkOther(t *testing.T, path string) {
	t.Helper()
	if turns := savedTurns(t, path); len(turns) != 1 || turns[0].Question != "Other?" {
		t.Errorf("the other run has %+v, want its own question alone", turns)
	}
}

// Another run written over the first while the model was answering, in the
// same directory, got the answer about the first in its chat log.
func TestAnAnswerIsNotSavedWithARunWrittenOverItsOwn(t *testing.T) {
	t.Run("terminal", func(t *testing.T) {
		path, _ := editCmdRun(t)
		url := modelDuring(t, func() { replaceRun(t, path) })
		chat := conversation(t, editCmdDeps(url), path, false)
		if a, _, err := chat.ask(t.Context(), "First?"); a != "an answer" || err != nil || !errors.Is(chat.unsaved, ui.ErrReplaced) {
			t.Errorf("ask = %q, %v, unsaved %v; want the answer, not saved", a, err, chat.unsaved)
		}
		// The edits at the path are the other run's now.
		if _, _, err := chat.ask(t.Context(), "Second?"); !errors.Is(err, ui.ErrReplaced) {
			t.Errorf("the next question: %v, want it refused", err)
		}
		checkOther(t, path)
	})
	t.Run("page", func(t *testing.T) {
		path, serve := notedServer(t, func(path string) { replaceRun(t, path) })
		if got := webPost(t, serve()+"/api/ask", `{"run":"`+filepath.Base(path)+`","question":"Second?"}`); !strings.Contains(got, "an answer") {
			t.Errorf("the question went unanswered: %s", got)
		}
		checkOther(t, path)
	})
}

// A note the page sent to be told alone, older ones being still unsaved, is
// not saved ahead of them.
func TestANoteToBeSavedLaterIsOnlyTold(t *testing.T) {
	path, serve := notedServer(t, func(string) {})
	got := webPost(t, serve()+"/api/ask", `{"run":"`+filepath.Base(path)+`","question":"Second?","before":[{"id":"n1","edit":"one"},{"id":"n9","edit":"nine","later":true}]}`)
	if !strings.Contains(got, `"waiting":["n9"]`) {
		t.Errorf("the page is not told which note waits: %s", got)
	}
	if turns := savedTurns(t, path); len(turns) != 2 || turns[1].Edit != "before it, one" {
		t.Errorf("turns = %+v, want the first note alone", turns)
	}
	if did := untold([]web.Before{{Edit: "one"}, {Edit: "nine", Later: true}}); !slices.Equal(did, []string{"one", "nine"}) {
		t.Errorf("the model is told %q, want both", did)
	}
}

// appendTurn is ui.AppendTurnInRoot for the run at path, whichever it is.
func appendTurn(path string, t agent.Turn, id string, before ...ui.Note) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(ui.AppendTurnInRoot(root, filepath.Base(path), func() (string, error) { return "", nil }, t, id, before...), root.Close())
}

// noteEdit is ui.NoteEditInRoot for the run at path, whichever it is.
func noteEdit(path string, did ui.Note, before ...ui.Note) (bool, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	noted, err := ui.NoteEditInRoot(root, filepath.Base(path), func() (string, error) { return "", nil }, did, before...)
	return noted, errors.Join(err, root.Close())
}

// Switching the model read the run again and gave it the conversation and the
// edits waiting to be told, whichever run was there by then.
func TestSwitchingTheModelLeavesAConversationWhoseRunWasReplaced(t *testing.T) {
	url, bodies := toolProvider(t, [2]string{"", "an answer"})
	path, _ := editCmdRun(t)
	if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "a"}, ""); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(&errOut)
	cmd.SetErr(&errOut)
	cmd.SetContext(t.Context())
	s := newSession(cmd, editCmdDeps(url), false)
	t.Cleanup(s.leave)
	s.reopen(path)
	s.chat.before = []web.Before{{Edit: "undid revision 1"}}
	replaceRun(t, path)
	s.reconnect(editCmdDeps(url))
	if s.chat != nil || s.run != "" {
		t.Errorf("the conversation goes on about %q", s.run)
	}
	if !strings.Contains(errOut.String(), "replaced by another run") {
		t.Errorf("the reader is not told: %s", errOut.String())
	}
	if len(*bodies) != 0 {
		t.Errorf("%d model requests, want none", len(*bodies))
	}
	checkOther(t, path)
}

// A tab left open on a run sent its conversation, or an undo, to the one
// written over it: the two have the same name.
func TestATabOnAReplacedRunIsRefused(t *testing.T) {
	path, serve := notedServer(t, func(string) { t.Error("the model was asked") })
	base := serve()
	was := loadedRun(t, base, filepath.Base(path))
	replaceRun(t, path)
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Bolt is quick.", ""); err != nil {
		t.Fatal(err)
	}
	run := `{"run":"` + filepath.Base(path) + `","loaded":` + was
	for url, body := range map[string]string{
		"/api/ask":  run + `,"question":"Second?","turns":[{"question":"First?","answer":"a"}]}`,
		"/api/edit": run + `,"action":"undo"}`,
	} {
		r, err := http.Post(base+url, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		said, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode == http.StatusOK || !strings.Contains(string(said), "reload the page") {
			t.Errorf("%s = %d %s, want it refused", url, r.StatusCode, said)
		}
	}
	if e, err := ui.LoadEdits(path, m); err != nil || e.Active() == nil {
		t.Errorf("the other run's revision was undone (%v)", err)
	}
	checkOther(t, path)
	// The tab that loaded the new one goes on.
	webPost(t, base+"/api/edit", `{"run":"`+filepath.Base(path)+`","loaded":`+loadedRun(t, base, filepath.Base(path))+`,"action":"undo"}`)
}

// loadedRun is what the page sends of the run name, as it loaded it.
func loadedRun(t *testing.T, base, name string) string {
	t.Helper()
	r, err := http.Get(base + "/reports/" + name)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	id := r.Header.Get("X-Drsh-Run")
	if id == "" || len(id) > 64 {
		t.Fatalf("the .json came with the run %q, want a short name", id)
	}
	return `"` + id + `"`
}

// Another run written over the first with the log left where it was had the
// first's conversation, on every surface.
func TestAConversationStaysWithItsRunWhenOnlyTheJSONIsReplaced(t *testing.T) {
	path, serve := notedServer(t, func(string) {})
	base, run := serve(), filepath.Base(path)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The question notedServer saved is as an earlier drsh saved it: it says
	// no run, and is the first's still.
	if _, turns := webChat(t, base, run); len(turns) != 1 {
		t.Fatalf("turns = %+v, want the one saved without a run", turns)
	}
	for _, part := range []string{"chat", "report", "revision"} {
		r, err := http.Get(base + "/api/" + part + "/" + run)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if id := `"` + r.Header.Get("X-Drsh-Run") + `"`; id != loadedRun(t, base, run) {
			t.Errorf("the %s is said to be of %s, want the .json's", part, id)
		}
	}
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, view, _, err := newWebTalks(nil, filepath.Dir(path), io.Discard).active(nil, run); err != nil || view.(revisionView).Markdown != ui.MetaMarkdown(m) {
		t.Errorf("the revision's Markdown = %+v, %v", view, err)
	}
	ask := func(q string) {
		webPost(t, base+"/api/ask", `{"run":"`+run+`","loaded":`+loadedRun(t, base, run)+`,"question":"`+q+`"}`)
	}
	check := func(when string, want ...string) {
		t.Helper()
		var page, term []string
		_, turns := webChat(t, base, run)
		for _, turn := range turns {
			page = append(page, turn.Question)
		}
		for _, turn := range conversation(t, editCmdDeps("http://127.0.0.1:1"), path, false).chat.Turns {
			term = append(term, turn.Question)
		}
		if !slices.Equal(page, want) || !slices.Equal(term, want) {
			t.Errorf("%s: the page has %q and the terminal %q, want %q", when, page, term, want)
		}
	}
	ask("Second?")
	check("the first run", "First?", "Second?")
	if err := os.WriteFile(path, []byte(`{"question":"Other run?","report":"Bolt is slow."}`), 0o644); err != nil {
		t.Fatal(err)
	}
	check("the second run")
	ask("Third?")
	check("the second run, asked about", "Third?")
	// Nothing of the first's was lost.
	if err := os.WriteFile(path, first, 0o644); err != nil {
		t.Fatal(err)
	}
	check("the first run, put back", "First?", "Second?")
}

// A question and an undo carried the report, and one over the request's limit
// could be asked nothing.
func TestARunWithALargeReportIsAskedAboutAndEdited(t *testing.T) {
	path, serve := notedServer(t, func(string) {})
	big, err := json.Marshal(map[string]string{"question": "Long run?", "report": strings.Repeat("Bolt is slow. ", 160_000)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Bolt is quick.", ""); err != nil {
		t.Fatal(err)
	}
	base := serve()
	req := `{"run":"` + filepath.Base(path) + `","loaded":` + loadedRun(t, base, filepath.Base(path))
	webPost(t, base+"/api/ask", req+`,"question":"Second?"}`)
	webPost(t, base+"/api/edit", req+`,"action":"undo"}`)
}

// The page opens a replay by its path, from a permalink. Its report came to be
// asked for where only the reports directory's own runs were served.
func TestAReplaysReportIsServedToThePage(t *testing.T) {
	path, serve := notedServer(t, func(string) {})
	dir, name := filepath.Dir(path), "replay/"+filepath.Base(path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Mkdir(filepath.Join(dir, "replay"), 0o755), os.WriteFile(filepath.Join(dir, name), data, 0o644)); err != nil {
		t.Fatal(err)
	}
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	base, arg := serve(), strings.ReplaceAll(name, "/", "%2F")
	id := loadedRun(t, base, arg)
	r, err := http.Get(base + "/api/revision/" + arg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	var got map[string]any
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("the revision = %d, %v", r.StatusCode, err)
	}
	if html, _ := got["html"].(string); !strings.Contains(html, "<p>") || got["markdown"] != ui.MetaMarkdown(m) || len(got) != 2 {
		t.Errorf("the revision = %v, want the report alone", got)
	}
	if of := `"` + r.Header.Get("X-Drsh-Run") + `"`; of != id {
		t.Errorf("the report is said to be of %s and the .json of %s", of, id)
	}
	if code, _ := webChat(t, base, arg); code != http.StatusBadRequest {
		t.Errorf("a replay's conversation = %d, want 400, which the page knows it by", code)
	}
}

// runEdits is the saved edits of the run whose .json is at path.
func runEdits(path string) (*ui.Edits, error) {
	m, err := ui.LoadMeta(path)
	if err != nil {
		return nil, err
	}
	return ui.LoadEdits(path, m)
}

// askHistory runs `drsh ask` with args where the configuration cannot be
// loaded, as without a key.
func askHistory(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, errors.New("no key") })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"ask"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

// wantInOrder checks that s has each of want, one after the other.
func wantInOrder(t *testing.T, s string, want ...string) {
	t.Helper()
	rest := s
	for _, w := range want {
		_, after, ok := strings.Cut(rest, w)
		if !ok {
			t.Fatalf("no %q in its place in:\n%s", w, s)
		}
		rest = after
	}
}

// drsh ask gave the model the earlier questions and had no way to show them.
func TestAskHistoryPrintsTheSavedConversation(t *testing.T) {
	path, _ := editCmdRun(t)
	out, errOut, err := askHistory(t, path, "--history")
	if err != nil || out != "" || errOut != "no questions have been asked about this run yet\n" {
		t.Errorf("never asked about: stdout %q, stderr %q, err %v", out, errOut, err)
	}
	for _, turn := range []agent.Turn{
		{Question: "First?", Answer: "answer one", Edit: "saved revision 1"},
		{Question: "Second?", Answer: "answer two"},
	} {
		if err := appendTurn(path, turn, ""); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, err = askHistory(t, path, "--history")
	if err != nil || errOut != "" {
		t.Errorf("stderr %q, err %v, want neither", errOut, err)
	}
	wantInOrder(t, out, "First?", "answer one", "Saved revision 1.", "Second?", "answer two")
}

// --history asks nothing: beside it, a question or --fresh would be dropped.
func TestAskHistoryIsRefusedWithAQuestion(t *testing.T) {
	path, _ := editCmdRun(t)
	for _, args := range [][]string{{"-p", "First?"}, {"--fresh"}} {
		_, _, err := askHistory(t, append([]string{path, "--history"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
			t.Errorf("%v: err = %v, want the flags refused together", args, err)
		}
	}
}

// /history was sent to the model as a question. It shows the whole log, also
// what a --fresh conversation is not given, which its model still is not.
func TestHistoryAtTheAskPromptAsksNoModel(t *testing.T) {
	for name, fresh := range map[string]bool{"continued": false, "--fresh": true} {
		t.Run(name, func(t *testing.T) {
			url, bodies := toolProvider(t, [2]string{"", "answer two"}, [2]string{"", "answer three"})
			path, _ := editCmdRun(t)
			if err := appendTurn(path, agent.Turn{Question: "First?", Answer: "answer one"}, ""); err != nil {
				t.Fatal(err)
			}
			cmd := New(func() (Deps, error) { return editCmdDeps(url), nil })
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetIn(strings.NewReader("Second?\n/history\nThird?\n"))
			args := []string{"ask", path}
			if fresh {
				args = append(args, "--fresh")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if errOut.String() != "" {
				t.Errorf("stderr = %q, want nothing", errOut.String())
			}
			// Second?'s answer as it was given, then the history.
			wantInOrder(t, out.String(), "answer two", "First?", "answer one", "Second?", "answer two", "answer three")
			if len(*bodies) != 2 {
				t.Fatalf("%d model requests, want one for each question", len(*bodies))
			}
			has, not := []string{"First?", "Second?", "Third?"}, []string{"/history"}
			if fresh {
				has, not = has[1:], append(not, "First?")
			}
			wantRequest(t, *bodies, 1, has, not)
			if got := savedTurns(t, path); len(got) != 3 {
				t.Errorf("%d turns saved, want the three questions: %+v", len(got), got)
			}
		})
	}
}

// A chat log that cannot be read fails --history, which has nothing else to
// give, and costs a conversation /history alone.
func TestAnUnreadableHistoryIsSaid(t *testing.T) {
	path, _ := editCmdRun(t)
	if err := os.Mkdir(ui.ChatLog(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const want = "the earlier questions could not be read"
	if out, _, err := askHistory(t, path, "--history"); err == nil || !strings.Contains(err.Error(), want) || out != "" {
		t.Errorf("--history: stdout %q, err %v, want %q", out, err, want)
	}
	url, _ := toolProvider(t, [2]string{"", "answer one"})
	out, errOut := askLines(t, editCmdDeps(url), path, "/history", "First?")
	if !strings.Contains(errOut, "error: "+want) || !strings.Contains(out, "answer one") {
		t.Errorf("/history: stdout %q, stderr %q, want the error and then the answer", out, errOut)
	}
}
