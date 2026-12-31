//go:build eval

package ui

// The checker eval over several fact-check models (EVAL_MODELS): the same
// cases for each, and one table of what each got right and what it cost.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"text/tabwriter"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// evalCandidate is one model of EVAL_MODELS and the configuration that has it
// check facts.
type evalCandidate struct {
	name string
	cfg  config.Config
}

// evalCandidates resolves every EVAL_MODELS entry, none when it is unset, so a
// misspelt last one fails before the first has spent a request.
func evalCandidates() ([]evalCandidate, error) {
	raw := os.Getenv("EVAL_MODELS")
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if os.Getenv("EVAL_BASELINE") != "" {
		return nil, errors.New("EVAL_BASELINE compares one report with another, and EVAL_MODELS makes several: unset one")
	}
	const key = "DEEP_RESEARCH_MODEL_FACT_CHECK"
	saved, was := os.LookupEnv(key)
	defer func() {
		if was {
			_ = os.Setenv(key, saved)
		} else {
			_ = os.Unsetenv(key)
		}
	}()
	var out []evalCandidate
	for name := range strings.SplitSeq(raw, ",") {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
			return nil, errors.New("EVAL_MODELS has an empty entry: want models as models.fact_check takes them, separated by commas")
		case slices.ContainsFunc(out, func(c evalCandidate) bool { return c.name == name }):
			return nil, fmt.Errorf("EVAL_MODELS names %s twice", name)
		}
		if err := os.Setenv(key, name); err != nil {
			return nil, err
		}
		cfg, err := config.Load()
		if err != nil {
			return nil, fmt.Errorf("EVAL_MODELS %s: %w", name, err)
		}
		// A backup answering for a candidate would be scored as it.
		cfg.ModelFallbacks = nil
		cfg.Pricing = mainPricing(cfg.Config)
		out = append(out, evalCandidate{name, cfg})
	}
	return out, nil
}

// mainPricing is the main model's price, for a candidate that is that model.
// The command line sets it, not config.Load.
func mainPricing(c agent.Config) agent.Pricing {
	ps := catalog.Cached(catalog.CacheDir())
	if catalog.PlanKey(ps, c.OpenAIBaseURL, c.OpenAIAPIKey) {
		return agent.Pricing{}
	}
	in, out, _ := catalog.Price(ps, c.OpenAIBaseURL, c.OpenAIModel)
	return agent.Pricing{InPer1M: in, OutPer1M: out}
}

// evalSummary is one model's row.
type evalSummary struct {
	Model           string  `json:"model"`
	Correct         int     `json:"correct"`
	Total           int     `json:"total"`
	FalseAccepts    int     `json:"false_accepts"`
	FalseRejects    int     `json:"false_rejects"`
	FalseApprovals  int     `json:"false_approvals"`
	FalseBlocks     int     `json:"false_blocks"`
	WrongInferences int     `json:"wrong_inferences"`
	Errors          int     `json:"errors"`
	Seconds         float64 `json:"seconds"`
	// Tokens and CostUSD are the fact-check calls', failed attempts included,
	// and leave out the analyzer's in the repair pass: that is another model.
	Tokens  int64   `json:"fact_check_tokens"`
	CostUSD float64 `json:"fact_check_cost_usd,omitempty"`
	// SupportedClaims are the claims labelled supported that the model was
	// asked about and accepted, not those the program decides from their
	// computation. It is what CostPerSupportedClaim divides the cost by. It is absent
	// when the price is unknown or no claim counts.
	SupportedClaims       int      `json:"supported_claims"`
	CostPerSupportedClaim *float64 `json:"cost_per_supported_claim,omitempty"`
}

type evalComparison struct {
	Models  []*evalReport `json:"models"`
	Summary []evalSummary `json:"summary"`
}

// costedChecker records what an assistant's fact-check calls cost, apart from
// the rest of what it is asked.
type costedChecker struct {
	agent.Assistant
	stage *agent.Stage
}

func (c *costedChecker) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	return c.Assistant.FactCheck(agent.WithStage(ctx, c.stage), prompt)
}

