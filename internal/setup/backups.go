package setup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/juanhuttemann/deep-research/internal/catalog"
)

// Backup is a row of the backups step: a provider, or one of its models, that
// a run can try when the model's provider fails.
type Backup struct {
	Entry    string // what is saved for it: provider or provider:model
	Provider string // the ID of its BackupProvider
	Name     string
	Model    string
	Mark     string // where its key comes from
}

// BackupProvider is a provider whose models can be backups.
type BackupProvider struct {
	ID, Name string
	// Detail and Mark are for its Add row.
	Detail, Mark string
	// Add gives it a row that adds one of its models: it has no default one,
	// or no other row.
	Add bool
	// Models is what the catalog has for it, and List asks its server
	// instead, nil for a provider that is not asked.
	Models []catalog.Model
	List   func(ctx context.Context) ([]string, error)
}

// BackupOptions configure the step that picks model_fallback.
type BackupOptions struct {
	Rows      []Backup
	Providers []BackupProvider
	// Chosen is the entries of Rows picked when the step opens, in the order
	// they are tried.
	Chosen []string
	// Note is said above the list, "" for nothing.
	Note string
	// Check says why entries cannot be used, or nil. It asks nothing of the
	// network.
	Check func(entries []string) error
}

type bkStep int

const (
	bkList   bkStep = iota // the backups
	bkLoad                 // listing a server's models
	bkModels               // a provider's models
	bkTyped                // a model ID the catalog does not list
	bkDone
)

// The rows that are no backup: no provider is called noBackup, or begins with
// addRow.
const (
	noBackup = "\x1fnone"
	addRow   = "\x1f+"
)

// BackupsModel is the Bubble Tea model of the backups step. Exported for
// tests that drive it with key messages; callers use RunBackups.
type BackupsModel struct {
	opts   BackupOptions
	st     styles
	step   bkStep
	chosen []string
	list   list
	err    error
	quit   bool
	width  int // the terminal's, 0 until it is known

	provider BackupProvider // whose models are shown
	row      string         // the row they were opened from
	input    textinput.Model
	asked    int // the requests for a server's models so far
}

// NewBackups returns the step on its first picked backup, or on "no fallback".
func NewBackups(opts BackupOptions) BackupsModel {
	opts.Rows = slices.Clone(opts.Rows)
	if opts.Check == nil {
		opts.Check = func([]string) error { return nil }
	}
	m := BackupsModel{opts: opts, st: newStyles(), chosen: slices.Clone(opts.Chosen)}
	at := noBackup
	if len(m.chosen) > 0 {
		at = m.chosen[0]
	}
	return m.listStep(at)
}

// Result is the picked entries in order, none for no fallback; ok is false
// when the user quit.
func (m BackupsModel) Result() (entries []string, ok bool) {
	return m.chosen, m.step == bkDone && !m.quit
}

// listStep draws the providers as they are picked now, on the row with id.
func (m BackupsModel) listStep(id string) BackupsModel {
	m.step = bkList
	none := "[ ]"
	if len(m.chosen) == 0 {
		none = "[x]"
	}
	items := []item{{id: noBackup, title: none + " no fallback", detail: "a run stops when the model's provider fails"}}
	for _, r := range m.opts.Rows {
		box := "[ ]"
		if i := slices.Index(m.chosen, r.Entry); i >= 0 {
			box = fmt.Sprintf("[%d]", i+1)
		}
		items = append(items, item{id: r.Entry, title: box + " " + r.Name, detail: r.Model, mark: r.Mark})
	}
	for _, p := range m.opts.Providers {
		if p.Add {
			items = append(items, item{id: addRow + p.ID, title: "[+] " + p.Name + "…", detail: p.Detail, mark: p.Mark})
		}
	}
	m.list = newList(items, "", false)
	m.list.fixed = true
	m.list.selectID(id)
	return m
}

