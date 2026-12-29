package ui

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// pickScreen drives a picker with keys on a rows×cols renderer and returns
// the terminal as it shows the last frame.
func pickScreen(t *testing.T, rows, cols int, sp pickSpec, keys string) *screen {
	t.Helper()
	var buf bytes.Buffer
	r := liveRenderer(&buf, rows, cols)
	r.T.Enabled = false
	pickWith(NewByteReader([]byte(keys)), r, sp)
	scr := newScreen(rows, cols)
	scr.write(buf.String())
	return scr
}

func TestSettingPickerHelpWraps(t *testing.T) {
	for _, set := range Settings(RunSettings{}) {
		t.Run(set.Key, func(t *testing.T) {
			var buf bytes.Buffer
			r := liveRenderer(&buf, 23, 40) // a 24-row inline terminal
			r.T.Enabled = false
			var rows []Choice
			for _, o := range set.Opts {
				rows = append(rows, Choice{Title: o.Label, Note: o.Note})
			}
			got := pickOptions(NewByteReader([]byte("\r")), r, PickOptions{
				Title: strings.ToUpper(set.Label), Label: set.Label, Help: set.Help, Rows: rows,
			})
			scr := newScreen(23, 40)
			scr.write(buf.String())
			if !shows(scr, set.Help) {
				t.Errorf("full setting help is missing:\n%s", dump(scr))
			}
			if !got.OK || got.Row != 0 || scr.rowOf("▸ ") == 0 || scr.rowOf("[enter] open") == 0 {
				t.Errorf("picker controls or selection lost: %+v\n%s", got, dump(scr))
			}
		})
	}
}

func TestSettingPickerHelpLeavesRoomOnShortScreen(t *testing.T) {
	sp := pickSpec{title: "DEPTH", label: "depth", help: modeHelp(), rows: []Choice{{Title: "quick"}, {Title: "deep"}}}
	scr := pickScreen(t, 12, 40, sp, "\x1b[B")
	for _, want := range []string{"How wide and deep", "…", "▸ deep", "[enter] open"} {
		if !shows(scr, want) {
			t.Errorf("missing %q on short screen:\n%s", want, dump(scr))
		}
	}
}

// longHosts is twenty site rows too wide for a 40-column terminal.
func longHosts() []Choice {
	var rows []Choice
	for i := range 20 {
		rows = append(rows, Choice{Title: fmt.Sprintf("cloudformation-fips.ap-southeast-%d.amazonaws.com", i+1)})
	}
	return rows
}

// shows tells whether text is on screen, read across wrapped rows: words
// wrap at a space, a word wider than the row mid-word.
func shows(s *screen, text string) bool {
	var rows []string
	for _, row := range s.cell {
		rows = append(rows, strings.TrimSpace(string(row)))
	}
	return strings.Contains(strings.Join(rows, ""), text) || strings.Contains(strings.Join(rows, " "), text)
}

// A clipped row could not be read in full on a narrow terminal: the
// highlighted one now shows whole under the list, the key hints still on
// screen.
func TestPickDetailShowsClippedRowInFull(t *testing.T) {
	sp := pickSpec{title: "SITES", label: "site", rows: longHosts()}
	scr := pickScreen(t, 24, 40, sp, strings.Repeat("\x1b[B", 19))
	want := "cloudformation-fips.ap-southeast-20.amazonaws.com"
	if !shows(scr, want) {
		t.Fatalf("the highlighted row's full text is not on screen:\n%s", dump(scr))
	}
	if scr.rowOf("▸ cloudformation-fips") == 0 {
		t.Errorf("the highlighted row is not in view:\n%s", dump(scr))
	}
	if scr.rowOf("[enter] open") == 0 {
		t.Errorf("the key hints fell off the screen:\n%s", dump(scr))
	}
	if strings.Contains(dumpPlain(scr), "southeast-19.amazonaws.com") {
		t.Errorf("a row that is not highlighted shows in full:\n%s", dump(scr))
	}
}

// The detail area carries the note too, gray on its own lines, when the
// note took the title's place in the row.
func TestPickDetailShowsTitleAndNote(t *testing.T) {
	rows := []Choice{{Title: "how tides follow the moon around the bay", Note: "3d ago · stopped"}}
	sp := pickSpec{title: "RESUME", label: "resume", rows: rows}
	scr := pickScreen(t, 24, 40, sp, "")
	for _, want := range []string{"how tides follow the moon around the bay", "3d ago · stopped"} {
		if !shows(scr, want) {
			t.Errorf("detail lacks %q:\n%s", want, dump(scr))
		}
	}
}

