package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Driver executes a Plan through the assistant, emitting structured events to
// a MultiSink. It runs the research sub-topics in parallel, tracks running
// token / source counters, and surfaces human-in-the-loop directives.
type Driver struct {
	imageSource imageSource
	// savedPassages are the quotes of the saved run a reshape writes again:
	// a verdict there may name its source by a number the .json lost.
	savedPassages []MetaPassage
	// keepCutOff has a report cut off at the output limit used as it is.
	keepCutOff     bool
	capturedImages *agent.ImageSelection
	Agent          agent.Assistant
	Sink           *MultiSink
	Input          Input
	Concurrency    int

	now func() time.Time
	// frame is the live frame the keys act on: a shows or hides its
	// activity tail, a digit or a click opens a topic in it, a click on a
	// phase opens what that phase did. nil when there is no frame.
	frame liveFrame

	// keysDone is closed when the key reader ends; nil when none started.
	keysDone chan struct{}
	cancel   context.CancelFunc
	// cancelArmed is when a first Esc after the research stops waiting
	// for the second; zero when none is waiting. Only the key reader's
	// goroutine touches it.
	cancelArmed time.Time
	// noCheckpoint is set for a run that saves no checkpoint (a replay):
	// cancelling it keeps nothing to resume.
	noCheckpoint bool
	// maxChecks is the most calls the fact-check is split into
	// (Options.FactCheckMaxCalls).
	maxChecks int
	// runTimeout is the configured deadline of the whole run, planning
	// included; 0 counts from the Driver's start.
	runTimeout time.Duration
	// topics is what each sub-agent gathered and tried, by ID (see digest).
	topics map[string]*topicState
	// conflicts is the conflict round's lineage, nil for a run with none.
	conflicts *ConflictRound
	startTime time.Time

	// mu guards the running counters and the current phase below, which the
	// parallel sub-agent goroutines update and read concurrently.
	mu sync.Mutex
	// phase is the pipeline phase most recently announced; every event that
	// names no phase of its own is stamped with it.
	phase string
	// domains are the sites the search is confined to, recorded on the result.
	domains []string
	// running counters surfaced in the status line.
	tokens  int
	sources int
	// citedURLs is every source already taken by some sub-agent. Each
	// sub-agent anchors its query on the same research question, so the search
	// backend hands most of them the same pages; without this the run counts
	// one page once per sub-agent and reports far more sources than it read.
	citedURLs map[string]bool
	// inFull is every cited page read in full, which a later search skips
	// instead of fetching again. A page cited from its snippet alone is not in
	// it: fetching it again is how it can still get its text.
	inFull map[string]bool
	// aliases are other names of a page the run has, keyed by canonical
	// URL: a revisited page as chosen, before the redirect it was read
	// through.
	aliases map[string]string
	// aliasTargets is the URL the run cites each aliased page under, keyed
	// by its canonical form.
	aliasTargets map[string]string
	// revisits are the outcomes of the pages the plan chose to revisit.
	revisits []RevisitOutcome
	// foundAgain is, per page, the queries that found it after it was read.
	// The page is one source, but its excerpt covers what each asked of it.
	foundAgain map[string][]string
	// refoundBy counts, per sub-agent, the pages it found that another had
	// already cited: a branch that kept no new source but found those still
	// found its evidence, and was reported to the analysis as having none.
	refoundBy map[string]int
	// papers is what the plan asks of academic papers.
	papers paperUse
	// counted are the pages sources counts, which mergePapers makes one for
	// each paper.
	counted map[string]bool
	// noPapers is Options.NoPapers.
	noPapers func(*Plan) bool
	// searchesOK and searchErr tell a run that found nothing apart from a run
	// whose every search was refused: only the second is a failure.
	searchesOK int
	searchErr  error
	// searchesFailed against searchesOK is how much of the run's evidence the
	// search actually delivered; a report written from what little got
	// through is marked incomplete rather than presented as a finished one.
	searchesFailed int
	// searchesEmpty are answered searches with nothing on the subject in
	// them: every result off-topic, or none at all.
	searchesEmpty int
	// instantDropped counts fetched pages rejected by instant mode's
	// zero-overlap guardrail before claiming or citing them.
	instantDropped int
	// searchSeq orders searches as they start so causal checks between
	// concurrent and sequential searches do not depend on clock resolution.
	searchSeq uint64
	// searchDown is set while search is refusing: asked nothing, every
	// instance resting, or answered with a limit or a challenge. Queries
	// sent then fail too, and push the limit further. downSeq is searchSeq
	// when the last refusal came back: only a search started after it clears
	// the flag. Sub-agents search at once, and a search started before the
	// refusal and answered after it said nothing about the pool now, but
	// cleared it.
	searchDown bool
	downSeq    uint64
	// engineOut is why the engine gives no answer (outageOf), "" while it
	// does. Unlike searchDown it is set also when pages the model suggested
	// loaded in the search's place, and for a server nothing answers at. Only
	// an answered search started after engineOutSeq clears it.
	engineOut    string
	engineOutSeq uint64
	// refusalHinted is set once the run has said what to do about public
	// SearXNG instances refusing it. Every sub-agent hits the same wall, and
	// the advice repeated per failed search would bury the activity log.
	refusalHinted bool

	// stages are the run's stages so far, the current one last: what each
	// took and cost, recorded by the calls made under its context.
	stages []*agent.Stage
}

// stage starts recording the stage name, ending the one before it, and is
// ctx with the calls made under it recorded there. The Driver names the
// stages, as it sequences them; the agent only reports into the one its
// call's context carries, so calls running at once land in their own.
func (d *Driver) stage(ctx context.Context, name string) context.Context {
	d.endStage()
	st := agent.NewStage(name, d.now())
	d.stages = append(d.stages, st)
	return agent.WithStage(ctx, st)
}

// endStage stops the current stage's clock.
func (d *Driver) endStage() {
	if n := len(d.stages); n > 0 {
		d.stages[n-1].End(d.now())
	}
}

// stageStats are the stages recorded, the current one ended.
func (d *Driver) stageStats() []agent.StageStats {
	d.endStage()
	out := make([]agent.StageStats, len(d.stages))
	for i, st := range d.stages {
		out[i] = st.Stats()
	}
	return out
}

// publicRefusalHint is what to do when the public SearXNG instances refuse
// the run: they challenge scripted traffic by design, so retrying is no fix.
const publicRefusalHint = "Public SearXNG instances challenge automated queries, so results will be thin. " +
	"For more reliable search, " + tools.SearchFix

func NewDriver(a agent.Assistant, sink *MultiSink, input Input, concurrency int) *Driver {
	if concurrency <= 0 {
		concurrency = 3
	}
	return &Driver{
		Agent:       a,
		Sink:        sink,
		Input:       input,
		Concurrency: concurrency,
		now:         time.Now,
	}
}

// emit stamps an event with the phase the pipeline is in and fans it out.
//
// The phase is tracked rather than hardcoded: the assistant's progress logger
// emits phase-less events, and defaulting them all to
// "Research" filed every retry line from Analyze, Fact-Check and Summarize
// under a phase that had already finished.
func (d *Driver) emit(e Event) {
	if e.Type == Phase && e.Phase != "" {
		d.setPhase(e.Phase)
	}
	if e.Phase == "" {
		e.Phase = d.currentPhase()
	}
	if d.Sink != nil {
		d.Sink.Emit(e)
	}
}

// setPhase records the phase the pipeline has entered. Sub-agents emit in
// parallel, so the field is guarded like the other running state.
func (d *Driver) setPhase(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.phase = name
}

// currentPhase is the phase to stamp on an event that names none. A run that
// has not announced a phase yet is still planning.
func (d *Driver) currentPhase() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.phase == "" {
		return "Plan"
	}
	return d.phase
}

// record counts one more source, the page at url, and re-reads the assistant's provider-reported
// token total, returning a snapshot of the resulting counters. Sub-agents run
// in parallel and all call it, so the counters are updated under mu and the
// caller emits the returned snapshot (captured under the same lock) to keep
// every field consistent and free of data races.
func (d *Driver) record(url string) (sources int, tokens int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sources++
	if d.counted == nil {
		d.counted = map[string]bool{}
	}
	d.counted[tools.CanonicalURL(url)] = true
	return d.sources, d.syncUsageLocked()
}

// syncUsageLocked pulls the running token total from the assistant. It must be
// called with mu held.
func (d *Driver) syncUsageLocked() int {
	d.tokens = d.Agent.TokensUsed()
	return d.tokens
}

// syncUsage refreshes the counters after the phases that run outside the
// per-source loop (analyze, fact-check, summarize), so the completion card and
// the exported metadata account for every call the run made.
func (d *Driver) syncUsage() (sources int, tokens int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sources, d.syncUsageLocked()
}

// startKeyReader launches the background goroutine that reads keys and applies
// them. Each directive takes effect where it is read rather than being queued
// for the pipeline to notice: a queued cancel cannot interrupt the model call
// it is meant to abort.
func (d *Driver) startKeyReader() {
	d.keysDone = make(chan struct{})
	go func() {
		defer close(d.keysDone)
		if d.Input == nil {
			return
		}
		for {
			k, err := readKey(d.Input)
			if err != nil {
				return
			}
			// Esc first closes a phase's view the reader opened: pressed to
			// go back from it, it must not cancel the run behind it.
			if k.Key == KeyEsc && d.frame != nil && d.frame.ClosePhase() {
				d.disarmCancel()
				continue
			}
			d.applyKey(k)
		}
	}()
}

// applyKey acts on one key read during the run. Ctrl-C cancels at once,
// as an interrupt does in any shell; Esc asks first once the research is
// over (confirmCancel).
func (d *Driver) applyKey(k Keystroke) {
	switch k.Key {
	case KeyCtrlC:
		d.cancelRun()
	case KeyEsc:
		if d.confirmCancel() {
			d.cancelRun()
		}
	default:
		d.disarmCancel()
		if d.frame != nil {
			frameKey(d.frame, k)
		}
	}
}

func (d *Driver) cancelRun() {
	if d.cancel != nil {
		d.cancel()
	}
}

// cancelArm is how long a first Esc after the research waits for the
// second one before the warning goes.
const cancelArm = 5 * time.Second

// costlyToCancel reports whether cancelling in phase throws away model
// work a resume cannot get back. A checkpoint keeps the plan and the
// pages read; everything from the analysis on is asked again, and is most
// of a run's tokens and time, so one stray Esc there used to cost nearly
// the whole run.
func costlyToCancel(phase string) bool {
	switch phase {
	case "Analyze", "Fact-Check", "Summarize":
		return true
	}
	return false
}

// CancelWarning is what the first Esc after the research says, and the
// page's cancel button after its first click: what cancelling loses.
// resumable is false for a run that saves no checkpoint (a replay).
func CancelWarning(resumable bool) string {
	if !resumable {
		return "press esc again to cancel: the analysis will be lost"
	}
	return "press esc again to cancel: a resume keeps the searches, the analysis and fact-check start over"
}

// confirmCancel reports whether an Esc cancels now: always before the
// analysis, and after it only as the second press within cancelArm. A
// first press shows the warning on the frame instead.
func (d *Driver) confirmCancel() bool {
	if !costlyToCancel(d.currentPhase()) {
		return true
	}
	now := d.now()
	if !d.cancelArmed.IsZero() && now.Before(d.cancelArmed) {
		return true
	}
	d.cancelArmed = now.Add(cancelArm)
	if d.frame != nil {
		d.frame.WarnCancel(CancelWarning(!d.noCheckpoint), d.cancelArmed)
	}
	return false
}

// disarmCancel forgets a first Esc: any other key means the reader moved
// on, and the next Esc asks again.
func (d *Driver) disarmCancel() {
	if d.cancelArmed.IsZero() {
		return
	}
	d.cancelArmed = time.Time{}
	if d.frame != nil {
		d.frame.WarnCancel("", time.Time{})
	}
}

// liveFrame is what the keys change on the live frame: the Renderer.
type liveFrame interface {
	ToggleActivity()
	OpenTopic(n int)
	Click(x, y int)
	ClosePhase() bool
	Scroll(rows int)
	ScrollPage(dir int)
	// WarnCancel shows msg in place of the hints until until; an empty
	// msg takes it away.
	WarnCancel(msg string, until time.Time)
}

// frameKey applies a key read during the run to the live frame.
func frameKey(f liveFrame, k Keystroke) {
	switch {
	case k.Key == KeyA:
		f.ToggleActivity()
	case k.Key == KeyClick:
		f.Click(k.X, k.Y)
	case k.Key >= '1' && k.Key <= '9':
		f.OpenTopic(int(k.Key - '0'))
	default:
		scrollFrame(f, k.Key)
	}
}

// scrollFrame scrolls an open phase's view by the key's rows.
func scrollFrame(f liveFrame, k Key) {
	switch k {
	case KeyUp:
		f.Scroll(-1)
	case KeyDown:
		f.Scroll(1)
	case KeyWheelUp:
		f.Scroll(-3)
	case KeyWheelDown:
		f.Scroll(3)
	case KeyPageUp:
		f.ScrollPage(-1)
	case KeyPageDown:
		f.ScrollPage(1)
	}
}

