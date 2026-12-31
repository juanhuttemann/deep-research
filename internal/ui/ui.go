package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// Action constants returned from the brief confirmation loop.
const (
	actionLaunch = iota
	actionCancel
	// actionRefine changes the plan as the reader asks, run by ui.Run too.
	actionRefine
	// actionClarify asks the plan's questions again; ui.Run, not the brief,
	// makes the new plan.
	actionClarify
)

// Options configures a UI-driven research run.
type Options struct {
	CapturedImages  *agent.ImageSelection
	Question        string
	Assistant       agent.Assistant
	DepthMode       string // "quick" | "standard" | "deep" | "instant" | "" (standard)
	SourcesPerTopic int    // sources per sub-agent; 0 => derived from depth
	SubTopics       int    // exact sub-topic count; 0 => the planner chooses up to the tier's
	NoFollowUps     bool   // skip the follow-up round
	// ResolveConflicts is the conflict round's setting, "" for auto.
	ResolveConflicts string
	// Academic is the paper search setting, "" for auto.
	Academic string
	// RunTimeout is the whole run's deadline as configured, of which the
	// conflict round needs a share left; 0 takes ctx's from the Driver's start.
	RunTimeout time.Duration
	SearchOff  bool // no web search: an instant plan is refused
	// NoPapers reports whether the run of a plan treats no page as a paper,
	// whatever the plan says: where its searches do not. Nil is never.
	NoPapers    func(*Plan) bool
	Replay      bool       // a replay of a trace, recorded as one
	Report      ReportSpec // the report's shape; the zero value for standard
	Concurrency int        // sub-agents searching concurrently; 0 => 3
	// ChosenConcurrency is the concurrency the run was given (a flag, the
	// start screen), stamped on the plan it makes; 0 when none was.
	ChosenConcurrency int
	// Effort is the run's chosen reasoning effort cap (--effort, the start
	// screen), stamped on the plan it makes; "" for auto.
	Effort string
	// OnConcurrency is told the final plan's concurrency when it is below
	// Concurrency, before any search: the CLI lowers the run's limits to it.
	OnConcurrency func(n int)
	// FactCheckMaxCalls is the most calls the fact-check is split into
	// (fact_check_max_calls); 0 for MaxCheckCalls.
	FactCheckMaxCalls int
	JSONL             bool     // emit structured JSONL events
	Quiet             bool     // minimal, non-interactive output
	NoColor           bool     // disable ANSI colour
	OutDir            string   // report output dir (default "reports")
	OutRoot           *os.Root // when set, binds artifact writes and stem claims to this open root
	// Flat saves the run's files straight into OutDir, as every run was
	// once saved, instead of in a folder of its own there: a replay's, whose
	// directory the page, compare and the kb read one level deep.
	Flat      bool
	Input     io.Reader // interactive stdin; nil => non-interactive
	Stdout    io.Writer
	Stderr    io.Writer
	Bell      func(string)     // OS/notification hook
	Now       func() time.Time // clock (test seam)
	KeyScript string           // scripted key sequence for tests (non-TTY)
	// Plan, when set, is run as it is: no planning call and no brief, since
	// it was confirmed where it was edited. DepthMode and SourcesPerTopic do
	// not apply to it.
	Plan *Plan
	// PlanOnly stops once the plan is made and emitted, before any search.
	PlanOnly bool
	// OnPlan, when set, is given the plan once it is confirmed, before the
	// first search: the plan a resumed run must run again.
	OnPlan func(*Plan)
	// Domains confines the search to these sites, each checked before the
	// run plans. A Plan handed in brings its own.
	Domains []string
	// Clarify asks what the question leaves open before planning, when
	// there is someone to ask: the terminal, or --clarify-only's caller.
	Clarify bool
	// ClarifyOnly stops once the questions are asked, before planning,
	// with the questions in the result and on the clarify event.
	ClarifyOnly bool
	// Refine, when set, is a change to make to Plan (--refine): the run ends
	// with the changed plan, as PlanOnly does.
	Refine string
	// Answers, when set, are what the reader already clarified (--answers):
	// the run asks nothing and plans for them.
	Answers *Clarified
	// Revisit are the pages the reader chose from earlier runs to read
	// again, put on a plan the run makes (a plan handed in has its own).
	Revisit []Revisit
	// PriorRun, when set, finds an earlier run of the plan's question (the
	// one the run is saved under) for the plan's review to name; ok is
	// false for none. It is asked only when the review is drawn for a
	// reader: ui does not read the knowledge base, so the CLI, which does,
	// looks.
	PriorRun func(question string) (p PriorRun, ok bool)
	// guard holds the signals of an interactive run, set by Run.
	guard *runGuard
}

// RunResult carries the artifacts produced by a run.
type RunResult struct {
	// Plan is the plan the run used, set once planning succeeds.
	Plan *Plan
	// Clarified is a --clarify-only run's questions.
	Clarified *Clarified
	// Unplanned is the questions and the answers a run had in hand when its
	// plan step failed, with what asking cost: the reader's typed answers,
	// which the CLI saves for --answers rather than lose with the run.
	Unplanned *Clarified
	// AnswersPath is where the CLI saved Unplanned.
	AnswersPath string
	Report      *agent.ResearchResult
	MDPath      string
	PDFPath     string
	JSONPath    string
	// ChartPaths are the drawn charts' SVGs, which the report links to.
	ChartPaths []string
	// TracePath is the --trace file, written by the CLI after the run.
	TracePath string
	// Checkpoint is the resumable checkpoint a run that did not finish in
	// full left on disk, set by the CLI; empty once a run completes.
	Checkpoint string
	Cancelled  bool
	// KeysHeld is set when the run could not stop reading keys from the
	// terminal: what is typed at it next goes to that reader, not to a
	// prompt opened after the run.
	KeysHeld bool
	// outDir and outRoot are the output directory's path and, when drsh serve
	// holds it open, its handle, which the files were written through.
	outDir  string
	outRoot *os.Root
}

// Moved reports whether the files were written through a directory held open
// whose path no longer names it: it was moved or replaced meanwhile, so the
// result's paths point where the files are not.
func (r RunResult) Moved() bool {
	return r.outRoot != nil && !namesRoot(r.outDir, r.outRoot)
}

