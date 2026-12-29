package cli

// Regression tests that need a real terminal: a pseudo-terminal from
// openDoctorPTY, which is Linux-only (see doctor_linux_test.go).

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/update"
)

func TestSettingCommandsOpenPickerWithHelp(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	for _, set := range ui.Settings(ui.RunSettings{}) {
		t.Run(set.Key, func(t *testing.T) {
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			cmd.SetIn(strings.NewReader("\x1b"))
			out, shown := stream(t, true)
			cmd.SetOut(out)
			_ = cmd.Flags().Set("no-color", "true")
			s := &session{cmd: cmd}
			s.chooseSetting("/" + set.Key)
			// The renderer wraps the full help (tested at narrow widths in ui).
			// Its opening words identify the description in the actual command.
			want := strings.Join(strings.Fields(set.Help)[:3], " ")
			if text := shown(); !strings.Contains(text, want) {
				t.Errorf("/%s picker did not show %q: %q", set.Key, want, text)
			}
		})
	}
}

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
// cursor moves and colour a dumb terminal prints as text; then it printed
// the help, and no question could be typed at all. It reads one from a
// plain research ▸ prompt, its run's report takes questions at a plain
// ask ▸ prompt, a picker command says what to use instead, and nothing
// written is an escape code. A terminal that takes escapes still draws.
func TestBareDrshOnADumbTerminalReadsPlainLines(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	if _, tty := openDoctorPTY(t); !drawsUI(rootOn(tty), false, false) || plainPrompts(rootOn(tty), false, false) {
		t.Fatal("a terminal that takes escapes does not draw the start screen")
	}
	screen := plainSession(t, nil, "Is the moon made of rock?", "/audit", "/model", "", "/mode", "")
	for _, want := range []string{
		"research ▸ ", plainHint, "Ask about this report", "ask ▸ ", "fact-check",
		"/model is not available on a dumb terminal: drsh model",
		"the /mode picker is not available on a dumb terminal: type /mode ",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("the session does not show %q:\n%s", want, screen)
		}
	}
	if strings.Count(screen, plainHint) != 1 || strings.Count(screen, "research ▸ ") != 3 {
		t.Errorf("want the hint once and three research prompts:\n%s", screen)
	}
	if strings.Contains(screen, "Usage:") {
		t.Errorf("a bare drsh printed the help:\n%s", screen)
	}
}

// After a -p run on a dumb terminal there was no ask ▸ box, as there is on
// any other terminal: its box was drawn with cursor moves. Its questions are
// read at a plain prompt, until an empty line, with no escape code.
func TestPromptRunOnADumbTerminalTakesQuestions(t *testing.T) {
	screen := plainSession(t, []string{"-p", "Is the moon made of rock?"}, "/audit", "/resume", "")
	for _, want := range []string{"Ask about this report", "ask ▸ ", "fact-check",
		"/resume is not available on a dumb terminal: drsh --resume <checkpoint>"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the run does not show %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "research ▸") {
		t.Errorf("a -p run went to a research prompt:\n%s", screen)
	}
}

// A bare /domains with a list too tall for the start screen's note opened
// the SITES picker, which reads keys raw and draws with escape codes, at
// the plain research ▸ prompt of a dumb terminal. It says the list there.
func TestBareDomainsOnADumbTerminalSaysTheList(t *testing.T) {
	hosts := make([]string, 20)
	for i := range hosts {
		hosts[i] = fmt.Sprintf("documentation-site-%02d.example.org", i)
	}
	screen := plainSessionRows(t, 12, []string{"--domains", strings.Join(hosts, ",")}, "/domains", "")
	if !strings.Contains(screen, "only these sites: documentation-site-00.example.org") || !strings.Contains(screen, "documentation-site-19.example.org") {
		t.Errorf("/domains did not say the list:\n%s", screen)
	}
}

// rootOn is the root command with its streams on tty.
func rootOn(tty *os.File) *cobra.Command {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetIn(tty)
	cmd.SetOut(tty)
	return cmd
}

// plainSession runs drsh with args on a pseudo-terminal under TERM=dumb,
// a stub model doing the research, types lines into it, and returns what
// it wrote, typed lines echoed. It fails on any escape code written.
func plainSession(t *testing.T, args []string, lines ...string) string {
	t.Helper()
	return plainSessionRows(t, 24, args, lines...)
}

