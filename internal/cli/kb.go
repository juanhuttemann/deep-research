package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// Limits for --limit: a result is a page with up to five other
// captures, so a hundred is already more than a reader or a model can use.
const (
	kbDefaultLimit = 10
	kbListLimit    = 20
	kbMaxLimit     = 100
)

// kbCmd searches the saved runs' sources. It never calls load: it
// reads files, so it works with no key, no config and no network.
func kbCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kb",
		Short: "the knowledge base of your saved research: search and list it offline",
		Long: "Search the pages and citations saved runs kept, show one with the fact-check's quotes and verdicts,\n" +
			"check whether a question was researched before, list the runs themselves, and name the sites they failed to read.\n" +
			"Reads the reports directory and its immediate subdirectories; needs no key, search engine or network.",
	}
	cmd.PersistentFlags().String("reports", "reports", "directory the runs were saved to")
	cmd.PersistentFlags().Bool("json", false, "print one JSON document (see docs/usage.md)")
	search := &cobra.Command{
		Use:   "search [query]",
		Short: "search saved sources or list one run's captures with --run or --latest",
		RunE:  runKBSearch,
	}
	search.Flags().String("run", "", "list or search captures in one finished run (JSON path or run folder under --reports)")
	search.Flags().Bool("latest", false, "list or search captures in the finished run most recently saved or asked about in --reports")
	search.Flags().Int("limit", kbDefaultLimit, fmt.Sprintf("most pages to list (1-%d)", kbMaxLimit))
	search.Flags().Bool("full-ids", false, "print full a1.* capture IDs instead of short IDs in text output")
	search.Flags().StringSlice("domains", nil, "only sources on these sites or their subdomains (comma-separated)")
	search.Flags().Bool("cited", false, "only sources their run's report cites")
	search.Flags().Bool("full-text", false, "only sources saved with the page's text, not a search snippet")
	search.Flags().String("since", "", "only sources of runs dated at or after: YYYY-MM-DD (local time) | RFC 3339 time | age such as 24h or 7d")
	search.Flags().String("until", "", "only sources of runs dated at or before, in the same forms; a date includes that whole day")
	show := &cobra.Command{
		Use:   "show <capture-id>",
		Short: "show one saved source with its quotes and verdicts",
		Args:  cobra.ExactArgs(1),
		RunE:  runKBShow,
	}
	check := &cobra.Command{
		Use:   "check <question>",
		Short: "list saved runs of this same question and related past runs",
		Args:  cobra.MinimumNArgs(1),
		RunE:  runKBCheck,
	}
	check.Flags().Int("limit", kbDefaultLimit, fmt.Sprintf("most runs to list (1-%d)", kbMaxLimit))
	list := &cobra.Command{
		Use:   "list",
		Short: "list the saved runs in the reports directory, newest first",
		Args:  cobra.NoArgs,
		RunE:  runKBList,
	}
	list.Flags().Int("limit", kbListLimit, fmt.Sprintf("most runs to list (1-%d)", kbMaxLimit))
	list.Flags().String("state", "", "only runs in this state: "+strings.Join(kb.States, " | "))
	list.Flags().StringP("query", "q", "", "only runs with all these words in the title or question (case-insensitive)")
	list.Flags().String("model", "", "only runs with this substring in the model name (case-insensitive)")
	list.Flags().String("mode", "", "only runs of this depth tier: "+strings.Join(depthTiers(), " | "))
	list.Flags().String("confidence", "", "only runs with this confidence: "+strings.Join(listConfidences, " | "))
	list.Flags().Bool("blocked", false, "only runs with conclusions or recommendations the fact-check did not approve")
	list.Flags().String("since", "", "only runs dated at or after: YYYY-MM-DD (local time) | RFC 3339 time | age such as 24h or 7d")
	list.Flags().String("until", "", "only runs dated at or before, in the same forms; a date includes that whole day")
	cmd.AddCommand(search, show, check, list, kbDomainsCmd())
	return cmd
}

func kbOf(cmd *cobra.Command) (kb.Base, bool) {
	reports, _ := cmd.Flags().GetString("reports")
	asJSON, _ := cmd.Flags().GetBool("json")
	return kb.Base{Root: reports, Decode: decodeRun, Head: readHead}, asJSON
}

func runKBSearch(cmd *cobra.Command, args []string) error {
	query := strings.Join(args, " ")
	limit, _ := cmd.Flags().GetInt("limit")
	// Usage errors print no JSON: an empty stdout is how a caller tells
	// them from the knowledge base's answer.
	if limit < 1 || limit > kbMaxLimit {
		return fmt.Errorf("--limit must be between 1 and %d", kbMaxLimit)
	}
	latest, _ := cmd.Flags().GetBool("latest")
	if latest && cmd.Flags().Changed("run") {
		return errors.New("use either --latest or --run, not both")
	}
	if !latest && !cmd.Flags().Changed("run") {
		if err := cobra.MinimumNArgs(1)(cmd, args); err != nil {
			return err
		}
	}
	if len(args) > 0 {
		if _, err := kb.ParseQuery(cmd.Context(), query); err != nil {
			return err
		}
	}
	filter, err := kbFilter(cmd)
	if err != nil {
		return err
	}
	fullIDs, _ := cmd.Flags().GetBool("full-ids")
	a, asJSON := kbOf(cmd)
	if filter.Run, err = kbSearchRun(cmd, a); err != nil {
		return err
	}
	res, err := a.SearchFiltered(cmd.Context(), query, limit, filter)
	if res == nil {
		return err // cancelled, or the index could not be built
	}
	if res.Notice != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "note:", res.Notice)
	}
	return kbOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printSearch(w, res, filter.Run, filterNote(cmd, filter), fullIDs) })
}

