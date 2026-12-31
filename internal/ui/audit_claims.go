package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// claims writes every claim with what the run concluded of it, the checker's
// verdicts and reasons, and each quote with whether it was found in the text
// the run saved: the page's evidence inspector, for all claims at once.
func (w *auditWriter) claims() {
	keep := claimFilters[w.show.Claims]
	filteredHeading(w, "CLAIMS", w.a.Claims, keep)
	if len(w.a.Claims) == 0 {
		w.line(2, w.noClaims(), w.t.dim)
	}
	for i, c := range w.a.Claims {
		if keep.keeps(c) {
			// Numbered in the whole list: the statements name claims by it.
			w.claimBlock(i+1, c)
		}
	}
}

func (w *auditWriter) noClaims() string {
	switch {
	case w.m.Error != "":
		return w.m.Error
	case w.m.Instant:
		return "An instant run states no claims to check."
	default:
		return "The analysis stated no claims."
	}
}

func (w *auditWriter) claimBlock(n int, c agent.Claim) {
	w.sb.WriteString("\n")
	w.raw(2, w.t.cyan("Claim #"+strconv.Itoa(n))+"  "+w.verdictTag(c.Status))
	w.line(4, c.Text, nil)
	for _, kv := range [][2]string{{"option", c.Option}, {"criterion", c.Criterion}, {"scope", c.Scope}} {
		if kv[1] != "" {
			w.line(4, kv[0]+": "+kv[1], w.t.dim)
		}
	}
	if c.AssertionStrength != "" {
		w.line(4, "assertion strength: "+c.AssertionStrength, w.t.dim)
	}
	verdicts := w.verdictsOf(c.ID)
	// The note is usually a verdict's reason, shown with it; it differs when
	// governance overruled the verdict (a quote in no page, two verdicts).
	if c.Note != "" && !w.noteIsAReason(c.Note, verdicts) {
		w.line(4, w.refs(c.Note), nil)
	}
	if s := w.clusters(w.m.SourceClusters, false, c.ID); s != "" {
		w.line(4, s, w.t.dim)
	}
	w.evidenceStrength(false, c.ID)
	w.staleness(c.ID)
	for _, s := range c.Sources {
		w.line(4, "cited: "+s, w.t.dim)
	}
	if len(verdicts) == 0 && !w.m.Instant {
		w.line(4, "The fact-check returned no verdict for this claim.", w.t.dim)
	}
	for _, i := range verdicts {
		w.verdict(i, c.Status)
	}
}

// verdictsOf are the indexes of the checker's verdicts on claim id: a
// passage names its verdict by index.
func (w *auditWriter) verdictsOf(id string) []int {
	if w.m.FactCheck == nil {
		return nil
	}
	var out []int
	for i, v := range w.m.FactCheck.Verdicts {
		if v.ID == id {
			out = append(out, i)
		}
	}
	return out
}

func (w *auditWriter) noteIsAReason(note string, verdicts []int) bool {
	for _, i := range verdicts {
		if w.m.FactCheck.Verdicts[i].Reason == note {
			return true
		}
	}
	return false
}

// verdict is one of the checker's judgements of a claim, with its quotes.
func (w *auditWriter) verdict(i int, final string) {
	v := w.m.FactCheck.Verdicts[i]
	head := w.t.dim("checker: ") + w.verdictTag(v.Status)
	if v.Status != final {
		head += w.t.dim("  (the result above supersedes it)")
	}
	w.raw(4, head)
	if v.Reason != "" {
		w.line(6, w.refs(v.Reason), nil)
	}
	if v.SweepNote != "" {
		w.line(6, v.SweepNote, w.t.dim)
	}
	for _, p := range w.m.Passages {
		if p.Verdict == i {
			w.passage(p)
		}
	}
}

// quoteTags are the page's QUOTE marks: whether a quote was found in the
// text the run saved of its source, and what that text was.
var quoteTags = map[string][2]string{
	"found":           {"ok", "✓ Quote found in page text"},
	"missing":         {"bad", "✗ Quote not found in page text"},
	"snippetFound":    {"warn", "~ Quote found in search snippet"},
	"snippetMissing":  {"bad", "✗ Quote not found in search snippet"},
	"abstractFound":   {"warn", "~ Quote found in abstract"},
	"abstractMissing": {"bad", "✗ Quote not found in abstract"},
	"nopage":          {"bad", "∅ No source text to check"},
}

func (w *auditWriter) passage(p MetaPassage) {
	w.line(6, "“"+p.Quote+"”", nil)
	tag := quoteTags[w.quoteState(p)]
	page := ""
	if p.Page != "" {
		page = " · " + p.Page
	}
	w.tagged(8, tag[1], w.toner(tag[0]), page, w.t.dim)
}

