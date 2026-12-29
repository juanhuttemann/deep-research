package ui

// Regression tests that need a real terminal: a pseudo-terminal from
// openPTY, which is Linux-only (see term_unix_test.go).

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// rawMode reports whether the terminal f addresses has echo and line
// editing off, as the live UI leaves it while it runs.
func rawMode(t *testing.T, f *os.File) bool {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(f.Fd()), tcGet)
	if err != nil {
		t.Fatal(err)
	}
	return tio.Lflag&(unix.ECHO|unix.ICANON) == 0
}

// The key reader's goroutine parked in read(2) on stdin and stayed there
// after the run: Close restored the terminal but nothing woke the read,
// which then waited for a whole line in canonical mode. It ends with Close.
func TestKeyReaderEndsWhenTheInputCloses(t *testing.T) {
	master, slave := openPTY(t)
	in, err := newTTYInput(slave)
	if err != nil {
		t.Skipf("raw mode: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := in.Next(); done <- err }()
	time.Sleep(50 * time.Millisecond) // the reader is waiting for a key
	in.Close()
	select {
	case err := <-done:
		if err != io.EOF {
			t.Errorf("reader ended with %v, want io.EOF", err)
		}
	case <-time.After(time.Second):
		_, _ = master.Write([]byte("x\n")) // let the stuck reader go
		t.Error("the key reader still waits for a key after Close")
	}
	if rawMode(t, slave) {
		t.Error("Close left the terminal raw")
	}
}

// A run killed from outside (kill, timeout(1), a closed terminal window)
// died with the terminal raw: no echo, no line editing, no cursor, because
// a signal's default action runs no defers. The terminal is given back
// before the signal ends the process.
func TestKilledRunGivesTheTerminalBack(t *testing.T) {
	if os.Getenv("UI_KILLED_RUN_HELPER") != "" {
		tty := os.NewFile(3, "tty")
		// A run that finished before the signal wrote its report to the
		// default reports/ beside the package, and one was committed.
		_, _ = Run(context.Background(), Options{
			Question:  "q",
			Assistant: &fakeAssistant{summary: "s"},
			Input:     tty,
			Stdout:    tty,
			Stderr:    tty,
			OutDir:    t.TempDir(),
		})
		return
	}
	// SIGQUIT's default action, a goroutine dump, ran no defer either.
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGQUIT} {
		t.Run(s.String(), func(t *testing.T) { killRun(t, s) })
	}
}

// killRun starts a run on a pseudo-terminal, sends it s once the terminal
// is raw, and checks the terminal was given back.
func killRun(t *testing.T, s syscall.Signal) {
	// Inherited by the helper: a dumb terminal is never put raw.
	t.Setenv("TERM", "xterm-256color")
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	go func() { _, _ = io.Copy(io.Discard, master) }() // the frame must not fill the pty
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledRunGivesTheTerminalBack$")
	cmd.Env = append(os.Environ(), "UI_KILLED_RUN_HELPER=1")
	cmd.ExtraFiles = []*os.File{slave}
	cmd.Stderr = io.Discard // SIGQUIT's goroutine dump
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !rawMode(t, slave); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("the run never put the terminal in raw mode")
		}
	}
	_ = cmd.Process.Signal(s)
	err := cmd.Wait()
	// The Go runtime ends a process on SIGQUIT itself, with exit status 2.
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); s == syscall.SIGTERM && (!ok || !ws.Signaled() || ws.Signal() != s) {
		t.Errorf("the run did not end by %s: %v", s, err)
	}
	if rawMode(t, slave) {
		t.Errorf("a run killed by %s left the terminal raw", s)
	}
}

