package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// askCmd answers questions about a finished run from its .json: one with -p,
// otherwise one per line of input until an empty line or the input ends.
func askCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ask <run.json | run-folder | --latest>",
		Short: "ask follow-up questions about a finished run, answered from its saved sources",
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := runArgument(cmd, args)
			if err != nil {
				return err
			}
			// Before the configuration is loaded: reading what was saved
			// needs no key.
			if history, _ := cmd.Flags().GetBool("history"); history {
				return showHistory(cmd, path)
			}
			d, err := load()
			if err != nil {
				return err
			}
			fresh, _ := cmd.Flags().GetBool("fresh")
			chat, err := chatAbout(d, path, fresh, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer chat.history.close()
			if q, _ := cmd.Flags().GetString("prompt"); q != "" {
				return answer(cmd, chat, q)
			}
			sayContinuing(cmd, len(chat.chat.Turns))
			return converse(cmd, chat)
		},
	}
	addRunFlags(cmd)
	cmd.Flags().StringP("prompt", "p", "", "one question; without it, questions are read one per line")
	cmd.Flags().Bool("fresh", false, "start without the run's earlier questions; they stay saved, and the new ones are saved after them")
	cmd.Flags().Bool("history", false, "print the questions asked about the run so far, with their answers, and exit; asks no model and needs no key")
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	// --history asks nothing, so a question or a way of asking it beside it
	// would be dropped without a word.
	for _, other := range []string{"prompt", "fresh"} {
		cmd.MarkFlagsMutuallyExclusive("history", other)
	}
	return cmd
}

// showHistory is ask --history: the conversation saved with the run whose
// .json is at path.
func showHistory(cmd *cobra.Command, path string) error {
	h, m, err := openRun(path)
	if err != nil {
		return err
	}
	defer h.close()
	return printHistory(cmd, h, m)
}

// printHistory prints the conversation saved with h's run, m. It is read from
// the chat log each time, not taken from the conversation going on: that
// lacks what a --fresh one was not given and what another surface has asked
// since.
func printHistory(cmd *cobra.Command, h *history, m *ui.Meta) error {
	turns, err := h.saved(m)
	if err != nil {
		return err
	}
	if len(turns) == 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "no questions have been asked about this run yet")
		return nil
	}
	noColor, _ := cmd.Flags().GetBool("no-color")
	out := cmd.OutOrStdout()
	printTurns(out, turns, !wantsColor(out, noColor))
	return nil
}

// printTurns prints a saved conversation: each question, its answer and the
// note of what it did to the report.
func printTurns(out io.Writer, turns []agent.Turn, noColor bool) {
	for _, t := range turns {
		fmt.Fprintf(out, "%s%s\n%s\n", ui.AskPrompt(noColor), ui.AskedText(t.Question), ui.FormatMarkdown(out, t.Answer, noColor))
		ui.PrintOutcomeNote(out, ui.Outcome{Note: t.Edit}, noColor)
	}
}

// sayContinuing tells someone typing questions that the model is given
// earlier ones they cannot see here. A script is told nothing.
func sayContinuing(cmd *cobra.Command, earlier int) {
	in, inOK := cmd.InOrStdin().(*os.File)
	errOut, errOK := cmd.ErrOrStderr().(*os.File)
	if earlier == 0 || !inOK || !errOK || !ui.IsTTYFile(in) || !ui.IsTTYFile(errOut) {
		return
	}
	s := "s"
	if earlier == 1 {
		s = ""
	}
	fmt.Fprintf(errOut, "continuing after %d earlier question%s; /history shows them, --fresh starts without them\n", earlier, s)
}

// talk is a conversation about one run, with the edits of its report it
// makes: the terminal session, ask and the page each hold one per run.
type talk struct {
	d    Deps
	m    *ui.Meta
	ed   *ui.Editor
	chat *agent.Chat
	// shown, on the page, is the proposal this conversation was shown: its
	// editor is shared by every tab on the run (ui.Editor.Shown).
	shown *string
	// before is what was done to the report that is on no turn of this
	// conversation yet, and is told to the model ahead of the next question,
	// or that the last write to the run's chat log did not save. Each write
	// is given all of it, and adds what its log does not have.
	before []web.Before
	// save adds a turn to the run's chat log and saveNote what was done to
	// the report with none, each after what of before the log lacks;
	// saveNote reports whether the log had a question to note it on. unsaved
	// is why the last of them failed: the caller says so once the answer is
	// out, as nothing else is lost by it.
	save     func(t agent.Turn, id string, before []ui.Note) error
	saveNote func(did ui.Note, before []ui.Note) (bool, error)
	unsaved  error
	// hold keeps the run from being deleted until release (ui.HoldRun).
	hold func() (release func(), err error)
	// waiting are the IDs of the notes the last write did not save, and
	// noteID is the last note's.
	waiting []string
	noteID  string
	// history is the terminal's, nil for the page's conversations.
	history *history
	// readOnly gives the model no tool that edits the report, and budget
	// caps what it spends: drsh mcp's, where an agent asks and not a reader.
	readOnly bool
	budget   agent.Budget
	// here fails once the run is no longer the one at the path the
	// terminal's editor reads its edits by, or the page's request was
	// checked against: another was written over it, or another directory
	// put there.
	here func() error
}

