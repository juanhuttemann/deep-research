package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// These commands load no config: they are how a machine with none, or with
// a key that no longer works, gets one.

func loginCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "login",
		Short: "pick a provider and model, and store its API key",
		Long: "Pick a provider and model, paste the API key (shown as asterisks) and store it in\n" +
			"auth.json, readable only by you. The stored key wins over OPENAI_API_KEY and\n" +
			"ANTHROPIC_API_KEY, which remain the fallback.\n\n" +
			"Without a terminal: echo \"$KEY\" | drsh login --provider openrouter --model openrouter/free --key-stdin\n" +
			"Ollama needs no key: drsh login --provider ollama --model <id>\n\n" +
			"A key for a model_fallback backup, leaving the model runs use as it is:\n" +
			"echo \"$KEY\" | drsh login --provider nvidia --key-stdin --keep-model",
		Args: cobra.NoArgs,
		RunE: runLogin,
	}
	cmd.Flags().Bool("new-key", false, "ask for the key even when one is stored for the provider")
	cmd.Flags().String("provider", "", "provider ID, for a scripted login (with --model, and --key-stdin to give a key)")
	cmd.Flags().String("model", "", "model ID, for a scripted login; with --keep-model, the provider's default when left out")
	cmd.Flags().String("base-url", "", "endpoint of the custom provider, or of ollama when not on localhost:11434, for a scripted login; refused for any other")
	cmd.Flags().Bool("key-stdin", false, "read the key from stdin instead of asking for it")
	cmd.Flags().Bool("keep-model", false, "store the key only, and keep the model runs use now (for a model_fallback backup)")
	return cmd
}

func modelCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "model",
		Short: "switch to another model, of any provider",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return pickAndSave(cmd, setup.Options{}, save)
		},
	}
}

func logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout [provider|exa|tavily|brave|degoog|firecrawl]",
		Short: "remove a stored API key",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runLogout,
	}
}

func runLogin(cmd *cobra.Command, _ []string) error {
	if p, _ := cmd.Flags().GetString("provider"); p != "" {
		return scriptedLogin(cmd, p)
	}
	newKey, _ := cmd.Flags().GetBool("new-key")
	return pickAndSave(cmd, setup.Options{NewKey: newKey}, loginSaver(cmd))
}

// saver stores what a login chose and says so on out and errOut.
type saver func(out, errOut io.Writer, st loginState, res setup.Result) error

// loginSaver is what login saves with: the key alone under --keep-model.
func loginSaver(cmd *cobra.Command) saver {
	if keepsModel(cmd) {
		return saveKeyOnly
	}
	return save
}

func keepsModel(cmd *cobra.Command) bool {
	keep, _ := cmd.Flags().GetBool("keep-model")
	return keep
}

// loadCatalog is swapped out by tests, which must not reach Catwalk.
var loadCatalog = func(ctx context.Context) []catalog.Provider {
	return catalog.Load(ctx, &http.Client{Transport: tools.Transport(nil)}, catalog.URL, catalog.CacheDir())
}

// loginState is what login reads before showing anything.
type loginState struct {
	dir       string
	store     *auth.Store
	current   auth.Selection
	providers []catalog.Provider
	// env is the run config without login's choice applied to keys: where
	// the environment's keys go (Config.FallbackKey).
	env config.Config
	// loadErr is why env did not load; env is then empty, rather than login
	// and setup refusing to repair the setup.
	loadErr error
	// search is the configuration setup's search and page steps start from and
	// are checked on: env, or what loads without the stored keys when env did
	// not (loadSetupState). searchErr says that nothing did; search is then
	// empty, and those steps start from the defaults.
	search    config.Config
	searchErr error
	// degoog is degoog's keys in the environment and config.yaml, each with
	// the address it belongs to. They are read apart from env; degoogErr says
	// why they could not be.
	degoog    config.DegoogKeys
	degoogErr error
}

func loadLoginState(ctx context.Context) (loginState, error) {
	dir, err := config.AuthDir()
	if err != nil {
		return loginState{}, err
	}
	// Load also reads .env, where most keys live. A config that does not
	// load only means no environment keys are offered. It warns about a
	// readable auth.json, so the store below is loaded without a second one.
	env, loadErr := config.Load()
	warn := io.Writer(nil)
	if loadErr != nil {
		warn = os.Stderr
	}
	store, err := auth.Load(dir, warn)
	if err != nil {
		return loginState{}, err
	}
	current, _, err := auth.LoadSelection(dir)
	if err != nil {
		return loginState{}, err
	}
	providers := loadCatalog(ctx)
	degoog, degoogErr := config.SetupDegoogKeys(store)
	return loginState{dir: dir, store: store, current: current, providers: providers,
		env: env, loadErr: loadErr, search: env, searchErr: loadErr, degoog: degoog, degoogErr: degoogErr}, nil
}

