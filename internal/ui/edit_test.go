package ui

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// editRun writes a finished run and returns its .json path and record.
func editRun(t *testing.T) (string, *Meta) {
	t.Helper()
	m := Meta{Question: "Is Acme worth it?", Confidence: "high",
		Report:    "## Background\n\nAcme was founded in 1990.\n\n## Price\n\nAcme costs 12 euros ([docs](https://a.example/acme)).",
		Citations: []MetaCitation{{Title: "Acme docs", URL: "https://a.example/acme", Status: "ok"}},
		Pages:     map[string]string{"https://a.example/acme": "Acme costs 12 euros and ships worldwide."}}
	path, err := saveMeta(m, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path, &m
}

func newTestEditor(t *testing.T, path string, m *Meta) *Editor {
	t.Helper()
	e, err := NewEditor(path, m)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// An edit is proposed, amended, saved and undone; the original's files are
// never touched, and each step says what it did.
func TestEditLifecycle(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	proposeAndAmend(t, e)
	saveRevisionOne(t, e, path, m)
	undoToOriginal(t, e)
}

func proposeAndAmend(t *testing.T, e *Editor) {
	t.Helper()
	e.Begin()
	d, err := e.Propose([]Replace{{Find: "## Background\n\nAcme was founded in 1990.\n\n", With: ""}}, "cut the background", false)
	if err != nil {
		t.Fatal(err)
	}
	if !hasLine(d, "-", "## Background") || !hasLine(d, "-", "Acme was founded in 1990.") {
		t.Errorf("diff %+v does not remove the background", d)
	}
	// "Keep the price heading" amends the pending edit, not the saved report.
	if _, err := e.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	o := e.End()
	if !o.Pending || o.Note != "proposed an edit; revised the proposed edit" || o.Revision != 0 {
		t.Errorf("outcome = %+v", o)
	}
	if s := e.State(); !strings.Contains(s, "pending") || !strings.Contains(s, "## Cost") {
		t.Errorf("state = %q, want the pending edit", s)
	}
}

func saveRevisionOne(t *testing.T, e *Editor, path string, m *Meta) {
	t.Helper()
	e.Begin()
	r, err := e.Save()
	if err != nil {
		t.Fatal(err)
	}
	o := e.End()
	if r.N != 1 || o.Pending || !o.Changed || o.Revision != 1 || o.Note != "saved revision 1" {
		t.Errorf("save: rev %d, outcome %+v", r.N, o)
	}
	if strings.Contains(r.Report, "Background") || !strings.Contains(r.Report, "## Cost") {
		t.Errorf("saved report = %q", r.Report)
	}
	if !strings.Contains(e.Overview(), "Revision 1") || strings.Contains(e.Overview(), "founded in 1990") {
		t.Errorf("the overview is not the revision in effect:\n%s", e.Overview())
	}
	checkRevisionFiles(t, path, m, r)
}

func checkRevisionFiles(t *testing.T, path string, m *Meta, r Revision) {
	t.Helper()
	md, err := os.ReadFile(filepath.Join(filepath.Dir(path), r.MD))
	if err != nil || !strings.Contains(string(md), "_Revision 1, edited in conversation") || strings.Contains(string(md), "founded") {
		t.Errorf("revision export = %q, %v", md, err)
	}
	if r.PDF == "" {
		t.Error("no PDF was written for the revision")
	}
	if orig, _ := LoadMeta(path); orig.Report != m.Report {
		t.Error("the run's own .json was rewritten")
	}
}

func undoToOriginal(t *testing.T, e *Editor) {
	t.Helper()
	e.Begin()
	if _, err := e.Undo(); err != nil {
		t.Fatal(err)
	}
	o := e.End()
	if o.Revision != 0 || !o.Changed || !strings.Contains(o.Note, "undid revision 1") {
		t.Errorf("undo outcome = %+v", o)
	}
	if _, err := e.Undo(); err == nil {
		t.Error("an undo with nothing saved succeeded")
	}
}

func hasLine(d []DiffLine, op, text string) bool {
	for _, l := range d {
		if l.Op == op && l.Text == text {
			return true
		}
	}
	return false
}

// A proposal made before another session saved is refused, and dropped when
// the next turn begins: saved, it would undo the other session's edit.
// Comparing the revision in effect alone let it through after a save and an
// undo in between.
func TestStaleProposalIsRefused(t *testing.T) {
	path, m := editRun(t)
	a, b := newTestEditor(t, path, m), newTestEditor(t, path, m)
	if _, err := a.Propose([]Replace{{Find: "1990", With: "1991"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Propose([]Replace{{Find: "12 euros", With: "13 euros"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Save(); !errors.Is(err, ErrStale) {
		t.Fatalf("a stale save = %v, want ErrStale", err)
	}
	if a.proposal != nil {
		t.Error("the stale proposal is still pending")
	}

	// Begin drops it too, before the model is asked to save it.
	if _, err := a.Propose([]Replace{{Find: "1990", With: "1991"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Propose([]Replace{{Find: "12 euros", With: "14 euros"}}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Save(); err != nil {
		t.Fatal(err)
	}
	if !a.Begin() || a.proposal != nil {
		t.Error("Begin kept a proposal another session's save made stale")
	}
	if o := a.End(); !strings.Contains(o.Note, "another session") {
		t.Errorf("outcome = %+v, want the drop said", o)
	}
}

// The same proposal saved twice (a retried click) is saved once.
func TestDuplicateSaveIsOne(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	if _, err := e.Propose([]Replace{{Find: "1990", With: "1991"}}, "", false); err != nil {
		t.Fatal(err)
	}
	p := e.proposal
	r1, _, err := SaveRevision(path, m, p.Head, p.Report, "")
	if err != nil {
		t.Fatal(err)
	}
	r2, _, err := SaveRevision(path, m, p.Head, p.Report, "")
	if err != nil || r2.N != r1.N {
		t.Fatalf("second save = %d, %v; want revision %d again", r2.N, err, r1.N)
	}
	if ed, _ := LoadEdits(path, m); len(ed.Revisions) != 1 || ed.Head != 1 {
		t.Errorf("edits = %+v, want one revision", ed)
	}
}

// An edit may cite only pages the run read: a URL from the model's memory
// is no evidence. A link the report already had stays.
func TestEditRefusesForeignLinks(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	_, err := e.Propose([]Replace{{Find: "Acme was founded in 1990.", With: "Acme was founded in 1990 ([wiki](https://elsewhere.example/acme))."}}, "", false)
	if err == nil || !strings.Contains(err.Error(), "not one of this run's sources") {
		t.Errorf("a foreign link = %v, want refused", err)
	}
	if _, err := e.Propose([]Replace{{Find: "Acme was founded in 1990.", With: "Acme ships worldwide ([docs](https://a.example/acme))."}}, "", false); err != nil {
		t.Errorf("a link to the run's own page was refused: %v", err)
	}
	for _, bad := range []Replace{{Find: "", With: "x"}, {Find: "not there", With: "x"}, {Find: "Acme", With: "x"}} {
		if _, err := e.Propose([]Replace{bad}, "", true); err == nil {
			t.Errorf("edit %+v was applied", bad)
		}
	}
}

// The diff shows what changed and a line either side, with the rest left
// out.
func TestDiffKeepsContext(t *testing.T) {
	a := "one\n\ntwo\n\nthree\n\nfour\n\nfive"
	b := "one\n\ntwo\n\nTHREE\n\nfour\n\nfive"
	got := DiffText(Diff(a, b))
	if want := "  two\n- three\n+ THREE\n  four\n"; got != want {
		t.Errorf("diff =\n%s\nwant\n%s", got, want)
	}
}

// On a terminal an added or removed paragraph wraps under its marker and a
// kept one is cut to a row: unwrapped, a replaced section ran off the
// screen, and the kept lines only place the change.
func TestDiffFitsTheTerminal(t *testing.T) {
	long := strings.Repeat("word ", 30)
	keep := diffRows(DiffLine{" ", long}, 40, false)
	if len(keep) != 1 || dispWidth(keep[0]) > 40 || !strings.HasSuffix(keep[0], "…") {
		t.Errorf("kept line = %q, want one clipped row", keep)
	}
	for _, op := range []string{"-", "+"} {
		if got := diffRows(DiffLine{op, long}, 40, false); strings.Count(strings.Join(got, " "), "word") != 30 {
			t.Errorf("%s line = %q, want every word kept", op, got)
		}
	}
	add := diffRows(DiffLine{"+", long}, 40, false)
	if len(add) < 2 || !strings.HasPrefix(add[0], "  + ") || !strings.HasPrefix(add[1], "    word") {
		t.Errorf("added line = %q, want wrapped under its marker", add)
	}
	for _, r := range add {
		if dispWidth(r) > 40 {
			t.Errorf("row %q is wider than the terminal", r)
		}
	}
	if got := diffRows(DiffLine{"+", long}, 0, false); len(got) != 1 || !strings.Contains(got[0], strings.TrimSpace(long)) {
		t.Errorf("piped line = %q, want every word on one line", got)
	}
}

// Under a pending edit the note says only how to keep or drop it, not
// "proposed an edit" again.
func TestOutcomeNoteUnderAPendingEdit(t *testing.T) {
	var sb strings.Builder
	PrintOutcomeNote(&sb, Outcome{Note: "proposed an edit; revised the proposed edit", Pending: true}, true)
	if got := sb.String(); strings.Contains(got, "roposed an edit") || !strings.Contains(got, "/save keeps it") {
		t.Errorf("note = %q", got)
	}
}

// In colour the added text is rendered as the report is, its links as
// their text, under a bar, not as raw Markdown after a "+"; a removed
// line is its words on one row.
func TestStyledDiffReadsAsTheReport(t *testing.T) {
	t.Setenv("GLAMOUR_STYLE", "dark")
	if got := PlainMarkdown("_Instant answer, not fact-checked._"); got != "Instant answer, not fact-checked." {
		t.Errorf("italic line = %q", got)
	}
	rows := styledDiff([]DiffLine{
		{"-", "**Limits.** Nothing addresses cost ([Colossal](https://colossal.com/mammoth/))."},
		{"+", "## Summary"},
		{"+", "Good news first ([Loeb](https://example.org/loeb.pdf))."},
	}, 80)
	plain := stripANSI(strings.Join(rows, "\n"))
	if !strings.Contains(plain, "Limits. Nothing addresses cost (Colossal).") {
		t.Errorf("removed row = %q, want its words", plain)
	}
	if strings.Contains(plain, "+ ") || strings.Contains(plain, "**") || strings.Contains(plain, "](") {
		t.Errorf("the diff shows raw Markdown:\n%s", plain)
	}
	for _, r := range rows {
		if !strings.HasPrefix(stripANSI(r), "▌") {
			t.Errorf("row %q has no change bar", stripANSI(r))
		}
		if dispWidth(stripANSI(r)) > 80 {
			t.Errorf("row %q is wider than the terminal", stripANSI(r))
		}
	}
}

// /diff shows a pending edit whole: kept lines wrap too, and nothing is cut.
func TestFullDiffKeepsEveryWord(t *testing.T) {
	long := strings.Repeat("word ", 30)
	if got := diffRows(DiffLine{" ", long}, 40, true); len(got) < 2 || strings.Contains(strings.Join(got, ""), "…") {
		t.Errorf("kept line in a full diff = %q, want it wrapped whole", got)
	}
	var sb strings.Builder
	PrintFullDiff(&sb, []DiffLine{{" ", long}, {"-", long}, {"+", "new"}}, true)
	if got := sb.String(); strings.Count(got, "word") != 60 || !strings.Contains(got, "  + new") || strings.Contains(got, "\x1b") {
		t.Errorf("full diff = %q", got)
	}
}

// PendingDiff is the edit pending against the report in effect, and nothing
// once it is dropped.
func TestPendingDiff(t *testing.T) {
	path, m := editRun(t)
	e := newTestEditor(t, path, m)
	if d, ok := e.PendingDiff(); ok || d != nil {
		t.Errorf("diff with nothing pending = %+v, %v", d, ok)
	}
	e.Begin()
	if _, err := e.Propose([]Replace{{Find: "## Price", With: "## Cost"}}, "", false); err != nil {
		t.Fatal(err)
	}
	e.End()
	if d, ok := e.PendingDiff(); !ok || !hasLine(d, "-", "## Price") || !hasLine(d, "+", "## Cost") {
		t.Errorf("pending diff = %+v, %v", d, ok)
	}
	e.Begin()
	if err := e.Discard(); err != nil {
		t.Fatal(err)
	}
	e.End()
	if d, ok := e.PendingDiff(); ok || d != nil {
		t.Errorf("diff after discard = %+v, %v", d, ok)
	}
}

// /diff's diff has every line as written: an edit that only joins two
// paragraphs is still a change, as is one that only indents a line, and the
// context reaches past blank lines to a line with words.
func TestFullDiffShowsEveryLineAsWritten(t *testing.T) {
	report := "Intro.\n\nFirst.\n\nSecond.\n\nOutro."
	if d := Diff(report, "Intro.\n\nFirst.\nSecond.\n\nOutro."); len(d) != 0 {
		t.Fatalf("Diff of a joined paragraph = %+v; the case needs Diff to miss it", d)
	}
	joined := FullDiff(report, "Intro.\n\nFirst.\nSecond.\n\nOutro.")
	if !hasLine(joined, "-", "") || !hasLine(joined, " ", "First.") || !hasLine(joined, " ", "Second.") || hasLine(joined, " ", "Intro.") {
		t.Errorf("joined paragraphs = %+v, want the blank line removed between First and Second, Intro elided", joined)
	}
	indented := FullDiff(report, "Intro.\n\n    First.\n\nSecond.\n\nOutro.")
	if !hasLine(indented, "+", "    First.") || !hasLine(indented, " ", "Intro.") || !hasLine(indented, " ", "Second.") {
		t.Errorf("indented line = %+v, want its indentation and a worded line either side", indented)
	}
	var sb strings.Builder
	PrintFullDiff(&sb, indented, true)
	if !strings.Contains(sb.String(), "  +     First.") || !strings.Contains(sb.String(), "  - First.") {
		t.Errorf("printed indentation lost:\n%s", sb.String())
	}
	sb.Reset()
	PrintFullDiff(&sb, FullDiff("a line", "a line  "), true)
	if !strings.Contains(sb.String(), `  + "a line  "`) {
		t.Errorf("trailing spaces not shown:\n%s", sb.String())
	}
}

// wrapKept wraps at spaces and keeps every character: the rows put together
// are the line, indentation and runs of spaces included, and a row breaks
// before the spaces it breaks at, so the next shows them.
func TestWrapKeptKeepsWhitespace(t *testing.T) {
	line := "    code  with   spaces " + strings.Repeat("x", 10)
	got := wrapKept(line, 20)
	if strings.Join(got, "") != line || got[0] != "    code  with" || got[1] != "   spaces xxxxxxxxxx" {
		t.Errorf("wrapKept = %q", got)
	}
	for _, r := range got {
		if dispWidth(r) > 20 {
			t.Errorf("row %q is wider than 20", r)
		}
	}
	if got := wrapKept(strings.Repeat("y", 45), 20); len(got) != 3 || got[2] != strings.Repeat("y", 5) {
		t.Errorf("a word longer than the row = %q, want it cut", got)
	}
}

// A line holding what reads as nothing or as something else is shown
// quoted, with Go's escapes, so each pair of lines below, which differ, is
// shown differing: a tab drawn as the terminal's tab stop lined up with
// spaces, and signs for tabs and spaces (→, ·) read as the same signs
// written in the report.
func TestFullDiffShowsEveryCharacter(t *testing.T) {
	for _, c := range [][2]string{
		{"\tcode", "    code"},
		{"\tcode", "→code"},
		{"a line ", "a line·"},
		{"a line\r", "a line"},
		{"a\u00a0b", "a b"},
		{"a\u200bb", "ab"},
		{`"a line "`, "a line "},
		{`a \t b`, "a \t b"},
		{"before\u034fafter", "beforeafter"},
		{"a\u3164b", "ab"},
		{"\U000e0100x", "x"},
		{`before\u034fafter`, "before\u034fafter"},
	} {
		a, b := shownExactly(c[0]), shownExactly(c[1])
		if a == b || strings.ContainsAny(a+b, "\t\r\u00a0\u200b\u034f\u3164\U000e0100") {
			t.Errorf("%q and %q are shown as %s and %s", c[0], c[1], a, b)
		}
	}
	if got := shownExactly("before\u034fafter"); got != `"before\u034fafter"` {
		t.Errorf("a combining grapheme joiner = %s, want it escaped", got)
	}
	if got := shownExactly("plain → text · here"); got != "plain → text · here" {
		t.Errorf("a plain line = %s, want it as written", got)
	}
	rows := diffRows(DiffLine{"+", strings.Repeat("\tword", 20)}, 40, true)
	if len(rows) < 2 {
		t.Errorf("a long line of tabs = %q, want it wrapped", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "\t") || dispWidth(r) > 40 {
			t.Errorf("row %q holds a tab or is wider than 40", r)
		}
	}
}

// A symbol and the selector that makes it an emoji are measured together,
// as the frame measures them, and kept on one row: measured apart, a row
// ending in one was a column wider than counted and the terminal wrapped it.
func TestFullDiffMeasuresEmojiAsTheFrameDoes(t *testing.T) {
	for n := 30; n <= 38; n++ {
		line := strings.Repeat("a", n) + "☀\ufe0f" + strings.Repeat("b", 5)
		rows := diffRows(DiffLine{"+", line}, 40, true)
		for _, r := range rows {
			if dispWidth(r) > 40 || strings.HasPrefix(strings.TrimLeft(r, " "), "\ufe0f") {
				t.Errorf("%d letters: row %q is wider than 40 or starts with the selector", n, r)
			}
		}
	}
}

// A line that differs from another only by the space it wraps at is shown
// differing: the space starts the next row, where it was dropped, and both
// sides read the same.
func TestFullDiffShowsTheSpaceItWrapsAt(t *testing.T) {
	letters := strings.Repeat("a", 35)
	with := diffRows(DiffLine{"+", letters + " 界"}, 40, true)
	without := diffRows(DiffLine{"-", letters + "界"}, 40, true)
	if len(with) != 2 || len(without) != 2 || with[1][4:] == without[1][4:] {
		t.Errorf("with the space %q, without %q: want the second rows to differ", with, without)
	}
}

// On a screen narrower than the rows a plain diff wraps at, /diff still
// wraps under its gutter: one long row was wrapped by the terminal, the
// gutter lost.
func TestFullDiffWrapsOnANarrowScreen(t *testing.T) {
	for _, op := range []string{" ", "-", "+"} {
		rows := diffRows(DiffLine{op, strings.Repeat("word ", 10)}, 20, true)
		if len(rows) < 2 || strings.Join(rows, "") == "" {
			t.Errorf("%q line at 20 columns = %q, want it wrapped", op, rows)
		}
		for _, r := range rows {
			if dispWidth(r) > 20 || !strings.HasPrefix(r, "    ") && !strings.HasPrefix(r, "  "+op+" ") {
				t.Errorf("%q row %q is wider than 20 or outside the gutter", op, r)
			}
		}
	}
}

// /diff of a one-word edit of a report with a long run of blank lines,
// which it keeps, leaves the shared lines out of its table: one of every
// pair asked for gigabytes. Past the table's cap, every line replaced is
// every line removed, then every line added.
func TestFullDiffBoundsItsMemory(t *testing.T) {
	blank := strings.Repeat("\n", 20000)
	a, b := "Acme is fast."+blank+"Acme costs 12 euros.", "Acme is quick."+blank+"Acme costs 12 euros."
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	before := ms.TotalAlloc
	d := FullDiff(a, b)
	runtime.ReadMemStats(&ms)
	if got := ms.TotalAlloc - before; got > 64<<20 {
		t.Errorf("FullDiff allocated %d MiB", got>>20)
	}
	if !hasLine(d, "-", "Acme is fast.") || !hasLine(d, "+", "Acme is quick.") {
		t.Errorf("diff = %+v", d)
	}
	wide := lineDiff(strings.Split("x"+strings.Repeat("\na", 3000), "\n"), strings.Split("y"+strings.Repeat("\nb", 3000), "\n"))
	if len(wide) != 6002 || wide[0] != (DiffLine{"-", "x"}) || wide[3001] != (DiffLine{"+", "y"}) {
		t.Errorf("every line replaced: %d lines, first %+v, middle %+v; want the removed ahead of the added", len(wide), wide[0], wide[3001])
	}
}

// Two edits around a shared block, of distinct paragraphs, of one
// paragraph repeated or of blank lines, mark only the edits: shown removed
// and added again, the block hid two changed lines among red and green rows.
func TestBoundedDiffKeepsASharedBlockBetweenEdits(t *testing.T) {
	var distinct, repeated []string
	for i := range 300 {
		distinct = append(distinct, fmt.Sprintf("Paragraph %d.", i), "")
		repeated = append(repeated, "The same paragraph.", "")
	}
	blanks := strings.Repeat("\n", 600)
	for _, block := range []string{strings.Join(distinct, "\n"), strings.Join(repeated, "\n"), blanks} {
		a := "Acme is fast.\n\n" + block + "\nAcme costs 12 euros."
		b := "Acme is quick.\n\n" + block + "\nAcme costs 13 euros."
		checkOnlyTheEdits(t, block[:20], a, b)
	}
}

func checkOnlyTheEdits(t *testing.T, name, a, b string) {
	t.Helper()
	for mode, d := range map[string][]DiffLine{"FullDiff": FullDiff(a, b), "Diff": Diff(a, b)} {
		var changed []string
		for _, l := range d {
			if l.Op != " " {
				changed = append(changed, l.Op+l.Text)
			}
		}
		// Diff leaves out blank lines, so across a blank block the two edits
		// are one run of changes, its removed lines first.
		want := []string{"+Acme is quick.", "+Acme costs 13 euros.", "-Acme costs 12 euros.", "-Acme is fast."}
		slices.Sort(changed)
		slices.Sort(want)
		if !slices.Equal(changed, want) {
			t.Errorf("%s of a block of %q: changed lines = %q, want %q", mode, name, changed, want)
		}
	}
}

// lineDiff, with the lines shared at both ends left out of its table, is
// still a shortest diff: applied, it gives both sides, and it keeps as many
// lines as their longest common subsequence has.
func TestLineDiffIsShortest(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	words := []string{"a", "b", "c", ""}
	random := func() []string {
		out := make([]string, rnd.IntN(12))
		for i := range out {
			out[i] = words[rnd.IntN(len(words))]
		}
		return out
	}
	for range 500 {
		a, b := random(), random()
		checkDiff(t, a, b, lineDiff(a, b))
	}
}

// checkDiff checks that d turns a into b and keeps a longest common
// subsequence of them.
func checkDiff(t *testing.T, a, b []string, d []DiffLine) {
	t.Helper()
	var gotA, gotB []string
	kept := 0
	for _, l := range d {
		if l.Op != "+" {
			gotA = append(gotA, l.Text)
		}
		if l.Op != "-" {
			gotB = append(gotB, l.Text)
		}
		if l.Op == " " {
			kept++
		}
	}
	if !slices.Equal(gotA, a) || !slices.Equal(gotB, b) {
		t.Fatalf("the diff of %q and %q does not give them back: %+v", a, b, d)
	}
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	if kept != lcs[0][0] {
		t.Fatalf("the diff of %q and %q keeps %d lines, the longest common run is %d: %+v", a, b, kept, lcs[0][0], d)
	}
}

// A line indented by a million spaces wraps in one pass per row: each row
// rescanned the indentation left, billions of checks before it printed.
func TestWrapKeptLongIndentation(t *testing.T) {
	line := strings.Repeat(" ", 1_000_000) + "word and more"
	start := time.Now()
	rows := wrapKept(line, 76)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("wrapKept took %v", took)
	}
	if strings.Join(rows, "") != line {
		t.Error("the rows put together are not the line")
	}
	for _, r := range rows {
		if dispWidth(r) > 76 {
			t.Fatalf("a row is %d columns", dispWidth(r))
		}
	}
}
