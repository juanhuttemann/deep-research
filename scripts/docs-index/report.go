package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
)

// example is one published run under /examples/. The words are written here;
// every claim, quote and verdict on the page comes from the run's download.
// note, when set, is what a reader should know before the blocked conclusions.
// published and modified are the verified RFC3339 publish time and YYYY-MM-DD
// modification date in git (stored explicitly so shallow CI checkouts match
// full history, distinct from report.json's run timestamp). ogImage defaults to
// og.png when empty. omitted says what the JSON download leaves out of the
// run's saved file. entered is what was typed into drsh, from the run's terminal
// recording; empty when nobody recorded it.
type example struct {
	slug, navLabel, title, headTitle, description, summary, note, published, modified, ogImage, omitted, drshVersion string
	entered                                                                                                          []input
	missed                                                                                                           *missedFailure
}

// input is one thing typed into drsh, and what it was for.
type input struct{ text, where string }

// missedFailure explains a known failure at the top of an example page where
// claims matched the pages drsh read while the report still missed the point.
type missedFailure struct {
	summary, paperLabel, paperURL, otherFlags string
}

var examples = []example{
	{"copilot-55-percent", "What it missed",
		"What the fact-check missed: GitHub Copilot's 55% claim",
		"What the fact-check missed: Copilot's 55% claim",
		"A real drsh run whose claims matched its fetched pages, yet missed that a 4,867-developer study tested Copilot by reading only a summary.",
		"A known failure: claims matched the pages drsh read, but reading only a summary missed that the 4,867-developer field study tested GitHub Copilot.",
		"This run is also part of the 20-run fact-check test (B1-Q4). Its two flags (c17, a 202-vs-243 internal inconsistency in GitHub's own blog post while c20 already recorded 243, and k2, which removed \"closest to real work\" from Answer while \"The closest evidence\" stayed in the body) were both minor catches that did not affect the answer to the 55% question. The saved report body also contains the typo \"measureagain\".",
		"2026-12-27T23:30:00-03:00", "2026-12-28", "",
		"Full scraped page text (pages) was removed from report.json; URLs, titles, verdicts, short quotes and the run's timeline are kept. report.md and report.pdf are the files drsh 0.87.0 saved.",
		"0.87.0",
		[]input{{`OPENAI_MODEL=deepseek/deepseek-v4.1-flash-1214 drsh --mode standard --clarify=off --silent -p "Does GitHub Copilot make developers 55% faster at real-world software engineering?"`, "exact command"}},
		&missedFailure{
			summary:    "Every supported claim in this run matched the pages drsh fetched, and the report still gave high confidence. Yet the report states that the 4,867-developer field study cannot be tied to GitHub Copilot because drsh read only a summary page instead of the primary paper.",
			paperLabel: "Cui, Demirer, Jaffe, Musolff, Peng & Salz — The Effects of Generative AI on High-Skilled Work: Evidence from Three Field Experiments with Software Developers (PDF)",
			paperURL:   "https://demirermert.github.io/Papers/Demirer_AI_productivity.pdf",
			otherFlags: "The full paper explicitly states the three field experiments evaluated GitHub Copilot. A claim can match the text drsh fetched while the report still misses the point. See all 20 test runs on the 20-run fact-check test page (labels were drafted with AI help and approved by the author).",
		}},
	{"moe", "Sample report", "Mixture-of-experts vs. quantization for LLM inference",
		"Sample drsh report: MoE vs. quantization",
		"A cited drsh research report on mixture-of-experts and quantization for LLM inference, with every claim's verdict and evidence.",
		"A research report with its run details and claim verdicts.", "", "2026-12-22T01:52:29-03:00", "2026-12-27", "",
		"The JSON download leaves out two fields of the run's saved file: pages (the full text of each page it fetched) and timeline (its event log). Everything else is as saved. The Markdown and PDF downloads are the files drsh saved.",
		"",
		[]input{{"drsh", "in the shell"}, {"/mode quick", "on the start screen"}, {"How do mixture-of-experts LLMs cut inference cost?", "the question"}, {"compare with quantization too", "as a change to the plan"}},
		nil},
	{"gpt4-bar-exam", "Strict checking", "A strict fact-check of GPT-4's bar exam score",
		"Strict fact-checking example: GPT-4's bar exam score",
		"A real drsh run where a strict fact-check blocked two conclusions, one of them a false alarm, and what that shows about its limits.",
		"An example of strict checking: the fact-check blocked two conclusions, one of them a false alarm.",
		"This run shows how strict the check is, and where it was too strict. The first block was a false alarm: the source says the estimate in dispute is the 90th-percentile one, and another claim gives the author's first name, but the check saw only the text of the claims the conclusion cited. The second conclusion left out claims it needed. Both rewrites dropped the 90th-percentile figure the question asks about. From the release after 0.69.0, the check also sees the source passage behind a claim when the analysis recorded one, and rewrites are asked to keep that figure. This page keeps the original run.",
		"2026-12-22T02:21:26-03:00", "2026-12-27", "",
		"The JSON download is a shortened copy. It has the question, date, depth, model, confidence, source count, report, citations, claims, conclusions and fact-check, with full page text, event log and stage times removed. The run's original file is no longer available, so what else was left out, and whether the report is unedited, can't be fully confirmed.",
		"",
		nil,
		nil},
}

