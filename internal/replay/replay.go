// Package replay records the evidence a run gathered and serves it back, so
// the model phases (analyze, fact-check, summarize) can be run again on the
// same evidence.
//
// A live run searches the web and the planner writes a different plan each
// time, so two runs never see the same pages: a change to a prompt or a model
// could not be told apart from a change in what was found. A trace freezes the
// plan and every search result, and a replay spends model calls only on the
// phases under test.
package replay

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// Trace is one recorded run.
type Trace struct {
	Images   *agent.ImageSelection `json:"images,omitempty"`
	Version  int                   `json:"version"`
	Question string                `json:"question"`
	// Mode and Sources are the run's depth tier and per-sub-agent source
	// budget: a replay at another budget would cut the recorded results
	// differently and no longer see the same evidence.
	Mode    string `json:"mode"`
	Sources int    `json:"sources,omitempty"`
	Model   string `json:"model,omitempty"`
	// Offline holds what an offline replay (Offline) needs beside the phases'
	// answers, nil in a trace from before it was recorded.
	Offline *OfflineInfo     `json:"offline,omitempty"`
	Plan    []agent.SubTopic `json:"plan"`
	// NoFollowUps is the plan's: a resumed run that skipped the round would
	// otherwise ask for one the run it continues never made.
	NoFollowUps bool `json:"no_follow_ups,omitempty"`
	// ResolveConflicts is the plan's conflict round setting, "" for auto.
	ResolveConflicts string `json:"resolve_conflicts,omitempty"`
	// Academic is the plan's paper search setting, "" for auto.
	Academic string `json:"academic,omitempty"`
	// NoPapers is a run that treated no page as a paper, whatever Academic
	// says: web search was off, or on auto the engine was the user's own. A
	// replay does the same.
	NoPapers bool `json:"no_papers,omitempty"`
	// Instant is the plan's: a resumed or replayed instant run ends in the
	// one answer call, not the analysis and check it never made.
	Instant bool `json:"instant,omitempty"`
	// Scope is the planner's reading of the question, which the brief shows
	// beside the sub-topics; a resumed run's brief lost it.
	Scope string `json:"scope,omitempty"`
	// Title is the planner's headline for the report.
	Title string `json:"title,omitempty"`
	// Report is the shape the run's report was asked for. A replay re-writes
	// the report live, in this shape unless its flags give another.
	Report agent.ReportSpec `json:"report,omitzero"`
	// Questions and Clarifications are what the reader was asked before the
	// plan and answered: the reading the evidence was gathered for, which a
	// replay's analysis and report are given again.
	Questions      []agent.Question      `json:"questions,omitempty"`
	Clarifications []agent.Clarification `json:"clarifications,omitempty"`
	Searches       []Search              `json:"searches"`
	// Claims are how each sub-topic's claims of the pages it found went, in the
	// order it made them. nil in an older trace.
	Claims []Claim `json:"claims,omitempty"`
	// Pages holds each distinct page text once, keyed by URL. Searches return
	// the same page over and over (a vendor's pricing page came back from five
	// searches in one run), and storing it with every result made the page
	// text most of the file several times over.
	Pages map[string]string `json:"pages,omitempty"`
	// Domains is the run's --domains list, so a resumed run searches the same
	// sites. A replay searches nothing and ignores it.
	Domains []string `json:"domains,omitempty"`
	// Phases are each model phase's prompt and parsed output, in call order,
	// for comparing a replay against the run it came from.
	Phases []Phase `json:"phases"`
	// FollowUpRound are the follow-ups the round ran, as the Driver chose
	// them from the follow-up call's answer, which a replay serves in its
	// place. Rebuilt from the answer, a replay ran what the live round had
	// rejected (one in another language than the question) and lost a
	// search the round ran. A trace from before it has the answer alone,
	// and nil; a round that ran none is an empty list, not nil, or the
	// replay rebuilt it from the answer it had dropped everything from.
	FollowUpRound *[]agent.FollowUpQuery `json:"follow_up_round,omitempty"`
	// ConflictRound are the searches the conflict round ran, which a replay
	// runs again in place of asking a model for others the recorded run never
	// made; nil for a run with no such round.
	ConflictRound []agent.FollowUpQuery `json:"conflict_round,omitempty"`
	// Revisit are the pages the reader chose to read again: a resume reads
	// those it has no record of, and a replay serves the recorded reads.
	Revisit []agent.Revisit `json:"revisit,omitempty"`
	// Concurrency is the plan's chosen concurrency, which a resumed run
	// keeps unless given another; 0 for the configured value.
	Concurrency int `json:"concurrency,omitempty"`
	// Effort is the plan's chosen reasoning effort cap, which a resumed run
	// keeps unless given another; "" for auto (each phase's configured level).
	Effort string `json:"effort,omitempty"`
	// PlanCost is the planning the plan took (ui.Plan.Cost), the steps
	// before the run's included, which a resumed run counts again in its
	// Plan stage; absent from older checkpoints and traces.
	PlanCost *agent.StageStats `json:"plan_cost,omitempty"`
	// Stages are what each stage of the run took and cost, as the run's
	// .json has them; absent from older traces.
	Stages []agent.StageStats `json:"stages,omitempty"`
}

// Claim is one sub-topic's claim of a page as a source: Fresh when it got the
// page, false when the run had it already. Sub-topics that find one page race
// for it, and the loser goes on to its next query.
type Claim struct {
	Topic string `json:"topic"`
	URL   string `json:"url"`
	Fresh bool   `json:"fresh,omitempty"`
}

func claimKey(topic, url string) string { return topic + "\x00" + agent.CanonicalURL(url) }

// Search is one recorded search and what it returned. In a written trace the
// findings' text is in Trace.Pages: PageKeys names each finding's page, in
// finding order.
type Search struct {
	Query    string                `json:"query"`
	Terms    []string              `json:"terms,omitempty"`
	Result   *agent.ResearchDetail `json:"result,omitempty"`
	PageKeys []string              `json:"page_keys,omitempty"`
	Error    string                `json:"error,omitempty"`
	// Failure is how the search itself failed: Error in full, or, beside a
	// result, why pages the model suggested stand in for it. Absent from older
	// traces.
	Failure *agent.SearchFailure `json:"failure,omitempty"`
	// Replaces are the unread pages a replacement asked about
	// (agent.Replacer): such a search is the query asked again for other
	// pages, not the query's own search, and is told apart by them.
	Replaces []string `json:"replaces,omitempty"`
	// Revisit marks a page the reader chose to read again (--revisit):
	// Query is its URL, and the search is that one read, no search's.
	Revisit bool `json:"revisit,omitempty"`
	// DirectRead marks a linked page the follow-up round read
	// (agent.PageReader): Query is its URL, as with Revisit.
	DirectRead bool `json:"direct_read,omitempty"`
	// Conflict marks a search, or a replacement, of the conflict round
	// (agent.IsForConflicts). One can repeat a follow-up's query and come to
	// something else, and the run's lineage is what each came to.
	Conflict bool `json:"conflict,omitempty"`
	// Topic is the ID of the sub-topic that searched (agent.WithTopic), of a
	// search or a replacement. Two sub-topics can send one query, and the
	// second then reads other pages of its results. "" in an older trace.
	Topic string `json:"topic,omitempty"`
}

