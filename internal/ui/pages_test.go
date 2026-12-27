package ui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// manyFindings are n sources of an invented subject, each with a title and
// URL long enough to take a citation line of its own.
func manyFindings(n int) []agent.Finding {
	out := make([]agent.Finding, n)
	for i := range out {
		out[i] = agent.Finding{Query: "tide pool recovery", Title: fmt.Sprintf("Tide pool recovery after storm season, report %d", i),
			URL: fmt.Sprintf("https://pools.example/studies/recovery-after-storms/report-%d", i), Content: "c", Confidence: "high"}
	}
	return out
}

// A page target becomes the explanation's words from the real layout: more
// pages ask for more words, and the program's own sections (here a long
// citations list) take their share of the pages before the explanation.
func TestPageTargetBudgetsWordsFromTheLayout(t *testing.T) {
	plan := &Plan{Question: "How do tide pools recover after storms?"}
	a := &agent.Analysis{Answer: "They recover within two seasons."}
	few, many := manyFindings(3), manyFindings(50)
	words := func(pages int, findings []agent.Finding) int {
		n, _ := targetWords(pages, plan, a, nil, findings, nil)
		return n
	}
	five, ten := words(5, few), words(10, few)
	if five <= 0 || ten <= five {
		t.Errorf("5 pages = %d words, 10 pages = %d: want more words for more pages", five, ten)
	}
	// Ten pages are roughly twice five: the overhead is the same pages.
	if per := float64(ten-five) / 5; per < wordsPerPage()*0.8 || per > wordsPerPage()*1.2 {
		t.Errorf("five more pages added %.0f words a page, the layout holds %.0f", per, wordsPerPage())
	}
	if crowded := words(10, many); crowded >= ten {
		t.Errorf("50 citations left %d words of 10 pages, 3 left %d: the citations take no room", crowded, ten)
	}
	// A target the program's sections already fill still asks for a short
	// explanation, never none or a negative count.
	if got := words(1, manyFindings(50)); got != minPageWords {
		t.Errorf("1 page of 50 citations = %d words, want the floor %d", got, minPageWords)
	}
}

// The summarizer is asked for the page target as a budget the evidence
// decides, and a brief format's "keep it short" gives way to it.
func TestPageTargetShapesTheSummarizerInput(t *testing.T) {
	plan := newTestPlan("quick", nil)
	plan.Report = ReportSpec{Format: "brief", Pages: 10}
	res, err := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	in := res.Summary.Report
	m := regexp.MustCompile(`About (\d+) words for the explanation[^\n]*about 10 pages`).FindStringSubmatch(in)
	if m == nil {
		t.Fatalf("no page budget in the summarizer's input:\n%s", in)
	}
	if n, _ := strconv.Atoi(m[1]); n < 3000 {
		t.Errorf("10 pages asked %s words", m[1])
	}
	for _, not := range []string{"Keep it short", "About 300 words"} {
		if strings.Contains(in, not) {
			t.Errorf("%q beside a page target", not)
		}
	}
	if !strings.Contains(in, "end shorter rather than repeat") {
		t.Errorf("the target does not say to stop where the evidence does:\n%s", in)
	}
	if res.Summary.PagesAsked != 10 {
		t.Errorf("summary records %d pages asked, want 10", res.Summary.PagesAsked)
	}
}

