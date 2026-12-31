package main

import "fmt"

// The Pi cover shows the four-stage Pi extension flow (Ask & plan, Sub-agents,
// Fact-check, Pi answers) with the offline knowledge base looping underneath.
var piThreads = []thread{
	{258, cyan, 3},
	{334, blue, 3},
	{410, teal, 2},
}

const (
	piGateX = 700
	piKBY   = 564
)

func drawPi() (string, error) {
	c := &canvas{w: 1200, h: 675}
	c.piHeader()
	c.piAskCard()
	c.piFlow()
	c.piGate()
	c.piReport()
	c.piKB()
	return c.svg("pi-cover", "deep research for Pi",
		"Four stages on Pi's own model by default: ask and approve or refine the plan in words, sub-agents search and read pages in parallel, "+
			"the fact-check judges claims against read pages so only supported claims back the cited Markdown, PDF and JSON report, "+
			"and saved runs feed an offline knowledge base (research_kb) whose pages can be revisited live.")
}

func (c *canvas) piHeader() {
	title := style{size: 34, weight: 700, hue: fg}
	c.text(56, 60, "deep research", title)
	title.hue = cyan
	c.text(340, 60, "for Pi", title)
	c.text(1144, 58, "Pi’s own model, by default", style{size: 17, weight: 600, hue: magenta, anchor: "end"})
	c.line(0, 92, c.w, 92, rule, 1.5)

	for _, p := range []struct {
		x            int
		name, detail string
		hue          hue
	}{
		{162, "Ask & plan", "approve · refine in words", cyan},
		{468, "Sub-agents", "search & read in parallel", blue},
		{764, "Fact-check", "claims vs. read pages", yellow},
		{1044, "Pi answers", "cited report", green},
	} {
		c.text(p.x, 146, p.name, style{size: 21, weight: 700, hue: p.hue, anchor: "middle"})
		c.text(p.x, 171, p.detail, style{size: 14.5, hue: dim, anchor: "middle"})
	}
}

func (c *canvas) piAskCard() {
	c.printf(`<rect x="56" y="224" width="212" height="220" rx="10" fill="%s" stroke="%s" stroke-width="1.8"/>`+"\n",
		ink(cyan, 0.12), ink(cyan, lineInk))
	c.printf(`<rect x="72" y="242" width="180" height="38" rx="6" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		palette[bg], ink(cyan, 0.4))
	c.text(86, 267, "› /research ...", style{size: 15, weight: 600, hue: fg})

	for _, r := range []struct {
		y, w int
		h    hue
	}{
		{310, 122, cyan},
		{334, 104, blue},
		{358, 114, teal},
	} {
		c.printf(`<rect x="80" y="%d" width="10" height="10" rx="3" fill="%s"/>`+"\n", r.y-6, ink(r.h, 0.75))
		c.fill(98, r.y-5, r.w, 8, 3, rule)
	}
	c.printf(`<line x1="72" y1="384" x2="252" y2="384" stroke="%s" stroke-width="1"/>`+"\n", ink(cyan, 0.3))
	c.printf(`<rect x="82" y="398" width="22" height="22" rx="5" fill="%s" stroke="%s" stroke-width="1.5"/>`+"\n",
		ink(cyan, 0.22), ink(cyan, 0.75))
	c.printf(`<path d="M88,409 l3.5,3.5 l6.5,-7.5" fill="none" stroke="%s" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		palette[cyan])
	c.text(114, 415, "approve plan", style{size: 14.5, weight: 600, hue: cyan})
}

func (c *canvas) piFlow() {
	// Focal subtle band behind Fact-check.
	c.printf(`<rect x="650" y="198" width="228" height="272" rx="12" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		rgba(yellow, 0.05), ink(yellow, 0.28))

	for _, th := range piThreads {
		c.curve(268, 334, 344, th.y, th.hue, 3.8, "")
		c.line(344, th.y, 584, th.y, th.hue, 3.8)
		c.pages(556, th.y-10, th.pages, 22, th.hue)
		c.printf(`<line x1="584" y1="%d" x2="682" y2="%d" stroke="%s" stroke-width="2.2"/>`+"\n", th.y, th.y, ink(dim, 0.45))
	}
}

func (c *canvas) piGate() {
	c.line(piGateX, 222, piGateX, 446, yellow, 2.8)

	rows := []struct {
		y      int
		v      verdict
		label  string
		weight int
	}{
		{258, supported, "supported", 700},
		{334, partial, "partial", 600},
		{410, contradicted, "contradicted", 600},
	}
	for _, r := range rows {
		c.gate(piGateX, r.y, 18, r.v.hue(), r.v)
		c.text(piGateX+30, r.y+6, r.label, style{size: 15.5, weight: r.weight, hue: r.v.hue()})
	}

	// Only supported claims flow out of the gate into the cited report.
	c.printf(`<path d="M834,258 C886,258 886,306 938,306" fill="none" stroke="%s" stroke-width="4" stroke-linecap="round"/>`+"\n",
		ink(green, 0.68))
	c.printf(`<path d="M931,301 L938,306 L931,311" fill="none" stroke="%s" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		ink(green, 0.88))
}

func (c *canvas) piReport() {
	c.printf(`<rect x="944" y="224" width="200" height="220" rx="10" fill="%s" stroke="%s" stroke-width="1.8"/>`+"\n",
		ink(green, 0.14), ink(green, lineInk))
	for i, w := range []int{96, 74, 88} {
		y := 266 + i*40
		c.fill(966, y-6, w, 10, 3, rule)
		c.text(1122, y+4, fmt.Sprintf("[%d]", i+1), style{size: 16, weight: 700, hue: green, anchor: "end"})
	}
	c.printf(`<line x1="966" y1="382" x2="1122" y2="382" stroke="%s" stroke-width="1"/>`+"\n", ink(green, 0.3))
	c.text(1044, 410, ".md · .pdf · .json", style{size: 14, hue: dim, anchor: "middle"})
}

func (c *canvas) piKB() {
	c.path(fmt.Sprintf("M1044,444 V%d Q1044,%d 1024,%d H182 Q162,%d 162,%d V452",
		piKBY-20, piKBY, piKBY, piKBY, piKBY-20), pink, 3.2, "")
	c.printf(`<path d="M157,459 L162,452 L167,459" fill="none" stroke="%s" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		ink(pink, 0.78))

	for _, s := range []struct {
		x            int
		name, detail string
	}{
		{468, "revisit pages", "check saved sources live"},
		{764, "research_kb", "offline search of saved runs"},
	} {
		c.stop(s.x, piKBY, 228, 44, s.name, s.detail, style{size: 16.5, weight: 600, hue: fg}, pink, style{size: 14, hue: dim})
	}
}
