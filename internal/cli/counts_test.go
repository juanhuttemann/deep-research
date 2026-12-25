package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
)

// runCounts runs the CLI at the default concurrency and reports whether it
// got as far as building the assistant, which every model call and search
// goes through.
func runCounts(t *testing.T, dir string, args ...string) (built bool, err error) {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) {
		return Deps{Assistant: func() (agent.Assistant, error) { built = true; return stub{}, nil }, Config: cfg}, nil
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append(args, "--reports", dir))
	err = cmd.Execute()
	return built, err
}

// A negative count ran as 0, so a mistyped one paid for a run at a size
// nobody asked for.
func TestNegativeCountsAreRefusedBeforeTheRun(t *testing.T) {
	for flag, want := range map[string]string{
		"--topics":      "--topics -1: want 1 to 8, or 0 for the planner's choice",
		"--sources":     "--sources -1: want 1 or more, or 0 for the --mode tier's",
		"--depth":       "--depth -1: want 1 or more, or 0 for the --mode tier's",
		"--concurrency": "--concurrency -1: want at least 1 and at most 3, or 0 for the configured concurrency",
	} {
		t.Run(flag, func(t *testing.T) {
			built, err := runCounts(t, t.TempDir(), "-p", "q", "--plan-only", flag, "-1")
			if err == nil || err.Error() != want {
				t.Errorf("%s -1: %v, want %q", flag, err, want)
			}
			if built {
				t.Errorf("%s -1: the assistant was built", flag)
			}
			if built, err := runCounts(t, t.TempDir(), "-p", "q", "--plan-only", flag, "0"); err != nil || !built {
				t.Errorf("%s 0: built %v, err %v; want a run", flag, built, err)
			}
		})
	}
}

// A run made with a negative count, before it was refused, recorded it, and
// a trace's budget is put in --sources: its replay is not a mistyped flag.
func TestTraceRecordedWithANegativeBudgetStillReplays(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.trace.json")
	b, err := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Sources: -1,
		Plan: []agent.SubTopic{{ID: "1", Name: "Tides", Query: "tides"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if built, err := runCounts(t, dir, "--replay", path, "--silent"); !built {
		t.Errorf("the replay did not start: %v", err)
	}
	if _, err := runCounts(t, dir, "--replay", path, "--silent", "--sources", "-1"); err == nil || !strings.Contains(err.Error(), "--sources -1: want") {
		t.Errorf("--sources -1 typed with --replay: %v", err)
	}
}
