package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// MaxRevisits bounds the pages one run revisits (--revisit).
const MaxRevisits = 10

// Revisit is a page the reader chose from an earlier run to read again
// (--revisit). It is agent's so a trace can record it.
type Revisit = agent.Revisit

// Revisit outcomes, a closed set: the audit and callers branch on them.
const (
	RevisitRead           = "read"
	RevisitGone           = "gone"
	RevisitRefused        = "refused"
	RevisitUnreadable     = "unreadable"
	RevisitOutOfScope     = "out_of_scope"
	RevisitTargetRejected = "target_rejected"
	RevisitDuplicate      = "duplicate"
	RevisitBudgetSkipped  = "budget_skipped"
	RevisitCancelled      = "cancelled"
)

// RevisitOutcome is how one chosen page's revisit went, in the --jsonl
// event that says so and the run's .json.
type RevisitOutcome struct {
	ID  string `json:"id"`
	URL string `json:"url"`
	// ReadURL is where the page's text came from when a redirect moved it,
	// the URL the run cites.
	ReadURL string     `json:"read_url,omitempty"`
	RunDate *time.Time `json:"run_date,omitempty"`
	Outcome string     `json:"outcome"`
	// Code is the reader's signal for a page that was not read (a 404, a
	// challenge), "" otherwise.
	Code string `json:"code,omitempty"`
	// Text compares a read page's text with what the earlier run saved:
	// TextSame or TextDiffers when the same version of the built-in
	// reader extracted both, else TextNotComparable with TextReason why.
	// Absent for a page not read. It says what was extracted, not what the
	// page says: a reader extracts within its cap, and a page can differ
	// past it.
	Text       string `json:"text,omitempty"`
	TextReason string `json:"text_reason,omitempty"`
	// Reader is what read the page now and SavedReader what read the text
	// the earlier run saved (tools' Reader names), each absent when not
	// recorded. With both, a text not compared can say why by name:
	// reader_unknown covers a known reader that is not the built-in one.
	Reader      string `json:"reader,omitempty"`
	SavedReader string `json:"saved_reader,omitempty"`
}

// What a read page's text is next to the text the earlier run saved.
const (
	TextSame          = "same"
	TextDiffers       = "differs"
	TextNotComparable = "not_comparable"
)

// Why a read page's text cannot be compared with the saved one, in the
// order they are checked.
const (
	ReasonSavedSnippet     = "saved_snippet"
	ReasonNoSavedText      = "no_saved_text"
	ReasonSavedKindUnknown = "saved_text_kind_unknown"
	ReasonSavedDigest      = "saved_digest_missing"
	ReasonReaderUnknown    = "reader_unknown"
	ReasonReaderDiffers    = "reader_differs"
)

// compareText sets out's comparison of the page as read, f, with the text
// v says the earlier run saved. Only two readings by one version of the
// built-in reader compare: a hosted reader can change what it extracts at
// any time, and another version extracts by other rules.
func compareText(out *RevisitOutcome, v Revisit, f agent.Finding) {
	out.Reader, out.SavedReader = readerName(f.Reader), readerName(v.Reader)
	reason := ""
	switch {
	case v.TextKind == "search_snippet":
		reason = ReasonSavedSnippet
	case v.TextKind == "" && v.TextSHA256 == "":
		reason = ReasonNoSavedText
	case v.TextKind != "page_text":
		reason = ReasonSavedKindUnknown
	case v.TextSHA256 == "":
		reason = ReasonSavedDigest
	default:
		reason = readersReason(v.Reader, f.Reader)
	}
	if reason != "" {
		out.Text, out.TextReason = TextNotComparable, reason
		return
	}
	out.Text = TextDiffers
	if savedDigest(f.Content) == v.TextSHA256 {
		out.Text = TextSame
	}
}

// readersReason is why texts read by saved and by now cannot be compared, ""
// when they can: one version of the built-in reader read both.
func readersReason(saved, now string) string {
	switch {
	case !tools.IsDirectReader(saved) || !tools.IsDirectReader(now):
		return ReasonReaderUnknown
	case saved != now:
		return ReasonReaderDiffers
	}
	return ""
}

