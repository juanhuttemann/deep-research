package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"
)

// newUsageServer answers every chat completion with prompt input tokens and
// completion output tokens, and counts the calls it was asked.
func newUsageServer(t *testing.T, prompt, completion int) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "1", "object": "chat.completion", "model": "test",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": `{"findings":[]}`}}},
			"usage": map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func spendingOf(t *testing.T, a Assistant) Spending {
	t.Helper()
	s, ok := a.(interface{ Spending() Spending })
	if !ok {
		t.Fatal("the assistant does not report its spending")
	}
	return s.Spending()
}

// Input and output are priced apart: a single rate for the total would
// misprice every reasoning model, whose output costs several times its
// input.
func TestSpendingPricesInputAndOutputApart(t *testing.T) {
	srv, _ := newUsageServer(t, 1_000_000, 100_000)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test",
		Pricing: Pricing{InPer1M: 2, OutPer1M: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	s := spendingOf(t, a)
	if !s.Priced || s.Tokens != 1_100_000 || math.Abs(s.CostUSD-3) > 1e-9 {
		t.Errorf("spending = %+v, want 1.1M tokens priced at $3 (1M in at $2, 100k out at $10)", s)
	}
}

// A model with no known price has no cost, not a cost of $0.00.
func TestSpendingUnpricedHasNoCost(t *testing.T) {
	srv, _ := newUsageServer(t, 100, 25)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if s := spendingOf(t, a); s.Priced || s.CostUSD != 0 || s.Tokens != 125 {
		t.Errorf("spending = %+v, want 125 tokens and no price", s)
	}
}

// Once a cap is reached no call starts: the call that crossed it finishes,
// and the next is refused with ErrBudgetExceeded before it reaches the
// provider.
func TestBudgetRefusesCallsPastTheCap(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget Budget
		want   string
	}{
		{"tokens", Budget{MaxTokens: 1000}, "max_tokens is 1000"},
		{"cost", Budget{MaxCostUSD: 0.01}, "max_cost_usd is $0.01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := newUsageServer(t, 900, 200)
			a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test",
				Pricing: Pricing{InPer1M: 10, OutPer1M: 30}, Budget: tc.budget})
			if err != nil {
				t.Fatal(err)
			}
			// 1100 tokens, about $0.015: under neither cap before the call,
			// over both after it.
			if _, err := a.Analyze(context.Background(), "p"); err != nil {
				t.Fatalf("the first call, under the cap, failed: %v", err)
			}
			asked := calls.Load()
			_, err = a.Analyze(context.Background(), "p")
			if !errors.Is(err, ErrBudgetExceeded) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the call past the cap returned %v, want ErrBudgetExceeded naming %q", err, tc.want)
			}
			if n := calls.Load(); n != asked {
				t.Errorf("the provider was asked %d times, want %d: the refused call must not reach it", n, asked)
			}
		})
	}
}

// A cost cap on a model with no price cannot be reached, and says so for
// the run to warn about.
func TestBudgetCostCapUnpricedIsUnenforced(t *testing.T) {
	srv, _ := newUsageServer(t, 900, 200)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test", Budget: Budget{MaxCostUSD: 0.000001}})
	if err != nil {
		t.Fatal(err)
	}
	if !spendingOf(t, a).Unenforced() {
		t.Error("a cost cap on an unpriced model is not reported as unenforced")
	}
	for range 2 {
		if _, err := a.Analyze(context.Background(), "p"); err != nil {
			t.Fatalf("a cost cap with no price stopped the run: %v", err)
		}
	}
}

// SetBudget, the run's flags, replaces the configured caps.
func TestSetBudgetReplacesTheConfigured(t *testing.T) {
	srv, _ := newUsageServer(t, 900, 200)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test", Budget: Budget{MaxTokens: 1}})
	if err != nil {
		t.Fatal(err)
	}
	a.(interface{ SetBudget(Budget) }).SetBudget(Budget{MaxTokens: 5000})
	for range 2 {
		if _, err := a.Analyze(context.Background(), "p"); err != nil {
			t.Fatalf("the run's own cap was not used: %v", err)
		}
	}
}

