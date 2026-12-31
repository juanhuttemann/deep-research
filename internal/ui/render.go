package ui

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// spinnerFrames are cycled while a sub-agent is running.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// pipeline is the fixed phase order shown in the progress strip, so the run
// always says how far along it is rather than only what it is doing now.
var pipeline = []string{"Plan", "Research", "Analyze", "Fact-Check", "Summarize"}

// instantPipeline is an instant run's: no plan to make, one call after the
// search. The full strip showed three phases it never enters, ticked at the
// end as though they had run.
var instantPipeline = []string{"Research", "Answer"}

const (
	// paintInterval throttles live repaints. A single source produces five
	// events in a burst; repainting each one costs a full frame of terminal
	// traffic and shows nothing a coalesced frame would not.
	paintInterval = 60 * time.Millisecond
	// tickInterval animates the spinner and the elapsed clock between events.
	// Analyze, fact-check and summarize are single model calls that emit
	// nothing for a minute or more; without a tick the UI looks hung.
	tickInterval = 120 * time.Millisecond
	// activityKeep bounds the retained event tail. The tail shows each
	// topic's rows only when the reader opens its group, and the research
	// phase's view every topic's rows, so the bound is what those can still
	// show, not what fits on screen: at 1000 a long run's first topics had
	// lost their searches by the time the research was over.
	activityKeep = 5000
	// minNameCol / maxNameCol bound the sub-agent name column so the tree
	// stays aligned without crowding out the status text beside it.
	minNameCol = 14
	maxNameCol = 40
	// minNoteCol is the narrowest column worth wrapping a note into.
	minNoteCol = 24
	// maxNoteLines caps how tall one sub-topic's note may grow in the brief.
	maxNoteLines = 6
)

// Node is one sub-agent in the supervisor tree. Each node occupies exactly one
// row of the frame: its status text is replaced, never appended to, so rows
// never shift under the reader's eye while a run is in flight.
type Node struct {
	ID       string
	Name     string
	State    string // running | queued | done | error
	Progress int
	Line     string // current activity, replaced on every event
	Sources  int
}

// activity is one entry in the scrolling event tail.
type activity struct {
	at   time.Duration
	sub  string
	text string
	// url marks a page's read: its row shows a spinner while status is
	// empty, then a dot coloured by the status its verify brought.
	url    string
	status string
	// info marks what the run reports of itself (the engine's results, a
	// filter's count), drawn gray under the rows that are the research.
	info bool
	// phase is the phase the run was in, whose view lists the row.
	phase string
}

// Renderer paints the live run. On a terminal it keeps one frame pinned to the
// viewport and repaints it in place; the frame is measured in display columns
// and clamped to the terminal's rows so it can never wrap or scroll, which is
// what would otherwise leave stale copies of earlier frames on screen.
//
// On a non-terminal writer it degrades to a sequential log — one line per
// event — so pipes, captured stdout and CI logs stay readable and free of
// cursor control.
type Renderer struct {
	W io.Writer
	T Theme
	// settings are the start screen's, shown under its box.
	settings []Setting
	// startDomains are the sites the next run is confined to (/domains,
	// --domains), named in the start screen's settings row.
	startDomains []string

	// mu guards every field below. Events arrive from the driver's parallel
	// sub-agents (serialised by MultiSink) and the animation ticker paints
	// from its own goroutine, so both meet here.
	mu    sync.Mutex
	clock func() time.Time
	// cancelWarn is what a first Esc after the research warns of, shown
	// until cancelUntil (WarnCancel).
	cancelWarn  string
	cancelUntil time.Time

	tty   *os.File // non-nil when W is an interactive terminal
	plain bool     // true when output is a pipe/file: log instead of repaint
	width int
	rows  int

	mode  string // brief | tree | report
	plan  *Plan
	nodes map[string]*Node
	order []string
	phase string
	// instant is set by an instant plan's PlanReady: the strip shows its
	// two phases.
	instant bool
	detail  string
	// status is the latest transient progress line of the current phase.
	status string
	// calls are the phase's parallel calls, which have a row each in place
	// of the status line they would take in turn.
	calls    []callRow
	question string
	// throttles are the latest limit line of each resource, by resource:
	// what the run sends at once now, which holds until it changes again.
	throttles map[string]string

	tokens  int
	sources int
	// cost is the run's estimated cost so far, 0 when its price is unknown.
	cost float64
	// searchCost is the part paid searches and page reads cost.
	searchCost float64
	// costNote is the cost-cap notice once the run said it, kept under the
	// tree, above the limit lines (costLines).
	costNote string
	// revisited are the sources the run's revisits cited, which belong to
	// no topic (applySourceEvent).
	revisited int
	acts      []activity
	// showActivity draws the activity tail. It starts off: the tree and the
	// status row say where the run is, and the tail's stream of searches and
	// pages is detail most runs never need, so it waits for a.
	showActivity bool
	// opened are the topics whose groups the tail shows open.
	opened map[string]bool
	// grouped is the tail's rows grouped by topic, kept until an event
	// changes them (see tailItems).
	grouped []tailItem
	// tail is where the topics are in the tail last laid out, and shown
	// the layouts painted in the last moments: where a click lands.
	tail  tailLayout
	shown []tailLayout
	// clicks is set when a key reader will take the terminal's click
	// reports; mouse while the terminal is sending them.
	clicks, mouse bool
	// phases is what the frame keeps of each phase for its view (see
	// phaseview.go), and view the one open.
	phases map[string]*phaseLog
	view   phaseView
	// strip is where the phase strip's phases were drawn, for a click.
	strip stripLayout

	// promptLabel is non-empty while the reader is typing a line; promptText
	// is what they have typed so far. Raw mode echoes nothing, so the frame
	// has to draw it.
	promptLabel string
	promptText  string
	// promptCursor is the cursor's byte offset in promptText.
	promptCursor int
	// briefNote is a notice shown above the brief's key hints.
	briefNote string
	// priorNote names an earlier run of the question, above briefNote; it
	// stays for the whole review, where briefNote is each key's answer.
	priorNote string
	// setup and example are the start screen's: what runs will use, and
	// the question shown dimmed in the empty box.
	setup   agent.Setup
	example string
	// commandAt is the highlighted row of the start screen's command menu.
	commandAt int
	// quitNote, while a Ctrl-C on an empty box has armed the next to
	// leave, stands in for the box's keys (see armQuit).
	quitNote string
	// inline, when set, is where the frame is drawn instead of from the top
	// of the screen (see Inline).
	inline *region
	// The picker's: its rows, the ones the filter keeps, and the highlighted
	// one among those.
	pickTitle    string
	pickRows     []Choice
	pickShown    []int
	pickAt       int
	pickHints    string
	pickRight    string
	pickLead     string
	pickHelp     string
	pickBody     []string
	pickNoFilter bool

	startTime time.Time
	done      bool
	frame     int
	result    *agent.ResearchResult

	painted   int  // rows written by the previous frame
	cleared   bool // viewport has been cleared for the live frame
	alt       bool // the live frame is on the terminal's alternate screen
	hidden    bool // cursor is currently hidden
	closed    bool // Close has released the terminal; writes are ignored
	lastPaint time.Time
	stop      chan struct{}
}

// NewRenderer builds a renderer for w. It probes the terminal size when w is a
// *os.File connected to a TTY; otherwise it falls back to log mode.
func NewRenderer(w io.Writer, theme Theme) *Renderer {
	r := &Renderer{
		W:         w,
		T:         theme,
		width:     80,
		rows:      24,
		clock:     time.Now,
		nodes:     map[string]*Node{},
		opened:    map[string]bool{},
		phases:    map[string]*phaseLog{},
		startTime: time.Now(),
		plain:     true,
	}
	if f, ok := w.(*os.File); ok {
		if rows, cols := termSize(f); cols > 0 {
			r.tty, r.width, r.rows, r.plain = f, cols, rows, false
		}
	}
	return r
}

// newRunRenderer is the renderer a run or a reshape draws with: on a dumb
// terminal it logs as on a pipe, and its colours follow EscapesOff.
func newRunRenderer(w io.Writer, noColor bool) *Renderer {
	r := NewRenderer(w, Theme{Enabled: CanAnimate(w, noColor)})
	if DumbTerminal() {
		r.tty, r.plain = nil, true
	}
	return r
}

