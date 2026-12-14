package ui

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// DiffLine is one line of a report edit's diff: Op is ' ' for a line both
// versions keep, '-' for one the edit removes and '+' for one it adds.
type DiffLine struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

// diffContext is how many kept lines stand around each change. A report's
// lines are whole paragraphs, so one either side places the change.
const diffContext = 1

// Diff is the line diff from a to b, with only diffContext kept lines around
// each change and "…" standing for the kept lines between. Blank lines are
// left out: in Markdown they only separate paragraphs, and a diff full of
// them read as changes to nothing.
func Diff(a, b string) []DiffLine {
	return withContext(lineDiff(nonBlank(a), nonBlank(b)))
}

// FullDiff is the diff /diff shows: every line as written, blank ones too,
// so an edit that only joins two paragraphs or a trailing newline still has
// a diff. The context around a change reaches past blank lines to one with
// words, which places it.
func FullDiff(a, b string) []DiffLine {
	return withContext(lineDiff(strings.Split(a, "\n"), strings.Split(b, "\n")))
}

// withContext is all with only the kept lines near a change: diffContext of
// them with words, and the blank ones between.
func withContext(all []DiffLine) []DiffLine {
	keep := make([]bool, len(all))
	for i, d := range all {
		if d.Op != " " {
			keep[i] = true
			markContext(all, keep, i, -1)
			markContext(all, keep, i, 1)
		}
	}
	var out []DiffLine
	skipped := false
	for i, d := range all {
		if !keep[i] {
			skipped = true
			continue
		}
		if skipped && len(out) > 0 {
			out = append(out, DiffLine{" ", "…"})
		}
		skipped = false
		out = append(out, d)
	}
	return out
}

// markContext keeps the kept lines from the change at i in direction step
// until diffContext of them with words are kept or another change is met.
func markContext(all []DiffLine, keep []bool, i, step int) {
	words := 0
	for j := i + step; j >= 0 && j < len(all) && all[j].Op == " " && words < diffContext; j += step {
		keep[j] = true
		if strings.TrimSpace(all[j].Text) != "" {
			words++
		}
	}
}

func nonBlank(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// maxDiffCells bounds lineDiff's table, about two thousand changed lines
// against two thousand: /diff compares blank lines too, and a table of every
// pair of them in a very long report asked for gigabytes.
const maxDiffCells = 1 << 22

// lineDiff is the longest-common-subsequence diff of two line lists. The
// lines both share at the start are kept without a table, which would keep
// them too. Those they share at the end are left out of it only when it
// would be past maxDiffCells: of a heading repeated in an appended section,
// skipping them first marked the old one as added and the new one as kept.
// What is past the cap even so is shown removed, then added: still exact, no
// longer the shortest. A report is a few hundred lines at most, so none real
// gets there.
func lineDiff(a, b []string) []DiffLine {
	pre := 0
	for pre < min(len(a), len(b)) && a[pre] == b[pre] {
		pre++
	}
	out := appendLines(nil, " ", a[:pre])
	a, b = a[pre:], b[pre:]
	suf := 0
	if !tableFits(a, b) {
		for suf < min(len(a), len(b)) && a[len(a)-1-suf] == b[len(b)-1-suf] {
			suf++
		}
	}
	out = append(out, tableDiff(a[:len(a)-suf], b[:len(b)-suf])...)
	return appendLines(out, " ", a[len(a)-suf:])
}

func tableFits(a, b []string) bool { return (len(a)+1)*(len(b)+1) <= maxDiffCells }

func appendLines(out []DiffLine, op string, lines []string) []DiffLine {
	for _, l := range lines {
		out = append(out, DiffLine{op, l})
	}
	return out
}

// tableDiff is lineDiff of the lines left to compare.
func tableDiff(a, b []string) []DiffLine {
	n, m := len(a), len(b)
	if n == 0 || m == 0 || !tableFits(a, b) {
		return appendLines(appendLines(nil, "-", a), "+", b)
	}
	lcs := lcsTable(a, b)
	var out []DiffLine
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			out = append(out, DiffLine{" ", a[i]})
			i, j = i+1, j+1
		// A removed line goes ahead of the line that takes its place.
		case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
			out = append(out, DiffLine{"-", a[i]})
			i++
		default:
			out = append(out, DiffLine{"+", b[j]})
			j++
		}
	}
	return out
}

// lcsTable holds, at [i][j], the length of the longest common subsequence
// of a[i:] and b[j:].
func lcsTable(a, b []string) [][]int {
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	return lcs
}

// DiffText is a diff as plain text, one line per line with its op ahead of
// it: what the model is shown of the edit it made.
func DiffText(d []DiffLine) string {
	var sb strings.Builder
	for _, l := range d {
		fmt.Fprintf(&sb, "%s %s\n", l.Op, l.Text)
	}
	return sb.String()
}

// diffGutter is the left margin the diff shares with the rendered reply, so
// the two read as one column; the marker sits in it.
const diffGutter = "  "

