package main

import (
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
)

const (
	crossModelURL       = "/examples/cross-model-eval/"
	crossModelMDURL     = "/examples/cross-model-eval.md"
	crossModelNavLabel  = "Cross-model eval"
	crossModelTitle     = "20-question cross-model fact-check eval on v0.93.0"
	crossModelHeadTitle = "20-question cross-model eval on drsh v0.93.0"
	crossModelDesc      = "Cross-model review of 18/20 drsh v0.93.0 runs with Gemini 4 Neon: 1.0% kept-claim disagreement, 0.0% blocked-statement disagreement, full scored JSONs."
	crossModelPublished = "2026-12-29T20:00:00-03:00"
	crossModelModified  = "2026-12-29"
)

type crossModelRate struct {
	Rate float64 `json:"rate"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

type crossModelGroup struct {
	Population    int             `json:"population"`
	Asked         int             `json:"asked"`
	Supported     int             `json:"supported"`
	NotSupported  int             `json:"not_supported"`
	CantTell      int             `json:"cant_tell"`
	QuoteNotFound int             `json:"quote_not_found"`
	Invalid       int             `json:"invalid"`
	Disagree      int             `json:"disagree"`
	Rate          *crossModelRate `json:"rate"`
}

type crossModelRun struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Difficulty string         `json:"difficulty"`
	Question   string         `json:"question"`
	Outcome    string         `json:"outcome"`
	Seconds    int            `json:"seconds"`
	Tokens     int            `json:"tokens"`
	CostUSD    float64        `json:"cost_usd"`
	Claims     int            `json:"claims"`
	Computed   int            `json:"computed"`
	Kept       int            `json:"kept"`
	Dropped    map[string]int `json:"dropped"`
	Unchecked  int            `json:"unchecked"`
	Statements int            `json:"statements"`
	Approved   int            `json:"approved"`
	Rewritten  int            `json:"rewritten"`
	Blocked    int            `json:"blocked"`
}

type crossModelResults struct {
	DrshVersion    string                     `json:"drsh_version"`
	MeasuredModel  string                     `json:"measured_model"`
	ReviewerModel  string                     `json:"reviewer_model"`
	ReviewerEffort string                     `json:"reviewer_effort"`
	ReviewDates    []string                   `json:"review_dates"`
	TotalUSD       float64                    `json:"total_usd"`
	Seed           string                     `json:"seed"`
	Runs           []crossModelRun            `json:"runs"`
	NotReviewable  map[string]int             `json:"not_reviewable"`
	Groups         map[string]crossModelGroup `json:"groups"`
	Labelled       struct {
		Cases          int                        `json:"cases"`
		LabelsNotAsked int                        `json:"labels_not_asked"`
		Groups         map[string]crossModelGroup `json:"groups"`
	} `json:"labelled"`
}

type crossModelSampleItem struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Run       string `json:"run"`
	Unit      string `json:"unit"`
	Group     string `json:"group"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	Disagrees bool   `json:"disagrees"`
	Reviewer  struct {
		Answer     string `json:"answer"`
		Reason     string `json:"reason"`
		QuoteFound bool   `json:"quote_found"`
	} `json:"reviewer"`
}

type crossModelTotals struct {
	complete, noReport           int
	kept, dropped, computed      int
	approved, rewritten, blocked int
	runsUSD                      float64
	sampleAsked, labelledAsked   int
}

func loadCrossModelEval() (crossModelResults, []crossModelSampleItem, crossModelTotals, error) {
	var res crossModelResults
	if err := json.Unmarshal([]byte(read("site/eval/fact-check-results/results.json")), &res); err != nil {
		return res, nil, crossModelTotals{}, fmt.Errorf("results.json: %w", err)
	}
	var items []crossModelSampleItem
	if err := json.Unmarshal([]byte(read("site/eval/fact-check-results/sample.json")), &items); err != nil {
		return res, nil, crossModelTotals{}, fmt.Errorf("sample.json: %w", err)
	}
	var tot crossModelTotals
	tot.sampleAsked = len(items)
	for _, r := range res.Runs {
		if r.Outcome == "complete" {
			tot.complete++
		} else {
			tot.noReport++
		}
		tot.kept += r.Kept
		for _, n := range r.Dropped {
			tot.dropped += n
		}
		tot.computed += r.Computed
		tot.approved += r.Approved
		tot.rewritten += r.Rewritten
		tot.blocked += r.Blocked
		tot.runsUSD += r.CostUSD
	}
	for _, g := range res.Labelled.Groups {
		tot.labelledAsked += g.Asked
	}
	return res, items, tot, nil
}

