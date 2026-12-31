package ui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

func okPage(url string) agent.Finding {
	return agent.Finding{URL: url, Title: url, Content: "The tide rises 25%.", Status: "ok"}
}

func scoreOf(t *testing.T, list []StrengthScore, id string) StrengthScore {
	t.Helper()
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no score for %s in %+v", id, list)
	return StrengthScore{}
}

func TestEvidenceStrengthRubric(t *testing.T) {
	snippet, paper, abstract := okPage("https://e.example/"), okPage("https://f.example/"), okPage("https://g.example/")
	snippet.Status, abstract.Status = "degraded", "degraded"
	paper.Paper = &agent.Paper{DOI: "10.1/x", Coverage: tools.CoverageFullText}
	abstract.Paper = &agent.Paper{DOI: "10.1/y", Coverage: tools.CoverageAbstract}
	pmc, pubmed := okPage("https://pmc.ncbi.nlm.nih.gov/articles/PMC1234567/"), okPage("https://pubmed.ncbi.nlm.nih.gov/1234567/")
	pmc.Content = "# Tides\n\n## Introduction\n\n" + strings.Repeat("The tide rises on this shore. ", 1000) + "\n\n## Methods\n\nx\n\n## Results\n\nx\n\n## Discussion\n\nx\n\n## References\n\nx"
	// As a run with --academic off finds them: read, with no paper object.
	arxiv := okPage("https://arxiv.org/abs/2401.01234")
	arxiv.Content = "# Tides\n\nAbstract: " + strings.Repeat("The tide rises on this shore. ", 20)
	findings := []agent.Finding{pmc, pubmed, arxiv, okPage("https://a.example/1"), okPage("https://a.example/2"), okPage("https://b.example/"),
		okPage("https://c.example/"), okPage("https://d.example/"), okPage("https://www.census.gov/"), snippet, paper, abstract,
		{URL: "https://never.example/", Status: "unverified"}}
	a, b, c, d := "https://a.example/1", "https://b.example/", "https://c.example/", "https://d.example/"
	for name, x := range map[string]struct {
		claim agent.Claim
		score int
		band  string
		why   string
	}{
		"one site":                           {agent.Claim{Status: statusSupported, Sources: []string{a}}, 60, "moderate", "1 distinct site or owner"},
		"two pages of it":                    {agent.Claim{Status: statusSupported, Sources: []string{a, "https://a.example/2"}}, 60, "moderate", "1 distinct site"},
		"two sites":                          {agent.Claim{Status: statusSupported, Sources: []string{a, b}}, 75, "strong", "2 distinct sites"},
		"three sites":                        {agent.Claim{Status: statusSupported, Sources: []string{a, b, c}}, 83, "strong", ""},
		"four sites":                         {agent.Claim{Status: statusSupported, Sources: []string{a, b, c, d}}, 86, "strong", ""},
		"a government":                       {agent.Claim{Status: statusSupported, Sources: []string{"https://www.census.gov/"}}, 70, "moderate", "census.gov"},
		"a paper":                            {agent.Claim{Status: statusSupported, Sources: []string{"https://f.example/"}}, 70, "moderate", "a paper read in full"},
		"a paper a government hosts":         {agent.Claim{Status: statusSupported, Sources: []string{pmc.URL}}, 70, "moderate", "a paper read in full"},
		"an abstract a government hosts":     {agent.Claim{Status: statusSupported, Sources: []string{pubmed.URL}}, 35, "weak", "beyond an abstract"},
		"an unmarked abstract":               {agent.Claim{Status: statusSupported, Sources: []string{arxiv.URL}}, 35, "weak", "beyond an abstract"},
		"an unmarked abstract and a snippet": {agent.Claim{Status: statusSupported, Sources: []string{arxiv.URL, "https://e.example/"}}, 50, "moderate", "beyond an abstract"},
		"a snippet":                          {agent.Claim{Status: statusSupported, Sources: []string{"https://e.example/"}}, 35, "weak", "only search snippets"},
		"an abstract":                        {agent.Claim{Status: statusSupported, Sources: []string{"https://g.example/"}}, 35, "weak", "beyond an abstract"},
		"a snippet and more":                 {agent.Claim{Status: statusSupported, Sources: []string{"https://e.example/", a}}, 75, "strong", ""},
		"disputed":                           {agent.Claim{Status: statusDisputed, Sources: []string{a, b}}, 45, "weak", "disputed"},
		"contradicted":                       {agent.Claim{Status: statusContradicted, Sources: []string{a}}, 10, "weak", "contradicted"},
		"never fetched":                      {agent.Claim{Status: statusInsufficient, Sources: []string{"https://never.example/"}}, 0, "weak", "no page"},
		"unsourced":                          {agent.Claim{Status: statusUnsourced}, 0, "weak", "no page"},
	} {
		x.claim.ID = "c1"
		es := evidenceStrength(&agent.Analysis{Claims: []agent.Claim{x.claim}}, findings)
		s := scoreOf(t, es.Claims, "c1")
		if s.Score != x.score || s.Band != x.band || !strings.Contains(strings.Join(s.Reasons, "; "), x.why) {
			t.Errorf("%s: %+v, want %d %s with %q", name, s, x.score, x.band, x.why)
		}
	}
	if evidenceStrength(nil, nil) != nil || evidenceStrength(&agent.Analysis{}, findings) != nil {
		t.Error("a run with no claims has a score")
	}
}

