package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/limit"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// Deps carries everything a command needs.
type Deps struct {
	Assistant func() (agent.Assistant, error) // built lazily, one per run
	// Vision builds the assistant doctor's image check asks: the model
	// without search or a page reader, whose broken settings are not its own.
	Vision func() (agent.Assistant, error)
	Config config.Config
	// Limits keeps the limits 429s taught a run for the next one; the zero
	// Store keeps nothing, as in tests.
	Limits limit.Store
}

// New builds the root CLI command. A command runs on one load of the
// configuration, however often it asks; serve, which outlives an edit to
// it, calls load for each thing it does.
func New(load func() (Deps, error)) *cobra.Command {
	live := load
	load = sync.OnceValues(load)
	root := &cobra.Command{
		Use:          "drsh",
		Short:        "AI-powered deep research agent",
		SilenceUsage: true,
		PreRunE:      validateResearchFlags,
	}

	// A question is a flag on the root, not a subcommand: `drsh -p "..."`.
	root.RunE = func(cmd *cobra.Command, _ []string) error {
		if !slices.ContainsFunc([]string{"prompt", "replay", "replay-offline", "plan", "plan-only", "clarify-only", "resume", "resume-latest", "refine", "revisit", "kb"}, cmd.Flags().Changed) {
			return bare(cmd, load)
		}
		// Closed after the done line, which the spool's copy needs too.
		if tee := teeLive(cmd); tee != nil {
			defer tee.close()
		}
		res, err := research(cmd, load)
		if res.Cancelled {
			fmt.Fprintln(cmd.ErrOrStderr(), cancelNote("cancelled", res.Checkpoint))
		}
		if jsonl, _ := cmd.Flags().GetBool("jsonl"); jsonl {
			ui.JSONL{W: cmd.OutOrStdout()}.Emit(doneEvent(res, err))
		}
		if err != nil || res.Cancelled {
			return err
		}
		return offerQuestions(cmd, load, res)
	}
	root.Flags().StringP("prompt", "p", "", "the question to research")
	root.Flags().StringP("output", "o", "", "write report to file")
	root.Flags().Int("sources", 0, "sources to gather per sub-agent (0 = --mode tier default)")
	// The flag was called --depth when the value capped a run's total sources.
	// Scripts and older docs still pass that name, so it keeps working.
	root.Flags().Int("depth", 0, "deprecated alias for --sources")
	_ = root.Flags().MarkDeprecated("depth", "use --sources")
	// Both at once named two budgets, and --sources won whatever their
	// order on the line, with nothing said.
	root.MarkFlagsMutuallyExclusive("depth", "sources")
	// The depth's help is the one every surface shows: written here by hand,
	// it said less than the start screen, the serve page and Pi did.
	mode, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), ui.SettingMode)
	root.Flags().String("mode", "standard", mode.Help)
	root.Flags().Int("topics", 0, "plan exactly this many sub-topics, 1-8 (0 = the planner chooses, up to the --mode tier's)")
	root.Flags().Bool("no-follow-ups", false, "skip the follow-up round: analyse what the planned searches found")
	conflicts, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), ui.SettingConflicts)
	root.Flags().String("resolve-conflicts", "auto", conflicts.Help+" auto | on | off")
	academic, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), ui.SettingAcademic)
	root.Flags().String("academic", "auto", academic.Help+" auto | on | off")
	root.Flags().String("format", "standard", "report format: standard | brief | detailed | table")
	root.Flags().Int("words", 0, "the report's explanation in about this many words (0 = the --format's); sets --pages to auto")
	root.Flags().Int("pages", 0, fmt.Sprintf("the PDF in about this many pages, citations included, 1-%d (0 = auto); a target the"+
		" report meets only where the evidence has that much to say; sets --words to auto", agent.MaxReportPages))
	root.Flags().String("images", "off", "include licensed, vision-verified report images: on | off")
	root.Flags().String("tables", "auto", "how much of the report is in tables: auto (the --format's) | none | some | many")
	root.Flags().String("columns", "", columnsHelp)
	root.Flags().String("clarify", "auto", "before planning, ask what the question leaves open: auto (only when it does) | off")
	root.Flags().Int("concurrency", 0, "searches at once, 1 up to the configured concurrency (0 = that value); below 3 it also limits model calls")
	addBudgetFlags(root)
	root.Flags().String("effort", "auto", "cap how hard each pipeline phase reasons: auto (per-phase config) | none | minimal | low | medium | high | xhigh | max")
	root.Flags().Bool("clarify-only", false, "ask the clarifying questions, print them (as the clarify event under --jsonl) and stop before planning")
	root.Flags().String("answers", "", "plan for these answers instead of asking: the JSON --clarify-only printed, with \"answers\" filled in, inline or in a file (- reads stdin)")
	root.Flags().String("reports", "reports", "directory for the .md / .pdf / .json artifacts")
	root.Flags().Bool("jsonl", false, "emit machine-readable JSONL events instead of the live UI")
	root.Flags().Bool("no-color", false, "disable ANSI colour")
	root.Flags().Bool("no-fullscreen", false, "draw a bare drsh's start screen, pickers and brief under the shell's output, not on the terminal's alternate screen")
	root.Flags().BoolP("silent", "s", false, "suppress the live UI; print only the report")
	// --detach released the live display while the run kept the terminal,
	// which read as backgrounding a run that was not. The display is no
	// longer released; scripts that pass the flag keep working.
	root.Flags().Bool("detach", false, "deprecated: does nothing")
	_ = root.Flags().MarkDeprecated("detach", "the live display is no longer released")
	// Both write to stdout. Together they interleaved a rendered Markdown
	// report with the event stream, leaving the machine-readable output
	// unparseable, so the combination is rejected instead of guessed at.
	root.MarkFlagsMutuallyExclusive("silent", "jsonl")
	root.Flags().Bool("trace", false, "also write <report>.trace.json: the plan, every search result and each model phase's prompt and output")
	root.Flags().String("replay", "", "re-run the model phases without searching, given a trace file or its run folder")
	// A replay's question is the recorded one; a second question would be
	// answered from evidence gathered for another.
	root.MarkFlagsMutuallyExclusive("prompt", "replay")
	root.Flags().Bool("plan-only", false, "make the plan, print it (as the plan event under --jsonl) and stop before searching")
	root.Flags().String("plan", "", "run a plan written by --plan-only, edited or not, instead of planning (- reads stdin)")
	// A plan carries its own question, depth and budget. Taking them from
	// flags as well would leave two answers to each, and a replay carries
	// its recorded plan.
	for _, other := range []string{"prompt", "replay", "mode", "sources", "depth", "plan-only", "topics", "no-follow-ups", "resolve-conflicts", "academic",
		"format", "words", "pages", "tables", "columns", "images", "clarify", "clarify-only", "answers"} {
		root.MarkFlagsMutuallyExclusive("plan", other)
	}
	root.MarkFlagsMutuallyExclusive("plan-only", "replay")
	// The questions come before the plan, so a run that stops at them makes
	// none; with answers in hand there is nothing left to ask.
	for _, other := range []string{"plan-only", "replay", "answers"} {
		root.MarkFlagsMutuallyExclusive("clarify-only", other)
	}
	// The report flags are not among them: a replay writes the report again,
	// live, and the recorded evidence can be written up in another shape.
	// A replay runs its sub-agents one at a time whatever is asked, so two
	// replays of one trace see the same evidence.
	for _, other := range []string{"topics", "no-follow-ups", "resolve-conflicts", "academic", "clarify", "answers", "concurrency"} {
		root.MarkFlagsMutuallyExclusive("replay", other)
	}
	root.Flags().StringSlice("domains", nil, "research only these sites (comma-separated); each is checked before planning")
	// A replay searches nothing to confine, and a plan or a checkpoint
	// carries the list it was made with.
	for _, other := range []string{"replay", "plan"} {
		root.MarkFlagsMutuallyExclusive("domains", other)
	}
	root.Flags().String("resume", "", "continue an interrupted run from its checkpoint (<reports>/*.partial.json), without searching again what it searched")
	root.Flags().Bool("resume-latest", false, "resume the newest unlocked checkpoint in --reports")
	root.MarkFlagsMutuallyExclusive("resume", "resume-latest")
	// A checkpoint carries the question, the confirmed plan, its tier and
	// budget, and the searches already made.
	for _, other := range []string{"prompt", "replay", "plan", "plan-only", "mode", "sources", "depth", "domains",
		"topics", "no-follow-ups", "resolve-conflicts", "academic", "format", "words", "pages", "tables", "columns", "images", "clarify", "clarify-only", "answers"} {
		root.MarkFlagsMutuallyExclusive("resume", other)
		root.MarkFlagsMutuallyExclusive("resume-latest", other)
	}
	refineFlag(root)
	root.Flags().StringArray("revisit", nil, fmt.Sprintf("read again, live, a page an earlier run saved: a capture ID from drsh kb search (repeatable, up to %d)", ui.MaxRevisits))
	root.Flags().String("kb", "", "folder the --revisit capture IDs are looked up in (default: --reports)")
	// The pages are chosen for a new plan: one handed in, a checkpoint or
	// a trace carries its own, and --clarify-only makes no plan.
	for _, other := range []string{"plan", "resume", "resume-latest", "replay", "clarify-only"} {
		root.MarkFlagsMutuallyExclusive("revisit", other)
	}

	replayOfflineFlag(root)

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "write default config files (to set everything up: drsh setup)",
		Args:  cobra.NoArgs,
		RunE:  runInit,
	}
	initCmd.Flags().Bool("docker", false, "also write a docker-compose.yml for a local SearXNG")

	root.AddCommand(setupCmd(),
		initCmd,
		doctorCmd(load),
		settingsCmd(load),
		configCmd(),
		loginCmd(),
		modelCmd(),
		logoutCmd(),
		serveCmd(live),
		mcpCmd(live),
		demoCmd(),
		viewCmd(),
		askCmd(load),
		reshapeCmd(load),
		exportCmd(),
		auditCmd(),
		verifyCmd(),
		kbCmd(),
		updateCmd(),
		listCmd(load),
		deleteCmd(),
	)
	return root
}

// Execute runs root on args. Cobra reads a question typed without -p as a
// command it does not know, so that refusal is followed by where a question
// goes. It is said after cobra's own error, not through root.Args: that is
// checked only once the flags parse, and "drsh docter --only model" would
// fail on the flag and lose cobra's suggestion.
func Execute(ctx context.Context, root *cobra.Command, args []string) error {
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return nil
	}
	// Find fails only on a word at the root that names no command.
	if _, _, unknown := root.Find(args); unknown != nil {
		root.PrintErrln(`To ask a question, put it in quotes after -p: drsh -p "your question"`)
	}
	return err
}

// Cobra checks flag groups after PreRunE, before RunE can write a done event.
func validateResearchFlags(cmd *cobra.Command, _ []string) error {
	jsonl, _ := cmd.Flags().GetBool("jsonl")
	if !jsonl {
		return nil
	}
	err := cmd.ValidateFlagGroups()
	if err != nil {
		ui.JSONL{W: cmd.OutOrStdout()}.Emit(doneEvent(ui.RunResult{}, err))
	}
	return err
}

// LoadDeps loads the configuration commands run on. A session's /model
// loads it again.
func LoadDeps() (Deps, error) { return depsFrom(config.Load) }

// loadModelDeps loads what doctor --only model and --only vision run on: the
// model and its key, without running the commands that print the search
// services' keys. A variable so a test can hand it a model.
var loadModelDeps = func() (Deps, error) { return depsFrom(config.LoadModel) }

// loadScraperDeps loads what doctor --only scraper runs on: the page reader
// and its key, without running the commands that print the model's and the
// search engines' keys. A variable for the same reason.
var loadScraperDeps = func() (Deps, error) { return depsFrom(config.LoadScraper) }

func depsFrom(load func() (config.Config, error)) (Deps, error) {
	cfg, err := load()
	if err != nil {
		return Deps{}, err
	}
	ui.SetPDFFonts(cfg.PDFFonts)
	cfg.Pricing = pricing(cfg.Config, catalog.Cached(catalog.CacheDir()))
	// A fresh assistant per call: it accumulates token usage and served
	// models, and `serve` launches one run after another in one process.
	// The saved limits are a cache: with no cache directory there are
	// none, and each run learns its limits alone.
	path, _ := limit.DefaultPath()
	return Deps{
		Assistant: func() (agent.Assistant, error) { return agent.New(cfg.Config) },
		Vision:    func() (agent.Assistant, error) { return agent.NewModelOnly(cfg.Config) },
		Config:    cfg,
		Limits:    limit.Store{Path: path},
	}, nil
}

// loadOnChange calls load again only when mark has changed since the last
// load that worked. A failure is not kept: a locked password manager is
// unlocked without any file changing.
func loadOnChange(mark func() string, load func() (Deps, error)) func() (Deps, error) {
	var (
		mu     sync.Mutex
		loaded bool
		last   string
		kept   Deps
	)
	return func() (Deps, error) {
		mu.Lock()
		defer mu.Unlock()
		// Taken before the load: a file written during it changes the next.
		now := mark()
		if loaded && now == last {
			return kept, nil
		}
		d, err := load()
		if err != nil {
			return Deps{}, err
		}
		loaded, last, kept = true, now, d
		return d, nil
	}
}

// runInit writes the config files and, with --docker, a local SearXNG setup.
func runInit(cmd *cobra.Command, _ []string) error {
	dir, created, err := config.Init()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(created) == 0 {
		fmt.Fprintf(out, "config dir %q already configured; nothing to write\n", dir)
	} else {
		// Each file is listed by its absolute path, so the reader can open
		// it from wherever they are.
		fmt.Fprintln(out, "wrote:")
		for _, f := range created {
			if abs, err := filepath.Abs(f); err == nil {
				f = abs
			}
			fmt.Fprintf(out, "  - %s\n", f)
		}
	}
	if docker, _ := cmd.Flags().GetBool("docker"); docker {
		if err := initDocker(out, dir); err != nil {
			return err
		}
	}
	// The key comes last: it is the step every first run needs, so it is
	// the one left on screen.
	if envFile := filepath.Join(dir, ".env"); slices.Contains(created, envFile) {
		fmt.Fprintln(out, "\nSet up the model, web search and page extraction: drsh setup")
		fmt.Fprintln(out, "(a free OpenRouter key, no card: "+keyURL+")")
		fmt.Fprintln(out, "then run: drsh -p \"your question\"")
	}
	return nil
}

