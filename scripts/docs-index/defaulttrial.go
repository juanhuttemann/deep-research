package main

import (
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
)

const (
	defaultTrialURL       = "/examples/default-setup-trial/"
	defaultTrialMDURL     = "/examples/default-setup-trial.md"
	defaultTrialNavLabel  = "10-run default trial"
	defaultTrialTitle     = "10-run default-setup trial: 10/10 complete on free defaults"
	defaultTrialHeadTitle = "10-run default-setup trial: 10/10 complete on v0.93.0"
	defaultTrialDesc      = "Ten public drsh v0.93.0 runs on clean defaults (openrouter/free + public web search): 10/10 complete, 140 citations, 64/64 claims supported, full JSONs."
	defaultTrialPublished = "2026-12-29T18:00:00-03:00"
	defaultTrialModified  = "2026-12-29"
)

type defaultTrialMeta struct {
	id, file string
}

var defaultTrialRuns = []defaultTrialMeta{
	{"Q01", "q01.json"},
	{"Q02", "q02.json"},
	{"Q03", "q03.json"},
	{"Q04", "q04.json"},
	{"Q05", "q05.json"},
	{"Q06", "q06.json"},
	{"Q07", "q07.json"},
	{"Q08", "q08.json"},
	{"Q09", "q09.json"},
	{"Q10", "q10.json"},
}

type trialRunJSON struct {
	sample
	Tokens    int    `json:"tokens"`
	Error     string `json:"error"`
	Citations []struct {
		Status       string `json:"status"`
		SearchEngine string `json:"search_engine"`
	} `json:"citations"`
	Timeline []struct {
		Phase  string `json:"phase"`
		Detail string `json:"detail"`
	} `json:"timeline"`
}

type trialRunStats struct {
	meta        defaultTrialMeta
	run         trialRunJSON
	wallSec     float64
	complete    bool
	fullCites   int
	snippetCite int
	supported   int
	claims      int
	statements  int
	blocked     int
	revisions   int
	degoog      bool
	preRotates  int
	midSwitches int
}

type trialTotals struct {
	runs, complete, incomplete int
	minSec, medSec, maxSec     float64
	totalSec                   float64
	tokens                     int
	citations, full, snippet   int
	claims, supported          int
	statements, blocked, revs  int
	degoogRuns                 int
	preRotates, midSwitches    int
	models                     []string
}

func loadDefaultTrialRuns() ([]trialRunStats, trialTotals, error) {
	out := make([]trialRunStats, 0, len(defaultTrialRuns))
	var tot trialTotals
	tot.runs = len(defaultTrialRuns)
	modelSet := map[string]bool{}
	times := make([]float64, 0, len(defaultTrialRuns))

	for _, m := range defaultTrialRuns {
		var raw trialRunJSON
		if err := json.Unmarshal([]byte(read("site/eval/default-trial/"+m.file)), &raw); err != nil {
			return nil, trialTotals{}, fmt.Errorf("%s: %w", m.file, err)
		}
		st := summarizeTrialRun(m, raw)
		out = append(out, st)
		times = append(times, st.wallSec)
		addTrialTotals(&tot, st, modelSet)
	}
	slices.Sort(times)
	tot.minSec = times[0]
	tot.maxSec = times[len(times)-1]
	tot.medSec = medianFloat(times)
	for m := range modelSet {
		tot.models = append(tot.models, m)
	}
	slices.Sort(tot.models)
	return out, tot, nil
}

func summarizeTrialRun(m defaultTrialMeta, raw trialRunJSON) trialRunStats {
	st := trialRunStats{
		meta:     m,
		run:      raw,
		complete: raw.Error == "",
		claims:   len(raw.Analysis.Claims),
	}
	var wallMS int64
	for _, s := range raw.Stages {
		wallMS += s.WallMS
	}
	st.wallSec = float64(wallMS) / 1000.0
	for _, c := range raw.Citations {
		if c.Status == "ok" {
			st.fullCites++
		} else {
			st.snippetCite++
		}
	}
	for _, v := range raw.Check.Verdicts {
		if v.Status == "supported" {
			st.supported++
		}
	}
	for _, c := range append(slices.Clone(raw.Analysis.Conclusions), raw.Analysis.Recommendations...) {
		st.statements++
		if c.Blocked != "" {
			st.blocked++
		}
		if c.Revises != "" {
			st.revisions++
		}
	}
	for _, e := range raw.Timeline {
		if strings.Contains(e.Detail, "searching with degoog") {
			st.degoog = true
		}
		if strings.Contains(e.Detail, "trying another free model") {
			st.preRotates++
		}
		if strings.Contains(e.Detail, "switching to another free model") {
			st.midSwitches++
		}
	}
	return st
}

