package ui

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// reportReserve is the share of each cap and of the run's time kept for the
// report: past it the steps a run can do without are skipped. The planned
// searches, the analysis and the first fact-check may still use it, as there
// is nothing to report without them.
const reportReserve = 0.15

// minReportTime is the least time kept, as 15% of a short run is less than a
// report takes to write; never more than half the run.
const minReportTime = 2 * time.Minute

// errReserved is why a step was cut short: the time left is the report's.
var errReserved = errors.New("the time left is kept for the report")

// reportTime is the time kept for the report of a run given total.
func reportTime(total time.Duration) time.Duration {
	return min(max(time.Duration(float64(total)*reportReserve), minReportTime), total/2)
}

// reserved is why an optional step may not start, "" when it may.
func (d *Driver) reserved(ctx context.Context) string {
	for _, l := range d.runway(ctx) {
		if l.left <= l.reserve {
			return fmt.Sprintf("%.0f%% of %s is left, kept for the report", l.left*100, l.name)
		}
	}
	return ""
}

// untilReserve is ctx ending when the time kept for the report starts.
func (d *Driver) untilReserve(ctx context.Context) (context.Context, context.CancelFunc) {
	end, total, ok := d.timeLimit(ctx)
	if !ok {
		return context.WithCancel(ctx)
	}
	return context.WithDeadlineCause(ctx, end.Add(-reportTime(total)), errReserved)
}

// optional starts what, a step the run can do without, in phase. ok is false
// when what is left is the report's, and the run says so. The step runs under
// the context returned, and done ends it, saying when the reserve cut it
// short.
func (d *Driver) optional(ctx context.Context, phase, what string) (octx context.Context, done func(), ok bool) {
	if why := d.reserved(ctx); why != "" {
		d.emit(Event{Type: Info, Phase: phase, Detail: what + " skipped: " + why})
		return ctx, func() {}, false
	}
	octx, cancel := d.untilReserve(ctx)
	return octx, func() {
		if ctx.Err() == nil && cutForReport(octx) {
			d.emit(Event{Type: Info, Phase: phase, Detail: what + " cut short: " + errReserved.Error()})
		}
		cancel()
	}, true
}

// cutForReport reports whether ctx ended for the report's sake: what failed
// under it says nothing of the search engine or the model.
func cutForReport(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errReserved)
}
