package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// callFrame is a renderer in the fact-check whose calls are at the states
// given, at a clock the test moves.
func callFrame(t *testing.T, rows, cols int) (*Renderer, func(time.Duration)) {
	t.Helper()
	var buf bytes.Buffer
	r := liveRenderer(&buf, rows, cols)
	r.T.Enabled = false
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.clock, r.startTime = func() time.Time { return now }, now
	r.Emit(Event{Type: SubAgent, SubID: "1", SubName: "Specs", SubState: "done"})
	r.Emit(Event{Type: Phase, Phase: "Fact-Check", Detail: "Verifying claims against sources"})
	for _, p := range []string{"claims c1-c6", "claims c7-c13", "claims c14-c20", "recommendations r1-r2, conclusion k1", "conclusions k2-k4"} {
		r.Emit(Event{Type: Call, Part: p, Call: &agent.CallState{State: agent.CallWaiting, Attempt: 1, Asked: 3}})
	}
	t.Cleanup(func() { r.Close() })
	return r, func(d time.Duration) {
		// The ticker reads the clock from its own goroutine.
		r.mu.Lock()
		defer r.mu.Unlock()
		now = now.Add(d)
	}
}

func frameText(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.frameLines(), "\n")
}

// The fact-check's calls took the one status line in turn, several times a
// second: it read as one call starting over. Each has a row that stays put,
// and the line they shared is gone.
func TestParallelCallsHaveARowEach(t *testing.T) {
	r, pass := callFrame(t, 40, 100)
	emit := func(part string, s agent.CallState) { r.Emit(Event{Type: Call, Part: part, Call: &s}) }
	emit("conclusions k2-k4", agent.CallState{State: agent.CallDone, Judged: 3, Asked: 3})
	emit("claims c14-c20", agent.CallState{State: agent.CallWriting, Attempt: 1, Judged: 3, Asked: 7})
	emit("claims c7-c13", agent.CallState{State: agent.CallThinking, Attempt: 1, Seconds: 5})
	emit("claims c1-c6", agent.CallState{State: agent.CallWaiting, Attempt: 2, Attempts: 3})
	emit("recommendations r1-r2, conclusion k1", agent.CallState{State: agent.CallFailed, Asked: 3})
	r.Emit(Event{Type: Info, Transient: true, Detail: "fact-checking claims c14-c20 — 3 judged · 1:38"})
	pass(27 * time.Second)
	frame := frameText(r)
	want := strings.Join([]string{
		"    ○ claims c1-c6                           attempt 2 · waiting 0:27",
		"    ● claims c7-c13                          thinking 0:32",
		"    ● claims c14-c20                         ~3 of 7 judged",
		"    ✗ recommendations r1-r2, conclusion k1   failed, not checked",
		"    ✓ conclusions k2-k4                      3 of 3 judged",
	}, "\n")
	if !strings.Contains(frame, want) {
		t.Errorf("want the calls in order:\n%s\nframe:\n%s", want, frame)
	}
	if strings.Contains(frame, "1:38") || !strings.Contains(frame, "Verifying claims against sources") {
		t.Errorf("the shared status line should be the phase's:\n%s", frame)
	}

	emit("claims c1-c6", agent.CallState{State: agent.CallRetrying, Attempt: 3, Attempts: 3})
	emit("claims c14-c20", agent.CallState{State: agent.CallStalled, Attempt: 1, Judged: 4, Asked: 7, Seconds: 10})
	if frame = frameText(r); !strings.Contains(frame, "retrying, attempt 3 of 3") || !strings.Contains(frame, "~4 of 7 judged · no new output 0:10") {
		t.Errorf("retry and stall rows:\n%s", frame)
	}

	// The revision is one call: it has the status line back.
	r.Emit(Event{Type: Phase, Phase: "Fact-Check", Detail: "Revising 2 statements the check did not approve"})
	r.Emit(Event{Type: Info, Transient: true, Detail: "analyzing — thinking · 0:03"})
	if frame = frameText(r); strings.Contains(frame, "claims c1-c6") || !strings.Contains(frame, "analyzing — thinking") {
		t.Errorf("the rows should go with their phase:\n%s", frame)
	}
}

