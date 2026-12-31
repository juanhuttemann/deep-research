package main

import (
	"fmt"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// subTopicRange is the planner's sub-topic counts across the depth tiers,
// "1–6 sub-topics" for a deepest tier of 6: the planner chooses as few as the
// question needs, down to one.
func subTopicRange() string {
	hi := 0
	for _, m := range ui.DepthModes {
		hi = max(hi, m.SubTopics)
	}
	return fmt.Sprintf("1–%d sub-topics", hi)
}

var runThreads = []thread{
	{254, cyan, 3},
	{330, blue, 3},
	{406, teal, 2},
}

const (
	runGateX = 700
	runKBY   = 552
)

// at is st anchored at a.
func (st style) at(a string) style { st.anchor = a; return st }

func drawRun() (string, error) {
	c := &canvas{w: 1200, h: 675}
	c.runHeader()
	c.runPlanCard()
	c.runResearch()
	c.runCheck()
	c.runReport()
	c.runKB()
	c.text(56, 652, "instant depth: 1 search, 1 answer, marked unchecked", style{size: 13, hue: dim})
	c.text(1144, 652, "blocked statements get 1 rewrite", style{size: 13, hue: dim, anchor: "end"})
	return c.svg("drsh-run", "How a drsh deep research run works",
		"Four stages: plan splits the question into sub-topics you can refine, parallel research reads pages with follow-ups and extracts claims, "+
			"a focal fact-check gate judges claims against read pages so only supported claims back the cited Markdown, PDF and JSON report, "+
			"and saved runs form an offline knowledge base whose pages can be revisited live.")
}

func (c *canvas) runHeader() {
	title := style{size: 34, weight: 700, hue: cyan}
	c.text(56, 60, "drsh", title)
	title.hue = fg
	c.text(156, 60, "deep research", title)
	c.text(1144, 58, "terminal · browser · Pi · MCP · skill", style{size: 15.5, hue: dim, anchor: "end"})
	c.line(0, 92, c.w, 92, rule, 1.5)

	for _, p := range []struct {
		x            int
		name, detail string
		hue          hue
	}{
		{162, "Plan", subTopicRange() + " · 1–2 calls", cyan},
		{468, "Research", fmt.Sprintf("parallel reads · +%d follow-ups", ui.MaxFollowUps), blue},
		{764, "Fact-check", fmt.Sprintf("claims vs. pages · up to %d calls", ui.MaxCheckCalls), yellow},
		{1044, "Report", "cited answer · 1 call", green},
	} {
		c.text(p.x, 144, p.name, style{size: 21, weight: 700, hue: p.hue, anchor: "middle"})
		c.text(p.x, 169, p.detail, style{size: 13.5, hue: dim, anchor: "middle"})
	}
}

func (c *canvas) runPlanCard() {
	c.printf(`<rect x="56" y="220" width="212" height="220" rx="10" fill="%s" stroke="%s" stroke-width="1.8"/>`+"\n",
		ink(cyan, 0.12), ink(cyan, lineInk))
	c.printf(`<rect x="72" y="238" width="180" height="52" rx="6" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		palette[bg], ink(cyan, 0.4))
	c.text(84, 260, "$ drsh -p", style{size: 14.5, weight: 600, hue: fg})
	c.text(84, 280, `"question"`, style{size: 14.5, weight: 600, hue: cyan})

	for _, r := range []struct {
		y, w int
		h    hue
	}{
		{318, 122, cyan},
		{342, 104, blue},
		{366, 114, teal},
	} {
		c.printf(`<rect x="80" y="%d" width="10" height="10" rx="3" fill="%s"/>`+"\n", r.y-6, ink(r.h, 0.75))
		c.fill(98, r.y-5, r.w, 8, 3, rule)
	}
	c.printf(`<line x1="72" y1="390" x2="252" y2="390" stroke="%s" stroke-width="1"/>`+"\n", ink(cyan, 0.3))
	c.text(162, 417, "clarify · refine plan", style{size: 13.5, weight: 600, hue: cyan, anchor: "middle"})
}

func (c *canvas) runResearch() {
	// Focal subtle band behind Fact-check.
	c.printf(`<rect x="650" y="196" width="228" height="272" rx="12" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		rgba(yellow, 0.05), ink(yellow, 0.28))

	for _, th := range runThreads {
		c.curve(268, 330, 344, th.y, th.hue, 3.8, "")
		c.line(344, th.y, 584, th.y, th.hue, 3.8)
		c.pages(556, th.y-10, th.pages, 22, th.hue)
		c.printf(`<line x1="584" y1="%d" x2="682" y2="%d" stroke="%s" stroke-width="2.2"/>`+"\n", th.y, th.y, ink(dim, 0.45))
	}
	c.text(468, 452, "analyze (1 call) → extract claims", style{size: 13, hue: dim, anchor: "middle"})
}

func (c *canvas) runCheck() {
	c.line(runGateX, 218, runGateX, 442, yellow, 2.8)

	rows := []struct {
		y      int
		v      verdict
		label  string
		weight int
	}{
		{254, supported, "supported", 700},
		{330, partial, "partial", 600},
		{406, contradicted, "contradicted", 600},
	}
	for _, r := range rows {
		c.gate(runGateX, r.y, 18, r.v.hue(), r.v)
		c.text(runGateX+30, r.y+6, r.label, style{size: 15.5, weight: r.weight, hue: r.v.hue()})
	}

	// Only supported claims flow out of the gate into the cited report.
	c.printf(`<path d="M834,254 C886,254 886,302 938,302" fill="none" stroke="%s" stroke-width="4" stroke-linecap="round"/>`+"\n",
		ink(green, 0.68))
	c.printf(`<path d="M931,297 L938,302 L931,307" fill="none" stroke="%s" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		ink(green, 0.88))
}

func (c *canvas) runReport() {
	c.printf(`<rect x="944" y="220" width="200" height="220" rx="10" fill="%s" stroke="%s" stroke-width="1.8"/>`+"\n",
		ink(green, 0.14), ink(green, lineInk))
	for i, w := range []int{96, 74, 88} {
		y := 262 + i*40
		c.fill(966, y-6, w, 10, 3, rule)
		c.text(1122, y+4, fmt.Sprintf("[%d]", i+1), style{size: 16, weight: 700, hue: green, anchor: "end"})
	}
	c.printf(`<line x1="966" y1="378" x2="1122" y2="378" stroke="%s" stroke-width="1"/>`+"\n", ink(green, 0.3))
	c.text(1044, 406, ".md · .pdf · .json", style{size: 14, hue: dim, anchor: "middle"})
}

func (c *canvas) runKB() {
	c.path(fmt.Sprintf("M1044,440 V%d Q1044,%d 1024,%d H182 Q162,%d 162,%d V448",
		runKBY-20, runKBY, runKBY, runKBY, runKBY-20), pink, 3.2, "")
	c.printf(`<path d="M157,455 L162,448 L167,455" fill="none" stroke="%s" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>`+"\n",
		ink(pink, 0.78))

	for _, s := range []struct {
		x            int
		name, detail string
	}{
		{468, "--revisit", "reread saved pages live"},
		{764, "drsh kb search", "offline knowledge base · kb check"},
	} {
		c.stop(s.x, runKBY, 228, 44, s.name, s.detail, style{size: 16.5, weight: 600, hue: fg}, pink, style{size: 13.5, hue: dim})
	}
}
