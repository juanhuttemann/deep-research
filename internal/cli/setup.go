package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/setup"
)

// sections are the parts of a setup run.
type sections struct{ model, search, scraper bool }

// errSetupTerminal is setup without a terminal: each part has a scripted form.
var errSetupTerminal = errors.New("setup needs a terminal; without one, script each part:\n" +
	"  echo \"$KEY\" | drsh login --provider <id> --model <id> --key-stdin\n" +
	"  drsh setup model --fallback nvidia,google-ai-studio     (backups whose keys are stored; --fallback off for none)\n" +
	"  echo \"$KEY\" | drsh setup search --engine exa --key-stdin     (or --engine searxng --url URL, --engine off)\n" +
	"  drsh setup scraper --scraper firecrawl --url http://localhost:3002   (or --scraper direct, none, exa, tavily)")

// setupCmd is the one command a new install is pointed at: the model, web
// search and page extraction, each explained, checked and then saved. login,
// model and init stay for the scripts and habits that use them.
func setupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "set up the model, web search and page extraction (start here)",
		Long: "Set up what a run uses. Each step opens on what you have now, so Enter keeps it,\n" +
			"and nothing is saved until you confirm the review.\n\n" +
			"  drsh setup            everything: the model, then web search, then page extraction\n" +
			"  drsh setup model      only the model\n" +
			"  drsh setup search     only the web search\n" +
			"  drsh setup scraper    only page extraction (what reads each result's page)",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSetup(cmd, sections{model: true, search: true, scraper: true})
		},
	}
	cmd.AddCommand(setupModelCmd(), setupSearchCmd(), setupScraperCmd())
	return cmd
}

func setupModelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "model",
		Short: "choose the model and its backups",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("fallback") {
				return scriptedModelFallback(cmd)
			}
			if cmd.Flags().Changed("no-check") {
				return errors.New("--no-check goes with --fallback; without it, setup model asks before saving a backup whose check failed")
			}
			return runSetup(cmd, sections{model: true})
		},
	}
	cmd.Flags().String("fallback", "", "for a script: backup providers to try, in order, when the model's fails (model_fallback), comma-separated, each a provider or provider:model with its key stored already (drsh login --keep-model); off for none")
	cmd.Flags().Bool("no-check", false, "with --fallback: save without checking the backups (offline)")
	return cmd
}

func setupSearchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search",
		Short: "choose the web search engine",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("engine") {
				return scriptedSearch(cmd)
			}
			if cmd.Flags().Changed("fallback") {
				return scriptedFallback(cmd)
			}
			return runSetup(cmd, sections{search: true})
		},
	}
	cmd.Flags().String("engine", "", "for a script: searxng, degoog, openserp, exa, tavily, brave or off")
	cmd.Flags().String("fallback", "", "for a script: engines to ask, in order, when the first fails, comma-separated, each with its address or key saved already; off for none")
	cmd.Flags().String("url", "", "with --engine searxng: your instance(s), comma-separated (default: public instances); with --engine degoog or openserp: its address")
	scriptFlags(cmd)
	return cmd
}

func setupScraperCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scraper",
		Short: "choose what reads each result's page",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("scraper") {
				return scriptedScraper(cmd)
			}
			return runSetup(cmd, sections{scraper: true})
		},
	}
	cmd.Flags().String("scraper", "", "for a script: direct (the built-in page reader), none, firecrawl, exa or tavily")
	cmd.Flags().String("url", "", "with --scraper firecrawl: its address")
	scriptFlags(cmd)
	return cmd
}

func scriptFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("key-stdin", false, "read the service's key from stdin")
	cmd.Flags().Bool("no-check", false, "save without the check request (offline)")
}

// cmdContext is the command's context; a command run outside Execute has none.
func cmdContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// setupDraft is what a setup run has collected; nothing of it is saved until
// the review is confirmed.
type setupDraft struct {
	model    setup.Result
	backups  backupsDraft
	services setup.Services
	asked    sections
}

// loadSetupState is loadLoginState with the settings that load without the
// stored keys when the configuration does not: a vault locked on the model's
// key had setup check public SearXNG instead of the engine configured. They
// are read once, here, since each load repeats its warnings.
func loadSetupState(ctx context.Context) (loginState, error) {
	st, err := loadLoginState(ctx)
	if err == nil && st.loadErr != nil {
		st.search, st.searchErr = config.LoadSettings()
	}
	return st, err
}

// loadNote says that the configuration does not load, and what setup starts
// from instead.
func loadNote(st loginState) string {
	from := "the settings that do"
	if st.searchErr != nil {
		from = "the defaults"
	}
	return fmt.Sprintf("note: the current configuration does not load (%v); setup starts from %s", st.loadErr, from)
}

func runSetup(cmd *cobra.Command, sec sections) error {
	if !isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout()) {
		return errSetupTerminal
	}
	ctx := cmdContext(cmd)
	out := cmd.OutOrStdout()
	st, err := loadSetupState(ctx)
	if err != nil {
		return err
	}
	if st.loadErr != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), loadNote(st))
	}
	if sec.scraper && !sec.search && currentServices(st).Engine == "off" {
		return errors.New("search is off: the URLs the model suggests are fetched with the scraper already set, the built-in reader by default; to choose one, turn search on first: drsh setup search")
	}
	if sec.model && sec.search {
		fmt.Fprintln(out, styled(out, setup.Heading, "deep-research · setup"))
		w := min(outWidth(out), 80)
		fmt.Fprintln(out, setup.Hang("Three steps: the model that does the research, where it searches the web, "+
			"and what reads each result's page. Nothing is saved until you confirm the review.", w, 0))
		fmt.Fprintln(out, styled(out, setup.Dim, setup.Hang("Saved in "+st.dir+"; run one part again with drsh setup model, search or scraper.", w, 0)))
		fmt.Fprintln(out)
	}
	return setupLoop(ctx, out, st, setupDraft{asked: sec})
}

