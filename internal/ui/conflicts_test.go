package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

const (
	kilnClaim = "The Zorblax kiln holds 40 pots."
	kilnRival = "The Zorblax kiln holds 30 pots."
	kilnSheet = "https://zorblax.example/datasheet"
)

// kilnRun is an assistant whose one claim the fact-check contradicts, and
// whose conflict round judges it by judge.
type kilnRun struct {
	*fakeAssistant
	searches []agent.FollowUpQuery
	chooseBy error
	judge    func() (*agent.FactCheckResult, error)
	spent    agent.Spending
	recheck  bool

	followPrompts, conflictPrompts, checkPrompts []string
	searched                                     []string
	recorded                                     []agent.FollowUpQuery

	mu sync.Mutex // topics search at the same time
}

func (k *kilnRun) Spending() agent.Spending { return k.spent }
func (k *kilnRun) Rechecks() bool           { return k.recheck }

func (k *kilnRun) SetConflictRound(qs []agent.FollowUpQuery) { k.recorded = qs }

func (k *kilnRun) FollowUps(ctx context.Context, p string) ([]agent.FollowUpQuery, error) {
	if !agent.IsForConflicts(ctx) {
		k.followPrompts = append(k.followPrompts, p)
		return nil, nil
	}
	k.conflictPrompts = append(k.conflictPrompts, p)
	return k.searches, k.chooseBy
}

func (k *kilnRun) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	k.mu.Lock()
	k.searched = append(k.searched, q)
	k.mu.Unlock()
	page := func(url, text string) *agent.ResearchDetail {
		return &agent.ResearchDetail{Findings: []agent.Finding{{Query: q, Title: "Kiln", URL: url, Content: text}},
			Signals: []agent.SourceSignal{{URL: url, Domain: "kiln.example", Status: "ok"}}}
	}
	switch q {
	case "kiln review":
		return page("https://one.example/a", kilnClaim), nil
	case "kiln forum":
		det := page("https://two.example/b", kilnRival)
		det.Findings = append(det.Findings, agent.Finding{Query: q, URL: "https://wall.example/x"})
		det.Signals = append(det.Signals, agent.SourceSignal{URL: "https://wall.example/x", Domain: "wall.example", Status: "dropped", Code: "403"})
		return det, nil
	case "zorblax datasheet", "zorblax manual":
		return page(kilnSheet, "Datasheet. Capacity: the Zorblax kiln holds 40 pots."), nil
	}
	return &agent.ResearchDetail{}, nil
}

func (k *kilnRun) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "a", Confidence: "high",
		Claims:      []agent.Claim{{ID: "c1", Text: kilnClaim, Sources: []string{"https://one.example/a"}}},
		Conclusions: []agent.Recommendation{{Statement: kilnClaim, Claims: []string{"c1"}}}}, nil
}

func (k *kilnRun) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	switch {
	case strings.HasPrefix(p, "An earlier check found"):
		k.checkPrompts = append(k.checkPrompts, p)
		return k.judge()
	case isContradictionSweepPrompt(p):
		return &agent.FactCheckResult{}, nil
	case strings.HasPrefix(p, "Judge only whether"):
		return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: true, Reason: "same"}}}, nil
	case strings.HasPrefix(p, "A first check"):
		return judged(statusContradicted, "https://two.example/b", kilnRival)()
	}
	return judged(statusContradicted, "https://two.example/b", kilnRival)()
}

// judged is a fact-check of c1 with one quote.
func judged(status, source, quote string) func() (*agent.FactCheckResult, error) {
	return func() (*agent.FactCheckResult, error) {
		return &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: status, Reason: "says " + status,
			Evidence: []agent.Evidence{{Source: source, Quote: quote}}}}}, nil
	}
}

var sheetSearch = agent.FollowUpQuery{Name: "Rated capacity", Query: "zorblax datasheet", Claims: []string{"c1"}}

func newKilnRun(qs ...agent.FollowUpQuery) *kilnRun {
	return &kilnRun{fakeAssistant: &fakeAssistant{}, searches: qs, judge: judged(statusSupported, kilnSheet, "the Zorblax kiln holds 40 pots")}
}

func runKiln(t *testing.T, ctx context.Context, a agent.Assistant, setting string, change func(*Driver)) (*Driver, *agent.ResearchResult, *MultiSink) {
	t.Helper()
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	if change != nil {
		change(d)
	}
	plan := newTestPlan("deep", []agent.SubTopic{{ID: "1", Name: "Reviews", Query: "kiln review", Terms: []string{"kiln", "review"}},
		{ID: "2", Name: "Forums", Query: "kiln forum", Terms: []string{"kiln", "forum"}}})
	plan.Question, plan.ResolveConflicts, plan.MaxSources = "How many pots does the Zorblax kiln hold?", setting, 2
	res, err := d.Run(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	return d, res, sink
}

// A contradiction a primary source settles leaves a supported claim, which
// cites that source, a conclusion that passes, and the lineage of both.
func TestConflictRoundSettlesAContradiction(t *testing.T) {
	k := newKilnRun(sheetSearch)
	d, res, _ := runKiln(t, t.Context(), k, "", nil)
	c := res.Analysis.Claims[0]
	if c.Status != statusSupported || !slices.Contains(c.Sources, kilnSheet) || res.Analysis.Conclusions[0].Blocked != "" {
		t.Errorf("claim %+v, conclusion %+v", c, res.Analysis.Conclusions[0])
	}
	if len(k.conflictPrompts) != 1 || len(k.checkPrompts) != 1 {
		t.Fatalf("%d choosing and %d judging calls, want one of each", len(k.conflictPrompts), len(k.checkPrompts))
	}
	wantLineage(t, d.conflicts)
	if len(k.recorded) != 1 || k.recorded[0].Query != "zorblax datasheet" {
		t.Errorf("recorded for a replay: %+v", k.recorded)
	}
	// Both sides and the new page reach the judge.
	for _, want := range []string{kilnClaim, kilnRival, "Datasheet. Capacity", "c1: " + kilnSheet} {
		if !strings.Contains(unmarked.Replace(k.checkPrompts[0]), want) {
			t.Errorf("no %q in the judge's prompt:\n%s", want, k.checkPrompts[0])
		}
	}
}

const trackedSheet = kilnSheet + "?srsltid=abc"

// trackedKiln is a kilnRun whose datasheet is found under an address with a
// tracking parameter, which its judge leaves out, and whose report call fails
// with err.
type trackedKiln struct {
	*kilnRun
	err error
}

func (k *trackedKiln) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	det, err := k.kilnRun.ResearchDetail(ctx, q, terms)
	if q == sheetSearch.Query {
		det.Findings[0].URL, det.Signals[0].URL = trackedSheet, trackedSheet
	}
	return det, err
}