func TestEvidenceStrengthOfStatements(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Status: statusSupported, Sources: []string{"https://a.example/", "https://b.example/"}},
			{ID: "c2", Status: statusSupported, Sources: []string{"https://a.example/"}},
			{ID: "c3", Status: statusSupported, Computed: "m1", Sources: []string{"https://a.example/", "https://b.example/"}},
			{ID: "c4", Status: statusSupported, Sources: []string{"https://a.example/"}},
		},
		Computations: []agent.Computation{{ID: "m1", Op: "sum", Inputs: []string{"c1", "c2"}}},
		Conclusions: []agent.Recommendation{{Statement: "x", Claims: []string{"c1", "c3"}}, {Statement: "y", Claims: []string{"c1"}},
			{Statement: "z", Claims: []string{"c1"}, Blocked: "no"}, {Statement: "w", Claims: []string{"c4"}}},
		Conflicts: []agent.Conflict{{Claims: []string{"c4", "gone"}, Resolution: "unresolved"}},
	}
	es := evidenceStrength(a, []agent.Finding{okPage("https://a.example/"), okPage("https://b.example/")})
	for id, want := range map[string]int{"c1": 75, "c2": 60, "c3": 60, "c4": 45} {
		if s := scoreOf(t, es.Claims, id); s.Score != want {
			t.Errorf("%s: %+v, want %d", id, s, want)
		}
	}
	for id, want := range map[string]int{"k1": 60, "k2": 75, "k4": 45} {
		if s := scoreOf(t, es.Units, id); s.Score != want {
			t.Errorf("%s: %+v, want %d", id, s, want)
		}
	}
	if len(es.Units) != 3 {
		t.Errorf("a blocked statement has a score: %+v", es.Units)
	}
}

func TestAssertionStrengthIsTheWeakerOfLocatedQuotes(t *testing.T) {
	const page = "https://a.example/"
	findings := []agent.Finding{{URL: page, Content: "Early data suggest the tide may rise.", Status: "ok"}}
	quote := []agent.Evidence{{Source: page, Quote: "Early data suggest the tide may rise."}}
	for name, c := range map[string]struct {
		proposed, checked, want string
		status                  string
		evidence                []agent.Evidence
	}{
		"the checker's is weaker":  {"established", "tentative", "tentative", statusSupported, quote},
		"the analyzer's is weaker": {"speculative", "reported", "speculative", statusSupported, quote},
		"only the checker's":       {"", "reported", "reported", statusPartial, quote},
		"the checker gave none":    {"established", "", "", statusSupported, quote},
		"the quote is not located": {"tentative", "tentative", "", statusSupported, []agent.Evidence{{Source: page, Quote: "The tide will rise."}}},
		"not a supported claim":    {"tentative", "tentative", "", statusContradicted, quote},
	} {
		a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "The tide may rise.", Sources: []string{page}, AssertionStrength: c.proposed}}}
		fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: c.status, Evidence: c.evidence, AssertionStrength: c.checked}}}
		for range 2 { // governing again gives the same
			govern(a, fc, nil, findings, fetchedPages(findings))
			if got := a.Claims[0].AssertionStrength; got != c.want {
				t.Errorf("%s: %q, want %q", name, got, c.want)
			}
		}
	}
	// A checker that reads it firmer the second time is not held to its first.
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Sources: []string{page}, AssertionStrength: "established"}}}
	for _, s := range []string{"tentative", "reported"} {
		fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: statusSupported, Evidence: quote, AssertionStrength: s}}}
		govern(a, fc, nil, findings, fetchedPages(findings))
		if a.Claims[0].AssertionStrength != s {
			t.Errorf("settled again: %q, want %q", a.Claims[0].AssertionStrength, s)
		}
	}
}