// initDocker writes the local SearXNG setup into the config dir, points
// config.yaml at it, and says the one command left. Writing to config.yaml
// (rather than .env) keeps later `drsh setup search` changes in control.
func initDocker(out io.Writer, dir string) error {
	created, err := config.InitDocker(dir)
	if err != nil {
		return err
	}
	for _, f := range created {
		fmt.Fprintf(out, "  - %s\n", f)
	}
	pointed, err := config.UseLocalSearXNG(dir)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	local := pointed
	if pointed {
		fmt.Fprintf(out, "  - %s: search_engine=searxng, searxng_url=%s\n", cfgPath, config.LocalSearXNG)
	} else if local, err = config.PointsAtLocalSearXNG(dir); err != nil {
		return err
	} else if local {
		// A second init --docker finds its own settings: saying "already
		// configures search" there read as if another choice were in the way.
		fmt.Fprintf(out, "  - %s already points at the local SearXNG\n", cfgPath)
	} else {
		fmt.Fprintf(out, "  - %s already configures search; left as it is\n", cfgPath)
	}
	warnDockerEnv(out, dir, local)
	fmt.Fprintln(out, "\nStart the local search; Docker restarts it from then on:")
	fmt.Fprintf(out, "  docker compose -f %s up -d\n", filepath.Join(dir, "docker-compose.yml"))
	fmt.Fprintln(out, "then check it: drsh doctor")
	fmt.Fprintln(out, "Full page text is already read by the built-in HTML and PDF reader; for JS-rendered pages or complex PDFs add Firecrawl (from its own repository) or LiteParse: "+agent.ServicesDoc)
	return nil
}

// warnDockerEnv says what the environment changes about the setup init
// --docker leaves. The variables can override the local SearXNG on a re-run
// too, so that warning follows the settings (local), not whether this run
// wrote them. An unreadable .env stops every run, whatever is configured, but
// not init: its files are written and right.
func warnDockerEnv(out io.Writer, dir string, local bool) {
	overrides, err := config.SearchOverridesIn(dir, config.SearchSettings{Engine: "searxng", SearXNGURL: config.LocalSearXNG})
	if err != nil {
		fmt.Fprintf(out, "\nWarning: %v\nIts variables were not checked for overrides of the search settings, and runs will stop until the file is fixed.\n", err)
	}
	if local && len(overrides) > 0 {
		fmt.Fprintln(out)
		writeOverrides(out, "", overrides, 0)
	}
}

// doctorCmd checks what a run depends on; --domains adds a source list's
// preflight, the proof a list works before any run is started on it, --images
// asks for the vision probe a run with images makes, and --pdf reads one PDF
// instead.
func doctorCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "check the model endpoint, search, scraper and PDF reading a run depends on",
		// A run takes --images on|off, and here it is a switch: "--images off"
		// must be refused, not make the billed probe with "off" ignored.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, _ := cmd.Flags().GetStringSlice("domains")
			domains, err := agent.ParseDomains(raw)
			if err != nil {
				return err
			}
			only, _ := cmd.Flags().GetString("only")
			pdf, _ := cmd.Flags().GetString("pdf")
			if err := validateDoctorFlags(cmd, only, pdf, len(domains) > 0); err != nil {
				return err
			}
			switch only {
			case "model":
				return runModelDoctor(cmd)
			case "vision":
				return runVisionDoctor(cmd)
			case "scraper":
				return runScraperDoctor(cmd)
			}
			images, _ := cmd.Flags().GetBool("images")
			d, err := load()
			if err != nil {
				return doctorLoadError(cmd, err, images)
			}
			if only == "search" {
				return runSearchDoctor(cmd, d)
			}
			if pdf != "" {
				return runPDFDoctor(cmd, d, pdf)
			}
			return runDoctor(cmd, d, domains, images)
		},
	}
	cmd.Flags().StringSlice("domains", nil, "also check that these sites can be searched and read (comma-separated)")
	// --only search is the one check a program offering to set up search
	// waits on (the Pi extension's offer): the model and scraper checks
	// before and after it added up to 20s each to a question about search.
	cmd.Flags().String("only", "", "run one check alone: model | search | scraper | vision (model includes a local server's context; scraper includes PDF reading and the browser; vision is one small model request, two after a misread, unless a pass is cached)")
	cmd.Flags().Bool("images", false, "also check that the model can see images, with report_images off too (one small model request, two after a misread, unless a pass is cached)")
	cmd.Flags().String("pdf", "", "only read the PDF at this URL as a run would, and show what was read (no model request)")
	cmd.Flags().Bool("json", false, "print one JSON document (see docs/usage.md)")
	return cmd
}

// validateDoctorFlags refuses the checks that run alone beside another.
func validateDoctorFlags(cmd *cobra.Command, only, pdf string, domains bool) error {
	if !slices.Contains([]string{"", "model", "search", "scraper", "vision"}, only) {
		return fmt.Errorf("--only: unknown check %q (want model, search, scraper or vision)", only)
	}
	if only != "" && domains {
		return fmt.Errorf("--only %[1]s checks %[1]s alone; --domains is a check of its own", only)
	}
	images, _ := cmd.Flags().GetBool("images")
	if images && only != "" && only != "vision" {
		return fmt.Errorf("--only %[1]s checks %[1]s alone; for the image check alone use --only vision", only)
	}
	if !cmd.Flags().Changed("pdf") {
		return nil
	}
	if only != "" || images || cmd.Flags().Changed("domains") {
		return errors.New("--pdf reads one PDF and checks nothing else; run it without --only, --images and --domains")
	}
	if u, err := url.Parse(pdf); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("--pdf takes an http or https URL: a run reads no local files")
	}
	return nil
}

// settingsCmd prints the run settings as JSON, at the values a run started
// now would take: the list the terminal and the serve page draw their
// controls from, with each option's flag. An integration outside Go (the Pi
// extension) builds its controls from it, so it carries no copy of the
// tiers, counts or the instant bundle to drift. search_source is where
// searches go (agent.Config.SearchSource), read from the configuration: the
// extension decides its local-search offer from it without a query.
// max_tokens and max_cost_usd are the configured spending caps, 0 for none.
// run_pages says that serve can open a page on one run for the program that
// started it: a build of the tree has no version to tell that by.
// harness_costs says that this drsh counts the costs a harness reports, so
// that a dollar cap can stop a run on the harness's model.
func settingsCmd(load func() (Deps, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "settings",
		Short: "print the run settings, their choices and flags, as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := load()
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(struct {
				Settings     []ui.Setting `json:"settings"`
				SearchSource string       `json:"search_source"`
				// The engines asked when that one fails (search_fallback).
				SearchFallback []string `json:"search_fallback,omitempty"`
				MaxTokens      int64    `json:"max_tokens"`
				MaxCostUSD     float64  `json:"max_cost_usd"`
				// Whether this drsh has serve --managed and POST /api/open.
				RunPages bool `json:"run_pages"`
				// Whether this drsh reads DEEP_RESEARCH_HARNESS_COSTS.
				HarnessCosts bool `json:"harness_costs"`
			}{ui.Settings(defaultSettings(d.Config)), d.Config.SearchSource(), d.Config.Fallbacks(),
				d.Config.Budget.MaxTokens, d.Config.Budget.MaxCostUSD, true, true})
		},
	}
}

// serveCmd runs the browser UI on this machine.
func serveCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve [run.json | run-folder | --latest]",
		Short: "launch and audit runs from a page on localhost",
		Long: "Serves a page to launch runs and audit them, and opens it in the browser. With a finished\n" +
			"run's folder or .json it opens on that run, and serves the reports directory the run was saved in unless\n" +
			"--reports names one. Use --latest to open the most recently saved or asked-about run in --reports.",
		Args: serveArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkBudget(cmd, Deps{}); err != nil {
				return err
			}
			reports, page, err := serveTarget(cmd, args)
			if err != nil {
				return err
			}
			load := serveBudget(cmd, load)
			// A config that does not load fails here, not as every launch's
			// done line.
			d, err := load()
			if err != nil {
				return err
			}
			addr, _ := cmd.Flags().GetString("addr")
			noOpen, _ := cmd.Flags().GetBool("no-open")
			log := cmd.ErrOrStderr()
			notice := serveNotice(cmd, d.Config)
			ctx := cmd.Context()
			if managed, _ := cmd.Flags().GetBool("managed"); managed {
				var stop context.CancelFunc
				ctx, stop = untilClosed(ctx, cmd.InOrStdin())
				defer stop()
			}
			ready := func(url string) {
				// A live server gives its base address before any /api/open.
				if page == "" {
					sayReady(cmd, map[string]string{"url": url})
				}
				url += page
				serveBanner(log, url, reports, d.Config.Describe(), notice.line(), wantsColor(log, false))
				opened := false
				if !noOpen {
					opened = openPage(url, log)
				}
				if page != "" {
					sayReady(cmd, map[string]any{"url": url, "opened": opened})
				}
			}
			talks := newWebTalks(load, reports, log)
			// A run and a question load the configuration themselves, so a
			// "!command" key is as fresh as a run from the terminal has it.
			// The page's own views ask often and send no key: they load
			// again only when a file changed, not to run that command.
			shown := loadOnChange(config.Fingerprint, load)
			models := &webModels{load: shown}
			kbBase := webKBBase(reports)
			return web.Serve(ctx, addr, reports, webRun(load, reports, log),
				web.Hooks{
					Ask:        talks.ask,
					Chat:       talks.turns,
					LastAsked:  ui.LastAsked,
					RunFilters: web.RunFilters{Modes: depthTiers(), Confidences: listConfidences},
					RunID:      webRunID,
					Info:       webInfo(shown),
					Plan:       webPlanHook(shown),
					Vision:     func(ctx context.Context) error { return verifyWebVision(ctx, shown) },
					Models:     models.list,
					SetModel:   models.pick,
					Pin:        webPin(load),
					Edit:       talks.edit,
					Active:     talks.active,
					Delete:     talks.delete,
					KBSearch:   webKBSearch(kbBase),
					KBShow:     webKBShow(kbBase),
					KBCheck:    webKBCheck(kbBase),
					KBCapture:  webKBCapture(kbBase),
					Revisit:    webRevisitCheck(kbBase),
					Locked:     webCheckpointLocked,
					Lock:       webCheckpointLock,
					LiveDir:    webLiveDir(d.Config, log),
					Open:       func(url string) (bool, error) { return openBrowser(url) },
				},
				ready)
		},
	}
	cmd.Flags().String("addr", "127.0.0.1:7777", "address to listen on")
	addLatestFlag(cmd)
	cmd.Flags().String("reports", "reports", "directory for the .md / .pdf / .json artifacts, which the page lists and can delete; with a run.json, the one it was saved in")
	cmd.Flags().Bool("no-open", false, "do not open the page in the default browser")
	addServeBudgetFlags(cmd)
	cmd.Flags().Bool("managed", false, "for a program that runs serve: print the page's address as JSON on stdout, and stop when stdin closes")
	_ = cmd.Flags().MarkHidden("managed")
	return cmd
}

// untilClosed is ctx, ended once in is closed: a serve --managed lives as
// long as the pipe the program that started it holds, so that program being
// killed leaves no server behind, on Windows too.
func untilClosed(ctx context.Context, in io.Reader) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		_, _ = io.Copy(io.Discard, in)
		cancel()
	}()
	return ctx, cancel
}

// sayReady gives the program running serve --managed the page's address on
// stdout, one JSON line: the banner is for people, and changes.
func sayReady(cmd *cobra.Command, ready any) {
	if managed, _ := cmd.Flags().GetBool("managed"); managed {
		_ = json.NewEncoder(cmd.OutOrStdout()).Encode(ready)
	}
}

// openPage opens the page in the browser. Failing to is not serve failing:
// the URL is named again, for the reader to open by hand: the banner may
// have scrolled off, or gone to a log the reader is not looking at.
func openPage(url string, log io.Writer) bool {
	if opened, err := openBrowser(url); err != nil {
		_, _ = fmt.Fprintf(log, "  could not open a browser (%v); open %s\n", err, url)
	} else if !opened {
		_, _ = fmt.Fprintf(log, "  no display to open a browser on; open %s\n", url)
	} else {
		return true
	}
	return false
}

// heldLock hands a checkpoint lock acquired synchronously by drsh serve's
// POST /api/run handler to the in-process --resume command, ensuring it is
// released once even if the command fails before taking ownership.
type heldLock struct {
	mu sync.Mutex
	lk *replay.CheckpointLock
}

func (h *heldLock) take() *replay.CheckpointLock {
	h.mu.Lock()
	defer h.mu.Unlock()
	lk := h.lk
	h.lk = nil
	return lk
}

func (h *heldLock) release(removeLock bool) {
	lk := h.take()
	if lk == nil {
		return
	}
	if removeLock {
		lk.ReleaseAndRemoveLock()
		return
	}
	lk.Release()
}

func webCheckpointLocked(root *os.Root, name string) bool {
	return replay.CheckpointLockedInRoot(root, name)
}

