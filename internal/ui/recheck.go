package ui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// recheckFailed opens the reason of a claim whose contradiction is withheld:
// the second opinion the reader asked for never came.
const recheckFailed = "recheck_failed"

// recheckPart names the recheck's call in the run's lines.
const recheckPart = "contradiction recheck"

// contested is a claim the check found contradicted or disputed, with that
// verdict. settle puts the one that replaces it in its place.
type contested struct {
	claim  agent.Claim
	first  agent.Verdict
	settle func(agent.Verdict)
}

// recheckContradictions has the claims the check found contradicted or
// disputed judged once more, by the model of models.recheck, in one call.
// Without that setting it does nothing. Its verdict replaces the first. A
// claim it gives none for is withheld, neither contradicted nor supported:
// the reader set a second judge because the first is not trusted alone.
//
// It runs on the verdicts before they are applied, so the ones it gives are
// governed as any other. An empty reply is not asked again as the check's own
// is (factCheck): the claims it leaves out have their outcome already.
func (d *Driver) recheckContradictions(ctx context.Context, a *agent.Analysis, fc *agent.FactCheckResult,
	findings []agent.Finding, pages map[string]*pageText) {
	if r, ok := d.Agent.(interface{ Rechecks() bool }); !ok || !r.Rechecks() || fc == nil {
		return
	}
	claims := contestedClaims(a, fc)
	if len(claims) == 0 {
		return
	}
	ctx, done, ok := d.optional(ctx, "Fact-Check", recheckPart)
	if !ok {
		withholdAll(claims, "the recheck was skipped: "+errReserved.Error())
		return
	}
	defer done()
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
		"re-checking %d contradicted or disputed %s", len(claims), plural(len(claims), "claim", "claims"))})
	ctx = agent.WithPart(agent.AsRecheck(ctx), recheckPart)
	second, err := d.Agent.FactCheck(ctx, recheckPrompt(a, claims, findings))
	why := "the recheck gave no verdict for it"
	if err != nil {
		why = err.Error()
		d.emit(Event{Type: Error, Phase: "Fact-Check", Detail: "recheck failed, its contradictions withheld: " + why})
	}
	upheld, withheld := 0, 0
	for _, c := range claims {
		v, ok := secondVerdict(second, c.claim.ID)
		switch {
		case !ok:
			v = withheldVerdict(c.first, why)
			withheld++
		case v.Status == statusSupported && !quotesLocated(v.Evidence, findings, pages):
			// Not left to govern: its quote_not_located would have the
			// quote rescue ask the first model to restore the claim.
			v.Status, v.Reason = statusInsufficient, "the recheck found it supported, but a passage it quoted is not in the page it cites; "+v.Reason
		case contradicts(v):
			upheld++
		}
		c.settle(v)
	}
	if second != nil && withheld == len(claims) && !judgedNothing(second) {
		agent.Waste(ctx, second.Billed) // judged only what it was not asked
	}
	d.emit(Event{Type: Info, Phase: "Fact-Check", Detail: fmt.Sprintf(
		"recheck: %d upheld, %d changed, %d withheld", upheld, len(claims)-upheld-withheld, withheld)})
}

// withholdAll withholds every claim, for the same reason.
func withholdAll(claims []contested, why string) {
	for _, c := range claims {
		c.settle(withheldVerdict(c.first, why))
	}
}

// contestedClaims are the claims a recheck judges. Those the program decides
// by arithmetic, and those with no source or no single verdict, are not the
// checker's to settle.
func contestedClaims(a *agent.Analysis, fc *agent.FactCheckResult) []contested {
	if len(a.Claims) == 0 {
		if len(fc.Verdicts) == 0 {
			return contestedLists(fc)
		}
		return contestedProse(fc)
	}
	verdicts, _ := verdictsByClaim(a, fc)
	var out []contested
	for _, c := range a.Claims {
		vs := verdicts[c.ID]
		if c.Computed != "" || c.Status == statusUnsourced || len(vs) != 1 || !contradicts(vs[0]) {
			continue
		}
		i := slices.IndexFunc(fc.Verdicts, func(v agent.Verdict) bool { return v.ID == c.ID })
		out = append(out, contested{c, vs[0], func(v agent.Verdict) { fc.Verdicts[i] = v }})
	}
	return out
}

// contestedProse are the same of an analysis in prose, whose claims are the
// ones the checker drew from it. The reports list every one of its verdicts,
// whatever its ID, so each is asked about by its place: two sharing an ID
// could not be told apart in the answer.
func contestedProse(fc *agent.FactCheckResult) []contested {
	var out []contested
	for i, first := range fc.Verdicts {
		if !contradicts(first) {
			continue
		}
		c := agent.Claim{ID: fmt.Sprintf("p%d", i+1), Text: cmp.Or(strings.TrimSpace(first.Claim), first.ID)}
		out = append(out, contested{c, first, func(v agent.Verdict) {
			v.ID, v.Claim = first.ID, first.Claim
			fc.Verdicts[i] = v
		}})
	}
	return out
}