// claimSource reserves a URL for the caller, reporting false when another
// sub-agent has already taken it. An empty URL is never deduplicated: there is
// no identity to compare, so the finding is kept on its content. names are the
// other identities of a paper (paperKeys): one taken takes the page.
func (d *Driver) claimSource(url string, names ...string) bool {
	if strings.TrimSpace(url) != "" {
		names = append([]string{url}, names...)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.citedURLs == nil {
		d.citedURLs = map[string]bool{}
	}
	fresh := true
	for _, n := range names {
		key := tools.CanonicalURL(n)
		fresh = fresh && !d.citedURLs[key]
		d.citedURLs[key] = true
	}
	return fresh
}

// claimFor is claimSource for the sub-agent of topic. Parallel sub-agents that
// find one page race for it, and the one that gets it spends its budget where
// the other goes on to its next query. A replay's race can end the other way,
// so it takes the recorded run's outcome where the trace has one.
func (d *Driver) claimFor(topic, url string, names ...string) bool {
	fresh := d.claimSource(url, names...)
	if p, ok := d.Agent.(interface {
		RecordedClaim(topic, url string) (fresh, ok bool)
	}); ok {
		if was, known := p.RecordedClaim(topic, url); known {
			fresh = was
		}
	}
	if r, ok := d.Agent.(interface {
		NoteClaim(topic, url string, fresh bool)
	}); ok {
		r.NoteClaim(topic, url, fresh)
	}
	return fresh
}

// noteInFull records a page read in full, for haveInFull, and a paper's under
// its other names too.
func (d *Driver) noteInFull(url string, names ...string) {
	for _, n := range names {
		d.aliasURL(n, url)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inFull == nil {
		d.inFull = map[string]bool{}
	}
	for _, n := range append([]string{url}, names...) {
		d.inFull[tools.CanonicalURL(n)] = true
	}
}

// haveInFull reports whether the run already read url in full. The search
// tool asks it from its own goroutines.
func (d *Driver) haveInFull(url string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.inFull[tools.CanonicalURL(url)]
}

// noteKnown reports the pages a search found that the run already had, as
// the duplicates they are, and records the query on each. It returns how many.
func (d *Driver) noteKnown(id, query string, known []agent.SkippedSource) int {
	for _, k := range known {
		d.emit(Event{Type: Verify, URL: k.URL, Domain: k.Domain, Status: "duplicate", SubID: id,
			Line: "= " + k.Domain + " already cited"})
		d.paperKnown(k)
		d.mu.Lock()
		if d.foundAgain == nil {
			d.foundAgain = map[string][]string{}
		}
		key := d.sourceKeyLocked(k.URL)
		d.foundAgain[key] = append(d.foundAgain[key], query)
		d.mu.Unlock()
		d.markRefound(id)
	}
	return len(known)
}

// markRefound records that sub-agent id found a page another had cited.
func (d *Driver) markRefound(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refoundBy == nil {
		d.refoundBy = map[string]int{}
	}
	d.refoundBy[id]++
}

// refound reports whether sub-agent id found pages another had cited.
func (d *Driver) refound(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.refoundBy[id] > 0
}

// withFoundAgain carries the queries noteKnown recorded onto their pages.
func (d *Driver) withFoundAgain(findings []agent.Finding) []agent.Finding {
	d.mu.Lock()
	defer d.mu.Unlock()
	// A paper's page can have moved to a better copy since.
	again := map[string][]string{}
	for key, qs := range d.foundAgain {
		at := d.resolveKeyLocked(key)
		again[at] = append(again[at], qs...)
	}
	for i := range findings {
		f := &findings[i]
		// Sorted: sub-agents record these as they finish, in whatever order
		// that is, and two runs that found the same pages wrote different
		// also_found_by lists.
		for _, q := range slices.Sorted(slices.Values(again[tools.CanonicalURL(f.URL)])) {
			if q != f.Query && !slices.Contains(f.AlsoFoundBy, q) {
				f.AlsoFoundBy = append(f.AlsoFoundBy, q)
			}
		}
	}
	return findings
}

// stopKeys closes the input, which ends the key reader, and reports whether
// it still holds the terminal. The reader runs through the report and the
// exports, and only once it has stopped is the terminal free for what is
// typed next. One that does not stop (a line reader parked on stdin) still
// holds it.
func (d *Driver) stopKeys() (held bool) {
	d.releaseTerminal()
	if d.keysDone != nil {
		select {
		case <-d.keysDone:
		case <-time.After(time.Second):
			return true
		}
	}
	return false
}

// releaseTerminal restores the terminal mode the Input was opened over. It is
// safe to call more than once, and ui.Run closes the same Input again when the
// run ends.
func (d *Driver) releaseTerminal() {
	if d.Input != nil {
		d.Input.Close()
	}
}

// Run drives the full pipeline for plan and returns the final research result.
func (d *Driver) Run(ctx context.Context, plan *Plan) (*agent.ResearchResult, error) {
	if plan.Report.Images && plan.Instant {
		return nil, fmt.Errorf("instant runs are text-only: turn images off or select a checked depth")
	}
	if plan.Report.Images && !d.noCheckpoint {
		if err := agent.VerifyVision(ctx, d.Agent); err != nil {
			return nil, err
		}
	}
	return d.run(ctx, plan)
}

func (d *Driver) run(ctx context.Context, plan *Plan) (*agent.ResearchResult, error) {
	d.startTime, d.papers = d.now(), papersOf(plan)
	if d.noPapers != nil && d.noPapers(plan) {
		d.papers = paperUse{}
	}
	// Esc cancels the run, which needs a context the key reader can cancel.
	// Without deriving one here d.cancel stays nil and the key does nothing.
	ctx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	defer cancel()
	if d.Input != nil {
		d.startKeyReader()
	}
	if !plan.Instant {
		d.emit(Event{Type: Phase, Phase: "Plan", Detail: "Planning research scope"})
	}
	d.emit(Event{Type: Phase, Phase: "Research", Detail: "Running sub-agents"})

	// The pages the reader chose to revisit are read first, so a search
	// that finds one has it already, and they take their share of the
	// budget before the sub-topics divide the rest.
	rctx := ctx
	if len(plan.Revisit) > 0 {
		rctx = d.stage(ctx, "Revisits")
	}
	revisited, err := d.revisit(rctx, plan)
	if err != nil {
		return nil, err
	}
	findings, uncovered := d.research(d.stage(ctx, researchStage), afterRevisits(plan, len(revisited)), revisited...)
	if res, stop, err := d.afterResearch(ctx, plan, findings); stop {
		return res, err
	}
	if plan.Instant {
		return d.answer(ctx, plan, findings)
	}
	findings, uncovered = d.followUp(ctx, plan, findings, uncovered)
	if res, stop, err := d.halted(ctx, plan, findings, followUpsStage, "the analysis"); stop {
		return res, err
	}

	d.emit(Event{Type: Phase, Phase: "Analyze", Detail: "Synthesizing findings into an answer"})
	analysis, err := d.analyze(d.stage(ctx, "Analyze"), plannedEvidencePrompt(plan, findings, uncovered))
	if err != nil {
		return d.partial(ctx, plan, findings, nil, nil, nil, "analysis failed", err)
	}
	checkAnalysis(analysis, findings)
	d.emit(Event{Type: Info, Phase: "Analyze", Detail: analysisOutcome(analysis)})

	// What this phase can honestly claim depends on where the "sources" came
	// from. With no search backend configured the model supplied the findings,
	// the URLs and the page text, so checking an answer against them is a
	// self-consistency pass with no contact with the world — and saying
	// "verified" for it would be the pipeline's single most misleading word.
	retrieved := sourcesRetrieved(findings)
	d.emit(Event{Type: Phase, Phase: "Fact-Check", Detail: factCheckDetail(findings)})
	// Fact-checking is a verification pass over an answer that already
	// exists. If it fails there is still a complete, citable report to
	// deliver, so the failure is surfaced and the run continues rather than
	// discarding every search and the analysis behind it.
	question := statedQuestion(plan)
	analysis.Question = question
	fcCtx := d.stage(ctx, "Fact-Check")
	fc, checkErr := d.factCheckAll(fcCtx, analysis, findings, retrieved)
	// The fetched pages' texts, read once for the verdicts' quotes and the
	// report's: each keeps the normalised forms it was compared in.
	pages := fetchedPages(findings)
	// A sweep that answered with judgements is used only where it changes
	// a verdict: kept by their IDs, a claim it calls supported (which its
	// prompt says to leave out), a quote no page holds, or a contradiction
	// of a claim already not supported all left its bill counted as used.
	// One that rightly found nothing answered with no judgements, and has
	// no bill here.
	bill := sweepBill(fc)
	if n := applySweepContradictions(analysis, fc, findings, pages); n > 0 {
		d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
			"cross-source sweep surfaced %d %s", n, plural(n, "contradiction", "contradictions"))})
	} else {
		agent.Waste(fcCtx, bill)
	}
	d.recheckContradictions(fcCtx, analysis, fc, findings, pages)
	findings, pages = d.resolveConflicts(fcCtx, plan, analysis, fc, findings, pages)
	d.applyVerdicts(analysis, fc, checkErr, findings, pages)
	d.rescueQuotes(fcCtx, analysis, fc, checkErr, findings, pages)
	d.conflicts.settle(analysis)
	d.recoverMissingPremises(fcCtx, analysis, fc)
	d.repairAndRedraw(fcCtx, question, analysis, fc, findings, pages)

	budget := pageBudgetFor(plan, analysis, fc, findings, d.expectedImages(plan, findings, checkErr))
	summary, err := d.writeReport(ctx, plan, analysis, fc, findings, pages, budget)
	if err != nil {
		return d.partial(ctx, plan, findings, analysis, fc, checkErr, reportFailed, err)
	}
	// The summarizer writes prose, so it reports no confidence of its own.
	// Without the run's the report prints a bare "Confidence:" line and the
	// exports record an empty string.
	if summary.Confidence == "" || checkedDown(analysis, fc, checkErr) {
		summary.Confidence = runConfidence(analysis, fc, checkErr)
	}
	return d.finishChecked(ctx, plan, summary, analysis, fc, findings, checkErr, budget), nil
}

func (d *Driver) finishChecked(ctx context.Context, plan *Plan, summary *agent.Summary, analysis *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, checkErr error, budget pageBudget) *agent.ResearchResult {
	var images *agent.ImageSelection
	if plan.Report.Images {
		images = d.selectImages(ctx, plan, summary, findings, checkErr, budget.imageLimit(plan.Report))
		images.Planned = budget.images
	}
	return d.finish(&agent.ResearchResult{
		Images:   images,
		Question: plan.Question, Title: plan.Title, Findings: findings, Analysis: analysis, FactCheck: fc, Summary: summary,
		Clarifications: plan.Clarifications,
	})
}

// writeReport is the Summarize phase: the report call on the checked
// analysis, in the plan's shape, with the program's own sections put in.
// Reshape runs it alone on a saved run. budget is what a page target
// leaves the explanation, zero without one.
func (d *Driver) writeReport(ctx context.Context, plan *Plan, analysis *agent.Analysis, fc *agent.FactCheckResult,
	findings []agent.Finding, pages map[string]*pageText, budget pageBudget) (*agent.Summary, error) {
	d.emit(Event{Type: Phase, Phase: "Summarize", Detail: "Writing the report"})
	// The shape goes after either input, checked or prose, and is nothing
	// for the standard report, whose input stays as it was.
	from, note := analysis, ""
	if n := shortClaimCount(plan.Report, budget.words); n > 0 {
		from = shortened(analysis, findings, n)
		note = bothSidesNote(from)
	}
	prompt := summarizePrompt(statedQuestion(plan), from, fc, findings, sourcesRetrieved(findings)) + note + reportShape(plan.Report, budget.words)
	ctx = d.stage(ctx, "Summarize")
	summary, err := d.Agent.Summarize(ctx, prompt)
	if err != nil {
		return nil, err
	}
	// Most of a report is less than all of the checked claims.
	if summary.CutOff && !d.keepCutOff && hasFallback(analysis, fc, nil) {
		agent.Waste(ctx, summary.Billed)
		return nil, errReportCutOff
	}
	if strings.TrimSpace(summary.Report) == "" {
		return nil, errNoReport
	}
	summary.Report = strings.TrimSpace(summary.Report)
	summary = withAnswer(summary, analysis)
	d.lint(summary, "Summarize", decidedAnswer(analysis), findings)
	passages := d.savedPassages
	if passages == nil {
		passages = runPassages(fc, findings)
	}
	// The program's part, whose quotes and links are its own.
	table := planTable(plan, analysis, fc, passages)
	written := withComparison(&agent.Summary{Report: decidedAnswer(analysis)}, analysis, table).Report
	summary = withFigures(withComparison(summary, analysis, table), analysis)
	summary.PagesAsked = plan.Report.Pages
	d.checkQuotes(summary, plan.Question, pages, written)
	if len(analysis.Claims) == 0 && !malformed(analysis) {
		summary.Report = zeroClaimNotice(fc, nil) + summary.Report
	}
	return summary, nil
}

// ConfidenceUnchecked is an instant run's confidence: its answer had no
// fact-check to be rated by, and "high" or "low" would claim one.
const ConfidenceUnchecked = "unchecked"

// answer ends an instant run: one call writes the report from the findings,
// in place of the analysis, the fact-check and the report call. Pages with
// zero lexical overlap against the question's derived terms were already
// rejected during research before claiming or citing them, so off-topic
// scrapes never inflate source counts or waste an answer call. The quote check
// still runs, since it is the program's and costs no call: a quote in no
// fetched page loses its quotation marks.
func (d *Driver) answer(ctx context.Context, plan *Plan, findings []agent.Finding) (*agent.ResearchResult, error) {
	if len(findings) == 0 {
		if n := d.droppedInstant(); n > 0 {
			return nil, fmt.Errorf("no relevant evidence found: fetched %s had no overlap with the question", sourceCount(n))
		}
		return nil, errors.New("no relevant evidence found to answer the question")
	}
	d.emit(Event{Type: Phase, Phase: "Answer", Detail: "Answering from " + sourceCount(len(findings))})
	summary, err := d.Agent.Answer(d.stage(ctx, "Answer"), answerPrompt(statedQuestion(plan), findings))
	if err != nil {
		return d.partial(ctx, plan, findings, nil, nil, nil, "answer failed", err)
	}
	d.lint(summary, "Answer", "", findings)
	cleanAnswerSummary(summary)
	d.checkQuotes(summary, plan.Question, fetchedPages(findings), "")
	summary.Report = instantNote(len(findings)) + summary.Report
	summary.Confidence = ConfidenceUnchecked
	return d.finish(&agent.ResearchResult{
		Question: plan.Question, Title: plan.Title, Findings: findings, Summary: summary,
		Clarifications: plan.Clarifications, Instant: true,
	}), nil
}

func (d *Driver) droppedInstant() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.instantDropped
}

// instantTopicTerms returns the relevance terms for an instant sub-topic:
// its own terms when present, otherwise terms derived from the question.
func instantTopicTerms(question string, sub agent.SubTopic) []string {
	if len(sub.Terms) > 0 {
		return sub.Terms
	}
	return tools.QuestionTerms(question)
}

