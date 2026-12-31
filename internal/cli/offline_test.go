package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// lampPage is what every search of a lampStub finds.
const lampPage = "The Aurora lamp draws 9 watts at full brightness. The Aurora lamp was released in 2024. The Borealis lamp draws 14 watts."

const lampURL = "https://lamps.example/sheet"

// lampStub answers as a model would about an invented product: claims with
// quotes, one of them contradicted, so a run of it is governed for real.
type lampStub struct{ stub }

func (lampStub) ResearchDetail(_ context.Context, q string, _ []string) (*agent.ResearchDetail, error) {
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: q, Title: "Lamp sheet", URL: lampURL, Content: lampPage, Status: "ok", Confidence: "high"}},
		Signals:  []agent.SourceSignal{{URL: lampURL, Domain: "lamps.example", Status: "ok"}},
	}, nil
}

func (lampStub) Analyze(context.Context, string) (*agent.Analysis, error) {
	return &agent.Analysis{Answer: "The Aurora lamp draws less power.", Confidence: "medium", Claims: []agent.Claim{
		{ID: "c1", Text: "The Aurora lamp draws 9 watts.", Sources: []string{lampURL}},
		{ID: "c2", Text: "The Borealis lamp draws 4 watts.", Sources: []string{lampURL}},
	}}, nil
}

func (lampStub) FactCheck(context.Context, string) (*agent.FactCheckResult, error) {
	return &agent.FactCheckResult{Verdicts: []agent.Verdict{
		{ID: "c1", Status: "supported", Reason: "stated", Evidence: []agent.Evidence{{Source: lampURL, Quote: "The Aurora lamp draws 9 watts at full brightness"}}},
		{ID: "c2", Status: "contradicted", Reason: "14, not 4", Evidence: []agent.Evidence{{Source: lampURL, Quote: "The Borealis lamp draws 14 watts"}}},
	}}, nil
}

func (lampStub) Summarize(context.Context, string) (*agent.Summary, error) {
	return &agent.Summary{Report: "# Lamps\n\nThe Aurora lamp draws 9 watts [1].", Executive: "Aurora draws 9 watts.", Confidence: "medium"}, nil
}

