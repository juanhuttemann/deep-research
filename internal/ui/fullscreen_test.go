package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// holdFullscreen takes the alternate screen on buf as a bare drsh's session
// does, and forgets it after the test whatever the test left.
func holdFullscreen(t *testing.T, buf *bytes.Buffer) {
	t.Helper()
	enterFullscreen(buf)
	t.Cleanup(releaseFullscreen)
}

// Entering clears the alternate screen with the cursor at its top, once;
// leaving gives the shell's screen back with the cursor shown, once.
func TestFullscreenEnterAndLeave(t *testing.T) {
	var buf bytes.Buffer
	holdFullscreen(t, &buf)
	enterFullscreen(&buf)
	if got, want := buf.String(), altOn+eraseScreen+cursorHome; got != want {
		t.Errorf("entered twice or without clearing: %q, want %q", got, want)
	}
	buf.Reset()
	if !LeaveFullscreen() || buf.String() != altOff+cursorShow {
		t.Errorf("leaving wrote %q, want %q", buf.String(), altOff+cursorShow)
	}
	buf.Reset()
	if LeaveFullscreen() || buf.Len() != 0 {
		t.Errorf("left a screen not held: %q", buf.String())
	}
	// Piped output is unchanged.
	EnterFullscreen(&buf)
	if buf.Len() != 0 || fullscreenHeld() {
		t.Errorf("took the alternate screen on a pipe: %q", buf.String())
	}
}

// The live frame of a session that holds the alternate screen is drawn on
// it without taking it again, and the report leaves it, once, before the
// completion card, so the report is printed on the shell's screen.
func TestFullscreenReportLeavesForTheShellScreen(t *testing.T) {
	for _, clicks := range []bool{true, false} {
		var buf bytes.Buffer
		holdFullscreen(t, &buf)
		buf.Reset()
		r := liveRenderer(&buf, 30, 100)
		r.TrackClicks(clicks)
		r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
		if strings.Contains(buf.String(), altOn) {
			t.Errorf("clicks %v: the frame took the alternate screen it was on: %q", clicks, buf.String())
		}
		before := buf.Len()
		r.RenderReport(&agent.ResearchResult{Question: "q"}, 0, 0)
		r.Close()
		out := buf.String()[before:]
		if strings.Count(out, altOff) != 1 || !strings.HasPrefix(out[strings.Index(out, altOff):], altOff) {
			t.Errorf("clicks %v: the report did not leave the alternate screen once: %q", clicks, out)
		}
		if i, card := strings.Index(out, altOff), strings.Index(out, "RESEARCH COMPLETE"); card < i {
			t.Errorf("clicks %v: the completion card was printed before leaving: %q", clicks, out)
		}
		if fullscreenHeld() {
			t.Errorf("clicks %v: the session still holds the screen the report left", clicks)
		}
	}
}

// A run cancelled or failed with its frame up goes back to the start
// screen: the alternate screen is kept, cleared, and the cursor shown; the
// session leaves it when it ends.
func TestFullscreenCancelledRunKeepsTheScreen(t *testing.T) {
	var buf bytes.Buffer
	holdFullscreen(t, &buf)
	r := liveRenderer(&buf, 30, 100)
	r.TrackClicks(true)
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
	before := buf.Len()
	r.Close()
	out := buf.String()[before:]
	if strings.Contains(out, altOff) || !strings.Contains(out, eraseScreen+cursorHome) || !strings.HasSuffix(out, cursorShow) {
		t.Errorf("closing the frame: %q, want the screen cleared and kept, cursor shown", out)
	}
	if !fullscreenHeld() {
		t.Fatal("the cancelled run gave up the session's screen")
	}
	before = buf.Len()
	LeaveFullscreen()
	if got := buf.String()[before:]; got != altOff+cursorShow {
		t.Errorf("the session's leaving wrote %q", got)
	}
}

// The start screen, a picker or the brief closing (a choice, Esc, an error)
// leaves the alternate screen to the session.
func TestFullscreenInlineScreensKeepTheScreen(t *testing.T) {
	var buf bytes.Buffer
	holdFullscreen(t, &buf)
	r := liveRenderer(&buf, 30, 100)
	keys := &keptInput{Input: NewByteReader([]byte("\x03\x03"))}
	end := r.Inline(keys)
	if q := askQuestion(keys, r, agent.Setup{}, nil, "an example?", "", nil); q != "" {
		t.Fatalf("askQuestion = %q, want the quit", q)
	}
	end()
	r.Close()
	if strings.Contains(buf.String(), altOff) || !fullscreenHeld() {
		t.Errorf("an inline screen left the session's alternate screen: %q", buf.String())
	}
}

// A signal ends the process from whatever screen is up, so the screen's
// guard leaves the alternate screen after giving the terminal back.
func TestFullscreenSignalLeaves(t *testing.T) {
	var buf bytes.Buffer
	holdFullscreen(t, &buf)
	r := liveRenderer(&buf, 30, 100)
	r.TrackClicks(true)
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
	before := buf.Len()
	giveBackOnSignal(r.Close)
	out := buf.String()[before:]
	if !strings.HasSuffix(out, altOff+cursorShow) || fullscreenHeld() {
		t.Errorf("a signal left the terminal on the alternate screen: %q", out)
	}
}