// answerPrompt formats an instant run's question and plain excerpts without
// analyzer passage tags, research-plan boilerplate or Summarize's word target.
func answerPrompt(question string, findings []agent.Finding) string {
	var sb strings.Builder
	sb.WriteString("Question: ")
	sb.WriteString(question)
	sb.WriteString("\n\nFindings:\n")
	writeFindings(&sb, findings)
	sb.WriteString("\nKeep the answer concise and proportional to the question; do not pad to a word target. No tables: everything in prose.\n")
	return sb.String()
}

// instantNote opens an instant report: the reader must not take it for a
// checked one, and the confidence line alone said so in one word.
func instantNote(sources int) string {
	return "_Instant answer, written from " + sourceCount(sources) + " in one pass and not fact-checked._\n\n"
}

// runConfidence is the run's confidence: the analyzer's own rating, made
// before the check, or low where the check took it down (checkedDown). Run
// and partial decided it each in its own words, and partial, missing the
// check's error, kept "high" over an answer a partly failed check had left
// unverified when the report could not be written.
func runConfidence(a *agent.Analysis, fc *agent.FactCheckResult, checkErr error) string {
	if checkedDown(a, fc, checkErr) {
		return "low"
	}
	return a.Confidence
}

// checkedDown reports whether the fact-check leaves the analyzer's
// confidence standing on nothing: an analysis with no claims gave the check
// nothing to verify, a check that did not run approved nothing whatever the
// analyzer thought of its own answer, one that left a share of the claims
// unverified is not the answer it was confident in, and one that approved
// none of the answer leaves no answer to be confident in.
func checkedDown(a *agent.Analysis, fc *agent.FactCheckResult, checkErr error) bool {
	return a == nil || len(a.Claims) == 0 || fc == nil || checkErr != nil || nothingApproved(a)
}

// nothingApproved reports whether the analysis stated an answer and the
// fact-check let none of it stand. Its confidence was the analyzer's, rated
// before the check: a report whose answer section says nothing was
// established printed "Confidence: high" beneath it.
func nothingApproved(a *agent.Analysis) bool {
	return len(units(a)) > 0 && len(approvedUnits(a)) == 0
}

// lint takes out of what the model wrote of a report, all but head, the
// citations that name none of the run's sources, sends those that name one by
// another address to the page the run read (lintCitations), and says how many
// there were.
func (d *Driver) lint(summary *agent.Summary, phase, head string, findings []agent.Finding) {
	lintSummary(summary, head, findings)
	moved := 0
	for _, r := range summary.Repairs {
		moved += btoi(r.Kind == repairAddress)
	}
	if moved > 0 {
		d.emit(Event{Type: Info, Phase: phase, Detail: fmt.Sprintf(
			"%d %s to another address of a source: now to the page the run read", moved, plural(moved, "link went", "links went"))})
	}
	if n := len(summary.Repairs) - moved; n > 0 {
		d.emit(Event{Type: Info, Phase: phase, Detail: fmt.Sprintf(
			"%d %s of the run's sources: taken out of the report", n, plural(n, "citation names none", "citations name none"))})
	}
}

// checkQuotes holds the summarizer's quotations to the fetched pages (see
// unquoteUnfound) and says how many it found in none. The question counts
// as a source: the summarizer quotes what it was asked. The analysis's own
// words do not, claims or conclusions: they are its account of the sources,
// and quoted beside a source's link they read as the source's words. In the
// runs measured that was the commonest quotation no source wrote, and
// accepting the conclusions' wording let four of them stand to spare one
// quotation of a conclusion.
// With no fetched page there is nothing to hold a quote to, and a run
// without search is reported unverified already.
//
// written is the answer section the program put at the top of the report
// (withAnswer), which is not checked: it is the program's, not the
// summarizer's. The check runs after withAnswer, on what the reader gets:
// run before it, the quotes in an answer section the summarizer wrote anyway
// were counted, then dropped with the section.
func (d *Driver) checkQuotes(summary *agent.Summary, question string, pages map[string]*pageText, written string) {
	if len(pages) == 0 {
		return
	}
	pages = maps.Clone(pages)
	pages["question:"] = newPageText(question)
	head, body := "", summary.Report
	if written != "" && strings.HasPrefix(body, written) {
		head, body = body[:len(written)], body[len(written):]
	}
	report, n := unquoteUnfound(body, pages)
	if n == 0 {
		return
	}
	summary.Report = head + report
	// The executive summary was cut from the report before it was checked,
	// and kept the marks the report lost wherever the decided answer does not
	// replace it: the JSON export's executive_summary, and a report body that
	// no longer opened with it printed the paragraph twice.
	if head == "" {
		summary.Executive, _ = unquoteUnfound(summary.Executive, pages)
	}
	d.emit(Event{Type: Info, Phase: "Summarize", Detail: fmt.Sprintf(
		"%d quoted %s in no fetched page: shown without quotation marks", n, plural(n, "passage is", "passages are"))})
}

// applyVerdicts holds the analysis to the fact-check (see govern) and says
// how it went: how many claims passed, and which did not only because their
// quote was not found, the number to watch for the check being too strict.
func (d *Driver) applyVerdicts(a *agent.Analysis, fc *agent.FactCheckResult, fcErr error, findings []agent.Finding,
	pages map[string]*pageText) {
	unknown := govern(a, fc, fcErr, findings, pages)
	if len(unknown) > 0 {
		d.emit(Event{Type: Error, Phase: "Fact-Check",
			Detail: "fact-check judged claims the analysis does not make, ignored: " + strings.Join(unknown, ", ")})
	}
	if len(a.Claims) == 0 {
		return
	}
	var supported, unlocated int
	for _, c := range a.Claims {
		supported += btoi(c.Status == statusSupported)
		unlocated += btoi(strings.HasPrefix(c.Note, "quote_not_located"))
	}
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
		"%d of %d claims supported (%d with no located quote); %d of %d recommendations and conclusions approved",
		supported, len(a.Claims), unlocated, len(approvedUnits(a)), len(units(a)))})
}

// rescueQuotes makes one focused follow-up call only when the checker marked
// one or more claims supported but a quote was not located verbatim in the
// cited page body. It sends only those claims and high-resolution excerpts of
// only their cited pages, asking for exact contiguous verbatim quotes or a
// downgrade, then re-governs with the same strict quote check.
func (d *Driver) rescueQuotes(ctx context.Context, a *agent.Analysis, fc *agent.FactCheckResult, fcErr error,
	findings []agent.Finding, pages map[string]*pageText) {
	if fc == nil || len(a.Claims) == 0 || ctx.Err() != nil {
		return
	}
	missed, missedSet := unlocatedSupportedClaims(a.Claims)
	if len(missed) == 0 {
		return
	}
	ctx, done, ok := d.optional(ctx, "Fact-Check", "quote recheck")
	if !ok {
		return
	}
	defer done()
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
		"re-checking %d supported %s whose quote was not located verbatim",
		len(missed), plural(len(missed), "claim", "claims"))})
	prompt := quoteRescuePrompt(missed, fc.Verdicts, findings, findingBudget(findings))
	rescued, err := d.factCheck(agent.WithPart(ctx, "quote rescue"), prompt, true)
	if err != nil || rescued == nil {
		return // failed: its attempts are waste already
	}
	if !replaceVerdicts(fc, rescued.Verdicts, missedSet) {
		// Judged only claims it was not asked about, or only
		// recommendations: billed, and nothing of it is used. An answer
		// with no judgement at all was counted where it was parsed.
		if len(rescued.Verdicts)+len(rescued.Inferences) > 0 {
			agent.Waste(ctx, rescued.Billed)
		}
		return
	}
	for i := range a.Claims {
		if a.Claims[i].Status != statusUnsourced && a.Claims[i].Computed == "" {
			a.Claims[i].Status, a.Claims[i].Note = "", ""
		}
	}
	d.applyVerdicts(a, fc, fcErr, findings, pages)
}

func unlocatedSupportedClaims(claims []agent.Claim) ([]agent.Claim, map[string]bool) {
	var missed []agent.Claim
	missedSet := map[string]bool{}
	for _, c := range claims {
		if strings.HasPrefix(c.Note, "quote_not_located") {
			missed = append(missed, c)
			missedSet[c.ID] = true
		}
	}
	return missed, missedSet
}

func replaceVerdicts(fc *agent.FactCheckResult, rescued []agent.Verdict, target map[string]bool) bool {
	byID := map[string]agent.Verdict{}
	for _, v := range rescued {
		if target[v.ID] {
			byID[v.ID] = v
		}
	}
	if len(byID) == 0 {
		return false
	}
	out := make([]agent.Verdict, 0, len(fc.Verdicts))
	seen := map[string]bool{}
	for _, v := range fc.Verdicts {
		if nv, ok := byID[v.ID]; ok {
			if !seen[v.ID] {
				out = append(out, nv)
				seen[v.ID] = true
			}
			continue
		}
		out = append(out, v)
	}
	fc.Verdicts = out
	return true
}

func quoteRescuePrompt(missed []agent.Claim, prior []agent.Verdict, findings []agent.Finding, analyzerBudget int) string {
	priorQuote := priorQuotesByID(prior)
	var sb strings.Builder
	sb.WriteString("You judged the following claim(s) supported, but one or more of your quotes could not be found verbatim in the cited page (recorded page titles may back title or publication-identity claims only, never substantive body findings).\n")
	sb.WriteString("For each claim below, inspect the cited source text carefully: if the page body genuinely supports the whole claim, copy short, exact, contiguous verbatim quote(s) directly from the source text (split separate facts into separate evidence items; never elide or stitch words). Otherwise downgrade the status to partial or insufficient.\n")
	sb.WriteString("Return JSON with \"verdicts\" for these claim IDs only and an empty \"inferences\" list.\n\nClaims:\n")
	writeClaims(&sb, missed)
	for _, c := range missed {
		if qs := priorQuote[c.ID]; len(qs) > 0 {
			fmt.Fprintf(&sb, "  Prior unlocated quote(s) for %s: %s\n", c.ID, agent.Untrusted(strconv.Quote(strings.Join(qs, " | "))))
		}
	}
	sb.WriteString("\nCited source pages (high-resolution excerpts):\n")
	sb.WriteString(evidenceBlockCitedOnly(findings, missed, analyzerBudget, citedEvidenceChars))
	return sb.String()
}

func priorQuotesByID(prior []agent.Verdict) map[string][]string {
	out := map[string][]string{}
	for _, v := range prior {
		for _, e := range v.Evidence {
			if strings.TrimSpace(e.Quote) != "" {
				out[v.ID] = append(out[v.ID], e.Quote)
			}
		}
	}
	return out
}

// recoverMissingPremises checks whether any unit blocked only for an inference
// failure (all cited claims already supported) omitted another supported claim
// already in the run. When candidates exist, it attaches only supported claims
// and re-checks the unit; units that still fail revert to their original claims.
func (d *Driver) recoverMissingPremises(ctx context.Context, a *agent.Analysis, fc *agent.FactCheckResult) bool {
	if fc == nil || ctx.Err() != nil {
		return false
	}
	var ids []string
	origClaims := map[string][]string{}
	origBlocked := map[string]string{}
	for _, u := range blockedUnits(a) {
		if !strings.HasPrefix(u.r.Blocked, followPrefix) {
			continue
		}
		cands := missingPremiseCandidates(u, a)
		if len(cands) == 0 {
			continue
		}
		origClaims[u.id] = slices.Clone(u.r.Claims)
		origBlocked[u.id] = u.r.Blocked
		u.r.Claims = append(slices.Clone(u.r.Claims), cands...)
		ids = append(ids, u.id)
	}
	if len(ids) == 0 {
		return false
	}
	ctx, done, ok := d.optional(ctx, "Fact-Check", "premise recheck")
	if !ok {
		restoreRecoveredPremises(a, ids, origClaims, origBlocked)
		return false
	}
	defer done()
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
		"re-checking %d %s with additional supported premises from this run",
		len(ids), plural(len(ids), "statement", "statements"))})
	recheck, err := d.factCheck(agent.WithPart(ctx, "premise recheck"), inferencePrompt(a, ids, locatedQuotes(a, fc)), true)
	if err != nil || recheck == nil {
		restoreRecoveredPremises(a, ids, origClaims, origBlocked)
		return false
	}
	return applyRecoveredPremises(a, fc, recheck, ids, origClaims, origBlocked)
}

func restoreRecoveredPremises(a *agent.Analysis, ids []string, origClaims map[string][]string, origBlocked map[string]string) {
	for _, id := range ids {
		if u, ok := unitByID(a, id); ok {
			u.r.Claims = origClaims[id]
			u.r.Blocked = origBlocked[id]
		}
	}
}

func applyRecoveredPremises(a *agent.Analysis, fc, recheck *agent.FactCheckResult, ids []string,
	origClaims map[string][]string, origBlocked map[string]string) bool {
	by := map[string][]agent.Inference{}
	for _, inf := range recheck.Inferences {
		by[inf.ID] = append(by[inf.ID], inf)
	}
	claims := map[string]agent.Claim{}
	for _, c := range a.Claims {
		claims[c.ID] = c
	}
	recovered := false
	for _, id := range ids {
		u, ok := unitByID(a, id)
		if !ok {
			continue
		}
		if len(unstatedNonQuestionFigures(u.r, a, claims, a.Question)) == 0 && len(inferenceFailure(by[id])) == 0 {
			u.r.Blocked = ""
			fc.Inferences = append(fc.Inferences, by[id]...)
			recovered = true
			continue
		}
		u.r.Claims = origClaims[id]
		u.r.Blocked = origBlocked[id]
	}
	return recovered
}

// repairAndRedraw runs the repair pass, and draws the charts again when it
// approved a revision: one can settle a disagreement the charts show.
func (d *Driver) repairAndRedraw(ctx context.Context, question string, a *agent.Analysis, fc *agent.FactCheckResult,
	findings []agent.Finding, pages map[string]*pageText) {
	if d.repair(ctx, question, a, fc) {
		verdicts, _ := verdictsByClaim(a, fc)
		drawCharts(a, verdicts, findings, pages)
	}
}