// setupLoop collects, reviews and checks until the draft is saved or the
// reader cancels; edit goes round again from what was chosen.
func setupLoop(ctx context.Context, out io.Writer, st loginState, draft setupDraft) error {
	for {
		var ok bool
		var err error
		draft, ok, err = collect(ctx, st, draft)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		switch reviewAndCheck(ctx, out, st, &draft) {
		case "edit":
			continue
		case "save":
			return saveSetup(out, st, draft)
		}
		break
	}
	fmt.Fprintln(out, "nothing saved")
	return nil
}

// collect runs the steps asked for, starting from what the draft already
// holds when the review sent the reader back to edit it.
func collect(ctx context.Context, st loginState, d setupDraft) (setupDraft, bool, error) {
	if d.asked.model {
		res, ok, err := setup.Run(ctx, pickerOptions(st, d.model))
		if err != nil || !ok {
			return d, false, err
		}
		d.model = res
		if d.backups, ok, err = collectBackups(ctx, d); err != nil || !ok {
			return d, false, err
		}
	}
	if d.asked.search || d.asked.scraper {
		cur := currentServices(st)
		if d.services.Asked() {
			cur = d.services
		}
		s, ok, err := setup.RunServices(ctx, serviceOptions(st, cur, d.asked))
		if err != nil || !ok {
			return d, false, err
		}
		d.services = s
	}
	return d, true, nil
}

// pickerOptions is the model picker as setup shows it: login's, with a row
// that keeps the model runs use now.
func pickerOptions(st loginState, prev setup.Result) setup.Options {
	opts := setup.Options{Providers: st.providers, Current: st.current, Keep: keepLabel(st)}
	if prev.Selection.Model != "" {
		opts.Current, opts.Keep = prev.Selection, ""
	}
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
	return opts
}

// keepLabel names the model runs use now, or "" when there is none worth
// keeping: no key, so a run would fail.
func keepLabel(st loginState) string {
	if st.loadErr != nil {
		return ""
	}
	if st.env.Provider != catalog.TransportClaude && st.env.OpenAIAPIKey == "" {
		return ""
	}
	return modelLabel(st.env.Describe())
}

// modelLabel is setup's "provider · model", or what the report will say
// where that does not fit: a loopback endpoint names no provider (it read
// " · model"), and under a harness the harness leads.
func modelLabel(d agent.Setup) string {
	if d.Harness != "" || d.Provider == "" {
		return d.Line
	}
	return d.Provider + " · " + d.Model
}

// currentServices is the search a run uses now, as setup's steps start from.
func currentServices(st loginState) setup.Services {
	if st.searchErr != nil {
		return setup.Services{Engine: "searxng", SearXNGURL: "auto"}
	}
	s := st.search.Search()
	_, err := os.Stat(filepath.Join(st.dir, "docker-compose.yml"))
	// searxng_url: off is no address either. Search reads it as auto when
	// searxng is the engine, and a fallback saved on that was refused by the
	// next run.
	noAddress := st.search.SearXNGUnset || st.search.SearXNGURL == ""
	return setup.Services{Engine: s.Engine, Fallback: s.Fallback, FallbackOff: st.search.SearchFallbackOff, SearXNGUnset: noAddress, SearXNGURL: s.SearXNGURL, DegoogURL: s.DegoogURL, OpenSERPURL: s.OpenSERPURL, Scraper: s.Scraper, FirecrawlURL: s.FirecrawlURL,
		Docker: s.Engine == "searxng" && auth.SameEndpoint(s.SearXNGURL, config.LocalSearXNG) && err == nil}
}

func serviceOptions(st loginState, cur setup.Services, sec sections) setup.ServiceOptions {
	return setup.ServiceOptions{
		Current: cur, Search: sec.search, Scraper: sec.scraper, Fallback: sec.search && !sec.model,
		KeyMark:      func(service, base string) string { return keyMark(st, service, base) },
		LocalSearXNG: config.LocalSearXNG, ExaURL: agent.ExaURL, TavilyURL: agent.TavilyURL, BraveURL: agent.BraveURL, FirecrawlURL: agent.FirecrawlURL,
	}
}

// keyMark says where a service's key for base comes from now. A stored key
// is not resolved for this: a "!command" would run just to draw a list.
func keyMark(st loginState, service, base string) string {
	if c, ok := st.store.Service(service); ok && auth.SameEndpoint(c.BaseURL, base) {
		return setup.MarkStored
	}
	if st.search.WithDegoogKeys(st.degoog).ServiceFallbackKey(service, base) != "" {
		return setup.MarkEnv
	}
	return ""
}

// settings is the draft's search in config.yaml's words: full, as a run
// would see it, and only what was asked, as setup writes it.
func settings(s setup.Services) (full, write config.SearchSettings) {
	full = config.SearchSettings{Engine: s.Engine, Fallback: s.Fallback, SearXNGURL: s.SearXNGURL, SearXNGSet: !s.SearXNGUnset, DegoogURL: s.DegoogURL, OpenSERPURL: s.OpenSERPURL, Scraper: s.Scraper, FirecrawlURL: s.FirecrawlURL}
	if s.SearchAsked {
		write.Engine = s.Engine
		if s.Engine == "searxng" {
			write.SearXNGURL = s.SearXNGURL
		}
		if s.Engine == config.ServiceDegoog {
			write.DegoogURL = s.DegoogURL
		}
		if s.Engine == config.EngineOpenSERP {
			write.OpenSERPURL = s.OpenSERPURL
		}
	}
	if s.FallbackAsked {
		full.Fallback = fallbackSettingValue(s)
		write.Fallback = full.Fallback
	}
	if s.FallbackURL {
		switch s.Fallback {
		case "searxng":
			write.SearXNGURL = s.SearXNGURL
		case config.ServiceDegoog:
			write.DegoogURL = s.DegoogURL
		case config.EngineOpenSERP:
			write.OpenSERPURL = s.OpenSERPURL
		}
	}
	if s.ScraperAsked {
		write.Scraper = s.Scraper
		if s.Scraper == config.ServiceFirecrawl {
			write.FirecrawlURL = s.FirecrawlURL
		}
	}
	return full, write
}

