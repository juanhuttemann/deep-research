package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openai/openai-go/v3/packages/ssestream"
)

func TestParseFreeModelsFiltersPaidAliasesAndSmallModels(t *testing.T) {
	payload := `{
		"data": [
			{"id":"paid/model","context_length":1000000,"pricing":{"prompt":"0.001","completion":"0.002"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"paid/looks:free","context_length":1000000,"pricing":{"prompt":"0.0001","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"paid/reqfee:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0","request":"0.01"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"~alias/model:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"tiny/model:free","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":8192},"supported_parameters":["reasoning"]},
			{"id":"stub/toolcall:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["tools"]},
			{"id":"smallctx/model:free","context_length":32768,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":32768},"supported_parameters":["reasoning"]},
			{"id":"mid/256k:free","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"big/plain:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
			{"id":"big/structured:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":131072},"supported_parameters":["reasoning","structured_outputs"]}
		]
	}`
	got, err := parseFreeModels([]byte(payload))
	if err != nil {
		t.Fatalf("parseFreeModels: %v", err)
	}
	want := []string{"big/structured:free", "big/plain:free", "mid/256k:free"}
	if len(got) != len(want) {
		t.Fatalf("got %d models %+v, want %v", len(got), got, want)
	}
	for i, id := range want {
		if got[i].id != id {
			t.Errorf("index %d: got %q, want %q", i, got[i].id, id)
		}
	}
}

func TestRewriteFreeRequestCapsReasoningTokens(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantCap  int
		wantEff  string
		wantRKey bool
	}{
		{"default", `{"model":"openrouter/free","messages":[]}`, 4096, "", true},
		{"low", `{"model":"openrouter/free","reasoning_effort":"low"}`, 1536, "", true},
		{"minimal", `{"model":"openrouter/free","reasoning_effort":"minimal"}`, 1024, "", true},
		{"high untouched", `{"model":"openrouter/free","reasoning_effort":"high"}`, 0, "high", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := rewriteFreeRequest([]byte(tc.body), "a/b:free")
			var m map[string]any
			if err := json.Unmarshal(out, &m); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if m["model"] != "a/b:free" {
				t.Errorf("model = %v, want a/b:free", m["model"])
			}
			if eff, _ := m["reasoning_effort"].(string); eff != tc.wantEff {
				t.Errorf("reasoning_effort = %q, want %q", eff, tc.wantEff)
			}
			r, hasR := m["reasoning"].(map[string]any)
			if hasR != tc.wantRKey {
				t.Fatalf("has reasoning = %v, want %v (%s)", hasR, tc.wantRKey, string(out))
			}
			if tc.wantRKey && int(r["max_tokens"].(float64)) != tc.wantCap {
				t.Errorf("reasoning.max_tokens = %v, want %d", r["max_tokens"], tc.wantCap)
			}
		})
	}
}

func TestFreePoolMiddlewareFailsOverPastUpstream429AndStopsOnDailyLimit(t *testing.T) {
	var seen []string
	var dailyMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[
				{"id":"busy/one:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning","structured_outputs"]},
				{"id":"gone/two:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
				{"id":"good/three:free","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]}
			]}`)
			return
		}
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		m, _ := req["model"].(string)
		seen = append(seen, m)
		if dailyMode.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"Rate limit exceeded: free-models-per-day"}}`)
			return
		}
		switch m {
		case "busy/one:free":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"Provider returned error","metadata":{"raw":"busy/one:free is temporarily rate-limited upstream"}}}`)
		case "gone/two:free":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"not found"}}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"ok","model":"`+m+`"}`)
		}
	}))
	defer srv.Close()

	a := &impl{freePool: newFreePool(srv.URL, "k", srv.Client())}
	att := &freeAttempt{}
	req, _ := http.NewRequestWithContext(withFreeAttempt(context.Background(), att), http.MethodPost, srv.URL+"/chat/completions",
		bytes.NewBufferString(`{"model":"openrouter/free","messages":[]}`))
	resp, err := a.freePoolMiddleware(req, srv.Client().Do)
	if err != nil {
		t.Fatalf("middleware: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if att.get() != "good/three:free" {
		t.Fatalf("attempt model = %q, want good/three:free", att.get())
	}
	if strings.Join(seen, ",") != "busy/one:free,gone/two:free,good/three:free" {
		t.Fatalf("seen = %v", seen)
	}

	// Promote good/three:free and verify daily limit stops immediately without cycling.
	a.freePool.succeed("good/three:free")
	seen = nil
	dailyMode.Store(true)
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/chat/completions",
		bytes.NewBufferString(`{"model":"openrouter/free","messages":[]}`))
	resp2, err := a.freePoolMiddleware(req2, srv.Client().Do)
	if err != nil {
		t.Fatalf("middleware daily: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp2.StatusCode)
	}
	if len(seen) != 1 || seen[0] != "good/three:free" {
		t.Fatalf("daily limit should stop on first model, got seen=%v", seen)
	}
}