func (k *trackedKiln) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	a, err := k.kilnRun.Analyze(ctx, p)
	a.Claims[0].Option, a.Claims[0].Criterion = "Zorblax", "Capacity"
	return a, err
}

func (k *trackedKiln) Summarize(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "## Why it matters\n\nSize decides."}, k.err
}

// The claim took the page that settled it under the judge's address, which the
// run's citations do not have: the report linked to a page the run never
// listed, and the fallback printed no quote.
func TestConflictRoundCitesThePageAsSaved(t *testing.T) {
	for _, tc := range []struct {
		spec ReportSpec
		err  error
		want string
	}{
		{ReportSpec{}, errors.New("timeout"), "[zorblax.example](" + trackedSheet + "): “the Zorblax kiln holds 40 pots”"},
		{ReportSpec{Format: "table", Columns: "Capacity"}, nil, "[zorblax.example](" + trackedSheet + ")"},
	} {
		plan := newTestPlan("deep", []agent.SubTopic{{ID: "1", Name: "Reviews", Query: "kiln review", Terms: []string{"kiln", "review"}}})
		plan.Question, plan.ResolveConflicts, plan.MaxSources, plan.Report = "How many pots does the Zorblax kiln hold?", "on", 2, tc.spec
		plan.SubTopics = append(plan.SubTopics, agent.SubTopic{ID: "2", Name: "Forums", Query: "kiln forum", Terms: []string{"kiln", "forum"}})
		m := savedPlan(t, &trackedKiln{newKilnRun(sheetSearch), tc.err}, plan)
		if c := m.Analysis.Claims[0]; c.Status != statusSupported || !slices.Contains(c.Sources, trackedSheet) || slices.Contains(c.Sources, kilnSheet) {
			t.Errorf("claim = %+v", c)
		}
		if !strings.Contains(m.Report, tc.want) || strings.Contains(m.Report, kilnSheet+")") {
			t.Errorf("no %q, or the judge's address, in:\n%s", tc.want, m.Report)
		}
		if i := slices.IndexFunc(m.Citations, func(c MetaCitation) bool { return c.URL == trackedSheet }); i < 0 || !m.Citations[i].Cited {
			t.Errorf("the datasheet is not a cited source: %+v", m.Citations)
		}
		if tc.spec.Columns != "" {
			assertSheetInTable(t, m)
		}
	}
}

func assertSheetInTable(t *testing.T, m *Meta) {
	t.Helper()
	row := m.Table.Rows[0]
	if !slices.Contains(row.Sources, trackedSheet) || !slices.Contains(row.Cells[0].Values[0].Sources, trackedSheet) {
		t.Errorf("row = %+v", row)
	}
	if data, err := tableCSV(m); err != nil || !strings.Contains(string(data), trackedSheet) {
		t.Errorf("%v:\n%s", err, data)
	}
}

// wantLineage checks a round that settled c1 with the datasheet search.
func wantLineage(t *testing.T, r *ConflictRound) {
	t.Helper()
	if r == nil || len(r.Claims) != 1 || len(r.Searches) != 1 {
		t.Fatalf("lineage = %+v", r)
	}
	if got := r.Claims[0]; got.Claim != "c1" || got.Before != statusContradicted || got.After != statusSupported || !got.Rejudged ||
		!slices.Equal(got.Searches, []string{"x1"}) {
		t.Errorf("claim lineage = %+v", got)
	}
	if got := r.Searches[0]; got.ID != "x1" || got.Query != "zorblax datasheet" || !slices.Equal(got.Claims, []string{"c1"}) ||
		!slices.Equal(got.Pages, []string{kilnSheet}) {
		t.Errorf("search lineage = %+v", got)
	}
}

// The round never grows: two searches of one query each, whatever the call
// names, and none after them although the claim is still contradicted.
func TestConflictRoundIsCapped(t *testing.T) {
	var qs []agent.FollowUpQuery
	for i := range 6 {
		qs = append(qs, agent.FollowUpQuery{Name: "Search", Query: fmt.Sprintf("kiln spec %d", i), URL: "https://evil.example/"})
	}
	qs = slices.Insert(qs, 1, qs[0]) // a repeat takes no place
	qs[0] = sheetSearch
	k := newKilnRun(qs...)
	k.judge = judged(statusContradicted, "https://two.example/b", kilnRival)
	d, _, _ := runKiln(t, t.Context(), k, "on", nil)
	if n := len(k.conflictPrompts); n != 1 {
		t.Errorf("%d rounds, want 1", n)
	}
	var made []string
	for _, q := range k.searched {
		if q == "zorblax datasheet" || strings.HasPrefix(q, "kiln spec") {
			made = append(made, q)
		}
	}
	slices.Sort(made)
	if !slices.Equal(made, []string{"kiln spec 0", "zorblax datasheet"}) {
		t.Errorf("searches = %q", made)
	}
	// With one claim contested, a search that names none is for it.
	if s := d.conflicts.Searches[1]; !slices.Equal(s.Claims, []string{"c1"}) {
		t.Errorf("unlinked search = %+v", s)
	}
	if c := d.conflicts.Claims[0]; c.After != statusContradicted || !c.Rejudged {
		t.Errorf("claim = %+v", c)
	}
}

