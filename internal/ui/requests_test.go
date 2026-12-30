package ui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// busyAssistant answers so that a run makes every call it can: each search
// leaves a page unread and the topic short of pages, one supported claim's
// quote is in no page until it is asked for again, and no conclusion ever
// follows from its claims.
type busyAssistant struct {
	*fakeAssistant
	claims []agent.Claim
	page   string

	searches, replaced, calls atomic.Int32
}

func (b *busyAssistant) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	n := b.searches.Add(1)
	det := &agent.ResearchDetail{}
	add := func(url, content, status, code string) {
		det.Findings = append(det.Findings, agent.Finding{Query: query, Title: "Page", Content: content, URL: url})
		det.Signals = append(det.Signals, agent.SourceSignal{URL: url, Domain: "read.example", Status: status, Code: code})
	}
	// A topic's second query reads nothing: a page read would fill its
	// budget, and no other would be asked for.
	if !strings.HasSuffix(query, "workshop") {
		add(fmt.Sprintf("https://read.example/%d", n), b.page, "ok", "")
	}
	add(fmt.Sprintf("https://walled.example/%d", n), "remembered", "unverified", "403")
	return det, nil
}

func (b *busyAssistant) ReplaceUnread(context.Context, string, []agent.SourceSignal) (*agent.ResearchDetail, error) {
	b.replaced.Add(1)
	return nil, nil
}

func (b *busyAssistant) Clarify(ctx context.Context, q string) ([]agent.Question, error) {
	b.calls.Add(1)
	return b.fakeAssistant.Clarify(ctx, q)
}

func (b *busyAssistant) Plan(ctx context.Context, q string, br agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	b.calls.Add(1)
	return b.fakeAssistant.Plan(ctx, q, br, r)
}

func (b *busyAssistant) FollowUps(ctx context.Context, p string) ([]agent.FollowUpQuery, error) {
	b.calls.Add(1)
	return b.fakeAssistant.FollowUps(ctx, p)
}

func (b *busyAssistant) Summarize(context.Context, string) (*agent.Summary, error) {
	b.calls.Add(1)
	return &agent.Summary{Report: "report"}, nil
}

// Analyze concludes from one claim what two say; asked to revise, it does.
func (b *busyAssistant) Analyze(_ context.Context, prompt string) (*agent.Analysis, error) {
	b.calls.Add(1)
	a := &agent.Analysis{Answer: "answer", Confidence: "high"}
	revising := strings.Contains(prompt, "These were not established")
	if !revising {
		a.Claims = append(a.Claims, b.claims...)
	}
	for i := range inferencesPerCheck * maxInferenceChecks {
		c := agent.Recommendation{Claims: []string{b.claims[i].ID},
			Statement: b.claims[i].Text + " " + b.claims[i+12].Text}
		if revising {
			c.Statement, c.Revises = b.claims[i].Text, fmt.Sprintf("k%d", i+1)
		}
		a.Conclusions = append(a.Conclusions, c)
	}
	return a, nil
}

func (b *busyAssistant) FactCheck(_ context.Context, prompt string) (*agent.FactCheckResult, error) {
	b.calls.Add(1)
	fc := &agent.FactCheckResult{}
	switch {
	case isContradictionSweepPrompt(prompt):
	case strings.HasPrefix(prompt, "Judge only whether"):
		for i := range 2 * inferencesPerCheck * maxInferenceChecks {
			fc.Inferences = append(fc.Inferences, agent.Inference{ID: fmt.Sprintf("k%d", i+1), Reason: "a premise is missing"})
		}
	default:
		rescue := strings.HasPrefix(prompt, "You judged the following")
		for _, c := range b.claims {
			quote := c.Text
			if c.ID == "c24" && !rescue {
				quote = "words that no page holds anywhere"
			}
			fc.Verdicts = append(fc.Verdicts, agent.Verdict{ID: c.ID, Status: statusSupported,
				Evidence: []agent.Evidence{{Source: c.Sources[0], Quote: quote}}})
		}
	}
	return fc, nil
}

// drsh doctor said a run took at most 15 requests, and one whose check
// rescued a quote and rechecked a conclusion with added premises took 17.
// Its figures without web search left out each topic's second query.
func TestMaxRunCalls(t *testing.T) {
	b := &busyAssistant{fakeAssistant: &fakeAssistant{}}
	names := strings.Fields("amber birch cedar delta ember fjord grove heron ivory jade kelp lotus " +
		"maple nickel onyx pearl quartz raven slate topaz umber violet willow zinc")
	for i, n := range names {
		text := fmt.Sprintf("The %s factory opened its %sline workshop.", n, n)
		b.claims = append(b.claims, agent.Claim{ID: fmt.Sprintf("c%d", i+1), Text: text, Sources: []string{"https://read.example/1"}})
		b.page += text + "\n\n"
	}
	mode := depthMode("quick")
	for i := range mode.SubTopics {
		b.planTopics = append(b.planTopics, agent.SubTopic{ID: fmt.Sprint(i + 1), Name: names[i],
			Query: names[i] + " factory", Terms: []string{names[i], "workshop"}})
	}
	for i := range MaxFollowUps + 1 {
		b.followUps = append(b.followUps, agent.FollowUpQuery{Name: names[i], Query: names[i] + " factory opening date"})
	}

	// The clarifying check and the plan are asked for before the Driver.
	o := Options{Question: "Which factory opened a workshop?", Assistant: b, DepthMode: mode.Key, Stderr: &strings.Builder{}}
	if _, err := o.askClarifier(t.Context()); err != nil {
		t.Fatal(err)
	}
	plan, err := NewPlanner(b, mode).Plan(t.Context(), o.Question)
	if err != nil {
		t.Fatal(err)
	}
	sink := &MultiSink{}
	d := NewDriver(b, sink, nil, 1)
	d.now = time.Now
	if _, err := d.Run(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if got := int(b.calls.Load()); got != MaxRunCalls {
		t.Errorf("the run made %d calls besides its searches, want MaxRunCalls = %d", got, MaxRunCalls)
		for _, e := range sink.Timeline {
			if e.Phase == "Fact-Check" || e.Phase == "Analyze" {
				t.Log(e.Type, e.Detail)
			}
		}
	}
	if got := int(b.searches.Load()); got != mode.MaxSearches(false) {
		t.Errorf("the run sent %d searches, want MaxSearches = %d", got, mode.MaxSearches(false))
	}
	if got := b.replaced.Load(); got != b.searches.Load() {
		t.Errorf("%d searches asked for other pages, want each of the %d", got, b.searches.Load())
	}
}
