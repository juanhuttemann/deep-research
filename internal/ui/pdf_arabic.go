package ui

import (
	"slices"
	"unicode"
)

// Arabic joining. An Arabic letter has up to four shapes, chosen by
// whether it joins the letter before it and the one after (Unicode's
// ArabicShaping.txt joining types); drawn one isolated glyph per letter, as
// the export did, a word reads as a row of separate letters. The forms come
// from the face's GSUB table when it has them (pdf_gsub.go), else from the
// Arabic Presentation Forms the face maps, which older and simpler fonts
// carry instead.

type joinType byte

const (
	joinNone        joinType = iota // U: joins neither side
	joinRight                       // R: joins the letter before only
	joinDual                        // D: joins both sides
	joinCausing                     // C: tatweel, ZWJ: joins both, has no forms
	joinTransparent                 // T: marks, skipped when finding neighbours
)

// arabicRightJoining are the letters that join only the letter before
// them (joining type R), from ArabicShaping.txt.
var arabicRightJoining = map[rune]bool{}

func init() {
	for _, span := range [][2]rune{
		{0x0622, 0x0625}, {0x0627, 0x0627}, {0x0629, 0x0629}, {0x062F, 0x0632},
		{0x0648, 0x0648}, {0x0671, 0x0673}, {0x0675, 0x0677}, {0x0688, 0x0699},
		{0x06C0, 0x06C0}, {0x06C3, 0x06CB}, {0x06CD, 0x06CD}, {0x06CF, 0x06CF},
		{0x06D2, 0x06D3}, {0x06D5, 0x06D5}, {0x06EE, 0x06EF}, {0x0759, 0x075B},
		{0x076B, 0x076C}, {0x0771, 0x0771}, {0x0773, 0x0774}, {0x0778, 0x0779},
		{0x08AA, 0x08AC}, {0x08AE, 0x08AE}, {0x08B1, 0x08B2}, {0x08B9, 0x08B9},
	} {
		for r := span[0]; r <= span[1]; r++ {
			arabicRightJoining[r] = true
		}
	}
}

// isArabicLetterBlock reports whether r is in a block of Arabic letters.
func isArabicLetterBlock(r rune) bool {
	return r >= 0x0620 && r <= 0x06FF || r >= 0x0750 && r <= 0x077F || r >= 0x08A0 && r <= 0x08FF
}

// joiningType is r's Arabic joining type. Every letter of the Arabic blocks
// joins both sides but hamza (U+0621, U+0674), and the R letters.
func joiningType(r rune) joinType {
	switch {
	case r == 0x0640 || r == 0x200D:
		return joinCausing
	case unicode.In(r, unicode.Mn, unicode.Me) || r != 0x200C && unicode.Is(unicode.Cf, r):
		return joinTransparent
	case !isArabicLetterBlock(r) || !unicode.IsLetter(r) || r == 0x0621 || r == 0x0674:
		return joinNone
	case arabicRightJoining[r]:
		return joinRight
	}
	return joinDual
}

// arabicForm is the shape a letter takes among its neighbours.
type arabicForm int

const (
	formIsol arabicForm = iota
	formFina
	formInit
	formMedi
)

// arabicForms' feature tags, by arabicForm.
var formTags = [...]string{formIsol: "isol", formFina: "fina", formInit: "init", formMedi: "medi"}

// arabicJoinForms is each rune's form, -1 for a rune that has none (not a
// joining letter).
func arabicJoinForms(runes []rune) []arabicForm {
	types := make([]joinType, len(runes))
	for i, r := range runes {
		types[i] = joiningType(r)
	}
	neighbour := func(i, step int) joinType {
		for j := i + step; j >= 0 && j < len(types); j += step {
			if types[j] != joinTransparent {
				return types[j]
			}
		}
		return joinNone
	}
	forms := make([]arabicForm, len(runes))
	for i, t := range types {
		forms[i] = joinForm(t, neighbour(i, -1), neighbour(i, 1))
	}
	return forms
}

