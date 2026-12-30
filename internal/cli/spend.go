package cli

import (
	"fmt"
	"math"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// pricing is the configured model's price from the provider catalog, zero
// when it is unknown: a custom or local endpoint, a model the catalog does
// not list. A run with no price shows no cost and cannot be held to
// max_cost_usd. Provider claude gets the API's price even on the
// subscription: the agent leaves the calls the plan pays for unpriced and
// prices those that fall back to the API key. A plan's key on an endpoint
// that takes pay-as-you-go keys too (MiniMax's M Plan) leaves the run
// unpriced.
func pricing(c agent.Config, ps []catalog.Provider) agent.Pricing {
	base, model, key := c.OpenAIBaseURL, c.OpenAIModel, c.OpenAIAPIKey
	if c.Provider == catalog.TransportClaude {
		base, model, key = c.AnthropicBaseURL, c.ClaudeModel, c.AnthropicAPIKey
	}
	if catalog.PlanKey(ps, base, key) {
		return agent.Pricing{}
	}
	in, out, ok := catalog.Price(ps, base, model)
	if !ok {
		return agent.Pricing{}
	}
	return agent.Pricing{InPer1M: in, OutPer1M: out}
}

// addBudgetFlags adds the flags that cap one run's spending over the
// configured max_tokens and max_cost_usd.
func addBudgetFlags(cmd *cobra.Command) {
	cmd.Flags().Int64("max-tokens", 0, "stop the run's model calls once it has used this many tokens, and deliver what it gathered (0 = max_tokens from the config)")
	cmd.Flags().Float64("max-cost-usd", 0, "stop the run's model calls once its estimated cost reaches this many US dollars, and deliver what it gathered (0 = max_cost_usd from the config)")
}

// addServeBudgetFlags adds the same flags to drsh serve, where they cap every
// run launched from the page.
func addServeBudgetFlags(cmd *cobra.Command) {
	cmd.Flags().Int64("max-tokens", 0, "cap each run launched from the page at this many tokens, unless the page sets its own cap (0 = max_tokens from the config)")
	cmd.Flags().Float64("max-cost-usd", 0, "cap each run launched from the page at this estimated cost in US dollars, unless the page sets its own cap (0 = max_cost_usd from the config)")
}

// serveBudget is load with serve's cap flags over the configured caps: what
// the page shows, its review's image check and its runs all read them there.
func serveBudget(cmd *cobra.Command, load func() (Deps, error)) func() (Deps, error) {
	return func() (Deps, error) {
		d, err := load()
		return withRunBudget(cmd, d), err
	}
}

// pageBudget is load with the caps typed on the page over what it loads.
func pageBudget(load func() (Deps, error), c web.Caps) func() (Deps, error) {
	if load == nil {
		return nil
	}
	return func() (Deps, error) {
		d, err := load()
		if c.MaxTokens > 0 {
			d.Config.Budget.MaxTokens = c.MaxTokens
		}
		if c.MaxCostUSD > 0 {
			d.Config.Budget.MaxCostUSD = c.MaxCostUSD
		}
		return d, err
	}
}

// webCapArgs are the flags for the caps typed on the page. One left empty
// gives none, and the run keeps serve's flag or the configured cap.
func webCapArgs(c web.Caps) []string {
	var args []string
	if c.MaxTokens > 0 {
		args = append(args, "--max-tokens="+strconv.FormatInt(c.MaxTokens, 10))
	}
	if c.MaxCostUSD > 0 {
		args = append(args, "--max-cost-usd="+strconv.FormatFloat(c.MaxCostUSD, 'f', -1, 64))
	}
	return args
}

// runBudget is the run's caps: each flag given over the configured one.
func runBudget(cmd *cobra.Command, d Deps) (agent.Budget, error) {
	b := d.Config.Budget
	if n, _ := cmd.Flags().GetInt64("max-tokens"); cmd.Flags().Changed("max-tokens") {
		if n < 0 {
			return b, fmt.Errorf("--max-tokens %d: want 0 or more", n)
		}
		if n > 0 {
			b.MaxTokens = n
		}
	}
	if c, _ := cmd.Flags().GetFloat64("max-cost-usd"); cmd.Flags().Changed("max-cost-usd") {
		if c < 0 || math.IsNaN(c) || math.IsInf(c, 0) {
			return b, fmt.Errorf("--max-cost-usd %g: want 0 or more", c)
		}
		if c > 0 {
			b.MaxCostUSD = c
		}
	}
	return b, nil
}

// withRunBudget is d with the caps its runs will have, for what is said
// before them (the start screen's cost note). A bad flag is left to the
// run, which refuses it.
func withRunBudget(cmd *cobra.Command, d Deps) Deps {
	if b, err := runBudget(cmd, d); err == nil {
		d.Config.Budget = b
	}
	return d
}

// checkBudget refuses a cap flag the run cannot take, before any call.
func checkBudget(cmd *cobra.Command, d Deps) error {
	_, err := runBudget(cmd, d)
	return err
}

// applyBudget puts the run's caps on the assistant before the run starts.
func applyBudget(a agent.Assistant, b agent.Budget) {
	if s, ok := a.(interface{ SetBudget(agent.Budget) }); ok {
		s.SetBudget(b)
	}
}

// startScreenRuns marks a command whose runs start from a bare drsh's drawn
// start screen (interactive), which already says beside the model what
// warnUnpricedCap would.
const startScreenRuns = "drsh/start-screen"

// markStartScreen records that cmd's runs start from the start screen.
func markStartScreen(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[startScreenRuns] = "true"
}

// warnUnpricedCap says on stderr, before the run's first call, that its
// cost cap cannot stop it, or leaves a backup's calls out. Drawn or not: the brief and the live frame take
// the alternate screen after it, and the line is on the terminal under
// them, and after them, where an interactive --plan-only or --clarify-only
// run, which draws nothing of the run, leaves it too. --jsonl has it as the
// run's first event instead. A run from a bare drsh's start screen has it
// beside the model there, and a line written under that screen, which it
// holds or draws in place, would tear it.
func warnUnpricedCap(cmd *cobra.Command, a agent.Assistant) {
	jsonl, _ := cmd.Flags().GetBool("jsonl")
	if jsonl || cmd.Annotations[startScreenRuns] != "" {
		return
	}
	if s, ok := a.(interface{ Spending() agent.Spending }); ok {
		if note := s.Spending().CostNote(); note != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+note)
		}
	}
}