// Init implements tea.Model.
func (m BackupsModel) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m BackupsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case modelsMsg:
		if m.step != bkLoad || msg.asked != m.asked { // Esc went back before it came
			return m, nil
		}
		return m.gotModels(msg), nil
	case tea.KeyPressMsg:
		switch key := msg.String(); {
		case key == "esc" && m.step == bkTyped:
			return m.catalogStep(), nil
		case key == "esc" && m.step != bkList:
			m.err = nil
			return m.listStep(m.row), nil
		case key == "ctrl+c" || key == "esc":
			m.quit = true
			return m, tea.Quit
		}
	}
	switch m.step {
	case bkList:
		return m.updateList(msg)
	case bkModels:
		return m.updateModels(msg)
	case bkTyped:
		return m.updateTyped(msg)
	}
	return m, nil
}

func (m BackupsModel) updateList(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "space":
		m.err = nil
		it, _ := m.list.selected()
		return m.toggle(it.id)
	case "m":
		m.err = nil
		it, _ := m.list.selected()
		return m.openModels(it.id)
	case "enter":
		if m.err = m.opts.Check(m.chosen); m.err != nil {
			return m, nil
		}
		m.step = bkDone
		return m, tea.Quit
	}
	m.list, _ = m.list.update(msg)
	return m, nil
}

// toggle adds the row with id after the backups picked before it, or takes it
// out.
func (m BackupsModel) toggle(id string) (tea.Model, tea.Cmd) {
	switch i := slices.Index(m.chosen, id); {
	case id == noBackup:
		m.chosen = nil
	case strings.HasPrefix(id, addRow):
		return m.openModels(id)
	case i >= 0:
		m.chosen = slices.Delete(slices.Clone(m.chosen), i, i+1)
	default:
		if m.err = m.opts.Check([]string{id}); m.err != nil {
			return m, nil
		}
		m.chosen = append(slices.Clone(m.chosen), id)
	}
	return m.listStep(id), nil
}

// openModels shows the models of the provider of the row with id.
func (m BackupsModel) openModels(id string) (tea.Model, tea.Cmd) {
	provider, add := strings.CutPrefix(id, addRow)
	if !add {
		i := m.rowAt(id)
		if i < 0 { // "no fallback"
			return m, nil
		}
		// One without a key takes no model either.
		if m.err = m.opts.Check([]string{id}); m.err != nil {
			return m, nil
		}
		provider = m.opts.Rows[i].Provider
	}
	i := slices.IndexFunc(m.opts.Providers, func(p BackupProvider) bool { return p.ID == provider })
	if i < 0 {
		return m, nil
	}
	m.provider, m.row = m.opts.Providers[i], id
	if m.provider.List == nil {
		return m.catalogStep(), nil
	}
	m.step = bkLoad
	m.asked++
	list, asked := m.provider.List, m.asked
	return m, func() tea.Msg {
		ids, err := list(context.Background())
		return modelsMsg{ids: ids, err: err, asked: asked}
	}
}

func (m BackupsModel) rowAt(entry string) int {
	return slices.IndexFunc(m.opts.Rows, func(r Backup) bool { return r.Entry == entry })
}

// catalogStep shows the models the catalog has, on the row's own.
func (m BackupsModel) catalogStep() BackupsModel {
	m.step, m.err = bkModels, nil
	m.list = newList(catalogItems(m.provider.Models, false), "search "+m.provider.Name+"'s models", false)
	return m.onRowModel()
}

func (m BackupsModel) gotModels(msg modelsMsg) BackupsModel {
	m.step, m.err = bkModels, msg.err
	m.list = servedList(msg.ids)
	return m.onRowModel()
}

func (m BackupsModel) onRowModel() BackupsModel {
	if i := m.rowAt(m.row); i >= 0 {
		m.list.selectID(m.opts.Rows[i].Model)
	}
	return m
}

func (m BackupsModel) updateModels(msg tea.Msg) (tea.Model, tea.Cmd) {
	if !enter(msg) {
		var cmd tea.Cmd
		m.list, cmd = m.list.update(msg)
		return m, cmd
	}
	it, ok := m.list.selected()
	switch {
	case !ok:
		return m, nil
	case it.id == otherModel:
		m.step, m.err, m.input = bkTyped, nil, newInput()
		m.input.Prompt, m.input.Placeholder = "model ID: ", "as the provider names it"
		m.input.SetWidth(inputWidth)
		return m, m.input.Focus()
	}
	return m.modelPicked(it.id), nil
}