// joinForm is the form of a letter of joining type t between letters of
// types prev and next, -1 for one that does not join.
func joinForm(t, prev, next joinType) arabicForm {
	if t != joinDual && t != joinRight {
		return -1
	}
	joinsPrev := prev == joinDual || prev == joinCausing
	joinsNext := t == joinDual && (next == joinDual || next == joinRight || next == joinCausing)
	switch {
	case joinsPrev && joinsNext:
		return formMedi
	case joinsPrev:
		return formFina
	case joinsNext:
		return formInit
	}
	return formIsol
}

// presentationForms are each letter's Arabic Presentation Forms, in the
// order isol, fina, init, medi; a right-joining letter has the first two.
var presentationForms = map[rune][]rune{}

func init() {
	// Presentation Forms-B lists the basic letters in code point order from
	// U+FE80, with two or four forms each.
	next := rune(0xFE80)
	for _, l := range []struct {
		r rune
		n rune
	}{
		{0x0621, 1}, {0x0622, 2}, {0x0623, 2}, {0x0624, 2}, {0x0625, 2}, {0x0626, 4}, {0x0627, 2},
		{0x0628, 4}, {0x0629, 2}, {0x062A, 4}, {0x062B, 4}, {0x062C, 4}, {0x062D, 4}, {0x062E, 4},
		{0x062F, 2}, {0x0630, 2}, {0x0631, 2}, {0x0632, 2}, {0x0633, 4}, {0x0634, 4}, {0x0635, 4},
		{0x0636, 4}, {0x0637, 4}, {0x0638, 4}, {0x0639, 4}, {0x063A, 4}, {0x0641, 4}, {0x0642, 4},
		{0x0643, 4}, {0x0644, 4}, {0x0645, 4}, {0x0646, 4}, {0x0647, 4}, {0x0648, 2}, {0x0649, 2},
		{0x064A, 4},
	} {
		for i := rune(0); i < l.n; i++ {
			presentationForms[l.r] = append(presentationForms[l.r], next+i)
		}
		next += l.n
	}
	// The Persian and Urdu letters are in Presentation Forms-A.
	for r, start := range map[rune]rune{0x067E: 0xFB56, 0x0686: 0xFB7A, 0x06A9: 0xFB8E, 0x06AF: 0xFB92, 0x06CC: 0xFBFC} {
		presentationForms[r] = []rune{start, start + 1, start + 2, start + 3}
	}
	presentationForms[0x0698] = []rune{0xFB8A, 0xFB8B}
}

// lamAlef are the lam-alef ligatures' presentation forms by the alef, isol
// then fina: Arabic always draws lam followed by alef as one glyph.
var lamAlef = map[rune][2]rune{0x0622: {0xFEF5, 0xFEF6}, 0x0623: {0xFEF7, 0xFEF8}, 0x0625: {0xFEF9, 0xFEFA}, 0x0627: {0xFEFB, 0xFEFC}}

// pdfShapeArabic gives each Arabic letter drawn from an embedded face the
// glyph of its joined form, and draws lam-alef as the face's ligature.
// The refs keep the runes they stand for, so /ToUnicode copies out the
// letters, not their forms.
func pdfShapeArabic(refs []pdfGlyphRef) []pdfGlyphRef {
	runes := make([]rune, len(refs))
	arabic := false
	for i, g := range refs {
		runes[i] = g.r
		arabic = arabic || isArabicLetterBlock(g.r)
	}
	if !arabic {
		return refs
	}
	forms := arabicJoinForms(runes)
	for i := range refs {
		if forms[i] >= 0 && refs[i].tt != nil {
			refs[i].gid = arabicFormGlyph(refs[i], forms[i])
		}
	}
	markShapingOrder(refs)
	return arabicLigatures(refs, forms)
}

// arabicFormGlyph is g's glyph in form: from the face's GSUB, or the
// presentation form its character map has; g's own glyph when neither.
func arabicFormGlyph(g pdfGlyphRef, form arabicForm) uint16 {
	if gs := g.tt.gsub(); gs != nil {
		return gs.form(formTags[form], g.gid)
	}
	if pf := presentationForms[g.r]; int(form) < len(pf) {
		if gid, ok := g.tt.cmap[pf[form]]; ok {
			return gid
		}
	}
	return g.gid
}

