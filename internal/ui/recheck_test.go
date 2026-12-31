package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// secondJudge answers a recheck with second, and counts the calls.
type secondJudge struct {
	*fakeAssistant
	off    bool
	second *agent.FactCheckResult
	err    error
	calls  int
	prompt string
}

func (r *secondJudge) Rechecks() bool { return !r.off }

func (r *secondJudge) FactCheck(_ context.Context, prompt string) (*agent.FactCheckResult, error) {
	r.calls++
	r.prompt = prompt
	return r.second, r.err
}

func recheckCase() (*agent.Analysis, *agent.FactCheckResult, []agent.Finding) {
	findings := []agent.Finding{
		{Title: "One", URL: "https://one.example/a", Content: "The Zorblax kiln holds 40 pots.", Status: "ok"},
		{Title: "Two", URL: "https://two.example/b", Content: "The Zorblax kiln holds 30 pots.", Status: "ok"},
	}
	claim := func(id, text string) agent.Claim {
		return agent.Claim{ID: id, Text: text, Sources: []string{"https://one.example/a"}}
	}
	a := &agent.Analysis{Claims: []agent.Claim{claim("c1", "The Zorblax kiln holds 40 pots."), claim("c2", "The kiln is Zorblax's."),
		claim("c3", "The kiln is the largest."), claim("c4", "It doubles to 80 pots.")}}
	a.Claims[3].Computed = "m1"
	verdict := func(id, status string) agent.Verdict {
		return agent.Verdict{ID: id, Status: status, Reason: "first reason", Evidence: []agent.Evidence{{Source: "2", Quote: "The Zorblax kiln holds 30 pots."}}}
	}
	fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{verdict("c1", statusContradicted), verdict("c2", statusPartial),
		verdict("c3", statusDisputed), verdict("c4", statusContradicted)}}
	return a, fc, findings
}

func runRecheck(r *secondJudge) (*agent.FactCheckResult, *MultiSink) {
	r.fakeAssistant = &fakeAssistant{}
	a, fc, findings := recheckCase()
	sink := &MultiSink{}
	NewDriver(r, sink, nil, 1).recheckContradictions(context.Background(), a, fc, findings, fetchedPages(findings))
	return fc, sink
}

func TestRecheckReplacesVerdicts(t *testing.T) {
	r := &secondJudge{second: &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: statusSupported, Reason: "second", Evidence: []agent.Evidence{{Source: "1", Quote: "The Zorblax kiln holds 40 pots."}}},
		{ID: "c2", Status: statusContradicted, Reason: "not asked"},
		{ID: "c3", Status: statusContradicted, Reason: "second"},
	}}}
	fc, _ := runRecheck(r)
	for i, want := range []string{statusSupported, statusPartial, statusContradicted, statusContradicted} {
		if got := fc.Verdicts[i]; got.Status != want {
			t.Errorf("%s = %s, want %s", got.ID, got.Status, want)
		}
	}
	if fc.Verdicts[2].Reason != "second" || r.calls != 1 {
		t.Errorf("c3 reason %q after %d calls", fc.Verdicts[2].Reason, r.calls)
	}
	// The judge sees both sides, and neither the claim that passed nor the
	// one arithmetic decides.
	for _, want := range []string{"holds 40 pots", "holds 30 pots", "c1 contradicted: first reason"} {
		if !strings.Contains(unmarked.Replace(r.prompt), want) {
			t.Errorf("no %q in the prompt:\n%s", want, r.prompt)
		}
	}
	if strings.Contains(r.prompt, "c2") || strings.Contains(r.prompt, "c4") {
		t.Errorf("claims not in question in the prompt:\n%s", r.prompt)
	}
}

// A quote no page holds cannot restore a claim, nor send it to the quote
// rescue, where the first model would.
func TestRecheckRestoresOnlyOnLocatedQuotes(t *testing.T) {
	r := &secondJudge{second: &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: statusSupported, Evidence: []agent.Evidence{{Source: "1", Quote: "The kiln holds exactly forty."}}},
		{ID: "c3", Status: statusSupported},
	}}}
	fc, _ := runRecheck(r)
	for _, i := range []int{0, 2} {
		if v := fc.Verdicts[i]; v.Status != statusInsufficient || strings.HasPrefix(v.Reason, "quote_not_located") {
			t.Errorf("%s = %s, %q", v.ID, v.Status, v.Reason)
		}
	}
}

