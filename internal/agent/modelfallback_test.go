package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/openai/openai-go/v3"
)

func TestModelFallbackSwitchesOnDailyLimitAndIsolatesCredentials(t *testing.T) {
	var primaryHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		primaryHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit exceeded: free-models-per-day."}}`))
	}))
	defer primary.Close()

	var (
		fbMu         sync.Mutex
		fbAuths      []string
		fbModels     []string
		fbOrgSeen    string
		fbLeakedHdrs []string
	)
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		fbMu.Lock()
		fbAuths = append(fbAuths, r.Header.Get("Authorization"))
		fbModels = append(fbModels, body.Model)
		if org := r.Header.Get("OpenAI-Organization"); org != "" {
			fbOrgSeen = org
		}
		for _, bad := range []string{"X-Api-Key", "Cookie", "Openai-Project"} {
			if v := r.Header.Get(bad); v != "" {
				fbLeakedHdrs = append(fbLeakedHdrs, bad+"="+v)
			}
		}
		fbMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Fallback answer\"}}]}\n\n", body.Model)
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":50,\"total_tokens\":150}}\n\n", body.Model)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer fallback.Close()

	t.Setenv("OPENAI_ORG_ID", "org-primary-only")
	t.Setenv("OPENAI_PROJECT_ID", "proj-primary-only")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-API-Key: primary-xkey\nCookie: sid=primary-cookie")
	a, err := New(Config{
		Provider:         "openai",
		OpenAIAPIKey:     "sk-primary-secret",
		OpenAIBaseURL:    primary.URL + "/v1",
		OpenAIModel:      "primary-model",
		Pricing:          Pricing{InPer1M: 10, OutPer1M: 30},
		ModelCallTimeout: 5 * time.Second,
		ModelCallRetries: 1,
		SearchEngine:     "off",
		Scraper:          "none",
		ModelFallbacks: []ModelFallback{
			{
				Provider: "nvidia",
				BaseURL:  fallback.URL + "/v1",
				APIKey:   "nvapi-fallback-secret",
				Model:    "z-ai/glm-5.3-flash",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	var logs []string
	im.SetProgress(func(s string) { logs = append(logs, s) })

	for call := range 2 {
		out, err := im.summarizer(context.Background(), "write report")
		if err != nil {
			t.Fatalf("call %d failed: %v", call, err)
		}
		if out != "Fallback answer" {
			t.Fatalf("call %d got %q, want Fallback answer", call, out)
		}
	}
	if primaryHits.Load() != 1 {
		t.Errorf("primary hit %d times, want 1 (should stay rested after daily limit)", primaryHits.Load())
	}
	fbMu.Lock()
	assertFallbackRequests(t, fbAuths, fbModels, fbOrgSeen, fbLeakedHdrs)
	fbMu.Unlock()
	if got := im.Spending().CostUSD; got != 0 {
		t.Errorf("fallback call with zero pricing billed primary rate: $%.6f", got)
	}
	assertNoSecretInLogs(t, logs, "sk-primary-secret", "nvapi-fallback-secret", "primary-xkey", "primary-cookie")
}

func assertFallbackRequests(t *testing.T, auths, models []string, orgSeen string, leakedHdrs []string) {
	t.Helper()
	if len(auths) != 2 {
		t.Fatalf("fallback received %d requests, want 2", len(auths))
	}
	for i, auth := range auths {
		if auth != "Bearer nvapi-fallback-secret" {
			t.Errorf("fallback request %d auth = %q, want fallback key", i, auth)
		}
		if models[i] != "z-ai/glm-5.3-flash" {
			t.Errorf("fallback request %d model = %q, want z-ai/glm-5.3-flash", i, models[i])
		}
	}
	if orgSeen != "" || len(leakedHdrs) > 0 {
		t.Errorf("primary headers leaked to fallback: org=%q extra=%v", orgSeen, leakedHdrs)
	}
}

func assertNoSecretInLogs(t *testing.T, logs []string, secrets ...string) {
	t.Helper()
	for _, line := range logs {
		for _, s := range secrets {
			if strings.Contains(line, s) {
				t.Errorf("API key leaked in log line: %q", line)
			}
		}
	}
}

func TestModelFallbackChainsSecondProviderAndPreservesCutOffText(t *testing.T) {
	// Primary produces a usable cut-off report; fallback #1 fails with 503;
	// fallback #2 fails with 500 -> caller must still get the cut-off text.
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"p\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Usable partial report\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"p\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer primary.Close()

	var fb1Hits, fb2Hits atomic.Int32
	fb1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fb1Hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"overloaded"}}`))
	}))
	defer fb1.Close()

	fb2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fb2Hits.Add(1)
		// Empty cut-off on the last backup must not erase primary's usable partial report.
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"m2\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer fb2.Close()

	a, err := New(Config{
		Provider:         "openai",
		OpenAIAPIKey:     "sk-p",
		OpenAIBaseURL:    primary.URL + "/v1",
		OpenAIModel:      "p",
		ModelCallTimeout: 5 * time.Second,
		ModelCallRetries: 0,
		SearchEngine:     "off",
		Scraper:          "none",
		ModelFallbacks: []ModelFallback{
			{Provider: "nvidia", BaseURL: fb1.URL + "/v1", APIKey: "k1", Model: "m1"},
			{Provider: "google-ai-studio", BaseURL: fb2.URL + "/v1", APIKey: "k2", Model: "m2"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	text, callErr := im.summarizer(context.Background(), "write")
	if !errors.Is(callErr, errCutOff) {
		t.Fatalf("err = %v, want errCutOff", callErr)
	}
	if text != "Usable partial report" {
		t.Fatalf("text = %q, want Usable partial report", text)
	}
	if fb1Hits.Load() != 1 || fb2Hits.Load() != 1 {
		t.Errorf("fallback hits = (%d, %d), want (1, 1)", fb1Hits.Load(), fb2Hits.Load())
	}
}

// Capped, so that each attempt reads what the run spent and which backups the
// cap leaves out, while other calls rest the primary and the first backup.
func TestModelFallbackConcurrentRaceSafe(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"fb\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"fb\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer fallback.Close()

	a, err := New(Config{
		Provider:         "openai",
		OpenAIAPIKey:     "sk-p",
		OpenAIBaseURL:    primary.URL + "/v1",
		OpenAIModel:      "p",
		ModelCallTimeout: 5 * time.Second,
		ModelCallRetries: 0,
		SearchEngine:     "off",
		Scraper:          "none",
		Pricing:          Pricing{InPer1M: 1, OutPer1M: 1},
		Budget:           Budget{MaxTokens: 1_000_000, MaxCostUSD: 5},
		ModelFallbacks: []ModelFallback{
			{Provider: "nvidia", BaseURL: primary.URL + "/v1", APIKey: "sk-down", Model: "down"},
			{Provider: "google-ai-studio", BaseURL: fallback.URL + "/v1", APIKey: "sk-fb", Model: "gemini-2.5-flash"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := im.summarizer(context.Background(), "hi")
			if err != nil {
				errs <- err
				return
			}
			if got != "ok" {
				errs <- fmt.Errorf("got %q, want ok", got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestModelFallbackRestMonotonicExhaustedRetryAndCostNote(t *testing.T) {
	// 1. A shorter rest must never shorten a longer existing rest.
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	chain := &modelFallbackChain{
		now:     func() time.Time { return now },
		targets: []modelTarget{{primary: true}, {provider: "nvidia"}},
	}
	chain.rest(0, modelAccountRest)
	chain.rest(0, modelShortRest)
	if !chain.targets[0].restUntil.Equal(now.Add(modelAccountRest)) {
		t.Fatalf("short rest overwrote 24h rest: got %v", chain.targets[0].restUntil)
	}

	// 2. Priced primary + unpriced fallback with max_cost_usd says which backup the cap leaves out.
	cfg := Config{
		Provider:       "openai",
		OpenAIBaseURL:  "https://api.deepseek.com/v1",
		Pricing:        Pricing{InPer1M: 1, OutPer1M: 2},
		Budget:         Budget{MaxCostUSD: 5},
		ModelFallbacks: []ModelFallback{{Provider: "google-ai-studio", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-3.5-flash"}},
	}
	if note, want := cfg.costNote(), unpricedBackupNotice("google-ai-studio"); note != want {
		t.Fatalf("costNote = %q, want %q", note, want)
	}

	// 3. Exhausting the chain on retry stays on the last backup instead of bouncing back to a daily-capped primary.
	var primaryHits, fbHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		primaryHits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"free-models-per-day exceeded for sk-echoed-secret"}}`))
	}))
	defer primary.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbHits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"busy"}}`))
	}))
	defer fb.Close()

	a, err := New(Config{
		Provider:         "openai",
		OpenAIAPIKey:     "sk-echoed-secret",
		OpenAIBaseURL:    primary.URL + "/v1",
		OpenAIModel:      "p",
		ModelCallTimeout: 5 * time.Second,
		ModelCallRetries: 1,
		SearchEngine:     "off",
		Scraper:          "none",
		ModelFallbacks:   []ModelFallback{{Provider: "nvidia", BaseURL: fb.URL + "/v1", APIKey: "k", Model: "m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	im := a.(*impl)
	var logs []string
	im.SetProgress(func(s string) { logs = append(logs, s) })
	if _, err := im.summarizer(context.Background(), "go"); err == nil {
		t.Fatal("expected error when both primary and fallback fail")
	}
	if primaryHits.Load() != 1 {
		t.Errorf("primary hit %d times, want 1 (retry must not bounce back to daily-capped primary)", primaryHits.Load())
	}
	if fbHits.Load() != 2 {
		t.Errorf("fallback hit %d times, want 2 (initial + 1 retry)", fbHits.Load())
	}
	assertNoSecretInLogs(t, logs, "sk-echoed-secret")
}

// A run's messages about a backup named its model as it was set, with the
// password of an address that has no scheme.
func TestBackupErrorsHideAnAddressAsModel(t *testing.T) {
	const model = "user:dummysecret@example.invalid/model"
	ctx := withModelAttempt(t.Context(), &modelAttempt{index: 1, target: modelTarget{provider: "nvidia", baseURL: "https://example.invalid", model: model}})
	a := &impl{}
	for name, err := range map[string]error{
		"daily limit":  a.finalErrorFor(ctx, errors.New(dailyLimitMarker)),
		"rejected key": rejectedFallbackKey(modelTarget{provider: "nvidia", baseURL: "https://integrate.api.nvidia.com/v1", model: model, apiKey: "k"}, "expired"),
	} {
		if err == nil || strings.Contains(err.Error(), "dummysecret") || !strings.Contains(err.Error(), "example.invalid/model") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// login takes no custom endpoint without its address.
	if err := rejectedFallbackKey(modelTarget{provider: "custom", baseURL: "http://u:dummysecret@example.invalid/v1", model: "m", apiKey: "k"}, ""); strings.Contains(err.Error(), "dummysecret") ||
		!strings.Contains(err.Error(), "--provider custom --base-url ") {
		t.Errorf("custom endpoint: %v", err)
	}
	var logged string
	a = &impl{logf: func(s string) { logged += s }}
	a.modelChain = newModelFallbackChain(modelTarget{baseURL: "https://main.invalid", model: "m"},
		[]ModelFallback{{Provider: "nvidia", BaseURL: "https://example.invalid", APIKey: "k", Model: model}}, nil)
	var budget time.Duration
	if !a.switchModelFallback(t.Context(), "plan", &modelAttempt{target: a.modelChain.targets[0]}, map[int]bool{}, errSilent, &budget, &tries{}) {
		t.Fatal("no switch")
	}
	if strings.Contains(logged, "dummysecret") || !strings.Contains(logged, "switching to fallback example.invalid/model (nvidia)") {
		t.Errorf("log = %q", logged)
	}
}

// runOnBackup makes one call whose primary has reached its daily limit, so it
// is answered by the backup, which handler plays.
func runOnBackup(t *testing.T, model string, handler http.HandlerFunc) (a *impl, out string, logs []string, err error) {
	t.Helper()
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"Rate limit exceeded: free-models-per-day."}}`))
	}))
	defer primary.Close()
	backup := httptest.NewServer(handler)
	defer backup.Close()
	made, err := New(Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIBaseURL: primary.URL + "/v1", OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, ModelCallRetries: 1, SearchEngine: "off", Scraper: "none",
		ModelFallbacks: []ModelFallback{{Provider: "nvidia", BaseURL: backup.URL + "/v1", APIKey: "k2", Model: model}}})
	if err != nil {
		t.Fatal(err)
	}
	a = made.(*impl)
	a.SetProgress(func(s string) { logs = append(logs, s) })
	out, err = a.summarizer(t.Context(), "write report")
	return a, out, logs, err
}

