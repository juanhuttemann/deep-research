package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// A run reopened with /resume says what its fact-check found, as its card
// did, and under an edit says the counts are the original's.
func TestReopenedRunShowsItsFactCheckCounts(t *testing.T) {
	m := &ui.Meta{Version: "1", Question: "Why does ice float?", Timestamp: time.Now(), Report: "Ice is less dense.",
		Analysis: &agent.Analysis{Claims: []agent.Claim{{ID: "c1", Text: "a", Status: "supported"}, {ID: "c2", Text: "b", Status: "contradicted"}}}}
	path := filepath.Join(t.TempDir(), "ice.json")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened := func() string {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		newSession(cmd, Deps{}, false).reopen(path)
		return strings.Join(strings.Fields(strings.ReplaceAll(out.String(), "*", "")), " ")
	}
	const counts = "1 supported · 1 contradicted by sources"
	if got := reopened(); !strings.Contains(got, "Ice is less dense. Fact-check: "+counts) {
		t.Errorf("the reopened report lacks its counts:\n%s", got)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "Shorter.", "cut"); err != nil {
		t.Fatal(err)
	}
	if got := reopened(); !strings.Contains(got, "Shorter. Fact-check (original): "+counts) {
		t.Errorf("the reopened edit lacks the original's counts:\n%s", got)
	}
	// An instant run's edit has no fact-check to name.
	m.Analysis, m.Instant = nil, true
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reopened(); !strings.Contains(got, "Revision 1") || strings.Contains(strings.ToLower(got), "fact-check") {
		t.Errorf("the reopened instant edit names a fact-check:\n%s", got)
	}
}
