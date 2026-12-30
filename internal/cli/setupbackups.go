package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// backupsDraft is what setup collected about model_fallback.
type backupsDraft struct {
	// asked says that the step was shown; entries are the answer, none for no
	// fallback, and names the same for the screen.
	asked   bool
	entries []string
	names   []string
	// commands names the ones whose key is a stored command, which the check
	// before saving runs.
	commands []string
	// changed is set when entries differ from config.yaml's: only then is
	// anything written.
	changed   bool
	overrides []config.Override
	// note says why the step was not shown, or what a model that takes no
	// backups leaves to do.
	note string
	from config.Backups
}

// runBackups is swapped out by tests: the step reads the process's terminal.
var runBackups = setup.RunBackups

// collectBackups asks for the backups of the model just picked, starting from
// d's when the review sent the reader back.
func collectBackups(ctx context.Context, d setupDraft) (backupsDraft, bool, error) {
	from, err := config.LoadBackups(config.NewPrimary{Selection: d.model.Selection, Key: d.model.Key})
	if err != nil {
		// The model can still be saved, which may be what repairs it.
		if d.asked.search {
			return backupsDraft{}, true, nil
		}
		return backupsDraft{note: "not asked: the current configuration does not load"}, true, nil
	}
	if !from.Primary || d.asked.search {
		return backupsDraft{note: from.Blocks}, true, nil
	}
	picked := from.Current
	if d.backups.asked {
		picked = from.Picked(d.backups.entries)
	}
	entries, ok, err := runBackups(ctx, backupOptions(from, picked))
	if err != nil || !ok {
		return d.backups, false, err
	}
	b := backupsDraft{asked: true, entries: entries, changed: !from.Unchanged(entries), overrides: from.Overrides(entries), from: from}
	list, _ := from.Read(strings.Join(entries, ","))
	b.names = backupNames(list)
	for _, bk := range list {
		if bk.Command && !slices.Contains(b.commands, bk.Name) {
			b.commands = append(b.commands, bk.Name)
		}
	}
	return b, true, nil
}

// checkNote is what the review says of the check that follows it.
func (b backupsDraft) checkNote() string {
	note := "Saving checks each backup first, for free: its server, key and model."
	if len(b.commands) > 0 {
		note += " This runs the stored command that prints the key of " + strings.Join(b.commands, ", ") + "."
	}
	return note
}

// checkBackups runs doctor's check on the backups about to be saved and prints
// them. A run was otherwise the first to ask one, when the model had failed.
func checkBackups(ctx context.Context, out io.Writer, b backupsDraft) bool {
	fmt.Fprintln(out, styled(out, setup.Dim, "checking the backups…"))
	fmt.Fprintln(out)
	cfg, keyErrs := b.from.Resolve(b.entries)
	checked := agent.CheckFallbacks(ctx, cfg)
	ok, w := true, outWidth(out)
	for _, err := range keyErrs {
		c := agent.Check{Name: "fallback"}
		if err != nil {
			c.Detail = err.Error()
			c.Fix = "make that key readable, or leave this backup out: no run starts while a backup's key cannot be read"
		} else {
			c, checked = checked[0], checked[1:]
		}
		ok = ok && c.OK
		printServiceCheck(out, c, w)
	}
	fmt.Fprintln(out)
	return ok
}

// backupNames is list as setup's screens name it.
func backupNames(list []config.Backup) (names []string) {
	for _, b := range list {
		names = append(names, b.Name+" · "+b.Model)
	}
	return names
}

// backupsText is the backups named in the order they are tried.
func backupsText(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", then ")
}

// backupOptions is the step on the backups picked, with config.yaml's and the
// providers that have a key to add.
func backupOptions(from config.Backups, picked []config.Backup) setup.BackupOptions {
	opts := setup.BackupOptions{Check: from.Check, Note: backupsNote(from)}
	rows := slices.Concat(from.Current, from.Keyless)
	has := func(match func(config.Backup) bool) bool { return slices.ContainsFunc(rows, match) }
	for _, b := range picked {
		same := func(r config.Backup) bool { return r.Provider == b.Provider && strings.EqualFold(r.Model, b.Model) }
		if !has(same) {
			rows = append(rows, b)
		}
		// The row's own spelling: "nvidia" and "nvidia:<its default>" are one.
		opts.Chosen = append(opts.Chosen, rows[slices.IndexFunc(rows, same)].Entry)
	}
	for _, b := range from.Offered {
		if !has(func(r config.Backup) bool { return r.Provider == b.Provider }) {
			rows = append(rows, b)
		}
	}
	for _, b := range rows {
		opts.Rows = append(opts.Rows, setup.Backup{Entry: b.Entry, Provider: b.Provider, Name: b.Name, Model: backupDetail(b), Mark: backupMark(b)})
	}
	for _, p := range from.Providers {
		out := backupProvider(from, p)
		// One whose default model is the primary has no row to choose from.
		out.Add = p.DefaultModel == "" || !has(func(r config.Backup) bool { return r.Provider == p.ID })
		opts.Providers = append(opts.Providers, out)
	}
	return opts
}

// backupProvider is p as the step shows its models: a local server is asked
// for them, once the reader opens them.
func backupProvider(from config.Backups, p config.BackupProvider) setup.BackupProvider {
	out := setup.BackupProvider{ID: p.ID, Name: p.Name, Detail: "pick one of its models", Mark: backupKeyMark(p.Key), Models: p.Models}
	sel := auth.Selection{Provider: p.ID, Transport: p.Transport, BaseURL: p.BaseURL}
	switch p.ID {
	case catalog.Ollama:
		out.Detail, out.Mark = "pick one of its local models", setup.MarkOllama
		out.List = func(ctx context.Context) ([]string, error) {
			// Without a key: one stored for a proxy before Ollama can be a
			// command, and Ollama itself needs none.
			return listModels(ctx, sel, setup.NoKey)
		}
	case catalog.Custom:
		out.Detail = tools.SafeAddress(p.BaseURL)
		out.List = func(ctx context.Context) ([]string, error) {
			key, err := from.KeyFor(p)
			if err != nil {
				return nil, err
			}
			return listModels(ctx, sel, key)
		}
	}
	return out
}

// backupsNote says what of config.yaml's setting is not picked, and why.
func backupsNote(from config.Backups) string {
	var notes []string
	if from.Broken {
		notes = append(notes, "model_fallback in config.yaml has an entry no run accepts, left out here.")
	}
	for _, b := range from.Keyless {
		notes = append(notes, b.Name+" is in model_fallback but will have no stored key, so it is not picked; to keep it, quit and run drsh login --keep-model.")
	}
	if len(notes) > 0 {
		notes = append(notes, "Saving replaces the setting.")
	}
	return strings.Join(notes, " ")
}

func backupDetail(b config.Backup) string {
	if !b.Usable() {
		return b.Model + " · no key stored"
	}
	return b.Model
}

func backupMark(b config.Backup) string {
	switch {
	case !b.Usable():
		return ""
	case b.Key == config.KeyNone:
		return setup.MarkOllama
	}
	return backupKeyMark(b.Key)
}

// backupKeyMark is the mark of a key from source.
func backupKeyMark(source string) string {
	if source == agent.KeyFromLogin {
		return setup.MarkStored
	}
	return setup.MarkEnv
}

// backupsLine is the review's backups and the note beside them.
func backupsLine(b backupsDraft) (text, note string) {
	if !b.changed {
		return backupsText(b.names), "(unchanged)"
	}
	return backupsText(b.names), "→ config.yaml"
}
