package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func intp(n int) *int { return &n }

func TestQualityIn(t *testing.T) {
	cases := map[string]struct {
		body string
		want Quality
	}{
		"blocked units": {`{"question":"q","timestamp":"2026-01-01T00:00:00Z","confidence":"high","report":"r",
			"analysis":{"recommendations":[{"statement":"a","blocked":"c2 contradicted"},{"statement":"b"}],
			"conclusions":[{"statement":"c","blocked":"does not follow","revises":"r1"}]},"citations":[]}`,
			Quality{Confidence: "high", Blocked: intp(2)}},
		"nothing blocked": {`{"confidence":"medium","analysis":{"recommendations":[{"statement":"a"}]}}`,
			Quality{Confidence: "medium", Blocked: intp(0)}},
		// An instant run has no analysis: no count, not a count of 0.
		"instant": {`{"confidence":"low","report":"r","instant":true,"citations":[]}`, Quality{Confidence: "low"}},
		// A legacy analysis was the answer's text.
		"legacy analysis": {`{"confidence":"high","analysis":"the answer"}`, Quality{Confidence: "high"}},
		"long confidence": {`{"confidence":"` + strings.Repeat("x", 40) + `"}`, Quality{}},
		// An analysis after the sources is not looked for.
		"after citations": {`{"citations":[],"analysis":{"conclusions":[{"blocked":"x"}]}}`, Quality{}},
		"cut short":       {`{"confidence":"high","analysis":{"conclusions":[{"blo`, Quality{Confidence: "high"}},
		"not an object":   {`[1,2]`, Quality{}},
	}
	for name, c := range cases {
		got := QualityIn(strings.NewReader(c.body))
		if got.Confidence != c.want.Confidence || !sameCount(got.Blocked, c.want.Blocked) {
			t.Errorf("%s: QualityIn = %q %v, want %q %v", name, got.Confidence, deref(got.Blocked), c.want.Confidence, deref(c.want.Blocked))
		}
	}
}

func sameCount(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestQualityNotes(t *testing.T) {
	at := time.Date(2026, 12, 12, 15, 4, 0, 0, time.Local)
	cases := []struct {
		s    Session
		want string
	}{
		{Session{Modified: at, Number: 2, Quality: Quality{Confidence: "high", Blocked: intp(2)}}, "Dec 12 15:04 · run 2 · high confidence · 2 blocked"},
		// A count of 0 says nothing: only blocked units are worth a word.
		{Session{Modified: at, Quality: Quality{Confidence: "medium", Blocked: intp(0)}}, "Dec 12 15:04 · medium confidence"},
		{Session{Modified: at, Interrupted: true}, "Dec 12 15:04 · stopped"},
	}
	for _, c := range cases {
		if got := SessionNote(c.s); got != c.want {
			t.Errorf("SessionNote = %q, want %q", got, c.want)
		}
	}
}

func TestPriorRunNote(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		p    PriorRun
		want string
	}{
		{PriorRun{At: now.Add(-30 * time.Hour), Runs: 1, Model: "vendor/Atlas-2", Quality: Quality{Confidence: "medium", Blocked: intp(2)}, Open: "Esc, then /resume to open it"},
			"Researched before, yesterday · vendor/Atlas-2 · medium confidence · 2 blocked — Esc, then /resume to open it"},
		{PriorRun{At: now.Add(-3 * time.Hour), Runs: 3, Model: "  ", Quality: Quality{Confidence: "high"}},
			"Researched 3 times before, last 3h ago · high confidence"},
		{PriorRun{Related: true, Title: "Why  glaciers\nmove", At: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), Quality: Quality{Blocked: intp(1)}},
			"A related question was researched Nov 2: Why glaciers move · 1 blocked"},
		// A stopped run has no report to judge.
		{PriorRun{At: now.Add(-10 * time.Minute), Runs: 1, Stopped: true, Model: "vendor/Atlas-2", Open: "Esc, then /resume to continue it"},
			"Researched before, 10m ago · stopped — Esc, then /resume to continue it"},
		{PriorRun{At: time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), Runs: 1}, "Researched before, Mar 1 2025"},
	}
	for _, c := range cases {
		if got := PriorRunNote(c.p, now); got != c.want {
			t.Errorf("PriorRunNote = %q, want %q", got, c.want)
		}
	}
}

func TestSessionsCarryQuality(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a.json": `{"version":"1","question":"A?","timestamp":"2026-01-01T00:00:00Z","confidence":"high","report":"r",
			"analysis":{"conclusions":[{"statement":"x","blocked":"no"}]},"citations":[]}`,
		// Saved before runs had an analysis: listed, with no count.
		"b.json": `{"version":"1","question":"B?","timestamp":"2026-01-01T00:00:00Z","report":"r","citations":[]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Sessions(dir, nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("Sessions = %+v, %v", got, err)
	}
	for _, s := range got {
		note := QualityNote(s.Quality)
		switch s.Title {
		case "A?":
			if note != "high confidence · 1 blocked" {
				t.Errorf("A: %q", note)
			}
		case "B?":
			if note != "" || s.Quality.Blocked != nil {
				t.Errorf("B: %q %v", note, s.Quality.Blocked)
			}
		}
	}
}

// The plan's review names the earlier run, asked with the plan's question;
// an instant plan, which has no review, and a headless run never ask.
func TestConfirmBriefNamesPriorRun(t *testing.T) {
	var asked []string
	prior := func(q string) (PriorRun, bool) {
		asked = append(asked, q)
		return PriorRun{At: time.Now().Add(-time.Hour), Runs: 1, Model: "vendor/Atlas-2", Quality: Quality{Confidence: "high"}}, true
	}
	plan := newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "S", Notes: "n"}})
	plan.Question = "Why do glaciers move?"
	r := NewRenderer(discardWriter{}, Theme{})
	o := Options{KeyScript: "\r", PriorRun: prior}
	o.confirmBrief(context.Background(), NewByteReader([]byte("\r")), r, plan, false)
	if len(asked) != 1 || asked[0] != plan.Question {
		t.Fatalf("asked %q, want the plan's question", asked)
	}
	if !strings.Contains(r.priorNote, "Researched before, 1h ago · vendor/Atlas-2 · high confidence") {
		t.Errorf("priorNote = %q", r.priorNote)
	}
	r.plan = plan
	if foot := strings.Join(r.briefFoot(), "\n"); !strings.Contains(foot, "vendor/Atlas-2") {
		t.Errorf("brief foot lacks the hint:\n%s", foot)
	}
	asked = nil
	instant := newTestPlan("instant", []agent.SubTopic{{ID: "1", Name: "S"}})
	instant.Instant = true
	o.confirmBrief(context.Background(), NewByteReader([]byte("\r")), NewRenderer(discardWriter{}, Theme{}), instant, false)
	headless := Options{JSONL: true, KeyScript: "\r", PriorRun: prior}
	headless.confirmBrief(context.Background(), NewByteReader([]byte("\r")), NewRenderer(discardWriter{}, Theme{}), plan, false)
	if len(asked) != 0 {
		t.Errorf("asked %q for an instant or headless run", asked)
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
