package ui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// reportWriter is fakeAssistant recording the report call's prompt. With
// tokensPerCall at 1 the run's tokens count its model calls and searches.
type reportWriter struct {
	fakeAssistant
	prompt string
	err    error
}

func (w *reportWriter) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	w.prompt = prompt
	if w.err != nil {
		return nil, w.err
	}
	return w.fakeAssistant.Summarize(ctx, prompt)
}

// reshapeRun is a checked run saved in a directory of its own.
func reshapeRun(t *testing.T, change func(*Meta)) (string, *Meta) {
	t.Helper()
	m := askMeta()
	m.Version, m.Title, m.Depth, m.Confidence, m.Sources, m.Tokens = "1", "Acme for small teams", "quick", "medium", 2, 900
	m.ReportSpec = ReportSpec{Format: "detailed", Tables: "many"}
	m.Analysis.Conclusions = []agent.Recommendation{{Statement: "Acme is fast enough", Claims: []string{"c1"}}}
	m.FactCheck = &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "supported",
		Evidence: []agent.Evidence{{Source: "#2", Quote: "Acme costs 12 euros"}}}}}
	m.Passages = []MetaPassage{{Page: "https://a.example/acme", Quote: "Acme costs 12 euros", Located: true}}
	m.Stages = []agent.StageStats{{Name: "Research"}, {Name: "Analyze"}, {Name: "Summarize"}}
	if change != nil {
		change(m)
	}
	path, err := saveMeta(*m, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path, m
}

