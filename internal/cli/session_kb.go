package cli

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// stagedRevisit is a capture staged via /kb to be read again live (--revisit)
// on the next new research run in this interactive session.
type stagedRevisit struct {
	ID, ShortID, URL, Title string
}

// sliceFlag matches pflag.SliceValue without importing pflag directly. A
// list flag is read and put back through it: Set appends to a list given
// before, and String quotes it as "[a,b]", which Set would read back as two
// entries with brackets.
type sliceFlag interface {
	GetSlice() []string
	Replace([]string) error
}

// runPrompt executes a new research question with any staged revisits applied
// to the --revisit flag for that run only, clearing staged revisits once the
// run was launched (see launched).
func (s *session) runPrompt(line string) {
	restore := s.applyRevisitFlag()
	defer restore()
	_ = s.cmd.Flags().Set("prompt", line)
	// The plan's review then says to open an earlier run with /resume.
	ctx := s.cmd.Context()
	s.cmd.SetContext(withSession(ctx))
	res, err := runResearch(s.cmd, s.d, line)
	s.cmd.SetContext(ctx)
	if launched(res, err) {
		s.revisits = nil
	}
	s.after(res, err)
}

// launched reports whether a run went past its brief, finished or not. Its
// staged pages were then read, and its checkpoint keeps them for /resume:
// staged again, a cancelled run's pages rode along on the next, unrelated
// question. The serve page clears its own at the launch too. A brief
// discarded, a stop before planning and a failure (which returns no plan)
// keep them, as nothing was read with them.
func launched(res ui.RunResult, err error) bool {
	return err == nil && res.Plan != nil
}

func (s *session) applyRevisitFlag() func() {
	if len(s.revisits) == 0 {
		return func() {}
	}
	f := s.cmd.Flags().Lookup("revisit")
	before, _ := s.cmd.Flags().GetStringArray("revisit")
	changed := f.Changed
	ids := make([]string, len(s.revisits))
	for i, r := range s.revisits {
		ids[i] = r.ID
	}
	if sf, ok := f.Value.(sliceFlag); ok {
		_ = sf.Replace(ids)
		f.Changed = true
	}
	return func() {
		if sf, ok := f.Value.(sliceFlag); ok {
			_ = sf.Replace(before)
		}
		f.Changed = changed
	}
}

func (s *session) revisitNote() string {
	if len(s.revisits) == 0 {
		return ""
	}
	pages := make([]string, 0, len(s.revisits))
	for _, r := range s.revisits {
		label := tools.DomainOf(r.URL)
		if label == "" {
			label = cmp.Or(r.ShortID, r.ID)
		}
		pages = append(pages, label)
	}
	word := "pages"
	if len(s.revisits) == 1 {
		word = "page"
	}
	return fmt.Sprintf("revisiting %d/%d %s (/kb to manage): %s",
		len(s.revisits), ui.MaxRevisits, word, strings.Join(pages, ", "))
}

func (s *session) kbContext() context.Context {
	if ctx := s.cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *session) isStaged(id string) bool {
	return id != "" && slices.ContainsFunc(s.revisits, func(r stagedRevisit) bool { return r.ID == id })
}

func (s *session) toggleStaged(c *kb.Capture) {
	if idx := slices.IndexFunc(s.revisits, func(r stagedRevisit) bool { return r.ID == c.ID }); idx >= 0 {
		s.revisits = slices.Delete(s.revisits, idx, idx+1)
		return
	}
	if len(s.revisits) >= ui.MaxRevisits {
		s.say(fmt.Sprintf("revisit limit reached (%d/%d); unstage a page first", len(s.revisits), ui.MaxRevisits))
		return
	}
	s.revisits = append(s.revisits, stagedRevisit{
		ID:      c.ID,
		ShortID: c.ShortID,
		URL:     c.URL,
		Title:   cmpPtr(c.Title, c.URL),
	})
}

func (s *session) pick(opts ui.PickOptions) ui.PickResult {
	if s.pickKB != nil {
		return s.pickKB(opts)
	}
	return ui.PickWith(s.cmd.InOrStdin(), s.cmd.OutOrStdout(), s.noColor(), opts)
}

