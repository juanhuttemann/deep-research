package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/setup"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// session is a bare drsh, or the questions after a -p run, in the terminal
// that watched it: the research box, a run, then questions about its report
// until an empty line, and /resume and /model at either prompt.
type session struct {
	cmd *cobra.Command
	d   Deps
	// configured is the config's caps, under the ones d has from the flags:
	// what /max-tokens clear goes back to.
	configured agent.Budget
	// home is whether there is a research box to go back to: a -p run has
	// none, and an empty line ends it.
	home bool
	run  string // the .json asked about; "" at the research box
	chat *talk
	note string // for the start screen: why the last step ended
	// update names a newer release on the start screen; nil when there is
	// no start screen, the check is off, or this is a source build.
	update *updateNotice
	in     *bufio.Scanner
	// plain reads plain lines at plain prompts, and opens no picker: a
	// dumb terminal prints the screens' cursor moves as text.
	plain bool
	// hinted is whether the plain research prompt has said how to quit.
	hinted bool
	// implied holds, while an option that implies others is chosen (instant
	// on), each implied setting's flag as it was before, by setting key.
	implied map[string]impliedFlag
	// revisits holds captures staged via /kb for the next new run.
	revisits []stagedRevisit
	// pickKB overrides ui.PickWith in unit tests (nil uses ui.PickWith).
	pickKB func(ui.PickOptions) ui.PickResult
	// pickShape overrides ui.PickWith for /reshape's pickers in unit tests.
	pickShape func(ui.PickOptions) ui.PickResult
}

// impliedFlag is a flag an option set: as it was before, and what the
// option set it to.
type impliedFlag struct {
	before, set string
	changed     bool
}

// reloadDeps loads the configuration again after /model saved a new one;
// main's load keeps the first for the life of the process.
var reloadDeps = LoadDeps

func newSession(cmd *cobra.Command, d Deps, home bool) *session {
	return &session{cmd: cmd, d: d, configured: d.Config.Budget, home: home, in: bufio.NewScanner(cmd.InOrStdin())}
}

// interactive is a bare drsh on a terminal: the browser page's start
// screen, in the terminal. Each question runs as `drsh -p` with the same
// flags would, brief and live frame included, then takes questions about
// its report; an empty line there brings the screen back for the next, and
// Esc or Ctrl-C on the screen ends it. A run that fails is reported on the
// screen, as the page does.
//
// On a dumb terminal (plain) the screen is a plain research ▸ prompt.
func interactive(cmd *cobra.Command, load func() (Deps, error), plain bool) error {
	d, err := load()
	if err != nil {
		return err
	}
	s := startSession(cmd, d, plain)
	s.update = newUpdateNotice(cmd.Root().Version, d.Config)
	return s.loop()
}

// startSession is a bare drsh's session. Its start screen says the cost
// note from the caps the runs will have, the flags' over the config's; a
// plain prompt draws no screen, so its runs warn on stderr instead.
func startSession(cmd *cobra.Command, d Deps, plain bool) *session {
	s := newSession(cmd, d, true)
	s.d = withRunBudget(cmd, d)
	s.plain = plain
	if !plain {
		markStartScreen(cmd)
	}
	return s
}

func (s *session) loop() error {
	defer s.leave()
	// The shell's screen comes back on every way out: Esc, Ctrl-C, end of
	// input and a panic unwinding through here. A signal is handled where
	// it lands, by the screen up at the time (see ui.guardTerminal).
	defer ui.LeaveFullscreen()
	for {
		line, ok := s.read()
		switch {
		case !ok:
			return nil
		case line == "":
			s.back()
		case s.plain && s.refusePicker(line):
		case s.bareCommand(line):
		case line == "/reshape" || strings.HasPrefix(line, "/reshape "):
			s.reshape(strings.TrimPrefix(line, "/reshape"))
		case line == "/kb" || strings.HasPrefix(line, "/kb "):
			s.browseKB(strings.TrimSpace(strings.TrimPrefix(line, "/kb")))
		case s.typedCommand(line):
		case s.isSetting(line):
			s.chooseSetting(line)
		case strings.HasPrefix(line, "/"):
			s.editCommand(line)
		case s.run != "":
			s.ask(line)
		default:
			s.runPrompt(line)
		}
	}
}