func TestFreePoolRestAndPromote(t *testing.T) {
	now := time.Unix(1000, 0)
	p := &freePool{
		discovered: true,
		now:        func() time.Time { return now },
		models: []freeModel{
			{id: "a:free"},
			{id: "b:free"},
		},
	}
	p.rest("a:free", time.Minute)
	if got := p.nextCandidate(context.Background(), map[string]bool{}, false); got != "b:free" {
		t.Fatalf("got %q, want b:free", got)
	}
	p.succeed("b:free")
	now = now.Add(2 * time.Minute)
	if got := p.nextCandidate(context.Background(), map[string]bool{}, false); got != "b:free" {
		t.Fatalf("after promote: got %q, want b:free", got)
	}
}

func TestFreePoolDiscoverRetriesAfterTransientFailure(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"fast/one:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]}]}`)
	}))
	defer srv.Close()

	now := time.Unix(1000, 0)
	p := newFreePool(srv.URL, "k", srv.Client())
	p.now = func() time.Time { return now }

	if got := p.nextCandidate(context.Background(), map[string]bool{}, false); got != openRouterFreeModel {
		t.Fatalf("after 503: got %q, want %q", got, openRouterFreeModel)
	}
	// Within cooldown, does not re-hit /models.
	if got := p.nextCandidate(context.Background(), map[string]bool{}, false); got != openRouterFreeModel || calls.Load() != 1 {
		t.Fatalf("during cooldown: got %q, calls=%d", got, calls.Load())
	}
	// After cooldown, retries /models and discovers the free candidate.
	now = now.Add(2 * time.Minute)
	if got := p.nextCandidate(context.Background(), map[string]bool{}, false); got != "fast/one:free" {
		t.Fatalf("after recovery: got %q, want fast/one:free", got)
	}
}

func TestEffortFallbackStripsReasoningWithoutPoisoningFreePool(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if strings.Contains(string(b), `"reasoning"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"unknown field reasoning"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"ok"}`)
	}))
	defer srv.Close()

	a := &impl{freePool: newFreePool(srv.URL, "k", srv.Client())}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/chat/completions",
		bytes.NewBufferString(`{"model":"a/b:free","reasoning":{"max_tokens":4096}}`))
	resp, err := a.effortFallback(req, srv.Client().Do)
	if err != nil {
		t.Fatalf("effortFallback: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(bodies) != 2 {
		t.Fatalf("status=%d bodies=%d, want 200 and 2", resp.StatusCode, len(bodies))
	}
	if strings.Contains(bodies[1], `"reasoning"`) {
		t.Errorf("retry still contained reasoning: %s", bodies[1])
	}
	if a.refused.has("default") {
		t.Errorf("freePool refusal must not poison global refused efforts")
	}
}

