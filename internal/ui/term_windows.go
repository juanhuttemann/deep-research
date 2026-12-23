//go:build windows

package ui

import (
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

var procSetConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// vtOutput is the console output whose mode was changed to read escape
// codes, and the mode to give back. The mode belongs to the console's screen
// buffer, not to the handle: stdout, stderr and CONOUT$ all share it, so the
// first handle to switch it holds the only original there is.
var vtOutput struct {
	sync.Mutex
	changed bool
	h       windows.Handle
	old     uint32
	// watch installs the handler that gives the console back on a Ctrl-C.
	watch sync.Once
}

// rawTermSize reports the visible window of the console behind f. It returns
// (0, 0) when f is not a console, and when the console cannot interpret the
// escape codes the live frame is drawn with: a console older than Windows 10
// 1511 prints them as text, so it is better served by the plain log than by
// a frame of garbage.
//
// An input handle (stdin) has no screen buffer, so its size is the console's
// output, CONOUT$: the callers only ask stdin whether it is a terminal.
func rawTermSize(f *os.File) (rows, cols int) {
	if f == nil {
		return 0, 0
	}
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return 0, 0
	}
	var info windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(h, &info) != nil {
		out := conout()
		if out == nil {
			return 0, 0
		}
		h = windows.Handle(out.Fd())
		if windows.GetConsoleScreenBufferInfo(h, &info) != nil {
			return 0, 0
		}
	}
	if !enableVT(h) {
		return 0, 0
	}
	w := info.Window
	return int(w.Bottom-w.Top) + 1, int(w.Right-w.Left) + 1
}

// conout is the console this process is attached to, opened for output
// whatever stdout and stderr were redirected to, or nil when there is none.
// It stays open for the life of the process.
var conout = sync.OnceValue(func() *os.File {
	f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	return f
})

// enableVT switches on virtual-terminal processing for h and reports whether
// the console took it. The mode is read every time rather than remembered:
// another program on the same console can switch it off under a run.
func enableVT(h windows.Handle) bool {
	const vt = windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.ENABLE_PROCESSED_OUTPUT
	vtOutput.Lock()
	defer vtOutput.Unlock()
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return false
	}
	// Whoever switched the mode on: the alternate screen has to be left too.
	vtOutput.watch.Do(restoreOnCtrl)
	if mode&vt == vt {
		return true
	}
	if windows.SetConsoleMode(h, mode|vt) != nil {
		return false
	}
	if !vtOutput.changed {
		vtOutput.changed, vtOutput.h, vtOutput.old = true, h, mode
	}
	return true
}

// RestoreConsole gives the console back the output mode it had before drsh
// switched escape codes on: the mode outlives the process, and the shell and
// what it runs next would inherit it. It is for the end of the process, once
// everything has been drawn; asking for a terminal's size after it switches
// the mode on again.
func RestoreConsole() {
	vtOutput.Lock()
	defer vtOutput.Unlock()
	if vtOutput.changed {
		_ = windows.SetConsoleMode(vtOutput.h, vtOutput.old)
		vtOutput.changed = false
	}
}

// restoreOnCtrl gives the console back when a Ctrl-C, a Ctrl-Break or a closing
// window ends a command that catches no signal, `drsh update` say: Windows
// then ends the process with no Go code run. The planning of a question asked
// on the start screen is one such stretch, with the alternate screen held and
// no key reader up: the shell's screen comes back first, while its escape code
// still works. Handlers are called newest
// first, so this one is ahead of the Go runtime's, and by returning 0 it
// leaves the event to it. Every screen that catches the signal ends by it (see
// guardTerminal), so none is left drawing where it was not; a headless run
// that ends in its own time switches the mode back on at its next size check.
func restoreOnCtrl() {
	handler := windows.NewCallback(func(uint32) uintptr {
		LeaveFullscreen()
		RestoreConsole()
		return 0
	})
	_, _, _ = procSetConsoleCtrlHandler.Call(handler, 1)
}