// browseKB handles /kb and /kb <query>: searches the local knowledge base,
// lets the reader inspect a capture's verdicts and saved text, and stage up
// to ui.MaxRevisits captures for the next run. Esc steps back one picker;
// Ctrl-C leaves /kb from any of them, as it stops whatever else it is
// pressed in.
func (s *session) browseKB(query string) {
	reports, _ := s.cmd.Flags().GetString("reports")
	base := webKBBase(reports)
	if query != "" {
		s.kbSearchLoop(base, query)
		return
	}
	for {
		rows := s.stagedChoices()
		lead := "Type a search query and press Enter to search saved sources offline."
		if len(s.revisits) > 0 {
			lead = "Search saved sources, or pick a staged page below to inspect or unstage."
		}
		got := s.pick(ui.PickOptions{
			Title:     "KNOWLEDGE BASE",
			Right:     fmt.Sprintf("staged %d/%d", len(s.revisits), ui.MaxRevisits),
			Lead:      lead,
			PromptRow: "search",
			Rows:      rows,
			Hints:     "[enter] search / open   [↑↓] move   [esc] back",
		})
		if !got.OK || s.browseRow(base, got) {
			return
		}
	}
}

// browseRow acts on a row of bare /kb's picker; stop is true when the
// reader pressed Ctrl-C in a picker it opened.
func (s *session) browseRow(base kb.Base, got ui.PickResult) (stop bool) {
	switch {
	case got.Row < 0:
		return s.kbSearchLoop(base, got.Typed)
	case got.Row == len(s.revisits):
		s.revisits = nil
	case got.Row < len(s.revisits):
		return s.kbInspect(base, s.revisits[got.Row].ID)
	}
	return false
}

func (s *session) stagedChoices() []ui.Choice {
	if len(s.revisits) == 0 {
		return nil
	}
	rows := make([]ui.Choice, 0, len(s.revisits)+1)
	for _, r := range s.revisits {
		note := strings.TrimSpace(strings.Join(nonEmpty(tools.DomainOf(r.URL), cmp.Or(r.ShortID, r.ID), "staged"), " · "))
		rows = append(rows, ui.Choice{Title: "[✓] " + r.Title, Note: note})
	}
	rows = append(rows, ui.Choice{
		Title: fmt.Sprintf("Clear all staged revisits (%d)", len(s.revisits)),
		Note:  "remove all staged pages",
	})
	return rows
}

// kbSearchLoop lists the saved sources for query until the reader goes
// back; stop is true when they pressed Ctrl-C there or in a capture.
func (s *session) kbSearchLoop(base kb.Base, query string) (stop bool) {
	res, err := base.Search(s.kbContext(), query, 25)
	if err != nil {
		s.say("kb search: " + err.Error())
		return false
	}
	if len(res.Results) == 0 {
		s.say(fmt.Sprintf("no saved source in %s mentions %q", res.Root, query))
		return false
	}
	for {
		rows := s.searchResultChoices(res.Results)
		got := s.pick(ui.PickOptions{
			Title: "KNOWLEDGE BASE",
			Right: fmt.Sprintf("staged %d/%d", len(s.revisits), ui.MaxRevisits),
			Lead:  fmt.Sprintf("%d saved source(s) for %q", len(res.Results), query),
			Label: "filter",
			Rows:  rows,
			Hints: "[enter] inspect   [↑↓] move   [esc] back",
		})
		if !got.OK || got.Row < 0 || got.Row >= len(res.Results) {
			return got.Stop
		}
		g := res.Results[got.Row]
		if g.Best.ID == nil {
			s.say("this saved source has no capture ID to inspect")
			continue
		}
		if s.kbInspect(base, *g.Best.ID) {
			return true
		}
	}
}

func (s *session) searchResultChoices(results []kb.Group) []ui.Choice {
	rows := make([]ui.Choice, len(results))
	for i, g := range results {
		h := g.Best
		prefix := "    "
		if h.ID != nil && s.isStaged(*h.ID) {
			prefix = "[✓] "
		}
		title := cmpPtr(h.Title, cmpPtr(h.URL, "(untitled)"))
		short := cmpPtr(h.ShortID, cmpPtr(h.ID, ""))
		extra := ""
		if g.CapturesTotal > 1 {
			extra = fmt.Sprintf("+%d", g.CapturesTotal-1)
		}
		note := strings.Join(nonEmpty(
			tools.DomainOf(cmpPtr(h.URL, "")),
			runDate(h.Run.RunDate),
			compactSourceStatus(h.Cited, h.TextKind),
			short,
			extra,
		), " · ")
		rows[i] = ui.Choice{Title: prefix + ui.OneLine(title), Note: note}
	}
	return rows
}

