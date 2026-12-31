package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

type tctx = context.Context

func TestShortClaimCount(t *testing.T) {
	for _, tc := range []struct {
		spec   ReportSpec
		budget int
		want   int
	}{
		{ReportSpec{}, 0, 0},
		{ReportSpec{Format: "brief"}, 0, 12},
		{ReportSpec{Format: "brief", Words: 1000}, 0, 0},
		{ReportSpec{Words: 600}, 0, 24},
		{ReportSpec{Words: 601}, 0, 0},
		{ReportSpec{Words: 50}, 0, minShortClaims},
		{ReportSpec{Pages: 2}, 400, 16},
		{ReportSpec{Format: "brief", Pages: 10}, 2500, 0},
	} {
		if got := shortClaimCount(tc.spec, tc.budget); got != tc.want {
			t.Errorf("%+v, %d: %d claims, want %d", tc.spec, tc.budget, got, tc.want)
		}
	}
}

// manyClaims are n supported claims, the later ones better backed.
func manyClaims(n int) ([]agent.Finding, *agent.Analysis) {
	var findings []agent.Finding
	a := &agent.Analysis{}
	for i := 1; i <= n; i++ {
		c := agent.Claim{ID: fmt.Sprintf("c%d", i), Text: fmt.Sprintf("Fact %d", i), Status: statusSupported}
		sites := 1
		if i > n/2 {
			sites = 2
		}
		for s := range sites {
			url := fmt.Sprintf("https://s%d-%d.example/", i, s)
			c.Sources = append(c.Sources, url)
			findings = append(findings, agent.Finding{URL: url, Status: "ok", Content: c.Text})
		}
		a.Claims = append(a.Claims, c)
	}
	return findings, a
}

func keptIDs(a *agent.Analysis) []string {
	var out []string
	for _, c := range a.Claims {
		out = append(out, c.ID)
	}
	return out
}

func TestShortReportsKeepBothSidesOfAConflict(t *testing.T) {
	findings, a := manyClaims(12)
	a.Conclusions = []agent.Recommendation{{Statement: "s", Claims: []string{"c1"}}}
	// c1, behind the answer, is weak; what it conflicts with, and what that
	// does, stay with it.
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}, {Claims: []string{"c2", "c3"}}, {Claims: []string{"c11", "c12"}}}
	got := keptIDs(shortened(a, findings, 6))
	if want := []string{"c1", "c2", "c3", "c7", "c8", "c9"}; !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	for n := 1; n <= 12; n++ {
		kept := keptIDs(shortened(a, findings, n))
		for _, c := range a.Conflicts {
			if slices.Contains(kept, c.Claims[0]) != slices.Contains(kept, c.Claims[1]) {
				t.Errorf("%d claims: one side of %v in %v", n, c.Claims, kept)
			}
		}
		if !slices.Contains(kept, "c1") {
			t.Errorf("%d claims: the answer's claim left out of %v", n, kept)
		}
	}
	if len(a.Claims) != 12 {
		t.Error("the analysis lost claims")
	}
}

func TestShortReportPromptHasThePickedClaims(t *testing.T) {
	findings, a := manyClaims(20)
	a.Conclusions = []agent.Recommendation{{Statement: "s", Claims: []string{"c1"}}}
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}}
	for spec, want := range map[ReportSpec]int{{Format: "brief"}: 12, {}: 20} {
		w := &reportWriter{}
		d := NewDriver(w, &MultiSink{}, nil, 1)
		plan := &Plan{Question: "q", Report: spec}
		if _, err := d.writeReport(t.Context(), plan, a, &agent.FactCheckResult{}, findings, fetchedPages(findings), pageBudget{}); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(w.prompt, "  - c"); n < want || n > want+1 {
			t.Errorf("%+v: %d claims in the prompt, want %d", spec, n, want)
		}
		if got := strings.Contains(w.prompt, "names the other side too"); got != (spec.Format == "brief") {
			t.Errorf("%+v: both-sides note = %v", spec, got)
		}
	}
}