// Paths lists the artifacts that were actually written; a failed write left
// its path empty. Once the directory Moved, they are named relative to it:
// that is still true of them, and the serve page opens the report by it.
func (r RunResult) Paths() []string {
	var paths []string
	for _, p := range append([]string{r.MDPath, r.PDFPath, r.JSONPath}, append(r.ChartPaths, r.TracePath)...) {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if r.Report != nil && r.Report.Images != nil && r.JSONPath != "" {
		for _, im := range r.Report.Images.Approved {
			paths = append(paths, filepath.Join(filepath.Dir(r.JSONPath), im.File))
		}
	}
	if len(paths) > 0 && r.Moved() {
		return relativeTo(r.outDir, paths)
	}
	return paths
}

// relativeTo names each of paths, files under dir, relative to it.
func relativeTo(dir string, paths []string) []string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = p
		if rel, err := filepath.Rel(dir, p); err == nil {
			names[i] = filepath.ToSlash(rel)
		}
	}
	return names
}

// Run executes the full interactive (or headless) research experience.
func Run(ctx context.Context, opts Options) (RunResult, error) {
	o := opts.withDefaults()

	renderer := newRunRenderer(o.Stdout, o.NoColor)
	// The renderer hides the cursor and runs an animation goroutine while the
	// live frame is up. Both are released here so an error path cannot leave
	// the terminal without a cursor.
	defer renderer.Close()

	interactive := isTTYReader(o.Input) && CanDraw(o.Stdout) && !o.Quiet && !o.JSONL
	o.guard = guardRun(interactive)
	defer o.guard.stop()
	sink := o.buildSink(renderer, interactive)
	// Planning runs before the driver exists, and under --jsonl nothing else
	// is on the stream while it does: a slow or retried plan call looked
	// exactly like a hung process to whatever was watching.
	if o.JSONL {
		wireProgress(o.Assistant, func(e Event) { e.Phase = "Plan"; sink.Emit(e) })
	}

	script := o.scriptInput()
	// The plan's stage: the sites' check, the questions and the planner.
	planStage := agent.NewStage(planStageName, o.Now())
	// The planning done in the steps before this one, handed in with the
	// plan or the answers: this process's own is added to it.
	planStage.Carry(o.handedCost())
	startSpending(o.Assistant, sink, o.handedCost())
	wireSwitch(o.Assistant, sink)
	plan, usable, err := o.scopedPlan(agent.WithStage(ctx, planStage), sink, o.asker(ctx, renderer, interactive, script))
	planStage.End(o.Now())
	if err != nil {
		return o.endedBeforePlan(ctx, sink, err, planStage)
	}

	var input Input
	giveBack := o.guard.take(func() func() {
		input = o.openInput(interactive, script)
		return handBack(input, renderer)
	})
	defer input.Close()
	defer giveBack()

	// Phase 1: brief confirmation.
	var cancelled bool
	// The brief's replanning is the Plan stage's work (planAgain).
	if plan, cancelled = o.confirmBrief(agent.WithStage(ctx, planStage), input, renderer, plan, interactive); cancelled {
		return RunResult{Cancelled: true}, nil
	}
	if plan, err = o.readyWithVision(agent.WithStage(ctx, planStage), plan, planStage, sink); err != nil {
		return RunResult{}, err
	}
	res := RunResult{Plan: plan, outDir: o.OutDir, outRoot: o.OutRoot}
	if o.PlanOnly {
		return res, nil
	}

	// Phase 2: live research via the driver.
	driver := NewDriver(o.Assistant, sink, input, o.finalConcurrency(plan))
	driver.now = o.Now
	driver.stages = planned(planStage, o.Plan == nil)
	driver.domains = usable
	driver.frame = renderer
	driver.noCheckpoint = o.Replay
	driver.maxChecks = o.FactCheckMaxCalls
	driver.runTimeout = o.RunTimeout
	driver.noPapers = o.NoPapers
	driver.capturedImages = o.CapturedImages
	// Only an interactive run has a key reader to take the clicks' reports.
	renderer.TrackClicks(interactive)
	if interactive || o.JSONL {
		// A retried model call is the assistant's own progress line. Without
		// routing it into the events, a retry that takes minutes looks like a
		// frozen spinner on the frame and like silence on the stream. Other
		// non-interactive runs keep the stderr logger the CLI installed.
		wireProgress(o.Assistant, driver.emit)
	}
	if interactive {
		// The frame took no usage while the questions and the plan were
		// asked: it starts from what they spent, not from the next answer,
		// which a run searching for minutes waits for.
		sayTotals(o.Assistant, driver.emit)
	}

	result, err := driver.Run(ctx, plan)
	if err != nil {
		return ended(ctx, res, err)
	}
	res.Report = result
	res.Cancelled = false

	// Snapshot the timeline under the sink's lock so the export never reads
	// a slice mid-append.
	m := BuildMeta(result, sink.TimelineSnapshot(), plan.Depth.Key, driver.tokens, driver.sources)
	m.ReportSpec = plan.Report
	m.Table = m.table()
	m.Clarifications = plan.Clarifications
	m.Revisits, m.Replay = driver.Revisits(), &o.Replay
	m.ConflictRound = driver.conflicts
	res.MDPath, res.PDFPath, res.JSONPath, res.ChartPaths = o.writeArtifacts(result, m)
	// Phase 3: report + exports.
	// In JSONL mode stdout carries only the structured stream, so the human
	// report is rendered only when we are not emitting JSONL.
	if !o.JSONL && !o.Quiet {
		renderer.RenderReport(result, driver.sources, driver.tokens)
	}
	o.announce(result, res)
	res.KeysHeld = driver.stopKeys()
	return res, nil
}

// finalConcurrency is the concurrency the run searches with: the one it
// was started with, or the final plan's when that is lower. The brief can
// switch a run to instant (1) after the CLI set its limits, and an instant
// plan written before plans carried a concurrency reads as the configured
// one until Instantly stamps it: the Driver and the limits then ran at 3
// and 8 under a plan that said 1.
func (o Options) finalConcurrency(plan *Plan) int {
	n := o.Concurrency
	if n <= 0 {
		n = DefaultConcurrency
	}
	if plan.Concurrency <= 0 || plan.Concurrency >= n {
		return n
	}
	if o.OnConcurrency != nil {
		o.OnConcurrency(plan.Concurrency)
	}
	return plan.Concurrency
}

// ready checks the plan the run is about to search and announces it. The
// brief can switch a run to instant after the CLI checked it: an instant
// answer from findings the model wrote is what instant runs promise not to
// be.
//
// An instant plan is launched at its least whatever was edited on the way
// (a plan file, the page's review): instant is every option at its least.
func (o Options) readyWithVision(ctx context.Context, plan *Plan, stage *agent.Stage, sink *MultiSink) (*Plan, error) {
	if plan.Report.Images && !o.Replay {
		if err := agent.VerifyVision(ctx, o.Assistant); err != nil {
			return nil, err
		}
	}
	return o.ready(withCost(plan, stage), sink)
}

