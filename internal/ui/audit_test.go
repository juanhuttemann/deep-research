package ui

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// auditRun is a checked run with a claim of each verdict, a blocked
// statement, its revision, quotes found and not, and a follow-up search.
func auditRun() *Meta {
	return &Meta{
		Title: "Kettle Boiling Times", Question: "Which kettle boils fastest?", Confidence: "medium",
		Analysis: &agent.Analysis{
			Interpretation: "Read as the time to boil one litre.",
			Claims: []agent.Claim{
				{ID: "c1", Text: "Kettle A boils a litre in 3 minutes.", Status: "supported", Sources: []string{"https://a.example/review"}},
				{ID: "c2", Text: "Kettle B boils a litre in 2 minutes.", Status: "partial", Scope: "at sea level"},
				{ID: "c3", Text: "Kettle C is the quietest.", Status: "disputed"},
				{ID: "c4", Text: "Kettle B uses less power.", Status: "contradicted", Note: "governance: the quote is in no page"},
			},
			Recommendations: []agent.Recommendation{
				{Choose: "Kettle B", When: "speed matters", Claims: []string{"c2", "c4"}, Failed: []string{"c4"}, Blocked: "c4 is contradicted, so r1 cannot stand"},
				{Choose: "Kettle A", When: "speed matters", Claims: []string{"c1"}, Revises: "r1"},
			},
			Conclusions: []agent.Recommendation{{Statement: "Kettle C's noise is unsettled.", Claims: []string{"c3"}}},
			FollowUp:    []string{"kettle B power draw measured", "  "},
			FollowUpNames: map[string]string{
				"kettle B power draw measured": "Power draw",
			},
		},
		FactCheck: &agent.FactCheckResult{Verdicts: []agent.Verdict{
			{ID: "c1", Status: "supported", Reason: "The review times it at 3 minutes."},
			{ID: "c2", Status: "partial", Reason: "Only at sea level."},
			{ID: "c4", Status: "supported", Reason: "A spec sheet says so."},
		}},
		Passages: []MetaPassage{
			{Verdict: 0, Page: "https://a.example/review", Quote: "boiled in 3:00", Located: true},
			{Verdict: 1, Page: "https://b.example/specs", Quote: "2 minutes at sea level", Located: false},
			{Verdict: 2, Quote: "uses 1800 W"},
		},
		Pages: map[string]string{"https://a.example/review": "It boiled in 3:00.", "https://b.example/specs": "snippet"},
		Citations: []MetaCitation{
			{Title: "Kettle A review", URL: "https://a.example/review", Status: "ok", Cited: true},
			{Title: "Kettle B specs", URL: "https://b.example/specs", Status: "degraded"},
		},
		SourceClusters: &SourceClusters{Claims: []ClusterCount{{ID: "c1", Count: 1, Clusters: []string{"a.example"}}},
			Units: []ClusterCount{{ID: "r2", Count: 1, Clusters: []string{"a.example"}}}},
	}
}

