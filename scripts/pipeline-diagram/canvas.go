package main

import (
	"fmt"
	"html"
	"math"
	"strings"
	"unicode/utf8"
)

// hue is a colour's name in the serve page's stylesheet, or one of the two
// the pictures name themselves (blue and teal are its topic hues h2 and h3,
// pink its h4).
type hue string

const (
	bg      hue = "bg"
	fg      hue = "fg"
	dim     hue = "dim"
	rule    hue = "rule"
	cyan    hue = "cyan"
	green   hue = "green"
	yellow  hue = "yellow"
	red     hue = "red"
	magenta hue = "magenta"
	blue    hue = "h2"
	teal    hue = "h3"
	pink    hue = "h4"
)

// palette is the serve page's dark theme. The pictures are dark in either
// theme: GitHub shows an SVG as an image, with its own background. A test
// holds it to internal/web/static/css/page.css.
var palette = map[hue]string{
	bg: "#1f2228", fg: "#c8ccd4", dim: "#9ba2ad", rule: "#3b4049",
	cyan: "#6fc0ca", green: "#a3c585", yellow: "#d9bb7f", red: "#e8939a", magenta: "#c99ade",
	blue: "#93b2ee", teal: "#63b8ac", pink: "#e59ac9",
}

// ink is how a hue is drawn as a line or an outline: mixed into the
// background, as the page mixes its own soft colours. The theme's hues are
// text colours, and glow when a whole line is drawn in one.
func ink(h hue, share float64) string {
	mix := func(i int) int {
		var a, b int
		_, _ = fmt.Sscanf(palette[h][i:i+2], "%x", &a)
		_, _ = fmt.Sscanf(palette[bg][i:i+2], "%x", &b)
		return int(math.Round(float64(a)*share + float64(b)*(1-share)))
	}
	return fmt.Sprintf("#%02x%02x%02x", mix(1), mix(3), mix(5))
}

const (
	lineInk = 0.55 // a line or an outline
	tintInk = 0.16 // a box's fill, the share the page's --cyan-soft has
)

// mono is the serve page's font stack. An SVG shown as an image can load no
// font, so each viewer gets the first of these they have.
const mono = `&quot;JetBrains Mono&quot;,&quot;Cascadia Mono&quot;,&quot;SF Mono&quot;,Menlo,Consolas,` +
	`&quot;DejaVu Sans Mono&quot;,&quot;Liberation Mono&quot;,monospace`

// advance is a character's width per font size, the widest of the stack's.
const advance = 0.62

// extent is the space a text takes, for the overlap check.
type extent struct {
	s              string
	x1, y1, x2, y2 float64
}

type canvas struct {
	strings.Builder
	w, h  int
	texts []extent
}

func (c *canvas) printf(format string, a ...any) { _, _ = fmt.Fprintf(&c.Builder, format, a...) }

// style is a text's look; its zero anchor is the start.
type style struct {
	size   float64
	weight int
	hue    hue
	anchor string
}

func (c *canvas) text(x, y int, s string, st style) {
	if st.weight == 0 {
		st.weight = 400
	}
	if st.anchor == "" {
		st.anchor = "start"
	}
	w := math.Ceil(float64(utf8.RuneCountInString(s)) * st.size * advance)
	x1 := float64(x)
	switch st.anchor {
	case "middle":
		x1 -= w / 2
	case "end":
		x1 -= w
	}
	c.texts = append(c.texts, extent{s, x1, float64(y) - 0.75*st.size, x1 + w, float64(y) + 0.2*st.size})
	c.printf(`<text x="%d" y="%d" fill="%s" font-size="%g" font-weight="%d" text-anchor="%s">%s</text>`+"\n",
		x, y, palette[st.hue], st.size, st.weight, st.anchor, html.EscapeString(s))
}

// check fails on text off the canvas or on other text.
func (c *canvas) check() error {
	for i, a := range c.texts {
		if a.x1 < 0 || a.y1 < 0 || a.x2 > float64(c.w) || a.y2 > float64(c.h) {
			return fmt.Errorf("%q runs off the canvas", a.s)
		}
		for _, b := range c.texts[:i] {
			if a.x1 < b.x2 && b.x1 < a.x2 && a.y1 < b.y2 && b.y1 < a.y2 {
				return fmt.Errorf("%q runs into %q: shorten or move one", a.s, b.s)
			}
		}
	}
	return nil
}

