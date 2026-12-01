package main

import "fmt"

// The gallery image is the cover at the size pi.dev's package list shows it,
// about 168px wide and cropped to 16:10, where nothing of the cover can be
// read: the stages alone, in the list's proportions. Its labels are neutral:
// the theme's hues are for small text, and at this size they glow.
const (
	galleryX   = 116 // the stages' squares
	galleryY   = 254
	galleryRow = 114
	galleryR   = 42
)

// galleryMark is the hue's share in a mark: as large as these, one in the
// hue whole glows as a line does.
const galleryMark = 0.85

var galleryStages = []struct {
	name, mark string // mark is a path from the square's centre
	hue        hue
}{
	{"You ask", "m-8,-18 l18,18 l-18,18", cyan},
	{"You approve", "m-19,2 l13,14 l25,-29", cyan},
	{"Claims", "m-13,-13 h26 v26 h-26 z", magenta},
	{"Fact-check", "m-19,2 l13,14 l25,-29", yellow},
	{"Knowledge base", "m-19,-13 a19,8 0 1 0 38,0 a19,8 0 1 0 -38,0 v26 a19,8 0 0 0 38,0 v-26", pink},
}

func drawGallery() (string, error) {
	c := &canvas{w: 1280, h: 800}
	c.text(72, 140, "deep research", style{size: 122, weight: 700, hue: fg})
	// The knowledge base: back to the approval, for pages to read again.
	from, to := galleryY+4*galleryRow, galleryY+galleryRow
	c.path(fmt.Sprintf("M942,%d H1148 Q1180,%d 1180,%d V%d Q1180,%d 1148,%d H830", from, from, from-32, to+32, to, to), pink, 7, "")
	c.printf(`<path d="M806,%d l28,-21 v42 z" fill="%s"/>`+"\n", to, ink(pink, lineInk))
	for i, s := range galleryStages {
		y := galleryY + i*galleryRow
		if i > 0 {
			c.line(galleryX, y-galleryRow+galleryR, galleryX, y-galleryR, s.hue, 7)
		}
		c.box(galleryX-galleryR, y-galleryR, 2*galleryR, 2*galleryR, 14, s.hue, 5)
		c.mark(galleryX, y, s.mark, s.hue, 8)
		c.text(200, y+29, s.name, style{size: 82, weight: 600, hue: fg})
	}
	y := galleryY + 3*galleryRow
	for i, v := range []struct {
		verdict verdict
		mark    string
	}{
		{supported, "m-16,2 l11,11 l20,-24"},
		{partial, "m-18,6 q9,-18 18,-6 t18,-6"},
		{contradicted, "m-13,-13 l26,26 m0,-26 l-26,26"},
	} {
		x := 800 + i*94
		c.box(x-34, y-34, 68, 68, 11, v.verdict.hue(), 4)
		c.mark(x, y, v.mark, v.verdict.hue(), 7)
	}
	return c.svg("pi-gallery", "deep research",
		"You ask, you approve, claims are drawn from the pages read, the fact-check judges them, and saved runs form a knowledge base whose pages you can approve to be read again.")
}

// mark strokes a stage's or a verdict's mark, d from its square's centre.
func (c *canvas) mark(x, y int, d string, h hue, width float64) {
	c.printf(`<path d="M%d,%d %s" fill="none" stroke="%s" stroke-width="%g" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		x, y, d, ink(h, galleryMark), width)
}