// kbInspect shows one capture and stages or unstages it; stop is true when
// the reader pressed Ctrl-C there.
func (s *session) kbInspect(base kb.Base, id string) (stop bool) {
	res, err := base.Show(s.kbContext(), id)
	if err != nil {
		s.say("kb show: " + err.Error())
		return false
	}
	c := res.Capture
	actions := s.inspectActions(c.ID)
	got := s.pick(ui.PickOptions{
		Title:    "SAVED CAPTURE",
		Right:    fmt.Sprintf("staged %d/%d", len(s.revisits), ui.MaxRevisits),
		Lead:     ui.OneLine(cmpPtr(c.Title, c.URL)),
		Body:     capturePreviewLines(c),
		Rows:     actions,
		NoFilter: true,
		Hints:    "[enter] select   [↑↓] move   [esc] back",
	})
	if got.OK && got.Row == 0 {
		s.toggleStaged(c)
	}
	return got.Stop
}

func (s *session) inspectActions(id string) []ui.Choice {
	var primary ui.Choice
	switch {
	case s.isStaged(id):
		primary = ui.Choice{Title: "Unstage from revisit", Note: "remove from next run"}
	case len(s.revisits) >= ui.MaxRevisits:
		primary = ui.Choice{Title: fmt.Sprintf("Revisit limit reached (%d/%d)", len(s.revisits), ui.MaxRevisits), Note: "unstage a page first"}
	default:
		primary = ui.Choice{Title: "Stage for revisit", Note: fmt.Sprintf("add to next run (%d/%d)", len(s.revisits), ui.MaxRevisits)}
	}
	return []ui.Choice{primary, {Title: "Back", Note: "return to results"}}
}

func capturePreviewLines(c *kb.Capture) []string {
	lines := []string{
		c.URL,
		fmt.Sprintf("id %s · %s · %s", cmp.Or(c.ShortID, c.ID), runDate(c.Run.RunDate), sourceLine(c.Status, c.Cited, c.TextKind, c.Run)),
		fmt.Sprintf("run: %s (%s)", clip(ui.OneLine(c.Run.Question), 120), c.Run.Path),
	}
	lines = append(lines, previewPassageLines(c)...)
	if c.Text != nil && strings.TrimSpace(*c.Text) != "" {
		lines = append(lines, "", "saved text: "+clip(ui.OneLine(*c.Text), 320))
	} else {
		lines = append(lines, "", "no text saved for this source")
	}
	return lines
}

func previewPassageLines(c *kb.Capture) []string {
	switch {
	case !c.PassagesAvailable:
		return []string{"", "verdicts: this run predates linking fact-check quotes to sources"}
	case len(c.Passages) == 0:
		return []string{"", "verdicts: the fact-check quoted nothing from this source"}
	}
	out := []string{"", fmt.Sprintf("fact-check quotes (%d):", len(c.Passages))}
	for i, p := range c.Passages {
		if i >= 3 {
			out = append(out, fmt.Sprintf("… and %d more quote(s)", len(c.Passages)-i))
			break
		}
		verdict := "unlinked verdict"
		if p.Verdict != nil {
			verdict = fmt.Sprintf("%s %s", p.Verdict.ID, p.Verdict.Status)
		}
		out = append(out, fmt.Sprintf("• [%s] “%s”", verdict, clip(ui.OneLine(p.Quote), 140)))
	}
	return out
}

func compactSourceStatus(cited *bool, kind *string) string {
	var parts []string
	if cited != nil {
		if *cited {
			parts = append(parts, "cited")
		} else {
			parts = append(parts, "retrieved")
		}
	}
	switch {
	case kind == nil:
		parts = append(parts, "no text")
	case *kind == kb.TextPage:
		parts = append(parts, "page")
	case *kind == kb.TextSnippet:
		parts = append(parts, "snippet")
	}
	return strings.Join(parts, " · ")
}

func nonEmpty(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}
