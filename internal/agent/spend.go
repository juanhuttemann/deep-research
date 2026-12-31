package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/microsoft/agent-framework-go/agent"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Pricing is what the configured model costs, in US dollars per million
// tokens, as model_pricing gives it or the provider catalog lists it. The CLI
// resolves it: the agent
// does not know the catalog, only the price. The zero value is a price
// nobody knows (a subscription, a custom endpoint, a model the catalog does
// not list or lists at 0, which is free and unknown alike there). OpenCode
// Go reports the charges to its balance in each answer instead, and a
// harness may report each call's cost (Config.HarnessCosts).
type Pricing struct {
	InPer1M  float64
	OutPer1M float64
	// CachedPer1M is the price of cached input, when CachedKnown.
	CachedPer1M float64
	CachedKnown bool
}

// Known reports whether the price is known.
func (p Pricing) Known() bool { return p.InPer1M > 0 || p.OutPer1M > 0 }

// cost is what in input tokens, cached of them read from the provider's
// cache, and out output tokens cost at p. The catalog has no price for cached
// input, so without one in model_pricing it is priced as input: the figure is
// an estimate that errs high.
func (p Pricing) cost(in, cached, out int64) float64 {
	usd := float64(in)*p.InPer1M/1e6 + float64(out)*p.OutPer1M/1e6
	if p.CachedKnown {
		usd += float64(min(max(cached, 0), in)) * (p.CachedPer1M - p.InPer1M) / 1e6
	}
	return usd
}

// Budget caps what one research run spends (max_tokens, max_cost_usd);
// zero is no cap. A provider reports usage when a call ends, so the cap is
// checked before each attempt: the call that crosses it finishes, and no
// call starts after it.
type Budget struct {
	MaxTokens  int64
	MaxCostUSD float64
}

// ErrBudgetExceeded marks a call refused because the run reached its
// Budget. The Driver delivers what the run gathered before it.
var ErrBudgetExceeded = errors.New("spending cap reached")

// Spending is what a run has spent so far and the cap it runs under.
type Spending struct {
	Tokens int64
	// CostUSD is the cost of the run's priced calls and paid searches, those
	// of the steps before it included; 0 when none was priced.
	CostUSD float64
	// SearchUSD is the part of CostUSD that paid searches and page reads
	// cost, and SearchPriced whether the run can make one that is priced.
	SearchUSD    float64
	SearchPriced bool
	// Priced is whether the main model's next call is priced, and so whether
	// a dollar cap can stop the run from here: a plan carried from a paid API
	// into a run on a local model brings its cost, not a price for what
	// follows.
	Priced bool
	// UnpricedBackups names the model_fallback providers whose calls have no
	// known price, joined by ", ": a dollar cap does not count those calls.
	UnpricedBackups string
	// UnpricedPhases names the same of the models.<phase> models, and
	// PricedPhases is whether some of those have a price.
	UnpricedPhases string
	PricedPhases   bool
	// ReportedCost means calls can be priced from their returned billing
	// fields, even though there is no fixed per-token price for the run.
	ReportedCost bool
	Budget       Budget
}

// Exceeded is ErrBudgetExceeded, saying which cap, once s has reached
// either; nil before. A cost cap on an unpriced model is reached only by
// what was priced before it (a carried plan's cost).
func (s Spending) Exceeded() error {
	if b := s.Budget.MaxTokens; b > 0 && s.Tokens >= b {
		return fmt.Errorf("%w: %d tokens used, max_tokens is %d", ErrBudgetExceeded, s.Tokens, b)
	}
	if b := s.Budget.MaxCostUSD; b > 0 && micros(s.CostUSD) >= micros(b) {
		return fmt.Errorf("%w: about $%.2f spent, max_cost_usd is $%.2f", ErrBudgetExceeded, s.CostUSD, b)
	}
	return nil
}

// micros is usd in millionths of a dollar, where the cap is compared: a
// sum of call costs drifts below the cap it equals ($0.01 ten times is
// 0.09999999999999999), and that call would have been let through.
func micros(usd float64) int64 { return int64(math.Round(usd * 1e6)) }

// UnpricedCapNotice says that a cost cap cannot stop the run: a cap that is
// silently not enforced is the one that costs the reader. Both the run's
// first event and the setup beside the model (Setup.CostNote) say it.
const UnpricedCapNotice = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run"

// searchOnlyNotice is UnpricedCapNotice for a run whose searches or page
// reads are priced: they alone can take it to the cap.
const searchOnlyNotice = "this model's price is unknown: max_cost_usd counts only paid searches and page reads, and only max_tokens counts the model's calls"

// unpricedBackupNotice says what a cost cap leaves out when the main model
// has a price and the backups named do not: the cap still stops the run on
// the main model's calls, so UnpricedCapNotice would be false of it.
func unpricedBackupNotice(backups string) string {
	return "max_cost_usd counts the main model's calls, but not those a backup with no known price answers (" +
		backups + "): max_tokens counts both"
}

