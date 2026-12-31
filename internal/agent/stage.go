package agent

import (
	"context"
	"errors"
	"slices"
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
	ModelCalls int64 `json:"model_calls"`
	Attempts   int64 `json:"attempts"`
	Retries    int64 `json:"retries"`
	// RateLimited are the 429s the provider answered.
	RateLimited int64 `json:"rate_limited"`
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
	// CostUSD is the stage's estimated cost, each attempt priced by the
	// transport that served it; absent when none was priced. A plan's cost
	// hands it on to the run made from the plan, which counts it as spent.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// SearchCostUSD is the part of CostUSD that the stage's PaidSearches and
	// PaidPages cost; absent for a stage with none.
	SearchCostUSD float64 `json:"search_cost_usd,omitempty"`
	PaidSearches  int64   `json:"paid_searches,omitempty"`
	PaidPages     int64   `json:"paid_pages,omitempty"`
	// Models are the models that answered the stage's calls, in the order
	// they first did: provider:model for a phase model or a backup, the ID
	// alone for the main model. Only a run with phase models has them.
	Models []string `json:"models,omitempty"`
	// Searches are the search engine's queries; SearchRateLimited its 429s
	// and SearchQueuedMS the time they waited for the search limit.
	Searches          int64 `json:"searches"`
	SearchRateLimited int64 `json:"search_rate_limited"`
	SearchQueuedMS    int64 `json:"search_queued_ms"`
	// LimitMin and LimitMax are the lowest and highest model limit a call
	// of the stage was admitted under; absent for a run with no limit.
	LimitMin int64 `json:"limit_min,omitempty"`
	LimitMax int64 `json:"limit_max,omitempty"`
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
	// carried is the work done before the stage began (Carry), kept apart
	// and added only in Stats: what this process records counts from zero.
	carried StageStats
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

// Carry adds c to the stage: work of the same stage done before it began,
// in another process, such as the planning a reviewed plan was handed
// over with. Its wall time is c's own, so the reader's time between the
// two is not counted.
func (s *Stage) Carry(c StageStats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.carried = s.carried.Plus(c)
}

// Plus is s and o added together, s's name kept: counts and times summed,
// the limit's range widened to cover both. A sum past MaxCount stays at
// it: stats handed in are input, and wrapped negative they made the next
// step refuse the plan this one wrote.
func (s StageStats) Plus(o StageStats) StageStats {
	out := s
	out.WallMS = sat(s.WallMS, o.WallMS)
	out.ModelCalls = sat(s.ModelCalls, o.ModelCalls)
	out.Attempts = sat(s.Attempts, o.Attempts)
	out.Retries = sat(s.Retries, o.Retries)
	out.RateLimited = sat(s.RateLimited, o.RateLimited)
	out.QueuedMS = sat(s.QueuedMS, o.QueuedMS)
	out.CallMS = sat(s.CallMS, o.CallMS)
	out.InputTokens = sat(s.InputTokens, o.InputTokens)
	out.OutputTokens = sat(s.OutputTokens, o.OutputTokens)
	out.WastedTokens = sat(s.WastedTokens, o.WastedTokens)
	out.CostUSD = s.CostUSD + o.CostUSD
	out.SearchCostUSD = s.SearchCostUSD + o.SearchCostUSD
	out.PaidSearches = sat(s.PaidSearches, o.PaidSearches)
	out.PaidPages = sat(s.PaidPages, o.PaidPages)
	out.Searches = sat(s.Searches, o.Searches)
	out.SearchRateLimited = sat(s.SearchRateLimited, o.SearchRateLimited)
	out.SearchQueuedMS = sat(s.SearchQueuedMS, o.SearchQueuedMS)
	out.Models = union(s.Models, o.Models)
	out.ReasoningTokens = satPtr(s.ReasoningTokens, o.ReasoningTokens)
	out.CachedTokens = satPtr(s.CachedTokens, o.CachedTokens)
	if o.LimitMin > 0 && (out.LimitMin == 0 || o.LimitMin < out.LimitMin) {
		out.LimitMin = o.LimitMin
	}
	out.LimitMax = max(out.LimitMax, o.LimitMax)
	out.LimitMin, out.LimitMax = min(out.LimitMin, MaxCount), min(out.LimitMax, MaxCount)
	return out
}

// union is a and what b adds to it, sharing memory with neither: stats are
// copied by value and added to while others read them.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, m := range b {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// MaxCount is the largest count or time a stage holds: 2^53-1, the largest
// integer a JSON reader in JavaScript (the serve page, Pi) keeps exact.
// Larger, a plan's cost came back rounded up from them, past int64, and
// drsh refused the plan it had written.
const MaxCount = 1<<53 - 1

// sat is a+b for counts that are never negative, held at MaxCount rather
// than wrapping or growing past what the integrations read exactly. A
// negative one (a provider's nonsense usage) counts as none.
func sat(a, b int64) int64 {
	return min(min(max(a, 0), MaxCount)+min(max(b, 0), MaxCount), MaxCount)
}

// satPtr adds the optional counts a and b, nil when neither was reported.
func satPtr(a, b *int64) *int64 {
	if a == nil && b == nil {
		return nil
	}
	var x, y int64
	if a != nil {
		x = *a
	}
	if b != nil {
		y = *b
	}
	v := sat(x, y)
	return &v
}

// Check refuses stats no stage could record: a negative count or time.
// Stats handed in with a plan are input, read as any input is.
func (s StageStats) Check() error {
	for _, n := range []int64{s.WallMS, s.ModelCalls, s.Attempts, s.Retries, s.RateLimited,
		s.QueuedMS, s.CallMS, s.InputTokens, s.OutputTokens, s.WastedTokens, s.Searches,
		s.SearchRateLimited, s.SearchQueuedMS, s.PaidSearches, s.PaidPages, s.LimitMin, s.LimitMax} {
		if n < 0 {
			return errors.New("a stage's counts and times are never negative")
		}
	}
	for _, p := range []*int64{s.ReasoningTokens, s.CachedTokens} {
		if p != nil && *p < 0 {
			return errors.New("a stage's counts and times are never negative")
		}
	}
	return nil
}

// Stats is what the stage recorded, with what it carried (Carry).
func (s *Stage) Stats() StageStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s.Plus(s.carried)
}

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
	stageOf(ctx).update(func(st *StageStats) { st.WallMS = sat(st.WallMS, d.Milliseconds()) })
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
		*st = st.Plus(StageStats{Searches: 1, SearchQueuedMS: queued.Milliseconds(), SearchRateLimited: int64(rateLimited)})
	})
}

