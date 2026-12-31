package ui

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/text/unicode/norm"
)

func TestFinalResultRetainsReportedUsage(t *testing.T) {
	fa := &fakeAssistant{tokensPerCall: 40}
	sink := &MultiSink{}
	d := NewDriver(fa, sink, nil, 1)
	res, err := d.Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var usage struct {
		Tokens int `json:"tokens"`
	}
	if err := json.Unmarshal(data, &usage); err != nil {
		t.Fatal(err)
	}
	if usage.Tokens != fa.TokensUsed() {
		t.Errorf("result tokens = %d, provider reported %d", usage.Tokens, fa.TokensUsed())
	}
	last := sink.Timeline[len(sink.Timeline)-1]
	if last.Type != Report || last.Tokens != usage.Tokens || last.Sources != len(res.Findings) {
		t.Errorf("final event differs from result: %+v", last)
	}
}

func TestCompletedBranchesExportFullProgress(t *testing.T) {
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, nil, 1)
	res, err := d.Run(context.Background(), newTestPlan("standard", []agent.SubTopic{{ID: "1", Name: "Basics"}}))
	if err != nil {
		t.Fatal(err)
	}
	meta := BuildMeta(res, sink.Timeline, "standard", res.Tokens, len(res.Findings))
	if len(meta.Notes) != 1 || meta.Notes[0].State != "done" || meta.Notes[0].Progress != 100 {
		t.Errorf("completed branch exports unfinished progress: %+v", meta.Notes)
	}
}

func TestArtifactNamesSurviveOldHashCollision(t *testing.T) {
	// Both questions have the same 80-character stem. Find a collision in
	// the old 24-bit suffix, then exercise all three artifact writers.
	seen := map[[3]byte]string{}
	var questions []string
	for i := 0; i < 100000; i++ {
		q := strings.Repeat("a", 80) + fmt.Sprint(i)
		h := sha256.Sum256([]byte(q))
		key := [3]byte{h[0], h[1], h[2]}
		if prev, ok := seen[key]; ok {
			questions = []string{prev, q}
			break
		}
		seen[key] = q
	}
	if len(questions) != 2 {
		t.Fatal("collision fixture not found")
	}
	dir := t.TempDir()
	paths := map[string]bool{}
	for _, q := range questions {
		res := &agent.ResearchResult{Question: q, Summary: &agent.Summary{Report: q}}
		for _, write := range []func(*agent.ResearchResult, string) (string, error){saveMarkdown, savePDF,
			func(r *agent.ResearchResult, dir string) (string, error) {
				return saveMeta(BuildMeta(r, nil, "quick", 0, 0), dir)
			},
		} {
			path, err := write(res, dir)
			if err != nil {
				t.Fatal(err)
			}
			if paths[path] {
				t.Errorf("different questions overwrite %s", path)
			}
			paths[path] = true
		}
	}
}

func TestSourceCategoriesRespectURLBoundaries(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/org/repo":                       "",
		"https://gitlab.com/user":                           "",
		"https://github.com/org/repo/issues/1":              "",
		"https://example.com/?url=https://docs.example.org": "",
		"https://example.com/github.com/docs.fake":          "",
		"https://notarxiv.org/paper":                        "",
		"https://arxiv.org.evil.example/paper":              "",
		"https://investor.anything.com":                     "",
		"https://my-news.example.com":                       "",
		"https://sci-hub.se/paper":                          "",
		"https://www.mit.edu/research":                      "Education",
		"https://cs.stanford.edu":                           "Education",
		"https://plato.stanford.edu/entries/logic":          "Reference",
		"https://docs.python.org/3":                         "Documentation",
		"https://developer.mozilla.org/en-US":               "Documentation",
		"https://go.dev/doc/effective_go":                   "Documentation",
		"https://example.com/docs":                          "Documentation",
		"https://example.com/docstrings":                    "",
		"https://NEWS.YCOMBINATOR.COM:443/item?id=1":        "Forums / Q&A",
		"https://news.example.com/story":                    "News / Media",
		"https://www.bbc.co.uk/news":                        "News / Media",
		"https://www.sec.gov/filing":                        "Financial / Filings",
		"https://pubmed.ncbi.nlm.nih.gov/123":               "Academic / Pre-prints",
		"https://www.energy.gov":                            "Government",
	} {
		t.Run(raw, func(t *testing.T) {
			if got := categorize(raw); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// The tree keys nodes by sub-agent ID, so the ID invented for an empty one
// must not land on an ID a real sub-agent already uses: the two branches would
// merge and the run would report fewer sub-agents than it ran.
func TestSyntheticSubAgentIDsNeverCollide(t *testing.T) {
	r := NewRenderer(discard{}, Theme{})
	r.apply(Event{Type: SubAgent, SubID: "n2", SubName: "Real", SubState: "running"})
	r.apply(Event{Type: SubAgent, SubID: "", SubName: "Anonymous", SubState: "running"})
	r.apply(Event{Type: SubAgent, SubID: "", SubName: "Another", SubState: "running"})
	if len(r.order) != 3 || len(r.nodes) != 3 {
		t.Fatalf("sub-agents merged: %v", r.order)
	}
	names := map[string]bool{}
	for _, n := range r.nodes {
		names[n.Name] = true
	}
	for _, want := range []string{"Real", "Anonymous", "Another"} {
		if !names[want] {
			t.Errorf("lost sub-agent %q: %v", want, names)
		}
	}
}

// Unverified findings are model-written, and a model routinely writes a bare
// "example.com/page". DomainOf already resolves those for the citation list,
// so the category card must not file them all under "Other".
func TestSourceCategoriesAcceptSchemelessURLs(t *testing.T) {
	for raw, want := range map[string]string{
		"www.example-university.edu/research": "Education",
		"docs.example.org/guide":              "Documentation",
		"//news.example.com/story":            "News / Media",
		"mailto:someone@example.com":          "",
		"not a url":                           "",
	} {
		if got := categorize(raw); got != want {
			t.Errorf("categorize(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDisplayWidthDoesNotAllocate(t *testing.T) {
	// AllocsPerRun counts the whole process. Provider and UI tests can
	// leave asynchronous cleanup running, so measure in the same race-
	// instrumented test binary with no unrelated tests active.
	if os.Getenv("DRSH_WIDTH_ALLOC_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDisplayWidthDoesNotAllocate$")
		cmd.Env = append(os.Environ(), "DRSH_WIDTH_ALLOC_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated width allocation check: %v\n%s", err, out)
		}
		return
	}
	s := strings.Repeat("\x1b[31m名字 café\x1b[0m ", 50)
	if n := testing.AllocsPerRun(100, func() { dispWidth(s) }); n != 0 {
		t.Errorf("width scan allocated %g times", n)
	}
}

func TestQueryBudgetUsesUnicodeColumns(t *testing.T) {
	q, facet := strings.Repeat("界", 30), strings.Repeat("研", 30)
	got := subQueries(q, agent.SubTopic{Name: facet})[0]
	want := q + " " + strings.Repeat("研", 19)
	if got != want || !utf8.ValidString(got) || dispWidth(got) > maxQueryLen {
		t.Errorf("query = %q (%d columns), want %q", got, dispWidth(got), want)
	}
}

func TestExportsDoNotRepeatOpeningSummary(t *testing.T) {
	for _, report := range []string{
		"# A Model-Written Title\n\n## Executive Summary\n\nOpening paragraph.\n\n## Details\n\nMore evidence.",
		"# Research Report: Question\n\n## Executive Summary\n\nOpening paragraph.\n\n## Details\n\nMore evidence.",
		"Opening paragraph.\n\n## Details\n\nMore evidence.",
		"# Question\n\n## Executive Summary\n\nOpening paragraph.\n\nMore summary context.\n\n## Details\n\nMore evidence.",
	} {
		res := &agent.ResearchResult{Question: "Question", Summary: &agent.Summary{Executive: "Opening paragraph.", Report: report}}
		md := MarkdownReport(res)
		if strings.Count(md, "Opening paragraph.") != 1 || strings.Count(md, "## Executive Summary") != 1 {
			t.Errorf("duplicated executive summary:\n%s", md)
		}
		if strings.Count(md, "# Question\n") != 1 || strings.Contains(md, "# Research Report:") {
			t.Errorf("duplicate title:\n%s", md)
		}
		if strings.Contains(report, "More summary context.") && !strings.Contains(md, "More summary context.") {
			t.Error("lost summary continuation")
		}
		path, err := savePDF(res, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		pdf, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(pdf), "Opening paragraph.") != 1 {
			t.Error("PDF repeats summary")
		}
	}
}

// The same duplication as the Markdown-heading case, for the bold heading
// models write just as often: the export must not add its own "## Executive
// Summary" above a report that already opens with one.
func TestExportsKeepEmphasizedExecutiveHeadingOnce(t *testing.T) {
	for _, heading := range []string{"**Executive Summary**", "__Resumen ejecutivo__"} {
		res := &agent.ResearchResult{Question: "Question", Summary: &agent.Summary{
			Executive: "Opening paragraph.",
			Report:    heading + "\n\nOpening paragraph.\n\n## Details\n\nMore evidence.",
		}}
		md := MarkdownReport(res)
		if strings.Count(md, "Opening paragraph.") != 1 {
			t.Errorf("%s: duplicated executive summary:\n%s", heading, md)
		}
		if !strings.Contains(md, heading) {
			t.Errorf("%s: lost the report's own heading:\n%s", heading, md)
		}
		if strings.Contains(md, "## Executive Summary") {
			t.Errorf("%s: added a second executive heading:\n%s", heading, md)
		}
	}
}

func TestPDFRendersMarkdownAsReadableText(t *testing.T) {
	res := &agent.ResearchResult{Question: "Question", Summary: &agent.Summary{Report: "# Heading\n\nA **bold** and *italic* [source](https://example.com).\n\n- `code_value`\n\n```go\nx := 2 * 3\n```"}}
	path, err := savePDF(res, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pdf := string(data)
	for _, raw := range []string{"# Heading", "**bold**", "*italic*", "[source]", "`code_value`", "```"} {
		if strings.Contains(pdf, raw) {
			t.Errorf("PDF contains Markdown syntax %q", raw)
		}
	}
	for _, text := range []string{"Heading", "bold", "italic", "source", "https://example.com", "code_value", "x := 2 * 3"} {
		if !strings.Contains(pdf, text) {
			t.Errorf("PDF lost %q", text)
		}
	}
}

func TestMarkdownTablesRenderWithoutSourceDelimiters(t *testing.T) {
	var drawn []string
	for _, tx := range pdfTexts(t, buildReportPDF("| Read:Write Ratio | Choice |\n| --- | --- |\n| 1:1 | **Mutex** |\n| 10:1 | RWMutex |\n", "", nil)) {
		drawn = append(drawn, tx.text)
	}
	got := strings.Join(drawn, " ")
	if strings.ContainsAny(got, "|*") || strings.Contains(got, "---") {
		t.Errorf("table contains Markdown source delimiters: %q", got)
	}
	for _, want := range []string{"Read:Write Ratio", "Choice", "1:1", "10:1", "Mutex", "RWMutex"} {
		if !strings.Contains(got, want) {
			t.Errorf("table lost %q: %q", want, got)
		}
	}
}

func TestExportsRetainLocalizedExecutiveSummaryOnce(t *testing.T) {
	summary := "La elección depende de la carga."
	res := &agent.ResearchResult{Question: "¿Cuándo elegir Mutex?", Summary: &agent.Summary{
		Executive: summary,
		Report:    "# Reporte de investigación\n\n## Resumen ejecutivo\n\n" + summary + "\n\n## Detalles\n\nMedir antes de elegir.",
	}}
	got := MarkdownReport(res)
	if strings.Count(got, summary) != 1 {
		t.Errorf("localized summary duplicated:\n%s", got)
	}
	if !strings.Contains(got, "## Resumen ejecutivo") {
		t.Errorf("localized heading lost:\n%s", got)
	}
}

// Results rejected as off-topic must be visible in the run, and must not be
// counted, cited or charged against the source budget. A filter nobody can
// see is indistinguishable from a search that found nothing.
func TestOffTopicResultsAreReportedButNotCounted(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Alpha"}}
	plan := newTestPlan("quick", topics)
	q := subQueries(plan.Question, topics[0])[0]
	fa := &fakeAssistant{
		planTopics: topics,
		skipped: map[string][]agent.SkippedSource{
			q: {{URL: "https://viveros.example/1", Domain: "viveros.example", Title: "Wholesale nursery price list", Score: 0.05}},
		},
	}
	sink := &MultiSink{}
	d := NewDriver(fa, sink, nil, 1)
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Findings {
		if f.URL == "https://viveros.example/1" {
			t.Error("off-topic source reached the findings")
		}
	}
	var reported, line Event
	for _, e := range sink.Timeline {
		if e.Type == Verify && e.Status == "offtopic" {
			reported = e
		}
		if e.Type == Info && e.SubID == "1" && strings.Contains(e.Detail, "off-topic") {
			line = e
		}
		if e.Type == Citation && e.SourceURL == "https://viveros.example/1" {
			t.Error("off-topic source was cited")
		}
	}
	if reported.URL != "https://viveros.example/1" {
		t.Fatalf("off-topic source never reported: %+v", sink.Timeline)
	}
	// One line per search names them; a line per result buried the log.
	if !strings.Contains(line.Detail, "1 of 2 results off-topic: viveros.example") {
		t.Errorf("off-topic results have no readable line: %q", line.Detail)
	}
	last := sink.Timeline[len(sink.Timeline)-1]
	if last.Sources != len(res.Findings) {
		t.Errorf("source count %d includes off-topic results (%d findings)", last.Sources, len(res.Findings))
	}
}

// A live run retrieved 22 sources, the report cited 7, and the export listed
// all 22 under "Citations" — presenting pages the report never used, noise
// included, as the evidence behind it. What was cited and what was merely
// retrieved are different claims and must read differently.
func TestExportSeparatesCitedSourcesFromRetrieved(t *testing.T) {
	res := &agent.ResearchResult{
		Question: "Question",
		Summary:  &agent.Summary{Report: "## Executive Summary\n\nBody cites [one](https://cited.example/a) source."},
		Findings: []agent.Finding{
			{Title: "Cited", URL: "https://cited.example/a", Status: "ok"},
			{Title: "Unused", URL: "https://unused.example/b", Status: "ok"},
			{Title: "Noise", URL: "https://noise.example/c", Status: "ok"},
		},
	}
	md := MarkdownReport(res)
	if !strings.Contains(md, "## Citations (1)") {
		t.Errorf("citation count claims sources the report never used:\n%s", md)
	}
	// The sources fetched and not cited are the audit's: the sidecar marks
	// them, the report lists what it cites.
	for _, url := range []string{"https://unused.example/b", "https://noise.example/c"} {
		if strings.Contains(md, url) {
			t.Errorf("%s listed in the report:\n%s", url, md)
		}
	}

	meta := BuildMeta(res, nil, "quick", 0, 3)
	byURL := map[string]bool{}
	for _, c := range meta.Citations {
		byURL[c.URL] = c.Cited
	}
	if !byURL["https://cited.example/a"] || byURL["https://unused.example/b"] {
		t.Errorf("sidecar does not record which sources the report cited: %+v", meta.Citations)
	}
}

// When the report embeds no links at all, nothing distinguishes cited from
// retrieved, so the export must not claim the report cited nothing.
func TestExportKeepsOneListWhenReportCitesNothing(t *testing.T) {
	res := &agent.ResearchResult{
		Question: "Question",
		Summary:  &agent.Summary{Report: "## Executive Summary\n\nA report with no inline links."},
		Findings: []agent.Finding{{Title: "One", URL: "https://a.example/1", Status: "ok"}},
	}
	md := MarkdownReport(res)
	if !strings.Contains(md, "## Citations (1)") || strings.Contains(md, "Other Sources Retrieved") {
		t.Errorf("split a report that cites nothing:\n%s", md)
	}
}

// strings.Contains(body, "") is always true, so a finding with no URL was
// marked cited whatever the report said — and that one "cited" source was
// enough to defeat the fallback above, demoting every real source.
func TestURLlessFindingIsNotCited(t *testing.T) {
	res := &agent.ResearchResult{
		Question: "Question",
		Summary:  &agent.Summary{Report: "## Executive Summary\n\nA report with no inline links."},
		Findings: []agent.Finding{
			{Title: "One", URL: "https://a.example/1", Status: "ok"},
			{Title: "Model recollection"},
		},
	}
	for _, c := range citations(res, res.Summary.Report) {
		if c.Cited {
			t.Errorf("%q marked cited by a report that links nothing", c.Title)
		}
	}
	if md := MarkdownReport(res); !strings.Contains(md, "## Citations (2)") || strings.Contains(md, "Other Sources Retrieved") {
		t.Errorf("a URL-less finding split a report that cites nothing:\n%s", md)
	}
}

// A branch can finish having contributed nothing — its results were all noise,
// or all pages another branch had already claimed. Reporting "complete" for
// those exactly as for a branch that gathered five sources lets a plan lose a
// whole facet while every branch still reads as done.
type contributionRun struct {
	fa            *fakeAssistant
	sink          *MultiSink
	res           *agent.ResearchResult
	winner, loser string
	names         map[string]string
}

// runContributionScenario runs three branches: two race for the same page, so
// one contributes it and the other finds it already cited, and a third has
// every result rejected as off-topic.
func runContributionScenario(t *testing.T) contributionRun {
	t.Helper()
	shared := "https://shared.example/page"
	topics := []agent.SubTopic{{ID: "1", Name: "Alpha"}, {ID: "2", Name: "Beta"}, {ID: "3", Name: "Gamma"}}
	plan := newTestPlan("quick", topics)
	qa, qb, qc := subQueries(plan.Question, topics[0])[0], subQueries(plan.Question, topics[1])[0], subQueries(plan.Question, topics[2])[0]
	fa := &fakeAssistant{
		planTopics: topics,
		findings: map[string][]agent.Finding{
			qa: {{Title: "Only source", URL: shared}},
			qb: {{Title: "Same page again", URL: shared}},
			qc: {},
		},
		signals: map[string][]agent.SourceSignal{
			qa: {{URL: shared, Domain: "shared.example", Status: "ok"}},
			qb: {{URL: shared, Domain: "shared.example", Status: "ok"}},
		},
		skipped: map[string][]agent.SkippedSource{
			qc: {{URL: "https://viveros.example/1", Domain: "viveros.example", Score: 0.04}},
		},
	}
	sink := &MultiSink{}
	res, err := NewDriver(fa, sink, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	// Either branch may win the race for the shared page; the winner is
	// whichever one emitted the citation.
	run := contributionRun{fa: fa, sink: sink, res: res, winner: "1", loser: "2",
		names: map[string]string{"1": "Alpha", "2": "Beta", "3": "Gamma"}}
	for _, e := range sink.Timeline {
		if e.Type == Citation && e.SubID == "2" {
			run.winner, run.loser = "2", "1"
		}
	}
	return run
}

func TestBranchesReportWhatTheyContributed(t *testing.T) {
	run := runContributionScenario(t)
	lines := map[string]string{}
	for _, e := range run.sink.Timeline {
		if e.Type == SubAgent && e.SubState == "done" {
			lines[e.SubID] = e.Line
		}
	}
	if lines[run.winner] != "complete" {
		t.Errorf("contributing branch reported %q", lines[run.winner])
	}
	if !strings.Contains(lines[run.loser], "already cited") {
		t.Errorf("all-duplicate branch reported %q", lines[run.loser])
	}
	if !strings.Contains(lines["3"], "no relevant sources") {
		t.Errorf("all-off-topic branch reported %q", lines["3"])
	}
}

func TestExportedNotesRecordBranchContribution(t *testing.T) {
	run := runContributionScenario(t)
	meta := BuildMeta(run.res, run.sink.Timeline, "quick", run.res.Tokens, len(run.res.Findings))
	got := map[string]int{}
	for _, n := range meta.Notes {
		got[n.SubID] = n.Sources
	}
	if got[run.winner] != 1 || got[run.loser] != 0 || got["3"] != 0 {
		t.Errorf("exported notes do not record contribution: %+v", meta.Notes)
	}
}

// The analysis can only report a facet that came back empty if it is told
// which ones did: the findings list shows what was gathered, never what was
// planned and missed. A facet whose page another had just cited found it
// too, and is not one: only the pages its search knew were cited counted,
// so the one that lost a race for a page was named as finding nothing.
func TestAnalysisIsToldWhichSubTopicsFoundNothing(t *testing.T) {
	run := runContributionScenario(t)
	analyzed := unmarked.Replace(run.fa.analyzed)
	if !strings.Contains(analyzed, "  - "+run.names["3"]) {
		t.Errorf("analyze prompt never names uncovered sub-topic %q:\n%s", run.names["3"], run.fa.analyzed)
	}
	for _, id := range []string{run.winner, run.loser} {
		if strings.Contains(analyzed, "  - "+run.names[id]) {
			t.Errorf("analyze prompt lists %q, which found the shared page, as uncovered:\n%s", run.names[id], run.fa.analyzed)
		}
	}
}

// Planning is one model call with nothing on screen behind it. The spinner
// showed only elapsed time, so a 30-second wait gave no clue what was being
// waited on — or that it had been retried.
func TestSpinnerShowsWhatPlanningIsWaitingOn(t *testing.T) {
	// The spinner repaints from its own goroutine, so the test's reads have to
	// be synchronised with them — a plain bytes.Buffer is a data race here.
	buf := &syncBuffer{}
	set, stop := spin(buf, "Planning research")
	set("asking a-model for sub-topics")
	// The frame is repainted on a ticker; wait for one carrying the status.
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(buf.String(), "asking a-model") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	out := buf.String()
	if !strings.Contains(out, "Planning research") {
		t.Errorf("spinner lost its message: %q", out)
	}
	if !strings.Contains(out, "asking a-model for sub-topics") {
		t.Errorf("spinner never showed the live status: %q", out)
	}
	if !strings.HasSuffix(out, "\r"+eraseLine) {
		t.Errorf("spinner left its row on screen: %q", out)
	}
}

// The assistant reports which model it is asking, and reports a retry. Both
// happen during planning, and both used to go nowhere: the progress logger was
// only wired afterwards, for the research phase.
func TestPlanningSurfacesAssistantProgress(t *testing.T) {
	fa := &progressDuringPlan{fakeAssistant: &fakeAssistant{}, msg: "asking test-model for sub-topics"}
	var stderr bytes.Buffer
	o := Options{Question: "q", Assistant: fa, Stderr: &stderr, Stdout: &stderr, DepthMode: "quick"}.withDefaults()
	if _, err := o.buildPlan(context.Background(), Clarified{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "asking test-model") {
		t.Errorf("planning hid the assistant's progress: %q", stderr.String())
	}
}

// progressDuringClarify reports progress from inside Clarify.
type progressDuringClarify struct {
	*fakeAssistant
	logf func(string)
}

func (p *progressDuringClarify) SetProgress(logf func(string)) { p.logf = logf }

func (p *progressDuringClarify) Clarify(ctx context.Context, question string) ([]agent.Question, error) {
	p.logf(agent.ClarifyLabel + " — thinking · 0:07")
	return p.fakeAssistant.Clarify(ctx, question)
}

// The terminal's "Checking the question" spinner dropped the call's progress.
// The spinner names the step, so the status is shown without its own label.
func TestCheckingTheQuestionShowsItsProgress(t *testing.T) {
	fa := &progressDuringClarify{fakeAssistant: &fakeAssistant{}}
	var stderr bytes.Buffer
	o := Options{Question: "q", Assistant: fa, Stderr: &stderr, Stdout: &stderr}.withDefaults()
	if _, err := o.askClarifier(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := stderr.String(); got != "Checking the question\nthinking · 0:07\n" {
		t.Errorf("stderr = %q", got)
	}
}

// Once the plan call reported a status a second, a retry notice was replaced
// the moment the next attempt started: the clock began again with no reason.
func TestRetryNoticeStaysBesideTheStatus(t *testing.T) {
	for keep, want := range map[bool]string{
		true:  "thinking · 0:01 · retrying planner (attempt 2 of 3)",
		false: "thinking · 0:01",
	} {
		var got string
		log := callProgress(func(s string) { got = s }, keep)
		log("asking m for sub-topics")
		log(agent.PlanLabel + " — thinking · 0:09")
		if got != "thinking · 0:09" {
			t.Errorf("before a retry the row reads %q", got)
		}
		log("retrying planner (attempt 2 of 3)")
		log(agent.PlanLabel + " — thinking · 0:01")
		if got != want {
			t.Errorf("keepRetry=%v: the row reads %q, want %q", keep, got, want)
		}
	}
}

// progressDuringPlan reports a progress message from inside Plan, the way the
// real assistant does when it starts the call and when it retries.
type progressDuringPlan struct {
	*fakeAssistant
	msg  string
	logf func(string)
}

func (p *progressDuringPlan) SetProgress(logf func(string)) { p.logf = logf }

func (p *progressDuringPlan) Plan(ctx context.Context, question string, b agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	if p.logf != nil {
		p.logf(p.msg)
	}
	return p.fakeAssistant.Plan(ctx, question, b, nil)
}

// syncBuffer is a bytes.Buffer safe to read while a goroutine writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The planner was asked for "3-6 sub-topics" whatever the depth tier, and the
// run's total budget is per-branch sources times however many it returned. So
// the tier set depth-per-branch while the model set breadth, and their product
// could invert the tiers: quick over six sub-topics gathered more than deep
// over three. Breadth is part of what "deep" means and belongs to the tier.
func TestDepthTierSetsPlanBreadth(t *testing.T) {
	seen := map[string]int{}
	for _, tier := range DepthModes {
		fa := &breadthRecorder{fakeAssistant: &fakeAssistant{}}
		plan, err := NewPlanner(fa, tier).Plan(context.Background(), "q")
		if err != nil {
			t.Fatal(err)
		}
		if fa.asked.Max != tier.SubTopics || fa.asked.Exact || tier.SubTopics == 0 {
			t.Errorf("%s: planner asked for %+v, want up to the tier's %d", tier.Key, fa.asked, tier.SubTopics)
		}
		seen[tier.Key] = plan.MaxSources
	}
	// Whole-run budget must rise with the tier, which it cannot do while the
	// model decides breadth.
	if seen["quick"] >= seen["standard"] || seen["standard"] >= seen["deep"] {
		t.Errorf("depth tiers are not monotonic: %+v", seen)
	}
}

// Models treat a requested count as a suggestion. A tier that asked for three
// and got eight would silently run eight sub-agents.
func TestPlanBreadthIsCappedAtTheTier(t *testing.T) {
	tier := DepthModes[0] // quick
	fa := &breadthRecorder{fakeAssistant: &fakeAssistant{}, over: 8}
	plan, err := NewPlanner(fa, tier).Plan(context.Background(), "q")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.SubTopics) != tier.SubTopics {
		t.Errorf("planner returned %d sub-topics, want them capped at %d", len(plan.SubTopics), tier.SubTopics)
	}
}

// breadthRecorder records the sub-topic count it was asked for, and can return
// more than that to stand in for a model ignoring the request.
type breadthRecorder struct {
	*fakeAssistant
	asked agent.Breadth
	over  int
	// scope is the scope the planner answers with.
	scope string
	// give, when set, is how many sub-topics to return, standing in for a
	// planner that chose fewer than its ceiling.
	give int
}

func (r *breadthRecorder) Plan(ctx context.Context, question string, b agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	r.asked = b
	n := cmp.Or(r.give, b.Max)
	if r.over > 0 {
		n = r.over
	}
	out := make([]agent.SubTopic, n)
	for i := range out {
		out[i] = agent.SubTopic{ID: fmt.Sprint(i + 1), Name: fmt.Sprintf("Topic %d", i+1)}
	}
	return agent.Outline{SubTopics: out, Scope: r.scope}, nil
}

// Analyze, fact-check and summarize each re-embed every finding's content, so
// the prompt — and the call — grow with the whole run. A live run hit the
// 2-minute model deadline during analyze and retried at 4 minutes, discarding
// the two minutes already spent. Per-finding content is now bounded, which
// bounds the phase.
func TestPostResearchPromptsBoundFindingContent(t *testing.T) {
	long := strings.Repeat("é", 4000) // multi-byte: truncation must not split a rune
	findings := make([]agent.Finding, 20)
	for i := range findings {
		findings[i] = agent.Finding{Title: "T", URL: "https://a.example/x", Content: long}
	}
	analysis := &agent.Analysis{Answer: "answer"}
	for name, prompt := range map[string]string{
		"analyze":    analyzePrompt("q", findings, nil),
		"fact-check": factCheckPrompt("claims", findings, true, nil),
		"summarize":  summarizePrompt("q", analysis, nil, findings, true),
	} {
		t.Run(name, func(t *testing.T) {
			if !utf8.ValidString(prompt) {
				t.Error("truncation split a UTF-8 rune")
			}
			if n := len([]rune(long)); strings.Contains(prompt, long[:n]) {
				t.Error("a finding's full content reached the prompt")
			}
			// Twenty sources must not carry twenty times the per-source cap.
			if got, limit := len(prompt), 20*maxPromptFindingChars*2; got > limit {
				t.Errorf("prompt is %d bytes, want it bounded under %d", got, limit)
			}
			if !strings.Contains(prompt, "truncated") {
				t.Error("truncation is not marked, so the model cannot tell the source was cut")
			}
		})
	}
}

// Short findings must survive untouched: the cap exists to bound a runaway
// prompt, not to trim every source.
func TestShortFindingsAreNotTruncated(t *testing.T) {
	content := "a short but complete source excerpt"
	prompt := analyzePrompt("q", []agent.Finding{{Title: "T", URL: "u", Content: content}}, nil)
	if !strings.Contains(prompt, content) || strings.Contains(prompt, "truncated") {
		t.Errorf("short content was altered:\n%s", prompt)
	}
}

// Sub-agent concurrency was a literal 3 in ui.Run, so the budget a caller
// asked for was dropped on the floor: a deep plan always searched
// three-at-a-time, however many sub-topics it had. It is a configured budget
// now, and it has to survive the trip from Options to the driver.
func TestOptionsCarryConcurrencyIntoTheRun(t *testing.T) {
	// Four sub-topics with a budget of four: a run still capped at three
	// could never reach a peak of four.
	ca := &countingAssistant{Assistant: &fakeAssistant{
		planTopics: []agent.SubTopic{
			{ID: "1", Name: "Alpha"}, {ID: "2", Name: "Beta"},
			{ID: "3", Name: "Gamma"}, {ID: "4", Name: "Delta"},
		},
	}}
	var out, errOut bytes.Buffer
	if _, err := Run(context.Background(), Options{
		Question:    "does the budget reach the fan-out?",
		Assistant:   ca,
		Concurrency: 4,
		Quiet:       true,
		OutDir:      t.TempDir(),
		Stdout:      &out,
		Stderr:      &errOut,
		Bell:        func(string) {},
	}); err != nil {
		t.Fatal(err)
	}
	if peak := ca.peak(); peak != 4 {
		t.Errorf("peak concurrency = %d, want 4: Options.Concurrency never reached the driver", peak)
	}
}

// ---- --jsonl --silent -----------------------------------------------------

// announce checked Quiet before JSONL, so `--jsonl --silent` wrote a rendered
// Markdown report into the middle of the event stream and the stream that is
// documented as machine-readable no longer parsed.
func TestJSONLStreamStaysParseableUnderSilent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	_, err := Run(context.Background(), Options{
		Question:  "How will solid-state batteries commercialize?",
		Assistant: &fakeAssistant{summary: "# A report\n\nWith prose in it."},
		DepthMode: "quick",
		JSONL:     true,
		Quiet:     true,
		OutDir:    t.TempDir(),
		Stdout:    &stdout,
		Stderr:    &stderr,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected an event stream, got %q", stdout.String())
	}
	for i, ln := range lines {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("stdout line %d is not an event: %q", i+1, ln)
		}
	}
}

// ---- event phases ---------------------------------------------------------

// phaseProbe emits a phase-less progress line from inside each post-research
// phase, exactly as the assistant's progress logger does when a model call
// reports which model it is asking or that it is retrying.
type phaseProbe struct {
	*fakeAssistant
	emit func(Event)
}

func (p phaseProbe) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	p.emit(Event{Type: Info, Detail: "analyze progress"})
	return p.fakeAssistant.Analyze(ctx, prompt)
}

func (p phaseProbe) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	p.emit(Event{Type: Info, Detail: "fact-check progress"})
	return p.fakeAssistant.FactCheck(ctx, claims)
}

func (p phaseProbe) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	p.emit(Event{Type: Info, Detail: "summarize progress"})
	return p.fakeAssistant.Summarize(ctx, prompt)
}

// Every event that named no phase was stamped "Research", so a retry during
// Analyze, Fact-Check or Summarize was filed in the JSONL timeline under a
// phase that had already finished.
func TestPhaselessEventsCarryTheRunningPhase(t *testing.T) {
	sink := &MultiSink{}
	d := NewDriver(nil, sink, nil, 1)
	d.Agent = phaseProbe{fakeAssistant: &fakeAssistant{}, emit: d.emit}
	if _, err := d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Alpha"}})); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"analyze progress":    "Analyze",
		"fact-check progress": "Fact-Check",
		"summarize progress":  "Summarize",
	}
	seen := map[string]string{}
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Info {
			seen[e.Detail] = e.Phase
		}
	}
	for detail, phase := range want {
		if seen[detail] != phase {
			t.Errorf("%q recorded in phase %q, want %q", detail, seen[detail], phase)
		}
	}
}

// ---- timeline export ------------------------------------------------------

// writeArtifacts ranged over the live timeline while the key reader could
// still emit into it.
func TestTimelineSnapshotIsSafeWhileEmitting(t *testing.T) {
	sink := &MultiSink{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			sink.Emit(Event{Type: Info, Detail: "late"})
		}
	}()
	for i := 0; i < 200; i++ {
		for _, e := range sink.TimelineSnapshot() {
			_ = e.Detail
		}
	}
	<-done
}

// ---- the --sources pin ----------------------------------------------------

// Editing the sub-topic list re-derived the budget from the depth tier, so
// pressing "e" or "x" after --sources 9 silently reverted every branch to the
// tier default — the reduction --sources exists to report.
func TestEditingSubTopicsKeepsTheSourcesPin(t *testing.T) {
	base := &Plan{
		Question: "q", Depth: depthMode("quick"),
		SubTopics: []SubTopic{{ID: "1", Name: "One"}, {ID: "2", Name: "Two"}},
	}
	pinned, capped := base.WithSourcesPerTopic(9)
	if capped || pinned.PerTopic() != 9 {
		t.Fatalf("pin not applied: per-topic %d, capped %v", pinned.PerTopic(), capped)
	}

	added := *pinned
	added.SubTopics = append(slices.Clone(pinned.SubTopics), SubTopic{Name: "Three"})
	if got := renumbered(&added).PerTopic(); got != 9 {
		t.Errorf("after adding a sub-topic: %d sources per sub-agent, want the pinned 9", got)
	}

	deleted := *pinned
	deleted.SubTopics = slices.Clone(pinned.SubTopics)[:1]
	if got := renumbered(&deleted).PerTopic(); got != 9 {
		t.Errorf("after deleting a sub-topic: %d sources per sub-agent, want the pinned 9", got)
	}
}

// Choosing a depth tier in the brief is a later, explicit choice by the
// reader, so it — and only it — drops the pin the flag set.
func TestDepthKeyOverridesTheSourcesPin(t *testing.T) {
	base := &Plan{Question: "q", Depth: depthMode("quick"),
		SubTopics: []SubTopic{{ID: "1", Name: "One"}, {ID: "2", Name: "Two"}}}
	pinned, _ := base.WithSourcesPerTopic(9)
	tiered := pinned.WithDepth(depthMode("standard"))
	if tiered.PinnedPerTopic != 0 || tiered.PerTopic() != DepthModes[1].MaxSources {
		t.Errorf("depth tier did not win: pin %d, per-topic %d",
			tiered.PinnedPerTopic, tiered.PerTopic())
	}
}

// ---- fact-check honesty ---------------------------------------------------

// With no search backend the model supplies the findings, the URLs and the
// page text, so "verifying claims against sources" checks the model against
// its own recollection. The pass still runs; it just no longer claims to be
// verification.
func TestFactCheckSaysSoWhenNothingWasRetrieved(t *testing.T) {
	unretrieved := []agent.Finding{{Title: "A", URL: "https://a.example", Status: "unverified"}}
	retrieved := []agent.Finding{
		{Title: "A", URL: "https://a.example", Status: "unverified"},
		{Title: "B", URL: "https://b.example", Status: "degraded"},
	}
	if sourcesRetrieved(unretrieved) {
		t.Error("a run that fetched nothing reported retrieved sources")
	}
	if !sourcesRetrieved(retrieved) {
		t.Error("a snippet from a search backend is a retrieved source")
	}

	self := factCheckPrompt("claim", unretrieved, false, nil)
	if !strings.Contains(self, "not fetched") || !strings.Contains(self, "unverified") {
		t.Errorf("self-consistency prompt does not say what the material is:\n%s", self)
	}
	if strings.HasPrefix(self, "Verify these claims") {
		t.Error("self-consistency prompt still asks for verification")
	}
	if got := factCheckPrompt("claim", retrieved, true, nil); !strings.HasPrefix(got, "Verify these claims") {
		t.Errorf("retrieved-source prompt changed:\n%s", got)
	}

	if got := factCheckDetail(unretrieved); !strings.Contains(got, "self-consistency") {
		t.Errorf("phase line %q does not say what is being checked", got)
	}
	if got := summarizePrompt("q", &agent.Analysis{Answer: "a"}, nil, unretrieved, false); !strings.Contains(got, "No source was retrieved") {
		t.Errorf("summarizer was not told the sources were never fetched:\n%s", got)
	}
}

// ---- follow-up query ------------------------------------------------------

// A sub-agent issued exactly one query, ever: a branch whose search came back
// with nothing usable reported nothing and the run lost the whole facet.
func TestSubAgentRetriesWhenTheFirstQueryYieldsNothing(t *testing.T) {
	const question = "q"
	sub := agent.SubTopic{ID: "1", Name: "Facet", Query: "perovskite tandem degradation"}
	queries := subQueries(question, sub)
	if len(queries) != 2 {
		t.Fatalf("expected a follow-up query, got %q", queries)
	}
	fa := &fakeAssistant{
		planTopics: []agent.SubTopic{sub},
		// The first query's only result is dropped: nothing was retrieved, so
		// it spends no budget and the branch is still empty.
		findings: map[string][]agent.Finding{
			queries[0]: {{Title: "Dead link", URL: "https://dead.example"}},
			queries[1]: {{Title: "Real page", URL: "https://real.example"}},
		},
		signals: map[string][]agent.SourceSignal{
			queries[0]: {{URL: "https://dead.example", Domain: "dead.example", Status: "dropped", Code: "404"}},
			queries[1]: {{URL: "https://real.example", Domain: "real.example", Status: "ok"}},
		},
	}
	sink := &MultiSink{}
	d := NewDriver(fa, sink, nil, 1)
	res, err := d.Run(context.Background(), &Plan{
		Question: question, Depth: depthMode("quick"), MaxSources: 3, SubTopics: []SubTopic{sub},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || res.Findings[0].URL != "https://real.example" {
		t.Fatalf("the follow-up query's source is missing: %+v", res.Findings)
	}
	var searched []string
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Search {
			searched = append(searched, e.Query)
		}
	}
	if len(searched) != 2 {
		t.Errorf("queries issued: %q, want both the primary and the follow-up", searched)
	}
}

// A branch that fills its budget on the first query never issues the second:
// the follow-up is a re-formulation, not a doubling of every run.
func TestSubAgentStopsAtOneQueryWhenTheFirstSucceeds(t *testing.T) {
	sub := agent.SubTopic{ID: "1", Name: "Facet", Query: "perovskite tandem degradation"}
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{planTopics: []agent.SubTopic{sub}}, sink, nil, 1)
	if _, err := d.Run(context.Background(), &Plan{
		Question: "q", Depth: depthMode("quick"), MaxSources: 1, SubTopics: []SubTopic{sub},
	}); err != nil {
		t.Fatal(err)
	}
	searches := 0
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Search {
			searches++
		}
	}
	if searches != 1 {
		t.Errorf("%d searches for a branch that filled its budget, want 1", searches)
	}
}

// ---- progress lines are not errors ----------------------------------------

// Interactive runs routed "llm agent searching" and "retrying…" through the
// Error event, so the activity feed rendered ordinary progress with the
// failure glyph and a healthy run read as a stream of errors.
func TestProgressLinesRenderWithoutTheErrorGlyph(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	r.Emit(Event{Type: Info, Detail: "llm agent searching"})
	r.Emit(Event{Type: Error, Detail: "search failed: timeout"})
	out := buf.String()
	if !strings.Contains(out, "llm agent searching") {
		t.Fatalf("progress line missing from the feed: %q", out)
	}
	if strings.Contains(out, "! llm agent searching") {
		t.Errorf("progress rendered as an error: %q", out)
	}
	if !strings.Contains(out, "! search failed: timeout") {
		t.Errorf("a real failure lost its glyph: %q", out)
	}
}

// ---- review pass: fact-check verdicts, mixed retrieval, query shape --------

// The fact-checker may put a claim in the "verified" array with
// "verified": false. The summarizer was told "verified: <claim>" regardless,
// so a claim the checker rejected reached the report as checked.
func TestRejectedClaimIsNotPresentedAsVerified(t *testing.T) {
	fc := &agent.FactCheckResult{Verified: []agent.VerifiedClaim{
		{Claim: "the moon is cheese", Verified: false, Evidence: "no source says so"},
		// Positive here means govern located its quote; the evidence is the
		// checker's reason (see fillVerdictLists).
		{Claim: "water is wet", Verified: true, Evidence: "finding 1 states it"},
	}}
	got := unmarked.Replace(summarizePrompt("q", &agent.Analysis{Answer: "a"}, fc, nil, true))
	if strings.Contains(got, "verified: the moon is cheese") && !strings.Contains(got, "unverified: the moon is cheese") {
		t.Errorf("a rejected claim was presented as verified:\n%s", got)
	}
	if !strings.Contains(got, "unverified: the moon is cheese (no source says so)") {
		t.Errorf("the rejected claim and its evidence are missing:\n%s", got)
	}
	if !strings.Contains(got, "  - verified: water is wet (finding 1 states it)") {
		t.Errorf("a confirmed claim lost its verdict:\n%s", got)
	}
}

// A search outage on one branch falls back per query, so one run can hold
// fetched findings and model-invented ones. One fetched finding flipped the
// whole run to "verified against sources", invented ones included.
func TestMixedRunMarksFindingsThatWereNeverFetched(t *testing.T) {
	mixed := []agent.Finding{
		{Title: "Real", URL: "https://real.example", Content: "fetched", Status: "ok"},
		{Title: "Invented", URL: "https://invented.example", Content: "recalled", Status: "unverified"},
	}
	for name, prompt := range map[string]string{
		"analyze":    analyzePrompt("q", mixed, nil),
		"fact-check": factCheckPrompt("claim", mixed, true, nil),
		"summarize":  summarizePrompt("q", &agent.Analysis{Answer: "a"}, nil, mixed, true),
	} {
		if !strings.Contains(prompt, "Invented (https://invented.example) [never fetched]") {
			t.Errorf("%s prompt does not mark the unfetched finding:\n%s", name, prompt)
		}
		if strings.Contains(prompt, "Real (https://real.example) [never fetched]") {
			t.Errorf("%s prompt marks a fetched finding as unfetched:\n%s", name, prompt)
		}
	}
	if got := factCheckDetail(mixed); !strings.Contains(got, "1 of 2 never fetched") {
		t.Errorf("phase line %q hides that part of the evidence was never fetched", got)
	}
	if got := factCheckDetail(mixed[:1]); got != "Verifying claims against sources" {
		t.Errorf("fully fetched run phase line = %q", got)
	}
	if got := factCheckDetail(mixed[1:]); !strings.Contains(got, "self-consistency") {
		t.Errorf("unfetched run phase line = %q", got)
	}
}

// The planner fallback names its only sub-topic after the question, and the
// query builder glued the two together: "What is X? What is X?".
func TestFallbackPlanDoesNotRepeatTheQuestion(t *testing.T) {
	got := subQueries("What is X?", agent.SubTopic{ID: "1", Name: "what is x?"})
	if len(got) != 1 || got[0] != "What is X?" {
		t.Errorf("subQueries = %q, want the question once", got)
	}
}

// A question wider than the query cap dropped every facet, so every branch
// issued the same query and all but the first found only duplicates.
func TestLongQuestionKeepsBranchesDistinct(t *testing.T) {
	q := strings.Repeat("solid state battery commercialization ", 4) // ~150 columns
	a := anchoredQuery(q, "Manufacturing Cost")
	b := anchoredQuery(q, "Regulatory Hurdles")
	if a == b {
		t.Fatalf("two facets produced the same query %q", a)
	}
	for _, got := range []string{a, b} {
		if dispWidth(got) > maxQueryLen {
			t.Errorf("query %q is %d columns, over the %d cap", got, dispWidth(got), maxQueryLen)
		}
		if !strings.HasPrefix(got, "solid state battery") {
			t.Errorf("query %q lost the subject", got)
		}
	}
	if !strings.HasSuffix(a, "Manufacturing Cost") {
		t.Errorf("query %q lost its facet", a)
	}
}

// ---- review pass: partial runs, export completeness ----------------------

// failingPhase answers every phase normally except the one named.
type failingPhase struct {
	*fakeAssistant
	phase string
}

func (f failingPhase) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	if f.phase == "analyze" {
		return nil, errors.New("provider 500")
	}
	return f.fakeAssistant.Analyze(ctx, p)
}

func (f failingPhase) Summarize(ctx context.Context, p string) (*agent.Summary, error) {
	if f.phase == "summarize" {
		return nil, errors.New("provider 500")
	}
	return f.fakeAssistant.Summarize(ctx, p)
}

// A failed analyze or summarize returned no result at all, so every search,
// scrape and token the run had already spent was thrown away: no artifact, no
// history record, one line on stderr.
func TestFailedLatePhaseStillDeliversTheRun(t *testing.T) {
	for _, phase := range []string{"analyze", "summarize"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			var stdout, stderr bytes.Buffer
			res, err := Run(context.Background(), Options{
				Question:  "q",
				Assistant: failingPhase{&fakeAssistant{}, phase},
				OutDir:    dir, Stdout: &stdout, Stderr: &stderr, Quiet: true,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Report == nil || len(res.Report.Findings) == 0 {
				t.Fatalf("the gathered findings were discarded: %+v", res.Report)
			}
			if !strings.Contains(res.Report.Error, "provider 500") {
				t.Errorf("result does not record why it is incomplete: %q", res.Report.Error)
			}
			if res.Report.Summary == nil || !strings.Contains(res.Report.Summary.Report, "could not be written") {
				t.Errorf("report does not say it is incomplete: %+v", res.Report.Summary)
			}
			if res.MDPath == "" || res.JSONPath == "" {
				t.Errorf("artifacts were not written: %+v", res)
			}
		})
	}
}

// Esc during a late phase is still a cancellation, not a partial report.
func TestCancelDuringLatePhaseIsNotAPartialRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := NewDriver(cancellingAnalyzer{&fakeAssistant{}, cancel}, &MultiSink{}, nil, 1)
	if _, err := d.Run(ctx, newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Alpha"}})); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

type cancellingAnalyzer struct {
	*fakeAssistant
	cancel context.CancelFunc
}

func (c cancellingAnalyzer) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	c.cancel()
	return nil, ctx.Err()
}

// A tab counted zero columns, so a row holding one was not really clipped:
// it wrapped, the frame scrolled and the repaint left stale frames behind.
func TestTabsCannotOverflowTheFrame(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	r.plain, r.width, r.rows = false, 40, 30
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "go"})
	r.Emit(Event{Type: Info, Detail: "provider said:\t\t\t\t\t\terror\tdetail\there"})
	r.mu.Lock()
	lines := r.frameLines()
	r.mu.Unlock()
	r.Close()
	for _, l := range lines {
		if strings.Contains(l, "\t") {
			t.Errorf("a tab reached the terminal: %q", l)
		}
		if w := dispWidth(l); w > 40 {
			t.Errorf("row is %d columns on a 40-column terminal: %q", w, l)
		}
	}
}

// The analyzer's per-topic evidence and confidence, and the fact-check
// verdicts, were parsed and stored and never reached either artifact. Then
// the Markdown appended all of them after a body written from the same
// material, repeating every finding. Then it listed the verdict counts and
// each claim the check did not confirm, the checker's working read as the
// report's: the sidecar keeps all of it, for the page's Audit.
func TestArtifactsCarryTopicsAndFactCheck(t *testing.T) {
	res := testResult()
	res.Analysis.Topics = []agent.Topic{{Name: "Cost", Findings: []string{"cells cost $80/kWh"}, Confidence: "medium"}}
	res.FactCheck = &agent.FactCheckResult{
		Verified:       []agent.VerifiedClaim{{Claim: "ok claim", Verified: true, Evidence: "src"}, {Claim: "bad claim", Verified: false, Evidence: "none"}},
		Unverified:     []string{"loose claim"},
		Contradictions: []agent.Contradiction{{Claim: "launch year", Sources: []string{"a", "b"}}},
	}
	md := MarkdownReport(res)
	for _, repeated := range []string{"Fact-Check", "Confirmed against", "bad claim", "loose claim", "launch year", "cells cost $80/kWh", "ok claim"} {
		if strings.Contains(md, repeated) {
			t.Errorf("markdown repeats %q after the body:\n%s", repeated, md)
		}
	}
	if strings.Contains(md, "- ✓ bad claim") {
		t.Error("a rejected claim is listed as verified")
	}
	m := BuildMeta(res, nil, "standard", 0, 0)
	if m.FactCheck == nil || len(m.Topics) != 1 {
		t.Errorf("sidecar lacks fact-check or topics: %+v %+v", m.FactCheck, m.Topics)
	}
	if !strings.Contains(summarizePrompt("q", res.Analysis, nil, nil, true), "cells cost $80/kWh") {
		t.Error("the summarizer never sees the per-topic evidence")
	}
}

// Citation events carry the source only in SourceTitle/SourceURL, which the
// timeline export dropped: every exported citation named no source.
func TestExportedCitationsNameTheirSource(t *testing.T) {
	sink := &MultiSink{}
	d := NewDriver(&fakeAssistant{}, sink, nil, 1)
	res, err := d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Alpha"}}))
	if err != nil {
		t.Fatal(err)
	}
	m := BuildMeta(res, sink.TimelineSnapshot(), "quick", 0, 0)
	var n int
	for _, e := range m.Timeline {
		if e.Type == "citation" {
			n++
			if e.URL == "" || e.Detail == "" {
				t.Errorf("exported citation names no source: %+v", e)
			}
		}
	}
	if n == 0 {
		t.Fatal("no citation in the timeline")
	}
}

// A URL-less finding was counted as a source but left out of the citation
// list, so "sources 5" came with a list of two.
func TestURLlessFindingsAreListed(t *testing.T) {
	res := testResult()
	res.Findings = append(res.Findings, agent.Finding{Title: "Model recollection", Content: "c", Status: "unverified"})
	if got := len(citations(res, "")); got != len(res.Findings) {
		t.Errorf("%d citations for %d counted sources", got, len(res.Findings))
	}
	if md := MarkdownReport(res); !strings.Contains(md, "Model recollection") || !strings.Contains(md, "no URL") {
		t.Errorf("URL-less source missing from the report or not marked:\n%s", md)
	}
}

// A plan with no sub-topics researched nothing and still spent three model
// calls on an empty findings list.
func TestPlanWithNoSubTopicsIsAnError(t *testing.T) {
	_, err := NewPlanner(&fakeAssistant{planTopics: []agent.SubTopic{}}, depthMode("quick")).Plan(context.Background(), "  ")
	if err == nil {
		t.Error("an empty plan was accepted")
	}
}

// Every 5-second progress line was appended to the 64-entry activity tail, so
// a long summarize evicted every read/verify/citation line — the only part of
// the frame that says what the run found. Progress is status: one row,
// replaced in place, and still recorded in the timeline.
func TestTransientProgressDoesNotEvictTheActivityTail(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	r.plain, r.width, r.rows = false, 100, 40
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "go"})
	r.Emit(Event{Type: Verify, SubID: "1", Line: "✓ keep.example 200 OK"})
	r.Emit(Event{Type: Phase, Phase: "Summarize", Detail: "Writing the report"})
	for i := range 100 {
		r.Emit(Event{Type: Info, Transient: true, Detail: fmt.Sprintf("writing the report — %d words", i)})
	}
	r.mu.Lock()
	var tail []string
	for _, a := range r.acts {
		tail = append(tail, a.text)
	}
	frame := strings.Join(r.frameLines(), "\n")
	r.mu.Unlock()
	r.Close()
	joined := strings.Join(tail, "\n")
	if strings.Contains(joined, "words") {
		t.Errorf("progress lines were pushed into the activity tail:\n%s", joined)
	}
	if !strings.Contains(joined, "keep.example") {
		t.Errorf("the source line was evicted:\n%s", joined)
	}
	if !strings.Contains(frame, "writing the report — 99 words") || strings.Contains(frame, "98 words") {
		t.Errorf("the frame does not show exactly the latest status:\n%s", frame)
	}
}

// failingSearch refuses every query the way a rate-limited instance does.
type failingSearch struct{ *fakeAssistant }

func (failingSearch) ResearchDetail(ctx context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	_, err := tools.NewSearXNGClient(srv.URL, 0).Search(ctx, q)
	return nil, err
}

// When every search was refused the run analysed nothing, spent three model
// calls and wrote a report about nothing. It now fails, naming why, and each
// refusal carries its status on the event.
func TestRunFailsWhenEverySearchFailed(t *testing.T) {
	sink := &MultiSink{}
	d := NewDriver(failingSearch{&fakeAssistant{}}, sink, nil, 2)
	_, err := d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}, {ID: "2", Name: "B"}}))
	if err == nil || !strings.Contains(err.Error(), "rate-limited") {
		t.Fatalf("err = %v, want a failure naming the rate limit", err)
	}
	var tagged bool
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Error && e.Status == "rate-limited" {
			tagged = true
		}
		if e.Type == Phase && e.Phase == "Analyze" {
			t.Error("analysis ran on no evidence")
		}
	}
	if !tagged {
		t.Error("the refused search carried no status on its event")
	}
}

// modelled reports which model and provider it used.
type modelled struct{ *fakeAssistant }

func (modelled) ModelInfo() (string, string) { return "openrouter/free", "openrouter.ai" }
func (modelled) ServedModels() []string      { return []string{"google/gemma:free"} }

// Nothing recorded which model wrote a report; with a free router that picks
// a model per request, two runs of one question were incomparable with no way
// to tell why.
func TestArtifactsRecordTheModel(t *testing.T) {
	sink := &MultiSink{}
	res, err := NewDriver(modelled{&fakeAssistant{}}, sink, nil, 1).Run(context.Background(),
		newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "openrouter/free" || res.Provider != "openrouter.ai" {
		t.Errorf("result model=%q provider=%q", res.Model, res.Provider)
	}
	if m := BuildMeta(res, nil, "quick", 0, 0); m.Model != "openrouter/free" || m.Provider != "openrouter.ai" {
		t.Errorf("sidecar model=%q provider=%q", m.Model, m.Provider)
	}
	if m := BuildMeta(res, nil, "quick", 0, 0); len(m.ServedBy) != 1 {
		t.Errorf("sidecar served_by = %q", m.ServedBy)
	}
	if md := MarkdownReport(res); !strings.Contains(md, "openrouter/free") || !strings.Contains(md, "served by google/gemma:free") {
		t.Errorf("report does not name its model:\n%s", md)
	}
}

// harnessed answers through a harness's loopback endpoint, as drsh does
// under the Pi extension.
type harnessed struct{ *fakeAssistant }

func (harnessed) ModelInfo() (string, string) { return "someprov/vendor/model-x", "someprov" }
func (harnessed) ServedModels() []string      { return []string{"someprov/vendor/model-x"} }
func (harnessed) Harness() string             { return "Pi" }

// A run through the Pi extension's bridge was reported "via 127.0.0.1", the
// bridge's address. It names the harness, the model and its provider.
func TestArtifactsNameTheHarness(t *testing.T) {
	res, err := NewDriver(harnessed{&fakeAssistant{}}, &MultiSink{}, nil, 1).Run(context.Background(),
		newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}}))
	if err != nil {
		t.Fatal(err)
	}
	if m := BuildMeta(res, nil, "quick", 0, 0); m.Harness != "Pi" || m.Provider != "someprov" {
		t.Errorf("sidecar harness=%q provider=%q", m.Harness, m.Provider)
	}
	md := MarkdownReport(res)
	if !strings.Contains(md, "**Model:** Pi vendor/model-x (someprov)\n") || strings.Contains(md, " via ") {
		t.Errorf("report does not name the harness:\n%s", md)
	}
}

// ignoringInput is scripted input that reports keys discarded before the brief.
type ignoringInput struct{ Input }

func (ignoringInput) Ignored() int { return 1 }

// An Enter pressed while planning was dropped, and the brief then waited with
// nothing to say why; it reads as a hang. The brief now says the key was
// ignored and what to press.
func TestBriefSaysKeysTypedDuringPlanningWereIgnored(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	o := Options{KeyScript: "\r"}.withDefaults()
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}})
	if _, cancelled := o.confirmBrief(context.Background(), ignoringInput{NewByteReader([]byte("\r"))}, r, plan, true); cancelled {
		t.Fatal("brief cancelled")
	}
	if !strings.Contains(buf.String(), "typed while planning") {
		t.Errorf("brief does not mention the ignored key:\n%s", buf.String())
	}
}

// ---- --jsonl progress -----------------------------------------------------

// Under --jsonl the assistant's progress went nowhere: the CLI silenced its
// stderr logger and ui.Run routed it into events only for the live UI. The
// plan call, every retry and a stalled stream left the stream silent, so a
// caller watching it could not tell a slow run from a hung one.
func TestJSONLCarriesPlanningProgress(t *testing.T) {
	fa := &progressDuringPlan{fakeAssistant: &fakeAssistant{}, msg: "asking test-model for sub-topics"}
	var stdout bytes.Buffer
	if _, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "quick",
		JSONL: true, OutDir: t.TempDir(), Stdout: &stdout, Stderr: io.Discard}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ev, ok := findEvent(t, stdout.String(), func(e Event) bool { return e.Type == Info && e.Detail == fa.msg })
	if !ok {
		t.Fatalf("planning progress missing from the stream:\n%s", stdout.String())
	}
	if ev.Phase != "Plan" {
		t.Errorf("planning progress filed under %q, want Plan", ev.Phase)
	}
}

// statusDuringSummarize reports streamed-phase status from inside Summarize,
// the way the real assistant does while the report streams in.
type statusDuringSummarize struct {
	*fakeAssistant
	status func(string)
}

func (s *statusDuringSummarize) SetStatus(f func(string)) { s.status = f }

func (s *statusDuringSummarize) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	if s.status != nil {
		s.status("writing the report — 120 words")
	}
	return s.fakeAssistant.Summarize(ctx, prompt)
}

func TestJSONLCarriesStreamStatus(t *testing.T) {
	fa := &statusDuringSummarize{fakeAssistant: &fakeAssistant{}}
	var stdout bytes.Buffer
	if _, err := Run(context.Background(), Options{Question: "q", Assistant: fa, DepthMode: "quick",
		JSONL: true, OutDir: t.TempDir(), Stdout: &stdout, Stderr: io.Discard}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	ev, ok := findEvent(t, stdout.String(), func(e Event) bool { return e.Type == Info && e.Transient })
	if !ok {
		t.Fatalf("stream status missing from the stream:\n%s", stdout.String())
	}
	if ev.Phase != "Summarize" || !strings.Contains(ev.Detail, "120 words") {
		t.Errorf("status event = %+v, want the Summarize status line", ev)
	}
}

// findEvent decodes a JSONL stream and returns the first event match accepts.
func findEvent(t *testing.T, stream string, match func(Event) bool) (Event, bool) {
	t.Helper()
	for _, ln := range strings.Split(strings.TrimSpace(stream), "\n") {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("stream line is not an event: %q: %v", ln, err)
		}
		if match(ev) {
			return ev, true
		}
	}
	return Event{}, false
}

// followUpAnalyzer names open follow-up queries, or fails to, and records
// every prompt the analysis was sent.
type followUpAnalyzer struct {
	*fakeAssistant
	followUp    []agent.FollowUpQuery
	failFollow  bool
	prompts     []string
	followCalls int
}

func (f *followUpAnalyzer) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	f.followCalls++
	if f.failFollow {
		return nil, errors.New("provider unavailable")
	}
	return f.followUp, nil
}

func (f *followUpAnalyzer) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	f.prompts = append(f.prompts, p)
	return &agent.Analysis{Answer: "analysed", Confidence: "high"}, nil
}

func queries(qs ...string) []agent.FollowUpQuery {
	out := make([]agent.FollowUpQuery, len(qs))
	for i, q := range qs {
		out[i] = agent.FollowUpQuery{Query: q}
	}
	return out
}

// The analysis named the search that would settle its own gap, and the
// pipeline printed it under the report as a "suggested search" instead of
// running it; the report then answered "not established" where one search
// would have answered.
func TestFollowUpQueriesAreSearchedBeforeTheReport(t *testing.T) {
	fq := "widgetdb serverless engine support"
	fa := &followUpAnalyzer{fakeAssistant: &fakeAssistant{}, followUp: queries(fq)}
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	// One analysis, after the follow-up: a first analysis only to name the
	// searches, then replaced by a second, put two full analyses on the
	// critical path of nine runs in ten.
	if len(fa.prompts) != 1 {
		t.Fatalf("analyze ran %d times, want once, after the follow-up", len(fa.prompts))
	}
	if !strings.Contains(fa.prompts[0], "Finding for "+fq) {
		t.Errorf("the analysis never saw the follow-up evidence:\n%s", fa.prompts[0])
	}
	if res.Analysis.Answer != "analysed" {
		t.Errorf("report built on analysis %q", res.Analysis.Answer)
	}
}

// A follow-up that finds a page the first round already cited adds no source,
// but its query must reach the page: the excerpt the model sees is chosen by
// the queries that found the page, and dropping the duplicate kept the
// passage tuned to the first question only.
func TestFollowUpOnAKnownPageSteersItsExcerptWithoutCountingIt(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Alpha"}}
	plan := newTestPlan("quick", topics)
	q1, fq := subQueries(plan.Question, topics[0])[0], "widgetdb serverless engine support"
	shared := "https://docs.example/widgetdb"
	fa := &followUpAnalyzer{followUp: queries(fq), fakeAssistant: &fakeAssistant{
		planTopics: topics,
		findings: map[string][]agent.Finding{
			q1: {{Query: q1, Title: "WidgetDB docs", URL: shared, Content: "text"}},
			fq: {{Query: fq, Title: "WidgetDB docs", URL: shared, Content: "text"}},
			// Finding only a known page leaves the follow-up empty-handed, so
			// it tries its fallback query too; that one finds nothing here.
			anchoredQuery(plan.Question, fq): {},
		},
		signals: map[string][]agent.SourceSignal{
			q1: {{URL: shared, Domain: "docs.example", Status: "ok"}},
			fq: {{URL: shared, Domain: "docs.example", Status: "ok"}},
		},
	}}
	sink := &MultiSink{}
	res, err := NewDriver(fa, sink, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("one page became %d findings", len(res.Findings))
	}
	if !slices.Contains(res.Findings[0].AlsoFoundBy, fq) {
		t.Errorf("follow-up query not carried onto the page: %+v", res.Findings[0])
	}
	if last := sink.Timeline[len(sink.Timeline)-1]; last.Sources != 1 {
		t.Errorf("sources = %d, want 1: a page found twice is one source", last.Sources)
	}
}

// Follow-up rows were named after their search query, up to 80 characters,
// and cut off at the 40-column name column beside the same query in full.
func TestFollowUpRowsTakeTheirGivenName(t *testing.T) {
	named, unnamed := "Northwind Volt Pro N70 vs Brightwave Radiant AI PRO X900 benchmark LLM inference", "widgetdb limits"
	fa := &followUpAnalyzer{fakeAssistant: &fakeAssistant{},
		followUp: []agent.FollowUpQuery{{Name: "LLM inference benchmarks", Query: named}, {Query: unnamed}}}
	sink := &MultiSink{}
	plan := newTestPlan("quick", nil)
	if _, err := NewDriver(fa, sink, nil, 1).Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	var searched []string
	for _, e := range sink.Timeline {
		if e.Type == SubAgent && strings.HasPrefix(e.SubID, "f") {
			rows[e.SubID] = e.SubName
		}
		if e.Type == Search {
			searched = append(searched, e.Query)
		}
	}
	if rows["f1"] != "LLM inference benchmarks" || rows["f2"] != unnamed {
		t.Errorf("follow-up rows = %v, want the given name, or the query when it has none", rows)
	}
	// The follow-up's own query only: the question with the name glued on
	// asked nothing the query had not, clipped mid-phrase.
	if !slices.Contains(searched, named) || slices.Contains(searched, anchoredQuery(plan.Question, "LLM inference benchmarks")) {
		t.Errorf("searched %q, want the query itself and no question-plus-name fallback", searched)
	}
}

// The follow-up round is a refinement: when choosing its searches fails, the
// report is analysed from what the first round found, instead of the run
// failing after everything was spent.
func TestFailedFollowUpCallStillAnalyses(t *testing.T) {
	fa := &followUpAnalyzer{fakeAssistant: &fakeAssistant{}, failFollow: true}
	sink := &MultiSink{}
	res, err := NewDriver(fa, sink, nil, 1).Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.Analysis == nil || res.Analysis.Answer != "analysed" || len(fa.prompts) != 1 {
		t.Errorf("analysis = %+v after %d analyses, want one, on the first round's findings", res.Analysis, len(fa.prompts))
	}
	if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool {
		return e.Type == Error && strings.Contains(e.Detail, "follow-up searches not chosen")
	}) {
		t.Error("the failed follow-up call was not reported")
	}
}

// Search refusing queries left a follow-up round with nothing to ask; the
// call choosing its searches is not spent either.
func TestRefusedSearchSkipsTheFollowUpCall(t *testing.T) {
	fa := &followUpAnalyzer{fakeAssistant: &fakeAssistant{}, followUp: queries("widgetdb limits")}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	d.searchDown = true
	findings, _ := d.followUp(context.Background(), newTestPlan("quick", nil), nil, nil)
	if fa.followCalls != 0 || len(findings) != 0 {
		t.Errorf("follow-up call made %d times with search down, want none", fa.followCalls)
	}
}

// The analyzer flagged "not found" as a gap, but the summarizer never saw the
// gaps and wrote a conclusion of "no" over them.
func TestSummarizerSeesTheAnalysisGaps(t *testing.T) {
	a := &agent.Analysis{Answer: "a", Gaps: []string{"whether WidgetDB runs serverless"}}
	if p := summarizePrompt("q", a, nil, nil, true); !strings.Contains(p, "whether WidgetDB runs serverless") {
		t.Errorf("summarize prompt lacks the analysis gaps:\n%s", p)
	}
}

// repairingAssistant scripts a run whose first check blocks a recommendation
// for not following from its claim, and whose repair pass narrows it.
type repairingAssistant struct {
	*fakeAssistant
	mu     sync.Mutex
	checks int
}

func (r *repairingAssistant) Analyze(_ context.Context, p string) (*agent.Analysis, error) {
	if strings.Contains(p, "were not established") {
		return &agent.Analysis{Recommendations: []agent.Recommendation{
			{Revises: "r1", Choose: "Dual-fuel", When: "the load is high and the climate is severe", Claims: []string{"c1"}},
		}}, nil
	}
	return &agent.Analysis{Answer: "a", Confidence: "medium",
		Claims: []agent.Claim{{ID: "c1", Text: "Dual-fuel suits high loads in severe climates", Sources: []string{"https://h.example/guide"}}},
		Recommendations: []agent.Recommendation{
			{Choose: "Dual-fuel", When: "the load is high or the climate is severe", Claims: []string{"c1"}},
		}}, nil
}

// FactCheck answers what each call asks: the claims, the first inference, or
// the revision's. The check's calls run at once, in no fixed order.
func (r *repairingAssistant) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	r.mu.Lock()
	r.checks++
	r.mu.Unlock()
	switch {
	case !isInferenceCheck(p):
		return &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "supported", Evidence: []agent.Evidence{
			{Source: "https://h.example/guide", Quote: "Dual-fuel suits high loads in severe climates"}}}}}, nil
	case strings.Contains(p, "  - r2:"):
		return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "r2", Follows: true}}}, nil
	}
	return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "r1", Follows: false, Reason: "the claim says and, not or"}}}, nil
}

func isInferenceCheck(prompt string) bool { return strings.HasPrefix(prompt, "Judge only whether") }

// A heating question lost its dual-fuel option because the recommendation
// said "or" where its claim said "and": the check was right to block it,
// and the answer had nothing in its place although the claim supported a
// narrower recommendation. The repair pass writes and checks that one.
func TestRepairPassRestoresAnOptionTheClaimsSupport(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Heating"}}
	plan := newTestPlan("quick", topics)
	q := subQueries(plan.Question, topics[0])[0]
	fa := &repairingAssistant{fakeAssistant: &fakeAssistant{
		planTopics: topics,
		findings: map[string][]agent.Finding{q: {{Query: q, Title: "Guide", URL: "https://h.example/guide",
			Content: "Dual-fuel suits high loads in severe climates, the guide says."}}},
		signals: map[string][]agent.SourceSignal{q: {{URL: "https://h.example/guide", Domain: "h.example", Status: "ok"}}},
	}}
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if fa.checks != 3 {
		t.Errorf("fact-check ran %d times, want 3 (claims and inference at once, then the revision)", fa.checks)
	}
	if r := res.Summary.Report; !strings.Contains(r, "- **Dual-fuel**: the load is high and the climate is severe") ||
		strings.Contains(r, "Not established") {
		t.Errorf("report does not answer with the checked revision:\n%s", r)
	}
}

// scriptedAnalyzer answers Analyze from a list, in order.
type scriptedAnalyzer struct {
	*fakeAssistant
	answers []*agent.Analysis
	calls   int
}

func (s *scriptedAnalyzer) Analyze(context.Context, string) (*agent.Analysis, error) {
	a := s.answers[min(s.calls, len(s.answers)-1)]
	s.calls++
	return a, nil
}

var (
	placeholder = &agent.Analysis{Answer: `{"/": "placeholder"}`}
	structured  = &agent.Analysis{Answer: "a", Claims: []agent.Claim{{ID: "c1", Text: "t"}},
		Conclusions: []agent.Recommendation{{Statement: "s", Claims: []string{"c1"}}}}
)

// A history question's analysis came back as {"/": "placeholder"} and the
// report fell back to prose no check had seen. A malformed analysis is
// asked for once more.
func TestMalformedAnalysisIsAskedAgain(t *testing.T) {
	sa := &scriptedAnalyzer{fakeAssistant: &fakeAssistant{}, answers: []*agent.Analysis{placeholder, structured}}
	res, err := NewDriver(sa, &MultiSink{}, nil, 1).Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	if sa.calls != 2 || len(res.Analysis.Claims) != 1 {
		t.Errorf("analyze ran %d times and kept %d claims, want 2 and the second answer", sa.calls, len(res.Analysis.Claims))
	}
}

// Every sub-topic of "northwind volt pro n70 vs brightwave radiant ai pro x900" was named
// "Northwind Volt Pro N70 vs Brightwave Radiant AI Pro X900 …": the rows read the same,
// cut off before the part that differs, and the anchored search sent the
// subject twice and lost the facet to the length limit.
func TestSharedSubjectIsTrimmedFromSubTopicNames(t *testing.T) {
	const question = "northwind volt pro n70 vs brightwave radiant ai pro x900"
	for _, tc := range []struct{ names, want []string }{
		{
			[]string{"Northwind Volt Pro N70 vs Brightwave Radiant AI Pro X900: gaming benchmarks", "Northwind Volt Pro N70 vs Brightwave Radiant AI Pro X900 — Pricing", "Northwind Volt Pro N70 vs Brightwave Radiant AI Pro X900 AI inference"},
			[]string{"Gaming benchmarks", "Pricing", "AI inference"},
		},
		// Each card named on its own: nothing is shared, nothing is dropped.
		{[]string{"Northwind Volt Pro N70 architecture", "Brightwave Radiant AI Pro X900 architecture"}, []string{"Northwind Volt Pro N70 architecture", "Brightwave Radiant AI Pro X900 architecture"}},
		// Shared, but not the question's words: it says something.
		{[]string{"Pricing in Europe", "Pricing in the US"}, []string{"Pricing in Europe", "Pricing in the US"}},
		// A name that is only the subject keeps a word of its own.
		{[]string{"Northwind Volt Pro N70", "Northwind Volt Pro N70 drivers"}, []string{"N70", "N70 drivers"}},
	} {
		topics := make([]SubTopic, len(tc.names))
		for i, n := range tc.names {
			topics[i] = SubTopic{Name: n}
		}
		trimSharedSubject(question, topics)
		for i, want := range tc.want {
			if topics[i].Name != want {
				t.Errorf("%q -> %q, want %q", tc.names[i], topics[i].Name, want)
			}
		}
	}
	if q := anchoredQuery(question, "Gaming benchmarks"); q != question+" Gaming benchmarks" {
		t.Errorf("anchored query = %q, want the question and the facet once each", q)
	}
}

// skippingSearch answers every query with the pages of its round, and asks
// the run's skip check first, as the search tool does.
type skippingSearch struct {
	*fakeAssistant
	skip    func(string) bool
	pages   []agent.Finding
	signals []agent.SourceSignal
	offTop  []agent.SkippedSource
	fetched []string
}

func (s *skippingSearch) SkipSources(skip func(string) bool) { s.skip = skip }

func (s *skippingSearch) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	det := &agent.ResearchDetail{Skipped: s.offTop}
	for i, f := range s.pages {
		if s.skip != nil && s.skip(f.URL) {
			det.Known = append(det.Known, agent.SkippedSource{URL: f.URL, Domain: s.signals[i].Domain})
			continue
		}
		s.fetched = append(s.fetched, f.URL)
		f.Query = query
		det.Findings = append(det.Findings, f)
		det.Signals = append(det.Signals, s.signals[i])
	}
	return det, nil
}

// A page already cited was downloaded again by every later search that found
// it and took one of that search's slots. Only a page the run has in full is
// skipped: one another sub-agent judged off-topic, or cited from its snippet
// alone, is still fetched by a search it suits.
func TestLaterSearchSkipsOnlyPagesTheRunHasInFull(t *testing.T) {
	a := agent.Finding{Title: "A", Content: "full text", URL: "https://a.example/1"}
	b := agent.Finding{Title: "B", Content: "snippet", URL: "https://b.example/2"}
	c := agent.Finding{Title: "C", Content: "full text", URL: "https://c.example/3"}
	search := &skippingSearch{fakeAssistant: &fakeAssistant{},
		pages: []agent.Finding{a, b}, offTop: []agent.SkippedSource{{URL: c.URL, Domain: "c.example"}},
		signals: []agent.SourceSignal{{URL: a.URL, Domain: "a.example", Status: "ok"}, {URL: b.URL, Domain: "b.example", Status: "degraded"}}}
	sink := &MultiSink{}
	d := NewDriver(search, sink, nil, 1)
	round := func(name string) []agent.Finding {
		plan, _ := newTestPlan("quick", []agent.SubTopic{{ID: name, Name: name, Query: name}}).WithSourcesPerTopic(3)
		found, _ := d.research(context.Background(), plan)
		return found
	}
	finance := round("finance")

	fullB := b
	fullB.Content = "full text"
	search.pages, search.offTop, search.fetched = []agent.Finding{a, fullB, c}, nil, nil
	search.signals = []agent.SourceSignal{{URL: a.URL, Domain: "a.example", Status: "ok"},
		{URL: b.URL, Domain: "b.example", Status: "ok"}, {URL: c.URL, Domain: "c.example", Status: "ok"}}
	gaming := round("gaming")

	if !slices.Contains(search.fetched, b.URL) || !slices.Contains(search.fetched, c.URL) || slices.Contains(search.fetched, a.URL) {
		t.Errorf("second round fetched %v, want the snippet-only and the off-topic page, not the one read in full", search.fetched)
	}
	if !slices.ContainsFunc(gaming, func(f agent.Finding) bool { return f.URL == c.URL }) {
		t.Errorf("the page finance judged off-topic was not cited for gaming: %+v", gaming)
	}
	if !slices.ContainsFunc(sink.Timeline, func(e Event) bool { return e.URL == a.URL && e.Status == "duplicate" && e.SubID == "gaming" }) {
		t.Error("the skipped page was not reported as already cited")
	}
	all := d.withFoundAgain(mergeFindings(append(finance, gaming...)))
	for _, f := range all {
		if f.URL == a.URL && !slices.Contains(f.AlsoFoundBy, "gaming") {
			t.Errorf("page A lost the query that found it again: %+v", f)
		}
		if f.URL == b.URL && (f.Content != "full text" || f.Status != "ok") {
			t.Errorf("page B = %+v, want the full text the second fetch got", f)
		}
	}
}

func TestRepairDoesNotAcceptTwoReplacementsForOneBlockedStatement(t *testing.T) {
	a := &agent.Analysis{
		Claims:          []agent.Claim{{ID: "c1", Status: statusSupported}},
		Recommendations: []agent.Recommendation{{Choose: "original", Blocked: "unsupported"}},
		Conclusions:     []agent.Recommendation{{Statement: "original conclusion", Blocked: "unsupported"}},
	}
	rev := &agent.Analysis{
		Recommendations: []agent.Recommendation{
			{Revises: "r1", Choose: "invalid", Claims: []string{"missing"}},
			{Revises: "r1", Choose: "first", Claims: []string{"c1"}},
			{Revises: "r1", Choose: "second", Claims: []string{"c1"}},
		},
		Conclusions: []agent.Recommendation{
			{Revises: "k1", Statement: "first conclusion", Claims: []string{"c1"}},
			{Revises: "k1", Statement: "second conclusion", Claims: []string{"c1"}},
		},
	}
	added := acceptRevisions(a, rev)
	if !slices.Equal(added, []string{"r2", "k2"}) {
		t.Fatalf("accepted IDs = %v", added)
	}
	if len(a.Recommendations) != 2 || a.Recommendations[1].Choose != "first" {
		t.Fatalf("recommendations = %+v", a.Recommendations)
	}
	if len(a.Conclusions) != 2 || a.Conclusions[1].Statement != "first conclusion" {
		t.Fatalf("conclusions = %+v", a.Conclusions)
	}
}

// A script no font has (here: the tests read no system fonts) still warns;
// Cyrillic, Greek and Hebrew, which the bundled fonts draw, no longer do.
func TestPDFExportDoesNotSilentlyDropNonLatinText(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	for _, text := range []string{"Привет мир", "Ελληνικά", "עברית"} {
		if pdfDropsText(text, nil) {
			t.Errorf("%q warns though the bundled fonts draw it", text)
		}
	}
	for _, text := range []string{"日本語", "العربية"} {
		var warnings bytes.Buffer
		res := testResult()
		res.Summary.Report = text
		o := Options{OutDir: t.TempDir(), Stderr: &warnings}
		_, pdf, _, _ := o.writeArtifacts(res, BuildMeta(res, nil, "quick", 0, 0))
		if pdf == "" {
			t.Fatalf("PDF was not written: %s", warnings.String())
		}
		if !strings.Contains(warnings.String(), "PDF export replaced characters no font has") {
			t.Fatalf("%q silently lost text: %s", text, warnings.String())
		}
	}
}

// A run warned that its PDF lost text over one emoji in a source's title:
// decoration, not text the reader needs the Markdown for. Only emoji are
// dropped, from parsed text: the Markdown's syntax and link targets stay as
// written, and a symbol that means something still warns.
func TestPDFDropsEmojiWithoutWarning(t *testing.T) {
	report := "$580.0M (2025) → $1,813.0M (2034); value ≠ ranking; " +
		"[Top 20 Raspberry Pi Projects of 2025🤯!](https://example.com/🤯) 👍🏽 ⭐️ ✅ 🇦🇷"
	if pdfDropsText(report, nil) {
		t.Errorf("warned for emoji: %+v", parsePDFBlocks(report, nil))
	}
	pdf := string(buildReportPDF(report, "", nil))
	for _, want := range []string{"$580.0M", " $1,813.0M", "of 2025!", "example.com/%F0%9F%A4%AF"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
	for _, text := range []string{"日本語", "C♯ versus C♭", "★ rating"} {
		if !pdfDropsText(text, nil) {
			t.Errorf("%q stopped warning", text)
		}
	}
	if b := parsePDFBlocks("− 5 percent", nil); len(b) != 1 || b[0].kind != blockPara {
		t.Errorf("a minus sign became list syntax: %+v", b)
	}
}

func TestPDFExportDoesNotWarnForSupportedLatinText(t *testing.T) {
	var warnings bytes.Buffer
	res := testResult()
	res.Summary.Report = "café — €100… “quoted”"
	o := Options{OutDir: t.TempDir(), Stderr: &warnings}
	_, pdf, _, _ := o.writeArtifacts(res, BuildMeta(res, nil, "quick", 0, 0))
	if pdf == "" || warnings.Len() != 0 {
		t.Fatalf("supported PDF text: path=%q warnings=%s", pdf, warnings.String())
	}
}

func TestClipWordsDoesNotSplitWordsAfterLeadingWhitespace(t *testing.T) {
	for _, tc := range []struct {
		input string
		width int
		want  string
	}{
		{"  ab cd ef", 6, "ab cd"},
		{"  ab cd ef", 4, "ab"},
		{"\t  ab cd ef  \n", 20, "ab cd ef"},
		{"  café monde encore", 8, "café"},
	} {
		if got := clipWords(tc.input, tc.width); got != tc.want {
			t.Errorf("clipWords(%q, %d) = %q, want %q", tc.input, tc.width, got, tc.want)
		}
	}
}

// slowSearch delays one query's search, so its sub-agent finishes last.
type slowSearch struct {
	*fakeAssistant
	slow string
}

func (s *slowSearch) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	if query == s.slow {
		time.Sleep(30 * time.Millisecond)
	}
	return s.fakeAssistant.ResearchDetail(ctx, query, terms)
}

// Parallel sub-agents appended their findings as each finished, so the same
// evidence reached the analysis prompt in a different order from run to run,
// renumbering every source.
func TestFindingsFollowPlanOrder(t *testing.T) {
	topics := []agent.SubTopic{{ID: "1", Name: "Alpha"}, {ID: "2", Name: "Beta"}}
	plan := newTestPlan("quick", topics)
	first := subQueries(plan.Question, topics[0])[0]
	fa := &slowSearch{fakeAssistant: &fakeAssistant{planTopics: topics}, slow: first}
	findings, _ := NewDriver(fa, &MultiSink{}, nil, 2).research(context.Background(), plan)
	if len(findings) == 0 || findings[0].Query != first {
		t.Errorf("findings open with %+v, want the first sub-topic's %q", findings, first)
	}
}

// The renderer was a sink only for an interactive run, which needs a terminal
// stdout, so its pipe log could never run: a piped run printed the completion
// card and none of the per-source activity the docs promise.
func TestPipedRunLogsEachEvent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if _, err := Run(context.Background(), Options{
		Question:  "q",
		Assistant: &fakeAssistant{},
		DepthMode: "quick",
		OutDir:    t.TempDir(),
		Stdout:    &stdout,
		Stderr:    &stderr,
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, want := range []string{"Searching: ", "read example.com", "RESEARCH COMPLETE"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("piped output lacks %q:\n%s", want, stdout.String())
		}
	}
}

// locate normalised the whole page again for every quote it checked, and
// twice more for the hyphen-joined variants: a 40 KB scraped page cost
// 80 ms a quote, some six seconds of CPU on a wide fact-check, all of it
// recomputing a pure function of the page. A pass over the claims
// normalises each page once, so forty quotes cost about what one does.
func TestLocatingQuotesNormalisesEachPageOnce(t *testing.T) {
	// ReadMemStats counts heap allocations across the whole process, so earlier
	// tests' asynchronous cleanup can push forty quotes past 3x under load.
	// Measure in an isolated subprocess of the same test binary.
	if os.Getenv("DRSH_QUOTE_ALLOC_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLocatingQuotesNormalisesEachPageOnce$")
		cmd.Env = append(os.Environ(), "DRSH_QUOTE_ALLOC_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated quote allocation check: %v\n%s", err, out)
		}
		return
	}
	var page strings.Builder
	for i := range 500 {
		fmt.Fprintf(&page, "**Node %d** reports [replication lag](https://example.com/%d) of _%d ms_ under load.\n\n", i, i, i*3)
	}
	findings := []agent.Finding{{URL: "https://example.com/page", Content: page.String(), Status: "ok"}}
	pages := fetchedPages(findings)
	check := func(n int) uint64 {
		return allocated(func() {
			for i := range n {
				ev := []agent.Evidence{{Source: "https://example.com/page", Quote: fmt.Sprintf("a passage the page never had, number %d", i)}}
				if quotesLocated(ev, findings, pages) {
					t.Fatal("located a quote the page does not hold")
				}
			}
		})
	}
	one := check(1)
	pages = fetchedPages(findings)
	if forty := check(40); forty > 3*one {
		t.Errorf("40 quotes over one page allocated %d bytes, %.1f times one quote's %d", forty, float64(forty)/float64(one), one)
	}
}

// allocated is how many bytes f allocates on the heap.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A run must say whether it still holds the terminal's keys: the CLI offers
// questions about the report on the terminal that watched it, and a watched
// run that claimed to hold them lost that prompt for no reason.
func TestAWatchedRunGivesItsKeysBack(t *testing.T) {
	res, err := Run(context.Background(), Options{
		Question: "q", Assistant: &fakeAssistant{summary: "s"}, OutDir: t.TempDir(),
		Stdout: io.Discard, Stderr: io.Discard, KeyScript: "\r",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.KeysHeld {
		t.Error("KeysHeld after a watched run, want false")
	}
}

// Public SearXNG instances refusing the run left the reader with a wall of
// per-instance errors and no word on what to do. The advice now comes once
// per run, however many sub-agents hit the same wall, and again in the
// run's error when nothing answered at all.
func TestPublicSearchRefusalIsExplainedOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	defer srv.Close()
	c := tools.NewSearXNGClient(srv.URL+","+srv.URL+"/x", 0)
	c.Public = true
	_, searchErr := c.Search(context.Background(), "q")
	if !tools.PublicSearchRefused(searchErr) {
		t.Fatalf("not a public refusal: %v", searchErr)
	}

	sink := &MultiSink{}
	d := NewDriver(nil, sink, nil, 1)
	for range 3 {
		d.noteSearch(d.beginSearch(), searchErr, nil)
	}
	hints := 0
	for _, e := range sink.TimelineSnapshot() {
		if strings.Contains(e.Detail, "docs/services.md") {
			hints++
		}
	}
	if hints != 1 {
		t.Errorf("the refusal advice was given %d times, want once", hints)
	}
	if got := d.searchFailure(nil).Error(); !strings.Contains(got, "drsh setup search") {
		t.Errorf("run error gives no way out: %q", got)
	}
}

// A refused search the model's suggested URLs stood in for is a failed search
// when none of them loaded: counted as answered, a run whose every search was
// refused and every named page dropped went on to analyse nothing. One whose
// pages loaded is an answer, and the advice on public instances still comes.
func TestSuggestedURLsStandInForARefusedSearchOnlyWhenOneLoads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	defer srv.Close()
	c := tools.NewSearXNGClient(srv.URL+","+srv.URL+"/x", 0)
	c.Public = true
	_, searchErr := c.Search(context.Background(), "q")

	sink := &MultiSink{}
	d := NewDriver(nil, sink, nil, 1)
	dropped := &agent.ResearchDetail{SearchErr: searchErr,
		Findings: []agent.Finding{{URL: "https://a.example/gone"}},
		Signals:  []agent.SourceSignal{{URL: "https://a.example/gone", Status: "dropped", Code: "404"}}}
	d.noteSearch(d.beginSearch(), nil, dropped)
	if d.searchesFailed != 1 || d.searchesOK != 0 {
		t.Errorf("failed=%d ok=%d, want the search counted as failed", d.searchesFailed, d.searchesOK)
	}
	read := &agent.ResearchDetail{SearchErr: searchErr,
		Findings: []agent.Finding{{URL: "https://a.example/doc", Content: "text"}},
		Signals:  []agent.SourceSignal{{URL: "https://a.example/doc", Status: "ok"}}}
	d.noteSearch(d.beginSearch(), nil, read)
	if d.searchesOK != 1 {
		t.Errorf("ok=%d, want the read pages counted as an answer", d.searchesOK)
	}
	hints := 0
	for _, e := range sink.TimelineSnapshot() {
		if strings.Contains(e.Detail, "docs/services.md") {
			hints++
		}
	}
	if hints != 1 {
		t.Errorf("the refusal advice was given %d times, want once", hints)
	}
}

// refusedPool answers its first answered queries and sends every later one
// to a pool of public instances that all challenge: the shape of a run
// whose public SearXNG instances turned on it early.
type refusedPool struct {
	*fakeAssistant
	pool     *tools.SearXNGClient
	answered int32
	queries  atomic.Int32
}

func newRefusedPool(t *testing.T, answered int32) *refusedPool {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	t.Cleanup(srv.Close)
	pool := tools.NewSearXNGClient(srv.URL+","+srv.URL+"/x", 0)
	pool.Public = true
	return &refusedPool{fakeAssistant: &fakeAssistant{}, pool: pool, answered: answered}
}

func (r *refusedPool) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	if r.queries.Add(1) <= r.answered {
		return r.fakeAssistant.ResearchDetail(ctx, q, terms)
	}
	_, err := r.pool.Search(ctx, q)
	return nil, err
}

func (r *refusedPool) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return queries("what the first search missed"), nil
}

// suggestedNothing is a refused search whose suggested URLs all failed to
// load, as the agent returns it: the dropped pages, the refusal beside them.
type suggestedNothing struct{ *refusedPool }

func (r *suggestedNothing) ResearchDetail(ctx context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	r.queries.Add(1)
	_, err := r.pool.Search(ctx, q)
	u := "https://a.example/" + url.PathEscape(q)
	return &agent.ResearchDetail{SearchErr: err,
		Findings: []agent.Finding{{URL: u}},
		Signals:  []agent.SourceSignal{{URL: u, Domain: "a.example", Status: "dropped", Code: "404"}}}, nil
}

// A refused search whose suggested URLs all failed came back as a result,
// not an error: the topic showed no error, and the sub-agent sent its next
// query, and another model call, into the same refusal. It is the search's
// failure again, with each URL tried shown as dropped.
func TestRefusedSearchWithNoSuggestedURLLoadedIsAFailure(t *testing.T) {
	a := &suggestedNothing{newRefusedPool(t, 0)}
	sink := &MultiSink{}
	_, err := NewDriver(a, sink, nil, 1).Run(context.Background(), newTestPlan("quick", refusedTopics))
	if err == nil {
		t.Fatal("a run whose every search was refused and every suggested URL dropped succeeded")
	}
	if n := a.queries.Load(); n > int32(len(refusedTopics)) {
		t.Errorf("%d queries sent, want each sub-agent to stop at its refusal", n)
	}
	var errs, dropped int
	for _, e := range sink.TimelineSnapshot() {
		switch {
		case e.Type == Error && e.SubID != "":
			errs++
		case e.Type == Verify && e.Status == "dropped":
			dropped++
		}
	}
	if errs == 0 || dropped == 0 {
		t.Errorf("topic errors %d, dropped URLs shown %d: want both", errs, dropped)
	}
}

var refusedTopics = []agent.SubTopic{{ID: "1", Name: "A", Query: "a"}, {ID: "2", Name: "B", Query: "b"}, {ID: "3", Name: "C", Query: "c"}}

// Public instances refused a run after its first search. Every remaining
// query still went out to fail without asking anything, and then five model
// calls and a minute went on analysing, checking, revising and writing up
// the one off-topic snippet left. The run now stops searching once nothing
// would be asked, and stops before analysis, saying why and what to do.
func TestRunOnARefusingPoolStopsBeforeAnalysis(t *testing.T) {
	a := newRefusedPool(t, 1)
	sink := &MultiSink{}
	_, err := NewDriver(a, sink, nil, 1).Run(context.Background(), newTestPlan("quick", refusedTopics))
	if err == nil || !strings.Contains(err.Error(), "too little evidence") || !strings.Contains(err.Error(), "docs/services.md") {
		t.Fatalf("err = %v, want the run stopped for too little evidence, with the way out", err)
	}
	// Two queries a sub-agent: one answer and one refusal that sets the pool
	// resting, then one query per remaining sub-agent that finds it resting
	// and stops that sub-agent.
	if n := a.queries.Load(); n > 4 {
		t.Errorf("%d queries sent, want searching to stop once no instance would be asked", n)
	}
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Phase && e.Phase == "Analyze" {
			t.Error("analysis ran on one source from a refused search")
		}
	}
}

// With enough sources to analyse but most searches failed, the report used
// to read like any finished one. It is now delivered marked incomplete, and
// a follow-up round that would ask no instance is skipped.
func TestRunOnMostlyFailedSearchIsReportedIncomplete(t *testing.T) {
	a := newRefusedPool(t, 3)
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	d.noteSearch(d.beginSearch(), errors.New("refused"), nil)
	d.noteSearch(d.beginSearch(), errors.New("refused"), nil)
	res, err := d.Run(context.Background(), newTestPlan("quick", refusedTopics))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.HasPrefix(res.Error, "incomplete research:") {
		t.Errorf("result error = %q, want the run marked incomplete", res.Error)
	}
	if !strings.HasPrefix(res.Summary.Report, "_Incomplete research:") || res.Summary.Confidence != "low" {
		t.Errorf("report does not say it is incomplete (confidence %q):\n%s", res.Summary.Confidence, res.Summary.Report)
	}
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Phase && strings.HasPrefix(e.Detail, "Following up") {
			t.Error("a follow-up round ran with no search instance answering")
		}
	}
}

// A search answered with nothing on the subject delivered as little as a
// refused one. Counted as an answer, two such searches beside one refusal
// read as a healthy run.
func TestSearchWithOnlyOffTopicResultsCountsAsGivingNothing(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	empty := &agent.ResearchDetail{Skipped: []agent.SkippedSource{{URL: "https://ruby-hotels.example", Domain: "ruby-hotels.example"}}}
	d.noteSearch(d.beginSearch(), nil, empty)
	d.noteSearch(d.beginSearch(), nil, empty)
	d.noteSearch(d.beginSearch(), errors.New("refused"), nil)
	if why := d.thinSearch(); !strings.Contains(why, "3 of 3 searches gave nothing") || !strings.Contains(why, "2 found nothing on the subject") {
		t.Errorf("thinSearch = %q", why)
	}
}

// A run where most searches answered is not marked: the mark is for a
// report the search failed to deliver evidence for, not for one refusal.
func TestRunWithAFewFailedSearchesIsComplete(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	d.noteSearch(d.beginSearch(), errors.New("one refusal"), nil)
	res, err := d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "A"}, {ID: "2", Name: "B"}}))
	if err != nil || res.Error != "" {
		t.Errorf("err=%v result error=%q, want a complete run", err, res.Error)
	}
}

// The fallback query was the question clipped with the facet glued on and
// cut mid-phrase: "Is Ruby on Rails still a good framework pick as of 2026
// with all the AI Ruby on Rails 2026 Health and". With the planner's terms
// it is those keywords, which name the subject by instruction.
func TestFallbackQueryIsThePlannersTerms(t *testing.T) {
	question := "Is Ruby on Rails still a good framework pick as of 2026 with all the AI coding tools around now?"
	sub := agent.SubTopic{Name: "Ruby on Rails 2026 Health and Maintenance", Query: "Rails 8 adoption 2026",
		Terms: []string{"Ruby on Rails", "Rails 8", "maintenance"}}
	got := subQueries(question, sub)
	if len(got) != 2 || got[1] != "Ruby on Rails Rails 8 maintenance" {
		t.Errorf("queries = %q, want the planner's query then its terms", got)
	}
	sub.Terms = nil
	if got := subQueries(question, sub); len(got) != 2 || !strings.HasPrefix(got[1], "Is Ruby on Rails") {
		t.Errorf("without terms the fallback should stay the anchored question, got %q", got)
	}
}

// pdfText is one string the PDF draws: the font slot it uses (1 Helvetica,
// 2 Bold, 3 Oblique, 4 BoldOblique, 5 Courier, 6 Symbol), its size, where its
// baseline starts, and the page it is on.
type pdfText struct {
	page       int
	font       int
	size, x, y float64
	text       string
}

var pdfTextOp = regexp.MustCompile(`/F(\d) ([\d.]+) Tf [\d. ]+ rg 1 0 0 1 ([\d.]+) ([\d.]+) Tm \(((?:[^()\\]|\\.)*)\) Tj`)

// pdfTexts parses every text-drawing operation out of a BuildPDF document.
func pdfTexts(t *testing.T, pdf []byte) []pdfText {
	t.Helper()
	var out []pdfText
	for page, stream := range strings.Split(string(pdf), ">>\nstream\n")[1:] {
		stream, _, _ = strings.Cut(stream, "\nendstream")
		for _, m := range pdfTextOp.FindAllStringSubmatch(stream, -1) {
			font, _ := strconv.Atoi(m[1])
			size, _ := strconv.ParseFloat(m[2], 64)
			x, _ := strconv.ParseFloat(m[3], 64)
			y, _ := strconv.ParseFloat(m[4], 64)
			out = append(out, pdfText{page, font, size, x, y, unescapePDF(m[5], pdfFont(font-1))})
		}
	}
	if len(out) == 0 {
		t.Fatal("no text operations in the PDF")
	}
	return out
}

// unescapePDF undoes escapePDF for a string drawn in font f, giving each
// byte back as the rune it stands for, so tests match "•" and "π" and
// pdfWidth measures the glyph drawn. A Symbol slot two runes share gives
// back the lower ("Δ", not "∆").
func unescapePDF(s string, f pdfFont) string {
	from := map[byte]rune{}
	for r, b := range winAnsi {
		if f != fontSymbol && b >= 0x80 && b < 0xa0 {
			from[b] = r
		}
	}
	for r, b := range symbolCodes {
		if prev, ok := from[b]; f == fontSymbol && (!ok || r < prev) {
			from[b] = r
		}
	}
	decode := func(b byte) rune {
		if r, ok := from[b]; ok {
			return r
		}
		return rune(b)
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			sb.WriteByte(s[i])
			continue
		}
		if i+3 < len(s) && s[i+1] >= '0' && s[i+1] <= '7' {
			n, _ := strconv.ParseUint(s[i+1:i+4], 8, 8)
			sb.WriteRune(decode(byte(n)))
			i += 3
			continue
		}
		i++
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// findPDFText is the first drawn string containing text. A string holds a
// run of words in one style, so a word is found inside its line.
func findPDFText(texts []pdfText, text string) (pdfText, bool) {
	for _, tx := range texts {
		if strings.Contains(tx.text, text) {
			return tx, true
		}
	}
	return pdfText{}, false
}

// The exported PDF drew every heading in the body's font and size, so the
// report read as one undifferentiated wall of text.
func TestPDFHeadingsStandOutFromBody(t *testing.T) {
	texts := pdfTexts(t, buildReportPDF("# Title\n\n## Section\n\nBody text here.\n\n### Detail\n\nMore body.", "", nil))
	body, _ := findPDFText(texts, "Body")
	for _, h := range []string{"Title", "Section", "Detail"} {
		got, ok := findPDFText(texts, h)
		if !ok {
			t.Fatalf("heading %q missing: %+v", h, texts)
		}
		if got.font != 2 || got.size <= body.size {
			t.Errorf("heading %q drawn in font F%d at %.1fpt, body F%d at %.1fpt", h, got.font, got.size, body.font, body.size)
		}
	}
}

// List items were separated by three blank lines (the item and its paragraph
// each ended with a paragraph break), and their wrapped lines ran back under
// the bullet instead of under the text.
func TestPDFListItemsAreTightWithHangingIndent(t *testing.T) {
	long := strings.Repeat("evidence supports the conditional answer ", 6)
	texts := pdfTexts(t, buildReportPDF("- first item\n- second item\n- "+long+"\n- last item", "", nil))
	first, _ := findPDFText(texts, "first")
	second, _ := findPDFText(texts, "second")
	if gap := first.y - second.y; gap <= 0 || gap > 2*first.size {
		t.Errorf("items %.1fpt apart at %.1fpt text, want a single line step", gap, first.size)
	}
	bullet, ok := findPDFText(texts, "•")
	if !ok {
		t.Fatalf("no bullet drawn: %+v", texts)
	}
	last, _ := findPDFText(texts, "last")
	var starts []float64
	for _, tx := range texts {
		if tx.y < second.y && tx.y > last.y && tx.text != "•" {
			starts = append(starts, tx.x)
		}
	}
	if len(starts) < 2 {
		t.Fatalf("long item did not wrap: %+v", texts)
	}
	for _, x := range starts {
		if x <= bullet.x || x != first.x {
			t.Errorf("wrapped line starts at %.1f, bullet at %.1f, item text at %.1f", x, bullet.x, first.x)
		}
	}
}

// Ordered lists lost their numbers: every item became "- ", so the
// numbered citations no longer matched the numbers the report refers to.
func TestPDFOrderedListsKeepTheirNumbers(t *testing.T) {
	texts := pdfTexts(t, buildReportPDF("3. third\n4. fourth", "", nil))
	for _, n := range []string{"3.", "4."} {
		if _, ok := findPDFText(texts, n); !ok {
			t.Errorf("marker %q missing: %+v", n, texts)
		}
	}
}

// Lines were wrapped at 78 characters of a proportional font, which filled
// about two thirds of the page and left a ragged empty right margin.
func TestPDFFillsTheMeasuredLineWidth(t *testing.T) {
	texts := pdfTexts(t, buildReportPDF(strings.Repeat("The residential evidence is narrower than the commercial record. ", 20), "", nil))
	lines := map[float64][]pdfText{}
	for _, tx := range texts {
		if tx.size > 8 { // skip the page-number footer
			lines[tx.y] = append(lines[tx.y], tx)
		}
	}
	var rights []float64
	for _, words := range lines {
		last := words[len(words)-1]
		rights = append(rights, last.x+pdfWidth(last.text, pdfFont(last.font-1), last.size))
	}
	slices.Sort(rights)
	if len(rights) < 4 {
		t.Fatalf("paragraph wrapped onto %d lines", len(rights))
	}
	if right := rights[len(rights)-1]; right > pdfPageWidth-pdfMargin+0.01 {
		t.Errorf("a line overflows the right margin: ends at %.1f", right)
	}
	// Every line but the paragraph's last must reach close to the margin.
	if short := rights[1]; short < pdfPageWidth-pdfMargin-60 {
		t.Errorf("a full line ends at %.1f, %.1fpt short of the margin", short, pdfPageWidth-pdfMargin-short)
	}
}

// A word wrapped at a rune count was split in half ("su" / "pply-chain");
// the measured wrap must keep words whole, styled pieces included.
func TestPDFWrapKeepsWordsWhole(t *testing.T) {
	src := strings.Repeat("sup**ply**-chain security versus manufacturing maturity ", 12)
	texts := pdfTexts(t, buildReportPDF(src, "", nil))
	for i := 1; i < len(texts); i++ {
		prev, cur := texts[i-1], texts[i]
		if strings.HasSuffix(prev.text, "sup") && (cur.text != "ply" || cur.y != prev.y) {
			t.Fatalf("styled word split across lines: %+v then %+v", prev, cur)
		}
	}
	if got, _ := findPDFText(texts, "ply"); got.font != 2 {
		t.Errorf("bold piece drawn in F%d", got.font)
	}
}

// Tables were flattened into "cell — cell — cell" runs of text with no
// columns at all.
func TestPDFTablesRenderAsColumns(t *testing.T) {
	pdf := buildReportPDF("| Dimension | Oak | Sandstone |\n|---|---|---|\n| Safety | Proven | Assessed |\n| Cost | Lower | Higher |\n", "", nil)
	texts := pdfTexts(t, pdf)
	if strings.Contains(string(pdf), "—") || strings.Contains(string(pdf), `\227`) || strings.Contains(string(pdf), "|") {
		t.Error("table cells are still joined by delimiters")
	}
	header, _ := findPDFText(texts, "Dimension")
	if header.font != 2 {
		t.Errorf("header row drawn in F%d, want bold", header.font)
	}
	row := []string{"Safety", "Proven", "Assessed"}
	prev, _ := findPDFText(texts, row[0])
	for _, cell := range row[1:] {
		got, ok := findPDFText(texts, cell)
		if !ok || got.y != prev.y || got.x <= prev.x {
			t.Errorf("cell %q at (%.1f, %.1f), previous cell at (%.1f, %.1f)", cell, got.x, got.y, prev.x, prev.y)
		}
		prev = got
	}
	if cost, _ := findPDFText(texts, "Cost"); cost.y >= prev.y {
		t.Error("second row is not below the first")
	}
}

// A row taller than a page must continue on the next one rather than run
// off the bottom of the first, and nothing in it may be lost.
func TestPDFSplitsOversizedTableRows(t *testing.T) {
	long := strings.Repeat("word ", 1500) + "LASTWORD"
	texts := pdfTexts(t, buildReportPDF("| A | B |\n|---|---|\n| "+long+" | short |\n", "", nil))
	last, ok := findPDFText(texts, "LASTWORD")
	if !ok {
		t.Fatal("oversized row lost its tail")
	}
	if last.page == 0 {
		t.Error("oversized row did not continue on a later page")
	}
	for _, tx := range texts {
		if tx.y < pdfMargin-1 && tx.size > 8 {
			t.Fatalf("text drawn below the bottom margin: %+v", tx)
		}
	}
}

// Links must stay clickable and printed: the link text, an annotation that
// opens the URL, and the URL itself for a paper copy.
func TestPDFLinksAreClickableAndKeepTheURL(t *testing.T) {
	pdf := string(buildReportPDF("See [the guide](https://example.com/a_(b)/c) and https://example.org/x.", "", nil))
	if !strings.Contains(pdf, `/S /URI /URI (https://example.com/a_\(b\)/c)`) {
		t.Errorf("no URI annotation for the link:\n%s", pdf)
	}
	if !strings.Contains(pdf, "/Annots [") || !strings.Contains(pdf, "/Subtype /Link") {
		t.Error("page carries no link annotations")
	}
	texts := pdfTexts(t, []byte(pdf))
	var all strings.Builder
	for _, tx := range texts {
		all.WriteString(tx.text)
	}
	for _, want := range []string{"guide", "https://example.com/a_(b)/c", "https://example.org/x"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("printed text lost %q: %q", want, all.String())
		}
	}
}

// A long URL broke mid-word at an arbitrary character and could overflow
// the line; it must break at its own separators and stay inside the margin.
func TestPDFLongURLsStayInsideTheMargin(t *testing.T) {
	url := "https://www.example.com/archive/wooden-bridge-maintenance-handbook-field-edition-2026-with-a-very-long-tail/"
	texts := pdfTexts(t, buildReportPDF("Source: ["+url+"]("+url+") and ["+url+"]("+url+")", "", nil))
	for _, tx := range texts {
		if right := tx.x + pdfWidth(tx.text, pdfFont(tx.font-1), tx.size); right > pdfPageWidth-pdfMargin+0.01 {
			t.Errorf("%q ends at %.1f, past the margin", tx.text, right)
		}
	}
}

// The fact-check list marks unverified claims with ✗ and contradictions with
// ⚠; both printed as "?" and set off the lost-characters warning on every
// run that left a claim unconfirmed.
func TestPDFPrintsFactCheckMarks(t *testing.T) {
	if pdfHasUnsupportedText("✗ not verified · ⚠ contradiction") {
		t.Error("fact-check marks still count as unsupported text")
	}
	pdf := string(buildReportPDF("- ✗ not verified: c3\n- ⚠ contradiction on c4", "", nil))
	if strings.Contains(pdf, "(?)") || strings.Contains(pdf, "?") {
		t.Errorf("a mark printed as ?:\n%s", pdf)
	}
}

// A twelve-page export had no page numbers.
func TestPDFNumbersPages(t *testing.T) {
	texts := pdfTexts(t, buildReportPDF(strings.Repeat("A paragraph of report text.\n\n", 120), "", nil))
	pages := texts[len(texts)-1].page + 1
	if pages < 2 {
		t.Fatalf("120 paragraphs fit on %d page", pages)
	}
	for p := 1; p <= pages; p++ {
		if _, ok := findPDFText(texts, fmt.Sprintf("%d / %d", p, pages)); !ok {
			t.Errorf("page %d has no number", p)
		}
	}
}

// Every link printed its destination inline, so a table cell citing three
// sources carried three URLs and grew a page tall. Each destination is
// printed once, at its last link: the citation list closing the report.
func TestPDFPrintsEachLinkDestinationOnce(t *testing.T) {
	pdf := buildReportPDF("Body cites [Guide](https://example.com/guide).\n\n1. [Guide: full title](https://example.com/guide) — ok", "", nil)
	var drawn []string
	for _, tx := range pdfTexts(t, pdf) {
		drawn = append(drawn, tx.text)
	}
	all := strings.Join(drawn, "\n")
	if n := strings.Count(all, "https://example.com/guide"); n != 1 {
		t.Errorf("destination printed %d times, want once:\n%s", n, all)
	}
	if body, _ := findPDFText(pdfTexts(t, pdf), "Body cites"); !strings.Contains(all, "full title\n(https://example.com/guide)") {
		t.Errorf("destination not printed at the citation (body at y=%.1f):\n%s", body.y, all)
	}
	if n := strings.Count(string(pdf), "/URI (https://example.com/guide)"); n != 2 {
		t.Errorf("%d links open the destination, want both", n)
	}
}

// A URL's closing parenthesis was a break point of its own and could start
// the next line alone.
func TestPDFURLKeepsItsClosingParenthesis(t *testing.T) {
	for _, piece := range splitURL("(https://example.com/field-notes/wooden-bridge-inspection-log/)") {
		if piece == ")" {
			t.Fatal("closing parenthesis split from the URL")
		}
	}
}

// Found in review of the typeset PDF: a heading longer than a page was drawn
// after a single room check and ran off the bottom.
func TestPDFLongHeadingStaysOnThePage(t *testing.T) {
	for _, tx := range pdfTexts(t, buildReportPDF("# "+strings.Repeat("Wide ", 400), "", nil)) {
		if tx.y < pdfMargin-1 && tx.size > 8 {
			t.Fatalf("heading drawn below the bottom margin: %+v", tx)
		}
	}
}

// goldmark keeps a link destination as written, so a Markdown escape or an
// entity reached the clickable URI instead of the URL it spells.
func TestPDFLinkDestinationIsUnescaped(t *testing.T) {
	pdf := string(buildReportPDF(`[x](https://example.com/a\_b?x=1&amp;y=2)`, "", nil))
	if !strings.Contains(pdf, "/URI (https://example.com/a_b?x=1&y=2)") {
		t.Errorf("URI keeps Markdown escapes:\n%s", pdf)
	}
}

// Two columns of unbreakable words claimed the whole width and squeezed the
// third below its own padding, so its text ran past the right margin.
func TestPDFTableColumnsStayInsideTheMargin(t *testing.T) {
	long := strings.Repeat("W", 100)
	texts := pdfTexts(t, buildReportPDF("| A | B | W |\n|---|---|---|\n| "+long+" | "+long+" | W |\n", "", nil))
	for _, tx := range texts {
		if right := tx.x + pdfWidth(tx.text, pdfFont(tx.font-1), tx.size); right > pdfPageWidth-pdfMargin+0.01 {
			t.Errorf("%q ends at %.2f, past the margin", tx.text, right)
		}
	}
}

// The lost-characters warning must judge what is drawn: a carriage return
// kept in a code block printed as "?" unwarned, and an em space, drawn as a
// plain space, warned.
func TestPDFWarningMatchesWhatIsDrawn(t *testing.T) {
	if pdf := string(buildReportPDF("```\r\nalpha\r\n```\r\n", "", nil)); strings.Contains(pdf, "alpha?") || strings.Contains(pdf, `alpha\015`) {
		t.Error("carriage return printed in a code block")
	}
	if pdfDropsText("A B", nil) {
		t.Error("an em space, drawn as a space, set off the warning")
	}
}

// Found in an end-to-end run: "string → string" printed as "string ? string"
// and set off the lost-characters warning. The fix spelled the arrows and
// comparison signs "->" and "<=", and ≈ as a "~"; the Symbol font draws them
// as themselves, in code as in prose.
func TestPDFDrawsArrowsAndComparisons(t *testing.T) {
	src := "`string → string` and x ≤ y ≥ z ≠ w ≈ v, a ⇒ b, −3"
	if pdfDropsText(src, nil) {
		t.Error("arrows and comparisons still count as lost text")
	}
	var drawn []string
	for _, tx := range pdfTexts(t, buildReportPDF(src, "", nil)) {
		drawn = append(drawn, tx.text)
	}
	got := strings.Join(drawn, "")
	for _, want := range []string{"string → string", "x ≤ y ≥ z ≠ w ≈ v", "a ⇒ b", "−3"} {
		if !strings.Contains(got, want) {
			t.Errorf("printed %q, want %q in it", got, want)
		}
	}
}

// A report on π printed its heading as "How ?'s decimal digits are
// produced" and every one of its thirty π as '?': Helvetica's WinAnsi
// encoding has no Greek. The Symbol font, standard in every viewer like
// Helvetica, draws them, each run of its glyphs a string of its own set
// where the line's measured width puts it.
func TestPDFDrawsGreekFromTheSymbolFont(t *testing.T) {
	pdf := buildReportPDF("## How π's decimal digits are produced", "", nil)
	if !strings.Contains(string(pdf), "/BaseFont /Symbol >>") {
		t.Error("the Symbol font is not declared with its built-in encoding")
	}
	heading := pdfTexts(t, pdf)[:3]
	if heading[0].text != "How " || heading[1].text != "π" || heading[2].text != "'s decimal digits are produced" {
		t.Fatalf("heading drawn as %+v", heading)
	}
	if heading[1].font != int(fontSymbol)+1 || heading[0].font == heading[1].font || heading[2].font != heading[0].font {
		t.Errorf("π not drawn alone in Symbol: %+v", heading)
	}
	for i := 1; i < len(heading); i++ {
		prev := heading[i-1]
		if want := prev.x + pdfWidth(prev.text, pdfFont(prev.font-1), prev.size); math.Abs(heading[i].x-want) > 0.01 || heading[i].y != prev.y {
			t.Errorf("%q starts at %.2f, want %.2f, where %q ends", heading[i].text, heading[i].x, want, prev.text)
		}
	}
}

// The Greek the Symbol font draws no longer warns, nor a letter styled as
// mathematics ("𝜋"), which it draws as the plain letter; Greek with its
// accents, which Symbol does not have, is drawn from the bundled fonts, a
// whole word's Greek from one face.
func TestPDFWarnsOnlyForGreekSymbolLacks(t *testing.T) {
	src := "Archimedes bounded 𝜋 with αβ-polygons."
	if pdfDropsText(src, nil) {
		t.Errorf("Greek counts as lost text: %+v", parsePDFBlocks(src, nil))
	}
	var drawn []string
	for _, tx := range pdfTexts(t, buildReportPDF(src, "", nil)) {
		drawn = append(drawn, tx.text)
	}
	if got := strings.Join(drawn, ""); !strings.Contains(got, "Archimedes bounded π with αβ-polygons.") {
		t.Errorf("drawn as %q", got)
	}
	if pdfDropsText("Ελληνικά", nil) {
		t.Error("accented Greek warns though the bundled fonts draw it")
	}
	pdf := buildReportPDF("Ελληνικά and π", "", nil)
	if got := pdfCopiedText(t, pdf); !strings.Contains(got, "Ελληνικά and π") {
		t.Errorf("copied as %q", got)
	}
	var symbol []string
	for _, tx := range pdfTexts(t, pdf) {
		if tx.font == int(fontSymbol)+1 {
			symbol = append(symbol, tx.text)
		}
	}
	if len(symbol) != 1 || symbol[0] != "π" {
		t.Errorf("Symbol drew %q: the accented word mixes two fonts, or π left Symbol", symbol)
	}
}

// checkSources returned early on an empty list without clearing the scope,
// so an assistant reused for a second run stayed confined to the first run's
// sites while the second run's record said it searched the open web.
func TestAnOpenWebRunClearsAnEarlierScope(t *testing.T) {
	a := &scopingAssistant{fakeAssistant: &fakeAssistant{}}
	if _, _, err := runWithDomains(t, a, []string{"go.dev"}); err != nil {
		t.Fatal(err)
	}
	res, _, err := runWithDomains(t, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.scoped != nil || res.Report.Domains != nil {
		t.Errorf("second run scoped to %v, record says %v; want the open web on both", a.scoped, res.Report.Domains)
	}
}

// Options.Domains reached the search unparsed from any caller but the CLI
// flag, so a library caller's "GO.DEV" matched no result.
func TestRunParsesTheDomainsItIsGiven(t *testing.T) {
	a := &scopingAssistant{fakeAssistant: &fakeAssistant{}}
	if _, _, err := runWithDomains(t, a, []string{"https://www.GO.dev/doc"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.scoped, []string{"go.dev"}) {
		t.Errorf("scoped to %v, want go.dev", a.scoped)
	}
	if _, _, err := runWithDomains(t, a, []string{"localhost"}); !errors.Is(err, tools.ErrSearchConfig) {
		t.Errorf("localhost: err = %v, want a search setting error", err)
	}
}

// A single SearXNG never rests, so after its upstream engines suspended it a
// run went on asking: each sub-agent sent its fallback query, then the whole
// follow-up round ran, seven more queries into the same limit. A refused
// search now ends its sub-agent's queries.
func TestRefusedSearchStopsTheSubAgentsQueries(t *testing.T) {
	sink := &MultiSink{}
	d := NewDriver(failingSearch{&fakeAssistant{}}, sink, nil, 1)
	sub := agent.SubTopic{ID: "1", Name: "A", Query: "widgetdb limits", Terms: []string{"widgetdb", "quota"}}
	if n := len(subQueries("q", sub)); n != 2 {
		t.Fatalf("the sub-topic plans %d queries; the test needs a fallback to skip", n)
	}
	_, _ = d.Run(context.Background(), newTestPlan("quick", []agent.SubTopic{sub}))
	searches := 0
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Search {
			searches++
		}
	}
	if searches != 1 {
		t.Errorf("sent %d queries after a rate limit, want 1", searches)
	}
	if !d.isSearchDown() {
		t.Error("a rate-limited search left the run thinking search answers, so a follow-up round would run")
	}
}

// Every source in the report's lists ended in "— ok", the fetch status of a
// page read in full: on nearly every line, it said nothing, and the sources
// that were not read in full did not stand out.
func TestSourceListsMarkOnlySourcesNotReadInFull(t *testing.T) {
	res := testResult()
	res.Findings = []agent.Finding{
		{Title: "Read", URL: "https://a.example/read", Content: "c", Status: "ok"},
		{Title: "Rated", URL: "https://a.example/rated", Content: "c", Status: "ok", Confidence: "high"},
		{Title: "Snippet", URL: "https://b.example/snippet", Content: "c", Status: "degraded"},
		{Title: "Rated snippet", URL: "https://b.example/rated", Content: "c", Status: "degraded", Confidence: "low"},
		{Title: "Recollection", Content: "c", Status: "unverified"},
		{Title: "Unknown", URL: "https://c.example/x", Content: "c"},
	}
	md := MarkdownReport(res)
	// One line a source: its title linked, its site, and how it was read
	// when not in full. The analyzer's confidence per source is the audit's.
	for _, want := range []string{
		"[Read](https://a.example/read) — a.example\n",
		"[Rated](https://a.example/rated) — a.example\n",
		"[Snippet](https://b.example/snippet) — b.example · snippet only\n",
		"[Rated snippet](https://b.example/rated) — b.example · snippet only\n",
		"Recollection — never fetched · no URL\n",
		"[Unknown](https://c.example/x) — c.example · never fetched\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("source list lacks %q:\n%s", want, md)
		}
	}
	for _, bad := range []string{"— ok", "(ok)", "degraded", "unverified"} {
		if strings.Contains(md, bad) {
			t.Errorf("source list says %q:\n%s", bad, md)
		}
	}
}

// With SearXNG not running, a run confined to wikipedia.org stopped on "None
// of the listed domains can be researched: wikipedia.org search-failed",
// which blamed the site. No site was asked about: the search was down, and
// the run now says so and what to check, as a run with no domain list does.
func TestSiteCheckWithSearchDownBlamesTheSearch(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := "http://" + ln.Addr().String()
	_ = ln.Close()
	_, searchErr := tools.NewSearXNGClient(addr, time.Second).Search(context.Background(), "q")

	down := map[string]string{"wikipedia.org": tools.DomainSearchFail, "britannica.com": tools.DomainSearchFail}
	a := &scopingAssistant{fakeAssistant: &fakeAssistant{}, statuses: down, searchErr: searchErr}
	_, _, err = runWithDomains(t, a, []string{"wikipedia.org", "britannica.com"})
	if err == nil {
		t.Fatal("the run went on with no search")
	}
	for _, want := range []string{"no search answered while checking the listed sites", "cannot reach SearXNG at " + addr, "SEARXNG_URL", "doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("run error %q does not mention %q", err, want)
		}
	}
	if errors.Is(err, ErrNoUsableSources) || strings.Contains(err.Error(), "wikipedia.org") {
		t.Errorf("run error %q still blames the sites", err)
	}
	if a.planned != 0 {
		t.Errorf("planner called %d times; the run should stop before it", a.planned)
	}

	// A site the search did answer about is the list's fault, not the
	// search's: the run names each site and why.
	mixed := map[string]string{"wikipedia.org": tools.DomainSearchFail, "nowhere.example": tools.DomainUnindexed}
	a = &scopingAssistant{fakeAssistant: &fakeAssistant{}, statuses: mixed, searchErr: searchErr}
	_, _, err = runWithDomains(t, a, []string{"wikipedia.org", "nowhere.example"})
	if !errors.Is(err, ErrNoUsableSources) || !strings.Contains(err.Error(), "nowhere.example unindexed") {
		t.Errorf("mixed failures: err = %v, want each site and why named", err)
	}
}

// Sources are marked in the page's words: told "degraded", the model
// answered with a label the reader could not find on the page.
func TestRunOverviewMarksSourcesAsThePageDoes(t *testing.T) {
	o := unmarked.Replace(RunOverview(askMeta()))
	for _, want := range []string{"/acme) fetched\n", "b.example/) snippet only\n"} {
		if !strings.Contains(o, want) {
			t.Errorf("overview lacks %q:\n%s", want, o)
		}
	}
	if strings.Contains(o, "degraded") {
		t.Errorf("overview says degraded:\n%s", o)
	}
}

// scriptedChecker answers FactCheck from a list, in order, over a structured
// analysis. The claim calls and the inference calls each run down the list
// on their own: the check makes both at once. calls counts the claim calls.
type scriptedChecker struct {
	*scriptedAnalyzer
	checks                []*agent.FactCheckResult
	mu                    sync.Mutex
	calls, inferenceCalls int
}

func (s *scriptedChecker) FactCheck(_ context.Context, prompt string) (*agent.FactCheckResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := &s.calls
	if isInferenceCheck(prompt) {
		n = &s.inferenceCalls
	}
	fc := s.checks[min(*n, len(s.checks)-1)]
	*n++
	return fc, nil
}

func newScriptedChecker(checks ...*agent.FactCheckResult) *scriptedChecker {
	return &scriptedChecker{scriptedAnalyzer: &scriptedAnalyzer{fakeAssistant: &fakeAssistant{},
		answers: []*agent.Analysis{structured}}, checks: checks}
}

// A replay's fact-check reasoned through all twenty claims and then answered
// with nothing that parsed as a verdict. Governed as it was, every claim was
// insufficient and the run said "0 of 20 claims supported" with no error, as
// if the sources had failed. A check that judged nothing is asked once more.
func TestFactCheckThatJudgedNothingIsAskedAgain(t *testing.T) {
	judged := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "insufficient"}}}
	sc := newScriptedChecker(&agent.FactCheckResult{}, judged)
	sink := &MultiSink{}
	res, err := NewDriver(sc, sink, nil, 1).Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	if sc.calls != 2 || res.FactCheck == nil || len(res.FactCheck.Verdicts) != 1 {
		t.Errorf("fact-check ran %d times, result %+v; want the second, judged answer", sc.calls, res.FactCheck)
	}
	if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool {
		return strings.Contains(e.Detail, "the fact-check returned no verdicts; asking once more")
	}) {
		t.Error("the second ask was not reported")
	}
}

// Empty twice, the check did not run, and the run says so: unverified, at low
// confidence, instead of a verdict of insufficient on every claim.
func TestFactCheckEmptyTwiceIsReportedUnavailable(t *testing.T) {
	sc := newScriptedChecker(&agent.FactCheckResult{})
	sink := &MultiSink{}
	res, err := NewDriver(sc, sink, nil, 1).Run(context.Background(), newTestPlan("quick", nil))
	if err != nil {
		t.Fatal(err)
	}
	if sc.calls != 2 || res.FactCheck != nil || res.Summary.Confidence != "low" {
		t.Errorf("calls %d, fact-check %+v, confidence %q; want 2, none, low", sc.calls, res.FactCheck, res.Summary.Confidence)
	}
	if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool {
		return e.Type == Error && strings.HasPrefix(e.Detail, "fact-check unavailable, reporting unverified: ") &&
			strings.Contains(e.Detail, "it returned no verdicts, twice")
	}) {
		t.Error("the run did not report the check as unavailable")
	}
}

// fixingPlanner answers the plan with a corrected question, as the planner
// does for a typo.
type fixingPlanner struct {
	*fakeAssistant
	fixed string
}

func (f *fixingPlanner) Plan(ctx context.Context, question string, b agent.Breadth, _ []agent.Clarification) (agent.Outline, error) {
	out, err := f.fakeAssistant.Plan(ctx, question, b, nil)
	out.Question = f.fixed
	return out, err
}

// The question as typed ("overalll", over two lines) titled the report and
// named its files. The planner's fix is what the run reports under, and the
// plan keeps what was typed for the page. The terminal's brief no longer
// shows it: the fix is nearly always a capital and a question mark, and a
// "typed as" row repeating the question read as noise.
func TestFixedQuestionTitlesTheRun(t *testing.T) {
	a := &fixingPlanner{fakeAssistant: &fakeAssistant{}, fixed: "Best cloud storage overall"}
	var stdout, stderr bytes.Buffer
	res, err := Run(context.Background(), Options{
		Question: "Best cloud storage\noveralll", Assistant: a, DepthMode: "quick", OutDir: t.TempDir(),
		JSONL: true, Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.Question != a.fixed || strings.Contains(res.MDPath, "overalll") {
		t.Errorf("report question %q at %s, want it titled %q", res.Report.Question, res.MDPath, a.fixed)
	}
	if res.Plan.Asked != "Best cloud storage\noveralll" {
		t.Errorf("plan.Asked = %q, want the question as typed, its lines kept", res.Plan.Asked)
	}
	r := NewRenderer(discard{}, Theme{})
	r.plan = res.Plan
	if head := strings.Join(r.briefHead(r.rows), "\n"); strings.Contains(head, "typed as") {
		t.Errorf("brief repeats the question as typed:\n%s", head)
	}
}

// The browser reviews the plan and hands it back to run; the typed question
// went with it only as far as the page, so a run of the reviewed plan lost
// what the planner had corrected.
func TestReadPlanKeepsTheTypedQuestion(t *testing.T) {
	plan, err := ReadPlan(strings.NewReader(`{"question":"cloud storage overall","asked":"cloud storage overalll",
		"depth":{"key":"quick"},"sub_topics":[{"name":"Pricing"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Asked != "cloud storage overalll" {
		t.Errorf("plan.Asked = %q, want the typed question kept", plan.Asked)
	}
}

// The report's quote check matched a quote anywhere in a page's text, inside
// its words too: a quoted "size is 10" stood on a page's "size is 100 MB",
// and "secure for production" on its "insecure for production", so a wrong
// number or the opposite word kept the marks that present it as the
// source's.
func TestQuoteCheckHoldsQuotesToWholeWords(t *testing.T) {
	for _, tc := range []struct {
		name, quote, page string
		removed           int
	}{
		{"a number cut short", "the maximum request size is 10", "The maximum request size is 100 MB.", 1},
		{"a word cut at its start", "secure for production use, the vendor says", "It is insecure for production use, the vendor says.", 1},
		{"a piece after an elision inside a word", "The policy applies to all staff … will", "The policy applies to all staff who are willing.", 1},
		{"a piece after an edit inside a word", "The system [now] uses reliable storage for all users", "The system reuses reliable storage for all users.", 1},
		{"whole words", "the maximum request size is 10", "The maximum request size is 10 MB.", 0},
		{"a list of numbers elided", "The first few prime numbers are 2,3,5 …", "The first few prime numbers are 2,3,5,7,11,13.", 0},
		{"a list of codes elided", "The supported status codes are 200,201 …", "The supported status codes are 200,201,202,204.", 0},
		{"a list's item elided to", "The supported status codes are … 201 … and 204", "The supported status codes are 200,201,202 and 204.", 0},
		{"a footnote marker after the last word", "The reported benefits substantially outweigh the risks",
			"The reported benefits **substantially** outweigh the risks¹.\n\n¹ Evidence certainty was moderate.", 0},
		{"a letter footnote marker after the last word", "The reported benefits substantially outweigh the risks",
			"The reported benefits substantially outweigh the risksᵃ.", 0},
		{"a letter footnote marker on a page with emphasis", "The reported benefits substantially outweigh the risks",
			"The reported benefits **substantially** outweigh the risksᵃ.", 0},
		{"a letter footnote marker and an elision", "The reported benefits … outweigh the risks",
			"The reported benefits substantially outweigh the risksᵃ.", 0},
		{"a footnote marker after a number", "The measured response time was only 10",
			"The measured response time was **only** 10¹.", 0},
		{"a two-item list elided to", "The supported status codes are … 201", "The supported status codes are 200,201.", 0},
		{"a number at a sentence's end", "the maximum request size is 10", "The maximum request size is 10. Larger requests fail.", 0},
		{"after a dash", "secure for production use, the vendor says", "It is fast—secure for production use, the vendor says.", 0},
		{"an edit inside a word", "[t]he maximum request size is 10 MB", "The maximum request size is 10 MB.", 0},
		{"empty brackets inside a word", "It significantly reduce[] operational overhead by removing", "It significantly reduced operational overhead by removing it.", 0},
		{"an edit beside bold", "[t]**he** maximum request size is 10 MB", "The maximum request size is 10 MB.", 0},
		{"bold beside empty brackets", "It significantly **reduce**[] operational overhead by removing", "It significantly reduced operational overhead by removing it.", 0},
		{"an entity beside an edit", "[t]&#104;e maximum request size is 10 MB", "The maximum request size is 10 MB.", 0},
		{"an entity before empty brackets", "It significantly reduc&#101;[] operational overhead by removing", "It significantly reduced operational overhead by removing it.", 0},
	} {
		_, n := unquoteUnfound(`It says "`+tc.quote+`"`+src+`.`, quotePages(tc.page))
		if n != tc.removed {
			t.Errorf("%s: removed %d, want %d", tc.name, n, tc.removed)
		}
	}
}

// An elision followed by an edit ("… [t]he") is the usual way to resume a
// quote at a recapitalised word. The empty piece between the two was
// dropped and the edit alone decided, so the words after it had to sit
// within a few bytes of the words before the elision, and a valid quote of
// two passages a paragraph apart lost its marks.
func TestQuoteCheckReadsAnElisionBeforeAnEditAsAnElision(t *testing.T) {
	page := "The policy applies to all staff on site.\n\n" + strings.Repeat("Other rules follow here. ", 6) +
		"The exemption covers contractors too."
	for _, quote := range []string{
		"The policy applies to all staff … [t]he exemption covers contractors too",
		"The policy applies to all staff [...] [t]he exemption covers contractors too",
	} {
		if _, n := unquoteUnfound(`It says "`+quote+`"`+src+`.`, quotePages(page)); n != 0 {
			t.Errorf("%q: removed %d, want the quote kept", quote, n)
		}
	}
}

// The executive summary is cut from the report before its quotes are
// checked. Where the decided answer did not replace it, it kept an invented
// quote's marks: the JSON export's executive_summary showed the quote as the
// source's, and the export printed the paragraph twice, with and without.
func TestCheckQuotesUnquotesTheExecutiveSummaryToo(t *testing.T) {
	opening := `It says "widgets will double in price next year"` + src + `.`
	sum := &agent.Summary{Report: opening + "\n\n## Details\n\nMore.", Executive: opening}
	findings := []agent.Finding{{URL: "https://a.example/", Content: "Widget prices stayed flat.", Status: "ok"}}
	NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1).checkQuotes(sum, "q", fetchedPages(findings), "")
	want := `It says widgets will double in price next year` + src + `.`
	if sum.Executive != want || !strings.HasPrefix(sum.Report, want) {
		t.Errorf("executive %q, report %q; want both unquoted", sum.Executive, sum.Report)
	}
}

// When the report could not be written, partial rated the run without the
// fact-check's error: a check that left a share of the claims unverified
// lowered the confidence of a written report but not of the fallback, which
// kept the analyzer's "high" over the same partly unverified answer.
func TestFailedSummaryAfterAPartlyFailedCheckLowersConfidence(t *testing.T) {
	for _, tc := range []struct {
		checkErr error
		want     string
	}{{nil, "high"}, {errors.New("claims part: provider timed out"), "low"}} {
		findings, a := decisionFixture()
		a.Confidence = "high"
		fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
			verdict("c1", "supported", "1", "Serverless is billed per GB-hour of data stored."),
		}, Inferences: follows("r1")}
		governAll(a, fc, tc.checkErr, findings)
		d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
		res, err := d.partial(context.Background(), newTestPlan("quick", nil), findings, a, fc, tc.checkErr, "report writing failed", errors.New("500"))
		if err != nil {
			t.Fatal(err)
		}
		if res.Summary.Confidence != tc.want {
			t.Errorf("check error %v: confidence %q, want %q", tc.checkErr, res.Summary.Confidence, tc.want)
		}
	}
}

// With one planted page stating a wrong answer, the analyzer kept the
// rejected position in its conflicts as told, but the claim stating it
// ("one source claims ... 72.4°") passed the check as an accurate report of
// the page and reached the summarizer among "the only facts to state", while
// the resolution against it was withheld: the report could restate the
// planted value with nothing to rebut it.
func TestSummarizerIsToldWhichClaimsTheAnswerWasDecidedAgainst(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Text: "The mission records list a 62° inclination.", Status: statusSupported},
			{ID: "c2", Text: "One source claims the highest crewed inclination is 72.4°.", Status: statusSupported},
			{ID: "c3", Text: "The flight lasted four days.", Status: statusSupported},
		},
		Conclusions: []agent.Recommendation{{Statement: "The highest crewed inclination is 62°.", Claims: []string{"c1"}}},
		Conflicts:   []agent.Conflict{{Claims: []string{"c1", "c2"}, Resolution: "c1 holds"}},
	}
	prompt := checkedSummarizePrompt("q", a, &agent.FactCheckResult{}, nil, true)
	facts, against, ok := strings.Cut(prompt, "decided against")
	if !ok {
		t.Fatalf("no list of claims the answer was decided against:\n%s", prompt)
	}
	if strings.Contains(facts, "72.4°") || !strings.Contains(against, "72.4°") || !strings.Contains(facts, "62° inclination") ||
		!strings.Contains(facts, "four days") {
		t.Errorf("want c2 only among the claims decided against, c1 and c3 among the facts:\n%s", prompt)
	}
	// A conflict no approved statement takes a side in moves nothing.
	a.Conclusions[0].Blocked = "c1 did not pass"
	if prompt := checkedSummarizePrompt("q", a, &agent.FactCheckResult{}, nil, true); strings.Contains(prompt, "decided against") {
		t.Errorf("a conflict with no approved side moved claims:\n%s", prompt)
	}
}

// A sentence was taken to end only before a capital or a digit, and "no"
// was always an abbreviation ("No. 5"). A quotation opening the next
// sentence in lower case, or a sentence after "the answer is no.", was read
// as part of the sentence before, whose link then attributed it: a named
// phrase with no link of its own lost its quotation marks.
func TestQuoteCheckFindsTheSentenceAQuoteIsIn(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		removed      int
	}{
		{"a lower-case quotation opening a sentence", `See it` + src + `. "always start with SQLite and migrate later" is the rule.`, 0},
		{"a sentence after \"no.\"", `The answer` + src + ` is no. The rule is "always start with SQLite and migrate later".`, 0},
		{"no. before a number", `See [src](https://a.example/) No. 5 says "widgets will double in price next year".`, 1},
		{"a lower-case quotation in its linked sentence", `"always start with SQLite and migrate later" is the rule` + src + `.`, 1},
	} {
		if _, n := unquoteUnfound(tc.report, quotePages("unrelated")); n != tc.removed {
			t.Errorf("%s: removed %d, want %d", tc.name, n, tc.removed)
		}
	}
}

// A quote with code in it was compared literally, its prose included, and
// lost the normalisation prose gets: a PDF page's ligature ("ﬁle") did not
// match the quote's "file".
func TestQuoteCheckReadsProseInAQuoteOfCodeAsProse(t *testing.T) {
	report := "\"Run `ls` to list every file in the current directory\"" + src
	if _, n := unquoteUnfound(report, quotePages("Run `ls` to list every \ufb01le in the current directory.")); n != 0 {
		t.Errorf("removed %d, want the quote kept", n)
	}
	// Code itself stays as written: a ligature inside it is not its letters.
	report = "\"Run `cat file` to print it to the terminal\"" + src
	if _, n := unquoteUnfound(report, quotePages("Run `cat \ufb01le` to print it to the terminal.")); n != 1 {
		t.Errorf("removed %d, want the quote of other code unquoted", n)
	}
}

// Taking the marks off a quotation at the start of a line could make its
// words Markdown block syntax: "1. Install the package" became a numbered
// list item and "# of users doubled" a heading, losing the "1." and "#".
func TestUnquotingAtALineStartKeepsTheWordsInline(t *testing.T) {
	for _, tc := range []struct{ name, report, want string }{
		{"a number", `"1. Install the package before anything else"` + src,
			`1\. Install the package before anything else` + src},
		{"a hash", "Intro.\n\"# of users doubled after the new pricing launched\"" + src,
			"Intro.\n\\# of users doubled after the new pricing launched" + src},
		{"in a list item", `- "- the docs say this is the default for everyone"` + src,
			`- \- the docs say this is the default for everyone` + src},
		{"mid-line", `The docs say "1. Install the package before anything else"` + src,
			`The docs say 1. Install the package before anything else` + src},
	} {
		if got, _ := unquoteUnfound(tc.report, quotePages("unrelated")); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// An elided quote was matched in the page's loose text only, without the
// hyphen-joined forms a whole quote is located in: a PDF passage broken
// across lines ("re-\nserves") was found quoted whole and not elided.
func TestQuoteCheckJoinsPDFLinesForElidedQuotes(t *testing.T) {
	pages := quotePages("capital re-\nserves must be kept, the rule says, at all times by the bank")
	for _, quote := range []string{
		"capital reserves must be kept, the rule says",
		"capital reserves must be kept … at all times by the bank",
	} {
		if _, n := unquoteUnfound(`It says "`+quote+`"`+src+`.`, pages); n != 0 {
			t.Errorf("%q: removed %d, want the quote kept", quote, n)
		}
	}
}

// The quote check ran before the program put its answer at the top, which
// drops an answer section the summarizer wrote anyway: quotes there were
// counted in "n quoted passages are in no fetched page", then dropped with
// the section. It runs on the report as delivered, and leaves the
// program's answer section, and the executive summary taken from it, alone.
func TestCheckQuotesCountsOnlyQuotesTheReaderGets(t *testing.T) {
	written := "## Answer\n\n- The guide says \"widgets will double in price next year\" in its own words.\n"
	sum := &agent.Summary{Report: written + "\n## Why\n\nIt says \"widgets will triple in price next year\"" + src + ".",
		Executive: "The guide says \"widgets will double in price next year\" in its own words."}
	findings := []agent.Finding{{URL: "https://a.example/", Content: "Widget prices stayed flat.", Status: "ok"}}
	sink := &MultiSink{}
	NewDriver(&fakeAssistant{}, sink, nil, 1).checkQuotes(sum, "q", fetchedPages(findings), written)
	if !strings.HasPrefix(sum.Report, written) || !strings.Contains(sum.Report, "It says widgets will triple") ||
		!strings.Contains(sum.Executive, `"widgets will double`) {
		t.Errorf("want the program's answer and executive untouched and the summarizer's quote unquoted:\n%s\n%s", sum.Report, sum.Executive)
	}
	if !slices.ContainsFunc(sink.TimelineSnapshot(), func(e Event) bool { return strings.HasPrefix(e.Detail, "1 quoted passage is") }) {
		t.Errorf("want one quote counted: %v", sink.TimelineSnapshot())
	}
}

// The brief was drawn from the top of the screen, under a start screen drawn
// in place: cancelling it brought the start screen back at the top, not on
// the rows it had been on.
func TestCancelledBriefLeavesTheScreenWhereItWas(t *testing.T) {
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	plan := &Plan{Question: "q?", SubTopics: []SubTopic{{Name: "one"}}}
	if _, cancelled := (Options{}).confirmBrief(context.Background(), NewByteReader([]byte("q")), r, plan, true); !cancelled {
		t.Fatal("q did not cancel the brief")
	}
	out := buf.String()
	if !strings.Contains(out, "RESEARCH BRIEF") {
		t.Fatalf("brief not drawn:\n%q", out)
	}
	if strings.Contains(out, eraseScreen) || strings.Contains(out, cursorHome) {
		t.Errorf("brief drawn from the top of the screen:\n%q", out)
	}
	if !strings.HasSuffix(out, eraseToEnd) {
		t.Errorf("cancelled brief not cleared:\n%q", out)
	}
}

// Every plan had the tier's four sub-topics, so a one-fact question got four
// overlapping branches. The planner is now asked for up to the tier's count
// and a plan of fewer is run as planned, budgeted for the branches it has.
func TestPlannerMayChooseFewerSubTopicsThanTheTier(t *testing.T) {
	tier := depthMode("standard")
	fa := &breadthRecorder{fakeAssistant: &fakeAssistant{}, give: 2}
	plan, err := NewPlanner(fa, tier).Plan(context.Background(), "q")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.SubTopics) != 2 {
		t.Fatalf("plan has %d sub-topics, want the planner's 2", len(plan.SubTopics))
	}
	if want := 2 * tier.MaxSources; plan.MaxSources != want || plan.PerTopic() != tier.MaxSources {
		t.Errorf("budget %d (%d per sub-agent), want %d (%d each)", plan.MaxSources, plan.PerTopic(), want, tier.MaxSources)
	}
}

// --topics asks for an exact count in any tier, bounded so a typo cannot
// spread the run budget over dozens of branches.
func TestTopicsAsksForAnExactCount(t *testing.T) {
	for _, tc := range []struct{ asked, want int }{{5, 5}, {1, 1}, {40, MaxSubTopics}} {
		fa := &breadthRecorder{fakeAssistant: &fakeAssistant{}}
		pl := NewPlanner(fa, depthMode("quick"))
		pl.SubTopics = tc.asked
		plan, err := pl.Plan(context.Background(), "q")
		if err != nil {
			t.Fatal(err)
		}
		if !fa.asked.Exact || fa.asked.Max != tc.want || len(plan.SubTopics) != tc.want {
			t.Errorf("--topics %d: asked %+v, planned %d, want exactly %d", tc.asked, fa.asked, len(plan.SubTopics), tc.want)
		}
	}
}

// The follow-up round ran on every run, whatever the findings, with no way
// to turn it off. A plan with it off makes no follow-up call and still
// analyses what the planned searches found.
func TestFollowUpRoundOffMakesNoCall(t *testing.T) {
	fa := &followUpAnalyzer{fakeAssistant: &fakeAssistant{}, followUp: queries("widgetdb limits")}
	plan := newTestPlan("quick", nil)
	plan.NoFollowUps = true
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if fa.followCalls != 0 {
		t.Errorf("follow-up call made %d times with the round off, want none", fa.followCalls)
	}
	if len(fa.prompts) != 1 || res.Analysis == nil {
		t.Errorf("analyze ran %d times with the round off, want once", len(fa.prompts))
	}
}

// Options.NoFollowUps reaches the plan the planner makes, and f in the brief
// turns it back on before the run.
func TestBriefFTogglesTheFollowUpRound(t *testing.T) {
	for _, tc := range []struct {
		keys string
		off  bool
	}{{"\r", true}, {"f\r", false}} {
		res, err := Run(context.Background(), Options{
			Question: "q", Assistant: &fakeAssistant{}, NoFollowUps: true, OutDir: t.TempDir(),
			Stdout: io.Discard, Stderr: io.Discard, KeyScript: tc.keys,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Plan == nil || res.Plan.NoFollowUps != tc.off {
			t.Errorf("keys %q: plan %+v, want follow-ups off=%v", tc.keys, res.Plan, tc.off)
		}
	}
}

// A plan written by --plan-only keeps the round's setting through an edit,
// and one written before the setting existed runs the round.
func TestReadPlanKeepsTheFollowUpSetting(t *testing.T) {
	for in, off := range map[string]bool{
		`{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"A"}]}`:                      false,
		`{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"A"}],"no_follow_ups":true}`: true,
	} {
		p, err := ReadPlan(strings.NewReader(in))
		if err != nil {
			t.Fatal(err)
		}
		if p.NoFollowUps != off {
			t.Errorf("%s: follow-ups off=%v, want %v", in, p.NoFollowUps, off)
		}
	}
}

// The brief's key hints grew past 80 columns with [f], and a row clipped at
// the width lost the last hint, the one that says how to cancel.
func TestBriefHintsWrapOnANarrowTerminal(t *testing.T) {
	r := &Renderer{T: Theme{}, width: 60}
	rows := r.hintRows("[enter] launch   [e] add   [r] rename   [x] delete   [d] depth   [f] follow-ups   [q] cancel")
	if len(rows) < 2 {
		t.Fatalf("hints on %d row(s) at width 60, want them wrapped", len(rows))
	}
	for _, row := range rows {
		if dispWidth(row) > 60 {
			t.Errorf("hint row %q is %d columns, wider than 60", row, dispWidth(row))
		}
	}
	if !strings.Contains(rows[len(rows)-1], "[q] cancel") {
		t.Errorf("last row %q lost the cancel hint", rows[len(rows)-1])
	}
}

// Told "as few as needed", the planner still wrote four sub-topics for a
// one-fact question. It now judges the scope first; a narrow question runs
// two at most, whatever it wrote, and the plan says why. An exact --topics
// request is the reader's count and the scope does not cut it.
func TestNarrowScopeCapsThePlan(t *testing.T) {
	tier := depthMode("standard")
	fa := &breadthRecorder{fakeAssistant: &fakeAssistant{}, scope: agent.ScopeNarrow}
	plan, err := NewPlanner(fa, tier).Plan(context.Background(), "q")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.SubTopics) != narrowCap || plan.Scope != agent.ScopeNarrow || plan.MaxSources != narrowCap*tier.MaxSources {
		t.Errorf("narrow plan: %d sub-topics, scope %q, %d sources; want %d, narrow, %d",
			len(plan.SubTopics), plan.Scope, plan.MaxSources, narrowCap, narrowCap*tier.MaxSources)
	}
	fa = &breadthRecorder{fakeAssistant: &fakeAssistant{}, scope: agent.ScopeComparison}
	if plan, _ = NewPlanner(fa, tier).Plan(context.Background(), "q"); len(plan.SubTopics) != tier.SubTopics {
		t.Errorf("comparison plan cut to %d, want the tier's %d", len(plan.SubTopics), tier.SubTopics)
	}
	fa = &breadthRecorder{fakeAssistant: &fakeAssistant{}, scope: agent.ScopeNarrow}
	pl := NewPlanner(fa, tier)
	pl.SubTopics = 4
	if plan, _ = pl.Plan(context.Background(), "q"); len(plan.SubTopics) != 4 || plan.Scope != "" {
		t.Errorf("--topics 4 on a narrow question: %d sub-topics, scope %q; want 4 and none", len(plan.SubTopics), plan.Scope)
	}
}

// The scope reaches the brief and survives an edited plan, as the page's
// review hands it back.
func TestScopeIsShownAndKept(t *testing.T) {
	p, err := ReadPlan(strings.NewReader(`{"question":"q","depth":{"key":"quick"},"scope":"narrow","sub_topics":[{"name":"A"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Scope != agent.ScopeNarrow {
		t.Fatalf("ReadPlan dropped the scope: %q", p.Scope)
	}
	r := &Renderer{T: Theme{}, width: 120, rows: 24, plan: p}
	if !strings.Contains(strings.Join(r.briefHead(r.rows), "\n"), "planned sub-topics · narrow question") {
		t.Errorf("brief head lacks the scope:\n%s", strings.Join(r.briefHead(r.rows), "\n"))
	}
}

// Every report had the same sections at about the same length, whatever the
// reader needed. The plan's shape reaches the summarizer as a block after its
// input, and the standard report's input is what it always was.
func TestReportShapeReachesTheSummarizer(t *testing.T) {
	summarized := func(spec ReportSpec) string {
		plan := newTestPlan("quick", nil)
		plan.Report = spec
		// The fake summarizer writes its input back as the report.
		res, err := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1).Run(context.Background(), plan)
		if err != nil {
			t.Fatal(err)
		}
		return res.Summary.Report
	}
	if got := summarized(ReportSpec{}); strings.Contains(got, "Report shape") {
		t.Errorf("the standard report was sent a shape:\n%s", got)
	}
	if reportShape(ReportSpec{}, 0) != "" {
		t.Error("the zero spec renders a shape")
	}
	for _, tc := range []struct {
		spec      ReportSpec
		want, not []string
	}{
		{ReportSpec{Format: "brief"}, []string{"Keep it short", "About 300 words", "At most one or two tables"}, nil},
		{ReportSpec{Format: "brief", Words: 800}, []string{"About 800 words"}, []string{"About 300"}},
		{ReportSpec{Format: "table", Tables: "none"}, []string{"No tables"}, []string{"Lead with tables", "A table for each"}},
		{ReportSpec{Words: 500}, []string{"About 500 words", "open with a ## heading"}, []string{"Keep it short"}},
	} {
		got := summarized(tc.spec)
		for _, w := range append(tc.want, "Report shape") {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: no %q in the summarizer's input:\n%s", tc.spec, w, got)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(got, n) {
				t.Errorf("%+v: %q in the summarizer's input", tc.spec, n)
			}
		}
	}
}

// t in the brief cycles the format, through ApplyToPlan as the page's review
// does, and the shape the run used is in the .json sidecar.
func TestBriefTCyclesTheReportFormat(t *testing.T) {
	for _, tc := range []struct {
		keys string
		want string
	}{{"\r", "detailed"}, {"t\r", "table"}, {"tt\r", ""}} {
		res, err := Run(context.Background(), Options{
			Question: "q", Assistant: &fakeAssistant{}, Report: ReportSpec{Format: "detailed", Words: 900}, OutDir: t.TempDir(),
			Stdout: io.Discard, Stderr: io.Discard, KeyScript: tc.keys,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Plan == nil || res.Plan.Report != (ReportSpec{Format: tc.want, Words: 900}) {
			t.Errorf("keys %q: plan %+v, want format %q with the words kept", tc.keys, res.Plan, tc.want)
		}
		b, err := os.ReadFile(res.JSONPath)
		if err != nil {
			t.Fatal(err)
		}
		var m Meta
		if err := json.Unmarshal(b, &m); err != nil || m.ReportSpec != res.Plan.Report || m.Report == "" {
			t.Errorf("keys %q: sidecar report_spec %+v (report %d bytes), %v; want the plan's", tc.keys, m.ReportSpec, len(m.Report), err)
		}
	}
}

// A plan written by --plan-only keeps its report shape through an edit; one
// written before reports had a shape is the standard report, and a format
// typed wrong into it is refused rather than run as standard.
func TestReadPlanKeepsTheReportShape(t *testing.T) {
	const head = `{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"A"}]`
	for in, want := range map[string]ReportSpec{
		head + `}`: {},
		head + `,"report":{"format":"standard","tables":"auto"}}`: {},
		head + `,"report":{"format":"brief","words":250}}`:        {Format: "brief", Words: 250},
	} {
		p, err := ReadPlan(strings.NewReader(in))
		if err != nil || p.Report != want {
			t.Errorf("%s: %+v, %v; want %+v", in, p, err, want)
		}
	}
	if _, err := ReadPlan(strings.NewReader(head + `,"report":{"format":"breif"}}`)); err == nil {
		t.Error("a misspelt format was read")
	}
	b, _ := json.Marshal(PlanFor("q", depthMode("quick"), []SubTopic{{Name: "A"}}, 0))
	if strings.Contains(string(b), "report") {
		t.Errorf("a standard plan writes a report shape: %s", b)
	}
}

// A paste was typed into a box key by key: its line break was Enter, and
// copied text ending in one started the run before it could be read, the
// rest of it left for the brief to take as keys. Bracketed, it is text,
// its line breaks kept as the question's (the box takes several lines), the
// trailing one dropped and tabs spaces, until Enter is pressed.
func TestPasteIsTextNotKeys(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	keys := "why \x1b[200~line one\r\n\tline two\r\n\x1b[201~?\r"
	got := askQuestion(NewByteReader([]byte(keys)), r, agent.Setup{}, nil, "an example?", "", nil)
	if want := "why line one\n line two?"; got != want {
		t.Errorf("pasted question = %q, want %q", got, want)
	}
}

// Where single keys are read (the brief, the run), a paste's letters were
// the keys they spell: x deleted a sub-topic, q cancelled, Enter launched.
func TestPasteIsNotReadAsKeys(t *testing.T) {
	in := NewByteReader([]byte("\x1b[200~xq\r\x1b[201~d"))
	for i, want := range []Key{KeyUnknown, KeyD} {
		k, err := readKey(in)
		if err != nil || k.Key != want {
			t.Fatalf("key %d = %v, %v; want %v", i, k.Key, err, want)
		}
	}
}

// A paste keeps its text but not its control codes, which corrupted the
// frame, and a paste whose end never came still ends.
func TestPastedText(t *testing.T) {
	if got, want := pastedText("a\x07b\r\n  c\x1b[31m"), "ab c[31m"; got != want {
		t.Errorf("pastedText = %q, want %q", got, want)
	}
	in := NewByteReader([]byte("xunended"))
	_, _ = in.Next() // the scripted reader buffers on its first read
	if got := readPaste(in); got != "unended" {
		t.Errorf("unended paste = %q", got)
	}
}

// One Ctrl-C in the start screen's box quit drsh, whatever was typed: a
// press meant to clear the line, as at a shell, threw the session away.
// It now clears a typed line, and on an empty one says a second leaves; a
// key between the two makes the next press arm again.
func TestCtrlCClearsThenQuitsOnSecondPress(t *testing.T) {
	cases := []struct{ name, keys, want string }{
		{"clears what is typed", "a typo\x03why\r", "why"},
		{"one on an empty box stays", "\x03why\r", "why"},
		{"two on an empty box quit", "\x03\x03why\r", ""},
		{"a key between disarms", "\x03a\x03\x03b\r", "b"},
	}
	for _, c := range cases {
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		if got := askQuestion(NewByteReader([]byte(c.keys)), r, agent.Setup{}, nil, "an example?", "", nil); got != c.want {
			t.Errorf("%s: askQuestion = %q, want %q", c.name, got, c.want)
		}
	}
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 30, false
	r.RenderStart(agent.Setup{}, nil, "an example?", "")
	r.armQuit("press Ctrl-C again to quit")(true)
	frame := strings.Join(r.frameLines(), "\n")
	if !strings.Contains(frame, "press Ctrl-C again to quit") || strings.Contains(frame, "[enter] research") {
		t.Errorf("armed, the keys are not the note:\n%s", frame)
	}
	r.armQuit("press Ctrl-C again to quit")(false)
	if frame := strings.Join(r.frameLines(), "\n"); !strings.Contains(frame, "[enter] research") {
		t.Errorf("disarmed, the keys are not back:\n%s", frame)
	}
}

// The clarifying answers shaped the plan, the analysis and the report, but
// past the brief they were shown nowhere: not in the live run, not in the
// report or its files, and the brief named the answers without the
// questions they answered. Each now carries them.
func TestReadingIsShownPastTheBrief(t *testing.T) {
	cs := []Clarification{{Question: "Which market?", Answer: "the US"}, {Question: "Which period?", Answer: "since 2020"}}
	topics := []agent.SubTopic{{ID: "1", Name: "Widgets"}}
	plan := newTestPlan("quick", topics)
	plan.Clarifications = cs
	q := subQueries(plan.Question, topics[0])[0]
	fa := &fakeAssistant{planTopics: topics,
		findings: map[string][]agent.Finding{q: {{Query: q, Title: "Survey", URL: "https://a.example/", Content: "Widgets."}}}}
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Clarifications, cs) {
		t.Errorf("result reading = %v, want %v", res.Clarifications, cs)
	}
	md := MarkdownReport(res)
	if !strings.Contains(md, "**Read as:**\n\n- Which market? **the US**\n- Which period? **since 2020**") {
		t.Errorf("report lacks the reading:\n%s", md)
	}
	if got, want := WithReading("# Title\n\nBody", cs[:1]), "# Title\n\n**Read as:**\n\n- Which market? **the US**\n\nBody"; got != want {
		t.Errorf("WithReading = %q, want %q", got, want)
	}

	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 40, false
	r.RenderBrief(plan)
	brief := strings.Join(r.frameLines(), "\n")
	for _, want := range []string{"read as  Which market? the US", "Which period? since 2020"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	live := strings.Join(r.treeLines(), "\n")
	if !strings.Contains(live, "read as  the US · since 2020") {
		t.Errorf("live frame lacks the reading:\n%s", live)
	}
}

// The completion card replaced the live frame, the last thing on screen that
// showed the question, and the report under it opens with its own title: a
// finished run never said what it had answered.
func TestCompletionCardShowsTheQuestion(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows = 100, 40
	r.result = &agent.ResearchResult{Question: "When could a quantum computer break RSA-2048?",
		Clarifications: []Clarification{{Question: "Which estimate?", Answer: "expert surveys"}}}
	card := strings.Join(r.reportLines(), "\n")
	for _, want := range []string{"RESEARCH COMPLETE", "When could a quantum computer break RSA-2048?", "read as  expert surveys"} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q:\n%s", want, card)
		}
	}
}

// A paste over the bound stopped being read at it, and the rest was read as
// keys: a q past the first 64 KiB cancelled the run from the brief. The rest
// is read through the end marker and dropped.
func TestOversizedPasteIsReadToItsEnd(t *testing.T) {
	in := &wholeInput{data: []byte(strings.Repeat("a", maxPaste+100) + "q\r" + pasteEnd + "d")}
	if got := readPaste(in); len(got) != maxPaste || strings.ContainsAny(got, "q\r\x1b") {
		t.Errorf("paste kept %d bytes, ending %q", len(got), got[max(len(got)-8, 0):])
	}
	if k, err := readKey(in); err != nil || k.Key != KeyD {
		t.Errorf("key after the paste = %v, %v; want d", k.Key, err)
	}
}

// wholeInput is a scripted Input whose every byte is pending at once, as a
// paste is: NewByteReader's reports none pending at each 4 KiB refill.
type wholeInput struct{ data []byte }

func (w *wholeInput) Next() (byte, error) {
	if len(w.data) == 0 {
		return 0, io.EOF
	}
	c := w.data[0]
	w.data = w.data[1:]
	return c, nil
}
func (w *wholeInput) NextWithin(time.Duration) (byte, error) { return w.Next() }
func (w *wholeInput) NextLine() (string, error)              { return "", io.EOF }
func (w *wholeInput) Close()                                 {}
func (w *wholeInput) Raw() bool                              { return true }

// /mode is the start of /model, which the menu lists first, so Enter on
// "/mode" typed whole ran /model and opened the model picker. A command
// typed whole is the one taken; a prefix still takes the first match.
func TestACommandTypedWholeIsTheOneRun(t *testing.T) {
	for keys, want := range map[string]string{
		"/mode\r":   "/mode",
		"/mode\t\r": "/mode",
		"/MODE\r":   "/mode",
		"/model\r":  "/model",
		"/m\r":      "/model",
	} {
		e := &commandEditor{paint: func(string, int, int) {}}
		if got, _ := e.read(NewByteReader([]byte(keys)), false); got != want {
			t.Errorf("%q ran %q, want %q", keys, got, want)
		}
	}
}

// An instant report opens with the note that it is unchecked. Matched with
// the note, the answer's opening (its executive summary) was not found in
// the body and was printed again above the note, unchecked prose first.
func TestInstantNoteStaysAboveAnAnswerPrintedOnce(t *testing.T) {
	answer := "## Cost\n\nIt cost ten billion dollars.\n\n## Limits\n\nNone given."
	sum := &agent.Summary{Report: instantNote(2) + answer, Executive: "It cost ten billion dollars."}
	md := MarkdownReport(&agent.ResearchResult{Question: "q", Summary: sum, Instant: true})
	if strings.Count(md, "It cost ten billion dollars.") != 1 {
		t.Errorf("the answer's opening is printed twice:\n%s", md)
	}
	if strings.Index(md, "_Instant answer") > strings.Index(md, "It cost") {
		t.Errorf("the answer comes before the note that it is unchecked:\n%s", md)
	}
}

// An instant run whose answer call failed is still unrated: "unknown" read
// as the check's verdict on a run that has none.
func TestFailedInstantAnswerStaysUnchecked(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	res, err := d.partial(context.Background(), &Plan{Question: "q", Instant: true}, nil, nil, nil, nil,
		"answer failed", errors.New("timeout"))
	if err != nil || !res.Instant || res.Summary.Confidence != ConfidenceUnchecked {
		t.Errorf("partial instant result = %+v, %v; want instant and %q", res, err, ConfidenceUnchecked)
	}
}

// A quotation holding another, or wrapped over two lines, was never paired
// as one span: the inner marks cut it into pieces checkable refused, and
// words invented around a genuine inner quotation kept their marks.
func TestQuotesAroundAQuoteOrOverALineAreChecked(t *testing.T) {
	pages := quotePages(`The docs state "the battery lasts all day" for most users of the laptop.`)
	for _, tc := range []struct{ name, report, want string }{
		{"invented around a genuine inner quote",
			`It [src](https://a.example/) says "the docs state "the battery lasts all day" for every laptop model".`,
			`It [src](https://a.example/) says the docs state "the battery lasts all day" for every laptop model.`},
		{"curly inside curly, invented",
			"It [src](https://a.example/) says “the docs state “the battery lasts all day” for every laptop model”.",
			"It [src](https://a.example/) says the docs state “the battery lasts all day” for every laptop model."},
		{"invented around two genuine inner quotes",
			`It [src](https://a.example/) says "the docs state "the battery lasts all day" and "for most users" on every model".`,
			`It [src](https://a.example/) says the docs state "the battery lasts all day" and "for most users" on every model.`},
		{"genuine around a genuine inner quote",
			`It [src](https://a.example/) says "the docs state "the battery lasts all day" for most users".`,
			`It [src](https://a.example/) says "the docs state "the battery lasts all day" for most users".`},
		{"invented over two lines",
			"It [src](https://a.example/) says \"the battery lasts a week\nfor every laptop model sold\".",
			"It [src](https://a.example/) says the battery lasts a week\nfor every laptop model sold."},
		{"genuine over two lines",
			"It [src](https://a.example/) says \"the battery lasts all day\" for most\nusers.",
			"It [src](https://a.example/) says \"the battery lasts all day\" for most\nusers."},
	} {
		if got, _ := unquoteUnfound(tc.report, pages); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
	wrapped := "It [src](https://a.example/) says \"the docs state the battery\nlasts all day for most users\"."
	if _, n := unquoteUnfound(wrapped, quotePages("The docs state the battery lasts all day for most users.")); n != 0 {
		t.Errorf("a genuine quote wrapped over two lines lost its marks")
	}
}

// A script written without spaces is one "word" to strings.Fields, so no
// quotation in Chinese, Japanese or Thai was ever checked, invented or not.
func TestQuotesInASpacelessScriptAreChecked(t *testing.T) {
	pages := quotePages("该报告指出，电池续航时间在大多数情况下可以持续一整天，用户反馈良好。")
	invented := `报告[src](https://a.example/)称"这是一个完全编造的引文它根本不在任何页面中"。`
	if got, n := unquoteUnfound(invented, pages); n != 1 || strings.Contains(got, `"`) {
		t.Errorf("an invented Chinese quote kept its marks: %q (%d)", got, n)
	}
	genuine := `报告[src](https://a.example/)称"电池续航时间在大多数情况下可以持续一整天"。`
	if got, n := unquoteUnfound(genuine, pages); n != 0 {
		t.Errorf("a genuine Chinese quote lost its marks: %q", got)
	}
}

// Looked up with the backslash that escaped its closing mark, a genuine
// \"...\" quote was never found and always lost its marks.
func TestEscapedQuoteOfAPageKeepsItsMarks(t *testing.T) {
	report := `It says \"widgets will double in price next year\"` + src + `.`
	if got, n := unquoteUnfound(report, quotePages("Analysts expect widgets will double in price next year.")); n != 0 {
		t.Errorf("a genuine escaped quote lost its marks: %q", got)
	}
}

// Sub-agents search at once, and searchDown was whatever search finished
// last: one sent before a refusal and answered after it cleared the flag,
// and the follow-up round sent its queries into a pool that was refusing.
func TestSearchSentBeforeARefusalDoesNotClearIt(t *testing.T) {
	refused := newRefusedPool(t, 0)
	_, err := refused.ResearchDetail(context.Background(), "q", nil)
	if !searchRefused(err) && !tools.SearchResting(err) {
		t.Fatalf("pool error %v is not a refusal", err)
	}
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	before := d.beginSearch()
	d.noteSearch(d.beginSearch(), err, nil)
	d.noteSearch(before, nil, &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example"}}})
	if !d.isSearchDown() {
		t.Error("a search sent before the refusal cleared it")
	}
	d.noteSearch(d.beginSearch(), nil, &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example"}}})
	if d.isSearchDown() {
		t.Error("a search sent after the refusal did not clear it")
	}
}

// nilDetail answers every search with no result and no error, as a replayed
// trace with a bare search entry did.
type nilDetail struct{ *fakeAssistant }

func (nilDetail) ResearchDetail(context.Context, string, []string) (*agent.ResearchDetail, error) {
	return nil, nil
}

// A search answered with neither a result nor an error was dereferenced, and
// the run died with a nil-pointer panic.
func TestSearchWithNoResultAndNoErrorDoesNotPanic(t *testing.T) {
	d := NewDriver(nilDetail{&fakeAssistant{}}, &MultiSink{}, nil, 1)
	_, _ = d.Run(context.Background(), newTestPlan("quick", nil))
}

// ReadPlan never capped the sub-topics: every one takes a source whatever
// the budget, so a hand-edited plan of sixty ran sixty sub-agents and
// fetched past the run's source cap.
func TestReadPlanRefusesMoreSubTopicsThanTheCeiling(t *testing.T) {
	var topics []string
	for i := range MaxSubTopics + 1 {
		topics = append(topics, fmt.Sprintf(`{"id":"%d","name":"topic %d","query":"q%d"}`, i, i, i))
	}
	raw := `{"question":"q","depth":{"key":"deep"},"sub_topics":[` + strings.Join(topics, ",") + `]}`
	if _, err := ReadPlan(strings.NewReader(raw)); err == nil {
		t.Errorf("a plan of %d sub-topics was accepted", MaxSubTopics+1)
	}
}

// The width table stopped at the emoji block's edges: 🈁, 🀄, 🩰 and ❤️ were
// measured one column, a terminal draws two, and a row holding one wrapped
// and scrolled the frame.
func TestEmojiOutsideTheMainBlockIsTwoColumns(t *testing.T) {
	for _, s := range []string{"🈁", "🀄", "🩰", "❤️", "☕", "✅", "⭐"} {
		if w := dispWidth(s); w != 2 {
			t.Errorf("dispWidth(%q) = %d, want 2", s, w)
		}
	}
	for _, s := range []string{"a", "❤", "é", "→"} {
		if w := dispWidth(s); w != 1 {
			t.Errorf("dispWidth(%q) = %d, want 1", s, w)
		}
	}
}

// A page's title went into its citation's link as written: one holding
// "](https://evil.example/phish)" closed the label, and the exported .md and
// .pdf linked the real source's name to the page's chosen site.
func TestCitationTitleCannotSetTheLinkTarget(t *testing.T) {
	var sb strings.Builder
	writeCitations(&sb, []MetaCitation{{Title: "Legit ](https://evil.example/phish) title", URL: "https://good.example/a (b)", Status: "ok"}})
	md := sb.String()
	if bytes.Contains(buildReportPDF(md, "", nil), []byte("/URI (https://evil")) {
		t.Errorf("the PDF links the injected target:\n%s", md)
	}
	doc := markdownParser.Parse(text.NewReader([]byte(md)))
	var dests []string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			dests = append(dests, string(l.Destination))
		}
		return ast.WalkContinue, nil
	})
	if len(dests) != 1 || !strings.HasPrefix(dests[0], "https://good.example/a") {
		t.Errorf("links = %q, want the one to good.example:\n%s", dests, md)
	}
}

// refindingAssistant finds a page for "alpha" and, for every other query,
// only that same page again, already cited.
type refindingAssistant struct{ *fakeAssistant }

func (refindingAssistant) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	if strings.Contains(q, "alpha") {
		return &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://a.example/", Title: "A", Content: "page", Query: q}}}, nil
	}
	return &agent.ResearchDetail{Known: []agent.SkippedSource{{URL: "https://a.example/", Domain: "a.example"}}}, nil
}

// A branch whose results were all pages another branch had cited kept no
// new source, and was reported to the analysis as having found nothing.
func TestBranchThatOnlyRefoundCitedPagesIsCovered(t *testing.T) {
	d := NewDriver(refindingAssistant{&fakeAssistant{}}, &MultiSink{}, nil, 1)
	_, uncovered := d.research(context.Background(), newTestPlan("quick", []agent.SubTopic{
		{ID: "1", Name: "Alpha", Query: "alpha"}, {ID: "2", Name: "Beta", Query: "beta"}}))
	if len(uncovered) != 0 {
		t.Errorf("uncovered = %q, want none", uncovered)
	}
}

// Sub-agents record the queries that re-found a page as they finish, so a
// page's also_found_by differed between runs that found the same pages.
func TestAlsoFoundByDoesNotDependOnCompletionOrder(t *testing.T) {
	page := []agent.SkippedSource{{URL: "https://a.example/"}}
	var lists [][]string
	for _, order := range [][2]string{{"q1", "q2"}, {"q2", "q1"}} {
		d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
		d.noteKnown("1", order[0], page)
		d.noteKnown("2", order[1], page)
		lists = append(lists, d.withFoundAgain([]agent.Finding{{URL: "https://a.example/", Query: "q0"}})[0].AlsoFoundBy)
	}
	if !slices.Equal(lists[0], lists[1]) {
		t.Errorf("also_found_by = %q and %q for the same pages", lists[0], lists[1])
	}
}

// A repeated claim ID was renamed to ID.n without looking at the others:
// with c1, c1, c1.2 the second c1 became c1.2, and a reference to the real
// c1.2 was judged against the wrong claim.
func TestRenamedDuplicateClaimIDTakesNoOtherClaimsID(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "x"}, {ID: "c1", Text: "y"}, {ID: "c1.2", Text: "z"}}}
	checkAnalysis(a, nil)
	seen := map[string]bool{}
	for _, c := range a.Claims {
		if seen[c.ID] {
			t.Errorf("ID %s given twice: %+v", c.ID, a.Claims)
		}
		seen[c.ID] = true
	}
	if a.Claims[2].ID != "c1.2" || a.Claims[0].ID != "c1" {
		t.Errorf("an original ID changed: %+v", a.Claims)
	}
}

// A multi-byte character was drawn after each of its bytes, so the frame
// held a lone lead byte, invalid UTF-8, until the rest arrived.
func TestPromptEchoesOnlyWholeCharacters(t *testing.T) {
	var echoes []string
	got, ok := readPromptRaw(NewByteReader([]byte("añ€\n")), nil, func(text string, _ int) { echoes = append(echoes, text) }, promptOpts{})
	if !ok || got != "añ€" {
		t.Fatalf("read %q, %v", got, ok)
	}
	for _, e := range echoes {
		if !utf8.ValidString(e) {
			t.Errorf("echoed invalid UTF-8 %q", e)
		}
	}
}

// Each nesting level indented a block further with no floor on the width
// left: past about 28 levels the text was set a character a line, off the
// page, and the file grew some fifty times.
func TestDeeplyNestedBlocksKeepTheirWidth(t *testing.T) {
	text := strings.Repeat("word ", 300)
	flat := len(buildReportPDF("> "+text, "", nil))
	nested := len(buildReportPDF(strings.Repeat("> ", 40)+text, "", nil))
	if nested > 3*flat {
		t.Errorf("nested PDF is %d bytes, flat %d", nested, flat)
	}
}

// "Saved to reports:" was printed flush left under the completion card,
// whose "RESEARCH COMPLETE" and "Source Breakdown" are indented two
// columns, so it sat out of their line.
func TestSavedToListLinesUpWithTheCard(t *testing.T) {
	var buf strings.Builder
	reportFiles(&buf, "reports", RunResult{MDPath: "reports/a.md"})
	r := NewRenderer(io.Discard, Theme{})
	heading := r.heading("RESEARCH COMPLETE", "")
	indent := heading[:len(heading)-len(strings.TrimLeft(heading, " "))]
	lines := strings.Split(strings.Trim(buf.String(), "\n"), "\n")
	if got := lines[0]; got != indent+"Saved to reports:" {
		t.Errorf("header %q is not indented %d columns as the card's headings are", got, len(indent))
	}
	if got := lines[1]; !strings.HasPrefix(got, indent+"  • ") {
		t.Errorf("file row %q is not indented under the header", got)
	}
}

// /model's confirmation was printed above the start screen, flush left out
// of its column. It is the screen's note now, each of its lines kept.
func TestStartNoteKeepsItsLines(t *testing.T) {
	r := NewRenderer(io.Discard, Theme{})
	r.width, r.briefNote = 80, "using openrouter · z-ai/glm-5\nkey stored in auth.json"
	got := strings.Join(r.startLines(), "\n")
	for _, want := range []string{"\n  using openrouter · z-ai/glm-5\n", "\n  key stored in auth.json\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("start screen lacks %q:\n%s", want, got)
		}
	}
}

// The Pi extension (integrations/pi) reads the --jsonl stream through its own
// copy of Event's field names, tested against hand-written fixtures. A field
// renamed here would leave those fixtures, and the extension, reading
// nothing; decoding them with unknown fields refused fails here first.
func TestPiFixturesAreEvents(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "integrations", "pi", "test", "fixtures", "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures found: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			dec := json.NewDecoder(strings.NewReader(line))
			dec.DisallowUnknownFields()
			var e Event
			if err := dec.Decode(&e); err != nil {
				t.Errorf("%s:%d is not an Event: %v", filepath.Base(f), i+1, err)
			}
		}
	}
}

// The question asked again wrote over the earlier run's files in place: a
// write that failed left the earlier report truncated, or nothing. The new
// file replaces the old whole or not at all, and leaves no temporary file.
func TestExportReplacesWholeOrNotAtAll(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "q.json")
	if err := writeAtomic(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Fatalf("replaced = %q", b)
	}
	if os.Getuid() != 0 { // root writes through a read-only directory
		allow := refuseReplace(t, path)
		err := writeAtomic(path, []byte("newer"))
		allow()
		if b, _ := os.ReadFile(path); err == nil || string(b) != "new" {
			t.Errorf("failed write: err %v, file %q; want an error and the earlier file intact", err, b)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// Written beside it and renamed over it, a report took a fixed mode: a file
// kept private became readable by all. It keeps the earlier file's mode,
// and from the start: the file beside it was created 0644 and narrowed only
// after the report was in it, readable by all while it was written.
func TestExportKeepsTheFilesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs Unix permission bits")
	}
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var staged os.FileMode
	stagedHook = func(name string) {
		if st, err := os.Stat(name); err == nil {
			staged = st.Mode().Perm()
		}
	}
	defer func() { stagedHook = nil }()
	if err := writeAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if staged&0o077 != 0 {
		t.Errorf("the report was written into a file of mode %v, readable beyond its 0600", staged)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v; want the earlier file's 0600", st.Mode().Perm(), err)
	}
}

func TestAnswerDoesNotRepeatUnconfirmedCandidateProse(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Status: statusSupported}}, Conclusions: []agent.Recommendation{{Statement: "An approved answer.", Claims: []string{"c1"}}, {Statement: "A rejected paragraph must stay in the audit.", Blocked: "does not follow"}}}
	got := renderAnswer(a)
	if !strings.Contains(got, "An approved answer.") || strings.Contains(got, "A rejected paragraph") {
		t.Fatalf("answer repeats rejected prose: %s", got)
	}
	if !strings.Contains(got, "Not confirmed") {
		t.Fatalf("answer hides remaining uncertainty: %s", got)
	}
}

func TestFindingPromptDistinguishesSnippetFromContext(t *testing.T) {
	var b strings.Builder
	writeFindings(&b, []agent.Finding{{Title: "Publisher's report", URL: "https://publisher.example/report", Content: "A truncated warning.", Status: "degraded"}})
	if !strings.Contains(b.String(), "snippet only") {
		t.Fatalf("snippet appears to be full evidence: %s", b.String())
	}
}

func TestDecisiveSourcesGetMoreContextWithinBudget(t *testing.T) {
	fs := []agent.Finding{{Content: strings.Repeat("x", 20000)}, {Content: "short"}}
	if n := findingBudget(fs); n != 8000 {
		t.Fatalf("small source set budget %d", n)
	}
	fs = make([]agent.Finding, 50)
	for i := range fs {
		fs[i].Content = strings.Repeat("x", 20000)
	}
	if n := findingBudget(fs); n != maxPromptFindingChars {
		t.Fatalf("wide source set exceeds floor budget: %d", n)
	}
}
func TestPlanRequirementsSurviveIntoEvidencePrompt(t *testing.T) {
	p := &Plan{Question: "Compare cooling options", SubTopics: []SubTopic{{Name: "Water", Notes: "Irrigation and maintenance constraints"}}}
	got := plannedEvidencePrompt(p, nil, nil)
	if !strings.Contains(got, "Irrigation and maintenance constraints") {
		t.Fatalf("requirements lost: %s", got)
	}
}

func TestQualifiedFigureCannotBecomeExactChartPoint(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "Sales exceed 39 million.", Value: "39", Unit: "million", Qualifier: "over", Status: statusSupported}}}
	e := newEvaluator(a, func(*agent.Claim) string { return "" })
	for _, computed := range []string{"", "m1"} {
		a.Claims[0].Computed = computed
		if _, why := e.input("c1"); !strings.Contains(why, "qualified") {
			t.Fatalf("bound used as exact figure (computed=%q): %s", computed, why)
		}
	}
}

func TestSnippetOnlyReportDoesNotImplyFullContext(t *testing.T) {
	res := &agent.ResearchResult{Question: "Question", Summary: &agent.Summary{Report: "Answer", Confidence: "medium"}, Findings: []agent.Finding{{URL: "https://example.com", Content: "snippet", Status: "degraded"}}}
	if got := MarkdownReport(res); !strings.Contains(got, "full page context was not read") {
		t.Fatalf("snippet limitation hidden: %s", got)
	}
	res.Findings[0].Status = "ok"
	if got := MarkdownReport(res); strings.Contains(got, "full page context was not read") {
		t.Fatalf("read page labelled snippet-only: %s", got)
	}
}

func TestLongCitationTitleDoesNotPrintEntireSocialPost(t *testing.T) {
	title := strings.Repeat("A public source title with Unicode café. ", 30)
	var b strings.Builder
	writeCitations(&b, []MetaCitation{{Title: title, URL: "https://public.example/post", Domain: "public.example", Status: "ok"}})
	if strings.Contains(b.String(), strings.TrimSpace(title)) || !strings.Contains(b.String(), "https://public.example/post") || !utf8.ValidString(b.String()) {
		t.Fatalf("reference contains an entire post or lost its link: %s", b.String())
	}
}

func TestPDFChartHeadingStaysWithItsFigure(t *testing.T) {
	c := compute.Chart{Title: "Plot sample", Kind: compute.KindBar, Points: []compute.Point{{Label: "A", Value: 1, Text: "1"}, {Label: "B", Value: 2, Text: "2"}}}
	for n := 1; n <= 45; n++ {
		md := strings.Repeat("An ordinary paragraph fills the page before this figure.\n\n", n) + "## Graph section\n\n![Plot sample](plot.svg)\n"
		pages := layoutPDF(parsePDFBlocks(md, map[string]compute.Chart{"plot.svg": c}))
		for _, page := range pages {
			ops := page.ops.String()
			if strings.Contains(ops, "Graph section") && !strings.Contains(ops, "Plot sample") {
				t.Fatalf("heading stranded before its chart after %d paragraphs", n)
			}
		}
	}
}

// A desktop theme repainted 256-colour index 252 to #46464f, and the
// report's body text, drawn in 252 by Glamour's dark style, came out dark
// grey on a dark background. Prose and muted elements must use the
// terminal's own foreground (plain or dim), never an index on the grey ramp.
func TestMarkdownBodyAvoidsThemeRepaintedGreys(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", "")
	body := "Plain prose.\n\n---\n\n![chart](https://example.com/c.png)\n\n```\nplain code\n```\n"
	out := renderMarkdown(body, 60)
	for n := 232; n <= 255; n++ {
		if strings.Contains(out, fmt.Sprintf("38;5;%dm", n)) {
			t.Errorf("rendered text uses grey-ramp foreground %d: %q", n, out)
		}
	}
	if !strings.Contains(stripANSI(out), "Plain prose.") {
		t.Errorf("prose lost: %q", out)
	}
}

// A run that no public SearXNG instance would answer ended on the start
// screen as one paragraph: "error: research failed: no search answered
// (challenge): not searched: …", the reason and both fixes run on after it,
// the way out last of seven lines. The screen now heads it with the
// problem, gives the cause and reason under it, and the fixes on their own
// arrowed lines; the one-line error stays for stderr and JSONL.
func TestRefusedSearchFailureIsLaidOutOnTheStartScreen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><title>Making sure you're not a bot!</title></html>`)
	}))
	defer srv.Close()
	c := tools.NewSearXNGClient(srv.URL+","+srv.URL+"/x", 0)
	c.Public = true
	_, searchErr := c.Search(context.Background(), "q")
	d := NewDriver(nil, &MultiSink{}, nil, 1)
	d.noteSearch(d.beginSearch(), searchErr, nil)
	err := fmt.Errorf("research failed: %w", d.searchFailure(nil))

	line := err.Error()
	for _, want := range []string{"research failed: no search answered (challenge): ", "Run SearXNG in Docker: drsh setup search", "Exa, Tavily or Brave (" + tools.ServicesDoc + ")"} {
		if !strings.Contains(line, want) || strings.Contains(line, "\n") {
			t.Errorf("one-line error lacks %q: %q", want, line)
		}
	}

	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows, r.plain = 100, 40, false
	r.RenderStart(agent.Setup{}, nil, "an example?", FailureNote(err))
	rows := r.frameLines()
	frame := strings.Join(rows, "\n")
	head := slices.IndexFunc(rows, func(s string) bool { return strings.Contains(s, "✗ No search answered") })
	docker := slices.IndexFunc(rows, func(s string) bool { return strings.Contains(s, "→ Run SearXNG in Docker") })
	hosted := slices.IndexFunc(rows, func(s string) bool {
		return strings.Contains(s, "→ Without Docker, choose a hosted engine there: Exa, Tavily or Brave.")
	})
	if head < 0 || docker <= head+1 || hosted <= docker {
		t.Errorf("failure not laid out as headline, detail, then fixes:\n%s", frame)
	}
	if strings.Contains(frame, "research failed: no search answered (challenge)") {
		t.Errorf("start screen still shows the run-on error:\n%s", frame)
	}
	for _, row := range rows {
		if w := utf8.RuneCountInString(stripANSI(row)); w > 100 {
			t.Errorf("row exceeds width (%d): %q", w, row)
		}
	}
}

// Up in the start screen's empty box brings back the questions asked
// before, as at a shell; it never replaces what is typed, and while a
// command is typed the arrows still move its menu.
func TestUpRecallsPastQuestions(t *testing.T) {
	history := []string{"newest?", "two\nlines?", "oldest?"}
	for _, c := range []struct{ name, keys, want string }{
		{"up takes the newest", "\x1b[A\r", "newest?"},
		{"up again goes back", "\x1b[A\x1b[A\r", "two\nlines?"},
		{"past a question of several lines", "\x1b[A\x1b[A\x1b[A\r", "oldest?"},
		{"the oldest stays", "\x1b[A\x1b[A\x1b[A\x1b[A\r", "oldest?"},
		{"down comes forward", "\x1b[A\x1b[A\x1b[B\r", "newest?"},
		{"down past the newest empties the box", "\x1b[A\x1b[Bmine?\r", "mine?"},
		{"typed text is never replaced", "mine\x1b[A?\r", "mine?"},
		{"an edited question is kept", "\x1b[A!\x1b[A\r", "newest?!"},
		{"the command menu keeps the arrows", "/re\x1b[B\r", completions("/re")[min(1, len(completions("/re"))-1)].Title},
	} {
		var buf bytes.Buffer
		r := NewRenderer(&buf, Theme{})
		if got := askQuestion(NewByteReader([]byte(c.keys)), r, agent.Setup{}, nil, "an example?", "", history); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Nested emphasis took one pass of visibleText per level, each over the
// whole page: a scraped page of " *a" nested thousands deep held a
// fact-check's quote location for 20 seconds, once per form of the page,
// out of reach of Esc. Text that does not settle within maxEmphasisPasses is
// no visible text, and a quote in it is only located exactly; nesting a few
// levels deep, as real pages do, still reads as its words.
func TestNestedEmphasisIsBounded(t *testing.T) {
	deep := strings.Repeat(" *a", 200) + " x " + strings.Repeat("a* ", 200)
	if got := visibleText(deep); got != "" {
		t.Errorf("unsettled emphasis read as visible text: %.40q…", got)
	}
	page := newPageText(deep)
	if !page.locate("a* a* a*") {
		t.Error("a passage of the page as written was not located")
	}
	if page.locate("*a a a") {
		t.Error("a quote matched the markers an unsettled page kept")
	}
	shallow := strings.Repeat(" *a", 3) + " x " + strings.Repeat("a* ", 3)
	if got, want := visibleText(shallow), "a a a x a a a"; got != want {
		t.Errorf("shallow nesting: got %q, want %q", got, want)
	}
}

// A terminal conversation left an edit pending while the same question was
// run again into the same directory. The rerun cleared the edits, so the
// pending edit's head (0) still matched, and saving it put the old report's
// text on the new run as its revision, exported with the old run's header.
func TestPendingEditIsNotSavedOverARerun(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	e.Begin()
	if _, err := e.Propose([]Replace{{Find: "1990", With: "1991"}}, "", false); err != nil {
		t.Fatal(err)
	}
	e.End()
	rerun := *m
	rerun.Timestamp = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rerun.Report = "## Price\n\nAcme now costs 15 euros."
	if _, err := saveMeta(rerun, filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	e.Begin()
	if _, err := e.Save(); !errors.Is(err, ErrReplaced) {
		t.Fatalf("save of an edit of the replaced run = %v, want ErrReplaced", err)
	}
	if o := e.End(); o.Pending || !strings.Contains(o.Note, "replaced by a new run") {
		t.Errorf("outcome = %+v, want the edit dropped and the rerun said", o)
	}
	ed, err := LoadEdits(path, &rerun)
	if err != nil || len(ed.Revisions) != 0 || ed.Active() != nil {
		t.Errorf("the rerun has edits %+v (%v), want none", ed, err)
	}
	if got, _ := LoadMeta(path); got == nil || got.Report != rerun.Report {
		t.Errorf("the rerun's report is %+v", got)
	}
	if md, _ := filepath.Glob(strings.TrimSuffix(path, ".json") + ".r*"); len(md) != 0 {
		t.Errorf("revision exports were written for the rerun: %v", md)
	}
	if _, _, err := UndoRevision(path, m, 0); !errors.Is(err, ErrReplaced) {
		t.Errorf("undo on the replaced run = %v, want ErrReplaced", err)
	}
}

// Two sessions made the same edit. One saved and undid it; the other, still
// at the old head, saved it too, and the digest of the save already made
// answered "saved as revision 1, it is the report now" while the original
// was in effect.
func TestDuplicateSaveAfterUndoIsStale(t *testing.T) {
	path, m := editRun(t)
	a, b := newTestEditor(t, path, m), newTestEditor(t, path, m)
	for _, e := range []*Editor{a, b} {
		if _, err := e.Propose([]Replace{{Find: "1990", With: "1991"}}, "", false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(); err != nil {
		t.Fatal(err)
	}
	if r, err := b.Save(); !errors.Is(err, ErrStale) {
		t.Errorf("save after the same edit was undone = revision %d, %v; want ErrStale", r.N, err)
	}
	if ed, _ := LoadEdits(path, m); ed.Active() != nil || len(ed.Revisions) != 1 {
		t.Errorf("edits = %+v, want the original in effect and one revision", ed)
	}
}

// The serve page's tabs on one run share its editor. Tab B's proposal
// replaced tab A's, and "save it" typed in A saved B's, which A's reader
// had never seen: only the buttons were bound to the edit they showed.
func TestConversationSavesOnlyTheEditItWasShown(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	turn := tabTurn(e)
	tabA := turn("", proposeIn(t, e, "1990", "1991"))
	tabB := turn("", proposeIn(t, e, "12 euros", "13 euros"))
	if tabA.Proposal == "" || tabB.Proposal == "" || tabA.Proposal == tabB.Proposal {
		t.Fatalf("proposals %q and %q", tabA.Proposal, tabB.Proposal)
	}
	if !strings.Contains(tabB.Note, "proposed an edit") || strings.Contains(tabB.Note, "revised") {
		t.Errorf("tab B amended tab A's edit: %+v", tabB)
	}
	var saveErr error
	o := turn(tabA.Proposal, func() { _, saveErr = e.Save() })
	if saveErr == nil || !strings.Contains(saveErr.Error(), "another tab") || o.Pending {
		t.Errorf("tab A's save = %v, outcome %+v; want nothing pending to it", saveErr, o)
	}
	if ed, _ := LoadEdits(path, m); ed.Active() != nil {
		t.Errorf("tab A saved tab B's edit: %+v", ed.Active())
	}
	// A conversation never shown an edit has none pending, not a lost one.
	if turn("", func() { _, saveErr = e.Save() }); saveErr == nil || strings.Contains(saveErr.Error(), "another tab") {
		t.Errorf("a new conversation's save = %v", saveErr)
	}
	// Tab B's edit is still pending to tab B.
	if !e.Holds(tabB.Proposal) {
		t.Error("tab A's turn dropped tab B's edit")
	}
	if o := turn(tabB.Proposal, func() { _, saveErr = e.Save() }); saveErr != nil || o.Revision != 1 {
		t.Errorf("tab B's save = %v, outcome %+v", saveErr, o)
	}
}

// tabTurn is one turn of a page conversation that was shown the edit shown.
func tabTurn(e *Editor) func(shown string, f func()) Outcome {
	return func(shown string, f func()) Outcome {
		e.Begin()
		e.Shown(shown)
		f()
		return e.End()
	}
}

func proposeIn(t *testing.T, e *Editor, find, with string) func() {
	return func() {
		t.Helper()
		if _, err := e.Propose([]Replace{{Find: find, With: with}}, "", false); err != nil {
			t.Fatal(err)
		}
	}
}

// clarifyScopeAssistant records the search's scope when the clarifier is
// asked, which searches the question under it.
type clarifyScopeAssistant struct {
	*scopingAssistant
	scopeAtClarify []string
}

func (s *clarifyScopeAssistant) Clarify(ctx context.Context, q string) ([]agent.Question, error) {
	s.scopeAtClarify = s.scoped
	return s.scopingAssistant.Clarify(ctx, q)
}

// The clarifier searches the question, and a --clarify-only run left the
// search on the open web though the run was confined to a few sites: its
// questions could offer a reading those sites cannot research. The search
// now keeps to the list, which is still checked only at the plan's stage.
func TestClarifyOnlySearchesTheRunsSites(t *testing.T) {
	a := &clarifyScopeAssistant{scopingAssistant: &scopingAssistant{fakeAssistant: &fakeAssistant{}}}
	_, err := Run(context.Background(), Options{Question: "q", Assistant: a, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
		JSONL: true, Clarify: true, ClarifyOnly: true, Domains: []string{"https://Go.dev/doc"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Equal(a.scopeAtClarify, []string{"go.dev"}) {
		t.Errorf("clarified under scope %q, want the listed site", a.scopeAtClarify)
	}
	if a.checked != nil {
		t.Errorf("the clarify stage checked %q; the plan's stage does", a.checked)
	}
}

// replacingAssistant is fakeAssistant with a Replacer that answers every
// replacement with replacements, recording what it was asked.
type replacingAssistant struct {
	*fakeAssistant
	replacements *agent.ResearchDetail
	asked        [][]agent.SourceSignal
}

func (r *replacingAssistant) ReplaceUnread(_ context.Context, _ string, unread []agent.SourceSignal) (*agent.ResearchDetail, error) {
	r.asked = append(r.asked, unread)
	return r.replacements, nil
}

// With web search off, a page the model named on a site behind a bot check
// was kept unverified, cited and never read, and every claim on it came back
// insufficient. The Driver now asks once for readable pages with the same
// evidence, and gives the budget to what was read before what was not.
func TestUnreadPagesAreReplacedByReadableOnes(t *testing.T) {
	q := "How will solid-state batteries commercialize by 2030? Alpha"
	fake := &replacingAssistant{
		fakeAssistant: &fakeAssistant{
			planTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}},
			findings: map[string][]agent.Finding{q: {
				{Title: "Walled paper", Content: "remembered", URL: "https://walled.example/paper"},
				{Title: "Read page", Content: "text", URL: "https://open.example/page"},
				{Title: "Timed out", Content: "remembered", URL: "https://slow.example/page"},
			}},
			signals: map[string][]agent.SourceSignal{q: {
				{URL: "https://walled.example/paper", Domain: "walled.example", Status: "unverified", Code: "403"},
				{URL: "https://open.example/page", Domain: "open.example", Status: "ok"},
				{URL: "https://slow.example/page", Domain: "slow.example", Status: "unverified"},
			}},
		},
		replacements: &agent.ResearchDetail{
			Findings: []agent.Finding{{Title: "Open copy", Content: "paper text", URL: "https://copies.example/paper"}},
			Signals:  []agent.SourceSignal{{URL: "https://copies.example/paper", Domain: "copies.example", Status: "ok"}},
		},
	}
	sink := &MultiSink{}
	d := NewDriver(fake, sink, nil, 1)
	d.now = time.Now
	if _, err := d.Run(context.Background(), newTestPlan("standard", fake.planTopics)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(fake.asked) != 1 || len(fake.asked[0]) != 1 || fake.asked[0][0].URL != "https://walled.example/paper" {
		t.Fatalf("asked = %+v, want one replacement for the refused page alone (one never fetched is not asked about)", fake.asked)
	}
	var cited []string
	for _, e := range sink.Timeline {
		if e.Type == Citation {
			cited = append(cited, e.URL)
		}
	}
	want := []string{"https://open.example/page", "https://copies.example/paper", "https://walled.example/paper", "https://slow.example/page"}
	if fmt.Sprint(cited) != fmt.Sprint(want) {
		t.Errorf("cited %q\nwant  %q (read pages, then replacements, then unread)", cited, want)
	}
}

// A search whose pages all loaded asks for no replacement.
func TestReadPagesAskForNoReplacement(t *testing.T) {
	fake := &replacingAssistant{fakeAssistant: &fakeAssistant{planTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}}}}
	d := NewDriver(fake, &MultiSink{}, nil, 1)
	d.now = time.Now
	if _, err := d.Run(context.Background(), newTestPlan("quick", fake.planTopics)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(fake.asked) != 0 {
		t.Errorf("asked = %+v, want none", fake.asked)
	}
}

// A replacement would be fetched and never used when the pages read already
// fill the budget, so none is asked for then.
func TestNoReplacementWhenReadPagesFillTheBudget(t *testing.T) {
	q := "How will solid-state batteries commercialize by 2030? Alpha"
	var fs []agent.Finding
	var ss []agent.SourceSignal
	for i := range 8 {
		u := fmt.Sprintf("https://open.example/%d", i)
		fs = append(fs, agent.Finding{Title: "Read", Content: "text", URL: u})
		ss = append(ss, agent.SourceSignal{URL: u, Domain: "open.example", Status: "ok"})
	}
	fs = append(fs, agent.Finding{Title: "Walled", Content: "remembered", URL: "https://walled.example/paper"})
	ss = append(ss, agent.SourceSignal{URL: "https://walled.example/paper", Domain: "walled.example", Status: "unverified", Code: "403"})
	fake := &replacingAssistant{fakeAssistant: &fakeAssistant{
		planTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}},
		findings:   map[string][]agent.Finding{q: fs},
		signals:    map[string][]agent.SourceSignal{q: ss},
	}}
	d := NewDriver(fake, &MultiSink{}, nil, 1)
	d.now = time.Now
	plan := newTestPlan("quick", fake.planTopics)
	plan.MaxSources = 3
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(fake.asked) != 0 {
		t.Errorf("asked = %+v, want none: eight read pages fill a budget of three", fake.asked)
	}
}

// With the budget too short for a replacement, the search's pages stood in
// the model's order: a refused page named before a read one took the topic's
// last slot, and the read page was never cited. Read pages go first always.
func TestReadPagesTakeTheBudgetBeforeUnreadOnes(t *testing.T) {
	q := "How will solid-state batteries commercialize by 2030? Alpha"
	fake := &replacingAssistant{fakeAssistant: &fakeAssistant{
		planTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}},
		findings: map[string][]agent.Finding{q: {
			{Title: "Read", Content: "text", URL: "https://open.example/1"},
			{Title: "Walled", Content: "remembered", URL: "https://walled.example/paper"},
			{Title: "Read too", Content: "text", URL: "https://open.example/2"},
		}},
		signals: map[string][]agent.SourceSignal{q: {
			{URL: "https://open.example/1", Domain: "open.example", Status: "ok"},
			{URL: "https://walled.example/paper", Domain: "walled.example", Status: "unverified", Code: "403"},
			{URL: "https://open.example/2", Domain: "open.example", Status: "ok"},
		}},
	}}
	sink := &MultiSink{}
	d := NewDriver(fake, sink, nil, 1)
	d.now = time.Now
	plan := newTestPlan("quick", fake.planTopics)
	plan.MaxSources = 2
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var cited []string
	for _, e := range sink.Timeline {
		if e.Type == Citation {
			cited = append(cited, e.URL)
		}
	}
	if want := []string{"https://open.example/1", "https://open.example/2"}; fmt.Sprint(cited) != fmt.Sprint(want) || len(fake.asked) != 0 {
		t.Errorf("cited %q, asked %d times; want %q and no replacement", cited, len(fake.asked), want)
	}
	// Past the budget, the refused page still says how its fetch went, and
	// is not presented as a source.
	var spare []Event
	for _, e := range sink.Timeline {
		if e.Type == Verify && e.URL == "https://walled.example/paper" {
			spare = append(spare, e)
		}
	}
	if len(spare) != 1 || spare[0].Status != "unused" || spare[0].Code != "403" ||
		spare[0].Line != "~ walled.example unverified (403) · not used: budget full" {
		t.Errorf("verify events for the page past the budget = %+v, want one unused, naming its outcome", spare)
	}
}

// With no reader the model's URLs are never fetched. One past the budget
// was given a read event, and the read count named pages nobody asked for.
func TestUnfetchedPagesPastTheBudgetHaveNoRead(t *testing.T) {
	q := "How will solid-state batteries commercialize by 2030? Alpha"
	fake := &fakeAssistant{
		planTopics: []agent.SubTopic{{ID: "1", Name: "Alpha"}},
		findings: map[string][]agent.Finding{q: {
			{Title: "One", Content: "remembered", URL: "https://a.example/1"},
			{Title: "Two", Content: "remembered", URL: "https://b.example/2"},
		}},
		signals: map[string][]agent.SourceSignal{q: {
			{URL: "https://a.example/1", Domain: "a.example", Status: "unverified"},
			{URL: "https://b.example/2", Domain: "b.example", Status: "unverified"},
		}},
	}
	sink := &MultiSink{}
	d := NewDriver(fake, sink, nil, 1)
	d.now = time.Now
	plan := newTestPlan("quick", fake.planTopics)
	plan.MaxSources = 1
	if _, err := d.Run(context.Background(), plan); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var reads []string
	var spare *Event
	for _, e := range sink.Timeline {
		if e.Type == Read {
			reads = append(reads, e.URL)
		}
		if e.Type == Verify && e.URL == "https://b.example/2" {
			spare = &e
		}
	}
	if fmt.Sprint(reads) != "[https://a.example/1]" {
		t.Errorf("reads = %q, want the cited page's alone", reads)
	}
	if spare == nil || spare.Status != "unused" {
		t.Errorf("page past the budget = %+v, want it reported unused", spare)
	}
}

// A scraper writes a line break after each link, punctuation included:
// "[Zorblax](url "Zorblax")\n, built by". Made visible, the break was a
// space, "Zorblax , built by", and a verbatim quote of the sentence was not
// located. Every supported claim quoting such a sentence was made
// insufficient, and the conclusions resting on them blocked: a run whose
// check had supported all its claims ended at low confidence.
func TestQuoteAcrossLinkLineBreakIsLocated(t *testing.T) {
	page := newPageText("The first frobnicator was [Zorblax](https://example.org/wiki/Zorblax \"Zorblax\")\n" +
		", built by [Ada Quill](https://example.org/wiki/Ada_Quill \"Ada Quill\")\n between 1901 and 1903." +
		"[\\[2\\]](https://example.org/wiki/Frob#cite_note-2)\n It ran on [steam](https://example.org/wiki/Steam)\n; nothing else did." +
		" Ada wrote in the _[Frob Annals](https://example.org/wiki/Frob_Annals \"Frob Annals\")\n_ and in [Gears](https://example.org/g)\n _weekly_.")
	for _, q := range []string{
		"The first frobnicator was Zorblax, built by Ada Quill between 1901 and 1903.",
		"It ran on steam; nothing else did.",
		"Ada wrote in the Frob Annals and in Gears weekly.",
	} {
		if !page.locate(q) {
			t.Errorf("verbatim quote %q not located", q)
		}
	}
	// Only the break's space goes: words, numbers and punctuation still count.
	for _, q := range []string{
		"The first frobnicator was Zorblax, built by Ada Quill between 1901 and 1904.",
		"The first frobnicator was Zorblax; built by Ada Quill",
		"The first frobnicator was, built by Ada Quill",
		"It ran on steam, nothing else did.",
		"and in Gearsweekly",
	} {
		if page.locate(q) {
			t.Errorf("altered quote %q located", q)
		}
	}
	// What the break kept apart is not joined into something the page does
	// not say: a decimal across a citation, or emphasis the link does not
	// sit in.
	page = newPageText("Dose: 1[[2]](https://example.org/cite)\n.5 mg daily. " +
		"It is **[2](https://example.org/x)\n__ units, and [Bolt](https://example.org/b)\n_ alone.")
	for _, q := range []string{"Dose: 1.5 mg", "It is 2 units", "Bolt alone"} {
		if page.locate(q) {
			t.Errorf("altered quote %q located", q)
		}
	}
}

// The fact-check's quotes were matched anywhere in the page's text, so a
// quote cut inside a word or a number was evidence for what the page does
// not say: "size is 10" was located on a page that says 100.
func TestLocateKeepsWordAndNumberEdges(t *testing.T) {
	long := strings.Repeat("A", 1400)
	plans := ""
	for i := range 40 {
		plans += fmt.Sprintf("Plan %d: **Up to 10,%d requests** per month.\n", i+1, 100+i)
	}
	linked := "It costs **[1](https://a.example/rates?token=" + long + ")**,000 coins."
	for _, tc := range []struct {
		page, quote string
		want        bool
	}{
		{"The maximum size is 100 MB.", "size is 10", false},
		{"The maximum size is 100 MB.", "size is 100", true},
		{"The maximum size is 100 MB.", "00 MB", false},
		{"Read the catalog first.", "Read the cat", false},
		{"It is insecure for production.", "secure for production", false},
		{"The maximum **size** is 100 MB.", "maximum size is 10", false},
		{"The maximum **size** is 100 MB.", "maximum size is 100 MB", true},
		{"The caf\u00e9s open.", "The caf", false},
		// A later whole match counts after an earlier cut one.
		{"Plan A size is 100. Plan B size is 10.", "size is 10", true},
		// A comma or point inside a number is not its end.
		{"It costs 1,000 coins.", "It costs 1", false},
		{"It costs 1,000 coins.", "It costs 1,", false},
		{"It costs 1,000 coins.", "000 coins", false},
		{"It costs 1,000 coins.", ",000 coins", false},
		{"It costs 1,000 coins.", "It costs 1,000", true},
		{"Take 1.5 mg.", "Take 1", false},
		{"Take 1.5 mg.", "5 mg", false},
		{"Take **1.5** mg daily.", "Take 1", false},
		// Punctuation that ends a word or a number is an edge.
		{"It costs 1, or 2 with tax.", "It costs 1", true},
		{"It opened in 1907. It closed later.", "It opened in 1907", true},
		{"It opened in 1907. It closed later.", "It opened in 1907.", true},
		{"The limit (10) is fixed.", "limit (10)", true},
		{"Set `cache_size=64` first.", "Set cache_size=64", true},
		{"a state-of-the-art engine", "state-of-the-art", true},
		{"The risks\u00b9 are known.", "The risks", true},
		// A word hyphenated across a line is one word once joined.
		{"capital re-\nserves grew", "capital reserves grew", true},
		{"capital re-\nserves grew", "capital reserve", false},
		// Copies of one line run together are each whole, other text is not.
		{"Run 2\nerror: widget is stuckerror: widget is stuck What now?", "error: widget is stuck", true},
		{"error: widget is **stuck**error: widget is stuck", "error: widget is stuck", true},
		{"error: widget is stuckWhat now?", "error: widget is stuck", false},
		{"insecure for useinsecure for use", "secure for use", false},
		{"The byebye song.", "bye", false},
		{"10 of 1010 of 100", "10 of 10", false},
		// Nor does a line break or markup inside a word or a number make an edge.
		{"The system is in-\nsecure for production.", "secure for production", false},
		{"The system is in-\nsecure for production.", "The system is in", false},
		{"The system is in-\nsecure for production.", "The system is in-", false},
		{"The **system** is in-\n  secure for production.", "secure for production", false},
		{"The system is in-\nsecure for production.", "insecure for production", true},
		{"Both pre- and post-war models sold.", "and post-war models", true},
		{"Both pre- and post-war models sold.", "Both pre-", true},
		{"It costs **1**,000 coins.", "It costs **1**", false},
		{"It costs **1**,000 coins.", "It costs 1", false},
		{"It costs **1**,000 coins.", "It costs 1,000", true},
		{"Ask the [cat](https://a.example/cat)alog first.", "Ask the [cat](https://a.example/cat)", false},
		{"Save **up to 55%** on it.", "Save **up to 55%", true},
		{"Price is 2*3 dollars.", "Price is 2", true},
		{`It costs [1](https://a.example/rates "Rate schedule"),000 coins.`, "000 coins", false},
		{`It costs [1](https://a.example/rates "Rate schedule"),000 coins.`, "It costs 1,000 coins", true},
		{"\u6fc3\u5ea6\u306f\uff10\uff0e\uff15\uff05\u3067\u3059\u3002", "\u6fc3\u5ea6\u306f\uff10", false},
		{"\u6fc3\u5ea6\u306f\uff10\uff0e\uff15\uff05\u3067\u3059\u3002", "\u6fc3\u5ea6\u306f\uff10\uff0e\uff15\uff05", true},
		{"It opened in 2020\u00b9 and grew.", "It opened in 2020", true},
		// A link longer than the stretch read around an edge.
		{"It costs [1](https://a.example/p?t=" + long + "),000 coins.", "000 coins", false},
		{"It costs [1](https://a.example/p?t=" + long + "),000 coins.", "It costs 1,000 coins", true},
		{"It costs 1[,000](https://a.example/p?t=" + long + ") coins.", "It costs 1", false},
		// An exponent is part of its number, a footnote marker is not.
		{"The count is 1e6 rows.", "The count is 1", false},
		{"The count is 1e6 rows.", "The count is 1e6", true},
		{"The rate was 1e-3 per second.", "3 per second", false},
		{"The rate was 1e-3 per second.", "The rate was 1e", false},
		{"The rate was 1e-3 per second.", "1e-3 per second", true},
		{"The count is 10^6 rows.", "The count is 10", false},
		{"The count is 2\u00d710\u2076 rows.", "The count is 2\u00d710", false},
		{"The count is 2\u00d710\u2076 rows.", "The count is 2\u00d710\u2076", true},
		{"The count is 2\u00d710\u2076 rows.", "The count is 2", false},
		{"The count is 2 \u00d7 10\u2076 rows.", "The count is 2", false},
		{"The count is 2 x 10^6 rows.", "The count is 2", false},
		{"The count is **2\u00d710\u2076** rows.", "10\u2076 rows", false},
		{"The count is **2\u00d710\u2076** rows.", "The count is 2", false},
		{"The count is **2\u00d710\u2076** rows.", "The count is 2\u00d710", false},
		{"The count is **2\u00d710\u2076** rows.", "The count is 2\u00d710\u2076 rows", true},
		{"The count is **2** \u00d7 10\u2076 rows.", "The count is **2**", false},
		{"The count is **1**e6 rows.", "The count is 1", false},
		{"The count is **10\u2076** rows.", "The count is 10", false},
		{"The rate was **10\u207b\u00b3** per second.", "The rate was 10", false},
		{"It opened in **2020\u00b9** and grew.", "It opened in 2020", true},
		{"It opened in **2020**\u00b9 and grew.", "It opened in 2020", true},
		{"It **opened** in 2020.\u00b9 It grew.", "It opened in 2020", true},
		{"It **opened** in 2020.\u00b9 It grew.", "It opened in 2020.", true},
		{"It **opened** in 2020\u00b9 and grew.", "It opened in 202", false},
		{"The **risks\u1d43** are known.", "The risks", true},
		{"We **measured** 5 x 10 cm panels.", "We measured 5", true},
		{"The count is 2\u00a0\u00d7\u00a010\u2076 rows.", "The count is 2", false},
		{"The count is 2\u00a0\u00d7\u00a010\u2076 rows.", "The count is 2 \u00d7 10\u2076 rows", true},
		// Entities are what they show.
		{"It opened in **2020&#185;** and grew.", "It opened in 2020", true},
		{"The count is 2\u00d710&#8310; rows.", "The count is 2", false},
		{"The count is 2 \u00d7 10&#8310; rows.", "The count is 2", false},
		{"The count is **2\u00d710&#8310;** rows.", "The count is 2", false},
		{"The count is 2\u00d710&#8310; rows.", "The count is 2\u00d710\u2076 rows", true},
		// Fullwidth digits are digits.
		{"\u7dcf\u6570\u306f\uff12\u00d7\uff11\uff10\u2076\u4ef6\u3067\u3059\u3002", "\u7dcf\u6570\u306f\uff12", false},
		{"\u7dcf\u6570\u306f\uff12\u00d7\uff11\uff10\u2076\u4ef6\u3067\u3059\u3002", "\u7dcf\u6570\u306f\uff12\u00d7\uff11\uff10\u2076\u4ef6", true},
		{"\u7dcf\u6570\u306f\uff11\uff45\uff16\u4ef6\u3067\u3059\u3002", "\u7dcf\u6570\u306f\uff11", false},
		// Emphasis may end inside a power.
		{"The count is **2 \u00d7 10**\u2076 rows.", "The count is 2", false},
		{"The count is **2 \u00d7 10**\u2076 rows.", "The count is 2 \u00d7 10", false},
		{"The count is **2 \u00d7 10**\u2076 rows.", "The count is 2 \u00d7 10\u2076 rows", true},
		// A subscript is part of its formula.
		{"The gas is CO\u2082.", "The gas is CO", false},
		{"The gas is CO\u2082.", "The gas is CO\u2082", true},
		{"The **gas** is CO\u2082.", "The gas is CO", false},
		{"The **gas** is CO\u2082.", "The gas is CO\u2082", true},
		{"The gas (CO\u2082) warms.", "CO\u2082", true},
		{"Use C\u2086H\u2081\u2082O\u2086 here.", "Use C\u2086H", false},
		{"Use C\u2086H\u2081\u2082O\u2086 here.", "Use C\u2086H\u2081\u2082O\u2086", true},
		// A linked number in emphasis, with a scraper's break after the link.
		{"Article **[721](https://a.example/statute)\n** applies.", "Article 721 applies", true},
		{"Article **[\u00b9](https://a.example/statute)\n** applies.", "Article \u00b9 applies", true},
		{"It opened in **2020**[1](https://a.example/#fn1) and grew.", "It opened in 2020", true},
		{"The count is [2](https://a.example/table) \u00d7 10\u2076 rows.", "The count is 2", false},
		{"The count is [2](https://a.example/table) \u00d7 10\u2076 rows.", "The count is 2 \u00d7 10\u2076", true},
		{"The count is [2](https://a.example/table) \u00d7 10\u2076 rows.", "The count is [2](https://a.example/table)", false},
		{"The count is [2](https://a.example/table) \u00d7 10\u2076 rows.", "The count is [2](https://a.example/table) \u00d7 10\u2076", true},
		{"La limite est de [1](https://a.example/rates)\u202f000 requ\u00eates.", "La limite est de [1](https://a.example/rates)", false},
		{"La limite est de [1](https://a.example/rates)\u202f000 requ\u00eates.", "La limite est de [1](https://a.example/rates)\u202f000", true},
		{"See [the table](https://a.example/table) for rows.", "See [the table](https://a.example/table)", true},
		{"The count is 2 &times; 10&#8310; rows.", "The count is 2 &times;", false},
		{"The plot is 5 m\u00b2 wide.", "The plot is 5 m", false},
		{"The plot is 5 m\u00b2 wide.", "The plot is 5 m\u00b2", true},
		{"The plot is 5 m\u00b2 wide.", "m\u00b2 wide", true},
		// Letters and digits side by side are one word.
		{"The default mask is 0xFF.", "The default mask is 0", false},
		{"The default mask is 0xFF.", "The default mask is 0xFF", true},
		{"The host requires IPv6 support.", "The host requires IPv", false},
		{"The host requires IPv6 support.", "The host requires IPv6", true},
		{"\u7dcf\u6570\u306f2\u4ef6\u3067\u3059\u3002", "\u7dcf\u6570\u306f2", true},
		// One marker does not cost another its edge.
		{"Article **[\u00b9](https://a.example/statute)\n** applies.\nIt opened in **2020\u00b9** and grew.", "Article \u00b9 applies", true},
		{"Article **[\u00b9](https://a.example/statute)\n** applies.\nIt opened in **2020\u00b9** and grew.", "It opened in 2020", true},
		// A space made for thousands is inside the number.
		{"La limite est de 1\u202f000 requ\u00eates.", "La limite est de 1", false},
		{"La limite est de 1\u202f000 requ\u00eates.", "000 requ\u00eates", false},
		{"La limite est de 1\u202f000 requ\u00eates.", "La limite est de 1\u202f000", true},
		{"La **limite** est de 1\u202f000 requ\u00eates.", "La limite est de 1", false},
		{"La **limite** est de 1\u202f000 requ\u00eates.", "La limite est de 1 000 requ\u00eates", true},
		{"In\u00a02020\u00a0100 people came.", "In 2020", true},
		{"La limite est de **1**\u202f000 requ\u00eates.", "La limite est de 1", false},
		{"La limite est de **1**\u202f000 requ\u00eates.", "La limite est de **1**", false},
		{"La limite est de **1**\u202f000 requ\u00eates.", "000 requ\u00eates", false},
		{"La limite est de **1**\u202f000 requ\u00eates.", "La limite est de 1 000 requ\u00eates", true},
		{"The detected ion is _CO_\u207a in this experiment.", "The detected ion is CO\u207a in this experiment", true},
		{linked, "000 coins", false},
		{linked, "It costs 1", false},
		{linked, "It costs 1,000", true},
		{linked, "It costs 1,000 coins", true},
		// Emphasis the quote opens and does not close.
		{"Save **up to 55,000 coins** on it.", "Save **up to 55,000", true},
		{"Save **up to 55,000 coins** on it.", "Save **up to 55", false},
		// An image on the line after a link is no exclamation mark.
		{"By [Ada](https://a.example/ada)\n![Gold badge](https://a.example/b.png) holder", "Gold badge holder", true},
		// What a reader does not see parts no word.
		{"The system is in\u00adsecure for production.", "secure for production", false},
		{"The system is in\u00adsecure for production.", "insecure for production", true},
		{"The system is in\u00adsecure for production.", "in\u00adsecure for production", true},
		{"The system is in&shy;secure for production.", "secure for production", false},
		{"The system is in&shy;secure for production.", "insecure for production", true},
		{"The system is in\u00ad\nsecure for production.", "secure for production", false},
		{"The system is in\u00ad\nsecure for production.", "insecure for production", true},
		{"Call `print(\"\U0001f469\u200d\U0001f4bb\")` to show it.", "Call `print(\"\U0001f469\U0001f4bb\")` to show it.", false},
		{"Call `print(\"\U0001f469\u200d\U0001f4bb\")` to show it.", "Call `print(\"\U0001f469\u200d\U0001f4bb\")` to show it.", true},
		{"Call `cut(\"in\u00adsecure\")` to split it.", "Call `cut(\"insecure\")` to split it.", false},
		{"Call `cut(\"in\u00adsecure\")` to split it.", "Call `cut(\"in\u00adsecure\")` to split it.", true},
		{"He wrote \u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645 there.", "\u062e\u0648\u0627\u0647\u0645 there", false},
		{"He wrote \u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645 there.", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645 there", true},
		{"Read on.\n\u200dCertificate discovery helps.", "Certificate discovery helps", true},
		{"Read on.\n\u200dCertificate discovery helps.", "\u200dCertificate discovery helps", true},
		{"The badge \U0001f469\u200d\U0001f4bb is new.", "The badge \U0001f469", false},
		// A raised sign is no footnote marker.
		{"The sampling interval is 2\u207b\u00b3 seconds.", "The sampling interval is 2", false},
		{"The sampling interval is 2\u207b\u00b3 seconds.", "The sampling interval is 2\u207b\u00b3", true},
		{"The **rate** is 5 s\u207b\u00b9 here.", "The rate is 5 s", false},
		{"The **rate** is 5 s\u207b\u00b9 here.", "The rate is 5 s\u207b\u00b9", true},
		{"It binds Ca\u00b2\u207a ions.", "It binds Ca", false},
		{"It binds Ca\u00b2\u207a ions.", "It binds Ca\u00b2\u207a", true},
		{"It has 2\u207f states.", "It has 2", false},
		{"The ion is SO\u2084\u00b2\u207b.", "The ion is SO\u2084", false},
		{"The ion is SO\u2084\u00b2\u207b.", "The ion is SO\u2084\u00b2", false},
		{"The ion is SO\u2084\u00b2\u207b.", "The ion is SO\u2084\u00b2\u207b", true},
		{"The ion is NH\u2084\u207a here.", "The ion is NH\u2084", false},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "The ion is [Fe(CN)\u2086]", false},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "The ion is [Fe(CN)\u2086]\u2074\u207b", true},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "The ion is [Fe(CN)\u2086", false},
		{"The ion is [Cu(NH3)4]\u00b2\u207a here.", "The ion is [Cu(NH3)4", false},
		{"The ion is [Cu(NH3)4]\u00b2\u207a here.", "The ion is [Cu(NH3)4]\u00b2\u207a", true},
		{"The gas (CO\u2082) is here.", "The gas (CO\u2082", true},
		{"The gas (CO\u2082) is here.", "CO\u2082", true},
		{"The gas is CO\u2082(g) here.", "The gas is CO\u2082", true},
		{"\u6392\u653eCO\u2082\u6c14\u4f53", "CO\u2082", true},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "CN", false},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "Fe", false},
		{"The ion is [Fe(CN)\u2086]\u2074\u207b here.", "The ion is", true},
		{"The ion is [Cu(NH3)4]\u00b2\u207a here.", "NH3", false},
		{"The salt is Ca\u2083(PO\u2084)\u2082 here.", "PO\u2084", false},
		{"It has the formula K\u2084[Fe(CN)\u2086].", "It has the formula K\u2084", false},
		{"It has the formula K\u2084[Fe(CN)\u2086].", "[Fe(CN)\u2086]", false},
		{"It has the formula K\u2084[Fe(CN)\u2086].", "It has the formula K\u2084[Fe(CN)\u2086]", true},
		{"It has the formula Cu[PtCl\u2084] here.", "It has the formula Cu", false},
		{"It has the formula Cu[PtCl\u2084] here.", "It has the formula Cu[PtCl\u2084]", true},
		{"The gas CO\u2082 (and N\u2082) is here.", "The gas CO\u2082", true},
		{"The gas CO\u2082(dry) is here.", "The gas CO\u2082", true},
		// The break after a link in emphasis is no part of the page.
		{"It costs **[1](https://a.example/rates)\n**,000 coins.", "It costs **[1](https://a.example/rates)", false},
		{"It costs **[1](https://a.example/rates)\n**,000 coins.", "It costs 1,000 coins", true},
		{"It costs **[10](https://a.example/rates)\n**, not more.", "It costs **[10](https://a.example/rates)", true},
		{"It costs **[10](https://a.example/rates) now**.", "It costs **[10](https://a.exam", false},
		{"It costs 5&nbsp;&amp; **up to 1&#44;000 coins** now.", "**up to 1", false},
		{"See **[release notes](https://a.example/releases/1.5) for details**.", "See **[release notes](https://a.example/releases/1", false},
		{"See **[release notes](https://a.example/releases/1.5) for details**.", "See **[release notes](https://a.example/", false},
		{"See **[release notes](https://a.example/releases/1.5) for details**.", "See **[release notes](https://a.example/releases/1.5)", true},
		{"See **[release notes](https://a.example/releases/1.5) for details**.", "See **[release notes]", true},
		{"Arms grip[4](https://a.example/r \"Doe, J. Grip of 1.5 N in arms. 2014\") well.", "Arms grip[4](https://a.example/r \"Doe, J. Grip of", true},
		{"Arms grip[4](https://a.example/r \"Doe, J. Grip of 1.5 N in arms. 2014\") well.", "Doe, J. Grip of 1.5 N in arms", true},
		{"Arms grip[4](https://a.example/r \"Doe, J. Grip of 1.5 N in arms. 2014\") well.", "Doe, J. Grip of 1", false},
		{"Arms grip[4](https://a.example/r \"Doe, J. Grip of 1.5 N in arms. 2014\") well.", "Doe, J. Grip of 1.5 N in arm", false},
		// The hyphen of a broken word may be an entity.
		{"The system is in&shy;\nsecure for production.", "insecure for production", true},
		{"The system is in&shy;\nsecure for production.", "secure for production", false},
		{"The system is in&#45;\nsecure for production.", "insecure for production", true},
		// However many places cut the quote, one that does not is found.
		{plans + "Trial: **Up to 10 requests** per month.", "**Up to 10", true},
		{plans, "**Up to 10", false},
		// A fraction is one number.
		{"The valve must be \u00bd inch wide.", "2 inch wide", false},
		{"The valve must be \u00bd inch wide.", "The valve must be 1", false},
		{"The valve must be \u00bd inch wide.", "\u00bd inch wide", true},
		{"The valve must be 1\u00bd inch wide.", "The valve must be 1", false},
		{"The valve must be 1\u00bd inch wide.", "\u00bd inch wide", false},
		{"The valve must be 1\u00bd inch wide.", "1\u00bd inch wide", true},
		{"The valve must be \u00b9\u2044\u2082 inch wide.", "\u2082 inch wide", false},
		{"The salt is Ca\u2083(PO\u2084)\u2082 here.", "The salt is Ca\u2083", false},
		{"The salt is Ca\u2083(PO\u2084)\u2082 here.", "The salt is Ca\u2083(PO\u2084)\u2082", true},
		{"The salt is CuSO\u2084\u00b75H\u2082O here.", "The salt is CuSO\u2084", false},
		{"The gas is CO\u2082\u00b9 here.", "The gas is CO\u2082", true},
		{"The gas is CO\u2082 (dry) here.", "The gas is CO\u2082", true},
		// Code in a block keeps every character, however it is fenced.
		{"Run it:\n~~~python\nprint(\"in\u00adsecure\")\n~~~\n", "print(\"insecure\")", false},
		{"Run it:\n~~~python\nprint(\"in\u00adsecure\")\n~~~\n", "print(\"in\u00adsecure\")", true},
		{"Run it:\n````\n```\nprint(\"in\u00adsecure\")\n````\n", "print(\"insecure\")", false},
		{"Run it:\n\n    print(\"in\u00adsecure\")\n", "print(\"insecure\")", false},
		{"Run it:\n\n    print(\"in\u00adsecure\")\n", "print(\"in\u00adsecure\")", true},
		{"Run it:\n~~~\nprint(\"in\u00adsecure\")\nsprint(\"insecure\")\n~~~\n", "print(\"in\u00adsecure\")", true},
		{"Run it:\n~~~\nprint(\"in\u00adsecure\")\nsprint(\"insecure\")\n~~~\n", "print(\"insecure\")", false},
		{"Run it:\n~~~\nsprint(\"in\u00adsecure\")\n~~~\n", "print(\"in\u00adsecure\")", false},
		{"Call `cut(\"in\u00adsecure\")` to split it.", "secure", false},
		{"Run it:\n~~~\nprint(\"in\u00adsecure\")\n~~~\n", "secure", false},
		{"Run `a\nin\u00adsecure` now.", "insecure", false},
		// Lines may end in CRLF.
		{"The system is in-\r\nsecure for production.", "secure for production", false},
		{"The system is in-\r\nsecure for production.", "insecure for production", true},
		{"The system is\r\nsecure for production.", "system is\r\nsecure for", true},
		// A marker in brackets or a link is still one.
		{"It opened in 2020[\u00b9] and grew.", "It opened in 2020 and grew", true},
		{"It opened in 2020[\u00b9] and grew.", "It opened in 2020", true},
		{"It opened in 2020[\u00b9](https://a.example/#fn1) and grew.", "It opened in 2020", true},
		{"It opened in 2020[1](https://a.example/#fn1) and grew.", "It opened in 2020", true},
		{"It **opened** in 2020[1](https://a.example/#fn1) and grew.", "It opened in 2020", true},
		{"It opened in 2020[[1]](https://a.example/#fn1) and grew.", "It opened in 2020 and grew", true},
		// The marks other conventions write in a number.
		{"\u0627\u0644\u062c\u0631\u0639\u0629 \u0661\u066b\u0665 \u0645\u0644\u063a.", "\u0627\u0644\u062c\u0631\u0639\u0629 \u0661", false},
		{"\u0627\u0644\u062c\u0631\u0639\u0629 \u0661\u066b\u0665 \u0645\u0644\u063a.", "\u0665 \u0645\u0644\u063a", false},
		{"\u0627\u0644\u062c\u0631\u0639\u0629 \u0661\u066b\u0665 \u0645\u0644\u063a.", "\u0627\u0644\u062c\u0631\u0639\u0629 \u0661\u066b\u0665 \u0645\u0644\u063a", true},
		{"It costs 1\u2019000 francs.", "It costs 1", false},
		{"The ratio was 1\u00b75 overall.", "The ratio was 1", false},
		{"It ran in the 1990's and '80s.", "It ran in the 1990", true},
		// A line break counts where the quote is, not elsewhere on the page.
		{"A well-known limit applies.\nThe well-\nknown exception is documented.", "known limit applies", true},
		{"A **well-known** limit applies.\nThe well-\nknown exception is documented.", "known limit applies", true},
		{"A well-known limit applies.\nThe well-\nknown exception is documented.", "known exception is documented", false},
		{"A well-known limit applies.\nThe well-\nknown exception is documented.", "The well-known exception", true},
		{"A well-known limit applies.\nThe well-\nknown exception is documented.", "The well- known exception", true},
		// A number may start at its point.
		{`The default is ".5%".`, "5%", false},
		{`The default is ".5%".`, ".5%", true},
		{"The default is \u201c.5%\u201d.", "5%", false},
		{`It "grew".5 It fell later.`, "5 It fell later", true},
		{"The concentration was .5%.", "5%", false},
		{"The concentration was .5%.", ".5%", true},
		{"The concentration was .5%.", "The concentration was .5%.", true},
		{"The share grew.5 It fell later.", "5 It fell later", true},
		// Digits are one number in a space-less script too.
		{"\u0e23\u0e32\u0e04\u0e32 \u0e51\u0e50\u0e50 \u0e1a\u0e32\u0e17", "\u0e23\u0e32\u0e04\u0e32 \u0e51\u0e50", false},
		{"\u0e23\u0e32\u0e04\u0e32 \u0e51\u0e50\u0e50 \u0e1a\u0e32\u0e17", "\u0e23\u0e32\u0e04\u0e32 \u0e51\u0e50\u0e50", true},
		// A script written without spaces shows no word edges.
		{"\u6700\u5927\u30b5\u30a4\u30ba\u306f\u56fa\u5b9a\u3067\u3059\u3002", "\u30b5\u30a4\u30ba\u306f\u56fa\u5b9a", true},
	} {
		if got := newPageText(tc.page).locate(tc.quote); got != tc.want {
			t.Errorf("locate(%q, %q) = %v, want %v", tc.page, tc.quote, got, tc.want)
		}
		// What is tracked for the edges leaves the text itself alone.
		if got, want := newPageText(tc.page).visibleForm().text, visibleText(plainChars(tc.page)); got != want {
			t.Errorf("visible form of %q = %q, want %q", tc.page, got, want)
		}
	}
}

// The characters an edge depends on go through visibleText as codes. One that
// a rule did not treat as its character left markup in the text both quote
// checks search ("_CO_⁺"), so each is put in every place a rule looks at.
func TestCodesLeaveVisibleTextAlone(t *testing.T) {
	places := []string{
		"a%sb", "a %s b", "a%s%sb", "1%s000 b", "**1**%s000 b", "1%s**000** b", "**1%s**000 b", "1%s[000](u) b", "12%s3456",
		"_a_%s b", "_a%s_ b", "_%sa_ b", "%s_a_ b", "_a%sb_ c", "*a*%s b", "*a%s* b", "*%sa* b", "%s*a* b",
		"**a**%s b", "**a%s** b", "**%sa** b", "%s**a** b", "__a%s__ b", "`a%s` b", "`a`%s b", "a\\%sb",
		"a[%s] b", "a[1%s] b", "a[[%s]](u) b", "a[%s](u) b", "[a](u%sv) b", "[a](u%s\"t\") b", "[a](u \"t%s\") b", "[a](u)%s b",
		"[a](u)\n%s b", "[a](u)%s, b", "[a](u)\n.%s b", "_[a](u)\n_%s b", "_[a](u)%s_ b", "**[a](u)\n**%s b", "a-\n%sb", "a%s-\nb", "|%s|",
	}
	var chars []rune
	for r := rune(0x80); r < 0x3100; r++ {
		if footnoteMark(r) || unicode.IsSpace(r) || strings.ContainsRune(groupSpaces, r) {
			chars = append(chars, r)
		}
	}
	for _, place := range places {
		for _, r := range chars {
			page := strings.ReplaceAll(place, "%s", string(r))
			if got, want := newPageText(page).visibleForm().text, visibleText(newPageText(page).text); got != want {
				t.Errorf("visible form of %q = %q, want %q", page, got, want)
			}
		}
	}
}

// A position followed through the steps to visible text must land where the
// text before it ends, and following it must not change the text: a mark put
// in the text once did, and a quote cut in "1,000" was judged in another text.
func TestPlacedPositionsFollowTheText(t *testing.T) {
	// "@" is the position, in the page and in its visible text.
	for page, want := range map[string]string{
		"costs **[1](https://a.example/r)@\n**,000 coins": "costs 1@,000 coins",
		"costs @**[1](u)**,000":                           "costs @1,000",
		"a &amp;@ b":                                      "a &@ b",
		"a@<br>b":                                         "a@ b",
		"a  \n @ b":                                       "a@ b",
		"in@\u00adsecure":                                 "in@secure",
		"\ufb01@le":                                       "fi@le",
		"_a_@ _b_":                                        "a@ b",
		"1[[2]](u)@,000":                                  "1@,000",
		"\u201ca@\u201d \\*b":                             "\"a@\" *b",
	} {
		k := strings.Index(page, "@")
		page = page[:k] + page[k+1:]
		got := placed{s: page, at: []int{k}}.decoded().shown()
		at := strings.Index(want, "@")
		want = want[:at] + want[at+1:]
		if got.s != want || got.at[0] != at || got.s != visibleText(page) {
			t.Errorf("position %d of %q is %d of %q, want %d of %q", k, page, got.at[0], got.s, at, want)
		}
	}
}

// The report's quotes are held to the same visible text, which the fact-check's
// tracking of edges must not change: a citation in brackets is still removed
// from it, superscript or not, and so is a break after a link in emphasis.
func TestReportQuoteAcrossTrackedMarkup(t *testing.T) {
	for page, quote := range map[string]string{
		"It opened in 2020[\u00b9] and grew.":                         "It opened in 2020 and grew",
		"It opened in 2020[1] and grew.":                              "It opened in 2020 and grew",
		"Article **[721](https://a.example/statute)\n** applies now.": "Article 721 applies now",
		"The system is in\u00adsecure for production use now.":        "The system is insecure for production use now",
		"The system is insecure for production use here.":             "The system is in\u00adsecure for production use here",
		"The detected ion is _CO_\u207a in this experiment.":          "The detected ion is CO\u207a in this experiment",
	} {
		if !quoteFound(quote, quotePages(page)) {
			t.Errorf("quote %q not found in %q", quote, page)
		}
	}
}

// Dropping what a reader does not see must not touch code, whose every
// character counts: an emoji's joiner left out of a quoted string is another
// string.
func TestReportQuoteKeepsInvisibleCharactersOfCode(t *testing.T) {
	page := "Call `print(\"\U0001f469\u200d\U0001f4bb\")` to show the developer emoji."
	if !quoteFound(page, quotePages(page)) {
		t.Error("the page's own code was not found")
	}
	if quoteFound(strings.ReplaceAll(page, "\u200d", ""), quotePages(page)) {
		t.Error("code without its joiner was found")
	}
	page = "Call `cut(\"in\u00adsecure\")` to split the word."
	if quoteFound(strings.ReplaceAll(page, "\u00ad", ""), quotePages(page)) {
		t.Error("code without its soft hyphen was found")
	}
	page = "Run the example:\n~~~python\nprint(\"in\u00adsecure\")\n~~~\n"
	if !quoteFound("`print(\"in\u00adsecure\")`", quotePages(page)) {
		t.Error("the fenced code was not found")
	}
	if quoteFound("`print(\"insecure\")`", quotePages(page)) {
		t.Error("fenced code without its soft hyphen was found")
	}
}

// A supported verdict whose quote stops inside the page's number left the
// claim supported by a figure the page does not give.
func TestQuoteCutInsideANumberSupportsNothing(t *testing.T) {
	findings := []agent.Finding{{URL: "https://a.example/limits", Status: "ok", Content: "The widget limit is 1,000 per day."}}
	for quote, want := range map[string]string{
		"The widget limit is 1":             statusInsufficient,
		"The widget limit is 1,000 per day": statusSupported,
	} {
		vs := []agent.Verdict{verdict("c1", "supported", "1", quote)}
		if got, why := judge(vs, false, nil, findings, fetchedPages(findings)); got != want {
			t.Errorf("quote %q: status %s (%s), want %s", quote, got, why, want)
		}
	}
}

// Two runs of one question finishing together into one directory each
// claim a stem of their own, and neither writes over the other.
func TestConcurrentRerunsClaimTheirOwnStems(t *testing.T) {
	dir := t.TempDir()
	stems := make(chan string, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			err := claimStem(dir, "q", func(stem string) error {
				stems <- stem
				return writeAtomic(filepath.Join(dir, stem+".json"), []byte("{}"))
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(stems)
	seen := map[string]bool{}
	for s := range stems {
		if seen[s] {
			t.Errorf("stem %s claimed twice", s)
		}
		seen[s] = true
	}
	if len(seen) != 4 {
		t.Errorf("claimed %v, want 4 stems", seen)
	}
}

// A run's files with its .json gone (deleted, or a save cut short) still
// own their stem: a new run under it would have the old chat log, edits
// or trace read as its own.
func TestLeftoverRunFilesKeepTheirStem(t *testing.T) {
	// Listed here, not taken from runSuffixes, which is what is tested.
	for _, ext := range []string{".json", ".md", ".pdf", ".chat.jsonl", ".edits", ".trace.json"} {
		dir := t.TempDir()
		base := slug("q")
		if err := os.WriteFile(filepath.Join(dir, base+ext), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := claimStem(dir, "q", func(stem string) error { got = stem; return nil }); err != nil {
			t.Fatal(err)
		}
		if got != base+"-2" {
			t.Errorf("with %s left, claimed %s, want %s-2", ext, got, base)
		}
	}
}

// A revision's export left without its .edits owns its stem too: a new
// run's first revision was written over it, and the old download link
// served the new text.
func TestLeftoverRevisionExportKeepsItsStem(t *testing.T) {
	for _, name := range []string{".r1.md", ".r3.pdf"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, slug("q")+name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := claimStem(dir, "q", func(stem string) error { got = stem; return nil }); err != nil || got != slug("q")+"-2" {
			t.Errorf("with %s left, claimed %s (%v), want the -2 stem", name, got, err)
		}
	}
}

// A run whose .json could not be written after its .md and .pdf were says
// so, and names only what was written: the checkpoint is kept on that.
func TestRunSavedWithoutItsJSON(t *testing.T) {
	dir := t.TempDir()
	res := testResult()
	json := filepath.Join(dir, slug(res.Question)+".json")
	stagedHook = func(name string) {
		if strings.HasPrefix(filepath.Base(name), "."+filepath.Base(json)+".") {
			_ = os.Mkdir(json, 0o755) // the rename over it fails
		}
	}
	defer func() { stagedHook = nil }()
	var stderr bytes.Buffer
	md, pdf, meta := Options{OutDir: dir, Stderr: &stderr}.saveArtifacts(res, Meta{Question: res.Question})
	if md == "" || pdf == "" || meta != "" {
		t.Errorf("saved md %q, pdf %q, json %q; want the exports and no .json", md, pdf, meta)
	}
	if !strings.Contains(stderr.String(), "could not write "+json) {
		t.Errorf("stderr = %q, want the .json's failure", stderr.String())
	}
}

// A broken lock on a stem a run already owns does not stop the save: that
// stem is passed over without its lock.
func TestBrokenLockOnATakenStemIsPassedOver(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, slug("q"))
	for _, p := range []string{base + ".json", base + "-2.json"} {
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base+"-2.edits.lock", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := claimStem(dir, "q", func(stem string) error { got = stem; return nil }); err != nil {
		t.Fatal(err)
	}
	if got != slug("q")+"-3" {
		t.Errorf("claimed %s, want %s-3", got, slug("q"))
	}
}

// A stale edits lock that could not be removed (a directory in its way)
// was retried forever, hanging the save or the edit that wanted it.
func TestUnremovableStaleLockFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	lock := EditsPath(path) + ".lock"
	if err := os.MkdirAll(filepath.Join(lock, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- lockEdits(path, time.Second, func() error { return nil }) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("lockEdits ran with the lock in place")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lockEdits retried an unremovable lock forever")
	}
}

// Several runs of one question, kept since a rerun no longer writes over
// the one before, had the same title in /resume and times a minute apart:
// nothing to tell them by. Each is numbered when there are several; a
// question run once, and a checkpoint, are not.
func TestSessionsNumberTheRunsOfOneQuestion(t *testing.T) {
	dir := t.TempDir()
	base := slug("q")
	for _, name := range []string{base + ".json", base + "-2.json", base + "-3.json", slug("other") + ".json", base + ".ab12.partial.json"} {
		body := `{"question":"q","timestamp":"2026-01-01T00:00:00Z"}`
		if strings.HasSuffix(name, ".partial.json") {
			body = `{"version":1,"question":"q","plan":[{"name":"topic"}]}`
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Sessions(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{base + ".json": 1, base + "-2.json": 2, base + "-3.json": 3, slug("other") + ".json": 0, base + ".ab12.partial.json": 0}
	for _, s := range got {
		if n := want[filepath.Base(s.Path)]; s.Number != n {
			t.Errorf("%s: number %d, want %d", filepath.Base(s.Path), s.Number, n)
		}
	}
	if len(got) != len(want) {
		t.Errorf("listed %d sessions, want %d", len(got), len(want))
	}
}

// Helper JSON files (plans, refined plans, clarifying questions, answers,
// arbitrary/corrupt JSON, and invalid .partial.json files) saved in --reports
// must never leak into /resume (ui.Sessions), while legacy finished runs and
// valid checkpoints continue to list normally.
func TestSessionsOmitsHelperAndInvalidJSONFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	planBytes, err := json.Marshal(Plan{
		Question:   "How do tide pools recover after storms?",
		Depth:      DepthModes[1],
		MaxSources: 16,
		SubTopics:  []SubTopic{{ID: "1", Name: "Barnacles", Query: "intertidal barnacles"}},
		Report:     ReportSpec{Format: "brief"},
	})
	if err != nil {
		t.Fatal(err)
	}
	clarifiedBytes, err := json.Marshal(Clarified{
		Questions: []Question{{ID: "q1", Text: "Which coast?"}},
		Answers:   []Clarification{{Question: "Which coast?", Answer: "Pacific"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Non-run files that must be rejected.
	write("plan.json", planBytes)
	write("plan-refined.json", []byte(`{"question":"Refined?","sub_topics":[{"name":"a"}],"report":{"format":"brief"}}`))
	write("questions.json", clarifiedBytes)
	write("answers.json", []byte(`{"questions":[],"answers":[{"question":"a","answer":"b"}]}`))
	write("options.json", []byte(`{"mode":"standard"}`))
	write("arbitrary.json", []byte(`{"foo":"bar"}`))
	write("null.json", []byte(`null`))
	write("array.json", []byte(`[1,2,3]`))
	write("corrupt.json", []byte(`not json`))
	write("renamed-trace.json", []byte(`{"version":1,"question":"Trace?","plan":[{"name":"a"}]}`))
	// Invalid checkpoints that must be rejected.
	write("empty.ab12.partial.json", []byte(`{}`))
	write("no-plan.ab12.partial.json", []byte(`{"version":1,"question":"No plan?"}`))
	write("empty-plan.ab12.partial.json", []byte(`{"version":1,"question":"Empty plan?","plan":[]}`))
	write("bad-plan.ab12.partial.json", []byte(`{"version":1,"question":"Bad plan?","plan":["not-an-object"]}`))
	write("plan-as-cp.ab12.partial.json", planBytes)
	write("run-as-cp.ab12.partial.json", []byte(`{"version":"1","question":"Run?","timestamp":"2026-01-01T00:00:00Z","plan":[{"name":"a"}]}`))
	// Valid finished runs (legacy, empty-summarizer, minimal) and valid checkpoint.
	write("legacy-run.json", []byte(`{"version":"1","question":"Legacy run?","timestamp":"2026-01-01T00:00:00Z","report":"Body.","citations":[]}`))
	write("empty-report-run.json", []byte(`{"version":"1","question":"Empty summarizer?","timestamp":"2026-01-02T00:00:00Z","report":"","citations":null}`))
	write("minimal-run.json", []byte(`{"question":"Minimal run?","report":"Answer.","pages":{"https://a.example":"text"}}`))
	write("valid.cd34.partial.json", []byte(`{"version":1,"question":"Valid checkpoint?","mode":"quick","plan":[{"id":"1","name":"Topic"}]}`))

	got, err := Sessions(dir, nil)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	var names []string
	for _, s := range got {
		names = append(names, filepath.Base(s.Path))
	}
	slices.Sort(names)
	want := []string{"empty-report-run.json", "legacy-run.json", "minimal-run.json", "valid.cd34.partial.json"}
	if !slices.Equal(names, want) {
		t.Fatalf("Sessions = %v, want %v", names, want)
	}
}

// During search-off or fallback URL suggestions, the Driver streams progress
// onto each topic's tree row and attributes streamed thinking to the topic's
// name, without flooding the activity tail, unhiding the Research status row,
// or repeating "running" lines in plain log mode.
func TestResearchStreamsURLSuggestionProgressAndThinking(t *testing.T) {
	const topic = "Canal locks"
	thinkingSent := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\",\"reasoning\":\"Checking harbour archive publications.\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-thinkingSent:
		default:
			close(thinkingSent)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"findings\\\":[{\\\"title\\\":\\\"Canal report\\\",\\\"content\\\":\\\"overview\\\",\\\"url\\\":\\\"https://canal.example/report\\\"}]}\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		// Unblock the handler and cancel the research context before closing
		// the server so an early failure cannot stall srv.Close.
		unblock()
		cancel()
		srv.Close()
	}()

	a, err := agent.New(agent.Config{
		OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m",
		Scraper: "none", ModelCallTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	var liveBuf, plainBuf bytes.Buffer
	live := NewRenderer(&liveBuf, Theme{})
	live.plain, live.width, live.rows = false, 120, 24
	plain := NewRenderer(&plainBuf, Theme{})
	plain.plain = true
	sink := &MultiSink{Sinks: []Sink{live, plain}}
	d := NewDriver(a, sink, nil, 1)
	d.now = time.Now
	wireProgress(a, d.emit)

	d.emit(Event{Type: Phase, Phase: "Research", Detail: "Researching sub-topics"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.research(ctx, &Plan{
			Question:   "Canal lock throughput",
			MaxSources: 3,
			SubTopics:  []agent.SubTopic{{ID: "1", Name: topic, Query: "canal lock throughput"}},
		})
	}()

	select {
	case <-thinkingSent:
	case <-done:
		t.Fatalf("research exited before contacting fake provider; timeline: %+v", sink.TimelineSnapshot())
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for streamed thinking; timeline: %+v", sink.TimelineSnapshot())
	}
	liveLine := waitSubAgentLine(live, "1", "suggesting URLs — thinking", 2*time.Second)
	assertLiveResearchState(t, live, liveLine)

	unblock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for research to finish")
	}

	assertResearchStreamEvents(t, sink.TimelineSnapshot(), plainBuf.String(), live, topic)
}

func waitSubAgentLine(r *Renderer, id, substr string, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		n := r.nodes[id]
		var line string
		if n != nil {
			line = n.Line
		}
		r.mu.Unlock()
		if strings.Contains(line, substr) {
			return line
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

func assertLiveResearchState(t *testing.T, r *Renderer, liveLine string) {
	t.Helper()
	if liveLine == "" {
		t.Error("topic row never showed streamed URL-suggestion thinking")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.statusShown() {
		t.Error("global status row must stay hidden during Research")
	}
	for _, act := range r.acts {
		if strings.Contains(act.text, "suggesting URLs") {
			t.Errorf("URL-suggestion progress tick leaked into activity tail: %q", act.text)
		}
	}
}

func assertResearchStreamEvents(t *testing.T, timeline []Event, plainOut string, live *Renderer, topic string) {
	t.Helper()
	assertResearchTimeline(t, timeline, topic)
	if n := strings.Count(plainOut, "[1] Canal locks — running"); n != 1 {
		t.Errorf("plain log printed running %d times, want 1:\n%s", n, plainOut)
	}
	live.mu.Lock()
	live.view = phaseView{phase: "Research"}
	pv := strings.Join(live.viewContent(), "\n")
	live.mu.Unlock()
	if !strings.Contains(pv, topic) || !strings.Contains(pv, "Checking harbour archive publications.") {
		t.Errorf("Research phase view missing topic-labelled reasoning:\n%s", pv)
	}
}

func assertResearchTimeline(t *testing.T, timeline []Event, topic string) {
	t.Helper()
	var sawTick, sawThinking bool
	for _, e := range timeline {
		if e.Type == SubAgent && e.SubID == "1" && strings.HasPrefix(e.Line, "suggesting URLs — ") {
			sawTick = true
			if e.SubState != "" {
				t.Errorf("URL-suggestion progress event set SubState = %q, want empty", e.SubState)
			}
		}
		if e.Type == Thinking && e.Phase == "Research" && e.SubID == "1" && e.Part == topic && strings.Contains(e.Detail, "Checking harbour archive publications.") {
			sawThinking = true
		}
	}
	if !sawTick || !sawThinking {
		t.Errorf("sawTick=%v sawThinking=%v; want both", sawTick, sawThinking)
	}
}

// Two topics in a hand-edited plan can share a name. Routing Research Thinking
// chunks by SubID as well as Part keeps interleaved chunks from each topic in
// its own reasoning block while keeping the topic name as the heading.
func TestInterleavedSameNameTopicsKeepReasoningSeparate(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.plain, r.width, r.rows = false, 120, 24
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Researching sub-topics"})
	r.Emit(Event{Type: Thinking, Phase: "Research", SubID: "1", Part: "Specs", Status: "start", Detail: "First A. "})
	r.Emit(Event{Type: Thinking, Phase: "Research", SubID: "2", Part: "Specs", Status: "start", Detail: "Second A. "})
	r.Emit(Event{Type: Thinking, Phase: "Research", SubID: "1", Part: "Specs", Detail: "First B."})
	r.Emit(Event{Type: Thinking, Phase: "Research", SubID: "2", Part: "Specs", Detail: "Second B."})

	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.phases["Research"]
	if l == nil || len(l.thoughts) != 2 {
		t.Fatalf("thoughts = %+v, want 2 separate blocks", l)
	}
	if got := l.thoughts[0].text.String(); got != "First A. First B." {
		t.Errorf("topic 1 reasoning = %q, want %q", got, "First A. First B.")
	}
	if got := l.thoughts[1].text.String(); got != "Second A. Second B." {
		t.Errorf("topic 2 reasoning = %q, want %q", got, "Second A. Second B.")
	}
	if l.thoughts[0].part != "Specs" || l.thoughts[1].part != "Specs" {
		t.Errorf("headings = %q, %q; want both %q", l.thoughts[0].part, l.thoughts[1].part, "Specs")
	}
}

// recordingTermsAssistant captures every ResearchDetail call's query and terms
// while delegating the rest to fakeAssistant.
type recordingTermsAssistant struct {
	*fakeAssistant
	queries []string
	terms   [][]string
}

func (r *recordingTermsAssistant) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	r.queries = append(r.queries, query)
	r.terms = append(r.terms, slices.Clone(terms))
	return r.fakeAssistant.ResearchDetail(ctx, query, terms)
}

// InstantPlan used to leave SubTopic.Terms nil so rankByRelevance always
// abstained and passed noisy engine results straight to scraping. Instant mode
// must derive distinctive terms from the question, pass them to search, and
// keep instant runs to a single search query.
func TestInstantModePopulatesRelevanceTermsForSearch(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	plan := InstantPlan(q, depthMode(ModeInstant), 2)
	if len(plan.SubTopics) != 1 || len(plan.SubTopics[0].Terms) < 2 {
		t.Fatalf("InstantPlan terms = %+v, want >= 2 distinctive terms", plan.SubTopics)
	}
	fa := &recordingTermsAssistant{fakeAssistant: &fakeAssistant{
		answer: "The Borealis glider carries 900 kg.",
		findings: map[string][]agent.Finding{q: {{
			Query: q, Title: "Borealis specs", URL: "https://aero.example/borealis",
			Content: "The Borealis cargo glider has a payload capacity of 900 kg.", Status: "ok",
		}}},
	}}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	if _, err := d.Run(context.Background(), plan.Instantly()); err != nil {
		t.Fatalf("instant run failed: %v", err)
	}
	if len(fa.queries) != 1 || fa.queries[0] != q {
		t.Errorf("instant searches = %q, want single query %q", fa.queries, q)
	}
	if len(fa.terms) != 1 || !slices.Contains(fa.terms[0], "Borealis") || !slices.Contains(fa.terms[0], "payload") {
		t.Errorf("search terms = %q, want Borealis and payload", fa.terms)
	}
}

// Instant mode used to spend a full Answer call summarizing fetched pages that
// had zero lexical overlap with the question. Zero-overlap pages must be
// dropped, and when none remain the run must fail cleanly without calling Answer.
func TestInstantModeDropsZeroOverlapPagesAndSkipsAnswerCall(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"

	t.Run("all pages off-topic fails without answer call", func(t *testing.T) {
		fa := &fakeAssistant{
			answer: "should never run",
			findings: map[string][]agent.Finding{q: {
				{Query: q, Title: "Nursery prices", URL: "https://nursery.example/bulbs",
					Content: "What is the best time of the year to plant tulips and spring flowers?", Status: "ok"},
				{Query: q, Title: "Bus schedule", URL: "https://transit.example/bus",
					Content: "How the downtown shuttle runs on weekdays and holidays.", Status: "ok"},
			}},
			signals: map[string][]agent.SourceSignal{q: {
				{URL: "https://nursery.example/bulbs", Domain: "nursery.example", Status: "ok"},
				{URL: "https://transit.example/bus", Domain: "transit.example", Status: "ok"},
			}},
		}
		sink := &MultiSink{}
		d := NewDriver(fa, sink, nil, 1)
		_, err := d.Run(context.Background(), InstantPlan(q, depthMode(ModeInstant), 2).Instantly())
		if err == nil || !strings.Contains(err.Error(), "no relevant evidence") {
			t.Fatalf("err = %v, want no relevant evidence error", err)
		}
		if fa.answered != "" {
			t.Errorf("Agent.Answer was called on zero-overlap pages:\n%s", fa.answered)
		}
		assertAllOffTopicInstantAudit(t, sink.TimelineSnapshot())
	})

	t.Run("mixed pages keeps only overlapping source", func(t *testing.T) {
		fa := &fakeAssistant{
			answer: "The Borealis glider carries 900 kg.",
			findings: map[string][]agent.Finding{q: {
				{Query: q, Title: "Nursery prices", URL: "https://nursery.example/bulbs",
					Content: "Seasonal flower bulbs delivered weekly.", Status: "ok"},
				{Query: q, Title: "Borealis specs", URL: "https://aero.example/borealis",
					Content: "The Borealis cargo glider carries a 900 kg payload.", Status: "ok"},
			}},
			signals: map[string][]agent.SourceSignal{q: {
				{URL: "https://nursery.example/bulbs", Domain: "nursery.example", Status: "ok"},
				{URL: "https://aero.example/borealis", Domain: "aero.example", Status: "ok"},
			}},
		}
		sink := &MultiSink{}
		d := NewDriver(fa, sink, nil, 1)
		res, err := d.Run(context.Background(), InstantPlan(q, depthMode(ModeInstant), 2).Instantly())
		if err != nil {
			t.Fatalf("instant run failed: %v", err)
		}
		if len(res.Findings) != 1 || res.Findings[0].URL != "https://aero.example/borealis" {
			t.Errorf("kept findings = %+v, want only borealis page", res.Findings)
		}
		if strings.Contains(fa.answered, "flower bulbs") {
			t.Errorf("off-topic page leaked into answer prompt:\n%s", fa.answered)
		}
		if !strings.Contains(res.Summary.Report, "written from 1 source") {
			t.Errorf("instant note should count only the 1 kept source:\n%s", res.Summary.Report)
		}
		assertMixedInstantAudit(t, sink.TimelineSnapshot())
	})
}

func assertAllOffTopicInstantAudit(t *testing.T, evs []Event) {
	t.Helper()
	if !slices.ContainsFunc(evs, func(e Event) bool {
		return e.Type == Info && strings.Contains(e.Detail, "dropped 2 pages with no overlap")
	}) {
		t.Errorf("missing drop info event in %+v", evs)
	}
	for _, e := range evs {
		if e.Type == Citation {
			t.Errorf("off-topic instant run emitted Citation: %+v", e)
		}
	}
}

func assertMixedInstantAudit(t *testing.T, evs []Event) {
	t.Helper()
	const rejected = "https://nursery.example/bulbs"
	const kept = "https://aero.example/borealis"
	if !slices.ContainsFunc(evs, func(e Event) bool { return e.Type == Read && e.URL == rejected }) {
		t.Errorf("audit trail missing Read event for rejected page %s", rejected)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { return e.Type == Verify && e.URL == rejected && e.Status == "offtopic" }) {
		t.Errorf("audit trail missing offtopic Verify event for rejected page %s", rejected)
	}
	if slices.ContainsFunc(evs, func(e Event) bool { return e.Type == Citation && (e.URL == rejected || e.SourceURL == rejected) }) {
		t.Errorf("rejected page %s emitted as Citation", rejected)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { return e.Type == Citation && e.URL == kept }) {
		t.Errorf("missing Citation event for kept page %s", kept)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { return e.Type == Report && e.Sources == 1 }) {
		t.Errorf("missing Report event with Sources=1")
	}
}

// Driver.answer used to reuse plannedEvidencePrompt + reportShape, leaking
// [1.1] passage tags, empty research-plan requirements, and Summarize's
// 300-word brief target into instant mode. It must send plain findings and
// defensively strip any stray [N.M] tags outside code blocks and links.
func TestInstantModeUsesDedicatedAnswerPromptAndStripsPassageTags(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	fa := &fakeAssistant{
		answer: "The Borealis glider carries 900 kg [1.1]. See [1.1](https://aero.example/borealis) and `[1.1]`.\n\n```txt\n[1.1] verbatim\n```",
		findings: map[string][]agent.Finding{q: {{
			Query: q, Title: "Borealis specs", URL: "https://aero.example/borealis",
			Content: "The Borealis cargo glider carries a 900 kg payload.\n\nIts wingspan is 18 meters.", Status: "ok",
		}}},
	}
	d := NewDriver(fa, &MultiSink{}, nil, 1)
	res, err := d.Run(context.Background(), InstantPlan(q, depthMode(ModeInstant), 2).Instantly())
	if err != nil {
		t.Fatalf("instant run failed: %v", err)
	}
	for _, unwanted := range []string{
		"[1.1]",
		"[source.block]",
		"Answer requirements from the research plan",
		"About 300 words",
		"not counting the answer section",
	} {
		if strings.Contains(fa.answered, unwanted) {
			t.Errorf("answer prompt must not contain %q:\n%s", unwanted, fa.answered)
		}
	}
	if !strings.Contains(fa.answered, "900 kg payload") || !strings.Contains(fa.answered, "No tables") {
		t.Errorf("answer prompt missing finding content or concise prose guidance:\n%s", fa.answered)
	}
	report := res.Summary.Report
	if strings.Contains(report, "900 kg [1.1]") {
		t.Errorf("stray passage tag leaked into instant report:\n%s", report)
	}
	if !strings.Contains(report, "900 kg.") ||
		!strings.Contains(report, "[1.1](https://aero.example/borealis)") ||
		!strings.Contains(report, "`[1.1]`") ||
		!strings.Contains(report, "[1.1] verbatim") {
		t.Errorf("tag cleanup damaged prose, link or code:\n%s", report)
	}
}

// Driver.Run used to call followUp before branching on plan.Instant, emitting
// "follow-up round off: analysing what the plan found" on every instant run.
func TestInstantModeSkipsMisleadingFollowUpEvent(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	fa := &fakeAssistant{
		answer: "The Borealis glider carries 900 kg.",
		findings: map[string][]agent.Finding{q: {{
			Query: q, Title: "Borealis specs", URL: "https://aero.example/borealis",
			Content: "The Borealis cargo glider carries a 900 kg payload.", Status: "ok",
		}}},
	}
	instantSink := &MultiSink{}
	d := NewDriver(fa, instantSink, nil, 1)
	if _, err := d.Run(context.Background(), InstantPlan(q, depthMode(ModeInstant), 2).Instantly()); err != nil {
		t.Fatalf("instant run failed: %v", err)
	}
	for _, e := range instantSink.TimelineSnapshot() {
		if strings.Contains(e.Detail, "follow-up round off") || strings.Contains(e.Detail, "analysing what the plan found") {
			t.Errorf("instant run emitted misleading follow-up event: %+v", e)
		}
	}

	// Checked runs with --no-follow-ups still emit the notice.
	checkedSink := &MultiSink{}
	p := PlanFor("q", depthMode("quick"), []SubTopic{{ID: "1", Name: "Topic", Query: "q"}}, 2)
	p.NoFollowUps = true
	d2 := NewDriver(&fakeAssistant{summary: "report"}, checkedSink, nil, 1)
	if _, err := d2.Run(context.Background(), p); err != nil {
		t.Fatalf("checked run failed: %v", err)
	}
	if !slices.ContainsFunc(checkedSink.TimelineSnapshot(), func(e Event) bool {
		return e.Type == Info && strings.Contains(e.Detail, "follow-up round off")
	}) {
		t.Errorf("checked run with NoFollowUps lost its follow-up-off event")
	}
}

// execAnswerAssistant mimics agent.impl.Answer by deriving Executive from
// Report via agent.ExtractExecutive.
type execAnswerAssistant struct {
	*fakeAssistant
}

func (e *execAnswerAssistant) Answer(ctx context.Context, prompt string) (*agent.Summary, error) {
	sum, err := e.fakeAssistant.Answer(ctx, prompt)
	if err != nil {
		return nil, err
	}
	sum.Executive = agent.ExtractExecutive(sum.Report)
	return sum, nil
}

// Cleaning Executive separately from Report lost link definitions placed later
// in the report, stripping the citation label in Executive and causing
// MarkdownReport to prepend a duplicate opening paragraph.
func TestInstantAnswerExportPreservesReferenceLinkInExecutiveAndReport(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	raw := "See [spec][1.1] for the payload figure [2.1].\n\nDetails follow in prose.\n\n[1.1]: https://aero.example/spec"
	fa := &execAnswerAssistant{fakeAssistant: &fakeAssistant{
		answer: raw,
		findings: map[string][]agent.Finding{q: {{
			Query: q, Title: "Borealis specs", URL: "https://aero.example/spec",
			Content: "The Borealis cargo glider carries a 900 kg payload.", Status: "ok",
		}}},
	}}
	res, err := Run(context.Background(), Options{
		Question: q, Assistant: fa, DepthMode: ModeInstant, SubTopics: 1,
		OutDir: t.TempDir(), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, JSONL: true,
	})
	if err != nil {
		t.Fatalf("instant run failed: %v", err)
	}
	wantOpening := "See [spec][1.1] for the payload figure."
	if res.Report.Summary.Executive != wantOpening {
		t.Errorf("Summary.Executive = %q, want %q", res.Report.Summary.Executive, wantOpening)
	}
	rawJSON, err := os.ReadFile(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta Meta
	if err := json.Unmarshal(rawJSON, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.ExecutiveSummary != wantOpening {
		t.Errorf("JSON Meta.ExecutiveSummary = %q, want %q", meta.ExecutiveSummary, wantOpening)
	}
	md := MarkdownReport(res.Report)
	if !strings.Contains(md, "[1.1]: https://aero.example/spec") {
		t.Errorf("Markdown export lost reference definition:\n%s", md)
	}
	if n := strings.Count(md, wantOpening); n != 1 {
		t.Errorf("Markdown export contains opening %d times, want 1:\n%s", n, md)
	}

	// Independent Executive excerpts also resolve definitions from Report.
	ind := &agent.Summary{
		Report:    "## Heading\n\nSee [spec][1.1] for details.\n\n[1.1]: https://aero.example/spec",
		Executive: "Custom summary citing [spec][1.1] and [2.2].",
	}
	cleanAnswerSummary(ind)
	if ind.Executive != "Custom summary citing [spec][1.1] and." {
		t.Errorf("independent Executive = %q, want reference link kept and stray tag stripped", ind.Executive)
	}
}

// InstantPlan used to derive relevance terms from the 100-column search query,
// dropping subjects appearing later in a long question so both search and
// post-fetch overlap rejected pages that named the exact subject.
func TestInstantPlanLongQuestionKeepsSubjectPastQueryCap(t *testing.T) {
	q := "I am comparing equipment options for a small municipal maintenance team and need to understand the trade-offs. What is the Borealis glider's payload capacity?"
	plan := InstantPlan(q, depthMode(ModeInstant), 2)
	if len(plan.SubTopics[0].Query) > maxQueryLen {
		t.Fatalf("query length = %d, want <= %d", len(plan.SubTopics[0].Query), maxQueryLen)
	}
	if strings.Contains(plan.SubTopics[0].Query, "Borealis") {
		t.Fatalf("test question must place subject past maxQueryLen: query=%q", plan.SubTopics[0].Query)
	}
	if !slices.Contains(plan.SubTopics[0].Terms, "Borealis") {
		t.Fatalf("InstantPlan terms = %q, want Borealis from full question", plan.SubTopics[0].Terms)
	}
	clipped := plan.SubTopics[0].Query
	fa := &fakeAssistant{
		answer: "The Borealis carries 900 kg.",
		findings: map[string][]agent.Finding{clipped: {{
			Query: clipped, Title: "Borealis", URL: "https://aero.example/borealis",
			Content: "The Borealis carries 900 kg.", Status: "ok",
		}}},
		signals: map[string][]agent.SourceSignal{clipped: {{
			URL: "https://aero.example/borealis", Domain: "aero.example", Status: "ok",
		}}},
	}
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(context.Background(), plan.Instantly())
	if err != nil {
		t.Fatalf("long instant question rejected page naming subject past query cap: %v", err)
	}
	if len(res.Findings) != 1 || res.Findings[0].URL != "https://aero.example/borealis" {
		t.Errorf("kept findings = %+v, want borealis page", res.Findings)
	}
}

// A local model asked an English question wrote its follow-up searches in
// Chinese: the rows were labelled in a script the reader could not read, and
// the searches went out in it. A follow-up named and searched in another
// script is dropped; a foreign name alone is replaced by the query; a query
// in a source's own script is kept when its name is in the question's.
func TestFollowUpsInAnotherScriptDropped(t *testing.T) {
	const question = "When will widgetdb drop support for 32-bit hosts?"
	subs, _, dropped := followUpTopics(question, []agent.FollowUpQuery{
		{Name: "支持结束时间", Query: "widgetdb 32位 主机 支持 结束"},
		{Name: "供应商路线图", Query: "widgetdb 32-bit end of support"},
		{Name: "Vendor's notice", Query: "widgetdb 32ビット サポート終了"},
	}, nil, true, judgeLive)
	if dropped != 1 || len(subs) != 2 {
		t.Fatalf("subs = %+v, dropped %d; want the Chinese follow-up dropped and two kept", subs, dropped)
	}
	if subs[0].Name != "widgetdb 32-bit end of support" {
		t.Errorf("name = %q, want the query in place of the Chinese name", subs[0].Name)
	}
	if subs[1].Name != "Vendor's notice" || subs[1].Query != "widgetdb 32ビット サポート終了" {
		t.Errorf("second = %+v, want the English-named Japanese query kept", subs[1])
	}
}

// The guard judges the question's script, not English: a Chinese question's
// Chinese follow-ups stay, and a question of symbols alone judges nothing.
func TestFollowUpsInTheQuestionsScriptKept(t *testing.T) {
	qs := []agent.FollowUpQuery{{Name: "官方路线图", Query: "widgetdb 32位 支持 结束"}}
	const zh = "widgetdb 何时停止支持32位主机？"
	if subs, _, dropped := followUpTopics(zh, qs, nil, true, judgeLive); dropped != 0 || len(subs) != 1 {
		t.Errorf("Chinese question: subs = %+v, dropped %d", subs, dropped)
	}
	if subs, _, dropped := followUpTopics("2048?", qs, nil, true, judgeLive); dropped != 0 || len(subs) != 1 {
		t.Errorf("symbols-only question: subs = %+v, dropped %d", subs, dropped)
	}
}

// A linked read keeps its page when what to look for on it is in the
// question's script, and is dropped when neither that nor its name is.
func TestFollowUpReadsInAnotherScript(t *testing.T) {
	offered := []candidateLink{{PageLink: tools.PageLink{URL: limitsURL}}, {PageLink: tools.PageLink{URL: outsideURL}}}
	subs, reads, dropped := followUpTopics("widgetdb row size limits", []agent.FollowUpQuery{
		{Name: "行大小限制", URL: limitsURL, About: "the maximum row size"},
		{Name: "附录", URL: outsideURL, About: "最大行大小"},
	}, offered, true, judgeLive)
	if dropped != 1 || len(subs) != 1 || reads["f1"] != limitsURL || subs[0].Name != "the maximum row size" {
		t.Errorf("subs = %+v, reads = %v, dropped %d", subs, reads, dropped)
	}
}

// A URL that was not offered is not read: the follow-up runs as its search,
// and is judged as one. Judged as a read, an unnamed one with a Chinese query
// on an English question passed and searched in Chinese.
func TestFollowUpWithUnofferedURLJudgedAsSearch(t *testing.T) {
	const question = "widgetdb row size limits"
	subs, reads, dropped := followUpTopics(question, []agent.FollowUpQuery{
		{URL: outsideURL, Query: "widgetdb 最大 行 大小 限制"},
	}, nil, true, judgeLive)
	if dropped != 1 || len(subs) != 0 || len(reads) != 0 {
		t.Errorf("subs = %+v, reads = %v, dropped %d; want the Chinese search dropped", subs, reads, dropped)
	}
}

// A replay serves the follow-ups its run recorded, and the analysis must see
// the evidence they found, as it sees recorded linked reads: the script guard
// dropped a recorded Chinese read, and its page with it.
func TestReplayKeepsRecordedFollowUpsInAnotherScript(t *testing.T) {
	l, plan := hubRun([]agent.FollowUpQuery{{Name: "行大小限制", URL: limitsURL, About: "每行最大字节"}})
	r := &replayLinkReader{linkReader: l, recorded: []string{limitsURL}}
	if _, err := NewDriver(r, &MultiSink{}, nil, 1).Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.asked, []string{limitsURL}) {
		t.Errorf("read %q, want the recorded read %q", l.asked, limitsURL)
	}
	l, plan = hubRun([]agent.FollowUpQuery{{Name: "行大小限制", URL: limitsURL, About: "每行最大字节"}})
	if _, err := NewDriver(l, &MultiSink{}, nil, 1).Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(l.asked) != 0 {
		t.Errorf("a live run read %q, want the Chinese read dropped", l.asked)
	}
}

// Only words in the question's script vouch for a query in another: a name
// of digits alone let a Chinese search through on an English question.
func TestFollowUpNamedByNumberDoesNotExcuseForeignQuery(t *testing.T) {
	const question = "widgetdb row size limits"
	subs, _, dropped := followUpTopics(question, []agent.FollowUpQuery{
		{Name: "2025", Query: "widgetdb 2025 最大 行 大小"},
		{Name: "2025", Query: "widgetdb 2025 row size"},
	}, nil, true, judgeLive)
	if dropped != 1 || len(subs) != 1 || subs[0].Query != "widgetdb 2025 row size" {
		t.Errorf("subs = %+v, dropped %d; want the Chinese search dropped, the English one kept", subs, dropped)
	}
}

// A replay's follow-ups were recorded: renamed out of another script like
// live ones, so a replay never shows a label the live run threw away, but
// never dropped, so the analysis sees the recorded evidence.
func TestRecordedFollowUpsRenamedNotDropped(t *testing.T) {
	const question = "widgetdb row size limits"
	subs, _, dropped := followUpTopics(question, []agent.FollowUpQuery{
		{Name: "行大小限制", Query: "widgetdb row limit"},
		{Name: "页面大小", Query: "widgetdb 页面 大小"},
	}, nil, true, judgeRename)
	if dropped != 0 || len(subs) != 2 || subs[0].Name != "widgetdb row limit" {
		t.Errorf("subs = %+v, dropped %d; want both kept, the first named by its query", subs, dropped)
	}
}

// A read whose name has no letters keeps it when the guard blanks what to look
// for: the name rule for searches (only the question's script vouches for a
// foreign query) dropped a read labelled with a year.
func TestFollowUpReadLabelledByYearKept(t *testing.T) {
	offered := []candidateLink{{PageLink: tools.PageLink{URL: limitsURL}}}
	subs, reads, dropped := followUpTopics("How did widgetdb row limits change in 2025?", []agent.FollowUpQuery{
		{Name: "2025", URL: limitsURL, About: "行大小限制"},
	}, offered, true, judgeLive)
	if dropped != 0 || len(subs) != 1 || subs[0].Name != "2025" || reads["f1"] != limitsURL {
		t.Errorf("subs = %+v, reads = %v, dropped %d; want the read kept as 2025", subs, reads, dropped)
	}
}

// With search down a search follow-up cannot run: counted as dropped for its
// script, the activity log blamed the language for a search never eligible.
func TestFollowUpThatCannotSearchIsNotCountedDropped(t *testing.T) {
	subs, _, dropped := followUpTopics("widgetdb row size limits", []agent.FollowUpQuery{
		{Name: "行大小限制", Query: "widgetdb 最大 行 大小"},
	}, nil, false, judgeLive)
	if dropped != 0 || len(subs) != 0 {
		t.Errorf("subs = %+v, dropped %d; want nothing run and nothing counted", subs, dropped)
	}
}

// On a choice, the analyzer wrote each recommendation again as a conclusion
// on the same claims, and the answer stated every criterion twice.
func TestAnswerLeavesOutConclusionsARecommendationCovers(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Status: statusSupported}, {ID: "c2", Status: statusSupported}, {ID: "c3", Status: statusSupported}, {ID: "c4", Status: statusSupported}},
		Recommendations: []agent.Recommendation{
			{Choose: "Clay pots", When: "the balcony is shaded", Claims: []string{"c1", "c2"}},
			{Choose: "Fabric pots", When: "weight matters", Claims: []string{"c3"}},
		},
		Conclusions: []agent.Recommendation{
			{Statement: "Shaded balconies suit clay pots.", Claims: []string{"c2"}},
			{Statement: "Fabric pots weigh less than clay ones.", Claims: []string{"c1", "c3"}},
			{Statement: "Either pot needs a drainage hole.", Claims: []string{"c3", "c4"}},
		},
	}
	const repeated, across, extra = "Shaded balconies suit", "weigh less than clay", "needs a drainage hole"
	got := withAnswer(&agent.Summary{Report: "## Why\n\nx"}, a)
	for _, text := range []string{got.Report, got.Executive} {
		if strings.Contains(text, repeated) {
			t.Errorf("the answer repeats a recommendation as a conclusion:\n%s", text)
		}
		for _, want := range []string{"**Clay pots**", "**Fabric pots**", across, extra} {
			if !strings.Contains(text, want) {
				t.Errorf("the answer lost %q, which no single recommendation covers:\n%s", want, text)
			}
		}
	}
	if len(a.Conclusions) != 3 || a.Conclusions[0].Blocked != "" || len(approvedUnits(a)) != 5 {
		t.Errorf("the conclusion left out did not stay approved in the analysis: %+v", a.Conclusions)
	}
	var sb strings.Builder
	writeDecided(&sb, a)
	if p := unmarked.Replace(sb.String()); !strings.Contains(p, "Approved, but not printed there, since a recommendation rests on the same claims: conclude: "+repeated) {
		t.Errorf("the summarizer is told the answer states a conclusion it leaves out:\n%s", p)
	}

	// A blocked recommendation is not in the answer, so it covers nothing.
	a.Recommendations[0].Blocked = "it does not follow from its claims: r"
	if got := renderAnswer(a); !strings.Contains(got, repeated) {
		t.Errorf("a blocked recommendation hid an approved conclusion:\n%s", got)
	}
}

// A condition the repair pass wrote without a period, printed below others
// that had theirs, read as cut off mid-sentence.
func TestAnswerStatementsEndAsSentences(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Status: statusSupported}, {ID: "c2", Status: statusSupported}},
		Recommendations: []agent.Recommendation{
			{Choose: "Clay pots", When: "the balcony is shaded.", Claims: []string{"c1"}},
			{Choose: "Fabric pots", When: "weight matters (c1)", Claims: []string{"c1"}},
			{Choose: "Glazed pots", Claims: []string{"c1"}},
		},
		Conclusions: []agent.Recommendation{{Statement: "Either pot needs a drainage hole", Claims: []string{"c2"}}},
	}
	want := "## Answer\n\n- **Clay pots**: the balcony is shaded.\n- **Fabric pots**: weight matters.\n" +
		"- **Glazed pots**\n- Either pot needs a drainage hole.\n"
	if got := renderAnswer(a); got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
}

// repeatedConclusion has k1 approved on c1 and c2, and a broader k2 blocked
// because c3 failed: narrowed to what passed, k2 says what k1 does.
func repeatedConclusion() *agent.Analysis {
	return &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Text: "Wool dries slowly.", Status: statusSupported},
			{ID: "c2", Text: "Wool stays warm when wet.", Status: statusSupported}, {ID: "c3", Text: "Wool never smells.", Status: statusPartial}},
		Conclusions: []agent.Recommendation{
			{Statement: "Wool dries slowly but stays warm when wet.", Claims: []string{"c1", "c2"}},
			{Statement: "Wool dries slowly, stays warm when wet and never smells.", Claims: []string{"c1", "c2", "c3"}, Blocked: "c3 partial"},
		},
	}
}

// The repair pass was not told what was already approved, so it narrowed a
// blocked conclusion into one the answer had.
func TestRepairPromptListsWhatIsApproved(t *testing.T) {
	a := repeatedConclusion()
	a.Recommendations = []agent.Recommendation{{Choose: "Wool", When: "it is cold", Claims: []string{"c2"}}}
	p := unmarked.Replace(repairPrompt("What should I wear?", a))
	for _, want := range []string{"Already approved", "Do not restate or duplicate",
		"  - r1: choose Wool when it is cold [c2]\n",
		"  - k1: conclude: Wool dries slowly but stays warm when wet. [c1, c2]\n"} {
		if !strings.Contains(p, want) {
			t.Errorf("the repair prompt lacks %q:\n%s", want, p)
		}
	}
	a.Recommendations, a.Conclusions = nil, a.Conclusions[1:]
	if p := repairPrompt("What should I wear?", a); strings.Contains(p, "Already approved") {
		t.Errorf("with nothing approved the prompt has an empty section:\n%s", p)
	}
}

// Revisions that followed from the evidence were blocked for rounding a
// claim's figure, or for keeping a specification without citing the
// supported claim that states it.
func TestRepairPromptForbidsRoundingAndUncitedDetails(t *testing.T) {
	p := repairPrompt("What should I wear?", repeatedConclusion())
	for _, want := range []string{
		"Copy each number exactly as its cited claim writes it and never round it",
		"For every figure, specification or scope a revision keeps, cite the claim above that states it",
		"drop the detail when none does",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the repair prompt lacks %q:\n%s", want, p)
		}
	}
}

// The prompts ask for exact figures because the program has no tolerance for
// rounding: a rounded figure, or one only an uncited claim states, is blocked.
func TestRoundedAndUncitedFiguresStayBlocked(t *testing.T) {
	claims := map[string]agent.Claim{
		"c1": {ID: "c1", Text: "The small kiln holds 12 litres."},
		"c2": {ID: "c2", Text: "The small kiln fires a load in 41.7 minutes."},
	}
	for _, tc := range []struct {
		name, statement string
		cites           []string
		want            string
	}{
		{"exact", "The small kiln fires a load in 41.7 minutes.", []string{"c2"}, ""},
		{"rounded", "The small kiln fires a load in about 42 minutes.", []string{"c2"}, "it states 42, which none of its claims states"},
		{"uncited", "The 12-litre kiln fires a load in 41.7 minutes.", []string{"c2"}, "it states 12, which none of its claims states"},
		{"cited", "The 12-litre kiln fires a load in 41.7 minutes.", []string{"c1", "c2"}, ""},
	} {
		r := &agent.Recommendation{Statement: tc.statement, Claims: tc.cites}
		got := strings.Join(unstatedNonQuestionFigures(r, &agent.Analysis{}, claims, "Which kiln is faster?"), "; ")
		if got != tc.want {
			t.Errorf("%s: blocked for %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A conclusion saying the kiln runs "24/7", or giving as 9 the settings its
// claim writes as "nine", was blocked as stating figures no claim states. A
// "-1" flag against a claim's "level 1" stays blocked: the sign is data.
func TestIdiomsAndNumberWordsPassTheFigureGate(t *testing.T) {
	claims := map[string]agent.Claim{
		"c1": {ID: "c1", Text: "The small kiln has nine firing settings and can run all day."},
		"c2": {ID: "c2", Text: "Kiln firmware 2.3.4 at level 1 fires fastest."},
	}
	for _, tc := range []struct{ name, statement, want string }{
		{"idiom", "The small kiln can run 24/7.", ""},
		{"number word", "The small kiln has 9 firing settings.", ""},
		{"signed flag", "Use kiln firmware 2.3.4 -1 for the fastest firing.", "it states -1, which none of its claims states"},
	} {
		r := &agent.Recommendation{Statement: tc.statement, Claims: []string{"c1", "c2"}}
		got := strings.Join(unstatedNonQuestionFigures(r, &agent.Analysis{}, claims, "Which kiln is faster?"), "; ")
		if got != tc.want {
			t.Errorf("%s: blocked for %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A blocked conclusion narrowed into an approved one was printed beside it.
func TestARevisionRepeatingAnApprovedConclusionIsBlocked(t *testing.T) {
	a := repeatedConclusion()
	added := acceptRevisions(a, &agent.Analysis{Conclusions: []agent.Recommendation{
		{Revises: "k2", Statement: "Wool stays warm when wet (c2)", Claims: []string{"c2"}}}})
	if !slices.Equal(added, []string{"k3"}) || a.Conclusions[2].Blocked != "duplicate of approved k1" {
		t.Fatalf("added %v, conclusions %+v, want k3 kept as a duplicate of k1", added, a.Conclusions)
	}
	if got := prefilterRevisions(a, added); len(got) != 0 {
		t.Errorf("the duplicate is sent to the fact-check: %v", got)
	}
	if a.Conclusions[1].Blocked != "c3 partial" {
		t.Errorf("the original changed: %+v", a.Conclusions[1])
	}
	if got, want := renderAnswer(a), "## Answer\n\n- Wool dries slowly but stays warm when wet.\n"; got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
}

// A duplicate takes no place from a revision that says something else, which
// is still accepted, judged and printed.
func TestADistinctRevisionIsStillAcceptedAfterADuplicate(t *testing.T) {
	a := repeatedConclusion()
	a.Claims = append(a.Claims, agent.Claim{ID: "c4", Text: "Wool resists odor for days.", Status: statusSupported})
	added := acceptRevisions(a, &agent.Analysis{Conclusions: []agent.Recommendation{
		{Revises: "k2", Statement: "Wool dries slowly but stays warm when wet.", Claims: []string{"c1", "c2"}},
		{Revises: "k2", Statement: "Wool dries slowly.", Claims: []string{"c1"}},
		{Revises: "k2", Statement: "Wool resists odor for days.", Claims: []string{"c4"}},
	}})
	toCheck := prefilterRevisions(a, added)
	if !slices.Equal(added, []string{"k3", "k4"}) || !slices.Equal(toCheck, []string{"k4"}) {
		t.Fatalf("added %v, to check %v, want one duplicate recorded and k4 checked", added, toCheck)
	}
	judgeRevisions(a, toCheck, nil, &agent.FactCheckResult{Inferences: follows("k4")})
	if got := renderAnswer(a); !strings.Contains(got, "- Wool resists odor for days.\n") || strings.Count(got, "- ") != 2 {
		t.Errorf("answer lacks the distinct revision or repeats one:\n%s", got)
	}
}

func TestRepeatsOnlyWithNothingNew(t *testing.T) {
	conclude := func(s string, claims ...string) agent.Recommendation {
		return agent.Recommendation{Statement: s, Claims: claims}
	}
	choose := func(c, w string, claims ...string) agent.Recommendation {
		return agent.Recommendation{Choose: c, When: w, Claims: claims}
	}
	for name, tc := range map[string]struct {
		r, other agent.Recommendation
		want     bool
	}{
		"same text, other claims": {conclude("**Wool** is warm", "c9"), conclude("Wool is warm.", "c1"), true},
		"fewer words and claims":  {conclude("Wool is warm.", "c1"), conclude("Wool is warm, and dries slowly.", "c1", "c2"), true},
		"fewer words, new claim":  {conclude("Wool is warm.", "c3"), conclude("Wool is warm, and dries slowly.", "c1", "c2"), false},
		"one other word":          {conclude("The Beta plan includes backups.", "c1"), conclude("The Alpha plan includes backups.", "c1"), false},
		"another figure":          {conclude("It holds 1.5 litres.", "c1"), conclude("It holds 5.1 litres.", "c1"), false},
		"a sign that matters":     {conclude("C++ is fast.", "c1"), conclude("C is fast.", "c1"), false},
		"same option":             {choose("Wool", "it is cold", "c1"), choose("wool", "it is cold or wet", "c1"), true},
		"another option":          {choose("Linen", "it is hot", "c1"), choose("Cotton", "it is hot", "c1"), false},
	} {
		if got := repeats(tc.r, tc.other); got != tc.want {
			t.Errorf("%s: repeats = %v, want %v", name, got, tc.want)
		}
	}
}

// Two revisions of two blocked units can come out the same. Which stands is
// known once they are judged: a blocked one hides no other.
func TestRevisionsRepeatingEachOtherPrintOnce(t *testing.T) {
	revise := func(judged ...string) *agent.Analysis {
		a := &agent.Analysis{
			Claims: []agent.Claim{{ID: "c1", Text: "Wool is warm.", Status: statusSupported}},
			Conclusions: []agent.Recommendation{{Statement: "x", Blocked: "b"}, {Statement: "y", Blocked: "b"},
				{Statement: "z", Blocked: "b"}},
		}
		added := acceptRevisions(a, &agent.Analysis{Conclusions: []agent.Recommendation{
			{Revises: "k1", Statement: "Wool is warm.", Claims: []string{"c1"}},
			{Revises: "k2", Statement: "Wool is warm", Claims: []string{"c1"}},
			{Revises: "k3", Statement: "Wool is warm.", Claims: []string{"c1"}},
		}})
		judgeRevisions(a, added, nil, &agent.FactCheckResult{Inferences: follows(judged...)})
		return a
	}
	a := revise("k4", "k5", "k6")
	if got, want := renderAnswer(a), "## Answer\n\n- Wool is warm.\n"; got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
	for _, r := range a.Conclusions[4:] {
		if r.Blocked != "duplicate of approved k4" {
			t.Errorf("blocked = %q, want it to name the one that stands", r.Blocked)
		}
	}
	if a := revise("k5"); a.Conclusions[4].Blocked != "" {
		t.Errorf("a revision repeating one the check blocked is blocked too: %q", a.Conclusions[4].Blocked)
	}
}

// An option approved on one condition and blocked on another was recommended
// and, below, named as not confirmed.
func TestAnApprovedOptionIsNotNamedAsNotConfirmed(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Status: statusSupported}, {ID: "c2", Status: statusPartial}},
		Recommendations: []agent.Recommendation{
			{Choose: "Wool", When: "it is cold", Claims: []string{"c1"}},
			{Choose: "wool", When: "it is hot", Claims: []string{"c2"}, Blocked: "c2 partial"},
			{Choose: "Linen", When: "it is hot", Claims: []string{"c2"}, Blocked: "c2 partial"},
		},
	}
	if got := renderAnswer(a); !strings.Contains(got, "- Linen\n") || strings.Contains(got, "- wool\n") {
		t.Errorf("want only Linen named as not confirmed:\n%s", got)
	}
	a.Recommendations = a.Recommendations[:2]
	if got := renderAnswer(a); strings.Contains(got, "- wool\n") || !strings.Contains(got, englishLabels["limits_notice"]) {
		t.Errorf("with no option left to name, want the limits line:\n%s", got)
	}
}

// blockedAnswer is an analysis whose claims passed and whose every statement
// was blocked.
func blockedAnswer(claims ...agent.Claim) *agent.Analysis {
	for i := range claims {
		claims[i].ID, claims[i].Status = fmt.Sprintf("c%d", i+1), statusSupported
	}
	return &agent.Analysis{Claims: claims, Recommendations: []agent.Recommendation{
		{Choose: "Wool", When: "you want the best fabric", Claims: []string{"c1"}, Blocked: "it does not follow"},
	}}
}

// With every statement blocked the answer was a dead end, whatever the run
// had verified. It lists supported facts, and never the blocked wording.
func TestABlockedAnswerListsTheSupportedFacts(t *testing.T) {
	a := blockedAnswer(
		agent.Claim{Option: "Wool", Text: "Wool stays warm\nwhen wet (c1)"},
		agent.Claim{Option: "Linen", Text: "Linen dries in two hours."},
		agent.Claim{Option: "wool", Text: "Wool resists odor."},
		agent.Claim{Text: "Both can be washed cold."},
	)
	a.Claims = append(a.Claims, agent.Claim{ID: "c5", Option: "Linen", Text: "Linen never creases.", Status: statusPartial})
	want := "## Answer\n\nThe sources found do not support a firm answer.\n" +
		"\nNot confirmed by the sources:\n\n- Wool\n" +
		"\nWhat the sources do support:\n\n" +
		"- **Wool**: Wool stays warm when wet.\n- **Wool**: Wool resists odor.\n" +
		"- **Linen**: Linen dries in two hours.\n- Both can be washed cold.\n"
	if got := renderAnswer(a); got != want {
		t.Errorf("answer = %q\nwant %q", got, want)
	}
	const told = "lists a few of the supported claims"
	if p := checkedSummarizePrompt("q", a, &agent.FactCheckResult{}, nil, true); !strings.Contains(p, told) {
		t.Error("the summarizer is not told the answer lists the facts")
	}

	a.Labels = map[string]string{"supported_facts": "Lo que las fuentes respaldan"}
	if got := renderAnswer(a); !strings.Contains(got, "\nLo que las fuentes respaldan:\n") {
		t.Errorf("the list does not use the analysis's label:\n%s", got)
	}

	a.Recommendations[0].Blocked = ""
	if got := renderAnswer(a); got != "## Answer\n\n- **Wool**: you want the best fabric.\n" {
		t.Errorf("an approved answer changed: %q", got)
	}
	if p := checkedSummarizePrompt("q", a, &agent.FactCheckResult{}, nil, true); strings.Contains(p, told) {
		t.Error("the summarizer is told of a list the answer does not have")
	}
}

// A check that did not run, or had no page to check against, is not evidence
// that approved nothing: the answer says only that.
func TestAnUncheckedAnswerListsNoFacts(t *testing.T) {
	for note, key := range map[string]string{
		"no page was retrieved for it":    noApprovalNoSources,
		"fact_check_unavailable: timeout": noApprovalUnchecked,
	} {
		a := blockedAnswer(agent.Claim{Text: "Wool stays warm when wet."}, agent.Claim{Text: "Linen dries fast."})
		a.Claims[1].Status, a.Claims[1].Note = statusUnsourced, note
		if got, want := renderAnswer(a), "## Answer\n\n"+englishLabels[key]+"\n"; got != want {
			t.Errorf("%s: answer = %q, want %q", note, got, want)
		}
	}
}

// With nothing approved, nothing says which side of a conflict holds
// (overruled is empty), and a claim worded as a blocked statement would
// print what the check held back.
func TestSupportedFactsLeaveOutConflictsAndBlockedWording(t *testing.T) {
	a := blockedAnswer(
		agent.Claim{Text: "Wool shrinks by 5%."},
		agent.Claim{Text: "Wool shrinks by 9%."},
		agent.Claim{Text: "wool is the better fabric"},
		agent.Claim{Option: "Wool", Text: "You want the best fabric."},
		agent.Claim{Text: "Wool takes dye well."},
		agent.Claim{Text: "Wool takes dye well"},
	)
	a.Conclusions = []agent.Recommendation{{Statement: "Wool is the better fabric.", Claims: []string{"c3"}, Blocked: "no"}}
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}, Resolution: "c1 holds"}}
	_, list, _ := strings.Cut(renderAnswer(a), englishLabels["supported_facts"]+":\n\n")
	if want := "- Wool takes dye well.\n"; list != want {
		t.Errorf("facts = %q, want %q", list, want)
	}
	a.Claims = a.Claims[:4]
	if got := renderAnswer(a); strings.Contains(got, englishLabels["supported_facts"]) {
		t.Errorf("a list with no fact to show is headed:\n%s", got)
	}
}

// One option with many claims filled the list alone.
func TestSupportedFactsAreCappedAcrossGroups(t *testing.T) {
	var claims []agent.Claim
	for i := range 10 {
		claims = append(claims, agent.Claim{Criterion: "Warmth", Text: fmt.Sprintf("Warmth fact %d.", i)})
	}
	claims = append(claims, agent.Claim{Criterion: "Cost", Text: "Wool costs more."})
	a := blockedAnswer(claims...)
	a.Recommendations = nil
	got := renderAnswer(a)
	if !strings.HasPrefix(got, "## Answer\n\n"+englishLabels["no_conclusion"]+"\n\n"+englishLabels["supported_facts"]+":\n\n- **Warmth**: Warmth fact 0.\n") {
		t.Errorf("want the facts under the no-conclusion line:\n%s", got)
	}
	if n := strings.Count(got, "\n- "); n != maxSupportedFacts || !strings.Contains(got, "- **Cost**: Wool costs more.\n") {
		t.Errorf("%d facts, want %d with the second criterion among them:\n%s", n, maxSupportedFacts, got)
	}
}

// An undo refused because another session saved since the turn began says
// the report changed, so the conversation is given the report now in
// effect, and drops the proposal made from the one it replaced: the next
// turn's Begin finds the newer edits already loaded and would not.
func TestStaleUndoSaysTheReportChanged(t *testing.T) {
	path, m := editRun(t)
	mine, other := newTestEditor(t, path, m), newTestEditor(t, path, m)
	mine.Begin()
	if _, err := mine.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	mine.End()
	mine.Begin()
	other.Begin()
	if _, err := other.Propose([]Replace{{Find: "## Background", With: "## History"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Save(); err != nil {
		t.Fatal(err)
	}
	other.End()
	if _, err := mine.Undo(); !errors.Is(err, ErrStale) {
		t.Fatalf("undo after another session's save = %v, want ErrStale", err)
	}
	o := mine.End()
	if !o.Changed || o.Pending || !strings.Contains(o.Note, "dropped the proposed edit") {
		t.Errorf("outcome = %+v, want the report changed and the proposal dropped", o)
	}
	if !strings.Contains(mine.Overview(), "## History") {
		t.Error("the overview the conversation is given is not the other session's revision")
	}
}

// Any refused undo whose reading of the edits finds another session's save
// says the report changed, not only a stale one: an undo with nothing to
// take back, the other save landing before it read the edits again, left
// the conversation on the report before that save.
func TestFailedUndoAdoptingANewHeadSaysTheReportChanged(t *testing.T) {
	path, m := editRun(t)
	mine, other := newTestEditor(t, path, m), newTestEditor(t, path, m)
	mine.Begin()
	if _, err := mine.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	mine.End()
	defer func(f func(runFiles, *Meta, int) (int, *Edits, error)) { undoRevision = f }(undoRevision)
	undoRevision = func(f runFiles, m *Meta, head int) (int, *Edits, error) {
		n, r, err := f.undoRevision(m, head)
		other.Begin()
		if _, perr := other.Propose([]Replace{{Find: "## Background", With: "## History"}}, "", false); perr != nil {
			t.Fatal(perr)
		}
		if _, serr := other.Save(); serr != nil {
			t.Fatal(serr)
		}
		other.End()
		return n, r, err
	}
	mine.Begin()
	if _, err := mine.Undo(); err == nil || errors.Is(err, ErrStale) {
		t.Fatalf("undo with nothing saved = %v, want the empty-stack error", err)
	}
	o := mine.End()
	if !o.Changed || o.Pending || !strings.Contains(o.Note, "dropped the proposed edit") {
		t.Errorf("outcome = %+v, want the report changed and the proposal dropped", o)
	}
	if !strings.Contains(mine.Overview(), "## History") {
		t.Error("the overview the conversation is given is not the other session's revision")
	}
}

// A successful undo names the report it leaves as it was read after it:
// another session's save landing in between was the report the diff and the
// conversation were given, and the note said the original was in effect.
func TestUndoNamesTheReportReadAfterIt(t *testing.T) {
	path, m := editRun(t)
	mine, other := newTestEditor(t, path, m), newTestEditor(t, path, m)
	mine.Begin()
	if _, err := mine.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := mine.Save(); err != nil {
		t.Fatal(err)
	}
	mine.End()
	defer func(f func(runFiles, *Meta, int) (int, *Edits, error)) { undoRevision = f }(undoRevision)
	undoRevision = func(f runFiles, m *Meta, head int) (int, *Edits, error) {
		n, r, err := f.undoRevision(m, head)
		other.Begin()
		if _, perr := other.Propose([]Replace{{Find: "## Background", With: "## History"}}, "", false); perr != nil {
			t.Fatal(perr)
		}
		if _, serr := other.Save(); serr != nil {
			t.Fatal(serr)
		}
		other.End()
		return n, r, err
	}
	mine.Begin()
	tell, err := mine.Undo()
	if err != nil {
		t.Fatal(err)
	}
	o := mine.End()
	if !strings.Contains(o.Note, "undid revision 1; revision 2 is in effect") || !strings.Contains(tell, "revision 2 is in effect") {
		t.Errorf("note %q, told %q; want revision 2 in effect", o.Note, tell)
	}
	if !o.Changed || o.Revision != 2 || !strings.Contains(mine.Overview(), "## History") {
		t.Errorf("outcome %+v; want revision 2 in effect and in the overview", o)
	}
}

// A save or undo written but not read back is shown as written: kept as
// they were, the edits had the note, the diff and the conversation's report
// describe the revision the call replaced ("undid revision 1; revision 1 is
// in effect").
func TestSaveAndUndoNotReadBack(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	defer func(f func(runFiles, *Meta) (*Edits, error)) { loadEdits = f }(loadEdits)
	loadEdits = func(runFiles, *Meta) (*Edits, error) { return nil, errors.New("read failed") }
	e.Begin()
	if _, err := e.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Save(); err != nil {
		t.Fatal(err)
	}
	o := e.End()
	if o.Revision != 1 || !o.Changed || !strings.Contains(e.Overview(), "## Cost") {
		t.Errorf("after the save: outcome %+v, overview without the revision", o)
	}
	e.Begin()
	if _, err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	o = e.End()
	if o.Note != "undid revision 1; the original report is in effect" || o.Revision != 0 || !o.Changed {
		t.Errorf("after the undo: outcome %+v", o)
	}
	if !hasLine(o.Diff, "-", "## Cost") || !hasLine(o.Diff, "+", "## Price") {
		t.Errorf("undo diff = %+v, want the revision taken back", o.Diff)
	}
	if ov := e.Overview(); strings.Contains(ov, "## Cost") || strings.Contains(ov, "(Revision 1") {
		t.Error("the overview after the undo is still the revision")
	}
}

// A repeat of a save another session made, with saves and undos since,
// saves nothing and succeeds; not read back, the editor goes on from the
// edits as the save found them, not from its head plus one, which left out
// the history since and refused the next undo as stale.
func TestRepeatedSaveNotReadBack(t *testing.T) {
	path, m := editRun(t)
	mine, other := newTestEditor(t, path, m), newTestEditor(t, path, m)
	cost := []Replace{{Find: "## Price", With: "## Cost"}}
	mine.Begin()
	if _, err := mine.Propose(cost, "", false); err != nil {
		t.Fatal(err)
	}
	mine.End()
	mine.Begin()
	// The other session saves the same edit as revision 1, saves revision 2
	// and undoes it: the disk is at head 3 with revision 1 in effect.
	other.Begin()
	for _, edit := range [][]Replace{cost, {{Find: "## Background", With: "## History"}}} {
		if _, err := other.Propose(edit, "", false); err != nil {
			t.Fatal(err)
		}
		if _, err := other.Save(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := other.Undo(); err != nil {
		t.Fatal(err)
	}
	other.End()
	defer func(f func(runFiles, *Meta) (*Edits, error)) { loadEdits = f }(loadEdits)
	loadEdits = func(runFiles, *Meta) (*Edits, error) { return nil, errors.New("read failed") }
	r, err := mine.Save()
	if err != nil || r.N != 1 {
		t.Fatalf("repeated save = %+v, %v; want revision 1", r, err)
	}
	if _, err := mine.Undo(); err != nil {
		t.Fatalf("undo after the repeated save = %v, want it taken", err)
	}
	if o := mine.End(); o.Revision != 0 || !strings.Contains(o.Note, "undid revision 1; the original report is in effect") {
		t.Errorf("outcome = %+v", o)
	}
	ed, err := LoadEdits(path, m)
	if err != nil || ed.Head != 4 || len(ed.Stack) != 0 || len(ed.Revisions) != 2 {
		t.Errorf("edits on disk = %+v, %v; want head 4, the original in effect, both revisions kept", ed, err)
	}
}

// The plain diff wraps an added or removed line on any screen it has a
// column for, measured as the frame measures: below 24 columns a removed
// paragraph was one row the terminal wrapped under no gutter, and a row
// ending in an emoji with its selector was a column wider than counted.
func TestPlainDiffWrapsNarrowAndMeasuresEmoji(t *testing.T) {
	long := strings.Repeat("word ", 12)
	for _, op := range []string{"-", "+"} {
		rows := diffRows(DiffLine{op, long}, 16, false)
		if len(rows) < 2 {
			t.Errorf("%s line at 16 columns = %q, want it wrapped", op, rows)
		}
		for _, r := range rows {
			if dispWidth(r) > 16 || !strings.HasPrefix(r, "  "+op+" ") && !strings.HasPrefix(r, "    ") {
				t.Errorf("%s row %q is wider than 16 or outside the gutter", op, r)
			}
		}
	}
	for n := 30; n <= 38; n++ {
		line := strings.Repeat("a", n) + "☀\ufe0f" + strings.Repeat("b", 5)
		for _, op := range []string{"-", "+"} {
			for _, r := range diffRows(DiffLine{op, line}, 40, false) {
				if dispWidth(r) > 40 || strings.HasPrefix(strings.TrimLeft(r, " "), "\ufe0f") {
					t.Errorf("%d letters, %s: row %q is wider than 40 or starts with the selector", n, op, r)
				}
			}
		}
		for _, r := range wrapWords("x "+strings.Repeat("a", n)+"☀\ufe0f", 36) {
			if dispWidth(r) > 36 {
				t.Errorf("wrapWords row %q is wider than 36", r)
			}
		}
	}
}

// On a short screen the ask box's menu, taller than the rows left under the
// box, shows a window of it that keeps the highlighted command, its keys and
// blank rows going first, and the box never holds more rows than the screen
// has: at a 24-row screen's foot the cursor stopped short and the last rows
// were drawn over the ones above.
func TestAskMenuFitsTheScreen(t *testing.T) {
	all := askCompletions("/")
	for rows := 7; rows <= 30; rows++ {
		r := NewRenderer(&bytes.Buffer{}, Theme{})
		r.rows, r.width = rows, 80
		b := newAskBox(r, "new research", nil)
		for _, at := range []int{0, len(all) / 2, len(all) - 1} {
			lines := b.lines("/", at, 1)
			if len(lines) > rows {
				t.Errorf("%d rows, at %d: the box takes %d", rows, at, len(lines))
			}
			if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "▸ "+all[at].Title) }) {
				t.Errorf("%d rows, at %d: the highlighted %s is not shown:\n%s", rows, at, all[at].Title, strings.Join(lines, "\n"))
			}
		}
		if lines := b.lines("", 0, 0); len(lines) > rows {
			t.Errorf("%d rows: the empty box takes %d", rows, len(lines))
		}
	}
	if from, to := menuWindow(18, 17, 5); from != 13 || to != 18 {
		t.Errorf("menuWindow(18, 17, 5) = %d, %d", from, to)
	}
	if from, to := menuWindow(3, 2, 5); from != 0 || to != 3 {
		t.Errorf("menuWindow(3, 2, 5) = %d, %d", from, to)
	}
}

// An edit that changes the overview and appends a section ending in a line
// the report already ended with marks the appended copy as added, not the
// old one: matched from the end first, the diff on the terminal and the
// serve page showed the old heading as new and the new one as kept.
func TestDiffMarksTheAppendedCopyOfARepeatedLine(t *testing.T) {
	a := "Old overview.\n\n## Limitations"
	b := "New overview.\n\n## Limitations\n\nAppended section.\n\n## Limitations"
	want := "- Old overview.\n+ New overview.\n  ## Limitations\n+ Appended section.\n+ ## Limitations\n"
	if got := DiffText(Diff(a, b)); got != want {
		t.Errorf("diff =\n%s\nwant\n%s", got, want)
	}
}

// The plain diff shows a removed line's spaces as written, whether it fits
// on a row or wraps: wrapped as words, two spaces in a row read as one.
func TestPlainDiffKeepsARemovedLinesSpaces(t *testing.T) {
	short := `label = "a  b"`
	if got := diffRows(DiffLine{"-", short}, 40, false); len(got) != 1 || got[0] != "  - "+short {
		t.Errorf("a line that fits = %q, want %q whole", got, short)
	}
	long := strings.Repeat(short+" and ", 4) + "end"
	rows := diffRows(DiffLine{"-", long}, 40, false)
	var text strings.Builder
	for i, r := range rows {
		if dispWidth(r) > 40 || i > 0 && !strings.HasPrefix(r, "    ") {
			t.Errorf("row %q is wider than 40 or under no gutter", r)
		}
		text.WriteString(r[len("  - "):])
	}
	if len(rows) < 2 || text.String() != long {
		t.Errorf("a line that wraps = %q, want every space of %q", rows, long)
	}
}

// On a terminal a tab in the plain diff is written as spaces, so a row is as
// wide as it was measured: counted as no columns, a line with one fitted its
// row and was wrapped by the terminal, under no gutter. A pipe keeps it.
func TestPlainDiffMeasuresTabs(t *testing.T) {
	for _, op := range []string{"-", "+", " "} {
		// The 36 columns under the gutter are passed within these lengths.
		for n := 29; n <= 37; n++ {
			line := "a\t" + strings.Repeat("b", n)
			for _, r := range diffRows(DiffLine{op, line}, 40, false) {
				if strings.Contains(r, "\t") || dispWidth(r) > 40 || !strings.HasPrefix(r, "  ") {
					t.Errorf("%q, %d letters: row %q holds a tab or is %d columns", op, n, r, dispWidth(r))
				}
			}
		}
	}
	if got := diffRows(DiffLine{"-", "a\tb"}, 40, false); !slices.Equal(got, []string{"  - a    b"}) {
		t.Errorf("on a terminal = %q, want the tab as four spaces", got)
	}
	if got := diffRows(DiffLine{"-", "a\tb"}, 0, false); !slices.Equal(got, []string{"  - a\tb"}) {
		t.Errorf("piped = %q, want the tab as written", got)
	}
}

// A character made of several runes is never split across rows, in the plain
// diff or in /diff: a thumb ended one row and its skin tone began the next.
func TestDiffRowsKeepACharacterWhole(t *testing.T) {
	// A skin tone, a flag, and a letter with its accent written apart.
	for _, char := range []string{"👍🏽", "🇵🇾", "e\u0301"} {
		for n := 28; n <= 40; n++ {
			line := strings.Repeat("a", n) + char + "bc"
			for _, op := range []string{"-", "+"} {
				for _, whole := range []bool{false, true} {
					rows := diffRows(DiffLine{op, line}, 40, whole)
					if !slices.ContainsFunc(rows, func(r string) bool { return strings.Contains(r, char) }) {
						t.Errorf("%s, %d letters, whole %v: %q is split across %q", op, n, whole, char, rows)
					}
					for _, r := range rows {
						if dispWidth(r) > 40 {
							t.Errorf("%s, %d letters, whole %v: row %q is %d columns", op, n, whole, r, dispWidth(r))
						}
					}
				}
			}
		}
	}
}

// No character measures narrower than a terminal draws it: a row ending in
// "〈", counted as one column of its two, ran past the edge and was wrapped
// under no gutter. A regional indicator is left out: it is drawn two wide
// alone, but a flag is two of them, counted one each.
func TestNoCharacterMeasuresNarrowerThanItIsDrawn(t *testing.T) {
	for r := rune(0x20); r <= unicode.MaxRune; r++ {
		if !unicode.IsPrint(r) || unicode.Is(unicode.Regional_Indicator, r) {
			continue
		}
		if got, want := runeWidth(r), ansi.StringWidth(string(r)); got < want {
			t.Errorf("%U %c measures %d, drawn in %d", r, r, got, want)
		}
	}
	line := strings.Repeat("a", 35) + "\u2329"
	for _, op := range []string{"-", "+"} {
		for _, whole := range []bool{false, true} {
			want := []string{"  " + op + " " + strings.Repeat("a", 35), "    \u2329"}
			if got := diffRows(DiffLine{op, line}, 40, whole); !slices.Equal(got, want) {
				t.Errorf("%s, whole %v: rows = %q, want the bracket on the next", op, whole, got)
			}
		}
	}
}

// cargo is a checked claim of a port's cargo in a year, its page and verdict.
type cargo struct{ id, port, year, value, site string }

func cargoRun(rows ...cargo) (*agent.Analysis, []agent.Finding, *agent.FactCheckResult) {
	a, fc := &agent.Analysis{}, &agent.FactCheckResult{}
	var findings []agent.Finding
	for _, r := range rows {
		url := "https://www." + r.site + "/" + r.id
		text := r.port + " handled " + r.value + " tonnes of cargo in " + r.year + "."
		findings = append(findings, agent.Finding{URL: url, Title: r.id, Content: text, Status: "ok"})
		a.Claims = append(a.Claims, agent.Claim{ID: r.id, Text: text, Option: r.port, Criterion: "Cargo", Scope: r.year,
			Value: r.value, Unit: "tonnes", Sources: []string{url}})
		fc.Verdicts = append(fc.Verdicts, agent.Verdict{ID: r.id, Status: statusSupported,
			Evidence: []agent.Evidence{{Source: url, Quote: text}}})
	}
	return a, findings, fc
}

func pointLabels(ch agent.Chart) string {
	var out []string
	for _, p := range ch.Points {
		if p.Value != "" {
			out = append(out, p.Label)
		}
	}
	return strings.Join(out, " | ")
}

func onlyChart(t *testing.T, a *agent.Analysis) agent.Chart {
	t.Helper()
	if len(a.Charts) != 1 || a.Charts[0].File == "" {
		t.Fatalf("charts = %+v, want one, drawn", a.Charts)
	}
	return a.Charts[0]
}

// Three ports in two years came out as three lines of two points each.
func TestSubjectsOverTheSameTwoYearsAreOneChart(t *testing.T) {
	rows := []cargo{{"c1", "Velmar", "2024", "210", "a.example"}, {"c2", "Velmar", "2023", "200", "a.example"},
		{"c3", "Ostrand", "2023", "320", "a.example"}, {"c4", "Ostrand", "2024", "310", "a.example"},
		{"c5", "Kelby", "2023", "90", "a.example"}, {"c6", "Kelby", "2024", "95", "a.example"}}
	a, findings, fc := cargoRun(rows...)
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	ch := onlyChart(t, a)
	if got := pointLabels(ch); ch.Kind != compute.KindBar || ch.Title != "Cargo" ||
		got != "Velmar 2023 | Velmar 2024 | Ostrand 2023 | Ostrand 2024 | Kelby 2023 | Kelby 2024" {
		t.Errorf("%s %q: %s", ch.Kind, ch.Title, got)
	}
	// Left with one port, or two figures of different years, it compares
	// nothing.
	for _, failed := range [][]int{{2, 3, 4, 5}, {0, 2, 4, 5}} {
		a, findings, fc := cargoRun(rows...)
		for _, i := range failed {
			fc.Verdicts[i].Status = statusInsufficient
		}
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		if a.Charts[0].File != "" {
			t.Errorf("without %v drew %s", failed, pointLabels(a.Charts[0]))
		}
	}
}

func TestTwoYearsOfOneSubjectAreNotCharted(t *testing.T) {
	velmar := []cargo{{"c1", "Velmar", "2023", "200", "a.example"}, {"c2", "Velmar", "2024", "210", "a.example"}}
	a, _, _ := cargoRun(velmar...)
	if got := statedCharts(a); len(got) != 0 {
		t.Errorf("charted two figures: %+v", got)
	}
	// Nor is its figure for one year put beside a total that includes it.
	a, _, _ = cargoRun(append(velmar, cargo{"c3", "All ports", "2024", "900", "a.example"})...)
	if got := statedCharts(a); len(got) != 0 {
		t.Errorf("charted a part beside its total: %+v", got)
	}
	// A line left with two of its three years is no line either.
	a, findings, fc := cargoRun(append(velmar, cargo{"c3", "Velmar", "2022", "190", "a.example"})...)
	fc.Verdicts[0].Status = statusInsufficient
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	if ch := a.Charts[0]; ch.File != "" || !strings.HasPrefix(ch.Reason, "2 of its 3 points stand") {
		t.Errorf("chart = %+v, want it not drawn", ch)
	}
}

// A chart the analyzer asked for drew bars with no label, and two with the
// same one.
func TestEveryChartedPointHasALabelOfItsOwn(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Ostrand", "2024", "310", "a.example"},
		cargo{"c3", "Kelby", "2024", "95", "b.example"}, cargo{"c4", "Kelby", "2024", "97", "c.example"})
	a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{
		{Ref: "c1"}, {Label: " ", Ref: "c2"}, {Label: "Kelby", Ref: "c3"}, {Label: "kelby", Ref: "c4"}, {Label: "Same", Ref: "c1"}, {Label: "Same", Ref: "c1"}}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	want := "Velmar | Ostrand | Kelby, b.example | kelby, c.example | Same (1) | Same (2)"
	if got := pointLabels(onlyChart(t, a)); got != want {
		t.Errorf("labels = %s\nwant     %s", got, want)
	}
	// Drawn again, as after a repair, nothing changes.
	file := a.Charts[0].File
	governAll(a, fc, nil, findings)
	if got := pointLabels(onlyChart(t, a)); got != want || a.Charts[0].File != file {
		t.Errorf("drawn again: %s", got)
	}
	if !strings.Contains(figuresSection(a), "| Kelby, b.example | 95 |") {
		t.Errorf("the table names the points otherwise:\n%s", figuresSection(a))
	}
}

// Two sites disagreed on one port's cargo, and a bar gave one site's figure
// as the port's.
func TestDisputedFiguresNameTheirSource(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
		cargo{"c3", "Ostrand", "2024", "310", "a.example"})
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	ch := onlyChart(t, a)
	if got := pointLabels(ch); got != "Velmar, a.example | Velmar, b.example | Ostrand" || !ch.Points[0].Disputed || ch.Points[2].Disputed {
		t.Errorf("labels = %s (%+v)", got, ch.Points)
	}

	// A line has one figure for each year, the disputed one with its site.
	a, findings, fc = cargoRun(cargo{"c1", "Velmar", "2022", "190", "a.example"}, cargo{"c2", "Velmar", "2023", "200", "a.example"},
		cargo{"c3", "Velmar", "2024", "210", "a.example"}, cargo{"c4", "Velmar", "2024", "250", "b.example"})
	a.Conflicts = []agent.Conflict{{Claims: []string{"c3", "c4"}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	ch = onlyChart(t, a)
	if got := pointLabels(ch); ch.Kind != compute.KindLine || got != "2022 | 2023 | 2024, a.example" {
		t.Errorf("%s: %s", ch.Kind, got)
	}

	// So does a figure computed from a disputed one.
	a, findings, fc = cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
		cargo{"c3", "Ostrand", "2024", "310", "a.example"})
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	a.Computations = []agent.Computation{{ID: "m1", Label: "Both ports", Op: "sum", Inputs: []string{"c2", "c3"}}}
	a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{{Label: "Ostrand", Ref: "c3"}, {Label: "Both", Ref: "m1"}}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	if got := pointLabels(onlyChart(t, a)); got != "Ostrand | Both, b.example" {
		t.Errorf("labels = %s", got)
	}
}

// The approved answer rested on one side of a disagreement, and a chart drew
// the other as if it stood.
func TestTheLosingSideOfADisagreementIsNotCharted(t *testing.T) {
	run := func(chart bool) *agent.Analysis {
		a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
			cargo{"c3", "Ostrand", "2024", "310", "a.example"})
		a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
		a.Conclusions = []agent.Recommendation{{Statement: "Velmar handled 250 tonnes in 2024.", Claims: []string{"c2"}}}
		fc.Inferences = []agent.Inference{{ID: "k1", Follows: true}}
		if chart {
			a.Computations = []agent.Computation{{ID: "m1", Label: "Both ports", Op: "sum", Inputs: []string{"c1", "c3"}}}
			a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{
				{Label: "Velmar", Ref: "c1"}, {Label: "Velmar", Ref: "c2"}, {Label: "Ostrand", Ref: "c3"}, {Label: "Both", Ref: "m1"}}}}
		}
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		return a
	}
	if got := pointLabels(onlyChart(t, run(false))); got != "Velmar, b.example | Ostrand" {
		t.Errorf("automatic chart: %s", got)
	}
	a := run(true)
	ch := onlyChart(t, a)
	if got := pointLabels(ch); got != "Velmar, b.example | Ostrand" {
		t.Errorf("analyzer's chart: %s", got)
	}
	for _, i := range []int{0, 3} {
		if !strings.Contains(ch.Points[i].Reason, "c1 is on the side of a disagreement") {
			t.Errorf("point %d left out: %q", i, ch.Points[i].Reason)
		}
	}
	if s := figuresSection(a); !strings.Contains(s, "Not shown, for want of a confirmed figure: Velmar, a.example, Both, a.example") {
		t.Errorf("the report does not name what it left out:\n%s", s)
	}
}

// A run saved by a version that drew its charts another way: the file names
// did not match the drawing, and the report written again had no chart.
func TestReshapeDrawsAnOlderRunsChart(t *testing.T) {
	old := agent.Chart{Title: "Cargo", Kind: "bar", File: "chart-0123456789abcdef.svg",
		Points: []agent.ChartPoint{{Ref: "v1", Value: "210"}, {Ref: "v2", Value: "310"}}}
	path, m := reshapeRun(t, func(m *Meta) {
		m.Analysis.Claims = append(m.Analysis.Claims, agent.Claim{ID: "v1", Text: "Velmar: 210", Option: "Velmar"},
			agent.Claim{ID: "v2", Text: "Ostrand: 310", Option: "Ostrand"})
		m.Analysis.Charts = []agent.Chart{old}
	})
	res, err := Reshape(t.Context(), Options{Assistant: &reportWriter{}, Quiet: true, Stdout: io.Discard, Stderr: io.Discard}, path, m)
	if err != nil || len(res.ChartPaths) != 1 {
		t.Fatalf("charts = %v, %v; want one", res.ChartPaths, err)
	}
	ch := res.Report.Analysis.Charts[0]
	if pointLabels(ch) != "Velmar | Ostrand" || ch.File == old.File || !strings.Contains(res.Report.Summary.Report, ch.File) {
		t.Errorf("chart = %+v", ch)
	}
	if m.Analysis.Charts[0].File != old.File || m.Analysis.Charts[0].Points[0].Label != "" {
		t.Errorf("the saved run changed: %+v", m.Analysis.Charts[0])
	}
}

// A chart in rows can be taller than a page: the PDF goes on over the next,
// with every label whole, and keeps the heading with its first part.
func TestAChartInRowsGoesOnOverPDFPages(t *testing.T) {
	c := compute.Chart{Title: "Plot sample", Kind: compute.KindBar}
	for i := range compute.MaxPoints {
		c.Points = append(c.Points, compute.Point{Value: 2, Text: "2",
			Label: fmt.Sprintf("Annual passengers at harbour number %d, provider-%d.regionalstatistics.example.org", i, i)})
	}
	md := strings.Repeat("An ordinary paragraph.\n\n", 9) + "## Graph section\n\n![Plot sample](plot.svg)\n"
	all, pages := "", 0
	for _, page := range layoutPDF(parsePDFBlocks(md, map[string]compute.Chart{"plot.svg": c})) {
		ops := page.ops.String()
		if strings.Contains(ops, "Graph section") && !strings.Contains(ops, "Plot sample") {
			t.Error("the heading is stranded before its chart")
		}
		if strings.Contains(ops, "Plot sample") {
			pages++
		}
		all += ops
	}
	if pages < 2 {
		t.Errorf("the chart is on %d pages, want it split", pages)
	}
	for i := range c.Points {
		if !strings.Contains(all, fmt.Sprintf("provider-%d.", i)) {
			t.Errorf("row %d does not name its provider", i)
		}
	}
	for _, part := range pdfChartParts(c, pdfPageWidth-2*pdfMargin) {
		if h := pdfChartHeight(part, pdfPageWidth-2*pdfMargin); h > pdfTop-pdfMargin {
			t.Errorf("a part is %v high, more than a page", h)
		}
	}
}

// disputingAssistant scripts a run whose only conclusion is approved by the
// repair pass, which settles which side of a disagreement lost.
type disputingAssistant struct {
	*fakeAssistant
	analysis *agent.Analysis
	verdicts []agent.Verdict
}

func (d *disputingAssistant) Analyze(_ context.Context, p string) (*agent.Analysis, error) {
	if strings.Contains(p, "were not established") {
		return &agent.Analysis{Conclusions: []agent.Recommendation{
			{Revises: "k1", Statement: "Velmar handled 250 tonnes in 2024.", Claims: []string{"c2"}}}}, nil
	}
	return d.analysis, nil
}

func (d *disputingAssistant) FactCheck(_ context.Context, p string) (*agent.FactCheckResult, error) {
	switch {
	case !isInferenceCheck(p):
		return &agent.FactCheckResult{Verdicts: d.verdicts}, nil
	case strings.Contains(p, "  - k2:"):
		return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k2", Follows: true}}}, nil
	}
	return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Reason: "it says only"}}}, nil
}

// The charts were drawn before the repair pass approved the conclusion that
// settled a disagreement, and kept the side it was decided against.
func TestARepairThatSettlesADisagreementRedrawsTheCharts(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
		cargo{"c3", "Ostrand", "2024", "310", "a.example"})
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	a.Conclusions = []agent.Recommendation{{Statement: "Velmar handled only 250 tonnes in 2024.", Claims: []string{"c2"}}}
	topics := []agent.SubTopic{{ID: "1", Name: "Cargo"}}
	plan := newTestPlan("quick", topics)
	q := subQueries(plan.Question, topics[0])[0]
	var signals []agent.SourceSignal
	for i := range findings {
		findings[i].Query = q
		signals = append(signals, agent.SourceSignal{URL: findings[i].URL, Status: "ok"})
	}
	fa := &disputingAssistant{fakeAssistant: &fakeAssistant{planTopics: topics, findings: map[string][]agent.Finding{q: findings},
		signals: map[string][]agent.SourceSignal{q: signals}}, analysis: a, verdicts: fc.Verdicts}
	res, err := NewDriver(fa, &MultiSink{}, nil, 1).Run(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	ch := onlyChart(t, res.Analysis)
	if got := pointLabels(ch); got != "Velmar, b.example | Ostrand" {
		t.Errorf("labels = %s; conclusions %+v", got, res.Analysis.Conclusions)
	}
	if !strings.Contains(res.Summary.Report, ch.File) {
		t.Error("the report links another drawing")
	}
}

// A disputed figure was credited to the first page its claim cites, a summary,
// and not to the one the figure was confirmed on.
func TestADisputedFigureNamesThePageThatConfirmedIt(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
		cargo{"c3", "Ostrand", "2024", "310", "a.example"})
	findings = append(findings, agent.Finding{URL: "https://summary.example/ports", Content: "Velmar is a busy port.", Status: "ok"})
	for i := range 2 {
		a.Claims[i].Sources = append([]string{"https://summary.example/ports"}, a.Claims[i].Sources...)
		fc.Verdicts[i].Evidence = append([]agent.Evidence{{Source: "https://summary.example/ports", Quote: "Velmar is a busy port."}}, fc.Verdicts[i].Evidence...)
	}
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	if got := pointLabels(onlyChart(t, a)); got != "Velmar, a.example | Velmar, b.example | Ostrand" {
		t.Errorf("labels = %s", got)
	}
	if a.Claims[0].Sources[0] != "https://summary.example/ports" {
		t.Errorf("the claim's own sources changed: %v", a.Claims[0].Sources)
	}
	// A reshape reads the page from the saved passages.
	m := &Meta{Analysis: a, FactCheck: fc}
	m.Pages, m.Passages = passages(&agent.ResearchResult{Findings: findings, FactCheck: fc})
	a.Charts[0].Points[0].Label, a.Charts[0].Points[1].Label = "", ""
	if got := redrawnCharts(m); len(got) != 1 || !strings.HasPrefix(pointLabels(got[0]), "Velmar 2024, a.example | Velmar 2024, b.example") {
		t.Errorf("redrawn: %+v", got)
	}
}

// Losing a point to the approved answer left a chart the analyzer asked for
// with one, and the report said nothing of either.
func TestAChartLeftTooShortStillNamesWhatWasOverruled(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"})
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	a.Conclusions = []agent.Recommendation{{Statement: "Velmar handled 250 tonnes in 2024.", Claims: []string{"c2"}}}
	fc.Inferences = []agent.Inference{{ID: "k1", Follows: true}}
	a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo at Velmar", Points: []agent.ChartPoint{{Label: "First count", Ref: "c1"}, {Label: "Second count", Ref: "c2"}}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	s := figuresSection(a)
	if a.Charts[0].File != "" || !strings.Contains(s, "**Cargo at Velmar**") ||
		!strings.Contains(s, "Not shown, for want of a confirmed figure: First count, a.example_") {
		t.Errorf("chart %+v, section:\n%s", a.Charts[0], s)
	}
}

// An older version drew the side the answer was decided against, and a report
// written again from its run drew it once more.
func TestReshapeLeavesOutAnOverruledFigure(t *testing.T) {
	m := &Meta{Analysis: &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Option: "Velmar", Value: "210", Sources: []string{"https://a.example/"}},
			{ID: "c2", Option: "Velmar", Value: "250", Sources: []string{"https://b.example/"}}, {ID: "c3", Option: "Ostrand", Value: "310"}},
		Conflicts:   []agent.Conflict{{Claims: []string{"c1", "c2"}}},
		Conclusions: []agent.Recommendation{{Statement: "Velmar handled 250 tonnes.", Claims: []string{"c2"}}},
		Charts: []agent.Chart{
			{Title: "Both", Kind: "bar", File: "chart-0123456789abcdef.svg", Points: []agent.ChartPoint{
				{Label: "Velmar", Ref: "c1", Value: "210"}, {Label: "Velmar", Ref: "c2", Value: "250"}, {Label: "Ostrand", Ref: "c3", Value: "310"}}},
			{Title: "Short", Kind: "bar", File: "chart-0123456789abcdee.svg", Points: []agent.ChartPoint{
				{Label: "Velmar", Ref: "c1", Value: "210"}, {Label: "Ostrand", Ref: "c3", Value: "310"}}}},
	}}
	got := redrawnCharts(m)
	if labels := pointLabels(got[0]); labels != "Velmar, b.example | Ostrand" || got[0].File == "" {
		t.Errorf("redrawn: %s, file %q", labels, got[0].File)
	}
	if got[1].File != "" || got[1].Reason == "" {
		t.Errorf("a chart of one point is still drawn: %+v", got[1])
	}
	if m.Analysis.Charts[0].Points[0].Value != "210" {
		t.Error("the saved run changed")
	}
}

// statedCharts are the automatic charts of claims taken as they state their
// figures, before any check.
func statedCharts(a *agent.Analysis) []agent.Chart {
	return autoCharts(a, newEvaluator(a, func(*agent.Claim) string { return "" }))
}

// A figure not located was credited to the first page its claim cites; quote
// rescue confirmed it on another, and the bar then named both.
func TestARescuedFigureNamesOnlyThePageThatConfirmedIt(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Velmar", "2024", "250", "b.example"},
		cargo{"c3", "Ostrand", "2024", "310", "a.example"})
	findings = append(findings, agent.Finding{URL: "https://summary.example/ports", Content: "Velmar is a busy port.", Status: "ok"})
	a.Claims[0].Sources = append([]string{"https://summary.example/ports"}, a.Claims[0].Sources...)
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{
		{Label: "Velmar", Ref: "c1"}, {Label: "Velmar", Ref: "c2"}, {Label: "Ostrand", Ref: "c3"}}}}
	confirmed := fc.Verdicts[0]
	fc.Verdicts[0].Evidence = []agent.Evidence{{Source: "https://summary.example/ports", Quote: "Velmar handled 210 tonnes."}}
	checker := &fnChecker{fakeAssistant: &fakeAssistant{}, fn: func(context.Context, string) (*agent.FactCheckResult, error) {
		return &agent.FactCheckResult{Verdicts: []agent.Verdict{confirmed}}, nil
	}}
	checkAnalysis(a, findings)
	pages := fetchedPages(findings)
	d := NewDriver(checker, &MultiSink{}, nil, 1)
	d.applyVerdicts(a, fc, nil, findings, pages)
	if got := a.Charts[0].Points[0]; got.Value != "" || got.Label != "Velmar, summary.example" {
		t.Fatalf("before the rescue: %+v, want it left out and credited to the first page cited", got)
	}
	d.rescueQuotes(t.Context(), a, fc, nil, findings, pages)
	if got := pointLabels(onlyChart(t, a)); got != "Velmar, a.example | Velmar, b.example | Ostrand" {
		t.Errorf("labels = %s", got)
	}
}

// A computation took an overruled claim that is itself computed, and the chart
// drew its result: only the claims at the bottom were looked at.
func TestAFigureRestingOnAnOverruledComputedClaimIsNotCharted(t *testing.T) {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Ostrand", "2024", "310", "a.example"},
		cargo{"c3", "Both ports", "2024", "560", "b.example"})
	a.Claims = append(a.Claims, agent.Claim{ID: "c4", Text: "Both ports handled 520 tonnes of cargo in 2024.", Value: "520", Unit: "tonnes", Computed: "m1"})
	a.Computations = []agent.Computation{{ID: "m1", Label: "Sum of the ports", Op: "sum", Inputs: []string{"c1", "c2"}},
		{ID: "m2", Label: "Mean of a port", Op: "mean", Inputs: []string{"c4", "c1"}}}
	a.Conflicts = []agent.Conflict{{Claims: []string{"c3", "c4"}}}
	a.Conclusions = []agent.Recommendation{{Statement: "Both ports handled 560 tonnes in 2024.", Claims: []string{"c3"}}}
	fc.Inferences = []agent.Inference{{ID: "k1", Follows: true}}
	a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{
		{Label: "Velmar", Ref: "c1"}, {Label: "Ostrand", Ref: "c2"}, {Label: "Mean", Ref: "m2"}}}}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	if !a.Computations[1].Valid {
		t.Fatalf("m2 = %+v, want it computed", a.Computations[1])
	}
	ch := onlyChart(t, a)
	if got := pointLabels(ch); got != "Velmar | Ostrand" || ch.Points[2].Reason != "c4"+overruledReason {
		t.Errorf("drew %s; the mean's reason: %q", got, ch.Points[2].Reason)
	}
}

// The first of two figures for a year was taken before the check was looked
// at: unconfirmed, it cost the line the year, and the line its third point.
func TestAYearTakesTheFigureThatStands(t *testing.T) {
	run := func(rows ...cargo) *agent.Analysis {
		a, findings, fc := cargoRun(rows...)
		for i, r := range rows {
			if r.id == "bad" {
				fc.Verdicts[i].Status = statusInsufficient
			}
		}
		a.Conflicts = []agent.Conflict{{Claims: []string{"bad", "good"}}}
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		return a
	}
	a := run(cargo{"c1", "Velmar", "2022", "190", "a.example"}, cargo{"c2", "Velmar", "2023", "200", "a.example"},
		cargo{"bad", "Velmar", "2024", "210", "a.example"}, cargo{"good", "Velmar", "2024", "250", "b.example"})
	if ch := onlyChart(t, a); ch.Kind != compute.KindLine || pointLabels(ch) != "2022 | 2023 | 2024, b.example" {
		t.Errorf("%s: %s", ch.Kind, pointLabels(ch))
	}
	// The same for two figures of one site, which share a bar's label.
	a = run(cargo{"c1", "Velmar", "2023", "200", "a.example"}, cargo{"bad", "Velmar", "2024", "210", "a.example"},
		cargo{"good", "Velmar", "2024", "250", "a.example"}, cargo{"c4", "Ostrand", "2023", "320", "a.example"},
		cargo{"c5", "Ostrand", "2024", "310", "a.example"})
	if got := pointLabels(onlyChart(t, a)); got != "Velmar 2023 | Velmar 2024, a.example | Ostrand 2023 | Ostrand 2024" {
		t.Errorf("bars: %s", got)
	}
}

// A chart that named a computation, and not the claim stating its result,
// drew the total the approved answer was decided against, or a disputed one
// with no source.
func TestAChartedComputationIsHeldToTheClaimStatingIt(t *testing.T) {
	// c3 publishes another total than c4 and c5, which state m1's.
	run := func(conflict []string, approved string) *agent.Analysis {
		a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Ostrand", "2024", "310", "a.example"},
			cargo{"c3", "Both ports", "2024", "560", "b.example"})
		a.Claims = append(a.Claims,
			agent.Claim{ID: "c4", Text: "Both ports handled 520 tonnes of cargo in 2024.", Value: "520", Unit: "tonnes", Computed: "m1"},
			agent.Claim{ID: "c5", Text: "The two together handled 520 tonnes.", Value: "520", Unit: "tonnes", Computed: "m1"})
		a.Computations = []agent.Computation{{ID: "m1", Label: "Sum of the ports", Op: "sum", Inputs: []string{"c1", "c2"}}}
		a.Conflicts = []agent.Conflict{{Claims: conflict}}
		if approved != "" {
			a.Conclusions = []agent.Recommendation{{Statement: "The answer rests on one total.", Claims: []string{approved}}}
			fc.Inferences = []agent.Inference{{ID: "k1", Follows: true}}
		}
		a.Charts = []agent.Chart{{ID: "g1", Title: "Cargo", Points: []agent.ChartPoint{
			{Label: "Velmar", Ref: "c1"}, {Label: "Ostrand", Ref: "c2"}, {Label: "Total", Ref: "m1"}}}}
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		return a
	}
	a := run([]string{"c3", "c4"}, "c3")
	ch := onlyChart(t, a)
	if got := pointLabels(ch); got != "Velmar | Ostrand" || ch.Points[2].Reason != "c4"+overruledReason {
		t.Errorf("overruled: drew %s; the total's reason: %q", got, ch.Points[2].Reason)
	}
	if s := figuresSection(a); !strings.Contains(s, "Not shown, for want of a confirmed figure: Total, a.example_") {
		t.Errorf("the report does not name the total it left out:\n%s", s)
	}
	// A report written again from a run that drew it leaves it out too.
	a.Charts[0].Points[2].Value, a.Charts[0].Points[2].Reason = "520", ""
	if got := redrawnCharts(&Meta{Analysis: a}); pointLabels(got[0]) != "Velmar | Ostrand" {
		t.Errorf("redrawn: %s", pointLabels(got[0]))
	}
	for _, c := range []struct {
		name, approved string
		conflict       []string
	}{
		{"unresolved", "", []string{"c3", "c4"}},
		{"decided for it", "c4", []string{"c3", "c4"}},
		{"lost to a claim stating the same result", "c5", []string{"c4", "c5"}},
		{"decided for it by a claim outside the conflict", "c5", []string{"c3", "c4"}},
	} {
		if got := pointLabels(onlyChart(t, run(c.conflict, c.approved))); got != "Velmar | Ostrand | Total, a.example" {
			t.Errorf("%s: drew %s", c.name, got)
		}
	}
}

// One port's unconfirmed third year made a line of it, which was then too
// short to draw, and the years it shared with another port went uncharted.
func TestAnUnconfirmedYearDoesNotCostAComparison(t *testing.T) {
	velmar := []cargo{{"c1", "Velmar", "2023", "200", "a.example"}, {"c2", "Velmar", "2024", "210", "a.example"}, {"bad", "Velmar", "2025", "220", "a.example"}}
	ostrand := []cargo{{"c3", "Ostrand", "2023", "320", "a.example"}, {"c4", "Ostrand", "2024", "310", "a.example"}}
	for _, c := range []struct {
		name, want string
		rows       []cargo
	}{
		{"first", "Velmar 2023 | Velmar 2024 | Ostrand 2023 | Ostrand 2024", slices.Concat(velmar, ostrand)},
		{"last", "Ostrand 2023 | Ostrand 2024 | Velmar 2023 | Velmar 2024", slices.Concat(ostrand, velmar)},
		{"both", "Velmar 2023 | Velmar 2024 | Ostrand 2023 | Ostrand 2024", slices.Concat(velmar, ostrand, []cargo{{"bad2", "Ostrand", "2022", "330", "a.example"}})},
		{"with one of the two years", "Velmar 2023 | Ostrand 2023 | Ostrand 2024",
			slices.Concat([]cargo{velmar[0], {"bad2", "Velmar", "2024", "210", "a.example"}, velmar[2]}, ostrand)},
	} {
		a, findings, fc := cargoRun(c.rows...)
		for i, r := range c.rows {
			if strings.HasPrefix(r.id, "bad") {
				fc.Verdicts[i].Status = statusInsufficient
			}
		}
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		if ch := onlyChart(t, a); ch.Kind != compute.KindBar || pointLabels(ch) != c.want {
			t.Errorf("%s: %s %s", c.name, ch.Kind, pointLabels(ch))
		}
	}
}

// Figures left for one year of two ports that each state three are not put
// side by side: neither the line nor a comparison over two years stands.
func TestSeriesLeftWithAYearEachAreNotCompared(t *testing.T) {
	var rows []cargo
	for _, port := range []string{"Velmar", "Ostrand"} {
		for _, year := range []string{"2022", "2023", "2024"} {
			rows = append(rows, cargo{port + year, port, year, "2" + year[2:], "a.example"})
		}
	}
	a, findings, fc := cargoRun(rows...)
	for i, r := range rows {
		if r.year != "2022" {
			fc.Verdicts[i].Status = statusInsufficient
		}
	}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	if len(a.Charts) != 2 {
		t.Fatalf("charts = %+v, want each port's line, with why it is not drawn", a.Charts)
	}
	for _, ch := range a.Charts {
		if ch.File != "" || !strings.HasPrefix(ch.Reason, "1 of its 3 points stand") {
			t.Errorf("chart = %+v, want it not drawn", ch)
		}
	}
}

// Two sites' figures for one port in a year counted as two bars, and let
// another port's figure for the other year stand beside them.
func TestPortsWithNoYearInCommonAreNotCompared(t *testing.T) {
	run := func(failed int) agent.Chart {
		a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2023", "200", "a.example"}, cargo{"c2", "Velmar", "2023", "240", "b.example"},
			cargo{"c3", "Velmar", "2024", "210", "a.example"}, cargo{"c4", "Ostrand", "2023", "320", "a.example"},
			cargo{"c5", "Ostrand", "2024", "310", "a.example"})
		a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
		fc.Verdicts[2].Status, fc.Verdicts[failed].Status = statusInsufficient, statusInsufficient
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		if len(a.Charts) != 1 {
			t.Fatalf("charts = %+v, want one", a.Charts)
		}
		return a.Charts[0]
	}
	if ch := run(3); ch.File != "" || !strings.HasPrefix(ch.Reason, "3 of its 5 points stand") {
		t.Errorf("drew %s, reason %q", pointLabels(ch), ch.Reason)
	}
	// With 2023 in common the two sites' figures are both drawn.
	if ch := run(4); ch.File == "" || pointLabels(ch) != "Velmar 2023, a.example | Velmar 2023, b.example | Ostrand 2023" {
		t.Errorf("drew %s, reason %q", pointLabels(ch), ch.Reason)
	}
}

// Totals with no option counted as a second subject, and were drawn as bars
// labelled only by year beside the port they include.
func TestFiguresNamingNoSubjectAreNotCompared(t *testing.T) {
	velmar := []cargo{{"c1", "Velmar", "2023", "200", "a.example"}, {"c2", "Velmar", "2024", "210", "a.example"}}
	ostrand := []cargo{{"c3", "Ostrand", "2023", "320", "a.example"}, {"c4", "Ostrand", "2024", "310", "a.example"}}
	totals := []cargo{{"t1", "", "2023", "900", "a.example"}, {"t2", "", "2024", "950", "a.example"}}
	run := func(rows ...cargo) *agent.Analysis {
		a, findings, fc := cargoRun(rows...)
		checkAnalysis(a, findings)
		governAll(a, fc, nil, findings)
		return a
	}
	for _, rows := range [][]cargo{slices.Concat(velmar, totals), slices.Concat(totals, velmar)} {
		if a := run(rows...); len(a.Charts) != 0 {
			t.Errorf("charted a port beside unnamed totals: %+v", a.Charts)
		}
	}
	// Two named ports are still compared, without the totals.
	a := run(slices.Concat(velmar, totals, ostrand)...)
	if got := pointLabels(onlyChart(t, a)); got != "Velmar 2023 | Velmar 2024 | Ostrand 2023 | Ostrand 2024" {
		t.Errorf("drew %s", got)
	}
	// Over three years the totals are a line of their own.
	a = run(slices.Concat(velmar, totals, []cargo{{"t3", "", "2022", "880", "a.example"}})...)
	if ch := onlyChart(t, a); ch.Kind != compute.KindLine || pointLabels(ch) != "2022 | 2023 | 2024" {
		t.Errorf("%s: %s", ch.Kind, pointLabels(ch))
	}
}

// cancelFrame records the cancel warnings the key reader shows.
type cancelFrame struct {
	liveFrame
	warn  string
	until time.Time
}

func (f *cancelFrame) WarnCancel(msg string, until time.Time) { f.warn, f.until = msg, until }

// One Esc during the analysis, the fact-check or the summary cancelled the
// run at once, and a resume asks every model phase again: a stray key
// threw away nearly all of a run's tokens and time. Esc there now warns
// first and cancels on a second press within cancelArm; Ctrl-C, an
// interrupt, still cancels at once, and so does Esc before the analysis.
func TestEscAfterTheResearchAsksTwice(t *testing.T) {
	type step struct {
		key   Key
		after time.Duration // since the previous key
	}
	for _, tc := range []struct {
		name   string
		phase  string
		keys   []step
		cancel bool
		warn   string
	}{
		{"esc while researching", "Research", []step{{KeyEsc, 0}}, true, ""},
		{"esc while planning", "", []step{{KeyEsc, 0}}, true, ""},
		{"one esc in the analysis", "Analyze", []step{{KeyEsc, 0}}, false, CancelWarning(true)},
		{"two esc in the fact-check", "Fact-Check", []step{{KeyEsc, 0}, {KeyEsc, time.Second}}, true, CancelWarning(true)},
		{"second esc too late", "Summarize", []step{{KeyEsc, 0}, {KeyEsc, cancelArm + time.Second}}, false, CancelWarning(true)},
		{"another key between", "Analyze", []step{{KeyEsc, 0}, {KeyA, time.Second}, {KeyEsc, time.Second}}, false, CancelWarning(true)},
		{"ctrl-c in the analysis", "Analyze", []step{{KeyCtrlC, 0}}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			d := NewDriver(&fakeAssistant{}, nil, nil, 1)
			d.now = func() time.Time { return now }
			d.phase = tc.phase
			f := &cancelFrame{liveFrame: NewRenderer(io.Discard, Theme{})}
			d.frame = f
			cancelled := false
			d.cancel = func() { cancelled = true }
			for _, s := range tc.keys {
				now = now.Add(s.after)
				d.applyKey(Keystroke{Key: s.key})
			}
			if cancelled != tc.cancel {
				t.Errorf("cancelled = %v, want %v", cancelled, tc.cancel)
			}
			if f.warn != tc.warn {
				t.Errorf("warning = %q, want %q", f.warn, tc.warn)
			}
		})
	}
}

// A replay saves no checkpoint, so its warning must not promise a resume.
func TestCancelWarningWithoutACheckpoint(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, nil, nil, 1)
	d.phase, d.noCheckpoint = "Analyze", true
	f := &cancelFrame{liveFrame: NewRenderer(io.Discard, Theme{})}
	d.frame = f
	d.cancel = func() { t.Error("the first Esc cancelled") }
	d.applyKey(Keystroke{Key: KeyEsc})
	if f.warn != "press esc again to cancel: the analysis will be lost" {
		t.Errorf("warning = %q", f.warn)
	}
}

// The warning stands in the live frame's hints until its time is up.
func TestCancelWarningShowsUntilItLapses(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := NewRenderer(io.Discard, Theme{})
	r.clock = func() time.Time { return now }
	r.Emit(Event{Type: Phase, Phase: "Analyze", Detail: "Synthesizing"})
	r.WarnCancel(CancelWarning(true), now.Add(cancelArm))
	// At 80 columns, the width of most terminals, the warning was one row
	// clipped before "fact-check start over": every row must fit, and the
	// rows together must say the whole warning.
	r.width = 80
	lines := r.footerLines()
	var warned []string
	for _, l := range lines[1:] {
		if w := dispWidth(l); w > r.width-1 {
			t.Errorf("footer row is %d wide, past the frame's %d: %q", w, r.width-1, l)
		}
		warned = append(warned, strings.TrimSpace(l))
	}
	if got := strings.Join(warned, " "); got != CancelWarning(true) {
		t.Errorf("warning rows say %q, want %q", got, CancelWarning(true))
	}
	foot := strings.Join(lines, "\n")
	if strings.Contains(foot, "[esc] cancel") {
		t.Errorf("footer while warned still shows the hints:\n%s", foot)
	}
	now = now.Add(cancelArm)
	foot = strings.Join(r.footerLines(), "\n")
	if strings.Contains(foot, CancelWarning(true)) || !strings.Contains(foot, "[esc] cancel") {
		t.Errorf("footer once the warning lapsed:\n%s", foot)
	}
}

// replaceRun writes a run of m's question over the one at path, its .json
// alone, as a copy from outside or an older drsh does, and returns it.
func replaceRun(t *testing.T, path string, m *Meta, when time.Time, report string) *Meta {
	t.Helper()
	rerun := *m
	rerun.Timestamp, rerun.Report = when, report
	got, err := saveMeta(rerun, filepath.Dir(path))
	if err != nil || got != path {
		t.Fatalf("saveMeta = %q, %v; want it written over %q", got, err, path)
	}
	return &rerun
}

// editedRun is a run with revision 1 saved, and the run written over it
// later with its .json alone; the revision's export as it was saved.
func editedRun(t *testing.T) (path string, m, rerun *Meta, export []byte) {
	t.Helper()
	path, m = editRun(t)
	if _, _, err := SaveRevision(path, m, 0, strings.Replace(m.Report, "1990", "1991", 1), ""); err != nil {
		t.Fatal(err)
	}
	export, err := os.ReadFile(strings.TrimSuffix(path, ".json") + ".r1.md")
	if err != nil {
		t.Fatal(err)
	}
	rerun = replaceRun(t, path, m, time.Now().Add(time.Hour), "## Price\n\nAcme now costs 15 euros.")
	return path, m, rerun, export
}

// editsOnDisk is the .edits beside path as written, every run's in it.
func editsOnDisk(t *testing.T, path string) Edits {
	t.Helper()
	var e Edits
	data, err := os.ReadFile(EditsPath(path))
	if err == nil {
		err = json.Unmarshal(data, &e)
	}
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// The .edits said nothing of the run it was of, so a run written over
// another with only its .json replaced showed the old run's saved revision
// as its report, gave it to the model and took an undo of it.
func TestSavedEditsStayWithTheirRun(t *testing.T) {
	path, _, rerun, _ := editedRun(t)
	ed, err := LoadEdits(path, rerun)
	if err != nil || ed.Active() != nil || ed.Head != 0 || len(ed.Revisions) != 0 {
		t.Fatalf("the new run's edits = %+v, %v; want none", ed, err)
	}
	e := newTestEditor(t, path, rerun)
	e.Begin()
	if got := e.Active(); got != nil {
		t.Errorf("the editor shows revision %d of the old run", got.N)
	}
	if _, err := e.Undo(); err == nil {
		t.Error("an undo of the old run's revision was taken")
	}
	e.End()
}

// A save on the run written over another kept nothing of the old run's
// edits, and numbered its revision 1, writing its export over the old one's.
func TestNewRunsSaveKeepsTheOldRunsEdits(t *testing.T) {
	path, m, rerun, oldExport := editedRun(t)
	r, _, err := SaveRevision(path, rerun, 0, "## Price\n\nAcme now costs 16 euros.", "")
	if err != nil || r.N != 2 {
		t.Fatalf("the new run's first save = %+v, %v; want revision 2, past the old run's", r, err)
	}
	if got, _ := os.ReadFile(strings.TrimSuffix(path, ".json") + ".r1.md"); !bytes.Equal(got, oldExport) {
		t.Error("the old run's revision export was written over")
	}
	// The old run put back has its edits back, and the new run's are kept.
	replaceRun(t, path, rerun, m.Timestamp, m.Report)
	if ed, err := LoadEdits(path, m); err != nil || ed.Active() == nil || ed.Active().N != 1 || len(ed.Earlier) != 1 {
		t.Fatalf("the old run's edits = %+v, %v; want revision 1 in effect, the new run's kept", ed, err)
	}
}

// legacyEdits writes edits as they were saved before they named their run,
// revision 1 in effect, saved at the time returned.
func legacyEdits(t *testing.T, path string) time.Time {
	t.Helper()
	saved := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	legacy := fmt.Sprintf(`{"head":1,"revisions":[{"n":1,"time":%q,"report":"Acme was founded in 1991.","digest":"x"}],"stack":[1]}`, saved.Format(time.RFC3339))
	if err := os.WriteFile(EditsPath(path), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	return saved
}

// Edits saved before they named their run still load as the run's, and are
// named on the next save or undo.
func TestEditsSavedBeforeTheyNamedTheirRun(t *testing.T) {
	path, m := editRun(t)
	saved := legacyEdits(t, path)
	ours := replaceRun(t, path, m, saved.Add(-time.Hour), m.Report)
	ed, err := LoadEdits(path, ours)
	if err != nil || ed.Active() == nil || ed.Active().N != 1 {
		t.Fatalf("legacy edits of the run = %+v, %v; want revision 1 in effect", ed, err)
	}
	if _, _, err := UndoRevision(path, ours, 1); err != nil {
		t.Fatal(err)
	}
	if got := editsOnDisk(t, path); got.Run != RunID(ours) {
		t.Errorf("the undo left the edits unnamed: %+v", got)
	}
}

// Unnamed edits with a revision older than the run are an earlier run's:
// the run opens with its own report, and its save keeps them.
func TestUnnamedEditsOlderThanTheRunAreNotItsOwn(t *testing.T) {
	path, m := editRun(t)
	saved := legacyEdits(t, path)
	later := replaceRun(t, path, m, saved.Add(time.Hour), "## Price\n\nAcme now costs 15 euros.")
	if ed, err := LoadEdits(path, later); err != nil || ed.Active() != nil || ed.Head != 0 {
		t.Fatalf("an earlier run's legacy edits = %+v, %v; want none for the later run", ed, err)
	}
	if _, _, err := SaveRevision(path, later, 0, "## Price\n\nAcme now costs 16 euros.", ""); err != nil {
		t.Fatal(err)
	}
	if got := editsOnDisk(t, path); len(got.Earlier) != 1 || got.Earlier[0].Active() == nil {
		t.Errorf("the earlier run's legacy edits were not kept: %+v", got)
	}
}

// portsTotalRun is two ports' cargo summed by the program (m1, stated by c4)
// beside a published total (c3), with a mean taking c4 (m2) and a gap
// outside any conflict (m3), governed with the conflict and the claim the
// answer rests on.
func portsTotalRun(conflict []string, approved string) *agent.Analysis {
	a, findings, fc := cargoRun(cargo{"c1", "Velmar", "2024", "210", "a.example"}, cargo{"c2", "Ostrand", "2024", "310", "a.example"},
		cargo{"c3", "Both ports", "2024", "560", "b.example"})
	a.Claims = append(a.Claims, agent.Claim{ID: "c4", Text: "Both ports handled 520 tonnes of cargo in 2024.",
		Value: "520", Unit: "tonnes", Computed: "m1"})
	a.Computations = []agent.Computation{{ID: "m1", Label: "Sum of the ports", Op: "sum", Inputs: []string{"c1", "c2"}},
		{ID: "m2", Label: "Mean of the total and Velmar", Op: "mean", Inputs: []string{"c4", "c1"}},
		{ID: "m3", Label: "Gap between the ports", Op: "difference", Inputs: []string{"c2", "c1"}}}
	a.Conflicts = []agent.Conflict{{Claims: conflict}}
	if approved != "" {
		a.Conclusions = []agent.Recommendation{{Statement: "The answer rests on one total.", Claims: []string{approved}}}
		fc.Inferences = []agent.Inference{{ID: "k1", Follows: true}}
	}
	checkAnalysis(a, findings)
	governAll(a, fc, nil, findings)
	return a
}

const (
	portsSum  = "- Sum of the ports: **520 tonnes**"
	portsMean = "- Mean of the total and Velmar: **365.00 tonnes**"
	portsGap  = "- Gap between the ports: **100 tonnes**"
)

// The report answered with a published total and still listed, in bold under
// Key figures, the computed total the approved answer was decided against.
// The charts left it out since they first looked at the conflict; the list
// did not, nor a computation taking the losing total as an input.
func TestKeyFiguresLeaveOutAResultTheAnswerWasDecidedAgainst(t *testing.T) {
	a := portsTotalRun([]string{"c3", "c4"}, "c3")
	for i, want := range []string{"c4" + overruledReason, "c4" + overruledReason, ""} {
		if c := a.Computations[i]; !c.Valid || c.Result == "" || c.Omitted != want {
			t.Errorf("%s = %+v, want it computed and omitted %q", c.ID, c, want)
		}
	}
	s := figuresSection(a)
	if strings.Contains(s, portsSum) || strings.Contains(s, portsMean) || !strings.Contains(s, portsGap) {
		t.Errorf("the total and the mean resting on it listed, or the gap not:\n%s", s)
	}
	// Governed again the other way, as after a repair, it is listed again.
	a.Conclusions[0].Claims = []string{"c4"}
	leaveOutOverruled(a.Computations, newEvaluator(a, func(*agent.Claim) string { return "" }), overruled(a))
	if a.Computations[0].Omitted != "" {
		t.Errorf("m1 still omitted once the answer rests on it: %+v", a.Computations[0])
	}
}

// Only the side the answer lost is left out: a total in a disagreement no
// approved statement settled, or one the answer rests on, is listed as before.
func TestKeyFiguresListAResultNotDecidedAgainst(t *testing.T) {
	for _, c := range []struct {
		name, approved string
		conflict       []string
	}{
		{"unresolved", "", []string{"c3", "c4"}},
		{"decided for it", "c4", []string{"c3", "c4"}},
	} {
		s := figuresSection(portsTotalRun(c.conflict, c.approved))
		if !strings.Contains(s, portsSum) || !strings.Contains(s, portsMean) || !strings.Contains(s, portsGap) {
			t.Errorf("%s: a figure is missing:\n%s", c.name, s)
		}
	}
}

// A report written again from a run saved before Omitted listed the total an
// older version listed; it leaves it out too, and the saved run keeps its own.
func TestReshapeLeavesOutAKeyFigureTheAnswerWasDecidedAgainst(t *testing.T) {
	a := portsTotalRun([]string{"c3", "c4"}, "c3")
	for i := range a.Computations {
		a.Computations[i].Omitted = ""
	}
	if got := leftOutFigures(&Meta{Analysis: a}); got[0].Omitted != "c4"+overruledReason || got[2].Omitted != "" {
		t.Errorf("rewritten: %+v", got)
	}
	if a.Computations[0].Omitted != "" {
		t.Error("the saved run changed")
	}
}

// drsh update clipped each "What's new" bullet to one row, so at 120
// columns a long bullet stopped with an ellipsis partway through the
// sentence that said what changed.
func TestReleaseNotesShowALongBulletWholeAtAWideTerminal(t *testing.T) {
	text := "The widget export writes every gadget's settings to one file wherever it is started, " +
		"and `--bare --no-gadgets` writes the widget alone; the gadgets' own files stay where they were, " +
		"so a later import still finds the settings it belongs with."
	notes := "## [0.9.0] - 2026-10-21\n\n### Added\n\n- " + text + "\n"
	for _, color := range []bool{false, true} {
		got := ReleaseNotes(notes, "", 120, color)
		if rows := strings.Count(got, "\n"); rows < 2 {
			t.Errorf("colour %v: bullet not wrapped:\n%s", color, got)
		}
		for _, row := range strings.Split(got, "\n") {
			if w := dispWidth(row); w >= 120 || strings.HasSuffix(stripANSI(row), "…") {
				t.Errorf("colour %v: row %q is %d columns or clipped", color, row, w)
			}
		}
		if want := strings.ReplaceAll(text, "`", ""); bulletText(got) != want {
			t.Errorf("colour %v: bullet reads %q, want %q", color, bulletText(got), want)
		}
	}
}

// slug kept only ASCII letters: "München" was saved as "M-nchen" and
// "café" as "caf", and a question in another script collapsed to
// "research-<digest>", a name that says nothing. Accented Latin folds to
// ASCII, other scripts keep their letters, and the digest stays last, so
// the names still group into runs (slugRun) and the page still opens them.
func TestSlugKeepsLettersOfEveryScript(t *testing.T) {
	for q, stem := range map[string]string{
		"Cafés in München":          "Cafes-in-Munchen",
		"Straße, Łódź og Ærø":       "Strasse-Lodz-og-AEro",
		"Что такое квантовая точка": "Что-такое-квантовая-точка",
		"量子ドットとは何ですか":               "量子ドットとは何ですか",
		"Ποια είναι η ιστορία;":     "Ποια-είναι-η-ιστορία",
		"हिन्दी भाषा":               "हिन्दी-भाषा",
		"What is X?":                "What-is-X",
	} {
		got := slug(q)
		if !strings.HasPrefix(got, stem+"-") || !utf8.ValidString(got) || !norm.NFC.IsNormalString(got) {
			t.Errorf("slug(%q) = %q, want the stem %q", q, got, stem)
		}
		name := got + "-2.json"
		if m := slugRun.FindStringSubmatch(name); m == nil || m[1] != got || m[2] != "2" {
			t.Errorf("%s does not group as a run: %q", name, m)
		}
	}
	long := strings.Repeat("ドット", 20)
	got := slug(long)
	stem := got[:len(got)-33]
	if len(stem) > 80 || !utf8.ValidString(stem) || !strings.HasPrefix(long, stem) {
		t.Errorf("long stem cut badly: %q", stem)
	}
	// Byte 80 falls on the vowel sign of the thirteenth "कि": the cut goes
	// before its letter, not between the two.
	if s := slug("abcde" + strings.Repeat("कि", 20)); s[:len(s)-33] != "abcde"+strings.Repeat("कि", 12) {
		t.Errorf("the cut split a letter from its vowel sign: %q", s)
	}
	if !strings.HasPrefix(slug("¿?¡!"), "research-") {
		t.Error("a question with no letters needs the generic stem")
	}
}

// Undoing a saved edit left its <stem>.r<N>.md and .pdf on disk for good:
// nothing can put an undone revision in effect again (saving the same text
// makes a new one), so they were files no download, page or command reached.
// The undo now deletes them and its history no longer names them; the
// revision's text is kept. A name the .edits gives that is not one of the
// run's own exports is not deleted. In a run's folder and through the
// served directory's root alike.
func TestUndoDeletesTheUndoneRevisionsExports(t *testing.T) {
	for _, inRoot := range []bool{false, true} {
		undoInFolder(t, inRoot)
	}
}

// undoInFolder saves two revisions of a run in its folder, has its .edits
// name another run's file as the second's PDF, undoes the second and checks
// what is left.
func undoInFolder(t *testing.T, inRoot bool) {
	t.Helper()
	dir, f, m, first, second := twoRevisionsInFolder(t, inRoot)
	folder := filepath.Join(dir, "q")
	undone, snap, err := f.undoRevision(m, 2)
	if err != nil || undone != 2 {
		t.Fatalf("undo = %d, %v", undone, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "q.r2.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("in root %v: the undone revision's .md is still there: %v", inRoot, err)
	}
	for _, kept := range []string{filepath.Join(folder, first.MD), filepath.Join(folder, first.PDF), filepath.Join(dir, "other.r1.md")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("in root %v: %s went: %v", inRoot, kept, err)
		}
	}
	if r := snap.revision(2); r == nil || r.MD != "" || r.PDF != "" || r.Report != second.Report {
		t.Errorf("in root %v: the undone revision in the history is %+v, want its text and no exports", inRoot, r)
	}
	if a := snap.Active(); a == nil || a.N != 1 || a.MD != first.MD {
		t.Errorf("in root %v: in effect %+v, want revision 1 with its exports", inRoot, a)
	}
}

// twoRevisionsInFolder saves a run in dir/q/ with two revisions, the second's
// PDF named in its .edits as another run's file, "../other.r1.md", which is
// there to be kept.
func twoRevisionsInFolder(t *testing.T, inRoot bool) (dir string, f runFiles, m *Meta, first, second Revision) {
	t.Helper()
	dir = t.TempDir()
	folder := filepath.Join(dir, "q")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	m = &Meta{Question: "How do tide pools recover?", Report: "They do.", Timestamp: time.Now()}
	data, _ := json.Marshal(m)
	path := filepath.Join(folder, "q.json")
	writeFiles(t, folder, string(data), "q.json")
	writeFiles(t, dir, "keep", "other.r1.md")
	f = runFiles{path: path}
	if inRoot {
		f = runFiles{root: openRoot(t, dir), path: filepath.Join("q", "q.json")}
	}
	first, _, err := f.saveRevision(m, 0, "They do, slowly.", "")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err = f.saveRevision(m, 1, "They do, slowly, over years.", "")
	if err != nil || second.MD != "q.r2.md" || second.PDF != "q.r2.pdf" {
		t.Fatalf("second revision %+v: %v", second, err)
	}
	e, err := LoadEdits(path, m)
	if err != nil {
		t.Fatal(err)
	}
	e.Revisions[1].PDF = filepath.Join("..", "other.r1.md")
	e.Run = RunID(m)
	raw, _ := json.Marshal(e)
	writeFiles(t, folder, string(raw), "q.edits")
	return dir, f, m, first, second
}

// A run saved in a folder of its own keeps its conversation there,
// "<stem>/<stem>.chat.jsonl". The first question made the log, but every
// later read or append refused the nested name, so the second question, the
// conversation reopened and an edit's note were all lost. A folder that is
// a link is still refused.
func TestAConversationInARunsFolderIsKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "q"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, filepath.Join(dir, "q"), "{}", "q.json")
	root := openRoot(t, dir)
	name := filepath.Join("q", "q.json")
	ours := func() (string, error) { return "", nil }
	for _, q := range []string{"first?", "second?"} {
		if err := AppendTurnInRoot(root, name, ours, agent.Turn{Question: q, Answer: "a"}, ""); err != nil {
			t.Fatalf("asking %s: %v", q, err)
		}
	}
	noted, err := NoteEditInRoot(root, name, ours, Note{ID: "n1", Edit: "saved revision 1"})
	if err != nil || !noted {
		t.Fatalf("edit note: %v, %v", noted, err)
	}
	turns, err := LoadTurnsInRoot(root, name, "")
	if err != nil || len(turns) != 2 || turns[1].Question != "second?" {
		t.Fatalf("reopened: %+v, %v; want both questions", turns, err)
	}
	if err := os.Symlink(filepath.Join(dir, "q"), filepath.Join(dir, "linked")); err != nil {
		t.Skip("no symlinks here")
	}
	if _, err := LoadTurnsInRoot(root, filepath.Join("linked", "q.json"), ""); err == nil {
		t.Error("a conversation was read through a linked folder")
	}
}

// A pdf_font collection draws from all its faces, in index order and
// before the system's fonts; only its first face was read.
func TestPDFFontCollectionUsesEveryFace(t *testing.T) {
	sys, mine := t.TempDir(), t.TempDir()
	fontWith(t, sys, "System.ttf", '日', '本')
	ttc := filepath.Join(mine, "Mine.ttc")
	if err := os.WriteFile(ttc, collection(fontBytes(t, '日'), cff2Font, fontBytes(t, '日', '本')), 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, []string{sys}, []string{ttc})
	first, _ := fallbackGlyph('日', fontRegular) // loads pdf_font
	if len(pdfFallback.userOK) != 2 {
		t.Fatalf("%d faces of the collection loaded, want 2: %q", len(pdfFallback.userOK), PDFFontErrors())
	}
	if first != pdfFallback.userOK[0] {
		t.Error("a character the first face has was not drawn from it")
	}
	if font, _ := fallbackGlyph('本', fontRegular); font != pdfFallback.userOK[1] {
		t.Error("a character only a later face has was not drawn from that face")
	}
	if pdfDropsText("日本", nil) {
		t.Error("the collection's characters still warn")
	}
	errs := strings.Join(PDFFontErrors(), "\n")
	if !strings.Contains(errs, "Mine.ttc (face 2 of 3)") || !strings.Contains(errs, "CFF2 (variable) fonts are not supported") {
		t.Errorf("the unusable face not reported: %q", errs)
	}
}

// The PDF drew every Hebrew point and Arabic vowel mark where the pen
// stood, the font's mark positioning unread: with the bundled sans, a
// shin's qamats sat under the letter after it and its dot on its left.
// The shin is drawn as the font's shin-with-dot, as its ccmp feature says,
// with the qamats on the font's anchor under it, and the point still
// copies out from a glyph of its own.
func TestPDFHebrewPointsSitOnTheirLetter(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	refs := pdfResolveText("שָׁ", fontRegular)
	tt := refs[0].tt
	if tt == nil || int(refs[0].gid) < len(tt.advances) {
		t.Fatalf("the pointed shin was not composed: %+v", refs[0])
	}
	parts := drawnParts(refs[0])
	shinDot, qamats := tt.cmap[0xFB2A], tt.cmap[0x05B8]
	if !slices.ContainsFunc(parts, func(p glyphPart) bool { return p.gid == shinDot && p.x == 0 && p.y == 0 }) {
		t.Errorf("shin not drawn as its form with the dot (glyph %d): %v", shinDot, parts)
	}
	i := slices.IndexFunc(parts, func(p glyphPart) bool { return p.gid == qamats })
	if i < 0 || parts[i].x <= 0 || parts[i].x >= tt.advance(shinDot) {
		t.Errorf("qamats not under the shin (advance %d): %v", tt.advance(shinDot), parts)
	}
	checkMarksCopyApart(t, "שָׁ", refs)
}

// A shadda and its vowel stand vowel first in the text the PDF is set from
// (canonical order, which the export's NFC gives), but fonts are made for
// a shaper's order, shadda first: their shadda-vowel ligature starts with
// the shadda, and a vowel sits on the shadda by mark-to-mark only once the
// shadda is placed. Placed in the text's order, the ligature was missed and
// the vowel was put on the letter, over the shadda. Through the report
// export, both are now drawn as the font says, and copy out as written.
func TestPDFStackedArabicMarksInTextOrder(t *testing.T) {
	useArabicMarkFont(t, arabicMarkGPOS())
	withFatha, withDamma := norm.NFC.String("ب\u0651\u064e"), norm.NFC.String("ب\u0651\u064f")
	if withFatha != "ب\u064e\u0651" || withDamma != "ب\u064f\u0651" {
		t.Fatalf("NFC did not put the vowel first: %q %q", withFatha, withDamma)
	}
	pdf := buildReportPDF(withFatha+" "+withDamma+"\n", "", nil)
	if got := withoutRTLMarks(pdfReaderText(t, pdf)); !strings.Contains(got, withFatha+" "+withDamma) {
		t.Errorf("reader text %q", got)
	}
	tt, _ := fallbackGlyph('ب', fontRegular)
	shadda := at(gShadda, behAbove, shaddaAt)
	for _, want := range [][]glyphPart{
		{{gid: gBeh}, shadda, {gid: gFatha, x: shadda.x + onShadda[0] - fathaAt[0], y: shadda.y + onShadda[1] - fathaAt[1]}},
		{{gid: gBeh}, at(gShaddaDamma, behAbove, shaddaAt)},
	} {
		if !slices.ContainsFunc(tt.made.list, func(m madeGlyph) bool { return slices.Equal(m.parts, want) }) {
			t.Errorf("no glyph drawn as %v; composed: %v", want, tt.made.list)
		}
	}
}

// A word-final vowel or point that ended a right-to-left stretch copied out
// of MuPDF at the start of its line. The stretch's glyphs stand in display
// order, so that vowel opened its string, and MuPDF puts a mark where the
// glyph drawn before it ends, with that glyph's direction: after a bullet,
// a number or a Latin word, the vowel was left out of the string's
// reversal, or stayed on the bullet's line. Such a string now opens with a
// blank glyph of no advance copying out as a right-to-left mark, which
// reads after the vowel once reversed.
func TestPDFRightToLeftFinalMarkOpensWithRTLMark(t *testing.T) {
	for name, tc := range map[string]struct {
		font func(*testing.T)
		word string
	}{
		"Hebrew": {func(t *testing.T) { withFallbackFonts(t, nil, nil) }, "סֵפֶר לְךָ"},
		"Arabic": {func(t *testing.T) { useArabicMarkFont(t, arabicMarkGPOS()) }, "بِ"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.font(t)
			md := fmt.Sprintf("- %s\n\n- Latin %s\n\n- 12 %s\n\n- %s Latin\n", tc.word, tc.word, tc.word, tc.word)
			pdf := buildReportPDF(md, "", nil)
			strs := pdfDrawnStrings(t, pdf)
			led := 0
			for _, s := range strs {
				r := []rune(s)
				if isMark(r[0]) {
					t.Errorf("string %q opens with a mark: %q", s, strs)
				}
				if len(r) > 1 && r[0] == rtlMark && isMark(r[1]) {
					led++
				}
			}
			if led != 4 {
				t.Errorf("%d strings open with a right-to-left mark before a vowel, want 4: %q", led, strs)
			}
			got := pdfReaderText(t, pdf)
			if n := strings.Count(got, tc.word+string(rtlMark)); n != 4 {
				t.Errorf("reader text has %q %d times, want 4:\n%s", tc.word+string(rtlMark), n, got)
			}
			tt, _ := fallbackGlyph([]rune(tc.word)[0], fontRegular)
			if gid, ok := tt.blank(string(rtlMark)); !ok || tt.advance(gid) != 0 {
				t.Errorf("the right-to-left mark's glyph %d (%v) has an advance", gid, ok)
			}
		})
	}
}

// pdf.js copied a right-to-left line without the spaces where its direction
// changes ("המספר2026ומילה"): it skips a glyph whose text begins with a
// space and adds a space back only between glyphs that follow on
// rightwards, while the line's strings, in logical order, step left there.
// A space after a number or a Latin word now copies out with that word's
// last glyph, drawn from an embedded face at the measured width; any other
// space drawn alone copies out as a zero-width space and a space, under an
// /ActualText of a plain space, so MuPDF's text is unchanged; one of a style
// with no right-to-left letters on its line (inline code, a bold number) is
// drawn from the style's fallback face for that.
func TestPDFRightToLeftDirectionChangeKeepsSpacesInPDFJS(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	lines := []string{
		"זהו משפט עם המספר 2026 ומילה Latin באמצע.",
		"שיעור: 20% בשנה, ו-**מודגש** כאן.",
		"Latin first, then עברית חדשה 12.",
		// Styles with no right-to-left letters on their line, whose
		// spaces start on a standard font.
		"הפקודה `drsh` פועלת",
		"בשנה **2026** כאן",
		"**שלום** 2026",
	}
	pdf := buildReportPDF(strings.Join(lines, "\n\n")+"\n", "", nil)
	plain := []string{lines[0], "שיעור: 20% בשנה, ו-מודגש כאן.", lines[2], "הפקודה drsh פועלת", "בשנה 2026 כאן", "שלום 2026"}

	pdfjs := pdfjsText(t, pdf)
	zw := string(zeroWidthSpace)
	for _, want := range plain {
		if !strings.Contains(strings.ReplaceAll(pdfjs, zw, ""), want) {
			t.Errorf("pdf.js text lacks %q:\n%q", want, pdfjs)
		}
	}
	// A space after a number or a Latin word copies out bare; one after
	// right-to-left letters behind a zero-width space.
	for _, want := range []string{"2026 ומילה", "Latin באמצע", "20% בשנה", "המספר" + zw + " 2026", "מודגש" + zw + " כאן", "חדשה" + zw + " 12", "הפקודה" + zw + " drsh", "בשנה" + zw + " 2026 כאן", "שלום" + zw + " 2026"} {
		if !strings.Contains(pdfjs, want) {
			t.Errorf("pdf.js text lacks %q:\n%q", want, pdfjs)
		}
	}

	mupdf := pdfReaderText(t, pdf)
	if strings.Contains(mupdf, zw) {
		t.Errorf("MuPDF text has a zero-width space: %q", mupdf)
	}
	for _, want := range plain {
		if !strings.Contains(mupdf, want) {
			t.Errorf("MuPDF text lacks %q:\n%q", want, mupdf)
		}
	}
}

// The word carrying a space keeps the width the layout measured, drawn from
// the fallback face; a word with a glyph no face has carries none, and its
// space stays drawn alone.
func TestPDFCarriedSpaceKeepsMeasuredWidth(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	refs := pdfResolveText("a 2026", fontRegular)
	got, ok := withSpaceAfter(refs, fontRegular)
	if !ok {
		t.Fatal("no space carried")
	}
	if got[0].tt != nil || got[1].tt != nil {
		t.Errorf("a glyph before the last word left its standard font: %+v", got[:2])
	}
	for _, g := range got[2:] {
		if g.tt == nil {
			t.Errorf("glyph %q not drawn from a face", g.r)
		}
	}
	if last := got[len(got)-1]; last.copyText() != "6 " {
		t.Errorf("last glyph copies out as %q", last.copyText())
	}
	if pdfRefsWidth(got, 10) != pdfRefsWidth(refs, 10) {
		t.Errorf("width %v, measured %v", pdfRefsWidth(got, 10), pdfRefsWidth(refs, 10))
	}
	missing := append(slices.Clone(refs), pdfGlyphRef{r: '\uFFFF', font: fontRegular})
	if _, ok := withSpaceAfter(missing, fontRegular); ok {
		t.Error("a word with an unresolved glyph carries a space")
	}
	if _, ok := withSpaceAfter(pdfResolveText("2026 ", fontRegular), fontRegular); ok {
		t.Error("a piece ending in a space carries another")
	}
}

// A right-to-left list item copied out joined to its bullet or number
// ("•פריט", "1.שלב"): the marker is a string of its own on the right, the
// text starts to its left, and no reader adds a space for a step back. The
// marker's last glyph now copies out with the space, at the same width. A
// left-to-right item's marker stays as it was: readers add that space
// themselves, and would copy two.
func TestPDFRightToLeftListMarkerCopiesWithSpace(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	src := "- פריט ראשון\n  - פריט פנימי\n- 2026: שנה\n- English item\n\n1. שלב א\n2. Step two\n\n9) אחד\n10) שניים\n"
	pdf := buildReportPDF(src, "", nil)
	for reader, got := range map[string]string{
		"MuPDF":  pdfReaderText(t, pdf),
		"pdf.js": strings.ReplaceAll(pdfjsText(t, pdf), string(zeroWidthSpace), ""),
	} {
		for _, want := range []string{"• פריט ראשון", "– פריט פנימי", "• 2026: שנה", "•English item", "1. שלב א", "2.Step two", "9) אחד", "10) שניים"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s text lacks %q:\n%q", reader, want, got)
			}
		}
	}
	for _, marker := range []string{"•", "–", "1.", "10)"} {
		refs := pdfResolveText(marker, fontRegular)
		spaced, ok := withSpaceAfter(refs, fontRegular)
		if !ok {
			t.Errorf("marker %q carries no space", marker)
		} else if got, want := pdfRefsWidth(spaced, 10), pdfRefsWidth(refs, 10); got != want {
			t.Errorf("marker %q is %v wide, want %v", marker, got, want)
		}
	}
}

// A right-to-left item's number was drawn left to right, its period or
// parenthesis at the outer edge, away from the text. It now stands on the
// number's left, between it and the text, the parenthesis mirrored. The
// marker's strings follow on rightwards, copying out as written: MuPDF
// copied a number drawn before the punctuation on its left as two lines.
func TestPDFRightToLeftListNumberPunctuationFacesText(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	for marker, drawn := range map[string]string{"1.": ".1", "10)": "(10", "11.": ".11", "100.": ".100", "•": "•"} {
		var got strings.Builder
		refs := rtlMarker(marker)
		for _, g := range refs {
			got.WriteRune(g.r)
		}
		if got.String() != drawn {
			t.Errorf("marker %q drawn %q, want %q", marker, got.String(), drawn)
		}
		if got, want := pdfRefsWidth(refs, 10), pdfWidth(marker, fontRegular, 10); got != want {
			t.Errorf("marker %q is %v wide, want %v", marker, got, want)
		}

		want := marker + " שלום"
		pdf := buildReportPDF(strings.Replace(want, "•", "-", 1)+"\n", "", nil)
		if text := pdfReaderText(t, pdf); !strings.Contains(text, want) {
			t.Errorf("MuPDF text lacks %q:\n%q", want, text)
		}
		if text := pdfjsText(t, pdf); !strings.Contains(text, want) {
			t.Errorf("pdf.js text lacks %q:\n%q", want, text)
		}

		l := &pdfLayout{}
		l.newPage()
		l.block(pdfBlock{kind: blockPara, indent: 1, marker: marker, runs: []pdfRun{{text: "שלום"}}})
		xs := tmXs(t, l.page.ops.String())
		if len(xs) < 2 {
			t.Fatalf("marker %q: strings at %v, want the marker and the text", marker, xs)
		}
		text := xs[len(xs)-1]
		xs = xs[:len(xs)-1]
		if want := pdfRound(pdfPageWidth - pdfMargin - pdfIndentStep + 4); xs[0] != want || !slices.IsSorted(xs) || text >= xs[0] {
			t.Errorf("marker %q drawn at %v and its text at %v, want the marker rightwards from %v and the text on its left", marker, xs, text, want)
		}
	}
}

// The numbers of a right-to-left list copy out as written from glyphs drawn
// in another order. Giving each number a font resource for that embedded the
// face once per number, 90 times for a list of 100.
func TestPDFRightToLeftListNumbersShareOneFont(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	var src strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&src, "%d. שלום\n", i)
	}
	pdf := buildReportPDF(src.String(), "", nil)
	if n := bytes.Count(pdf, []byte("/FontFile2")); n != 1 {
		t.Errorf("%d font files embedded, want 1", n)
	}
	text := pdfReaderText(t, pdf)
	for i := 1; i <= 100; i++ {
		if want := fmt.Sprintf("%d. שלום", i); !strings.Contains(text, want) {
			t.Errorf("text lacks %q", want)
		}
	}
}

// cjkFaces is a stand-in for Noto Sans CJK's collection: one face per
// region, the Japanese first, all with the same Han characters, kana and
// Hangul.
func cjkFaces(t *testing.T) []byte {
	t.Helper()
	var faces [][]byte
	for _, r := range []string{"jp", "kr", "sc", "tc", "hk"} {
		faces = append(faces, namedFont(t, "NotoSansCJK"+r+"-Regular", '中', '文', '是', '这', '這', '们', '們', 'の', '한', '국'))
	}
	return collection(faces...)
}

// pdfFaceNames are the embedded fonts' PostScript names, subset tag cut.
func pdfFaceNames(pdf []byte) []string {
	var out []string
	for _, m := range regexp.MustCompile(`/Subtype /Type0 /BaseFont /[A-Z]{6}\+([^ /]+)`).FindAllSubmatch(pdf, -1) {
		out = append(out, string(m[1]))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// A CJK collection drew every report's Han characters from its first face,
// the Japanese one in Noto Sans CJK, so Chinese and Korean reports showed
// Japanese glyph forms. The face now follows the report's text, from the
// system's fonts and from pdf_font alike, and one report's choice does not
// carry into the next.
func TestPDFCJKCollectionFaceFollowsReport(t *testing.T) {
	cases := []struct{ report, want string }{
		{"这是中文们", "NotoSansCJKsc-Regular"},
		{"這是中文們", "NotoSansCJKtc-Regular"},
		{"한국 中文", "NotoSansCJKkr-Regular"},
		{"中文の", "NotoSansCJKjp-Regular"},
		{"这是中文们", "NotoSansCJKsc-Regular"},
	}
	ttc := filepath.Join(t.TempDir(), "NotoSansCJK-Regular.ttc")
	if err := os.WriteFile(ttc, cjkFaces(t), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []struct {
		name       string
		dirs, user []string
	}{
		{"system", []string{filepath.Dir(ttc)}, nil},
		{"pdf_font", nil, []string{ttc}},
	} {
		withFallbackFonts(t, setup.dirs, setup.user)
		for _, tc := range cases {
			pdf := buildReportPDF(tc.report, "", nil)
			if got := pdfFaceNames(pdf); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("%s: %q drawn in %q, want %s", setup.name, tc.report, got, tc.want)
			}
			if got := pdfCopiedText(t, pdf); !strings.Contains(got, tc.report) {
				t.Errorf("%s: copied text %q", setup.name, got)
			}
		}
	}
}

// The region's face is looked for in the tier that has the character: a
// pdf_font face of another region still comes before a system face of the
// report's, and a font with no regional face is used as it was.
func TestPDFCJKConfiguredFaceWins(t *testing.T) {
	sys, mine := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(sys, "NotoSansCJK-Regular.ttc"), cjkFaces(t), 0o644); err != nil {
		t.Fatal(err)
	}
	jp := filepath.Join(mine, "Mine.ttf")
	if err := os.WriteFile(jp, namedFont(t, "MineJP-Regular", '中', '文'), 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, []string{sys}, []string{jp})
	if got := pdfFaceNames(buildReportPDF("这是中文们", "", nil)); !slices.Equal(got, []string{"MineJP-Regular", "NotoSansCJKsc-Regular"}) {
		t.Errorf("drawn in %q: 中文 should stay in the configured face, 这们 (which it lacks) come from the system's SC face", got)
	}
	plain := filepath.Join(t.TempDir(), "Plain.ttf")
	if err := os.WriteFile(plain, namedFont(t, "PlainFallback", '中', '文'), 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, nil, []string{plain})
	if got := pdfFaceNames(buildReportPDF("中文", "", nil)); !slices.Equal(got, []string{"PlainFallback"}) {
		t.Errorf("a font with no region drawn as %q", got)
	}
}

// misreadNote is the image check's longest error, its remedy at the end.
const misreadNote = "vision probe failed: the model misread the test image (expected RGBYRGBY, got RGYYRGBY, at low effort); raise reasoning_effort.vision, and --effort if it is set, or turn images off. A model that cannot see images may also answer with a guess: choose a vision-capable API model then"

// briefScreen is what a terminal of the given size shows of a brief whose
// image check failed with note, each row cut where the painter cuts it.
func briefScreen(t *testing.T, width, rows int, note string) []string {
	t.Helper()
	r := NewRenderer(io.Discard, Theme{})
	r.plain, r.width, r.rows = false, width, rows
	subs := []SubTopic{{ID: "1", Name: "Mechanics", Query: "q", Notes: "how it stands"}, {ID: "2", Name: "History", Query: "q", Notes: "who built it"}, {ID: "3", Name: "Upkeep", Query: "q", Notes: "what it costs"}}
	plan := PlanFor("Bridge mechanics", DepthModes[1], subs, 1)
	r.RenderBrief(plan)
	applyBriefSetting(r, plan, KeyI, func(*Plan) error { return errors.New(note) })
	lines := r.frameLines()
	for i, l := range lines {
		lines[i] = clip(l, width-1)
	}
	return lines
}

// A row that exactly filled the terminal lost its last character when
// paintLocked reserved the last column. At 80 columns "[q] cancel" became
// "[q] canc…", though frameLines alone still showed the whole hint.
func TestBriefRowsFitPaintedWidth(t *testing.T) {
	plan := PlanFor("Bridge mechanics", DepthModes[1], []SubTopic{
		{Name: "Mechanics"}, {Name: "History"}, {Name: "Upkeep"},
	}, 0)
	note := PriorRunNote(PriorRun{Runs: 3, Stopped: true, Open: "Esc, then /resume to open it"}, time.Time{})
	const settings = "depth standard follow-ups on format standard images off max sources 12 per sub-agent 4"
	for width := 60; width <= 160; width++ {
		var buf bytes.Buffer
		r := liveRenderer(&buf, 24, width)
		r.SetPriorNote(note)
		r.RenderBrief(plan)
		check := func(view string, want ...string) {
			t.Helper()
			screen := stripANSI(strings.Join(paintedRows(buf.String()), "\n"))
			text := strings.Join(strings.Fields(screen), " ")
			for _, part := range want {
				if !strings.Contains(text, part) {
					t.Errorf("%s at %d columns: missing %q in\n%s", view, width, part, screen)
				}
			}
		}
		check("brief", settings, note, "[enter] launch [p] refine (say what to change) [e] add [r] rename [x] delete [d] depth [f] follow-ups [t] format [i] images [q] cancel")

		r.mode, r.clicks, r.showActivity = "tree", true, true
		r.paintLocked(true)
		check("live", "[a] hide activity [1-9] or click a topic to open it [click] a phase to see what it did [esc] cancel")
		r.view.phase = "Plan"
		r.paintLocked(true)
		check("Plan", settings, strings.Join(strings.Fields(r.viewHints()), " "))
	}
}

// The brief clipped each part of the reading to one line and squeezed the
// clarifying question to eight columns when its answer was long.
func TestBriefShowsTheWholeReading(t *testing.T) {
	plan := briefPlan(1)
	plan.Question = "How do suspension bridges compare with cable-stayed bridges in coastal towns when the cost of replacing the deck and the time lost to closures are included?"
	question := "Which costs count?"
	answer := "Include the initial cost of building the bridge, the expense of inspections and repainting over a century, and the cost of detours during repairs."
	change := "Leave out toll revenue, add a sub-topic on cable corrosion and compare the time needed for routine maintenance with the time needed to replace the deck."
	plan.Clarifications = []Clarification{{Question: question, Answer: answer}, {Answer: change}}
	for _, height := range []int{24, 12} {
		var buf bytes.Buffer
		r := liveRenderer(&buf, height, 80)
		r.RenderBrief(plan)
		lines := paintedRows(buf.String())
		screen := stripANSI(strings.Join(lines, "\n"))
		t.Logf("80 × %d\n%s", height, screen)
		if len(lines) >= height {
			t.Errorf("painted %d rows in a %d-row terminal", len(lines), height)
		}
		for _, want := range []string{"[enter] launch", "[q] cancel", "1. Sub-topic 1", question} {
			if !strings.Contains(screen, want) {
				t.Errorf("missing %q at height %d", want, height)
			}
		}
		if height == 12 {
			for _, start := range []string{"How do", "read as", "refined"} {
				if !regexp.MustCompile("(?m)^  " + start + ".*…$").MatchString(screen) {
					t.Errorf("missing marked cut for %q", start)
				}
			}
			continue
		}
		for name, view := range map[string]string{"brief": screen, "Plan": stripANSI(strings.Join(r.planView(), "\n"))} {
			whole := strings.Join(strings.Fields(view), " ")
			for _, want := range []string{"read as " + question + " " + answer, "refined " + change} {
				if !strings.Contains(whole, want) {
					t.Errorf("%s lost %q:\n%s", name, want, view)
				}
			}
		}
		if !strings.Contains(strings.Join(strings.Fields(screen), " "), plan.Question) {
			t.Error("brief lost part of the question")
		}
		for _, continuation := range []string{"  when the cost", strings.Repeat(" ", 30) + "the expense", "           compare the time"} {
			if !strings.Contains(screen, "\n"+continuation) {
				t.Errorf("missing aligned continuation %q", continuation)
			}
		}
	}
}

// The brief drew its note as one row, clipped at the screen's edge: a failed
// image check never got to the part that says what to do about it.
func TestBriefNoteWraps(t *testing.T) {
	for _, width := range []int{80, 81, 97, 120, 160} {
		lines := briefScreen(t, width, 30, misreadNote)
		screen := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
		if !strings.Contains(screen, misreadNote) {
			t.Errorf("%d columns: the note is not whole:\n%s", width, strings.Join(lines, "\n"))
		}
		if !strings.Contains(screen, "[enter] launch") || !strings.Contains(screen, "[q] cancel") {
			t.Errorf("%d columns: the key hints are gone:\n%s", width, strings.Join(lines, "\n"))
		}
	}
	short := briefScreen(t, 80, 30, "text-only model")
	if none := briefScreen(t, 80, 30, ""); len(short) != len(none)+1 {
		t.Errorf("a short note takes %d rows, want 1:\n%s", len(short)-len(none), strings.Join(short, "\n"))
	}
}

// A wrapped note must not push the key hints off a short terminal: the
// sub-topics give up their rows first, then the note is cut.
func TestBriefNoteLeavesRoomForKeys(t *testing.T) {
	bare := len(briefScreen(t, 80, 60, "")) - 3 // without the sub-topics
	whole := len(wrapWords(misreadNote, 77))
	for note := 1; note <= whole+3; note++ {
		lines := briefScreen(t, 80, bare+1+note+1, misreadNote)
		screen := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
		if !strings.Contains(screen, "[q] cancel") {
			t.Errorf("room for %d note rows: the key hints are gone:\n%s", note, strings.Join(lines, "\n"))
		}
		if got := strings.Contains(screen, misreadNote); got != (note >= whole) {
			t.Errorf("room for %d note rows of %d: note whole = %v:\n%s", note, whole, got, strings.Join(lines, "\n"))
		}
	}
}

// typedText is n characters with no two stretches alike, so that a row of it
// on a screen says which part of it is shown.
func typedText(n int) string {
	var sb strings.Builder
	for i := 0; sb.Len() < n; i++ {
		fmt.Fprintf(&sb, "span%d ", i)
	}
	return sb.String()[:n-1] + "Z"
}

// promptScreens are the prompts that take a long line, each drawn with text
// typed in it on a terminal of width by rows, in place as drsh draws them
// (which leaves the frame a row less than the terminal has), and its rows cut
// where the painter cuts them.
var promptScreens = []struct {
	name, keys string
	draw       func(width, rows int, text string, cursor int) []string
}{
	{"plan change", "[enter] confirm   [esc] cancel", func(width, rows int, text string, cursor int) []string {
		r := NewRenderer(io.Discard, Theme{})
		r.plain, r.width, r.rows = false, width, rows
		r.inline = newRegion(r.write, rows, width, nil)
		subs := []SubTopic{{ID: "1", Name: "Mechanics", Query: "q", Notes: "how it stands"}, {ID: "2", Name: "History", Query: "q", Notes: "who built it"}, {ID: "3", Name: "Upkeep", Query: "q", Notes: "what it costs"}}
		r.RenderBrief(PlanFor("Bridge mechanics", DepthModes[1], subs, 1))
		r.SetPromptAt("change the plan", text, cursor)
		return clippedRows(r)
	}},
	{"own answer", questionHints, func(width, rows int, text string, cursor int) []string {
		r := NewRenderer(io.Discard, Theme{})
		r.plain, r.width, r.rows = false, width, rows
		r.inline = newRegion(r.write, rows, width, nil)
		choices := []Choice{{Title: "Road bridges"}, {Title: "Rail bridges"}, {Title: "Footbridges"}, ownChoice, skipChoice}
		sp := pickSpec{title: "A FEW QUESTIONS FIRST", right: "1 of 1", label: "answer", rows: choices, hints: questionHints,
			lead: "Which kind of bridge is the question about, and in which part of the world were the ones it means built?"}
		r.RenderPick(sp, text, cursor, pickRows(choices, text), 3)
		return clippedRows(r)
	}},
}

func clippedRows(r *Renderer) []string {
	lines := r.frameLines()
	for i, l := range lines {
		lines[i] = clip(l, r.width-1)
	}
	return lines
}

// A long plan change or typed answer was one row, clipped at the screen's
// edge: the rest of it, and the cursor, were typed blind.
func TestLongPromptWraps(t *testing.T) {
	text := typedText(300)
	for _, p := range promptScreens {
		for _, width := range []int{40, 80, 81, 120} {
			for _, cursor := range []int{len(text), len(text) / 2, 0} {
				lines := p.draw(width, 40, text, cursor)
				screen := strings.Join(lines, "\n")
				if !strings.Contains(squeezed(lines), squeezed([]string{text[:cursor] + "█" + text[cursor:]})) {
					t.Errorf("%s, %d columns, cursor at %d: the text or the cursor is cut:\n%s", p.name, width, cursor, screen)
				}
				if width >= 80 && !strings.Contains(screen, p.keys) {
					t.Errorf("%s, %d columns: the key hints are gone:\n%s", p.name, width, screen)
				}
			}
		}
	}
}

// squeezed is rows as one string without blanks: text wrapped at any cell
// reads as it was typed.
func squeezed(rows []string) string {
	return strings.Join(strings.Fields(strings.Join(rows, " ")), "")
}

// On a short terminal the wrapped text gives way before the key hints and
// the cursor do, down to the fewest rows that hold them, and some of the text
// before the cursor stays with it wherever the wrap falls: one past a full
// row, the cursor had the only row to itself.
func TestLongPromptLeavesRoomForKeys(t *testing.T) {
	text := typedText(300)
	check := func(name string, draw func(int, int, string, int) []string, keys string, rows int, text string, cursor int) {
		t.Helper()
		lines := draw(80, rows, text, cursor)
		near := text[max(cursor-8, 0):cursor] + "█"
		if !strings.Contains(strings.Join(lines, "\n"), keys) || !strings.Contains(squeezed(lines), squeezed([]string{near})) {
			t.Errorf("%s, %d rows, %d characters, cursor at %d: want the key hints and %q:\n%s", name, rows, len(text), cursor, near, strings.Join(lines, "\n"))
		}
	}
	for _, p := range promptScreens {
		for rows := 6; rows <= 40; rows++ {
			// 59 and 58 columns are what 80 leave the two prompts' text.
			for _, n := range []int{0, 1, 58, 59, 60, 290, 295, 300} {
				check(p.name, p.draw, p.keys, rows, text, n)
				check(p.name, p.draw, p.keys, rows, text[:n], n)
			}
		}
		for n := range len(text) + 1 {
			check(p.name, p.draw, p.keys, 8, text, n)
			check(p.name, p.draw, p.keys, 8, text[:n], n)
		}
	}
}

// One row around the cursor holds it and fits, for characters of one column
// and of two, with and without colour.
func TestOneRowPromptFits(t *testing.T) {
	for _, colour := range []bool{false, true} {
		r := NewRenderer(io.Discard, Theme{Enabled: colour})
		r.width, r.rows = 40, 10
		for _, text := range []string{strings.Repeat("abcdefg ", 20), strings.Repeat("橋の構造", 20), strings.Repeat("e\u0301a", 40)} {
			for cursor := range text + " " {
				rows := r.typedRows("say ▸ ", "say ▸ ", text, min(cursor, len(text)), 1)
				if len(rows) != 1 || dispWidth(rows[0]) > r.width-1 {
					t.Fatalf("colour %v, cursor at %d: %d rows, the first of %d columns: %q", colour, cursor, len(rows), dispWidth(rows[0]), rows)
				}
				if !strings.Contains(rows[0], "█") && !strings.Contains(rows[0], cInverse) {
					t.Fatalf("colour %v, cursor at %d: no cursor in %q", colour, cursor, rows[0])
				}
			}
		}
	}
}

// A degoog that is down or has no engine was told as a hosted engine's
// failure is: "Check this machine's network".
func TestNoSearchOnDegoogSaysItsOwnFix(t *testing.T) {
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[],"engineTimings":[]}`)
	}))
	c := tools.NewDegoogClient(sv.URL, "", 0)
	_, empty := c.Search(context.Background(), "q")
	sv.Close()
	_, dead := c.Search(context.Background(), "q")
	for want, err := range map[string]error{"Install a web engine in degoog": empty, "Check that degoog is running": dead} {
		if got := noSearch("no search answered", err).Error(); !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}

// A run stopped because a SearXNG's engines refused it said only
// "rate-limited"; it now gives the next step doctor does.
func TestNoSearchSaysWhatToDoWhenTheEnginesRefuse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["engine a","too many requests"]]}`))
	}))
	t.Cleanup(srv.Close)
	_, searchErr := tools.NewSearXNGClient(srv.URL, 0).Search(context.Background(), "q")
	f, ok := errors.AsType[*Failure](noSearch("no search answered", searchErr))
	if !ok || f.Status != "rate-limited" || len(f.Fix) != 1 || f.Fix[0] != upperFirst(tools.EnginesDownFix(searchErr)) || f.Fix[0] == "" {
		t.Errorf("failure = %+v", f)
	}
}

// A run stopped on an OpenSERP says that engine's next step, not a hosted
// engine's or a SearXNG's.
func TestNoSearchOnOpenSERPSaysItsOwnFix(t *testing.T) {
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"error":"all_engines_failed","meta":{"engine_errors":[{"engine":"google","error":"captcha_detected"}]}}`)
	}))
	c := tools.NewOpenSERPClient(sv.URL, "", 0)
	_, refused := c.Search(context.Background(), "q")
	sv.Close()
	_, dead := c.Search(context.Background(), "q")
	for want, err := range map[string]error{"name more engines in openserp_engines": refused, "Check that OpenSERP is running": dead} {
		if got := noSearch("no search answered", err).Error(); !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}

// A run every engine of which refused names each one's own next step.
func TestNoSearchWithFallbacksSaysEachFix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			_, _ = w.Write([]byte(`{"results":[],"engineTimings":[{"name":"X","status":"blocked"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[["engine a","too many requests"]]}`))
	}))
	t.Cleanup(srv.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{SearXNGURL: srv.URL, Fallback: "degoog", DegoogURL: srv.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, searchErr := st.Search(context.Background(), "q", nil)
	f, ok := errors.AsType[*Failure](noSearch("no search answered", searchErr))
	if !ok || len(f.Fix) != 2 || !strings.HasPrefix(f.Fix[0], "searxng: Wait a few minutes") || !strings.HasPrefix(f.Fix[1], "degoog: Wait a few minutes") {
		t.Errorf("failure = %+v", f)
	}
}

// unsetSearch is a search that a setting to fix ends, though there is another
// engine to ask.
type unsetSearch struct {
	*fakeAssistant
	st      *tools.SearchTools
	queries atomic.Int32
}

func (u *unsetSearch) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	if u.queries.Add(1) == 1 {
		return u.fakeAssistant.ResearchDetail(ctx, q, terms)
	}
	_, err := u.st.Search(ctx, q, terms)
	return nil, err
}

// A setting to fix is reported with its own words, stops its topic, and
// leaves no follow-up round to fail on it too.
func TestSettingFailureStopsTheSearching(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"engineTimings":[]}`))
	}))
	t.Cleanup(srv.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{Engine: "degoog", DegoogURL: srv.URL, Fallback: "searxng", SearXNGURL: srv.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := &unsetSearch{fakeAssistant: &fakeAssistant{}, st: st}
	sink := &MultiSink{}
	d := NewDriver(a, sink, nil, 1)
	found, uncovered := d.research(context.Background(), newTestPlan("quick", refusedTopics))
	d.followUp(context.Background(), newTestPlan("quick", refusedTopics), found, uncovered)
	// The first topic's two queries, then one for each other topic.
	if n := a.queries.Load(); n != 4 {
		t.Errorf("%d queries sent, want 4", n)
	}
	failed, skipped := 0, false
	for _, e := range sink.TimelineSnapshot() {
		if e.Type == Error && strings.Contains(e.Detail, "no web engine is installed") {
			failed++
		}
		skipped = skipped || strings.Contains(e.Detail, "not followed up: search has a setting to fix")
	}
	if failed != 3 || !skipped {
		t.Errorf("%d failures reported, follow-up round skipped: %v", failed, skipped)
	}
	if f, ok := errors.AsType[*Failure](noSearch("no search answered", d.searchErr)); !ok || len(f.Fix) != 1 || !strings.Contains(f.Fix[0], "nstall a web engine in degoog") {
		t.Errorf("failure = %+v", f)
	}
}

// switchingPlanner's search moves to another engine while it plans.
type switchingPlanner struct {
	*fakeAssistant
	say func(string)
}

func (s *switchingPlanner) SetSwitch(f func(string)) { s.say = f }

func (s *switchingPlanner) Plan(ctx context.Context, q string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	s.say("searxng rate-limited · searching with degoog")
	return s.fakeAssistant.Plan(ctx, q, b, r)
}

// A switch the planner's search made was a passing status. It is a row of the
// run's activity from the moment it happens, one event on the stream.
func TestSwitchWhilePlanningIsInTheActivity(t *testing.T) {
	var out bytes.Buffer
	if _, err := Run(context.Background(), Options{Question: "How do fjords form?", Assistant: &switchingPlanner{fakeAssistant: &fakeAssistant{}},
		PlanOnly: true, JSONL: true, Stdout: &out, Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	const line = "searxng rate-limited · searching with degoog"
	if strings.Count(out.String(), line) != 1 || strings.Index(out.String(), line) > strings.Index(out.String(), `"type":"plan"`) ||
		!strings.Contains(out.String(), `"phase":"Plan"`) {
		t.Errorf("stream:\n%s", out.String())
	}
	r := NewRenderer(io.Discard, Theme{})
	r.plain, r.width, r.rows = false, 120, 24
	a := &switchingPlanner{fakeAssistant: &fakeAssistant{}}
	wireSwitch(a, &MultiSink{Sinks: []Sink{r}})
	a.say(line)
	r.Emit(Event{Type: PlanReady, Plan: newTestPlan("quick", refusedTopics)})
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
	r.ToggleActivity()
	if frame := strings.Join(r.frameLines(), "\n"); strings.Count(frame, line) != 1 {
		t.Errorf("the live frame's activity:\n%s", frame)
	}
}

// A saved source names the search engine that found it; a run from before
// that was kept, or with one engine, says nothing.
func TestCitationsKeepTheSearchEngine(t *testing.T) {
	cits := citations(&agent.ResearchResult{Findings: []agent.Finding{
		{URL: "https://a.example/1", Reader: "direct/3", SearchEngine: "degoog"}, {URL: "https://b.example/1"}}}, "")
	raw, err := json.Marshal(cits)
	if err != nil || strings.Count(string(raw), "search_engine") != 1 || cits[0].SearchEngine != "degoog" {
		t.Errorf("%s, %v", raw, err)
	}
	m := &Meta{Citations: cits}
	if fs := m.savedFindings(); fs[0].SearchEngine != "degoog" || fs[1].SearchEngine != "" {
		t.Errorf("read back: %+v", fs)
	}
}

// unsetPlanner's search ends on a setting to fix, in the clarifying check or
// in the planner.
type unsetPlanner struct {
	*fakeAssistant
	err     error
	clarify bool
}

func (u *unsetPlanner) Clarify(ctx context.Context, q string) ([]agent.Question, error) {
	if u.clarify {
		return nil, u.err
	}
	return u.fakeAssistant.Clarify(ctx, q)
}

func (u *unsetPlanner) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{}, u.err
}

// A run whose planning a search setting stops says what to fix, and is not
// planned without the check when the check met it first.
func TestSettingFailureStopsThePlanning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[],"engineTimings":[]}`))
	}))
	t.Cleanup(srv.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{Engine: "degoog", DegoogURL: srv.URL, Fallback: "searxng", SearXNGURL: srv.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, setting := st.Leads(context.Background(), "q", 3)
	for name, o := range map[string]Options{
		"plan":         {PlanOnly: true},
		"clarify only": {ClarifyOnly: true, Clarify: true},
	} {
		var warned bytes.Buffer
		o.Question, o.Assistant = "How do fjords form?", &unsetPlanner{fakeAssistant: &fakeAssistant{}, err: setting, clarify: o.Clarify}
		o.JSONL, o.Stdout, o.Stderr = true, io.Discard, &warned
		_, err := Run(context.Background(), o)
		f, ok := errors.AsType[*Failure](err)
		if !ok || !strings.Contains(err.Error(), "no web engine is installed") || len(f.Fix) != 1 || !strings.Contains(f.Fix[0], "nstall a web engine in degoog") || warned.Len() != 0 {
			t.Errorf("%s: %v; stderr %q", name, err, warned.String())
		}
	}
}

// The limit line under the tree names the engine it is about: after a switch
// it read as a pause of the engine that was answering.
func TestLimitLineNamesTheEngineAfterASwitch(t *testing.T) {
	r := NewRenderer(io.Discard, Theme{})
	r.plain, r.width, r.rows = false, 120, 24
	r.Emit(Event{Type: PlanReady, Plan: newTestPlan("quick", refusedTopics)})
	r.Emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})
	r.Emit(ThrottleEvent(agent.Throttle{Resource: "search", Engine: "searxng", From: 3, To: 2, Reason: "rate-limited", RetryAfterMS: 60000}))
	r.Emit(Event{Type: Info, Phase: "Research", Detail: "searxng rate-limited · searching with degoog"})
	const line = "⇣ searxng searches: 2 at once, down from 3 (rate-limited; pausing 1m)"
	if frame := strings.Join(r.frameLines(), "\n"); !strings.Contains(frame, line) {
		t.Errorf("no %q in:\n%s", line, frame)
	}
}

// An analysis with zero claims and zero conclusions used to keep the model's
// own confidence ("medium" or "high") and save a complete report without
// saying nothing was checked.
func TestZeroClaimAnalysisLowersConfidenceAndNotesUnchecked(t *testing.T) {
	for _, tc := range []struct {
		name           string
		analysis       *agent.Analysis
		proseChecked   bool
		wantIncomplete bool
	}{
		{
			name:     "prose analysis without claims at medium confidence",
			analysis: &agent.Analysis{Answer: "Sodium-ion cells operate down to -20 C.", Confidence: "medium"},
		},
		{
			name:     "prose analysis without claims at high confidence",
			analysis: &agent.Analysis{Answer: "Sodium-ion cells operate down to -20 C.", Confidence: "high"},
		},
		{
			name:         "prose analysis with supported fallback prose verdict",
			analysis:     &agent.Analysis{Answer: "Sodium-ion cells operate down to -20 C.", Confidence: "high"},
			proseChecked: true,
		},
		{
			name:           "empty malformed analysis at medium confidence",
			analysis:       &agent.Analysis{Confidence: "medium"},
			wantIncomplete: true,
		},
		{
			name:           "raw JSON malformed analysis at high confidence",
			analysis:       &agent.Analysis{Answer: `{"/": "placeholder"}`, Confidence: "high"},
			wantIncomplete: true,
		},
		{
			name:           "raw JSON malformed analysis with supported fallback prose verdict",
			analysis:       &agent.Analysis{Answer: `{"text": "Sodium-ion cells operate down to -20 C."}`, Confidence: "high"},
			proseChecked:   true,
			wantIncomplete: true,
		},
		{
			name: "conclusion without claims",
			analysis: &agent.Analysis{
				Confidence:  "high",
				Conclusions: []agent.Recommendation{{Statement: "Sodium-ion cells operate down to -20 C."}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertZeroClaimRun(t, tc.analysis, tc.proseChecked, tc.wantIncomplete)
			assertZeroClaimPartial(t, tc.analysis, tc.proseChecked, tc.wantIncomplete)
		})
	}
}

type zeroClaimAssistant struct {
	*scriptedAnalyzer
	proseChecked bool
}

func (z *zeroClaimAssistant) ResearchDetail(ctx context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	u := "https://example.com/x?q=" + url.QueryEscape(query)
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: query, Title: "Finding", Content: "Sodium-ion cells operate down to -20 C.", URL: u, Status: "ok"}},
		Signals:  []agent.SourceSignal{{URL: u, Domain: "example.com", Status: "ok"}},
	}, nil
}

func (z *zeroClaimAssistant) FactCheck(context.Context, string) (*agent.FactCheckResult, error) {
	if !z.proseChecked {
		return &agent.FactCheckResult{}, nil
	}
	return &agent.FactCheckResult{Verdicts: []agent.Verdict{{
		ID:       "p1",
		Claim:    "Sodium-ion cells operate down to -20 C.",
		Status:   statusSupported,
		Reason:   "supported by finding 1",
		Evidence: []agent.Evidence{{Source: "1", Quote: "Sodium-ion cells operate down to -20 C."}},
	}}}, nil
}

func assertZeroClaimRun(t *testing.T, analysis *agent.Analysis, proseChecked, wantIncomplete bool) {
	t.Helper()
	sa := &scriptedAnalyzer{
		fakeAssistant: &fakeAssistant{summary: "## Answer\n\nModel prose answer.\n\n## Details\n\nMore text."},
		answers:       []*agent.Analysis{analysis},
	}
	res, err := NewDriver(&zeroClaimAssistant{scriptedAnalyzer: sa, proseChecked: proseChecked}, &MultiSink{}, nil, 1).
		Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Sodium-ion cells"}}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Confidence != "low" {
		t.Errorf("finished confidence = %q, want low", res.Summary.Confidence)
	}
	assertZeroClaimReportNotice(t, "finished", res.Summary.Report, proseChecked)
	if proseChecked && (res.FactCheck == nil || len(res.FactCheck.Verified) != 1 || !res.FactCheck.Verified[0].Verified) {
		t.Errorf("supported prose verdict was not retained: %+v", res.FactCheck)
	}
	if !wantIncomplete {
		if res.Error != "" {
			t.Errorf("run error = %q, want none", res.Error)
		}
		return
	}
	assertZeroClaimIncompleteError(t, res.Error, proseChecked)
	if !strings.Contains(res.Summary.Report, englishLabels["no_conclusion"]) || strings.Contains(res.Summary.Report, "Model prose answer.") {
		t.Errorf("malformed finished report did not replace Answer with no_conclusion:\n%s", res.Summary.Report)
	}

	// Headingless or subsection-only (###) summarizer prose on a malformed
	// analysis must not sit inside the program-written ## Answer section.
	for _, reply := range []string{
		"Unchecked headingless summarizer prose.",
		"### Details\n\nUnchecked subsection prose.",
	} {
		saPlain := &scriptedAnalyzer{
			fakeAssistant: &fakeAssistant{summary: reply},
			answers:       []*agent.Analysis{analysis},
		}
		plainRes, err := NewDriver(&zeroClaimAssistant{scriptedAnalyzer: saPlain, proseChecked: proseChecked}, &MultiSink{}, nil, 1).
			Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Sodium-ion cells"}}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plainRes.Summary.Report, englishLabels["no_conclusion"]) || strings.Contains(plainRes.Summary.Report, "Unchecked") {
			t.Errorf("malformed finished report kept unchecked prose (%q) under ## Answer:\n%s", reply, plainRes.Summary.Report)
		}
	}
}

func assertZeroClaimPartial(t *testing.T, analysis *agent.Analysis, proseChecked, wantIncomplete bool) {
	t.Helper()
	var fc *agent.FactCheckResult
	if proseChecked {
		fc = &agent.FactCheckResult{Verified: []agent.VerifiedClaim{{Claim: "Sodium-ion cells operate down to -20 C.", Verified: true}}}
	} else {
		fc = &agent.FactCheckResult{}
	}
	d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
	part, err := d.partial(context.Background(), newTestPlan("quick", nil), nil, analysis, fc, nil, reportFailed, errors.New("500"))
	if err != nil {
		t.Fatal(err)
	}
	if part.Summary.Confidence != "low" {
		t.Errorf("partial confidence = %q, want low", part.Summary.Confidence)
	}
	assertZeroClaimReportNotice(t, "partial", part.Summary.Report, proseChecked)
	if wantIncomplete {
		assertZeroClaimIncompleteError(t, part.Error, proseChecked)
		if strings.Contains(part.Summary.Report, `{"/": "placeholder"}`) {
			t.Errorf("partial report echoed raw JSON placeholder:\n%s", part.Summary.Report)
		}
		if !strings.Contains(part.Summary.Report, englishLabels["no_conclusion"]) {
			t.Errorf("malformed partial report lacks no_conclusion answer:\n%s", part.Summary.Report)
		}
	}
}

func assertZeroClaimIncompleteError(t *testing.T, errMsg string, proseChecked bool) {
	t.Helper()
	wantSub := "nothing was fact-checked"
	if proseChecked {
		wantSub = "fallback prose verdicts ran"
	}
	if !strings.Contains(errMsg, incompletePrefix) || !strings.Contains(errMsg, wantSub) {
		t.Errorf("error = %q, want %q and %q", errMsg, incompletePrefix, wantSub)
	}
}

func assertZeroClaimReportNotice(t *testing.T, kind, report string, proseChecked bool) {
	t.Helper()
	if proseChecked {
		if !strings.Contains(report, "fallback prose verdicts ran") || strings.Contains(strings.ToLower(report), "nothing was fact-checked") {
			t.Errorf("%s report did not distinguish prose-checked fallback:\n%s", kind, report)
		}
		return
	}
	if !strings.Contains(strings.ToLower(report), "nothing was fact-checked") {
		t.Errorf("%s report does not say nothing was checked:\n%s", kind, report)
	}
}

type parsedFactCheckAssistant struct {
	*scriptedAnalyzer
	real agent.Assistant
}

func (p *parsedFactCheckAssistant) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	return p.real.FactCheck(ctx, claims)
}

// checkerReplying is the real assistant on a provider whose every answer is
// reply, so a test's checker reply goes through the shipped parser.
func checkerReplying(t *testing.T, reply string) agent.Assistant {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}]}`, b)
	}))
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// Unparseable checker prose is stored in Unverified by parseFactCheck, so
// finished and partial reports must distinguish it from parsed legacy verdicts
// and say nothing was fact-checked.
func TestUnparseableFactCheckProseSaysNothingChecked(t *testing.T) {
	for _, tc := range []struct {
		name         string
		checkerReply string
		proseChecked bool
	}{
		{
			name:         "unparseable prose reply via parser",
			checkerReply: "I could not verify these claims in JSON.",
			proseChecked: false,
		},
		{
			name:         "parsed legacy unverified JSON via parser",
			checkerReply: `{"verified":[],"unverified":["unverified prose claim"]}`,
			proseChecked: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			real := checkerReplying(t, tc.checkerReply)
			analysis := &agent.Analysis{Answer: "Sodium-ion cells operate down to -20 C.", Confidence: "high"}
			sa := &scriptedAnalyzer{
				fakeAssistant: &fakeAssistant{summary: "Summary prose."},
				answers:       []*agent.Analysis{analysis},
			}
			res, err := NewDriver(&parsedFactCheckAssistant{scriptedAnalyzer: sa, real: real}, &MultiSink{}, nil, 1).
				Run(context.Background(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Sodium-ion cells"}}))
			if err != nil {
				t.Fatal(err)
			}
			if res.FactCheck == nil || res.FactCheck.Raw == tc.proseChecked {
				t.Fatalf("FactCheck.Raw = %v, want %v", res.FactCheck, !tc.proseChecked)
			}
			if res.Summary.Confidence != "low" {
				t.Errorf("finished confidence = %q, want low", res.Summary.Confidence)
			}
			assertZeroClaimReportNotice(t, "finished", res.Summary.Report, tc.proseChecked)

			d := NewDriver(&fakeAssistant{}, &MultiSink{}, nil, 1)
			part, err := d.partial(context.Background(), newTestPlan("quick", nil), nil, analysis, res.FactCheck, nil, reportFailed, errors.New("500"))
			if err != nil {
				t.Fatal(err)
			}
			if part.Summary.Confidence != "low" {
				t.Errorf("partial confidence = %q, want low", part.Summary.Confidence)
			}
			assertZeroClaimReportNotice(t, "partial", part.Summary.Report, tc.proseChecked)
		})
	}
}

// proseCheckAssistant answers the research with one finding of the given
// status, the analysis with prose and the fact-check through the real parser,
// and records the report prompt.
type proseCheckAssistant struct {
	reportWriter
	real   agent.Assistant
	status string
}

func (p *proseCheckAssistant) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	const u = "https://example.com/ice"
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: query, Title: "Ice", Content: "Ice floats on liquid water.", URL: u, Status: p.status}},
		Signals:  []agent.SourceSignal{{URL: u, Domain: "example.com", Status: p.status}},
	}, nil
}

func (p *proseCheckAssistant) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "Ice floats.", Confidence: "high"}, nil
}

func (p *proseCheckAssistant) FactCheck(ctx context.Context, claims string) (*agent.FactCheckResult, error) {
	return p.real.FactCheck(ctx, claims)
}

// A checker that answered prose in the older list shape, a boolean and free
// text, skipped the quote check: "source 1" was enough for the report writer
// to be told the claim was verified, even in a run that fetched no page.
func TestUnquotedProseVerdictIsNotVerifiedForTheReport(t *testing.T) {
	const verified, unverified = "- verified: Ice floats", "- unverified: Ice floats"
	for _, tc := range []struct {
		name, reply, status, want string
		// kept is what the run must still record of the checker's reply.
		kept string
	}{
		{"source number only", `{"verified":[{"claim":"Ice floats","verified":true,"evidence":"source 1"}]}`, "ok", unverified, "called it verified but quoted no passage; its evidence: source 1"},
		{"empty evidence", `{"verified":[{"claim":"Ice floats","verified":true,"evidence":""}]}`, "ok", unverified, "called it verified but quoted no passage"},
		{"no page retrieved", `{"verified":[{"claim":"Ice floats","verified":true,"evidence":"source 1"}]}`, "unverified", unverified, "its evidence: source 1"},
		{"older negative", `{"verified":[{"claim":"Ice floats","verified":false,"evidence":"no source says so"}]}`, "ok", unverified + " (no source says so)", "no source says so"},
		{"structured with its quote", `{"verdicts":[{"id":"p1","claim":"Ice floats","status":"supported","reason":"stated","evidence":[{"source":"1","quote":"Ice floats on liquid water."}]}]}`, "ok", verified, "stated"},
		{"structured with an invented quote", `{"verdicts":[{"id":"p1","claim":"Ice floats","status":"supported","reason":"stated","evidence":[{"source":"1","quote":"Ice never sinks."}]}]}`, "ok", unverified, "quote_not_located: stated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &proseCheckAssistant{real: checkerReplying(t, tc.reply), status: tc.status}
			res, err := NewDriver(p, &MultiSink{}, nil, 1).
				Run(t.Context(), newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Ice"}}))
			if err != nil {
				t.Fatal(err)
			}
			prompt := unmarked.Replace(p.prompt)
			if !strings.Contains(prompt, tc.want) {
				t.Errorf("report prompt lacks %q:\n%s", tc.want, p.prompt)
			}
			if tc.want != verified && strings.Contains(prompt, verified) {
				t.Errorf("report prompt calls the claim verified:\n%s", p.prompt)
			}
			saved, err := json.Marshal(res.FactCheck)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(saved), tc.kept) {
				t.Errorf("the run does not record %q: %s", tc.kept, saved)
			}
		})
	}
}

// A run saved before that check has the claim listed as verified, and writing
// its report again told the report writer so.
func TestReshapeDoesNotVouchForUnquotedProseVerdicts(t *testing.T) {
	path, m := reshapeRun(t, func(m *Meta) {
		m.Analysis = &agent.Analysis{Answer: "Ice floats."}
		m.FactCheck = &agent.FactCheckResult{Verified: []agent.VerifiedClaim{{Claim: "Ice floats", Verified: true, Evidence: "source 1"}}}
		m.Passages = nil
	})
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nIt floats."}}
	got, _ := reshapeTo(t, w, path, m, ReportSpec{Format: "brief"})
	if p := unmarked.Replace(w.prompt); strings.Contains(p, "- verified: Ice floats") || !strings.Contains(p, "- unverified: Ice floats") {
		t.Errorf("report prompt calls an unquoted claim verified:\n%s", w.prompt)
	}
	if v := got.FactCheck.Verified; len(v) != 1 || v[0].Verified || !strings.Contains(v[0].Evidence, "source 1") {
		t.Errorf("new run records %+v, want the claim unverified with the checker's evidence", v)
	}
	if !m.FactCheck.Verified[0].Verified {
		t.Error("the saved run's own fact-check was changed")
	}
}

// Bug 1 (B2-Q1 c1): an exact quote immediately after a Markdown image with no
// space was rejected because linkLabels glued the image alt text onto the start
// of the quote ("cheeseburger26"), breaking isEdge.
func TestLocateAcceptsQuoteImmediatelyAfterMarkdownImage(t *testing.T) {
	page := `Lead text. ![Woman eating a cheeseburger](https://www.emro.who.int/images/woman_eating_a_cheeseburger.jpg "Woman_eating_a_cheeseburger")26 October 2015 -- The International Agency for Research on Cancer (IARC) reviewed more than 800 articles.`
	p := newPageText(page)
	q := "26 October 2015 -- The International Agency for Research on Cancer (IARC) reviewed more than 800 articles."
	if !p.locate(q) {
		t.Fatalf("exact quote immediately after Markdown image was rejected")
	}
	// Controls: cut digits must still be rejected, and a normal inline link
	// must NOT split a number ("100" across [1](url)00).
	if p.locate("6 October 2015 -- The International Agency") {
		t.Error("control: quote cutting the leading digit of 26 was wrongly accepted")
	}
	linkNum := newPageText("Costs [1](https://example.org/p)00 dollars.")
	if linkNum.locate("Costs 1") || linkNum.locate("00 dollars") {
		t.Error("control: normal inline link split a number boundary")
	}
}

// Bug 7 (Q7 c2): inline HTML markup such as <sup>®</sup> kept "Microsoft®"
// from matching "Microsoft<sup>®</sup>" in PDF/HTML extracts. Stripping inline
// HTML must still preserve script-number safety so 10<sup>6</sup> never matches "106".
func TestLocateIgnoresInlineHTMLMarkupWithoutBreakingScripts(t *testing.T) {
	page := `Microsoft<sup>®</sup> revealed at a conference in 2019 that from 2006 to 2018 70 percent of their vulnerabilities were due to memory safety issues. <em>Important</em> <b>finding</b>: 10<sup>6</sup> samples in 2020<sup>1</sup> emitted CO<sub>2</sub>.`
	p := newPageText(page)
	if !p.locate("Microsoft® revealed at a conference in 2019 that from 2006 to 2018 70 percent of their vulnerabilities were due to memory safety issues.") {
		t.Error("quote matching Microsoft<sup>®</sup> as Microsoft® was rejected")
	}
	if !p.locate("Important finding") {
		t.Error("quote across inline <em>/<b> markup was rejected")
	}
	// Controls: numeric superscripts/subscripts and wrong figures must still be rejected.
	for _, bad := range []string{
		"106 samples",
		"10 samples",
		"20201 emitted",
		"emitted CO.",
		"Microsoft® revealed at a conference in 2020",
	} {
		if p.locate(bad) {
			t.Errorf("control: bad quote %q was wrongly accepted", bad)
		}
	}
}

// Bug 2 (B2-Q2 c19): the cross-source sweep saw only a 5 KB excerpt of a saved
// page that the claim already cited and marked the supported claim contradicted
// without any cross-source quote. The guard relies strictly on the located
// quotes (requiring a located quote from another page than the supported
// verdict's own located pages), never on English words in Reason.
func TestSweepDoesNotContradictBasedOnAbsenceFromExcerpt(t *testing.T) {
	const whoURL = "https://www.who.int/europe/news/item/alcohol"
	page := "Around half of all alcohol-attributable cancers in the WHO European Region are caused by light and moderate alcohol consumption.\n\n" +
		strings.Repeat("Background context paragraph about European public health guidance.\n\n", 80) +
		"The original press release was updated on 17 September 2026 to clarify wording."
	findings := []agent.Finding{{URL: whoURL, Title: "WHO Europe", Content: page, Status: "ok"}}
	pages := fetchedPages(findings)

	fc := &agent.FactCheckResult{
		Verdicts: []agent.Verdict{{
			ID: "c19", Status: statusSupported, Reason: "verbatim in WHO Europe",
			Evidence: []agent.Evidence{{Source: whoURL, Quote: "Around half of all alcohol-attributable cancers in the WHO European Region are caused by light and moderate alcohol consumption."}},
		}},
		SweepVerdicts: []agent.Verdict{{
			ID: "c19", Status: statusContradicted,
			// Intentionally carries no English absence keywords: the rule must
			// decide from the located quotes, not from wording in Reason.
			Reason:   "actualizacion de 2026",
			Evidence: []agent.Evidence{{Source: whoURL, Quote: "The original press release was updated on 17 September 2026 to clarify wording."}},
		}},
	}
	if applied := applySweepContradictions(&agent.Analysis{}, fc, findings, pages); applied != 0 || fc.Verdicts[0].Status != statusSupported {
		t.Fatalf("same-page sweep override changed supported claim: applied=%d status=%s", applied, fc.Verdicts[0].Status)
	}
	prompt := contradictionSweepPrompt("Claims:\n  - c19\n", "  1. WHO (https://who.example)\n    text …[truncated]\n")
	if !strings.Contains(strings.ToLower(prompt), "excerpt") || !strings.Contains(strings.ToLower(prompt), "absent") {
		t.Errorf("contradictionSweepPrompt does not warn against treating text absent from an excerpt as a contradiction:\n%s", prompt)
	}

	// Control: a genuine cross-source contradiction with a located quote from
	// another page MUST still override supported -> contradicted.
	const otherURL = "https://official.example/docs"
	findings2 := []agent.Finding{
		{URL: whoURL, Content: "Default buffer size is 128MB.", Status: "ok"},
		{URL: otherURL, Content: "As of release 2.0, the default buffer size is 64MB, not 128MB.", Status: "ok"},
	}
	fc2 := &agent.FactCheckResult{
		Verdicts: []agent.Verdict{{
			ID: "c1", Status: statusSupported, Reason: "stated",
			Evidence: []agent.Evidence{{Source: whoURL, Quote: "Default buffer size is 128MB."}},
		}},
		SweepVerdicts: []agent.Verdict{{
			ID: "c1", Status: statusContradicted,
			Reason:   "Official release 2.0 documentation explicitly states the default is 64MB, not 128MB.",
			Evidence: []agent.Evidence{{Source: otherURL, Quote: "As of release 2.0, the default buffer size is 64MB, not 128MB."}},
		}},
	}
	if applied := applySweepContradictions(&agent.Analysis{}, fc2, findings2, fetchedPages(findings2)); applied != 1 || fc2.Verdicts[0].Status != statusContradicted {
		t.Fatalf("control: genuine cross-source contradiction sweep override failed: applied=%d status=%s", applied, fc2.Verdicts[0].Status)
	}
}

// Bug 3 (B2-Q1 k1, B2-Q8 k2 and k4): blocking a conclusion whose rewrite also
// failed silently dropped that part of the question and its supported facts
// from Answer, and repairPrompt did not explicitly preserve primary source
// attributions and cited prerequisites.
func TestBlockedConclusionNamesUnansweredPartAndKeepsSupportedFacts(t *testing.T) {
	a := &agent.Analysis{
		Question: "What is SQLite's default journal mode, default foreign key enforcement, and default page size?",
		Claims: []agent.Claim{
			{ID: "c1", Option: "SQLite", Criterion: "default journal mode", Text: "SQLite defaults to journal_mode=DELETE.", Status: statusSupported},
			{ID: "c4", Option: "SQLite", Criterion: "default foreign key enforcement", Text: "In a library compiled with foreign key support and default options, foreign key enforcement is disabled by default.", Status: statusSupported},
			{ID: "c6", Option: "SQLite", Criterion: "compile-time foreign key default", Text: "Setting SQLITE_DEFAULT_FOREIGN_KEYS=1 enables foreign key enforcement by default.", Status: statusSupported},
			{ID: "c7", Option: "SQLite", Criterion: "run-time foreign key control", Text: "Connections can always toggle foreign keys at run time.", Status: statusPartial},
			{ID: "c8", Option: "SQLite", Criterion: "default page size", Text: "Default page size is 4096 bytes.", Status: statusSupported},
		},
		Conclusions: []agent.Recommendation{
			{Statement: "SQLite defaults to journal_mode=DELETE.", Claims: []string{"c1"}},
			{Statement: "Foreign key enforcement is disabled by default and can always be toggled.", Claims: []string{"c4", "c6", "c7"}, Failed: []string{"c7"}, Blocked: "c7 partial"},
			{Statement: "Default page size is 4096 bytes.", Claims: []string{"c8"}},
			{Revises: "k2", Statement: "Foreign key enforcement is disabled by default.", Claims: []string{"c4", "c6"}, Blocked: "it does not follow from its claims: omits compiled with foreign key support"},
		},
	}
	got := renderAnswer(a)
	if !strings.Contains(got, "run-time foreign key control") {
		t.Errorf("Answer did not name the unanswered part under Not confirmed:\n%s", got)
	}
	if !strings.Contains(got, "foreign key enforcement is disabled by default") || !strings.Contains(got, "SQLITE_DEFAULT_FOREIGN_KEYS=1") {
		t.Errorf("Answer dropped supported facts c4/c6 for the blocked conclusion:\n%s", got)
	}
	// Controls: partial claim c7 and blocked wording must NOT appear in Answer.
	if strings.Contains(got, "always toggle") || strings.Contains(got, "always be toggled") {
		t.Errorf("control: partial/blocked wording leaked into Answer:\n%s", got)
	}
	// Also verify repairPrompt instructs preserving primary source attribution and cited prerequisites.
	rp := repairPrompt(a.Question, a)
	if !strings.Contains(strings.ToLower(rp), "attribution") || !strings.Contains(strings.ToLower(rp), "prerequisite") {
		t.Errorf("repairPrompt missing primary-attribution / prerequisite guidance:\n%s", rp)
	}
}

// Bug 4 (B2-Q2 c1, c2, c12): true paper titles present in a fetched/snippet
// finding's Title metadata were rejected because fetchedPages indexed only body
// text and fact_checker_instructions forbade citing page titles.
func TestLocateMatchesRecordedPageTitleMetadata(t *testing.T) {
	const lancetURL = "https://www.thelancet.com/journals/lancet/article/PIIS0140-6736(18)31571-X/fulltext"
	const unretrievedURL = "https://unfetched.example/paper"
	findings := []agent.Finding{
		{
			URL:     lancetURL,
			Title:   "No level of alcohol consumption improves health - The Lancet",
			Content: "The GBD 2016 Alcohol Collaborators clearly demonstrate the substantial global burden of alcohol.",
			Status:  "degraded",
		},
		{
			URL:     unretrievedURL,
			Title:   "Invented Model Memory Title",
			Content: "Unretrieved memory note.",
			Status:  "unverified",
		},
	}
	pages := fetchedPages(findings)
	if !quotesLocated([]agent.Evidence{{Source: lancetURL, Quote: "No level of alcohol consumption improves health"}}, findings, pages) {
		t.Error("true title in fetched finding metadata was rejected by quotesLocated")
	}
	// Controls:
	// 1. A fabricated/wrong title must still be rejected.
	if quotesLocated([]agent.Evidence{{Source: lancetURL, Quote: "Moderate alcohol consumption improves health"}}, findings, pages) {
		t.Error("control: fabricated title was wrongly accepted")
	}
	// 2. An unretrieved finding's title must NEVER be indexed into fetchedPages.
	if quotesLocated([]agent.Evidence{{Source: unretrievedURL, Quote: "Invented Model Memory Title"}}, findings, pages) {
		t.Error("control: unretrieved finding title was wrongly accepted")
	}
	// 3. A substantive body claim absent from both title and body must still be rejected.
	if quotesLocated([]agent.Evidence{{Source: lancetURL, Quote: "Alcohol reduced mortality by 30 percent across 195 countries"}}, findings, pages) {
		t.Error("control: unsupported body claim was wrongly accepted")
	}
}

// Bug 5 (B2-Q1 c2): checker instructions must recognize mathematically
// equivalent relative-risk forms (18% increase <-> RR 1.18) while explicitly
// rejecting non-equivalent conversions (18% relative != 18 percentage points).
func TestCheckerInstructionsCoverEquivalentFiguresAndControls(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "agent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "1.18") || !strings.Contains(strings.ToLower(s), "percentage point") {
		t.Error("config/agent.yaml fact_checker_instructions missing equivalent relative-risk rule and percentage-point non-equivalence control")
	}
}

// Bug 8 (B1-Q1 c11, c12): claims ended up unsourced (sources: null) when the
// analyzer omitted a tracking query parameter (?srsltid=...) or relied on refs
// ("3.18") pointing to a fetched finding.
func TestCheckAnalysisResolvesSourcesFromRefsAndStrippedTracking(t *testing.T) {
	const trackedURL = "https://nysba.org/bar-exam-article/?srsltid=AY6E961QPZ-2h68050Stq-1agxr0"
	const cleanURL = "https://nysba.org/bar-exam-article/"
	const id1URL = "https://papers.example/view?id=111"
	const id2URL = "https://papers.example/view?id=222"
	findings := []agent.Finding{
		{URL: id1URL, Content: "Paper 111 content.", Status: "ok"},
		{URL: trackedURL, Content: "February test takers are mostly repeat takers.", Status: "ok"},
		{URL: "https://unfetched.example/miss", Content: "Memory fallback.", Status: "unverified"},
	}
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Text: "Stripped tracking param.", Sources: []string{cleanURL}},
			{ID: "c2", Text: "Refs only to fetched finding 2.", Sources: nil, Refs: []string{"2.18"}},
			// Controls that MUST stay unsourced:
			{ID: "c3", Text: "No sources and no refs.", Sources: nil, Refs: nil},
			{ID: "c4", Text: "Out-of-range ref.", Sources: nil, Refs: []string{"99.1"}},
			{ID: "c5", Text: "Ref to unfetched finding 3.", Sources: nil, Refs: []string{"3.1"}},
			{ID: "c6", Text: "Different functional query param.", Sources: []string{id2URL}},
		},
	}
	checkAnalysis(a, findings)
	if len(a.Claims[0].Sources) != 1 || a.Claims[0].Sources[0] != trackedURL || a.Claims[0].Status == statusUnsourced {
		t.Errorf("c1 (stripped srsltid) = sources:%v status:%q, want %q", a.Claims[0].Sources, a.Claims[0].Status, trackedURL)
	}
	if len(a.Claims[1].Sources) != 1 || a.Claims[1].Sources[0] != trackedURL || a.Claims[1].Status == statusUnsourced {
		t.Errorf("c2 (refs 2.18) = sources:%v status:%q, want %q", a.Claims[1].Sources, a.Claims[1].Status, trackedURL)
	}
	for _, idx := range []int{2, 3, 4, 5} {
		c := a.Claims[idx]
		if c.Status != statusUnsourced || len(c.Sources) != 0 {
			t.Errorf("control %s: got status=%q sources=%v, want unsourced with no sources", c.ID, c.Status, c.Sources)
		}
	}
	// Also verify quotesLocated accepts the clean URL when the stored page has ?srsltid=...
	pages := fetchedPages(findings)
	if !quotesLocated([]agent.Evidence{{Source: cleanURL, Quote: "February test takers are mostly repeat takers."}}, findings, pages) {
		t.Error("quotesLocated rejected clean URL matching fetched ?srsltid= finding")
	}
}

// Bug 10 (Q10 k2, B2-Q2 k3): a true conclusion blocked only because it omitted
// an already-supported claim in the same run should attach that supported claim
// and re-check before blocking. A non-supported claim must NEVER be added, and
// a conclusion whose re-check still returns follows=false must stay blocked
// with its original claims restored.
func TestRecoverMissingPremisesAttachesOnlySupportedClaims(t *testing.T) {
	t.Run("attaches supported missing premise and approves on recheck", func(t *testing.T) {
		a := &agent.Analysis{
			Question: "Did the license change make Terraform 1.5 non-open-source?",
			Claims: []agent.Claim{
				{ID: "c1", Text: "Terraform used the open-source Mozilla Public License version 2.0 prior to August 10, 2023.", Status: statusSupported},
				{ID: "c4", Text: "The LICENSE file at tag v1.5.0 is the Mozilla Public License, version 2.0.", Status: statusSupported},
				{ID: "c7", Text: "Terraform v1.5.0 was released on June 12, 2023.", Status: statusSupported},
			},
			Conclusions: []agent.Recommendation{{
				Statement: "Terraform v1.5.0, released June 12, 2023, ships the Mozilla Public License, version 2.0 — the open-source license it had before the change.",
				Claims:    []string{"c4", "c7"},
				Blocked:   followPrefix + "premises c4 and c7 do not state that MPL 2.0 was the open-source license before the change.",
			}},
		}
		fc := &agent.FactCheckResult{
			Inferences: []agent.Inference{{ID: "k1", Follows: false, Reason: "missing premise on open-source license before the change"}},
		}
		asst := &premiseRecheckAssistant{
			reply: func(prompt string) *agent.FactCheckResult {
				if !strings.Contains(prompt, "premise c1:") {
					t.Errorf("recheck prompt did not attach c1:\n%s", prompt)
				}
				return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: true, Reason: "c1, c4 and c7 establish it"}}}
			},
		}
		d := NewDriver(asst, &MultiSink{}, nil, 1)
		if !d.recoverMissingPremises(t.Context(), a, fc) {
			t.Fatal("recoverMissingPremises returned false, want true")
		}
		if a.Conclusions[0].Blocked != "" {
			t.Errorf("k1 stayed blocked: %q", a.Conclusions[0].Blocked)
		}
		if !slices.Contains(a.Conclusions[0].Claims, "c1") {
			t.Errorf("k1 claims = %v, want c1 added", a.Conclusions[0].Claims)
		}
	})

	t.Run("control: never attaches a non-supported claim", func(t *testing.T) {
		for _, badStatus := range []string{statusPartial, statusInsufficient, statusContradicted, statusDisputed, statusUnsourced} {
			a := &agent.Analysis{
				Claims: []agent.Claim{
					{ID: "c11", Text: "GBD 2020 treats consumption below the TMREL as carrying no attributable burden.", Status: statusSupported},
					{ID: "c15", Text: "WHO stated that evidence cannot indicate a carcinogenic threshold.", Status: statusSupported},
					{ID: "c17", Text: "A WHO official stated that no safe level of alcohol use can be identified.", Status: badStatus},
				},
				Conclusions: []agent.Recommendation{{
					Statement: "Consumption below that level carries no attributable burden, while WHO states no safe level or carcinogenic threshold can be identified.",
					Claims:    []string{"c11", "c15"},
					Blocked:   followPrefix + "missing premise that WHO states no safe level can be identified",
				}},
			}
			fc := &agent.FactCheckResult{}
			called := false
			asst := &premiseRecheckAssistant{reply: func(string) *agent.FactCheckResult {
				called = true
				return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: true}}}
			}}
			d := NewDriver(asst, &MultiSink{}, nil, 1)
			if d.recoverMissingPremises(t.Context(), a, fc) {
				t.Errorf("status %s: recovered using non-supported claim", badStatus)
			}
			if called {
				t.Errorf("status %s: called factCheck despite no supported candidate", badStatus)
			}
			if slices.Contains(a.Conclusions[0].Claims, "c17") || a.Conclusions[0].Blocked == "" {
				t.Errorf("status %s: claims=%v blocked=%q, want c17 excluded and k1 blocked", badStatus, a.Conclusions[0].Claims, a.Conclusions[0].Blocked)
			}
		}
	})

	t.Run("control: failed recheck restores original claims and stays blocked", func(t *testing.T) {
		a := &agent.Analysis{
			Claims: []agent.Claim{
				{ID: "c1", Text: "WHO stated alcohol is a Group 1 carcinogen with no safe level discussed in 2023.", Status: statusSupported},
				{ID: "c2", Text: "A small trial tested 12 participants.", Status: statusSupported},
			},
			Conclusions: []agent.Recommendation{{
				Statement: "WHO proved alcohol causes a 90% drop in lifespan across all populations.",
				Claims:    []string{"c2"},
				Blocked:   followPrefix + "does not establish WHO claim or 90% drop",
			}},
		}
		fc := &agent.FactCheckResult{}
		asst := &premiseRecheckAssistant{reply: func(string) *agent.FactCheckResult {
			return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: false, Reason: "still does not support 90% drop"}}}
		}}
		d := NewDriver(asst, &MultiSink{}, nil, 1)
		if d.recoverMissingPremises(t.Context(), a, fc) {
			t.Fatal("control: approved conclusion after failed recheck")
		}
		if a.Conclusions[0].Blocked == "" {
			t.Error("control: conclusion was unblocked despite follows=false")
		}
		if !slices.Equal(a.Conclusions[0].Claims, []string{"c2"}) {
			t.Errorf("control: claims = %v, want original [c2] restored", a.Conclusions[0].Claims)
		}
	})
}

// Bug 10 control: even when recoverMissingPremises attaches an extra supported
// claim and a misbehaving model replies follows=true, a wrong conclusion
// introducing an unstated figure cannot be approved and reverts its claims.
func TestRecoverMissingPremisesCannotApproveWrongConclusion(t *testing.T) {
	a := &agent.Analysis{
		Question: "What did the study find about alcohol?",
		Claims: []agent.Claim{
			{ID: "c1", Text: "A health agency classified alcohol as a Group 1 carcinogen with no safe level established in 2023.", Status: statusSupported},
			{ID: "c2", Text: "A small trial tested 12 participants.", Status: statusSupported},
		},
		Conclusions: []agent.Recommendation{{
			Statement: "The carcinogen alcohol causes a 90% drop in lifespan across all populations.",
			Claims:    []string{"c2"},
			Blocked:   followPrefix + "does not establish carcinogen link or 90% drop",
		}},
	}
	fc := &agent.FactCheckResult{}
	called := false
	asst := &premiseRecheckAssistant{reply: func(string) *agent.FactCheckResult {
		called = true
		return &agent.FactCheckResult{Inferences: []agent.Inference{{ID: "k1", Follows: true, Reason: "overly lenient model"}}}
	}}
	d := NewDriver(asst, &MultiSink{}, nil, 1)
	if d.recoverMissingPremises(t.Context(), a, fc) {
		t.Fatal("control: wrong conclusion with unstated 90% was approved after attaching c1")
	}
	if !called {
		t.Fatal("expected recheck to be exercised with attached supported claim c1")
	}
	if a.Conclusions[0].Blocked == "" {
		t.Error("control: wrong conclusion was unblocked")
	}
	if !slices.Equal(a.Conclusions[0].Claims, []string{"c2"}) {
		t.Errorf("control: claims = %v, want original [c2] restored", a.Conclusions[0].Claims)
	}
}

// Bug 12 (B1-Q1 c2): a scraper newline after a Markdown link before a closing
// quotation mark turned “[GPT-4 Passes the Bar Exam](url)\n” into
// “GPT-4 Passes the Bar Exam ”, rejecting the verbatim quote.
func TestLocateDropsScraperNewlineBeforeClosingQuoteAfterLink(t *testing.T) {
	page := "Their recently published paper, \u201c[GPT-4 Passes the Bar Exam](https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4389233)\n\u201d quickly caught the national attention. Straight: \"[Plain Title](https://example.org/p)\n\" ends here. Next: By [Alice](https://example.org/a)\n\"Hello\" said she."
	p := newPageText(page)
	if !p.locate("Their recently published paper, \u201cGPT-4 Passes the Bar Exam\u201d quickly caught the national attention.") {
		t.Error("verbatim quote with closing curly quote after linked title was rejected")
	}
	if !p.locate(`Straight: "Plain Title" ends here.`) {
		t.Error("verbatim quote with closing straight quote after linked title was rejected")
	}
	// Controls: an OPENING straight quote after a link must keep its space,
	// and a wrong title must still be rejected.
	if p.locate(`By Alice"Hello"`) {
		t.Error("control: dropped space before opening straight quote after link")
	}
	if !p.locate(`By Alice "Hello" said she.`) {
		t.Error("control: opening straight quote after link no longer matches with space")
	}
	if p.locate("Their recently published paper, \u201cGPT-4 Fails the Bar Exam\u201d quickly caught the national attention.") {
		t.Error("control: wrong title was wrongly accepted")
	}
}

// Scrapers sometimes leave a space between a Markdown link and a following
// opening parenthesis ("[Section 6](url) (1)"), which rejected verbatim quotes
// written as "Section 6(1)".
func TestLocateDropsScraperSpaceBetweenLinkAndOpenParen(t *testing.T) {
	page := "Rules under [Section 6](https://example.test/s6) (1) and [Schedule III](https://example.test/s3) ; see also [Northbridge](https://example.test/nb) (NB) and ![chart](https://example.test/c.png) (fig 1)."
	p := newPageText(page)
	if !p.locate("Rules under Section 6(1) and Schedule III;") {
		t.Error("verbatim quote without space between linked section and (1) was rejected")
	}
	// Normal prose with a space before "(" after a link still matches.
	if !p.locate("see also Northbridge (NB)") {
		t.Error("control: normal prose with space before '(' after a link no longer matches")
	}
	// Markdown image alt text must never glue onto a following "(".
	if p.locate("chart(fig 1)") {
		t.Error("control: image alt text was glued onto following '('")
	}
	// Wrong clause number must still be rejected.
	if p.locate("Rules under Section 6(2) and Schedule III;") {
		t.Error("control: wrong clause number was wrongly accepted")
	}
}

// Item 11 (Option A, Q4 k2): when a blocked conclusion was replaced by an
// approved revision, checkedSummarizePrompt omitted the blocked original so the
// summarizer never learned which unsupported phrasing was removed and repeated
// it in the report body.
func TestCheckedSummarizePromptWarnsAgainstReplacedBlockedWording(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c13", Text: "Three randomized field experiments covered 4,867 developers.", Status: statusSupported},
			{ID: "c14", Text: "The study found a 26.08% increase in completed tasks.", Status: statusSupported},
		},
		Conclusions: []agent.Recommendation{
			{Statement: "The field evidence closest to real work found a 26.08% increase across 4,867 developers.", Claims: []string{"c13", "c14"}, Blocked: followPrefix + "'closest to real work' is an unsupported superlative"},
			{Revises: "k1", Statement: "Three randomized field experiments across 4,867 developers found a 26.08% increase in completed tasks.", Claims: []string{"c13", "c14"}},
		},
	}
	got := checkedSummarizePrompt("Does Copilot speed up real work?", a, &agent.FactCheckResult{}, nil, true)
	if !strings.Contains(got, "Revised out of the answer") || !strings.Contains(got, "closest to real work") {
		t.Errorf("checkedSummarizePrompt did not warn summarizer about replaced blocked wording:\n%s", got)
	}
	if strings.Contains(got, "Not established:") {
		t.Errorf("replaced conclusion should not be listed under unreplaced Not established:\n%s", got)
	}

	// Control: a run with no replaced blocked units must not include the revised-out section,
	// and an unreplaced blocked unit stays under Not established.
	clean := &agent.Analysis{
		Claims:      a.Claims,
		Conclusions: []agent.Recommendation{{Statement: "Three randomized field experiments across 4,867 developers found a 26.08% increase in completed tasks.", Claims: []string{"c13", "c14"}}},
	}
	if p := checkedSummarizePrompt("q", clean, &agent.FactCheckResult{}, nil, true); strings.Contains(p, "Revised out of the answer") {
		t.Errorf("control: clean run included revised-out warning:\n%s", p)
	}
	unreplaced := &agent.Analysis{
		Claims:      a.Claims,
		Conclusions: []agent.Recommendation{a.Conclusions[0]},
	}
	if p := checkedSummarizePrompt("q", unreplaced, &agent.FactCheckResult{}, nil, true); strings.Contains(p, "Revised out of the answer") || !strings.Contains(p, "Not established:") {
		t.Errorf("control: unreplaced block should stay under Not established only:\n%s", p)
	}
}

type premiseRecheckAssistant struct {
	fakeAssistant
	reply func(prompt string) *agent.FactCheckResult
}

func (p *premiseRecheckAssistant) FactCheck(_ context.Context, prompt string) (*agent.FactCheckResult, error) {
	return p.reply(prompt), nil
}

// DRS-395: Markdown blockquote prefixes ("> ") on continuation lines after a
// link left a literal ">" between the link label and the next word, rejecting
// exact verbatim quotes from documentation pages.
func TestLocateStripsBlockquotePrefixesAndLinkContinuationBreaks(t *testing.T) {
	page := "> The compile-time default may be overridden at runtime by the [PRAGMA page\\_size](https://example.org/pragma)\n>  command.\n\n> This macro determines whether enforcement of [foreign key constraints](https://example.org/fk)\n>  is enabled by default.\n\n1.  Adding the OSI-approved [License](https://example.org/lic)\n     as an additional option.\n\nValue check: a > b and \\> 5 stay literal."
	p := newPageText(page)
	for _, q := range []string{
		"The compile-time default may be overridden at runtime by the PRAGMA page_size command.",
		"This macro determines whether enforcement of foreign key constraints is enabled by default.",
		"Adding the OSI-approved License as an additional option.",
		"a > b",
		"> 5 stay literal.",
	} {
		if !p.locate(q) {
			t.Errorf("locate(%q) = false, want true", q)
		}
	}
	// Controls: inline ">" must not vanish, and wrong text must still fail.
	if p.locate("a b and") {
		t.Error("control: inline '>' was wrongly stripped")
	}
	if p.locate("The compile-time default cannot be overridden at runtime by the PRAGMA page_size command.") {
		t.Error("control: contradicted quote was wrongly accepted")
	}
}

// DRS-396: Scraped Markdown sometimes glues a publication date onto "N minute
// read" or a semver onto a following UI heading ("v16.15.0History"), causing
// locate's word-boundary check to reject exact dates and versions.
func TestLocateHandlesGluedMetadataBoundariesWithoutWeakeningNumbers(t *testing.T) {
	page := "March 20, 202416 minute read\n\nMay 01, 20252 minute read\n\nAdded in: v17.5.0, v16.15.0History\n\nLimits: 106 items, 20201 records, 10GB cap, 1.5MHz clock."
	p := newPageText(page)
	for _, q := range []string{
		"March 20, 2024",
		"May 01, 2025",
		"Added in: v17.5.0, v16.15.0",
	} {
		if !p.locate(q) {
			t.Errorf("locate(%q) = false, want true", q)
		}
	}
	// Controls: plain numbers and numbers with units must NEVER match prefixes.
	for _, bad := range []string{
		"Limits: 10",
		"2020",
		"10",
		"1.5",
	} {
		if p.locate(bad) {
			t.Errorf("control: locate(%q) = true, want false", bad)
		}
	}
}

// releaseRun is three subjects each with one figure under criterion, unit and
// a text, supported on a page that says the same.
func releaseRun(criterion, unit string, rows ...[2]string) (*agent.Analysis, []agent.Finding, *agent.FactCheckResult) {
	a, fc := &agent.Analysis{}, &agent.FactCheckResult{}
	var findings []agent.Finding
	for i, r := range rows {
		id := "c" + strconv.Itoa(i+1)
		url := "https://releases.example/" + id
		findings = append(findings, agent.Finding{URL: url, Title: id, Content: r[1], Status: "ok"})
		a.Claims = append(a.Claims, agent.Claim{ID: id, Text: r[1], Option: "Product " + id, Criterion: criterion,
			Scope: "2023", Value: r[0], Unit: unit, Sources: []string{url}})
		fc.Verdicts = append(fc.Verdicts, agent.Verdict{ID: id, Status: statusSupported,
			Evidence: []agent.Evidence{{Source: url, Quote: r[1]}}})
	}
	return a, findings, fc
}

func chartOfClaims(a *agent.Analysis) agent.Chart {
	ch := agent.Chart{ID: "g1", Title: "Chart", Kind: "bar"}
	for _, c := range a.Claims {
		ch.Points = append(ch.Points, agent.ChartPoint{Label: c.Option, Ref: c.ID})
	}
	return ch
}

// DRS-393: a release timeline was charted by the day of the month, June 12 a
// bar three times October 4, by the analyzer's chart or the program's own.
func TestPartsOfADateAreNotCharted(t *testing.T) {
	dates := [][2]string{{"12", "Alpha was released on June 12, 2023."}, {"4", "Beta was released on October 4, 2023."}}
	unvalued := [][2]string{{"", dates[0][1]}, {"", dates[1][1]}}
	months := [][2]string{{"6", "Alpha came out in month 6 of 2023."}, {"10", "Beta came out in month 10 of 2023."}}
	for _, tc := range []struct {
		name, criterion, unit string
		rows                  [][2]string
	}{
		{"unit", "Release date", "day of month", dates},
		{"hyphenated unit", "Release", "Day-of-the-month", dates},
		{"no unit", "Release date", "", dates},
		{"no value", "Release date", "", unvalued},
		{"only the text says date", "Launch", "", dates},
		{"month number", "Release", "month number", months},
		{"month of year", "Release", "month of the year", months},
	} {
		for _, asked := range []bool{false, true} {
			a, findings, fc := releaseRun(tc.criterion, tc.unit, tc.rows...)
			if asked {
				a.Charts = []agent.Chart{chartOfClaims(a)}
			}
			checkAnalysis(a, findings)
			governAll(a, fc, nil, findings)
			for _, ch := range a.Charts {
				if ch.File != "" || !strings.Contains(ch.Reason, "calendar date") {
					t.Errorf("%s, asked %v: drawn or no reason: %+v", tc.name, asked, ch)
				}
			}
			if s := figuresSection(a); s != "" {
				t.Errorf("%s, asked %v: the report shows:\n%s", tc.name, asked, s)
			}
		}
	}
}

// Small whole numbers that count something are still drawn, durations in days
// and months among them.
func TestQuantitiesThatResembleDatePartsAreCharted(t *testing.T) {
	for _, tc := range []struct {
		criterion, unit string
		rows            [][2]string
	}{
		{"Time to release", "days", [][2]string{{"12", "Alpha took 12 days."}, {"4", "Beta took 4 days."}}},
		{"Support period", "months", [][2]string{{"12", "Alpha has 12 months of support."}, {"6", "Beta has 6 months of support."}}},
		{"Rain", "days of the month", [][2]string{{"12", "It rained 12 days."}, {"4", "It rained 4 days."}}},
		{"Releases to date", "", [][2]string{{"12", "Alpha has had 12 releases."}, {"4", "Beta has had 4 releases."}}},
		{"Days until release date", "", [][2]string{{"12", "Alpha is 12 days away."}, {"4", "Beta is 4 days away."}}},
		{"Releases", "", [][2]string{{"12", "Alpha had 12 May releases."}, {"4", "Beta had 4 May releases."}}},
		{"Releases", "", [][2]string{{"12", "By June 2023 Alpha had 12 releases."}, {"4", "By June 2023 Beta had 4 releases."}}},
	} {
		for _, asked := range []bool{false, true} {
			a, findings, fc := releaseRun(tc.criterion, tc.unit, tc.rows...)
			if asked {
				a.Charts = []agent.Chart{chartOfClaims(a)}
			}
			checkAnalysis(a, findings)
			governAll(a, fc, nil, findings)
			if len(a.Charts) != 1 || a.Charts[0].File == "" {
				t.Errorf("%s (%s), asked %v: not drawn: %+v", tc.criterion, tc.unit, asked, a.Charts)
			}
		}
	}
}

// A saved run's chart of days is not drawn again in a report rewritten from it.
func TestReshapeLeavesOutAChartOfDays(t *testing.T) {
	a, _, _ := releaseRun("Release date", "day of month", [2]string{"12", "Alpha was released on June 12, 2023."},
		[2]string{"4", "Beta was released on October 4, 2023."})
	ch := chartOfClaims(a)
	ch.Unit, ch.File, ch.Points[0].Value, ch.Points[1].Value = "day of month", "chart-0123456789abcdef.svg", "12", "4"
	a.Charts = []agent.Chart{ch}
	if got := redrawnCharts(&Meta{Analysis: a}); got[0].File != "" {
		t.Errorf("redrawn: %+v", got[0])
	}
}

// The analyzer read a fact in the second paragraph of a long page no block of
// which matched its search, and the conclusion check was given the page's
// heading as that claim's source, because the whole excerpt had one tag.
func TestInferenceCheckGetsThePassageOfAnUnmatchedPage(t *testing.T) {
	const fact = "The unit supports 4096 concurrent connections."
	f := agent.Finding{Query: "operating limits", Title: "Widget guide", URL: "https://widgets.example/guide", Status: "ok",
		Content: "# Widget guide\n\n" + fact + "\n\n" + strings.Repeat("The box is grey and has a round lid.\n\n", 300)}
	shown := analyzePrompt("How many connections can the unit hold?", []agent.Finding{f}, nil)
	before, _, ok := strings.Cut(shown, "] "+fact)
	if !ok {
		t.Fatalf("the analyzer is not shown the fact under a tag of its own:\n%.300s", shown)
	}
	ref := before[strings.LastIndex(before, "[")+1:]
	a := &agent.Analysis{
		Question:    "How many connections can the unit hold?",
		Claims:      []agent.Claim{{ID: "c1", Text: "The unit supports 4096 concurrent connections", Sources: []string{f.URL}, Refs: []string{ref}}},
		Conclusions: []agent.Recommendation{{Statement: "The unit can hold 4096 connections", Claims: []string{"c1"}}},
	}
	checkAnalysis(a, []agent.Finding{f})
	p := packet(t, inferencePrompts(a, []agent.Finding{f}, true), "k1")
	if !strings.Contains(p, "source passage of c1") || !strings.Contains(p, `"`+fact+`"`) {
		t.Errorf("ref %s: the packet lacks the claim's passage:\n%s", ref, p)
	}
}

// The search chip was cut at the first engine's host, so the fallbacks after
// it, a hosted one that spends credit included, were on neither start screen.
// The page's chip is held to the same words by [search-chip] in
// internal/web/browser/parity.spec.js.
func TestSearchChipNamesEveryEngine(t *testing.T) {
	for _, c := range []struct{ search, pages, want string }{
		{"searxng (127.0.0.1:7995), then openserp (127.0.0.1:7000)", "direct", "searxng, then openserp + direct"},
		{"searxng (127.0.0.1:7995), then exa", "direct", "searxng, then exa + direct"},
		{"searxng (127.0.0.1:7995), then exa, then openserp (127.0.0.1:7000)", "direct", "searxng, then exa, then openserp + direct"},
		{"searxng (a.example, b.example), then exa", "firecrawl (localhost:3002)", "searxng, then exa + firecrawl"},
		{"searxng (a.example, b.example)", "snippets only", "searxng · snippets only"},
		{"exa", "page text included", "exa"},
		{"off (model suggests URLs)", "direct", "off + direct"},
	} {
		if got := searchChip(agent.Setup{Search: c.search, Pages: c.pages}); got != c.want {
			t.Errorf("searchChip(%q, %q) = %q, want %q", c.search, c.pages, got, c.want)
		}
	}
}

// A header wider than the screen is clipped at its end, where the chain's
// last engines are: it is given rows of its own instead. A setup with no
// fallback keeps its one row.
func TestStartHeadingNeverCutsTheEngines(t *testing.T) {
	chain := agent.Setup{Model: "vendor/a-model-with-a-long-name", Pages: "direct",
		Search: "searxng (127.0.0.1:7995), then exa, then openserp (127.0.0.1:7000)"}
	single := chain
	single.Search = "searxng (127.0.0.1:7995)"
	for _, c := range []struct {
		name        string
		setup       agent.Setup
		width, rows int
	}{
		{"chain that fits", chain, 120, 1},
		{"chain on its own row", chain, 80, 2},
		{"chain wrapped", chain, 40, 3},
		{"no fallback, too narrow", single, 40, 1},
	} {
		r := NewRenderer(io.Discard, Theme{})
		r.width, r.rows, r.plain = c.width, 30, false
		r.RenderStart(c.setup, nil, "an example?", "")
		if got := r.startHeading(); len(got) != c.rows {
			t.Errorf("%s: %d rows, want %d:\n%s", c.name, len(got), c.rows, strings.Join(got, "\n"))
		}
		frame := strings.Join(strings.Fields(strings.Join(r.frameLines(), " ")), " ")
		if want := "search searxng, then exa, then openserp + direct"; c.setup.Search == chain.Search && !strings.Contains(frame, want) {
			t.Errorf("%s: the frame lacks %q:\n%s", c.name, want, frame)
		}
	}
}

// A SearXNG address that answers 404 stopped the plan with "a search setting
// needs fixing" and named neither the setting nor why the fallback was unused.
func TestSearXNG404StopsThePlanningWithItsFix(t *testing.T) {
	var asked atomic.Int32
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	t.Cleanup(missing.Close)
	fallback := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	t.Cleanup(fallback.Close)
	st, err := tools.NewSearchToolsFrom(tools.Options{Engine: "searxng", SearXNGURL: missing.URL, Fallback: "openserp", OpenSERPURL: fallback.URL}, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, setting := st.Leads(context.Background(), "q", 3)
	_, err = Run(context.Background(), Options{Question: "How do fjords form?", PlanOnly: true, JSONL: true, Stdout: io.Discard, Stderr: io.Discard,
		Assistant: &unsetPlanner{fakeAssistant: &fakeAssistant{}, err: setting}})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{settingStop, "status 404", "Check that searxng_url (SEARXNG_URL) is a SearXNG's address", "instead of falling back, so openserp was not asked"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
	if asked.Load() != 0 {
		t.Errorf("the fallback was asked %d times", asked.Load())
	}
}

// A page found at http and at https was two sources: analyzed twice, listed
// twice in citations and in pages, one of the two "not cited".
func TestAPageAtHTTPAndHTTPSIsOneSource(t *testing.T) {
	const plain, secure = "http://tides.example/atlas", "https://tides.example/atlas"
	findings := twoSchemes(plain, secure)
	full := findings[1]
	if m := mergeFindings(slices.Clone(findings)); len(m) != 2 || m[0].URL != plain || m[0].Content != full.Content || m[0].Reader != full.Reader {
		t.Errorf("merged %+v, want the first address with the text read in full", m)
	}
	// A claim names the page as the list does, or the audit calls it unread.
	if got := claimSources([]string{secure, plain}, findings, evidenceURLs(findings)); !slices.Equal(got, []string{plain}) {
		t.Errorf("claim sources %v, want %s", got, plain)
	}
}

// twoSchemes are a page's snippet at plain, its text at secure, and a page
// of another server on the same host.
func twoSchemes(plain, secure string) []agent.Finding {
	snippet := agent.Finding{URL: plain, Title: "Atlas", Query: "tides", Status: "degraded", Content: "a snippet"}
	full := agent.Finding{URL: secure, Title: "Atlas", Query: "atlas", Status: "ok", Content: "The tide turns twice a day.", Reader: "direct/1"}
	other := agent.Finding{URL: "http://tides.example:8080/atlas", Title: "Port", Status: "ok", Content: "another server"}
	return []agent.Finding{snippet, full, other}
}

// Findings can reach the export unmerged: a checkpoint an older drsh saved
// holds both.
func TestTheExportListsAPageAtHTTPAndHTTPSOnce(t *testing.T) {
	const plain, secure = "http://tides.example/atlas", "https://tides.example/atlas"
	findings := twoSchemes(plain, secure)
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{Evidence: []agent.Evidence{{Source: secure, Quote: "The tide turns twice a day."}, {Source: "1", Quote: "The tide turns twice a day."}}}}}
	m := BuildMeta(&agent.ResearchResult{Findings: findings, FactCheck: fc, Summary: &agent.Summary{Report: "See [Atlas](" + secure + ")."}}, nil, "", 0, 0)
	if len(m.Citations) != 2 || len(m.Pages) != 2 {
		t.Fatalf("citations %+v, pages %v, want one entry a page", m.Citations, m.Pages)
	}
	c := m.Citations[0]
	if c.URL != plain || !c.Cited || c.Status != "ok" || c.Reader != "direct/1" || m.Pages[plain] != findings[1].Content {
		t.Errorf("citation %+v with text %q", c, m.Pages[plain])
	}
	if m.Citations[1].Cited {
		t.Errorf("another port's page is marked cited: %+v", m.Citations[1])
	}
	for _, p := range m.Passages {
		if p.Page != plain || !p.Located {
			t.Errorf("passage %+v, want it located in the page as listed", p)
		}
	}
}

// The report can link the address the run did not keep, and a link to one
// page cites no page its address begins with.
func TestAPageIsCitedByAWholeLinkAtEitherScheme(t *testing.T) {
	for _, tc := range []struct {
		found, body string
		cited       bool
	}{
		{"http://tides.example/a_(b)", "[A](https://tides.example/a_(b))", true},
		{"https://tides.example/a", "[A](http://tides.example/a)", true},
		{"http://tides.example:80/a", "[A](https://tides.example/a)", true},
		{"https://tides.example/a", "Bare: http://tides.example/a.", true},
		{"https://tides.example/a", "<http://tides.example/a/>", true},
		{"http://tides.example/a", "[B](https://tides.example/a/b)", false},
		{"http://tides.example/a", "[B](http://tides.example/a/b)", false},
		{"http://tides.example:8080/a", "[A](https://tides.example:8080/a)", false},
	} {
		cits := citations(&agent.ResearchResult{Findings: []agent.Finding{{URL: tc.found, Status: "ok"}}}, tc.body)
		if len(cits) != 1 || cits[0].Cited != tc.cited {
			t.Errorf("found %s, report %q: %+v, want cited %v", tc.found, tc.body, cits, tc.cited)
		}
	}
}

// A run saved while the two were two sources keeps both entries, each
// cited by its own address.
func TestASavedRunKeepsItsHTTPAndHTTPSEntries(t *testing.T) {
	for _, tc := range []struct {
		body          string
		plain, secure bool
	}{
		{"[A](https://tides.example/a)", false, true},
		{"[A](http://tides.example/a/)", true, false},
		{"[A](http://tides.example/a) [A](https://tides.example/a/)", true, true},
		{"[B](https://tides.example/a/b)", false, false},
	} {
		cits := []MetaCitation{{URL: "http://tides.example/a", Cited: true}, {URL: "https://tides.example/a", Cited: true}}
		markCited(cits, tc.body)
		if cits[0].Cited != tc.plain || cits[1].Cited != tc.secure {
			t.Errorf("%s: %+v, want http %v and https %v", tc.body, cits, tc.plain, tc.secure)
		}
	}
}

// Such a run's two texts can differ: asked for one by its address, a
// conversation read whichever the map gave first.
func TestASavedPageIsReadByItsOwnAddress(t *testing.T) {
	m := &Meta{Pages: map[string]string{"http://tides.example/a": "plain text", "https://tides.example/a": "secure text"}}
	for range 20 {
		for u, want := range m.Pages {
			if got, ok := pageFor(m, u); !ok || got != want {
				t.Fatalf("%s gave %q, want %q", u, got, want)
			}
		}
	}
	if _, ok := pageFor(m, "https://tides.example/a/"); !ok {
		t.Error("a page asked for with a slash more was not found")
	}
}

// The sweep called a claim's figure contradicted by a page giving a range that
// holds it, and the supported claim was lost. Anything else about the quote
// that differs keeps the contradiction.
func TestSweepSetsAsideAnOverlappingRange(t *testing.T) {
	const own, other = "https://a.example/", "https://b.example/"
	const text = "Ferry traffic fell 25% in winter."
	for quote, want := range map[string]string{
		"Ferry traffic fell 20–30% in winter.": statusSupported,
		"Ferry traffic fell 35–40% in winter.": statusContradicted,
		"Ferry traffic rose 20–30% in winter.": statusContradicted,
		"Ferry traffic fell 20–30% in summer.": statusContradicted,
	} {
		findings := []agent.Finding{{URL: own, Content: text, Status: "ok"}, {URL: other, Content: quote, Status: "ok"}}
		a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: text, Sources: []string{own}}}}
		fc := &agent.FactCheckResult{
			Verdicts:      []agent.Verdict{{ID: "c1", Status: statusSupported, Evidence: []agent.Evidence{{Source: own, Quote: text}}}},
			SweepVerdicts: []agent.Verdict{{ID: "c1", Status: statusContradicted, Evidence: []agent.Evidence{{Source: other, Quote: quote}}}},
		}
		applySweepContradictions(a, fc, findings, fetchedPages(findings))
		v := fc.Verdicts[0]
		if v.Status != want || (v.SweepNote != "") != (want == statusSupported) {
			t.Errorf("%q: %s, note %q; want %s", quote, v.Status, v.SweepNote, want)
		}
	}
}

// Read without its case, its decimal point or its inch mark, a figure was taken
// for another, and the contradiction between the two was set aside.
func TestSweepKeepsAContradictionBetweenUnlikeFigures(t *testing.T) {
	const own, other = "https://a.example/", "https://b.example/"
	for _, c := range []struct{ name, text, quote string }{
		{"units told apart by case", "The link downloads at 25 MB/s.", "The link downloads at 20–30 Mb/s."},
		{"a decimal without its zero", "The fee rose by .5% last year.", "The fee rose by 4–6% last year."},
		{"feet and inches", "The plank is 18\" long.", "The plank is 15–20' long."},
	} {
		findings := []agent.Finding{{URL: own, Content: c.text, Status: "ok"}, {URL: other, Content: c.quote, Status: "ok"}}
		a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: c.text, Sources: []string{own}}}}
		fc := &agent.FactCheckResult{
			Verdicts:      []agent.Verdict{{ID: "c1", Status: statusSupported, Evidence: []agent.Evidence{{Source: own, Quote: c.text}}}},
			SweepVerdicts: []agent.Verdict{{ID: "c1", Status: statusContradicted, Evidence: []agent.Evidence{{Source: other, Quote: c.quote}}}},
		}
		applySweepContradictions(a, fc, findings, fetchedPages(findings))
		if v := fc.Verdicts[0]; v.Status != statusContradicted || v.SweepNote != "" {
			t.Errorf("%s: %s, note %q; want contradicted", c.name, v.Status, v.SweepNote)
		}
	}
}

// A report's prose kept "[3]" with no list behind it, claim IDs in code-free
// text and links to pages the run never read, all of which look checked.
func TestReportCitesOnlyTheRunsSources(t *testing.T) {
	findings, a, fc := kilnCase()
	w := &fakeAssistant{summary: "## Why\n\nAlpha is hot [3], see [the maker](https://maker.example/alpha) and [Alpha](" + alphaPage + ") (c3)."}
	d := NewDriver(w, &MultiSink{}, nil, 1)
	sum, err := d.writeReport(t.Context(), newTestPlan("quick", nil), a, fc, findings, fetchedPages(findings), pageBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Alpha is hot, see the maker and [Alpha](" + alphaPage + ")."; !strings.HasSuffix(sum.Report, want) {
		t.Errorf("report = %q, want it to end %q", sum.Report, want)
	}
	if len(sum.Repairs) != 3 {
		t.Errorf("repairs = %+v, want 3", sum.Repairs)
	}
}

// replayedReplacements is a replacingAssistant whose replacements a trace
// recorded.
type replayedReplacements struct{ *replacingAssistant }

func (replayedReplacements) Replaying() bool { return true }

// Whether the run asked for replacements hung on what other sub-agents had
// cited by then, so a replay in another order went without recorded pages.
func TestReplayTakesTheRecordedReplacements(t *testing.T) {
	read, walled := "https://open.example/page", "https://walled.example/paper"
	det := &agent.ResearchDetail{Findings: []agent.Finding{{URL: read}, {URL: walled}}, Signals: []agent.SourceSignal{
		{URL: read, Status: "ok"}, {URL: walled, Status: "unverified", Code: "403"}}}
	r := &replacingAssistant{fakeAssistant: &fakeAssistant{}, replacements: &agent.ResearchDetail{
		Findings: []agent.Finding{{URL: "https://copies.example/paper"}}, Signals: []agent.SourceSignal{{URL: "https://copies.example/paper", Status: "ok"}}}}
	if got := NewDriver(r, nil, nil, 1).replaceUnread(t.Context(), "q", det, "1", 1); len(got.Findings) != 2 {
		t.Errorf("a live run with a full budget has %d pages, want its own 2", len(got.Findings))
	}
	if got := NewDriver(replayedReplacements{r}, nil, nil, 1).replaceUnread(t.Context(), "q", det, "1", 1); len(got.Findings) != 3 {
		t.Errorf("the replay has %d pages, want the recorded replacement too", len(got.Findings))
	}
}
