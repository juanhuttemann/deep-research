package ui

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// The decision: what the run may conclude from the analysis, held to the
// sources and the fact-check in code rather than by asking the models. The
// analyzer writes claims and recommendations freely, the fact-checker judges
// them, and nothing here trusts either to have kept to the rules it was given.

// Claim statuses. Only a supported claim can carry a recommendation.
const (
	statusSupported    = "supported"
	statusPartial      = "partial"
	statusContradicted = "contradicted"
	statusDisputed     = "disputed"
	statusInsufficient = "insufficient"
	// statusUnsourced is a claim that names no page the run fetched.
	statusUnsourced = "unsourced"
)

// checkAnalysis holds the analysis to what the run retrieved: a claim keeps
// only sources that are pages the run fetched, and one left with none is
// unsourced; claim IDs are unique; a conflict names only claims that exist.
// The model writes all of these freely, and an invented URL, a page it never
// saw or a dangling claim ID reached the report looking sourced.
func checkAnalysis(a *agent.Analysis, findings []agent.Finding) {
	plainIDs(a)
	evidence := evidenceURLs(findings)
	ids, given := map[string]bool{}, map[string]bool{}
	renamed := map[string][]string{}
	for _, c := range a.Claims {
		given[c.ID] = true
	}
	for i := range a.Claims {
		c := &a.Claims[i]
		c.Sources = claimSources(c.Sources, findings, evidence)
		if len(c.Sources) == 0 && c.Computed == "" {
			c.Sources = refSources(c.Refs, findings, evidence)
		}
		// A computed claim cites its inputs' pages, worked out below.
		if len(c.Sources) == 0 && c.Computed == "" {
			c.Status, c.Note = statusUnsourced, "no page the run fetched states it"
		}
		// A repeated ID made every reference to it ambiguous; references go
		// to the first claim that used it. The new ID is one no claim was
		// given: c1, c1, c1.2 renamed the second c1 to c1.2, and references
		// to the real c1.2 resolved to it.
		if ids[c.ID] {
			id := c.ID
			for k := i + 1; ids[id] || given[id]; k++ {
				id = c.ID + "." + strconv.Itoa(k)
			}
			renamed[c.ID] = append(renamed[c.ID], id)
			c.ID = id
		}
		ids[c.ID] = true
	}
	for i := range a.Conflicts {
		a.Conflicts[i].Claims = slices.DeleteFunc(a.Conflicts[i].Claims, func(id string) bool { return !ids[id] })
	}
	prepareFigures(a, renamed)
}

