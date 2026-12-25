package ui

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
)

// Indic shaping. In the scripts of India and Sri Lanka a syllable is drawn
// as a unit: consonants fuse into conjuncts, a vowel sign may stand before
// the consonant it follows in the text, and a leading r becomes a hook over
// the syllable. Fonts say how in GSUB and GPOS, with contextual lookups, so
// the words of these scripts go through a full OpenType shaper
// (go-text/typesetting's port of HarfBuzz) rather than the few lookups
// pdf_gsub.go reads for Arabic.
//
// A shaped syllable's glyphs stand neither in the order nor in the number
// of its characters, and a reader copies text out glyph by glyph. So each
// syllable is embedded as one glyph, composed of the shaper's (pdf_made.go),
// that stands for the syllable as written, and nothing that measures or
// draws glyphs needs to know of marks and offsets. Only where the page
// writes it is its text shared with a blank glyph (splitIndicText), so that
// every viewer copies and finds the report's text.

// indicScripts are the scripts shaped. Others that need it (Khmer, Myanmar,
// Tibetan) are drawn one glyph per character.
var indicScripts = []struct {
	table  *unicode.RangeTable
	script language.Script
}{
	{unicode.Devanagari, language.Devanagari},
	{unicode.Bengali, language.Bengali},
	{unicode.Gurmukhi, language.Gurmukhi},
	{unicode.Gujarati, language.Gujarati},
	{unicode.Oriya, language.Oriya},
	{unicode.Tamil, language.Tamil},
	{unicode.Telugu, language.Telugu},
	{unicode.Kannada, language.Kannada},
	{unicode.Malayalam, language.Malayalam},
	{unicode.Sinhala, language.Sinhala},
}

// indicScript is the index in indicScripts of r's script, -1 for none.
func indicScript(r rune) int {
	if r < 0x0900 {
		return -1
	}
	for i, s := range indicScripts {
		if unicode.Is(s.table, r) {
			return i
		}
	}
	return -1
}

// dottedCircle is the stand-in consonant a vowel sign is shown on alone.
const dottedCircle = 0x25CC

// isJoiner reports whether r is ZWNJ or ZWJ, which ask for or against a
// conjunct and draw nothing.
func isJoiner(r rune) bool { return r == 0x200C || r == 0x200D }

// indicRun is the script of the Indic text starting at runes[start] and
// where it ends, script -1 when none starts there.
func indicRun(runes []rune, start int) (script, end int) {
	first := start
	if runes[first] == dottedCircle && first+1 < len(runes) {
		first++
	}
	script = indicScript(runes[first])
	if script < 0 {
		return -1, start + 1
	}
	end = first + 1
	for end < len(runes) && (indicScript(runes[end]) == script || isJoiner(runes[end]) || unicode.Is(unicode.Inherited, runes[end])) {
		end++
	}
	return script, end
}

// hasIndic reports whether s has a character of a script shaped here.
func hasIndic(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return indicScript(r) >= 0 })
}

// endsIndic reports whether s's last character is of a script shaped here.
func endsIndic(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return indicScript(r) >= 0
}

// pdfShapeIndic replaces the glyphs of refs' Indic text with one per
// syllable. Each new ref holds its syllable's characters (r and tail).
func pdfShapeIndic(refs []pdfGlyphRef) []pdfGlyphRef {
	if !slices.ContainsFunc(refs, func(g pdfGlyphRef) bool { return indicScript(g.r) >= 0 }) {
		return refs
	}
	runes := make([]rune, len(refs))
	for i, g := range refs {
		runes[i] = g.r
	}
	out := make([]pdfGlyphRef, 0, len(refs))
	for start := 0; start < len(refs); {
		script, end := indicRun(runes, start)
		if script < 0 {
			out = append(out, refs[start])
		} else {
			out = appendIndicRun(out, refs[start:end], indicScripts[script].script)
		}
		start = end
	}
	return out
}