// RenderBrief shows the research plan and switches to brief mode.
func (r *Renderer) RenderBrief(plan *Plan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plan = plan
	r.question = plan.Question
	r.result = nil
	r.mode = "brief"
	r.phase = ""
	r.frame = 0
	if r.plain {
		r.logBrief(plan)
		return
	}
	r.paintLocked(true)
}

// RenderReport draws the completion card. The totals are passed in because the
// renderer is not always wired as an event sink (a terminal stdout with a
// piped stdin draws nothing live), and that run would report zero sources and
// tokens.
func (r *Renderer) RenderReport(res *agent.ResearchResult, sources, tokens int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopTickerLocked()
	r.sources, r.tokens = sources, tokens
	r.result = res
	r.mode = "report"
	r.done = true
	r.mouseLocked(false)
	if r.plain {
		r.writeBlock(r.reportLines())
		return
	}
	// The live frame owned the viewport; release it and let the completion
	// card scroll normally so the report printed after it reads as one
	// continuous transcript. A bare drsh's alternate screen is left too
	// when the frame was drawn on it without taking it itself (no clicks):
	// a report printed there would go with it.
	if !r.leaveAltLocked() && !LeaveFullscreen() {
		r.write(cursorHome + eraseToEnd)
	}
	r.writeBlock(r.reportLines())
	r.showCursorLocked()
	r.painted, r.cleared = 0, false
}

// RenderCard prints the completion card where the output stands, for a run
// that drew no live frame: RenderReport takes back the screen a frame had.
func (r *Renderer) RenderCard(res *agent.ResearchResult, sources, tokens int, started time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sources, r.tokens, r.result, r.startTime = sources, tokens, res, started
	r.writeBlock(r.reportLines())
}

// Close releases the terminal: it stops the animation ticker and makes the
// cursor visible again. It is safe to call more than once.
//
// After it returns the renderer writes nothing more. The key-reader goroutine
// is still blocked in Input.Next() when Run's deferred Closes fire, so a key
// pressed in that window would otherwise repaint a frame that has already been
// handed back and re-hide the cursor Close just restored.
func (r *Renderer) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.stopTickerLocked()
	r.mouseLocked(false)
	// A live frame still owns the viewport on the cancel and error paths, and
	// the cursor sits at the end of its last row. Whatever the caller prints
	// next would land on that row, so the frame is closed off first. One on
	// the alternate screen leaves no rows behind to close off. One on a
	// bare drsh's alternate screen stays there, cleared, for the start
	// screen the session goes back to: leaving it would show the shell's
	// screen for a moment between the two.
	switch {
	case r.alt && fullscreenHeld():
		r.write(eraseScreen + cursorHome)
		r.alt, r.cleared, r.painted = false, false, 0
	case r.leaveAltLocked():
		r.painted = 0
	}
	if r.painted > 0 {
		r.write(crlf)
		r.painted = 0
	}
	r.showCursorLocked()
	r.closed = true
}

// Emit folds an event into the live state and schedules a repaint.
func (r *Renderer) Emit(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.apply(e)
	// Every change to the tail's rows and to the topics they are filed
	// under is an event's: the grouping is made again on the next paint.
	r.grouped = nil

	if r.plain {
		r.logEvent(e)
		return
	}
	// An event changes only the live frame. Before it is up the brief is
	// drawn in place by its own calls; painted on an event (the plan's,
	// once confirmed) it was drawn again at the top of the main screen, and
	// stayed there under the report once the frame left the alternate one.
	if r.mode != "tree" {
		return
	}
	r.startTickerLocked()
	r.paintLocked(false)
}

// ToggleActivity shows the activity tail if it is hidden and hides it if not.
func (r *Renderer) ToggleActivity() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.showActivity = !r.showActivity
	// What a hidden tail showed is not there to click when it comes back.
	r.shown = nil
	// a asks for the tail, which a phase's view stands in place of.
	r.view = phaseView{}
	if r.plain || r.mode != "tree" {
		return
	}
	r.paintLocked(true)
}

// SetPrompt draws the line the reader is typing. label empty closes it.
func (r *Renderer) SetPrompt(label, text string) { r.SetPromptAt(label, text, len(text)) }

// SetPromptAt is SetPrompt with the cursor at byte offset cursor of text.
func (r *Renderer) SetPromptAt(label, text string, cursor int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.promptLabel, r.promptText, r.promptCursor = label, text, cursor
	if r.plain {
		return
	}
	r.paintLocked(true)
}

// promptRow renders the in-progress line with a block cursor, and the
// example after it while nothing is typed.
func (r *Renderer) promptRow() string {
	row := "  " + r.T.magenta(r.promptLabel+" ▸ ") + r.withCursor(r.promptText, r.promptCursor)
	if r.promptText == "" {
		row += r.T.dim(r.example)
	}
	return row
}

// cursorAt draws row with the cursor on its rune i, which is the blank
// added after the text when end is set.
func (r *Renderer) cursorAt(row string, i int, end bool) string {
	off := 0
	for k := 0; k < i; k++ {
		_, n := utf8.DecodeRuneInString(row[off:])
		off += n
	}
	if end {
		return row[:off] + r.T.cyan("█")
	}
	return r.withCursor(row, off)
}

// withCursor draws text with the cursor at byte offset cursor: the block
// after the text at its end, as it always was, and the character under it
// shown inverted inside it. Without colour there is no inverting, so the
// block stands in front of that character instead.
func (r *Renderer) withCursor(text string, cursor int) string {
	if cursor < 0 || cursor >= len(text) {
		return text + r.T.cyan("█")
	}
	_, n := utf8.DecodeRuneInString(text[cursor:])
	if !r.T.Enabled {
		return text[:cursor] + "█" + text[cursor:]
	}
	return text[:cursor] + r.T.paint(cInverse, text[cursor:cursor+n]) + text[cursor+n:]
}

// countSources takes the run's count as e has it, none on an event about usage
// alone. It can go down (Event.recount); the sink keeps it in order.
func (r *Renderer) countSources(e Event) {
	if e.Sources > 0 {
		r.sources = e.Sources
	}
}

// apply folds one event into the live state. It must be called with mu held.
func (r *Renderer) apply(e Event) {
	switch e.Type {
	case PlanReady:
		r.planReady(e.Plan)
	case Phase:
		r.phase, r.detail, r.status, r.calls = e.Phase, e.Detail, "", nil
		r.phaseLog(e.Phase)
		if r.mode == "brief" || r.mode == "" {
			r.mode = "tree"
		}
		r.pushActivity("", "▸ "+e.Detail)
	case Search, Read, Verify, Citation:
		r.applySourceEvent(e)
	case Token:
		r.tokens = e.Tokens
		r.cost = max(r.cost, e.CostUSD)
		r.searchCost = max(r.searchCost, e.SearchCostUSD)
		r.countSources(e)
	case SubAgent:
		r.applySubAgent(e)
	case Info:
		r.applyInfo(e)
	case Error:
		if e.SubID != "" {
			r.node(e.SubID, e.SubName).Line = e.Detail
		}
		r.pushActivity(e.SubID, "! "+e.Detail)
	case Thinking:
		r.think(e)
	case Call:
		r.applyCall(e)
	case Throttle:
		r.applyThrottle(e)
	case Report:
		r.done = true
	}
}

func (r *Renderer) applyInfo(e Event) {
	// Periodic progress is status, not history: pushed into the tail it
	// evicted every read/verify line within a few minutes.
	if e.Transient {
		r.status = e.Detail
		return
	}
	// A note on a search (the engine's results, the off-topic count)
	// stays out of the tree: the row says what its topic is doing, which
	// the reads after it are.
	if e.Code == UnpricedCap {
		r.costNote = e.Detail
	}
	r.pushInfo(e.SubID, e.Detail)
}

// applyThrottle keeps the resource's limit line under the tree and adds it
// to the phase's rows. A lowered limit slows the run, and unsaid it read as
// a run that had stalled.
func (r *Renderer) applyThrottle(e Event) {
	if e.Throttle == nil || e.Detail == "" {
		return
	}
	if r.throttles == nil {
		r.throttles = map[string]string{}
	}
	r.throttles[e.Throttle.Resource] = e.Detail
	r.pushInfo("", e.Detail)
}