// CheckVision verifies that a's model reads images before a run of plan, as
// the serve page's review does when images are turned on. The probe is
// planning the run pays for, so it runs as the run's own Plan stage would:
// a's counters start from what the plan already spent, no probe starts past
// a cap, and what it spent, succeeded or failed, comes back in the returned
// plan's cost for the run of it to count once. spent says a probe was
// attempted, so the plan returned with an error carries its cost. A cached
// verification makes no call, whatever the caps, and hands plan back as it
// was: a probe that crossed a cap left every later edit of the review
// refused.
func CheckVision(ctx context.Context, a agent.Assistant, plan *Plan) (checked *Plan, spent bool, err error) {
	if v, ok := a.(interface{ VisionStatus() string }); ok && v.VisionStatus() == "verified" {
		return plan, false, agent.VerifyVision(ctx, a)
	}
	var handed agent.StageStats
	if plan.Cost != nil {
		handed = *plan.Cost
	}
	if c, ok := a.(interface{ CarrySpending(agent.StageStats) }); ok {
		c.CarrySpending(handed)
	}
	// Refused here rather than by the agent's own check, whose error would
	// read as a model that cannot see.
	if s, ok := spendingOf(a); ok {
		if err := s.Exceeded(); err != nil {
			return plan, false, fmt.Errorf("images not checked: %w", err)
		}
	}
	stage := agent.NewStage(planStageName, time.Now())
	stage.Carry(handed)
	err = agent.VerifyVision(agent.WithStage(ctx, stage), a)
	stage.End(time.Now())
	if stage.Stats().Attempts == handed.Attempts {
		return plan, false, err
	}
	return withCost(plan, stage), true, err
}

func (o Options) ready(plan *Plan, sink *MultiSink) (*Plan, error) {
	// Checked here as well as by the CLI: the brief and the page's review
	// can switch a run to instant, and an instant answer is unchecked.
	if plan.Instant && len(plan.Revisit) > 0 {
		return nil, errors.New("an instant run reads no page again: it is not fact-checked, and a revisited page is evidence to check; pick another depth, or drop --revisit")
	}
	if plan.Instant {
		if o.SearchOff {
			return nil, errors.New("an instant run answers from a web search, and search is off: set search_engine (drsh setup), or pick another depth")
		}
		plan = plan.Instantly()
	}
	if o.OnPlan != nil {
		o.OnPlan(plan)
	}
	sink.Emit(Event{Type: PlanReady, Plan: plan})
	return plan, nil
}

// endedBeforePlan reports a run that stopped before it had a plan: at the
// questions, by the reader's Ctrl-C or with a --clarify-only run's
// questions, sent with what asking them took (planned), or on err. A plan
// step that failed sends what it took too (PlanCost).
func (o Options) endedBeforePlan(ctx context.Context, sink *MultiSink, err error, planned *agent.Stage) (RunResult, error) {
	var stopped errStopped
	switch {
	case errors.As(err, &stopped) && stopped.c != nil:
		c := *stopped.c
		c.Cost = costOf(planned)
		sink.Emit(Event{Type: ClarifyReady, Questions: &c.Questions, Cost: c.Cost})
		return RunResult{Clarified: &c}, nil
	case errors.As(err, &stopped):
		return RunResult{Cancelled: true}, nil
	}
	if cost := costOf(planned); o.PlanOnly && cost != nil {
		sink.Emit(Event{Type: PlanCost, Cost: cost})
	}
	// A cancel can arrive while the plan call is still out (the browser's
	// cancel button can press it there); it is the same stop as Esc later.
	res, err := ended(ctx, RunResult{}, err)
	var unplanned errUnplanned
	if err != nil && errors.As(err, &unplanned) {
		c := *unplanned.c
		c.Cost = costOf(planned)
		res.Unplanned = &c
	}
	return res, err
}

// errUnplanned is a plan step that failed with answers in hand: a spending
// cap crossed on the clarifier's call refused the planner after the reader
// had answered, and the answers went with the run.
type errUnplanned struct {
	c   *Clarified
	err error
}

func (e errUnplanned) Error() string { return e.err.Error() }
func (e errUnplanned) Unwrap() error { return e.err }

// ended reports a run that stopped on err. Esc or the cancel button is a
// deliberate stop, so it reports as a cancellation rather than a failure; a
// timeout still fails, because a deadline that expired is not something the
// reader asked for.
func ended(ctx context.Context, res RunResult, err error) (RunResult, error) {
	if errors.Is(err, context.Canceled) && ctx.Err() != context.DeadlineExceeded {
		res.Cancelled = true
		return res, nil
	}
	return RunResult{}, err
}

// errStopped ends a run before its plan: the reader pressed Ctrl-C at a
// question, or c holds the questions a --clarify-only run asked.
type errStopped struct{ c *Clarified }

func (errStopped) Error() string { return "stopped before planning" }

// scopedPlan checks the run's domain list, asks what the question leaves
// open, then plans: a list with nothing usable on it ends the run before any
// model call. usable is what the search was confined to; the plan keeps the
// list as asked.
func (o Options) scopedPlan(ctx context.Context, sink *MultiSink, ask askFunc) (plan *Plan, usable []string, err error) {
	if err := o.verifyVision(ctx); err != nil {
		return nil, nil, err
	}
	if o.ClarifyOnly {
		// The sites are the plan's to check: the stage after this one runs
		// the same check, and fetched twice each would take twice as long.
		// The clarifier's search still keeps to them, unchecked.
		o.scopeUnchecked()
		return nil, nil, o.clarifyOnly(ctx, sink)
	}
	domains := o.Domains
	if o.Plan != nil && len(domains) == 0 {
		domains = o.Plan.Domains
	}
	// Parsed here, where every run passes, and not only where a list is
	// typed: a resumed checkpoint's list went straight to the search, so
	// "localhost" was searched and "GO.DEV" matched no result at all.
	if domains, err = tools.ParseDomains(domains); err != nil {
		return nil, nil, err
	}
	if o.Refine != "" {
		// Checked by the run of the changed plan, as after --clarify-only.
		o.Domains = domains
		o.scopeUnchecked()
	} else if usable, err = o.checkSources(ctx, sink, domains); err != nil {
		return nil, nil, err
	}
	c, stop, err := o.clarified(ctx, ask)
	switch {
	case err != nil:
		return nil, nil, err
	case stop:
		return nil, nil, errStopped{}
	}
	if plan, err = o.plan(ctx, c); err != nil {
		if len(c.Answers) > 0 {
			err = errUnplanned{c: &c, err: err}
		}
		return nil, nil, err
	}
	if o.Refine != "" {
		o.noteGrown(sink, o.Plan, plan)
	}
	plan.Domains = domains
	// A plan handed in carries its own choice of pages to revisit.
	if o.Plan == nil {
		plan.Revisit = o.Revisit
	}
	return plan, usable, nil
}

