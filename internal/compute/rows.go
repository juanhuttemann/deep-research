package compute

import (
	"math"
	"strings"
	"unicode/utf8"
)

// A bar with no label, or one cut to a few characters, says nothing: the
// axis used to skip the labels that did not fit, and a chart of companies
// had bars no reader could name. A bar chart stays upright while every label
// fits whole under its bar, and is drawn in rows otherwise.

const (
	labelGap   = 4.0  // between two labels on the axis
	labelLead  = 12.0 // between the lines of one label
	labelLines = 2    // the most lines a label takes under its bar

	// maxRowLines bounds a row's label, so that a row and a chart's title
	// always fit a page.
	maxRowLines = 36

	// rowsWidth is the widest frame an upright chart's labels are measured
	// in: the PDF's is narrower than the SVG's, and one chart is not upright
	// in one and in rows in the other.
	rowsWidth = 504.0

	rowPad    = 6.0
	rowBottom = 24.0
)

// inRows reports whether c is drawn as horizontal bars, a row each: a bar
// chart with a label that does not fit whole under its bar, or a line whose
// Keep labels would run into each other.
func inRows(c Chart, w float64) bool {
	if c.whole != nil {
		return true
	}
	w = min(w, rowsWidth)
	band := (w - plotLeft - plotRight) / float64(len(c.Points))
	if c.Kind != KindLine {
		for _, p := range c.Points {
			if lines, whole := wrapLabel(p.Label, band-labelGap); !whole || len(lines) > labelLines {
				return true
			}
		}
		return false
	}
	spans := keptSpans(c.Points, band)
	for i, s := range spans {
		if s[0] < 0 || s[1] > w || overlaps(s, spans[:i]) {
			return true
		}
	}
	for _, p := range c.Points {
		if lines, _ := wrapLabel(p.Label, longestWord(p.Label)); p.Keep && len(lines) > labelLines {
			return true
		}
	}
	return false
}

// Height is the height c needs in a frame w wide: h, or what its rows take.
func Height(c Chart, w, h float64) float64 {
	if len(c.Points) == 0 || !inRows(c, w) {
		return h
	}
	_, top := chartHeader(c, w)
	h = top + rowBottom
	gutter := rowGutter(c.scale(), w)
	for _, p := range c.Points {
		h += rowHeight(p, gutter)
	}
	return h
}

// Split is c as charts no higher than limit in a frame w wide, for pages that
// cannot grow. Only one drawn in rows is split: each part has the title, and
// all have one scale.
func Split(c Chart, w, limit float64) []Chart {
	if len(c.Points) == 0 || !inRows(c, w) {
		return []Chart{c}
	}
	c.whole = c.scale()
	var out []Chart
	part := c
	part.Points = nil
	for _, p := range c.Points {
		next := part
		next.Points = append(part.Points[:len(part.Points):len(part.Points)], p)
		if len(part.Points) > 0 && Height(next, w, 0) > limit {
			out = append(out, part)
			next.Points = []Point{p}
		}
		part = next
	}
	return append(out, part)
}

// scale is the points c's axis spans: its own, or those of the chart it is a
// part of.
func (c Chart) scale() []Point {
	if c.whole != nil {
		return c.whole
	}
	return c.Points
}

func rowHeight(p Point, gutter float64) float64 {
	return labelLead*float64(max(1, len(rowLabel(p.Label, gutter)))) + rowPad
}

// rowGutter is the width the rows' labels take, at most two fifths of the
// frame.
func rowGutter(pts []Point, w float64) float64 {
	widest := 0.0
	for _, p := range pts {
		widest = max(widest, textWidth(p.Label))
	}
	return min(widest, w*0.4)
}