func addTrialTotals(tot *trialTotals, st trialRunStats, models map[string]bool) {
	if st.complete {
		tot.complete++
	} else {
		tot.incomplete++
	}
	tot.totalSec += st.wallSec
	tot.tokens += st.run.Tokens
	tot.citations += len(st.run.Citations)
	tot.full += st.fullCites
	tot.snippet += st.snippetCite
	tot.claims += st.claims
	tot.supported += st.supported
	tot.statements += st.statements
	tot.blocked += st.blocked
	tot.revs += st.revisions
	if st.degoog {
		tot.degoogRuns++
	}
	tot.preRotates += st.preRotates
	tot.midSwitches += st.midSwitches
	for _, m := range st.run.ServedBy {
		models[m] = true
	}
}

func medianFloat(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func fmtMin(sec float64) string {
	return fmt.Sprintf("%.1f min", sec/60.0)
}

func fmtComma(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var parts []string
	for len(s) > 3 {
		parts = append(parts, s[len(s)-3:])
		s = s[:len(s)-3]
	}
	parts = append(parts, s)
	slices.Reverse(parts)
	return strings.Join(parts, ",")
}

func defaultTrialJSONLD() string {
	pageURL := origin + defaultTrialURL
	doc := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Article",
		"headline":    defaultTrialTitle,
		"description": defaultTrialDesc,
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
		"datePublished": defaultTrialPublished,
		"dateModified":  defaultTrialModified,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		fail(err)
	}
	return `<script type="application/ld+json">` + string(b) + "</script>\n"
}

