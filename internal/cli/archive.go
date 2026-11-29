package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/archive"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// Archive limits for --limit: a result is a page with up to five other
// captures, so a hundred is already more than a reader or a model can use.
const (
	archiveDefaultLimit = 10
	archiveMaxLimit     = 100
)

// archiveCmd searches the saved runs' sources. It never calls load: it
// reads files, so it works with no key, no config and no network.
func archiveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "search the sources of saved runs, offline",
		Long: "Search the pages and citations saved runs kept, and show one with the fact-check's quotes and verdicts.\n" +
			"Reads the reports directory and its immediate subdirectories; needs no key, search engine or network.",
	}
	cmd.PersistentFlags().String("reports", "reports", "directory the runs were saved to")
	cmd.PersistentFlags().Bool("json", false, "print one JSON document (see docs/usage.md)")
	search := &cobra.Command{
		Use:   "search <query>",
		Short: "find saved sources that mention query",
		Args:  cobra.MinimumNArgs(1),
		RunE:  runArchiveSearch,
	}
	search.Flags().Int("limit", archiveDefaultLimit, fmt.Sprintf("most pages to list (1-%d)", archiveMaxLimit))
	show := &cobra.Command{
		Use:   "show <capture-id>",
		Short: "show one saved source with its quotes and verdicts",
		Args:  cobra.ExactArgs(1),
		RunE:  runArchiveShow,
	}
	cmd.AddCommand(search, show)
	return cmd
}

func archiveOf(cmd *cobra.Command) (archive.Archive, bool) {
	reports, _ := cmd.Flags().GetString("reports")
	asJSON, _ := cmd.Flags().GetBool("json")
	return archive.Archive{Root: reports, Decode: decodeRun}, asJSON
}

func runArchiveSearch(cmd *cobra.Command, args []string) error {
	query := strings.Join(args, " ")
	limit, _ := cmd.Flags().GetInt("limit")
	// Usage errors print no JSON: an empty stdout is how a caller tells
	// them from an archive's answer.
	if limit < 1 || limit > archiveMaxLimit {
		return fmt.Errorf("--limit must be between 1 and %d", archiveMaxLimit)
	}
	if _, err := archive.ParseQuery(cmd.Context(), query); err != nil {
		return err
	}
	a, asJSON := archiveOf(cmd)
	res, err := a.Search(cmd.Context(), query, limit)
	if res == nil {
		return err // cancelled, or the index could not be built
	}
	if res.Notice != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "note:", res.Notice)
	}
	return archiveOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printSearch(w, res) })
}

func runArchiveShow(cmd *cobra.Command, args []string) error {
	a, asJSON := archiveOf(cmd)
	res, err := a.Show(cmd.Context(), args[0])
	if res == nil {
		return err
	}
	return archiveOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printCapture(w, res.Capture) })
}

// archiveOutput prints an archive answer: the envelope in JSON mode, with
// a failure in its error field, or text. A failure also exits 1.
func archiveOutput(cmd *cobra.Command, asJSON bool, res any, field **archive.Error, err error, text func(io.Writer)) error {
	var aerr *archive.Error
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

func printSearch(w io.Writer, res *archive.SearchResult) {
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %s\n", s.Path, s.Reason)
	}
	if len(res.Results) == 0 {
		fmt.Fprintf(w, "no saved source in %s mentions %q\n", res.Root, res.Query)
		return
	}
	for i, g := range res.Results {
		h := g.Best
		fmt.Fprintf(w, "\n%d. %s\n", i+1, cmpPtr(h.Title, cmpPtr(h.URL, "(untitled)")))
		if h.URL != nil {
			fmt.Fprintf(w, "   %s\n", *h.URL)
		}
		fmt.Fprintf(w, "   run: %s · %s · %s\n", ui.OneLine(h.Run.Question), runDate(h.Run.RunDate), h.Run.Path)
		fmt.Fprintf(w, "   %s\n", sourceLine(h.Status, h.Cited, h.TextKind, h.Run))
		if h.Excerpt != nil {
			fmt.Fprintf(w, "   excerpt: %s\n", clip(ui.OneLine(*h.Excerpt), 240))
		}
		if h.ID != nil {
			fmt.Fprintf(w, "   id: %s\n", *h.ID)
		}
		if n := g.CapturesTotal - 1; n > 0 {
			fmt.Fprintf(w, "   %d other capture(s) of this page:\n", n)
			for _, o := range g.Others {
				fmt.Fprintf(w, "     %s  %s\n", runDate(o.RunDate), o.ID)
			}
		}
	}
}

