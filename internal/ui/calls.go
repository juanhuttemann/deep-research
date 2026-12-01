package ui

import (
	"fmt"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// callRow is one of a phase's parallel calls in the frame.
type callRow struct {
	part  string
	state agent.CallState
	// since is when the state's clock started.
	since time.Time
}

// applyCall keeps a call's row, in the order the calls were first named, so
// no row moves while the calls report.
func (r *Renderer) applyCall(e Event) {
	if e.Call == nil || e.Part == "" {
		return
	}
	row := callRow{e.Part, *e.Call, r.clock().Add(-time.Duration(e.Call.Seconds) * time.Second)}
	for i := range r.calls {
		if r.calls[i].part == e.Part {
			r.calls[i] = row
			return
		}
	}
	r.calls = append(r.calls, row)
}

// callLines are the calls' rows when room has one for each, and the one row
// that sums them up when it does not.
func (r *Renderer) callLines(room int) []string {
	if len(r.calls) == 0 || room < 1 {
		return nil
	}
	if room < len(r.calls) {
		return []string{"    " + r.T.dim(r.callSummary())}
	}
	col := 0
	for _, c := range r.calls {
		col = max(col, dispWidth(c.part))
	}
	col = min(col, r.nameColCap())
	out := make([]string, len(r.calls))
	for i, c := range r.calls {
		out[i] = fmt.Sprintf("    %s %s   %s", r.callMark(c.state.State), pad(c.part, col), r.T.dim(callText(c, r.clock())))
	}
	return out
}

func (r *Renderer) callMark(state string) string {
	switch state {
	case agent.CallDone:
		return r.T.green("✓")
	case agent.CallFailed:
		return r.T.red("✗")
	case agent.CallThinking, agent.CallWriting:
		return r.T.cyan("●")
	case agent.CallStalled, agent.CallRetrying:
		return r.T.yellow("○")
	default:
		return r.T.dim("○")
	}
}

// callText is what a call is doing: its attempt once it is not the first,
// and its clock or its count.
func callText(c callRow, now time.Time) string {
	s, clock := c.state, formatDuration(now.Sub(c.since))
	count := fmt.Sprintf("%d of %d judged", s.Judged, s.Asked)
	text := ""
	switch s.State {
	case agent.CallDone:
		return count
	case agent.CallFailed:
		return "failed, not checked"
	case agent.CallRetrying:
		return fmt.Sprintf("retrying, attempt %d of %d", s.Attempt, s.Attempts)
	case agent.CallThinking:
		text = "thinking " + clock
	case agent.CallWriting:
		text = "~" + count
	case agent.CallStalled:
		text = "no new output " + clock
		if s.Judged > 0 {
			text = "~" + count + " · " + text
		}
	default:
		text = "waiting " + clock
	}
	if s.Attempt > 1 {
		return fmt.Sprintf("attempt %d · %s", s.Attempt, text)
	}
	return text
}

// callSummary is the calls in one row, for a frame with no room for theirs:
// how many are running, and the one that has sent nothing for longest, which
// a count alone would hide.
func (r *Renderer) callSummary() string {
	running, silent := 0, -1
	for i, c := range r.calls {
		switch c.state.State {
		case agent.CallDone, agent.CallFailed:
			continue
		case agent.CallWaiting, agent.CallStalled:
			if silent < 0 || c.since.Before(r.calls[silent].since) {
				silent = i
			}
		}
		running++
	}
	s := fmt.Sprintf("%d of %d calls running", running, len(r.calls))
	if silent >= 0 {
		c := r.calls[silent]
		s += fmt.Sprintf(" · %s silent longest, %s", c.part, formatDuration(r.clock().Sub(c.since)))
	}
	return s
}
