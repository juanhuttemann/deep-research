package ui

import (
	"slices"
	"unicode"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/text/unicode/norm"
)

// Hebrew points and Arabic vowel marks. A mark's glyph has no advance and
// is drawn where the pen stands, which puts it where the font designer
// guessed a letter would be: near the edge of a wide letter, too low over
// a tall one, or under the next letter. Fonts say where it goes in GSUB and
// GPOS.
//
// A Hebrew letter and its points go through the shaper (go-text's
// HarfBuzz, pdf_indic.go) on their own: Hebrew letters do not join, so the
// shaper draws them as it would in their word, a font's ccmp ligatures
// (shin with its dot) and its fallback for a face with no mark positioning
// included.
//
// Arabic letters are joined before their marks are placed (pdf_arabic.go),
// and alone would take their isolated form, so their marks are placed here
// from GPOS, through the mark and mkmk features of the arab script: an
// anchor on the letter (mark-to-base), on each letter of a ligature
// (mark-to-ligature: lam-alef) or on the mark below it (mark-to-mark), and
// the mark's own anchor, which is drawn on it. A face with no mark
// positioning for the script has each mark centred over its letter
// instead; one with some, but none for a pair, leaves that mark where the
// font draws it, as HarfBuzz does.
//
// The letter and its marks' outlines are composed into one glyph
// (pdf_made.go) that copies out as the letter alone, and each mark keeps
// its place in the text as a blank glyph that copies out as the mark: the
// glyphs, their advances and the text they stand for are as before, which
// is what readers copy out by. pdf.js counts a glyph whose text has a
// nonspacing mark in it as having no width, so one glyph copying out as
// the letter and its marks would put the rest of its line out of place.

// markLookups are the GPOS mark attachment subtables (lookup types 4, 5
// and 6) of the Arabic script's mark and mkmk features, lookup by lookup
// in the order a shaper applies them.
type markLookups [][]tables.GPOSLookup

// readMarkLookups is the face's Arabic mark attachment, read once.
// f.shapeMu is held and the shaper loaded.
func (f *ttFont) readMarkLookups() markLookups {
	if f.marks != nil {
		return *f.marks
	}
	gpos := &f.shaper.face.GPOS
	var out markLookups
	for _, i := range markLookupIndices(gpos, opentype.MustNewTag("arab")) {
		if int(i) >= len(gpos.Lookups) {
			continue
		}
		var subs []tables.GPOSLookup
		for _, s := range gpos.Lookups[i].Subtables {
			switch s.(type) {
			case tables.MarkBasePos, tables.MarkLigPos, tables.MarkMarkPos:
				subs = append(subs, s)
			}
		}
		if len(subs) > 0 {
			out = append(out, subs)
		}
	}
	f.marks = &out
	return out
}