// notes are before as the chat log's, but those not to be saved yet.
func notes(before []web.Before) []ui.Note {
	var out []ui.Note
	for _, b := range before {
		if !b.Later {
			out = append(out, ui.Note{ID: b.ID, Edit: b.Edit})
		}
	}
	return out
}

// untold are the notes of before that are on no turn of the conversation.
func untold(before []web.Before) []string {
	var did []string
	for _, b := range before {
		if !b.Told {
			did = append(did, b.Edit)
		}
	}
	return did
}

// settle ends a write to the chat log, made unless saved is false. What was
// saved, and is also told, on a turn of this conversation, is done with. The
// rest is given to the next write, saved or not, as the log may have been
// replaced since.
func (t *talk) settle(saved, told bool) {
	var wait *ui.NotesWait
	waits := func(string) bool { return !saved }
	if errors.As(t.unsaved, &wait) {
		waits = func(id string) bool { return slices.Contains(wait.IDs, id) }
	}
	t.waiting = []string{}
	var left []web.Before
	for _, b := range t.before {
		b.Told = b.Told || told
		if b.Later || waits(b.ID) {
			t.waiting = append(t.waiting, b.ID)
		} else if b.Told {
			continue
		}
		left = append(left, b)
	}
	t.before = left
}

// history is where a terminal conversation is kept: the run at path, in its
// directory as it was when the run was read. Opened by its path for each
// write, a directory put in its place while the model was answering got the
// answer.
type history struct {
	path string
	root *os.Root
	// linked is set when the .json is a link, which may lead out of root.
	linked bool
}

// openRun reads the run whose .json is at path and opens its history.
func openRun(path string) (*history, *ui.Meta, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	h := &history{path: path, root: root}
	if fi, err := root.Lstat(filepath.Base(path)); err == nil {
		h.linked = fi.Mode()&fs.ModeSymlink != 0
	}
	m, err := h.load()
	if err != nil {
		h.close()
		return nil, nil, err
	}
	return h, m, nil
}

// load reads the run. It is read by its path, as it may be a link out of its
// directory, which must then still be the one opened.
func (h *history) load() (*ui.Meta, error) {
	m, err := ui.LoadMeta(h.path)
	if err != nil {
		return nil, err
	}
	if err := sameDir(h.root, filepath.Dir(h.path)); err != nil {
		return nil, err
	}
	return m, nil
}

// ours fails once the history's run is no longer m, as when another was
// written over it. It is looked for where the history is, which need not be
// at the path any more.
func (h *history) ours(m *ui.Meta) error {
	if h.linked {
		cur, err := ui.LoadMeta(h.path)
		if err != nil {
			return err
		}
		return ui.SameRun(cur, m)
	}
	return oursInRoot(h.root, "", filepath.Base(h.path), m)
}

// oursInRoot is ours for the run named run in root, or, with none, in the
// directory reports.
func oursInRoot(root *os.Root, reports, run string, m *ui.Meta) error {
	cur, err := readInRoot(root, reports, run)
	if err != nil {
		return err
	}
	return ui.SameRun(cur, m)
}

// sameDir fails when the directory at dir is not the one open as root.
func sameDir(root *os.Root, dir string) error {
	was, err := root.Stat(".")
	if err != nil {
		return err
	}
	if is, err := os.Stat(dir); err != nil || !os.SameFile(was, is) {
		return errors.Join(fmt.Errorf("%s was moved or replaced since the run was opened", dir), err)
	}
	return nil
}

func (h *history) close() { _ = h.root.Close() }

// turns is the conversation saved with the run, m. One that cannot be read is
// said to errOut and costs the earlier questions alone.
func (h *history) turns(m *ui.Meta, errOut io.Writer) []agent.Turn {
	turns, err := h.saved(m)
	if err != nil {
		fmt.Fprintf(errOut, "warning: %v\n", err)
	}
	return turns
}