func (w *auditWriter) quoteState(p MetaPassage) string {
	if _, saved := w.m.Pages[p.Page]; p.Page == "" || !saved {
		return "nopage"
	}
	state := "found"
	if !p.Located {
		state = "missing"
	}
	if w.citation(p.Page).Status == "degraded" {
		if coverageOf(w.citation(p.Page).Paper) == tools.CoverageAbstract {
			return "abstract" + string(state[0]-'a'+'A') + state[1:]
		}
		return "snippet" + string(state[0]-'a'+'A') + state[1:]
	}
	return state
}

func (w *auditWriter) citation(url string) MetaCitation {
	for _, c := range w.m.Citations {
		if c.URL == url {
			return c
		}
	}
	return MetaCitation{URL: url, Status: "unverified"}
}

// provenanceTags are the page's PROVENANCE marks: how a source's text was
// obtained.
var provenanceTags = map[string][2]string{
	"ok":         {"ok", "✓ Fetched"},
	"degraded":   {"warn", "~ Snippet only"},
	"unverified": {"off", "∅ Never fetched"},
}

// sourceTagWidth is the provenance column's: the widest tag and a space.
const sourceTagWidth = 20

// sources writes each citation with how its text was obtained and whether
// the report cites it.
func (w *auditWriter) sources() {
	keep := sourceFilters[w.show.Sources]
	filteredHeading(w, "SOURCES", w.m.Citations, keep)
	if s := paperTotals(w.m.Citations); s != "" {
		w.line(2, s, nil)
	}
	for _, c := range w.m.Citations {
		if !keep.keeps(c) {
			continue
		}
		status := c.Status
		if status == "" {
			status = "unverified"
		}
		tag, ok := provenanceTags[status]
		if !ok {
			tag = [2]string{"off", "? Retrieval unknown"}
		}
		if t, ok := coverageTags[coverageOf(c.Paper)]; ok {
			tag = t
		}
		title := c.Title
		if title == "" {
			title = c.URL
		}
		w.source(tag, OneLine(title))
		addr := c.URL
		if !c.Cited {
			addr += " · not cited in the report"
		}
		w.line(4, addr, w.t.dim)
		if c.Paper != nil && paperLine(c.Paper) != "" {
			w.line(4, paperLine(c.Paper), w.t.dim)
		}
		if s := citationDates(c); s != "" {
			w.line(4, s, w.t.dim)
		}
	}
}

// source writes a source's tag and its title beside it. Only the title is
// wrapped, under itself: wrapping the whole row lost the tag's column and
// its colour.
func (w *auditWriter) source(tag [2]string, title string) {
	const indent = 2
	lines := []string{title}
	if w.width > 0 {
		lines = wrapWords(title, max(w.width-indent-sourceTagWidth-1, 1))
	}
	// Padded by columns: the marks are one column and three bytes.
	pad := strings.Repeat(" ", max(sourceTagWidth-dispWidth(tag[1]), 1))
	hang := "\n" + strings.Repeat(" ", indent+sourceTagWidth)
	w.sb.WriteString(strings.Repeat(" ", indent) + w.tone(tag[0], tag[1]) + pad + strings.Join(lines, hang) + "\n")
}

// revisitTags are the page's REVISIT marks: how a page chosen from an
// earlier run went when the run tried to read it again.
var revisitTags = map[string][2]string{
	RevisitRead:           {"ok", "✓ Read"},
	RevisitGone:           {"bad", "✗ Gone"},
	RevisitRefused:        {"bad", "✗ Refused"},
	RevisitUnreadable:     {"bad", "✗ Unreadable"},
	RevisitOutOfScope:     {"off", "∅ Out of scope"},
	RevisitTargetRejected: {"bad", "✗ Target rejected"},
	RevisitDuplicate:      {"off", "∅ Duplicate"},
	RevisitBudgetSkipped:  {"off", "∅ Budget skipped"},
	RevisitCancelled:      {"off", "∅ Cancelled"},
}

// revisits writes how each page the reader chose to read again went, in the
// order chosen. A run that chose none has no section.
func (w *auditWriter) revisits() {
	if len(w.m.Revisits) == 0 {
		return
	}
	w.heading("REVISITED PAGES", len(w.m.Revisits), "")
	for _, r := range w.m.Revisits {
		w.revisit(r)
	}
}

