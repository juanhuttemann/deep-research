package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func lintFindings() []agent.Finding {
	return []agent.Finding{
		{URL: "https://a.example/kiln", Title: "Kilns", Status: "ok", Content: "Kilns reach 1200 degrees."},
		{URL: "https://b.example/clay", Status: "degraded", Content: "Clay shrinks."},
		{URL: "https://never.example/x", Status: "unverified"},
		{URL: "https://arxiv.org/abs/2401.00001", Status: "ok", Content: "p", Paper: &agent.Paper{ArXiv: "2401.00001", DOI: "10.1234/kiln.5"}},
		{URL: "https://one.example/two", Status: "ok", Content: "p", Paper: &agent.Paper{DOI: "10.1234/two"}},
		{URL: "https://other.example/two", Status: "ok", Content: "p", Paper: &agent.Paper{DOI: "10.1234/two"}},
		{URL: "https://t.example/p?id=1&utm_source=x", Status: "ok", Content: "p"},
		{URL: "https://u.example/p?utm_source=x", Status: "ok", Content: "p"},
		{URL: "https://u.example/p?utm_source=y", Status: "ok", Content: "p"},
	}
}

func TestLintCitations(t *testing.T) {
	known := knownSources(lintFindings())
	for name, tc := range map[string]struct {
		in, want string
		repairs  int
	}{
		"source link kept":            {"Hot [Kilns](https://a.example/kiln#top \"t\").", "Hot [Kilns](https://a.example/kiln#top \"t\").", 0},
		"snippet source kept":         {"[Clay](http://b.example/clay/)", "[Clay](http://b.example/clay/)", 0},
		"paper by its DOI":            {"[Paper](https://doi.org/10.1234/kiln.5 \"t\").", "[Paper](https://arxiv.org/abs/2401.00001 \"t\").", 1},
		"paper at its publisher":      {"[Paper](<https://pub.example/doi/10.1234/kiln.5>)", "[Paper](<https://arxiv.org/abs/2401.00001>)", 1},
		"paper by reference":          {"[Paper][p] and [p].\n\n[p]: https://doi.org/10.1234/kiln.5\n", "[Paper][p] and [p].\n\n[p]: https://arxiv.org/abs/2401.00001\n", 2},
		"paper in a footnote":         {"Hot [^1].\n\n[^1]: [Paper](https://doi.org/10.1234/kiln.5)\n", "Hot [^1].\n\n[^1]: [Paper](https://arxiv.org/abs/2401.00001)\n", 1},
		"paper written out":           {"See https://doi.org/10.1234/kiln.5.", "See <https://arxiv.org/abs/2401.00001>.", 1},
		"paper read twice":            {"[Two](https://doi.org/10.1234/two)", "Two", 1},
		"source without its tracking": {"[T](https://t.example/p?id=1)", "[T](https://t.example/p?id=1&utm_source=x)", 1},
		"tracked twice":               {"[U](https://u.example/p)", "U", 1},
		"unread link":                 {"See [the **big** survey](https://stray.example/a_(b) \"x)\") now.", "See the **big** survey now.", 1},
		"never fetched source":        {"See [X](https://never.example/x).", "See X.", 1},
		"reference link":              {"See [X][s].\n\n[s]: https://stray.example/\n", "See X.\n\n", 1},
		"numbered reference":          {"Hot [1].\n\n[1]: https://stray.example/\n", "Hot .\n\n", 1},
		"address written out":         {"See https://www.stray.example/p and <https://stray.example/q>.", "See stray.example/p and stray.example/q.", 2},
		"www address":                 {"See (www.stray.example/p).", "See (stray.example/p).", 1},
		"image":                       {"A ![kiln](https://stray.example/k.png) here.", "A kiln here.", 1},
		"linked image":                {"[![kiln](https://stray.example/k.png)](https://stray.example/)", "kiln", 2},
		"malformed target":            {"Hot [Kilns](c1).", "Hot Kilns.", 1},
		"numbers":                     {"Hot [3]. Hotter [1, 4], hottest [2-5][^6].", "Hot. Hotter, hottest.", 4},
		"ids":                         {"Hot [c1], (c2, c3) and [1.2].", "Hot, and.", 3},
		"foreign marker":              {"Hot【3†source】.", "Hot.", 1},
		"id in a link's words":        {"[Kilns (c1)](https://a.example/kiln)", "[Kilns](https://a.example/kiln)", 1},
		"code kept":                   {"Use `a[1]` and `[x](https://stray.example)`.\n\n```\nb[2] (c1)\n```\n", "Use `a[1]` and `[x](https://stray.example)`.\n\n```\nb[2] (c1)\n```\n", 0},
		"quoted edit kept":            {"It says “after [3] days it cools”.", "It says “after [3] days it cools”.", 0},
		"interval kept":               {"A score in [1, 5] or [0, 1].", "A score in [1, 5] or [0, 1].", 0},
		"year and words kept":         {"In [2024] the [sic] kiln.", "In [2024] the [sic] kiln.", 0},
		"own source list kept":        {"Hot [1].\n\n[1] Kilns, https://a.example/kiln\n", "Hot [1].\n\n[1] Kilns, https://a.example/kiln\n", 0},
		"footnote of a stray":         {"Hot [^1].\n\n[^1]: [Big survey](https://stray.example/)\n", "Hot.\n\nBig survey", 3},
		"one-word stray footnote":     {"Hot [^1].\n\n[^1]: [Survey](https://stray.example/)\n", "Hot .\n\n", 1},
		"footnote of a source":        {"Hot [^1].\n\n[^1]: [Kilns](https://a.example/kiln)\n", "Hot [^1].\n\n[^1]: [Kilns](https://a.example/kiln)\n", 0},
		"footnote with no link":       {"Hot [^1].\n\n[^1]: Measured cold.\n", "Hot [^1].\n\n[^1]: Measured cold.\n", 0},
		"definitions apart":           {"[X][s] [Y][k].\n\n[s]: https://stray.example/a \"t\"\n[k]: https://a.example/kiln\n", "X [Y][k].\n\n[k]: https://a.example/kiln\n", 1},
		"definition used twice":       {"[X][s] [Y][s].\n\n[s]: <https://stray.example/a>\n\nEnd.", "X Y.\n\n\nEnd.", 2},
		"place in the report":         {"[above](#top) [mail](mailto:x@a.example)", "[above](#top) [mail](mailto:x@a.example)", 0},
		"in a table":                  {"| a | b |\n| --- | --- |\n| [x](https://stray.example) [2] | y |\n", "| a | b |\n| --- | --- |\n| x | y |", 2},
		"code in a link's words":      {"[`f[0]`](https://stray.example)", "`f[0]`", 1},
		"bracket in link's words":     {`[a \] b](<https://stray.example/x y>) c`, `a \] b c`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			got, repairs := lintCitations(tc.in, known)
			if got != tc.want || len(repairs) != tc.repairs {
				t.Errorf("got %q, %+v\nwant %q, %d repairs", got, repairs, tc.want, tc.repairs)
			}
			if again, more := lintCitations(got, known); again != got || len(more) > 0 {
				t.Errorf("linted twice: %q, %+v", again, more)
			}
		})
	}
}