func requestedModel(r *http.Request) string {
	var body struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Model
}

// A provider's error repeats the model it was sent, and the retry log and the
// run's error quoted it with the password.
func TestBackupResponseHidesAnAddressAsModel(t *testing.T) {
	const schemeless = "user:dummysecret@example.invalid/model"
	const full = "https://user:dummysecret@example.invalid/model?a=1&token=dummyquery"
	for name, tc := range map[string]struct {
		model  string
		status int
		echo   func(model string) string
		hits   int32
	}{
		"refused model":     {schemeless, 400, func(m string) string { return m + " is not a valid model ID" }, 2},
		"with a scheme":     {full, 400, func(m string) string { return m + " is not a valid model ID" }, 2},
		"cut at the slash":  {schemeless, 400, func(m string) string { v, _, _ := strings.Cut(m, "/"); return "no provider " + v }, 2},
		"cut at the colon":  {schemeless, 400, func(m string) string { _, v, _ := strings.Cut(m, ":"); return "no variant " + v }, 2},
		"rejected key":      {schemeless, 401, func(m string) string { return "no access to " + m }, 1},
		"no tool calls":     {schemeless, 404, func(m string) string { return "No endpoints found that support tool use: " + m }, 1},
		"daily limit":       {schemeless, 429, func(m string) string { return "free-models-per-day for " + m }, 1},
		"ordinary model ID": {"qwen3:32b", 400, func(m string) string { return m + " is not a valid model ID" }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			_, _, logs, err := runOnBackup(t, tc.model, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				model := requestedModel(r)
				if model != tc.model {
					t.Errorf("the backup was asked for %q", model)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": tc.echo(model)}})
			})
			if err == nil {
				t.Fatal("the call passed")
			}
			if tc.status != http.StatusUnauthorized { // its error keeps only the reason
				if apiErr, ok := errors.AsType[*openai.Error](err); !ok || apiErr.StatusCode != tc.status {
					t.Errorf("err = %#v, want the provider's %d", err, tc.status)
				}
			}
			if hits.Load() != tc.hits {
				t.Errorf("the backup was asked %d times, want %d", hits.Load(), tc.hits)
			}
			shown := strings.Join(append(logs, err.Error()), "\n")
			if strings.Contains(shown, "dummy") {
				t.Errorf("the credentials are shown:\n%s", shown)
			}
			if !tools.AddressLike(tc.model) && !strings.Contains(err.Error(), tc.echo(tc.model)) {
				t.Errorf("the provider's reason is gone: %v", err)
			}
		})
	}
}

// The model a response names is saved with the run.
func TestBackupServedModelHidesAnAddress(t *testing.T) {
	a, out, _, err := runOnBackup(t, "user:dummysecret@example.invalid/model", func(w http.ResponseWriter, r *http.Request) {
		model := requestedModel(r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", model)
	})
	if err != nil || out != "Answer" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if got := a.ServedModels(); len(got) != 1 || got[0] != "example.invalid/model" {
		t.Errorf("served models = %q", got)
	}
}