// saved is the conversation in the run's chat log.
func (h *history) saved(m *ui.Meta) ([]agent.Turn, error) {
	turns, err := ui.LoadTurnsInRoot(h.root, filepath.Base(h.path), ui.RunID(m))
	if err != nil {
		err = fmt.Errorf("the earlier questions could not be read: %w", err)
	}
	return turns, err
}

// chatAbout takes up the conversation saved with the run whose .json is at
// path, or, when fresh, starts one that is told nothing of it.
func chatAbout(d Deps, path string, fresh bool, errOut io.Writer) (*talk, error) {
	h, m, err := openRun(path)
	if err != nil {
		return nil, err
	}
	var turns []agent.Turn
	if !fresh {
		turns = h.turns(m, errOut)
	}
	t, err := chatWith(d, h, m, turns, nil)
	if err != nil {
		h.close()
	}
	return t, err
}

// chatWith is chatAbout for a run already read, under the conversation so
// far, editing the report with ed, or a new editor when ed is nil. opts are
// applied before its model is connected.
func chatWith(d Deps, h *history, m *ui.Meta, turns []agent.Turn, ed *ui.Editor, opts ...func(*talk)) (*talk, error) {
	if ed == nil {
		var err error
		if ed, err = ui.NewEditor(h.path, m); err != nil {
			return nil, err
		}
	}
	name := filepath.Base(h.path)
	ours := func() (string, error) { return ui.RunID(m), h.ours(m) }
	t := &talk{d: d, m: m, ed: ed, history: h,
		hold: func() (func(), error) { return ui.HoldRun(h.root, name) },
		here: func() error {
			if err := sameDir(h.root, filepath.Dir(h.path)); err != nil {
				return err
			}
			return h.ours(m)
		},
		save: func(turn agent.Turn, id string, before []ui.Note) error {
			return ui.AppendTurnInRoot(h.root, name, ours, turn, id, before...)
		},
		saveNote: func(did ui.Note, before []ui.Note) (bool, error) {
			return ui.NoteEditInRoot(h.root, name, ours, did, before...)
		}}
	for _, opt := range opts {
		opt(t)
	}
	if err := t.connect(turns); err != nil {
		return nil, err
	}
	return t, nil
}

// readOnlyNote takes back what the chat instructions say of edits.
const readOnlyNote = "In this conversation you cannot change the report: there are no tools to edit it. " +
	"Asked for a change, say that drsh ask or drsh serve can make it."

// connect starts the conversation's model on the report in effect. It is
// done again whenever that changes: the report is in the model's
// instructions, and a model still holding the one an edit replaced answered
// about, and edited, the text before it.
func (t *talk) connect(turns []agent.Turn) error {
	overview, tools := t.ed.Overview(), ui.SourceTools(t.m)
	if t.readOnly {
		overview += "\n\n" + readOnlyNote
	} else {
		tools = append(tools, t.ed.Tools()...)
	}
	chat, err := agent.NewChat(t.d.Config.Config, overview, tools)
	if err != nil {
		return keyHint(t.d, err)
	}
	chat.SetBudget(t.budget)
	chat.Turns, chat.State = turns, t.state
	top := ui.ModelCeiling(configuredConcurrency(t.d))
	chat.Throttle(agent.Throttling{ModelCeiling: top, ModelTop: top, Store: t.d.Limits})
	t.chat = chat
	return nil
}

// state is said ahead of each question: what edit commands did before it,
// when there was no turn to note it on, and the edit pending.
func (t *talk) state() string {
	st := t.ed.State()
	if did := untold(t.before); len(did) > 0 {
		st = strings.TrimSpace("Before this question, the user's commands did this to the report: " +
			strings.Join(did, "; ") + ".\n\n" + st)
	}
	return st
}

// warnUnsaved says when what was just asked or done could not be saved.
func (t *talk) warnUnsaved(w io.Writer) {
	if t.unsaved != nil {
		fmt.Fprintf(w, "warning: could not save to the conversation: %v\n", t.unsaved)
		t.unsaved = nil
	}
}

// note puts what was done to the report, with no turn of its own, on the
// last one, as the page does with a button's, so the next question's model
// knows of it. With no turn yet it waits for the first. The chat log's last
// question is another matter: it may be one this conversation was not given.
func (t *talk) note(did string) {
	if did == "" {
		return
	}
	n := len(t.chat.Turns)
	if n > 0 {
		t.chat.Turns[n-1].AddEdit(did)
	}
	t.logNote(did, n > 0)
}

// logNote writes did to the chat log, after what of t.before that lacks.
// told is set when did is on a turn of the conversation.
func (t *talk) logNote(did string, told bool) {
	t.noteID = rand.Text()
	var saved bool
	saved, t.unsaved = t.saveNote(ui.Note{ID: t.noteID, Edit: did}, notes(t.before))
	t.before = append(t.before, web.Before{ID: t.noteID, Edit: did, Told: told})
	t.settle(saved, false)
}

