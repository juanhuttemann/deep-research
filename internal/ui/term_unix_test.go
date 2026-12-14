//go:build linux

// openPTY uses Linux's /dev/pts ioctls (TIOCSPTLCK, TIOCGPTN), which darwin
// and the BSDs do not define: under a unix tag this file stopped every macOS
// `go test` from compiling.

package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPTY returns the master and slave ends of a new pseudo-terminal.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { m.Close() })

	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("TIOCSPTLCK: %v", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("TIOCGPTN: %v", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open slave: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return m, s
}

// TestRawTermSizeOnPTY exercises rawTermSize against a real terminal.
//
// This is the case a pipe cannot reach: the previous implementation asked for
// TCGETS, so the kernel wrote a ~60-byte struct termios through a pointer to
// an 8-byte unix.Winsize and smashed the stack. On a pipe TCGETS fails with
// ENOTTY before writing, which is why every piped test passed.
func TestRawTermSizeOnPTY(t *testing.T) {
	master, slave := openPTY(t)

	want := unix.Winsize{Row: 24, Col: 80}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &want); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}

	rows, cols := rawTermSize(slave)
	if rows != 24 || cols != 80 {
		t.Fatalf("rawTermSize = %dx%d, want 24x80", rows, cols)
	}
	if !IsTTYFile(slave) {
		t.Error("IsTTYFile said a PTY is not a terminal")
	}
}

// TestRawTermSizeOnPipe keeps the non-terminal path honest.
func TestRawTermSizeOnPipe(t *testing.T) {
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()

	if rows, cols := rawTermSize(wr); rows != 0 || cols != 0 {
		t.Errorf("rawTermSize on a pipe = %dx%d, want 0x0", rows, cols)
	}
	if IsTTYFile(wr) {
		t.Error("IsTTYFile said a pipe is a terminal")
	}
}

func TestMarkdownOnTerminal(t *testing.T) {
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}
	body := "# Report\n\n**Finding**\n"
	for _, tc := range []struct {
		name    string
		noColor bool
		env     string
		term    string
		styled  bool
	}{
		{name: "terminal", term: "xterm-256color", styled: true},
		{name: "flag", term: "xterm-256color", noColor: true},
		{name: "environment", term: "xterm-256color", env: "1"},
		{name: "dumb", term: "dumb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.env)
			t.Setenv("TERM", tc.term)
			t.Setenv("GLAMOUR_STYLE", "dark")
			got := FormatMarkdown(slave, body, tc.noColor)
			if tc.styled {
				if !strings.Contains(got, "\x1b[") || strings.Contains(got, "**Finding**") {
					t.Errorf("expected rendered Markdown: %q", got)
				}
			} else if got != body {
				t.Errorf("expected unchanged Markdown: %q", got)
			}
		})
	}
}

func TestSpinPaintsAFrameAndErasesOnStop(t *testing.T) {
	var buf bytes.Buffer
	_, stop := spin(&buf, "Planning research")
	stop() // must not block, and must clean the row up behind it
	out := buf.String()
	if !strings.Contains(out, "Planning research") {
		t.Errorf("spinner never painted its message: %q", out)
	}
	if !strings.HasSuffix(out, "\r"+eraseLine) {
		t.Errorf("spinner left its row on screen: %q", out)
	}
}

// A planning status wider than the terminal wrapped, and \r only returned to
// the wrapped row, so each repaint left a copy of the first row behind.
func TestSpinFitsTheTerminalWidth(t *testing.T) {
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 40}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	set, stop := spin(slave, "Planning research")
	set("asking deepseek/deepseek-v4.1-flash for sub-topics (up to 2m0s)")
	time.Sleep(2 * tickInterval)
	stop()

	if err := master.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Skipf("SetReadDeadline: %v", err)
	}
	var out []byte
	buf := make([]byte, 4096)
	for !bytes.HasSuffix(out, []byte("\r"+eraseLine)) {
		n, err := master.Read(buf)
		if err != nil {
			t.Fatalf("read %q: %v", out, err)
		}
		out = append(out, buf[:n]...)
	}
	for frame := range strings.SplitSeq(string(out), "\r") {
		if w := dispWidth(strings.TrimPrefix(frame, eraseLine)); w >= 40 {
			t.Errorf("frame is %d columns on a 40-column terminal: %q", w, frame)
		}
	}
}

// Keys typed while the plan was still being made were flushed silently when
// raw mode began, so an Enter pressed during planning vanished and the brief
// sat waiting with nothing to say why. They are still not acted on — no one
// can confirm a plan before seeing it — but they are counted so the brief can
// say so.
func TestKeysTypedBeforeRawModeAreCountedNotApplied(t *testing.T) {
	master, slave := openPTY(t)
	if _, err := master.Write([]byte("q\r")); err != nil {
		t.Fatal(err)
	}
	in, err := newTTYInput(slave)
	if err != nil {
		t.Skipf("raw mode: %v", err)
	}
	defer in.Close()
	tr := in.(*ttyReader)
	if tr.ignored != 2 {
		t.Errorf("ignored = %d, want the 2 keys typed before raw mode", tr.ignored)
	}
	if b, err := tr.NextWithin(50 * time.Millisecond); err == nil {
		t.Errorf("a key typed before the brief was delivered: %q", b)
	}
}

// The planning spinner animated under NO_COLOR, --no-color and TERM=dumb,
// each frame an erase-line escape. There it prints what a log gets: a line
// per status, so the wait is still explained.
func TestStatusSpinnerPrintsLinesWhereEscapesAreOff(t *testing.T) {
	for _, tc := range []struct {
		name, env, term string
		noColor         bool
		animates        bool
	}{
		{name: "terminal", term: "xterm-256color", animates: true},
		{name: "flag", term: "xterm-256color", noColor: true},
		{name: "environment", term: "xterm-256color", env: "1"},
		{name: "dumb", term: "dumb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.env)
			t.Setenv("TERM", tc.term)
			master, slave := openPTY(t)
			if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
				t.Skipf("TIOCSWINSZ: %v", err)
			}
			set, stop := StatusSpinner(slave, "Planning research", tc.noColor)
			set("waiting")
			set("waiting")
			stop()
			_ = slave.Close()
			b, _ := io.ReadAll(master) // ends with EIO once the slave is closed
			got := strings.ReplaceAll(string(b), "\r\n", "\n")
			if tc.animates {
				if !strings.Contains(got, "\r"+eraseLine) {
					t.Errorf("no animation on a terminal: %q", got)
				}
			} else if got != "Planning research\nwaiting\n" {
				t.Errorf("got %q, want a plain line per status", got)
			}
		})
	}
}

// A diff and its note coloured their rows under NO_COLOR and TERM=dumb when
// the caller had not worked that out itself.
func TestDiffAndNoteArePlainWhereEscapesAreOff(t *testing.T) {
	o := Outcome{Note: "saved revision 1", Diff: []DiffLine{{"-", "Acme is fast."}, {"+", "Acme is quick."}}}
	for _, tc := range []struct{ name, env, term string }{
		{"environment", "1", "xterm-256color"},
		{"dumb", "", "dumb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.env)
			t.Setenv("TERM", tc.term)
			var b bytes.Buffer
			PrintOutcome(&b, o, false)
			PrintOutcomeNote(&b, o, false)
			if got := b.String(); strings.Contains(got, "\x1b") || !strings.Contains(got, "+ Acme is quick.") || !strings.Contains(got, "Saved revision 1.") {
				t.Errorf("got %q, want the diff and note without escape codes", got)
			}
		})
	}
}