// repair runs the repair pass (see repairPrompt) when the check blocked a
// recommendation and some claims passed: one analyzer call to revise, one
// fact-check call to judge whether the revisions follow from their claims. A
// failure in either leaves the recommendations as the first check left them.
// It reports whether it approved any.
func (d *Driver) repair(ctx context.Context, question string, a *agent.Analysis, fc *agent.FactCheckResult) bool {
	n := len(blockedUnits(a))
	if fc == nil || n == 0 || len(supportedClaims(a)) == 0 || ctx.Err() != nil {
		return false
	}
	ctx, done, started := d.optional(ctx, "Fact-Check", "repair pass")
	if !started {
		return false
	}
	defer done()
	ctx = d.stage(ctx, "Revise")
	d.emit(Event{Type: Phase, Phase: "Fact-Check", Detail: fmt.Sprintf("Revising %d statements the check did not approve", n)})
	rev, err := d.Agent.Analyze(ctx, repairPrompt(question, a))
	if err != nil {
		d.emit(Event{Type: Error, Phase: "Fact-Check", Detail: "repair pass failed, keeping the check's result: " + err.Error()})
		return false
	}
	added := acceptRevisions(a, rev)
	if len(added) == 0 {
		// Billed, and no revision the run can use: the answer is dropped.
		agent.Waste(ctx, rev.Billed)
		return false
	}
	a.Question = question
	toCheck := prefilterRevisions(a, added)
	if len(toCheck) > 0 && !d.recheckRevisions(ctx, a, toCheck, fc) {
		return false
	}
	var ok int
	for _, id := range added {
		u, _ := unitByID(a, id)
		ok += btoi(u.r != nil && u.r.Blocked == "")
	}
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf("%d of %d revisions approved", ok, len(added))})
	return ok > 0
}

func prefilterRevisions(a *agent.Analysis, added []string) []string {
	claims := map[string]agent.Claim{}
	for _, c := range a.Claims {
		claims[c.ID] = c
	}
	var toCheck []string
	for _, id := range added {
		if u, ok := unitByID(a, id); ok {
			if u.r.Blocked != "" {
				continue // repeats an approved unit (see acceptRevisions)
			}
			if reasons := unstatedNonQuestionFigures(u.r, a, claims, a.Question); len(reasons) > 0 {
				u.r.Blocked = strings.Join(reasons, "; ")
				continue
			}
		}
		toCheck = append(toCheck, id)
	}
	return toCheck
}

func (d *Driver) recheckRevisions(ctx context.Context, a *agent.Analysis, toCheck []string,
	fc *agent.FactCheckResult) bool {
	recheck, err := d.factCheck(ctx, inferencePrompt(a, toCheck, locatedQuotes(a, fc)), true)
	if err != nil {
		for _, id := range toCheck {
			if u, ok := unitByID(a, id); ok {
				u.r.Blocked = "fact_check_unavailable: " + err.Error()
			}
		}
		d.emit(Event{Type: Error, Phase: "Fact-Check", Detail: "checking the revisions failed: " + err.Error()})
		return false
	}
	judgeRevisions(a, toCheck, fc, recheck)
	// Judged, but none of the revisions it was asked about: billed, and
	// nothing of it is used. An answer with no judgement at all was
	// counted where it was parsed.
	if recheck != nil && len(recheck.Verdicts)+len(recheck.Inferences) > 0 &&
		len(asked(recheck.Inferences, toCheck, inferenceID)) == 0 {
		agent.Waste(ctx, recheck.Billed)
	}
	return true
}

// analysisOutcome says what the analysis came to, the row its phase's view
// ends on: a provider that streams no reasoning left that view the model's
// name and nothing it concluded.
func analysisOutcome(a *agent.Analysis) string {
	s := fmt.Sprintf("%d claims, %d recommendations, %d conclusions",
		len(a.Claims), len(a.Recommendations), len(a.Conclusions))
	if a.Confidence != "" {
		s += ", confidence " + a.Confidence
	}
	if n := len(a.Gaps); n > 0 {
		s += fmt.Sprintf("; %d %s left open", n, plural(n, "gap", "gaps"))
	}
	return s
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// analyze runs the analysis, asking once more when the output is malformed:
// no claims, nothing to govern and no prose answer either, only JSON (a
// model returned {"/": "placeholder"}). Taken as it is, the report falls
// back to prose no check has seen. A model that answers in prose without
// the structure is not asked again, since it would pay a call on every run
// for the same prose; a second malformed answer is kept.
func (d *Driver) analyze(ctx context.Context, prompt string) (*agent.Analysis, error) {
	a, err := d.Agent.Analyze(ctx, prompt)
	if err != nil || !malformed(a) {
		return a, err
	}
	d.emit(Event{Type: Info, Phase: "Analyze", Detail: "the analysis returned no claims; asking once more"})
	again, err2 := d.Agent.Analyze(ctx, prompt)
	if err2 == nil && !malformed(again) {
		agent.Waste(ctx, a.Billed) // replaced whole
		return again, nil
	}
	if err2 == nil {
		agent.Waste(ctx, again.Billed) // malformed too: the first is kept
	}
	return a, nil
}

// factCheck runs the fact-check, asking once more when it was given claims
// and judged none of them: no verdict and no inference. A replay's check
// reasoned through all twenty claims for a minute and then answered with
// nothing that parsed as a verdict; govern read that as twenty claims the
// sources could not settle, and the run reported "0 of 20 claims supported"
// with no error, as if the evidence had failed. Empty twice, it is a check
// that did not run, and the run says so instead.
func (d *Driver) factCheck(ctx context.Context, prompt string, claims bool) (*agent.FactCheckResult, error) {
	fc, err := d.Agent.FactCheck(ctx, prompt)
	// A contradiction sweep legitimately returns {"verdicts":[]} when no
	// uncited source contradicts any claim: never retry it as an empty reply.
	if err != nil || !claims || !judgedNothing(fc) || isContradictionSweepPrompt(prompt) || ctx.Err() != nil {
		return fc, err
	}
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: "the fact-check returned no verdicts; asking once more"})
	again, err := d.Agent.FactCheck(ctx, prompt)
	if err != nil || !judgedNothing(again) {
		return again, err
	}
	return nil, errors.New("it returned no verdicts, twice")
}

// judgedNothing reports a fact-check with no verdict and no inference.
func judgedNothing(fc *agent.FactCheckResult) bool {
	return fc == nil || len(fc.Verdicts) == 0 && len(fc.Inferences) == 0
}

// malformed reports an analysis with no structure and no prose answer.
func malformed(a *agent.Analysis) bool {
	if a == nil {
		return false
	}
	answer := strings.TrimSpace(a.Answer)
	return len(a.Claims) == 0 && len(units(a)) == 0 && (answer == "" || strings.HasPrefix(answer, "{"))
}

// searchNeedsSetting reports whether the last search that failed ended on a
// setting to fix.
func (d *Driver) searchNeedsSetting() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return tools.SettingStopped(d.searchErr)
}

func (d *Driver) isSearchDown() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.searchDown
}

// engineOutage is why the engine gives no answer, whether or not other pages
// stood in for its results; "" when it does.
func (d *Driver) engineOutage() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.engineOut
}

// thinSearch is why the run's evidence is too thin to call complete, or ""
// when it is not: more searches gave nothing than gave something. Public
// SearXNG instances refusing a run left one off-topic snippet standing, and
// the report built on it read like any other — its claims "supported" by
// the only source there was. A search answered with only off-topic results
// counts with the refused ones: it delivered as little.
func (d *Driver) thinSearch() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	wasted := d.searchesFailed + d.searchesEmpty
	if wasted <= d.searchesOK-d.searchesEmpty {
		return ""
	}
	var why []string
	if d.searchesFailed > 0 {
		why = append(why, fmt.Sprintf("%d failed: %s", d.searchesFailed, tools.SearchStatus(d.searchErr)))
	}
	if d.searchesEmpty > 0 {
		why = append(why, fmt.Sprintf("%d found nothing on the subject", d.searchesEmpty))
	}
	return fmt.Sprintf("%d of %d searches gave nothing (%s)",
		wasted, d.searchesFailed+d.searchesOK, strings.Join(why, ", "))
}

// minEvidence is the fewest sources a run whose search mostly failed is
// analysed from. Below it the analysis, fact-check, revision and report
// were five model calls and a minute spent on one off-topic snippet, ending
// in a report marked incomplete anyway.
const minEvidence = 3

// thinEvidence is the run's error when search mostly failed and left too
// few sources to analyse.
func (d *Driver) thinEvidence(findings []agent.Finding) error {
	why := d.thinSearch()
	if why == "" || len(findings) >= minEvidence {
		return nil
	}
	d.mu.Lock()
	public := tools.PublicSearchRefused(d.searchErr)
	d.mu.Unlock()
	if !public {
		return fmt.Errorf("too little evidence to analyse: %s, leaving %s", why, sourceCount(len(findings)))
	}
	f := &Failure{Problem: "too little evidence to analyse", Cause: fmt.Errorf("%s, leaving %s", why, sourceCount(len(findings)))}
	publicRefusal(f, "results were thin")
	return f
}

func sourceCount(n int) string {
	if n == 1 {
		return "1 source"
	}
	return fmt.Sprintf("%d sources", n)
}

// finish stamps a result with the run's final counters and announces it.
func (d *Driver) finish(result *agent.ResearchResult) *agent.ResearchResult {
	sources, tokens := d.syncUsage()
	if why := d.incompleteReason(result); why != "" {
		if result.Error == "" {
			d.emit(Event{Type: Error, Detail: incompletePrefix + why})
			markIncomplete(result, why)
		} else if strings.HasPrefix(result.Error, reportFailed) {
			// Its placeholder report says why already; the reason is kept
			// for the report Reshape writes in its place.
			result.Error += "; " + incompletePrefix + why
		}
	}
	result.Tokens, result.Timestamp = tokens, d.now()
	result.CostUSD, result.SearchCostUSD = spentUSD(d.Agent)
	result.Domains = d.domains
	result.Stages = d.stageStats()
	if m, ok := d.Agent.(interface{ ModelInfo() (string, string) }); ok {
		result.Model, result.Provider = m.ModelInfo()
	}
	if m, ok := d.Agent.(interface{ Harness() string }); ok {
		result.Harness = m.Harness()
	}
	if m, ok := d.Agent.(interface{ ServedModels() []string }); ok {
		result.ServedBy = m.ServedModels()
	}
	// Last: the sites, the model and the harness are printed in the report,
	// and a line more can move its end onto another page.
	result.PDFPages = reportPages(result)
	d.emit(Event{Type: Report, Phase: "Report", Detail: "Research complete",
		Tokens: tokens, Sources: sources, CostUSD: result.CostUSD, SearchCostUSD: result.SearchCostUSD})
	return result
}

// The reasons a run is incomplete, as its Error words them: Reshape reads
// them back from the saved run.
const (
	reportFailed = "report writing failed"
	// web's compare reads this one too, to tell a report from a notice.
	incompletePrefix     = "incomplete research: "
	emptyAnalysisWhy     = "the analysis stated no claims, so nothing was fact-checked"
	emptyProseCheckedWhy = "the analysis was malformed with no structured claims; fallback prose verdicts ran"
	noClaimsNote         = "_Nothing was fact-checked: the analysis stated no claims._\n\n"
	proseCheckedNote     = "_No structured claims were checked; fallback prose verdicts ran._\n\n"
)

func hasProseVerdicts(fc *agent.FactCheckResult, checkErr error) bool {
	return fc != nil && checkErr == nil && !fc.Raw &&
		(len(fc.Verdicts) > 0 || len(fc.Verified) > 0 || len(fc.Unverified) > 0 || len(fc.Contradictions) > 0)
}

// Why a run does not use what the report call gave: a report the provider did
// not finish, or none.
var (
	errReportCutOff = errors.New("the model's answer was cut off at its output limit")
	errNoReport     = errors.New("the model's answer was empty")
)

func zeroClaimNotice(fc *agent.FactCheckResult, checkErr error) string {
	if hasProseVerdicts(fc, checkErr) {
		return proseCheckedNote
	}
	return noClaimsNote
}

func (d *Driver) incompleteReason(result *agent.ResearchResult) string {
	var parts []string
	if why := d.thinSearch(); why != "" {
		parts = append(parts, why+", so the report rests on "+sourceCount(len(result.Findings)))
	}
	if malformed(result.Analysis) {
		if hasProseVerdicts(result.FactCheck, nil) {
			parts = append(parts, emptyProseCheckedWhy)
		} else {
			parts = append(parts, emptyAnalysisWhy)
		}
	}
	return strings.Join(parts, "; ")
}

// markIncomplete marks a report that rests on too little evidence, why
// saying how little, so that it is not read as a finished one.
func markIncomplete(result *agent.ResearchResult, why string) {
	result.Error = incompletePrefix + why
	if result.Summary == nil {
		return
	}
	result.Summary.Report = "_Incomplete research: " + why +
		". Read it as a lead to check, not an answer._\n\n" + result.Summary.Report
	// An instant answer was rated by nothing; the note above says it is
	// thin, and "low" would read as a check that marked it.
	if !result.Instant {
		result.Summary.Confidence = "low"
	}
}

// partial delivers a run whose analyze or summarize call failed. Those calls
// come last, after every search, scrape and token has been spent; returning
// only the error threw all of it away — no artifact, no history record. A
// deadline or a provider that gave up mid-report still leaves the sources and
// possibly the analysis, so they are delivered, marked incomplete.
//
// A cancellation is the reader stopping the run, not a failure to recover
// from, so it is passed through.
func (d *Driver) partial(ctx context.Context, plan *Plan, findings []agent.Finding,
	analysis *agent.Analysis, fc *agent.FactCheckResult, checkErr error, what string, err error) (*agent.ResearchResult, error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, err
	}
	reason := what + ": " + err.Error()
	d.emit(Event{Type: Error, Detail: reason + " — delivering what the run gathered"})
	if what == reportFailed && hasFallback(analysis, fc, checkErr) {
		sum := fallbackReport(plan, analysis, fc, findings)
		note := "_The report could not be written (" + OneLine(reason) + "). The program put this one together from" +
			" the checked claims, without the report call._\n\n"
		if len(analysis.Claims) == 0 {
			note += zeroClaimNotice(fc, checkErr)
		}
		sum.Report = note + sum.Report
		sum.Confidence, sum.PagesAsked = runConfidence(analysis, fc, checkErr), plan.Report.Pages
		return d.finish(&agent.ResearchResult{
			Question: plan.Question, Title: plan.Title, Findings: findings, Analysis: analysis, FactCheck: fc,
			Summary: sum, Error: reason, Clarifications: plan.Clarifications,
		}), nil
	}
	report, confidence := noticeReport(plan, analysis, fc, checkErr, reason)
	// An instant run is rated by nothing whether its answer call ended or not.
	if plan.Instant {
		confidence = ConfidenceUnchecked
	}
	return d.finish(&agent.ResearchResult{
		Question: plan.Question, Title: plan.Title, Findings: findings, Analysis: analysis, FactCheck: fc,
		// The target asked stays on the card of a run stopped short of its
		// report, a spending cap's included, beside the PDF it did get.
		Summary: &agent.Summary{Report: report, Confidence: confidence, PagesAsked: plan.Report.Pages}, Error: reason,
		Clarifications: plan.Clarifications, Instant: plan.Instant,
	}), nil
}