func printCapture(w io.Writer, c *archive.Capture) {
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
	case archive.TextPage:
		label = "Saved page text"
	case archive.TextSnippet:
		label = "Saved search snippet (the page itself could not be read)"
	}
	fmt.Fprintf(w, "\n%s:\n\n%s\n", label, *c.Text)
}

func printPassages(w io.Writer, c *archive.Capture) {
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

func sourceLine(status *string, cited *bool, kind *string, run archive.RunInfo) string {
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
	case *kind == archive.TextSnippet:
		parts = append(parts, "search snippet only")
	case *kind == archive.TextPage:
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

// decodeRun is the archive's Decoder: a run's .json as ui wrote it, or why
// it is not one. ui.DecodeMeta accepts null and any object whose known
// fields decode, so the shape is checked on the raw keys first.
func decodeRun(data []byte) (archive.Record, error) {
	if !json.Valid(data) {
		return archive.Record{}, archive.Rejected(archive.SkipInvalidJSON, errors.New("not valid JSON"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return archive.Record{}, archive.Rejected(archive.SkipNotARun, errors.New("not a JSON object"))
	}
	if err := checkRunKeys(raw); err != nil {
		return archive.Record{}, err
	}
	m, err := ui.DecodeMeta(data, "the run")
	if err != nil {
		return archive.Record{}, archive.Rejected(archive.SkipNotARun, err)
	}
	return recordOf(m, raw), nil
}

// checkRunKeys rejects an object that is not a finished run's .json.
func checkRunKeys(raw map[string]json.RawMessage) error {
	notRun := func(why string) error { return archive.Rejected(archive.SkipNotARun, errors.New(why)) }
	for _, k := range []string{"question", "report"} {
		var s string
		if json.Unmarshal(raw[k], &s) != nil || strings.TrimSpace(s) == "" {
			return notRun("no " + k)
		}
	}
	// A run with no sources writes "citations": null; the key is what a
	// run always has.
	var cits []json.RawMessage
	if c, ok := raw["citations"]; !ok || json.Unmarshal(c, &cits) != nil {
		return notRun("no citations")
	}
	if v, ok := raw["version"]; ok {
		var s string
		if json.Unmarshal(v, &s) != nil || s != "1" {
			return notRun("unsupported version")
		}
	}
	if ts, ok := raw["timestamp"]; ok {
		var t time.Time
		if json.Unmarshal(ts, &t) != nil {
			return notRun("malformed timestamp")
		}
	}
	var e string
	if json.Unmarshal(raw["error"], &e) == nil && e != "" {
		return archive.Rejected(archive.SkipErroredRun, errors.New(e))
	}
	return nil
}

func recordOf(m *ui.Meta, raw map[string]json.RawMessage) archive.Record {
	r := archive.Record{
		Question: m.Question, Title: m.Title, RunDate: m.Timestamp, Instant: m.Instant,
		FactChecked: !m.Instant && m.FactCheck != nil, Pages: m.Pages,
	}
	cited := citedKeys(raw["citations"])
	for i, c := range m.Citations {
		ac := archive.Citation{URL: c.URL, Title: c.Title, Query: c.Query, Status: c.Status}
		if i < len(cited) && cited[i] {
			v := c.Cited
			ac.Cited = &v
		}
		r.Citations = append(r.Citations, ac)
	}
	named := verdictKeys(raw["passages"])
	for i, p := range m.Passages {
		ap := archive.Passage{Verdict: p.Verdict, Page: p.Page, Quote: p.Quote, Located: p.Located}
		if i >= len(named) || !named[i] {
			ap.Verdict = -1
		}
		r.Passages = append(r.Passages, ap)
	}
	_, r.HasPassages = raw["passages"]
	if fc := m.FactCheck; fc != nil {
		evidence := false
		for _, v := range fc.Verdicts {
			r.Verdicts = append(r.Verdicts, archive.Verdict{ID: v.ID, Status: v.Status, Reason: v.Reason})
			evidence = evidence || len(v.Evidence) > 0
		}
		// passages is omitted when empty: a fact-check that quoted nothing
		// has nothing to tie, which is not the same as an old record.
		r.HasPassages = r.HasPassages || !evidence
	}
	if an := m.Analysis; an != nil {
		for _, c := range an.Claims {
			r.Claims = append(r.Claims, archive.Claim{ID: c.ID, Text: c.Text, Status: c.Status})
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
