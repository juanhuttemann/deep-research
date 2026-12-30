package ui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/text/unicode/bidi"
)

// muChar is a character MuPDF takes from a string: where it starts, how
// wide it is, and whether MuPDF takes it for right to left. still is one
// that stands with the glyph before it: the rest of a glyph's text.
type muChar struct {
	r      rune
	x, adv float64
	rtl    bool
	still  bool
}

var muToken = regexp.MustCompile(`/Span <</ActualText <FEFF([0-9A-F]*)>>> BDC|(EMC)|` + pdfAnyText.String())

// mupdfLines is the text MuPDF copies from a page, line by line: the rules
// of its stext-device.c and pdf-op-run.c (1.24 to 1.28), in the part these
// pages meet. A string starts left to right, letters set its direction, and
// numbers set it back; /ActualText goes on the glyphs it covers one
// character each, but for those that match its end; a new line starts at a
// step between two characters of one direction. Right-to-left characters
// drawn left to right are reversed, stretch by stretch.
func mupdfLines(t *testing.T, p *pdfPage) []string {
	t.Helper()
	var chars []muChar
	var ys []float64
	var actual []rune
	covered := false
	for _, m := range muToken.FindAllStringSubmatch(p.ops.String(), -1) {
		switch {
		case strings.HasPrefix(m[0], "/Span"):
			actual, covered = []rune(actualTextOf(m[1])), true
			continue
		case m[2] != "":
			if len(actual) > 0 {
				t.Fatalf("/ActualText leaves %q over", string(actual))
			}
			covered = false
			continue
		}
		items, y := muString(t, p, m[0])
		if covered {
			items, actual = muActual(items, actual)
		}
		for _, c := range items {
			chars, ys = append(chars, c), append(ys, y)
		}
	}
	return muJoin(chars, ys)
}

var (
	muTm   = regexp.MustCompile(`/(\S+) (\S+) Tf .*?1 0 0 1 (\S+) (\S+) Tm`)
	muShow = regexp.MustCompile(`<([0-9A-F]+)>|(-?\d+)`)
)

// muString is the characters of one string the page draws.
func muString(t *testing.T, p *pdfPage, op string) ([]muChar, float64) {
	t.Helper()
	m := muTm.FindStringSubmatch(op)
	size, _ := strconv.ParseFloat(m[2], 64)
	x, _ := strconv.ParseFloat(m[3], 64)
	y, _ := strconv.ParseFloat(m[4], 64)
	var out []muChar
	rtl := false
	add := func(text string, adv float64) {
		for i, r := range []rune(text) {
			if i == 0 {
				switch bidiClass(r) {
				case bidi.R, bidi.AL, bidi.AN:
					rtl = true
				case bidi.L, bidi.EN, bidi.ES, bidi.ET:
					rtl = false
				}
			}
			out = append(out, muChar{r: r, x: x, adv: adv, rtl: rtl, still: i > 0})
		}
		x += adv
	}
	if m[1][0] == 'F' {
		f, _ := strconv.Atoi(m[1][1:])
		s := pdfAnyText.FindStringSubmatch(op)
		for _, r := range unescapePDF(s[2], pdfFont(f-1)) {
			add(string(r), pdfRefsWidth([]pdfGlyphRef{pdfResolve(r, pdfFont(f-1))}, size))
		}
		return out, y
	}
	for face, used := range p.used {
		if face.resource() != m[1] {
			continue
		}
		for _, s := range muShow.FindAllStringSubmatch(op[strings.Index(op, " Tm ")+4:], -1) {
			if s[2] != "" {
				adj, _ := strconv.ParseFloat(s[2], 64)
				x -= adj * size / 1000
				continue
			}
			for i := 0; i+4 <= len(s[1]); i += 4 {
				gid, _ := strconv.ParseUint(s[1][i:i+4], 16, 16)
				add(used[uint16(gid)], float64(face.tt.advance(uint16(gid)))*size/float64(face.tt.unitsPerEm))
			}
		}
	}
	return out, y
}

// muActual puts the text of a span on a string it covers, and gives what is
// left of it for the next.
func muActual(items []muChar, text []rune) ([]muChar, []rune) {
	if len(text) == 0 {
		return nil, nil
	}
	start := 0
	for start < len(items) && start < len(text) && items[start].r == text[start] {
		start++
	}
	end, z := len(items), len(text)
	for end > start && z > start && items[end-1].r == text[z-1] {
		end, z = end-1, z-1
	}
	out := slices.Clone(items[:start])
	n := start
	for i := start; i < end && n < z; i, n = i+1, n+1 {
		c := items[i]
		c.r = text[n]
		out = append(out, c)
	}
	if end == len(items) {
		return out, text[n:]
	}
	return append(out, items[end:]...), nil
}

