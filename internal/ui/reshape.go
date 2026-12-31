package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// ReshapeSource names the run a reshaped report was written from.
type ReshapeSource struct {
	// Run is that run's .json, by its name in the reports directory both
	// are in: "<stem>/<stem>.json" for a run in a folder of its own.
	Run string `json:"run"`
	// ID tells that run from another saved under its name since.
	ID string `json:"id,omitempty"`
	// Failed is set when that run had no report: its report call failed. The knowledge base passes over a failed run, and reads the
	// reshaped one in its place; any other it reads once, from the source.
	Failed bool `json:"failed,omitempty"`
}

// CanReshape is why m's report cannot be written again from what the run
// saved, nil when it can.
func CanReshape(m *Meta) error {
	switch {
	case m.Instant:
		return errors.New("an instant run has no checked findings to write a report from; run the question at another depth")
	case m.Analysis == nil || malformed(m.Analysis):
		return errors.New("this run has no analysis to write a report from; run the question again")
	case len(m.Pages) == 0:
		// The text a model wrote in place of a page is not saved, and runs
		// from before pages were kept have none either.
		return errors.New("this run saved no page text to write a report from; run the question again")
	}
	return nil
}

// savedFindings are the run's findings as its .json keeps them: one per
// source, in URL order.
func (m *Meta) savedFindings() []agent.Finding {
	out := make([]agent.Finding, len(m.Citations))
	for i, c := range m.Citations {
		out[i] = agent.Finding{Query: c.Query, Title: c.Title, URL: c.URL, Content: m.Pages[c.URL],
			Confidence: c.Confidence, Status: c.Status, Reader: c.Reader, SearchEngine: c.SearchEngine, Paper: c.Paper, PageDates: c.PageDates}
	}
	return out
}

// savedFactCheck is the run's fact-check as its report may be written from. A
// run saved before the older reply shape was held to the quote check has
// claims listed as verified that no quote backs (see unquotedVerified).
func savedFactCheck(m *Meta) *agent.FactCheckResult {
	if m.FactCheck == nil || len(m.Analysis.Claims) > 0 || len(m.FactCheck.Verdicts) > 0 {
		return m.FactCheck
	}
	fc := *m.FactCheck
	fc.Verified = unquotedVerified(fc.Verified)
	return &fc
}

// savedTexts are the texts a rewritten report's quotes are looked for in:
// every one the run saved, by its exact address. An older run kept a page's
// http and https texts apart, and the report is written from both: held to
// one of them (fetchedPages), a quote of the other lost its marks.
func savedTexts(findings []agent.Finding) map[string]*pageText {
	out := map[string]*pageText{}
	for _, f := range findings {
		if f.URL != "" && fetched(f) {
			out[f.URL] = newPageTextWithTitle(f.Content, f.Title)
		}
	}
	return out
}

// Reshape writes a saved run's report again in the shape spec, with the one
// report call. The analysis and its verdicts stand as they were saved, the
// confidence with them: nothing is searched, analyzed or checked again.
func (d *Driver) Reshape(ctx context.Context, m *Meta, spec ReportSpec) (*agent.ResearchResult, error) {
	if err := CanReshape(m); err != nil {
		return nil, err
	}
	plan := &Plan{Question: m.Question, Title: m.Title, Clarifications: m.Clarifications, Report: spec}
	analysis := *m.Analysis
	analysis.Charts, analysis.Computations = redrawnCharts(m), leftOutFigures(m)
	analysis.Question = statedQuestion(plan)
	fc := savedFactCheck(m)
	findings := m.savedFindings()
	// The run has a report already, and what this call wrote is paid for.
	d.savedPassages, d.keepCutOff = m.Passages, true
	d.startTime, d.sources, d.domains = d.now(), m.Sources, m.Domains
	budget := pageBudgetFor(plan, &analysis, fc, findings, savedImageSpaces(spec, d.capturedImages))
	summary, err := d.writeReport(ctx, plan, &analysis, fc, findings, savedTexts(findings), budget)
	if err != nil {
		return nil, err
	}
	summary.Confidence = cmp.Or(m.Confidence, runConfidence(&analysis, fc, nil))
	result := &agent.ResearchResult{Question: m.Question, Title: m.Title, Findings: findings, Analysis: &analysis,
		FactCheck: fc, Summary: summary, Clarifications: m.Clarifications,
		// The saved claims name their sources as the saved list does: merged
		// anew, a page an older run kept at both http and https lost one.
		SavedSources: true}
	if spec.Images {
		result.Images = matchingImages(summary.Report, d.capturedImages, budget.imageLimit(spec))
		result.Images.Planned = budget.images
	}
	// A failed report call is mended by this one; evidence too thin is not.
	if _, why, thin := strings.Cut(m.Error, incompletePrefix); thin {
		markIncomplete(result, why)
	}
	return d.finish(result), nil
}

