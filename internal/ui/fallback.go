package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// Which claims a short report is written from, and the report the program
// writes itself when the report call fails.

const (
	// shortReportWords is the longest explanation whose claims are picked for
	// it: a longer one has room for what the analysis found.
	shortReportWords = 600
	// wordsPerClaim and minShortClaims size the pick: a claim with its link
	// and what it means for the question takes about this much.
	wordsPerClaim  = 25
	minShortClaims = 6
)

// shortClaimCount is how many claims a report in the shape spec is written
// from, 0 for all of them. budget is the words a page target leaves.
func shortClaimCount(spec ReportSpec, budget int) int {
	words := cmp.Or(spec.Words, reportPresets[spec.Format].words)
	if spec.Pages > 0 {
		words = budget
	}
	if words <= 0 || words > shortReportWords {
		return 0
	}
	return max(words/wordsPerClaim, minShortClaims)
}

// shortened is a with the claims a short report is written from: those behind
// the approved statements, whatever their number, then the best backed until
// there are n. Claims the analysis set against each other stay or go
// together: one alone would read as settled. The analysis itself keeps all.
func shortened(a *agent.Analysis, findings []agent.Finding, n int) *agent.Analysis {
	strength := evidenceStrength(a, findings)
	if n <= 0 || strength == nil || len(a.Claims) <= n {
		return a
	}
	score := map[string]int{}
	for _, s := range strength.Claims {
		score[s.ID] = s.Score
	}
	keep, used := map[string]bool{}, approvedClaims(a)
	take := func(g []string) {
		for _, id := range g {
			keep[id] = true
		}
	}
	var rest [][]string
	for _, g := range conflictGroups(a) {
		if slices.ContainsFunc(g, func(id string) bool { return used[id] }) {
			take(g)
		} else {
			rest = append(rest, g)
		}
	}
	best := func(g []string) int {
		top := 0
		for _, id := range g {
			top = max(top, score[id])
		}
		return top
	}
	slices.SortStableFunc(rest, func(x, y []string) int { return best(y) - best(x) })
	for _, g := range rest {
		if len(keep)+len(g) <= n {
			take(g)
		}
	}
	if len(keep) == 0 {
		return a
	}
	out := *a
	out.Claims = slices.DeleteFunc(slices.Clone(a.Claims), func(c agent.Claim) bool { return !keep[c.ID] })
	return &out
}

// conflictGroups are the claims' IDs in order, those joined by a conflict, or
// by a chain of them, in one group.
func conflictGroups(a *agent.Analysis) [][]string {
	var named [][]string
	for _, c := range a.Conflicts {
		named = append(named, c.Claims)
	}
	return joined(a.Claims, named)
}

// joined are the claims' IDs in order, those that conflicts, sets of IDs, link
// in one group.
func joined(claims []agent.Claim, conflicts [][]string) [][]string {
	group := map[string]int{}
	var out [][]string
	for _, c := range claims {
		if _, dup := group[c.ID]; !dup {
			group[c.ID] = len(out)
			out = append(out, []string{c.ID})
		}
	}
	for _, ids := range conflicts {
		first := -1
		for _, id := range ids {
			i, ok := group[id]
			switch {
			case !ok || i == first:
			case first < 0:
				first = i
			default:
				for _, moved := range out[i] {
					group[moved] = first
				}
				out[first], out[i] = append(out[first], out[i]...), nil
			}
		}
	}
	return slices.DeleteFunc(out, func(g []string) bool { return len(g) == 0 })
}

// bothSidesNote tells the report call which of its claims disagree: with few
// words to spend it kept the side it liked. "" when none do.
func bothSidesNote(a *agent.Analysis) string {
	pairs := openConflicts(a)
	if len(pairs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\nThe sources disagree on the claims listed together here. However short the report, where it" +
		" states one, it names the other side too, in a few words with its link, or leaves out both:\n")
	for _, ids := range pairs {
		fmt.Fprintf(&sb, "  - %s\n", strings.Join(ids, " / "))
	}
	return sb.String()
}

