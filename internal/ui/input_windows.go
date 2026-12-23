//go:build windows

package ui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procReadConsoleInput is loaded by name: x/sys does not wrap it.
var procReadConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleInputW")

const (
	keyEvent = 0x0001
	vkMenu   = 0x12 // the Alt key
)

// inputRecord is INPUT_RECORD with its union read as a KEY_EVENT_RECORD, the
// only event kept: focus, mouse, menu and resize events are dropped, since
// the frame re-reads its size on every tick.
type inputRecord struct {
	eventType uint16
	_         uint16
	keyDown   int32
	repeat    uint16
	vkey      uint16
	scan      uint16
	char      uint16
	control   uint32
}

// rawInputMode is the console mode the UI reads keys in: no line editing, no
// echo and no Ctrl-C signal, as raw mode is on unix, and arrows and the other
// special keys delivered as the VT escape sequences the key decoder already
// reads, rather than as virtual-key codes it knows nothing about.
func rawInputMode(old uint32) uint32 {
	raw := old &^ (windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT |
		windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_MOUSE_INPUT)
	return raw | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
}

// consoleReader reads single keys from a Windows console in raw mode.
type consoleReader struct {
	h   windows.Handle
	old uint32
	// closed guards the restore: the driver, ui.Run and a signal guard each
	// close the same Input.
	closed sync.Once
	// ignored counts keys typed before raw mode began (see ttyReader).
	ignored int

	// mu is held over a read, and by Close from marking done to the restore,
	// so no read is left waiting on a console back in line mode.
	mu   sync.Mutex
	done bool
	// buf holds the UTF-8 bytes of keys already read off the console but
	// not yet returned: one record can carry a rune of several bytes, or a
	// key repeated.
	buf []byte
	// high is a UTF-16 high surrogate waiting for its low half, which comes
	// in the next key record.
	high uint16
	// marks is set once the console has marked a paste itself, and tail is
	// the end of what it sent before that, where half a mark may be.
	marks bool
	tail  []byte
}

func (t *consoleReader) ownsTerminal() {}

// Ignored reports how many keys typed before the brief were discarded.
func (t *consoleReader) Ignored() int { return t.ignored }

// newTTYInput puts the console behind f in raw mode so single keys can be
// read, returning an error (handled by the dispatcher) when f is not one.
func newTTYInput(f *os.File) (Input, error) {
	if f == nil {
		return nil, errors.New("no input file")
	}
	h := windows.Handle(f.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(h, rawInputMode(old)); err != nil {
		return nil, err
	}
	// Confirm the mode took, as on unix: a console that accepted the call
	// and kept line input would make every key wait for Enter.
	var now uint32
	if err := windows.GetConsoleMode(h, &now); err != nil ||
		now&(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT) != 0 {
		_ = windows.SetConsoleMode(h, old)
		return nil, errors.New("raw mode not applied")
	}
	t := &consoleReader{h: h, old: old}
	writeConsole(pasteOn)
	for {
		if _, err := t.NextWithin(0); err != nil {
			break
		}
		t.ignored++
	}
	return t, nil
}

// writeConsole sends the console an escape code. It goes to CONOUT$, not to
// stdout: a console's input handle cannot be written to as a unix tty's stdin
// can, and stdout may be a file while the keys still come from the console.
func writeConsole(code string) {
	if out := conout(); out != nil && enableVT(windows.Handle(out.Fd())) {
		_, _ = io.WriteString(out, code)
	}
}

// NextWithin returns the next byte if one arrives within d. It returns
// io.EOF once the reader is closed.
func (t *consoleReader) NextWithin(d time.Duration) (byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return 0, io.EOF
	}
	deadline := time.Now().Add(d)
	for len(t.buf) == 0 {
		wait := time.Until(deadline)
		if wait < 0 {
			wait = 0
		}
		ev, err := windows.WaitForSingleObject(t.h, uint32(wait/time.Millisecond))
		if err != nil {
			return 0, err
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			return 0, errNoKeyPending
		}
		if err := t.fill(); err != nil {
			return 0, err
		}
		if err := t.markPaste(); err != nil {
			return 0, err
		}
		// A record that was no key (a focus change, a key released) left
		// nothing to return: wait out the rest of d, or say none came.
		if len(t.buf) == 0 && wait == 0 {
			return 0, errNoKeyPending
		}
	}
	b := t.buf[0]
	t.buf = t.buf[1:]
	return b, nil
}

// pasteGap is how long the console may take between two parts of a paste it
// delivers in several: far less than between two keys of the fastest typist.
const pasteGap = 10 * time.Millisecond