// begin starts a turn of the editor, which reads the edits again by the run's
// path in the terminal (the page's, in the served directory). A directory put in the place of the run's had its report answered
// about, and the answer saved in the run's own history: the turn is refused,
// looked at before so nothing of the editor's is lost to the other's edits,
// and after as it may have come between.
func (t *talk) begin() (changed bool, err error) {
	if err := t.here(); err != nil {
		return false, err
	}
	changed = t.ed.Begin()
	if err := t.here(); err != nil {
		t.ed.End()
		return false, err
	}
	return changed, nil
}

// ask answers q, saves the turn and says what it did to the report. The
// outcome is the editor's, so it is given even when the answer failed: a
// save made before the call failed is still saved, and noted as a command's
// is.
func (t *talk) ask(ctx context.Context, q string) (string, ui.Outcome, error) {
	// Before the run is looked at, and until the answer is saved with it.
	release, err := t.hold()
	if err != nil {
		return "", ui.Outcome{}, err
	}
	defer release()
	changed, err := t.begin()
	if err != nil {
		return "", ui.Outcome{}, err
	}
	if t.shown != nil {
		t.ed.Shown(*t.shown)
	}
	if changed {
		if err := t.connect(t.chat.Turns); err != nil {
			return "", t.ed.End(), err
		}
	}
	a, err := t.chat.Ask(ctx, q)
	o := t.ed.End()
	if err == nil {
		last := &t.chat.Turns[len(t.chat.Turns)-1]
		saved := *last
		last.Edit, saved.Edit = ui.WithBefore(untold(t.before), o.Note), o.Note
		t.noteID = rand.Text()
		t.unsaved = t.save(saved, t.noteID, notes(t.before))
		// A question that could not be saved still did this to the report.
		if o.Note != "" {
			t.before = append(t.before, web.Before{ID: t.noteID, Edit: o.Note})
		}
		t.settle(t.unsaved == nil, true)
	} else {
		t.note(o.Note)
	}
	if o.Changed {
		if cerr := t.connect(t.chat.Turns); cerr != nil && err == nil {
			err = cerr
		}
	}
	return a, o, err
}

// edit is a typed /save, /discard, /undo or /diff: the editor's action, as
// the page's buttons take it, with no model call. What it did is noted on
// the last turn; a save or undo starts the next question's model on the
// report now in effect. full is the pending edit's diff, for /diff.
func (t *talk) edit(action string) (o ui.Outcome, full []ui.DiffLine, err error) {
	// A save is made in two writes, the revision's and its note's: a delete
	// between them took the revision this then said was saved.
	release, err := t.hold()
	if err != nil {
		return o, nil, err
	}
	defer release()
	changed, err := t.begin()
	if err != nil {
		return o, nil, err
	}
	switch action {
	case "save":
		_, err = t.ed.Save()
	case "discard":
		err = t.ed.Discard()
	case "undo":
		_, err = t.ed.Undo()
	case "diff":
		var pending bool
		if full, pending = t.ed.PendingDiff(); !pending {
			err = errors.New("no edit is pending")
		}
	default:
		err = fmt.Errorf("unknown edit action %q", action)
	}
	o = t.ed.End()
	t.note(o.Note)
	if changed || o.Changed {
		if cerr := t.connect(t.chat.Turns); cerr != nil && err == nil {
			err = cerr
		}
	}
	return o, full, err
}

// editAction is the editor's action a line names, if it is one of the ask
// prompt's edit commands.
func editAction(line string) (string, bool) {
	switch line {
	case "/save", "/discard", "/undo", "/diff":
		return strings.TrimPrefix(line, "/"), true
	}
	return "", false
}

// editReport runs an edit command and prints what it did: the diff of an
// undo, the whole pending edit for /diff, and the note.
func editReport(cmd *cobra.Command, chat *talk, action string) error {
	o, full, err := chat.edit(action)
	noColor, _ := cmd.Flags().GetBool("no-color")
	out := cmd.OutOrStdout()
	color := wantsColor(out, noColor)
	if full != nil {
		_, _ = fmt.Fprintln(out)
		ui.PrintFullDiff(out, full, !color)
		_, _ = fmt.Fprintln(out)
	} else {
		ui.PrintOutcome(out, o, !color)
		if len(o.Diff) > 0 {
			_, _ = fmt.Fprintln(out)
		}
	}
	ui.PrintOutcomeNote(out, o, !color)
	chat.warnUnsaved(cmd.ErrOrStderr())
	return err
}

