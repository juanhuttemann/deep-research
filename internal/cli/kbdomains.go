package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

func kbDomainsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "domains",
		Short: "list the sites your saved runs failed to read, and the setting that may help",
		Long: "Adds up how the page reads of the saved runs went, by site, and lists those with 2 or more\n" +
			"pages that failed, most first, with the reasons and the setting that may read them.\n" +
			"It reads no configuration, so a setting it names may be one you already have.",
		Args: cobra.NoArgs,
		RunE: runKBDomains,
	}
	cmd.Flags().Int("limit", kbListLimit, fmt.Sprintf("most sites to list (1-%d)", kbMaxLimit))
	cmd.Flags().String("since", "", "only runs dated at or after: YYYY-MM-DD (local time) | RFC 3339 time | age such as 24h or 7d")
	cmd.Flags().String("until", "", "only runs dated at or before, in the same forms; a date includes that whole day")
	return cmd
}

func runKBDomains(cmd *cobra.Command, _ []string) error {
	limit, _ := cmd.Flags().GetInt("limit")
	if limit < 1 || limit > kbMaxLimit {
		return fmt.Errorf("--limit must be between 1 and %d", kbMaxLimit)
	}
	since, until, err := timeRangeFlags(cmd, time.Now())
	if err != nil {
		return err
	}
	a, asJSON := kbOf(cmd)
	res, err := a.Domains(cmd.Context(), decodeReads, since, until, limit)
	if res == nil {
		return err
	}
	return kbOutput(cmd, asJSON, res, &res.Error, err, func(w io.Writer) { printDomains(w, res) })
}

// decodeReads is the knowledge base's ReadsDecoder. It takes what decodeRun
// takes, and also a run saved with an error. A replay read no page: its rows
// are the run's it was made from.
func decodeReads(data []byte) (kb.RunReads, error) {
	if !json.Valid(data) {
		return kb.RunReads{}, kb.Rejected(kb.SkipInvalidJSON, errors.New("not valid JSON"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return kb.RunReads{}, kb.Rejected(kb.SkipNotARun, errors.New("not a JSON object"))
	}
	if isHelperObject(rawKeys(raw), raw) {
		return kb.RunReads{}, kb.ErrIgnored
	}
	var rejected *kb.Reject
	if err := checkRunKeys(raw); err != nil && (!errors.As(err, &rejected) || rejected.Reason != kb.SkipErroredRun) {
		return kb.RunReads{}, err
	}
	m, err := ui.DecodeMeta(data, "the run")
	if err != nil {
		return kb.RunReads{}, kb.Rejected(kb.SkipUnsupported, err)
	}
	if m.ReshapedFrom != nil || m.Replay != nil && *m.Replay {
		return kb.RunReads{}, kb.ErrIgnored
	}
	return readsOf(m), nil
}

func readsOf(m *ui.Meta) kb.RunReads {
	r := kb.RunReads{RunDate: m.Timestamp}
	for _, p := range ui.ReadOutcomes(m) {
		r.Reads = append(r.Reads, kb.PageRead(p))
	}
	for _, c := range m.Citations {
		if !c.Cited || c.Paper == nil {
			continue
		}
		switch c.Paper.Coverage {
		case tools.CoverageFullText:
			r.Papers.FullText++
		case tools.CoverageAbstract:
			r.Papers.AbstractOnly++
		case tools.CoverageInaccessible:
			r.Papers.NotAccessible++
		}
	}
	return r
}

func printDomains(w io.Writer, res *kb.DomainsResult) {
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %s\n", s.Path, s.Reason)
	}
	switch {
	case res.Runs == 0:
		msg := "no saved runs to add up in " + res.Root
		if res.Unread > 0 {
			msg += fmt.Sprintf(", but %d file(s) could not be read", res.Unread)
		}
		fmt.Fprintln(w, msg)
		return
	case res.Total == 0:
		fmt.Fprintf(w, "no site failed 2 or more reads (%d site(s) in %d run(s))\n", res.Sites, res.Runs)
	default:
		fmt.Fprintf(w, "%d of %d site(s) failed 2 or more reads, in %d run(s)\n", res.Total, res.Sites, res.Runs)
	}
	fixes := false
	for _, d := range res.Domains {
		fmt.Fprintf(w, "\n%s  %d of %d pages failed (%.0f%%), in %d run(s)\n", ui.OneLine(d.Domain), d.Failed, d.Pages, 100*d.FailureRate, d.Runs)
		fmt.Fprintln(w, "  why: "+reasonList(d.Reasons))
		for _, f := range d.Fixes {
			fixes = true
			fmt.Fprintf(w, "  try: %s (%d of the failed pages)\n", fixWords[f.Setting], f.Pages)
		}
	}
	if n := res.Total - len(res.Domains); n > 0 {
		fmt.Fprintf(w, "\nand %d more\n", n)
	}
	if fixes {
		fmt.Fprintln(w, "\nYour configuration was not read: a setting named here may already be set.")
	}
	if p := res.Papers; p != (kb.PaperCounts{}) {
		fmt.Fprintf(w, "\ncited papers: %d read in full · %d abstract only · %d not accessible\n", p.FullText, p.AbstractOnly, p.NotAccessible)
	}
}

// fixWords say what each fix is.
var fixWords = map[string]string{
	kb.FixBrowser:   "set browser_path, so a browser renders pages that are empty without JavaScript",
	kb.FixScraper:   "set scraper to an external service such as firecrawl, which may get past a refusal or bot check",
	kb.FixLiteParse: "set liteparse_path, so LiteParse reads the PDFs",
}

// reasonWords put a reader's code in words; an HTTP status stands as it is.
var reasonWords = map[string]string{
	"empty": "no readable text", "challenge": "bot check", "scrape_failed": "could not be fetched or parsed",
	tools.CodeRobots: "disallowed by robots.txt", kb.ReasonUnknown: "reason not saved",
	"404": "404 gone", "410": "410 gone",
}

func reasonList(reasons []kb.Reason) string {
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		words := reasonWords[r.Code]
		if words == "" {
			words = ui.OneLine(r.Code)
		}
		parts[i] = fmt.Sprintf("%s ×%d", words, r.Pages)
	}
	return strings.Join(parts, " · ")
}