// readerName is a recorded reader's name without control characters: a
// saved one comes from a file, and the activity line prints it.
func readerName(s string) string {
	return OneLine(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

// savedDigest is the SHA-256 of text as the run's .json would keep it:
// JSON writes a string's invalid UTF-8 as U+FFFD, and the earlier run's
// digest is of the text as saved, so the page as read now is hashed the
// same way, or one read twice unchanged would differ.
func savedDigest(text string) string {
	sum := sha256.Sum256([]byte(asSaved(text)))
	return hex.EncodeToString(sum[:])
}

// asSaved is text as it reads back from a run's .json.
func asSaved(text string) string {
	b, _ := json.Marshal(text)
	var kept string
	_ = json.Unmarshal(b, &kept)
	return kept
}

// revisitAllowance is how many of the chosen pages the run reads: they
// share the plan's page budget with its sub-topics, so at most one
// sub-topic's share, and never so many that a sub-topic is left without a
// page of its own.
func revisitAllowance(plan *Plan) int {
	return min(MaxRevisits, plan.PerTopic(), max(0, plan.MaxSources-len(plan.SubTopics)))
}

// afterRevisits is the plan the sub-topics search with once read pages
// have taken their share of the budget: each sub-topic gets an equal part
// of what is left. A page that could not be read takes nothing.
func afterRevisits(plan *Plan, read int) *Plan {
	if read == 0 {
		return plan
	}
	np := *plan
	np.MaxSources = plan.MaxSources - read
	return &np
}

// revisit reads the plan's chosen pages again, before any sub-topic
// searches, and returns the ones read as findings: the page as read now,
// its query the run's question, cited and checked like any other. Each
// page's outcome is said as it settles and kept for the run's .json. Its
// error is a replay's: a revisit the recorded run never made is not read
// live, and the run fails rather than reach other evidence.
func (d *Driver) revisit(ctx context.Context, plan *Plan) ([]agent.Finding, error) {
	if len(plan.Revisit) == 0 || plan.Instant {
		return nil, nil
	}
	outs, todo, others := d.revisitTodo(plan)
	d.emit(Event{Type: Info, Phase: "Research", Detail: fmt.Sprintf("revisiting %d of %d chosen %s first, within a share of %d of the run's %d pages",
		len(todo), len(outs), plural(len(outs), "page", "pages"), revisitAllowance(plan), plan.MaxSources)})
	dets, errs := d.readRevisits(ctx, plan, todo)
	todo = d.readOthers(ctx, plan, todo, others, dets, errs)
	for _, i := range todo {
		if err := errs[i]; err != nil && !stoppedRead(err) && !errors.Is(err, agent.ErrNoReader) {
			return nil, err
		}
	}
	var found []agent.Finding
	for _, i := range todo {
		if f := d.settleRevisit(&outs[i], plan.Revisit[i], dets[i], errs[i]); f != nil {
			found = append(found, *f)
		}
	}
	for i := range outs {
		if !containsInt(todo, i) {
			d.sayRevisit(outs[i])
		}
	}
	d.mu.Lock()
	d.revisits = outs
	d.mu.Unlock()
	d.emit(Event{Type: Info, Phase: "Research", Detail: fmt.Sprintf("%d revisited %s read; %d per sub-topic left for the searches",
		len(found), plural(len(found), "page", "pages"), afterRevisits(plan, len(found)).PerTopic())})
	return found, nil
}

// stoppedRead is a read ended by the run's stop or deadline.
func stoppedRead(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// revisitTodo is each chosen page's outcome so far and the ones to read:
// a second choice of one page is a duplicate, and those past the allowance
// are skipped. others is, for a page chosen at both http and https, the
// second choice by the first, for readOthers.
func (d *Driver) revisitTodo(plan *Plan) (outs []RevisitOutcome, todo []int, others map[int]int) {
	allowed := revisitAllowance(plan)
	outs = make([]RevisitOutcome, len(plan.Revisit))
	others = map[int]int{}
	seen := map[string]int{}
	for i, v := range plan.Revisit {
		outs[i] = RevisitOutcome{ID: v.ID, URL: v.URL, RunDate: v.RunDate}
		key := tools.CanonicalURL(v.URL)
		first, chosen := seen[key]
		switch {
		case chosen:
			outs[i].Outcome = RevisitDuplicate
			if _, has := others[first]; !has && schemeOf(v.URL) != schemeOf(plan.Revisit[first].URL) {
				others[first] = i
			}
		case len(todo) >= allowed:
			outs[i].Outcome = RevisitBudgetSkipped
		default:
			seen[key] = i
			todo = append(todo, i)
		}
	}
	return outs, todo, others
}

// readOthers reads the second choice of each page chosen at both http and
// https whose first gave no text: only one of the two may still answer. It
// adds those reads to dets and errs, and returns todo with them. They take
// no more of the budget, as a page that could not be read took none.
func (d *Driver) readOthers(ctx context.Context, plan *Plan, todo []int, others map[int]int, dets []*agent.ResearchDetail, errs []error) []int {
	var again []int
	for _, first := range todo {
		if i, ok := others[first]; ok && errs[first] == nil && !hasText(dets[first]) {
			again = append(again, i)
		}
	}
	if len(again) == 0 || ctx.Err() != nil {
		return todo
	}
	more, moreErrs := d.readRevisits(ctx, plan, again)
	for _, i := range again {
		dets[i], errs[i] = more[i], moreErrs[i]
	}
	todo = append(todo, again...)
	slices.Sort(todo)
	return todo
}

// hasText reports a read that returned the page's text.
func hasText(det *agent.ResearchDetail) bool {
	return det != nil && len(det.Findings) > 0 && strings.TrimSpace(det.Findings[0].Content) != ""
}

// readRevisits reads the pages todo names, as many at once as sub-agents
// search, each read announced and logged as the run's own activity. A
// read the stop reached before it began says so in its error.
func (d *Driver) readRevisits(ctx context.Context, plan *Plan, todo []int) ([]*agent.ResearchDetail, []error) {
	dets := make([]*agent.ResearchDetail, len(plan.Revisit))
	errs := make([]error, len(plan.Revisit))
	r, ok := d.Agent.(agent.Revisiter)
	if !ok {
		for _, i := range todo {
			errs[i] = agent.ErrNoReader
		}
		return dets, errs
	}
	rctx, _ := d.announceReads(ctx, "")
	rctx = tools.WithSearchLog(rctx, func(msg string) {
		d.emit(Event{Type: Info, Phase: "Research", Detail: strings.TrimSpace(msg)})
	})
	if d.papers.any {
		rctx = tools.WithPapers(rctx, tools.PaperScope{Asked: d.papers.asked})
	}
	sem := make(chan struct{}, max(d.Concurrency, 1))
	var wg sync.WaitGroup
	for _, i := range todo {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			// Both cases are ready once the run is stopped and a slot is
			// free: a read is never begun after the stop.
			if err := ctx.Err(); err != nil {
				errs[i] = err
				return
			}
			dets[i], errs[i] = r.Revisit(rctx, plan.Question, plan.Revisit[i].URL)
		})
	}
	wg.Wait()
	return dets, errs
}

// settleRevisit sets out's outcome from its read and, for a page read,
// claims it as a source and returns its finding. A page another chosen
// page redirected to is one source, read twice, kept once. Its read row is
// settled under the URL it was asked for, which is the row's.
func (d *Driver) settleRevisit(out *RevisitOutcome, v Revisit, det *agent.ResearchDetail, err error) *agent.Finding {
	defer func() { d.sayRevisit(*out) }()
	sig := agent.SourceSignal{URL: out.URL, Domain: tools.DomainOf(out.URL), Status: "dropped"}
	if det != nil && len(det.Signals) > 0 {
		sig = det.Signals[0]
	}
	switch {
	case err != nil && stoppedRead(err):
		out.Outcome = RevisitCancelled
		d.emit(Event{Type: Verify, URL: out.URL, Domain: sig.Domain, Status: "cancelled", Line: "revisit stopped"})
		return nil
	case err != nil:
		out.Outcome, out.Code = RevisitUnreadable, "noreader"
		return nil
	case !hasText(det):
		out.Outcome, out.Code = revisitFailure(sig), sig.Code
		d.emit(Event{Type: Verify, URL: out.URL, Domain: sig.Domain, Status: "dropped", Code: sig.Code, Line: verifyLabel(sig)})
		return nil
	}
	f := det.Findings[0]
	f.Status = "ok"
	if d.papers.any {
		f = revisitedPaper(f)
	}
	if tools.CanonicalURL(f.URL) != tools.CanonicalURL(out.URL) {
		out.ReadURL = f.URL
	}
	d.emit(Event{Type: Verify, URL: out.URL, Domain: sig.Domain, Status: f.Status, Coverage: coverageOf(f.Paper),
		Line: readLabel(agent.SourceSignal{URL: out.URL, Domain: sig.Domain, Status: f.Status}, f)})
	fresh := d.claimSource(f.URL)
	// The paper's IDs apart: chosen at two addresses, both are read, the better
	// copy is cited, and it is one source.
	freshPaper := d.claimSource("", paperKeys(f)...)
	// A paper's abstract is not the paper: a search that finds it may still
	// read the text.
	if f.Status == "ok" {
		d.noteInFull(f.URL, paperKeys(f)...)
	}
	// The page as chosen and as read are one source: a planned search that
	// finds either has it already, and its query goes on the finding.
	if out.ReadURL != "" {
		d.claimSource(out.URL)
		if f.Status == "ok" {
			d.noteInFull(out.URL)
		}
		d.aliasURL(out.URL, f.URL)
	}
	if !fresh {
		out.Outcome = RevisitDuplicate
		return nil
	}
	out.Outcome = RevisitRead
	compareText(out, v, f)
	if !freshPaper {
		return &f
	}
	sources, tokens := d.record(f.URL)
	d.emit(Event{Type: Token, Tokens: tokens, Sources: sources})
	d.emit(Event{Type: Citation, SourceTitle: f.Title, SourceURL: f.URL, URL: f.URL, Detail: f.Title, Sources: sources})
	return &f
}

// revisitedPaper is f with the paper it is a page of, which the read names when
// the page does and its address may not, degraded when it holds less than the
// paper's text.
func revisitedPaper(f agent.Finding) agent.Finding {
	one := []agent.Finding{f}
	markPapers(one)
	f = one[0]
	if f.Paper != nil && f.Paper.Coverage != tools.CoverageFullText {
		f.Status = "degraded"
	}
	return f
}

// revisitFailure is the outcome of a page sig says was not read.
func revisitFailure(sig agent.SourceSignal) string {
	switch {
	case sig.Code == tools.CodeCancelled:
		return RevisitCancelled
	case sig.Code == tools.CodeOffScope:
		return RevisitOutOfScope
	case sig.Code == tools.CodeTargetRejected:
		return RevisitTargetRejected
	case tools.PageGone(sig):
		return RevisitGone
	case tools.Refused(sig), sig.Code == tools.CodeRobots:
		return RevisitRefused
	}
	return RevisitUnreadable
}

// sayRevisit emits out as the run's own Research activity, its outcome in
// the event's Revisit field for callers.
func (d *Driver) sayRevisit(out RevisitOutcome) {
	o := out
	d.emit(Event{Type: Info, Phase: "Research", Detail: revisitLine(o), Revisit: &o})
}

// revisitLine is out in the activity's words.
func revisitLine(out RevisitOutcome) string {
	page := tools.DomainOf(out.URL)
	switch out.Outcome {
	case RevisitRead:
		line := "revisited " + page
		if out.ReadURL != "" {
			line += ", now at " + tools.DomainOf(out.ReadURL)
		}
		return line + textLine(out)
	case RevisitDuplicate, RevisitBudgetSkipped, RevisitCancelled, RevisitOutOfScope:
		return "revisit " + page + ": " + revisitWhy[out.Outcome]
	}
	if out.Code != "" {
		return "revisit " + page + ": " + strings.ReplaceAll(out.Outcome, "_", " ") + " (" + out.Code + ")"
	}
	return "revisit " + page + ": " + strings.ReplaceAll(out.Outcome, "_", " ")
}

// revisitWhy says why a page was not read, for the outcomes that are not
// the page's own doing. The audits say it in the same words.
var revisitWhy = map[string]string{
	RevisitDuplicate:     "chosen twice, read once",
	RevisitBudgetSkipped: "past the run's page budget, not read",
	RevisitCancelled:     "stopped",
	RevisitOutOfScope:    "outside the domain list, not read",
}

// textLine is a read's comparison with the saved text, in the activity's
// words: what was extracted, never whether the page changed.
func textLine(out RevisitOutcome) string {
	switch out.Text {
	case TextSame:
		return ": the extracted text matches the saved capture"
	case TextDiffers:
		return ": the extracted text differs from the saved capture"
	case TextNotComparable:
		return ": " + notCompared(out)
	}
	return ""
}

// notCompared says why a read page's text was not compared. The Pi
// extension says it in the same words (revisitWords, integrations/pi).
func notCompared(out RevisitOutcome) string {
	which := ""
	switch out.TextReason {
	case ReasonReaderUnknown:
		which = "the built-in page reader"
	case ReasonReaderDiffers:
		which = "the same version of the built-in page reader"
	}
	if which == "" || out.Reader == "" || out.SavedReader == "" {
		return "not compared with the saved capture (" + strings.ReplaceAll(out.TextReason, "_", " ") + ")"
	}
	return fmt.Sprintf("not compared: saved by %s, read now by %s; only two reads by %s are compared",
		readerWords(out.SavedReader), readerWords(out.Reader), which)
}

// readerWords is a reader's recorded name for a person: "direct/3" says
// nothing to one who has not read how pages are read.
func readerWords(reader string) string {
	if tools.IsDirectReader(reader) {
		return "built-in page reader (" + reader + ")"
	}
	return reader
}

// aliasURL makes from another name of the page to: a search that finds
// from is taken to have found to.
func (d *Driver) aliasURL(from, to string) {
	a, b := tools.CanonicalURL(from), tools.CanonicalURL(to)
	if a == b {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.aliases == nil {
		d.aliases = map[string]string{}
	}
	d.aliases[a] = b
	if d.aliasTargets == nil {
		d.aliasTargets = map[string]string{}
	}
	d.aliasTargets[b] = to
}

// unaliased is findings with each URL that is another name of a page the
// run has replaced by that page's: a search that returned the page under
// the name it was chosen by is merged into the page as read.
func (d *Driver) unaliased(findings []agent.Finding) []agent.Finding {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.aliases) == 0 {
		return findings
	}
	for i := range findings {
		if key := tools.CanonicalURL(findings[i].URL); d.aliases[key] != "" {
			if url := d.aliasTargets[d.resolveKeyLocked(key)]; url != "" {
				findings[i].URL = url
			}
		}
	}
	return findings
}

// sourceKey is url's canonical form, through any alias. mu is held.
func (d *Driver) sourceKeyLocked(url string) string {
	return d.resolveKeyLocked(tools.CanonicalURL(url))
}

// resolveKeyLocked is the canonical key the run keeps for key, through any
// alias. mu is held.
func (d *Driver) resolveKeyLocked(key string) string {
	// Followed to the page the run kept, a bounded walk: a chain of
	// redirects between chosen pages ends at one finding.
	for range len(d.aliases) {
		to, ok := d.aliases[key]
		if !ok {
			break
		}
		key = to
	}
	return key
}

// Revisits are the outcomes of the run's revisits, in the order chosen.
func (d *Driver) Revisits() []RevisitOutcome {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]RevisitOutcome(nil), d.revisits...)
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// checkedRevisits are a plan file's pages to revisit, held to what
// --revisit can ask: an edited plan is input like any other, and a page it
// names is fetched. A page is read only if it is a web address the reader
// may fetch, which the read itself checks again.
func checkedRevisits(in []Revisit) ([]Revisit, error) {
	if len(in) > MaxRevisits {
		return nil, fmt.Errorf("%d pages to revisit, at most %d", len(in), MaxRevisits)
	}
	out := make([]Revisit, 0, len(in))
	for _, v := range in {
		v.ID, v.URL = strings.TrimSpace(v.ID), strings.TrimSpace(v.URL)
		u, err := url.Parse(v.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("revisit %q: not a web address", v.URL)
		}
		if err := checkSaved(&v); err != nil {
			return nil, fmt.Errorf("revisit %q: %w", v.URL, err)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// checkSaved holds v's account of the saved text to what the knowledge
// base gives: a known kind, a SHA-256 in hex (lower-cased), and a reader
// name on one line. They decide a comparison, never what is read.
func checkSaved(v *Revisit) error {
	switch v.TextKind {
	case "", "page_text", "search_snippet", "unknown":
	default:
		return fmt.Errorf("text_kind %q is not page_text, search_snippet or unknown", v.TextKind)
	}
	if v.TextSHA256 != "" {
		v.TextSHA256 = strings.ToLower(strings.TrimSpace(v.TextSHA256))
		if b, err := hex.DecodeString(v.TextSHA256); err != nil || len(b) != sha256.Size {
			return errors.New("text_sha256 is not a SHA-256 in hex")
		}
	}
	if v.Reader = strings.TrimSpace(v.Reader); len(v.Reader) > 64 || strings.ContainsAny(v.Reader, "\r\n") {
		return errors.New("reader is not a reader's name")
	}
	return nil
}
