package ui

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

const (
	alphaPage = "https://alpha.example/spec"
	betaPage  = "https://beta.example/spec"
	rivalPage = "https://rival.example/test"
)

// kilnCase is a checked comparison of two invented kilns: a price the sources
// agree on, one they disagree on, a claim that failed and a gap.
func kilnCase() ([]agent.Finding, *agent.Analysis, *agent.FactCheckResult) {
	findings := []agent.Finding{
		{URL: alphaPage, Title: "Alpha", Status: "ok", Content: "Alpha costs 900 euros. Alpha reaches 1200 degrees."},
		{URL: betaPage, Title: "Beta", Status: "ok", Content: "Beta costs 700 euros."},
		{URL: rivalPage, Title: "Test", Status: "ok", Content: "In our test Alpha reached only 1050 degrees. Beta took nine hours to cool."},
	}
	a := &agent.Analysis{
		Answer: "UNCHECKED PROSE", Confidence: "high",
		Claims: []agent.Claim{
			{ID: "c1", Text: "Alpha costs 900 euros", Option: "Alpha", Criterion: "Price", Sources: []string{alphaPage}},
			{ID: "c2", Text: "Beta costs 700 euros", Option: "Beta", Criterion: "price", Sources: []string{betaPage}},
			{ID: "c3", Text: "Alpha reaches 1200 degrees", Option: "Alpha", Criterion: "Top heat", Sources: []string{alphaPage}},
			{ID: "c4", Text: "Alpha reached 1050 degrees in a test", Option: "Alpha", Criterion: "Top heat", Sources: []string{rivalPage}},
			{ID: "c5", Text: "Beta cools in an hour", Option: "Beta", Criterion: "Cooling", Sources: []string{betaPage}},
		},
		Conclusions: []agent.Recommendation{{Statement: "Beta costs less than Alpha", Claims: []string{"c1", "c2"}}},
		Conflicts:   []agent.Conflict{{Claims: []string{"c3", "c4"}, Resolution: "c3 holds"}},
		Gaps:        []string{"how long either lasts"},
	}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{
		verdict("c1", "supported", alphaPage, "Alpha costs 900 euros."),
		verdict("c2", "supported", betaPage, "Beta costs 700 euros."),
		verdict("c3", "supported", alphaPage, "Alpha reaches 1200 degrees."),
		verdict("c4", "supported", rivalPage, "Alpha reached only 1050 degrees."),
		verdict("c5", "contradicted", rivalPage, "Beta took nine hours to cool."),
	}, Inferences: follows("k1")}
	governAll(a, fc, nil, findings)
	return findings, a, fc
}

func kilnTable(columns ...string) (*agent.Analysis, *ReportTable) {
	findings, a, fc := kilnCase()
	return a, buildTable(a, fc, runPassages(fc, findings), columns, "Kilns")
}

func statuses(t *ReportTable) [][]string {
	var out [][]string
	for _, r := range t.Rows {
		row := []string{r.Item}
		for _, c := range r.Cells {
			row = append(row, c.Status)
		}
		out = append(out, row)
	}
	return out
}

func TestTableTellsMissingDisputedAndUnconfirmedApart(t *testing.T) {
	a, table := kilnTable("Price", "Top heat", "Cooling", "Weight")
	want := [][]string{
		{"Alpha", cellSupported, cellDisputed, cellMissing, cellMissing},
		{"Beta", cellSupported, cellMissing, cellUnconfirmed, cellMissing},
	}
	if got := statuses(table); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}
	md := comparisonSection(a, table)
	for _, s := range []string{
		"| Option | Price | Top heat | Cooling | Weight |",
		"Alpha costs 900 euros [alpha.example](" + alphaPage + ")",
		"**Disputed**: Alpha reaches 1200 degrees [alpha.example](" + alphaPage + ") / Alpha reached 1050 degrees in a test [rival.example](" + rivalPage + ")",
		"| Not found in sources | Not confirmed | Not found in sources |",
	} {
		if !strings.Contains(md, s) {
			t.Errorf("table has no %q:\n%s", s, md)
		}
	}
	// A claim that failed is never printed, nor any claim's ID.
	if strings.Contains(md, "in an hour") || strings.Contains(md, "c3") {
		t.Errorf("table prints a failed claim or an ID:\n%s", md)
	}
}

