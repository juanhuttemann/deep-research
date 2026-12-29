package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// modelServer answers doctor's model list and the given "METHOD /path"
// routes, 404 to the rest, and records what it was asked.
func modelServer(t *testing.T, routes map[string]string) (Config, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		mu.Lock()
		asked = append(asked, strings.TrimSpace(route+" "+string(body)))
		mu.Unlock()
		answer, ok := routes[route]
		if !ok && route == "GET /v1/models" {
			answer, ok = `{"data":[]}`, true
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(srv.Close)
	cfg := Config{OpenAIAPIKey: "none", OpenAIBaseURL: srv.URL + "/v1", OpenAIModel: "small:3b", DoctorConcurrency: 3,
		Scraper: "none", ModelCallTimeout: time.Second}
	return cfg, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(asked) }
}

// ollamaRoutes is an Ollama whose model, of 131072 tokens at most, loads with
// size tokens. The shapes are what 0.40.17 answers.
func ollamaRoutes(size int, parameters string) map[string]string {
	p, _ := json.Marshal(parameters)
	return map[string]string{
		"POST /api/show":     fmt.Sprintf(`{"parameters":%s,"model_info":{"general.architecture":"llama","llama.context_length":131072}}`, p),
		"POST /api/generate": `{"model":"small:3b","response":"","done":true,"done_reason":"load"}`,
		"GET /api/ps":        fmt.Sprintf(`{"models":[{"name":"other:1b","context_length":99},{"name":"small:3b","context_length":%d}]}`, size),
	}
}

func contextLine(t *testing.T, cfg Config) (Check, bool) {
	t.Helper()
	for _, c := range Diagnose(context.Background(), cfg, nil) {
		if c.Name == "context" {
			return c, true
		}
	}
	return Check{}, false
}

// Doctor said "ready to run" of an Ollama with its default context of 4096,
// and the next run failed at the analysis.
func TestDoctorWarnsOfASmallOllamaContext(t *testing.T) {
	cfg, asked := modelServer(t, ollamaRoutes(4096, "stop \"<|x|>\""))
	c, ok := contextLine(t, cfg)
	if !ok || !c.OK || !c.Warn || c.Detail != "4096 tokens in Ollama: too small for a fact-checked run" ||
		!strings.Contains(c.Fix, "OLLAMA_CONTEXT_LENGTH") || !strings.Contains(c.Fix, "32768") {
		t.Errorf("context check = %+v, %v", c, ok)
	}
	// No prompt: the load generates nothing.
	if want := `POST /api/generate {"model":"small:3b","stream":false}`; !slices.Contains(asked(), want) {
		t.Errorf("asked %q, want %q", asked(), want)
	}
}

