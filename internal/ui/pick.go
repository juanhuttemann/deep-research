package ui

import (
	"cmp"
	"io"
	"slices"
	"strings"
)

// Choice is one row of a picker. own marks the row that answers with the
// text typed in the box, not with its title.
type Choice struct {
	Title, Note string
	own         bool
}

// Pick shows rows under a filter box, drawn and read as the start screen is:
// typing keeps the rows holding every word typed, the arrows move, Enter
// takes the highlighted row. It returns the row's index, or -1 when the
// reader went back (Esc, Ctrl-C).
func Pick(stdin io.Reader, stdout io.Writer, noColor bool, title, label string, rows []Choice) int {
	sig := catchSignals(true)
	in := NewInput(stdin, nil)
	r := NewRenderer(stdout, Theme{Enabled: !noColor})
	defer guardTerminal(sig, in, r)()
	// Drawn in place, as the boxes it opens from are, and cleared after, so
	// what was above it shows as it was. It opened on the alternate screen,
	// which Warp shows from the top of the window while the boxes sit at
	// its foot.
	keys := &keptInput{Input: in}
	defer r.Inline(keys)()
	return pick(keys, r, title, label, rows)
}

func pick(in Input, r *Renderer, title, label string, rows []Choice) int {
	got := pickWith(in, r, pickSpec{title: title, label: label, rows: rows})
	if got.back {
		return -1
	}
	return got.row
}

// PickOptions configures a picker shown by PickWith: optional header details,
// body preview lines above the choices, an inline free-text prompt row
// (PromptRow), or a static action list without a filter box (NoFilter).
type PickOptions struct {
	Title, Right, Lead, Label, Hints string
	Help                             string // wrapped description under the heading
	Body                             []string
	Rows                             []Choice
	PromptRow                        string
	// Text is what the box or the PromptRow opens with, as if typed.
	Text     string
	NoFilter bool
	// At is the row the picker opens on, as shown: PromptRow, where there is
	// one, is the first.
	At int
}

// PickResult is how a picker shown by PickWith ended. Row is the 0-based
// index of the opts.Rows entry chosen, or -1 with Typed set when the
// PromptRow took text. OK is false when the reader went back (Esc, Ctrl-C or
// the end of input); Stop tells Ctrl-C apart from the others, so a caller
// several pickers deep can leave all of them at once where Esc steps back
// one.
type PickResult struct {
	Row      int
	Typed    string
	OK, Stop bool
}

// PickWith shows an inline picker configured by opts.
func PickWith(stdin io.Reader, stdout io.Writer, noColor bool, opts PickOptions) PickResult {
	sig := catchSignals(true)
	in := NewInput(stdin, nil)
	r := NewRenderer(stdout, Theme{Enabled: !noColor})
	defer guardTerminal(sig, in, r)()
	keys := &keptInput{Input: in}
	defer r.Inline(keys)()
	return pickOptions(keys, r, opts)
}

func pickOptions(in Input, r *Renderer, opts PickOptions) PickResult {
	rows := opts.Rows
	offset := 0
	if opts.PromptRow != "" {
		rows = append([]Choice{{Title: opts.PromptRow, own: true}}, opts.Rows...)
		offset = 1
	}
	sp := pickSpec{
		title:    opts.Title,
		right:    opts.Right,
		lead:     opts.Lead,
		help:     opts.Help,
		label:    opts.Label,
		hints:    opts.Hints,
		body:     opts.Body,
		rows:     rows,
		noFilter: opts.NoFilter,
		at:       opts.At,
		text:     opts.Text,
	}
	got := pickWith(in, r, sp)
	if got.back {
		return PickResult{Row: -1, Stop: got.stop}
	}
	if got.row < 0 {
		return PickResult{Row: -1, Typed: got.text, OK: true}
	}
	return PickResult{Row: got.row - offset, OK: true}
}