// kbSearchRun is the .json of the run --run or --latest picks, "" with
// neither.
func kbSearchRun(cmd *cobra.Command, a kb.Base) (string, error) {
	if latest, _ := cmd.Flags().GetBool("latest"); latest {
		return latestKBRun(a)
	}
	if !cmd.Flags().Changed("run") {
		return "", nil
	}
	path, _ := cmd.Flags().GetString("run")
	if path == "" {
		return "", errors.New("--run requires a finished run JSON path or folder under --reports")
	}
	file, err := runFile(path)
	if err != nil {
		return "", fmt.Errorf("--run: %w", err)
	}
	return file, nil
}

// errNoKBRun is latestKBRun finding no run, not failing to look.
var errNoKBRun = errors.New("no finished runs to search")

// latestKBRun is the newest finished run the knowledge base can search.
// Reshaped reports and failed runs are finished runs too, but it refuses
// them: a reshape would leave --latest failing.
func latestKBRun(a kb.Base) (string, error) {
	path, err := latestRun(a.Root, a.CheckRun)
	if err == nil && path == "" {
		err = fmt.Errorf("%w in %q", errNoKBRun, a.Root)
	}
	return path, err
}

// kbFilter is the search's filter flags. A --domains that names no site is
// refused: ignored, as from an unset shell variable, it would search them all.
func kbFilter(cmd *cobra.Command) (kb.Filter, error) {
	var f kb.Filter
	f.Cited, _ = cmd.Flags().GetBool("cited")
	f.FullText, _ = cmd.Flags().GetBool("full-text")
	raw, _ := cmd.Flags().GetStringSlice("domains")
	var err error
	if f.Domains, err = agent.ParseDomains(raw); err != nil {
		return f, err
	}
	if cmd.Flags().Changed("domains") && len(f.Domains) == 0 {
		return f, errors.New("--domains names no site")
	}
	f.Since, f.Until, err = timeRangeFlags(cmd, time.Now())
	return f, err
}

// filterNote names the filters in use, " (only --cited, --full-text)", "" for
// none: without it, an empty answer reads as nothing saved. The time bounds are
// given as typed, as in listFilterNote.
func filterNote(cmd *cobra.Command, f kb.Filter) string {
	var on []string
	if len(f.Domains) > 0 {
		on = append(on, "--domains "+strings.Join(f.Domains, ","))
	}
	if f.Cited {
		on = append(on, "--cited")
	}
	if f.FullText {
		on = append(on, "--full-text")
	}
	for _, name := range []string{"since", "until"} {
		if given, _ := cmd.Flags().GetString(name); given != "" {
			on = append(on, "--"+name+" "+strings.TrimSpace(given))
		}
	}
	if len(on) == 0 {
		return ""
	}
	return " (only " + strings.Join(on, ", ") + ")"
}

func runKBCheck(cmd *cobra.Command, args []string) error {
	question := strings.Join(args, " ")
	limit, _ := cmd.Flags().GetInt("limit")
	if limit < 1 || limit > kbMaxLimit {
		return fmt.Errorf("--limit must be between 1 and %d", kbMaxLimit)
	}
	if strings.TrimSpace(question) == "" {
		return errors.New("the question is empty")
	}
	a, asJSON := kbOf(cmd)
	res, err := a.Check(cmd.Context(), question, limit)
	if res == nil {
		return err
	}
	return kbOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printCheck(w, res) })
}

func printCheck(w io.Writer, res *kb.CheckResult) {
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %s\n", s.Path, s.Reason)
	}
	if res.Total == 0 {
		if res.Unread > 0 {
			fmt.Fprintf(w, "no earlier run of this question in %s, but %d file(s) could not be read\n", res.Root, res.Unread)
		} else {
			fmt.Fprintf(w, "not researched before in %s\n", res.Root)
		}
		if len(res.Related) > 0 {
			fmt.Fprintln(w, "related past runs:")
			for _, r := range res.Related {
				fmt.Fprintf(w, "  %s  %-8s  %s  %s%s\n", runDate(r.RunDate), r.State, r.Path, ui.OneLine(r.Question), checkQuality(r))
			}
		}
		return
	}
	fmt.Fprintf(w, "researched before: %d run(s) of this question in %s\n", res.Total, res.Root)
	for _, r := range res.Runs {
		fmt.Fprintf(w, "  %s  %-8s  %s%s\n", runDate(r.RunDate), r.State, r.Path, checkQuality(r))
	}
	if n := res.Total - len(res.Runs); n > 0 {
		fmt.Fprintf(w, "  and %d older\n", n)
	}
}

func runKBList(cmd *cobra.Command, _ []string) error {
	limit, _ := cmd.Flags().GetInt("limit")
	if limit < 1 || limit > kbMaxLimit {
		return fmt.Errorf("--limit must be between 1 and %d", kbMaxLimit)
	}
	filter, err := kbListFilter(cmd)
	if err != nil {
		return err
	}
	a, asJSON := kbOf(cmd)
	res, err := a.List(cmd.Context(), filter, limit)
	if res == nil {
		return err
	}
	return kbOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printRuns(w, res, filter, listFilterNote(cmd, filter)) })
}

// kbListFilter is the list's filter flags, read as `drsh list` reads its own.
func kbListFilter(cmd *cobra.Command) (kb.ListFilter, error) {
	var f kb.ListFilter
	query, _ := cmd.Flags().GetString("query")
	f.Query = strings.TrimSpace(query)
	model, _ := cmd.Flags().GetString("model")
	f.Model = strings.TrimSpace(model)
	f.Blocked, _ = cmd.Flags().GetBool("blocked")
	var err error
	if f.State, err = choiceFlag(cmd, "state", kb.States); err != nil {
		return f, err
	}
	if f.Depth, err = choiceFlag(cmd, "mode", depthTiers()); err != nil {
		return f, err
	}
	if f.Confidence, err = choiceFlag(cmd, "confidence", listConfidences); err != nil {
		return f, err
	}
	f.Since, f.Until, err = timeRangeFlags(cmd, time.Now())
	return f, err
}