// recordLamps records a run of a lampStub and returns its trace.
func recordLamps(t *testing.T, dir string) string {
	t.Helper()
	if _, err := runCLI(t, dir, lampStub{}, "-p", "which lamp draws less power", "--silent", "--trace", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	found, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(found) != 1 {
		t.Fatalf("the run wrote traces %v, want one", found)
	}
	return found[0]
}

// noNetwork fails the test on any request through the default transport.
type noNetwork struct{ t *testing.T }

func (n noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	n.t.Errorf("an offline replay made a request to %s", r.URL)
	return nil, errors.New("no network")
}

// runOffline runs args with no configuration to load and no network, and
// returns what it wrote to stderr.
func runOffline(t *testing.T, args ...string) (string, error) {
	t.Helper()
	saved := http.DefaultTransport
	http.DefaultTransport = noNetwork{t}
	defer func() { http.DefaultTransport = saved }()
	cmd := New(func() (Deps, error) {
		t.Error("an offline replay loaded the configuration")
		return Deps{}, errors.New("no key")
	})
	var errOut bytes.Buffer
	cmd.SetOut(io.Discard)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return errOut.String(), err
}

// oneMeta loads the only run saved at pattern.
func oneMeta(t *testing.T, pattern string) *ui.Meta {
	t.Helper()
	var runs []string
	found, _ := filepath.Glob(pattern)
	for _, f := range found {
		if !strings.HasSuffix(f, ".trace.json") {
			runs = append(runs, f)
		}
	}
	if len(runs) != 1 {
		t.Fatalf("%s holds %v, want one run", pattern, runs)
	}
	m, err := ui.LoadMeta(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// editTrace rewrites the trace at path through edit.
func editTrace(t *testing.T, path string, edit func(*replay.Trace)) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tr replay.Trace
	if err := json.Unmarshal(b, &tr); err != nil {
		t.Fatal(err)
	}
	edit(&tr)
	if b, err = json.Marshal(tr); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineReplayReproducesTheRunWithNothingReachable(t *testing.T) {
	dir := t.TempDir()
	trace := recordLamps(t, dir)
	live := oneMeta(t, filepath.Join(dir, "*", "*.json"))
	if live.FactCheck == nil || len(live.FactCheck.Verdicts) == 0 {
		t.Fatal("the recorded run was not fact-checked, so its replay would prove nothing")
	}

	// The run's folder names its trace too.
	errOut, err := runOffline(t, "--replay-offline", filepath.Dir(trace), "--silent", "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(errOut, "warning") {
		t.Errorf("an unchanged run was replayed with %q", errOut)
	}
	got := oneMeta(t, filepath.Join(dir, "replay", "*.json"))
	if !reflect.DeepEqual(got.Analysis, live.Analysis) || !reflect.DeepEqual(got.FactCheck, live.FactCheck) {
		t.Errorf("replayed analysis and check:\n%+v\n%+v\nwant the run's:\n%+v\n%+v", got.Analysis, got.FactCheck, live.Analysis, live.FactCheck)
	}
	if got.Report != live.Report || got.ExecutiveSummary != live.ExecutiveSummary || got.Confidence != live.Confidence {
		t.Errorf("replayed report:\n%s\nwant:\n%s", got.Report, live.Report)
	}
	if got.Tokens != 0 || got.CostUSD != 0 || got.Replay == nil || !*got.Replay {
		t.Errorf("the replay reports %d tokens, $%v, replay %v", got.Tokens, got.CostUSD, got.Replay)
	}
}

func TestOfflineReplayWarnsOfAChangedPrompt(t *testing.T) {
	dir := t.TempDir()
	trace := recordLamps(t, dir)
	editTrace(t, trace, func(tr *replay.Trace) {
		for i := range tr.Phases {
			if tr.Phases[i].Name == "summarize" {
				tr.Phases[i].Prompt = "an earlier wording"
			}
		}
	})
	errOut, err := runOffline(t, "--replay-offline", trace, "--silent", "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "1 model call sent a prompt the trace does not have") {
		t.Errorf("stderr = %q, want the substituted call counted", errOut)
	}
}

func TestOfflineReplayFailsOnACallNeverRecorded(t *testing.T) {
	dir := t.TempDir()
	trace := recordLamps(t, dir)
	editTrace(t, trace, func(tr *replay.Trace) {
		var kept []replay.Phase
		for _, p := range tr.Phases {
			if p.Name != "analyze" {
				kept = append(kept, p)
			}
		}
		tr.Phases = kept
	})
	_, err := runOffline(t, "--replay-offline", trace, "--silent", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "the analyze call") {
		t.Errorf("err = %v, want the missing call named", err)
	}
	if found, _ := filepath.Glob(filepath.Join(dir, "replay", "*")); len(found) != 0 {
		t.Errorf("a replay with no analysis wrote %v", found)
	}
}

func TestOfflineReplayRefusesAnOlderTrace(t *testing.T) {
	dir := t.TempDir()
	trace := recordLamps(t, dir)
	editTrace(t, trace, func(tr *replay.Trace) { tr.Offline = nil })
	_, err := runOffline(t, "--replay-offline", trace, "--silent", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "--trace") {
		t.Errorf("err = %v, want how to record a new trace", err)
	}
}

// Every flag --replay refuses means nothing to an offline one either, and a
// flag added to one list alone would be ignored in silence by the other.
func TestOfflineReplayExcludesWhatReplayDoes(t *testing.T) {
	refused := func(replayFlag string, f *pflag.Flag) bool {
		cmd := New(func() (Deps, error) { return Deps{}, errors.New("not configured") })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SilenceErrors = true
		value := map[string]string{"bool": "true", "int": "1", "float64": "1", "duration": "1s"}[f.Value.Type()]
		if value == "" {
			value = "x"
		}
		cmd.PreRunE = nil
		cmd.RunE = func(*cobra.Command, []string) error { return nil }
		cmd.SetArgs([]string{"--" + replayFlag + "=x", "--" + f.Name + "=" + value})
		err := cmd.Execute()
		return err != nil && regexp.MustCompile(`if any flags in the group .* none of the others can be`).MatchString(err.Error())
	}
	seen := 0
	New(func() (Deps, error) { return Deps{}, nil }).Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || strings.HasPrefix(f.Name, "replay") {
			return
		}
		want := refused("replay", f)
		if want {
			seen++
		}
		if got := refused("replay-offline", f); got != want {
			t.Errorf("--%s: refused with --replay-offline %v, with --replay %v", f.Name, got, want)
		}
	})
	if seen < 10 {
		t.Errorf("--replay refused only %d flags: the check reads the wrong error", seen)
	}
}

// twinStub plans two sub-topics with one query, whose searches find a page
// each.
type twinStub struct {
	lampStub
	searches *int
}

func (twinStub) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	terms := []string{"aurora", "lamp"}
	return agent.Outline{SubTopics: []agent.SubTopic{
		{ID: "1", Name: "Power", Query: "aurora lamp", Terms: terms}, {ID: "2", Name: "Release", Query: "aurora lamp", Terms: terms}}}, nil
}

