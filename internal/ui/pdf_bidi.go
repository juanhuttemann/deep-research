package ui

import (
	"slices"

	"golang.org/x/text/unicode/bidi"
)

// Right-to-left text. A PDF draws glyphs where it is told, left to right,
// so a line holding Hebrew or Arabic is put in display order here: the
// Unicode Bidirectional Algorithm (golang.org/x/text/unicode/bidi) resolves
// each character's direction within the line, and the line's stretches are
// reversed level by level (UAX #9, rule L2), so right-to-left words read
// from the right while numbers and Latin inside them stay left to right.
// Words are wrapped in their logical order first, as pdfAtoms and
// wrapAtoms always did; only each finished line is reordered.
//
// Copying out: the glyphs of a string stand in display order, each mapped
// to its letter by /ToUnicode, and a reader (pdf.js, MuPDF) reverses the
// right-to-left text of one string when it extracts it, but gives strings
// in the order the content stream draws them. So each right-to-left
// stretch of a reordered line is drawn as one string (lineFaces, onFace:
// its spaces and punctuation come from the face that draws its letters),
// and the line's strings are drawn in logical order (drawBidi). Digits and
// Latin words stay strings of their own: in one string with right-to-left
// letters, pdf.js scrambled them. Marking each line with its logical text
// (/ActualText) was tried: pdf.js ignores it, and MuPDF dropped or
// reversed the text it covered.

// pdfSeg is a stretch of a line drawn in one style.
type pdfSeg struct {
	text string
	font pdfFont
	size float64
	ink  string
	url  string
}

// pdfPiece is a stretch of one segment at one embedding level, its glyphs
// in drawing order.
type pdfPiece struct {
	seg   int
	pos   int // its place in the line's logical order
	level int
	refs  []pdfGlyphRef
	width float64
}

// pdfNeedsBidi reports whether s must be reordered for display: it has a
// right-to-left letter, or it is set in a right-to-left paragraph, where
// even a Latin line's closing punctuation moves.
func pdfNeedsBidi(s string, rtl bool) bool {
	if rtl {
		return true
	}
	for _, r := range s {
		if c := bidiClass(r); c == bidi.R || c == bidi.AL {
			return true
		}
	}
	return false
}

func bidiClass(r rune) bidi.Class {
	p, _ := bidi.LookupRune(r)
	return p.Class()
}

// pdfFirstStrongRTL reports whether s's first letter with a direction is
// right to left: the paragraph direction UAX #9 gives it (rules P2, P3).
func pdfFirstStrongRTL(s string) bool {
	for _, r := range s {
		switch bidiClass(r) {
		case bidi.L:
			return false
		case bidi.R, bidi.AL:
			return true
		}
	}
	return false
}

// pdfBidiPieces cuts segs into pieces of one segment and one level each,
// shapes each piece in its logical order, and returns them in display
// order. rtl is the paragraph's direction.
func pdfBidiPieces(segs []pdfSeg, rtl bool) []pdfPiece {
	var runes []rune
	var segOf []int
	for i, s := range segs {
		for _, r := range s.text {
			runes = append(runes, r)
			segOf = append(segOf, i)
		}
	}
	levels := pdfBidiLevels(runes, rtl)
	var pieces []pdfPiece
	for start := 0; start < len(runes); {
		end := start + 1
		for end < len(runes) && segOf[end] == segOf[start] && levels[end] == levels[start] {
			end++
		}
		pc := pdfMakePiece(segs[segOf[start]], segOf[start], levels[start], runes[start:end])
		pc.pos = len(pieces)
		pieces = append(pieces, pc)
		start = end
	}
	return pdfReorder(pieces)
}

// pdfMakePiece resolves and shapes one piece. A right-to-left piece's
// mirrored characters take their mirror image ("(" draws as ")"), still
// copying out as themselves, before its glyphs are reversed.
func pdfMakePiece(s pdfSeg, seg, level int, runes []rune) pdfPiece {
	refs := pdfResolveText(string(runes), s.font)
	if level%2 == 1 {
		for i, g := range refs {
			if m := pdfMirror(g.r); m != g.r {
				refs[i] = pdfResolve(m, s.font)
				refs[i].copied = g.r
			}
		}
		refs = reverseGlyphs(refs)
	}
	return pdfPiece{seg: seg, level: level, refs: refs, width: pdfRefsWidth(refs, s.size)}
}

