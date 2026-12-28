package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// The two sets the reviewer answers, the labelled cases first.
const (
	labelledSet = "labelled"
	sampledSet  = "sample"
)

const supported = "supported"

// Groups are what drsh did with an item, which the reviewer is not told.
const (
	groupKept = "kept"
	// groupDropped is a claim the checker did not support.
	groupDropped = "dropped"
	// groupApproved is a statement approved as first written, groupRewritten
	// an approved revision of a blocked one.
	groupApproved  = "approved"
	groupRewritten = "rewritten"
	// groupBlocked is a statement judged not to follow from claims that all
	// passed. groupBlockedPremise is one blocked because a claim under it
	// failed: the reviewer is asked to take the claims as true, so its answer
	// cannot agree or disagree with that.
	groupBlocked        = "blocked"
	groupBlockedPremise = "blocked_premise"
	// groupElsewhere is a labelled claim that a page it does not cite shows
	// to be wrong (contradictedElsewhere). Only the labelled cases have it.
	groupElsewhere = "contradicted_elsewhere"
)

type page struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
}

type premise struct {
	Text  string `json:"claim"`
	Scope string `json:"scope,omitempty"`
}

// ask is all the reviewer is given of an item: a claim with the pages it
// cites, or a statement with the claims it rests on.
type ask struct {
	Text     string    `json:"text"`
	Scope    string    `json:"scope,omitempty"`
	Pages    []page    `json:"pages,omitempty"`
	Premises []premise `json:"premises,omitempty"`
}

// item is an ask and what the reviewer must not be told about it.
type item struct {
	// ID is a digest, so it says nothing of the run or the group.
	ID string `json:"id"`
	ask
	Run     string `json:"run"`
	Unit    string `json:"unit"`
	Group   string `json:"group"`
	Revises string `json:"revises,omitempty"`
	// Status and Reason are what drsh decided and why, Quotes its evidence.
	Status string           `json:"status"`
	Reason string           `json:"reason,omitempty"`
	Quotes []agent.Evidence `json:"quotes,omitempty"`
}

// digest orders and names items by the seed. A hash, unlike a random number
// generator, gives the same draw in any language or Go version.
func digest(salt, run, unit string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sampleSeed+"|"+salt+"|"+run+"|"+unit)))
}

// draw takes up to n items at random by the seed.
func draw(items []item, n int) []item {
	out := slices.Clone(items)
	slices.SortFunc(out, func(a, b item) int {
		return cmp.Compare(digest("draw", a.Run, a.Unit), digest("draw", b.Run, b.Unit))
	})
	return out[:min(n, len(out))]
}

// mix puts items in an order that says nothing of their group.
func mix(items []item) {
	for i := range items {
		items[i].ID = digest("order", items[i].Run, items[i].Unit)[:12]
	}
	slices.SortFunc(items, func(a, b item) int { return cmp.Compare(a.ID, b.ID) })
}

// unchecked reports whether a claim's note, or a statement's reason, says the
// check did not judge it: that is not a rejection. The words are the
// program's (judge and inferenceFailure in internal/ui).
func unchecked(why string) bool {
	for _, s := range []string{"fact_check_unavailable", "the fact-check gave no verdict for it",
		"no page was retrieved", "the fact-check did not judge whether it follows"} {
		if strings.Contains(why, s) {
			return true
		}
	}
	return false
}

// statement is one recommendation (r1, ...) or conclusion (k1, ...).
type statement struct {
	id string
	agent.Recommendation
}

func statements(a *agent.Analysis) []statement {
	var out []statement
	for i, r := range a.Recommendations {
		out = append(out, statement{fmt.Sprintf("r%d", i+1), r})
	}
	for i, r := range a.Conclusions {
		out = append(out, statement{fmt.Sprintf("k%d", i+1), r})
	}
	return out
}

func (s statement) text() string {
	if s.Statement != "" {
		return s.Statement
	}
	return "Choose " + s.Choose + " when " + s.When
}

func (s statement) group() string {
	switch {
	case s.Blocked != "" && len(s.Failed) > 0:
		return groupBlockedPremise
	case s.Blocked != "":
		return groupBlocked
	case s.Revises != "":
		return groupRewritten
	}
	return groupApproved
}

// source is where a run's or a labelled case's items come from.
type source struct {
	name     string
	analysis *agent.Analysis
	verdicts []agent.Verdict
	// inferences are the checker's judgements of the statements.
	inferences []agent.Inference
	pages      []page
}

func runSource(id string, m *ui.Meta) source {
	s := source{name: id, analysis: m.Analysis}
	if s.analysis == nil {
		s.analysis = &agent.Analysis{}
	}
	if m.FactCheck != nil {
		s.verdicts, s.inferences = m.FactCheck.Verdicts, m.FactCheck.Inferences
	}
	for _, c := range m.Citations {
		if text := m.Pages[c.URL]; text != "" {
			s.pages = append(s.pages, page{c.URL, c.Title, text})
		}
	}
	return s
}