func (s twinStub) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	det, err := s.lampStub.ResearchDetail(ctx, q, terms)
	if *s.searches++; *s.searches > 1 {
		det.Findings[0].URL, det.Findings[0].Content = lampURL+"-2", "The Aurora lamp was released in 2024."
		det.Signals[0].URL = lampURL + "-2"
	}
	return det, err
}

func TestOfflineReplayKeepsThePagesOfTwoTopicsWithOneQuery(t *testing.T) {
	dir := t.TempDir()
	searches := 0
	if _, err := runCLI(t, dir, twinStub{searches: &searches}, "-p", "about the aurora lamp", "--silent", "--trace", "--mode", "quick",
		"--concurrency", "1", "--sources", "1", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	live := oneMeta(t, filepath.Join(dir, "*", "*.json"))
	if searches != 2 || len(live.Citations) != 2 {
		t.Fatalf("the run made %d searches and has %d sources, want 2 and 2", searches, len(live.Citations))
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	errOut, err := runOffline(t, "--replay-offline", traces[0], "--silent", "--reports", dir)
	if err != nil || strings.Contains(errOut, "warning") {
		t.Fatalf("%v, stderr %q", err, errOut)
	}
	got := oneMeta(t, filepath.Join(dir, "replay", "*.json"))
	if !reflect.DeepEqual(got.Citations, live.Citations) || !reflect.DeepEqual(got.FactCheck, live.FactCheck) {
		t.Errorf("replayed sources %+v, want %+v", got.Citations, live.Citations)
	}
}

// refusedStub finds three pages for its first topic. The searches of the
// others are refused: beside the pages a model suggested, none of which
// loads, or with nothing at all.
type refusedStub struct {
	lampStub
	direct  bool
	queries *[]string
}

func (refusedStub) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	var out agent.Outline
	for i, name := range []string{"power", "release", "price"} {
		out.SubTopics = append(out.SubTopics, agent.SubTopic{ID: string(rune('1' + i)), Name: name, Query: "aurora " + name, Terms: []string{"aurora", name}})
	}
	return out, nil
}

func (s refusedStub) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	*s.queries = append(*s.queries, q)
	det := &agent.ResearchDetail{}
	if q == "aurora power" {
		for _, u := range []string{lampURL, lampURL + "-2", lampURL + "-3"} {
			det.Findings = append(det.Findings, agent.Finding{Query: q, Title: "Lamp sheet", URL: u, Content: lampPage, Confidence: "high"})
			det.Signals = append(det.Signals, agent.SourceSignal{URL: u, Domain: "lamps.example", Status: "ok"})
		}
		return det, nil
	}
	refused := (&tools.SearchFailure{Message: "search answered 429", Status: "rate-limited"}).Err()
	if s.direct {
		return nil, refused
	}
	u := "https://guess.example/" + strings.ReplaceAll(q, " ", "-")
	det.Findings = []agent.Finding{{Query: q, URL: u}}
	det.Signals = []agent.SourceSignal{{URL: u, Domain: "guess.example", Status: "dropped", Code: "404"}}
	det.SearchErr, det.SearchStatus = refused, "rate-limited"
	return det, nil
}

// searchRows are the searches and page outcomes of a run's timeline, sorted:
// topics take the one slot in no fixed order.
func searchRows(m *ui.Meta) []string {
	var out []string
	for _, e := range m.Timeline {
		switch e.Type {
		case "search":
			out = append(out, "search "+e.Query)
		case "verify":
			out = append(out, e.Status+" "+e.URL)
		}
	}
	slices.Sort(out)
	return out
}