// key is what tells s apart from the other recorded searches.
func (s Search) key() string { return forTopic(s.Topic, s.sharedKey()) }

// sharedKey is key for whichever sub-topic searched.
func (s Search) sharedKey() string { return roundKey(s.Conflict, s.ownKey()) }

// forTopic is key in the namespace of the sub-topic with ID topic, if any.
func forTopic(topic, key string) string {
	if topic != "" {
		return "\x00topic\x00" + topic + "\x00" + key
	}
	return key
}

// ofTopic is what m holds under key for ctx's sub-topic, else for any: an
// older trace names no sub-topic, and a resumed run can give a follow-up
// another ID than the search it repeats was recorded under.
func ofTopic(ctx context.Context, m map[string]Search, key string) (Search, bool) {
	if s, ok := m[forTopic(agent.TopicID(ctx), key)]; ok {
		return s, true
	}
	s, ok := m[key]
	return s, ok
}

// roundKey is key in the conflict round's namespace when conflict is set.
func roundKey(conflict bool, key string) string {
	if conflict {
		return "\x00conflict\x00" + key
	}
	return key
}

func (s Search) ownKey() string {
	switch {
	case s.Revisit:
		return revisitKey(s.Query)
	case s.DirectRead:
		return readKey(s.Query)
	case len(s.Replaces) > 0:
		return replaceKey(s.Query, s.Replaces)
	}
	return searchKey(s.Query, s.Terms)
}

// revisitKey is a revisit's key: the URL read. Its own namespace, so a
// search whose query is a URL is never taken for one.
func revisitKey(url string) string { return "\x00revisit\x00" + url }

// revisit reads url again on a when it can.
func revisit(ctx context.Context, a agent.Assistant, question, url string) (*agent.ResearchDetail, error) {
	if r, ok := a.(agent.Revisiter); ok {
		return r.Revisit(ctx, question, url)
	}
	return nil, agent.ErrNoReader
}

// readKey is a linked read's key: the page, however its URL was written.
func readKey(url string) string { return "\x00read\x00" + agent.CanonicalURL(url) }

// readPage reads url on a when it can.
func readPage(ctx context.Context, a agent.Assistant, focus, url string) (*agent.ResearchDetail, error) {
	if r, ok := a.(agent.PageReader); ok {
		return r.ReadPage(ctx, focus, url)
	}
	return nil, agent.ErrNoReader
}

// replaceKey is a replacement's key: its query and the pages it replaced.
func replaceKey(query string, unread []string) string {
	return "\x00replace\x00" + query + "\x00" + strings.Join(unread, "\x1f")
}

// unreadURLs are the URLs of signals.
func unreadURLs(signals []agent.SourceSignal) []string {
	out := make([]string, len(signals))
	for i, s := range signals {
		out[i] = s.URL
	}
	return out
}

// replaceUnread asks a for replacements when it can, and for none when not.
func replaceUnread(ctx context.Context, a agent.Assistant, query string, unread []agent.SourceSignal) (*agent.ResearchDetail, error) {
	if r, ok := a.(agent.Replacer); ok {
		return r.ReplaceUnread(ctx, query, unread)
	}
	return nil, nil
}

// Phase is one model phase's input and output. The output is serialized when
// the phase returns: the Driver goes on to edit the analysis it got back
// (checkAnalysis drops sources and blocks recommendations), and a pointer
// kept until the trace was written recorded those edits as the model's.
type Phase struct {
	Name string `json:"name"`
	// Stage is the run's stage the call was made in (agent.StageStats),
	// whose costs Trace.Stages holds; absent from older traces.
	Stage string `json:"stage,omitempty"`
	// Part names the call among those a stage makes at once or beside its
	// main one (agent.WithPart), such as "claims c1-c7".
	Part   string          `json:"part,omitempty"`
	Prompt string          `json:"prompt"`
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Recorder wraps an assistant and records what it was asked and answered.
type Recorder struct {
	agent.Assistant
	mu    sync.Mutex
	trace Trace
	// checkpoint, when set, is where the trace is saved after each step, so
	// a run that is killed can resume from it (see Resume). saveMu keeps one
	// save at a time: sub-agents record searches in parallel.
	checkpoint string
	lock       *CheckpointLock
	// root, when set, is the open directory a new checkpoint is kept in
	// (CheckpointInRoot), whatever its path names by the time of a save.
	root   *os.Root
	saveMu sync.Mutex
	warn   func(error)
	warned bool
	// finished are the queries already recorded whole, so a search a resume
	// serves again from them is not recorded twice.
	finished map[string]bool
	// maxChecks is the run's fact_check_max_calls (SetFactCheckMaxCalls).
	maxChecks int
	// stopped is where the run's spending cap ended it (SetStopped).
	stopped *Stop
}

// Record starts recording a run of question at the given depth and budget.
func Record(a agent.Assistant, question, mode string, sources int) *Recorder {
	return &Recorder{Assistant: a, trace: Trace{Version: 1, Question: question, Mode: mode, Sources: sources}}
}

func (r *Recorder) Plan(ctx context.Context, question string, b agent.Breadth, reading []agent.Clarification) (agent.Outline, error) {
	out, err := r.Assistant.Plan(ctx, question, b, reading)
	r.mu.Lock()
	r.trace.Plan = out.SubTopics
	// A replay or resume runs the trace's question, so it is the one this
	// run searched: the planner's fix, else the question as the planner was
	// handed it, on one line. The line breaks of the question as typed
	// changed every fallback query, and a replay found none of them.
	r.trace.Question = cmp.Or(out.Question, question)
	r.trace.Title = out.Title
	r.mu.Unlock()
	return out, err
}

func (r *Recorder) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	det, err := r.Assistant.ResearchDetail(ctx, query, terms)
	r.record(ctx, Search{Query: query, Terms: terms, Topic: agent.TopicID(ctx), Result: det}, err)
	return det, err
}

// ReplaceUnread is recorded beside the searches, so a replay serves the
// pages that replaced the unread ones as the run had them. One that found
// nothing is recorded too: a replay asks the same and must get nothing.
func (r *Recorder) ReplaceUnread(ctx context.Context, query string, unread []agent.SourceSignal) (*agent.ResearchDetail, error) {
	det, err := replaceUnread(ctx, r.Assistant, query, unread)
	if det == nil && err == nil {
		det = &agent.ResearchDetail{}
	}
	r.record(ctx, Search{Query: query, Replaces: unreadURLs(unread), Topic: agent.TopicID(ctx), Result: det}, err)
	return det, err
}