// The check may dispute one claim with no claim of the analysis against it:
// the other side is then the passage it quoted.
func TestTableQuotesTheOtherSideOfADisputedClaim(t *testing.T) {
	findings, a, fc := kilnCase()
	a.Conflicts = nil
	a.Claims = a.Claims[:3]
	a.Claims[2].Status = statusDisputed
	fc.Verdicts = []agent.Verdict{verdict("c3", "disputed", rivalPage, "Alpha reached only 1050 degrees.")}
	md := comparisonSection(a, buildTable(a, fc, runPassages(fc, findings), []string{"Top heat"}, "Kilns"))
	if want := "**Disputed**: Alpha reaches 1200 degrees [alpha.example](" + alphaPage + ") / “Alpha reached only 1050 degrees.” [rival.example](" + rivalPage + ")"; !strings.Contains(md, want) {
		t.Errorf("no %q in:\n%s", want, md)
	}
}

// A side the fact-check rejected settles the disagreement.
func TestTableDropsARejectedSide(t *testing.T) {
	_, a, fc := kilnCase()
	a.Claims[3].Status = statusContradicted
	table := buildTable(a, fc, nil, []string{"Top heat"}, "Kilns")
	if c := table.Rows[0].Cells[0]; c.Status != cellSupported || len(c.Values) != 1 || c.Values[0].Claim != "c3" {
		t.Errorf("cell = %+v", c)
	}
}

func TestTableTakesTheClaimsOwnCriteria(t *testing.T) {
	_, table := kilnTable()
	if want := []string{"Price", "Top heat", "Cooling"}; !slices.Equal(table.Columns, want) {
		t.Errorf("columns = %q, want %q", table.Columns, want)
	}
	bare := &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "Kilns are hot", Status: statusSupported}}}
	table = buildTable(bare, nil, nil, nil, "Kilns")
	if got := statuses(table); len(got) != 1 || got[0][0] != "Kilns" || table.Columns[0] != otherColumn {
		t.Errorf("a run that compares nothing: %q %v", table.Columns, got)
	}
}

// kilnAssistant answers the pipeline's calls with kilnCase's.
type kilnAssistant struct {
	*fakeAssistant
	err    error
	prompt string
	calls  int
	// change edits the case the analysis and the check answer with, and
	// writer, when set, answers the report call.
	change func(*agent.Analysis, *agent.FactCheckResult)
	writer agent.Assistant
	// alpha is the address of the alpha page, when it is another.
	alpha string
	// analyzeErr fails the analysis, checkErr the check, and spent is what
	// the run has spent of its caps.
	analyzeErr, checkErr error
	spent                agent.Spending
}

func (k *kilnAssistant) Spending() agent.Spending { return k.spent }

func (k *kilnAssistant) answers() (*agent.Analysis, *agent.FactCheckResult) {
	_, a, fc := kilnCase()
	if k.change != nil {
		k.change(a, fc)
	}
	return a, fc
}

func (k *kilnAssistant) Analyze(ctx tctx, p string) (*agent.Analysis, error) {
	k.analyzed = p
	if k.analyzeErr != nil {
		return nil, k.analyzeErr
	}
	a, _ := k.answers()
	for i := range a.Claims {
		a.Claims[i].Status, a.Claims[i].Note = "", ""
	}
	return a, nil
}

func (k *kilnAssistant) FactCheck(ctx tctx, p string) (*agent.FactCheckResult, error) {
	if k.checkErr != nil {
		return nil, k.checkErr
	}
	_, fc := k.answers()
	return fc, nil
}

func (k *kilnAssistant) Summarize(ctx tctx, p string) (*agent.Summary, error) {
	k.calls++
	k.prompt = p
	if k.err != nil {
		return nil, k.err
	}
	if k.writer != nil {
		return k.writer.Summarize(ctx, p)
	}
	return &agent.Summary{Report: "## Why it matters\n\nPrice decides."}, nil
}

func runKilns(t *testing.T, spec ReportSpec, err error) (*kilnAssistant, *Meta, RunResult) {
	t.Helper()
	return runKilnsWith(t, spec, &kilnAssistant{err: err})
}

