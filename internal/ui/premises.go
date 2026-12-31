package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// The check of a conclusion saw each premise's words alone. A claim that kept
// "the vendor's estimates" from a page that says which estimate it means left
// the conclusion naming it without a premise, and the check blocked an answer
// its own source states. The passages say what a premise's words refer to;
// they add nothing for a conclusion to rest on (see fact_checker_instructions).
//
// maxPassageBytes holds an abstract whole. maxUnitPassageBytes bounds what one
// conclusion's premises bring, since every passage beside a premise is also
// text the check could wrongly take for one.
const (
	maxPassageBytes     = 1500
	maxUnitPassageBytes = 5000
)

// premiseSources is what the inference check is told of where premises come
// from.
type premiseSources struct {
	// passages are, by claim ID, the page text the claim was taken from.
	passages map[string][]string
	// checked are the claims that already passed, which can settle a name as
	// a passage does. None have when the first check is written.
	checked []agent.Claim
	// claims and findings are the run's, to look a name up on the page of a
	// claim that states it when no passage does: the analyzer leaves refs out
	// of about one claim in three.
	claims   []agent.Claim
	findings []agent.Finding
}

// citedPassages are the page blocks each claim's refs name. The first check
// judges claims and conclusions at once, so it has no located quotes yet; the
// analyzer's refs are resolved by the program, and what they name is page
// text whatever the analyzer made of it. A ref to a page the claim does not
// cite, or one nothing fetched, is passed over.
func citedPassages(claims []agent.Claim, findings []agent.Finding) premiseSources {
	out := map[string][]string{}
	for _, c := range claims {
		for _, ref := range c.Refs {
			f, block, ok := refBlock(ref, findings)
			if !ok || !citesPage(c, f.URL) {
				continue
			}
			p := oneLine(tools.BlockPassage(f.Content, block, c.Text, maxPassageBytes))
			if p != "" && !slices.Contains(out[c.ID], p) {
				out[c.ID] = append(out[c.ID], p)
			}
		}
	}
	return premiseSources{passages: out, claims: claims, findings: findings}
}

// refBlock resolves a "3.25" ref to its fetched page and block number.
func refBlock(ref string, findings []agent.Finding) (agent.Finding, int, bool) {
	page, block, ok := strings.Cut(strings.Trim(strings.TrimSpace(ref), "[]"), ".")
	n, err := strconv.Atoi(page)
	b, err2 := strconv.Atoi(block)
	if !ok || err != nil || err2 != nil || n < 1 || n > len(findings) || !fetched(findings[n-1]) {
		return agent.Finding{}, 0, false
	}
	return findings[n-1], b, true
}

func citesPage(c agent.Claim, url string) bool {
	page := tools.CanonicalURL(url)
	return slices.ContainsFunc(c.Sources, func(s string) bool { return tools.CanonicalURL(s) == page })
}

// locatedQuotes are the quotes the supported claims passed on, for the check
// of the revisions: a claim is supported only when every one was found in the
// page it names (see judge). A computed claim passes on arithmetic instead,
// and any quote given for it was not looked for.
func locatedQuotes(a *agent.Analysis, fc *agent.FactCheckResult) premiseSources {
	src := premiseSources{passages: map[string][]string{}, checked: supportedClaims(a)}
	if fc == nil {
		return src
	}
	verdicts, _ := verdictsByClaim(a, fc)
	for _, c := range src.checked {
		if c.Computed != "" {
			continue
		}
		for _, v := range verdicts[c.ID] {
			for _, e := range v.Evidence {
				q := oneLine(e.Quote)
				if q != "" && len(q) <= maxPassageBytes && !slices.Contains(src.passages[c.ID], q) {
					src.passages[c.ID] = append(src.passages[c.ID], q)
				}
			}
		}
	}
	return src
}

// passage is one source text and the premises taken from it.
type passage struct {
	text   string
	claims []string
}

// of are the passages of the claims, each once however many share it: every
// claim's first before any claim's second, so that one with many cannot leave
// another's out of the unit's share.
func (s premiseSources) of(claims []string) []passage {
	var out []passage
	size := 0
	for k := 0; ; k++ {
		more := false
		for _, id := range claims {
			if k >= len(s.passages[id]) {
				continue
			}
			more = true
			text := s.passages[id][k]
			if i := slices.IndexFunc(out, func(p passage) bool { return p.text == text }); i >= 0 {
				if !slices.Contains(out[i].claims, id) {
					out[i].claims = append(out[i].claims, id)
				}
				continue
			}
			if size+len(text) > maxUnitPassageBytes {
				continue
			}
			size += len(text)
			out = append(out, passage{text, []string{id}})
		}
		if !more {
			return out
		}
	}
}