// listFilterNote names the filters in use, "--mode deep, --since 7d". The time
// bounds are given as typed: 7d says more than the instant it stood for.
func listFilterNote(cmd *cobra.Command, f kb.ListFilter) string {
	since, _ := cmd.Flags().GetString("since")
	until, _ := cmd.Flags().GetString("until")
	var on []string
	for _, v := range []struct{ flag, value string }{
		{"--state", f.State}, {"--query", ui.OneLine(f.Query)}, {"--model", ui.OneLine(f.Model)}, {"--mode", f.Depth}, {"--confidence", f.Confidence},
		{"--since", strings.TrimSpace(since)}, {"--until", strings.TrimSpace(until)},
	} {
		if v.value != "" {
			on = append(on, v.flag+" "+v.value)
		}
	}
	if f.Blocked {
		on = append(on, "--blocked")
	}
	return strings.Join(on, ", ")
}

func printRuns(w io.Writer, res *kb.ListResult, filter kb.ListFilter, note string) {
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %s\n", s.Path, s.Reason)
	}
	if res.Total == 0 {
		fmt.Fprintln(w, noRuns(res, filter, note))
		return
	}
	for _, r := range res.Runs {
		title := cmpStr(ui.OneLine(cmpPtr(r.Title, "")), ui.OneLine(r.Question))
		fmt.Fprintf(w, "%s  %-8s  %s  %s%s\n", runDate(r.RunDate), r.State, r.Path, title, checkQuality(r))
	}
	if n := res.Total - len(res.Runs); n > 0 {
		fmt.Fprintf(w, "and %d older\n", n)
	}
}

// noRuns says why a list is empty: nothing saved, nothing that passes the
// filter, which note names, or files that may be runs but could not be read.
func noRuns(res *kb.ListResult, filter kb.ListFilter, note string) string {
	msg := "no saved runs in " + res.Root
	switch {
	case res.Saved == 0:
	case filter == kb.ListFilter{State: filter.State}:
		msg = fmt.Sprintf("no %s runs in %s (%d in other states)", filter.State, res.Root, res.Saved)
	default:
		msg = fmt.Sprintf("no matching runs in %s (only %s; %d saved)", res.Root, note, res.Saved)
	}
	if res.Unread > 0 {
		msg += fmt.Sprintf(", but %d file(s) could not be read", res.Unread)
	}
	return msg
}

// checkQuality lists the recorded tier, model and quality on check and list rows.
func checkQuality(r kb.Asked) string {
	var parts []string
	if r.Depth != nil {
		parts = append(parts, *r.Depth)
	}
	if model := ui.OneLine(cmpPtr(r.Model, "")); model != "" {
		parts = append(parts, model)
	}
	if n := ui.QualityNote(askedQuality(r)); n != "" {
		parts = append(parts, n)
	}
	if len(parts) == 0 {
		return ""
	}
	return "  (" + strings.Join(parts, " · ") + ")"
}

// askedQuality is the quality a check read of r.
func askedQuality(r kb.Asked) ui.Quality {
	q := ui.Quality{Blocked: r.Blocked}
	if r.Confidence != nil {
		q.Confidence = *r.Confidence
	}
	return q
}

func runKBShow(cmd *cobra.Command, args []string) error {
	a, asJSON := kbOf(cmd)
	res, err := a.Show(cmd.Context(), args[0])
	if res == nil {
		return err
	}
	if res.Notice != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "note:", res.Notice)
	}
	return kbOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printCapture(w, res.Capture) })
}

// kbOutput prints a knowledge-base answer: the envelope in JSON mode, with
// a failure in its error field, or text. A failure also exits 1.
func kbOutput(cmd *cobra.Command, asJSON bool, res any, field **kb.Error, err error, text func(io.Writer)) error {
	var aerr *kb.Error
	if err != nil && !errors.As(err, &aerr) {
		return err
	}
	*field = aerr
	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if e := enc.Encode(res); e != nil {
			return e
		}
	} else if aerr == nil {
		text(cmd.OutOrStdout())
	}
	if aerr != nil {
		return aerr
	}
	return nil
}

// printSearch lists a search's results. run is the .json it was scoped to, ""
// for none, and note names the filters in use.
func printSearch(w io.Writer, res *kb.SearchResult, run, note string, fullIDs bool) {
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %s\n", s.Path, s.Reason)
	}
	if len(res.Results) == 0 {
		if res.Query == "" {
			fmt.Fprintf(w, "no saved sources in %s%s\n", run, note)
		} else {
			fmt.Fprintf(w, "no saved source in %s mentions %q%s\n", cmp.Or(run, res.Root), res.Query, note)
		}
		return
	}
	for i, g := range res.Results {
		h := g.Best
		fmt.Fprintf(w, "\n%d. %s\n", i+1, cmpPtr(h.Title, cmpPtr(h.URL, "(untitled)")))
		if h.URL != nil {
			fmt.Fprintf(w, "   %s\n", *h.URL)
		}
		if res.Query != "" && h.Match.Coverage < 1 {
			fmt.Fprintf(w, "   partial match · %.0f%% of query terms", math.Round(h.Match.Coverage*100))
			if len(h.Match.Missing) > 0 {
				fmt.Fprintf(w, " · missing: %s", strings.Join(h.Match.Missing, ", "))
			}
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "   run: %s · %s · %s\n", ui.OneLine(h.Run.Question), runDate(h.Run.RunDate), h.Run.Path)
		fmt.Fprintf(w, "   %s\n", sourceLine(h.Status, h.Cited, h.TextKind, h.Run))
		if h.Excerpt != nil {
			fmt.Fprintf(w, "   excerpt: %s\n", clip(ui.OneLine(*h.Excerpt), 240))
		}
		if h.ID != nil {
			fmt.Fprintf(w, "   id: %s\n", displayID(*h.ID, cmpPtr(h.ShortID, ""), fullIDs))
		}
		if n := g.CapturesTotal - 1; n > 0 {
			fmt.Fprintf(w, "   %d other capture(s) of this page:\n", n)
			for _, o := range g.Others {
				fmt.Fprintf(w, "     %s  %s\n", runDate(o.RunDate), displayID(o.ID, o.ShortID, fullIDs))
			}
		}
	}
}