// The questions were drawn on the run's own renderer, and the guard that
// gives the terminal back after them closed it: the brief that followed was
// never drawn, and the run sat waiting on a key for a screen nobody saw.
func TestBriefIsDrawnAfterTheQuestions(t *testing.T) {
	// A dumb terminal gets neither the questions nor the brief.
	t.Setenv("TERM", "xterm-256color")
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	// Esc at the first question, then q at the brief, each once its screen
	// is up.
	go func() {
		for _, step := range []struct{ shown, key string }{{"A FEW QUESTIONS FIRST", "\x1b"}, {"RESEARCH BRIEF", "q"}} {
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				mu.Lock()
				shown := bytes.Contains(screen.Bytes(), []byte(step.shown))
				mu.Unlock()
				if shown {
					time.Sleep(3 * keyPoll)
					_, _ = master.Write([]byte(step.key))
					break
				}
			}
		}
	}()
	done := make(chan RunResult, 1)
	go func() {
		res, err := Run(context.Background(), Options{
			Question: "q", Assistant: &fakeAssistant{questions: []Question{{Text: "Which?", Options: []string{"a", "b"}}}},
			OutDir: t.TempDir(), Input: slave, Stdout: slave, Stderr: slave, Clarify: true,
		})
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		done <- res
	}()
	select {
	case res := <-done:
		if !res.Cancelled {
			t.Errorf("the run was not cancelled at the brief: %+v", res)
		}
	case <-time.After(15 * time.Second):
		_, _ = master.Write([]byte("q"))
		t.Fatal("no brief after the questions")
	}
}

// Leaving a report's ask ▸ box drew the start screen in place, under the
// report, which still filled the screen. A terminal is cleared first; a
// pipe or a file gets no escape sequence.
func TestClearScreenClearsOnlyATerminal(t *testing.T) {
	master, slave := openPTY(t)
	// A pseudo-terminal with no size is not taken for a terminal.
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	ClearScreen(slave)
	buf := make([]byte, 64)
	n, err := master.Read(buf)
	if err != nil || string(buf[:n]) != cursorHome+eraseToEnd {
		t.Errorf("terminal got %q (%v), want the screen cleared", buf[:n], err)
	}
	var out bytes.Buffer
	ClearScreen(&out)
	if out.Len() > 0 {
		t.Errorf("a non-terminal got %q", out.String())
	}
}

