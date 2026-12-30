package ui

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
)

var (
	pdfMatrixRE     = regexp.MustCompile(`[\d.-]+ [\d.-]+ ([\d.-]+) [\d.-]+ [\d.-]+ [\d.-]+ Tm`)
	pdfDescendantRE = regexp.MustCompile(`/DescendantFonts \[(\d+) 0 R\]`)
	pdfDescriptorRE = regexp.MustCompile(`/FontDescriptor (\d+) 0 R`)
	pdfFontFileRE   = regexp.MustCompile(`/FontFile2 (\d+) 0 R`)
)

// embeddedTrueType is the font file of each embedded TrueType face in pdf,
// by its resource number, with cmap added so that it can be read back.
func embeddedTrueType(t *testing.T, pdf, cmap []byte) map[string][]byte {
	t.Helper()
	objs := pdfObjects(pdf)
	out := map[string][]byte{}
	for _, m := range pdfFaceRE.FindAllStringSubmatch(string(pdf), -1) {
		obj := objs[m[2]]
		for _, re := range []*regexp.Regexp{pdfDescendantRE, pdfDescriptorRE, pdfFontFileRE} {
			ref := re.FindStringSubmatch(obj)
			if ref == nil {
				t.Fatalf("face /T%s: no %s in %s", m[1], re, obj)
			}
			obj = objs[ref[1]]
		}
		_, data, _ := strings.Cut(obj, "stream\n")
		r, err := zlib.NewReader(strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[m[1]] = withCmap(t, b, cmap)
	}
	return out
}

// withCmap is a subset font file with a character map, which it is embedded
// without and a font reader wants.
func withCmap(t *testing.T, b, cmap []byte) []byte {
	t.Helper()
	dir, err := sfntDir(bytes.NewReader(b), 0)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string][]byte{"cmap": cmap}
	for tag, rec := range dir {
		tables[tag] = b[rec.off : rec.off+rec.length]
	}
	return writeSfnt(tables)
}

// checkSlanted checks got draws want's points sheared, to a font unit.
func checkSlanted(t *testing.T, got, want []opentype.SegmentPoint) {
	t.Helper()
	if len(got) == 0 || len(got) != len(want) {
		t.Fatalf("draws %d points, want %d", len(got), len(want))
	}
	for i, p := range want {
		x, y := float64(p.X)+pdfSlant*float64(p.Y), float64(p.Y)
		if math.Abs(float64(got[i].X)-x) > 1 || math.Abs(float64(got[i].Y)-y) > 1 {
			t.Fatalf("point %d is %v, want %v, %v", i, got[i], x, y)
		}
	}
}

// Italic text in an embedded face was slanted by its text matrix, which
// pdf.js took for turned text: it copied a line break before each italic
// word. The matrix is upright and the face's outlines slanted.
func TestPDFItalicFallbackIsSlantedByItsFont(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	pdf := buildReportPDF("Слово и *наклон* слово, **жирный** и ***наклон***.\n", "", nil)
	for _, m := range pdfMatrixRE.FindAllStringSubmatch(string(pdf), -1) {
		if m[1] != "0" {
			t.Errorf("text matrix %q is sheared", m[0])
		}
	}
	// The spaces between styles are gaps, not glyphs.
	if got, want := pdfCopiedText(t, pdf), "Слово инаклонслово,жирныйинаклон."; !strings.Contains(got, want) {
		t.Errorf("copied text %q lacks %q", got, want)
	}
	files := embeddedTrueType(t, pdf, pdfFallback.sans.tables["cmap"])
	uni := pdfToUnicode(t, pdf)
	for _, src := range []struct {
		font *ttFont
		file []byte
	}{{pdfFallback.sans, liberationSans}, {pdfFallback.sansBold, liberationSansBold}} {
		name := pdfFace{tt: src.font, slant: true}.resource()[1:]
		if files[name] == nil || len(uni[name]) == 0 {
			t.Fatalf("no slanted face /T%s", name)
		}
		for hex := range uni[name] {
			gid, _ := strconv.ParseUint(hex, 16, 16)
			if gid == 0 { // the map's codespace line, no glyph drawn
				continue
			}
			checkSlanted(t, outlinePoints(t, files[name], font.GID(gid), 0), outlinePoints(t, src.file, font.GID(gid), 0))
		}
	}
}

// A composed glyph is slanted whole, its parts where they were, and its
// left side bearing is its xMin: a rasterizer shifts it by the difference.
func TestSlantedTrueTypeSubset(t *testing.T) {
	useDevaFont(t)
	g := pdfResolveText(devaKi, fontItalic)[0]
	if len(drawnParts(g)) < 2 {
		t.Fatal("the syllable is not a composed glyph")
	}
	used := map[uint16]string{g.gid: devaKi}
	cmap := g.tt.tables["cmap"]
	upright, slanted := withCmap(t, g.tt.subset(used), cmap), withCmap(t, g.tt.slantedSubset(used), cmap)
	checkSlanted(t, outlinePoints(t, slanted, font.GID(g.gid), 0), outlinePoints(t, upright, font.GID(g.gid), 0))
	got, err := parseFont(bytes.NewReader(slanted), 0)
	if err != nil {
		t.Fatal(err)
	}
	start, _ := got.glyphRange(int(g.gid))
	xMin := bes16(got.tables["glyf"], start+2)
	if lsb := bes16(got.tables["hmtx"], 4*int(g.gid)+2); lsb != xMin {
		t.Errorf("left side bearing %d, want xMin %d", lsb, xMin)
	}
	if got.advance(g.gid) != g.tt.advance(g.gid) {
		t.Errorf("advance %d, want %d", got.advance(g.gid), g.tt.advance(g.gid))
	}
}

// A CFF face's glyphs are slanted too, its own and the composed ones.
func TestSlantedCFFSubset(t *testing.T) {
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
			g := pdfResolveText(devaKi, fontItalic)[0]
			// The subset read back as a font of three glyphs: .notdef, the
			// face's glyph 3 and the composed one.
			hhea := slices.Clone(src.tables["hhea"])
			binary.BigEndian.PutUint16(hhea[34:], 3)
			cffSub := g.tt.slantedSubset(map[uint16]string{3: "क", g.gid: devaKi})
			sub := writeSfnt(map[string][]byte{"head": src.tables["head"], "hhea": hhea, "cmap": src.tables["cmap"],
				"maxp": {0, 0, 0x50, 0, 0, 3}, "hmtx": src.tables["hmtx"],
				"CFF ": cffSub})
			// The outlines call no subroutine: FreeType refuses a font whose
			// subroutine index has entries and all of them empty.
			c, err := parseCFF(cffSub, 3)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.gsubrs) != 0 || slices.ContainsFunc(c.fds, func(fd cffFD) bool { return len(fd.subrs) != 0 }) {
				t.Error("the subset keeps emptied subroutines")
			}
			own := outlinePoints(t, otf, 3, 0)
			checkSlanted(t, outlinePoints(t, sub, 1, 0), own)
			checkSlanted(t, outlinePoints(t, sub, 2, 0), slices.Concat(outlinePoints(t, otf, 2, 0), outlinePoints(t, otf, 3, 0x800)))
		})
	}
}

// A font file is outside input: a face whose outlines cannot be read for
// slanting is embedded upright, its text kept.
func TestSlantedSubsetOfAnUnreadableFace(t *testing.T) {
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	src.tables["cmap"] = nil
	used := map[uint16]string{src.cmap['Ж']: "Ж"}
	if !bytes.Equal(src.slantedSubset(used), src.subset(used)) {
		t.Error("the face is not embedded as it is")
	}
}
