package cli

import (
	"bytes"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
)

// answerBackups has the backups step answered with entries, and returns what
// it was opened with.
func answerBackups(t *testing.T, entries ...string) *setup.BackupOptions {
	t.Helper()
	var opened setup.BackupOptions
	old := runBackups
	runBackups = func(_ context.Context, opts setup.BackupOptions) ([]string, bool, error) {
		opened = opts
		return entries, true, nil
	}
	t.Cleanup(func() { runBackups = old })
	return &opened
}

func pickedModel(provider, base, model string) setup.Result {
	return setup.Result{Selection: auth.Selection{Provider: provider, Transport: "openai", BaseURL: base, Model: model}}
}

var pickedOpenRouter = pickedModel("openrouter", "https://openrouter.ai/api/v1", "some/model")

// draftBackups is the draft after the model res and the backups step.
func draftBackups(t *testing.T, res setup.Result) (loginState, setupDraft) {
	t.Helper()
	st, err := loadSetupState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := setupDraft{asked: sections{model: true}, model: res}
	b, ok, err := collectBackups(context.Background(), d)
	if err != nil || !ok {
		t.Fatalf("collectBackups: %v, %v", ok, err)
	}
	d.backups = b
	return st, d
}

func rowEntries(opts *setup.BackupOptions) (entries []string) {
	for _, r := range opts.Rows {
		entries = append(entries, r.Entry)
	}
	return entries
}

func TestSetupModelSavesThePickedBackups(t *testing.T) {
	dir := fallbackEnv(t)
	ran := filepath.Join(t.TempDir(), "ran")
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(catalog.NvidiaID, auth.Credential{Key: "!echo x >> '" + ran + "'; echo k", BaseURL: catalog.NvidiaBaseURL}); err != nil {
		t.Fatal(err)
	}
	writeSetupFile(t, dir, "config.yaml", "# mine\nconcurrency: 2 # slow box\nmodel_fallback: # backups\n  - google-ai-studio:gemini-x\nscraper: none\n")
	before := configFiles(t, dir)
	opened := answerBackups(t, "nvidia", "google-ai-studio:gemini-x")
	st, d := draftBackups(t, pickedOpenRouter)
	if want := []string{"google-ai-studio:gemini-x", "nvidia"}; !slices.Equal(rowEntries(opened), want) || !slices.Equal(opened.Chosen, want[:1]) {
		t.Errorf("opened on %q with %q picked, want %q with the first", rowEntries(opened), opened.Chosen, want)
	}
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "NVIDIA NIM · z-ai/glm-5.3-flash, then Google AI Studio · gemini-x") || !strings.Contains(got, "→ config.yaml") {
		t.Errorf("review:\n%s", got)
	}
	if after := configFiles(t, dir); after["config.yaml"] != before["config.yaml"] {
		t.Error("config.yaml changed before the review was confirmed")
	}
	_ = os.Remove(ran) // reading the setup at the start resolves the keys in use
	var out bytes.Buffer
	if err := saveSetup(&out, st, d); err != nil {
		t.Fatal(err)
	}
	after := configFiles(t, dir)
	if want := "# mine\nconcurrency: 2 # slow box\nmodel_fallback: \"nvidia,google-ai-studio:gemini-x\" # backups\nscraper: none\n"; after["config.yaml"] != want {
		t.Errorf("config.yaml = %q, want %q", after["config.yaml"], want)
	}
	if after["auth.json"] != before["auth.json"] {
		t.Error("auth.json changed")
	}
	if !strings.Contains(after["model.json"], "some/model") {
		t.Errorf("model.json = %s", after["model.json"])
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the backup's key command ran")
	}
	if strings.Contains(out.String(), "does not load") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestSetupModelTurnsBackupsOff(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia\n")
	answerBackups(t)
	st, d := draftBackups(t, pickedOpenRouter)
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "none  → config.yaml") {
		t.Errorf("review:\n%s", got)
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"off\"\n" {
		t.Errorf("config.yaml = %q", got)
	}
}

func TestUnchangedBackupsAreNotWritten(t *testing.T) {
	dir := fallbackEnv(t)
	for _, c := range []struct {
		setting string
		answer  []string
	}{{"", nil}, {"model_fallback: off\n", nil}, {"model_fallback:\n  - nvidia\n", []string{"nvidia"}}} {
		yaml := "concurrency: 2\n" + c.setting
		writeSetupFile(t, dir, "config.yaml", yaml)
		answerBackups(t, c.answer...)
		st, d := draftBackups(t, pickedOpenRouter)
		if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "(unchanged)") {
			t.Errorf("%q: review:\n%s", c.setting, got)
		}
		if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
			t.Fatal(err)
		}
		if got := readConfig(t, dir); got != yaml {
			t.Errorf("config.yaml = %q, want %q", got, yaml)
		}
	}
}