// contestedLists are the contradictions of a checker that answered on prose
// in the older list shape, which the reports show as it gave them. One not
// upheld moves to the unverified claims, a supported one too: that shape has
// no quote for the run to hold to a page.
func contestedLists(fc *agent.FactCheckResult) []contested {
	listed := fc.Contradictions
	if len(listed) > 0 {
		fc.Contradictions = nil
	}
	var out []contested
	for i, l := range listed {
		c := agent.Claim{ID: fmt.Sprintf("p%d", i+1), Text: l.Claim}
		first := agent.Verdict{Status: statusContradicted, Reason: strings.Join(l.Sources, "; ")}
		out = append(out, contested{c, first, func(v agent.Verdict) {
			if contradicts(v) {
				fc.Contradictions = append(fc.Contradictions, l)
				return
			}
			fc.Unverified = append(fc.Unverified, l.Claim+" — "+v.Status+": "+v.Reason)
		}})
	}
	return out
}

func contradicts(v agent.Verdict) bool {
	return v.Status == statusContradicted || v.Status == statusDisputed
}

// secondVerdict is the recheck's judgement of claim id: none when it gave
// none, two, or one with a status that is not a verdict's.
func secondVerdict(fc *agent.FactCheckResult, id string) (agent.Verdict, bool) {
	if fc == nil {
		return agent.Verdict{}, false
	}
	vs := asked(fc.Verdicts, []string{id}, verdictID)
	if len(vs) != 1 {
		return agent.Verdict{}, false
	}
	known := []string{statusSupported, statusPartial, statusContradicted, statusDisputed, statusInsufficient}
	return vs[0], slices.Contains(known, vs[0].Status)
}

// withheldVerdict is first turned down for want of a second opinion, with
// what it was kept in the reason for the audit.
func withheldVerdict(first agent.Verdict, why string) agent.Verdict {
	v := first
	v.Status = statusInsufficient
	v.Reason = fmt.Sprintf("%s: %s; first judged %s: %s", recheckFailed, why, first.Status,
		cmp.Or(strings.TrimSpace(first.Reason), "no reason given"))
	return v
}

// recheckPrompt gives the second judge each claim, the first verdict and the
// passages it rests on, and the pages both sides were read from: the ones the
// claim cites and the ones that contradicted it. A claim drawn from prose
// cites none, so its judge reads what the first one did.
func recheckPrompt(a *agent.Analysis, contested []contested, findings []agent.Finding) string {
	var sb strings.Builder
	sb.WriteString("A first check found the claims below contradicted or disputed. Judge each again from the source pages, independently: the first verdict can be wrong either way.\n")
	sb.WriteString("Give contradicted or disputed only when a passage is incompatible with the claim as stated; a passage about another version, period, place or subject is not, nor is one that merely leaves the claim out. Quote the deciding passages verbatim, short and contiguous; supported needs quotes that state the whole claim.\n")
	sb.WriteString(overlapRule)
	sb.WriteString("Return JSON with \"verdicts\" for these claim IDs only, one each, and an empty \"inferences\" list.\n\n")
	prose := len(a.Claims) == 0
	if prose {
		sb.WriteString("The claims were drawn from an answer that names no source for each: any page below can support or contradict them.\n\n")
	}
	claims := writeContested(&sb, a, contested, findings)
	sb.WriteString("\nSource pages (high-resolution excerpts):\n")
	if prose {
		sb.WriteString(evidenceBlock(findings, claims))
	} else {
		sb.WriteString(evidenceBlockCitedOnly(findings, claims, findingBudget(findings), sweepEvidenceChars))
	}
	return sb.String()
}

// writeContested writes the claims with their first verdicts and the
// passages those quote, and returns the claims citing the pages of both.
func writeContested(sb *strings.Builder, a *agent.Analysis, contested []contested, findings []agent.Finding) []agent.Claim {
	claims := make([]agent.Claim, len(contested))
	for i, c := range contested {
		claims[i] = c.claim
	}
	sb.WriteString(computedBlock(a))
	sb.WriteString("Claims:\n")
	writeClaims(sb, claims)
	sb.WriteString("\nFirst verdicts:\n")
	for i, c := range contested {
		fmt.Fprintf(sb, "  %s %s: %s\n", c.claim.ID, c.first.Status, agent.Untrusted(nameFindings(c.first.Reason, findings)))
		claims[i].Sources = slices.Clone(c.claim.Sources)
		for _, e := range c.first.Evidence {
			src := resolveSource(e.Source, findings)
			fmt.Fprintf(sb, "    %s\n", agent.Untrusted(fmt.Sprintf("%s (%s)", strconv.Quote(e.Quote), src)))
			claims[i].Sources = append(claims[i].Sources, src)
		}
	}
	return claims
}