// A conversation about a finished run is not capped: its questions are the
// reader's, one by one.
func TestChatIsNotCapped(t *testing.T) {
	impl, _, err := connect(Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1", OpenAIModel: "m",
		Budget: Budget{MaxTokens: 1}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if impl.budget != (Budget{}) {
		t.Errorf("a chat got the run's cap %+v", impl.budget)
	}
}

// Calls queued for the model limit all passed callWith's check before the
// one ahead of them crossed the cap: each is checked again once admitted,
// and none reaches the provider. The call ahead's usage is counted before
// its slot goes to the next.
func TestBudgetStopsQueuedCalls(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-release // hold the first call while the others queue
		}
		// Streamed, as every phase is, with the usage in the last chunk.
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"{\"findings\":[]}"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","model":"test","choices":[],"usage":{"prompt_tokens":900,"completion_tokens":200,"total_tokens":1100}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test", Budget: Budget{MaxTokens: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	a.SetProgress(func(string) {})
	a.(interface{ Throttle(Throttling) }).Throttle(Throttling{ModelCeiling: 1, ModelTop: 1})
	const n = 4
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := a.ResearchDetail(context.Background(), "q", nil)
			errs <- err
		}()
	}
	// Every call is past callWith's check and holding or queued for the slot.
	for calls.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	var refused int
	for range n {
		if err := <-errs; errors.Is(err, ErrBudgetExceeded) {
			refused++
		}
	}
	if got := calls.Load(); got != 1 || refused != n-1 {
		t.Errorf("the provider was asked %d times and %d calls refused; want 1 and %d", got, refused, n-1)
	}
}