// paid records one paid request, a search or a page read, that cost usd.
func (s *Stage) paid(c tools.PaidCall, usd float64) {
	s.update(func(st *StageStats) {
		*st = st.Plus(StageStats{CostUSD: usd, SearchCostUSD: usd, PaidSearches: b2i(!c.Page), PaidPages: b2i(c.Page)})
	})
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// SearchWaited records a wait for the search limit that ended before the
// search was admitted: time queued, no search (tools.SearchObserver).
func (s *Stage) SearchWaited(queued time.Duration) {
	s.update(func(st *StageStats) { st.SearchQueuedMS = sat(st.SearchQueuedMS, queued.Milliseconds()) })
}

// attemptRecord is one attempt at a model call, as a stage keeps it.
type attemptRecord struct {
	first, rateLimited, failed bool
	queued, took               time.Duration
	// limits are the model limit's values around the attempt: before it
	// queued, when admitted, after its outcome.
	limits                     []int
	in, out, reasoning, cached int64
	// costUSD is what the attempt cost, 0 when unpriced.
	costUSD float64
	// model is what answered it, when the run records that (answeredBy).
	model string
}

// queuedOnly records a wait for the model limit that ended in no attempt
// (the call was cancelled while queued).
func (s *Stage) queuedOnly(d time.Duration) {
	s.update(func(st *StageStats) { st.QueuedMS = sat(st.QueuedMS, d.Milliseconds()) })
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

// addBill adds n tokens to a call's running bill (withBill), held at
// MaxCount as every count is: the bill is later counted as waste, and
// wrapped negative it took waste back instead.
func addBill(b *atomic.Int64, n int64) {
	for {
		old := b.Load()
		if b.CompareAndSwap(old, sat(old, n)) {
			return
		}
	}
}

// discard counts n billed tokens of an answer that was thrown away (cut off
// or declined) as waste; a negative n takes back one that was kept. It
// returns the waste it added, which is less than n when the count was
// held at MaxCount: a take-back of all n then erased waste recorded
// before it.
func (s *Stage) discard(n int64) (added int64) {
	s.update(func(st *StageStats) {
		if n > 0 {
			was := st.WastedTokens
			st.WastedTokens = sat(st.WastedTokens, n)
			added = st.WastedTokens - was
		} else {
			st.WastedTokens = max(st.WastedTokens+n, 0)
		}
	})
	return added
}

// attempt adds one attempt at a model call, every count held at MaxCount
// (Plus): a provider's usage is input, and a sum wrapped negative made the
// next step refuse the plan this one wrote.
func (s *Stage) attempt(r attemptRecord) {
	s.update(func(st *StageStats) { *st = st.Plus(r.stats()) })
}

// stats is the attempt as a stage's counts.
func (r attemptRecord) stats() StageStats {
	d := StageStats{Attempts: 1, QueuedMS: r.queued.Milliseconds(), CallMS: r.took.Milliseconds(),
		InputTokens: r.in, OutputTokens: r.out, CostUSD: r.costUSD}
	if r.model != "" {
		d.Models = []string{r.model}
	}
	if r.first {
		d.ModelCalls = 1
	} else {
		d.Retries = 1
	}
	if r.rateLimited {
		d.RateLimited = 1
	}
	if r.failed {
		d.WastedTokens = sat(r.in, r.out)
	}
	if r.reasoning > 0 {
		d.ReasoningTokens = &r.reasoning
	}
	if r.cached > 0 {
		d.CachedTokens = &r.cached
	}
	for _, n := range r.limits {
		l := int64(n)
		if l <= 0 {
			continue
		}
		if d.LimitMin == 0 || l < d.LimitMin {
			d.LimitMin = l
		}
		d.LimitMax = max(d.LimitMax, l)
	}
	return d
}
