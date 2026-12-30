package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// mcpAsked is what the questions about one run have spent on this server. An
// agent asks in a loop where a reader asks one at a time, so the server's caps
// hold for all of them together.
type mcpAsked struct {
	turn chan struct{} // holds one token: one question at a time per run
	// spent is changed only by the question that has the turn.
	spent agent.Spending
}

type mcpAskArgs struct {
	ID         string  `json:"id" jsonschema:"the finished run's id, from research_start or research_list"`
	Question   string  `json:"question" jsonschema:"what to ask about the run"`
	MaxTokens  int64   `json:"max_tokens,omitempty" jsonschema:"stop after this many tokens; it can only lower the cap the server was given"`
	MaxCostUSD float64 `json:"max_cost_usd,omitempty" jsonschema:"stop at this estimated cost in US dollars; it can only lower the cap the server was given"`
}

type mcpAnswer struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
	// Tokens and CostUSD are the question's, RunTokens and RunCostUSD those of
	// every question about the run on this server.
	Tokens     int64   `json:"tokens"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
	RunTokens  int64   `json:"run_tokens"`
	RunCostUSD float64 `json:"run_cost_usd,omitempty"`
	CostNote   string  `json:"cost_note,omitempty"`
	Warning    string  `json:"warning,omitempty"`
}

func (s *mcpServer) ask(ctx context.Context, _ *mcp.CallToolRequest, in mcpAskArgs) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Question) == "" {
		return nil, nil, errors.New("the question is empty")
	}
	if in.MaxTokens < 0 || in.MaxCostUSD < 0 {
		return nil, nil, errors.New("max_tokens and max_cost_usd must be 0 or more")
	}
	path, err := s.finishedRun(in.ID)
	if err != nil {
		return nil, nil, err
	}
	d, err := s.load()
	if err != nil {
		return nil, nil, err
	}
	asked, err := lowerCaps(d.Config.Budget, in.MaxTokens, in.MaxCostUSD)
	if err != nil {
		return nil, nil, err
	}
	h, m, err := openRun(path)
	if err != nil {
		return nil, nil, err
	}
	defer h.close()
	run := s.askedAbout(path + "\x00" + ui.RunID(m))
	select {
	case <-run.turn:
		defer func() { run.turn <- struct{}{} }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	budget, err := leftOf(d.Config.Budget, run.spent, asked)
	if err != nil {
		return nil, nil, err
	}
	t, err := chatWith(d, h, m, h.turns(m, s.log), nil, func(t *talk) { t.readOnly, t.budget = true, budget })
	if err != nil {
		return nil, nil, err
	}
	answer, _, err := t.ask(ctx, in.Question)
	used := t.chat.Spending()
	run.spent.Tokens += used.Tokens
	run.spent.CostUSD += used.CostUSD
	if errors.Is(err, agent.ErrBudgetExceeded) {
		return nil, nil, fmt.Errorf("the question reached its spending cap (%s) before it was answered: it used %s, and the questions about this run %s",
			capText(asked), spentText(used), spentText(run.spent))
	}
	if err != nil {
		return nil, nil, err
	}
	res := mcpAnswer{ID: in.ID, Answer: answer, Tokens: used.Tokens, CostUSD: used.CostUSD,
		RunTokens: run.spent.Tokens, RunCostUSD: run.spent.CostUSD, CostNote: used.CostNote()}
	if t.unsaved != nil {
		res.Warning = fmt.Sprintf("could not save to the conversation: %v", t.unsaved)
	}
	return nil, res, nil
}

func (s *mcpServer) askedAbout(run string) *mcpAsked {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.asked[run]
	if a == nil {
		a = &mcpAsked{turn: make(chan struct{}, 1)}
		a.turn <- struct{}{}
		s.asked[run] = a
	}
	return a
}

// leftOf is the caps a question asked for, held to what the server's caps
// leave after spent, what the run's questions have used so far. With nothing
// left it is an error.
func leftOf(server agent.Budget, spent agent.Spending, asked agent.Budget) (agent.Budget, error) {
	spent.Budget = server
	if err := spent.Exceeded(); err != nil {
		return asked, fmt.Errorf("the questions about this run have used this server's allowance: %w", err)
	}
	if server.MaxTokens > 0 {
		asked.MaxTokens = min(asked.MaxTokens, server.MaxTokens-spent.Tokens)
	}
	if server.MaxCostUSD > 0 {
		asked.MaxCostUSD = min(asked.MaxCostUSD, server.MaxCostUSD-spent.CostUSD)
	}
	return asked, nil
}

func capText(b agent.Budget) string {
	var caps []string
	if b.MaxTokens > 0 {
		caps = append(caps, fmt.Sprintf("max_tokens %d", b.MaxTokens))
	}
	if b.MaxCostUSD > 0 {
		caps = append(caps, fmt.Sprintf("max_cost_usd %g", b.MaxCostUSD))
	}
	return strings.Join(caps, ", ")
}

func spentText(s agent.Spending) string {
	text := fmt.Sprintf("%d tokens", s.Tokens)
	if s.CostUSD > 0 {
		text += fmt.Sprintf(" (about $%.4f)", s.CostUSD)
	}
	return text
}