// The Claude Code subscription is paid by its plan: its calls carry no
// cost. Once its limit moves the calls to the API key, those are priced at
// the model's API price, and a dollar cap holds them.
func TestSubscriptionFallbackIsPriced(t *testing.T) {
	fakeClaudeCode(t, subscribed, limitRun)
	api := newAnthropicServer(t, func(int) anthropicReply { return text("from the API") })
	a, err := New(Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicAPIKey: "sk",
		AnthropicBaseURL: api.URL, ModelCallTimeout: 10 * time.Second,
		Pricing: Pricing{InPer1M: 1e5, OutPer1M: 1e5}, Budget: Budget{MaxCostUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if s := spendingOf(t, a); s.Priced || !s.Unenforced() {
		t.Errorf("before any call on the subscription: %+v, want unpriced and the cap unenforced", s)
	}
	if _, err := a.Summarize(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	s := spendingOf(t, a)
	if !s.Priced || s.CostUSD <= 0 || s.Unenforced() {
		t.Fatalf("after the fallback to the API: %+v, want a cost and the cap enforced", s)
	}
	// 10 in and 21 out at $0.1 a token is $3.1: past the $1 cap.
	if _, err := a.Summarize(context.Background(), "p"); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("the call past the dollar cap on the API returned %v", err)
	}
}

// Calls answered on the subscription stay unpriced: the API's price is for
// the key, not the plan.
func TestSubscriptionCallsAreUnpriced(t *testing.T) {
	fakeClaudeCode(t, subscribed, claudeCodeRun("The report."))
	a, err := New(Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicBaseURL: "http://127.0.0.1:1",
		ModelCallTimeout: 10 * time.Second, Pricing: Pricing{InPer1M: 5, OutPer1M: 25}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Summarize(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if s := spendingOf(t, a); s.Priced || s.CostUSD != 0 || s.Tokens == 0 {
		t.Errorf("a subscription call: %+v, want its tokens and no cost", s)
	}
}

// What the steps before this process spent is where its counters start:
// their tokens, and the cost they recorded, not their tokens priced again
// at this step's transport. A plan made on the API key and a run on the
// subscription would otherwise have lost what the plan cost.
func TestCarrySpending(t *testing.T) {
	srv, _ := newUsageServer(t, 100, 25)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test",
		Pricing: Pricing{InPer1M: 10, OutPer1M: 10}, Budget: Budget{MaxTokens: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	a.(interface{ CarrySpending(StageStats) }).CarrySpending(StageStats{InputTokens: 900, OutputTokens: 100, CostUSD: 0.25})
	s := spendingOf(t, a)
	if s.Tokens != 1000 || s.CostUSD != 0.25 || !s.Priced {
		t.Errorf("after the carry: %+v, want 1000 tokens and the recorded $0.25", s)
	}
	if _, err := a.Analyze(context.Background(), "p"); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("a carried total at the cap let a call through: %v", err)
	}
}

// A carried cost holds on a run whose own calls are unpriced: the plan was
// made on the API key, the run goes through the subscription.
func TestCarriedCostSurvivesAnUnpricedStep(t *testing.T) {
	fakeClaudeCode(t, subscribed, claudeCodeRun("The report."))
	a, err := New(Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicBaseURL: "http://127.0.0.1:1",
		ModelCallTimeout: 10 * time.Second, Pricing: Pricing{InPer1M: 5, OutPer1M: 25}, Budget: Budget{MaxCostUSD: 0.5}})
	if err != nil {
		t.Fatal(err)
	}
	a.(interface{ CarrySpending(StageStats) }).CarrySpending(StageStats{InputTokens: 9000, OutputTokens: 1000, CostUSD: 0.6})
	if s := spendingOf(t, a); s.CostUSD != 0.6 || s.Priced {
		t.Errorf("after the carry: %+v, want the plan's $0.6 and the subscription's calls unpriced", s)
	}
	if _, err := a.Summarize(context.Background(), "p"); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("the plan's cost past the cap let a call through: %v", err)
	}
}

// An attempt is priced by the transport that served it, not by where the
// run's calls go now: a subscription call that ends after another call
// moved the run to the API key is still the plan's.
func TestAttemptPricedByItsTransport(t *testing.T) {
	stream := agent.ResponseStream(func(yield func(*agent.ResponseUpdate, error) bool) {
		yield(&agent.ResponseUpdate{Role: message.RoleAssistant, Contents: message.Contents{
			&message.UsageContent{Details: message.UsageDetails{InputTokenCount: 1_000_000, OutputTokenCount: 0}}}}, nil)
	})
	resp, err := collectResponse(stream, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	a := &impl{pricing: Pricing{InPer1M: 2, OutPer1M: 10}, subscription: &claudeCode{}}
	a.subscription.limited.Store(true) // another call hit the limit
	if cost := a.addUsage(context.Background(), resp, false); cost != 0 {
		t.Errorf("a subscription attempt cost $%v after the switch, want nothing", cost)
	}
	if cost := a.addUsage(context.Background(), resp, true); cost != 2 {
		t.Errorf("an API attempt cost $%v, want $2", cost)
	}
	if s := a.Spending(); s.CostUSD != 2 {
		t.Errorf("run cost = $%v, want only the API attempt's $2", s.CostUSD)
	}
}

// A call in flight on the subscription when another call reached the cap
// does not send its fallback to the API key: that request is the spending
// the cap stops.
func TestFallbackRefusedPastTheCap(t *testing.T) {
	fakeClaudeCode(t, subscribed, limitRun)
	api := newAnthropicServer(t, func(int) anthropicReply { return text("from the API") })
	a, err := New(Config{Provider: "claude", ClaudeModel: "claude-opus-5-5", AnthropicAPIKey: "sk",
		AnthropicBaseURL: api.URL, ModelCallTimeout: 10 * time.Second, Budget: Budget{MaxTokens: 100}})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	ag := im.subscription.newAgent("summarizer", "", nil)
	// The cap is reached after the call passed its checks, by another call.
	im.CarrySpending(StageStats{InputTokens: 100})
	_, err = collectResponse(ag.RunText(context.Background(), "p"), nil)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("the fallback past the cap returned %v", err)
	}
	if n := api.requests(); n != 0 {
		t.Errorf("the API key was sent %d requests past the cap", n)
	}
}

// A paid plan carried into a run on a model with no price brings its cost,
// not a price: the run's own calls cannot be held to the dollar cap, so
// the run must still warn, and the carried cost still shows and counts.
func TestCarriedCostLeavesAnUnpricedRunUnenforced(t *testing.T) {
	srv, calls := newUsageServer(t, 100, 25)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "local", Budget: Budget{MaxCostUSD: 1}})
	if err != nil {
		t.Fatal(err)
	}
	a.(interface{ CarrySpending(StageStats) }).CarrySpending(StageStats{InputTokens: 900, OutputTokens: 100, CostUSD: 0.25})
	if s := spendingOf(t, a); s.Priced || !s.Unenforced() || s.CostUSD != 0.25 {
		t.Errorf("after a paid plan's carry: %+v, want unpriced, the cap unenforced and the plan's $0.25", s)
	}
	a.(interface{ CarrySpending(StageStats) }).CarrySpending(StageStats{CostUSD: 0.75})
	asked := calls.Load()
	if _, err := a.Analyze(context.Background(), "p"); !errors.Is(err, ErrBudgetExceeded) || calls.Load() != asked {
		t.Errorf("carried costs at the cap let a call through on the unpriced model: %v", err)
	}
}