// appendIndicRun shapes a run in one face: the first of those its
// characters were found in that has them all, so a syllable is not split
// between two fonts. When none has, each stretch keeps the face it has.
func appendIndicRun(out, run []pdfGlyphRef, script language.Script) []pdfGlyphRef {
	for _, g := range run {
		if g.tt != nil && !isJoiner(g.r) && coversRun(g.tt, run) {
			return appendShaped(out, run, g.tt, script)
		}
	}
	for start := 0; start < len(run); {
		end := start + 1
		for end < len(run) && (isJoiner(run[end].r) || run[end].tt == run[start].tt) {
			end++
		}
		out = appendShaped(out, run[start:end], run[start].tt, script)
		start = end
	}
	return out
}

func coversRun(tt *ttFont, run []pdfGlyphRef) bool {
	for _, g := range run {
		if _, ok := tt.cmap[g.r]; !ok && !isJoiner(g.r) {
			return false
		}
	}
	return true
}

// appendShaped appends run drawn in tt, a glyph per syllable. A run no font
// has, or one the shaper cannot handle, stays a glyph per character, its
// joiners kept only in the text it copies as.
func appendShaped(out, run []pdfGlyphRef, tt *ttFont, script language.Script) []pdfGlyphRef {
	if tt != nil {
		if shaped := tt.shapeIndic(run, script); shaped != nil {
			return append(out, shaped...)
		}
	}
	for i, g := range run {
		if i > 0 && isJoiner(g.r) {
			out[len(out)-1].tail += string(g.r)
			continue
		}
		out = append(out, g)
	}
	return out
}

// indicShaper is a face as the shaper reads it. Its faces are not safe for
// concurrent use: ttFont.shapeMu guards it.
type indicShaper struct {
	face *font.Face
	hb   *harfbuzz.Font
}

// shapingTables are what the shaper reads of a face: the glyph outlines are
// left out (a CFF face's are read to compose its glyphs), since parsing a
// large font's costs far more than shaping. morx and kerx are what Apple's
// fonts have instead of GSUB and GPOS.
var shapingTables = []string{"head", "hhea", "maxp", "hmtx", "cmap", "OS/2", "GSUB", "GPOS", "GDEF",
	"morx", "kerx", "ankr", "CFF "}

func (f *ttFont) newShaper() (*indicShaper, error) {
	tables := map[string][]byte{}
	for _, tag := range shapingTables {
		if b, ok := f.tables[tag]; ok {
			tables[tag] = b
		}
	}
	face, err := font.ParseTTF(bytes.NewReader(writeSfnt(tables)))
	if err != nil {
		return nil, err
	}
	return &indicShaper{face: face, hb: harfbuzz.NewFont(face)}, nil
}

var errNoShaper = errors.New("the font cannot be shaped")

// loadShaper reads the face for the shaper on first use and reports
// whether it can be shaped. f.shapeMu is held.
func (f *ttFont) loadShaper() bool {
	if f.shaper == nil && f.shapeErr == nil {
		f.shaper, f.shapeErr = f.newShaper()
	}
	return f.shapeErr == nil
}

// shapeIndic is run as one glyph per syllable, nil when it cannot be
// shaped. A font file is outside input: one that makes the shaper panic is
// drawn unshaped from then on.
func (f *ttFont) shapeIndic(run []pdfGlyphRef, script language.Script) (out []pdfGlyphRef) {
	f.shapeMu.Lock()
	defer f.shapeMu.Unlock()
	defer func() {
		if recover() != nil {
			f.shaper, f.shapeErr, out = nil, errNoShaper, nil
		}
	}()
	if !f.loadShaper() {
		return nil
	}
	runes := make([]rune, len(run))
	for i, g := range run {
		runes[i] = g.r
	}
	buf := harfbuzz.NewBuffer()
	buf.AddRunes(runes, 0, -1)
	buf.Props.Script, buf.Props.Direction = script, harfbuzz.LeftToRight
	buf.Flags |= harfbuzz.RemoveDefaultIgnorables // the joiners
	buf.Shape(f.shaper.hb, nil)
	for start := 0; start < len(buf.Info); {
		end := start + 1
		for end < len(buf.Info) && buf.Info[end].Cluster == buf.Info[start].Cluster {
			end++
		}
		// A syllable's text runs to the next one that drew a glyph.
		from, to := buf.Info[start].Cluster, len(runes)
		if start == 0 {
			from = 0
		}
		if end < len(buf.Info) {
			to = buf.Info[end].Cluster
		}
		g, ok := f.syllable(buf.Info[start:end], buf.Pos[start:end], string(runes[from:to]))
		if !ok {
			return nil
		}
		g.font = run[0].font
		out = append(out, g)
		start = end
	}
	return out
}

