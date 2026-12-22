package main

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"
)

// The public download omits the run's raw pages and traces. Generate the
// audit from that same download so readers can check every displayed verdict.
type sample struct {
	Question, Depth, Confidence string
	Timestamp                   time.Time
	Analysis                    struct{ Claims []struct{ ID, Claim string } }
	Check                       struct {
		Verdicts []struct {
			ID, Status, Reason string
			Evidence           []struct{ Source, Quote string }
		}
	} `json:"fact_check"`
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

func buildReport(home string) error {
	const path = "site/examples/moe/report."
	var s sample
	if err := json.Unmarshal([]byte(read(path+"json")), &s); err != nil {
		return err
	}
	audit, err := s.audit()
	if err != nil {
		return err
	}
	_, body, ok := strings.Cut(read(path+"md"), "## Answer")
	if !ok || audit == "" {
		return fmt.Errorf("missing report answer or verdicts")
	}
	content := fmt.Sprintf(`<div class="tag">SAMPLE REPORT · %s · %s</div>
<h1>Mixture-of-experts vs. quantization for LLM inference</h1>
<p>%[3]s</p><p>Report confidence · %[4]s</p>
<div class="links"><a href="report.pdf" download>PDF ↓</a><a href="report.md" download>Markdown ↓</a><a href="report.json" download>Report JSON ↓</a><a href="#checks">Fact-check ↓</a></div>
%[5]s
<h2 id="checks">Fact-check</h2><p>Open a claim to see the recorded verdict and evidence. The JSON download includes the report, citations, claims and verdicts. Raw pages and model traces are omitted.</p>
%[6]s
<h2>Run the question yourself</h2><pre><code>drsh --mode quick -p "%[3]s"</code></pre><a href="/docs/getting-started/">Install drsh →</a>`, s.Timestamp.Format(time.DateOnly), html.EscapeString(strings.ToUpper(s.Depth)), html.EscapeString(s.Question), html.EscapeString(s.Confidence), render("## Answer"+body), audit)
	return page(home, example, "Mixture-of-experts vs. quantization for LLM inference", s.Question, content)
}
