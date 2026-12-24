package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// view runs drsh view where loading the configuration fails the test.
func view(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) { t.Fatal("drsh view loaded the configuration"); return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"view"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

func writeRun(t *testing.T, m *ui.Meta) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "run.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// drsh view prints a run's own report as plain Markdown through a pipe, with
// no configuration or key.
func TestViewPrintsTheOriginalReport(t *testing.T) {
	path, _ := writeAuditRun(t)
	got, stderr, err := view(t, path)
	if err != nil || stderr != "" {
		t.Fatalf("view: %v, stderr %q", err, stderr)
	}
	for _, want := range []string{"Which tea steeps fastest?", "**Confidence:** low", "Green tea.", "1 supported"} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") || strings.Contains(got, "Revision") || !strings.HasPrefix(got, "# ") {
		t.Errorf("want the original as plain Markdown from its title on:\n%q", got)
	}
}

// The report printed is the saved edit in effect, said to be one, not the
// original it replaced.
func TestViewPrintsTheActiveRevision(t *testing.T) {
	path, m := writeAuditRun(t)
	if _, _, err := ui.SaveRevision(path, m, 0, "Matcha.", "swap"); err != nil {
		t.Fatal(err)
	}
	got, _, err := view(t, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"_Revision 1, edited in conversation on ", "covers the original", "Matcha.", "**Confidence (original):** low"} {
		if !strings.Contains(got, want) {
			t.Errorf("the edited report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Green tea.") {
		t.Errorf("the original report is shown under an edit:\n%s", got)
	}
}

// Edits that cannot be read are not passed over in silence: the original is
// printed, and stderr says that it is the original.
func TestViewWarnsOfUnreadableEdits(t *testing.T) {
	path, _ := writeAuditRun(t)
	if err := os.WriteFile(ui.EditsPath(path), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, stderr, err := view(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Green tea.") || strings.Contains(got, "warning") {
		t.Errorf("stdout is not the original report alone:\n%s", got)
	}
	if !strings.Contains(stderr, "warning: the saved edits could not be read") {
		t.Errorf("stderr = %q, want the warning", stderr)
	}
}

func TestViewRefusesWhatIsNotARun(t *testing.T) {
	other := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(other, []byte(`{"topics":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"missing": filepath.Join(t.TempDir(), "none.json"), "not a run": other} {
		if got, _, err := view(t, path); err == nil || got != "" {
			t.Errorf("%s: err %v, stdout %q, want an error and no report", name, err, got)
		}
	}
}

// A run with no report is an error, which names reshape only where reshape
// would take the run. An edit of it is a report.
func TestViewOfARunWithNoReport(t *testing.T) {
	bare := &ui.Meta{Version: "1", Question: "Which tea steeps fastest?", Timestamp: time.Now()}
	if got, _, err := view(t, writeRun(t, bare)); err == nil || got != "" || strings.Contains(err.Error(), "reshape") {
		t.Errorf("err %v, stdout %q, want an error that does not name reshape", err, got)
	}
	full := *bare
	full.Analysis = &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "Green tea steeps in 2 minutes.", Status: "supported"}}}
	full.Pages = map[string]string{"https://example.com/tea": "Green tea steeps in 2 minutes."}
	path := writeRun(t, &full)
	if got, _, err := view(t, path); err == nil || got != "" || !strings.Contains(err.Error(), "drsh reshape "+path) {
		t.Errorf("err %v, stdout %q, want an error that names reshape", err, got)
	}
	if _, _, err := ui.SaveRevision(path, &full, 0, "Matcha.", "write"); err != nil {
		t.Fatal(err)
	}
	if got, _, err := view(t, path); err != nil || !strings.Contains(got, "Matcha.") {
		t.Errorf("err %v, stdout %q, want the edit", err, got)
	}
}

// fullDisk is an output that takes nothing.
type fullDisk struct{ err error }

func (w fullDisk) Write([]byte) (int, error) { return 0, w.err }

// A report redirected to a full disk was lost while the command exited 0.
func TestViewFailsWhenTheReportCannotBeWritten(t *testing.T) {
	path, _ := writeAuditRun(t)
	full := errors.New("no space left on device")
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetOut(fullDisk{full})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"view", path})
	if err := cmd.Execute(); !errors.Is(err, full) {
		t.Errorf("err = %v, want the write's", err)
	}
}