// With OLLAMA_KEEP_ALIVE=0 the model was unloaded before /api/ps was asked,
// and its small context went unsaid. A keep_alive is sent only then: it would
// cut short a model the user keeps loaded.
func TestDoctorSeesAnOllamaModelThatIsUnloadedAtOnce(t *testing.T) {
	const plain, kept = `{"model":"small:3b","stream":false}`, `{"keep_alive":"10s","model":"small:3b","stream":false}`
	for name, tc := range map[string]struct {
		unloads bool
		want    []string
	}{
		"OLLAMA_KEEP_ALIVE=0": {true, []string{plain, kept}},
		"kept by Ollama":      {false, []string{plain}},
	} {
		t.Run(name, func(t *testing.T) {
			routes := ollamaRoutes(4096, "")
			var mu sync.Mutex
			var loads []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				route := r.Method + " " + r.URL.Path
				switch {
				case route == "GET /v1/models":
					fmt.Fprint(w, `{"data":[]}`)
				case route == "GET /api/ps" && tc.unloads && len(loads) < 2:
					fmt.Fprint(w, `{"models":[]}`)
				case routes[route] != "":
					if route == "POST /api/generate" {
						body, _ := io.ReadAll(r.Body)
						loads = append(loads, string(body))
					}
					fmt.Fprint(w, routes[route])
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cfg := Config{OpenAIAPIKey: "none", OpenAIBaseURL: srv.URL + "/v1", OpenAIModel: "small:3b", Scraper: "none", ModelCallTimeout: time.Second}
			if c, ok := contextLine(t, cfg); !ok || !c.Warn || !strings.HasPrefix(c.Detail, "4096 tokens in Ollama") {
				t.Errorf("context check = %+v, %v", c, ok)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(loads, tc.want) {
				t.Errorf("loads %q, want %q", loads, tc.want)
			}
		})
	}
}

func TestDoctorContextThreshold(t *testing.T) {
	for size, warn := range map[int]bool{16383: true, 16384: false, 32768: false} {
		cfg, _ := modelServer(t, ollamaRoutes(size, ""))
		c, ok := contextLine(t, cfg)
		if !ok || c.Warn != warn || (c.Fix != "") != warn || !strings.HasPrefix(c.Detail, fmt.Sprintf("%d tokens in Ollama", size)) {
			t.Errorf("%d tokens: %+v, %v, want warn %v", size, c, ok, warn)
		}
	}
}

// The model's maximum is known before it is loaded, and is not what it runs
// with: when the load or its context is missing, nothing is said.
func TestDoctorNeverReportsTheMaximumContext(t *testing.T) {
	// A second load carries a keep_alive that would unload a model the user
	// keeps, so only one that /api/ps shows to be gone gets it.
	for name, tc := range map[string]struct {
		change func(map[string]string)
		loads  int
	}{
		"load failed":       {func(r map[string]string) { delete(r, "POST /api/generate") }, 1},
		"not listed loaded": {func(r map[string]string) { r["GET /api/ps"] = `{"models":[]}` }, 2},
		"older ps":          {func(r map[string]string) { r["GET /api/ps"] = `{"models":[{"name":"small:3b"}]}` }, 1},
		"older ps, a copy": {func(r map[string]string) {
			r["GET /api/ps"] = `{"models":[{"name":"first:3b","digest":"d1"}]}`
			r["GET /api/tags"] = `{"models":[{"name":"small:3b","digest":"d1"}]}`
		}, 1},
		"ps failed": {func(r map[string]string) { delete(r, "GET /api/ps") }, 1},
	} {
		routes := ollamaRoutes(4096, "")
		tc.change(routes)
		cfg, asked := modelServer(t, routes)
		if c, ok := contextLine(t, cfg); ok {
			t.Errorf("%s: %+v, want no line", name, c)
		}
		loads := 0
		for _, s := range asked() {
			if strings.HasPrefix(s, "POST /api/generate") {
				loads++
			}
		}
		if loads != tc.loads {
			t.Errorf("%s: %d loads, want %d", name, loads, tc.loads)
		}
	}
	cfg, _ := modelServer(t, map[string]string{"GET /api/v1/models": `{"models":[{"key":"small:3b","max_context_length":131072,"loaded_instances":[]}]}`})
	if c, ok := contextLine(t, cfg); ok {
		t.Errorf("LM Studio, not loaded: %+v, want no line", c)
	}
}

// A cloud model has nothing to load here, and loading it would be a request
// to a hosted provider.
func TestDoctorDoesNotLoadOllamaCloudModels(t *testing.T) {
	// Ollama can forward even /api/show for these, so neither is sent.
	for _, model := range []string{"gemma4:cloud", "big:120b-cloud", "registry.ollama.ai/library/Gemma4:Cloud"} {
		cfg, asked := modelServer(t, ollamaRoutes(4096, ""))
		cfg.OpenAIModel = model
		c, ok := contextLine(t, cfg)
		if ok || slices.ContainsFunc(asked(), func(s string) bool { return strings.HasPrefix(s, "POST /api/") }) {
			t.Errorf("%s: %+v, %v after %q", model, c, ok, asked())
		}
	}
	// Another name can stand for one, which only the answer says.
	routes := ollamaRoutes(4096, "")
	routes["POST /api/show"] = `{"remote_model":"big","remote_host":"https://ollama.com:443","model_info":{"general.architecture":"x"}}`
	cfg, asked := modelServer(t, routes)
	c, ok := contextLine(t, cfg)
	if ok || slices.ContainsFunc(asked(), func(s string) bool { return strings.Contains(s, "/api/generate") }) {
		t.Errorf("context check = %+v, %v after %q", c, ok, asked())
	}
}

// Ollama takes a qualified name and lists the short one: comparing them as
// written found no loaded model, and the warning was lost.
func TestDoctorFindsAnOllamaModelByAnyOfItsNames(t *testing.T) {
	for model, listed := range map[string]string{
		"registry.ollama.ai/library/small:3b": "small:3b", "library/SMALL:3b": "small:3b", "small": "small:latest",
		"small:3b:local": "small:3b", "small:local": "small:latest", "me/small": "me/small:latest", "host:5000/me/small": "host:5000/me/small:latest",
	} {
		routes := ollamaRoutes(4096, "")
		routes["GET /api/ps"] = fmt.Sprintf(`{"models":[{"name":%q,"context_length":4096}]}`, listed)
		cfg, asked := modelServer(t, routes)
		cfg.OpenAIModel = model
		if c, ok := contextLine(t, cfg); !ok || !c.Warn {
			t.Errorf("%s listed as %s: %+v, %v", model, listed, c, ok)
		}
		// Ollama itself is asked for the name as configured.
		if want := fmt.Sprintf(`POST /api/generate {"model":%q,"stream":false}`, model); !slices.Contains(asked(), want) {
			t.Errorf("asked %q, want %q", asked(), want)
		}
	}
	if ollamaName("me/small:3b") == ollamaName("small:3b") {
		t.Error("another namespace's model is taken for the library's")
	}
}

// A copy of a model already loaded runs on its runner, which Ollama lists
// under the first name only, so the copy's small context went unsaid.
func TestDoctorFindsACopyOfALoadedOllamaModel(t *testing.T) {
	const ggufA, ggufB = "FROM /m/blobs/sha256-aa\nPARAMETER temperature 1", "# FROM copy:3b\nFROM /m/blobs/sha256-aa"
	for name, tc := range map[string]struct {
		loaded, copied string // the Modelfiles
		tag            string // the copy's digest in /api/tags; the loaded model's is d1
		manifests      string // the copy's, in /api/show
		found          bool
	}{
		"GGUF, same weights and another digest": {ggufA, ggufB, "d2", `[]`, true},
		"GGUF, other weights":                   {"FROM /m/blobs/sha256-bb", ggufB, "d2", `[]`, false},
		// /api/show names no files for an MLX model, only the model.
		"MLX copy":                   {"FROM small:3b", "FROM copy:3b", "d1", `[]`, true},
		"MLX copy, prefixed digest":  {"FROM small:3b", "FROM copy:3b", "sha256:d1", `[]`, true},
		"MLX copy, several runners":  {"FROM small:3b", "FROM copy:3b", "parent", `[{"digest":"d0"},{"digest":"sha256:d1","selected":true}]`, true},
		"MLX, the other runner's":    {"FROM small:3b", "FROM copy:3b", "parent", `[{"digest":"d1"},{"digest":"d0","selected":true}]`, false},
		"MLX, another model":         {"FROM small:3b", "FROM copy:3b", "d2", `[]`, false},
		"MLX, no digest is no match": {"FROM same", "FROM same", "", `[]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Model string }
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch r.URL.Path {
				case "/v1/models":
					fmt.Fprint(w, `{"data":[]}`)
				case "/api/show":
					file, manifests := tc.loaded, `[]`
					if req.Model == "copy:3b" {
						file, manifests = tc.copied, tc.manifests
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"modelfile": file, "manifests": json.RawMessage(manifests),
						"model_info": map[string]any{"general.architecture": "llama"}})
				case "/api/generate":
					fmt.Fprint(w, `{"done":true}`)
				case "/api/ps":
					digest := "d1"
					if tc.tag == "" {
						digest = ""
					}
					fmt.Fprintf(w, `{"models":[{"name":"small:3b","digest":%q,"context_length":4096}]}`, digest)
				case "/api/tags":
					fmt.Fprintf(w, `{"models":[{"name":"small:3b","digest":"d1"},{"name":"copy:3b","digest":%q}]}`, tc.tag)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			cfg := Config{OpenAIAPIKey: "none", OpenAIBaseURL: srv.URL + "/v1", OpenAIModel: "copy:3b", Scraper: "none", ModelCallTimeout: time.Second}
			if c, ok := contextLine(t, cfg); ok != tc.found || c.Warn != tc.found {
				t.Errorf("%+v, %v, want found %v", c, ok, tc.found)
			}
		})
	}
}

func TestDoctorContextOfLMStudioAndLlamaCpp(t *testing.T) {
	const v1 = `{"models":[{"key":"small:3b","max_context_length":131072,"loaded_instances":[{"id":"small:3b","config":{"context_length":%d,"parallel":%d}}]}]}`
	for name, tc := range map[string]struct {
		routes      map[string]string
		concurrency int
		detail      string
		fixes       []string
	}{
		"LM Studio shared": {map[string]string{"GET /api/v1/models": fmt.Sprintf(v1, 65536, 4)}, 3,
			"65536 tokens in LM Studio; up to 4 calls at once may share it, and drsh's concurrency is 3", []string{"concurrency: 1"}},
		"LM Studio, one call at a time": {map[string]string{"GET /api/v1/models": fmt.Sprintf(v1, 65536, 4)}, 1, "65536 tokens in LM Studio", nil},
		"LM Studio, one slot":           {map[string]string{"GET /api/v1/models": fmt.Sprintf(v1, 65536, 1)}, 3, "65536 tokens in LM Studio", nil},
		"LM Studio small and shared": {map[string]string{"GET /api/v1/models": fmt.Sprintf(v1, 4096, 4)}, 3,
			"4096 tokens in LM Studio: too small for a fact-checked run; up to 4 calls at once may share it, and drsh's concurrency is 3",
			[]string{"lms unload small:3b, then lms load small:3b --context-length 32768; and", "concurrency: 1"}},
		// lms load takes the key, not the name the API answers to.
		"LM Studio with an identifier": {map[string]string{"GET /api/v1/models": `{"models":[{"key":"maker/small-3b","loaded_instances":[{"id":"small:3b","config":{"context_length":4096,"parallel":1}}]}]}`}, 3,
			"4096 tokens in LM Studio: too small for a fact-checked run",
			[]string{"lms unload small:3b, then lms load maker/small-3b --context-length 32768 --identifier small:3b"}},
		// It answers unknown routes with a 200 and an error.
		"older LM Studio": {map[string]string{"GET /props": `{"error":"Unexpected endpoint"}`, "GET /api/v1/models": `{"error":"Unexpected endpoint"}`,
			"GET /api/v0/models": `{"data":[{"id":"small:3b","max_context_length":131072,"loaded_context_length":8192}]}`}, 3,
			"8192 tokens in LM Studio: too small for a fact-checked run", []string{"lms load <model key> --context-length 32768 --identifier small:3b (lms ls shows the key)"}},
		"model too small": {map[string]string{"GET /api/v0/models": `{"data":[{"id":"small:3b","max_context_length":8192,"loaded_context_length":4096}]}`}, 3,
			"4096 tokens in LM Studio: too small for a fact-checked run", []string{"use a model with a larger context: this one supports at most 8192 tokens"}},
		"llama.cpp": {map[string]string{"GET /props": `{"default_generation_settings":{"n_ctx":2048},"total_slots":4}`}, 3,
			"2048 tokens in llama.cpp: too small for a fact-checked run", []string{"-c 32768 -np 1, or with -c 131072 -np 4"}},
		"llama.cpp, one slot": {map[string]string{"GET /props": `{"default_generation_settings":{"n_ctx":4096},"total_slots":1}`}, 3,
			"4096 tokens in llama.cpp: too small for a fact-checked run", []string{"-c 32768 -np 1"}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _ := modelServer(t, tc.routes)
			cfg.DoctorConcurrency = tc.concurrency
			c, ok := contextLine(t, cfg)
			if !ok || !c.OK || c.Detail != tc.detail || c.Warn != (tc.fixes != nil) || (c.Fix != "") != c.Warn {
				t.Errorf("context check = %+v, %v", c, ok)
			}
			for _, fix := range tc.fixes {
				if !strings.Contains(c.Fix, fix) {
					t.Errorf("fix %q lacks %q", c.Fix, fix)
				}
			}
		})
	}
}

// With --kv-unified-per-slot 8192, a slot stayed at 8192 after either restart
// doctor suggested.
func TestLlamaCppFixNamesTheLimitPerSlot(t *testing.T) {
	const limit = "; if you set --kv-unified-per-slot, remove it or raise it to 32768"
	for slots, want := range map[int]string{
		0: "restart llama-server with -c 32768 -np 1" + limit,
		1: "restart llama-server with -c 32768 -np 1" + limit,
		4: "restart llama-server with -c 32768 -np 1, or with -c 131072 -np 4 to keep its 4 slots, which share out -c" + limit,
	} {
		if got := llamaCppFix(slots); got != want {
			t.Errorf("%d slots: %q, want %q", slots, got, want)
		}
	}
	cfg, _ := modelServer(t, map[string]string{"GET /props": `{"default_generation_settings":{"n_ctx":8192},"total_slots":1}`,
		"GET /v1/models": `{"data":[{"id":"small:3b","meta":{"n_ctx_train":131072}}]}`})
	if c, ok := contextLine(t, cfg); !ok || !strings.HasPrefix(c.Detail, "8192 tokens in llama.cpp") || !strings.HasSuffix(c.Fix, limit) {
		t.Errorf("context check = %+v, %v", c, ok)
	}
}

// llama-server caps a slot at the context the model was trained with, so for a
// model of 2048 no -c it was told to restart with changed anything.
func TestDoctorSendsACappedLlamaCppModelElsewhere(t *testing.T) {
	const small = `{"id":"%s","aliases":["%s"],"owned_by":"llamacpp","meta":{"n_ctx_train":%d}}`
	one := func(id string, trained int) string { return fmt.Sprintf(small, id, "", trained) }
	for name, tc := range map[string]struct {
		models string
		capped bool
	}{
		"capped":                   {one("small:3b", 2048), true},
		"served under a file name": {one("/models/small.gguf", 2048), true},
		"by its alias":             {one("other", 131072) + "," + fmt.Sprintf(small, "x", "small:3b", 2048), true},
		"larger model":             {one("small:3b", 131072), false},
		"another model's maximum":  {one("other", 2048) + `,{"id":"small:3b","meta":null}`, false},
		"not said":                 {`{"id":"small:3b","meta":null}`, false},
	} {
		cfg, _ := modelServer(t, map[string]string{"GET /v1/models": `{"data":[` + tc.models + `]}`,
			"GET /props": `{"default_generation_settings":{"n_ctx":2048},"total_slots":1}`})
		want := llamaCppFix(1)
		if tc.capped {
			want = "use a model with a larger context: this one supports at most 2048 tokens"
		}
		if c, ok := contextLine(t, cfg); !ok || c.Detail != "2048 tokens in llama.cpp: too small for a fact-checked run" || c.Fix != want {
			t.Errorf("%s: %+v, %v, want fix %q", name, c, ok, want)
		}
	}
}

// A llama.cpp router gives a placeholder context of 0 for itself, so a loaded
// model's small one went unsaid. One not loaded gets no line and is not
// loaded: neither by its /props nor by a request meant for another server.
func TestDoctorAsksALlamaCppRouterForTheModel(t *testing.T) {
	for name, tc := range map[string]struct {
		model, detail string
	}{
		"loaded":     {"maker/small:Q4_K_M", "2048 tokens in llama.cpp: too small for a fact-checked run"},
		"not loaded": {"idle", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				mu.Lock()
				asked = append(asked, r.Method+" "+r.URL.Path)
				mu.Unlock()
				switch {
				case r.URL.Path == "/v1/models":
					fmt.Fprint(w, `{"data":[{"id":"maker/small:Q4_K_M"},{"id":"idle"}]}`)
				case r.URL.Path != "/props":
					http.NotFound(w, r)
				case !q.Has("model"):
					fmt.Fprint(w, `{"role":"router","default_generation_settings":{"params":{},"n_ctx":0}}`)
				case q.Get("autoload") != "false":
					t.Errorf("asked %s, which loads the model", r.URL)
				case q.Get("model") == "maker/small:Q4_K_M":
					fmt.Fprint(w, `{"default_generation_settings":{"n_ctx":2048},"total_slots":4}`)
				default:
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"code":400,"message":"model is not loaded","type":"invalid_request_error"}}`)
				}
			}))
			defer srv.Close()
			cfg := Config{OpenAIAPIKey: "none", OpenAIBaseURL: srv.URL + "/v1", OpenAIModel: tc.model, Scraper: "none", ModelCallTimeout: time.Second}
			c, ok := contextLine(t, cfg)
			if ok != (tc.detail != "") || c.Detail != tc.detail || c.Warn != ok || strings.Contains(c.Fix, "-c 131072 -np 4") != ok {
				t.Errorf("context check = %+v, %v", c, ok)
			}
			mu.Lock()
			defer mu.Unlock()
			want := []string{"GET /v1/models", "POST /v1/chat/completions", "GET /props", "GET /props"}
			if ok {
				want = append(want, "GET /v1/models") // for the model's maximum
			}
			if !slices.Equal(asked, want) {
				t.Errorf("asked %q, want %q", asked, want)
			}
		})
	}
}

