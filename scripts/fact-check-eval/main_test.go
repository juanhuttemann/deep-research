package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// recordedRun is a published run of a public question. Its page text was
// removed for publishing, so each page is given back the passages the
// checker quoted from it.
func recordedRun(t *testing.T, name string) *ui.Meta {
	t.Helper()
	m := &ui.Meta{}
	if err := readJSON("../../site/eval/runs/"+name, m); err != nil {
		t.Fatal(err)
	}
	m.Pages = map[string]string{}
	for _, c := range m.Citations {
		m.Pages[c.URL] = "PAGE-TEXT of " + c.URL + "\n\n"
	}
	for _, p := range m.Passages {
		if p.Located {
			m.Pages[p.Page] += p.Quote + "\n\n"
		}
	}
	return m
}

// testMeter is the ledger in work, sending with next.
func testMeter(t *testing.T, work string, next http.RoundTripper) *meter {
	t.Helper()
	m, err := openMeter(work, "k", next)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// saveAs is a launch that leaves m in dir as drsh would, for q.
func saveAs(t *testing.T, m *ui.Meta, q question, dir string) {
	t.Helper()
	c := *m
	c.Question = q.Question
	if err := writeJSON(filepath.Join(dir, "a-report", "a-report.json"), c); err != nil {
		t.Fatal(err)
	}
}

func TestQuestionsAreAFixedValidList(t *testing.T) {
	qs, err := questions()
	if err != nil {
		t.Fatal(err)
	}
	types, seen := map[string]int{}, map[string]bool{}
	for i, q := range qs {
		if q.ID != fmt.Sprintf("q%02d", i+1) || q.Question == "" || q.Difficulty == "" || seen[q.Question] {
			t.Errorf("question %d is malformed or repeated: %+v", i+1, q)
		}
		seen[q.Question] = true
		types[q.Type]++
	}
	if len(qs) != 20 || len(types) != 5 {
		t.Errorf("%d questions of types %v, want 20 of 5 types", len(qs), types)
	}
}

func TestMethodStatesTheConstants(t *testing.T) {
	b, err := os.ReadFile("METHOD.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"drsh " + measuredVersion, "`" + measuredModel + "`", "`" + reviewerModel + "`", "effort `" + reviewerEffort + "`",
		"`" + sampleSeed + "|draw|", fmt.Sprintf("| Kept claims | %d |", keptSample), fmt.Sprintf("| Dropped claims | all, up to %d |", flaggedSample),
		fmt.Sprintf("| Statements approved as first written | %d |", approvedSample), fmt.Sprintf("$%.0f for runs", budgetUSD),
		fmt.Sprintf("less than $%.0f left of the meter's $%.0f", runHeadroomUSD, meterUSD), fmt.Sprintf("%d output tokens", maxOutputTokens)} {
		if !strings.Contains(string(b), want) {
			t.Errorf("METHOD.md does not say %q", want)
		}
	}
}

// unreliable is a launch where q02 saves no report, q04 is interrupted (stop)
// with nothing saved and the script dies after q05's run saved.
func unreliable(t *testing.T, launched map[string]int, stop func()) launch {
	run := recordedRun(t, "b2-q08.json")
	return func(_ context.Context, q question, dir string) (int, error) {
		launched[q.ID]++
		switch q.ID {
		case "q02":
			return 1, nil
		case "q04":
			stop()
			return 1, nil
		}
		saveAs(t, run, q, dir)
		if q.ID == "q05" {
			return 0, context.Canceled
		}
		return 0, nil
	}
}

func TestEachQuestionIsLaunchedOnce(t *testing.T) {
	work, launched := t.TempDir(), map[string]int{}
	ctx, cancel := context.WithCancel(t.Context())
	start, m := unreliable(t, launched, cancel), testMeter(t, work, nil)
	// Stopped by q02 without a report, q04 interrupted and q05's crash, each
	// start going on with the question after.
	for i, last := range []string{"q02", "q04", "q05"} {
		if err := runQuestions(ctx, work, m, start); err == nil || !strings.Contains(err.Error(), last) {
			t.Fatalf("start %d ended with %v, want it stopped by %s", i+1, err, last)
		}
		if last == "q04" {
			ctx = t.Context()
		}
	}
	if err := sampleRuns(work); err == nil {
		t.Error("a sample was drawn before every question had run")
	}
	for range 2 {
		if err := runQuestions(ctx, work, m, start); err != nil {
			t.Fatal(err)
		}
	}
	if len(launched) != 20 {
		t.Errorf("%d questions launched, want 20", len(launched))
	}
	for id, n := range launched {
		if n != 1 {
			t.Errorf("%s was launched %d times", id, n)
		}
	}
	runs, err := loadRuns(work)
	if err != nil {
		t.Fatal(err)
	}
	// q05's report was saved before the crash.
	for i, want := range map[int]string{0: "complete", 1: "no_report", 3: "interrupted", 4: "complete"} {
		got := countRun(runs[i], 0.5)
		if got.Outcome != want || got.CostUSD != 0.5 {
			t.Errorf("%s is reported as %+v, want %s", got.ID, got, want)
		}
	}
}

func TestRunsStopAtTheBudget(t *testing.T) {
	work := t.TempDir()
	m := testMeter(t, work, nil)
	if _, err := m.reserve("q00", meterUSD-runHeadroomUSD/2); err != nil {
		t.Fatal(err)
	}
	err := runQuestions(t.Context(), work, m, func(context.Context, question, string) (int, error) {
		t.Error("a run started without room for it")
		return 1, nil
	})
	if err == nil {
		t.Error("no error at the budget")
	}
}

// The whole step, started with relative paths: drsh runs in a directory of its
// own, where they named other places and its configuration was not found.
func TestRunIsolatesDrshFromRelativePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for drsh is a shell script")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv(keyEnv, "test-key")
	t.Setenv("OPENAI_API_KEY", "other-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"limit":20}}`)
	}))
	defer srv.Close()
	useOpenRouter(t, srv.URL)
	t.Setenv("DEEP_RESEARCH_SUB_TOPICS", "1")
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo "drsh version v` + measuredVersion + `"; exit; fi
echo "args: $*"
env
cat "$DEEP_RESEARCH_CONFIG_DIR/config.yaml"
exit 3
`
	if err := os.WriteFile("drsh", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := command(t.Context(), []string{"run", "-work", "eval-work", "-drsh", "./drsh"}); err == nil {
		t.Error("runs that saved nothing were no error")
	}
	work := filepath.Join(dir, "eval-work")
	saved := filepath.Join(work, "runs", "q01", "run")
	b, err := os.ReadFile(filepath.Join(saved, "drsh.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(b)
	for _, want := range []string{"--mode standard --clarify=off --silent --reports " + saved + " -p What is the melting point",
		"OPENAI_MODEL=" + measuredModel, "OPENAI_BASE_URL=http://127.0.0.1:", "DEEP_RESEARCH_UPSTREAM_ENDPOINT=" + openRouterURL,
		"DEEP_RESEARCH_DATA_FILE=" + filepath.Join(work, "history.jsonl"), string(drshConfig)} {
		if !strings.Contains(log, want) {
			t.Errorf("the run did not get %q:\n%s", want, log)
		}
	}
	for _, leak := range []string{"test-key", "other-key", "SUB_TOPICS"} {
		if strings.Contains(log, leak) {
			t.Errorf("the run was given %q", leak)
		}
	}
}

func TestCountsOfARecordedRun(t *testing.T) {
	m := recordedRun(t, "b2-q08.json")
	got := countRun(finishedRun{meta: m}, 0)
	if got.Claims != 14 || got.Kept != 13 || got.Dropped["partial"] != 1 || got.Unchecked != 0 || !got.RightModel || got.Outcome != "complete" {
		t.Errorf("claims counted as %+v", got)
	}
	// k2 was blocked for a failed claim, and its revision k4 was blocked too.
	if got.Statements != 3 || got.Approved != 2 || got.Blocked != 1 || got.Rewritten != 0 {
		t.Errorf("statements counted as %+v", got)
	}

	m.Analysis.Claims[0].Status, m.Analysis.Claims[0].Note = "insufficient", "fact_check_unavailable: 429"
	m.Error = "incomplete research: a search failed"
	m.ServedBy = append(m.ServedBy, "another/model")
	got = countRun(finishedRun{meta: m}, 0)
	if got.Unchecked != 1 || got.Dropped["insufficient"] != 0 || got.Outcome != "incomplete" || got.RightModel {
		t.Errorf("a failed check, an incomplete run or a second model is hidden: %+v", got)
	}
}

func testPools(t *testing.T) *pools {
	t.Helper()
	p := &pools{notReviewable: map[string]int{}}
	for _, name := range []string{"b1-q01.json", "b2-q02.json", "b2-q08.json"} {
		p.add(runSource(name, recordedRun(t, name)))
	}
	return p
}

func TestSampleIsRepeatableAndMixed(t *testing.T) {
	p := testPools(t)
	a, b := p.sample(), p.sample()
	if x, y := mustJSON(t, a), mustJSON(t, b); x != y {
		t.Error("two draws of the same runs differ")
	}
	groups := map[string]int{}
	for _, it := range a.Items {
		groups[it.Group]++
	}
	if groups[groupKept] != min(keptSample, len(p.kept)) || groups[groupDropped] != len(p.dropped) || groups[groupApproved] == 0 ||
		groups[groupBlocked]+groups[groupBlockedPremise]+groups[groupRewritten] != len(p.flagged) {
		t.Errorf("drew %v from %d kept, %d dropped, %d flagged", groups, len(p.kept), len(p.dropped), len(p.flagged))
	}
	// Two claims of b1-q01 name no page: nothing to judge them by.
	if a.NotReviewable[groupDropped] != 2 {
		t.Errorf("not reviewable: %v, want 2 dropped", a.NotReviewable)
	}
	if few := draw(p.kept, 5); len(few) != 5 || slices.EqualFunc(few, p.kept[:5], func(a, b item) bool { return a.Unit == b.Unit && a.Run == b.Run }) {
		t.Error("a short draw is not a random one")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPromptDoesNotTellTheVerdict(t *testing.T) {
	for _, it := range testPools(t).sample().Items {
		got := it.prompt()
		if !strings.Contains(got, it.Text) {
			t.Fatalf("%s %s is not in its prompt", it.Run, it.Unit)
		}
		for _, p := range it.Pages {
			if !strings.Contains(got, p.Text) {
				t.Errorf("%s %s: the text of %s is not in full", it.Run, it.Unit, p.URL)
			}
		}
		if it.Reason != "" && strings.Contains(got, it.Reason) {
			t.Errorf("%s %s: the prompt gives drsh's reason", it.Run, it.Unit)
		}
		// Changing only what is hidden must not change the prompt.
		other := it
		other.Status, other.Reason, other.Group, other.Revises, other.Quotes = "x", "x", "x", "x", nil
		if other.prompt() != got {
			t.Errorf("%s %s: the prompt depends on what drsh decided", it.Run, it.Unit)
		}
	}
}

// k4 of this run is an approved revision: its blocked field is empty, and the
// checker's reason is only in its inference.
func TestApprovalsCarryTheCheckersReason(t *testing.T) {
	p := &pools{notReviewable: map[string]int{}}
	m := recordedRun(t, "b1-q06.json")
	p.add(runSource("b1-q06", m))
	i := slices.IndexFunc(p.flagged, func(it item) bool { return it.Unit == "k4" })
	if i < 0 {
		t.Fatal("the revision k4 is not in the pool")
	}
	k4 := p.flagged[i]
	want := m.FactCheck.Inferences[slices.IndexFunc(m.FactCheck.Inferences, func(inf agent.Inference) bool { return inf.ID == "k4" })].Reason
	if k4.Group != groupRewritten || k4.Reason != want || want == "" {
		t.Errorf("k4 is %s for %q, want the reason %q", k4.Group, k4.Reason, want)
	}
	if strings.Contains(k4.prompt(), want) {
		t.Error("the reviewer is told the reason")
	}
	if len(p.approved) == 0 || slices.ContainsFunc(p.approved, func(it item) bool { return it.Reason == "" }) {
		t.Error("a statement approved as first written has no reason")
	}
}

// A claim labelled false where its case has pages it does not cite may be false
// only by those. Each such label must be in contradictedElsewhere, so that a
// new case is read before its label scores the reviewer.
func TestContradictedElsewhereMatchesTheCases(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(checkerCases, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, f := range files {
		var c labelledCase
		if err := readJSON(f, &c); err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		for _, cl := range c.Claims {
			if slices.Contains(c.Expect.NotSupported, cl.ID) &&
				slices.ContainsFunc(c.Findings, func(f agent.Finding) bool { return !slices.Contains(cl.Sources, f.URL) }) {
				got[name] = append(got[name], cl.ID)
			}
		}
	}
	if !maps.EqualFunc(got, contradictedElsewhere, slices.Equal) {
		t.Errorf("claims labelled false beside pages they do not cite: %v, listed: %v", got, contradictedElsewhere)
	}
}

func TestLabelledCasesFitTheReview(t *testing.T) {
	items, cases, left, err := labelledItems(checkerCases)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]int{}
	for _, it := range items {
		labels[it.Group+" "+it.Status]++
	}
	if cases < 33 || left == 0 || len(labels) != 5 || labels["contradicted_elsewhere not_supported"] != len(contradictedElsewhere) {
		t.Errorf("%d cases, %d labels left out, %v", cases, left, labels)
	}
	for _, want := range []string{"kept supported", "dropped not_supported", "approved supported", "blocked not_supported"} {
		if labels[want] == 0 {
			t.Errorf("no item %q in %v", want, labels)
		}
	}
}

// fakeReviewer is OpenRouter: answer gives each prompt's status and content.
func fakeReviewer(t *testing.T, answer func(prompt string) (int, string)) (string, func() map[string]int) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string
			Reasoning struct{ Effort string }
			Messages  []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != reviewerModel || req.Reasoning.Effort != reviewerEffort ||
			len(req.Messages) != 1 || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request %+v, error %v", req, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		prompt := req.Messages[0].Content
		mu.Lock()
		asked[prompt]++
		mu.Unlock()
		code, content := answer(prompt)
		if code != http.StatusOK {
			http.Error(w, content, code)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": reviewerModel,
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": content}}},
			"usage":   map[string]any{"cost": 0.01}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(asked)
	}
}

func answerJSON(answer, quote string) string {
	b, _ := json.Marshal(map[string]string{"answer": answer, "reason": "because", "quote": quote})
	return string(b)
}

func bridgeClaim(id string) item {
	return item{ID: id, Group: groupKept, Status: supported, ask: ask{Text: "claim " + id,
		Pages: []page{{URL: "https://a.example", Text: "The bridge opened in **1932** to traffic."}}}}
}

// reviewWithOutage answers four claims, one of them only on the second pass,
// and passes once more with nothing left to ask.
func reviewWithOutage(t *testing.T, work string, items []item) (asked map[string]int) {
	t.Helper()
	down := true
	m := testMeter(t, work, http.DefaultTransport)
	url, count := fakeReviewer(t, func(p string) (int, string) {
		switch {
		case strings.Contains(p, "claim invented"):
			return 200, answerJSON(answerSupported, "The bridge opened in 1933")
		case strings.Contains(p, "claim broken"):
			return 200, "I think it is supported."
		case strings.Contains(p, "claim down") && down:
			return 503, "try later"
		}
		return 200, answerJSON(answerNotSupported, "The bridge opened in 1932")
	})
	if err := reviewSet(t.Context(), work, sampledSet, items, m, url); err == nil {
		t.Fatal("an item with no answer reported no error")
	}
	down = false
	for range 2 {
		if err := reviewSet(t.Context(), work, sampledSet, items, m, url); err != nil {
			t.Fatal(err)
		}
	}
	return count()
}

func TestReviewAsksAgainOnlyWithoutAnAnswer(t *testing.T) {
	work := t.TempDir()
	asked := reviewWithOutage(t, work, []item{bridgeClaim("found"), bridgeClaim("invented"), bridgeClaim("broken"), bridgeClaim("down")})
	for p, n := range asked {
		want := 1
		if strings.Contains(p, "claim down") {
			want = 2
		}
		if n != want {
			t.Errorf("asked %d times, want %d: %.40q", n, want, p)
		}
	}
	if spent := testMeter(t, work, nil).spent(sampledSet); math.Abs(spent-0.04) > 1e-9 {
		t.Errorf("spent %v, want the four billed requests", spent)
	}
}

func TestUnusableAnswersAreCountedApart(t *testing.T) {
	work := t.TempDir()
	items := []item{bridgeClaim("found"), bridgeClaim("invented"), bridgeClaim("broken"), bridgeClaim("down")}
	reviewWithOutage(t, work, items)
	got, err := finalReplies(work, sampledSet)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := tallies(items, got, map[string]int{groupKept: 9})
	if err != nil {
		t.Fatal(err)
	}
	want := tally{Population: 9, Asked: 4, NotSupported: 2, Disagree: 2, QuoteNotFound: 1, Invalid: 1, Rate: wilson(2, 2)}
	if x, y := mustJSON(t, groups[groupKept]), mustJSON(t, want); x != y {
		t.Errorf("tally %s, want %s", x, y)
	}
	if _, err := tallies(append(items, bridgeClaim("unasked")), got, nil); err == nil {
		t.Error("a score was given with an item unanswered")
	}
}

func TestReviewStopsBeforeTheBudget(t *testing.T) {
	work := t.TempDir()
	m := testMeter(t, work, http.DefaultTransport)
	if _, err := m.reserve("q01", meterUSD-0.1); err != nil {
		t.Fatal(err)
	}
	url, asked := fakeReviewer(t, func(string) (int, string) { return 200, answerJSON(answerCantTell, "") })
	if err := reviewSet(t.Context(), work, sampledSet, []item{{ID: "a", ask: ask{Text: "a"}}}, m, url); err == nil {
		t.Error("no error at the budget")
	}
	if len(asked()) != 0 {
		t.Error("a request was sent past the budget")
	}
}

func TestDisagreementByGroup(t *testing.T) {
	for _, c := range []struct {
		group, answer string
		quote, want   bool
	}{
		{groupKept, answerNotSupported, true, true},
		{groupKept, answerSupported, true, false},
		{groupKept, answerNotSupported, false, false},
		{groupKept, answerCantTell, true, false},
		{groupDropped, answerSupported, true, true},
		{groupRewritten, answerNotSupported, true, true},
		{groupBlocked, answerSupported, true, true},
		{groupBlockedPremise, answerSupported, true, false},
		{groupElsewhere, answerSupported, true, false},
	} {
		if got := disagrees(item{Group: c.group}, reply{Outcome: outcomeAnswered, Answer: c.answer, QuoteFound: c.quote}); got != c.want {
			t.Errorf("%+v: disagrees %v", c, got)
		}
	}
}

func TestWilson(t *testing.T) {
	// Published values for 1 of 10: 0.0179 to 0.4042.
	if w := wilson(1, 10); math.Abs(w.Low-0.0179) > 0.0005 || math.Abs(w.High-0.4042) > 0.0005 {
		t.Errorf("1 of 10: %+v", *w)
	}
	if w := wilson(0, 50); w.Low != 0 || w.High < 0.05 || w.High > 0.09 {
		t.Errorf("0 of 50: %+v", *w)
	}
	if wilson(0, 0) != nil {
		t.Error("a rate was given of nothing")
	}
}

const checkerCases = "../../internal/ui/testdata/checker"

// offlineMeasurement runs every step before the score, on recorded runs and a
// reviewer that can never tell.
func offlineMeasurement(t *testing.T, work string) {
	t.Helper()
	names := []string{"b1-q01.json", "b2-q02.json", "b2-q08.json"}
	n := 0
	m := testMeter(t, work, http.DefaultTransport)
	err := runQuestions(t.Context(), work, m, func(_ context.Context, q question, dir string) (int, error) {
		saveAs(t, recordedRun(t, names[n%len(names)]), q, dir)
		n++
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sampleRuns(work); err != nil {
		t.Fatal(err)
	}
	if err := sampleRuns(work); err == nil {
		t.Error("a second sample was drawn over the first")
	}
	var s sample
	if err := readJSON(samplePath(work), &s); err != nil {
		t.Fatal(err)
	}
	labelled, _, _, err := labelledItems(checkerCases)
	if err != nil {
		t.Fatal(err)
	}
	url, _ := fakeReviewer(t, func(string) (int, string) { return 200, answerJSON(answerCantTell, "") })
	for set, items := range map[string][]item{labelledSet: labelled, sampledSet: s.Items} {
		if err := reviewSet(t.Context(), work, set, items, m, url); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScorePublishesNoPageText(t *testing.T) {
	work, out := t.TempDir(), t.TempDir()
	offlineMeasurement(t, work)
	if err := scoreAll(work, checkerCases, out); err != nil {
		t.Fatal(err)
	}
	var res results
	if err := readJSON(filepath.Join(out, "results.json"), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 20 || res.Groups[groupKept].Asked != keptSample || res.Groups[groupKept].Rate != nil || res.Labelled.Cases < 33 {
		t.Errorf("results %+v", res)
	}
	files, err := filepath.Glob(filepath.Join(out, "*"))
	if err != nil || len(files) != 7 {
		t.Fatalf("published %v, error %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "PAGE-TEXT") || strings.Contains(string(b), work) {
			t.Errorf("%s holds page text or a local path", filepath.Base(f))
		}
	}
}
