package ui

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// examples are the start screen's example questions, the ones the browser
// page falls back on (web/static/js/setup.js) when Stack Exchange does not answer.
var examples = []string{
	"how close are we to a room-temperature superconductor?",
	"is there life in the oceans of Europa or Enceladus?",
	"how did the Antikythera mechanism work?",
	"could a light sail reach Proxima Centauri within a lifetime?",
	"what killed the dinosaurs: the asteroid or the Deccan Traps?",
	"how do octopuses think with most of their neurons in their arms?",
	"when could a quantum computer break RSA-2048?",
	"what is inside a neutron star?",
	"how did Polynesian navigators find islands without instruments?",
	"can de-extinction bring back the woolly mammoth?",
}

// AskQuestion is the start screen of a bare drsh, the terminal's side of
// the browser page's: the model and search runs will use, and a box for the
// question with an example in it that Tab takes. It is drawn and read as the brief
// is, so the two look and answer keys alike, and drawn in place, under what
// the terminal shows (see region): the top of the alternate screen when the
// session holds it (EnterFullscreen). note, when set, says why the last step
// ended, on the screen where it is read. It returns "" when the reader quit
// (Esc, Ctrl-C). history is the questions asked before, newest first, which
// Up brings back into the empty box. domains are the sites the next run is
// confined to, none for the whole web.
func AskQuestion(stdin io.Reader, stdout io.Writer, noColor bool, s agent.Setup, settings []Setting, domains []string, note string, history []string) string {
	sig := catchSignals(true)
	in := NewInput(stdin, nil)
	r := NewRenderer(stdout, Theme{Enabled: !noColor})
	r.startDomains = domains
	defer guardTerminal(sig, in, r)()
	keys := &keptInput{Input: in}
	defer r.Inline(keys)()
	return askQuestion(keys, r, s, settings, examples[rand.IntN(len(examples))], note, history)
}

func askQuestion(in Input, r *Renderer, s agent.Setup, settings []Setting, example, note string, history []string) string {
	r.RenderStart(s, settings, example, note)
	e := &commandEditor{example: example, paint: r.SetCommand, quit: r.armQuit("press Ctrl-C again to quit"), history: history}
	q, _ := e.read(in, true)
	return q
}

// SetCommand is SetPrompt for the start screen, with the command menu's
// highlighted row.
func (r *Renderer) SetCommand(text string, at, cursor int) {
	r.mu.Lock()
	r.commandAt = at
	r.mu.Unlock()
	r.SetPromptAt("research", text, cursor)
}

// RenderStart shows the start screen.
func (r *Renderer) RenderStart(s agent.Setup, settings []Setting, example, note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode, r.setup, r.example, r.briefNote, r.commandAt = "start", s, example, note, 0
	r.settings = settings
	r.promptLabel, r.promptText = "research", ""
	if !r.plain {
		r.paintLocked(true)
	}
}

// startLines is the start screen, headed as the live frame and the page's
// top bar are: the title, and the page's model and search chips.
func (r *Renderer) startLines() []string {
	out := append(r.startHeading(), r.rule())
	out = append(out, r.costNoteRows()...)
	out = append(out, r.questionRows()...)
	out = append(out, r.rule())
	if len(completions(r.promptText)) == 0 {
		out = append(out, r.startSettingsRows()...)
	}
	out = append(out, r.commandBlock(r.promptText, completions(r.promptText), r.commandAt, 0,
		"[enter] research   [ctrl+j] new line   [/] settings", "quit")...)
	if r.briefNote != "" {
		// Each line of the note wrapped on its own: a model switch says
		// what it uses and where its key went, which run together as one.
		for para := range strings.SplitSeq(r.briefNote, "\n") {
			for _, l := range r.noteLines(para, r.width-4) {
				out = append(out, "  "+l)
			}
		}
		out = append(out, "")
	}
	return out
}

// startHeading is the title with the model and search chips. A row wider than
// the screen is clipped at its end, where a chain's last engines are named,
// and one of them may be hosted, which gets the queries and spends credit: a
// chain that does not fit goes under the title, in as many rows as it takes.
func (r *Renderer) startHeading() []string {
	model, search := "model "+r.setup.Model, "search "+searchChip(r.setup)
	row := r.heading("DEEP RESEARCH", model+" · "+search)
	// A frame paints all but the screen's last column.
	if !strings.Contains(r.setup.Search, thenEngine) || dispWidth(row) <= r.width-1 {
		return []string{row}
	}
	out := []string{r.heading("DEEP RESEARCH", model)}
	for _, l := range wrapWords(search, r.width-4) {
		out = append(out, "  "+r.T.dim(l))
	}
	return out
}

// questionRows is the start screen's box: the example after the cursor
// while it is empty, as one row, and once typed the question in as many
// rows as its lines and their wrapping take.
func (r *Renderer) questionRows() []string {
	if r.promptText == "" {
		return []string{r.promptRow()}
	}
	return r.labelledRows(r.promptLabel+" ▸ ", r.promptText, r.promptCursor)
}

