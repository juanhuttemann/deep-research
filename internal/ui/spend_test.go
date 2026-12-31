package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// spender is an assistant that reports what it has spent and its caps.
type spender struct {
	*fakeAssistant
	spent agent.Spending
}

func (s *spender) Spending() agent.Spending { return s.spent }

func TestFormatCost(t *testing.T) {
	for usd, want := range map[float64]string{0: "", -1: "", 0.004: "<$0.01", 0.01: "~$0.01", 0.1372: "~$0.14", 12.5: "~$12.50"} {
		if got := FormatCost(usd); got != want {
			t.Errorf("FormatCost(%v) = %q, want %q", usd, got, want)
		}
	}
}

// The live footer prices the tokens beside their count, and says nothing
// of a price nobody knows: $0.00 would read as a free run.
func TestFooterShowsTheEstimatedCost(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
	r.Emit(Event{Type: Token, Tokens: 42300})
	if foot := strings.Join(r.footerLines(), "\n"); !strings.Contains(foot, "42.3k tokens") || strings.Contains(foot, "$") {
		t.Errorf("footer of an unpriced run:\n%s", foot)
	}
	r.Emit(Event{Type: Token, Tokens: 42400, CostUSD: 0.1372})
	if foot := strings.Join(r.footerLines(), "\n"); !strings.Contains(foot, "42.4k tokens · ~$0.14") {
		t.Errorf("footer lacks the cost:\n%s", foot)
	}
}

func TestCompletionCardShowsTheEstimatedCost(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.tokens = 100, 40, 42300
	r.result = &agent.ResearchResult{Question: "q?", Summary: &agent.Summary{}, CostUSD: 0.1372}
	if card := strings.Join(r.reportLines(), "\n"); !strings.Contains(card, "tokens  42.3k · ~$0.14") {
		t.Errorf("card lacks the cost:\n%s", card)
	}
	r.result.CostUSD = 0
	if card := strings.Join(r.reportLines(), "\n"); strings.Contains(card, "$") {
		t.Errorf("card of an unpriced run shows a cost:\n%s", card)
	}
}

// The cost a sub-agent read before another's newer one arrived must not take
// the figure back, as the token total must not.
func TestMultiSinkCostOnlyGrows(t *testing.T) {
	m := &MultiSink{}
	m.Emit(Event{Type: Token, Tokens: 200, CostUSD: 0.2})
	m.Emit(Event{Type: Token, Tokens: 100, CostUSD: 0.1})
	if got := m.Timeline[1].CostUSD; got != 0.2 {
		t.Errorf("cost went back to %v", got)
	}
}

// The result, the Report event and the .json carry the run's cost.
func TestRunRecordsItsCost(t *testing.T) {
	a := &spender{fakeAssistant: &fakeAssistant{}, spent: agent.Spending{Tokens: 1000, CostUSD: 0.25, Priced: true}}
	sink := &MultiSink{}
	res, err := NewDriver(a, sink, nil, 1).Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
	if err != nil {
		t.Fatal(err)
	}
	if res.CostUSD != 0.25 {
		t.Errorf("result cost = %v", res.CostUSD)
	}
	if m := BuildMeta(res, nil, "quick", 0, 0); m.CostUSD != 0.25 {
		t.Errorf("sidecar cost = %v", m.CostUSD)
	}
	var reported bool
	for _, e := range sink.Timeline {
		reported = reported || e.Type == Report && e.CostUSD == 0.25
	}
	if !reported {
		t.Error("no Report event carried the cost")
	}
}

