package ui

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
)

// Glyphs of the stand-in Devanagari font, which are Liberation Sans's
// letters: only their numbers, advances and boxes matter.
const (
	gKa, gSsa, gTa, gRa   = 36, 37, 38, 39
	gVirama, gIMatra      = 40, 41
	gAnusvara             = 42
	gKssa, gTra           = 43, 44
	gIMatraWide, gCircle  = 45, 46
	anusvaraX, anusvaraY  = 700, 300 // where the font puts it on ka
	kaAnchorX, kaAnchorY  = 900, 1000
	devaKssa, devaTra     = "क्ष", "त्र"
	devaKi, devaKssi      = "कि", "क्षि"
	devaKam, devaJoined   = "कं", "क्\u200dष"
	devaWords             = devaKssa + "क " + devaTra + "क " + devaKi + " " + devaKam
	devaZWNJ, devaCircled = "क\u200cष", "\u25ccि"
)

var devaCmap = map[rune]uint16{'क': gKa, 'ष': gSsa, 'त': gTa, 'र': gRa, '्': gVirama, 'ि': gIMatra,
	'ं': gAnusvara, dottedCircle: gCircle}

// devaGSUB fuses the two conjuncts, and gives the short i a wide form
// before क्ष through a contextual lookup, as real fonts do.
func devaGSUB() []byte {
	covI, covKssa := testCoverage([]uint16{gIMatra}, false), testCoverage([]uint16{gKssa}, false)
	const head = 2 * 10 // format to the one lookup record
	chain := be16s(3, 0, 1, head, 1, head+len(covI), 1, 0, 3)
	chain = append(chain, 0, 0) // pads to head
	return testLayoutTable("dev2", []testLookup{
		{tag: "akhn", lig: []uint16{gKa, gVirama, gSsa}, ligGlyph: gKssa},
		{tag: "cjct", lig: []uint16{gTa, gVirama, gRa}, ligGlyph: gTra},
		{tag: "pres", kind: 6, raw: slices.Concat(chain, covI, covKssa)},
		{tag: "zzzz", singles: [][2]uint16{{gIMatra, gIMatraWide}}},
	})
}

// devaGPOS puts the anusvara's anchor on ka's.
func devaGPOS() []byte {
	mark, base := testCoverage([]uint16{gAnusvara}, false), testCoverage([]uint16{gKa}, false)
	markArray := be16s(1, 0, 6, 1, kaAnchorX-anusvaraX, kaAnchorY-anusvaraY)
	baseArray := be16s(1, 4, 1, kaAnchorX, kaAnchorY)
	const head = 12
	sub := be16s(1, head, head+len(mark), 1, head+len(mark)+len(base), head+len(mark)+len(base)+len(markArray))
	return testLayoutTable("dev2", []testLookup{
		{tag: "abvm", kind: 4, raw: slices.Concat(sub, mark, base, markArray, baseArray)}})
}