// costLines are the notice of a cost cap the run cannot be held to on every
// call, once the run said it.
func (r *Renderer) costLines() []string {
	if r.costNote == "" {
		return nil
	}
	return r.costRows(r.costNote)
}

// throttleLines are the limit lines, model calls first and paper APIs last.
func (r *Renderer) throttleLines() []string {
	var out []string
	for _, res := range []string{"model", "search", "papers"} {
		if t := r.throttles[res]; t != "" {
			out = append(out, "  "+r.T.dim("⇣ "+t))
		}
	}
	return out
}

// planReady keeps the plan the run follows. The plan view shows it, which a
// run given a plan file or confirmed on the page had no brief to set.
func (r *Renderer) planReady(p *Plan) {
	r.instant = p != nil && p.Instant
	if p != nil {
		r.plan = p
	}
}

// applySourceEvent handles the per-source events a sub-agent emits while it
// searches, reads and verifies.
func (r *Renderer) applySourceEvent(e Event) {
	if e.SubID != "" {
		n := r.node(e.SubID, e.SubName)
		if n.State != "done" && n.State != "error" {
			n.State = "running"
		}
		if e.Line != "" {
			n.Line = e.Line
		}
		if e.Type == Citation {
			n.Sources++
		}
	} else if e.Type == Citation {
		r.revisited++
	}
	switch {
	case e.Type == Read && e.URL != "":
		r.pushRead(e)
	case e.Type == Verify && r.settleRead(e):
	default:
		if e.Type == Search {
			r.dropReads(e.SubID)
		}
		r.pushActivity(e.SubID, e.Line)
	}
	r.countSources(e)
}

// pushRead adds the row of a page being read. It names the page, not only its
// site: two pages of one site read as the same page twice.
func (r *Renderer) pushRead(e Event) {
	page := e.Domain
	if u, err := url.Parse(e.URL); err == nil && u.Host != "" {
		page = u.Host + strings.TrimRight(u.Path, "/")
	}
	// The path is decoded, so a %1b in a URL a search engine returned would
	// reach the terminal as an escape.
	page = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, page)
	r.pushActivity(e.SubID, page)
	if n := len(r.acts); n > 0 {
		r.acts[n-1].url = e.URL
	}
}

// settleRead turns the row of the page e reports on into its dot, in place:
// a row for the read and another for how it went filled the tail twice as
// fast.
func (r *Renderer) settleRead(e Event) bool {
	for i := len(r.acts) - 1; i >= 0; i-- {
		a := &r.acts[i]
		if a.url != e.URL || a.sub != e.SubID || a.status != "" {
			continue
		}
		if slices.Contains([]string{"ok", "degraded", "dropped"}, e.Status) {
			a.status = e.Status
		} else {
			a.url, a.text = "", e.Line
		}
		return true
	}
	return false
}

// dropReads removes sub's reads still spinning. Once its search has returned
// none is in flight: what is left was fetched past the branch's budget and
// will never be verified.
func (r *Renderer) dropReads(sub string) {
	r.acts = slices.DeleteFunc(r.acts, func(a activity) bool {
		return a.sub == sub && a.url != "" && a.status == ""
	})
}

// applySubAgent updates a node's lifecycle state. Progress only ever advances:
// sub-agents run in parallel and their events can land out of order, and a
// meter that walks backwards reads as a stall.
func (r *Renderer) applySubAgent(e Event) {
	n := r.node(e.SubID, e.SubName)
	if e.SubState != "" {
		n.State = e.SubState
	}
	if e.Progress > n.Progress {
		n.Progress = e.Progress
	}
	if e.SubState == "done" {
		n.Progress = 100
		r.dropReads(e.SubID)
	}
	if e.Line != "" {
		n.Line = e.Line
	}
}

// pushActivity appends to the bounded event tail shown at the foot of the
// frame.
func (r *Renderer) pushActivity(sub, text string) {
	if text == "" {
		return
	}
	r.acts = append(r.acts, activity{at: r.clock().Sub(r.startTime), sub: sub, text: text, phase: r.phase})
	if len(r.acts) > activityKeep {
		r.acts = r.acts[len(r.acts)-activityKeep:]
	}
}

// pushInfo adds a row of what the run reports of itself.
func (r *Renderer) pushInfo(sub, text string) {
	if text == "" {
		return
	}
	r.pushActivity(sub, text)
	r.acts[len(r.acts)-1].info = true
}

func (r *Renderer) node(id, name string) *Node {
	if id == "" {
		// The invented ID must not land on one a real sub-agent already uses:
		// the node map is keyed by it, so a collision merges two branches into
		// one and the tree shows fewer sub-agents than the run started.
		for n := len(r.order) + 1; ; n++ {
			if candidate := fmt.Sprintf("n%d", n); r.nodes[candidate] == nil {
				id = candidate
				break
			}
		}
	}
	if n, ok := r.nodes[id]; ok {
		if name != "" {
			n.Name = name
		}
		return n
	}
	n := &Node{ID: id, Name: name, State: "queued"}
	r.nodes[id] = n
	r.order = append(r.order, id)
	return n
}

// prepareScreenLocked writes what goes before a frame's rows: the cursor
// hidden, the alternate screen taken and the screen cleared when due.
func (r *Renderer) prepareScreenLocked(sb *strings.Builder) {
	if !r.hidden {
		sb.WriteString(cursorHide)
		r.hidden = true
	}
	if r.mode == "tree" && r.clicks && !r.alt {
		// The live frame takes the alternate screen, as full-screen
		// programs do. On the main screen Warp keeps a program's output in
		// a block that grows, and reports a click by its row in that block,
		// not on the screen: rows drawn by position and the rows clicks
		// named came apart, by more the longer the run. Taken whenever the
		// frame is drawn and not there yet, not on the screen's first
		// clear: the brief and the plan's event paint before the frame, so
		// in a run that clear had always been done already.
		// A bare drsh that holds the alternate screen already is on it.
		if !fullscreenHeld() {
			sb.WriteString(altOn)
		}
		r.alt, r.cleared, r.painted = true, false, 0
	}
	if !r.cleared {
		sb.WriteString(eraseScreen)
		r.cleared = true
	}
}

// leaveAltLocked returns from the alternate screen the live frame took,
// to the main screen as it was before, and reports whether it was on it.
func (r *Renderer) leaveAltLocked() bool {
	if !r.alt {
		return false
	}
	r.write(altOff)
	r.alt, r.cleared = false, false
	// Left for a bare drsh's session too, when it held it.
	releaseFullscreen()
	return true
}

// ---- live painting --------------------------------------------------------

// startTickerLocked launches the animation goroutine once per run.
func (r *Renderer) startTickerLocked() {
	if r.stop != nil {
		return
	}
	r.stop = make(chan struct{})
	go func(stop chan struct{}) {
		t := time.NewTicker(tickInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				r.mu.Lock()
				if r.mode == "tree" && !r.done {
					r.paintLocked(true)
				}
				r.mu.Unlock()
			}
		}
	}(r.stop)
}

func (r *Renderer) stopTickerLocked() {
	if r.stop != nil {
		close(r.stop)
		r.stop = nil
	}
}

// paintLocked repaints the frame in place. force bypasses the throttle; event
// driven paints are coalesced so a burst of five events per source costs one
// frame instead of five.
func (r *Renderer) paintLocked(force bool) {
	now := r.clock()
	if !force && now.Sub(r.lastPaint) < paintInterval {
		return
	}
	r.lastPaint = now
	r.frame++

	if r.inline != nil {
		r.paintInlineLocked()
		return
	}

	// Re-probe on every frame: a terminal resized mid-run must not keep
	// painting to the old geometry, which is a guaranteed wrap-and-scroll.
	if r.tty != nil {
		if rows, cols := termSize(r.tty); cols > 0 {
			if cols != r.width || rows != r.rows {
				r.width, r.rows, r.painted = cols, rows, 0
				r.write(eraseScreen)
			}
		}
	}

	lines := r.frameLines()
	r.mouseLocked(r.mode == "tree")
	if r.mode == "tree" {
		r.noteShownLocked(now)
	}

	var sb strings.Builder
	r.prepareScreenLocked(&sb)
	sb.WriteString(cursorHome)
	// Each row is put on its own screen row, cleared first, and kept out of
	// the last column. Rows chained by CR LF, each written to the full
	// width and then erased to its end, left the cursor in the last column
	// with a wrap pending: a terminal that wrapped there (Windows Terminal
	// over WSL can) put the next row one lower, the frame outgrew the
	// screen and scrolled, and every click landed a row off the header it
	// was aimed at; one that did not erased the row's last cell, its "…".
	for i, l := range lines {
		fmt.Fprintf(&sb, rowAt, i+1)
		sb.WriteString(eraseRow)
		sb.WriteString(clip(l, r.width-1))
	}
	// Wipe rows the previous, taller frame left behind.
	for i := len(lines); i < r.painted; i++ {
		fmt.Fprintf(&sb, rowAt, i+1)
		sb.WriteString(eraseRow)
	}
	r.painted = len(lines)
	r.write(sb.String())
}

