package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// NewPrimary is a model picked in setup and not saved yet, which the backups
// are chosen and checked behind. The zero one is the model runs use now.
type NewPrimary struct {
	Selection auth.Selection
	// Key is the one typed with it, "" for none. It is not in auth.json yet.
	Key string
}

// on is c with p as its model.
func (p NewPrimary) on(c Config) Config {
	if p.Selection.Model == "" {
		return c
	}
	c.Provider = p.Selection.Transport
	if c.Provider == catalog.TransportOpenAI {
		c.OpenAIBaseURL, c.OpenAIModel = p.Selection.BaseURL, p.Selection.Model
	}
	if p.Key != "" && p.Selection.Provider == catalog.Custom {
		c.customBase = p.Selection.BaseURL // as keys leaves the store
	}
	return c
}

// inRun is c as a run would have it once p is saved: a variable that names the
// provider, endpoint or model comes before p.
func (p NewPrimary) inRun(c Config) Config {
	picked := p.on(c)
	taken := func(key string, names ...string) bool {
		_, _, ok := takenVariable(os.Getenv, true, key, names...)
		return ok
	}
	if taken("provider") {
		picked.Provider = c.Provider
	}
	if taken("openai_base_url", "OPENAI_BASE_URL", "OPENROUTER_BASE_URL") {
		picked.OpenAIBaseURL = c.OpenAIBaseURL
	}
	if taken("openai_model", "OPENAI_MODEL", "OPENROUTER_MODEL") {
		picked.OpenAIModel = c.OpenAIModel
	}
	return picked
}

// keys is s once p is saved. Each provider has one key, so p's can replace the
// one a backup uses: NVIDIA's entered for a custom endpoint, when another custom
// endpoint is picked.
func (p NewPrimary) keys(s *auth.Store) *auth.Store {
	if p.Key == "" {
		return s
	}
	return s.With(p.Selection.Provider, auth.Credential{Key: p.Key, BaseURL: p.Selection.BaseURL})
}

// Backup is a model_fallback entry as setup lists it.
type Backup struct {
	Entry    string // as config.yaml has it: provider or provider:model
	Provider string // its catalog ID
	Name     string
	Model    string
	Key      string // its source; KeyNone when a run would find no key
	// Command is whether that key is a stored command that prints it. Only
	// Read fills it.
	Command bool
}

// Usable reports whether a run would find b's key, or needs none.
func (b Backup) Usable() bool { return b.Key != KeyNone || b.Provider == catalog.Ollama }

func (b Backup) same(o Backup) bool {
	return b.Provider == o.Provider && strings.EqualFold(b.Model, o.Model)
}

// BackupProvider is a provider that a backup can be picked from.
type BackupProvider struct {
	catalog.Provider
	Key string // its source; KeyNone for an Ollama without one
}

// Backups is what setup's backups step starts from.
type Backups struct {
	// Primary is whether the model takes backups at all: Claude has none.
	Primary bool
	// Current is config.yaml's model_fallback without the primary model and
	// Keyless.
	Current []Backup
	// Keyless is the entries of config.yaml whose key is gone. No run starts
	// with one, so they are no choice to keep.
	Keyless []Backup
	// Broken says that config.yaml names entries no run accepts. They are
	// left out of Current.
	Broken bool
	// Offered is the providers with a key and a default model, for the caller
	// to add to Current.
	Offered []Backup
	// Providers is every provider a backup can be picked from: those a run
	// would find a key for, and Ollama. The custom endpoint has its address.
	Providers []BackupProvider
	// Blocks says what makes a run on Claude refuse to start once the model
	// is saved, "" for nothing.
	Blocks string

	cfg     Config // with primary as its model
	inRun   Config // with the model a run would use
	saved   Config // with the one it would use without the environment's
	store   *auth.Store
	ps      []catalog.Provider
	primary NewPrimary
	file    string // config.yaml's setting as one list
}

// LoadBackups reads the backups config.yaml has and those that could be added
// behind p. It runs no key's command and asks nothing of the network.
func LoadBackups(p NewPrimary) (Backups, error) {
	cfg, err := load(noFallbacks)
	if err != nil {
		return Backups{}, err
	}
	v, err := readConfigYAML(Dirs())
	if err != nil {
		return Backups{}, err
	}
	store, sel, err := loadLogin()
	if err != nil {
		return Backups{}, err
	}
	file := strings.TrimSpace(v.GetString("model_fallback"))
	if file == "" {
		// A YAML list reads as no string.
		file = strings.Join(v.GetStringSlice("model_fallback"), ",")
	}
	b := Backups{cfg: p.on(cfg), inRun: p.inRun(cfg), store: p.keys(store), primary: p, file: parseModelFallbackRaw(file)}
	b.ps = b.cfg.backupProviders()
	b.Primary = b.cfg.Provider == catalog.TransportOpenAI
	if !b.Primary {
		b.Blocks = b.blocks()
		return b, nil
	}
	b.saved = b.cfg
	if p.Selection.Model == "" {
		s := savedFor(sel, "openai")
		b.saved.OpenAIModel = cmp.Or(s.Model, strings.TrimSpace(v.GetString("openai_model")), DefaultModel)
		b.saved.OpenAIBaseURL = cmp.Or(s.BaseURL, strings.TrimSpace(v.GetString("openai_base_url")), "https://openrouter.ai/api/v1")
	}
	b.readFile()
	b.offer()
	return b, nil
}

