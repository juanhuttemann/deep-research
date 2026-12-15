package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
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

// A change that adds sub-topics past the tier's count says so, with the
// count and the budget it took the plan to; one that leaves a plan the
// reader had already widened (--topics) at its size, or stays within the
// tier, says nothing. A quick plan grew to a standard one's cost unnoticed.
func TestGrownNote(t *testing.T) {
	topics := func(n int) []SubTopic {
		out := make([]SubTopic, n)
		for i := range out {
			out[i] = SubTopic{Name: string(rune('A' + i)), Query: "q"}
		}
		return out
	}
	quick := DepthModes[0]
	two, five := PlanFor("q", quick, topics(2), 0), PlanFor("q", quick, topics(5), 0)
	note := GrownNote(two, five)
	for _, want := range []string{"5 sub-topics", "quick plans (3)", "max sources is now " + strconv.Itoa(five.MaxSources), "was " + strconv.Itoa(two.MaxSources)} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q lacks %q", note, want)
		}
	}
	for name, c := range map[string][2]*Plan{"within the tier": {two, PlanFor("q", quick, topics(3), 0)},
		"same size": {five, PlanFor("q", quick, topics(5), 0)}, "smaller": {five, PlanFor("q", quick, topics(4), 0)}} {
		if note := GrownNote(c[0], c[1]); note != "" {
			t.Errorf("%s: %q", name, note)
		}
	}
}

// The notice reaches each place a plan is changed: the brief's note, a
// warning on stderr after --refine, and an info event under --jsonl, which
// the serve page's review shows.
func TestRefineSaysThePlanGrew(t *testing.T) {
	grown := &fakeAssistant{planTopics: []agent.SubTopic{{Name: "A"}, {Name: "B"}, {Name: "C"}, {Name: "D"}}}
	plan := PlanFor("q", DepthModes[0], []SubTopic{{Name: "A", Query: "a"}, {Name: "B", Query: "b"}}, 0)
	r := NewRenderer(discard{}, Theme{})
	o := Options{Assistant: grown, Stdout: discard{}, Stderr: &bytes.Buffer{}}
	if got := o.refineBrief(context.Background(), NewByteReader(nil), r, plan, "more"); len(got.SubTopics) != 4 {
		t.Fatalf("plan = %+v", got)
	}
	if !strings.Contains(r.briefNote, "4 sub-topics") {
		t.Errorf("brief note = %q", r.briefNote)
	}
	for _, jsonl := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		_, err := Run(context.Background(), Options{Assistant: grown, OutDir: t.TempDir(), Stdout: &stdout, Stderr: &stderr,
			Plan: plan, Refine: "more", PlanOnly: true, JSONL: jsonl, Quiet: !jsonl})
		if err != nil {
			t.Fatal(err)
		}
		if jsonl && !hasGrownEvent(stdout.String()) {
			t.Errorf("jsonl: no info event:\n%s", stdout.String())
		}
		if jsonl && stderr.Len() > 0 {
			t.Errorf("jsonl also wrote stderr: %q", stderr.String())
		}
		if !jsonl && !strings.Contains(stderr.String(), "warning: the change grew the plan to 4 sub-topics") {
			t.Errorf("stderr = %q", stderr.String())
		}
	}
}

// hasGrownEvent reports an info event of the Plan phase saying the plan grew
// among the JSONL lines out.
func hasGrownEvent(out string) bool {
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		var e Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == Info && e.Code == PlanGrown && strings.Contains(e.Detail, "4 sub-topics") {
			return true
		}
	}
	return false
}

// Under --jsonl the planner's progress lines are info events of the Plan
// phase as well: only the notice carries PlanGrown, so the serve page does
// not show "asking the model for sub-topics" after a change that grew
// nothing, and a change that grew nothing sends no notice.
func TestOnlyTheGrownNoticeCarriesItsCode(t *testing.T) {
	for _, n := range []int{2, 4} {
		topics := make([]agent.SubTopic, n)
		for i := range topics {
			topics[i] = agent.SubTopic{Name: string(rune('A' + i))}
		}
		pl := &loggingPlanner{fakeAssistant: &fakeAssistant{planTopics: topics}}
		plan := PlanFor("q", DepthModes[0], []SubTopic{{Name: "A", Query: "a"}, {Name: "B", Query: "b"}}, 0)
		var stdout bytes.Buffer
		if _, err := Run(context.Background(), Options{Assistant: pl, OutDir: t.TempDir(), Stdout: &stdout, Stderr: &bytes.Buffer{},
			Plan: plan, Refine: "more", PlanOnly: true, JSONL: true}); err != nil {
			t.Fatal(err)
		}
		var progress, notices int
		for line := range strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n") {
			var e Event
			if json.Unmarshal([]byte(line), &e) != nil || e.Type != Info {
				continue
			}
			switch {
			case e.Code == PlanGrown:
				notices++
			case e.Detail == "asking the model for sub-topics":
				progress++
			}
		}
		if want := map[int]int{2: 0, 4: 1}[n]; progress != 1 || notices != want {
			t.Errorf("%d topics: %d progress lines, %d notices (want 1, %d)\n%s", n, progress, notices, want, stdout.String())
		}
	}
}

// loggingPlanner logs a progress line from its plan call, as the real
// assistant does.
type loggingPlanner struct {
	*fakeAssistant
	progress func(string)
}

func (l *loggingPlanner) SetProgress(f func(string)) { l.progress = f }

func (l *loggingPlanner) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	if l.progress != nil {
		l.progress("asking the model for sub-topics")
	}
	return l.fakeAssistant.Plan(ctx, q, b, r)
}