func displayID(fullID, shortID string, full bool) string {
	if full || shortID == "" {
		return fullID
	}
	return shortID
}

func printCapture(w io.Writer, c *kb.Capture) {
	fmt.Fprintf(w, "%s\n%s\n", cmpPtr(c.Title, c.URL), c.URL)
	if c.CanonicalURL != c.URL {
		fmt.Fprintf(w, "canonical: %s\n", c.CanonicalURL)
	}
	fmt.Fprintf(w, "run: %s · %s · %s\n", ui.OneLine(c.Run.Question), runDate(c.Run.RunDate), c.Run.Path)
	fmt.Fprintf(w, "%s\n", sourceLine(c.Status, c.Cited, c.TextKind, c.Run))
	if c.SearchQuery != nil {
		fmt.Fprintf(w, "found by: %s\n", *c.SearchQuery)
	}
	printPassages(w, c)
	if c.Text == nil {
		fmt.Fprintln(w, "\nNo text was saved for this source.")
		return
	}
	label := "Saved text (its kind is unknown)"
	switch *c.TextKind {
	case kb.TextPage:
		label = "Saved page text"
	case kb.TextSnippet:
		label = "Saved search snippet (the page itself could not be read)"
	}
	fmt.Fprintf(w, "\n%s:\n\n%s\n", label, *c.Text)
}

func printPassages(w io.Writer, c *kb.Capture) {
	switch {
	case !c.PassagesAvailable:
		fmt.Fprintln(w, "\nThis run predates linking fact-check quotes to sources.")
	case len(c.Passages) == 0:
		fmt.Fprintln(w, "\nThe fact-check quoted nothing from this source.")
	default:
		fmt.Fprintln(w, "\nFact-check quotes from this source:")
	}
	for _, p := range c.Passages {
		located := "found in the saved text"
		if !p.Located {
			located = "not found in the saved text"
		}
		fmt.Fprintf(w, "  “%s” (%s)\n", clip(ui.OneLine(p.Quote), 300), located)
		if p.Verdict == nil {
			fmt.Fprintln(w, "    (its verdict is not linked in this run)")
			continue
		}
		fmt.Fprintf(w, "    verdict on %s: %s\n", p.Verdict.ID, p.Verdict.Status)
		if p.Claim == nil {
			fmt.Fprintln(w, "    (the claim it judged is not linked in this run)")
		} else {
			fmt.Fprintf(w, "    claim: %s (run concluded: %s)\n", clip(ui.OneLine(p.Claim.Text), 200), cmpStr(p.Claim.Status, "unknown"))
		}
	}
}

func sourceLine(status *string, cited *bool, kind *string, run kb.RunInfo) string {
	parts := []string{"status " + cmpPtr(status, "unknown")}
	switch {
	case cited == nil:
		parts = append(parts, "cited: unknown")
	case *cited:
		parts = append(parts, "cited in the report")
	default:
		parts = append(parts, "retrieved, not cited")
	}
	switch {
	case kind == nil:
		parts = append(parts, "no text saved")
	case *kind == kb.TextSnippet:
		parts = append(parts, "search snippet only")
	case *kind == kb.TextPage:
		parts = append(parts, "page text saved")
	}
	if !run.FactChecked {
		parts = append(parts, "not fact-checked")
	}
	return strings.Join(parts, " · ")
}

func runDate(t *time.Time) string {
	if t == nil {
		return "date unknown"
	}
	return t.Local().Format("2006-01-02")
}

func cmpPtr(s *string, fallback string) string {
	if s == nil || *s == "" {
		return fallback
	}
	return *s
}

