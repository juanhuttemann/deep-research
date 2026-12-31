package ui

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// ReportTable is a table-format run's checked claims as rows and columns: one
// row per option, one cell per column. The program makes it from the claims,
// so a cell says what the fact-check left of it and never what a model wrote
// into a Markdown table.
type ReportTable struct {
	Columns []string   `json:"columns"`
	Rows    []TableRow `json:"rows"`
}

// TableRow is one option's cells, in the columns' order, and every source they
// rest on.
type TableRow struct {
	Item    string      `json:"item"`
	Cells   []TableCell `json:"cells"`
	Sources []string    `json:"sources,omitempty"`
}

// TableCell is what the checked claims say of one column of one row.
type TableCell struct {
	Column string `json:"column"`
	Status string `json:"status"`
	// Values are the claims behind the cell. Those of a not_confirmed cell
	// failed the fact-check, and are here for the record only.
	Values []TableValue `json:"values,omitempty"`
}

// TableValue is one claim in a cell, or a passage quoted against it, which has
// the claim's ID and Quote set.
type TableValue struct {
	Claim  string `json:"claim"`
	Text   string `json:"text"`
	Status string `json:"status"`
	Quote  bool   `json:"quote,omitempty"`
	// Disputed marks a side of a disagreement, in a cell that has one.
	Disputed bool     `json:"disputed,omitempty"`
	Sources  []string `json:"sources,omitempty"`
}

// The states of a cell.
const (
	cellSupported   = "supported"
	cellDisputed    = "disputed"
	cellUnconfirmed = "not_confirmed"
	cellMissing     = "missing"
)

// otherColumn holds the claims with no criterion when nobody named columns.
const otherColumn = "Other"

// openConflicts are the disagreements the fact-check left standing: the
// claims of each that it did not reject, where that leaves two or more.
func openConflicts(a *agent.Analysis) [][]string {
	stands := map[string]bool{}
	for _, c := range a.Claims {
		stands[c.ID] = c.Status == statusSupported || c.Status == statusPartial || c.Status == statusDisputed
	}
	var out [][]string
	for _, c := range a.Conflicts {
		var ids []string
		for _, id := range c.Claims {
			if stands[id] && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) > 1 {
			out = append(out, ids)
		}
	}
	return out
}

// credited is a with each supported claim's sources the pages its supporting
// passages are on. The check reads a claim against every page of its batch, so
// it can confirm one on a page the analyzer did not list, and the page listed
// may not state it. A claim with no passage keeps its own.
func credited(a *agent.Analysis, fc *agent.FactCheckResult, passages []MetaPassage) *agent.Analysis {
	if fc == nil {
		return a
	}
	pages := map[string][]string{}
	for _, p := range passages {
		if p.Page == "" || p.Verdict >= len(fc.Verdicts) {
			continue
		}
		// Every quote of a supported claim was found (judge), if only in a
		// page's title, which passages does not read.
		if v := fc.Verdicts[p.Verdict]; v.Status == statusSupported {
			pages[v.ID] = appendNew(pages[v.ID], p.Page)
		}
	}
	b := *a
	b.Claims = slices.Clone(a.Claims)
	for i := range b.Claims {
		if c := &b.Claims[i]; c.Computed == "" && c.Status == statusSupported && len(pages[c.ID]) > 0 {
			c.Sources = pages[c.ID]
		}
	}
	sourceComputed(&b)
	return &b
}

// disputes gives both sides of what the sources disagree on.
type disputes struct {
	// claims are the run's, credited to the pages that support them.
	claims  map[string]agent.Claim
	sides   map[string][]string
	against map[string][]TableValue
}

func newDisputes(a *agent.Analysis, fc *agent.FactCheckResult, passages []MetaPassage) *disputes {
	d := &disputes{claims: map[string]agent.Claim{}, sides: map[string][]string{}, against: map[string][]TableValue{}}
	for _, c := range credited(a, fc, passages).Claims {
		if _, dup := d.claims[c.ID]; !dup {
			d.claims[c.ID] = c
		}
	}
	for _, ids := range openConflicts(a) {
		for _, id := range ids {
			d.sides[id] = append(d.sides[id], ids...)
		}
	}
	for _, c := range a.Claims {
		if c.Status == statusDisputed {
			d.against[c.ID] = d.quotedAgainst(c, fc, passages)
		}
	}
	return d
}