func (e example) url() string    { return "/examples/" + e.slug + "/" }
func (e example) mdURL() string  { return "/examples/" + e.slug + "/report.md" }
func (e example) source() string { return "site/examples/" + e.slug }

// The public download omits the run's raw pages and traces. Generate the
// audit from that same download so readers can check every displayed verdict.
type sample struct {
	Question, Depth, Confidence, Model string
	ServedBy                           []string `json:"served_by"`
	Timestamp                          time.Time
	Stages                             []struct {
		WallMS int64 `json:"wall_ms"`
	}
	Analysis struct {
		Claims          []sampleClaim
		Conclusions     []conclusion
		Recommendations []conclusion
	}
	Check struct {
		Verdicts []verdict
	} `json:"fact_check"`
}

type sampleClaim struct {
	ID, Claim, Status, Note string
}

type conclusion struct {
	Statement, Blocked, Revises string
	Claims                      []string
}

type verdict struct {
	ID, Status, Reason string
	Evidence           []struct{ Source, Quote string }
}

func webURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// quotes are up to two distinct passages the listed claims rest on.
func (s sample) quotes(claims []string) string {
	var b strings.Builder
	seen := map[string]bool{}
	for _, id := range claims {
		for _, v := range s.Check.Verdicts {
			if v.ID != id || len(v.Evidence) == 0 || len(seen) == 2 {
				continue
			}
			e := v.Evidence[0]
			if seen[e.Quote] || !webURL(e.Source) {
				continue
			}
			seen[e.Quote] = true
			fmt.Fprintf(&b, `<blockquote>%s<br><a href="%s">%s</a></blockquote>`, html.EscapeString(e.Quote), html.EscapeString(e.Source), html.EscapeString(e.Source))
		}
	}
	return b.String()
}

// revision is what the run wrote in place of its i-th conclusion (from 0),
// which a later one names as "k<i+1>".
func (s sample) revision(i int) string {
	for _, c := range s.Analysis.Conclusions {
		if c.Revises == "k"+strconv.Itoa(i+1) {
			return c.Statement
		}
	}
	return ""
}