// rowShapes draws the points as horizontal bars, a labelled row each, with
// the value at the end of its bar.
func rowShapes(c Chart, w, top float64) []Shape {
	pts := c.scale()
	lo, hi, valueW := 0.0, 0.0, 0.0
	for _, p := range pts {
		lo, hi = math.Min(lo, p.Value), math.Max(hi, p.Value)
		valueW = max(valueW, textWidth(p.Text))
	}
	gutter := rowGutter(pts, w)
	left, right := gutter+8, valueW+12
	if lo < 0 {
		left += valueW + 8 // a negative bar's value is on its left
	}
	ticks := niceTicks(lo, hi, 5)
	lo, hi = ticks[0], ticks[len(ticks)-1]
	plotW := w - left - right
	x := func(v float64) float64 { return left + plotW*(v-lo)/(hi-lo) }
	bottom := top
	for _, p := range c.Points {
		bottom += rowHeight(p, gutter)
	}
	out := rowTicks(ticks, x, top, bottom)
	const barH = 12.0
	for _, p := range c.Points {
		rowH := rowHeight(p, gutter)
		cy := top + rowH/2
		top += rowH
		text := rowLabel(p.Label, gutter)
		y0 := cy + 3.5 - labelLead*float64(len(text)-1)/2
		for j, line := range text {
			out = append(out, Shape{Kind: ShapeText, Role: RoleLabel, X: gutter, Y: y0 + labelLead*float64(j),
				Text: line, Anchor: "end", Size: 10})
		}
		x0, x1 := x(0), x(p.Value)
		out = append(out, Shape{Kind: ShapeRect, Role: RoleMark, X: math.Min(x0, x1), Y: cy - barH/2,
			W: math.Abs(x1 - x0), H: barH, Up: p.Value >= 0, Across: true})
		value := Shape{Kind: ShapeText, Role: RoleValue, X: x1 + 5, Y: cy + 3.5, Text: p.Text, Anchor: "start", Size: 10}
		if p.Value < 0 {
			value.X, value.Anchor = x1-5, "end"
		}
		out = append(out, value)
	}
	return out
}

// rowTicks draws the value axis under the rows, its labels thinned so they
// do not run into each other.
func rowTicks(ticks []float64, x func(float64) float64, top, bottom float64) []Shape {
	step := ticks[1] - ticks[0]
	widest := 0.0
	for _, t := range ticks {
		widest = max(widest, textWidth(tickText(t, step)))
	}
	every := max(1, int(math.Ceil((widest+2*labelGap)/(x(ticks[1])-x(ticks[0])))))
	var out []Shape
	for i, t := range ticks {
		role := RoleGrid
		if t == 0 {
			role = RoleAxis
		}
		out = append(out, Shape{Kind: ShapeLine, Role: role, X: x(t), Y: top, X2: x(t), Y2: bottom})
		if i%every == 0 {
			out = append(out, Shape{Kind: ShapeText, Role: RoleLabel, X: x(t), Y: bottom + 14, Text: tickText(t, step), Anchor: "middle", Size: 10})
		}
	}
	return out
}

// rowLabel is a label in as many lines as it takes: two cut short can read
// the same. One past any sensible length is cut in the middle, since its end
// is the year or the site that tells it from the next.
func rowLabel(label string, width float64) []string {
	lines, _ := wrapLabel(label, width)
	if len(lines) <= maxRowLines {
		return lines
	}
	const half = maxRowLines / 2
	out := append(lines[:half:half], "…")
	return append(out, lines[len(lines)-half+1:]...)
}

// wrapLabel breaks a label into lines no wider than width. whole is false
// when a word had to be broken to fit.
func wrapLabel(label string, width float64) (lines []string, whole bool) {
	whole = true
	line := ""
	for _, word := range strings.Fields(label) {
		if joined := strings.TrimSpace(line + " " + word); textWidth(joined) <= width {
			line = joined
			continue
		}
		if line != "" {
			lines = append(lines, line)
		}
		for textWidth(word) > width {
			whole = false
			r := []rune(word)
			n := len(r) - 1
			for n > 1 && textWidth(string(r[:n])) > width {
				n--
			}
			if n < 1 {
				break // one character wider than the space for it
			}
			// A site's name breaks after a dot where it can.
			if dot := strings.LastIndexByte(string(r[:n]), '.'); dot > 0 {
				n = utf8.RuneCountInString(string(r[:n])[:dot+1])
			}
			lines, word = append(lines, string(r[:n])), string(r[n:])
		}
		line = word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines, whole
}

func longestWord(label string) float64 {
	widest := 0.0
	for _, w := range strings.Fields(label) {
		widest = max(widest, textWidth(w))
	}
	return widest
}

// textWidth is about how wide s is drawn at a label's size, whatever font the
// reader's system draws it in: on the wide side, so what it says fits does.
func textWidth(s string) float64 {
	width := 0.0
	for _, r := range s {
		switch {
		case r >= 0x1100:
			width += 10
		case strings.ContainsRune("MWmw@%", r):
			width += 9
		case r >= 'A' && r <= 'Z':
			width += 7
		default:
			width += 6
		}
	}
	return width
}