func TestPromptsAskToKeepTheHedge(t *testing.T) {
	a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "The tide may rise.", Status: statusSupported, AssertionStrength: "tentative"}},
		Conclusions: []agent.Recommendation{{Statement: "The tide rises.", Claims: []string{"c1"}}}}
	if p := inferencePrompt(a, nil, premiseSources{}); !strings.Contains(p, "[assertion strength: tentative]") || !strings.Contains(p, "dropping the hedge") {
		t.Errorf("premise check:\n%s", p)
	}
	if p := checkedSummarizePrompt("q", a, &agent.FactCheckResult{}, nil, true); !strings.Contains(p, "[assertion strength: tentative]") || !strings.Contains(p, "keep the hedge") {
		t.Errorf("summary:\n%s", p)
	}
	// The checker reads the strength for itself, from the quotes.
	unchecked := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "The tide may rise.", AssertionStrength: "tentative"}}}
	if p := claimsToCheck(unchecked); strings.Contains(p, "assertion strength") {
		t.Errorf("the checker is told the analyzer's strength:\n%s", p)
	}
	a.Claims[0].AssertionStrength = "reported"
	if p := inferencePrompt(a, nil, premiseSources{}); strings.Contains(p, "hedge") {
		t.Errorf("a reported premise is called a hedge:\n%s", p)
	}
}

func TestAnalyzerSeesDates(t *testing.T) {
	f := okPage("https://a.example/")
	f.PageDates = agent.PageDates{Published: "2020-01-02", Modified: "2021-03-04"}
	if p := analyzePrompt("q", []agent.Finding{f, okPage("https://b.example/")}, nil); strings.Count(p, "(published 2020-01-02, updated 2021-03-04)") != 1 {
		t.Errorf("analyzer prompt:\n%s", p)
	}
}

func staleRun() (*agent.Analysis, *agent.FactCheckResult, []MetaCitation, []MetaPassage) {
	a := &agent.Analysis{
		Claims: []agent.Claim{
			{ID: "c1", Status: statusSupported, Sources: []string{"https://old.example/"}},
			{ID: "c2", Status: statusSupported, Sources: []string{"https://new.example/", "https://undated.example/"}},
			{ID: "c3", Status: statusContradicted, Sources: []string{"https://old.example/"}},
			{ID: "c4", Status: statusDisputed, Sources: []string{"https://old.example/", "https://new.example/"}},
			{ID: "c5", Status: statusContradicted, Sources: []string{"https://near.example/"}},
		},
		Conflicts: []agent.Conflict{{Claims: []string{"c1", "c2"}}, {Claims: []string{"c2", "c5"}}},
	}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c3"}, {ID: "c4"}, {ID: "c5"}}}
	cits := []MetaCitation{
		{URL: "https://old.example/", PageDates: agent.PageDates{Published: "2020-01-01", Modified: "2025-01-01"}},
		{URL: "https://near.example/", PageDates: agent.PageDates{Published: "2024-02-01"}},
		{URL: "https://new.example/", Paper: &agent.Paper{Published: "2024-06"}}, {URL: "https://undated.example/"},
	}
	at := func(v int, u string, located bool) MetaPassage {
		return MetaPassage{Verdict: v, Page: u, Located: located}
	}
	return a, fc, cits, []MetaPassage{at(0, "https://new.example/", true), at(1, "https://old.example/", true),
		at(1, "https://new.example/", true), at(2, "https://old.example/", false), at(2, "https://new.example/", true)}
}

