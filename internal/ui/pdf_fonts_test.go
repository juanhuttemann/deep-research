package ui

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/juanhuttemann/deep-research/internal/compute"
)

// The package's tests never read the machine's fonts: what a PDF draws must
// not depend on what the machine running the tests has installed. A test
// that exercises the system scan points it at a directory of its own
// (withFallbackFonts).
func init() { pdfFallback.dirs = func() []string { return nil } }

// withFallbackFonts has the fallback fonts scan dirs as the system's and
// read user as pdf_font, for one test, and forgets what was resolved before
// and after it.
func withFallbackFonts(t *testing.T, dirs, user []string) {
	t.Helper()
	reset := func(d []string, u []string) {
		f := pdfFallback
		f.mu.Lock()
		f.dirs = func() []string { return d }
		f.system, f.scanned = nil, false
		f.mu.Unlock()
		SetPDFFonts(nil)
		SetPDFFonts(u)
		f.mu.Lock()
		f.found = map[foundKey]*ttFont{}
		f.mu.Unlock()
	}
	reset(dirs, user)
	t.Cleanup(func() { reset(nil, nil) })
}

var (
	pdfObjRE   = regexp.MustCompile(`(?s)(\d+) 0 obj\n(.*?)\nendobj`)
	pdfFaceRE  = regexp.MustCompile(`/T(\d+(?:v\d+)?) (\d+) 0 R`)
	pdfToUniRE = regexp.MustCompile(`/ToUnicode (\d+) 0 R`)
	pdfBfRE    = regexp.MustCompile(`<([0-9A-F]{4})> <([0-9A-F]+)>`)
	pdfAnyText = regexp.MustCompile(`/F(\d) [\d.]+ Tf [\d. ]+ rg 1 0 0 1 [\d.]+ [\d.]+ Tm \(((?:[^()\\]|\\.)*)\) Tj` +
		`|/T(\d+(?:v\d+)?) [\d.]+ Tf [\d. ]+ rg (?:[\d. ]+ RG 2 Tr [\d.]+ w )?1 0 [\d.]+ 1 [\d.]+ [\d.]+ Tm (?:<([0-9A-F]*)> Tj|\[((?:<[0-9A-F]*>| -?\d+ )*)\] TJ)`)
	pdfHexRE = regexp.MustCompile(`<([0-9A-F]*)>`)
)

// pdfObjects are a PDF's object bodies by number.
func pdfObjects(pdf []byte) map[string]string {
	out := map[string]string{}
	for _, m := range pdfObjRE.FindAllStringSubmatch(string(pdf), -1) {
		out[m[1]] = m[2]
	}
	return out
}

// pdfToUnicode is each fallback face's /ToUnicode map, by its resource
// number: what a viewer copies out of the PDF for each glyph.
func pdfToUnicode(t *testing.T, pdf []byte) map[string]map[string]string {
	t.Helper()
	objs := pdfObjects(pdf)
	out := map[string]map[string]string{}
	for _, m := range pdfFaceRE.FindAllStringSubmatch(string(pdf), -1) {
		face := objs[m[2]]
		if !strings.Contains(face, "/Subtype /Type0") || !strings.Contains(face, "/Encoding /Identity-H") {
			t.Fatalf("face /T%s is not an Identity-H Type0 font: %s", m[1], face)
		}
		uni := pdfToUniRE.FindStringSubmatch(face)
		if uni == nil {
			t.Fatalf("face /T%s has no /ToUnicode", m[1])
		}
		cmap := map[string]string{}
		for _, bf := range pdfBfRE.FindAllStringSubmatch(objs[uni[1]], -1) {
			var u []uint16
			for i := 0; i+4 <= len(bf[2]); i += 4 {
				v, _ := strconv.ParseUint(bf[2][i:i+4], 16, 16)
				u = append(u, uint16(v))
			}
			cmap[bf[1]] = string(utf16.Decode(u))
		}
		out[m[1]] = cmap
	}
	return out
}