// plainID is an ID as the analyzer is asked for, or near it.
var plainID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,24}$`)

// plainIDs gives every claim and computation whose ID is not a short plain
// word a new one, wherever it is named. Prompts write IDs outside the
// delimiters around untrusted text, since the model answers by them, and the
// analyzer, which read the pages, writes them freely.
func plainIDs(a *agent.Analysis) {
	taken, renamed := map[string]bool{}, map[string]string{}
	name := func(prefix, id string) {
		if id == "" || plainID.MatchString(id) || renamed[id] != "" {
			return
		}
		n := 1
		for taken[prefix+strconv.Itoa(n)] {
			n++
		}
		renamed[id] = prefix + strconv.Itoa(n)
		taken[renamed[id]] = true
	}
	refs := idRefs(a)
	for _, r := range refs {
		taken[*r] = true
	}
	for i := range a.Computations {
		name("m", a.Computations[i].ID)
	}
	for _, r := range refs {
		name("c", *r)
	}
	for _, r := range refs {
		*r = cmp.Or(renamed[*r], *r)
	}
}

// idRefs are the places a names a claim or a computation by its ID.
func idRefs(a *agent.Analysis) []*string {
	var out []*string
	list := func(ids []string) {
		for i := range ids {
			out = append(out, &ids[i])
		}
	}
	for i := range a.Claims {
		out = append(out, &a.Claims[i].ID)
		if a.Claims[i].Computed != "" {
			out = append(out, &a.Claims[i].Computed)
		}
	}
	for i := range a.Computations {
		out = append(out, &a.Computations[i].ID)
		list(a.Computations[i].Inputs)
	}
	for i := range a.Charts {
		for j := range a.Charts[i].Points {
			out = append(out, &a.Charts[i].Points[j].Ref)
		}
	}
	for i := range a.Conflicts {
		list(a.Conflicts[i].Claims)
	}
	for _, u := range units(a) {
		list(u.r.Claims)
	}
	return out
}

// evidenceURLs are the pages a claim may cite: the ones the run fetched,
// keyed by canonical URL. A run that fetched nothing (search off) has only
// the model's own findings, which the report already presents as
// unverified, so they all count.
func evidenceURLs(findings []agent.Finding) map[string]string {
	retrieved := sourcesRetrieved(findings)
	addrs := pageAddresses(findings)
	out := map[string]string{}
	for _, f := range findings {
		// A URL with no host ("/", " ") canonicalises to "", the key every
		// unresolvable source looks up: keyed, it would back them all.
		if c := tools.CanonicalURL(f.URL); c != "" && (fetched(f) || !retrieved) {
			out[c] = addrs[c]
		}
	}
	return out
}

// claimSources keeps the sources that are evidence, in order and once each,
// as the finding's own URL: the model's "https://x/a/" for the page fetched as
// "https://x/a" listed one page twice, and matched no citation, so the audit
// page badged a fetched page as never fetched. When a finding URL carries only
// search/ad tracking parameters (such as ?srsltid=...) that the model omitted,
// a unique tracking-stripped match resolves it too.
func claimSources(srcs []string, findings []agent.Finding, evidence map[string]string) []string {
	byClean := evidenceTrackingIndex(evidence)
	var out []string
	for _, s := range srcs {
		canon := tools.CanonicalURL(resolveSource(s, findings))
		u := evidence[canon]
		if u == "" {
			u = byClean[stripTrackingQuery(canon)]
		}
		if u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// refSources resolves valid fetched finding URLs from a claim's "[source.block]"
// refs when the analyzer omitted or mangled the claim's sources list.
func refSources(refs []string, findings []agent.Finding, evidence map[string]string) []string {
	var out []string
	for _, ref := range refs {
		page, _, ok := strings.Cut(strings.Trim(strings.TrimSpace(ref), "[]"), ".")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(page)
		if err != nil || n < 1 || n > len(findings) {
			continue
		}
		if u := evidence[tools.CanonicalURL(findings[n-1].URL)]; u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// trackingParams are search and marketing click-tracking query parameters that
// identify no distinct page content.
var trackingParams = map[string]bool{
	"srsltid": true, "fbclid": true, "gclid": true, "dclid": true,
	"msclkid": true, "mc_cid": true, "mc_eid": true, "_hsenc": true, "_hsmi": true,
}

func isTrackingParam(name string) bool {
	lower := strings.ToLower(name)
	return trackingParams[lower] || strings.HasPrefix(lower, "utm_")
}

// stripTrackingQuery removes only known click-tracking parameters from a
// canonical URL, preserving all functional query parameters.
func stripTrackingQuery(canon string) string {
	u, err := url.Parse(canon)
	if err != nil || u.RawQuery == "" {
		return canon
	}
	q := u.Query()
	changed := false
	for k := range q {
		if isTrackingParam(k) {
			q.Del(k)
			changed = true
		}
	}
	if !changed {
		return canon
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// evidenceTrackingIndex maps tracking-stripped canonical URLs to their finding
// URLs, omitting any key that collides across two different findings.
func evidenceTrackingIndex(evidence map[string]string) map[string]string {
	out := map[string]string{}
	ambig := map[string]bool{}
	for canon, raw := range evidence {
		clean := stripTrackingQuery(canon)
		if clean == canon {
			continue
		}
		if prev, ok := out[clean]; ok && prev != raw {
			ambig[clean] = true
			continue
		}
		out[clean] = raw
	}
	for k := range ambig {
		delete(out, k)
	}
	return out
}

// resolveSource turns a source given as the prompt's entry number ("3",
// "#3") into that entry's URL; anything else is returned as it is.
func resolveSource(s string, findings []agent.Finding) string {
	if n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(s), "#")); err == nil && n >= 1 && n <= len(findings) {
		return findings[n-1].URL
	}
	return strings.TrimSpace(s)
}

// govern applies the fact-check to the analysis. Each claim takes the status
// its verdict gives it, checked: a claim with no verdict, or with two, is
// insufficient; a "supported" verdict must quote a passage that is in a page
// the run fetched. A recommendation is approved only when every claim it
// names is supported; otherwise it is blocked, and says which claim failed.
// A fact-check that did not run approves nothing.
//
// It returns the IDs the checker judged that the analysis does not contain,
// which are ignored: a verdict can only judge a claim, never add one.
//
// pages are the findings' fetched pages (fetchedPages), which the run then
// holds the report's quotes to as well.
func govern(a *agent.Analysis, fc *agent.FactCheckResult, fcErr error, findings []agent.Finding,
	pages map[string]*pageText) (unknown []string) {
	// An analysis with no claims gives its recommendations nothing to stand
	// on: they are blocked like any other that names no claim, and prose
	// verdicts are held to the same quote check before the reports list them.
	if len(a.Claims) == 0 {
		settleFigures(a, nil, findings, pages)
		blockUnits(a, nil)
		drawCharts(a, nil, findings, pages)
		if fc != nil && len(fc.Verdicts) > 0 {
			fillVerdictLists(fc, proseEntries(fc.Verdicts, findings, pages))
		} else if fc != nil {
			fc.Verified = unquotedVerified(fc.Verified)
		}
		return nil
	}
	verdicts := map[string][]agent.Verdict{}
	var inferences map[string][]agent.Inference
	if fc != nil {
		applySweepContradictions(a, fc, findings, pages)
		verdicts, unknown = verdictsByClaim(a, fc)
		inferences = inferencesByUnit(a, fc, &unknown)
	}
	for i := range a.Claims {
		if c := &a.Claims[i]; c.Status != statusUnsourced && c.Computed == "" {
			c.Status, c.Note = judge(verdicts[c.ID], fc == nil, uncheckedBy(fcErr, c.ID), findings, pages)
			// The checker cites findings by their number in its prompt.
			c.Note = nameFindings(c.Note, findings)
		}
		settleStrength(&a.Claims[i], verdicts[a.Claims[i].ID], findings, pages)
	}
	// Before the units: a recommendation resting on a computed claim stands
	// or falls with the arithmetic.
	settleFigures(a, verdicts, findings, pages)
	blockUnits(a, inferences)
	drawCharts(a, verdicts, findings, pages)
	// Derived even when the checker answered in the older list shape: its
	// lists say nothing about the claims by ID, and kept as they came they
	// reported as confirmed a claim this pass had rejected.
	if fc != nil {
		fillVerdictLists(fc, claimEntries(a.Claims))
	}
	return unknown
}

// settleStrength is how firmly claim c may be stated: the weaker of what the
// analyzer proposed and what the checker read in quotes that are on their
// pages. Without such a reading it is unknown, not the analyzer's word.
func settleStrength(c *agent.Claim, vs []agent.Verdict, findings []agent.Finding, pages map[string]*pageText) {
	if c.Proposed == nil {
		given := c.AssertionStrength
		c.Proposed = &given
	}
	c.AssertionStrength = ""
	if c.Computed != "" || len(vs) != 1 || c.Status != statusSupported && c.Status != statusPartial {
		return
	}
	if v := vs[0]; v.AssertionStrength != "" && len(v.Evidence) > 0 && quotesLocated(v.Evidence, findings, pages) {
		c.AssertionStrength = agent.WeakerStrength(*c.Proposed, v.AssertionStrength)
	}
}

// hedged reports whether the claim's sources state it as less than settled.
func hedged(c agent.Claim) bool {
	return c.AssertionStrength == agent.StrengthTentative || c.AssertionStrength == agent.StrengthSpeculative
}

// verdictsByClaim groups the verdicts by claim ID and names the IDs that are
// not the analysis's.
func verdictsByClaim(a *agent.Analysis, fc *agent.FactCheckResult) (map[string][]agent.Verdict, []string) {
	known := map[string]bool{}
	for _, c := range a.Claims {
		known[c.ID] = true
	}
	by := map[string][]agent.Verdict{}
	var unknown []string
	for _, v := range fc.Verdicts {
		if known[v.ID] {
			by[v.ID] = append(by[v.ID], v)
		} else if !slices.Contains(unknown, v.ID) {
			unknown = append(unknown, v.ID)
		}
	}
	return by, unknown
}

// judge is a claim's status and why, from the verdicts given for it.
func judge(vs []agent.Verdict, notRun bool, fcErr error, findings []agent.Finding, pages map[string]*pageText) (string, string) {
	switch {
	case notRun:
		reason := "fact_check_unavailable"
		if fcErr != nil {
			reason += ": " + fcErr.Error()
		}
		return statusInsufficient, reason
	case len(pages) == 0:
		return statusInsufficient, "no page was retrieved: the findings are the model's own recollection"
	case len(vs) == 0 && fcErr != nil:
		// Its share of a check run as several calls failed (see checkAll).
		return statusInsufficient, "fact_check_unavailable: " + fcErr.Error()
	case len(vs) == 0:
		return statusInsufficient, "the fact-check gave no verdict for it"
	case len(vs) > 1:
		return statusInsufficient, "the fact-check gave it conflicting verdicts"
	}
	v := vs[0]
	switch v.Status {
	case statusSupported:
		if !quotesLocated(v.Evidence, findings, pages) {
			return statusInsufficient, "quote_not_located: a quoted passage is not in the page it cites; " + v.Reason
		}
		return statusSupported, v.Reason
	case statusPartial, statusContradicted, statusDisputed, statusInsufficient:
		return v.Status, v.Reason
	}
	return statusInsufficient, fmt.Sprintf("the fact-check gave it an unrecognized status %q", v.Status)
}

// fetchedPages maps each page the run fetched to the text it holds. Unlike
// the sources a claim may cite, it has no exception for a run that fetched
// nothing: text the model wrote itself is not a page to quote from, and a
// quote located in it verified the model against its own recollection.
func fetchedPages(findings []agent.Finding) map[string]*pageText {
	pages := map[string]*pageText{}
	saved := savedPages(findings)
	for c, u := range savedByCanon(findings) {
		pages[c] = newPageTextWithTitle(saved[u].Content, saved[u].Title)
	}
	return pages
}

// quotesLocated reports whether there is evidence and every item quotes a
// passage that is in the page it names. Every one, not any: a genuine quote
// beside an invented one left the verdict standing on the invented passage,
// which may be the one that carried the claim. It proves provenance only,
// that the words are the source's; whether they support the claim is the
// checker's judgement.
func quotesLocated(evidence []agent.Evidence, findings []agent.Finding, pages map[string]*pageText) bool {
	for _, e := range evidence {
		page, ok := lookupPage(tools.CanonicalURL(resolveSource(e.Source, findings)), pages)
		if !ok || !page.locate(e.Quote) {
			return false
		}
	}
	return len(evidence) > 0
}

// lookupPage is what pages, by canonical URL, has for a page: under its own
// address, or else the only one that differs in nothing but tracking
// parameters.
func lookupPage[T any](canon string, pages map[string]T) (T, bool) {
	if p, ok := pages[canon]; ok {
		return p, true
	}
	want := stripTrackingQuery(canon)
	var none, match T
	found := false
	for k, p := range pages {
		if stripTrackingQuery(k) != want {
			continue
		}
		if found {
			return none, false
		}
		match, found = p, true
	}
	return match, found
}

// pageText is a fetched page and the forms of it locate compares quotes
// against, each worked out the first time a quote needs it. Every claim
// citing a page used to normalise the whole page again, and twice more for
// the hyphen-joined variants: 80 ms a quote on a 40 KB scraped page, some six
// seconds on a wide fact-check, recomputing a pure function of the page.
// It is not safe for concurrent use.
type pageText struct {
	text  string // plainChars
	title *pageText
	// visible and joined are valid once their flags are set: either can
	// legitimately be empty.
	visible    textForm
	joined     []textForm
	hasVisible bool
	hasJoined  bool
	// loose are the visible and joined texts as the report's quotes are
	// held to them (looseTexts); literal is the page as a quote of code is
	// compared (literalForm).
	loose                []string
	literal              string
	hasLoose, hasLiteral bool
}

func newPageText(page string) *pageText { return &pageText{text: plainChars(page)} }

func newPageTextWithTitle(page, title string) *pageText {
	p := newPageText(page)
	if t := strings.TrimSpace(title); t != "" {
		p.title = newPageText(t)
	}
	return p
}

// locate reports whether quote is a contiguous passage of the page, both
// compared as the text a reader sees: link targets, emphasis and code
// delimiters, backslash escapes and table bars removed, typographic quotes and
// dashes made plain, and whitespace collapsed. Only markup is removed. An
// underscore inside a word (cache_size) or a lone asterisk (2*3) is text and
// stays. Case, numbers, word order and accents are kept: they are what a quote
// is evidence of. A paraphrase or an elided quote is not located, nor is one
// that starts or stops inside a word or a number of the page (holdsWhole).
//
// A quote the visible text does not hold, as one that opens emphasis and does
// not close it, is looked for in the page as written. One it holds only cut is
// not: the page as written is the same passage with the cut harder to see.
//
// A quote with invisible characters is tried as given first, whatever the rest
// finds: it may be code, and not say so, where the page keeps them.
func (p *pageText) locate(quote string) bool {
	if p.locateOwn(quote) {
		return true
	}
	return p.title != nil && p.title.locateOwn(quote)
}

// QuoteOnPage reports whether quote is a passage of page or of its title, by
// the rule the fact-check's own quotes are held to (locate).
func QuoteOnPage(quote, page, title string) bool {
	return newPageTextWithTitle(page, title).locate(quote)
}

func (p *pageText) locateOwn(quote string) bool {
	q := strings.TrimSpace(plainChars(quote))
	if q == "" {
		return false
	}
	if given := strings.TrimSpace(composed(quote)); given != q && p.holdsRaw(given) {
		return true
	}
	cut := false
	return p.locateVisible(visibleText(q), func(f textForm, vq string) bool {
		cut = cut || strings.Contains(f.text, vq)
		return f.holdsWhole(vq)
	}) || !cut && p.holdsRaw(q)
}

// applySweepContradictions lets a located contradicted/disputed verdict from
// the global cross-source contradiction sweep override a supported support-call
// verdict. Unlocated sweep claims are ignored so hallucinated contradictions
// cannot knock out supported claims. Because the cross-source sweep excerpts
// each page without the citing claim's query terms, a sweep override must cite
// at least one located quote from a different fetched page than the page(s)
// the supported verdict already located its quotes on. A contradiction that is
// only a range beside a figure inside it is set aside (figuresAgree).
func applySweepContradictions(a *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, pages map[string]*pageText) int {
	if fc == nil || len(fc.SweepVerdicts) == 0 {
		return 0
	}
	overrides := locatedSweepOverrides(fc.SweepVerdicts, findings, pages)
	fc.SweepVerdicts = nil
	if len(overrides) == 0 {
		return 0
	}
	applied := 0
	for i := range fc.Verdicts {
		v := &fc.Verdicts[i]
		sv, ok := overrides[v.ID]
		if !ok || v.Status != statusSupported {
			continue
		}
		if quotesLocated(v.Evidence, findings, pages) && !hasCrossSourceQuote(sv.Evidence, v.Evidence, findings) {
			continue
		}
		if quotesLocated(v.Evidence, findings, pages) && figuresAgree(claimText(a, v.ID), sv.Evidence) {
			v.SweepNote = "Another page was said to contradict this, but its figure overlaps the claim's: " + strconv.Quote(sv.Evidence[0].Quote)
			continue
		}
		v.Status = sv.Status
		v.Reason = "cross-source sweep: " + sv.Reason
		v.Evidence = sv.Evidence
		v.AssertionStrength = sv.AssertionStrength
		applied++
	}
	return applied
}

func claimText(a *agent.Analysis, id string) string {
	for _, c := range a.Claims {
		if c.ID == id {
			return c.Text
		}
	}
	return ""
}

// figuresAgree reports whether every quote said to contradict a claim says
// what the claim does with a figure or range that overlaps its own.
func figuresAgree(claim string, against []agent.Evidence) bool {
	return len(against) > 0 && !slices.ContainsFunc(against, func(e agent.Evidence) bool {
		return !compute.Compatible(claim, e.Quote)
	})
}

// hasCrossSourceQuote reports whether sweepEvidence cites at least one fetched
// page different from the page(s) already cited by supportEvidence.
func hasCrossSourceQuote(sweepEvidence, supportEvidence []agent.Evidence, findings []agent.Finding) bool {
	cited := map[string]bool{}
	for _, e := range supportEvidence {
		if k := stripTrackingQuery(tools.CanonicalURL(resolveSource(e.Source, findings))); k != "" {
			cited[k] = true
		}
	}
	for _, e := range sweepEvidence {
		if k := stripTrackingQuery(tools.CanonicalURL(resolveSource(e.Source, findings))); k != "" && !cited[k] {
			return true
		}
	}
	return false
}

// sweepBill takes the bill of fc's sweep answers that were kept by their
// IDs, once: the Driver counts it as waste if the sweep changes no verdict.
func sweepBill(fc *agent.FactCheckResult) int64 {
	if fc == nil {
		return 0
	}
	bill := fc.SweepBilled
	fc.SweepBilled = 0
	return bill
}

func locatedSweepOverrides(sweep []agent.Verdict, findings []agent.Finding, pages map[string]*pageText) map[string]agent.Verdict {
	overrides := map[string]agent.Verdict{}
	for _, sv := range sweep {
		if sv.Status != statusContradicted && sv.Status != statusDisputed {
			continue
		}
		if _, exists := overrides[sv.ID]; exists || !quotesLocated(sv.Evidence, findings, pages) {
			continue
		}
		overrides[sv.ID] = sv
	}
	return overrides
}

// locateVisible is locate's comparison as visible text, of a quote already
// made visible text, with has deciding whether a form of the page holds it:
// the report's quote check keeps the word edges its own way (within).
func (p *pageText) locateVisible(vq string, has func(f textForm, sub string) bool) bool {
	if vq == "" {
		return false
	}
	if has(p.visibleForm(), vq) {
		return true
	}
	for _, j := range p.joinedForms() {
		if has(j, vq) {
			return true
		}
	}
	return false
}

// visibleForm is the page's visible text, worked out the first time.
func (p *pageText) visibleForm() textForm {
	if !p.hasVisible {
		p.visible, p.hasVisible = newTextForm(p.text), true
	}
	return p.visible
}

// joinedForms are the page's visible text with words hyphenated across a
// line joined, worked out the first time. PDF text breaks words across
// lines with a hyphen ("capital re-\nserves"), and a real hyphen can fall at
// a line end too ("well-\nknown"): the line is joined both ways, only as a
// last attempt.
func (p *pageText) joinedForms() []textForm {
	if !p.hasJoined {
		// Decoded first: the hyphen can be an entity ("&shy;").
		decoded := placed{s: p.text}.decoded().s
		for _, j := range hyphenJoins(decoded) {
			p.joined = append(p.joined, decodedForm(j))
		}
		if lp := linkParenJoin(decoded); lp != "" {
			p.joined = append(p.joined, decodedForm(lp))
			for _, j := range hyphenJoins(lp) {
				p.joined = append(p.joined, decodedForm(j))
			}
		}
		p.hasJoined = true
	}
	return p.joined
}

// linkParenJoin drops whitespace between a non-image Markdown link and a
// following opening parenthesis ("... [Section 6](url) (1)" -> "[Section 6](url)(1)").
// Scrapers sometimes insert a space after </a> before "(1)" or "(a)"; keeping
// this as a joinedForms fallback lets visibleForm preserve the space for normal
// prose ("[Org](url) (Full Name)") while verbatim quotes without the space
// still locate.
func linkParenJoin(s string) string {
	var edits []edit
	for _, m := range mdLinkParen.FindAllStringSubmatchIndex(s, -1) {
		if s[m[0]] == '!' {
			continue
		}
		edits = append(edits, edit{from: m[4], to: m[5]})
	}
	if len(edits) == 0 {
		return ""
	}
	return placed{s: s}.edited(edits).s
}

// hyphenJoins is s with its line-end hyphens joined both ways, those kept
// each a brokenHyphen. A text with no "-\n" has nothing to join, and none.
func hyphenJoins(s string) []string {
	if !strings.Contains(s, "-\n") {
		return nil
	}
	return []string{lineHyphen.ReplaceAllString(s, "$1$2"), lineHyphen.ReplaceAllString(s, "$1"+string(rune(brokenHyphen))+"$2")}
}

// lineHyphen is a word hyphenated across a line break.
var lineHyphen = regexp.MustCompile(`(\p{L})-\n[ \t]*(\p{Ll})`)

var (
	// A link's target may hold one level of parentheses (a_(b)), and its
	// label one pair of brackets: a citation link is "[[43]](...)".
	mdLink = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\]]*\])*)\]\((?:[^()\s` + codedSpaces + `]|\([^()\s` + codedSpaces + `]*\))*(?:[\s` + codedSpaces + `]+"[^"]*")?\)`)
	// mdLinkBreak is a link and the whitespace after it up to punctuation,
	// a closing quotation mark, or an emphasis marker; linkBreaks decides
	// whether that whitespace is the scraper's line break, to drop.
	mdLinkBreak = regexp.MustCompile(mdLink.String() + `([\s` + codedSpaces + `]+)([,.;:!?)\x{201d}\x{2019}\x{00bb}"']|[_*]+)`)
	mdLinkParen = regexp.MustCompile(mdLink.String() + `([\s` + codedSpaces + `]+)\(`)
	htmlBreak   = regexp.MustCompile(`(?i)<br\s*/?>`)
	// A numbered citation marker ("[43]") sits inside the sentence it cites,
	// and a quote of that sentence leaves it out.
	mdCite     = regexp.MustCompile(`\[[\d` + codedDigits + `]{1,4}\]`)
	mdEscape   = regexp.MustCompile("\\\\([\\\\`*_{}\\[\\]()#+\\-.!|>~])")
	mdCode     = regexp.MustCompile("`([^`]*)`")
	mdStrong   = regexp.MustCompile(`(\*\*|__)([^\s` + codedSpaces + `](?:.*?[^\s` + codedSpaces + `])?)(\*\*|__)`)
	mdStar     = regexp.MustCompile(`(^|[^*\p{L}\p{N}` + codedWords + `])\*([^*\s` + codedSpaces + `](?:[^*]*[^*\s` + codedSpaces + `])?)\*`)
	mdUnder    = regexp.MustCompile(`(^|[^\p{L}\p{N}_` + codedWords + `])_([^_\s` + codedSpaces + `](?:[^_]*[^_\s` + codedSpaces + `])?)_($|[^\p{L}\p{N}_` + codedWords + `])`)
	plainPunct = map[rune]string{'|': " ", '’': "'", '‘': "'", '“': `"`, '”': `"`, '–': "-", '—': "-", '\u00a0': " "}
)

