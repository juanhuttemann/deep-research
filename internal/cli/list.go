package cli

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/kb"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

type listOptions struct {
	Query      string
	Model      string
	Mode       string
	Confidence string
	Blocked    bool
	Incomplete bool
	// Since and Until bound when a run was made, both included; zero is none.
	Since  time.Time
	Until  time.Time
	Limit  int
	All    bool
	JSON   bool
	Totals bool
}

// filtered reports whether any flag narrows which runs match.
func (o listOptions) filtered() bool {
	return o.Query != "" || o.Model != "" || o.Mode != "" || o.Confidence != "" || o.Blocked || o.Incomplete || o.dated()
}

// dated reports whether the list is bounded in time.
func (o listOptions) dated() bool {
	return !o.Since.IsZero() || !o.Until.IsZero()
}

// unknownConfidence is what a run that recorded no confidence is listed with.
const unknownConfidence = kb.UnknownConfidence

// listConfidences are the levels --confidence takes.
var listConfidences = []string{"high", "medium", "low", ui.ConfidenceUnchecked, unknownConfidence}

type listOutput struct {
	Runs    []listed `json:"runs"`
	Total   int      `json:"total"`
	Skipped int      `json:"skipped"`
	// Totals is present only with --totals.
	Totals *listTotals `json:"totals,omitempty"`
}

