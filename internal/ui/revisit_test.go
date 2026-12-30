package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// revisitingAssistant is fakeAssistant with a Revisiter, and a search that
// honours SkipSources as the search tools do: a page the run has in full
// comes back as known, not fetched.
type revisitingAssistant struct {
	fakeAssistant
	mu sync.Mutex
	// pages answers a revisit of a URL: a read finding, else a signal
	// code for a page that was not read.
	pages map[string]agent.Finding
	codes map[string]string
	read  []string
	skip  func(string) bool
	// prompts are every model prompt, for the isolation checks.
	prompts []string
}

func (r *revisitingAssistant) Revisit(_ context.Context, question, url string) (*agent.ResearchDetail, error) {
	r.mu.Lock()
	r.read = append(r.read, url)
	r.mu.Unlock()
	if f, ok := r.pages[url]; ok {
		f.Query = question
		return &agent.ResearchDetail{Findings: []agent.Finding{f}, Signals: []agent.SourceSignal{{URL: url, Status: "ok"}}}, nil
	}
	return &agent.ResearchDetail{Signals: []agent.SourceSignal{{URL: url, Status: "dropped", Code: r.codes[url]}}}, nil
}

func (r *revisitingAssistant) SkipSources(skip func(string) bool) { r.skip = skip }

func (r *revisitingAssistant) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	det, err := r.fakeAssistant.ResearchDetail(ctx, query, terms)
	if err != nil || r.skip == nil {
		return det, err
	}
	out := &agent.ResearchDetail{Skipped: det.Skipped}
	for i, f := range det.Findings {
		if r.skip(f.URL) {
			out.Known = append(out.Known, agent.SkippedSource{URL: f.URL, Domain: "known"})
			continue
		}
		out.Findings = append(out.Findings, f)
		out.Signals = append(out.Signals, det.Signals[i])
	}
	return out, nil
}

func (r *revisitingAssistant) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	r.note(prompt)
	return r.fakeAssistant.Analyze(ctx, prompt)
}

func (r *revisitingAssistant) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	r.note(claims)
	return r.fakeAssistant.FactCheck(ctx, claims)
}

func (r *revisitingAssistant) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	r.note(prompt)
	return r.fakeAssistant.Summarize(ctx, prompt)
}

func (r *revisitingAssistant) FollowUps(ctx context.Context, prompt string) ([]agent.FollowUpQuery, error) {
	r.note(prompt)
	return r.fakeAssistant.FollowUps(ctx, prompt)
}

func (r *revisitingAssistant) note(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompts = append(r.prompts, p)
}

// revisitRun runs a two-topic plan with five chosen pages: one read
// through a redirect, one gone, one chosen twice, one read, and one past
// the share of the budget revisits get. The second sub-topic's search
// finds the first page as named before its redirect.
func revisitRun(t *testing.T) (*Plan, *Driver, *revisitingAssistant, *agent.ResearchResult, *MultiSink) {
	t.Helper()
	topics := []agent.SubTopic{{ID: "1", Name: "Flow"}, {ID: "2", Name: "Speed"}}
	plan := newTestPlan("quick", topics)
	plan.MaxSources = 6 // 3 a sub-topic; revisits get min(3, 6-2) = 3
	for i, u := range []string{"https://old.example/moved", "https://gone.example/p", "https://old.example/moved/", "https://b.example/p", "https://c.example/p"} {
		plan.Revisit = append(plan.Revisit, Revisit{ID: "a1.CAPTURE-ID-SENTINEL-" + string(rune('1'+i)), URL: u})
	}
	flow, speed := subQueries(plan.Question, topics[0])[0], subQueries(plan.Question, topics[1])[0]
	pages := func(q string, urls ...string) ([]agent.Finding, []agent.SourceSignal) {
		var fs []agent.Finding
		var ss []agent.SourceSignal
		for _, u := range urls {
			fs = append(fs, agent.Finding{Query: q, URL: u, Content: "x"})
			ss = append(ss, agent.SourceSignal{URL: u, Domain: "s.example", Status: "ok"})
		}
		return fs, ss
	}
	flowF, flowS := pages(flow, "https://s.example/f1", "https://s.example/f2", "https://s.example/f3")
	speedF, speedS := pages(speed, "https://old.example/moved", "https://s.example/s1")
	fa := &revisitingAssistant{
		fakeAssistant: fakeAssistant{planTopics: topics,
			findings: map[string][]agent.Finding{flow: flowF, speed: speedF},
			signals:  map[string][]agent.SourceSignal{flow: flowS, speed: speedS}},
		pages: map[string]agent.Finding{
			"https://old.example/moved": {URL: "https://new.example/home", Title: "Home", Content: "LIVE-BODY-SENTINEL glaciers move by basal sliding"},
			"https://b.example/p":       {URL: "https://b.example/p", Title: "https://b.example/p", Content: "second live page"},
		},
		codes: map[string]string{"https://gone.example/p": "404"},
	}
	sink := &MultiSink{}
	d := NewDriver(fa, sink, nil, 2)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return plan, d, fa, res, sink
}