// TestBackupsLeaveOutTheNewModel: the model picked a moment ago is not saved
// yet, and must not be offered as its own backup.
func TestBackupsLeaveOutTheNewModel(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia,google-ai-studio\n")
	opened := answerBackups(t, "google-ai-studio")
	_, d := draftBackups(t, pickedModel(catalog.NvidiaID, catalog.NvidiaBaseURL, "z-ai/glm-5.3-flash"))
	if got := rowEntries(opened); !slices.Equal(got, []string{"google-ai-studio"}) {
		t.Errorf("rows = %q", got)
	}
	if d.backups.changed {
		t.Error("the same backups count as a change")
	}
}

// TestBackupOnTheKeyJustTyped: that key is not in auth.json until the review
// is confirmed.
func TestBackupOnTheKeyJustTyped(t *testing.T) {
	dir := fallbackEnv(t)
	answerBackups(t, "openrouter")
	res := pickedOpenRouter
	res.Key = "sk-new"
	st, d := draftBackups(t, res)
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); !strings.Contains(got, "model_fallback: \"openrouter\"") {
		t.Errorf("config.yaml = %q", got)
	}
}

func TestEditKeepsThePickedBackups(t *testing.T) {
	fallbackEnv(t)
	answerBackups(t, "ollama:m", "nvidia")
	_, d := draftBackups(t, pickedOpenRouter)
	opened := answerBackups(t)
	if _, _, err := collectBackups(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opened.Chosen, []string{"ollama:m", "nvidia"}) || !slices.Contains(rowEntries(opened), "ollama:m") {
		t.Errorf("reopened with %q of %q", opened.Chosen, rowEntries(opened))
	}
}

func TestReviewWarnsOfABackupsOverride(t *testing.T) {
	fallbackEnv(t)
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "google-ai-studio")
	answerBackups(t, "nvidia")
	st, d := draftBackups(t, pickedOpenRouter)
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "DEEP_RESEARCH_MODEL_FALLBACK=google-ai-studio, set in the environment") {
		t.Errorf("review:\n%s", got)
	}
}

func TestBrokenBackupsAreReplaced(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia,nosuch\n")
	opened := answerBackups(t, "nvidia")
	st, d := draftBackups(t, pickedOpenRouter)
	if opened.Note == "" {
		t.Error("the step does not say that an entry was left out")
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"nvidia\"\n" {
		t.Errorf("config.yaml = %q", got)
	}
}

func TestClaudeSkipsTheBackups(t *testing.T) {
	dir := fallbackEnv(t)
	claude := setup.Result{Selection: auth.Selection{Provider: catalog.ClaudeSubscription, Transport: catalog.TransportClaude,
		BaseURL: catalog.AnthropicBaseURL, Model: "claude-x"}}
	old := runBackups
	runBackups = func(context.Context, setup.BackupOptions) ([]string, bool, error) {
		t.Error("the backups step was shown")
		return nil, false, nil
	}
	t.Cleanup(func() { runBackups = old })

	st, d := draftBackups(t, claude)
	if got := ansi.Strip(review(st, d, 0)); strings.Contains(got, "fallback") {
		t.Errorf("review without backups:\n%s", got)
	}
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia\n")
	st, d = draftBackups(t, claude)
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "drsh setup model --fallback off") {
		t.Errorf("review:\n%s", got)
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: nvidia\n" {
		t.Errorf("config.yaml = %q", got)
	}
	// Where the variable alone sets it, --fallback off would not help.
	writeSetupFile(t, dir, "config.yaml", "")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "nvidia")
	st, d = draftBackups(t, claude)
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "DEEP_RESEARCH_MODEL_FALLBACK is set") || strings.Contains(got, "--fallback off") {
		t.Errorf("review under the variable:\n%s", got)
	}
}

func TestFullSetupAsksNoBackups(t *testing.T) {
	fallbackEnv(t)
	d := setupDraft{asked: sections{model: true, search: true, scraper: true}, model: pickedOpenRouter}
	runs := answerBackups(t, "nvidia")
	b, ok, err := collectBackups(context.Background(), d)
	if err != nil || !ok || b.asked || runs.Rows != nil {
		t.Errorf("backups = %+v, %v, %v", b, ok, err)
	}
}

