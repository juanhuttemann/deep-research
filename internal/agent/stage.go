package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// StageStats is what one stage of a run cost: its time, its model calls and
// their tokens, and its searches. The work a run does comes from its plan;
// what concurrency changes is how long each stage takes, how long its calls
// wait, and how many attempts fail and are paid for again, which is what
// these record.
type StageStats struct {
	// Name is the stage: Plan, Research, Follow-ups, Revisits, Analyze,
	// Fact-Check, Revise, Summarize or Answer.
	Name   string `json:"name"`
	WallMS int64  `json:"wall_ms"`
	// ModelCalls are the calls made; Attempts every try at one, and
	// Retries the tries after the first.
	ModelCalls int `json:"model_calls"`
	Attempts   int `json:"attempts"`
	Retries    int `json:"retries"`
	// RateLimited are the 429s the provider answered.
	RateLimited int `json:"rate_limited"`
	// QueuedMS is the time calls waited for the model limit or its
	// cooldown, summed over calls; CallMS the time in attempts.
	QueuedMS int64 `json:"queued_ms"`
	CallMS   int64 `json:"call_ms"`
	// InputTokens and OutputTokens are every token billed, wasted ones
	// included.
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// ReasoningTokens and CachedTokens are absent when the provider
	// reported none.
	ReasoningTokens *int64 `json:"reasoning_tokens,omitempty"`
	CachedTokens    *int64 `json:"cached_tokens,omitempty"`
	// WastedTokens are those of attempts that failed, retried or not.
	WastedTokens int64 `json:"wasted_tokens"`
	// Searches are the search engine's queries; SearchRateLimited its 429s
	// and SearchQueuedMS the time they waited for the search limit.
	Searches          int   `json:"searches"`
	SearchRateLimited int   `json:"search_rate_limited"`
	SearchQueuedMS    int64 `json:"search_queued_ms"`
	// LimitMin and LimitMax are the lowest and highest model limit a call
	// of the stage was admitted under; absent for a run with no limit.
	LimitMin int `json:"limit_min,omitempty"`
	LimitMax int `json:"limit_max,omitempty"`
}

// Stage records one stage while it runs. Calls running at once record into
// it together, so it is safe for concurrent use.
type Stage struct {
	mu    sync.Mutex
	s     StageStats
	began time.Time
	ended bool
	// idle is time inside the stage spent waiting for the reader, which
	// End leaves out of its wall time.
	idle time.Duration
}

// NewStage starts recording the stage name at now.
func NewStage(name string, now time.Time) *Stage {
	return &Stage{s: StageStats{Name: name}, began: now}
}

// End stops the stage's clock at now; a second End does nothing.
func (s *Stage) End(now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.ended = true
		s.s.WallMS = (now.Sub(s.began) - s.idle).Milliseconds()
	}
}

// Stats is what the stage recorded.
// IdleInStage leaves d out of the wall time of ctx's stage: the reader
// answering the clarifying questions, which the planning did not take.
func IdleInStage(ctx context.Context, d time.Duration) {
	if s := stageOf(ctx); s != nil {
		s.mu.Lock()
		s.idle += d
		s.mu.Unlock()
	}
}

// ExtendStage adds d to the wall time of ctx's stage, already ended: the
// brief's replanning is the Plan stage's work, done after it ended, and
// the time the reader spent on the brief around it is not.
func ExtendStage(ctx context.Context, d time.Duration) {
	stageOf(ctx).update(func(st *StageStats) { st.WallMS += d.Milliseconds() })
}

func (s *Stage) Stats() StageStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s
}

type stageKey struct{}

// WithStage has the model calls and searches made under ctx recorded into
// s. The Driver sets it, because it names the stages; the agent only
// reports into it.
func WithStage(ctx context.Context, s *Stage) context.Context {
	return tools.WithSearchObserver(context.WithValue(ctx, stageKey{}, s), s)
}

// StageName is the stage ctx records into, "" for none.
func StageName(ctx context.Context) string {
	if s := stageOf(ctx); s != nil {
		return s.Stats().Name
	}
	return ""
}

func stageOf(ctx context.Context) *Stage {
	s, _ := ctx.Value(stageKey{}).(*Stage)
	return s
}

func (s *Stage) update(f func(*StageStats)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.s)
}

// SearchDone records one search and the 429s it got (tools.SearchObserver).
func (s *Stage) SearchDone(queued time.Duration, rateLimited int) {
	s.update(func(st *StageStats) {
		st.Searches++
		st.SearchQueuedMS += queued.Milliseconds()
		st.SearchRateLimited += rateLimited
	})
}

// SearchWaited records a wait for the search limit that ended before the
// search was admitted: time queued, no search (tools.SearchObserver).
func (s *Stage) SearchWaited(queued time.Duration) {
	s.update(func(st *StageStats) { st.SearchQueuedMS += queued.Milliseconds() })
}

// attemptRecord is one attempt at a model call, as a stage keeps it.
type attemptRecord struct {
	first, rateLimited, failed bool
	queued, took               time.Duration
	// limits are the model limit's values around the attempt: before it
	// queued, when admitted, after its outcome.
	limits                     []int
	in, out, reasoning, cached int64
}

// queuedOnly records a wait for the model limit that ended in no attempt
// (the call was cancelled while queued).
func (s *Stage) queuedOnly(d time.Duration) {
	s.update(func(st *StageStats) { st.QueuedMS += d.Milliseconds() })
}

// billKey carries a call's running total of billed tokens, for a caller
// that may find the answer unusable after the attempt succeeded.
type billKey struct{}

// withBill is ctx with a fresh total of the billed tokens of the calls made
// under it.
func withBill(ctx context.Context) (context.Context, *atomic.Int64) {
	b := &atomic.Int64{}
	return context.WithValue(ctx, billKey{}, b), b
}

// Waste counts n billed tokens of an answer the caller could use nothing of
// as waste, in ctx's stage: a fact-check part whose every judgement was of
// an ID it was not asked about (FactCheckResult.Billed).
func Waste(ctx context.Context, n int64) {
	if n > 0 {
		stageOf(ctx).discard(n)
	}
}

// discard counts n billed tokens of an answer that was thrown away (cut off
// or declined) as waste; a negative n takes back one that was kept.
func (s *Stage) discard(n int64) {
	s.update(func(st *StageStats) { st.WastedTokens = max(st.WastedTokens+n, 0) })
}

func (s *Stage) attempt(r attemptRecord) {
	s.update(func(st *StageStats) {
		st.Attempts++
		if r.first {
			st.ModelCalls++
		} else {
			st.Retries++
		}
		if r.rateLimited {
			st.RateLimited++
		}
		st.QueuedMS += r.queued.Milliseconds()
		st.CallMS += r.took.Milliseconds()
		st.InputTokens += r.in
		st.OutputTokens += r.out
		if r.failed {
			st.WastedTokens += r.in + r.out
		}
		if r.reasoning > 0 {
			st.ReasoningTokens = addTo(st.ReasoningTokens, r.reasoning)
		}
		if r.cached > 0 {
			st.CachedTokens = addTo(st.CachedTokens, r.cached)
		}
		for _, l := range r.limits {
			if l <= 0 {
				continue
			}
			if st.LimitMin == 0 || l < st.LimitMin {
				st.LimitMin = l
			}
			st.LimitMax = max(st.LimitMax, l)
		}
	})
}

func addTo(p *int64, n int64) *int64 {
	v := n
	if p != nil {
		v += *p
	}
	return &v
}