// quotedAgainst are the passages the check read against a disputed claim:
// those on pages it does not cite, or all of them when its own pages disagree.
// One that a claim named against it was checked by is that claim's, and not
// repeated.
func (d *disputes) quotedAgainst(c agent.Claim, fc *agent.FactCheckResult, passages []MetaPassage) []TableValue {
	var other, cited []TableValue
	named := map[string][]MetaPassage{}
	for _, p := range passages {
		if id, ok := passageOf(p, fc); ok && id != c.ID && slices.Contains(d.sides[c.ID], id) {
			named[p.Page] = append(named[p.Page], p)
		}
	}
	for _, p := range passages {
		if id, ok := passageOf(p, fc); !ok || id != c.ID ||
			slices.ContainsFunc(named[p.Page], func(n MetaPassage) bool { return sameWords(n.Quote, p.Quote) }) {
			continue
		}
		v := TableValue{Claim: c.ID, Text: clipQuote(p.Quote), Status: statusDisputed, Quote: true, Sources: []string{p.Page}}
		if citesPage(c, p.Page) {
			cited = append(cited, v)
		} else {
			other = append(other, v)
		}
	}
	// With a side named, a quote of the claim's own page is most often its
	// support, not a third side.
	if len(other) > 0 || len(d.sides[c.ID]) > 0 {
		return other
	}
	return cited
}

// passageOf is the ID of the claim a passage found on its page was quoted for.
func passageOf(p MetaPassage, fc *agent.FactCheckResult) (string, bool) {
	if fc == nil || !p.Located || p.Page == "" || p.Verdict >= len(fc.Verdicts) {
		return "", false
	}
	return fc.Verdicts[p.Verdict].ID, true
}

// sameWords reports whether one quote holds the other, in whole words: "costs
// 10" is not in "costs 100".
func sameWords(a, b string) bool {
	a, b = " "+wordKey(a)+" ", " "+wordKey(b)+" "
	return strings.TrimSpace(a) != "" && strings.TrimSpace(b) != "" && (strings.Contains(a, b) || strings.Contains(b, a))
}

// maxQuoteChars bounds a quote the program prints.
const maxQuoteChars = 300

func clipQuote(q string) string {
	q = OneLine(q)
	if r := []rune(q); len(r) > maxQuoteChars {
		return strings.TrimSpace(string(r[:maxQuoteChars])) + "…"
	}
	return q
}

// disputed reports whether the sources disagree on the claim id.
func (d *disputes) disputed(id string) bool {
	return len(d.sides[id]) > 0 || d.claims[id].Status == statusDisputed
}

// values are the claim id and all that stands against it.
func (d *disputes) values(id string) []TableValue {
	return d.stated(appendNew([]string{id}, d.sides[id]...))
}

// stated are the claims ids, then what the check quoted against any of them.
func (d *disputes) stated(ids []string) []TableValue {
	var out, quotes []TableValue
	for _, id := range ids {
		out = append(out, claimValue(d.claims[id]))
		quotes = append(quotes, d.against[id]...)
	}
	return append(out, quotes...)
}

// claimValue is a claim as the program prints it, a hedged one marked so: the
// claim's own words may not say how firmly its source does.
func claimValue(c agent.Claim) TableValue {
	text := factText(c.Text)
	if hedged(c) {
		text += " (" + c.AssertionStrength + ")"
	}
	return TableValue{Claim: c.ID, Text: text, Status: c.Status, Sources: c.Sources}
}