func cmpStr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// decodeRun is the knowledge base's Decoder: a run's .json as ui wrote it, or why
// it is not one. ui.DecodeMeta accepts null and any object whose known
// fields decode, so the shape is checked on the raw keys first.
func decodeRun(data []byte) (kb.Record, error) {
	if !json.Valid(data) {
		return kb.Record{}, kb.Rejected(kb.SkipInvalidJSON, errors.New("not valid JSON"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return kb.Record{}, kb.Rejected(kb.SkipNotARun, errors.New("not a JSON object"))
	}
	if isHelperObject(rawKeys(raw), raw) {
		return kb.Record{}, kb.ErrIgnored
	}
	if err := checkRunKeys(raw); err != nil {
		return kb.Record{}, err
	}
	m, err := ui.DecodeMeta(data, "the run")
	if err != nil {
		return kb.Record{}, kb.Rejected(kb.SkipUnsupported, err)
	}
	if copiesRun(m.ReshapedFrom) {
		return kb.Record{}, kb.ErrIgnored
	}
	return recordOf(m, raw), nil
}

// checkRunKeys rejects an object that is not a finished run's .json: as not
// a run when it has no question or no report, else as a run that cannot be
// read. A question or report of the wrong type may be another version's.
func checkRunKeys(raw map[string]json.RawMessage) error {
	var mistyped error
	for _, k := range []string{"question", "report"} {
		v, ok := raw[k]
		var s string
		err := error(nil)
		if ok {
			err = json.Unmarshal(v, &s)
		}
		switch {
		case err != nil:
			mistyped = fmt.Errorf("%s: %w", k, err)
		case strings.TrimSpace(s) == "":
			return kb.Rejected(kb.SkipNotARun, errors.New("no "+k))
		}
	}
	if mistyped != nil {
		return kb.Rejected(kb.SkipUnsupported, mistyped)
	}
	return checkRunShape(raw)
}

// checkRunShape rejects a run this drsh cannot read.
func checkRunShape(raw map[string]json.RawMessage) error {
	unsupported := func(why string) error { return kb.Rejected(kb.SkipUnsupported, errors.New(why)) }
	// A run with no sources writes "citations": null; the key is what a
	// run always has.
	var cits []json.RawMessage
	if c, ok := raw["citations"]; !ok || json.Unmarshal(c, &cits) != nil {
		return unsupported("no citations")
	}
	if v, ok := raw["version"]; ok {
		var s string
		if json.Unmarshal(v, &s) != nil || s != "1" {
			return unsupported("unsupported version")
		}
	}
	if ts, ok := raw["timestamp"]; ok {
		var t time.Time
		if json.Unmarshal(ts, &t) != nil {
			return unsupported("malformed timestamp")
		}
	}
	var e string
	if json.Unmarshal(raw["error"], &e) == nil && e != "" {
		return kb.Rejected(kb.SkipErroredRun, errors.New(e))
	}
	return nil
}

// copiesRun reports whether a run's pages are another's, which the
// knowledge base reads already: a report reshaped from it listed each page
// twice. One reshaped from a failed run, which is passed over, is a record
// of its pages, and originOf has the knowledge base count one such.
func copiesRun(from *ui.ReshapeSource) bool { return from != nil && !from.Failed }

// originOf names the failed run a report was reshaped from, "" for any other
// run.
func originOf(from *ui.ReshapeSource) string {
	if from == nil || !from.Failed {
		return ""
	}
	return from.ID
}

func recordOf(m *ui.Meta, raw map[string]json.RawMessage) kb.Record {
	r := kb.Record{
		Question: m.Question, Title: m.Title, RunDate: m.Timestamp, Instant: m.Instant,
		FactChecked: !m.Instant && m.FactCheck != nil, Pages: m.Pages,
		Origin: originOf(m.ReshapedFrom),
	}
	cited := citedKeys(raw["citations"])
	for i, c := range m.Citations {
		ac := kb.Citation{URL: c.URL, Title: c.Title, Query: c.Query, Status: c.Status, Reader: c.Reader}
		if i < len(cited) && cited[i] {
			v := c.Cited
			ac.Cited = &v
		}
		r.Citations = append(r.Citations, ac)
	}
	named := verdictKeys(raw["passages"])
	for i, p := range m.Passages {
		ap := kb.Passage{Verdict: p.Verdict, Page: p.Page, Quote: p.Quote, Located: p.Located}
		if i >= len(named) || !named[i] {
			ap.Verdict = -1
		}
		r.Passages = append(r.Passages, ap)
	}
	_, r.HasPassages = raw["passages"]
	if fc := m.FactCheck; fc != nil {
		evidence := false
		for _, v := range fc.Verdicts {
			r.Verdicts = append(r.Verdicts, kb.Verdict{ID: v.ID, Status: v.Status, Reason: v.Reason})
			evidence = evidence || len(v.Evidence) > 0
		}
		// passages is omitted when empty: a fact-check that quoted nothing
		// has nothing to tie, which is not the same as an old record.
		r.HasPassages = r.HasPassages || !evidence
	}
	if an := m.Analysis; an != nil {
		for _, c := range an.Claims {
			r.Claims = append(r.Claims, kb.Claim{ID: c.ID, Text: c.Text, Status: c.Status})
		}
	}
	return r
}

// citedKeys reports, per citation, whether the record says if the report
// cites it: an older record has no "cited" key, and false would claim it
// was not cited.
func citedKeys(raw json.RawMessage) []bool {
	var cits []map[string]json.RawMessage
	_ = json.Unmarshal(raw, &cits)
	out := make([]bool, len(cits))
	for i, c := range cits {
		v, ok := c["cited"]
		out[i] = ok && string(v) != "null"
	}
	return out
}

// verdictKeys reports, per passage, whether it names its verdict: a
// passage without one would otherwise decode as verdict 0 and lend its
// quote to the first claim.
func verdictKeys(raw json.RawMessage) []bool {
	var ps []map[string]json.RawMessage
	_ = json.Unmarshal(raw, &ps)
	out := make([]bool, len(ps))
	for i, p := range ps {
		v, ok := p["verdict"]
		out[i] = ok && string(v) != "null"
	}
	return out
}

// headStops are keys after which a head holds nothing a check reads, in
// the order ui and replay write them: a run's sources, pages and timeline,
// a checkpoint's searches. Reading on would read megabytes to learn
// nothing. A file whose keys so far are not in the writer's order, or lack
// one the writer always writes (an older schema, a hand edit), may hold one
// it needs further on, so it is read to the end: slower, never wrong. Any
// other file is taken as the writer's: a "title", "error" or
// "reshaped_from" moved after its stop is not seen, as most runs have none
// and reading on for them would read every page of nearly every run.
var headStops = map[string]bool{"citations": true, "pages": true, "passages": true,
	"sub_agent_notes": true, "timeline": true, "searches": true}

// metaOrder and traceOrder are the writers' key orders: the fields of
// ui.Meta and replay.Trace as encoding/json writes them.
var (
	metaOrder  = keyOrder(reflect.TypeFor[ui.Meta]())
	traceOrder = keyOrder(reflect.TypeFor[replay.Trace]())
)

// runAlways and checkpointAlways are the keys the writers put before the
// first of headStops in every file (see runHead.whole for "analysis").
var (
	runAlways = []string{"version", "question", "timestamp", "depth", "model", "confidence",
		"tokens", "sources", "executive_summary", "report"}
	checkpointAlways = []string{"version", "question", "mode", "plan"}
)

func keyOrder(t reflect.Type) map[string]int {
	order := map[string]int{}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			order[name] = i
		}
	}
	return order
}