func renderDefaultTrialTable(runs []trialRunStats) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<h2 id="runs">All 10 runs</h2>`)
	b.WriteString(`<p>Every run used the released <code>drsh 0.93.0</code> binary on a fresh isolated config and cache directory containing only an OpenRouter API key (built-in defaults: <code>openrouter/free</code>, public web search with automatic public <code>degoog</code> fallback, built-in HTML/PDF reader, <code>--mode standard --clarify=off</code>). Each question was run once; nothing was rerun for a cleaner outcome. Full scraped page text (<code>pages</code>) was removed from the published run JSONs below; URLs, titles, verdicts, short quotes, stage timings and event timelines are kept.</p>`)
	b.WriteString(`<table><thead><tr><th>Run</th><th>Question</th><th>Time</th><th>Citations</th><th>Models served</th><th>Claims</th><th>Blocked</th><th>JSON</th></tr></thead><tbody>`)
	for _, st := range runs {
		served := strings.Join(st.run.ServedBy, ", ")
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%d (%d full)</td><td><code>%s</code></td><td>%d/%d</td><td>%d/%d</td><td><a href="/eval/default-trial/%s" download>%s</a></td></tr>`,
			esc(st.meta.id), esc(st.run.Question), fmtMin(st.wallSec),
			len(st.run.Citations), st.fullCites, esc(served),
			st.supported, st.claims, st.blocked, st.statements,
			esc(st.meta.file), esc(st.meta.file))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func buildDefaultTrial(home string) error {
	runs, tot, err := loadDefaultTrialRuns()
	if err != nil {
		return err
	}
	esc := html.EscapeString
	servedCodes := make([]string, len(tot.models))
	for i, m := range tot.models {
		servedCodes[i] = "<code>" + esc(m) + "</code>"
	}

	var body strings.Builder
	fmt.Fprintf(&body, `<div class="tag">DEFAULT-SETUP TRIAL · 10 LIVE RUNS · DRSH 0.93.0</div>
<h1>%s</h1>
<p>To test whether a clean install works end to end without self-hosting anything or buying paid model credits, we ran the 10 fixed <a href="https://github.com/juanhuttemann/deep-research/blob/main/site/eval/fact-check-batch-2-questions.md">Batch 2 public questions</a> sequentially with the released <code>drsh 0.93.0</code> binary on an isolated config containing only an OpenRouter API key. <strong>All %d/%d runs completed</strong> (0 incomplete, 0 failed) in %s–%s per run (median %s, $0 model cost).</p>
<div class="links"><a href="#totals">Totals ↓</a><a href="#failovers">Failover behaviour ↓</a><a href="#runs">All 10 runs ↓</a><a href="/examples/fact-check-test/">20-run fact-check test →</a></div>
<h2 id="totals">Totals</h2>
<table><thead><tr><th>Metric</th><th>Result</th><th>Notes</th></tr></thead><tbody>
<tr><td><strong>Runs completed</strong></td><td><strong>%d/%d</strong></td><td>%d incomplete, 0 failed (up from 4/10 on <code>v0.91.0</code> before the <code>openrouter/free</code> pool, reasoning cap and loop detector)</td></tr>
<tr><td>Wall time per run</td><td>%s–%s</td><td>Median %s; total %s across all %d runs</td></tr>
<tr><td>Search &amp; evidence gathering</td><td>%d/%d</td><td>%d citations total (%d full page fetches, %d snippet-only), 0 search failures; %d/%d runs failed over automatically from public SearXNG to public <code>degoog</code></td></tr>
<tr><td>Free-model pool &amp; failover</td><td>%d rotations</td><td>%d pre-stream rotations past upstream 429/404 refusals and %d mid-stream failover; served by %s</td></tr>
<tr><td>Tokens &amp; model cost</td><td>%s tokens</td><td>$0 (only zero-priced <code>:free</code> models used)</td></tr>
<tr><td>Claims supported</td><td>%d/%d</td><td>Automated fact-check verdicts; not human-reviewed accuracy</td></tr>
<tr><td>Statements blocked</td><td>%d/%d</td><td>Across conclusions and recommendations (%d repair revisions generated)</td></tr>
</tbody></table>
<p><strong>What this does and does not measure:</strong> this trial measures end-to-end reliability of the default free setup, not human-labelled fact-checker accuracy. Free-model availability, speed and upstream rate limits change over time, and public search operators can see queries (for privacy, <a href="/docs/services/">self-host SearXNG, degoog or OpenSERP</a>). For human-reviewed fact-check outcomes, see the <a href="/examples/fact-check-test/">20-run fact-check test</a> and the <a href="/docs/evaluation/#results-fact-checker-replay-30-frozen-cases">30-case frozen checker replay</a>.</p>
<h2 id="failovers">What happened under the hood</h2>
<ul>
<li><strong>Public search failover (%d/%d runs):</strong> public SearXNG instances returned bot challenges on every run’s opening search; <code>drsh</code> automatically switched to public <code>degoog</code> instances and gathered %d citations (%d full page reads, %d snippet-only) with zero failed searches.</li>
<li><strong>OpenRouter <code>:free</code> pool (%d pre-stream rotations, %d mid-stream failover):</strong> upstream <code>429</code> and <code>404</code> refusals on busy free models were skipped without burning retry budgets or falling back to paid models. In <code>Q07</code>, a slow follow-up stream hit the 4-minute free-model ceiling, switched cleanly to another <code>:free</code> model and finished complete with 9/9 supported claims and 19 citations.</li>
<li><strong>Daily caps:</strong> free OpenRouter accounts are capped at 50 requests/day (1,000/day after buying 10 credits). To run past a daily cap or provider outage, store keys for built-in free-tier backups (<code>nvidia</code>, <code>google-ai-studio</code>) and set <a href="/docs/configuration/#falling-back-to-another-model-provider"><code>model_fallback</code></a>.</li>
</ul>
%s
<h2 id="reproduce">How to reproduce</h2>
<p>Each run used a fresh temporary <code>DEEP_RESEARCH_CONFIG_DIR</code> (holding only an OpenRouter key in <code>auth.json</code>), a fresh <code>XDG_CACHE_HOME</code>, and:</p>
<pre><code>drsh --mode standard --clarify=off --jsonl --reports &lt;dir&gt; -p "&lt;question&gt;"</code></pre>
<p>Note: running all 10 standard-mode questions in one UTC day takes roughly 120–160 requests, which fits OpenRouter’s 1,000/day free tier (10 credits on account) or can be split across days or backed up with <code>DEEP_RESEARCH_MODEL_FALLBACK=nvidia,google-ai-studio</code>.</p>`,
		esc(defaultTrialTitle), tot.complete, tot.runs, fmtMin(tot.minSec), fmtMin(tot.maxSec), fmtMin(tot.medSec),
		tot.complete, tot.runs, tot.incomplete,
		fmtMin(tot.minSec), fmtMin(tot.maxSec), fmtMin(tot.medSec), fmtMin(tot.totalSec), tot.runs,
		tot.complete, tot.runs, tot.citations, tot.full, tot.snippet, tot.degoogRuns, tot.runs,
		tot.preRotates+tot.midSwitches, tot.preRotates, tot.midSwitches, strings.Join(servedCodes, ", "),
		fmtComma(tot.tokens),
		tot.supported, tot.claims,
		tot.blocked, tot.statements, tot.revs,
		tot.degoogRuns, tot.runs, tot.citations, tot.full, tot.snippet,
		tot.preRotates, tot.midSwitches,
		renderDefaultTrialTable(runs))

	if err := write(strings.TrimPrefix(defaultTrialMDURL, "/"), renderDefaultTrialMarkdown(runs, tot)); err != nil {
		return err
	}
	return pageWith(home, defaultTrialURL, defaultTrialHeadTitle, defaultTrialDesc, "", defaultTrialJSONLD(), body.String())
}