func runKilnsWith(t *testing.T, spec ReportSpec, k *kilnAssistant) (*kilnAssistant, *Meta, RunResult) {
	t.Helper()
	findings, _, _ := kilnCase()
	findings[0].URL = cmp.Or(k.alpha, alphaPage)
	// Every page is fetched: a page with no signal of its own is unverified.
	var signals []agent.SourceSignal
	for _, f := range findings {
		signals = append(signals, agent.SourceSignal{URL: f.URL, Status: "ok"})
	}
	const wide = "Alpha or Beta kiln? Kilns" // the topic's second search
	k.fakeAssistant = &fakeAssistant{
		findings: map[string][]agent.Finding{"kilns": findings, wide: findings},
		signals:  map[string][]agent.SourceSignal{"kilns": signals, wide: signals}}
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Kilns", Query: "kilns"}})
	plan.Question, plan.NoFollowUps, plan.Report = "Alpha or Beta kiln?", true, spec
	var out bytes.Buffer
	res, rerr := Run(t.Context(), Options{Question: plan.Question, Plan: plan, Assistant: k, OutDir: t.TempDir(), Quiet: true, Stdout: &out, Stderr: &out})
	if rerr != nil {
		t.Fatal(rerr)
	}
	m, lerr := LoadMeta(res.JSONPath)
	if lerr != nil {
		t.Fatal(lerr)
	}
	return k, m, res
}

func TestColumnsReachTheAnalysisAndTheReportCall(t *testing.T) {
	k, _, _ := runKilns(t, ReportSpec{Format: "table", Columns: "Price,Top heat,Weight"}, nil)
	if !strings.Contains(k.analyzed, `"Price", "Top heat", "Weight"`) {
		t.Error("the analysis was not told the columns")
	}
	if !strings.Contains(k.prompt, "Do not write that table") || strings.Contains(k.prompt, "Lead with tables") {
		t.Errorf("the report call's shape = %q", k.prompt[strings.Index(k.prompt, "Report shape"):])
	}
}

func TestRunWithColumnsWritesTheTable(t *testing.T) {
	spec := ReportSpec{Format: "table", Columns: "Price,Top heat,Weight"}
	_, m, res := runKilns(t, spec, nil)
	answer, table, why := strings.Index(m.Report, "## Answer"), strings.Index(m.Report, "## Comparison"), strings.Index(m.Report, "## Why it matters")
	if answer != 0 || table < answer || why < table {
		t.Fatalf("sections at %d, %d, %d:\n%s", answer, table, why, m.Report)
	}
	if m.ReportSpec != spec || m.Table == nil || len(m.Table.Rows) != 2 || !slices.Contains(m.Table.Rows[0].Sources, rivalPage) {
		t.Fatalf("spec %+v, table %+v", m.ReportSpec, m.Table)
	}
	if v := m.Table.Rows[0].Cells[1].Values; len(v) != 2 || v[0].Claim != "c3" || v[1].Claim != "c4" {
		t.Errorf("the disputed cell's claims = %+v", v)
	}
	if md, err := os.ReadFile(res.MDPath); err != nil || !strings.Contains(string(md), "**Disputed**: ") {
		t.Errorf("the .md has no table: %v", err)
	}
}

// Without columns the model writes the tables, and the .json has the rows.
func TestTableRunWithoutColumns(t *testing.T) {
	k, m, _ := runKilns(t, ReportSpec{Format: "table"}, nil)
	if strings.Contains(m.Report, "## Comparison") || !strings.Contains(k.prompt, "Lead with tables") || strings.Contains(k.analyzed, "row for each option") {
		t.Error("a table run without columns changed")
	}
	if m.Table == nil || !slices.Equal(m.Table.Columns, []string{"Price", "Top heat", "Cooling"}) {
		t.Errorf("table = %+v", m.Table)
	}
	if _, m, _ = runKilns(t, ReportSpec{}, nil); m.Table != nil {
		t.Error("a standard run saved a table")
	}
}