func visibleText(s string) string { return placed{s: s}.decoded().shown().s }

// linkBreaks are the line breaks to drop that a scraper writes after a link when
// punctuation or the emphasis around the link comes next ("[Zorblax](url)\n,
// built by", "_[Journal](url)\n_ and"). Made a space, the break put
// "Zorblax , built by" between the page and a verbatim quote of it. Only
// that whitespace goes, and only where it cannot join what was apart:
// punctuation before a digit stays apart ("1[[2]](url)\n.5" is not 1.5), and
// a marker joins only the same marker opening right before the link.
func linkBreaks(s string) []edit {
	var breaks []edit
	for _, m := range mdLinkBreak.FindAllStringSubmatchIndex(s, -1) {
		if breakJoins(s, m[0], m[1], s[m[6]:m[7]]) {
			breaks = append(breaks, edit{from: m[4], to: m[5]})
		}
	}
	return breaks
}

// breakJoins is whether the whitespace before mark, after the link at
// start, is a scraper's break to drop; end is where mark ends.
func breakJoins(s string, start, end int, mark string) bool {
	next := s[end:]
	if r, _ := utf8.DecodeRuneInString(next); r >= codeBase {
		if plain, ok := uncoded(r); ok {
			next = plain
		}
	}
	if mark == "!" && strings.HasPrefix(next, "[") {
		return false // an image, not the end of a sentence
	}
	if mark == `"` || mark == `'` {
		return strings.HasSuffix(s[:start], mark)
	}
	if mark[0] != '_' && mark[0] != '*' {
		return next == "" || next[0] < '0' || next[0] > '9'
	}
	return strings.HasSuffix(s[:start], mark) && (next == "" || strings.ContainsRune(" \n,.;:!?)", rune(next[0])))
}

// maxEmphasisPasses bounds stripEmphasis. A pass frees only the innermost
// level of nested emphasis, so the passes grew with the nesting: a 40 KB
// scraped page of " *a" nested 6,666 deep took 6,667 passes over the whole
// page, 20 seconds of a fact-check's quote location and as long again for
// each other form of the page, where Esc could not stop it. The pages of
// real runs settle by the fourth pass, the one that changes nothing.
const maxEmphasisPasses = 10

// stripEmphasis is t with its emphasis markers removed, and whether that
// settled within maxEmphasisPasses. Text that has not settled is not taken as
// visible text: the markers left in it held a quote of "*a" that the settled
// text does not, so only the exact match can locate a quote in it.
//
// Emphasis rules are applied until nothing changes: a match takes the space
// after it, so in "_subprime_ _mortgages_" one pass freed only the first word.
func (t placed) stripEmphasis() (placed, bool) {
	for range maxEmphasisPasses {
		prev := t.s
		t = t.keep(mdStrong, 2).keep(mdStar, 1, 2).keep(mdUnder, 1, 2, 3)
		if t.s == prev {
			return t, true
		}
	}
	return t, false
}

// unit is one statement of the answer the fact-check governs: a
// recommendation (r1, r2, ...) or a conclusion (k1, k2, ...), known by its
// place in the analysis, since the analyzer gives them no IDs.
type unit struct {
	id string
	r  *agent.Recommendation
}

// units are the analysis's recommendations, then its conclusions.
func units(a *agent.Analysis) []unit {
	var out []unit
	for i := range a.Recommendations {
		out = append(out, unit{"r" + strconv.Itoa(i+1), &a.Recommendations[i]})
	}
	for i := range a.Conclusions {
		out = append(out, unit{"k" + strconv.Itoa(i+1), &a.Conclusions[i]})
	}
	return out
}

// unitByID finds a unit by its ID.
func unitByID(a *agent.Analysis, id string) (unit, bool) {
	for _, u := range units(a) {
		if u.id == id {
			return u, true
		}
	}
	return unit{}, false
}

// statement is how a unit reads to the fact-check and the repair pass.
func statement(r agent.Recommendation) string {
	if r.Statement != "" {
		return "conclude: " + r.Statement
	}
	return "choose " + r.Choose + " when " + r.When
}

// blockUnits blocks every unit that names a claim that is not supported, or
// names none: the claims it names are its premises, and a conclusion
// standing on what is left after one of them failed is one the evidence did
// not reach. One whose premises all passed is blocked too unless the
// fact-check found it follows from them: supported claims do not make a
// conclusion follow. inferences is nil when there was no fact-check.
func blockUnits(a *agent.Analysis, inferences map[string][]agent.Inference) {
	byID := map[string]agent.Claim{}
	for _, c := range a.Claims {
		byID[c.ID] = c
	}
	for _, u := range units(a) {
		r := u.r
		if len(r.Claims) == 0 {
			r.Blocked = "it names no claim to rest on"
			continue
		}
		reasons := failedPremiseReasons(r, a, byID)
		if len(reasons) == 0 {
			reasons = unstatedNonQuestionFigures(r, a, byID, a.Question)
		}
		if len(reasons) == 0 && inferences != nil {
			reasons = inferenceFailure(inferences[u.id])
		}
		r.Blocked = strings.Join(reasons, "; ")
	}
}

func failedPremiseReasons(r *agent.Recommendation, a *agent.Analysis, byID map[string]agent.Claim) []string {
	var reasons []string
	r.Failed = nil
	for _, id := range r.Claims {
		c, ok := byID[id]
		switch {
		case !ok && computationOf(a, id) != nil:
			// A conclusion may rest on a computation itself: it stands or
			// falls with it. A run's "m1" was refused as no claim.
			if m := computationOf(a, id); !m.Valid {
				reasons = append(reasons, id+" could not be computed: "+m.Reason)
				r.Failed = append(r.Failed, id)
			}
		case !ok:
			reasons = append(reasons, id+" is not a claim of the analysis")
		case c.Status != statusSupported:
			reasons = append(reasons, id+" "+c.Status+": "+c.Note)
			r.Failed = append(r.Failed, id)
		}
	}
	return reasons
}

// inferenceFailure is why a unit whose premises passed does not stand on the
// checker's judgement of it, or nothing when it does.
func inferenceFailure(vs []agent.Inference) []string {
	switch {
	case len(vs) == 0:
		return []string{"the fact-check did not judge whether it follows from its claims"}
	case len(vs) > 1:
		return []string{"the fact-check judged it more than once"}
	case !vs[0].Follows:
		return []string{followPrefix + vs[0].Reason}
	}
	return nil
}

// inferencesByUnit groups the checker's judgements by unit ID, adding to
// unknown the IDs that are not a unit's.
func inferencesByUnit(a *agent.Analysis, fc *agent.FactCheckResult, unknown *[]string) map[string][]agent.Inference {
	known := map[string]bool{}
	for _, u := range units(a) {
		known[u.id] = true
	}
	by := map[string][]agent.Inference{}
	for _, inf := range fc.Inferences {
		if !known[inf.ID] {
			*unknown = append(*unknown, inf.ID)
			continue
		}
		by[inf.ID] = append(by[inf.ID], inf)
	}
	return by
}

// approvedUnits are the recommendations and conclusions the fact-check let
// stand, recommendations first.
func approvedUnits(a *agent.Analysis) []agent.Recommendation {
	var out []agent.Recommendation
	for _, u := range approved(a) {
		out = append(out, *u.r)
	}
	return out
}

// approved are the approvedUnits with their IDs.
func approved(a *agent.Analysis) []unit {
	return slices.DeleteFunc(units(a), func(u unit) bool { return u.r.Blocked != "" })
}

// answerUnits splits the approved units into those the answer prints and the
// conclusions it leaves out because a recommendation covers them. On a choice
// the analyzer often wrote each recommendation again as a conclusion, and the
// answer stated every criterion twice. Only the rendering leaves them out: the
// analysis keeps them, approved, for audit.
func answerUnits(a *agent.Analysis) (printed, covered []agent.Recommendation) {
	for _, r := range approvedUnits(a) {
		if coveredByRecommendation(a, r) {
			covered = append(covered, r)
		} else {
			printed = append(printed, r)
		}
	}
	return printed, covered
}

