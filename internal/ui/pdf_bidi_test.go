package ui

import (
	"bytes"
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// drawnOrder is the runes of pieces as they are drawn, left to right.
func drawnOrder(pieces []pdfPiece) string {
	var sb strings.Builder
	for _, p := range pieces {
		for _, g := range p.refs {
			sb.WriteRune(g.r)
			sb.WriteString(g.tail)
		}
	}
	return sb.String()
}

func TestPDFBidiDisplayOrder(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	for _, c := range []struct {
		name, text string
		rtl        bool
		want       string
	}{
		{"hebrew paragraph", "שלום עולם", true, "םלוע םולש"},
		// The number stays left to right and on the left of the word
		// after it; the brackets are mirrored, the full stop ends up on
		// the left, where a right-to-left sentence ends.
		{"numbers and brackets", "מחיר 20% (הנחה).", true, ".(החנה) 20% ריחמ"},
		{"latin inside hebrew", "כתוב ב-Go היום", true, "םויה Go-ב בותכ"},
		// In a left-to-right line the Latin stays first; the number
		// between two Hebrew words is part of their right-to-left run.
		{"hebrew inside latin", "see שלום 123 עולם now", false, "see םלוע 123 םולש now"},
		{"arabic after latin", "word قيمة 42", false, "word 42 ةميق"},
		{"plain latin", "plain text", false, "plain text"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pieces := pdfBidiPieces([]pdfSeg{{text: c.text, font: fontRegular, size: 10}}, c.rtl)
			if got := drawnOrder(pieces); got != c.want {
				t.Errorf("drawn %q, want %q", got, c.want)
			}
		})
	}
}

// A line's styles survive reordering: each piece keeps its segment.
func TestPDFBidiKeepsSegmentsApart(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	segs := []pdfSeg{
		{text: "שלום", font: fontRegular, size: 10},
		{text: " עולם", font: fontBold, size: 10},
	}
	pieces := pdfBidiPieces(segs, true)
	if len(pieces) != 2 || pieces[0].seg != 1 || pieces[1].seg != 0 {
		t.Fatalf("pieces %+v, want the bold word drawn first, on the left", pieces)
	}
	if got := drawnOrder(pieces); got != "םלוע םולש" {
		t.Errorf("drawn %q", got)
	}
}

func TestPDFFirstStrongDirection(t *testing.T) {
	for text, want := range map[string]bool{
		"שלום world": true, "2026: שלום": true, "hello שלום": false, "123": false, "": false, "«مرحبا»": true,
	} {
		if got := pdfFirstStrongRTL(text); got != want {
			t.Errorf("%q: rtl %v, want %v", text, got, want)
		}
	}
}

var pdfTmX = regexp.MustCompile(`1 0 [\d.]+ 1 ([\d.]+) [\d.]+ Tm`)

// tmXs are the x of every string a page draws, in order.
func tmXs(t *testing.T, ops string) []float64 {
	t.Helper()
	var xs []float64
	for _, m := range pdfTmX.FindAllStringSubmatch(ops, -1) {
		x, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		xs = append(xs, x)
	}
	return xs
}

// A paragraph or list item in a right-to-left script is set flush right,
// its marker on the right; a table cell's stays flush left.
func TestPDFRightToLeftParagraphsAlignRight(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	text := "שלום עולם"
	w := pdfWidth(text, fontRegular, pdfBodySize)

	l := &pdfLayout{}
	l.newPage()
	l.block(pdfBlock{kind: blockPara, runs: []pdfRun{{text: text}}})
	if xs := tmXs(t, l.page.ops.String()); len(xs) == 0 || xs[0] != pdfRound(pdfPageWidth-pdfMargin-w) {
		t.Errorf("paragraph starts at %v, want flush right at %v", xs, pdfRound(pdfPageWidth-pdfMargin-w))
	}

	l = &pdfLayout{}
	l.newPage()
	l.block(pdfBlock{kind: blockPara, indent: 1, marker: "•", runs: []pdfRun{{text: text}}})
	right := float64(pdfPageWidth - pdfMargin - pdfIndentStep)
	xs := tmXs(t, l.page.ops.String())
	if len(xs) < 2 || xs[0] != pdfRound(right+4) || xs[1] != pdfRound(right-w) {
		t.Errorf("list item at %v, want the marker at %v and the text ending at %v", xs, pdfRound(right+4), right)
	}

	l = &pdfLayout{}
	l.newPage()
	l.block(pdfBlock{kind: blockTable, rows: [][][]pdfRun{{{{text: "a"}}, {{text: "b"}}}, {{{text: text}}, {{text: "c"}}}}})
	xs = tmXs(t, l.page.ops.String())
	if len(xs) < 3 || xs[2] != pdfMargin+pdfCellPad {
		t.Errorf("table cells at %v, want the Hebrew cell flush left at %v", xs, pdfMargin+pdfCellPad)
	}
}

