package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/tool"
)

// Turn is one question about a run and the answer it got.
type Turn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Edit says what the turn did to the report, in the application's words
	// ("proposed an edit", "saved revision 2"), not the model's: the answer
	// is written before the save happens and cannot be trusted to say it did.
	Edit string `json:"edit,omitempty"`
}

// AddEdit adds what was done to the report after the turn to its note.
func (t *Turn) AddEdit(note string) {
	t.Edit = strings.TrimPrefix(t.Edit+"; "+note, "; ")
}

// Chat is a conversation about a finished run. It is not a pipeline phase:
// the model may call the tools it is given, which read the run's saved
// sources, and the framework runs those calls until the model answers.
//
// The conversation is carried as text in each question rather than in a
// framework session, so a retried call cannot leave half a turn behind, and
// the browser can hand back the conversation it shows.
type Chat struct {
	impl *impl
	ag   *agent.Agent
	// overview is the run as the model is told it, given with each question
	// since the delimiters around its page text are each question's own.
	overview string
	Turns    []Turn
	// State, when set, is said ahead of each question and kept out of the
	// turn: the report's edit as it stands now (a pending proposal, the
	// revision in effect), which an earlier turn's text may no longer tell.
	State func() string
}

// NewChat starts a conversation whose model knows the run from overview and
// reads the rest through tools.
func NewChat(cfg Config, overview string, tools []tool.Tool) (*Chat, error) {
	impl, newAgent, err := connect(cfg, true)
	if err != nil {
		return nil, err
	}
	return &Chat{impl: impl, ag: newAgent("chat", cfg.ChatInstructions, tools), overview: overview}, nil
}

// Throttle puts the conversation's calls under a model limit, as a run's
// are: a 429 then waits out its cooldown under the limit instead of using
// up the call's retries, and lowers the limit saved for the next run. One
// question is asked at a time, so the limit only ever holds a call back
// after a 429.
func (c *Chat) Throttle(t Throttling) {
	t.NoSearch = true
	c.impl.Throttle(t)
}

// SetBudget caps what the conversation spends from here on, checked before
// each model request, those of a tool loop included. With none, as drsh ask
// has it, the reader asking is the cap.
func (c *Chat) SetBudget(b Budget) { c.impl.SetBudget(b) }

// Spending is what the conversation has spent so far.
func (c *Chat) Spending() Spending { return c.impl.Spending() }

// chatTurnsSent and chatAnswerRunes bound the conversation each question
// carries. The whole of it went with every question, and it is saved and
// reloaded with the run: a long one grew past the context window, and from
// then on every question about the run failed the same way. The latest
// turns are what a follow-up refers to; an older answer can be asked again.
const (
	chatTurnsSent   = 8
	chatAnswerRunes = 4000
)

// Ask answers q, with the latest of the conversation so far ahead of it.
func (c *Chat) Ask(ctx context.Context, q string) (string, error) {
	var sb strings.Builder
	turns := c.Turns
	if n := len(turns) - chatTurnsSent; n > 0 {
		fmt.Fprintf(&sb, "(%d earlier questions of this conversation are left out.)\n\n", n)
		turns = turns[n:]
	}
	for _, t := range turns {
		// An answer quotes the pages it was read from.
		fmt.Fprintf(&sb, "Earlier question: %s\nYour answer: %s\n", clip(t.Question, chatAnswerRunes), Untrusted(clip(t.Answer, chatAnswerRunes)))
		if t.Edit != "" {
			fmt.Fprintf(&sb, "What it did to the report: %s\n", t.Edit)
		}
		sb.WriteString("\n")
	}
	if c.State != nil {
		if st := c.State(); st != "" {
			sb.WriteString(st)
			sb.WriteString("\n\n")
		}
	}
	sb.WriteString(q)
	// Made here rather than in callWith: the overview and the tools' replies
	// take the same delimiters as the question.
	f := newFence()
	ctx = withFence(ctx, f)
	opts := append(slices.Clone(c.impl.params(c.impl.sentEffort(ctx, c.impl.effort.Chat), false)),
		agent.WithInstructions(f.apply(c.overview)))
	answer, err := c.impl.callWith(replyOnly(ctx), c.ag, sb.String(), nil, opts...)
	// An answer cut off at the output limit is still most of an answer, and
	// prose, as a report is.
	keptCutOff(ctx, err)
	if err != nil && !errors.Is(err, errCutOff) {
		return "", err
	}
	c.Turns = append(c.Turns, Turn{Question: q, Answer: answer})
	return answer, nil
}