// askAfter offers a conversation about the -p run that just finished, in
// the terminal that watched it: a session with no research box, which an
// empty line ends. ui.Run has closed its raw input by now, so what is typed
// here is a question, not a key for a run that is over.
// plain reads the questions from a plain prompt, for a dumb terminal.
func askAfter(cmd *cobra.Command, d Deps, path string, interactive, plain bool) error {
	if !interactive || path == "" {
		return nil
	}
	// The run is delivered by now; a chat that cannot start costs the offer,
	// not the run's exit status.
	h, m, err := openRun(path)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Questions about this report are unavailable: %v\n", err)
		return nil
	}
	s := newSession(cmd, d, false)
	s.plain = plain
	if !s.open(h, m, nil) {
		return nil
	}
	return s.loop()
}

// converse answers one question per line of input until an empty line or the
// input ends. A question that fails is reported and the conversation goes
// on: a provider that refused once may answer the next.
func converse(cmd *cobra.Command, chat *talk) error {
	f, ok := cmd.InOrStdin().(*os.File)
	tty := ok && ui.IsTTYFile(f)
	in := bufio.NewScanner(cmd.InOrStdin())
	for {
		if tty {
			noColor, _ := cmd.Flags().GetBool("no-color")
			errOut := cmd.ErrOrStderr()
			fmt.Fprint(errOut, ui.AskPrompt(!wantsColor(errOut, noColor)))
		}
		if !in.Scan() {
			return in.Err()
		}
		q := strings.TrimSpace(in.Text())
		if q == "" {
			return nil
		}
		var err error
		if action, ok := editAction(q); ok {
			err = editReport(cmd, chat, action)
		} else if q == "/history" {
			err = printHistory(cmd, chat.history, chat.m)
		} else {
			err = answer(cmd, chat, q)
		}
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "error: %v\n", err)
		}
	}
}

// answer asks one question and prints the answer, and what it did to the
// report: the diff of the edit proposed or saved, and the note.
func answer(cmd *cobra.Command, chat *talk, q string) error {
	noColor, _ := cmd.Flags().GetBool("no-color")
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	color := wantsColor(out, noColor)
	stop := func() {}
	// A question asked by a script gets its answer alone. A piped stdout is
	// one even with stderr still on the terminal, and StatusSpinner's plain
	// lines would be as much noise there as its frames. Only stderr is drawn
	// on, so stdout need only be a terminal, not one that knows its width.
	if color && ui.CanAnimate(errOut, noColor) {
		_, stop = ui.StatusSpinner(errOut, "Reading the run's sources", noColor)
	}
	a, o, err := chat.ask(cmd.Context(), q)
	stop()
	// The diff comes first and the reply under it, which says what was
	// changed and what to know about it; under the diff, a reply read as
	// pointing up to it.
	ui.PrintOutcome(out, o, !color)
	if err == nil {
		fmt.Fprintf(out, "\n%s\n\n", ui.FormatMarkdown(out, a, !color))
	}
	ui.PrintOutcomeNote(out, o, !color)
	chat.warnUnsaved(errOut)
	return err
}

// readInRoot reads the run named run within the reports directory, as the
// page's report and download routes do: through an os.Root, which refuses a
// symlink out of it. Read by its joined path, a .json symlink in reports
// sent a file from anywhere the process could read to the model as the
// run's. root is the server's, nil for one opened here.
func readInRoot(root *os.Root, reports, run string) (*ui.Meta, error) {
	if root == nil {
		r, err := os.OpenRoot(reports)
		if err != nil {
			return nil, err
		}
		defer func() { _ = r.Close() }()
		root = r
	}
	data, err := fs.ReadFile(root.FS(), run)
	if err != nil {
		return nil, err
	}
	return ui.DecodeMeta(data, run)
}

// webTalks are the page's conversations' edits, one editor per run. The
// page hands back with each question the conversation it shows, so two tabs
// do not mix, and what is asked and done is saved in the run's chat log for
// the next time it is opened. The proposal a tab is shown must still be
// there when it says "save it" or presses Apply, so the server keeps that.
type webTalks struct {
	load    func() (Deps, error)
	reports string
	log     io.Writer // told of a turn that could not be saved

	mu   sync.Mutex
	runs map[string]*webTalk
}

// webTalk is one run's editor, and the .json's modification time it was
// read at: an edit of a report must not be saved onto another written in its
// place since.
type webTalk struct {
	mu  sync.Mutex // one question or button at a time per run
	m   *ui.Meta
	ed  *ui.Editor
	mod time.Time
}

