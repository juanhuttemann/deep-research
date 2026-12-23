package ui

import (
	"slices"
	"strings"
)

// commands are the session's (cli/session.go), offered in a menu under the
// research ▸ and ask ▸ boxes while a "/" is being typed: its own, then one
// per start setting, from the list the serve page draws its controls from.
// /domains is the session's own: a site list is not one of a setting's
// choices, and the serve page's box for it sits outside that list too. So
// are the spending caps, amounts typed freely.
func commands() []Choice {
	out := []Choice{
		{Title: "/resume", Note: "past runs"},
		{Title: "/model", Note: "change the model"},
		{Title: "/reshape", Note: "rewrite the open report in another shape"},
		{Title: "/audit", Note: "the open report's fact-check, claim by claim"},
		{Title: "/kb", Note: "search knowledge base & revisits"},
		{Title: "/domains", Note: "limit research to sites"},
		{Title: "/max-tokens", Note: "cap a run's tokens"},
		{Title: "/max-cost-usd", Note: "cap a run's estimated cost"},
	}
	for _, s := range Settings(RunSettings{}) {
		if s.Start {
			out = append(out, Choice{Title: "/" + s.Key, Note: "set the " + s.Label})
		}
	}
	return out
}

// editCommands are the ask ▸ box's own, ahead of the session's: the serve
// page's Apply, Discard and Undo, typed, and the pending edit shown whole.
// They need a report, so the research box does not offer them.
var editCommands = []Choice{
	{Title: "/save", Note: "save the proposed edit"},
	{Title: "/discard", Note: "drop the proposed edit"},
	{Title: "/undo", Note: "take back the last save"},
	{Title: "/diff", Note: "show the proposed edit whole"},
}

// askCommands are the commands under the ask ▸ box: the edit commands, then
// the session's, which work there too.
func askCommands() []Choice { return append(slices.Clone(editCommands), commands()...) }

// CommandNames are the commands' names, for saying which there are.
func CommandNames() []string { return names(commands()) }

// AskCommandNames are the ask ▸ box's commands' names.
func AskCommandNames() []string { return names(askCommands()) }

func names(cs []Choice) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Title)
	}
	return out
}

// completions is the research box's commands text is the start of.
func completions(text string) []Choice { return commandsFor(commands(), text) }

// askCompletions is the ask ▸ box's commands text is the start of.
func askCompletions(text string) []Choice { return commandsFor(askCommands(), text) }

// commandsFor is the commands of cs text is the start of, while it can still
// be one: a "/" and no space. A command typed whole comes first, so it is
// the one highlighted and the one Enter runs: /mode is the start of /model,
// which is listed before it, and Enter on "/mode" opened the model picker.
func commandsFor(cs []Choice, text string) []Choice {
	// Commands are ASCII, and so is what can start one: lowered, "/dİff"
	// matched /diff in fewer bytes than were typed, and the menu, which
	// bolds the typed part of each title, sliced past the title's end.
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \t\n") || !isASCII(text) {
		return nil
	}
	typed := strings.ToLower(text)
	var out []Choice
	for _, c := range cs {
		switch {
		case c.Title == typed:
			out = append([]Choice{c}, out...)
		case strings.HasPrefix(c.Title, typed):
			out = append(out, c)
		}
	}
	return out
}

// commandEditor is what a box with the command menu keeps between keys: the
// line typed and the menu's highlighted row. paint shows both; example is
// what Tab takes in an empty box, "" for none.
type commandEditor struct {
	text    string
	at      int
	cursor  int
	example string
	paint   func(text string, at, cursor int)
	// quit, when set, is told when a Ctrl-C has armed the next to leave
	// (see twice); without it one Ctrl-C leaves.
	quit func(armed bool)
	// history is the questions asked before, newest first, which Up brings
	// back into an empty box; hist is the one shown, -1 for none.
	history []string
	hist    int
	// menu is the commands text is the start of; nil is the research box's.
	menu func(text string) []Choice
}

func (e *commandEditor) complete(text string) []Choice {
	if e.menu != nil {
		return e.menu(text)
	}
	return completions(text)
}

// read takes a line, its keys handled as the menu needs; an empty line is
// waited past only when wait is set. ok is false when the reader went back
// (Esc, Ctrl-C) or the input ended.
func (e *commandEditor) read(in Input, wait bool) (string, bool) {
	var quit *twice
	if e.quit != nil {
		quit = &twice{show: e.quit}
	}
	q, ok := "", true
	// Several lines only where keys come one at a time: a terminal that
	// would not go raw maps Enter to LF, the new-line key here, and its
	// question could never be sent.
	for ok {
		e.hist = -1
		if q, ok = readPromptRaw(in, nil, e.echo, promptOpts{tab: e.tab, arrow: e.arrow, recall: e.recall, quit: quit, multi: in.Raw()}); q != "" || !wait {
			break
		}
	}
	return e.pick(q), ok
}

