package ui

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// Invented glyph numbers of the stand-in fonts' marks and Hebrew letter,
// beside the Arabic ones (pdf_bidi_test.go): Liberation Sans glyphs with
// an outline each.
const (
	gKasra, gShadda      = 15, 16
	gDamma, gShaddaDamma = 17, 18
	gShin, gQamats       = 10, 14
)

// testMarkArray is a GPOS MarkArray: per mark, in coverage order, its
// class and anchor.
func testMarkArray(marks [][3]int) []byte {
	n := len(marks)
	out := be16s(n)
	for i, m := range marks {
		out = append(out, be16s(m[0], 2+4*n+6*i)...)
	}
	for _, m := range marks {
		out = append(out, be16s(1, m[1], m[2])...)
	}
	return out
}

// testAnchorRows is a GPOS BaseArray, Mark2Array or LigatureAttach: per
// base, mark or component, its anchor for each mark class.
func testAnchorRows(rows [][][2]int) []byte {
	n, classes := len(rows), len(rows[0])
	out := be16s(n)
	for i := range rows {
		for c := range rows[i] {
			out = append(out, be16s(2+2*n*classes+6*(i*classes+c))...)
		}
	}
	for _, row := range rows {
		for _, a := range row {
			out = append(out, be16s(1, a[0], a[1])...)
		}
	}
	return out
}

// testMarkAttach is a mark-to-base (lookup type 4) or mark-to-mark (6)
// subtable, which share their layout: marks and what they sit on, each
// sorted by glyph.
func testMarkAttach(marks []uint16, markAnchors [][3]int, on []uint16, rows [][][2]int) []byte {
	mc, oc := testCoverage(marks, false), testCoverage(on, false)
	ma, ra := testMarkArray(markAnchors), testAnchorRows(rows)
	const head = 12
	return slices.Concat(be16s(1, head, head+len(mc), len(rows[0]), head+len(mc)+len(oc), head+len(mc)+len(oc)+len(ma)),
		mc, oc, ma, ra)
}

// testMarkLig is a mark-to-ligature subtable (type 5) for one ligature,
// with each of its components' anchors.
func testMarkLig(marks []uint16, markAnchors [][3]int, lig uint16, components [][][2]int) []byte {
	mc, lc := testCoverage(marks, false), testCoverage([]uint16{lig}, false)
	ma := testMarkArray(markAnchors)
	la := append(be16s(1, 4), testAnchorRows(components)...)
	const head = 12
	return slices.Concat(be16s(1, head, head+len(mc), len(components[0]), head+len(mc)+len(lc), head+len(mc)+len(lc)+len(ma)),
		mc, lc, ma, la)
}

// idleMarkGPOS has an Arabic mark feature that places the fatha on no
// letter of the stand-in fonts.
func idleMarkGPOS() []byte {
	return testLayoutTable("arab", []testLookup{{tag: "mark", kind: 4,
		raw: testMarkAttach([]uint16{gFatha}, [][3]int{{0, 0, 0}}, []uint16{99}, [][][2]int{{{0, 0}}})}})
}

// Where the stand-in Arabic font's GPOS puts things.
var (
	behAbove, behBelow   = [2]int{300, 700}, [2]int{310, -200}
	fathaAt, kasraAt     = [2]int{100, 50}, [2]int{120, 0}
	shaddaAt, onShadda   = [2]int{90, 40}, [2]int{95, 300}
	onLam, onAlef        = [2]int{200, 900}, [2]int{600, 800}
	arabicMarkCmap       = map[rune]uint16{'ب': gBeh, 'ل': gLam, 'ا': gAlef, 'ت': gTeh, 'َ': gFatha, 'ِ': gKasra, 'ّ': gShadda, 'ُ': gDamma}
	arabicMarkLigatureGS = []testLookup{
		{tag: "rlig", lig: []uint16{gLam, gAlef}, ligGlyph: gLamAlef, flag: gsubIgnoreMarks},
		// As fonts have it: the shadda first, as a shaper orders them.
		{tag: "rlig", lig: []uint16{gShadda, gDamma}, ligGlyph: gShaddaDamma},
	}
)