// runHead and checkpointHead are the keys a check reads of each. They
// differ: a checkpoint's "report" is the report's shape, an object, and
// its "version" a number.
type runHead struct {
	Question, Title, Report, Error, Version string
	Timestamp                               time.Time
	ReshapedFrom                            *ui.ReshapeSource
	// Read raw, so a value of another shape is left out, never a reason
	// to skip the run: they are what a check shows of it, not what it is.
	Model, Depth, Confidence, Analysis, Instant json.RawMessage
}

// whole reports whether seen has every key such a run is saved with before
// its sources. Only an instant or a failed run has no analysis.
func (h *runHead) whole(seen map[string]bool) bool {
	return hasAll(seen, runAlways) && (seen["analysis"] || h.Error != "" || string(h.Instant) == "true")
}

type checkpointHead struct {
	Question, Title string
	// Sub-topics as --resume reads them: a plan of anything else is not
	// one it can resume.
	Plan []agent.SubTopic
}

// readHead is the knowledge base's HeadReader: the question, title, date
// and outcome at the head of a run's .json, or the question and title of a
// checkpoint, held to the shapes Search and --resume hold them to.
func readHead(r io.Reader, checkpoint bool) (kb.Head, error) {
	dec := json.NewDecoder(bufio.NewReader(r))
	if checkpoint {
		return readCheckpointHead(dec)
	}
	var h runHead
	fields := map[string]any{"question": &h.Question, "title": &h.Title, "report": &h.Report,
		"error": &h.Error, "timestamp": &h.Timestamp, "version": &h.Version,
		"reshaped_from": &h.ReshapedFrom, "model": &h.Model, "depth": &h.Depth, "confidence": &h.Confidence, "analysis": &h.Analysis, "instant": &h.Instant}
	capture := map[string]json.RawMessage{}
	seen, mistyped, err := decodeHead(dec, metaOrder, fields, capture, h.whole)
	switch {
	case err != nil:
		return kb.Head{}, err
	case isHelperObject(seen, capture) || copiesRun(h.ReshapedFrom):
		return kb.Head{}, kb.ErrIgnored
	case blank(h.Question, mistyped["question"]) || blank(h.Report, mistyped["report"]):
		return kb.Head{}, kb.Rejected(kb.SkipNotARun, errors.New("no question or report"))
	case !seen["citations"]:
		return kb.Head{}, kb.Rejected(kb.SkipUnsupported, errors.New("no citations"))
	case seen["version"] && h.Version != "1":
		return kb.Head{}, kb.Rejected(kb.SkipUnsupported, errors.New("unsupported version"))
	}
	if err := firstOf(mistyped); err != nil {
		return kb.Head{}, kb.Rejected(kb.SkipUnsupported, err)
	}
	out := kb.Head{Question: h.Question, Title: h.Title, RunDate: h.Timestamp, State: kb.StateComplete, Origin: originOf(h.ReshapedFrom),
		Model: modelIn(h.Model), Depth: depthIn(h.Depth), Confidence: ui.ConfidenceIn(h.Confidence), Blocked: ui.BlockedIn(h.Analysis)}
	if h.Error != "" {
		out.State = kb.StateFailed
	}
	return out, nil
}

func modelIn(raw json.RawMessage) string {
	var model string
	if json.Unmarshal(raw, &model) != nil {
		return ""
	}
	return model
}

// depthIn is a run's saved depth tier, "" for one that is not a short
// string.
func depthIn(raw json.RawMessage) string {
	var d string
	if json.Unmarshal(raw, &d) != nil || len(d) > 20 {
		return ""
	}
	return strings.TrimSpace(d)
}

func readCheckpointHead(dec *json.Decoder) (kb.Head, error) {
	var h checkpointHead
	whole := func(seen map[string]bool) bool { return hasAll(seen, checkpointAlways) }
	seen, mistyped, err := decodeHead(dec, traceOrder, map[string]any{"question": &h.Question, "title": &h.Title, "plan": &h.Plan}, nil, whole)
	switch {
	case err != nil:
		return kb.Head{}, err
	case blank(h.Question, mistyped["question"]) || !seen["plan"] || len(h.Plan) == 0 && mistyped["plan"] == nil:
		return kb.Head{}, kb.Rejected(kb.SkipNotARun, errors.New("not a checkpoint: no question or plan"))
	}
	if err := firstOf(mistyped); err != nil {
		return kb.Head{}, kb.Rejected(kb.SkipUnsupported, err)
	}
	return kb.Head{Question: h.Question, Title: h.Title, State: kb.StateComplete}, nil
}

// decodeHead decodes the object's keys named in fields into them, optionally
// capturing raw values for helperKeys into capture, and returns the keys it
// read and, by key, why a field's value could not be decoded: what such a
// file is depends on its other keys, so it reads on.
// It stops at the first of headStops once whole says the keys read are all
// the writer puts before it and every key so far came in order (the
// writer's); otherwise it reads on.
func decodeHead(dec *json.Decoder, order map[string]int, fields map[string]any, capture map[string]json.RawMessage, whole func(seen map[string]bool) bool) (seen map[string]bool, mistyped map[string]error, err error) {
	invalid := func(err error) error { return kb.Rejected(kb.SkipInvalidJSON, err) }
	if tok, err := dec.Token(); err != nil {
		return nil, nil, invalid(err)
	} else if tok != json.Delim('{') {
		return nil, nil, kb.Rejected(kb.SkipNotARun, errors.New("not a JSON object"))
	}
	seen, mistyped = map[string]bool{}, map[string]error{}
	last, ordered := -1, true
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, invalid(err)
		}
		key, _ := tok.(string)
		seen[key] = true
		at, known := order[key]
		ordered = ordered && known && at > last
		last = at
		if headStops[key] && ordered && whole(seen) {
			return seen, mistyped, nil
		}
		// A value cut short or malformed is not JSON; one of the wrong type
		// is JSON still.
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, nil, invalid(err)
		}
		decodeHeadField(key, value, fields, capture, mistyped)
	}
	// Read to the end, the object must close: a file cut short in another
	// order is not JSON.
	if _, err := dec.Token(); err != nil {
		return nil, nil, invalid(err)
	}
	return seen, mistyped, nil
}

