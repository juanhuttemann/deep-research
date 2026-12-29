package main

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"strings"
	"time"
)

const (
	evalTestURL       = "/examples/fact-check-test/"
	evalTestMDURL     = "/examples/fact-check-test.md"
	evalTestNavLabel  = "20-run test"
	evalTestTitle     = "20-run fact-check test: 0 real catches, 17 false alarms"
	evalTestHeadTitle = "20-run fact-check test: 0 real catches, 17 false alarms"
	evalTestDesc      = "Every question, flagged item, label and run JSON from 20 public drsh runs: 0 real catches, 7 minor catches, 4 unclear and 17 false alarms."
	evalTestPublished = "2026-12-28T12:00:00-03:00"
	evalTestModified  = "2026-12-28"
)

type evalRunMeta struct {
	id, batch, file, drshVersion, settings string
}

var evalRuns = []evalRunMeta{
	{"B1-Q1", "Batch 1", "b1-q01.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q2", "Batch 1", "b1-q02.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q3", "Batch 1", "b1-q03.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q4", "Batch 1", "b1-q04.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q5", "Batch 1", "b1-q05.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q6", "Batch 1", "b1-q06.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q7", "Batch 1", "b1-q07.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q8", "Batch 1", "b1-q08.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q9", "Batch 1", "b1-q09.json", "0.87.0", "--mode standard --clarify=off"},
	{"B1-Q10", "Batch 1", "b1-q10.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q1", "Batch 2", "b2-q01.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q2", "Batch 2", "b2-q02.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q3", "Batch 2", "b2-q03.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q4", "Batch 2", "b2-q04.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q5", "Batch 2", "b2-q05.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q6", "Batch 2", "b2-q06.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q7", "Batch 2", "b2-q07.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q8", "Batch 2", "b2-q08.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q9", "Batch 2", "b2-q09.json", "0.87.0", "--mode standard --clarify=off"},
	{"B2-Q10", "Batch 2", "b2-q10.json", "0.87.0", "--mode standard --clarify=off"},
}

type evalLabel string

const (
	labelReal    evalLabel = "Real catch"
	labelMinor   evalLabel = "Minor catch"
	labelUnclear evalLabel = "Unclear"
	labelFalse   evalLabel = "False alarm"
)

type evalItem struct {
	runID, kind, itemID string // kind is "claim" or "conclusion"
	label               evalLabel
	reason              string
}