// A page the reader chose from an earlier run is read again before the
// sub-topics search, and each chosen page's outcome is said and kept: a
// read (through a redirect, citing where the text came from), a page gone,
// one chosen twice, and one past the share of the budget revisits get.
func TestRevisitOutcomes(t *testing.T) {
	plan, d, fa, _, sink := revisitRun(t)
	var got []string
	for _, o := range d.Revisits() {
		got = append(got, o.Outcome+" "+o.ReadURL+" "+o.Code)
	}
	want := []string{"read https://new.example/home ", "gone  404", "duplicate  ", "read  ", "budget_skipped  "}
	if !slices.Equal(got, want) || len(fa.read) != 3 {
		t.Errorf("outcomes %q, reads %v; want %q from three reads", got, fa.read, want)
	}
	// Each page's event says what the run's .json keeps of it: the
	// outcome was set after the event had copied it, which said nothing.
	said := map[string]RevisitOutcome{}
	for _, e := range sink.TimelineSnapshot() {
		if e.Revisit != nil {
			said[e.Revisit.ID] = *e.Revisit
		}
	}
	for _, o := range d.Revisits() {
		if said[o.ID] != o {
			t.Errorf("event %+v, kept %+v", said[o.ID], o)
		}
	}
	if len(said) != len(plan.Revisit) {
		t.Errorf("%d revisit events, want one per chosen page", len(said))
	}
}

// replayingMissing is a replay whose recorded run never revisited a page.
type replayingMissing struct{ revisitingAssistant }

func (r *replayingMissing) Revisit(context.Context, string, string) (*agent.ResearchDetail, error) {
	return nil, errors.New("replay: https://b.example/p was not revisited in the recorded run")
}

// A replay asked for a revisit its recorded run never made fails the run:
// read live or taken as unreadable, it would reproduce the run on other
// evidence than it had.
func TestAMissingReplayedRevisitFailsTheRun(t *testing.T) {
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	fa := &replayingMissing{}
	if _, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), plan); err == nil || !strings.Contains(err.Error(), "not revisited") {
		t.Errorf("run = %v, want the replay's error", err)
	}
}

