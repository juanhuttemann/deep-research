package ui

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The notes drsh update prints are a glance, not the changelog: the newest
// releases, a few lines of each, and a link to the rest. Rendered whole, an
// update across three releases printed about ninety lines, and the one line
// that answered (updated X -> Y) scrolled away.
const (
	notesReleases = 3
	notesItems    = 5
	// notesRows bounds a release's bullet rows once they wrap: the
	// changelog's bullets run to several sentences, and five of them at 60
	// columns filled a screen. Bullets past it are counted, never cut.
	notesRows = 12
	// notesMinText is the narrowest text column worth wrapping beside the
	// section lead; below it the lead takes a row of its own.
	notesMinText = 12
	// notesWidth wraps the lines when the output is no terminal to measure.
	notesWidth = 100
)

// codeSpace stands for a space (or line ending) inside a code span while a
// bullet is split into words, so the wrap cannot break `--plan FILE` in
// two. A private-use rune: a changelog has no reason to hold one.
const codeSpace = '\uE000'

// UpdateOutcome is what drsh update found, in ui's terms: ui renders it but
// cannot import the update package.
type UpdateOutcome int

const (
	UpdateUpToDate UpdateOutcome = iota
	UpdateAvailable
	UpdateInstalled
	UpdateNewerInstalled
	UpdateSourceBuild
)

// UpdateStatus is the one line that answers drsh update. Its text is the
// same with colour or without, so scripts and the docs keep matching it.
// command is what installs the release: drsh update, or a package manager's.
func UpdateStatus(o UpdateOutcome, current, latest, command string, color bool) string {
	t := Theme{Enabled: color}
	switch o {
	case UpdateInstalled:
		return t.green("updated") + " " + current + " -> " + t.bold(latest)
	case UpdateAvailable:
		return t.yellow("update available:") + " " + t.bold(latest) + " (current: " + current + "); run " +
			t.cyan("`"+command+"`") + " to install it"
	case UpdateNewerInstalled:
		return current + " is newer than the latest release " + latest
	case UpdateSourceBuild:
		detail := "source build; rebuild from source or reinstall a release to update"
		if current != "" {
			detail = "current: " + current + ", " + detail
		}
		return t.cyan("latest release:") + " " + t.bold(latest) + " (" + detail + ")"
	default:
		return t.green("up to date") + " (" + latest + ")"
	}
}

// UpdateNotice is the line a launch shows when a newer release exists: which
// one, which is installed, and the command that installs it. It asks nothing
// and waits for nothing; the person can read past it.
func UpdateNotice(current, latest, command string) string {
	return "drsh " + latest + " is available (you have " + current + "): run " + command
}

// updateNoteLead marks a start-screen note paragraph as the update notice, so
// it is drawn as a quiet line rather than in the yellow of a step that went
// wrong.
const updateNoteLead = "↑ "

// UpdateNote is UpdateNotice as a start-screen note paragraph.
func UpdateNote(current, latest, command string) string {
	return updateNoteLead + UpdateNotice(current, latest, command)
}

type noteRelease struct {
	version, date string
	items         []noteItem
}

type noteItem struct {
	kind, text string
	// words are text's unbreakable pieces: a code span is one, spaces and
	// all.
	words []string
}

