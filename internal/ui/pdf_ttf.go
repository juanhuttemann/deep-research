package ui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"unicode/utf16"
)

// An OpenType reader and subsetter for the PDF export, just enough to embed
// the glyphs a report draws: the table directory (of a .ttf or .otf, or of
// one font in a .ttc), the character map, the advance widths and the glyph
// outlines, TrueType (glyf) or CFF (pdf_cff.go). CFF2, the variable fonts'
// outlines, is refused, so a font that has only those is never
// half-embedded.

var errNoOutlines = errors.New("no TrueType (glyf) or CFF outlines: CFF2 (variable) fonts are not supported")

// ttFont is one parsed face. It is immutable once loaded, so documents
// written at once share it; its Arabic substitutions (gsub), Indic shaper
// (shapeIndic) and mark attachment (attachMarks) are read once, on
// first use, and the glyphs composed for Indic syllables and for letters
// with their marks (made) are only ever added to.
type ttFont struct {
	id         int    // resource name /T<id>: unique in the process
	name       string // PostScript name, for /BaseFont
	tables     map[string][]byte
	unitsPerEm int
	advances   []uint16 // per glyph, in font units
	cmap       map[rune]uint16
	bold, mono bool
	ascent     int // in font units
	descent    int
	capHeight  int
	bbox       [4]int
	cff        *cffFont // nil for TrueType outlines
	gsubOnce   sync.Once
	gsubArabic *arabicGSUB
	variants   ttVariants
	shapeMu    sync.Mutex // guards shaper, shapeErr and marks
	shaper     *indicShaper
	shapeErr   error
	marks      *markLookups // its Arabic GPOS mark attachment, read on first use
	made       madeGlyphs
}

// ttVariants are a face's font resources in a PDF: /ToUnicode maps a
// glyph to one text, so a glyph drawn standing for two texts (a lam-alef
// ligature copying as "لا", and as lam alone before the vowel it was joined
// across) is drawn from a second resource of the same face for the second.
// The resources keep the glyph numbers, so widths and outlines are the
// face's; a report that never needs one has only the first.
type ttVariants struct {
	mu     sync.Mutex
	claims []map[uint16]string // per resource, the text each glyph stands for
}

// variant is the first of the face's resources that draws each of glyphs
// copying out as the text it maps to. Resources are the face's for the
// process, so every page of a document, written at once or not, agrees on
// them.
func (f *ttFont) variant(glyphs map[uint16]string) int {
	v := &f.variants
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, claims := range v.claims {
		if fits(claims, glyphs) {
			maps.Copy(claims, glyphs)
			return i
		}
	}
	v.claims = append(v.claims, maps.Clone(glyphs))
	return len(v.claims) - 1
}

// fits reports whether no glyph is claimed for another text.
func fits(claims, glyphs map[uint16]string) bool {
	for g, text := range glyphs {
		if t, ok := claims[g]; ok && t != text {
			return false
		}
	}
	return true
}

func be16(b []byte, off int) int { return int(binary.BigEndian.Uint16(b[off:])) }

func bes16(b []byte, off int) int { return int(int16(binary.BigEndian.Uint16(b[off:]))) }

func be32(b []byte, off int) uint32 { return binary.BigEndian.Uint32(b[off:]) }

// sfntOffsets are the offsets of the fonts in a file: one for a .ttf or
// .otf, one per font for a .ttc collection.
func sfntOffsets(r io.ReaderAt) ([]int64, error) {
	head := make([]byte, 12)
	if _, err := r.ReadAt(head, 0); err != nil {
		return nil, err
	}
	if string(head[:4]) != "ttcf" {
		return []int64{0}, nil
	}
	n := int(be32(head, 8))
	if n <= 0 || n > 256 {
		return nil, fmt.Errorf("font collection with %d fonts", n)
	}
	offs := make([]byte, 4*n)
	if _, err := r.ReadAt(offs, 12); err != nil {
		return nil, err
	}
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(be32(offs, 4*i))
	}
	return out, nil
}

type sfntRecord struct{ off, length int64 }

