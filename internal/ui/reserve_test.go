package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func TestReportTime(t *testing.T) {
	for total, want := range map[time.Duration]time.Duration{
		30 * time.Minute: 4*time.Minute + 30*time.Second,
		10 * time.Minute: 2 * time.Minute,
		3 * time.Minute:  90 * time.Second,
	} {
		if got := reportTime(total); got != want {
			t.Errorf("reportTime(%v) = %v, want %v", total, got, want)
		}
	}
}

func said(sink *MultiSink, want string) bool {
	for _, e := range sink.TimelineSnapshot() {
		if strings.Contains(e.Detail, want) {
			return true
		}
	}
	return false
}

// With 15% of a cap or of the time left, the steps a run can do without are
// skipped, each with its reason, and the analysis, the check and the report
// still run.
func TestReserveSkipsOptionalSteps(t *testing.T) {
	soon, cancel := context.WithDeadline(t.Context(), time.Now().Add(4*time.Minute))
	defer cancel()
	budget := func(s agent.Spending) agent.Spending { return s }
	for name, c := range map[string]struct {
		ctx   context.Context
		spent agent.Spending
		skip  string
	}{
		"tokens":      {t.Context(), budget(agent.Spending{Tokens: 860, Budget: agent.Budget{MaxTokens: 1000}}), "14% of max_tokens is left, kept for the report"},
		"cost":        {t.Context(), budget(agent.Spending{CostUSD: 0.9, Priced: true, Budget: agent.Budget{MaxCostUSD: 1}}), "10% of max_cost_usd is left"},
		"time":        {soon, agent.Spending{}, "of run_timeout is left"},
		"tokens left": {t.Context(), budget(agent.Spending{Tokens: 840, Budget: agent.Budget{MaxTokens: 1000}}), ""},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKilnRun()
			k.spent, k.recheck = c.spent, true
			k.summary = "the report"
			_, res, sink := runKiln(t, c.ctx, k, "off", func(d *Driver) { d.runTimeout = 30 * time.Minute })
			if res.Error != "" || res.Summary == nil || !strings.Contains(res.Summary.Report, "the report") {
				t.Fatalf("no report: %q, %+v", res.Error, res.Summary)
			}
			skipped := c.skip != ""
			if (len(k.followPrompts) == 0) != skipped {
				t.Errorf("follow-ups asked %d times", len(k.followPrompts))
			}
			for _, step := range []string{"follow-up round", recheckPart} {
				if got := said(sink, step+" skipped: "); got != skipped {
					t.Errorf("%s said to be skipped: %v, want %v", step, got, skipped)
				}
			}
			if skipped && !said(sink, c.skip) {
				t.Errorf("no reason %q in the run", c.skip)
			}
			// A second judge the reader asked for never ruled: its
			// contradiction is withheld, as when the call fails.
			if got := res.Analysis.Claims[0].Status; skipped && got == statusContradicted {
				t.Errorf("an unconfirmed contradiction is shown as %s", got)
			}
		})
	}
}

// Optional work that is running when the report's time starts is cut there,
// says so, and leaves the run's own context alive.
func TestReserveCutsRunningWorkShort(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, nil, 1)
	// Half of the minute is the report's: 50ms short of it.
	d.runTimeout = 2 * (time.Minute - 50*time.Millisecond)
	d.startTime = time.Now()
	octx, done, ok := d.optional(ctx, "Fact-Check", "repair pass")
	if !ok {
		t.Fatal("skipped with time left")
	}
	select {
	case <-octx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not cut at the reserve")
	}
	if !cutForReport(octx) || cutForReport(ctx) || ctx.Err() != nil {
		t.Errorf("cause %v, run %v", context.Cause(octx), ctx.Err())
	}
	// A search that ended so is no evidence of a failing engine.
	d.Agent = &cutSearcher{&fakeAssistant{}}
	if _, err := d.search(octx, "q", nil); err == nil || d.searchesFailed != 0 {
		t.Errorf("err %v, %d searches counted as failed", err, d.searchesFailed)
	}
	done()
	if !said(sink, "repair pass cut short: the time left is kept for the report") {
		t.Error("the reader was not told")
	}
}

type cutSearcher struct{ *fakeAssistant }

func (*cutSearcher) ResearchDetail(ctx context.Context, _ string, _ []string) (*agent.ResearchDetail, error) {
	return nil, ctx.Err()
}

func TestFormatCosts(t *testing.T) {
	for _, c := range []struct {
		usd, search float64
		want        string
	}{
		{0, 0, ""}, {0.21, 0, "~$0.21"}, {0.21, 0.07, "~$0.21 (search ~$0.07)"}, {0.21, 0.004, "~$0.21 (search <$0.01)"},
		{0.07, 0.07, "~$0.07 (search only)"}, {0.1 + 0.2, 0.3, "~$0.30 (search only)"},
	} {
		if got := FormatCosts(c.usd, c.search); got != c.want {
			t.Errorf("FormatCosts(%v, %v) = %q, want %q", c.usd, c.search, got, c.want)
		}
	}
}

// The search part travels with the cost: result, .json, events and the frame.
func TestRunRecordsItsSearchCost(t *testing.T) {
	a := &spender{fakeAssistant: &fakeAssistant{}, spent: agent.Spending{Tokens: 1000, CostUSD: 0.21, SearchUSD: 0.07, Priced: true}}
	sink := &MultiSink{}
	res, err := NewDriver(a, sink, nil, 1).Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
	if err != nil {
		t.Fatal(err)
	}
	if m := BuildMeta(res, nil, "quick", 0, 0); m.SearchCostUSD != 0.07 || m.CostUSD != 0.21 {
		t.Errorf("sidecar = %v, %v", m.CostUSD, m.SearchCostUSD)
	}
	r := NewRenderer(&strings.Builder{}, Theme{})
	for _, e := range sink.TimelineSnapshot() {
		r.Emit(e)
	}
	r.Emit(Event{Type: Token, Tokens: 1000, CostUSD: 0.21, SearchCostUSD: 0.07})
	if foot := strings.Join(r.footerLines(), "\n"); !strings.Contains(foot, "~$0.21 (search ~$0.07)") {
		t.Errorf("footer:\n%s", foot)
	}
}
