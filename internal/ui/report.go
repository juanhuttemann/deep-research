package ui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// ReportSpec is the shape a report is written in. It is the agent package's
// type, so the plan and the replay trace carry the same one.
type ReportSpec = agent.ReportSpec

// ShapeSettings are the settings that make a ReportSpec, in the order they
// are asked for: what a finished report can be reshaped by.
var ShapeSettings = []string{SettingFormat, SettingWords, SettingPages, SettingTables}

// WithShape is spec with the shape setting key at value. A positive length
// in words or pages puts the other at auto (Setting.Excludes): a reshape
// asked in pages of a report written to a word count is asked in pages.
func WithShape(spec ReportSpec, key, value string) ReportSpec {
	n, _ := strconv.Atoi(value)
	switch key {
	case SettingFormat:
		spec.Format = value
	case SettingTables:
		spec.Tables = value
	case SettingWords:
		spec.Words = n
		if n > 0 {
			spec.Pages = 0
		}
	case SettingPages:
		spec.Pages = n
		if n > 0 {
			spec.Words = 0
		}
	}
	return spec
}

// reportPreset is one format: the length and table amount it asks for, and
// how it organizes the explanation.
type reportPreset struct {
	words  int    // the explanation's length; 0 leaves it to the question
	tables string // a ReportTables value; "" says nothing about tables
	shape  string // the organization, "" for the summarizer's default
	// tabular shapes are made of tables, and mean nothing beside "none".
	tabular bool
	// short shapes are a length as much as an organization, and give way
	// to a length asked for: "keep it short" beside "about 10 pages" left
	// the summarizer two lengths to choose from.
	short bool
	note  string // the choice's note on every surface
}

// reportPresets are the formats by their ReportSpec.Format.
var reportPresets = map[string]reportPreset{
	"brief": {words: 300, tables: "some", note: "≈300 words", short: true,
		shape: "Keep it short: one section with the claims that decide the answer and nothing else, no separate" +
			" section on how the claims bear on it, and the limits in one or two sentences."},
	"detailed": {words: 1500, tables: "many", note: "≈1500 words",
		shape: "Go into depth: sections and sub-sections organized as the question needs, explaining mechanisms, evidence quality, trade-offs and useful examples" +
			" from supported claims. Add detail rather than repeating the answer; quote selectively, and keep limits concise."},
	"table": {tables: "many", note: "tables first", tabular: true,
		shape: "Lead with tables: after a sentence under the first heading, the comparison in tables, prose only" +
			" to connect and qualify them. A question with no alternatives to compare gets tables of the figures," +
			" dates or positions the evidence gives, not an invented comparison."},
}

// tableLines are what each table amount asks for.
var tableLines = map[string]string{
	"none": "No tables: everything in prose.",
	"some": "At most one or two tables, only where alternatives or figures are compared.",
	"many": "A table for each set of alternatives, figures or dimensions the evidence compares.",
}

// reportShape is the summarizer's "Report shape:" block for spec, appended
// to its input; "" for the standard report, whose input is unchanged. The
// target words count the explanation only: the answer section and the
// fact-check and citation sections are the program's, whatever the length.
// budget is the explanation's words a page target leaves (targetWords), 0
// for a spec with none.
func reportShape(spec ReportSpec, budget int) string {
	if spec == (ReportSpec{}) {
		return ""
	}
	p := reportPresets[spec.Format]
	asked := spec.Words > 0 || spec.Pages > 0
	var lines []string
	// --format table --tables none asked the summarizer both to lead with
	// tables and to write none: the explicit amount wins, and the report is
	// organized as the question needs.
	columns := spec.TableColumns()
	if columns != nil {
		lines = append(lines, "The program writes a comparison table with these columns after the answer: "+strings.Join(columns, ", ")+
			". Do not write that table or repeat its cells: explain what it shows, what decides between the rows and what the"+
			" cells leave out.")
	} else if p.shape != "" && (!p.tabular || spec.Tables != "none") && (!p.short || !asked) {
		lines = append(lines, p.shape)
	}
	if l := lengthLine(spec, p, budget); l != "" {
		lines = append(lines, l)
	}
	// A table amount given beside the format replaces the format's own.
	t := tableLines[cmp.Or(spec.Tables, p.tables)]
	if columns != nil {
		t = "No other table, unless it shows figures the program's does not."
	}
	if t != "" {
		lines = append(lines, t)
	}
	lines = append(lines, "Whatever the shape: open with a ## heading and a sentence of prose under it, never"+
		" a table; keep the limits that change the answer; the rules for links, quotes and which claims to state"+
		" are unchanged.")
	return "\nReport shape, to follow over the default organization:\n- " + strings.Join(lines, "\n- ") + "\n"
}

// lengthLine is the shape's length: a page target's budget, the words
// asked, or the format's own; "" for none.
func lengthLine(spec ReportSpec, p reportPreset, budget int) string {
	if spec.Pages > 0 {
		// A target, not a quota: padding to a page count is the failure a
		// length in pages invites, and the evidence decides first.
		return fmt.Sprintf("About %d words for the explanation, not counting the answer section the program writes:"+
			" the reader asked for a PDF of about %d %s with its sources, and the program's own sections fill the rest."+
			" Use the length for the detail the checked claims support (mechanisms, figures, examples, trade-offs,"+
			" disagreements, limits); where they run out, end shorter rather than repeat a point or state what they"+
			" do not support.", budget, spec.Pages, plural(spec.Pages, "page", "pages"))
	}
	words := cmp.Or(spec.Words, p.words)
	if words == 0 {
		return ""
	}
	return fmt.Sprintf("About %d words for the explanation, not counting the answer section the program writes.", words)
}
