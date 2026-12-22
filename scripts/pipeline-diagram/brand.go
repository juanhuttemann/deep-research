package main

import (
	"fmt"
	"strings"
)

// The site's favicon and its link-preview image, in the landing page's
// style. png.mjs renders og.svg to og.png (what link previews show) and the
// favicon to apple-touch-icon.png and favicon.ico.

// stageHues are the run's four stages in order, Fact-check third.
var stageHues = []hue{cyan, blue, yellow, green}

// drawFavicon is the four stages as a 2×2 of rounded squares, the
// fact-check filled: still four colours at 16px, where finer marks blur.
func drawFavicon() (string, error) {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64">`)
	fmt.Fprintf(&b, `<rect width="64" height="64" rx="14" fill="%s"/>`, palette[bg])
	for i, h := range stageHues {
		fill := rgba(h, 0.18)
		if h == yellow {
			fill = palette[h]
		}
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="16" height="16" rx="4" fill="%s" stroke="%s" stroke-width="2.5"/>`,
			14+i%2*20, 14+i/2*20, fill, palette[h])
	}
	b.WriteString("</svg>\n")
	return b.String(), nil
}

// drawOG is the link preview: the name, the page's headline and the run's
// stages, large enough to read at the 500px a feed shows it. Geist comes
// from the site's own font file, so png.mjs renders it from site/.
func drawOG() (string, error) {
	const w, h, sw, x0, ry, rh, r = 1200, 632, 260, 80, 400, 56, 44
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d">`, w, h, w, h)
	b.WriteString(`<style>@font-face{font-family:'Geist';src:url(fonts/Geist.woff2) format('woff2');font-weight:100 900}</style>`)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`, w, h, palette[bg])
	head := func(x, y, size int, fill hue, anchor, s string) {
		fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="%s" font-size="%d" font-weight="700" text-anchor="%s">%s</text>`,
			x, y, palette[fill], mono, size, anchor, s)
	}
	head(80, 112, 36, cyan, "start", "drsh")
	fmt.Fprintf(&b, `<text x="%d" y="112" fill="%s" font-family="%s" font-size="26" text-anchor="end">drsh.app</text>`, w-80, palette[dim], mono)
	head(80, 200, 54, fg, "start", "Deep research that")
	head(80, 268, 54, fg, "start", "checks its own claims")
	for i, s := range steps {
		c, x := palette[s.hue], x0+i*sw
		cx, cy := x+sw/2, ry+rh/2
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`, x, ry, sw, rh, s.tint())
		fill := palette[bg]
		if s.focal {
			fill = rgba(s.hue, 0.16)
			for _, y := range []int{ry, ry + rh} {
				fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s" stroke-width="1.5"/>`, x, y, x+sw, y, c)
			}
		}
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s"/><circle cx="%d" cy="%d" r="%d" fill="%s" stroke="%s" stroke-width="2"/>`,
			cx, cy, r, palette[bg], cx, cy, r, fill, c)
		fmt.Fprintf(&b, `<g transform="translate(%g %g) scale(1.8)" fill="none" stroke="%s" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">`,
			float64(cx)-21.6, float64(cy)-21.6, c)
		for _, d := range icons[s.icon] {
			fmt.Fprintf(&b, `<path d="%s"/>`, d)
		}
		b.WriteString("</g>")
		fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="%s" font-size="26" font-weight="600" text-anchor="middle">%s</text>`,
			cx, ry+rh+64, c, geist, s.title)
	}
	b.WriteString("</svg>\n")
	return b.String(), nil
}
