package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// maxRefinements bounds the changes asked of one plan: each is sent to every
// phase that is given the reading.
const maxRefinements = 10

// refinement is text as the reading carries it: one line, bounded as an
// answer is, with no question (agent.Clarification).
func refinement(text string) (Clarification, error) {
	text = OneLine(text)
	if text == "" {
		return Clarification{}, errors.New("say what to change in the plan")
	}
	if utf8.RuneCountInString(text) > maxAnswer {
		return Clarification{}, fmt.Errorf("a change to the plan is at most %d characters", maxAnswer)
	}
	return Clarification{Answer: text}, nil
}

// refinements are the changes asked of a plan among its reading, in order.
func refinements(cs []Clarification) []Clarification {
	var out []Clarification
	for _, c := range cs {
		if c.Question == "" {
			out = append(out, c)
		}
	}
	return out
}

// answered are the answers to the clarifying questions among a reading.
func answered(cs []Clarification) []Clarification {
	var out []Clarification
	for _, c := range cs {
		if c.Question != "" {
			out = append(out, c)
		}
	}
	return out
}

// CheckRefine is why plan cannot be changed as text asks, nil when it can:
// what is wrong before any model call.
func CheckRefine(plan *Plan, text string) error {
	if plan.Instant {
		return errors.New("an instant plan searches the question alone: there is no plan to change")
	}
	if _, err := refinement(text); err != nil {
		return err
	}
	if len(refinements(plan.Clarifications)) >= maxRefinements {
		return fmt.Errorf("a plan is changed at most %d times: edit its sub-topics, or plan the question again", maxRefinements)
	}
	return nil
}

// refined is plan changed as the reader asked in text: one planner call over
// the plan as it stands, edits included. The sub-topics are the planner's
// answer, the budget follows their count, and the rest of the plan stays.
// The change joins the reading, so the report is written for it too.
func (o Options) refined(ctx context.Context, plan *Plan, text string) (*Plan, error) {
	if err := CheckRefine(plan, text); err != nil {
		return nil, err
	}
	c, err := refinement(text)
	if err != nil {
		return nil, err
	}
	np := plan.clone()
	np.Clarifications = append(np.Clarifications, c)
	out, err := o.Assistant.Plan(ctx, plan.Question, agent.Breadth{Max: MaxSubTopics, Draft: np.SubTopics, Papers: plan.Academic == ""}, np.Clarifications)
	if err != nil {
		return nil, err
	}
	if len(out.SubTopics) == 0 {
		return nil, errors.New("the planner gave no changed plan")
	}
	// The scope said why the plan had the count it had, which the reader
	// has now changed.
	np.SubTopics, np.Scope = slices.Clone(out.SubTopics), ""
	if out.Title != "" {
		np.Title = out.Title
	}
	return renumbered(np), nil
}

// refineBrief is the brief's p key: plan changed as text asks, or plan as it
// was with the reason.
func (o Options) refineBrief(ctx context.Context, in Input, r *Renderer, plan *Plan, text string) *Plan {
	np := o.planAgain(ctx, in, r, plan, "changing the plan… ", func() (*Plan, error) { return o.refined(ctx, plan, text) })
	if note := GrownNote(plan, np); note != "" {
		r.SetBriefNote(note)
	}
	return np
}

// GrownNote is what a change to the plan says when it grew the plan past
// the sub-topics its tier plans, "" when it did not. A change may add
// topics, and the budget follows their count, so a quick plan could leave
// the review costing more than a standard one with nothing on screen to say
// so. A plan already past its tier (--topics) and left at its size says
// nothing: the reader chose that size before.
func GrownNote(before, after *Plan) string {
	n, tier := len(after.SubTopics), after.Depth.SubTopics
	if n <= len(before.SubTopics) || tier <= 0 || n <= tier {
		return ""
	}
	return fmt.Sprintf("the change grew the plan to %d sub-topics, more than %s plans (%d): max sources is now %d, was %d",
		n, after.Depth.Key, tier, after.MaxSources, before.MaxSources)
}

// PlanGrown is the Code of the info event GrownNote is sent as. The
// planner's own progress lines are info events of the Plan phase too, and
// the serve page showed one of them as the notice after a change that grew
// nothing.
const PlanGrown = "plan-grown"

// noteGrown says a --refine grew the plan past its tier: an info event
// under --jsonl, which the serve page's review shows, else a warning on
// stderr, as a capped --sources says.
func (o Options) noteGrown(sink *MultiSink, before, after *Plan) {
	note := GrownNote(before, after)
	switch {
	case note == "":
	case o.JSONL:
		sink.Emit(Event{Type: Info, Phase: "Plan", Code: PlanGrown, Detail: note})
	default:
		_, _ = fmt.Fprintf(o.Stderr, "warning: %s\n", note)
	}
}

// planAgain makes the brief's plan again with replan, its progress in the
// brief's note under lead. A planner that fails keeps the plan on screen,
// with the reason.
func (o Options) planAgain(ctx context.Context, in Input, r *Renderer, plan *Plan, lead string, replan func() (*Plan, error)) *Plan {
	note := func(msg string) {
		r.SetBriefNote(lead + msg)
		r.RenderBrief(plan)
	}
	note("")
	// The planner's progress is the note's: printed, it landed on top of the
	// brief. Handed back after as buildPlan hands it back.
	o.Assistant.SetProgress(callProgress(note, true))
	began := time.Now()
	np, err := replan()
	agent.ExtendStage(ctx, time.Since(began))
	o.Assistant.SetProgress(func(msg string) { _, _ = fmt.Fprintf(o.Stderr, "%s\n", msg) })
	// Keys pressed while the planner ran were pressed at a brief that was
	// about to be replaced: an Enter among them would launch a plan never
	// seen.
	discardTyped(in)
	if err != nil {
		r.SetBriefNote("could not plan again (" + err.Error() + "); kept the plan")
		return plan
	}
	r.SetBriefNote("")
	return np
}

// readRefinement asks what to change in the plan.
func readRefinement(in Input, r *Renderer, seed string) (string, bool) {
	text, ok := readPromptSeeded(in, seed, func(text string, cursor int) {
		r.SetPromptAt("change the plan", text, cursor)
	})
	r.SetPrompt("", "")
	text = truncate(OneLine(text), maxAnswer)
	return text, ok && strings.TrimSpace(text) != ""
}
