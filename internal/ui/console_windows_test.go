//go:build windows

package ui

// Tests against a real Windows console: a pseudo-console (ConPTY), which a
// program started in it cannot tell from a terminal window. A console belongs
// to a whole process, so each test starts this test binary again inside one
// (TestConsoleChild), types into it and reads its screen, and the child notes
// what it saw in a file.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

const (
	consoleChildEnv = "UI_CONSOLE_CHILD"
	consoleNotesEnv = "UI_CONSOLE_NOTES"
	// consoleRunsEnv is the scene childShell starts.
	consoleRunsEnv = "UI_CONSOLE_RUNS"
	// consoleVTEnv, when set, has childShell leave escape codes on, as some
	// shells do.
	consoleVTEnv = "UI_CONSOLE_VT"
)

// pseudoConsole is a console with this test binary running in it.
type pseudoConsole struct {
	t      *testing.T
	h      windows.Handle
	keys   *os.File
	screen *screenOf
	proc   windows.Handle
	notes  string
}

// openConsole starts TestConsoleChild's scene in a new rows x cols console.
func openConsole(t *testing.T, scene string, rows, cols int16) *pseudoConsole {
	t.Helper()
	p := &pseudoConsole{t: t, notes: filepath.Join(t.TempDir(), "notes")}
	t.Setenv(consoleChildEnv, scene)
	t.Setenv(consoleNotesEnv, p.notes)
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	size := windows.Coord{X: cols, Y: rows}
	if err := windows.CreatePseudoConsole(size, windows.Handle(inR.Fd()), windows.Handle(outW.Fd()), 0, &p.h); err != nil {
		t.Skipf("no pseudo-console: %v", err)
	}
	// The console holds its own copies of the ends it uses.
	_ = inR.Close()
	_ = outW.Close()
	p.keys, p.screen = inW, readScreen(outR)
	p.start()
	t.Cleanup(func() {
		_ = windows.TerminateProcess(p.proc, 1)
		_, _ = windows.WaitForSingleObject(p.proc, 5000)
		_ = windows.CloseHandle(p.proc)
		windows.ClosePseudoConsole(p.h)
		_ = inW.Close()
		_ = outR.Close()
	})
	return p
}

func (p *pseudoConsole) start() {
	p.t.Helper()
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		p.t.Fatal(err)
	}
	defer attrs.Delete()
	// The attribute's value is the console handle itself, not its address.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		*(*unsafe.Pointer)(unsafe.Pointer(&p.h)), unsafe.Sizeof(p.h)); err != nil {
		p.t.Fatal(err)
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Standard handles named and left empty: otherwise the child is given
	// this process's own, which are pipes under `go test`.
	si.Flags = windows.STARTF_USESTDHANDLES
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{os.Args[0], "-test.run=^TestConsoleChild$"}))
	if err != nil {
		p.t.Fatal(err)
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi); err != nil {
		p.t.Fatal(err)
	}
	_ = windows.CloseHandle(pi.Thread)
	p.proc = pi.Process
}

func (p *pseudoConsole) press(keys string) {
	p.t.Helper()
	if _, err := p.keys.WriteString(keys); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pseudoConsole) resize(rows, cols int16) {
	p.t.Helper()
	if err := windows.ResizePseudoConsole(p.h, windows.Coord{X: cols, Y: rows}); err != nil {
		p.t.Fatal(err)
	}
}

// noted waits for the child to note key and returns what it noted.
func (p *pseudoConsole) noted(key string) string {
	p.t.Helper()
	var all []byte
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		all, _ = os.ReadFile(p.notes)
		for line := range strings.Lines(string(all)) {
			if v, ok := strings.CutPrefix(line, key+"="); ok && strings.HasSuffix(v, "\n") {
				var s string
				if err := json.Unmarshal([]byte(v), &s); err != nil {
					p.t.Fatal(err)
				}
				return s
			}
		}
	}
	p.t.Fatalf("the child never noted %s; notes:\n%s\nscreen: %q", key, all, p.screen.String())
	return ""
}