// runPicker is swapped out by tests: the picker reads the process's own
// terminal, not the command's streams.
var runPicker = setup.Run

// pickAndSave runs the picker and saves what it returns with store.
func pickAndSave(cmd *cobra.Command, opts setup.Options, store saver) error {
	return pickAndSaveTo(cmd, cmd.OutOrStdout(), cmd.ErrOrStderr(), opts, store)
}

// pickAndSaveTo is pickAndSave saying what was saved to out and errOut.
func pickAndSaveTo(cmd *cobra.Command, out, errOut io.Writer, opts setup.Options, store saver) error {
	if !isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout()) {
		script := " echo \"$KEY\" | drsh login --provider <id> --model <id> --key-stdin"
		if keepsModel(cmd) {
			script += " --keep-model"
		}
		return errors.New("the picker needs a terminal; script it with:" + script)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := loadLoginState(ctx)
	if err != nil {
		return err
	}
	opts.Providers, opts.Current = st.providers, st.current
	opts.StoredEndpoint = func(id string) (string, bool) {
		c, ok := st.store.Get(id)
		return c.BaseURL, ok
	}
	opts.EnvEndpoint = func(transport string) (string, bool) {
		base, key := st.env.FallbackKey(transport)
		return base, key != ""
	}
	opts.Check = func(ctx context.Context, sel auth.Selection, key string) (string, error) {
		return checkSelection(ctx, st, sel, key)
	}
	opts.ListModels = modelLister(st)
	res, ok, err := runPicker(ctx, opts)
	if err != nil || !ok {
		return err
	}
	return store(out, errOut, st, res)
}

// isTerminal reports whether v is a terminal; a command's streams are
// buffers in tests, and pipes in scripts.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// checkSelection makes doctor's model check for sel, free requests with
// the new key, or the one a run would use — stored, else the environment's
// when it is for that endpoint. note is what a check that passed could not
// prove about the key.
func checkSelection(ctx context.Context, st loginState, sel auth.Selection, key string) (note string, err error) {
	key, err = requestKey(st, sel, key)
	if err != nil {
		return "", err
	}
	c := agent.CheckModel(ctx, selectionConfig(sel, key))
	if c.Missing {
		return "", missingModel{reason: c.Detail + "; " + c.Fix}
	}
	if !c.OK {
		return "", errors.New(c.Detail)
	}
	if sel.Provider == catalog.Ollama {
		// The check above passes on any answer, and an Ollama with nothing
		// pulled answers with an empty list: no model could run there.
		if _, err = listModels(ctx, sel, key); err != nil {
			return "", err
		}
	}
	return c.Unverified, nil
}

// missingModel is a check that found the server does not have the model. It
// reads as the reason and the way out, and is setup.ErrModelMissing.
type missingModel struct{ reason string }

func (e missingModel) Error() string { return e.reason }
func (missingModel) Unwrap() error   { return setup.ErrModelMissing }

// errNoOllamaModels is an Ollama that runs but has nothing to run.
var errNoOllamaModels = errors.New("no models installed in Ollama; pull one first: ollama pull <model>")

// listModels lists what sel's local server serves, asked with key as it is.
// An empty list is an error for Ollama, which lists all it has; another
// server may serve models it does not list.
func listModels(ctx context.Context, sel auth.Selection, key string) ([]string, error) {
	ids, err := agent.ListModels(ctx, sel.BaseURL, key)
	if err == nil && len(ids) == 0 && sel.Provider == catalog.Ollama {
		err = errNoOllamaModels
	}
	return ids, err
}

// requestKey is the key to send to sel's endpoint: the one just entered, or
// with none the one a run would use.
func requestKey(st loginState, sel auth.Selection, key string) (string, error) {
	if key != "" {
		// A "!command" key is checked with what it prints, as a run uses
		// it; sent as typed it is a certain 401.
		return auth.Resolve(key)
	}
	key, _, err := st.store.KeyFor(sel.BaseURL, sel.Provider)
	if key == "" && err == nil {
		key = envKeyAt(st, sel)
	}
	if key == "" && err == nil && sel.Provider == catalog.Ollama {
		key = setup.NoKey
	}
	return key, err
}

