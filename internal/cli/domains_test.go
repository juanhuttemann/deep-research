package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// domainsSession is a session at the ask prompt, reading lines, so loop
// routes each as typed and says its answers on stderr.
func domainsSession(t *testing.T, lines string) (*session, *strings.Builder) {
	t.Helper()
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var errOut strings.Builder
	cmd.SetOut(io.Discard)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(lines))
	s := newSession(cmd, Deps{}, false)
	s.run = "open.json"
	return s, &errOut
}

func flagDomains(t *testing.T, s *session) ([]string, bool) {
	t.Helper()
	got, _ := s.cmd.Flags().GetStringSlice("domains")
	return got, s.cmd.Flags().Lookup("domains").Changed
}

// /domains sets the list later runs search, as --domains does, checked and
// reduced to hosts; clear and off go back to the whole web.
func TestSessionDomainsSetAndClear(t *testing.T) {
	s, out := domainsSession(t, "/domains https://www.Example.com/docs, example.org example.com\n")
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	got, changed := flagDomains(t, s)
	if !slices.Equal(got, []string{"example.com", "example.org"}) || !changed {
		t.Fatalf("after /domains: %v (changed %v), want [example.com example.org] changed", got, changed)
	}
	if !strings.Contains(out.String(), "only these sites: example.com, example.org") {
		t.Errorf("no confirmation: %q", out.String())
	}
	for _, word := range []string{"clear", "OFF"} {
		_ = s.cmd.Flags().Set("domains", "example.com")
		s.domains(" " + word)
		if got, changed := flagDomains(t, s); len(got) != 0 || changed {
			t.Errorf("/domains %s left %v (changed %v)", word, got, changed)
		}
	}
}

// A list set again replaces the one before: the flag's own Set appends.
func TestSessionDomainsReplaces(t *testing.T) {
	s, _ := domainsSession(t, "/domains a.example.com\n/domains b.example.com\n")
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	if got, _ := flagDomains(t, s); !slices.Equal(got, []string{"b.example.com"}) {
		t.Errorf("domains = %v, want [b.example.com]", got)
	}
}

// A host that would not pass a run's check is said at once, with the
// check's reason, and the list stays as it was.
func TestSessionDomainsRejectsInvalid(t *testing.T) {
	s, out := domainsSession(t, "/domains example.com\n/domains example.org, localhost\n")
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	if got, _ := flagDomains(t, s); !slices.Equal(got, []string{"example.com"}) {
		t.Errorf("domains = %v, want [example.com] kept", got)
	}
	_, want := agent.ParseDomains([]string{"localhost"})
	if want == nil || !strings.Contains(out.String(), "error: "+want.Error()) {
		t.Errorf("output lacks the check's error %v: %q", want, out.String())
	}
}

// Bare /domains says what the next run searches and how to change it.
func TestSessionDomainsBareSaysCurrent(t *testing.T) {
	s, out := domainsSession(t, "/domains\n/domains example.com\n/domains\n")
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"searching the whole web; /domains", "only these sites: example.com; /domains clear"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q: %q", want, out.String())
		}
	}
}