// A run that fetched nothing links only sources never fetched, and says so.
func TestLintKeepsLinksOfARunWithoutSearch(t *testing.T) {
	known := knownSources([]agent.Finding{{URL: "https://never.example/x", Status: "unverified"}})
	in := "[X](https://never.example/x) [Y](https://stray.example)"
	got, repairs := lintCitations(in, known)
	if got != "[X](https://never.example/x) Y" || len(repairs) != 1 {
		t.Errorf("got %q, %+v", got, repairs)
	}
}

// citingAssistant writes summary for the report call and for an instant answer.
func citingRun(t *testing.T, instant bool) *agent.ResearchResult {
	t.Helper()
	const body = "Kilns are hot [4]. See [a survey](https://stray.example/s) and [Kilns](https://a.example/kiln)."
	f := &fakeAssistant{summary: "## Why\n\n" + body, answer: body,
		findings: map[string][]agent.Finding{"kilns": lintFindings()[:1]}}
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Kilns", Query: "kilns"}})
	plan.Question, plan.Instant = "How hot are kilns?", instant
	res, err := NewDriver(f, &MultiSink{}, nil, 1).Run(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunsRecordCitationRepairs(t *testing.T) {
	for _, instant := range []bool{false, true} {
		res := citingRun(t, instant)
		r := res.Summary.Report
		if strings.Contains(r, "[4]") || strings.Contains(r, "stray.example") || !strings.Contains(r, "(https://a.example/kiln)") {
			t.Errorf("instant %v: report = %q", instant, r)
		}
		m := BuildMeta(res, nil, "quick", 0, 1)
		want := []agent.CitationRepair{{Kind: "link", Text: "a survey", URL: "https://stray.example/s"}, {Kind: "marker", Text: "[4]"}}
		if !slices.Equal(m.CitationRepairs, want) {
			t.Errorf("instant %v: repairs = %+v", instant, m.CitationRepairs)
		}
		audit := AuditText(&m, AuditOptions{})
		for _, s := range []string{"CITATION REPAIRS (2)", "Link made plain text: a survey", "https://stray.example/s", "Marker removed: [4]"} {
			if !strings.Contains(audit, s) {
				t.Errorf("instant %v: audit has no %q", instant, s)
			}
		}
	}
	if s := AuditText(&Meta{}, AuditOptions{}); strings.Contains(s, "CITATION REPAIRS") {
		t.Error("a run with no repairs has the section")
	}
}

// A link to a paper's DOI, where the run read its preprint, was kept: the
// source was listed as not cited and drsh verify called the link foreign.
func TestPaperLinksGoToThePageTheRunRead(t *testing.T) {
	const read, doi = "https://arxiv.org/abs/2401.00001", "https://doi.org/10.1234/kiln.5"
	findings := lintFindings()[:4]
	sum := &agent.Summary{Report: "## Why\n\nHot, says [the paper](" + doi + ")."}
	lintSummary(sum, "", findings)
	m := BuildMeta(&agent.ResearchResult{Findings: findings, Summary: sum}, nil, "quick", 0, 4)
	if !strings.Contains(m.Report, "[the paper]("+read+")") {
		t.Errorf("report = %q", m.Report)
	}
	if want := []agent.CitationRepair{{Kind: "address", Text: "the paper", URL: doi, To: read}}; !slices.Equal(m.CitationRepairs, want) {
		t.Errorf("repairs = %+v, want %+v", m.CitationRepairs, want)
	}
	for _, c := range m.Citations {
		if c.Cited != (c.URL == read) {
			t.Errorf("%s: cited = %v", c.URL, c.Cited)
		}
	}
	if cs := newVerifier(&m).savedCitations(); len(cs) != 1 || cs[0].URL != read || cs[0].Status != CheckVerified {
		t.Errorf("verify: %+v", cs)
	}
	audit := AuditText(&m, AuditOptions{})
	for _, s := range []string{"Link sent to the page the run read: the paper", doi, "→ " + read} {
		if !strings.Contains(audit, s) {
			t.Errorf("audit has no %q", s)
		}
	}
}