// ask is swapped out by tests: the prompt reads the process's terminal.
var ask = setup.Ask

// reviewAndCheck shows what will be saved, then checks it: "save", "edit" or
// "" to cancel. A key the check found missing is asked for and added to d.
func reviewAndCheck(ctx context.Context, out io.Writer, st loginState, d *setupDraft) string {
	pick, err := ask(ctx, func(width int) string { return review(st, *d, width) }, []setup.Choice{
		{Key: "enter", Help: "enter check and save"}, {Key: "e", Help: "e edit"}, {Key: "esc", Help: "esc cancel"}})
	switch {
	case err != nil || pick == "esc" || pick == "":
		return ""
	case pick == "e":
		return "edit"
	}
	if !d.services.Asked() && len(d.backups.entries) == 0 {
		// The picker checked the model before it returned.
		return "save"
	}
	return checkUntilSettled(ctx, out, st, d)
}

// checkDraft checks what d would save besides the model: its services, or the
// backups, which are only asked for without services. needsKey is
// checkServices'.
func checkDraft(ctx context.Context, out io.Writer, st loginState, d setupDraft) (ok, needsKey bool) {
	if d.services.Asked() {
		return checkServices(ctx, out, st, d)
	}
	return checkBackups(ctx, out, d.backups), false
}

// checkUntilSettled checks d until it passes or the reader says
// what to do about a failure, answering as reviewAndCheck does.
func checkUntilSettled(ctx context.Context, out io.Writer, st loginState, d *setupDraft) string {
	for {
		ok, needsKey := checkDraft(ctx, out, st, *d)
		if ok {
			return "save"
		}
		if needsKey {
			// Quit there, the failed check's own choices follow.
			if s, typed, err := setup.RunDegoogKey(ctx, d.services); err == nil && typed {
				d.services = s
				continue
			}
		}
		pick, err := ask(ctx, func(width int) string {
			return setup.Row("", setup.Failed("The check failed.")+" A setting that fails now usually fails in a run too.", "", width)
		}, []setup.Choice{{Key: "r", Help: "r check again"}, {Key: "e", Help: "e edit"},
			{Key: "s", Help: "s save anyway"}, {Key: "q", Help: "q quit"}})
		switch {
		case err != nil || pick == "q" || pick == "":
			return ""
		case pick == "e":
			return "edit"
		case pick == "s":
			return "save"
		}
		// What a key's command printed is kept for a while: a backup's key just
		// put right in the vault would be checked as it was. Only the backups',
		// whose commands the review named: the summary after saving loads the
		// other keys, and would run theirs again unannounced.
		d.backups.from.ForgetKeys(d.backups.entries)
	}
}

// review is the screen before anything is saved: each choice, the file it
// goes to, and what in the environment would override it, wrapped to a
// terminal width columns wide (0: not wrapped).
func review(st loginState, d setupDraft, width int) string {
	var b strings.Builder
	row := func(label, text, note string) {
		b.WriteString(setup.Row(fmt.Sprintf("  %-8s ", label), text, note, width) + "\n")
	}
	b.WriteString(setup.Title("review"))
	b.WriteString("\n\n")
	if d.asked.model {
		text, note := modelLine(st, d.model)
		row("model", text, note)
	}
	if d.backups.asked {
		text, note := backupsLine(d.backups)
		row("fallback", text, note)
	} else if d.backups.note != "" {
		row("fallback", d.backups.note, "")
	}
	full, _ := settings(d.services)
	if d.services.SearchAsked {
		row("search", engineLine(d.services), "→ config.yaml")
	}
	if d.services.FallbackAsked {
		row("fallback", fallbackLine(d.services), "→ config.yaml")
	}
	if d.services.ScraperAsked {
		row("pages", scraperLine(d.services), "→ config.yaml")
	}
	for _, name := range slices.Sorted(maps.Keys(d.services.Keys)) {
		row("", serviceTitle(name)+" key", "→ auth.json")
	}
	if note := degoogKeyStays(st, d.services); note != "" {
		row("", note, "")
	}
	if localDocker(d.services) {
		row("", "", "docker-compose.yml and searxng/settings.yml → "+st.dir+"; start it after saving")
	}
	var overrides []config.Override
	if d.model.Selection.Model != "" {
		overrides = append(overrides, config.ModelOverrides(d.model.Selection)...)
	}
	overrides = append(overrides, d.backups.overrides...)
	if d.services.Asked() {
		overrides = append(overrides, config.SearchOverrides(full)...)
	}
	if len(overrides) > 0 {
		b.WriteString("\n")
		writeOverrides(&b, "  ", overrides, width)
	}
	if note := checkNote(d, full); note != "" {
		b.WriteString("\n" + setup.Row("  ", "", note, width) + "\n")
	}
	return b.String()
}

// checkNote is what the review says of the check that follows it, "" when
// there is none.
func checkNote(d setupDraft, full config.SearchSettings) string {
	switch {
	case len(d.backups.entries) > 0:
		return d.backups.checkNote()
	case d.services.Asked() && full.Engine != "off":
		return "Saving checks it first: one query to each search engine and one page read (a hosted service may charge)."
	}
	return ""
}