func newWebTalks(load func() (Deps, error), reports string, log io.Writer) *webTalks {
	return &webTalks{load: load, reports: reports, log: log, runs: map[string]*webTalk{}}
}

// turns is the conversation saved with the run there now, and its RunID, read
// through root, the server's open reports directory.
func (w *webTalks) turns(root *os.Root, run string) ([]web.Turn, string, error) {
	m, err := readInRoot(root, w.reports, run)
	if err != nil {
		return nil, "", err
	}
	id := ui.RunID(m)
	var ts []agent.Turn
	if root != nil {
		ts, err = ui.LoadTurnsInRoot(root, run, id)
	} else {
		ts, err = ui.LoadTurns(filepath.Join(w.reports, run), id)
	}
	out := make([]web.Turn, len(ts))
	for i, t := range ts {
		out[i] = web.Turn(t)
	}
	return out, id, err
}

// talkIn is a conversation of the page's about run, as t has it: what it asks
// and does is saved through root, as turns reads it, while run is still that.
func (w *webTalks) talkIn(root *os.Root, run string, t *webTalk, before []web.Before) *talk {
	m := t.m
	ours := func() (string, error) { return ui.RunID(m), oursInRoot(root, w.reports, run, m) }
	in := func(write func(root *os.Root) error) error {
		if root != nil {
			return write(root)
		}
		r, err := os.OpenRoot(w.reports)
		if err != nil {
			return err
		}
		defer func() { _ = r.Close() }()
		return write(r)
	}
	return &talk{m: m, ed: t.ed, before: before,
		hold: func() (release func(), err error) {
			err = in(func(r *os.Root) error {
				release, err = ui.HoldRun(r, run)
				return err
			})
			return release, err
		},
		here: func() error {
			if err := w.here(root); err != nil {
				return err
			}
			_, err := ours()
			return err
		},
		save: func(turn agent.Turn, id string, before []ui.Note) error {
			return in(func(r *os.Root) error { return ui.AppendTurnInRoot(r, run, ours, turn, id, before...) })
		},
		saveNote: func(did ui.Note, before []ui.Note) (noted bool, err error) {
			err = in(func(r *os.Root) error {
				noted, err = ui.NoteEditInRoot(r, run, ours, did, before...)
				return err
			})
			return noted, err
		}}
}

// talk is the run's editor, read again when its file was written over. It is
// returned locked. root is the server's open reports directory, if any: the
// run is the one there. loaded is the RunID of the one the page shows, "" when it
// does not say: its conversation and its edits are not another's written over it.
func (w *webTalks) talk(root *os.Root, run string, loaded string) (*webTalk, error) {
	fi, err := w.stat(root, run)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	t := w.runs[run]
	if t == nil {
		t = &webTalk{}
		w.runs[run] = t
	}
	w.mu.Unlock()
	t.mu.Lock()
	// A run written over another can have its time: one that is not the
	// page's is read again before it is refused.
	if t.ed == nil || !fi.ModTime().Equal(t.mod) || !isLoaded(t.m, loaded) {
		m, err := readInRoot(root, w.reports, run)
		if err == nil {
			t.ed, err = w.editor(root, run, m)
		}
		if err == nil {
			err = w.here(root)
		}
		if err != nil {
			t.ed = nil
			t.mu.Unlock()
			return nil, err
		}
		t.m, t.mod = m, fi.ModTime()
	}
	if !isLoaded(t.m, loaded) {
		t.mu.Unlock()
		return nil, errNotLoaded
	}
	return t, nil
}

// stat is the run's .json, in root when the server has one.
func (w *webTalks) stat(root *os.Root, run string) (fs.FileInfo, error) {
	if root != nil {
		return root.Stat(run)
	}
	return os.Stat(filepath.Join(w.reports, run))
}

// editor is the run's editor, which keeps its edits, their lock and its
// revisions' exports in root, the served directory, when there is one: by
// the path, a directory put there after the request was checked got them.
func (w *webTalks) editor(root *os.Root, run string, m *ui.Meta) (*ui.Editor, error) {
	if root != nil {
		return ui.NewEditorInRoot(root, run, m)
	}
	return ui.NewEditor(filepath.Join(w.reports, run), m)
}

var errNotLoaded = errors.New("the report was replaced by another run since this page loaded it; reload the page")

// isLoaded reports whether m is the run the page loaded, as far as it says.
func isLoaded(m *ui.Meta, loaded string) bool {
	return loaded == "" || loaded == ui.RunID(m)
}