// evalItems lists every non-supported claim and blocked conclusion across both
// batches. Labels were drafted with AI help and approved by the author. Every
// total on the page is computed from this slice.
var evalItems = []evalItem{
	// Batch 1 (10 items)
	{"B1-Q1", "claim", "c2", labelFalse, "Downgraded in code (quote_not_located) because a scraper newline before a closing quotation mark after a Markdown link left a stray space before the quote."},
	{"B1-Q1", "claim", "c11", labelFalse, "The fetched NYSBA article and Martinez paper state that February takers are mostly repeaters; the claim lost its source URL and the passage was outside the checker excerpt."},
	{"B1-Q1", "claim", "c12", labelMinor, "The paper endorses first-timers as more accurate and compares against passers, without calling passers the most accurate comparison; did not change the answer."},
	{"B1-Q1", "conclusion", "k2", labelFalse, "Blocked over omitted cited-claim detail and wording even though the run already supported the underlying figures; rewrite kept the core finding."},
	{"B1-Q4", "claim", "c17", labelMinor, "Internal inconsistency inside GitHub's own blog post (202 in intro vs. 243 in methodology), and claim c20 already recorded 243; did not affect the 55% question."},
	{"B1-Q4", "conclusion", "k2", labelMinor, "Blocked the unbacked superlative \"closest to real work\" in Answer, while \"The closest evidence\" stayed in the report body prose."},
	{"B1-Q6", "conclusion", "k3", labelMinor, "Blocked for omitting the narrow caveat about very old unsupported Go versions; did not change the answer."},
	{"B1-Q7", "claim", "c2", labelFalse, "Downgraded in code (quote_not_located) because quote matching did not ignore inline HTML markup (Microsoft<sup>®</sup> vs. Microsoft®)."},
	{"B1-Q7", "conclusion", "k1", labelFalse, "Blocked downstream of c2's quote_not_located failure; rewrite dropped Microsoft's 2006–2018 years for \"over 12 years\"."},
	{"B1-Q10", "conclusion", "k2", labelFalse, "Factually true; blocked only because k2 cited c4 and c7 without also citing c1, which was already supported in the same run."},
	// Batch 2 (18 items)
	{"B2-Q1", "claim", "c1", labelFalse, "Downgraded in code (quote_not_located) because an exact quote immediately followed a Markdown image with no space, gluing the image alt text onto \"26 October 2015\"."},
	{"B2-Q1", "claim", "c2", labelFalse, "Treated WHO/IARC's \"18% increase\" and \"relative risk of about 1.18\" as different figures rather than mathematically equivalent expressions."},
	{"B2-Q1", "claim", "c5", labelUnclear, "Hong Kong CFS states the global-concern sentence right after quoting IARC on individual risk; attributing that second sentence directly to IARC is ambiguous in the fetched page."},
	{"B2-Q1", "conclusion", "k1", labelFalse, "Blocked because c2 was marked partial; the rewrite dropped IARC/WHO's 18% finding and attributed 18% only to \"A secondary commentary\"."},
	{"B2-Q1", "conclusion", "k3", labelUnclear, "Blocked downstream of c5's unclear IARC attribution and left without a revision."},
	{"B2-Q2", "claim", "c1", labelFalse, "The 2018 Lancet paper's title was in the fetched page-title metadata rather than the truncated snippet body."},
	{"B2-Q2", "claim", "c2", labelFalse, "The accompanying Lancet title (\"No level of alcohol consumption improves health\") was in page-title metadata rather than the snippet body."},
	{"B2-Q2", "claim", "c12", labelFalse, "The 2022 Lancet paper's title was in page-title metadata rather than the snippet body."},
	{"B2-Q2", "claim", "c14", labelUnclear, "The 2022 Lancet snippet cuts off mid-sentence before stating the 2018 paper's exact zero-consumption wording."},
	{"B2-Q2", "claim", "c19", labelFalse, "Cross-source sweep marked the claim contradicted for \"absent\" text even though the saved WHO Europe page contains the \"around half\" passage verbatim outside the sweep excerpt."},
	{"B2-Q2", "conclusion", "k1", labelFalse, "Blocked downstream of the false-alarm metadata rejection on c2; rewrite dropped the Lancet title."},
	{"B2-Q2", "conclusion", "k3", labelFalse, "Factually true; blocked only because k3 cited c11 and c15 without citing c17, which was already supported in the same run."},
	{"B2-Q3", "claim", "c2", labelMinor, "Caught the analyzer misreading a Medium article's superuser_reserved_connections (3) as max_connections, though c1 already had PostgreSQL 17's true default of 100."},
	{"B2-Q5", "claim", "c8", labelMinor, "Caught that Node.js v22.12.0 suppresses the require(esm) experimental warning under node_modules; accurate detail, but did not change which versions enabled the features by default."},
	{"B2-Q8", "claim", "c7", labelUnclear, "SQLite's compile.html literally says \"always\" while foreignkeys.html notes it has no effect inside a multi-statement transaction."},
	{"B2-Q8", "conclusion", "k2", labelFalse, "Blocked downstream of c7 even though c4 and c6 already supported SQLite's default-off foreign key enforcement."},
	{"B2-Q8", "conclusion", "k4", labelFalse, "The rewrite of k2 was also blocked for omitting \"compiled with foreign key support\", removing foreign-key enforcement from Answer completely."},
	{"B2-Q10", "conclusion", "k3", labelMinor, "Blocked the unentailed negative claim that \"no standalone 2026 share is stated\" in Electricity 2024; dropping that clause did not change the 2026 figures in Answer."},
}

type evalCounts struct {
	runs, total, real, minor, unclear, falseAlarms int
}

func computeEvalCounts() evalCounts {
	c := evalCounts{runs: len(evalRuns), total: len(evalItems)}
	for _, it := range evalItems {
		switch it.label {
		case labelReal:
			c.real++
		case labelMinor:
			c.minor++
		case labelUnclear:
			c.unclear++
		case labelFalse:
			c.falseAlarms++
		}
	}
	return c
}