// syllable is the ref that draws a syllable's shaped glyphs and copies out
// as text, false when it cannot be drawn. One glyph where the font itself
// would put it needs no composing.
func (f *ttFont) syllable(info []harfbuzz.GlyphInfo, pos []harfbuzz.GlyphPosition, text string) (pdfGlyphRef, bool) {
	parts := make([]glyphPart, len(info))
	pen := 0
	for i, p := range pos {
		if int(info[i].Glyph) >= len(f.advances) {
			return pdfGlyphRef{}, false // a broken font's glyph it does not have
		}
		parts[i] = glyphPart{gid: uint16(info[i].Glyph), x: pen + int(p.XOffset), y: int(p.YOffset)}
		pen += int(p.XAdvance)
	}
	gid := parts[0].gid
	if len(parts) > 1 || parts[0].x != 0 || parts[0].y != 0 {
		var ok bool
		if gid, ok = f.compose(parts, pen, text); !ok {
			return pdfGlyphRef{}, false
		}
	}
	runes := []rune(text)
	g := pdfGlyphRef{tt: f, gid: gid, r: runes[0], tail: string(runes[1:]), ok: true}
	g.adj = pen*1000/f.unitsPerEm - g.width()
	return g, true
}

// splitIndicText has each Indic syllable of refs copy out from two glyphs:
// the one that draws it as its text before the first nonspacing mark or
// joiner, and a blank one after it, of no advance, as the rest. pdf.js
// counts a glyph whose text has a nonspacing mark anywhere in it as having
// no width, which put the rest of the line out of place, and skips one
// whose text ends in a joiner. The text is cut, never reordered, so a vowel
// sign drawn before its consonant still copies out after it. A syllable
// that opens with a mark, one with no letter to stand on, stays as it is:
// it has no text to give the glyph that takes the width.
func splitIndicText(refs []pdfGlyphRef) []pdfGlyphRef {
	out := make([]pdfGlyphRef, 0, len(refs))
	for _, g := range refs {
		cut := strings.IndexFunc(g.tail, func(r rune) bool { return isMark(r) || isJoiner(r) })
		if g.tt == nil || cut < 0 || isMark(g.r) || !hasIndic(g.copyText()) {
			out = append(out, g)
			continue
		}
		rest := []rune(g.tail[cut:])
		gid, ok := g.tt.blank(string(rest))
		if !ok {
			out = append(out, g)
			continue
		}
		g.tail = g.tail[:cut]
		out = append(out, g, pdfGlyphRef{font: g.font, tt: g.tt, gid: gid, r: rest[0], tail: string(rest[1:]), ok: true})
	}
	return out
}

// pdfUnbroken cuts s, styled f, into the pieces a line may be broken
// between when a word is wider than the line: characters, but whole
// syllables of Indic text.
func pdfUnbroken(s string, f pdfFont) []string {
	runes := []rune(s)
	var out []string
	if !hasIndic(s) {
		for _, r := range runes {
			out = append(out, string(r))
		}
		return out
	}
	for _, g := range pdfResolveText(s, f) {
		n := min(1+len([]rune(g.tail)), len(runes))
		out = append(out, string(runes[:n]))
		runes = runes[n:]
	}
	return out
}
