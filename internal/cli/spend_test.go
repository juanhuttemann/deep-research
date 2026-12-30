package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/web"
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
	for _, args := range [][]string{{"--max-tokens", "-1"}, {"--max-cost-usd", "-1"}, {"--max-cost-usd", "nan"}, {"--max-cost-usd", "inf"}} {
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
	const backupNote = "a backup with no known price answers (ollama)"
	backed, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m",
		Budget: agent.Budget{MaxCostUSD: 1}, Pricing: agent.Pricing{InPer1M: 1, OutPer1M: 1},
		ModelFallbacks: []agent.ModelFallback{{Provider: "ollama", BaseURL: "http://127.0.0.1:2/v1", APIKey: "k", Model: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	cmd, stderr := warnCmd(t)
	warnUnpricedCap(cmd, backed)
	if got := stderr.String(); !strings.Contains(got, backupNote) || strings.Contains(got, agent.UnpricedCapNotice) {
		t.Errorf("an unpriced backup's warning on stderr = %q", got)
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

// /max-tokens and /max-cost-usd cap the session's later runs over the flag
// drsh was started with and the config; clear drops both of those chosen and
// goes back to the config's, and an amount no run takes changes nothing.
func TestSessionCapCommands(t *testing.T) {
	d := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m",
		Budget: agent.Budget{MaxTokens: 100000}}}}
	s := startSession(budgetCmd(t, "--max-tokens", "5000"), d, false)
	for _, tc := range []struct {
		line, say string
		want      agent.Budget
	}{
		{"/max-tokens", "max tokens: 5000 a run; /max-tokens clear goes back to the configured 100000", agent.Budget{MaxTokens: 5000}},
		{"/max-tokens 40000", "max tokens: 40000 a run", agent.Budget{MaxTokens: 40000}},
		{"/max-cost-usd", "max cost: no cap; /max-cost-usd 0.50 sets one", agent.Budget{MaxTokens: 40000}},
		{"/max-cost-usd $0.50", "max cost: $0.50 a run; /max-cost-usd clear removes it", agent.Budget{MaxTokens: 40000, MaxCostUSD: 0.5}},
		{"/max-cost-usd 0.25", "max cost: $0.25 a run", agent.Budget{MaxTokens: 40000, MaxCostUSD: 0.25}},
		{"/max-cost-usd -1", "error: /max-cost-usd", agent.Budget{MaxTokens: 40000, MaxCostUSD: 0.25}},
		{"/max-cost-usd inf", "error: /max-cost-usd", agent.Budget{MaxTokens: 40000, MaxCostUSD: 0.25}},
		{"/max-tokens 1.5", "error: /max-tokens", agent.Budget{MaxTokens: 40000, MaxCostUSD: 0.25}},
		{"/max-tokens CLEAR", "max tokens: 100000 a run, as configured", agent.Budget{MaxTokens: 100000, MaxCostUSD: 0.25}},
		{"/max-cost-usd off", "max cost: no cap", agent.Budget{MaxTokens: 100000}},
	} {
		s.note = ""
		if !s.typedCommand(tc.line) || !strings.Contains(s.note, tc.say) {
			t.Errorf("%s said %q, want %q", tc.line, s.note, tc.say)
		}
		// What the start screen shows, and what the run will take.
		run, err := runBudget(s.cmd, s.d)
		if shown := s.d.Config.Describe(); err != nil || run != tc.want || shown.MaxTokens != tc.want.MaxTokens || shown.MaxCostUSD != tc.want.MaxCostUSD {
			t.Errorf("%s: the run takes %+v (%v), the screen shows %d and %g; want %+v", tc.line, run, err, shown.MaxTokens, shown.MaxCostUSD, tc.want)
		}
		if note := s.d.Config.Describe().CostNote; (note != "") != (tc.want.MaxCostUSD > 0) {
			t.Errorf("%s: cost note %q", tc.line, note)
		}
	}
	if s.typedCommand("/max-tokensx 5") {
		t.Error("/max-tokensx was taken for /max-tokens")
	}
}

// /resume runs a checkpoint, which has no caps of its own, under the
// session's, and leaves them on for the next run.
func TestSessionResumeKeepsTheCaps(t *testing.T) {
	dir := t.TempDir()
	raw, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick",
		Plan: []agent.SubTopic{{ID: "1", Name: "a", Query: "qa"}},
		Searches: []replay.Search{{Query: "qa", Result: &agent.ResearchDetail{
			Findings: []agent.Finding{{URL: "https://example.com", Title: "t", Content: "c", Status: "ok"}}}}}})
	partial := filepath.Join(dir, "run.abc.partial.json")
	if err := os.WriteFile(partial, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	a := &budgeted{}
	d := Deps{Assistant: always(a), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}}
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	_ = cmd.Flags().Set("reports", dir)
	_ = cmd.Flags().Set("silent", "true")
	s := newSession(cmd, d, true)
	s.typedCommand("/max-tokens 40000")
	s.note = ""
	s.resumeRun(partial)
	if strings.Contains(s.note, "failed") || strings.Contains(s.note, "error") {
		t.Fatalf("the resume did not run: %q", s.note)
	}
	if a.got.MaxTokens != 40000 {
		t.Errorf("the resumed run was capped at %d, want 40000", a.got.MaxTokens)
	}
	if b, err := runBudget(cmd, s.d); err != nil || b.MaxTokens != 40000 {
		t.Errorf("caps after a resume = %+v, %v", b, err)
	}
}

