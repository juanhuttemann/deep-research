package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The landing page's "How a run works" figure (site/index.html), drawn as a
// diagram-design Steps figure: one rail of four stages, a numbered medallion
// with an icon on each, a title and a two-line note under it. Two departures
// from that skill, both chosen when the page was approved: each stage takes
// its own phase hue instead of one accent on the focal stage, and phones get
// an upright rail (drawStepsTall) instead of a wide canvas scrolled sideways.
//
// Unlike the other pictures these are inlined into the page, not shown as
// images, so they can use the page's Geist fonts. drawSite splices them
// between the markers in site/index.html.

const (
	geist     = `&apos;Geist&apos;, system-ui, sans-serif`
	geistMono = `&apos;Geist Mono&apos;, ui-monospace, monospace`
)

type step struct {
	key, title, icon string
	hue              hue
	note             [2]string
	focal            bool
}

// steps' notes stay within 26 characters a line, the Steps type's limit.
var steps = []step{
	{"plan", "Plan", "git-branch", cyan, [2]string{"Splits your question", "into sub-topics"}, false},
	{"search", "Search the web", "search", blue, [2]string{"Finds sources for each", "sub-topic and reads them"}, false},
	{"check", "Fact-check", "test", yellow, [2]string{"Checks claims", "against their source pages"}, true},
	{"report", "Report", "file", green, [2]string{"Keeps what held up,", "with citations"}, false},
}

const stepsDesc = "Four stages in order: plan the question into sub-topics, search the web for sources on each and " +
	"read them, fact-check claims against their source pages, and report what held up with citations. " +
	"The fact-check is the focal stage."

// icons are diagram-design's (Tabler, MIT) 24×24 line icons.
var icons = map[string][]string{
	"git-branch": {"M5 18a2 2 0 1 0 4 0a2 2 0 1 0 -4 0", "M5 6a2 2 0 1 0 4 0a2 2 0 1 0 -4 0",
		"M15 6a2 2 0 1 0 4 0a2 2 0 1 0 -4 0", "M7 8l0 8", "M9 18h6a2 2 0 0 0 2 -2v-5", "M14 14l3 -3l3 3"},
	"search": {"M3 10a7 7 0 1 0 14 0a7 7 0 1 0 -14 0", "M21 21l-6 -6"},
	"test": {"M20 8.04l-12.122 12.124a2.857 2.857 0 1 1 -4.041 -4.04l12.122 -12.124", "M7 13h8",
		"M19 15l1.5 1.6a2 2 0 1 1 -3 0l1.5 -1.6", "M15 3l6 6"},
	"file": {"M14 3v4a1 1 0 0 0 1 1h4", "M17 21h-10a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2"},
}

// rgba is a hue at an opacity, for the rail's tints.
func rgba(h hue, a float64) string {
	var r, g, b int
	_, _ = fmt.Sscanf(palette[h], "#%02x%02x%02x", &r, &g, &b)
	return fmt.Sprintf("rgba(%d,%d,%d,%g)", r, g, b, a)
}

func (s step) tint() string {
	if s.focal {
		return rgba(s.hue, 0.14)
	}
	return rgba(s.hue, 0.08)
}

func (s step) focalAttr() string {
	if s.focal {
		return ` data-focal="true"`
	}
	return ""
}

func iconAt(cx, cy int, s step) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<g transform="translate(%d %d)" stroke="%s">`, cx-12, cy-12, palette[s.hue])
	for _, d := range icons[s.icon] {
		fmt.Fprintf(&b, `<path d="%s"/>`, d)
	}
	b.WriteString("</g>")
	return b.String()
}

// medallion masks the rail with the paper, then draws the outline; the focal
// one is filled with its hue's tint.
func medallion(cx, cy, r int, s step) string {
	c := palette[s.hue]
	if !s.focal {
		return fmt.Sprintf(`<circle cx="%d" cy="%d" r="%d" stroke="%s" data-role="medallion" data-step="%s"/>`, cx, cy, r, c, s.key)
	}
	return fmt.Sprintf(`<circle cx="%d" cy="%d" r="%d" fill="%s" stroke="none"/>`, cx, cy, r, palette[bg]) +
		fmt.Sprintf(`<circle cx="%d" cy="%d" r="%d" fill="%s" stroke="%s" stroke-width="1.5" data-role="medallion" data-step="%s" data-focal="true"/>`,
			cx, cy, r, rgba(s.hue, 0.16), c, s.key)
}

type viewBox struct{ x, y, w, h int }

func stepsSVG(slug string, vb viewBox, groups []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="%d %d %d %d" xmlns="http://www.w3.org/2000/svg" role="img" aria-labelledby="%s-title %s-desc">`+"\n",
		vb.x, vb.y, vb.w, vb.h, slug, slug)
	fmt.Fprintf(&b, "  <title id=\"%s-title\">How a drsh run works</title>\n  <desc id=\"%s-desc\">%s</desc>\n", slug, slug, stepsDesc)
	fmt.Fprintf(&b, `  <rect x="%d" y="%d" width="%d" height="%d" fill="%s"/>`+"\n", vb.x, vb.y, vb.w, vb.h, palette[bg])
	b.WriteString(strings.Join(groups, "\n"))
	b.WriteString("\n</svg>")
	return b.String()
}

const iconGroup = `<g aria-hidden="true" fill="none" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">`

