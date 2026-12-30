package ui

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sync"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
)

// Glyphs the export composes from a face's own, numbered after them: an
// Indic syllable's (pdf_indic.go), a Hebrew or Arabic letter's with its
// marks (pdf_marks.go), a list number's copied as another character
// (rtlMarker). A TrueType face's is a composite glyph, a
// CFF face's a charstring drawing the outlines of its parts. They are the
// face's for the process, as its font resources are (ttVariants), so
// every page and document agrees on their numbers.

// glyphPart is a glyph of the face and where it is drawn, in font units.
type glyphPart struct {
	gid  uint16
	x, y int
}

// madeGlyph is a composed glyph. charstring is set for a CFF face.
type madeGlyph struct {
	parts      []glyphPart
	advance    int
	charstring []byte
}

type madeGlyphs struct {
	mu    sync.RWMutex
	byKey map[string]uint16
	list  []madeGlyph
}

// compose is the number of the glyph that draws parts and stands for text,
// made on first use; false when the face has no number left for it. Two
// texts drawn alike are two glyphs, since /ToUnicode gives each one text,
// and so are two widths.
// f.shapeMu is held.
func (f *ttFont) compose(parts []glyphPart, advance int, text string) (uint16, bool) {
	key := fmt.Sprint(parts, advance, text)
	m := &f.made
	m.mu.Lock()
	defer m.mu.Unlock()
	if gid, ok := m.byKey[key]; ok {
		return gid, true
	}
	n := len(f.advances) + len(m.list)
	if n >= 0xFFFF {
		return 0, false
	}
	g := madeGlyph{parts: parts, advance: min(max(advance, 0), 0xFFFF)}
	if f.cff != nil {
		g.charstring, _ = outlineCharstring(f.shaper.face, parts, 0)
	}
	if m.byKey == nil {
		m.byKey = map[string]uint16{}
	}
	m.byKey[key] = uint16(n)
	m.list = append(m.list, g)
	return uint16(n), true
}

// blank is the number of a glyph that draws nothing, has no advance and
// stands for text.
func (f *ttFont) blank(text string) (uint16, bool) {
	return f.composeAlone(nil, 0, text)
}

// alias is the number of a glyph that draws gid, one of the face's own, as
// wide, and stands for text.
func (f *ttFont) alias(gid uint16, text string) (uint16, bool) {
	return f.composeAlone([]glyphPart{{gid: gid}}, int(f.advances[gid]), text)
}

// composeAlone is compose outside the shaping of a syllable. A CFF face's
// charstring is made through its shaper.
func (f *ttFont) composeAlone(parts []glyphPart, advance int, text string) (uint16, bool) {
	f.shapeMu.Lock()
	defer f.shapeMu.Unlock()
	if f.cff != nil && !f.loadShaper() {
		return 0, false
	}
	return f.compose(parts, advance, text)
}

// advance is a glyph's advance width in font units, a composed one's
// included.
func (f *ttFont) advance(gid uint16) int {
	if int(gid) < len(f.advances) {
		return int(f.advances[gid])
	}
	f.made.mu.RLock()
	defer f.made.mu.RUnlock()
	return f.made.list[int(gid)-len(f.advances)].advance
}

// madeUpTo are the composed glyphs up to the highest in used, whose
// position is its number less the face's glyph count.
func (f *ttFont) madeUpTo(used map[uint16]string) []madeGlyph {
	n := 0
	for g := range used {
		n = max(n, int(g)+1-len(f.advances))
	}
	f.made.mu.RLock()
	defer f.made.mu.RUnlock()
	return slices.Clone(f.made.list[:n])
}

// Composite glyph flags: the offsets are words, they are offsets, and
// another component follows.
const (
	compWords = 0x0001
	compXY    = 0x0002
	compMore  = 0x0020
)

// composite is the TrueType glyph that draws parts, and its left side
// bearing, which must be its xMin: a rasterizer shifts a glyph by the
// difference. Parts with no outline are left out; none leaves it empty.
func (f *ttFont) composite(parts []glyphPart) (glyph []byte, lsb int) {
	box := [4]int{0x7FFF, 0x7FFF, -0x8000, -0x8000}
	last := 0 // where the last component's flags are
	for _, p := range parts {
		start, end := f.glyphRange(int(p.gid))
		if end-start < 10 {
			continue
		}
		b := f.tables["glyf"][start:end]
		box[0], box[1] = min(box[0], bes16(b, 2)+p.x), min(box[1], bes16(b, 4)+p.y)
		box[2], box[3] = max(box[2], bes16(b, 6)+p.x), max(box[3], bes16(b, 8)+p.y)
		last = len(glyph)
		for _, v := range []int{compWords | compXY | compMore, int(p.gid), p.x, p.y} {
			glyph = binary.BigEndian.AppendUint16(glyph, uint16(v))
		}
	}
	if len(glyph) == 0 {
		return nil, 0
	}
	binary.BigEndian.PutUint16(glyph[last:], compWords|compXY)
	head := []byte{0xFF, 0xFF} // -1 contours: a composite
	for _, v := range box {
		head = binary.BigEndian.AppendUint16(head, uint16(v))
	}
	return append(head, glyph...), box[0]
}