// back is an empty line, which only the ask prompt returns: the end of
// the questions about the open report. With a start screen to go back to,
// it starts on a clear one; a -p run's report stays where it was printed.
// On the alternate screen the report stays on the shell's, where it was
// printed, for the scrollback; a plain prompt clears nothing.
func (s *session) back() {
	s.leave()
	if s.home && !s.fullscreen() && !s.plain {
		ui.ClearScreen(s.cmd.OutOrStdout())
	}
}

// bareCommand runs line when it is one of the session's commands that
// take nothing after the name, and reports whether it was.
func (s *session) bareCommand(line string) bool {
	run, ok := map[string]func(){"/resume": s.resume, "/model": s.switchModel, "/audit": s.audit}[line]
	if ok {
		run()
	}
	return ok
}

// typedCommand runs line when it is a command that takes a value typed after
// it and offers no choices, and reports whether it was.
func (s *session) typedCommand(line string) bool {
	if isDomains(line) {
		s.domains(strings.TrimPrefix(line, "/domains"))
		return true
	}
	name, arg, _ := strings.Cut(line, " ")
	c, ok := capCommands[name]
	if ok {
		s.spendingCap(c, arg)
	}
	return ok
}

// questionHistory is how many past questions Up steps back through.
const questionHistory = 200

// read is the next line at the research box or, with a report open, at its
// ask prompt; ok is false when the reader is done. On a terminal the ask
// prompt is read a key at a time, as the research box is, so its commands
// complete; elsewhere it is read a line at a time.
func (s *session) read() (string, bool) {
	if s.plain {
		return s.readPlain()
	}
	if s.run == "" {
		if !s.home {
			return "", false
		}
		// The start screen and what opens from it, up to a run's report,
		// draw from the top of the alternate screen, as full-screen
		// programs do; the report is printed on the shell's screen.
		if s.fullscreen() {
			ui.EnterFullscreen(s.cmd.OutOrStdout())
		}
		// Read again each time the box opens, so the run just finished is
		// the first Up brings back.
		q := ui.AskQuestion(s.cmd.InOrStdin(), s.cmd.OutOrStdout(), s.noColor(), s.d.Config.Describe(),
			ui.Settings(runSettings(s.cmd, s.d)), s.rowSites(), s.startNote(s.note), store.Open(s.d.Config.DataFile).Questions(questionHistory))
		s.note = ""
		return q, q != ""
	}
	back := "finish"
	if s.home {
		back = "new research"
	}
	errOut := s.cmd.ErrOrStderr()
	if f, ok := s.cmd.InOrStdin().(*os.File); ok && ui.IsTTYFile(f) {
		return ui.Ask(f, errOut, s.noColor(), back)
	}
	ui.AskBox(errOut, s.noColor(), back)
	ok := s.in.Scan()
	if !ok {
		// Input ended on the label's line: what follows starts below it.
		fmt.Fprintln(errOut)
	}
	ui.EndAsk(errOut)
	if !ok {
		return "", false
	}
	// Esc, the start screen's way back, arrives here as a character.
	return strings.TrimSpace(strings.ReplaceAll(s.in.Text(), "\x1b", "")), true
}

// fullscreen is whether the start screen takes the alternate screen:
// fullscreen in the config and no --no-fullscreen.
func (s *session) fullscreen() bool {
	off, _ := s.cmd.Flags().GetBool("no-fullscreen")
	return !off && !s.d.Config.Inline && !s.plain
}

func (s *session) noColor() bool {
	noColor, _ := s.cmd.Flags().GetBool("no-color")
	return ui.EscapesOff(noColor)
}

// say tells the reader something: on the start screen when that is where
// they are going, beside the box they will type in next, where it is read.
func (s *session) say(msg string) {
	if s.run == "" && s.home {
		// Added to, not replaced: /model's confirmation and a reload error
		// after it are both for the reader.
		s.note = strings.TrimPrefix(s.note+"\n"+msg, "\n")
		return
	}
	fmt.Fprintln(s.cmd.ErrOrStderr(), msg)
}