func webCheckpointLock(root *os.Root, name string) (any, func(bool), bool, error) {
	lk, err := replay.LockCheckpointInRoot(root, name)
	if errors.Is(err, replay.ErrCheckpointLocked) {
		return nil, nil, true, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	h := &heldLock{lk: lk}
	return h, h.release, false, nil
}

// webInfo describes the setup a run launched now uses.
func webInfo(load func() (Deps, error)) web.InfoFunc {
	return func() (any, error) {
		d, err := load()
		if err != nil {
			return nil, err
		}
		// The settings go with the setup: the page draws its controls from
		// them, at the values a run started now would take.
		return struct {
			agent.Setup
			Settings    []ui.Setting `json:"settings"`
			MaxRevisits int          `json:"max_revisits"`
		}{d.Config.Describe(), ui.Settings(defaultSettings(d.Config)), ui.MaxRevisits}, nil
	}
}

// webPlan is the page review's edit: the plan read as --plan reads it, the
// setting applied as the terminal brief's key applies it, and the budget
// per sub-agent the brief shows.
func webPlanHook(load func() (Deps, error)) web.PlanFunc {
	return func(ctx context.Context, raw json.RawMessage, key, value string, caps web.Caps) (any, error) {
		return webPlan(ctx, pageBudget(load, caps), raw, key, value)
	}
}

func webPlan(ctx context.Context, load func() (Deps, error), raw json.RawMessage, key, value string) (any, error) {
	p, err := ui.ReadPlan(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if key != "" {
		edited, err := ui.ApplyToPlan(p, key, value)
		if err != nil {
			return nil, err
		}
		if edited.Report.Images && !edited.Instant && !edited.Depth.IsInstant() {
			checked, spent, err := checkWebVision(ctx, load, edited)
			if err != nil {
				err = web.ImageCheckError{Err: err}
			}
			if err != nil && !spent {
				return nil, err
			}
			if err != nil {
				// The plan before the edit, carrying what the probe spent:
				// a failed probe is billed all the same, and the page keeps
				// that cost for the run (see web.PlanFunc).
				before := *p
				before.Cost = checked.Cost
				return web.PlanSpent{Plan: reviewedPlan(&before), Cost: before.Cost}, err
			}
			if spent {
				return web.PlanSpent{Plan: reviewedPlan(checked), Cost: checked.Cost}, nil
			}
			edited = checked
		}
		p = edited
	}
	return reviewedPlan(p), nil
}

// reviewedPlan is p as the review shows it: with the budget per sub-agent
// and the review's settings.
func reviewedPlan(p *ui.Plan) any {
	return struct {
		*ui.Plan
		PerTopic int          `json:"per_topic"`
		Settings []ui.Setting `json:"settings"`
	}{p, p.PerTopic(), ui.ReviewSettings(p)}
}

// checkWebVision checks images under the plan's effort cap and the page's
// spending caps, counting the check in the plan's cost.
func checkWebVision(ctx context.Context, load func() (Deps, error), p *ui.Plan) (*ui.Plan, bool, error) {
	if load == nil {
		return p, false, nil
	}
	d, err := load()
	if err != nil {
		return p, false, err
	}
	a, err := pickAssistant(d)
	if err != nil {
		return p, false, err
	}
	applyBudget(a, d.Config.Budget)
	applyEffort(a, p.Effort)
	return ui.CheckVision(ctx, a, p)
}

// verifyWebVision is the start screen's image check, made before there is a
// run.
func verifyWebVision(ctx context.Context, load func() (Deps, error)) error {
	if load == nil {
		return nil
	}
	d, err := load()
	if err != nil {
		return err
	}
	a, err := pickAssistant(d)
	if err != nil {
		return err
	}
	return agent.VerifyVision(ctx, a)
}

// pinnedDeps is the context key of what webPin loaded.
type pinnedDeps struct{}

// webPin loads a run's configuration into its context, before the page shows
// the run: loaded as it started, a run waiting for another load went on the
// model picked meanwhile, which the menu had said was for the next one.
func webPin(load func() (Deps, error)) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		d, err := load()
		return context.WithValue(ctx, pinnedDeps{}, func() (Deps, error) { return d, err })
	}
}

// webRun is a launch from the page: the same command as
// `drsh --jsonl -p ...`, run in-process with the stream going to the
// page. Reusing the command keeps one path for validation, the run deadline,
// the history record and the done line on every outcome.
func webRun(load func() (Deps, error), reports string, stderr io.Writer) web.RunFunc {
	return func(ctx context.Context, r web.Request, w io.Writer) {
		load := load
		if pinned, ok := ctx.Value(pinnedDeps{}).(func() (Deps, error)); ok {
			load = pinned
		}
		d, err := load()
		if err != nil {
			ui.JSONL{W: w}.Emit(doneEvent(ui.RunResult{}, err))
			return
		}
		args, in, err := webArgs(r, reports, d.Config)
		if err != nil {
			ui.JSONL{W: w}.Emit(doneEvent(ui.RunResult{}, err))
			return
		}
		out := &wroteTo{Writer: w}
		// The run keeps the configuration its settings were read against,
		// whatever is saved from here on.
		cmd := New(func() (Deps, error) { return d, nil })
		cmd.SetArgs(args)
		cmd.SetIn(in)
		cmd.SetOut(out)
		cmd.SetErr(stderr)
		// RunE ends every run it starts on a done line, which carries the
		// error to the page. A failure before RunE (a flag that does not
		// parse) writes nothing, and the page would wait on a run that never
		// began.
		cmd.SilenceErrors = true
		if err := cmd.ExecuteContext(context.WithValue(inProcess(ctx), fitsCeiling{}, true)); err != nil && !out.wrote {
			ui.JSONL{W: w}.Emit(doneEvent(ui.RunResult{}, err))
		}
	}
}

// fitsCeiling is the context key of a run from the page, whose resume takes
// the configured concurrency when its checkpoint's is above it. Lowering it
// refuses the checkpoint elsewhere, with --concurrency to answer that; the
// page's Resume button has nothing to answer with.
type fitsCeiling struct{}

// fitCeiling lowers a resumed plan's concurrency for such a run.
func fitCeiling(ctx context.Context, d Deps, st start) {
	if ctx == nil { // a session's command, run without Execute
		return
	}
	if fits, _ := ctx.Value(fitsCeiling{}).(bool); fits && st.resume != "" && st.plan != nil {
		st.plan.Concurrency = min(st.plan.Concurrency, configuredConcurrency(d))
	}
}

// webArgs is the command line for a page's request. An edited plan goes in
// on stdin (--plan=-): it carries its own question, depth and budget.
func webArgs(r web.Request, reports string, cfg config.Config) ([]string, io.Reader, error) {
	if r.Resume != "" {
		// web accepts only a checkpoint's bare name in the reports directory.
		args := []string{"--jsonl", "--resume=" + filepath.Join(reports, r.Resume), "--reports=" + reports}
		return append(args, webCapArgs(r.Caps)...), strings.NewReader(""), nil
	}
	if r.Reshape != "" {
		// web accepts only a run's name in the reports directory, bare or in
		// its folder ("<stem>/<stem>.json"); joined
		// to it, and after "--", it cannot read as a flag.
		args, err := webSettingArgs(r.Settings, cfg)
		if err != nil {
			return nil, nil, err
		}
		args = append([]string{"reshape", "--jsonl"}, args...)
		return append(args, "--", filepath.Join(reports, r.Reshape)), strings.NewReader(""), nil
	}
	if len(r.Plan) > 0 {
		args := append([]string{"--jsonl", "--plan=-", "--reports=" + reports}, webCapArgs(r.Caps)...)
		if r.PlanOnly || r.Refine != "" {
			// Asked for either way: a step with no change is refused rather
			// than run as the plan's launch, and a change never dropped.
			args = append(args, "--refine="+r.Refine)
		}
		return args, bytes.NewReader(r.Plan), nil
	}
	if r.Refine != "" {
		return nil, nil, errors.New("refine changes a plan: none was sent")
	}
	// --flag=value: a question that starts with "-" is still the value.
	args := []string{"--jsonl", "--prompt=" + r.Question, "--reports=" + reports}
	settingArgs, err := webSettingArgs(r.Settings, cfg)
	if err != nil {
		return nil, nil, err
	}
	args = append(args, settingArgs...)
	args = append(args, webCapArgs(r.Caps)...)
	if len(r.Domains) > 0 {
		args = append(args, "--domains="+strings.Join(r.Domains, ","))
	}
	revisitArgs, err := webRevisitArgs(r, reports)
	if err != nil {
		return nil, nil, err
	}
	args = append(args, revisitArgs...)
	if r.PlanOnly {
		args = append(args, "--plan-only")
	}
	if r.ClarifyOnly {
		args = append(args, "--clarify-only")
	}
	if len(r.Answers) > 0 {
		args = append(args, "--answers="+string(r.Answers))
	}
	return args, strings.NewReader(""), nil
}

// webSettingArgs turns each setting choice into its CLI flag through the one
// mapping the terminal's /commands use, at cfg's settings so concurrency's
// ceiling matches the configured value.
func webSettingArgs(chosen map[string]string, cfg config.Config) ([]string, error) {
	all := ui.Settings(defaultSettings(cfg))
	var args []string
	for _, s := range all {
		v, ok := chosen[s.Key]
		if !ok {
			continue
		}
		name, val, err := s.Flag(v)
		if err != nil {
			return nil, err
		}
		args = append(args, "--"+name+"="+val)
	}
	for k := range chosen {
		if _, ok := ui.SettingFor(all, k); !ok {
			return nil, fmt.Errorf("unknown setting %q", k)
		}
	}
	return args, nil
}

// webRevisitArgs validates r.Revisit and returns the --revisit/--kb flags.
// --revisit is mutually exclusive with --clarify-only, so during the clarify
// step the IDs stay on the start event for launchPlan to send on plan_only.
func webRevisitArgs(r web.Request, reports string) ([]string, error) {
	if len(r.Revisit) == 0 {
		return nil, nil
	}
	if len(r.Revisit) > ui.MaxRevisits {
		return nil, fmt.Errorf("--revisit: %d pages, at most %d", len(r.Revisit), ui.MaxRevisits)
	}
	if r.Settings[ui.SettingMode] == "instant" {
		return nil, errors.New("an instant run reads no page again: it is not fact-checked, and a revisited page is evidence to check; pick another --mode, or drop --revisit")
	}
	ids := make([]string, 0, len(r.Revisit))
	for _, raw := range r.Revisit {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, errors.New("--revisit: empty capture ID")
		}
		ids = append(ids, id)
	}
	if r.ClarifyOnly {
		return nil, nil
	}
	args := make([]string, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, "--revisit="+id)
	}
	return append(args, "--kb="+reports), nil
}

// wroteTo records whether anything was written through it.
type wroteTo struct {
	io.Writer
	wrote bool
}

func (w *wroteTo) Write(p []byte) (int, error) {
	w.wrote = true
	return w.Writer.Write(p)
}

// keyURL is where a first-time user gets a free OpenRouter key.
//
// The hint leads with `drsh setup`, which stores the key; the .env
// line stays for those who keep keys in the environment.
const keyURL = "https://openrouter.ai/keys"

// pickAssistant builds the assistant. One that cannot be built is an error
// that says how to get a key, never a stub run that researched nothing.
func pickAssistant(d Deps) (agent.Assistant, error) {
	a, err := d.Assistant()
	if err != nil {
		return nil, keyHint(d, err)
	}
	return a, nil
}

// keyHint says how to get a key, under the error of a model that could not
// be reached without one. Provider claude's error names its own ways in.
func keyHint(d Deps, err error) error {
	// A search setting that cannot work is not a model key problem, and the
	// login hint under it sent the reader to fix a key that already worked.
	if d.Config.Provider == "claude" || errors.Is(err, agent.ErrSearchConfig) {
		return err
	}
	return fmt.Errorf("%w\n  Pick a provider and store its key: drsh setup\n"+
		"  (free OpenRouter key, no card: %s; or set OPENAI_API_KEY in .env)", err, keyURL)
}

// sourceBudget is the per-sub-agent source budget: the config value unless a
// flag overrides it. --depth is the old name for --sources and still works.
func sourceBudget(cmd *cobra.Command, d Deps) int {
	sources := d.Config.SourcesPerTopic
	for _, name := range []string{"depth", "sources"} { // never both
		if cmd.Flags().Changed(name) {
			sources, _ = cmd.Flags().GetInt(name)
		}
	}
	return sources
}

// subTopics is the exact sub-topic count asked for: the config value unless
// --topics overrides it, 0 for the planner's choice.
func subTopics(cmd *cobra.Command, d Deps) int {
	if cmd.Flags().Changed("topics") {
		n, _ := cmd.Flags().GetInt("topics")
		return max(n, 0) // the start screen shows it before checkCounts refuses it
	}
	return d.Config.SubTopics
}

// noFollowUps reports whether the follow-up round is off for this run: the
// flag when given, either way, else the config's.
func noFollowUps(cmd *cobra.Command, d Deps) bool {
	if cmd.Flags().Changed("no-follow-ups") {
		off, _ := cmd.Flags().GetBool("no-follow-ups")
		return off
	}
	return d.Config.NoFollowUps
}

// resolveConflicts is the run's conflict round setting: the flag when given,
// else the config's. "" is auto.
func resolveConflicts(cmd *cobra.Command, d Deps) (string, error) {
	if !cmd.Flags().Changed("resolve-conflicts") {
		return d.Config.ResolveConflicts, nil
	}
	v, _ := cmd.Flags().GetString("resolve-conflicts")
	c, err := agent.ParseResolveConflicts(v)
	if err != nil {
		return "", fmt.Errorf("--resolve-conflicts: %w", err)
	}
	return c, nil
}

// academicPapers is the run's paper search setting, read as resolveConflicts
// reads its own.
func academicPapers(cmd *cobra.Command, d Deps) (string, error) {
	if !cmd.Flags().Changed("academic") {
		return d.Config.Academic, nil
	}
	v, _ := cmd.Flags().GetString("academic")
	c, err := agent.ParseAcademic(v)
	if err != nil {
		return "", fmt.Errorf("--academic: %w", err)
	}
	return c, nil
}

// reportSpec is the run's report shape: base (the config's, or a trace's)
// with each report flag given over its own field, so a replay asked for
// --words keeps the format it recorded.
func reportSpec(cmd *cobra.Command, base ui.ReportSpec) (ui.ReportSpec, error) {
	if cmd.Flags().Changed("format") {
		base.Format, _ = cmd.Flags().GetString("format")
	}
	words, pages := cmd.Flags().Changed("words"), cmd.Flags().Changed("pages")
	// Words and pages are one length asked two ways. Given for this run,
	// one replaces the other's default (the config's, or the run reshaped);
	// both given, positive, are refused by Normalized.
	if words {
		base.Words, _ = cmd.Flags().GetInt("words")
		if base.Words > 0 && !pages {
			base.Pages = 0
		}
	}
	if pages {
		base.Pages, _ = cmd.Flags().GetInt("pages")
		if base.Pages > 0 && !words {
			base.Words = 0
		}
	}
	if cmd.Flags().Changed("tables") {
		base.Tables, _ = cmd.Flags().GetString("tables")
	}
	if cmd.Flags().Changed("columns") {
		if err := setColumns(cmd, &base); err != nil {
			return base, err
		}
	}
	if cmd.Flags().Changed("images") {
		v, _ := cmd.Flags().GetString("images")
		if v != "on" && v != "off" {
			return base, errors.New("--images must be on or off")
		}
		base.Images = v == "on"
	}
	return base.Normalized()
}