// Rows that fit draw no detail area: the frame is as it was.
func TestPickDetailAbsentWhenRowsFit(t *testing.T) {
	var buf bytes.Buffer
	r := liveRenderer(&buf, 24, 100)
	r.T.Enabled = false
	sp := pickSpec{title: "SITES", label: "site", rows: longHosts()}
	r.RenderPick(sp, "", 0, pickRows(sp.rows, ""), 3)
	lines := r.pickLines()
	rules := 0
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "──") {
			rules++
		}
	}
	if rules != 3 {
		t.Errorf("frame has %d rules, want 3 (no detail area):\n%s", rules, strings.Join(lines, "\n"))
	}
	if r.pickDetailLines() != nil {
		t.Errorf("detail shown for rows that fit: %q", r.pickDetailLines())
	}
}

// A very long row takes at most a third of the screen and ends with "…",
// so rows of the list stay in view; the own row, where typing shows, never
// gets a detail area.
func TestPickDetailCapped(t *testing.T) {
	var buf bytes.Buffer
	r := liveRenderer(&buf, 24, 40)
	r.T.Enabled = false
	long := strings.Repeat("why do sea birds circle before a storm ", 12)
	sp := pickSpec{title: "RESUME", label: "resume", rows: []Choice{{Title: long}, {Title: "Ask", own: true}}}
	r.RenderPick(sp, "", 0, []int{0, 1}, 0)
	d := r.pickDetailLines()
	if len(d) != 24/3+1 || strings.TrimSpace(d[len(d)-2]) != "…" {
		t.Errorf("detail = %d lines ending %q, want %d ending with …", len(d), d[len(d)-2], 24/3+1)
	}
	r.RenderPick(sp, "", 0, []int{0, 1}, 1)
	if r.pickDetailLines() != nil {
		t.Errorf("the own row got a detail area")
	}
}

// The /kb picker's preview counts the detail area, so a long preview and a
// clipped row together still leave the hints on screen.
func TestPickDetailWithBodyKeepsHints(t *testing.T) {
	var body []string
	for i := range 30 {
		body = append(body, fmt.Sprintf("preview line %d of a staged page about lighthouses", i))
	}
	sp := pickSpec{title: "KB", rows: []Choice{{Title: "https://example.org/a/very/long/page/about/lighthouses/and/their/keepers"}, {Title: "Drop"}},
		body: body, noFilter: true}
	scr := pickScreen(t, 24, 40, sp, "")
	if scr.rowOf("[enter] open") == 0 {
		t.Fatalf("the key hints fell off the screen:\n%s", dump(scr))
	}
	if !shows(scr, "lighthouses/and/their/keepers") {
		t.Errorf("the clipped row's full text is not on screen:\n%s", dump(scr))
	}
	if scr.rowOf("Drop") == 0 {
		t.Errorf("the second row is not in view:\n%s", dump(scr))
	}
}

func dumpPlain(s *screen) string {
	var b strings.Builder
	for _, row := range s.cell {
		b.WriteString(string(row))
	}
	return b.String()
}

// A picker reopened after an answer that did not work says why above its
// lead, and has the answer in its row to be corrected.
func TestPickOpensOnTextUnderATwoLineLead(t *testing.T) {
	var buf bytes.Buffer
	r := liveRenderer(&buf, 24, 60)
	r.T.Enabled = false
	got := pickOptions(NewByteReader([]byte("\x7fs\r")), r, PickOptions{
		Title: "KNOWLEDGE BASE", Lead: "nothing mentions \"mosz\"\nSearch saved sources.",
		PromptRow: "search", Text: "mosz", Rows: []Choice{{Title: "Latest run's sources"}},
	})
	scr := newScreen(24, 60)
	scr.write(buf.String())
	if !got.OK || got.Row != -1 || got.Typed != "moss" {
		t.Errorf("got %+v, want the corrected text", got)
	}
	said, lead := scr.rowOf(`nothing mentions "mosz"`), scr.rowOf("Search saved sources.")
	if said == 0 || lead != said+1 || scr.rowOf("▸ search: moss") == 0 {
		t.Errorf("message on row %d, lead on row %d:\n%s", said, lead, dump(scr))
	}
}