// noticeReport is what a run says in place of the report it has not got, with
// nothing checked to make one of, and its confidence.
func noticeReport(plan *Plan, analysis *agent.Analysis, fc *agent.FactCheckResult, checkErr error, reason string) (report, confidence string) {
	report = "_The report could not be written (" + reason + ")._\n\n"
	if analysis != nil && len(analysis.Claims) == 0 {
		report += zeroClaimNotice(fc, checkErr)
	}
	confidence = "unknown"
	switch {
	// An analysis that made claims is delivered as its checked decision: its
	// answer prose was written before the fact-check and would bypass it.
	case analysis != nil && (len(analysis.Claims) > 0 || len(units(analysis)) > 0):
		if answer := decidedAnswer(analysis); answer != "" {
			report += answer
		} else {
			report += label(analysis, noApproval(analysis))
		}
		confidence = runConfidence(analysis, fc, checkErr)
	case analysis != nil && malformed(analysis):
		report += decidedAnswer(analysis) + "\nOnly the sources the run gathered remain; the saved report lists them under its citations."
		confidence = runConfidence(analysis, fc, checkErr)
	case analysis != nil:
		report += "The analysis it would have been written from:\n\n" + analysis.Answer
		confidence = runConfidence(analysis, fc, checkErr)
	default:
		report += "Only the sources the run gathered remain; the saved report lists them under its citations."
	}
	if t := comparisonSection(analysis, planTable(plan, analysis, fc, nil)); t != "" {
		report = strings.TrimRight(report, "\n") + "\n\n" + t
	}
	return report, confidence
}

// research runs each sub-topic as a parallel sub-agent and collects findings.
// A sub-agent that fails reports it as an event and the run continues on what
// the others found, so there is no run-level error to return here.
//
// prior are findings the run already has (revisited pages), merged with
// the searches' so a page both have is one source with both queries.
func (d *Driver) research(ctx context.Context, plan *Plan, prior ...agent.Finding) (findings []agent.Finding, uncovered []string) {
	n := len(plan.SubTopics)
	if n == 0 {
		return prior, nil
	}
	// Each sub-agent writes only its own slot, so no lock is needed.
	found := make([][]agent.Finding, n)
	kept := make([]int, n)
	var wg sync.WaitGroup
	perSource := plan.PerTopic()
	// A sub-agent issues one query, so its whole budget is that query's URL
	// allowance. Without this the search tool keeps its own fixed limit and
	// the depth tier cannot widen a run, only narrow it.
	d.Agent.SetSourceBudget(perSource)
	// A page another sub-agent already read in full is not fetched again: it
	// cost a second download and took a slot a new page could have had. Only
	// cited pages count; one another sub-agent judged off-topic, or never
	// reached within its budget, is still fetched by a search it suits.
	d.Agent.SkipSources(d.haveInFull)

	// Concurrency bounds how many sub-agents search at once. Without the
	// semaphore a wide plan opens one connection per sub-topic to SearXNG and
	// the scraper simultaneously, which is what the field exists to prevent.
	limit := d.Concurrency
	if limit <= 0 {
		limit = 1
	}
	sem := make(chan struct{}, limit)

	// Share one sibling tracker across the round's sub-agents so parallel
	// streamed URL-suggestion calls on a serializing local server do not trip
	// errSilent while a sibling is actively streaming.
	ctx = agent.WithSiblingTracker(ctx, agent.NewSiblingTracker())
	for i, sub := range plan.SubTopics {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int, sub agent.SubTopic) {
			defer wg.Done()
			// Announce the sub-agent before queueing so the tree shows the
			// whole plan up front, with waiting branches marked queued rather
			// than missing until a slot frees up.
			d.emit(Event{Type: SubAgent, SubID: sub.ID, SubName: sub.Name, SubState: "queued", Line: "queued"})
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				d.emit(Event{Type: SubAgent, SubID: sub.ID, SubName: sub.Name, SubState: "done", Line: "aborted"})
				return
			}
			defer func() { <-sem }()
			ctx := d.paperContext(ctx, sub)
			if url := plan.reads[sub.ID]; url != "" {
				found[i], kept[i] = d.runLinkRead(ctx, sub, url)
				return
			}
			found[i], kept[i] = d.runSubAgent(ctx, plan.Question, sub, perSource, plan.Instant)
		}(i, sub)
	}
	wg.Wait()
	// Collected in plan order rather than completion order: sub-agents finish
	// in whatever order they finish, and the analysis prompt should not vary
	// between two runs that gathered the same evidence.
	all := append([]agent.Finding(nil), prior...)
	for i, sub := range plan.SubTopics {
		all = append(all, found[i]...)
		if kept[i] == 0 && !d.refound(sub.ID) {
			uncovered = append(uncovered, sub.Name)
		}
	}
	keep := 0
	if d.conflicts != nil {
		keep = len(prior) // the analysis is written, on the numbers they have
	}
	return d.withFoundAgain(mergeFindings(d.unaliased(d.mergePapers(all, keep)))), uncovered
}

// MaxFollowUps bounds the follow-up round to the first few open questions,
// which the follow-up call lists most decisive first. Each is one more
// search, so the round cannot grow into a research loop.
const MaxFollowUps = 3

// followUpSources is the page allowance of each follow-up search. A follow-up
// asks one narrow question; a few pages answer it or nothing will.
const followUpSources = 3

// followUpPrefix opens every follow-up sub-agent's ID. Planned sub-topics are
// numbered, so the prefix is what lets the tree tell the two rounds apart.
const followUpPrefix = "f"

func isFollowUp(id string) bool { return strings.HasPrefix(id, followUpPrefix) }

// followUp asks what the findings leave open, searches it, and returns the
// findings with what it found and the open questions it found nothing for.
// The analysis routinely named the exact search that would have settled its
// own gap ("does X support Y?"), and the pipeline printed it at the end of the
// report as homework for the reader.
//
// The searches are asked for before the analysis, in a call that only lists
// them. They used to come from a whole first analysis, which a second one
// then replaced once the follow-up evidence was in: two full analyses on the
// critical path, the first kept only for its queries, in nine runs of ten.
// A follow-up round that fails costs nothing but itself: the analysis runs on
// what the first round found.
func (d *Driver) followUp(ctx context.Context, plan *Plan, findings []agent.Finding,
	uncovered []string) ([]agent.Finding, []string) {
	if ctx.Err() != nil || plan.Instant {
		return findings, uncovered
	}
	if plan.NoFollowUps {
		d.emit(Event{Type: Info, Phase: "Research", Detail: "follow-up round off: analysing what the plan found"})
		return findings, uncovered
	}
	ctx, done, ok := d.optional(ctx, "Research", "follow-up round")
	if !ok {
		return findings, uncovered
	}
	defer done()
	links := d.candidateLinks(plan, findings, uncovered)
	// A replay's round is the recorded one, whose searches are served: that its
	// sub-agents run in another order can leave a refused search last.
	allowSearch := d.replaying() || !d.isSearchDown()
	if !allowSearch && len(links) == 0 {
		// Every query of the round would be refused too, so the call that
		// chooses them would be spent for nothing.
		why := searchRefusing
		if d.searchNeedsSetting() {
			why = "search has a setting to fix (drsh doctor checks it)"
		}
		d.emit(Event{Type: Info, Phase: "Research", Detail: "open questions not followed up: " + why})
		return findings, uncovered
	}
	ctx = d.stage(ctx, followUpsStage)
	d.emit(Event{Type: Phase, Phase: "Research", Detail: "Finding what the evidence leaves open"})
	qs, err := d.Agent.FollowUps(ctx, plannedEvidencePrompt(plan, findings, uncovered)+d.digest(ctx, nil)+linksPrompt(links, allowSearch))
	if err != nil {
		d.emit(Event{Type: Error, Phase: "Research", Detail: "follow-up searches not chosen, analysing what was found: " + err.Error()})
		return findings, uncovered
	}
	subs, reads, dropped := followUpTopics(plan.Question, qs, d.allowedLinks(links), allowSearch, d.followUpJudging())
	if dropped > 0 {
		d.emit(Event{Type: Info, Phase: "Research",
			Detail: fmt.Sprintf("%d follow-ups dropped: written in another script than the question (Chinese for English, say)", dropped)})
	}
	d.recordFollowUpRound(subs, reads)
	if len(subs) == 0 || ctx.Err() != nil {
		return findings, uncovered
	}
	d.emit(Event{Type: Phase, Phase: "Research", Detail: fmt.Sprintf("Following up %d open questions", len(subs))})
	extra, unanswered := d.research(ctx, &Plan{Question: plan.Question, MaxSources: followUpSources * len(subs), SubTopics: subs, reads: reads})
	// Merged even when the round found only pages the run had: their
	// queries go on those pages, for the passages they were after.
	// Unaliased first: a linked read that was redirected names the page the
	// first round may hold a snippet of.
	findings = d.withFoundAgain(mergeFindings(d.unaliased(d.mergePapers(append(findings, extra...), 0))))
	return findings, append(uncovered, unanswered...)
}

// followUpJudging is how the guard judges the round's follow-ups. A live
// run's (a resume's too: it asks for them live) are renamed or dropped. A
// replay's were recorded: the round its trace recorded ran as it is, labels
// included, and the answer of a trace from before it is renamed but never
// dropped, so the analysis sees the recorded evidence.
func (d *Driver) followUpJudging() judging {
	if r, ok := d.Agent.(interface{ Replaying() bool }); !ok || !r.Replaying() {
		return judgeLive
	}
	if r, ok := d.Agent.(interface{ FollowUpRoundRecorded() bool }); ok && r.FollowUpRoundRecorded() {
		return judgeNone
	}
	return judgeRename
}

// recordFollowUpRound tells a recording assistant which follow-ups the round
// runs, so a replay runs those and not the call's whole answer, which this
// round may have cut, renamed or dropped from.
func (d *Driver) recordFollowUpRound(subs []SubTopic, reads map[string]string) {
	rec, ok := d.Agent.(interface{ SetFollowUpRound([]agent.FollowUpQuery) })
	if !ok {
		return
	}
	round := make([]agent.FollowUpQuery, 0, len(subs))
	for _, s := range subs {
		if u := reads[s.ID]; u != "" {
			round = append(round, agent.FollowUpQuery{Name: s.Name, URL: u, About: s.Query})
		} else {
			round = append(round, agent.FollowUpQuery{Name: s.Name, Query: s.Query})
		}
	}
	rec.SetFollowUpRound(round)
}

// mergeFindings keeps one finding per page, in first-seen order. A page that
// several searches returned is one source, so counting and citing it again
// would inflate the total over the pages actually read; but each search asked
// something different of it, so its query is kept for choosing the excerpt.
// A page that was only a search snippet the first time takes the scraped text
// when a later search fetched it.
func mergeFindings(in []agent.Finding) []agent.Finding {
	at := map[string]int{}
	out := make([]agent.Finding, 0, len(in))
	for _, f := range in {
		key := tools.CanonicalURL(f.URL)
		i, seen := at[key]
		if key == "" || !seen {
			if key != "" {
				at[key] = len(out)
			}
			out = append(out, f)
			continue
		}
		m := &out[i]
		if f.Query != "" && f.Query != m.Query && !slices.Contains(m.AlsoFoundBy, f.Query) {
			m.AlsoFoundBy = append(m.AlsoFoundBy, f.Query)
		}
		// The reader goes with the text it read.
		if f.Status == "ok" && m.Status != "ok" {
			m.Content, m.Status, m.Reader, m.Links, m.ImageLinks, m.PageDates = f.Content, f.Status, f.Reader, f.Links, f.ImageLinks, f.PageDates
		}
	}
	return out
}

