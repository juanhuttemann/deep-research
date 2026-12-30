package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
)

// backupsDraft is what setup collected about model_fallback.
type backupsDraft struct {
	// asked says that the step was shown; entries are the answer, none for no
	// fallback, and names the same for the screen.
	asked   bool
	entries []string
	names   []string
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
	return b, true, nil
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
		opts.Rows = append(opts.Rows, setup.Backup{Entry: b.Entry, Name: b.Name, Model: backupDetail(b), Mark: backupMark(b)})
	}
	opts.ListOllama = func(ctx context.Context) ([]string, error) {
		// Without a key: one stored for a proxy before Ollama can be a
		// command, which this step does not run.
		return listModels(ctx, auth.Selection{Provider: catalog.Ollama, Transport: catalog.TransportOpenAI, BaseURL: catalog.OllamaBaseURL}, setup.NoKey)
	}
	return opts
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
	case b.Key == agent.KeyFromLogin:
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