// pickSpec is what a picker shows: its rows, the row it opens on, the text
// already typed and its key hints ("" for the default).
//
// A picker with an own row is answered, not searched: it has no filter box,
// every row stays in view, and what is typed is written in the own row,
// which the highlight moves to. Text typed before opens on that row.
type pickSpec struct {
	// right is shown at the heading's end, lead under it.
	title, right, lead, label string
	help                      string
	body                      []string
	rows                      []Choice
	at                        int
	text, hints               string
	noFilter                  bool
}

// picked is how a picker ended: a row, typed text (row -1), or back. Ctrl-C
// is told apart from Esc and the end of input, which go back: it stops the
// run where Esc only leaves the picker.
type picked struct {
	row        int
	text       string
	back, stop bool
}

func pickWith(in Input, r *Renderer, sp pickSpec) picked {
	keys, ok := in.(*keptInput)
	if !ok {
		keys = &keptInput{Input: in}
	}
	own := slices.IndexFunc(sp.rows, func(c Choice) bool { return c.own })
	text, shown, cursor := sp.text, pickRowsFor(sp.rows, sp.text, sp.noFilter), len(sp.text)
	at := max(min(sp.at, len(shown)-1), 0)
	if sp.text != "" && !sp.noFilter {
		at = max(own, 0)
	}
	paint := func() { r.RenderPick(sp, text, cursor, shown, at) }
	echo := func(t string, c int) {
		if sp.noFilter {
			paint()
			return
		}
		if t != text {
			text, shown, at = t, pickRows(sp.rows, t), max(own, 0)
		}
		cursor = c
		paint()
	}
	arrow := func(k byte) {
		switch k {
		case 'A':
			at = max(at-1, 0)
		case 'B':
			at = max(min(at+1, len(shown)-1), 0)
		}
		paint()
	}
	for {
		_, ok := readPromptRaw(keys, []byte(text), echo, promptOpts{arrow: arrow})
		switch {
		case !ok:
			return picked{row: -1, back: true, stop: keys.last == byte(KeyCtrlC)}
		case len(shown) == 0:
		case !sp.rows[shown[at]].own:
			return picked{row: shown[at]}
		case strings.TrimSpace(text) != "":
			return picked{row: -1, text: strings.TrimSpace(text)}
		}
		// Enter on the own row with nothing typed, or on a filter that
		// matches nothing, waits. The end of input waits for nothing: read
		// again, it ended the same way, forever.
		if keys.ended {
			return picked{row: -1, back: true}
		}
	}
}

// pickRows is the rows a picker shows for what is typed: all of them when
// the text is the own row's answer, else the ones it filters to.
func pickRows(rows []Choice, text string) []int {
	return pickRowsFor(rows, text, false)
}

func pickRowsFor(rows []Choice, text string, noFilter bool) []int {
	if !noFilter && !slices.ContainsFunc(rows, func(c Choice) bool { return c.own }) {
		return matching(rows, text)
	}
	out := make([]int, len(rows))
	for i := range out {
		out[i] = i
	}
	return out
}

// matching is the rows holding every word of filter, in their order.
func matching(rows []Choice, filter string) []int {
	words := strings.Fields(strings.ToLower(filter))
	var out []int
	for i, c := range rows {
		text := strings.ToLower(c.Title + " " + c.Note)
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(text, w)
		}
		if ok {
			out = append(out, i)
		}
	}
	return out
}

// RenderPick shows the picker: rows[shown[at]] is highlighted.
func (r *Renderer) RenderPick(sp pickSpec, text string, cursor int, shown []int, at int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mode, r.pickTitle, r.pickRows, r.pickShown, r.pickAt = "pick", sp.title, sp.rows, shown, at
	r.pickRight, r.pickLead, r.pickBody, r.pickNoFilter = sp.right, sp.lead, sp.body, sp.noFilter
	r.pickHelp = sp.help
	r.pickHints = cmp.Or(sp.hints, "[enter] open   [↑↓] move   [esc] back")
	r.promptLabel, r.promptText, r.promptCursor, r.example = sp.label, text, cursor, "type to filter"
	if !r.plain {
		r.paintLocked(true)
	}
}