// fallbackReport is the report made from the checked claims alone, for a run
// whose report call failed: the answer as in any report, then what the sources
// support with a passage for each claim, where they disagree, and what stays
// open. No model reads or writes any of it. a's claims are not changed. For an
// analysis that stated none, they are the statements the check split its prose
// into: the prose itself has sentences nothing vouches for.
func fallbackReport(plan *Plan, a *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding) *agent.Summary {
	from, judged := a, fc
	if len(a.Claims) == 0 {
		from, judged = proseClaims(a, fc, findings)
	}
	passages := runPassages(judged, findings)
	words := 0
	if plan.Report.Pages > 0 {
		words = pageBudgetFor(plan, a, fc, findings, nil).words
	}
	d := newDisputes(from, judged, passages)
	shown := shortened(printable(from, d), findings, shortClaimCount(plan.Report, words))
	checked := checkedSection(shown, d, judged, findings, passages)
	if checked == "" && decidedAnswer(a) == "" {
		checked = "## " + label(a, "answer") + "\n\n" + label(a, noApprovalEvidence) + "\n"
	}
	var parts []string
	for _, s := range []string{checked, disagreementSection(shown, d), openSection(a)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	sum := withAnswer(&agent.Summary{Report: strings.Join(parts, "\n")}, a)
	return withFigures(withComparison(sum, a, planTable(plan, a, fc, passages)), a)
}

// printable is a with only the claims the fallback report prints: those the
// check supported and the sides of an open disagreement. The others, picked
// for a short report, would take the places of supported ones and then be left
// out.
func printable(a *agent.Analysis, d *disputes) *agent.Analysis {
	out := *a
	out.Claims = slices.DeleteFunc(slices.Clone(a.Claims), func(c agent.Claim) bool {
		return !d.disputed(c.ID) && (c.Status != statusSupported || factText(c.Text) == "")
	})
	return &out
}

// hasFallback reports whether the fact-check left something to make the
// fallback report of.
func hasFallback(a *agent.Analysis, fc *agent.FactCheckResult, checkErr error) bool {
	return a != nil && (len(a.Claims) > 0 || hasProseVerdicts(fc, checkErr))
}

// proseClaims is a with the statements the check split its prose into as its
// claims, each with the status its quotes earned (proseEntries) and the pages
// they are on, and the check with its verdicts named as those claims are.
func proseClaims(a *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding) (*agent.Analysis, *agent.FactCheckResult) {
	out, judged := *a, *fc
	out.Claims, out.Conflicts, judged.Verdicts = nil, nil, slices.Clone(fc.Verdicts)
	entries := proseEntries(fc.Verdicts, findings, fetchedPages(findings))
	pages := map[int][]string{}
	for _, p := range runPassages(fc, findings) {
		// Every quote of a supported one was found, if only in a page's title,
		// which passages does not read.
		if p.Page != "" && (p.Located || entries[p.Verdict].status == statusSupported) {
			pages[p.Verdict] = appendNew(pages[p.Verdict], p.Page)
		}
	}
	for i, e := range entries {
		// The checker made the IDs up, and may have used one twice.
		id := fmt.Sprintf("p%d", i+1)
		judged.Verdicts[i].ID = id
		out.Claims = append(out.Claims, agent.Claim{ID: id, Text: e.text, Status: e.status, Sources: pages[i]})
	}
	return &out, &judged
}

// checkedSection lists the supported claims the sources agree on, best backed
// first, under the option or criterion each is about.
func checkedSection(a *agent.Analysis, d *disputes, fc *agent.FactCheckResult, findings []agent.Finding, passages []MetaPassage) string {
	score := map[string]int{}
	if s := evidenceStrength(a, findings); s != nil {
		for _, c := range s.Claims {
			score[c.ID] = c.Score
		}
	}
	claims := slices.DeleteFunc(supportedClaims(a), func(c agent.Claim) bool { return d.disputed(c.ID) || factText(c.Text) == "" })
	if len(claims) == 0 {
		return ""
	}
	slices.SortStableFunc(claims, func(x, y agent.Claim) int { return score[y.ID] - score[x.ID] })
	byOption := slices.ContainsFunc(claims, func(c agent.Claim) bool { return factText(c.Option) != "" })
	var names []string
	groups := map[string][]agent.Claim{}
	for _, c := range claims {
		name := factText(c.Criterion)
		if byOption {
			name = factText(c.Option)
		}
		key := columnKey(name)
		if groups[key] == nil {
			names = append(names, name)
		}
		groups[key] = append(groups[key], c)
	}
	// Claims about nothing in particular come first, where no heading of
	// another group can claim them.
	slices.SortStableFunc(names, func(x, y string) int { return btoi(x != "") - btoi(y != "") })
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s\n", label(a, "checked_claims"))
	for _, name := range names {
		if name != "" {
			fmt.Fprintf(&sb, "\n### %s\n", mdText(name))
		}
		sb.WriteString("\n")
		for _, c := range groups[columnKey(name)] {
			c = d.claims[c.ID]
			sb.WriteString("- " + claimLine(claimValue(c)) + quoteFor(c, fc, passages) + "\n")
		}
	}
	return sb.String()
}

// claimLine is a claim as a sentence with its sources after it.
func claimLine(v TableValue) string {
	if v.Quote {
		return valueMarkdown(v) + sourceLinks(v.Sources)
	}
	return endSentence(mdText(v.Text)) + sourceLinks(v.Sources)
}

// quoteFor is the first passage the fact-check found for a claim, "" for one
// it needed none for, with a link to its page when the claim has others too.
func quoteFor(c agent.Claim, fc *agent.FactCheckResult, passages []MetaPassage) string {
	for _, p := range passages {
		if fc != nil && p.Located && p.Verdict < len(fc.Verdicts) && fc.Verdicts[p.Verdict].ID == c.ID &&
			fc.Verdicts[p.Verdict].Status == statusSupported && OneLine(p.Quote) != "" {
			quote := ": “" + mdText(clipQuote(p.Quote)) + "”"
			if len(c.Sources) > 1 {
				quote += sourceLinks([]string{p.Page})
			}
			return quote
		}
	}
	return ""
}

// disagreementSection lists what the sources disagree on, every side of each:
// claims linked by several disagreements are one entry, or a claim between two
// others would be printed with the first and its quarrel with the second lost.
func disagreementSection(a *agent.Analysis, d *disputes) string {
	var sb strings.Builder
	for _, ids := range joined(a.Claims, openConflicts(a)) {
		if !d.disputed(ids[0]) {
			continue
		}
		lines := []string{}
		for _, v := range d.stated(ids) {
			lines = appendNew(lines, claimLine(v))
		}
		sb.WriteString("- " + strings.Join(lines, "\n  - ") + "\n")
	}
	if sb.Len() == 0 {
		return ""
	}
	return "## " + label(a, "disagreements") + "\n\n" + sb.String()
}

// openSection lists the gaps the analysis named.
func openSection(a *agent.Analysis) string {
	var sb strings.Builder
	for _, g := range a.Gaps {
		if g = factText(g); g != "" {
			sb.WriteString("- " + endSentence(mdText(g)) + "\n")
		}
	}
	if sb.Len() == 0 {
		return ""
	}
	return "## " + label(a, "open_questions") + "\n\n" + sb.String()
}

func runPassages(fc *agent.FactCheckResult, findings []agent.Finding) []MetaPassage {
	_, ps := passages(&agent.ResearchResult{Findings: findings, FactCheck: fc})
	return ps
}

// planTable is the table the program writes into the report, nil when the
// plan asked for no columns.
func planTable(plan *Plan, a *agent.Analysis, fc *agent.FactCheckResult, passages []MetaPassage) *ReportTable {
	columns := plan.Report.TableColumns()
	if columns == nil {
		return nil
	}
	return buildTable(a, fc, passages, columns, cmp.Or(plan.Title, plan.Question))
}

// withComparison puts the program's table after the answer section, or last in
// a report whose answer the program did not write.
func withComparison(sum *agent.Summary, a *agent.Analysis, t *ReportTable) *agent.Summary {
	section, answer := comparisonSection(a, t), decidedAnswer(a)
	if section == "" || !strings.HasPrefix(sum.Report, answer) {
		return sum
	}
	if answer == "" {
		sum.Report = strings.TrimLeft(strings.TrimRight(sum.Report, "\n")+"\n\n"+section, "\n")
		return sum
	}
	rest := strings.TrimLeft(sum.Report[len(answer):], "\n")
	sum.Report = answer + "\n" + section
	if rest != "" {
		sum.Report += "\n" + rest
	}
	return sum
}