// The page count a run reports is the PDF it wrote: the .json's pdf_pages
// and the .pdf's own page tree agree.
func TestSavedPageCountIsThePDFs(t *testing.T) {
	long := strings.Repeat("A paragraph of the explanation that runs on for a while to fill the page. ", 40) + "\n\n"
	res, err := Run(context.Background(), Options{
		Question: "q", Assistant: &fakeAssistant{summary: "## Answer\n\nYes.\n\n" + strings.Repeat(long, 12)},
		Report: ReportSpec{Pages: 5}, OutDir: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard, KeyScript: "\r",
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := LoadMeta(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := os.ReadFile(res.PDFPath)
	if err != nil {
		t.Fatal(err)
	}
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if m.PDFPages < 2 || m.PDFPages != pages || res.Report.PDFPages != pages {
		t.Errorf("pdf_pages %d, result %d, the PDF has %d", m.PDFPages, res.Report.PDFPages, pages)
	}
	if m.ReportSpec.Pages != 5 || MetaPagesNote(m) != fmt.Sprintf("%d pages, about 5 asked", pages) {
		t.Errorf("report_spec %+v, note %q", m.ReportSpec, MetaPagesNote(m))
	}
}

// The note says the count, the target, and the one cause of a short report
// the program knows; nothing for a run with no count.
func TestPDFPagesNote(t *testing.T) {
	for _, tc := range []struct {
		pages, asked int
		cut          bool
		want         string
	}{
		{0, 10, false, ""},
		{1, 0, false, "1 page"},
		{7, 0, false, "7 pages"},
		{8, 10, false, "8 pages, about 10 asked"},
		{4, 10, true, "4 pages, about 10 asked · the report was cut off at the model's output limit"},
	} {
		if got := PDFPagesNote(tc.pages, tc.asked, tc.cut, nil); got != tc.want {
			t.Errorf("PDFPagesNote(%d, %d, %v) = %q, want %q", tc.pages, tc.asked, tc.cut, got, tc.want)
		}
	}
}

// Images that move the PDF off its target are named, whichever way; those
// that do not, and a run with no target, say nothing of them.
func TestPDFPagesNoteNamesTheImages(t *testing.T) {
	for _, tc := range []struct {
		pages, asked, used, planned int
		want                        string
	}{
		{4, 3, 1, 1, "4 pages, about 3 asked · images take part of the pages asked"},
		{6, 5, 1, 0, "6 pages, about 5 asked · images take part of the pages asked"},
		{6, 5, 0, 3, "6 pages, about 5 asked"},
		{3, 5, 1, 3, "3 pages, about 5 asked · room was kept for 3 images, 1 used"},
		{2, 3, 0, 1, "2 pages, about 3 asked · room was kept for 1 image, 0 used"},
		{4, 5, 3, 3, "4 pages, about 5 asked"},
		{5, 5, 1, 3, "5 pages, about 5 asked"},
		{6, 0, 4, 0, "6 pages"},
	} {
		sel := &agent.ImageSelection{Approved: make([]agent.ReportImage, tc.used), Planned: tc.planned}
		if got := PDFPagesNote(tc.pages, tc.asked, false, sel); got != tc.want {
			t.Errorf("%+v: note %q", tc, got)
		}
	}
	cut := PDFPagesNote(3, 5, true, &agent.ImageSelection{Planned: 3})
	if want := "3 pages, about 5 asked · the report was cut off at the model's output limit · room was kept for 3 images, 0 used"; cut != want {
		t.Errorf("cut-off note %q, want %q", cut, want)
	}
}

// The card a finished run ends on says the PDF's pages and the target.
func TestCardShowsThePDFPages(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	res := testResult()
	res.PDFPages, res.Summary.PagesAsked, res.Summary.CutOff = 8, 10, true
	r.RenderCard(res, 4, 100, res.Timestamp)
	if !strings.Contains(buf.String(), "pdf  8 pages, about 10 asked · the report was cut off") {
		t.Errorf("card lacks the pages:\n%s", buf.String())
	}
	buf.Reset()
	res.PDFPages, res.Summary.CutOff, res.Images = 7, false, &agent.ImageSelection{Planned: 4}
	r.RenderCard(res, 4, 100, res.Timestamp)
	if !strings.Contains(buf.String(), "pdf  7 pages, about 10 asked · room was kept for 4 images, 0 used") {
		t.Errorf("card lacks the images' reason:\n%s", buf.String())
	}
}

// A saved run from before the count was kept loads, and says none; the
// fields are written only when set.
func TestMetaWithoutPageCountLoads(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/old.json"
	old := `{"version":"1","question":"q","timestamp":"2026-01-01T00:00:00Z","report":"r","report_spec":{"format":"brief","words":300},"citations":[]}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMeta(path)
	if err != nil || m.PDFPages != 0 || m.ReportCutOff || MetaPagesNote(m) != "" || m.ReportSpec != (ReportSpec{Format: "brief", Words: 300}) {
		t.Errorf("old run: %+v, %v", m, err)
	}
}

// routed reports a router that served the run by many models: the report's
// model line wraps over several lines.
type routed struct{ *fakeAssistant }

func (routed) ModelInfo() (string, string) { return "router/auto", "router.example" }
func (routed) ServedModels() []string {
	out := make([]string, 30)
	for i := range out {
		out[i] = fmt.Sprintf("vendor-%d/a-rather-long-model-name-%d", i, i)
	}
	return out
}

// The count is taken once the report has everything it prints: the model
// line, with the models a router served it by, comes last. Counted before
// it, a report that line pushed onto a new page was a page short.
func TestPageCountIncludesTheModelLine(t *testing.T) {
	for n := 1; n <= 120; n++ {
		lines := "## Answer\n\nYes.\n\n" + strings.Repeat("A line of the explanation.\n\n", n)
		res, err := NewDriver(routed{&fakeAssistant{summary: lines}}, &MultiSink{}, nil, 1).Run(context.Background(),
			newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
		if err != nil {
			t.Fatal(err)
		}
		bare := *res
		bare.Model, bare.Provider, bare.ServedBy = "", "", nil
		if reportPages(&bare) == reportPages(res) {
			continue
		}
		_, sub := ReportTitle(res.Title, res.Question)
		if _, pages := reportPDF(MarkdownReport(res), sub, drawnCharts(res.Analysis)); res.PDFPages != pages {
			t.Errorf("%d lines: pdf_pages %d, the PDF has %d", n, res.PDFPages, pages)
		}
		return
	}
	t.Fatal("no length where the model line moves the report onto another page")
}

// The brief shows the plan's page target beside the budgets, and nothing for
// a plan with none.
func TestBriefShowsThePageTarget(t *testing.T) {
	// 80 columns, a common terminal: the target sat at the end of the
	// settings row, after the budgets, and the terminal clipped it there.
	r := &Renderer{T: Theme{}, width: 80, rows: 24}
	r.plan = PlanFor("q", depthMode("quick"), []SubTopic{{Name: "a"}}, 0)
	for name, rows := range map[string][]string{"brief": r.briefHead(r.rows), "plan view": r.planView()} {
		if strings.Contains(strings.Join(rows, "\n"), "pdf") {
			t.Errorf("%s of a plan with no target shows one: %q", name, rows)
		}
	}
	r.plan.Report = ReportSpec{Pages: 10}
	for name, rows := range map[string][]string{"brief": r.briefHead(r.rows), "plan view": r.planView()} {
		if !slices.Contains(rows, "  pdf  about 10 pages") {
			t.Errorf("%s rows = %q, want the target on a row of its own", name, rows)
		}
		for _, row := range rows {
			if strings.Contains(row, "pdf") && len(row) > r.width {
				t.Errorf("%s target row %q is wider than %d columns", name, row, r.width)
			}
		}
	}
}

// A run stopped at its spending cap is delivered through partial, whose
// summary dropped the target, so the terminal card said "1 page" with no
// "about 10 asked" beside it.
func TestCappedRunKeepsThePagesAsked(t *testing.T) {
	a := &spender{fakeAssistant: &fakeAssistant{summary: "never written"},
		spent: agent.Spending{Tokens: 5000, Budget: agent.Budget{MaxTokens: 1000}}}
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}})
	plan.Report = ReportSpec{Pages: 10}
	res, err := NewDriver(a, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil || res.Summary == nil {
		t.Fatalf("capped run = %+v, %v; want it delivered", res, err)
	}
	if res.Summary.PagesAsked != 10 || res.PDFPages < 1 {
		t.Errorf("capped run: %d pages asked, %d in the PDF; want 10 and at least 1", res.Summary.PagesAsked, res.PDFPages)
	}
	var buf bytes.Buffer
	NewRenderer(&buf, Theme{}).RenderCard(res, 1, 100, res.Timestamp)
	if !strings.Contains(buf.String(), ", about 10 asked") {
		t.Errorf("card of a capped run lacks the target:\n%s", buf.String())
	}
}
