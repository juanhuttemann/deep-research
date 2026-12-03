package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// runAt is runCLI with concurrency configured at ceiling.
func runAt(t *testing.T, dir string, ceiling int, args ...string) (string, error) {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: ceiling,
		Config: agent.Config{ModelCallTimeout: time.Second}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(stub{}), Config: cfg}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func planAt(t *testing.T, path string) *ui.Plan {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var p ui.Plan
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// The configured concurrency is a ceiling a run, or an agent driving one,
// may only stay under: a flag above it is refused before any call, with
// what to change to allow more; one under it goes on the plan, so a run of
// that plan keeps it; 0 is the configured value, as scripts that pass it
// expect.
func TestConcurrencyFlagIsHeldUnderTheConfiguredCeiling(t *testing.T) {
	dir := t.TempDir()
	_, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency", "3", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "at most 2, the configured concurrency") ||
		!strings.Contains(err.Error(), "DEEP_RESEARCH_CONCURRENCY") {
		t.Fatalf("--concurrency 3 at ceiling 2: %v", err)
	}
	plan := filepath.Join(dir, "plan.json")
	if _, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency", "1", "-o", plan, "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if p := planAt(t, plan); p.Concurrency != 1 {
		t.Errorf("plan concurrency = %d, want the flag's 1", p.Concurrency)
	}
	if _, err := runAt(t, dir, 2, "-p", "q", "--plan-only", "--concurrency=0", "-o", plan, "--reports", dir); err != nil {
		t.Errorf("--concurrency=0 was refused: %v", err)
	}
	if _, err := runAt(t, dir, 6, "-p", "q", "--plan-only", "--concurrency", "6", "--reports", dir); err != nil {
		t.Errorf("--concurrency 6 at ceiling 6: %v", err)
	}
}

// A plan is input like a flag: one asking for more than the configured
// concurrency is refused, unless a flag under the ceiling replaces it.
func TestPlanConcurrencyAboveTheCeilingIsRefused(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan.json")
	if _, err := runAt(t, dir, 6, "-p", "q", "--plan-only", "--concurrency", "5", "-o", plan, "--reports", dir); err != nil {
		t.Fatal(err)
	}
	_, err := runAt(t, dir, 3, "--plan", plan, "--silent", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "the plan's concurrency 5") {
		t.Fatalf("a plan at 5 under ceiling 3: %v", err)
	}
	if _, err := runAt(t, dir, 3, "--plan", plan, "--concurrency", "2", "--silent", "--reports", dir); err != nil {
		t.Errorf("a flag under the ceiling did not replace the plan's: %v", err)
	}
}

// A replay runs its sub-agents one at a time to see the same evidence twice;
// a concurrency given with it would say otherwise, so it is refused.
func TestConcurrencyIsRefusedWithReplay(t *testing.T) {
	dir := t.TempDir()
	_, err := runAt(t, dir, 3, "--replay", filepath.Join(dir, "x.trace.json"), "--concurrency", "2", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "concurrency") {
		t.Errorf("--concurrency with --replay: %v", err)
	}
}

// The serve page and the terminal's /concurrency take the setting through
// the configured settings: at the defaults a config's 6 was refused and its
// 2 not held.
func TestServeAndSessionHoldConcurrencyToTheConfig(t *testing.T) {
	for _, c := range []struct {
		ceiling int
		value   string
		ok      bool
	}{{2, "2", true}, {2, "3", false}, {6, "6", true}, {6, "7", false}, {6, "0", false}} {
		cfg := config.Config{Concurrency: c.ceiling}
		args, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"concurrency": c.value}}, "reports", cfg)
		if ok := err == nil; ok != c.ok {
			t.Errorf("serve, ceiling %d, %s: err %v", c.ceiling, c.value, err)
		}
		if c.ok && !strings.Contains(strings.Join(args, " "), "--concurrency="+c.value) {
			t.Errorf("serve, ceiling %d, %s: args %q", c.ceiling, c.value, args)
		}
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		if ok := setSetting(cmd, cfg, "concurrency", c.value) == nil; ok != c.ok {
			t.Errorf("/concurrency, ceiling %d, %s: took it = %v", c.ceiling, c.value, ok)
		}
	}
}