// A run whose priced calls add up to its dollar cap stops there, though
// the float sum falls a hair short of it: $0.01 ten times is
// 0.09999999999999999.
func TestCostCapReachedDespiteRounding(t *testing.T) {
	// 1000 input tokens at $10 a million: $0.01 a call.
	srv, calls := newUsageServer(t, 1000, 0)
	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "test",
		Pricing: Pricing{InPer1M: 10, OutPer1M: 10}, Budget: Budget{MaxCostUSD: 0.1}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if _, err := a.Analyze(context.Background(), "p"); err != nil {
			t.Fatalf("call %d, under the cap, failed: %v", i+1, err)
		}
	}
	if s := spendingOf(t, a); s.CostUSD >= 0.1 {
		t.Logf("the sum did not drift (%v); the test still checks the cap", s.CostUSD)
	}
	asked := calls.Load()
	if _, err := a.Analyze(context.Background(), "p"); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("the call at the cap returned %v, want ErrBudgetExceeded", err)
	}
	if n := calls.Load(); n != asked {
		t.Errorf("the provider was asked %d times, want %d: the call at the cap must not reach it", n, asked)
	}
}

// newCostServer is a harness's endpoint: each answer, streamed or not,
// carries the next of usages, and the last one is repeated.
func newCostServer(t *testing.T, usages ...string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		usage := usages[min(int(calls.Add(1)), len(usages))-1]
		var body struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"answer\"}}]}\n\n")
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[],\"usage\":%s}\n\ndata: [DONE]\n\n", usage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"answer"}}],"usage":%s}`, usage)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func harnessConfig(base string) Config {
	return Config{OpenAIAPIKey: "k", OpenAIBaseURL: base, OpenAIModel: "prov/m", Harness: "Pi", HarnessCosts: true,
		ModelCallTimeout: 10 * time.Second, Budget: Budget{MaxCostUSD: 0.5}}
}

const pricedUsage = `{"prompt_tokens":100,"completion_tokens":25,"total_tokens":125,"cost":0.25}`

// A dollar cap could not stop a run on one of Pi's models: the bridge is a
// loopback address with no catalog price, though Pi had priced each call.
func TestHarnessCostsReachTheCap(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		t.Run(fmt.Sprintf("streamed=%v", streamed), func(t *testing.T) {
			srv, calls := newCostServer(t, `{"prompt_tokens":100,"completion_tokens":25,"total_tokens":125}`, pricedUsage)
			cfg := harnessConfig(srv.URL)
			a, factory, err := connect(cfg, false)
			if err != nil {
				t.Fatal(err)
			}
			if note := cfg.Describe().CostNote + a.Spending().CostNote(); note != "" {
				t.Errorf("a priced harness still warns: %q", note)
			}
			ag, stage := factory("test", "", nil), NewStage("test", time.Now())
			ctx := WithStage(context.Background(), stage)
			call := func() error {
				if streamed {
					_, err := a.callStreaming(ctx, ag, "p", "", func() streamProgress { return func(string, string) {} })
					return err
				}
				_, err := a.call(ctx, ag, "p", "")
				return err
			}
			for i, want := range []float64{0, 0.25, 0.5} {
				if err := call(); err != nil {
					t.Fatalf("call %d: %v", i+1, err)
				}
				if got := a.Spending().CostUSD; got != want || stage.Stats().CostUSD != want {
					t.Fatalf("call %d: run $%v, stage $%v, want $%v", i+1, got, stage.Stats().CostUSD, want)
				}
			}
			if err := call(); !errors.Is(err, ErrBudgetExceeded) {
				t.Errorf("call past the cap: %v", err)
			}
			if n := calls.Load(); n != 3 {
				t.Errorf("%d calls sent, want 3", n)
			}
		})
	}
}

// usage.cost counts only where the harness says it is money spent: a
// subscription's list price, or another server's figure, is not.
func TestReportedCostNeedsAHarnessThatPrices(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"harness without harness_costs": func(c *Config) { c.HarnessCosts = false },
		"harness_costs with no harness": func(c *Config) { c.Harness = " " },
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newCostServer(t, pricedUsage)
			cfg := harnessConfig(srv.URL)
			change(&cfg)
			a, factory, err := connect(cfg, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.call(context.Background(), factory("test", "", nil), "p", ""); err != nil {
				t.Fatal(err)
			}
			s := a.Spending()
			if s.CostUSD != 0 || s.CostNote() != UnpricedCapNotice || cfg.Describe().CostNote != UnpricedCapNotice {
				t.Errorf("spending %+v, note %q, configured note %q", s, s.CostNote(), cfg.Describe().CostNote)
			}
		})
	}
}

// A backup model is called at its own provider, not through the harness: its
// price is the catalog's, and one with none leaves the cap unenforced.
func TestHarnessCostsLeaveTheBackupsPricing(t *testing.T) {
	primary := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"message":"quota exceeded"}}`, http.StatusTooManyRequests)
	}))
	t.Cleanup(primary.Close)
	backup, _ := newCostServer(t, pricedUsage)
	for _, c := range []struct {
		pricing Pricing
		cost    float64
		note    string
	}{
		{Pricing{InPer1M: 100, OutPer1M: 200}, 0.015, ""},
		{Pricing{}, 0, unpricedBackupNotice("backup")},
	} {
		cfg := harnessConfig(primary.URL)
		cfg.ModelFallbacks = []ModelFallback{{Provider: "backup", BaseURL: backup.URL, APIKey: "k", Model: "b", Pricing: c.pricing}}
		a, factory, err := connect(cfg, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.call(context.Background(), factory("test", "", nil), "p", ""); err != nil {
			t.Fatal(err)
		}
		if s := a.Spending(); math.Abs(s.CostUSD-c.cost) > 1e-9 || s.CostNote() != c.note || cfg.Describe().CostNote != c.note {
			t.Errorf("backup at %+v: cost $%v, note %q; want $%v, %q", c.pricing, s.CostUSD, s.CostNote(), c.cost, c.note)
		}
	}
}