// delete deletes a run from the page, and the editor kept of it. It does not
// wait for a question about the run or an edit of it under way, which can
// take minutes and would be saved to a run that is gone.
func (w *webTalks) delete(root *os.Root, run, loaded string, written time.Time) error {
	w.mu.Lock()
	t := w.runs[run]
	if t == nil {
		t = &webTalk{}
		w.runs[run] = t
	}
	w.mu.Unlock()
	if !t.mu.TryLock() {
		return &web.StatusError{Code: http.StatusConflict, Err: ui.ErrAsked}
	}
	defer t.mu.Unlock()
	err := ui.DeleteRun(root, run, ui.Expected{ID: loaded, Written: written})
	switch {
	case err == nil:
		// Not after a refusal: the editor holds the edit another tab was
		// just offered. Whoever waits for this one reads the run again.
		t.ed = nil
		w.mu.Lock()
		delete(w.runs, run)
		w.mu.Unlock()
		return nil
	case errors.Is(err, ui.ErrReplaced):
		return &web.StatusError{Code: http.StatusConflict, Err: errNotLoaded}
	case errors.Is(err, ui.ErrAsked):
		return &web.StatusError{Code: http.StatusConflict, Err: err}
	case errors.Is(err, ui.ErrEditsBusy):
		return &web.StatusError{Code: http.StatusConflict, Err: errors.New("another session is saving an edit of this report, or a run; try again")}
	case errors.Is(err, fs.ErrNotExist):
		return &web.StatusError{Code: http.StatusNotFound, Err: err}
	}
	return err
}

// webRunID is the RunID of a run's .json, "" when data is none.
func webRunID(data []byte) string {
	m, err := ui.DecodeMeta(data, "")
	if err != nil {
		return ""
	}
	return ui.RunID(m)
}

// here fails once the reports directory is not the one the server opened.
func (w *webTalks) here(root *os.Root) error {
	if root == nil {
		return nil
	}
	return sameDir(root, w.reports)
}

// ask answers a question from the page about a run in the reports
// directory; web passes only a bare .json name there. shown is the edit
// pending in the page's conversation, which alone "save it" may save.
func (w *webTalks) ask(ctx context.Context, run string, turns []web.Turn, before []web.Before, shown, q string) (string, any, []string, error) {
	d, err := w.load()
	if err != nil {
		return "", nil, nil, err
	}
	root := web.ServedRoot(ctx)
	t, err := w.talk(root, run, web.Loaded(ctx))
	if err != nil {
		return "", nil, nil, err
	}
	defer t.mu.Unlock()
	var ts []agent.Turn
	for _, turn := range turns {
		ts = append(ts, agent.Turn(turn))
	}
	chat := w.talkIn(root, run, t, before)
	chat.d, chat.shown = d, &shown
	if err := chat.connect(ts); err != nil {
		return "", nil, nil, err
	}
	a, o, err := chat.ask(ctx, q)
	if errors.Is(err, ui.ErrReplaced) {
		t.ed = nil // read again, were its time the same
	}
	chat.warnUnsaved(w.log)
	return a, outcomeView(o, chat.noteID), chat.waiting, err
}

// beforeWebEdit runs between a page edit's checks and its action, a
// variable so a test can replace the reports directory there.
var beforeWebEdit = func() {}

// edit is the page's Apply, Discard and Undo: the same actions the model's
// tools take, pressed instead of asked for.
func (w *webTalks) edit(ctx context.Context, run string, before []web.Before, action, proposal string) (any, []string, error) {
	root := web.ServedRoot(ctx)
	t, err := w.talk(root, run, web.Loaded(ctx))
	if err != nil {
		return nil, nil, err
	}
	defer t.mu.Unlock()
	chat := w.talkIn(root, run, t, before)
	// t.mu holds off this server's deletes; another's, as in talk.edit.
	release, err := chat.hold()
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if _, err := chat.begin(); err != nil {
		if errors.Is(err, ui.ErrReplaced) {
			t.ed = nil
		}
		return nil, nil, err
	}
	beforeWebEdit()
	switch {
	case action != "undo" && !t.ed.Holds(proposal):
		err = ui.ErrNotShown
	case action == "save":
		_, err = t.ed.Save()
	case action == "discard":
		err = t.ed.Discard()
	case action == "undo":
		_, err = t.ed.Undo()
	default:
		err = fmt.Errorf("unknown edit action %q", action)
	}
	o := t.ed.End()
	if err != nil {
		return nil, nil, err
	}
	if o.Note != "" {
		chat.logNote(o.Note, false)
		chat.warnUnsaved(w.log)
	}
	return outcomeView(o, chat.noteID), chat.waiting, nil
}