// runSubAgent drives a single sub-agent to completion, emitting status,
// search, read, verify, citation and token events. It returns what it
// collected and how many of those sources it contributed.
func (d *Driver) runSubAgent(ctx context.Context, question string, sub agent.SubTopic, perSource int, instant bool) (found []agent.Finding, kept int) {
	id := sub.ID
	duplicates, offTopic := 0, 0
	d.emit(Event{Type: SubAgent, SubID: id, SubName: sub.Name, SubState: "running", Line: "starting"})

	sctx, read := d.announceReads(conflictContext(agent.WithTopic(ctx, id), id), id)
	// Tag the sub-agent's context with its topic name and bind a topic-scoped
	// thinking callback so streamed URL-suggestion reasoning carries both the
	// stable SubID (keeping same-name topics apart) and the topic name in Part.
	sctx = agent.WithPart(sctx, sub.Name)
	sctx = agent.WithThinking(sctx, func(text, part string, first bool) {
		e := Event{Type: Thinking, Detail: text, Part: part, SubID: id}
		if first {
			e.Status = "start"
		}
		d.emit(e)
	})
	// Streamed URL-suggestion progress updates this topic's tree row directly
	// rather than the global status row (hidden during Research) or the
	// activity tail. SubState is omitted so non-TTY plain logs do not repeat
	// "running" on every tick.
	sctx = agent.WithSearchStatus(sctx, func(msg string) {
		d.emit(Event{Type: SubAgent, SubID: id, SubName: sub.Name, Line: msg})
	})
	// The engine's line for each search is this sub-agent's: untagged, the
	// activity tail could not file it under its topic.
	sctx = tools.WithSearchLog(sctx, func(msg string) {
		d.emit(Event{Type: Info, Detail: strings.TrimSpace(msg), SubID: id, SubName: sub.Name})
	})
	var overlapTerms []string
	if instant {
		sctx = tools.WithAnyTermMatch(sctx)
		overlapTerms = instantTopicTerms(question, sub)
	}
	zeroOverlap := 0
	queries := topicQueries(question, sub, instant)
	for qi, q := range queries {
		if ctx.Err() != nil {
			d.emit(Event{Type: SubAgent, SubID: id, SubName: sub.Name, SubState: "done", Line: "aborted"})
			return found, kept
		}
		if kept >= perSource {
			break
		}
		d.emit(Event{Type: Search, Query: q, Terms: sub.Terms, SubID: id, SubName: sub.Name, Line: "Searching: " + q})

		det, err := d.search(sctx, q, sub.Terms)
		if err != nil {
			d.noteQuery(sub, q, det, err)
			if d.searchFailed(det, err, id) {
				break
			}
			continue
		}
		det = d.replaceUnread(sctx, q, det, id, perSource-kept)
		d.noteQuery(sub, q, det, nil)
		// Results the search judged off-topic were never fetched, so they cost
		// no budget and are never cited. They are still reported: a run that
		// silently discarded most of what the engines returned would look
		// exactly like one whose search found almost nothing.
		// Each keeps its event for the audit, but the reader gets one line
		// per search: one per result, twice over, buried the log in twenty
		// lines of nothing relevant.
		offTopic += len(det.Skipped)
		for _, s := range det.Skipped {
			d.emit(Event{Type: Verify, URL: s.URL, Domain: s.Domain, Status: "offtopic", SubID: id})
		}
		if line := offTopicLine(det); line != "" {
			d.emit(Event{Type: Info, Detail: line, SubID: id, SubName: sub.Name})
		}
		duplicates += d.noteKnown(id, q, det.Known)
		c := collectParams{
			sub: sub, det: det, read: read, overlapTerms: overlapTerms,
			qi: qi, nQueries: len(queries), perSource: perSource, instant: instant,
		}
		add, dk, dd, do, dz := d.collectFindings(c, kept)
		found = append(found, add...)
		kept += dk
		duplicates += dd
		offTopic += do
		zeroOverlap += dz
	}
	d.reportInstantDrops(id, sub.Name, zeroOverlap)
	d.noteEvidence(sub, found)
	d.emit(Event{Type: SubAgent, SubID: id, SubName: sub.Name, SubState: "done", Progress: 100,
		Line: contributionLine(kept, duplicates, offTopic)})
	return found, kept
}

type collectParams struct {
	sub          agent.SubTopic
	det          *agent.ResearchDetail
	read         func(url, domain string)
	overlapTerms []string
	qi           int
	nQueries     int
	perSource    int
	instant      bool
}

// collectFindings verifies, filters, claims and cites a search's findings up
// to the sub-agent's source budget. Instant mode's zero-overlap rejection runs
// before claiming, counting or citing so rejected pages stay in the audit read
// trail without inflating source counts or citations.
func (d *Driver) collectFindings(c collectParams, kept int) (found []agent.Finding, added, duplicates, offTopic, zeroOverlap int) {
	id := c.sub.ID
	for si, f := range c.det.Findings {
		if kept+added >= c.perSource {
			d.settleSpare(c.det, si, id, c.read)
			break
		}
		signal := findingSignal(c.det, si, f)
		f.Status = signal.Status
		c.read(f.URL, signal.Domain)
		if d.rejectInstantOverlap(id, f, signal, c.overlapTerms, c.instant) {
			offTopic++
			zeroOverlap++
			continue
		}
		d.emit(Event{Type: Verify, URL: f.URL, Domain: signal.Domain, Status: signal.Status, Code: signal.Code, FetchCode: signal.FetchCode, Coverage: coverageOf(f.Paper), SubID: id, Line: readLabel(signal, f)})
		if signal.Status == "dropped" {
			continue
		}
		if f.Status == "ok" {
			d.noteInFull(f.URL, paperKeys(f)...)
		}
		if !d.claimFor(id, f.URL, paperKeys(f)...) {
			duplicates++
			d.emit(Event{Type: Verify, URL: f.URL, Domain: signal.Domain,
				Status: "duplicate", SubID: id, Line: "= " + signal.Domain + " already cited"})
			found = append(found, f)
			d.markRefound(id)
			continue
		}
		added++
		sources, tokens := d.record(f.URL)
		d.emit(Event{Type: Token, Tokens: tokens, Sources: sources})
		d.emit(Event{Type: Citation, SourceTitle: f.Title, SourceURL: f.URL, URL: f.URL, Detail: f.Title,
			SubID: id, Sources: sources})
		d.emit(Event{Type: SubAgent, SubID: id, SubName: c.sub.Name,
			Progress: queryProgress(c.qi, c.nQueries, kept+added, c.perSource)})
		found = append(found, f)
	}
	return found, added, duplicates, offTopic, zeroOverlap
}

func findingSignal(det *agent.ResearchDetail, si int, f agent.Finding) agent.SourceSignal {
	if si < len(det.Signals) {
		return det.Signals[si]
	}
	return agent.SourceSignal{URL: f.URL, Domain: tools.DomainOf(f.URL), Status: "unverified"}
}

func (d *Driver) rejectInstantOverlap(id string, f agent.Finding, signal agent.SourceSignal, terms []string, instant bool) bool {
	if !instant || signal.Status == "dropped" || tools.TermOverlap(f.Content, terms) > 0 {
		return false
	}
	// The page was fetched before it was judged, unlike a search result that
	// was off-topic: its site is not to lose the read. A paper's abstract is no
	// read of the page.
	fetch := signal.Status
	if c := coverageOf(f.Paper); c == tools.CoverageAbstract || c == tools.CoverageInaccessible {
		fetch = ""
	}
	d.emit(Event{
		Type: Verify, URL: f.URL, Domain: signal.Domain, Status: "offtopic", Code: signal.Code, Fetch: fetch, FetchCode: signal.FetchCode,
		SubID: id, Line: signal.Domain + " — off-topic (no overlap)",
	})
	return true
}

func (d *Driver) reportInstantDrops(id, subName string, n int) {
	if n == 0 {
		return
	}
	d.mu.Lock()
	d.instantDropped += n
	d.mu.Unlock()
	d.emit(Event{Type: Info, Phase: "Research", SubID: id, SubName: subName,
		Detail: fmt.Sprintf("dropped %d %s with no overlap with the question", n, plural(n, "page", "pages"))})
}

// announceReads emits each page's Read as its fetch begins, under the ctx it
// returns, so the frame shows the page being read rather than only once it
// was. read emits the Read of a page no fetch announced, an LLM search's or a
// replay's, and nothing for one already announced.
func (d *Driver) announceReads(ctx context.Context, id string) (_ context.Context, read func(url, domain string)) {
	var announced sync.Map
	emit := func(url, domain string) {
		d.emit(Event{Type: Read, URL: url, Domain: domain, SubID: id, Line: "read " + domain})
	}
	ctx = tools.WithFetchStart(ctx, func(url string) {
		announced.Store(url, true)
		emit(url, tools.DomainOf(url))
	})
	// A paper is tried at one address after another, and its finding names
	// the last: the ones before it would spin for good.
	ctx = tools.WithFetchFailed(ctx, func(s agent.SourceSignal) {
		d.emit(Event{Type: Verify, URL: s.URL, Domain: s.Domain, Status: s.Status, Code: s.Code, FetchCode: s.FetchCode, SubID: id, Line: verifyLabel(s)})
	})
	return ctx, func(url, domain string) {
		if _, ok := announced.Load(url); !ok {
			emit(url, domain)
		}
	}
}

// offTopicLine is a search's off-topic results in one line, naming the first
// few sites so the filter stays visible: "9 of 10 results off-topic:
// ruby-lang.org, ruby-hotels.com, …".
func offTopicLine(det *agent.ResearchDetail) string {
	if len(det.Skipped) == 0 {
		return ""
	}
	var domains []string
	for _, s := range det.Skipped {
		if !slices.Contains(domains, s.Domain) {
			domains = append(domains, s.Domain)
		}
	}
	more := ""
	if len(domains) > 4 {
		domains, more = domains[:4], ", …"
	}
	total := len(det.Skipped) + len(det.Findings) + len(det.Known)
	return fmt.Sprintf("%d of %d results off-topic: %s%s", len(det.Skipped), total, strings.Join(domains, ", "), more)
}

// searchRefused reports a search the backend turned away: a limiter, a
// challenge or a block. A single SearXNG never rests, so SearchResting never
// says so for one; but its upstream engines suspend a client for minutes,
// and a run that went on asking (the sub-agent's fallback, then the whole
// follow-up round) sent seven more queries into the same refusal.
func searchRefused(err error) bool {
	switch tools.SearchStatus(err) {
	case "rate-limited", "challenge", "blocked":
		return true
	}
	return false
}

// beginSearch returns a monotonic sequence number for a search that is about
// to start.
func (d *Driver) beginSearch() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.searchSeq++
	return d.searchSeq
}

// search asks the agent for query and records the outcome.
func (d *Driver) search(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	seq := d.beginSearch()
	det, err := d.Agent.ResearchDetail(ctx, query, terms)
	if err == nil && det == nil {
		// An answer with nothing in it, as a replayed trace can hold: read
		// as a result, it was dereferenced.
		det = &agent.ResearchDetail{}
	}
	err = searchOutcome(det, err)
	if err != nil && cutForReport(ctx) {
		// Counted, it could make the evidence read as thin.
		return det, err
	}
	d.noteSearch(seq, err, det)
	return det, err
}

// searchFailed reports a sub-agent's failed search on its topic, and
// whether the sub-agent should send no further query.
func (d *Driver) searchFailed(det *agent.ResearchDetail, err error, id string) (stop bool) {
	d.settleTried(det, id)
	// A limiter or a challenge is a state of the run, so it travels on
	// the event rather than only inside the message text.
	status := tools.SearchStatus(err)
	if tools.SearchResting(err) {
		// No instance would be asked for the remaining queries either:
		// sending them only stacked up identical failures.
		d.emit(Event{Type: Error, Detail: err.Error(), SubID: id, Status: status, Line: "no search available"})
		return true
	}
	if tools.SettingStopped(err) {
		// Every query fails on it until the reader changes it.
		d.emit(Event{Type: Error, Detail: "search failed: " + err.Error(), SubID: id,
			Status: status, Line: "a search setting to fix; not trying another query"})
		return true
	}
	if searchRefused(err) {
		// The next query would meet the same limiter, and add to it.
		d.emit(Event{Type: Error, Detail: "search failed: " + err.Error(), SubID: id,
			Status: status, Line: "search " + status + "; not trying another query"})
		return true
	}
	d.emit(Event{Type: Error, Detail: "search failed: " + err.Error(), SubID: id,
		Status: status, Line: "search " + status})
	return false
}

// searchOutcome is err, or the search's own failure when the URLs the model
// suggested in its place gave nothing either. Passed on as a result, it left
// the topic with no error to show, and a sub-agent whose search was refusing
// sent its next query, and a model call, into the same refusal.
func searchOutcome(det *agent.ResearchDetail, err error) error {
	if err == nil && det != nil && det.SearchErr != nil && !det.Usable() {
		return det.SearchErr
	}
	return err
}

// settleTried reports how each URL tried for a failed search went: each was
// announced as its fetch began, and the reader sees why none was kept.
func (d *Driver) settleTried(det *agent.ResearchDetail, id string) {
	if det == nil {
		return
	}
	for _, s := range det.Signals {
		d.emit(Event{Type: Verify, URL: s.URL, Domain: s.Domain, Status: s.Status, Code: s.Code, FetchCode: s.FetchCode, SubID: id, Line: verifyLabel(s)})
	}
}

// noteSearch records the outcome of the search started at seq.
func (d *Driver) noteSearch(seq uint64, err error, det *agent.ResearchDetail) {
	var bypassed error
	if det != nil {
		bypassed = det.SearchErr
	}
	err = searchOutcome(det, err)
	d.mu.Lock()
	hint := tools.PublicSearchRefused(cmp.Or(err, bypassed)) && !d.refusalHinted
	switch {
	case err != nil:
		d.searchErr = err
		d.searchesFailed++
		d.refusalHinted = d.refusalHinted || hint
	case det == nil || len(det.Findings)+len(det.Known) == 0:
		// Answered, and still nothing on the subject: no evidence either.
		d.searchesOK++
		d.searchesEmpty++
	default:
		d.searchesOK++
	}
	if tools.SearchResting(err) || searchRefused(err) || tools.SettingStopped(err) {
		d.searchDown, d.downSeq = true, max(d.searchSeq, seq)
	} else if seq > d.downSeq {
		d.searchDown = false
	}
	d.noteEngineLocked(seq, cmp.Or(err, bypassed), det)
	d.mu.Unlock()
	if hint {
		d.emit(Event{Type: Error, Detail: publicRefusalHint})
	}
}

// noteEngineLocked keeps whether the engine answers: err is its own failure,
// also when other pages stood in for its results.
func (d *Driver) noteEngineLocked(seq uint64, err error, det *agent.ResearchDetail) {
	if out := outageOf(err); out != "" {
		d.engineOut, d.engineOutSeq = out, max(d.searchSeq, seq)
		return
	}
	// A status with no error is a search the checkpoint recorded as failed:
	// how the engine was then, and no answer now.
	answered := err == nil && (det == nil || det.SearchStatus == "")
	if answered && seq > d.engineOutSeq {
		d.engineOut = ""
	}
}

// searchFailure is the run's error when it gathered nothing because no search
// ever answered.
func (d *Driver) searchFailure(findings []agent.Finding) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(findings) > 0 || d.searchesOK > 0 || d.searchErr == nil {
		return nil
	}
	return noSearch("no search answered", d.searchErr)
}

// settingStop leads the error of planning that a search setting ended.
const settingStop = "a search setting needs fixing"