// coveredByRecommendation reports whether r is a conclusion whose every claim
// one approved recommendation rests on too. It takes a single recommendation,
// never several together: a conclusion drawn across two of them ("A costs
// less than B") is a comparison neither states.
func coveredByRecommendation(a *agent.Analysis, r agent.Recommendation) bool {
	if r.Statement == "" || len(r.Claims) == 0 {
		return false
	}
	return slices.ContainsFunc(a.Recommendations, func(rec agent.Recommendation) bool {
		return rec.Blocked == "" &&
			!slices.ContainsFunc(r.Claims, func(id string) bool { return !slices.Contains(rec.Claims, id) })
	})
}

// verdictEntry is one line of the fact-check lists the reports render.
type verdictEntry struct{ text, status, note string }

// claimEntries are the claims with the statuses this pass gave them.
func claimEntries(claims []agent.Claim) []verdictEntry {
	var out []verdictEntry
	for _, c := range claims {
		// By its words: the ID is the run's, and the report is read without it.
		out = append(out, verdictEntry{c.Text, c.Status, c.Note})
	}
	return out
}

// proseEntries are the claims the checker split out of prose, each held to
// the same quote check a claim of the analysis is.
func proseEntries(vs []agent.Verdict, findings []agent.Finding, pages map[string]*pageText) []verdictEntry {
	var out []verdictEntry
	for _, v := range vs {
		status, note := v.Status, v.Reason
		if status == statusSupported && (len(pages) == 0 || !quotesLocated(v.Evidence, findings, pages)) {
			status, note = statusInsufficient, "quote_not_located: "+v.Reason
		}
		out = append(out, verdictEntry{cmp.Or(strings.TrimSpace(v.Claim), v.ID), status, nameFindings(note, findings)})
	}
	return out
}

// unquotedVerified is the older reply shape's verified list with every
// positive entry turned down: its evidence is free text ("source 1"), so
// there is no quote to hold to a page. The entry stays, with what the checker
// said of it, for whoever reads the run's .json. vs is not changed: it may be
// a saved run's.
func unquotedVerified(vs []agent.VerifiedClaim) []agent.VerifiedClaim {
	out := slices.Clone(vs)
	for i := range out {
		if !out[i].Verified {
			continue
		}
		out[i].Verified = false
		note := "quote_not_located: the checker called it verified but quoted no passage"
		if said := strings.TrimSpace(out[i].Evidence); said != "" {
			note += "; its evidence: " + said
		}
		out[i].Evidence = note
	}
	return out
}

// fillVerdictLists replaces the fact-check's verified, unverified and
// contradiction lists, which the reports render, with the given entries.
func fillVerdictLists(fc *agent.FactCheckResult, entries []verdictEntry) {
	fc.Verified, fc.Unverified, fc.Contradictions = nil, nil, nil
	for _, e := range entries {
		switch e.status {
		case statusSupported:
			fc.Verified = append(fc.Verified, agent.VerifiedClaim{Claim: e.text, Verified: true, Evidence: e.note})
		case statusPartial:
			fc.Verified = append(fc.Verified, agent.VerifiedClaim{Claim: e.text, Verified: false, Evidence: "partial: " + e.note})
		case statusContradicted, statusDisputed:
			fc.Contradictions = append(fc.Contradictions, agent.Contradiction{Claim: e.text, Sources: []string{e.status + ": " + e.note}})
		default:
			fc.Unverified = append(fc.Unverified, e.text+" — "+e.status+": "+e.note)
		}
	}
}

// claimsToCheck is what the fact-checker verifies: the analysis's claims when
// it made them, since those are what the report is built from and each can
// be judged on its own; the answer prose otherwise. Either can be a page's
// sentence copied whole, so both are fenced like the pages.
func claimsToCheck(a *agent.Analysis) string {
	if len(a.Claims) == 0 {
		return agent.Untrusted(a.Answer)
	}
	var sb strings.Builder
	writePremisePackets(&sb, a, nil, premiseSources{})
	sb.WriteString("Claims:\n")
	writeClaims(&sb, a.Claims)
	return sb.String()
}

// writePremisePackets lists the units, each followed by the full text of the
// claims it names and nothing else, for the fact-check to judge the
// inference on. Listed by ID at the end of the claims, the premises were
// dozens of lines away among thirty-six claims and pages of evidence, and
// the check approved a recommendation that turned its rule's "and" into
// "or" in five runs out of eleven. only limits the list to those IDs. src adds
// where the premises come from (see premiseSources).
func writePremisePackets(sb *strings.Builder, a *agent.Analysis, only []string, src premiseSources) {
	byID := map[string]agent.Claim{}
	for _, c := range a.Claims {
		byID[c.ID] = c
	}
	wrote := false
	for _, u := range units(a) {
		if only != nil && !slices.Contains(only, u.id) {
			continue
		}
		if !wrote {
			sb.WriteString("Recommendations and conclusions to judge, each with the premises it names:\n")
			wrote = true
		}
		writeOnePremisePacket(sb, a, u, byID, a.Question)
		writeUnitSources(sb, u.r, byID, src)
	}
	if wrote {
		sb.WriteString("\n")
	}
}

func writeOnePremisePacket(sb *strings.Builder, a *agent.Analysis, u unit, byID map[string]agent.Claim, question string) {
	fmt.Fprintf(sb, "  - %s: %s\n", u.id, agent.Untrusted(statement(*u.r)))
	if qExtra := unstatedQuestionFigures(u.r, a, byID, question); len(qExtra) > 0 {
		fmt.Fprintf(sb, "      [audit note: statement uses figure(s) %s from the question not stated verbatim in its cited premises; mark follows=false unless the premises, read as their source passages identify them, genuinely cover that range/condition or explicitly note its absence]\n", strings.Join(qExtra, ", "))
	}
	hedge := false
	for _, id := range u.r.Claims {
		if c, ok := byID[id]; ok {
			hedge = hedge || hedged(c)
			scope := ""
			if c.Scope != "" {
				scope = " [scope: " + c.Scope + "]"
			}
			fmt.Fprintf(sb, "      premise %s%s: %s\n", id, strengthMark(c), agent.Untrusted(c.Text+scope))
		} else {
			fmt.Fprintf(sb, "      premise %s: (not a claim of the analysis)\n", id)
		}
	}
	if hedge {
		sb.WriteString("      [audit note: a premise marked tentative or speculative is only that: mark follows=false if the statement asserts it as settled fact, dropping the hedge]\n")
	}
}

// strengthMark is a claim's assertion strength as the prompts show it.
func strengthMark(c agent.Claim) string {
	if c.AssertionStrength == "" {
		return ""
	}
	return " [assertion strength: " + c.AssertionStrength + "]"
}

// writeClaims lists claims one per line with what they are about and where
// they come from; a claim no retrieved page backs says so, and a checked
// claim that did not pass says how it failed. That note is the checker's, and
// can name or quote a page (see nameFindings), so it is fenced as one, and so
// is the claim, which can be a page's sentence copied whole. Its ID and status
// are the program's and stay outside.
func writeClaims(sb *strings.Builder, claims []agent.Claim) {
	for _, c := range claims {
		about := strings.Trim(c.Option+" / "+c.Criterion, " /")
		if c.Scope != "" {
			about = strings.Trim(about+"; "+c.Scope, "; ")
		}
		src := strings.Join(c.Sources, ", ")
		if src == "" {
			src = "no retrieved source"
		}
		said := fmt.Sprintf("[%s] %s (%s)", about, c.Text, src)
		if c.Qualifier != "" {
			said += fmt.Sprintf(" [numeric qualifier: %s]", c.Qualifier)
		}
		if c.Value != "" && c.Computed == "" {
			// The figure the program computes with: the check judges it too.
			said += fmt.Sprintf(" [value: %s]", withUnit(c.Value, c.Unit))
		}
		fmt.Fprintf(sb, "  - %s %s", c.ID, agent.Untrusted(said))
		// Only once checked: the checker reads the quotes' strength for itself.
		if c.Status != "" {
			sb.WriteString(strengthMark(c))
		}
		// A computed claim's note is the arithmetic it was decided on, which
		// is what the figure stands on whether or not it passed.
		if c.Status != "" && (c.Status != statusSupported || c.Computed != "") {
			fmt.Fprintf(sb, " — %s: %s", c.Status, agent.Untrusted(c.Note))
		}
		sb.WriteString("\n")
	}
}

// checkedSummarizePrompt is the summarizer's input when the analysis made
// claims: the checked decision and nothing unchecked. The analyzer's answer
// prose, its topic lists and its own conflict resolutions are left out: they
// were written before the fact-check, and a rejected conclusion in any of
// them reached the report through the summarizer.
func checkedSummarizePrompt(question string, a *agent.Analysis, fc *agent.FactCheckResult, findings []agent.Finding, retrieved bool) string {
	var sb strings.Builder
	sb.WriteString("Question: ")
	sb.WriteString(question)
	sb.WriteString("\n\n")
	if a.Interpretation != "" {
		sb.WriteString("How the question is read: ")
		sb.WriteString(agent.Untrusted(a.Interpretation))
		sb.WriteString("\n\n")
	}
	writeDecided(&sb, a)
	var supported, against, failed []agent.Claim
	lost := overruled(a)
	for _, c := range a.Claims {
		switch {
		case c.Status != statusSupported:
			failed = append(failed, c)
		case lost[c.ID]:
			against = append(against, c)
		default:
			supported = append(supported, c)
		}
	}
	if len(supported) > 0 {
		sb.WriteString("Supported claims, the only facts to state:\n")
		writeClaims(&sb, supported)
		if slices.ContainsFunc(supported, hedged) {
			sb.WriteString("A claim marked tentative or speculative is one its source hedges: keep the hedge wherever you state it (\"may\", \"early results suggest\"), and never write it as settled fact.\n")
		}
		sb.WriteString("\n")
	}
	if len(against) > 0 {
		sb.WriteString("Claims that are true of what a source says, on the side of a disagreement the approved answer" +
			" was decided against. Never state one as fact or as the answer: leave it out, or name it only beside the" +
			" supported claims that overrule it:\n")
		writeClaims(&sb, against)
		sb.WriteString("\n")
	}
	if len(failed) > 0 {
		sb.WriteString("Claims that did not pass the fact-check. Never state them as fact: a disputed one may be" +
			" described as a disagreement where it bears on the answer, the rest belong under the limits:\n")
		writeClaims(&sb, failed)
		sb.WriteString("\n")
	}
	if fc == nil {
		sb.WriteString("The fact-check could not be completed, so nothing passed verification. Say so, without" +
			" implying the candidate recommendations are wrong.\n\n")
	}
	if len(a.Computations) > 0 || len(a.Charts) > 0 {
		sb.WriteString("The program appends a \"## " + promptLabel(a, "computed") + "\" section with its computations" +
			" and charts. Do not write that section or redraw its tables. State a figure only as a supported claim" +
			" gives it; never add, divide or otherwise compute one yourself.\n\n")
	}
	writeGaps(&sb, a.Gaps)
	sb.WriteString("Sources (title, URL, content) — link and quote these:\n")
	writeFindings(&sb, findings)
	if !retrieved {
		sb.WriteString(unretrievedNote)
	}
	return sb.String()
}

// overruled are the supported claims on the losing side of a conflict: the
// conflict names a claim an approved statement rests on, and these, which
// none does. The analyzer keeps a position the evidence resolves against in
// its conflicts, and its resolutions are withheld from the summarizer as
// unchecked; but the claim stating that position ("one source claims the
// highest inclination is 72.4°") passed the check as an accurate report of
// the page, and reached the summarizer among the only facts to state, with
// nothing to say it lost. Which side lost is read from what the approved
// answer rests on, not from the resolution's words.
func overruled(a *agent.Analysis) map[string]bool {
	used := approvedClaims(a)
	lost := map[string]bool{}
	for _, c := range a.Conflicts {
		if !slices.ContainsFunc(c.Claims, func(id string) bool { return used[id] }) {
			continue
		}
		for _, id := range c.Claims {
			if !used[id] {
				lost[id] = true
			}
		}
	}
	return lost
}