// columnsHelp is --columns on every command that takes it.
const columnsHelp = "the columns of the table format's table, comma-separated (\"Price,License\"): the program writes it from the" +
	" checked claims; selects --format table"

// setColumns puts --columns on base. They are the table format's, so that is
// chosen with them; one given beside it that has no table is a contradiction.
func setColumns(cmd *cobra.Command, base *ui.ReportSpec) error {
	base.Columns, _ = cmd.Flags().GetString("columns")
	if strings.Trim(base.Columns, ", \t") == "" {
		return nil
	}
	flag := func(name string) string {
		if !cmd.Flags().Changed(name) {
			return ""
		}
		v, _ := cmd.Flags().GetString(name)
		return strings.ToLower(strings.TrimSpace(v))
	}
	switch {
	case flag("format") != "" && flag("format") != "table":
		return fmt.Errorf("--columns is for --format table, not %s", flag("format"))
	case flag("tables") == "none":
		return errors.New("--columns asks for a table and --tables none for none")
	}
	base.Format = "table"
	if base.Tables == "none" {
		base.Tables = ""
	}
	return nil
}

// runSettings are the run's settings: the config's, with the flags over
// them. The terminal's start screen shows them and ui.Options takes them. A
// report flag that does not parse is runResearch's to report; here it
// leaves the config's shape.
func runSettings(cmd *cobra.Command, d Deps) ui.RunSettings {
	mode, _ := cmd.Flags().GetString("mode")
	report, err := reportSpec(cmd, d.Config.Report)
	if err != nil {
		report = d.Config.Report
	}
	p, _ := cmd.Flags().GetInt("concurrency")
	effort, _ := runEffort(cmd)
	conflicts, _ := resolveConflicts(cmd, d) // checkRun refuses one that does not parse
	academic, _ := academicPapers(cmd, d)
	rs := ui.RunSettings{ResolveConflicts: conflicts, Academic: academic, Mode: mode, SubTopics: subTopics(cmd, d), Sources: sourceBudget(cmd, d), NoFollowUps: noFollowUps(cmd, d),
		Report: report, NoClarify: noClarify(cmd, d), Concurrency: max(p, 0), MaxConcurrency: d.Config.Concurrency, Effort: effort}
	// The instant tier is every option at its least, over the config's
	// values and the flags alike (warnInstantIgnores names the flags).
	if implied, err := rs.WithImplied(); err == nil {
		rs = implied
	}
	return rs
}

// settingGiven reports whether the setting key's flag was given, the
// deprecated --depth standing for --sources.
func settingGiven(cmd *cobra.Command, key string) bool {
	s, ok := ui.SettingFor(ui.Settings(ui.RunSettings{}), key)
	return ok && (cmd.Flags().Changed(s.FlagName()) || key == ui.SettingSources && cmd.Flags().Changed("depth"))
}

// noClarify is whether the run asks no clarifying questions: the flag's
// choice, else the config's.
func noClarify(cmd *cobra.Command, d Deps) bool {
	if cmd.Flags().Changed("clarify") {
		v, _ := cmd.Flags().GetString("clarify")
		return strings.EqualFold(strings.TrimSpace(v), "off")
	}
	return d.Config.NoClarify
}

// answers are the --answers handed in, nil when none were: the JSON itself,
// a file holding it, or stdin for "-", as --plan reads a plan. JSON is told
// from a path by its opening brace: the page and older scripts pass it
// inline, and what --clarify-only -o wrote is a file. Read once, by
// runStart: stdin read a second time is empty.
func answers(cmd *cobra.Command) (*ui.Clarified, error) {
	if !cmd.Flags().Changed("answers") {
		return nil, nil
	}
	raw, _ := cmd.Flags().GetString("answers")
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		b, err := readAnswersFile(cmd, raw)
		if err != nil {
			return nil, fmt.Errorf("--answers: %w", err)
		}
		raw = string(b)
	}
	c, err := ui.ParseAnswers(raw)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// readAnswersFile reads the answers file at path, or stdin for "-".
func readAnswersFile(cmd *cobra.Command, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(cmd.InOrStdin())
	}
	return os.ReadFile(path)
}

// defaultSettings are the settings a run started now with no flags takes,
// the ones the serve page opens on.
func defaultSettings(c config.Config) ui.RunSettings {
	return ui.RunSettings{Mode: "standard", SubTopics: c.SubTopics, Sources: c.SourcesPerTopic, NoFollowUps: c.NoFollowUps,
		ResolveConflicts: c.ResolveConflicts, Academic: c.Academic,
		Report: c.Report, NoClarify: c.NoClarify, MaxConcurrency: c.Concurrency}
}

// setSetting sets a setting chosen on the start screen as its flag, so every
// run the session starts after takes it, as a flag given on the command
// line would.
func setSetting(cmd *cobra.Command, cfg config.Config, key, value string) error {
	s, ok := ui.SettingFor(ui.Settings(defaultSettings(cfg)), key)
	if !ok {
		return fmt.Errorf("unknown setting %q", key)
	}
	name, val, err := s.Flag(value)
	if err != nil {
		return err
	}
	return cmd.Flags().Set(name, val)
}

// runDeadline is the whole-run budget, defaulted when unconfigured.
func runDeadline(d Deps) time.Duration {
	if d.Config.RunTimeout > 0 {
		return d.Config.RunTimeout
	}
	return config.DefaultRunTimeout
}

// research loads the config and runs the question. It is split from RunE so
// every way a run can end, a config that does not load included, reaches the
// done event.
func research(cmd *cobra.Command, load func() (Deps, error)) (ui.RunResult, error) {
	if latest, _ := cmd.Flags().GetBool("resume-latest"); latest {
		dir, _ := cmd.Flags().GetString("reports")
		path, err := latestCheckpoint(dir)
		if err != nil {
			return ui.RunResult{}, err
		}
		if err := cmd.Flags().Set("resume", path); err != nil {
			return ui.RunResult{}, err
		}
	}
	if cmd.Flags().Changed("replay-offline") {
		return replayOffline(cmd)
	}
	question, _ := cmd.Flags().GetString("prompt")
	d, err := load()
	if err != nil {
		return ui.RunResult{}, err
	}
	return runResearch(cmd, d, question)
}

// replayFlag is the trace a run replays, by --replay or --replay-offline, ""
// for neither.
func replayFlag(cmd *cobra.Command) string {
	live, _ := cmd.Flags().GetString("replay")
	offline, _ := cmd.Flags().GetString("replay-offline")
	return cmp.Or(live, offline)
}

// replayOfflineFlag adds --replay-offline, which refuses what --replay does.
// It is called once every flag it names is defined, as cobra requires.
func replayOfflineFlag(root *cobra.Command) {
	root.Flags().String("replay-offline", "", "run a trace again with the model answers it recorded: no model, search, key or network, given a trace file or its run folder")
	for _, other := range []string{"replay", "prompt", "plan", "plan-only", "clarify-only", "topics", "no-follow-ups", "resolve-conflicts", "academic",
		"clarify", "answers", "concurrency", "domains", "resume", "resume-latest", "refine", "revisit"} {
		root.MarkFlagsMutuallyExclusive("replay-offline", other)
	}
}

// offerQuestions has a run watched in the terminal take questions about it,
// except an offline replay: it read no configuration, which they need.
func offerQuestions(cmd *cobra.Command, load func() (Deps, error), res ui.RunResult) error {
	if cmd.Flags().Changed("replay-offline") {
		return nil
	}
	d, _ := load()
	drawn, plain := prompts(cmd)
	return askAfter(cmd, d, res.JSONPath, (drawn || plain) && !res.KeysHeld, plain)
}

// replayOffline runs a trace again on its own answers. It loads no
// configuration: that resolves keys, runs key commands and can fetch the model
// catalog, and a replay that needs none of them must work without them. What
// the recorded run was configured with that matters here is in its trace.
func replayOffline(cmd *cobra.Command) (ui.RunResult, error) {
	arg := replayFlag(cmd)
	if arg == "" {
		return ui.RunResult{}, errors.New("--replay-offline needs a trace file or a run folder")
	}
	path, err := fileInRun(arg, ".trace.json", "trace")
	if err != nil {
		return ui.RunResult{}, err
	}
	t, err := replay.Load(path)
	if err != nil {
		return ui.RunResult{}, err
	}
	parent := cmd.Context()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	offline, err := replay.NewOffline(t, cancel)
	if err != nil {
		return ui.RunResult{}, err
	}
	cmd.SetContext(ctx)
	defer cmd.SetContext(parent)
	d := Deps{Assistant: func() (agent.Assistant, error) { return offline, nil }}
	d.Config.FactCheckMaxCalls = t.Offline.FactCheckMaxCalls
	res, err := runResearch(cmd, d, "")
	if miss := offline.Missed(); miss != nil {
		// Stopped by the miss, not by the reader.
		res.Cancelled = false
		return res, fmt.Errorf("%w; the run now makes a call the recorded one did not: record a new trace, or use --replay to ask the model", miss)
	}
	if n := offline.Substituted(); n > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %d model %s sent a prompt the trace does not have, and got the recorded answer to an earlier version of it\n",
			n, map[bool]string{true: "call", false: "calls"}[n == 1])
	}
	return res, err
}

// doneEvent is the last line of a --jsonl run: how it ended and the files it
// wrote. An incomplete run also returns an error, so it is told apart from a
// failed one by the report it still delivered.
func doneEvent(res ui.RunResult, err error) ui.Event {
	e := ui.Event{Type: ui.Done, Time: time.Now(), Status: "complete", Artifacts: res.Paths(), Checkpoint: res.Checkpoint,
		Answers: res.AnswersPath}
	switch {
	case res.Report != nil && res.Report.Error != "":
		e.Status = "incomplete"
	case err != nil:
		e.Status = "failed"
	case res.Cancelled:
		e.Status = "cancelled"
	}
	if err != nil {
		e.Detail = err.Error()
	}
	return e
}

// checkCounts refuses a negative --topics, --sources or --depth, which ran
// as 0, at a size nobody asked for. Checked before a trace is read: runStart
// puts the trace's budget in --sources, and one recorded from a negative
// count must still resume and replay.
func checkCounts(cmd *cobra.Command) error {
	for _, f := range []struct{ name, want string }{
		{"topics", fmt.Sprintf("1 to %d, or 0 for the planner's choice", ui.MaxSubTopics)},
		{"sources", "1 or more, or 0 for the --mode tier's"},
		{"depth", "1 or more, or 0 for the --mode tier's"},
	} {
		if n, _ := cmd.Flags().GetInt(f.name); n < 0 && cmd.Flags().Changed(f.name) {
			return fmt.Errorf("--%s %d: want %s", f.name, n, f.want)
		}
	}
	return nil
}

// checkRun refuses a question or a setting the run cannot take. A misspelt
// tier used to fall through to standard without a word, so "--mode deeep"
// ran a study the reader never asked for.
func checkRun(cmd *cobra.Command, d Deps, question string) error {
	// An empty question plans nothing, and the run would still spend its
	// model calls writing a report about nothing.
	if strings.TrimSpace(question) == "" {
		return errors.New("the question is empty")
	}
	mode, _ := cmd.Flags().GetString("mode")
	if _, err := ui.ParseDepthMode(mode); err != nil {
		return err
	}
	if n := subTopics(cmd, d); n > ui.MaxSubTopics {
		return fmt.Errorf("%d sub-topics asked for: at most %d", n, ui.MaxSubTopics)
	}
	if v, _ := cmd.Flags().GetString("clarify"); !slices.Contains([]string{"auto", "off"}, strings.ToLower(strings.TrimSpace(v))) {
		return fmt.Errorf("--clarify %q: want auto or off", v)
	}
	if _, err := runEffort(cmd); err != nil {
		return fmt.Errorf("--effort %w", err)
	}
	if _, err := resolveConflicts(cmd, d); err != nil {
		return err
	}
	if _, err := academicPapers(cmd, d); err != nil {
		return err
	}
	_, err := reportSpec(cmd, d.Config.Report)
	return err
}

// checkConcurrency refuses a concurrency above the configured one, from the
// flag or a plan handed in, before any model call or search: the configured
// value is a ceiling a run, or an agent driving one, may only stay under. A
// negative one is told its range: raising the ceiling would not allow it.
func checkConcurrency(cmd *cobra.Command, d Deps, st start) error {
	ceiling := configuredConcurrency(d)
	fix := fmt.Sprintf("at most %d, the configured concurrency; raise concurrency in config.yaml or DEEP_RESEARCH_CONCURRENCY to allow more", ceiling)
	p, _ := cmd.Flags().GetInt("concurrency")
	if p < 0 {
		return fmt.Errorf("--concurrency %d: want at least 1 and at most %d, or 0 for the configured concurrency", p, ceiling)
	}
	if p > ceiling {
		return fmt.Errorf("--concurrency %d: %s", p, fix)
	}
	// A flag given beside the plan replaces its value, so only an unreplaced
	// one is held to the ceiling: a checkpoint made before the config was
	// lowered resumes with --concurrency under it.
	if p == 0 && st.plan != nil && st.plan.Concurrency > ceiling {
		return fmt.Errorf("the plan's concurrency %d: %s", st.plan.Concurrency, fix)
	}
	return nil
}

// configuredConcurrency is the ceiling: the configured concurrency, or the
// default without one.
func configuredConcurrency(d Deps) int {
	return cmp.Or(max(d.Config.Concurrency, 0), ui.DefaultConcurrency)
}

// effectiveConcurrency is how many sub-agents the run searches with: the
// flag's, else the plan's, else the configured value. A replay runs one at
// a time whatever is asked: sub-agents running at once race for the pages
// several searches return, and two replays of one trace then saw different
// evidence.
func effectiveConcurrency(cmd *cobra.Command, d Deps, st start) int {
	if st.replay {
		return 1
	}
	return requestedConcurrency(cmd, d, st)
}

// requestedConcurrency is the concurrency asked for, replay or not: the
// flag's (an instant run's 1 included), the plan's, or the configured one.
func requestedConcurrency(cmd *cobra.Command, d Deps, st start) int {
	if st.plan != nil && st.plan.Instant {
		return 1 // instant holds it there, a flag's included (concurrencyOnPlan)
	}
	if p := runSettings(cmd, d).Concurrency; p > 0 && (st.plan == nil || cmd.Flags().Changed("concurrency")) {
		return p
	}
	if st.plan != nil && st.plan.Concurrency > 0 {
		return st.plan.Concurrency
	}
	return configuredConcurrency(d)
}

