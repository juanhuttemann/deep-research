package ui

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// auditSection is the part of an audit from the heading that starts with
// title to the next heading.
func auditSection(t *testing.T, audit, title string) string {
	t.Helper()
	_, s, ok := strings.Cut(audit, "\n"+title+" (")
	if !ok {
		t.Fatalf("no %s section:\n%s", title, audit)
	}
	s, _, _ = strings.Cut(s, "\n\n"+map[string]string{"CLAIMS": "SOURCES", "SOURCES": "FURTHER"}[title])
	return title + " (" + s
}

// Each choice lists what the page's filter does, a status drsh does not know
// among the unconfirmed, and claims keep the numbers statements name them by.
func TestAuditFiltersClaims(t *testing.T) {
	m := auditRun()
	m.Analysis.Claims = append(m.Analysis.Claims, agent.Claim{ID: "c5", Text: "Kettle D exists.", Status: "novel"})
	for _, tc := range []struct {
		choice, heading string
		want            []string
	}{
		{"", "CLAIMS (5)", []string{"#1", "#2", "#3", "#4", "#5"}},
		{"all", "CLAIMS (5)", []string{"#1", "#2", "#3", "#4", "#5"}},
		{"unconfirmed", "CLAIMS (4 of 5)", []string{"#2", "#3", "#4", "#5"}},
		{"supported", "CLAIMS (1 of 5)", []string{"#1"}},
	} {
		audit := AuditText(m, AuditOptions{Claims: tc.choice})
		got := auditSection(t, audit, "CLAIMS")
		if !strings.HasPrefix(got, tc.heading+"\n") {
			t.Errorf("%q: heading is not %q:\n%s", tc.choice, tc.heading, got)
		}
		var listed []string
		for _, row := range regexp.MustCompile(`(?m)^  Claim (#\d+)`).FindAllStringSubmatch(got, -1) {
			listed = append(listed, row[1])
		}
		if !slices.Equal(listed, tc.want) {
			t.Errorf("%q lists claims %v, want %v", tc.choice, listed, tc.want)
		}
		// The rest of the audit is the whole run's.
		for _, whole := range []string{"1/5 claims supported", "SOURCES (2)\n", "Claim #4  ✗ Contradicted by sources  blocks this statement"} {
			if !strings.Contains(audit, whole) {
				t.Errorf("%q: audit lacks %q", tc.choice, whole)
			}
		}
	}
}

// Anything but a page read in full is unread: a snippet, a page never
// fetched, and a status that is missing.
func TestAuditFiltersSources(t *testing.T) {
	m := auditRun()
	m.Citations = append(m.Citations,
		MetaCitation{Title: "Kettle C forum", URL: "https://c.example", Status: "unverified", Cited: true},
		MetaCitation{Title: "Kettle D page", URL: "https://d.example"})
	titles := []string{"Kettle A review", "Kettle B specs", "Kettle C forum", "Kettle D page"}
	for _, tc := range []struct {
		choice, heading string
		want            []string
	}{
		{"", "SOURCES (4)", titles},
		{"all", "SOURCES (4)", titles},
		{"cited", "SOURCES (2 of 4)", []string{titles[0], titles[2]}},
		{"unread", "SOURCES (3 of 4)", titles[1:]},
	} {
		audit := AuditText(m, AuditOptions{Sources: tc.choice})
		got := auditSection(t, audit, "SOURCES")
		if !strings.HasPrefix(got, tc.heading+"\n") {
			t.Errorf("%q: heading is not %q:\n%s", tc.choice, tc.heading, got)
		}
		for _, title := range titles {
			if strings.Contains(got, title) != slices.Contains(tc.want, title) {
				t.Errorf("%q: listing of %q is wrong:\n%s", tc.choice, title, got)
			}
		}
		if !strings.Contains(audit, "1/4 sources fetched in full") || !strings.Contains(audit, "CLAIMS (4)\n") {
			t.Errorf("%q changed the rest of the audit:\n%s", tc.choice, audit)
		}
	}
}

// A filter that keeps nothing says so; a list with nothing to filter reads as
// it does without one.
func TestAuditFilterThatKeepsNothing(t *testing.T) {
	m := auditRun()
	m.Analysis.Claims = m.Analysis.Claims[:1]
	m.Citations = m.Citations[:1]
	got := AuditText(m, AuditOptions{Claims: "unconfirmed", Sources: "unread"})
	for _, want := range []string{
		"CLAIMS (0 of 1)\n  No unconfirmed claims: every claim is supported.\n",
		"SOURCES (0 of 1)\n  Every source was read in full.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("audit lacks %q:\n%s", want, got)
		}
	}
	empty := &Meta{Question: "How long is a minute?", Instant: true}
	if got, want := AuditText(empty, AuditOptions{Claims: "supported", Sources: "cited"}), AuditText(empty, AuditOptions{}); got != want {
		t.Errorf("filters changed the audit of a run with nothing to filter:\n%s\nwant:\n%s", got, want)
	}
}

// The page words its filters itself: the same choices, with the same
// sentence for a list none of which matches.
func TestAuditFiltersMatchThePage(t *testing.T) {
	_, table, _ := strings.Cut(webPage(t), "const AUDIT_FILTERS = {")
	table, _, _ = strings.Cut(table, "\n};")
	page := map[string]string{}
	for _, row := range regexp.MustCompile(`(?m)^\s+(\w+): \[c => .+, "([^"]+)"\]`).FindAllStringSubmatch(table, -1) {
		page[row[1]] = row[2]
	}
	program := map[string]string{}
	for k, f := range claimFilters {
		program[k] = f.none
	}
	for k, f := range sourceFilters {
		program[k] = f.none
	}
	if len(page) != len(program) || len(program) != len(AuditClaims)+len(AuditSources)-2 {
		t.Fatalf("the page has filters %v, the program %v for the choices %v and %v", page, program, AuditClaims, AuditSources)
	}
	for _, k := range slices.Concat(AuditClaims[1:], AuditSources[1:]) {
		if program[k] == "" || page[k] != program[k] {
			t.Errorf("%s: the page says %q, the program %q", k, page[k], program[k])
		}
	}
}
