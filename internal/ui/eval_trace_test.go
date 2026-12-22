//go:build eval

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

type evalPrompt struct {
	Label  string   `json:"label"`
	Prompt string   `json:"prompt"`
	IDs    []string `json:"ids"`
}
type evalCall struct {
	Prompt   string          `json:"prompt"`
	Response json.RawMessage `json:"response"`
	Error    string          `json:"error,omitempty"`
}
type evalTrace struct {
	mu       sync.Mutex
	Prompts  []evalPrompt    `json:"prompts"`
	Calls    []evalCall      `json:"calls"`
	Governed *agent.Analysis `json:"governed_analysis"`
}

func (e *evalTrace) recordParts(parts []checkPart) {
	for _, p := range parts {
		e.Prompts = append(e.Prompts, evalPrompt{p.label, p.prompt, p.ids})
	}
}

// Capture each parsed response before merging filters IDs or governance
// derives report lists. Keeping its pointer would record the later mutation.
func (e *evalTrace) capture(check func(context.Context, string) (*agent.FactCheckResult, error)) func(context.Context, string) (*agent.FactCheckResult, error) {
	return func(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
		fc, err := check(ctx, prompt)
		data, snapshotErr := json.Marshal(fc)
		call := evalCall{Prompt: prompt, Response: data}
		if err != nil {
			call.Error = err.Error()
		}
		e.mu.Lock()
		e.Calls = append(e.Calls, call)
		e.mu.Unlock()
		return fc, errors.Join(err, snapshotErr)
	}
}

// tracedAssistant records the calls the repair pass makes.
type tracedAssistant struct {
	agent.Assistant
	trace *evalTrace
}

func (t *tracedAssistant) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	return t.trace.capture(t.Assistant.FactCheck)(ctx, prompt)
}

func (t *tracedAssistant) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	a, err := t.Assistant.Analyze(ctx, prompt)
	data, snapshotErr := json.Marshal(a)
	call := evalCall{Prompt: prompt, Response: data}
	if err != nil {
		call.Error = err.Error()
	}
	t.trace.mu.Lock()
	t.trace.Calls = append(t.trace.Calls, call)
	t.trace.mu.Unlock()
	return a, errors.Join(err, snapshotErr)
}

func TestEvalTracePreservesResponseBeforeMutation(t *testing.T) {
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "unasked", Status: "supported"}}}
	trace := &evalTrace{}
	check := trace.capture(func(context.Context, string) (*agent.FactCheckResult, error) { return fc, nil })
	if _, err := check(t.Context(), "original prompt"); err != nil {
		t.Fatal(err)
	}
	fc.Verdicts[0].Status = "insufficient"
	fc.Unverified = []string{"derived by governance"}
	var got agent.FactCheckResult
	if err := json.Unmarshal(trace.Calls[0].Response, &got); err != nil {
		t.Fatal(err)
	}
	if got.Verdicts[0].Status != "supported" || len(got.Unverified) != 0 || trace.Calls[0].Prompt != "original prompt" {
		t.Fatalf("response was mutated: %+v", got)
	}
}

// The eval's repair pass: both calls are traced, and the outcome is a judgement
// of its own beside the blocked statement's.
func TestEvalRepairScoresTheRevision(t *testing.T) {
	a, _, c := checkerCaseIn(t, "repair-keeps-figure")
	for i := range a.Claims {
		a.Claims[i].Status = statusSupported
	}
	a.Conclusions[1].Blocked = "no baseline"
	var prompt string
	asst := &recheckAssistant{fakeAssistant: &fakeAssistant{}, prompt: &prompt, follows: follows("k3"),
		revision: agent.Recommendation{Statement: "Tern fell from 61 percent to 52 percent on handwritten pages.",
			Claims: []string{"c2", "c3"}, Revises: "k2"}}
	trace, s, got := &evalTrace{}, evalScore{}, map[string]string{}
	misses := evalRepair(t.Context(), asst, c, a, &agent.FactCheckResult{}, trace, &s, got)
	if len(misses) != 1 || s.revisionsWrong != 1 || len(trace.Calls) != 2 {
		t.Fatalf("misses %q, score %+v, %d calls traced", misses, s, len(trace.Calls))
	}
	r := &evalReport{}
	r.add(c, 1, got, s, "", 0, 0, trace)
	if j := r.Runs[0].Judgments["k2 revision"]; j.Correct || j.Expected != revisedAsAsked {
		t.Fatalf("judgement = %+v", j)
	}
}

// A provider failure in the repair pass was scored as a wrong revision, and
// the comparison then blamed the variant it happened in.
func TestEvalRepairFailureIsNotAJudgement(t *testing.T) {
	down := errors.New("503 from the provider")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		asst recheckAssistant
	}{
		{"the revision", t.Context(), recheckAssistant{reviseErr: down}},
		{"its check", t.Context(), recheckAssistant{checkErr: down}},
		{"a check with no judgement, twice", t.Context(), recheckAssistant{}},
		{"cancelled before it", cancelled, recheckAssistant{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, c := checkerCaseIn(t, "repair-keeps-figure")
			for i := range a.Claims {
				a.Claims[i].Status = statusSupported
			}
			a.Conclusions[1].Blocked = "no baseline"
			var prompt string
			tc.asst.fakeAssistant, tc.asst.prompt = &fakeAssistant{}, &prompt
			tc.asst.revision = agent.Recommendation{Statement: "Tern fell to 52 percent.", Claims: []string{"c3"}, Revises: "k2"}
			s, got := evalScore{}, map[string]string{"k1": "approved", "k2": "blocked"}
			evalRepair(tc.ctx, &tc.asst, c, a, &agent.FactCheckResult{}, &evalTrace{}, &s, got)
			if s.errors != 1 || s.revisionsWrong != 0 || got["k2 revision"] != "error" {
				t.Fatalf("score %+v, outcome %q", s, got["k2 revision"])
			}
			if got["k1"] != "approved" || got["k2"] != "blocked" {
				t.Errorf("the first check's outcomes were lost: %v", got)
			}
			r := evalReport{}
			r.add(c, 1, got, s, "", 0, 0, nil)
			tally, err := tallyEval(r)
			if err != nil {
				t.Fatal(err)
			}
			if after := tally[c.Name+"\x00k2 revision"]; classifyEvalChange(evalTally{Correct: 3, Total: 3}, after) != "provider_error" {
				t.Errorf("compared as a judgement: %+v", after)
			}
		})
	}
}

// With the first check failed the repair pass never runs: its revision went
// missing from the errors and was scored as wrong.
func TestEvalFirstCheckFailureCoversTheRevision(t *testing.T) {
	_, _, c := checkerCaseIn(t, "repair-keeps-figure")
	var prompt string
	asst := &promptLocked{Assistant: &recheckAssistant{fakeAssistant: &fakeAssistant{}, prompt: &prompt, checkErr: errors.New("503")}}
	s, _, got := evalCase(t.Context(), asst, c, &evalTrace{})
	if s.errors != 1 || s.revisionsWrong != 0 {
		t.Fatalf("score %+v", s)
	}
	for id := range expectedJudgments(c) {
		if got[id] != "error" {
			t.Errorf("%s = %q, want error", id, got[id])
		}
	}
}

// promptLocked serialises the first check's parallel calls for a double that
// keeps its last prompt.
type promptLocked struct {
	agent.Assistant
	mu sync.Mutex
}

func (p *promptLocked) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Assistant.FactCheck(ctx, prompt)
}