func (m BackupsModel) updateTyped(msg tea.Msg) (tea.Model, tea.Cmd) {
	if !enter(msg) {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	if v := strings.TrimSpace(m.input.Value()); v != "" {
		return m.modelPicked(v), nil
	}
	return m, nil
}

// modelPicked puts the provider's model id on the row its models were opened
// from, or on a new one. A picked row keeps its place in the order.
func (m BackupsModel) modelPicked(id string) BackupsModel {
	entry := m.provider.ID + ":" + id
	m.err = m.opts.Check([]string{entry})
	if strings.Contains(id, ",") {
		// The setting is a comma-separated list: it would add another entry.
		m.err = errors.New("a model ID has no comma")
	}
	if m.err != nil {
		return m
	}
	same := slices.IndexFunc(m.opts.Rows, func(r Backup) bool {
		return r.Provider == m.provider.ID && strings.EqualFold(r.Model, id)
	})
	at := m.rowAt(m.row)
	b := Backup{Entry: entry, Provider: m.provider.ID, Name: m.provider.Name, Model: id, Mark: m.provider.Mark}
	switch {
	case same >= 0: // the row that has the model already
		entry = m.opts.Rows[same].Entry
	case at >= 0:
		m.opts.Rows = slices.Clone(m.opts.Rows)
		m.opts.Rows[at] = b
	default:
		m.opts.Rows = append(slices.Clone(m.opts.Rows), b)
	}
	m.chosen = choose(m.chosen, m.row, entry)
	return m.listStep(entry)
}

// choose is chosen with entry in place of old. When old is not in it, entry
// keeps the place it has, or comes last.
func choose(chosen []string, old, entry string) []string {
	if !slices.Contains(chosen, old) {
		if slices.Contains(chosen, entry) {
			return chosen
		}
		return append(slices.Clone(chosen), entry)
	}
	var out []string
	for _, c := range chosen {
		switch c {
		case old:
			out = append(out, entry)
		case entry: // now in old's place
		default:
			out = append(out, c)
		}
	}
	return out
}

// View implements tea.Model.
func (m BackupsModel) View() tea.View {
	if m.step == bkDone || m.quit {
		return tea.NewView("")
	}
	title, about, help := "when that model fails",
		"Providers to try, in order, when the model's own fails. One is listed once its key is stored: drsh login --keep-model. Optional.",
		"↑/↓ move · space add or remove · m choose model · enter confirm · esc quit"
	if m.step != bkList {
		title, about, help = m.provider.Name+" as a backup · choose a model", "", "type to search · ↑/↓ move · enter select · esc back"
	}
	var b strings.Builder
	line := func(s string, style func(...string) string) {
		if s != "" {
			b.WriteString(style(Fit(s, m.width, 0)) + "\n")
		}
	}
	line("deep-research · "+title, m.st.title.Render)
	line(about, m.st.dim.Render)
	if m.step == bkList {
		line(m.opts.Note, m.st.err.Render)
	}
	b.WriteString("\n")
	switch m.step {
	case bkLoad:
		line("listing "+m.provider.Name+"'s models…", m.st.dim.Render)
		help = "esc back"
	case bkTyped:
		b.WriteString(m.input.View() + "\n")
		help = "enter confirm · esc back"
	default:
		b.WriteString(m.list.view(m.st, m.width))
	}
	if m.err != nil {
		b.WriteString("\n")
		line(m.err.Error(), m.st.err.Render)
	}
	b.WriteString("\n")
	line(help, m.st.dim.Render)
	return tea.NewView(b.String())
}

// RunBackups shows the backups step on the terminal and returns the picked
// entries; ok is false when the user quit.
func RunBackups(ctx context.Context, opts BackupOptions) (entries []string, ok bool, err error) {
	final, err := tea.NewProgram(NewBackups(opts), tea.WithContext(ctx)).Run()
	if err != nil {
		return nil, false, err
	}
	entries, ok = final.(BackupsModel).Result()
	return entries, ok, nil
}
