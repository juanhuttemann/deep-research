package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/openai/openai-go/v3"
)

// localServer is what a run has learned of a model server on the user's own
// machine or network. One can take a call and never start it: LM Studio did
// after a run's parallel calls, and each new request sent on top of the
// cancelled one waited longer, until its engine died. A hosted provider has
// other capacity to retry on, so none of this applies to one.
type localServer struct {
	mu sync.Mutex
	// alone is set once a call went unanswered: the run makes one model call
	// at a time from then on. several is whether it could make more before,
	// so that advice to lower the concurrency is not given to a run at 1.
	alone, several bool
	// stopped is set when a call gave up on the server and cleared when the
	// server sends anything. Until then no call is retried: every one left
	// in the run would sit through the same waits.
	stopped atomic.Bool
}

// unanswered is errSilent for an attempt that received none of the model's
// output, as opposed to a stream that went quiet partway.
type unanswered struct{ wait time.Duration }

func (e *unanswered) Error() string {
	return fmt.Sprintf("%v for %s", errSilent, roundDuration(e.wait))
}
func (e *unanswered) Unwrap() error { return errSilent }

// serverStopped is a call given up because a local server stopped answering.
type serverStopped struct {
	// silent is how long the last unanswered attempt waited, 0 when this
	// call had none and cause is all that is known of it.
	silent time.Duration
	cause  error
	// several is localServer.several.
	several bool
}

// hear records that the model's output has started: the server answers, and
// the call has its usual attempts again.
func (a *impl) hear(ctx context.Context, heard *atomic.Bool) {
	a.server.stopped.Store(false)
	if !heard.Swap(true) {
		setAttempts(ctx, a.retries+1)
	}
}

// hearKey carries, in a streamed call's context, what a wholeAnswer calls.
type hearKey struct{}

// wholeAnswer passes a body through and calls hear at its end if it is a JSON
// completion with some of the model's output. A server that ignores
// stream:true is silent until it has the whole answer, which the stream then
// reads as empty and callStreaming asks for again. The headers alone, or a
// completion with nothing in it, do not say that the model answered.
type wholeAnswer struct {
	io.ReadCloser
	body []byte
	hear func()
}

func (w *wholeAnswer) Read(p []byte) (int, error) {
	n, err := w.ReadCloser.Read(p)
	w.body = append(w.body, p[:n]...)
	if err == io.EOF && completionHasOutput(w.body) {
		w.hear()
	}
	return n, err
}

// hearWholeAnswer has a streamed call's response checked for a wholeAnswer,
// unless it is the stream that was asked for.
func hearWholeAnswer(ctx context.Context, resp *http.Response) {
	hear, ok := ctx.Value(hearKey{}).(func())
	if ok && !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body = &wholeAnswer{ReadCloser: resp.Body, hear: hear}
	}
}

