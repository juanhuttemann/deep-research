package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
)

var providers = []catalog.Provider{
	{ID: catalog.ClaudeSubscription, Name: "Claude subscription", Transport: catalog.TransportClaude,
		BaseURL: catalog.AnthropicBaseURL, NoKey: true, Models: []catalog.Model{{ID: "claude-opus-5-5"}}},
	{ID: catalog.Ollama, Name: "Ollama", Transport: catalog.TransportOpenAI, BaseURL: catalog.OllamaBaseURL, Local: true},
	{ID: "openrouter", Name: "OpenRouter", Transport: catalog.TransportOpenAI, BaseURL: "https://openrouter.ai/api/v1",
		DefaultModel: "openrouter/free",
		Models: []catalog.Model{{ID: "openrouter/free"}, {ID: "z-ai/glm-5", Name: "GLM 5", ContextWindow: 200000, CostIn: 1, CostOut: 3},
			{ID: "deepseek/deepseek-v4.1-flash", Name: "DeepSeek: DeepSeek V4.1 Flash"}}},
	{ID: "deepseek", Name: "DeepSeek", Transport: catalog.TransportOpenAI, BaseURL: "https://api.deepseek.com/v1",
		Models: []catalog.Model{{ID: "deepseek-v4-flash"}, {ID: "deepseek-v4-pro"}}},
	{ID: catalog.Custom, Name: "Custom endpoint", Transport: catalog.TransportOpenAI, Local: true},
}

// drive feeds msgs to m. The commands of the two asynchronous steps — the
// model listing and the check — are run and their message fed back, as the
// program loop would; others (cursor blinks, quit) are dropped.
func drive(t *testing.T, m Model, msgs ...tea.Msg) Model {
	t.Helper()
	for _, msg := range msgs {
		next, cmd := m.Update(msg)
		m = next.(Model)
		for cmd != nil && (m.step == stepLoadModels || m.step == stepCheck) {
			next, cmd = m.Update(cmd())
			m = next.(Model)
		}
	}
	return m
}