// The setting's default (ui.DefaultConcurrency) is what the config gives a
// run with nothing set: apart, the start screen and the page showed the
// configured value as a change from a default it was not.
func TestConfigDefaultConcurrencyIsTheSettingsDefault(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("DEEP_RESEARCH_CONCURRENCY", "")
	os.Unsetenv("DEEP_RESEARCH_CONCURRENCY")
	t.Chdir(t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Concurrency != ui.DefaultConcurrency {
		t.Errorf("config default %d, setting default %d", cfg.Concurrency, ui.DefaultConcurrency)
	}
}

// throttleLog is what a run told its assistant's limits.
type throttleLog struct {
	started []agent.Throttling
	lowered [][2]int
	closed  int
}

// throttleStub is the stub assistant with limits that record their settings.
type throttleStub struct {
	stub
	log *throttleLog
}

func (s throttleStub) Throttle(t agent.Throttling) { s.log.started = append(s.log.started, t) }
func (s throttleStub) LowerLimits(model, search int) {
	s.log.lowered = append(s.log.lowered, [2]int{model, search})
}
func (s throttleStub) CloseLimits() { s.log.closed++ }

// limitsOf runs drsh with args at the configured ceiling and returns what
// it started the assistant's limits with.
func limitsOf(t *testing.T, dir string, ceiling int, args ...string) agent.Throttling {
	t.Helper()
	log := &throttleLog{}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: ceiling,
		Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
	cmd := New(func() (Deps, error) { return Deps{Assistant: always(throttleStub{log: log}), Config: cfg}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append(args, "--silent", "--reports", dir))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	if len(log.started) != 1 {
		t.Fatalf("%v: limits started %d times", args, len(log.started))
	}
	return log.started[0]
}

// What reaches the assistant's limits from each source of the concurrency:
// at the default, model calls keep the fact-check's 8 and searches 3; a
// gentler config, flag or approved plan caps model calls too; a replay runs
// one search at a time and leaves the search limit and its saved entry
// alone. (That a ceiling bounds the calls in flight is the limiter's own
// test, TestModelCeilingBoundsCallsInFlight.)
func TestConcurrencyReachesTheLimits(t *testing.T) {
	run := func(ceiling int, args ...string) agent.Throttling {
		t.Helper()
		return limitsOf(t, t.TempDir(), ceiling, args...)
	}
	for _, c := range []struct {
		name          string
		ceiling       int
		args          []string
		model, search int
	}{
		{"default", 3, []string{"-p", "q"}, 8, 3},
		{"config 6", 6, []string{"-p", "q"}, 8, 6},
		{"config 2", 2, []string{"-p", "q"}, 2, 2},
		{"flag 1", 3, []string{"-p", "q", "--concurrency", "1"}, 1, 1},
	} {
		got := run(c.ceiling, c.args...)
		if got.ModelCeiling != c.model || got.SearchCeiling != c.search || got.NoSearch {
			t.Errorf("%s: model %d, search %d, no search %v; want %d and %d", c.name, got.ModelCeiling, got.SearchCeiling, got.NoSearch, c.model, c.search)
		}
		if got.ModelTop != ui.ModelCeiling(c.ceiling) || got.SearchTop != c.ceiling {
			t.Errorf("%s: tops %d/%d, want the configured value's", c.name, got.ModelTop, got.SearchTop)
		}
	}

}

// An approved plan's concurrency reaches the limits, and a replay leaves the
// search limit and its saved entry alone while running one search at a time.
func TestPlanAndReplayConcurrencyReachTheLimits(t *testing.T) {
	dir := t.TempDir()
	if _, err := runAt(t, dir, 3, "-p", "q", "--plan-only", "--concurrency", "2", "-o", filepath.Join(dir, "plan.json"), "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if got := limitsOf(t, t.TempDir(), 3, "--plan", filepath.Join(dir, "plan.json")); got.ModelCeiling != 2 || got.SearchCeiling != 2 {
		t.Errorf("an approved plan at 2: model %d, search %d; want 2 and 2", got.ModelCeiling, got.SearchCeiling)
	}

	traced := t.TempDir()
	if got := limitsOf(t, traced, 3, "-p", "q", "--trace", "--mode", "quick"); got.NoSearch {
		t.Fatal("a traced run left its search limit off")
	}
	traces, _ := filepath.Glob(filepath.Join(traced, "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces %v", traces)
	}
	if got := limitsOf(t, t.TempDir(), 3, "--replay", traces[0]); !got.NoSearch || got.SearchCeiling != 1 || got.ModelCeiling != 8 {
		t.Errorf("replay: no search %v, search %d, model %d; want the search limit left alone, 1 and 8", got.NoSearch, got.SearchCeiling, got.ModelCeiling)
	}
}

// throttledFailingSummary is the throttle stub whose report call fails.
type throttledFailingSummary struct{ throttleStub }

func (throttledFailingSummary) Summarize(context.Context, string) (*agent.Summary, error) {
	return nil, errors.New("provider down")
}

// Only a run that finished settles its saved limits: closed after a failed
// run, a saved limit of 7 was raised or removed by a run that never got
// an answer.
func TestOnlyACleanRunSettlesItsLimits(t *testing.T) {
	run := func(a agent.Assistant) error {
		dir := t.TempDir()
		cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Concurrency: 3, Config: agent.Config{ModelCallTimeout: time.Second}}
		cmd := New(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir})
		return cmd.Execute()
	}
	ok := &throttleLog{}
	if err := run(throttleStub{log: ok}); err != nil || ok.closed != 1 {
		t.Errorf("a clean run: %v, limits settled %d times; want once", err, ok.closed)
	}
	bad := &throttleLog{}
	if err := run(throttledFailingSummary{throttleStub{log: bad}}); err == nil || bad.closed != 0 {
		t.Errorf("a failed run: %v, limits settled %d times; want an error and none", err, bad.closed)
	}
}

