package cli

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
)

var priced = []catalog.Provider{
	{ID: "router", Transport: catalog.TransportOpenAI, BaseURL: "https://router.example/v1", Models: []catalog.Model{{ID: "m", CostIn: 1, CostOut: 4}}},
	{ID: catalog.AnthropicID, Transport: catalog.TransportClaude, BaseURL: catalog.AnthropicBaseURL, Models: []catalog.Model{{ID: "c", CostIn: 5, CostOut: 25}}},
}

// A run is priced at its endpoint's catalog price; one the catalog does not
// know has none.
func TestPricingByProvider(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  agent.Config
		want agent.Pricing
	}{
		{"openai-compatible", agent.Config{OpenAIBaseURL: "https://router.example/v1", OpenAIModel: "m"}, agent.Pricing{InPer1M: 1, OutPer1M: 4}},
		{"local endpoint", agent.Config{OpenAIBaseURL: "http://localhost:1234/v1", OpenAIModel: "m"}, agent.Pricing{}},
		{"claude api", agent.Config{Provider: "claude", ClaudeAPIOnly: true, AnthropicBaseURL: catalog.AnthropicBaseURL, ClaudeModel: "c"}, agent.Pricing{InPer1M: 5, OutPer1M: 25}},
		// The agent leaves the subscription's own calls unpriced and prices
		// those that fall back to the API key at this.
		{"claude subscription", agent.Config{Provider: "claude", AnthropicBaseURL: catalog.AnthropicBaseURL, ClaudeModel: "c"}, agent.Pricing{InPer1M: 5, OutPer1M: 25}},
	} {
		if got := pricing(tc.cfg, priced); got != tc.want {
			t.Errorf("%s: pricing = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func budgetCmd(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	addBudgetFlags(cmd)
	if err := cmd.Flags().Parse(args); err != nil {
		t.Fatal(err)
	}
	return cmd
}

// A flag caps one run over the configured value; a flag left out, or 0,
// keeps the configured one.
func TestRunBudgetFlagsOverTheConfig(t *testing.T) {
	d := Deps{Config: config.Config{}}
	d.Config.Budget = agent.Budget{MaxTokens: 100000, MaxCostUSD: 2}
	for _, tc := range []struct {
		args []string
		want agent.Budget
	}{
		{nil, agent.Budget{MaxTokens: 100000, MaxCostUSD: 2}},
		{[]string{"--max-tokens", "5000"}, agent.Budget{MaxTokens: 5000, MaxCostUSD: 2}},
		{[]string{"--max-cost-usd", "0.5"}, agent.Budget{MaxTokens: 100000, MaxCostUSD: 0.5}},
		{[]string{"--max-tokens", "0"}, agent.Budget{MaxTokens: 100000, MaxCostUSD: 2}},
	} {
		got, err := runBudget(budgetCmd(t, tc.args...), d)
		if err != nil || got != tc.want {
			t.Errorf("%v: budget = %+v, %v; want %+v", tc.args, got, err, tc.want)
		}
	}
	for _, args := range [][]string{{"--max-tokens", "-1"}, {"--max-cost-usd", "-1"}} {
		if _, err := runBudget(budgetCmd(t, args...), d); err == nil {
			t.Errorf("%v: a negative cap was taken", args)
		}
	}
}

// warnCmd is a research command as the root registers its flags, with its
// stderr in a buffer.
func warnCmd(t *testing.T, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	cmd := &cobra.Command{}
	for _, b := range []string{"jsonl", "silent", "plan-only", "clarify-only"} {
		cmd.Flags().Bool(b, false, "")
	}
	if err := cmd.Flags().Parse(args); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	return cmd, &stderr
}

// A dollar cap that cannot stop the run is said on stderr before the run's
// first model call, whether or not the run draws its live frame: an
// interactive -p run's frame, and an interactive --plan-only or
// --clarify-only run that draws nothing of the run, leave the line on the
// terminal. --jsonl has it as an event instead, and a bare drsh's start
// screen beside the model.
func TestUnpricedCapWarnedBeforeTheRun(t *testing.T) {
	unpriced, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m",
		Budget: agent.Budget{MaxCostUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	priced, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m",
		Budget: agent.Budget{MaxCostUSD: 1}, Pricing: agent.Pricing{InPer1M: 1, OutPer1M: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		args   []string
		a      agent.Assistant
		screen bool
		want   bool
	}{
		{"-p", nil, unpriced, false, true},
		{"--plan-only", []string{"--plan-only"}, unpriced, false, true},
		{"--clarify-only", []string{"--clarify-only"}, unpriced, false, true},
		{"--silent", []string{"--silent"}, unpriced, false, true},
		{"--jsonl", []string{"--jsonl"}, unpriced, false, false},
		{"start screen", nil, unpriced, true, false},
		{"priced", nil, priced, false, false},
	} {
		cmd, stderr := warnCmd(t, tc.args...)
		if tc.screen {
			markStartScreen(cmd)
		}
		warnUnpricedCap(cmd, tc.a)
		if got := strings.Contains(stderr.String(), agent.UnpricedCapNotice); got != tc.want {
			t.Errorf("%s: warned = %v, want %v (%q)", tc.name, got, tc.want, stderr.String())
		}
	}
}

// unpricedCap is a stub whose dollar cap cannot be enforced; it records
// whether the warning was already on stderr when the planner was called.
type unpricedCap struct {
	stub
	stderr      *bytes.Buffer
	warnedFirst *bool
}

func (u unpricedCap) Spending() agent.Spending {
	return agent.Spending{Budget: agent.Budget{MaxCostUSD: 1}}
}

func (u unpricedCap) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	*u.warnedFirst = strings.Contains(u.stderr.String(), agent.UnpricedCapNotice)
	return u.stub.Plan(ctx, q, b, r)
}

// Through the command: a --plan-only run says the cap cannot stop it on
// stderr before its first model call, the planner's.
func TestPlanOnlyWarnsBeforeThePlanner(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	var warnedFirst bool
	a := unpricedCap{stderr: &stderr, warnedFirst: &warnedFirst}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--plan-only", "--clarify", "off", "--reports", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !warnedFirst {
		t.Errorf("the planner ran before the warning; stderr:\n%s", stderr.String())
	}
}

// A bare drsh's session takes the caps its runs will have: the start
// screen's cost note follows --max-cost-usd over the config, and a plain
// prompt on a dumb terminal, which draws no screen to say it on, leaves the
// warning to stderr.
func TestSessionSaysTheRunsCostCap(t *testing.T) {
	unpriced := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m"}}}
	drawn := budgetCmd(t, "--max-cost-usd", "1")
	s := startSession(drawn, unpriced, false)
	if got := s.d.Config.Describe().CostNote; got != agent.UnpricedCapNotice {
		t.Errorf("start screen's cost note = %q, want the notice from the flag's cap", got)
	}
	if drawn.Annotations[startScreenRuns] == "" {
		t.Error("runs from the drawn start screen would warn on stderr under it")
	}
	plain := budgetCmd(t, "--max-cost-usd", "1")
	var stderr bytes.Buffer
	plain.SetErr(&stderr)
	startSession(plain, unpriced, true)
	warnUnpricedCap(plain, unpricedCap{stderr: &stderr, warnedFirst: new(bool)})
	if !strings.Contains(stderr.String(), agent.UnpricedCapNotice) {
		t.Errorf("a plain prompt's run did not warn: %q", stderr.String())
	}
}

// A run on OpenCode Go's plan, which the catalog lists with per-token
// prices, has no fixed price, and the dollar cap relies on reported charges.
func TestSubscriptionPlanCapIsUnenforced(t *testing.T) {
	var goBase string
	for _, p := range catalog.Embedded() {
		if p.ID == "opencode-go" {
			goBase = p.BaseURL
		}
	}
	if goBase == "" {
		t.Fatal("the bundled catalog has no OpenCode Go entry")
	}
	cfg := agent.Config{OpenAIBaseURL: goBase, OpenAIModel: "deepseek-v4-pro", Budget: agent.Budget{MaxCostUSD: 1}}
	if cfg.Pricing = pricing(cfg, catalog.Embedded()); cfg.Pricing.Known() {
		t.Errorf("OpenCode Go priced at %+v", cfg.Pricing)
	}
	if got := cfg.Describe().CostNote; got != agent.OpenCodeCapNotice {
		t.Errorf("cost note = %q, want the Go balance-cap notice", got)
	}
}

// MiniMax takes its M Plan's keys and pay-as-you-go keys at one endpoint:
// a plan key (sk-cp-…, as MiniMax's setup docs give it) leaves the run
// unpriced, and a dollar cap on it is said not to hold; any other key is
// priced at the catalog's rates.
func TestMiniMaxPlanKeyIsUnpriced(t *testing.T) {
	ps := catalog.Embedded()
	for _, id := range []string{"minimax", "minimax-china"} {
		p, ok := catalog.Find(ps, id)
		if !ok || len(p.Models) == 0 {
			t.Fatalf("the bundled catalog has no %s entry", id)
		}
		base := agent.Config{Provider: "claude", ClaudeAPIOnly: true, AnthropicBaseURL: p.BaseURL, ClaudeModel: p.Models[0].ID,
			Budget: agent.Budget{MaxCostUSD: 1}}
		plan, metered := base, base
		plan.AnthropicAPIKey, metered.AnthropicAPIKey = "sk-cp-example", "sk-api-example"
		if got := pricing(metered, ps); !got.Known() {
			t.Errorf("%s pay-as-you-go key: no price", id)
		}
		if plan.Pricing = pricing(plan, ps); plan.Pricing.Known() {
			t.Errorf("%s M Plan key priced at %+v", id, plan.Pricing)
		}
		if got := plan.Describe().CostNote; got != agent.UnpricedCapNotice {
			t.Errorf("%s M Plan key: cost note = %q, want the unpriced-cap notice", id, got)
		}
	}
	// The prefix marks a plan key only where the plan is: elsewhere it is
	// just a key.
	other := agent.Config{OpenAIBaseURL: "https://router.example/v1", OpenAIModel: "m", OpenAIAPIKey: "sk-cp-example"}
	if got := pricing(other, priced); !got.Known() {
		t.Error("an sk-cp- key on another provider lost its price")
	}
}
