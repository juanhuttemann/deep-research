package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// phaseServer is a provider that records what it was sent. status is what it
// answers, 0 for an answer with usage.
type phaseServer struct {
	*httptest.Server
	mu     sync.Mutex
	auths  []string
	models []string
	leaked []string
	status int
}

func newPhaseServer(t *testing.T, status int) *phaseServer {
	t.Helper()
	s := &phaseServer{status: status}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.auths = append(s.auths, r.Header.Get("Authorization"))
		s.models = append(s.models, body.Model)
		for _, h := range []string{"Openai-Organization", "X-Private"} {
			if r.Header.Get(h) != "" {
				s.leaked = append(s.leaked, h)
			}
		}
		status := s.status
		s.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"refused"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"verdicts\\\":[{\\\"id\\\":\\\"c1\\\",\\\"status\\\":\\\"partial\\\"}]}\"},\"finish_reason\":\"stop\"}]}\n\n", body.Model)
		fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":1000000,\"completion_tokens\":0,\"total_tokens\":1000000}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *phaseServer) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.models)
}

func (s *phaseServer) as(provider, model string, usdPer1M float64) ModelFallback {
	return ModelFallback{Provider: provider, BaseURL: s.URL + "/v1", APIKey: "key-" + provider, Model: model,
		Pricing: Pricing{InPer1M: usdPer1M, OutPer1M: usdPer1M}}
}

func phaseImpl(t *testing.T, main *phaseServer, phases []PhaseModel, backups ...ModelFallback) (*impl, *[]string) {
	t.Helper()
	a, err := New(Config{Provider: "openai", OpenAIAPIKey: "key-main", OpenAIBaseURL: main.URL + "/v1", OpenAIModel: "main-model",
		Pricing: Pricing{InPer1M: 1, OutPer1M: 1}, ModelCallTimeout: 5 * time.Second, SearchEngine: "off", Scraper: "none",
		PhaseModels: phases, ModelFallbacks: backups})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	logs := &[]string{}
	a.(*impl).SetProgress(func(s string) { mu.Lock(); defer mu.Unlock(); *logs = append(*logs, s) })
	return a.(*impl), logs
}