// Served as answers, or as failures of no known kind, refused searches left
// the replay of an incomplete run complete, and sent it on to queries the run
// had stopped short of.
func TestOfflineReplayKeepsHowSearchesWereRefused(t *testing.T) {
	for name, direct := range map[string]bool{"beside suggested pages": false, "with nothing": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			var queries []string
			_, liveErr := runCLI(t, dir, refusedStub{direct: direct, queries: &queries}, "-p", "about the aurora lamp", "--silent", "--trace",
				"--mode", "quick", "--concurrency", "1", "--no-follow-ups", "--topics", "3", "--reports", dir)
			live := oneMeta(t, filepath.Join(dir, "*", "*.json"))
			if len(queries) != 3 || !strings.Contains(live.Error, "2 failed: rate-limited") {
				t.Fatalf("the run asked %q and ended %q, so its replay would prove nothing", queries, live.Error)
			}
			traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
			errOut, err := runOffline(t, "--replay-offline", traces[0], "--silent", "--reports", dir)
			if (err == nil) != (liveErr == nil) || strings.Contains(errOut, "warning") {
				t.Errorf("the replay ended %v and said %q, the run %v", err, errOut, liveErr)
			}
			got := oneMeta(t, filepath.Join(dir, "replay", "*.json"))
			if got.Error != live.Error || got.Confidence != live.Confidence || got.Report != live.Report {
				t.Errorf("replayed: %q, %q\n%s\nwant %q, %q\n%s", got.Error, got.Confidence, got.Report, live.Error, live.Confidence, live.Report)
			}
			if g, w := searchRows(got), searchRows(live); !reflect.DeepEqual(g, w) {
				t.Errorf("replayed searches and pages:\n%q\nwant\n%q", g, w)
			}
		})
	}
}

// cappedStub reaches its token cap once it has made stopAt searches, or, with
// none set, at its analysis.
type cappedStub struct {
	lampStub
	stopAt   int
	searches *int
}

func (cappedStub) Plan(context.Context, string, agent.Breadth, []agent.Clarification) (agent.Outline, error) {
	return agent.Outline{SubTopics: []agent.SubTopic{{ID: "1", Name: "Power", Query: "aurora lamp", Terms: []string{"aurora", "lamp"}}}}, nil
}

func (cappedStub) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return []agent.FollowUpQuery{{Name: "Release", Query: "aurora lamp release"}}, nil
}

func (s cappedStub) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	*s.searches++
	det, err := s.lampStub.ResearchDetail(ctx, q, terms)
	det.Findings[0].URL += "-" + strings.ReplaceAll(q, " ", "-")
	det.Signals[0].URL = det.Findings[0].URL
	return det, err
}

func (s cappedStub) Spending() agent.Spending {
	out := agent.Spending{Tokens: 400, Budget: agent.Budget{MaxTokens: 1000}}
	if s.stopAt > 0 && *s.searches >= s.stopAt {
		out.Tokens = 1200
	}
	return out
}

func (s cappedStub) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	if s.stopAt == 0 {
		return nil, agent.Spending{Tokens: 1100, Budget: agent.Budget{MaxTokens: 1000}}.Exceeded()
	}
	return s.lampStub.Analyze(ctx, p)
}

// A run its cap ended has no answer recorded for the phases it never reached:
// its replay asked for them, and failed with no report.
func TestOfflineReplayStopsWhereTheCapDid(t *testing.T) {
	for name, tc := range map[string]struct {
		stopAt, searches int
		why              string
	}{
		"after the research":   {1, 1, "stopped before the analysis: spending cap reached: 1200 tokens used, max_tokens is 1000"},
		"after the follow-ups": {2, 2, "stopped before the analysis: spending cap reached: 1200 tokens used, max_tokens is 1000"},
		"at the analysis":      {0, 2, "analysis failed: spending cap reached: 1100 tokens used, max_tokens is 1000"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, searches := t.TempDir(), 0
			_, _ = runCLI(t, dir, cappedStub{stopAt: tc.stopAt, searches: &searches}, "-p", "about the aurora lamp", "--silent", "--trace",
				"--mode", "quick", "--sources", "1", "--reports", dir)
			live := oneMeta(t, filepath.Join(dir, "*", "*.json"))
			if live.Error != tc.why || searches != tc.searches || len(live.Citations) != tc.searches {
				t.Fatalf("the run made %d searches, has %d sources and ended %q", searches, len(live.Citations), live.Error)
			}
			traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
			errOut, _ := runOffline(t, "--replay-offline", traces[0], "--silent", "--reports", dir)
			got := oneMeta(t, filepath.Join(dir, "replay", "*.json"))
			if got.Error != live.Error || got.Report != live.Report || !reflect.DeepEqual(got.Citations, live.Citations) {
				t.Errorf("replayed %q with %+v, want %q with %+v; stderr %q", got.Error, got.Citations, live.Error, live.Citations, errOut)
			}
			if got.Tokens != 0 {
				t.Errorf("the replay counts %d tokens", got.Tokens)
			}
		})
	}
}