// arabicMarkGPOS places the stand-in's marks on beh (above and below),
// on either letter of lam-alef, and the fatha on the shadda.
func arabicMarkGPOS() []byte {
	marks := []uint16{gFatha, gKasra, gShadda, gShaddaDamma}
	return testLayoutTable("arab", []testLookup{
		{tag: "mark", kind: 4, raw: testMarkAttach(marks,
			[][3]int{{0, fathaAt[0], fathaAt[1]}, {1, kasraAt[0], kasraAt[1]}, {0, shaddaAt[0], shaddaAt[1]}, {0, shaddaAt[0], shaddaAt[1]}},
			[]uint16{gBeh}, [][][2]int{{behAbove, behBelow}})},
		{tag: "mark", kind: 5, raw: testMarkLig([]uint16{gFatha}, [][3]int{{0, fathaAt[0], fathaAt[1]}},
			gLamAlef, [][][2]int{{onLam}, {onAlef}})},
		{tag: "mkmk", kind: 6, raw: testMarkAttach([]uint16{gFatha}, [][3]int{{0, fathaAt[0], fathaAt[1]}},
			[]uint16{gShadda}, [][][2]int{{onShadda}})},
	})
}

// useArabicMarkFont has a stand-in Arabic font with gpos as the system's
// only font.
func useArabicMarkFont(t *testing.T, gpos []byte) {
	t.Helper()
	dir := t.TempDir()
	arabicFontGPOS(t, dir, "ArabicMarks.ttf", arabicMarkCmap, testGSUB(arabicMarkLigatureGS), gpos)
	withFallbackFonts(t, []string{dir}, nil)
}

func at(gid uint16, on, anchor [2]int) glyphPart {
	return glyphPart{gid: gid, x: on[0] - anchor[0], y: on[1] - anchor[1]}
}

// An Arabic mark sits on its letter where the face's anchors meet: on the
// letter, on the letter of lam-alef it follows, and a fatha on a shadda
// on the shadda.
func TestPDFPlacesArabicMarksByAnchors(t *testing.T) {
	useArabicMarkFont(t, arabicMarkGPOS())
	shadda := at(gShadda, behAbove, shaddaAt)
	for word, want := range map[string][]glyphPart{
		"بَ":            {{gid: gBeh}, at(gFatha, behAbove, fathaAt)},
		"بِ":            {{gid: gBeh}, at(gKasra, behBelow, kasraAt)},
		"ب\u0651\u064e": {{gid: gBeh}, shadda, {gid: gFatha, x: shadda.x + onShadda[0] - fathaAt[0], y: shadda.y + onShadda[1] - fathaAt[1]}},
		"لَا":           {{gid: gLamAlef}, at(gFatha, onLam, fathaAt)},
		"لاَ":           {{gid: gLamAlef}, at(gFatha, onAlef, fathaAt)},
	} {
		refs := pdfResolveText(word, fontRegular)
		if got := drawnParts(refs[0]); !slices.Equal(got, want) {
			t.Errorf("%q: drew %v, want %v", word, got, want)
		}
		checkMarksCopyApart(t, word, refs)
	}
}

// checkMarksCopyApart checks that refs copy out as word, the letter and
// each mark from a glyph of its own, the marks' drawing nothing and
// taking no width. pdf.js counts a glyph whose text has a nonspacing mark
// in it as having none, which put the rest of a line out of place.
func checkMarksCopyApart(t *testing.T, word string, refs []pdfGlyphRef) {
	t.Helper()
	var text strings.Builder
	for _, g := range refs {
		text.WriteString(g.copyText())
		hasMark := strings.ContainsFunc(g.copyText(), func(r rune) bool { return unicode.Is(unicode.Mn, r) })
		if hasMark && (g.width() != 0 || len(drawnParts(g)) != 0) {
			t.Errorf("%q: glyph copying as %q draws %v, %d wide", word, g.copyText(), drawnParts(g), g.width())
		}
	}
	if text.String() != word {
		t.Errorf("%q copies as %q", word, text.String())
	}
}

// A face with no mark positioning for Arabic has a mark centred over its
// letter's advance.
func TestPDFCentresArabicMarksWithoutGPOS(t *testing.T) {
	useArabicMarkFont(t, nil)
	tt, _ := fallbackGlyph('ب', fontRegular)
	lo, hi, ok := tt.glyphXRange(gFatha)
	if !ok {
		t.Fatal("the stand-in's fatha has no outline")
	}
	refs := pdfResolveText("بَ", fontRegular)
	want := []glyphPart{{gid: gBeh}, {gid: gFatha, x: int(tt.advances[gBeh])/2 - (lo+hi)/2}}
	if got := drawnParts(refs[0]); !slices.Equal(got, want) {
		t.Errorf("drew %v, want %v", got, want)
	}
	checkMarksCopyApart(t, "بَ", refs)
}