// pdfCopiedText is the text a reader copies out of the PDF, in drawing
// order: the standard fonts' bytes decoded, and each fallback glyph through
// its face's /ToUnicode map.
func pdfCopiedText(t *testing.T, pdf []byte) string {
	t.Helper()
	return pdfDrawnText(t, string(pdf), pdfToUnicode(t, pdf))
}

// pdfDrawnText is the text the strings in content copy out as.
func pdfDrawnText(t *testing.T, content string, uni map[string]map[string]string) string {
	t.Helper()
	var sb strings.Builder
	for _, m := range pdfAnyText.FindAllStringSubmatch(content, -1) {
		if m[1] != "" {
			font, _ := strconv.Atoi(m[1])
			sb.WriteString(unescapePDF(m[2], pdfFont(font-1)))
			continue
		}
		glyphs := m[4]
		for _, h := range pdfHexRE.FindAllStringSubmatch(m[5], -1) { // a TJ array's strings
			glyphs += h[1]
		}
		for i := 0; i+4 <= len(glyphs); i += 4 {
			r, ok := uni[m[3]][glyphs[i:i+4]]
			if !ok {
				t.Fatalf("glyph %s of /T%s is not in its /ToUnicode map", glyphs[i:i+4], m[3])
			}
			sb.WriteString(r)
		}
	}
	return sb.String()
}

func TestPDFDrawsExtendedScriptsFromEmbeddedFonts(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	lines := []string{
		"Dvořák, Łódź, Kraków, İstanbul, Şişli, Ğ, Ţ",
		"Москва и Київ",
		"Ἀθῆναι, Ελληνικά, άέήίόύώ",
		"┌──┐ │ok│ └──┘",
	}
	src := "# " + lines[0] + "\n\n*" + lines[1] + "*\n\n**" + lines[2] + "**\n\n```\n" + lines[3] + "\n```\n"
	if pdfDropsText(src, nil) {
		t.Fatal("extended scripts still warn")
	}
	pdf := buildReportPDF(src, "", nil)
	got := pdfCopiedText(t, pdf)
	for _, l := range lines {
		if !strings.Contains(got, l) {
			t.Errorf("copied text lacks %q:\n%s", l, got)
		}
	}
	if strings.Contains(got, "?") {
		t.Errorf("a character drew as '?': %s", got)
	}
	for _, want := range []string{"/CIDFontType2", "/FontFile2", "/CIDToGIDMap /Identity", "/Filter /FlateDecode"} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Errorf("PDF lacks %s", want)
		}
	}
	// The heading is bold: Liberation Sans Bold draws it, so it is not
	// stroked; the italic line is slanted.
	if !bytes.Contains(pdf, []byte("LiberationSans-Bold")) {
		t.Error("bold text did not use the bold face")
	}
	if !bytes.Contains(pdf, []byte(" 1 0 "+pdfNum(pdfSlant)+" 1 ")) {
		t.Error("italic fallback text is not slanted")
	}
	if !bytes.Contains(pdf, []byte("LiberationMono")) {
		t.Error("code did not use the mono face")
	}
}

// A report the standard fonts draw embeds nothing: it is the PDF it was.
func TestPDFStandardTextEmbedsNothing(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	pdf := buildReportPDF("# Café crème\n\nPlain text, € and π ≤ 3.2 → ok.\n", "", nil)
	if bytes.Contains(pdf, []byte("/Type0")) || bytes.Contains(pdf, []byte("FontFile")) {
		t.Error("text the standard fonts draw embedded a font")
	}
}

// The width laid out is the width drawn: a fallback glyph is measured by
// its face's own advance.
func TestPDFMeasuresFallbackGlyphs(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	font, _ := fallbackGlyph('Ж', fontRegular)
	if font == nil {
		t.Fatal("no fallback for Ж")
	}
	want := 0.0
	for _, r := range "Жж" {
		want += float64(int(font.advances[font.cmap[r]])*1000/font.unitsPerEm) * 12 / 1000
	}
	if got := pdfWidth("Жж", fontRegular, 12); got != want {
		t.Errorf("width %v, want %v", got, want)
	}
	// Courier's 600 units, as Liberation Mono's: box drawing lines up.
	if got, want := pdfWidth("─│", fontMono, 10), pdfWidth("ab", fontMono, 10); got != want {
		t.Errorf("box drawing is %v wide in code, letters %v", got, want)
	}
}