// clarifyOnly asks the clarifier and sends what it asked, none when it
// asked nothing or clarify is off: the caller moves on to the plan the same
// way either way.
func (o Options) clarifyOnly(ctx context.Context, sink *MultiSink) error {
	c, _, err := o.clarified(ctx, nil)
	if err != nil {
		return err
	}
	qs := c.Questions
	if qs == nil {
		qs = []Question{}
	}
	// Sent by endedBeforePlan, once the stage that asked them has ended.
	return errStopped{c: &Clarified{Questions: qs, Answers: []Clarification{}}}
}

// plan is the plan to run: the one handed in, or the planner's for the
// reading c.
func (o Options) plan(ctx context.Context, c Clarified) (*Plan, error) {
	if o.Plan == nil {
		return o.buildPlan(ctx, c)
	}
	if o.Refine == "" {
		return o.Plan, nil
	}
	defer o.planStatus("Changing the plan")()
	p, err := o.refined(ctx, o.Plan, o.Refine)
	if err != nil {
		return nil, planFailed(err)
	}
	return p, nil
}

// planStatus shows a planning call under label, with the assistant's own
// progress, until the returned function is called. Both happen inside the
// call, and the progress logger was only wired after it, so the one phase
// with nothing on screen behind it was also the one that explained nothing.
func (o Options) planStatus(label string) func() {
	if o.Quiet || o.JSONL {
		return func() {}
	}
	plain := o.plainProgress()
	setStatus, stop := o.spinner(label)
	// A log prints the retry notice as a line of its own.
	o.Assistant.SetProgress(callProgress(setStatus, CanAnimate(o.Stderr, plain)))
	return func() {
		stop()
		// Hand the logger back once the spinner is gone: it writes to a row
		// that no longer exists, and the CLI's own stderr logger is what the
		// non-interactive phases expect.
		o.Assistant.SetProgress(func(msg string) { _, _ = fmt.Fprintf(o.Stderr, "%s\n", msg) })
	}
}

// spinner is a planning step's StatusSpinner, stopped before a signal ends
// the process: a frame drawn after the shell's screen is back stayed on it.
func (o Options) spinner(label string) (set func(string), stop func()) {
	stop = o.guard.take(func() (halt func()) {
		set, halt = StatusSpinner(o.Stderr, label, o.plainProgress())
		return halt
	})
	return set, stop
}

// plainOffScreen is whether a run that draws no live UI keeps every escape
// code off the console as well: on Windows, where such a run was always
// plain, --silent and redirected output still are. A unix terminal has its
// styled --silent report, and its spinner on stderr whatever stdout is.
const plainOffScreen = runtime.GOOS == "windows"

// plainProgress is whether the planning steps' progress on stderr is printed
// as lines instead of a spinner.
func (o Options) plainProgress() bool {
	return o.NoColor || plainOffScreen && !isTTYWriter(o.Stdout)
}

// callProgress is the progress logger of a clarify or plan call shown on one
// row by set. The row already names the step, so the call's own name is left
// out of its status: "Planning research — planning — thinking · 0:12". With
// keepRetry a retry notice stays beside the status: the second attempt's
// status replaced it at once, and its clock started over with no reason shown.
func callProgress(set func(string), keepRetry bool) func(string) {
	var (
		mu    sync.Mutex
		retry string
	)
	return func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range []string{agent.ClarifyLabel, agent.PlanLabel} {
			if status, ok := strings.CutPrefix(msg, l+" — "); ok {
				set(status + retry)
				return
			}
		}
		if keepRetry && strings.HasPrefix(msg, "retrying ") {
			retry = " · " + msg
		}
		set(msg)
	}
}

// asker is who answers the clarifier's questions: the terminal, the scripted
// keys, or nobody.
func (o Options) asker(ctx context.Context, r *Renderer, interactive bool, script Input) askFunc {
	switch {
	case script != nil && !o.JSONL:
		return askScripted(script, r)
	case interactive:
		return o.askOnTerminal(ctx)
	}
	return nil
}

// buildPlan runs the planning phase for the reading c and applies the
// configured source budget.
func (o Options) buildPlan(ctx context.Context, c Clarified) (*Plan, error) {
	// One sub-topic is the question itself: a planner call to rephrase it
	// would take longer than the search it plans. It returns before the
	// spinner starts: started first, it was never stopped on this path and
	// repainted stderr for the rest of the process.
	instant := depthMode(o.DepthMode).IsInstant()
	if instant && o.SubTopics == 1 {
		plan := InstantPlan(o.Question, depthMode(o.DepthMode), o.SourcesPerTopic)
		plan.NoFollowUps, plan.Report, plan.Concurrency, plan.Effort = o.NoFollowUps, o.Report, o.ChosenConcurrency, o.Effort
		plan.ResolveConflicts, plan.Academic = o.ResolveConflicts, o.Academic
		plan.Questions, plan.Clarifications = c.Questions, c.Answers
		return plan, nil
	}
	// Planning is one model call with nothing on screen behind it, so it is
	// the whole of the dead air between launching the CLI and the brief.
	stopStatus := o.planStatus("Planning research")
	planner := NewPlanner(o.Assistant, depthMode(o.DepthMode))
	planner.SubTopics, planner.Reading, planner.Papers = o.SubTopics, c.Answers, o.Academic == "" && !instant
	plan, err := planner.Plan(ctx, o.Question)
	stopStatus()
	if err != nil {
		return nil, planFailed(err)
	}
	plan.NoFollowUps, plan.Report, plan.Instant = o.NoFollowUps, o.Report, instant
	plan.Concurrency, plan.Effort, plan.ResolveConflicts, plan.Academic = o.ChosenConcurrency, o.Effort, o.ResolveConflicts, o.Academic
	plan.Questions, plan.Clarifications = c.Questions, c.Answers
	if o.SourcesPerTopic <= 0 {
		return plan, nil
	}
	// A request the run budget cannot honour is reported, not silently
	// reduced: --sources 20 across four sub-agents used to yield 12.
	plan, capped := plan.WithSourcesPerTopic(o.SourcesPerTopic)
	if capped {
		_, _ = fmt.Fprintf(o.Stderr,
			"warning: %d sources per sub-agent exceeds the %d-source run budget; using %d per sub-agent\n",
			o.SourcesPerTopic, maxRunSources, plan.PerTopic())
	}
	return plan, nil
}