func pdfRound(v float64) float64 {
	x, _ := strconv.ParseFloat(pdfNum(v), 64)
	return x
}

// pdfDrawnStrings is the text each string of the PDF copies out as, in
// drawing order: what a reader extracts string by string.
// MuPDF copies a span's /ActualText in place of the strings it covers;
// pdf.js ignores it.
func pdfDrawnStrings(t *testing.T, pdf []byte) []string {
	t.Helper()
	return drawnStrings(t, pdf, true)
}

var pdfActualText = regexp.MustCompile(`/Span <</ActualText <FEFF([0-9A-F]*)>>> BDC\n((?s:.*?))EMC\n`)

// actualTextOf is the text of a pdfActualText match's first group.
func actualTextOf(hex string) string {
	var u []uint16
	for i := 0; i+4 <= len(hex); i += 4 {
		v, _ := strconv.ParseUint(hex[i:i+4], 16, 16)
		u = append(u, uint16(v))
	}
	return string(utf16.Decode(u))
}

func drawnStrings(t *testing.T, pdf []byte, actual bool) []string {
	t.Helper()
	var out []string
	uni := pdfToUnicode(t, pdf)
	content := string(pdf)
	strs := func(content string) {
		for _, m := range pdfAnyText.FindAllStringSubmatch(content, -1) {
			out = append(out, pdfDrawnText(t, m[0], uni))
		}
	}
	if actual {
		for {
			m := pdfActualText.FindStringSubmatchIndex(content)
			if m == nil {
				break
			}
			strs(content[:m[0]])
			out = append(out, actualTextOf(content[m[2]:m[3]]))
			content = content[m[1]:]
		}
	}
	strs(content)
	return out
}

// pdfjsText is the text pdf.js copies from right-to-left lines: the
// strings in drawing order, /ActualText ignored, a glyph that stands for a
// direction mark alone (markGlyph) skipped, right-to-left letters
// reversed, and a string that is only spaces dropped. pdf.js skips a
// glyph whose text begins with a space, and adds a space back only where
// the next glyph follows on rightwards, while these lines' strings, in
// logical order, step left where the direction changes.
func pdfjsText(t *testing.T, pdf []byte) string {
	t.Helper()
	var sb strings.Builder
	for _, s := range drawnStrings(t, pdf, false) {
		if strings.TrimSpace(s) == "" || s == string(rtlMark) || s == string(lrmMark) {
			continue
		}
		if pdfNeedsBidi(s, false) {
			s = reversed(s)
		}
		sb.WriteString(s)
	}
	return sb.String()
}

// withoutRTLMarks is s without the right-to-left marks the page draws
// before a string that opens with a vowel (withRTLLead).
func withoutRTLMarks(s string) string {
	return strings.ReplaceAll(s, string(rtlMark), "")
}

func reversed(s string) string {
	r := []rune(s)
	slices.Reverse(r)
	return string(r)
}

// pdfReaderText is the text a reader such as pdf.js or MuPDF extracts:
// the strings in the order the page draws them, each with right-to-left
// letters reversed back from display order, as those readers do, and
// nothing reordered across strings, which neither does.
func pdfReaderText(t *testing.T, pdf []byte) string {
	t.Helper()
	var sb strings.Builder
	for _, s := range pdfDrawnStrings(t, pdf) {
		if pdfNeedsBidi(s, false) {
			s = reversed(s)
		}
		sb.WriteString(s)
	}
	return sb.String()
}