// An instant run returned its plan before stopping the planning spinner,
// whose goroutine then repainted "Planning research" on the terminal for the
// rest of the process. Nothing is written once the plan is back.
func TestInstantPlanLeavesNoSpinnerBehind(t *testing.T) {
	// Where escapes are off there is no spinner to leave behind.
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	o := Options{Question: "q", Assistant: &fakeAssistant{}, DepthMode: "instant", SubTopics: 1, Stderr: slave}
	if _, err := o.buildPlan(context.Background(), Clarified{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * tickInterval)
	mu.Lock()
	before := screen.Len()
	mu.Unlock()
	time.Sleep(5 * tickInterval)
	mu.Lock()
	defer mu.Unlock()
	if screen.Len() != before || bytes.Contains(screen.Bytes(), []byte("Planning research")) {
		t.Errorf("the terminal was written to after the instant plan: %q", screen.String())
	}
}

// With stderr not a terminal (2>file) the ask box is not drawn, and the
// terminal was put raw anyway: the question was typed blind, with no echo
// or editing, and backspaces reached the model as bytes. The terminal stays
// cooked, and its own line editing applies.
func TestAskWithoutADrawnBoxReadsACookedLine(t *testing.T) {
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	go func() { _, _ = io.Copy(io.Discard, master) }()
	type answer struct {
		q  string
		ok bool
	}
	done := make(chan answer, 1)
	go func() {
		q, ok := Ask(slave, &bytes.Buffer{}, true, "back")
		done <- answer{q, ok}
	}()
	time.Sleep(100 * time.Millisecond)
	if rawMode(t, slave) {
		t.Error("the terminal went raw for a box that is not drawn")
	}
	_, _ = master.Write([]byte("helo\x7flo\n"))
	select {
	case a := <-done:
		if a.q != "hello" || !a.ok {
			t.Errorf("Ask = %q, %v; want the edited line", a.q, a.ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ask never returned")
	}
}

// The brief and the questions waited for a key with no regard for the run:
// past its deadline, or cancelled from the serve page, the process sat on
// the screen until a key came. The wait ends with the run's context.
func TestPickerWaitEndsWithTheRun(t *testing.T) {
	master, slave := openPTY(t)
	in, err := newTTYInput(slave)
	if err != nil {
		t.Skipf("raw mode: %v", err)
	}
	defer in.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan int, 1)
	go func() {
		_, action, _ := waitBrief(&keptInput{Input: ctxInput{Input: in, ctx: ctx}}, NewRenderer(io.Discard, Theme{}), newTestPlan("quick", nil))
		done <- action
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_, _ = master.Write([]byte("q"))
		t.Fatal("the brief still waits for a key after the run's deadline")
	}
}

// Bound to the run, the brief's input hid the terminal under it, and the
// keys typed while a plan was made again were no longer dropped: an Enter
// pressed then launched the new plan before it was shown.
func TestKeysTypedWhilePlanningAreDroppedUnderTheRunsContext(t *testing.T) {
	master, slave := openPTY(t)
	in, err := newTTYInput(slave)
	if err != nil {
		t.Skipf("raw mode: %v", err)
	}
	defer in.Close()
	keys := &keptInput{Input: ctxInput{Input: in, ctx: context.Background()}}
	_, _ = master.Write([]byte("\r\r"))
	time.Sleep(50 * time.Millisecond)
	discardTyped(keys)
	if b, err := keys.NextWithin(50 * time.Millisecond); err == nil {
		t.Errorf("key %q typed while planning was kept", b)
	}
}

// pressWhenShown types each key once the text before it is on the screen.
func pressWhenShown(master *os.File, s *screenOf, steps ...[2]string) {
	for _, step := range steps {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if strings.Contains(s.String(), step[0]) {
				time.Sleep(3 * keyPoll)
				_, _ = master.Write([]byte(step[1]))
				break
			}
		}
	}
}

var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// A run under TERM=dumb on a terminal drew its live frame and asked its
// questions there in colour and cursor moves, which a dumb terminal prints
// as text. It now runs as on a pipe: the plain log, no questions, no brief
// and no escape code. NO_COLOR and --no-color keep the frame, uncoloured.
func TestDumbTerminalRunWritesNoEscapes(t *testing.T) {
	for _, tc := range []struct {
		name, term, noColorEnv string
		flag                   bool
		drawn, coloured        bool
	}{
		{name: "terminal", term: "xterm-256color", drawn: true, coloured: true},
		{name: "NO_COLOR", term: "xterm-256color", noColorEnv: "1", drawn: true},
		{name: "--no-color", term: "xterm-256color", flag: true, drawn: true},
		{name: "TERM=dumb", term: "dumb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			t.Setenv("NO_COLOR", tc.noColorEnv)
			master, slave := openPTY(t)
			if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
				t.Skipf("TIOCSWINSZ: %v", err)
			}
			screen := readScreen(master)
			if tc.drawn {
				// Esc at the question, then q at the brief.
				go pressWhenShown(master, screen, [2]string{"A FEW QUESTIONS FIRST", "\x1b"}, [2]string{"RESEARCH BRIEF", "q"})
			}
			done := make(chan RunResult, 1)
			go func() {
				res, err := Run(context.Background(), Options{
					Question: "q", Assistant: &fakeAssistant{summary: "s", questions: []Question{{Text: "Which?", Options: []string{"a", "b"}}}},
					OutDir: t.TempDir(), Input: slave, Stdout: slave, Stderr: slave, Clarify: true, NoColor: tc.flag,
				})
				if err != nil {
					t.Errorf("Run: %v", err)
				}
				done <- res
			}()
			var res RunResult
			select {
			case res = <-done:
			case <-time.After(20 * time.Second):
				_, _ = master.Write([]byte("q"))
				t.Fatalf("the run did not end: %q", screen.String())
			}
			time.Sleep(50 * time.Millisecond) // the last bytes reach the master
			got := screen.String()
			if res.Cancelled != tc.drawn {
				t.Errorf("cancelled = %v, want %v (questions and brief shown only where drawn): %q", res.Cancelled, tc.drawn, got)
			}
			if strings.Contains(got, "\x1b") != tc.drawn {
				t.Errorf("escape codes = %v, want %v: %q", !tc.drawn, tc.drawn, got)
			}
			if sgr.MatchString(got) != tc.coloured {
				t.Errorf("coloured = %v, want %v: %q", !tc.coloured, tc.coloured, got)
			}
			if !tc.drawn && res.MDPath == "" {
				t.Errorf("the run under TERM=dumb wrote no report: %+v", res)
			}
		})
	}
}