// A base URL's own query, such as a proxy's key, goes with every request.
func TestAskServerKeepsTheBaseQuery(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.String()
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	for base, want := range map[string]string{"/v1": "/props?a=b", "/v1/?key=x": "/props?key=x&a=b", "/llm/v1": "/llm/props?a=b"} {
		var out struct{}
		if !askServer(context.Background(), Config{OpenAIBaseURL: srv.URL + base}, time.Second, "/props?a=b", nil, &out) || got != want {
			t.Errorf("%s: asked %q, want %q", base, got, want)
		}
	}
}

// With a model loaded twice, only an exact ID says which one answers.
func TestLoadedInstanceIsTheOneThatAnswers(t *testing.T) {
	var two lmStudioModel
	if err := json.Unmarshal([]byte(`{"key":"m","loaded_instances":[{"id":"m:2","config":{"context_length":4096}},{"id":"m:3","config":{"context_length":8192}}]}`), &two); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]int{"m:3": 8192, "m": 0, "other": 0} {
		if _, in := loadedInstance([]lmStudioModel{two}, model); in.Config.Context != want {
			t.Errorf("%s: context %d, want %d", model, in.Config.Context, want)
		}
	}
}

// A server that does not say, a harness's bridge and a check that already
// failed get no line, and the last two no extra request.
func TestDoctorContextIsSilentWhenUnknown(t *testing.T) {
	silent, _ := modelServer(t, nil)
	if c, ok := contextLine(t, silent); ok {
		t.Errorf("a server with none of the routes: %+v", c)
	}
	bridge, asked := modelServer(t, ollamaRoutes(4096, ""))
	bridge.Harness = "Pi"
	if c, ok := contextLine(t, bridge); ok || len(asked()) != 1 {
		t.Errorf("behind a harness: %+v after %q", c, asked())
	}
	keyless, asked := modelServer(t, ollamaRoutes(4096, ""))
	keyless.OpenAIAPIKey = ""
	if c, ok := contextLine(t, keyless); ok || len(asked()) != 0 {
		t.Errorf("with a failed model check: %+v after %q", c, asked())
	}
	// Login's check never loads a model.
	login, asked := modelServer(t, ollamaRoutes(4096, ""))
	if c := CheckModel(context.Background(), login); !c.OK || !slices.Equal(asked(), listAndKey) {
		t.Errorf("CheckModel = %+v after %q", c, asked())
	}
}

