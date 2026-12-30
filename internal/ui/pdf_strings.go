package ui

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/unicode/bidi"
)

// Keeping a right-to-left line whole in MuPDF's copied text. The line's
// strings are drawn in logical order (drawBidi), so where its direction
// changes the next one starts back to the left. MuPDF starts a new line at
// a step of more than 0.8 em between two characters it takes for left to
// right, and it takes every number, bracket, bullet and space for one; it
// never does where the direction changes between them. So at such a step
// one character is given to MuPDF with the other direction: /ActualText
// holds it, and MuPDF puts that on the first glyph it covers, a blank one
// (ttFont.mark) that stands for a left-to-right or right-to-left mark,
// with that glyph's direction, and leaves out the real one drawn next.
// pdf.js ignores /ActualText and skips a glyph that stands for such a mark,
// so its text is the same, and neither copies out a character more.
//
// The character is one alone between two of the other direction: MuPDF
// reverses neighbouring right-to-left ones. Where none can be (the ":" of
// "3 5:" with a word right after it) the step stays, and MuPDF's new line.

// pdfString is a string of a reordered line, placed at x.
type pdfString struct {
	x    float64
	seg  pdfSeg
	refs []pdfGlyphRef
	// space is set for a space drawn alone (edgeSpace).
	space bool

	first, last bool // its first or last glyph is given the other direction
	// carry, for a string whose last glyph copies out with a space after
	// it, or a space alone, is where the next string starts when the space
	// must lead MuPDF there.
	carry *float64
	rtl   bool // the direction the carried space is given
}

// isRTL reports whether MuPDF takes the string's first glyph for right to
// left. Its last is taken for the same: the strings are cut so.
func (s *pdfString) isRTL() bool {
	g := s.refs[0]
	if g.tt == nil {
		return false // a standard font has no such letter, and draws "?"
	}
	switch bidiClass([]rune(g.copyText())[0]) {
	case bidi.R, bidi.AL, bidi.AN:
		return true
	}
	return false
}

func (s *pdfString) end() float64 { return s.x + pdfRefsWidth(s.refs, s.seg.size) }

// carries reports whether the string's last glyph copies out with a space
// after it (withSpaceAfter).
func (s *pdfString) carries() bool {
	g := s.refs[len(s.refs)-1]
	return !s.space && g.tt != nil && strings.HasSuffix(g.tail, " ")
}

// breaksMuPDF reports whether MuPDF, at pen after a left-to-right glyph,
// starts a new line, or adds a space, for one at x. Its own limits are 0.8
// em back and 0.15 forward.
func breaksMuPDF(pen, x, size float64) bool {
	step := (x - pen) / size
	return step < -0.7 || step > 0.1
}

// joinStrings marks, in a line's strings in drawing order, the characters
// that are given to MuPDF with the other direction.
func joinStrings(line []pdfString) {
	at := func(i int) *pdfString {
		if i < len(line) {
			return &line[i]
		}
		return nil
	}
	rtl := false // the direction of the last character MuPDF has
	for i := range line {
		rtl = line[i].join(at(i+1), at(i+2), rtl)
	}
}

// join marks the character that keeps next, the string drawn after s, on
// the line of s, and gives the direction MuPDF is left in after s. after is
// the string following next, before the direction MuPDF is in before s.
func (s *pdfString) join(next, after *pdfString, before bool) bool {
	if s.space {
		if next.ltr() {
			s.leadTo(next, !before)
		}
		return s.rtl
	}
	rtl := s.isRTL() || s.first && len(s.refs) == 1
	breaks := next.ltr() && breaksMuPDF(s.end(), next.x, next.seg.size)
	switch {
	case s.carries():
		if breaks {
			s.leadTo(next, !rtl)
		}
		return s.rtl
	case rtl || !breaks:
	case next.canTurnFirst(after):
		next.first = true
	case s.canTurnLast(before):
		s.last = true
		return true
	}
	return rtl
}

// canTurnFirst reports whether the character after s's first glyph is left
// to right, so that one can be given the other direction. after is the
// string following s.
func (s *pdfString) canTurnFirst(after *pdfString) bool {
	return len(s.refs) > 1 || s.carries() || after == nil || after.space || after.ltr()
}