// Revisit is recorded beside the searches, the page as read with the
// outcome, so a replay serves it as the run had it and a resume does not
// read again a page it read.
func (r *Recorder) Revisit(ctx context.Context, question, url string) (*agent.ResearchDetail, error) {
	det, err := revisit(ctx, r.Assistant, question, url)
	r.record(ctx, Search{Query: url, Revisit: true, Result: det}, err)
	return det, err
}

// ReadPage is recorded beside the searches, as Revisit is.
func (r *Recorder) ReadPage(ctx context.Context, focus, url string) (*agent.ResearchDetail, error) {
	det, err := readPage(ctx, r.Assistant, focus, url)
	r.record(ctx, Search{Query: url, DirectRead: true, Result: det}, err)
	return det, err
}

// record keeps s, a search's or a replacement's outcome.
func (r *Recorder) record(ctx context.Context, s Search, err error) {
	s.Conflict = agent.IsForConflicts(ctx)
	if s.Result != nil {
		s.Failure = agent.DescribeFailure(s.Result.SearchErr)
	}
	switch {
	case err != nil:
		s.Error, s.Failure = err.Error(), agent.DescribeFailure(err)
	case ctx.Err() != nil:
		// A cancel mid-search returns the pages fetched so far and no error.
		// Recorded as a whole search, a resume would never finish it.
		s.Error = "cancelled before the search finished"
	}
	r.mu.Lock()
	if s.Error != "" || !r.finished[s.key()] {
		r.trace.Searches = append(r.trace.Searches, s)
	}
	if s.Error == "" {
		if r.finished == nil {
			r.finished = map[string]bool{}
		}
		r.finished[s.key()] = true
	}
	r.mu.Unlock()
	r.save()
}

// Seed starts the recording from what an interrupted run saved: its plan and
// finished searches. A resumed run that recorded from nothing saved over its
// checkpoint with the plan alone, and a second stop lost every search the
// first run had made.
func (r *Recorder) Seed(t *Trace) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trace.Plan, r.trace.Mode, r.trace.Sources = slices.Clone(t.Plan), t.Mode, t.Sources
	r.trace.NoFollowUps, r.trace.Scope, r.trace.Report = t.NoFollowUps, t.Scope, t.Report
	r.trace.ResolveConflicts, r.trace.Academic = t.ResolveConflicts, t.Academic
	r.trace.Instant, r.trace.Title = t.Instant, t.Title
	r.trace.Questions, r.trace.Clarifications = slices.Clone(t.Questions), slices.Clone(t.Clarifications)
	r.trace.Revisit = slices.Clone(t.Revisit)
	if r.finished == nil {
		r.finished = map[string]bool{}
	}
	for _, s := range t.Searches {
		// A read that failed for a passing reason is made again by the
		// resume (Resumer.Revisit), and that read must be recorded.
		if (s.Revisit || s.DirectRead) && retryable(s.Result) {
			continue
		}
		if k := s.key(); s.Error == "" && s.Result != nil && !r.finished[k] {
			r.trace.Searches = append(r.trace.Searches, s)
			r.finished[k] = true
		}
	}
}

// Clarify is recorded as a phase: what was asked is in the trace's plan
// beside the answers, and the phase keeps what the clarifier said.
func (r *Recorder) Clarify(ctx context.Context, question string) ([]agent.Question, error) {
	out, err := r.Assistant.Clarify(ctx, question)
	r.phase(ctx, "clarify", question, out, err)
	return out, err
}

func (r *Recorder) FollowUps(ctx context.Context, prompt string) ([]agent.FollowUpQuery, error) {
	out, err := r.Assistant.FollowUps(ctx, prompt)
	name := followUpsPhase
	if agent.IsForConflicts(ctx) {
		// Named apart, or a replay of a trace with no recorded follow-up
		// round took these searches for that round's.
		name = "conflict searches"
	}
	r.phase(ctx, name, prompt, out, err)
	return out, err
}

// followUpsPhase names the recorded call that chose the follow-up searches.
const followUpsPhase = "follow-ups"

func (r *Recorder) Analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	out, err := r.Assistant.Analyze(ctx, prompt)
	r.phase(ctx, "analyze", prompt, out, err)
	return out, err
}

func (r *Recorder) FactCheck(ctx context.Context, prompt string) (*agent.FactCheckResult, error) {
	out, err := r.Assistant.FactCheck(ctx, prompt)
	r.phase(ctx, "fact-check", prompt, out, err)
	return out, err
}

func (r *Recorder) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	out, err := r.Assistant.Summarize(ctx, prompt)
	r.phase(ctx, "summarize", prompt, out, err)
	return out, err
}

func (r *Recorder) Answer(ctx context.Context, prompt string) (*agent.Summary, error) {
	out, err := r.Assistant.Answer(ctx, prompt)
	r.phase(ctx, "answer", prompt, out, err)
	return out, err
}

// SetFactCheckMaxCalls records how many calls the run may split its
// fact-check into. It is called before the run starts.
func (r *Recorder) SetFactCheckMaxCalls(n int) { r.maxChecks = n }

// SetStopped records that the run's spending cap ended it after a stage.
func (r *Recorder) SetStopped(after, reason string) {
	r.mu.Lock()
	r.stopped = &Stop{After: after, Reason: reason}
	r.mu.Unlock()
}

// NoteClaim records how topic's claim of the page at url went.
func (r *Recorder) NoteClaim(topic, url string, fresh bool) {
	r.mu.Lock()
	r.trace.Claims = append(r.trace.Claims, Claim{Topic: topic, URL: url, Fresh: fresh})
	r.mu.Unlock()
}

// SetNoPapers records whether the run treats no page as a paper.
func (r *Recorder) SetNoPapers(off bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trace.NoPapers = off
}

func (r *Recorder) phase(ctx context.Context, name, prompt string, out any, err error) {
	b, _ := json.Marshal(out)
	p := Phase{Name: name, Stage: agent.StageName(ctx), Part: agent.PartName(ctx), Prompt: prompt, Output: b}
	if err != nil {
		p.Error = err.Error()
	}
	r.mu.Lock()
	r.trace.Phases = append(r.trace.Phases, p)
	r.mu.Unlock()
}

// PlanSettings are what a trace records beside the plan's sub-topics: the
// tier, the pinned per-sub-agent budget, and the plan's other settings.
type PlanSettings struct {
	Mode        string
	Sources     int
	NoFollowUps bool
	// ResolveConflicts is the conflict round's setting.
	ResolveConflicts string
	// Academic is the paper search setting.
	Academic string

	Instant     bool
	Scope       string
	Title       string
	Report      agent.ReportSpec
	Questions   []agent.Question
	Answers     []agent.Clarification
	Revisit     []agent.Revisit
	Concurrency int
	Effort      string
	Cost        *agent.StageStats
}

