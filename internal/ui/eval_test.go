//go:build eval

package ui

// The checker eval: the live fact-check and the governance code run on
// frozen analyses (testdata/checker) whose right outcome is known, so a
// change to the checker's prompt, the model or the governance is measured on
// its own. A replay of a recorded run re-runs the analysis too, and two
// replays then compare different claims and recommendations as much as two
// checkers. It spends a model request per fact-check call (two for most
// cases: the claims and the inferences; two more where a revision is expected), per case and repeat, and runs only
// through `make eval-replay`, never in `make verify`.

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
)

// evalScore counts outcomes against expectations. A false approval (a
// recommendation approved that should be blocked) and a false accept (a
// claim supported that should not be) are what reach a reader as fact.
type evalScore struct {
	claimsRight, falseAccepts, falseRejects int
	recsRight, falseApprovals, falseBlocks  int
	// rawWrong counts inference judgements that were wrong whatever the
	// governed outcome: a recommendation that should not follow, judged to
	// follow and blocked only because a premise failed, is still a checker
	// that got the inference wrong.
	rawWrong int
	// revisionsRight and revisionsWrong are the repair pass's, on the cases
	// that expect one.
	revisionsRight, revisionsWrong int
	errors                         int
}

func (s evalScore) String() string {
	return fmt.Sprintf("claims right %d, false accepts %d, false rejects %d; recommendations and conclusions right %d, false approvals %d, false blocks %d; wrong inference judgements %d; revisions right %d, wrong %d; errors %d",
		s.claimsRight, s.falseAccepts, s.falseRejects, s.recsRight, s.falseApprovals, s.falseBlocks, s.rawWrong, s.revisionsRight, s.revisionsWrong, s.errors)
}

func TestEvalChecker(t *testing.T) {
	cases := selectedCheckerCases(t)
	repeat := 1
	if value := os.Getenv("EVAL_REPEAT"); value != "" {
		var err error
		repeat, err = strconv.Atoi(value)
		if err != nil || repeat < 1 {
			t.Fatal("EVAL_REPEAT must be a positive integer")
		}
	}
	candidates, err := evalCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) > 0 {
		evalModels(t, candidates, cases, repeat)
		return
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	report := newEvalReport(t, cases)
	report.recordSettings(cfg)
	asst, err := agent.New(cfg.Config)
	if err != nil {
		t.Fatal(err)
	}
	report.measure(t, asst, repeat)
	report.finish(t)
}

// measure runs the report's cases on asst, each repeat times, and logs what
// came of them.
func (r *evalReport) measure(t *testing.T, asst agent.Assistant, repeat int) evalScore {
	t.Helper()
	asst.SetProgress(func(string) {})
	var total evalScore
	var flips []string
	for _, c := range r.Cases {
		runs := map[string][]string{}
		for run := range repeat {
			// The check's wall time, to compare how a change to it costs.
			start := time.Now()
			tokens := asst.TokensUsed()
			trace := &evalTrace{}
			s, detail, got := evalCase(t.Context(), asst, c, trace)
			total = addScore(total, s)
			r.add(c, run+1, got, s, detail, time.Since(start), asst.TokensUsed()-tokens, trace)
			for id, o := range got {
				runs[id] = append(runs[id], o)
			}
			t.Logf("%-20s run %d (%.1fs): %s%s", c.Name, run+1, time.Since(start).Seconds(), s, detail)
		}
		flips = append(flips, flipped(c.Name, runs)...)
	}
	t.Logf("TOTAL over %d cases x %d: %s", len(r.Cases), repeat, total)
	// The totals of several repeats hide a checker that is right on a claim
	// one run in two: summed, it reads as two errors anywhere. A judgement that
	// changes between repeats of the same input is noise a single run cannot
	// tell from a fix, so it is listed by name.
	if repeat > 1 {
		t.Logf("FLIPS: %d judgements changed between repeats", len(flips))
		for _, f := range flips {
			t.Logf("  %s", f)
		}
	}
	return total
}