// approvedClaims are the claims the approved units rest on.
func approvedClaims(a *agent.Analysis) map[string]bool {
	used := map[string]bool{}
	for _, r := range approvedUnits(a) {
		for _, id := range r.Claims {
			used[id] = true
		}
	}
	return used
}

// writeDecided tells the summarizer the program writes the answer, from the
// approved recommendations and conclusions, and names the ones not
// established, which it may explain but never assert.
func writeDecided(sb *strings.Builder, a *agent.Analysis) {
	sb.WriteString("The report's \"## ")
	sb.WriteString(promptLabel(a, "answer"))
	sb.WriteString("\" section is written by the program: it states the" +
		" approved recommendations and conclusions and names the others as not established. Do not write an answer" +
		" or restate it: open with a heading for the supporting explanation.\n")
	printed, covered := answerUnits(a)
	if len(printed) == 0 {
		sb.WriteString("Nothing was approved.\n")
	}
	if len(supportedFacts(a)) > 0 {
		sb.WriteString("With nothing approved, that section also lists a few of the supported claims below as they" +
			" are: explain what they mean for the question instead of listing them again.\n")
	}
	for _, r := range printed {
		fmt.Fprintf(sb, "  - Approved: %s [%s]\n", agent.Untrusted(statement(r)), strings.Join(r.Claims, ", "))
	}
	for _, r := range covered {
		fmt.Fprintf(sb, "  - Approved, but not printed there, since a recommendation rests on the same claims: %s [%s]\n",
			agent.Untrusted(statement(r)), strings.Join(r.Claims, ", "))
	}
	sb.WriteString("\n")
	if blocked := notEstablishedUnits(a); len(blocked) > 0 {
		// The reason is the checker's, given so the limits can say what the
		// sources lack; written into the report as given ("it states 2024,
		// which none of its claims states") it read as the pipeline talking
		// to itself.
		sb.WriteString("Not established: a claim each rests on did not pass the fact-check, or it does not follow" +
			" from them. Never assert them. Under the limits, say in the reader's terms what the sources lack" +
			" for each (a missing year, a different measure, a region not covered); never mention the fact-check," +
			" claims, premises, the analysis or the run, and never quote the reason given here:\n")
		for _, r := range blocked {
			fmt.Fprintf(sb, "  - %s — %s\n", agent.Untrusted(statement(r)), agent.Untrusted(r.Blocked))
		}
		sb.WriteString("\n")
	}
	if revisedOut := replacedBlockedUnits(a); len(revisedOut) > 0 {
		sb.WriteString("Revised out of the answer: the blocked statements below were replaced by narrower" +
			" approved versions above. Do not reintroduce their unsupported wording, superlatives or extra" +
			" assertions in the report body; never mention the fact-check, claims, premises or the run, and" +
			" never quote the reasons given here:\n")
		for _, r := range revisedOut {
			fmt.Fprintf(sb, "  - %s — %s\n", agent.Untrusted(statement(r)), agent.Untrusted(r.Blocked))
		}
		sb.WriteString("\n")
	}
}

// renderAnswer is the report's answer section, written from the checked
// decision rather than left to the summarizer, whose prose could state a
// recommendation the fact-check blocked. The approved recommendations come
// first, in the analyzer's own words and the question's language, without
// the conclusions that only repeat one (see answerUnits). The
// blocked ones follow as not established, each with the claim that failed:
// without them a two-option question answered for one option read as a
// decisive win for it, when the other was only not verified in this run.
// They are left out when the check did not run or had nothing to check
// against, since then there is no reason per option to give. When nothing was
// approved, a few supported claims follow (see writeSupportedFacts).
func renderAnswer(a *agent.Analysis) string {
	var sb strings.Builder
	sb.WriteString("## ")
	sb.WriteString(label(a, "answer"))
	sb.WriteString("\n\n")
	ok, _ := answerUnits(a)
	switch {
	case len(units(a)) == 0:
		sb.WriteString(label(a, "no_conclusion"))
		sb.WriteString("\n")
	case len(ok) == 0:
		sb.WriteString(label(a, noApproval(a)))
		sb.WriteString("\n")
	}
	for _, r := range ok {
		writeChoice(&sb, r)
	}
	if noApproval(a) != noApprovalEvidence {
		return sb.String()
	}
	blocked := notEstablishedUnits(a)
	if len(blocked) > 0 {
		sb.WriteString("\n")
		sb.WriteString(label(a, "not_established"))
		sb.WriteString(":\n\n")
		// Candidate wording reads like an asserted finding, even below a
		// caution label. The limits explain the missing evidence; the audit
		// keeps the candidate and its rejection reason. An option approved
		// above on other terms is not named: its bare name here read as the
		// answer withdrawing what it had just recommended.
		named := writeNotEstablishedItems(&sb, a, ok, blocked)
		if !named {
			sb.WriteString(label(a, "limits_notice") + "\n")
		}
	}
	writeSupportedFacts(&sb, a)
	return sb.String()
}

func writeNotEstablishedItems(sb *strings.Builder, a *agent.Analysis, ok, blocked []agent.Recommendation) bool {
	seen := map[string]bool{}
	for _, r := range ok {
		seen[wordKey(r.Choose)] = true
	}
	byID := map[string]agent.Claim{}
	for _, c := range a.Claims {
		byID[c.ID] = c
	}
	usedApproved := approvedClaims(a)
	named := false
	for _, r := range blocked {
		if name := readerText(r.Choose); name != "" {
			if !seen[wordKey(name)] {
				fmt.Fprintf(sb, "- %s\n", name)
				seen[wordKey(name)], named = true, true
			}
			continue
		}
		for _, topic := range blockedConclusionTopics(r, byID, usedApproved) {
			if !seen[wordKey(topic)] {
				fmt.Fprintf(sb, "- %s\n", topic)
				seen[wordKey(topic)], named = true, true
			}
		}
	}
	return named
}

// blockedConclusionTopics names the specific aspects of the question left
// unanswered by a blocked conclusion (preferring its failed claims' criteria,
// then its cited claims' criteria not already covered by approved units).
func blockedConclusionTopics(r agent.Recommendation, byID map[string]agent.Claim, usedApproved map[string]bool) []string {
	ids := r.Failed
	if len(ids) == 0 {
		ids = r.Claims
	}
	var out []string
	for _, id := range ids {
		if usedApproved[id] {
			continue
		}
		if crit := factText(byID[id].Criterion); crit != "" {
			out = append(out, crit)
		}
	}
	return out
}

// maxSupportedFacts keeps the fallback list an opening, not a dump of every
// claim: the explanation below the answer covers the rest.
const maxSupportedFacts = 6

// factGroup is the supported facts about one option or criterion.
type factGroup struct {
	name  string
	facts []string
}

// writeSupportedFacts lists what did pass the fact-check when no statement
// of the answer did: the answer was a dead end on runs whose every
// conclusion overreached, whatever facts they had verified.
func writeSupportedFacts(sb *strings.Builder, a *agent.Analysis) {
	groups := supportedFacts(a)
	if len(groups) == 0 {
		return
	}
	fmt.Fprintf(sb, "\n%s:\n\n", label(a, "supported_facts"))
	for _, g := range groups {
		for _, fact := range g.facts {
			sb.WriteString("- ")
			if g.name != "" {
				fmt.Fprintf(sb, "**%s**: ", g.name)
			}
			sb.WriteString(endSentence(fact) + "\n")
		}
	}
}

// supportedFacts are the facts writeSupportedFacts lists: when nothing was
// approved, standalone supported claims; when some units passed and another
// blocked conclusion was not replaced, supported claims cited by the unreplaced
// blocked unit that are not already covered by an approved unit, so blocking
// does not silently drop verified facts from Answer.
func supportedFacts(a *agent.Analysis) []factGroup {
	if noApproval(a) != noApprovalEvidence {
		return nil
	}
	var pool []agent.Claim
	if len(approvedUnits(a)) == 0 {
		pool = standaloneClaims(a)
	} else {
		pool = blockedUnitSupportedClaims(a)
	}
	all := factGroups(pool)
	out := make([]factGroup, len(all))
	for round, n := 0, 0; n < maxSupportedFacts; round++ {
		before := n
		for i, g := range all {
			if n < maxSupportedFacts && round < len(g.facts) {
				out[i].name = g.name
				out[i].facts = append(out[i].facts, g.facts[round])
				n++
			}
		}
		if n == before {
			break
		}
	}
	return slices.DeleteFunc(out, func(g factGroup) bool { return len(g.facts) == 0 })
}