// arabicLigatures merges the glyph sequences the face draws as one: its
// GSUB's required ligatures, or else lam-alef's presentation forms. A mark
// a ligature was matched across follows the ligature glyph.
func arabicLigatures(refs []pdfGlyphRef, forms []arabicForm) []pdfGlyphRef {
	out := refs[:0:0]
	for i := 0; i < len(refs); i++ {
		g := refs[i]
		var comps []int
		if g.tt != nil {
			if gs := g.tt.gsub(); gs != nil {
				g.gid, comps = gs.ligature(refs[i:])
			} else {
				g.gid, comps = lamAlefForm(refs[i:], forms[i])
			}
		}
		out = append(out, g)
		if len(comps) == 0 {
			continue
		}
		// Each letter the ligature takes in copies out after the glyph
		// drawn before it: after a vowel mark the lookup skipped, so
		// "لَا" copies as lam, fatha, alef, not lam, alef, fatha.
		base, drawn := len(out)-1, []int{0}
		last := comps[len(comps)-1]
		for k := 1; k < last; k++ {
			if !slices.Contains(comps, k) {
				out = append(out, refs[i+k])
				drawn = append(drawn, k)
			}
		}
		for _, k := range comps {
			j := len(drawn) - 1
			for drawn[j] > k {
				j--
			}
			out[base+j].tail += string(refs[i+k].r) + refs[i+k].tail
		}
		i += last
	}
	return out
}

// isMark reports whether r is a combining mark, which a lookup with
// IgnoreMarks skips.
func isMark(r rune) bool { return unicode.In(r, unicode.Mn, unicode.Me) }

// ligatureComponents finds want, in order, in refs after the first, all
// drawn from the first's face, skipping marks when skipMarks; it returns
// their indices in refs, nil when they are not there.
func ligatureComponents(refs []pdfGlyphRef, skipMarks bool, want int, match func(k int, g pdfGlyphRef) bool) []int {
	var comps []int
	for j := 1; j < len(refs) && len(comps) < want; j++ {
		g := refs[j]
		if skipMarks && isMark(g.r) {
			continue
		}
		if g.tt != refs[0].tt || !match(len(comps), g) {
			return nil
		}
		comps = append(comps, j)
	}
	if len(comps) < want {
		return nil
	}
	return comps
}

// ligature is the ligature that starts refs and the indices of the other
// glyphs it takes in; refs[0]'s glyph and none when no ligature does.
func (gs *arabicGSUB) ligature(refs []pdfGlyphRef) (uint16, []int) {
	for _, l := range gs.ligs {
		for _, lig := range l.ligs[refs[0].gid] {
			comps := ligatureComponents(refs, l.ignoreMarks, len(lig.rest), func(k int, g pdfGlyphRef) bool {
				return g.gid == lig.rest[k]
			})
			if comps != nil || len(lig.rest) == 0 {
				return lig.glyph, comps
			}
		}
	}
	return refs[0].gid, nil
}

// lamAlefForm is the lam-alef presentation form when refs starts with lam
// and an alef, a vowel mark between them or not, in the form the lam's own
// joining asks: final when it joins the letter before.
func lamAlefForm(refs []pdfGlyphRef, form arabicForm) (uint16, []int) {
	if refs[0].r != 0x0644 {
		return refs[0].gid, nil
	}
	var pair [2]rune
	comps := ligatureComponents(refs, true, 1, func(_ int, g pdfGlyphRef) bool {
		var ok bool
		pair, ok = lamAlef[g.r]
		return ok
	})
	if comps == nil {
		return refs[0].gid, nil
	}
	lig := pair[0]
	if form == formMedi || form == formFina {
		lig = pair[1]
	}
	if gid, ok := refs[0].tt.cmap[lig]; ok {
		return gid, comps
	}
	return refs[0].gid, nil
}