// A run whose report call fails delivers a report made of its checked claims,
// asks no model for it, and stays incomplete.
func TestFailedReportCallDeliversTheCheckedClaims(t *testing.T) {
	for _, spec := range fallbackSpecs {
		k, m, res := runKilns(t, spec, errors.New("max_cost reached"))
		if k.calls != 1 || !strings.HasPrefix(m.Error, reportFailed+": max_cost reached") || res.Report.Error == "" {
			t.Errorf("%+v: %d report calls, error %q", spec, k.calls, m.Error)
		}
		for _, s := range []string{
			"_The report could not be written (report writing failed: max_cost reached). The program put this one together",
			"## Answer\n\n- Beta costs less than Alpha.",
			"### Alpha\n\n- Alpha costs 900 euros. [alpha.example](" + alphaPage + "): “Alpha costs 900 euros.”",
			"## Where the sources disagree\n\n- Alpha reaches 1200 degrees. [alpha.example](" + alphaPage + ")\n  - Alpha reached 1050 degrees in a test. [rival.example](" + rivalPage + ")",
			"## What remains open\n\n- how long either lasts.",
		} {
			if !strings.Contains(m.Report, s) {
				t.Errorf("%+v: no %q in:\n%s", spec, s, m.Report)
			}
		}
		if strings.Contains(m.Report, "in an hour") || strings.Contains(m.Report, "UNCHECKED") {
			t.Errorf("%+v: a failed claim or unchecked prose is in the report", spec)
		}
		if got := strings.Contains(m.Report, "## Comparison"); got != (spec.Columns != "") {
			t.Errorf("%+v: table = %v", spec, got)
		}
		if err := CanReshape(m); err != nil {
			t.Errorf("%+v: %v", spec, err)
		}
	}
}

var fallbackSpecs = []ReportSpec{{}, {Format: "brief"}, {Pages: 2}, {Format: "table", Columns: "Price,Top heat"}}

func TestFallbackReportIsExported(t *testing.T) {
	for _, spec := range fallbackSpecs {
		_, m, res := runKilns(t, spec, errors.New("timeout"))
		for _, c := range m.Citations {
			if !c.Cited {
				t.Errorf("%+v: %s is not cited", spec, c.URL)
			}
		}
		if md, err := os.ReadFile(res.MDPath); err != nil || !strings.Contains(string(md), "## Citations (3)") {
			t.Errorf("%+v: .md: %v", spec, err)
		}
		if pdf, err := os.ReadFile(res.PDFPath); err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) || m.PDFPages < 1 {
			t.Errorf("%+v: .pdf: %v, %d pages", spec, err, m.PDFPages)
		}
	}
}

// refusingWriter is the real assistant on a provider whose model refuses every
// request, streamed or not, ending as an answer does. asked counts
// them.
func refusingWriter(t *testing.T, asked *atomic.Int32) agent.Assistant {
	t.Helper()
	return writerOn(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r) // a probe for the kind of server
			return
		}
		asked.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"refusal":"I can't help with that."},"finish_reason":"stop"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []string{`{"index":0,"delta":{"role":"assistant","refusal":"I can't "},"finish_reason":null}`,
			`{"index":0,"delta":{"refusal":"help with that."},"finish_reason":null}`, `{"index":0,"delta":{},"finish_reason":"stop"}`} {
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[%s]}\n\n", choice)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
}