func blockedUnitSupportedClaims(a *agent.Analysis) []agent.Claim {
	blocked := notEstablishedUnits(a)
	if len(blocked) == 0 {
		return nil
	}
	wanted := map[string]bool{}
	for _, r := range blocked {
		if r.Choose != "" {
			continue
		}
		for _, id := range r.Claims {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	used := approvedClaims(a)
	var out []agent.Claim
	for _, c := range standaloneClaims(a) {
		if wanted[c.ID] && !used[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

// factGroups groups claims by option, or by criterion when none has an
// option, in the order the analysis first names each.
func factGroups(claims []agent.Claim) []factGroup {
	byOption := slices.ContainsFunc(claims, func(c agent.Claim) bool { return factText(c.Option) != "" })
	var out []factGroup
	at := map[string]int{}
	for _, c := range claims {
		name := factText(c.Criterion)
		if byOption {
			name = factText(c.Option)
		}
		i, ok := at[wordKey(name)]
		if !ok {
			i = len(out)
			at[wordKey(name)] = i
			out = append(out, factGroup{name: name})
		}
		out[i].facts = append(out[i].facts, factText(c.Text))
	}
	return out
}

// disputedClaims are the claims a conflict names.
func disputedClaims(a *agent.Analysis) map[string]bool {
	disputed := map[string]bool{}
	for _, c := range a.Conflicts {
		for _, id := range c.Claims {
			disputed[id] = true
		}
	}
	return disputed
}

// standaloneClaims are the supported claims that can be stated with no
// approved answer beside them. A claim in a conflict cannot: overruled reads
// the losing side from what the approved answer rests on, and with nothing
// approved either side may be the wrong one. Nor can one worded as a blocked
// statement is, which would print what the check held back.
func standaloneClaims(a *agent.Analysis) []agent.Claim {
	disputed := disputedClaims(a)
	// "" drops a claim with no words; the rest fills with those already taken.
	seen := map[string]bool{"": true}
	for _, u := range units(a) {
		seen[wordKey(u.r.Statement)] = true
		seen[wordKey(u.r.Choose+" "+u.r.When)] = true
	}
	var out []agent.Claim
	for _, c := range supportedClaims(a) {
		key := wordKey(c.Text)
		if disputed[c.ID] || seen[key] || seen[wordKey(c.Option+" "+c.Text)] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

// factText is s as the answer prints it, on one line: a line break in a
// claim would end its list item.
func factText(s string) string { return strings.Join(strings.Fields(readerText(s)), " ") }

// notEstablishedUnits are the blocked units the answer names: the analyzer's
// own, except those a revision replaced (see replaced). Any other revision
// that was blocked too is not named again; its original stands for it.
func notEstablishedUnits(a *agent.Analysis) []agent.Recommendation {
	var out []agent.Recommendation
	for _, u := range units(a) {
		if u.r.Blocked != "" && u.r.Revises == "" && !replaced(a, u.id) {
			out = append(out, *u.r)
		}
	}
	return out
}

// replacedBlockedUnits are the analyzer's own blocked units that an approved
// revision replaced: Answer omits them, while checkedSummarizePrompt warns the
// summarizer not to reintroduce the unsupported phrasing that was removed.
func replacedBlockedUnits(a *agent.Analysis) []agent.Recommendation {
	var out []agent.Recommendation
	for _, u := range units(a) {
		if u.r.Blocked != "" && u.r.Revises == "" && replaced(a, u.id) {
			out = append(out, *u.r)
		}
	}
	return out
}

// writeChoice writes one recommendation as a list item.
func writeChoice(sb *strings.Builder, r agent.Recommendation) {
	if st := readerText(r.Statement); st != "" {
		sb.WriteString("- ")
		sb.WriteString(endSentence(st))
	} else {
		sb.WriteString("- **")
		sb.WriteString(readerText(r.Choose))
		sb.WriteString("**")
		if when := readerText(r.When); when != "" {
			sb.WriteString(": ")
			sb.WriteString(endSentence(when))
		}
	}
	sb.WriteString("\n")
}

// endSentence is s ending as a sentence does. The analyzer, and the repair
// pass above all, left the period off some conditions, and one printed below
// others that had theirs read as cut off. An ending inside a closing quote,
// bracket or emphasis mark counts, in any script.
func endSentence(s string) string {
	inner := strings.TrimRightFunc(s, func(r rune) bool {
		return strings.ContainsRune("\"'*_`", r) || unicode.In(r, unicode.Pe, unicode.Pf)
	})
	last, _ := utf8.DecodeLastRuneInString(inner)
	if last == '…' || unicode.Is(unicode.Sentence_Terminal, last) {
		return s
	}
	return strings.TrimRight(s, ",;:，、；：") + fullStop(s)
}

// fullStop is the mark that ends a sentence in s's script: none in Thai and
// Lao, which use none. Those scripts and Chinese and Japanese put no spaces
// between words, so text in one has more of its characters than
// space-separated words, whatever Latin product names it holds.
func fullStop(s string) string {
	var cjk, unmarked int
	for _, r := range s {
		cjk += btoi(unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana))
		unmarked += btoi(unicode.In(r, unicode.Thai, unicode.Lao))
	}
	switch words := len(strings.Fields(s)); {
	case unmarked > words:
		return ""
	case cjk > words:
		return "。"
	}
	return "."
}

// claimRefs are the run's references a model wrote into a statement or
// its prose, bracketed: claim, computation and unit IDs ("(c1)", "(c9,
// c10)", "[m1]") and the prompts' finding numbers ("(finding 3)"). They mean
// nothing to a reader of the report.
var claimRefs = regexp.MustCompile(`\s*[(\[](?:(?:[cmkr]\d+(?:\.\d+)?|(?:findings?|entr(?:y|ies)|sources?)\s+\d+)(?:\s*[,;]\s*|\s+and\s+)?)+[)\]]`)

// answerInternalRef matches stray internal passage tags ("[1.1]", "[1.1, 2.3]")
// and claim/finding refs ("(c1)", "(finding 2)") on a single line.
var answerInternalRef = regexp.MustCompile(`\[\d+\.\d+(?:[ \t]*[,;][ \t]*\d+\.\d+)*\]|[(\[](?:(?:[cmkr]\d+(?:\.\d+)?|(?:findings?|entr(?:y|ies)|sources?)[ \t]+\d+)(?:[ \t]*[,;][ \t]*|[ \t]+and[ \t]+)?)+[)\]]`)

// readerText is a statement as the answer prints it, without claim IDs.
func readerText(s string) string {
	return strings.TrimSpace(claimRefs.ReplaceAllString(s, ""))
}

// cleanAnswerSummary cleans an instant answer's report with all of its link
// reference definitions in scope, then keeps Executive aligned with the
// cleaned report (re-deriving it when it came from ExtractExecutive, or
// cleaning an independent excerpt with the report's reference definitions).
func cleanAnswerSummary(summary *agent.Summary) {
	if summary == nil {
		return
	}
	rawReport, rawExec := summary.Report, summary.Executive
	pctx := parser.NewContext()
	summary.Report = cleanAnswerText(rawReport, pctx)
	if rawExec == "" {
		return
	}
	if rawExec == agent.ExtractExecutive(rawReport) {
		summary.Executive = agent.ExtractExecutive(summary.Report)
		return
	}
	summary.Executive = cleanAnswerText(rawExec, pctx)
}

// cleanAnswerText removes stray internal passage tags ("[1.1]") and claim or
// finding refs from Markdown prose using goldmark's AST so code blocks
// (fenced, indented, nested in blockquotes or lists), inline code spans,
// inline links, resolved reference links and their definitions stay intact.
// When pctx is non-nil, its link reference definitions remain in scope.
func cleanAnswerText(s string, pctx parser.Context) string {
	if s == "" {
		return ""
	}
	info := answerProseMask([]byte(s), pctx)
	return cutProse(s, info, answerInternalRef.FindAllIndex(info.masked, -1))
}

// cutProse removes locs, spans of s's prose as info masks it, with the space
// and the emphasis they leave empty.
func cutProse(s string, info proseMaskInfo, locs [][]int) string {
	if len(locs) == 0 {
		return s
	}
	var out strings.Builder
	pos := 0
	var carryOpeners []int
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start < pos {
			continue
		}
		openers := info.emphOpeners[start]
		if start == pos && len(carryOpeners) > 0 {
			openers = append(slices.Clone(carryOpeners), openers...)
		}
		carryOpeners = nil
		out.WriteString(s[pos:start])
		pos = end
		closingEmph := len(info.emphClosers[end]) > 0
		if closingEmph && trimClosingEmphasisBreak(&out) {
			escapeClosingBackslash(&out)
			continue
		}
		if trimLineSpace(&out) {
			if closingEmph {
				escapeClosingBackslash(&out)
			}
			continue
		}
		pos, carryOpeners = settleRemovedTag(&out, s, pos, openers, info.inQuote[start])
	}
	out.WriteString(s[pos:])
	return strings.Trim(out.String(), "\n")
}

// escapeClosingBackslash doubles an unescaped literal backslash that trimming
// placed immediately before a closing emphasis delimiter ("**Lift limit\ \n[1.1]**"
// -> "**Lift limit\\**"), keeping the literal backslash without escaping '*'.
func escapeClosingBackslash(out *strings.Builder) {
	if hasOddTrailingBackslashes(out.String()) {
		out.WriteByte('\\')
	}
}

// trimClosingEmphasisBreak removes every trailing line break (LF or CRLF,
// including a backslash hard break and any blockquote continuation markers or
// horizontal spaces on emptied lines) when a removed tag sat at the end of an
// emphasis/strikethrough span ("**Lift limit\n[1.1]**",
// "**Lift limit\\\n[1.1]**", "**Lift limit\n[1.1]\n[1.2]**",
// "> **Lift limit\n> [1.1]**"), so the closing delimiter stays attached to the
// preceding word without being escaped.
func trimClosingEmphasisBreak(out *strings.Builder) bool {
	cur := out.String()
	trimmedAny := false
	for {
		lineStart := strings.LastIndexByte(cur, '\n')
		if lineStart < 0 || !onlySpaceOrQuote(cur[lineStart+1:]) {
			break
		}
		prevEnd := lineStart
		if prevEnd > 0 && cur[prevEnd-1] == '\r' {
			prevEnd--
		}
		if hasOddTrailingBackslashes(cur[:prevEnd]) {
			prevEnd--
		}
		cur = strings.TrimRight(cur[:prevEnd], " \t")
		trimmedAny = true
	}
	if !trimmedAny {
		return false
	}
	out.Reset()
	out.WriteString(cur)
	return true
}

func hasOddTrailingBackslashes(s string) bool {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func onlySpaceOrQuote(s string) bool {
	for i := range len(s) {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '>' {
			return false
		}
	}
	return true
}

// settleRemovedTag fixes whitespace and empty Markdown emphasis around a
// removed tag when no preceding space was trimmed. openers holds the exact
// delimiter widths of emphasis/strikethrough spans whose opening text begins
// at the removed tag (outermost to innermost), so nested runs such as
// "***[1.1]* Lift.**" peel only the inner span's delimiter width while
// keeping the outer span intact. Any remaining unclosed openers carry forward
// if another stripped tag immediately follows.
func settleRemovedTag(out *strings.Builder, s string, pos int, openers []int, inQuote bool) (int, []int) {
	for len(openers) > 0 {
		w := openers[len(openers)-1]
		ch, run := trailingEmphasisOpener(out.String())
		if run < w {
			break
		}
		if !hasPrefixRepeat(s[pos:], ch, w) {
			return skipEmphasisSpace(s, pos, inQuote), openers
		}
		cur := out.String()
		out.Reset()
		out.WriteString(cur[:len(cur)-w])
		pos += w
		openers = openers[:len(openers)-1]
	}
	if trimLineSpace(out) {
		return pos, nil
	}
	if lineHasOnlyIndent(out.String()) {
		return skipHorizSpace(s, pos), nil
	}
	return pos, nil
}

// skipEmphasisSpace skips horizontal whitespace and a line break (LF, CRLF, or
// backslash hard break, plus blockquote continuation markers when inside a
// parsed blockquote container, including blockquotes nested inside lists)
// after a removed leading tag inside emphasis so the opening delimiter stays
// attached to the following text.
func skipEmphasisSpace(s string, pos int, inQuote bool) int {
	pos = skipHorizSpace(s, pos)
	if pos < len(s) && s[pos] == '\\' && (hasPrefixRepeat(s[pos+1:], '\n', 1) || strings.HasPrefix(s[pos+1:], "\r\n")) {
		pos++
	}
	if pos+1 < len(s) && s[pos] == '\r' && s[pos+1] == '\n' {
		pos++
	}
	if pos < len(s) && s[pos] == '\n' {
		pos = skipHorizSpace(s, pos+1)
		if inQuote {
			for pos < len(s) && s[pos] == '>' {
				pos = skipHorizSpace(s, pos+1)
			}
		}
	}
	return pos
}

// trailingEmphasisOpener returns the delimiter byte ('*', '_', '~') and run
// length if s ends with an emphasis/strikethrough delimiter run.
func trailingEmphasisOpener(s string) (byte, int) {
	if len(s) == 0 {
		return 0, 0
	}
	ch := s[len(s)-1]
	if ch != '*' && ch != '_' && ch != '~' {
		return 0, 0
	}
	i := len(s)
	for i > 0 && s[i-1] == ch {
		i--
	}
	return ch, len(s) - i
}

func hasPrefixRepeat(s string, ch byte, n int) bool {
	if len(s) < n {
		return false
	}
	for i := range n {
		if s[i] != ch {
			return false
		}
	}
	return true
}

// firstEmphTextStart returns the starting byte offset of the first non-empty
// text node inside emphasis/strikethrough node n, unless a non-text inline
// (such as a code span or link) comes first.
func firstEmphTextStart(n ast.Node) (int, bool) {
	pos, found := -1, false
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || c == n {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Emphasis, *extast.Strikethrough:
			return ast.WalkContinue, nil
		case *ast.Text:
			if t.Segment.Start < t.Segment.Stop {
				pos, found = t.Segment.Start, true
				return ast.WalkStop, nil
			}
			return ast.WalkContinue, nil
		default:
			return ast.WalkStop, nil
		}
	})
	return pos, found
}

// lastEmphTextStop returns the ending byte offset of the last non-empty text
// node inside emphasis/strikethrough node n, unless a non-text inline (such as
// a code span or link) comes last.
func lastEmphTextStop(n ast.Node) (int, bool) {
	pos, found := -1, false
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || c == n {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Emphasis, *extast.Strikethrough:
			return ast.WalkContinue, nil
		case *ast.Text:
			if t.Segment.Start < t.Segment.Stop {
				pos, found = t.Segment.Stop, true
			}
			return ast.WalkContinue, nil
		default:
			pos, found = -1, false
			return ast.WalkSkipChildren, nil
		}
	})
	return pos, found
}

// emphDelimiterWidth returns the delimiter width of emphasis or strikethrough
// node n opening immediately before text offset p in src.
func emphDelimiterWidth(n ast.Node, src []byte, p int) int {
	if e, ok := n.(*ast.Emphasis); ok {
		return e.Level
	}
	if p >= 2 && src[p-1] == '~' && src[p-2] == '~' {
		return 2
	}
	return 1
}

type proseMaskInfo struct {
	masked      []byte
	emphOpeners [][]int
	emphClosers [][]int
	inQuote     []bool
}

// answerProseMask copies only editable prose text segments into a byte mask of
// the same length as src, leaving code blocks, inline code spans, links, link
// reference definitions, images, autolinks and raw HTML masked as 'x'. It also
// records the delimiter widths of emphasis/strikethrough spans opening and
// closing at each byte offset, and whether each prose byte is inside a
// blockquote container.
func answerProseMask(src []byte, pctx parser.Context) proseMaskInfo {
	info := proseMaskInfo{
		masked:      make([]byte, len(src)),
		emphOpeners: make([][]int, len(src)),
		emphClosers: make([][]int, len(src)+1),
		inQuote:     make([]bool, len(src)),
	}
	for i, c := range src {
		if c == '\n' {
			info.masked[i] = '\n'
		} else {
			info.masked[i] = 'x'
		}
	}
	var opts []parser.ParseOption
	if pctx != nil {
		opts = append(opts, parser.WithContext(pctx))
	}
	doc := markdownParser.Parse(text.NewReader(src), opts...)
	quoteDepth := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch t := n.(type) {
		case *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock,
			*ast.Link, *ast.Image, *ast.AutoLink, *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Blockquote:
			if entering {
				quoteDepth++
			} else {
				quoteDepth--
			}
		case *ast.Emphasis, *extast.Strikethrough:
			if entering {
				if p, ok := firstEmphTextStart(n); ok {
					info.emphOpeners[p] = append(info.emphOpeners[p], emphDelimiterWidth(n, src, p))
				}
				if p, ok := lastEmphTextStop(n); ok {
					info.emphClosers[p] = append(info.emphClosers[p], 1)
				}
			}
		case *ast.Text:
			if entering {
				copy(info.masked[t.Segment.Start:t.Segment.Stop], src[t.Segment.Start:t.Segment.Stop])
				if quoteDepth > 0 {
					for i := t.Segment.Start; i < t.Segment.Stop; i++ {
						info.inQuote[i] = true
					}
				}
			}
		}
		return ast.WalkContinue, nil
	})
	return info
}

