package cli

// Regression tests that need a real terminal: a pseudo-terminal from
// openDoctorPTY, which is Linux-only (see doctor_linux_test.go).

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/update"
)

// `drsh update` still animated under NO_COLOR and --no-color, where doctor
// was silent. Its stdout is not asked about: only stderr holds the spinner.
func TestUpdateSpinsOnlyOnATerminalThatTakesEscapes(t *testing.T) {
	old := selfUpdate
	t.Cleanup(func() { selfUpdate = old })
	selfUpdate = func(_ context.Context, _ string, _ bool, progress func(update.Step)) (update.Result, error) {
		if progress != nil {
			progress(update.StepLatest)
		}
		return update.Result{Current: "v0.6.0", Latest: "v0.6.0", State: update.UpToDate}, nil
	}
	for _, tc := range escapeCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TERM", tc.term)
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			cmd.Version = "0.6.0"
			errOut, errText := stream(t, tc.errTTY)
			cmd.SetOut(io.Discard)
			cmd.SetErr(errOut)
			args := []string{"update", "--check"}
			if tc.flag {
				args = append(args, "--no-color")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			stderr := errText()
			spins := tc.errTTY && !tc.flag && tc.noColor == "" && tc.term != "dumb"
			if spins != strings.Contains(stderr, "drsh update") || !spins && stderr != "" {
				t.Errorf("spins = %v, stderr = %q", spins, stderr)
			}
		})
	}
}

// A bare drsh under TERM=dumb opened the start screen, drawn in place with
// cursor moves and colour a dumb terminal prints as text. It prints the
// help there, as on a pipe; on a terminal that takes escapes it still
// opens the screen.
func TestBareDrshOnADumbTerminalPrintsTheHelp(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		term string
		help bool
	}{{"dumb", true}, {"xterm-256color", false}} {
		t.Run(tc.term, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			_, tty := openDoctorPTY(t)
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			cmd.SetIn(tty)
			cmd.SetOut(tty)
			if got := drawsUI(cmd, false, false); got == tc.help {
				t.Errorf("drawsUI = %v under TERM=%s, want %v", got, tc.term, !tc.help)
			}
		})
	}
}