// markPaste puts the paste markers around a paste of several lines that the
// console sent as bare keys. Windows Terminal marks a paste when asked
// (pasteOn), but the console window of older Windows 10 releases does not
// know the request, and the first line break of a paste there was an Enter
// that sent the question unfinished. Such a paste is keys that were all
// waiting at once, with a line break before the last of them. A console that
// has marked a paste is believed from then on.
func (t *consoleReader) markPaste() error {
	if t.marks || len(t.buf) == 0 {
		return nil
	}
	sent := append(t.tail, t.buf...)
	t.marks = bytes.Contains(sent, []byte(pasteStart))
	t.tail = bytes.Clone(sent[max(0, len(sent)-len(pasteStart)+1):])
	if t.marks {
		return nil
	}
	// One key, or a key's escape sequence, is no paste to wait for more of.
	for onlyText(t.buf) && utf8.RuneCount(t.buf) > 1 {
		ev, err := windows.WaitForSingleObject(t.h, uint32(pasteGap/time.Millisecond))
		if err != nil {
			return err
		}
		if ev == uint32(windows.WAIT_TIMEOUT) {
			break
		}
		if err := t.fill(); err != nil {
			return err
		}
	}
	if onlyText(t.buf) && severalLines(t.buf) {
		t.buf = slices.Concat([]byte(pasteStart), t.buf, []byte(pasteEnd))
	}
	return nil
}

// onlyText reports whether keys are all text and line breaks: no Ctrl-C, no
// Esc and no escape sequence among them.
func onlyText(keys []byte) bool {
	return !bytes.ContainsFunc(keys, func(r rune) bool {
		return r < 0x20 && r != '\r' && r != '\n' && r != '\t' || r == 0x7f
	})
}

// severalLines reports whether an Enter among keys has text after it. One at
// their end may be the reader's own, sending what they typed.
func severalLines(keys []byte) bool {
	i := bytes.IndexByte(keys, '\r')
	return i >= 0 && len(bytes.TrimSpace(keys[i:])) > 0
}

// fill reads the records waiting on the console and keeps the characters of
// its key presses. It never blocks: it reads no more than are waiting.
func (t *consoleReader) fill() error {
	var n uint32
	if err := windows.GetNumberOfConsoleInputEvents(t.h, &n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	recs := make([]inputRecord, n)
	var got uint32
	if r, _, err := procReadConsoleInput.Call(uintptr(t.h), uintptr(unsafe.Pointer(&recs[0])),
		uintptr(n), uintptr(unsafe.Pointer(&got))); r == 0 {
		return err
	}
	for _, rec := range recs[:got] {
		t.keep(rec)
	}
	return nil
}

// keep appends the UTF-8 of one key press, joining a surrogate pair split
// across two records. The one release kept is Alt's with a character: that
// is how a character no key types arrives (an emoji, much pasted text), as
// if entered with Alt and its number on the keypad.
func (t *consoleReader) keep(rec inputRecord) {
	pressed := rec.keyDown != 0 || rec.vkey == vkMenu
	if rec.eventType != keyEvent || !pressed || rec.char == 0 {
		return
	}
	c := rec.char
	var r rune
	switch {
	case utf16.IsSurrogate(rune(c)) && c < 0xdc00:
		t.high = c
		return
	case utf16.IsSurrogate(rune(c)):
		r = utf16.DecodeRune(rune(t.high), rune(c))
		t.high = 0
	default:
		r = rune(c)
		t.high = 0
	}
	repeat := max(int(rec.repeat), 1)
	for range repeat {
		t.buf = utf8.AppendRune(t.buf, r)
	}
}

// Next waits for a key, in keyPoll steps so that a Close ends the wait.
func (t *consoleReader) Next() (byte, error) {
	for {
		b, err := t.NextWithin(keyPoll)
		if !errors.Is(err, errNoKeyPending) {
			return b, err
		}
	}
}

func (t *consoleReader) NextLine() (string, error) {
	var line []byte
	for {
		b, err := t.Next()
		if err != nil {
			return string(line), err
		}
		if b == '\r' || b == '\n' {
			return string(line), nil
		}
		line = append(line, b)
	}
}

func (t *consoleReader) Raw() bool { return true }

func (t *consoleReader) Close() {
	t.closed.Do(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.done = true
		writeConsole(pasteOff + mouseOff)
		// Keys pressed during the run are not the shell's.
		_ = windows.FlushConsoleInputBuffer(t.h)
		_ = windows.SetConsoleMode(t.h, t.old)
	})
}