// throttle starts the assistant's limits for the run: model calls up to the
// fact-check's fan-out, or the concurrency when it is below the default;
// searches up to the concurrency. A replay keeps the model limit at what was
// asked, not its one-at-a-time sub-agents, and leaves search's alone: it
// searches nothing. It returns what settles the saved limits at the run's end.
// lowerLimits brings the run's limits down to a final plan's lower
// concurrency, n: the model limit to its ceiling at n, the search limit to
// n. Taken from the assistant before instrument wraps it.
func lowerLimits(a agent.Assistant) func(n int) {
	l, ok := a.(interface{ LowerLimits(model, search int) })
	if !ok {
		return nil
	}
	return func(n int) { l.LowerLimits(ui.ModelCeiling(n), n) }
}

func throttle(a agent.Assistant, cmd *cobra.Command, d Deps, st start) func(clean bool) {
	t, ok := a.(interface {
		Throttle(agent.Throttling)
		CloseLimits()
	})
	if !ok {
		return func(bool) {}
	}
	top := configuredConcurrency(d)
	t.Throttle(agent.Throttling{
		ModelCeiling: ui.ModelCeiling(requestedConcurrency(cmd, d, st)), ModelTop: ui.ModelCeiling(top),
		SearchCeiling: effectiveConcurrency(cmd, d, st), SearchTop: top,
		Store: d.Limits, NoSearch: st.replay,
	})
	return func(clean bool) {
		if clean {
			t.CloseLimits()
		}
	}
}

// checkInstant refuses an instant run with no web search: the model would
// write the findings it then answers from, and an answer in one unchecked
// call from what the model recalls is what instant runs promise not to be.
// A replay is exempt: it answers from the searches it recorded.
func checkInstant(cmd *cobra.Command, d Deps, st start) error {
	rs := runSettings(cmd, d)
	on := rs.Instant()
	if st.plan != nil {
		on = st.plan.Instant
	}
	if revisiting, _ := cmd.Flags().GetStringArray("revisit"); on && len(revisiting) > 0 {
		return errors.New("an instant run reads no page again: it is not fact-checked, and a revisited page is evidence to check; pick another --mode, or drop --revisit")
	}
	if on && !st.replay && !d.Config.SearchEnabled() {
		return errors.New("an instant run answers from a web search, and search is off: set search_engine (drsh setup), or pick another --mode")
	}
	return nil
}

// warnInstantIgnores says which flags given beside --mode instant are
// ignored, being for settings instant holds at their least. It is no part of
// checkInstant: checkStart evaluates every check whichever one refuses, and
// the warning then said --images was ignored in a run refused for it.
func warnInstantIgnores(cmd *cobra.Command, d Deps, st start) {
	rs := runSettings(cmd, d)
	if st.plan != nil || !rs.Instant() {
		return
	}
	var ignored []string
	for k := range ui.Implied(ui.Settings(rs)) {
		if settingGiven(cmd, k) {
			s, _ := ui.SettingFor(ui.Settings(rs), k)
			ignored = append(ignored, "--"+s.FlagName())
		}
	}
	if len(ignored) > 0 {
		slices.Sort(ignored)
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: --mode instant runs every option at its least; ignoring %s\n", strings.Join(ignored, ", "))
	}
}

// searchOff reports a run with no web search to answer an instant plan
// from. A replay has its recorded searches.
func searchOff(d Deps, st start) bool { return !d.Config.SearchEnabled() && !st.replay }

// noPapers reports whether the run of a plan treats no page as a paper: with no
// web search, which papers are part of, or on auto with a search engine of the
// user's own, as its searches do (tools.SearchTools.OwnEngine). The plan can be
// one made for another engine. A replay does as the recorded run did.
func noPapers(d Deps, st start) func(*ui.Plan) bool {
	return func(p *ui.Plan) bool {
		if st.replay {
			return st.trace.NoPapers
		}
		return !d.Config.SearchEnabled() || p.Academic != "on" && d.Config.OwnEngine()
	}
}

func runResearch(cmd *cobra.Command, d Deps, question string) (res ui.RunResult, err error) {
	st, err := runStart(cmd, d, question)
	if err != nil {
		return ui.RunResult{}, err
	}
	defer st.release()
	question = st.question
	revisits, err := checkStart(cmd, d, question, st)
	if err != nil {
		return ui.RunResult{}, err
	}
	concurrencyOnPlan(cmd, &st)
	effortOnPlan(cmd, &st)
	mode, _ := cmd.Flags().GetString("mode")
	rawDomains, _ := cmd.Flags().GetStringSlice("domains")
	domains, err := agent.ParseDomains(rawDomains)
	if err != nil {
		return ui.RunResult{}, err
	}
	assistant, err := pickAssistant(d)
	if err != nil {
		return ui.RunResult{}, err
	}
	applyEffort(assistant, effectiveEffort(cmd, st))
	// checkStart refused a cap it cannot take.
	budget, _ := runBudget(cmd, d)
	applyBudget(assistant, budget)
	warnUnpricedCap(cmd, assistant)
	closeLimits := throttle(assistant, cmd, d, st)
	// Only a run that finished raises or removes a saved limit: one that
	// failed or was cancelled, maybe before any answer, learned nothing
	// clean. A decrease is saved when it happens, whatever the run's end.
	defer func() { closeLimits(err == nil && !res.Cancelled) }()
	lower := lowerLimits(assistant)
	planOnly, refine := stopsAtPlan(cmd)
	clarifyOnly, _ := cmd.Flags().GetBool("clarify-only")
	given := st.answers
	assistant, rec := instrument(cmd, assistant, &st, planOnly || clarifyOnly, mode, sourceBudget(cmd, d), d.Config.FactCheckMaxCalls)
	defer rec.Close()

	silent, _ := cmd.Flags().GetBool("silent")
	jsonl, _ := cmd.Flags().GetBool("jsonl")
	noColor, _ := cmd.Flags().GetBool("no-color")
	outDir, _ := cmd.Flags().GetString("reports")
	startLive(cmd, d, question, outDir)

	// The agent's own progress lines are the fallback log for a plain pipe.
	// They are suppressed everywhere else: they would tear the live UI's
	// in-place repaint and defeat the point of --silent, and the UI and
	// --jsonl get them as events from ui.Run instead.
	if drawsUI(cmd, silent, jsonl) || silent || jsonl {
		assistant.SetProgress(func(string) {})
	} else {
		assistant.SetProgress(func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", msg) })
	}

	// The whole-run deadline is its own setting. Deriving it from the model
	// call timeout tied it to the one part of a run that is not the slow part:
	// search and scrape dominate the wall clock on a wide plan, so a deep run
	// could expire while every individual model call still had budget.
	parent, stop := stopOnSignal(cmd, drawsUI(cmd, silent, jsonl))
	defer stop()
	ctx, cancel := context.WithTimeout(parent, runDeadline(d))
	defer cancel()

	rs := runSettings(cmd, d)
	res, err = ui.Run(ctx, ui.Options{
		Question:         question,
		Assistant:        assistant,
		DepthMode:        rs.Mode,
		SourcesPerTopic:  rs.Sources,
		SubTopics:        rs.SubTopics,
		NoFollowUps:      rs.NoFollowUps,
		ResolveConflicts: rs.ResolveConflicts,
		Academic:         rs.Academic,
		RunTimeout:       runDeadline(d),
		SearchOff:        searchOff(d, st),
		NoPapers:         noPapers(d, st),
		Report:           rs.Report,
		Replay:           st.replay,
		CapturedImages:   replayImages(st),
		Concurrency:      effectiveConcurrency(cmd, d, st),
		// A flag given with a plan already went on it; an instant run's
		// implied 1 goes on with its plan.
		ChosenConcurrency: rs.Concurrency,
		Effort:            rs.Effort,
		OnConcurrency:     lower,
		FactCheckMaxCalls: d.Config.FactCheckMaxCalls,
		JSONL:             jsonl,
		Quiet:             silent,
		NoColor:           noColor || os.Getenv("NO_COLOR") != "",
		OutDir:            outDir,
		OutRoot:           rec.ServedRoot(),
		// A replay is kept flat in reports/replay, which is read one level deep.
		Flat:        st.replay,
		Input:       cmd.InOrStdin(),
		Stdout:      cmd.OutOrStdout(),
		Stderr:      cmd.ErrOrStderr(),
		Plan:        st.plan,
		PlanOnly:    planOnly,
		Refine:      refine,
		OnPlan:      recordPlan(rec, noPapers(d, st)),
		Domains:     domains,
		Clarify:     !rs.NoClarify,
		ClarifyOnly: clarifyOnly,
		Answers:     given,
		Revisit:     revisits,
		PriorRun:    priorRun(ctx, outDir, rec.CheckpointPath),
		KeyScript:   testKeyScript,
	})
	if err != nil {
		res.Checkpoint = checkpointLeft(rec)
		return res, saveUnplanned(cmd, rec, question, &res, fmt.Errorf("research failed: %w", err))
	}
	if res.Cancelled {
		res.Checkpoint = checkpointLeft(rec)
		return res, nil
	}
	if clarifyOnly || planOnly {
		return res, printStage(cmd, res, jsonl)
	}
	writeTrace(cmd, rec, &res)
	err = finish(cmd, d, rec, res, !st.replay, silent, jsonl)
	// finish removed the checkpoint of a run that finished in full.
	res.Checkpoint = checkpointLeft(rec)
	return res, err
}

// testKeyScript answers a run's prompts from these keys instead of the
// terminal. Only tests set it: a test's stdin is no terminal, and without
// it the clarifying questions are never asked through the CLI.
var testKeyScript string

// saveUnplanned keeps the answers of a run whose plan step failed (a
// spending cap crossed on the clarifier's call refused the planner after
// the reader had answered): they are saved beside the reports, in the
// shape --answers reads, and err says where and how to plan from them. A
// save that fails is said too, and err is still the run's.
func saveUnplanned(cmd *cobra.Command, rec *replay.Recorder, question string, res *ui.RunResult, err error) error {
	if res.Unplanned == nil {
		return err
	}
	reports, _ := cmd.Flags().GetString("reports")
	id, _, _ := strings.Cut(store.NewID(), "-")
	name := ui.Stem(question) + "." + id + ".answers.json"
	path, serr := ui.SaveAnswers(*res.Unplanned, reports, name, servedRoot(cmd, rec))
	if serr != nil {
		return fmt.Errorf("%w\ncould not save your answers: %v", err, serr)
	}
	if path == "" {
		// The file is in the directory drsh serve opened, which the reports
		// path no longer names: no path to it is known, so done.answers
		// names none, and the command carries the answers themselves.
		return fmt.Errorf("%w\nanswers saved as %s in the reports directory drsh serve opened, which %s no longer names\n%s",
			err, name, reports, planAgain(runtime.GOOS, question, inlineAnswers(*res.Unplanned)))
	}
	res.AnswersPath = path
	return fmt.Errorf("%w\nanswers saved: %s\n%s", err, path, planAgain(runtime.GOOS, question, path))
}

// servedRoot is the reports directory drsh serve opened for this run: the
// one its checkpoint is kept in, or the one its launch carries. A step that
// stops at the plan keeps no checkpoint, and its answers were saved by a path
// that can come to name another directory while the planner is called.
func servedRoot(cmd *cobra.Command, rec *replay.Recorder) *os.Root {
	if root := rec.ServedRoot(); root != nil {
		return root
	}
	return web.ServedRoot(cmd.Context())
}

// inlineAnswers is c as --answers takes it inline, the same JSON as the
// saved file on one line.
func inlineAnswers(c ui.Clarified) string {
	if c.Questions == nil {
		c.Questions = []ui.Question{}
	}
	b, _ := json.Marshal(c)
	return string(b)
}

// planAgain is the line that says how to plan from saved answers, on goos. A
// command its reader may not paste into any of the system's shells is said to
// be for the one that passes the question and answers on unchanged.
func planAgain(goos, question, answers string) string {
	if goos != "windows" {
		return fmt.Sprintf("plan from them with: drsh -p %s --answers %s", shellQuote(question), shellQuote(answers))
	}
	return fmt.Sprintf("plan from them %swith: drsh -p %s --answers %s",
		windowsShell(question, answers), windowsQuote(question), windowsQuote(answers))
}

// windowsShell names the shell a command with these arguments, quoted by
// windowsQuote, is for: "" when both cmd and PowerShell pass them unchanged.
// cmd replaces %NAME% inside double quotes too, ends the command at a line
// break and knows no single quotes. PowerShell before 7.3 does not escape a
// double quote, or a backslash before the closing one, for the program.
func windowsShell(args ...string) string {
	shell := ""
	for _, s := range args {
		if strings.Contains(s, `"`) || strings.HasSuffix(s, `\`) && windowsQuote(s) != s {
			return "in PowerShell 7.3 or later "
		}
		if strings.ContainsAny(s, "%\r\n") || strings.HasPrefix(windowsQuote(s), "'") {
			shell = "in PowerShell "
		}
	}
	return shell
}

// shellQuote is s as one word of a Unix shell, so the command printed for the
// reader can be pasted as it is: a question has spaces and quotes.
func shellQuote(s string) string {
	unsafe := func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=+,@", r)
	}
	if s != "" && !strings.ContainsFunc(s, unsafe) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// windowsQuote is shellQuote for the Windows shells. Double quotes make one
// word in both cmd and PowerShell; cmd has no single ones, and split a
// question in them at its spaces. What PowerShell reads inside double quotes
// (it takes curly ones as straight) needs its single quotes, doubled within.
func windowsQuote(s string) string {
	unsafe := func(r rune) bool {
		return !strings.ContainsRune(`abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:\`, r)
	}
	switch {
	case s != "" && !strings.ContainsFunc(s, unsafe):
		return s
	case !strings.ContainsAny(s, "\"$`“”„"):
		return `"` + s + `"`
	}
	return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(s) + "'"
}

// concurrencyOnPlan puts a --concurrency given with a plan or a checkpoint
// on it, over its own: a run made from that plan again keeps it.
func concurrencyOnPlan(cmd *cobra.Command, st *start) {
	if st.plan == nil || st.replay {
		return
	}
	if p, _ := cmd.Flags().GetInt("concurrency"); p > 0 {
		st.plan.Concurrency = p
	}
	// An instant plan runs at 1 whatever it or the flag says (instant holds
	// it there, as the final plan does), and that has to hold before the
	// limits open: an instant plan without the field (written before plans
	// had one), or one switched to instant on the serve page keeping the
	// brief's 2 or 3, checked its domains at that before the final plan
	// lowered anything.
	if st.plan.Instant {
		st.plan.Concurrency = 1
	}
}

// runEffort is the --effort flag's normalized cap, "" for auto.
func runEffort(cmd *cobra.Command) (string, error) {
	v, _ := cmd.Flags().GetString("effort")
	return agent.ParseRunEffort(v)
}

// effortOnPlan puts an explicit --effort given with a plan, checkpoint or
// replay on it, over its own: a refine, checkpoint, emitted plan or replay
// trace keeps the cap the run actually used.
func effortOnPlan(cmd *cobra.Command, st *start) {
	if st.plan == nil || !cmd.Flags().Changed("effort") {
		return
	}
	e, _ := runEffort(cmd)
	st.plan.Effort = e
}

// effectiveEffort is the reasoning effort cap for the run: an explicit
// --effort flag wins (including "auto" to clear a plan's cap), otherwise
// the plan's or checkpoint's carried effort, else "" (auto).
func effectiveEffort(cmd *cobra.Command, st start) string {
	if cmd.Flags().Changed("effort") {
		e, _ := runEffort(cmd)
		return e
	}
	if st.plan != nil {
		return st.plan.Effort
	}
	return ""
}

// applyEffort caps the assistant's pipeline phases before the run starts.
func applyEffort(a agent.Assistant, level string) {
	if level == "" {
		return
	}
	if e, ok := a.(interface{ CapEffort(string) }); ok {
		e.CapEffort(level)
	}
}

// stopsAtPlan reports whether the run ends with its plan, and the change to
// make to the plan it was handed (--refine), which does.
func stopsAtPlan(cmd *cobra.Command) (bool, string) {
	planOnly, _ := cmd.Flags().GetBool("plan-only")
	refine, _ := cmd.Flags().GetString("refine")
	return planOnly || refine != "", refine
}

// checkpointLeft is the checkpoint rec wrote, when it is on disk: one is
// written only once a plan exists, so a run stopped at its questions or its
// plan call has none to resume from.
func checkpointLeft(rec *replay.Recorder) string {
	if !rec.CheckpointExists() || !rec.CheckpointPathMatches() {
		return ""
	}
	return rec.CheckpointPath()
}

// cancelNote is what a cancelled run says: lead, and where its checkpoint
// is kept and how to go on from it, when it has one. It used to say only
// "cancelled", and a reader who stopped a run by mistake ran the question
// again from the start, unaware the searches had been saved. A run stopped
// before its plan was confirmed has no checkpoint, and is told of none.
func cancelNote(lead, checkpoint string) string {
	if checkpoint == "" {
		return lead
	}
	return lead + "\ncheckpoint kept: " + checkpoint +
		"\nresume with: drsh --resume " + checkpoint +
		" (completed web searches are reused; the analysis and fact-check run again)"
}

// finish delivers a run that ended and, once it finished in full, removes its
// checkpoint: nothing is left to resume. A cancelled, failed or incomplete
// run keeps it.
func finish(cmd *cobra.Command, d Deps, rec *replay.Recorder, res ui.RunResult, save, silent, jsonl bool) error {
	if err := deliver(cmd, d, res, save, silent || jsonl); err != nil {
		// An incomplete run keeps its checkpoint, and nothing said so: the
		// reader re-ran the whole question, paying again for every search
		// that had worked. Searches refused by a limit are retried by a
		// resume; the limit itself lifts in minutes.
		if res.Report != nil && res.Report.Error != "" {
			return incompleteRunError(err, rec)
		}
		return err
	}
	// The run's .json is its whole record: what ask, /resume and the page
	// read, its sources in full, where the history keeps a cut. Its write
	// failing was a warning, and the checkpoint, the one other copy, was
	// removed after it: a paid run ended "complete" with nothing to ask
	// about or resume. The Markdown and the PDF are made from the record.
	if res.Report != nil && res.JSONPath == "" {
		return missingRecordError(rec)
	}
	if err := rec.Discard(); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not remove the checkpoint: %v\n", err)
	}
	return nil
}

func incompleteRunError(err error, rec *replay.Recorder) error {
	if p := checkpointLeft(rec); p != "" {
		return fmt.Errorf("%w. Retry only what failed with: drsh --resume %s"+
			" (if searches were rate-limited, wait a few minutes first)", err, p)
	}
	if rec.CheckpointExists() {
		if rec.ServedRoot() != nil {
			return fmt.Errorf("%w. The checkpoint is kept in this server's reports directory; resume it from the page", err)
		}
		return fmt.Errorf("%w. The checkpoint is kept in its moved reports directory", err)
	}
	return err
}

func missingRecordError(rec *replay.Recorder) error {
	if p := checkpointLeft(rec); p != "" {
		return fmt.Errorf("the run's record (.json) could not be saved; its checkpoint is kept: drsh --resume %s", p)
	}
	if rec.CheckpointExists() {
		if rec.ServedRoot() != nil {
			return errors.New("the run's record (.json) could not be saved; its checkpoint is kept in this server's reports directory; resume it from the page")
		}
		return errors.New("the run's record (.json) could not be saved; its checkpoint is kept in its moved reports directory")
	}
	return errors.New("the run's record (.json) could not be saved")
}

// deliver warns about an empty run, saves it to the history and prints it.
// A replay is not saved: it is an experiment on a run the history already
// holds, and saving it would list the same question twice.
func deliver(cmd *cobra.Command, d Deps, res ui.RunResult, save, printed bool) error {
	result := res.Report
	if len(result.Findings) == 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: research produced no findings; the search agent returned nothing usable\n")
	}
	if save {
		// Absolute, so `drsh ask` and deleted-file detection find the run from
		// any later working directory.
		// A path into the directory that replaced the served one is another
		// run's or no file at all: the history then names none.
		path := openedPath(res.JSONPath)
		if res.Moved() {
			path = ""
		}
		if err := saveRun(d, result, path, runDepth(res)); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not save result: %v\n", err)
		}
	}
	if err := printResult(cmd, result, printed); err != nil {
		return err
	}
	// The partial run is saved and printed, but it did not finish: scripts
	// deciding on the exit status must not read it as a complete report.
	if result.Error != "" {
		return fmt.Errorf("research incomplete (the partial report was saved): %s", result.Error)
	}
	return nil
}

