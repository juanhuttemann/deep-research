package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// proposeStep is a model's call that proposes "quick" for "fast".
var proposeStep = [2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is quick."}],"note":"reword"}`}

const (
	proposedDiff = "- Acme is fast.\n  + Acme is quick.\n"
	takenBack    = "- Acme is quick.\n  + Acme is fast.\n"
)

func editCmdDeps(url string) Deps {
	return Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
		OpenAIModel: "test", ChatInstructions: "answer from the run", ModelCallTimeout: 5 * time.Second}}}
}

func editCmdRun(t *testing.T) (string, *ui.Meta) {
	t.Helper()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := ui.LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, m
}

// askLines types lines into `drsh ask <run.json>`.
func askLines(t *testing.T, d Deps, path string, lines ...string) (stdout, stderr string) {
	t.Helper()
	cmd := New(func() (Deps, error) { return d, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	cmd.SetArgs([]string{"ask", path})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String()
}

// sessionLines types lines at the ask prompt of a session open on the run,
// which a -p run's questions are too.
func sessionLines(t *testing.T, d Deps, path string, lines ...string) (stdout, stderr string) {
	t.Helper()
	cmd := New(func() (Deps, error) { return d, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	cmd.SetContext(t.Context())
	s := newSession(cmd, d, false)
	s.reopen(path)
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String()
}

// wantRequest checks that the nth request (from 0) says each of has and
// none of not.
func wantRequest(t *testing.T, bodies []string, n int, has, not []string) {
	t.Helper()
	if n >= len(bodies) {
		t.Fatalf("no request %d: %d sent", n, len(bodies))
	}
	for _, h := range has {
		if !strings.Contains(bodies[n], h) {
			t.Errorf("request %d lacks %q:\n%s", n, h, bodies[n])
		}
	}
	for _, h := range not {
		if strings.Contains(bodies[n], h) {
			t.Errorf("request %d says %q:\n%s", n, h, bodies[n])
		}
	}
}

// Both entry points act on an edit with no request of their own, and the
// next question's model has the report in effect and is told what was done.
// Each proposal takes two requests, the tool call and the answer.
func TestEditCommandsAskNoModel(t *testing.T) {
	for name, run := range map[string]func(*testing.T, Deps, string, ...string) (string, string){
		"drsh ask": askLines, "session": sessionLines,
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := toolProvider(t,
				proposeStep, [2]string{"", "Proposed."}, // 0, 1
				[2]string{"", "Saved, yes."},            // 2, after /save
				[2]string{"", "Undone, yes."},           // 3, after /undo
				proposeStep, [2]string{"", "Proposed."}, // 4, 5
				[2]string{"", "Dropped, yes."}) // 6, after /discard
			path, _ := editCmdRun(t)
			out, errOut := run(t, editCmdDeps(url), path,
				"Say quick", "/diff", "/save", "What now?",
				"/undo", "And now?",
				"Say quick again", "/discard", "/diff", "/save", "And then?")
			if len(*bodies) != 7 {
				t.Fatalf("%d requests, want the 7 of the questions", len(*bodies))
			}
			wantRequest(t, *bodies, 2, []string{"(Revision 1, edited", "Acme is quick.", "saved revision 1"}, []string{"is pending, not saved"})
			wantRequest(t, *bodies, 3, []string{"undid revision 1; the original report is in effect"}, []string{"(Revision 1, edited"})
			wantRequest(t, *bodies, 6, []string{"discarded the proposed edit"}, []string{"is pending, not saved", "(Revision 1, edited"})
			// The first proposal's diff, /diff's, and the second proposal's.
			if got := strings.Count(out, proposedDiff); got != 3 {
				t.Errorf("the proposed diff is shown %d times, want 3:\n%s", got, out)
			}
			if before, _, _ := strings.Cut(out, "Saved revision 1."); strings.Count(before, proposedDiff) != 2 {
				t.Errorf("/diff did not show the edit before the save:\n%s", out)
			}
			for _, want := range []string{"Not saved yet: /save keeps it, /discard drops it, /diff shows it whole, or say what to change.",
				"Saved revision 1.", takenBack, "Undid revision 1; the original report is in effect.", "Discarded the proposed edit."} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Count(errOut, "error: no edit is pending") != 2 {
				t.Errorf("/diff and /save with nothing pending: stderr = %q", errOut)
			}
			turns, err := ui.LoadTurns(path, "")
			if err != nil {
				t.Fatal(err)
			}
			// The commands are on the turns before them, not turns of their own.
			if len(turns) != 5 {
				t.Fatalf("%d turns logged, want the 5 questions: %+v", len(turns), turns)
			}
			if turns[0].Edit != "proposed an edit; saved revision 1" || turns[3].Edit != "proposed an edit; discarded the proposed edit" {
				t.Errorf("the commands are not noted on their turns: %+v", turns)
			}
			for _, turn := range turns {
				if strings.HasPrefix(turn.Question, "/") {
					t.Errorf("the command %q was logged", turn.Question)
				}
			}
		})
	}
}

// A command run before any question has no turn to be noted on: the first
// question is told of it all the same, and its turn keeps the note.
func TestEditCommandBeforeAnyQuestion(t *testing.T) {
	for name, run := range map[string]func(*testing.T, Deps, string, ...string) (string, string){
		"drsh ask": askLines, "session": sessionLines,
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := toolProvider(t, [2]string{"", "The edit."})
			path, m := editCmdRun(t)
			if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
				t.Fatal(err)
			}
			run(t, editCmdDeps(url), path, "/undo", "What did I just undo?", "Sure?")
			if len(*bodies) != 2 {
				t.Fatalf("%d requests, want 2", len(*bodies))
			}
			wantRequest(t, *bodies, 0, []string{"Acme is fast.", "undid revision 1"}, []string{"(Revision 1, edited"})
			wantRequest(t, *bodies, 1, []string{"before it, undid revision 1"}, []string{"Before this question"})
			turns, err := ui.LoadTurns(path, "")
			if err != nil || len(turns) != 2 || !strings.HasPrefix(turns[0].Edit, "before it, undid revision 1") || turns[1].Edit != "" {
				t.Errorf("turns = %+v, %v; want the two questions, the undo noted on the first", turns, err)
			}
		})
	}
}