func decodeHeadField(key string, value json.RawMessage, fields map[string]any, capture map[string]json.RawMessage, mistyped map[string]error) {
	if capture != nil && helperKeys[key] {
		capture[key] = value
	}
	if dst, ok := fields[key]; ok {
		if err := json.Unmarshal(value, dst); err != nil {
			mistyped[key] = fmt.Errorf("%s: %w", key, err)
		}
	}
}

// helperKeys are the top-level JSON keys inspected to recognize drsh helper
// files (ui.Plan, ui.Clarified, and drsh settings output) during head scans.
var helperKeys = map[string]bool{
	"question": true, "sub_topics": true, "depth": true, "report": true,
	"questions": true, "answers": true, "cost": true,
	"settings": true, "search_source": true, "search_fallback": true, "run_pages": true, "harness_costs": true,
	"max_tokens": true, "max_cost_usd": true,
}

// isHelperObject reports whether a JSON object matches a known drsh helper
// schema (a saved plan, clarifying questions/answers, or drsh settings output)
// that the knowledge base ignores silently regardless of filename.
func isHelperObject(seen map[string]bool, raw map[string]json.RawMessage) bool {
	return isHelperPlan(seen, raw) || isHelperClarified(seen, raw) || isHelperSettings(seen, raw)
}

func isHelperPlan(seen map[string]bool, raw map[string]json.RawMessage) bool {
	if hasAny(seen, "citations", "timestamp", "version", "error") || !seen["question"] || !seen["sub_topics"] {
		return false
	}
	var q string
	if json.Unmarshal(raw["question"], &q) != nil || strings.TrimSpace(q) == "" {
		return false
	}
	var topics []ui.SubTopic
	if firstJSONByte(raw["sub_topics"]) != '[' || json.Unmarshal(raw["sub_topics"], &topics) != nil {
		return false
	}
	var depth ui.DepthMode
	if seen["depth"] && !validOptionalObject(raw["depth"], &depth) {
		return false
	}
	var rs ui.ReportSpec
	if seen["report"] && !validOptionalObject(raw["report"], &rs) {
		return false
	}
	return strings.TrimSpace(depth.Key) != "" || hasNamedSubTopic(topics)
}

func isHelperClarified(seen map[string]bool, raw map[string]json.RawMessage) bool {
	if (!seen["questions"] && !seen["answers"]) || !onlyKeys(seen, "questions", "answers", "cost") {
		return false
	}
	var qs []ui.Question
	if seen["questions"] && !decodeStrict(raw["questions"], &qs) {
		return false
	}
	var ans []ui.Clarification
	if seen["answers"] && !decodeStrict(raw["answers"], &ans) {
		return false
	}
	var cost *agent.StageStats
	if seen["cost"] && !decodeStrict(raw["cost"], &cost) {
		return false
	}
	return true
}

func isHelperSettings(seen map[string]bool, raw map[string]json.RawMessage) bool {
	if !seen["settings"] || !seen["search_source"] || !onlyKeys(seen, "settings", "search_source", "search_fallback", "max_tokens", "max_cost_usd", "run_pages", "harness_costs") ||
		!numbersOrAbsent(raw, "max_tokens", "max_cost_usd") {
		return false
	}
	var fallback []string
	if seen["search_fallback"] && !decodeStrict(raw["search_fallback"], &fallback) {
		return false
	}
	var src string
	if firstJSONByte(raw["search_source"]) != '"' || json.Unmarshal(raw["search_source"], &src) != nil {
		return false
	}
	var list []ui.Setting
	if firstJSONByte(raw["settings"]) != '[' || !decodeStrict(raw["settings"], &list) || len(list) == 0 {
		return false
	}
	for _, s := range list {
		if strings.TrimSpace(s.Key) == "" {
			return false
		}
	}
	return true
}

// numbersOrAbsent reports whether each of keys that raw has is a number.
func numbersOrAbsent(raw map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		var n *float64
		if v, ok := raw[k]; ok && (json.Unmarshal(v, &n) != nil || n == nil) {
			return false
		}
	}
	return true
}

func rawKeys(raw map[string]json.RawMessage) map[string]bool {
	seen := make(map[string]bool, len(raw))
	for k := range raw {
		seen[k] = true
	}
	return seen
}

func hasAny(seen map[string]bool, keys ...string) bool {
	for _, k := range keys {
		if seen[k] {
			return true
		}
	}
	return false
}