// startSettingsRows are the next run's sites, spending caps and start
// settings set away from their defaults: one row, and another where the caps
// do not fit beside the sites. Listing all settings at auto, on and standard
// filled the screen's width with nothing chosen; the rest are counted, and
// "/" lists them. The depth is no exception: the brief shows it and d changes
// it there, and shown here from the start it read as fixed until the plan was
// ready.
func (r *Renderer) startSettingsRows() []string {
	row, more := "", 0
	var rows []string
	// The serve page names a site list beside its settings button too; the
	// hosts are said here, as there is no panel to open and read them in.
	// They come first: a row wider than the screen is clipped at its end,
	// and a run confined to some sites must not look like one on the whole
	// web because a few settings were changed too.
	if sites := sitesLabel(r.startDomains, r.width-len("  sites ")-2); sites != "" {
		row += fmt.Sprintf("  %s %s ", r.T.dim("sites"), sites)
	}
	// Nor must a capped run look uncapped: a cap is never the part clipped.
	// A frame paints all but the screen's last column.
	for _, c := range capLabels(r.T, r.setup) {
		if row != "" && dispWidth(row)+dispWidth(c) > r.width-1 {
			rows, row = append(rows, row), ""
		}
		row += c
	}
	for _, s := range r.settings {
		if !s.Start {
			continue
		}
		if s.Value == s.Default {
			more++
			continue
		}
		o, _ := s.Option(s.Value)
		row += fmt.Sprintf("  %s %s ", r.T.dim(s.Label), o.Label)
	}
	if row == "" {
		return rows
	}
	if more > 0 {
		row += "  " + r.T.dim(fmt.Sprintf("+%d more", more))
	}
	return append(rows, row)
}

// StartNoteFits reports whether note fits under the start screen as it
// would be drawn on w's terminal, with its settings row and sites. The frame
// drops the rows past the screen's foot, so a note that does not fit loses
// its end in silence: a caller with a long list shows it another way.
func StartNoteFits(w io.Writer, s agent.Setup, settings []Setting, domains []string, note string) bool {
	r := NewRenderer(w, Theme{})
	r.mode, r.setup, r.settings, r.startDomains, r.briefNote = "start", s, settings, domains, note
	r.promptLabel = "research"
	return len(r.startLines()) <= max(r.rows-1, 1)
}

// sitesLabel is a site list in a few words, in room columns: up to two
// hosts named, more counted after the first, so a long list keeps the
// settings row one line. Two hosts too long for the room are said as one
// and a count, and a first host longer than the room is clipped before its
// count, so the row never ends without saying how many sites there are.
func sitesLabel(domains []string, room int) string {
	if len(domains) == 0 {
		return ""
	}
	if both := strings.Join(domains, ", "); len(domains) <= 2 && dispWidth(both) <= room {
		return both
	}
	if len(domains) == 1 {
		return clip(domains[0], max(room, 8))
	}
	count := fmt.Sprintf(" +%d", len(domains)-1)
	return clip(domains[0], max(room-len(count), 8)) + count
}

// AskPrompt is the label a question about a report is typed after, the
// page's for its box.
func AskPrompt(noColor bool) string {
	return "  " + Theme{Enabled: !noColor}.magenta("ask ▸ ")
}

// ResearchPrompt is the research box's label as a plain prompt, for a
// dumb terminal, where the start screen is not drawn.
func ResearchPrompt() string {
	return "  research ▸ "
}

// AskedText is a question printed after AskPrompt, its later lines under
// its first, as the box showed them.
func AskedText(q string) string {
	return strings.ReplaceAll(q, "\n", "\n"+strings.Repeat(" ", 2+dispWidth("ask ▸ ")))
}

// AskHeading heads the questions about a report, as the page's card is
// headed.
func AskHeading(noColor bool) string {
	t := Theme{Enabled: !noColor}
	return "\n  " + t.bold(t.cyan("Ask about this report"))
}

// AskBox draws the ask ▸ box for a terminal that will not go raw, which
// reads the line itself, as the start screen draws its own: the label between rules, the keys under it, back
// saying what an empty line does, a blank row under them as the start
// screen ends. The cursor is left after the label, where the terminal echoes
// and edits the line; EndAsk erases what is under it once it is read.
func AskBox(w io.Writer, noColor bool, back string) {
	r := NewRenderer(w, Theme{Enabled: !noColor})
	label := AskPrompt(noColor)
	_, _ = io.WriteString(w, "\n"+r.rule()+"\n"+label+"\n"+r.rule()+"\n  "+
		r.T.hints("[enter] ask   [empty enter] "+back+"   [/resume] past runs")+"\n\x1b[3A\r"+label)
}

// ClearScreen empties a terminal's screen, for the start screen drawn after
// leaving a report: drawn in place, it sat under the report and the
// questions just left, which still filled the screen. Anything but a
// terminal is left as it is.
func ClearScreen(w io.Writer) {
	if f, ok := w.(*os.File); ok && IsTTYFile(f) {
		_, _ = io.WriteString(w, cursorHome+eraseToEnd)
	}
}

// EndAsk erases the box's lower rule and keys, under the line just read.
func EndAsk(w io.Writer) { _, _ = io.WriteString(w, eraseToEnd) }

// thenEngine is what agent.Setup.Search puts before each fallback engine.
const thenEngine = ", then "

// searchChip names every engine a run may ask and what reads the pages,
// without their hosts, as the page's chip of that name does
// (web/static/js/setup.js). Each engine of a chain has its own host to drop:
// cut at the first one, the chip hid the engines after it.
func searchChip(s agent.Setup) string {
	bare := func(v string) string {
		engines := strings.Split(v, thenEngine)
		for i, e := range engines {
			engines[i] = strings.TrimSpace(strings.Split(e, " (")[0])
		}
		return strings.Join(engines, thenEngine)
	}
	switch {
	case s.Pages == "" || s.Pages == "none" || s.Pages == "page text included":
		return bare(s.Search)
	case s.Pages == "snippets only":
		return bare(s.Search) + " · snippets only"
	case strings.HasPrefix(s.Pages, "not usable"):
		return bare(s.Search) + " · pages not usable"
	}
	return bare(s.Search) + " + " + bare(s.Pages)
}