// ReleaseNotes renders Keep a Changelog sections, newest first, as one
// heading per release and each top-level bullet wrapped to the width, marked
// with its section (added, changed, fixed…). Nested bullets and free prose are
// left to the full changelog at link. width is the terminal's, or 0 when
// there is none. It returns "" when notes hold no release.
func ReleaseNotes(notes, link string, width int, color bool) string {
	releases := parseReleaseNotes(notes)
	if len(releases) == 0 {
		return ""
	}
	if width <= 0 {
		width = notesWidth
	}
	t := Theme{Enabled: color}
	var b strings.Builder
	for _, r := range releases[:min(len(releases), notesReleases)] {
		writeRelease(&b, r, width, t)
	}
	if n := len(releases) - notesReleases; n > 0 {
		b.WriteString(clip("  "+t.dim(fmt.Sprintf("… %d earlier %s", n, plural(n, "release", "releases"))), width-1) + "\n")
	}
	// The link alone is never cut: half a URL leads nowhere, so on a narrow
	// terminal it wraps.
	if link != "" {
		b.WriteString("\n  " + t.dim("full changelog: "+t.link(link, link)) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeRelease(b *strings.Builder, r noteRelease, width int, t Theme) {
	head := "  " + t.bold(r.version)
	if r.date != "" {
		head += "  " + t.dim(r.date)
	}
	b.WriteString(clip(head, width-1) + "\n")
	items := r.items[:min(len(r.items), notesItems)]
	col := 0
	for _, it := range items {
		col = max(col, len(it.kind))
	}
	shown, used := 0, 0
	for _, it := range items {
		rows := noteRows(it, col, width, t)
		// The first bullet is shown whatever its length: a release must say
		// something, and a bullet is never cut partway.
		if shown > 0 && used+len(rows) > notesRows {
			break
		}
		for _, row := range rows {
			b.WriteString(row + "\n")
		}
		shown, used = shown+1, used+len(rows)
	}
	if n := len(r.items) - shown; n > 0 {
		b.WriteString(clip("    "+t.dim(fmt.Sprintf("… %d more", n)), width-1) + "\n")
	}
}

// noteRows is one bullet wrapped under its section lead, continuation rows
// indented to the text column. Clipped, every bullet's sentence stopped
// partway, at the part that said what changed. On a terminal too narrow
// for text beside the lead, the lead takes its own row and the text wraps
// under it; the final clip only bites on one too narrow for anything.
func noteRows(it noteItem, col, width int, t Theme) []string {
	lead := "    "
	if col > 0 {
		lead += kindColor(t, it.kind, fmt.Sprintf("%-*s", col, it.kind)) + "  "
	}
	var rows []string
	indent := dispWidth(lead)
	if width-1-indent < notesMinText {
		rows, lead, indent = append(rows, clip(lead, width-1)), "      ", 6
	}
	for i, line := range wrapNote(it.words, max(width-1-indent, 1)) {
		if i > 0 {
			lead = strings.Repeat(" ", indent)
		}
		rows = append(rows, clip(lead+line, width-1))
	}
	return rows
}

// wrapNote fills lines of at most width columns with words, whole. A word
// wider than a line (a long code span or URL) is left to wrapWords, which
// breaks it at its spaces, or hard, rather than let it overflow.
func wrapNote(words []string, width int) []string {
	var lines []string
	line, lineW := "", 0
	for _, w := range words {
		ww := dispWidth(w)
		if ww > width {
			if line != "" {
				lines = append(lines, line)
			}
			lines = append(lines, wrapWords(w, width)...)
			line, lineW = "", 0
			continue
		}
		if line != "" && lineW+1+ww > width {
			lines = append(lines, line)
			line, lineW = "", 0
		}
		if line != "" {
			line += " "
			lineW++
		}
		line += w
		lineW += ww
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func kindColor(t Theme, kind, s string) string {
	switch kind {
	case "added":
		return t.green(s)
	case "changed":
		return t.yellow(s)
	case "fixed":
		return t.cyan(s)
	case "removed":
		return t.red(s)
	default:
		return t.gray(s)
	}
}

// parseReleaseNotes reads the sections changesSince keeps with the same
// CommonMark parser the report's quotes use, so list markers (-, *, +),
// nesting, wrapped lines, emphasis, links and code spans are read as a
// rendered page shows them. A hand-written reader got each of those wrong in
// turn: a + bullet dropped, a nested one folded into its parent, the
// underscores of APP__TIMEOUT or the asterisks of a **/*.go code span
// stripped as emphasis. Only a top-level item's own first paragraph is
// kept; nested lists, prose and link references are left to the full
// changelog.
func parseReleaseNotes(notes string) []noteRelease {
	src := []byte(notes)
	doc := markdownParser.Parse(text.NewReader(src))
	var (
		releases []noteRelease
		kind     string
	)
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		switch t := n.(type) {
		case *ast.Heading:
			switch h := inlinePlain(t, src); t.Level {
			case 2:
				releases, kind = append(releases, releaseHeading(h)), ""
			case 3:
				kind = strings.ToLower(h)
			}
		case *ast.List:
			if len(releases) > 0 {
				r := &releases[len(releases)-1]
				r.items = append(r.items, listItems(t, kind, src)...)
			}
		}
	}
	return releases
}

// listItems is one note per item of l, from the item's first paragraph.
// An empty item says nothing and is skipped.
func listItems(l *ast.List, kind string, src []byte) []noteItem {
	var items []noteItem
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		first := it.FirstChild()
		if first == nil || first.Kind() == ast.KindList {
			continue
		}
		marked := inlineMarked(first, src)
		if s := unmark(marked); s != "" {
			items = append(items, noteItem{kind: kind, text: s, words: markedWords(marked)})
		}
	}
	return items
}

// inlinePlain is n's text as a reader sees it rendered: links read as their
// labels, emphasis and HTML dropped, escapes and entities decoded, code as
// written. Not plainNode, which folds prose to NFKC for quote matching and
// would print "Refine…" as "Refine...". Control characters are spaces (see
// noControl).
func inlinePlain(n ast.Node, src []byte) string {
	return unmark(inlineMarked(n, src))
}

// inlineMarked is inlinePlain with each space inside a code span written
// as codeSpace.
func inlineMarked(n ast.Node, src []byte) string {
	var sb strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		return noteNode(&sb, c, src), nil
	})
	return strings.TrimSpace(strings.Map(noControl, sb.String()))
}

func unmark(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, string(codeSpace), " "))
}

