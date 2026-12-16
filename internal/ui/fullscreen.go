package ui

import (
	"io"
	"sync"
)

// fullscreen is a bare drsh's hold on the terminal's alternate screen,
// which spans several renderers: the start screen, its pickers, the brief
// and the live frame each make their own, and a run's report leaves it. It
// is the process's because the terminal is: whichever renderer leaves the
// alternate screen leaves it for the session too, and a signal that ends
// the process from any screen has to give the shell's screen back.
var fullscreen struct {
	sync.Mutex
	on bool
	w  io.Writer
}

// EnterFullscreen takes the alternate screen on w, a terminal, and clears
// it with the cursor at its top, so the screens that follow draw from
// there. It does nothing when the screen is already held or w is no
// terminal.
func EnterFullscreen(w io.Writer) {
	if !isTTYWriter(w) {
		return
	}
	enterFullscreen(w)
}

func enterFullscreen(w io.Writer) {
	fullscreen.Lock()
	defer fullscreen.Unlock()
	if fullscreen.on {
		return
	}
	// The alternate screen keeps the cursor's row on some terminals, and
	// is not cleared on entry by all of them.
	_, _ = io.WriteString(w, altOn+eraseScreen+cursorHome)
	fullscreen.on, fullscreen.w = true, w
}

// LeaveFullscreen gives the shell's screen back, as it was, with the cursor
// shown, and reports whether the alternate screen was held.
func LeaveFullscreen() bool {
	fullscreen.Lock()
	defer fullscreen.Unlock()
	if !fullscreen.on {
		return false
	}
	_, _ = io.WriteString(fullscreen.w, altOff+cursorShow)
	fullscreen.on, fullscreen.w = false, nil
	return true
}

// fullscreenHeld reports whether a bare drsh holds the alternate screen.
func fullscreenHeld() bool {
	fullscreen.Lock()
	defer fullscreen.Unlock()
	return fullscreen.on
}

// releaseFullscreen forgets the hold without writing: the renderer that
// took the alternate screen for its live frame has just left it.
func releaseFullscreen() {
	fullscreen.Lock()
	defer fullscreen.Unlock()
	fullscreen.on, fullscreen.w = false, nil
}
