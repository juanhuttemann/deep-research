package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// spendingOf is what a's run has spent, false for an assistant that cannot
// say (a test double, a replay of nothing).
func spendingOf(a agent.Assistant) (agent.Spending, bool) {
	s, ok := a.(interface{ Spending() agent.Spending })
	if !ok {
		return agent.Spending{}, false
	}
	return s.Spending(), true
}

// spentUSD is a's estimated cost so far, 0 when nothing it used has a known
// price, and the part paid searches and page reads cost.
func spentUSD(a agent.Assistant) (total, search float64) {
	s, _ := spendingOf(a)
	return s.CostUSD, s.SearchUSD
}

// FormatCost is an estimated cost as both surfaces print it: "~$0.14",
// "<$0.01" under a cent, "" for none, which is a price nobody knows and
// never $0.00. web's fmtCost reads the same.
func FormatCost(usd float64) string {
	switch {
	case usd <= 0:
		return ""
	case usd < 0.01:
		return "<$0.01"
	}
	return fmt.Sprintf("~$%.2f", usd)
}

// SearchOnly reports whether a run's cost is its paid searches' alone: its
// model has no known price, and it is not a priced run.
func SearchOnly(usd, search float64) bool {
	return search > 0 && usd-search < 0.5e-6 // sums of call costs drift
}

// FormatCosts is FormatCost of a run's total with the part paid searches and
// page reads cost: "~$0.21 (search ~$0.07)", "~$0.07 (search only)" with no
// price for the model, the total alone without paid searches. web's fmtCosts
// reads the same.
func FormatCosts(usd, search float64) string {
	total := FormatCost(usd)
	switch {
	case total == "" || search <= 0:
		return total
	case SearchOnly(usd, search):
		return total + " (search only)"
	}
	return total + " (search " + FormatCost(search) + ")"
}

// UnpricedCapNotice is said as the run's first event when its cost cap
// cannot stop it. Spending.CostNote has other wordings of that event, for a
// cap that counts only some of the calls.
const UnpricedCapNotice = agent.UnpricedCapNotice

// UnpricedCap is the Code of the info event a cost-cap notice is sent as:
// the live frame keeps it under the tree, where the limit lines stay, and
// not only among the activity rows, which start hidden.
const UnpricedCap = "unpriced-cap"

// startSpending starts the run's counters from what the steps before this
// one spent (handed), so a run split into steps has one allowance and one
// total, and says, as the run's first event, before any model call, when
// its cost cap cannot be enforced on every call.
func startSpending(a agent.Assistant, sink Sink, handed agent.StageStats) {
	if c, ok := a.(interface{ CarrySpending(agent.StageStats) }); ok {
		c.CarrySpending(handed)
	}
	s, ok := spendingOf(a)
	if !ok {
		return
	}
	if note := s.CostNote(); note != "" {
		sink.Emit(Event{Type: Info, Phase: planStageName, Code: UnpricedCap, Detail: note})
	}
	// The counters start from the carried totals now, not at the next
	// model call: the page resets them when a reviewed plan starts, and a
	// run the cap stops before another answer would never show them.
	sayTotals(a, sink.Emit)
}

// sayTotals emits a's tokens and cost so far as a token event, for a view
// that starts counting after calls were made; nothing before any.
func sayTotals(a agent.Assistant, emit func(Event)) {
	s, ok := spendingOf(a)
	if ok && (s.Tokens > 0 || s.CostUSD > 0) {
		emit(Event{Type: Token, Tokens: int(s.Tokens), CostUSD: s.CostUSD, SearchCostUSD: s.SearchUSD})
	}
}

// overBudget is the run's spending cap once reached, nil before it or for
// an assistant that has none.
func (d *Driver) overBudget() error {
	s, ok := spendingOf(d.Agent)
	if !ok {
		return nil
	}
	return s.Exceeded()
}

// The stages a run's spending cap is checked after, as traces name them.
const (
	researchStage  = "Research"
	followUpsStage = "Follow-ups"
)