func TestExportCSV(t *testing.T) {
	_, m, res := runKilns(t, ReportSpec{Format: "table", Columns: "Price,Top heat,Weight"}, nil)
	file := filepath.Join(t.TempDir(), "kilns.csv")
	written, err := ExportRun(res.JSONPath, ExportOptions{CSV: file})
	if err != nil || !slices.Equal(written, []string{file}) {
		t.Fatalf("written %v, %v", written, err)
	}
	data, _ := os.ReadFile(file)
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) != 3 || len(rows[0]) != 13 {
		t.Fatalf("%v:\n%s", err, data)
	}
	if want := []string{"Alpha", "Alpha costs 900 euros", "supported", "c1", alphaPage,
		"Disputed: Alpha reaches 1200 degrees / Alpha reached 1050 degrees in a test", "disputed", "c3 c4", alphaPage + " " + rivalPage,
		"Not found in sources", "missing", "", ""}; !slices.Equal(rows[1], want) {
		t.Errorf("row = %q\nwant  %q", rows[1], want)
	}
	// A run saved before the table was kept has it made from its claims.
	want := m.Table
	m.Table = nil
	got, _ := json.Marshal(m.table())
	if w, _ := json.Marshal(want); !bytes.Equal(got, w) {
		t.Errorf("rebuilt %s\nsaved %s", got, w)
	}

	_, _, standard := runKilns(t, ReportSpec{}, nil)
	md := filepath.Join(t.TempDir(), "x.md")
	if written, err := ExportRun(standard.JSONPath, ExportOptions{CSV: file, MD: md}); err == nil || len(written) > 0 {
		t.Errorf("a run in another format: %v, %v", written, err)
	}
	if _, err := os.Stat(md); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused export wrote the .md")
	}
	if _, err := ExportRun(res.JSONPath, ExportOptions{CSV: file, MD: file}); err == nil {
		t.Error("two exports in one file were taken")
	}
}