func typed(s string) []tea.Msg {
	var out []tea.Msg
	for _, r := range s {
		out = append(out, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return out
}

var (
	enterKey = tea.KeyPressMsg{Code: tea.KeyEnter}
	downKey  = tea.KeyPressMsg{Code: tea.KeyDown}
)

func steps(parts ...[]tea.Msg) []tea.Msg {
	var out []tea.Msg
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func one(m tea.Msg) []tea.Msg { return []tea.Msg{m} }

// shownRows is the visible rows' titles, in order.
func shownRows(m Model) []string {
	var rows []string
	for _, i := range m.list.shown {
		rows = append(rows, m.list.items[i].title)
	}
	return rows
}

// provider picks the provider whose name holds name, from the first step.
func provider(name string) []tea.Msg { return steps(typed(name), one(enterKey)) }

// TestProviderThenItsModels: the picker opens on the providers alone; the
// one picked opens on its own models, then a row for one its catalog entry
// lacks, and none of another provider's.
func TestProviderThenItsModels(t *testing.T) {
	m := New(Options{Providers: providers})
	want := "Claude subscription,Ollama,OpenRouter,DeepSeek,Custom endpoint"
	if got := strings.Join(shownRows(m), ","); got != want {
		t.Fatalf("first step rows = %s, want %s", got, want)
	}
	m = drive(t, m, typed("deep")...)
	if got := strings.Join(shownRows(m), ","); got != "DeepSeek" {
		t.Fatalf("search deep = %s, want DeepSeek", got)
	}
	m = drive(t, m, enterKey)
	if m.step != stepModel {
		t.Fatalf("step = %d, want the model list", m.step)
	}
	want = "deepseek-v4-flash,deepseek-v4-pro,other model ID…"
	if got := strings.Join(shownRows(m), ","); got != want {
		t.Fatalf("DeepSeek's rows = %s, want %s", got, want)
	}
	view := m.render()
	if !strings.Contains(view, "DeepSeek · choose a model") || !strings.Contains(view, "needs a key") {
		t.Errorf("model step does not name its provider and key:\n%s", view)
	}
}

// TestEscGoesBackAStep: Esc on a provider's models returns to the providers,
// on that provider; Esc there quits.
func TestEscGoesBackAStep(t *testing.T) {
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	m := drive(t, New(Options{Providers: providers}), steps(provider("deepseek"), one(esc))...)
	if m.step != stepProvider || m.quit {
		t.Fatalf("step = %d quit %v, want the providers", m.step, m.quit)
	}
	if it, _ := m.list.selected(); it.id != "deepseek" {
		t.Errorf("cursor on %q, want deepseek", it.id)
	}
	m = drive(t, m, steps(provider("deepseek"), typed("pro"), one(enterKey), one(esc))...)
	if m.step != stepModel {
		t.Errorf("esc on the key: step %d, want the models", m.step)
	}
	if m = drive(t, m, esc); m.step != stepProvider {
		t.Fatalf("esc on the models: step %d, want the providers", m.step)
	}
	if m = drive(t, m, esc); !m.quit {
		t.Error("esc on the providers did not quit")
	}
	if _, ok := m.Result(); ok {
		t.Error("esc produced a result")
	}
}

// TestModelThenMaskedKey: the model is picked from the list, then the key
// is asked for, shown only as asterisks.
func TestModelThenMaskedKey(t *testing.T) {
	var checkedKey string
	m := New(Options{Providers: providers, Check: func(_ context.Context, _ auth.Selection, key string) (string, error) {
		checkedKey = key
		return "the key was not verified", nil
	}})
	m = drive(t, m, steps(provider("deepseek"), typed("pro"), one(enterKey), typed("sk-ds-secret"))...)
	if m.step != stepKey {
		t.Fatalf("step = %d, want the key step", m.step)
	}
	view := m.render()
	if strings.Contains(view, "sk-ds-secret") || !strings.Contains(view, strings.Repeat("*", len("sk-ds-secret"))) {
		t.Fatalf("key not masked:\n%s", view)
	}
	if !strings.Contains(view, "DeepSeek API key, for deepseek-v4-pro") {
		t.Errorf("key step does not say what it is for:\n%s", view)
	}
	m = drive(t, m, enterKey)
	res, ok := m.Result()
	want := auth.Selection{Provider: "deepseek", Transport: "openai", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-v4-pro"}
	if !ok || res.Selection != want || res.Key != "sk-ds-secret" || res.Note != "the key was not verified" || checkedKey != "sk-ds-secret" {
		t.Errorf("result = %+v key %q note %q, ok %v, checked %q", res.Selection, res.Key, res.Note, ok, checkedKey)
	}
}

// TestOtherModelID: a model the catalog does not list yet is typed in.
func TestOtherModelID(t *testing.T) {
	m := New(Options{Providers: providers, StoredEndpoint: storedAt("deepseek", "https://api.deepseek.com/v1")})
	m = drive(t, m, steps(provider("deepseek"), one(downKey), one(downKey), one(enterKey))...)
	if m.step != stepModelID {
		t.Fatalf("step = %d, want the model ID input", m.step)
	}
	m = drive(t, m, steps(typed("deepseek-v4.1-flash"), one(enterKey))...)
	if res, ok := m.Result(); !ok || res.Selection.Provider != "deepseek" || res.Selection.Model != "deepseek-v4.1-flash" || res.Key != "" {
		t.Errorf("result = %+v, %v", res, ok)
	}
}

func TestStoredOrEnvKeyIsNotAskedFor(t *testing.T) {
	or := "https://openrouter.ai/api/v1"
	for name, opts := range map[string]Options{
		"stored": {Providers: providers, StoredEndpoint: storedAt("openrouter", or)},
		"env":    {Providers: providers, EnvEndpoint: func(tr string) (string, bool) { return or, tr == "openai" }},
	} {
		m := drive(t, New(opts), steps(provider("openrouter"), typed("glm"), one(enterKey))...)
		if res, ok := m.Result(); !ok || res.Key != "" || res.Selection.Model != "z-ai/glm-5" {
			t.Errorf("%s: result = %+v, %v (step %d)", name, res, ok, m.step)
		}
		if !strings.Contains(strings.Join(rowMarks(New(opts)), ","), "✓") {
			t.Errorf("%s: no key mark", name)
		}
	}
	// An environment key for OpenRouter is no key for DeepSeek.
	m := New(Options{Providers: providers, EnvEndpoint: func(string) (string, bool) { return or, true }})
	m = drive(t, m, steps(provider("deepseek"), typed("pro"), one(enterKey))...)
	if m.step != stepKey {
		t.Errorf("DeepSeek with only an OpenRouter env key: step %d, want the key prompt", m.step)
	}
}

func rowMarks(m Model) []string {
	var marks []string
	for _, it := range m.list.items {
		marks = append(marks, it.mark)
	}
	return marks
}

// storedAt is a StoredEndpoint with one key, for id at base.
func storedAt(id, base string) func(string) (string, bool) {
	return func(p string) (string, bool) { return base, p == id }
}

func TestCustomEndpointListsItsModels(t *testing.T) {
	m := New(Options{Providers: providers, ListModels: func(_ context.Context, sel auth.Selection, key string) ([]string, error) {
		if sel.BaseURL != "http://gpu:8000/v1" || key != NoKey {
			return nil, errors.New("wrong endpoint or key")
		}
		return []string{"qwen3.8-27b"}, nil
	}})
	m = drive(t, m, steps(typed("custom"), one(enterKey), typed("http://gpu:8000/v1/"), one(enterKey), one(enterKey), one(enterKey))...)
	res, ok := m.Result()
	if !ok || res.Selection.BaseURL != "http://gpu:8000/v1" || res.Selection.Model != "qwen3.8-27b" || res.Key != NoKey {
		t.Errorf("result = %+v %q, %v (err %v)", res.Selection, res.Key, ok, m.checkErr)
	}
}

// TestMovedCustomEndpointAsksForAKey: the stored custom key is bound to the
// URL it was entered for; a new URL needs its own key, or the selection
// would point at an endpoint with none.
func TestMovedCustomEndpointAsksForAKey(t *testing.T) {
	opts := Options{Providers: providers, StoredEndpoint: storedAt(catalog.Custom, "http://old:8000/v1")}
	m := drive(t, New(opts), steps(typed("custom"), one(enterKey))...)
	if m.input.Value() != "http://old:8000/v1" {
		t.Errorf("base URL not prefilled with the stored one: %q", m.input.Value())
	}
	m.input.SetValue("")
	m = drive(t, m, steps(typed("http://new:9000/v1"), one(enterKey))...)
	if m.step != stepKey {
		t.Fatalf("step = %d, want a key prompt for the new endpoint", m.step)
	}
	m = drive(t, New(opts), steps(typed("custom"), one(enterKey), one(enterKey))...)
	if m.step == stepKey || m.baseURL != "http://old:8000/v1" {
		t.Errorf("stored endpoint asked for a key again (step %d, %s)", m.step, m.baseURL)
	}
}

// ollamaLister is a ListModels that serves one model and records the
// endpoint and key it was asked with.
func ollamaLister(asked *[]string) func(context.Context, auth.Selection, string) ([]string, error) {
	return func(_ context.Context, sel auth.Selection, key string) ([]string, error) {
		*asked = append(*asked, sel.Provider+" "+sel.BaseURL+" "+key)
		return []string{"qwen3.5:4b"}, nil
	}
}

// TestOllamaListsItsModelsAtOnce: picking Ollama asks for neither a URL nor
// a key, and its row says so without taking the default highlight.
func TestOllamaListsItsModelsAtOnce(t *testing.T) {
	var asked []string
	m := New(Options{Providers: providers, ListModels: ollamaLister(&asked)})
	if it, _ := m.list.selected(); it.id != catalog.ClaudeSubscription {
		t.Errorf("highlighted row = %q, want the first one unchanged", it.id)
	}
	view := ansi.Strip(m.render())
	if !strings.Contains(view, "local server at localhost:11434") || !strings.Contains(view, "✓ no key needed") {
		t.Errorf("Ollama's row does not say what it is:\n%s", view)
	}
	m = drive(t, m, provider("ollama")...)
	if m.step != stepModel || strings.Join(shownRows(m), ",") != "qwen3.5:4b" {
		t.Fatalf("step %d, rows %v; want Ollama's models", m.step, shownRows(m))
	}
	if want := "ollama http://localhost:11434/v1 "; len(asked) != 1 || asked[0] != want {
		t.Errorf("listed with %q, want %q once", asked, want)
	}
	if v := ansi.Strip(m.render()); !strings.Contains(v, "Ollama · choose a model") {
		t.Errorf("model step does not name Ollama:\n%s", v)
	}
	m = drive(t, m, enterKey)
	want := auth.Selection{Provider: "ollama", Transport: "openai", BaseURL: "http://localhost:11434/v1", Model: "qwen3.5:4b"}
	if res, ok := m.Result(); !ok || res.Selection != want || res.Key != "" {
		t.Errorf("result = %+v, %v", res, ok)
	}
}

// TestOllamaNewKey: login --new-key asks for the key before the models,
// which may need it; Enter there means none.
func TestOllamaNewKey(t *testing.T) {
	for typedKey, want := range map[string]string{"sk-proxy": "sk-proxy", "": NoKey} {
		var asked []string
		m := New(Options{Providers: providers, NewKey: true, ListModels: ollamaLister(&asked),
			StoredEndpoint: storedAt(catalog.Ollama, catalog.OllamaBaseURL)})
		m = drive(t, m, provider("ollama")...)
		if m.step != stepKey || !strings.Contains(m.render(), "Enter for none") {
			t.Fatalf("step = %d, want the optional key prompt:\n%s", m.step, m.render())
		}
		m = drive(t, m, steps(typed(typedKey), one(enterKey), one(enterKey))...)
		if res, ok := m.Result(); !ok || res.Key != want || !strings.HasSuffix(asked[0], " "+want) {
			t.Errorf("typed %q: key %q, ok %v, listed with %q", typedKey, res.Key, ok, asked)
		}
	}
}

// TestOllamaNotRunning: the connection error is shown and a model ID can
// still be typed; the check then reports the failure, and "pick another
// model" lists again.
func TestOllamaNotRunning(t *testing.T) {
	lists := 0
	refused := errors.New("connection refused")
	m := New(Options{Providers: providers,
		ListModels: func(context.Context, auth.Selection, string) ([]string, error) { lists++; return nil, refused },
		Check:      func(context.Context, auth.Selection, string) (string, error) { return "", refused }})
	m = drive(t, m, provider("ollama")...)
	if m.step != stepModel || !strings.Contains(m.render(), "connection refused") {
		t.Fatalf("step = %d, want the model step with the error:\n%s", m.step, m.render())
	}
	m = drive(t, m, steps(typed("qwen3.5:4b"), one(enterKey))...)
	if m.step != stepCheckFailed || m.model != "qwen3.5:4b" {
		t.Fatalf("step = %d, model %q; want the failed check", m.step, m.model)
	}
	if m = drive(t, m, typed("m")...); m.step != stepModel || lists != 2 {
		t.Errorf("pick another model: step %d after %d listings, want a second listing", m.step, lists)
	}
}

// TestMissingModelCannotBeSavedAnyway: a typed ID the server does not have
// was saved with "s", in place of a model that worked. Other failures keep it.
func TestMissingModelCannotBeSavedAnyway(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		saves bool
	}{
		"missing model": {fmt.Errorf("qwen-typo: %w", ErrModelMissing), false},
		"server down":   {errors.New("connection refused"), true},
	} {
		m := New(Options{Providers: providers,
			ListModels: func(context.Context, auth.Selection, string) ([]string, error) { return []string{"qwen"}, nil },
			Check:      func(context.Context, auth.Selection, string) (string, error) { return "", tc.err }})
		m = drive(t, m, steps(typed("custom"), one(enterKey), typed("http://gpu:8000/v1"), one(enterKey), one(enterKey),
			typed("qwen-typo"), one(enterKey))...)
		if m.step != stepCheckFailed || m.model != "qwen-typo" {
			t.Fatalf("%s: step = %d, model %q; want the failed check", name, m.step, m.model)
		}
		if offered := strings.Contains(m.render(), "save anyway"); offered != tc.saves {
			t.Errorf("%s: save anyway offered = %v:\n%s", name, offered, m.render())
		}
		m = drive(t, m, typed("s")...)
		if _, ok := m.Result(); ok != tc.saves {
			t.Errorf("%s: s saves = %v, want %v", name, ok, tc.saves)
		}
		if !tc.saves {
			if m = drive(t, m, typed("m")...); m.step != stepModel {
				t.Errorf("%s: m leads to step %d, want the models", name, m.step)
			}
		}
	}
}

func TestFailedCheckOffersRetry(t *testing.T) {
	fail := true
	m := New(Options{Providers: providers, Check: func(context.Context, auth.Selection, string) (string, error) {
		if fail {
			return "", errors.New("401 Unauthorized")
		}
		return "", nil
	}})
	m = drive(t, m, steps(provider("openrouter"), typed("glm"), one(enterKey), typed("bad"), one(enterKey))...)
	if m.step != stepCheckFailed || !strings.Contains(m.render(), "401") {
		t.Fatalf("step = %d:\n%s", m.step, m.render())
	}
	fail = false
	m = drive(t, m, steps(typed("k"), typed("good"), one(enterKey))...)
	if res, ok := m.Result(); !ok || res.Key != "good" {
		t.Errorf("result = %+v, %v", res, ok)
	}
}

func TestCurrentSelectionIsPreselected(t *testing.T) {
	m := New(Options{Providers: providers, Current: auth.Selection{Provider: "openrouter", Model: "z-ai/glm-5"}})
	if it, _ := m.list.selected(); it.id != "openrouter" {
		t.Errorf("provider cursor on %q", it.id)
	}
	if !strings.Contains(m.render(), "now: openrouter · z-ai/glm-5") {
		t.Errorf("current model not shown:\n%s", m.render())
	}
	m = drive(t, m, enterKey)
	if it, _ := m.list.selected(); it.id != "z-ai/glm-5" {
		t.Errorf("model cursor on %q", it.id)
	}
}

func TestEscQuits(t *testing.T) {
	m := drive(t, New(Options{Providers: providers}), tea.KeyPressMsg{Code: tea.KeyEscape})
	if _, ok := m.Result(); ok {
		t.Error("esc produced a result")
	}
}

func TestListFilterAndScroll(t *testing.T) {
	var items []item
	for i := range 30 {
		items = append(items, item{id: string(rune('a'+i%26)) + "x", title: "model"})
	}
	l := newList(items, "", false)
	for range 40 {
		l, _ = l.update(downKey)
	}
	if l.cursor != 29 {
		t.Errorf("cursor = %d, want clamped at 29", l.cursor)
	}
	ms := newList([]item{{id: "glm-4.5", title: "GLM 4.5"}, {id: "glm-5", title: "GLM 5"}}, "", false)
	for _, m := range typed("glm 5") {
		ms, _ = ms.update(m)
	}
	if it, _ := ms.selected(); it.id != "glm-5" {
		t.Errorf("first match = %s, want the whole phrase's", it.id)
	}
	if tokens(1048576) != "1M" || tokens(200000) != "200k" || tokens(1_500_000) != "1.5M" || price(0.0438) != "0.0438" || price(0.44785) != "0.448" {
		t.Errorf("formatting: %s %s %s %s %s", tokens(1048576), tokens(200000), tokens(1_500_000), price(0.0438), price(0.44785))
	}
	if !matches("Claude Opus 5.5", "opus 5") || matches("Claude Sonnet", "opus") {
		t.Error("term matching wrong")
	}
}

// TestKeyDoesNotFollowToAnotherProvider: after a failed check, picking a
// model of another provider asks for that provider's key; the one typed for
// the first must not be checked against, or saved for, the second.
func TestKeyDoesNotFollowToAnotherProvider(t *testing.T) {
	var checked []string
	m := New(Options{Providers: providers, Check: func(_ context.Context, sel auth.Selection, key string) (string, error) {
		checked = append(checked, sel.Provider+"="+key)
		return "", errors.New("401 Unauthorized")
	}})
	m = drive(t, m, steps(provider("openrouter"), typed("glm"), one(enterKey), typed("sk-or"), one(enterKey), typed("m"),
		one(tea.KeyPressMsg{Code: tea.KeyEscape}), provider("deepseek"), typed("pro"), one(enterKey))...)
	if m.step != stepKey {
		t.Fatalf("step = %d after switching to DeepSeek, want its key prompt (checked %v)", m.step, checked)
	}
	if len(checked) != 1 {
		t.Errorf("checks = %v, want only OpenRouter's", checked)
	}
}

// TestCustomKeyDoesNotFollowToAnotherURL: a key typed for one custom URL,
// then Esc back to the providers and Custom again with another URL that has
// a stored key, must not be sent to the second.
func TestCustomKeyDoesNotFollowToAnotherURL(t *testing.T) {
	var listedWith []string
	opts := Options{Providers: providers, StoredEndpoint: storedAt(catalog.Custom, "http://b:8000/v1"),
		ListModels: func(_ context.Context, sel auth.Selection, key string) ([]string, error) {
			listedWith = append(listedWith, sel.BaseURL+"="+key)
			return []string{"m"}, nil
		}}
	m := New(opts)
	m = drive(t, m, steps(provider("custom"))...)
	m.input.SetValue("")
	m = drive(t, m, steps(typed("http://a:8000/v1"), one(enterKey), typed("sk-a"), one(enterKey),
		one(tea.KeyPressMsg{Code: tea.KeyEscape}), provider("custom"))...)
	m.input.SetValue("")
	m = drive(t, m, steps(typed("http://b:8000/v1"), one(enterKey))...)
	for _, l := range listedWith {
		if strings.HasPrefix(l, "http://b") && strings.HasSuffix(l, "=sk-a") {
			t.Errorf("endpoint b listed with a's key: %v", listedWith)
		}
	}
	if m.key == "sk-a" {
		t.Errorf("a's key kept for b")
	}
}

// Made-up IDs and URLs longer than an 80-column row: the live catalog and a
// custom endpoint can name anything.
var (
	longModel = "an-org/" + strings.Repeat("very-long-model-name-", 4) + "instruct"
	longURL   = "https://inference.example.com/" + strings.Repeat("segment/", 8) + "v1"
)

// squeezed is s without styling or whitespace: a wrapped or broken line
// still holds all of its text.
func squeezed(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), "") }

// fits fails when a line of view is wider than width, or when a text
// meant to be shown is not in it whole.
func fits(t *testing.T, name, view string, width int, want ...string) {
	t.Helper()
	for line := range strings.SplitSeq(view, "\n") {
		if w := lipgloss.Width(line); w > width {
			t.Errorf("%s: line is %d columns wide, want at most %d: %q", name, w, width, ansi.Strip(line))
		}
	}
	for _, w := range want {
		if !strings.Contains(squeezed(view), squeezed(w)) {
			t.Errorf("%s: %q is not shown whole:\n%s", name, w, ansi.Strip(view))
		}
	}
}

// listFits checks every row of m's list, not only the ones on screen, as
// the highlighted row and as another.
func listFits(t *testing.T, name string, m Model, width int) {
	t.Helper()
	for _, it := range m.list.items {
		for _, current := range []bool{false, true} {
			fits(t, name+" row "+it.title, m.list.row(m.st, it, current, width), width, it.title, it.detail, it.mark)
		}
	}
}

// TestModelScreensFit80Columns: an 80-column terminal cut the Claude
// subscription's "billed to your plan", the price of long model IDs, and
// any heading holding a long URL or model ID. Every line of the providers,
// each embedded provider's models, the key step and the custom-endpoint
// steps must fit, with nothing it shows lost.
func TestModelScreensFit80Columns(t *testing.T) {
	const width = 80
	size := tea.WindowSizeMsg{Width: width, Height: 24}
	embedded := catalog.Embedded()
	opts := Options{Providers: embedded, Keep: longModel,
		Current: auth.Selection{Provider: "huggingface", Model: longModel}}

	m := drive(t, New(opts), size)
	fits(t, "providers", m.render(), width, "now: huggingface · "+longModel, "keep "+longModel, markNoKey)
	listFits(t, "providers", m, width)

	longest := map[string]string{}
	for _, p := range embedded {
		if p.Local {
			continue
		}
		m := drive(t, New(Options{Providers: embedded}), size)
		m.provider = p
		m = m.modelStep()
		fits(t, p.Name+" models", m.render(), width, p.Name+" · choose a model")
		listFits(t, p.Name+" models", m, width)
		for _, md := range p.Models {
			if len(md.ID) > len(longest[p.ID]) {
				longest[p.ID] = md.ID
			}
		}
	}

	hf := longest["huggingface"]
	m = drive(t, New(Options{Providers: embedded}), steps(one(size), provider("hugging face"), typed(hf), one(enterKey))...)
	if m.step != stepKey {
		t.Fatalf("step = %d, want the key step", m.step)
	}
	fits(t, "key", m.render(), width, "Hugging Face API key, for "+hf)

	fail := errors.New("401 Unauthorized: the key was rejected by " + longURL + " for model " + longModel)
	custom := Options{Providers: embedded,
		ListModels: func(context.Context, auth.Selection, string) ([]string, error) {
			return []string{longModel, "small"}, nil
		},
		Check: func(context.Context, auth.Selection, string) (string, error) { return "", fail }}
	m = drive(t, New(custom), steps(one(size), typed("custom endpoint"), one(enterKey))...)
	fits(t, "base URL", m.render(), width, "custom endpoint")
	m = drive(t, m, steps(typed(longURL), one(enterKey))...)
	fits(t, "custom key", m.render(), width, "Custom endpoint API key")
	loading := m
	loading.step = stepLoadModels
	fits(t, "listing models", loading.render(), width, "listing models at "+longURL+"…")
	m = drive(t, m, enterKey)
	if m.step != stepModel {
		t.Fatalf("step = %d, want the endpoint's models", m.step)
	}
	fits(t, "custom models", m.render(), width, longURL+" · choose a model", longModel)
	listFits(t, "custom models", m, width)
	checking := m
	checking.step, checking.model = stepCheck, longModel
	fits(t, "checking", checking.render(), width, "checking Custom endpoint · "+longModel+" with a free check…")
	m = drive(t, m, enterKey)
	if m.step != stepCheckFailed {
		t.Fatalf("step = %d, want the failed check", m.step)
	}
	fits(t, "check failed", m.render(), width, "check failed: "+fail.Error())
}
