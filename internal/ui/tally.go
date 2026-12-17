package ui

import (
	"fmt"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// claimLabels are the claim statuses in the order a count of them reads, in
// the words the serve page's Audit marks each claim with (VERDICT in
// web/static/js/util.js, held to these by TestFactCheckLabelsMatchTheAudit).
var claimLabels = []struct{ status, label string }{
	{statusSupported, "supported"},
	{statusPartial, "partly supported"},
	{statusDisputed, "sources disagree"},
	{statusContradicted, "contradicted by sources"},
	{statusInsufficient, "not enough evidence"},
	{statusUnsourced, "no retrieved source"},
}

// uncheckedLabel is a claim with no status the program knows, as in a run
// saved before claims had one.
const uncheckedLabel = "not checked"

// FactCheckCounts says how many of the run's claims ended with each status,
// "18 supported · 2 partly supported", and "" for a run that states no
// claims, as an instant one. It counts what the run concluded of each claim,
// as the Audit does, not the checker's verdicts: governance overrules a
// verdict whose quote is in no page. Statuses no claim has are left out, so
// the counts add up to the claims.
func FactCheckCounts(a *agent.Analysis) string {
	if a == nil {
		return ""
	}
	counts := map[string]int{}
	for _, c := range a.Claims {
		counts[claimLabel(c.Status)]++
	}
	var parts []string
	add := func(label string) {
		if n := counts[label]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}
	for _, l := range claimLabels {
		add(l.label)
	}
	add(uncheckedLabel)
	return strings.Join(parts, countSep)
}

// countSep stands between two counts.
const countSep = " · "

// wrapCounts breaks the counts onto rows of at most width columns, between
// two counts: broken anywhere, a number ended one row and its words began the
// next. One count wider than the row is broken as words are.
func wrapCounts(counts string, width int) []string {
	if counts == "" {
		return nil
	}
	width = max(width, 8)
	var rows []string
	row := ""
	for _, c := range strings.Split(counts, countSep) {
		switch {
		case row == "":
			row = c
		case dispWidth(row+countSep+c) <= width:
			row += countSep + c
		default:
			rows = append(rows, wrapWords(row, width)...)
			row = c
		}
	}
	return append(rows, wrapWords(row, width)...)
}

func claimLabel(status string) string {
	for _, l := range claimLabels {
		if l.status == status {
			return l.label
		}
	}
	return uncheckedLabel
}

// FactCheckLine is the counts as a paragraph of Markdown, "" when there are
// none. edited says they stand under a saved edit, whose text no fact-check
// read: unlabelled, they vouched for it.
func FactCheckLine(a *agent.Analysis, edited bool) string {
	counts := FactCheckCounts(a)
	if counts == "" {
		return ""
	}
	label := "Fact-check"
	if edited {
		label += " (original)"
	}
	return "**" + label + ":** " + counts + "\n\n"
}

// writeFactCheck writes the counts and names each claim the sources
// contradict: the one result that says the analysis had something wrong, not
// only unproven.
func writeFactCheck(sb *strings.Builder, a *agent.Analysis, edited bool) {
	line := FactCheckLine(a, edited)
	if line == "" {
		return
	}
	sb.WriteString(line)
	named := false
	for _, c := range a.Claims {
		if c.Status != statusContradicted {
			continue
		}
		named = true
		fmt.Fprintf(sb, "- Contradicted by sources: %s\n", escapeInline(OneLine(c.Text)))
	}
	if named {
		sb.WriteString("\n")
	}
}