func TestCSVCellsAreNoFormulas(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", " @x": "' @x", "-5%": "'-5%", "\t=x": "'\t=x", "a=b": "a=b", "": ""} {
		if got := plainCell(in); got != want {
			t.Errorf("plainCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReshapeColumns(t *testing.T) {
	_, m, res := runKilns(t, ReportSpec{}, nil)
	reshape := func(columns string) (RunResult, string, error) {
		var errOut bytes.Buffer
		r, err := Reshape(t.Context(), Options{Assistant: &kilnAssistant{fakeAssistant: &fakeAssistant{}}, Quiet: true,
			Report: ReportSpec{Format: "table", Columns: columns}, Stdout: &bytes.Buffer{}, Stderr: &errOut}, res.JSONPath, m)
		return r, errOut.String(), err
	}
	r, warned, err := reshape("Price,Weight")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warned, "about Weight; its claims are about: Price, Top heat, Cooling") {
		t.Errorf("warning = %q", warned)
	}
	got, err := LoadMeta(r.JSONPath)
	if err != nil || got.Table == nil || !strings.Contains(got.Report, "## Comparison") {
		t.Fatalf("%v: %+v", err, got)
	}
	// None of them in the run: refused before the call is paid for.
	if _, _, err := reshape("Weight"); err == nil || !strings.Contains(err.Error(), "Price, Top heat, Cooling") {
		t.Errorf("err = %v", err)
	}
}

// A run's own columns are not held to its claims again: one whose sources
// covered none of them could not be made shorter.
func TestReshapeKeepsTheRunsColumns(t *testing.T) {
	spec := ReportSpec{Format: "table", Columns: "Weight"}
	_, m, res := runKilns(t, spec, nil)
	spec.Words = 300
	_, err := Reshape(t.Context(), Options{Assistant: &kilnAssistant{fakeAssistant: &fakeAssistant{}}, Quiet: true,
		Report: spec, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, res.JSONPath, m)
	if err != nil {
		t.Error(err)
	}
}

// thirdPrice has the check dispute c1, which c2 is already named against, with
// a passage of a page neither cites.
func thirdPrice(a *agent.Analysis, fc *agent.FactCheckResult) {
	a.Claims[1] = agent.Claim{ID: "c2", Text: "Alpha costs 700 euros", Option: "Alpha", Criterion: "Price", Sources: []string{betaPage}, Status: statusSupported}
	a.Claims[0].Status = statusDisputed
	a.Conflicts = append(a.Conflicts, agent.Conflict{Claims: []string{"c1", "c2"}})
	fc.Verdicts[0] = agent.Verdict{ID: "c1", Status: statusDisputed, Reason: "r", Evidence: []agent.Evidence{
		{Source: betaPage, Quote: "Beta costs 700 euros."}, {Source: rivalPage, Quote: "In our test Alpha reached only 1050 degrees."}}}
}

// The check may find a third side of a disagreement the analysis named two of.
func TestNamedConflictKeepsWhatTheCheckFoundAgainstIt(t *testing.T) {
	const third = "In our test Alpha reached only 1050 degrees."
	spec := ReportSpec{Format: "table", Columns: "Price"}
	for _, failed := range []error{nil, errors.New("timeout")} {
		_, m, _ := runKilnsWith(t, spec, &kilnAssistant{err: failed, change: thirdPrice})
		shown := "Alpha costs 900 euros [alpha.example](" + alphaPage + ") / Alpha costs 700 euros [beta.example](" + betaPage + ") / “" +
			third + "” [rival.example](" + rivalPage + ")"
		if !strings.Contains(m.Report, shown) {
			t.Errorf("err %v: no %q in:\n%s", failed, shown, m.Report)
		}
		if failed != nil && !strings.Contains(m.Report, "- Alpha costs 900 euros. [alpha.example]("+alphaPage+")\n  - Alpha costs 700 euros. [beta.example]("+betaPage+")\n  - “"+third) {
			t.Errorf("the fallback's disagreements lost a side:\n%s", m.Report)
		}
		// c2's own quote is c2's, and not a side again.
		if v := m.Table.Rows[0].Cells[0].Values; len(v) != 3 || !v[2].Quote || !slices.Equal(v[2].Sources, []string{rivalPage}) {
			t.Errorf("values = %+v", v)
		}
		if data, err := tableCSV(m); err != nil || !strings.Contains(string(data), third) || !strings.Contains(string(data), rivalPage) {
			t.Errorf("CSV: %v\n%s", err, data)
		}
	}
}

// proseOnly is an analysis that skipped the structure: the check split it into
// one statement a page holds and one none does.
func proseOnly(a *agent.Analysis, fc *agent.FactCheckResult) {
	*a = agent.Analysis{Answer: "Alpha costs 900 euros. Alpha lasts forty years.", Confidence: "high", Gaps: []string{"how long either lasts"}}
	*fc = agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "p1", Claim: "Alpha costs 900 euros", Status: statusSupported, Reason: "stated", Evidence: []agent.Evidence{{Source: alphaPage, Quote: "Alpha costs 900 euros."}}},
		{ID: "p1", Claim: "Alpha lasts forty years", Status: statusSupported, Reason: "stated", Evidence: []agent.Evidence{{Source: alphaPage, Quote: "Alpha lasts forty years."}}},
	}}
}

func TestColumnsStayInARunWithNoClaims(t *testing.T) {
	timeout := errors.New("timeout")
	unparsed := func(a *agent.Analysis, fc *agent.FactCheckResult) {
		proseOnly(a, fc)
		*fc = agent.FactCheckResult{Raw: true, Unverified: []string{"I could not check this."}}
	}
	for name, tc := range map[string]struct {
		k    *kilnAssistant
		note string
	}{
		"prose checked":                 {&kilnAssistant{change: proseOnly}, proseCheckedNote},
		"prose checked, no report":      {&kilnAssistant{change: proseOnly, err: timeout}, proseCheckedNote},
		"check failed, no report":       {&kilnAssistant{change: proseOnly, checkErr: timeout, err: timeout}, noClaimsNote},
		"check unparseable, no report":  {&kilnAssistant{change: unparsed, err: timeout}, noClaimsNote},
		"malformed analysis, no report": {&kilnAssistant{checkErr: timeout, err: timeout, change: func(a *agent.Analysis, _ *agent.FactCheckResult) { *a = agent.Analysis{} }}, noClaimsNote},
	} {
		t.Run(name, func(t *testing.T) { assertEmptyTable(t, tc.k, tc.note) })
	}
}