// Hosted providers get no extra requests: only these hosts are asked.
func TestOnLocalNetwork(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST.": true, "127.0.0.1": true, "::1": true, "10.0.0.5": true, "192.168.1.20": true,
		"169.254.3.4": true, "fe80::1": true, "fd00::1": true, "gpu-box": true, "studio.local": true, "host.docker.internal": true,
		"openrouter.ai": false, "8.8.8.8": false, "local.example.com": false, "2606:4700::1": false, "": false,
	} {
		if got := onLocalNetwork(host); got != want {
			t.Errorf("onLocalNetwork(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestOllamaFixFitsTheSystem(t *testing.T) {
	for _, tc := range []struct {
		goos   string
		here   bool
		numCtx int
		want   string
		not    string
	}{
		{"linux", true, 0, "systemctl edit ollama.service", "launchctl"},
		{"darwin", true, 0, "launchctl setenv OLLAMA_CONTEXT_LENGTH 32768", "systemctl"},
		{"windows", true, 0, "Start menu", "ollama serve"},
		{"freebsd", true, 0, "OLLAMA_CONTEXT_LENGTH=32768 ollama serve", "systemctl"},
		{"linux", false, 0, "set OLLAMA_CONTEXT_LENGTH=32768 for the Ollama server", "systemctl"},
		{"linux", true, 8192, "PARAMETER num_ctx 32768", "OLLAMA_CONTEXT_LENGTH"},
	} {
		got := ollamaFix(tc.goos, "m", tc.here, tc.numCtx)
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.not) {
			t.Errorf("%+v: %q", tc, got)
		}
	}
	// The app's own setting replaces the variable, so it has to come first.
	const slider = "move Context length to 32k"
	for _, goos := range []string{"darwin", "windows"} {
		got := ollamaFix(goos, "m", true, 0)
		if at := strings.Index(got, slider); at < 0 || at > strings.Index(got, "OLLAMA_CONTEXT_LENGTH") {
			t.Errorf("%s: the app's setting is not before the variable: %q", goos, got)
		}
		for name, other := range map[string]string{
			"remote": ollamaFix(goos, "m", false, 0), "num_ctx": ollamaFix(goos, "m", true, 8192),
		} {
			if strings.Contains(other, slider) {
				t.Errorf("%s, %s: names the app's setting: %q", goos, name, other)
			}
		}
	}
	if got := ollamaFix("linux", "m", true, 0); strings.Contains(got, slider) {
		t.Errorf("linux: names the app's setting: %q", got)
	}
	if got := modelfileContext("stop    \"<|x|>\"\nnum_ctx                        8192\ntop_k 20"); got != 8192 {
		t.Errorf("modelfileContext = %d", got)
	}
}
