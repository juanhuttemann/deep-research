package agent

import (
	"fmt"
	"strings"
	"testing"
)

func TestLoopDetectorCatchesVerbatimRepetition(t *testing.T) {
	var d loopDetector
	line := "- In passage 8.168: \"In 2024, data centers were estimated to account for about 1.5% of global electricity consumption.\" Not 2022.\n"
	triggered := false
	for range 12 {
		if d.add(line) {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatal("expected loopDetector to catch 12 verbatim repetitions")
	}
}

func TestLoopDetectorIgnoresNormalProseAndPunctuation(t *testing.T) {
	var d loopDetector
	for i := range 25 {
		chunk := fmt.Sprintf("{\"id\":\"c%d\",\"claim\":\"Claim number %d states an observed fact from source %d.\"}\n", i, i, i)
		if d.add(chunk) {
			t.Fatalf("false positive on distinct claims at i=%d", i)
		}
	}
	var punct loopDetector
	rule := strings.Repeat("----------------------------------------\n", 15)
	if punct.add(rule) {
		t.Fatal("false positive on punctuation-only horizontal rule")
	}
}

func TestLoopDetectorCatchesNonASCIIRepetition(t *testing.T) {
	var d loopDetector
	line := "В 2024 году центры обработки данных потребили около полутора процентов мировой электроэнергии.\n"
	triggered := false
	for range 12 {
		if d.add(line) {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatal("expected loopDetector to catch non-ASCII verbatim repetitions")
	}
}
