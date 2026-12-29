package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// loadedServer is a model server whose context routes answer as routes says,
// "METHOD /path" to body, and 404 without one. It answers every completion.
type loadedServer struct {
	mu     sync.Mutex
	routes map[string]string
	asked  []string
	bodies []map[string]any
}

func newLoadedServer(t *testing.T, cfg Config, routes map[string]string) (*loadedServer, Assistant) {
	t.Helper()
	s := &loadedServer{routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			s.bodies = append(s.bodies, req)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"{\\\"claims\\\":[]}\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		s.asked = append(s.asked, r.Method+" "+r.URL.Path)
		answer, ok := s.routes[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(srv.Close)
	cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, cfg.OpenAIModel, cfg.ModelCallRetries = "k", srv.URL+"/v1", "small:3b", 2
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, a
}

func (s *loadedServer) set(route, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[route] = body
}

// last is the output limit of the last completion asked for, nil for none, and
// how many were.
func (s *loadedServer) last() (limit any, requests int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bodies) == 0 {
		return nil, 0
	}
	return s.bodies[len(s.bodies)-1]["max_completion_tokens"], len(s.bodies)
}

func (s *loadedServer) questions() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.asked, ", ")
}

func ollamaPS(size int) string {
	return fmt.Sprintf(`{"models":[{"name":"small:3b","context_length":%d}]}`, size)
}

// Every streamed call asked for 64,000 output tokens, also of a server whose
// whole context was smaller and which accepted that.
func TestOutputLimitFitsTheLoadedContext(t *testing.T) {
	const size = 32768
	for name, routes := range map[string]map[string]string{
		"Ollama":           ollamaRoutes(size, ""),
		"LM Studio":        {"GET /api/v1/models": fmt.Sprintf(`{"models":[{"key":"small:3b","loaded_instances":[{"id":"small:3b","config":{"context_length":%d}}]}]}`, size)},
		"older LM Studio":  {"GET /api/v0/models": fmt.Sprintf(`{"data":[{"id":"small:3b","loaded_context_length":%d}]}`, size)},
		"llama.cpp":        {"GET /props": fmt.Sprintf(`{"default_generation_settings":{"n_ctx":%d},"total_slots":1}`, size)},
		"llama.cpp router": {"GET /props": fmt.Sprintf(`{"role":"router","default_generation_settings":{"n_ctx":%d}}`, size)},
	} {
		t.Run(name, func(t *testing.T) {
			s, a := newLoadedServer(t, Config{}, routes)
			// 40,000 characters of English are about 10,000 tokens.
			if _, err := a.Analyze(context.Background(), strings.Repeat("some page text. ", 2500)); err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			limit, n := s.last()
			got, _ := limit.(float64)
			if n != 1 || got < 15000 || got > size-11000 {
				t.Errorf("%d requests, the last for %v output tokens; want one that leaves over 11000 of %d for the prompt", n, limit, size)
			}
			if strings.Contains(s.questions(), "/api/generate") {
				t.Errorf("a run loaded the model to learn its context: %s", s.questions())
			}
		})
	}
}

func TestOutputLimitUnchangedInALargeContext(t *testing.T) {
	s, a := newLoadedServer(t, Config{}, ollamaRoutes(131072, ""))
	if _, err := a.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if limit, _ := s.last(); limit != float64(streamedMaxTokens) {
		t.Errorf("asked for %v output tokens, want %d", limit, streamedMaxTokens)
	}
}

