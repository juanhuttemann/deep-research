//go:build windows

package ui

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// A console reads keys a line at a time with echo and turns Ctrl-C into a
// signal unless those modes are cleared; and without VT input an arrow key
// arrives as a virtual-key code the key decoder cannot read.
func TestRawInputModeClearsLineEchoAndSignals(t *testing.T) {
	old := uint32(windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT |
		windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_MOUSE_INPUT | windows.ENABLE_QUICK_EDIT_MODE)
	raw := rawInputMode(old)
	for name, bit := range map[string]uint32{
		"line input": windows.ENABLE_LINE_INPUT, "echo": windows.ENABLE_ECHO_INPUT,
		"processed input": windows.ENABLE_PROCESSED_INPUT, "mouse input": windows.ENABLE_MOUSE_INPUT,
	} {
		if raw&bit != 0 {
			t.Errorf("%s left on", name)
		}
	}
	if raw&windows.ENABLE_VIRTUAL_TERMINAL_INPUT == 0 {
		t.Error("VT input not switched on: arrows would not arrive as escape sequences")
	}
	if raw&windows.ENABLE_QUICK_EDIT_MODE == 0 {
		t.Error("quick edit, the user's own setting, was changed")
	}
}

func key(c uint16, down bool, repeat uint16) inputRecord {
	r := inputRecord{eventType: keyEvent, char: c, repeat: repeat}
	if down {
		r.keyDown = 1
	}
	return r
}

// A console delivers one UTF-16 unit per record: a character outside the
// basic plane comes as two, and a held key as one record with a count. Key
// releases, but for Alt's, and non-key events carry nothing to type.
func TestConsoleReaderKeepsKeyPresses(t *testing.T) {
	r := &consoleReader{}
	for _, rec := range []inputRecord{
		key('a', true, 1),
		key('a', false, 1),
		{eventType: 0x0010, char: 'x'},
		key(0, true, 1),
		key(0xd83d, true, 1), key(0xde00, true, 1),
		// The same character as the console sends one no key types: on the
		// release of Alt.
		{eventType: keyEvent, vkey: vkMenu, repeat: 1, char: 0xd83d},
		{eventType: keyEvent, vkey: vkMenu, repeat: 1, char: 0xde00},
		key('b', true, 3),
		key(0x1b, true, 1), key('[', true, 1), key('A', true, 1),
	} {
		r.keep(rec)
	}
	if got, want := string(r.buf), "a\U0001F600\U0001F600bbb\x1b[A"; got != want {
		t.Errorf("kept %q, want %q", got, want)
	}
}

// A pipe is not a console, so it is not a terminal: the plain log is drawn
// there, as before.
func TestRawTermSizeOnPipeIsZero(t *testing.T) {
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
	if _, err := newTTYInput(rd); err == nil {
		t.Error("newTTYInput took a pipe for a console")
	}
}

// Only keys that cannot have been typed one by one are taken for a paste, and
// only on a console that does not mark its own.
func TestMarkPasteOnlyForSeveralLinesAtOnce(t *testing.T) {
	event, err := windows.CreateEvent(nil, 1, 0, nil) // never set: no more keys come
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(event) }()
	for _, tc := range []struct {
		name  string
		sent  []string
		wants string
	}{
		{"two lines", []string{"a\rb"}, pasteStart + "a\rb" + pasteEnd},
		{"a line and its Enter", []string{"ab\r"}, "ab\r"},
		{"Enter alone", []string{"\r"}, "\r"},
		{"an arrow after Enter", []string{"\r\x1b[A"}, "\r\x1b[A"},
		{"Ctrl-C after Enter", []string{"\r\x03"}, "\r\x03"},
		{"marked, in parts", []string{pasteStart + "a", "b\rc", "d\re" + pasteEnd}, pasteStart + "ab\rcd\re" + pasteEnd},
		{"mark cut in two", []string{pasteStart[:3], pasteStart[3:] + "a\rb"}, pasteStart + "a\rb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &consoleReader{h: event}
			var got string
			for _, s := range tc.sent {
				r.buf = []byte(s)
				if err := r.markPaste(); err != nil {
					t.Fatal(err)
				}
				got += string(r.buf)
			}
			if got != tc.wants {
				t.Errorf("read %q, want %q", got, tc.wants)
			}
		})
	}
}