// Two chosen pages that redirect to one page are one source, kept once;
// both names are the run's, so a search that returns either has it.
func TestRevisitsRedirectingToOnePageAreOneSource(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Flow"}}
	plan := newTestPlan("quick", topics)
	plan.MaxSources = 6
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://a.example/old"}, {ID: "a1.y", URL: "https://c.example/old"}}
	q := subQueries(plan.Question, topics[0])[0]
	home := agent.Finding{URL: "https://home.example/", Title: "Home", Content: "the page"}
	fa := &revisitingAssistant{fakeAssistant: fakeAssistant{planTopics: topics,
		findings: map[string][]agent.Finding{q: {{Query: q, URL: "https://c.example/old", Content: "x"}}},
		signals:  map[string][]agent.SourceSignal{q: {{URL: "https://c.example/old", Status: "ok"}}}},
		pages: map[string]agent.Finding{"https://a.example/old": home, "https://c.example/old": home}}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if o := d.Revisits(); o[0].Outcome != RevisitRead || o[1].Outcome != RevisitDuplicate {
		t.Errorf("outcomes %+v, want the first read and the second its duplicate", o)
	}
	n := 0
	for _, f := range res.Findings {
		if strings.Contains(f.URL, "home.example") || strings.Contains(f.URL, "c.example") {
			n++
			if !slices.Contains(f.AlsoFoundBy, q) {
				t.Errorf("finding %+v: the search that found the second name is not on it", f)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d findings of the one page, want 1: %+v", n, res.Findings)
	}
}

// A page chosen at both http and https is one page: the second address is
// read only when the first gives no text, and the page counts once.
func TestAPageChosenAtBothSchemesIsReadWhereItAnswers(t *testing.T) {
	const plain, secure = "http://tides.example/a", "https://tides.example/a"
	page := func(u string) agent.Finding {
		return agent.Finding{URL: u, Title: "Tides", Content: "the tide at " + u}
	}
	for name, tc := range map[string]struct {
		pages    map[string]agent.Finding
		outcomes []string
		read     []string
		found    string
	}{
		"first answers": {map[string]agent.Finding{plain: page(plain), secure: page(secure)}, []string{RevisitRead, RevisitDuplicate}, []string{plain}, plain},
		"first fails":   {map[string]agent.Finding{secure: page(secure)}, []string{RevisitGone, RevisitRead}, []string{plain, secure}, secure},
		"neither":       {nil, []string{RevisitGone, RevisitGone}, []string{plain, secure}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
			// Room for one page beside the sub-topic's.
			plan.MaxSources = 2
			plan.Revisit = []Revisit{{ID: "a1.x", URL: plain}, {ID: "a1.y", URL: secure}}
			fa := &revisitingAssistant{pages: tc.pages, codes: map[string]string{plain: "404", secure: "404"}}
			d := NewDriver(fa, &MultiSink{}, nil, 1)
			found, err := d.revisit(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{d.Revisits()[0].Outcome, d.Revisits()[1].Outcome}
			if !slices.Equal(got, tc.outcomes) || !slices.Equal(fa.read, tc.read) {
				t.Errorf("outcomes %v after reading %v, want %v after %v", got, fa.read, tc.outcomes, tc.read)
			}
			var urls []string
			for _, f := range found {
				urls = append(urls, f.URL)
			}
			if strings.Join(urls, " ") != tc.found || (d.sources == 1) != (tc.found != "") {
				t.Errorf("found %v, %d sources, want %q once", urls, d.sources, tc.found)
			}
		})
	}
}

// A revisited page joins the run as a source like any other: its text is
// the page as read now, its query the run's question, and a search that
// finds it again adds its query to it. Two pages read take two slots of
// the budget, and nothing the plan says of the earlier run reaches a model.
func TestRevisitedPagesJoinTheRunAsLiveFindings(t *testing.T) {
	plan, _, fa, res, _ := revisitRun(t)
	speed := subQueries(plan.Question, plan.SubTopics[1])[0]
	idx := slices.IndexFunc(res.Findings, func(f agent.Finding) bool { return f.URL == "https://new.example/home" })
	if idx < 0 || res.Findings[idx].Query != plan.Question || !slices.Contains(res.Findings[idx].AlsoFoundBy, speed) {
		t.Fatalf("findings %+v: want the revisited page under the run's question, found again by %q", res.Findings, speed)
	}
	flow := subQueries(plan.Question, plan.SubTopics[0])[0]
	if n := len(slices.DeleteFunc(slices.Clone(res.Findings), func(f agent.Finding) bool { return f.Query != flow })); n != 2 {
		t.Errorf("flow kept %d pages, want (6-2)/2 = 2", n)
	}
	for _, p := range fa.prompts {
		if strings.Contains(p, "CAPTURE-ID-SENTINEL") {
			t.Fatalf("a model was told of the earlier capture:\n%s", p)
		}
	}
	if !slices.ContainsFunc(fa.prompts, func(p string) bool { return strings.Contains(p, "LIVE-BODY-SENTINEL") }) {
		t.Error("the page as read now never reached the analysis")
	}
}

// A plan whose budget leaves each sub-topic one page has none to share:
// nothing is revisited, and every chosen page says so.
func TestRevisitsTakeNoSubTopicsLastPage(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Flow"}, {ID: "2", Name: "Speed"}}
	plan := newTestPlan("quick", topics)
	plan.MaxSources = 2
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	fa := &revisitingAssistant{fakeAssistant: fakeAssistant{planTopics: topics},
		pages: map[string]agent.Finding{"https://b.example/p": {URL: "https://b.example/p", Content: "page"}}}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if o := d.Revisits(); len(o) != 1 || o[0].Outcome != RevisitBudgetSkipped || len(fa.read) != 0 {
		t.Errorf("outcomes %+v, reads %v; want it skipped unread", o, fa.read)
	}
}

// A page that could not be read takes no slot from the sub-topics.
func TestFailedRevisitsLeaveTheBudgetWhole(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Flow"}}
	plan := newTestPlan("quick", topics)
	plan.MaxSources = 3
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://gone.example/p"}}
	q := subQueries(plan.Question, topics[0])[0]
	fs := []agent.Finding{{Query: q, URL: "https://s.example/1", Content: "x"}, {Query: q, URL: "https://s.example/2", Content: "x"},
		{Query: q, URL: "https://s.example/3", Content: "x"}}
	var ss []agent.SourceSignal
	for _, f := range fs {
		ss = append(ss, agent.SourceSignal{URL: f.URL, Status: "ok"})
	}
	fa := &revisitingAssistant{fakeAssistant: fakeAssistant{planTopics: topics,
		findings: map[string][]agent.Finding{q: fs}, signals: map[string][]agent.SourceSignal{q: ss}},
		codes: map[string]string{"https://gone.example/p": "403"}}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 3 || d.Revisits()[0].Outcome != RevisitRefused {
		t.Errorf("%d findings, outcome %+v; want all 3 slots searched and the page refused", len(res.Findings), d.Revisits())
	}
}

// An instant plan reads nothing again: it is one search and one answer,
// not checked, and a chosen page is evidence to be checked.
func TestInstantPlansDoNotRevisit(t *testing.T) {
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	plan.Instant = true
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	q := subQueries(plan.Question, plan.SubTopics[0])[0]
	fa := &revisitingAssistant{fakeAssistant: fakeAssistant{
		answer: "a",
		findings: map[string][]agent.Finding{q: {{
			Query: q, Title: "Batteries", URL: "https://a.example/b",
			Content: "Solid-state batteries are projected to commercialize by 2030.", Status: "ok",
		}}},
	}}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(fa.read) != 0 {
		t.Errorf("an instant run revisited %v", fa.read)
	}
}

// The brief and the page's review switch depth through ApplyToPlan: a plan
// that revisits pages is refused instant there, and keeps its pages.
func TestARevisitingPlanIsNotMadeInstant(t *testing.T) {
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	if _, err := ApplyToPlan(plan, SettingMode, ModeInstant); err == nil {
		t.Error("switched to instant")
	}
	deeper, err := ApplyToPlan(plan, SettingMode, "deep")
	if err != nil || len(deeper.Revisit) != 1 {
		t.Errorf("deep: %+v (%v), want the pages kept", deeper, err)
	}
	// Launched instant anyway (a hand-edited plan), the run refuses it.
	plan.Instant = true
	if _, err := (Options{}).ready(plan, &MultiSink{}); err == nil {
		t.Error("an instant plan with pages to revisit was launched")
	}
}

// The brief names the pages a plan revisits, before the run is launched.
func TestTheBriefNamesThePagesToRevisit(t *testing.T) {
	r := NewRenderer(&strings.Builder{}, Theme{})
	r.width = 80
	r.plan = newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	r.plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://ice.example/a"}, {ID: "a1.y", URL: "https://ice.example/b"}, {ID: "a1.z", URL: "https://snow.example/c"}}
	if got := strings.Join(r.briefLines(), "\n"); !strings.Contains(got, "revisits 3 pages  ice.example/a, ice.example/b, snow.example/c") {
		t.Errorf("brief:\n%s", got)
	}
}

// Answering a clarifying question again in the brief plans again; the new
// plan ran without the pages chosen to revisit.
func TestReplanningKeepsThePagesToRevisit(t *testing.T) {
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	np, err := Options{Assistant: &fakeAssistant{}, Question: plan.Question}.replan(context.Background(), plan, []Clarification{{Question: "where?", Answer: "Alps"}})
	if err != nil || len(np.Revisit) != 1 || np.Revisit[0].URL != "https://b.example/p" {
		t.Errorf("replanned: %+v (%v), want the page kept", np, err)
	}
}

// The brief's depth key cycles through instant; for a plan that revisits
// pages it stopped there, refused, and every press after tried again.
func TestTheDepthKeyStepsPastInstant(t *testing.T) {
	plan := newTestPlan("deep", []agent.SubTopic{{ID: "1", Name: "Flow"}})
	plan.Depth = depthMode("deep")
	plan.Revisit = []Revisit{{ID: "a1.x", URL: "https://b.example/p"}}
	s, _ := SettingFor(Settings(RunSettings{}), SettingMode)
	if next := nextChoice(plan, s); next == ModeInstant || next == "deep" {
		t.Errorf("after deep, the key goes to %q", next)
	}
}

// A revisited page's text is compared with the saved one only when one
// version of the built-in reader extracted both; otherwise the reason is
// said, in order.
func TestRevisitTextComparison(t *testing.T) {
	text := "Glaciers move by basal sliding."
	digest := savedDigest(text)
	page := Revisit{TextKind: "page_text", TextSHA256: digest, Reader: "direct/1"}
	read := agent.Finding{Content: text, Reader: "direct/1"}
	with := func(f func(*Revisit)) Revisit { v := page; f(&v); return v }
	for name, c := range map[string]struct {
		v            Revisit
		f            agent.Finding
		text, reason string
	}{
		"same":               {page, read, TextSame, ""},
		"differs":            {page, agent.Finding{Content: text + " Faster now.", Reader: "direct/1"}, TextDiffers, ""},
		"snippet":            {with(func(v *Revisit) { v.TextKind = "search_snippet" }), read, TextNotComparable, ReasonSavedSnippet},
		"no text":            {Revisit{}, read, TextNotComparable, ReasonNoSavedText},
		"unknown kind":       {with(func(v *Revisit) { v.TextKind = "unknown" }), read, TextNotComparable, ReasonSavedKindUnknown},
		"no digest":          {with(func(v *Revisit) { v.TextSHA256 = "" }), read, TextNotComparable, ReasonSavedDigest},
		"old unrecorded":     {with(func(v *Revisit) { v.Reader = "" }), read, TextNotComparable, ReasonReaderUnknown},
		"hosted saved":       {with(func(v *Revisit) { v.Reader = "firecrawl" }), read, TextNotComparable, ReasonReaderUnknown},
		"liteparse revisit":  {with(func(v *Revisit) { v.Reader = "liteparse" }), agent.Finding{Content: text, Reader: "liteparse"}, TextNotComparable, ReasonReaderUnknown},
		"direct-pdf revisit": {with(func(v *Revisit) { v.Reader = "direct-pdf/1" }), agent.Finding{Content: text, Reader: "direct-pdf/1"}, TextNotComparable, ReasonReaderUnknown},
		"firecrawl fallback": {page, agent.Finding{Content: text, Reader: "firecrawl"}, TextNotComparable, ReasonReaderUnknown},
		"exa fallback":       {page, agent.Finding{Content: text, Reader: "exa/contents"}, TextNotComparable, ReasonReaderUnknown},
		"tavily fallback":    {page, agent.Finding{Content: text, Reader: "tavily/extract"}, TextNotComparable, ReasonReaderUnknown},
		"new unrecorded":     {page, agent.Finding{Content: text}, TextNotComparable, ReasonReaderUnknown},
		"other version":      {with(func(v *Revisit) { v.Reader = "direct/2" }), read, TextNotComparable, ReasonReaderDiffers},
	} {
		var out RevisitOutcome
		compareText(&out, c.v, c.f)
		if out.Text != c.text || out.TextReason != c.reason {
			t.Errorf("%s: %q %q, want %q %q", name, out.Text, out.TextReason, c.text, c.reason)
		}
	}
}

// Two known readers were called "reader unknown" whenever either was not
// the built-in one: the line names both, and says unknown only when one is
// not recorded.
func TestATextNotComparedNamesItsReaders(t *testing.T) {
	saved := func(reader string) Revisit {
		return Revisit{TextKind: "page_text", TextSHA256: savedDigest("x"), Reader: reader}
	}
	for name, c := range map[string]struct {
		v    Revisit
		now  string
		want string
	}{
		"both known":    {saved("firecrawl"), "liteparse", ": not compared: saved by firecrawl, read now by liteparse; only two reads by the built-in page reader are compared"},
		"one built in":  {saved("direct/3"), "firecrawl", ": not compared: saved by built-in page reader (direct/3), read now by firecrawl; only two reads by the built-in page reader are compared"},
		"other version": {saved("direct/2"), "direct/3", ": not compared: saved by built-in page reader (direct/2), read now by built-in page reader (direct/3); only two reads by the same version of the built-in page reader are compared"},
		"saved unknown": {saved(""), "liteparse", ": not compared with the saved capture (reader unknown)"},
		"new unknown":   {saved("firecrawl"), "", ": not compared with the saved capture (reader unknown)"},
		"snippet":       {Revisit{TextKind: "search_snippet"}, "liteparse", ": not compared with the saved capture (saved snippet)"},
		"control bytes": {saved("fire\x1b[2Jcrawl"), "liteparse", ": not compared: saved by fire[2Jcrawl, read now by liteparse; only two reads by the built-in page reader are compared"},
	} {
		var out RevisitOutcome
		compareText(&out, c.v, agent.Finding{Content: "x", Reader: c.now})
		if got := textLine(out); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The earlier run's digest is of the text as its .json kept it, where
// invalid UTF-8 is written as U+FFFD: a page read again unchanged, with
// such bytes in it, read as differing.
func TestAPageWithInvalidUTF8ComparesAsSaved(t *testing.T) {
	raw := "caf\xe9 au lait"
	b, _ := json.Marshal(map[string]string{"p": raw})
	var saved map[string]string
	_ = json.Unmarshal(b, &saved)
	sum := sha256.Sum256([]byte(saved["p"]))
	var out RevisitOutcome
	compareText(&out, Revisit{TextKind: "page_text", TextSHA256: hex.EncodeToString(sum[:]), Reader: "direct/1"}, agent.Finding{Content: raw, Reader: "direct/1"})
	if out.Text != TextSame {
		t.Errorf("text %q, want the same", out.Text)
	}
}

// A page's saved text, its status and its reader are one finding's: a page
// found twice under one URL, a snippet first and then read in full, kept
// the snippet's status beside the full text's.
func TestAPagesSavedTextKeepsItsReader(t *testing.T) {
	u := "https://ice.example/flow"
	res := &agent.ResearchResult{Findings: []agent.Finding{
		{URL: u, Title: "Flow", Status: "degraded", Content: "snippet"},
		{URL: u, Title: "Flow", Status: "ok", Content: "the page", Reader: "direct/1"},
	}}
	pages, _ := passages(res)
	cits := citations(res, "")
	if pages[u] != "the page" || len(cits) != 1 || cits[0].Status != "ok" || cits[0].Reader != "direct/1" {
		t.Errorf("pages %q, citations %+v", pages[u], cits)
	}
	// Two full readings of one URL: the fact-check's governance and the
	// export check quotes against the same one.
	twice := []agent.Finding{{URL: u, Status: "ok", Content: "first reading"}, {URL: u, Status: "ok", Content: "second reading"}}
	if pages, _ := passages(&agent.ResearchResult{Findings: twice}); pages[u] != "first reading" || !fetchedPages(twice)[tools.CanonicalURL(u)].locate("first reading") {
		t.Errorf("export kept %q; governance and export must check one reading", pages[u])
	}
	merged := mergeFindings([]agent.Finding{{URL: u, Status: "degraded", Content: "snippet"}, {URL: u + "/", Status: "ok", Content: "the page", Reader: "direct/1"}})
	if len(merged) != 1 || merged[0].Reader != "direct/1" {
		t.Errorf("merged %+v, want the reader with the text it read", merged)
	}
}

// A plan file's account of the saved text is input like any other: a kind
// it cannot be, a digest that is no SHA-256, a reader that is no name.
func TestAPlanFilesSavedTextIsChecked(t *testing.T) {
	base := Revisit{ID: "a1.x", URL: "https://ice.example/a"}
	for name, f := range map[string]func(*Revisit){
		"kind":   func(v *Revisit) { v.TextKind = "html" },
		"digest": func(v *Revisit) { v.TextSHA256 = "abc" },
		"reader": func(v *Revisit) { v.Reader = "direct/1\nnext" },
	} {
		v := base
		f(&v)
		if _, err := checkedRevisits([]Revisit{v}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	v := base
	v.TextKind, v.TextSHA256, v.Reader = "page_text", strings.Repeat("AB", 32), "direct/1"
	got, err := checkedRevisits([]Revisit{v})
	if err != nil || got[0].TextSHA256 != strings.Repeat("ab", 32) {
		t.Errorf("a well-formed one: %+v (%v), want its digest lower-cased", got, err)
	}
}

// Revisiting a PDF (liteparse) or a page read via hosted-scraper fallback
// records ReadURL on redirects and reports not_comparable (reader_unknown),
// while a static HTML revisit in the same run still compares under direct/1.
func TestRevisitPDFAndFallbackOutcomesKeepDirectDiffing(t *testing.T) {
	htmlText := "Glaciers move by basal sliding."
	pdfText := "PDF specification text."
	fbText := "JS rendered content."
	topics := []agent.SubTopic{{ID: "1", Name: "Flow", Query: "q a"}}
	plan := newTestPlan("quick", topics)
	plan.MaxSources = 8
	plan.Revisit = []Revisit{
		{ID: "a1.1", URL: "https://docs.example/static", TextKind: "page_text", TextSHA256: savedDigest(htmlText), Reader: "direct/1"},
		{ID: "a1.2", URL: "https://docs.example/spec.pdf", TextKind: "page_text", TextSHA256: savedDigest(pdfText), Reader: "liteparse"},
		{ID: "a1.3", URL: "https://docs.example/app", TextKind: "page_text", TextSHA256: savedDigest(fbText), Reader: "direct/1"},
	}
	fa := &revisitingAssistant{
		fakeAssistant: fakeAssistant{
			planTopics: topics,
			findings:   map[string][]agent.Finding{"q a": {{Query: "q a", URL: "https://search.example/1", Title: "S1", Content: "s"}}},
			signals:    map[string][]agent.SourceSignal{"q a": {{URL: "https://search.example/1", Domain: "search.example", Status: "ok"}}},
		},
		pages: map[string]agent.Finding{
			"https://docs.example/static":   {URL: "https://docs.example/static", Title: "Static", Content: htmlText, Reader: "direct/1"},
			"https://docs.example/spec.pdf": {URL: "https://docs.example/spec.pdf", Title: "Spec", Content: pdfText, Reader: "liteparse"},
			"https://docs.example/app":      {URL: "https://www.docs.example/app", Title: "App", Content: fbText, Reader: "firecrawl"},
		},
	}
	d := NewDriver(fa, &MultiSink{}, nil, 2)
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	outs := d.Revisits()
	if len(outs) != 3 {
		t.Fatalf("got %d revisit outcomes, want 3: %+v", len(outs), outs)
	}
	if outs[0].Outcome != RevisitRead || outs[0].Text != TextSame || outs[0].TextReason != "" {
		t.Errorf("static HTML revisit = %+v, want read/same", outs[0])
	}
	if outs[1].Outcome != RevisitRead || outs[1].Text != TextNotComparable || outs[1].TextReason != ReasonReaderUnknown {
		t.Errorf("PDF revisit = %+v, want read/not_comparable/reader_unknown", outs[1])
	}
	if outs[2].Outcome != RevisitRead || outs[2].ReadURL != "https://www.docs.example/app" || outs[2].Text != TextNotComparable || outs[2].TextReason != ReasonReaderUnknown {
		t.Errorf("fallback revisit = %+v, want read with ReadURL and not_comparable/reader_unknown", outs[2])
	}
	checkReaders(t, outs, "direct/1 direct/1", "liteparse liteparse", "firecrawl direct/1")
}

// checkReaders holds each outcome to "<read now by> <saved by>".
func checkReaders(t *testing.T, outs []RevisitOutcome, want ...string) {
	t.Helper()
	for i, w := range want {
		if got := outs[i].Reader + " " + outs[i].SavedReader; got != w {
			t.Errorf("revisit %d readers now and saved = %q, want %q", i, got, w)
		}
	}
}
