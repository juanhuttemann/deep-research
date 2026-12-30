package ui

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
)

// The oblique of a fallback face, which has no italic of its own, is a
// second subset of it with its outlines sheared, under a text matrix that
// stays upright. A sheared matrix draws the same, but pdf.js takes any
// matrix with a third entry for turned text: it measured the string's
// baseline along the shear, and copied a line break before each italic
// word. Glyph numbers and widths are the face's.

// pdfSlant is the shear: Helvetica-Oblique's 12 degrees.
const pdfSlant = 0.2126

// slantBox is a bounding box that holds whatever box did, sheared.
func slantBox(box [4]int) [4]int {
	box[0] += int(math.Floor(pdfSlant * float64(box[1])))
	box[2] += int(math.Ceil(pdfSlant * float64(box[3])))
	return box
}

// slantedSubset is subset with its outlines sheared. A glyph whose outline
// cannot be read stays as the font has it: upright rather than lost.
func (f *ttFont) slantedSubset(used map[uint16]string) []byte {
	if f.cff != nil {
		return f.slantedCFF(used)
	}
	tables := f.ttTables(used)
	tables["cmap"] = f.tables["cmap"] // the reader wants one
	face := outlineFace(tables)
	delete(tables, "cmap")
	if face != nil {
		slantTables(tables, face, used)
	}
	return writeSfnt(tables)
}

// outlineFace reads tables for their glyph outlines, nil when it cannot. A
// font file is outside input: one that makes the reader panic has none.
func outlineFace(tables map[string][]byte) (face *font.Face) {
	defer func() {
		if recover() != nil {
			face = nil
		}
	}()
	face, err := font.ParseTTF(bytes.NewReader(writeSfnt(tables)))
	if err != nil {
		return nil
	}
	return face
}

// glyphOutline is the outline of glyph gid of face, false when it cannot
// be read.
func glyphOutline(face *font.Face, gid int) (segs []opentype.Segment, ok bool) {
	defer func() {
		if recover() != nil {
			segs, ok = nil, false
		}
	}()
	outline, ok := face.GlyphDataOutline(font.GID(gid))
	return outline.Segments, ok
}

// slantedCFF is the CFF subset with each glyph's charstring drawn anew.
func (f *ttFont) slantedCFF(used map[uint16]string) []byte {
	made := f.madeUpTo(used)
	c := *f.cff.withMade(made)
	face := outlineFace(map[string][]byte{"head": f.tables["head"], "hhea": f.tables["hhea"], "maxp": f.tables["maxp"],
		"hmtx": f.tables["hmtx"], "cmap": f.tables["cmap"], "CFF ": f.tables["CFF "]})
	if face == nil {
		return c.subset(used)
	}
	c.glyphs = slices.Clone(c.glyphs)
	for g := range used {
		parts := []glyphPart{{gid: g}}
		if i := int(g) - len(f.advances); i >= 0 {
			parts = made[i].parts
		}
		if cs, ok := outlineCharstring(face, parts, pdfSlant); ok {
			c.glyphs[g] = cs
		}
	}
	return c.subset(used)
}

