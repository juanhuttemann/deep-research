package ui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// paperUse is what a run asks of academic papers.
type paperUse struct {
	// asked is set when the run asked for them on every sub-topic.
	asked bool
	// any is set when some sub-topic searches for them: the rounds after the
	// plan then do too, and a paper found on the web is read as one.
	any bool
}

// papersOf is plan's. An instant run asks for none: it reads a few pages for
// one call.
func papersOf(plan *Plan) paperUse {
	if plan.Instant || plan.Academic == "off" {
		return paperUse{}
	}
	asked := plan.Academic == "on"
	marked := slices.ContainsFunc(plan.SubTopics, func(s SubTopic) bool { return s.Papers })
	return paperUse{asked: asked, any: asked || marked}
}

// paperContext is ctx for sub's searches and reads. A follow-up or a conflict
// search has no mark of its own, and settles what the marked ones found.
func (d *Driver) paperContext(ctx context.Context, sub agent.SubTopic) context.Context {
	if !d.papers.any {
		return ctx
	}
	return tools.WithPapers(ctx, tools.PaperScope{
		Terms:  paperTerms(sub),
		Asked:  d.papers.asked,
		Search: d.papers.asked || sub.Papers || isFollowUp(sub.ID) || isConflict(sub.ID),
	})
}

// paperTerms judge sub's papers: its own terms, or the words of what it
// searches. A follow-up has a query alone, and a topic added by hand a name.
func paperTerms(sub agent.SubTopic) []string {
	if len(sub.Terms) > 0 {
		return sub.Terms
	}
	return tools.QuestionTerms(cmp.Or(sub.Query, sub.Name))
}

// paperKeys are the identities f goes by as a paper beside its address.
func paperKeys(f agent.Finding) []string {
	if f.Paper == nil {
		return nil
	}
	return f.Paper.Keys(f.Title)
}

// paperKnown takes the page k, a paper the run has read at another address, as
// another name of that page: a query that found it goes on the page cited.
func (d *Driver) paperKnown(k agent.SkippedSource) {
	if k.Paper == nil {
		return
	}
	d.mu.Lock()
	at := ""
	for _, key := range k.Paper.Keys(k.Title) {
		if d.aliases[tools.CanonicalURL(key)] != "" {
			at = d.aliasTargets[d.sourceKeyLocked(key)]
			break
		}
	}
	known := d.inFull[tools.CanonicalURL(k.URL)]
	d.mu.Unlock()
	if at != "" && !known {
		d.aliasURL(k.URL, at)
	}
}

// markPapers gives the papers read as plain pages, a revisited one for
// instance, their identity: another search may have read the same paper.
func markPapers(findings []agent.Finding) {
	for i := range findings {
		f := &findings[i]
		if f.Paper != nil || !fetched(*f) {
			continue
		}
		p, ok := tools.PaperOf(f.URL)
		if !ok {
			continue
		}
		p.Coverage = tools.CoverageInaccessible
		if f.Status == "ok" {
			p.Coverage = tools.PaperCoverage(f.URL, f.Content, f.Reader)
		}
		if p.Coverage != tools.CoverageFullText && f.Status == "ok" {
			f.Status = "degraded" // the page was read, the paper was not
		}
		f.Paper = &p
	}
}

// mergePapers has the findings of one paper name one page, the copy read best,
// whose text the first of them takes: a preprint and its journal version are
// one source. mergeFindings then makes them one. Two of the first keep are
// left apart: the analysis numbered them.
func (d *Driver) mergePapers(findings []agent.Finding, keep int) []agent.Finding {
	if !d.papers.any {
		return findings
	}
	markPapers(findings)
	for _, group := range paperGroups(findings, keep) {
		best := group[0]
		for _, i := range group[1:] {
			if paperRank(findings[i]) > paperRank(findings[best]) {
				best = i
			}
		}
		read := findings[best]
		d.countOnce(findings, group, read.URL)
		paper := *read.Paper
		for _, i := range group {
			paper = paper.With(*findings[i].Paper)
		}
		paper.Coverage = read.Paper.Coverage
		first := &findings[group[0]]
		first.Content, first.Status, first.Reader, first.Links, first.ImageLinks = read.Content, read.Status, read.Reader, read.Links, read.ImageLinks
		first.PageDates = read.WithPaper(&paper)
		for _, i := range group {
			d.movePage(findings[i].URL, read.URL)
			findings[i].URL, findings[i].Paper = read.URL, &paper
		}
	}
	return findings
}

// countOnce has the findings of group, one paper cited at url, count as one
// source. Two are counted apart when nothing they shared was known as they were
// read: another copy that names both joined them.
func (d *Driver) countOnce(findings []agent.Finding, group []int, url string) {
	d.mu.Lock()
	n := 0
	for _, i := range group {
		if key := tools.CanonicalURL(findings[i].URL); d.counted[key] {
			delete(d.counted, key)
			n++
		}
	}
	if n > 0 {
		d.counted[tools.CanonicalURL(url)] = true
	}
	d.sources -= max(n-1, 0)
	sources, tokens := d.sources, d.tokens
	d.mu.Unlock()
	if n > 1 {
		d.emit(Event{Type: Token, Tokens: tokens, Sources: sources, recount: true})
	}
}

// paperRank orders findings of one paper by how much of it they hold.
func paperRank(f agent.Finding) int {
	return slices.Index([]string{tools.CoverageInaccessible, tools.CoverageAbstract, tools.CoverageFullText}, f.Paper.Coverage)
}