// A face that places marks, but not this one on this letter, draws it
// where the font does, as HarfBuzz does: nothing is composed.
func TestPDFLeavesUnanchoredMarks(t *testing.T) {
	useArabicMarkFont(t, arabicMarkGPOS())
	var got []uint16
	for _, g := range pdfResolveText("تَ", fontRegular) {
		got = append(got, g.gid)
	}
	if want := []uint16{gTeh, gFatha}; !slices.Equal(got, want) {
		t.Errorf("glyphs %v, want %v", got, want)
	}
}

// hebrewFont is a stand-in Hebrew face: the bundled sans with only shin
// and qamats, gpos as its GPOS and none when nil, and no GSUB or GDEF of
// the bundled font's glyphs. The bundled sans has Hebrew and comes first,
// so the stand-in is drawn from directly (hebrewRefs).
func hebrewFont(t *testing.T, gpos []byte) *ttFont {
	t.Helper()
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	tables := maps.Clone(src.tables)
	delete(tables, "GDEF")
	delete(tables, "GSUB")
	delete(tables, "GPOS")
	tables["cmap"] = cmap12(map[rune]uint16{'ש': gShin, 'ָ': gQamats})
	if gpos != nil {
		tables["GPOS"] = gpos
	}
	path := filepath.Join(t.TempDir(), "HebrewStandIn.ttf")
	if err := os.WriteFile(path, writeSfnt(tables), 0o644); err != nil {
		t.Fatal(err)
	}
	tt, err := loadFontFile(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

// hebrewRefs are word's refs drawn from tt, its points placed.
func hebrewRefs(tt *ttFont, word string) []pdfGlyphRef {
	var refs []pdfGlyphRef
	for _, r := range word {
		refs = append(refs, pdfGlyphRef{font: fontRegular, tt: tt, gid: tt.cmap[r], r: r, ok: true})
	}
	return pdfAttachMarks(refs)
}

// part is the part of refs[0] that draws gid.
func part(t *testing.T, refs []pdfGlyphRef, gid uint16) glyphPart {
	t.Helper()
	for _, p := range drawnParts(refs[0]) {
		if p.gid == gid {
			return p
		}
	}
	t.Fatalf("glyph %d not drawn: %v", gid, drawnParts(refs[0]))
	return glyphPart{}
}

// A Hebrew point is placed by the shaper on the anchor the face's GPOS
// gives; a face with no mark positioning for Hebrew has it centred over
// its letter's advance.
func TestPDFPlacesHebrewPoints(t *testing.T) {
	shinBelow, qamatsAt := [2]int{600, -50}, [2]int{20, 10}
	tt := hebrewFont(t, testLayoutTable("hebr", []testLookup{{tag: "mark", kind: 4,
		raw: testMarkAttach([]uint16{gQamats}, [][3]int{{0, qamatsAt[0], qamatsAt[1]}}, []uint16{gShin}, [][][2]int{{shinBelow}})}}))
	refs := hebrewRefs(tt, "שָ")
	if got, want := part(t, refs, gQamats), at(gQamats, shinBelow, qamatsAt); got != want {
		t.Errorf("qamats drawn at %v, want %v", got, want)
	}
	if got := part(t, refs, gShin); got != (glyphPart{gid: gShin}) {
		t.Errorf("shin drawn at %v", got)
	}
	checkMarksCopyApart(t, "שָ", refs)

	tt = hebrewFont(t, nil)
	refs = hebrewRefs(tt, "שָ")
	lo, hi, _ := tt.glyphXRange(gQamats)
	if got, want := part(t, refs, gQamats), (glyphPart{gid: gQamats, x: int(tt.advances[gShin])/2 - (lo+hi)/2}); got != want {
		t.Errorf("unanchored qamats drawn at %v, want %v", got, want)
	}
	checkMarksCopyApart(t, "שָ", refs)
}

// The page copies out as written: the readers' text of a line of marked
// words, and lam-alef with its vowel still one string.
func TestPDFPlacedMarksCopyAsWritten(t *testing.T) {
	useArabicMarkFont(t, arabicMarkGPOS())
	const line = "بِ لَا لاَ بَ"
	pdf := buildReportPDF(line+"\n", "", nil)
	if got := withoutRTLMarks(pdfReaderText(t, pdf)); !strings.Contains(got, line) {
		t.Errorf("reader text %q, want %q", got, line)
	}
	if !slices.ContainsFunc(pdfDrawnStrings(t, pdf), func(s string) bool { return reversed(s) == "لَا" }) {
		t.Errorf("vocalized lam-alef split across strings: %q", pdfDrawnStrings(t, pdf))
	}
}
