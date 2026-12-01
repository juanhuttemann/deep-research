package ui

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// p in the brief changes the plan as asked and shows it again: the planner is
// given the plan as it stands, edits included, and the change joins the
// answers. The rest of the plan stays.
func TestBriefRefinesThePlan(t *testing.T) {
	fa := &fakeAssistant{questions: twoQuestions[:1]}
	res := clarifyRun(t, fa, "\reGamma\rpcover trains too\r\r", func(o *Options) { o.PlanOnly = false; o.SourcesPerTopic = 2; o.NoFollowUps = true })
	want := []Clarification{{Question: "Which market?", Answer: "United States"}, {Answer: "cover trains too"}}
	if !slices.Equal(res.Plan.Clarifications, want) || len(fa.readings) != 2 || !slices.Equal(fa.readings[1], want) {
		t.Fatalf("plan read %+v, planner %+v, want %+v", res.Plan.Clarifications, fa.readings, want)
	}
	if d := fa.breadths[1].Draft; len(d) != 3 || d[2].Name != "Gamma" {
		t.Errorf("the planner was given the draft %+v, want the edited plan", d)
	}
	if p := res.Plan; !p.NoFollowUps || p.PinnedPerTopic != 2 || len(p.SubTopics) != 2 || p.MaxSources != 4 {
		t.Errorf("plan = %+v", p)
	}
	if len(res.Report.Clarifications) != 2 {
		t.Errorf("the report was written for %+v", res.Report.Clarifications)
	}
}

// Esc at the prompt, or a planner that fails, keeps the plan.
func TestRefineThatFailsKeepsThePlan(t *testing.T) {
	fa := &fakeAssistant{}
	clarifyRun(t, fa, "phalf\x1b\r", func(o *Options) { o.PlanOnly = false })
	if len(fa.readings) != 1 {
		t.Errorf("Esc planned %d times", len(fa.readings))
	}
	plan := PlanFor("q", DepthModes[1], []SubTopic{{Name: "A", Query: "a"}}, 0)
	o := Options{Assistant: failingPlanner{&fakeAssistant{}}, Stdout: discard{}, Stderr: &bytes.Buffer{}}
	r := NewRenderer(discard{}, Theme{})
	if got := o.refineBrief(context.Background(), NewByteReader(nil), r, plan, "more"); got != plan || len(plan.Clarifications) != 0 {
		t.Errorf("plan = %+v", got)
	}
	if !strings.Contains(r.briefNote, "no plan today") || !strings.Contains(r.briefNote, "kept the plan") {
		t.Errorf("note = %q", r.briefNote)
	}
}

type failingPlanner struct{ *fakeAssistant }

func (failingPlanner) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{}, errors.New("no plan today")
}

func TestCheckRefine(t *testing.T) {
	plan := PlanFor("q", DepthModes[1], []SubTopic{{Name: "A"}}, 0)
	full := plan.clone()
	for range maxRefinements {
		full.Clarifications = append(full.Clarifications, Clarification{Answer: "x"})
	}
	if err := CheckRefine(plan, "more"); err != nil {
		t.Error(err)
	}
	for name, err := range map[string]error{"blank": CheckRefine(plan, " \n"), "long": CheckRefine(plan, strings.Repeat("a", maxAnswer+1)),
		"instant": CheckRefine(plan.toInstant(), "more"), "too many": CheckRefine(full, "more")} {
		if err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}

// A plan file keeps its changes apart from its answers' limit, and new
// answers to the questions keep them; the same answers plan nothing again.
func TestRefinementsStayWithThePlan(t *testing.T) {
	c := Clarified{}
	for _, q := range []string{"a", "b", "c", ""} {
		c.Answers = append(c.Answers, Clarification{Question: q, Answer: "x"})
	}
	got, err := c.Checked()
	if err != nil || !reflect.DeepEqual(got.Answers, c.Answers) {
		t.Errorf("answers = %+v, %v", got.Answers, err)
	}
	for range maxRefinements {
		c.Answers = append(c.Answers, Clarification{Answer: "x"})
	}
	if _, err := c.Checked(); err == nil {
		t.Error("too many changes were not refused")
	}
	blank := Clarified{Answers: []Clarification{{Question: " ", Answer: "x"}}}
	for range maxRefinements {
		blank.Answers = append(blank.Answers, Clarification{Answer: "x"})
	}
	if _, err := blank.Checked(); err == nil {
		t.Error("a change under a blank question was not counted")
	}
	fa := &fakeAssistant{questions: twoQuestions[:1]}
	clarifyRun(t, fa, "\rpmore\rc\rc\x1b[B\r\r", func(o *Options) { o.PlanOnly = false })
	want := []Clarification{{Question: "Which market?", Answer: "European Union"}, {Answer: "more"}}
	if n := len(fa.readings); n != 3 || !slices.Equal(fa.readings[2], want) {
		t.Errorf("planned %d times, the last for %+v, want 3 and %+v", n, fa.readings[n-1], want)
	}
}

// A change is shown as one, not as the answer to a question it has none of.
func TestARefinementIsShownAsOne(t *testing.T) {
	cs := []Clarification{{Question: "Which?", Answer: "EU"}, {Answer: "cover trains too"}}
	if md := ReadingMarkdown(cs); !strings.Contains(md, "- Which? **EU**\n- Asked of the plan: **cover trains too**\n") {
		t.Errorf("report:\n%s", md)
	}
	if l := clarifiedLine(cs); l != "EU · refined: cover trains too" {
		t.Errorf("live frame: %q", l)
	}
	rows := NewRenderer(discard{}, Theme{}).readingRows(cs)
	if len(rows) != 2 || !strings.Contains(rows[1], "refined  cover trains too") {
		t.Errorf("brief rows: %q", rows)
	}
}