// With a priced main model and an unpriced backup, the notice said that the
// model's price is unknown and that only max_tokens can stop the run, though
// the dollar cap still counted, and stopped, the main model's calls.
func TestUnpricedBackupNotice(t *testing.T) {
	price := Pricing{InPer1M: 1000, OutPer1M: 1000}
	const goBase = "https://opencode.ai/zen/go/v1"
	backup := func(provider, base string, p Pricing) ModelFallback {
		return ModelFallback{Provider: provider, BaseURL: base, APIKey: "k", Model: "http://u:secret@b", Pricing: p}
	}
	local := backup("ollama", "http://127.0.0.1:2/v1", Pricing{})
	for _, c := range []struct {
		name    string
		main    Pricing
		backups []ModelFallback
		want    string
	}{
		{"no backup", price, nil, ""},
		{"priced backup", price, []ModelFallback{backup("a", "http://127.0.0.1:3/v1", price)}, ""},
		{"unpriced backup", price, []ModelFallback{local}, unpricedBackupNotice("ollama")},
		{"each unpriced backup once", price, []ModelFallback{local, backup("a", "http://127.0.0.1:3/v1", price), local,
			backup("nvidia", "http://127.0.0.1:4/v1", Pricing{})}, unpricedBackupNotice("ollama, nvidia")},
		{"unpriced main", Pricing{}, nil, UnpricedCapNotice},
		{"unpriced main and backup", Pricing{}, []ModelFallback{local}, UnpricedCapNotice},
		{"unpriced main, priced backup", Pricing{}, []ModelFallback{backup("a", "http://127.0.0.1:3/v1", price)}, UnpricedCapNotice},
		{"OpenCode Go backup", price, []ModelFallback{local, backup("opencode-go", goBase, Pricing{})}, OpenCodeCapNotice},
	} {
		cfg := Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1/v1", OpenAIModel: "m", Pricing: c.main,
			ModelFallbacks: c.backups, Budget: Budget{MaxCostUSD: 1}}
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		s := cfg.Describe()
		if run := spendingOf(t, a).CostNote(); run != c.want || s.CostNote != c.want || s.CostCapNote != c.want {
			t.Errorf("%s: run %q, cost_note %q, cost_cap_note %q; want %q", c.name, run, s.CostNote, s.CostCapNote, c.want)
		}
		cfg.Budget = Budget{}
		if s := cfg.Describe(); s.CostNote != "" || s.CostCapNote != c.want {
			t.Errorf("%s, no cap: cost_note %q, cost_cap_note %q; want none and %q", c.name, s.CostNote, s.CostCapNote, c.want)
		}
	}
	for _, wrong := range []string{"price is unknown", "only max_tokens"} {
		if note := unpricedBackupNotice("ollama"); strings.Contains(note, wrong) {
			t.Errorf("the backup's notice says %q: %q", wrong, note)
		}
	}
}

