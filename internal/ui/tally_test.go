package ui

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// claimed is testResult with one claim per status given.
func claimed(statuses ...string) *agent.ResearchResult {
	res := testResult()
	res.Analysis = &agent.Analysis{}
	for i, s := range statuses {
		res.Analysis.Claims = append(res.Analysis.Claims, agent.Claim{ID: "c", Text: "Claim *" + string(rune('A'+i)) + "*\nholds", Status: s})
	}
	return res
}

func TestFactCheckCountsEveryStatusOnce(t *testing.T) {
	a := claimed(statusUnsourced, statusSupported, statusInsufficient, "", statusContradicted, statusPartial, statusSupported, statusDisputed).Analysis
	want := "2 supported · 1 partly supported · 1 sources disagree · 1 contradicted by sources · 1 not enough evidence · 1 no retrieved source · 1 not checked"
	if got := FactCheckCounts(a); got != want {
		t.Errorf("counts = %q, want %q", got, want)
	}
	if got := FactCheckCounts(nil) + FactCheckCounts(&agent.Analysis{}); got != "" {
		t.Errorf("a run with no claims counts %q", got)
	}
}

func TestReportCountsClaimsBeforeItsSources(t *testing.T) {
	md := MarkdownReport(claimed(statusSupported, statusSupported, statusPartial))
	line := strings.Index(md, "**Fact-check:** 2 supported · 1 partly supported\n\n")
	if line < 0 || line > strings.Index(md, "## Citations (") {
		t.Errorf("no fact-check line before the sources:\n%s", md)
	}
	// Only contradicted claims are named.
	if strings.Contains(md, "holds") {
		t.Errorf("a claim that was not contradicted is named:\n%s", md)
	}
}

func TestReportNamesEachContradictedClaim(t *testing.T) {
	md := MarkdownReport(claimed(statusContradicted, statusSupported, statusContradicted))
	want := "**Fact-check:** 1 supported · 2 contradicted by sources\n\n" +
		"- Contradicted by sources: Claim \\*A\\* holds\n- Contradicted by sources: Claim \\*C\\* holds\n\n## Citations ("
	if !strings.Contains(md, want) {
		t.Errorf("report lacks %q:\n%s", want, md)
	}
}

func TestInstantReportHasNoFactCheckLine(t *testing.T) {
	res := testResult()
	res.Analysis, res.Instant = nil, true
	if md := MarkdownReport(res); strings.Contains(md, "Fact-check") {
		t.Errorf("an instant report has a fact-check line:\n%s", md)
	}
	m := BuildMeta(res, nil, "instant", 1, 1)
	if md := RevisedMarkdown(&m, Revision{N: 1, Time: time.Now(), Report: "Shorter."}); strings.Contains(strings.ToLower(md), "fact-check") {
		t.Errorf("an edited instant report names a fact-check:\n%s", md)
	}
	var buf bytes.Buffer
	NewRenderer(&buf, Theme{}).RenderReport(res, 4, 100)
	if strings.Contains(buf.String(), "fact-check") {
		t.Errorf("an instant run's card has fact-check counts:\n%s", buf.String())
	}
}

// The fact-check read the original: under an edit, its counts say so.
func TestEditedReportKeepsTheOriginalsFactCheck(t *testing.T) {
	m := BuildMeta(claimed(statusSupported, statusContradicted), nil, "standard", 1, 1)
	md := RevisedMarkdown(&m, Revision{N: 1, Time: time.Now(), Report: "Shorter."})
	want := "Shorter.\n\n**Fact-check (original):** 1 supported · 1 contradicted by sources\n\n- Contradicted by sources: Claim \\*B\\* holds\n\n## Citations ("
	if !strings.Contains(md, want) {
		t.Errorf("edited report lacks %q:\n%s", want, md)
	}
}

func TestCompletionCardCountsClaims(t *testing.T) {
	res := claimed(statusSupported, statusPartial, statusDisputed, statusContradicted, statusInsufficient, statusUnsourced)
	var buf bytes.Buffer
	r := NewRenderer(&buf, Theme{})
	r.width = 64
	r.RenderReport(res, 4, 100)
	out := buf.String()
	// The rows break between two counts, each under the first.
	want := "  fact-check  1 supported · 1 partly supported\n" +
		"              1 sources disagree · 1 contradicted by sources\n" +
		"              1 not enough evidence · 1 no retrieved source\n"
	if !strings.Contains(strings.ReplaceAll(out, "\r", ""), want) {
		t.Errorf("card lacks %q:\n%s", want, out)
	}
	for _, l := range strings.Split(out, "\n") {
		if dispWidth(l) >= 64 {
			t.Errorf("row %q is %d columns in a 64 column terminal", l, dispWidth(l))
		}
	}
}

// The page words each status itself, beside its glyph.
func TestFactCheckLabelsMatchTheAudit(t *testing.T) {
	page, err := os.ReadFile(webPage)
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(page), "const VERDICT = {")
	table, _, _ = strings.Cut(table, "\n};")
	rows := regexp.MustCompile(`(?m)^\s+(\w+): \["\w+", "\S+ ([^"]+)"`).FindAllStringSubmatch(table, -1)
	if len(rows) != len(claimLabels) {
		t.Fatalf("the page has %d statuses, the program %d", len(rows), len(claimLabels))
	}
	for i, l := range claimLabels {
		if rows[i][1] != l.status || strings.ToLower(rows[i][2]) != l.label {
			t.Errorf("status %d: the page has %q %q, the program %q %q", i, rows[i][1], rows[i][2], l.status, l.label)
		}
	}
}