// markedWords splits a marked text at its spaces, keeping each code span
// whole.
func markedWords(s string) []string {
	var words []string
	for f := range strings.FieldsSeq(s) {
		if w := unmark(f); w != "" {
			words = append(words, w)
		}
	}
	return words
}

// noControl turns a control character into a space. A line ending inside a
// code span must not start a new row, and an ESC or BEL, written raw or as
// an entity in the changelog, must not reach the terminal: it would act
// even with --no-color or redirected output.
func noControl(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}

// noteEscape is a backslash escape or a character reference, the two things
// CommonMark decodes in prose; a reference needs its semicolon.
var noteEscape = regexp.MustCompile(`\\[[:punct:]]|&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// decodeProse decodes each escape and reference once, in a single pass:
// decoding escapes, then names, then numbers turned &amp;#65; into A where
// the author wrote &#65;, and \&amp; into &. A name is decoded only when the
// whole name is in CommonMark's entity table: html.UnescapeString also takes
// legacy names without their semicolon, and read &notit; as ¬it;.
func decodeProse(b []byte) string {
	return noteEscape.ReplaceAllStringFunc(string(b), func(m string) string {
		switch {
		case m[0] == '\\':
			return m[1:]
		case m[1] == '#':
			return html.UnescapeString(m)
		}
		if e, ok := util.LookUpHTML5EntityByName(m[1 : len(m)-1]); ok {
			return string(e.Characters)
		}
		return m
	})
}

// codeSpaces marks a code span's spaces and line endings, which the reader
// sees as spaces, so the wrap keeps the span on one row.
func codeSpaces(r rune) rune {
	if r == ' ' || unicode.IsControl(r) {
		return codeSpace
	}
	return r
}

func noteNode(sb *strings.Builder, n ast.Node, src []byte) ast.WalkStatus {
	switch t := n.(type) {
	case *ast.Text:
		sb.WriteString(decodeProse(t.Segment.Value(src)))
		if t.SoftLineBreak() || t.HardLineBreak() {
			sb.WriteByte(' ')
		}
	case *ast.String:
		sb.Write(t.Value)
	case *ast.CodeSpan:
		for c := t.FirstChild(); c != nil; c = c.NextSibling() {
			if tx, ok := c.(*ast.Text); ok {
				sb.WriteString(strings.Map(codeSpaces, string(tx.Segment.Value(src))))
			}
		}
		return ast.WalkSkipChildren
	case *ast.AutoLink:
		sb.Write(t.URL(src))
		return ast.WalkSkipChildren
	case *ast.RawHTML:
		return ast.WalkSkipChildren
	}
	return ast.WalkContinue
}

// releaseHeading reads "[0.47.0] - 2026-12-02" (or a bare "0.47.0").
func releaseHeading(h string) noteRelease {
	h = strings.TrimSpace(h)
	version, date := h, ""
	if strings.HasPrefix(h, "[") {
		v, rest, _ := strings.Cut(h[1:], "]")
		version = v
		date = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "-"))
	} else if v, rest, ok := strings.Cut(h, " "); ok {
		version, date = v, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "-"))
	}
	return noteRelease{version: "v" + strings.TrimPrefix(version, "v"), date: date}
}