func roundPct(num, den int) int {
	if den == 0 {
		return 0
	}
	return int(math.Round(float64(num) * 100 / float64(den)))
}

type evalRunData struct {
	meta   evalRunMeta
	sample sample
	report string
	claims map[string]sampleClaim
	verds  map[string]verdict
}

func loadEvalRuns() (map[string]evalRunData, error) {
	out := make(map[string]evalRunData, len(evalRuns))
	for _, m := range evalRuns {
		var raw struct {
			sample
			Report string `json:"report"`
		}
		if err := json.Unmarshal([]byte(read("site/eval/runs/"+m.file)), &raw); err != nil {
			return nil, fmt.Errorf("%s: %w", m.file, err)
		}
		claims := make(map[string]sampleClaim, len(raw.Analysis.Claims))
		for _, c := range raw.Analysis.Claims {
			claims[c.ID] = c
		}
		verds := make(map[string]verdict, len(raw.Check.Verdicts))
		for _, v := range raw.Check.Verdicts {
			verds[v.ID] = v
		}
		out[m.id] = evalRunData{meta: m, sample: raw.sample, report: raw.Report, claims: claims, verds: verds}
	}
	return out, nil
}

func reportAnswer(report string) string {
	_, tail, ok := strings.Cut(report, "## Answer")
	if !ok {
		return ""
	}
	ans, _, _ := strings.Cut(tail, "\n## ")
	return strings.TrimSpace(ans)
}

func conclusionIndex(id string) int {
	var n int
	if _, err := fmt.Sscanf(id, "k%d", &n); err != nil || n < 1 {
		return -1
	}
	return n - 1
}

func evalTestJSONLD() string {
	pageURL := origin + evalTestURL
	doc := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Article",
		"headline":    evalTestTitle,
		"description": evalTestDesc,
		"url":         pageURL,
		"mainEntityOfPage": map[string]string{
			"@type": "WebPage",
			"@id":   pageURL,
		},
		"author": map[string]string{
			"@type": "Person",
			"name":  "Juan Huttemann",
			"url":   "https://github.com/juanhuttemann",
		},
		"image":         origin + "/og.png",
		"datePublished": evalTestPublished,
		"dateModified":  evalTestModified,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		fail(err)
	}
	return `<script type="application/ld+json">` + string(b) + "</script>\n"
}

func renderWorseCases(runs map[string]evalRunData) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<h2 id="made-worse">Where checking made the answer worse</h2>`)
	b.WriteString(`<p>Across all 20 runs, no flag prevented a wrong answer. In at least four runs (B1-Q7, B2-Q1, B2-Q2 and B2-Q8), blocking conclusions removed or weakened correct facts in <code>Answer</code>. The SQLite and IARC runs are the two clearest examples:</p>`)

	// SQLite (B2-Q8)
	sq := runs["B2-Q8"]
	k2 := sq.sample.Analysis.Conclusions[1]
	k4 := sq.sample.Analysis.Conclusions[3]
	fmt.Fprintf(&b, `<h3>SQLite defaults (<a href="/eval/runs/b2-q08.json">B2-Q8 JSON</a>)</h3>
<p><strong>Question:</strong> %s</p>
<p><strong>Drafted conclusion (<code>k2</code>):</strong> %s</p>
<p><strong>What drsh did:</strong> blocked <code>k2</code> because <code>c7</code> was marked <code>partial</code>, rewrote it as <code>k4</code> (<em>%s</em>), and then blocked <code>k4</code> too because it omitted the phrase &ldquo;compiled with foreign key support&rdquo;. No further revision ran.</p>
<p><strong>Final <code>Answer</code> in the saved report:</strong></p>%s
<p><strong>Effect:</strong> one of the three defaults the question explicitly asked about (foreign key enforcement) disappeared from <code>Answer</code>, leaving only a generic unresolved notice.</p>`,
		esc(sq.sample.Question), esc(k2.Statement), esc(k4.Statement), render(reportAnswer(sq.report)))

	// IARC (B2-Q1)
	ia := runs["B2-Q1"]
	ik1 := ia.sample.Analysis.Conclusions[0]
	ik4 := ia.sample.Analysis.Conclusions[3]
	fmt.Fprintf(&b, `<h3>IARC processed meat risk (<a href="/eval/runs/b2-q01.json">B2-Q1 JSON</a>)</h3>