// SetPlan records the plan the run actually used, with its tier and pinned
// per-sub-agent budget. The planner's answer is not it: the brief can rename,
// add and delete sub-topics and change the tier, and a plan handed in with
// --plan never calls the planner at all, which left a trace with no plan that
// Load refused. The flags are not it either: --plan carries its own tier and
// budget, and a replay at the flags' tier cut the recorded results
// differently from the run it reproduces.
func (r *Recorder) SetPlan(subs []agent.SubTopic, s PlanSettings) {
	r.mu.Lock()
	r.trace.Plan = slices.Clone(subs)
	r.trace.Mode, r.trace.Sources = s.Mode, s.Sources
	r.trace.NoFollowUps, r.trace.Scope, r.trace.Report = s.NoFollowUps, s.Scope, s.Report
	r.trace.ResolveConflicts, r.trace.Academic = s.ResolveConflicts, s.Academic
	r.trace.Instant, r.trace.Title = s.Instant, s.Title
	r.trace.Questions, r.trace.Clarifications = slices.Clone(s.Questions), slices.Clone(s.Answers)
	r.trace.Revisit = slices.Clone(s.Revisit)
	r.trace.Concurrency, r.trace.Effort, r.trace.PlanCost = s.Concurrency, s.Effort, s.Cost
	r.mu.Unlock()
	r.save()
}

// SetFollowUpRound records the follow-ups the round ran: see
// Trace.FollowUpRound.
func (r *Recorder) SetFollowUpRound(qs []agent.FollowUpQuery) {
	round := append([]agent.FollowUpQuery{}, qs...)
	r.mu.Lock()
	r.trace.FollowUpRound = &round
	r.mu.Unlock()
	r.save()
}

// SetConflictRound records the searches the conflict round ran: see
// Trace.ConflictRound.
func (r *Recorder) SetConflictRound(qs []agent.FollowUpQuery) {
	r.mu.Lock()
	r.trace.ConflictRound = slices.Clone(qs)
	r.mu.Unlock()
	r.save()
}

// RecordedConflictRound are the searches of the replay recorded, none for a
// live run.
func (r *Recorder) RecordedConflictRound() []agent.FollowUpQuery {
	if p, ok := r.Assistant.(interface{ RecordedConflictRound() []agent.FollowUpQuery }); ok {
		return p.RecordedConflictRound()
	}
	return nil
}

// A Recorder around a replay (--replay with --trace) is a replay to the
// Driver: hidden behind the Recorder, the Driver took the run for a live one
// and dropped recorded follow-ups the live round had run.

// Replaying reports whether the recorded assistant is a replay.
func (r *Recorder) Replaying() bool {
	p, ok := r.Assistant.(interface{ Replaying() bool })
	return ok && p.Replaying()
}

// FollowUpRoundRecorded reports whether the replay recorded is serving the
// round its trace recorded.
func (r *Recorder) FollowUpRoundRecorded() bool {
	p, ok := r.Assistant.(interface{ FollowUpRoundRecorded() bool })
	return ok && p.FollowUpRoundRecorded()
}

// RecordedReads are those of the replay recorded, none for a live run.
func (r *Recorder) RecordedReads() []string {
	if p, ok := r.Assistant.(interface{ RecordedReads() []string }); ok {
		return p.RecordedReads()
	}
	return nil
}

// RecordedClaim is that of the replay recorded, none for a live run.
func (r *Recorder) RecordedClaim(topic, url string) (fresh, ok bool) {
	if p, is := r.Assistant.(interface {
		RecordedClaim(topic, url string) (fresh, ok bool)
	}); is {
		return p.RecordedClaim(topic, url)
	}
	return false, false
}

// RecordedStop is that of the offline replay recorded, "" for any other run.
func (r *Recorder) RecordedStop() (after, reason string) { return recordedStop(r.Assistant) }

func recordedStop(a agent.Assistant) (after, reason string) {
	if p, ok := a.(interface{ RecordedStop() (after, reason string) }); ok {
		return p.RecordedStop()
	}
	return "", ""
}

// SetStages records what each stage of the run took and cost.
func (r *Recorder) SetStages(stages []agent.StageStats) {
	r.mu.Lock()
	r.trace.Stages = slices.Clone(stages)
	r.mu.Unlock()
}

// SetDomains records the run's source list; SetPlan, which follows it, saves.
func (r *Recorder) SetDomains(domains []string) {
	r.mu.Lock()
	r.trace.Domains = slices.Clone(domains)
	r.mu.Unlock()
}

// Checkpoint saves the trace to path after each step from the plan on, and
// reports a save that fails to warn once: a run is not stopped because its
// checkpoint could not be written.
func (r *Recorder) Checkpoint(path string, warn func(error)) {
	r.saveMu.Lock()
	r.lock.Release()
	r.checkpoint, r.lock, r.root, r.warn = path, nil, nil, warn
	r.saveMu.Unlock()
}

// CheckpointInRoot is Checkpoint for a new checkpoint kept in root, a
// directory the caller holds open and closes (drsh serve's reports
// directory): it stays there when path's directory is moved or replaced
// during the run. As with Checkpoint, the first save takes the lock, so a
// run stopped before its plan leaves no lock file.
func (r *Recorder) CheckpointInRoot(path string, root *os.Root, warn func(error)) {
	r.saveMu.Lock()
	r.lock.Release()
	r.checkpoint, r.lock, r.root, r.warn = path, nil, root, warn
	r.saveMu.Unlock()
}

// CheckpointWithLock is Checkpoint using an already-acquired lock (for a
// resumed run, which locks the checkpoint before loading it).
func (r *Recorder) CheckpointWithLock(path string, lk *CheckpointLock, warn func(error)) {
	r.saveMu.Lock()
	r.lock.Release()
	r.checkpoint, r.lock, r.root, r.warn = path, lk, nil, warn
	r.saveMu.Unlock()
}

