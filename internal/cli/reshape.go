package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// reshapeCmd writes a finished run's report again in another shape, from
// its .json: one model call, where a replay analyzes and checks again.
func reshapeCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reshape <run.json>",
		Short: "write a finished run's report again in another format, length or table amount, in one model call",
		Long: "Writes a finished run's report again from its checked findings, in one model call: nothing is\n" +
			"searched, analyzed or fact-checked again. A flag not given keeps the run's own value. The new\n" +
			"report is saved beside the run under a name of its own; the run is not changed.",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		res, err := reshapeFile(cmd, load, args[0])
		if res.Cancelled {
			fmt.Fprintln(cmd.ErrOrStderr(), "cancelled")
		}
		if jsonl, _ := cmd.Flags().GetBool("jsonl"); jsonl {
			ui.JSONL{W: cmd.OutOrStdout()}.Emit(doneEvent(res, err))
		}
		return err
	}
	cmd.Flags().String("format", "", "report format: "+strings.Join(agent.ReportFormats, " | ")+" (default: the run's)")
	cmd.Flags().Int("words", 0, "the report's explanation in about this many words, 0 for the format's (default: the run's)")
	cmd.Flags().String("tables", "", "how much of the report is in tables: "+strings.Join(agent.ReportTables, " | ")+" (default: the run's)")
	cmd.Flags().String("effort", "auto", "cap how hard the report call reasons: "+strings.Join(agent.RunEffortChoices, " | "))
	cmd.Flags().Bool("jsonl", false, "emit machine-readable JSONL events instead of the report")
	cmd.Flags().BoolP("silent", "s", false, "print only the report")
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	cmd.MarkFlagsMutuallyExclusive("silent", "jsonl")
	return cmd
}

// reshapeFile is the command on the run at path. The run is read and its
// shape checked before the configuration is loaded.
func reshapeFile(cmd *cobra.Command, load func() (Deps, error), path string) (ui.RunResult, error) {
	m, err := loadServed(web.ServedRoot(cmd.Context()), path)
	if err != nil {
		return ui.RunResult{}, err
	}
	spec, err := reportSpec(cmd, m.ReportSpec)
	if err != nil {
		return ui.RunResult{}, err
	}
	if _, err := runEffort(cmd); err != nil {
		return ui.RunResult{}, fmt.Errorf("--effort %w", err)
	}
	d, err := load()
	if err != nil {
		return ui.RunResult{}, err
	}
	return runReshape(cmd, d, path, m, spec)
}

// loadServed is the run at path, read in root where drsh serve holds its
// directory open.
func loadServed(root *os.Root, path string) (*ui.Meta, error) {
	if root == nil {
		return ui.LoadMeta(path)
	}
	data, err := root.ReadFile(ui.RunName(path))
	if err != nil {
		return nil, err
	}
	return ui.DecodeMeta(data, path)
}

// runReshape writes the report of the run m, at path, again as spec and
// delivers it as a run's is: saved, listed in the history and printed.
func runReshape(cmd *cobra.Command, d Deps, path string, m *ui.Meta, spec ui.ReportSpec) (res ui.RunResult, err error) {
	if err := ui.CanReshape(m); err != nil {
		return res, err
	}
	replayed := isReplay(d, path, m)
	assistant, err := pickAssistant(d)
	if err != nil {
		return res, err
	}
	applyEffort(assistant, effectiveEffort(cmd, start{}))
	// It searches nothing, as a replay does, and leaves search's limit alone.
	closeLimits := throttle(assistant, cmd, d, start{replay: true})
	defer func() { closeLimits(err == nil && !res.Cancelled) }()

	silent, _ := cmd.Flags().GetBool("silent")
	jsonl, _ := cmd.Flags().GetBool("jsonl")
	noColor, _ := cmd.Flags().GetBool("no-color")
	if silent || jsonl {
		assistant.SetProgress(func(string) {})
	} else {
		assistant.SetProgress(func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", msg) })
	}
	parent, stop := stopOnSignal(cmd, false)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, runDeadline(d))
	defer cancel()
	res, err = ui.Reshape(ctx, ui.Options{
		Assistant: assistant, Report: spec, OutRoot: web.ServedRoot(cmd.Context()), Flat: replayed, JSONL: jsonl, Quiet: silent, NoColor: noColor || os.Getenv("NO_COLOR") != "",
		Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(),
	}, path, m)
	if err != nil {
		return res, fmt.Errorf("the report could not be written again: %w", err)
	}
	if res.Cancelled {
		return res, nil
	}
	if res.JSONPath == "" {
		return res, errors.New("the new report's record (.json) could not be saved")
	}
	// A replay's rewrite is, like it, an experiment the history does not list.
	return res, deliver(cmd, d, res, !replayed, silent || jsonl)
}