func fmtPct(v float64) string {
	return fmt.Sprintf("%.1f%%", v*100)
}

func fmtCI(r *crossModelRate) string {
	if r == nil {
		return "—"
	}
	return fmt.Sprintf("<strong>%s</strong> (%s–%s)", fmtPct(r.Rate), fmtPct(r.Low), fmtPct(r.High))
}

func fmtCIMD(r *crossModelRate) string {
	if r == nil {
		return "—"
	}
	return fmt.Sprintf("**%s** (%s–%s)", fmtPct(r.Rate), fmtPct(r.Low), fmtPct(r.High))
}

func crossModelJSONLD() string {
	pageURL := origin + crossModelURL
	doc := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Article",
		"headline":    crossModelTitle,
		"description": crossModelDesc,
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
		"datePublished": crossModelPublished,
		"dateModified":  crossModelModified,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		fail(err)
	}
	return `<script type="application/ld+json">` + string(b) + "</script>\n"
}

func groupAgreed(name string, g crossModelGroup) int {
	if name == "kept" || name == "approved" || name == "rewritten" {
		return g.Supported
	}
	return g.NotSupported
}

func renderCrossModelGroups(res crossModelResults) string {
	type row struct {
		key, label, note string
	}
	rows := []row{
		{"kept", "<strong>Kept claims</strong> (<code>supported</code>)", "1 reviewer quote not found"},
		{"dropped", "<strong>Dropped claims</strong> (all)", "1 quote not found; includes 4/4 <code>disputed</code> (reviewer sees cited pages only), 1/1 <code>partial</code>, 3/5 <code>insufficient</code> (<code>quote_not_located</code>)"},
		{"blocked", "<strong>Blocked statements</strong>", "1 blocked statement not reviewable; 4 premise-blocked statements reviewed separately (2 supported / 2 not supported)"},
		{"rewritten", "<strong>Rewritten statements</strong>", "—"},
		{"approved", "<strong>Approved statements</strong>", "Matches the reviewer’s 40.0% baseline disagreement on human-labelled <code>approved</code> cases below"},
	}
	var b strings.Builder
	b.WriteString(`<h2 id="sample">Live sample disagreement</h2>`)
	fmt.Fprintf(&b, `<p><code>%s</code> (<code>reasoning_effort: %s</code>, seed <code>%s</code>) reviewed every dropped, blocked and rewritten item plus a random sample of kept claims and approved statements, seeing only each item’s cited pages (or cited premises for statements). Disagreement with an AI reviewer is a signal, not ground-truth accuracy.</p>`,
		html.EscapeString(res.ReviewerModel), html.EscapeString(res.ReviewerEffort), html.EscapeString(res.Seed))
	b.WriteString(`<table><thead><tr><th>Group</th><th>Population</th><th>Asked</th><th>Agreed</th><th>Disagreed</th><th>Rate (95% Wilson CI)</th><th>Notes</th></tr></thead><tbody>`)
	for _, r := range rows {
		g := res.Groups[r.key]
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td><td>%s</td><td>%s</td></tr>`,
			r.label, g.Population, g.Asked, groupAgreed(r.key, g), g.Disagree, fmtCI(g.Rate), r.note)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func renderCrossModelCalibration(res crossModelResults) string {
	type row struct {
		key, label, note string
	}
	rows := []row{
		{"kept", "Kept claims", "—"},
		{"dropped", "Dropped claims", "1 <code>cant_tell</code>"},
		{"blocked", "Blocked statements", "—"},
		{"approved", "Approved statements", "Baseline reviewer strictness on human-approved conclusions"},
		{"contradicted_elsewhere", "Contradicted elsewhere", "Expected: 7/7 <code>supported</code> because reviewer sees cited pages only"},
	}
	var b strings.Builder
	b.WriteString(`<h2 id="calibration">Reviewer calibration</h2>`)
	fmt.Fprintf(&b, `<p>Before scoring live runs, the same reviewer answered the %d frozen human-labelled cases in <code>internal/ui/testdata/checker</code> (%d items). It agreed 100%% on kept claims, dropped claims and blocked statements, and disagreed on 40.0%% of human-approved statements — matching the 40.0%% live approved-statement disagreement rate.</p>`,
		res.Labelled.Cases, sumLabelledAsked(res))
	b.WriteString(`<table><thead><tr><th>Labelled group</th><th>Asked</th><th>Agreed</th><th>Disagreed</th><th>Rate (95% Wilson CI)</th><th>Notes</th></tr></thead><tbody>`)
	for _, r := range rows {
		g := res.Labelled.Groups[r.key]
		agreed := fmt.Sprintf("%d", groupAgreed(r.key, g))
		if r.key == "contradicted_elsewhere" {
			agreed = fmt.Sprintf("%d <code>supported</code>", g.Supported)
		}
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%d</td><td>%s</td><td>%d</td><td>%s</td><td>%s</td></tr>`,
			r.label, g.Asked, agreed, g.Disagree, fmtCI(g.Rate), r.note)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func sumLabelledAsked(res crossModelResults) int {
	n := 0
	for _, g := range res.Labelled.Groups {
		n += g.Asked
	}
	return n
}

func renderCrossModelNotable(items []crossModelSampleItem) string {
	esc := html.EscapeString
	var keptDis, droppedInsuf, rewrittenDis []crossModelSampleItem
	for _, it := range items {
		switch {
		case it.Group == "kept" && it.Disagrees:
			keptDis = append(keptDis, it)
		case it.Group == "dropped" && it.Status == "insufficient" && it.Disagrees:
			droppedInsuf = append(droppedInsuf, it)
		case it.Group == "rewritten" && it.Disagrees:
			rewrittenDis = append(rewrittenDis, it)
		}
	}
	slices.SortFunc(droppedInsuf, func(a, b crossModelSampleItem) int { return strings.Compare(a.Run+a.Unit, b.Run+b.Unit) })
	var b strings.Builder
	b.WriteString(`<h2 id="findings">What the disagreements actually were</h2><ul>`)
	for _, it := range keptDis {
		fmt.Fprintf(&b, `<li><strong>Kept-claim disagreement (<code>%s %s</code>):</strong> %s — reviewer noted: %s</li>`,
			esc(it.Run), esc(it.Unit), esc(it.Text), esc(it.Reviewer.Reason))
	}
	if len(droppedInsuf) > 0 {
		ids := make([]string, len(droppedInsuf))
		for i, it := range droppedInsuf {
			ids[i] = fmt.Sprintf("<code>%s %s</code>", esc(it.Run), esc(it.Unit))
		}
		fmt.Fprintf(&b, `<li><strong>Quote-location false alarms on scraped legal links (%s):</strong> all %d were <code>quote_not_located</code> downgrades caused by a scraper leaving a space between a Markdown link and an opening parenthesis (<code>[Article 6](url) (1)</code> vs. verbatim <code>Article 6(1)</code>), which has since been fixed in quote matching.</li>`,
			strings.Join(ids, ", "), len(droppedInsuf))
	}
	b.WriteString(`<li><strong>Cross-source <code>disputed</code> claims (4/4):</strong> genuine conflicts across two fetched pages (<code>q02 c6</code>, <code>q03 c2</code>, <code>q03 c3</code>, <code>q14 c5</code>) where the reviewer disagreed only because it saw the cited page without the conflicting second page.</li>`)
	for _, it := range rewrittenDis {
		fmt.Fprintf(&b, `<li><strong>Rewritten-statement disagreement (<code>%s %s</code>):</strong> %s — reviewer noted: %s</li>`,
			esc(it.Run), esc(it.Unit), esc(it.Text), esc(it.Reviewer.Reason))
	}
	b.WriteString(`</ul>`)
	return b.String()
}

func renderCrossModelRuns(res crossModelResults) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<h2 id="runs">All 20 runs</h2>`)
	b.WriteString(`<p>Each question was launched once with the released <code>drsh 0.93.0</code> binary (<code>deepseek/deepseek-v4.1-flash-1214</code>, self-hosted SearXNG + Firecrawl). Per <a href="https://github.com/juanhuttemann/deep-research/blob/main/scripts/fact-check-eval/METHOD.md">METHOD.md</a>, the two runs that ended with <code>no_report</code> from local SearXNG upstream engine rate limits (<code>q09</code>, <code>q16</code>) were not rerun.</p>`)
	b.WriteString(`<table><thead><tr><th>Run</th><th>Type</th><th>Question</th><th>Outcome</th><th>Time</th><th>Cost</th><th>Claims</th><th>Statements</th></tr></thead><tbody>`)
	for _, r := range res.Runs {
		dropped := 0
		for _, n := range r.Dropped {
			dropped += n
		}
		claims := "—"
		stmts := "—"
		timeStr := "—"
		costStr := "—"
		if r.Outcome == "complete" {
			claims = fmt.Sprintf("%d kept / %d dropped", r.Kept, dropped)
			stmts = fmt.Sprintf("%d ok / %d rew / %d blk", r.Approved, r.Rewritten, r.Blocked)
			timeStr = fmtMin(float64(r.Seconds))
			costStr = fmt.Sprintf("$%.3f", r.CostUSD)
		}
		fmt.Fprintf(&b, `<tr><td>%s</td><td>%s</td><td>%s</td><td><code>%s</code></td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			esc(r.ID), esc(r.Type), esc(r.Question), esc(r.Outcome), timeStr, costStr, claims, stmts)
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func buildCrossModelEval(home string) error {
	res, items, tot, err := loadCrossModelEval()
	if err != nil {
		return err
	}
	esc := html.EscapeString
	kept := res.Groups["kept"]
	blocked := res.Groups["blocked"]
	approved := res.Groups["approved"]
	calApproved := res.Labelled.Groups["approved"]
	dateStr := strings.Join(res.ReviewDates, ", ")

	var body strings.Builder
	fmt.Fprintf(&body, `<div class="tag">CROSS-MODEL EVALUATION · 20 QUESTIONS · DRSH %s</div>
<h1>%s</h1>
<p>To measure how often an independent reviewer disagrees with <code>drsh %s</code>’s automated fact-checker on fresh public runs, we ran 20 fixed questions on <code>%s</code> (self-hosted SearXNG + Firecrawl) and had <code>%s</code> (<code>reasoning_effort: %s</code>) blindly review %d sampled live items plus %d human-labelled calibration items on %s (<strong>$%.2f</strong> total spend).</p>
<div class="links"><a href="#sample">Live sample ↓</a><a href="#calibration">Calibration ↓</a><a href="#findings">Disagreements ↓</a><a href="#runs">All 20 runs ↓</a><a href="#data">Raw JSONs ↓</a></div>
<ul>
<li><strong>Runs:</strong> %d/20 complete (%d kept claims, %d dropped, %d computed, 0 unchecked; %d approved statements, %d rewritten, %d blocked); %d <code>no_report</code> from local SearXNG rate limits.</li>
<li><strong>Kept claims:</strong> %d/%d disagreed (%s).</li>
<li><strong>Blocked statements:</strong> %d/%d disagreed (%s).</li>
<li><strong>Approved statements:</strong> %d/%d disagreed (%s), matching the reviewer’s %d/%d (%s) baseline disagreement on human-labelled approved cases.</li>
</ul>
%s
%s
%s
%s
<h2 id="data">Raw data and protocol</h2>
<p>All scored outputs (without full scraped page text) and the exact reviewer prompts are published under <code>/eval/fact-check-results/</code>:</p>
<ul>
<li><a href="/eval/fact-check-results/results.json" download>results.json</a> — per-run counts, calibration scores, group disagreement rates and 95%% Wilson intervals</li>
<li><a href="/eval/fact-check-results/sample.json" download>sample.json</a> — all %d sampled live items with claims, premises, drsh verdicts and reviewer answers</li>
<li><a href="/eval/fact-check-results/labelled.json" download>labelled.json</a> — all %d calibration answers on the %d frozen labelled cases</li>
<li><a href="/eval/fact-check-results/questions.json" download>questions.json</a>, <a href="/eval/fact-check-results/drsh-config.yaml" download>drsh-config.yaml</a>, <a href="/eval/fact-check-results/prompt-claim.md" download>prompt-claim.md</a>, <a href="/eval/fact-check-results/prompt-statement.md" download>prompt-statement.md</a></li>
</ul>
<p>Protocol and limits: <a href="https://github.com/juanhuttemann/deep-research/blob/main/scripts/fact-check-eval/METHOD.md">METHOD.md</a> and <a href="/docs/evaluation/">Evaluation guide</a>. See also the <a href="/examples/default-setup-trial/">10-run free default-setup trial</a> and the earlier <a href="/examples/fact-check-test/">v0.87.0 human-labelled 20-run test</a>.</p>`,
		esc(res.DrshVersion), esc(crossModelTitle), esc(res.DrshVersion),
		esc(res.MeasuredModel), esc(res.ReviewerModel), esc(res.ReviewerEffort),
		tot.sampleAsked, tot.labelledAsked, esc(dateStr), res.TotalUSD,
		tot.complete, tot.kept, tot.dropped, tot.computed, tot.approved, tot.rewritten, tot.blocked, tot.noReport,
		kept.Disagree, kept.Asked-kept.QuoteNotFound, fmtCI(kept.Rate),
		blocked.Disagree, blocked.Asked, fmtCI(blocked.Rate),
		approved.Disagree, approved.Asked, fmtCI(approved.Rate),
		calApproved.Disagree, calApproved.Asked, fmtCI(calApproved.Rate),
		renderCrossModelGroups(res),
		renderCrossModelCalibration(res),
		renderCrossModelNotable(items),
		renderCrossModelRuns(res),
		tot.sampleAsked, tot.labelledAsked, res.Labelled.Cases)

	if err := write(strings.TrimPrefix(crossModelMDURL, "/"), renderCrossModelMarkdown(res, tot)); err != nil {
		return err
	}
	return pageWith(home, crossModelURL, crossModelHeadTitle, crossModelDesc, "", crossModelJSONLD(), body.String())
}