// CheckpointPath is where the checkpoint is kept, or "" when there is none.
func (r *Recorder) CheckpointPath() string {
	if r == nil {
		return ""
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	return r.checkpoint
}

// CheckpointExists reports whether the recorder's checkpoint currently exists
// on disk (checking through its bound os.Root when locked).
func (r *Recorder) CheckpointExists() bool {
	if r == nil {
		return false
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	if r.checkpoint == "" {
		return false
	}
	if r.lock.RootBound() {
		return r.lock.exists()
	}
	if r.root != nil {
		return false // no save took the lock, so none was written
	}
	_, err := os.Stat(r.checkpoint)
	return err == nil
}

// CheckpointPathMatches reports whether the recorder's configured checkpoint
// path on disk still refers to the exact file inside its bound os.Root.
func (r *Recorder) CheckpointPathMatches() bool {
	if r == nil {
		return false
	}
	r.saveMu.Lock()
	path, lk := r.checkpoint, r.lock
	r.saveMu.Unlock()
	if path == "" {
		return false
	}
	return lk.pathMatches(path)
}

// ServedRoot returns the externally-owned os.Root the recorder's checkpoint is
// kept in (e.g. drsh serve's open reports root), or nil otherwise.
func (r *Recorder) ServedRoot() *os.Root {
	if r == nil {
		return nil
	}
	r.saveMu.Lock()
	lk, root := r.lock, r.root
	r.saveMu.Unlock()
	if root != nil {
		return root
	}
	return lk.ServedRoot()
}

// Close releases the checkpoint lock without removing the checkpoint file, and
// stops further checkpoint saves. Call it when a run ends so an in-process
// caller (interactive drsh, drsh serve) immediately lets a kept checkpoint
// appear as stopped and resumable.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.checkpoint = ""
	r.lock.Release()
	r.lock = nil
}

// Discard removes the checkpoint of a run that finished, releases and removes
// its companion lock file, and stops saving. A run that records nothing has a
// nil recorder and nothing to remove. Only a recorder that owns the
// checkpoint's lock removes the checkpoint and its companion lock file.
func (r *Recorder) Discard() error {
	if r == nil {
		return nil
	}
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	path := r.checkpoint
	lk := r.lock
	r.checkpoint, r.lock = "", nil
	if path == "" || lk == nil {
		lk.Release()
		return nil
	}
	// Remove the checkpoint while holding the lock so no other process sees it
	// as resumable, then unlink the companion lock while still holding the OS
	// lock before releasing it (via os.Root.Remove, which uses POSIX delete
	// semantics on Windows too).
	return lk.Discard()
}

// save writes the checkpoint once there is a plan to resume.
func (r *Recorder) save() {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.mu.Lock()
	planned := len(r.trace.Plan) > 0
	r.mu.Unlock()
	if r.checkpoint == "" || !planned {
		return
	}
	if r.lock == nil {
		lk, err := r.lockNew()
		if err != nil {
			r.warnOnce(err)
			return
		}
		r.lock = lk
	}
	b, err := r.marshalTrace()
	if err == nil {
		err = r.lock.writeAtomic(b)
	}
	if err != nil {
		r.warnOnce(err)
	}
}

// lockNew takes the lock of a checkpoint not yet written.
func (r *Recorder) lockNew() (*CheckpointLock, error) {
	if r.root != nil {
		return LockCheckpointInRoot(r.root, filepath.Base(r.checkpoint))
	}
	return LockCheckpoint(r.checkpoint)
}

func (r *Recorder) warnOnce(err error) {
	if !r.warned {
		r.warned = true
		if r.warn != nil {
			r.warn(err)
		}
	}
}

// Write saves the trace to path.
func (r *Recorder) Write(path string) error {
	b, err := r.marshalTrace()
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}

func (r *Recorder) marshalTrace() ([]byte, error) {
	r.mu.Lock()
	t := r.trace
	t.Searches = slices.Clone(t.Searches)
	info := OfflineInfo{FactCheckMaxCalls: r.maxChecks, Stopped: r.stopped}
	r.mu.Unlock()
	info.Rechecks = rechecks(r.Assistant)
	t.Model, info.Provider = modelInfo(r.Assistant)
	t.Offline = &info
	t.Pages = map[string]string{}
	for i, s := range t.Searches {
		if s.Result == nil {
			continue
		}
		// The recorded results are the ones the run holds: copy before
		// moving their text out.
		det := *s.Result
		det.Findings = slices.Clone(det.Findings)
		s.PageKeys = make([]string, len(det.Findings))
		for j, f := range det.Findings {
			s.PageKeys[j], det.Findings[j].Content = t.addPage(f.URL, f.Content), ""
		}
		s.Result = &det
		t.Searches[i] = s
	}
	return json.MarshalIndent(t, "", "  ")
}

// writeAtomic replaces path with b whole: a checkpoint is rewritten while the
// run goes, and a kill mid-write must leave the previous one, not half of it.
func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// Load reads a trace written by Recorder.Write.
func Load(path string) (*Trace, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseTrace(b, path)
}

func parseTrace(b []byte, name string) (*Trace, error) {
	var t Trace
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, fmt.Errorf("read trace %s: %w", name, err)
	}
	if t.Question == "" || len(t.Plan) == 0 {
		return nil, fmt.Errorf("read trace %s: no question or plan recorded", name)
	}
	// A search with neither its result nor its error is unreadable, and
	// served as a result it was a nil the driver dereferenced.
	for i, s := range t.Searches {
		if s.Error == "" && s.Result == nil {
			return nil, fmt.Errorf("read trace %s: search %d (%q) has no result or error", name, i+1, s.Query)
		}
	}
	for _, s := range t.Searches {
		for j, key := range s.PageKeys {
			if s.Result != nil && j < len(s.Result.Findings) {
				s.Result.Findings[j].Content = t.Pages[key]
			}
		}
	}
	return &t, nil
}

// addPage stores a page's text under its URL and returns the key. The same
// URL can come back with different text (a search snippet once, the scraped
// page another time), and both are evidence the run held, so a second text
// gets a numbered key rather than replacing the first.
func (t *Trace) addPage(url, content string) string {
	for n := 1; ; n++ {
		key := url
		if n > 1 {
			key = url + " #" + strconv.Itoa(n)
		}
		old, taken := t.Pages[key]
		if !taken {
			t.Pages[key] = content
		}
		if !taken || old == content {
			return key
		}
	}
}

// searchKey is what tells two searches apart: the query and the terms that
// rank its results. Keyed by the query alone, two sub-topics sending the
// same query with different terms were one search, and the second was
// served the first's evidence on replay and resume.
func searchKey(query string, terms []string) string {
	return query + "\x00" + strings.Join(terms, "\x1f")
}

// Player serves a trace's plan and search results and passes the model
// phases to the live assistant it wraps.
type Player struct {
	agent.Assistant
	trace   *Trace
	byKey   map[string]Search
	byQuery map[string]Search

	mu     sync.Mutex        // sub-agents claim at once
	claims map[string][]bool // by claimKey, those not served yet
}

// keep puts s in m under key unless m holds a success for it already.
func keep(m map[string]Search, key string, s Search) {
	if old, seen := m[key]; !seen || old.Error != "" && s.Error == "" {
		m[key] = s
	}
}