// writeUnitSources adds to a unit's packet the passages of its premises and
// where the run states a full name none of them does.
func writeUnitSources(sb *strings.Builder, r *agent.Recommendation, byID map[string]agent.Claim, src premiseSources) {
	var stated []string
	for _, id := range r.Claims {
		stated = append(stated, byID[id].Text, byID[id].Scope)
	}
	for _, p := range src.of(r.Claims) {
		fmt.Fprintf(sb, "      source passage of %s (clarifies what the premise refers to, adds no finding): \"%s\"\n",
			strings.Join(p.claims, ", "), agent.Untrusted(p.text))
		stated = append(stated, p.text)
	}
	for _, n := range src.nameNotes(statement(*r), stated) {
		fmt.Fprintf(sb, "      [name note: %s]\n", n)
	}
}

// nameNotes says, for each full name in text that nothing in stated gives,
// where the run states it. A conclusion was blocked for a first name the
// run's own source gives, in a claim it did not cite. Only the full name
// settles who is meant: a premise that has the first name's word elsewhere, as
// a month or another person, does not. Words such as "on" and "or" get no
// exception, as On and Or are first names too: a sentence opening "In Kenya"
// may get a note it does not need, which costs less than a missing one.
// Only a word before a name already stated counts: one after it ("Alpha Pro"
// for "Alpha") names something else.
func (s premiseSources) nameNotes(text string, stated []string) []string {
	known := map[string]bool{}
	for _, t := range stated {
		for _, w := range nameWords(t) {
			known[w.key] = true
		}
	}
	var out []string
	for _, n := range fullNames(nameWords(text)) {
		if !known[n.last.key] || slices.ContainsFunc(stated, func(t string) bool { return nameIn(t, n) != "" }) {
			continue
		}
		if where := s.stating(n); where != "" {
			out = append(out, fmt.Sprintf("the name %s is stated in the run, by %s",
				agent.Untrusted(n.first.text+" "+n.last.text), where))
		}
	}
	return out
}

// stating quotes where the run gives the full name, or "".
func (s premiseSources) stating(n fullName) string {
	ids := make([]string, 0, len(s.passages))
	for id := range s.passages {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		for _, p := range s.passages[id] {
			if around := nameIn(p, n); around != "" {
				return "a source passage of " + id + ": \"" + agent.Untrusted(around) + "\""
			}
		}
	}
	for _, c := range s.checked {
		if c.Computed != "" {
			continue // passed on its arithmetic: nothing checked who it names
		}
		if around := nameIn(c.Text, n); around != "" {
			return "supported claim " + c.ID + ": \"" + agent.Untrusted(around) + "\""
		}
	}
	return s.pageStating(n)
}

// pageStating quotes the full name from a fetched page cited by a claim that
// states it, or "". The claim only says where to look: it is not checked yet,
// and a name the analyzer made up is on no page.
func (s premiseSources) pageStating(n fullName) string {
	for _, c := range s.claims {
		if nameIn(c.Text, n) == "" {
			continue
		}
		for _, f := range s.findings {
			if !fetched(f) || !citesPage(c, f.URL) {
				continue
			}
			if around := nameIn(f.Content, n); around != "" {
				return "the page claim " + c.ID + " cites: \"" + agent.Untrusted(around) + "\""
			}
		}
	}
	return ""
}

// nameContext is how many words around a name a note quotes: enough to tell
// whether it is the same person.
const nameContext = 10

func nameIn(text string, n fullName) string {
	ws := nameWords(text)
	for _, m := range fullNames(ws) {
		if m.first.key == n.first.key && m.last.key == n.last.key {
			fields := strings.Fields(text)
			return strings.Join(fields[max(0, m.at-nameContext):min(len(fields), m.at+nameContext)], " ")
		}
	}
	return ""
}

// nameWord is a word as written and as compared.
type nameWord struct {
	text, key string
	// capital marks a capitalised word of letters alone, ends one that
	// punctuation closes: a name does not run past it.
	capital, ends bool
}

