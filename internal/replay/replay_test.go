package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// live is a minimal assistant: it counts searches and answers every model
// phase with a fixed value.
type live struct{ searches int }

func (l *live) Clarify(context.Context, string) ([]agent.Question, error) { return nil, nil }

func (l *live) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{SubTopics: []agent.SubTopic{{ID: "1", Name: "Alpha", Query: "alpha query"}}}, nil
}
func (l *live) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	l.searches++
	if q == "broken" {
		return nil, errors.New("engine down")
	}
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: q, URL: "https://a.example", Content: "page text"}}}, nil
}
func (l *live) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return []agent.FollowUpQuery{{Query: "the live model's own follow-up"}}, nil
}
func (l *live) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "live answer", FollowUp: []string{"the live model's own follow-up"}}, nil
}
func (l *live) FactCheck(context.Context, string) (*agent.FactCheckResult, error) {
	return &agent.FactCheckResult{}, nil
}
func (l *live) Summarize(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "r"}, nil
}
func (l *live) Answer(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "a"}, nil
}

// replacing is live with a Replacer that counts its calls.
type replacing struct {
	live
	replaced int
}

func (r *replacing) ReplaceUnread(_ context.Context, q string, _ []agent.SourceSignal) (*agent.ResearchDetail, error) {
	r.replaced++
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: q, URL: "https://copy.example", Content: "open copy"}}}, nil
}

func (l *live) SetSourceBudget(int)           {}
func (l *live) SkipSources(func(string) bool) {}
func (l *live) SetProgress(func(string))      {}
func (l *live) TokensUsed() int               { return 0 }

func TestReplayServesTheRecordedEvidenceAndCallsTheModelLive(t *testing.T) {
	ctx := context.Background()
	rec := Record(&live{}, "q", "deep", 4)
	_, _ = rec.Plan(ctx, "q", agent.Breadth{Max: 4}, nil)
	_, _ = rec.ResearchDetail(ctx, "alpha query", []string{"alpha"})
	_, _ = rec.ResearchDetail(ctx, "broken", nil)
	_, _ = rec.Analyze(ctx, "analyze prompt")
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}

	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Mode != "deep" || tr.Sources != 4 || len(tr.Phases) != 1 || tr.Phases[0].Prompt != "analyze prompt" {
		t.Errorf("trace = %+v", tr)
	}
	fresh := &live{}
	p := Play(fresh, tr)
	if plan, _ := p.Plan(ctx, "ignored", agent.Breadth{Max: 9}, nil); len(plan.SubTopics) != 1 || plan.SubTopics[0].Query != "alpha query" {
		t.Errorf("plan = %+v, want the recorded one", plan)
	}
	det, err := p.ResearchDetail(ctx, "alpha query", nil)
	if err != nil || det.Findings[0].Content != "page text" {
		t.Errorf("recorded search = %+v, %v", det, err)
	}
	if _, err := p.ResearchDetail(ctx, "broken", nil); err == nil {
		t.Error("a search that failed in the recorded run succeeded in the replay")
	}
	if _, err := p.ResearchDetail(ctx, "a new follow-up", nil); err == nil {
		t.Error("a query the recorded run never issued was answered")
	}
	if fresh.searches != 0 {
		t.Errorf("the replay searched live %d times", fresh.searches)
	}
	if a, _ := p.Analyze(ctx, "x"); a.Answer != "live answer" {
		t.Errorf("analyze = %+v, want the live model's", a)
	}
}

// A live follow-up call words its own searches, which the recorded run never
// made; serving the recorded ones keeps the replay on the same evidence. A
// trace from before the follow-up call holds them in its first analysis, and
// a query the recorded run never searched is not served from either.
func TestReplaySearchesTheRecordedFollowUps(t *testing.T) {
	searched := []Search{{Query: "recorded follow-up"}}
	for name, phases := range map[string][]Phase{
		"follow-up call": {{Name: "follow-ups", Output: json.RawMessage(
			`[{"name":"Settles it","query":"recorded follow-up"},{"query":"never searched"}]`)}},
		"older trace": {{Name: "analyze", Output: json.RawMessage(
			`{"follow_up":["recorded follow-up","never searched"],"follow_up_names":{"recorded follow-up":"Settles it"}}`)}},
	} {
		p := Play(&live{}, &Trace{Question: "q", Plan: []agent.SubTopic{{ID: "1"}}, Searches: searched, Phases: phases})
		qs, err := p.FollowUps(context.Background(), "p")
		if err != nil || len(qs) != 1 || !reflect.DeepEqual(qs[0], agent.FollowUpQuery{Name: "Settles it", Query: "recorded follow-up"}) {
			t.Errorf("%s: follow-ups = %+v (%v), want the one recorded and searched", name, qs, err)
		}
	}
}

