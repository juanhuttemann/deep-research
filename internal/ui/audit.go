package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// AuditOptions are how AuditText lays out a run's audit. Width is the
// terminal's, 0 for none: lines are then not wrapped, so a pipe gets one
// line per item to grep. Edited says the report on show is a saved edit,
// which no fact-check read. Claims and Sources are what to list of each, one
// of AuditClaims and AuditSources; empty is all.
type AuditOptions struct {
	Width   int
	Color   bool
	Edited  bool
	Claims  string
	Sources string
}

// AuditText is the serve page's Audit (renderAudit, web/static/js/audit.js) as terminal
// text, from a saved run alone: what passed and what was blocked and why,
// each claim's verdicts, reasons and quotes, where each source came from, how
// each revisited page went, and the searches the analysis would run next. The report keeps its claims in
// words; the audit numbers them as the page does ("Claim #1"), and the
// checker's own ids in a reason (c3, k1, r2) are turned into those numbers.
// The page's Figures and its evidence inspector are left out: see
// docs/surfaces.md.
func AuditText(m *Meta, o AuditOptions) string {
	w := newAuditWriter(m, o)
	w.header()
	w.units(false)
	w.units(true)
	w.claims()
	w.sources()
	w.revisits()
	w.conflicts()
	w.repairs()
	w.searches()
	return w.sb.String()
}

// auditUnit is a conclusion (k1…) or a recommendation (r1…), as the page's
// auditUnits lists them: conclusions first.
type auditUnit struct {
	id, kind string
	u        agent.Recommendation
}

type auditWriter struct {
	sb     strings.Builder
	t      Theme
	width  int
	edited bool
	// show holds the choice for each filtered section.
	show  AuditOptions
	m     *Meta
	a     *agent.Analysis
	claim map[string]int
	stmts []auditUnit
}

func newAuditWriter(m *Meta, o AuditOptions) *auditWriter {
	a := m.Analysis
	if a == nil {
		a = &agent.Analysis{}
	}
	w := &auditWriter{t: Theme{Enabled: o.Color}, width: o.Width, edited: o.Edited, show: o, m: m, a: a, claim: map[string]int{}}
	for i, c := range a.Claims {
		if _, dup := w.claim[c.ID]; !dup {
			w.claim[c.ID] = i + 1
		}
	}
	for i, u := range a.Conclusions {
		w.stmts = append(w.stmts, auditUnit{"k" + strconv.Itoa(i+1), "Conclusion", u})
	}
	for i, u := range a.Recommendations {
		w.stmts = append(w.stmts, auditUnit{"r" + strconv.Itoa(i+1), "Recommendation", u})
	}
	return w
}

// line writes s at indent, wrapped to the width when there is one, each
// line painted by paint (nil for none).
func (w *auditWriter) line(indent int, s string, paint func(string) string) {
	pad := strings.Repeat(" ", indent)
	lines := []string{OneLine(s)}
	if w.width > 0 {
		lines = wrapWords(s, max(w.width-indent-1, 1))
	}
	for _, l := range lines {
		if paint != nil {
			l = paint(l)
		}
		w.sb.WriteString(pad + l + "\n")
	}
}

// raw writes an already painted line: a label and its tag. One too wide for
// the terminal is wrapped as plain text, its colours dropped, since the wrap
// cannot carry escapes.
func (w *auditWriter) raw(indent int, s string) {
	if plain := stripANSI(s); w.width > 0 && indent+dispWidth(plain) >= w.width {
		w.line(indent, plain, nil)
		return
	}
	w.sb.WriteString(strings.Repeat(" ", indent) + s + "\n")
}

// tagged writes a tag and what follows it on the same row, each in its own
// paint (rest's nil for none). A row too wide for the terminal is wrapped as
// one text, and the tag keeps its paint over as many lines as it takes.
func (w *auditWriter) tagged(indent int, tag string, paint func(string) string, rest string, restPaint func(string) string) {
	if restPaint == nil {
		restPaint = func(s string) string { return s }
	}
	lines := []string{tag + rest}
	if w.width > 0 && indent+dispWidth(tag+rest) >= w.width {
		tag = OneLine(tag)
		lines = wrapWords(tag+rest, max(w.width-indent-1, 1))
	}
	pad := strings.Repeat(" ", indent)
	for _, l := range lines {
		// The tag's part of this line, then what follows it.
		n := min(len(tag), len(l))
		head, tail := l[:n], l[n:]
		tag = strings.TrimPrefix(tag[n:], " ")
		if head != "" {
			head = paint(head)
		}
		if tail != "" {
			tail = restPaint(tail)
		}
		w.sb.WriteString(pad + head + tail + "\n")
	}
}