// after opens the report of a run that finished for questions.
func (s *session) after(res ui.RunResult, err error) {
	if err != nil {
		s.say(ui.FailureNote(err))
		return
	}
	if res.Cancelled {
		// Said on the start screen when the run goes back there, where it is
		// read; printed, it sat between the cleared brief and that screen.
		s.say(cancelNote("research cancelled", res.Checkpoint))
		return
	}
	if res.KeysHeld || res.JSONPath == "" {
		return
	}
	if h, m, err := openRun(res.JSONPath); err != nil {
		s.say(err.Error())
	} else {
		s.open(h, m, nil)
	}
}

// leave ends the conversation about the open run, if there is one.
func (s *session) leave() {
	if s.chat != nil {
		s.chat.history.close()
	}
	s.run, s.chat = "", nil
}

// open takes questions about the run h is of, under the conversation so
// far. A chat that cannot start costs the questions, not the run.
func (s *session) open(h *history, m *ui.Meta, turns []agent.Turn) bool {
	return s.openOn(h, m, turns, nil)
}

// openOn is open editing the report with ed, nil for a new editor.
func (s *session) openOn(h *history, m *ui.Meta, turns []agent.Turn, ed *ui.Editor) bool {
	s.leave()
	chat, err := chatWith(s.d, h, m, turns, ed)
	if err != nil {
		h.close()
		s.say(fmt.Sprintf("Questions about this report are unavailable: %v", err))
		return false
	}
	s.run, s.chat = h.path, chat
	// The ask box is under the report, on the shell's screen; a run's
	// report has left the alternate screen already.
	ui.LeaveFullscreen()
	fmt.Fprintln(s.cmd.ErrOrStderr(), ui.AskHeading(s.noColor()))
	out := s.cmd.OutOrStdout()
	for _, t := range turns {
		fmt.Fprintf(out, "%s%s\n%s\n", ui.AskPrompt(s.noColor()), ui.AskedText(t.Question), ui.FormatMarkdown(out, t.Answer, s.noColor()))
		ui.PrintOutcomeNote(out, ui.Outcome{Note: t.Edit}, s.noColor())
	}
	return true
}

// ask answers q; the conversation keeps the turn in the run's chat log.
func (s *session) ask(q string) {
	if err := answer(s.cmd, s.chat, q); err != nil {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "error: %v\n", err)
	}
}

// editCommand is a command that is none of the session's: an edit command,
// with a report open to edit, or one there is not.
func (s *session) editCommand(line string) {
	action, ok := editAction(line)
	if !ok || s.run == "" {
		s.say("unknown command " + line + "; the commands are " + strings.Join(s.commandNames(), ", "))
		return
	}
	if err := editReport(s.cmd, s.chat, action); err != nil {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "error: %v\n", err)
	}
}

// commandNames are the commands of the box the reader is at.
func (s *session) commandNames() []string {
	if s.run != "" {
		return ui.AskCommandNames()
	}
	return ui.CommandNames()
}

// isSetting reports whether line is a start setting's /command, with or
// without its value ("/mode" or "/mode deep").
func (s *session) isSetting(line string) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
	set, ok := ui.SettingFor(ui.Settings(ui.RunSettings{}), name)
	return strings.HasPrefix(line, "/") && ok && set.Start
}

// chooseSetting is a setting's /command: the value typed after it, or one
// picked from its choices, set as its flag for every run the session starts
// after, as the serve page's controls set it for the run they launch.
func (s *session) chooseSetting(line string) {
	name, value, typed := strings.Cut(strings.TrimPrefix(line, "/"), " ")
	all := ui.Settings(runSettings(s.cmd, s.d))
	set, _ := ui.SettingFor(all, name)
	// Instant is every option at its least: a setting it holds is changed by
	// leaving it, not under it.
	if _, held := ui.Implied(all)[name]; held {
		s.say(fmt.Sprintf("instant runs every option at its least: pick another depth with /mode to change %s", set.Label))
		return
	}
	if value = strings.TrimSpace(value); !typed || value == "" {
		rows := make([]ui.Choice, len(set.Opts))
		for i, o := range set.Opts {
			rows[i] = ui.Choice{Title: o.Label, Note: o.Note}
			if o.Value == set.Value {
				rows[i].Note = strings.TrimSpace(o.Note + " · now")
			}
		}
		pick := ui.PickWith(s.cmd.InOrStdin(), s.cmd.OutOrStdout(), s.noColor(), ui.PickOptions{
			Title: strings.ToUpper(set.Label), Label: set.Label, Help: set.Help, Rows: rows,
		})
		if !pick.OK {
			return
		}
		value = set.Opts[pick.Row].Value
	} else if o, ok := optionByLabel(set, value); ok {
		value = o.Value
	}
	if err := s.setVerifiedSetting(name, value); err != nil {
		s.say("error: " + err.Error())
		return
	}
	s.exclude(all, set, value)
	s.imply(set, value)
}