// A frame with no room for a row each sums the calls up, naming the one that
// has been silent longest: a count alone would hide that one is stuck.
func TestShortFrameSumsUpTheCalls(t *testing.T) {
	r, pass := callFrame(t, 40, 100)
	for i := 2; i <= 8; i++ {
		r.Emit(Event{Type: SubAgent, SubID: fmt.Sprint(i), SubName: "Topic", SubState: "done"})
	}
	for _, id := range []string{"f1", "f2"} {
		r.Emit(Event{Type: SubAgent, SubID: id, SubName: "Follow-up", SubState: "done"})
	}
	// A row of the tree, the status and five calls: they just fit, and a tree
	// of one row has no divider to make room for.
	r.mu.Lock()
	r.rows = 40
	if got := r.agentLines(7); len(got) != 7 || !strings.Contains(got[6], "conclusions k2-k4") {
		t.Errorf("seven rows fit each call:\n%s", strings.Join(got, "\n"))
	}
	r.mu.Unlock()
	for rows := 40; rows >= 14; rows-- {
		r.mu.Lock()
		r.rows = rows
		lines := r.frameLines()
		r.mu.Unlock()
		frame := strings.Join(lines, "\n")
		if len(lines) > rows-1 || !strings.Contains(frame, "conclusions k2-k4") && !strings.Contains(frame, "calls running") {
			t.Errorf("%d rows: the frame is %d, and must show the calls or their summary:\n%s", rows, len(lines), frame)
		}
		// A common terminal keeps the rows: the finished tree gives way.
		if rows == 24 && !strings.Contains(frame, "conclusions k2-k4") {
			t.Errorf("24 rows should show each call:\n%s", frame)
		}
	}
	r.Emit(Event{Type: Call, Part: "conclusions k2-k4", Call: &agent.CallState{State: agent.CallDone, Judged: 3, Asked: 3}})
	pass(20 * time.Second)
	r.Emit(Event{Type: Call, Part: "claims c1-c6", Call: &agent.CallState{State: agent.CallWaiting, Attempt: 2}})
	pass(7 * time.Second)
	r.mu.Lock()
	r.rows = 14
	r.mu.Unlock()
	frame := frameText(r)
	if !strings.Contains(frame, "4 of 5 calls running · claims c7-c13 silent longest, 0:27") || strings.Contains(frame, "○ claims") {
		t.Errorf("want the summary alone:\n%s", frame)
	}
}

// Every call is named before any reports, in order, and each says how it
// ended; a check of one call has no rows.
func TestFactCheckReportsItsCalls(t *testing.T) {
	a := &agent.Analysis{Claims: claimsN(12), Conclusions: []agent.Recommendation{{Statement: "s", Claims: []string{"c1"}}}}
	sink := &MultiSink{}
	checker := &callChecker{}
	d := NewDriver(checker, sink, nil, 1)
	if _, err := d.factCheckAll(context.Background(), a, nil, true); err == nil {
		t.Fatal("want the failed call's error")
	}
	// The saved timeline keeps whose state each was, and what.
	m := BuildMeta(&agent.ResearchResult{}, sink.TimelineSnapshot(), "quick", 0, 0)
	if i := slices.IndexFunc(m.Timeline, func(e TimelineEntry) bool { return e.Type == string(Call) }); i < 0 ||
		m.Timeline[i].Part == "" || m.Timeline[i].Call == nil {
		t.Errorf("the saved timeline lost the calls: %+v", m.Timeline)
	}
	var names []string
	last := map[string]agent.CallState{}
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Call {
			names = append(names, e.Part)
			last[e.Part] = *e.Call
		}
	}
	parts := []string{"claims c1-c6", "claims c7-c12", "conclusion k1"}
	if len(names) != 6 || !slices.Equal(names[:3], parts) {
		t.Errorf("call events %q, want the three named first and then each ended", names)
	}
	for part, want := range map[string]agent.CallState{
		// One of the six, judged twice, and another call's: one judged.
		parts[0]: {State: agent.CallDone, Judged: 1, Asked: 6},
		parts[1]: {State: agent.CallFailed, Asked: 6},
		parts[2]: {State: agent.CallDone, Judged: 1, Asked: 1},
	} {
		if last[part] != want {
			t.Errorf("%s ended %+v, want %+v", part, last[part], want)
		}
	}

	sink = &MultiSink{}
	if _, err := NewDriver(checker, sink, nil, 1).factCheckAll(context.Background(), &agent.Analysis{Claims: claimsN(3)}, nil, true); err != nil {
		t.Fatal(err)
	}
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Call {
			t.Errorf("a check of one call sent %+v", e)
		}
	}
}

type callChecker struct{ fakeAssistant }

func (c *callChecker) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	switch {
	case isInferenceCheck(p):
		return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: true}}}, nil
	case strings.Contains(unmarked.Replace(p), "c7 ["):
		return nil, errors.New("provider timed out")
	}
	return &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1"}, {ID: "c1"}, {ID: "c9"}}}, nil
}

// "inferences r1-k1" named neither kind, and is no range.
func TestUnitsLabelNamesEachKind(t *testing.T) {
	for want, ids := range map[string][]string{
		"recommendations r1-r2, conclusion k1": {"r1", "r2", "k1"},
		"conclusions k2-k4":                    {"k2", "k3", "k4"},
		"recommendation r3":                    {"r3"},
		"recommendation r3, conclusions k1-k2": {"r3", "k1", "k2"},
	} {
		if got := unitsLabel(ids); got != want {
			t.Errorf("unitsLabel(%v) = %q, want %q", ids, got, want)
		}
	}
}

// A sub-agent's total read before another's was sent, and sent after it,
// took the count on screen back.
func TestTokenTotalOnlyGrows(t *testing.T) {
	sink := &MultiSink{}
	for _, n := range []int{100, 200, 100, 0} {
		sink.Emit(Event{Type: Token, Tokens: n})
	}
	var got []int
	for _, e := range sink.TimelineSnapshot() {
		got = append(got, e.Tokens)
	}
	if want := []int{100, 200, 200, 0}; !slices.Equal(got, want) {
		t.Errorf("totals %v, want %v", got, want)
	}
}