// The Driver trims a follow-up and clips it to the search length before
// searching, so the recorded search is not always the query the call gave:
// matched exactly, a long follow-up was dropped from the replay and its
// evidence with it. A planned search that only begins the same words is not
// taken for one.
func TestReplayFindsFollowUpsTheDriverClipped(t *testing.T) {
	long := "go 1.23 range over func iterator benchmark versus a hand-written loop on amd64 with inlining and escape analysis"
	clipped := "go 1.23 range over func iterator benchmark versus a hand-written loop on amd64 with inlining and"
	tr := &Trace{Question: "q", Plan: []agent.SubTopic{{ID: "1"}},
		Searches: []Search{{Query: clipped}, {Query: "spaced follow-up"}, {Query: "go iterators", Terms: []string{"go", "iter"}}},
		Phases: []Phase{{Name: "follow-ups", Output: json.RawMessage(
			`[{"query":"` + long + `"},{"query":"  spaced follow-up "},{"query":"go iterators in depth"}]`)}}}
	qs, _ := Play(&live{}, tr).FollowUps(context.Background(), "p")
	if len(qs) != 2 || qs[0].Query != long || strings.TrimSpace(qs[1].Query) != "spaced follow-up" {
		t.Errorf("follow-ups = %+v, want the clipped and the spaced one, not the planned search's prefix", qs)
	}
}