// buildTable is the claims as a table with the columns asked for, or with the
// claims' own criteria when none were. subject names the row of an analysis
// that compares nothing. One with no claims, or a run that ended before it had
// an analysis (a nil), has the columns asked for and no rows, and nil when none
// were.
func buildTable(a *agent.Analysis, fc *agent.FactCheckResult, passages []MetaPassage, columns []string, subject string) *ReportTable {
	if a == nil || len(a.Claims) == 0 {
		if len(columns) == 0 {
			return nil
		}
		return &ReportTable{Columns: columns, Rows: []TableRow{}}
	}
	if len(columns) == 0 {
		columns = claimColumns(a.Claims)
	}
	t := &ReportTable{Columns: columns, Rows: []TableRow{}}
	at := map[string]int{}
	for i, c := range columns {
		at[columnKey(c)] = i
	}
	general := subject
	if slices.ContainsFunc(a.Claims, func(c agent.Claim) bool { return factText(c.Option) != "" }) {
		general = label(a, "row_general")
	}
	d := newDisputes(a, fc, passages)
	for _, r := range tableRows(a.Claims, at) {
		row := TableRow{Item: cmp.Or(r.name, general)}
		for i, col := range columns {
			cell := d.cell(col, r.cells[i])
			for _, v := range cell.Values {
				row.Sources = appendNew(row.Sources, v.Sources...)
			}
			row.Cells = append(row.Cells, cell)
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func appendNew(list []string, more ...string) []string {
	for _, s := range more {
		if !slices.Contains(list, s) {
			list = append(list, s)
		}
	}
	return list
}

func columnKey(s string) string { return cmp.Or(wordKey(s), strings.ToLower(oneLine(s))) }

// claimColumns are the claims' criteria in the order first named, and a last
// one for claims with none.
func claimColumns(claims []agent.Claim) []string {
	var out []string
	seen, bare := map[string]bool{}, false
	for _, c := range claims {
		name := factText(c.Criterion)
		if name == "" {
			bare = true
		} else if !seen[columnKey(name)] {
			seen[columnKey(name)] = true
			out = append(out, name)
		}
	}
	if bare && !seen[columnKey(otherColumn)] {
		out = append(out, otherColumn)
	}
	return out
}

type claimRow struct {
	name  string
	cells map[int][]string // claim IDs by column
}

// tableRows files each claim under its option and column. Every option has a
// row, whether or not a column asked for says anything of it; claims with no
// option share the last, which is there only when one falls in a column.
func tableRows(claims []agent.Claim, columns map[string]int) []*claimRow {
	var out []*claimRow
	rows, general := map[string]*claimRow{}, &claimRow{cells: map[int][]string{}}
	for _, c := range claims {
		row, name := general, factText(c.Option)
		if name != "" {
			if row = rows[columnKey(name)]; row == nil {
				row = &claimRow{name: name, cells: map[int][]string{}}
				rows[columnKey(name)] = row
				out = append(out, row)
			}
		}
		if i, ok := columns[columnKey(cmp.Or(factText(c.Criterion), otherColumn))]; ok {
			row.cells[i] = appendNew(row.cells[i], c.ID)
		}
	}
	if len(general.cells) > 0 || len(out) == 0 {
		out = append(out, general)
	}
	return out
}

// cell is what the claims ids leave a cell saying: what the sources disagree
// on with both sides, else what passed the check, else that nothing did.
func (d *disputes) cell(column string, ids []string) TableCell {
	out := TableCell{Column: column, Status: cellMissing}
	var disputed, passed, failed []TableValue
	for _, id := range ids {
		switch c := d.claims[id]; {
		case d.disputed(id):
			for _, v := range d.values(id) {
				if !slices.ContainsFunc(disputed, func(o TableValue) bool { return o.Claim == v.Claim && o.Text == v.Text }) {
					v.Disputed = true
					disputed = append(disputed, v)
				}
			}
		case c.Status == statusSupported:
			passed = append(passed, claimValue(c))
		default:
			failed = append(failed, claimValue(c))
		}
	}
	switch {
	case len(disputed) > 0:
		out.Status, out.Values = cellDisputed, append(disputed, passed...)
	case len(passed) > 0:
		out.Status, out.Values = cellSupported, passed
	case len(failed) > 0:
		out.Status, out.Values = cellUnconfirmed, failed
	}
	return out
}

// comparisonSection is the table as the report prints it, "" for none.
func comparisonSection(a *agent.Analysis, t *ReportTable) string {
	if t == nil {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s\n\n| %s |", label(a, "comparison"), mdText(label(a, "option")))
	for _, c := range t.Columns {
		fmt.Fprintf(&sb, " %s |", mdText(c))
	}
	sb.WriteString("\n|" + strings.Repeat(" --- |", len(t.Columns)+1) + "\n")
	for _, r := range t.Rows {
		fmt.Fprintf(&sb, "| %s |", mdText(r.Item))
		for _, c := range r.Cells {
			fmt.Fprintf(&sb, " %s |", cellMarkdown(a, c))
		}
		sb.WriteString("\n")
	}
	if len(t.Rows) == 0 {
		sb.WriteString("\n_" + label(a, "table_empty") + "_\n")
	}
	return sb.String()
}

func cellMarkdown(a *agent.Analysis, c TableCell) string {
	return cellSays(a, c, "**"+label(a, "cell_disputed")+"**", func(v TableValue) string {
		// A pipe in an address would end the cell.
		return valueMarkdown(v) + strings.ReplaceAll(sourceLinks(v.Sources), "|", `\|`)
	})
}

// cellText is a cell for the CSV.
func cellText(a *agent.Analysis, c TableCell) string {
	return cellSays(a, c, label(a, "cell_disputed"), func(v TableValue) string {
		if v.Quote {
			return "“" + v.Text + "”"
		}
		return v.Text
	})
}

// cellSays is a cell in words: its state, or its values as say writes them,
// the sides of a disagreement first and marked.
func cellSays(a *agent.Analysis, c TableCell, disputed string, say func(TableValue) string) string {
	switch c.Status {
	case cellMissing:
		return label(a, "cell_missing")
	case cellUnconfirmed:
		return label(a, "cell_unconfirmed")
	}
	var sides, passed []string
	for _, v := range c.Values {
		if v.Disputed {
			sides = append(sides, say(v))
		} else {
			passed = append(passed, say(v))
		}
	}
	if len(sides) > 0 {
		passed = append([]string{disputed + ": " + strings.Join(sides, " / ")}, passed...)
	}
	return strings.Join(passed, "; ")
}

func valueMarkdown(v TableValue) string {
	if v.Quote {
		return "“" + mdText(v.Text) + "”"
	}
	return mdText(v.Text)
}

// sourceLinks are the sources as links named by their sites, each after a
// space.
func sourceLinks(urls []string) string {
	var sb strings.Builder
	for _, u := range urls {
		if s := schemeOf(u); s == "http" || s == "https" {
			fmt.Fprintf(&sb, " [%s](%s)", citeLabel.Replace(cmp.Or(siteName(u), u)), citeTarget.Replace(u))
		}
	}
	return sb.String()
}

// unmatchedColumns are the columns asked for that none of the claims is about.
func unmatchedColumns(a *agent.Analysis, columns []string) []string {
	have := map[string]bool{}
	for _, c := range a.Claims {
		have[columnKey(factText(c.Criterion))] = true
	}
	var out []string
	for _, c := range columns {
		if !have[columnKey(c)] {
			out = append(out, c)
		}
	}
	return out
}

// table is the table of a saved table-format run: the one it kept, or made
// from its claims for a run from before it did. Nil for any other run.
func (m *Meta) table() *ReportTable {
	if m.Table != nil || m.ReportSpec.Format != "table" {
		return m.Table
	}
	return buildTable(m.Analysis, m.FactCheck, m.Passages, m.ReportSpec.TableColumns(), cmp.Or(m.Title, m.Question))
}

// tableCSV is the run's table as CSV: for each column its text, its status,
// and the claims and sources behind it.
func tableCSV(m *Meta) ([]byte, error) {
	if m.ReportSpec.Format != "table" {
		return nil, errors.New("--csv is for a run with --format table; drsh reshape --format table writes this one as one")
	}
	t := m.table()
	if t == nil {
		return nil, errors.New("this run has no checked claims to make a table of")
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	head := []string{label(m.Analysis, "option")}
	for _, c := range t.Columns {
		head = append(head, c, c+" status", c+" claims", c+" sources")
	}
	records := [][]string{head}
	for _, r := range t.Rows {
		rec := []string{r.Item}
		for _, c := range r.Cells {
			var ids, urls []string
			for _, v := range c.Values {
				ids, urls = appendNew(ids, v.Claim), appendNew(urls, v.Sources...)
			}
			rec = append(rec, cellText(m.Analysis, c), c.Status, strings.Join(ids, " "), strings.Join(urls, " "))
		}
		records = append(records, rec)
	}
	for _, rec := range records {
		for i := range rec {
			rec[i] = plainCell(rec[i])
		}
	}
	err := w.WriteAll(records)
	return buf.Bytes(), err
}

// plainCell keeps a spreadsheet from running a cell as a formula: the text
// came from web pages.
func plainCell(s string) string {
	if t := strings.TrimLeft(s, " \t\r\n"); t != s && t != "" && strings.ContainsRune("=+-@", rune(t[0])) ||
		s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
