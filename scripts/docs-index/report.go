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
	catch                                                                                                            *claimCatch
}

// input is one thing typed into drsh, and what it was for.
type input struct{ text, where string }

// claimCatch highlights one claim-level catch at the top of a sample page.
// The claim, its verdict and its exact source passages come from report.json;
// whyWrong, finalAnswer and trialNote provide the human-checked context.
type claimCatch struct {
	claimID, whyWrong, finalAnswer, trialNote string
}

var examples = []example{
	{"copilot-55-percent", "Fact-check catch",
		"Fact-check catch: GitHub Copilot's 55% faster claim",
		"Fact-check catch: GitHub Copilot 55% faster claim",
		"A real drsh run where the fact-checker caught a 243-vs-202 developer count mismatch in GitHub's own Copilot study and kept it out of the answer.",
		"A real catch: the fact-check flagged a 243-vs-202 count mismatch in GitHub's own study and blocked an unbacked conclusion.",
		"This run also blocked one conclusion that added the unbacked superlative \"closest to real work\" and rewrote it without that phrase in Answer; report body prose is not re-checked claim by claim, so \"The closest evidence\" remained in the prose below.",
		"2026-12-27T23:30:00-03:00", "2026-12-27", "",
		"Nothing is left out: report.json, report.md and report.pdf are exact, unedited copies of the files drsh 0.87.0 saved, including all 11 fetched page texts and the run's timeline.",
		"0.87.0",
		[]input{{`OPENAI_MODEL=deepseek/deepseek-v4.1-flash-1214 drsh --mode standard --clarify=off --silent -p "Does GitHub Copilot make developers 55% faster at real-world software engineering?"`, "exact command"}},
		&claimCatch{
			claimID:     "c17",
			whyWrong:    "The introduction of GitHub's blog post says \"we recruited 202 developers\", which the analyzer copied as a claim, but the Methodology section later on the same page states 243 developers were recruited and 202 submitted valid entries (104 with Copilot and 98 without). The cross-source sweep caught the mismatch inside the source page. Claims are never rewritten; the claim stayed in the audit as disputed.",
			finalAnswer: "Neither the Answer section nor the report body repeated the disputed \"recruited 202 developers\" claim. Answer reported only the supported findings: the controlled 95-developer HTTP-server study (55.8% faster), GitHub's developer survey, and the 4,867-developer field experiments (26.08% increase in completed tasks).",
			trialNote:   "From 10 public test runs on drsh 0.87.0 with deepseek/deepseek-v4.1-flash-1214 (--mode standard --clarify=off), which produced 8 flagged claims and blocked conclusions: 5 real catches and 3 false alarms.",
		}},
	{"moe", "Sample report", "Mixture-of-experts vs. quantization for LLM inference",
		"Sample drsh report: MoE vs. quantization",
		"A cited drsh research report on mixture-of-experts and quantization for LLM inference, with every claim's verdict and evidence.",
		"A research report with its run details and claim verdicts.", "", "2026-12-22T01:52:29-03:00", "2026-12-27", "",
		"The JSON download leaves out two fields of the run's saved file: pages (the text of each page it fetched) and timeline (its event log). Everything else is as saved. The Markdown and PDF downloads are exact copies of the files drsh saved.",
		"",
		[]input{{"drsh", "in the shell"}, {"/mode quick", "on the start screen"}, {"How do mixture-of-experts LLMs cut inference cost?", "the question"}, {"compare with quantization too", "as a change to the plan"}},
		nil},
	{"gpt4-bar-exam", "Strict checking", "A strict fact-check of GPT-4's bar exam score",
		"Strict fact-checking example: GPT-4's bar exam score",
		"A real drsh run where a strict fact-check blocked two conclusions, one of them a false alarm, and what that shows about its limits.",
		"An example of strict checking: the fact-check blocked two conclusions, one of them a false alarm.",
		"This run shows how strict the check is, and where it was too strict. The first block was a false alarm: the source says the estimate in dispute is the 90th-percentile one, and another claim gives the author's first name, but the check saw only the text of the claims the conclusion cited. The second conclusion left out claims it needed. Both rewrites dropped the 90th-percentile figure the question asks about. From the release after 0.69.0, the check also sees the source passage behind a claim when the analysis recorded one, and rewrites are asked to keep that figure. This page keeps the original run.",
		"2026-12-22T02:21:26-03:00", "2026-12-27", "",
		"The JSON download is a shortened copy. It has the question, date, depth, model, confidence, source count, report, citations, claims, conclusions and fact-check, and no page texts, event log or stage times. The run's original file is no longer available, so what else was left out, and whether the report is unedited, can't be fully confirmed.",
		"",
		nil,
		nil},
}

func (e example) url() string    { return "/examples/" + e.slug + "/" }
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
		Claims      []struct{ ID, Claim string }
		Conclusions []conclusion
	}
	Check struct {
		Verdicts []verdict
	} `json:"fact_check"`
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

// caughtClaim renders one highlighted claim catch in the required order:
// claim, verdict, exact source passage, why wrong, and what the final answer said.
func (s sample) caughtClaim(c *claimCatch) string {
	if c == nil {
		return ""
	}
	var claimText string
	for _, cl := range s.Analysis.Claims {
		if cl.ID == c.claimID {
			claimText = cl.Claim
			break
		}
	}
	var v verdict
	for _, item := range s.Check.Verdicts {
		if item.ID == c.claimID {
			v = item
			break
		}
	}
	if claimText == "" || v.Status == "" {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<h2 id="caught">What the fact-check caught</h2>`)
	if c.trialNote != "" {
		fmt.Fprintf(&b, "<p>%s</p>", esc(c.trialNote))
	}
	fmt.Fprintf(&b, "<p><strong>Claim:</strong> %s</p>", esc(claimText))
	fmt.Fprintf(&b, "<p><strong>Verdict:</strong> <code>%s</code></p>", esc(v.Status))
	b.WriteString("<p><strong>Exact source passage:</strong></p>")
	for _, ev := range v.Evidence {
		if webURL(ev.Source) {
			fmt.Fprintf(&b, `<blockquote>%s<br><a href="%s">%s</a></blockquote>`, esc(ev.Quote), esc(ev.Source), esc(ev.Source))
		}
	}
	fmt.Fprintf(&b, "<p><strong>Why the claim was wrong:</strong> %s</p>", esc(c.whyWrong))
	fmt.Fprintf(&b, "<p><strong>What the final answer said instead:</strong> %s</p>", esc(c.finalAnswer))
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

// caughtSection renders the top-of-page catch/block summary for e.
func (s sample) caughtSection(e example) string {
	if claimHTML := s.caughtClaim(e.catch); claimHTML != "" {
		blocks, n := s.caughtBlocks()
		if n == 0 {
			return claimHTML
		}
		note := ""
		if e.note != "" {
			note = "<p><strong>Note:</strong> " + html.EscapeString(e.note) + "</p>"
		}
		return claimHTML + note + blocks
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
		if e.catch != nil {
			jump = `<a href="#caught">What the fact-check caught ↓</a>`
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