func assertEmptyTable(t *testing.T, k *kilnAssistant, note string) {
	t.Helper()
	_, m, res := runKilnsWith(t, ReportSpec{Format: "table", Columns: "Price,License"}, k)
	head := "| Option | Price | License |\n| --- | --- | --- |\n\n_No checked claims to fill this table._"
	md, err := os.ReadFile(res.MDPath)
	if err != nil || strings.Count(string(md), head) != 1 || !strings.Contains(m.Report, strings.TrimSpace(note)) {
		t.Errorf("%v: no empty table, or no notice, in:\n%s", err, md)
	}
	if m.Table == nil || !slices.Equal(m.Table.Columns, []string{"Price", "License"}) || len(m.Table.Rows) != 0 {
		t.Errorf("table = %+v", m.Table)
	}
	if pdf, err := os.ReadFile(res.PDFPath); err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Errorf(".pdf: %v", err)
	}
	file := filepath.Join(t.TempDir(), "x.csv")
	if _, err := ExportRun(res.JSONPath, ExportOptions{CSV: file}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(file)
	if rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll(); err != nil || len(rows) != 1 || len(rows[0]) != 9 || rows[0][5] != "License" {
		t.Errorf("%v:\n%s", err, data)
	}
}

// A run that ended before it had an analysis lost the columns asked for in
// every file, and its CSV was refused.
func TestColumnsStayInARunWithNoAnalysis(t *testing.T) {
	const gathered = "Only the sources the run gathered remain"
	for name, change := range map[string]func(*kilnAssistant){
		"analysis failed": func(k *kilnAssistant) { k.analyzeErr = errors.New("500 server error") },
		"capped before it": func(k *kilnAssistant) {
			k.spent = agent.Spending{Tokens: 5000, Budget: agent.Budget{MaxTokens: 1000}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := &kilnAssistant{}
			change(k)
			assertEmptyTable(t, k, gathered)
			// With no columns asked for there is nothing to make a table of.
			_, m, res := runKilnsWith(t, ReportSpec{Format: "table"}, k)
			if m.Analysis != nil || m.Error == "" || m.Table != nil || strings.Contains(m.Report, "## Comparison") {
				t.Errorf("error %q, analysis %+v, table %+v", m.Error, m.Analysis, m.Table)
			}
			if _, err := ExportRun(res.JSONPath, ExportOptions{CSV: filepath.Join(t.TempDir(), "x.csv")}); err == nil {
				t.Error("a run with no table was exported as CSV")
			}
		})
	}
}

// coolingOnRival has the check confirm a claim that cites the beta page on the
// rival one, which another claim of its batch cites.
func coolingOnRival(more ...agent.Evidence) func(*agent.Analysis, *agent.FactCheckResult) {
	return func(a *agent.Analysis, fc *agent.FactCheckResult) {
		a.Claims[4].Text = "Beta cools in nine hours"
		fc.Verdicts[4] = verdict("c5", statusSupported, rivalPage, "Beta took nine hours to cool.")
		fc.Verdicts[4].Evidence = append(fc.Verdicts[4].Evidence, more...)
	}
}

// The check found a claim on another page than the one the analyzer listed:
// the report, the table and the CSV credited the listed one, which does not
// state it, and the fallback dropped the quote.
func TestClaimsAreCreditedToThePageTheyWereFoundOn(t *testing.T) {
	spec := ReportSpec{Format: "table", Columns: "Price,Cooling"}
	for _, err := range []error{errors.New("timeout"), nil} {
		_, m, _ := runKilnsWith(t, spec, &kilnAssistant{change: coolingOnRival(), err: err})
		link := " [rival.example](" + rivalPage + ")"
		if want := "- Beta cools in nine hours." + link + ": “Beta took nine hours to cool.”\n"; err != nil && !strings.Contains(m.Report, want) {
			t.Errorf("no %q in:\n%s", want, m.Report)
		}
		if want := "| Beta cools in nine hours" + link + " |"; !strings.Contains(m.Report, want) {
			t.Errorf("no %q in:\n%s", want, m.Report)
		}
		row := m.Table.Rows[1]
		if v := row.Cells[1].Values; len(v) != 1 || !slices.Equal(v[0].Sources, []string{rivalPage}) || !slices.Equal(row.Sources, []string{betaPage, rivalPage}) {
			t.Errorf("row = %+v", row)
		}
		data, cerr := tableCSV(m)
		if want := "Beta cools in nine hours,supported,c5," + rivalPage + "\n"; cerr != nil || !strings.Contains(string(data), want) {
			t.Errorf("%v: no %q in:\n%s", cerr, want, data)
		}
		// The analysis keeps what the analyzer listed.
		if c := m.Analysis.Claims[4]; !slices.Equal(c.Sources, []string{betaPage}) {
			t.Errorf("claim = %+v", c)
		}
	}
	// Of two pages, the quote names its own.
	_, m, _ := runKilnsWith(t, ReportSpec{}, &kilnAssistant{err: errors.New("timeout"),
		change: coolingOnRival(agent.Evidence{Source: betaPage, Quote: "Beta costs 700 euros."})})
	want := "- Beta cools in nine hours. [rival.example](" + rivalPage + ") [beta.example](" + betaPage + "): “Beta took nine hours to cool.” [rival.example](" + rivalPage + ")\n"
	if !strings.Contains(m.Report, want) {
		t.Errorf("no %q in:\n%s", want, m.Report)
	}
}