// A model not loaded yet has no context to read, and the call that loads it is
// sent as before. The next one finds it.
func TestContextIsAskedForUntilTheModelIsLoaded(t *testing.T) {
	routes := ollamaRoutes(0, "")
	routes["GET /api/ps"] = `{"models":[]}`
	s, a := newLoadedServer(t, Config{}, routes)
	ctx := context.Background()
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if limit, _ := s.last(); limit != float64(streamedMaxTokens) {
		t.Errorf("before the model was loaded: asked for %v output tokens, want %d", limit, streamedMaxTokens)
	}
	s.set("GET /api/ps", ollamaPS(32768))
	if _, err := a.Analyze(ctx, "p"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if limit, _ := s.last(); limit == nil || limit.(float64) >= 32768 {
		t.Errorf("once it was loaded: asked for %v output tokens, want less than 32768", limit)
	}
}

// A server of another kind is asked once, not before every call, and a
// harness's bridge and a hosted provider not at all.
func TestUnknownContextLeavesRequestsUnchanged(t *testing.T) {
	for name, c := range map[string]struct {
		cfg  Config
		asks bool
	}{
		"another server": {Config{}, true},
		"behind Pi":      {Config{Harness: "Pi", UpstreamEndpoint: "http://localhost:11434/v1"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, a := newLoadedServer(t, c.cfg, map[string]string{})
			var asked string
			for i := range 2 {
				if _, err := a.Analyze(context.Background(), strings.Repeat("word ", 60000)); err != nil {
					t.Fatalf("Analyze: %v", err)
				}
				if limit, n := s.last(); n != i+1 || limit != float64(streamedMaxTokens) {
					t.Errorf("request %d asked for %v output tokens, want %d", n, limit, streamedMaxTokens)
				}
				if i == 0 {
					asked = s.questions()
				}
			}
			if got := s.questions(); got != asked || (got != "") != c.asks {
				t.Errorf("asked %q, then %q; want questions %v, and none for the second call", asked, got, c.asks)
			}
		})
	}
	im, _, err := connect(Config{OpenAIAPIKey: "k", OpenAIBaseURL: "https://api.example.com/v1", OpenAIModel: "m"}, false)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if im.context.ask != nil {
		t.Error("a hosted provider would be asked for its context")
	}
}

// A prompt that nearly fills the context is sent with the limit that fits, and
// one that leaves no room to answer is refused before it is sent. A call was
// first sent without a limit here, which brings back a shorter num_predict of
// the model's, or lets it write past the context.
func TestNearlyFullContext(t *testing.T) {
	const size = 16384
	s, a := newLoadedServer(t, Config{}, ollamaRoutes(size, ""))
	ctx := context.Background()

	// The words are four tokens a time: about 11,000 here.
	if _, err := a.Analyze(ctx, strings.Repeat("some page text. ", 2750)); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	limit, n := s.last()
	if got, _ := limit.(float64); n != 1 || got < minAnswerRoom || got > size-11000 {
		t.Errorf("%d requests, the last for %v output tokens; want one for %d to %d", n, limit, minAnswerRoom, size-11000)
	}

	full := strings.Repeat("some page text. ", 3900)
	_, err := a.Analyze(ctx, full)
	if err == nil || !strings.Contains(err.Error(), "the server's context is too small for this call: it is 16384 tokens (the prompt is estimated at up to 1") ||
		!strings.Contains(err.Error(), "OLLAMA_CONTEXT_LENGTH or num_ctx") {
		t.Errorf("error = %v, want the context named too small, with its size, the prompt's and how to raise it", err)
	}
	if _, n := s.last(); n != 1 {
		t.Errorf("%d requests, want the full prompt not sent", n)
	}

	// The context raised, the same run goes on.
	s.set("GET /api/ps", ollamaPS(65536))
	if _, err := a.Analyze(ctx, full); err != nil {
		t.Errorf("Analyze after the context was raised: %v", err)
	}
}

// Too low an estimate lets the limit pass the context, and too high a one
// refuses a prompt that fits. The counts are qwen3.5's, from Ollama.
func TestPromptTokens(t *testing.T) {
	file := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for name, c := range map[string]struct {
		text   string
		tokens int
	}{
		"number table": {file("../tools/testdata/http-status-codes.md"), 3501},
		"page table":   {file("../tools/testdata/census-vintage-2024-cities.md"), 5621},
		"JSON":         {file("../ui/testdata/checker/combined.json"), 2330},
		"English":      {strings.Repeat("A leaf takes in carbon dioxide through small pores on its underside, and light absorbed by chlorophyll drives the reactions that turn it into sugar. Researchers measured the rate at several temperatures and found that it fell sharply above 35 degrees. ", 40), 1921},
		"German":       {strings.Repeat("Die Untersuchung der Wasserversorgung zeigte, dass größere Städte ihre Leitungsnetze häufiger überprüfen, während kleinere Gemeinden auf Fördermittel für die Instandhaltung angewiesen sind. ", 40), 1401},
		"Chinese":      {strings.Repeat("深度研究工具会搜索网页并核对每一个结论，然后写出一份带有引用的报告。本地模型的上下文长度有限。", 60), 1440},
		"Russian":      {strings.Repeat("Инструмент ищет страницы в сети, проверяет каждое утверждение и пишет отчёт со ссылками на источники. ", 60), 1382},
		"Arabic":       {strings.Repeat("تبحث الأداة في صفحات الويب وتتحقق من كل ادعاء ثم تكتب تقريرا مع المصادر. ", 60), 1262},
	} {
		content, _ := json.Marshal([]map[string]string{{"content": c.text}})
		got := promptTokens(map[string]json.RawMessage{"messages": content})
		if got < c.tokens || got > c.tokens*3/2+templateTokens {
			t.Errorf("%s: %d tokens estimated for %d", name, got, c.tokens)
		}
	}
	image := `[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 400000) + `"}}]}]`
	if got := promptTokens(map[string]json.RawMessage{"messages": json.RawMessage(image)}); got > 5000 {
		t.Errorf("an image counted as %d tokens", got)
	}
}