// Play replays t, calling live only for the model phases.
func Play(live agent.Assistant, t *Trace) *Player {
	p := &Player{Assistant: live, trace: t, byKey: map[string]Search{}, byQuery: map[string]Search{}, claims: map[string][]bool{}}
	for _, c := range t.Claims {
		k := claimKey(c.Topic, c.URL)
		p.claims[k] = append(p.claims[k], c.Fresh)
	}
	// The recorder keeps every failure and the first success of a search, so
	// one that failed and was then answered has both: served the first, the
	// replay failed on a search the run had recovered from. A success wins;
	// a failure only stands for a search that never got one.
	for _, s := range t.Searches {
		keep(p.byKey, s.key(), s)
		keep(p.byKey, s.sharedKey(), s)
		// A replacement or a read is never a query's own search.
		if len(s.Replaces) == 0 && !s.Revisit && !s.DirectRead && !s.Conflict {
			keep(p.byQuery, s.Query, s)
		}
	}
	return p
}

func (p *Player) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{SubTopics: p.trace.Plan, Title: p.trace.Title}, nil
}

// Clarify asks nothing: the recorded plan carries the reading it was made
// for.
func (p *Player) Clarify(context.Context, string) ([]agent.Question, error) { return nil, nil }

// FollowUps are the recorded run's, and no model is asked: a live call words
// its own searches, which the recorded run never made, and the follow-up
// round would find nothing and end the replay on less evidence than the run
// it is compared against.
//
// A trace that recorded the round's choice serves it as it ran. Otherwise
// only those the recorded run searched or read are served, in the answer's
// order. A trace from before the
// follow-up call took them from its first analysis; in a later trace whose
// round did not run, the analysis's queries are suggestions for the reader
// that no search ever made.
func (p *Player) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	if p.trace.FollowUpRound != nil {
		return slices.Clone(*p.trace.FollowUpRound), nil
	}
	var qs []agent.FollowUpQuery
	for _, q := range recordedFollowUps(p.trace) {
		if _, read := p.byKey[readKey(q.URL)]; q.URL != "" && read {
			qs = append(qs, q)
		} else if p.searchedFollowUp(q.Query) {
			// Searched, so any URL it also named was not one to read.
			q.URL = ""
			qs = append(qs, q)
		}
	}
	return qs, nil
}

// searchedFollowUp reports whether the recorded run searched query as a
// follow-up. The Driver trims a query and clips it at a word to the search
// length before searching, so the search recorded is query or a prefix of it
// ending at a word. A follow-up has no relevance terms, and a planned
// sub-topic's search almost always has them, so a planned search that
// happens to begin a follow-up's words is not taken for it.
func (p *Player) searchedFollowUp(query string) bool {
	query = strings.TrimSpace(query)
	for _, s := range p.trace.Searches {
		if len(s.Terms) == 0 && len(s.Replaces) == 0 && !s.Revisit && !s.DirectRead && !s.Conflict && s.Query != "" && (s.Query == query || strings.HasPrefix(query, s.Query+" ")) {
			return true
		}
	}
	return false
}

// recordedFollowUps are the searches the recorded run's follow-up round made:
// the follow-up call's, or in a trace from before it, the first analysis's.
func recordedFollowUps(t *Trace) []agent.FollowUpQuery {
	for _, ph := range t.Phases {
		switch ph.Name {
		case followUpsPhase:
			var qs []agent.FollowUpQuery
			_ = json.Unmarshal(ph.Output, &qs)
			return qs
		case "analyze":
			var a agent.Analysis
			if json.Unmarshal(ph.Output, &a) != nil {
				return nil
			}
			qs := make([]agent.FollowUpQuery, 0, len(a.FollowUp))
			for _, q := range a.FollowUp {
				qs = append(qs, agent.FollowUpQuery{Name: a.FollowUpNames[q], Query: q})
			}
			return qs
		}
	}
	return nil
}

// ResearchDetail returns what the recorded run's search returned. A query the
// recorded run never issued — a follow-up the replayed analysis thought of —
// fails rather than searching live: the point of a replay is that the
// evidence does not change.
func (p *Player) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	// The query alone is the fallback: a follow-up's terms can differ from
	// the recorded run's and still be the search it made.
	conflict := agent.IsForConflicts(ctx)
	s, ok := ofTopic(ctx, p.byKey, roundKey(conflict, searchKey(query, terms)))
	if !ok && !conflict {
		s, ok = p.byQuery[query]
	}
	if !ok {
		return nil, fmt.Errorf("replay: %q was not searched in the recorded run", query)
	}
	if s.Error != "" {
		if s.Failure != nil {
			// The pages tried are the run's too, and the Driver settles them.
			return s.Result, s.Failure.Err()
		}
		return nil, fmt.Errorf("replay: recorded search failed: %s", s.Error)
	}
	if s.Result == nil {
		return nil, fmt.Errorf("replay: recorded search %q has no result", query)
	}
	if s.Failure == nil {
		return s.Result, nil
	}
	det := *s.Result
	det.SearchErr = s.Failure.Err()
	return &det, nil
}

// ReplaceUnread serves the replacement the recorded run got. One it never
// asked for, as in a trace from before replacements, is nothing rather than
// a failure: the run it reproduces went on with the unread pages alone.
// One that failed is an error, so the Driver can tell it was asked for.
func (p *Player) ReplaceUnread(ctx context.Context, query string, unread []agent.SourceSignal) (*agent.ResearchDetail, error) {
	s, ok := ofTopic(ctx, p.byKey, roundKey(agent.IsForConflicts(ctx), replaceKey(query, unreadURLs(unread))))
	if !ok {
		return nil, nil
	}
	if s.Error != "" {
		return nil, fmt.Errorf("replay: recorded replacement failed: %s", s.Error)
	}
	return s.Result, nil
}

// RecordedClaim is how topic's next claim of the page at url went in the
// recorded run; ok is false for a claim it never made.
func (p *Player) RecordedClaim(topic, url string) (fresh, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := claimKey(topic, url)
	left := p.claims[k]
	if len(left) == 0 {
		return false, false
	}
	p.claims[k] = left[1:]
	return left[0], true
}

// RecordedStop is that of an offline replay. A live one's model goes on from
// the evidence, under its own caps.
func (p *Player) RecordedStop() (after, reason string) { return recordedStop(p.Assistant) }

// Revisit serves the read the recorded run made of url, outcome and all,
// and never reads: a replay's evidence does not change. One the recorded
// run never made is an error, not a live read.
func (p *Player) Revisit(_ context.Context, _, url string) (*agent.ResearchDetail, error) {
	s, ok := p.byKey[revisitKey(url)]
	switch {
	case !ok:
		return nil, fmt.Errorf("replay: %s was not revisited in the recorded run", url)
	case s.Error != "":
		return nil, fmt.Errorf("replay: recorded revisit failed: %s", s.Error)
	case s.Result == nil:
		return nil, fmt.Errorf("replay: recorded revisit of %s has no result", url)
	}
	return s.Result, nil
}

