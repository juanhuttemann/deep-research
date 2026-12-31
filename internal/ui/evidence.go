package ui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// EvidenceStrength rates the evidence behind the claims and the approved
// statements by a fixed rubric, the same for the same run. The analysis's
// confidence is a model's word for its whole answer; this is arithmetic on
// what the run holds for each part of it. It is information only: no verdict,
// approval or confidence reads it.
type EvidenceStrength struct {
	Claims []StrengthScore `json:"claims"`
	// Units are the approved recommendations (r1…) and conclusions (k1…).
	Units []StrengthScore `json:"units"`
}

// StrengthScore is one rating: 0 to 100, its band, and what it was made of.
type StrengthScore struct {
	ID      string   `json:"id"`
	Score   int      `json:"score"`
	Band    string   `json:"band"`
	Reasons []string `json:"reasons,omitempty"`
}

// The rubric, in points of 100. One site read in full is moderate, a second
// one makes it strong, and each further one adds half of what the last did:
// ten sites repeating a figure are not ten times the evidence.
const (
	oneSitePoints     = 60
	moreSitesPoints   = 30
	primaryPoints     = 10
	snippetPenalty    = 25
	conflictPenalty   = 15
	partialPenalty    = 20
	disputedPenalty   = 30
	unsettledPenalty  = 40
	contradictPenalty = 50

	strongScore   = 75
	moderateScore = 50
)

func strengthBand(score int) string {
	switch {
	case score >= strongScore:
		return "strong"
	case score >= moderateScore:
		return "moderate"
	}
	return "weak"
}

func newScore(id string, points int, reasons ...string) StrengthScore {
	points = min(max(points, 0), 100)
	return StrengthScore{ID: id, Score: points, Band: strengthBand(points), Reasons: reasons}
}

// evidenceStrength rates a's claims and approved statements. Nil for an
// analysis with no claims.
func evidenceStrength(a *agent.Analysis, findings []agent.Finding) *EvidenceStrength {
	if a == nil || len(a.Claims) == 0 {
		return nil
	}
	r := &rater{read: map[string]agent.Finding{}, conflicted: map[string]bool{},
		e: newEvaluator(a, func(*agent.Claim) string { return "" }), scores: map[string]StrengthScore{}}
	for _, f := range findings {
		key := tools.CanonicalURL(f.URL)
		if have, ok := r.read[key]; fetched(f) && (!ok || have.Status != "ok") {
			r.read[key] = f
		}
	}
	for _, c := range a.Conflicts {
		for _, id := range c.Claims {
			r.conflicted[id] = true
		}
	}
	out := &EvidenceStrength{Claims: []StrengthScore{}, Units: []StrengthScore{}}
	for _, c := range a.Claims {
		if c.Computed == "" {
			r.scores[c.ID] = r.sourced(c)
		}
	}
	for _, c := range a.Claims {
		if c.Computed != "" {
			r.scores[c.ID] = r.computed(c)
		}
		out.Claims = append(out.Claims, r.scores[c.ID])
	}
	for _, u := range approved(a) {
		s, _ := r.weakest(u.r.Claims)
		out.Units = append(out.Units, newScore(u.id, s.Score, weakestReason(s.ID, u.r.Claims)...))
	}
	return out
}

// weakestReason names the claim that decides a statement's score.
func weakestReason(id string, among []string) []string {
	switch {
	case id == "":
		return nil
	case len(among) == 1:
		return []string{"set by " + id}
	}
	return []string{"set by " + id + ", its weakest claim"}
}

type rater struct {
	// read are the pages the run retrieved, by canonical address, the full
	// text where it has one.
	read       map[string]agent.Finding
	conflicted map[string]bool
	e          *evaluator
	scores     map[string]StrengthScore
}

// sourced rates a claim by the pages it cites.
func (r *rater) sourced(c agent.Claim) StrengthScore {
	var urls []string
	full, abstract := false, false
	primary := ""
	for _, s := range c.Sources {
		f, ok := r.read[tools.CanonicalURL(s)]
		if !ok {
			continue
		}
		urls = append(urls, s)
		coverage := readCoverage(f)
		full = full || f.Status == "ok" && (coverage == "" || coverage == tools.CoverageFullText)
		abstract = abstract || coverage != ""
		primary = cmp.Or(primary, primaryHint(f))
	}
	sites := clusterCount("", urls).Count
	if sites == 0 {
		return newScore(c.ID, 0, "no page the run read backs it")
	}
	points := oneSitePoints + int(math.Round(moreSitesPoints*(1-math.Pow(0.5, float64(sites-1)))))
	reasons := []string{fmt.Sprintf("%d distinct %s", sites, plural(sites, "site or owner", "sites or owners"))}
	if primary != "" {
		points += primaryPoints
		reasons = append(reasons, primary)
	}
	if !full {
		points -= snippetPenalty
		reasons = append(reasons, plainIf(abstract, "no source read beyond an abstract or search snippet", "only search snippets read"))
	}
	lost, why := r.against(c)
	return newScore(c.ID, points-lost, append(reasons, why...)...)
}