<p><strong>Question:</strong> %s</p>
<p><strong>Drafted conclusion (<code>k1</code>):</strong> %s</p>
<p><strong>What drsh did:</strong> marked <code>c2</code> <code>partial</code> because WHO/IARC said &ldquo;18%%&rdquo; while a secondary commentary wrote the equivalent &ldquo;RR of 1.18&rdquo;, blocked <code>k1</code>, and rewrote it as <code>k4</code> (<em>%s</em>).</p>
<p><strong>Final <code>Answer</code> in the saved report:</strong></p>%s
<p><strong>Effect:</strong> <code>Answer</code> lost the attribution of the 18%% figure to the 2015 IARC/WHO evaluation and credited it only to &ldquo;A secondary commentary&rdquo;.</p>`,
		esc(ia.sample.Question), esc(ik1.Statement), esc(ik4.Statement), render(reportAnswer(ia.report)))

	return b.String()
}

func renderRunTable(runs map[string]evalRunData) string {
	esc := html.EscapeString
	flaggedByRun := map[string]int{}
	for _, it := range evalItems {
		flaggedByRun[it.runID]++
	}
	var b strings.Builder
	b.WriteString(`<h2 id="runs">All 20 runs</h2>`)
	b.WriteString(`<p>Every run used <code>drsh 0.87.0</code>, <code>deepseek/deepseek-v4.1-flash-1214</code>, and <code>--mode standard --clarify=off</code>. Each question was run once; nothing was rerun for a better outcome. Full scraped page text (<code>pages</code>) was removed from the published run JSONs below; URLs, titles, verdicts and short quotes are kept.</p>`)
	b.WriteString(`<table><thead><tr><th>Run</th><th>Date</th><th>Question</th><th>Claims</th><th>Flagged</th><th>JSON</th></tr></thead><tbody>`)
	for _, m := range evalRuns {
		r := runs[m.id]
		fmt.Fprintf(&b, `<tr><td>%s (%s)</td><td>%s</td><td>%s</td><td>%d</td><td>%d</td><td><a href="/eval/runs/%s" download>%s</a></td></tr>`,
			esc(m.id), esc(m.batch), r.sample.Timestamp.Format(time.DateOnly), esc(r.sample.Question),
			len(r.sample.Analysis.Claims), flaggedByRun[m.id], esc(m.file), esc(m.file))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func renderFlaggedTable(runs map[string]evalRunData) (string, error) {
	esc := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<h2 id="items">All %d flagged items</h2>`, len(evalItems))
	b.WriteString(`<p>Every non-<code>supported</code> claim and every blocked conclusion across the 20 runs. Labels were drafted with AI help and approved by the author.</p>`)
	b.WriteString(`<table><thead><tr><th>#</th><th>Run</th><th>Item</th><th>Verdict / action</th><th>Label</th><th>Reason</th></tr></thead><tbody>`)
	for i, it := range evalItems {
		r := runs[it.runID]
		text, action, err := evalItemDetail(r, it)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, `<tr><td>%d</td><td><a href="/eval/runs/%s" download>%s</a></td><td><code>%s</code>: %s</td><td>%s</td><td><strong>%s</strong></td><td>%s</td></tr>`,
			i+1, esc(r.meta.file), esc(it.runID), esc(it.itemID), esc(text), esc(action), esc(string(it.label)), esc(it.reason))
	}
	b.WriteString(`</tbody></table>`)
	return b.String(), nil
}

func evalItemDetail(r evalRunData, it evalItem) (string, string, error) {
	if it.kind == "claim" {
		return claimDetail(r, it)
	}
	return conclusionDetail(r, it)
}

