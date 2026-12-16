package cli

// Regression tests that need a real terminal: a pseudo-terminal from
// openDoctorPTY, which is Linux-only (see doctor_linux_test.go).

import (
	"context"
	"io"
	"strings"
	"testing"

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
