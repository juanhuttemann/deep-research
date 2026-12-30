package ui

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
)

// release builds a changelog section with n Fixed bullets.
func release(version string, n int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## [%s] - 2026-10-01\n\n### Fixed\n\n", version)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "- fix %d of %s\n", i, version)
	}
	return b.String() + "\n"
}

func TestReleaseNotesMarksEachBulletWithItsSection(t *testing.T) {
	notes := "## [0.6.0] - 2026-10-21\n\n### Added\n\n- a new flag\n\n### Changed\n\n- a default\n\n### Fixed\n\n- a crash\n\n### Removed\n\n- an old key\n"
	got := ReleaseNotes(notes, "", 80, false)
	want := "  v0.6.0  2026-10-21\n" +
		"    added    a new flag\n" +
		"    changed  a default\n" +
		"    fixed    a crash\n" +
		"    removed  an old key"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestReleaseNotesCapsReleasesAndBullets(t *testing.T) {
	notes := release("0.9.0", 7) + release("0.8.0", 5) + release("0.7.0", 1) + release("0.6.0", 2) + release("0.5.1", 1)
	got := ReleaseNotes(notes, "https://example.com/CHANGELOG.md", 80, false)
	for _, want := range []string{
		"    fixed  fix 5 of 0.9.0\n    … 2 more\n  v0.8.0",
		"    fixed  fix 5 of 0.8.0\n  v0.7.0",
		"  … 2 earlier releases\n\n  full changelog: https://example.com/CHANGELOG.md",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("notes\n%s\ndo not hold %q", got, want)
		}
	}
	for _, cut := range []string{"fix 6 of 0.9.0", "v0.6.0", "v0.5.1"} {
		if strings.Contains(got, cut) {
			t.Errorf("notes\n%s\nhold %q, past the cap", got, cut)
		}
	}
}