// A run that reached its cap while searching stops there and delivers what
// it found, marked incomplete with the cap as the reason, instead of making
// one refused call after another.
func TestCapReachedDeliversWhatTheRunGathered(t *testing.T) {
	a := &spender{fakeAssistant: &fakeAssistant{summary: "never written"},
		spent: agent.Spending{Tokens: 5000, Budget: agent.Budget{MaxTokens: 1000}}}
	res, err := NewDriver(a, &MultiSink{}, nil, 1).Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
	if err != nil {
		t.Fatalf("a capped run with findings failed instead of delivering them: %v", err)
	}
	if a.analyzed != "" {
		t.Error("the analysis was asked for past the cap")
	}
	if len(res.Findings) == 0 || !strings.Contains(res.Error, "stopped before the analysis: spending cap reached") ||
		!strings.Contains(res.Error, "max_tokens is 1000") {
		t.Errorf("result: %d findings, error %q", len(res.Findings), res.Error)
	}
}

// A capped run with nothing gathered has no report to deliver: it fails
// with the cap as its reason, which keeps the checkpoint for a resume.
func TestCapReachedWithNothingGatheredFails(t *testing.T) {
	a := &spender{fakeAssistant: &fakeAssistant{}, spent: agent.Spending{Tokens: 5000, Budget: agent.Budget{MaxTokens: 1000}}}
	res, stop, err := NewDriver(a, &MultiSink{}, nil, 1).capped(context.Background(), newTestPlan("quick", nil), nil, researchStage, "the analysis")
	if !stop || res != nil || !errors.Is(err, agent.ErrBudgetExceeded) {
		t.Errorf("capped = %v, %v, %v; want a stop with ErrBudgetExceeded", res, stop, err)
	}
}

// carrier is a spender that records what the run carried in.
type carrier struct {
	spender
	carried agent.StageStats
}

func (c *carrier) CarrySpending(s agent.StageStats) {
	c.carried = c.carried.Plus(s)
	c.spent.Tokens += int64(s.InputTokens + s.OutputTokens)
	c.spent.CostUSD += s.CostUSD
}

// A dollar cap on a model with no price cannot stop the run: the run says
// so as its first event, before any model call, in every step (here the
// clarify step serve runs first) and on the --jsonl stream.
func TestUnpricedCostCapIsAnnouncedFirst(t *testing.T) {
	for _, tc := range []struct {
		spent agent.Spending
		note  string
	}{
		{agent.Spending{Budget: agent.Budget{MaxCostUSD: 1}}, UnpricedCapNotice},
		{agent.Spending{ReportedCost: true, Budget: agent.Budget{MaxCostUSD: 1}}, agent.OpenCodeCapNotice},
		{agent.Spending{Priced: true, UnpricedBackups: "ollama", Budget: agent.Budget{MaxCostUSD: 1}}, "a backup with no known price answers (ollama)"},
		{agent.Spending{Priced: true, UnpricedBackups: "ollama"}, ""},
		{agent.Spending{Priced: true, Budget: agent.Budget{MaxCostUSD: 1}}, ""},
		{agent.Spending{Budget: agent.Budget{MaxTokens: 1000}}, ""},
	} {
		a := &spender{fakeAssistant: &fakeAssistant{questions: twoQuestions}, spent: tc.spent}
		var stdout bytes.Buffer
		if _, err := Run(context.Background(), Options{Question: "q", Assistant: a, Stdout: &stdout, Stderr: &bytes.Buffer{},
			JSONL: true, Clarify: true, ClarifyOnly: true}); err != nil {
			t.Fatal(err)
		}
		out := stdout.String()
		note, asked := strings.Index(out, `"code":"unpriced-cap"`), strings.Index(out, `"type":"clarify"`)
		if (note >= 0) != (tc.note != "") {
			t.Errorf("spending %+v: notice on the stream = %v, want %q:\n%s", tc.spent, note >= 0, tc.note, out)
		}
		if tc.note != "" && (asked < 0 || note > asked || !strings.Contains(out, tc.note)) {
			t.Errorf("the notice did not come before the clarify call's questions:\n%s", out)
		}
	}
}