// shown waits for text on the screen.
func (p *pseudoConsole) shown(text string) {
	p.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(p.screen.String(), text) {
			return
		}
	}
	p.t.Fatalf("%q never shown: %q", text, p.screen.String())
}

// note records what the child saw, for the test that started it.
func note(key, value string) {
	f, err := os.OpenFile(os.Getenv(consoleNotesEnv), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	v, _ := json.Marshal(value)
	fmt.Fprintf(f, "%s=%s\n", key, v)
}

func consoleMode(f *os.File) uint32 {
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(f.Fd()), &mode); err != nil {
		note("error", err.Error())
	}
	return mode
}

// vtOff puts the console's output in the mode an old shell leaves it in.
func vtOff() {
	_ = windows.SetConsoleMode(windows.Handle(os.Stdout.Fd()),
		windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_WRAP_AT_EOL_OUTPUT)
}

func modes() string {
	return fmt.Sprintf("in %#x out %#x", consoleMode(os.Stdin), consoleMode(os.Stdout))
}

func sizeNote(f *os.File) string {
	rows, cols := rawTermSize(f)
	return fmt.Sprintf("%dx%d", rows, cols)
}

// TestConsoleChild is not a test of its own: it is the program the tests
// below run inside a pseudo-console.
func TestConsoleChild(t *testing.T) {
	scenes := map[string]func(*testing.T){
		"keys": childKeys, "ask": childAsk, "run": childRun, "shell": childShell,
		"report": childReport, "file": childFile, "silent": childSilent,
		"bare paste": childBarePaste, "plan": childPlan,
		"spin": func(*testing.T) {
			_, _ = StatusSpinner(os.Stderr, "waiting", false)
			note("spinning", modes())
			time.Sleep(time.Minute)
		},
	}
	if scene := scenes[os.Getenv(consoleChildEnv)]; scene != nil {
		scene(t)
	}
}

// childKeys notes the console's size and the bytes of the keys typed, up to
// a Z, then gives the console back.
func childKeys(t *testing.T) {
	vtOff()
	note("before", modes())
	note("stdin", sizeNote(os.Stdin))
	note("stdout", sizeNote(os.Stdout))
	in, err := newTTYInput(os.Stdin)
	if err != nil {
		note("error", err.Error())
		return
	}
	note("ready", modes())
	var got []byte
	for {
		b, err := in.Next()
		if err != nil || b == 'Z' {
			break
		}
		got = append(got, b)
	}
	note("keys", string(got))
	note("resized", sizeNote(os.Stdout))
	in.Close()
	RestoreConsole()
	note("after", modes())
}

func childAsk(t *testing.T) {
	note("question", AskQuestion(os.Stdin, os.Stdout, false, agent.Setup{}, nil, nil, "", nil))
}

// procWriteConsoleInput types into the console from within, as its window
// does.
var procWriteConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("WriteConsoleInputW")