// /resume runs a checkpoint on the sites it was made with: a run takes a
// list given over its plan's, so a /domains list replaced them in silence.
// Here the checkpoint searched the whole web, and the stub can check no
// site, so a list that leaked in fails the run. The session's list is back
// after it, for the next new run.
func TestSessionResumeIgnoresSessionDomains(t *testing.T) {
	dir := t.TempDir()
	tr := replay.Trace{
		Version:  1,
		Question: "q",
		Mode:     "quick",
		Plan:     []agent.SubTopic{{ID: "1", Name: "a", Query: "qa"}},
		Searches: []replay.Search{{Query: "qa", Result: &agent.ResearchDetail{Findings: []agent.Finding{{URL: "https://example.com", Title: "t", Content: "c", Status: "ok"}}}}},
	}
	raw, _ := json.Marshal(tr)
	partial := filepath.Join(dir, "run.abc.partial.json")
	if err := os.WriteFile(partial, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	d := Deps{Assistant: always(&effortStub{}), Config: cfg}
	cmd := New(func() (Deps, error) { return d, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	_ = cmd.Flags().Set("reports", dir)
	_ = cmd.Flags().Set("silent", "true")

	s := newSession(cmd, d, true)
	s.in = bufio.NewScanner(strings.NewReader(""))
	s.domains("example.org, example.net")
	s.note = ""
	s.resumeRun(partial)
	if strings.Contains(s.note, "failed") || strings.Contains(s.note, "error") {
		t.Errorf("resumed run took the session's sites: %q", s.note)
	}
	if got, changed := flagDomains(t, s); !slices.Equal(got, []string{"example.org", "example.net"}) || !changed {
		t.Errorf("session domains after resume = %v (changed %v), want [example.org example.net] restored", got, changed)
	}
}

// A --domains list is kept as typed, and a run reduces it to hosts: the
// screen says the hosts the run will search, not a URL and a host twice.
func TestSessionSitesAreTheRunsHosts(t *testing.T) {
	s, out := domainsSession(t, "/domains\n")
	_ = s.cmd.Flags().Set("domains", "https://www.example.com/docs,example.com,example.org")
	if got, err := s.sites(); err != nil || !slices.Equal(got, []string{"example.com", "example.org"}) {
		t.Errorf("sites() = %v, %v, want [example.com example.org]", got, err)
	}
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "only these sites: example.com, example.org;") {
		t.Errorf("bare /domains = %q, want the run's two hosts", out.String())
	}
}

// A --domains list a run would refuse is said with its reason under the
// box, until /domains changes it: every run is refused till then, and the
// row alone named the sites as if they applied. A bare /domains says it
// once.
func TestSessionRefusedDomainsAreSaid(t *testing.T) {
	s, out := domainsSession(t, "/domains\n")
	_ = s.cmd.Flags().Set("domains", "example.com,localhost")
	_, want := agent.ParseDomains([]string{"localhost"})
	if note := s.startNotes(""); want == nil || !strings.Contains(note, want.Error()) {
		t.Errorf("start note = %q, want the refusal %v", note, want)
	}
	if got := s.rowSites(); got != nil {
		t.Errorf("row sites = %v, want none for a refused list", got)
	}
	if err := s.loop(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, want.Error()) != 1 || strings.Contains(got, "only these sites") {
		t.Errorf("bare /domains = %q, want the refusal once and no list", got)
	}
	s.domains("example.com")
	if note := s.startNotes(""); note != "" {
		t.Errorf("after a list that passes, start note = %q, want none", note)
	}
	_ = s.cmd.Flags().Set("domains", "localhost")
	said := s.sitesNote()
	if note := s.startNotes(said); note != said {
		t.Errorf("start notes repeat the refusal: %q", note)
	}
}

// Bare /domains on the start screen says a short list in its note; one too
// tall for the screen (twenty long hosts, 80x24) opens as a list that
// scrolls, every host in it: the frame dropped the hosts past its foot and
// the line saying how to clear them.
func TestSessionBareDomainsOpensListWhenTooTall(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	s := newSession(cmd, Deps{}, true)
	var opened *ui.PickOptions
	s.pickKB = func(o ui.PickOptions) ui.PickResult { opened = &o; return ui.PickResult{Row: -1} }

	s.domains("go.dev, pkg.go.dev")
	s.note = ""
	s.domains("")
	if opened != nil || !strings.Contains(s.note, "only these sites: go.dev, pkg.go.dev") {
		t.Fatalf("short list: picker %v, note %q; want the note", opened != nil, s.note)
	}

	var long []string
	for i := range 20 {
		long = append(long, fmt.Sprintf("cloudformation-fips.region-%02d.example-cloud.com", i))
	}
	s.domains(strings.Join(long, ", "))
	s.note = ""
	s.domains("")
	if opened == nil {
		t.Fatalf("20 long hosts: no list opened, note %q", s.note)
	}
	var titles []string
	for _, r := range opened.Rows {
		titles = append(titles, r.Title)
	}
	if !slices.Equal(titles, long) || !strings.Contains(opened.Lead, "/domains clear") {
		t.Errorf("list rows %v lead %q, want every host and the way to clear", titles, opened.Lead)
	}
	if strings.Contains(s.note, "only these sites") {
		t.Errorf("note %q said the list too", s.note)
	}
}