// pdfBidiLevels is each rune's embedding level in a line of a paragraph
// whose direction is rtl. The bidi package resolves only the direction of
// each run; the levels L2 reverses by are rebuilt from it: a paragraph
// carries no explicit embeddings, so a right-to-left run is level 1, a
// left-to-right run in a right-to-left paragraph level 2, and in a
// left-to-right paragraph only numbers after right-to-left text are raised
// to 2 (rule I1), which keeps "123" after a Hebrew word on its left.
func pdfBidiLevels(runes []rune, rtl bool) []int {
	dirs := bidiDirections(runes, rtl)
	levels := make([]int, len(runes))
	afterRTL := rtl
	for i, r := range runes {
		c := bidiClass(r)
		switch {
		case dirs[i] == bidi.RightToLeft:
			levels[i] = 1
		case rtl:
			levels[i] = 2
		case c == bidi.AN || c == bidi.EN && afterRTL:
			levels[i] = 2
		}
		switch c {
		case bidi.L:
			afterRTL = false
		case bidi.R, bidi.AL:
			afterRTL = true
		}
	}
	if !rtl {
		raiseNumberSeparators(runes, levels)
	}
	return levels
}

// bidiDirections is each rune's resolved direction in a paragraph whose
// direction is rtl. A leading mark fixes that direction, which the package
// otherwise takes from the line's own first letter.
func bidiDirections(runes []rune, rtl bool) []bidi.Direction {
	mark := '\u200E'
	if rtl {
		mark = '\u200F'
	}
	dirs := make([]bidi.Direction, len(runes))
	var p bidi.Paragraph
	if _, err := p.SetString(string(mark) + string(runes)); err != nil {
		return dirs
	}
	o, err := p.Order()
	if err != nil {
		return dirs
	}
	for i := 0; i < o.NumRuns(); i++ {
		run := o.Run(i)
		start, end := run.Pos()
		for j := max(start, 1); j <= end && j-1 < len(dirs); j++ {
			dirs[j-1] = run.Direction()
		}
	}
	return dirs
}

// raiseNumberSeparators gives a raised number's separators and signs its
// level (rules W4, W5): the "," of "1,5", the "%" of "20%".
func raiseNumberSeparators(runes []rune, levels []int) {
	weak := func(i int) bool {
		switch bidiClass(runes[i]) {
		case bidi.ET, bidi.ES, bidi.CS, bidi.NSM, bidi.BN:
			return true
		}
		return false
	}
	raised := func(i, step int) bool {
		for j := i + step; j >= 0 && j < len(runes); j += step {
			if !weak(j) {
				return levels[j] == 2
			}
		}
		return false
	}
	for i := range runes {
		if levels[i] != 0 || !weak(i) {
			continue
		}
		before, after := raised(i, -1), raised(i, 1)
		switch bidiClass(runes[i]) {
		case bidi.ES, bidi.CS:
			if before && after {
				levels[i] = 2
			}
		default:
			if before || after {
				levels[i] = 2
			}
		}
	}
}

// pdfReorder puts pieces in display order: from the highest level down to
// 1, every stretch at that level or above is reversed (UAX #9, rule L2).
func pdfReorder(pieces []pdfPiece) []pdfPiece {
	top := 0
	for _, p := range pieces {
		top = max(top, p.level)
	}
	for k := top; k >= 1; k-- {
		for i := 0; i < len(pieces); {
			if pieces[i].level < k {
				i++
				continue
			}
			j := i
			for j < len(pieces) && pieces[j].level >= k {
				j++
			}
			for a, b := i, j-1; a < b; a, b = a+1, b-1 {
				pieces[a], pieces[b] = pieces[b], pieces[a]
			}
			i = j
		}
	}
	return pieces
}

// reverseGlyphs reverses refs for a right-to-left piece. A combining mark
// goes before the letter it sits on, as a shaper outputs right-to-left
// text: a zero-width mark glyph of a right-to-left face is drawn over the
// glyph after it. A ligature's text is reversed with it, so a reader that
// reverses a right-to-left line to copy it, ignoring /ActualText, gets
// lam-alef back in order.
func reverseGlyphs(refs []pdfGlyphRef) []pdfGlyphRef {
	out := make([]pdfGlyphRef, len(refs))
	for i, g := range refs {
		if g.tail != "" {
			text := []rune(string(g.r) + g.tail)
			slices.Reverse(text)
			g.r, g.tail = text[0], string(text[1:])
		}
		out[len(refs)-1-i] = g
	}
	return out
}