// A computed claim rests on the pages its inputs were found on.
func TestComputedClaimsAreCreditedToTheirInputsPages(t *testing.T) {
	a := &agent.Analysis{
		Claims: []agent.Claim{{ID: "c1", Status: statusSupported, Sources: []string{alphaPage}}, {ID: "c2", Status: statusSupported, Sources: []string{betaPage}},
			{ID: "c3", Status: statusSupported, Computed: "m1", Sources: []string{alphaPage, betaPage}}},
		Computations: []agent.Computation{{ID: "m1", Inputs: []string{"c1", "c2"}}},
	}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c1", statusSupported, rivalPage, "x")}}
	got := credited(a, fc, []MetaPassage{{Page: rivalPage, Quote: "x", Located: true}}).Claims
	if !slices.Equal(got[0].Sources, []string{rivalPage}) || !slices.Equal(got[1].Sources, []string{betaPage}) || !slices.Equal(got[2].Sources, []string{rivalPage, betaPage}) {
		t.Errorf("claims = %+v", got)
	}
}

// The check accepts a quote whose source lost its tracking parameter; the
// report and the table then had neither the quote nor its page.
func TestQuotesAreFoundWithoutTheTrackingParameter(t *testing.T) {
	const tracked = alphaPage + "?srsltid=abc"
	_, m, _ := runKilnsWith(t, ReportSpec{}, &kilnAssistant{alpha: tracked, change: proseOnly, err: errors.New("timeout")})
	if want := "- Alpha costs 900 euros. [alpha.example](" + tracked + "): “Alpha costs 900 euros.”"; !strings.Contains(m.Report, want) {
		t.Errorf("no %q in:\n%s", want, m.Report)
	}
	if p := m.Passages[0]; !p.Located || p.Page != tracked {
		t.Errorf("passage = %+v", p)
	}
	// c2 is disputed by what the alpha page says.
	_, m, _ = runKilnsWith(t, ReportSpec{Format: "table", Columns: "Price"}, &kilnAssistant{alpha: tracked, change: func(_ *agent.Analysis, fc *agent.FactCheckResult) {
		fc.Verdicts[1] = verdict("c2", statusDisputed, alphaPage, "Alpha costs 900 euros.")
	}})
	data, err := tableCSV(m)
	if v := m.Table.Rows[1].Cells[0].Values; err != nil || len(v) != 2 || !slices.Equal(v[1].Sources, []string{tracked}) ||
		!strings.Contains(m.Report, "“Alpha costs 900 euros.” [alpha.example]("+tracked+")") || !strings.Contains(string(data), tracked) {
		t.Errorf("%v: values %+v\n%s\n%s", err, v, m.Report, data)
	}
}

// A quote found only in a page's title backs a statement of a prose analysis
// too: the statement keeps its source.
func TestProseClaimQuotedFromATitleKeepsItsSource(t *testing.T) {
	findings := []agent.Finding{{URL: alphaPage, Title: "Alpha kiln handbook", Status: "ok", Content: "Fire slowly."}}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("p1", statusSupported, alphaPage, "Alpha kiln handbook")}}
	a, _ := proseClaims(&agent.Analysis{Answer: "x"}, fc, findings)
	if c := a.Claims[0]; c.Status != statusSupported || !slices.Equal(c.Sources, []string{alphaPage}) {
		t.Errorf("claim = %+v", c)
	}
}