func TestTrueTypeSubsetIsAValidFont(t *testing.T) {
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	g := src.cmap['Ж']
	sub := src.subset(map[uint16]string{g: "Ж"})
	if len(sub) >= len(liberationSans)/4 {
		t.Errorf("subset of one glyph is %d bytes of %d", len(sub), len(liberationSans))
	}
	if sum := sfntChecksum(sub); sum != 0xB1B0AFBA {
		t.Errorf("font checksum %#x", sum)
	}
	got, err := parseTrueTypeNoCmap(sub)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.advances) != len(src.advances) || got.advances[g] != src.advances[g] {
		t.Error("glyph numbering or widths changed")
	}
	if s, e := got.glyphRange(int(g)); e-s == 0 {
		t.Error("the used glyph lost its outline")
	}
	if s, e := got.glyphRange(int(src.cmap['Q'])); e-s != 0 {
		t.Error("an unused glyph kept its outline")
	}
}

// parseTrueTypeNoCmap reads a subset, which has no cmap: the PDF maps
// glyphs itself.
func parseTrueTypeNoCmap(b []byte) (*ttFont, error) {
	dir, err := sfntDir(bytes.NewReader(b), 0)
	if err != nil {
		return nil, err
	}
	f := &ttFont{tables: map[string][]byte{}}
	for tag, rec := range dir {
		f.tables[tag] = b[rec.off : rec.off+rec.length]
	}
	return f, f.parseMetrics()
}

