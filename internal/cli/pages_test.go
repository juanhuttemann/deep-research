package cli

import (
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// Words and pages are one length asked two ways. Given for one run, one
// replaces the other's configured default; given together, both positive,
// they are refused with what to do, and 0 for one of them is no conflict.
func TestPagesFlagOverTheConfiguredWords(t *testing.T) {
	for _, tc := range []struct {
		base  ui.ReportSpec
		flags []string
		want  ui.ReportSpec
		err   bool
	}{
		{ui.ReportSpec{Words: 1000}, []string{"--pages=10"}, ui.ReportSpec{Pages: 10}, false},
		{ui.ReportSpec{Format: "detailed", Pages: 10}, []string{"--words=800"}, ui.ReportSpec{Format: "detailed", Words: 800}, false},
		{ui.ReportSpec{Words: 1000}, []string{"--pages=0"}, ui.ReportSpec{Words: 1000}, false},
		{ui.ReportSpec{}, []string{"--words=0", "--pages=10"}, ui.ReportSpec{Pages: 10}, false},
		{ui.ReportSpec{}, []string{"--words=800", "--pages=10"}, ui.ReportSpec{}, true},
		{ui.ReportSpec{}, []string{"--pages=21"}, ui.ReportSpec{}, true},
	} {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		if err := cmd.ParseFlags(tc.flags); err != nil {
			t.Fatal(err)
		}
		got, err := reportSpec(cmd, tc.base)
		if (err != nil) != tc.err || !tc.err && got != tc.want {
			t.Errorf("%+v %v: %+v, %v; want %+v (error %v)", tc.base, tc.flags, got, err, tc.want, tc.err)
		}
		if tc.err && len(tc.flags) == 2 && !strings.Contains(err.Error(), "not both") {
			t.Errorf("%v: %v, want the help that says to set one to auto", tc.flags, err)
		}
	}
}

// /pages after /words on the start screen is a length in pages, said so,
// and the run takes it; /words after /pages is one in words.
func TestStartScreenPagesPutsWordsAtAuto(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	s := &session{cmd: cmd, home: true}
	s.chooseSetting("/words 1500")
	s.chooseSetting("/pages 10")
	if !strings.Contains(s.note, "words set to auto") {
		t.Errorf("note = %q, want words said to be at auto", s.note)
	}
	if rs := runSettings(cmd, Deps{}); rs.Report != (ui.ReportSpec{Pages: 10}) {
		t.Errorf("report after /words 1500 /pages 10 = %+v", rs.Report)
	}
	if _, err := reportSpec(cmd, ui.ReportSpec{}); err != nil {
		t.Errorf("the run refuses the start screen's choice: %v", err)
	}
	s.chooseSetting("/words 600")
	if rs := runSettings(cmd, Deps{Config: config.Config{Report: agent.ReportSpec{Pages: 5}}}); rs.Report != (ui.ReportSpec{Words: 600}) {
		t.Errorf("report after /words 600 = %+v", rs.Report)
	}
}

// /reshape takes a length in pages typed as 10p or 10pages, which puts the
// report's own words at auto.
func TestTypedShapeTakesPages(t *testing.T) {
	for typed, want := range map[string]ui.ReportSpec{
		"10p":              {Pages: 10},
		"detailed 15pages": {Format: "detailed", Pages: 15},
		"400":              {Words: 400},
	} {
		got, err := typedShape(strings.Fields(typed), ui.ReportSpec{Words: 1200})
		if err != nil || got != want {
			t.Errorf("/reshape %s: %+v, %v; want %+v", typed, got, err, want)
		}
	}
	for _, bad := range []string{"p", "10x", "400 10p"} {
		if _, err := typedShape(strings.Fields(bad), ui.ReportSpec{}); err == nil {
			t.Errorf("/reshape %s was taken", bad)
		}
	}
}

// A length set only in config.yaml goes as a typed one does, and is said to:
// /pages 10 over report_words: 1500 runs in pages, with the notice.
func TestStartScreenPagesOverConfiguredWordsSaysSo(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	d := Deps{Config: config.Config{Report: agent.ReportSpec{Words: 1500}}}
	s := &session{cmd: cmd, d: d, home: true}
	s.chooseSetting("/pages 10")
	if !strings.Contains(s.note, "words set to auto") {
		t.Errorf("note = %q, want words said to be at auto", s.note)
	}
	if rs := runSettings(cmd, d); rs.Report != (ui.ReportSpec{Pages: 10}) {
		t.Errorf("report = %+v, want 10 pages", rs.Report)
	}
	s.note = ""
	s.chooseSetting("/pages 15")
	if s.note != "" {
		t.Errorf("a second /pages said %q with words already at auto", s.note)
	}
}
