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

// pageBudget is how a page target is shared: the explanation's words, and
// how many images room is kept for beside them. Zero without a target.
type pageBudget struct{ words, images int }

// imageLimit is how many images the report may have: what the target keeps
// room for, or the program's own limit without one.
func (b pageBudget) imageLimit(spec ReportSpec) int {
	if spec.Pages > 0 {
		return b.images
	}
	return maxReportImages
}

// pageBudgetFor is plan's page budget, images being the space of those the
// report may get.
func pageBudgetFor(plan *Plan, analysis *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, images []imageSpace) pageBudget {
	if plan.Report.Pages <= 0 {
		return pageBudget{}
	}
	words, n := targetWords(plan.Report.Pages, plan, analysis, fc, findings, images)
	return pageBudget{words: words, images: n}
}

// targetWords is the explanation's word budget for a report of about pages
// PDF pages: the pages the report's own sections (title, answer, key
// figures, fact-check, citations) leave, measured by laying them out as the
// PDF will, times the words a page of the explanation holds. A fixed
// words-per-page figure missed by as much as the citations list is long.
//
// The images are chosen once the report is written, for its paragraphs, so
// the budget keeps room for those of images that take at most half of the
// pages left, and always for one: a target of a page or two can still be
// passed by the one image it allows. It returns how many that is.
func targetWords(pages int, plan *Plan, analysis *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, images []imageSpace) (words, placed int) {
	table := planTable(plan, analysis, fc, runPassages(fc, findings))
	skeleton := withFigures(withComparison(withAnswer(&agent.Summary{}, analysis), analysis, table), analysis)
	md := MarkdownReport(&agent.ResearchResult{
		Question: plan.Question, Title: plan.Title, Findings: findings, Analysis: analysis, FactCheck: fc,
		Summary: skeleton, Clarifications: plan.Clarifications,
	})
	_, sub := ReportTitle(plan.Title, plan.Question)
	left := float64(pages) - reportExtent(md, sub, drawnCharts(analysis))
	placed, taken := imagesWithin(images, left/2)
	left -= taken
	// Rounded to fifty: the figure is a target, and "about 2437 words"
	// claimed a precision the layout does not have.
	return max(int(math.Round(left*wordsPerPage()/50))*50, minPageWords), placed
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
// the serve page say it: "8 pages, about 10 asked", with the known reasons
// when it misses them: a report the provider cut off, and its images, which
// take pages, or were fewer than the target kept room for. A report short
// for want of evidence is the summarizer's call, and its limits section
// says so in the report. "" for a run with no page count (older runs, one
// with no report).
func PDFPagesNote(pages, asked int, cutOff bool, images *agent.ImageSelection) string {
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
	return note + imagePagesNote(pages, asked, images)
}

// imagePagesNote is how the images moved the PDF off its page target, ""
// when they did not.
func imagePagesNote(pages, asked int, images *agent.ImageSelection) string {
	if asked <= 0 || images == nil {
		return ""
	}
	used := len(images.Approved)
	switch {
	case pages > asked && used > 0:
		return countSep + "images take part of the pages asked"
	case pages < asked && used < images.Planned:
		return countSep + fmt.Sprintf("room was kept for %d %s, %d used", images.Planned, plural(images.Planned, "image", "images"), used)
	}
	return ""
}

// MetaPagesNote is PDFPagesNote for a saved run.
func MetaPagesNote(m *Meta) string {
	return PDFPagesNote(m.PDFPages, m.ReportSpec.Pages, m.ReportCutOff, m.Images)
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
