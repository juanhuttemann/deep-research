package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The states of a call the Driver tracks. The agent reports the ones it can
// see; done and failed are the Driver's, which reads the answer.
const (
	CallWaiting  = "waiting"  // nothing received yet
	CallThinking = "thinking" // reasoning, no answer text yet
	CallWriting  = "writing"  // the answer is arriving
	CallStalled  = "stalled"  // it was arriving, and has stopped
	CallRetrying = "retrying" // Attempt is about to start
	CallDone     = "done"
	CallFailed   = "failed"
)

// CallState is how one of a phase's parallel calls is doing. The calls used
// to have only the status line, one for all of them: each took it in turn
// every second, which read as one call starting over.
type CallState struct {
	State string `json:"state"`
	// Attempt counts from 1, of at most Attempts.
	Attempt  int `json:"attempt,omitempty"`
	Attempts int `json:"attempts,omitempty"`
	// Judged is how many of the Asked statements are judged: an estimate,
	// counted in the partial answer, until the call is done.
	Judged int `json:"judged,omitempty"`
	Asked  int `json:"asked,omitempty"`
	// Seconds is how long the state's clock had run when it was sent: since
	// the attempt started, or for a stalled call since its last output. A
	// state is sent when it changes, and a view runs the clock on from there.
	Seconds int `json:"seconds,omitempty"`
}

// askedKey carries how many statements WithAsked's call judges.
type askedKey struct{}

// WithAsked has the calls made under ctx, one of a phase's several at once,
// report their state (SetCalls): n is how many statements it was given.
func WithAsked(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, askedKey{}, n)
}

func askedOf(ctx context.Context) int {
	n, _ := ctx.Value(askedKey{}).(int)
	return n
}

// attemptsKey carries how many attempts a call has, which a local server that
// sends nothing lowers midway (beforeRetry).
type attemptsKey struct{}

func withAttempts(ctx context.Context, n int) context.Context {
	v := new(atomic.Int64)
	v.Store(int64(n))
	return context.WithValue(ctx, attemptsKey{}, v)
}

func setAttempts(ctx context.Context, n int) {
	if v, ok := ctx.Value(attemptsKey{}).(*atomic.Int64); ok {
		v.Store(int64(n))
	}
}

func attemptsOf(ctx context.Context, fallback int) int {
	if v, ok := ctx.Value(attemptsKey{}).(*atomic.Int64); ok {
		return int(v.Load())
	}
	return fallback
}

// callState reports s for ctx's call, when it is one that is tracked.
func (a *impl) callState(ctx context.Context, s CallState) {
	asked := askedOf(ctx)
	if asked == 0 || a.callf == nil {
		return
	}
	s.Asked, s.Attempts = asked, attemptsOf(ctx, a.retries+1)
	a.callf(partOf(ctx), s)
}

// newCallTracker turns an attempt's partial answers into its call's states,
// each sent once, when it starts or its count moves. Like the status line's
// reporter it is also called from a ticker while nothing arrives, which is
// how a stall is noticed.
func newCallTracker(attempt, asked int, unit progressUnit, now func() time.Time, send func(CallState)) streamProgress {
	var (
		mu               sync.Mutex
		start            = now()
		grown, counted   time.Time
		size, judged     int
		sent             CallState
		sentOne, scanned bool
	)
	return func(partial, thinking string) {
		mu.Lock()
		defer mu.Unlock()
		t := now()
		if n := len(partial) + len(thinking); n > size {
			size, grown = n, t
		}
		s := CallState{State: streamState(partial, thinking), Attempt: attempt}
		if s.State == CallWriting {
			// unit scans the whole answer so far, and this runs per token.
			if !scanned || t.Sub(counted) >= progressInterval {
				// A count of keys in the partial answer: a model that judges a
				// statement twice goes past what it was asked.
				n, _ := unit(partial)
				judged = min(n, asked)
				scanned, counted = true, t
			}
			s.Judged = judged
		}
		since := start
		if s.State != CallWaiting && t.Sub(grown) >= stallAfter {
			s.State, since = CallStalled, grown
		}
		if sentOne && s == sent {
			return
		}
		sent, sentOne = s, true
		s.Seconds = int(t.Sub(since).Seconds())
		send(s)
	}
}

// streamState is the state of a stream that has received this much.
func streamState(partial, thinking string) string {
	switch {
	case blank(partial, thinking):
		return CallWaiting
	case strings.TrimSpace(partial) == "":
		return CallThinking
	default:
		return CallWriting
	}
}