// noSearch is the error of a run that stopped because no search answered,
// led by lead and ending on what to check for the way it failed.
func noSearch(lead string, err error) error {
	f := &Failure{Problem: lead, Cause: err, Reason: tools.SettingStopNote(err)}
	if fs := tools.EngineFailures(err); fs != nil {
		// Each engine failed its own way, and the cause names them all.
		if last := fs[len(fs)-1]; tools.SettingFailure(last.Err) {
			fs = fs[len(fs)-1:] // what the search stopped at
		}
		for _, e := range fs {
			one := &Failure{}
			errors.As(noSearch("", e.Err), &one)
			for _, fix := range one.Fix {
				f.Fix = append(f.Fix, e.Engine+": "+fix)
			}
			f.Doc = cmp.Or(f.Doc, one.Doc)
		}
		return f
	}
	status := tools.SearchStatus(err)
	fix := tools.EngineFix(err)
	switch {
	case fix != "":
		f.Fix = []string{upperFirst(fix)}
		if status != "unreachable" { // the cause says it in words
			f.Status = status
		}
	case status == "unreachable" && tools.UnreachableService(err) != "SearXNG":
		// A hosted engine has a fixed address: what failed is the network.
		f.Fix = []string{"Check this machine's network (drsh doctor checks it)"}
	case status == "unreachable":
		// Nothing answered at the configured address: the server is down or
		// the setting points at the wrong place, and both are the reader's to
		// fix.
		f.Fix = []string{"Check SEARXNG_URL and that SearXNG is running (drsh doctor checks it)"}
	case tools.PublicSearchRefused(err):
		f.Status = status
		publicRefusal(f, "retrying will not help")
	case status == "unauthorized" || status == "quota":
		// Only a hosted engine takes a key, and its error already names it.
		f.Status, f.Fix = status, []string{"Check the engine's API key and its credit (drsh doctor checks it)"}
	default:
		f.Status = status
	}
	return f
}

// publicRefusal says what to do when public search instances refuse the run,
// the same advice as publicRefusalHint, in parts. They challenge or refuse
// scripted traffic by design, which is what then follows.
func publicRefusal(f *Failure, so string) {
	f.Reason = "Public search instances challenge or refuse automated queries, so " + so
	f.Fix = []string{
		"Run SearXNG in Docker: drsh setup search sets it up and prints the one command that starts it",
		"Without Docker, choose a hosted engine there: Exa, Tavily or Brave",
	}
	f.Doc = tools.ServicesDoc
}

// contributionLine says what a finished sub-agent actually added to the run.
// Every branch used to end on "complete", so one that gathered five sources
// and one that gathered none were indistinguishable in the live tree and in
// the exported notes — and a plan could quietly lose a whole facet, to noise
// or to another branch having claimed the same pages first.
func contributionLine(kept, duplicates, offTopic int) string {
	switch {
	case kept > 0:
		return "complete"
	case duplicates > 0:
		return "no new sources — already cited"
	case offTopic > 0:
		return "no relevant sources found"
	default:
		return "no sources found"
	}
}

// queryProgress is the completion percentage of a sub-agent that has finished
// done of total sources on query qi of n.
func queryProgress(qi, n, done, total int) int {
	n, total = max(n, 1), max(total, 1)
	p := (qi*total + done) * 100 / (n * total)
	return min(p, 99) // 100% is reserved for the terminal "done" event
}

// verifyLabel maps a signal status to a friendly status line.
func verifyLabel(s agent.SourceSignal) string {
	switch s.Status {
	case "ok":
		return "✓ " + s.Domain + " 200 OK"
	case "degraded":
		return "! " + s.Domain + " snippet only"
	case "dropped":
		return "✗ " + s.Code + " dropped"
	case "unverified":
		// The URL is only as good as the model that produced it. Say so,
		// and why its fetch failed when there was one: a 403 is a site
		// that refuses readers, not a page nobody asked for.
		if s.Code != "" {
			return "~ " + s.Domain + " unverified (" + s.Code + ")"
		}
		return "~ " + s.Domain + " unverified"
	case "offtopic":
		// The engines returned this page for the query, but nothing in it
		// matched what was asked, so it was never fetched.
		return "≠ " + s.Domain + " off-topic"
	case "duplicate":
		// Another sub-agent already cited this page; it is shown so the
		// overlap between sub-topics is visible, and counted once.
		return "= " + s.Domain + " already cited"
	default:
		return s.Domain
	}
}

// maxQueryLen caps a generated search query. Search backends degrade sharply
// on long queries, so the facet is trimmed rather than the question.
const maxQueryLen = 100

// minFacetCols is the room a facet keeps even beside a question that fills the
// query cap by itself. Dropping the facet there made every branch issue the
// same query, so the plan collapsed into one search and a pile of duplicates.
const minFacetCols = 30

// subQueries is the list of search queries a sub-agent issues.
//
// The planner's own query goes first: it names the subject in keywords and in
// the question's language. Queries assembled from prose did neither — the
// user's sentence with an English facet glued on, clipped to the length cap —
// and on a non-English question that cut the subject off and mixed two
// languages the engines could not detect, so whole runs found nothing.
//
// The second query is the planner's terms, and it is a fallback, not a
// second search: runSubAgent stops issuing queries as soon as
// the branch has taken its share of sources. It is also the only query when
// the planner wrote none (its fallback plan, or a model that skipped the
// field). Planner sub-topic names are facets of the question ("Performance
// Benchmarks"), not searchable on their own — "Training Data and Methodology"
// retrieves generic articles about training data, never the model under study
// — which is why a facet is always anchored on the question. The terms need
// no anchor: the planner writes the question's subject among them. Without
// two terms the fallback is the question anchored on the facet; it used to
// be always, and on a long question it came out as the sentence clipped,
// with the facet cut mid-phrase after it ("… with all the AI Ruby on Rails
// 2026 Health and").
// topicQueries returns the queries a sub-agent issues. Instant mode issues
// only the single question query; its Terms rank and filter that search
// rather than triggering a second terms-joined fallback query.
func topicQueries(question string, sub agent.SubTopic, instant bool) []string {
	queries := subQueries(question, sub)
	if instant && len(queries) > 1 {
		return queries[:1]
	}
	return queries
}

func subQueries(question string, sub agent.SubTopic) []string {
	var out []string
	if q := clipWords(sub.Query, maxQueryLen); q != "" {
		out = append(out, q)
	}
	// A follow-up's query is the analysis's own search for one open
	// question. Its fallback was the question with the follow-up's name glued
	// on, clipped mid-phrase ("… (language, toolchain, Language changes"),
	// which asked nothing the query had not.
	if (isFollowUp(sub.ID) || isConflict(sub.ID)) && len(out) > 0 {
		return out
	}
	fallback := anchoredQuery(question, sub.Name)
	if len(sub.Terms) >= 2 {
		fallback = clipWords(strings.Join(sub.Terms, " "), maxQueryLen)
	}
	if fallback != "" && (len(out) == 0 || !strings.EqualFold(fallback, out[0])) {
		out = append(out, fallback)
	}
	return out
}

// anchoredQuery joins the research question to one facet, trimmed to the
// backends' comfortable query length. The facet loses the trailing words
// rather than the question: a query that drops the subject retrieves generic
// articles about the facet and nothing about what was asked. Only a question
// too long to leave the facet minFacetCols gives up its own tail.
func anchoredQuery(question, facet string) string {
	// A search query is one line: a question over several is its words.
	q, facet := OneLine(question), strings.TrimSpace(facet)
	switch {
	case q == "" && facet == "":
		return ""
	case q == "":
		return facet
	// The planner fallback names its one sub-topic after the question.
	case facet == "", strings.EqualFold(q, facet):
		return clipWords(q, maxQueryLen)
	}
	keep := min(dispWidth(facet), minFacetCols)
	q = clipWords(q, maxQueryLen-1-keep)
	facet = clipWords(facet, maxQueryLen-1-dispWidth(q))
	if facet == "" {
		return q
	}
	return q + " " + facet
}

// clipWords trims s to at most width columns, cutting at a word boundary when
// it has to cut at all. A single word wider than the budget is cut mid-word:
// some prefix of the subject beats none.
func clipWords(s string, width int) string {
	s = strings.TrimSpace(s)
	if dispWidth(s) <= width {
		return s
	}
	cut := strings.TrimSpace(queryPrefix(s, width))
	if i := strings.LastIndex(cut, " "); i > 0 && !strings.HasPrefix(s[len(cut):], " ") {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut)
}

// queryPrefix keeps complete runes within a display-column budget, without
// adding the ellipsis intended for UI labels.
func queryPrefix(s string, width int) string {
	used := 0
	for i, r := range s {
		used += runeWidth(r)
		if used > width {
			return s[:i]
		}
	}
	return s
}

// Prompt builders live here: the driver is the only thing that sequences the
// pipeline, so this is the one place that composes what each phase is asked.

// maxPromptFindingChars bounds how much of one source reaches a post-research
// prompt. Analyze, fact-check and summarize each re-embed every finding, so
// without a cap the prompt — and the call — grow with the whole run: a wide
// run put a quarter of a megabyte in front of the model, blew the two-minute
// call deadline mid-analysis and retried at four minutes, throwing away the
// two already spent. findingBudget shares a bounded allowance across pages;
// the passages come from matching queries or claims rather than the opening.
const maxPromptFindingChars = 1500

// writeFindings lists findings as numbered, content-bounded prompt entries.
//
// A finding no page backs is marked on its own line. One run can mix both
// kinds — the search falls back to the model per query — and a run-level flag
// let one fetched page vouch for every invented one beside it.
func writeFindings(sb *strings.Builder, findings []agent.Finding) {
	writeFindingsFor(sb, findings, nil)
}

// writeFindingsFor lists findings with each excerpt chosen by the claims
// under check, those citing the page first (see tools.ExcerptFor), or, with
// no claims, by the searches that found the page.
func writeFindingsFor(sb *strings.Builder, findings []agent.Finding, claims []agent.Claim) {
	budget := findingBudget(findings)
	for i, f := range findings {
		first, second := excerptQueries(f, claims)
		writeFinding(sb, i+1, f, clipPromptContent(f.Content, first, second, budget))
	}
	writeMixedFindingsNote(sb, findings)
}