// Reshape writes the report of the run m, saved at path, again in the shape
// opts.Report, and saves it beside that run under a name of its own.
func Reshape(ctx context.Context, opts Options, path string, m *Meta) (RunResult, error) {
	o := opts.withDefaults()
	o.OutDir = ReportsDir(path)
	if err := CanReshape(m); err != nil {
		return RunResult{}, err
	}
	if err := o.checkColumns(m); err != nil {
		return RunResult{}, err
	}
	renderer := newRunRenderer(o.Stdout, o.NoColor)
	defer renderer.Close()
	// One call has no tree or tail to draw: a terminal gets the planning
	// call's spinner, and a pipe the log every run writes there.
	sink := o.buildSink(renderer, false)
	driver := NewDriver(o.Assistant, sink, nil, 1)
	driver.now = o.Now
	if o.Report.Images {
		driver.capturedImages = reshapeImages(o, path, m.Images)
	}
	stop := func() {}
	switch {
	case o.JSONL:
		wireProgress(o.Assistant, driver.emit)
	case !o.Quiet && !renderer.plain:
		stop = o.planStatus("Writing the report again")
	}
	result, err := driver.Reshape(ctx, m, o.Report)
	stop()
	if err != nil {
		return ended(ctx, RunResult{}, err)
	}
	out := BuildMeta(result, sink.TimelineSnapshot(), m.Depth, driver.tokens, driver.sources)
	out.ReportSpec, out.Clarifications = o.Report, m.Clarifications
	out.Revisits, out.Notes, out.Replay = m.Revisits, m.Notes, m.Replay
	out.ConflictRound = m.ConflictRound
	// As saved: a verdict may name its source by its number among the
	// findings, whose order the .json does not keep.
	out.Pages, out.Passages = m.Pages, m.Passages
	out.Table = out.table()
	out.ReshapedFrom = &ReshapeSource{Run: RunName(path), ID: RunID(m), Failed: strings.HasPrefix(m.Error, reportFailed)}
	res := RunResult{Report: result, Plan: &Plan{Question: m.Question, Title: m.Title, Depth: DepthMode{Key: m.Depth}, Report: o.Report},
		outDir: o.OutDir, outRoot: o.OutRoot}
	res.MDPath, res.PDFPath, res.JSONPath, res.ChartPaths = o.writeArtifacts(result, out)
	if !o.JSONL && !o.Quiet {
		renderer.RenderCard(result, driver.sources, driver.tokens, driver.startTime)
	}
	o.announce(result, res)
	return res, nil
}

// checkColumns holds the columns asked for to what the saved claims are about.
// They are filed under the criteria the analysis gave them, which a reshape
// does not write again: a column named otherwise would say "Not found in
// sources" of what the run did find.
func (o Options) checkColumns(m *Meta) error {
	columns := o.Report.TableColumns()
	if slices.Equal(columns, m.ReportSpec.TableColumns()) {
		return nil // the run's own: its analysis was asked for them
	}
	missing := unmatchedColumns(m.Analysis, columns)
	if len(missing) == 0 {
		return nil
	}
	have := "its claims name no criteria"
	if cs := slices.DeleteFunc(claimColumns(m.Analysis.Claims), func(c string) bool { return c == otherColumn }); len(cs) > 0 {
		have = "its claims are about: " + strings.Join(cs, ", ")
	}
	if len(missing) == len(columns) {
		return fmt.Errorf("none of the columns asked for is in this run; %s", have)
	}
	if !o.JSONL {
		_, _ = fmt.Fprintf(o.Stderr, "warning: no claim of this run is about %s; %s\n", strings.Join(missing, ", "), have)
	}
	return nil
}

func reshapeImages(o Options, path string, sel *agent.ImageSelection) *agent.ImageSelection {
	if o.OutRoot == nil {
		return LoadReportImages(nil, path, sel)
	}
	return LoadReportImages(o.OutRoot, RunName(path), sel)
}