// active is the report in effect for the page: its Markdown, the revision and
// its downloads, and the RunID of the run it is of, also with an error when
// that is known. When root is set (drsh serve), both the sidecar
// and any saved edit history are read directly through the server's open
// os.Root so report/revision endpoints stay bound to the served directory even
// if its path is replaced on disk.
func (w *webTalks) active(root *os.Root, run string) (string, any, string, error) {
	if root != nil {
		m, err := readInRoot(root, "", run)
		if err != nil {
			return "", nil, "", err
		}
		e, err := ui.LoadEditsInRoot(root, run, m)
		if err != nil {
			return "", nil, ui.RunID(m), err
		}
		// The edits could be those of a run written over it since.
		if err := oursInRoot(root, "", run, m); err != nil {
			return "", nil, "", err
		}
		m.Images = ui.LoadReportImages(root, run, m.Images)
		md, view := activeView(m, e.Active())
		return md, view, ui.RunID(m), nil
	}
	t, err := w.talk(nil, run, "")
	if err != nil {
		return "", nil, "", err
	}
	defer t.mu.Unlock()
	t.ed.Begin()
	r := t.ed.Active()
	t.ed.End()
	copyMeta := *t.m
	copyMeta.Images = ui.LoadReportImages(nil, filepath.Join(w.reports, run), t.m.Images)
	md, view := activeView(&copyMeta, r)
	return md, view, ui.RunID(t.m), nil
}

// activeView is m's report in effect, and how the page shows it: r's, or with
// none the run's own.
func activeView(m *ui.Meta, r *ui.Revision) (string, revisionView) {
	body := m.Report
	if r != nil {
		body = r.Report
	}
	images := ui.ActiveReportImages(body, m.Images)
	if r == nil {
		return ui.WithReportImages(m.Report, images), revisionView{Markdown: ui.MetaMarkdown(m), Reshape: shapeSettings(m), Images: images}
	}
	return ui.WithReportImages(r.Report, images), revisionView{Revision: r.N, Saved: r.Time, MD: r.MD, PDF: r.PDF, Markdown: ui.RevisedMarkdown(m, *r), Reshape: shapeSettings(m), Images: images}
}

// revisionView is the revision in effect as the page shows it: none is
// the original, whose downloads are the run's own.
type revisionView struct {
	Revision int                   `json:"revision"`
	Saved    time.Time             `json:"saved,omitzero"`
	MD       string                `json:"md,omitempty"`
	PDF      string                `json:"pdf,omitempty"`
	Images   *agent.ImageSelection `json:"images,omitempty"`
	// Markdown is the report in effect as its .md has it, which Copy gives.
	// The .md itself can be another run's by the time the page reads it.
	Markdown string `json:"markdown"`
	// Reshape are the settings the report can be written again by, at the
	// values it was written with; none when it cannot be (ui.CanReshape).
	Reshape []ui.Setting `json:"reshape,omitempty"`
}

// shapeSettings are m's revisionView.Reshape.
func shapeSettings(m *ui.Meta) []ui.Setting {
	if ui.CanReshape(m) != nil {
		return nil
	}
	all := ui.Settings(ui.RunSettings{Report: m.ReportSpec})
	out := make([]ui.Setting, 0, len(ui.ShapeSettings))
	for _, key := range ui.ShapeSettings {
		set, _ := ui.SettingFor(all, key)
		out = append(out, set)
	}
	return out
}

// outcomePage is an outcome as the page shows it.
type outcomePage struct {
	ui.Outcome
	Blocks []diffBlock `json:"blocks,omitempty"`
	// NoteID is the ID of the outcome's note, which the page sends it back
	// with (web.Before).
	NoteID string `json:"noteId,omitempty"`
}

// diffBlock is one of ui.DiffBlocks, an added one with its HTML.
type diffBlock struct {
	Op   string `json:"op"`
	Text string `json:"text,omitempty"`
	HTML string `json:"html,omitempty"`
}

// outcomeView is an outcome for the page, nil when the turn left the report
// alone. Its blocks are the diff as the terminal shows it, the added text
// rendered as the report is: raw Markdown in red and green read as a patch.
func outcomeView(o ui.Outcome, noteID string) any {
	if o.Note == "" && !o.Pending && len(o.Diff) == 0 {
		return nil
	}
	v := outcomePage{Outcome: o, NoteID: noteID}
	for _, b := range ui.DiffBlocks(o.Diff) {
		if b.Op != "+" {
			v.Blocks = append(v.Blocks, diffBlock{Op: b.Op, Text: b.Text})
			continue
		}
		html, err := web.Markdown(b.Text)
		if err != nil {
			html = ""
		}
		v.Blocks = append(v.Blocks, diffBlock{Op: b.Op, Text: b.Text, HTML: html})
	}
	return v
}