// markLookupIndices are the lookups of script's mark and mkmk features,
// in its default language system or else the default script's, in
// lookup list order.
func markLookupIndices(gpos *font.GPOS, script font.Tag) []uint16 {
	s := gpos.FindScript(script)
	if s < 0 {
		s = gpos.FindScript(opentype.MustNewTag("DFLT"))
	}
	if s < 0 || gpos.Scripts[s].DefaultLangSys == nil {
		return nil
	}
	mark, mkmk := opentype.MustNewTag("mark"), opentype.MustNewTag("mkmk")
	var out []uint16
	for _, fi := range gpos.Scripts[s].DefaultLangSys.FeatureIndices {
		if int(fi) >= len(gpos.Features) {
			continue
		}
		if feat := gpos.Features[fi]; feat.Tag == mark || feat.Tag == mkmk {
			out = append(out, feat.LookupListIndices...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// markShapingOrder gives each run of marks drawn from one face its glyphs
// in the order a shaper applies the face's lookups to them, each ref
// keeping the character it copies out as. Text is in canonical order,
// where a vowel comes before a shadda (Unicode combining classes 27-32
// before 33); HarfBuzz sorts Arabic marks by its modified classes, which
// put the shadda first, and fonts are made for that: their ligature of a
// shadda and its vowel starts with the shadda, and a vowel sits on the
// shadda by mark-to-mark only when the shadda is placed first. In the text
// order a font with no ligature for it drew the vowel on the letter, over
// the shadda.
func markShapingOrder(refs []pdfGlyphRef) {
	for i := 0; i < len(refs); {
		j := i
		for j < len(refs) && isMark(refs[j].r) && refs[j].tt != nil && refs[j].tt == refs[i].tt {
			j++
		}
		if run := refs[i:j]; len(run) > 1 {
			order := make([]int, len(run))
			for k := range order {
				order[k] = k
			}
			slices.SortStableFunc(order, func(a, b int) int { return shapingClass(run[a].r) - shapingClass(run[b].r) })
			gids := make([]uint16, len(run))
			for k, o := range order {
				gids[k] = run[o].gid
			}
			for k := range run {
				run[k].gid = gids[k]
			}
		}
		i = max(j, i+1)
	}
}

// shapingClass is r's combining class as HarfBuzz orders Arabic marks by:
// the shadda (33) before the vowels and tanwin (27-32).
func shapingClass(r rune) int {
	c := int(norm.NFC.PropertiesString(string(r)).CCC())
	switch {
	case c == 33:
		return 27
	case c >= 27 && c <= 32:
		return c + 1
	}
	return c
}

// takesMarks reports whether g is a letter whose marks are placed here:
// a Hebrew or Arabic one drawn from an embedded face.
func takesMarks(g pdfGlyphRef) bool {
	return g.tt != nil && unicode.IsLetter(g.r) && (unicode.Is(unicode.Hebrew, g.r) || unicode.Is(unicode.Arabic, g.r))
}

// pdfAttachMarks draws each Hebrew or Arabic letter of refs, in logical
// order, with the marks after it from the same face on it, as the face
// says.
func pdfAttachMarks(refs []pdfGlyphRef) []pdfGlyphRef {
	if !slices.ContainsFunc(refs, func(g pdfGlyphRef) bool { return isMark(g.r) }) {
		return refs
	}
	out := slices.Clone(refs)
	for i := 0; i < len(out); {
		end := i + 1
		if takesMarks(out[i]) {
			for end < len(out) && isMark(out[end].r) && out[end].tt == out[i].tt {
				end++
			}
		}
		if end > i+1 {
			out[i].tt.attachMarks(out[i:end])
		}
		i = end
	}
	return out
}

// attachMarks redraws group, a letter and its marks, in place: the letter
// as the composed glyph, each mark as a blank one. It leaves group as it
// is when no mark moves or the face cannot be read. A font file is outside
// input: one that makes the reader panic is drawn unshaped from then on.
func (f *ttFont) attachMarks(group []pdfGlyphRef) {
	f.shapeMu.Lock()
	defer f.shapeMu.Unlock()
	defer func() {
		if recover() != nil {
			f.shaper, f.shapeErr = nil, errNoShaper
		}
	}()
	if !f.loadShaper() {
		return
	}
	base := group[0]
	var parts []glyphPart
	var advance int
	var ok bool
	if unicode.Is(unicode.Hebrew, base.r) {
		parts, advance, ok = f.shapeHebrew(group)
	} else {
		parts, advance, ok = f.markParts(group)
	}
	if !ok {
		return
	}
	gids := make([]uint16, len(group))
	if gids[0], ok = f.compose(parts, advance, base.copyText()); !ok {
		return
	}
	for k, m := range group[1:] {
		if gids[k+1], ok = f.compose(nil, 0, m.copyText()); !ok {
			return
		}
	}
	for k := range group {
		group[k].gid = gids[k]
	}
}

// shapeHebrew is where the shaper draws group, a Hebrew letter and its
// points, its advance, and whether that differs from drawing each glyph
// where it stands. A face with no mark positioning for Hebrew has the
// points the shaper left where they stand centred over the letter: the
// shaper's own fallback needs the outlines, which it is not given.
func (f *ttFont) shapeHebrew(group []pdfGlyphRef) ([]glyphPart, int, bool) {
	runes := make([]rune, len(group))
	own := map[uint16]bool{}
	for i, g := range group {
		runes[i] = g.r
		own[g.gid] = true
	}
	buf := harfbuzz.NewBuffer()
	buf.AddRunes(runes, 0, -1)
	buf.Props.Script, buf.Props.Direction = language.Hebrew, harfbuzz.RightToLeft
	buf.Shape(f.shaper.hb, nil)
	parts := make([]glyphPart, len(buf.Info))
	unplaced := make([]bool, len(parts))
	base, pen := -1, 0
	for i, p := range buf.Pos {
		gid := buf.Info[i].Glyph
		if int(gid) >= len(f.advances) {
			return nil, 0, false // a broken font's glyph it does not have
		}
		parts[i] = glyphPart{gid: uint16(gid), x: pen + int(p.XOffset), y: int(p.YOffset)}
		unplaced[i] = p.XAdvance == 0 && p.XOffset == 0 && p.YOffset == 0
		if p.XAdvance != 0 {
			base = i
		}
		pen += int(p.XAdvance)
	}
	if base >= 0 && len(markLookupIndices(&f.shaper.face.GPOS, opentype.MustNewTag("hebr"))) == 0 {
		f.centreUnplaced(parts, unplaced, base)
	}
	changed := len(parts) != len(group)
	for _, p := range parts {
		changed = changed || p.x != 0 || p.y != 0 || !own[p.gid]
	}
	return parts, pen, changed && pen > 0
}

// centreUnplaced centres each of parts the shaper left where it stands
// over parts[base], the letter.
func (f *ttFont) centreUnplaced(parts []glyphPart, unplaced []bool, base int) {
	for i := range parts {
		if !unplaced[i] {
			continue
		}
		if p, ok := f.centredMark(parts[base].gid, parts[i].gid); ok {
			parts[i] = glyphPart{gid: p.gid, x: parts[base].x + p.x}
		}
	}
}

// markParts are where group's glyphs are drawn, an Arabic letter's at the
// origin and its marks' from GPOS, its advance, and whether that differs
// from drawing each where it stands.
func (f *ttFont) markParts(group []pdfGlyphRef) ([]glyphPart, int, bool) {
	base := group[0].gid
	lookups := f.readMarkLookups()
	parts := []glyphPart{{gid: base}}
	on := []int{0} // the index in group of each part
	changed := false
	for k := 1; k < len(group); k++ {
		var p glyphPart
		var ok bool
		if len(lookups) == 0 {
			p, ok = f.centredMark(base, group[k].gid)
		} else {
			p, ok = lookups.place(group, k, parts, on)
		}
		if !ok {
			p = glyphPart{gid: group[k].gid}
		}
		changed = changed || p.x != 0 || p.y != 0
		parts, on = append(parts, p), append(on, k)
	}
	return parts, f.advance(base), changed
}

// place is where group[k], a mark, is drawn, parts holding where those
// before it are and on which of group each is. Each lookup that attaches
// it does so with the first of its subtables that covers the pair, and a
// later lookup overrides an earlier one: a second mark is first put on
// the letter, then on the mark under it, as a shaper applies the mark and
// mkmk features in turn.
func (ls markLookups) place(group []pdfGlyphRef, k int, parts []glyphPart, on []int) (glyphPart, bool) {
	var at glyphPart
	found := false
	for _, lookup := range ls {
		for _, sub := range lookup {
			if p, ok := attach(sub, group, k, parts, on); ok {
				at, found = p, true
				break
			}
		}
	}
	return at, found
}

// attach places group[k] by one subtable, false when it does not cover
// the mark and what it would sit on: the letter, or the mark drawn last.
func attach(sub tables.GPOSLookup, group []pdfGlyphRef, k int, parts []glyphPart, on []int) (glyphPart, bool) {
	mark, base, prev := group[k].gid, parts[0], parts[len(parts)-1]
	switch s := sub.(type) {
	case tables.MarkBasePos:
		bi, ok := s.BaseCoverage.Index(base.gid)
		if !ok {
			return glyphPart{}, false
		}
		return onAnchor(s.Cov(), s.MarkArray, mark, base, func(class int) tables.Anchor {
			return anchorAt(s.BaseArray.Anchors(), bi, class)
		})
	case tables.MarkLigPos:
		li, ok := s.LigatureCoverage.Index(base.gid)
		if !ok || li >= len(s.LigatureArray.LigatureAttachs) {
			return glyphPart{}, false
		}
		comps := s.LigatureArray.LigatureAttachs[li].Anchors()
		comp := min(ligatureComponent(group, k), comps.Len()-1)
		return onAnchor(s.Cov(), s.MarkArray, mark, base, func(class int) tables.Anchor {
			return anchorAt(comps, comp, class)
		})
	case tables.MarkMarkPos:
		if on[len(on)-1] == 0 {
			return glyphPart{}, false
		}
		mi, ok := s.Mark2Coverage.Index(prev.gid)
		if !ok {
			return glyphPart{}, false
		}
		return onAnchor(s.Cov(), s.Mark1Array, mark, prev, func(class int) tables.Anchor {
			return anchorAt(s.Mark2Array.Anchors(), mi, class)
		})
	}
	return glyphPart{}, false
}

// onAnchor puts mark, covered by cov with its anchors in marks, with its
// anchor on the one anchor gives for its class on the glyph drawn at on.
func onAnchor(cov tables.Coverage, marks tables.MarkArray, mark uint16, on glyphPart, anchor func(class int) tables.Anchor) (glyphPart, bool) {
	mi, ok := cov.Index(mark)
	if !ok || mi >= len(marks.MarkRecords) || mi >= len(marks.MarkAnchors) {
		return glyphPart{}, false
	}
	ax, ay, ok := anchorXY(anchor(int(marks.MarkRecords[mi].MarkClass)))
	mx, my, ok2 := anchorXY(marks.MarkAnchors[mi])
	if !ok || !ok2 {
		return glyphPart{}, false
	}
	return glyphPart{gid: mark, x: on.x + ax - mx, y: on.y + ay - my}, true
}

// anchorAt is the anchor of row i for class, nil for none.
func anchorAt(m tables.AnchorMatrix, i, class int) tables.Anchor {
	if i < 0 || i >= m.Len() {
		return nil
	}
	return m.Anchor(i, class)
}

// anchorXY is an anchor's point in font units. A contour point (format 2)
// or a device adjustment (format 3) only refines it for hinted sizes.
func anchorXY(a tables.Anchor) (x, y int, ok bool) {
	switch a := a.(type) {
	case tables.AnchorFormat1:
		return int(a.XCoordinate), int(a.YCoordinate), true
	case tables.AnchorFormat2:
		return int(a.XCoordinate), int(a.YCoordinate), true
	case tables.AnchorFormat3:
		return int(a.XCoordinate), int(a.YCoordinate), true
	}
	return 0, 0, false
}

// ligatureComponent is which letter of group's ligature the mark group[k]
// follows, counting the letters each glyph before it copies out as: a
// vowel between lam and alef ("لَا") is on the lam, one after them on the
// alef.
func ligatureComponent(group []pdfGlyphRef, k int) int {
	letters := 1
	for j := range k {
		for _, r := range group[j].tail {
			if !isMark(r) {
				letters++
			}
		}
	}
	return letters - 1
}

// centredMark is mark drawn with its outline centred over base's advance,
// false when it has none.
func (f *ttFont) centredMark(base, mark uint16) (glyphPart, bool) {
	lo, hi, ok := f.glyphXRange(mark)
	if !ok {
		return glyphPart{}, false
	}
	return glyphPart{gid: mark, x: f.advance(base)/2 - (lo+hi)/2}, true
}

// glyphXRange is glyph g's horizontal extent in font units. f.shapeMu is
// held and the shaper loaded.
func (f *ttFont) glyphXRange(g uint16) (lo, hi int, ok bool) {
	if f.cff != nil {
		e, ok := f.shaper.face.GlyphExtents(font.GID(g))
		if !ok || e.Width == 0 {
			return 0, 0, false
		}
		return int(e.XBearing), int(e.XBearing + e.Width), true
	}
	start, end := f.glyphRange(int(g))
	if end-start < 10 {
		return 0, 0, false
	}
	b := f.tables["glyf"][start:end]
	return bes16(b, 2), bes16(b, 6), true
}
