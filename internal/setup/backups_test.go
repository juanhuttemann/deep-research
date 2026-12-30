package setup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/juanhuttemann/deep-research/internal/catalog"
)

var (
	spaceKey = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	mKey     = tea.KeyPressMsg{Code: 'm', Text: "m"}
	upKey    = tea.KeyPressMsg{Code: tea.KeyUp}
	escKey   = tea.KeyPressMsg{Code: tea.KeyEscape}
)

// typedModel types id in "other model ID…", from the catalog's models.
func typedModel(id string) []tea.Msg {
	return append(append(typed("other"), enterKey), typed(id)...)
}

func backupOpts(chosen ...string) BackupOptions {
	return BackupOptions{Chosen: chosen, Rows: []Backup{
		{Entry: "nvidia", Provider: "nvidia", Name: "NVIDIA NIM", Model: "glm", Mark: MarkStored},
		{Entry: "google-ai-studio:pro", Provider: "google-ai-studio", Name: "Google AI Studio", Model: "pro", Mark: MarkEnv},
	}, Providers: []BackupProvider{
		{ID: "ollama", Name: "Ollama", Mark: MarkOllama, Add: true},
		{ID: "nvidia", Name: "NVIDIA NIM", Mark: MarkStored, Models: []catalog.Model{{ID: "glm"}, {ID: "kimi", ContextWindow: 262144, CostIn: 1, CostOut: 3}}},
		{ID: "google-ai-studio", Name: "Google AI Studio", Mark: MarkEnv, Models: []catalog.Model{{ID: "pro"}, {ID: "flash"}}},
	}}
}

// serving has provider id's server answer with ids and err.
func (o *BackupOptions) serving(id string, ids []string, err error) {
	i := slices.IndexFunc(o.Providers, func(p BackupProvider) bool { return p.ID == id })
	o.Providers[i].List = func(context.Context) ([]string, error) { return ids, err }
}

// driveBk sends msgs, running the command each returns.
func driveBk(t *testing.T, m BackupsModel, msgs ...tea.Msg) BackupsModel {
	t.Helper()
	for _, msg := range msgs {
		next, cmd := m.Update(msg)
		m = next.(BackupsModel)
		if m.step == bkLoad && cmd != nil {
			next, _ = m.Update(cmd())
			m = next.(BackupsModel)
		}
	}
	return m
}

func wantBackups(t *testing.T, m BackupsModel, want ...string) {
	t.Helper()
	if got, ok := m.Result(); !ok || !slices.Equal(got, want) {
		t.Errorf("Result = %q, %v, want %q", got, ok, want)
	}
}

func TestBackupsKeepWithEnter(t *testing.T) {
	wantBackups(t, driveBk(t, NewBackups(backupOpts("google-ai-studio:pro", "nvidia")), enterKey), "google-ai-studio:pro", "nvidia")
	wantBackups(t, driveBk(t, NewBackups(backupOpts()), enterKey))
}