// paperGroups are the indexes of the findings of each paper, those that share
// an identity with one another, each in first-seen order. Two of the first
// keep are never in one group.
func paperGroups(findings []agent.Finding, keep int) [][]int {
	var groups [][]int
	at := map[string]int{} // a group by identity
	keys := make([][]string, len(findings))
	for i, f := range findings {
		if f.Paper == nil {
			continue
		}
		keys[i] = append([]string{tools.CanonicalURL(f.URL)}, paperKeys(f)...)
		mine := []int{i}
		for _, k := range keys[i] {
			g, ok := at[k]
			if !ok || groups[g] == nil || mine[0] < keep && groups[g][0] < keep {
				continue
			}
			mine = append(mine, groups[g]...)
			slices.Sort(mine)
			groups[g] = nil
		}
		groups = append(groups, mine)
		for _, m := range mine {
			for _, k := range keys[m] {
				if g, ok := at[k]; !ok || groups[g] == nil {
					at[k] = len(groups) - 1
				}
			}
		}
	}
	return slices.DeleteFunc(groups, func(g []int) bool { return g == nil })
}

// movePage makes the page at from the one at to: what the run recorded under
// from is to's.
func (d *Driver) movePage(from, to string) {
	a, b := tools.CanonicalURL(from), tools.CanonicalURL(to)
	if a == b || a == "" || b == "" {
		return
	}
	// The page moved to is where the walk ends, whatever led on from it.
	d.mu.Lock()
	delete(d.aliases, b)
	d.mu.Unlock()
	d.aliasURL(from, to)
}

// followMoved renames, in what the analysis and its check say of the pages of
// before, those the conflict round then read at a better copy, and returns
// before under the new names. after opens with the same pages, in order.
func followMoved(a *agent.Analysis, fc *agent.FactCheckResult, claims []contested, before, after []agent.Finding) []agent.Finding {
	moved := map[string]string{}
	named := slices.Clone(before)
	for i := range min(len(before), len(after)) {
		if old, now := before[i].URL, after[i].URL; old != now {
			moved[tools.CanonicalURL(old)] = now
			named[i].URL = now
		}
	}
	if len(moved) == 0 {
		return before
	}
	name := func(u string) string { return cmp.Or(moved[tools.CanonicalURL(u)], u) }
	sources := func(in []string) []string {
		out := slices.Clone(in)
		for i := range out {
			out[i] = name(out[i])
		}
		return out
	}
	evidence := func(in []agent.Evidence) []agent.Evidence {
		out := slices.Clone(in)
		for i := range out {
			out[i].Source = name(out[i].Source)
		}
		return out
	}
	for i := range a.Claims {
		a.Claims[i].Sources = sources(a.Claims[i].Sources)
	}
	if fc != nil {
		for i := range fc.Verdicts {
			fc.Verdicts[i].Evidence = evidence(fc.Verdicts[i].Evidence)
		}
	}
	for i := range claims {
		claims[i].claim.Sources = sources(claims[i].claim.Sources)
		claims[i].first.Evidence = evidence(claims[i].first.Evidence)
	}
	return named
}

// coverageTags are the marks of how much of a paper was read: the tone and
// words of its row in the audit, on both surfaces.
var coverageTags = map[string][2]string{
	tools.CoverageFullText:     {"ok", "✓ Full text"},
	tools.CoverageAbstract:     {"warn", "~ Abstract only"},
	tools.CoverageInaccessible: {"bad", "✗ Not accessible"},
}

// coverageWords are those marks in a line of text.
func coverageWords(coverage string) string {
	switch coverage {
	case tools.CoverageFullText:
		return "full text"
	case tools.CoverageAbstract:
		return "abstract only"
	case tools.CoverageInaccessible:
		return "not accessible"
	}
	return ""
}

// coverageOf is a source's coverage as a paper, "" for another page.
func coverageOf(p *agent.Paper) string {
	if p == nil {
		return ""
	}
	return p.Coverage
}

// readLabel is verifyLabel for the page of f, a paper's saying what of it was
// read: its abstract is no search snippet.
func readLabel(s agent.SourceSignal, f agent.Finding) string {
	if words := coverageWords(coverageOf(f.Paper)); words != "" && s.Status == "degraded" {
		return "! " + s.Domain + " " + words
	}
	return verifyLabel(s)
}

// abstractsIn counts the papers among cits known by their abstract.
func abstractsIn(cits []MetaCitation) int {
	n := 0
	for _, c := range cits {
		if coverageOf(c.Paper) == tools.CoverageAbstract {
			n++
		}
	}
	return n
}

// paperTotals is the papers among cits by how much of each was read, "" for
// none: "Papers: 3 read in full · 2 abstract only".
func paperTotals(cits []MetaCitation) string {
	n := map[string]int{}
	for _, c := range cits {
		n[coverageOf(c.Paper)]++
	}
	var parts []string
	for _, x := range [][2]string{{tools.CoverageFullText, "read in full"}, {tools.CoverageAbstract, "abstract only"}, {tools.CoverageInaccessible, "not accessible"}} {
		if n[x[0]] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[x[0]], x[1]))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "Papers: " + strings.Join(parts, " · ")
}

// paperLine is a paper's date and identifiers for its row in the audit.
func paperLine(p *agent.Paper) string {
	var parts []string
	for _, x := range [][2]string{{"", p.Published}, {"DOI ", p.DOI}, {"arXiv ", p.ArXiv}, {"PMID ", p.PMID}, {"", p.PMCID}} {
		if x[1] != "" {
			parts = append(parts, x[0]+OneLine(x[1]))
		}
	}
	return strings.Join(parts, " · ")
}