func TestCallWithSwitchesFreeModelOnLoopAndCutOff(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[
				{"id":"loopy/one:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning","structured_outputs"]},
				{"id":"cutoff/two:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
				{"id":"clean/three:free","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]}
			]}`)
			return
		}
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		m, _ := req["model"].(string)
		models = append(models, m)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		switch m {
		case "loopy/one:free":
			unit := "- In passage 8.168: data centers accounted for about 1.5 percent of global electricity consumption in 2024. Not 2022.\\n"
			for range 25 {
				_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"model\":\"loopy/one:free\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning\":\""+unit+"\"}}]}\n\n")
				flusher.Flush()
				select {
				case <-r.Context().Done():
					return
				default:
				}
			}
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		case "cutoff/two:free":
			_, _ = io.WriteString(w, "data: {\"id\":\"2\",\"model\":\"cutoff/two:free\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			_, _ = io.WriteString(w, "data: {\"id\":\"3\",\"model\":\"clean/three:free\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"# Report\\n\\nFinal clean answer.\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: openRouterFreeModel, ModelCallTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	impl := a.(*impl)
	impl.freePool = newFreePool(srv.URL, "k", srv.Client())

	res, err := a.Summarize(context.Background(), "write a report")
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if !strings.Contains(res.Report, "Final clean answer.") {
		t.Errorf("report = %q", res.Report)
	}
	if strings.Join(models, ",") != "loopy/one:free,cutoff/two:free,clean/three:free" {
		t.Errorf("models tried = %v", models)
	}
	// clean/three:free should now be promoted to front of the pool.
	if next := impl.freePool.nextCandidate(context.Background(), map[string]bool{}, false); next != "clean/three:free" {
		t.Errorf("nextCandidate after success = %q, want clean/three:free", next)
	}
}

func TestIsOpenRouterFree(t *testing.T) {
	if !isOpenRouterFree("openrouter/free", "https://openrouter.ai/api/v1") {
		t.Error("expected true for openrouter/free on openrouter.ai")
	}
	if isOpenRouterFree("deepseek/deepseek-v4.1-flash", "https://openrouter.ai/api/v1") {
		t.Error("expected false for named model")
	}
	if isOpenRouterFree("openrouter/free", "http://127.0.0.1:8080/v1") {
		t.Error("expected false for non-openrouter host")
	}
}

func TestCallWithPreservesCutOffReportIfFailoverFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[
				{"id":"cut/one:free","context_length":1000000,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]},
				{"id":"bad/two:free","context_length":262144,"pricing":{"prompt":"0","completion":"0"},"top_provider":{"max_completion_tokens":65536},"supported_parameters":["reasoning"]}
			]}`)
			return
		}
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["model"] == "cut/one:free" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"model\":\"cut/one:free\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Most of the report survived.\"},\"finish_reason\":\"length\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid key"}}`)
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: openRouterFreeModel, ModelCallTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	a.(*impl).freePool = newFreePool(srv.URL, "k", srv.Client())

	res, err := a.Summarize(context.Background(), "p")
	if err != nil {
		t.Fatalf("Summarize should keep usable cut-off report, got err=%v", err)
	}
	if !res.CutOff || !strings.Contains(res.Report, "Most of the report survived.") {
		t.Fatalf("got CutOff=%v Report=%q", res.CutOff, res.Report)
	}
}

func TestFreeFailoverRestAndConcurrentPool(t *testing.T) {
	ctx := context.Background()
	if freeFailoverRest(ctx, errSilent) == 0 {
		t.Error("expected errSilent to trigger failover")
	}
	if freeFailoverRest(ctx, &unanswered{wait: time.Second}) == 0 {
		t.Error("expected unanswered to trigger failover")
	}
	upStream429 := &ssestream.StreamError{Event: ssestream.Event{Data: []byte(`{"error":{"code":429,"message":"temporarily rate-limited upstream"}}`)}}
	if freeFailoverRest(ctx, upStream429) == 0 || !isFreeUpstreamStream429(upStream429) {
		t.Error("expected upstream stream 429 to fail over without tripping account limiter")
	}
	acct429 := &ssestream.StreamError{Event: ssestream.Event{Data: []byte(`{"error":{"code":429,"message":"Rate limit exceeded: free-models-per-min upstream"}}`)}}
	if freeFailoverRest(ctx, acct429) != 0 || isFreeUpstreamStream429(acct429) {
		t.Error("expected account per-minute 429 not to fail over")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if freeFailoverRest(cancelled, errSilent) != 0 {
		t.Error("cancelled parent context must not fail over")
	}

	// Empty answer rests the model instead of promoting it.
	p := &freePool{discovered: true, now: time.Now, models: []freeModel{{id: "empty:free", tools: true}, {id: "good:free", tools: true}}}
	im := &impl{freePool: p}
	att := &freeAttempt{model: "empty:free"}
	im.recordFreeOutcome(ctx, att, "   ")
	if got := p.nextCandidate(ctx, map[string]bool{}, true); got != "good:free" {
		t.Fatalf("after empty answer: nextCandidate = %q, want good:free", got)
	}

	// Concurrent discover/nextCandidate/rest/succeed stays race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				c := p.nextCandidate(ctx, map[string]bool{}, false)
				p.rest(c, time.Millisecond)
				p.succeed(c)
			}
		})
	}
	wg.Wait()
}

func TestLoopingOutsideFreePoolRetriesAtMostOnce(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		unit := "- In passage 8.168: data centers accounted for about 1.5 percent of global electricity consumption in 2024. Not 2022.\\n"
		for range 25 {
			_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning\":\""+unit+"\"}}]}\n\n")
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			default:
			}
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()

	a, err := New(Config{OpenAIAPIKey: "k", OpenAIBaseURL: srv.URL, OpenAIModel: "paid/model", ModelCallTimeout: 5 * time.Second, ModelCallRetries: 4})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Summarize(context.Background(), "p")
	if !errors.Is(err, errLooping) {
		t.Fatalf("err = %v, want errLooping", err)
	}
	if n := requests.Load(); n != 2 {
		t.Fatalf("requests = %d, want 2 (initial + 1 retry max)", n)
	}
}