// stream is a command's output, a terminal or a pipe. text closes it and
// returns what was written, with the line discipline's \r\n put back to \n:
// any \r left is one the command wrote.
func stream(t *testing.T, tty bool) (w *os.File, text func() string) {
	t.Helper()
	var r *os.File
	if tty {
		r, w = openDoctorPTY(t)
	} else {
		var err error
		if r, w, err = os.Pipe(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	}
	got := make(chan string, 1)
	go func() {
		// A closed terminal ends the read with EIO, after all it was sent.
		b, _ := io.ReadAll(r)
		got <- string(b)
	}()
	return w, func() string {
		_ = w.Close()
		return strings.ReplaceAll(<-got, "\r\n", "\n")
	}
}

type escapeCase struct {
	name           string
	outTTY, errTTY bool
	noColor, term  string
	flag           bool
	widthless      bool // stdout's terminal does not know its size
	spins, colours bool
}

func escapeCases() []escapeCase {
	const xterm = "xterm-256color"
	return []escapeCase{
		{name: "terminal", outTTY: true, errTTY: true, term: xterm, spins: true, colours: true},
		{name: "stdout of unknown width", outTTY: true, errTTY: true, widthless: true, term: xterm, spins: true, colours: true},
		{name: "stdout piped", errTTY: true, term: xterm},
		{name: "stderr piped", outTTY: true, term: xterm, colours: true},
		{name: "both piped", term: xterm},
		{name: "--no-color", outTTY: true, errTTY: true, term: xterm, flag: true},
		{name: "NO_COLOR", outTTY: true, errTTY: true, term: xterm, noColor: "1"},
		{name: "TERM=dumb", outTTY: true, errTTY: true, term: "dumb"},
	}
}

// checkAskColours checks the colour of each part of an edit's turn on its
// own: one that lost its colour would hide behind the others.
func checkAskColours(t *testing.T, tc escapeCase, stdout string) {
	t.Helper()
	if got := strings.Contains(stdout, "\x1b["); got != tc.colours || strings.Contains(stdout, "\r") {
		t.Errorf("stdout coloured = %v, want %v, and no \\r: %q", got, tc.colours, stdout)
	}
	for part, code := range map[string]string{
		"removed line": "\x1b[31m", "added line": "\x1b[32m", "note": "\x1b[2m  Not saved yet",
	} {
		if got := strings.Contains(stdout, code); got != tc.colours {
			t.Errorf("%s coloured = %v, want %v: %q", part, got, tc.colours, stdout)
		}
	}
	// The answer is laid out to the terminal's width, so without one it
	// stays the Markdown it was written in.
	styled := tc.colours && !tc.widthless
	if strings.Contains(stdout, "\x1b[1medit") != styled || strings.Contains(stdout, "**edit**") == styled {
		t.Errorf("answer styled = %v, want %v: %q", !styled, styled, stdout)
	}
}

// `drsh ask` drew its spinner on stderr whatever the output was, and
// coloured the diff of an edit under NO_COLOR, under TERM=dumb and into a
// pipe, so scripts and logs held frames and escape codes.
func TestAskWritesEscapesOnlyToATerminalThatTakesThem(t *testing.T) {
	for _, tc := range escapeCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TERM", tc.term)
			t.Setenv("GLAMOUR_STYLE", "")
			url, _ := toolProvider(t,
				[2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is quick."}],"note":"reword"}`},
				[2]string{"", "Here is the **edit**."})
			path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cmd := New(func() (Deps, error) {
				return Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
					OpenAIModel: "test", ChatInstructions: "answer from the run", ModelCallTimeout: 5 * time.Second}}}, nil
			})
			out, outText := stream(t, tc.outTTY)
			if tc.widthless {
				if err := unix.IoctlSetWinsize(int(out.Fd()), unix.TIOCSWINSZ, &unix.Winsize{}); err != nil {
					t.Skipf("TIOCSWINSZ: %v", err)
				}
			}
			errOut, errText := stream(t, tc.errTTY)
			cmd.SetOut(out)
			cmd.SetErr(errOut)
			args := []string{"ask", path, "-p", "Say quick"}
			if tc.flag {
				args = append(args, "--no-color")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			stdout, stderr := outText(), errText()
			if !strings.Contains(stdout, "quick") || !strings.Contains(stdout, "Not saved yet") {
				t.Errorf("stdout lacks the edit or its note: %q", stdout)
			}
			checkAskColours(t, tc, stdout)
			if tc.spins {
				if !strings.Contains(stderr, "\r\x1b[0K") || !strings.Contains(stderr, "Reading the run's sources") {
					t.Errorf("no spinner on a terminal: %q", stderr)
				}
			} else if stderr != "" {
				t.Errorf("stderr = %q, want nothing", stderr)
			}
		})
	}
}

// The `ask ▸` prompt was coloured under NO_COLOR and TERM=dumb, and into a
// redirected stderr. It is written there, so stdout has no say in it.
func TestAskPromptIsColouredOnlyOnATerminalThatTakesIt(t *testing.T) {
	for _, tc := range escapeCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TERM", tc.term)
			path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cmd := New(func() (Deps, error) {
				return Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:0",
					OpenAIModel: "test", ChatInstructions: "answer from the run", ModelCallTimeout: time.Second}}}, nil
			})
			keys, in := openDoctorPTY(t)
			// An empty line, which ends the conversation at its first prompt.
			if _, err := keys.WriteString("\n"); err != nil {
				t.Fatal(err)
			}
			out, outText := stream(t, tc.outTTY)
			errOut, errText := stream(t, tc.errTTY)
			cmd.SetIn(in)
			cmd.SetOut(out)
			cmd.SetErr(errOut)
			args := []string{"ask", path}
			if tc.flag {
				args = append(args, "--no-color")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			coloured := tc.errTTY && !tc.flag && tc.noColor == "" && tc.term != "dumb"
			if got := errText(); got != ui.AskPrompt(!coloured) {
				t.Errorf("stderr = %q, want the prompt alone, coloured = %v", got, coloured)
			}
			if got := outText(); got != "" {
				t.Errorf("stdout = %q, want nothing", got)
			}
		})
	}
}