// ltr reports whether s is a string, not a space, that MuPDF takes for left
// to right.
func (s *pdfString) ltr() bool { return s != nil && !s.space && !s.isRTL() }

// leadTo gives s's space to MuPDF where next starts, in the direction rtl.
func (s *pdfString) leadTo(next *pdfString, rtl bool) { s.carry, s.rtl = &next.x, rtl }

// canTurnLast reports whether the character before s's last glyph is left
// to right, so that one can be given the other direction. before is the
// direction of the character before s.
func (s *pdfString) canTurnLast(before bool) bool {
	switch len(s.refs) {
	case 1:
		return !before
	case 2:
		return !s.first
	}
	return true
}

// drawStrings draws a line's strings, in drawing order.
func (p *pdfPage) drawStrings(y float64, line []pdfString) {
	joinStrings(line)
	for i := range line {
		p.drawString(y, &line[i])
	}
}

func (p *pdfPage) drawString(y float64, s *pdfString) {
	if s.space {
		p.edgeSpace(y, s)
		return
	}
	x, refs := s.x, s.refs
	if s.first && (len(refs) > 1 || s.carry == nil) {
		p.turned(x, y, s.seg, refs[0])
		x += pdfRefsWidth(refs[:1], s.seg.size)
		refs = refs[1:]
	}
	var last []pdfGlyphRef
	if s.last || s.carry != nil {
		refs, last = refs[:len(refs)-1], refs[len(refs)-1:]
	}
	if len(refs) > 0 {
		x = p.glyphs(x, y, s.seg.font, s.seg.size, s.seg.ink, refs)
	}
	switch {
	case last == nil:
	case s.carry != nil:
		p.carriedSpace(x, y, s, last[0])
	default:
		p.turned(x, y, s.seg, last[0])
	}
}

// turned draws g at (x, y), its first character given to MuPDF as right to
// left.
func (p *pdfPage) turned(x, y float64, s pdfSeg, g pdfGlyphRef) {
	p.actualText(drawnText(g), func() {
		p.markGlyph(x, y, s, true, g.width())
		p.glyphs(x, y, s.font, s.size, s.ink, []pdfGlyphRef{g})
	})
}

// carriedSpace draws g, the last glyph of s, which copies out with a space
// after it, that space given to MuPDF apart, where the next string starts.
func (p *pdfPage) carriedSpace(x, y float64, s *pdfString, g pdfGlyphRef) {
	p.actualText(drawnText(g), func() {
		p.markGlyph(x, y, s.seg, !s.rtl, g.width())
		p.markGlyph(*s.carry, y, s.seg, s.rtl, 0)
		p.glyphs(x, y, s.seg.font, s.seg.size, s.seg.ink, []pdfGlyphRef{g})
	})
}

// drawnText is the text g copies out as: "?" for a character no font has.
func drawnText(g pdfGlyphRef) string {
	if !g.ok {
		return "?"
	}
	return g.copyText()
}

// actualText draws what draw does as a span that copies out as text.
func (p *pdfPage) actualText(text string, draw func()) {
	var hex strings.Builder
	for _, u := range utf16.Encode([]rune(text)) {
		fmt.Fprintf(&hex, "%04X", u)
	}
	fmt.Fprintf(&p.ops, "/Span <</ActualText <FEFF%s>>> BDC\n", hex.String())
	draw()
	p.ops.WriteString("EMC\n")
}

// markGlyph draws a blank glyph, width wide in 1/1000 em, that stands for
// a right-to-left or left-to-right mark.
func (p *pdfPage) markGlyph(x, y float64, s pdfSeg, rtl bool, width int) {
	face, _ := fallbackGlyph(' ', s.font)
	r := lrmMark
	if rtl {
		r = rtlMark
	}
	gid, ok := face.composeAlone(nil, width*face.unitsPerEm/1000, string(r))
	if !ok {
		return
	}
	p.glyphs(x, y, s.font, s.size, s.ink, []pdfGlyphRef{{font: s.font, tt: face, gid: gid, r: r, ok: true}})
}