// ReadPage serves the linked read the recorded run made, and never reads.
func (p *Player) ReadPage(_ context.Context, _, url string) (*agent.ResearchDetail, error) {
	s, ok := p.byKey[readKey(url)]
	switch {
	case !ok:
		return nil, fmt.Errorf("replay: %s was not read in the recorded run", url)
	case s.Error != "":
		return nil, fmt.Errorf("replay: recorded read failed: %s", s.Error)
	case s.Result == nil:
		return nil, fmt.Errorf("replay: recorded read of %s has no result", url)
	}
	return s.Result, nil
}

// Replaying reports that p is a replay: its follow-ups were recorded.
func (p *Player) Replaying() bool { return true }

// FollowUpRoundRecorded reports whether the trace recorded the follow-ups
// the round ran, which the Driver then runs as they are.
func (p *Player) FollowUpRoundRecorded() bool { return p.trace.FollowUpRound != nil }

// RecordedConflictRound are the searches the recorded run's conflict round
// ran, nil when it had none.
func (p *Player) RecordedConflictRound() []agent.FollowUpQuery {
	return slices.Clone(p.trace.ConflictRound)
}

// RecordedReads are the linked pages the recorded run read: replay allows
// them even if link ranking or filtering later offers a different list.
func (p *Player) RecordedReads() []string {
	var out []string
	for _, s := range p.trace.Searches {
		if s.DirectRead && s.Query != "" {
			out = append(out, s.Query)
		}
	}
	return out
}

// Resumer serves the searches a checkpoint recorded and goes live for the
// rest: a search the interrupted run never finished, or one that failed,
// often the failure being recovered from (a search server that was down).
// The model phases always run live: governance edits what they return, and
// the analysis retry depends on asking again.
type Resumer struct {
	agent.Assistant
	bySearch map[string]Search
	instant  bool
}

// Resume continues t on live.
func Resume(live agent.Assistant, t *Trace) *Resumer {
	r := &Resumer{Assistant: live, bySearch: map[string]Search{}, instant: t.Instant}
	for _, s := range t.Searches {
		if s.Error == "" && s.Result != nil {
			keep(r.bySearch, s.key(), s)
			keep(r.bySearch, s.sharedKey(), s)
		}
	}
	return r
}

func (r *Resumer) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	if s, ok := ofTopic(ctx, r.bySearch, roundKey(agent.IsForConflicts(ctx), searchKey(query, terms))); ok {
		r.noteSignals(s.Result)
		return s.Result, nil
	}
	// Legacy instant checkpoints recorded their single question search with no
	// terms, while Plan.Instantly now derives lexical terms from the question.
	// Reuse the recorded empty-terms result instead of repeating a live search;
	// checked runs keep exact (query, terms) matching.
	if r.instant && len(terms) > 0 {
		if s, ok := r.bySearch[searchKey(query, nil)]; ok {
			r.noteSignals(s.Result)
			return s.Result, nil
		}
	}
	return r.Assistant.ResearchDetail(ctx, query, terms)
}

// ReplaceUnread serves a replacement the checkpoint recorded, else asks live.
func (r *Resumer) ReplaceUnread(ctx context.Context, query string, unread []agent.SourceSignal) (*agent.ResearchDetail, error) {
	if s, ok := ofTopic(ctx, r.bySearch, roundKey(agent.IsForConflicts(ctx), replaceKey(query, unreadURLs(unread)))); ok {
		r.noteSignals(s.Result)
		return s.Result, nil
	}
	return replaceUnread(ctx, r.Assistant, query, unread)
}

// Revisit serves a read the checkpoint recorded, else reads live. Its
// signals are not passed on (noteSignals): a page the reader chose says
// nothing of which sites the model should avoid.
//
// A read that failed for a passing reason (a timeout, a rate limit, a
// server error) is read again; one that ended for good (gone, refused, off
// the domain list, not a page) keeps its outcome.
func (r *Resumer) Revisit(ctx context.Context, question, url string) (*agent.ResearchDetail, error) {
	if s, ok := r.bySearch[revisitKey(url)]; ok && !retryable(s.Result) {
		return s.Result, nil
	}
	return revisit(ctx, r.Assistant, question, url)
}

// ReadPage serves a linked read the checkpoint recorded, else reads live,
// with Revisit's rule for one that failed.
func (r *Resumer) ReadPage(ctx context.Context, focus, url string) (*agent.ResearchDetail, error) {
	if s, ok := r.bySearch[readKey(url)]; ok && !retryable(s.Result) {
		return s.Result, nil
	}
	return readPage(ctx, r.Assistant, focus, url)
}

// retryable reports a revisit whose read failed for a reason that may pass.
func retryable(det *agent.ResearchDetail) bool {
	if det == nil || len(det.Findings) > 0 || len(det.Signals) == 0 {
		return det == nil || len(det.Signals) == 0
	}
	code := det.Signals[0].Code
	return code == "scrape_failed" || code == "429" || strings.HasPrefix(code, "5") || strings.HasPrefix(code, "scraper_")
}

// noteSignals passes a served search's signals to the live assistant, which
// learns from them which sites refuse readers. Served from the checkpoint,
// they never reached it, and the resumed run went on naming those sites.
func (r *Resumer) noteSignals(det *agent.ResearchDetail) {
	if n, ok := r.Assistant.(interface{ NoteSignals([]agent.SourceSignal) }); ok && det != nil {
		n.NoteSignals(det.Signals)
	}
}

func (r *Resumer) ModelInfo() (string, string)              { return modelInfo(r.Assistant) }
func (r *Resumer) Rechecks() bool                           { return rechecks(r.Assistant) }
func (r *Resumer) Harness() string                          { return harness(r.Assistant) }
func (r *Resumer) ServedModels() []string                   { return servedModels(r.Assistant) }
func (r *Resumer) SetStatus(f func(string))                 { setStatus(r.Assistant, f) }
func (r *Resumer) SetThinking(f func(string, string, bool)) { setThinking(r.Assistant, f) }
func (r *Resumer) SetUsage(f func(int))                     { setUsage(r.Assistant, f) }
func (r *Resumer) Spending() agent.Spending                 { return spending(r.Assistant) }
func (r *Resumer) CarrySpending(c agent.StageStats)         { carrySpending(r.Assistant, c) }
func (r *Resumer) SetBudget(b agent.Budget)                 { setBudget(r.Assistant, b) }
func (r *Resumer) SetCalls(f func(string, agent.CallState)) { setCalls(r.Assistant, f) }
func (r *Resumer) SetThrottle(f func(agent.Throttle))       { setThrottle(r.Assistant, f) }
func (r *Resumer) SetSwitch(f func(string))                 { setSwitch(r.Assistant, f) }

// A resumed run searches live for what its checkpoint lacks, so it is
// scoped like any other; a Player searches nothing and is not a scoper.