// setsDegoog reports whether s chooses a degoog and so saves its address.
func setsDegoog(s setup.Services) bool {
	full, _ := settings(s)
	return s.SearchAsked && s.Engine == config.ServiceDegoog || s.FallbackAsked && full.Uses(config.ServiceDegoog)
}

// degoogKeyStays says that a key in the environment or config.yaml is not
// sent to s's degoog, or is "" when one is, when setup sees none, or when
// another is typed or stored for it.
func degoogKeyStays(st loginState, s setup.Services) string {
	home, typed := st.degoog.HeldFor(s.DegoogURL), s.Keys[config.ServiceDegoog]
	if !setsDegoog(s) || home == "" || typed.Key != "" && auth.SameEndpoint(typed.BaseURL, s.DegoogURL) ||
		keyMark(st, config.ServiceDegoog, s.DegoogURL) != "" {
		return ""
	}
	return "The degoog key from your environment or config.yaml is kept for " + shownURL(home) + " and is not sent to this one."
}

// degoogHomeKnown is an error when runs will search a degoog and nothing says
// where a key in the environment or config.yaml belongs: saved, the address
// would get that key in the first run that can read it.
func degoogHomeKnown(st loginState, s setup.Services) error {
	if st.degoogErr == nil || len(degoogsOf(s)) == 0 {
		return nil
	}
	return fmt.Errorf("cannot tell which degoog a key in your environment or config.yaml is for: %w", st.degoogErr)
}

// keyOverride is the variable that sends searches to another degoog than
// full names, if any: a key entered for full's would never reach it.
func keyOverride(full config.SearchSettings) (config.Override, bool) {
	for _, o := range config.SearchOverrides(full) {
		if o.Value == "" {
			continue // a blank one hides a setting and names no degoog
		}
		if o.Setting == "search_engine" || o.Setting == "search_fallback" || o.Setting == "degoog_url" {
			return o, true
		}
	}
	return config.Override{}, false
}

// writeOverrides lists what the environment overrides and how to undo each,
// wrapped to width columns; 0 leaves the wrapping to the terminal.
func writeOverrides(w io.Writer, indent string, overrides []config.Override, width int) {
	if len(overrides) == 0 {
		return
	}
	fmt.Fprintln(w, setup.Row(indent, "The environment overrides part of this, so a run will not use it as chosen:", "", width))
	for _, o := range overrides {
		set := o.Var + "=" + shownOverride(o)
		if o.Value == "" {
			set = o.Var + " is blank"
		}
		line := fmt.Sprintf("%s, set in %s — %s", set, o.Source, overrideFix(o))
		// Its other rows go further in, so the next override stands out.
		fmt.Fprintf(w, "%s  %s\n", indent, setup.Fit(line, width, len(indent)+4))
	}
}

func overrideFix(o config.Override) string {
	switch o.Source {
	case "your shell":
		return "unset it (and remove it from your shell profile)"
	case "the environment":
		return "unset it"
	}
	return "remove that line"
}

// modelLine is the review's model and the note beside it.
func modelLine(st loginState, res setup.Result) (text, note string) {
	if res.Keep {
		return keepLabel(st), "(unchanged)"
	}
	note = "→ model.json"
	if res.Key != "" {
		note += ", key → auth.json"
	}
	return res.Selection.Provider + " · " + res.Selection.Model, note
}

func serviceTitle(name string) string {
	switch name {
	case config.ServiceExa:
		return "Exa"
	case config.ServiceTavily:
		return "Tavily"
	case config.ServiceBrave:
		return "Brave"
	case config.ServiceDegoog:
		return "degoog"
	}
	return "Firecrawl"
}

func engineLine(s setup.Services) string {
	switch {
	case s.Engine == "off":
		return "no web search (model suggests URLs)"
	case s.Engine == config.ServiceDegoog:
		return "degoog at " + shownURL(s.DegoogURL)
	case s.Engine == config.EngineOpenSERP:
		return "OpenSERP at " + shownURL(s.OpenSERPURL)
	case s.Engine != "searxng":
		return serviceTitle(s.Engine)
	case s.Docker:
		return "local SearXNG in Docker at " + shownURL(s.SearXNGURL)
	case strings.EqualFold(s.SearXNGURL, "auto"):
		return "public SearXNG instances"
	}
	return "SearXNG at " + shownURL(s.SearXNGURL)
}

func fallbackSettingValue(s setup.Services) string {
	if s.Fallback != "" {
		return s.Fallback
	}
	if isPublicSearXNG(s) && !s.FallbackOff {
		return "auto"
	}
	return "off"
}

func isPublicSearXNG(s setup.Services) bool {
	return s.Engine == "searxng" && strings.EqualFold(strings.TrimSpace(s.SearXNGURL), "auto")
}

// fallbackLine is s's fallbacks in the review's words.
func fallbackLine(s setup.Services) string {
	names := agent.FallbackNames(s.Fallback, s.Engine)
	if len(names) == 0 {
		if isPublicSearXNG(s) && !s.FallbackOff {
			return "automatic (public degoog)"
		}
		return "none"
	}
	for i, name := range names {
		names[i] = engineLine(setup.Services{Engine: name, SearXNGURL: s.SearXNGURL, DegoogURL: s.DegoogURL, OpenSERPURL: s.OpenSERPURL})
	}
	return strings.Join(names, ", then ")
}

// shownURL is an address as the screen shows it: without the credentials
// a URL can carry (agent.SafeEndpoint), which a scrollback, a recording or
// a scripted run's log keeps.
func shownURL(v string) string { return agent.SafeEndpoint(v) }

