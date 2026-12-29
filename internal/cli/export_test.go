package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// exportOn runs drsh export on a command whose load, which resolves the
// stored keys, fails the test.
func exportOn(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) { t.Fatal("drsh export loaded the run configuration"); return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"export"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func exportEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Cleanup(func() { ui.SetPDFFonts(nil) })
}

// drsh export makes the run's files again with no key, prints their paths,
// and reads pdf_font from the configuration.
func TestExportCommand(t *testing.T) {
	exportEnv(t)
	font := filepath.Join(t.TempDir(), "missing.ttf")
	t.Setenv("DEEP_RESEARCH_PDF_FONT", font)
	// No font has this private-use character, so pdf_font is looked in. (An
	// icon font installed here may have those before U+100000.)
	path, _, _ := checkedRun(t, func(m *ui.Meta) { m.Report = "Acme is fast \U0010F234." })
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stem := strings.TrimSuffix(path, ".json")
	out, errOut, err := exportOn(t, "--latest", "--reports", filepath.Dir(path))
	if err != nil || out != stem+".md\n"+stem+".pdf\n" {
		t.Fatalf("stdout = %q, err = %v", out, err)
	}
	if !strings.Contains(errOut, "warning: ") || !strings.Contains(errOut, font) || !strings.Contains(errOut, "no font has") {
		t.Errorf("stderr = %q, want pdf_font's file and the lost character", errOut)
	}
	if md, err := os.ReadFile(stem + ".md"); err != nil || !strings.Contains(string(md), "Acme is fast") {
		t.Errorf("Markdown = %q, %v", md, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the .json changed: %v", err)
	}
}

// A flag given empty, as an unset variable leaves it, writes nothing: it
// would have fallen back to the run's own files.
func TestExportCommandRefusesAnEmptyName(t *testing.T) {
	exportEnv(t)
	path, _, _ := checkedRun(t, nil)
	for _, flag := range []string{"--md=", "--pdf="} {
		if out, _, err := exportOn(t, path, flag); err == nil || out != "" {
			t.Errorf("%s: stdout = %q, err = %v; want a refusal", flag, out, err)
		}
	}
	if _, err := os.Stat(strings.TrimSuffix(path, ".json") + ".md"); !os.IsNotExist(err) {
		t.Errorf("the run's .md was written: %v", err)
	}
}