// sfntDir reads the table directory of the font at base.
func sfntDir(r io.ReaderAt, base int64) (map[string]sfntRecord, error) {
	head := make([]byte, 12)
	if _, err := r.ReadAt(head, base); err != nil {
		return nil, err
	}
	switch string(head[:4]) {
	case "\x00\x01\x00\x00", "true", "OTTO":
	default:
		return nil, errors.New("not a TrueType or OpenType font")
	}
	n := be16(head, 4)
	recs := make([]byte, 16*n)
	if _, err := r.ReadAt(recs, base+12); err != nil {
		return nil, err
	}
	dir := make(map[string]sfntRecord, n)
	for i := 0; i < n; i++ {
		rec := recs[16*i:]
		dir[string(rec[:4])] = sfntRecord{int64(be32(rec, 8)), int64(be32(rec, 12))}
	}
	_, glyf := dir["glyf"]
	_, cff := dir["CFF "]
	if !glyf && !cff {
		return nil, errNoOutlines
	}
	return dir, nil
}

func readTable(r io.ReaderAt, rec sfntRecord) ([]byte, error) {
	if rec.length > 64<<20 {
		return nil, errors.New("font table too large")
	}
	b := make([]byte, rec.length)
	_, err := r.ReadAt(b, rec.off)
	return b, err
}

// fontCoverage reads only the character map and PostScript name of the
// font at base: what a scan of the system's fonts needs to know about each
// (what it has, which region a CJK face draws for), without loading the
// outlines of fonts it will not use.
func fontCoverage(r io.ReaderAt, base int64) (map[rune]uint16, string, error) {
	dir, err := sfntDir(r, base)
	if err != nil {
		return nil, "", err
	}
	rec, ok := dir["cmap"]
	if !ok {
		return nil, "", errors.New("no cmap table")
	}
	b, err := readTable(r, rec)
	if err != nil {
		return nil, "", err
	}
	cmap, err := parseCmap(b)
	if err != nil {
		return nil, "", err
	}
	var name []byte
	if rec, ok := dir["name"]; ok && rec.length < 1<<20 {
		name, _ = readTable(r, rec) // a face with no readable name has no region
	}
	return cmap, psName(name), nil
}

// ttRequired are the tables a TrueType face cannot be embedded without;
// the hinting tables (cvt, fpgm, prep) go into the subset when the font
// has them. cffRequired are a CFF face's.
var (
	ttRequired  = []string{"head", "hhea", "maxp", "hmtx", "loca", "glyf", "cmap"}
	cffRequired = []string{"head", "hhea", "maxp", "hmtx", "CFF ", "cmap"}
)

// parseFont loads the face at base in r. A font with both outlines is
// read as TrueType.
func parseFont(r io.ReaderAt, base int64) (*ttFont, error) {
	dir, err := sfntDir(r, base)
	if err != nil {
		return nil, err
	}
	required, optional := ttRequired, []string{"cvt ", "fpgm", "prep"}
	if _, glyf := dir["glyf"]; !glyf {
		required, optional = cffRequired, nil
	}
	f := &ttFont{tables: map[string][]byte{}}
	for _, tag := range slices.Concat(required, optional, []string{"OS/2", "name", "post", "GSUB", "GPOS", "GDEF", "morx", "kerx", "ankr"}) {
		rec, ok := dir[tag]
		if !ok {
			if slices.Contains(required, tag) {
				return nil, fmt.Errorf("no %s table", tag)
			}
			continue
		}
		if f.tables[tag], err = readTable(r, rec); err != nil {
			return nil, err
		}
	}
	if err := f.parseMetrics(); err != nil {
		return nil, err
	}
	if f.cmap, err = parseCmap(f.tables["cmap"]); err != nil {
		return nil, err
	}
	if cff, ok := f.tables["CFF "]; ok {
		if f.cff, err = parseCFF(cff, len(f.advances)); err != nil {
			return nil, err
		}
	}
	f.name = psName(f.tables["name"])
	return f, nil
}

var errShortTable = errors.New("truncated font table")