func plainIf(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

// against is what counts against a claim: how the fact-check left it, and
// another claim that conflicts with it.
func (r *rater) against(c agent.Claim) (points int, why []string) {
	switch c.Status {
	case statusSupported:
	case statusPartial:
		points, why = partialPenalty, []string{"supported only in part"}
	case statusDisputed:
		points, why = disputedPenalty, []string{"disputed by the sources"}
	case statusContradicted:
		points, why = contradictPenalty, []string{"contradicted"}
	default:
		points, why = unsettledPenalty, []string{"not confirmed by the fact-check"}
	}
	if r.conflicted[c.ID] {
		points += conflictPenalty
		why = append(why, "conflicts with another claim")
	}
	return points, why
}

// primaryHint is why a page is taken for a primary source, "" when nothing
// the program can establish says so. That is no mark against it: an address
// cannot show that a source is second-hand. A paper is its authors', whoever's
// site it is on: PubMed Central is the government's and what it holds is not.
func primaryHint(f agent.Finding) string {
	coverage := readCoverage(f)
	switch host := tools.PublicBody(f.URL); {
	case coverage == tools.CoverageFullText:
		return "a paper read in full"
	case coverage == "" && host != "":
		return "a government or intergovernmental source, " + host
	}
	return ""
}

// readCoverage is how much of a paper was read at f, "" for a page that is no
// paper's. A run that does not look for papers marks none, and an index's page
// it read in full still shows an abstract.
func readCoverage(f agent.Finding) string {
	if c := coverageOf(f.Paper); c != "" {
		return c
	}
	if _, ok := tools.PaperOf(f.URL); !ok {
		return ""
	}
	if f.Status != "ok" {
		return tools.CoverageInaccessible
	}
	return tools.PaperCoverage(f.URL, f.Content, f.Reader)
}

// computed rates a computed claim as its weakest input: the arithmetic is
// exact, and inputs from two sites do not confirm each other.
func (r *rater) computed(c agent.Claim) StrengthScore {
	s, ok := r.weakest([]string{c.Computed})
	if !ok {
		return newScore(c.ID, 0, "computed from no claim")
	}
	lost, why := r.against(c)
	return newScore(c.ID, s.Score-lost, append([]string{"computed; set by " + s.ID + ", its weakest input"}, why...)...)
}

// weakest is the lowest score among the claims refs name, a computation
// standing for the claims it is computed from.
func (r *rater) weakest(refs []string) (StrengthScore, bool) {
	var low StrengthScore
	found := false
	for _, id := range r.leaves(refs, map[string]bool{}) {
		if s := r.scores[id]; !found || s.Score < low.Score {
			low, found = s, true
		}
	}
	return low, found
}

// leaves are the claims with a score that refs come down to. A computed claim
// not scored yet is its inputs.
func (r *rater) leaves(refs []string, seen map[string]bool) []string {
	var out []string
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if _, ok := r.scores[ref]; ok {
			out = append(out, ref)
		} else if c := r.e.claims[ref]; c != nil {
			out = append(out, r.leaves([]string{c.Computed}, seen)...)
		} else if m := r.e.comps[ref]; m != nil {
			out = append(out, r.leaves(m.Inputs, seen)...)
		}
	}
	return out
}

// staleDays is how far apart two conflicting sources must be published for the
// older to be called possibly outdated.
const staleDays = 365

// StaleConflict is a conflict whose sides rest on sources published at least
// staleDays apart. It changes no verdict: the older source can be right.
type StaleConflict struct {
	Claims []string    `json:"claims"`
	Older  DatedSource `json:"older"`
	Newer  DatedSource `json:"newer"`
}

// DatedSource is a source and when it was published.
type DatedSource struct {
	URL       string `json:"url"`
	Published string `json:"published"`
}