func (w *auditWriter) heading(title string, n int, note string) {
	w.headingOf(title, strconv.Itoa(n), note)
}

func (w *auditWriter) headingOf(title, count, note string) {
	h := w.t.bold(fmt.Sprintf("%s (%s)", title, count))
	if note != "" {
		h += w.t.dim(" · " + note)
	}
	w.sb.WriteString("\n" + h + "\n")
}

func (w *auditWriter) header() {
	head, sub := ReportTitle(w.m.Title, w.m.Question)
	w.raw(0, w.t.bold("AUDIT"))
	w.line(2, head, w.t.bold)
	if sub != "" {
		w.line(2, sub, w.t.dim)
	}
	if w.m.Confidence != "" {
		w.raw(2, w.t.dim("confidence  ")+w.m.Confidence)
	}
	w.raw(2, w.stats())
	if w.a.Interpretation != "" {
		w.line(2, "Read as: "+w.a.Interpretation, nil)
	}
	if w.edited {
		w.line(2, "The report was edited after the run: this audit, like its fact-check, covers the original.", w.t.yellow)
	}
	if w.m.Error != "" {
		w.line(2, "The run did not finish: "+w.m.Error, w.t.yellow)
	}
	if warn := w.snippetWarning(); warn != "" {
		w.line(2, warn, w.t.yellow)
	}
}

// stats are the page's: passed, blocked, claims supported, sources fetched.
func (w *auditWriter) stats() string {
	passed, blocked := 0, 0
	for _, u := range w.stmts {
		if u.u.Blocked != "" {
			blocked++
		} else {
			passed++
		}
	}
	supported := 0
	for _, c := range w.a.Claims {
		if c.Status == statusSupported {
			supported++
		}
	}
	return fmt.Sprintf("%d passed · %d blocked · %d/%d claims supported · %d/%d sources fetched in full",
		passed, blocked, supported, len(w.a.Claims), w.fetched(), len(w.m.Citations))
}

func (w *auditWriter) fetched() int {
	n := 0
	for _, c := range w.m.Citations {
		if c.Status == "ok" {
			n++
		}
	}
	return n
}

// snippetWarning is the page's (sourceWarning, audit.js): with no page read in
// full, every claim was checked against a line or two of a search result, or
// against papers' abstracts.
func (w *auditWriter) snippetWarning() string {
	n := len(w.m.Citations)
	if n == 0 || w.fetched() > 0 {
		return ""
	}
	which := "all " + strconv.Itoa(n) + " sources are"
	if n == 1 {
		which = "the source is"
	}
	switch abstracts := abstractsIn(w.m.Citations); {
	case abstracts == n && n == 1:
		return "No paper was read in full: the source is an abstract, so each claim was checked against it, not the paper."
	case abstracts == n:
		return "No paper was read in full: " + which + " abstracts, so each claim was checked against those, not the papers."
	case abstracts > 0:
		return fmt.Sprintf("No page was read in full: of %d sources, %d abstract only and %d search snippets or never fetched, so each claim was checked against an abstract or a line or two, not the page.",
			n, abstracts, n-abstracts)
	}
	return "No page was read in full: " + which + " search snippets or never fetched, so each claim was checked against a line or two, not the page."
}

// units writes the approved statements (the Answer) or the blocked ones
// (Not established), with why each was blocked and the claims it rests on.
func (w *auditWriter) units(blocked bool) {
	var list []auditUnit
	for _, u := range w.stmts {
		if (u.u.Blocked != "") == blocked {
			list = append(list, u)
		}
	}
	if blocked {
		w.heading("NOT ESTABLISHED", len(list), "")
	} else {
		w.heading("ANSWER", len(list), "")
	}
	if len(list) == 0 {
		w.line(2, w.noUnits(blocked), w.t.dim)
	}
	for _, u := range list {
		w.unit(u)
	}
}

func (w *auditWriter) noUnits(blocked bool) string {
	switch {
	case blocked:
		return "Nothing was blocked."
	case w.m.Instant:
		return "Not fact-checked: an instant run answers in one call."
	default:
		return "No statement passed the fact-check."
	}
}