// twoClaims is a round's input: c1 and c2 disputed on the pages they cite,
// the datasheet held as a search snippet alone.
func twoClaims() (*agent.Analysis, *agent.FactCheckResult, []agent.Finding) {
	const holds, fires = "The Zorblax kiln holds 40 pots.", "The Zorblax kiln fires at 900 degrees."
	findings := []agent.Finding{{URL: "https://one.example/a", Query: "kiln review", Content: holds + " " + fires, Status: "ok"},
		{URL: kilnSheet, Query: "kiln review", Content: "Zorblax datasheet", Status: "degraded"}}
	a := &agent.Analysis{}
	fc := &agent.FactCheckResult{}
	for i, text := range []string{holds, fires} {
		id := fmt.Sprintf("c%d", i+1)
		a.Claims = append(a.Claims, agent.Claim{ID: id, Text: text, Sources: []string{"https://one.example/a"}})
		fc.Verdicts = append(fc.Verdicts, agent.Verdict{ID: id, Status: statusDisputed, Reason: "sources differ"})
	}
	return a, fc, findings
}

func resolveTwo(k *kilnRun) (*ConflictRound, *agent.FactCheckResult) {
	a, fc, findings := twoClaims()
	d := NewDriver(k, &MultiSink{}, nil, 1)
	d.resolveConflicts(context.Background(), &Plan{Question: "q", ResolveConflicts: "on"}, a, fc, findings, fetchedPages(findings))
	return d.conflicts, fc
}

// Both searches found the page the run had only a snippet of. Merged twice,
// it kept one search's query: the other was recorded as finding nothing, and
// its claim was not judged again.
func TestConflictSearchesSharingAPageBothFindIt(t *testing.T) {
	k := newKilnRun(agent.FollowUpQuery{Query: "zorblax datasheet", Claims: []string{"c1"}}, agent.FollowUpQuery{Query: "zorblax manual", Claims: []string{"c2"}})
	k.judge = func() (*agent.FactCheckResult, error) {
		ev := []agent.Evidence{{Source: kilnSheet, Quote: "the Zorblax kiln holds 40 pots"}}
		return &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: statusSupported, Evidence: ev}, {ID: "c2", Status: statusSupported, Evidence: ev}}}, nil
	}
	r, _ := resolveTwo(k)
	for _, s := range r.Searches {
		if !slices.Equal(s.Pages, []string{kilnSheet}) {
			t.Errorf("search %q found %q, want the datasheet", s.Query, s.Pages)
		}
	}
	for _, c := range r.Claims {
		if !c.Rejudged {
			t.Errorf("claim %s was not judged again: %s", c.Claim, c.Note)
		}
	}
}

// A claim judged on a page's snippet is judged again once the page is read:
// known by its URL alone, it was called no new page. One read in full before
// is still none.
func TestConflictRoundJudgesAgainAPageItHadOnlyASnippetOf(t *testing.T) {
	for _, tc := range []struct {
		status string
		again  bool
	}{{"degraded", true}, {"ok", false}} {
		k := newKilnRun(sheetSearch)
		a, fc, findings := twoClaims()
		findings[1].Status = tc.status
		a.Claims[0].Sources = []string{kilnSheet}
		d := NewDriver(k, &MultiSink{}, nil, 1)
		d.resolveConflicts(t.Context(), &Plan{Question: "q", ResolveConflicts: "on"}, a, fc, findings, fetchedPages(findings))
		c := d.conflicts.claim("c1")
		if c.Rejudged != tc.again || (c.Note == "its searches found no new page") == tc.again || (len(k.checkPrompts) == 1) != tc.again {
			t.Fatalf("held %s: %+v after %d checks", tc.status, c, len(k.checkPrompts))
		}
		if tc.again && !strings.Contains(k.checkPrompts[0], "Datasheet. Capacity") {
			t.Errorf("the judge was not given the page:\n%s", k.checkPrompts[0])
		}
	}
}

// repeatedSearch answers "kiln forum" once, with a page no claim cites, and
// then with again.
type repeatedSearch struct {
	*kilnRun
	again func() (*agent.ResearchDetail, error)
}

func (r *repeatedSearch) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	r.mu.Lock()
	repeat := slices.Contains(r.searched, q)
	r.mu.Unlock()
	det, err := r.kilnRun.ResearchDetail(ctx, q, terms)
	if repeat {
		return r.again()
	}
	return det, err
}

// A conflict search that repeats an earlier query is credited only with what
// it returned itself: matched by query, one that failed had the earlier
// search's pages in the audit, and had the claim judged again on them.
func TestRepeatedConflictSearchHasOnlyItsOwnPages(t *testing.T) {
	const uncited = "https://three.example/c"
	for name, tc := range map[string]struct {
		again func() (*agent.ResearchDetail, error)
		pages []string
	}{
		"failed":  {func() (*agent.ResearchDetail, error) { return nil, errors.New("timed out") }, nil},
		"nothing": {func() (*agent.ResearchDetail, error) { return &agent.ResearchDetail{}, nil }, nil},
		"known": {func() (*agent.ResearchDetail, error) {
			return &agent.ResearchDetail{Known: []agent.SkippedSource{{URL: uncited}}}, nil
		}, []string{uncited}},
	} {
		t.Run(name, func(t *testing.T) {
			k := &repeatedSearch{newKilnRun(agent.FollowUpQuery{Query: "kiln forum", Claims: []string{"c1"}}), tc.again}
			k.searched = []string{"kiln forum"}
			a, fc, findings := twoClaims()
			findings = append(findings, agent.Finding{URL: uncited, Query: "kiln forum", Content: kilnClaim, Status: "ok"})
			d := NewDriver(k, &MultiSink{}, nil, 1)
			d.resolveConflicts(t.Context(), &Plan{Question: "q", ResolveConflicts: "on"}, a, fc, findings, fetchedPages(findings))
			if got := d.conflicts.Searches[0].Pages; !slices.Equal(got, tc.pages) {
				t.Errorf("pages = %q, want %q", got, tc.pages)
			}
			if judged := len(k.checkPrompts) > 0; judged != (tc.pages != nil) {
				t.Errorf("judged again: %v, lineage %+v", judged, d.conflicts.Claims[0])
			}
		})
	}
}

