//go:build linux

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

const (
	altScreenOn  = "\x1b[?1049h"
	altScreenOff = "\x1b[?1049l"
)

// startAndQuit runs a bare drsh's session on a pseudo-terminal, quits at
// the start screen with Ctrl-C twice, and returns what it wrote.
func startAndQuit(t *testing.T, cfg config.Config, flags ...string) string {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	master, slave := openDoctorPTY(t)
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
	shown := func(s string) bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(screen.String(), s)
	}
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if shown("DEEP RESEARCH") {
				time.Sleep(100 * time.Millisecond)
				_, _ = master.Write([]byte("\x03\x03"))
				return
			}
		}
	}()
	cfg.DataFile = filepath.Join(t.TempDir(), "r.jsonl")
	d := Deps{Config: cfg}
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetContext(context.Background())
	cmd.SetIn(slave)
	cmd.SetOut(slave)
	cmd.SetErr(slave)
	for _, f := range flags {
		_ = cmd.Flags().Set(f, "true")
	}
	done := make(chan error, 1)
	go func() { done <- newSession(cmd, d, true).loop() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("session: %v", err)
		}
	case <-time.After(15 * time.Second):
		_, _ = master.Write([]byte("\x03\x03"))
		t.Fatal("the start screen did not quit on Ctrl-C twice")
	}
	time.Sleep(100 * time.Millisecond) // the last writes reach the master
	mu.Lock()
	defer mu.Unlock()
	return screen.String()
}

// A bare drsh draws its start screen from the top of the alternate screen,
// and quitting there gives the shell's screen back with the cursor shown.
func TestSessionTakesTheAlternateScreen(t *testing.T) {
	out := startAndQuit(t, config.Config{})
	on, off := strings.Index(out, altScreenOn), strings.LastIndex(out, altScreenOff)
	if on < 0 || on > strings.Index(out, "DEEP RESEARCH") {
		t.Fatalf("the start screen is not on the alternate screen: %q", out)
	}
	if strings.Count(out, altScreenOn) != 1 || off < strings.LastIndex(out, "DEEP RESEARCH") || !strings.Contains(out[off:], "\x1b[?25h") {
		t.Errorf("quitting did not leave the alternate screen once, cursor shown: %q", out)
	}
}

// fullscreen: false, or --no-fullscreen, draws the start screen in place,
// as before.
func TestSessionInline(t *testing.T) {
	for name, run := range map[string]func() string{
		"config":          func() string { return startAndQuit(t, config.Config{Inline: true}) },
		"--no-fullscreen": func() string { return startAndQuit(t, config.Config{}, "no-fullscreen") },
	} {
		if out := run(); strings.Contains(out, altScreenOn) || strings.Contains(out, altScreenOff) || !strings.Contains(out, "DEEP RESEARCH") {
			t.Errorf("%s: the start screen is not drawn in place: %q", name, out)
		}
	}
}

// /resume picks a finished run on the start screen, which holds the
// alternate screen: its report and ask box were printed there, and went
// with it when drsh ended. The report is printed on the shell's screen.
func TestReopenLeavesTheAlternateScreen(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	master, slave := openDoctorPTY(t)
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
	path, _ := writeAuditRun(t)
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(slave)
	cmd.SetErr(slave)
	_ = cmd.Flags().Set("no-color", "true")
	ui.EnterFullscreen(slave)
	t.Cleanup(func() { ui.LeaveFullscreen() })
	s := newSession(cmd, Deps{}, true)
	s.reopen(path)
	defer s.leave()
	time.Sleep(100 * time.Millisecond) // the writes reach the master
	mu.Lock()
	out := screen.String()
	mu.Unlock()
	off := strings.Index(out, altScreenOff)
	if off < 0 || off < strings.Index(out, altScreenOn) {
		t.Fatalf("the reopened report did not leave the alternate screen: %q", out)
	}
	if report := strings.Index(out, "Confidence"); report < off {
		t.Errorf("the reopened report was printed on the alternate screen (report at %d, left at %d): %q", report, off, out)
	}
	if ui.LeaveFullscreen() {
		t.Error("the session still holds the alternate screen under the reopened report")
	}
}