// The dollar cap stops a run on its priced main model, catalog-priced or
// priced by the harness, with an unpriced backup configured, and the refused
// call is not passed to that backup.
func TestCostCapHoldsWithAnUnpricedBackup(t *testing.T) {
	for _, harness := range []bool{false, true} {
		t.Run(fmt.Sprintf("harness=%v", harness), func(t *testing.T) {
			primary, calls := newCostServer(t, pricedUsage)
			backup, backupCalls := newCostServer(t, pricedUsage)
			cfg := harnessConfig(primary.URL)
			cfg.Budget.MaxCostUSD = 0.25
			if !harness {
				cfg.Harness, cfg.HarnessCosts = "", false
				cfg.Pricing = Pricing{InPer1M: 2000, OutPer1M: 2000} // 125 tokens cost $0.25
			}
			cfg.ModelFallbacks = []ModelFallback{{Provider: "backup", BaseURL: backup.URL, APIKey: "k", Model: "b"}}
			a, factory, err := connect(cfg, false)
			if err != nil {
				t.Fatal(err)
			}
			ag := factory("test", "", nil)
			if _, err := a.call(context.Background(), ag, "p", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := a.call(context.Background(), ag, "p", ""); !errors.Is(err, ErrBudgetExceeded) {
				t.Errorf("the call past the cap returned %v, want ErrBudgetExceeded", err)
			}
			if n, b := calls.Load(), backupCalls.Load(); n != 1 || b != 0 {
				t.Errorf("%d main and %d backup calls sent, want 1 and 0", n, b)
			}
		})
	}
}