// unpricedPhaseNotice is unpricedBackupNotice with phase models among what
// the cap leaves out.
func unpricedPhaseNotice(phases, backups string) string {
	what := "a phase model with no known price answers (" + phases + ")"
	if backups != "" {
		what = "a phase model (" + phases + ") or a backup (" + backups + ") with no known price answers"
	}
	return "max_cost_usd counts the main model's calls, but not those " + what + ": max_tokens counts them all"
}

// unpricedMainNotice is for a main model with no known price beside phase
// models that have one: the cap can stop the run, on their calls alone.
func unpricedMainNotice(phases string, search bool) string {
	s := "max_cost_usd counts only the phase models' calls: the main model's price is unknown"
	if search {
		s = "max_cost_usd counts only the phase models' calls and paid searches and page reads: the main model's price is unknown"
	}
	if phases != "" {
		s += ", as is that of the phase models on " + phases
	}
	return s + "; max_tokens counts them all"
}

// OpenCodeCapNotice describes a cap whose accounting depends on the
// provider returning the billing fields on each balance-billed call.
const OpenCodeCapNotice = "max_cost_usd counts OpenCode Go's reported balance charges. Calls without billing fields have unknown cost"

// costNote is the spending warning as the configuration tells it before
// any call, including transports whose pricing depends on the answer.
func (c Config) costNote() string {
	reported := c.Provider != "claude" && openCodeGo(c.OpenAIBaseURL)
	subscription := c.Provider == "claude" && useClaudeCode(c)
	priced := c.harnessCosts() || c.Pricing.Known() && !subscription && !reported
	var backups []modelTarget
	if c.Provider != "claude" {
		for _, fb := range c.ModelFallbacks {
			backups = append(backups, modelTarget{provider: fb.Provider, baseURL: fb.BaseURL, pricing: fb.Pricing})
			if openCodeGo(fb.BaseURL) {
				reported, priced = true, false
			}
		}
	}
	phases := phaseSpendOf(c.PhaseModels)
	if phases.reported {
		reported, priced = true, false
	}
	return (Spending{Budget: c.Budget, Priced: priced, ReportedCost: reported, UnpricedBackups: unpricedBackups(backups),
		UnpricedPhases: phases.unpriced, PricedPhases: phases.priced, SearchPriced: c.paysForSearch()}).CostNote()
}

// paysForSearch reports whether a run can make a search or a page read that
// search_pricing prices.
func (c Config) paysForSearch() bool {
	return tools.Pays(c.SearchOptions(), c.SearchEnabled(), c.SearchPricing)
}

// Unenforced reports a cost cap set for a main model with no fixed price.
// The cap can still stop the run on carried costs or reported charges.
func (s Spending) Unenforced() bool { return s.Budget.MaxCostUSD > 0 && !s.Priced }

// CostNote describes the limits of the dollar cap before a run starts.
func (s Spending) CostNote() string {
	switch {
	case s.Unenforced() && s.ReportedCost:
		return OpenCodeCapNotice + s.uncountedPhases()
	case s.Unenforced() && s.PricedPhases:
		return unpricedMainNotice(s.UnpricedPhases, s.SearchPriced)
	case s.Unenforced() && s.SearchPriced:
		return searchOnlyNotice + s.uncountedPhases()
	case s.Unenforced():
		return UnpricedCapNotice + s.uncountedPhases()
	case s.Budget.MaxCostUSD > 0 && s.UnpricedPhases != "":
		return unpricedPhaseNotice(s.UnpricedPhases, s.UnpricedBackups)
	case s.Budget.MaxCostUSD > 0 && s.UnpricedBackups != "":
		return unpricedBackupNotice(s.UnpricedBackups)
	}
	return ""
}

// uncountedPhases ends a notice about the main model or OpenCode Go with the
// phase models whose calls the cap does not count either, "" for none.
func (s Spending) uncountedPhases() string {
	if s.UnpricedPhases == "" {
		return ""
	}
	return "; nor does it count the calls of phase models with no known price (" + s.UnpricedPhases + ")"
}

// Spending is what the run has spent so far. Like SetUsage it is not part
// of Assistant: a view that cannot ask shows no cost.
func (a *impl) Spending() Spending {
	a.costMu.Lock()
	defer a.costMu.Unlock()
	var backups string
	reportedFB := a.phaseSpend.reported
	if a.modelChain != nil {
		backups = a.modelChain.unpriced
		reportedFB = reportedFB || a.modelChain.hasReportedFallback()
	}
	priced := (a.harnessCosts || a.pricingNow().Known()) && !reportedFB
	return Spending{Tokens: a.tokens.Load(), CostUSD: a.cost + a.searchCost, SearchUSD: a.searchCost, Budget: a.budget,
		Priced: priced, ReportedCost: a.reportedCost || reportedFB, UnpricedBackups: backups,
		UnpricedPhases: a.phaseSpend.unpriced, PricedPhases: a.phaseSpend.priced,
		SearchPriced: a.paysForSearch}
}