// pdfMirrors are mirrored characters that are not brackets, which the bidi
// package's ReverseString mirrors.
var pdfMirrors = map[rune]rune{'<': '>', '>': '<', '«': '»', '»': '«', '‹': '›', '›': '‹', '≤': '≥', '≥': '≤'}

// pdfMirror is r as drawn in right-to-left text (rule L4).
func pdfMirror(r rune) rune {
	if m, ok := pdfMirrors[r]; ok {
		return m
	}
	if p, _ := bidi.LookupRune(r); p.IsBracket() {
		return []rune(bidi.ReverseString(string(r)))[0]
	}
	return r
}

// piecesWidth is the width pieces are drawn across.
func piecesWidth(pieces []pdfPiece) float64 {
	w := 0.0
	for _, p := range pieces {
		w += p.width
	}
	return w
}

// drawBidi draws pieces of segs left to right from (x, y) and returns
// where each starts. Consecutive pieces in one style are drawn as one run
// of glyphs, and a right-to-left piece's spaces and punctuation on the face
// of its letters (onFace), so a reader extracts the stretch as one string.
func (p *pdfPage) drawBidi(x, y float64, segs []pdfSeg, pieces []pdfPiece) []float64 {
	faces := lineFaces(segs, pieces)
	xs := make([]float64, len(pieces))
	for i, pc := range pieces {
		xs[i] = x
		x += pc.width
	}
	order := make([]int, len(pieces))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return pieces[a].pos - pieces[b].pos })
	for _, i := range order {
		pc, s := pieces[i], segs[pieces[i].seg]
		if pc.level%2 == 0 {
			p.glyphs(xs[i], y, s.font, s.size, s.ink, pc.refs)
			continue
		}
		refs := onFace(pc.refs, faces[s.font], s.font)
		at := make([]float64, len(refs)+1)
		at[0] = xs[i]
		for k, g := range refs {
			at[k+1] = at[k] + pdfRefsWidth([]pdfGlyphRef{g}, s.size)
		}
		for _, r := range rtlStrings(refs) {
			withVariants(refs[r[0]:r[1]])
			// Runs in different fonts are strings of their own: the
			// rightmost, first in logical order, goes first.
			for end := r[1]; end > r[0]; {
				start := end - 1
				for start > r[0] && refs[start-1].same(refs[end-1]) {
					start--
				}
				p.rtlRun(at, y, s, refs, start, end)
				end = start
			}
		}
	}
	return xs
}

// rtlRun draws refs[start:end], glyphs in one font placed at at, as a
// string, but for the spaces at either edge, which are strings of their
// own (see rtlStrings). The rightmost, first in logical order, goes first.
func (p *pdfPage) rtlRun(at []float64, y float64, s pdfSeg, refs []pdfGlyphRef, start, end int) {
	draw := func(a, b int) { p.glyphs(at[a], y, s.font, s.size, s.ink, refs[a:b]) }
	for end > start && refs[end-1].r == ' ' {
		draw(end-1, end)
		end--
	}
	lo := start
	for lo < end && refs[lo].r == ' ' {
		lo++
	}
	if lo < end {
		p.glyphs(at[lo], y, s.font, s.size, s.ink, withRTLLead(refs[lo:end]))
	}
	for k := lo; k > start; k-- {
		draw(k-1, k)
	}
}

// rtlMark is what the glyph withRTLLead draws before a string copies
// out as: U+200F RIGHT-TO-LEFT MARK.
const rtlMark = '\u200F'

// withRTLLead is a right-to-left string's glyphs, in display order, with a
// blank glyph of no advance that copies out as a right-to-left mark before
// them when the first is a combining mark: the last of the string in
// logical order, a word-final vowel or point. MuPDF puts a mark where the
// glyph drawn before it ends, on its line, and gives it that glyph's
// direction, wherever that glyph is: after a bullet, a number or a Latin
// word the mark was left out of the string's reversal, or on the line of
// the bullet when the letters after it began another, and copied out at
// the start of the line. The right-to-left mark is a letter for MuPDF,
// drawn where the string starts, so the vowel follows it there, right to
// left; it copies out, invisible, after the vowel. pdf.js skips such a
// glyph, and still sets the vowel apart: see docs/usage.md.
func withRTLLead(refs []pdfGlyphRef) []pdfGlyphRef {
	first := refs[0]
	if first.tt == nil || first.copied != 0 || !isMark(first.r) {
		return refs
	}
	gid, ok := first.tt.blank(string(rtlMark))
	if !ok {
		return refs
	}
	lead := pdfGlyphRef{font: first.font, tt: first.tt, gid: gid, r: rtlMark, variant: first.variant, ok: true}
	return append([]pdfGlyphRef{lead}, refs...)
}

