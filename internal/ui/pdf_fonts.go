package ui

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
)

// The fonts a rune falls back to when neither the standard PDF fonts
// (WinAnsi Helvetica and Courier) nor Symbol has it, in order: the bundled
// Liberation faces, the font files pdf_font names, then the system's fonts.
// Each is embedded as a subset, so the PDF draws the same everywhere; a
// report in plain Latin text embeds nothing and is the PDF it always was.
//
// Liberation Sans is metric-compatible with Helvetica and Liberation Mono
// with Courier, so a word that mixes a standard font's letters with a
// fallback's ("Dvořák") keeps one look, and a code block's box drawing lines
// up with its Courier text. They are SIL OFL 1.1 (fonts/LICENSE).

//go:embed fonts/LiberationSans-Regular.ttf
var liberationSans []byte

//go:embed fonts/LiberationSans-Bold.ttf
var liberationSansBold []byte

//go:embed fonts/LiberationMono-Regular.ttf
var liberationMono []byte

// pdfFallback is the process's fallback fonts. They are loaded on the first
// rune that needs one, and the system's fonts are scanned only for a rune
// no bundled or configured font has.
var pdfFallback = &fallbackFonts{}

type fallbackFonts struct {
	mu       sync.Mutex
	loaded   bool
	sans     *ttFont
	sansBold *ttFont
	mono     *ttFont
	user     []string // pdf_font, as SetPDFFonts was given it
	userOK   []*ttFont
	errs     []string // pdf_font files that could not be used
	system   []*fontCandidate
	scanned  bool
	found    map[foundKey]*ttFont // resolved runes, nil for none
	region   cjkRegion            // the report being drawn's, see buildReportPDF
	nextID   int
	loadFile func(path string, index int) (*ttFont, error)
	dirs     func() []string
}

// foundKey is a resolved rune: a CJK rune is resolved per report region,
// any other with none.
type foundKey struct {
	r      rune
	region cjkRegion
}

// fontCandidate is a system font known only by its character map and
// region until a rune it has is drawn.
type fontCandidate struct {
	path   string
	index  int
	cmap   map[rune]uint16
	region cjkRegion
	font   *ttFont
	err    error
}

// SetPDFFonts sets the font files (pdf_font) the PDF export draws from,
// after its bundled fonts and before the system's, for the characters
// those lack. It forgets what was resolved with the previous list.
func SetPDFFonts(paths []string) {
	f := pdfFallback
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.Equal(paths, f.user) {
		return
	}
	f.user = slices.Clone(paths)
	f.userOK, f.errs, f.found = nil, nil, nil
	if f.loaded {
		f.loadUser()
	}
}

// PDFFontErrors are the pdf_font files that could not be used, each with
// why, once a PDF has needed them.
func PDFFontErrors() []string {
	f := pdfFallback
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.errs)
}

// fallbackGlyph is the face and glyph that draw r in style s, or nil.
func fallbackGlyph(r rune, s pdfFont) (*ttFont, uint16) {
	f := pdfFallback
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	// A style's own face first: bold text in Liberation Sans Bold, code in
	// Liberation Mono. Their coverage is the regular face's.
	switch s {
	case fontBold, fontBoldItalic:
		if g, ok := f.sansBold.cmap[r]; ok {
			return f.sansBold, g
		}
	case fontMono:
		if g, ok := f.mono.cmap[r]; ok {
			return f.mono, g
		}
	}
	if g, ok := f.sans.cmap[r]; ok {
		return f.sans, g
	}
	key := foundKey{r: r}
	if isCJKRune(r) {
		key.region = f.region
	}
	font, ok := f.found[key]
	if !ok {
		font = f.search(r, key.region)
		f.found[key] = font
	}
	if font == nil {
		return nil, 0
	}
	return font, font.cmap[r]
}

func (f *fallbackFonts) load() {
	if f.loaded {
		return
	}
	f.loaded = true
	if f.loadFile == nil {
		f.loadFile = loadFontFile
	}
	if f.dirs == nil {
		f.dirs = systemFontDirs
	}
	f.sans = f.bundled(liberationSans)
	f.sansBold = f.bundled(liberationSansBold)
	f.mono = f.bundled(liberationMono)
	f.loadUser()
}

func (f *fallbackFonts) bundled(data []byte) *ttFont {
	font, err := parseFont(bytes.NewReader(data), 0)
	if err != nil {
		panic("bundled font: " + err.Error()) // the build embeds them; a test pins them
	}
	return f.register(font)
}

