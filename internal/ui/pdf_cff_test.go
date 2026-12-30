package ui

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The test CFF fonts have four glyphs; glyph 3 (中) is the one drawn. It
// calls local subroutine 0, which calls local 2 and holds a hintmask whose
// mask byte reads as callsubr if the mask is not skipped, and global
// subroutine 1. Glyph 2 (文) alone calls local 1 and global 0, so a subset of
// glyph 3 must keep local 0 and 2 and global 1 and empty the rest.
var (
	testGlyph3 = []byte{32, 10, 33, 29, 14} // -107 callsubr, -106 callgsubr, endchar
	testGlyph2 = []byte{33, 10, 32, 29, 14} // -106 callsubr, -107 callgsubr, endchar
	testLocals = [][]byte{
		// 10 20 hstemhm 30 40 hintmask <0x0A> 0 0 rmoveto 10 10 rlineto -105 callsubr return
		{149, 159, 18, 169, 179, 19, 0x0A, 139, 139, 21, 149, 149, 5, 34, 10, 11},
		{149, 149, 5, 11},
		{159, 159, 5, 11},
	}
	testGlobals = [][]byte{{169, 169, 5, 11}, {179, 179, 5, 11}}
	testGlyphs  = [][]byte{{14}, {14}, testGlyph2, testGlyph3}
)

// nameKeyedCFF is a CFF with one Private DICT, as most Latin .otf fonts
// are.
func nameKeyedCFF() []byte {
	head := append([]byte{1, 0, 4, 4}, cffWriteIndex([][]byte{[]byte("TestCFF")})...)
	priv := slices.Concat(cffOp(20, 0), cffOp(cffSubrs, 12)) // defaultWidthX, Subrs past it
	top := func(cs, privOff int) []byte {
		return slices.Concat(cffOp(cffCharStrings, cs), cffOp(cffPrivate, len(priv), privOff))
	}
	topLen := len(cffWriteIndex([][]byte{top(0, 0)}))
	strs, gsubrs, glyphs := cffWriteIndex(nil), cffWriteIndex(testGlobals), cffWriteIndex(testGlyphs)
	cs := len(head) + topLen + len(strs) + len(gsubrs)
	privOff := cs + len(glyphs)
	return slices.Concat(head, cffWriteIndex([][]byte{top(cs, privOff)}), strs, gsubrs, glyphs,
		priv, cffWriteIndex(testLocals))
}

// cidKeyedCFF is a CID-keyed CFF, as Noto Sans CJK is: glyphs 0-1 use
// the first Font DICT, whose subroutines are never called, and 2-3 the
// second, read through an FDSelect of format 3.
func cidKeyedCFF() []byte {
	l := cffLayout{
		head:    [][]byte{{1, 0, 4, 4}, cffWriteIndex([][]byte{[]byte("TestCID")})},
		strings: cffWriteIndex(nil),
		gsubrs:  cffWriteIndex(testGlobals),
		charset: []byte{0, 0, 1, 0, 2, 0, 3},
		// format 3, two ranges: 0 → FD 0, 2 → FD 1, sentinel 4
		fdSelect: []byte{3, 0, 2, 0, 0, 0, 0, 2, 1, 0, 4},
		glyphs:   cffWriteIndex(testGlyphs),
		fds: []cffOutFD{
			{subrs: [][]byte{{139, 139, 5, 11}}},
			{subrs: testLocals},
		},
	}
	return l.write(nil, [2]int{cffStdStrings, cffStdStrings}, len(testGlyphs))
}

// otfWith wraps a CFF table in an OpenType font whose character map gives
// 中 glyph 3 and 文 glyph 2.
func otfWith(t *testing.T, cff []byte) []byte {
	t.Helper()
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	n := len(testGlyphs)
	hhea := slices.Clone(src.tables["hhea"])
	binary.BigEndian.PutUint16(hhea[34:], uint16(n))
	maxp := binary.BigEndian.AppendUint16([]byte{0, 0, 0x50, 0}, uint16(n))
	var hmtx []byte
	for range n {
		hmtx = append(hmtx, 0x08, 0x00, 0, 0) // a full em (Liberation's 2048 units), as a CJK glyph
	}
	b := writeSfnt(map[string][]byte{
		"head": src.tables["head"], "hhea": hhea, "maxp": maxp, "hmtx": hmtx,
		"cmap": cmap12(map[rune]uint16{'中': 3, '文': 2}), "CFF ": cff,
	})
	copy(b, "OTTO")
	return b
}

// subsetCIDs reads a subset's charset (format 0): the CID of each glyph.
func subsetCIDs(t *testing.T, b []byte, c *cffFont) []int {
	t.Helper()
	off := cffLookup(c.top, cffCharset)
	if len(off) != 1 || b[off[0]] != 0 {
		t.Fatalf("charset %v is not format 0", off)
	}
	cids := []int{0}
	for i := 1; i < len(c.glyphs); i++ {
		cids = append(cids, be16(b, off[0]+1+2*(i-1)))
	}
	return cids
}