// isReplay reports whether the run m, at path, is a replay. One that does not
// say and is known to be an ordinary run is marked so, for its reshape's .json,
// which does not hold its Plan call. The directory's name only suggests a
// replay, and is not written down.
func isReplay(d Deps, path string, m *ui.Meta) bool {
	if m.Replay == nil && ordinaryRun(d, path, m) {
		m.Replay = new(bool)
	}
	if m.Replay != nil {
		return *m.Replay
	}
	return filepath.Base(filepath.Dir(absPath(path))) == "replay"
}

// ordinaryRun reports whether the run at path, saved by a version whose .json
// did not say, is known not to be a replay. It made a plan, which a replay
// takes from its trace, or it is in the history, where a replay never is.
func ordinaryRun(d Deps, path string, m *ui.Meta) bool {
	if slices.ContainsFunc(m.Stages, func(s agent.StageStats) bool { return s.Name == "Plan" }) {
		return true
	}
	run, err := os.Stat(path)
	if err != nil {
		return false
	}
	listed := false
	_, _ = store.Open(d.Config.DataFile).Each(func(r store.ResearchResult) {
		if listed || filepath.Base(r.JSONPath) != filepath.Base(path) {
			return
		}
		saved, err := os.Stat(r.JSONPath)
		listed = err == nil && os.SameFile(saved, run)
	})
	return listed
}

// reshapeUsage is what /reshape takes after it.
const reshapeUsage = "/reshape takes a format (standard, brief, detailed, table), a number of words and a table amount" +
	" (auto, none, some, many), in any order: /reshape brief 400 none"

// reshape is /reshape: the open report written again in the shape typed
// after the command, or picked, and the new report opened in its place.
func (s *session) reshape(typed string) {
	if s.run == "" {
		s.say("/reshape rewrites an open report: open one with /resume first")
		return
	}
	m, err := ui.LoadMeta(s.run)
	if err == nil {
		err = ui.CanReshape(m)
	}
	if err != nil {
		s.say("error: " + err.Error())
		return
	}
	var spec ui.ReportSpec
	if fields := strings.Fields(typed); len(fields) > 0 {
		if spec, err = typedShape(fields, m.ReportSpec); err != nil {
			s.say("error: " + err.Error())
			return
		}
	} else {
		var ok bool
		if spec, ok = s.pickedShape(m.ReportSpec); !ok {
			return
		}
	}
	// -o names the file of the run the command line asked for: the new
	// report written over it would lose that one.
	defer s.keepFlag("output")()
	_ = s.cmd.Flags().Set("output", "")
	res, err := runReshape(s.cmd, s.d, s.run, m, spec)
	if err != nil && res.JSONPath != "" {
		// Saved and printed, but of an incomplete run: said, and opened.
		s.say(err.Error())
		err = nil
	}
	s.after(res, err)
}

// typedShape is base with each word typed after /reshape over its own part.
func typedShape(fields []string, base ui.ReportSpec) (ui.ReportSpec, error) {
	for _, f := range fields {
		f = strings.ToLower(f)
		n, err := strconv.Atoi(f)
		switch {
		case err == nil:
			base.Words = n
		case slices.Contains(agent.ReportFormats, f):
			base.Format = f
		case slices.Contains(agent.ReportTables, f):
			base.Tables = f
		default:
			return base, fmt.Errorf("%q is not a report shape. %s", f, reshapeUsage)
		}
	}
	return base.Normalized()
}

// pickedShape asks for each part of the shape, opening on the report's own;
// ok is false when the reader went back.
func (s *session) pickedShape(base ui.ReportSpec) (spec ui.ReportSpec, ok bool) {
	pick := s.pickShape
	if pick == nil {
		pick = func(o ui.PickOptions) ui.PickResult {
			return ui.PickWith(s.cmd.InOrStdin(), s.cmd.OutOrStdout(), s.noColor(), o)
		}
	}
	all := ui.Settings(ui.RunSettings{Report: base})
	chosen := map[string]string{}
	for _, key := range ui.ShapeSettings {
		set, _ := ui.SettingFor(all, key)
		rows, at := make([]ui.Choice, len(set.Opts)), 0
		for i, o := range set.Opts {
			rows[i] = ui.Choice{Title: o.Label, Note: o.Note}
			if o.Value == set.Value {
				rows[i].Note, at = strings.TrimSpace(o.Note+" · now"), i
			}
		}
		got := pick(ui.PickOptions{Title: "RESHAPE", Right: "one model call", Label: set.Label, Help: set.Help, Rows: rows, At: at})
		if !got.OK || got.Row < 0 {
			return base, false
		}
		chosen[key] = set.Opts[got.Row].Value
	}
	words, _ := strconv.Atoi(chosen[ui.SettingWords])
	spec, err := ui.ReportSpec{Format: chosen[ui.SettingFormat], Words: words, Tables: chosen[ui.SettingTables]}.Normalized()
	return spec, err == nil
}