// planFailed is a planner's error for the reader: with the fix, where a search
// setting stopped it.
func planFailed(err error) error {
	if tools.SettingStopped(err) {
		return noSearch(settingStop, err)
	}
	return fmt.Errorf("plan: %w", err)
}

// confirmBrief runs the plan-confirmation loop and reports whether the reader
// cancelled. It is skipped under --jsonl: stdout is the machine stream there,
// so drawing a brief would corrupt it, and there is no human present to
// confirm a plan.
//
// A plan handed in was confirmed where it was edited, a plan-only run
// stops before anyone could act on a confirmation, and an instant run has
// no brief: waiting on one would take longer than the run.
func (o Options) confirmBrief(ctx context.Context, input Input, r *Renderer, plan *Plan, interactive bool) (*Plan, bool) {
	if o.Plan != nil || o.PlanOnly || plan.Instant || (!interactive && (o.KeyScript == "" || o.JSONL)) {
		return plan, false
	}
	o.briefNotes(input, r, plan)
	// Drawn in place, as the start screen it follows is, and cleared after:
	// drawn from the top of the screen, a cancelled brief brought the start
	// screen back at the top, not where it had been. A launch clears it
	// before the live frame takes the screen.
	// Bound by the run: a deadline that passed, or a cancel from the serve
	// page, left the brief waiting for a key past both.
	keys := &keptInput{Input: ctxInput{Input: input, ctx: ctx}}
	if interactive {
		defer r.Inline(keys)()
	}
	for {
		var action int
		var change string
		plan, action, change = waitBrief(keys, r, plan, func(np *Plan) error {
			return o.verifyBriefImages(ctx, np)
		})
		switch action {
		case actionRefine:
			if err := o.verifyBriefImages(ctx, plan); err != nil {
				r.SetBriefNote(err.Error())
				continue
			}
			plan = o.refineBrief(ctx, keys, r, plan, change)
		case actionClarify:
			if err := o.verifyBriefImages(ctx, plan); err != nil {
				r.SetBriefNote(err.Error())
				continue
			}
			var stop bool
			if plan, stop = o.reclarify(ctx, keys, r, plan); stop {
				return plan, true
			}
		default:
			return plan, action == actionCancel
		}
	}
}

func (o Options) verifyBriefImages(ctx context.Context, plan *Plan) error {
	if !plan.Report.Images || o.Replay {
		return nil
	}
	if plan.Instant || plan.Depth.IsInstant() {
		return errors.New("instant runs are text-only: turn images off or select a checked depth")
	}
	return agent.VerifyVision(ctx, o.Assistant)
}

// briefNotes are what the brief says above its keys before the first one:
// the keys typed while planning that it dropped, and an earlier run of the
// question.
func (o Options) briefNotes(input Input, r *Renderer, plan *Plan) {
	// --depth / max_depth set the starting budget; pressing "d" is a later,
	// explicit choice by the reader, so the tier it selects wins outright.
	// Re-applying the flag here is what made the key look dead: it cycled the
	// label while pinning every visible number to the configured value.
	// Keys typed while planning are discarded — a plan cannot be confirmed
	// before it is shown — but a dropped Enter with no word read as a hang.
	if in, ok := input.(interface{ Ignored() int }); ok && in.Ignored() > 0 {
		keys := "1 key typed while planning was"
		if n := in.Ignored(); n > 1 {
			keys = fmt.Sprintf("%d keys typed while planning were", n)
		}
		r.SetBriefNote(keys + " ignored — review the plan, then press Enter")
	}
	if o.PriorRun != nil {
		if p, ok := o.PriorRun(plan.Question); ok {
			r.SetPriorNote(PriorRunNote(p, time.Now()))
		}
	}
}

// buildSink sends events to the machine stream, the live UI or, on a pipe,
// the renderer's one-line-per-event log. --jsonl never draws either (the
// stream owns stdout), and a terminal stdout with a piped stdin gets neither:
// it is not plain, so it would draw a live frame with no key reader.
func (o Options) buildSink(renderer *Renderer, interactive bool) *MultiSink {
	var sinks []Sink
	if o.JSONL {
		sinks = append(sinks, JSONL{W: o.Stdout})
	}
	if interactive || (renderer.plain && !o.Quiet && !o.JSONL) {
		sinks = append(sinks, renderer)
	}
	return &MultiSink{Sinks: sinks}
}

// wireProgress routes the assistant's progress into events: which model is
// asked and each retry as Info, streamed-phase status as transient Info — one
// row replaced in place on the frame, not an activity line every five seconds
// — the reasoning behind it as Thinking, which only the page shows, and the
// token total as Token after each call, so the count moves through the
// phases after research instead of waiting for the run's end.
func wireProgress(a agent.Assistant, emit func(Event)) {
	a.SetProgress(func(msg string) { emit(Event{Type: Info, Detail: msg}) })
	if s, ok := a.(interface{ SetStatus(func(string)) }); ok {
		s.SetStatus(func(msg string) { emit(Event{Type: Info, Detail: msg, Transient: true}) })
	}
	if s, ok := a.(interface {
		SetThinking(func(string, string, bool))
	}); ok {
		s.SetThinking(func(text, part string, first bool) {
			e := Event{Type: Thinking, Detail: text, Part: part}
			if first {
				e.Status = "start"
			}
			emit(e)
		})
	}
	if s, ok := a.(interface {
		SetCalls(func(string, agent.CallState))
	}); ok {
		s.SetCalls(func(part string, st agent.CallState) { emit(Event{Type: Call, Part: part, Call: &st}) })
	}
	if s, ok := a.(interface{ SetUsage(func(int)) }); ok {
		s.SetUsage(func(total int) {
			usd, search := spentUSD(a)
			emit(Event{Type: Token, Tokens: total, CostUSD: usd, SearchCostUSD: search})
		})
	}
	if s, ok := a.(interface{ SetThrottle(func(agent.Throttle)) }); ok {
		s.SetThrottle(func(t agent.Throttle) { emit(ThrottleEvent(t)) })
	}
}

// wireSwitch makes an event of each switch between search engines
// (search_fallback) that planning makes. As a progress line it was a passing
// word beside the live terminal's spinner, and a run whose first engine was
// back by the time its plan was approved never said that the plan came from
// another. A switch in the research is a line of its topic (runSubAgent).
func wireSwitch(a agent.Assistant, sink Sink) {
	if s, ok := a.(interface{ SetSwitch(func(string)) }); ok {
		s.SetSwitch(func(line string) { sink.Emit(Event{Type: Info, Phase: planStageName, Detail: line}) })
	}
}