// followedUp is a repeatedSearch whose follow-up round makes the search the
// conflict round then repeats.
type followedUp struct{ *repeatedSearch }

func (f *followedUp) FollowUps(ctx context.Context, p string) ([]agent.FollowUpQuery, error) {
	if !agent.IsForConflicts(ctx) {
		return []agent.FollowUpQuery{{Name: "Datasheet", Query: sheetSearch.Query}}, nil
	}
	return f.repeatedSearch.FollowUps(ctx, p)
}

// A trace told searches apart by their query, so a replay served a conflict
// search that failed the follow-up's success, and one that found nothing was
// not recorded at all: the audit credited both with the follow-up's page, and
// the claim was judged again on it.
func TestReplayKeepsARepeatedConflictSearchApart(t *testing.T) {
	for name, again := range map[string]func() (*agent.ResearchDetail, error){
		"failed":  func() (*agent.ResearchDetail, error) { return nil, errors.New("timed out") },
		"nothing": func() (*agent.ResearchDetail, error) { return &agent.ResearchDetail{}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			check := func(run string, d *Driver, k *kilnRun) {
				t.Helper()
				if d.conflicts == nil || len(d.conflicts.Searches) != 1 || len(d.conflicts.Searches[0].Pages) != 0 || len(k.checkPrompts) != 0 {
					t.Errorf("%s: lineage %+v after %d checks", run, d.conflicts, len(k.checkPrompts))
				}
			}
			k := newKilnRun(sheetSearch)
			rec := replay.Record(&followedUp{&repeatedSearch{k, again}}, "q", "deep", 0)
			rec.SetPlan([]SubTopic{{ID: "1", Name: "Reviews"}}, replay.PlanSettings{Mode: "deep"}) // as the CLI does
			d, _, _ := runKiln(t, t.Context(), rec, "on", nil)
			check("live", d, k)
			path := filepath.Join(t.TempDir(), "q.trace.json")
			if err := rec.Write(path); err != nil {
				t.Fatal(err)
			}
			tr, err := replay.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			k = newKilnRun()
			d, res, _ := runKiln(t, t.Context(), replay.Record(replay.Play(k, tr), "q", "deep", 0), "on", nil)
			check("replay", d, k)
			if !slices.ContainsFunc(res.Findings, func(f agent.Finding) bool { return f.URL == kilnSheet }) {
				t.Error("the replay lost the follow-up's page")
			}
		})
	}
}

// A model that follows the follow-up format gives its searches no claim IDs.
// Given to every claim, one claim's search changed another's verdict and was
// recorded as made for it.
func TestConflictSearchesNeedTheirClaims(t *testing.T) {
	k := newKilnRun(agent.FollowUpQuery{Query: "zorblax manual"}, agent.FollowUpQuery{Query: "kiln forum", Claims: []string{"c9"}}, sheetSearch)
	r, _ := resolveTwo(k)
	if !slices.Equal(k.searched, []string{"zorblax datasheet"}) || len(r.Searches) != 1 || !slices.Equal(r.Searches[0].Claims, []string{"c1"}) {
		t.Errorf("searched %q, lineage %+v", k.searched, r.Searches)
	}
	if c := r.claim("c2"); len(c.Searches) != 0 || c.Rejudged || c.Note != "no search was made for it" {
		t.Errorf("c2 = %+v", c)
	}
	k = newKilnRun(agent.FollowUpQuery{Query: "zorblax manual"}, agent.FollowUpQuery{Query: "zorblax datasheet"})
	r, fc := resolveTwo(k)
	if len(k.searched)+len(k.checkPrompts) != 0 || !strings.Contains(r.Skipped, "none said which contradicted claim it is for") {
		t.Errorf("searched %q, skipped %q", k.searched, r.Skipped)
	}
	for _, v := range fc.Verdicts {
		if v.Status != statusDisputed {
			t.Errorf("%s = %s, want the earlier verdict", v.ID, v.Status)
		}
	}
}

// refusedPages is a scraper every page refuses, counting them.
type refusedPages struct{ n atomic.Int32 }

func (r *refusedPages) Name() string { return "refused" }
func (r *refusedPages) ScrapeURL(context.Context, string) (*tools.ScrapedContent, error) {
	r.n.Add(1)
	return nil, errors.New("scrape failed: status 403")
}

// walledRun is a run with web search off whose suggested pages are all
// refused: named by the first call, three more by each replacement.
type walledRun struct {
	*kilnRun
	named, asked int
	pages        refusedPages
}

func (w *walledRun) read(ctx context.Context, site string, n int) *agent.ResearchDetail {
	st := &tools.SearchTools{Scraper: &w.pages, MaxURLsPerQuery: 3}
	var urls []tools.SearchResult
	for i := range n {
		urls = append(urls, tools.SearchResult{URL: fmt.Sprintf("https://%s.example/%d", site, i)})
	}
	det := &agent.ResearchDetail{}
	for _, f := range st.Read(ctx, "q", urls).Findings {
		det.Findings = append(det.Findings, agent.Finding{URL: f.URL})
		det.Signals = append(det.Signals, agent.SourceSignal{URL: f.URL, Status: "unverified", Code: "403"})
	}
	return det
}

func (w *walledRun) ResearchDetail(ctx context.Context, _ string, _ []string) (*agent.ResearchDetail, error) {
	return w.read(ctx, "walled", w.named), nil
}

func (w *walledRun) ReplaceUnread(ctx context.Context, _ string, _ []agent.SourceSignal) (*agent.ResearchDetail, error) {
	w.asked++
	return w.read(ctx, "other", 3), nil
}

