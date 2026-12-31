package replay

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func checkPhase(t *testing.T, stage, part, prompt, reason, failed string) Phase {
	t.Helper()
	b, err := json.Marshal(&agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Reason: reason}}})
	if err != nil {
		t.Fatal(err)
	}
	return Phase{Name: "fact-check", Stage: stage, Part: part, Prompt: prompt, Output: b, Error: failed}
}

func reasonOf(t *testing.T, o *Offline, ctx context.Context, prompt string) string {
	t.Helper()
	fc, err := o.FactCheck(ctx, prompt)
	if err != nil {
		t.Fatal(err)
	}
	return fc.Verdicts[0].Reason
}

// The same prompt asked twice got two answers, and is given both in order;
// a changed prompt gets the answer of its own part, not of another.
func TestOfflineAnswersByPromptThenByPart(t *testing.T) {
	tr := &Trace{Offline: &OfflineInfo{}, Phases: []Phase{
		checkPhase(t, "", "claims c1-c3", "one", "first", ""),
		checkPhase(t, "", "claims c4-c6", "two", "other part", ""),
		checkPhase(t, "", "claims c1-c3", "one", "second", ""),
		checkPhase(t, "", "claims c7-c9", "three", "third part", ""),
	}}
	o, err := NewOffline(tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i, want := range []string{"first", "second", "second"} {
		if got := reasonOf(t, o, ctx, "one"); got != want {
			t.Errorf("answer %d = %q, want %q", i+1, got, want)
		}
	}
	if o.Substituted() != 0 {
		t.Errorf("%d answers counted as another prompt's", o.Substituted())
	}
	if got := reasonOf(t, o, agent.WithPart(ctx, "claims c7-c9"), "three, reworded"); got != "third part" || o.Substituted() != 1 {
		t.Errorf("a reworded part got %q (%d substituted)", got, o.Substituted())
	}
}

func TestOfflineNamesTheCallItCannotAnswer(t *testing.T) {
	missed := 0
	o, err := NewOffline(&Trace{Offline: &OfflineInfo{}, Phases: []Phase{checkPhase(t, "", "claims c1-c3", "one", "first", "")}}, func() { missed++ })
	if err != nil {
		t.Fatal(err)
	}
	ctx := agent.WithPart(context.Background(), "quote rescue")
	for range 2 {
		if _, err := o.FactCheck(ctx, "two"); !errors.Is(err, errNotRecorded) || !strings.Contains(err.Error(), "quote rescue") {
			t.Errorf("err = %v, want the call named", err)
		}
	}
	if missed != 1 || o.Missed() == nil {
		t.Errorf("missed called %d times, Missed %v", missed, o.Missed())
	}
}

// A call that failed in the run fails in its replay, which then goes on as
// the run did.
func TestOfflineRepeatsARecordedFailure(t *testing.T) {
	o, err := NewOffline(&Trace{Offline: &OfflineInfo{}, Phases: []Phase{
		checkPhase(t, "", "", "one", "", "timed out"), checkPhase(t, "", "", "one", "answered", ""),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.FactCheck(context.Background(), "one"); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want the recorded failure", err)
	}
	if got := reasonOf(t, o, context.Background(), "one"); got != "answered" || o.Missed() != nil {
		t.Errorf("then %q, missed %v", got, o.Missed())
	}
}