// planStageName names the stage planning is recorded in, carried in from
// the steps before the run included.
const planStageName = "Plan"

// handedCost is the planning done before this step, in the steps that made
// the plan or asked the questions it is handed: none for a plan written by
// hand, or answers typed in.
func (o Options) handedCost() agent.StageStats {
	var c agent.StageStats
	if o.Plan != nil && o.Plan.Cost != nil {
		c = c.Plus(*o.Plan.Cost)
	}
	if o.Answers != nil && o.Answers.Cost != nil {
		c = c.Plus(*o.Answers.Cost)
	}
	return c
}

// withCost is plan carrying what it took so far (planned), the steps
// before this one and the brief's replanning included: the plan a
// --plan-only or --refine step hands on for the run of it to count, and the
// one a run records in its checkpoint, for a resumed run to count.
func withCost(plan *Plan, planned *agent.Stage) *Plan {
	np := *plan
	np.Cost = costOf(planned)
	return &np
}

// costOf is what s recorded, to hand on to the next step: nil for no model
// call and no search, as planned records no stage for it.
func costOf(s *agent.Stage) *agent.StageStats {
	if len(planned(s, false)) == 0 {
		return nil
	}
	st := s.Stats()
	return &st
}

// planned is the run's Plan stage when it did planning work: it made its
// plan, it checked a handed-in one with model calls or searches (the
// sites' check), or the plan carried the calls that made it (Plan.Cost). A run of a plan made elsewhere (--plan, the serve page's
// review, a resume) recorded a Plan stage of no time and no calls, which
// read as planning that took nothing.
func planned(s *agent.Stage, madeHere bool) []*agent.Stage {
	if st := s.Stats(); madeHere || st.ModelCalls > 0 || st.Searches > 0 {
		return []*agent.Stage{s}
	}
	return nil
}

// ThrottleEvent is the event for a change of the run's limits, its line
// written once here for both surfaces.
func ThrottleEvent(t agent.Throttle) Event {
	return Event{Type: Throttle, Detail: t.Text(), Throttle: &t}
}

// scriptInput is the scripted keys, read once for the questions and the
// brief alike; nil without a script.
func (o Options) scriptInput() Input {
	if o.KeyScript == "" {
		return nil
	}
	return NewByteReader([]byte(o.KeyScript))
}

// openInput returns the single Input used for both the brief and the run.
// Acquiring it twice would put the terminal in raw mode, then capture that
// already-raw state as the "original" to restore, leaving the shell without
// echo after the run.
func (o Options) openInput(interactive bool, script Input) Input {
	switch {
	case script != nil:
		return script
	case interactive:
		return NewInput(o.Input, func(msg string) {
			_, _ = fmt.Fprintf(o.Stderr, "warning: %s\n", msg)
		})
	default:
		return NewByteReader(nil)
	}
}

// writeArtifacts persists the markdown, PDF and metadata exports. A write that
// fails is reported on stderr and yields an empty path, so a missing artifact
// is visible instead of quietly absent from the "Saved to" list.
func (o Options) writeArtifacts(result *agent.ResearchResult, m Meta) (md, pdf, meta string, charts []string) {
	if !o.Flat {
		return o.saveRunDir(result, m)
	}
	write := func() error {
		md, pdf, meta, charts = o.writeRun(result, m)
		return nil
	}
	// Held from the charts to the .json that names them: a chart another run
	// drew too is left as it is, and that run deleted in between (DeleteRun)
	// took it, seeing no run that names it. The run is written all the same
	// when the lock cannot be taken.
	if len(drawnCharts(result.Analysis)) == 0 || o.lockCharts(write) != nil {
		_ = write()
	}
	return md, pdf, meta, charts
}

// lockCharts runs fn holding the output directory's charts lock. An error is
// the lock not taken, and fn not run: fn itself returns none.
func (o Options) lockCharts(fn func() error) error {
	if o.OutRoot != nil {
		return lockFileInRoot(o.OutRoot, chartsLock, saveLockWait, fn)
	}
	if err := os.MkdirAll(o.OutDir, 0o755); err != nil {
		return err
	}
	return lockFile(filepath.Join(o.OutDir, chartsLock), saveLockWait, fn)
}

// writeRun is writeArtifacts under the charts lock.
func (o Options) writeRun(result *agent.ResearchResult, m Meta) (md, pdf, meta string, charts []string) {
	// The report links its charts by name, so they go beside it, and
	// before its .json makes the run one the page opens.
	var err error
	if o.OutRoot != nil {
		charts, err = writeChartsInRoot(result.Analysis, o.OutRoot, o.OutDir, ".")
	} else {
		charts, err = WriteCharts(result.Analysis, o.OutDir)
	}
	if err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "warning: could not write the charts: %v\n", err)
	}
	md, pdf, meta = o.saveArtifacts(result, m)
	o.warnPDF(result, pdf)
	return md, pdf, meta, charts
}

// pdfDroppedText is the warning for a PDF with characters no font has.
const pdfDroppedText = "PDF export replaced characters no font has with ?; pdf_font can name a font that has them, and the Markdown and JSON artifacts keep the full text"

// warnPDF says when the PDF written had characters it could not set.
func (o Options) warnPDF(result *agent.ResearchResult, pdf string) {
	if pdf != "" && pdfDropsText(MarkdownReport(result), drawnCharts(result.Analysis)) {
		_, _ = fmt.Fprintln(o.Stderr, "warning: "+pdfDroppedText)
	}
	for _, e := range PDFFontErrors() {
		_, _ = fmt.Fprintf(o.Stderr, "warning: %s\n", e)
	}
}

// keep is path, or "" with a warning when its write failed.
func (o Options) keep(path string, err error) string {
	if err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "warning: could not write %s: %v\n", path, err)
		return ""
	}
	return path
}

// saveArtifacts saves the run under a stem of its own (claimStem), the
// .json last: it is what makes the run one the page, ask and the kb find,
// so none of them finds it before its exports are written. (One that
// failed is missing; the page renders the report from the .json.)
func (o Options) saveArtifacts(result *agent.ResearchResult, m Meta) (md, pdf, meta string) {
	claim := func(write func(stem string) error) error { return claimStem(o.OutDir, result.Question, write) }
	if o.OutRoot != nil {
		claim = func(write func(stem string) error) error { return claimStemInRoot(o.OutRoot, result.Question, write) }
	}
	err := claim(func(stem string) error {
		md, pdf, meta = o.writeFiles(result, stem, m)
		return nil
	})
	if err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "warning: could not save the run in %s: %v\n", o.OutDir, err)
	}
	return md, pdf, meta
}