// With web search off, a conflict search whose three pages were refused read
// three replacements more: the allowance held each batch, not the search.
func TestConflictSearchFetchesAtMostItsAllowance(t *testing.T) {
	for _, tc := range []struct{ named, asked int }{{3, 0}, {2, 1}, {5, 0}} {
		w := &walledRun{kilnRun: newKilnRun(), named: tc.named}
		d := NewDriver(w, &MultiSink{}, nil, 1)
		d.research(t.Context(), &Plan{Question: "q", MaxSources: conflictSources, SubTopics: []SubTopic{{ID: "x1", Name: "N", Query: "q"}}})
		if n := int(w.pages.n.Load()); n != conflictSources || w.asked != tc.asked {
			t.Errorf("%d pages named: %d fetched and %d replacement calls, want %d and %d", tc.named, n, w.asked, conflictSources, tc.asked)
		}
	}
}

// Whatever the round's calls fail at, the earlier verdict stands and the
// lineage says why.
func TestConflictRoundKeepsTheEarlierVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		change     func(*kilnRun)
		note, skip string
	}{
		"failed check": {func(k *kilnRun) { k.judge = func() (*agent.FactCheckResult, error) { return nil, errors.New("down") } }, "the check failed: down", ""},
		"no verdict": {func(k *kilnRun) {
			k.judge = func() (*agent.FactCheckResult, error) { return &agent.FactCheckResult{}, nil }
		}, "gave no verdict", ""},
		"invented quote":               {func(k *kilnRun) { k.judge = judged(statusSupported, kilnSheet, "exactly forty pots fit") }, "not in the page it cites", ""},
		"partial, invented quote":      {func(k *kilnRun) { k.judge = judged(statusPartial, kilnSheet, "roughly forty") }, "found it partial, but a passage it quoted is not in the page it cites", ""},
		"insufficient, invented quote": {func(k *kilnRun) { k.judge = judged(statusInsufficient, kilnSheet, "roughly forty") }, "found it insufficient, but a passage it quoted is not in the page it cites", ""},
		"nothing found":                {func(k *kilnRun) { k.searches[0].Query = "nothing here" }, "found no new page", ""},
		"known page":                   {func(k *kilnRun) { k.searches[0].Query = "kiln forum" }, "found no new page", ""},
		"choice failed":                {func(k *kilnRun) { k.chooseBy, k.searches = errors.New("down"), nil }, "", "the searches were not chosen: down"},
		"none named":                   {func(k *kilnRun) { k.searches = nil }, "", "no search was named"},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKilnRun(sheetSearch)
			tc.change(k)
			d, res, _ := runKiln(t, t.Context(), k, "on", nil)
			c, r := res.Analysis.Claims[0], d.conflicts
			if c.Status != statusContradicted || r.Claims[0].After != statusContradicted || r.Claims[0].Rejudged {
				t.Errorf("claim %s, lineage %+v", c.Status, r.Claims[0])
			}
			if !strings.Contains(r.Claims[0].Note, tc.note) || !strings.Contains(r.Skipped, tc.skip) || (tc.skip == "") != (r.Skipped == "") {
				t.Errorf("note %q, skipped %q", r.Claims[0].Note, r.Skipped)
			}
		})
	}
}

// A downgrade need not quote: that the pages settle nothing has no passage.
func TestConflictRoundTakesADowngradeWithNoQuote(t *testing.T) {
	for _, status := range []string{statusPartial, statusInsufficient} {
		k := newKilnRun(sheetSearch)
		k.judge = func() (*agent.FactCheckResult, error) {
			return &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: status, Reason: "r"}}}, nil
		}
		d, res, _ := runKiln(t, t.Context(), k, "on", nil)
		if c := res.Analysis.Claims[0]; c.Status != status || !d.conflicts.Claims[0].Rejudged {
			t.Errorf("claim %s, lineage %+v; want %s", c.Status, d.conflicts.Claims[0], status)
		}
	}
}

// bypassedRun is a kilnRun whose engine fails the first failed searches, with
// pages the model suggested loading in their place.
type bypassedRun struct {
	*kilnRun
	engine *tools.SearXNGClient
	failed int
}

func (b *bypassedRun) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	det, err := b.kilnRun.ResearchDetail(ctx, q, terms)
	b.mu.Lock()
	n := len(b.searched)
	b.mu.Unlock()
	if n <= b.failed {
		_, det.SearchErr = b.engine.Search(ctx, q)
		det.SearchStatus = tools.SearchStatus(det.SearchErr)
	}
	return det, err
}

// An engine that refused or could not be reached left no trace once suggested
// pages loaded, and the round spent its calls on asking it again. One that
// answered since is asked.
func TestConflictRoundSkippedWhenTheEngineIsOutBehindAFallback(t *testing.T) {
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	refusing, unreachable := newRefusedPool(t, 0).pool, tools.NewSearXNGClient(stopped.URL, 0)
	for _, tc := range []struct {
		engine *tools.SearXNGClient
		failed int
		want   string
	}{{refusing, 99, searchRefusing}, {refusing, 1, ""}, {unreachable, 99, searchUnreachable}, {unreachable, 1, ""}} {
		b := &bypassedRun{newKilnRun(sheetSearch), tc.engine, tc.failed}
		d, res, sink := runKiln(t, t.Context(), b, "on", nil)
		skipped := tc.want != ""
		if d.isSearchDown() {
			t.Error("a search with pages in its place counted as failed")
		}
		if d.conflicts.Skipped != tc.want || (len(b.conflictPrompts)+len(b.checkPrompts) == 0) != skipped {
			t.Errorf("%d failed: skipped %q after %d and %d calls, want %q", tc.failed, d.conflicts.Skipped, len(b.conflictPrompts), len(b.checkPrompts), tc.want)
		}
		if skipped && !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool { return strings.Contains(e.Detail, tc.want) }) {
			t.Errorf("the reader was not told %q", tc.want)
		}
		if skipped && res.Analysis.Claims[0].Status != statusContradicted {
			t.Errorf("claim = %s", res.Analysis.Claims[0].Status)
		}
	}
}