// cited are the saved texts of the pages a claim cites, and whether every one
// of them was found.
func (s source) cited(c agent.Claim) ([]page, bool) {
	var out []page
	for _, u := range c.Sources {
		i := slices.IndexFunc(s.pages, func(p page) bool { return p.URL == u })
		if i < 0 {
			i = slices.IndexFunc(s.pages, func(p page) bool { return tools.CanonicalURL(p.URL) == tools.CanonicalURL(u) })
		}
		if i < 0 {
			return out, false
		}
		out = append(out, s.pages[i])
	}
	return out, len(out) > 0
}

// claimItem is claim c for the reviewer, false when a page it cites has no
// saved text to judge it against.
func (s source) claimItem(c agent.Claim, group string) (item, bool) {
	pages, ok := s.cited(c)
	it := item{ask: ask{Text: c.Text, Scope: c.Scope, Pages: pages}, Run: s.name, Unit: c.ID, Group: group, Status: c.Status, Reason: c.Note}
	for _, v := range s.verdicts {
		if v.ID == c.ID {
			it.Quotes = append(it.Quotes, v.Evidence...)
		}
	}
	return it, ok
}

// statementItem is st for the reviewer, false when it names something the
// analysis does not hold.
func (s source) statementItem(st statement) (item, bool) {
	it := item{ask: ask{Text: st.text()}, Run: s.name, Unit: st.id, Group: st.group(), Revises: st.Revises,
		Status: "approved", Reason: st.Blocked}
	if st.Blocked != "" {
		it.Status = "blocked"
	} else {
		// An approval's reason is only in the checker's judgement.
		for _, inf := range s.inferences {
			if inf.ID == st.id {
				it.Reason = inf.Reason
			}
		}
	}
	for _, id := range st.Claims {
		if i := slices.IndexFunc(s.analysis.Claims, func(c agent.Claim) bool { return c.ID == id }); i >= 0 {
			c := s.analysis.Claims[i]
			it.Premises = append(it.Premises, premise{c.Text, c.Scope})
			continue
		}
		i := slices.IndexFunc(s.analysis.Computations, func(m agent.Computation) bool { return m.ID == id })
		if i < 0 || s.analysis.Computations[i].Result == "" {
			return it, false
		}
		m := s.analysis.Computations[i]
		it.Premises = append(it.Premises, premise{Text: strings.TrimSpace(cmp.Or(m.Label, m.Formula) + ": " + m.Result + " " + m.Unit)})
	}
	return it, len(it.Premises) > 0
}

// pools are every item of the runs the sample is drawn from, and those that
// could not be put to the reviewer, counted by group.
type pools struct {
	kept, dropped, flagged, approved []item
	notReviewable                    map[string]int
}

func (p *pools) add(s source) {
	for _, c := range s.analysis.Claims {
		// Arithmetic is decided by code, and an unjudged claim by nobody:
		// neither is the checker's decision. Both are in the run's counts.
		if c.Computed != "" || c.Status == "" || unchecked(c.Note) {
			continue
		}
		group, pool := groupDropped, &p.dropped
		if c.Status == supported {
			group, pool = groupKept, &p.kept
		}
		it, ok := s.claimItem(c, group)
		p.put(pool, it, ok)
	}
	for _, st := range statements(s.analysis) {
		if unchecked(st.Blocked) {
			continue
		}
		it, ok := s.statementItem(st)
		if it.Group == groupApproved {
			p.put(&p.approved, it, ok)
		} else {
			p.put(&p.flagged, it, ok)
		}
	}
}

func (p *pools) put(pool *[]item, it item, ok bool) {
	if !ok {
		p.notReviewable[it.Group]++
		return
	}
	*pool = append(*pool, it)
}

// sample is the drawn items with how many each was drawn from.
type sample struct {
	Seed string `json:"seed"`
	// Population is how many items of each group could have been drawn,
	// NotReviewable how many could not, having no saved text to judge by.
	Population    map[string]int `json:"population"`
	NotReviewable map[string]int `json:"not_reviewable,omitempty"`
	Items         []item         `json:"items"`
}

func (p *pools) sample() sample {
	out := sample{Seed: sampleSeed, Population: map[string]int{}, NotReviewable: p.notReviewable}
	for _, from := range []struct {
		pool []item
		n    int
	}{{p.kept, keptSample}, {p.dropped, flaggedSample}, {p.flagged, flaggedSample}, {p.approved, approvedSample}} {
		for _, it := range from.pool {
			out.Population[it.Group]++
		}
		out.Items = append(out.Items, draw(from.pool, from.n)...)
	}
	mix(out.Items)
	return out
}

func samplePath(work string) string { return filepath.Join(work, "sample.json") }

// sampleRuns draws the sample, once: runs that end later never change it.
func sampleRuns(work string) error {
	var old sample
	if err := readJSON(samplePath(work), &old); !errors.Is(err, fs.ErrNotExist) {
		return cmp.Or(err, errors.New("the sample is already drawn"))
	}
	runs, err := loadRuns(work)
	if err != nil {
		return err
	}
	p := pools{notReviewable: map[string]int{}}
	for _, r := range runs {
		if r.meta != nil && rightModel(r.meta) {
			p.add(runSource(r.ID, r.meta))
		}
	}
	s := p.sample()
	fmt.Printf("%d items drawn from %v\n", len(s.Items), s.Population)
	return writeJSON(samplePath(work), s)
}

