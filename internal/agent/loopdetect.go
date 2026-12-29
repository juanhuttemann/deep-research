package agent

import (
	"bytes"
	"sync"
	"unicode"
	"unicode/utf8"
)

// errLooping is a streamed attempt cancelled because the model fell into a
// verbatim repetition loop instead of finishing.
var errLooping error = streamDeadline("the model got stuck repeating itself")

const (
	// loopWindow bounds the rolling tail buffer checked for repetition.
	loopWindow = 8192
	// loopMinPeriod and loopMaxPeriod bound the repeated unit length in bytes.
	loopMinPeriod = 32
	loopMaxPeriod = 512
	// loopMinRepeats and loopMinBytes require enough consecutive identical
	// copies that legitimate prose, tables or JSON do not false-trigger.
	loopMinRepeats = 6
	loopMinBytes   = 1024
	// loopMinLetters keeps punctuation-only rules or indentation from tripping.
	loopMinLetters = 16
	// loopCheckStep amortizes scanning across small streamed deltas.
	loopCheckStep = 128
)

// loopDetector watches streamed text (thinking or answer) for a verbatim
// repetition loop.
type loopDetector struct {
	mu      sync.Mutex
	buf     []byte
	pending int
}

// add appends chunk to the rolling tail and reports whether it ends in a
// verbatim repetition loop.
func (d *loopDetector) add(chunk string) bool {
	if chunk == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.buf = append(d.buf, chunk...)
	if len(d.buf) > loopWindow {
		d.buf = append(d.buf[:0], d.buf[len(d.buf)-loopWindow:]...)
	}
	d.pending += len(chunk)
	if len(d.buf) < loopMinBytes || d.pending < loopCheckStep {
		return false
	}
	d.pending = 0
	return hasRepetitionLoop(d.buf)
}

func hasRepetitionLoop(b []byte) bool {
	n := len(b)
	maxP := min(loopMaxPeriod, n/loopMinRepeats)
	for p := loopMinPeriod; p <= maxP; p++ {
		reps := max(loopMinRepeats, (loopMinBytes+p-1)/p)
		span := reps * p
		if span > n {
			continue
		}
		tail := b[n-span:]
		unit := tail[span-p:]
		// Fast reject: compare the penultimate unit before scanning further.
		if !bytes.Equal(tail[span-2*p:span-p], unit) {
			continue
		}
		if hasEnoughLetters(unit) && isRepeated(tail, unit) {
			return true
		}
	}
	return false
}

func isRepeated(tail, unit []byte) bool {
	p := len(unit)
	for off := len(tail) - 3*p; off >= 0; off -= p {
		if !bytes.Equal(tail[off:off+p], unit) {
			return false
		}
	}
	return true
}

func hasEnoughLetters(b []byte) bool {
	n := 0
	for len(b) > 0 {
		r, sz := utf8.DecodeRune(b)
		b = b[sz:]
		if unicode.IsLetter(r) {
			if n++; n >= loopMinLetters {
				return true
			}
		}
	}
	return false
}