// listTotals sums the runs that matched, those --limit leaves out included,
// so that Runs is always the envelope's total.
type listTotals struct {
	Runs int `json:"runs"`
	// PricedRuns counts the runs whose model's price is known: one without
	// has no cost to add but its paid searches', which must not read as all.
	PricedRuns int     `json:"priced_runs"`
	Tokens     int64   `json:"tokens"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
	// SearchCostUSD is the part of CostUSD that paid searches and page reads
	// cost, those of runs whose model has no known price included.
	SearchCostUSD float64 `json:"search_cost_usd,omitempty"`
	DurationMS    int64   `json:"duration_ms"`
}

// listed is what drsh list prints of a run, all it keeps of one while
// streaming the JSONL history file.
type listed struct {
	ID         string    `json:"id,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
	Question   string    `json:"question"`
	Title      string    `json:"title,omitempty"`
	Model      string    `json:"model,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	Depth      string    `json:"depth,omitempty"`
	Confidence string    `json:"confidence"`
	// Blocked counts the conclusions and recommendations the fact-check did
	// not approve; absent for a run never fact-checked (instant, legacy).
	Blocked  *int `json:"blocked,omitempty"`
	Findings int  `json:"findings"`
	Fetched  int  `json:"fetched"`
	Tokens   int  `json:"tokens"`
	// CostUSD is the run's estimated cost; absent when no price was known.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// SearchCostUSD is the part paid searches and page reads cost.
	SearchCostUSD float64 `json:"search_cost_usd,omitempty"`
	DurationMS    int64   `json:"duration_ms,omitempty"`
	JSONPath      string  `json:"json_path,omitempty"`
	Deleted       bool    `json:"deleted,omitempty"`
	Error         string  `json:"error,omitempty"`
}

func listCmd(load func() (Deps, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "list past research runs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := parseListOptions(cmd)
			if err != nil {
				return err
			}
			d, err := load()
			if err != nil {
				return err
			}
			return runList(cmd, d, opts)
		},
	}
	cmd.Flags().StringP("query", "q", "", "filter by words in title, question, or model (case-insensitive)")
	cmd.Flags().String("model", "", "filter by model name substring (case-insensitive)")
	cmd.Flags().String("mode", "", "filter by depth tier: "+strings.Join(depthTiers(), " | "))
	cmd.Flags().String("confidence", "", "filter by confidence: "+strings.Join(listConfidences, " | "))
	cmd.Flags().Bool("blocked", false, "only runs with conclusions or recommendations the fact-check did not approve")
	cmd.Flags().Bool("incomplete", false, "only runs that ended with an error")
	cmd.Flags().String("since", "", "only runs made at or after: YYYY-MM-DD (local time) | RFC 3339 time | age such as 24h or 7d")
	cmd.Flags().String("until", "", "only runs made at or before, in the same forms; a date includes that whole day")
	cmd.Flags().IntP("limit", "n", 0, "maximum number of runs to show (newest first)")
	cmd.Flags().Bool("all", false, "include runs whose saved report file was deleted")
	cmd.Flags().Bool("totals", false, "add the tokens, estimated cost and duration of all matching runs, those past --limit included")
	cmd.Flags().Bool("json", false, "print one JSON document")
	return cmd
}

func parseListOptions(cmd *cobra.Command) (listOptions, error) {
	query, _ := cmd.Flags().GetString("query")
	model, _ := cmd.Flags().GetString("model")
	blocked, _ := cmd.Flags().GetBool("blocked")
	incomplete, _ := cmd.Flags().GetBool("incomplete")
	limit, _ := cmd.Flags().GetInt("limit")
	all, _ := cmd.Flags().GetBool("all")
	asJSON, _ := cmd.Flags().GetBool("json")
	totals, _ := cmd.Flags().GetBool("totals")
	if cmd.Flags().Changed("limit") && limit < 1 {
		return listOptions{}, errors.New("--limit must be at least 1")
	}
	mode, err := choiceFlag(cmd, "mode", depthTiers())
	if err != nil {
		return listOptions{}, err
	}
	confidence, err := choiceFlag(cmd, "confidence", listConfidences)
	if err != nil {
		return listOptions{}, err
	}
	since, until, err := timeRangeFlags(cmd, time.Now())
	if err != nil {
		return listOptions{}, err
	}
	return listOptions{
		Query:      strings.TrimSpace(query),
		Model:      strings.TrimSpace(model),
		Mode:       mode,
		Confidence: confidence,
		Blocked:    blocked,
		Incomplete: incomplete,
		Since:      since,
		Until:      until,
		Limit:      limit,
		All:        all,
		JSON:       asJSON,
		Totals:     totals,
	}, nil
}

func depthTiers() []string {
	tiers := make([]string, len(ui.DepthModes))
	for i, m := range ui.DepthModes {
		tiers[i] = m.Key
	}
	return tiers
}

// choiceFlag is the value of a flag that takes one of choices, empty when the
// flag was not given. An empty value given is an error like any other: a
// script's unset variable would list every run as if they had matched, and
// ui.ParseDepthMode reads it as standard.
func choiceFlag(cmd *cobra.Command, name string, choices []string) (string, error) {
	if !cmd.Flags().Changed(name) {
		return "", nil
	}
	given, _ := cmd.Flags().GetString(name)
	value := strings.ToLower(strings.TrimSpace(given))
	if !slices.Contains(choices, value) {
		return "", fmt.Errorf("unknown %s %q (want %s)", name, given, strings.Join(choices, " | "))
	}
	return value, nil
}

func runList(cmd *cobra.Command, d Deps, opts listOptions) error {
	var all []listed
	skipped, err := store.Open(d.Config.DataFile).Each(func(r store.ResearchResult) {
		all = append(all, toListed(r))
	})
	if err != nil {
		return err
	}
	// An unreadable line is a run that will never appear again — most often
	// the torn last record of a run killed mid-write. Saying so is the only
	// way the history's total can be trusted. Under --json, the envelope's
	// skipped field carries the count instead of mixing prose onto stderr.
	if skipped > 0 && !opts.JSON {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"warning: %d unreadable record(s) in %s were skipped\n", skipped, d.Config.DataFile)
	}

	slices.Reverse(all)
	matched, hiddenDeleted := filterListed(all, opts)
	shown := matched
	if opts.Limit > 0 && len(shown) > opts.Limit {
		shown = shown[:opts.Limit]
	}
	var totals *listTotals
	if opts.Totals {
		totals = sumListed(matched)
	}

	if opts.JSON {
		if shown == nil {
			shown = []listed{}
		}
		return printListJSON(cmd.OutOrStdout(), listOutput{
			Runs:    shown,
			Total:   len(matched),
			Skipped: skipped,
			Totals:  totals,
		})
	}
	printListText(cmd.OutOrStdout(), shown, totals, len(all), hiddenDeleted, opts)
	return nil
}

func sumListed(runs []listed) *listTotals {
	t := &listTotals{Runs: len(runs)}
	for _, r := range runs {
		t.Tokens = addCount(t.Tokens, int64(r.Tokens))
		t.DurationMS = addCount(t.DurationMS, r.DurationMS)
		if r.CostUSD > 0 {
			if !ui.SearchOnly(r.CostUSD, r.SearchCostUSD) {
				t.PricedRuns++
			}
			t.CostUSD += r.CostUSD
			t.SearchCostUSD += r.SearchCostUSD
		}
	}
	return t
}

// addCount is total+n held at agent.MaxCount, as every sum of counts read
// from the history is: a wrapped one would come out negative.
func addCount(total, n int64) int64 {
	return min(total+min(max(n, 0), agent.MaxCount), agent.MaxCount)
}

func toListed(r store.ResearchResult) listed {
	l := listed{
		ID:            r.ID,
		Timestamp:     r.Timestamp,
		Question:      r.Question,
		Title:         ui.OneLine(r.Title),
		Model:         r.Model,
		Provider:      r.Provider,
		Depth:         listDepth(r),
		Confidence:    unknownConfidence,
		Findings:      len(r.Findings),
		Tokens:        r.Tokens,
		CostUSD:       r.CostUSD,
		SearchCostUSD: r.SearchCostUSD,
		DurationMS:    stagesDurationMS(r.Stages),
		JSONPath:      r.JSONPath,
		Deleted:       reportGone(r.JSONPath, r.Timestamp),
		Error:         r.Error,
	}
	if r.Summary != nil && r.Summary.Confidence != "" {
		l.Confidence = r.Summary.Confidence
	}
	// A legacy record's analysis is its answer alone, with no units to count.
	if r.Analysis != nil && r.FactCheck != nil {
		n := ui.BlockedCount(r.Analysis)
		l.Blocked = &n
	}
	for _, f := range r.Findings {
		if f.Status == "ok" {
			l.Fetched++
		}
	}
	return l
}

func listDepth(r store.ResearchResult) string {
	if r.Depth != "" {
		return r.Depth
	}
	if r.Instant {
		return ui.ModeInstant
	}
	return ""
}

func stagesDurationMS(stages []agent.StageStats) int64 {
	var total int64
	for _, s := range stages {
		total = addCount(total, s.WallMS)
	}
	return total
}

// reportGone reports whether the .json of the run made at is no longer at p:
// no file is, or another run's, saved since under the name a deleted one
// left. A file that does not say when its run was made is taken for it.
func reportGone(p string, at time.Time) bool {
	if p == "" {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	defer func() { _ = f.Close() }()
	saved := savedAt(bufio.NewReader(f))
	return !at.IsZero() && !saved.IsZero() && !saved.Equal(at)
}

// savedAt is the timestamp of the run whose .json r reads, zero for none. It
// comes ahead of the report and the pages, which are not read.
func savedAt(r io.Reader) time.Time {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return time.Time{}
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return time.Time{}
		}
		if key == "timestamp" {
			var at time.Time
			_ = dec.Decode(&at)
			return at
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return time.Time{}
		}
	}
	return time.Time{}
}

func filterListed(all []listed, opts listOptions) (matched []listed, hiddenDeleted int) {
	queryWords := strings.Fields(strings.ToLower(opts.Query))
	modelSub := strings.ToLower(opts.Model)
	for _, r := range all {
		if modelSub != "" && !strings.Contains(strings.ToLower(r.Model), modelSub) {
			continue
		}
		if !matchesOutcome(r, opts) || !matchesTime(r, opts) {
			continue
		}
		if len(queryWords) > 0 && !matchesWords(r, queryWords) {
			continue
		}
		// Counted only once the filters match, so the hint about --all
		// never promises runs another filter would have dropped anyway.
		if r.Deleted && !opts.All {
			hiddenDeleted++
			continue
		}
		matched = append(matched, r)
	}
	return matched, hiddenDeleted
}

// matchesOutcome applies the filters on how a run was made and how it ended.
// A run that recorded no depth matches no --mode: its tier is not guessed.
func matchesOutcome(r listed, opts listOptions) bool {
	switch {
	case opts.Mode != "" && !strings.EqualFold(r.Depth, opts.Mode),
		opts.Confidence != "" && !strings.EqualFold(r.Confidence, opts.Confidence),
		opts.Blocked && (r.Blocked == nil || *r.Blocked == 0),
		opts.Incomplete && r.Error == "":
		return false
	}
	return true
}

// matchesTime applies --since and --until. A record with no timestamp is not
// known to be in any range, so either flag leaves it out.
func matchesTime(r listed, opts listOptions) bool {
	if !opts.dated() {
		return true
	}
	return !r.Timestamp.IsZero() && !r.Timestamp.Before(opts.Since) &&
		(opts.Until.IsZero() || !r.Timestamp.After(opts.Until))
}

func matchesWords(r listed, words []string) bool {
	haystack := strings.ToLower(r.Title + " " + r.Question + " " + r.Model)
	for _, w := range words {
		if !strings.Contains(haystack, w) {
			return false
		}
	}
	return true
}

func printListJSON(w io.Writer, out listOutput) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func printListText(w io.Writer, runs []listed, totals *listTotals, totalRead, hiddenDeleted int, opts listOptions) {
	if len(runs) == 0 {
		printListEmpty(w, totalRead, hiddenDeleted, opts)
		return
	}
	cwd, _ := os.Getwd()
	for i, r := range runs {
		if i > 0 {
			fmt.Fprintln(w)
		}
		printListEntry(w, r, cwd)
	}
	if totals != nil {
		fmt.Fprintf(w, "\n%s\n", listTotalsLine(*totals))
	}
	// Without this line a list that hides some runs reads as the whole
	// history; the empty list already says so.
	if hiddenDeleted > 0 {
		fmt.Fprintf(w, "\n%s\n", hiddenDeletedHint(hiddenDeleted))
	}
}

func listTotalsLine(t listTotals) string {
	noun := "runs"
	if t.Runs == 1 {
		noun = "run"
	}
	line := fmt.Sprintf("Total: %d %s | Tokens: %d", t.Runs, noun, t.Tokens)
	if cost := ui.FormatCosts(t.CostUSD, t.SearchCostUSD); cost != "" {
		line += " | Cost: " + cost
		if t.PricedRuns < t.Runs {
			line += fmt.Sprintf(" (%d of %d runs priced)", t.PricedRuns, t.Runs)
		}
	}
	if t.DurationMS > 0 {
		line += " | Duration: " + formatListDuration(t.DurationMS)
	}
	return line
}

func printListEmpty(w io.Writer, totalRead, hiddenDeleted int, opts listOptions) {
	msg := "no matching research runs"
	if !opts.filtered() {
		msg = "no research runs found"
	}
	switch {
	case totalRead == 0:
		fmt.Fprintln(w, "no research runs found")
	case hiddenDeleted > 0:
		fmt.Fprintf(w, "%s (%s)\n", msg, hiddenDeletedHint(hiddenDeleted))
	default:
		fmt.Fprintln(w, msg)
	}
}

func hiddenDeletedHint(n int) string {
	return fmt.Sprintf("%d hidden with deleted report files; pass --all to include them", n)
}

func printListEntry(w io.Writer, r listed, cwd string) {
	// The headline is what the run is called everywhere else; a run before
	// headlines lists its question as before.
	heading := cmp.Or(r.Title, ui.OneLine(r.Question))
	if r.Deleted {
		heading += " [deleted]"
	}
	fmt.Fprintf(w, "[%s] %s\n", r.Timestamp.Format("2006-01-02"), heading)
	blocked := ""
	if r.Blocked != nil && *r.Blocked > 0 {
		blocked = fmt.Sprintf(" | Blocked: %d", *r.Blocked)
	}
	cost := ui.FormatCosts(r.CostUSD, r.SearchCostUSD)
	if cost != "" {
		cost = " | Cost: " + cost
	}
	fmt.Fprintf(w, "Confidence: %s%s | Findings: %d | Fetched: %d/%d | Tokens: %d%s\n",
		r.Confidence, blocked, r.Findings, r.Fetched, r.Findings, r.Tokens, cost)
	if meta := listMetaLine(r); meta != "" {
		fmt.Fprintln(w, meta)
	}
	if r.JSONPath != "" {
		fmt.Fprintf(w, "Report: %s\n", displayPath(r.JSONPath, cwd))
	}
}

func listMetaLine(r listed) string {
	var parts []string
	if r.Model != "" {
		parts = append(parts, "Model: "+r.Model)
	}
	if r.Depth != "" {
		parts = append(parts, "Depth: "+r.Depth)
	}
	if r.DurationMS > 0 {
		parts = append(parts, "Duration: "+formatListDuration(r.DurationMS))
	}
	return strings.Join(parts, " | ")
}

func formatListDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	sec := (ms + 500) / 1000
	h, rem := sec/3600, sec%3600
	m, s := rem/60, rem%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// displayPath prints p relative to cwd when p sits inside cwd, otherwise as
// stored (typically absolute). That keeps `drsh ask <path>` short in the
// project directory while staying valid from any other working directory.
func displayPath(p, cwd string) string {
	if p == "" || cwd == "" || !filepath.IsAbs(p) {
		return p
	}
	rel, err := filepath.Rel(cwd, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}
	return rel
}
