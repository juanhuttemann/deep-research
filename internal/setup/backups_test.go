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
)

var spaceKey = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}

func backupOpts(chosen ...string) BackupOptions {
	return BackupOptions{Chosen: chosen, Rows: []Backup{
		{Entry: "nvidia", Name: "NVIDIA NIM", Model: "glm", Mark: MarkStored},
		{Entry: "google-ai-studio:pro", Name: "Google AI Studio", Model: "pro", Mark: MarkEnv},
	}}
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
	m.list.selectID(ollamaRow)
	return driveBk(t, m, spaceKey)
}

func TestOllamaBackupIsPickedFromItsModels(t *testing.T) {
	opts := backupOpts("nvidia")
	opts.ListOllama = func(context.Context) ([]string, error) { return []string{"qwen3:8b", "llama3.2:3b"}, nil }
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
	opts.ListOllama = func(context.Context) ([]string, error) { return nil, errors.New("connection refused") }
	m := atOllama(t, opts)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "connection refused") {
		t.Errorf("the failure is not said:\n%s", view)
	}
	wantBackups(t, driveBk(t, m, append(typed("qwen3:8b"), enterKey, enterKey)...), "ollama:qwen3:8b")
	// A comma would add an entry of its own to the list.
	m = driveBk(t, m, append(typed("a,nvidia"), enterKey)...)
	if m.step != bkOllama || m.err == nil {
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
			screens = append(screens, atOllama(t, opts))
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
