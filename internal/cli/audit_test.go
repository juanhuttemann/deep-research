package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// writeAuditRun saves a checked run with a blocked recommendation and
// returns its .json's path.
func writeAuditRun(t *testing.T) (string, *ui.Meta) {
	t.Helper()
	m := &ui.Meta{Version: "1", Question: "Which tea steeps fastest?", Timestamp: time.Now(), Report: "Green tea.", Confidence: "low",
		Analysis: &agent.Analysis{
			Claims: []agent.Claim{{ID: "c1", Text: "Green tea steeps in 2 minutes.", Status: "supported"}, {ID: "c2", Text: "Black tea steeps in 1 minute.", Status: "contradicted"}},
			Recommendations: []agent.Recommendation{
				{Choose: "black tea", When: "in a hurry", Claims: []string{"c2"}, Failed: []string{"c2"}, Blocked: "c2 is contradicted"},
			},
			FollowUp: []string{"black tea steeping time"},
		}}
	path := filepath.Join(t.TempDir(), "tea.json")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, m
}

// drsh audit prints a run's audit from its .json with no configuration or
// key, and through a pipe it has no escapes.
func TestAuditCommandPrintsTheRunsAudit(t *testing.T) {
	path, _ := writeAuditRun(t)
	cmd := New(func() (Deps, error) { t.Fatal("drsh audit loaded the configuration"); return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"audit", path})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"confidence  low", "NOT ESTABLISHED (1)", "Why it was blocked: claim #2 is contradicted",
		"Claim #2  ✗ Contradicted by sources", "FURTHER SEARCHES (1) · not run", "black tea steeping time"} {
		if !strings.Contains(got, want) {
			t.Errorf("audit lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("piped audit has escapes:\n%q", got)
	}
}

// A file that is not a run is an error, not an empty audit.
func TestAuditCommandRefusesAMissingRun(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"audit", filepath.Join(t.TempDir(), "none.json")})
	if err := cmd.Execute(); err == nil {
		t.Fatal("audit of a missing run succeeded")
	}
}

func auditSession(t *testing.T) (*session, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	return newSession(cmd, Deps{}, false), &out, &errOut
}

// /audit prints the open report's audit, the original's under an edit, and
// with no report open says how to open one.
func TestSessionAudit(t *testing.T) {
	path, m := writeAuditRun(t)
	s, out, errOut := auditSession(t)
	if !s.bareCommand("/audit") {
		t.Fatal("the session does not take /audit")
	}
	if !strings.Contains(errOut.String(), "open one with /resume first") || out.Len() > 0 {
		t.Errorf("/audit with no report: out %q, err %q", out, errOut)
	}
	s.run = path
	s.audit()
	if got := out.String(); !strings.Contains(got, "NOT ESTABLISHED (1)") || strings.Contains(got, "edited after the run") {
		t.Errorf("/audit of the open report:\n%s", got)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Shorter.", "cut"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	s.audit()
	if !strings.Contains(out.String(), "covers the original") {
		t.Errorf("/audit under an edit does not say it covers the original:\n%s", out)
	}
}

// A run reopened with /resume gives its confidence, as its files do, and
// under an edit says it is the original's.
func TestReopenedRunShowsItsConfidence(t *testing.T) {
	path, m := writeAuditRun(t)
	reopened := func() string {
		s, out, _ := auditSession(t)
		s.reopen(path)
		return strings.Join(strings.Fields(strings.ReplaceAll(out.String(), "*", "")), " ")
	}
	if got := reopened(); !strings.Contains(got, "Confidence: low") {
		t.Errorf("the reopened report lacks its confidence:\n%s", got)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Shorter.", "cut"); err != nil {
		t.Fatal(err)
	}
	if got := reopened(); !strings.Contains(got, "Confidence (original): low") {
		t.Errorf("the reopened edit lacks the original's confidence:\n%s", got)
	}
}

// The report printed without the live frame (a pipe, -s) gives the run's
// confidence under its title.
func TestPrintedReportShowsConfidence(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().String("output", "", "")
	cmd.Flags().Bool("no-color", true, "")
	var out bytes.Buffer
	cmd.SetOut(&out)
	res := &agent.ResearchResult{Summary: &agent.Summary{Report: "# Tea\n\nGreen tea.", Confidence: "medium"}}
	if err := printResult(cmd, res, false); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(strings.ReplaceAll(out.String(), "*", "")), " ")
	if !strings.Contains(got, "Tea Confidence: medium Green tea.") {
		t.Errorf("printed report lacks the confidence under its title:\n%s", got)
	}
}
