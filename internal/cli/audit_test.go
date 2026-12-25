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

// runAudit is drsh audit's output and error for args.
func runAudit(args ...string) (string, error) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(append([]string{"audit"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

// --claims and --sources reach their own section, and all is the default.
func TestAuditCommandFilters(t *testing.T) {
	path, m := writeAuditRun(t)
	m.Citations = []ui.MetaCitation{
		{Title: "Tea times", URL: "https://a.example", Status: "ok", Cited: true},
		{Title: "Tea forum", URL: "https://b.example", Status: "degraded"},
		{Title: "Tea shop", URL: "https://c.example", Status: "unverified"},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	const green, black = "Green tea steeps in 2 minutes.", "Black tea steeps in 1 minute."
	for _, tc := range []struct {
		args      []string
		has, lack []string
	}{
		{nil, []string{"CLAIMS (2)", green, black, "SOURCES (3)", "Tea times", "Tea forum", "Tea shop"}, nil},
		{[]string{"--claims", "all", "--sources", "all"}, []string{"CLAIMS (2)", green, black, "SOURCES (3)"}, nil},
		{[]string{"--claims", "unconfirmed"}, []string{"CLAIMS (1 of 2)", black, "SOURCES (3)"}, []string{green}},
		{[]string{"--claims", "supported"}, []string{"CLAIMS (1 of 2)", green, "SOURCES (3)"}, []string{black}},
		{[]string{"--sources", "cited"}, []string{"CLAIMS (2)", "SOURCES (1 of 3)", "Tea times"}, []string{"Tea forum", "Tea shop"}},
		{[]string{"--sources", "unread"}, []string{"CLAIMS (2)", "SOURCES (2 of 3)", "Tea forum", "Tea shop"}, []string{"Tea times"}},
	} {
		got, err := runAudit(append([]string{path}, tc.args...)...)
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		for _, want := range tc.has {
			if !strings.Contains(got, want) {
				t.Errorf("%v: audit lacks %q:\n%s", tc.args, want, got)
			}
		}
		for _, not := range tc.lack {
			if strings.Contains(got, not) {
				t.Errorf("%v: audit has %q:\n%s", tc.args, not, got)
			}
		}
	}
}

// An unknown choice, or an empty one from a script's unset variable, is an
// error that names the choices, not the whole audit.
func TestAuditCommandRefusesAnUnknownFilter(t *testing.T) {
	path, _ := writeAuditRun(t)
	for _, tc := range []struct{ flag, value, want string }{
		{"--claims", "cited", `unknown claims "cited" (want all | unconfirmed | supported)`},
		{"--claims", "", `unknown claims "" (want all | unconfirmed | supported)`},
		{"--sources", "supported", `unknown sources "supported" (want all | cited | unread)`},
		{"--sources", "", `unknown sources "" (want all | cited | unread)`},
	} {
		out, err := runAudit(path, tc.flag, tc.value)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s %q: error %v, want %q", tc.flag, tc.value, err, tc.want)
		}
		if out != "" {
			t.Errorf("%s %q printed an audit:\n%s", tc.flag, tc.value, out)
		}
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
