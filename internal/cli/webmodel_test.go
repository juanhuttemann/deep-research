package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

func TestLoadOnChangeLoadsOncePerConfiguration(t *testing.T) {
	mark, loads := "a", 0
	var fail error
	load := loadOnChange(func() string { return mark }, func() (Deps, error) {
		loads++
		d := Deps{}
		d.Config.OpenAIModel = mark
		return d, fail
	})
	check := func(step, model string, wantLoads int, wantErr bool) {
		t.Helper()
		d, err := load()
		if (err != nil) != wantErr || d.Config.OpenAIModel != model || loads != wantLoads {
			t.Errorf("%s: model %q, %d loads, err %v; want %q, %d, error %v", step, d.Config.OpenAIModel, loads, err, model, wantLoads, wantErr)
		}
	}
	check("first", "a", 1, false)
	check("unchanged", "a", 1, false)
	mark, fail = "b", errors.New("locked")
	check("a load that fails", "", 2, true)
	fail = nil
	check("tried again with no file changed", "b", 3, false)
	check("then kept", "b", 3, false)
}

func storeKey(t *testing.T, dir, provider, base string) {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(provider, auth.Credential{Key: "sk", BaseURL: base}); err != nil {
		t.Fatal(err)
	}
}

// fakeClaude puts on PATH a claude whose sign-in status is what the function
// it returns was last given.
func fakeClaude(t *testing.T) func(status string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("claude", "#!/bin/sh\ncat '"+dir+"/status'\n", 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func(status string) { write("status", status, 0o644) }
}

// savedModelsEnv is a config directory with model-b current and model-a
// before it, both on a local endpoint.
func savedModelsEnv(t *testing.T) (dir string, a, b auth.Selection) {
	t.Helper()
	dir, base := loginEnv(t, "sk")
	a = auth.Selection{Provider: "custom", Transport: "openai", BaseURL: base, Model: "model-a"}
	b = a
	b.Model = "model-b"
	storeKey(t, dir, "custom", base)
	for _, s := range []auth.Selection{a, b} {
		if err := auth.SaveSelection(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	return dir, a, b
}

// serveModel is what serve's page shows as the model now.
func serveModel(t *testing.T, load func() (Deps, error)) string {
	t.Helper()
	got, err := webInfo(load)()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	var info struct{ Model string }
	_ = json.Unmarshal(raw, &info)
	return info.Model
}

// serve kept the configuration it started with: a model saved by drsh model
// or a config.yaml edited in another terminal needed a restart.
func TestServeFollowsTheConfigFiles(t *testing.T) {
	dir, a, _ := savedModelsEnv(t)
	load := loadOnChange(config.Fingerprint, LoadDeps)
	if got := serveModel(t, load); got != "model-b" {
		t.Fatalf("model = %q, want model-b", got)
	}
	if err := auth.SaveSelection(dir, a); err != nil {
		t.Fatal(err)
	}
	if got := serveModel(t, load); got != "model-a" {
		t.Errorf("after drsh model: %q, want model-a", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("sub_topics: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := load(); err != nil || d.Config.SubTopics != 5 {
		t.Errorf("after an edit: sub_topics = %d, %v, want 5", d.Config.SubTopics, err)
	}
}

func TestWebModelsListAndPick(t *testing.T) {
	dir, a, _ := savedModelsEnv(t)
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	got, err := m.list()
	if err != nil {
		t.Fatal(err)
	}
	l := got.(webModelList)
	if len(l.Models) != 2 || l.Models[0].Model != "model-b" || !l.Models[0].Current || l.Models[1].Current || l.Note != "" {
		t.Fatalf("list = %+v", l)
	}
	if raw, _ := json.Marshal(l); strings.Contains(string(raw), a.BaseURL) {
		t.Errorf("the endpoint reached the page: %s", raw)
	}
	if got, err = m.pick(modelID(a)); err != nil {
		t.Fatal(err)
	}
	if l = got.(webModelList); l.Models[0].Model != "model-a" || !l.Models[0].Current {
		t.Errorf("after the pick: %+v", l)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != a {
		t.Errorf("saved %+v, want %+v", sel, a)
	}
	var se *web.StatusError
	if _, err := m.pick("nope"); !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Errorf("an unknown id: %v, want a 400", err)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != a {
		t.Errorf("a refused pick saved %+v", sel)
	}
}

// The environment wins over the pick, and the menu says so.
func TestWebModelsNameAnOverride(t *testing.T) {
	_, a, _ := savedModelsEnv(t)
	t.Setenv("OPENAI_MODEL", "from-the-shell")
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	if got, err := m.pick(modelID(a)); err != nil || !strings.Contains(got.(webModelList).Note, "from-the-shell") {
		t.Errorf("an overridden pick: %+v, %v", got, err)
	}
}

// The current model's key failing must not take away the menu that leaves it.
func TestWebModelsListWhenTheConfigDoesNotLoad(t *testing.T) {
	savedModelsEnv(t)
	m := &webModels{load: func() (Deps, error) { return Deps{}, errors.New("vault locked") }}
	got, err := m.list()
	if err != nil {
		t.Fatal(err)
	}
	if l := got.(webModelList); len(l.Models) != 2 || !strings.Contains(l.Note, "vault locked") {
		t.Errorf("list = %+v", l)
	}
}

// A launch loads once: a model saved between its settings being read and its
// command starting would have split it between two configurations.
func TestWebRunKeepsTheConfigurationItStartedWith(t *testing.T) {
	dir := t.TempDir()
	loads := 0
	load := func() (Deps, error) {
		loads++
		d := Deps{Assistant: always(stub{})}
		d.Config.DataFile = filepath.Join(dir, "r.jsonl")
		d.Config.Config = agent.Config{OpenAIModel: "m"}
		return d, nil
	}
	var out bytes.Buffer
	run := webRun(load, dir, io.Discard)
	for want := 1; want <= 2; want++ {
		run(context.Background(), web.Request{Question: "q", Settings: map[string]string{"mode": "quick"}}, &out)
		if loads != want {
			t.Fatalf("run %d: %d loads, want one each", want, loads)
		}
	}
	if !strings.Contains(out.String(), `"status":"complete"`) {
		t.Errorf("no complete run:\n%s", out.String())
	}
}

// pickUnchecked is serve on p with report_images on and max_tokens at maxTokens,
// after the menu's pick of a saved model whose vision was never checked.
func pickUnchecked(t *testing.T, p *visionProvider, maxTokens int) (load func() (Deps, error)) {
	t.Helper()
	dir, a, _ := savedModelsEnv(t)
	t.Setenv("DEEP_RESEARCH_REPORT_IMAGES", "on")
	t.Setenv("DEEP_RESEARCH_MAX_TOKENS", strconv.Itoa(maxTokens))
	picked := auth.Selection{Provider: "seeing", Transport: "openai", BaseURL: p.url, Model: "model-c"}
	storeKey(t, dir, picked.Provider, picked.BaseURL)
	for _, s := range []auth.Selection{picked, a} {
		if err := auth.SaveSelection(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	load = loadOnChange(config.Fingerprint, LoadDeps)
	m := &webModels{load: load}
	got, err := m.pick(modelID(picked))
	if err != nil {
		t.Fatal(err)
	}
	if l := got.(webModelList); l.Models[0].Model != "model-c" || !l.Models[0].Current || l.Note != "" {
		t.Fatalf("after the pick: %+v", l)
	}
	if d, err := load(); err != nil || !d.Config.Report.Images || d.Config.Budget.MaxTokens != int64(maxTokens) {
		t.Fatalf("the setup under test: %v, images %v, %+v", err, d.Config.Report.Images, d.Config.Budget)
	}
	if n := p.requests.Load(); n != 0 {
		t.Fatalf("the pick made %d model requests; want none", n)
	}
	return load
}

const planningWithImages = `{"question":"How do suspension bridges carry load?","depth":{"key":"quick"},"sub_topics":[{"name":"Cables"}],"report":{"images":true},` +
	`"cost":{"name":"Plan","wall_ms":1000,"model_calls":2,"attempts":2,"input_tokens":200,"output_tokens":40}}`

// With report_images on, the pick itself checked the model's vision, under
// no cap and counted nowhere, and cached the pass: the review's check then
// found nothing to spend, and the plan and its run missed a billed request.
func TestModelPickLeavesTheImageCheckToTheReview(t *testing.T) {
	p := newVisionProvider(t)
	load := pickUnchecked(t, p, 10_000)
	got, err := webPlan(t.Context(), load, json.RawMessage(planningWithImages), ui.SettingImages, "on")
	if err != nil {
		t.Fatal(err)
	}
	plan, cost := reviewedCost(t, got)
	if p.requests.Load() != 1 || cost == nil || cost.ModelCalls != 3 || cost.InputTokens != 210 || cost.OutputTokens != 48 {
		t.Fatalf("after %d requests the plan carries %+v; want the one check added: 3 calls, 210 in, 48 out", p.requests.Load(), cost)
	}
	launchReviewed(t, p, load, plan)
}

// A plan already at its cap had the new model checked all the same.
func TestModelPickAtThePlansCapMakesNoRequest(t *testing.T) {
	p := newVisionProvider(t)
	load := pickUnchecked(t, p, 240)
	_, err := webPlan(t.Context(), load, json.RawMessage(planningWithImages), ui.SettingImages, "on")
	if err == nil || !strings.Contains(err.Error(), "max_tokens") || p.requests.Load() != 0 {
		t.Errorf("the review's check: %v after %d requests; want the cap's error and none", err, p.requests.Load())
	}
}

// A failed check is not cached, so the pick's and the start screen's were
// two requests for one choice.
func TestModelPickThatCannotSeeIsCheckedOnceOnTheStartScreen(t *testing.T) {
	p := newVisionProvider(t)
	p.wrong.Store(true)
	load := pickUnchecked(t, p, 0)
	if err := verifyWebVision(t.Context(), load); err == nil || p.requests.Load() != 1 {
		t.Errorf("the start screen's check: %v after %d requests; want a refusal after one", err, p.requests.Load())
	}
}

// Through the server: a switch from another site is refused before it saves.
func TestModelSwitchRefusesAnotherSite(t *testing.T) {
	dir, a, b := savedModelsEnv(t)
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	s, closeRoot, err := web.NewDir(context.Background(), t.TempDir(), nil, web.Hooks{Models: m.list, SetModel: m.pick})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	post := func(site string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/api/model", strings.NewReader(`{"id":"`+modelID(a)+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", site)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("cross-site"); code != http.StatusForbidden {
		t.Errorf("cross-site: %d, want 403", code)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != b {
		t.Errorf("another site switched the model to %+v", sel)
	}
	if code := post("same-origin"); code != http.StatusOK {
		t.Errorf("same-origin: %d, want 200", code)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != a {
		t.Errorf("saved %+v, want %+v", sel, a)
	}
}

// Ollama runs without a key, so the page's menu offers its models with none
// stored; behind a proxy it may need one, and after `drsh logout ollama`
// picking it saved a default whose every call was a 401. The server cannot
// be asked: a proxy may list its models to anyone and still want a key for
// an answer, and a stopped Ollama says nothing.
func TestWebModelsRefuseALoggedOutOllamaProxy(t *testing.T) {
	dir, _, b := savedModelsEnv(t)
	server := func(key string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/models") && r.Header.Get("Authorization") != "Bearer "+key {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"model-o"}]}`))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	local, proxied := server(auth.NoKey), server("sk-proxy")
	login := func(stdin string, srv *httptest.Server, args ...string) auth.Selection {
		t.Helper()
		args = append([]string{"login", "--provider", "ollama", "--model", "model-o", "--base-url", srv.URL + "/v1"}, args...)
		if out, err := runLoginCLI(t, stdin, args...); err != nil {
			t.Fatalf("login: %v\n%s", err, out)
		}
		sel, _, _ := auth.LoadSelection(dir)
		return sel
	}
	keyless, proxy := login("", local), login("sk-proxy", proxied, "--key-stdin")
	if err := auth.SaveSelection(dir, b); err != nil {
		t.Fatal(err)
	}
	if out, err := runLoginCLI(t, "", "logout", "ollama"); err != nil {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	saved := func(want auth.Selection) {
		t.Helper()
		if sel, _, _ := auth.LoadSelection(dir); sel != want {
			t.Errorf("saved %+v, want %+v", sel, want)
		}
	}
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	var se *web.StatusError
	if _, err := m.pick(modelID(proxy)); !errors.As(err, &se) || !strings.Contains(err.Error(), "drsh login") {
		t.Errorf("a logged-out proxy: %v, want a refusal naming drsh login", err)
	}
	saved(b)
	local.Close()
	if _, err := m.pick(modelID(keyless)); err != nil {
		t.Errorf("a keyless Ollama that is stopped: %v", err)
	}
	saved(keyless)
	// The environment's key for the proxy is one a run would use.
	t.Setenv("OPENAI_BASE_URL", proxy.BaseURL)
	t.Setenv("OPENAI_API_KEY", "sk-proxy")
	if _, err := m.pick(modelID(proxy)); err != nil {
		t.Errorf("a proxy with its key in the environment: %v", err)
	}
	saved(proxy)
}

// The key for an Ollama's address can be stored under Custom endpoint: a
// proxy's there must unmark the Ollama picked without one, and the "none"
// the guide had people store there must neither keep Ollama from being marked
// nor, left behind, pass for the key of a logged-out proxy.
func TestWebModelsOllamaAfterALogout(t *testing.T) {
	for _, tc := range []struct {
		name string
		// logins are the providers logged in to at the one address, with
		// each one's stdin; "-" gives no --key-stdin.
		logins  [][2]string
		logout  string
		env     string // OPENAI_API_KEY for that address, set before the pick
		refused bool
	}{
		{"a proxy put before it later", [][2]string{{"ollama", "-"}, {"custom", "sk-proxy"}}, "custom", "", true},
		{"moved from the custom endpoint", [][2]string{{"custom", "\n"}, {"ollama", "-"}}, "custom", "", false},
		{"a keyless custom login later", [][2]string{{"ollama", "-"}, {"custom", "\n"}}, "custom", "", false},
		{"a none left under custom", [][2]string{{"custom", "\n"}, {"ollama", "sk-proxy"}}, "ollama", "", true},
		{"that none before the environment's key", [][2]string{{"custom", "\n"}, {"ollama", "sk-proxy"}}, "ollama", "sk-proxy", true},
		{"the environment's key alone", [][2]string{{"ollama", "sk-proxy"}}, "ollama", "sk-proxy", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, b := savedModelsEnv(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":[{"id":"model-o"}]}`))
			}))
			t.Cleanup(srv.Close)
			for _, l := range tc.logins {
				args := []string{"login", "--provider", l[0], "--model", "model-o", "--base-url", srv.URL + "/v1"}
				if l[1] != "-" {
					args = append(args, "--key-stdin")
				}
				if out, err := runLoginCLI(t, l[1], args...); err != nil {
					t.Fatalf("login %s: %v\n%s", l[0], err, out)
				}
			}
			if err := auth.SaveSelection(dir, b); err != nil {
				t.Fatal(err)
			}
			if out, err := runLoginCLI(t, "", "logout", tc.logout); err != nil {
				t.Fatalf("logout: %v\n%s", err, out)
			}
			if tc.env != "" {
				t.Setenv("OPENAI_BASE_URL", srv.URL+"/v1")
				t.Setenv("OPENAI_API_KEY", tc.env)
			}
			ollama := auth.Selection{Provider: catalog.Ollama, Transport: "openai", BaseURL: srv.URL + "/v1", Model: "model-o"}
			m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
			_, err := m.pick(modelID(ollama))
			var se *web.StatusError
			if refused := errors.As(err, &se); refused != tc.refused || err != nil && !refused {
				t.Fatalf("pick: %v, want refused %v", err, tc.refused)
			}
			want := "model-o"
			if tc.refused {
				want = b.Model
			}
			if sel, _, _ := auth.LoadSelection(dir); sel.Model != want {
				t.Errorf("saved %+v, want %s", sel, want)
			}
		})
	}
}

// drsh logout removes a provider's key and keeps its models among the
// recent ones: picking one saved a default no run could use.
func TestWebModelsRefuseALoggedOutProvider(t *testing.T) {
	dir, _, b := savedModelsEnv(t)
	gone := auth.Selection{Provider: "gone", Transport: "openai", BaseURL: "https://gone.example/v1", Model: "model-g"}
	sub := auth.Selection{Provider: catalog.ClaudeSubscription, Transport: "claude", BaseURL: catalog.AnthropicBaseURL, Model: "model-s"}
	for _, s := range []auth.Selection{gone, sub, b} {
		if err := auth.SaveSelection(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	var se *web.StatusError
	if _, err := m.pick(modelID(gone)); !errors.As(err, &se) || !strings.Contains(err.Error(), "drsh login") {
		t.Errorf("a logged-out provider's model: %v, want a refusal naming drsh login", err)
	}
	// A configuration that does not load cannot say whether the environment
	// has a key: still a refusal, not a guess.
	yaml := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(yaml, []byte("a: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pick(modelID(gone)); !errors.As(err, &se) || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("with a configuration that does not load: %v, want a refusal saying so", err)
	}
	if err := os.Remove(yaml); err != nil {
		t.Fatal(err)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != b {
		t.Errorf("the refused picks saved %+v", sel)
	}
	// The subscription takes no key but a sign-in.
	signIn := fakeClaude(t)
	signIn(`{"loggedIn":false}`)
	if _, err := m.pick(modelID(sub)); !errors.As(err, &se) || !strings.Contains(err.Error(), "claude auth login") {
		t.Errorf("signed out of Claude Code: %v, want a refusal saying so", err)
	}
	if sel, _, _ := auth.LoadSelection(dir); sel != b {
		t.Errorf("the refused pick saved %+v", sel)
	}
	signIn(`{"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max"}`)
	if _, err := m.pick(modelID(sub)); err != nil {
		t.Errorf("signed in to the subscription: %v", err)
	}
	// The environment's key, for the endpoint it names.
	t.Setenv("OPENAI_API_KEY", "sk-env")
	t.Setenv("OPENAI_BASE_URL", gone.BaseURL)
	if _, err := m.pick(modelID(gone)); err != nil {
		t.Errorf("a model the environment has a key for: %v", err)
	}
}

// A token command's answer was kept until a config file changed, so serve
// went on sending an expired one. Only what the page shows is kept.
func TestServeLoadsForEachLaunchAndQuestion(t *testing.T) {
	dir := t.TempDir()
	loads := 0
	load := func() (Deps, error) {
		loads++
		return Deps{Assistant: always(stub{}), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl")}}, nil
	}
	talks := newWebTalks(load, dir, io.Discard)
	for want := 1; want <= 2; want++ {
		_, _, _, _ = talks.ask(context.Background(), "none.json", nil, nil, "", "q")
		if loads != want {
			t.Errorf("question %d: %d loads, want one each", want, loads)
		}
	}
	loads = 0
	shown := loadOnChange(func() string { return "same" }, load)
	for range 3 {
		if _, err := webInfo(shown)(); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 1 {
		t.Errorf("3 page refreshes made %d loads, want 1", loads)
	}
}

// With the current provider's vault locked, a model the environment has a
// key for is the way out: checking it must not need the vault.
func TestWebModelsLeaveAProviderWhoseKeyFails(t *testing.T) {
	dir, _, _ := savedModelsEnv(t)
	other := auth.Selection{Provider: "other", Transport: "openai", BaseURL: "https://other.example/v1", Model: "model-o"}
	locked := auth.Selection{Provider: "locked", Transport: "claude", BaseURL: "https://locked.example", Model: "model-l"}
	for _, s := range []auth.Selection{other, locked} {
		if err := auth.SaveSelection(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("locked", auth.Credential{Key: "!exit 1", BaseURL: locked.BaseURL}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "sk-env")
	t.Setenv("OPENAI_BASE_URL", other.BaseURL)
	if _, err := LoadDeps(); err == nil {
		t.Fatal("the locked provider's configuration loaded")
	}
	m := &webModels{load: loadOnChange(config.Fingerprint, LoadDeps)}
	got, err := m.pick(modelID(other))
	if err != nil {
		t.Fatal(err)
	}
	if l := got.(webModelList); l.Models[0].Model != "model-o" || l.Note != "" {
		t.Errorf("after the pick: %+v", l)
	}
}

// The page's Resume sends only the checkpoint's name, so one made before the
// configured concurrency was lowered could not be resumed from it.
func TestWebResumeFitsALoweredConcurrency(t *testing.T) {
	for ceiling, want := range map[int]int{1: 1, 5: 3} {
		dir := t.TempDir()
		cp := stopRunForCheckpoint(t, dir)
		b, err := os.ReadFile(cp)
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]any
		if err := json.Unmarshal(b, &saved); err != nil {
			t.Fatal(err)
		}
		saved["concurrency"] = 3
		if b, err = json.Marshal(saved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cp, b, 0o600); err != nil {
			t.Fatal(err)
		}
		tr, err := replay.Load(cp)
		if err != nil || tr.Concurrency != 3 {
			t.Fatalf("checkpoint = %v, %+v; want concurrency 3", err, tr)
		}
		finished := tr.Searches[0].Query
		cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: ceiling,
			Config: agent.Config{ModelCallTimeout: time.Second}}
		var queries []string
		load := func() (Deps, error) {
			return Deps{Assistant: always(handedPlan{mu: &sync.Mutex{}, queries: &queries}), Config: cfg}, nil
		}
		baseURL, waitDone := startServeWithDone(t, dir, load, webRun(load, dir, io.Discard))
		assertPostStatus(t, baseURL, `{"resume":"`+filepath.Base(cp)+`"}`, http.StatusAccepted)
		out := waitDone()
		doneArtifactJSON(t, out)
		if !strings.Contains(out, fmt.Sprintf(`"concurrency":%d`, want)) {
			t.Errorf("ceiling %d: the run does not go at %d:\n%s", ceiling, want, out)
		}
		if slices.Contains(queries, finished) || len(queries) == 0 {
			t.Errorf("ceiling %d: searched %q; want the unfinished ones, not %q again", ceiling, queries, finished)
		}
	}
}

// A run was announced before it loaded its configuration: a model picked
// while it waited to went into a run the page showed as active.
func TestAPickAfterTheStartIsForTheNextRun(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	model := "a"
	set := func(m string) {
		mu.Lock()
		defer mu.Unlock()
		model = m
	}
	loading, loadNow := make(chan struct{}, 1), make(chan struct{})
	load := func() (Deps, error) {
		loading <- struct{}{}
		<-loadNow
		mu.Lock()
		defer mu.Unlock()
		d := Deps{Assistant: always(stub{}), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl")}}
		d.Config.OpenAIModel = model
		return d, nil
	}
	// The run starts for good only once the pick is made.
	started, runNow := make(chan struct{}), make(chan struct{})
	used := make(chan string, 1)
	run := func(ctx context.Context, r web.Request, w io.Writer) {
		started <- struct{}{}
		<-runNow
		webRun(func() (Deps, error) {
			t.Error("the run loaded the configuration again")
			return Deps{}, errors.New("loaded again")
		}, dir, io.Discard)(ctx, r, w)
		d, _ := ctx.Value(pinnedDeps{}).(func() (Deps, error))()
		used <- d.Config.OpenAIModel
	}
	s, closeRoot, err := web.NewDir(context.Background(), dir, run, web.Hooks{Pin: webPin(load)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRoot() }()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	for _, want := range []string{"a", "b"} {
		code := make(chan int, 1)
		go func() {
			resp, err := http.Post(srv.URL+"/api/run", "application/json", strings.NewReader(`{"question":"q","settings":{"mode":"quick"}}`))
			if err != nil {
				code <- 0
				return
			}
			_ = resp.Body.Close()
			code <- resp.StatusCode
		}()
		<-loading
		loadNow <- struct{}{}
		<-started
		set("b")
		runNow <- struct{}{}
		if got := <-used; got != want {
			t.Errorf("the run used model %q, want %q", got, want)
		}
		if got := <-code; got != http.StatusAccepted {
			t.Errorf("launch = %d", got)
		}
		// The slot is let go a moment after the run returns.
		waitIdle(t, srv.URL)
	}
}

// waitIdle returns once the server has no run active, by what it answers to
// the discard of a checkpoint that is not there.
func waitIdle(t *testing.T, url string) {
	t.Helper()
	for range 500 {
		req, _ := http.NewRequest("DELETE", url+"/api/runs/none.ab12.partial.json", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the run never ended")
}