// fontWith writes a copy of the bundled sans whose character map also
// gives each of extra a glyph of its own (B, C, ...): a stand-in for a CJK or Arabic system font.
func fontWith(t *testing.T, dir, name string, extra ...rune) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, fontBytes(t, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// fontBytes is the font fontWith writes.
func fontBytes(t *testing.T, extra ...rune) []byte {
	t.Helper()
	src, err := parseFont(bytes.NewReader(liberationSans), 0)
	if err != nil {
		t.Fatal(err)
	}
	m := map[rune]uint16{'A': src.cmap['A']}
	for i, r := range extra {
		m[r] = src.cmap['B'+rune(i)]
	}
	tables := map[string][]byte{}
	for tag, b := range src.tables {
		tables[tag] = b
	}
	tables["cmap"] = cmap12(m)
	return writeSfnt(tables)
}

// collection is a .ttc of faces, each a single font file's bytes, its
// table offsets moved to where the face sits in the collection.
func collection(faces ...[]byte) []byte {
	head := make([]byte, 12+4*len(faces))
	copy(head, "ttcf")
	binary.BigEndian.PutUint32(head[4:], 0x00010000)
	binary.BigEndian.PutUint32(head[8:], uint32(len(faces)))
	out := head
	for i, face := range faces {
		base := len(out)
		binary.BigEndian.PutUint32(out[12+4*i:], uint32(base))
		face = bytes.Clone(face)
		if string(face[:4]) != "OTTO" {
			for j := 0; j < int(binary.BigEndian.Uint16(face[4:])); j++ {
				rec := face[12+16*j+8:]
				binary.BigEndian.PutUint32(rec, binary.BigEndian.Uint32(rec)+uint32(base))
			}
		}
		out = append(out, face...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}

func cmap12(m map[rune]uint16) []byte {
	b := make([]byte, 12+16+12*len(m))
	binary.BigEndian.PutUint16(b[2:], 1)
	binary.BigEndian.PutUint16(b[4:], 3)
	binary.BigEndian.PutUint16(b[6:], 10)
	binary.BigEndian.PutUint32(b[8:], 12)
	sub := b[12:]
	binary.BigEndian.PutUint16(sub, 12)
	binary.BigEndian.PutUint32(sub[4:], uint32(len(sub)))
	binary.BigEndian.PutUint32(sub[12:], uint32(len(m)))
	runes := make([]rune, 0, len(m))
	for r := range m {
		runes = append(runes, r)
	}
	for i := range runes {
		for j := i + 1; j < len(runes); j++ {
			if runes[j] < runes[i] {
				runes[i], runes[j] = runes[j], runes[i]
			}
		}
	}
	for i, r := range runes {
		g := sub[16+12*i:]
		binary.BigEndian.PutUint32(g, uint32(r))
		binary.BigEndian.PutUint32(g[4:], uint32(r))
		binary.BigEndian.PutUint32(g[8:], uint32(m[r]))
	}
	return b
}

// A CJK question draws from a system font when the bundled ones lack it,
// and warns when no font has it.
func TestPDFFallsBackToSystemFonts(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	if !pdfDropsText("日本語", nil) {
		t.Fatal("CJK did not warn with no font that has it")
	}
	dir := t.TempDir()
	fontWith(t, dir, "CJKStandIn.ttf", '日', '本', '語')
	if err := os.WriteFile(filepath.Join(dir, "Variable.otf"), cff2Font, 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, []string{dir}, nil)
	if pdfDropsText("日本語", nil) {
		t.Fatal("CJK still warns with a system font that has it")
	}
	pdf := buildReportPDF("**日本語**", "", nil)
	if got := pdfCopiedText(t, pdf); !strings.Contains(got, "日本語") {
		t.Errorf("copied text %q", got)
	}
	// The stand-in has no bold: bold is drawn by stroking.
	if !bytes.Contains(pdf, []byte(" RG 2 Tr ")) {
		t.Error("bold text in a face with no bold is not emboldened")
	}
	if pdfDropsText("العربية", nil) == false {
		t.Error("a script no font has stopped warning")
	}
}

// pdf_font is tried before the system's fonts, and a file it names that
// cannot be used is reported, not fatal.
func TestPDFFontSettingComesFirst(t *testing.T) {
	sys, mine := t.TempDir(), t.TempDir()
	fontWith(t, sys, "System.ttf", '中')
	path := fontWith(t, mine, "Mine.ttf", '中')
	cff2 := filepath.Join(mine, "variable.otf")
	if err := os.WriteFile(cff2, cff2Font, 0o644); err != nil {
		t.Fatal(err)
	}
	withFallbackFonts(t, []string{sys}, []string{filepath.Join(mine, "missing.ttf"), cff2, path})
	font, _ := fallbackGlyph('中', fontRegular)
	if font == nil {
		t.Fatal("no font for 中")
	}
	if pdfFallback.userOK[0] != font {
		t.Error("the system font was used before pdf_font's")
	}
	errs := strings.Join(PDFFontErrors(), "\n")
	if !strings.Contains(errs, "missing.ttf") || !strings.Contains(errs, "CFF2 (variable) fonts are not supported") {
		t.Errorf("unusable pdf_font files not reported: %q", errs)
	}
}

// The lost-text warning reads the charts' text too, which it skipped.
func TestPDFWarningCoversChartText(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	md := "![chart](c.svg)\n"
	chart := func(title string) map[string]compute.Chart {
		return map[string]compute.Chart{"c.svg": {Title: title, Kind: compute.KindBar,
			Points: []compute.Point{{Label: "a", Value: 1, Text: "1"}, {Label: "b", Value: 2, Text: "2"}}}}
	}
	if !pdfDropsText(md, chart("مبيعات")) {
		t.Error("a chart title no font has did not warn")
	}
	if pdfDropsText(md, chart("Продажи")) {
		t.Error("a chart title the bundled fonts draw warned")
	}
}

func TestBundledFontsLoad(t *testing.T) {
	for name, data := range map[string][]byte{"sans": liberationSans, "bold": liberationSansBold, "mono": liberationMono} {
		f, err := parseFont(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := f.cmap['Ж']; !ok {
			t.Errorf("%s lacks Cyrillic", name)
		}
	}
}

// namedFont is fontBytes' face under the PostScript name ps, as a regional
// face of a CJK font is told apart.
func namedFont(t *testing.T, ps string, extra ...rune) []byte {
	t.Helper()
	face, err := parseFont(bytes.NewReader(fontBytes(t, extra...)), 0)
	if err != nil {
		t.Fatal(err)
	}
	face.tables["name"] = nameTable(ps)
	return writeSfnt(face.tables)
}

// nameTable is a name table holding only the PostScript name (ID 6), in
// the Windows Unicode encoding.
func nameTable(ps string) []byte {
	s := utf16.Encode([]rune(ps))
	b := make([]byte, 6+12, 6+12+2*len(s))
	binary.BigEndian.PutUint16(b[2:], 1)
	binary.BigEndian.PutUint16(b[4:], 18)
	rec := b[6:]
	binary.BigEndian.PutUint16(rec[0:], 3)
	binary.BigEndian.PutUint16(rec[2:], 1)
	binary.BigEndian.PutUint16(rec[4:], 0x409)
	binary.BigEndian.PutUint16(rec[6:], 6)
	binary.BigEndian.PutUint16(rec[8:], uint16(2*len(s)))
	for _, u := range s {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return b
}

func TestTextRegion(t *testing.T) {
	for _, tc := range []struct {
		text string
		want cjkRegion
	}{
		{"An English report.", regionNone},
		{"这是我们的报告。", regionSC},
		{"這是我們的報告。", regionTC},
		{"中文", regionSC},          // nothing tells the scripts apart
		{"ㄅㄆㄇ 中文", regionTC},      // Bopomofo is Taiwan's
		{"日本語のレポート", regionJP},    // kana
		{"한국어 보고서와 漢字", regionKR}, // Hangul, Hanja too
		{"ソウルの서울특별시", regionKR},   // more Hangul than kana
		{"東京ガイド 서울", regionJP},    // more kana than Hangul
		{"这是我们的報告", regionSC},     // more simplified than traditional
		{"Résumé, Ελληνικά, Русский", regionNone},
	} {
		if got := textRegion(tc.text); got != tc.want {
			t.Errorf("textRegion(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestFaceRegion(t *testing.T) {
	for ps, want := range map[string]cjkRegion{
		"NotoSansCJKjp-Regular":     regionJP,
		"NotoSansCJKkr-Bold":        regionKR,
		"NotoSansCJKsc-Regular":     regionSC,
		"NotoSerifCJKtc-Regular":    regionTC,
		"NotoSansCJKhk-Regular":     regionHK,
		"NotoSansMonoCJKsc-Regular": regionSC,
		"SourceHanSansSC-Regular":   regionSC,
		"NotoSansJP-Regular":        regionJP,
		"PingFangTC-Regular":        regionTC,
		"PingFangHK-Regular":        regionHK,
		"HiraginoSans-W3":           regionJP,
		"HiraginoSansGB-W3":         regionSC,
		"MicrosoftYaHei":            regionSC,
		"MicrosoftJhengHeiRegular":  regionTC,
		"MalgunGothic":              regionKR,
		"MS-Gothic":                 regionJP,
		"MingLiU_HKSCS":             regionHK,
		"Ming-Lt-HKSCS-ExtB":        regionHK,
		"MS-UIGothic":               regionJP,
		"MicrosoftYaHeiUI":          regionSC,
		"YuGothic-Regular":          regionJP,
		"MingLiU-ExtB":              regionTC,
		"PMingLiU":                  regionTC,
		"DroidSansFallback":         regionNone,
		"LiberationSans":            regionNone,
		"Font":                      regionNone,
	} {
		if got := faceRegion(ps); got != want {
			t.Errorf("faceRegion(%q) = %q, want %q", ps, got, want)
		}
	}
}
