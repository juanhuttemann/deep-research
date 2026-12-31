package agent

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// ReportSpec is the shape a report is written in: a format preset and the
// targets that override it. The zero value is the standard report, so a
// plan or trace written before reports had a shape still means one. It is
// here, beside SubTopic, because the plan the UI builds and the trace the
// replay package records both carry it.
type ReportSpec struct {
	// Format is the preset: "" (standard), "brief", "detailed" or "table".
	Format string `json:"format,omitempty"`
	// Words is the explanation's approximate length; 0 leaves it to Format.
	Words int `json:"words,omitempty"`
	// Tables is how much goes in tables: "" (the format's), "none", "some"
	// or "many".
	Tables string `json:"tables,omitempty"`
	// Pages is the PDF's approximate length in pages, its citations
	// included; 0 leaves it to Format or Words. It is the other way to ask
	// for a length, so a spec never has both: the explanation's word budget
	// is derived from it when the report is written, from the real layout.
	Pages  int  `json:"pages,omitempty"`
	Images bool `json:"images,omitempty"`
	// Columns are the columns asked for in the table format's table, comma
	// separated: one string, so that specs still compare with ==. They are
	// kept beside another format, where they do nothing (TableColumns): a
	// format changed on review and changed back keeps them.
	Columns string `json:"columns,omitempty"`
}

// ReportFormats are the format presets, the standard one first.
var ReportFormats = []string{"standard", "brief", "detailed", "table"}

// ReportTables are the table amounts, the format's own (auto) first.
var ReportTables = []string{"auto", "none", "some", "many"}

// MaxReportWords bounds a word target: past it the summarizer's output limit,
// not the target, decides the length.
const MaxReportWords = 6000

// MaxReportPages bounds a page target. The pages are a length the
// summarizer aims at in one call; past about twenty its output limit and
// the evidence a run gathers, not the target, decide the length.
const MaxReportPages = 20

// ErrTwoLengths is a spec with both a word and a page target: they are two
// ways to ask for one length, and either would contradict the other.
var ErrTwoLengths = errors.New("a report takes a length in words or in pages, not both: set the other to 0 (auto)")

// MaxReportColumns and maxColumnChars bound the columns asked for: past them a
// table does not fit a page.
const (
	MaxReportColumns = 8
	maxColumnChars   = 60
)

// TableColumns are the columns the program's table has, nil when the spec has
// none or asks for no table.
func (s ReportSpec) TableColumns() []string {
	if s.Columns == "" || s.Format != "table" || s.Tables == "none" {
		return nil
	}
	return strings.Split(s.Columns, ",")
}

// parseColumns is a column list in its one spelling: names trimmed, empty and
// repeated ones left out.
func parseColumns(list string) (string, error) {
	var out []string
	for _, c := range strings.Split(list, ",") {
		c = strings.Join(strings.Fields(c), " ")
		if c == "" || slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, c) }) {
			continue
		}
		if utf8.RuneCountInString(c) > maxColumnChars {
			return "", fmt.Errorf("report column %q is longer than %d characters", c, maxColumnChars)
		}
		out = append(out, c)
	}
	if len(out) > MaxReportColumns {
		return "", fmt.Errorf("%d report columns asked for: at most %d", len(out), MaxReportColumns)
	}
	return strings.Join(out, ","), nil
}

// Normalized is s checked and in its one spelling: "standard" and "auto" are
// stored as "", so a default run's spec is the zero value whichever channel
// named the default, and the summarizer is sent no shape for it.
func (s ReportSpec) Normalized() (ReportSpec, error) {
	f := strings.ToLower(strings.TrimSpace(s.Format))
	if f != "" && !slices.Contains(ReportFormats, f) {
		return ReportSpec{}, fmt.Errorf("report format %q is not one of %s", s.Format, strings.Join(ReportFormats, ", "))
	}
	t := strings.ToLower(strings.TrimSpace(s.Tables))
	if t != "" && !slices.Contains(ReportTables, t) {
		return ReportSpec{}, fmt.Errorf("report tables %q is not one of %s", s.Tables, strings.Join(ReportTables, ", "))
	}
	if s.Words < 0 || s.Words > MaxReportWords {
		return ReportSpec{}, fmt.Errorf("report words %d is not between 0 (the format's) and %d", s.Words, MaxReportWords)
	}
	if s.Pages < 0 || s.Pages > MaxReportPages {
		return ReportSpec{}, fmt.Errorf("report pages %d is not between 0 (auto) and %d", s.Pages, MaxReportPages)
	}
	if s.Words > 0 && s.Pages > 0 {
		return ReportSpec{}, ErrTwoLengths
	}
	columns, err := parseColumns(s.Columns)
	if err != nil {
		return ReportSpec{}, err
	}
	if f == ReportFormats[0] {
		f = ""
	}
	if t == ReportTables[0] {
		t = ""
	}
	return ReportSpec{Format: f, Words: s.Words, Tables: t, Pages: s.Pages, Images: s.Images, Columns: columns}, nil
}