// paintInlineLocked draws the frame into its region, at the cursor in the
// scrolling output, where paintLocked draws it from the top of the screen.
func (r *Renderer) paintInlineLocked() {
	rows := r.inline.rows
	if r.tty != nil {
		if h, cols := termSize(r.tty); cols > 0 {
			rows, r.width = h, cols
		}
	}
	if !r.hidden {
		r.write(cursorHide)
		r.hidden = true
	}
	// A blank row first, as the ask box starts, sets it off from what is
	// above; the frame is laid out in the rows left under it.
	r.rows = rows - 1
	r.inline.rows, r.inline.width = rows, r.width
	r.inline.paint(append([]string{""}, r.frameLines()...))
}

// Inline draws the start screen, the picker and the brief in place, at the cursor, in
// rows that keys reads the terminal's answers from (see region), where they
// were drawn from the top of the screen. It returns what clears them, which
// leaves the cursor where they began. It does nothing for a renderer that
// is not drawing to a terminal.
func (r *Renderer) Inline(keys *keptInput) (end func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.plain {
		return func() {}
	}
	r.inline = newRegion(r.write, r.rows, r.width, func() int { return cursorRow(keys, r.write) })
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.inline.paint(nil)
		r.inline = nil
	}
}

// frameLines builds the whole frame, already clipped to the terminal width and
// clamped to its height. The returned slice is never longer than rows-1, so
// painting it cannot scroll the viewport.
func (r *Renderer) frameLines() []string {
	var lines []string
	switch r.mode {
	case "report":
		lines = r.reportLines()
	case "brief":
		lines = r.briefLines()
	case "start":
		lines = r.startLines()
	case "pick":
		lines = r.pickLines()
	default:
		lines = r.treeLines()
	}
	limit := r.rows - 1
	if limit < 1 {
		limit = 1
	}
	for i, l := range lines {
		lines[i] = clip(l, r.width)
	}
	if len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// ---- frame sections -------------------------------------------------------

func (r *Renderer) briefLines() []string {
	if r.plan == nil {
		return nil
	}
	foot := r.briefFoot()
	room := r.rows - 1 - len(foot)
	subs := r.plan.SubTopics
	// When several topics cannot fit, the second row counts the hidden ones.
	reserve := min(len(subs), 2)
	head := r.briefHead(max(room-reserve, 0))

	// Names are listed with their number, because the rename and delete keys
	// ask for one; the column is sized to the numbered label so numbering
	// never eats into the name itself.
	labels := make([]string, len(subs))
	nameCol := minNameCol
	for i, sub := range subs {
		labels[i] = fmt.Sprintf("%d. %s", i+1, sub.Name)
		nameCol = max(nameCol, dispWidth(labels[i]))
	}
	nameCol = min(nameCol, r.nameColCap())

	// Every row is "  ├─ <name>  <note>"; continuations align under the note.
	// The prefix is measured in columns, not bytes: the connector is a
	// three-byte rune two columns wide.
	indent := dispWidth("  ├─ ") + nameCol + dispWidth("  ")
	notes := make([][]string, len(subs))
	for i, sub := range subs {
		notes[i] = r.wrapNote(sub.Notes, r.width-indent)
	}

	// A note the reader cannot finish is worse than a tall brief, so the
	// sub-topic block spends every row the fixed chrome leaves it on more of
	// the note text. Only when even one row each will not fit does it start
	// hiding sub-topics.
	perTopic, hidden := len(notes), 0
	if !r.plain {
		room -= len(head)
		if perTopic = fitNoteLines(notes, room); perTopic == 0 {
			perTopic = 1
			keep := min(max(room-1, 1), len(subs))
			subs, notes, hidden = subs[:keep], notes[:keep], len(subs)-keep
		}
	}

	out := head
	for i := range subs {
		conn, guide := "├─", "│ "
		if i == len(subs)-1 && hidden == 0 {
			conn, guide = "└─", "  "
		}
		shown := notes[i]
		if len(shown) > perTopic {
			shown = append([]string{}, shown[:perTopic]...)
			shown[perTopic-1] += "…"
		}
		out = append(out, fmt.Sprintf("  %s %s  %s",
			r.T.dim(conn), pad(labels[i], nameCol), r.T.dim(first(shown))))
		for _, l := range rest(shown) {
			out = append(out, fmt.Sprintf("  %s %s  %s",
				r.T.dim(guide), strings.Repeat(" ", nameCol), r.T.dim(l)))
		}
	}
	if hidden > 0 && room > len(subs) {
		out = append(out, "  "+r.T.dim(fmt.Sprintf("└─ … %d more", hidden)))
	}
	return append(out, foot...)
}

// nameColCap bounds the sub-topic name column. Names now share their row with
// text that wraps, so a wide terminal can afford a wide name column; the
// fraction is what stops a narrow one from spending most of the row on it.
func (r *Renderer) nameColCap() int {
	return min(max(r.width*2/5, minNameCol), maxNameCol)
}

func (r *Renderer) briefHead(room int) []string {
	head := []string{
		r.heading("RESEARCH BRIEF", ""),
		r.rule(),
	}
	parts := [][]string{r.briefText("  ", r.plan.Question)}
	if len(r.plan.Questions) > 0 && len(answered(r.plan.Clarifications)) == 0 {
		parts = append(parts, []string{"  " + r.T.dim("read as  the research's guess: no question answered")})
	}
	parts = append(parts, r.readingParts(r.plan.Clarifications)...)
	var details []string
	if row := r.revisitRow(); row != "" {
		details = append(details, row)
	}
	details = append(details, "")
	details = append(details, r.briefSettingsRows()...)
	details = append(details, r.briefPagesRows()...)
	details = append(details,
		"",
		"  "+r.T.dim("planned sub-topics")+r.scopeNote(),
	)
	reading := slices.Concat(parts...)
	if r.plain || len(head)+len(reading)+len(details) <= room {
		head = append(head, reading...)
		return append(head, details...)
	}
	return r.fitBriefHead(head, parts, details, room)
}

func (r *Renderer) fitBriefHead(head []string, parts [][]string, details []string, room int) []string {
	// Give each part a first line before spending rows on continuations.
	// On the shortest screens even the heading gives way to the reading.
	head = head[:min(len(head), max(room-len(parts), 0))]
	room -= len(head)
	hidden := len(parts) > room
	parts = parts[:min(len(parts), room)]
	details = slices.DeleteFunc(details, func(line string) bool { return line == "" })
	details = details[:min(len(details), room-len(parts))]
	room -= len(details)
	for i, part := range parts {
		n := min(len(part), room-len(parts)+i+1)
		if n < len(part) || i == len(parts)-1 && hidden {
			part[n-1] = clip(part[n-1]+"…", r.width-1)
		}
		head = append(head, part[:n]...)
		room -= n
	}
	return append(head, details...)
}

// revisitRow names the pages the plan revisits before its searches, read
// live, so the reader sees them before launching: "" for none.
func (r *Renderer) revisitRow() string {
	if len(r.plan.Revisit) == 0 {
		return ""
	}
	var sites []string
	for _, v := range r.plan.Revisit {
		page := tools.DomainOf(v.URL)
		if u, err := url.Parse(v.URL); err == nil && u.Host != "" {
			page = u.Host + strings.TrimRight(u.Path, "/")
		}
		if !slices.Contains(sites, page) {
			sites = append(sites, page)
		}
	}
	n := len(r.plan.Revisit)
	lead := fmt.Sprintf("revisits %d %s  ", n, plural(n, "page", "pages"))
	return "  " + r.T.dim(lead) + clip(strings.Join(sites, ", "), max(r.width-dispWidth(lead)-3, 8))
}

// readingRows are the brief's answers, each after the question it answers:
// the answers alone, joined, said "US · 2020s" without saying to what. The
// changes asked of the plan follow.
func (r *Renderer) readingRows(cs []Clarification) []string {
	return slices.Concat(r.readingParts(cs)...)
}

// briefText measures the styled prefix in cells and leaves the last column
// free for the painter. Continuations start where the bold text starts.
func (r *Renderer) briefText(lead, text string) []string {
	indent := dispWidth(lead)
	lines := wrapWords(text, max(r.width-1-indent, 1))
	if len(lines) == 0 {
		return []string{lead}
	}
	for i, line := range lines {
		lines[i] = lead + r.T.bold(line)
		lead = strings.Repeat(" ", indent)
	}
	return lines
}

func (r *Renderer) readingParts(cs []Clarification) [][]string {
	var out [][]string
	for i, c := range answered(cs) {
		lead := "  " + r.T.dim("read as  ")
		if i > 0 {
			lead = "           "
		}
		// Leave space for the answer even when the question itself wraps.
		width := max((r.width-1-dispWidth(lead))/2, 1)
		var rows []string
		prefix := lead
		for i, line := range wrapWords(c.Question, width) {
			if i > 0 {
				rows = append(rows, prefix)
			}
			prefix = lead + r.T.dim(line)
			lead = strings.Repeat(" ", dispWidth(lead))
		}
		rows = append(rows, r.briefText(prefix+" ", c.Answer)...)
		out = append(out, rows)
	}
	for i, c := range refinements(cs) {
		lead := "  " + r.T.dim("refined  ")
		if i > 0 {
			lead = "           "
		}
		out = append(out, r.briefText(lead, c.Answer))
	}
	return out
}

// scopeNote says what the planner judged the question to be, which is why
// the plan has as many sub-topics as it has.
func (r *Renderer) scopeNote() string {
	if r.plan.Scope == "" {
		return ""
	}
	return r.T.dim(" · " + r.plan.Scope + " question")
}

// briefFoot carries the key hints, the only thing that says how to start the
// run, so it is never what gets dropped when the brief is too tall.
func (r *Renderer) briefFoot() []string {
	if r.promptLabel != "" {
		// Wrapped, not clipped: past the screen's edge the text and the
		// cursor were typed blind. The sub-topics give up their rows to it
		// down to one, as they do to a note.
		keys := []string{"  " + r.T.hints("[enter] confirm   [esc] cancel"), ""}
		label := r.promptLabel + " ▸ "
		room := r.rows - 1 - len(r.briefHead(r.rows)) - 1 - 1 - len(keys)
		out := append([]string{r.rule()}, r.typedRows(label, r.T.magenta(label), r.promptText, r.promptCursor, room)...)
		return append(out, keys...)
	}
	keys := append(r.briefKeyRows(), "")
	out := []string{r.rule()}
	// Leave two columns for the indent and one for paintLocked.
	prior := r.wrapNote(r.priorNote, r.width-3)
	if !r.plain {
		// Keep a row for a topic and one for any error below the prior run.
		room := max(r.rows-2-len(out)-len(keys), 0)
		if r.briefNote != "" {
			room = max(room-1, 0)
		}
		if len(prior) > room && room > 0 {
			prior[room-1] = clip(prior[room-1]+"…", r.width-3)
		}
		prior = prior[:min(room, len(prior))]
	}
	for _, ln := range prior {
		out = append(out, "  "+r.T.cyan(ln))
	}
	out = append(out, r.briefNoteRows(len(out)+len(keys))...)
	return append(out, keys...)
}

// briefNoteRows is the note wrapped, not clipped: an error's end says what
// to do about it. The sub-topics give up their rows to it down to one, and
// where that is still too few it is cut, so that the key hints under it stay
// on the screen. footRows is what the rest of the footer takes.
func (r *Renderer) briefNoteRows(footRows int) []string {
	// paintLocked keeps rows out of the last column.
	width := r.width - 3
	lines := r.wrapNote(r.briefNote, width)
	if !r.plain && len(lines) > 0 {
		room := max(r.rows-1-len(r.briefHead(r.rows))-1-footRows, 1)
		if len(lines) > room {
			lines = lines[:room]
			lines[room-1] = clip(lines[room-1]+"…", width)
		}
	}
	for i, ln := range lines {
		lines[i] = "  " + r.T.yellow(ln)
	}
	return lines
}

// briefKeyRows is the brief's key hints, those that do something to the plan.
func (r *Renderer) briefKeyRows() []string {
	if r.plan.Instant {
		// Every option is at its least: the other keys would do nothing.
		hints := "[enter] launch   [d] depth (instant holds every other option at its least)"
		return r.hintRows(hints + "   [q] cancel")
	}
	hints := "[enter] launch   [p] refine (say what to change)   [e] add   [r] rename   [x] delete"
	for _, s := range Settings(RunSettings{}) {
		if s.Review && s.BriefKey != 0 {
			hints += fmt.Sprintf("   [%c] %s", s.BriefKey, s.Label)
		}
	}
	if len(r.plan.Questions) > 0 {
		// A new reading is a new plan: what was edited here is replaced.
		hints += "   [c] answers (plans again)"
	}
	return r.hintRows(hints + "   [q] cancel")
}

// briefSettingsRows is the plan's review settings, from the same list the
// serve page's review draws, then the budget they come to.
func (r *Renderer) briefSettingsRows() []string {
	var groups []string
	for _, s := range ReviewSettings(r.plan) {
		o, _ := s.Option(s.Value)
		label := o.Label
		// The instant tier's note is the one a reader must see: its answer is
		// not fact-checked.
		if len(o.Implies) > 0 && o.Note != "" {
			label += " (" + o.Note + ")"
		}
		groups = append(groups, fmt.Sprintf("  %s  %s ", r.T.dim(s.Label), label))
	}
	groups = append(groups, fmt.Sprintf("  %s  %d   %s  %d",
		r.T.dim("max sources"), r.plan.MaxSources,
		r.T.dim("per sub-agent"), r.plan.PerTopic()))
	var rows []string
	row := ""
	for _, group := range groups {
		if row != "" && dispWidth(row+group) > r.width-1 {
			rows = append(rows, row)
			row = ""
		}
		row += group
	}
	return append(rows, row)
}

// briefPagesRows is the plan's page target on a row of its own under the
// settings row, nil for none. At the settings row's end it was clipped at
// common terminal widths, after the budgets.
func (r *Renderer) briefPagesRows() []string {
	if note := PagesTargetNote(r.plan); note != "" {
		return []string{"  " + r.T.dim("pdf") + "  " + note}
	}
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// hintRows lays key hints out on as many rows as the width needs. Clipped
// to one row, a narrow terminal lost the last hint, which is the one that
// says how to cancel.
func (r *Renderer) hintRows(s string) []string {
	var rows []string
	row := ""
	for _, h := range strings.Split(s, "   ") {
		if row != "" && r.width > 0 && dispWidth("  "+row+"   "+h) > r.width-1 {
			rows = append(rows, "  "+r.T.hints(row))
			row = ""
		}
		if row != "" {
			row += "   "
		}
		row += h
	}
	return append(rows, "  "+r.T.hints(row))
}

// SetPriorNote shows note, the earlier run of the question
// (PriorRunNote), above the brief's key hints for the whole review.
func (r *Renderer) SetPriorNote(note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.priorNote = note
}

// SetBriefNote shows note above the brief's key hints; empty clears it.
func (r *Renderer) SetBriefNote(note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.briefNote = note
}

// wrapNote lays a sub-topic note out in the column beside its name. Below
// minNoteCol there is no room to wrap usefully, so the note stays on one line
// and the frame's own clip trims it.
func (r *Renderer) wrapNote(note string, width int) []string {
	switch {
	case strings.TrimSpace(note) == "":
		return nil
	case width < minNoteCol:
		return []string{note}
	default:
		return wrapWords(note, width)
	}
}

// fitNoteLines is the most note lines each sub-topic can show while the whole
// block still fits in room rows. It returns 0 when not even one row per
// sub-topic fits, which is the caller's signal to start hiding sub-topics.
func fitNoteLines(notes [][]string, room int) int {
	if len(notes) > room {
		return 0
	}
	best := 1
	for k := 2; k <= maxNoteLines; k++ {
		total := 0
		for _, n := range notes {
			total += max(min(k, len(n)), 1)
		}
		if total > room {
			break
		}
		best = k
	}
	return best
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func rest(s []string) []string {
	if len(s) < 2 {
		return nil
	}
	return s[1:]
}

func (r *Renderer) treeLines() []string {
	head := []string{
		r.heading("DEEP RESEARCH", formatDuration(r.clock().Sub(r.startTime))),
		"  " + r.T.dim(clip(OneLine(r.question), r.width-2)),
	}
	// What the run is researching the question as, all the way through,
	// not only in the brief the run left.
	if r.plan != nil && len(r.plan.Clarifications) > 0 {
		head = append(head, "  "+r.T.dim("read as  ")+clip(clarifiedLine(r.plan.Clarifications), r.width-11))
	}
	r.strip.row = len(head) + 1
	head = append(head, r.rule(), r.phaseStrip(), r.rule())
	// A blank row under the keys, as the start screen ends: counted in the
	// footer so the tail gives it up rather than the frame overflowing.
	foot := append(r.footerLines(), "")
	if r.view.phase != "" {
		r.tail = tailLayout{}
		out := append(head, r.viewLines(r.rows-1-len(head)-len(foot)-1)...)
		return append(append(out, r.rule()), foot...)
	}
	agents := r.agentLines(r.rows - 1 - len(head) - len(foot) - 1)

	// The activity tail is the elastic section: it takes whatever rows the
	// fixed sections leave, so the frame height is constant and the header,
	// tree and footer never move.
	budget := r.rows - 1 - len(head) - len(agents) - len(foot) - 1
	var tail []string
	r.tail = tailLayout{top: len(head) + len(agents) + 1}
	if r.showActivity && budget >= 2 {
		tail = append(tail, r.rule())
		tail = append(tail, r.activityLines(budget-1)...)
	}

	out := append([]string{}, head...)
	out = append(out, agents...)
	out = append(out, tail...)
	out = append(out, r.rule())
	return append(out, foot...)
}

// treeCap is the most rows the tree takes of room: half the viewport, so a
// wide plan cannot squeeze the header and footer off the screen. The calls of
// a phase come first, its research being over: a row each where that leaves
// the tree any, or the one that sums them up.
func (r *Renderer) treeCap(room int) int {
	most := max(r.rows/2, 3)
	if len(r.calls) == 0 {
		if r.costNote != "" {
			// The rows kept for the notice are not the tree's to take: room
			// is without them, and holds the status and a divider too.
			most = max(min(most, room-2), 1)
		}
		return most
	}
	left := room - 1 - len(r.calls)
	if left < 1 {
		left = room - 2 // the summary's
	}
	if slices.ContainsFunc(r.order, isFollowUp) {
		left-- // their divider, which a tree of one row has not
	}
	if slices.ContainsFunc(r.order, isConflict) {
		left--
	}
	return max(min(most, left), 1)
}

// agentLines are the run's rows, then the cost-cap notice, then the limit
// lines, in room rows. The notice's rows are set aside before the run's are
// laid out: given what was left, it lost its last row, which names the backup
// the cap does not count. Only a frame too short for one row each of the
// tree, the status and the calls cuts it.
func (r *Renderer) agentLines(room int) []string {
	cost := r.costLines()
	cost = cost[:max(min(len(cost), room-3), 0)]
	return r.withThrottles(append(r.runLines(room-len(cost)), cost...), room)
}

// runLines renders one fixed row per sub-agent, plus an overflow marker when
// the plan is wider than the space available, and what the run is doing. room
// is the rows they have between them.
func (r *Renderer) runLines(room int) []string {
	if len(r.order) == 0 {
		return []string{r.T.dim("  waiting for the planner…")}
	}
	nameCol := minNameCol
	for _, id := range r.order {
		if w := dispWidth(r.nodes[id].Name); w > nameCol {
			nameCol = w
		}
	}
	nameCol = min(nameCol, r.nameColCap())

	shown, hidden := r.order, 0
	if cap := r.treeCap(room); len(shown) > cap {
		shown, hidden = shown[:cap-1], len(shown)-(cap-1)
	}

	out := make([]string, 0, len(shown)+2)
	divided, contested := false, false
	for _, id := range shown {
		n := r.nodes[id]
		// The follow-up round reuses the tree. Unmarked, its rows read as more
		// of the plan and its sources pushed the total past the tier's budget
		// with nothing on screen to say why.
		if isFollowUp(id) && !divided {
			divided = true
			out = append(out, r.T.dim("  follow-up searches for the analysis's open questions"))
		}
		if isConflict(id) && !contested {
			contested = true
			out = append(out, r.T.dim("  searches to settle contradictions"))
		}
		out = append(out, fmt.Sprintf("  %s %s %s %s",
			r.stateMark(n),
			r.hue(id, pad(n.Name, nameCol)),
			r.progressBar(n),
			r.T.dim(n.Line)))
	}
	if hidden > 0 {
		out = append(out, r.T.dim(fmt.Sprintf("  … %d more sub-agents", hidden)))
	}
	// Once research is done every row reads ✓ and the tree stops moving, while
	// analyze / fact-check / summarize are single model calls that can run for
	// a minute. This row is what says the run is still working, and on what.
	if r.statusShown() {
		text := r.detail
		// The status's first line only. A run recorded by drsh 0.39 or
		// earlier carries the latest reasoning after it, which was wrapped
		// in rows under this one and, replaced as it streamed, too hard to
		// read and follow; the serve page shows it whole, from the thinking
		// events.
		if r.status != "" && len(r.calls) == 0 {
			text, _, _ = strings.Cut(r.status, "\n")
		}
		out = append(out, fmt.Sprintf("  %s %s",
			r.T.cyan(spinnerFrames[r.frame%len(spinnerFrames)]), text))
		out = append(out, r.callLines(room-len(out))...)
	}
	return out
}

// withThrottles is out with the limit lines under it, as many as room has.
func (r *Renderer) withThrottles(out []string, room int) []string {
	t := r.throttleLines()
	return append(out, t[:max(min(len(t), room-len(out)), 0)]...)
}

// followUpTotal counts the sources the follow-up round cited. Each citation
// bumps both a row and the run total, so the rest of the total is the plan's.
// sourceSplit says where a run's total sources came from, once any came
// from somewhere other than the plan's searches: " (2 revisited + 5
// planned + 1 follow-up)". The revisits are not the plan's searches, and
// counted in them they made the planned figure too high.
func sourceSplit(total, revisited, followUp, conflict int) string {
	if revisited == 0 && followUp == 0 && conflict == 0 {
		return ""
	}
	var parts []string
	if revisited > 0 {
		parts = append(parts, fmt.Sprintf("%d revisited", revisited))
	}
	parts = append(parts, fmt.Sprintf("%d planned", max(total-revisited-followUp-conflict, 0)))
	if followUp > 0 {
		parts = append(parts, fmt.Sprintf("%d follow-up", followUp))
	}
	if conflict > 0 {
		parts = append(parts, fmt.Sprintf("%d conflict", conflict))
	}
	return " (" + strings.Join(parts, " + ") + ")"
}

func (r *Renderer) followUpTotal() int { return r.roundTotal(isFollowUp) }

// roundTotal counts the sources cited by the sub-agents of one round.
func (r *Renderer) roundTotal(in func(id string) bool) (n int) {
	for id, node := range r.nodes {
		if in(id) {
			n += node.Sources
		}
	}
	return n
}

// statusShown reports whether the frame has a status row: only the phases
// after research, whose single model calls leave the tree still.
func (r *Renderer) statusShown() bool {
	return r.detail != "" && !strings.EqualFold(r.phase, "Research") && !r.done
}

func (r *Renderer) stateMark(n *Node) string {
	switch n.State {
	case "done":
		return r.T.green("✓")
	case "error":
		return r.T.red("✗")
	case "running":
		return r.T.cyan(spinnerFrames[r.frame%len(spinnerFrames)])
	default:
		return r.T.dim("·")
	}
}

// progressBar renders a fixed-width meter so rows stay aligned as work lands.
func (r *Renderer) progressBar(n *Node) string {
	const cells = 10
	p := min(max(n.Progress, 0), 100)
	full := p * cells / 100
	bar := strings.Repeat("█", full) + strings.Repeat("░", cells-full)
	switch n.State {
	case "done":
		bar = r.T.green(bar)
	case "running":
		bar = r.T.cyan(bar)
	default:
		bar = r.T.dim(bar)
	}
	label := fmt.Sprintf("%3d%%", p)
	if n.Sources > 0 {
		// Padded to the plural so a row with one source lines up with the rest.
		noun := "sources"
		if n.Sources == 1 {
			noun = "source"
		}
		label = fmt.Sprintf("%3d%% %2d %-7s", p, n.Sources, noun)
	}
	return bar + " " + r.T.dim(label)
}

// phaseStrip shows the whole pipeline with the current stage marked, so the
// run reads as progress through a known sequence rather than a status string
// that changes without context.
func (r *Renderer) phaseStrip() string {
	pipeline := pipeline
	if r.instant {
		pipeline = instantPipeline
	}
	cur := -1
	for i, p := range pipeline {
		if strings.EqualFold(p, r.phase) {
			cur = i
		}
	}
	parts := make([]string, 0, len(pipeline))
	r.strip.spots = r.strip.spots[:0]
	x := 3 // the strip's first column, from 1, after its two-space indent
	for i, p := range pipeline {
		var part string
		switch {
		case r.done, i < cur:
			part = r.T.green("✓ " + p)
		case i == cur:
			part = r.T.bold(r.T.cyan("▸ " + p))
		default:
			part = r.T.dim("· " + p)
		}
		w := dispWidth("✓ " + p)
		// A phase reached can be opened: it is underlined while its view
		// is up, which is what says the rows under the strip are its.
		if i <= cur || r.done {
			r.strip.spots = append(r.strip.spots, stripSpot{phase: p, from: x, to: x + w - 1})
			if strings.EqualFold(r.view.phase, p) {
				part = r.T.paint(cUnderline, part)
			}
		}
		parts = append(parts, part)
		x += w + dispWidth("  ─  ")
	}
	return "  " + strings.Join(parts, r.T.dim("  ─  "))
}

// agentHues tell the sub-agents apart, the same in the tree and the tail.
// None is the green, yellow or red that a source's dot and a bar's state
// are told by.
var agentHues = []string{"\x1b[96m", "\x1b[95m", "\x1b[94m", "\x1b[36m", "\x1b[35m", "\x1b[34m"}

// hue paints s in the colour of sub-agent id, by its place in the tree.
func (r *Renderer) hue(id, s string) string {
	i := slices.Index(r.order, id)
	if i < 0 {
		return s
	}
	return r.T.paint(agentHues[i%len(agentHues)], s)
}

// activityText is a row's text, a read's behind its spinner or dot. The
// rest are told apart by weight: a phase starting is bold, a search's query
// is the row, and what the run reports of itself (the engine, the model, a
// filter's count) is gray, under the rows that are the research.
func (r *Renderer) activityText(a activity) string {
	if a.url == "" {
		return r.styleRow(a)
	}
	mark, text := r.T.cyan(spinnerFrames[r.frame%len(spinnerFrames)]), a.text
	switch a.status {
	case "ok":
		mark, text = r.dot(r.T.green, "✓"), r.T.link(linkTarget(a.url), text)
	case "degraded":
		mark, text = r.dot(r.T.yellow, "!"), r.T.link(linkTarget(a.url), text)
	case "dropped":
		mark = r.dot(r.T.red, "✗")
	}
	return mark + " " + text
}

func (r *Renderer) styleRow(a activity) string {
	switch t := a.text; {
	case strings.HasPrefix(t, "▸ "):
		return r.T.cyan("▸") + " " + r.T.bold(t[len("▸ "):])
	case strings.HasPrefix(t, "! "):
		return r.T.red("!") + " " + t[len("! "):]
	case strings.HasPrefix(t, "Searching: "):
		return r.T.gray("search") + "  " + t[len("Searching: "):]
	case a.info, a.sub == "", strings.HasPrefix(t, "= "):
		return r.T.gray(t)
	default:
		return t
	}
}

// linkTarget is raw as a link safe to put in the frame: http(s) only, since
// clicking opens it, and printable ASCII, since the URL came from a search
// engine and a control in it would end the escape and write to the terminal.
// It is "" for anything else.
func linkTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	s := u.String()
	if strings.IndexFunc(s, func(c rune) bool { return c <= ' ' || c > '~' }) >= 0 {
		return ""
	}
	return s
}

// dot is a settled read's mark: a coloured dot, or without colour, where
// every dot reads alike, the outcome's glyph.
func (r *Renderer) dot(paint func(string) string, glyph string) string {
	if !r.T.Enabled {
		return glyph
	}
	return paint("●")
}

func (r *Renderer) footerLines() []string {
	total := r.T.bold(fmt.Sprintf("%d sources", r.sources)) + r.T.dim(sourceSplit(r.sources, r.revisited, r.followUpTotal(), r.roundTotal(isConflict)))
	counters := fmt.Sprintf("  %s   %s",
		total,
		r.T.dim(fmt.Sprintf("%s tokens", formatCount(r.tokens))+costSuffix(r.cost, r.searchCost)))
	out := []string{counters}
	switch {
	case r.promptLabel != "":
		out = append(out, r.promptRow(), "  "+r.T.hints("[enter] send   [esc] cancel"))
	case r.view.phase != "":
		out = append(out, r.hintRows(r.viewHints())...)
	case r.cancelWarned():
		// Wrapped as the hints are: one row clipped at 80 columns cut the
		// warning before what cancelling would lose.
		for _, l := range wrapWords(r.cancelWarn, max(r.width-3, 1)) {
			out = append(out, "  "+r.T.yellow(l))
		}
	case !r.done:
		activity := "[a] show activity"
		if r.showActivity {
			activity = "[a] hide activity   [1-9] or click a topic to open it"
		}
		hints := activity + "   [click] a phase to see what it did   [esc] cancel"
		if !r.clicks {
			hints = activity + "   [esc] cancel"
		}
		out = append(out, r.hintRows(hints)...)
	}
	return out
}

// WarnCancel shows msg in place of the run's hints until until, or takes
// it away when msg is empty: the first Esc after the research asks for a
// second one, and says there what cancelling would lose.
func (r *Renderer) WarnCancel(msg string, until time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelWarn, r.cancelUntil = msg, until
	if r.plain || r.mode != "tree" {
		return
	}
	r.paintLocked(true)
}

// cancelWarned reports whether a cancel warning is showing; the ticker's
// repaint takes it away once its time is up.
func (r *Renderer) cancelWarned() bool {
	return r.cancelWarn != "" && !r.done && r.clock().Before(r.cancelUntil)
}

func (r *Renderer) reportLines() []string {
	if r.result == nil {
		return nil
	}
	// "sources verified" counted degraded, dropped and unverified sources
	// too. The total is the total; how each one was obtained is spelled out
	// beside it, which is the distinction the rest of the UI already draws.
	counters := fmt.Sprintf("  %s  %d%s      %s  %s",
		r.T.dim("sources"), r.sources, r.T.dim(sourceQuality(r.result)),
		r.T.dim("tokens"), formatCount(r.tokens)+r.T.dim(costSuffix(r.result.CostUSD, r.result.SearchCostUSD)))
	out := []string{r.heading("RESEARCH COMPLETE", formatDuration(r.clock().Sub(r.startTime)))}
	// The question the report answers, and the reading it was answered in:
	// the card replaces the live frame that showed them, and the report
	// under it opens with its own title, not the question.
	head, sub := ReportTitle(r.result.Title, r.result.Question)
	for _, l := range wrapWords(head, r.width-4) {
		out = append(out, "  "+r.T.bold(l))
	}
	for _, l := range wrapWords(sub, r.width-4) {
		out = append(out, "  "+r.T.dim(l))
	}
	if cs := r.result.Clarifications; len(cs) > 0 {
		out = append(out, "  "+r.T.dim("read as  ")+clip(clarifiedLine(cs), r.width-11))
	}
	out = append(out,
		r.rule(),
		counters)
	// The confidence the report's files open with; the card the run ends
	// on said every count but it.
	if c := r.result.Summary; c != nil && c.Confidence != "" {
		out = append(out, "  "+r.T.dim("confidence")+"  "+c.Confidence)
	}
	// Counts that wrap stay in their own column, under the first row's.
	for i, l := range wrapCounts(FactCheckCounts(r.result.Analysis), r.width-16) {
		label := "fact-check"
		if i > 0 {
			label = strings.Repeat(" ", len(label))
		}
		out = append(out, "  "+r.T.dim(label)+"  "+l)
	}
	if s := r.result.Summary; s != nil {
		if note := PDFPagesNote(r.result.PDFPages, s.PagesAsked, s.CutOff, r.result.Images); note != "" {
			out = append(out, "  "+r.T.dim("pdf")+"  "+clip(note, r.width-9))
		}
	}
	if status := imageStatus(r.result.Images); status != "" {
		out = append(out, "  "+clip(status, r.width-4))
	}
	out = append(out,
		"",
		r.T.bold("  Source Breakdown"),
	)
	for _, b := range sourceBreakdown(r.result) {
		out = append(out, fmt.Sprintf("    %s %s: %d",
			r.T.dim("·"), b.label, b.count))
	}
	return append(out, r.rule())
}

// ---- shared chrome --------------------------------------------------------

// heading renders a title row with an optional right-aligned status.
func (r *Renderer) heading(title, right string) string {
	left := "  " + r.T.bold(r.T.cyan(title))
	if right == "" {
		return left
	}
	gap := r.width - dispWidth(left) - dispWidth(right) - 2
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + r.T.dim(right)
}

// rule spans the row but its last column, which a frame row never writes
// (see paintLocked).
func (r *Renderer) rule() string {
	w := r.width - 3
	if w < 4 {
		w = 4
	}
	return "  " + r.T.dim(strings.Repeat("─", w))
}

// ---- log mode (non-terminal writers) --------------------------------------

// logBrief prints the plan once as plain text.
func (r *Renderer) logBrief(plan *Plan) {
	r.writeBlock(r.briefLines())
	_ = plan
}

// logEvent appends a single line per event. A pipe gets a readable transcript
// instead of one full frame repeated for every event.
func (r *Renderer) logEvent(e Event) {
	var line string
	switch e.Type {
	case Phase:
		line = "▸ " + e.Phase + ": " + e.Detail
	case SubAgent:
		if e.SubState == "" {
			return
		}
		line = fmt.Sprintf("  [%s] %s — %s", e.SubID, e.SubName, e.SubState)
	case Search, Read, Verify, Citation:
		if e.Line == "" {
			return
		}
		line = fmt.Sprintf("  [%s] %s", e.SubID, e.Line)
	case Info:
		// A plain log has no row to replace, so a status keeps its first
		// line: the reasoning after it would repeat every five seconds.
		line, _, _ = strings.Cut(e.Detail, "\n")
		line = "  " + line
	case Error:
		line = "! " + e.Detail
	case Throttle:
		line = "  " + e.Detail
	default:
		return
	}
	r.write(line + "\n")
}

// writeBlock emits lines as a plain block, using CRLF on a terminal so the
// rows start at column 0 even while the tty is in raw mode.
func (r *Renderer) writeBlock(lines []string) {
	eol := "\n"
	if !r.plain {
		eol = crlf
	}
	var sb strings.Builder
	for _, l := range lines {
		if !r.plain {
			l = clip(l, r.width)
		}
		sb.WriteString(l)
		sb.WriteString(eol)
	}
	r.write(sb.String())
}

func (r *Renderer) showCursorLocked() {
	if r.hidden {
		r.write(cursorShow)
		r.hidden = false
	}
}

// write is the renderer's single exit to the terminal, so the post-Close guard
// lives here and covers every path into it.
func (r *Renderer) write(s string) {
	if r.closed {
		return
	}
	_, _ = io.WriteString(r.W, s)
}

// formatCount abbreviates large counts (6120 -> "6.1k").
func formatCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

type breakdown struct {
	label string
	count int
}

// sourceQuality summarises how the run's sources were obtained, e.g.
// " (2 fetched, 1 snippet only, 1 unverified)". It is what keeps the source
// total from reading as a verification claim it cannot support.
func sourceQuality(res *agent.ResearchResult) string {
	if res == nil {
		return ""
	}
	counts := map[string]int{}
	for _, f := range res.Findings {
		counts[citationStatus(f)]++
	}
	var parts []string
	for _, s := range []struct{ status, label string }{
		{"ok", "fetched"},
		{"degraded", "snippet only"},
		{"unverified", "unverified"},
		{"dropped", "dropped"},
	} {
		if n := counts[s.status]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s.label))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// sourceCategories lists domain suffixes in priority order. Host and path
// conventions are explicit rules, never substrings of the entire URL.
var sourceCategories = []struct {
	label string
	hosts []string
	match func(host, path string) bool
}{
	{"Academic / Pre-prints", []string{"arxiv.org", "nature.com", "science.org",
		"semanticscholar.org", "springer.com", "sciencedirect.com", "ieee.org",
		"acm.org", "ncbi.nlm.nih.gov", "biorxiv.org", "ssrn.com"}, nil},
	// Filings come before the broad .gov bucket: an SEC filing is a financial
	// source that happens to be hosted by a government.
	{"Financial / Filings", []string{"sec.gov", "reuters.com",
		"bloomberg.com", "ft.com", "wsj.com", "marketwatch.com"}, nil},
	{"Government", []string{"gov", "gov.uk", "europa.eu", "who.int", "un.org"}, nil},
	{"Reference", []string{"wikipedia.org", "britannica.com", "wiktionary.org",
		"wikidata.org"}, func(host, path string) bool {
		return domainMatches(host, "plato.stanford.edu") && pathMatches(path, "/entries")
	}},
	{"Education", []string{"edu", "edu.au", "ac.uk"}, nil},
	{"Forums / Q&A", []string{"stackoverflow.com", "stackexchange.com", "reddit.com",
		"news.ycombinator.com", "quora.com"}, func(host, _ string) bool {
		return strings.HasPrefix(host, "discourse.")
	}},
	{"Documentation", []string{"readthedocs.io", "readthedocs.org", "godoc.org",
		"pkg.go.dev", "man7.org", "rfc-editor.org"}, func(host, path string) bool {
		return strings.HasPrefix(host, "docs.") || strings.HasPrefix(host, "developer.") ||
			pathMatches(path, "/docs") || pathMatches(path, "/doc")
	}},
	{"News / Media", []string{"techcrunch.com", "theverge.com", "wired.com", "bbc.com", "bbc.co.uk",
		"nytimes.com", "theguardian.com", "cnbc.com", "arstechnica.com"}, func(host, _ string) bool {
		return strings.HasPrefix(host, "news.")
	}},
}

// sourceBreakdown buckets findings by source category for the summary view.
// Only non-empty buckets are returned: a card meant to be read at a glance
// gains nothing from a list of zeroes.
func sourceBreakdown(res *agent.ResearchResult) []breakdown {
	counts := map[string]int{}
	other := 0
	for _, f := range res.Findings {
		if label := categorize(f.URL); label != "" {
			counts[label]++
		} else {
			other++
		}
	}
	var out []breakdown
	for _, c := range sourceCategories {
		if n := counts[c.label]; n > 0 {
			out = append(out, breakdown{c.label, n})
		}
	}
	if other > 0 {
		out = append(out, breakdown{"Other", other})
	}
	return out
}

// categorize returns the bucket a URL belongs to, or "" when nothing matches.
func categorize(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	if u.Hostname() == "" && u.Scheme == "" {
		// Unverified findings are model-written and routinely carry a bare
		// "example.com/page". DomainOf already resolves those for the citation
		// list, so filing every one of them under "Other" was a disagreement
		// between two views of the same source.
		if u, err = url.Parse("https://" + strings.TrimPrefix(rawURL, "//")); err != nil {
			return ""
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return ""
	}
	for _, c := range sourceCategories {
		for _, domain := range c.hosts {
			if domainMatches(host, domain) {
				return c.label
			}
		}
		if c.match != nil && c.match(host, u.Path) {
			return c.label
		}
	}
	return ""
}

func domainMatches(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func pathMatches(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}