// Reshape drew its spinner and coloured card on a dumb terminal too. It
// logs plain lines there; a terminal that takes escapes keeps both.
func TestDumbTerminalReshapeWritesNoEscapes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		term    string
		escapes bool
	}{{"dumb", false}, {"xterm-256color", true}} {
		t.Run(tc.term, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			master, slave := openPTY(t)
			if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
				t.Skipf("TIOCSWINSZ: %v", err)
			}
			screen := readScreen(master)
			path, m := reshapeRun(t, nil)
			o := Options{Assistant: &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nFast."}}, Stdout: slave, Stderr: slave}
			res, err := Reshape(t.Context(), o, path, m)
			if err != nil || res.MDPath == "" {
				t.Fatalf("Reshape: %v, %+v", err, res)
			}
			time.Sleep(50 * time.Millisecond) // the last bytes reach the master
			if got := screen.String(); strings.Contains(got, "\x1b") != tc.escapes {
				t.Errorf("escape codes = %v, want %v: %q", !tc.escapes, tc.escapes, got)
			}
		})
	}
}

// A bare drsh holds the alternate screen from its start screen on, and the
// session's leaving it never runs when a signal ends the process: the
// shell's screen stayed hidden behind a blank one. The start screen's guard
// leaves it, after giving the terminal back.
func TestKilledStartScreenLeavesTheAlternateScreen(t *testing.T) {
	if os.Getenv("UI_KILLED_START_HELPER") != "" {
		tty := os.NewFile(3, "tty")
		EnterFullscreen(tty)
		AskQuestion(tty, tty, false, agent.Setup{}, nil, nil, "", nil)
		return
	}
	t.Setenv("TERM", "xterm-256color")
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledStartScreenLeavesTheAlternateScreen$")
	cmd.Env = append(os.Environ(), "UI_KILLED_START_HELPER=1")
	cmd.ExtraFiles = []*os.File{slave}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !rawMode(t, slave); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("the start screen never put the terminal in raw mode")
		}
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	_ = cmd.Wait()
	time.Sleep(100 * time.Millisecond) // the last writes reach the master
	mu.Lock()
	out := screen.String()
	mu.Unlock()
	on, off := strings.LastIndex(out, altOn), strings.LastIndex(out, altOff)
	if on < 0 || off < on || !strings.Contains(out[off:], cursorShow) {
		t.Errorf("killed at the start screen: alternate screen entered at %d, left at %d, cursor shown after: %v; output %q",
			on, off, off >= 0 && strings.Contains(out[off:], cursorShow), out)
	}
	if rawMode(t, slave) {
		t.Error("killed at the start screen, the terminal stayed raw")
	}
}

// stuckPlanning is a run that stops answering at one planning step.
type stuckPlanning struct {
	*scopingAssistant
	step string
}

func (s stuckPlanning) wait(ctx context.Context, step string) error {
	if s.step == step {
		<-ctx.Done()
	}
	return ctx.Err()
}

func (s stuckPlanning) CheckDomains(ctx context.Context, domains []string) ([]agent.DomainCheck, error) {
	if err := s.wait(ctx, "sources"); err != nil {
		return nil, err
	}
	return s.scopingAssistant.CheckDomains(ctx, domains)
}