// pricingNow is the price of the transport the next call goes to: none on
// the Claude Code subscription, whose plan pays for it, until its usage
// limit moves the calls to the API key, which the catalog prices.
func (a *impl) pricingNow() Pricing {
	if a.reportedCost || a.subscription != nil && !a.subscription.limited.Load() {
		return Pricing{}
	}
	return a.pricing
}

// pricingFor is the price of an attempt by the transport that served it:
// on a run through the Claude Code subscription, only an attempt the API
// key answered (viaAPI, set by claudeCode.run) is priced.
func (a *impl) pricingFor(viaAPI bool) Pricing {
	if a.subscription != nil && !viaAPI {
		return Pricing{}
	}
	return a.pricing
}

// harnessCost is what a harness says an answer cost: usage.cost, in US
// dollars. The harness knows its provider's cached and tiered rates, and
// the billed amount where the provider gives one. 0 is a free call, or one
// it could not price.
func harnessCost(raw any) float64 {
	var total float64
	for _, u := range rawUsages(raw) {
		var usage struct {
			Cost float64 `json:"cost"`
		}
		if json.Unmarshal([]byte(u), &usage) == nil {
			total += usage.Cost
		}
	}
	return total
}

// price adds usd, an attempt's cost, to the run's, and returns it; zero
// adds nothing.
func (a *impl) price(usd float64) float64 {
	if usd <= 0 {
		return 0
	}
	a.costMu.Lock()
	defer a.costMu.Unlock()
	a.cost += usd
	return usd
}

// CarrySpending starts the run's counters from what the steps before this
// process spent (a clarify or plan step handing on its plan or answers),
// so a run split into steps, as serve runs it, has one allowance and one
// total. The cost is the one those steps recorded, at the transport that
// served each of their calls, never their tokens priced again at this
// step's: a plan made on the API key and a run on the subscription would
// have lost what the plan cost. It is called before the run's first call.
func (a *impl) CarrySpending(s StageStats) {
	a.tokens.Add(s.InputTokens + s.OutputTokens)
	search := min(max(s.SearchCostUSD, 0), max(s.CostUSD, 0))
	a.price(s.CostUSD - search)
	a.costMu.Lock()
	defer a.costMu.Unlock()
	a.searchCost += search
}

// paidRate is what search_pricing charges for c, 0 for what it does not count.
func (a *impl) paidRate(c tools.PaidCall) float64 {
	r := a.searchPricing[c.Service]
	if c.Page {
		return r.Page
	}
	return r.Search
}

// AdmitPaid refuses a paid request once the run is at max_cost_usd
// (tools.PaidMeter). As with a model call, the one that crosses the cap is
// sent. max_tokens does not hold it back: a search uses no tokens.
func (a *impl) AdmitPaid(c tools.PaidCall) error {
	if a.budget.MaxCostUSD <= 0 || a.paidRate(c) <= 0 {
		return nil
	}
	s := a.Spending()
	s.Budget.MaxTokens = 0
	return s.Exceeded()
}

// PaidDone counts an answered paid request in the run's cost and its stage's
// (tools.PaidMeter).
func (a *impl) PaidDone(ctx context.Context, c tools.PaidCall) {
	usd := a.paidRate(c)
	if usd <= 0 {
		return
	}
	stageOf(ctx).paid(c, usd)
	// As in addUsage: the totals go out in the order they were reached.
	a.usageMu.Lock()
	defer a.usageMu.Unlock()
	a.costMu.Lock()
	a.searchCost += usd
	a.costMu.Unlock()
	if a.usagef != nil {
		a.usagef(int(a.tokens.Load()))
	}
}

// viaAPIKey carries the marker an attempt's transport sets when the API key
// answers it (withTransport).
type viaAPIKey struct{}

// withTransport is ctx with a fresh marker for one attempt, which
// claudeCode.run sets when it sends the attempt to the API key.
func withTransport(ctx context.Context) (context.Context, *atomic.Bool) {
	via := &atomic.Bool{}
	return context.WithValue(ctx, viaAPIKey{}, via), via
}

// markAPI records that ctx's attempt went to the API key.
func markAPI(ctx context.Context) {
	if via, ok := ctx.Value(viaAPIKey{}).(*atomic.Bool); ok {
		via.Store(true)
	}
}

// SetBudget replaces the run's caps: a run's --max-tokens and
// --max-cost-usd over the configured ones. It is called before the run
// starts.
func (a *impl) SetBudget(b Budget) { a.budget = b }

// overBudget is the error that refuses the next attempt, nil while the run
// is under its caps.
func (a *impl) overBudget() error {
	if a.budget == (Budget{}) {
		return nil
	}
	return a.Spending().Exceeded()
}

// overBudgetWith is overBudget in the middle of an attempt, with what it has
// used so far, resp, which is counted only when the attempt ends.
func (a *impl) overBudgetWith(ctx context.Context, resp *agent.Response) error {
	via, _ := ctx.Value(viaAPIKey{}).(*atomic.Bool)
	tokens, usd := a.usageOf(ctx, resp, via != nil && via.Load())
	s := a.Spending()
	s.Tokens += tokens
	s.CostUSD += max(usd, 0)
	return s.Exceeded()
}