// shownOverride is an override's value as the screen shows it. Only an address
// loses its credentials: a model's name can hold an @ or a long mixed segment,
// and would be read as one. A URL set there by mistake is still redacted.
func shownOverride(o config.Override) string {
	if strings.HasSuffix(o.Setting, "_url") || strings.Contains(o.Value, "://") {
		return shownURL(o.Value)
	}
	return o.Value
}

func scraperLine(s setup.Services) string {
	switch s.Scraper {
	case "", "none":
		if s.Engine == config.ServiceExa || s.Engine == config.ServiceTavily {
			return "nothing beyond " + serviceTitle(s.Engine) + "'s own page text"
		}
		return "none (search snippets only)"
	case config.ServiceFirecrawl:
		return "Firecrawl at " + shownURL(s.FirecrawlURL)
	case "direct":
		return "built-in page reader"
	}
	return serviceTitle(s.Scraper)
}

// checkServices runs doctor's search and scraper checks on the draft, as a
// run would resolve it, and prints them. needsKey says the search was
// refused for want of a degoog's key that can be entered here: not when a
// variable sent the search to another instance than the one chosen.
func checkServices(ctx context.Context, out io.Writer, st loginState, d setupDraft) (ok, needsKey bool) {
	full, _ := settings(d.services)
	env := st.search
	if d.services.SearchAsked || d.services.FallbackAsked {
		// As it will be once saved. A scraper's setup moves no degoog.
		env = env.WithDegoogKeys(st.degoog)
	}
	cfg, err := env.WithSearch(full, d.services.Keys, st.store)
	if !cfg.SearchEnabled() {
		// Nothing searches, so there is no query to check; drsh doctor reads
		// a page as the URLs the model suggests are fetched. Before err: the
		// page reader's key is not needed to turn search off, so one that
		// cannot be read does not stop that.
		return true, false
	}
	if err != nil {
		fmt.Fprintf(out, "  %s %s\n", styled(out, setup.Mark, "✗"), setup.Hang(err.Error(), outWidth(out), 4))
		return false, false
	}
	fmt.Fprintln(out, styled(out, setup.Dim, "checking: one query to each search engine and one page read…"))
	fmt.Fprintln(out)
	ok = true
	w := outWidth(out)
	for _, c := range append(agent.CheckSearch(ctx, cfg.Config), agent.CheckScraper(ctx, cfg.Config)) {
		if c.Down && d.services.FallbackAsked {
			c.OK = false
		}
		c = excuseUnstarted(c, d.services, cfg.Config)
		needsKey = needsKey || c.NeedsKey
		ok = ok && c.OK
		printServiceCheck(out, c, w)
	}
	if o, other := keyOverride(full); needsKey && other {
		needsKey = false
		fmt.Fprintf(out, "%s%s\n", strings.Repeat(" ", checkIndent), setup.Hang(fmt.Sprintf(
			"The degoog at %s answered, not your choice here: %s, set in %s, overrides it. A key entered here would not reach it. To use your choice, %s.",
			shownURL(cfg.DegoogURL), o.Var, o.Source, overrideFix(o)), w, checkIndent))
	}
	fmt.Fprintln(out)
	return ok, needsKey
}

// excuseUnstarted makes a warning of the search check c when it found nothing
// listening where the SearXNG this setup writes the Docker files for will be.
// The command that starts it is printed after saving, so the first check
// always failed, and the prompt that followed steered people away from the
// one choice that writes the files. A server that answers there is checked
// like any other, and so is another address a variable sends searches to.
func excuseUnstarted(c agent.Check, s setup.Services, cfg agent.Config) agent.Check {
	if c.Name != "search" || !c.Unreachable || !localDocker(s) || !auth.SameEndpoint(cfg.SearXNGURL, s.SearXNGURL) {
		return c
	}
	c.OK, c.Warn = true, true
	c.Detail = "SearXNG is not running yet at " + shownURL(s.SearXNGURL)
	c.Fix = "start it after saving, with the command shown then"
	return c
}

// printServiceCheck prints one check of setup's: detail and fix wrap under the
// detail's column, not the screen's first, so the name and mark stay the left
// edge of each check.
func printServiceCheck(out io.Writer, c agent.Check, w int) {
	mark := "✓"
	switch {
	case !c.OK:
		mark = "✗"
	case c.Warn:
		mark = "!"
	}
	fmt.Fprintf(out, "  %s %s %s\n", styled(out, setup.Mark, mark), styled(out, setup.Bold, c.Name)+strings.Repeat(" ", max(8-len(c.Name), 0)), setup.Hang(c.Detail, w, checkIndent))
	if c.Fix != "" && (!c.OK || c.Warn) {
		fmt.Fprintf(out, "%s%s %s\n", strings.Repeat(" ", checkIndent), styled(out, setup.Dim, "→"), setup.Hang(c.Fix, w, checkIndent+2))
	}
}

// styled is s in style where out takes colour, else as it is: a script's setup
// goes to a log or a pipe, which kept the escape codes.
func styled(out io.Writer, style func(string) string, s string) string {
	if !wantsColor(out, false) {
		return s
	}
	return style(s)
}

// checkIndent is where a check's detail starts: "  ✓ search   ".
const checkIndent = 13

// outWidth is the terminal's width less one when out is one, else 80: a row
// that fills the last column wraps early on some terminals.
func outWidth(out io.Writer) int {
	if f, ok := out.(*os.File); ok {
		if w, _, err := term.GetSize(f.Fd()); err == nil && w > 1 {
			return w - 1
		}
	}
	return 80
}

// localDocker reports whether this setup chose a local SearXNG in Docker,
// whose files it writes: not merely one that was set up before and is now
// replaced by a hosted engine or no search.
func localDocker(s setup.Services) bool {
	return s.SearchAsked && s.Docker && s.Engine == "searxng"
}