// A reordered line is drawn in display order but copies out as written.
// Readers reverse right-to-left letters only within a string and keep the
// strings in the order the page draws them: drawn left to right, a mixed
// line came back with its stretches in display order, a heading split at
// its spaces with its words so. So each line's strings are drawn in
// logical order, each where it is displayed; the letters of a stretch are
// one string; a bracket, and a space or mark of punctuation at a
// stretch's end, are strings of their own, which no reader reverses or
// mirrors. /ActualText marks no line: pdf.js ignores it, and MuPDF
// dropped the text it covered. It covers only one character, with the space
// it carries (edgeSpace, joinStrings).
func TestPDFRightToLeftCopiesAsWritten(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	lines := []string{
		"כותרת (בעברית) כאן",
		"זהו משפט עם המספר 2026 ומילה Latin באמצע (בסוגריים).",
		"Latin first, then עברית חדשה 12.",
		"שיעור: 20% בשנה, ו-**מודגש** כאן.",
	}
	pdf := buildReportPDF("# "+strings.Join(lines, "\n\n")+"\n", "", nil)
	for _, m := range pdfActualText.FindAllStringSubmatch(string(pdf), -1) {
		if text := actualTextOf(m[1]); text != " " && len([]rune(strings.TrimSuffix(text, " "))) != 1 {
			t.Errorf("/ActualText covers more than a character: %q", text)
		}
	}
	got := pdfReaderText(t, pdf)
	for _, want := range append(lines[:3], "שיעור: 20% בשנה, ו-מודגש כאן.") {
		if !strings.Contains(got, want) {
			t.Errorf("reader text lacks %q:\n%s", want, got)
		}
	}
	// The glyphs still stand in display order: the heading's first string
	// drawn is its first word, reversed.
	strs := pdfDrawnStrings(t, pdf)
	if len(strs) == 0 || strs[0] != reversed("כותרת") {
		t.Errorf("strings %q", strs)
	}
	// MuPDF drops a space at the edge of a string it reverses, so a space
	// beside a number or a Latin word is drawn alone.
	for _, s := range strs {
		if pdfNeedsBidi(s, false) && strings.TrimSpace(s) != s {
			t.Errorf("reversed string %q has a space at its edge", s)
		}
	}
}

// A space drawn on an embedded face keeps the width the layout measured:
// its advance is corrected in a TJ array.
func TestPDFRightToLeftSpaceKeepsMeasuredWidth(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	face, _ := fallbackGlyph('ש', fontRegular)
	gid := face.cmap[' ']
	refs := onFace([]pdfGlyphRef{pdfResolve('ש', fontRegular), pdfResolve(' ', fontRegular), pdfResolve('ש', fontRegular)}, face, fontRegular)
	if refs[1].tt != face || refs[1].gid != gid {
		t.Fatalf("space not drawn on the letters' face: %+v", refs[1])
	}
	if got := refs[1].width(); got != int(helveticaWidths[0]) {
		t.Errorf("space is %d wide, measured %d", got, helveticaWidths[0])
	}
}

// A mirrored bracket copies out as written even when the letters' face
// draws brackets wider than the standard font (DejaVu Sans' are): it is
// drawn from the face, whose /ToUnicode gives the written bracket, its
// advance corrected to the measured one.
func TestPDFRightToLeftWideBracketsCopyAsWritten(t *testing.T) {
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	wide := src.cmap['W'] // a glyph far wider than Helvetica's brackets
	cmap := maps.Clone(arabicCmap)
	cmap['('], cmap[')'] = wide, wide+1
	dir := t.TempDir()
	arabicFont(t, dir, "ArabicWideBrackets.ttf", cmap, nil)
	withFallbackFonts(t, []string{dir}, nil)
	face, _ := fallbackGlyph('ب', fontRegular)
	if face == nil || face.advances[wide] == face.advances[src.cmap['(']] {
		t.Fatal("stand-in face's brackets are not wider than the standard font's")
	}
	pdf := buildReportPDF("بب (تت) بب\n", "", nil)
	if got := pdfReaderText(t, pdf); !strings.Contains(got, "بب (تت) بب") {
		t.Errorf("reader text %q", got)
	}
	bracket := pdfResolve('(', fontRegular) // ")" mirrored
	bracket.copied = ')'
	refs := onFace([]pdfGlyphRef{pdfResolve('ب', fontRegular), bracket}, face, fontRegular)
	if refs[1].tt != face {
		t.Fatalf("bracket not drawn on the letters' face: %+v", refs[1])
	}
	if got, want := refs[1].width(), int(helveticaWidths['('-' ']); got != want {
		t.Errorf("bracket is %d wide, measured %d", got, want)
	}
}