// The terminal audit says what the serve page's does: each statement passed
// or blocked with why, revisions, every claim's verdict, reason and quotes,
// the sources' provenance and the searches not run.
func TestAuditTextShowsTheRunsFactCheck(t *testing.T) {
	got := AuditText(auditRun(), AuditOptions{})
	for _, want := range []string{
		"Kettle Boiling Times", "confidence  medium",
		"2 passed · 1 blocked · 1/4 claims supported · 1/2 sources fetched in full",
		"Read as: Read as the time to boil one litre.",
		"ANSWER (2)", "Conclusion #1\n", "Recommendation #2 · revised from recommendation #1",
		"Sources: all from a.example",
		"NOT ESTABLISHED (1)", "Why it was blocked: claim #4 is contradicted, so recommendation #1 cannot stand",
		"Claim #4  ✗ Contradicted by sources  blocks this statement",
		"CLAIMS (4)",
		"Claim #1  ✓ Supported", "Claim #2  ~ Partly supported", "Claim #3  ≈ Sources disagree",
		"Claim #4  ✗ Contradicted by sources",
		"scope: at sea level", "cited: https://a.example/review",
		"The review times it at 3 minutes.",
		"✓ Quote found in page text · https://a.example/review",
		"✗ Quote not found in search snippet · https://b.example/specs",
		"∅ No source text to check",
		"governance: the quote is in no page",
		"checker: ✓ Supported  (the result above supersedes it)",
		"The fact-check returned no verdict for this claim.",
		"✓ Fetched", "~ Snippet only", "https://b.example/specs · not cited in the report",
		"FURTHER SEARCHES (1) · not run", "Power draw\n    kettle B power draw measured",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("audit lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("an audit without colour has escapes:\n%q", got)
	}
}

// A statement's revision names the one it replaced, and an id the run has
// no record of is left as the checker wrote it, not given a guessed name.
func TestAuditRefsNameOnlyWhatExists(t *testing.T) {
	m := auditRun()
	m.Analysis.Recommendations[0].Blocked = "c9 and r7 are unknown; c1 is fine"
	m.Analysis.Recommendations[1].Revises = "r5"
	got := AuditText(m, AuditOptions{})
	if !strings.Contains(got, "c9 and r7 are unknown; claim #1 is fine") {
		t.Errorf("unknown ids renamed or known ones kept:\n%s", got)
	}
	if !strings.Contains(got, "revised; earlier statement unavailable") {
		t.Errorf("a revision of a missing statement is not said:\n%s", got)
	}
}

// An instant run has no fact-check: the audit says so instead of an empty
// answer, and lists its sources.
func TestAuditOfAnInstantRun(t *testing.T) {
	m := &Meta{Question: "How long is a minute?", Instant: true, Confidence: ConfidenceUnchecked,
		Citations: []MetaCitation{{Title: "Clock", URL: "https://clock.example", Status: "ok", Cited: true}}}
	got := AuditText(m, AuditOptions{})
	for _, want := range []string{
		"confidence  unchecked",
		"Not fact-checked: an instant run answers in one call.",
		"Nothing was blocked.",
		"An instant run states no claims to check.",
		"SOURCES (1)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("instant audit lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "FURTHER SEARCHES") || strings.Contains(got, "no verdict") {
		t.Errorf("instant audit shows sections it has nothing for:\n%s", got)
	}
}

// Under a saved edit the audit is the original's, and says so; a run read
// from snippets alone says its claims were checked against a line or two.
func TestAuditNotesAnEditAndSnippetsOnly(t *testing.T) {
	m := auditRun()
	m.Citations[0].Status = "degraded"
	got := AuditText(m, AuditOptions{Edited: true})
	if !strings.Contains(got, "edited after the run") || !strings.Contains(got, "covers the original") {
		t.Errorf("an edited run's audit does not say it covers the original:\n%s", got)
	}
	if !strings.Contains(got, "No page was read in full: all 2 sources are search snippets") {
		t.Errorf("a snippets-only run is not flagged:\n%s", got)
	}
}

// On a terminal the audit is coloured and wrapped to its width; quotes are
// kept whole, over as many lines as they take.
func TestAuditWrapsAndColours(t *testing.T) {
	m := auditRun()
	long := strings.Repeat("steam rises from the spout ", 8)
	m.Passages[0].Quote = long
	got := AuditText(m, AuditOptions{Width: 40, Color: true})
	if !strings.Contains(got, "\x1b[") {
		t.Error("a coloured audit has no colour")
	}
	plain := stripANSI(got)
	for _, l := range strings.Split(plain, "\n") {
		if dispWidth(l) > 40 && !strings.Contains(l, "://") {
			t.Errorf("line wider than 40: %q", l)
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(plain), " "), strings.TrimSpace(long)) {
		t.Errorf("the quote was cut:\n%s", plain)
	}
}

// The completion card gives the run's confidence, which only the report's
// files had.
func TestCompletionCardShowsConfidence(t *testing.T) {
	r := NewRenderer(&bytes.Buffer{}, Theme{})
	r.width, r.rows = 100, 40
	r.result = &agent.ResearchResult{Question: "q?", Summary: &agent.Summary{Confidence: "high"}}
	if card := strings.Join(r.reportLines(), "\n"); !strings.Contains(card, "confidence  high") {
		t.Errorf("card lacks the confidence:\n%s", card)
	}
	r.result.Summary.Confidence = ""
	if card := strings.Join(r.reportLines(), "\n"); strings.Contains(card, "confidence") {
		t.Errorf("card shows an empty confidence:\n%s", card)
	}
}

// The confidence goes under a report's title, as in its files, or first
// in a report with none.
func TestWithConfidence(t *testing.T) {
	if got := WithConfidence("# Title\n\nBody.", "low"); got != "# Title\n\n**Confidence:** low\n\nBody." {
		t.Errorf("titled: %q", got)
	}
	if got := WithConfidence("Body.", "low"); got != "**Confidence:** low\n\nBody." {
		t.Errorf("untitled: %q", got)
	}
	if got := WithConfidence("Body.", ""); got != "Body." {
		t.Errorf("no confidence: %q", got)
	}
	if got := ConfidenceMarkdown("high", true); got != "**Confidence (original):** high\n\n" {
		t.Errorf("original: %q", got)
	}
}

// The / menu offers /audit at both boxes, as it does /reshape: on the start
// screen it says to open a report first.
func TestCommandsOfferAudit(t *testing.T) {
	if !slices.Contains(CommandNames(), "/audit") || !slices.Contains(AskCommandNames(), "/audit") {
		t.Errorf("commands = %v, ask commands = %v", CommandNames(), AskCommandNames())
	}
}