// A small set of decisive sources gets more context, without making a wide
// run grow linearly in full-page size. Unused allocations are redistributed.
func findingBudget(findings []agent.Finding) int {
	const total, ceiling = 48000, 8000
	low, high := maxPromptFindingChars, ceiling
	for low < high {
		mid := (low + high + 1) / 2
		used := 0
		for _, f := range findings {
			used += min(len(f.Content), mid)
		}
		if used <= total {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return low
}

func clipPromptContent(s string, first, second []string, budget int) string {
	if len(s) <= budget {
		return s
	}
	return tools.ExcerptFor(s, first, second, budget) + " …[truncated]"
}

// Planned requirements remain visible after retrieval: a nonempty stream is
// not proof that its mechanism, caveats or comparison were actually answered.
func plannedEvidencePrompt(plan *Plan, findings []agent.Finding, uncovered []string) string {
	var b strings.Builder
	b.WriteString(analyzePrompt(statedQuestion(plan), findings, uncovered))
	b.WriteString("\nAnswer requirements from the research plan; check each against the evidence, including every explicit part of the question:\n")
	for _, sub := range plan.SubTopics {
		b.WriteString("- " + agent.Untrusted(sub.Name+": "+sub.Notes) + "\n") // planned from search results
	}
	b.WriteString(columnsAsked(plan.Report.TableColumns()))
	b.WriteString("Track coverage by substance, not by number of URLs. Prefer missing mechanisms, conditions, counterevidence and requested comparisons over repeated headline facts.\n")
	return b.String()
}

// columnsAsked asks for claims the program's table can file (tableRows). ""
// for a report with no columns asked for.
func columnsAsked(columns []string) string {
	if len(columns) == 0 {
		return ""
	}
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = strconv.Quote(c)
	}
	return "The report has a table with a row for each option compared and these columns: " + strings.Join(quoted, ", ") +
		". Cover every option in every column the findings speak of, each in a claim of its own of at most 15 words:" +
		" the option's name, spelled the same way throughout, in \"option\", and the column's name exactly as written here in" +
		" \"criterion\". Where sources differ on one, give a claim for each side and name them in \"conflicts\". Make no claim" +
		" for a column the findings say nothing of. Other claims keep criteria of their own. In \"labels\", also give these" +
		" in the language of the question: \"comparison\":\"Comparison\", \"option\":\"Option\", \"row_general\":\"General\"," +
		" \"cell_missing\":\"Not found in sources\", \"cell_disputed\":\"Disputed\", \"cell_unconfirmed\":\"Not confirmed\".\n"
}

// excerptQueries chooses what a page shows: the texts of the claims that cite
// it, then of the other claims; with no claims, the searches that found it.
func excerptQueries(f agent.Finding, claims []agent.Claim) (first, second []string) {
	if len(claims) == 0 {
		return []string{strings.Join(append([]string{f.Query}, f.AlsoFoundBy...), " ")}, nil
	}
	page := tools.CanonicalURL(f.URL)
	for _, c := range claims {
		if slices.ContainsFunc(c.Sources, func(u string) bool { return tools.CanonicalURL(u) == page }) {
			first = append(first, c.Text)
		} else {
			second = append(second, c.Text)
		}
	}
	return first, second
}

func analyzePrompt(question string, findings []agent.Finding, uncovered []string) string {
	var sb strings.Builder
	sb.WriteString("Question: ")
	sb.WriteString(question)
	sb.WriteString("\n\nFindings (each passage carries a [source.block] tag you may list in each claim's \"refs\"):\n")
	writeNumberedFindings(&sb, findings)
	// Naming the facets that came back empty is the only way the analysis can
	// report them: the findings list says what was gathered and never what was
	// planned and missed. Without it, a gap in the plan reaches the reader only
	// if the model happens to notice an absence.
	if len(uncovered) > 0 {
		sb.WriteString("\nPlanned sub-topics with no evidence gathered:\n")
		for _, name := range uncovered {
			sb.WriteString("  - ")
			sb.WriteString(agent.Untrusted(name)) // a follow-up's is written from pages
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

func writeNumberedFindings(sb *strings.Builder, findings []agent.Finding) {
	budget := findingBudget(findings)
	for i, f := range findings {
		text := tools.ExcerptNumbered(f.Content, []string{findingAnalyzerQuery(f)}, nil, budget, i+1)
		if len(f.Content) > budget {
			text += " …[truncated]"
		}
		writeFinding(sb, i+1, f, datesLine(f.PageDates)+text)
	}
	writeMixedFindingsNote(sb, findings)
}

// datesLine opens a finding for the analyzer, which weighs an older source
// against a newer one, with when the page was published and modified.
func datesLine(d agent.PageDates) string {
	if s := datesText(d); s != "" {
		return "(" + s + ")\n    "
	}
	return ""
}

// writeFinding writes source num as a block of its own, its title and address
// included: they are the page's words too, and inside its block a page cannot
// open with a made-up entry for another source.
func writeFinding(sb *strings.Builder, num int, f agent.Finding, text string) {
	mark := ""
	if !fetched(f) {
		mark = " " + neverFetched
	} else if f.Status == "degraded" {
		mark = " [snippet only: full context not read]"
		if coverageOf(f.Paper) == tools.CoverageAbstract {
			mark = " [abstract only: the paper was not read]"
		}
	}
	sb.WriteString(agent.Untrusted(fmt.Sprintf("\n  %d. %s (%s)%s\n    %s\n", num, f.Title, f.URL, mark, text)))
	sb.WriteString("\n")
}

func writeMixedFindingsNote(sb *strings.Builder, findings []agent.Finding) {
	if n := countFetched(findings); n > 0 && n < len(findings) {
		sb.WriteString("  Entries marked " + neverFetched + " came from a language model's memory," +
			" not from a retrieved page: treat them as unverified.\n")
	}
}

func findingAnalyzerQuery(f agent.Finding) string {
	return strings.Join(append([]string{f.Query}, f.AlsoFoundBy...), " ")
}

// factCheckPrompt asks the fact-checker to compare the analysis against the
// evidence. Both halves have to be here: sending the answer alone left the
// strictest phase of the pipeline checking the answer against itself.
// excerptFor chooses what each page shows the checker: the claims under check
// when there are any (see ExcerptFor), the searches that found the page
// otherwise.
func factCheckPrompt(answer string, findings []agent.Finding, retrieved bool, excerptFor []agent.Claim) string {
	return factCheckPromptWith(answer, retrieved, evidenceBlock(findings, excerptFor))
}

// evidenceBlock is the findings as a fact-check prompt gives them, each
// page excerpted by the claims in excerptFor.
func evidenceBlock(findings []agent.Finding, excerptFor []agent.Claim) string {
	var sb strings.Builder
	writeFindingsFor(&sb, findings, excerptFor)
	return sb.String()
}

// parseClaimRefs extracts 1-indexed block numbers cited for sourceNum (1-indexed)
// from claim refs like "1.3" or "[1.3]".
func parseClaimRefs(claims []agent.Claim, sourceNum int) []int {
	prefix := strconv.Itoa(sourceNum) + "."
	seen := map[int]bool{}
	var out []int
	for _, c := range claims {
		for _, r := range c.Refs {
			r = strings.Trim(strings.TrimSpace(r), "[]")
			if !strings.HasPrefix(r, prefix) {
				continue
			}
			if b, err := strconv.Atoi(strings.TrimPrefix(r, prefix)); err == nil && b >= 1 && !seen[b] {
				seen[b] = true
				out = append(out, b)
			}
		}
	}
	return out
}

// citedEvidenceChars is the page text a call judging claims against their
// cited pages reads, and sweepEvidenceChars what the contradiction sweep does.
const (
	citedEvidenceChars = 28000
	sweepEvidenceChars = 48000
)

// evidenceBlockCitedOnly builds a high-resolution evidence block containing
// only the pages cited by batch (capped at totalBudget chars / 10,000 per
// page, anchored on the analyzer's [s.b] passage refs and their adjacent blocks).
func evidenceBlockCitedOnly(findings []agent.Finding, batch []agent.Claim, analyzerBudget, totalBudget int) string {
	const citedCap = 10000
	var citedIdx []int
	citingByIdx := map[int][]string{}
	for i, f := range findings {
		first, _ := excerptQueries(f, batch)
		if len(first) > 0 {
			citedIdx = append(citedIdx, i)
			citingByIdx[i] = first
		}
	}
	if len(citedIdx) == 0 {
		return evidenceBlock(findings, batch)
	}
	budget := shareBudget(findings, citedIdx, totalBudget, maxPromptFindingChars, citedCap)
	var sb strings.Builder
	for _, idx := range citedIdx {
		f := findings[idx]
		text := f.Content
		if len(text) > budget {
			pinned := parseClaimRefs(batch, idx+1)
			text = tools.ExcerptWithRefs(text, findingAnalyzerQuery(f), analyzerBudget, citingByIdx[idx], pinned, budget) + " …[truncated]"
		}
		writeFinding(&sb, idx+1, f, text)
	}
	writeMixedFindingsNote(&sb, findings)
	return sb.String()
}

// evidenceBlockContradictionSweep excerpts every fetched finding purely by the
// claims that do NOT cite it, so cross-page contradictions never compete with
// citing claims for excerpt space.
func evidenceBlockContradictionSweep(findings []agent.Finding, allClaims []agent.Claim) string {
	var uncitedIdx []int
	queriesByIdx := map[int][]string{}
	for i, f := range findings {
		if !fetched(f) {
			continue
		}
		_, other := excerptQueries(f, allClaims)
		if len(other) > 0 && tools.HasQueryMatch(f.Content, other) {
			uncitedIdx = append(uncitedIdx, i)
			queriesByIdx[i] = other
		}
	}
	if len(uncitedIdx) == 0 {
		return ""
	}
	budget := shareBudget(findings, uncitedIdx, sweepEvidenceChars, maxPromptFindingChars, 5000)
	var sb strings.Builder
	for _, idx := range uncitedIdx {
		f := findings[idx]
		writeFinding(&sb, idx+1, f, clipPromptContent(f.Content, queriesByIdx[idx], nil, budget))
	}
	return sb.String()
}

// overlapRule keeps a judge of contradictions from taking a range for one.
const overlapRule = "Figures that can both be true are NOT a contradiction: a range and a figure inside it (20-30% and 25%), or two ranges of the same measure that overlap.\n"

const contradictionSweepPrefix = "Cross-source contradiction check."

func isContradictionSweepPrompt(prompt string) bool {
	return strings.HasPrefix(prompt, contradictionSweepPrefix)
}

// contradictionSweepPrompt puts the findings before the claims (prefix-cache
// friendly) and asks only for claims with a direct factual contradiction or
// dispute in other sources.
func contradictionSweepPrompt(claimsText, sweepEvidence string) string {
	var sb strings.Builder
	sb.WriteString(contradictionSweepPrefix + " Scan the research findings below ONLY for passages that directly and factually CONTRADICT or DISPUTE a claim listed afterward (incompatible numbers or measurements, opposite technical capabilities or defaults, official deprecations/corrections, or mutually exclusive statements).\n")
	sb.WriteString("Findings below are bounded excerpts (…[truncated] marks omitted passages), not full pages. NEVER mark a claim contradicted or disputed because a phrase, figure, or caveat is absent from an excerpt; absence from an excerpt is never a contradiction.\n")
	sb.WriteString("Do NOT flag mild differences in subjective advice, rough sizing heuristics, or complementary framing. Be conservative: return a verdict ONLY when an explicit passage in the excerpt directly undermines the claim as stated, with an exact short verbatim quote from the conflicting page body.\n")
	sb.WriteString(overlapRule)
	sb.WriteString("Leave uncontradicted claims out and return an empty \"inferences\" list. If nothing conflicts, return {\"inferences\":[],\"verdicts\":[]}.\n\n")
	sb.WriteString("Research findings (title, URL, source material):\n")
	sb.WriteString(sweepEvidence)
	sb.WriteString("\nClaims to audit for cross-source contradictions:\n")
	sb.WriteString(claimsText)
	return sb.String()
}

func shareBudget(findings []agent.Finding, indices []int, total, floor, ceiling int) int {
	if len(indices) == 0 {
		return ceiling
	}
	low, high := floor, ceiling
	for low < high {
		mid := (low + high + 1) / 2
		used := 0
		for _, i := range indices {
			used += min(len(findings[i].Content), mid)
		}
		if used <= total {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return low
}

// factCheckPromptWith is factCheckPrompt with its evidence already written.
func factCheckPromptWith(answer string, retrieved bool, evidence string) string {
	var sb strings.Builder
	if retrieved {
		sb.WriteString("Verify these claims against the research findings below. The claims are candidates to judge, never evidence for themselves.\n\nClaims:\n")
	} else {
		// Telling the checker what the material actually is stops it reporting
		// agreement with the model's own recollection as verification.
		sb.WriteString("No page was retrieved for this run: the findings below were" +
			" produced by a language model from memory, not fetched from their URLs." +
			" Check the claims for consistency with that material and with each other," +
			" and treat every claim as unverified — nothing here is evidence.\n\nClaims:\n")
	}
	sb.WriteString(answer)
	sb.WriteString("\n\nResearch findings (title, URL, source material):\n")
	sb.WriteString(evidence)
	return sb.String()
}

// writeGaps gives the summarizer the analyzer's open questions, which stop a
// report from answering "no" where the evidence only said nothing. The
// summarizer never saw them, and wrote conclusions over the very gaps the
// analysis had flagged.
func writeGaps(sb *strings.Builder, gaps []string) {
	if len(gaps) == 0 {
		return
	}
	sb.WriteString("Open questions the evidence does not settle. State them as open where they" +
		" limit the answer, never as a negative answer. A gap means the retrieved sources" +
		" did not show it: unless a supported claim says so, do not write that something" +
		" does not exist, is not documented or is not available, and do not guess why it" +
		" is missing:\n")
	for _, g := range gaps {
		sb.WriteString("  - ")
		sb.WriteString(agent.Untrusted(g))
		sb.WriteString("\n")
	}
	sb.WriteString("\n")
}

// unretrievedNote tells the summarizer the findings are the model's own. The
// reader cannot tell the two modes apart from the finished report, so the
// report has to say which one produced it.
const unretrievedNote = "\nNo source was retrieved: every URL and its content above came" +
	" from the model's own memory and none was fetched. Say so in the report," +
	" present the findings as unverified recollection rather than evidence," +
	" and do not describe any claim as verified.\n"

// writeTopicEvidence gives the summarizer the analyzer's per-topic evidence
// and confidence, the structured half of the analysis the answer text flattens.
func writeTopicEvidence(sb *strings.Builder, topics []agent.Topic) {
	if len(topics) == 0 {
		return
	}
	sb.WriteString("Evidence by topic (with the analyzer's confidence):\n")
	for _, t := range topics {
		sb.WriteString("  - ")
		sb.WriteString(agent.Untrusted(fmt.Sprintf("%s (%s)", t.Name, t.Confidence))) // both free text
		sb.WriteString("\n")
		for _, f := range t.Findings {
			sb.WriteString("      ")
			sb.WriteString(agent.Untrusted(f))
			sb.WriteString("\n")
		}
	}
	sb.WriteString("\n")
}

// neverFetched marks a prompt entry whose URL and text came from the model.
const neverFetched = "[never fetched]"

// fetched reports whether a finding came from a page the run actually
// retrieved. "ok" is a scraped page and "degraded" a search snippet; both
// reached the run from a search backend. "unverified" is the LLM-search path,
// where the model supplied the URL and the text behind it.
func fetched(f agent.Finding) bool { return f.Status == "ok" || f.Status == "degraded" }

// countFetched is how many findings a page actually backs.
func countFetched(findings []agent.Finding) int {
	n := 0
	for _, f := range findings {
		if fetched(f) {
			n++
		}
	}
	return n
}

// sourcesRetrieved reports whether any finding came from a fetched page. It
// picks which pass the fact-checker runs; the per-finding marks in the
// prompts are what keep a mixed run from vouching for its unfetched half.
func sourcesRetrieved(findings []agent.Finding) bool { return countFetched(findings) > 0 }

// factCheckDetail is the phase line the reader sees: which of the two passes
// is running, and how much of the evidence no page backs.
func factCheckDetail(findings []agent.Finding) string {
	n := countFetched(findings)
	switch {
	case n == 0:
		return "Checking self-consistency (no page was retrieved)"
	case n < len(findings):
		return fmt.Sprintf("Verifying claims against sources (%d of %d never fetched)", len(findings)-n, len(findings))
	}
	return "Verifying claims against sources"
}

// summarizePrompt is the summarizer's input. An analysis that made claims
// gets the checked decision only (checkedSummarizePrompt); one that wrote
// prose, from a model that skipped the structure, gets the prose with the
// fact-check beside it.
func summarizePrompt(question string, analysis *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, retrieved bool) string {
	if len(analysis.Claims) > 0 {
		return checkedSummarizePrompt(question, analysis, fc, findings, retrieved)
	}
	var sb strings.Builder
	sb.WriteString("Question: ")
	sb.WriteString(question)
	sb.WriteString("\n\nSynthesized answer, a candidate: the fact-check below says what of it stands:\n")
	sb.WriteString(agent.Untrusted(analysis.Answer))
	sb.WriteString("\n\n")
	writeTopicEvidence(&sb, analysis.Topics)
	writeGaps(&sb, analysis.Gaps)
	sb.WriteString("Sources (title, URL, content) — link and quote these:\n")
	writeFindings(&sb, findings)
	if !retrieved {
		sb.WriteString(unretrievedNote)
	}
	// The fact-check verdicts are what let the report separate verified claims
	// from unsupported ones, so they belong in the summarizer's context. Their
	// reasons can name or quote a page (see nameFindings), so they are fenced.
	if fc != nil {
		sb.WriteString("\nFact-check results:\n")
		// The verdict is the flag, not the array: models echo the schema and
		// file a claim they rejected under "verified" with verified:false.
		for _, c := range fc.Verified {
			verdict := "unverified"
			if c.Verified {
				verdict = "verified"
			}
			sb.WriteString("  - ")
			sb.WriteString(verdict)
			sb.WriteString(": ")
			sb.WriteString(agent.Untrusted(c.Claim))
			sb.WriteString(" (")
			sb.WriteString(agent.Untrusted(c.Evidence))
			sb.WriteString(")\n")
		}
		for _, c := range fc.Unverified {
			sb.WriteString("  - unverified: ")
			sb.WriteString(agent.Untrusted(c))
			sb.WriteString("\n")
		}
		for _, c := range fc.Contradictions {
			sb.WriteString("  - contradiction on ")
			sb.WriteString(agent.Untrusted(c.Claim))
			sb.WriteString(" between: ")
			sb.WriteString(agent.Untrusted(strings.Join(c.Sources, "; ")))
			sb.WriteString("\n")
		}
	} else {
		sb.WriteString("\nFact-check did not run: present claims as unverified.\n")
	}
	return sb.String()
}