// readFile fills in the backups config.yaml has.
func (b *Backups) readFile() {
	list, broken := b.Read(b.file)
	b.Broken = broken
	for _, s := range list {
		if s.Usable() {
			b.Current = append(b.Current, s)
		} else {
			b.Keyless = append(b.Keyless, s)
		}
	}
}

// offer fills in the providers that could be added.
func (b *Backups) offer() {
	for _, p := range b.ps {
		if p.Transport != catalog.TransportOpenAI {
			continue
		}
		if key := b.keySource(p); key != KeyNone || p.ID == catalog.Ollama {
			b.Providers = append(b.Providers, BackupProvider{Provider: p, Key: key})
		}
		if p.DefaultModel == "" || b.cfg.isPrimary(p, p.DefaultModel) {
			continue // the model just picked is not offered behind itself
		}
		if list, _ := b.Read(p.ID); len(list) == 1 && list[0].Usable() {
			b.Offered = append(b.Offered, list[0])
		}
	}
}

// blocks is Backups.Blocks for a primary on Claude.
func (b Backups) blocks() string {
	if b.cfg.ModelFallback == "" {
		if s := b.cfg.phaseSettings; len(s) > 0 {
			return "Runs on Claude refuse to start while models." + s[0].phase + " is set: unset every models.<phase>"
		}
		return ""
	}
	const off = "drsh setup model --fallback off"
	name, _, ok := takenVariable(os.Getenv, false, "model_fallback")
	switch {
	case !ok:
		return "Runs on Claude refuse to start until model_fallback is off: " + off
	case b.file == "":
		return "Runs on Claude refuse to start while " + name + " is set in " + envSource(name) + ": unset it"
	}
	return "Runs on Claude refuse to start until model_fallback is off: unset " + name + ", set in " + envSource(name) + ", then run " + off
}

// isPrimary reports whether model on p is the one a run on c tries first.
func (c Config) isPrimary(p catalog.Provider, model string) bool {
	return auth.SameEndpoint(p.BaseURL, c.OpenAIBaseURL) && strings.EqualFold(model, c.OpenAIModel)
}

// Read is the backups list names, in order, without the primary model and
// repeats. Where a variable puts another model before the saved one, some run
// tries either as a backup: neither is left out then, or clearing it would
// look like no change and leave it in config.yaml.
// broken says that it has entries no run accepts, which are left out.
func (b Backups) Read(list string) (out []Backup, broken bool) {
	n := 0 // the entries before g
	for _, g := range groupFallbacks(b.ps, list) {
		p, model, bad := readFallbackEntry(b.ps, g[0], n+1, g.hidesFirst())
		n += len(g)
		if bad != nil || len(g) > 1 || g.address() {
			broken = true
			continue
		}
		key := b.keyOrigin(p)
		bk := Backup{Entry: g[0], Provider: p.ID, Name: p.Name, Model: tools.SafeModel(model), Key: key.Source, Command: key.Command}
		primary := b.saved.isPrimary(p, model) && b.inRun.isPrimary(p, model)
		if !primary && !slices.ContainsFunc(out, bk.same) {
			out = append(out, bk)
		}
	}
	return out, broken
}

// Picked is the backups entries name without the ones that Check refuses:
// picked behind another model, one can be the new model, or have lost its key to
// the one typed with it.
func (b Backups) Picked(entries []string) []Backup {
	list, _ := b.Read(strings.Join(entries, ","))
	return slices.DeleteFunc(list, func(bk Backup) bool { return !bk.Usable() || b.ownBackup(bk) })
}

// ownBackup reports whether bk is the model just picked and not in config.yaml:
// there it can be a backup behind a variable's model, but it is no new one.
func (b Backups) ownBackup(bk Backup) bool {
	p, _ := catalog.Find(b.ps, bk.Provider)
	return b.cfg.isPrimary(p, bk.Model) && !slices.ContainsFunc(b.Current, bk.same)
}

func (b Backups) keyOrigin(p catalog.Provider) KeyOrigin {
	return b.cfg.keyOriginAt(b.store, p.BaseURL, p.ID, "openai", "openai_api_key")
}

func (b Backups) keySource(p catalog.Provider) string { return b.keyOrigin(p).Source }