// muJoin is chars, at baselines ys, as lines of text.
func muJoin(chars []muChar, ys []float64) []string {
	var lines []string
	var line []muChar
	visual := false
	flush := func() {
		if visual {
			reverseStretches(line)
		}
		var sb strings.Builder
		for _, c := range line {
			sb.WriteRune(c.r)
		}
		if sb.Len() > 0 {
			lines = append(lines, strings.TrimSpace(sb.String()))
		}
		line, visual = nil, false
	}
	var last muChar // the last one that moved MuPDF on
	var y float64
	for i, c := range chars {
		if len(line) > 0 && (c.still || isMark(c.r)) {
			line = append(line, c)
			continue
		}
		if ys[i] != y {
			flush()
		}
		if len(line) > 0 && line[len(line)-1].rtl == c.rtl {
			newLine, space, forward := muStep(last, c)
			if newLine {
				flush()
			} else if space {
				line = append(line, muChar{r: ' '})
			}
			visual = visual || forward
		}
		line = append(line, c)
		last, y = c, ys[i]
	}
	flush()
	return lines
}

// muStep is what MuPDF makes of c after last, in one direction: a new line,
// a space between them, or right-to-left text drawn left to right.
func muStep(last, c muChar) (newLine, space, forward bool) {
	step := (c.x - last.x - last.adv) / pdfBodySize
	back := (c.x - last.x + c.adv) / pdfBodySize
	if c.rtl && back > -0.8 && back < 0.15 {
		return false, false, false
	}
	if step < -0.8 || step > 0.8 {
		return true, false, false
	}
	return false, !c.rtl && step > 0.15, c.rtl
}

// reverseStretches reverses each stretch of right-to-left characters.
func reverseStretches(line []muChar) {
	for i := 0; i < len(line); {
		j := i
		for j < len(line) && line[j].rtl {
			j++
		}
		slices.Reverse(line[i:j])
		i = max(j, i+1)
	}
}

func mupdfText(t *testing.T, md string) []string {
	t.Helper()
	var lines []string
	for _, p := range layoutPDF(parsePDFBlocks(md, nil)) {
		lines = append(lines, mupdfLines(t, p)...)
	}
	return lines
}

// MuPDF copied a right-to-left line as several, breaking it before a
// number, a bracket or a list item's text wherever the next string started
// back to the left ("•", "2026", ": שנה" for one item): it starts a new
// line at such a step between two characters it takes for left to right.
// One of them is now given to it with the other direction (joinStrings).
func TestPDFRightToLeftLinesStayWholeInMuPDF(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	for md, want := range map[string]string{
		"- 2026: שנה חדשה":        "• 2026: שנה חדשה",
		"- (סוגריים) כאן":         "• (סוגריים) כאן",
		"- **2026** שנה":          "• 2026 שנה",
		"- פריט ראשון":            "• פריט ראשון",
		"10) (סוגריים) כאן":       "10) (סוגריים) כאן",
		"1. 5 שנה":                "1. 5 שנה",
		"# כותרת 2026 (סוגר)":     "כותרת 2026 (סוגר)",
		"מילה 12":                 "מילה 12",
		"מילה (סוגר) 12":          "מילה (סוגר) 12",
		"מילה ((א)) (ב)! 12:":     "מילה ((א)) (ב)! 12:",
		"12:שנה (5) כאן":          "12:שנה (5) כאן",
		"ב-2026 ה-API (x) סוף":    "ב-2026 ה-API (x) סוף",
		"מילה [5 שנה] 7":          "מילה [5 שנה] 7",
		"Latin, then עברית 12.":   "Latin, then עברית 12.",
		"מילה `code x` 3 **ב** 4": "מילה code x 3 ב 4",
		"2026: \u0E01 שנה":        "2026: ? שנה", // a character no font has
	} {
		if got := mupdfText(t, md); !slices.Equal(got, []string{want}) {
			t.Errorf("%q copies out as %q, want %q", md, got, want)
		}
	}
}

// Keeping the line whole for MuPDF changes nothing for pdf.js, which has no
// character given twice or left out, nor for the page: the glyphs stand
// where the layout measured them.
func TestPDFTurnedCharactersCopyOnceInPDFJS(t *testing.T) {
	withFallbackFonts(t, nil, nil)
	pdf := buildReportPDF("- 2026: שנה (סוגר) 12\n", "", nil)
	got := strings.ReplaceAll(pdfjsText(t, pdf), string(zeroWidthSpace), "")
	if want := "• 2026: שנה (סוגר) 12"; !strings.HasPrefix(got, want) {
		t.Errorf("pdf.js text %q, want %q", got, want)
	}
	p := &pdfPage{}
	seg := pdfSeg{font: fontRegular, size: 10, ink: "0 0 0"}
	refs := pdfResolveText("2026", fontRegular)
	p.drawStrings(0, []pdfString{{x: 100, seg: seg, refs: refs}, {x: 60, seg: seg, refs: refs}})
	// "2026", then the blank glyph and the "2" of the next, then its rest.
	xs := tmXs(t, p.ops.String())
	if want := []float64{100, 60, 60, 60 + pdfRefsWidth(refs[:1], 10)}; !slices.EqualFunc(xs, want, func(a, b float64) bool { return pdfRound(a) == pdfRound(b) }) {
		t.Errorf("strings start at %v, want %v", xs, want)
	}
}