func (f *fallbackFonts) register(font *ttFont) *ttFont {
	f.nextID++
	font.id = f.nextID
	return font
}

// loadUser loads every face of each pdf_font file, a collection's in index
// order: the face with a script is often not a .ttc's first. A face that
// cannot be used is reported and skipped, the file's others kept.
func (f *fallbackFonts) loadUser() {
	f.found = map[foundKey]*ttFont{}
	for _, p := range f.user {
		n, err := fontFaces(p)
		if err != nil {
			f.errs = append(f.errs, fmt.Sprintf("pdf_font %s: %v", p, err))
			continue
		}
		for i := 0; i < n; i++ {
			font, err := f.loadFile(p, i)
			switch {
			case err == nil:
				f.userOK = append(f.userOK, f.register(font))
			case n == 1:
				f.errs = append(f.errs, fmt.Sprintf("pdf_font %s: %v", p, err))
			default:
				f.errs = append(f.errs, fmt.Sprintf("pdf_font %s (face %d of %d): %v", p, i+1, n, err))
			}
		}
	}
}

// fontFaces is how many faces the font file at path holds: one, or a
// collection's count.
func fontFaces(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	offs, err := sfntOffsets(file)
	if err != nil {
		return 0, err
	}
	return len(offs), nil
}

// setRegion has the fallback fonts draw a CJK rune from a face of region,
// when the tier that has it holds one; regionNone takes each tier's first.
func (f *fallbackFonts) setRegion(region cjkRegion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.region = region
}

// search finds r in the configured fonts, then in the system's. Within the
// tier that has r, a face of region want comes before the tier's first: a
// collection's first face is often another region's (Noto Sans CJK's is
// Japanese). A configured face is never passed over for a system one.
func (f *fallbackFonts) search(r rune, want cjkRegion) *ttFont {
	if font := f.searchUser(r, want); font != nil {
		return font
	}
	if !f.scanned {
		f.scanned = true
		f.system = scanFonts(f.dirs())
	}
	return f.searchSystem(r, want)
}

func (f *fallbackFonts) searchUser(r rune, want cjkRegion) *ttFont {
	var first *ttFont
	for _, font := range f.userOK {
		if _, ok := font.cmap[r]; !ok {
			continue
		}
		if want == regionNone || faceRegion(font.name) == want {
			return font
		}
		if first == nil {
			first = font
		}
	}
	return first
}

func (f *fallbackFonts) searchSystem(r rune, want cjkRegion) *ttFont {
	var first *ttFont
	for _, c := range f.system {
		if !c.covers(r) {
			continue
		}
		if want != regionNone && c.region != want {
			if first == nil {
				first = f.loadCandidate(c)
			}
			continue
		}
		if font := f.loadCandidate(c); font != nil {
			return font
		}
	}
	return first
}

// covers reads c's character map and region the first time, and reports
// whether it has r.
func (c *fontCandidate) covers(r rune) bool {
	if c.cmap == nil && c.err == nil {
		var name string
		c.cmap, name, c.err = fileCoverage(c.path, c.index)
		c.region = faceRegion(name)
	}
	_, ok := c.cmap[r]
	return ok
}

// loadCandidate loads c's face the first time, nil if it cannot be used.
func (f *fallbackFonts) loadCandidate(c *fontCandidate) *ttFont {
	if c.font == nil && c.err == nil {
		if c.font, c.err = f.loadFile(c.path, c.index); c.err == nil {
			f.register(c.font)
		}
	}
	return c.font
}

func loadFontFile(path string, index int) (*ttFont, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	offs, err := sfntOffsets(file)
	if err != nil {
		return nil, err
	}
	if index >= len(offs) {
		return nil, fmt.Errorf("no font %d in the collection", index)
	}
	return parseFont(file, offs[index])
}

func fileCoverage(path string, index int) (map[rune]uint16, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = file.Close() }()
	offs, err := sfntOffsets(file)
	if err != nil || index >= len(offs) {
		return nil, "", fmt.Errorf("no font %d: %v", index, err)
	}
	return fontCoverage(file, offs[index])
}