// fill is a box with no outline.
func (c *canvas) fill(x, y, w, h, rx int, f hue) {
	c.printf(`<rect x="%d" y="%d" width="%d" height="%d" rx="%d" fill="%s"/>`+"\n", x, y, w, h, rx, palette[f])
}

// box is an outlined box filled with its own hue's tint.
func (c *canvas) box(x, y, w, h, rx int, s hue, width float64) {
	c.printf(`<rect x="%d" y="%d" width="%d" height="%d" rx="%d" fill="%s" stroke="%s" stroke-width="%g"/>`+"\n",
		x, y, w, h, rx, ink(s, tintInk), ink(s, lineInk), width)
}

// path strokes d; dash is a dash pattern, or "" for a solid line.
func (c *canvas) path(d string, s hue, width float64, dash string) {
	a := ""
	if dash != "" {
		a = ` stroke-dasharray="` + dash + `"`
	}
	c.printf(`<path d="%s" fill="none" stroke="%s" stroke-width="%g"%s/>`+"\n", d, ink(s, lineInk), width, a)
}

// curve leaves (x1,y1) and enters (x2,y2) level.
func (c *canvas) curve(x1, y1, x2, y2 int, s hue, width float64, dash string) {
	m := (x1 + x2) / 2
	c.path(fmt.Sprintf("M%d,%d C%d,%d %d,%d %d,%d", x1, y1, m, y1, m, y2, x2, y2), s, width, dash)
}

func (c *canvas) line(x1, y1, x2, y2 int, s hue, width float64) {
	c.path(fmt.Sprintf("M%d,%d L%d,%d", x1, y1, x2, y2), s, width, "")
}

// pages is n pages read, as sheets whose last one ends at x, standing on y.
func (c *canvas) pages(x, y, n, size int, s hue) {
	w, h, fold := size*3/4, size, size/3
	for i := range n {
		l := x - (n-i)*w - (n-i-1)*(size/3)
		c.printf(`<path d="M%d,%d h%d l%d,%d v%d h%d z" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			l, y-h, w-fold, fold, fold, h-fold, -w, ink(s, tintInk), ink(s, 0.8))
	}
}

// stop is a named box on a line, with its detail under it.
func (c *canvas) stop(x, y, w, h int, name, detail string, st style, s hue, small style) {
	c.box(x-w/2, y-h/2, w, h, 6, s, 1.5)
	c.text(x, y+int(st.size*0.35), name, st.at("middle"))
	c.text(x, y+h/2+int(small.size*1.5), detail, small.at("middle"))
}

// verdict is what the fact-check made of a claim.
type verdict int

const (
	supported verdict = iota
	partial
	contradicted
)

// gate is a square on a gate's line with the verdict's mark in it.
func (c *canvas) gate(x, y, r int, s hue, v verdict) {
	c.box(x-r, y-r, 2*r, 2*r, r/2, s, 1.5)
	d := map[verdict]string{
		supported:    fmt.Sprintf("M%d,%d l4,4 l7,-8", x-5, y),
		partial:      fmt.Sprintf("M%d,%d q3,-6 6,-2 t6,-2", x-6, y+2),
		contradicted: fmt.Sprintf("M%d,%d l10,10 M%d,%d l-10,10", x-5, y-5, x+5, y-5),
	}[v]
	c.printf(`<path d="%s" fill="none" stroke="%s" stroke-width="2.2"/>`+"\n", d, palette[s])
}

func (v verdict) hue() hue {
	return map[verdict]hue{supported: green, partial: yellow, contradicted: red}[v]
}

// svg is the finished picture; id prefixes its accessible name's ids.
func (c *canvas) svg(id, title, desc string) (string, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-labelledby="%s-title %s-desc" font-family="%s">
<title id="%s-title">%s</title>
<desc id="%s-desc">%s</desc>
<rect width="%d" height="%d" fill="%s"/>
`, c.w, c.h, c.w, c.h, id, id, mono, id, html.EscapeString(title), id, html.EscapeString(desc), c.w, c.h, palette[bg]) +
		c.String() + "</svg>\n", nil
}

// thread is one sub-topic's line through the research: its height, and the
// pages it read.
type thread struct {
	y     int
	hue   hue
	pages int
}