// stoppedRun is a run stopped during its analysis, whose searches failed with
// status or came back empty before suggested pages loaded in their place.
type stoppedRun struct {
	*kilnRun
	status string
	stop   context.CancelFunc
}

func (s *stoppedRun) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	det, err := s.kilnRun.ResearchDetail(ctx, q, terms)
	det.SearchStatus, det.SearchEmpty = s.status, s.status == ""
	return det, err
}

func (s *stoppedRun) Analyze(context.Context, string) (*agent.Analysis, error) {
	s.stop()
	return nil, context.Canceled
}

// The checkpoint kept the suggested pages and not how the search itself went,
// so a resumed run's prompts named the query and its pages and no failure.
func TestResumedDigestKeepsHowTheSearchesFailed(t *testing.T) {
	for status, want := range map[string]string{"rate-limited": "1 rate-limited", "": "1 empty"} {
		t.Run(want, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "q.trace.json")
			topics := []SubTopic{{ID: "1", Name: "Reviews", Query: "kiln review", Terms: []string{"kiln", "review"}}}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			rec := replay.Record(&stoppedRun{newKilnRun(), status, stop}, "q", "deep", 0)
			rec.Checkpoint(path, func(err error) { t.Error(err) })
			rec.SetPlan(topics, replay.PlanSettings{Mode: "deep"})
			if _, err := NewDriver(rec, &MultiSink{}, nil, 1).Run(ctx, newTestPlan("deep", topics)); err == nil {
				t.Fatal("the run was not stopped")
			}
			rec.Checkpoint("", nil) // lets the file go
			tr, err := replay.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			k := newKilnRun(sheetSearch)
			resumed := replay.Record(replay.Resume(k, tr), "q", "deep", 0)
			resumed.Seed(tr)
			runKiln(t, t.Context(), resumed, "on", nil)
			if slices.Contains(k.searched, "kiln review") || len(k.followPrompts) != 1 || len(k.conflictPrompts) != 1 {
				t.Fatalf("searched %q; %d follow-up and %d conflict prompts", k.searched, len(k.followPrompts), len(k.conflictPrompts))
			}
			for _, p := range []string{k.followPrompts[0], k.conflictPrompts[0]} {
				if !strings.Contains(unmarked.Replace(p), `- Reviews: 1 page read; tried: "kiln review"; failed: `+want+"\n") {
					t.Errorf("no %q in:\n%s", want, p)
				}
			}
		})
	}
}

// A search served from a checkpoint says how the engine was then: it neither
// ends an outage of this run nor starts one.
func TestServedSearchIsNoNewsOfTheEngine(t *testing.T) {
	served := &agent.ResearchDetail{SearchStatus: "rate-limited", Findings: []agent.Finding{{URL: "https://a.example/"}},
		Signals: []agent.SourceSignal{{Status: "ok"}}}
	d := NewDriver(&fakeAssistant{}, nil, nil, 1)
	d.noteSearch(d.beginSearch(), nil, served)
	if out := d.engineOutage(); out != "" {
		t.Errorf("outage %q from an earlier run's search", out)
	}
	d.engineOut = searchUnreachable
	d.noteSearch(d.beginSearch(), nil, served)
	if d.engineOutage() != searchUnreachable {
		t.Error("an earlier run's search ended the outage")
	}
}

// An answered search started before an engine outage does not clear it, while
// one started after it does immediately regardless of clock resolution.
func TestEngineOutageOrderingIsCausal(t *testing.T) {
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	_, err := tools.NewSearXNGClient(stopped.URL, 0).Search(t.Context(), "q")
	d := NewDriver(&fakeAssistant{}, nil, nil, 1)
	before := d.beginSearch()
	outage := d.beginSearch()
	d.noteSearch(outage, err, nil)
	d.noteSearch(before, nil, &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example/"}}})
	if d.engineOutage() != searchUnreachable {
		t.Errorf("engineOutage = %q, want %q after concurrent earlier search", d.engineOutage(), searchUnreachable)
	}
	d.noteSearch(d.beginSearch(), nil, &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example/"}}})
	if out := d.engineOutage(); out != "" {
		t.Errorf("engineOutage = %q, want cleared after subsequent answered search", out)
	}
}

// The round leaves a quarter of every cap to what comes after it.
func TestConflictRoundStopsShortOfTheCaps(t *testing.T) {
	soon, cancel := context.WithDeadline(t.Context(), time.Now().Add(5*time.Minute))
	defer cancel()
	tokens := func(n int64) func(*kilnRun) {
		return func(k *kilnRun) { k.spent = agent.Spending{Tokens: n, Budget: agent.Budget{MaxTokens: 1000}} }
	}
	cost := func(usd float64) func(*kilnRun) {
		return func(k *kilnRun) {
			k.spent = agent.Spending{CostUSD: usd, Priced: true, Budget: agent.Budget{MaxCostUSD: 1}}
		}
	}
	timeout := func(total time.Duration) func(*Driver) { return func(d *Driver) { d.runTimeout = total } }
	for name, tc := range map[string]struct {
		ctx    context.Context
		change func(*kilnRun)
		driver func(*Driver)
		want   string
	}{
		"tokens short": {t.Context(), tokens(751), nil, "less than 25% of max_tokens is left"},
		"tokens left":  {t.Context(), tokens(750), nil, ""},
		"cost short":   {t.Context(), cost(0.8), nil, "less than 25% of max_cost_usd is left"},
		"cost left":    {t.Context(), cost(0.5), nil, ""},
		"time short":   {soon, tokens(0), timeout(30 * time.Minute), "less than 25% of run_timeout is left"},
		"time left":    {soon, tokens(0), timeout(10 * time.Minute), ""},
		"search down":  {t.Context(), tokens(0), func(d *Driver) { d.searchDown, d.downSeq = true, ^uint64(0) }, "search is refusing queries (rate-limited or challenged)"},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKilnRun(sheetSearch)
			tc.change(k)
			d, _, sink := runKiln(t, tc.ctx, k, "on", tc.driver)
			if d.conflicts.Skipped != tc.want {
				t.Fatalf("skipped %q, want %q", d.conflicts.Skipped, tc.want)
			}
			if tc.want == "" {
				return
			}
			if len(k.conflictPrompts)+len(k.checkPrompts) != 0 || slices.Contains(k.searched, "zorblax datasheet") {
				t.Error("a skipped round still spent calls")
			}
			if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool { return strings.Contains(e.Detail, tc.want) }) {
				t.Error("the reader was not told why")
			}
		})
	}
}