// evalModels runs the cases on each candidate and reports them side by side.
func evalModels(t *testing.T, candidates []evalCandidate, cases []checkerCase, repeat int) evalComparison {
	t.Helper()
	var out evalComparison
	failed := false
	for _, c := range candidates {
		asst, err := agent.New(c.cfg.Config)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("MODEL %s", c.name)
		report := newEvalReport(t, cases)
		report.recordSettings(c.cfg)
		report.Model = c.name
		checker := &costedChecker{asst, agent.NewStage("Fact-Check", time.Now())}
		score := report.measure(t, checker, repeat)
		out.Models = append(out.Models, report)
		out.Summary = append(out.Summary, summarizeEval(report, score, checker.stage.Stats()))
		failed = failed || report.failed()
		// After each model: a run stopped at the third keeps the first two.
		writeEvalOutput(t, out)
	}
	t.Logf("MODELS over %d cases x %d:\n%s", len(cases), repeat, evalTable(out.Summary))
	if os.Getenv("EVAL_STRICT") == "1" && failed {
		t.Error("checker evaluation failed: see scored judgments")
	}
	return out
}

func summarizeEval(r *evalReport, score evalScore, spent agent.StageStats) evalSummary {
	s := evalSummary{Model: r.Model, FalseAccepts: score.falseAccepts, FalseRejects: score.falseRejects,
		FalseApprovals: score.falseApprovals, FalseBlocks: score.falseBlocks, WrongInferences: score.rawWrong,
		Tokens: spent.InputTokens + spent.OutputTokens, CostUSD: spent.CostUSD}
	s.Correct, s.Total, s.Errors = r.counts()
	judged := map[string]bool{}
	for _, c := range r.Cases {
		for _, cl := range checkedClaims(c.Claims) {
			judged[c.Name+"\x00"+cl.ID] = true
		}
	}
	for _, run := range r.Runs {
		s.Seconds += run.Seconds
		for id, j := range run.Judgments {
			if j.Expected == statusSupported && j.Correct && judged[run.Case+"\x00"+id] {
				s.SupportedClaims++
			}
		}
	}
	// A cost of 0 is a price the catalog lacks, or a provider that reported
	// no usage: neither says the claims were free.
	if s.CostUSD > 0 && s.SupportedClaims > 0 {
		per := s.CostUSD / float64(s.SupportedClaims)
		s.CostPerSupportedClaim = &per
	}
	return s
}

func evalTable(rows []evalSummary) string {
	var sb strings.Builder
	w := tabwriter.NewWriter(&sb, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "model\tcorrect\tfalse accepts\tfalse rejects\tfalse approvals\tfalse blocks\twrong inferences\terrors\tseconds\ttokens\tcost\tcost/supported claim")
	for _, s := range rows {
		cost, per := "unknown", "-"
		if s.CostUSD > 0 {
			cost = fmt.Sprintf("$%.6f", s.CostUSD)
		}
		if s.CostPerSupportedClaim != nil {
			per = fmt.Sprintf("$%.6f", *s.CostPerSupportedClaim)
		}
		fmt.Fprintf(w, "%s\t%d/%d\t%d\t%d\t%d\t%d\t%d\t%d\t%.1f\t%d\t%s\t%s\n", s.Model, s.Correct, s.Total, s.FalseAccepts, s.FalseRejects,
			s.FalseApprovals, s.FalseBlocks, s.WrongInferences, s.Errors, s.Seconds, s.Tokens, cost, per)
	}
	_ = w.Flush()
	return sb.String()
}

// modelsServer answers every check of a case with one claim: the model
// "careful" rightly, any other with a contradiction. The first answer of each
// model is empty, billed all the same and asked for again. requests counts
// what each was asked.
func modelsServer(t *testing.T) (srv *httptest.Server, requests func(model string) int) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.NotFound(w, r)
			return
		}
		status := "supported"
		if !strings.HasPrefix(req.Model, "careful") {
			status = "contradicted"
		}
		mu.Lock()
		asked[req.Model]++
		first := asked[req.Model] == 1
		mu.Unlock()
		answer, _ := json.Marshal(fmt.Sprintf(`{"verdicts":[{"id":"c1","status":%q,"reason":"stated","evidence":[{"source":"https://lamps.example/sheet","quote":"The Aurora lamp draws 9 watts"}]}]}`, status))
		if first {
			answer = []byte(`""`)
		}
		const usage = `"usage":{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100}`
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}],%s}\n\ndata: [DONE]\n\n", answer, usage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%s}}],%s}`, answer, usage)
	}))
	t.Cleanup(srv.Close)
	return srv, func(model string) int {
		mu.Lock()
		defer mu.Unlock()
		return asked[model]
	}
}