// PrintDiff writes a diff for the terminal. In colour on a terminal it reads
// as the report does: added text rendered as Markdown, its links and
// headings like the report's, under a green bar; a removed paragraph one
// struck-out row under a red one, the user having just read it; kept lines
// one dim row. Raw Markdown in red and green, a line per paragraph, read as
// a patch to review rather than a report to read. Elsewhere (a pipe, a file,
// --no-color) it is the plain line diff, every added and removed word kept:
// a removed paragraph cut to a row hid what a save would take out.
func PrintDiff(w io.Writer, d []DiffLine, noColor bool) {
	width := writerWidth(w)
	noColor = EscapesOff(noColor)
	if noColor || width < 30 {
		plainDiff(w, d, width, noColor, false)
		return
	}
	for _, row := range styledDiff(d, width) {
		_, _ = fmt.Fprintln(w, row)
	}
}

// PrintFullDiff writes a diff as the plain line diff with nothing cut, kept
// lines included: /diff, for reading every word of an edit before saving it.
func PrintFullDiff(w io.Writer, d []DiffLine, noColor bool) {
	plainDiff(w, d, writerWidth(w), EscapesOff(noColor), true)
}

func writerWidth(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		_, width := termSize(f)
		return width
	}
	return 0
}

// plainDiff writes d a line per line, each wrapped in width columns; whole
// wraps the kept lines too, which otherwise are one row.
func plainDiff(w io.Writer, d []DiffLine, width int, noColor, whole bool) {
	for _, l := range d {
		for _, row := range diffRows(l, width, whole) {
			if !noColor {
				row = diffColor[l.Op] + row + cReset
			}
			_, _ = fmt.Fprintln(w, row)
		}
	}
}

const (
	barAdd  = "\x1b[32m▌\x1b[0m"
	barDel  = "\x1b[31m▌\x1b[0m"
	barKeep = " "
)

// DiffBlocks is a diff as it is shown: each run of added lines one block
// of Markdown, to render whole (a list, a paragraph with links), and each
// removed or kept line its words alone (PlainMarkdown), shown as one row.
// The terminal and the serve page both lay a diff out from it.
func DiffBlocks(d []DiffLine) []DiffLine {
	var out []DiffLine
	for _, l := range d {
		switch {
		case l.Op != "+":
			out = append(out, DiffLine{l.Op, PlainMarkdown(l.Text)})
		case len(out) > 0 && out[len(out)-1].Op == "+":
			out[len(out)-1].Text += "\n\n" + l.Text
		default:
			out = append(out, l)
		}
	}
	return out
}

// styledDiff lays a diff out in width columns.
func styledDiff(d []DiffLine, width int) []string {
	var rows []string
	for _, b := range DiffBlocks(d) {
		switch b.Op {
		case "+":
			for _, r := range strings.Split(renderMarkdown(b.Text, width-1), "\n") {
				if strings.TrimSpace(stripANSI(r)) != "" {
					rows = append(rows, barAdd+r)
				}
			}
		case "-":
			rows = append(rows, barDel+diffGutter+"\x1b[2;9m"+clip(b.Text, width-1-len(diffGutter))+cReset)
		default:
			rows = append(rows, barKeep+diffGutter+"\x1b[2m"+clip(b.Text, width-1-len(diffGutter))+cReset)
		}
	}
	return rows
}

var (
	mdLinkText = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdMarks    = regexp.MustCompile(`^\s*(#+|[-*]|\d+\.)\s+|\*\*|__|\x60`)
	ansiSeq    = regexp.MustCompile(`\x1b(\[[0-9;?]*[a-zA-Z]|\]8;[^\x1b\x07]*(\x1b\\|\x07))`)
)

// PlainMarkdown is a Markdown line as the words it shows: link text without
// its URL, no emphasis or list marks. A removed line is one row, and its
// URLs filled it.
func PlainMarkdown(s string) string {
	s = mdLinkText.ReplaceAllString(strings.TrimSpace(s), "$1")
	s = strings.TrimSpace(mdMarks.ReplaceAllString(s, ""))
	// A line in italics, "_Instant answer…_", without its underscores.
	for _, m := range []string{"_", "*"} {
		if len(s) > 2 && strings.HasPrefix(s, m) && strings.HasSuffix(s, m) {
			s = s[1 : len(s)-1]
		}
	}
	return s
}

func stripANSI(s string) string { return ansiSeq.ReplaceAllString(s, "") }

var diffColor = map[string]string{"-": "\x1b[31m", "+": "\x1b[32m", " ": "\x1b[2m"}

// diffRows lays out one diff line in width columns, or as one line when the
// width is unknown (a pipe or a file, which keep every word). An added or
// removed line wraps; a kept line, which only places the change, is cut to
// a row unless whole is set.
func diffRows(l DiffLine, width int, whole bool) []string {
	lead := diffGutter + l.Op + " "
	text, wrap := strings.TrimSpace(l.Text), wrapWords
	switch {
	case whole:
		text, wrap = shownExactly(l.Text), wrapKept
	case l.Op == "-":
		// The spaces in a removed line are part of what a save takes out.
		wrap = wrapKept
	}
	room := width - dispWidth(lead)
	// A diff wraps on any screen it has a column for: one long row on a
	// narrow screen was wrapped by the terminal, under no gutter.
	if width <= 0 || room <= 0 {
		return []string{lead + text}
	}
	// A tab measures as nothing and is drawn up to eight columns wide: left
	// in, a row counted as fitting ran past the edge and lost its gutter.
	// None is left in a whole line, which shownExactly quotes.
	text = strings.ReplaceAll(text, "\t", "    ")
	if l.Op == " " && !whole {
		return []string{lead + clip(text, room)}
	}
	var rows []string
	for i, row := range wrap(text, room) {
		if i > 0 {
			lead = strings.Repeat(" ", dispWidth(lead))
		}
		rows = append(rows, lead+row)
	}
	return rows
}