// Resolve is the settings to check entries with, as a run would call them once
// the model just picked is saved. keyErrs has one element for each backup in
// their order: why its key cannot be read, or nil for one in ModelFallbacks. A
// stored command that prints a key is run.
func (b Backups) Resolve(entries []string) (cfg agent.Config, keyErrs []error) {
	cfg = b.cfg.Config
	cfg.ModelFallbacks = nil
	list, _ := b.Read(strings.Join(entries, ","))
	for _, bk := range list {
		// From the entry: bk.Model is what a screen may show of it.
		p, model, _ := readFallbackEntry(b.ps, bk.Entry, 1, false)
		key, err := fallbackAPIKey(&b.cfg, b.store, p, model, false)
		if err == nil {
			cfg.ModelFallbacks = append(cfg.ModelFallbacks, agent.ModelFallback{Provider: p.ID, BaseURL: p.BaseURL, APIKey: key, Model: model})
		} else {
			err = fmt.Errorf("%s: %w", p.ID, err)
		}
		keyErrs = append(keyErrs, err)
	}
	return cfg, keyErrs
}

// KeyFor is the key a run would send p's server once the model just picked is
// saved. A stored command that prints it is run.
func (b Backups) KeyFor(p BackupProvider) (string, error) {
	return fallbackAPIKey(&b.cfg, b.store, p.Provider, "", false)
}

// ForgetKeys has the next Resolve run the stored key commands of entries again,
// and no other key's.
func (b Backups) ForgetKeys(entries []string) {
	list, _ := b.Read(strings.Join(entries, ","))
	for _, bk := range list {
		p, _ := catalog.Find(b.ps, bk.Provider)
		if c, _, ok := b.store.CredentialFor(p.BaseURL, p.ID); ok {
			auth.ForgetCommand(c.Key)
		}
	}
}

// Unchanged reports whether entries are the backups config.yaml has already,
// all of them ones a run accepts.
func (b Backups) Unchanged(entries []string) bool {
	list, _ := b.Read(strings.Join(entries, ","))
	return !b.Broken && len(b.Keyless) == 0 && slices.EqualFunc(list, b.Current, Backup.same)
}

// Check says why entries cannot be saved, or nil.
func (b Backups) Check(entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	list := strings.Join(entries, ",")
	if err := b.cfg.checkModelFallback(list, b.primary); err != nil {
		// There is no flag to name on a screen.
		return errors.New(strings.TrimLeft(strings.TrimPrefix(err.Error(), "--fallback"), ": "))
	}
	if got, _ := b.Read(list); len(got) == 0 || slices.ContainsFunc(got, b.ownBackup) {
		return errors.New("that is the model runs use first; pick another")
	}
	return nil
}

// Draft is entries, none for off, checked and ready to be saved.
func (b Backups) Draft(entries []string) (ModelFallbackDraft, error) {
	if err := b.Check(entries); err != nil {
		return ModelFallbackDraft{}, err
	}
	return draftModelFallback(settingOf(entries), b.primary)
}

// Overrides is the variable that hides entries from a run once saved, if any.
func (b Backups) Overrides(entries []string) []Override {
	return b.inRun.modelFallbackOverrides(settingOf(entries))
}

func settingOf(entries []string) string {
	if len(entries) == 0 {
		return "off"
	}
	return strings.Join(entries, ",")
}

// SavedSetup is what a run uses once setup has saved.
type SavedSetup struct {
	agent.Setup
	// Keyed is whether the model has the key it needs.
	Keyed bool
	// Backups is the model_fallback a run reads, the environment's before
	// config.yaml's, in the order they are tried and without their Entry.
	// Only DescribeSetup fills it.
	Backups []Backup
}

// DescribeSetup is the saved settings as a run reads them, without running a
// stored key's command.
func DescribeSetup() (s SavedSetup, err error) {
	c, err := LoadSettings()
	if err != nil {
		return s, err
	}
	store, sel, err := loadLogin()
	if err != nil {
		return s, err
	}
	for _, o := range c.serviceKeyOrigins(store) {
		for _, slot := range c.serviceSlots() {
			if slot.name == o.Name && *slot.dst == "" && o.Source != KeyNone {
				// Only to be described: without one the service reads as unusable.
				*slot.dst = "stored"
			}
		}
	}
	ps := catalog.Cached(catalog.CacheDir())
	for _, fb := range c.ModelFallbacks {
		p, _ := catalog.Find(ps, fb.Provider)
		b := Backup{Provider: fb.Provider, Name: p.Name, Model: tools.SafeModel(fb.Model),
			Key: c.keyOriginAt(store, fb.BaseURL, fb.Provider, "openai", "openai_api_key").Source}
		if !b.Usable() {
			return s, fmt.Errorf("model_fallback: %s has no stored API key", fb.Provider)
		}
		s.Backups = append(s.Backups, b)
	}
	s.Keyed = c.Provider == catalog.TransportClaude || c.modelKeyOrigin(store, sel).Source != KeyNone ||
		sel.Provider == catalogOllama && auth.SameEndpoint(sel.BaseURL, c.OpenAIBaseURL)
	s.Setup = c.Describe()
	return s, nil
}