// saveSetup writes the draft: keys to auth.json, then config.yaml, then the
// Docker files, then model.json. config.yaml is built and checked before the
// first write, so a file that cannot take the settings stops the save before
// anything changed; a later failure says what was already written.
func saveSetup(out io.Writer, st loginState, d setupDraft) error {
	if err := degoogHomeKnown(st, d.services); err != nil {
		return fmt.Errorf("nothing saved: %w", err)
	}
	_, write := settings(d.services)
	var cfgFile *config.PendingFile
	if d.services.Asked() {
		p, err := config.SearchFile(st.dir, write)
		if err != nil {
			return fmt.Errorf("nothing saved: %w", err)
		}
		cfgFile = &p
	}
	if d.backups.changed {
		// Only setup model asks for backups, so there are no services above.
		b, err := d.backups.from.Draft(d.backups.entries)
		if err != nil {
			return fmt.Errorf("nothing saved: %w", err)
		}
		cfgFile = &b.File
	}
	wrote, err := writeSetup(st, d, cfgFile)
	for _, f := range wrote {
		fmt.Fprintf(out, "saved %s\n", f)
	}
	if err == nil && len(wrote) == 0 {
		fmt.Fprintln(out, "nothing changed")
	}
	if err != nil {
		if len(wrote) == 0 {
			return fmt.Errorf("nothing saved: %w", err)
		}
		return fmt.Errorf("%w (what is listed above was saved)", err)
	}
	setupDone(out, st, d)
	return nil
}

// writeSetup writes each file in turn and returns the ones written, up to
// the first that failed.
func writeSetup(st loginState, d setupDraft, cfgFile *config.PendingFile) (wrote []string, err error) {
	// Each key is its own write: one that failed after another was saved
	// left that one on disk, and the message said nothing was saved.
	saved, err := saveKeys(st, d)
	if saved > 0 {
		wrote = append(wrote, st.store.Path())
	}
	if err != nil {
		return wrote, fmt.Errorf("%s: %w", st.store.Path(), err)
	}
	if cfgFile != nil {
		if err := cfgFile.Write(); err != nil {
			return wrote, fmt.Errorf("%s: %w", cfgFile.Path, err)
		}
		wrote = append(wrote, cfgFile.Path)
	}
	if localDocker(d.services) {
		created, err := config.InitDocker(st.dir)
		wrote = append(wrote, created...)
		if err != nil {
			return wrote, fmt.Errorf("docker files: %w", err)
		}
	}
	if d.model.Selection.Model != "" {
		p := filepath.Join(st.dir, auth.ModelFile)
		if err := saveSelection(st, d.model); err != nil {
			return wrote, fmt.Errorf("%s: %w", p, err)
		}
		wrote = append(wrote, p)
	}
	return wrote, nil
}

// degoogsOf are the degoogs s has to do with: the one it chooses, and the one
// a run searches with once it is saved, which a variable can name whatever s
// chooses. The check goes to the second.
func degoogsOf(s setup.Services) []string {
	if !s.SearchAsked && !s.FallbackAsked {
		return nil
	}
	var urls []string
	full, _ := settings(s)
	for _, c := range []config.SearchSettings{full, full.InEffect()} {
		if c.Uses(config.ServiceDegoog) {
			urls = append(urls, c.DegoogURL)
		}
	}
	return urls
}