// overlapStub finds the same page for the first query of both its topics, and
// another for each one's next query.
type overlapStub struct{ lampStub }

func (overlapStub) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	det, err := lampStub{}.ResearchDetail(ctx, q, terms)
	if q != "aurora sheet" && q != "aurora data" {
		det.Findings[0].URL += "-" + strings.ReplaceAll(q, " ", "-")
		det.Signals[0].URL = det.Findings[0].URL
	}
	return det, err
}

// inOrder has the topic first claim a page before the other one searches.
type inOrder struct {
	*replay.Recorder
	first   string
	claimed chan struct{}
	once    *sync.Once
}

func (o inOrder) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	if agent.TopicID(ctx) != o.first {
		<-o.claimed
	}
	return o.Recorder.ResearchDetail(ctx, q, terms)
}

func (o inOrder) NoteClaim(topic, url string, fresh bool) {
	o.Recorder.NoteClaim(topic, url, fresh)
	if topic == o.first {
		o.once.Do(func() { close(o.claimed) })
	}
}

// Two topics race for a page both find. When a replay's race ended the other
// way, the loser's recorded second page was never asked for, and the winner
// sent a query the run had not.
func TestReplayKeepsWhichTopicGotASharedPage(t *testing.T) {
	plan := ui.Plan{Question: "about the aurora lamp", Depth: ui.DepthModes[0], MaxSources: 2, PinnedPerTopic: 1, NoFollowUps: true, SubTopics: []agent.SubTopic{
		{ID: "1", Name: "Power", Query: "aurora sheet", Terms: []string{"aurora", "watts"}},
		{ID: "2", Name: "Release", Query: "aurora data", Terms: []string{"aurora", "released"}}}}
	// run runs a with the topic first ahead, and returns its trace, its
	// searches and its sources.
	run := func(a agent.Assistant, first string) (*replay.Trace, []string, []string) {
		t.Helper()
		rec := replay.Record(a, plan.Question, "quick", 1)
		rec.SetPlan(plan.SubTopics, replay.PlanSettings{Mode: "quick", Sources: 1, NoFollowUps: true})
		p := plan
		res, err := ui.NewDriver(inOrder{rec, first, make(chan struct{}), &sync.Once{}}, &ui.MultiSink{}, nil, 2).Run(t.Context(), &p)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "t.trace.json")
		if err := rec.Write(path); err != nil {
			t.Fatal(err)
		}
		tr, err := replay.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		var asked, urls []string
		for _, s := range tr.Searches {
			asked = append(asked, s.Topic+" "+s.Query)
		}
		for _, f := range res.Findings {
			urls = append(urls, f.URL)
		}
		slices.Sort(asked)
		return tr, asked, urls
	}
	for _, order := range [][2]string{{"1", "2"}, {"2", "1"}} {
		tr, asked, urls := run(overlapStub{}, order[0])
		if len(asked) != 3 || len(urls) != 2 {
			t.Fatalf("the run asked %q and has %q, want 3 searches and 2 sources", asked, urls)
		}
		again, gotAsked, gotURLs := run(replay.Play(overlapStub{}, tr), order[1])
		if !slices.Equal(gotAsked, asked) || !slices.Equal(gotURLs, urls) {
			t.Errorf("topic %s first, then replayed after the other: asked %q and has %q, want %q and %q", order[0], gotAsked, gotURLs, asked, urls)
		}
		if len(again.Claims) != len(tr.Claims) {
			t.Errorf("the replay's own trace has %d claims, want %d", len(again.Claims), len(tr.Claims))
		}
	}
}