// saveRunDir saves the run in a folder of its own in the output directory
// (claimRunDir): its charts, its report's exports, then its .json. Its
// charts are its own, so no other run's save or delete is waited for.
func (o Options) saveRunDir(result *agent.ResearchResult, m Meta) (md, pdf, meta string, charts []string) {
	claim := func(write func(name string) error) error { return claimRunDir(o.OutDir, result.Question, write) }
	if o.OutRoot != nil {
		claim = func(write func(name string) error) error { return claimRunDirInRoot(o.OutRoot, result.Question, write) }
	}
	err := claim(func(name string) error {
		var cerr error
		if o.OutRoot != nil {
			charts, cerr = writeChartsInRoot(result.Analysis, o.OutRoot, o.OutDir, filepath.Dir(name))
		} else {
			charts, cerr = WriteCharts(result.Analysis, filepath.Join(o.OutDir, filepath.Dir(name)))
		}
		if cerr != nil {
			_, _ = fmt.Fprintf(o.Stderr, "warning: could not write the charts: %v\n", cerr)
		}
		md, pdf, meta = o.writeFiles(result, name, m)
		return nil
	})
	if err != nil {
		_, _ = fmt.Fprintf(o.Stderr, "warning: could not save the run in %s: %v\n", o.OutDir, err)
	}
	o.warnPDF(result, pdf)
	return md, pdf, meta, charts
}

// writeFiles writes the run's report, PDF and, last, .json at name in the
// output directory, through OutRoot when it is set. It returns the paths
// written, "" for each that failed.
func (o Options) writeFiles(result *agent.ResearchResult, name string, m Meta) (md, pdf, meta string) {
	write := func(rel string, b []byte) error { return writeAtomic(filepath.Join(o.OutDir, rel), b) }
	if o.OutRoot != nil {
		write = func(rel string, b []byte) error { return writeAtomicInRoot(o.OutRoot, rel, b) }
	}
	base := filepath.Join(o.OutDir, name)
	result.Images = o.saveImages(name, result.Images)
	m.Images = result.Images
	report := MarkdownReport(result)
	_, sub := ReportTitle(result.Title, result.Question)
	md = o.keep(base+".md", write(name+".md", []byte(report)))
	pdfData, pages := reportPDF(report, sub, drawnCharts(result.Analysis), imageRasters(result.Images))
	if result.Images != nil {
		result.PDFPages = pages
		m.PDFPages = pages
	}
	pdf = o.keep(base+".pdf", write(name+".pdf", pdfData))
	data, merr := json.MarshalIndent(m, "", "  ")
	if merr == nil {
		merr = write(name+".json", data)
	}
	meta = o.keep(base+".json", merr)
	return md, pdf, meta
}

// announce closes the run out for a human: the report on --silent, otherwise
// a notification and the list of saved artifacts.
//
// JSONL is checked first because it is the only mode with a second writer on
// stdout. With --jsonl --silent the Quiet case used to win and wrote a
// rendered Markdown report into the middle of the event stream, so the stream
// documented as machine-readable did not parse.
func (o Options) announce(result *agent.ResearchResult, res RunResult) {
	switch {
	case o.JSONL:
		// The event stream owns the writer; nothing human-readable joins it.
	case o.Quiet:
		_, _ = fmt.Fprintf(o.Stdout, "%s\n", FormatMarkdown(o.Stdout, WithReading(WithReportImages(result.Summary.Report, result.Images), result.Clarifications), o.NoColor || plainOffScreen))
	default:
		if o.Bell != nil {
			o.Bell(fmt.Sprintf("Research complete: %s", OneLine(result.Question)))
		}
		reportFiles(o.Stdout, o.OutDir, res)
	}
}

