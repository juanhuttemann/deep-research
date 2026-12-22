package ui

// What the PDF export reads of a face's GSUB table: the Arabic joining
// forms (the isol, init, medi and fina features' single substitutions) and
// the required ligatures (rlig: lam-alef). That is enough to join Arabic
// letters as a shaper would for most fonts; contextual lookups are not
// read. Vowel marks are placed from GPOS by pdf_marks.go. Indic text goes
// through a full shaper instead (pdf_indic.go).

// arabicGSUB is a face's Arabic substitutions, each feature's lookups in
// the order the font lists them.
type arabicGSUB struct {
	forms map[string][]map[uint16]uint16
	ligs  []gsubLigLookup
}

// gsubLigLookup is one rlig lookup: its ligatures by first glyph, and
// whether it matches across marks (lookup flag IgnoreMarks), as a font
// joins lam and alef with a vowel mark between them ("لَا").
type gsubLigLookup struct {
	ignoreMarks bool
	ligs        map[uint16][]gsubLigature
}

// gsubLigature replaces the glyph its map is keyed by, followed by rest,
// with glyph.
type gsubLigature struct {
	rest  []uint16
	glyph uint16
}

// gsubIgnoreMarks is the lookup flag that has a lookup skip mark glyphs.
const gsubIgnoreMarks = 0x0008

// arabicForms are the joining features, by the form each draws.
var arabicForms = []string{"isol", "init", "medi", "fina"}

// gsub is the face's Arabic substitutions, read on first use; nil when it
// has none, and then the letters' presentation forms are tried instead.
func (f *ttFont) gsub() *arabicGSUB {
	f.gsubOnce.Do(func() { f.gsubArabic = parseArabicGSUB(f.tables["GSUB"]) })
	return f.gsubArabic
}

// form is glyph g in the joining form named, or g when the font has none.
func (g *arabicGSUB) form(name string, gid uint16) uint16 {
	for _, m := range g.forms[name] {
		if sub, ok := m[gid]; ok {
			gid = sub
		}
	}
	return gid
}

// parseArabicGSUB reads the Arabic script's joining forms and required
// ligatures, nil for a table with neither. A font file is outside input:
// a table that points past its end is a font without them, so an index out
// of range is recovered here rather than bounds-checked at every read.
func parseArabicGSUB(b []byte) (g *arabicGSUB) {
	if len(b) < 10 {
		return nil
	}
	defer func() {
		if recover() != nil {
			g = nil
		}
	}()
	scripts, features, lookups := be16(b, 4), be16(b, 6), be16(b, 8)
	langSys := gsubLangSys(b, scripts)
	if langSys < 0 {
		return nil
	}
	g = &arabicGSUB{forms: map[string][]map[uint16]uint16{}}
	for _, fi := range gsubFeatureIndices(b, langSys) {
		rec := features + 2 + 6*fi
		tag, table := string(b[rec:rec+4]), features+be16(b, rec+4)
		for i, n := 0, be16(b, table+2); i < n; i++ {
			g.addLookup(b, tag, lookups, be16(b, table+4+2*i))
		}
	}
	if len(g.forms) == 0 && len(g.ligs) == 0 {
		return nil
	}
	return g
}

// gsubLangSys is the offset of the Arabic script's default language
// system (or its first, when it has no default), -1 when the font has no
// Arabic script.
func gsubLangSys(b []byte, list int) int {
	for i, n := 0, be16(b, list); i < n; i++ {
		rec := list + 2 + 6*i
		if string(b[rec:rec+4]) != "arab" {
			continue
		}
		script := list + be16(b, rec+4)
		if def := be16(b, script); def != 0 {
			return script + def
		}
		if be16(b, script+2) > 0 {
			return script + be16(b, script+4+4)
		}
	}
	return -1
}

// gsubFeatureIndices are a language system's features, its required one
// first.
func gsubFeatureIndices(b []byte, ls int) []int {
	var out []int
	if req := be16(b, ls+2); req != 0xFFFF {
		out = append(out, req)
	}
	for i, n := 0, be16(b, ls+4); i < n; i++ {
		out = append(out, be16(b, ls+6+2*i))
	}
	return out
}

// addLookup reads lookup index for feature tag, when the tag is one the
// export applies.
func (g *arabicGSUB) addLookup(b []byte, tag string, list, index int) {
	isForm := false
	for _, f := range arabicForms {
		isForm = isForm || f == tag
	}
	if !isForm && tag != "rlig" {
		return
	}
	lookup := list + be16(b, list+2+2*index)
	kind, flag := be16(b, lookup), be16(b, lookup+2)
	singles, ligs := map[uint16]uint16{}, map[uint16][]gsubLigature{}
	for i, n := 0, be16(b, lookup+4); i < n; i++ {
		sub, k := lookup+be16(b, lookup+6+2*i), kind
		if k == 7 { // extension: the real subtable is a 32-bit offset away
			k, sub = be16(b, sub+2), sub+int(be32(b, sub+4))
		}
		switch {
		case k == 1 && isForm:
			gsubSingle(b, sub, singles)
		case k == 4 && tag == "rlig":
			gsubLigatures(b, sub, ligs)
		}
	}
	if len(singles) > 0 {
		g.forms[tag] = append(g.forms[tag], singles)
	}
	if len(ligs) > 0 {
		g.ligs = append(g.ligs, gsubLigLookup{ignoreMarks: flag&gsubIgnoreMarks != 0, ligs: ligs})
	}
}

// gsubCoverage is a coverage table's glyphs, in coverage index order.
func gsubCoverage(b []byte, off int) []uint16 {
	var out []uint16
	switch be16(b, off) {
	case 1:
		for i, n := 0, be16(b, off+2); i < n; i++ {
			out = append(out, uint16(be16(b, off+4+2*i)))
		}
	case 2:
		for i, n := 0, be16(b, off+2); i < n; i++ {
			rec := off + 4 + 6*i
			for gid := be16(b, rec); gid <= be16(b, rec+2); gid++ {
				out = append(out, uint16(gid))
			}
		}
	}
	return out
}

// gsubSingle adds a single substitution subtable's glyph pairs to m.
func gsubSingle(b []byte, sub int, m map[uint16]uint16) {
	cov := gsubCoverage(b, sub+be16(b, sub+2))
	switch be16(b, sub) {
	case 1:
		delta := bes16(b, sub+4)
		for _, gid := range cov {
			if _, ok := m[gid]; !ok {
				m[gid] = uint16(int(gid) + delta)
			}
		}
	case 2:
		for i, gid := range cov[:min(len(cov), be16(b, sub+4))] {
			if _, ok := m[gid]; !ok {
				m[gid] = uint16(be16(b, sub+6+2*i))
			}
		}
	}
}

// gsubLigatures adds a ligature substitution subtable's ligatures to m.
func gsubLigatures(b []byte, sub int, m map[uint16][]gsubLigature) {
	if be16(b, sub) != 1 {
		return
	}
	cov := gsubCoverage(b, sub+be16(b, sub+2))
	for i, first := range cov[:min(len(cov), be16(b, sub+4))] {
		set := sub + be16(b, sub+6+2*i)
		for j, n := 0, be16(b, set); j < n; j++ {
			lig := set + be16(b, set+2+2*j)
			comps := be16(b, lig+2)
			rest := make([]uint16, 0, max(comps-1, 0))
			for k := 1; k < comps; k++ {
				rest = append(rest, uint16(be16(b, lig+4+2*(k-1))))
			}
			m[first] = append(m[first], gsubLigature{rest: rest, glyph: uint16(be16(b, lig))})
		}
	}
}