// childBarePaste asks a question in a console that marks no paste, as the
// console window of older Windows 10 releases does not: once the box reads
// keys, the text arrives as key presses, all in one write.
func childBarePaste(t *testing.T) {
	go func() {
		for consoleMode(os.Stdin)&windows.ENABLE_LINE_INPUT != 0 {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(3 * keyPoll)
		var recs []inputRecord
		for _, c := range utf16.Encode([]rune("first line\rsecond line\r")) {
			recs = append(recs, key(c, true, 1), key(c, false, 1))
		}
		var n uint32
		if r, _, err := procWriteConsoleInput.Call(os.Stdin.Fd(), uintptr(unsafe.Pointer(&recs[0])),
			uintptr(len(recs)), uintptr(unsafe.Pointer(&n))); r == 0 {
			note("error", err.Error())
		}
	}()
	childAsk(t)
}

// heldPlan is a run whose planner does not answer.
type heldPlan struct{ *fakeAssistant }

func (heldPlan) Plan(ctx context.Context, _ string, _ agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	note("planning", modes())
	<-ctx.Done()
	return agent.Outline{}, ctx.Err()
}

// childPlan is a bare drsh up to the plan: a question asked on the start
// screen, on the alternate screen, and its run.
func childPlan(t *testing.T) {
	EnterFullscreen(os.Stdout)
	q := AskQuestion(os.Stdin, os.Stdout, false, agent.Setup{}, nil, nil, "", nil)
	_, _ = Run(context.Background(), Options{Question: q, Assistant: heldPlan{&fakeAssistant{}},
		OutDir: t.TempDir(), Input: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
}

// heldRun is a run whose searches wait for its context to end.
type heldRun struct{ *fakeAssistant }

func (heldRun) ResearchDetail(ctx context.Context, _ string, _ []string) (*agent.ResearchDetail, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (heldRun) Research(ctx context.Context, _ string) ([]agent.Finding, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func childRun(t *testing.T) {
	vtOff()
	note("before", modes())
	res, err := Run(context.Background(), Options{Question: "q", Assistant: heldRun{&fakeAssistant{}},
		OutDir: t.TempDir(), Input: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
	RestoreConsole()
	note("cancelled", fmt.Sprint(res.Cancelled, " ", err))
	note("after", modes())
}

// childReport runs to the report, on the console.
func childReport(t *testing.T) {
	res, err := Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{summary: "s"},
		OutDir: t.TempDir(), Input: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
	note("ran", fmt.Sprint(res.MDPath != "", " ", err))
}

// childFile runs with its stdout redirected to a file, as `> x.txt` does,
// with the console still behind stdin and stderr.
func childFile(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "x.txt"))
	if err != nil {
		note("error", err.Error())
		return
	}
	defer f.Close()
	a := &scopingAssistant{fakeAssistant: &fakeAssistant{summary: "s"}}
	res, err := Run(context.Background(), Options{Question: "q", Assistant: a, Domains: []string{"a.example"},
		OutDir: t.TempDir(), Input: os.Stdin, Stdout: f, Stderr: os.Stderr})
	out, _ := os.ReadFile(f.Name())
	note("file", string(out))
	note("ran", fmt.Sprint(res.MDPath != "", " ", err))
}

// childSilent runs under --silent, on the console, with colour on.
func childSilent(t *testing.T) {
	res, err := Run(context.Background(), Options{Question: "q", Assistant: &fakeAssistant{summary: "Some **bold** prose."},
		Quiet: true, OutDir: t.TempDir(), Input: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
	note("ran", fmt.Sprint(res.MDPath != "", " ", err))
}

// childShell is a shell: it starts the program consoleRunsEnv names, and
// looks at the console once a Ctrl-C has ended that program and not itself.
func childShell(t *testing.T) {
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	vtOff()
	if os.Getenv(consoleVTEnv) != "" {
		_ = windows.SetConsoleMode(windows.Handle(os.Stdout.Fd()), consoleMode(os.Stdout)|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
	note("before", modes())
	self, err := os.Executable()
	if err != nil {
		note("error", err.Error())
		return
	}
	cmd := exec.Command(self, "-test.run=^TestConsoleChild$")
	cmd.Env = append(os.Environ(), consoleChildEnv+"="+os.Getenv(consoleRunsEnv))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	note("ended", fmt.Sprint(cmd.Run()))
	note("after", modes())
}

// A console was taken for a pipe, so nothing was drawn on it and no key was
// read. Its size is known from either end, keys arrive as they are typed in
// the bytes a unix terminal sends, and both modes are given back.
func TestConsoleKeysAndSize(t *testing.T) {
	p := openConsole(t, "keys", 30, 100)
	p.noted("ready")
	for _, end := range []string{"stdin", "stdout"} {
		if got := p.noted(end); got != "30x100" {
			t.Errorf("size from %s = %s, want 30x100", end, got)
		}
	}
	p.resize(20, 60)
	time.Sleep(300 * time.Millisecond) // the console applies it on its own thread
	// Letters, Up, Esc alone, Enter, Ctrl-C, a character of two UTF-16
	// units, a click's report and a paste of two lines.
	typed := "aé\x1b[A\r\x03\U0001F600\x1b[<0;5;6M" + pasteStart + "one\rtwo" + pasteEnd
	p.press(typed + "Z")
	if got := p.noted("keys"); got != typed {
		t.Errorf("keys = %q, want %q", got, typed)
	}
	if got := p.noted("resized"); got != "20x60" {
		t.Errorf("size after a resize = %s, want 20x60", got)
	}
	before, during, after := p.noted("before"), p.noted("ready"), p.noted("after")
	if during == before {
		t.Errorf("the modes never changed: %s", before)
	}
	if after != before {
		t.Errorf("modes after = %s, want those before: %s", after, before)
	}
}

// A paste's line breaks are Enters to a console, and each one would have
// submitted the question so far.
func TestConsolePastedQuestionStaysOne(t *testing.T) {
	p := openConsole(t, "ask", 40, 100)
	p.shown("research")
	time.Sleep(3 * keyPoll)
	p.press(pasteStart + "first line\r\nsecond line" + pasteEnd)
	p.shown("second line")
	p.press("\r")
	if got := p.noted("question"); got != "first line\nsecond line" {
		t.Errorf("question = %q, want both lines", got)
	}
}

// An older console window sends a paste as bare keys, and its first line
// break submitted the question.
func TestConsoleUnmarkedPasteStaysOne(t *testing.T) {
	p := openConsole(t, "bare paste", 40, 100)
	p.shown("second line")
	p.press("\r")
	if got := p.noted("question"); got != "first line\nsecond line" {
		t.Errorf("question = %q, want both lines", got)
	}
}

// The live frame is drawn in place on the alternate screen, and Ctrl-C ends
// the run as a cancellation with the console as it was.
func TestConsoleRunDrawsAndCancels(t *testing.T) {
	t.Setenv("TERM", "")
	t.Setenv("NO_COLOR", "")
	p := openConsole(t, "run", 40, 120)
	p.shown("RESEARCH BRIEF")
	time.Sleep(3 * keyPoll)
	p.press("\r")
	p.shown(altOn)
	time.Sleep(10 * keyPoll) // several repaints
	p.press("\x03")
	time.Sleep(3 * keyPoll)
	p.press("\x03") // where the first only asks
	if got := p.noted("cancelled"); !strings.HasPrefix(got, "true") {
		t.Errorf("cancelled = %s", got)
	}
	if before, after := p.noted("before"), p.noted("after"); after != before {
		t.Errorf("modes after = %s, want those before: %s", after, before)
	}
	out := p.screen.String()
	if on, off := strings.LastIndex(out, altOn), strings.LastIndex(out, altOff); off < on {
		t.Errorf("the alternate screen was not left: %q", out)
	}
	if show, hide := strings.LastIndex(out, cursorShow), strings.LastIndex(out, cursorHide); show < hide {
		t.Errorf("the cursor was left hidden: %q", out)
	}
}

// A finished run leaves the alternate screen its frame was drawn on, and
// only then prints its report, so the report is all the scrollback keeps.
func TestConsoleRunLeavesOnlyTheReport(t *testing.T) {
	t.Setenv("TERM", "")
	p := openConsole(t, "report", 40, 120)
	p.shown("RESEARCH BRIEF")
	time.Sleep(3 * keyPoll)
	p.press("\r")
	if got := p.noted("ran"); got != "true <nil>" {
		t.Fatalf("ran = %s", got)
	}
	p.shown("RESEARCH COMPLETE")
	out := p.screen.String()
	on, off, report := strings.Index(out, altOn), strings.LastIndex(out, altOff), strings.LastIndex(out, "RESEARCH COMPLETE")
	if on < 0 || off < on || report < off {
		t.Errorf("alternate screen entered at %d, left at %d, report at %d: %q", on, off, report, out)
	}
}

// sgrColour is a style set on text; a bare reset is the console's own.
var sgrColour = regexp.MustCompile(`\x1b\[[0-9;]+m`)

// Redirected output, --silent and a dumb terminal keep the plain log: no brief to
// answer, no frame, no escape code.
func TestConsoleRunRedirectedOrDumbStaysPlain(t *testing.T) {
	t.Run("redirected", func(t *testing.T) {
		t.Setenv("TERM", "")
		t.Setenv("NO_COLOR", "")
		p := openConsole(t, "file", 40, 120)
		if got := p.noted("ran"); got != "true <nil>" {
			t.Fatalf("ran = %s", got)
		}
		if out := p.noted("file"); out == "" || strings.Contains(out, "\x1b") {
			t.Errorf("the file holds %q", out)
		}
		// The progress on stderr, still the console, is lines and no spinner.
		for _, step := range []string{"Checking 1 source", "Planning research"} {
			p.shown(step)
		}
		if out := p.screen.String(); strings.ContainsAny(out, strings.Join(spinnerFrames, "")) {
			t.Errorf("a spinner was drawn on stderr: %q", out)
		}
	})
	t.Run("--silent", func(t *testing.T) {
		t.Setenv("TERM", "")
		t.Setenv("NO_COLOR", "")
		p := openConsole(t, "silent", 40, 120)
		if got := p.noted("ran"); got != "true <nil>" {
			t.Fatalf("ran = %s", got)
		}
		// Styled, the asterisks become an escape code.
		p.shown("Some **bold** prose.")
		if out := p.screen.String(); sgrColour.MatchString(out) {
			t.Errorf("the report is styled: %q", out)
		}
	})
	t.Run("TERM=dumb", func(t *testing.T) {
		t.Setenv("TERM", "dumb")
		p := openConsole(t, "report", 40, 120)
		if got := p.noted("ran"); got != "true <nil>" {
			t.Fatalf("ran = %s", got)
		}
		// The console itself writes some codes, never this one.
		if out := p.screen.String(); strings.Contains(out, altOn) || strings.Contains(out, "RESEARCH BRIEF") {
			t.Errorf("the frame was drawn: %q", out)
		}
	})
}

// Windows ends a program that catches no Ctrl-C without running any of its
// code, and the escape-code mode it had switched on stayed with the shell.
func TestConsoleModeRestoredWhenCtrlCEndsTheProcess(t *testing.T) {
	t.Setenv(consoleRunsEnv, "spin")
	p := openConsole(t, "shell", 30, 100)
	before := p.noted("before")
	if during := p.noted("spinning"); during == before {
		t.Fatalf("the spinner did not change the mode: %s", during)
	}
	p.press("\x03")
	if got := p.noted("ended"); got == "<nil>" {
		t.Error("the Ctrl-C did not end the program")
	}
	if after := p.noted("after"); after != before {
		t.Errorf("modes after = %s, want those before: %s", after, before)
	}
}

// No key reader and no signal guard is up while a question from the start
// screen is planned, so a Ctrl-C then ended drsh with the shell left on the
// alternate screen, its own hidden behind it. The cleanup must not depend on
// drsh having switched escape codes on: some shells leave them on.
func TestConsoleCtrlCWhilePlanningGivesTheScreenBack(t *testing.T) {
	for name, vt := range map[string]string{"escape codes off": "", "escape codes on": "1"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(consoleVTEnv, vt)
			ctrlCWhilePlanning(t)
		})
	}
}

func ctrlCWhilePlanning(t *testing.T) {
	t.Helper()
	t.Setenv("TERM", "")
	t.Setenv(consoleRunsEnv, "plan")
	p := openConsole(t, "shell", 40, 100)
	before := p.noted("before")
	p.shown("research")
	time.Sleep(3 * keyPoll)
	p.press("why")
	p.shown("why")
	p.press("\r")
	p.noted("planning")
	p.press("\x03")
	if got := p.noted("ended"); got == "<nil>" {
		t.Error("the Ctrl-C did not end the program")
	}
	if after := p.noted("after"); after != before {
		t.Errorf("modes after = %s, want those before: %s", after, before)
	}
	p.shown(altOff)
	out := p.screen.String()
	if on, off := strings.LastIndex(out, altOn), strings.LastIndex(out, altOff); on < 0 || off < on {
		t.Errorf("alternate screen entered at %d, left at %d: %q", on, off, out)
	}
	if show, hide := strings.LastIndex(out, cursorShow), strings.LastIndex(out, cursorHide); show < hide {
		t.Errorf("the cursor was left hidden: %q", out)
	}
}
