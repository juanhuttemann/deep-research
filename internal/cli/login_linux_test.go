package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/setup"
)

// typeInPicker makes the picker take keys, one string per message ("enter",
// or text), and answer its requests at once. The real one reads the
// process's own terminal, which a test does not have.
func typeInPicker(t *testing.T, keys ...string) {
	t.Helper()
	old := runPicker
	t.Cleanup(func() { runPicker = old })
	runPicker = func(_ context.Context, opts setup.Options) (setup.Result, bool, error) {
		var m tea.Model = setup.New(opts)
		for _, k := range keys {
			msg := tea.KeyPressMsg{Text: k}
			if k == "enter" {
				msg = tea.KeyPressMsg{Code: tea.KeyEnter}
			}
			var cmd tea.Cmd
			if m, cmd = m.Update(msg); k == "enter" && cmd != nil {
				m, _ = m.Update(cmd())
			}
		}
		res, ok := m.(setup.Model).Result()
		return res, ok, nil
	}
}

// loginOnTerminal runs login with args on a pseudo-terminal, which the picker
// asks for, and returns what it wrote to stderr.
func loginOnTerminal(t *testing.T, args ...string) (string, error) {
	t.Helper()
	_, tty := openDoctorPTY(t)
	cmd := rootOn(tty)
	var errOut bytes.Buffer
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"login"}, args...))
	err := cmd.Execute()
	return errOut.String(), err
}

// The picker's --keep-model stores the key it asked for and leaves
// model.json alone; a key the check refuses is not stored.
func TestPickerKeepModel(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want string
	}{{"sk-good", "sk-good"}, {"sk-bad", ""}} {
		t.Run(tc.key, func(t *testing.T) {
			dir, base := loginEnv(t, "sk-good")
			before := backupAt(t, dir, base, "qwen")
			t.Setenv("OPENAI_MODEL", "from-env")
			typeInPicker(t, "backup", "enter", "enter", tc.key, "enter", "q")
			errOut, err := loginOnTerminal(t, "--keep-model")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(errOut, "overrides") {
				t.Errorf("stderr:\n%s", errOut)
			}
			if k := storedKey(t, dir, "backup"); k != tc.want {
				t.Errorf("stored %q, want %q", k, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dir, auth.AuthFile)); tc.want == "" && err == nil {
				t.Error("auth.json was written")
			}
			if after := modelJSON(t, dir); !bytes.Equal(after, before) {
				t.Errorf("model.json = %s, want %s", after, before)
			}
		})
	}
	t.Run("without the flag", func(t *testing.T) {
		dir, base := loginEnv(t, "sk-good")
		backupAt(t, dir, base, "qwen")
		typeInPicker(t, "backup", "enter", "enter", "sk-good", "enter")
		if _, err := loginOnTerminal(t); err != nil {
			t.Fatal(err)
		}
		if sel, _, _ := auth.LoadSelection(dir); sel.Provider != "backup" || sel.Model != "qwen" {
			t.Errorf("selection = %+v, want the pick", sel)
		}
	})
}

// The picker saves on the same path as a scripted login: a key it asked for
// does not take the place of one a model_fallback backup uses.
func TestPickerKeepModelLeavesABackupItsKey(t *testing.T) {
	dir, base := loginEnv(t, "sk-good")
	ollamaAt(t, base) // the picker's Ollama; the backup's stays at its own address
	t.Setenv("DEEP_RESEARCH_MODEL_FALLBACK", "ollama:demo")
	storeKeyAt(t, dir, "ollama", "sk-backup", catalog.OllamaBaseURL)
	before := authJSON(t, dir)
	typeInPicker(t, "ollama", "enter", "sk-good", "enter", "enter")
	_, err := loginOnTerminal(t, "--new-key", "--keep-model")
	if err == nil || !strings.Contains(err.Error(), "the model_fallback backup ollama needs") {
		t.Errorf("err = %v, want it refused for the backup", err)
	}
	if after := authJSON(t, dir); !bytes.Equal(after, before) {
		t.Errorf("auth.json = %s, want %s", after, before)
	}
}