// An instant plan saved before plans carried a concurrency opens its limits
// at 1. Read as the configured 3, they opened at 3 searches and 8 model
// calls, and everything before the final plan lowered them (a --domains
// check of its sites) ran under those; the limits open before ui.Run.
func TestLegacyInstantPlanOpensItsLimitsAtOne(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	legacy := `{"question":"q","instant":true,"depth":{"key":"instant"},"sub_topics":[{"id":"1","name":"q","query":"q"}]}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got := limitsOf(t, dir, 3, "--plan", path)
	if got.SearchCeiling != 1 || got.ModelCeiling != 1 {
		t.Errorf("a legacy instant plan opened its limits at search %d, model %d; want 1 and 1", got.SearchCeiling, got.ModelCeiling)
	}
}

// An instant plan carrying a higher concurrency (a serve brief switched to
// instant kept its 3) still opens its limits at 1, the limits its domains
// are then checked under, and so does one handed a --concurrency within the
// ceiling. (This harness has no web search to check domains with.)
func TestInstantPlanOpensItsLimitsAtOneWhateverItCarries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	plan := `{"question":"q","instant":true,"concurrency":3,"depth":{"key":"instant"},"sub_topics":[{"id":"1","name":"q","query":"q"}]}`
	if err := os.WriteFile(path, []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--plan", path}, {"--plan", path, "--concurrency", "3"}} {
		got := limitsOf(t, dir, 3, args...)
		if got.SearchCeiling != 1 || got.ModelCeiling != 1 {
			t.Errorf("%v: an instant plan at 3 opened its limits at search %d, model %d; want 1 and 1", args, got.SearchCeiling, got.ModelCeiling)
		}
	}
}

// The stages a run measured reach both of its files as they were recorded:
// the .json beside the report and the trace.
func TestStagesReachTheRunJSONAndTheTrace(t *testing.T) {
	dir := t.TempDir()
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--trace", "--silent", "--mode", "quick", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	var run, trace struct {
		Stages []agent.StageStats `json:"stages"`
	}
	read := func(pattern string, into any) {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(dir, pattern))
		var kept []string
		for _, f := range files {
			if !strings.HasSuffix(f, ".trace.json") || pattern == "*.trace.json" {
				kept = append(kept, f)
			}
		}
		if len(kept) != 1 {
			t.Fatalf("%s: %v", pattern, files)
		}
		b, err := os.ReadFile(kept[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, into); err != nil {
			t.Fatal(err)
		}
	}
	read("*.json", &run)
	read("*.trace.json", &trace)
	if len(run.Stages) == 0 || !reflect.DeepEqual(run.Stages, trace.Stages) {
		t.Errorf("run .json stages %+v, trace stages %+v; want the same, and some", run.Stages, trace.Stages)
	}
}
