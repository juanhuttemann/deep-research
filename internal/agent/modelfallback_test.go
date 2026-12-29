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
		ModelFallbacks: []ModelFallback{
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

	// 2. Priced primary + unpriced fallback with max_cost_usd must surface UnpricedCapNotice.
	cfg := Config{
		Provider:       "openai",
		OpenAIBaseURL:  "https://api.deepseek.com/v1",
		Pricing:        Pricing{InPer1M: 1, OutPer1M: 2},
		Budget:         Budget{MaxCostUSD: 5},
		ModelFallbacks: []ModelFallback{{Provider: "google-ai-studio", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-3.5-flash"}},
	}
	if note := cfg.costNote(); note != UnpricedCapNotice {
		t.Fatalf("costNote = %q, want %q", note, UnpricedCapNotice)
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