// saveSelection writes res's selection to model.json. An Ollama used with
// no key, or with a "none" that stands for that, is marked as one that runs
// without; a real key clears the mark from every model at its address.
func saveSelection(st loginState, res setup.Result) error {
	sel, key := res.Selection, usedKey(st, res)
	sel.Keyless = sel.Provider == catalog.Ollama && (key == "" || key == setup.NoKey)
	if key != "" && key != setup.NoKey {
		if err := auth.UnmarkKeyless(st.dir, sel.BaseURL); err != nil {
			return err
		}
	}
	return auth.SaveSelection(st.dir, sel)
}

// usedKey is the key requestKey gives for res, as it is stored: a command
// that prints it is not run. "" is no key at all.
func usedKey(st loginState, res setup.Result) string {
	if res.Key != "" {
		return res.Key
	}
	if c, _, ok := st.store.CredentialFor(res.Selection.BaseURL, res.Selection.Provider); ok {
		return c.Key
	}
	return envKeyAt(st, res.Selection)
}

// envKeyAt is the environment's key when it goes to sel's endpoint, else "".
func envKeyAt(st loginState, sel auth.Selection) string {
	if base, key := st.env.FallbackKey(sel.Transport); auth.SameEndpoint(base, sel.BaseURL) {
		return key
	}
	return ""
}

// modelLister lists a local server's models with the key its check would
// use: one behind a proxy that wants a key lists nothing without it.
func modelLister(st loginState) func(context.Context, auth.Selection, string) ([]string, error) {
	return func(ctx context.Context, sel auth.Selection, key string) ([]string, error) {
		key, err := requestKey(st, sel, key)
		if err != nil {
			return nil, err
		}
		return listModels(ctx, sel, key)
	}
}

// selectionConfig is the agent config a run on sel would get.
func selectionConfig(sel auth.Selection, key string) agent.Config {
	cfg := agent.Config{Provider: sel.Transport}
	if sel.Transport == catalog.TransportClaude {
		cfg.ClaudeModel, cfg.AnthropicBaseURL, cfg.AnthropicAPIKey = sel.Model, sel.BaseURL, key
		cfg.ClaudeAPIOnly = sel.Provider != catalog.ClaudeSubscription
		return cfg
	}
	cfg.OpenAIModel, cfg.OpenAIBaseURL, cfg.OpenAIAPIKey = sel.Model, sel.BaseURL, key
	return cfg
}

// save stores the key (when a new one was entered) and the selection, then
// says what a run will use, including anything in the environment that
// overrides the choice just made.
func save(out, errOut io.Writer, st loginState, res setup.Result) error {
	sel := res.Selection
	if res.Key != "" {
		if err := st.store.Set(sel.Provider, auth.Credential{Key: res.Key, BaseURL: sel.BaseURL}); err != nil {
			return fmt.Errorf("store key: %w", err)
		}
	}
	if err := saveSelection(st, res); err != nil {
		return fmt.Errorf("save selection: %w", err)
	}
	fmt.Fprintf(out, "using %s · %s\n", sel.Provider, sel.Model)
	if res.Key != "" {
		fmt.Fprintf(out, "key stored in %s (readable only by you)\n", st.store.Path())
	}
	if res.Note != "" {
		fmt.Fprintln(errOut, "note: "+res.Note)
	}
	warnOverrides(errOut, sel)
	return nil
}

// saveKeyOnly stores the key and leaves model.json as it is, or missing: a
// model_fallback backup needs a key, not to become the model runs use.
func saveKeyOnly(out, errOut io.Writer, st loginState, res setup.Result) error {
	sel := res.Selection
	if res.Key == "" {
		fmt.Fprintf(out, "%s: no new key was given, so nothing was stored; the model selection is unchanged\n", sel.Provider)
	} else {
		if err := keptModelKey(st, sel); err != nil {
			return err
		}
		if err := st.store.Set(sel.Provider, auth.Credential{Key: res.Key, BaseURL: sel.BaseURL}); err != nil {
			return fmt.Errorf("store key: %w", err)
		}
		fmt.Fprintf(out, "%s key stored in %s (readable only by you); the model selection is unchanged\n", sel.Provider, st.store.Path())
	}
	if res.Note != "" {
		fmt.Fprintln(errOut, "note: "+res.Note)
	}
	return nil
}