func claimDetail(r evalRunData, it evalItem) (string, string, error) {
	cl, ok := r.claims[it.itemID]
	if !ok || cl.Claim == "" {
		return "", "", fmt.Errorf("%s %s: missing claim", it.runID, it.itemID)
	}
	v := r.verds[it.itemID]
	status := cl.Status
	switch {
	case status == "" && v.Status == "":
		return "", "", fmt.Errorf("%s %s: missing claim status and verdict", it.runID, it.itemID)
	case status == "":
		status = v.Status
	case status == "insufficient" && strings.HasPrefix(cl.Note, "quote_not_located"):
		status = "insufficient (quote_not_located)"
	case status == "unsourced" && v.Status != "" && v.Status != "supported":
		status = "unsourced (checker: " + v.Status + ")"
	}
	return cl.Claim, status, nil
}

func conclusionDetail(r evalRunData, it evalItem) (string, string, error) {
	idx := conclusionIndex(it.itemID)
	if idx < 0 || idx >= len(r.sample.Analysis.Conclusions) {
		return "", "", fmt.Errorf("%s %s: invalid conclusion index", it.runID, it.itemID)
	}
	c := r.sample.Analysis.Conclusions[idx]
	if c.Blocked == "" {
		return "", "", fmt.Errorf("%s %s: conclusion was not blocked", it.runID, it.itemID)
	}
	action := "blocked"
	if rev := r.sample.revision(idx); rev != "" {
		action = "blocked (rewritten)"
	}
	return c.Statement, action, nil
}

func buildEvalTest(home string) error {
	runs, err := loadEvalRuns()
	if err != nil {
		return err
	}
	flaggedHTML, err := renderFlaggedTable(runs)
	if err != nil {
		return err
	}
	c := computeEvalCounts()
	falsePct := roundPct(c.falseAlarms, c.total)
	decided := c.total - c.unclear
	falseDecidedPct := roundPct(c.falseAlarms, decided)

	var body strings.Builder
	fmt.Fprintf(&body, `<div class="tag">FACT-CHECK EVALUATION · 20 LIVE RUNS · DRSH 0.87.0</div>
<h1>%s</h1>
<p><strong>Correction, 28 December 2026:</strong> this site briefly reported 5 real catches and 3 false alarms for the first 10 runs. After a stricter review, none of them met the bar for a real catch.</p>
<p>We ran 20 public questions with <code>drsh 0.87.0</code> on one fixed model (<code>deepseek/deepseek-v4.1-flash-1214</code>, <code>--mode standard --clarify=off</code>) to look for a clear example of the fact-checker preventing a wrong answer. We did not find one. Across all %d runs and %d flagged claims or blocked conclusions, <strong>no flag prevented a wrong answer, and some made answers worse</strong>.</p>
<div class="links"><a href="#totals">Totals ↓</a><a href="#made-worse">Made worse ↓</a><a href="#runs">All 20 runs ↓</a><a href="#items">All %d flagged items ↓</a><a href="/examples/copilot-55-percent/">What it missed →</a></div>
<h2 id="totals">Totals</h2>
<table><thead><tr><th>Metric</th><th>Count</th><th>Notes</th></tr></thead><tbody>
<tr><td>Questions run</td><td>%d</td><td>10 in Batch 1 (2026-12-27) + 10 in Batch 2 (2026-12-28, committed locally at 00:48:35, 38 seconds before the first run started (UTC-3))</td></tr>
<tr><td>Flagged items reviewed</td><td>%d</td><td>Every non-<code>supported</code> claim and blocked conclusion across the 20 runs</td></tr>
<tr><td><strong>Real catches</strong></td><td><strong>%d</strong></td><td>Must catch a clear source error that would have made the answer wrong, with the final report accurate against full primary sources</td></tr>
<tr><td>Minor catches</td><td>%d</td><td>Checker was right on a detail, caveat, or phrasing, without changing the answer</td></tr>
<tr><td>Unclear</td><td>%d</td><td>Ambiguous attribution or truncated source text</td></tr>
<tr><td><strong>False alarms</strong></td><td><strong>%d</strong></td><td><strong>%d/%d (%d%%) of all flagged items</strong>; %d/%d (%d%%) excluding unclear</td></tr>
</tbody></table>
<p>This is a small 20-question sample on one model, not a general accuracy rate. Every count above is computed directly from the %d-item list below. Contrast these live runs with the <a href="/docs/evaluation/#results-fact-checker-replay-30-frozen-cases">30-case frozen checker replay</a>, where the same model scored 0/51 false accepts and 0/162 false rejects: live runs exposed false alarms and quote/excerpt bugs that the frozen set did not catch. Also see <a href="/examples/copilot-55-percent/">What the fact-check missed</a> for a run whose claims matched its fetched pages while missing the primary paper.</p>
<h2>How this test was run</h2>
<p>Batch 1 tested 10 public questions with commonly misquoted figures on 2026-12-27. After none met the five-rule bar for a real catch, we <a href="https://github.com/juanhuttemann/deep-research/blob/main/site/eval/fact-check-batch-2-questions.md">committed 10 more public questions</a> locally at 00:48:35, 38 seconds before the first run started (UTC-3) on 2026-12-28. Each question was run once with <code>OPENAI_MODEL=deepseek/deepseek-v4.1-flash-1214 drsh --mode standard --clarify=off --silent -p "&lt;question&gt;"</code>. No run was repeated for a cleaner result. Full scraped page text (<code>pages</code>) was removed from the published run JSONs; URLs, titles, verdicts and short quotes are kept. Labels were drafted with AI help and approved by the author.</p>
<p>To count as a <strong>real catch</strong>, all five rules had to hold: (1) the model wrote something its source clearly contradicted or did not support (not an inconsistency inside the source itself); (2) without the check, the answer would have been wrong or misleading; (3) the run did not already hold the right fact in another supported claim; (4) the final Answer and report body were free of the mistake; and (5) the rest of the report held up against the full primary sources, not just summary pages.</p>
%s
%s
%s`,
		html.EscapeString(evalTestTitle), c.runs, c.total, c.total,
		c.runs, c.total, c.real, c.minor, c.unclear,
		c.falseAlarms, c.falseAlarms, c.total, falsePct, c.falseAlarms, decided, falseDecidedPct,
		c.total,
		renderWorseCases(runs), renderRunTable(runs), flaggedHTML)

	if err := write(strings.TrimPrefix(evalTestMDURL, "/"), renderEvalTestMarkdown(runs, c)); err != nil {
		return err
	}
	return pageWith(home, evalTestURL, evalTestHeadTitle, evalTestDesc, "", evalTestJSONLD(), body.String())
}

