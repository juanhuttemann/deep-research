package cli

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// priorLimit is how many runs of each kind the plan's review looks
// through: the run's own checkpoint, or one another run holds, can come
// first and is passed over.
const priorLimit = 5

// sessionKey marks a run started from the interactive session, where
// /resume opens an earlier run; a -p run is told the command instead.
type sessionKey struct{}

func withSession(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionKey{}, true)
}

func inSession(ctx context.Context) bool {
	on, _ := ctx.Value(sessionKey{}).(bool)
	return on
}

// priorRun is ui.Options.PriorRun: the newest earlier run of the question in
// the reports directory or, with none, the closest related one, for the
// plan's review to name. ui asks only when it draws the review, so a
// headless run never reads the directory for it. own is the run's own
// checkpoint, which is no earlier run.
func priorRun(ctx context.Context, reports string, own func() string) func(question string) (ui.PriorRun, bool) {
	return func(question string) (ui.PriorRun, bool) {
		base := kb.Base{Root: reports, Decode: decodeRun, Head: readHead}
		res, err := base.Check(ctx, question, priorLimit)
		if err != nil || res == nil {
			return ui.PriorRun{}, false
		}
		skip := func(r kb.Asked) bool { return notEarlier(reports, r, own()) }
		for _, r := range res.Runs {
			if !skip(r) {
				return toPrior(ctx, reports, r, false, res.Total), true
			}
		}
		for _, r := range res.Related {
			if !skip(r) {
				return toPrior(ctx, reports, r, true, 0), true
			}
		}
		return ui.PriorRun{}, false
	}
}

// notEarlier reports whether r is a checkpoint of a run still going: this
// one's, or another's that holds its lock.
func notEarlier(reports string, r kb.Asked, own string) bool {
	if r.State != kb.StateStopped {
		return false
	}
	path := filepath.Join(reports, filepath.FromSlash(r.Path))
	if own != "" && sameFile(path, own) {
		return true
	}
	return replay.CheckpointLocked(path)
}

func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

func toPrior(ctx context.Context, reports string, r kb.Asked, related bool, runs int) ui.PriorRun {
	p := ui.PriorRun{Related: related, Title: r.Question, Stopped: r.State == kb.StateStopped,
		Model: cmpPtr(r.Model, ""), Quality: askedQuality(r), Runs: runs, Open: openHint(ctx, reports, r)}
	if r.Title != nil {
		p.Title = cmp.Or(*r.Title, r.Question)
	}
	if r.RunDate != nil {
		p.At = *r.RunDate
	}
	return p
}

// openHint says how to open r from where the run was started: /resume in
// the session, which lists the reports directory's own runs, saved flat or
// in their folder; a command for a -p run.
func openHint(ctx context.Context, reports string, r kb.Asked) string {
	topLevel := !strings.Contains(r.Path, "/") || (strings.Count(r.Path, "/") == 1 && ui.InRunDir(filepath.FromSlash(r.Path)))
	stopped := r.State == kb.StateStopped
	switch {
	case inSession(ctx) && topLevel && stopped:
		return "Esc, then /resume to continue it"
	case inSession(ctx) && topLevel:
		return "Esc, then /resume to open it"
	case inSession(ctx):
		return ""
	case stopped:
		return "Esc, then drsh --resume " + filepath.Join(reports, filepath.FromSlash(r.Path)) + " continues it"
	}
	return "Esc, then drsh ask " + filepath.Join(reports, filepath.FromSlash(r.Path)) + " opens it"
}