// exclude puts the setting set excludes at auto when value is positive, as
// the serve page's controls do: /pages 10 after /words 1500 is a length in
// pages, not a pair the run refuses. before are the settings in force before
// the choice, config.yaml's included: a report_words: 1500 the /pages
// replaces is said to go as a /words 1500 is.
func (s *session) exclude(before []ui.Setting, set ui.Setting, value string) {
	if n, err := strconv.Atoi(value); set.Excludes == "" || err != nil || n <= 0 {
		return
	}
	other, _ := ui.SettingFor(before, set.Excludes)
	if other.Value == "0" || other.Value == "" {
		return
	}
	if f := s.cmd.Flags().Lookup(flagOf(set.Excludes)); f != nil && f.Value.String() != "0" {
		_ = setSetting(s.cmd, s.d.Config, set.Excludes, "0")
	}
	s.say(fmt.Sprintf("%s set to auto: a report takes one length, in words or in pages", other.Label))
}

// imply sets what the option chosen for set implies, as the serve page's
// controls do, so the start screen shows the bundle /mode instant stands
// for and a /command after it changes one setting of it. Switching to
// another depth puts each implied flag as it was, unless it was changed
// since: that change was chosen after, and stands.
//
// Choosing the value it already has changes nothing: /mode instant again
// would put back the bundle over a setting changed since.
func (s *session) imply(set ui.Setting, value string) {
	if set.Value == value {
		return
	}
	o, _ := set.Option(value)
	if len(o.Implies) > 0 {
		snap := s.implied == nil
		if snap {
			s.implied = map[string]impliedFlag{}
		}
		for k, v := range o.Implies {
			f := s.cmd.Flags().Lookup(flagOf(k))
			before, changed := f.Value.String(), f.Changed
			if setSetting(s.cmd, s.d.Config, k, v) != nil {
				continue
			}
			if snap {
				s.implied[k] = impliedFlag{before: before, changed: changed, set: f.Value.String()}
			}
		}
		return
	}
	if !slices.ContainsFunc(set.Opts, func(o ui.Option) bool { return len(o.Implies) > 0 }) {
		return
	}
	for k, st := range s.implied {
		if f := s.cmd.Flags().Lookup(flagOf(k)); f.Value.String() == st.set {
			_ = f.Value.Set(st.before)
			f.Changed = st.changed
		}
	}
	s.implied = nil
}

// flagOf is the flag of the setting key.
func flagOf(key string) string {
	s, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), key)
	return s.FlagName()
}

// optionByLabel is the option a typed value names, by its label ("auto")
// or its value ("0").
func optionByLabel(set ui.Setting, typed string) (ui.Option, bool) {
	for _, o := range set.Opts {
		if strings.EqualFold(o.Label, typed) || o.Value == typed {
			return o, true
		}
	}
	return ui.Option{}, false
}

// resume is /resume: the runs in the reports directory, filtered by what is
// typed. A finished one is reopened with its conversation; an interrupted
// one is run from its checkpoint, as --resume does.
func (s *session) resume() {
	reports, _ := s.cmd.Flags().GetString("reports")
	all, err := ui.Sessions(reports, replay.CheckpointLocked)
	if err != nil || len(all) == 0 {
		s.say(fmt.Sprintf("no past runs in %s", reports))
		return
	}
	rows := make([]ui.Choice, len(all))
	for i, r := range all {
		rows[i] = ui.Choice{Title: r.Title, Note: ui.SessionNote(r)}
	}
	i := ui.Pick(s.cmd.InOrStdin(), s.cmd.OutOrStdout(), s.noColor(), "RESUME", "resume", rows)
	switch {
	case i < 0:
	case all[i].Interrupted:
		s.resumeRun(all[i].Path)
	default:
		s.reopen(all[i].Path)
	}
}