// cutOffWriter is the real assistant on a provider that stops every answer at
// its output limit.
func cutOffWriter(t *testing.T) agent.Assistant {
	t.Helper()
	return writerOn(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"## Why\\n\\nUNFINISHED prose that"},"finish_reason":"length"}],"usage":{"prompt_tokens":70,"completion_tokens":30,"total_tokens":100}}`)
	})
}

func writerOn(t *testing.T, serve http.HandlerFunc) agent.Assistant {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	real, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "m", ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// A report cut off at the output limit was saved as a finished one, missing
// whatever came after the cut.
func TestCutOffReportDeliversTheCheckedClaims(t *testing.T) {
	k, m, res := runKilnsWith(t, ReportSpec{}, &kilnAssistant{writer: cutOffWriter(t)})
	if want := reportFailed + ": the model's answer was cut off at its output limit"; k.calls != 1 || m.Error != want || m.ReportCutOff {
		t.Errorf("%d report calls, error %q, cut off %v; want one, %q", k.calls, m.Error, m.ReportCutOff, want)
	}
	if strings.Contains(m.Report, "UNFINISHED") || !strings.Contains(m.Report, "## What the sources support") {
		t.Errorf("not the fallback:\n%s", m.Report)
	}
	if st := m.Stages[len(m.Stages)-1]; st.Name != "Summarize" || st.WastedTokens != 100 {
		t.Errorf("stage %+v, want 100 tokens wasted", st)
	}
	if md, err := os.ReadFile(res.MDPath); err != nil || !strings.Contains(string(md), "cut off at its output limit") {
		t.Errorf(".md: %v", err)
	}
	if pdf, err := os.ReadFile(res.PDFPath); err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Errorf(".pdf: %v", err)
	}
	// Written again, a run that has a report keeps what the call gave.
	got, _ := reshapeTo(t, &kilnAssistant{fakeAssistant: &fakeAssistant{}, writer: cutOffWriter(t)}, res.JSONPath, m, ReportSpec{Format: "brief"})
	if !got.ReportCutOff || !strings.Contains(got.Report, "UNFINISHED") {
		t.Errorf("reshape: cut off %v:\n%s", got.ReportCutOff, got.Report)
	}
}

// With no claims the fallback printed the analysis whole, checked or not.
func TestFallbackOfAProseAnalysisKeepsOnlyWhatWasChecked(t *testing.T) {
	_, m, _ := runKilnsWith(t, ReportSpec{}, &kilnAssistant{err: errors.New("timeout"), change: proseOnly})
	for _, s := range []string{
		proseCheckedNote,
		"## What the sources support\n\n- Alpha costs 900 euros. [alpha.example](" + alphaPage + "): “Alpha costs 900 euros.”",
		"## What remains open",
	} {
		if !strings.Contains(m.Report, s) {
			t.Errorf("no %q in:\n%s", s, m.Report)
		}
	}
	if strings.Contains(m.Report, "forty") || len(m.Analysis.Claims) != 0 {
		t.Errorf("an unverified sentence is in the report, or the run was given claims:\n%s", m.Report)
	}
	_, m, _ = runKilnsWith(t, ReportSpec{}, &kilnAssistant{err: errors.New("timeout"), change: func(a *agent.Analysis, fc *agent.FactCheckResult) {
		proseOnly(a, fc)
		fc.Verdicts = fc.Verdicts[1:]
	}})
	if !strings.Contains(m.Report, "## Answer\n\n"+englishLabels[noApprovalEvidence]) || strings.Contains(m.Report, "forty") {
		t.Errorf("nothing supported:\n%s", m.Report)
	}
}

// Of claims that disagree in a chain, met out of order, every one is printed
// and none apart from the claim it disagrees with.
func TestFallbackKeepsAChainOfConflictsTogether(t *testing.T) {
	findings, a := manyClaims(12)
	a.Claims = append([]agent.Claim{a.Claims[0], a.Claims[3], a.Claims[1], a.Claims[2]}, a.Claims[4:]...)
	a.Conflicts = []agent.Conflict{{Claims: []string{"c1", "c2"}}, {Claims: []string{"c2", "c3"}}, {Claims: []string{"c3", "c4"}}}
	a.Conclusions = []agent.Recommendation{{Statement: "s", Claims: []string{"c1"}}}
	for _, spec := range []ReportSpec{{}, {Words: 150}} {
		sum := fallbackReport(&Plan{Question: "q", Report: spec}, a, &agent.FactCheckResult{}, findings)
		_, section, _ := strings.Cut(sum.Report, "## Where the sources disagree")
		if n := strings.Count(section, "\n- "); n != 1 {
			t.Errorf("%+v: %d entries for one chain:\n%s", spec, n, section)
		}
		for i := 1; i <= 4; i++ {
			if n := strings.Count(section, fmt.Sprintf("Fact %d.", i)); n != 1 {
				t.Errorf("%+v: claim c%d printed %d times:\n%s", spec, i, n, section)
			}
		}
	}
}

// mixedVerdicts is an assistant whose twelve claims the check judged unlike,
// and whose report call fails.
type mixedVerdicts struct {
	*fakeAssistant
	a  *agent.Analysis
	fc *agent.FactCheckResult
}

func (m *mixedVerdicts) Analyze(tctx, string) (*agent.Analysis, error) {
	a := *m.a
	a.Claims = slices.Clone(m.a.Claims)
	return &a, nil
}
func (m *mixedVerdicts) FactCheck(tctx, string) (*agent.FactCheckResult, error) { return m.fc, nil }
func (m *mixedVerdicts) Summarize(tctx, string) (*agent.Summary, error) {
	return nil, errors.New("timeout")
}

// Partial claims on two sites each outrank a supported one on a search
// snippet: they took every place of a short report, which prints none of them.
func TestShortFallbackSpendsItsPlacesOnWhatItPrints(t *testing.T) {
	findings, a := manyClaims(12)
	// c1 has a search snippet alone; c3 and c4 disagree, one of them only
	// partly supported.
	a.Conflicts = []agent.Conflict{{Claims: []string{"c3", "c4"}}}
	fc := &agent.FactCheckResult{}
	for i, c := range a.Claims {
		status := statusPartial
		if i == 0 || i == 2 {
			status = statusSupported
		}
		a.Claims[i].Status = ""
		fc.Verdicts = append(fc.Verdicts, verdict(c.ID, status, c.Sources[0], c.Text))
	}
	var signals []agent.SourceSignal
	for i, f := range findings {
		signals = append(signals, agent.SourceSignal{URL: f.URL, Status: map[bool]string{true: "degraded", false: "ok"}[i == 0]})
	}
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Facts", Query: "facts"}})
	plan.Question, plan.NoFollowUps, plan.MaxSources, plan.Report = "facts", true, 40, ReportSpec{Words: 150}
	m := savedPlan(t, &mixedVerdicts{&fakeAssistant{findings: map[string][]agent.Finding{"facts": findings},
		signals: map[string][]agent.SourceSignal{"facts": signals}}, a, fc}, plan)
	if m.Error == "" || m.Analysis.Claims[0].Status != statusSupported || m.Analysis.Claims[11].Status != statusPartial {
		t.Fatalf("error %q, claims %+v", m.Error, m.Analysis.Claims)
	}
	for i := 1; i <= 12; i++ {
		// With its source: the answer section names what is supported without.
		got := strings.Contains(m.Report, fmt.Sprintf("- Fact %d. [s%d-0.example]", i, i))
		if want := i == 1 || i == 3 || i == 4; got != want {
			t.Errorf("claim c%d printed = %v, want %v:\n%s", i, got, want, m.Report)
		}
	}
}

// savedPlan is what a run of plan saved.
func savedPlan(t *testing.T, a agent.Assistant, plan *Plan) *Meta {
	t.Helper()
	res, err := Run(t.Context(), Options{Question: plan.Question, Plan: plan, Assistant: a, OutDir: t.TempDir(), Quiet: true, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	m, err := LoadMeta(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A refusal that ends as an answer does ("stop") was asked again, then saved as
// a finished report with nothing in it but the program's answer.
func TestRefusedReportDeliversTheCheckedClaims(t *testing.T) {
	var asked atomic.Int32
	k, m, res := runKilnsWith(t, ReportSpec{}, &kilnAssistant{writer: refusingWriter(t, &asked)})
	if k.calls != 1 || asked.Load() != 1 || !strings.HasPrefix(m.Error, reportFailed) || !strings.Contains(m.Error, "declined to answer") {
		t.Errorf("%d report calls, %d requests, error %q", k.calls, asked.Load(), m.Error)
	}
	assertFallbackSaved(t, m, res, "declined to answer")
}

// The same for a report call that gives nothing, and no reason.
func TestEmptyReportDeliversTheCheckedClaims(t *testing.T) {
	_, m, res := runKilnsWith(t, ReportSpec{}, &kilnAssistant{writer: blankWriter{}})
	if want := reportFailed + ": the model's answer was empty"; m.Error != want {
		t.Errorf("error %q, want %q", m.Error, want)
	}
	assertFallbackSaved(t, m, res, "answer was empty")
}

type blankWriter struct{ agent.Assistant }

func (blankWriter) Summarize(tctx, string) (*agent.Summary, error) {
	return &agent.Summary{Report: " \n"}, nil
}

func assertFallbackSaved(t *testing.T, m *Meta, res RunResult, why string) {
	t.Helper()
	if res.Report.Error == "" || !strings.Contains(m.Report, "## What the sources support") {
		t.Errorf("not the fallback of an incomplete run:\n%s", m.Report)
	}
	if md, err := os.ReadFile(res.MDPath); err != nil || !strings.Contains(string(md), why) || !strings.Contains(string(md), "Alpha costs 900 euros.") {
		t.Errorf(".md: %v\n%s", err, md)
	}
	if pdf, err := os.ReadFile(res.PDFPath); err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Errorf(".pdf: %v", err)
	}
}