// keptModelKey refuses a key for sel that would replace one still needed:
// auth.json holds one key per provider, so a second custom or Ollama address
// takes the first one's place. Needed are the key of the endpoint a run uses
// now, which the environment or config.yaml may name with nothing saved, the
// saved selection's, which an override only hides, and each model_fallback
// backup's, which a run loses without a word when it is Ollama's.
func keptModelKey(st loginState, sel auth.Selection) error {
	old, ok := st.store.Get(sel.Provider)
	if !ok || auth.SameEndpoint(old.BaseURL, sel.BaseURL) {
		return nil
	}
	cfg, err := st.env, st.loadErr
	if err != nil {
		// A missing backup key stops the load, and storing one is what
		// --keep-model is for: the endpoint is known without the keys.
		cfg, err = config.LoadSettings()
	}
	if err != nil {
		return fmt.Errorf("nothing saved: %s keeps one key, and whether runs need the one for %s is unknown,"+
			" as the configuration does not load: %w", sel.Provider, shownURL(old.BaseURL), err)
	}
	_, inUse := runModel(cfg)
	// provider is the one a run prefers when two hold a key for the address.
	type keptKey struct{ base, provider, by string }
	needed := []keptKey{
		{inUse, st.current.Provider, "the model runs use now"},
		{st.current.BaseURL, st.current.Provider, "the saved model selection"},
	}
	for _, fb := range cfg.ModelFallbacks {
		needed = append(needed, keptKey{fb.BaseURL, fb.Provider, "the model_fallback backup " + fb.Provider})
	}
	for _, pm := range cfg.PhaseModels {
		needed = append(needed, keptKey{pm.BaseURL, pm.Provider, "the models." + pm.Phase + " model"})
	}
	for _, kept := range needed {
		if _, from, ok := st.store.CredentialFor(kept.base, kept.provider); ok && from == sel.Provider {
			return fmt.Errorf("nothing saved: %s keeps one key, and %s needs the one for %s;"+
				" without --keep-model, login replaces that key and selects %s", sel.Provider, kept.by, shownURL(kept.base), shownURL(sel.BaseURL))
		}
	}
	return nil
}

// runModel is the model a run on cfg uses, and its endpoint.
func runModel(cfg config.Config) (model, base string) {
	if cfg.Provider == catalog.TransportClaude {
		return cfg.ClaudeModel, cfg.AnthropicBaseURL
	}
	return cfg.OpenAIModel, cfg.OpenAIBaseURL
}

// warnOverrides names the environment variables that will win over sel: a
// stale OPENAI_MODEL in .env would otherwise make login look broken.
func warnOverrides(w io.Writer, sel auth.Selection) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	if note := overrideNote(cfg, sel); note != "" {
		fmt.Fprintln(w, "note: "+note)
	}
}

// overrideNote says that a run on cfg does not use sel, and what to check;
// "" when it does.
func overrideNote(cfg config.Config, sel auth.Selection) string {
	model, base := runModel(cfg)
	if cfg.Provider == sel.Transport && model == sel.Model && auth.SameEndpoint(base, sel.BaseURL) {
		return ""
	}
	return fmt.Sprintf("the environment overrides this choice (a run uses provider %s, %s at %s);"+
		" check DEEP_RESEARCH_PROVIDER, OPENAI_* and ANTHROPIC_* in your shell and .env",
		cfg.Provider, model, shownURL(base))
}