func renderEvalTestMarkdown(runs map[string]evalRunData, c evalCounts) string {
	var b strings.Builder
	decided := c.total - c.unclear
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", evalTestTitle, evalTestDesc)
	fmt.Fprintf(&b, "## Totals\n\n- Questions run: %d (drsh 0.87.0, `deepseek/deepseek-v4.1-flash-1214`, `--mode standard --clarify=off`)\n", c.runs)
	fmt.Fprintf(&b, "- Flagged items reviewed: %d\n- Real catches: %d\n- Minor catches: %d\n- Unclear: %d\n- False alarms: %d/%d (%d%% all; %d/%d, %d%% excluding unclear)\n\n",
		c.total, c.real, c.minor, c.unclear, c.falseAlarms, c.total, roundPct(c.falseAlarms, c.total), c.falseAlarms, decided, roundPct(c.falseAlarms, decided))
	b.WriteString("## All 20 runs\n\n| Run | Date | Question | Claims | JSON |\n| --- | --- | --- | --- | --- |\n")
	for _, m := range evalRuns {
		r := runs[m.id]
		fmt.Fprintf(&b, "| %s (%s) | %s | %s | %d | %s/eval/runs/%s |\n",
			m.id, m.batch, r.sample.Timestamp.Format(time.DateOnly), strings.ReplaceAll(r.sample.Question, "|", "\\|"), len(r.sample.Analysis.Claims), origin, m.file)
	}
	b.WriteString("\n## Flagged items\n\n| # | Run | Item | Label | Reason |\n| --- | --- | --- | --- | --- |\n")
	for i, it := range evalItems {
		fmt.Fprintf(&b, "| %d | %s | `%s` | %s | %s |\n", i+1, it.runID, it.itemID, it.label, strings.ReplaceAll(it.reason, "|", "\\|"))
	}
	return b.String()
}