// slantTables shears the used glyphs of a TrueType subset, whose outlines
// face reads. Each becomes a simple glyph: a composite's parts may be used
// upright elsewhere in it. The hinting goes, being for the upright shapes.
func slantTables(tables map[string][]byte, face *font.Face, used map[uint16]string) {
	old := &ttFont{tables: tables}
	hmtx, maxp, head := slices.Clone(tables["hmtx"]), slices.Clone(tables["maxp"]), slices.Clone(tables["head"])
	metrics, n := be16(tables["hhea"], 34), be16(maxp, 4)
	loca := make([]byte, 4*(n+1))
	var glyf []byte
	for g := range n {
		binary.BigEndian.PutUint32(loca[4*g:], uint32(len(glyf)))
		start, end := old.glyphRange(g)
		glyph := tables["glyf"][start:end]
		if _, ok := used[uint16(g)]; ok && len(glyph) > 0 {
			if segs, ok := glyphOutline(face, g); ok && len(segs) > 0 {
				s := slantContours(segs)
				glyph = s.glyph()
				s.raiseLimits(maxp)
				// A rasterizer shifts a glyph by its xMin less its left
				// side bearing.
				if at := lsbOffset(g, metrics); at+2 <= len(hmtx) {
					copy(hmtx[at:], glyph[2:4])
				}
			}
		}
		glyf = append(glyf, glyph...)
		for len(glyf)%4 != 0 {
			glyf = append(glyf, 0)
		}
	}
	binary.BigEndian.PutUint32(loca[4*n:], uint32(len(glyf)))
	box := slantBox([4]int{bes16(head, 36), bes16(head, 38), bes16(head, 40), bes16(head, 42)})
	for i, v := range box {
		binary.BigEndian.PutUint16(head[36+2*i:], uint16(v))
	}
	tables["loca"], tables["glyf"], tables["hmtx"], tables["maxp"], tables["head"] = loca, glyf, hmtx, maxp, head
	for _, tag := range []string{"cvt ", "fpgm", "prep"} {
		delete(tables, tag)
	}
}

// ttPoint is a point of a TrueType contour, on the curve or a control.
type ttPoint struct {
	x, y int
	on   bool
}

type ttContours [][]ttPoint

// slantContours are the contours segs draw, sheared.
func slantContours(segs []opentype.Segment) ttContours {
	var out ttContours
	for _, s := range segs {
		if s.Op == opentype.SegmentOpMoveTo {
			out = append(out, nil)
		}
		args := s.ArgsSlice()
		for i, p := range args {
			x, y := slantPoint(float64(p.X), float64(p.Y), pdfSlant)
			last := &out[len(out)-1]
			*last = append(*last, ttPoint{x, y, i == len(args)-1})
		}
	}
	for i, c := range out { // a contour closes itself
		if n := len(c); n > 1 && c[n-1] == c[0] {
			out[i] = c[:n-1]
		}
	}
	return out
}

// slantPoint is (x, y) sheared by slant, in whole font units.
func slantPoint(x, y, slant float64) (int, int) {
	return int(math.Round(x + slant*y)), int(math.Round(y))
}

// glyph is the contours as a simple glyph, with no instructions and each
// coordinate in two bytes: the subset is compressed.
func (cs ttContours) glyph() []byte {
	box := [4]int{0x7FFF, 0x7FFF, -0x8000, -0x8000}
	var ends, flags, xs, ys []byte
	x, y, n := 0, 0, 0
	for _, c := range cs {
		for _, p := range c {
			box[0], box[1] = min(box[0], p.x), min(box[1], p.y)
			box[2], box[3] = max(box[2], p.x), max(box[3], p.y)
			flag := byte(0)
			if p.on {
				flag = 1
			}
			flags = append(flags, flag)
			xs = binary.BigEndian.AppendUint16(xs, uint16(p.x-x))
			ys = binary.BigEndian.AppendUint16(ys, uint16(p.y-y))
			x, y = p.x, p.y
		}
		n += len(c)
		ends = binary.BigEndian.AppendUint16(ends, uint16(n-1))
	}
	out := binary.BigEndian.AppendUint16(nil, uint16(len(cs)))
	for _, v := range box {
		out = binary.BigEndian.AppendUint16(out, uint16(v))
	}
	return slices.Concat(out, ends, []byte{0, 0}, flags, xs, ys)
}

// raiseLimits has maxp allow a simple glyph of these contours: flattened,
// it may have more points than any the font had.
func (cs ttContours) raiseLimits(maxp []byte) {
	if len(maxp) < 32 {
		return
	}
	points := 0
	for _, c := range cs {
		points += len(c)
	}
	for off, v := range map[int]int{6: points, 8: len(cs)} {
		binary.BigEndian.PutUint16(maxp[off:], uint16(max(be16(maxp, off), v)))
	}
}
