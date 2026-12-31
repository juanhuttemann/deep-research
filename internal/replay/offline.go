package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// OfflineInfo is what a run did that its recorded answers alone do not say,
// and that decides which calls the Driver makes. A replay under other settings
// would split the fact-check differently and ask for answers no trace holds.
type OfflineInfo struct {
	Provider string `json:"provider,omitempty"`
	// Rechecks is whether another model rechecked contradictions.
	Rechecks bool `json:"rechecks,omitempty"`
	// FactCheckMaxCalls is the run's fact_check_max_calls.
	FactCheckMaxCalls int `json:"fact_check_max_calls,omitempty"`
	// Stopped is where the run's spending cap ended it before its next phase,
	// nil for a run that went on. The replay spends nothing, and would ask for
	// answers the run never got.
	Stopped *Stop `json:"stopped,omitempty"`
}

// Stop is a run ended by its spending cap: the stage it had finished, and the
// cap reached.
type Stop struct {
	After  string `json:"after"`
	Reason string `json:"reason"`
}

// errNotRecorded is the error of a call the trace has no answer for.
var errNotRecorded = errors.New("the trace has no answer recorded for it")

// Offline is a model that answers each phase as a trace recorded it and
// reaches nothing. Play wraps it for the plan and the searches.
//
// The answers are the parsed ones, so a replay exercises the Driver, the
// governance and the report, and neither the parsing of a reply nor the
// retries under a call.
type Offline struct {
	trace *Trace
	// missed is called on the first call with no answer: the Driver turns a
	// failed phase into a lesser report, which would pass for the replay's.
	missed func()

	mu     sync.Mutex // the fact-check's parts ask at once
	served []bool     // by phase
	other  int
	miss   error
}

// NewOffline answers from t, and calls missed once when t lacks an answer.
// It refuses a trace that does not say what an offline replay needs.
func NewOffline(t *Trace, missed func()) (*Offline, error) {
	if t.Offline == nil {
		return nil, errors.New("this trace was recorded before offline replays and lacks what one needs: record a new one with drsh -p \"question\" --trace, or make one from this trace's evidence with drsh --replay <trace> --trace (which calls the model)")
	}
	return &Offline{trace: t, missed: missed, served: make([]bool, len(t.Phases))}, nil
}

// Substituted is how many calls got the recorded answer to another prompt.
func (o *Offline) Substituted() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.other
}

// Missed is the first call the trace had no answer for, nil for none.
func (o *Offline) Missed() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.miss
}

// answer decodes into out the recorded answer to prompt, and returns the
// recorded error.
func (o *Offline) answer(ctx context.Context, name, prompt string, out any) error {
	// A stopped run asks for nothing: answered, its parts still going would
	// have counted as calls the trace lacks.
	if err := ctx.Err(); err != nil {
		return err
	}
	i := o.pick(name, agent.StageName(ctx), agent.PartName(ctx), prompt)
	if i < 0 {
		return o.fail(callName(name, agent.StageName(ctx), agent.PartName(ctx)))
	}
	p := o.trace.Phases[i]
	if len(p.Output) > 0 {
		if err := json.Unmarshal(p.Output, out); err != nil {
			return fmt.Errorf("replay: recorded %s answer: %w", name, err)
		}
	}
	if p.Error != "" {
		// As recorded: an incomplete report quotes it.
		return errors.New(p.Error)
	}
	return nil
}

// pick is the phase that answers the call, -1 for none. The same prompt comes
// first, in the order recorded: a call asked again got a second answer. Asked
// more often than recorded, its last answer stands. A changed prompt gets the
// next unused answer of the same stage and part.
func (o *Offline) pick(name, stage, part, prompt string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	last, similar := -1, -1
	for i, p := range o.trace.Phases {
		if p.Name != name {
			continue
		}
		switch {
		case p.Prompt == prompt && !o.served[i]:
			o.served[i] = true
			return i
		case p.Prompt == prompt:
			last = i
		case similar < 0 && !o.served[i] && p.Stage == stage && p.Part == part:
			similar = i
		}
	}
	if last >= 0 || similar < 0 {
		return last
	}
	o.served[similar] = true
	o.other++
	return similar
}

func (o *Offline) fail(call string) error {
	err := fmt.Errorf("replay: %s: %w", call, errNotRecorded)
	o.mu.Lock()
	first := o.miss == nil
	if first {
		o.miss = err
	}
	o.mu.Unlock()
	if first && o.missed != nil {
		o.missed()
	}
	return err
}

// callName names a call by its phase, and by its stage and part when they say
// more.
func callName(name, stage, part string) string {
	var more []string
	if stage != "" && !strings.EqualFold(stage, name) {
		more = append(more, "stage "+stage)
	}
	if part != "" {
		more = append(more, part)
	}
	if len(more) == 0 {
		return "the " + name + " call"
	}
	return "the " + name + " call (" + strings.Join(more, ", ") + ")"
}

func (o *Offline) Analyze(ctx context.Context, prompt string) (out *agent.Analysis, err error) {
	err = o.answer(ctx, "analyze", prompt, &out)
	return out, err
}

func (o *Offline) FactCheck(ctx context.Context, prompt string) (out *agent.FactCheckResult, err error) {
	err = o.answer(ctx, "fact-check", prompt, &out)
	return out, err
}

func (o *Offline) Summarize(ctx context.Context, prompt string) (out *agent.Summary, err error) {
	err = o.answer(ctx, "summarize", prompt, &out)
	return out, err
}

func (o *Offline) Answer(ctx context.Context, prompt string) (out *agent.Summary, err error) {
	err = o.answer(ctx, "answer", prompt, &out)
	return out, err
}

// The Player serves these, so one that arrives here is a call the replay must
// not make.

func (o *Offline) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return nil, o.fail("the follow-ups call")
}
func (o *Offline) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	return nil, o.fail(fmt.Sprintf("the search %q", query))
}
func (o *Offline) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{}, o.fail("the plan call")
}
func (o *Offline) Clarify(context.Context, string) ([]agent.Question, error) {
	return nil, o.fail("the clarify call")
}

func (o *Offline) SetSourceBudget(int)           {}
func (o *Offline) SkipSources(func(string) bool) {}
func (o *Offline) SetProgress(func(string))      {}
func (o *Offline) TokensUsed() int               { return 0 }

// ModelInfo names the recorded model: the report's text is that model's.
func (o *Offline) ModelInfo() (string, string) {
	return o.trace.Model, o.trace.Offline.Provider
}

// RecordedStop is where the recorded run's spending cap ended it, "" for a run
// it did not end.
func (o *Offline) RecordedStop() (after, reason string) {
	if s := o.trace.Offline.Stopped; s != nil {
		return s.After, s.Reason
	}
	return "", ""
}

// Rechecks reports whether the recorded run rechecked contradictions.
func (o *Offline) Rechecks() bool { return o.trace.Offline.Rechecks }