// Every step the page launches takes the caps typed there; an empty box
// sends no flag, so the run keeps serve's cap or the configured one.
func TestWebArgsCarryTheCaps(t *testing.T) {
	caps := web.Caps{MaxTokens: 40000, MaxCostUSD: 0.0000005}
	for name, r := range map[string]web.Request{
		"question": {Question: "q"},
		"answers":  {Question: "q", PlanOnly: true, Answers: json.RawMessage(`{}`)},
		"plan":     {Plan: json.RawMessage(`{}`)},
		"refine":   {Plan: json.RawMessage(`{}`), Refine: "shorter"},
		"resume":   {Resume: "x.partial.json"},
	} {
		bare, _, err := webArgs(r, "reports", config.Config{})
		if err != nil || strings.Contains(strings.Join(bare, " "), "--max-") {
			t.Errorf("%s with no caps: %v, %v", name, bare, err)
		}
		r.Caps = caps
		args, _, err := webArgs(r, "reports", config.Config{})
		if got := strings.Join(args, " "); err != nil || !strings.Contains(got, "--max-tokens=40000 --max-cost-usd=0.0000005") {
			t.Errorf("%s: %v, %v", name, args, err)
		}
	}
}

// /api/info gives the caps a run launched now takes: 0 for none, and serve's
// flags over the config's.
func TestServeCapsAreShown(t *testing.T) {
	d := Deps{Config: config.Config{Config: agent.Config{OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m"}}}
	info := func(d Deps, args ...string) string {
		t.Helper()
		got, err := webInfo(serveBudget(budgetCmd(t, args...), func() (Deps, error) { return d, nil }))()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(got)
		return string(b)
	}
	if got := info(d); !strings.Contains(got, `"max_tokens":0,"max_cost_usd":0,"cost_cap_note":"max_cost_usd is set`) || strings.Contains(got, `"cost_note"`) {
		t.Errorf("no caps: %s", got)
	}
	d.Config.Budget = agent.Budget{MaxTokens: 100000, MaxCostUSD: 2}
	if got := info(d, "--max-cost-usd", "0.5"); !strings.Contains(got, `"max_tokens":100000,"max_cost_usd":0.5`) || !strings.Contains(got, `"cost_note"`) {
		t.Errorf("serve's flag over the config: %s", got)
	}
}

func TestServeRefusesABadCap(t *testing.T) {
	cmd := serveCmd(func() (Deps, error) { t.Error("loaded"); return Deps{}, nil })
	cmd.SetArgs([]string{"--max-tokens", "-1", "--no-open"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), "--max-tokens -1") {
		t.Errorf("err = %v, want the flag refused", err)
	}
}

// A launch runs under the cap typed on the page over serve's own, and under
// serve's with none typed.
func TestWebRunTakesTheTypedCapOverServes(t *testing.T) {
	for _, tc := range []struct {
		typed int64
		want  int64
	}{{0, 5000}, {700, 700}} {
		dir := t.TempDir()
		a := &budgeted{}
		load := serveBudget(budgetCmd(t, "--max-tokens", "5000"), func() (Deps, error) {
			return Deps{Assistant: always(a), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
				Config: agent.Config{ModelCallTimeout: time.Second, Budget: agent.Budget{MaxTokens: 90000}}}}, nil
		})
		webRun(load, dir, io.Discard)(t.Context(), web.Request{Question: "How do tides work?", PlanOnly: true, Caps: web.Caps{MaxTokens: tc.typed}}, io.Discard)
		if a.got.MaxTokens != tc.want {
			t.Errorf("typed %d: the run was capped at %d, want %d", tc.typed, a.got.MaxTokens, tc.want)
		}
	}
}

// budgeted keeps the caps its run was given.
type budgeted struct {
	stub
	got agent.Budget
}

func (b *budgeted) SetBudget(got agent.Budget) { b.got = got }

// The review's image check runs under the cap typed on the page: under the
// configured one alone it spent past it.
func TestServedReviewChecksImagesUnderTheTypedCap(t *testing.T) {
	p := newVisionProvider(t)
	load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 10_000})
	_, err := webPlanHook(load)(t.Context(), json.RawMessage(planningSoFar), "images", "on", web.Caps{MaxTokens: 240})
	if err == nil || !strings.Contains(err.Error(), "max_tokens is 240") || p.requests.Load() != 0 {
		t.Errorf("err = %v after %d requests, want the typed cap's and none", err, p.requests.Load())
	}
}