// A bracket in another style than the right-to-left words beside it
// (regular brackets around a bold word) copies out as written: it has no
// letters of its own style on the line to share a face with.
func TestPDFRightToLeftBracketsAroundStyledWords(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	for _, src := range []string{"- (**שלום עולם**)\n", "דבר (*נטוי*) ו-[**מודגש**] כאן\n"} {
		pdf := buildReportPDF(src, "", nil)
		got := pdfReaderText(t, pdf)
		want := strings.NewReplacer("- ", "", "*", "", "\n", "").Replace(src)
		if !strings.Contains(got, want) {
			t.Errorf("%q: reader text %q, want %q", src, got, want)
		}
	}
}

// Reordering keeps a line's links over the words they cover.
func TestPDFRightToLeftLinks(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	l := &pdfLayout{}
	l.newPage()
	l.block(pdfBlock{kind: blockPara, runs: []pdfRun{{text: "ראו "}, {text: "כאן", url: "https://example.com/"}, {text: " עכשיו"}}})
	if len(l.page.links) != 1 {
		t.Fatalf("links %+v", l.page.links)
	}
	link := l.page.links[0]
	right := float64(pdfPageWidth - pdfMargin)
	// "ראו" is drawn rightmost, then the link, then "עכשיו" on the left.
	wantX1 := right - pdfWidth("ראו ", fontRegular, pdfBodySize)
	if d := link.x1 - wantX1; d > 0.01 || d < -0.01 {
		t.Errorf("link ends at %v, want %v", link.x1, wantX1)
	}
	if d := link.x1 - link.x0 - pdfWidth("כאן", fontRegular, pdfBodySize); d > 0.01 || d < -0.01 {
		t.Errorf("link is %v wide", link.x1-link.x0)
	}
}

func TestArabicJoiningForms(t *testing.T) {
	for word, want := range map[string][]arabicForm{
		"بيت":  {formInit, formMedi, formFina},
		"دار":  {formIsol, formIsol, formIsol},
		"سلام": {formInit, formMedi, formFina, formIsol},
		"بِت":  {formInit, -1, formFina}, // a mark does not break the join
		"بـ":   {formInit, -1},           // tatweel joins
		"ب ت":  {formIsol, -1, formIsol},
		"ءب":   {-1, formIsol},
	} {
		if got := arabicJoinForms([]rune(word)); !slices.Equal(got, want) {
			t.Errorf("%q: forms %v, want %v", word, got, want)
		}
	}
}

// Invented glyph numbers of the Arabic stand-in fonts: each letter's own
// glyph, and what each form substitutes it with.
const (
	gBeh, gLam, gAlef, gTeh = 10, 11, 12, 13
	gBehInit, gBehMedi      = 20, 21
	gBehFina, gTehFina      = 22, 23
	gLamInit, gLamMedi      = 24, 25
	gAlefFina, gLamAlef     = 26, 27
	gLamAlefFina            = 28
	gFatha                  = 14
)

// arabicFont writes a copy of the bundled sans with cmap as its character
// map and gsub, when not nil, as its GSUB table. Its GPOS places no mark
// on any of its letters, so marks stay where the font draws them
// (pdf_marks.go), as these tests of joining were written for.
func arabicFont(t *testing.T, dir, name string, cmap map[rune]uint16, gsub []byte) string {
	t.Helper()
	return arabicFontGPOS(t, dir, name, cmap, gsub, idleMarkGPOS())
}