// staleConflicts finds them among the claims the analysis set against each
// other, and the contradicted and disputed ones against the pages quoted.
func staleConflicts(a *agent.Analysis, fc *agent.FactCheckResult, cits []MetaCitation, passages []MetaPassage) []StaleConflict {
	if a == nil {
		return nil
	}
	dates := map[string]DatedSource{}
	for _, c := range cits {
		if d := c.WithPaper(c.Paper).Published; d != "" {
			dates[tools.CanonicalURL(c.URL)] = DatedSource{c.URL, d}
		}
	}
	var out []StaleConflict
	add := func(x, y DatedSource, claims ...string) {
		if tools.DaysBetween(y.Published, x.Published) >= staleDays {
			x, y = y, x
		}
		if tools.DaysBetween(x.Published, y.Published) >= staleDays {
			out = append(out, StaleConflict{claims, x, y})
		}
	}
	sources := map[string][]string{}
	for _, c := range a.Claims {
		sources[c.ID] = c.Sources
	}
	for _, c := range a.Conflicts {
		for i, x := range c.Claims {
			for _, y := range c.Claims[i+1:] {
				add(newest(dates, sources[x]), newest(dates, sources[y]), x, y)
			}
		}
	}
	for _, c := range a.Claims {
		if c.Status == statusContradicted || c.Status == statusDisputed {
			x, y := quotedSides(c, fc, dates, passages)
			add(x, y, c.ID)
		}
	}
	return out
}

// newest is the latest published of the sources with a date: a side of a
// conflict is as current as its most recent source.
func newest(dates map[string]DatedSource, urls []string) DatedSource {
	var top DatedSource
	for _, u := range urls {
		if d, ok := dates[tools.CanonicalURL(u)]; ok && (top.URL == "" || tools.DaysBetween(top.Published, d.Published) > 0) {
			top = d
		}
	}
	return top
}

// quotedSides are the newest source a contested claim cites and the newest
// quoted against it. A disputed claim whose quotes are all on pages it cites
// has its sides among those: the oldest and the newest.
func quotedSides(c agent.Claim, fc *agent.FactCheckResult, dates map[string]DatedSource, passages []MetaPassage) (own, against DatedSource) {
	cites := func(u string) bool {
		return slices.ContainsFunc(c.Sources, func(s string) bool { return tools.CanonicalURL(s) == tools.CanonicalURL(u) })
	}
	var other, cited []string
	for _, p := range passages {
		if fc == nil || !p.Located || p.Verdict >= len(fc.Verdicts) || fc.Verdicts[p.Verdict].ID != c.ID {
			continue
		}
		if cites(p.Page) {
			cited = append(cited, p.Page)
		} else {
			other = append(other, p.Page)
		}
	}
	if len(other) > 0 {
		return newest(dates, c.Sources), newest(dates, other)
	}
	if c.Status != statusDisputed {
		return own, against
	}
	for _, u := range cited {
		d, ok := dates[tools.CanonicalURL(u)]
		if ok && (own.URL == "" || tools.DaysBetween(d.Published, own.Published) > 0) {
			own = d
		}
	}
	return own, newest(dates, cited)
}

// datesText says when a page was published and updated, "" for neither.
func datesText(d agent.PageDates) string {
	var parts []string
	if d.Published != "" {
		parts = append(parts, "published "+OneLine(d.Published))
	}
	if d.Modified != "" && d.Modified != d.Published {
		parts = append(parts, "updated "+OneLine(d.Modified))
	}
	return strings.Join(parts, ", ")
}

// citationDates is datesText for a source's row in the audit. A paper's own
// line has its date already.
func citationDates(c MetaCitation) string {
	d := c.PageDates
	if d.Modified == d.Published {
		d.Modified = ""
	}
	if c.Paper != nil && c.Paper.Published != "" {
		d.Published = ""
	}
	return datesText(d)
}

// evidenceStrength writes the score of a claim or an approved statement,
// nothing for a run saved without one.
func (w *auditWriter) evidenceStrength(units bool, id string) {
	if w.m.EvidenceStrength == nil {
		return
	}
	list := w.m.EvidenceStrength.Claims
	if units {
		list = w.m.EvidenceStrength.Units
	}
	i := slices.IndexFunc(list, func(s StrengthScore) bool { return s.ID == id })
	if i < 0 {
		return
	}
	s := fmt.Sprintf("Evidence strength: %d/100, %s", list[i].Score, OneLine(list[i].Band))
	if len(list[i].Reasons) > 0 {
		s += " (" + w.refs(strings.Join(list[i].Reasons, "; ")) + ")"
	}
	w.line(4, s, w.t.dim)
}

// staleness names, for a claim in a conflict, the side whose source is much
// older.
func (w *auditWriter) staleness(id string) {
	for _, s := range w.m.Staleness {
		if slices.Contains(s.Claims, id) {
			w.line(4, fmt.Sprintf("May be outdated: %s (published %s) conflicts with %s (published %s).",
				siteName(s.Older.URL), s.Older.Published, siteName(s.Newer.URL), s.Newer.Published), w.t.dim)
		}
	}
}

func siteName(u string) string { return strings.TrimPrefix(tools.DomainOf(u), "www.") }
