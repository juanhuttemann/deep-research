package ui

import (
	"encoding/json"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// EventType enumerates the kinds of lifecycle events the research driver
// emits. The UI renderer and the headless JSONL sink both consume them.
type EventType string

const (
	// Phase marks a high-level pipeline phase (plan, research, analyze,
	// fact-check, summarize, report).
	Phase EventType = "phase"
	// Search is a fresh search query issued by a sub-agent.
	Search EventType = "search"
	// Read is a page fetch beginning; its Verify says how it went. A page
	// fetched past its branch's budget is never verified.
	Read EventType = "read"
	// Verify reports the quality/availability of a specific URL.
	Verify EventType = "verify"
	// Citation records a distinct verified source added to the context store.
	Citation EventType = "citation"
	// Token updates the running token/cost tally.
	Token EventType = "token"
	// SubAgent toggles the state of a research sub-agent node.
	SubAgent EventType = "subagent"
	// Report marks completion of the final report.
	Report EventType = "report"
	// Info is a non-fatal progress line — which model is being asked, that a
	// call is being retried, how many results a search returned. It is its own
	// type because routing these through Error rendered ordinary progress with
	// the failure glyph and logged a healthy run as a stream of errors.
	Info EventType = "info"
	// Error surfaces a fatal or non-fatal failure.
	Error EventType = "error"
	// Thinking is a streamed call's reasoning: Detail holds what arrived
	// since the last one, so the events of a call joined are its whole
	// reasoning, and Status is "start" on a call's first. Part names the call
	// when a phase runs as several at once. The transient status carries
	// only the latest of it, a window too short to follow.
	Thinking EventType = "thinking"
	// Call is the state of one of a phase's parallel calls, named by Part.
	// The first ones list the calls in order; after that one is sent when a
	// call's state or count changes. Only the fact-check has several.
	Call EventType = "call"
	// PlanReady carries the plan the driver is about to run, whole: what was
	// confirmed in the brief, or handed in with --plan. A caller can keep it,
	// edit it and hand it back.
	PlanReady EventType = "plan"
	// ClarifyReady carries the questions a --clarify-only run asked, none
	// for a clear question; the caller answers them with --answers.
	ClarifyReady EventType = "clarify"
	// PlanCost carries what a --plan-only or --refine step took when it
	// ended with no plan (failed or stopped), the cost it was handed
	// included: the calls were billed all the same, so the caller keeps it
	// on the plan it still has (a refine's), for the run to count.
	PlanCost EventType = "cost"
	// SourceCheck is the preflight's finding for one domain of a --domains
	// list, sent before planning. Check carries it whole.
	SourceCheck EventType = "source"
	// Done is the last line of every --jsonl run, sent once the report files
	// and the history record are written. Status is complete, incomplete,
	// failed or cancelled; Detail is the error; Artifacts are the files. A
	// caller watching the stream learns the outcome from it instead of
	// scraping stderr or guessing filenames, and a stream that ends without
	// one means the process was killed.
	Done EventType = "done"
	// Throttle is a change of the run's limit on model calls or searches
	// at once: lowered by a 429, recovered, or started below its ceiling
	// from a limit an earlier run learned. Detail is the line both
	// surfaces show; Throttle carries the change.
	Throttle EventType = "throttle"
)

// Event is a single, self-describing signal emitted by the driver. Every
// field is optional; consumers key off Type and Phase.
type Event struct {
	Type EventType `json:"type"`
	Time time.Time `json:"time"`

	// High-level phase name, e.g. "Research".
	Phase string `json:"phase,omitempty"`
	// Revisit is how a page the reader chose to revisit went, on the Info
	// event that says so.
	Revisit *RevisitOutcome `json:"revisit,omitempty"`
	// Detail is a free-text status line attached to the phase.
	Detail string `json:"detail,omitempty"`

	// Search / Read.
	Query string `json:"query,omitempty"`
	// Terms are what the search's results were judged against: a run whose
	// sources were all rejected as off-topic can only be explained by them.
	Terms  []string `json:"terms,omitempty"`
	URL    string   `json:"url,omitempty"`
	Domain string   `json:"domain,omitempty"`
	// SourceTitle / SourceURL identify the source a citation refers to.
	SourceTitle string `json:"source_title,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`

	// Verify: status is one of ok / degraded / dropped; Code carries the
	// HTTP status or failure reason behind a degraded or dropped source. On
	// an Info event Code names a notice a surface shows apart from the log
	// (PlanGrown).
	Status string `json:"status,omitempty"`
	Code   string `json:"code,omitempty"`
	// Fetch is how the page's own read went when Status says something else of
	// it, such as offtopic or unused (Verify only). It is for the saved
	// timeline: no surface shows it.
	Fetch string `json:"-"`
	// FetchCode is agent.SourceSignal's (Verify only), saved as Fetch is.
	FetchCode string `json:"-"`
	// Coverage is how much of a paper was read (Verify only), as
	// agent.Paper's.
	Coverage string `json:"coverage,omitempty"`

	// Token / Citation running totals.
	Tokens  int `json:"tokens,omitempty"`
	Sources int `json:"sources,omitempty"`
	// CostUSD is the run's estimated cost so far in US dollars (Token and
	// Report only); absent when nothing it used has a known price.
	// SearchCostUSD is the part paid searches and page reads cost.
	CostUSD       float64 `json:"cost_usd,omitempty"`
	SearchCostUSD float64 `json:"search_cost_usd,omitempty"`

	// SubAgent node identity/state.
	SubID    string `json:"sub_id,omitempty"`
	SubName  string `json:"sub_name,omitempty"`
	SubState string `json:"sub_state,omitempty"` // running | queued | done | error
	Progress int    `json:"progress,omitempty"`
	// Line is the latest status line shown under a sub-agent node.
	Line string `json:"line,omitempty"`
	// Part names the call a Thinking event's reasoning, or a Call event,
	// belongs to when a phase runs as several at once, such as "claims c1-c7"
	// of the fact-check.
	Part string `json:"part,omitempty"`
	// Call is the call's state (Call only).
	Call *agent.CallState `json:"call,omitempty"`
	// Transient marks progress that replaces the previous status rather than
	// adding to the history. The live frame shows only the latest; JSONL and
	// the exported timeline keep every one.
	Transient bool `json:"transient,omitempty"`
	// Artifacts are the report files a finished run wrote (Done only).
	Artifacts []string `json:"artifacts,omitempty"`
	// Checkpoint is the file --resume continues the run from, when a
	// cancelled, failed or incomplete run left one (Done only). A caller
	// had to glob the reports directory for *.partial.json, and could not
	// tell a stale one from this run's.
	Checkpoint string `json:"checkpoint,omitempty"`
	// Answers is the file a run whose plan step failed saved the reader's
	// answers to, the input --answers reads back (Done only).
	Answers string `json:"answers,omitempty"`
	// Plan is the plan about to run (PlanReady only).
	Plan *Plan `json:"plan,omitempty"`
	// Questions are a clarify event's; a clear question sends an empty
	// list, so that a caller can tell it from a run that never asked.
	Questions *[]Question `json:"questions,omitempty"`
	// Cost is what asking the questions took (clarify), or what a plan step
	// that made no plan took (cost): the caller hands it back, with the
	// answers in --answers or on the plan it keeps, for the run's Plan stage.
	Cost *agent.StageStats `json:"cost,omitempty"`
	// Check is one domain's preflight result (SourceCheck only).
	Check *agent.DomainCheck `json:"check,omitempty"`
	// Throttle is the limit's change (Throttle only).
	Throttle *agent.Throttle `json:"throttle,omitempty"`
	// recount marks a Sources that may be lower than the one before: two
	// sources were found to be one. Every other lower count is a late one.
	recount bool
}

func (e Event) withTime() Event {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	return e
}

// Sink consumes events. The renderer and the JSONL logger both implement it.
type Sink interface {
	Emit(Event)
}

// MultiSink fans a single event out to every registered sink and always
// appends the event to its own in-memory timeline for later export. Emit is
// safe for concurrent use: the driver fans sub-agents out in parallel and each
// may emit simultaneously, so the mutex keeps every sink and the timeline
// consistent one event at a time.
type MultiSink struct {
	mu       sync.Mutex
	Sinks    []Sink
	Timeline []Event
	// tokens and cost are the highest totals sent so far.
	tokens int
	cost   float64
	// searchCost is the part of cost that paid searches cost.
	searchCost float64
	// sources is the latest count of sources sent.
	sources int
}

func (m *MultiSink) Emit(e Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e = e.withTime()
	// The total only grows. A sub-agent reads it before its event gets here,
	// and one that another's newer total overtook took the count back.
	if e.Tokens > 0 {
		m.tokens = max(m.tokens, e.Tokens)
		e.Tokens = m.tokens
	}
	// So does the count of sources, but for a merge that made two of them one.
	if e.Sources > 0 {
		if !e.recount {
			e.Sources = max(m.sources, e.Sources)
		}
		m.sources = e.Sources
	}
	if e.CostUSD > 0 {
		m.cost = max(m.cost, e.CostUSD)
		e.CostUSD = m.cost
		m.searchCost = max(m.searchCost, e.SearchCostUSD)
		e.SearchCostUSD = m.searchCost
	}
	m.Timeline = append(m.Timeline, e)
	for _, s := range m.Sinks {
		if s == nil {
			continue
		}
		s.Emit(e)
	}
}

// TimelineSnapshot returns a copy of the recorded timeline taken under the
// lock. Exports run while another goroutine can still emit, and
// ranging over the live slice from another goroutine is a data race.
func (m *MultiSink) TimelineSnapshot() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.Timeline)
}

// JSONL writes one compact JSON object per event. It is used for headless /
// CI integration where structured streaming is preferred over a TUI.
type JSONL struct {
	W io.Writer
}

func (j JSONL) Emit(e Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	_, _ = j.W.Write(b)
	_, _ = io.WriteString(j.W, "\n")
}