func (r *Resumer) CheckDomains(ctx context.Context, domains []string) ([]agent.DomainCheck, error) {
	return checkDomains(ctx, r.Assistant, domains)
}
func (r *Resumer) ScopeTo(domains []string) { scopeTo(r.Assistant, domains) }

// The driver and UI look for these optional methods on the assistant. An
// embedded interface does not promote them, so each wrapper forwards them.

func (r *Recorder) ModelInfo() (string, string)              { return modelInfo(r.Assistant) }
func (r *Recorder) Rechecks() bool                           { return rechecks(r.Assistant) }
func (r *Recorder) Harness() string                          { return harness(r.Assistant) }
func (r *Recorder) ServedModels() []string                   { return servedModels(r.Assistant) }
func (r *Recorder) SetStatus(f func(string))                 { setStatus(r.Assistant, f) }
func (r *Recorder) SetThinking(f func(string, string, bool)) { setThinking(r.Assistant, f) }
func (r *Recorder) SetUsage(f func(int))                     { setUsage(r.Assistant, f) }
func (r *Recorder) Spending() agent.Spending                 { return spending(r.Assistant) }
func (r *Recorder) CarrySpending(c agent.StageStats)         { carrySpending(r.Assistant, c) }
func (r *Recorder) SetBudget(b agent.Budget)                 { setBudget(r.Assistant, b) }
func (r *Recorder) SetCalls(f func(string, agent.CallState)) { setCalls(r.Assistant, f) }
func (r *Recorder) SetThrottle(f func(agent.Throttle))       { setThrottle(r.Assistant, f) }
func (r *Recorder) SetSwitch(f func(string))                 { setSwitch(r.Assistant, f) }
func (p *Player) ModelInfo() (string, string)                { return modelInfo(p.Assistant) }
func (p *Player) Rechecks() bool                             { return rechecks(p.Assistant) }
func (p *Player) Harness() string                            { return harness(p.Assistant) }
func (p *Player) ServedModels() []string                     { return servedModels(p.Assistant) }
func (p *Player) SetStatus(f func(string))                   { setStatus(p.Assistant, f) }
func (p *Player) SetThinking(f func(string, string, bool))   { setThinking(p.Assistant, f) }
func (p *Player) SetUsage(f func(int))                       { setUsage(p.Assistant, f) }
func (p *Player) Spending() agent.Spending                   { return spending(p.Assistant) }
func (p *Player) CarrySpending(c agent.StageStats)           { carrySpending(p.Assistant, c) }
func (p *Player) SetBudget(b agent.Budget)                   { setBudget(p.Assistant, b) }
func (p *Player) SetCalls(f func(string, agent.CallState))   { setCalls(p.Assistant, f) }
func (p *Player) SetThrottle(f func(agent.Throttle))         { setThrottle(p.Assistant, f) }
func (p *Player) SetSwitch(f func(string))                   { setSwitch(p.Assistant, f) }

func (r *Recorder) CheckDomains(ctx context.Context, domains []string) ([]agent.DomainCheck, error) {
	return checkDomains(ctx, r.Assistant, domains)
}
func (r *Recorder) ScopeTo(domains []string) { scopeTo(r.Assistant, domains) }

func checkDomains(ctx context.Context, a agent.Assistant, domains []string) ([]agent.DomainCheck, error) {
	if s, ok := a.(agent.SourceScoper); ok {
		return s.CheckDomains(ctx, domains)
	}
	return nil, agent.ErrNoScopedSearch
}

func scopeTo(a agent.Assistant, domains []string) {
	if s, ok := a.(agent.SourceScoper); ok {
		s.ScopeTo(domains)
	}
}

func rechecks(a agent.Assistant) bool {
	r, ok := a.(interface{ Rechecks() bool })
	return ok && r.Rechecks()
}

func harness(a agent.Assistant) string {
	if h, ok := a.(interface{ Harness() string }); ok {
		return h.Harness()
	}
	return ""
}

func modelInfo(a agent.Assistant) (string, string) {
	if m, ok := a.(interface{ ModelInfo() (string, string) }); ok {
		return m.ModelInfo()
	}
	return "", ""
}

func servedModels(a agent.Assistant) []string {
	if m, ok := a.(interface{ ServedModels() []string }); ok {
		return m.ServedModels()
	}
	return nil
}

func setStatus(a agent.Assistant, f func(string)) {
	if s, ok := a.(interface{ SetStatus(func(string)) }); ok {
		s.SetStatus(f)
	}
}

func setThinking(a agent.Assistant, f func(string, string, bool)) {
	if s, ok := a.(interface {
		SetThinking(func(string, string, bool))
	}); ok {
		s.SetThinking(f)
	}
}

func spending(a agent.Assistant) agent.Spending {
	if s, ok := a.(interface{ Spending() agent.Spending }); ok {
		return s.Spending()
	}
	return agent.Spending{}
}

func carrySpending(a agent.Assistant, c agent.StageStats) {
	if s, ok := a.(interface{ CarrySpending(agent.StageStats) }); ok {
		s.CarrySpending(c)
	}
}

func setBudget(a agent.Assistant, b agent.Budget) {
	if s, ok := a.(interface{ SetBudget(agent.Budget) }); ok {
		s.SetBudget(b)
	}
}

func setUsage(a agent.Assistant, f func(int)) {
	if s, ok := a.(interface{ SetUsage(func(int)) }); ok {
		s.SetUsage(f)
	}
}

func setThrottle(a agent.Assistant, f func(agent.Throttle)) {
	if s, ok := a.(interface{ SetThrottle(func(agent.Throttle)) }); ok {
		s.SetThrottle(f)
	}
}

func setSwitch(a agent.Assistant, f func(string)) {
	if s, ok := a.(interface{ SetSwitch(func(string)) }); ok {
		s.SetSwitch(f)
	}
}

func setCalls(a agent.Assistant, f func(string, agent.CallState)) {
	if s, ok := a.(interface {
		SetCalls(func(string, agent.CallState))
	}); ok {
		s.SetCalls(f)
	}
}

func (r *Recorder) VerifyVision(ctx context.Context) error {
	return agent.VerifyVision(ctx, r.Assistant)
}
func (r *Recorder) InspectImage(ctx context.Context, prompt string, data []byte, mime string) (string, error) {
	return agent.InspectImage(ctx, r.Assistant, prompt, data, mime)
}
func (r *Resumer) VerifyVision(ctx context.Context) error {
	return agent.VerifyVision(ctx, r.Assistant)
}
func (r *Resumer) InspectImage(ctx context.Context, prompt string, data []byte, mime string) (string, error) {
	return agent.InspectImage(ctx, r.Assistant, prompt, data, mime)
}

func (r *Recorder) SetImages(images *agent.ImageSelection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trace.Images = images
}