func reshapeTo(t *testing.T, a agent.Assistant, path string, m *Meta, spec ReportSpec) (*Meta, RunResult) {
	t.Helper()
	res, err := Reshape(t.Context(), Options{Assistant: a, Report: spec, Quiet: true, Stdout: io.Discard, Stderr: io.Discard}, path, m)
	if err != nil {
		t.Fatal(err)
	}
	out, err := LoadMeta(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	return out, res
}

// Changing only a report's format meant a replay, which analyzed and checked
// everything again. A reshape is the report call alone, on what was saved,
// and leaves the run it came from as it was.
func TestReshapeMakesOneReportCall(t *testing.T) {
	path, m := reshapeRun(t, nil)
	before, _ := os.ReadFile(path)
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nAcme is fast.", tokensPerCall: 1}}
	got, res := reshapeTo(t, w, path, m, ReportSpec{Format: "brief", Words: 400, Tables: "none"})

	if got.Tokens != 1 || w.slow.Load() != 1 {
		t.Errorf("made %d calls, %d of them a late phase's; want the one report call", got.Tokens, w.slow.Load())
	}
	for _, want := range []string{"About 400 words", tableLines["none"], "Acme costs 12 euros per seat", "Approved: conclude: Acme is fast enough"} {
		if !strings.Contains(unmarked.Replace(w.prompt), want) {
			t.Errorf("the report call was not given %q", want)
		}
	}
	if !strings.Contains(got.Report, "Acme is fast enough") {
		t.Errorf("the report lost the checked answer:\n%s", got.Report)
	}
	// In a folder of its own beside the run it came from.
	name := strings.TrimSuffix(filepath.Base(path), ".json") + "-2"
	stem := filepath.Join(filepath.Dir(path), name, name)
	if want := []string{stem + ".md", stem + ".pdf", stem + ".json"}; !slices.Equal(res.Paths(), want) {
		t.Errorf("wrote %v, want %v", res.Paths(), want)
	}
	for _, p := range res.Paths() {
		if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
			t.Errorf("%s was not written: %v", p, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the run it came from was changed")
	}
}

// What the new .json says: its own shape, source and stages, and the run's
// evidence as it was saved.
func TestReshapeSavesTheRunsEvidence(t *testing.T) {
	path, m := reshapeRun(t, nil)
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nAcme is fast."}}
	got, _ := reshapeTo(t, w, path, m, ReportSpec{Format: "brief", Words: 400, Tables: "none"})
	if got.ReshapedFrom == nil || *got.ReshapedFrom != (ReshapeSource{Run: filepath.Base(path), ID: RunID(m)}) {
		t.Errorf("reshaped_from = %+v", got.ReshapedFrom)
	}
	if got.ReportSpec != (ReportSpec{Format: "brief", Words: 400, Tables: "none"}) {
		t.Errorf("report_spec = %+v", got.ReportSpec)
	}
	if len(got.Stages) != 1 || got.Stages[0].Name != "Summarize" {
		t.Errorf("stages = %+v, want the report's alone", got.Stages)
	}
	if got.Question != m.Question || got.Title != m.Title || got.Depth != "quick" || got.Confidence != "medium" || got.Sources != 2 {
		t.Errorf("the run's own details changed: %q %q %q %q %d", got.Question, got.Title, got.Depth, got.Confidence, got.Sources)
	}
	// A quote naming its source by number was resolved against the findings
	// in the order the run had them, which the .json does not keep.
	if !maps.Equal(got.Pages, m.Pages) || !slices.Equal(got.Passages, m.Passages) {
		t.Errorf("the evidence changed: passages %+v", got.Passages)
	}
}

// A chart's file is named by its drawing, and the new report's is drawn in
// its own folder: the source run's is left as it is, never written over.
func TestReshapeLeavesTheRunsChartAlone(t *testing.T) {
	for name, served := range map[string]bool{"by path": false, "in the served directory": true} {
		t.Run(name, func(t *testing.T) {
			chart := agent.Chart{Title: "Price", Kind: "bar", Points: []agent.ChartPoint{{Label: "Acme", Value: "12"}, {Label: "Other", Value: "20"}}}
			chart.File = chartFileName(compute.SVG(chartOf(chart)))
			path, m := reshapeRun(t, func(m *Meta) { m.Analysis.Charts = []agent.Chart{chart} })
			o := Options{Assistant: &reportWriter{}, Quiet: true, Stdout: io.Discard, Stderr: io.Discard}
			if served {
				root, err := os.OpenRoot(filepath.Dir(path))
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				o.OutRoot = root
			}
			file := filepath.Join(filepath.Dir(path), chart.File)
			if err := os.WriteFile(file, compute.SVG(chartOf(chart)), 0o644); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			res, err := Reshape(t.Context(), o, path, m)
			own := filepath.Join(filepath.Dir(res.JSONPath), chart.File)
			if err != nil || !slices.Equal(res.ChartPaths, []string{own}) {
				t.Fatalf("charts = %v, %v; want %s", res.ChartPaths, err, own)
			}
			if svg, err := os.ReadFile(own); err != nil || !bytes.Equal(svg, compute.SVG(chartOf(chart))) {
				t.Errorf("the new report's chart: %v", err)
			}
			if after, err := os.Stat(file); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("the run's chart was replaced: %v", err)
			}
		})
	}
}

// A reshaped report can be reshaped again, and names the one it came from.
func TestReshapeOfAReshape(t *testing.T) {
	path, m := reshapeRun(t, nil)
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nFast."}}
	second, res := reshapeTo(t, w, path, m, ReportSpec{Format: "brief"})
	third, res3 := reshapeTo(t, w, res.JSONPath, second, ReportSpec{Format: "table"})
	if RunName(res.JSONPath) != third.ReshapedFrom.Run || !strings.HasSuffix(res3.JSONPath, "-3.json") {
		t.Errorf("saved as %s, from %+v", res3.JSONPath, third.ReshapedFrom)
	}
}

func TestReshapeRefusesWhatWasNotChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Meta)
		want   string
	}{
		"instant":         {func(m *Meta) { m.Instant, m.Analysis = true, nil }, "instant"},
		"never analyzed":  {func(m *Meta) { m.Analysis = nil }, "no analysis"},
		"empty analysis":  {func(m *Meta) { m.Analysis = &agent.Analysis{} }, "no analysis"},
		"no pages stored": {func(m *Meta) { m.Pages = nil }, "no page text"},
	} {
		t.Run(name, func(t *testing.T) {
			path, m := reshapeRun(t, tc.change)
			w := &reportWriter{}
			_, err := Reshape(t.Context(), Options{Assistant: w, Quiet: true, Stdout: io.Discard, Stderr: io.Discard}, path, m)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one naming %q", err, tc.want)
			}
			if files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(files) != 1 || w.prompt != "" {
				t.Errorf("a refused run left %v, called with %q", files, w.prompt)
			}
		})
	}
}