func (w *auditWriter) unit(u auditUnit) {
	head := u.kind + " #" + u.id[1:]
	if u.u.Revises != "" {
		if name := w.unitName(u.u.Revises); name != "" {
			head += " · revised from " + strings.ToLower(name)
		} else {
			head += " · revised; earlier statement unavailable"
		}
	}
	w.sb.WriteString("\n")
	w.line(2, head, w.t.cyan)
	w.line(4, unitText(u.u), nil)
	if u.u.Blocked != "" {
		w.line(4, "Why it was blocked: "+w.refs(u.u.Blocked), w.t.red)
	} else if s := w.clusters(w.m.SourceClusters, true, u.id); s != "" {
		w.line(4, s, w.t.dim)
	}
	if u.u.Blocked == "" {
		w.evidenceStrength(true, u.id)
	}
	if len(u.u.Claims) == 0 {
		return
	}
	w.raw(4, w.t.dim(fmt.Sprintf("Based on %d %s:", len(u.u.Claims), plural(len(u.u.Claims), "claim", "claims"))))
	for _, id := range u.u.Claims {
		w.basis(id, slices.Contains(u.u.Failed, id))
	}
}

// basis is one claim a statement rests on: its number and verdict.
func (w *auditWriter) basis(id string, failed bool) {
	n, ok := w.claim[id]
	if !ok {
		w.raw(6, w.t.red("missing claim")+w.t.dim(" (the saved analysis has no "+id+")"))
		return
	}
	s := fmt.Sprintf("Claim #%d  %s", n, w.verdictTag(w.a.Claims[n-1].Status))
	if failed {
		s += "  " + w.t.red("blocks this statement")
	}
	w.raw(6, s)
}

// unitText is the page's: a conclusion's statement, or the choice and when.
func unitText(u agent.Recommendation) string {
	if u.Statement != "" {
		return u.Statement
	}
	s := "Choose " + u.Choose
	if u.When != "" {
		s += " when " + u.When
	}
	return s
}

func (w *auditWriter) unitName(id string) string {
	for _, u := range w.stmts {
		if u.id == id {
			return u.kind + " #" + id[1:]
		}
	}
	return ""
}

// auditRef is an id the checker writes in its reasons: c3, c3.1, k1, r2.
var auditRef = regexp.MustCompile(`\b[ckr]\d+(?:\.\d+)?\b`)

// refs rewrites the ids in a reason to the audit's numbers, leaving an id
// that names nothing in the run as it was: a guessed name would be wrong.
func (w *auditWriter) refs(s string) string {
	return auditRef.ReplaceAllStringFunc(s, func(id string) string {
		if n, ok := w.claim[id]; ok {
			return "claim #" + strconv.Itoa(n)
		}
		if name := w.unitName(id); name != "" {
			return strings.ToLower(name)
		}
		return id
	})
}

// clusters is the page's clusterLine: the sites or owners a claim or an
// approved statement rests on, "" for a run that saved no count.
func (w *auditWriter) clusters(sc *SourceClusters, units bool, id string) string {
	if sc == nil {
		return ""
	}
	list := sc.Claims
	if units {
		list = sc.Units
	}
	for _, c := range list {
		if c.ID != id || c.Clusters == nil {
			continue
		}
		if len(c.Clusters) == 1 {
			return "Sources: all from " + c.Clusters[0]
		}
		return fmt.Sprintf("Sources: %d distinct sites or owners", len(c.Clusters))
	}
	return ""
}

// tones are the page's tag classes as colours.
func (w *auditWriter) tone(tone, s string) string {
	switch tone {
	case "ok":
		return w.t.green(s)
	case "warn":
		return w.t.yellow(s)
	case "bad":
		return w.t.red(s)
	}
	return w.t.gray(s)
}

// toner is tone as a paint for line and tagged.
func (w *auditWriter) toner(tone string) func(string) string {
	return func(s string) string { return w.tone(tone, s) }
}

// verdictMarks are the page's VERDICT marks and tones; the words are
// claimLabel's, which a test holds to the page's.
var verdictMarks = map[string][2]string{
	statusSupported:    {"✓", "ok"},
	statusPartial:      {"~", "warn"},
	statusDisputed:     {"≈", "warn"},
	statusContradicted: {"✗", "bad"},
	statusInsufficient: {"?", "off"},
	statusUnsourced:    {"∅", "off"},
}

func (w *auditWriter) verdictTag(status string) string {
	mark, ok := verdictMarks[status]
	if !ok {
		mark = [2]string{"?", "off"}
	}
	label := claimLabel(status)
	return w.tone(mark[1], mark[0]+" "+strings.ToUpper(label[:1])+label[1:])
}