// Each phase's calls go to its own model with that provider's key alone, and
// cost what that model costs.
func TestPhaseModelsRouteKeysAndCosts(t *testing.T) {
	t.Setenv("OPENAI_ORG_ID", "org-main")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Private: main-only")
	main, checker, second := newPhaseServer(t, 0), newPhaseServer(t, 0), newPhaseServer(t, 0)
	a, logs := phaseImpl(t, main, []PhaseModel{
		{Phase: PhaseFactCheck, ModelFallback: checker.as("nvidia", "checker", 10)},
		{Phase: PhaseRecheck, ModelFallback: second.as("google-ai-studio", "second", 100)},
	})
	stage := NewStage("Fact-Check", time.Now())
	ctx := WithStage(t.Context(), stage)
	if _, err := a.Summarize(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.FactCheck(ctx, "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.FactCheck(AsRecheck(ctx), "p"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		s           *phaseServer
		auth, model string
	}{
		"main":    {main, "Bearer key-main", "main-model"},
		"checker": {checker, "Bearer key-nvidia", "checker"},
		"second":  {second, "Bearer key-google-ai-studio", "second"},
	} {
		if !slices.Equal(c.s.auths, []string{c.auth}) || !slices.Equal(c.s.models, []string{c.model}) {
			t.Errorf("%s was sent keys %v for models %v", name, c.s.auths, c.s.models)
		}
	}
	if len(checker.leaked)+len(second.leaked) > 0 {
		t.Errorf("the main provider's headers went to a phase model: %v %v", checker.leaked, second.leaked)
	}
	if got := a.Spending(); got.CostUSD != 111 {
		t.Errorf("cost = %v, want 1 + 10 + 100", got.CostUSD)
	}
	want := []string{"main-model", "nvidia:checker", "google-ai-studio:second"}
	if got := stage.Stats().Models; !slices.Equal(got, want) {
		t.Errorf("stage models = %v, want %v", got, want)
	}
	text := strings.Join(*logs, "\n")
	for _, line := range []string{"summarize   main-model · ", "fact-check  nvidia:checker · ", "recheck     google-ai-studio:second · "} {
		if !strings.Contains(text, line) {
			t.Errorf("no line %q in:\n%s", line, text)
		}
	}
}

// A run with no phase models records none: its .json is as it was.
func TestStageNamesNoModelsWithoutPhaseModels(t *testing.T) {
	main := newPhaseServer(t, 0)
	a, _ := phaseImpl(t, main, nil)
	stage := NewStage("Fact-Check", time.Now())
	if _, err := a.FactCheck(WithStage(t.Context(), stage), "p"); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(stage.Stats()); strings.Contains(string(b), "models") || a.Rechecks() {
		t.Errorf("stage = %s, rechecks = %v", b, a.Rechecks())
	}
}

// A checker set apart from the writer never becomes the writer: a phase whose
// model fails with no backup fails.
func TestFailedPhaseModelNeverUsesTheMainModel(t *testing.T) {
	main, broken := newPhaseServer(t, 0), newPhaseServer(t, http.StatusUnauthorized)
	a, _ := phaseImpl(t, main, []PhaseModel{{Phase: PhaseFactCheck, ModelFallback: broken.as("nvidia", "checker", 1)}})
	_, err := a.FactCheck(t.Context(), "p")
	if err == nil || !strings.Contains(err.Error(), "models.fact_check provider nvidia rejected the API key") || strings.Contains(err.Error(), "key-nvidia") {
		t.Errorf("err = %v", err)
	}
	if main.calls() != 0 {
		t.Errorf("the main model answered a phase set to another, %d times", main.calls())
	}
}

// A phase model that failed for one phase rests for the next, which goes
// straight to the backup: its line names the one asked, as its stage does.
func TestRestingPhaseModelIsSkippedAndNotNamed(t *testing.T) {
	main, broken, backup := newPhaseServer(t, 0), newPhaseServer(t, http.StatusUnauthorized), newPhaseServer(t, 0)
	phases := []PhaseModel{{Phase: PhaseFactCheck, ModelFallback: broken.as("nvidia", "checker", 1)},
		{Phase: PhaseAnalyze, ModelFallback: broken.as("nvidia", "checker", 1)}}
	a, logs := phaseImpl(t, main, phases, backup.as("ollama", "backup", 0))
	for range 2 {
		if _, err := a.FactCheck(t.Context(), "p"); err != nil {
			t.Fatal(err)
		}
	}
	stage := NewStage("Analyze", time.Now())
	if _, err := a.Analyze(WithStage(t.Context(), stage), "p"); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range *logs {
		if strings.HasPrefix(l, "fact-check  ") || strings.HasPrefix(l, "analyze  ") {
			lines = append(lines, strings.Join(strings.Fields(l)[:2], " "))
		}
	}
	if want := []string{"fact-check nvidia:checker", "fact-check ollama:backup", "analyze ollama:backup"}; !slices.Equal(lines, want) {
		t.Errorf("live lines = %q, want %q", lines, want)
	}
	if got := stage.Stats().Models; !slices.Equal(got, []string{"ollama:backup"}) {
		t.Errorf("stage models = %v", got)
	}
	if main.calls() != 0 || backup.calls() != 3 || broken.calls() != 1 {
		t.Errorf("main %d, backup %d, broken %d calls; want 0, 3 and 1", main.calls(), backup.calls(), broken.calls())
	}
}

// The same of a phase left to the main model, on a run that has phase models.
func TestPhaseLineNamesTheMainModelsBackup(t *testing.T) {
	main, other, backup := newPhaseServer(t, http.StatusUnauthorized), newPhaseServer(t, 0), newPhaseServer(t, 0)
	a, logs := phaseImpl(t, main, []PhaseModel{{Phase: PhasePlan, ModelFallback: other.as("nvidia", "planner", 1)}}, backup.as("ollama", "backup", 0))
	for range 2 {
		if _, err := a.Summarize(t.Context(), "p"); err != nil {
			t.Fatal(err)
		}
	}
	text := strings.Join(*logs, "\n")
	if !strings.Contains(text, "summarize   main-model · ") || !strings.Contains(text, "summarize   ollama:backup · ") || main.calls() != 1 {
		t.Errorf("main asked %d times:\n%s", main.calls(), text)
	}
}

// A failed request of the recheck is retried as any other call's.
func TestRecheckRetriesAFailedRequest(t *testing.T) {
	main, second := newPhaseServer(t, 0), newPhaseServer(t, http.StatusInternalServerError)
	a, _ := phaseImpl(t, main, []PhaseModel{{Phase: PhaseRecheck, ModelFallback: second.as("nvidia", "second", 1)}})
	a.retries = 1
	a.SetProgress(func(string) {
		if second.calls() > 0 {
			second.mu.Lock()
			second.status = 0
			second.mu.Unlock()
		}
	})
	fc, err := a.FactCheck(AsRecheck(t.Context()), "p")
	if err != nil || len(fc.Verdicts) != 1 || second.calls() != 2 {
		t.Errorf("%+v, %v after %d requests, want the second one's verdict", fc, err, second.calls())
	}
}

// The main model named for the recheck turns it on and is called as itself.
func TestRecheckOnTheMainModel(t *testing.T) {
	main := newPhaseServer(t, 0)
	a, _ := phaseImpl(t, main, []PhaseModel{{Phase: PhaseRecheck, Main: true}})
	if !a.Rechecks() {
		t.Error("Rechecks = false")
	}
	if _, err := a.FactCheck(AsRecheck(t.Context()), "p"); err != nil || main.auths[0] != "Bearer key-main" {
		t.Errorf("err = %v, keys %v", err, main.auths)
	}
}

// A phase provider's 429 lowers its own limit: the main model's says nothing
// of it, and uncounted, the call was asked again at once.
func TestPhaseModelHasItsOwnLimit(t *testing.T) {
	main, busy := newPhaseServer(t, 0), newPhaseServer(t, http.StatusTooManyRequests)
	a, _ := phaseImpl(t, main, []PhaseModel{{Phase: PhaseFactCheck, ModelFallback: busy.as("nvidia", "checker", 1)}})
	var mu sync.Mutex
	var said []Throttle
	a.SetThrottle(func(th Throttle) {
		mu.Lock()
		defer mu.Unlock()
		said = append(said, th)
		busy.mu.Lock()
		busy.status = 0
		busy.mu.Unlock()
	})
	a.Throttle(Throttling{ModelCeiling: 8, ModelTop: 8})
	if _, err := a.FactCheck(t.Context(), "p"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(said) == 0 || said[0].Model != "nvidia:checker" || !strings.HasPrefix(said[0].Text(), "nvidia:checker calls: ") {
		t.Errorf("throttles = %+v", said)
	}
	if got := a.limits.model.Stats(); got.Limit != 8 {
		t.Errorf("the main model's limit went to %d", got.Limit)
	}
}

func TestCostNoteNamesUnpricedPhaseModels(t *testing.T) {
	priced, free := Pricing{InPer1M: 1, OutPer1M: 1}, Pricing{}
	phase := func(p Pricing) []PhaseModel {
		return []PhaseModel{{Phase: PhaseAnalyze, ModelFallback: ModelFallback{Provider: "nvidia", BaseURL: "https://n.example/v1", Model: "m", Pricing: p}}}
	}
	backup := []ModelFallback{{Provider: "ollama", BaseURL: "http://localhost:11434/v1", Model: "b"}}
	for name, c := range map[string]struct {
		main    Pricing
		phases  []PhaseModel
		backups []ModelFallback
		want    string
	}{
		"all priced":              {priced, phase(priced), nil, ""},
		"phase unpriced":          {priced, phase(free), nil, unpricedPhaseNotice("nvidia", "")},
		"phase and backup":        {priced, phase(free), backup, unpricedPhaseNotice("nvidia", "ollama")},
		"main unpriced":           {free, phase(priced), nil, unpricedMainNotice("", false)},
		"none priced":             {free, phase(free), nil, UnpricedCapNotice + "; nor does it count the calls of phase models with no known price (nvidia)"},
		"main unpriced alone":     {free, []PhaseModel{{Phase: PhaseRecheck, Main: true}}, nil, UnpricedCapNotice},
		"phase is the main model": {priced, []PhaseModel{{Phase: PhaseRecheck, Main: true}}, nil, ""},
	} {
		cfg := Config{Provider: "openai", OpenAIBaseURL: "https://api.example/v1", OpenAIAPIKey: "k", OpenAIModel: "m", Pricing: c.main, SearchEngine: "off",
			Budget: Budget{MaxCostUSD: 1}, PhaseModels: c.phases, ModelFallbacks: c.backups}
		for i := range cfg.PhaseModels {
			cfg.PhaseModels[i].APIKey = "k"
		}
		if got := cfg.costNote(); got != c.want {
			t.Errorf("%s: costNote = %q, want %q", name, got, c.want)
		}
		cfg.ModelFallbacks = nil
		for _, b := range c.backups {
			b.APIKey = "k"
			cfg.ModelFallbacks = append(cfg.ModelFallbacks, b)
		}
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.(*impl).Spending().CostNote(); got != c.want {
			t.Errorf("%s: the run says %q, want %q", name, got, c.want)
		}
	}
}

// OpenCode Go's charges are counted as it reports them, and an unpriced phase
// model's calls still are not.
func TestOpenCodeCostNoteNamesUnpricedPhaseModels(t *testing.T) {
	s := Spending{Budget: Budget{MaxCostUSD: 1}, ReportedCost: true, UnpricedPhases: "ollama"}
	if got := s.CostNote(); !strings.HasPrefix(got, OpenCodeCapNotice) || !strings.Contains(got, "(ollama)") {
		t.Errorf("CostNote = %q", got)
	}
}

// Pages named in place of a search that failed, or found nothing on the
// subject, come from the search phase's model: the main one was asked.
func TestSearchModelNamesPagesWhenSearchFails(t *testing.T) {
	for name, engine := range map[string]tools.Searcher{"failed": refusingEngine{}, "off topic": offTopicEngine{}} {
		t.Run(name, func(t *testing.T) {
			main, search := newPhaseServer(t, 0), newPhaseServer(t, 0)
			a, logs := phaseImpl(t, main, []PhaseModel{{Phase: PhaseSearch, ModelFallback: search.as("nvidia", "finder", 1)}})
			a.searchTools = &tools.SearchTools{Engine: engine, Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3}
			_, _ = a.ResearchDetail(tools.WithSearchLog(t.Context(), a.log), "tidal storage", []string{"tidal", "storage"})
			if main.calls() != 0 || !slices.Equal(search.models, []string{"finder"}) || search.auths[0] != "Bearer key-nvidia" {
				t.Errorf("main asked %d times; the search model for %v", main.calls(), search.models)
			}
			if text := strings.Join(*logs, "\n"); !strings.Contains(text, "model suggesting URLs to fetch with nvidia:finder") {
				t.Errorf("the model is not named in:\n%s", text)
			}
		})
	}
}

// The search lines name the model asked on every run with phase models, the
// main one and its backup too, and none on a run without.
func TestSearchLinesNameTheModelAsked(t *testing.T) {
	const suggesting = "model suggesting URLs to fetch"
	mainSearch := []PhaseModel{{Phase: PhaseSearch, Main: true}}
	for name, c := range map[string]struct {
		status int
		phases []PhaseModel
		want   []string
	}{
		"main model":         {0, mainSearch, []string{suggesting + " with main-model", suggesting + " with main-model"}},
		"main model resting": {http.StatusUnauthorized, mainSearch, []string{suggesting + " with main-model", suggesting + " with ollama:backup"}},
		"no phase models":    {0, nil, []string{suggesting, suggesting}},
	} {
		t.Run(name, func(t *testing.T) {
			main, backup := newPhaseServer(t, c.status), newPhaseServer(t, 0)
			a, logs := phaseImpl(t, main, c.phases, backup.as("ollama", "backup", 0))
			a.searchTools = &tools.SearchTools{Engine: refusingEngine{}, Scraper: namedPageReader(t, nil), MaxURLsPerQuery: 3}
			for range 2 {
				_, _ = a.ResearchDetail(tools.WithSearchLog(t.Context(), a.log), "tidal storage", []string{"tidal", "storage"})
			}
			var got []string
			for _, l := range *logs {
				if i := strings.Index(l, suggesting); i >= 0 {
					got = append(got, l[i:])
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("lines = %q, want %q", got, c.want)
			}
			if c.status != 0 && (main.calls() != 1 || backup.calls() != 2) {
				t.Errorf("main %d and backup %d calls, want 1 and 2", main.calls(), backup.calls())
			}
		})
	}
}

// Doctor checks each distinct phase model once. A broken one fails doctor, as
// its phases have no other model to go to, unless a backup passed.
func TestDoctorChecksPhaseModels(t *testing.T) {
	good := ModelFallback{Provider: "good", BaseURL: keyedModels(t, "k", "b"), APIKey: "k", Model: "b"}
	bad := ModelFallback{Provider: "bad", BaseURL: keyedModels(t, "k", "b"), APIKey: "expired", Model: "b"}
	cfg := Config{OpenAIAPIKey: "main", OpenAIBaseURL: keyedModels(t, "main", "m"), OpenAIModel: "m", PhaseModels: []PhaseModel{
		{Phase: PhasePlan, ModelFallback: good}, {Phase: PhaseFactCheck, ModelFallback: bad},
		{Phase: PhaseRecheck, ModelFallback: good}, {Phase: PhaseAnswer, Main: true}}}
	lines := func() (out []Check) {
		for _, c := range DiagnoseModel(context.Background(), cfg, func(string) {}) {
			if c.Name == "phase" {
				out = append(out, c)
			}
		}
		return out
	}
	got := lines()
	if len(got) != 2 || !got[0].OK || !strings.HasPrefix(got[0].Detail, "plan, recheck: good: ") ||
		got[1].OK || !strings.HasPrefix(got[1].Detail, "fact_check: bad: ") || strings.Contains(got[1].Detail+got[1].Fix, "expired") {
		t.Errorf("phase lines = %+v", got)
	}
	// A phase set to the main model is named on its line, with no probe more.
	if c := DiagnoseModel(context.Background(), cfg, func(string) {})[0]; !c.OK || !strings.HasSuffix(c.Detail, " answers; also set for answer") {
		t.Errorf("model line = %+v", c)
	}
	cfg.ModelFallbacks = []ModelFallback{good}
	if got := lines(); !got[1].OK || !got[1].Warn {
		t.Errorf("with a working backup: %+v", got[1])
	}
}