// missedSection renders a known-failure notice at the top of a sample page.
func missedSection(m *missedFailure, note string) string {
	if m == nil {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<h2 id="missed">What the fact-check missed</h2>`)
	fmt.Fprintf(&b, "<p>%s</p>", esc(m.summary))
	fmt.Fprintf(&b, `<p><strong>Primary source:</strong> <a href="%s">%s</a></p>`, esc(m.paperURL), esc(m.paperLabel))
	fmt.Fprintf(&b, `<p>%s <a href="%s">Read the 20-run fact-check test →</a></p>`, esc(m.otherFlags), evalTestURL)
	if note != "" {
		fmt.Fprintf(&b, "<p><strong>About the flags in this run:</strong> %s</p>", esc(note))
	}
	return b.String()
}

// caughtBlocks lists every blocked conclusion with its source quotes and rewrite.
func (s sample) caughtBlocks() (string, int) {
	var b strings.Builder
	esc := html.EscapeString
	n := 0
	for i, c := range s.Analysis.Conclusions {
		if c.Blocked == "" {
			continue
		}
		n++
		fmt.Fprintf(&b, `<h3>Blocked conclusion %d</h3><p><strong>Drafted:</strong> %s</p><p><strong>What the sources say:</strong></p>%s<p><strong>What drsh did:</strong> blocked it. Its reason, as recorded: %s</p>`, n, esc(c.Statement), s.quotes(c.Claims), esc(c.Blocked))
		if to := s.revision(i); to != "" {
			fmt.Fprintf(&b, `<p><strong>Rewritten as:</strong> %s</p>`, esc(to))
		}
	}
	return b.String(), n
}

// caught is what the fact-check blocked, for the top of the page: the
// conclusion as drafted, the passages behind it and what drsh did. A run that
// blocked nothing has no such section.
func (s sample) caught(note string) string {
	blocks, n := s.caughtBlocks()
	if n == 0 {
		return ""
	}
	if note != "" {
		note = "<p><strong>Known limitation:</strong> " + html.EscapeString(note) + "</p>"
	}
	return `<h2 id="caught">What the fact-check blocked</h2>` + note + `<p>The checked claims passed against their sources. The fact-check also asks whether each conclusion follows from its claims, and it judged that these did not.</p>` + blocks
}

// caughtSection renders the top-of-page failure or block summary for e.
func (s sample) caughtSection(e example) string {
	if mHTML := missedSection(e.missed, e.note); mHTML != "" {
		blocks, n := s.caughtBlocks()
		if n == 0 {
			return mHTML
		}
		return mHTML + blocks
	}
	return s.caught(e.note)
}

const notRecorded = "not recorded"

// runTime is the run's stages added up, which leaves out the time it waited
// for the reader.
func (s sample) runTime() string {
	var ms int64
	for _, st := range s.Stages {
		ms += st.WallMS
	}
	if ms == 0 {
		return notRecorded
	}
	d := (time.Duration(ms) * time.Millisecond).Round(time.Second)
	return fmt.Sprintf("%d min %d s, without the time spent waiting for input", int(d.Minutes()), int(d.Seconds())%60)
}

// details is how the run was made. No saved run says which drsh version made
// it, so that row is fixed until one does.
func (s sample) details(e example) string {
	esc := html.EscapeString
	entered := notRecorded
	if len(e.entered) > 0 {
		var lines []string
		for _, l := range e.entered {
			lines = append(lines, "<code>"+esc(l.text)+"</code> "+esc(l.where))
		}
		entered = strings.Join(lines, "<br>")
	}
	var b strings.Builder
	b.WriteString(`<h2 id="run">Run details</h2><table><tbody>`)
	for _, row := range [][2]string{
		{"Question", esc(s.Question)},
		{"Entered", entered},
		{"Model requested", esc(cmp.Or(s.Model, notRecorded))},
		{"Models that answered", esc(cmp.Or(strings.Join(s.ServedBy, ", "), notRecorded))},
		{"Date", s.Timestamp.Format(time.DateOnly)},
		{"Run time", s.runTime()},
		{"drsh version", esc(cmp.Or(e.drshVersion, notRecorded))},
	} {
		fmt.Fprintf(&b, "<tr><th>%s</th><td>%s</td></tr>", row[0], row[1])
	}
	b.WriteString("</tbody></table>")
	return b.String()
}

// clean says that a run rejected and blocked nothing, so its page does not
// pass for an example of the fact-check catching something. It is empty for a
// run that did.
func (s sample) clean() string {
	for _, v := range s.Check.Verdicts {
		if v.Status != "supported" {
			return ""
		}
	}
	for _, c := range s.Analysis.Conclusions {
		if c.Blocked != "" {
			return ""
		}
	}
	return fmt.Sprintf("<p>The fact-check rejected no claim and blocked no conclusion in this run: all %d claims were marked supported. It is not an example of drsh catching an error.</p>", len(s.Check.Verdicts))
}

func (s sample) audit() (string, error) {
	claims := map[string]string{}
	for _, c := range s.Analysis.Claims {
		claims[c.ID] = c.Claim
	}
	var b strings.Builder
	esc := html.EscapeString
	for _, v := range s.Check.Verdicts {
		if claims[v.ID] == "" || v.Status == "" {
			return "", fmt.Errorf("invalid verdict %q", v.ID)
		}
		fmt.Fprintf(&b, "<details><summary>%s · %s</summary><p>%s</p>", esc(strings.ToUpper(v.Status[:1])+v.Status[1:]), esc(claims[v.ID]), esc(v.Reason))
		for _, e := range v.Evidence {
			if strings.HasPrefix(e.Source, "https://") || strings.HasPrefix(e.Source, "http://") {
				fmt.Fprintf(&b, `<blockquote>%s<br><a href="%s">%s</a></blockquote>`, esc(e.Quote), esc(e.Source), esc(e.Source))
			}
		}
		b.WriteString("</details>\n")
	}
	return b.String(), nil
}

func loadSample(e example) (sample, string, string, error) {
	var s sample
	path := e.source() + "/report."
	if err := json.Unmarshal([]byte(read(path+"json")), &s); err != nil {
		return s, "", "", err
	}
	audit, err := s.audit()
	if err != nil {
		return s, "", "", err
	}
	_, body, ok := strings.Cut(read(path+"md"), "## Answer")
	if !ok || audit == "" {
		return s, "", "", fmt.Errorf("%s: missing report answer or verdicts", e.slug)
	}
	return s, "## Answer" + body, audit, nil
}

func articleJSONLD(e example) string {
	pageURL := origin + e.url()
	img := origin + "/" + strings.TrimPrefix(cmp.Or(e.ogImage, "og.png"), "/")
	doc := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Article",
		"headline":    e.title,
		"description": e.description,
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
		"image": img,
	}
	if e.published != "" {
		doc["datePublished"] = e.published
		pubDay, _, _ := strings.Cut(e.published, "T")
		doc["dateModified"] = cmp.Or(e.modified, pubDay)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		fail(err)
	}
	return `<script type="application/ld+json">` + string(b) + "</script>\n"
}

func buildReport(home string, e example) error {
	s, body, audit, err := loadSample(e)
	if err != nil {
		return err
	}
	jump := ""
	caught := s.caughtSection(e)
	if caught != "" {
		if e.missed != nil {
			jump = `<a href="#missed">What the fact-check missed ↓</a>`
		} else {
			jump = `<a href="#caught">What the fact-check blocked ↓</a>`
		}
	}
	question := html.EscapeString(s.Question)
	subtitle := ""
	if e.title != s.Question {
		subtitle = "<p>" + question + "</p>"
	}
	content := fmt.Sprintf(`<div class="tag">SAMPLE REPORT · %s · %s</div>
<h1>%s</h1>
%s<p>Report confidence · %s</p>
<div class="links"><a href="#run">Run details ↓</a><a href="report.pdf" download>PDF ↓</a><a href="report.md" download>Markdown ↓</a><a href="report.json" download>Report JSON ↓</a>%s<a href="#checks">Fact-check ↓</a></div>
%s%s
%s<h3>What the downloads leave out</h3><p>%s</p>
<h2 id="checks">Fact-check</h2>%s<p>Open a claim to see the recorded verdict and evidence. <a href="/docs/fact-checking/">How drsh fact-checks AI research →</a></p>
%s
<h2>Ask a similar question yourself</h2><p>This is not the command that was run. A new run searches again, so its sources and verdicts can differ.</p><pre><code>drsh --mode %s -p "%s"</code></pre><a href="/docs/getting-started/">Install drsh →</a>`, s.Timestamp.Format(time.DateOnly), html.EscapeString(strings.ToUpper(s.Depth)), html.EscapeString(e.title), subtitle, html.EscapeString(s.Confidence), jump, caught, render(body), s.details(e), html.EscapeString(e.omitted), s.clean(), audit, html.EscapeString(s.Depth), question)
	return pageWith(home, e.url(), e.headTitle, e.description, e.ogImage, articleJSONLD(e), content)
}