// start is where a run comes from: a question, a --plan, a --replay trace
// or a --resume checkpoint.
type start struct {
	question   string
	plan       *ui.Plan
	trace      *replay.Trace
	replay     bool                   // trace is replayed: its searches only, nothing live
	replayPath string                 // resolved trace file, also locates the recorded images
	resume     string                 // the checkpoint being resumed
	lock       *replay.CheckpointLock // held for --resume until instrument takes ownership
	answers    *ui.Clarified          // --answers, read once: from stdin a second read is empty
}

func (s *start) release() {
	s.lock.Release()
	s.lock = nil
}

// lockResume takes ownership of any checkpoint lock already acquired by
// drsh serve's POST /api/run handler, or acquires the OS lock directly before
// loading the checkpoint, so two processes cannot resume the same checkpoint
// at once and an active run's checkpoint cannot be resumed while running.
func (s *start) lockResume(ctx context.Context) error {
	if h, ok := web.CheckpointLock(ctx).(*heldLock); ok {
		if lk := h.take(); lk != nil {
			s.lock = lk
			return nil
		}
	}
	lk, err := replay.LockExistingCheckpoint(s.resume)
	if err != nil {
		return err
	}
	s.lock = lk
	return nil
}

// runStart loads what the run starts from. A trace gives the run its
// question and, unless the flags override them, its depth tier and source
// budget: the recorded results were cut at that budget, and a run at another
// one would not see the same evidence. A replay writes to <reports>/replay:
// its report is named after the same question, and in the reports directory
// itself it would overwrite the report it is meant to be compared against.
func runStart(cmd *cobra.Command, d Deps, question string) (st start, err error) {
	st = start{question: question}
	if err := checkCounts(cmd); err != nil {
		return st, err
	}
	defer func() {
		if err != nil {
			st.release()
		}
	}()
	replayPath := replayFlag(cmd)
	st.resume, _ = cmd.Flags().GetString("resume")
	// A checkpoint only: resumed, a finished run's .trace.json was taken as
	// the checkpoint, written over with the run's progress and deleted when
	// it completed.
	if st.resume != "" && !strings.HasSuffix(st.resume, ".partial.json") {
		return st, fmt.Errorf("--resume takes a checkpoint (<reports>/*.partial.json), not %s; --replay re-runs a trace", st.resume)
	}
	if st.resume != "" {
		if err := st.lockResume(cmd.Context()); err != nil {
			return st, err
		}
	}
	if replayPath != "" || st.resume != "" {
		t, err := st.loadStartTrace(replayPath)
		if err != nil {
			return st, err
		}
		st.trace, st.replay = t, replayPath != ""
		for name, v := range map[string]string{"mode": t.Mode, "sources": strconv.Itoa(t.Sources)} {
			if !cmd.Flags().Changed(name) && v != "" {
				_ = cmd.Flags().Set(name, v)
			}
		}
	}
	if st.replay {
		reports, _ := cmd.Flags().GetString("reports")
		_ = cmd.Flags().Set("reports", filepath.Join(reports, "replay"))
	}
	st.plan, st.question, err = givenPlan(cmd, d, st.trace, question)
	if err != nil {
		return st, err
	}
	fitCeiling(cmd.Context(), d, st)
	st.answers, err = answers(cmd)
	return st, err
}

// loadStartTrace reads the replay or resume trace, reading through st.lock's
// bound os.Root when drsh serve acquired the checkpoint lock on an open root.
func (st *start) loadStartTrace(replayPath string) (*replay.Trace, error) {
	if st.lock.RootBound() {
		return st.lock.Load()
	}
	if replayPath == "" {
		return replay.Load(st.resume)
	}
	path, err := fileInRun(replayPath, ".trace.json", "trace")
	if err != nil {
		return nil, err
	}
	st.replayPath = path
	return replay.Load(path)
}

// givenPlan is the plan the run is handed instead of planning, with the
// question it answers; nil plans afresh for question. A replay runs its
// recorded plan as recorded, at the depth and budget replayTrace put in the
// flags: through the planner it was cut to the tier's sub-topic count,
// dropping any the brief had added.
func givenPlan(cmd *cobra.Command, d Deps, tr *replay.Trace, question string) (*ui.Plan, string, error) {
	if tr != nil {
		mode, _ := cmd.Flags().GetString("mode")
		depth, err := ui.ParseDepthMode(mode)
		if err != nil {
			return nil, "", err
		}
		plan := ui.PlanFor(tr.Question, depth, tr.Plan, sourceBudget(cmd, d))
		plan.NoFollowUps, plan.Scope, plan.Instant, plan.Title = tr.NoFollowUps, tr.Scope, tr.Instant, tr.Title
		if plan.ResolveConflicts, err = agent.ParseResolveConflicts(tr.ResolveConflicts); err != nil {
			return nil, "", fmt.Errorf("trace: resolve_conflicts %w", err)
		}
		if plan.Academic, err = agent.ParseAcademic(tr.Academic); err != nil {
			return nil, "", fmt.Errorf("trace: academic %w", err)
		}
		plan.Questions, plan.Clarifications, plan.Revisit = tr.Questions, tr.Clarifications, tr.Revisit
		// A resumed run keeps the concurrency and effort its run chose; a
		// replay runs its sub-agents one at a time and uses current effort
		// unless --effort overrides.
		if replayFlag(cmd) == "" {
			plan.Concurrency = tr.Concurrency
			if plan.Effort, err = agent.ParseRunEffort(tr.Effort); err != nil {
				return nil, "", fmt.Errorf("resume: effort %w", err)
			}
			// The planning before the interruption is the resumed run's
			// too; a replay measures its own.
			if plan.Cost, err = ui.CheckedCost(tr.PlanCost); err != nil {
				return nil, "", fmt.Errorf("resume: %w", err)
			}
		}
		// Normalized here as a plan file is in ReadPlan: a hand-edited
		// trace's format is input too.
		if plan.Report, err = reportSpec(cmd, tr.Report); err != nil {
			return nil, "", err
		}
		// A resumed run searches live for what it lacks, on the sites it was
		// confined to; a replay searches nothing.
		if replayFlag(cmd) == "" {
			plan.Domains = tr.Domains
		}
		return plan, tr.Question, nil
	}
	path, _ := cmd.Flags().GetString("plan")
	if path == "" {
		return nil, question, nil
	}
	plan, err := readPlanFile(cmd, path)
	if err != nil {
		return nil, "", err
	}
	return plan, plan.Question, nil
}

