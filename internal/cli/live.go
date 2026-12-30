package cli

import (
	"fmt"
	"io"
	"sync"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/live"
)

// liveTee is a --jsonl research run's stdout, copied to the live spool once
// the run has registered there (startLive), so that drsh serve can watch a
// run a harness started. Stdout itself is written as it always was: the
// harness reading it needs no change, and a spool that fails costs it
// nothing.
type liveTee struct {
	io.Writer
	mu    sync.Mutex
	spool *live.Spool
	// dir is the spool folder; tests point it elsewhere.
	dir func() (string, error)
}

func (t *liveTee) Write(p []byte) (int, error) {
	n, err := t.Writer.Write(p)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.spool != nil {
		_, _ = t.spool.Write(p[:n])
	}
	return n, err
}

// close ends the run in the spool, after its done line.
func (t *liveTee) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.spool != nil {
		_ = t.spool.Close()
		t.spool = nil
	}
}

// liveDir is where startLive registers runs: live.Dir, unless a test set
// another.
var liveDir = live.Dir

// teeLive puts a liveTee in front of cmd's stdout when the run is one that
// does the research under --jsonl, and returns it, nil otherwise. Steps that
// stop before the research (--clarify-only, --plan-only, --refine) are a
// harness's own dialogs, not a run to watch; a replay does not research;
// and serve's own launches are on its page already.
func teeLive(cmd *cobra.Command) *liveTee {
	flags := cmd.Flags()
	jsonl, _ := flags.GetBool("jsonl")
	clarifyOnly, _ := flags.GetBool("clarify-only")
	planOnly, _ := flags.GetBool("plan-only")
	if !jsonl || clarifyOnly || planOnly || flags.Changed("refine") || flags.Changed("replay") || servedRun(cmd) && !isWatchable(cmd) {
		return nil
	}
	t := &liveTee{Writer: cmd.OutOrStdout(), dir: liveDir}
	cmd.SetOut(t)
	return t
}

// watchable is the context key of an in-process run that no page shows: one
// drsh mcp started, which drsh serve is to watch as it does a harness's.
type watchable struct{}

func isWatchable(cmd *cobra.Command) bool {
	on, _ := cmd.Context().Value(watchable{}).(bool)
	return on
}

// servedRun is whether cmd is a run drsh serve or drsh mcp executes in-process.
func servedRun(cmd *cobra.Command) bool {
	ctx := cmd.Context()
	if ctx == nil {
		return false
	}
	p, ok := ctx.Value(topLevel{}).(*process)
	return ok && p == nil
}

// startLive registers the run in the spool when live_runs is on and cmd's
// stdout is a liveTee, once its question and reports folder are known and
// before its first event. A spool that cannot be written is said on stderr
// and the run goes on without it.
func startLive(cmd *cobra.Command, d Deps, question, reports string) {
	t, ok := cmd.OutOrStdout().(*liveTee)
	if !ok || !d.Config.LiveRuns {
		return
	}
	dir, err := t.dir()
	if err == nil {
		var s *live.Spool
		if s, err = live.Start(dir, live.Manifest{Question: question, Reports: reports}); err == nil {
			t.mu.Lock()
			t.spool = s
			t.mu.Unlock()
			return
		}
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "live_runs: not watchable from drsh serve: %v\n", err)
}

// webLiveDir is the spool serve watches, "" when live_runs is off. Read
// once, at start: turning it on takes a restart of serve, as the banner's
// other settings do.
func webLiveDir(cfg config.Config, log io.Writer) string {
	if !cfg.LiveRuns {
		return ""
	}
	dir, err := liveDir()
	if err != nil {
		_, _ = fmt.Fprintf(log, "  live_runs: cannot watch runs: %v\n", err)
		return ""
	}
	return dir
}