func lampCase() checkerCase {
	c := checkerCase{Name: "lamp", Question: "How much power does the Aurora lamp draw?",
		Claims: []agent.Claim{{ID: "c1", Text: "The Aurora lamp draws 9 watts.", Sources: []string{"https://lamps.example/sheet"}}},
		Findings: []agent.Finding{{Title: "Lamp sheet", URL: "https://lamps.example/sheet", Status: "ok", Confidence: "high",
			Content: "The Aurora lamp draws 9 watts at full brightness."}}}
	c.Expect.Supported = []string{"c1"}
	return c
}

func TestEvalModelsAreScoredSideBySide(t *testing.T) {
	srv, requests := modelsServer(t)
	path := filepath.Join(t.TempDir(), "out.json")
	t.Setenv("EVAL_OUTPUT", path)
	t.Setenv("EVAL_STRICT", "")
	candidate := func(model string, price agent.Pricing) evalCandidate {
		return evalCandidate{model, config.Config{Config: agent.Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:9/v1", OpenAIModel: "main",
			ModelCallTimeout: 5 * time.Second, SearchEngine: "off", Scraper: "none",
			PhaseModels: []agent.PhaseModel{{Phase: agent.PhaseFactCheck, ModelFallback: agent.ModelFallback{Provider: "fake", BaseURL: srv.URL + "/v1", APIKey: "k", Model: model, Pricing: price}}}}}}
	}
	price := agent.Pricing{InPer1M: 1, OutPer1M: 10}
	evalModels(t, []evalCandidate{candidate("careful", price), candidate("hasty", price), candidate("careful-unpriced", agent.Pricing{})}, []checkerCase{lampCase()}, 2)

	out := readComparison(t, path)
	if len(out.Models) != 3 || len(out.Summary) != 3 || out.Models[1].Model != "hasty" || len(out.Models[1].Runs) != 2 {
		t.Fatalf("EVAL_OUTPUT holds %d reports and %d rows", len(out.Models), len(out.Summary))
	}
	careful, hasty, unpriced := out.Summary[0], out.Summary[1], out.Summary[2]
	if careful.Correct != 2 || careful.SupportedClaims != 2 || careful.CostUSD <= 0 || careful.CostPerSupportedClaim == nil ||
		*careful.CostPerSupportedClaim != careful.CostUSD/2 {
		t.Errorf("careful = %+v, want both claims accepted and the cost halved", careful)
	}
	// 1000 tokens in at $1 a million and 100 out at $10: $0.002 a request,
	// the one that came back empty included.
	if n := requests("careful"); n < 3 || math.Abs(careful.CostUSD-0.002*float64(n)) > 1e-9 {
		t.Errorf("careful cost $%v over %d requests, want $0.002 each", careful.CostUSD, n)
	}
	checkUncosted(t, hasty, unpriced)
	if table := evalTable(out.Summary); !strings.Contains(table, "careful") || !strings.Contains(table, "unknown") {
		t.Errorf("table:\n%s", table)
	}
}