// A run whose report call failed gets its report; one that rests on too few
// searches stays marked, whether or not its report call failed as well.
func TestReshapeOfAnIncompleteRun(t *testing.T) {
	const thin = "3 of 4 searches gave nothing (3 failed: 429), so the report rests on 2 sources"
	for name, tc := range map[string]struct {
		err      string
		complete bool
		failed   bool
	}{
		"failed report":          {reportFailed + ": timeout", true, true},
		"thin evidence":          {incompletePrefix + thin, false, false},
		"failed report and thin": {reportFailed + ": timeout; " + incompletePrefix + thin, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			path, m := reshapeRun(t, func(m *Meta) { m.Error = tc.err })
			got, _ := reshapeTo(t, &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nFast."}}, path, m, ReportSpec{})
			want := ""
			if !tc.complete {
				want = incompletePrefix + thin
			}
			if got.Error != want {
				t.Errorf("error = %q, want %q", got.Error, want)
			}
			if marked := strings.HasPrefix(got.Report, "_Incomplete research: "+thin); marked == tc.complete {
				t.Errorf("marked incomplete = %v:\n%s", marked, got.Report)
			}
			if !tc.complete && got.Confidence != "low" {
				t.Errorf("confidence = %q, want low", got.Confidence)
			}
			if got.ReshapedFrom.Failed != tc.failed {
				t.Errorf("failed = %v, want %v", got.ReshapedFrom.Failed, tc.failed)
			}
		})
	}
}

// A run whose searches mostly failed and whose report call failed too kept
// only the second reason, so a report written later read as a finished one.
func TestAFailedReportKeepsThinEvidence(t *testing.T) {
	d := NewDriver(&fakeAssistant{}, nil, nil, 1)
	d.searchesFailed, d.searchesOK, d.searchErr = 3, 1, errors.New("refused")
	got := d.finish(&agent.ResearchResult{Error: reportFailed + ": timeout", Summary: &agent.Summary{}})
	if !strings.HasPrefix(got.Error, reportFailed+": timeout; "+incompletePrefix+"3 of 4 searches") {
		t.Errorf("error = %q", got.Error)
	}
}