// trimLineSpace strips trailing horizontal space on the current line of out
// when non-space text precedes it on that line, returning whether it trimmed.
func trimLineSpace(out *strings.Builder) bool {
	cur := out.String()
	lineStart := strings.LastIndexByte(cur, '\n') + 1
	prefix := cur[lineStart:]
	trimmed := strings.TrimRight(prefix, " \t")
	if len(trimmed) == len(prefix) || len(trimmed) == 0 {
		return false
	}
	out.Reset()
	out.WriteString(cur[:lineStart])
	out.WriteString(trimmed)
	return true
}

func lineHasOnlyIndent(s string) bool {
	lineStart := strings.LastIndexByte(s, '\n') + 1
	return strings.TrimRight(s[lineStart:], " \t") == ""
}

func skipHorizSpace(s string, pos int) int {
	for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
		pos++
	}
	return pos
}

// Why nothing was approved. A single "no recommendation passed" read as the
// candidates being disproved, when the check may not have run, or had no
// retrieved page to check them against. These are label keys.
const (
	noApprovalUnchecked = "no_approval_unchecked"
	noApprovalNoSources = "no_approval_no_sources"
	noApprovalEvidence  = "no_approval_evidence"
)

// noApproval is the label key for why nothing was approved.
func noApproval(a *agent.Analysis) string {
	for _, c := range a.Claims {
		switch {
		case strings.HasPrefix(c.Note, "fact_check_unavailable"):
			return noApprovalUnchecked
		case strings.HasPrefix(c.Note, "no page was retrieved"):
			return noApprovalNoSources
		}
	}
	return noApprovalEvidence
}

// englishLabels are the words the program writes into a report when the
// analysis gave none in the question's language. A Spanish report read
// "Not established in this run" between Spanish sentences.
var englishLabels = map[string]string{
	"answer":            "Answer",
	"not_established":   "Not confirmed by the sources",
	"limits_notice":     "Some parts of the question remain unresolved; see the limits below.",
	"supported_facts":   "What the sources do support",
	"no_conclusion":     "No conclusion could be drawn from the sources.",
	"does_not_follow":   "does not follow from its claims",
	statusPartial:       "partial",
	statusContradicted:  "contradicted",
	statusDisputed:      "disputed",
	statusInsufficient:  "insufficient",
	statusUnsourced:     "unsourced",
	noApprovalUnchecked: "These conclusions could not be checked against the sources.",
	noApprovalNoSources: "No sources could be found to answer this.",
	noApprovalEvidence:  "The sources found do not support a firm answer.",
	"computed":          "Key figures",
	"not_shown":         "Not shown, for want of a confirmed figure",
	"figure":            "Figure",
	"value":             "Value",
	"formula":           "Formula",
	"comparison":        "Comparison",
	"option":            "Option",
	"row_general":       "General",
	"cell_missing":      "Not found in sources",
	"cell_disputed":     "Disputed",
	"cell_unconfirmed":  "Not confirmed",
	"table_empty":       "No checked claims to fill this table.",
	"checked_claims":    "What the sources support",
	"disagreements":     "Where the sources disagree",
	"open_questions":    "What remains open",
	"inputs":            "Inputs",
}

// label is the analysis's wording for key when it gave a plain one, the
// English otherwise. A value is written into the report as it is, so one
// with Markdown or a line break in it, or too long for a label, is not used.
// a is nil for a run that ended before its analysis.
func label(a *agent.Analysis, key string) string {
	if a == nil {
		return englishLabels[key]
	}
	v := strings.TrimSpace(a.Labels[key])
	if v == "" || len(v) > 200 || strings.ContainsAny(v, "\n#*_[]`<>|") {
		return englishLabels[key]
	}
	return v
}

// promptLabel is label for a prompt: one the analyzer worded is fenced, as
// everything it wrote after reading the pages is.
func promptLabel(a *agent.Analysis, key string) string {
	if l := label(a, key); l != englishLabels[key] {
		return agent.Untrusted(l)
	}
	return englishLabels[key]
}

// followPrefix starts a recommendation's blocked reason when the check found
// it does not follow from its claims.
const followPrefix = "it does not follow from its claims: "

// decidedAnswer is the report's answer for an analysis that made claims or
// stated recommendations or conclusions, or that came back malformed (empty or
// raw JSON with nothing to govern): the approved recommendations and
// conclusions, or why none stand. It is empty only for a non-malformed prose
// analysis with no claims and nothing to govern (a model that skipped the
// structure), whose prose the summarizer is given instead: an empty list of
// conclusions never brings the unchecked answer back.
func decidedAnswer(a *agent.Analysis) string {
	if len(a.Claims) == 0 && len(units(a)) == 0 && !malformed(a) {
		return ""
	}
	return renderAnswer(a)
}

// withAnswer puts the decided answer at the top of the report. A title line
// and an answer section the summarizer wrote anyway are removed: the first
// would sit below the answer, the second repeat it unchecked. When nothing
// was approved the summarizer's answer is removed all the same: it is the
// one place a blocked recommendation would otherwise be stated.
func withAnswer(sum *agent.Summary, a *agent.Analysis) *agent.Summary {
	answer := decidedAnswer(a)
	if answer == "" {
		return sum
	}
	heading := "## " + label(a, "answer")
	rest := dropLeadingProse(dropAnswerSection(sum.Report, label(a, "answer")))
	if malformed(a) {
		rest = fromSectionHeading(rest)
	}
	if rest != "" {
		sum.Report = answer + "\n" + rest
	} else {
		sum.Report = answer
	}
	sum.Executive = strings.TrimSpace(strings.TrimPrefix(answer, heading))
	return sum
}

// fromSectionHeading keeps s starting at its first heading at level <= 2,
// which closes the program-written "## Answer" section, or returns "" when none
// exists.
func fromSectionHeading(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if lvl := headingLevel(ln); lvl > 0 && lvl <= 2 {
			return strings.Join(lines[i:], "\n")
		}
	}
	return ""
}