func (o Options) withDefaults() Options {
	if o.OutDir == "" {
		o.OutDir = "reports"
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Bell == nil {
		o.Bell = notify
	}
	if o.DepthMode == "" {
		o.DepthMode = "standard"
	}
	o.PlanOnly = o.PlanOnly || o.Refine != ""
	return o
}

// waitBrief drives the brief confirmation loop. It returns the final plan and
// the action: actionLaunch, actionCancel, actionClarify, or actionRefine with
// the change asked for.
func waitBrief(in Input, r *Renderer, plan *Plan, check ...func(*Plan) error) (*Plan, int, string) {
	var checkFn func(*Plan) error
	if len(check) > 0 {
		checkFn = check[0]
	}
	// Draw the brief before blocking on a key. Without this the loop waits on
	// an empty screen, with nothing to say a plan exists or that Enter runs it.
	r.RenderBrief(plan)
	for {
		k, err := readKey(in)
		if err != nil {
			return plan, actionLaunch, "" // EOF => launch
		}
		if heldKey(plan, k.Key) {
			continue // every option at its least: only another depth changes it
		}
		switch k.Key {
		case 0x0d, 0x0a, 0x00: // Enter / CR / NUL
			return plan, actionLaunch, ""
		case KeyQ, KeyEsc, KeyCtrlC:
			return plan, actionCancel, ""
		case KeyC:
			if len(plan.Questions) > 0 {
				return plan, actionClarify, ""
			}
		case KeyP:
			if text, ok := readRefinement(in, r, k.Rest); ok {
				return plan, actionRefine, text
			}
			r.RenderBrief(plan)
		case KeyE:
			plan = addTopic(in, r, plan, k.Rest)
			r.RenderBrief(plan)
		case KeyR:
			renameTopic(in, r, plan, k.Rest)
			r.RenderBrief(plan)
		case KeyX:
			plan = deleteTopic(in, r, plan, k.Rest)
			r.RenderBrief(plan)
		default:
			plan = applyBriefSetting(r, plan, k.Key, checkFn)
		}
	}
}

func applyBriefSetting(r *Renderer, plan *Plan, key Key, check func(*Plan) error) *Plan {
	s, ok := briefSetting(key)
	if !ok {
		return plan
	}
	// A review setting's key moves it to its next choice, through the same
	// ApplyToPlan the serve page's review uses.
	np, err := ApplyToPlan(plan, s.Key, nextChoice(plan, s))
	if err != nil {
		if s.Key == SettingImages {
			r.SetBriefNote(err.Error())
		}
		r.RenderBrief(plan)
		return plan
	}
	if check != nil {
		if err := check(np); err != nil {
			r.SetBriefNote(err.Error())
			r.RenderBrief(plan)
			return plan
		}
		if s.Key == SettingImages {
			r.SetBriefNote("")
		}
	}
	r.RenderBrief(np)
	return np
}

// nextChoice is the choice of s the brief's key moves plan to. A plan that
// revisits pages is never instant: the depth key steps past it rather than
// stopping on the refusal.
func nextChoice(plan *Plan, s Setting) string {
	next := s.Next(PlanValue(plan, s.Key))
	if s.Key == SettingMode && next == ModeInstant && len(plan.Revisit) > 0 {
		next = s.Next(next)
	}
	return next
}

// heldKey is a brief key an instant plan ignores: one that edits the plan
// other than its depth (the sub-topic keys, and those that plan again).
// Instant is every option at its least.
func heldKey(plan *Plan, k Key) bool {
	return plan.Instant && (k == KeyE || k == KeyR || k == KeyX || k == KeyC || k == KeyP)
}

// briefSetting is the review setting key cycles in the brief.
func briefSetting(k Key) (Setting, bool) {
	for _, s := range Settings(RunSettings{}) {
		if s.Review && s.BriefKey != 0 && s.BriefKey == k {
			return s, true
		}
	}
	return Setting{}, false
}

// addTopic asks for a sub-topic and adds it. In line mode it was typed on the
// same line as the key, so seed is already it and there is no second line to
// wait for.
func addTopic(in Input, r *Renderer, plan *Plan, seed string) *Plan {
	name, ok := readPromptSeeded(in, seed, func(text string, cursor int) {
		r.SetPromptAt("add sub-topic", text, cursor)
	})
	r.SetPrompt("", "")
	if !ok || name == "" {
		return plan
	}
	plan.SubTopics = append(plan.SubTopics, SubTopic{Name: truncate(name, 60), Notes: "added by you"})
	return renumbered(plan)
}

// renameTopic edits one sub-topic's name in place. The prompt opens seeded
// with the current name, so a small correction does not mean retyping it.
func renameTopic(in Input, r *Renderer, plan *Plan, seed string) {
	i, ok := pickTopic(in, r, plan, "rename which sub-topic", seed)
	if !ok {
		return
	}
	name, done := readPromptEdit(in, plan.SubTopics[i].Name, func(text string, cursor int) {
		r.SetPromptAt("rename sub-topic", text, cursor)
	})
	r.SetPrompt("", "")
	if name = truncate(name, 60); done && name != "" && name != plan.SubTopics[i].Name {
		// The planner's query and terms were written for the old name; kept,
		// the branch would search and rank for a facet the reader replaced.
		// Whether papers answer it stands, as on the page: a corrected name
		// is still the sub-topic the planner marked.
		old := plan.SubTopics[i]
		plan.SubTopics[i] = SubTopic{ID: old.ID, Name: name, Notes: old.Notes, Papers: old.Papers}
	}
}

// deleteTopic drops one sub-topic. The last one is not deletable: a plan with
// no branches has nothing to research.
func deleteTopic(in Input, r *Renderer, plan *Plan, seed string) *Plan {
	i, ok := pickTopic(in, r, plan, "delete which sub-topic", seed)
	if !ok || len(plan.SubTopics) < 2 {
		return plan
	}
	plan.SubTopics = slices.Delete(plan.SubTopics, i, i+1)
	return renumbered(plan)
}

// pickTopic asks which sub-topic a key applies to and returns its index. An
// answer that is not a listed number is treated as "never mind", so a typo
// cannot delete the wrong branch.
func pickTopic(in Input, r *Renderer, plan *Plan, label, seed string) (int, bool) {
	answer, ok := readPromptSeeded(in, seed, func(text string, cursor int) {
		r.SetPromptAt(fmt.Sprintf("%s (1-%d)", label, len(plan.SubTopics)), text, cursor)
	})
	r.SetPrompt("", "")
	n, err := strconv.Atoi(strings.TrimSpace(answer))
	if !ok || err != nil || n < 1 || n > len(plan.SubTopics) {
		return 0, false
	}
	return n - 1, true
}

// renumbered re-derives the plan after the sub-topic list changed: IDs stay
// unique and in listed order, and the source budget follows the new count so
// the brief never shows a ceiling for topics that are no longer there.
//
// An explicit --sources request is re-applied rather than re-derived from the
// depth tier: the reader asked for a number of sources per sub-agent, and
// adding or deleting a branch does not withdraw that request.
func renumbered(plan *Plan) *Plan {
	for i := range plan.SubTopics {
		plan.SubTopics[i].ID = strconv.Itoa(i + 1)
	}
	var np *Plan
	if pin := plan.PinnedPerTopic; pin > 0 {
		np, _ = plan.WithSourcesPerTopic(pin)
	} else {
		np = plan.WithDepth(plan.Depth)
	}
	np.SubTopics = plan.SubTopics
	return np
}

// depthMode maps a config string to a DepthMode, defaulting to standard.
func depthMode(s string) DepthMode {
	d, _ := ParseDepthMode(s)
	return d
}

// ParseDepthMode resolves a --mode value. An unrecognised name is an error
// rather than a silent fall back to standard: "--mode deeep" used to run a
// standard-depth study while the reader believed they had asked for a deep one.
func ParseDepthMode(s string) (DepthMode, error) {
	key := cmp.Or(strings.ToLower(strings.TrimSpace(s)), "standard")
	names := make([]string, len(DepthModes))
	for i, m := range DepthModes {
		if m.Key == key {
			return m, nil
		}
		names[i] = m.Key
	}
	return DepthModes[1], fmt.Errorf("unknown mode %q (want %s)", s, strings.Join(names, " | "))
}

// notify emits an OS notification when possible and always rings the bell.
func notify(msg string) {
	if path, err := exec.LookPath("notify-send"); err == nil {
		// Waited on in the background: unreaped, each finished run left a
		// zombie, and waiting inline would hold completion on the desktop.
		if cmd := exec.Command(path, "Deep Research", msg); cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
		}
	}
	_, _ = os.Stderr.Write([]byte{0x07})
}

// reportFiles lists the artifacts that were actually written. Printing the
// "Saved to" header unconditionally told the reader their report had been
// saved even when every write had failed and the list below it was empty.
// It is indented as the completion card's headings above it are; flush left,
// it stood out of their column.
func reportFiles(w io.Writer, dir string, res RunResult) {
	paths := res.Paths()
	if len(paths) == 0 {
		_, _ = fmt.Fprintf(w, "\n  no report files were written (see the warnings above)\n")
		return
	}
	_, _ = fmt.Fprintf(w, "\n  Saved to %s:\n", dir)
	for _, p := range paths {
		_, _ = fmt.Fprintf(w, "    • %s\n", p)
	}
}