func readComparison(t *testing.T, path string) evalComparison {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out evalComparison
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkUncosted fails unless a model that accepted no claim, and one with no
// known price, are left without a cost per claim.
func checkUncosted(t *testing.T, hasty, unpriced evalSummary) {
	t.Helper()
	if hasty.Correct != 0 || hasty.FalseRejects != 2 || hasty.CostUSD <= 0 || hasty.CostPerSupportedClaim != nil {
		t.Errorf("hasty = %+v, want a cost and no cost per claim", hasty)
	}
	if unpriced.CostUSD != 0 || unpriced.CostPerSupportedClaim != nil || unpriced.Tokens == 0 {
		t.Errorf("unpriced = %+v, want tokens and no cost", unpriced)
	}
}

// A computed claim is decided by the program from the claims it adds up:
// counted as the model's, it made the model look cheaper than it is.
func TestEvalCostCountsOnlyClaimsTheModelJudged(t *testing.T) {
	_, _, c := checkerCaseIn(t, "computed-aggregate")
	if !slices.ContainsFunc(c.Claims, func(cl agent.Claim) bool { return cl.Computed != "" && slices.Contains(c.Expect.Supported, cl.ID) }) {
		t.Fatal("the case labels no computed claim supported, so it proves nothing")
	}
	r := &evalReport{Cases: []checkerCase{c}}
	r.add(c, 1, expectedJudgments(c), evalScore{}, "", 0, 0, nil)
	s := summarizeEval(r, evalScore{}, agent.StageStats{CostUSD: 1})
	if want := len(c.Expect.Supported) - 1; s.SupportedClaims != want || *s.CostPerSupportedClaim != 1/float64(want) {
		t.Errorf("%d claims at $%v each, want the %d the model judged", s.SupportedClaims, *s.CostPerSupportedClaim, want)
	}
}

// The repair pass's analyzer is another model, and its calls would have been
// billed to the checker under test.
func TestEvalCostLeavesOutTheAnalyzer(t *testing.T) {
	stage := agent.NewStage("Fact-Check", time.Now())
	seen := map[string]string{}
	c := &costedChecker{&stageNamer{Assistant: &fakeAssistant{}, seen: seen}, stage}
	if _, err := c.FactCheck(t.Context(), "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Analyze(t.Context(), "p"); err != nil {
		t.Fatal(err)
	}
	if seen["check"] != "Fact-Check" || seen["analyze"] != "" {
		t.Errorf("calls recorded into %v, want the check alone in the stage", seen)
	}
}

// stageNamer notes the stage each call is recorded into.
type stageNamer struct {
	agent.Assistant
	seen map[string]string
}

func (s *stageNamer) FactCheck(ctx context.Context, _ string) (*agent.FactCheckResult, error) {
	s.seen["check"] = agent.StageName(ctx)
	return &agent.FactCheckResult{}, nil
}

func (s *stageNamer) Analyze(ctx context.Context, _ string) (*agent.Analysis, error) {
	s.seen["analyze"] = agent.StageName(ctx)
	return &agent.Analysis{}, nil
}

func TestEvalModelsReadsEveryNameFirst(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("OPENAI_BASE_URL", "https://openrouter.ai/api/v1")
	t.Setenv("OPENAI_MODEL", "example/main")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
	t.Setenv("DEEP_RESEARCH_MODEL_FACT_CHECK", "openrouter:example/kept")
	t.Setenv("EVAL_BASELINE", "")

	t.Setenv("EVAL_MODELS", "openrouter:example/main, openrouter:example/other")
	got, err := evalCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].cfg.PhaseModels[0].Main || got[1].cfg.PhaseModels[0].Model != "example/other" {
		t.Errorf("candidates = %+v", got)
	}
	if v := os.Getenv("DEEP_RESEARCH_MODEL_FACT_CHECK"); v != "openrouter:example/kept" {
		t.Errorf("the reader's own setting is now %q", v)
	}
	for models, want := range map[string]string{
		"openrouter:a/b,":               "empty entry",
		"openrouter:a/b,openrouter:a/b": "twice",
		"openrouter:a/b,nowhere:c":      "EVAL_MODELS nowhere:c",
	} {
		t.Setenv("EVAL_MODELS", models)
		if _, err := evalCandidates(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("EVAL_MODELS=%s: err = %v, want %q", models, err, want)
		}
	}
	t.Setenv("EVAL_BASELINE", "before.json")
	t.Setenv("EVAL_MODELS", "openrouter:a/b")
	if _, err := evalCandidates(); err == nil || !strings.Contains(err.Error(), "EVAL_BASELINE") {
		t.Errorf("err = %v, want EVAL_BASELINE refused", err)
	}
}
