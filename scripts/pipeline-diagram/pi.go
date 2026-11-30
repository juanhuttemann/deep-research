package main

import "fmt"

// The Pi cover says what the extension adds to the run the README draws:
// the user's approval, Pi's own model, and the saved pages to reread.
var (
	piThreads = []thread{
		{246, cyan, []int{420, 492, 560}},
		{306, magenta, []int{450, 536}},
		{366, teal, []int{408, 470, 566}},
		{426, blue, []int{438, 520}},
	}
	piClaims = []int{262, 328, 394, 460}
)

const (
	piApproveX = 330
	piClaimX   = 690
	piGateX    = 850
	piRereadY  = 486
	piKBY      = 578
)

func drawPi() (string, error) {
	c := &canvas{w: 1200, h: 675}
	title := style{size: 40, weight: 700, hue: fg}
	c.text(48, 68, "deep research", title)
	title.hue = cyan
	c.text(384, 68, "for Pi", title)
	c.text(1152, 66, "Pi’s own model and sign-in, by default", style{size: 18, weight: 600, hue: magenta, anchor: "end"})
	c.line(0, 104, c.w, 104, rule, 1.5)
	for _, p := range []struct {
		x            int
		name, detail string
		hue          hue
	}{
		{119, "You ask", "in the prompt", cyan},
		{piApproveX, "You approve", "settings · plan", cyan},
		{510, "Sub-agents", "search · read", blue},
		{piClaimX, "Claims", "with sources", magenta},
		{piGateX, "Fact-check", "vs. the pages", yellow},
		{1076, "Pi answers", "with citations", green},
	} {
		c.text(p.x, 158, p.name, style{size: 21, weight: 700, hue: p.hue, anchor: "middle"})
		c.text(p.x, 183, p.detail, style{size: 15.5, hue: dim, anchor: "middle"})
	}
	c.piLines()
	c.piGates()
	c.piBoxes()
	c.piKB()
	return c.svg("pi-cover", "deep research for Pi",
		"In Pi you approve the settings, the plan and any saved pages to reread; sub-agents search and read in "+
			"parallel, the fact-check judges each claim against the pages, and Pi answers with citations.")
}

func (c *canvas) piLines() {
	for _, th := range piThreads {
		c.curve(190, 336, piApproveX-17, th.y, th.hue, 6, "")
		c.line(piApproveX, th.y, 590, th.y, th.hue, 6)
	}
	for _, r := range rests {
		th := piThreads[r[0]]
		c.curve(590, th.y, piClaimX, piClaims[r[1]], th.hue, 5, "")
	}
	// The knowledge base: from the answer, back through the approval.
	c.path(fmt.Sprintf("M1076,422 V%d Q1076,%d 1054,%d H262 Q240,%d 240,%d V%d Q240,%d 262,%d H%d",
		piKBY-22, piKBY, piKBY, piKBY, piKBY-22, piRereadY+22, piRereadY, piRereadY, piApproveX-17), pink, 5, "")
	c.path(fmt.Sprintf("M%d,%d H590", piApproveX, piRereadY), pink, 5, "10 7")
	c.curve(590, piRereadY, piClaimX, piClaims[2], pink, 4, "10 7")
	for _, y := range piClaims {
		c.line(piClaimX, y, piGateX, y, fg, 3)
		c.box(piClaimX-12, y-12, 24, 24, 4, magenta, 3)
	}
}

func (c *canvas) piGates() {
	c.line(piApproveX, 216, piApproveX, 516, cyan, 4)
	reread := thread{piRereadY, pink, []int{430, 516}}
	for _, th := range append(append([]thread{}, piThreads...), reread) {
		c.gate(piApproveX, th.y, 17, cyan, supported)
		for _, p := range th.pages {
			c.ring(p, th.y, 8.5, th.hue, 4)
		}
	}
	c.line(piGateX, 222, piGateX, 500, yellow, 4)
	for i, y := range piClaims {
		if verdicts[i] == supported {
			c.curve(piGateX+18, y, 1000, 324+18*i, green, 6, "")
		}
		c.gate(piGateX, y, 18, verdicts[i].hue(), verdicts[i])
	}
	c.text(piGateX+30, piClaims[1]-2, "partial", style{size: 15.5, weight: 600, hue: yellow})
	c.text(piGateX+30, piClaims[3]+5, "contradicted", style{size: 15.5, weight: 600, hue: red})
}

func (c *canvas) piBoxes() {
	c.box(48, 300, 142, 72, 8, cyan, 3)
	c.text(64, 343, "› question", style{size: 17, weight: 600, hue: fg})
	c.box(1000, 258, 152, 164, 8, green, 3)
	for i, w := range []int{74, 56, 68} {
		y := 298 + i*36
		c.fill(1018, y-6, w, 10, 3, rule)
		c.text(1136, y+5, fmt.Sprintf("[%d]", i+1), style{size: 16, weight: 700, hue: green, anchor: "end"})
	}
	c.text(1018, 406, ".md .pdf .json", style{size: 13.5, hue: dim})
}

func (c *canvas) piKB() {
	for _, s := range []struct {
		x            int
		name, detail string
	}{
		{380, "pages to reread", "you tick them"},
		{piClaimX, "research_kb", "finds r1 · r2 · r3"},
		{1000, "saved runs", "your knowledge base"},
	} {
		c.ring(s.x, piKBY, 10, pink, 5)
		c.text(s.x, piKBY+40, s.name, style{size: 18, weight: 700, hue: fg, anchor: "middle"})
		c.text(s.x, piKBY+64, s.detail, style{size: 15.5, hue: dim, anchor: "middle"})
	}
}