func TestReleaseNotesJoinsWrappedBulletsAndDropsNestedOnes(t *testing.T) {
	notes := "## [0.6.0]\n\n### Changed\n\n" +
		"- the live view is reorganised:\n" +
		"  - topics are numbered,\n" +
		"    across two lines;\n" +
		"  - rows are styled.\n" +
		"- a `--flag` that **matters**, see\n" +
		"  [the docs](https://example.com/docs).\n\n" +
		"A paragraph of prose under the list.\n\n" +
		"[0.6.0]: https://example.com/compare\n"
	got := ReleaseNotes(notes, "", 120, false)
	want := "  v0.6.0\n" +
		"    changed  the live view is reorganised:\n" +
		"    changed  a --flag that matters, see the docs."
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// bulletText is the words of a rendered release's bullet rows, leads
// and the heading dropped, so a test can see that wrapping lost nothing.
func bulletText(rendered string) string {
	var words []string
	for _, row := range strings.Split(stripANSI(rendered), "\n")[1:] {
		f := strings.Fields(row)
		if len(f) > 0 && (f[0] == "fixed" || f[0] == "changed" || f[0] == "added") {
			f = f[1:]
		}
		words = append(words, f...)
	}
	return strings.Join(words, " ")
}

func TestReleaseNotesWrapToTheWidth(t *testing.T) {
	text := strings.TrimSpace(strings.Repeat("word ", 40))
	notes := "## [0.6.0]\n\n### Fixed\n\n- " + text + "\n"
	// 0: no terminal to measure, a fixed width, and still wrapped.
	for _, width := range []int{50, 0} {
		limit := width
		if limit == 0 {
			limit = notesWidth
		}
		got := ReleaseNotes(notes, "", width, false)
		rows := strings.Split(got, "\n")
		if len(rows) < 3 {
			t.Errorf("width %d: %d rows, want the bullet wrapped:\n%s", width, len(rows), got)
		}
		for i, row := range rows {
			if w := dispWidth(row); w >= limit || strings.HasSuffix(row, "…") {
				t.Errorf("width %d: row %q is %d columns or clipped", width, row, w)
			}
			if i > 1 && !strings.HasPrefix(row, strings.Repeat(" ", len("    fixed  "))+"word") {
				t.Errorf("width %d: continuation %q is not under the text column", width, row)
			}
		}
		if bulletText(got) != text {
			t.Errorf("width %d: bullet reads %q, want %q", width, bulletText(got), text)
		}
	}
}

// The wrap breaks between words, never inside a code span: half a flag on
// each row reads as two flags.
func TestReleaseNotesWrapKeepsCodeSpansWhole(t *testing.T) {
	notes := "## [0.6.0]\n\n### Added\n\n- " + strings.Repeat("pad ", 7) + "run `--plan FILE --refine x` for scripts\n"
	got := stripANSI(ReleaseNotes(notes, "", 50, false))
	if !strings.Contains(got, "--plan FILE --refine x") {
		t.Errorf("code span split across rows:\n%s", got)
	}
}

// Wrapped, five long bullets filled a screen; past the row budget whole
// bullets are counted instead, and the first is shown whatever its length.
func TestReleaseNotesKeepARowBudget(t *testing.T) {
	// Four rows each at 60 columns: three fill the budget.
	long := strings.TrimSpace(strings.Repeat("word ", 30))
	var b strings.Builder
	b.WriteString("## [0.6.0]\n\n### Fixed\n\n")
	for range 4 {
		b.WriteString("- " + long + "\n")
	}
	got := ReleaseNotes(b.String(), "", 60, false)
	rows := strings.Split(got, "\n")
	if last := strings.TrimSpace(rows[len(rows)-1]); last != "… 1 more" {
		t.Errorf("last row %q, want … 1 more:\n%s", last, got)
	}
	if bullets := len(rows) - 2; bullets > notesRows {
		t.Errorf("%d bullet rows, budget %d:\n%s", bullets, notesRows, got)
	}
	huge := strings.TrimSpace(strings.Repeat("word ", 200))
	got = ReleaseNotes("## [0.6.0]\n\n### Fixed\n\n- "+huge+"\n- short\n", "", 60, false)
	rows = strings.Split(got, "\n")
	if len(rows)-2 <= notesRows || strings.TrimSpace(rows[len(rows)-1]) != "… 1 more" {
		t.Errorf("first bullet not shown whole, or the second not counted:\n%s", got)
	}
}

func TestReleaseNotesColour(t *testing.T) {
	notes := "## [0.6.0] - 2026-10-21\n\n### Added\n\n- a thing\n"
	plain := ReleaseNotes(notes, "https://example.com/c", 80, false)
	if strings.Contains(plain, "\x1b") {
		t.Errorf("colour off, yet escapes in %q", plain)
	}
	colored := ReleaseNotes(notes, "https://example.com/c", 80, true)
	for _, want := range []string{cGreen + "added", cBold + "v0.6.0", cDim + "2026-10-21", "\x1b]8;;https://example.com/c"} {
		if !strings.Contains(colored, want) {
			t.Errorf("coloured notes %q lack %q", colored, want)
		}
	}
}

func TestReleaseNotesEmptyWithoutARelease(t *testing.T) {
	for _, notes := range []string{"", "just prose\n", "- a bullet before any release\n"} {
		if got := ReleaseNotes(notes, "https://example.com/c", 80, false); got != "" {
			t.Errorf("%q rendered %q, want nothing", notes, got)
		}
	}
}

// The status line's words are what scripts and docs/usage.md match, so
// colour may wrap them but never change them.
func TestUpdateStatusTextIsTheSameInColour(t *testing.T) {
	for o, want := range map[UpdateOutcome]string{
		UpdateInstalled:      "updated v0.5.0 -> v0.6.0",
		UpdateAvailable:      "update available: v0.6.0 (current: v0.5.0); run `drsh update` to install it",
		UpdateNewerInstalled: "v0.5.0 is newer than the latest release v0.6.0",
		UpdateSourceBuild:    "latest release: v0.6.0 (current: v0.5.0, source build; rebuild from source or reinstall a release to update)",
		UpdateUpToDate:       "up to date (v0.6.0)",
	} {
		if got := UpdateStatus(o, "v0.5.0", "v0.6.0", "drsh update", false); got != want {
			t.Errorf("plain %d: %q, want %q", o, got, want)
		}
		colored := UpdateStatus(o, "v0.5.0", "v0.6.0", "drsh update", true)
		if got := stripANSI(colored); got != want {
			t.Errorf("coloured %d reads %q, want %q", o, got, want)
		}
	}
	if got, want := UpdateStatus(UpdateSourceBuild, "", "v0.6.0", "drsh update", false),
		"latest release: v0.6.0 (source build; rebuild from source or reinstall a release to update)"; got != want {
		t.Errorf("empty source version: %q, want %q", got, want)
	}
	colored := UpdateStatus(UpdateSourceBuild, "dev", "v0.6.0", "drsh update", true)
	for _, want := range []string{cCyan + "latest release:", cBold + "v0.6.0"} {
		if !strings.Contains(colored, want) {
			t.Errorf("coloured source build %q lacks %q", colored, want)
		}
	}
}

// An empty item, "- ", trimmed to "-" and the marker cut panicked: after
// drsh update had already replaced the binary.
func TestReleaseNotesSurvivesAnEmptyItem(t *testing.T) {
	notes := "## [0.6.0]\n\n### Fixed\n\n- first\n- \n-\n- last\n"
	got := ReleaseNotes(notes, "", 80, false)
	if !strings.Contains(got, "fixed  first") || !strings.Contains(got, "fixed  last") {
		t.Errorf("notes %q lost the items around an empty one", got)
	}
}

// A floor of ten columns for the text alone made a row 23 cells wide on a
// 20-column terminal, and the row wrapped. Wrapped, the bullet's words all
// show, under a lead that takes its own row when the text has no room
// beside it.
func TestReleaseNotesFitANarrowTerminal(t *testing.T) {
	text := strings.TrimSpace(strings.Repeat("word ", 20))
	notes := "## [0.9.0] - 2026-10-21\n\n### Changed\n\n- " + text + "\n" +
		release("0.8.0", 7) + release("0.7.0", 1) + release("0.6.0", 1)
	for _, color := range []bool{false, true} {
		got := ReleaseNotes(notes, "", 20, color)
		// The link is the one row left whole: half a URL leads nowhere.
		for _, line := range strings.Split(got, "\n") {
			if w := dispWidth(line); w >= 20 {
				t.Errorf("colour %v: %q is %d columns on a 20-column terminal", color, line, w)
			}
		}
		first := got[:strings.Index(got, "v0.8.0")]
		if words := bulletText(strings.TrimRight(first, "\n ")); words != text {
			t.Errorf("colour %v: bullet reads %q, want %q", color, words, text)
		}
	}
}

func TestReleaseNotesKeepCodeSpansLiteral(t *testing.T) {
	notes := "## [0.6.0]\n\n### Fixed\n\n- **bold** matches `**/*.go` and `__init__`\n"
	got := ReleaseNotes(notes, "", 120, false)
	if !strings.Contains(got, "bold matches **/*.go and __init__") {
		t.Errorf("got %q, want the code spans as written and the emphasis gone", got)
	}
}

// Each case is a bullet a hand-written reader once got wrong; the notes are
// now read by a CommonMark parser, and these pin it.
func TestReleaseNotesReadInlineMarkdownAsRendered(t *testing.T) {
	for in, want := range map[string]string{
		// ** stripped inside a double-tick span turned the glob into /*.go.
		"matches ``**/*.go``":              "matches **/*.go",
		"a ``tick ` inside`` and **bold**": "a tick ` inside and bold",
		"`` `**x**` ``":                    "`**x**`",
		"an unclosed ` tick and **bold**":  "an unclosed ` tick and bold",
		"``` too many `` then `__a__`":     "``` too many `` then __a__",
		"[the docs](https://e.com) `x`":    "the docs x",
		// Reading spans first left a link with code in its label unmatched,
		// and its URL printed.
		"See [`drsh`](https://example.com) for details": "See drsh for details",
		"![an `img`](https://e.com/i.png)":              "an img",
		// Collapsing whitespace everywhere rewrote code.
		"run `a  b` with **two** spaces": "run a  b with two spaces",
		"a `[x](y)` span":                "a [x](y) span",
		// Deleting every __ turned an identifier into APPTIMEOUT.
		"Preserve APP__TIMEOUT in the __environment__": "Preserve APP__TIMEOUT in the environment",
		"wrapped\n  across lines":                      "wrapped across lines",
	} {
		r := parseReleaseNotes("## [1.0.0]\n\n- " + in + "\n")
		if len(r) != 1 || len(r[0].items) != 1 {
			t.Errorf("%q: read %+v, want one release with one item", in, r)
			continue
		}
		if got := r[0].items[0].text; got != want {
			t.Errorf("%q read as %q, want %q", in, got, want)
		}
	}
}

// A + bullet is a list item too: it was dropped at the top level and folded
// into its parent's text when nested.
func TestReleaseNotesReadEveryListMarker(t *testing.T) {
	notes := "## [0.6.0]\n\n### Fixed\n\n+ Restore offline mode\n* a star item\n- a dash item\n  + a nested detail\n"
	got := ReleaseNotes(notes, "", 80, false)
	want := "  v0.6.0\n" +
		"    fixed  Restore offline mode\n" +
		"    fixed  a star item\n" +
		"    fixed  a dash item"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A code span wrapped over two lines kept its line ending, and its bullet
// printed as two rows on a terminal wide enough to show both halves.
func TestReleaseNotesKeepAWrappedCodeSpanOnOneRow(t *testing.T) {
	notes := "## [0.6.0]\n\n### Added\n\n- run `--plan FILE --refine\n  \"add a glossary\"` for scripts. Refine… keeps its ellipsis.\n"
	for _, color := range []bool{false, true} {
		got := ReleaseNotes(notes, "", 200, color)
		rows := strings.Split(got, "\n")
		if len(rows) != 2 {
			t.Fatalf("colour %v: %d rows, want the heading and one bullet:\n%s", color, len(rows), got)
		}
		if want := `run --plan FILE --refine "add a glossary" for scripts. Refine… keeps its ellipsis.`; !strings.HasSuffix(stripANSI(rows[1]), want) {
			t.Errorf("colour %v: bullet %q, want it to end %q", color, stripANSI(rows[1]), want)
		}
	}
}

// Escapes and entities decoded in successive passes decoded some twice:
// &amp;#65; came out as A, where the author wrote &#65;.
func TestReleaseNotesDecodeEachEntityOnce(t *testing.T) {
	for in, want := range map[string]string{
		"Document &amp;#65;":      "Document &#65;",
		"Document &#65;":          "Document A",
		"R&amp;D &copy; &#x41;":   "R&D © A",
		`an escaped \&amp; stays`: "an escaped &amp; stays",
		`a \*literal\* star`:      "a *literal* star",
		"an &unknown; name":       "an &unknown; name",
		// html.UnescapeString read the legacy &not inside an unknown name.
		"&notit; is no entity":     "&notit; is no entity",
		"&not; is one":             "¬ is one",
		"AT&T without a semicolon": "AT&T without a semicolon",
	} {
		r := parseReleaseNotes("## [1.0.0]\n\n- " + in + "\n")
		if len(r) != 1 || len(r[0].items) != 1 || r[0].items[0].text != want {
			t.Errorf("%q read as %+v, want %q", in, r, want)
		}
	}
}

// A control character written in the changelog, raw or as a reference,
// reached the terminal even with colour off.
func TestReleaseNotesCarryNoControlCharacters(t *testing.T) {
	notes := "## [0.6.0]\n\n### Fixed\n\n- bell&#7;and escape&#27;[31mred\x07raw `code\x1bspan`\n"
	got := ReleaseNotes(notes, "", 200, false)
	for _, r := range got {
		if r != '\n' && unicode.IsControl(r) {
			t.Fatalf("notes %q hold the control character %U", got, r)
		}
	}
	if !strings.Contains(got, "bell and escape [31mred raw code span") {
		t.Errorf("notes %q lost the words around the controls", got)
	}
}