func (s stuckPlanning) Clarify(ctx context.Context, q string) ([]agent.Question, error) {
	if err := s.wait(ctx, "clarify"); err != nil {
		return nil, err
	}
	return s.scopingAssistant.Clarify(ctx, q)
}

func (s stuckPlanning) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	if err := s.wait(ctx, "plan"); err != nil {
		return agent.Outline{}, err
	}
	return s.scopingAssistant.Plan(ctx, q, b, r)
}

// signalChild runs the parent test again with env set, on a terminal of its
// own as descriptor 3, and sends it sig once shown is on the screen: a SIGINT
// as the Ctrl-C typed there. It returns the terminal, what was written to it
// and how the child ended.
func signalChild(t *testing.T, env, shown string, sig syscall.Signal) (slave *os.File, out string, state *os.ProcessState) {
	t.Helper()
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Skipf("TIOCSWINSZ: %v", err)
	}
	screen := readScreen(master)
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()[:strings.Index(t.Name(), "/")]+"$")
	cmd.Env = append(os.Environ(), env)
	cmd.ExtraFiles = []*os.File{slave}
	// The terminal's own Ctrl-C reaches only the session it controls.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 3}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
	defer kill.Stop()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(screen.String(), shown); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("never showed %q: %q", shown, screen.String())
		}
	}
	if sig == syscall.SIGINT {
		_, _ = master.Write([]byte("\x03"))
	} else {
		_ = cmd.Process.Signal(sig)
	}
	_ = cmd.Wait()
	time.Sleep(100 * time.Millisecond) // the last writes reach the master
	return slave, screen.String(), cmd.ProcessState
}

// Between the start screen and the brief no key reader is up, so Ctrl-C is
// a real SIGINT, and nothing held it: the process ended with the shell still
// on a bare drsh's alternate screen. The run holds the signals from its
// first check on, and a question's picker gives raw mode back under the same
// hold.
func TestSignalWhilePlanningGivesTheScreenBack(t *testing.T) {
	const helper = "UI_KILLED_PLANNING_HELPER"
	if step := os.Getenv(helper); step != "" {
		tty := os.NewFile(3, "tty")
		EnterFullscreen(tty)
		a := stuckPlanning{&scopingAssistant{fakeAssistant: &fakeAssistant{}}, step}
		if step == "answer" {
			a.questions = []agent.Question{{Text: "Which kind?", Options: []string{"one", "two"}}}
		}
		_, _ = Run(context.Background(), Options{Question: "q", Assistant: a, Clarify: true, Domains: []string{"a.example"},
			OutDir: t.TempDir(), Input: tty, Stdout: tty, Stderr: tty})
		return
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	for _, tc := range []struct {
		step, shown string
		sig         syscall.Signal
	}{
		{"sources", "Checking 1 source", syscall.SIGINT},
		{"sources", "Checking 1 source", syscall.SIGTERM},
		{"clarify", "Checking the question", syscall.SIGINT},
		{"clarify", "Checking the question", syscall.SIGTERM},
		{"plan", "Planning research", syscall.SIGINT},
		{"plan", "Planning research", syscall.SIGTERM},
		{"answer", "Which kind?", syscall.SIGTERM},
	} {
		t.Run(tc.step+" "+tc.sig.String(), func(t *testing.T) {
			slave, out, state := signalChild(t, helper+"="+tc.step, tc.shown, tc.sig)
			if ws, ok := state.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != tc.sig {
				t.Errorf("ended with %v, want by %v", state, tc.sig)
			}
			if on, off := strings.LastIndex(out, altOn), strings.LastIndex(out, altOff); on < 0 || off < on {
				t.Fatalf("alternate screen entered at %d, left at %d: %q", on, off, out)
			}
			// Nothing is drawn on the shell's screen after it.
			if !strings.HasSuffix(out, altOff+cursorShow) {
				t.Errorf("output does not end with the shell's screen and its cursor: %q", out)
			}
			if rawMode(t, slave) {
				t.Error("the terminal stayed raw")
			}
		})
	}
}