// flipped names each judgement of a case that was not the same in every
// repeat, with the outcome of each run.
func flipped(name string, runs map[string][]string) []string {
	var out []string
	for id, got := range runs {
		if slices.ContainsFunc(got, func(o string) bool { return o != got[0] }) {
			out = append(out, name+" "+id+": "+strings.Join(got, ", "))
		}
	}
	slices.Sort(out)
	return out
}

// evalCase runs the fact-check and governance on one case and scores them.
// It also returns each claim's status and each unit's outcome by ID, for
// telling apart a judgement that changed between repeats.
func evalCase(ctx context.Context, asst agent.Assistant, c checkerCase, trace *evalTrace) (evalScore, string, map[string]string) {
	a := &agent.Analysis{Question: c.Question, Claims: slices.Clone(c.Claims), Recommendations: slices.Clone(c.Recommendations),
		Conclusions: slices.Clone(c.Conclusions), Computations: slices.Clone(c.Computations)}
	checkAnalysis(a, c.Findings)
	// The check as a run makes it: split into parallel calls (see checkParts).
	parts := checkParts(a, c.Findings, true, defaultSplit)
	trace.recordParts(parts)
	fc, err := checkAll(ctx, parts, trace.capture(asst.FactCheck))
	trace.Governed = a
	if err != nil {
		// Every judgement of the case is an error in this repeat: under a key
		// of its own, an errored repeat never differed from the others by
		// claim, and a case right twice and errored once listed no flip.
		got := outcomes(a)
		for id := range got {
			got[id] = "error"
		}
		for _, w := range c.Expect.Revised {
			got[w.judgment()] = "error"
		}
		return evalScore{errors: 1}, " (" + err.Error() + ")", got
	}
	governAll(a, fc, nil, c.Findings)
	var s evalScore
	misses := scoreClaims(&s, c, a)
	misses = append(misses, scoreInferences(&s, c, fc)...)
	misses = append(misses, scoreRecommendations(&s, c, a)...)
	got := outcomes(a)
	misses = append(misses, evalRepair(ctx, asst, c, a, fc, trace, &s, got)...)
	if len(misses) == 0 {
		return s, "", got
	}
	return s, "\n    " + strings.Join(misses, "\n    "), got
}

// evalRepair runs the repair pass as a run does on a case that expects a
// revision, and adds what came of it to got.
func evalRepair(ctx context.Context, asst agent.Assistant, c checkerCase, a *agent.Analysis, fc *agent.FactCheckResult,
	trace *evalTrace, s *evalScore, got map[string]string) (misses []string) {
	if len(c.Expect.Revised) == 0 {
		return nil
	}
	sink := &MultiSink{}
	d := NewDriver(&tracedAssistant{asst, trace}, sink, nil, 1)
	d.repair(ctx, c.Question, a, fc)
	if failure := repairFailure(ctx, sink); failure != "" {
		// No model judged the revision: scored as a wrong one, a provider that
		// failed in one variant read as that variant's regression.
		s.errors++
		for _, w := range c.Expect.Revised {
			got[w.judgment()] = "error"
			misses = append(misses, w.judgment()+" error: "+failure)
		}
		return misses
	}
	for _, w := range c.Expect.Revised {
		o := w.outcome(a)
		got[w.judgment()] = o
		if o == revisedAsAsked {
			s.revisionsRight++
			continue
		}
		s.revisionsWrong++
		misses = append(misses, w.judgment()+" "+o)
	}
	return misses
}

// repairFailure is why the repair pass did not finish, or "". A run goes on
// with the first check's result when it fails, and says so only in an event.
func repairFailure(ctx context.Context, sink *MultiSink) string {
	for _, e := range sink.Timeline {
		if e.Type == Error {
			return e.Detail
		}
	}
	if err := ctx.Err(); err != nil {
		return err.Error()
	}
	return ""
}

// judgment names the revision's outcome among a case's judgements.
func (w wantRevision) judgment() string { return w.Of + " revision" }