// readPlanFile reads the plan at path, or stdin for "-".
func readPlanFile(cmd *cobra.Command, path string) (*ui.Plan, error) {
	if path == "-" {
		return ui.ReadPlan(cmd.InOrStdin())
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ui.ReadPlan(f)
}

// printStage writes what a --clarify-only or --plan-only run stopped at.
func printStage(cmd *cobra.Command, res ui.RunResult, jsonl bool) error {
	if res.Clarified != nil {
		return printJSON(cmd, res.Clarified, jsonl)
	}
	return printJSON(cmd, res.Plan, jsonl)
}

// printJSON writes what a stage stopped at as JSON: a plan-only run's plan,
// the input --plan reads back, or a clarify-only run's questions, the input
// --answers does. To -o when given, as it does a report, else to stdout;
// under --jsonl its event already carried it there.
func printJSON[T any](cmd *cobra.Command, v *T, jsonl bool) error {
	if v == nil {
		return nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if out, _ := cmd.Flags().GetString("output"); out != "" {
		// As for a report: written into a directory that did not exist yet,
		// the plan the planner was paid for was lost, and stdout had no copy.
		if dir := filepath.Dir(out); dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		return os.WriteFile(out, append(b, '\n'), 0o644)
	}
	if jsonl {
		return nil
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", b)
	return err
}

// instrument wraps the assistant for the run: the replay player or the
// resume wrapper over the live one, and the recorder that saves the run's
// checkpoint as it goes and writes --trace. A run that will search is
// checkpointed; a replay searches nothing and a plan-only run stops before
// searching. rec is nil when nothing records.
func instrument(cmd *cobra.Command, a agent.Assistant, st *start, planOnly bool, mode string, sources, maxChecks int) (agent.Assistant, *replay.Recorder) {
	switch {
	case st.replay:
		a = replay.Play(a, st.trace)
	case st.resume != "":
		a = replay.Resume(a, st.trace)
	}
	trace, _ := cmd.Flags().GetBool("trace")
	checkpoint := !st.replay && !planOnly
	if !trace && !checkpoint {
		return a, nil
	}
	rec := replay.Record(a, st.question, mode, sources)
	rec.SetFactCheckMaxCalls(maxChecks)
	if st.resume != "" {
		rec.Seed(st.trace)
	}
	if checkpoint {
		warn := func(err error) {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not save the checkpoint, so this run cannot be resumed: %v\n", err)
		}
		path := checkpointPath(cmd, *st)
		if st.lock != nil {
			lk := st.lock
			st.lock = nil
			rec.CheckpointWithLock(path, lk, warn)
		} else if root := web.ServedRoot(cmd.Context()); root != nil {
			rec.CheckpointInRoot(path, root, warn)
		} else {
			rec.Checkpoint(path, warn)
		}
	}
	return rec, rec
}

// checkpointPath is the resumed checkpoint, or a new one beside the run's
// artifacts. The run ID keeps two runs of one question, at once or one
// after another, from writing over each other's progress.
func checkpointPath(cmd *cobra.Command, st start) string {
	if st.resume != "" {
		return st.resume
	}
	reports, _ := cmd.Flags().GetString("reports")
	// drsh serve holds its directory open: making one at a path it was moved
	// from would only leave an empty directory there.
	if web.ServedRoot(cmd.Context()) == nil {
		if err := os.MkdirAll(reports, 0o755); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
		}
	}
	id, _, _ := strings.Cut(store.NewID(), "-")
	return filepath.Join(reports, ui.Stem(st.question)+"."+id+".partial.json")
}

// recordPlan saves the confirmed plan into the recorder: the plan a resumed
// run runs again, with its tier and pinned budget. noPapers is recorded for a
// replay, whose pages are this run's.
func recordPlan(rec *replay.Recorder, noPapers func(*ui.Plan) bool) func(*ui.Plan) {
	if rec == nil {
		return nil
	}
	return func(p *ui.Plan) {
		rec.SetDomains(p.Domains)
		rec.SetNoPapers(noPapers(p))
		rec.SetPlan(p.SubTopics, tracedSettings(p))
	}
}

// tracedSettings are what the trace records of plan beside its sub-topics.
func tracedSettings(p *ui.Plan) replay.PlanSettings {
	return replay.PlanSettings{Mode: p.Depth.Key, Sources: p.PinnedPerTopic, NoFollowUps: p.NoFollowUps, Instant: p.Instant,
		ResolveConflicts: p.ResolveConflicts, Academic: p.Academic,
		Scope: p.Scope, Title: p.Title, Report: p.Report, Questions: p.Questions, Answers: p.Clarifications, Revisit: p.Revisit,
		Concurrency: p.Concurrency, Effort: p.Effort, Cost: p.Cost}
}

// writeTrace saves a recorded run next to its report, named after it.
func writeTrace(cmd *cobra.Command, rec *replay.Recorder, res *ui.RunResult) {
	// Every run that searches records, for its checkpoint; only --trace
	// writes the trace.
	if on, _ := cmd.Flags().GetBool("trace"); !on || rec == nil {
		return
	}
	// Beside the run's .json, the file that names it; a run whose .md
	// failed to write lost its trace with no word.
	stem := strings.TrimSuffix(res.JSONPath, ".json")
	if res.JSONPath == "" {
		stem = strings.TrimSuffix(res.MDPath, ".md")
	}
	if stem == "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: no trace written: the run was not saved")
		return
	}
	if p := res.Plan; p != nil {
		rec.SetPlan(p.SubTopics, tracedSettings(p))
	}
	if res.Report != nil {
		rec.SetStages(res.Report.Stages)
		rec.SetImages(res.Report.Images)
	}
	path := stem + ".trace.json"
	write := func() error { return rec.Write(path) }
	// The .json has the run listed already, and the serve page can delete it
	// before this: the trace was then left with no run. A run with no .json
	// is not listed.
	if res.JSONPath != "" && res.Report != nil {
		write = func() error {
			return ui.BesideRun(res.JSONPath, func() error {
				if reportGone(res.JSONPath, res.Report.Timestamp) {
					return errors.New("the run was deleted")
				}
				return rec.Write(path)
			})
		}
	}
	if err := write(); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not write the trace: %v\n", err)
		return
	}
	res.TracePath = path
	fmt.Fprintf(cmd.ErrOrStderr(), "trace %s\n", path)
}

// drawsUI reports whether ui.Run will paint the live terminal UI, which it
// does only on an interactive TTY with neither --silent nor --jsonl set.
// A dumb terminal is drawn on as a pipe is, not at all (see ui.CanDraw).
func drawsUI(cmd *cobra.Command, silent, jsonl bool) bool {
	if silent || jsonl || !ui.CanDraw(cmd.OutOrStdout()) {
		return false
	}
	in, ok := cmd.InOrStdin().(*os.File)
	return ok && ui.IsTTYFile(in)
}

// bare is a drsh given no question: the start screen, or on a dumb
// terminal its plain prompt. A script piping a bare drsh still gets the
// help it always did.
func bare(cmd *cobra.Command, load func() (Deps, error)) error {
	drawn, plain := prompts(cmd)
	if !drawn && !plain {
		return cmd.Help()
	}
	return interactive(cmd, load, plain)
}

// prompts reports whether the command's prompts are drawn (drawsUI) or,
// on a dumb terminal, plain lines (plainPrompts).
func prompts(cmd *cobra.Command) (drawn, plain bool) {
	silent, _ := cmd.Flags().GetBool("silent")
	jsonl, _ := cmd.Flags().GetBool("jsonl")
	return drawsUI(cmd, silent, jsonl), plainPrompts(cmd, silent, jsonl)
}

// plainPrompts reports whether a bare drsh, and the questions after a -p
// run, are read from plain line prompts: on a dumb terminal, which prints
// the start screen's and the ask box's cursor moves as text, but where
// someone is still at the keyboard. A pipe gets none.
func plainPrompts(cmd *cobra.Command, silent, jsonl bool) bool {
	if silent || jsonl || !ui.DumbTerminal() || !isTerminal(cmd.OutOrStdout()) {
		return false
	}
	return isTerminal(cmd.InOrStdin())
}

func saveRun(d Deps, result *agent.ResearchResult, jsonPath, depth string) error {
	st := store.Open(d.Config.DataFile)
	return st.Save(&store.ResearchResult{
		ID:             store.NewID(),
		JSONPath:       jsonPath,
		Depth:          depth,
		ResearchResult: *result,
	})
}

func runDepth(res ui.RunResult) string {
	if res.Plan != nil && res.Plan.Depth.Key != "" {
		return res.Plan.Depth.Key
	}
	if res.Report != nil && res.Report.Instant {
		return ui.ModeInstant
	}
	return ""
}

// absPath resolves p to an absolute path by its name alone. See openedPath for
// the file or folder p really opens.
func absPath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// printResult honours -o and otherwise echoes the report body to stdout. The
// UI already drew the completion card and the list of saved artifacts, but not
// the report text itself; printed is true when the caller (--silent) or the
// JSONL stream has already put the report on stdout.
func printResult(cmd *cobra.Command, result *agent.ResearchResult, printed bool) error {
	if out, _ := cmd.Flags().GetString("output"); out != "" {
		if dir := filepath.Dir(out); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("mkdir output dir: %w", err)
			}
		}
		// The same document the .md artifact holds. Writing only
		// Summary.Report here produced two different "reports" for one run:
		// -o silently dropped the title, the confidence line and every
		// citation the artifact carried.
		copy := *result
		copy.Images = ui.ImagesForOutput(out, result.Images)
		if err := os.WriteFile(out, []byte(ui.MarkdownReport(&copy)), 0o644); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
		// The report links its charts by name: they go beside it.
		if _, err := ui.WriteCharts(result.Analysis, filepath.Dir(out)); err != nil {
			return fmt.Errorf("write charts: %w", err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s\n", out)
		return nil
	}
	if printed {
		return nil
	}
	noColor, _ := cmd.Flags().GetBool("no-color")
	body := ui.WithConfidence(ui.WithReading(ui.WithReportImages(result.Summary.Report, result.Images), result.Clarifications), result.Summary.Confidence)
	fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n", ui.FormatMarkdown(cmd.OutOrStdout(), body, noColor))
	return nil
}

// runDoctor prints one line per dependency and fails when any is broken.
// With domains, it also runs the source-list preflight a run would; with
// images, the vision probe even while report_images is off.
func runDoctor(cmd *cobra.Command, d Deps, domains []string, images bool) error {
	out, asJSON := cmd.OutOrStdout(), doctorJSON(cmd)
	conf := &doctorConfig{Source: configSource(), Warnings: strayWarnings()}
	if !asJSON {
		// Before the checks, which can take a while.
		printDoctorConfig(out, conf)
	}
	progress, stop := doctorProgress(cmd)
	cfg := d.Config.Config
	cfg.DoctorConcurrency = configuredConcurrency(d)
	checks := agent.Diagnose(cmd.Context(), cfg, progress)
	probe := images || d.Config.Report.Images
	if probe {
		progress("checking vision")
	}
	checks = append(checks, visionDoctor(cmd.Context(), d, probe))
	if len(domains) > 0 {
		progress("checking domains")
		checks = append(checks, agent.DiagnoseDomains(cmd.Context(), d.Config.Config, domains)...)
	}
	// Stopped before printing results so no spinner frame collides with stdout.
	stop()
	r := newDoctorReport(checks)
	r.Config, r.Budget = conf, callBudget(d.Config.SearchEnabled(), runCalls(d.Config), resolvesAt(d.Config))
	r.Warnings += len(conf.Warnings)
	if asJSON {
		if err := printDoctorJSON(out, r); err != nil {
			return err
		}
		return problemsError(r.Problems)
	}
	printChecks(out, checks)
	printBudget(out, r.Budget)
	if err := problemsError(r.Problems); err != nil {
		return err
	}
	if r.Warnings > 0 {
		fmt.Fprintf(out, "ready to run, with %d warning(s) above\n", r.Warnings)
		return nil
	}
	fmt.Fprintln(out, "ready to run")
	return nil
}

func printDoctorConfig(out io.Writer, conf *doctorConfig) {
	fmt.Fprintf(out, "  config   %s\n", conf.Source)
	for _, w := range conf.Warnings {
		fmt.Fprintf(out, "! config   %s\n", w.Detail)
		fmt.Fprintf(out, "  %-8s → %s\n", "", w.Fix)
	}
}

// runSearchDoctor is doctor's search line alone (doctor --only search), with
// a line for each fallback,
// failing as doctor does when search is broken.
func runSearchDoctor(cmd *cobra.Command, d Deps) error {
	progress, stop := doctorProgress(cmd)
	progress("checking search")
	checks := agent.CheckSearch(cmd.Context(), d.Config.Config)
	stop()
	return finishChecks(cmd, checks, "")
}

// doctorLoadError is how doctor ends on a configuration that does not load.
// With --images the vision check was asked for, so its line says why there is
// no model to ask, unless what stopped the load was a search service's key.
func doctorLoadError(cmd *cobra.Command, err error, images bool) error {
	var serviceKey config.ServiceKeyError
	var checks []agent.Check
	if images && !errors.As(err, &serviceKey) {
		checks = []agent.Check{{Name: "vision", Detail: err.Error()}}
	}
	if doctorJSON(cmd) {
		if e := printDoctorJSON(cmd.OutOrStdout(), unloadedReport(err, checks...)); e != nil {
			return e
		}
	}
	if len(checks) == 0 {
		return err
	}
	if !doctorJSON(cmd) {
		printChecks(cmd.OutOrStdout(), checks)
	}
	return errors.New("the configuration does not load, so doctor's other checks did not run")
}

// runModelDoctor is doctor's model line alone (doctor --only model), with the
// context line a local server's model gets, and the budget where the phase
// models or the fact-check's cap change it.
func runModelDoctor(cmd *cobra.Command) error {
	return aloneDoctor(cmd, "model", loadModelDeps, func(d Deps, progress func(string)) []agent.Check {
		cfg := d.Config.Config
		cfg.DoctorConcurrency = configuredConcurrency(d)
		return agent.DiagnoseModel(cmd.Context(), cfg, progress)
	}, changedBudget)
}

// runVisionDoctor is doctor's vision line alone (doctor --only vision): the
// probe a run with images makes, whatever report_images is set to.
func runVisionDoctor(cmd *cobra.Command) error {
	return aloneDoctor(cmd, "vision", loadModelDeps, func(d Deps, progress func(string)) []agent.Check {
		progress("checking vision")
		return []agent.Check{visionDoctor(cmd.Context(), d, true)}
	}, nil)
}

// runScraperDoctor is doctor's lines about reading pages alone (doctor --only
// scraper): the scraper, what reads PDFs, and the browser when one is set.
func runScraperDoctor(cmd *cobra.Command) error {
	return aloneDoctor(cmd, "scraper", loadScraperDeps, func(d Deps, progress func(string)) []agent.Check {
		return agent.DiagnoseScraper(cmd.Context(), d.Config.Config, progress)
	}, nil)
}

// aloneDoctor runs a check on its own configuration, which load reads without
// the keys the check does not need. One that does not load (an unknown
// provider, a locked key the check does need) leaves nothing to ask, which is
// the failure of the check called name as much as a service that does not
// answer. budget, when given, is the request budget to show after the checks.
func aloneDoctor(cmd *cobra.Command, name string, load func() (Deps, error), run func(Deps, func(string)) []agent.Check,
	budget func(config.Config) string) error {
	// Loaded before the spinner draws: a key command may prompt.
	d, err := load()
	if err != nil {
		check := agent.Check{Name: name, Detail: err.Error()}
		if doctorJSON(cmd) {
			return cmp.Or(printDoctorJSON(cmd.OutOrStdout(), unloadedReport(err, check)), problemsError(1))
		}
		return finishChecks(cmd, []agent.Check{check}, "")
	}
	progress, stop := doctorProgress(cmd)
	checks := run(d, progress)
	stop()
	text := ""
	if budget != nil {
		text = budget(d.Config)
	}
	return finishChecks(cmd, checks, text)
}