// completionHasOutput is hasOutput for an unstreamed chat completion.
func completionHasOutput(body []byte) bool {
	var c struct {
		Choices []struct {
			Message struct {
				Content          string            `json:"content"`
				Refusal          string            `json:"refusal"`
				Reasoning        string            `json:"reasoning"`
				ReasoningContent string            `json:"reasoning_content"`
				ToolCalls        []json.RawMessage `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &c) != nil {
		return false
	}
	for _, choice := range c.Choices {
		m := choice.Message
		if len(m.ToolCalls) > 0 || !blank(m.Content, m.Refusal) || !blank(m.Reasoning, m.ReasoningContent) {
			return true
		}
	}
	return false
}

// withHearing is ctx with hear called for the output that goes past the
// response's updates: each piece of reasoning (reasoningKey), and a whole
// answer in place of a stream.
func withHearing(ctx context.Context, hear func()) context.Context {
	ctx = context.WithValue(ctx, hearKey{}, hear)
	think, ok := ctx.Value(reasoningKey{}).(func(string))
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, reasoningKey{}, func(s string) {
		if strings.TrimSpace(s) != "" {
			hear()
		}
		think(s)
	})
}

// hearOutput is stream with hear called for each update that carries some of
// the model's output.
func hearOutput(stream agent.ResponseStream, hear func()) agent.ResponseStream {
	return func(yield func(*agent.ResponseUpdate, error) bool) {
		for update, err := range stream {
			if err == nil && hasOutput(update) {
				hear()
			}
			if !yield(update, err) {
				return
			}
		}
	}
}

// hasOutput reports whether update carries any of the model's output. A
// role-only chunk does not: Pi's bridge sends one as soon as its upstream
// returns headers, and a server that then hung read as one that had answered.
// Nor does blank text, which the status line shows as waiting too (streamState).
func hasOutput(update *agent.ResponseUpdate) bool {
	for _, c := range update.Contents {
		switch c := c.(type) {
		case *message.TextContent:
			if strings.TrimSpace(c.Text) != "" {
				return true
			}
		case *message.UsageContent:
		default:
			return true
		}
	}
	// A tool call's pieces are content only once the call is whole.
	chunk, ok := update.RawRepresentation.(openai.ChatCompletionChunk)
	return ok && slices.ContainsFunc(chunk.Choices, func(c openai.ChatCompletionChunkChoice) bool {
		return len(c.Delta.ToolCalls) > 0
	})
}

func (e *serverStopped) Unwrap() error { return e.cause }

func (e *serverStopped) Error() string {
	why := e.cause.Error()
	if reason, ok := tools.DialFailure(e.cause); ok {
		why = reason
	}
	if e.silent > 0 {
		then := why
		why = "nothing for " + roundDuration(e.silent)
		if !errors.Is(e.cause, errSilent) {
			why += ", then: " + then
		}
	}
	fix := "reload the model or restart the server"
	if e.several {
		fix += ", then use --concurrency 1 (concurrency: 1 in config.yaml)"
	}
	return fmt.Sprintf("the local model server stopped answering (%s): %s;"+
		" if the model is only slow to start, raise model_call_timeout", why, fix)
}

// localOutcome is an attempt's error as the call should see it, a
// *serverStopped when a local server is given up on. It runs before the
// attempt's slot is released: the call admitted next must already find the
// run at one call at a time, and a queued retry must find the server stopped.
// heard is whether the attempt received any of the model's output.
func (a *impl) localOutcome(ctx context.Context, t *tries, out *agent.Response, heard bool, err error) error {
	if onFallbackTarget(ctx) {
		return err
	}
	if err == nil {
		if heard {
			return nil
		}
		return a.emptyAfterSilence(t, out)
	}
	if ctx.Err() != nil || !localEndpoint(a.contextEndpoint) {
		return err
	}
	t.cause = err
	if heard {
		t.silent = 0 // it answered, and failed partway
		return err
	}
	if a.explained(t, err) {
		return err
	}
	u, silent := errors.AsType[*unanswered](err)
	if silent {
		a.oneAtATime()
	}
	last := t.silent > 0 || a.server.stopped.Load() || silent && t.failed >= a.retries
	if silent {
		t.silent = u.wait
	}
	if !last {
		return err
	}
	a.server.stopped.Store(true)
	return a.stoppedError(t)
}

// errEmptyAnswer is a stream that ended cleanly with none of the model's
// output in it.
var errEmptyAnswer = errors.New("an empty answer")

// emptyAfterSilence is the error of a streamed attempt that ended cleanly with
// no output, or nil when callStreaming should ask again without streaming, as
// it does of any server. One that went silent has had its retry: that request
// would be one more, with retries of its own. A refusal or an answer cut off
// before any text is the model's, and answered reports it.
func (a *impl) emptyAfterSilence(t *tries, out *agent.Response) error {
	if out.FinishReason == "length" || out.FinishReason == "content_filter" {
		a.server.stopped.Store(false)
		return nil
	}
	if t.silent == 0 && !a.server.stopped.Load() {
		return nil
	}
	t.cause = errEmptyAnswer
	a.server.stopped.Store(true)
	return a.stoppedError(t)
}

// explained reports whether err already has a handling of its own that says
// more than a stopped server would: a 429, or an error no retry can help
// (finalError). Once the server went silent, a 429 or a refused connection is
// how it stopped instead: Pi reports an overloaded upstream as a 429, and
// requeueing it sent the server up to eight calls more. The limit still gets
// its cooldown, as outcome reads the 429 through *serverStopped.
func (a *impl) explained(t *tries, err error) bool {
	o, _ := outcome(err)
	if o == limit.RateLimited || unreachable(err) {
		return t.silent == 0 && !a.server.stopped.Load()
	}
	return a.finalError(err) != nil
}

func (a *impl) stoppedError(t *tries) error {
	a.server.mu.Lock()
	defer a.server.mu.Unlock()
	return &serverStopped{silent: t.silent, cause: t.cause, several: a.server.several}
}

// oneAtATime keeps the rest of the run at one model call at a time. It is not
// a rate limit: nothing is saved for the next run.
func (a *impl) oneAtATime() {
	a.server.mu.Lock()
	defer a.server.mu.Unlock()
	if a.server.alone {
		return
	}
	a.server.alone, a.server.several = true, true
	if a.limits.model != nil {
		a.server.several = a.limits.model.Stats().Ceiling > 1
		a.limits.model.Lower(1)
	}
}

// wentAlone reports whether an unanswered call brought the run down to one
// model call at a time.
func (a *impl) wentAlone() bool {
	a.server.mu.Lock()
	defer a.server.mu.Unlock()
	return a.server.alone && a.server.several
}

// refuseAdmitted is why an attempt that was just admitted should not be sent,
// or nil. Both reasons can arise while it was queued: calls queued for the
// limit all passed callWith's check before the one ahead of them crossed the
// cap, and a retry was planned before another call found the server stopped.
func (a *impl) refuseAdmitted(ctx context.Context, t *tries) error {
	if capped := a.overBudget(); capped != nil {
		return capped
	}
	if !onFallbackTarget(ctx) && t.n > 0 && t.cause != nil && a.server.stopped.Load() {
		return a.stoppedError(t)
	}
	return nil
}