// systemFontDirs are where each system keeps its fonts, the user's own
// included.
func systemFontDirs() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		dirs := []string{filepath.Join(os.Getenv("WINDIR"), "Fonts")}
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			dirs = append(dirs, filepath.Join(d, "Microsoft", "Windows", "Fonts"))
		}
		return dirs
	case "darwin":
		return []string{"/System/Library/Fonts", "/Library/Fonts", filepath.Join(home, "Library", "Fonts")}
	}
	dirs := []string{filepath.Join(home, ".local", "share", "fonts"), filepath.Join(home, ".fonts")}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		dirs = append(dirs, filepath.Join(d, "fonts"))
	}
	data := os.Getenv("XDG_DATA_DIRS")
	if data == "" {
		data = "/usr/local/share:/usr/share"
	}
	for _, d := range filepath.SplitList(data) {
		dirs = append(dirs, filepath.Join(d, "fonts"))
	}
	return append(dirs, "/usr/X11R6/lib/X11/fonts")
}

// maxScannedFonts bounds the scan of a system with a huge font library.
const maxScannedFonts = 4000

// scanFonts lists the font files under dirs, one candidate per font in a
// collection, broad-coverage families first and regular weights before
// the rest, so a rune comes from the face most likely to suit body text.
func scanFonts(dirs []string) []*fontCandidate {
	var out []*fontCandidate
	seen := map[string]bool{}
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || len(out) >= maxScannedFonts {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".ttf" && ext != ".otf" && ext != ".ttc" || seen[path] || skippedFont(path) {
				return nil
			}
			seen[path] = true
			n := 1
			if ext == ".ttc" {
				if faces, err := fontFaces(path); err == nil {
					n = faces
				}
			}
			for i := 0; i < n; i++ {
				out = append(out, &fontCandidate{path: path, index: i})
			}
			return nil
		})
	}
	slices.SortStableFunc(out, func(a, b *fontCandidate) int {
		return fontRank(a.path) - fontRank(b.path)
	})
	return out
}

// preferredFonts are families with wide coverage drawn for body text, in
// the order they are tried, matched against the file name.
var preferredFonts = []string{
	"notosans", "notonaskh", "droidsansfallback", "wqy", "msyh", "yugoth",
	"malgun", "arialuni", "pingfang", "applesdgothic", "hiragino", "simsun", "msgothic", "nirmala",
	"segoeui", "arial", "dejavusans", "freesans", "liberationsans",
}

// styleWords mark a face that is not the regular one.
var styleWords = []string{"bold", "italic", "oblique", "light", "thin", "black", "heavy", "medium",
	"semi", "extra", "ultra", "condensed", "narrow", "mono", "serif", "symbol"}

func fontRank(path string) int {
	name := strings.ToLower(strings.ReplaceAll(filepath.Base(path), " ", ""))
	rank := len(preferredFonts)
	for i, p := range preferredFonts {
		if strings.HasPrefix(name, p) {
			rank = i
			break
		}
	}
	rank *= 2
	for _, w := range styleWords {
		if strings.Contains(name, w) {
			rank = 2*len(preferredFonts) + 2
			break
		}
	}
	return rank
}

// skippedFont are fonts whose glyphs are not the character: placeholder
// boxes for every code point (LastResort) or pictures (emoji).
func skippedFont(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	for _, s := range []string{"lastresort", "emoji", "unifont"} {
		if strings.Contains(name, s) {
			return true
		}
	}
	return false
}

// pdfEmbedded is one fallback face resource's use in a document: the
// glyphs drawn and the text each stands for (two letters for a lam-alef
// ligature), for the /ToUnicode map.
type pdfEmbedded struct {
	face  pdfFace
	glyph map[uint16]string
}

// usedFonts merges every page's fallback glyphs, ordered by face and
// resource.
func usedFonts(pages []*pdfPage) []pdfEmbedded {
	byFace := map[pdfFace]map[uint16]string{}
	for _, p := range pages {
		for face, glyphs := range p.used {
			if byFace[face] == nil {
				byFace[face] = map[uint16]string{}
			}
			for g, r := range glyphs {
				byFace[face][g] = r
			}
		}
	}
	out := make([]pdfEmbedded, 0, len(byFace))
	for face, glyphs := range byFace {
		out = append(out, pdfEmbedded{face, glyphs})
	}
	slices.SortFunc(out, func(a, b pdfEmbedded) int {
		if a.face.tt.id != b.face.tt.id {
			return a.face.tt.id - b.face.tt.id
		}
		if a.face.variant != b.face.variant {
			return a.face.variant - b.face.variant
		}
		if a.face.slant { // the upright one first
			return 1
		}
		return -1
	})
	return out
}