// A run split into steps, as serve runs it (questions, then the plan, then
// the run), has one allowance: what the earlier steps spent, handed on with
// their plan and answers, is where this step's counters start.
func TestHandedCostStartsTheRunsSpending(t *testing.T) {
	a := &carrier{spender: spender{fakeAssistant: &fakeAssistant{}}}
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}})
	// The cost each step recorded goes with its tokens: the plan's, made on
	// a paid transport, is not priced again at this step's.
	plan.Cost = &agent.StageStats{Name: "Plan", InputTokens: 1000, OutputTokens: 200, CostUSD: 0.5}
	answers := &Clarified{Cost: &agent.StageStats{Name: "Plan", InputTokens: 300, OutputTokens: 50, CostUSD: 0.25}}
	var out bytes.Buffer
	if _, err := Run(context.Background(), Options{Assistant: a, Plan: plan, Answers: answers, PlanOnly: true,
		JSONL: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatal(err)
	}
	if a.carried.InputTokens != 1300 || a.carried.OutputTokens != 250 || a.carried.CostUSD != 0.75 {
		t.Errorf("carried %+v, want 1300 in, 250 out and $0.75 from the plan and the answers", a.carried)
	}
	// The run says the carried totals at once, before any model answers:
	// the page shows them from the start of a reviewed plan's run.
	first, _, _ := strings.Cut(out.String(), "\n")
	if !strings.Contains(first, `"type":"token"`) || !strings.Contains(first, `"tokens":1550,"cost_usd":0.75`) {
		t.Errorf("no token event with the carried totals:\n%s", out.String())
	}
}

// The start screen says beside the model that the cost cap cannot stop it.
func TestStartScreenShowsTheCostNote(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows = 120, 40
	r.setup = agent.Setup{Model: "m", CostNote: UnpricedCapNotice}
	if got := strings.Join(r.startLines(), "\n"); !strings.Contains(got, "! max_cost_usd is set") {
		t.Errorf("start screen lacks the note:\n%s", got)
	}
	r.setup.CostNote = ""
	if got := strings.Join(r.startLines(), "\n"); strings.Contains(got, "max_cost_usd") {
		t.Errorf("start screen shows a note with no cap:\n%s", got)
	}
}

// The live frame keeps the notice under the tree, where the limit lines
// stay: the activity rows, where it also goes, start hidden.
func TestLiveFrameKeepsTheCostNote(t *testing.T) {
	backup := agent.Spending{Priced: true, UnpricedBackups: "ollama", Budget: agent.Budget{MaxCostUSD: 1}}.CostNote()
	for _, note := range []string{UnpricedCapNotice, backup} {
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		r.Emit(Event{Type: Info, Phase: "Plan", Code: UnpricedCap, Detail: note})
		rows := r.costLines()
		if got := strings.Join(strings.Fields(strings.Join(rows, " ")), " "); got != "! "+note {
			t.Errorf("notice rows = %q, want the note %q", got, note)
		}
		// The frame clips a row at the screen's edge, which cut the end off.
		for _, row := range rows {
			if dispWidth(row) >= r.width {
				t.Errorf("row %q is wider than the %d-column frame shows", row, r.width)
			}
		}
	}
}