// parseMetrics reads the units, bounding box, vertical metrics and every
// glyph's advance width.
func (f *ttFont) parseMetrics() error {
	head, hhea, maxp, hmtx := f.tables["head"], f.tables["hhea"], f.tables["maxp"], f.tables["hmtx"]
	if len(head) < 54 || len(hhea) < 36 || len(maxp) < 6 {
		return errShortTable
	}
	f.unitsPerEm = be16(head, 18)
	if f.unitsPerEm < 16 {
		return errors.New("bad unitsPerEm")
	}
	f.bbox = [4]int{bes16(head, 36), bes16(head, 38), bes16(head, 40), bes16(head, 42)}
	f.bold = be16(head, 44)&1 != 0
	f.ascent, f.descent = bes16(hhea, 4), bes16(hhea, 6)
	f.capHeight = f.ascent
	if os2 := f.tables["OS/2"]; len(os2) >= 90 && be16(os2, 0) >= 2 {
		f.capHeight = bes16(os2, 88)
	}
	if post := f.tables["post"]; len(post) >= 16 {
		f.mono = be32(post, 12) != 0
	}
	n, metrics := be16(maxp, 4), be16(hhea, 34)
	if metrics == 0 || metrics > n || len(hmtx) < 4*metrics {
		return errShortTable
	}
	f.advances = make([]uint16, n)
	for g := range f.advances {
		f.advances[g] = uint16(be16(hmtx, 4*min(g, metrics-1)))
	}
	return nil
}

// glyphRange is glyph g's bytes in glyf, empty for a glyph with no outline.
func (f *ttFont) glyphRange(g int) (start, end int) {
	loca, long := f.tables["loca"], bes16(f.tables["head"], 50) == 1
	if long {
		if 4*g+8 > len(loca) {
			return 0, 0
		}
		start, end = int(be32(loca, 4*g)), int(be32(loca, 4*g+4))
	} else {
		if 2*g+4 > len(loca) {
			return 0, 0
		}
		start, end = 2*be16(loca, 2*g), 2*be16(loca, 2*g+2)
	}
	if end < start || end > len(f.tables["glyf"]) {
		return 0, 0
	}
	return start, end
}

// components are the glyphs a composite glyph is built from.
func (f *ttFont) components(g int) []int {
	start, end := f.glyphRange(g)
	glyph := f.tables["glyf"][start:end]
	if len(glyph) < 10 || bes16(glyph, 0) >= 0 {
		return nil
	}
	const (
		argWords  = 0x0001
		scale     = 0x0008
		more      = 0x0020
		xyScale   = 0x0040
		twoByTwo  = 0x0080
		headerLen = 4
	)
	var out []int
	for off := 10; off+headerLen <= len(glyph); {
		flags := be16(glyph, off)
		out = append(out, be16(glyph, off+2))
		off += headerLen + 2
		if flags&argWords != 0 {
			off += 2
		}
		switch {
		case flags&scale != 0:
			off += 2
		case flags&xyScale != 0:
			off += 4
		case flags&twoByTwo != 0:
			off += 8
		}
		if flags&more == 0 {
			break
		}
	}
	return out
}

// subset is the font file the PDF embeds for the glyphs used: a CFF
// subset (pdf_cff.go) for a CFF face, a TrueType one otherwise.
func (f *ttFont) subset(used map[uint16]string) []byte {
	if f.cff != nil {
		return f.cff.withMade(f.madeUpTo(used)).subset(used)
	}
	return writeSfnt(f.ttTables(used))
}