func renderCrossModelMarkdown(res crossModelResults, tot crossModelTotals) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", crossModelTitle, crossModelDesc)
	fmt.Fprintf(&b, "- Measured: `drsh %s`, `%s` (self-hosted SearXNG + Firecrawl)\n", res.DrshVersion, res.MeasuredModel)
	fmt.Fprintf(&b, "- Reviewer: `%s` (`reasoning_effort: %s`, seed `%s`)\n", res.ReviewerModel, res.ReviewerEffort, res.Seed)
	fmt.Fprintf(&b, "- Total spend: $%.2f; runs: %d/20 complete, %d `no_report`\n", res.TotalUSD, tot.complete, tot.noReport)
	fmt.Fprintf(&b, "- Raw JSON: %s/eval/fact-check-results/results.json, %s/eval/fact-check-results/sample.json, %s/eval/fact-check-results/labelled.json\n\n", origin, origin, origin)
	b.WriteString("## Live sample disagreement\n\n| Group | Population | Asked | Agreed | Disagreed | Rate (95% Wilson CI) |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, k := range []string{"kept", "dropped", "blocked", "rewritten", "approved"} {
		g := res.Groups[k]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n", k, g.Population, g.Asked, groupAgreed(k, g), g.Disagree, fmtCIMD(g.Rate))
	}
	b.WriteString("\n## Reviewer calibration (33 labelled cases)\n\n| Labelled group | Asked | Agreed | Disagreed | Rate (95% Wilson CI) |\n| --- | --- | --- | --- | --- |\n")
	for _, k := range []string{"kept", "dropped", "blocked", "approved", "contradicted_elsewhere"} {
		g := res.Labelled.Groups[k]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %s |\n", k, g.Asked, groupAgreed(k, g), g.Disagree, fmtCIMD(g.Rate))
	}
	b.WriteString("\n## All 20 runs\n\n| Run | Type | Question | Outcome | Claims | Statements |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range res.Runs {
		dropped := 0
		for _, n := range r.Dropped {
			dropped += n
		}
		fmt.Fprintf(&b, "| %s | %s | %s | `%s` | %d kept / %d dropped | %d ok / %d rew / %d blk |\n",
			r.ID, r.Type, strings.ReplaceAll(r.Question, "|", "\\|"), r.Outcome, r.Kept, dropped, r.Approved, r.Rewritten, r.Blocked)
	}
	return b.String()
}