// TestOverrideBehindAnotherModel: OPENAI_MODEL puts another model first, so
// the variable's backup equal to the model just picked is still tried.
func TestOverrideBehindAnotherModel(t *testing.T) {
	fallbackEnv(t)
	t.Setenv("OPENAI_MODEL", "some/model")
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "openrouter")
	answerBackups(t)
	free := pickedModel("openrouter", "https://openrouter.ai/api/v1", "openrouter/free")
	st, d := draftBackups(t, free)
	if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "DEEP_RESEARCH_MODEL_FALLBACK=openrouter") {
		t.Errorf("review:\n%s", got)
	}
	// With that model first, the variable adds nothing to no fallback.
	t.Setenv("OPENAI_MODEL", "")
	st, d = draftBackups(t, free)
	if got := ansi.Strip(review(st, d, 0)); strings.Contains(got, "DEEP_RESEARCH_MODEL_FALLBACK") {
		t.Errorf("review without OPENAI_MODEL:\n%s", got)
	}
}

// TestLoggedOutBackupIsNotKept: Enter kept a backup whose key was gone, shown
// as unchanged, and the next run did not load.
func TestLoggedOutBackupIsNotKept(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia,google-ai-studio,ollama:m\n")
	if out, err := runLoginCLI(t, "", "logout", "nvidia"); err != nil {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	opened := answerBackups(t, "google-ai-studio", "ollama:m") // Enter
	st, d := draftBackups(t, pickedOpenRouter)
	if !slices.Equal(opened.Chosen, []string{"google-ai-studio", "ollama:m"}) {
		t.Errorf("picked = %q", opened.Chosen)
	}
	flagged := slices.ContainsFunc(opened.Rows, func(r setup.Backup) bool {
		return r.Entry == "nvidia" && strings.Contains(r.Model, "no key stored") && r.Mark == ""
	})
	if !flagged || !strings.Contains(opened.Note, "NVIDIA NIM") {
		t.Errorf("the backup without a key is not flagged: %+v, note %q", opened.Rows, opened.Note)
	}
	if err := opened.Check([]string{"nvidia"}); err == nil {
		t.Error("the backup without a key can be picked")
	}
	if got := ansi.Strip(review(st, d, 0)); strings.Contains(got, "(unchanged)") {
		t.Errorf("review:\n%s", got)
	}
	var out bytes.Buffer
	if err := saveSetup(&out, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"google-ai-studio,ollama:m\"\n" || strings.Contains(out.String(), "does not load") {
		t.Errorf("config.yaml = %q, output:\n%s", got, out.String())
	}
}

// TestNoFallbackClearsABackupTheEnvironmentKeepsLive: OPENAI_MODEL puts one
// model first and setup picks the other. A saved backup equal to either is
// tried by some run, so clearing it must reach config.yaml.
func TestNoFallbackClearsABackupTheEnvironmentKeepsLive(t *testing.T) {
	const base = "https://openrouter.ai/api/v1"
	for _, c := range []struct {
		saved, picked, env string
		keep               bool // the model runs use now, with picked in model.json
	}{
		{"openrouter", "openrouter/free", "some/model", false},
		{"openrouter:some/model", "openrouter/free", "some/model", false},
		{"openrouter", "openrouter/free", "some/model", true},
		{"openrouter:some/model", "openrouter/free", "some/model", true},
	} {
		dir := fallbackEnv(t)
		t.Setenv("OPENAI_MODEL", c.env)
		t.Setenv("OPENAI_API_KEY", "sk-env")
		yaml := "model_fallback: " + c.saved + ",nvidia\n"
		writeSetupFile(t, dir, "config.yaml", yaml)
		res := pickedModel("openrouter", base, c.picked)
		if c.keep {
			writeSetupFile(t, dir, "model.json", `{"provider":"openrouter","transport":"openai","base_url":"`+base+`","model":"`+c.picked+`"}`)
			res = setup.Result{Keep: true}
		}

		opened := answerBackups(t, c.saved, "nvidia")
		if _, d := draftBackups(t, res); d.backups.changed || !slices.Equal(opened.Chosen, []string{c.saved, "nvidia"}) {
			t.Errorf("%s: opened on %q, changed %v by Enter", c.saved, opened.Chosen, d.backups.changed)
		}
		if err := opened.Check(opened.Chosen); err != nil {
			t.Errorf("%s: Enter is refused: %v", c.saved, err)
		}
		for want, answer := range map[string][]string{"off": nil, c.saved: {c.saved}} {
			writeSetupFile(t, dir, "config.yaml", yaml)
			answerBackups(t, answer...)
			st, d := draftBackups(t, res)
			if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
				t.Fatalf("%s: %q: %v", c.saved, answer, err)
			}
			if got := readConfig(t, dir); got != "model_fallback: \""+want+"\"\n" {
				t.Errorf("%s: %q saved %q", c.saved, answer, got)
			}
		}
		// Alone, it is cleared too.
		writeSetupFile(t, dir, "config.yaml", "model_fallback: "+c.saved+"\n")
		answerBackups(t)
		st, d := draftBackups(t, res)
		if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "none  → config.yaml") {
			t.Errorf("%s: review:\n%s", c.saved, got)
		}
	}
}