// drawSteps is the Steps grammar on its 1280 canvas: 224-wide stages
// centred, the rail at y 240, medallions at 264, numbers at 164 over a guide,
// titles at 360 and notes at 388 and 409; the view box is the content plus
// a 40px margin.
func drawSteps() string {
	const sw, ry, rh, r = 224, 240, 48, 36
	x0 := (1280 - len(steps)*sw) / 2
	var rails, nums, meds, ics, copyText strings.Builder
	for i, s := range steps {
		c, x, cx := palette[s.hue], x0+i*sw, x0+i*sw+sw/2
		fmt.Fprintf(&rails, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s" data-role="rail" data-step="%s" data-index="%d"%s/>`,
			x, ry, sw, rh, s.tint(), s.key, i+1, s.focalAttr())
		guide := rgba(s.hue, 0.45)
		if s.focal {
			guide = c
			for _, y := range []int{ry, ry + rh} {
				fmt.Fprintf(&rails, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s"/>`, x, y, x+sw, y, c)
			}
		}
		fmt.Fprintf(&nums, `<text x="%d" y="164" fill="%s" data-role="number" data-step="%s">%02d</text><line x1="%d" y1="184" x2="%d" y2="220" stroke="%s"/>`,
			cx, c, s.key, i+1, cx, cx, guide)
		meds.WriteString(medallion(cx, 264, r, s))
		ics.WriteString(iconAt(cx, 264, s))
		fmt.Fprintf(&copyText, `<text x="%d" y="360" fill="%s" font-size="18" font-weight="600">%s</text>`, cx, c, s.title)
		for j, l := range s.note {
			fmt.Fprintf(&copyText, `<text x="%d" y="%d" fill="%s" font-size="15" font-family="%s">%s</text>`, cx, 388+21*j, palette[dim], geist, l)
		}
	}
	return stepsSVG("steps", viewBox{x0 - 40, 112, len(steps)*sw + 80, 340}, []string{
		`<g aria-hidden="true">` + rails.String() + `</g>`,
		`<g font-family="` + geistMono + `" font-size="8" font-weight="600" letter-spacing="0.14em" text-anchor="middle">` + nums.String() + `</g>`,
		`<g aria-hidden="true" fill="` + palette[bg] + `" stroke-width="1">` + meds.String() + `</g>`,
		iconGroup + ics.String() + `</g>`,
		`<g font-family="` + geist + `" text-anchor="middle">` + copyText.String() + `</g>`,
	})
}

// drawStepsTall is the same rail upright for phones, at the presentation
// sizes (16px titles, 15px notes) so nothing falls under 15px for the notes at 1:1.
func drawStepsTall() string {
	const sh, rw, r, rx, y0 = 128, 48, 32, 40, 24
	cx, tx := rx+rw/2, rx+rw+40
	var rails, meds, ics, copyText strings.Builder
	for i, s := range steps {
		c, y := palette[s.hue], y0+i*sh
		cy := y + sh/2
		fmt.Fprintf(&rails, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s" data-role="rail" data-step="%s" data-index="%d"%s/>`,
			rx, y, rw, sh, s.tint(), s.key, i+1, s.focalAttr())
		if s.focal {
			for _, x := range []int{rx, rx + rw} {
				fmt.Fprintf(&rails, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s"/>`, x, y, x, y+sh, c)
			}
		}
		meds.WriteString(medallion(cx, cy, r, s))
		ics.WriteString(iconAt(cx, cy, s))
		fmt.Fprintf(&copyText, `<text x="%d" y="%d" fill="%s" font-size="12" font-weight="600" font-family="%s" letter-spacing="0.14em" data-role="number" data-step="%s">%02d</text>`,
			tx, cy-26, c, geistMono, s.key, i+1)
		fmt.Fprintf(&copyText, `<text x="%d" y="%d" fill="%s" font-size="16" font-weight="600">%s</text>`, tx, cy, c, s.title)
		for j, l := range s.note {
			fmt.Fprintf(&copyText, `<text x="%d" y="%d" fill="%s" font-size="15" font-family="%s">%s</text>`, tx, cy+23+18*j, palette[dim], geist, l)
		}
	}
	return stepsSVG("steps-tall", viewBox{0, 0, 344, 2*y0 + len(steps)*sh}, []string{
		`<g aria-hidden="true">` + rails.String() + `</g>`,
		`<g aria-hidden="true" fill="` + palette[bg] + `" stroke-width="1">` + meds.String() + `</g>`,
		iconGroup + ics.String() + `</g>`,
		`<g font-family="` + geist + `">` + copyText.String() + `</g>`,
	})
}

// sitePage is the landing page, from the repo root.
const sitePage = "site/index.html"

// drawSite returns site/index.html with both figures spliced between their
// markers, so the page's copy is edited by hand and the figures are not.
func drawSite() (string, error) {
	b, err := os.ReadFile(filepath.Join(repoRoot(), sitePage))
	if err != nil {
		return "", err
	}
	page := string(b)
	for _, f := range []struct{ name, svg string }{{"steps.svg", drawSteps()}, {"steps-tall.svg", drawStepsTall()}} {
		if page, err = splice(page, f.name, f.svg); err != nil {
			return "", err
		}
	}
	return page, nil
}

// splice replaces what lies between "<!-- name: ... -->\n" and
// "\n<!-- /name -->".
func splice(page, name, svg string) (string, error) {
	open := "<!-- " + name + ":"
	i := strings.Index(page, open)
	if i < 0 {
		return "", errors.New("no " + open + " marker")
	}
	nl := strings.Index(page[i:], "-->\n")
	end := strings.Index(page, "\n<!-- /"+name+" -->")
	if nl < 0 || end < i {
		return "", errors.New("no closing marker for " + name)
	}
	start := i + nl + len("-->\n")
	return page[:start] + svg + page[end:], nil
}

// repoRoot is where go.mod is: the working directory under `make diagram`,
// two levels up under `go test`.
func repoRoot() string {
	for _, dir := range []string{".", filepath.Join("..", "..")} {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
	}
	return "."
}
