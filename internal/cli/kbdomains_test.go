package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// domainsRun is sidecar with two reads a site refused, one it answered and a
// cited paper known by its abstract.
func domainsRun() ui.Meta {
	m := sidecar()
	m.Timeline = []ui.TimelineEntry{
		{Type: "verify", URL: "https://snow.example/x", Status: "degraded", Code: "403", Line: "! snow.example snippet"},
		{Type: "verify", URL: "https://snow.example/y", Status: "dropped", Code: "403", Line: "✗ 403 dropped"},
		{Type: "verify", URL: "https://ice.example/fjord", Status: "ok", Line: "✓ ice.example"},
	}
	m.Citations[0].Paper = &tools.Paper{Coverage: tools.CoverageAbstract}
	return m
}

func runDomains(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := New(func() (Deps, error) {
		t.Error("kb domains loaded the configuration")
		return Deps{}, errors.New("no key")
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"kb", "domains"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestKBDomainsNamesTheSiteAndTheSetting(t *testing.T) {
	dir := t.TempDir()
	run := domainsRun()
	writeJSON(t, filepath.Join(dir, "a", "a.json"), run)
	// A replay's rows are the recorded run's, and a reshape's its original's.
	on := true
	replayed := run
	replayed.Replay = &on
	writeJSON(t, filepath.Join(dir, "replay", "a.json"), replayed)
	reshaped := run
	reshaped.ReshapedFrom = &ui.ReshapeSource{}
	writeJSON(t, filepath.Join(dir, "a", "a-reshaped.json"), reshaped)

	out, err := runDomains(t, "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"1 of 2 site(s) failed 2 or more reads, in 1 run(s)",
		"snow.example  2 of 2 pages failed (100%), in 1 run(s)",
		"why: 403 ×2", "try: set scraper to an external service", "(2 of the failed pages)",
		"may already be set", "0 read in full · 1 abstract only · 0 not accessible",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	out, err = runDomains(t, "--reports", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res kb.DomainsResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	if res.KB != kb.Version || res.Total != 1 || res.Domains[0].Domain != "snow.example" || res.Domains[0].Fixes[0].Setting != "scraper" || res.Error != nil {
		t.Errorf("json: %+v", res)
	}

	if out, err = runDomains(t, "--reports", dir, "--until", "2025-01-01"); err != nil || !strings.Contains(out, "no saved runs") {
		t.Errorf("before every run: %q, %v", out, err)
	}
	if _, err := runDomains(t, "--reports", dir, "--limit", "0"); err == nil {
		t.Error("--limit 0 was taken")
	}
}

// A run that ended in an error is no evidence to search, but the pages that
// failed can be why it did.
func TestKBDomainsCountsARunThatFailed(t *testing.T) {
	dir := t.TempDir()
	run := domainsRun()
	run.Error = "no page could be read"
	writeJSON(t, filepath.Join(dir, "a.json"), run)
	if out, err := runDomains(t, "--reports", dir); err != nil || !strings.Contains(out, "snow.example") {
		t.Errorf("%q, %v", out, err)
	}
}

// paywallStub finds two papers whose publisher refuses the reader, and which
// are cited by their search snippets.
type paywallStub struct{ stub }

func (paywallStub) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	det := &agent.ResearchDetail{}
	for _, u := range []string{"https://journal.example/doi/10.1234/moss", "https://journal.example/doi/10.1234/fern"} {
		det.Findings = append(det.Findings, agent.Finding{Query: q, Title: "Moss", URL: u, Content: "An excerpt.", Confidence: "low",
			Paper: &tools.Paper{DOI: strings.TrimPrefix(u, "https://journal.example/doi/"), Coverage: tools.CoverageInaccessible}})
		det.Signals = append(det.Signals, agent.SourceSignal{URL: u, Domain: "journal.example", Status: "degraded", Code: "403", FetchCode: "403"})
	}
	return det, nil
}

func TestKBDomainsCountsAPublisherThatRefusedItsPapers(t *testing.T) {
	dir := t.TempDir()
	if _, err := runCLI(t, dir, paywallStub{}, "-p", "how moss glows", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	out, err := runDomains(t, "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"journal.example  2 of 2 pages failed", "why: 403 ×2", "try: set scraper"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

// refusedCopiesStub names a page that cannot be read, and in its place two on
// one site that refuses both.
type refusedCopiesStub struct{ stub }

func (refusedCopiesStub) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	u := "https://walled.example/paper"
	return &agent.ResearchDetail{Findings: []agent.Finding{{Query: q, Title: "Moss", URL: u, Content: "As remembered.", Confidence: "low"}},
		Signals: []agent.SourceSignal{{URL: u, Domain: "walled.example", Status: "unverified", Code: "403"}}}, nil
}

func (refusedCopiesStub) ReplaceUnread(_ context.Context, q string, _ []agent.SourceSignal) (*agent.ResearchDetail, error) {
	det := &agent.ResearchDetail{}
	for _, u := range []string{"https://copies.example/moss", "https://copies.example/fern"} {
		det.Findings = append(det.Findings, agent.Finding{Query: q, URL: u})
		det.Signals = append(det.Signals, agent.SourceSignal{URL: u, Domain: "copies.example", Status: "dropped", Code: "403"})
	}
	return det, nil
}

func TestKBDomainsCountsReplacementsThatAllFailed(t *testing.T) {
	dir := t.TempDir()
	if _, err := runCLI(t, dir, refusedCopiesStub{}, "-p", "how moss glows", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	for _, c := range oneMeta(t, filepath.Join(dir, "*", "*.json")).Citations {
		if strings.Contains(c.URL, "copies.example") {
			t.Errorf("a page nobody read is cited: %s", c.URL)
		}
	}
	out, err := runDomains(t, "--reports", dir)
	if err != nil || !strings.Contains(out, "copies.example  2 of 2 pages failed") {
		t.Errorf("%v; the site that refused both is not in:\n%s", err, out)
	}
}