// The recorder keeps the follow-up call, so a replay of the trace searches
// what the run searched.
func TestRecorderKeepsTheFollowUps(t *testing.T) {
	r := Record(&live{}, "q", "quick", 0)
	if _, err := r.FollowUps(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if got := recordedFollowUps(&r.trace); len(got) != 1 || got[0].Query != "the live model's own follow-up" {
		t.Errorf("recorded follow-ups = %+v", got)
	}
}

// A page that several searches returned was stored once per search, which
// made the page text most of a trace several times over. Text is stored once
// per page; a second, different text for the same URL (the snippet one time,
// the scraped page another) is kept apart rather than merged into the first.
func TestTraceStoresEachPageTextOnce(t *testing.T) {
	page := "Pricing page. " + strings.Repeat("pricing table ", 500)
	found := func(content string) *agent.ResearchDetail {
		return &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example/pricing", Content: content}}}
	}
	rec := Record(&live{}, "q", "standard", 0)
	rec.trace.Plan = []agent.SubTopic{{ID: "1"}}
	rec.trace.Searches = []Search{
		{Query: "one", Result: found(page)}, {Query: "two", Result: found(page)}, {Query: "three", Result: found("a snippet")},
	}
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if n := strings.Count(string(raw), "Pricing page."); n != 1 {
		t.Errorf("the page text is in the trace %d times, want once", n)
	}
	if rec.trace.Searches[0].Result.Findings[0].Content != page {
		t.Error("writing the trace emptied the run's own findings")
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{page, page, "a snippet"} {
		if got := tr.Searches[i].Result.Findings[0].Content; got != want {
			t.Errorf("search %d restored %d bytes, want %d", i, len(got), len(want))
		}
	}
}

// The Driver edits the analysis it gets back; a trace that kept a pointer
// recorded those edits as the model's own output.
func TestTraceRecordsThePhaseOutputAsReturned(t *testing.T) {
	rec := Record(&live{}, "q", "standard", 0)
	rec.trace.Plan = []agent.SubTopic{{ID: "1"}}
	a, _ := rec.Analyze(context.Background(), "p")
	a.Answer = "edited after the phase returned"
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, _ := Load(path)
	var got agent.Analysis
	if err := json.Unmarshal(tr.Phases[0].Output, &got); err != nil || got.Answer != "live answer" {
		t.Errorf("recorded answer = %q (%v), want the model's", got.Answer, err)
	}
}

// Sub-topics had no JSON tags, so traces spell their keys "ID" and "Name".
// The tags made them lowercase; a trace written before must still load.
func TestTraceWithCapitalizedSubTopicKeysLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.trace.json")
	old := `{"version":1,"question":"q","plan":[{"ID":"1","Name":"Alpha","Query":"alpha q","Terms":["a"]}]}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := tr.Plan[0]; got.ID != "1" || got.Name != "Alpha" || got.Query != "alpha q" || len(got.Terms) != 1 {
		t.Errorf("plan = %+v, want the capitalized keys read", got)
	}
}

// A run killed mid-way lost everything it had searched: the trace was written
// once, at the end. A checkpoint is saved after each step from the plan on,
// and a search cut short by a cancel, which returns what it had fetched and
// no error, is saved as unfinished so a resume does it again.
func TestCheckpointIsSavedAsTheRunGoes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.partial.json")
	rec := Record(&live{}, "q", "standard", 0)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	if _, err := rec.ResearchDetail(context.Background(), "before the plan", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("a checkpoint with no plan was saved; there is nothing to resume yet")
	}
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Alpha"}}, PlanSettings{Mode: "deep", Sources: 5})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = rec.ResearchDetail(cancelled, "cut short", nil)

	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Mode != "deep" || tr.Sources != 5 || len(tr.Searches) != 2 {
		t.Fatalf("checkpoint = %+v, want the plan at deep/5 and both searches", tr)
	}
	if tr.Searches[0].Error != "" || tr.Searches[0].Result.Findings[0].Content != "page text" {
		t.Errorf("the finished search was not kept whole: %+v", tr.Searches[0])
	}
	if tr.Searches[1].Error == "" {
		t.Error("a search cut short by a cancel was saved as finished")
	}
	if err := rec.Discard(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("Discard left the checkpoint")
	}
}

// A resume serves what the interrupted run finished and searches the rest:
// the searches it never made and the ones that failed, often the failure
// being recovered from.
func TestResumeSearchesOnlyWhatIsMissing(t *testing.T) {
	l := &live{}
	r := Resume(l, &Trace{Searches: []Search{
		{Query: "done", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://kept.example"}}}},
		{Query: "failed", Error: "search server down"},
	}})
	got, err := r.ResearchDetail(context.Background(), "done", nil)
	if err != nil || l.searches != 0 || got.Findings[0].URL != "https://kept.example" {
		t.Errorf("a finished search was not served from the checkpoint: %v, %d live searches", err, l.searches)
	}
	for _, q := range []string{"failed", "never made"} {
		if _, err := r.ResearchDetail(context.Background(), q, nil); err != nil {
			t.Fatal(err)
		}
	}
	if l.searches != 2 {
		t.Errorf("live searches = %d, want the failed one and the one never made", l.searches)
	}
}

// A resumed run recorded from nothing: its first save, the plan, wrote over
// the checkpoint, and a second stop lost every search the first run had
// made. Seeded, the checkpoint keeps them, and a search the resume serves
// again is not recorded twice.
func TestResumedRecordingKeepsTheSavedSearches(t *testing.T) {
	saved := &Trace{Question: "q", Mode: "deep", Plan: []agent.SubTopic{{ID: "1", Name: "Alpha"}}, Searches: []Search{
		{Query: "done", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://kept.example", Content: "kept"}}}},
		{Query: "failed", Error: "down"},
	}}
	path := filepath.Join(t.TempDir(), "q.partial.json")
	l := &live{}
	rec := Record(Resume(l, saved), "q", "standard", 0)
	defer rec.Close()
	rec.Seed(saved)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	rec.SetPlan(saved.Plan, PlanSettings{Mode: "deep"})
	if _, err := rec.ResearchDetail(context.Background(), "done", nil); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Searches) != 1 || tr.Searches[0].Query != "done" || tr.Searches[0].Result.Findings[0].Content != "kept" {
		t.Errorf("checkpoint searches = %+v, want the saved one once, the failed one left to redo", tr.Searches)
	}
	if l.searches != 0 {
		t.Errorf("the saved search was searched again live %d times", l.searches)
	}
}

// scopingLive is live with a search that can be confined to a domain list.
type scopingLive struct {
	live
	scoped []string
}

func (s *scopingLive) CheckDomains(_ context.Context, d []string) ([]agent.DomainCheck, error) {
	return []agent.DomainCheck{{Domain: d[0], Status: "ok"}}, nil
}
func (s *scopingLive) ScopeTo(d []string) { s.scoped = d }

// The wrappers embed an interface, which does not promote the scoping
// methods; without forwarding, a recorded or resumed run would refuse its
// --domains. A replay searches nothing and is not a scoper at all.
func TestWrappersForwardScopingButAPlayerHasNone(t *testing.T) {
	ctx := context.Background()
	inner := &scopingLive{}
	for name, a := range map[string]agent.Assistant{
		"recorder": Record(inner, "q", "quick", 0),
		"resumer":  Resume(inner, &Trace{}),
	} {
		sc, ok := a.(agent.SourceScoper)
		if !ok {
			t.Fatalf("%s is not a SourceScoper", name)
		}
		if got, err := sc.CheckDomains(ctx, []string{"go.dev"}); err != nil || got[0].Domain != "go.dev" {
			t.Errorf("%s: CheckDomains = %v, %v", name, got, err)
		}
		inner.scoped = nil
		sc.ScopeTo([]string{"go.dev"})
		if len(inner.scoped) != 1 {
			t.Errorf("%s: ScopeTo did not reach the live assistant", name)
		}
	}
	if _, err := Record(&live{}, "q", "quick", 0).CheckDomains(ctx, []string{"go.dev"}); !errors.Is(err, agent.ErrNoScopedSearch) {
		t.Errorf("recorder over an unscoped search: err = %v, want ErrNoScopedSearch", err)
	}
	if _, ok := any(Play(inner, &Trace{})).(agent.SourceScoper); ok {
		t.Error("a Player claims to scope a search it never makes")
	}
}

// progressLive has the channels the live views are fed from.
type progressLive struct {
	live
	set []string
}

func (p *progressLive) SetStatus(func(string))                 { p.set = append(p.set, "status") }
func (p *progressLive) SetThinking(func(string, string, bool)) { p.set = append(p.set, "thinking") }
func (p *progressLive) SetUsage(func(int))                     { p.set = append(p.set, "usage") }
func (p *progressLive) SetCalls(func(string, agent.CallState)) { p.set = append(p.set, "calls") }

// Every run is recorded for its checkpoint, so a channel the wrappers do not
// forward is one no run has: the token total stood still from the research to
// the end, and the fact-check's calls read "waiting" until each was done.
func TestWrappersForwardEveryProgressChannel(t *testing.T) {
	a, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1", OpenAIModel: "m"})
	if err != nil {
		t.Fatal(err)
	}
	inner := &progressLive{}
	for name, w := range map[string]agent.Assistant{
		"recorder": Record(inner, "q", "quick", 0),
		"resumer":  Resume(inner, &Trace{}),
		"player":   Play(inner, &Trace{}),
	} {
		for i := range reflect.TypeOf(a).NumMethod() {
			m := reflect.TypeOf(a).Method(i).Name
			if _, ok := reflect.TypeOf(w).MethodByName(m); strings.HasPrefix(m, "Set") && !ok {
				t.Errorf("%s does not forward %s", name, m)
			}
		}
		inner.set = nil
		w.(interface{ SetStatus(func(string)) }).SetStatus(nil)
		w.(interface {
			SetThinking(func(string, string, bool))
		}).SetThinking(nil)
		w.(interface{ SetUsage(func(int)) }).SetUsage(nil)
		w.(interface {
			SetCalls(func(string, agent.CallState))
		}).SetCalls(nil)
		if want := []string{"status", "thinking", "usage", "calls"}; !slices.Equal(inner.set, want) {
			t.Errorf("%s reached %q, want %q", name, inner.set, want)
		}
	}
}

// The trace keeps the question the run planned and searched with, not the one
// typed: its fallback queries are built from it, and a question typed over
// two lines made every one of them a query the replay had never seen.
func TestTraceKeepsThePlannedQuestion(t *testing.T) {
	rec := Record(&live{}, "cloud\nstorage", "quick", 0)
	_, _ = rec.Plan(context.Background(), "cloud storage", agent.Breadth{Max: 3}, nil)
	if rec.trace.Question != "cloud storage" {
		t.Errorf("trace question = %q, want the planned %q", rec.trace.Question, "cloud storage")
	}
}

// A run with the follow-up round off, stopped and resumed, asked for a
// follow-up round the run it continued never made: the checkpoint and the
// seeded recording both keep the setting.
func TestCheckpointKeepsTheFollowUpSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.partial.json")
	rec := Record(&live{}, "q", "standard", 0)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	brief := agent.ReportSpec{Format: "brief", Words: 200}
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Alpha"}}, PlanSettings{Mode: "quick", NoFollowUps: true, Scope: "narrow", Report: brief})
	rec.Close()
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !tr.NoFollowUps || tr.Scope != "narrow" || tr.Report != brief {
		t.Fatalf("checkpoint lost the follow-up setting, the scope or the report shape: %v %q %+v", tr.NoFollowUps, tr.Scope, tr.Report)
	}
	again := Record(&live{}, "q", "standard", 0)
	defer again.Close()
	again.Seed(tr)
	again.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	again.save()
	if tr, err = Load(path); err != nil || !tr.NoFollowUps || tr.Scope != "narrow" || tr.Report != brief {
		t.Errorf("a resumed recording dropped the setting: %+v, %v", tr, err)
	}
}

// A replay runs the conflict round its trace made, with its setting; a trace
// from before the round has none.
func TestTraceKeepsTheConflictRound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.partial.json")
	rec := Record(&live{}, "q", "deep", 0)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Alpha"}}, PlanSettings{Mode: "deep", ResolveConflicts: "on"})
	round := []agent.FollowUpQuery{{Name: "Primary", Query: "alpha datasheet", Claims: []string{"c1"}}}
	rec.SetConflictRound(round)
	rec.save()
	rec.Close()
	tr, err := Load(path)
	if err != nil || tr.ResolveConflicts != "on" || !reflect.DeepEqual(tr.ConflictRound, round) {
		t.Fatalf("trace = %q %+v, %v", tr.ResolveConflicts, tr.ConflictRound, err)
	}
	if got := Play(&live{}, tr).RecordedConflictRound(); !reflect.DeepEqual(got, round) {
		t.Errorf("replayed round = %+v", got)
	}
	if got := Play(&live{}, &Trace{}).RecordedConflictRound(); got != nil {
		t.Errorf("a trace with none gave %+v", got)
	}
}

// A conflict search and its replacement are served on replay and resume as
// themselves, never as an earlier search of the same query, nor it as them.
func TestConflictSearchesAreKeptApart(t *testing.T) {
	ctx, conflict := t.Context(), agent.ForConflicts(t.Context())
	page := func(u string) *agent.ResearchDetail {
		return &agent.ResearchDetail{Findings: []agent.Finding{{URL: u}}}
	}
	unread := []agent.SourceSignal{{URL: "https://walled.example"}}
	replaces := []string{"https://walled.example"}
	first, firstRep, second, secondRep := page("https://a.example"), page("https://b.example"), page("https://c.example"), page("https://d.example")
	tr := &Trace{Question: "q", Searches: []Search{{Query: "q", Result: first}, {Query: "q", Replaces: replaces, Result: firstRep},
		{Query: "q", Result: second, Conflict: true}, {Query: "q", Replaces: replaces, Result: secondRep, Conflict: true}}}
	for name, a := range map[string]interface {
		agent.Assistant
		agent.Replacer
	}{"replay": Play(&live{}, tr), "resume": Resume(&live{}, tr)} {
		det, _ := a.ResearchDetail(ctx, "q", nil)
		rep, _ := a.ReplaceUnread(ctx, "q", unread)
		cdet, _ := a.ResearchDetail(conflict, "q", nil)
		crep, _ := a.ReplaceUnread(conflict, "q", unread)
		if det != first || rep != firstRep || cdet != second || crep != secondRep {
			t.Errorf("%s served %+v, %+v, %+v, %+v", name, det, rep, cdet, crep)
		}
	}
	// One the recorded run made only before the round.
	tr.Searches = tr.Searches[:2]
	if det, err := Play(&live{}, tr).ResearchDetail(conflict, "q", nil); err == nil {
		t.Errorf("replay served the earlier search: %+v", det)
	}
	l := &live{}
	if _, err := Resume(l, tr).ResearchDetail(conflict, "q", nil); err != nil || l.searches != 1 {
		t.Errorf("resume made %d live searches (%v), want the conflict search made", l.searches, err)
	}
}

// The reading a run was planned for is part of its plan: a resumed run, or a
// replay, that lost it would analyse the evidence for a question read
// another way.
func TestCheckpointKeepsTheClarifications(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.partial.json")
	rec := Record(&live{}, "q", "standard", 0)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	qs := []agent.Question{{ID: "q1", Text: "Which market?", Options: []string{"US", "EU"}}}
	answers := []agent.Clarification{{Question: "Which market?", Answer: "EU"}}
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "Alpha"}}, PlanSettings{Mode: "quick", Questions: qs, Answers: answers})
	rec.Close()
	again := Record(&live{}, "q", "standard", 0)
	defer again.Close()
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Seed(tr)
	again.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	again.save()
	if tr, err = Load(path); err != nil || len(tr.Questions) != 1 || len(tr.Clarifications) != 1 || tr.Clarifications[0] != answers[0] {
		t.Errorf("a resumed recording dropped the reading: %+v, %v", tr, err)
	}
}

// An instant run's checkpoint says it is instant, through a second stop
// too, and its answer call is recorded beside the searches: a resumed run
// that lost the bit would end in the analysis and check it never asked for.
func TestCheckpointKeepsInstant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.partial.json")
	rec := Record(&live{}, "q", "quick", 2)
	rec.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "q", Query: "q"}}, PlanSettings{Mode: "quick", Sources: 2, Instant: true})
	if _, err := rec.Answer(context.Background(), "prompt"); err != nil {
		t.Fatal(err)
	}
	rec.Close()
	tr, err := Load(path)
	if err != nil || !tr.Instant {
		t.Fatalf("checkpoint = %+v, %v; want instant", tr, err)
	}
	again := Record(&live{}, "q", "quick", 2)
	defer again.Close()
	again.Seed(tr)
	again.Checkpoint(path, func(err error) { t.Errorf("save failed: %v", err) })
	again.save()
	if tr, err = Load(path); err != nil || !tr.Instant {
		t.Errorf("a resumed recording dropped instant: %+v, %v", tr, err)
	}
	if got := rec.trace.Phases; len(got) != 1 || got[0].Name != "answer" {
		t.Errorf("phases = %+v, want the answer call", got)
	}
}

// A search entry with a query and neither result nor error loaded, and the
// replay served it as a nil result the driver dereferenced: a panic.
func TestTraceSearchWithoutResultOrErrorIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.trace.json")
	bad := `{"version":1,"question":"q","plan":[{"id":"1","name":"A","query":"q"}],"searches":[{"query":"q","terms":["a"]}]}`
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "no result or error") {
		t.Errorf("Load = %v, want the bare search refused", err)
	}
	p := Play(&live{}, &Trace{Question: "q", Searches: []Search{{Query: "q"}}})
	if det, err := p.ResearchDetail(context.Background(), "q", nil); err == nil {
		t.Errorf("ResearchDetail = %v, nil; want an error", det)
	}
}

// The recorder keeps a query's failures and its first success, and replay
// served the first entry: a search the run recovered from failed the replay.
func TestReplayServesTheSuccessAfterAFailure(t *testing.T) {
	ok := &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example"}}}
	p := Play(&live{}, &Trace{Question: "q", Searches: []Search{{Query: "q", Error: "rate limited"}, {Query: "q", Result: ok}}})
	if det, err := p.ResearchDetail(context.Background(), "q", nil); err != nil || det != ok {
		t.Errorf("ResearchDetail = %v, %v; want the recorded success", det, err)
	}
}

// Searches were told apart by their query alone: two sub-topics sending one
// query with different terms were served the first one's evidence.
func TestSearchesWithTheSameQueryAndOtherTermsAreKeptApart(t *testing.T) {
	a := &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example"}}}
	b := &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://b.example"}}}
	tr := &Trace{Question: "q", Searches: []Search{{Query: "q", Terms: []string{"x"}, Result: a}, {Query: "q", Terms: []string{"y"}, Result: b}}}
	if det, _ := Play(&live{}, tr).ResearchDetail(context.Background(), "q", []string{"y"}); det != b {
		t.Error("replay served the other terms' search")
	}
	if det, _ := Resume(&live{}, tr).ResearchDetail(context.Background(), "q", []string{"y"}); det != b {
		t.Error("resume served the other terms' search")
	}
	rec := Record(&live{}, "q", "quick", 3)
	_, _ = rec.ResearchDetail(context.Background(), "q", []string{"x"})
	_, _ = rec.ResearchDetail(context.Background(), "q", []string{"y"})
	if n := len(rec.trace.Searches); n != 2 {
		t.Errorf("recorded %d searches, want both", n)
	}
}

// A trace keeps the planner's headline, so a replayed or resumed run is
// titled as the run it reproduces.
func TestTraceKeepsThePlanTitle(t *testing.T) {
	r := Record(&live{}, "q", "quick", 0)
	r.SetPlan([]agent.SubTopic{{ID: "1"}}, PlanSettings{Title: "Headline"})
	out, err := Play(&live{}, &r.trace).Plan(context.Background(), "q", agent.Breadth{}, nil)
	if err != nil || out.Title != "Headline" {
		t.Errorf("replayed plan title %q (%v), want the recorded one", out.Title, err)
	}
	seeded := Record(&live{}, "q", "quick", 0)
	seeded.Seed(&r.trace)
	if seeded.trace.Title != "Headline" {
		t.Errorf("a resumed recording lost the title")
	}
}

// A replacement for unread pages is evidence the run held, so a replay serves
// it as recorded, apart from the query's own search, and a resume does not
// ask for it again. One the recorded run never asked for is nothing.
func TestReplacementsAreRecordedAndServedApart(t *testing.T) {
	ctx := context.Background()
	unread := []agent.SourceSignal{{URL: "https://walled.example/paper", Status: "unverified", Code: "403"}}
	rec := Record(&replacing{}, "q", "standard", 4)
	_, _ = rec.Plan(ctx, "q", agent.Breadth{Max: 4}, nil)
	_, _ = rec.ResearchDetail(ctx, "alpha query", nil)
	_, _ = rec.ReplaceUnread(ctx, "alpha query", unread)
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	fresh := &replacing{}
	p := Play(fresh, tr)
	if det, err := p.ResearchDetail(ctx, "alpha query", nil); err != nil || det.Findings[0].Content != "page text" {
		t.Errorf("the query's own search = %+v, %v, want it, not the replacement", det, err)
	}
	if det, _ := p.ReplaceUnread(ctx, "alpha query", unread); det == nil || det.Findings[0].Content != "open copy" {
		t.Errorf("replacement = %+v, want the recorded one", det)
	}
	if det, err := p.ReplaceUnread(ctx, "never replaced", unread); det != nil || err != nil {
		t.Errorf("unrecorded replacement = %+v, %v, want nothing", det, err)
	}
	if fresh.replaced != 0 {
		t.Errorf("the replay asked live %d times", fresh.replaced)
	}
	r := Resume(fresh, tr)
	if det, _ := r.ReplaceUnread(ctx, "alpha query", unread); det == nil || fresh.replaced != 0 {
		t.Errorf("a resume asked again for a recorded replacement")
	}
}

// revisiting is live with a Revisiter that counts its reads and answers
// each URL as outcomes says: "" a read, else that signal code.
type revisiting struct {
	live
	reads    map[string]int
	outcomes map[string]string
}

func (r *revisiting) Revisit(_ context.Context, question, url string) (*agent.ResearchDetail, error) {
	if r.reads == nil {
		r.reads = map[string]int{}
	}
	r.reads[url]++
	if code := r.outcomes[url]; code != "" {
		return &agent.ResearchDetail{Signals: []agent.SourceSignal{{URL: url, Status: "dropped", Code: code}}}, nil
	}
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: question, URL: url, Title: url, Content: "live text of " + url}},
		Signals: []agent.SourceSignal{{URL: url, Status: "ok"}}}, nil
}

// revisitTrace records three revisits, a read, a page gone and one that
// timed out, and loads the trace back.
func revisitTrace(t *testing.T) *Trace {
	t.Helper()
	ctx := context.Background()
	src := &revisiting{outcomes: map[string]string{"https://gone.example": "404", "https://slow.example": "scrape_failed"}}
	rec := Record(src, "q", "deep", 4)
	_, _ = rec.Plan(ctx, "q", agent.Breadth{Max: 4}, nil)
	for _, u := range []string{"https://a.example/p", "https://gone.example", "https://slow.example"} {
		if _, err := rec.Revisit(ctx, "q", u); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// A revisit is recorded with its page and outcome: a replay serves it
// without reading, and fails on one the recorded run never made rather
// than reading it live.
func TestRevisitsAreReplayedUnread(t *testing.T) {
	ctx := context.Background()
	replayed := &revisiting{}
	p := Play(replayed, revisitTrace(t))
	det, err := p.Revisit(ctx, "q", "https://a.example/p")
	if err != nil || len(det.Findings) != 1 || det.Findings[0].Content != "live text of https://a.example/p" {
		t.Errorf("replayed read = %+v (%v)", det, err)
	}
	if det, err := p.Revisit(ctx, "q", "https://gone.example"); err != nil || det.Signals[0].Code != "404" {
		t.Errorf("replayed gone page = %+v (%v)", det, err)
	}
	if _, err := p.Revisit(ctx, "q", "https://never.example"); err == nil {
		t.Error("a revisit the recorded run never made was served")
	}
	if len(replayed.reads) != 0 {
		t.Errorf("the replay read pages: %v", replayed.reads)
	}
	// A revisit is no query's search.
	if _, err := p.ResearchDetail(ctx, "https://a.example/p", nil); err == nil {
		t.Error("a revisit was served as a search of its URL")
	}
}

// A resume keeps a read and a page gone for good, and reads again one
// that timed out.
func TestRevisitsResumeOnlyWhatMayPass(t *testing.T) {
	resumed := &revisiting{}
	r := Resume(resumed, revisitTrace(t))
	for _, u := range []string{"https://a.example/p", "https://gone.example", "https://slow.example"} {
		if _, err := r.Revisit(context.Background(), "q", u); err != nil {
			t.Fatal(err)
		}
	}
	if len(resumed.reads) != 1 || resumed.reads["https://slow.example"] != 1 {
		t.Errorf("resume read %v, want only the page that timed out", resumed.reads)
	}
}

// A revisit that timed out and was read on resume kept its first record:
// the checkpoint still said it timed out, so a second resume read it
// again, and a replay served the failure.
func TestARetriedRevisitIsRecordedThroughTwoResumes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	first := Record(&revisiting{outcomes: map[string]string{"https://slow.example": "scrape_failed"}}, "q", "deep", 4)
	_, _ = first.Plan(ctx, "q", agent.Breadth{Max: 4}, nil)
	_, _ = first.Revisit(ctx, "q", "https://slow.example")
	cp := filepath.Join(dir, "a.partial.json")
	if err := first.Write(cp); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		tr, err := Load(cp)
		if err != nil {
			t.Fatal(err)
		}
		live := &revisiting{}
		rec := Record(Resume(live, tr), "q", "deep", 4)
		rec.Seed(tr)
		if _, err := rec.Revisit(ctx, "q", "https://slow.example"); err != nil {
			t.Fatal(err)
		}
		if err := rec.Write(cp); err != nil {
			t.Fatal(err)
		}
	}
	tr, err := Load(cp)
	if err != nil {
		t.Fatal(err)
	}
	det, err := Play(&revisiting{}, tr).Revisit(ctx, "q", "https://slow.example")
	if err != nil || len(det.Findings) != 1 {
		t.Errorf("replayed after two resumes: %+v (%v), want the page read on resume", det, err)
	}
}

// A trace keeps each stage as the run measured it, every field: the run's
// .json and the trace are compared against each other elsewhere, which a
// field dropped from both would pass.
func TestTraceKeepsEveryStageField(t *testing.T) {
	reasoning, cached := int64(900), int64(12000)
	stages := []agent.StageStats{{Name: "Fact-Check", WallMS: 5200, ModelCalls: 8, Attempts: 10, Retries: 2, RateLimited: 2,
		QueuedMS: 2100, CallMS: 31000, InputTokens: 41000, OutputTokens: 6200, ReasoningTokens: &reasoning,
		CachedTokens: &cached, WastedTokens: 3100, Searches: 4, SearchRateLimited: 1, SearchQueuedMS: 800,
		LimitMin: 2, LimitMax: 8}}
	r := Record(nil, "q", "standard", 3)
	r.trace.Plan = []agent.SubTopic{{ID: "1"}}
	r.SetStages(stages)
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := r.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tr.Stages, stages) {
		t.Errorf("trace stages %+v, want %+v", tr.Stages, stages)
	}
}

// Legacy instant checkpoints stored the single question search with empty
// terms. Resuming with derived terms must reuse that saved search without
// repeating a live search, while checked runs keep exact (query, terms)
// matching.
func TestResumeReusesLegacyInstantSearchWithoutTerms(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	saved := &agent.ResearchDetail{Findings: []agent.Finding{{
		Query: q, Title: "Borealis specs", URL: "https://aero.example/borealis",
		Content: "The Borealis cargo glider carries a 900 kg payload.",
	}}}
	terms := []string{"payload", "capacity", "Borealis", "cargo", "glider"}

	liveInstant := &live{}
	ri := Resume(liveInstant, &Trace{
		Question: q, Instant: true,
		Searches: []Search{{Query: q, Result: saved}},
	})
	got, err := ri.ResearchDetail(context.Background(), q, terms)
	if err != nil || liveInstant.searches != 0 || len(got.Findings) != 1 || got.Findings[0].URL != "https://aero.example/borealis" {
		t.Fatalf("legacy instant resume: err=%v live=%d findings=%+v; want saved result with 0 live searches", err, liveInstant.searches, got)
	}

	liveChecked := &live{}
	rc := Resume(liveChecked, &Trace{
		Question: q, Instant: false,
		Searches: []Search{{Query: q, Result: saved}},
	})
	if _, err := rc.ResearchDetail(context.Background(), q, terms); err != nil {
		t.Fatal(err)
	}
	if liveChecked.searches != 1 {
		t.Errorf("checked resume live searches = %d, want 1 (exact terms mismatch must go live)", liveChecked.searches)
	}
}

// linking is live that reads linked pages.
type linking struct {
	live
	reads int
}

func (l *linking) ReadPage(_ context.Context, focus, url string) (*agent.ResearchDetail, error) {
	l.reads++
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: focus, URL: url, Content: "linked text",
			Links: []agent.PageLink{{URL: "https://a.example/next", Text: "next"}}}},
		Signals: []agent.SourceSignal{{URL: url, Status: "ok"}},
	}, nil
}

func (l *linking) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return []agent.FollowUpQuery{{Name: "Read it", URL: "https://a.example/linked", About: "limits"}}, nil
}

// A follow-up's linked read is served from the trace to a replay and a
// resume, with the page's links, and neither reads it again.
func TestRecordedLinkedReadsReplayAndResume(t *testing.T) {
	ctx := context.Background()
	rec := Record(&linking{}, "q", "deep", 4)
	_, _ = rec.Plan(ctx, "q", agent.Breadth{Max: 4}, nil)
	_, _ = rec.FollowUps(ctx, "p")
	_, _ = rec.ReadPage(ctx, "limits", "https://a.example/linked")
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	fresh := &linking{}
	p := Play(fresh, tr)
	qs, _ := p.FollowUps(ctx, "p")
	if len(qs) != 1 || qs[0].URL != "https://a.example/linked" || qs[0].About != "limits" {
		t.Fatalf("replayed follow-ups = %+v", qs)
	}
	if got := p.RecordedReads(); len(got) != 1 || got[0] != "https://a.example/linked" {
		t.Fatalf("recorded reads = %q", got)
	}
	for name, r := range map[string]agent.PageReader{"replay": p, "resume": Resume(fresh, tr)} {
		det, err := r.ReadPage(ctx, "limits", "https://a.example/linked")
		if err != nil || det.Findings[0].Content != "linked text" || len(det.Findings[0].Links) != 1 {
			t.Errorf("%s: %+v, %v", name, det, err)
		}
	}
	if _, err := p.ReadPage(ctx, "", "https://a.example/other"); err == nil {
		t.Error("a page the recorded run never read was answered")
	}
	if _, err := p.ResearchDetail(ctx, "https://a.example/linked", nil); err == nil {
		t.Error("a linked read was served as a search")
	}
	if fresh.reads != 0 {
		t.Errorf("read live %d times", fresh.reads)
	}
}

// paging answers each search with the next page of its results, as a search
// does that skips the pages the run has already read.
type paging struct {
	live
	n int
}

func (p *paging) page() *agent.ResearchDetail {
	p.n++
	return &agent.ResearchDetail{Findings: []agent.Finding{{URL: fmt.Sprintf("https://lamps.example/%d", p.n), Content: "text"}}}
}

func (p *paging) ResearchDetail(context.Context, string, []string) (*agent.ResearchDetail, error) {
	return p.page(), nil
}

func (p *paging) ReplaceUnread(context.Context, string, []agent.SourceSignal) (*agent.ResearchDetail, error) {
	return p.page(), nil
}

// Two sub-topics that sent one query read different pages of it. The second
// one's were dropped from the trace, and a replay gave both the first's.
func TestOneQueryOfTwoTopicsKeepsBothResults(t *testing.T) {
	unread := []agent.SourceSignal{{URL: "https://lamps.example/shut"}}
	ask := func(a agent.Assistant, topic string) (urls []string) {
		t.Helper()
		ctx := agent.WithTopic(context.Background(), topic)
		det, err := a.ResearchDetail(ctx, "aurora lamp", []string{"lamp"})
		if err != nil {
			t.Fatal(err)
		}
		rep, err := a.(agent.Replacer).ReplaceUnread(ctx, "aurora lamp", unread)
		if err != nil || rep == nil {
			t.Fatalf("replacement %v, %v", rep, err)
		}
		return []string{det.Findings[0].URL, rep.Findings[0].URL}
	}
	rec := Record(&paging{}, "q", "quick", 1)
	rec.SetPlan([]agent.SubTopic{{ID: "1", Name: "a"}, {ID: "2", Name: "b"}}, PlanSettings{Mode: "quick"})
	want := map[string][]string{"1": ask(rec, "1"), "2": ask(rec, "2")}
	path := filepath.Join(t.TempDir(), "t.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]agent.Assistant{"replay": Play(&live{}, tr), "resume": Resume(&live{}, tr)} {
		// The second first: which pages a topic gets is not a matter of order.
		for _, topic := range []string{"2", "1"} {
			if got := ask(a, topic); !slices.Equal(got, want[topic]) {
				t.Errorf("%s of topic %s = %v, want %v", name, topic, got, want[topic])
			}
		}
	}
	// A resumed run is served these again, and must not record them twice.
	again := Record(Resume(&live{}, tr), "q", "quick", 1)
	again.Seed(tr)
	ask(again, "1")
	ask(again, "2")
	if n := len(again.trace.Searches); n != 4 {
		t.Errorf("the resumed trace holds %d searches, want 4", n)
	}
}