// The frame gave the notice only the rows the tree and the calls left, and
// cut the one that names the backup.
func TestCrowdedFrameKeepsTheCostNote(t *testing.T) {
	note := agent.Spending{Priced: true, UnpricedBackups: "ollama", Budget: agent.Budget{MaxCostUSD: 1}}.CostNote()
	check := func(t *testing.T, r *Renderer, rows int, want string) {
		t.Helper()
		r.mu.Lock()
		r.rows = rows
		lines := r.frameLines()
		r.mu.Unlock()
		frame := strings.Join(lines, "\n")
		flat := strings.Join(strings.Fields(frame), " ")
		// The key hints are the footer's last row: a frame laid out too tall
		// is cut there.
		if !strings.Contains(flat, "! "+note) || !strings.Contains(flat, want) || !strings.Contains(flat, "[esc] cancel") {
			t.Errorf("%d rows: want the whole notice, %q and the footer:\n%s", rows, want, frame)
		}
	}
	for _, cols := range []int{80, 100} {
		for _, topics := range []int{6, 9, 14} {
			crowd := func(r *Renderer, state string) {
				r.Emit(Event{Type: Info, Phase: "Plan", Code: UnpricedCap, Detail: note})
				for i := 1; i <= topics; i++ {
					r.Emit(Event{Type: SubAgent, SubID: fmt.Sprint(i), SubName: "Topic", SubState: state})
				}
				r.Emit(Event{Type: SubAgent, SubID: "f1", SubName: "Follow-up", SubState: state})
			}
			t.Run(fmt.Sprintf("%d topics, %d columns", topics, cols), func(t *testing.T) {
				checking, _ := callFrame(t, 24, cols)
				crowd(checking, "done")
				searching := liveRenderer(&bytes.Buffer{}, 24, cols)
				t.Cleanup(func() { searching.Close() })
				searching.T.Enabled = false
				crowd(searching, "running")
				for rows := 18; rows <= 40; rows++ {
					want := "calls running"
					if rows >= 19 {
						want = "conclusions k2-k4"
					}
					check(t, checking, rows, want)
					check(t, searching, rows, "Topic")
				}
			})
		}
	}
}

func TestFormatCap(t *testing.T) {
	for usd, want := range map[float64]string{0.5: "$0.50", 2: "$2.00", 0.125: "$0.125", 0.001: "$0.001", 100: "$100.00"} {
		if got := FormatCap(usd); got != want {
			t.Errorf("FormatCap(%v) = %q, want %q", usd, got, want)
		}
	}
}

// The start screen names the caps in force, and only those. Beside sites, on
// a narrow screen, they take a row of their own: the dollar amount was
// clipped at 48 columns, and at 36, where the row fitted the screen but not
// what a frame paints of it, which leaves the last column free. So it is the
// painted screen that is read, at every width, drawn whole and in place.
func TestStartScreenShowsTheCaps(t *testing.T) {
	setup := agent.Setup{Model: "m", MaxTokens: 40000, MaxCostUSD: 0.5}
	long := []string{strings.Repeat("a", 50) + ".example", strings.Repeat("b", 50) + ".example"}
	painted := func(width int, sites []string, inPlace bool) string {
		var out bytes.Buffer
		r := NewRenderer(&out, Theme{})
		r.width, r.rows, r.plain, r.startDomains = width, 40, false, sites
		if inPlace {
			r.inline = &region{write: r.write, rows: r.rows, width: width}
		}
		r.RenderStart(setup, Settings(RunSettings{}), "an example?", "")
		return out.String()
	}
	for _, sites := range [][]string{nil, {"go.dev"}, {"go.dev", "pkg.go.dev"}, long} {
		for width := 20; width <= 120; width++ {
			for _, inPlace := range []bool{false, true} {
				screen := painted(width, sites, inPlace)
				for _, want := range []string{"max tokens 40000", "max cost $0.50"} {
					if !strings.Contains(screen, want) {
						t.Errorf("%d columns, %d sites, in place %v: no %q:\n%q", width, len(sites), inPlace, want, screen)
					}
				}
				if len(sites) > 0 && !strings.Contains(screen, "  sites ") {
					t.Errorf("%d columns, in place %v: the sites are gone:\n%q", width, inPlace, screen)
				}
			}
		}
	}
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.setup, r.settings = setup, Settings(RunSettings{})
	r.width, r.startDomains = 80, []string{"go.dev"}
	if rows := r.startSettingsRows(); len(rows) != 1 {
		t.Errorf("80 columns: rows = %q, want one", rows)
	}
	r.setup, r.startDomains = agent.Setup{Model: "m"}, nil
	if rows := r.startSettingsRows(); len(rows) != 0 {
		t.Errorf("no caps: rows = %q, want none", rows)
	}
}