// capReached is overBudget at the check after stage. An offline replay spends
// nothing, so it stops where the recorded run did, for the reason it had.
func (d *Driver) capReached(stage string) error {
	if p, ok := d.Agent.(interface{ RecordedStop() (after, reason string) }); ok {
		if after, reason := p.RecordedStop(); after == stage {
			return fmt.Errorf("%w%s", agent.ErrBudgetExceeded, strings.TrimPrefix(reason, agent.ErrBudgetExceeded.Error()))
		}
	}
	return d.overBudget()
}

// capped ends a run that reached its spending cap by the end of the stage
// after, before the phase named by next: what it gathered is delivered, marked incomplete, and a run
// that gathered nothing fails with the cap as its reason, its checkpoint
// kept for a resume. ok is false while the run is under its caps.
func (d *Driver) capped(ctx context.Context, plan *Plan, findings []agent.Finding, after, next string) (*agent.ResearchResult, bool, error) {
	err := d.capReached(after)
	if err == nil {
		return nil, false, nil
	}
	if r, ok := d.Agent.(interface{ SetStopped(after, reason string) }); ok {
		r.SetStopped(after, err.Error())
	}
	if len(findings) == 0 {
		return nil, true, err
	}
	res, perr := d.partial(ctx, plan, findings, nil, nil, nil, "stopped before "+next, err)
	return res, true, perr
}

// halted ends a run where it stands, before the phase named by next: a
// cancelled one with its context's error, one at its spending cap as
// capped does. stop is false for a run that goes on.
func (d *Driver) halted(ctx context.Context, plan *Plan, findings []agent.Finding, after, next string) (*agent.ResearchResult, bool, error) {
	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	return d.capped(ctx, plan, findings, after, next)
}

// afterResearch ends a run whose research leaves nothing to go on: halted
// (a cap reached while searching would have every later call refused, each
// saying so), every search refused (three model calls would only write a
// report about nothing), or too little evidence.
func (d *Driver) afterResearch(ctx context.Context, plan *Plan, findings []agent.Finding) (*agent.ResearchResult, bool, error) {
	if res, stop, err := d.halted(ctx, plan, findings, researchStage, nextPhase(plan)); stop {
		return res, true, err
	}
	if err := d.searchFailure(findings); err != nil {
		return nil, true, err
	}
	if err := d.thinEvidence(findings); err != nil {
		return nil, true, err
	}
	return nil, false, nil
}

// nextPhase names the phase after the research for a run stopped before
// it: an instant run's answer, the others' analysis.
func nextPhase(plan *Plan) string {
	if plan.Instant {
		return "the answer"
	}
	return "the analysis"
}

// costSuffix is the cost beside a token count, " · ~$0.14", or nothing when
// the price is unknown.
func costSuffix(usd, search float64) string {
	if c := FormatCosts(usd, search); c != "" {
		return " · " + c
	}
	return ""
}

// FormatCap is a dollar cap as both surfaces print it: "$0.50", and every
// digit typed when there are more, "$0.125". The page's fmtCap reads the same.
func FormatCap(usd float64) string {
	s := strconv.FormatFloat(usd, 'f', 2, 64)
	if n, _ := strconv.ParseFloat(s, 64); n != usd {
		s = strconv.FormatFloat(usd, 'f', -1, 64)
	}
	return "$" + s
}

// capLabels name the caps the next run takes, for the start screen's
// settings rows; none without any.
func capLabels(t Theme, s agent.Setup) []string {
	var out []string
	if s.MaxTokens > 0 {
		out = append(out, fmt.Sprintf("  %s %d ", t.dim("max tokens"), s.MaxTokens))
	}
	if s.MaxCostUSD > 0 {
		out = append(out, fmt.Sprintf("  %s %s ", t.dim("max cost"), FormatCap(s.MaxCostUSD)))
	}
	return out
}

// costNoteRows warn under the start screen's model chip that the cost cap
// cannot stop this model, before the reader starts a run on it.
func (r *Renderer) costNoteRows() []string {
	if r.setup.CostNote == "" {
		return nil
	}
	return r.costRows(r.setup.CostNote)
}

// costRows is note in yellow, wrapped: cut at the screen's edge, it would
// lose which calls the cap does not count.
func (r *Renderer) costRows(note string) []string {
	var out []string
	for _, l := range wrapWords("! "+note, max(r.width-4, 1)) {
		out = append(out, "  "+r.T.yellow(l))
	}
	return out
}