// The start of the text doctor --pdf shows: enough to see whether the words
// and tables came out, without the document filling the screen.
const (
	pdfPreviewLines = 10
	pdfPreviewWidth = 100
)

// runPDFDoctor is doctor --pdf: one PDF read as a run would read it, then the
// start of its text. It fails when the PDF could not be read.
func runPDFDoctor(cmd *cobra.Command, d Deps, url string) error {
	progress, stop := doctorProgress(cmd)
	progress("reading the PDF")
	check, text := agent.CheckPDF(cmd.Context(), d.Config.Config, url)
	stop()
	// A reader's error can quote the page.
	check.Detail = printableLine(check.Detail)
	out, checks, preview := cmd.OutOrStdout(), []agent.Check{check}, pdfPreview(text)
	if doctorJSON(cmd) {
		r := newDoctorReport(checks)
		r.Preview = preview
		if err := printDoctorJSON(out, r); err != nil {
			return err
		}
	} else {
		printChecks(out, checks)
		for _, line := range preview {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
	if !check.OK {
		return errors.New("the PDF could not be read")
	}
	return nil
}

// pdfPreview is text's first non-empty lines, each cut to fit.
func pdfPreview(text string) []string {
	var lines []string
	for line := range strings.Lines(text) {
		if line = printableLine(line); line == "" {
			continue
		}
		if r := []rune(line); len(r) > pdfPreviewWidth {
			line = string(r[:pdfPreviewWidth-1]) + "…"
		}
		if lines = append(lines, line); len(lines) == pdfPreviewLines {
			break
		}
	}
	return lines
}

// printableLine is s on one line without control or invisible formatting
// characters: a document's text is a stranger's, and an escape sequence in it
// would drive the terminal.
func printableLine(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// doctorSpinner names each active probe on a terminal's stderr, so slow search
// or scraper checks read as progress rather than a hang. Anywhere else — piped
// stderr, a dumb terminal or NO_COLOR — it stays silent:
// StatusSpinner's non-TTY mode would emit extra lines on scripts' stderr, and
// ANSI erase escapes do not belong under TERM=dumb or NO_COLOR.
func doctorSpinner(w io.Writer) (progress func(string), stop func()) {
	if !ui.CanAnimate(w, false) {
		return func(string) {}, func() {}
	}
	return ui.StatusSpinner(w, "drsh doctor", false)
}

// printChecks prints doctor's lines, each with its next step when it failed
// or warned.
func printChecks(out io.Writer, checks []agent.Check) {
	for _, c := range checks {
		mark := "✓"
		switch {
		case !c.OK:
			mark = "✗"
		case c.Warn:
			mark = "!"
		}
		fmt.Fprintf(out, "%s %-8s %s\n", mark, c.Name, c.Detail)
		if c.Fix != "" && (!c.OK || c.Warn) {
			fmt.Fprintf(out, "  %-8s → %s\n", "", c.Fix)
		}
	}
}

// configSource names the config.yaml a run reads, or the embedded defaults
// and where init would write one.
func configSource() string {
	dirs := config.Dirs()
	for _, dir := range dirs {
		if p := filepath.Join(dir, "config.yaml"); fileExists(p) {
			return p
		}
	}
	if len(dirs) > 0 {
		return "embedded defaults (no config.yaml found; `drsh init` writes one to " + dirs[0] + ")"
	}
	return "embedded defaults (no config.yaml found)"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// runCalls is the most model requests a checked run on c makes besides its
// searches.
func runCalls(c config.Config) int {
	recheck := slices.ContainsFunc(c.PhaseModels, func(m agent.PhaseModel) bool { return m.Phase == agent.PhaseRecheck })
	return ui.RunCalls(c.FactCheckMaxCalls, recheck)
}

// changedBudget is callBudget on c when its settings change what a run makes,
// "" when they do not.
func changedBudget(c config.Config) string {
	calls := runCalls(c)
	if calls == ui.MaxRunCalls {
		return ""
	}
	return callBudget(c.SearchEnabled(), calls, resolvesAt(c))
}

func printBudget(w io.Writer, budget string) { fmt.Fprintf(w, "  budget   %s\n", budget) }

// callBudget is how many model requests one run spends per --mode tier, which
// is what a free model's per-day cap is counted in. With web search every
// checked tier makes runCalls calls, the conflict round's, and one more for each
// search that fails, whose URLs the model then suggests: that part is said
// apart, since a run whose searches work spends none of it. With web search
// off each search is a call, and a second replaces the pages that could not
// be read, so they are in the figure. An instant run is one search and one
// answer.
//
// resolves is whether a run at a tier resolves conflicts, which adds calls
// and searches of its own.
func callBudget(webSearch bool, calls int, resolves func(ui.DepthMode) bool) string {
	const more = "; retries, report images and more sub-topics add to it"
	var names, planned, extra, totals []string
	for _, m := range ui.DepthModes {
		// An instant run is refused without web search (checkInstant).
		if m.IsInstant() {
			continue
		}
		on := resolves(m)
		n, searches := calls+ui.ConflictCalls(on), m.MaxSearches(on)
		names = append(names, m.Key)
		planned = append(planned, strconv.Itoa(n))
		extra = append(extra, strconv.Itoa(searches))
		totals = append(totals, fmt.Sprintf("%d in %s", n+2*searches, m.Key))
	}
	if webSearch {
		return fmt.Sprintf("model requests per run: at most %s, plus 1 per failed search (up to %s); 1 in instant, 2 if its search fails",
			perTier(planned, names), ui.JoinList(extra, "and")) + more
	}
	return "model requests per run: at most " + ui.JoinList(totals, "and") + more + "; instant needs web search"
}

// perTier says each tier's figure, once for all when they are the same.
func perTier(figures, tiers []string) string {
	if len(slices.Compact(slices.Clone(figures))) == 1 {
		return figures[0] + " in " + ui.JoinList(tiers, "and")
	}
	out := make([]string, len(tiers))
	for i, t := range tiers {
		out[i] = figures[i] + " in " + t
	}
	return ui.JoinList(out, "and")
}

// resolvesAt is callBudget's resolves for the configuration c.
func resolvesAt(c config.Config) func(ui.DepthMode) bool {
	return func(m ui.DepthMode) bool { return ui.ConflictsRun(c.ResolveConflicts, m, c.NoFollowUps) }
}

// checkStart checks the run before the assistant is built, so a typo is
// reported before a missing key, and resolves the pages to revisit: a
// capture that is gone or has changed fails the run before anything is
// spent.
func checkStart(cmd *cobra.Command, d Deps, question string, st start) ([]ui.Revisit, error) {
	if err := cmp.Or(checkRefine(cmd, st), checkRun(cmd, d, question), checkConcurrency(cmd, d, st),
		checkInstantImages(cmd, d, st), checkInstantColumns(cmd, d, st), checkInstant(cmd, d, st), checkReplayRevisits(cmd, st), checkBudget(cmd, d)); err != nil {
		return nil, err
	}
	revisits, err := resolveRevisits(cmd)
	if err != nil {
		return nil, err
	}
	warnInstantIgnores(cmd, d, st)
	return revisits, nil
}

// refineFlag adds --refine, after the flags it excludes.
func refineFlag(root *cobra.Command) {
	root.Flags().String("refine", "", "change the --plan as asked, in words (\"cover quantized models too\"), print the new plan (as the plan event under --jsonl) and stop before the research")
	// The change is to a plan not yet run: a trace's or a checkpoint's was.
	for _, other := range []string{"replay", "resume", "resume-latest", "trace"} {
		root.MarkFlagsMutuallyExclusive("refine", other)
	}
}

// checkRefine refuses a --refine with no plan to change, or one it cannot.
func checkRefine(cmd *cobra.Command, st start) error {
	if !cmd.Flags().Changed("refine") {
		return nil
	}
	if st.plan == nil {
		return errors.New("--refine changes a plan: give one with --plan")
	}
	text, _ := cmd.Flags().GetString("refine")
	return ui.CheckRefine(st.plan, text)
}

// checkReplayRevisits refuses a replay at another depth or budget than a
// run with revisits recorded: the budget decides which pages are read, and
// at another one the replay would skip a page the run read, or ask for one
// it never did.
func checkReplayRevisits(cmd *cobra.Command, st start) error {
	if !st.replay || st.trace == nil || len(st.trace.Revisit) == 0 {
		return nil
	}
	for _, f := range []string{"mode", "depth", "sources"} {
		if cmd.Flags().Changed(f) && !strings.EqualFold(strings.TrimSpace(cmd.Flags().Lookup(f).Value.String()), strings.TrimSpace(traceSetting(st.trace, f))) {
			return fmt.Errorf("--%s: the recorded run revisited pages at its own depth and budget, which decide what it read; replay it at those", f)
		}
	}
	return nil
}

// traceSetting is the value runStart set flag f to from tr.
func traceSetting(tr *replay.Trace, f string) string {
	// --depth is the deprecated name of --sources, not of --mode.
	if f == "mode" {
		return tr.Mode
	}
	return strconv.Itoa(tr.Sources)
}

// resolveRevisits looks up the --revisit capture IDs in the knowledge base
// at --kb (default --reports) and returns the pages to read again, in the
// order given. Only where each page is goes on: the run reads it live, and
// nothing the earlier run kept of it reaches a model. An ID that does not
// resolve (malformed, gone, its run's file changed since) fails the run
// with the knowledge base's reason.
func resolveRevisits(cmd *cobra.Command) ([]ui.Revisit, error) {
	ids, _ := cmd.Flags().GetStringArray("revisit")
	root, _ := cmd.Flags().GetString("kb")
	switch {
	case len(ids) == 0 && cmd.Flags().Changed("kb"):
		return nil, errors.New("--kb names where --revisit's capture IDs are; it needs --revisit")
	case len(ids) == 0:
		return nil, nil
	case len(ids) > ui.MaxRevisits:
		return nil, fmt.Errorf("--revisit: %d pages, at most %d", len(ids), ui.MaxRevisits)
	}
	if root == "" {
		root, _ = cmd.Flags().GetString("reports")
	}
	base := kb.Base{Root: root, Decode: decodeRun}
	out := make([]ui.Revisit, 0, len(ids))
	for _, id := range ids {
		res, err := base.Show(cmd.Context(), id)
		if res != nil && res.Notice != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), "note:", res.Notice)
		}
		var kerr *kb.Error
		switch {
		case errors.As(err, &kerr):
			return nil, fmt.Errorf("--revisit %s: %s (%s)", clip(id, 40), kerr.Message, kerr.Code)
		case err != nil:
			return nil, fmt.Errorf("--revisit %s: %w", clip(id, 40), err)
		}
		c := res.Capture
		out = append(out, ui.Revisit{ID: c.ID, URL: c.URL, RunDate: c.Run.RunDate,
			Reader: deref(c.Reader), TextKind: deref(c.TextKind), TextSHA256: deref(c.TextSHA256)})
	}
	return out, nil
}

// deref is *s, "" for nil.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// checkInstantColumns refuses --columns on a run that ends in an instant
// answer, which has no table. A replay ends as the recorded run did, whatever
// --mode says.
func checkInstantColumns(cmd *cobra.Command, d Deps, st start) error {
	on := runSettings(cmd, d).Instant()
	if st.plan != nil {
		on = st.plan.Instant
	}
	if columns, _ := cmd.Flags().GetString("columns"); on && strings.Trim(columns, ", \t") != "" {
		if st.replay {
			return errors.New("--columns needs a checked run: the replayed run is instant, and has no table")
		}
		return errors.New("--columns needs a checked run: an instant run has no table")
	}
	return nil
}

func checkInstantImages(cmd *cobra.Command, d Deps, st start) error {
	on := runSettings(cmd, d).Instant()
	if st.plan != nil {
		on = st.plan.Instant || st.plan.Depth.IsInstant()
	}
	v, _ := cmd.Flags().GetString("images")
	if on && (v == "on" || st.plan != nil && st.plan.Report.Images) {
		return errors.New("instant runs are text-only: turn images off or select a checked depth")
	}
	return nil
}

func replayImages(st start) *agent.ImageSelection {
	if !st.replay || st.trace == nil {
		return nil
	}
	return ui.LoadReportImages(nil, strings.TrimSuffix(st.replayPath, ".trace.json")+".json", st.trace.Images)
}

// visionFix is doctor's advice for a failed image check: another model only
// when the failure may be the model's. on is whether report_images is, since
// a check asked for with it off has nothing to turn off.
func visionFix(err error, on bool) string {
	off := "leave report_images off"
	if on {
		off = "turn report_images off"
	}
	if unasked, ok := errors.AsType[*agent.VisionUnasked](err); ok {
		return unasked.Fix + ", or " + off
	}
	switch {
	case errors.Is(err, agent.ErrBudgetExceeded):
		return "raise max_tokens or max_cost_usd, or " + off
	case errors.Is(err, agent.ErrVisionMisread):
		return "raise reasoning_effort.vision, choose another vision-capable API model or " + off
	}
	return "choose a vision-capable API model or " + off
}

// visionDoctor is doctor's vision line: what is known of the model's vision,
// or with probe, the check a run with images makes, which a cached pass
// answers without a request.
func visionDoctor(ctx context.Context, d Deps, probe bool) agent.Check {
	check := agent.Check{Name: "vision", OK: true, Detail: "unverified (images off)"}
	if d.Vision == nil {
		return check
	}
	a, err := d.Vision()
	if err != nil {
		if probe {
			check.OK = false
			check.Detail = err.Error()
		}
		return check
	}
	if v, ok := a.(interface{ VisionStatus() string }); ok {
		check.Detail = v.VisionStatus()
	}
	if probe {
		if err := agent.VerifyVision(ctx, a); err != nil {
			check.OK = false
			check.Detail = err.Error()
			check.Fix = visionFix(err, d.Config.Report.Images)
		} else {
			check.Detail = "verified"
		}
	}
	return check
}