// dropAnswerSection removes a leading "# title" line and an "Answer"
// section, sub-headings included, from a report. It knows the heading the
// summarizer is told to use, in its Markdown variants ("## Answer ##",
// indented); an answer under a heading of the summarizer's own choosing, or
// a conclusion stated in another section, is beyond it.
// ponytail: heading match only; holding every section's prose to the
// blocked recommendations would need the summarizer to return structure.
func dropAnswerSection(report, heading string) string {
	lines := strings.Split(strings.TrimSpace(report), "\n")
	if len(lines) > 0 && headingLevel(lines[0]) == 1 {
		lines = lines[1:]
	}
	var out []string
	skipLevel := 0
	for _, ln := range lines {
		if lvl := headingLevel(ln); lvl > 0 {
			switch {
			case isAnswerHeading(strings.Trim(strings.TrimSpace(ln), "# \t"), heading):
				skipLevel = lvl
			case skipLevel > 0 && lvl <= skipLevel:
				skipLevel = 0
			}
		}
		if skipLevel == 0 {
			out = append(out, ln)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// dropLeadingProse removes the text before a report's first heading. The
// summarizer is told the program writes the answer and to open with a
// heading; the paragraph it wrote above that heading anyway restated the
// answer, unchecked and in its own words. A report with no heading at all is
// kept whole.
func dropLeadingProse(report string) string {
	lines := strings.Split(report, "\n")
	for i, ln := range lines {
		if headingLevel(ln) > 0 {
			return strings.Join(lines[i:], "\n")
		}
	}
	return report
}

// isAnswerHeading reports whether a heading's text is the answer section's,
// in English or in the analysis's wording.
func isAnswerHeading(text, heading string) bool {
	return strings.EqualFold(text, "Answer") || strings.EqualFold(text, heading)
}

// headingLevel is an ATX heading's level, 0 for any other line.
func headingLevel(ln string) int {
	t := strings.TrimSpace(ln)
	n := len(t) - len(strings.TrimLeft(t, "#"))
	if n == 0 || n > 6 || (len(t) > n && t[n] != ' ' && t[n] != '\t') {
		return 0
	}
	return n
}

// The repair pass. A recommendation blocked for an over-broad condition lost
// an option the evidence supported: a heating question's dual-fuel option
// was blocked because it said "or" where its claim said "and", a
// programming question's Python option because it added a condition no
// claim stated. The analyzer revises each blocked recommendation from the
// claims that passed, and every revision is checked like the originals; a
// revision may cite no other claim, so no new fact enters without a
// verdict. The originals stay, blocked, for audit.

// maxRevisions bounds the candidates the repair pass may add, so it cannot
// turn one blocked recommendation into a list of guesses.
const maxRevisions = 4

// blockedUnits are the analyzer's own units the check did not approve.
func blockedUnits(a *agent.Analysis) []unit {
	var out []unit
	for _, u := range units(a) {
		if u.r.Blocked != "" && u.r.Revises == "" {
			out = append(out, u)
		}
	}
	return out
}

// repairPrompt asks the analyzer to revise the blocked recommendations and
// conclusions from the supported claims only. The analyzer's own
// instructions still apply: the language of what it writes, naming every
// claim a statement needs.
func repairPrompt(question string, a *agent.Analysis) string {
	var sb strings.Builder
	sb.WriteString("Question: ")
	sb.WriteString(question)
	sb.WriteString("\n\n")
	sb.WriteString("These were not established: a claim they rest on did not pass the fact-check, or the check" +
		" found they do not follow from their claims.\n")
	for _, u := range blockedUnits(a) {
		fmt.Fprintf(&sb, "  - %s: %s [%s] — %s\n", u.id, agent.Untrusted(statement(*u.r)), strings.Join(u.r.Claims, ", "), agent.Untrusted(u.r.Blocked))
	}
	if ok := approved(a); len(ok) > 0 {
		sb.WriteString("\nAlready approved, and printed beside your revisions. Do not restate or duplicate one:" +
			" leave out an item above when what the claims support of it is already said here.\n")
		for _, u := range ok {
			fmt.Fprintf(&sb, "  - %s: %s [%s]\n", u.id, agent.Untrusted(statement(*u.r)), strings.Join(u.r.Claims, ", "))
		}
	}
	sb.WriteString("\nSupported claims, the only ones you may cite:\n")
	writeClaims(&sb, supportedClaims(a))
	sb.WriteString("\nRevise each so these claims justify it exactly as written: narrow a condition or a" +
		" statement, split it, or drop what the claims do not support. State only numbers its cited claims state," +
		" and leave out numbers or ranges from the question unless its cited claims cover them." +
		" Copy each number exactly as its cited claim writes it and never round it: 41.7 stays 41.7, not 42 or \"about 42\"." +
		" When the question asks about a figure and a claim above states it, a revision of a statement about that" +
		" figure keeps it and cites the claim that states it: do not drop it for being absent from the claims the" +
		" original cited. A comparison (\"further\", \"lower than\") cites the claims for both sides." +
		" For every figure, specification or scope a revision keeps, cite the claim above that states it, even if the" +
		" original did not; drop the detail when none does. Keep every supported fact and its correct primary source" +
		" attribution (never downgrade an authoritative source attribution to a secondary commentary when a supported" +
		" claim establishes it). Preserve every explicit prerequisite or scope condition stated by its cited claims" +
		" (such as a required compile-time or runtime condition) so the revision follows cleanly without overreaching." +
		" Cite only the claims above, every one a" +
		" revision needs; give in \"revises\" the ID it replaces, a recommendation's (r...) as a recommendation," +
		" a conclusion's (k...) as a conclusion. Leave out one nothing above can replace." +
		" Each revision is one sentence of at most 35 words, preserving necessary conditions." +
		" Keep the central answer; leave supporting examples and procedural detail in the claims for the explanation." +
		" Never expand a rejected summary into a catalogue of all supported facts. Return only JSON:\n" +
		`{"recommendations":[{"revises":"r1","choose":"...","when":"...","claims":["c1"]}],` +
		`"conclusions":[{"revises":"k1","statement":"...","claims":["c2"]}]}` + "\n")
	return sb.String()
}

// supportedClaims are the claims that passed the fact-check.
func supportedClaims(a *agent.Analysis) []agent.Claim {
	var out []agent.Claim
	for _, c := range a.Claims {
		if c.Status == statusSupported {
			out = append(out, c)
		}
	}
	return out
}

// acceptRevisions appends the revisions that cite only supported claims and
// revise a blocked unit of their own kind, up to maxRevisions, and returns
// their IDs. A revision citing any other claim is dropped: it would rest on
// a fact that has no verdict, or one that failed. One that only repeats an
// approved unit is kept for audit, blocked, and takes no place from a later
// revision that says something else.
func acceptRevisions(a *agent.Analysis, rev *agent.Analysis) []string {
	blocked := map[string]bool{}
	for _, u := range blockedUnits(a) {
		blocked[u.id] = true
	}
	supported := map[string]bool{}
	for _, c := range supportedClaims(a) {
		supported[c.ID] = true
	}
	ok := func(r agent.Recommendation, prefix string) bool {
		return blocked[r.Revises] && strings.HasPrefix(r.Revises, prefix) && len(r.Claims) > 0 &&
			!slices.ContainsFunc(r.Claims, func(id string) bool { return !supported[id] })
	}
	// Taken before any revision is added: those are not judged yet.
	standing := approved(a)
	repeated := map[string]bool{}
	var added []string
	n := 0
	accept := func(r agent.Recommendation, prefix string, list *[]agent.Recommendation) {
		if n >= maxRevisions || !ok(r, prefix) {
			return
		}
		r.Blocked, r.Failed = "", nil
		if of := duplicateOf(unit{prefix, &r}, standing); of != "" {
			if repeated[r.Revises] {
				return
			}
			repeated[r.Revises] = true
			r.Blocked = duplicatePrefix + of
		} else {
			delete(blocked, r.Revises)
			n++
		}
		*list = append(*list, r)
		added = append(added, prefix+strconv.Itoa(len(*list)))
	}
	for _, r := range rev.Recommendations {
		r.Statement = ""
		accept(r, "r", &a.Recommendations)
	}
	for _, r := range rev.Conclusions {
		r.Choose, r.When = "", ""
		accept(r, "k", &a.Conclusions)
	}
	return added
}

// duplicatePrefix opens the reason a revision is blocked for repeating an
// approved unit, whose ID follows. The Pi extension reads it (notEstablished
// in integrations/pi/src/result.ts).
const duplicatePrefix = "duplicate of approved "

// duplicateOf is the ID of the first unit of others that u, of the same
// kind, only repeats, or "". The repair pass narrowed a blocked conclusion to
// the claims an approved one rests on, and the answer printed both.
func duplicateOf(u unit, others []unit) string {
	for _, o := range others {
		if o.id != u.id && o.id[0] == u.id[0] && repeats(*u.r, *o.r) {
			return o.id
		}
	}
	return ""
}

// repeats reports whether r reads the same as other, or rests on no other
// claim and has no word or figure other lacks. Similarity short of that is
// not enough: "the Alpha plan includes backups" and "the Beta plan includes
// backups" can rest on one claim and differ in a word.
func repeats(r, other agent.Recommendation) bool {
	if wordKey(r.Choose) != wordKey(other.Choose) {
		return false
	}
	text, otherText := r.Statement+" "+r.When, other.Statement+" "+other.When
	if wordKey(text) == wordKey(otherText) {
		return true
	}
	return within(r.Claims, other.Claims) && within(words(text), words(otherText))
}

// within reports whether every one of list is in all.
func within(list, all []string) bool {
	return !slices.ContainsFunc(list, func(s string) bool { return !slices.Contains(all, s) })
}

// words are the words of a statement as the answer prints it, without case
// or the punctuation around them. Signs stay: "C++" is not "C", nor "-5%"
// "5".
func words(s string) []string {
	var out []string
	for _, w := range strings.Fields(strings.ToLower(readerText(s))) {
		w = strings.TrimLeft(w, "\"'*_`([{“‘«¿¡")
		if w = strings.TrimRight(w, "\"'*_`)]}”’».,;:!?…。，；：！？、"); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// wordKey is a statement's words as one comparable string.
func wordKey(s string) string { return strings.Join(words(s), " ") }

// judgeRevisions blocks each revision the check did not find following from
// its claims, and those that only repeat another approved unit, and records
// the check's judgements for audit.
func judgeRevisions(a *agent.Analysis, added []string, fc, recheck *agent.FactCheckResult) {
	by := map[string][]agent.Inference{}
	if recheck != nil {
		for _, inf := range recheck.Inferences {
			by[inf.ID] = append(by[inf.ID], inf)
		}
	}
	claims := map[string]agent.Claim{}
	for _, c := range a.Claims {
		claims[c.ID] = c
	}
	for _, id := range added {
		if u, ok := unitByID(a, id); ok {
			reasons := unstatedNonQuestionFigures(u.r, a, claims, a.Question)
			if len(reasons) == 0 {
				reasons = inferenceFailure(by[id])
			}
			u.r.Blocked = strings.Join(reasons, "; ")
		}
		if fc != nil {
			fc.Inferences = append(fc.Inferences, by[id]...)
		}
	}
	blockRepeated(a, added)
}

// blockRepeated blocks each approved revision that only repeats another
// approved unit. Only a judged revision can stand for another, so this
// waits for the check. The last goes first: of two that read the same, the
// earlier stays.
func blockRepeated(a *agent.Analysis, added []string) {
	for _, id := range slices.Backward(added) {
		u, ok := unitByID(a, id)
		if !ok || u.r.Blocked != "" {
			continue
		}
		of := duplicateOf(u, approved(a))
		if of == "" {
			continue
		}
		u.r.Blocked = duplicatePrefix + of
		// One blocked for repeating this unit repeats the same one.
		for _, v := range units(a) {
			if v.r.Blocked == duplicatePrefix+id {
				v.r.Blocked = duplicatePrefix + of
			}
		}
	}
}

// replaced reports whether the answer already says what a blocked unit came
// to: in its approved revision, or in the approved unit its revision only
// repeated. The answer then does not name the original as not established.
func replaced(a *agent.Analysis, id string) bool {
	return slices.ContainsFunc(units(a), func(u unit) bool {
		return u.r.Revises == id && (u.r.Blocked == "" || strings.HasPrefix(u.r.Blocked, duplicatePrefix))
	})
}

func unitPremiseTexts(r *agent.Recommendation, a *agent.Analysis, claims map[string]agent.Claim) []string {
	var premises []string
	for _, id := range r.Claims {
		c := claims[id]
		premises = append(premises, c.Text, c.Option, c.Criterion, c.Scope)
	}
	return append(premises, computedPremises(r, a, claims)...)
}

// unstatedNonQuestionFigures blocks numbers absent from both the cited claims
// and the question itself, catching invented and mental-arithmetic figures
// deterministically while letting question-echoed ranges be audited explicitly
// by the inference check.
func unstatedNonQuestionFigures(r *agent.Recommendation, a *agent.Analysis, claims map[string]agent.Claim, question string) []string {
	premises := unitPremiseTexts(r, a, claims)
	if question != "" {
		premises = append(premises, question)
	}
	extra := compute.Unstated(r.Statement+" "+r.Choose+" "+r.When, premises...)
	if len(extra) == 0 {
		return nil
	}
	return []string{"it states " + strings.Join(extra, ", ") + ", which none of its claims states"}
}

// unstatedQuestionFigures returns numbers stated by the unit that are absent
// from its cited claims but present in the question, so the inference check
// can explicitly audit whether the premises cover that range or condition.
func unstatedQuestionFigures(r *agent.Recommendation, a *agent.Analysis, claims map[string]agent.Claim, question string) []string {
	if question == "" {
		return nil
	}
	premises := unitPremiseTexts(r, a, claims)
	stmt := r.Statement + " " + r.Choose + " " + r.When
	allExtra := compute.Unstated(stmt, premises...)
	if len(allExtra) == 0 {
		return nil
	}
	nonQ := compute.Unstated(stmt, append(premises, question)...)
	var qOnly []string
	for _, tok := range allExtra {
		if !slices.Contains(nonQ, tok) {
			qOnly = append(qOnly, tok)
		}
	}
	return qOnly
}

// computationOf is the analysis's computation with the ID, nil when none.
func computationOf(a *agent.Analysis, id string) *agent.Computation {
	for i := range a.Computations {
		if a.Computations[i].ID == id {
			return &a.Computations[i]
		}
	}
	return nil
}

// computedPremises are what a unit's computation premises state: each
// result, its label, and the words of the claims it was computed from.
func computedPremises(r *agent.Recommendation, a *agent.Analysis, claims map[string]agent.Claim) []string {
	var out []string
	for _, id := range r.Claims {
		m := computationOf(a, id)
		if m == nil {
			continue
		}
		out = append(out, m.Label, m.Result)
		if n, ok := compute.ParseValue(m.Result); ok {
			out = append(out, n.String())
		}
		for _, in := range m.Inputs {
			c := claims[in]
			out = append(out, c.Text, c.Scope)
		}
	}
	return out
}