// lsbOffset is where hmtx has glyph g's left side bearing, in a font with
// that many full metrics.
func lsbOffset(g, metrics int) int {
	if g < metrics {
		return 4*g + 2
	}
	return 4*metrics + 2*(g-metrics)
}

// madeMetrics are the hhea, hmtx and maxp tables of the face with made
// after its own glyphs, lsbs their left side bearings.
func (f *ttFont) madeMetrics(made []madeGlyph, lsbs []int) (hhea, hmtx, maxp []byte) {
	n, own := len(f.advances)+len(made), f.tables["hmtx"]
	metrics := be16(f.tables["hhea"], 34)
	for g, advance := range f.advances {
		lsb := 0
		if at := lsbOffset(g, metrics); at+2 <= len(own) {
			lsb = be16(own, at)
		}
		hmtx = binary.BigEndian.AppendUint16(hmtx, advance)
		hmtx = binary.BigEndian.AppendUint16(hmtx, uint16(lsb))
	}
	most := 0
	for i, m := range made {
		most = max(most, len(m.parts))
		hmtx = binary.BigEndian.AppendUint16(hmtx, uint16(m.advance))
		hmtx = binary.BigEndian.AppendUint16(hmtx, uint16(lsbs[i]))
	}
	hhea, maxp = slices.Clone(f.tables["hhea"]), slices.Clone(f.tables["maxp"])
	binary.BigEndian.PutUint16(hhea[34:], uint16(n))
	binary.BigEndian.PutUint16(maxp[4:], uint16(n))
	if len(maxp) < 32 {
		return hhea, hmtx, maxp
	}
	raise := func(off, v int) {
		binary.BigEndian.PutUint16(maxp[off:], uint16(min(max(be16(maxp, off), v), 0xFFFF)))
	}
	// The limits a rasterizer may size its buffers by: a composite has at
	// most its parts times the largest glyph's points (then contours).
	raise(10, most*max(be16(maxp, 6), be16(maxp, 10)))
	raise(12, most*max(be16(maxp, 8), be16(maxp, 12)))
	raise(28, most)
	raise(30, be16(maxp, 30)+1)
	return hhea, hmtx, maxp
}

// withMade is a CFF face's font with made after its own glyphs, each in
// the Font DICT of its first part, a blank one in the first.
func (c *cffFont) withMade(made []madeGlyph) *cffFont {
	if len(made) == 0 {
		return c
	}
	out := *c
	out.glyphs = slices.Clone(c.glyphs)
	if c.fdSelect != nil {
		out.fdSelect = slices.Clone(c.fdSelect)
	}
	for _, m := range made {
		out.glyphs = append(out.glyphs, m.charstring)
		if c.fdSelect != nil {
			fd := 0 // a blank glyph (pdf_marks.go) has no part to take it from
			if len(m.parts) > 0 {
				fd = c.fd(int(m.parts[0].gid))
			}
			out.fdSelect = append(out.fdSelect, byte(fd))
		}
	}
	return &out
}

// Type 2 charstring operators.
const (
	csRlineto   = 5
	csRrcurveto = 8
	csEndchar   = 14
	csRmoveto   = 21
)

// outlineCharstring is a charstring that draws the outlines of parts,
// sheared by slant, and whether each could be read. It has no hints or
// subroutine calls: a CFF font has no composite glyphs, and the charstrings
// of parts cannot be joined as they are, since each counts its own stems.
func outlineCharstring(face *font.Face, parts []glyphPart, slant float64) (out []byte, ok bool) {
	ok = true
	x, y := 0, 0
	draw := func(op byte, pts []opentype.SegmentPoint, p glyphPart) {
		for _, pt := range pts {
			nx, ny := slantPoint(float64(pt.X)+float64(p.x), float64(pt.Y)+float64(p.y), slant)
			for _, v := range []int{nx - x, ny - y} {
				out = binary.BigEndian.AppendUint16(append(out, 28), uint16(v)) // 28: a 16-bit number
			}
			x, y = nx, ny
		}
		out = append(out, op)
	}
	for _, p := range parts {
		segs, has := glyphOutline(face, int(p.gid))
		ok = ok && has
		for _, s := range segs {
			switch s.Op {
			case opentype.SegmentOpMoveTo:
				draw(csRmoveto, s.Args[:1], p)
			case opentype.SegmentOpLineTo:
				draw(csRlineto, s.Args[:1], p)
			case opentype.SegmentOpCubeTo:
				draw(csRrcurveto, s.Args[:3], p)
			}
		}
	}
	return append(out, csEndchar), ok
}
