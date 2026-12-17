package cli

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/live"
)

// spoolAt points the live spool at a temporary folder for the test.
func spoolAt(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "live")
	old := liveDir
	liveDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { liveDir = old })
	return dir
}

// runLive runs drsh with args under ctx, live_runs set to on, and returns
// its stdout.
func runLive(t *testing.T, ctx context.Context, on bool, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), LiveRuns: on,
		Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
	var plans int
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(planCounter{plans: &plans}), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append(args, "--reports", dir))
	_ = cmd.ExecuteContext(ctx)
	return out.String()
}

// A --jsonl research run with live_runs on copies every line it writes to
// stdout, its done line included, to the spool, and has ended there once it
// returns; its manifest names the question and the reports folder.
func TestLiveRunCopiesItsStreamToTheSpool(t *testing.T) {
	dir := spoolAt(t)
	out := runLive(t, context.Background(), true, "-p", "how do tides work", "--mode", "instant", "--jsonl")
	runs, err := live.List(dir)
	if err != nil || len(runs) != 1 {
		t.Fatalf("spool = %v, %v; want one run", runs, err)
	}
	e := runs[0]
	if e.Live || e.Question != "how do tides work" || !filepath.IsAbs(e.Reports) {
		t.Fatalf("entry = %+v; want an ended run with its question and reports folder", e)
	}
	f, err := live.Events(dir, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	copied, _ := io.ReadAll(f)
	if string(copied) != out || !strings.Contains(out, `"type":"done"`) {
		t.Fatalf("spool copy differs from stdout:\n%s\nvs\n%s", copied, out)
	}
}

// The spool is opt-in, and only for runs that research: off, a plan-only or
// clarify-only step, and serve's own launches write nothing.
func TestLiveRunSpoolsOnlyResearchRunsWhenOn(t *testing.T) {
	dir := spoolAt(t)
	runLive(t, context.Background(), false, "-p", "q", "--mode", "instant", "--jsonl")
	runLive(t, context.Background(), true, "-p", "q", "--plan-only", "--jsonl")
	runLive(t, context.Background(), true, "-p", "q", "--clarify-only", "--jsonl")
	runLive(t, inProcess(context.Background()), true, "-p", "q", "--mode", "instant", "--jsonl")
	runLive(t, context.Background(), true, "-p", "q", "--mode", "instant", "--silent")
	if runs, _ := live.List(dir); len(runs) != 0 {
		t.Fatalf("spool = %+v; want nothing", runs)
	}
}