// ttTables are the font's tables with every glyph but used (and what composites among
// them are built from, and .notdef) left without an outline. Glyph numbers
// are kept, so the PDF's CIDs are the font's glyph IDs (/CIDToGIDMap
// /Identity), and the content streams never depend on the subset; composed
// glyphs (pdf_made.go) follow the font's own; the
// empty glyphs cost a loca entry each, which compresses to nearly nothing.
func (f *ttFont) ttTables(used map[uint16]string) map[string][]byte {
	keep := map[int]bool{}
	stack := []int{0}
	made := f.madeUpTo(used)
	for g := range used {
		if i := int(g) - len(f.advances); i >= 0 {
			for _, p := range made[i].parts {
				stack = append(stack, int(p.gid))
			}
			continue
		}
		stack = append(stack, int(g))
	}
	for len(stack) > 0 {
		g := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if keep[g] || g >= len(f.advances) {
			continue
		}
		keep[g] = true
		stack = append(stack, f.components(g)...)
	}
	var glyf bytes.Buffer
	pad := func() {
		for glyf.Len()%4 != 0 {
			glyf.WriteByte(0)
		}
	}
	loca := make([]byte, 4*(len(f.advances)+len(made)+1))
	for g := range f.advances {
		binary.BigEndian.PutUint32(loca[4*g:], uint32(glyf.Len()))
		if keep[g] {
			start, end := f.glyphRange(g)
			glyf.Write(f.tables["glyf"][start:end])
			pad()
		}
	}
	lsbs := make([]int, len(made))
	for i, m := range made {
		g := len(f.advances) + i
		binary.BigEndian.PutUint32(loca[4*g:], uint32(glyf.Len()))
		if _, ok := used[uint16(g)]; ok {
			var glyph []byte
			glyph, lsbs[i] = f.composite(m.parts)
			glyf.Write(glyph)
			pad()
		}
	}
	binary.BigEndian.PutUint32(loca[len(loca)-4:], uint32(glyf.Len()))
	head := slices.Clone(f.tables["head"])
	binary.BigEndian.PutUint32(head[8:], 0)  // checkSumAdjustment, set below
	binary.BigEndian.PutUint16(head[50:], 1) // long loca offsets
	tables := map[string][]byte{
		"head": head, "hhea": f.tables["hhea"], "maxp": f.tables["maxp"], "hmtx": f.tables["hmtx"],
		"loca": loca, "glyf": glyf.Bytes(),
	}
	if len(made) > 0 {
		tables["hhea"], tables["hmtx"], tables["maxp"] = f.madeMetrics(made, lsbs)
	}
	for _, tag := range []string{"cvt ", "fpgm", "prep"} {
		if t, ok := f.tables[tag]; ok {
			tables[tag] = t
		}
	}
	return tables
}

