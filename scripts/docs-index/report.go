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
// og.png when empty.
type example struct{ slug, title, headTitle, description, summary, note, published, modified, ogImage string }

var examples = []example{
	{"moe", "Mixture-of-experts vs. quantization for LLM inference",
		"Sample drsh report: MoE vs. quantization",
		"A cited drsh research report on mixture-of-experts and quantization for LLM inference, with every claim's verdict and evidence.",
		"A research report with claim verdicts.", "", "2026-12-22T01:52:29-03:00", "2026-12-22", ""},
	{"gpt4-bar-exam", "A strict fact-check of GPT-4's bar exam score",
		"Strict fact-checking example: GPT-4's bar exam score",
		"A real drsh run where a strict fact-check blocked two conclusions, one of them a false alarm, and what that shows about its limits.",
		"An example of strict checking: the fact-check blocked two conclusions, one of them a false alarm.",
		"This run shows how strict the check is, and where it was too strict. The first block was a false alarm: the source says the estimate in dispute is the 90th-percentile one, and another claim gives the author's first name, but the check saw only the text of the claims the conclusion cited. The second conclusion left out claims it needed. Both rewrites dropped the 90th-percentile figure the question asks about. From the release after 0.69.0, the check also sees the source passage behind a claim when the analysis recorded one, and rewrites are asked to keep that figure. This page keeps the original run.",
		"2026-12-22T02:21:26-03:00", "2026-12-22", ""},
}

func (e example) url() string    { return "/examples/" + e.slug + "/" }
func (e example) source() string { return "site/examples/" + e.slug }

// The public download omits the run's raw pages and traces. Generate the
// audit from that same download so readers can check every displayed verdict.
type sample struct {
	Question, Depth, Confidence string
	Timestamp                   time.Time
	Analysis                    struct {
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

// caught is what the fact-check blocked, for the top of the page: the
// conclusion as drafted, the passages behind it and what drsh did. A run that
// blocked nothing has no such section.
func (s sample) caught(note string) string {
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
	if n == 0 {
		return ""
	}
	if note != "" {
		note = "<p><strong>Known limitation:</strong> " + esc(note) + "</p>"
	}
	return `<h2 id="caught">What the fact-check blocked</h2>` + note + `<p>The checked claims passed against their sources. The fact-check also asks whether each conclusion follows from its claims, and it judged that these did not.</p>` + b.String()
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
	caught := s.caught(e.note)
	if caught != "" {
		jump = `<a href="#caught">What the fact-check blocked ↓</a>`
	}
	question := html.EscapeString(s.Question)
	subtitle := ""
	if e.title != s.Question {
		subtitle = "<p>" + question + "</p>"
	}
	content := fmt.Sprintf(`<div class="tag">SAMPLE REPORT · %s · %s</div>
<h1>%s</h1>
%s<p>Report confidence · %s</p>
<div class="links"><a href="report.pdf" download>PDF ↓</a><a href="report.md" download>Markdown ↓</a><a href="report.json" download>Report JSON ↓</a>%s<a href="#checks">Fact-check ↓</a></div>
%s%s
<h2 id="checks">Fact-check</h2><p>Open a claim to see the recorded verdict and evidence. The JSON download includes the report, citations, claims and verdicts. Raw pages and model traces are omitted. <a href="/docs/fact-checking/">How drsh fact-checks AI research →</a></p>
%s
<h2>Run the question yourself</h2><p>A new run searches again, so its sources and verdicts can differ.</p><pre><code>drsh --mode %s -p "%s"</code></pre><a href="/docs/getting-started/">Install drsh →</a>`, s.Timestamp.Format(time.DateOnly), html.EscapeString(strings.ToUpper(s.Depth)), html.EscapeString(e.title), subtitle, html.EscapeString(s.Confidence), jump, caught, render(body), audit, html.EscapeString(s.Depth), question)
	return pageWith(home, e.url(), e.headTitle, e.description, e.ogImage, articleJSONLD(e), content)
}