func TestCFFSubsetKeepsUsedGlyphsAndSubroutines(t *testing.T) {
	for name, src := range map[string][]byte{"name-keyed": nameKeyedCFF(), "CID-keyed": cidKeyedCFF()} {
		t.Run(name, func(t *testing.T) {
			c, err := parseCFF(src, len(testGlyphs))
			if err != nil {
				t.Fatal(err)
			}
			sub := c.subset(map[uint16]string{3: "中"})
			got, err := parseCFF(sub, 2)
			if err != nil {
				t.Fatalf("the subset does not parse: %v", err)
			}
			if len(got.glyphs) != 2 || !bytes.Equal(got.glyphs[1], testGlyph3) {
				t.Fatalf("subset glyphs %v, want .notdef and glyph 3", got.glyphs)
			}
			if cids := subsetCIDs(t, sub, got); !slices.Equal(cids, []int{0, 3}) {
				t.Errorf("CIDs %v: the drawn glyph must keep its glyph number", cids)
			}
			checkSubsetDicts(t, got)
		})
	}
}

// checkSubsetDicts checks a subset of glyph 3 is CID-keyed Adobe-Identity
// and keeps only the subroutines glyph 3 calls.
func checkSubsetDicts(t *testing.T, got *cffFont) {
	t.Helper()
	if ros := cffLookup(got.top, cffROS); len(ros) != 3 || string(got.strings[ros[0]-cffStdStrings]) != "Adobe" ||
		string(got.strings[ros[1]-cffStdStrings]) != "Identity" {
		t.Errorf("ROS %v is not Adobe-Identity", ros)
	}
	fd := got.fds[got.fd(1)]
	for i, want := range [][]byte{testLocals[0], nil, testLocals[2]} {
		if !bytes.Equal(fd.subrs[i], want) {
			t.Errorf("local subroutine %d is %v, want %v", i, fd.subrs[i], want)
		}
	}
	if len(got.gsubrs[0]) != 0 || !bytes.Equal(got.gsubrs[1], testGlobals[1]) {
		t.Errorf("global subroutines %v: want only 1 kept", got.gsubrs)
	}
	// Only .notdef uses the CID-keyed font's first Font DICT, and
	// calls none of its subroutines: it keeps no index of empty ones,
	// which FreeType refuses the font for.
	if len(got.fds) > 1 && len(got.fds[0].subrs) != 0 {
		t.Errorf("uncalled subroutines kept: %v", got.fds[0].subrs)
	}
}

// cff2Font is a variable font's header: CFF2 outlines only.
var cff2Font = []byte("OTTO\x00\x01\x00\x10\x00\x00\x00\x00CFF2\x00\x00\x00\x00\x00\x00\x00\x1c\x00\x00\x00\x00")

// A broken font on the system must be refused, never crash the export.
func TestCFFTruncatedNeverPanics(t *testing.T) {
	for _, src := range [][]byte{nameKeyedCFF(), cidKeyedCFF()} {
		for i := range src {
			c, err := parseCFF(src[:i], len(testGlyphs))
			if err == nil {
				c.subset(map[uint16]string{1: "a", 2: "b", 3: "c"})
			}
		}
	}
}

// A CFF font (an "OTTO" .otf, such as Noto Sans CJK) named in pdf_font
// draws the characters it has, as a CIDFontType0 subset that copies out.
func TestPDFEmbedsCFFFonts(t *testing.T) {
	for name, cff := range map[string][]byte{"name-keyed": nameKeyedCFF(), "CID-keyed": cidKeyedCFF()} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "TestCJK.otf")
			if err := os.WriteFile(path, otfWith(t, cff), 0o644); err != nil {
				t.Fatal(err)
			}
			withFallbackFonts(t, nil, []string{path})
			if pdfDropsText("中文", nil) {
				t.Fatalf("CJK still warns with a CFF font that has it: %v", PDFFontErrors())
			}
			pdf := buildReportPDF("中文", "", nil)
			if got := pdfCopiedText(t, pdf); !strings.Contains(got, "中文") {
				t.Errorf("copied text %q", got)
			}
			for _, want := range []string{"/Subtype /CIDFontType0 ", "/FontFile3 ", "/Subtype /CIDFontType0C", "/W [2 [1000] 3 [1000]]"} {
				if !bytes.Contains(pdf, []byte(want)) {
					t.Errorf("PDF lacks %s", want)
				}
			}
			if bytes.Contains(pdf, []byte("/CIDToGIDMap")) {
				t.Error("a CFF face has a /CIDToGIDMap: its charset maps CIDs")
			}
		})
	}
}

// The system scan, which skipped CFF fonts, uses them.
func TestPDFFallsBackToSystemCFFFonts(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "NotoSansTestCJK-Regular.otf"), otfWith(t, cidKeyedCFF()), 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, []string{dir}, nil)
	font, g := fallbackGlyph('中', fontRegular)
	if font == nil || font.cff == nil || g != 3 {
		t.Fatalf("system CFF font not used for 中: %v, glyph %d", font, g)
	}
}

// A glyph whose subroutine calls cannot be followed keeps every
// subroutine, so it draws as it would whole, never with a hole.
func TestCFFSubsetKeepsAllSubroutinesOfAGlyphItCannotFollow(t *testing.T) {
	c, err := parseCFF(nameKeyedCFF(), len(testGlyphs))
	if err != nil {
		t.Fatal(err)
	}
	c.glyphs[3] = []byte{10, 14} // callsubr with nothing on the stack
	got, err := parseCFF(c.subset(map[uint16]string{3: "中"}), 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range got.fds[0].subrs {
		if !bytes.Equal(s, testLocals[i]) {
			t.Errorf("local subroutine %d emptied", i)
		}
	}
	for i, s := range got.gsubrs {
		if !bytes.Equal(s, testGlobals[i]) {
			t.Errorf("global subroutine %d emptied", i)
		}
	}
}
