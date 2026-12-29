package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// lmStudioReasoning is an LM Studio with the run's model, whose capabilities
// have the reasoning object given, "" for none.
func lmStudioReasoning(reasoning string) map[string]string {
	capabilities := `"vision":true`
	if reasoning != "" {
		capabilities += `,"reasoning":` + reasoning
	}
	return map[string]string{"GET /api/v1/models": fmt.Sprintf(
		`{"models":[{"key":"other","capabilities":{}},{"key":"small:3b","loaded_instances":[],"capabilities":{%s}}]}`, capabilities)}
}

const onOffReasoning = `{"allowed_options":["off","on"],"default":"on"}`

// lastEffort is the reasoning_effort of the last completion asked for, nil
// for none.
func (s *loadedServer) lastEffort() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bodies) == 0 {
		return "no request"
	}
	return s.bodies[len(s.bodies)-1]["reasoning_effort"]
}

// LM Studio took low as on for a model that only has on and off, so the calls
// meant to be quick thought in full. Everywhere else the level goes as it is.
func TestLowEffortTurnsOnOffThinkingOff(t *testing.T) {
	onOff := lmStudioReasoning(onOffReasoning)
	for name, tc := range map[string]struct {
		routes       map[string]string
		effort, want string
	}{
		"low":     {onOff, "low", "none"},
		"minimal": {onOff, "minimal", "none"},
		"none":    {onOff, "none", "none"},
		"medium":  {onOff, "medium", "medium"},
		"high":    {onOff, "high", "high"},
		"max":     {onOff, "max", "max"},
		"default": {onOff, "", ""},
		"loaded under another name": {map[string]string{"GET /api/v1/models": `{"models":[{"key":"m","loaded_instances":[{"id":"small:3b"}],"capabilities":{"reasoning":` + onOffReasoning + `}}]}`},
			"low", "none"},
		"model with levels":     {lmStudioReasoning(`{"allowed_options":["low","medium","high"],"default":"low"}`), "low", "low"},
		"on, off and levels":    {lmStudioReasoning(`{"allowed_options":["off","on","low"],"default":"on"}`), "low", "low"},
		"always on":             {lmStudioReasoning(`{"allowed_options":["on"],"default":"on"}`), "low", "low"},
		"no reasoning settings": {lmStudioReasoning(""), "low", "low"},
		"model not listed":      {map[string]string{"GET /api/v1/models": `{"models":[]}`}, "low", "low"},
		"unknown route":         {map[string]string{"GET /api/v1/models": `{"error":"Unexpected endpoint or method."}`}, "low", "low"},
		"older LM Studio":       {map[string]string{"GET /api/v0/models": `{"data":[{"id":"small:3b"}]}`}, "low", "low"},
		"another server":        {nil, "low", "low"},
	} {
		t.Run(name, func(t *testing.T) {
			s, a := newLoadedServer(t, Config{Effort: Effort{Analyze: tc.effort}}, tc.routes)
			var lines []string
			a.SetProgress(func(l string) { lines = append(lines, l) })
			if _, err := a.Analyze(context.Background(), "p"); err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			got, _ := s.lastEffort().(string)
			if got != tc.want {
				t.Errorf("sent effort %q, want %q", got, tc.want)
			}
			said := strings.Contains(strings.Join(lines, "\n"), "effort "+tc.effort+", sent as none: this model's thinking is only on or off")
			if changed := tc.want != tc.effort; said != changed {
				t.Errorf("the phase line says the level was changed: %v, want %v:\n%s", said, changed, strings.Join(lines, "\n"))
			}
		})
	}
}

// With thinking off some models misread the image check, and the run stops.
func TestImageCallsKeepOnOffThinkingOn(t *testing.T) {
	for effort, want := range map[string]string{"low": "low", "none": "none"} {
		s, a := newLoadedServer(t, Config{Effort: Effort{Vision: effort}}, lmStudioReasoning(onOffReasoning))
		// The answer does not matter, only what was asked.
		_, _ = a.(*impl).inspect(context.Background(), "p", []byte("png"), "image/png")
		if got := s.lastEffort(); got != want {
			t.Errorf("%s: an image call was sent effort %v, want %s", effort, got, want)
		}
	}
}

// The settings are the model's own, so they are asked for once; a model not
// listed yet may be loaded under that name later.
func TestOnOffThinkingIsLearnedOnce(t *testing.T) {
	asked, listed := 0, false
	o := onOffThinking{ask: func(context.Context) (bool, bool) { asked++; return listed, listed }}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var got []bool
	for i := range 4 {
		listed = i > 0
		ctx := context.Background()
		if i == 1 {
			ctx = gone
		}
		got = append(got, o.is(ctx))
	}
	if want := []bool{false, true, true, true}; !slices.Equal(got, want) || asked != 3 {
		t.Errorf("got %v in %d questions, want %v in 3", got, asked, want)
	}
}

// A server that lists off and still refuses none is asked without a level, and
// the phase line stops saying none is sent.
func TestRefusedNoneIsNotSaidToBeSent(t *testing.T) {
	_, a := newLoadedServer(t, Config{}, lmStudioReasoning(onOffReasoning))
	i := a.(*impl)
	i.refused.add("none")
	if got, want := i.phaseEffort(context.Background(), "low"), "effort none refused by the endpoint, provider's default"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
}

// The planner is at low by default, and its line named only the model and the
// deadline: a run did not say that its plan was asked for without thinking.
func TestPlanSaysTheEffortItIsSent(t *testing.T) {
	for name, tc := range map[string]struct {
		routes     map[string]string
		sent, said string
	}{
		"on and off": {lmStudioReasoning(onOffReasoning), "none", "effort low, sent as none: this model's thinking is only on or off"},
		"levels":     {lmStudioReasoning(`{"allowed_options":["low","medium","high"],"default":"low"}`), "low", "effort low"},
	} {
		t.Run(name, func(t *testing.T) {
			s, a := newLoadedServer(t, Config{Effort: Effort{Plan: "low"}}, tc.routes)
			var lines []string
			a.SetProgress(func(l string) { lines = append(lines, l) })
			if _, err := a.Plan(context.Background(), "how do tides work", Breadth{Max: 3}, nil); err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if got := s.lastEffort(); got != tc.sent {
				t.Errorf("the plan was sent effort %v, want %s", got, tc.sent)
			}
			if want := "asking small:3b for sub-topics (up to 1m) · " + tc.said; !slices.Contains(lines, want) {
				t.Errorf("no line %q in:\n%s", want, strings.Join(lines, "\n"))
			}
		})
	}
}