// plainSessionRows is plainSession on a terminal rows high.
func plainSessionRows(t *testing.T, rows uint16, args []string, lines ...string) string {
	t.Helper()
	t.Setenv("TERM", "dumb")
	t.Setenv("NO_COLOR", "")
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	master, slave := openDoctorPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: 80}); err != nil {
		t.Fatal(err)
	}
	var screen strings.Builder
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			screen.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	if _, err := master.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
	d := editCmdDeps("http://127.0.0.1:0")
	d.Assistant = always(stub{})
	d.Config.DataFile = filepath.Join(t.TempDir(), "r.jsonl")
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetContext(context.Background())
	cmd.SetIn(slave)
	cmd.SetOut(slave)
	cmd.SetErr(slave)
	cmd.SetArgs(append(args, "--reports", t.TempDir()))
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("drsh: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("drsh did not end on the empty lines")
	}
	_ = slave.Close() // the reader sees EIO once all is read
	<-read
	out := strings.ReplaceAll(screen.String(), "\r\n", "\n")
	if i := strings.Index(out, "\x1b"); i >= 0 {
		t.Errorf("an escape code was written on a dumb terminal at %d: %q", i, out[max(0, i-80):])
	}
	return out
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

// Scripted `drsh setup search` and `drsh setup scraper` coloured their check
// and closing line whatever the output was, so a log held escape codes. Each
// part is checked on its own: one that lost its colour on a terminal would
// hide behind the others.
func TestScriptedSetupColoursOnlyATerminalThatTakesIt(t *testing.T) {
	const (
		checking = "\x1b[2mchecking: "
		closing  = "\x1b[2mA drsh serve already running"
		pass     = "\x1b[32m✓"
		fail     = "\x1b[31m✗"
		search   = "\x1b[1msearch"
		scraper  = "\x1b[1mscraper"
		arrow    = "\x1b[2m→"
	)
	commands := []struct {
		name    string
		args    func(good, dead string) []string
		fails   bool
		printed string   // in the output, coloured or not
		codes   []string // on a terminal that takes colour
	}{
		{"search passes", func(good, _ string) []string { return []string{"search", "--engine", "searxng", "--url", good} },
			false, "✓ search", []string{checking, pass, search, closing}},
		{"search fails", func(_, dead string) []string { return []string{"search", "--engine", "searxng", "--url", dead} },
			true, "✗ search", []string{checking, fail, search, arrow}},
		{"search unchecked", func(_, dead string) []string {
			return []string{"search", "--engine", "searxng", "--url", dead, "--no-check"}
		}, false, "A run now uses:", []string{closing}},
		{"scraper passes", func(_, _ string) []string { return []string{"scraper", "--scraper", "direct"} },
			false, "✓ scraper", []string{checking, pass, scraper, closing}},
		{"scraper fails", func(_, dead string) []string { return []string{"scraper", "--scraper", "firecrawl", "--url", dead} },
			true, "✗ scraper", []string{checking, fail, scraper}},
		{"scraper unchecked", func(_, dead string) []string {
			return []string{"scraper", "--scraper", "firecrawl", "--url", dead, "--no-check"}
		}, false, "A run now uses:", []string{closing}},
	}
	for _, tc := range escapeCases() {
		if tc.flag {
			continue // setup has no --no-color
		}
		for _, c := range commands {
			t.Run(tc.name+"/"+c.name, func(t *testing.T) {
				_, good := setupEnv(t)
				dead := deadServer(t)
				if strings.HasPrefix(c.name, "scraper") {
					t.Setenv("SEARXNG_URL", good)
				}
				t.Setenv("NO_COLOR", tc.noColor)
				t.Setenv("TERM", tc.term)
				out, outText := stream(t, tc.outTTY)
				errOut, errText := stream(t, tc.errTTY)
				cmd := New(nil)
				cmd.SetOut(out)
				cmd.SetErr(errOut)
				cmd.SetArgs(append([]string{"setup"}, c.args(good, dead)...))
				err := cmd.Execute()
				stdout, stderr := outText(), errText()
				if (err != nil) != c.fails {
					t.Fatalf("err = %v, want one = %v: %q", err, c.fails, stdout)
				}
				if !strings.Contains(ansi.Strip(stdout), c.printed) {
					t.Errorf("stdout lacks %q: %q", c.printed, stdout)
				}
				if !tc.colours && strings.Contains(stdout, "\x1b") {
					t.Errorf("escape codes on stdout: %q", stdout)
				}
				if strings.Contains(stderr, "\x1b") {
					t.Errorf("escape codes on stderr: %q", stderr)
				}
				for _, code := range c.codes {
					if tc.colours && !strings.Contains(stdout, code) {
						t.Errorf("stdout lacks %q: %q", code, stdout)
					}
				}
			})
		}
	}
}
