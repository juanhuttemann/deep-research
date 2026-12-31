package agent

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

func searchSpender(t *testing.T, cfg Config) *impl {
	t.Helper()
	cfg.OpenAIAPIKey, cfg.OpenAIModel = "k", "test"
	if cfg.OpenAIBaseURL == "" {
		cfg.OpenAIBaseURL = "http://127.0.0.1:1/v1"
	}
	cfg.SearchEngine, cfg.BraveAPIKey, cfg.SearchPricing = "brave", "k", tools.DefaultPaidRates()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a.(*impl)
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// A paid search is part of the run's cost and of its stage's, apart from the
// model's, and the view hears of it at once.
func TestPaidSearchesAreInTheCost(t *testing.T) {
	srv, _ := newUsageServer(t, 1_000_000, 0)
	a := searchSpender(t, Config{OpenAIBaseURL: srv.URL, Pricing: Pricing{InPer1M: 2, OutPer1M: 10}})
	told := 0
	a.SetUsage(func(int) { told++ })
	st := NewStage("Research", time.Now())
	ctx := WithStage(t.Context(), st)
	a.PaidDone(ctx, tools.PaidCall{Service: tools.EngineBrave})
	a.PaidDone(ctx, tools.PaidCall{Service: tools.ScraperFirecrawl, Page: true})
	a.PaidDone(ctx, tools.PaidCall{Service: "unknown"})
	if told != 2 {
		t.Errorf("told of %d paid requests, want 2", told)
	}
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if s := a.Spending(); !near(s.CostUSD, 2.007) || !near(s.SearchUSD, 0.007) {
		t.Errorf("spending = %+v, want $2.007, $0.007 of it searches", s)
	}
	if s := st.Stats(); !near(s.CostUSD, 2.007) || !near(s.SearchCostUSD, 0.007) || s.PaidSearches != 1 || s.PaidPages != 1 {
		t.Errorf("stage = %+v", s)
	}
	// Handed on to the run's next step, the parts stay apart.
	b := searchSpender(t, Config{})
	b.CarrySpending(st.Stats())
	if s := b.Spending(); !near(s.CostUSD, 2.007) || !near(s.SearchUSD, 0.007) {
		t.Errorf("carried = %+v", s)
	}
}

// max_cost_usd stops paid searches too, on a model with no price as well;
// max_tokens does not, and a free service is never held back.
func TestCostCapRefusesPaidSearches(t *testing.T) {
	brave := tools.PaidCall{Service: tools.EngineBrave}
	a := searchSpender(t, Config{Budget: Budget{MaxCostUSD: 0.01}})
	for range 2 {
		if err := a.AdmitPaid(brave); err != nil {
			t.Fatalf("refused under the cap: %v", err)
		}
		a.PaidDone(context.Background(), brave)
	}
	if err := a.AdmitPaid(brave); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("past the cap: %v", err)
	}
	if err := a.AdmitPaid(tools.PaidCall{Service: "searxng"}); err != nil {
		t.Errorf("a free search was refused: %v", err)
	}
	if err := a.overBudget(); !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("model calls go on past the cap: %v", err)
	}
	b := searchSpender(t, Config{Budget: Budget{MaxTokens: 1, MaxCostUSD: 1}})
	b.tokens.Add(5)
	if err := b.AdmitPaid(brave); err != nil {
		t.Errorf("max_tokens refused a search: %v", err)
	}
}

func TestCostNoteOfPaidSearchesAlone(t *testing.T) {
	cfg := Config{Budget: Budget{MaxCostUSD: 1}, SearchEngine: "brave", BraveAPIKey: "k", SearchPricing: tools.DefaultPaidRates()}
	if got := cfg.costNote(); got != searchOnlyNotice {
		t.Errorf("costNote = %q", got)
	}
	if got := searchSpender(t, Config{Budget: Budget{MaxCostUSD: 1}}).Spending().CostNote(); got != searchOnlyNotice {
		t.Errorf("the run's note = %q", got)
	}
	cfg.SearchPricing = map[string]tools.PaidRates{}
	if got := cfg.costNote(); got != UnpricedCapNotice {
		t.Errorf("with brave at 0: %q", got)
	}
	if got := unpricedMainNotice("", true); !strings.Contains(got, "paid searches") {
		t.Errorf("main unpriced, phases priced: %q", got)
	}
}

// Cached input has its own price when one is set, and is input otherwise.
func TestCachedInputPrice(t *testing.T) {
	p := Pricing{InPer1M: 10, OutPer1M: 20}
	if got := p.cost(1e6, 4e5, 1e6); !near(got, 30) {
		t.Errorf("no cached price: %v, want 30", got)
	}
	p.CachedPer1M, p.CachedKnown = 1, true
	if got := p.cost(1e6, 4e5, 1e6); !near(got, 26.4) {
		t.Errorf("cached price: %v, want 26.4", got)
	}
	p.CachedPer1M = 0
	if got := p.cost(1e6, 4e5, 0); !near(got, 6) {
		t.Errorf("free cached input: %v, want 6", got)
	}
}