func onlyKeys(seen map[string]bool, allowed ...string) bool {
	for k := range seen {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}

func hasNamedSubTopic(topics []ui.SubTopic) bool {
	for _, t := range topics {
		if strings.TrimSpace(t.Name) != "" {
			return true
		}
	}
	return false
}

func validOptionalObject(v json.RawMessage, dst any) bool {
	if isJSONNull(v) {
		return true
	}
	return firstJSONByte(v) == '{' && json.Unmarshal(v, dst) == nil
}

func decodeStrict(v json.RawMessage, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

func firstJSONByte(v json.RawMessage) byte {
	b := bytes.TrimSpace(v)
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

func isJSONNull(v json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

// blank reports whether a head's text field holds nothing; one that could
// not be decoded holds something.
func blank(v string, mistyped error) bool {
	return mistyped == nil && strings.TrimSpace(v) == ""
}

// firstOf is one of errs, the same each time; nil for none.
func firstOf(errs map[string]error) error {
	if len(errs) == 0 {
		return nil
	}
	return errs[slices.Min(slices.Collect(maps.Keys(errs)))]
}

func hasAll(seen map[string]bool, keys []string) bool {
	for _, k := range keys {
		if !seen[k] {
			return false
		}
	}
	return true
}

// webKBBase is the knowledge base over the reports directory, read with the
// same run decoder and head reader as `drsh kb`, so the serve page and /kb
// find exactly what the CLI finds.
func webKBBase(reports string) kb.Base {
	return kb.Base{Root: reports, Decode: decodeRun, Head: readHead}
}

// webKBSearch, webKBShow, webKBCheck and webKBCapture adapt the knowledge base to the
// serve page's handlers. web imports nothing of this module, so it cannot
// name kb's types: they hand the result back as any and kb's errors as HTTP
// statuses (kbWebError).
func webKBSearch(base kb.Base) web.KBSearchFunc {
	return func(ctx context.Context, query string, limit int, asked web.KBFilter) (any, error) {
		filter, err := webKBFilter(asked)
		if err != nil {
			return nil, &web.StatusError{Code: http.StatusBadRequest, Err: err}
		}
		if asked.Latest {
			if filter.Run, err = latestKBRun(base); err != nil {
				return nil, kbWebError(err)
			}
		}
		res, err := base.SearchFiltered(ctx, query, limit, filter)
		if err != nil {
			return nil, kbWebError(err)
		}
		return res, nil
	}
}

// webKBFilter is kbFilter for the page's request: sites given but naming none
// are refused here too.
func webKBFilter(asked web.KBFilter) (kb.Filter, error) {
	f := kb.Filter{Cited: asked.Cited, FullText: asked.FullText, Since: asked.Since, Until: asked.Until}
	var err error
	if f.Domains, err = agent.ParseDomains(asked.Domains); err != nil {
		return f, err
	}
	if asked.Domains != nil && len(f.Domains) == 0 {
		return f, errors.New("domains names no site")
	}
	return f, nil
}

func webKBShow(base kb.Base) web.KBShowFunc {
	return func(ctx context.Context, id string) (any, error) {
		res, err := base.Show(ctx, id)
		if err != nil {
			return nil, kbWebError(err)
		}
		return res, nil
	}
}

func webKBCheck(base kb.Base) web.KBCheckFunc {
	return func(ctx context.Context, question string, limit int) (any, error) {
		res, err := base.Check(ctx, question, limit)
		if err != nil {
			return nil, kbWebError(err)
		}
		return res, nil
	}
}

func webKBCapture(base kb.Base) web.KBCaptureFunc {
	return func(_ context.Context, run, url string) (any, error) {
		ref, err := base.Find(run, url)
		if err != nil {
			return nil, kbWebError(err)
		}
		return ref, nil
	}
}

// webRevisitCheck looks up the captures a launch from the page is to read
// again, and refuses it naming every page whose saved copy is gone, so they
// can all be removed at once. The run resolves them again (resolveRevisits).
func webRevisitCheck(base kb.Base) web.RevisitFunc {
	return func(ctx context.Context, ids []string) error {
		if len(ids) > ui.MaxRevisits {
			return fmt.Errorf("%d pages to revisit, at most %d", len(ids), ui.MaxRevisits)
		}
		var gone []string
		for _, id := range ids {
			id = strings.TrimSpace(id)
			page := cmp.Or(kb.CaptureURL(id), clip(id, 40))
			_, err := base.Show(ctx, id)
			var kerr *kb.Error
			switch {
			case errors.As(err, &kerr) && (kerr.Code == kb.CodeNotFound || kerr.Code == kb.CodeStaleCapture):
				gone = append(gone, page)
			case err != nil:
				return fmt.Errorf("could not look up %s to revisit it: %w", page, err)
			}
		}
		if len(gone) == 0 {
			return nil
		}
		return errors.New(goneRevisits(gone))
	}
}

// goneRevisits is what the start screen says of staged pages whose saved
// copies are gone.
func goneRevisits(pages []string) string {
	if len(pages) == 1 {
		return "The saved copy of a page staged to revisit is gone, its run deleted or changed since: " + pages[0] +
			". Remove it from the staged pages on the start screen, then launch again."
	}
	return fmt.Sprintf("The saved copies of %d pages staged to revisit are gone, their runs deleted or changed since: %s. Remove them from the staged pages on the start screen, then launch again.",
		len(pages), strings.Join(pages, ", "))
}

// kbWebError gives kb's errors their HTTP status: what was asked is
// malformed (400), the capture or a run to search is not there (404), or it is there but
// cannot be served as asked (409): its run file changed since it was found
// (stale), or a short ID names more than one capture (ambiguous). Neither
// 409 is the request's fault, nor the server's: searching again, or the
// full a1.* ID, answers it. Anything else is left as is, a 500.
func kbWebError(err error) error {
	var qerr *kb.QueryError
	if errors.As(err, &qerr) {
		return &web.StatusError{Code: http.StatusBadRequest, Err: err}
	}
	if errors.Is(err, errNoKBRun) {
		return &web.StatusError{Code: http.StatusNotFound, Err: err}
	}
	var kerr *kb.Error
	if !errors.As(err, &kerr) {
		return err
	}
	switch kerr.Code {
	case kb.CodeInvalidID:
		return &web.StatusError{Code: http.StatusBadRequest, Err: kerr}
	case kb.CodeNotFound:
		return &web.StatusError{Code: http.StatusNotFound, Err: kerr}
	case kb.CodeStaleCapture, kb.CodeAmbiguousID:
		return &web.StatusError{Code: http.StatusConflict, Err: kerr}
	default:
		return kerr
	}
}