// saveDegoogHomes records the address of each degoog key outside auth.json
// when s moves degoog, or a variable sends runs to another than theirs.
// Without it the old one's key was sent to the new address by every run once
// it was saved; and one that is for the new address already, to the next a
// DEGOOG_URL named. The address runs use counts because the check went there
// without the key: a run after it must not send what the check held back.
func saveDegoogHomes(st loginState, s setup.Services) (saved int, err error) {
	if !slices.ContainsFunc(degoogsOf(s), st.degoog.Leaves) {
		return 0, nil
	}
	for _, k := range []struct{ from, home string }{{auth.FromEnv, st.degoog.Env.Home}, {auth.FromConfig, st.degoog.Config.Home}} {
		if k.home == "" || st.store.FallbackHome(config.ServiceDegoog, k.from) != "" {
			continue
		}
		if err := st.store.SetFallbackHome(config.ServiceDegoog, k.from, k.home); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

// saveKeys stores the keys typed in setup: the model's for its provider and
// endpoint, each service's for the address it goes to. The
// addresses of degoog's other keys are recorded before config.yaml has the
// new one. It returns how many it saved before any
// failure.
func saveKeys(st loginState, d setupDraft) (saved int, err error) {
	if sel := d.model.Selection; d.model.Key != "" {
		if err := st.store.Set(sel.Provider, auth.Credential{Key: d.model.Key, BaseURL: sel.BaseURL}); err != nil {
			return saved, err
		}
		saved++
	}
	n, err := saveDegoogHomes(st, d.services)
	if saved += n; err != nil {
		return saved, err
	}
	for _, name := range slices.Sorted(maps.Keys(d.services.Keys)) {
		// Bound to the address it was typed for, not to where the service
		// points after an edit.
		c := d.services.Keys[name]
		if err := st.store.SetService(name, c.Key, c.BaseURL); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

// describeSaved is what a run now uses, and whether its model has its key.
//
// A model with no key was listed as ready beside two checked services,
// with a run as the next step: the run then failed on its first call.
// Only an OpenAI-compatible endpoint is known to need one here; Claude
// may answer through the Claude Code sign-in, which this does not read.
func describeSaved(d setupDraft) (s config.SavedSetup, err error) {
	if d.backups.asked {
		// Loading for a run would run the command behind each backup's key.
		return config.DescribeSetup()
	}
	cfg, err := config.Load()
	if err != nil {
		return s, err
	}
	return config.SavedSetup{Setup: cfg.Describe(), Keyed: cfg.Provider == "claude" || strings.TrimSpace(cfg.OpenAIAPIKey) != ""}, nil
}

// setupDone says what a run now uses, read back the way a run reads it, and
// what is left to do.
func setupDone(out io.Writer, st loginState, d setupDraft) {
	s, err := describeSaved(d)
	if err != nil {
		fmt.Fprintf(out, "\nsaved, but the configuration does not load: %v\n", err)
		return
	}
	unkeyed := ""
	if !s.Keyed {
		unkeyed = "   (no API key yet)"
	}
	fmt.Fprintln(out, "\nA run now uses:")
	fmt.Fprintf(out, "  %-8s %s%s\n", "model", modelLabel(s.Setup), unkeyed)
	if d.model.Note != "" {
		fmt.Fprintf(out, "  %-8s note: %s\n", "", d.model.Note)
	}
	if d.backups.asked {
		fmt.Fprintf(out, "  %-8s %s\n", "fallback", backupsText(backupNames(s.Backups)))
	}
	fmt.Fprintf(out, "  %-8s %s\n", "search", s.Search)
	fmt.Fprintf(out, "  %-8s %s\n", "pages", s.Pages)
	if localDocker(d.services) {
		fmt.Fprintln(out, "\nStart the local search; Docker restarts it from then on:")
		fmt.Fprintf(out, "  docker compose -f %s up -d\n", filepath.Join(st.dir, "docker-compose.yml"))
		fmt.Fprintln(out, "Then give it a few seconds and check that it answers: drsh doctor")
	}
	if !s.Keyed {
		fmt.Fprintln(out, "\nNext: drsh setup, to pick a model and its key   (drsh doctor checks the whole setup)")
	} else {
		fmt.Fprintln(out, "\nNext: drsh -p \"your question\"   (drsh doctor checks the whole setup again)")
	}
	fmt.Fprintln(out, styled(out, setup.Dim, "A drsh serve already running keeps its old setup until it is restarted."))
}

// scriptedSearch is `setup search --engine`: the same choice, checked and
// saved without a terminal. A failed check saves nothing unless --no-check.
func scriptedSearch(cmd *cobra.Command) error {
	st, err := loadSetupState(cmdContext(cmd))
	if err != nil {
		return err
	}
	engine, _ := cmd.Flags().GetString("engine")
	addr, _ := cmd.Flags().GetString("url")
	s := currentServices(st)
	if s, err = withFallback(cmd, st, s, strings.ToLower(strings.TrimSpace(engine))); err != nil {
		return err
	}
	s.SearchAsked, s.Docker, s.Engine = true, false, strings.ToLower(strings.TrimSpace(engine))
	switch s.Engine {
	case "searxng":
		s.SearXNGURL = cmp.Or(strings.TrimSpace(addr), "auto")
	case config.ServiceDegoog:
		if s.DegoogURL = strings.TrimRight(cmp.Or(strings.TrimSpace(addr), s.DegoogURL), "/"); s.DegoogURL == "" {
			return errors.New("--engine degoog needs --url, e.g. http://localhost:4444")
		}
	case config.EngineOpenSERP:
		if s.OpenSERPURL = strings.TrimRight(cmp.Or(strings.TrimSpace(addr), s.OpenSERPURL), "/"); s.OpenSERPURL == "" {
			return errors.New("--engine openserp needs --url, e.g. http://localhost:7000")
		}
		if fromStdin, _ := cmd.Flags().GetBool("key-stdin"); fromStdin {
			return errors.New("--engine openserp takes no key: leave out --key-stdin")
		}
		return scriptedSave(cmd, st, s)
	case config.ServiceExa, config.ServiceTavily, config.ServiceBrave, "off":
	default:
		return fmt.Errorf("--engine %q: want searxng, degoog, openserp, exa, tavily, brave or off", engine)
	}
	if s.Engine != "searxng" && s.Engine != "off" {
		if s, err = scriptedServiceKey(cmd, st, s, s.Engine); err != nil {
			return err
		}
	}
	return scriptedSave(cmd, st, s)
}

// scriptedFallback is `setup search --fallback` alone: the engine stays.
func scriptedFallback(cmd *cobra.Command) error {
	for _, f := range []string{"url", "key-stdin"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("--%s goes with --engine; --fallback uses the addresses and keys already saved", f)
		}
	}
	st, err := loadSetupState(cmdContext(cmd))
	if err != nil {
		return err
	}
	s := currentServices(st)
	list, _ := cmd.Flags().GetString("fallback")
	if s.Engine == "off" && !clearsFallback(list) {
		return errors.New("search is off, so nothing falls back: turn it on first, drsh setup search --engine <name>")
	}
	if s, err = withFallback(cmd, st, s, s.Engine); err != nil {
		return err
	}
	return scriptedSave(cmd, st, s)
}

// clearsFallback reports whether --fallback's list asks for no engine.
func clearsFallback(list string) bool {
	return slices.Contains([]string{"off", "none"}, strings.ToLower(strings.TrimSpace(list)))
}

// withFallback is s with --fallback's engines behind engine, unchanged
// without the flag. Each must have what it needs already.
func withFallback(cmd *cobra.Command, st loginState, s setup.Services, engine string) (setup.Services, error) {
	if !cmd.Flags().Changed("fallback") {
		return s, nil
	}
	list, _ := cmd.Flags().GetString("fallback")
	names := agent.FallbackNames(list, engine)
	if len(names) == 0 && !clearsFallback(list) {
		return s, fmt.Errorf("--fallback %q names no engine besides %s (off for none)", list, cmp.Or(engine, "searxng"))
	}
	for _, name := range names {
		if err := fallbackReady(st, s, name); err != nil {
			return s, err
		}
	}
	// An empty list alone reads as public SearXNG's automatic fallback.
	s.Fallback, s.FallbackOff, s.FallbackAsked = strings.Join(names, ","), len(names) == 0, true
	return s, nil
}

// fallbackReady is what engine name still needs before it can be a fallback.
func fallbackReady(st loginState, s setup.Services, name string) error {
	switch name {
	case "searxng":
		if s.SearXNGUnset {
			return errors.New("--fallback searxng needs searxng_url in config.yaml (or SEARXNG_URL): your instance, or auto for public ones")
		}
	case config.ServiceDegoog:
		if s.DegoogURL == "" {
			return errors.New("--fallback degoog needs degoog_url in config.yaml (or DEGOOG_URL), e.g. http://localhost:4444")
		}
	case config.EngineOpenSERP:
		if s.OpenSERPURL == "" {
			return errors.New("--fallback openserp needs openserp_url in config.yaml (or OPENSERP_URL), e.g. http://localhost:7000")
		}
	case config.ServiceExa, config.ServiceTavily, config.ServiceBrave:
		base := map[string]string{config.ServiceExa: agent.ExaURL, config.ServiceTavily: agent.TavilyURL, config.ServiceBrave: agent.BraveURL}[name]
		if keyMark(st, name, base) == "" {
			return fmt.Errorf("--fallback %s needs its key: set %s_API_KEY, or choose it in drsh setup search, which stores one", name, strings.ToUpper(name))
		}
	default:
		return fmt.Errorf("--fallback %q: want searxng, degoog, openserp, exa, tavily or brave, or off for none", name)
	}
	return nil
}

// scriptedScraper is `setup scraper --scraper`.
func scriptedScraper(cmd *cobra.Command) error {
	st, err := loadSetupState(cmdContext(cmd))
	if err != nil {
		return err
	}
	name, _ := cmd.Flags().GetString("scraper")
	addr, _ := cmd.Flags().GetString("url")
	s := currentServices(st)
	if s.Engine == "off" {
		return errors.New("search is off: the URLs the model suggests are fetched with the scraper already set, the built-in reader by default; to choose one, turn search on first: drsh setup search --engine <name>")
	}
	s.ScraperAsked, s.Scraper = true, strings.ToLower(strings.TrimSpace(name))
	switch s.Scraper {
	case "direct", "none":
		return scriptedSave(cmd, st, s)
	case config.ServiceFirecrawl:
		if s.FirecrawlURL = strings.TrimRight(strings.TrimSpace(addr), "/"); s.FirecrawlURL == "" {
			return errors.New("--scraper firecrawl needs --url, e.g. http://localhost:3002 or " + agent.FirecrawlURL)
		}
	case config.ServiceExa, config.ServiceTavily:
	default:
		return fmt.Errorf("--scraper %q: want direct, none, firecrawl, exa or tavily", name)
	}
	if s, err = scriptedServiceKey(cmd, st, s, s.Scraper); err != nil {
		return err
	}
	return scriptedSave(cmd, st, s)
}

// scriptedServiceKey takes the service's key from stdin with --key-stdin. Without
// it the stored or environment key is kept, and a hosted service with none
// is an error before any request; a degoog or a self-hosted Firecrawl may
// need none.
func scriptedServiceKey(cmd *cobra.Command, st loginState, s setup.Services, service string) (setup.Services, error) {
	s.Keys = map[string]auth.Credential{}
	base := map[string]string{config.ServiceExa: agent.ExaURL, config.ServiceTavily: agent.TavilyURL, config.ServiceBrave: agent.BraveURL}[service]
	switch service {
	case config.ServiceFirecrawl:
		base = s.FirecrawlURL
	case config.ServiceDegoog:
		base = s.DegoogURL
	}
	if fromStdin, _ := cmd.Flags().GetBool("key-stdin"); fromStdin {
		b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 64<<10))
		if err != nil {
			return s, err
		}
		key := strings.TrimSpace(string(b))
		if key == "" {
			return s, errors.New("no key on stdin")
		}
		s.Keys[service] = auth.Credential{Key: key, BaseURL: base}
		return s, nil
	}
	hosted := service != config.ServiceDegoog && (service != config.ServiceFirecrawl || auth.SameEndpoint(base, agent.FirecrawlURL))
	if hosted && keyMark(st, service, base) == "" {
		return s, fmt.Errorf("%s needs a key: echo \"$KEY\" | drsh setup %s ... --key-stdin", serviceTitle(service), cmd.Name())
	}
	return s, nil
}

func scriptedSave(cmd *cobra.Command, st loginState, s setup.Services) error {
	if note := degoogKeyStays(st, s); note != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "%s\n\n", setup.Hang(note, outWidth(cmd.OutOrStdout()), 0))
	}
	d := setupDraft{services: s, asked: sections{search: s.SearchAsked, scraper: s.ScraperAsked}}
	full, _ := settings(d.services)
	if overrides := config.SearchOverrides(full); len(overrides) > 0 {
		writeOverrides(cmd.OutOrStdout(), "", overrides, 0)
		fmt.Fprintln(cmd.OutOrStdout())
	}
	if noCheck, _ := cmd.Flags().GetBool("no-check"); !noCheck {
		ok, needsKey := checkServices(cmdContext(cmd), cmd.OutOrStdout(), st, d)
		if needsKey && (s.SearchAsked || s.FallbackAsked) { // --key-stdin is the scraper's key otherwise
			return errors.New("check failed, nothing saved: give the key with --key-stdin")
		}
		if !ok {
			return errors.New("check failed, nothing saved (--no-check saves without it)")
		}
	}
	return saveSetup(cmd.OutOrStdout(), st, d)
}