func TestBackupsAreNumberedInTheOrderPicked(t *testing.T) {
	m := driveBk(t, NewBackups(backupOpts()), downKey, downKey, spaceKey, tea.KeyPressMsg{Code: tea.KeyUp}, spaceKey)
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"[ ] no fallback", "[2] NVIDIA NIM", "[1] Google AI Studio"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	wantBackups(t, driveBk(t, m, enterKey), "google-ai-studio:pro", "nvidia")
	// Taken out, the ones after it move up.
	m = driveBk(t, m, downKey, spaceKey)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "[1] NVIDIA NIM") {
		t.Errorf("the second backup is not the first now:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, enterKey), "nvidia")
}

func TestNoFallbackClearsTheBackups(t *testing.T) {
	m := driveBk(t, NewBackups(backupOpts("nvidia")), tea.KeyPressMsg{Code: tea.KeyUp}, spaceKey)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "[x] no fallback") {
		t.Errorf("no fallback is not marked:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, enterKey))
}

func TestBackupsQuitChoosesNothing(t *testing.T) {
	if _, ok := driveBk(t, NewBackups(backupOpts("nvidia")), tea.KeyPressMsg{Code: tea.KeyEscape}).Result(); ok {
		t.Error("Esc confirmed the backups")
	}
}

func atOllama(t *testing.T, opts BackupOptions) BackupsModel {
	t.Helper()
	m := NewBackups(opts)
	m.list.selectID(addRow + "ollama")
	return driveBk(t, m, spaceKey)
}

func TestOllamaBackupIsPickedFromItsModels(t *testing.T) {
	opts := backupOpts("nvidia")
	opts.serving("ollama", []string{"qwen3:8b", "llama3.2:3b"}, nil)
	m := driveBk(t, atOllama(t, opts), downKey, enterKey)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "[2] Ollama") || !strings.Contains(view, "llama3.2:3b") {
		t.Errorf("the picked model has no row:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, enterKey), "nvidia", "ollama:llama3.2:3b")
	// Esc in the models picks none and does not quit.
	wantBackups(t, driveBk(t, atOllama(t, opts), tea.KeyPressMsg{Code: tea.KeyEscape}, enterKey), "nvidia")
}

func TestOllamaBackupIsTypedWhenItDoesNotAnswer(t *testing.T) {
	opts := backupOpts()
	opts.serving("ollama", nil, errors.New("connection refused"))
	m := atOllama(t, opts)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "connection refused") {
		t.Errorf("the failure is not said:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, append(typed("qwen3:8b"), enterKey, enterKey)...), "ollama:qwen3:8b")
	// A comma would add an entry of its own to the list.
	m = driveBk(t, m, append(typed("a,nvidia"), enterKey)...)
	if m.step != bkModels || m.err == nil {
		t.Errorf("a typed list was taken as a model: %q", m.chosen)
	}
}

func TestRefusedBackupIsNotAdded(t *testing.T) {
	opts := backupOpts()
	opts.Check = func(entries []string) error {
		if slices.Contains(entries, "nvidia") {
			return errors.New("nvidia has no stored API key")
		}
		return nil
	}
	m := driveBk(t, NewBackups(opts), downKey, spaceKey)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "no stored API key") {
		t.Errorf("the refusal is not said:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, enterKey))
}

func TestBackupScreensFit(t *testing.T) {
	opts := backupOpts("nvidia")
	opts.Rows[0].Model = "vendor/" + strings.Repeat("long-model-", 9)
	opts.Note = "model_fallback in config.yaml has an entry no run accepts, left out here. Saving replaces the setting."
	for _, width := range []int{50, 80} {
		screens := []BackupsModel{NewBackups(opts)}
		if width >= 80 { // the search box all pickers share is 68 wide
			screens = append(screens, atOllama(t, opts), driveBk(t, NewBackups(opts), mKey),
				driveBk(t, NewBackups(opts), append([]tea.Msg{mKey}, typedModel("x")...)...))
		}
		for _, m := range screens {
			m = driveBk(t, m, tea.WindowSizeMsg{Width: width, Height: 30})
			for row := range strings.SplitSeq(m.View().Content, "\n") {
				if w := lipgloss.Width(row); w > width {
					t.Errorf("width %d: row is %d wide: %q", width, w, ansi.Strip(row))
				}
			}
		}
	}
}

func TestBackupModelIsChosenFromTheCatalog(t *testing.T) {
	m := driveBk(t, NewBackups(backupOpts("nvidia", "google-ai-studio:pro")), mKey)
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"NVIDIA NIM as a backup", "› glm", "262k ctx · $1/$3 per M", "other model ID…"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	// The row takes the model and keeps its place in the order.
	m = driveBk(t, m, downKey, enterKey)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "› [1] NVIDIA NIM") || !strings.Contains(view, "kimi") || strings.Contains(view, "glm") {
		t.Errorf("the row did not take the model:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, enterKey), "nvidia:kimi", "google-ai-studio:pro")
	// Space goes on toggling the row, now with that model.
	wantBackups(t, driveBk(t, m, spaceKey, spaceKey, enterKey), "google-ai-studio:pro", "nvidia:kimi")
}

func TestBackupModelIsTyped(t *testing.T) {
	// The row was not picked: it is added last.
	m := driveBk(t, NewBackups(backupOpts("google-ai-studio:pro")), upKey, mKey)
	typing := driveBk(t, m, typedModel("new-model")...)
	wantBackups(t, driveBk(t, typing, enterKey, enterKey), "google-ai-studio:pro", "nvidia:new-model")
	// Esc goes back a screen at a time and picks nothing.
	back := driveBk(t, typing, escKey)
	if back.step != bkModels {
		t.Fatalf("Esc from the model ID went to step %d", back.step)
	}
	wantBackups(t, driveBk(t, back, escKey, enterKey), "google-ai-studio:pro")

	m = driveBk(t, m, append(typedModel("a,nvidia"), enterKey)...)
	if m.step != bkTyped || m.err == nil {
		t.Errorf("a typed list was taken as a model: %q", m.chosen)
	}
}

func TestChosenModelOfAnotherRowIsNotRepeated(t *testing.T) {
	opts := backupOpts("google-ai-studio:pro", "nvidia", "nvidia:kimi")
	opts.Rows = append(opts.Rows, Backup{Entry: "nvidia:kimi", Provider: "nvidia", Name: "NVIDIA NIM", Model: "kimi"})
	m := NewBackups(opts)
	m.list.selectID("nvidia:kimi")
	wantBackups(t, driveBk(t, m, mKey, upKey, enterKey, enterKey), "google-ai-studio:pro", "nvidia")
	m.list.selectID("nvidia")
	wantBackups(t, driveBk(t, m, mKey, downKey, enterKey, enterKey), "google-ai-studio:pro", "nvidia:kimi")
	// The row's own model again changes nothing.
	wantBackups(t, driveBk(t, m, mKey, enterKey, enterKey), "google-ai-studio:pro", "nvidia", "nvidia:kimi")
}

func TestModelKeyDoesNothingWithoutAProvider(t *testing.T) {
	if m := driveBk(t, NewBackups(backupOpts()), mKey); m.step != bkList {
		t.Errorf("m on no fallback opened step %d", m.step)
	}
	opts := backupOpts()
	opts.Check = func([]string) error { return errors.New("no stored API key") }
	if m := driveBk(t, NewBackups(opts), downKey, mKey); m.step != bkList || m.err == nil {
		t.Errorf("a provider without a key opened step %d, error %v", m.step, m.err)
	}
}

// TestLateModelsAreNotAnotherProviders: the answer of a server left with Esc
// must not show as the models of the one opened next.
func TestLateModelsAreNotAnotherProviders(t *testing.T) {
	opts := backupOpts()
	opts.Providers = append(opts.Providers, BackupProvider{ID: "custom", Name: "Custom endpoint", Add: true})
	opts.serving("ollama", []string{"qwen3:8b"}, nil)
	opts.serving("custom", []string{"served"}, nil)
	m := NewBackups(opts)
	open := func(id string) tea.Msg {
		m.list.selectID(addRow + id)
		next, cmd := m.Update(spaceKey)
		m = next.(BackupsModel)
		return cmd()
	}
	late := open("ollama")
	m = driveBk(t, m, escKey)
	answer := open("custom")
	next, _ := m.Update(late)
	if m = next.(BackupsModel); m.step != bkLoad {
		t.Fatalf("Ollama's models were taken as the custom endpoint's:\n%s", ansi.Strip(m.View().Content))
	}
	next, _ = m.Update(answer)
	wantBackups(t, driveBk(t, next.(BackupsModel), enterKey, enterKey), "custom:served")
}