func TestStaleConflicts(t *testing.T) {
	old, recent := DatedSource{"https://old.example/", "2020-01-01"}, DatedSource{"https://new.example/", "2024-06"}
	got := staleConflicts(staleRun())
	want := []StaleConflict{{[]string{"c1", "c2"}, old, recent}, {[]string{"c3"}, old, recent}, {[]string{"c4"}, old, recent}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestAuditShowsCalibration(t *testing.T) {
	a, fc, cits, passages := staleRun()
	a.Claims[0].AssertionStrength = "tentative"
	a.Conclusions = []agent.Recommendation{{Statement: "Tides rise.", Claims: []string{"c1"}}}
	fc.Verdicts[0].SweepNote = "Another page was said to contradict this"
	m := &Meta{Analysis: a, FactCheck: fc, Citations: cits, Passages: passages, Staleness: staleConflicts(a, fc, cits, passages),
		EvidenceStrength: evidenceStrength(a, []agent.Finding{okPage("https://old.example/")})}
	text := AuditText(m, AuditOptions{})
	for _, want := range []string{"assertion strength: tentative", "Evidence strength: 45/100, weak (1 distinct site or owner; conflicts with another claim)",
		"Evidence strength: 45/100, weak (set by claim #1)", "May be outdated: old.example (published 2020-01-01) conflicts with new.example (published 2024-06).",
		"published 2020-01-01, updated 2025-01-01", "Another page was said to contradict this"} {
		if !strings.Contains(text, want) {
			t.Errorf("the audit lacks %q:\n%s", want, text)
		}
	}
	if md := MetaMarkdown(m); strings.Contains(md, "Evidence strength") {
		t.Error("the report shows the score")
	}
	// A run saved before any of this loads, and shows none of it.
	var older Meta
	if err := json.Unmarshal([]byte(`{"version":"1","question":"q","citations":[{"url":"https://a.example/","status":"ok"}],"analysis":{"claims":[{"id":"c1","claim":"x","status":"supported"}]}}`), &older); err != nil {
		t.Fatal(err)
	}
	if text := AuditText(&older, AuditOptions{}); strings.Contains(text, "trength") || strings.Contains(text, "published") {
		t.Errorf("an older run's audit:\n%s", text)
	}
}

func TestDatesReachTheJSON(t *testing.T) {
	f := okPage("https://a.example/")
	f.Published = "2020-01-02"
	res := &agent.ResearchResult{Question: "q", Findings: []agent.Finding{f}, Analysis: &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Status: statusSupported, Sources: []string{f.URL}}}}}
	m := BuildMeta(res, nil, "quick", 0, 1)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"published":"2020-01-02"`) || !strings.Contains(string(raw), `"evidence_strength":{"claims":[{"id":"c1","score":60,"band":"moderate"`) {
		t.Errorf("the .json: %s", raw)
	}
	if got := m.savedFindings()[0].Published; got != "2020-01-02" {
		t.Errorf("a reshape loses the date: %q", got)
	}
}

// The verdict a run saves describes the quotes it has: a contradiction from the
// sweep brought its own and kept the strength of the ones it replaced.
func TestSweepBringsItsOwnAssertionStrength(t *testing.T) {
	const own, other = "https://a.example/", "https://b.example/"
	for _, strength := range []string{"tentative", ""} {
		findings := []agent.Finding{{URL: own, Content: "The sluice is open.", Status: "ok"}, {URL: other, Content: "The sluice may be shut.", Status: "ok"}}
		a := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "The sluice is open.", Sources: []string{own}}}}
		fc := &agent.FactCheckResult{
			Verdicts:      []agent.Verdict{{ID: "c1", Status: statusSupported, AssertionStrength: "established", Evidence: []agent.Evidence{{Source: own, Quote: "The sluice is open."}}}},
			SweepVerdicts: []agent.Verdict{{ID: "c1", Status: statusContradicted, AssertionStrength: strength, Evidence: []agent.Evidence{{Source: other, Quote: "The sluice may be shut."}}}},
		}
		govern(a, fc, nil, findings, fetchedPages(findings))
		raw, err := json.Marshal(BuildMeta(&agent.ResearchResult{Question: "q", Findings: findings, Analysis: a, FactCheck: fc}, nil, "quick", 0, 2))
		if err != nil {
			t.Fatal(err)
		}
		var m Meta
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if v := m.FactCheck.Verdicts[0]; v.Status != statusContradicted || v.AssertionStrength != strength {
			t.Errorf("saved verdict %s, strength %q; want contradicted, %q", v.Status, v.AssertionStrength, strength)
		}
	}
}
