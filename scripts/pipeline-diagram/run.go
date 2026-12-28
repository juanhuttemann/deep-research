package main

import (
	"fmt"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// subTopicRange is the planner's sub-topic counts across the depth tiers,
// "1–6" for a deepest tier of 6: the planner chooses as few as the question
// needs, down to one.
func subTopicRange() string {
	hi := 0
	for _, m := range ui.DepthModes {
		hi = max(hi, m.SubTopics)
	}
	return fmt.Sprintf("1–%d sub-topics", hi)
}

// runPhases are the phases as the live frame names them, with the model
// calls each makes before retries: Plan's optional one is the clarifying
// call, Research's the one that names the follow-up searches.
var runPhases = []struct {
	x           int
	name, calls string
	hue         hue
}{
	{32, "Plan", "1–2 calls", cyan},
	{232, "Research", "0–1 call", blue},
	{480, "Analyze", "1 call", magenta},
	{632, "Fact-Check", fmt.Sprintf("up to %d calls", ui.MaxCheckCalls), yellow},
	{828, "Summarize", "1 call", green},
}

var (
	runThreads = []thread{
		{158, cyan, 3},
		{206, magenta, 2},
		{254, teal, 3},
		{302, blue, 2},
	}
	runNames  = []string{"sub-topic 1", "sub-topic 2", "sub-topic 3", "sub-topic n"}
	runClaims = []int{170, 222, 274, 326}
	// What each claim rests on, {thread, claim}; the pictures share it.
	rests = [][2]int{{0, 0}, {1, 0}, {1, 1}, {2, 1}, {2, 2}, {3, 3}}
	// What the fact-check made of each claim.
	verdicts = []verdict{supported, partial, supported, contradicted}
)

const (
	runQuestionY = 252
	runGateX     = 712
	runKBY       = 456
)

var small = style{size: 11.5, hue: dim}

// in is st in another hue, semibold.
func (st style) in(h hue) style { st.hue, st.weight = h, 600; return st }

// at is st anchored at a.
func (st style) at(a string) style { st.anchor = a; return st }

func drawRun() (string, error) {
	c := &canvas{w: 1000, h: 548}
	c.text(32, 38, "DEEP RESEARCH", style{size: 17, weight: 700, hue: cyan})
	c.text(968, 38, "terminal · browser · Pi · agent skill", style{size: 12.5, hue: dim, anchor: "end"})
	c.line(0, 60, c.w, 60, rule, 1)
	for _, p := range runPhases {
		c.text(p.x, 94, p.name, style{size: 17, weight: 700, hue: p.hue})
		c.text(p.x, 113, p.calls, small)
	}
	c.runResearch()
	c.runKB()
	c.runCheck()
	c.runReport()
	c.runKey()
	return c.svg("drsh-run", "How a deep-research run works",
		"A question is split into sub-topics, each a thread of pages read in parallel; the threads become claims, "+
			"the fact-check judges them against the pages, and only supported claims back the Answer section of the cited report. "+
			"Saved runs form a knowledge base whose pages a later run can read again.")
}

func (c *canvas) runResearch() {
	for i, th := range runThreads {
		c.curve(150, runQuestionY, 236, th.y, th.hue, 3, "")
		c.line(236, th.y, 450, th.y, th.hue, 3)
		c.text(240, th.y-11, runNames[i], style{size: 12, weight: 600, hue: th.hue})
		c.pages(444, th.y-7, th.pages, 14, th.hue)
	}
	c.text(240, 354, fmt.Sprintf("follow-ups: up to %d more", ui.MaxFollowUps), style{size: 12, weight: 600, hue: blue})
	for _, r := range rests {
		th := runThreads[r[0]]
		c.curve(450, th.y, 548, runClaims[r[1]], th.hue, 3, "")
	}
	c.path("M418,304 C440,306 420,350 448,350", blue, 3, "5 4")
	c.curve(448, 350, 548, runClaims[3], blue, 3, "5 4")

	c.box(32, runQuestionY-32, 118, 64, 6, cyan, 1.5)
	prompt := style{size: 12.5, weight: 600, hue: fg}
	c.text(44, runQuestionY-8, "$ drsh -p", prompt)
	c.text(44, runQuestionY+13, `"question"`, prompt)
	for i, s := range []string{"asks what it", "leaves open,", "then splits into"} {
		c.text(32, runQuestionY+56+16*i, s, small)
	}
	c.text(32, runQuestionY+104, subTopicRange(), small.in(cyan))
	c.text(32, runQuestionY+120, "you can refine it", small)
}

// runKB is the knowledge base's line: from the report, under the run, and
// back into the research as pages read again.
func (c *canvas) runKB() {
	const revisitY = 392
	c.path(fmt.Sprintf("M910,298 V%d M828,%d H300", runKBY-15, runKBY), pink, 2.5, "")
	c.path(fmt.Sprintf("M300,%d H60", runKBY), pink, 3, "2 6")
	c.path(fmt.Sprintf("M300,%d C300,%d 310,%d 340,%d H450 C500,%d 490,%d 548,%d",
		runKBY, revisitY+20, revisitY, revisitY, revisitY, runClaims[2], runClaims[2]), pink, 2.5, "7 5")
	c.pages(444, revisitY-7, 2, 14, pink)
	for _, s := range []struct {
		x, w         int
		name, detail string
	}{
		{106, 148, "drsh kb check", "researched before?"},
		{400, 148, "you pick pages", "--revisit reads them live"},
		{640, 148, "drsh kb search", "offline"},
		{888, 120, "saved runs", "your knowledge base"},
	} {
		c.stop(s.x, runKBY, s.w, 30, s.name, s.detail, style{size: 13, weight: 600, hue: fg}, pink, small)
	}
}

func (c *canvas) runCheck() {
	for _, y := range runClaims {
		c.line(548, y, runGateX, y, dim, 2)
		c.box(541, y-8, 16, 16, 3, magenta, 1.5)
		c.text(566, y-9, "claim", small)
	}
	c.line(runGateX, 140, runGateX, 356, yellow, 2)
	c.text(runGateX, 134, "code keeps what passed", small.at("middle"))
	for i, y := range runClaims {
		if verdicts[i] == supported {
			c.curve(runGateX+12, y, 852, 213+9*i, green, 3, "")
		}
		c.gate(runGateX, y, 13, verdicts[i].hue(), verdicts[i])
	}
	c.text(runGateX+24, runClaims[0]-8, "supported", small.in(green))
	c.text(runGateX+24, runClaims[1]+14, "partial", small.in(yellow))
	c.text(runGateX+24, runClaims[3]+1, "contradicted", small.in(red))

	// The repair pass: back from the gate to what goes into it.
	const x, y = 634, 378
	c.path(fmt.Sprintf("M%d,356 V%d Q%d,%d %d,%d H%d Q%d,%d %d,%d V%d",
		runGateX, y-10, runGateX, y, runGateX-10, y, x+10, x, y, x, y-10, runClaims[3]+16), yellow, 2, "5 4")
	c.printf(`<path d="M%d,%d l6,12 h-12 z" fill="%s"/>`+"\n", x, runClaims[3]+5, ink(yellow, lineInk))
	c.text(runGateX-4, 398, "a blocked statement gets", small.at("middle"))
	c.text(runGateX-4, 413, "one rewrite, 0–2 calls", small.at("middle"))
}

func (c *canvas) runReport() {
	c.box(852, 166, 116, 132, 6, green, 1.5)
	for i, w := range []int{62, 48, 58} {
		y := 192 + i*24
		c.fill(866, y-4, w, 7, 2, rule)
		c.text(954, y+4, fmt.Sprintf("[%d]", i+1), small.in(green).at("end"))
	}
	c.text(866, 272, "cited report", small.in(fg))
	c.text(866, 288, ".md .pdf .json", style{size: 10.5, hue: dim})
}

func (c *canvas) runKey() {
	y := c.h - 14
	key := style{size: 11, hue: dim}
	c.pages(41, y+1, 1, 12, dim)
	c.text(48, y, "page read", key)
	c.box(124, y-8, 8, 8, 2, dim, 1.5)
	c.text(139, y, "claim", key)
	c.text(190, y, "calls = usual model calls", key)
	c.text(968, y, "instant depth: one search, one answer, marked unchecked", key.at("end"))
}