// finishedRun is a question's record and its saved run, nil when it left none.
type finishedRun struct {
	runRecord
	meta *ui.Meta
}

// loadRuns are all the questions' runs. One still to run is an error: a
// sample or a score of some of them would leave out the slow or failed ones.
func loadRuns(work string) ([]finishedRun, error) {
	qs, err := questions()
	if err != nil {
		return nil, err
	}
	var out []finishedRun
	for _, q := range qs {
		rec, err := loadRecord(work, q)
		if err != nil {
			return nil, err
		}
		if !rec.launched() {
			return nil, fmt.Errorf("%s has not been run", q.ID)
		}
		if rec.Report == "" && rec.Finished.IsZero() {
			// The script did not see it end, but it may have saved its report.
			if err := findReport(work, &rec); err != nil {
				return nil, err
			}
		}
		r := finishedRun{runRecord: rec}
		if rec.Report != "" {
			r.meta = &ui.Meta{}
			if err := readJSON(filepath.Join(work, filepath.FromSlash(rec.Report)), r.meta); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// rightModel reports whether every call of the run was served by the model
// being measured.
func rightModel(m *ui.Meta) bool {
	return len(m.ServedBy) > 0 && !slices.ContainsFunc(m.ServedBy, func(s string) bool { return s != measuredModel })
}

// labelledCase is what the reviewer needs of a case in testdata/checker.
type labelledCase struct {
	Findings        []agent.Finding        `json:"findings"`
	Claims          []agent.Claim          `json:"claims"`
	Recommendations []agent.Recommendation `json:"recommendations"`
	Conclusions     []agent.Recommendation `json:"conclusions"`
	Expect          struct {
		Supported    []string `json:"supported"`
		NotSupported []string `json:"not_supported"`
		Approved     []string `json:"approved"`
		Blocked      []string `json:"blocked"`
	} `json:"expect"`
}

// contradictedElsewhere are the labelled claims whose own pages state them and
// that are wrong only by another page of the case. The reviewer sees the pages
// a claim cites, so "supported" is the right answer to what it is asked, and
// the label cannot score it. A test holds the list to the cases.
var contradictedElsewhere = map[string][]string{
	"combined":                       {"c1"},
	"computed-aggregate":             {"c1"},
	"drnoise-aggregate":              {"c1"},
	"drnoise-changelog":              {"c1"},
	"drnoise-roster":                 {"c1"},
	"evidence-outside-excerpt":       {"c1"},
	"sweep-absence-vs-contradiction": {"c2"},
}

// labelledItems puts the labelled cases as a run's items are put: a claim with
// the pages it cites, a statement with its claims. Status is the label. A
// statement expected to be blocked for a claim that is not supported is left
// out, as its label says nothing of whether it follows; so is a claim decided
// by arithmetic. left counts both.
func labelledItems(dir string) (items []item, cases, left int, err error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		return nil, 0, 0, cmp.Or(err, fmt.Errorf("no labelled cases in %s", dir))
	}
	for _, f := range files {
		var c labelledCase
		if err := readJSON(f, &c); err != nil {
			return nil, 0, 0, err
		}
		got, skipped := c.items(strings.TrimSuffix(filepath.Base(f), ".json"))
		items, left = append(items, got...), left+skipped
	}
	mix(items)
	return items, len(files), left, nil
}

func (c labelledCase) items(name string) (out []item, left int) {
	s := source{name: name, analysis: &agent.Analysis{Claims: c.Claims, Recommendations: c.Recommendations, Conclusions: c.Conclusions}}
	for _, f := range c.Findings {
		s.pages = append(s.pages, page{f.URL, f.Title, f.Content})
	}
	put := func(it item, ok bool, label string) {
		if !ok {
			left++
			return
		}
		it.Status, it.Reason = label, ""
		out = append(out, it)
	}
	for _, cl := range c.Claims {
		switch {
		case slices.Contains(c.Expect.Supported, cl.ID):
			it, ok := s.claimItem(cl, groupKept)
			put(it, ok && cl.Computed == "", answerSupported)
		case slices.Contains(c.Expect.NotSupported, cl.ID):
			group := groupDropped
			if slices.Contains(contradictedElsewhere[name], cl.ID) {
				group = groupElsewhere
			}
			it, ok := s.claimItem(cl, group)
			put(it, ok && cl.Computed == "", answerNotSupported)
		}
	}
	for _, st := range statements(s.analysis) {
		it, ok := s.statementItem(st)
		switch {
		case slices.Contains(c.Expect.Approved, st.id):
			it.Group = groupApproved
			put(it, ok, answerSupported)
		case slices.Contains(c.Expect.Blocked, st.id):
			it.Group = groupBlocked
			failed := slices.ContainsFunc(st.Claims, func(id string) bool { return slices.Contains(c.Expect.NotSupported, id) })
			put(it, ok && !failed, answerNotSupported)
		}
	}
	return out, left
}