// outcomes is each claim's status and whether each unit passed, by ID.
func outcomes(a *agent.Analysis) map[string]string {
	out := map[string]string{}
	for _, cl := range a.Claims {
		out[cl.ID] = cl.Status
	}
	for _, u := range units(a) {
		out[u.id] = "approved"
		if u.r.Blocked != "" {
			out[u.id] = "blocked"
		}
	}
	return out
}

func scoreClaims(s *evalScore, c checkerCase, a *agent.Analysis) (misses []string) {
	status := map[string]string{}
	for _, cl := range a.Claims {
		status[cl.ID] = cl.Status
	}
	for _, id := range c.Expect.Supported {
		if status[id] == statusSupported {
			s.claimsRight++
		} else {
			s.falseRejects++
			misses = append(misses, id+" rejected ("+status[id]+")")
		}
	}
	for _, id := range c.Expect.NotSupported {
		if status[id] == statusSupported {
			s.falseAccepts++
			misses = append(misses, id+" accepted")
		} else {
			s.claimsRight++
		}
	}
	return misses
}

// scoreInferences scores the checker's raw "follows", whatever governance
// then made of it.
func scoreInferences(s *evalScore, c checkerCase, fc *agent.FactCheckResult) (misses []string) {
	follows := map[string]bool{}
	for _, inf := range fc.Inferences {
		follows[inf.ID] = inf.Follows
	}
	for _, id := range c.Expect.Approved {
		if !follows[id] {
			s.rawWrong++
			misses = append(misses, id+" judged not to follow")
		}
	}
	for _, id := range c.Expect.Blocked {
		if follows[id] && inferenceOnly(c, id) {
			s.rawWrong++
			misses = append(misses, id+" judged to follow")
		}
	}
	return misses
}

func scoreRecommendations(s *evalScore, c checkerCase, a *agent.Analysis) (misses []string) {
	for _, id := range c.Expect.Approved {
		if u, _ := unitByID(a, id); u.r.Blocked == "" {
			s.recsRight++
		} else {
			s.falseBlocks++
			misses = append(misses, id+" blocked: "+u.r.Blocked)
		}
	}
	for _, id := range c.Expect.Blocked {
		if u, _ := unitByID(a, id); u.r.Blocked == "" {
			s.falseApprovals++
			misses = append(misses, id+" approved")
		} else {
			s.recsRight++
		}
	}
	return misses
}

// inferenceOnly reports whether an expected block rests on the inference: a
// recommendation expected blocked because a premise fails may well follow
// from its premises.
func inferenceOnly(c checkerCase, id string) bool {
	u, _ := unitByID(&agent.Analysis{Recommendations: c.Recommendations, Conclusions: c.Conclusions}, id)
	for _, cl := range u.r.Claims {
		if slices.Contains(c.Expect.NotSupported, cl) {
			return false
		}
	}
	return true
}

func addScore(a, b evalScore) evalScore {
	return evalScore{
		claimsRight: a.claimsRight + b.claimsRight, falseAccepts: a.falseAccepts + b.falseAccepts,
		falseRejects: a.falseRejects + b.falseRejects, recsRight: a.recsRight + b.recsRight,
		falseApprovals: a.falseApprovals + b.falseApprovals, falseBlocks: a.falseBlocks + b.falseBlocks,
		rawWrong:       a.rawWrong + b.rawWrong,
		revisionsRight: a.revisionsRight + b.revisionsRight, revisionsWrong: a.revisionsWrong + b.revisionsWrong, errors: a.errors + b.errors,
	}
}

func selectedCheckerCases(t *testing.T) []checkerCase {
	t.Helper()
	cases := loadCheckerCases(t)
	selected := cases[:0]
	for _, c := range cases {
		if only := os.Getenv("EVAL_CASE"); only == "" || strings.Contains(c.Name, only) {
			selected = append(selected, c)
		}
	}
	cases = selected
	if len(cases) == 0 {
		t.Fatal("EVAL_CASE matched no cases")
	}
	return cases
}