// objects adds the face's descendant font, descriptor, font file and
// /ToUnicode map, and returns its Type0 font dictionary.
func (e pdfEmbedded) objects(add func(string) int) string {
	f := e.face.tt
	gids := make([]int, 0, len(e.glyph))
	for g := range e.glyph {
		gids = append(gids, int(g))
	}
	slices.Sort(gids)
	// The variant is in the tag: two resources of a face holding the same
	// glyphs copy them out differently, so they must not share a name. So
	// is the slant, whose outlines differ.
	name := subsetTag(e.face, gids) + "+" + f.name
	file, box, flags, angle := f.subset(e.glyph), f.bbox, 32, 0
	if e.face.slant {
		file, box, flags, angle = f.slantedSubset(e.glyph), slantBox(f.bbox), flags|64, -12
	}
	packed := deflate(file)
	// A CFF face is a CIDFontType0 whose CIDs its charset maps to glyphs
	// (pdf_cff.go); a TrueType one is a CIDFontType2 mapped by identity.
	fontFile, cidType, toGID := "/FontFile2", "/CIDFontType2", " /CIDToGIDMap /Identity"
	length := fmt.Sprintf("/Length1 %d", len(file))
	if f.cff != nil {
		fontFile, cidType, toGID, length = "/FontFile3", "/CIDFontType0", "", "/Subtype /CIDFontType0C"
	}
	fileObj := add(fmt.Sprintf("<< /Length %d %s /Filter /FlateDecode >>\nstream\n%s\nendstream",
		len(packed), length, packed))
	scale := func(v int) int { return v * 1000 / f.unitsPerEm }
	stemV := 80
	if f.mono {
		flags |= 1
	}
	if f.bold {
		stemV = 140
	}
	desc := add(fmt.Sprintf("<< /Type /FontDescriptor /FontName /%s /Flags %d /FontBBox [%d %d %d %d] /ItalicAngle %d /Ascent %d /Descent %d /CapHeight %d /StemV %d %s %d 0 R >>",
		name, flags, scale(box[0]), scale(box[1]), scale(box[2]), scale(box[3]), angle,
		scale(f.ascent), scale(f.descent), scale(f.capHeight), stemV, fontFile, fileObj))
	var w strings.Builder
	for _, g := range gids {
		fmt.Fprintf(&w, "%d [%d] ", g, scale(f.advance(uint16(g))))
	}
	cid := add(fmt.Sprintf("<< /Type /Font /Subtype %s /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor %d 0 R /DW 1000 /W [%s]%s >>",
		cidType, name, desc, strings.TrimSpace(w.String()), toGID))
	cmap := toUnicodeCMap(gids, e.glyph)
	toUni := add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap))
	return fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>",
		name, cid, toUni)
}

// subsetTag is the six capital letters a subset font's name starts with,
// from the glyphs it holds, so two different subsets of one face never
// share a name.
func subsetTag(f pdfFace, gids []int) string {
	h := sha256.New()
	_, _ = fmt.Fprint(h, f.tt.name, f.variant, gids)
	if f.slant {
		_, _ = fmt.Fprint(h, "slanted")
	}
	sum := h.Sum(nil)
	tag := make([]byte, 6)
	for i := range tag {
		tag[i] = 'A' + sum[i]%26
	}
	return string(tag)
}

func deflate(b []byte) string {
	var buf bytes.Buffer
	w, _ := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.String()
}

// toUnicodeCMap maps each glyph back to its character, so text copied out
// of the PDF, or searched in it, is the report's.
func toUnicodeCMap(gids []int, glyph map[uint16]string) string {
	var sb strings.Builder
	sb.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	for start := 0; start < len(gids); start += 100 {
		chunk := gids[start:min(start+100, len(gids))]
		fmt.Fprintf(&sb, "%d beginbfchar\n", len(chunk))
		for _, g := range chunk {
			fmt.Fprintf(&sb, "<%04X> <", g)
			for _, u := range utf16.Encode([]rune(glyph[uint16(g)])) {
				fmt.Fprintf(&sb, "%04X", u)
			}
			sb.WriteString(">\n")
		}
		sb.WriteString("endbfchar\n")
	}
	sb.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend")
	return sb.String()
}