// pickLines is the picker, its rows scrolled to keep the highlighted one in
// view.
func (r *Renderer) pickLines() []string {
	// The own row is where the typing shows: a filter box over it would read
	// as a search.
	filter := !r.pickNoFilter && !slices.ContainsFunc(r.pickRows, func(c Choice) bool { return c.own })
	out := append([]string{r.heading(r.pickTitle, r.pickRight)}, r.pickLeadLines(filter)...)
	detail := r.pickDetailLines()
	out = append(out, r.pickHelpLines(len(out)+len(detail))...)
	out = append(out, r.pickBodyLines(len(out)+len(detail))...)
	// Where they still leave too few rows for what is under them (the rules,
	// the filter box, a row, the keys), they are cut from the end: the frame
	// drops what runs past the screen's foot, the keys first.
	under := 4 + len(detail)
	if filter {
		under += 2
	}
	out = out[:min(len(out), max(r.rows-1-under, 0))]
	out = append(out, r.rule())
	if filter {
		out = append(out, r.promptRow(), r.rule())
	}
	// The rule, the keys and the blank row under them, as the start screen
	// ends, are kept below the rows.
	room := max(r.rows-1-len(out)-3-len(detail), 1)
	// The own row being typed in takes the rows its text needs, and the
	// other choices scroll in what is left.
	var typed []string
	if r.pickAt < len(r.pickShown) && r.pickRows[r.pickShown[r.pickAt]].own {
		typed = r.ownRows(r.pickRows[r.pickShown[r.pickAt]].Title, room)
		room -= len(typed) - 1
	}
	from := max(r.pickAt-room+1, 0)
	for i := from; i < len(r.pickShown) && i < from+room; i++ {
		if i == r.pickAt && typed != nil {
			out = append(out, typed...)
			continue
		}
		out = append(out, r.pickRow(r.pickRows[r.pickShown[i]], i == r.pickAt))
	}
	if len(r.pickShown) == 0 {
		out = append(out, "  "+r.T.dim("nothing matches"))
	}
	out = append(out, r.rule())
	out = append(out, detail...)
	return append(out, "  "+r.T.hints(r.pickHints), "")
}

// pickLeadLines is the lead under the heading, each of its lines wrapped. On
// a short screen its end gives way to the rules, a row and the key hints, and
// the filter box where there is one.
func (r *Renderer) pickLeadLines(filter bool) []string {
	if r.pickLead == "" {
		return nil
	}
	room := r.rows - 1 - 6 // heading, blank, rule, row, rule, keys
	if filter {
		room -= 2
	}
	var lead []string
	if room >= 1 {
		lead = []string{""} // the first row given up
	}
	room = max(room, 1)
	var lines []string
	for part := range strings.SplitSeq(r.pickLead, "\n") {
		lines = append(lines, r.wrapNote(part, r.width-4)...)
	}
	if len(lines) > room {
		lines = lines[:room]
		lines[room-1] = clip(lines[room-1]+" …", max(r.width-4, 1))
	}
	for i, l := range lines {
		lines[i] = "  " + r.T.bold(l)
	}
	return append(lead, lines...)
}

// ownRows is the highlighted own row: its title, and the text typed in it
// wrapped under its first column, in at most limit rows around the cursor.
// Clipped to one row, a long answer was typed blind past the screen's edge.
func (r *Renderer) ownRows(title string, limit int) []string {
	return r.typedRows("▸ "+title+": ", r.T.magenta("▸ ")+r.T.bold(title+": "), r.promptText, r.promptCursor, limit)
}

// On a short screen the help yields room to the filter, a selectable row
// and the key hints, so even the longest setting description cannot hide them.
func (r *Renderer) pickHelpLines(used int) []string {
	room := r.rows - 1 - used - 7
	if r.pickHelp == "" || room <= 0 {
		return nil
	}
	lines := wrapWords(r.pickHelp, max(r.width-4, 1))
	if len(lines) > room {
		lines = lines[:room]
		lines[room-1] = clip(lines[room-1]+" …", max(r.width-4, 1))
	}
	for i, line := range lines {
		lines[i] = "  " + r.T.dim(line)
	}
	return lines
}