// resumeRun runs an interrupted run from its checkpoint. runStart sets the
// checkpoint's tier and budget on flags no one gave, and the session's next
// run must not inherit them, so the flags are put back as they were.
func (s *session) resumeRun(path string) {
	var undo []func()
	for _, name := range []string{"resume", "mode", "sources", "topics", "no-follow-ups", "format", "words", "pages", "tables", "images", "effort", "domains"} {
		f := s.cmd.Flags().Lookup(name)
		undo = append(undo, s.keepFlag(name))
		// A setting chosen on the start screen is for new runs: the
		// checkpoint carries the tier and budget it was made with.
		if name != "resume" {
			f.Changed = false
		}
	}
	// The checkpoint carries its sites too, and a run takes a list given
	// over its plan's whether the flag counts as changed or not: a
	// /domains or --domains list replaced the checkpoint's in silence.
	_ = s.cmd.Flags().Lookup("domains").Value.(sliceFlag).Replace(nil)
	// A /concurrency chosen on the start screen throttles the resumed run
	// too; the 1 that /mode instant implied went with the mode.
	if _, implied := s.implied[ui.SettingConcurrency]; implied {
		f := s.cmd.Flags().Lookup("concurrency")
		undo = append(undo, s.keepFlag("concurrency"))
		_ = f.Value.Set("0")
		f.Changed = false
	}
	defer func() {
		for _, u := range undo {
			u()
		}
	}()
	_ = s.cmd.Flags().Set("resume", path)
	res, err := runResearch(s.cmd, s.d, "")
	s.after(res, err)
}

// reopen prints a finished run's report and the questions asked about it,
// and takes the next.
func (s *session) reopen(path string) {
	h, m, err := openRun(path)
	if err != nil {
		s.say(err.Error())
		return
	}
	// A report, picked on the start screen, is printed on the shell's
	// screen, as a run's is, to stay in the scrollback.
	ui.LeaveFullscreen()
	turns := h.turns(m, s.cmd.ErrOrStderr())
	out := s.cmd.OutOrStdout()
	diskImages := ui.LoadReportImages(nil, path, m.Images)
	// The report in effect is the one shown: a saved edit, said to be one.
	activeBody, edited := m.Report, false
	var rev *ui.Revision
	if e, err := ui.LoadEdits(path, m); err == nil {
		if r := e.Active(); r != nil {
			activeBody, rev, edited = r.Report, r, true
		}
	}
	shownImages := ui.ActiveReportImages(activeBody, diskImages)
	report := ui.WithReportImages(activeBody, shownImages)
	if rev != nil {
		covers := "; the fact-check covers the original"
		if ui.FactCheckCounts(m.Analysis) == "" {
			covers = "" // an instant run had none
		}
		report = fmt.Sprintf("_Revision %d, edited in conversation on %s%s._\n\n%s",
			rev.N, rev.Time.Format("2006-01-02"), covers, report)
	}
	if line := ui.FactCheckLine(m.Analysis, edited); line != "" {
		report = strings.TrimSpace(report) + "\n\n" + line
	}
	// The run's own PDF: a revision's is laid out again, and counted by no one.
	if note := ui.MetaPagesNote(m); note != "" && !edited {
		report = strings.TrimSpace(report) + "\n\n**PDF:** " + note + "\n\n"
	}
	if note := ui.ImageStatusNote(shownImages); note != "" {
		report = strings.TrimSpace(report) + "\n\n**Images:** " + note + "\n\n"
	}
	fmt.Fprintf(out, "\n%s\n", ui.FormatMarkdown(out, ui.WithReading(ui.TitleMarkdown(m.Title, m.Question)+ui.ConfidenceMarkdown(m.Confidence, edited)+report, m.Clarifications), s.noColor()))
	s.open(h, m, turns)
}