// TestPickedModelIsNoNewBackup: with OPENAI_MODEL first, the model picked in
// setup was taken as an Ollama backup of itself. One in config.yaml stays.
func TestPickedModelIsNoNewBackup(t *testing.T) {
	dir := fallbackEnv(t)
	t.Setenv("OPENAI_MODEL", "qwen3:8b")
	t.Setenv("OPENAI_BASE_URL", catalog.OllamaBaseURL)
	res := pickedModel(catalog.Ollama, catalog.OllamaBaseURL, "llama3.2:3b")

	// Backups picked behind another model, then e and this model.
	d := setupDraft{asked: sections{model: true}, model: res, backups: backupsDraft{asked: true, entries: []string{"ollama:llama3.2:3b", "nvidia"}}}
	opened := answerBackups(t, "nvidia")
	if _, _, err := collectBackups(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opened.Chosen, []string{"nvidia"}) || slices.Contains(rowEntries(opened), "ollama:llama3.2:3b") {
		t.Errorf("reopened with %q of %q", opened.Chosen, rowEntries(opened))
	}
	for _, entries := range [][]string{{"ollama:llama3.2:3b"}, {"ollama:LLAMA3.2:3b"}, {"nvidia", "ollama:llama3.2:3b"}} {
		if err := opened.Check(entries); err == nil {
			t.Errorf("%q: the picked model is taken as its own backup", entries)
		}
	}
	if err := opened.Check([]string{"ollama:other"}); err != nil {
		t.Errorf("another Ollama model is refused: %v", err)
	}

	writeSetupFile(t, dir, "config.yaml", "model_fallback: ollama:llama3.2:3b\n")
	opened = answerBackups(t, "ollama:llama3.2:3b")
	_, d = draftBackups(t, res)
	if err := opened.Check(opened.Chosen); err != nil || len(opened.Chosen) != 1 || d.backups.changed {
		t.Errorf("the backup in config.yaml: picked %q, changed %v, %v", opened.Chosen, d.backups.changed, err)
	}
}

