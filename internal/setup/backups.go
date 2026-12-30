package setup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Backup is a row of the backups step: a provider, or one of its models, that
// a run can try when the model's provider fails.
type Backup struct {
	Entry string // what is saved for it: provider or provider:model
	Name  string
	Model string
	Mark  string // where its key comes from
}

// BackupOptions configure the step that picks model_fallback.
type BackupOptions struct {
	Rows []Backup
	// Chosen is the entries of Rows picked when the step opens, in the order
	// they are tried.
	Chosen []string
	// Note is said above the list, "" for nothing.
	Note string
	// Check says why entries cannot be used, or nil. It asks nothing of the
	// network.
	Check func(entries []string) error
	// ListOllama lists the local Ollama's models: Ollama has no default one.
	ListOllama func(ctx context.Context) ([]string, error)
}

type bkStep int

const (
	bkList   bkStep = iota // the providers
	bkLoad                 // listing Ollama's models
	bkOllama               // Ollama's models, or one typed
	bkDone
)

// The rows that are no backup; no provider is called either.
const (
	noBackup  = "\x1fnone"
	ollamaRow = "\x1follama"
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
	items = append(items, item{id: ollamaRow, title: "[+] Ollama…", detail: "pick one of its local models", mark: MarkOllama})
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
		if m.step != bkLoad { // Esc went back before it came
			return m, nil
		}
		return m.gotModels(msg), nil
	case tea.KeyPressMsg:
		switch key := msg.String(); {
		case key == "esc" && m.step != bkList:
			m.err = nil
			return m.listStep(ollamaRow), nil
		case key == "ctrl+c" || key == "esc":
			m.quit = true
			return m, tea.Quit
		}
	}
	switch m.step {
	case bkList:
		return m.updateList(msg)
	case bkOllama:
		return m.updateOllama(msg)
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
	case id == ollamaRow:
		return m.loadOllama()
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

func (m BackupsModel) loadOllama() (tea.Model, tea.Cmd) {
	if m.opts.ListOllama == nil {
		return m.gotModels(modelsMsg{}), nil
	}
	m.step = bkLoad
	list := m.opts.ListOllama
	return m, func() tea.Msg {
		ids, err := list(context.Background())
		return modelsMsg{ids: ids, err: err}
	}
}

func (m BackupsModel) gotModels(msg modelsMsg) BackupsModel {
	items := make([]item, 0, len(msg.ids))
	for _, id := range msg.ids {
		items = append(items, item{id: id, title: id})
	}
	m.step, m.err = bkOllama, msg.err
	m.list = newList(items, "search, or type a model ID", true)
	return m
}

func (m BackupsModel) updateOllama(msg tea.Msg) (tea.Model, tea.Cmd) {
	if !enter(msg) {
		var cmd tea.Cmd
		m.list, cmd = m.list.update(msg)
		return m, cmd
	}
	it, ok := m.list.selected()
	if !ok {
		return m, nil
	}
	entry := "ollama:" + it.id
	m.err = m.opts.Check([]string{entry})
	if strings.Contains(it.id, ",") {
		// The setting is a comma-separated list: it would add another entry.
		m.err = errors.New("a model ID has no comma")
	}
	if m.err != nil {
		return m, nil
	}
	i := slices.IndexFunc(m.opts.Rows, func(r Backup) bool { return strings.EqualFold(r.Entry, entry) })
	if i >= 0 {
		entry = m.opts.Rows[i].Entry
	} else {
		m.opts.Rows = append(slices.Clone(m.opts.Rows), Backup{Entry: entry, Name: "Ollama", Model: it.id, Mark: MarkOllama})
	}
	if !slices.Contains(m.chosen, entry) {
		m.chosen = append(slices.Clone(m.chosen), entry)
	}
	return m.listStep(entry), nil
}

// View implements tea.Model.
func (m BackupsModel) View() tea.View {
	if m.step == bkDone || m.quit {
		return tea.NewView("")
	}
	title, about, help := "when that model fails",
		"Providers to try, in order, when the model's own fails. One is listed once its key is stored: drsh login --keep-model. Optional.",
		"↑/↓ move · space add or remove · enter confirm · esc quit"
	if m.step != bkList {
		title, about, help = "Ollama as a backup · choose a model", "", "type to search · ↑/↓ move · enter select · esc back"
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
	if m.step == bkLoad {
		line("listing Ollama's models…", m.st.dim.Render)
		help = "esc back"
	} else {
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