// shownExactly is a line as /diff shows it: as it is, or quoted with Go's
// escapes ("\tcode", "a line  ", "end\r") when it holds what reads as
// nothing or as something else: a tab, a carriage return or another control
// character, a space that is not one, a mark that draws nothing (drawsNothing),
// spaces it ends in, or a quote it starts with, which a quoted line would
// read as. Signs for them (→ for a tab, · for a space) were ambiguous with
// the same signs written in the report.
func shownExactly(s string) string {
	plain := !strings.HasPrefix(s, `"`) && !strings.HasSuffix(s, " ")
	for _, r := range s {
		if r != ' ' && !strconv.IsPrint(r) || drawsNothing(r) {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	// strconv.Quote keeps what Go counts as printable, invisible marks
	// among them; its own escapes are ASCII, so any left are the line's.
	var sb strings.Builder
	for _, r := range strconv.Quote(s) {
		switch {
		case !drawsNothing(r):
			sb.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&sb, `\U%08x`, r)
		default:
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
	}
	return sb.String()
}

// drawsNothing reports whether r is a mark Go counts as printable that draws
// nothing: a combining grapheme joiner, a variation selector, a Hangul
// filler. A line with one removed read the same as before.
func drawsNothing(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

// wrapKept wraps s at spaces in room columns, as wrapWords does, but keeps
// every character as written, indentation included: the rows put together
// are s. A row breaks before the spaces it breaks at, which start the next,
// one column in: dropped, a line with a space there read as one without it,
// and collapsed, an edit that indents a line into a code block read the
// same on both sides. A word longer than the row breaks between characters
// as a reader sees them (graphemes).
func wrapKept(s string, room int) []string {
	cells := graphemes(s)
	text := func(cs []grapheme) string {
		var sb strings.Builder
		for _, c := range cs {
			sb.WriteString(c.s)
		}
		return sb.String()
	}
	var rows []string
	for {
		// A break goes before a run of spaces that follows a word, so the
		// indentation a row starts with is never one: looking no further
		// than the row, a line indented by a million spaces did not rescan
		// them for each row.
		cut, sp, w := 0, -1, 0
		for ; cut < len(cells); cut++ {
			if w+cells[cut].w > room {
				break
			}
			if cut > 0 && cells[cut].s == " " && cells[cut-1].s != " " {
				sp = cut
			}
			w += cells[cut].w
		}
		if cut == len(cells) {
			return append(rows, text(cells))
		}
		if sp < 0 {
			sp = max(cut, 1)
		}
		rows, cells = append(rows, text(cells[:sp])), cells[sp:]
	}
}

// PrintOutcome shows the diff of what a turn did to the report. It comes
// ahead of the reply, which says what was changed, and PrintOutcomeNote
// after it.
func PrintOutcome(w io.Writer, o Outcome, noColor bool) {
	if len(o.Diff) > 0 {
		_, _ = fmt.Fprintln(w)
		PrintDiff(w, o.Diff, noColor)
	}
}

// PrintOutcomeNote says what a turn did and, with an edit pending, how to
// keep or drop it: one dim line under the reply. "Proposed an edit" is
// left out under a pending edit, which the line already says.
func PrintOutcomeNote(w io.Writer, o Outcome, noColor bool) {
	noColor = EscapesOff(noColor)
	var parts []string
	for p := range strings.SplitSeq(o.Note, "; ") {
		said := o.Pending && (p == "proposed an edit" || p == "revised the proposed edit")
		if p != "" && !said {
			parts = append(parts, p)
		}
	}
	line := strings.Join(parts, "; ")
	if line != "" {
		line = strings.ToUpper(line[:1]) + line[1:] + "."
	}
	if o.Pending {
		line = strings.TrimSpace(line + ` Not saved yet: /save keeps it, /discard drops it, /diff shows it whole, or say what to change.`)
	}
	if line == "" {
		return
	}
	for _, row := range diffWrap(line, w) {
		if !noColor {
			row = "\x1b[2m" + row + cReset
		}
		_, _ = fmt.Fprintln(w, row)
	}
	_, _ = fmt.Fprintln(w)
}

func diffWrap(s string, w io.Writer) []string {
	if f, ok := w.(*os.File); ok {
		if _, width := termSize(f); width > 20 {
			rows := wrapWords(s, width-len(diffGutter))
			for i := range rows {
				rows[i] = diffGutter + rows[i]
			}
			return rows
		}
	}
	return []string{diffGutter + s}
}