// A report call that fails writes nothing, and a cancel is not a failure.
func TestReshapeThatFailsWritesNothing(t *testing.T) {
	path, m := reshapeRun(t, nil)
	o := Options{Assistant: &reportWriter{err: errors.New("overloaded")}, Quiet: true, Stdout: io.Discard, Stderr: io.Discard}
	if _, err := Reshape(t.Context(), o, path, m); err == nil || !strings.Contains(err.Error(), "overloaded") {
		t.Errorf("error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	o.Assistant = &reportWriter{err: context.Canceled}
	if res, err := Reshape(ctx, o, path, m); err != nil || !res.Cancelled {
		t.Errorf("cancelled = %v, %v", res.Cancelled, err)
	}
	if files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(files) != 1 {
		t.Errorf("left %v", files)
	}
}

// A picker opens on the row it is given: Enter alone keeps a report's value.
func TestPickerOpensOnItsRow(t *testing.T) {
	r := NewRenderer(io.Discard, Theme{})
	got := pickOptions(NewByteReader([]byte("\r")), r, PickOptions{Rows: []Choice{{Title: "brief"}, {Title: "table"}}, At: 1})
	if !got.OK || got.Row != 1 {
		t.Errorf("Enter picked row %d, %v; want 1", got.Row, got.OK)
	}
}

// PickWith's caller can tell Ctrl-C from Esc: /kb leaves all its pickers on
// Ctrl-C, where Esc steps back one. Both used to come back as a bare
// ok=false, so Ctrl-C in a capture only went back to the results.
func TestPickerTellsCtrlCFromEsc(t *testing.T) {
	r := NewRenderer(io.Discard, Theme{})
	rows := []Choice{{Title: "brief"}, {Title: "table"}}
	for _, tc := range []struct {
		name string
		keys string
		stop bool
	}{
		{"esc", "\x1b", false},
		{"ctrl-c", "\x03", true},
		{"end of input", "", false},
	} {
		got := pickOptions(NewByteReader([]byte(tc.keys)), r, PickOptions{Rows: rows, NoFilter: true})
		if got.OK || got.Stop != tc.stop {
			t.Errorf("%s: got %+v, want OK false, Stop %v", tc.name, got, tc.stop)
		}
	}
}

// An older run kept a page at http and at https as two sources, and its
// claims name either: merged in the reshaped .json, one claim lost its
// source, and merged in the .md and PDF alone, they linked the address the
// report did not.
func TestReshapeKeepsAnOlderRunsHTTPAndHTTPSEntries(t *testing.T) {
	const plain, secure = "http://twin.example/acme", "https://twin.example/acme"
	path, m := reshapeRun(t, func(m *Meta) {
		m.Citations = append(m.Citations,
			MetaCitation{URL: plain, Title: "Twin", Status: "degraded"},
			MetaCitation{URL: secure, Title: "Twin", Status: "ok", Reader: "direct/1"})
		m.Pages[plain], m.Pages[secure] = "Acme is sold.", "Acme is sold twice."
	})
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\nAcme is fast [Twin](" + secure + ")."}}
	got, res := reshapeTo(t, w, path, m, ReportSpec{Format: "brief", Words: 400, Tables: "none"})

	want := slices.Clone(m.Citations)
	for i := range want {
		want[i].Cited, want[i].Domain = want[i].URL == secure, tools.DomainOf(want[i].URL)
	}
	slices.SortFunc(want, func(a, b MetaCitation) int { return strings.Compare(a.URL, b.URL) })
	if !slices.Equal(got.Citations, want) {
		t.Errorf("citations %+v, want them as saved with only the linked one cited: %+v", got.Citations, want)
	}
	md, err := os.ReadFile(res.MDPath)
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(md), "## "+citationsHeading)
	if !strings.Contains(list, "]("+secure+")") || strings.Contains(list, plain) {
		t.Errorf("the .md lists another address than the report links:\n%s", list)
	}
	if again := MetaMarkdown(got); again != string(md) {
		t.Errorf("exported again from the .json, the report changed:\n%s\nwas\n%s", again, md)
	}
}

// Such a run's two texts can differ, and the report is written from both: a
// quote that only the second holds was shown without its marks, as found in
// no page. One neither holds still is.
func TestReshapeFindsQuotesInBothOfAPagesSavedTexts(t *testing.T) {
	const plain, secure = "http://twin.example/acme", "https://twin.example/acme"
	const first, second = "Acme opened its first depot by the northern harbour", "Acme moved every depot inland after the spring floods"
	const invented = "Acme will close all its depots before next winter"
	path, m := reshapeRun(t, func(m *Meta) {
		for u, text := range map[string]string{plain: first, secure: second} {
			m.Citations = append(m.Citations, MetaCitation{URL: u, Title: "Twin", Status: "ok"})
			m.Pages[u] = text + "."
		}
	})
	link := func(quote, url string) string { return `"` + quote + `" [Twin](` + url + ")" }
	w := &reportWriter{fakeAssistant: fakeAssistant{summary: "## Why\n\n" + link(first, plain) + ". " + link(second, secure) + ". " + link(invented, secure) + "."}}
	got, _ := reshapeTo(t, w, path, m, ReportSpec{Format: "brief", Words: 400, Tables: "none"})
	for quote, kept := range map[string]bool{first: true, second: true, invented: false} {
		if !strings.Contains(got.Report, quote) || strings.Contains(got.Report, `"`+quote+`"`) != kept {
			t.Errorf("%q in quotation marks: want %v in\n%s", quote, kept, got.Report)
		}
	}
}