// switchModel is /model. The next run, and the questions about the open
// report, use what it saves.
func (s *session) switchModel() {
	// What was saved is said as any other note: printed above the start
	// screen, it sat flush left out of the screen's column.
	var said strings.Builder
	err := chooseModel(s.cmd, s.noColor(), &said)
	if msg := strings.TrimSpace(said.String()); msg != "" {
		s.say(msg)
	}
	if err != nil {
		s.say("error: " + err.Error())
		return
	}
	d, err := reloadDeps()
	if err != nil {
		s.say("error: " + err.Error())
		return
	}
	s.configured = d.Config.Budget
	s.reconnect(withRunBudget(s.cmd, d))
	if runSettings(s.cmd, s.d).Report.Images {
		if err := s.verifyImageSetting(ui.SettingImages, "on"); err != nil {
			s.say("error: " + err.Error())
		}
	}
}

// reconnect takes up the session's conversation, if a report is open, on
// the configuration d: /model's new one.
func (s *session) reconnect(d Deps) {
	s.d = d
	if s.chat == nil {
		return
	}
	// What edit commands did before the first question goes with the
	// conversation to the new model, which has no turn to find it on. So
	// does its editor: the edit pending lives only there, and a new one
	// left "/save keeps it" on the screen with nothing to save. Its next
	// Begin drops the edit, and says so, if another session changed the
	// report meanwhile.
	h, was, turns, before, ed := s.chat.history, s.chat.m, s.chat.chat.Turns, s.chat.before, s.chat.ed
	s.run, s.chat = "", nil
	m, err := h.load()
	if err == nil && ui.SameRun(m, was) != nil {
		// The conversation is about the run that was there.
		err = errors.New("the report was replaced by another run, so its conversation is closed; /resume opens the new one")
	}
	if err != nil {
		h.close()
		s.say(err.Error())
	} else if s.openOn(h, m, turns, ed) {
		s.chat.before = before
	}
}

// chooseModel offers the model runs use now and the ones picked before it,
// then every provider's in the full picker; a pick is saved as `drsh model`
// saves it. What was saved is said to out.
func chooseModel(cmd *cobra.Command, noColor bool, out io.Writer) error {
	dir, err := config.AuthDir()
	if err != nil {
		return err
	}
	sels, ok, err := savedModels(dir)
	if err != nil {
		return err
	}
	rows := make([]ui.Choice, 0, len(sels)+1)
	for i, sel := range sels {
		rows = append(rows, ui.Choice{Title: sel.Model, Note: sel.Provider})
		if i == 0 && ok {
			rows[i].Note += " · current"
		}
	}
	rows = append(rows, ui.Choice{Title: "other model…", Note: "every provider's models"})
	i := ui.Pick(cmd.InOrStdin(), cmd.OutOrStdout(), noColor, "MODEL", "model", rows)
	switch {
	case i < 0 || (i == 0 && ok):
		return nil
	case i == len(sels):
		return pickAndSaveTo(cmd, out, out, setup.Options{})
	}
	if err := auth.SaveSelection(dir, sels[i]); err != nil {
		return err
	}
	fmt.Fprintf(out, "using %s · %s\n", sels[i].Provider, sels[i].Model)
	warnOverrides(out, sels[i])
	return nil
}

// savedModels lists the model saved in dir, when current says there is one,
// then those picked before it: what /model and the serve page's menu offer.
func savedModels(dir string) (sels []auth.Selection, current bool, err error) {
	cur, ok, err := auth.LoadSelection(dir)
	if err != nil {
		return nil, false, err
	}
	recent, err := auth.Recent(dir)
	if err != nil {
		return nil, false, err
	}
	if ok {
		return append([]auth.Selection{cur}, recent...), true, nil
	}
	return recent, false, nil
}

func (s *session) verifyImageSetting(name, value string) error {
	if name != ui.SettingImages || value != "on" {
		return nil
	}
	a, err := s.d.Assistant()
	if err != nil {
		return err
	}
	return agent.VerifyVision(s.cmd.Context(), a)
}

func (s *session) setVerifiedSetting(name, value string) error {
	if err := s.verifyImageSetting(name, value); err != nil {
		return err
	}
	return setSetting(s.cmd, s.d.Config, name, value)
}