// rtlStrings cuts a right-to-left piece's glyphs, in display order, into
// the strings they are drawn as, listed in logical order, each a range of
// refs. A reader reverses a string with right-to-left letters to copy it
// and leaves one without as it is, and pdf.js mirrors no bracket while
// MuPDF mirrors those it reverses: so the letters, with the spaces and
// marks between them, are one string, and a bracket, or a space or
// punctuation before the first letter or after the last, is a string of
// its own, which both copy as drawn.
func rtlStrings(refs []pdfGlyphRef) [][2]int {
	n := len(refs)
	logical := func(i int) pdfGlyphRef { return refs[n-1-i] }
	strong := func(i int) bool {
		g := logical(i)
		c := bidiClass(g.r)
		return c == bidi.R || c == bidi.AL || isMark(g.r)
	}
	var out [][2]int
	emit := func(a, b int) { out = append(out, [2]int{n - b, n - a}) }
	// A space before the first letter or after the last is a string of its
	// own: MuPDF drops one at the edge of a string a reader reverses, and
	// keeps one alone; pdf.js drops it either way.
	chunk := func(from, to int) {
		lo, hi := from, to
		for lo < hi && !strong(lo) {
			lo++
		}
		for hi > lo && !strong(hi-1) {
			hi--
		}
		if lo == hi {
			lo, hi = to, to
		}
		for k := from; k < lo; k++ {
			emit(k, k+1)
		}
		if lo < hi {
			emit(lo, hi)
		}
		for k := hi; k < to; k++ {
			emit(k, k+1)
		}
	}
	start := 0
	for i := 0; i < n; i++ {
		if logical(i).copied != 0 {
			chunk(start, i)
			emit(i, i+1)
			start = i + 1
		}
	}
	chunk(start, n)
	return out
}

// lineFaces is, for each style of a line, the embedded face its first
// right-to-left letter is drawn from.
func lineFaces(segs []pdfSeg, pieces []pdfPiece) map[pdfFont]*ttFont {
	faces := map[pdfFont]*ttFont{}
	for _, pc := range pieces {
		f := segs[pc.seg].font
		for _, g := range pc.refs {
			if c := bidiClass(g.r); faces[f] == nil && g.tt != nil && (c == bidi.R || c == bidi.AL) {
				faces[f] = g.tt
			}
		}
	}
	return faces
}

// onFace draws a right-to-left piece's characters from a standard font
// (its spaces, punctuation, mirrored brackets) on tt instead when tt has
// the glyph with the same advance (Liberation's are Helvetica's), so the
// piece stays one string. A space is always moved, its advance corrected
// to the measured one: an invisible glyph cannot look out of place. So is
// a mirrored bracket, whatever its advance: a standard font copies out the
// byte drawn, the mirror image, where a face's /ToUnicode gives the
// bracket written. A style with no right-to-left letters on the line (the
// brackets around a bold word) has no tt, and its brackets are drawn from
// the style's own fallback face.
func onFace(refs []pdfGlyphRef, tt *ttFont, f pdfFont) []pdfGlyphRef {
	out := slices.Clone(refs)
	for i := range out {
		g := out[i]
		if g.tt != nil || !g.ok {
			continue
		}
		face := tt
		if face == nil && g.copied != 0 {
			face, _ = fallbackGlyph(g.r, f)
		}
		if face == nil {
			continue
		}
		gid, ok := face.cmap[g.r]
		if !ok {
			continue
		}
		measured := g.width()
		own := int(face.advances[gid]) * 1000 / face.unitsPerEm
		if g.r == ' ' || g.copied != 0 || own == measured {
			out[i] = pdfGlyphRef{font: f, tt: face, gid: gid, r: g.r, copied: g.copied, adj: measured - own, ok: true}
		}
	}
	return out
}