// arabicFontGPOS is arabicFont with gpos as its GPOS table, none when nil.
func arabicFontGPOS(t *testing.T, dir, name string, cmap map[rune]uint16, gsub, gpos []byte) string {
	t.Helper()
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string][]byte{}
	for tag, b := range src.tables {
		tables[tag] = b
	}
	tables["cmap"] = cmap12(cmap)
	if gsub != nil {
		tables["GSUB"] = gsub
	}
	delete(tables, "GPOS")
	if gpos != nil {
		tables["GPOS"] = gpos
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, writeSfnt(tables), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// testLookup is one feature of a stand-in GSUB, with the one lookup it
// applies.
type testLookup struct {
	tag      string
	singles  [][2]uint16 // glyph, substitute: sorted by glyph
	lig      []uint16    // the components of a ligature
	ligGlyph uint16
	ext      bool // wrapped in an extension lookup
	ranges   bool // coverage as format 2
	flag     int  // lookup flag
	kind     int  // the lookup type of raw, its subtable as it is
	raw      []byte
}

func be16s(vs ...int) []byte {
	b := make([]byte, 2*len(vs))
	for i, v := range vs {
		binary.BigEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func testCoverage(glyphs []uint16, ranges bool) []byte {
	if !ranges {
		out := be16s(1, len(glyphs))
		for _, g := range glyphs {
			out = append(out, be16s(int(g))...)
		}
		return out
	}
	out := be16s(2, len(glyphs))
	for i, g := range glyphs {
		out = append(out, be16s(int(g), int(g), i)...)
	}
	return out
}

func (l testLookup) subtable() (int, []byte) {
	if l.raw != nil {
		return l.kind, l.raw
	}
	if l.lig != nil {
		cov := testCoverage(l.lig[:1], l.ranges)
		lig := be16s(int(l.ligGlyph), len(l.lig))
		for _, g := range l.lig[1:] {
			lig = append(lig, be16s(int(g))...)
		}
		set := append(be16s(1, 4), lig...)
		head := be16s(1, 8+len(set), 1, 8)
		return 4, append(append(head, set...), cov...)
	}
	var glyphs []uint16
	subs := []int{}
	for _, p := range l.singles {
		glyphs = append(glyphs, p[0])
		subs = append(subs, int(p[1]))
	}
	head := append(be16s(2, 6+2*len(subs), len(subs)), be16s(subs...)...)
	return 1, append(head, testCoverage(glyphs, l.ranges)...)
}

// testGSUB builds a GSUB table whose Arabic script's default language
// system applies lookups, one feature each.
func testGSUB(lookups []testLookup) []byte { return testLayoutTable("arab", lookups) }

// testLayoutTable is a GSUB or GPOS table, which share their layout, of
// one script.
func testLayoutTable(script string, lookups []testLookup) []byte {
	n := len(lookups)
	langSys := be16s(0, 0xFFFF, n)
	for i := range lookups {
		langSys = append(langSys, be16s(i)...)
	}
	scripts := append(append(be16s(1), []byte(script)...), be16s(8)...)
	scripts = append(append(scripts, be16s(4, 0)...), langSys...)
	features := be16s(n)
	for i, l := range lookups {
		features = append(append(features, []byte(l.tag)...), be16s(2+6*n+6*i)...)
	}
	for i := range lookups {
		features = append(features, be16s(0, 1, i)...)
	}
	var bodies [][]byte
	for _, l := range lookups {
		kind, sub := l.subtable()
		if l.ext {
			ext := append(be16s(1, kind), 0, 0, 0, 8)
			kind, sub = 7, append(ext, sub...)
		}
		bodies = append(bodies, append(be16s(kind, l.flag, 1, 8), sub...))
	}
	list := be16s(n)
	off := 2 + 2*n
	for _, b := range bodies {
		list = append(list, be16s(off)...)
		off += len(b)
	}
	for _, b := range bodies {
		list = append(list, b...)
	}
	head := append(be16s(1, 0), be16s(10, 10+len(scripts), 10+len(scripts)+len(features))...)
	return append(append(append(head, scripts...), features...), list...)
}

var arabicCmap = map[rune]uint16{'ب': gBeh, 'ل': gLam, 'ا': gAlef, 'ت': gTeh, 'َ': gFatha}

// A face with Arabic GSUB forms draws each letter in its joined form and
// lam-alef as its ligature.
func TestPDFJoinsArabicFromGSUB(t *testing.T) {
	gsub := testGSUB([]testLookup{
		{tag: "init", singles: [][2]uint16{{gBeh, gBehInit}, {gLam, gLamInit}}},
		{tag: "medi", singles: [][2]uint16{{gBeh, gBehMedi}, {gLam, gLamMedi}}, ranges: true},
		{tag: "fina", singles: [][2]uint16{{gBeh, gBehFina}, {gAlef, gAlefFina}, {gTeh, gTehFina}}, ext: true},
		{tag: "rlig", lig: []uint16{gLamInit, gAlefFina}, ligGlyph: gLamAlef, flag: gsubIgnoreMarks},
		{tag: "rlig", lig: []uint16{gLamMedi, gAlefFina}, ligGlyph: gLamAlefFina, ext: true},
	})
	dir := t.TempDir()
	arabicFont(t, dir, "ArabicStandIn.ttf", arabicCmap, gsub)
	withFallbackFonts(t, []string{dir}, nil)
	for word, want := range map[string][]uint16{
		"ببب": {gBehInit, gBehMedi, gBehFina},
		"بت":  {gBehInit, gTehFina},
		"لا":  {gLamAlef},
		"بلا": {gBehInit, gLamAlefFina},
		"ب":   {gBeh}, // no isol feature: the letter's own glyph
		// The first rlig lookup skips marks: the vowel follows the
		// ligature. The second does not, and a mark keeps lam and alef
		// apart.
		"لَا":  {gLamAlef, gFatha},
		"بلَا": {gBehInit, gLamMedi, gFatha, gAlefFina},
	} {
		var got []uint16
		for _, g := range pdfResolveText(word, fontRegular) {
			got = append(got, g.gid)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: glyphs %v, want %v", word, got, want)
		}
	}
	// A reader reverses the right-to-left text it copies: the ligature's
	// own text is stored reversed, so it comes back in order; with a vowel
	// mark between lam and alef, the ligature copies as lam alone and the
	// alef after the mark, through a second resource of the face, whose
	// /ToUnicode gives the ligature that text.
	pdf := buildReportPDF("بلا تب لَا لا\n", "", nil)
	if got := pdfReaderText(t, pdf); !strings.Contains(got, "بلا تب لَا لا") {
		t.Errorf("reader text %q", got)
	}
	if !regexp.MustCompile(`/T\d+v1 \d+ 0 R`).Match(pdf) {
		t.Error("the ligature's second text took no font resource of its own")
	}
	// The ligature and its vowel are one string, from one resource: pdf.js
	// cuts a string where the font changes and sets a mark cut off apart.
	if !slices.ContainsFunc(pdfDrawnStrings(t, pdf), func(s string) bool { return reversed(s) == "لَا" }) {
		t.Errorf("vocalized lam-alef split across strings: %q", pdfDrawnStrings(t, pdf))
	}
	if uni := pdfToUnicode(t, pdf); !mapHasValue(uni, "ال") {
		t.Errorf("lam-alef not in /ToUnicode in display order: %v", uni)
	}
}

func mapHasValue(uni map[string]map[string]string, want string) bool {
	for _, m := range uni {
		for _, v := range m {
			if v == want {
				return true
			}
		}
	}
	return false
}

// A face with no GSUB but the Arabic Presentation Forms draws those.
func TestPDFJoinsArabicFromPresentationForms(t *testing.T) {
	cmap := map[rune]uint16{
		'ب': gBeh, 'ل': gLam, 'ا': gAlef, 'َ': gFatha,
		0xFE91: gBehInit, 0xFE92: gBehMedi, 0xFE90: gBehFina, 0xFEFB: gLamAlef, 0xFEFC: gLamAlefFina,
	}
	dir := t.TempDir()
	arabicFont(t, dir, "OldArabic.ttf", cmap, nil)
	withFallbackFonts(t, []string{dir}, nil)
	for word, want := range map[string][]uint16{
		"ببب": {gBehInit, gBehMedi, gBehFina},
		"لا":  {gLamAlef},
		"بلا": {gBehInit, gLamAlefFina},
		"اب":  {gAlef, gBeh}, // alef does not join the letter after it
		"لَا": {gLamAlef, gFatha},
	} {
		var got []uint16
		for _, g := range pdfResolveText(word, fontRegular) {
			got = append(got, g.gid)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: glyphs %v, want %v", word, got, want)
		}
	}
}

// A GSUB table that points past its end is a face without one, never a
// crash.
func TestParseArabicGSUBTruncated(t *testing.T) {
	full := testGSUB([]testLookup{{tag: "init", singles: [][2]uint16{{gBeh, gBehInit}}}})
	if parseArabicGSUB(full) == nil {
		t.Fatal("the whole table did not parse")
	}
	for n := 0; n < len(full); n++ {
		_ = parseArabicGSUB(full[:n])
	}
	other := bytes.Replace(full, []byte("arab"), []byte("latn"), 1)
	if parseArabicGSUB(other) != nil {
		t.Error("a table with no Arabic script gave Arabic forms")
	}
}