func TestConflictRoundRunsOnlyWhereSet(t *testing.T) {
	for _, tc := range []struct {
		setting, mode string
		noFollowUps   bool
		want          bool
	}{
		{"", "deep", false, true}, {"", "deep", true, false}, {"", "standard", false, false}, {"", "quick", false, false},
		{"on", "quick", true, true}, {"on", ModeInstant, false, false}, {"off", "deep", false, false},
	} {
		if got := ConflictsRun(tc.setting, depthMode(tc.mode), tc.noFollowUps); got != tc.want {
			t.Errorf("ConflictsRun(%q, %s, %v) = %v", tc.setting, tc.mode, tc.noFollowUps, got)
		}
	}
	k := newKilnRun(sheetSearch)
	if d, _, _ := runKiln(t, t.Context(), k, "off", nil); d.conflicts != nil || len(k.conflictPrompts) != 0 {
		t.Errorf("off: %+v", d.conflicts)
	}
	// Partial and insufficient claims are not contradictions.
	k = newKilnRun(sheetSearch)
	a, fc, findings := recheckCase()
	fc.Verdicts = fc.Verdicts[1:2]
	d := NewDriver(k, &MultiSink{}, nil, 1)
	d.resolveConflicts(t.Context(), &Plan{ResolveConflicts: "on"}, a, fc, findings, fetchedPages(findings))
	if d.conflicts != nil || len(k.conflictPrompts) != 0 {
		t.Errorf("nothing contradicted: %+v", d.conflicts)
	}
}

// replayedKiln serves a trace's round.
type replayedKiln struct {
	*kilnRun
	round []agent.FollowUpQuery
}

func (r *replayedKiln) Replaying() bool                              { return true }
func (r *replayedKiln) RecordedConflictRound() []agent.FollowUpQuery { return r.round }

// A replay runs the searches its trace recorded and asks no model for others,
// which would have no result; one of a run with no round has none.
func TestReplayRunsTheRecordedConflictRound(t *testing.T) {
	r := &replayedKiln{newKilnRun(agent.FollowUpQuery{Query: "a live choice"}), []agent.FollowUpQuery{sheetSearch}}
	d, res, _ := runKiln(t, t.Context(), r, "on", nil)
	if len(r.conflictPrompts) != 0 || res.Analysis.Claims[0].Status != statusSupported || d.conflicts.Searches[0].Query != "zorblax datasheet" {
		t.Errorf("%d choosing calls, %+v", len(r.conflictPrompts), d.conflicts)
	}
	// Its refused search can come last, in another order than the run's.
	refused := NewDriver(r, nil, nil, 1)
	refused.searchDown = true
	if why := refused.conflictSkip(t.Context()); why != "" {
		t.Errorf("the recorded round was skipped: %s", why)
	}
	r = &replayedKiln{newKilnRun(sheetSearch), nil}
	if d, _, _ = runKiln(t, t.Context(), r, "on", nil); d.conflicts.Skipped != "the replayed run made no search for them" {
		t.Errorf("skipped = %q", d.conflicts.Skipped)
	}
}

// The prompts that choose searches say what was gathered, tried and failed
// at, and what is left; the conflict one also what is contradicted.
func TestResearchDigestReachesThePrompts(t *testing.T) {
	k := newKilnRun(sheetSearch)
	k.spent = agent.Spending{Tokens: 400, Budget: agent.Budget{MaxTokens: 1000}}
	runKiln(t, t.Context(), k, "", nil)
	if len(k.followPrompts) != 1 || len(k.conflictPrompts) != 1 {
		t.Fatalf("%d follow-up and %d conflict prompts", len(k.followPrompts), len(k.conflictPrompts))
	}
	state := []string{`- Reviews: 1 page read; tried: "kiln review"`, `- Forums: 1 page read; tried: "kiln forum"; failed: 1 blocked`,
		"- left of the run: 60% of max_tokens"}
	for _, want := range append(state, kilnRival) { // the excerpts stay
		if !strings.Contains(unmarked.Replace(k.followPrompts[0]), want) {
			t.Errorf("no %q in the follow-up prompt:\n%s", want, k.followPrompts[0])
		}
	}
	if strings.Contains(k.followPrompts[0], "open contradictions") {
		t.Error("contradictions before there are claims")
	}
	for _, want := range append(state, "- open contradictions: c1 contradicted", "c1 contradicted: says contradicted") {
		if !strings.Contains(unmarked.Replace(k.conflictPrompts[0]), want) {
			t.Errorf("no %q in the conflict prompt:\n%s", want, k.conflictPrompts[0])
		}
	}
}