// scriptedLogin is login without the picker, for scripts and CI. The key
// comes from stdin so it never sits in the shell history or the process list.
func scriptedLogin(cmd *cobra.Command, providerID string) error {
	model, _ := cmd.Flags().GetString("model")
	fromStdin, _ := cmd.Flags().GetBool("key-stdin")
	if model == "" && !keepsModel(cmd) {
		return errors.New("login --provider needs --model")
	}
	base, _ := cmd.Flags().GetString("base-url")
	if err := checkBaseURLFlag(providerID, base); err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := loadLoginState(ctx)
	if err != nil {
		return err
	}
	p, ok := catalog.Find(st.providers, providerID)
	if !ok {
		return fmt.Errorf("unknown provider %q; known: %s", providerID, providerIDs(st.providers))
	}
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return fmt.Errorf("login --provider %s needs --model: it has no default one to check the key with", p.ID)
	}
	if base != "" {
		p.BaseURL = base
	}
	if p.BaseURL == "" {
		return errors.New("login --provider custom needs --base-url")
	}
	key, err := scriptedKey(cmd.InOrStdin(), fromStdin, p)
	if err != nil {
		return err
	}
	sel := auth.Selection{Provider: p.ID, Transport: p.Transport, BaseURL: strings.TrimRight(p.BaseURL, "/"), Model: model}
	note, err := checkSelection(ctx, st, sel, key)
	if err != nil {
		return fmt.Errorf("check failed, nothing saved: %w", err)
	}
	return loginSaver(cmd)(cmd.OutOrStdout(), cmd.ErrOrStderr(), st, setup.Result{Selection: sel, Key: key, Note: note})
}

// checkBaseURLFlag refuses --base-url for a provider whose endpoint is the
// catalog's: ignored, it would send the key somewhere the user did not name.
// The local entries are built in, so the embedded catalog is enough and
// nothing is fetched before refusing.
func checkBaseURLFlag(providerID, base string) error {
	if p, _ := catalog.Find(catalog.Embedded(), providerID); base == "" || p.Local {
		return nil
	}
	return fmt.Errorf("--base-url does not apply to --provider %s, nothing saved; for an OpenAI-compatible"+
		" endpoint at another address use --provider %s (%s takes it too)", providerID, catalog.Custom, catalog.Ollama)
}

// scriptedKey is the key on stdin, or with no --key-stdin none: the stored or
// environment key then applies, and the check says when there is neither.
func scriptedKey(in io.Reader, fromStdin bool, p catalog.Provider) (string, error) {
	if !fromStdin {
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(in, 64<<10))
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	switch {
	case key != "":
		return key, nil
	case p.Local:
		// A local server without a key, as the picker's empty answer.
		return setup.NoKey, nil
	}
	return "", errors.New("no key on stdin")
}

func providerIDs(ps []catalog.Provider) string {
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	return strings.Join(ids, ", ")
}

// removeKey removes entry, the key of id. For degoog it also forgets which
// address the environment's key was for, as freed reports: logout is how to
// say that key is for the degoog in use now.
func removeKey(store *auth.Store, entry, id string) (found, freed bool, err error) {
	if found, err = store.Delete(entry); err != nil || id != config.ServiceDegoog {
		return found, false, err
	}
	freed, err = store.ForgetFallbackHomes(id)
	return found, freed, err
}

func runLogout(cmd *cobra.Command, args []string) error {
	dir, err := config.AuthDir()
	if err != nil {
		return err
	}
	store, err := auth.Load(dir, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	providers, services := store.Providers(), store.Services()
	stored := slices.Sorted(slices.Values(append(slices.Clone(providers), services...)))
	var id string
	switch {
	case len(args) == 1:
		id = args[0]
	case len(stored) == 1:
		id = stored[0]
	case len(stored) == 0:
		fmt.Fprintln(cmd.OutOrStdout(), "no stored keys")
		return nil
	default:
		return fmt.Errorf("keys are stored for %s; name the one to remove: drsh logout <name>", strings.Join(stored, ", "))
	}
	// A service is named as setup shows it ("exa"); its entry is service:exa.
	entry := id
	if !slices.Contains(providers, id) && slices.Contains(services, id) {
		entry = auth.ServiceID(id)
	}
	found, freed, err := removeKey(store, entry, id)
	if err != nil {
		return err
	}
	if freed && !found {
		fmt.Fprintln(cmd.OutOrStdout(), "no degoog key was stored; a run now sends DEGOOG_API_KEY from the environment or config.yaml, if one is set, to the degoog in use")
		return nil
	}
	if !found {
		return fmt.Errorf("no key stored for %q (stored: %s)", id, strings.Join(stored, ", "))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "removed the %s key from %s\n", id, store.Path())
	if entry != id {
		fmt.Fprintf(cmd.OutOrStdout(), "a run now uses %s_API_KEY from the environment or config.yaml, if one is set\n", strings.ToUpper(id))
	}
	if sel, ok, _ := auth.LoadSelection(dir); ok && sel.Provider == id {
		fmt.Fprintln(cmd.OutOrStdout(), "it was the selected provider: runs now use the key from the environment, if any")
	}
	return nil
}