func (w *auditWriter) revisit(r RevisitOutcome) {
	tag, ok := revisitTags[r.Outcome]
	if !ok {
		tag = [2]string{"off", "? Outcome unknown"}
	}
	label := tag[1]
	if r.Code != "" {
		label += " (" + OneLine(r.Code) + ")"
	}
	w.revisitRow(label, w.toner(tag[0]), OneLine(r.URL))
	if r.ReadURL != "" {
		w.line(4, "now at "+r.ReadURL, w.t.dim)
	}
	date := "date unknown"
	if r.RunDate != nil {
		date = r.RunDate.Local().Format("2006-01-02")
	}
	w.line(4, "earlier run: "+date, w.t.dim)
	why := revisitWhy[r.Outcome]
	if r.Outcome == RevisitRead {
		why = strings.TrimPrefix(textLine(r), ": ")
	}
	if why != "" {
		w.line(4, why, nil)
	}
}

// revisitRow writes a revisit's outcome and the page's address beside it. An
// address too long for the row continues in its own column; one with too
// little room there for a readable piece of it wraps under the outcome.
func (w *auditWriter) revisitRow(label string, paint func(string) string, url string) {
	const indent, minRoom = 2, 20
	pad := strings.Repeat(" ", max(sourceTagWidth-dispWidth(label), 1))
	row := indent + dispWidth(label+pad)
	// An outcome with a code can be wider than its field, so the first line
	// may have less room than the ones under it.
	first, rest := w.width-row-1, w.width-indent-sourceTagWidth-1
	if w.width <= 0 || dispWidth(url) <= first || first < minRoom {
		w.tagged(indent, label, paint, pad+url, nil)
		return
	}
	head := wrapWords(url, first)[0]
	lines := append([]string{head}, wrapWords(strings.TrimPrefix(url, head), rest)...)
	hang := "\n" + strings.Repeat(" ", indent+sourceTagWidth)
	w.sb.WriteString(strings.Repeat(" ", indent) + paint(label) + pad + strings.Join(lines, hang) + "\n")
}

// conflicts writes what the conflict round searched for each contradicted or
// disputed claim, and what that came to. A run with none has no section.
func (w *auditWriter) conflicts() {
	r := w.m.ConflictRound
	if r == nil || len(r.Claims) == 0 {
		return
	}
	w.heading("CONFLICT FOLLOW-UPS", len(r.Claims), "")
	if r.Skipped != "" {
		w.line(2, "Not searched: "+r.Skipped+".", w.t.dim)
	}
	for _, c := range r.Claims {
		row := w.t.cyan(upperFirst(w.refs(c.Claim))) + "  " + w.verdictTag(c.Before)
		if c.After != c.Before {
			row += " → " + w.verdictTag(c.After)
		}
		w.raw(2, row)
		if c.Note != "" {
			w.line(4, c.Note, w.t.dim)
		}
		for _, s := range r.Searches {
			if slices.Contains(c.Searches, s.ID) {
				w.conflictSearch(s)
			}
		}
	}
}

func (w *auditWriter) conflictSearch(s ConflictSearch) {
	w.line(4, "searched: "+s.Query, nil)
	for _, p := range s.Pages {
		w.line(6, p, w.t.dim)
	}
	if len(s.Pages) == 0 {
		w.line(6, "found no page", w.t.dim)
	}
}

// repairs lists the citations taken out of the report for naming none of the
// run's sources, or sent to the page the run read (lintCitations). A report with none has no section.
func (w *auditWriter) repairs() {
	if len(w.m.CitationRepairs) == 0 {
		return
	}
	w.heading("CITATION REPAIRS", len(w.m.CitationRepairs), "citations of the report that did not name a page the run read")
	for _, r := range w.m.CitationRepairs {
		switch r.Kind {
		case repairLink:
			w.line(2, "Link made plain text: "+r.Text, nil)
			w.line(4, r.URL, w.t.dim)
		case repairAddress:
			w.line(2, "Link sent to the page the run read: "+r.Text, nil)
			w.line(4, r.URL, w.t.dim)
			w.line(4, "→ "+r.To, w.t.dim)
		default:
			w.line(2, "Marker removed: "+r.Text, nil)
		}
	}
}

// searches are the analysis's follow-up queries, which were never run.
func (w *auditWriter) searches() {
	var qs []string
	for _, q := range w.a.FollowUp {
		if OneLine(q) != "" {
			qs = append(qs, q)
		}
	}
	if len(qs) == 0 {
		return
	}
	w.heading("FURTHER SEARCHES", len(qs), "not run")
	w.line(2, "What the analysis would search next to settle what is still open.", w.t.dim)
	for _, q := range qs {
		if name := w.a.FollowUpNames[q]; name != "" {
			w.line(2, name, nil)
			w.line(4, q, w.t.dim)
			continue
		}
		w.line(2, q, nil)
	}
}