// writeSfnt assembles tables into a font file, checksums included.
func writeSfnt(tables map[string][]byte) []byte {
	tags := make([]string, 0, len(tables))
	for tag := range tables {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	n := len(tags)
	pow := 1
	for pow*2 <= n {
		pow *= 2
	}
	shift := 0
	for 1<<(shift+1) <= pow {
		shift++
	}
	var out bytes.Buffer
	hdr := make([]byte, 12+16*n)
	binary.BigEndian.PutUint32(hdr, 0x00010000)
	binary.BigEndian.PutUint16(hdr[4:], uint16(n))
	binary.BigEndian.PutUint16(hdr[6:], uint16(16*pow))
	binary.BigEndian.PutUint16(hdr[8:], uint16(shift))
	binary.BigEndian.PutUint16(hdr[10:], uint16(16*n-16*pow))
	off := len(hdr)
	headAt := 0
	for i, tag := range tags {
		t := tables[tag]
		rec := hdr[12+16*i:]
		copy(rec, tag)
		binary.BigEndian.PutUint32(rec[4:], sfntChecksum(t))
		binary.BigEndian.PutUint32(rec[8:], uint32(off))
		binary.BigEndian.PutUint32(rec[12:], uint32(len(t)))
		if tag == "head" {
			headAt = off
		}
		off += (len(t) + 3) &^ 3
	}
	out.Write(hdr)
	for _, tag := range tags {
		out.Write(tables[tag])
		for out.Len()%4 != 0 {
			out.WriteByte(0)
		}
	}
	b := out.Bytes()
	binary.BigEndian.PutUint32(b[headAt+8:], 0xB1B0AFBA-sfntChecksum(b))
	return b
}

func sfntChecksum(b []byte) uint32 {
	var sum uint32
	for i := 0; i < len(b); i += 4 {
		var w [4]byte
		copy(w[:], b[i:])
		sum += binary.BigEndian.Uint32(w[:])
	}
	return sum
}

// parseCmap reads the best Unicode subtable: a full-range format 12 when
// there is one, the BMP format 4 otherwise.
func parseCmap(b []byte) (map[rune]uint16, error) {
	if len(b) < 4 {
		return nil, errShortTable
	}
	best, bestRank := -1, 0
	for i := 0; i < be16(b, 2) && 4+8*i+8 <= len(b); i++ {
		platform, encoding, off := be16(b, 4+8*i), be16(b, 6+8*i), int(be32(b, 8+8*i))
		if off+2 > len(b) {
			continue
		}
		unicode := platform == 0 || platform == 3 && (encoding == 1 || encoding == 10)
		rank := 0
		switch format := be16(b, off); {
		case !unicode:
		case format == 12:
			rank = 2
		case format == 4:
			rank = 1
		}
		if rank > bestRank {
			best, bestRank = off, rank
		}
	}
	switch bestRank {
	case 2:
		return parseCmap12(b[best:])
	case 1:
		return parseCmap4(b[best:])
	}
	return nil, errors.New("no Unicode cmap subtable")
}

func parseCmap4(b []byte) (map[rune]uint16, error) {
	if len(b) < 14 {
		return nil, errShortTable
	}
	segs := be16(b, 6) / 2
	ends, starts, deltas, ranges := 14, 16+2*segs, 16+4*segs, 16+6*segs
	if ranges+2*segs > len(b) {
		return nil, errShortTable
	}
	m := map[rune]uint16{}
	for s := 0; s < segs; s++ {
		end, start := be16(b, ends+2*s), be16(b, starts+2*s)
		delta, ro := be16(b, deltas+2*s), be16(b, ranges+2*s)
		for c := start; c <= end && c != 0xffff; c++ {
			g := 0
			if ro == 0 {
				g = (c + delta) & 0xffff
			} else if at := ranges + 2*s + ro + 2*(c-start); at+2 <= len(b) {
				if g = be16(b, at); g != 0 {
					g = (g + delta) & 0xffff
				}
			}
			if g != 0 {
				m[rune(c)] = uint16(g)
			}
		}
	}
	return m, nil
}

func parseCmap12(b []byte) (map[rune]uint16, error) {
	if len(b) < 16 {
		return nil, errShortTable
	}
	n := int(be32(b, 12))
	if 16+12*n > len(b) {
		return nil, errShortTable
	}
	m := map[rune]uint16{}
	for i := 0; i < n; i++ {
		start, end, g := be32(b, 16+12*i), be32(b, 20+12*i), be32(b, 24+12*i)
		if end > 0x10ffff || end < start {
			continue
		}
		for c := start; c <= end; c++ {
			if gid := g + c - start; gid != 0 && gid < 0x10000 {
				m[rune(c)] = uint16(gid)
			}
		}
	}
	return m, nil
}

// psName is the font's PostScript name (name ID 6), kept to the characters
// a PDF name may hold unescaped.
func psName(b []byte) string {
	if len(b) < 6 {
		return "Font"
	}
	n, strs := be16(b, 2), be16(b, 4)
	for i := 0; i < n && 6+12*i+12 <= len(b); i++ {
		rec := b[6+12*i:]
		platform, id, length, off := be16(rec, 0), be16(rec, 6), be16(rec, 8), be16(rec, 10)
		if id != 6 || strs+off+length > len(b) {
			continue
		}
		raw := b[strs+off : strs+off+length]
		var s string
		if platform == 3 || platform == 0 {
			u := make([]uint16, len(raw)/2)
			for j := range u {
				u[j] = uint16(be16(raw, 2*j))
			}
			s = string(utf16.Decode(u))
		} else {
			s = string(raw)
		}
		if s = pdfNameSafe(s); s != "" {
			return s
		}
	}
	return "Font"
}

func pdfNameSafe(s string) string {
	var sb bytes.Buffer
	for _, r := range s {
		if r > 0x20 && r < 0x7f && !bytes.ContainsRune([]byte("()<>[]{}/%#"), r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