func TestDigestFailureKinds(t *testing.T) {
	for code, want := range map[string]string{"429": failLimited, "scraper_429": failLimited, "403": failBlocked, "challenge": failBlocked,
		tools.CodeOffScope: failBlocked, "empty": failEmpty, "404": failUnreadable, "scrape_failed": failUnreadable, "scraper_500": failUnreadable} {
		if got := readFailureKind(code); got != want {
			t.Errorf("%s = %s, want %s", code, got, want)
		}
	}
	if got := searchFailureKind(tools.SearchStatus(errors.New("no route"))); got != failUnavailable {
		t.Errorf("a search that failed = %s", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "slow down", http.StatusTooManyRequests) }))
	defer srv.Close()
	_, limited := tools.NewSearXNGClient(srv.URL, 0).Search(t.Context(), "q")
	// The search's own failure counts when pages the model suggested in its
	// place loaded.
	for _, tc := range []struct {
		det  agent.ResearchDetail
		want string
	}{
		{agent.ResearchDetail{SearchErr: limited, SearchStatus: tools.SearchStatus(limited)}, "1 rate-limited"},
		{agent.ResearchDetail{SearchEmpty: true}, "1 empty"},
	} {
		d := NewDriver(&fakeAssistant{}, nil, nil, 1)
		tc.det.Findings = []agent.Finding{{URL: "https://a.example/", Status: "ok"}}
		tc.det.Signals = []agent.SourceSignal{{Status: "ok"}}
		d.noteQuery(agent.SubTopic{ID: "1", Name: "T"}, "q", &tc.det, nil)
		d.noteEvidence(agent.SubTopic{ID: "1"}, tc.det.Findings)
		if got := unmarked.Replace(d.digest(t.Context(), nil)); !strings.Contains(got, `- T: 1 page read; tried: "q"; failed: `+tc.want+"\n") {
			t.Errorf("no %q in:\n%s", tc.want, got)
		}
	}
	// Topics in the order of their rounds, whichever finished first.
	d := NewDriver(&fakeAssistant{}, nil, nil, 1)
	for _, id := range []string{"x1", "f1", "10", "2"} {
		d.noteQuery(agent.SubTopic{ID: id, Name: "topic-" + id}, "q", &agent.ResearchDetail{}, nil)
	}
	got, last := unmarked.Replace(d.digest(t.Context(), nil)), -1
	for _, id := range []string{"2", "10", "f1", "x1"} {
		at := strings.Index(got, "- topic-"+id+": 0 pages read; tried: \"q\"; failed: 1 empty\n")
		if at <= last {
			t.Fatalf("topic %s out of place:\n%s", id, got)
		}
		last = at
	}
}

// A snippet the round read in full has other blocks at the numbers the
// analyzer cited.
func TestConflictRoundDropsReferencesToReplacedText(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Refs: []string{"1.2", "[2.1]", "12.1"}}}}
	before := []agent.Finding{{Content: "a snippet"}, {Content: "a page"}}
	dropMovedRefs(a, before, []agent.Finding{{Content: "the whole page"}, {Content: "a page"}, {Content: "new"}})
	if got := a.Claims[0].Refs; !slices.Equal(got, []string{"[2.1]", "12.1"}) {
		t.Errorf("refs = %q", got)
	}
}

// Its two calls and two searches are what doctor counts on top of a run's.
func TestConflictRoundRequestCount(t *testing.T) {
	deep := depthMode("deep")
	if got := deep.MaxSearches(true) - deep.MaxSearches(false); got != MaxConflictSearches || ConflictCalls(true) != 2 || ConflictCalls(false) != 0 {
		t.Errorf("%d searches, %d calls", got, ConflictCalls(true))
	}
}

func TestConflictSettingOnPlans(t *testing.T) {
	read := func(v string) (*Plan, error) {
		return ReadPlan(strings.NewReader(`{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"A"}],"resolve_conflicts":"` + v + `"}`))
	}
	p, err := read("on")
	if err != nil || !p.resolvesConflicts() {
		t.Fatalf("on: %+v, %v", p, err)
	}
	ip := p.toInstant()
	if ip.resolvesConflicts() || !ip.fromInstant(depthMode("quick")).resolvesConflicts() {
		t.Error("instant runs no round, and leaving it puts the choice back")
	}
	if _, err := read("maybe"); err == nil {
		t.Error("an unknown value was accepted")
	}
}

// The tree marks the round's searches apart and the total counts them apart.
func TestConflictSearchesInTheTree(t *testing.T) {
	r := NewRenderer(&strings.Builder{}, Theme{})
	r.width, r.rows = 100, 40
	for _, id := range []string{"1", "f1", "x1"} {
		r.node(id, "Topic "+id).Sources = 1
	}
	rows := strings.Join(r.runLines(20), "\n")
	follow, conflict := strings.Index(rows, "follow-up searches"), strings.Index(rows, "searches to settle contradictions")
	if follow < 0 || conflict < strings.Index(rows, "Topic f1") || conflict > strings.Index(rows, "Topic x1") {
		t.Errorf("tree:\n%s", rows)
	}
	if got := sourceSplit(5, 1, 1, r.roundTotal(isConflict)); got != " (1 revisited + 2 planned + 1 follow-up + 1 conflict)" {
		t.Errorf("split = %q", got)
	}
}

func TestAuditShowsConflictFollowUps(t *testing.T) {
	m := &Meta{Question: "q", Analysis: &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "A", Status: statusSupported}, {ID: "c2", Text: "B", Status: statusDisputed}}},
		ConflictRound: &ConflictRound{
			Claims: []ConflictClaim{{Claim: "c1", Before: statusContradicted, After: statusSupported, Searches: []string{"x1"}, Rejudged: true},
				{Claim: "c2", Before: statusDisputed, After: statusDisputed, Searches: []string{"x2"}, Note: "its searches found no new page"}},
			Searches: []ConflictSearch{{ID: "x1", Query: "zorblax datasheet", Pages: []string{kilnSheet}}, {ID: "x2", Query: "kiln forum"}}}}
	got := AuditText(m, AuditOptions{})
	for _, want := range []string{"CONFLICT FOLLOW-UPS (2)", "searched: zorblax datasheet\n      " + kilnSheet, "its searches found no new page", "searched: kiln forum\n      found no page"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	section := got[strings.Index(got, "CONFLICT"):]
	if !strings.Contains(section, "Claim #1  ") || !strings.Contains(section, " → ") || strings.Count(section, " → ") != 1 {
		t.Errorf("section:\n%s", section)
	}
	m.ConflictRound.Skipped = "less than 25% of max_tokens is left"
	if got := AuditText(m, AuditOptions{}); !strings.Contains(got, "Not searched: less than 25% of max_tokens is left.") {
		t.Errorf("skip reason missing:\n%s", got)
	}
	m.ConflictRound = nil
	if strings.Contains(AuditText(m, AuditOptions{}), "CONFLICT") {
		t.Error("a run with no round has the section")
	}
}