// TestTypedKeyReplacesABackupsKey: a backup's key stored under custom is gone
// once another custom endpoint is saved with its own, and the next run did not
// load.
func TestTypedKeyReplacesABackupsKey(t *testing.T) {
	const base = "http://localhost:8000/v1"
	for _, c := range []struct {
		name, key string
		usable    bool
	}{{"a key typed", "sk-new", false}, {"no key typed", "", true}} {
		dir, _ := setupEnv(t)
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
		store, err := auth.Load(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set(catalog.Custom, auth.Credential{Key: "nv", BaseURL: catalog.NvidiaBaseURL}); err != nil {
			t.Fatal(err)
		}
		res := pickedModel(catalog.Custom, base, "qwen")
		res.Key = c.key

		opened := answerBackups(t)
		draftBackups(t, res)
		if got := slices.Contains(rowEntries(opened), "nvidia"); got != c.usable {
			t.Errorf("%s: nvidia offered = %v", c.name, got)
		}
		if err := opened.Check([]string{"nvidia"}); (err == nil) != c.usable {
			t.Errorf("%s: check = %v", c.name, err)
		}
		// In config.yaml already, it is not kept without its key.
		writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia\n")
		opened = answerBackups(t)
		st, d := draftBackups(t, res)
		if got := len(opened.Chosen) == 1; got != c.usable {
			t.Errorf("%s: opened on %q", c.name, opened.Chosen)
		}
		if c.usable {
			continue
		}
		if !strings.Contains(opened.Note, "NVIDIA NIM") {
			t.Errorf("%s: note = %q", c.name, opened.Note)
		}
		var out bytes.Buffer
		if err := saveSetup(&out, st, d); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(); err != nil {
			t.Errorf("%s: the next run does not load: %v", c.name, err)
		}
	}
}

// TestEditDropsABackupThatLosesItsKey: picked before e at the review, a backup
// came back selected although the key typed with the new model replaces its own,
// and Enter refused it.
func TestEditDropsABackupThatLosesItsKey(t *testing.T) {
	for _, c := range []struct {
		name, yaml string
		ownKey     bool // stored under NVIDIA too
	}{
		{"its only key", "", false},
		{"its only key, in config.yaml", "model_fallback: nvidia\n", false},
		{"a key of its own", "", true},
		{"a key of its own, in config.yaml", "model_fallback: nvidia\n", true},
	} {
		dir, _ := setupEnv(t)
		t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "")
		writeSetupFile(t, dir, "config.yaml", c.yaml)
		store, err := auth.Load(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{catalog.Custom}
		if c.ownKey {
			ids = append(ids, catalog.NvidiaID)
		}
		for _, id := range ids {
			if err := store.Set(id, auth.Credential{Key: "nv", BaseURL: catalog.NvidiaBaseURL}); err != nil {
				t.Fatal(err)
			}
		}
		answerBackups(t, "nvidia")
		_, d := draftBackups(t, setup.Result{Keep: true})
		if !slices.Equal(d.backups.entries, []string{"nvidia"}) {
			t.Fatalf("%s: picked %q", c.name, d.backups.entries)
		}

		d.model = pickedModel(catalog.Custom, "http://localhost:8000/v1", "qwen")
		d.model.Key = setup.NoKey // Enter at the key
		opened := answerBackups(t)
		if _, _, err := collectBackups(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		if got := slices.Equal(opened.Chosen, []string{"nvidia"}); got != c.ownKey {
			t.Errorf("%s: reopened with %q selected", c.name, opened.Chosen)
		}
		if err := opened.Check(opened.Chosen); err != nil {
			t.Errorf("%s: Enter is refused: %v", c.name, err)
		}
		if flagged := strings.Contains(opened.Note, "NVIDIA NIM"); flagged != (c.yaml != "" && !c.ownKey) {
			t.Errorf("%s: note = %q", c.name, opened.Note)
		}
	}
}

// TestSetupModelSummaryNamesTheBackups: the closing summary of what a run uses
// left out the backups, the only thing that may have changed.
func TestSetupModelSummaryNamesTheBackups(t *testing.T) {
	const (
		nvidia = "NVIDIA NIM · z-ai/glm-5.3-flash"
		google = "Google AI Studio · gemini-x"
	)
	for _, c := range []struct {
		name, yaml, env string
		answer          []string
		want            string
	}{
		{"in the order picked", "", "", []string{"nvidia", "google-ai-studio:gemini-x"}, nvidia + ", then " + google},
		{"in the other order", "", "", []string{"google-ai-studio:gemini-x", "nvidia"}, google + ", then " + nvidia},
		{"unchanged", "model_fallback: nvidia\n", "", []string{"nvidia"}, nvidia},
		{"no fallback", "model_fallback: nvidia\n", "", nil, "none"},
		{"off in the environment", "", "off", []string{"nvidia"}, "none"},
		{"another list in the environment", "", "google-ai-studio:gemini-x", []string{"nvidia"}, google},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := fallbackEnv(t)
			ran := filepath.Join(t.TempDir(), "ran")
			store, err := auth.Load(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			for id, base := range map[string]string{catalog.NvidiaID: catalog.NvidiaBaseURL, catalog.GoogleAIStudioID: catalog.GoogleAIStudioBaseURL} {
				if err := store.Set(id, auth.Credential{Key: "!echo x >> '" + ran + "'; echo k", BaseURL: base}); err != nil {
					t.Fatal(err)
				}
			}
			writeSetupFile(t, dir, "config.yaml", c.yaml)
			t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", c.env)
			answerBackups(t, c.answer...)
			st, d := draftBackups(t, pickedOpenRouter)
			_ = os.Remove(ran) // reading the setup at the start resolves the keys in use
			var out bytes.Buffer
			if err := saveSetup(&out, st, d); err != nil {
				t.Fatal(err)
			}
			_, summary, _ := strings.Cut(out.String(), "A run now uses:")
			if !strings.Contains(summary, "\n  fallback "+c.want+"\n") {
				t.Errorf("want the fallback %q in:\n%s", c.want, out.String())
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("a backup's key command ran")
			}
		})
	}
}

func storeKeyIn(t *testing.T, dir, provider, key, base string) {
	t.Helper()
	store, err := auth.Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(provider, auth.Credential{Key: key, BaseURL: base}); err != nil {
		t.Fatal(err)
	}
}

// keyCommand is a stored key that prints k and leaves the file ran, in the
// shell that runs it on this system.
func keyCommand(ran string) string {
	if runtime.GOOS == "windows" {
		return "!echo x>>" + ran + "& echo k"
	}
	return "!echo x >> '" + ran + "'; echo k"
}

func openedProvider(opts *setup.BackupOptions, id string) (setup.BackupProvider, bool) {
	i := slices.IndexFunc(opts.Providers, func(p setup.BackupProvider) bool { return p.ID == id })
	if i < 0 {
		return setup.BackupProvider{}, false
	}
	return opts.Providers[i], true
}

func TestSetupModelSavesANonDefaultBackupModel(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "")
	opened := answerBackups(t, "nvidia:vendor/typed", "google-ai-studio")
	st, d := draftBackups(t, pickedOpenRouter)
	if p, ok := openedProvider(opened, catalog.NvidiaID); !ok || p.Add || p.List != nil || len(p.Models) < 2 {
		t.Errorf("NVIDIA's models = %+v, %v", p, ok)
	}
	if _, ok := openedProvider(opened, "openai"); ok {
		t.Error("a provider without a key can be opened")
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"nvidia:vendor/typed,google-ai-studio\"\n" {
		t.Errorf("config.yaml = %q", got)
	}
}

// TestCustomEndpointAsABackup: its models are listed with its key, whose
// command runs only then.
func TestCustomEndpointAsABackup(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "")
	opened := answerBackups(t)
	draftBackups(t, pickedOpenRouter)
	if _, ok := openedProvider(opened, catalog.Custom); ok {
		t.Error("a custom endpoint nobody set up is offered")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"served"}]}`))
	}))
	t.Cleanup(srv.Close)
	ran := filepath.Join(t.TempDir(), "ran")
	storeKeyIn(t, dir, catalog.Custom, keyCommand(ran), srv.URL+"/v1")
	opened = answerBackups(t, "custom:served", "nvidia")
	st, d := draftBackups(t, pickedOpenRouter)
	p, ok := openedProvider(opened, catalog.Custom)
	if !ok || !p.Add || p.Detail != srv.URL+"/v1" || p.Mark != setup.MarkStored {
		t.Fatalf("custom endpoint = %+v, %v", p, ok)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the key's command ran before the models were opened")
	}
	if ids, err := p.List(context.Background()); err != nil || !slices.Equal(ids, []string{"served"}) {
		t.Errorf("models = %q, %v", ids, err)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the key's command left no file, so its absence showed nothing: %v", err)
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"custom:served,nvidia\"\n" {
		t.Errorf("config.yaml = %q", got)
	}
}

// TestCustomBackupBehindACustomModel: on the same server only the model itself
// is refused; behind another endpoint typed now, the backup is there too.
func TestCustomBackupBehindACustomModel(t *testing.T) {
	dir := fallbackEnv(t)
	const base = "http://old.invalid/v1"
	storeKeyIn(t, dir, catalog.Custom, "k", base)
	opened := answerBackups(t)
	draftBackups(t, pickedModel(catalog.Custom, base, "served"))
	if err := opened.Check([]string{"custom:served"}); err == nil {
		t.Error("the picked model is taken as its own backup")
	}
	if err := opened.Check([]string{"custom:other"}); err != nil {
		t.Errorf("another model there is refused: %v", err)
	}
	res := pickedModel(catalog.Custom, "http://new.invalid/v1", "m")
	res.Key = "typed"
	opened = answerBackups(t)
	draftBackups(t, res)
	if p, _ := openedProvider(opened, catalog.Custom); p.Detail != "http://new.invalid/v1" {
		t.Errorf("custom endpoint after the new key = %q", p.Detail)
	}
}

// TestProviderOfTheNewModelOffersItsOthers: with its default model picked as
// the main one, a provider had no row, and none of its models could be chosen.
func TestProviderOfTheNewModelOffersItsOthers(t *testing.T) {
	dir := fallbackEnv(t)
	writeSetupFile(t, dir, "config.yaml", "")
	const primary = "nvidia:z-ai/glm-5.3-flash"
	res := pickedModel(catalog.NvidiaID, catalog.NvidiaBaseURL, "z-ai/glm-5.3-flash")
	opened := answerBackups(t, "nvidia:vendor/other")
	st, d := draftBackups(t, res)
	if p, ok := openedProvider(opened, catalog.NvidiaID); !ok || !p.Add || slices.Contains(rowEntries(opened), "nvidia") {
		t.Errorf("NVIDIA = %+v, %v, rows %q", p, ok, rowEntries(opened))
	}
	if p, _ := openedProvider(opened, catalog.GoogleAIStudioID); p.Add {
		t.Error("a provider with a row has a second one")
	}
	if err := opened.Check([]string{primary}); err == nil {
		t.Error("the picked model is taken as its own backup")
	}
	if err := saveSetup(&bytes.Buffer{}, st, d); err != nil {
		t.Fatal(err)
	}
	if got := readConfig(t, dir); got != "model_fallback: \"nvidia:vendor/other\"\n" {
		t.Errorf("config.yaml = %q", got)
	}
}

// TestBackupsStepRunsNoKeyCommand: a saved custom backup is shown and kept
// without its key.
func TestBackupsStepRunsNoKeyCommand(t *testing.T) {
	dir := fallbackEnv(t)
	ran := filepath.Join(t.TempDir(), "ran")
	storeKeyIn(t, dir, catalog.Custom, keyCommand(ran), "http://old.invalid/v1")
	writeSetupFile(t, dir, "config.yaml", "model_fallback: custom:served\n")
	opened := answerBackups(t, "custom:served")
	b, ok, err := collectBackups(context.Background(), setupDraft{asked: sections{model: true}, model: pickedOpenRouter})
	if err != nil || !ok || b.changed || !slices.Equal(opened.Chosen, []string{"custom:served"}) {
		t.Errorf("backups = %+v, %v, %v; picked %q", b, ok, err, opened.Chosen)
	}
	if err := opened.Check(opened.Chosen); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the step ran the key's command")
	}
}

// answerPrompts has setup's prompts answered with keys, in order, and returns
// the choices each was asked with. One prompt more is an error.
func answerPrompts(t *testing.T, keys ...string) *[][]setup.Choice {
	t.Helper()
	var asked [][]setup.Choice
	old := ask
	ask = func(_ context.Context, body func(int) string, choices []setup.Choice) (string, error) {
		asked = append(asked, choices)
		if len(asked) > len(keys) {
			t.Errorf("unexpected prompt:\n%s", ansi.Strip(body(0)))
			return "", nil
		}
		return keys[len(asked)-1], nil
	}
	t.Cleanup(func() { ask = old })
	return &asked
}

// modelServer lists the model served to requests with the key that key
// returns, and refuses the others. hits counts the requests.
func modelServer(t *testing.T, key func() string) (base string, hits *atomic.Int32) {
	t.Helper()
	hits = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case strings.HasSuffix(r.URL.Path, "/completions") || strings.HasSuffix(r.URL.Path, "/responses"):
			t.Errorf("the check spent a model request: %s", r.URL.Path)
		case r.Header.Get("Authorization") != "Bearer "+key():
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"served"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", hits
}

// TestSetupModelChecksTheBackupsBeforeSaving: they were saved unchecked, and a
// run was the first to ask one.
func TestSetupModelChecksTheBackupsBeforeSaving(t *testing.T) {
	for _, yaml := range []string{"concurrency: 2\n", "model_fallback: custom:served\n"} {
		dir := fallbackEnv(t)
		ran := filepath.Join(t.TempDir(), "ran")
		base, hits := modelServer(t, func() string { return "k" })
		storeKeyIn(t, dir, catalog.Custom, keyCommand(ran), base)
		writeSetupFile(t, dir, "config.yaml", yaml)
		answerBackups(t, "custom:served")
		st, d := draftBackups(t, pickedOpenRouter)
		_ = os.Remove(ran) // reading the setup at the start resolves the keys in use
		auth.ForgetCommands()
		if got := ansi.Strip(review(st, d, 0)); !strings.Contains(got, "Saving checks each backup first") || !strings.Contains(got, "runs the stored command that prints the key of "+d.backups.commands[0]) {
			t.Errorf("review:\n%s", got)
		}
		if _, err := os.Stat(ran); err == nil || hits.Load() != 0 {
			t.Error("something was checked before the review was confirmed")
		}
		before := configFiles(t, dir)
		answerPrompts(t, "enter")
		var out bytes.Buffer
		if got := reviewAndCheck(t.Context(), &out, st, &d); got != "save" {
			t.Errorf("settled as %q, want save:\n%s", got, out.String())
		}
		if hits.Load() == 0 || !strings.Contains(out.String(), "✓ fallback custom: served via 127.0.0.1 answers") {
			t.Errorf("%d requests, output:\n%s", hits.Load(), out.String())
		}
		if !maps.Equal(before, configFiles(t, dir)) {
			t.Error("the check saved something")
		}
	}
}

func TestFailedBackupCheckAsksWhatToDo(t *testing.T) {
	for _, c := range []struct{ key, want string }{{"e", "edit"}, {"s", "save"}, {"q", ""}, {"", ""}, {"r", "save"}} {
		t.Run(c.key, func(t *testing.T) {
			dir := fallbackEnv(t)
			vault, served := filepath.Join(t.TempDir(), "key"), "fresh"
			writeKey := func(key string) {
				if err := os.WriteFile(vault, []byte(key), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writeKey("stale")
			show := "!cat '" + vault + "'"
			if runtime.GOOS == "windows" {
				show = "!type " + vault
			}
			base, _ := modelServer(t, func() string { return served })
			storeKeyIn(t, dir, catalog.Custom, show, base)
			answerBackups(t, "custom:served")
			st, d := draftBackups(t, pickedOpenRouter)
			asked := answerPrompts(t, "enter", c.key)
			prompt := ask
			ask = func(ctx context.Context, body func(int) string, choices []setup.Choice) (string, error) {
				if len(*asked) == 1 {
					writeKey("fresh") // put right while the failure is on screen
				}
				return prompt(ctx, body, choices)
			}
			var out bytes.Buffer
			if got := reviewAndCheck(t.Context(), &out, st, &d); got != c.want {
				t.Errorf("settled as %q, want %q", got, c.want)
			}
			if !strings.Contains(out.String(), "✗ fallback custom: ") {
				t.Errorf("the failure is not shown:\n%s", out.String())
			}
			var keys []string
			for _, ch := range (*asked)[1] {
				keys = append(keys, ch.Key)
			}
			if !slices.Equal(keys, []string{"r", "e", "s", "q"}) {
				t.Errorf("offered %q", keys)
			}
		})
	}
}

// TestUnreadableBackupKeyFailsItsOwnLine: the other backups are still checked.
func TestUnreadableBackupKeyFailsItsOwnLine(t *testing.T) {
	dir := fallbackEnv(t)
	base, _ := modelServer(t, func() string { return "k" })
	storeKeyIn(t, dir, catalog.Custom, "k", base)
	answerBackups(t, "nvidia", "custom:served") // NVIDIA's command fails
	_, d := draftBackups(t, pickedOpenRouter)
	var out bytes.Buffer
	if checkBackups(t.Context(), &out, d.backups) {
		t.Error("a backup without a readable key passed")
	}
	bad, good := strings.Index(out.String(), "✗ fallback nvidia: stored key"), strings.Index(out.String(), "✓ fallback custom: served")
	if bad < 0 || good < bad {
		t.Errorf("output:\n%s", out.String())
	}
}

// TestBackupCheckUsesTheKeyJustTyped: that key replaces the stored one when
// the review is confirmed, and is what a run will send the backup.
func TestBackupCheckUsesTheKeyJustTyped(t *testing.T) {
	dir := fallbackEnv(t)
	base, _ := modelServer(t, func() string { return "new" })
	storeKeyIn(t, dir, catalog.Custom, "old", base)
	answerBackups(t, "custom:served")
	res := pickedModel(catalog.Custom, base, "main")
	res.Key = "new"
	_, d := draftBackups(t, res)
	var out bytes.Buffer
	if !checkBackups(t.Context(), &out, d.backups) {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestNoBackupsNeedNoCheck(t *testing.T) {
	fallbackEnv(t)
	answerBackups(t)
	st, d := draftBackups(t, pickedOpenRouter)
	if got := ansi.Strip(review(st, d, 0)); strings.Contains(got, "Saving checks") {
		t.Errorf("review:\n%s", got)
	}
	answerPrompts(t, "enter")
	var out bytes.Buffer
	if got := reviewAndCheck(t.Context(), &out, st, &d); got != "save" || out.Len() > 0 {
		t.Errorf("settled as %q, output:\n%s", got, out.String())
	}
}

// TestCheckAgainRunsNoOtherKeysCommand: "check again" forgot what every key's
// command had printed, so the summary after a search setup ran the model's and
// the backups' again, which nothing had announced.
func TestCheckAgainRunsNoOtherKeysCommand(t *testing.T) {
	runs := func(file string) int {
		b, _ := os.ReadFile(file)
		return strings.Count(string(b), "x")
	}
	t.Run("search", func(t *testing.T) {
		dir := fallbackEnv(t)
		ran := filepath.Join(t.TempDir(), "ran")
		storeKeyIn(t, dir, catalog.NvidiaID, keyCommand(ran), catalog.NvidiaBaseURL)
		writeSetupFile(t, dir, "config.yaml", "scraper: none\nmodel_fallback: nvidia\n")
		st, d := dockerDraft(t, deadServer(t))
		d.services.Docker = false // a server that should be running
		before := runs(ran)
		if before == 0 {
			t.Fatal("the backup's key was not read at the start")
		}
		answerPrompts(t, "r", "s")
		var out bytes.Buffer
		if got := checkUntilSettled(t.Context(), &out, st, &d); got != "save" {
			t.Fatalf("settled as %q:\n%s", got, out.String())
		}
		if err := saveSetup(&out, st, d); err != nil {
			t.Fatal(err)
		}
		if got := runs(ran); got != before {
			t.Errorf("the backup's key command ran %d more times", got-before)
		}
	})
	t.Run("backups", func(t *testing.T) {
		dir := fallbackEnv(t)
		picked, other := filepath.Join(t.TempDir(), "picked"), filepath.Join(t.TempDir(), "other")
		base, _ := modelServer(t, func() string { return "another" })
		storeKeyIn(t, dir, catalog.Custom, keyCommand(picked), base)
		storeKeyIn(t, dir, catalog.NvidiaID, keyCommand(other), catalog.NvidiaBaseURL)
		writeSetupFile(t, dir, "config.yaml", "model_fallback: nvidia\n")
		answerBackups(t, "custom:served")
		_, d := draftBackups(t, pickedOpenRouter)
		before := runs(other)
		answerPrompts(t, "r", "s")
		checkUntilSettled(t.Context(), &bytes.Buffer{}, loginState{}, &d)
		if _, err := auth.Resolve(keyCommand(other)); err != nil {
			t.Fatal(err)
		}
		if got := runs(other); before == 0 || got != before {
			t.Errorf("the command of a key not checked ran %d times, then %d", before, got)
		}
		if got := runs(picked); got != 2 {
			t.Errorf("the checked key's command ran %d times, want once for each check", got)
		}
	})
}