// devaFont writes the stand-in font, with its GSUB table replaced by gsub
// when that is not nil.
func devaFont(t *testing.T, gsub []byte) string {
	t.Helper()
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string][]byte{}
	for tag, b := range src.tables {
		tables[tag] = b
	}
	delete(tables, "GDEF")
	tables["cmap"], tables["GSUB"], tables["GPOS"] = cmap12(devaCmap), devaGSUB(), devaGPOS()
	if gsub != nil {
		tables["GSUB"] = gsub
	}
	path := filepath.Join(t.TempDir(), "DevanagariStandIn.ttf")
	if err := os.WriteFile(path, writeSfnt(tables), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// useDevaFont has the stand-in as the system's only font.
func useDevaFont(t *testing.T) {
	t.Helper()
	withFallbackFonts(t, []string{filepath.Dir(devaFont(t, nil))}, nil)
}

// drawnParts are the face's own glyphs a ref draws and where.
func drawnParts(g pdfGlyphRef) []glyphPart {
	if i := int(g.gid) - len(g.tt.advances); i >= 0 {
		return g.tt.made.list[i].parts
	}
	return []glyphPart{{gid: g.gid}}
}

func TestPDFShapesIndicSyllables(t *testing.T) {
	useDevaFont(t)
	tt, _ := fallbackGlyph('क', fontRegular)
	adv := func(g int) int { return int(tt.advances[g]) }
	for text, want := range map[string][]glyphPart{
		devaKssa:    {{gid: gKssa}},
		devaTra:     {{gid: gTra}},
		devaKi:      {{gid: gIMatra}, {gid: gKa, x: adv(gIMatra)}},
		devaKssi:    {{gid: gIMatraWide}, {gid: gKssa, x: adv(gIMatraWide)}},
		devaKam:     {{gid: gKa}, {gid: gAnusvara, x: anusvaraX, y: anusvaraY}},
		devaCircled: {{gid: gIMatra}, {gid: gCircle, x: adv(gIMatra)}},
	} {
		refs := pdfResolveText(text, fontRegular)
		if len(refs) != 1 {
			t.Errorf("%q drew %d glyphs, want one syllable", text, len(refs))
			continue
		}
		if got := drawnParts(refs[0]); !slices.Equal(got, want) {
			t.Errorf("%q: drew %v, want %v", text, got, want)
		}
		if got := refs[0].copyText(); got != text {
			t.Errorf("%q copies as %q", text, got)
		}
	}
}

// The layout measures what is drawn: the conjunct's own advance, not its
// letters'.
func TestPDFMeasuresShapedIndic(t *testing.T) {
	useDevaFont(t)
	tt, _ := fallbackGlyph('क', fontRegular)
	units := func(gids ...int) float64 {
		w := 0
		for _, g := range gids {
			w += int(tt.advances[g])
		}
		return float64(w*1000/tt.unitsPerEm) * 10 / 1000
	}
	for text, want := range map[string]float64{
		devaKssa: units(gKssa), devaTra: units(gTra), devaKi: units(gIMatra, gKa), devaKam: units(gKa, gAnusvara),
	} {
		if got := pdfWidth(text, fontRegular, 10); math.Abs(got-want) > 1e-9 {
			t.Errorf("%q is %v wide, want %v", text, got, want)
		}
	}
}

// Text copies out as written, though its glyphs are drawn in another order
// and number, and the joiners that shape it neither draw nor warn.
func TestPDFIndicCopiesAsWritten(t *testing.T) {
	useDevaFont(t)
	line := devaWords + " " + devaJoined + " " + devaZWNJ
	if pdfDropsText(line, nil) {
		t.Error("shaped text warned that the PDF loses it")
	}
	pdf := buildReportPDF("# "+line+"\n\n"+line+"\n\n| "+line+" | b |\n|---|---|\n| "+line+" | c |\n", "", nil)
	if got := pdfCopiedText(t, pdf); strings.Count(got, line) != 4 || strings.Contains(got, "?") {
		t.Errorf("copied text %q, want %q four times", got, line)
	}
}

// pdf.js gives a glyph no width when its text has a nonspacing mark
// anywhere in it, and skips one whose text ends in a joiner. So a glyph
// that takes width copies out as neither, and the blank one after it as the
// rest of the syllable, in the order written.
func TestPDFIndicMarksCopyApart(t *testing.T) {
	useDevaFont(t)
	for text, want := range map[string][]string{
		devaKssa:          {"क", "्ष"},
		devaTra:           {"त", "्र"},
		devaKi:            {"कि"}, // a spacing vowel sign, drawn first
		devaKssi:          {"क", "्षि"},
		devaKam:           {"क", "ं"},
		devaJoined:        {"क", "्\u200d", "ष"},
		"क\u200c":         {"क", "\u200c"},
		devaKi + "\u0902": {"कि", "ं"},
	} {
		whole := pdfResolveText(text, fontRegular)
		var got []string
		var page pdfPage
		page.glyphs(0, 0, fontRegular, 10, "0 0 0", whole)
		split := splitIndicText(whole)
		for _, g := range split {
			copied := g.copyText()
			got = append(got, copied)
			bad := strings.ContainsFunc(copied, isMark) || strings.HasSuffix(copied, "\u200c") || strings.HasSuffix(copied, "\u200d")
			if bad && (g.width() != 0 || len(drawnParts(g)) != 0) {
				t.Errorf("%q: glyph copying as %q draws %v, %d wide", text, copied, drawnParts(g), g.width())
			}
			if used := page.used[pdfFace{tt: g.tt}][g.gid]; used != copied {
				t.Errorf("%q: the page has glyph %d copy as %q, want %q", text, g.gid, used, copied)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q copies as %q, want %q", text, got, want)
		}
		if pdfRefsWidth(split, 10) != pdfRefsWidth(whole, 10) || !slices.Equal(drawnParts(split[0]), drawnParts(whole[0])) {
			t.Errorf("%q is drawn differently once split", text)
		}
	}
}

// A mark with no letter before it keeps its glyph and its text.
func TestPDFIndicLoneMarkCopies(t *testing.T) {
	useDevaFont(t)
	if got := pdfCopiedText(t, buildReportPDF("a \u0902 b", "", nil)); !strings.Contains(got, "\u0902") {
		t.Errorf("copied text %q", got)
	}
}

// The joiner is kept only where it shapes a conjunct: it still goes with
// the emoji it composes.
func TestPDFDisplayKeepsIndicJoiners(t *testing.T) {
	for in, want := range map[string]string{
		devaJoined:                       devaJoined,
		"a 👩\u200d🔬 b":                   "a  b",
		devaKi + "👩\u200d🔬":              devaKi,
		"x\u200dy":                       "xy",
		"\u0dc1\u0dca\u200d\u0dbb\u0dd3": "\u0dc1\u0dca\u200d\u0dbb\u0dd3",
	} {
		if got := pdfDisplay(in); got != want {
			t.Errorf("pdfDisplay(%q) = %q, want %q", in, got, want)
		}
	}
}

// MuPDF copies the gap between two styles as a space, but not after a
// glyph standing for several characters: there the space is drawn.
func TestPDFDrawsSpaceAfterStyledSyllable(t *testing.T) {
	useDevaFont(t)
	got := pdfCopiedText(t, buildReportPDF("**"+devaKi+"** and *"+devaKssa+"* so\n", "", nil))
	if want := devaKi + " and" + devaKssa + " so"; !strings.Contains(got, want) {
		t.Errorf("copied text %q, want %q", got, want)
	}
}

// A word wider than the line is cut between syllables, and no line passes
// the margin.
func TestPDFCutsIndicWordsAtSyllables(t *testing.T) {
	useDevaFont(t)
	word := strings.Repeat(devaKssi+devaKi+devaTra+devaKam, 40)
	const width, size = 200.0, 10.0
	lines := wrapAtoms(pdfAtoms([]pdfRun{{text: word}}), width, size)
	var all strings.Builder
	for _, line := range lines {
		if w := boxWidth(line, size); w > width {
			t.Errorf("a line is %v wide of %v", w, width)
		}
		for _, a := range line {
			all.WriteString(a.text)
			if r := []rune(a.text)[0]; r != 'क' && r != 'त' {
				t.Errorf("a line starts inside a syllable: %q", a.text)
			}
			for _, end := range []string{"्", "\u200d"} {
				if strings.HasSuffix(a.text, end) {
					t.Errorf("a line ends inside a syllable: %q", a.text)
				}
			}
		}
	}
	if len(lines) < 3 || all.String() != word {
		t.Errorf("%d lines hold %q", len(lines), all.String())
	}
}

// A composed syllable is a composite glyph of the embedded font: its parts
// embedded and placed, its box and left side bearing around them.
func TestPDFSubsetHoldsComposedGlyphs(t *testing.T) {
	useDevaFont(t)
	g := pdfResolveText(devaKi, fontRegular)[0]
	src := g.tt
	sub := src.subset(map[uint16]string{g.gid: devaKi})
	if sum := sfntChecksum(sub); sum != 0xB1B0AFBA {
		t.Errorf("font checksum %#x", sum)
	}
	got, err := parseTrueTypeNoCmap(sub)
	if err != nil {
		t.Fatal(err)
	}
	if parts := got.components(int(g.gid)); !slices.Equal(parts, []int{gIMatra, gKa}) {
		t.Fatalf("composed of %v", parts)
	}
	for _, p := range []int{gIMatra, gKa} {
		if s, e := got.glyphRange(p); e == s {
			t.Errorf("part %d has no outline", p)
		}
	}
	if s, e := got.glyphRange(gSsa); e != s {
		t.Error("an unused glyph kept its outline")
	}
	if int(got.advances[g.gid]) != src.advance(g.gid) || got.advances[gKa] != src.advances[gKa] {
		t.Error("the subset's widths differ from those laid out")
	}
	box := func(f *ttFont, g int) (x0, x1 int) {
		s, _ := f.glyphRange(g)
		return bes16(f.tables["glyf"], s+2), bes16(f.tables["glyf"], s+6)
	}
	x0, x1 := box(got, int(g.gid))
	i0, _ := box(src, gIMatra)
	_, k1 := box(src, gKa)
	if want := k1 + int(src.advances[gIMatra]); x0 != i0 || x1 != want {
		t.Errorf("box %d to %d, want %d to %d", x0, x1, i0, want)
	}
	if lsb := bes16(got.tables["hmtx"], 4*int(g.gid)+2); lsb != x0 {
		t.Errorf("left side bearing %d, want xMin %d", lsb, x0)
	}
}

// A CFF font has no composite glyphs: a syllable is a charstring of its
// own, drawing the outlines of its parts where the shaper put them.
func TestPDFComposesCFFSyllables(t *testing.T) {
	for name, cff := range map[string][]byte{"name-keyed": nameKeyedCFF(), "CID-keyed": cidKeyedCFF()} {
		t.Run(name, func(t *testing.T) {
			src, err := parseFont(bytes.NewReader(otfWith(t, cff)), 0)
			if err != nil {
				t.Fatal(err)
			}
			src.tables["cmap"] = cmap12(map[rune]uint16{'क': 3, 'ि': 2})
			src.tables["GSUB"] = testLayoutTable("dev2", []testLookup{{tag: "akhn", lig: []uint16{3, 3, 3}, ligGlyph: 2}})
			otf := writeSfnt(src.tables)
			copy(otf, "OTTO")
			path := filepath.Join(t.TempDir(), "Deva.otf")
			if err := os.WriteFile(path, otf, 0o644); err != nil {
				t.Fatal(err)
			}
			withFallbackFonts(t, nil, []string{path})
			g := pdfResolveText(devaKi, fontRegular)[0]
			if want := []glyphPart{{gid: 2}, {gid: 3, x: 0x800}}; !slices.Equal(drawnParts(g), want) {
				t.Fatalf("drew %v, want %v", drawnParts(g), want)
			}
			if got := pdfCopiedText(t, buildReportPDF(devaKi, "", nil)); !strings.Contains(got, devaKi) {
				t.Errorf("copied text %q", got)
			}
			sub := g.tt.subset(map[uint16]string{g.gid: devaKi})
			c, err := parseCFF(sub, 2)
			if err != nil {
				t.Fatal(err)
			}
			if cids := subsetCIDs(t, sub, c); !slices.Equal(cids, []int{0, int(g.gid)}) {
				t.Errorf("CIDs %v, want the composed glyph's %d", cids, g.gid)
			}
			want := slices.Concat(outlinePoints(t, otf, 2, 0), outlinePoints(t, otf, 3, 0x800))
			// The subset read back as a font of two glyphs.
			hhea := slices.Clone(src.tables["hhea"])
			binary.BigEndian.PutUint16(hhea[34:], 2)
			tables := map[string][]byte{"head": src.tables["head"], "hhea": hhea, "cmap": src.tables["cmap"],
				"maxp": {0, 0, 0x50, 0, 0, 2}, "hmtx": src.tables["hmtx"], "CFF ": sub}
			if got := outlinePoints(t, writeSfnt(tables), 1, 0); len(got) == 0 || !slices.Equal(got, want) {
				t.Errorf("draws %v, want %v", got, want)
			}
		})
	}
}

// outlinePoints are the points glyph gid of an OpenType font draws, moved
// right by dx.
func outlinePoints(t *testing.T, b []byte, gid font.GID, dx float32) []opentype.SegmentPoint {
	t.Helper()
	face, err := font.ParseTTF(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	outline, ok := face.GlyphDataOutline(gid)
	if !ok {
		t.Fatalf("glyph %d has no outline", gid)
	}
	var out []opentype.SegmentPoint
	for _, s := range outline.Segments {
		for _, p := range s.ArgsSlice() {
			p.X += dx
			out = append(out, p)
		}
	}
	return out
}

// A font file is outside input: a GSUB table cut short never crashes the
// export or loses text.
func TestPDFIndicTruncatedGSUB(t *testing.T) {
	full := devaGSUB()
	for n := 0; n < len(full); n += 3 {
		withFallbackFonts(t, nil, []string{devaFont(t, full[:n:n])})
		if got := pdfCopiedText(t, buildReportPDF(devaWords+" "+devaJoined, "", nil)); !strings.Contains(got, devaWords) {
			t.Fatalf("GSUB cut to %d bytes: copied text %q", n, got)
		}
	}
}

// A substitution naming a glyph the font does not have leaves the text
// unshaped rather than embedding a glyph that is not there.
func TestPDFIndicGlyphPastTheFont(t *testing.T) {
	gsub := testLayoutTable("dev2", []testLookup{{tag: "akhn", lig: []uint16{gKa, gVirama, gSsa}, ligGlyph: 0xFFF0}})
	withFallbackFonts(t, nil, []string{devaFont(t, gsub)})
	if refs := pdfResolveText(devaKssi, fontRegular); len(refs) != 4 || refs[0].gid != gKa {
		t.Errorf("drew %d glyphs, want its four characters", len(refs))
	}
	if got := pdfCopiedText(t, buildReportPDF(devaKssi, "", nil)); !strings.Contains(got, devaKssi) {
		t.Errorf("copied text %q", got)
	}
}

// A face the shaper cannot read draws a glyph per character, as before,
// and no '?' for a joiner it has no glyph for.
func TestPDFIndicUnshapedFace(t *testing.T) {
	useDevaFont(t)
	tt, _ := fallbackGlyph('क', fontRegular)
	tt.shapeErr = errNoShaper
	refs := pdfResolveText(devaJoined, fontRegular)
	var gids []uint16
	text := ""
	for _, g := range refs {
		gids, text = append(gids, g.gid), text+g.copyText()
		if !g.ok {
			t.Errorf("%q drew as '?'", g.r)
		}
	}
	if !slices.Equal(gids, []uint16{gKa, gVirama, gSsa}) || text != devaJoined {
		t.Errorf("glyphs %v copying as %q", gids, text)
	}
}

// Without a font for it, Indic text still warns; a script that is not
// shaped keeps a glyph per character.
func TestPDFIndicLimits(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	if !pdfDropsText(devaKi, nil) {
		t.Error("Devanagari with no font for it did not warn")
	}
	dir := t.TempDir()
	fontWith(t, dir, "KhmerStandIn.ttf", 'ក', 'េ')
	withFallbackFonts(t, []string{dir}, nil)
	if refs := pdfResolveText("កេ", fontRegular); len(refs) != 2 || refs[0].r != 'ក' {
		t.Errorf("Khmer drew %v, want its two characters in order", refs)
	}
}

// The serve page can export several reports at once from one face.
func TestPDFIndicConcurrentExports(t *testing.T) {
	useDevaFont(t)
	want := devaWords + " " + devaKssi
	var wg sync.WaitGroup
	pdfs := make([][]byte, 8)
	for i := range pdfs {
		wg.Go(func() { pdfs[i] = buildReportPDF(want, "", nil) })
	}
	wg.Wait()
	for _, pdf := range pdfs {
		if got := pdfCopiedText(t, pdf); !strings.Contains(got, want) {
			t.Errorf("copied text %q", got)
		}
	}
}