// /model starts the conversation again on another model, which is still told
// of a command run before the first question.
func TestEditCommandNoteSurvivesAModelSwitch(t *testing.T) {
	first, asked := toolProvider(t, [2]string{"", "no"})
	second, bodies := toolProvider(t, [2]string{"", "The edit."})
	path, m := editCmdRun(t)
	if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetContext(t.Context())
	s := newSession(cmd, editCmdDeps(first), false)
	t.Cleanup(s.leave)
	s.reopen(path)
	s.editCommand("/undo")
	s.reconnect(editCmdDeps(second))
	s.ask("What did I just undo?")
	if len(*asked) != 0 || len(*bodies) != 1 {
		t.Fatalf("%d requests to the first model and %d to the second, want 0 and 1", len(*asked), len(*bodies))
	}
	wantRequest(t, *bodies, 0, []string{"Acme is fast.", "undid revision 1"}, []string{"(Revision 1, edited"})
}

// An unknown command at the ask prompt is answered with that box's commands.
func TestUnknownCommandAtTheAskPromptNamesTheEditCommands(t *testing.T) {
	url, bodies := toolProvider(t, [2]string{"", "no"})
	path, _ := editCmdRun(t)
	_, errOut := sessionLines(t, editCmdDeps(url), path, "/nope")
	if !strings.Contains(errOut, "unknown command /nope; the commands are /save, /discard, /undo, /diff, /resume") {
		t.Errorf("stderr = %q", errOut)
	}
	if len(*bodies) != 0 {
		t.Errorf("%d requests for an unknown command", len(*bodies))
	}
}
