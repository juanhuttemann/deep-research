package ui

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// minPageWords is the least explanation a page target asks for: a target
// the program's own sections already fill (a run with many sources asked
// for two pages) still gets an explanation, a short one.
const minPageWords = 200

// targetWords is the explanation's word budget for a report of about pages
// PDF pages: the pages the report's own sections (title, answer, key
// figures, fact-check, citations) leave, measured by laying them out as the
// PDF will, times the words a page of the explanation holds. A fixed
// words-per-page figure missed by as much as the citations list is long.
func targetWords(pages int, plan *Plan, analysis *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding) int {
	skeleton := withFigures(withAnswer(&agent.Summary{}, analysis), analysis)
	md := MarkdownReport(&agent.ResearchResult{
		Question: plan.Question, Title: plan.Title, Findings: findings, Analysis: analysis, FactCheck: fc,
		Summary: skeleton, Clarifications: plan.Clarifications,
	})
	_, sub := ReportTitle(plan.Title, plan.Question)
	left := float64(pages) - reportExtent(md, sub, drawnCharts(analysis))
	// Rounded to fifty: the figure is a target, and "about 2437 words"
	// claimed a precision the layout does not have.
	return max(int(math.Round(left*wordsPerPage()/50))*50, minPageWords)
}

// wordsPerPage is how many words a page of explanation holds: sample prose,
// with the headings, lists and paragraph breaks a report's explanation has,
// laid out as the PDF is. Measured, not written down, so a change to the
// PDF's type or margins changes it too.
var wordsPerPage = sync.OnceValue(func() float64 {
	md := pageSample()
	return float64(len(strings.Fields(PlainMarkdown(md)))) / reportExtent(md, "", nil)
})

// pageSample is about 2000 words of an explanation's shape: a section of
// four paragraphs of about 90 words, a short list, a sub-section, then the
// next section.
func pageSample() string {
	const para = "The evidence on this point comes from several independent sources, and they agree on the" +
		" direction of the effect while differing on its size. Two of the studies measured it directly over a" +
		" period of several years, with samples large enough to separate it from seasonal variation, and" +
		" reported figures within a few percent of each other. A third relied on reported estimates, which" +
		" explains part of the gap. Where the sources disagree, the difference follows from what each one" +
		" counted rather than from a conflict about the underlying facts."
	const item = "- A specific mechanism, figure or example the checked claims support, in a sentence."
	var sb strings.Builder
	for s := 1; s <= 5; s++ {
		fmt.Fprintf(&sb, "## Section %d on one part of the question\n\n", s)
		for range 2 {
			sb.WriteString(para + "\n\n")
		}
		sb.WriteString(strings.Repeat(item+"\n", 3) + "\n")
		fmt.Fprintf(&sb, "### A narrower point in section %d\n\n", s)
		for range 2 {
			sb.WriteString(para + "\n\n")
		}
	}
	return sb.String()
}

// reportPages is how many pages result's PDF has: the export's layout of
// its Markdown, without writing the PDF.
func reportPages(result *agent.ResearchResult) int {
	if result.Summary == nil {
		return 0
	}
	_, sub := ReportTitle(result.Title, result.Question)
	md, n := MarkdownReport(result), 0
	withRegion(md, sub, func() {
		n = len(layoutPDF(subtitled(parsePDFBlocks(md, drawnCharts(result.Analysis), imageRasters(result.Images)), sub != "")))
	})
	return n
}

// PDFPagesNote is a finished run's PDF length as the terminal's card and
// the serve page say it: "8 pages, about 10 asked", with the known reason
// when the report is short of them. The one reason the program knows is a
// report the provider cut off; a report short for want of evidence is the
// summarizer's call, and its limits section says so in the report. "" for
// a run with no page count (older runs, one with no report).
func PDFPagesNote(pages, asked int, cutOff bool) string {
	if pages <= 0 {
		return ""
	}
	note := fmt.Sprintf("%d %s", pages, plural(pages, "page", "pages"))
	if asked > 0 {
		note += fmt.Sprintf(", about %d asked", asked)
	}
	if cutOff {
		note += countSep + "the report was cut off at the model's output limit"
	}
	return note
}

// MetaPagesNote is PDFPagesNote for a saved run.
func MetaPagesNote(m *Meta) string {
	return PDFPagesNote(m.PDFPages, m.ReportSpec.Pages, m.ReportCutOff)
}

// PagesTargetNote is the plan's page target as its review shows it, beside
// the budgets: "pdf about 10 pages", "" for none. It is shown, not offered:
// words, pages and tables are chosen with the question.
func PagesTargetNote(p *Plan) string {
	if p == nil || p.Report.Pages <= 0 {
		return ""
	}
	return fmt.Sprintf("about %d %s", p.Report.Pages, plural(p.Report.Pages, "page", "pages"))
}