func renderDefaultTrialMarkdown(runs []trialRunStats, tot trialTotals) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", defaultTrialTitle, defaultTrialDesc)
	fmt.Fprintf(&b, "## Totals\n\n- Release: drsh 0.93.0 (`openrouter/free`, public web search with automatic public `degoog` fallback, `--mode standard --clarify=off`)\n")
	fmt.Fprintf(&b, "- Runs completed: %d/%d (%d incomplete, 0 failed)\n", tot.complete, tot.runs, tot.incomplete)
	fmt.Fprintf(&b, "- Wall time: %s–%s (median %s, total %s)\n", fmtMin(tot.minSec), fmtMin(tot.maxSec), fmtMin(tot.medSec), fmtMin(tot.totalSec))
	fmt.Fprintf(&b, "- Citations: %d (%d full, %d snippet-only); %d/%d automatic `degoog` failovers\n", tot.citations, tot.full, tot.snippet, tot.degoogRuns, tot.runs)
	fmt.Fprintf(&b, "- Free-model failover: %d pre-stream rotations, %d mid-stream failover; models served: %s\n", tot.preRotates, tot.midSwitches, strings.Join(tot.models, ", "))
	fmt.Fprintf(&b, "- Tokens & model cost: %s tokens ($0)\n", fmtComma(tot.tokens))
	fmt.Fprintf(&b, "- Claims supported: %d/%d; statements blocked: %d/%d (%d revisions)\n\n", tot.supported, tot.claims, tot.blocked, tot.statements, tot.revs)
	b.WriteString("## All 10 runs\n\n| Run | Question | Time | Citations | Models served | Claims | Blocked | JSON |\n| --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, st := range runs {
		fmt.Fprintf(&b, "| %s | %s | %s | %d (%d full) | `%s` | %d/%d | %d/%d | %s/eval/default-trial/%s |\n",
			st.meta.id, strings.ReplaceAll(st.run.Question, "|", "\\|"), fmtMin(st.wallSec),
			len(st.run.Citations), st.fullCites, strings.Join(st.run.ServedBy, ", "),
			st.supported, st.claims, st.blocked, st.statements, origin, st.meta.file)
	}
	return b.String()
}