// A contradiction the second judge never confirmed is not shown as one.
func TestFailedRecheckWithholdsContradictions(t *testing.T) {
	for name, r := range map[string]*secondJudge{
		"error":     {err: errors.New("provider down")},
		"empty":     {second: &agent.FactCheckResult{}},
		"skipped":   {second: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c9", Status: statusSupported}}}},
		"two":       {second: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: statusSupported}, {ID: "c1", Status: statusContradicted}}}},
		"no status": {second: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "c1", Status: "maybe"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			a, fc, findings := recheckCase()
			r.fakeAssistant = &fakeAssistant{}
			pages := fetchedPages(findings)
			d := NewDriver(r, &MultiSink{}, nil, 1)
			d.recheckContradictions(t.Context(), a, fc, findings, pages)
			d.applyVerdicts(a, fc, nil, findings, pages)
			if r.calls != 1 {
				t.Errorf("%d recheck calls, want 1", r.calls)
			}
			for i, was := range map[int]string{0: statusContradicted, 2: statusDisputed} {
				c := a.Claims[i]
				if c.Status != statusInsufficient || !strings.HasPrefix(c.Note, "recheck_failed: ") || !strings.Contains(c.Note, "first judged "+was+": first reason") {
					t.Errorf("%s = %s, %q", c.ID, c.Status, c.Note)
				}
			}
			for _, c := range fc.Contradictions {
				if strings.Contains(fmt.Sprint(c), "40 pots") {
					t.Errorf("still listed as a contradiction: %+v", c)
				}
			}
		})
	}
}

// The checker draws the claims itself from an analysis in prose: they are in
// no a.Claims, and their contradictions reached the report with one opinion.
// Two that share an ID are still two claims.
func TestRecheckJudgesProseClaims(t *testing.T) {
	pageQuote := []agent.Evidence{{Source: "1", Quote: "The Zorblax kiln holds 40 pots."}}
	for name, c := range map[string]struct {
		second *agent.FactCheckResult
		err    error
		want   []string
	}{
		"judged": {&agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "p1", Status: statusSupported, Evidence: pageQuote},
			{ID: "p3", Status: statusContradicted}}}, nil, []string{statusSupported, statusPartial, statusContradicted}},
		"unlocated": {&agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "p1", Status: statusSupported}, {ID: "p3", Status: statusDisputed}}},
			nil, []string{statusInsufficient, statusPartial, statusDisputed}},
		"failed": {nil, errors.New("provider down"), []string{statusInsufficient, statusPartial, statusInsufficient}},
		"empty":  {&agent.FactCheckResult{}, nil, []string{statusInsufficient, statusPartial, statusInsufficient}},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, findings := recheckCase()
			fc := &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "p1", Claim: "It holds 40 pots", Status: statusContradicted, Reason: "first reason"},
				{ID: "p2", Claim: "It is amber", Status: statusPartial}, {ID: "p1", Claim: "It is the largest", Status: statusDisputed, Reason: "first reason"}}}
			r := &secondJudge{fakeAssistant: &fakeAssistant{}, second: c.second, err: c.err}
			d, a, pages := NewDriver(r, &MultiSink{}, nil, 1), &agent.Analysis{Answer: "prose"}, fetchedPages(findings)
			d.recheckContradictions(t.Context(), a, fc, findings, pages)
			d.applyVerdicts(a, fc, nil, findings, pages)
			contradictions := 0
			for i, want := range c.want {
				v := fc.Verdicts[i]
				if v.Status != want || v.Claim == "" {
					t.Errorf("verdict %d = %+v, want %s", i, v, want)
				}
				contradictions += btoi(contradicts(v))
				if c.second == nil && i != 1 && !strings.HasPrefix(v.Reason, "recheck_failed: provider down") {
					t.Errorf("reason = %q", v.Reason)
				}
			}
			if len(fc.Contradictions) != contradictions || r.calls != 1 {
				t.Errorf("%d contradictions listed after %d calls, want %d after 1", len(fc.Contradictions), r.calls, contradictions)
			}
			for _, want := range []string{"It holds 40 pots", "It is the largest", "holds 30 pots", "p3 disputed"} {
				if !strings.Contains(r.prompt, want) {
					t.Errorf("no %q in the prompt:\n%s", want, r.prompt)
				}
			}
		})
	}
}

// The older reply shape lists contradictions with no verdicts, and the
// reports show that list as it came.
func TestRecheckJudgesListedContradictions(t *testing.T) {
	_, _, findings := recheckCase()
	fc := &agent.FactCheckResult{Unverified: []string{"kept"}, Contradictions: []agent.Contradiction{
		{Claim: "It holds 40 pots", Sources: []string{"source 2 says 30"}}, {Claim: "It is the largest", Sources: []string{"source 2"}}}}
	r := &secondJudge{fakeAssistant: &fakeAssistant{}, second: &agent.FactCheckResult{Verdicts: []agent.Verdict{{ID: "p1", Status: statusContradicted}}}}
	d, a, pages := NewDriver(r, &MultiSink{}, nil, 1), &agent.Analysis{Answer: "prose"}, fetchedPages(findings)
	d.recheckContradictions(t.Context(), a, fc, findings, pages)
	d.applyVerdicts(a, fc, nil, findings, pages)
	if len(fc.Contradictions) != 1 || fc.Contradictions[0].Claim != "It holds 40 pots" ||
		len(fc.Unverified) != 2 || !strings.Contains(fc.Unverified[1], "It is the largest — insufficient: recheck_failed") {
		t.Errorf("contradictions %+v, unverified %q", fc.Contradictions, fc.Unverified)
	}
}