// pickDetailLines is the highlighted row's full title and note, wrapped,
// followed by the rule that closes them, shown only when the row was clipped:
// on a narrow terminal there was no other way to read it. It takes at most a
// third of the screen, so rows of the list stay in view.
func (r *Renderer) pickDetailLines() []string {
	if r.pickAt < 0 || r.pickAt >= len(r.pickShown) {
		return nil
	}
	c := r.pickRows[r.pickShown[r.pickAt]]
	if c.own || !pickRowClipped(c, r.width) {
		return nil
	}
	w := max(r.width-4, 1)
	var lines []string
	for _, l := range wrapWords(c.Title, w) {
		lines = append(lines, "  "+l)
	}
	for _, l := range wrapWords(c.Note, w) {
		lines = append(lines, "  "+r.T.gray(l))
	}
	if limit := max(r.rows/3, 2); len(lines) > limit {
		lines = append(lines[:limit-1], "  "+r.T.dim("…"))
	}
	return append(lines, r.rule())
}

// pickRowClipped tells whether pickRow cut c's title or note to fit width:
// the four-column prefix, the title, and "  " + the note when there is one,
// within width-1 columns.
func pickRowClipped(c Choice, width int) bool {
	need := 4 + dispWidth(c.Title)
	if c.Note != "" {
		need += 2 + dispWidth(c.Note)
	}
	return need > width-1
}

func (r *Renderer) pickBodyLines(used int) []string {
	if len(r.pickBody) == 0 {
		return nil
	}
	var wrapped []string
	w := max(r.width-4, 20)
	for _, line := range r.pickBody {
		if line == "" {
			wrapped = append(wrapped, "")
			continue
		}
		for _, l := range r.wrapNote(line, w) {
			wrapped = append(wrapped, "  "+l)
		}
	}
	// Reserve room for rules, hints and the action rows below the preview.
	keep := max(r.rows-1-used-min(len(r.pickShown), 5)-5, 1)
	if len(wrapped) > keep {
		wrapped = append(wrapped[:keep-1], "  "+r.T.dim("…"))
	}
	return append([]string{""}, wrapped...)
}

// pickRow is one row, highlighted when at. The own row shows the text typed
// in it; highlighted, it is ownRows'.
func (r *Renderer) pickRow(c Choice, at bool) string {
	if c.own && r.promptText != "" {
		return "    " + c.Title + ": " + r.promptText
	}
	prefix := "    "
	if at {
		prefix = "  " + r.T.magenta("▸ ")
	}
	avail := r.width - 1
	if c.Note == "" {
		title := c.Title
		if avail > 4 {
			title = clip(title, avail-4)
		}
		if at {
			title = r.T.bold(title)
		}
		return prefix + title
	}
	return r.pickRowWithNote(prefix, c.Title, c.Note, at, avail)
}

// pickRowWithNote lays out prefix + title + "  " + note within avail columns
// (width-1, region's safe column limit) so status badges like "· stopped" stay
// intact. When no title column remains, the title is omitted; when the full
// note cannot fit, its trailing status segment ("· …") is prioritized.
func (r *Renderer) pickRowWithNote(prefix, title, note string, at bool, avail int) string {
	if avail > 4 {
		room := avail - 4
		if budget := room - 2 - dispWidth(note); budget > 0 {
			title = clip(title, budget)
		} else {
			return prefix + r.T.gray(fitPickNote(note, room))
		}
	}
	if at {
		title = r.T.bold(title)
	}
	return prefix + title + "  " + r.T.gray(note)
}

// fitPickNote fits note into room columns when the title has been dropped,
// prioritizing the trailing "· <status>" segment when the full note overflows.
func fitPickNote(note string, room int) string {
	if dispWidth(note) <= room {
		return note
	}
	if i := strings.LastIndex(note, " · "); i >= 0 {
		status := strings.TrimSpace(note[i:])
		if dispWidth(status) <= room {
			return status
		}
		return clip(status, room)
	}
	return clip(note, room)
}