// nameWords are the words of s, one for each of its fields.
func nameWords(s string) []nameWord {
	fields := strings.Fields(s)
	out := make([]nameWord, len(fields))
	for i, f := range fields {
		bare := strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		ends := !strings.HasSuffix(f, bare)
		for _, s := range []string{"'s", "’s"} {
			if cut, ok := strings.CutSuffix(bare, s); ok {
				bare, ends = cut, true
			}
		}
		first, _ := utf8.DecodeRuneInString(bare)
		letters := !strings.ContainsFunc(bare, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' && r != '\'' && r != '’' })
		out[i] = nameWord{text: bare, key: tools.Fold(bare), capital: unicode.IsUpper(first) && letters, ends: ends}
	}
	return out
}

func (w nameWord) initial() bool { return w.capital && utf8.RuneCountInString(w.text) == 1 }

// fullName is a first name and the surname after it, with at most an initial
// between them, starting at word at.
type fullName struct {
	first, last nameWord
	at          int
}

func fullNames(ws []nameWord) []fullName {
	var out []fullName
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		if !w.capital || w.initial() || w.ends {
			continue
		}
		j := i + 1
		if j < len(ws) && ws[j].initial() {
			j++
		}
		if j < len(ws) && ws[j].capital && !ws[j].initial() {
			out = append(out, fullName{w, ws[j], i})
		}
	}
	return out
}

// maxRecoveredPremises bounds how many already-supported claims may be
// attached to one inference-blocked unit for re-checking.
const maxRecoveredPremises = 2

// missingPremiseCandidates finds already-supported claims in the same run that
// may supply a premise omitted by an inference-blocked unit. Claims that are
// not marked supported (or are part of an unresolved conflict) are never added.
// Matching requires stopword-filtered content words of the unit's statement
// that its currently cited claims do not cover, so unrelated claims sharing
// ordinary function words never trigger spurious re-checks.
func missingPremiseCandidates(u unit, a *agent.Analysis) []string {
	cited := map[string]bool{}
	citedWords := map[string]bool{}
	byID := map[string]agent.Claim{}
	for _, c := range a.Claims {
		byID[c.ID] = c
	}
	for _, id := range u.r.Claims {
		cited[id] = true
		for _, w := range contentTerms(byID[id].Text + " " + byID[id].Scope) {
			citedWords[w] = true
		}
	}
	uncovered := map[string]bool{}
	for _, w := range contentTerms(statement(*u.r)) {
		if !citedWords[w] {
			uncovered[w] = true
		}
	}
	if len(uncovered) == 0 {
		return nil
	}
	reason := strings.TrimPrefix(u.r.Blocked, followPrefix)
	reasonWords := map[string]bool{}
	for _, w := range contentTerms(reason) {
		reasonWords[w] = true
	}
	disputed := disputedClaims(a)
	type cand struct {
		id    string
		score int
	}
	var cands []cand
	for _, c := range a.Claims {
		if c.Status != statusSupported || cited[c.ID] || disputed[c.ID] {
			continue
		}
		if score := candidatePremiseScore(c, uncovered, reasonWords, reason); score > 0 {
			cands = append(cands, cand{c.ID, score})
		}
	}
	slices.SortStableFunc(cands, func(x, y cand) int { return y.score - x.score })
	var out []string
	for _, c := range cands {
		if len(out) >= maxRecoveredPremises {
			break
		}
		out = append(out, c.id)
	}
	return out
}

func contentTerms(s string) []string {
	terms := tools.QuestionTerms(s)
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		out = append(out, tools.Fold(t))
	}
	return out
}

func candidatePremiseScore(c agent.Claim, uncovered, reasonWords map[string]bool, reason string) int {
	uncoveredHits, reasonHits := 0, 0
	seen := map[string]bool{}
	for _, w := range contentTerms(c.Text + " " + c.Option + " " + c.Criterion + " " + c.Scope) {
		if seen[w] {
			continue
		}
		seen[w] = true
		if uncovered[w] {
			uncoveredHits++
		}
		if reasonWords[w] {
			reasonHits++
		}
	}
	mentioned := strings.Contains(reason, c.ID)
	if uncoveredHits == 0 || (uncoveredHits < 2 && !mentioned) {
		return 0
	}
	score := uncoveredHits*3 + reasonHits
	if mentioned {
		score += 6
	}
	return score
}