// A stream that ends with no text is asked again without streaming in every
// other phase. The recheck's was too, and that second answer could confirm the
// contradiction the first had left open.
func TestEmptyRecheckStreamIsOneRequest(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"2","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"verdicts\":[{\"id\":\"c1\",\"status\":\"contradicted\"},{\"id\":\"c3\",\"status\":\"contradicted\"}]}"}}]}`)
	}))
	defer srv.Close()
	second := agent.ModelFallback{Provider: "nvidia", BaseURL: srv.URL + "/v1", APIKey: "k", Model: "second"}
	real, err := agent.New(agent.Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:9/v1", OpenAIModel: "main",
		ModelCallTimeout: 5 * time.Second, SearchEngine: "off", Scraper: "none",
		PhaseModels: []agent.PhaseModel{{Phase: agent.PhaseRecheck, ModelFallback: second}, {Phase: agent.PhaseFactCheck, ModelFallback: second}}})
	if err != nil {
		t.Fatal(err)
	}
	real.SetProgress(func(string) {})
	a, fc, findings := recheckCase()
	NewDriver(real, &MultiSink{}, nil, 1).recheckContradictions(t.Context(), a, fc, findings, fetchedPages(findings))
	if requests.Load() != 1 {
		t.Errorf("%d requests, want 1", requests.Load())
	}
	for _, i := range []int{0, 2} {
		if v := fc.Verdicts[i]; v.Status != statusInsufficient || !strings.HasPrefix(v.Reason, "recheck_failed") {
			t.Errorf("%s = %s, %q", v.ID, v.Status, v.Reason)
		}
	}
	// The fact-check itself still asks again.
	requests.Store(0)
	if first, err := real.FactCheck(t.Context(), "p"); err != nil || len(first.Verdicts) != 2 || requests.Load() != 2 {
		t.Errorf("fact-check: %+v, %v after %d requests", first, err, requests.Load())
	}
}

func TestNoRecheckUnlessSetAndNeeded(t *testing.T) {
	r := &secondJudge{off: true}
	fc, sink := runRecheck(r)
	if r.calls != 0 || fc.Verdicts[0].Status != statusContradicted || len(sink.TimelineSnapshot()) != 0 {
		t.Errorf("off: %d calls, %s", r.calls, fc.Verdicts[0].Status)
	}
	r = &secondJudge{fakeAssistant: &fakeAssistant{}}
	a, fc, findings := recheckCase()
	fc.Verdicts = fc.Verdicts[1:2]
	NewDriver(r, &MultiSink{}, nil, 1).recheckContradictions(t.Context(), a, fc, findings, fetchedPages(findings))
	if r.calls != 0 {
		t.Errorf("nothing contradicted: %d calls", r.calls)
	}
}

// Every cap keeps a call for the claims, the sweep and the conclusions, and
// none changes what is judged.
func TestFactCheckCallCap(t *testing.T) {
	text := "The Zorblax kiln holds 40 pots in its amber hall."
	findings := []agent.Finding{{Title: "One", URL: "https://one.example/a", Content: text, Status: "ok"},
		{Title: "Two", URL: "https://two.example/b", Content: text, Status: "ok"}}
	a := &agent.Analysis{}
	for i := range 30 {
		a.Claims = append(a.Claims, agent.Claim{ID: fmt.Sprintf("c%d", i+1), Text: text, Sources: []string{findings[0].URL}})
	}
	for range 12 {
		a.Conclusions = append(a.Conclusions, agent.Recommendation{Statement: text, Claims: []string{"c1"}})
	}
	for limit, want := range map[int]int{0: MaxCheckCalls, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7, 8: 8} {
		judged, claims, sweeps, units := map[string]int{}, 0, 0, 0
		parts := checkParts(a, findings, true, splitFor(limit))
		for _, p := range parts {
			switch {
			case p.sweep:
				sweeps++
				continue
			case p.claims:
				claims++
			default:
				units++
			}
			for _, id := range p.ids {
				judged[id]++
			}
		}
		if len(parts) != want || claims == 0 || sweeps != 1 || units == 0 {
			t.Errorf("cap %d: %d calls (%d claims, %d sweep, %d conclusions), want %d", limit, len(parts), claims, sweeps, units, want)
		}
		if len(judged) != 42 {
			t.Errorf("cap %d: %d of 42 statements judged", limit, len(judged))
		}
		if got := RunCalls(limit, true); got != MaxRunCalls-MaxCheckCalls+want+1 {
			t.Errorf("RunCalls(%d, true) = %d", limit, got)
		}
	}
	if RunCalls(0, false) != MaxRunCalls {
		t.Errorf("RunCalls(0, false) = %d, want %d", RunCalls(0, false), MaxRunCalls)
	}
}