func (e *commandEditor) echo(t string, cursor int) {
	if t != e.text {
		e.text, e.at = t, 0
	}
	e.cursor = cursor
	e.paint(e.text, e.at, e.cursor)
}

func (e *commandEditor) arrow(k byte) {
	switch k {
	case 'A':
		e.at = max(e.at-1, 0)
	case 'B':
		e.at = max(min(e.at+1, len(e.complete(e.text))-1), 0)
	}
	e.paint(e.text, e.at, e.cursor)
}

// recall is Up and Down over the questions asked before, as at a shell: Up
// in an empty box brings back the last, again the one before; Down goes
// the other way, and past the last back to an empty box. Once the text is
// typed, or edited away from the question brought back, the keys are the
// line's and the command menu's again.
func (e *commandEditor) recall(up bool, text string) (string, bool) {
	browsing := e.hist >= 0 && e.hist < len(e.history) && text == e.history[e.hist]
	if len(e.history) == 0 || !browsing && text != "" || len(e.complete(text)) > 0 {
		return "", false
	}
	if !browsing {
		e.hist = -1
	}
	switch {
	case up && e.hist+1 < len(e.history):
		e.hist++
	case up:
		return text, true // the oldest stays
	case e.hist < 0:
		return "", false
	default:
		e.hist--
	}
	if e.hist < 0 {
		return "", true
	}
	return e.history[e.hist], true
}

// pick is t, or the highlighted command when t is the start of one: Enter
// on "/r" runs /resume rather than reporting an unknown command.
func (e *commandEditor) pick(t string) string {
	if m := e.complete(t); len(m) > 0 {
		return m[min(e.at, len(m)-1)].Title
	}
	return t
}

// tab takes the example in an empty box and the highlighted command over
// the start of one.
func (e *commandEditor) tab(t string) string {
	if t == "" && e.example != "" {
		return e.example
	}
	return e.pick(t)
}

// armQuit has the box's keys say what a second Ctrl-C does, note, while
// armed is set.
func (r *Renderer) armQuit(note string) func(armed bool) {
	return func(armed bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.quitNote = ""
		if armed {
			r.quitNote = note
		}
	}
}

// commandBlock is what a box shows under its lower rule, a blank row under
// it as every screen ends: the command menu m, the commands text is the
// start of, while a command is typed, keys otherwise. esc is what Esc does
// there. room is how many rows the block may take, 0 for any: a menu taller
// than the screen is shown a window of it that keeps the highlighted row.
func (r *Renderer) commandBlock(text string, m []Choice, at, room int, keys, esc string) []string {
	if r.quitNote != "" && text == "" {
		return fitRows([]string{"  " + r.T.yellow(r.quitNote), ""}, room)
	}
	if len(m) == 0 {
		return fitRows([]string{"  " + r.T.hints(keys), ""}, room)
	}
	n := len(text)
	at = min(at, len(m)-1)
	// On a short screen the menu keeps a row for the highlighted command;
	// the blank rows and the keys under it go first, the last blank first.
	pad := 3
	if room > 0 {
		pad = min(3, max(room-1, 0))
	}
	from, to := menuWindow(len(m), at, room-pad)
	out := make([]string, 0, to-from+3)
	for i := from; i < to; i++ {
		c := m[i]
		row := "    " + r.T.bold(c.Title[:n]) + r.T.gray(c.Title[n:])
		if i == at {
			row = "  " + r.T.magenta("▸ ") + r.T.bold(c.Title[:n]) + c.Title[n:]
		}
		out = append(out, row+"  "+r.T.gray(c.Note))
	}
	foot := []string{"", "  " + r.T.hints("[tab] complete   [enter] run   [↑↓] move   [esc] "+esc), ""}
	switch pad {
	case 2:
		foot = foot[:2]
	case 1:
		foot = foot[1:2]
	case 0:
		foot = nil
	}
	return append(out, foot...)
}

// fitRows is rows cut to room, 0 for any.
func fitRows(rows []string, room int) []string {
	if room > 0 && len(rows) > room {
		return rows[:room]
	}
	return rows
}

// menuWindow is the rows of an n-row menu shown in fit rows (fit <= 0 or
// enough: all of them), placed so the highlighted row at is among them.
func menuWindow(n, at, fit int) (from, to int) {
	if fit <= 0 || n <= fit {
		return 0, n
	}
	from = min(max(at-fit+1, 0), n-fit)
	return from, from + fit
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
