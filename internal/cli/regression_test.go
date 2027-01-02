package cli

// Regression suite. Every test here pins behaviour that a shipped bug once
// got wrong and names the failure it prevents, so a reader can tell settled
// ground from work in progress. The file was called pending_test.go, which
// read as unfinished work.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/setup"
	"github.com/juanhuttemann/deep-research/internal/store"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
	"github.com/spf13/cobra"
)

func TestHistoryPreservesResearchAndVerification(t *testing.T) {
	// Decode through the public JSON shape so this covers the CLI/store
	// boundary as well as the on-disk record.
	input := `{"question":"q","tokens":321,"findings":[{"title":"Fetched","status":"ok"},{"title":"Snippet","status":"degraded"},{"title":"Unknown","status":"unverified"}],"analysis":{"answer":"answer","topics":[{"name":"topic"}],"gaps":["gap"],"follow_up":["next query"]},"fact_check":{"verified":[{"claim":"checked","verified":true,"evidence":"source"}],"unverified":["unknown"],"contradictions":[{"claim":"conflict","sources":["a","b"]}]},"summary":{"report":"report","executive_summary":"summary","confidence":"low"}}`
	var result agent.ResearchResult
	if err := json.Unmarshal([]byte(input), &result); err != nil {
		t.Fatal(err)
	}
	d := Deps{Config: config.Config{DataFile: filepath.Join(t.TempDir(), "runs.jsonl")}}
	if err := saveRun(d, &result, "", ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(d.Config.DataFile)
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal([]byte(input), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"tokens", "findings", "analysis", "fact_check", "summary"} {
		if !jsonContains(got[key], want[key]) {
			t.Errorf("history lost %s: got %#v, want %#v", key, got[key], want[key])
		}
	}
	cmd := New(func() (Deps, error) { return d, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Fetched: 1/3", "Tokens: 321"} {
		if !strings.Contains(out.String(), text) {
			t.Errorf("list missing %q: %s", text, &out)
		}
	}
}

func jsonContains(got, want any) bool {
	switch want := want.(type) {
	case map[string]any:
		m, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range want {
			if !jsonContains(m[key], value) {
				return false
			}
		}
		return true
	case []any:
		a, ok := got.([]any)
		if !ok || len(a) != len(want) {
			return false
		}
		for i, value := range want {
			if !jsonContains(a[i], value) {
				return false
			}
		}
		return true
	default:
		return got == want
	}
}

// `list` is the only view onto the run history, so a record it cannot read is
// a run that has silently disappeared. It must say so, on stderr, while still
// listing everything that did survive.
func TestListWarnsAboutUnreadableHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	good := `{"id":"kept","question":"a readable question","summary":{"confidence":"high"}}`
	torn := `{"id":"lost","question":"killed mid-w`
	if err := os.WriteFile(path, []byte(good+"\n"+torn), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return Deps{Config: config.Config{DataFile: path}}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "a readable question") {
		t.Errorf("readable run missing from list: %s", &out)
	}
	if !strings.Contains(errOut.String(), "1 unreadable record") {
		t.Errorf("history silently under-reported; stderr said: %q", errOut.String())
	}
}

// -o wrote Summary.Report while the .md artifact for the same run held the
// full MarkdownReport, so one run produced two different documents and the
// flagged one silently dropped the title, the confidence line and every
// citation.
func TestOutputFileHoldsTheSameReportAsTheArtifact(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "report.md")
	deps := Deps{
		Assistant: always(stub{}),
		Config: config.Config{DataFile: filepath.Join(dir, "runs.jsonl"),
			Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "why is the sky blue", "--silent", "--reports", dir, "-o", out})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("run: %v", err)
	}
	written, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read -o file: %v", err)
	}
	artifacts, err := filepath.Glob(filepath.Join(dir, "*", "*.md"))
	if err != nil || len(artifacts) == 0 {
		t.Fatalf("no .md artifact written: %v", err)
	}
	artifact, err := os.ReadFile(artifacts[0])
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	if string(written) != string(artifact) {
		t.Errorf("-o wrote a different document from the .md artifact:\n--- -o ---\n%s\n--- artifact ---\n%s",
			written, artifact)
	}
	if !strings.Contains(string(written), "# why is the sky blue") {
		t.Errorf("-o output lost the report title:\n%s", written)
	}
}

// Both flags write to stdout. Together, the report was rendered into the
// middle of the event stream, so the machine-readable output did not parse;
// the combination is rejected rather than guessed at.
func TestSilentAndJSONLAreMutuallyExclusive(t *testing.T) {
	deps := Deps{
		Assistant: always(stub{}),
		Config: config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"),
			Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--jsonl", "--reports", t.TempDir()})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("--silent --jsonl was accepted")
	}
	if !strings.Contains(err.Error(), "silent") || !strings.Contains(err.Error(), "jsonl") {
		t.Errorf("error should name both flags: %v", err)
	}
	var event ui.Event
	if decodeErr := json.Unmarshal(out.Bytes(), &event); decodeErr != nil {
		t.Fatalf("expected exactly one JSON event, got %q: %v", out.String(), decodeErr)
	}
	if event.Type != "done" || event.Status != "failed" || event.Detail != err.Error() {
		t.Errorf("expected failed done event with flag error, got %+v", event)
	}
}

// `-p ""` planned nothing and still spent three model calls, wrote three
// artifacts and a history record about nothing.
func TestEmptyQuestionIsRejected(t *testing.T) {
	dir := t.TempDir()
	deps := Deps{
		Assistant: func() (agent.Assistant, error) {
			t.Error("assistant built for an empty question")
			return stub{}, nil
		},
		Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	for _, q := range []string{"", "   \t"} {
		cmd := New(func() (Deps, error) { return deps, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"-p", q, "--silent", "--reports", dir})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("-p %q: err = %v, want an empty-question error", q, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a rejected run wrote files: %v", entries)
	}
}

// failingSummary is the stub assistant with a summarizer that errors.
type failingSummary struct{ agent.Assistant }

func (failingSummary) Summarize(context.Context, string) (*agent.Summary, error) {
	return nil, errors.New("provider 500")
}

// A run whose report call failed is saved and exported from what it gathered,
// but the exit status still says it did not finish.
func TestIncompleteRunIsSavedAndFails(t *testing.T) {
	dir := t.TempDir()
	history := filepath.Join(dir, "r.jsonl")
	deps := Deps{
		Assistant: always(failingSummary{stub{}}),
		Config: config.Config{DataFile: history,
			Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"-p", "q", "--silent", "--reports", dir})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "provider 500") {
		t.Errorf("err = %v, want the incomplete-run error", err)
	}
	if _, statErr := os.Stat(history); statErr != nil {
		t.Errorf("incomplete run was not saved to history: %v", statErr)
	}
	// It keeps its checkpoint, and says how to resume it: the reader re-ran
	// the whole question, paying again for every search that had worked.
	cps, _ := filepath.Glob(filepath.Join(dir, "*.partial.json"))
	if len(cps) != 1 || err == nil || !strings.Contains(err.Error(), "drsh --resume "+cps[0]) {
		t.Errorf("checkpoints %v; err = %v, want the resume command naming it", cps, err)
	}
	if mds, _ := filepath.Glob(filepath.Join(dir, "*", "*.md")); len(mds) != 1 {
		t.Errorf("incomplete run wrote %d .md artifacts, want 1", len(mds))
	}
}

// doctor names what is wrong and exits non-zero, so a run that produced
// nothing useful can be traced to its cause.
func TestDoctorReportsProblemsAndBudget(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIModel: "m", ModelCallTimeout: time.Second}}}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"doctor"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "1 problem") {
		t.Errorf("err = %v, want one problem (the missing key)", err)
	}
	for _, want := range []string{"config", "embedded defaults", "✗ model", "openrouter.ai/keys", "✓ search", "budget", "35 in quick", "53 in deep"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out.String())
		}
	}
}

// init --docker wrote its files into whatever folder it ran in and wrote
// SEARXNG_URL into .env, which silently overrode later `drsh setup search`
// changes in config.yaml. It sets up in the config dir and writes local
// SearXNG to config.yaml, leaving one command to run.
func TestInitDockerSaysWhatToRun(t *testing.T) {
	cwd, cfgDir := t.TempDir(), t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	for _, k := range []string{"SEARXNG_URL", "DEEP_RESEARCH_SEARXNG_URL", "DEEP_RESEARCH_SEARCH_ENGINE"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	t.Chdir(cwd)
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"init", "--docker"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"docker compose -f " + filepath.Join(cfgDir, "docker-compose.yml") + " up -d",
		filepath.Join(cfgDir, "config.yaml") + ": search_engine=searxng, searxng_url=http://localhost:8888",
		"built-in HTML and PDF reader",
		"JS-rendered pages or complex PDFs",
		"docs/services.md",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("init --docker output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "For full page text add Firecrawl") {
		t.Errorf("init --docker still prints stale Firecrawl hint:\n%s", out.String())
	}
	if composeBytes, err := os.ReadFile(filepath.Join(cfgDir, "docker-compose.yml")); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(composeBytes), "built-in HTML and PDF reader") || !strings.Contains(string(composeBytes), "JS-rendered pages and complex PDFs") {
		t.Errorf("docker-compose.yml header comment is stale:\n%s", composeBytes)
	}
	if envBytes, err := os.ReadFile(filepath.Join(cfgDir, ".env")); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(envBytes), "\nSEARXNG_URL=") || strings.HasPrefix(string(envBytes), "SEARXNG_URL=") {
		t.Errorf("init --docker wrote uncommented SEARXNG_URL to .env:\n%s", envBytes)
	}
	if entries, _ := os.ReadDir(cwd); len(entries) > 0 {
		t.Errorf("init --docker wrote into the folder it ran in: %v", entries)
	}
}

// init --docker followed by `drsh setup search` must switch cleanly because
// both write to config.yaml and neither leaves SEARXNG_URL in .env.
func TestInitDockerThenSetupSearchSwitchesCleanly(t *testing.T) {
	_, searxng := setupEnv(t)
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var initOut bytes.Buffer
	cmd.SetOut(&initOut)
	cmd.SetArgs([]string{"init", "--docker"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --docker: %v", err)
	}
	for _, wantURL := range []string{"auto", searxng} {
		out, err := runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", wantURL, "--no-check")
		if err != nil {
			t.Fatalf("setup search --url %s: %v\n%s", wantURL, err, out)
		}
		if strings.Contains(out, "The environment overrides") {
			t.Errorf("unexpected env override warning after init --docker:\n%s", out)
		}
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SearchEngine != "searxng" || cfg.SearXNGURL != wantURL {
			t.Errorf("loaded search = %q %q, want searxng %q", cfg.SearchEngine, cfg.SearXNGURL, wantURL)
		}
	}
}

// A second init --docker said config.yaml "already configures search; left
// as it is" about the local SearXNG settings the first run wrote, which read
// as if another choice were in the way. It now says the file already points
// at the local SearXNG, keeps the old message for another choice, and still
// warns when the environment overrides the local SearXNG.
func TestInitDockerRerunNamesLocalSearXNG(t *testing.T) {
	cases := []struct {
		name, config, env, want, notWant string
	}{
		{"local", "search_engine: \"searxng\"\nsearxng_url: \"http://localhost:8888/\"\n", "",
			"already points at the local SearXNG", "already configures search"},
		{"local, engine unset", "searxng_url: \"http://localhost:8888\"\n", "",
			"already points at the local SearXNG", "already configures search"},
		{"local, overridden", "search_engine: \"searxng\"\nsearxng_url: \"http://localhost:8888\"\n",
			"SEARXNG_URL=http://override.example:8888\n", "SEARXNG_URL=http://override.example:8888", "already configures search"},
		{"other url", "search_engine: \"searxng\"\nsearxng_url: \"http://searx.example:8080\"\n", "",
			"already configures search; left as it is", "already points at the local SearXNG"},
		{"other engine", "search_engine: \"exa\"\n", "",
			"already configures search; left as it is", "already points at the local SearXNG"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgDir, _ := setupEnv(t)
			cfgPath := filepath.Join(cfgDir, "config.yaml")
			if err := os.WriteFile(cfgPath, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cfgDir, ".env"), []byte(tc.env), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"init", "--docker"})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("init --docker: %v", err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("init --docker output lacks %q:\n%s", tc.want, out.String())
			}
			if strings.Contains(out.String(), tc.notWant) {
				t.Errorf("init --docker output has %q:\n%s", tc.notWant, out.String())
			}
			if b, err := os.ReadFile(cfgPath); err != nil || string(b) != tc.config {
				t.Errorf("init --docker changed config.yaml (err %v):\n%s", err, b)
			}
		})
	}
}

// init --docker writes local SearXNG to config.yaml and warns when an active
// .env variable overrides it, naming the exact .env file.
func TestInitDockerWarnsOnDotEnvOverride(t *testing.T) {
	cfgDir, _ := setupEnv(t)
	envPath := filepath.Join(cfgDir, ".env")
	if err := os.WriteFile(envPath, []byte("SEARXNG_URL=http://override.example:8888\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"init", "--docker"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --docker: %v", err)
	}
	for _, want := range []string{"The environment overrides part of this", "SEARXNG_URL=http://override.example:8888", envPath, "remove that line"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("init --docker output lacks %q:\n%s", want, out.String())
		}
	}
}

// init --docker said nothing about a .env no run can load, and the next command
// stopped on it. It warns, whatever search is configured, and still succeeds.
func TestInitDockerWarnsOnUnreadableDotEnv(t *testing.T) {
	quote := "SEARXNG_URL=\"http://secret.example:8888\n"
	for name, c := range map[string]struct{ env, cfg string }{
		"local":           {quote, ""},
		"other engine":    {quote, "search_engine: \"exa\"\n"},
		"no = or newline": {"OPENAI_API_KEY secret.example", ""},
		"no name":         {" =secret.example\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			cfgDir, _ := setupEnv(t)
			envPath := filepath.Join(cfgDir, ".env")
			if err := os.WriteFile(envPath, []byte(c.env), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.cfg != "" {
				if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(c.cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"init", "--docker"})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("init --docker: %v", err)
			}
			for _, want := range []string{"Warning: load " + envPath + ": not valid", "not checked for overrides", "runs will stop until the file is fixed", "docker compose -f "} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("init --docker output lacks %q:\n%s", want, out.String())
				}
			}
			for _, f := range []string{"docker-compose.yml", filepath.Join("searxng", "settings.yml")} {
				if _, err := os.Stat(filepath.Join(cfgDir, f)); err != nil {
					t.Errorf("init --docker did not write %s: %v", f, err)
				}
			}
			if strings.Contains(out.String(), "secret.example") {
				t.Errorf("init --docker quotes the .env:\n%s", out.String())
			}
		})
	}
}

// A --jsonl caller had no line saying the run was over or where its report
// was: the report event came before the files were written and named none,
// and a fatal error reached only stderr. Every run now ends on one done line.
func TestJSONLEndsOnDone(t *testing.T) {
	dir := t.TempDir()
	deps := Deps{
		Assistant: always(stub{}),
		Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
			Config: agent.Config{ModelCallTimeout: time.Second}},
	}
	cases := []struct {
		name, question, status, detail string
		files                          int
	}{
		{"complete", "q", "complete", "", 3},
		{"failed", "  ", "failed", "empty", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := New(func() (Deps, error) { return deps, nil })
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetIn(strings.NewReader(""))
			cmd.SetArgs([]string{"-p", tc.question, "--jsonl", "--reports", t.TempDir()})
			err := cmd.Execute()
			if (err != nil) != (tc.status != "complete") {
				t.Errorf("err = %v for a %s run", err, tc.status)
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			var done struct {
				Type, Status, Detail string
				Artifacts            []string
			}
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &done); err != nil {
				t.Fatalf("last line is not an event: %q", lines[len(lines)-1])
			}
			if done.Type != "done" || done.Status != tc.status || !strings.Contains(done.Detail, tc.detail) {
				t.Errorf("last event = %+v, want done/%s mentioning %q", done, tc.status, tc.detail)
			}
			if len(done.Artifacts) != tc.files {
				t.Errorf("artifacts = %v, want %d", done.Artifacts, tc.files)
			}
			for _, p := range done.Artifacts {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("done names a file that is not there: %v", err)
				}
			}
		})
	}
}

// init printed "wrote 3 file(s) to <config dir>:" above a list that included
// the .env, which it wrote to the working directory, so the reader was sent
// looking for it in the wrong place. Both now go to the config dir, which is
// the only place a run reads them, and nothing is written where init ran.
func TestInitSaysWhereTheEnvWent(t *testing.T) {
	cfgDir, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	t.Chdir(cwd)
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"init"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Join(cfgDir, "config.yaml"), filepath.Join(cfgDir, ".env")} {
		if !strings.Contains(out.String(), "  - "+want+"\n") {
			t.Errorf("init output does not list %s:\n%s", want, out.String())
		}
	}
	if entries, _ := os.ReadDir(cwd); len(entries) > 0 {
		t.Errorf("init wrote into the folder it ran in: %v", entries)
	}
}

// A missing Exa key failed the run under "Pick a provider and store its key:
// drsh login", sending the reader to fix a model key that worked.
func TestSearchSettingErrorHasNoLoginHint(t *testing.T) {
	d := Deps{Assistant: func() (agent.Assistant, error) {
		return agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: "http://127.0.0.1:1", SearchEngine: "exa"})
	}}
	_, err := pickAssistant(d)
	if err == nil || !strings.Contains(err.Error(), "EXA_API_KEY") || strings.Contains(err.Error(), "drsh login") {
		t.Errorf("error = %v", err)
	}
}

// A checkpoint's domain list went straight to the search on --resume, while
// --plan parsed the same list: "localhost" was searched, and "GO.DEV" matched
// no result, so the run found nothing and said nothing. A resumed list is
// held to the rule a typed one is.
func TestResumedDomainListIsParsedLikeATypedOne(t *testing.T) {
	resume := func(domain string) ([]string, error) {
		dir := t.TempDir()
		cp := filepath.Join(dir, "q.abc.partial.json")
		b, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Plan: []agent.SubTopic{{ID: "1", Name: "A"}}, Domains: []string{domain}})
		if err := os.WriteFile(cp, b, 0o644); err != nil {
			t.Fatal(err)
		}
		var scoped []string
		_, err := runCLI(t, dir, scopingStub{scoped: &scoped}, "--resume", cp, "--silent", "--reports", dir)
		return scoped, err
	}
	if scoped, err := resume("localhost"); err == nil || scoped != nil {
		t.Errorf("checkpoint with localhost: err=%v scoped=%v, want refused before any search", err, scoped)
	}
	if scoped, err := resume("GO.DEV"); err != nil || !slices.Equal(scoped, []string{"go.dev"}) {
		t.Errorf("checkpoint with GO.DEV: err=%v scoped=%v, want it normalised to go.dev", err, scoped)
	}
}

// doctor printed what broke and stopped; the next step now follows a failed
// line, and a doctor that passes says the run is ready.
func TestDoctorSaysWhatToDoNext(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIModel: "m", ModelCallTimeout: time.Second}}}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"doctor"})
	_ = cmd.Execute()
	if strings.Contains(out.String(), "ready to run") {
		t.Errorf("a doctor with a problem said ready:\n%s", out.String())
	}
	if got := configSource(); !strings.Contains(got, "drsh init") {
		t.Errorf("no config found, and no word on how to make one: %q", got)
	}
}

// The budget read "quick 7, standard 7, deep 7", which looked like a bug, so
// what is the same in every mode is said once. It then said "at most 15" to a
// run that could take 17, and nothing of the requests failed searches add.
func TestCallBudget(t *testing.T) {
	const more = "; retries, report images and more sub-topics add to it"
	for webSearch, want := range map[bool]string{
		true: "model requests per run: at most 17 in quick, 17 in standard and 19 in deep, plus 1 per failed search (up to 9, 11 and 17); " +
			"1 in instant, 2 if its search fails" + more,
		false: "model requests per run: at most 35 in quick, 39 in standard and 53 in deep" + more + "; instant needs web search",
	} {
		if got := callBudget(webSearch, ui.MaxRunCalls, resolvesAt(config.Config{})); got != want {
			t.Errorf("callBudget(%v) = %q\nwant %q", webSearch, got, want)
		}
	}
}

// followUpCounter counts the follow-up calls a run makes.
type followUpCounter struct {
	stub
	calls *int
}

func (f followUpCounter) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	*f.calls++
	return nil, nil
}

// --no-follow-ups skips the round's call, and a resumed run keeps the
// setting of the run it continues rather than asking for a round that run
// never made.
func TestNoFollowUpsReachesTheRunAndItsResume(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	if _, err := runCLI(t, dir, followUpCounter{calls: &calls}, "-p", "q", "--silent", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("default run made %d follow-up calls, want 1", calls)
	}
	calls = 0
	if _, err := runCLI(t, dir, followUpCounter{calls: &calls}, "-p", "q", "--silent", "--reports", dir, "--no-follow-ups"); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "q.abc.partial.json")
	b, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Plan: []agent.SubTopic{{ID: "1", Name: "A"}}, NoFollowUps: true})
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, followUpCounter{calls: &calls}, "--resume", cp, "--silent", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("%d follow-up calls with the round off, want none", calls)
	}
}

// The conflict setting reaches the plan from the flag over the config, is
// checked before any call, and a resumed run keeps the one it was planned with.
func TestResolveConflictsReachesThePlan(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ flag, want string }{{"on", `"resolve_conflicts": "on"`}, {"off", `"resolve_conflicts": "off"`}, {"auto", ""}} {
		out, err := runCLI(t, dir, stub{}, "-p", "q", "--plan-only", "--reports", dir, "--resolve-conflicts", tc.flag)
		if err != nil || !strings.Contains(out, tc.want) || (tc.want == "" && strings.Contains(out, "resolve_conflicts")) {
			t.Errorf("%s: %v\n%s", tc.flag, err, out)
		}
	}
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--silent", "--reports", dir, "--resolve-conflicts", "maybe"); err == nil || !strings.Contains(err.Error(), "--resolve-conflicts") {
		t.Errorf("err = %v, want the flag named", err)
	}
	cp := filepath.Join(dir, "q.abc.partial.json")
	b, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Plan: []agent.SubTopic{{ID: "1", Name: "A"}}, ResolveConflicts: "on"})
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, stub{}, "--resume", cp, "--silent", "--trace", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces = %q", traces)
	}
	if tr, err := replay.Load(traces[0]); err != nil || tr.ResolveConflicts != "on" {
		t.Errorf("resumed with %q, %v", tr.ResolveConflicts, err)
	}
}

// --academic reaches the plan, a bad one is refused by name, and a resume runs
// with the setting its checkpoint was planned with.
func TestAcademicReachesThePlan(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ flag, want string }{{"on", `"academic": "on"`}, {"off", `"academic": "off"`}, {"auto", ""}} {
		out, err := runCLI(t, dir, stub{}, "-p", "q", "--plan-only", "--reports", dir, "--academic", tc.flag)
		if err != nil || !strings.Contains(out, tc.want) || (tc.want == "" && strings.Contains(out, "academic")) {
			t.Errorf("%s: %v\n%s", tc.flag, err, out)
		}
	}
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--silent", "--reports", dir, "--academic", "maybe"); err == nil || !strings.Contains(err.Error(), "--academic") {
		t.Errorf("err = %v, want the flag named", err)
	}
	cp := filepath.Join(dir, "q.abc.partial.json")
	b, _ := json.Marshal(replay.Trace{Version: 1, Question: "q", Mode: "quick", Plan: []agent.SubTopic{{ID: "1", Name: "A", Papers: true}}, Academic: "on"})
	if err := os.WriteFile(cp, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, dir, stub{}, "--resume", cp, "--silent", "--trace", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	traces, _ := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if len(traces) != 1 {
		t.Fatalf("traces = %q", traces)
	}
	if tr, err := replay.Load(traces[0]); err != nil || tr.Academic != "on" || !tr.Plan[0].Papers {
		t.Errorf("resumed with %q, %+v, %v", tr.Academic, tr.Plan, err)
	}
}

// recalledPage is a run whose model names a page on arXiv, which is read.
type recalledPage struct{ stub }

func (recalledPage) ResearchDetail(context.Context, string, []string) (*agent.ResearchDetail, error) {
	const url = "https://arxiv.org/abs/2401.01234"
	return &agent.ResearchDetail{Findings: []agent.Finding{{Title: "Moss", URL: url, Content: "Glowmoss glows.", Status: "ok", Reader: "direct/3"}},
		Signals: []agent.SourceSignal{{URL: url, Domain: "arxiv.org", Status: "ok"}}}, nil
}

// A page is no paper with web search off, nor on auto with a search engine of
// the user's own, though the plan, made for another, marks a topic. A replay
// does as its run did, whatever engine is set now.
func TestPapersFollowTheEngineAndAReplayItsRun(t *testing.T) {
	const own, public = "https://search.example", "auto"
	for _, tc := range []struct {
		name, engine, url, academic string
		papers                      bool
		replayURL                   string
	}{
		{"search off", "off", own, "on", false, public},
		{"own engine, auto", "searxng", own, "", false, public},
		{"own engine, on", "searxng", own, "on", true, own},
		{"public engine, auto", "searxng", public, "", true, own},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			run := func(engine, url string, args ...string) {
				t.Helper()
				cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{SearchEngine: engine, SearXNGURL: url, ModelCallTimeout: time.Second}}
				cmd := New(func() (Deps, error) { return Deps{Assistant: always(recalledPage{}), Config: cfg}, nil })
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				cmd.SetArgs(append(args, "--silent", "--reports", dir))
				if err := cmd.Execute(); err != nil {
					t.Fatal(err)
				}
			}
			find := func(pattern string) string {
				t.Helper()
				files, _ := filepath.Glob(filepath.Join(dir, pattern))
				files = slices.DeleteFunc(files, func(f string) bool {
					return strings.Count(filepath.Base(f), ".") > 1 != strings.Contains(pattern, ".trace.")
				})
				if len(files) != 1 {
					t.Fatalf("%s: %q", pattern, files)
				}
				return files[0]
			}
			b, _ := json.Marshal(ui.Plan{Question: "q", Academic: tc.academic, SubTopics: []ui.SubTopic{{ID: "1", Name: "A", Papers: true}}})
			plan := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(plan, b, 0o644); err != nil {
				t.Fatal(err)
			}
			run(tc.engine, tc.url, "--plan", plan, "--trace")
			run("searxng", tc.replayURL, "--replay", find("q*/*.trace.json"))
			for _, pattern := range []string{"q*/*.json", "replay/*.json"} {
				b, err := os.ReadFile(find(pattern))
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(string(b), `"arxiv_id"`); got != tc.papers {
					t.Errorf("%s: paper %v", pattern, got)
				}
			}
		})
	}
}

// --topics above the bound is refused before any model call, as a
// misspelt --mode is, rather than quietly cut to the bound.
func TestTooManyTopicsIsRejected(t *testing.T) {
	_, err := runCLI(t, t.TempDir(), stub{}, "-p", "q", "--silent", "--topics", "40")
	if err == nil || !strings.Contains(err.Error(), "40") {
		t.Fatalf("err = %v, want --topics 40 refused", err)
	}
}

// Each page setting reaches its run as the flag the terminal's /command
// sets, through one mapping: auto and on included, so a choice on the page
// wins over the config file, and a value no setting offers is refused.
func TestWebArgsMapSettingsToFlags(t *testing.T) {
	args, _, err := webArgs(web.Request{Question: "q", PlanOnly: true, Settings: map[string]string{
		"mode": "deep", "topics": "2", "sources": "0", "follow-ups": "on",
	}}, "reports", config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--mode=deep", "--topics=2", "--sources=0", "--no-follow-ups=false"} {
		if !slices.Contains(args, want) {
			t.Errorf("args = %v, want %s", args, want)
		}
	}
	// A configured budget the page shows as its value is launched as it is.
	if args, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"sources": "7"}}, "reports", config.Config{}); err != nil || !slices.Contains(args, "--sources=7") {
		t.Errorf("sources 7: args %v, err %v", args, err)
	}
	for _, bad := range []map[string]string{{"topics": "40"}, {"colour": "red"}} {
		if _, _, err := webArgs(web.Request{Question: "q", Settings: bad}, "reports", config.Config{}); err == nil {
			t.Errorf("settings %v were accepted", bad)
		}
	}
}

// Every setting the start screen, the brief and the page offer becomes a
// flag the command defines: a setting with no flag behind it would be a
// control that does nothing.
func TestEverySettingIsAFlag(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	for _, s := range ui.Settings(ui.RunSettings{}) {
		for _, o := range s.Opts {
			name, val, err := s.Flag(o.Value)
			if err != nil {
				t.Fatalf("%s %s: %v", s.Key, o.Value, err)
			}
			if f := cmd.Flags().Lookup(name); f == nil {
				t.Errorf("%s maps to --%s, which the command does not define", s.Key, name)
			} else if err := f.Value.Set(val); err != nil {
				t.Errorf("--%s=%s does not parse: %v", name, val, err)
			}
		}
	}
}

// The page opens on the settings a run started now would take: the config
// file's, not the built-in defaults.
func TestWebInfoServesTheConfiguredSettings(t *testing.T) {
	cfg := config.Config{SubTopics: 3, NoFollowUps: true}
	got, err := webInfo(func() (Deps, error) { return Deps{Config: cfg}, nil })()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var info struct {
		Settings []ui.Setting `json:"settings"`
	}
	_ = json.Unmarshal(b, &info)
	for key, want := range map[string]string{"topics": "3", "follow-ups": "off", "mode": "standard"} {
		if s, ok := ui.SettingFor(info.Settings, key); !ok || s.Value != want {
			t.Errorf("%s = %+v, want %s", key, s, want)
		}
	}
}

// The page's review edit runs the same ApplyToPlan the brief's keys run,
// on the plan as --plan reads it.
func TestWebPlanAppliesTheReviewSetting(t *testing.T) {
	raw := json.RawMessage(`{"question":"q","depth":{"key":"quick"},"pinned_per_topic":9,"sub_topics":[{"name":"a"},{"name":"b"}]}`)
	got, err := webPlan(context.Background(), nil, raw, "mode", "deep")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var p struct {
		Depth    struct{ Key string } `json:"depth"`
		Pinned   int                  `json:"pinned_per_topic"`
		PerTopic int                  `json:"per_topic"`
		Settings []ui.Setting         `json:"settings"`
	}
	_ = json.Unmarshal(b, &p)
	if p.Depth.Key != "deep" || p.Pinned != 0 || p.PerTopic != 5 {
		t.Errorf("plan after deep = %+v, want deep, unpinned, 5 per sub-agent", p)
	}
	if s, ok := ui.SettingFor(p.Settings, "mode"); !ok || s.Value != "deep" {
		t.Errorf("review settings = %+v, want mode at deep", p.Settings)
	}
	if _, err := webPlan(context.Background(), nil, raw, "topics", "2"); err == nil {
		t.Error("a start-only setting was applied to a plan on review")
	}
}

// /mode deep on the start screen sets the flag every later run of the
// session takes, through the mapping the page uses; /mode alone is the
// picker, and a typed value can be the choice's label.
func TestStartScreenSettingCommandSetsItsFlag(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	s := &session{cmd: cmd}
	for _, line := range []string{"/mode deep", "/topics 2", "/follow-ups off", "/sources auto"} {
		if !s.isSetting(line) {
			t.Fatalf("%q is not taken for a setting", line)
		}
		s.chooseSetting(line)
	}
	rs := runSettings(cmd, Deps{Config: config.Config{SubTopics: 5}})
	if rs.Mode != "deep" || rs.SubTopics != 2 || !rs.NoFollowUps || rs.Sources != 0 {
		t.Errorf("settings after the commands = %+v", rs)
	}
	if s.isSetting("/resume") || s.isSetting("deep") {
		t.Error("a non-setting line was taken for a setting")
	}
}

// A replay writes its report again, live, so it takes the report flags: each
// one replaces only its own field of the recorded shape, and a trace's
// misspelt format is refused as a plan file's is. A plan or a checkpoint
// carries its shape, so the flags are refused beside them.
func TestReplayTakesTheReportFlagsOverTheTrace(t *testing.T) {
	tr := &replay.Trace{Question: "q", Plan: []agent.SubTopic{{Name: "a"}}, Report: agent.ReportSpec{Format: "brief", Tables: "none"}}
	for _, tc := range []struct {
		flags []string
		want  agent.ReportSpec
	}{
		{nil, agent.ReportSpec{Format: "brief", Tables: "none"}},
		{[]string{"--words=700"}, agent.ReportSpec{Format: "brief", Words: 700, Tables: "none"}},
		{[]string{"--format=standard", "--tables=auto"}, agent.ReportSpec{}},
	} {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		if err := cmd.ParseFlags(append([]string{"--replay=x"}, tc.flags...)); err != nil {
			t.Fatal(err)
		}
		plan, _, err := givenPlan(cmd, Deps{}, tr, "")
		if err != nil || plan.Report != tc.want {
			t.Errorf("%v: report %+v, %v; want %+v", tc.flags, plan, err, tc.want)
		}
	}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	bad := *tr
	bad.Report.Format = "breif"
	if _, _, err := givenPlan(cmd, Deps{}, &bad, ""); err == nil {
		t.Error("a trace's misspelt format was run")
	}
	for _, args := range [][]string{{"--plan", "x.json", "--format", "brief"}, {"--resume", "x.json", "--words", "300"}} {
		if _, err := runCLI(t, t.TempDir(), stub{}, args...); err == nil || !strings.Contains(err.Error(), "none of the others") {
			t.Errorf("%v: %v, want the flags refused together", args, err)
		}
	}
}

// asking is a stub whose clarifier asks one question.
type asking struct{ stub }

func (asking) Clarify(context.Context, string) ([]agent.Question, error) {
	return []agent.Question{{ID: "q1", Text: "Which market?", Options: []string{"US", "EU"}}}, nil
}

// The page's clarify step and its answers reach the run as the flags a
// script would pass, the answers as written: none answered is still an
// answer, and asks nothing again.
func TestWebArgsMapTheClarifyStep(t *testing.T) {
	args, _, err := webArgs(web.Request{Question: "q", ClarifyOnly: true, Settings: map[string]string{"clarify": "off"}}, "reports", config.Config{})
	if err != nil || !slices.Contains(args, "--clarify-only") || !slices.Contains(args, "--clarify=off") {
		t.Errorf("clarify step: args %v, err %v", args, err)
	}
	raw := `{"questions":[],"answers":[]}`
	args, _, err = webArgs(web.Request{Question: "q", PlanOnly: true, Answers: json.RawMessage(raw)}, "reports", config.Config{})
	if err != nil || !slices.Contains(args, "--answers="+raw) {
		t.Errorf("answers: args %v, err %v", args, err)
	}
}

// --clarify-only stops at the questions: printed as --answers reads them,
// the clarify event under --jsonl, and no plan, report or history.
func TestClarifyOnlyPrintsTheQuestions(t *testing.T) {
	dir := t.TempDir()
	out, err := runCLI(t, dir, asking{}, "-p", "q", "--clarify-only", "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ui.ParseAnswers(out)
	if err != nil || len(c.Questions) != 1 {
		t.Fatalf("printed %q: %+v, %v", out, c, err)
	}
	out, err = runCLI(t, dir, asking{}, "-p", "q", "--clarify-only", "--jsonl", "--reports", dir)
	if err != nil || !strings.Contains(out, `"type":"clarify"`) || !strings.Contains(out, `"status":"complete"`) || strings.Contains(out, `"type":"plan"`) {
		t.Errorf("jsonl: %v\n%s", err, out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a clarify-only run wrote %d files", len(entries))
	}
	if _, err := os.Stat(filepath.Join(dir, "r.jsonl")); err == nil {
		t.Error("a clarify-only run was saved to the history")
	}
}

// Answers handed in are planned for and kept on the plan, which --plan then
// carries.
func TestAnswersReachThePlan(t *testing.T) {
	dir := t.TempDir()
	answers := `{"questions":[{"id":"q1","text":"Which market?","options":["US","EU"]}],"answers":[{"question":"Which market?","answer":"EU"}]}`
	out, err := runCLI(t, dir, asking{}, "-p", "q", "--plan-only", "--answers", answers, "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ui.ReadPlan(strings.NewReader(out))
	if err != nil || len(plan.Clarifications) != 1 || plan.Clarifications[0].Answer != "EU" || len(plan.Questions) != 1 {
		t.Errorf("plan = %+v, %v", plan, err)
	}
}

// --answers takes what --clarify-only -o wrote as it is, a file or stdin,
// as --plan takes a plan: only inline JSON was read, so a script had to put
// the file's contents on the command line. Inline JSON stays, which the
// serve page passes.
func TestAnswersReadAFileOrStdin(t *testing.T) {
	dir := t.TempDir()
	answers := `{"questions":[{"id":"q1","text":"Which market?","options":["US","EU"]}],"answers":[{"question":"Which market?","answer":"EU"}]}`
	path := filepath.Join(dir, "answers.json")
	if err := os.WriteFile(path, []byte("\n"+answers+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(stdin, value string) (string, error) {
		cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
		cmd := New(func() (Deps, error) { return Deps{Assistant: always(asking{}), Config: cfg}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetArgs([]string{"-p", "q", "--plan-only", "--answers", value, "--reports", dir})
		err := cmd.Execute()
		return out.String(), err
	}
	for _, c := range []struct{ name, stdin, value string }{
		{"file", "", path},
		{"stdin", answers, "-"},
		{"inline", "", " " + answers},
	} {
		out, err := run(c.stdin, c.value)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		plan, err := ui.ReadPlan(strings.NewReader(out))
		if err != nil || len(plan.Clarifications) != 1 || plan.Clarifications[0].Answer != "EU" {
			t.Errorf("%s: plan = %+v, %v", c.name, plan, err)
		}
	}
	missing := filepath.Join(dir, "gone.json")
	if _, err := run("", missing); err == nil || !strings.Contains(err.Error(), "--answers") || !strings.Contains(err.Error(), "gone.json") {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := run("not json", "-"); err == nil || !strings.Contains(err.Error(), "--answers") {
		t.Errorf("stdin that is not the answers: %v", err)
	}
}

func TestClarifyFlagsRefuseWhatTheyCannotMean(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"-p", "q", "--clarify-only", "--plan-only"},
		{"-p", "q", "--clarify-only", "--answers", `{"answers":[]}`},
		{"-p", "q", "--clarify", "sometimes"},
		{"-p", "q", "--answers", `{"answer":[]}`},
	} {
		if _, err := runCLI(t, dir, asking{}, append(args, "--reports", dir)...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}

// /mode instant on the start screen shows the bundle it stands for; a
// setting it holds is not changed under it, and says so; another depth
// puts back what the bundle replaced.
func TestStartScreenInstantHoldsAndRestoresItsBundle(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.SetErr(io.Discard)
	s := &session{cmd: cmd}
	d := Deps{}
	s.chooseSetting("/sources 6")
	s.chooseSetting("/mode instant")
	if rs := runSettings(cmd, d); !rs.Instant() || rs.Sources != 2 || rs.SubTopics != 1 || rs.Report.Format != "brief" {
		t.Fatalf("after /mode instant: %+v", rs)
	}
	s.chooseSetting("/topics 3")
	if rs := runSettings(cmd, d); rs.SubTopics != 1 || cmd.Flags().Changed("topics") && func() bool { v, _ := cmd.Flags().GetInt("topics"); return v == 3 }() {
		t.Errorf("/topics 3 under instant changed it: %+v", rs)
	}
	s.chooseSetting("/mode standard")
	rs := runSettings(cmd, d)
	if rs.Instant() || rs.Sources != 6 || rs.SubTopics != 0 || rs.Report.Format != "" || rs.NoFollowUps {
		t.Errorf("after /mode standard: %+v, want sources 6 back and the rest as before", rs)
	}
	if cmd.Flags().Changed("format") {
		t.Error("leaving instant left --format given, so the config's report_format no longer applies")
	}
}

// The page's instant depth reaches the run as --mode=instant.
func TestWebArgsMapInstant(t *testing.T) {
	args, _, err := webArgs(web.Request{Question: "q", Settings: map[string]string{"mode": "instant"}}, "r", config.Config{})
	if err != nil || !slices.Contains(args, "--mode=instant") {
		t.Errorf("args = %v, %v; want --mode=instant", args, err)
	}
}

// Setup's review printed the endpoints as typed, credentials and all, into
// scrollback, screen recordings and the logs of scripted runs.
func TestSetupReviewHidesEndpointCredentials(t *testing.T) {
	s := setup.Services{Engine: "searxng", SearXNGURL: "http://user:hunter2-secret@searx.example", Scraper: config.ServiceFirecrawl,
		FirecrawlURL: "https://fc.example/v1?token=tok-0123456789"}
	for _, line := range []string{engineLine(s), scraperLine(s)} {
		if strings.Contains(line, "hunter2") || strings.Contains(line, "tok-0123456789") {
			t.Errorf("review line shows a credential: %q", line)
		}
	}
}

// Setup's review named the built-in reader "Firecrawl": the scraper line
// took every name it did not know for Firecrawl's.
func TestSetupReviewNamesTheBuiltInReader(t *testing.T) {
	for _, engine := range []string{"searxng", "brave"} {
		s := setup.Services{Engine: engine, SearXNGURL: "auto", Scraper: "direct"}
		if got := scraperLine(s); got != "built-in page reader" {
			t.Errorf("%s: scraper line %q", engine, got)
		}
	}
	if got := engineLine(setup.Services{Engine: "brave"}); got != "Brave" {
		t.Errorf("engine line %q", got)
	}
}

// --plan-only -o into a directory not made yet failed after the planner was
// paid for, and with -o set stdout had no copy: the plan was lost.
func TestPlanOutputMakesItsDirectory(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().String("output", "", "")
	out := filepath.Join(t.TempDir(), "new", "dir", "plan.json")
	_ = cmd.Flags().Set("output", out)
	if err := printJSON(cmd, &struct{ Q string }{"q"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Errorf("plan not written: %v", err)
	}
}

// --depth is the old --sources, and given both, --sources won whatever
// their order with nothing said: --depth 9 --sources 4 ran 4.
func TestDepthAndSourcesTogetherAreRefused(t *testing.T) {
	cmd := New(func() (Deps, error) { t.Fatal("the run started"); return Deps{}, nil })
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"-p", "q", "--depth", "9", "--sources", "4"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Errorf("Execute = %v, want the two flags refused together", err)
	}
}

// An integration outside Go (the Pi extension) builds its controls from
// `drsh settings` and passes each option's arg as it is. An arg that does not
// parse, or that reads back as another value, would be a control that runs
// something other than what it shows.
func TestSettingsCommandArgsSetTheirValue(t *testing.T) {
	deps := Deps{Config: config.Config{SubTopics: 2}}
	load := func() (Deps, error) { return deps, nil }
	cmd := New(load)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"settings"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Settings []ui.Setting `json:"settings"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("settings is not JSON: %v\n%s", err, out.String())
	}
	if len(got.Settings) == 0 {
		t.Fatal("no settings printed")
	}
	if s, _ := ui.SettingFor(got.Settings, ui.SettingTopics); s.Value != "2" {
		t.Errorf("topics = %q, want the config's 2", s.Value)
	}
	readBack := func(key, arg string) string {
		c := New(load)
		if err := c.ParseFlags([]string{arg}); err != nil {
			t.Fatalf("%s does not parse: %v", arg, err)
		}
		s, _ := ui.SettingFor(ui.Settings(runSettings(c, deps)), key)
		return s.Value
	}
	for _, s := range got.Settings {
		if s.CLIFlag == "" {
			t.Errorf("%s has no flag", s.Key)
		}
		for _, o := range s.Opts {
			if o.Arg == "" {
				t.Errorf("%s %s has no arg", s.Key, o.Value)
				continue
			}
			if v := readBack(s.Key, o.Arg); v != o.Value {
				t.Errorf("%s reads back as %s = %q, want %q", o.Arg, s.Key, v, o.Value)
			}
		}
		if s.Count && s.Max > 0 {
			n := strconv.Itoa(s.Max)
			if v := readBack(s.Key, "--"+s.CLIFlag+"="+n); v != n {
				t.Errorf("--%s=%s reads back as %q", s.CLIFlag, n, v)
			}
		}
	}
}

// The Pi extension shows the caps a run takes, and asks before an agent's cap
// above them: `drsh settings` named neither, set or not.
func TestSettingsCommandPrintsTheConfiguredCaps(t *testing.T) {
	for _, b := range []agent.Budget{{}, {MaxTokens: 40000, MaxCostUSD: 0.5}} {
		cmd := New(func() (Deps, error) { return Deps{Config: config.Config{Config: agent.Config{Budget: b}}}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"settings"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		var got struct {
			MaxTokens  *int64   `json:"max_tokens"`
			MaxCostUSD *float64 `json:"max_cost_usd"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.MaxTokens == nil || got.MaxCostUSD == nil || *got.MaxTokens != b.MaxTokens || *got.MaxCostUSD != b.MaxCostUSD {
			t.Errorf("caps %+v printed as %s", b, out.String()[max(0, out.Len()-120):])
		}
	}
}

// blockAt is a stub that stops at the plan call (before a checkpoint can
// exist) or at the first search (after it), until the run is cancelled.
type blockAt struct {
	stub
	plan    bool
	reached chan struct{}
	// once closes reached for the first of the searches that run at once.
	once *sync.Once
}

func newBlockAt(plan bool) blockAt {
	return blockAt{plan: plan, reached: make(chan struct{}), once: &sync.Once{}}
}

func (b blockAt) Plan(ctx context.Context, q string, br agent.Breadth, c []agent.Clarification) (agent.Outline, error) {
	if b.plan {
		b.once.Do(func() { close(b.reached) })
		<-ctx.Done()
		return agent.Outline{}, ctx.Err()
	}
	return b.stub.Plan(ctx, q, br, c)
}

func (b blockAt) ResearchDetail(ctx context.Context, query string, terms []string) (*agent.ResearchDetail, error) {
	if !b.plan {
		b.once.Do(func() { close(b.reached) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.stub.ResearchDetail(ctx, query, terms)
}

// A headless run killed by SIGINT or SIGTERM died with no done line, so a
// caller (the Pi extension cancelling on Esc) could not tell a cancellation
// from a crash, nor find the checkpoint to resume from. It now ends on
// done: cancelled, naming the checkpoint once a plan made one.
func TestHeadlessSignalEndsOnCancelledDone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself os.Interrupt on Windows")
	}
	for _, tc := range []struct {
		name       string
		plan       bool
		checkpoint bool
	}{
		{"before the plan", true, false},
		{"during research", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			b := newBlockAt(tc.plan)
			deps := Deps{Assistant: always(b), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
				Config: agent.Config{ModelCallTimeout: time.Minute}}}
			cmd := New(func() (Deps, error) { return deps, nil })
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetIn(strings.NewReader(""))
			cmd.SetArgs([]string{"-p", "q", "--jsonl", "--clarify=off", "--reports", dir})
			ran := make(chan error, 1)
			go func() { ran <- cmd.ExecuteContext(TopLevel(context.Background())) }()
			select {
			case <-b.reached:
			case <-time.After(10 * time.Second):
				t.Fatal("the run never reached the call it blocks at")
			}
			p, _ := os.FindProcess(os.Getpid())
			if err := p.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ran:
			case <-time.After(10 * time.Second):
				t.Fatal("the run did not stop on SIGINT")
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			var done ui.Event
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &done); err != nil {
				t.Fatalf("last line is not an event: %q", lines[len(lines)-1])
			}
			if done.Type != ui.Done || done.Status != "cancelled" {
				t.Fatalf("last event = %+v, want done/cancelled", done)
			}
			if (done.Checkpoint != "") != tc.checkpoint {
				t.Fatalf("checkpoint = %q, want one: %v", done.Checkpoint, tc.checkpoint)
			}
			if done.Checkpoint != "" {
				if _, err := os.Stat(done.Checkpoint); err != nil {
					t.Errorf("done names a checkpoint that is not there: %v", err)
				}
			}
			checkResumeHint(t, errOut.String(), done.Checkpoint)
		})
	}
}

// checkResumeHint checks a cancelled run's stderr names the resume of its
// checkpoint, and none when it has none. A cancel used to say only
// "cancelled", and the reader ran the question again unaware its searches
// were saved; one stopped before its plan has nothing to resume.
func checkResumeHint(t *testing.T, stderr, checkpoint string) {
	t.Helper()
	if got := strings.Contains(stderr, "drsh --resume"); got != (checkpoint != "") {
		t.Errorf("stderr names a resume: %v, want %v: %q", got, checkpoint != "", stderr)
	}
	if hint := "drsh --resume " + checkpoint; checkpoint != "" && !strings.Contains(stderr, hint) {
		t.Errorf("stderr does not say %q: %q", hint, stderr)
	}
}

// serve runs research in-process; a signal handler there turned a Ctrl-C
// meant for the server into the cancellation of whichever run it was
// serving. serve's context is the top-level one and cobra hands it to each
// run serve starts, so the mark reached them unless webRun takes it off.
func TestOnlyTheTopLevelRunTakesSignals(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	served, cancel := context.WithCancel(TopLevel(context.Background()))
	defer cancel()
	cmd.SetContext(inProcess(served))
	ctx, stop := stopOnSignal(cmd, false)
	defer stop()
	if ctx != cmd.Context() {
		t.Error("an in-process run (serve's) registered for signals")
	}
	cmd.SetContext(TopLevel(context.Background()))
	ctx, stop2 := stopOnSignal(cmd, true)
	defer stop2()
	if ctx != cmd.Context() {
		t.Error("a run drawing the terminal UI registered for signals; its own handling re-raises them")
	}
	cmd.SetContext(context.Background())
	ctx, stop3 := stopOnSignal(cmd, false)
	defer stop3()
	if ctx != cmd.Context() {
		t.Error("an unmarked command registered for signals")
	}
}

// A headless run cancelled by SIGINT returned nil from RunE, so drsh exited
// 0 and `drsh -s -p q > r.md && publish r.md` went on as if it had finished.
// It now writes its done line and then ends by the signal, as it did before
// it caught signals at all.
func TestSignalledRunEndsByTheSignal(t *testing.T) {
	if os.Getenv("DRSH_SIGNAL_CHILD") != "" {
		signalledChild()
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send another os.Interrupt on Windows")
	}
	child, out, exited := startSignalledChild(t)
	if err := child.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	<-exited
	if code := child.ProcessState.ExitCode(); code != -1 {
		t.Errorf("exit code = %d, want the process ended by SIGINT (%s)", code, child.ProcessState)
	}
	if !strings.Contains(out.String(), `"status":"cancelled"`) {
		t.Errorf("no done/cancelled line before the exit: %q", out.String())
	}
}

// A shell starts a script's background jobs with SIGINT ignored, so that
// Ctrl-C at the script leaves them running; registering for SIGINT took
// that back, and `drsh --jsonl -p q > out &` was cancelled with the script.
// SIGTERM still stops such a run.
func TestAnIgnoredSignalStaysIgnored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no shell to start a process with SIGINT ignored")
	}
	child, out, exited := startSignalledChild(t, "sh", "-c", `trap "" INT; exec "$0" "$@"`)
	if err := child.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	// A run that took the SIGINT writes its done line at once; whether the
	// process then ends is ExitBySignal's business, so the line is the test.
	select {
	case <-exited:
		t.Fatalf("an ignored SIGINT stopped the run: %s, %q", child.ProcessState, out.String())
	case <-time.After(500 * time.Millisecond):
	}
	if strings.Contains(out.String(), `"type":"done"`) {
		t.Fatalf("an ignored SIGINT cancelled the run: %q", out.String())
	}
	if err := child.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-exited
	if code := child.ProcessState.ExitCode(); code != -1 || !strings.Contains(out.String(), `"status":"cancelled"`) {
		t.Errorf("SIGTERM: %s, output %q; want done/cancelled, then the process ended by it", child.ProcessState, out.String())
	}
}

// startSignalledChild starts signalledChild, through the command in wrap
// when one is given, and returns once its run blocks at its first search.
// exited is closed when it has been waited for.
func startSignalledChild(t *testing.T, wrap ...string) (*exec.Cmd, *lockedBuffer, chan struct{}) {
	t.Helper()
	argv := append(wrap, os.Args[0], "-test.run=^TestSignalledRunEndsByTheSignal$")
	child := exec.Command(argv[0], argv[1:]...)
	child.Env = append(os.Environ(), "DRSH_SIGNAL_CHILD="+t.TempDir())
	out := &lockedBuffer{}
	child.Stdout = out
	ready, err := child.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	line := make([]byte, len("ready\n"))
	if _, err := io.ReadFull(ready, line); err != nil || string(line) != "ready\n" {
		t.Fatalf("child never reached the search it blocks at: %q, %v", line, err)
	}
	exited := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, ready)
		_ = child.Wait()
		close(exited)
	}()
	return child, out, exited
}

// lockedBuffer is a child's stdout, read while the child still writes it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// signalledChild is TestSignalledRunEndsByTheSignal's drsh: main's own
// sequence, with a run that blocks at its first search.
func signalledChild() {
	dir := os.Getenv("DRSH_SIGNAL_CHILD")
	b := newBlockAt(false)
	deps := Deps{Assistant: always(b), Config: config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
		Config: agent.Config{ModelCallTimeout: time.Minute}}}
	cmd := New(func() (Deps, error) { return deps, nil })
	cmd.SetIn(strings.NewReader(""))
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"-p", "q", "--jsonl", "--clarify=off", "--reports", dir})
	go func() {
		<-b.reached
		fmt.Fprint(os.Stderr, "ready\n")
	}()
	ctx := TopLevel(context.Background())
	_ = cmd.ExecuteContext(ctx)
	ExitBySignal(ctx)
	os.Exit(0)
}

// The run's .json could fail to save (a full disk, a directory in its way)
// with only a warning, and the checkpoint was removed after it: a paid run
// ended "complete" with nothing to ask about or resume. It now fails, says
// so, and keeps the checkpoint. A save steps around a run's files and
// folders in its way, so what blocks it here is a reports directory it may
// not write in, the checkpoint resumed being kept elsewhere.
func TestUnsavedRecordKeepsTheCheckpoint(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" { // root, and Windows, write through a read-only directory
		t.Skip("needs Unix permission bits that bind this user")
	}
	checkpoint := stoppedReviewedRun(t, t.TempDir())
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	out, err := runCLI(t, t.TempDir(), stub{}, "--resume", checkpoint, "--jsonl", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "--resume "+checkpoint) {
		t.Fatalf("err = %v, want the run failed with its checkpoint named\n%s", err, out)
	}
	if _, err := os.Stat(checkpoint); err != nil {
		t.Errorf("checkpoint: %v, want the run's kept", err)
	}
	if !strings.Contains(out, `"status":"failed"`) || !strings.Contains(out, `"checkpoint"`) {
		t.Errorf("done line does not say failed with a checkpoint:\n%s", out)
	}
}

// The page's report and download routes read the reports directory through
// an os.Root, which refuses a symlink out of it; its ask read the run by its
// joined path, so a .json symlink in reports sent a file from elsewhere to
// the model as the run. Ask reads through the root too.
func TestPageAskStaysInTheReportsDirectory(t *testing.T) {
	reports, outside := t.TempDir(), t.TempDir()
	run := `{"question":"q","report":"r"}`
	if err := os.WriteFile(filepath.Join(reports, "in.json"), []byte(run), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.json"), []byte(run), 0o644); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, outside, filepath.Join(reports, "secret"))
	if _, err := readInRoot(nil, reports, "secret/secret.json"); err == nil {
		t.Error("a run in a folder linked out of reports was read")
	}
	if err := os.Symlink(filepath.Join(outside, "secret.json"), filepath.Join(reports, "out.json")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if m, err := readInRoot(nil, reports, "in.json"); err != nil || m.Question != "q" {
		t.Errorf("a run in reports: %+v, %v", m, err)
	}
	if _, err := readInRoot(nil, reports, "out.json"); err == nil {
		t.Error("a symlink out of reports was read")
	}
}

// Two tabs on one run share its editor. Tab B's proposal replaced tab A's,
// and the model's save_edit, asked for by "save it" in tab A, saved B's
// edit, which A's reader had never been shown.
func TestWebSaveItSavesOnlyThisTabsEdit(t *testing.T) {
	url, _ := toolProvider(t,
		[2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is quick."}]}`},
		[2]string{"", "Here is edit A."},
		[2]string{"edit_report", `{"edits":[{"find":"Acme is fast.","with":"Acme is slow."}]}`},
		[2]string{"", "Here is edit B."},
		[2]string{"save_edit", `{}`},
		[2]string{"", "Saved."})
	dir := t.TempDir()
	path, err := saveMeta(ui.Meta{Question: "Is Acme worth it?", Report: "Acme is fast."}, dir)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: url,
		OpenAIModel: "test", ModelCallTimeout: 5 * time.Second}}}
	talks := newWebTalks(func() (Deps, error) { return deps, nil }, dir, io.Discard)
	run := filepath.Base(path)
	proposal := func(got any) string { p, _ := got.(outcomePage); return p.Proposal }
	_, a, _, err := talks.ask(context.Background(), run, nil, nil, "", "Say quick")
	if err != nil || proposal(a) == "" {
		t.Fatalf("tab A = %+v, %v", a, err)
	}
	_, b, _, err := talks.ask(context.Background(), run, nil, nil, "", "Say slow")
	if err != nil || proposal(b) == "" {
		t.Fatalf("tab B = %+v, %v", b, err)
	}
	if _, _, _, err := talks.ask(context.Background(), run, []web.Turn{{Question: "Say quick", Answer: "Here is edit A."}}, nil, proposal(a), "save it"); err != nil {
		t.Fatal(err)
	}
	if md, _, _, _ := talks.active(nil, run); md != "Acme is fast." {
		t.Errorf("tab A's \"save it\" saved %q", md)
	}
	if _, _, err := talks.edit(context.Background(), run, nil, "save", proposal(b)); err != nil {
		t.Errorf("tab B's own edit was lost: %v", err)
	}
	if md, _, _, _ := talks.active(nil, run); md != "Acme is slow." {
		t.Errorf("after tab B's apply the report is %q", md)
	}
}

// The Pi extension's local-search offer waited on a full doctor: the model
// and scraper checks ran before and after search and added up to 20s each.
// --only search makes the search request alone.
func TestDoctorOnlySearchChecksSearchAlone(t *testing.T) {
	other := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor --only search called %s", r.URL)
	}))
	defer other.Close()
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
	}))
	defer sx.Close()
	cfg := agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: other.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, FirecrawlURL: other.URL, ModelCallTimeout: time.Second}
	deps := Deps{Config: config.Config{Config: cfg}}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"doctor", "--only", "search"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "✓ search") || strings.Count(got, "\n") != 1 {
		t.Errorf("doctor --only search printed:\n%s", got)
	}
	down := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer down.Close()
	failing := deps
	failing.Config.SearXNGURL = down.URL
	c := New(func() (Deps, error) { return failing, nil })
	out.Reset()
	c.SetOut(&out)
	c.SetErr(io.Discard)
	c.SetArgs([]string{"doctor", "--only", "search"})
	if err := c.Execute(); err == nil || !strings.HasPrefix(out.String(), "✗ search") {
		t.Errorf("a failing search: err = %v, printed:\n%s", err, out.String())
	}
	for _, args := range [][]string{{"doctor", "--only", "pages"}, {"doctor", "--only", "search", "--domains", "go.dev"}} {
		c := New(func() (Deps, error) { return deps, nil })
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		c.SetArgs(args)
		if err := c.Execute(); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}

// The extension decides its local-search offer from settings' search_source,
// with no request: it must say where searches go.
func TestSettingsSaysWhereSearchesGo(t *testing.T) {
	deps := Deps{Config: config.Config{Config: agent.Config{SearXNGURL: "auto"}}}
	cmd := New(func() (Deps, error) { return deps, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"settings"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		SearchSource string `json:"search_source"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.SearchSource != agent.SearchPublic {
		t.Errorf("search_source = %q (%v), want %q", got.SearchSource, err, agent.SearchPublic)
	}
	if strings.Contains(out.String(), "search_fallback") {
		t.Error("search_fallback without one")
	}
}

// The engines behind the first are listed too: with one that can answer, the
// extension has no search to offer to set up.
func TestSettingsListsTheFallbacks(t *testing.T) {
	for engine, want := range map[string]string{"": "degoog exa", "off": ""} {
		cfg := agent.Config{SearXNGURL: "auto", SearchEngine: engine, SearchFallback: "degoog, exa", DegoogURL: "http://dg:4444", ExaAPIKey: "k"}
		cmd := New(func() (Deps, error) { return Deps{Config: config.Config{Config: cfg}}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"settings"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		var got struct {
			SearchFallback []string `json:"search_fallback"`
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || strings.Join(got.SearchFallback, " ") != want {
			t.Errorf("engine %q: %q (%v), want %q", engine, got.SearchFallback, err, want)
		}
	}
}

// TestSetupSearchSaysTheModelHasNoKey: a search setup on a machine with no
// model key listed the model as what a run uses and named a run as the
// next step, beside two passing checks; an agent read it as ready, and the
// run would fail on its first call.
func TestSetupSearchSaysTheModelHasNoKey(t *testing.T) {
	_, searxng := setupEnv(t)
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", searxng)
	if err != nil {
		t.Fatalf("setup search: %v\n%s", err, out)
	}
	if !strings.Contains(out, "(no API key yet)") || !strings.Contains(out, "Next: drsh setup, to pick a model") {
		t.Errorf("the summary does not say the model has no key:\n%s", out)
	}
	if strings.Contains(out, "Next: drsh -p") {
		t.Errorf("a run is the next step with no key:\n%s", out)
	}
	t.Setenv("OPENAI_API_KEY", "sk-good")
	out, err = runLoginCLI(t, "", "setup", "search", "--engine", "searxng", "--url", searxng)
	if err != nil {
		t.Fatalf("setup search with a key: %v\n%s", err, out)
	}
	if strings.Contains(out, "no API key") || !strings.Contains(out, "Next: drsh -p") {
		t.Errorf("a keyed model is reported as keyless:\n%s", out)
	}
}

// The same question asked again into one reports directory wrote over the
// earlier run's .json, .md and .pdf and deleted its chat log and edits,
// without a word. The earlier run now keeps its files and its name, which
// the page's links, its downloads and the kb's capture IDs address it by,
// and the new run is saved as "<stem>-2", its trace beside it, each in a
// folder of its own.
func TestRerunKeepsTheEarlierRun(t *testing.T) {
	dir := t.TempDir()
	stem, before := askedAndEditedRun(t, dir)
	rerun := func(n int) string {
		s := filepath.Base(stem) + "-" + strconv.Itoa(n)
		return filepath.Join(dir, s, s)
	}
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--silent", "--reports", dir, "--trace"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	for ext := range before {
		if data, err := os.ReadFile(stem + ext); err != nil || !bytes.Equal(data, before[ext]) {
			t.Errorf("the earlier run's %s changed or went (%v)", ext, err)
		}
	}
	for _, ext := range []string{".json", ".md", ".pdf", ".trace.json"} {
		if _, err := os.Stat(rerun(2) + ext); err != nil {
			t.Errorf("the rerun's %s: %v", ext, err)
		}
	}
	if _, err := os.Stat(rerun(2) + ".chat.jsonl"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the rerun has a chat log it was never asked in: %v", err)
	}
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--silent", "--reports", dir); err != nil {
		t.Fatalf("third run: %v", err)
	}
	if _, err := os.Stat(rerun(3) + ".json"); err != nil {
		t.Errorf("the third run: %v", err)
	}
}

// askedAndEditedRun runs "q" traced into dir, asks about it and saves an
// edit of its report, and returns its stem with the bytes of each file it
// owns, by suffix.
func askedAndEditedRun(t *testing.T, dir string) (string, map[string][]byte) {
	t.Helper()
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--silent", "--reports", dir, "--trace"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	mds, _ := filepath.Glob(filepath.Join(dir, "*", "*.md"))
	if len(mds) != 1 {
		t.Fatalf("first run wrote %v", mds)
	}
	stem := strings.TrimSuffix(mds[0], ".md")
	if err := appendTurn(stem+".json", agent.Turn{Question: "why?", Answer: "because"}, ""); err != nil {
		t.Fatal(err)
	}
	m, err := ui.LoadMeta(stem + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if rev, _, err := ui.SaveRevision(stem+".json", m, 0, m.Report+"\n\nEdited.", "an edit"); err != nil || rev.MD != filepath.Base(stem)+".r1.md" {
		t.Fatalf("revision %+v: %v", rev, err)
	}
	before := map[string][]byte{}
	for _, ext := range []string{".json", ".md", ".pdf", ".trace.json", ".chat.jsonl", ".edits", ".r1.md"} {
		data, err := os.ReadFile(stem + ext)
		if err != nil {
			t.Fatalf("first run's %s: %v", ext, err)
		}
		before[ext] = data
	}
	return stem, before
}

// --resume read a finished run's .trace.json as its checkpoint, wrote the
// run's progress over it and deleted it once the run completed.
func TestReplayTakesTheTracedRunFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := runCLI(t, dir, stub{}, "-p", "q", "--trace", "--mode", "quick", "--silent", "--reports", dir); err != nil {
		t.Fatal(err)
	}
	traces, err := filepath.Glob(filepath.Join(dir, "*", "*.trace.json"))
	if err != nil || len(traces) != 1 {
		t.Fatalf("traces: %v, %v", traces, err)
	}
	folder := filepath.Dir(traces[0])
	var searches int
	for _, arg := range []string{folder, folder + "/"} {
		if _, err := runCLI(t, dir, searchCounter{searches: &searches}, "--replay", arg, "--silent", "--reports", dir); err != nil {
			t.Fatalf("replay %q: %v", arg, err)
		}
	}
	reports, err := filepath.Glob(filepath.Join(dir, "replay", "*.json"))
	if err != nil || len(reports) != 2 || searches != 0 {
		t.Fatalf("replay reports: %v, %v, searches: %d", reports, err, searches)
	}
	_, err = runCLI(t, dir, stub{}, "--resume", folder, "--silent", "--reports", dir)
	wantRefused(t, err, "checkpoint")
}

func TestReplayRefusesFoldersWithoutARegularMatchingTrace(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "run")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "other.trace.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(folder, "run.trace.json")
	_, err := runCLI(t, dir, stub{}, "--replay", folder, "--silent", "--reports", dir)
	wantRefused(t, err, "folder with no trace")
	wantRefused(t, err, strconv.Quote(trace))
	if err := os.Mkdir(trace, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = runCLI(t, dir, stub{}, "--replay", folder, "--silent", "--reports", dir)
	wantRefused(t, err, "not a regular file")
	wantRefused(t, err, strconv.Quote(trace))
}

func TestResumeRefusesATrace(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "r.trace.json")
	data := []byte(`{"question":"q","plan":["a"]}`)
	if err := os.WriteFile(trace, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := runCLI(t, dir, stub{}, "--resume", trace, "--silent", "--reports", dir)
	if err == nil || !strings.Contains(err.Error(), "checkpoint") {
		t.Errorf("resume of a trace = %v, want it refused", err)
	}
	if got, _ := os.ReadFile(trace); !bytes.Equal(got, data) {
		t.Error("the trace was changed")
	}
}

// draftPlanner answers a change to a plan with the draft and one sub-topic.
type draftPlanner struct{ stub }

func (draftPlanner) Plan(_ context.Context, _ string, b agent.Breadth, r []agent.Clarification) (agent.Outline, error) {
	if len(b.Draft) == 0 || len(r) == 0 {
		return agent.Outline{}, errors.New("planned from nothing")
	}
	return agent.Outline{SubTopics: append(slices.Clone(b.Draft), agent.SubTopic{Name: r[len(r)-1].Answer})}, nil
}

// --refine prints the plan changed, as --plan reads it, and stops: no
// search, report, checkpoint or history. With no plan, or nothing to change,
// it is refused and never runs the plan instead.
func TestRefinePrintsTheChangedPlan(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(file, []byte(`{"question":"q","depth":{"key":"quick"},"sub_topics":[{"name":"A"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, dir, draftPlanner{}, "--plan", file, "--refine", "cover B", "--reports", dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ui.ReadPlan(strings.NewReader(out))
	if err != nil || len(p.SubTopics) != 2 || p.SubTopics[1].Name != "cover B" || len(p.Clarifications) != 1 || p.Clarifications[0].Answer != "cover B" {
		t.Errorf("plan = %+v, %v\n%s", p, err, out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("a refine left %d files, want the plan alone", len(entries))
	}
	for _, args := range [][]string{{"--refine", "x"}, {"--plan", file, "--refine="}, {"--plan", file, "--refine", strings.Repeat("a", 301)},
		{"-p", "q", "--refine", "x"}, {"--resume", "x.partial.json", "--refine", "x"}} {
		if _, err := runCLI(t, dir, stub{}, append(args, "--reports", dir)...); err == nil {
			t.Errorf("%v was not refused", args)
		}
	}
}

// The page's refine reaches the run as the plan on stdin and the change, and
// an empty one is never a launch of the plan.
func TestWebArgsMapTheRefineStep(t *testing.T) {
	plan := json.RawMessage(`{"question":"q"}`)
	for refine, want := range map[string]string{"cover B": "--refine=cover B", "": "--refine="} {
		args, _, err := webArgs(web.Request{Plan: plan, PlanOnly: true, Refine: refine}, "reports", config.Config{})
		if err != nil || !slices.Contains(args, want) || !slices.Contains(args, "--plan=-") {
			t.Errorf("args %v, err %v", args, err)
		}
	}
	if args, _, _ := webArgs(web.Request{Plan: plan, Refine: "cover B"}, "reports", config.Config{}); !slices.Contains(args, "--refine=cover B") {
		t.Errorf("a change without plan_only was dropped: %v", args)
	}
	if _, _, err := webArgs(web.Request{Question: "q", Refine: "cover B"}, "reports", config.Config{}); err == nil {
		t.Error("a change with no plan was not refused")
	}
	if args, _, _ := webArgs(web.Request{Plan: plan}, "reports", config.Config{}); slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--refine") }) {
		t.Errorf("a plan's launch: %v", args)
	}
}

// Setup's model row read " · model" for a loopback endpoint, which names no
// provider, and left the harness out under Pi.
func TestSetupModelLabel(t *testing.T) {
	cases := []struct {
		cfg  agent.Config
		want string
	}{
		{agent.Config{OpenAIModel: "model-x", OpenAIBaseURL: "https://api.example.com/v1"}, "api.example.com · model-x"},
		{agent.Config{OpenAIModel: "model-x", OpenAIBaseURL: "http://localhost:11434/v1"}, "model-x"},
		{agent.Config{OpenAIModel: "someprov/vendor/model-x", OpenAIBaseURL: "http://127.0.0.1:9/v1", Harness: "Pi"},
			"Pi vendor/model-x (someprov)"},
	}
	for _, c := range cases {
		if got := modelLabel(c.cfg.Describe()); got != c.want {
			t.Errorf("modelLabel(%+v) = %q, want %q", c.cfg, got, c.want)
		}
	}
}

type countingSearchStub struct {
	stub
	searches int
	answered int
}

func (c *countingSearchStub) ResearchDetail(_ context.Context, _ string, _ []string) (*agent.ResearchDetail, error) {
	c.searches++
	return &agent.ResearchDetail{}, nil
}

func (c *countingSearchStub) Answer(_ context.Context, _ string) (*agent.Summary, error) {
	c.answered++
	return &agent.Summary{Report: "The Borealis glider carries 900 kg.", Executive: "The Borealis glider carries 900 kg."}, nil
}

// Resuming a pre-change instant checkpoint (recorded with empty search terms)
// must reuse the saved search without issuing a live search, and still apply
// the post-fetch zero-overlap filter to the saved pages.
func TestResumeLegacyInstantCheckpointReusesSavedSearchAndFiltersOverlap(t *testing.T) {
	q := "What is the payload capacity of the Borealis cargo glider?"
	writeCheckpoint := func(t *testing.T, content string) string {
		t.Helper()
		dir := t.TempDir()
		cp := filepath.Join(dir, "instant.partial.json")
		tr := map[string]any{
			"question": q, "mode": "instant", "instant": true, "no_follow_ups": true,
			"plan": []map[string]any{{"id": "1", "name": q, "query": q}},
			"searches": []map[string]any{{
				"query":     q,
				"page_keys": []string{"https://aero.example/page"},
				"result": map[string]any{
					"findings": []map[string]any{{"query": q, "title": "Page", "url": "https://aero.example/page"}},
					"signals":  []map[string]any{{"url": "https://aero.example/page", "domain": "aero.example", "status": "ok"}},
				},
			}},
			"pages": map[string]string{"https://aero.example/page": content},
		}
		raw, err := json.Marshal(tr)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cp, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return cp
	}

	runResume := func(t *testing.T, cp string, a agent.Assistant) error {
		t.Helper()
		dir := t.TempDir()
		cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"),
			Config: agent.Config{ModelCallTimeout: time.Second, SearXNGURL: "http://127.0.0.1:1"}}
		cmd := New(func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil })
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"--resume", cp, "--silent", "--reports", dir})
		return cmd.Execute()
	}

	t.Run("overlapping saved page answers without live search", func(t *testing.T) {
		cp := writeCheckpoint(t, "The Borealis cargo glider carries a 900 kg payload.")
		a := &countingSearchStub{}
		if err := runResume(t, cp, a); err != nil {
			t.Fatalf("resume failed: %v", err)
		}
		if a.searches != 0 || a.answered != 1 {
			t.Errorf("searches=%d answered=%d, want 0 live searches and 1 answer call", a.searches, a.answered)
		}
	})

	t.Run("zero-overlap saved page fails before Answer without live search", func(t *testing.T) {
		cp := writeCheckpoint(t, "Seasonal tulip bulbs and spring nursery hours.")
		a := &countingSearchStub{}
		err := runResume(t, cp, a)
		if err == nil || !strings.Contains(err.Error(), "no relevant evidence") {
			t.Fatalf("err = %v, want no relevant evidence error", err)
		}
		if a.searches != 0 || a.answered != 0 {
			t.Errorf("searches=%d answered=%d, want 0 live searches and 0 answer calls", a.searches, a.answered)
		}
	})
}

// doctor's progress spinner must stay completely silent on non-TTY stderr
// (pipes, buffers, scripts) for both full doctor and --only search.
func TestDoctorSpinnerSilentWhenPiped(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	provider := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"data":[]}`)
	}))
	defer provider.Close()
	sx := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
	}))
	defer sx.Close()

	deps := Deps{Config: config.Config{Config: agent.Config{
		OpenAIAPIKey: "k", OpenAIBaseURL: provider.URL, OpenAIModel: "m",
		SearXNGURL: sx.URL, ModelCallTimeout: time.Second, Scraper: "none",
	}}}

	for _, args := range [][]string{{"doctor"}, {"doctor", "--only", "search"}} {
		cmd := New(func() (Deps, error) { return deps, nil })
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if errBuf.Len() != 0 {
			t.Errorf("%v wrote to piped stderr: %q", args, errBuf.String())
		}
	}
}

// driftingFollowUps is the stub assistant whose follow-up call drifts into
// Chinese on an English question as a local model did, and whose searches
// each find their own page, so a test can tell which reached the analysis.
type driftingFollowUps struct {
	stub
	followUps []agent.FollowUpQuery
}

func (s driftingFollowUps) FollowUps(context.Context, string) ([]agent.FollowUpQuery, error) {
	return s.followUps, nil
}

// limitsPage is the page the stub's planned search finds a link to.
const limitsPage = "https://docs.example/widgetdb/limits"

func (driftingFollowUps) ResearchDetail(_ context.Context, query string, _ []string) (*agent.ResearchDetail, error) {
	return searchedPage(query), nil
}

func searchedPage(query string) *agent.ResearchDetail {
	u := "https://src.example/" + strings.ReplaceAll(strings.TrimSpace(query), " ", "-")
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: query, URL: u, Title: query, Content: "page for " + query, Status: "ok", Confidence: "high",
			Links: []tools.PageLink{{URL: limitsPage, Text: "WidgetDB row size limits"}}}},
		Signals: []agent.SourceSignal{{URL: u, Domain: "src.example", Status: "ok"}},
	}
}

func (driftingFollowUps) ReadPage(_ context.Context, focus, u string) (*agent.ResearchDetail, error) {
	return &agent.ResearchDetail{
		Findings: []agent.Finding{{Query: focus, URL: u, Title: "Limits", Content: "row size limits", Status: "ok", Confidence: "high"}},
		Signals:  []agent.SourceSignal{{URL: u, Domain: "docs.example", Status: "ok"}},
	}, nil
}

// followUpCase is a run whose follow-up call answers answer, recorded and
// replayed. The plan's one sub-topic searches topic. edit changes the trace
// before the replay, and traced replays it under a Recorder, as --replay
// with --trace does.
type followUpCase struct {
	question, topic string
	answer          []agent.FollowUpQuery
	edit            func(*replay.Trace)
	traced          bool
}

// replayedFollowUps records c's run, replays its trace and returns the
// follow-up rows each run showed and the pages each found.
func replayedFollowUps(t *testing.T, c followUpCase) (live, replayed []string, livePages, replayedPages []string) {
	t.Helper()
	plan := func() *ui.Plan {
		return &ui.Plan{Question: c.question, MaxSources: 12, SubTopics: []ui.SubTopic{{ID: "1", Name: "Topic", Notes: c.topic, Query: c.topic}}}
	}
	run := func(a agent.Assistant) (rows, pages []string) {
		sink := &ui.MultiSink{}
		res, err := ui.NewDriver(a, sink, nil, 1).Run(context.Background(), plan())
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, e := range sink.Timeline {
			if strings.HasPrefix(e.SubID, "f") && e.SubName != "" && !seen[e.SubID] {
				seen[e.SubID] = true
				rows = append(rows, e.SubName)
			}
		}
		for _, f := range res.Findings {
			pages = append(pages, f.URL)
		}
		return rows, pages
	}
	rec := replay.Record(driftingFollowUps{followUps: c.answer}, c.question, "quick", 0)
	rec.SetPlan(plan().SubTopics, replay.PlanSettings{Mode: "quick"})
	live, livePages = run(rec)
	path := filepath.Join(t.TempDir(), "run.trace.json")
	if err := rec.Write(path); err != nil {
		t.Fatal(err)
	}
	tr, err := replay.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.edit != nil {
		c.edit(tr)
	}
	var player agent.Assistant = replay.Play(stub{}, tr)
	if c.traced {
		player = replay.Record(player, c.question, "quick", 0)
	}
	replayed, replayedPages = run(player)
	return live, replayed, livePages, replayedPages
}

// A replay serves every recorded follow-up whose search ran, the ones the
// script guard dropped included. One that asked what a kept one searched came
// first: the row showed its Chinese label, it took a place in the round, and
// the last search that ran fell past the limit with its page. Its query
// lengthened by a word matched the kept one's search as a prefix and did the
// same.
func TestReplayKeepsTheLiveFollowUpRound(t *testing.T) {
	for name, first := range map[string]string{"same query": "取暖 补贴 资格", "longer query": "取暖 补贴 资格 2025"} {
		t.Run(name, func(t *testing.T) {
			live, replayed, livePages, replayedPages := replayedFollowUps(t, followUpCase{
				question: "How can renters apply for widgetdb heating credits?", topic: "widgetdb heating credits", answer: []agent.FollowUpQuery{
					{Name: "补贴资格", Query: first},
					{Name: "Local eligibility guidance", Query: "取暖 补贴 资格"},
					{Name: "Income limits", Query: "widgetdb heating credit income limits"},
					{Name: "Application deadline", Query: "widgetdb heating credit deadline"},
				}})
			// The round runs in parallel: its rows start in any order.
			want := []string{"Application deadline", "Income limits", "Local eligibility guidance"}
			slices.Sort(live)
			slices.Sort(replayed)
			if !slices.Equal(live, want) || !slices.Equal(replayed, want) {
				t.Errorf("rows live %q, replayed %q; want %q", live, replayed, want)
			}
			deadline := "https://src.example/widgetdb-heating-credit-deadline"
			if !slices.Contains(livePages, deadline) || !slices.Contains(replayedPages, deadline) {
				t.Errorf("pages live %q, replayed %q; want the deadline page in both", livePages, replayedPages)
			}
		})
	}
}

// Two follow-ups naming the same linked page: the round drops the first,
// named and looking in Chinese, and reads the page for the second. Rebuilt
// from the answer, a replay read the page for the second and ran the
// first's unrecorded search. A trace from before the round was recorded,
// made when the first read the page and the second ran its search, replays
// in the answer's order, so the second's search and its page still reach
// the analysis.
func TestReplayOfTwoFollowUpsNamingOnePage(t *testing.T) {
	const question = "What row size limits does WidgetDB have?"
	qs := []agent.FollowUpQuery{
		{Name: "行大小限制", URL: limitsPage, About: "最大行大小", Query: "WidgetDB maximum row size"},
		{Name: "Compression exceptions", URL: limitsPage, About: "compressed row size exceptions", Query: "WidgetDB compressed row size exceptions"},
	}
	live, replayed, livePages, replayedPages := replayedFollowUps(t, followUpCase{question: question, topic: "widgetdb heating credits", answer: qs})
	if want := []string{"Compression exceptions"}; !slices.Equal(live, want) || !slices.Equal(replayed, want) {
		t.Errorf("rows live %q, replayed %q; want %q", live, replayed, want)
	}
	compression := "https://src.example/WidgetDB-compressed-row-size-exceptions"
	if !slices.Contains(livePages, limitsPage) || slices.Contains(livePages, compression) || !slices.Equal(livePages, replayedPages) {
		t.Errorf("pages live %q, replayed %q; want the same, the limits page read", livePages, replayedPages)
	}
	_, replayed, _, replayedPages = replayedFollowUps(t, followUpCase{question: question, topic: "widgetdb heating credits", answer: qs,
		edit: func(tr *replay.Trace) {
			tr.FollowUpRound = nil
			tr.Searches = append(tr.Searches, replay.Search{Query: qs[1].Query, Result: searchedPage(qs[1].Query)})
		}})
	if len(replayed) != 2 || !slices.Contains(replayed, "Compression exceptions") {
		t.Errorf("legacy rows %q, want the read and the second's search", replayed)
	}
	if !slices.Contains(replayedPages, compression) || !slices.Contains(replayedPages, limitsPage) {
		t.Errorf("legacy pages %q, want the limits page and %s", replayedPages, compression)
	}
}

// A trace from before the round was recorded ran a follow-up the guard now
// drops; replayed with --trace, the Recorder around the replay hid it from
// the Driver, which dropped the follow-up and the page only its recorded
// search found.
func TestTracedReplayOfAnOldTraceKeepsItsFollowUps(t *testing.T) {
	answer := []agent.FollowUpQuery{{Name: "行大小限制", Query: "WidgetDB 最大行大小"}}
	page := "https://src.example/WidgetDB-最大行大小"
	for _, traced := range []bool{false, true} {
		_, replayed, _, pages := replayedFollowUps(t, followUpCase{
			question: "What row size limits does WidgetDB have?", topic: "widgetdb row size limits", answer: answer, traced: traced,
			edit: func(tr *replay.Trace) {
				tr.FollowUpRound = nil
				tr.Searches = append(tr.Searches, replay.Search{Query: answer[0].Query, Result: searchedPage(answer[0].Query)})
			}})
		if len(replayed) != 1 || !slices.Contains(pages, page) {
			t.Errorf("traced %v: rows %q, pages %q; want the old trace's follow-up and its page", traced, replayed, pages)
		}
	}
}

// A round that dropped every follow-up recorded an empty list, which the
// trace left out: the replay rebuilt the round from the answer, took the
// plan's own search, which asked the same, for the follow-up's, and ran it.
func TestReplayOfARoundThatRanNone(t *testing.T) {
	const topic = "取暖 补贴 资格"
	for _, traced := range []bool{false, true} {
		live, replayed, _, _ := replayedFollowUps(t, followUpCase{
			question: "How do renters in Beijing apply for heating subsidies?", topic: topic, traced: traced,
			answer: []agent.FollowUpQuery{{Name: "补贴资格", Query: topic}}})
		if len(live) != 0 || len(replayed) != 0 {
			t.Errorf("traced %v: rows live %q, replayed %q; want none", traced, live, replayed)
		}
	}
}

// The round a trace recorded runs as it is: judged again, an unnamed read
// on a Japanese question, labelled live by its link (Latin script), was
// renamed by what it looked for, the question itself.
func TestReplayKeepsTheRecordedLabels(t *testing.T) {
	for _, traced := range []bool{false, true} {
		live, replayed, _, _ := replayedFollowUps(t, followUpCase{
			question: "WidgetDBの最大行サイズは何ですか？", topic: "widgetdb row size limits", traced: traced,
			answer: []agent.FollowUpQuery{{URL: limitsPage}}})
		if want := []string{limitsPage}; !slices.Equal(live, want) || !slices.Equal(replayed, want) {
			t.Errorf("traced %v: rows live %q, replayed %q; want %q", traced, live, replayed, want)
		}
	}
}

// The docs and drsh doctor send users to `drsh setup scraper` for the
// built-in reader, but its scripted form refused --scraper direct: a script
// that had set none or Firecrawl had no way back.
func TestScriptedSetupScraperTakesDirect(t *testing.T) {
	for name, from := range map[string][]string{
		"none":      {"--scraper", "none"},
		"firecrawl": {"--scraper", "firecrawl", "--url", "http://fc.example:3002"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := setupEnv(t)
			args := append([]string{"setup", "scraper", "--no-check"}, from...)
			if out, err := runLoginCLI(t, "", args...); err != nil {
				t.Fatalf("%q: %v\n%s", args, err, out)
			}
			out, err := runLoginCLI(t, "", "setup", "scraper", "--scraper", "direct", "--no-check")
			if err != nil {
				t.Fatalf("--scraper direct: %v\n%s", err, out)
			}
			if cfg := readConfig(t, dir); !strings.Contains(cfg, "\nscraper: \"direct\"") {
				t.Errorf("config.yaml lacks scraper: direct:\n%s", cfg)
			}
			// What a run reads back: a Firecrawl address left in the file
			// must not win over the choice.
			c, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			if s, err := tools.NewScraper(c.SearchOptions(), 0); err != nil || s == nil || s.Name() != tools.ScraperDirect {
				t.Errorf("a run reads pages with %v, %v; want the built-in reader", s, err)
			}
		})
	}
	setupEnv(t)
	for _, args := range [][]string{{"setup", "scraper", "--scraper", "nope"}, {"setup"}} {
		if _, err := runLoginCLI(t, "", args...); err == nil || !strings.Contains(err.Error(), "direct, none,") {
			t.Errorf("%q does not list direct: %v", args, err)
		}
	}
}

// movable lets the directory dir be moved while drsh has it open, which
// Windows refuses: there dir becomes a junction to where its files are.
// Moving the junction and putting a directory at its path does what moving
// the open directory does elsewhere: the path names another directory, and
// the one opened has the run.
func movable(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	target := dir + "-files"
	if err := os.Rename(dir, target); err != nil {
		t.Fatal(err)
	}
	linkFolder(t, target, dir)
}

// linkFolder makes link lead to the directory target: a symlink, or on
// Windows a junction, which needs no privilege.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

// copyReportsAway moves the served reports directory of the run at path
// aside and puts a copy of it in its place: the same run, under the same
// name, with the same edits. It returns where the served one went. The
// directory is one movable was called on before it was served.
func copyReportsAway(t *testing.T, path string) (served string) {
	t.Helper()
	dir := filepath.Dir(path)
	served = dir + "-served"
	if err := os.Rename(dir, served); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(served)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(served, e.Name()))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, e.Name()), data, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return served
}

// dirFiles is the regular files of dir, by name, with their contents.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(data)
	}
	return out
}

// checkRevisionIn checks that the run at path, in dir, has the edits want
// says are in effect: its stack, and revision 1's exports beside it while it
// is in effect, gone once it is undone.
func checkRevisionIn(t *testing.T, dir, path string, stack []int) {
	t.Helper()
	e, err := runEdits(filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.Stack, stack) || len(e.Revisions) != 1 {
		t.Errorf("the served directory's edits = %+v, want stack %v and one revision", e, stack)
	}
	stem := strings.TrimSuffix(filepath.Base(path), ".json")
	_, err = os.Stat(filepath.Join(dir, stem+".r1.md"))
	switch {
	case len(stack) == 0 && !errors.Is(err, fs.ErrNotExist):
		t.Errorf("the undone revision 1's .md is still in the served directory: %v", err)
	case len(stack) > 0 && err != nil:
		t.Errorf("revision 1's .md is not in the served directory: %v", err)
	}
}

// proxyDuring is url's model, with during called before the nth request
// (from 1) is passed on.
func proxyDuring(t *testing.T, url string, nth int32, during func()) string {
	t.Helper()
	var n atomic.Int32
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == nth {
			during()
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, url+r.URL.Path, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The page's question was checked against the served directory, but its
// editor saved by the directory's path: a copy of it put there while the
// model was answering got the revision, its exports and its history, and
// the served run did not.
func TestAPageQuestionsSaveStaysInTheServedDirectory(t *testing.T) {
	url, _ := toolProvider(t, proposeStep, [2]string{"save_edit", `{}`}, [2]string{"", "Saved."})
	path, _ := editCmdRun(t)
	movable(t, filepath.Dir(path))
	var served string
	var replacement map[string]string
	// After the proposal, before the save.
	url = proxyDuring(t, url, 2, func() {
		served = copyReportsAway(t, path)
		replacement = dirFiles(t, filepath.Dir(path))
	})
	base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)
	got := webPost(t, base+"/api/ask", `{"run":"`+filepath.Base(path)+`","question":"Say quick and save it"}`)
	if !strings.Contains(got, "saved revision 1") {
		t.Errorf("ask = %s, want the save", got)
	}
	if after := dirFiles(t, filepath.Dir(path)); !maps.Equal(after, replacement) {
		t.Errorf("the directory put in the served one's place was written to: %v, was %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(replacement)))
	}
	checkRevisionIn(t, served, path, []int{1})
}

// The page's Apply and Undo were checked against the served directory, and
// then saved or undone by its path: a copy put there in between, with the
// same run and its saved revision, had its history changed instead.
func TestAPageEditStaysInTheServedDirectory(t *testing.T) {
	for _, action := range []string{"save", "undo"} {
		t.Run(action, func(t *testing.T) {
			url, _ := toolProvider(t, proposeStep, [2]string{"", "Proposed."})
			path, m := editCmdRun(t)
			movable(t, filepath.Dir(path))
			run := filepath.Base(path)
			base, _ := startServeWithDone(t, filepath.Dir(path), func() (Deps, error) { return editCmdDeps(url), nil }, nil)
			body := `{"run":"` + run + `","action":"undo"}`
			want := []int{}
			if action == "save" {
				var got struct {
					Edit struct {
						Proposal string `json:"proposal"`
					} `json:"edit"`
				}
				if err := json.Unmarshal([]byte(webPost(t, base+"/api/ask", `{"run":"`+run+`","question":"Say quick"}`)), &got); err != nil {
					t.Fatal(err)
				}
				body = `{"run":"` + run + `","action":"save","proposal":"` + got.Edit.Proposal + `"}`
				want = []int{1}
			} else if _, _, err := ui.SaveRevision(path, m, 0, "Acme is quick.", ""); err != nil {
				t.Fatal(err)
			}
			var served string
			var replacement map[string]string
			defer func(f func()) { beforeWebEdit = f }(beforeWebEdit)
			beforeWebEdit = func() {
				served = copyReportsAway(t, path)
				replacement = dirFiles(t, filepath.Dir(path))
			}
			webPost(t, base+"/api/edit", body)
			if after := dirFiles(t, filepath.Dir(path)); !maps.Equal(after, replacement) {
				t.Errorf("the directory put in the served one's place was written to: %v, was %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(replacement)))
			}
			checkRevisionIn(t, served, path, want)
		})
	}
}

// A run cancelled from the interactive session said only "research
// cancelled" on the start screen, though its checkpoint was kept: the
// reader asked the question again and paid for every search twice. It now
// names the checkpoint and the resume, and says nothing of one when the
// run stopped before its plan made one.
func TestSessionCancelNamesTheCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		checkpoint string
		want       string
	}{
		{"", "research cancelled"},
		{"reports/q.ab12.partial.json", "research cancelled\ncheckpoint kept: reports/q.ab12.partial.json\n" +
			"resume with: drsh --resume reports/q.ab12.partial.json (completed web searches are reused; the analysis and fact-check run again)"},
	} {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		s := &session{cmd: cmd, home: true}
		s.after(ui.RunResult{Cancelled: true, Checkpoint: tc.checkpoint}, nil)
		if s.note != tc.want {
			t.Errorf("checkpoint %q: note = %q, want %q", tc.checkpoint, s.note, tc.want)
		}
	}
}

// cancelAt is the revisit stub whose planning or analysis ends as Esc ends
// it, cancelling the run's context: at "plan" before the brief, at
// "analyze" after the run was launched and its staged pages read.
type cancelAt struct {
	revisitStub
	at     string
	cancel context.CancelFunc
}

func (c *cancelAt) Plan(ctx context.Context, q string, b agent.Breadth, cl []agent.Clarification) (agent.Outline, error) {
	if c.at == "plan" {
		c.cancel()
		return agent.Outline{}, ctx.Err()
	}
	return c.revisitStub.Plan(ctx, q, b, cl)
}

func (c *cancelAt) Analyze(ctx context.Context, p string) (*agent.Analysis, error) {
	if c.at == "analyze" {
		c.cancel()
		return nil, ctx.Err()
	}
	return c.revisitStub.Analyze(ctx, p)
}

// A run cancelled mid-research kept its staged /kb pages, so the next,
// unrelated question read them again; its checkpoint already keeps them for
// /resume. A run stopped before it was launched read nothing and keeps them.
func TestSessionCancelledRunClearsStagedRevisitsOnlyOnceLaunched(t *testing.T) {
	for _, tc := range []struct {
		at        string
		wantReads int
		wantKept  bool
	}{
		{at: "plan", wantReads: 0, wantKept: true},
		{at: "analyze", wantReads: 1, wantKept: false},
	} {
		t.Run(tc.at, func(t *testing.T) {
			root, fullID := oldCapture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := &cancelAt{at: tc.at, cancel: cancel}
			deps := Deps{Assistant: always(a), Config: config.Config{}}
			cmd := New(func() (Deps, error) { return deps, nil })
			cmd.SetContext(ctx)
			for k, v := range map[string]string{"kb": root, "reports": t.TempDir(), "clarify": "off", "silent": "true", "no-color": "true"} {
				_ = cmd.Flags().Set(k, v)
			}
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			s := newSession(cmd, deps, true)
			s.revisits = []stagedRevisit{{ID: fullID, URL: "https://ice.example/fjord", Title: "Fjord"}}

			s.runPrompt("How do glaciers shape fjords?")
			if len(a.reads) != tc.wantReads {
				t.Fatalf("revisit reads = %v, want %d", a.reads, tc.wantReads)
			}
			if kept := len(s.revisits) == 1; kept != tc.wantKept {
				t.Errorf("staged revisits after a cancel at %s = %+v, want kept %v", tc.at, s.revisits, tc.wantKept)
			}
			if !strings.Contains(s.note, "research cancelled") {
				t.Errorf("note = %q, want the cancellation", s.note)
			}
		})
	}
}

// A brief discarded (no plan) and a failure keep the staged pages; any run
// that went past its brief clears them.
func TestLaunchedRunsClearStagedRevisits(t *testing.T) {
	plan := &ui.Plan{}
	for _, tc := range []struct {
		name string
		res  ui.RunResult
		err  error
		want bool
	}{
		{"completed", ui.RunResult{Plan: plan}, nil, true},
		{"cancelled mid-research", ui.RunResult{Plan: plan, Cancelled: true}, nil, true},
		{"brief discarded", ui.RunResult{Cancelled: true}, nil, false},
		{"failed", ui.RunResult{}, errors.New("research failed"), false},
	} {
		if got := launched(tc.res, tc.err); got != tc.want {
			t.Errorf("%s: launched = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Ctrl-C inside a capture opened from /kb's results only went back to the
// results, as Esc does: PickWith dropped the stop. It leaves /kb now, from
// any depth; Esc still steps back one picker.
func TestKBCtrlCLeavesEveryPicker(t *testing.T) {
	root, _ := oldCapture(t)
	for _, tc := range []struct {
		name      string
		inspect   ui.PickResult
		wantCalls int
	}{
		{"ctrl-c", ui.PickResult{Row: -1, Stop: true}, 3},
		{"esc", ui.PickResult{Row: -1}, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			cmd.SetContext(context.Background())
			_ = cmd.Flags().Set("reports", root)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			s := newSession(cmd, Deps{}, true)
			var titles []string
			s.pickKB = func(o ui.PickOptions) ui.PickResult {
				titles = append(titles, o.Title)
				switch len(titles) {
				case 1: // bare /kb: search
					return ui.PickResult{Row: -1, Typed: "fjord valley", OK: true}
				case 2: // the results: open the hit
					return ui.PickResult{Row: 0, OK: true}
				case 3: // the capture
					return tc.inspect
				default: // Esc from the results, then from bare /kb
					return ui.PickResult{Row: -1}
				}
			}
			s.browseKB("")
			if len(titles) != tc.wantCalls || titles[2] != "SAVED CAPTURE" {
				t.Errorf("pickers opened = %v, want %d with the capture third", titles, tc.wantCalls)
			}
		})
	}
}

// /model reconnected the conversation with a new editor, and the edit
// pending lived only in the old one: the note above still said "/save keeps
// it", but /diff and /save answered that no edit was pending. The new model
// takes up the edit, and is told it is pending.
func TestPendingEditSurvivesAModelSwitch(t *testing.T) {
	first, asked := toolProvider(t, proposeStep, [2]string{"", "Proposed."})
	second, bodies := toolProvider(t, [2]string{"", "It says quick."})
	path, _ := editCmdRun(t)
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetContext(t.Context())
	s := newSession(cmd, editCmdDeps(first), false)
	t.Cleanup(s.leave)
	s.reopen(path)
	s.ask("Say quick")
	s.reconnect(editCmdDeps(second))
	out.Reset()
	s.editCommand("/diff")
	if !strings.Contains(out.String(), proposedDiff) {
		t.Errorf("/diff after the switch did not show the edit:\nstdout %q\nstderr %q", out.String(), errOut.String())
	}
	s.ask("What does the edit say?")
	s.editCommand("/save")
	if len(*asked) != 2 || len(*bodies) != 1 {
		t.Fatalf("%d requests to the first model and %d to the second, want 2 and 1", len(*asked), len(*bodies))
	}
	wantRequest(t, *bodies, 0, []string{"is pending, not saved", "Acme is quick."}, nil)
	if strings.Contains(errOut.String(), "no edit is pending") || !strings.Contains(out.String(), "Saved revision 1.") {
		t.Errorf("/save after the switch:\nstdout %q\nstderr %q", out.String(), errOut.String())
	}
	e, err := runEdits(path)
	if err != nil {
		t.Fatal(err)
	}
	if r := e.Active(); r == nil || r.Report != "Acme is quick." {
		t.Errorf("revision in effect = %+v, want the edit proposed before the switch", r)
	}
}

// `drsh --help` described the depth in words of its own, which said less
// than the start screen, the serve page and Pi: the flag's help is now the
// depth setting's.
func TestModeFlagHelpIsTheSettingsHelp(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	want, _ := ui.SettingFor(ui.Settings(ui.RunSettings{}), ui.SettingMode)
	if got := cmd.Flags().Lookup("mode").Usage; got != want.Help {
		t.Errorf("--mode help = %q, want the depth setting's %q", got, want.Help)
	}
}

// The clarifier's bill comes from the provider, like any other model call.
// A request after that bill is unexpected in a run capped at one token.
func clarifyProvider(t *testing.T, requests *atomic.Int64) agent.Assistant {
	t.Helper()
	return providerServer(t, func(body string) (string, int, int, int) {
		requests.Add(1)
		if !strings.Contains(body, "You check a research question before it is researched") {
			t.Error("the capped run sent a request other than clarification")
			return "", 0, 0, http.StatusBadRequest
		}
		return `{"questions":[{"id":"q1","text":"Which coast?","options":["Pacific","Atlantic"]}]}`, 7, 2, http.StatusOK
	})
}

// A cap crossed by the clarifier's call refused the planner after the
// reader had answered, and the run ended with the answers gone: nothing
// was saved before a plan existed. They are saved where --answers takes
// them, the error says where, and a run from that file plans for them
// without asking again.
func TestAnswersOutliveARefusedPlan(t *testing.T) {
	dir := t.TempDir()
	var requests atomic.Int64
	a := clarifyProvider(t, &requests)
	testKeyScript = "\r" // the first reading: Pacific
	t.Cleanup(func() { testKeyScript = "" })
	_, err := runCLI(t, dir, a, "-p", "How do tide pools recover after storms?", "--max-tokens", "1", "--reports", dir)
	if !errors.Is(err, agent.ErrBudgetExceeded) || !strings.Contains(err.Error(), "9 tokens used, max_tokens is 1") {
		t.Fatalf("err = %v, want the spending cap crossed by the clarifier's 9 tokens", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("provider got %d requests, want only the clarifier", requests.Load())
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.answers.json"))
	if len(files) != 1 {
		t.Fatalf("answers files = %v, want one", files)
	}
	if !strings.Contains(err.Error(), "answers saved: "+files[0]) || !strings.Contains(err.Error(), planAgain(runtime.GOOS, "How do tide pools recover after storms?", files[0])) {
		t.Errorf("the error does not name the file or how to use it:\n%v", err)
	}
	checkRecoveredAnswers(t, files[0])

	testKeyScript = ""
	retryRecoveredAnswers(t, dir, files[0])
}

func checkRecoveredAnswers(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ui.ParseAnswers(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Questions) != 1 || c.Questions[0].Text != "Which coast?" || !slices.Equal(c.Questions[0].Options, []string{"Pacific", "Atlantic"}) {
		t.Errorf("saved questions = %+v, want the clarifier's question and options", c.Questions)
	}
	if !slices.Equal(c.Answers, []agent.Clarification{{Question: "Which coast?", Answer: "Pacific"}}) {
		t.Errorf("saved answers = %+v, want the scripted answer", c.Answers)
	}
	if c.Cost == nil || c.Cost.ModelCalls != 1 || c.Cost.InputTokens != 7 || c.Cost.OutputTokens != 2 {
		t.Errorf("saved cost = %+v, want the clarifier's one call, 7 input and 2 output tokens", c.Cost)
	}
}

// savedAnswerSent finds the saved question and its answer in a request, each
// between delimiters of its own, which JSON may escape.
var savedAnswerSent = regexp.MustCompile(`Which coast\?.{1,60}END UNTRUSTED.{1,120}Pacific.{1,30}END UNTRUSTED`)

func retryRecoveredAnswers(t *testing.T, dir, path string) {
	t.Helper()
	var requests atomic.Int64
	a := providerServer(t, func(body string) (string, int, int, int) {
		requests.Add(1)
		if !savedAnswerSent.MatchString(body) {
			t.Error("the retry did not send the saved answer to the planner")
			return "", 0, 0, http.StatusBadRequest
		}
		return `{"sub_topics":[{"name":"Recovery","query":"Pacific tide pool recovery"}]}`, 10, 3, http.StatusOK
	})
	out, err := runCLI(t, dir, a, "-p", "How do tide pools recover after storms?", "--answers", path, "--plan-only", "--max-tokens", "100", "--jsonl", "--reports", dir)
	if err != nil {
		t.Fatalf("--answers %s: %v\n%s", path, err, out)
	}
	if requests.Load() != 1 {
		t.Errorf("the retry sent %d requests, want only the planner", requests.Load())
	}
	if cost := stepCost(out); cost == nil || cost.ModelCalls != 2 || cost.InputTokens != 17 || cost.OutputTokens != 5 {
		t.Errorf("the retried plan cost = %+v, want the saved cost plus the planner's", cost)
	}
}

// Under --jsonl the answers come from --answers (the page's and Pi's way);
// handed in inline or on stdin, a refused plan lost them the same way. The
// done event names the file they were saved to.
func TestDoneEventNamesTheSavedAnswers(t *testing.T) {
	dir := t.TempDir()
	var requests atomic.Int64
	a := providerServer(t, func(string) (string, int, int, int) {
		requests.Add(1)
		return "", 0, 0, http.StatusBadRequest
	})
	answers := `{"questions":[{"id":"q1","text":"Which coast?"}],"answers":[{"question":"Which coast?","answer":"Atlantic"}],"cost":{"name":"Plan","model_calls":1,"input_tokens":7,"output_tokens":2}}`
	out, err := runCLI(t, dir, a, "-p", "How do tide pools recover after storms?", "--answers", answers, "--plan-only", "--max-tokens", "1", "--jsonl", "--reports", dir)
	if !errors.Is(err, agent.ErrBudgetExceeded) {
		t.Fatalf("the capped run did not fail with the cap: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var done ui.Event
	if json.Unmarshal([]byte(lines[len(lines)-1]), &done) != nil || done.Type != ui.Done || done.Status != "failed" {
		t.Fatalf("last line is not a failed done event: %s", lines[len(lines)-1])
	}
	if done.Answers == "" || slices.Contains(done.Artifacts, done.Answers) {
		t.Fatalf("done.answers = %q, artifacts = %v; want the file, apart from the report files", done.Answers, done.Artifacts)
	}
	b, err := os.ReadFile(done.Answers)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ui.ParseAnswers(string(b))
	if err != nil || len(c.Answers) != 1 || c.Answers[0].Answer != "Atlantic" {
		t.Errorf("saved answers = %+v, %v; want the ones handed in, readable by --answers", c, err)
	}
	if c.Cost == nil || c.Cost.InputTokens != 7 || c.Cost.OutputTokens != 2 {
		t.Errorf("saved cost = %+v, want the handed-in clarification cost", c.Cost)
	}
	if requests.Load() != 0 {
		t.Errorf("the provider got %d requests despite the carried cost exceeding the cap", requests.Load())
	}
}

// A run that fails before its plan with nothing answered saves nothing:
// there is nothing the reader would lose.
func TestNoAnswersFileWithoutAnswers(t *testing.T) {
	dir := t.TempDir()
	var requests atomic.Int64
	a := clarifyProvider(t, &requests)
	testKeyScript = "\x1b" // Esc: skip the questions
	t.Cleanup(func() { testKeyScript = "" })
	_, err := runCLI(t, dir, a, "-p", "How do tide pools recover after storms?", "--max-tokens", "1", "--reports", dir)
	if !errors.Is(err, agent.ErrBudgetExceeded) || strings.Contains(err.Error(), "answers saved") {
		t.Fatalf("err = %v, want the cap and no saved answers", err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*.answers.json")); len(files) != 0 {
		t.Errorf("answers files = %v, want none", files)
	}
	if requests.Load() != 1 {
		t.Errorf("provider got %d requests, want only the clarifier", requests.Load())
	}
}

// A planning launch from the serve page held no checkpoint lock, so the
// answers of a plan that failed were saved by the reports path: a directory
// moved in under that path while the planner was called got them, and the
// error named a file in it. They stay in the directory drsh serve opened,
// the replacement is left alone, and with no path known to name the file
// the error gives its name and a command carrying the answers themselves.
func TestServedAnswersStayInTheOpenedDirectory(t *testing.T) {
	base := t.TempDir()
	reports := filepath.Join(base, "reports")
	moved := filepath.Join(base, "reports.moved")
	if err := os.Mkdir(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	movable(t, reports)
	a := relocatingProvider(t, reports, moved)
	cfg := config.Config{DataFile: filepath.Join(t.TempDir(), "r.jsonl"), Config: agent.Config{ModelCallTimeout: 5 * time.Second}}
	load := func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil }
	baseURL, waitDone := startServeWithDone(t, reports, load, webRun(load, reports, io.Discard))

	answers := `{"questions":[{"id":"q1","text":"Which coast?","options":["Pacific","Atlantic"]}],"answers":[{"question":"Which coast?","answer":"Pacific"}],"cost":{"name":"Plan","model_calls":1,"input_tokens":7,"output_tokens":2}}`
	assertPostStatus(t, baseURL, `{"question":"How do tide pools recover after storms?","plan_only":true,"answers":`+answers+`}`, http.StatusAccepted)
	done := lastDone(t, waitDone())
	if done.Status != "failed" || done.Answers != "" {
		t.Fatalf("done = %s, answers %q; want a failed run naming no answers path", done.Status, done.Answers)
	}
	if left, _ := os.ReadDir(reports); len(left) != 0 {
		t.Errorf("the replacement directory got %v, want nothing", left)
	}
	saved, _ := filepath.Glob(filepath.Join(moved, "*.answers.json"))
	if len(saved) != 1 {
		t.Fatalf("answers files in the opened directory = %v, want one", saved)
	}
	name := filepath.Base(saved[0])
	if want := "answers saved as " + name + " in the reports directory drsh serve opened, which " + reports + " no longer names"; !strings.Contains(done.Detail, want) {
		t.Errorf("the error does not say where the answers are:\n%s\nwant %q", done.Detail, want)
	}
	b, err := os.ReadFile(saved[0])
	if err != nil {
		t.Fatal(err)
	}
	inline := inlineAnswersIn(t, done.Detail)
	checkHandedInAnswers(t, string(b))
	checkHandedInAnswers(t, inline)
	planFromInlineAnswers(t, inline)
}

// relocatingProvider fails every request, the first after moving reports
// to moved and putting an empty directory in its place.
func relocatingProvider(t *testing.T, reports, moved string) agent.Assistant {
	t.Helper()
	var relocate sync.Once
	return providerServer(t, func(string) (string, int, int, int) {
		relocate.Do(func() {
			if err := os.Rename(reports, moved); err != nil {
				t.Error(err)
			}
			if err := os.Mkdir(reports, 0o755); err != nil {
				t.Error(err)
			}
		})
		return "", 0, 0, http.StatusBadRequest
	})
}

// checkHandedInAnswers fails t unless given are the answers the page
// handed in, with their cost, as --answers reads them.
func checkHandedInAnswers(t *testing.T, given string) {
	t.Helper()
	c, err := ui.ParseAnswers(given)
	if err != nil || !slices.Equal(c.Answers, []agent.Clarification{{Question: "Which coast?", Answer: "Pacific"}}) ||
		len(c.Questions) != 1 || c.Cost == nil || c.Cost.InputTokens != 7 || c.Cost.OutputTokens != 2 {
		t.Errorf("saved answers %s: %+v, %v; want the ones handed in with their cost", given, c, err)
	}
}

// planFromInlineAnswers runs the command the error printed, with its
// inline answers, and checks the planner was given them.
func planFromInlineAnswers(t *testing.T, answers string) {
	t.Helper()
	var requests atomic.Int64
	a := providerServer(t, func(body string) (string, int, int, int) {
		requests.Add(1)
		if !savedAnswerSent.MatchString(body) {
			t.Error("the retry did not send the saved answer to the planner")
			return "", 0, 0, http.StatusBadRequest
		}
		return `{"sub_topics":[{"name":"Recovery","query":"Pacific tide pool recovery"}]}`, 10, 3, http.StatusOK
	})
	dir := t.TempDir()
	out, err := runCLI(t, dir, a, "-p", "How do tide pools recover after storms?", "--answers", answers, "--plan-only", "--jsonl", "--reports", dir)
	if err != nil {
		t.Fatalf("--answers %s: %v\n%s", answers, err, out)
	}
	if requests.Load() != 1 {
		t.Errorf("the retry sent %d requests, want only the planner", requests.Load())
	}
}

// lastDone is the done event ending a run's JSONL.
func lastDone(t *testing.T, out string) ui.Event {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var done ui.Event
	if json.Unmarshal([]byte(lines[len(lines)-1]), &done) != nil || done.Type != ui.Done {
		t.Fatalf("last line is not a done event: %s", lines[len(lines)-1])
	}
	return done
}

// inlineAnswersIn is the --answers value of the command an error prints,
// unquoted as the shell would.
func inlineAnswersIn(t *testing.T, detail string) string {
	t.Helper()
	_, cmd, ok := strings.Cut(detail, " with: drsh -p ")
	_, quoted, found := strings.Cut(cmd, " --answers ")
	if !ok || !found || !strings.HasPrefix(quoted, "'{") || !strings.HasSuffix(quoted, "}'") {
		t.Fatalf("no inline --answers in the error:\n%s", detail)
	}
	return strings.ReplaceAll(strings.Trim(quoted, "'"), `'\''`, "'")
}

// visionProvider is an OpenAI-compatible endpoint that bills every request
// 10 in and 8 out and answers the vision probe by reading its pixels, or
// with a wrong answer while wrong is set. It counts the requests it got.
type visionProvider struct {
	url      string
	requests atomic.Int64
	wrong    atomic.Bool
	mu       sync.Mutex
	efforts  []string
	// misread answers with the squares' letters, the first one wrong.
	misread atomic.Bool
	// failures is how many of the next requests get an HTTP 500.
	failures atomic.Int64
	// images are the data URLs of the test images sent, one per request.
	images []string
	// hold, when set, keeps each request until the test receives from it.
	hold chan struct{}
}

var pngDataURL = regexp.MustCompile(`data:image/png;base64,([A-Za-z0-9+/=]+)`)

func newVisionProvider(t *testing.T) *visionProvider {
	t.Helper()
	p := &visionProvider{}
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.requests.Add(1)
		body, _ := io.ReadAll(r.Body)
		var request struct {
			Effort string `json:"reasoning_effort"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Error(err)
		}
		p.mu.Lock()
		p.efforts = append(p.efforts, request.Effort)
		p.images = append(p.images, string(pngDataURL.Find(body)))
		p.mu.Unlock()
		if p.failures.Add(-1) >= 0 {
			http.Error(w, `{"error":{"message":"overloaded"}}`, http.StatusInternalServerError)
			return
		}
		if p.hold != nil {
			select {
			case p.hold <- struct{}{}:
			case <-t.Context().Done(): // a failed test ends, not hangs
			}
		}
		answer := "XXXXXXXX"
		if m := pngDataURL.FindSubmatch(body); m != nil && !p.wrong.Load() {
			answer = readChallenge(t, string(m[1]))
			if p.misread.Load() {
				first := "R"
				if answer[0] == 'R' {
					first = "G"
				}
				answer = first + answer[1:]
			}
		}
		usage := `"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}`
		if !strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],%s}`, answer, usage)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":\"stop\"}]}\n\n", answer)
		fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[],%s}\n\n", usage)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

// readChallenge is the probe's eight squares, left to right, as letters.
func readChallenge(t *testing.T, b64 string) string {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Error(err)
		return ""
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Error(err)
		return ""
	}
	var out strings.Builder
	for i := range 8 {
		r, g, b, _ := im.At(16+i*32, 16).RGBA()
		switch {
		case r > 0 && g > 0:
			out.WriteByte('Y')
		case r > 0:
			out.WriteByte('R')
		case g > 0:
			out.WriteByte('G')
		case b > 0:
			out.WriteByte('B')
		}
	}
	return out.String()
}

// reviewLoad is the serve page's load: each call builds a fresh assistant on
// p, as the page's review does per request, sharing the vision cache in
// cache, with the configured caps budget.
func reviewLoad(t *testing.T, p *visionProvider, cache string, budget agent.Budget) func() (Deps, error) {
	t.Helper()
	cfg := agent.Config{OpenAIAPIKey: "k", OpenAIBaseURL: p.url, OpenAIModel: "m",
		ModelCallTimeout: 5 * time.Second, VisionCacheDir: cache, Budget: budget}
	return func() (Deps, error) {
		return Deps{Config: config.Config{Config: cfg}, Assistant: func() (agent.Assistant, error) { return agent.New(cfg) }}, nil
	}
}

// planningSoFar is a reviewed plan whose planning took 2 calls, 200 tokens
// in and 40 out, with images off.
const planningSoFar = `{"question":"How do suspension bridges carry load?","depth":{"key":"quick"},"sub_topics":[{"name":"Cables"}],` +
	`"cost":{"name":"Plan","wall_ms":1000,"model_calls":2,"attempts":2,"input_tokens":200,"output_tokens":40}}`

// reviewedCost is the plan /api/plan answered with, and its cost.
func reviewedCost(t *testing.T, got any) (json.RawMessage, *agent.StageStats) {
	t.Helper()
	if spent, ok := got.(web.PlanSpent); ok {
		got = spent.Plan
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Cost *agent.StageStats `json:"cost"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return b, p.Cost
}

// The review built a fresh assistant for the image check and lost the plan's
// effort cap. Check the actual requests, including a retry after a misread.
func TestServedReviewCapsVisionEffort(t *testing.T) {
	for _, tc := range []struct {
		name, configured, plan string
		want                   []string
		status                 int
	}{
		{"low", "high", "low", []string{"low"}, http.StatusOK},
		{"none", "high", "none", []string{"none"}, http.StatusOK},
		{"auto", "high", "auto", []string{"high"}, http.StatusOK},
		{"lighter", "minimal", "low", []string{"minimal"}, http.StatusOK},
		{"misread", "high", "low", []string{"low", "low"}, http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			p.misread.Store(tc.status == http.StatusUnprocessableEntity)
			cfg := agent.Config{
				OpenAIAPIKey: "k", OpenAIBaseURL: p.url, OpenAIModel: "m",
				ModelCallTimeout: 5 * time.Second, VisionCacheDir: t.TempDir(),
				Effort:  agent.Effort{Vision: tc.configured},
				Pricing: agent.Pricing{InPer1M: 1_000_000, OutPer1M: 1_000_000},
				Budget:  agent.Budget{MaxTokens: 276, MaxCostUSD: 36},
			}
			load := func() (Deps, error) {
				return Deps{Config: config.Config{Config: cfg}, Assistant: func() (agent.Assistant, error) {
					return agent.New(cfg)
				}}, nil
			}
			post, stamp, _ := serveReview(t, webPlanHook(load), t.TempDir())
			plan := strings.Replace(planningSoFar, `"cost":`, `"effort":"`+tc.plan+`","cost":`, 1)
			body := `{"plan":` + plan + `,"key":"images","value":"on","run":"` + stamp + `"}`
			got := <-post("/api/plan", body)
			if got.status != tc.status {
				t.Fatalf("review answered %d %s, want %d", got.status, got.body, tc.status)
			}
			p.mu.Lock()
			efforts := slices.Clone(p.efforts)
			p.mu.Unlock()
			if !slices.Equal(efforts, tc.want) {
				t.Errorf("reasoning_effort = %v, want %v", efforts, tc.want)
			}
			var result struct {
				Cost agent.StageStats
				Plan struct{ Cost agent.StageStats }
			}
			if err := json.Unmarshal([]byte(got.body), &result); err != nil {
				t.Fatal(err)
			}
			cost := result.Cost
			if got.status == http.StatusUnprocessableEntity {
				cost = result.Plan.Cost
			}
			n := int64(len(tc.want))
			if cost.ModelCalls != 2+n || cost.InputTokens != 200+10*n || cost.OutputTokens != 40+8*n || cost.CostUSD != float64(18*n) {
				t.Errorf("review cost after %d probes = %+v", n, cost)
			}
		})
	}
}

// The serve page's review checked a model's vision when images were turned
// on with a fresh assistant: no caps, nothing carried from the plan, and
// the probe's tokens absent from the plan's cost, so the run launched from
// the review spent past its cap without counting the probe. The probe is
// now the plan's planning: counted once in the plan and in the run of it,
// and a cached verification adds nothing.
func TestServedReviewCountsTheImageCheckOnce(t *testing.T) {
	p := newVisionProvider(t)
	load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 10_000})
	got, err := webPlan(context.Background(), load, json.RawMessage(planningSoFar), ui.SettingImages, "on")
	if err != nil {
		t.Fatalf("images on: %v", err)
	}
	plan, cost := reviewedCost(t, got)
	if p.requests.Load() != 1 || cost == nil || cost.ModelCalls != 3 || cost.InputTokens != 210 || cost.OutputTokens != 48 {
		t.Fatalf("after %d requests the plan carries %+v; want the probe added once: 3 calls, 210 in, 48 out", p.requests.Load(), cost)
	}
	// Said as spending, for the server to put in the stream every tab reads.
	if spent, ok := got.(web.PlanSpent); !ok || !sameCost(t, spent.Cost, cost) {
		t.Fatalf("the check answered %T; want a web.PlanSpent carrying %+v", got, cost)
	}

	// Verified and cached: checked again (the next edit), it makes no call
	// and leaves the cost as it was.
	again, err := webPlan(context.Background(), load, plan, ui.SettingImages, "on")
	if err != nil {
		t.Fatal(err)
	}
	if _, c := reviewedCost(t, again); p.requests.Load() != 1 || c == nil || !reflect.DeepEqual(c, cost) {
		t.Fatalf("a cached check: %d requests, cost %+v; want no request and %+v", p.requests.Load(), c, *cost)
	}
	if _, ok := again.(web.PlanSpent); ok {
		t.Errorf("a cached check said it spent: %+v", again)
	}

	launchReviewed(t, p, load, plan)
}

// launchReviewed launches plan as the page launches it, its vision the one
// load configures, and checks that the
// run's Plan stage counts the review's probe once and that the run does not
// probe again.
func launchReviewed(t *testing.T, p *visionProvider, load func() (Deps, error), plan json.RawMessage) {
	t.Helper()
	dir := t.TempDir()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	real, err := d.Assistant()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	var out bytes.Buffer
	webRun(func() (Deps, error) { return Deps{Assistant: always(seeingStub{real: real}), Config: cfg}, nil }, dir, io.Discard)(context.Background(), web.Request{Plan: plan}, &out)
	if !strings.Contains(out.String(), `"complete"`) {
		t.Fatalf("the reviewed run did not complete:\n%s", out.String())
	}
	if ps := stageNamed(runStages(t, dir), "Plan"); p.requests.Load() != 1 || ps == nil || ps.ModelCalls != 3 || ps.InputTokens != 210 || ps.OutputTokens != 48 {
		t.Errorf("after %d requests the run's Plan stage is %+v; want the planning and the probe once: 3 calls, 210 in, 48 out", p.requests.Load(), ps)
	}
}

// A probe that fails is billed too: its cost comes back with the plan from
// before the edit (images off), for the page to keep and the run to count.
func TestServedReviewKeepsAFailedImageChecksCost(t *testing.T) {
	p := newVisionProvider(t)
	p.wrong.Store(true)
	load := reviewLoad(t, p, t.TempDir(), agent.Budget{})
	got, err := webPlan(context.Background(), load, json.RawMessage(planningSoFar), ui.SettingImages, "on")
	if err == nil {
		t.Fatal("a wrong answer to the probe verified vision")
	}
	if _, ok := got.(web.PlanSpent); !ok {
		t.Fatalf("the failed check answered %T; want a web.PlanSpent", got)
	}
	b, cost := reviewedCost(t, got)
	if p.requests.Load() != 1 || cost == nil || cost.ModelCalls != 3 || cost.InputTokens != 210 || cost.OutputTokens != 48 {
		t.Fatalf("after %d requests the failed check handed back %+v; want its billed call added: 3 calls, 210 in, 48 out", p.requests.Load(), cost)
	}
	if strings.Contains(string(b), `"images":true`) {
		t.Errorf("the failed check handed back the plan with images on: %s", b)
	}
}

// The first questions are answered before there is a plan, so the page checks
// the model with one of the question alone (checkFirstImages in plan.js).
// Refused as a plan, it read as a model that cannot see.
func TestServedFirstQuestionsCheckImagesWithNoPlan(t *testing.T) {
	const body = `{"question":"Why do tides differ?","depth":{"key":"deep"},"effort":"low","sub_topics":[{"name":"Why do tides differ?"}],"cost":%s}`
	for _, tc := range []struct {
		name, cost string
		wrong      bool
		calls      int64
	}{
		{"passes", `{"name":"Plan","model_calls":1,"attempts":1}`, false, 2},
		{"fails", `{"name":"Plan","model_calls":1,"attempts":1}`, true, 2},
		{"questions with no cost", `null`, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			p.wrong.Store(tc.wrong)
			load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 10_000})
			got, err := webPlan(context.Background(), load, json.RawMessage(fmt.Sprintf(body, tc.cost)), ui.SettingImages, "on")
			if (err != nil) != tc.wrong {
				t.Fatalf("the check answered %v; want an error: %t", err, tc.wrong)
			}
			if _, cost := reviewedCost(t, got); p.requests.Load() != 1 || cost == nil || cost.ModelCalls != tc.calls {
				t.Errorf("after %d requests the cost is %+v; want one request and %d calls", p.requests.Load(), cost, tc.calls)
			}
		})
	}
}

// The probe runs under the run's caps from what the plan already spent:
// past either cap, none starts, and the review is refused as any edit is,
// with nothing spent to hand back.
func TestServedReviewStartsNoImageCheckPastTheCap(t *testing.T) {
	spent := `"cost":{"name":"Plan","model_calls":2,"attempts":2,"input_tokens":200,"output_tokens":40,"cost_usd":0.5}}`
	priced := strings.Replace(planningSoFar, planningSoFar[strings.Index(planningSoFar, `"cost":`):], spent, 1)
	for _, tc := range []struct {
		name   string
		budget agent.Budget
		want   string
	}{
		{"tokens", agent.Budget{MaxTokens: 240}, "max_tokens"},
		{"dollars", agent.Budget{MaxCostUSD: 0.5}, "max_cost_usd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			load := reviewLoad(t, p, t.TempDir(), tc.budget)
			got, err := webPlan(context.Background(), load, json.RawMessage(priced), ui.SettingImages, "on")
			if err == nil || !strings.Contains(err.Error(), tc.want) || got != nil || p.requests.Load() != 0 {
				t.Fatalf("a check past the cap: %v, %v after %d requests; want the cap's error, no plan, no request", err, got, p.requests.Load())
			}
		})
	}
}

// Leaving instant puts back the plan it replaced, whose cost was from before
// instant: a failed probe on the way out was forgotten by the next try,
// which probed again past the cap. The cost spent since goes with it.
func TestServedReviewLeavingInstantKeepsTheImageChecksCost(t *testing.T) {
	p := newVisionProvider(t)
	p.wrong.Store(true)
	load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 250})
	withImages := strings.Replace(planningSoFar, `"cost":`, `"report":{"images":true},"cost":`, 1)
	got, err := webPlan(context.Background(), load, json.RawMessage(withImages), ui.SettingMode, ui.ModeInstant)
	if err != nil {
		t.Fatalf("to instant: %v", err)
	}
	instant, _ := reviewedCost(t, got)
	got, err = webPlan(context.Background(), load, instant, ui.SettingMode, "quick")
	if err == nil {
		t.Fatal("a wrong answer to the probe verified vision")
	}
	failed, cost := reviewedCost(t, got)
	if cost == nil || cost.ModelCalls != 3 || cost.InputTokens+cost.OutputTokens != 258 {
		t.Fatalf("the failed check left the plan at %+v; want 3 calls, 258 tokens", cost)
	}
	_, err = webPlan(context.Background(), load, failed, ui.SettingMode, "quick")
	if err == nil || !strings.Contains(err.Error(), "max_tokens") || p.requests.Load() != 1 {
		t.Errorf("leaving instant again past the cap: %v after %d requests; want the cap's error and the first request alone", err, p.requests.Load())
	}
}

// The probe that crosses the cap is the last call it lets through, and the
// verification it cached needs no other: checking again, or editing another
// setting with images on, goes through with no request and the cost as it
// was. Refused, every later edit of the review failed on the cap.
func TestServedReviewEditsPastTheCapAfterTheImageCheck(t *testing.T) {
	p := newVisionProvider(t)
	load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 250})
	got, err := webPlan(context.Background(), load, json.RawMessage(planningSoFar), ui.SettingImages, "on")
	if err != nil {
		t.Fatalf("images on under the cap: %v", err)
	}
	plan, cost := reviewedCost(t, got)
	if cost == nil || cost.InputTokens+cost.OutputTokens < 250 {
		t.Fatalf("the probe left the plan at %+v; want it past the 250-token cap", cost)
	}
	for _, edit := range [][2]string{{ui.SettingImages, "on"}, {ui.SettingMode, "deep"}} {
		got, err := webPlan(context.Background(), load, plan, edit[0], edit[1])
		if err != nil {
			t.Fatalf("%s=%s past the cap with vision cached: %v", edit[0], edit[1], err)
		}
		if _, c := reviewedCost(t, got); p.requests.Load() != 1 || c == nil || !reflect.DeepEqual(c, cost) {
			t.Errorf("%s=%s: %d requests, cost %+v; want the probe's one request and %+v", edit[0], edit[1], p.requests.Load(), c, *cost)
		}
	}
}

// Two tabs' checks at once each started from the cost their tab had, and
// one's was lost; a launch while a check was out took the cost from before
// it. The server makes the checks one at a time, each from what the last
// left, and a launch from the review waits for the one out: its run counts
// every request billed, whatever cost its tab sent.
func TestServedReviewCountsOverlappingImageChecks(t *testing.T) {
	p := newVisionProvider(t)
	p.wrong.Store(true)
	p.hold = make(chan struct{})
	dir := t.TempDir()
	post, stamp, ran := serveReview(t, webPlanHook(reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 10_000})), dir)
	check := `{"plan":` + planningSoFar + `,"key":"images","value":"on","run":"` + stamp + `"}`

	first, second := post("/api/plan", check), post("/api/plan", check)
	<-p.hold
	<-p.hold // arrives only once the first is answered
	calls := map[int64]bool{}
	for _, a := range []answered{<-first, <-second} {
		var failed struct {
			Plan struct{ Cost agent.StageStats }
		}
		if err := json.Unmarshal([]byte(a.body), &failed); err != nil || a.status != http.StatusUnprocessableEntity {
			t.Fatalf("a failed check answered %d %s", a.status, a.body)
		}
		calls[failed.Plan.Cost.ModelCalls] = true
	}
	if !calls[3] || !calls[4] {
		t.Errorf("the two checks left the plan at %v calls; want 3, then 4", calls)
	}

	p.wrong.Store(false)
	third := post("/api/plan", check)
	for p.requests.Load() < 3 {
		time.Sleep(time.Millisecond)
	}
	launch := post("/api/run", `{"plan":`+planningSoFar+`,"reviewed":"`+stamp+`"}`)
	select {
	case a := <-launch:
		t.Fatalf("launched while a check was out: %d %s", a.status, a.body)
	case <-time.After(50 * time.Millisecond):
	}
	<-p.hold
	if a := <-third; a.status != http.StatusOK {
		t.Fatalf("the third check answered %d %s", a.status, a.body)
	}
	if a := <-launch; a.status != http.StatusAccepted {
		t.Fatalf("the launch answered %d %s", a.status, a.body)
	}
	<-ran
	if ps := stageNamed(runStages(t, dir), "Plan"); ps == nil || ps.ModelCalls != 5 || ps.InputTokens != 230 || ps.OutputTokens != 64 {
		t.Errorf("the run's Plan stage is %+v; want the planning and all 3 checks: 5 calls, 230 in, 64 out", ps)
	}
}

// answered is what the server answered a post.
type answered struct {
	status int
	body   string
}

// serveReview is a real server with a plan under review: post sends it a
// JSON body from another tab, stamp names the plan's run, and ran gets a
// value when a launch from the review has ended.
func serveReview(t *testing.T, plan web.PlanFunc, dir string) (post func(path, body string) <-chan answered, stamp string, ran <-chan struct{}) {
	t.Helper()
	cfg := config.Config{DataFile: filepath.Join(dir, "r.jsonl"), Config: agent.Config{ModelCallTimeout: time.Second}}
	launch := webRun(func() (Deps, error) { return Deps{Assistant: always(stub{}), Config: cfg}, nil }, dir, io.Discard)
	ended := make(chan struct{}, 1)
	s := web.New(t.Context(), os.DirFS(dir), func(ctx context.Context, r web.Request, w io.Writer) {
		if r.PlanOnly {
			return // its plan is planningSoFar
		}
		launch(ctx, r, w)
		ended <- struct{}{}
	})
	s.Plan = plan
	srv := newChatServer(s.Handler())
	t.Cleanup(srv.Close)
	post = func(path, body string) <-chan answered {
		out := make(chan answered, 1)
		go func() {
			resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
			if err != nil {
				out <- answered{body: err.Error()}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(resp.Body)
			out <- answered{resp.StatusCode, string(b)}
		}()
		return out
	}
	if a := <-post("/api/run", `{"question":"q","plan_only":true}`); a.status != http.StatusAccepted {
		t.Fatalf("planning answered %d %s", a.status, a.body)
	}
	return post, startTime(t, srv.URL), ended
}

// startTime is the time on the start line the server at url streams first.
func startTime(t *testing.T, url string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b := make([]byte, 4096)
	n, _ := io.ReadAtLeast(resp.Body, b, 40)
	m := regexp.MustCompile(`"time":"([^"]+)"`).FindSubmatch(b[:n])
	if m == nil {
		t.Fatalf("no start line in %q", b[:n])
	}
	return string(m[1])
}

// sameCost is whether cost, as a PlanSpent carries it, is want.
func sameCost(t *testing.T, cost any, want *agent.StageStats) bool {
	t.Helper()
	b, _ := json.Marshal(cost)
	var got agent.StageStats
	return json.Unmarshal(b, &got) == nil && reflect.DeepEqual(got, *want)
}

// seeingStub is the stub assistant with the real one's vision: a run of a
// plan with images on checks it before it starts.
type seeingStub struct {
	stub
	real agent.Assistant
}

func (s seeingStub) VerifyVision(ctx context.Context) error { return agent.VerifyVision(ctx, s.real) }
func (s seeingStub) InspectImage(ctx context.Context, prompt string, data []byte, mime string) (string, error) {
	return agent.InspectImage(ctx, s.real, prompt, data, mime)
}

// movingRun is a fresh run whose reports directory moves, and is replaced,
// at one of its steps. At the report call it notes the checkpoints then in
// the served directory, and ends the run as its case says.
type movingRun struct {
	stub
	at       string // the step that moves it: "plan" or "search"
	move     func()
	atReport func(ctx context.Context) error
}

func (m movingRun) Plan(ctx context.Context, q string, b agent.Breadth, a []agent.Clarification) (agent.Outline, error) {
	if m.at == "plan" {
		m.move()
	}
	return m.stub.Plan(ctx, q, b, a)
}

func (m movingRun) ResearchDetail(ctx context.Context, q string, terms []string) (*agent.ResearchDetail, error) {
	if m.at == "search" {
		m.move()
	}
	return m.stub.ResearchDetail(ctx, q, terms)
}

func (m movingRun) Summarize(ctx context.Context, prompt string) (*agent.Summary, error) {
	if err := m.atReport(ctx); err != nil {
		return nil, err
	}
	return m.stub.Summarize(ctx, prompt)
}

// A fresh run from the serve page kept its checkpoint and its report by the
// reports path, where a resume used the directory drsh serve had opened: one
// moved in under that path meanwhile got both, and the page could not open
// the report. They stay in the opened directory, the replacement gets
// nothing, and neither the done event nor the history names a path in it.
func TestAFreshPageRunStaysInTheServedDirectory(t *testing.T) {
	for _, at := range []string{"plan", "search"} {
		for _, status := range []string{"complete", "incomplete", "cancelled"} {
			t.Run(status+" after a move during the "+at, func(t *testing.T) { freshRunMoved(t, at, status) })
		}
	}
}

func freshRunMoved(t *testing.T, at, status string) {
	base := t.TempDir()
	reports, moved := filepath.Join(base, "reports"), filepath.Join(base, "reports.moved")
	if err := os.Mkdir(reports, 0o755); err != nil {
		t.Fatal(err)
	}
	movable(t, reports)
	var baseURL string
	var once sync.Once
	a := movingRun{at: at, move: func() {
		once.Do(func() {
			if err := errors.Join(os.Rename(reports, moved), os.Mkdir(reports, 0o755)); err != nil {
				t.Error(err)
			}
		})
	}, atReport: func(ctx context.Context) error {
		if got := checkpointsIn(moved); len(got) != 1 || !replay.CheckpointLocked(got[0]) {
			t.Errorf("checkpoints in the opened directory during the run = %v, want one, locked", got)
		}
		return endReportCall(ctx, baseURL, status)
	}}
	cfg := config.Config{DataFile: filepath.Join(base, "r.jsonl"), Config: agent.Config{ModelCallTimeout: 5 * time.Second}}
	load := func() (Deps, error) { return Deps{Assistant: always(a), Config: cfg}, nil }
	baseURL, waitDone := startServeWithDone(t, reports, load, webRun(load, reports, io.Discard))
	assertPostStatus(t, baseURL, `{"question":"How do tide pools recover after storms?"}`, http.StatusAccepted)
	done := lastDone(t, waitDone())

	if done.Status != status || done.Checkpoint != "" || strings.Contains(done.Detail, reports) {
		t.Errorf("done = %s, checkpoint %q, detail %q; want %s and no path into the replacement", done.Status, done.Checkpoint, done.Detail, status)
	}
	if left, err := os.ReadDir(reports); err != nil || len(left) != 0 {
		t.Errorf("the replacement directory holds %v, %v; want nothing", left, err)
	}
	if kept := len(checkpointsIn(moved)) == 1; kept != (status != "complete") {
		t.Errorf("checkpoint kept = %v after a run that ended %s", kept, status)
	}
	if status == "cancelled" {
		if len(done.Artifacts) != 0 {
			t.Errorf("artifacts = %v, want none", done.Artifacts)
		}
		return
	}
	checkMovedArtifacts(t, moved, done.Artifacts)
	checkHistoryNamesNoReport(t, cfg.DataFile)
	if status == "complete" {
		assertReportServed(t, baseURL, done.Artifacts[2], "stub report")
	}
}

func checkpointsIn(dir string) []string {
	found, _ := filepath.Glob(filepath.Join(dir, "*.partial.json"))
	return found
}

// endReportCall is what the report call returns for the run to end with
// status, cancelled from the page at baseURL when that is what it is.
func endReportCall(ctx context.Context, baseURL, status string) error {
	switch status {
	case "incomplete":
		return errors.New("report call failed")
	case "cancelled":
		resp, err := http.Post(baseURL+"/api/cancel", "application/json", nil)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

// checkHistoryNamesNoReport fails t unless the history at path holds one run,
// with no report path.
func checkHistoryNamesNoReport(t *testing.T, path string) {
	t.Helper()
	var named []string
	_, _ = store.Open(path).Each(func(r store.ResearchResult) { named = append(named, r.JSONPath) })
	if len(named) != 1 || named[0] != "" {
		t.Errorf("report paths in the history = %q, want one run with none", named)
	}
}

// checkMovedArtifacts fails t unless names are a run's report, PDF and
// record, relative to dir, where they are.
func checkMovedArtifacts(t *testing.T, dir string, names []string) {
	t.Helper()
	if len(names) != 3 {
		t.Fatalf("artifacts = %v, want the report, the PDF and the record", names)
	}
	for i, ext := range []string{".md", ".pdf", ".json"} {
		if filepath.IsAbs(names[i]) || filepath.Ext(names[i]) != ext {
			t.Errorf("artifact %q, want a %s named relative to the served directory", names[i], ext)
		}
		if _, err := os.Stat(filepath.Join(dir, names[i])); err != nil {
			t.Errorf("artifact is not in the served directory: %v", err)
		}
	}
}

// A length from config.yaml that the start screen's other one replaced was
// only masked: /pages 10 then /pages 0 over report_words: 1500 brought the
// 1500 words back, after saying words were at auto.
func TestStartScreenLengthBackAtAutoLeavesTheConfiguredOneOut(t *testing.T) {
	words, pages := agent.ReportSpec{Words: 1500}, agent.ReportSpec{Pages: 10}
	for _, tc := range []struct {
		name  string
		conf  agent.ReportSpec
		flags []string
		lines []string
		want  ui.ReportSpec
	}{
		{"configured words", words, nil, []string{"/pages 10", "/pages 0"}, ui.ReportSpec{}},
		{"configured pages", pages, nil, []string{"/words 800", "/words 0"}, ui.ReportSpec{}},
		{"by label", words, nil, []string{"/pages 10", "/pages auto"}, ui.ReportSpec{}},
		{"over a length given as a flag", words, []string{"--pages=5"}, []string{"/pages 10", "/pages 0"}, ui.ReportSpec{}},
		{"through instant", words, nil, []string{"/pages 10", "/mode instant", "/mode standard", "/pages 0"}, ui.ReportSpec{}},
		{"the replaced one chosen again", words, nil, []string{"/pages 10", "/pages 0", "/words 600"}, ui.ReportSpec{Words: 600}},
		{"auto over nothing", words, nil, []string{"/pages 0"}, ui.ReportSpec{Words: 1500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			if err := cmd.ParseFlags(tc.flags); err != nil {
				t.Fatal(err)
			}
			d := Deps{Config: config.Config{Report: tc.conf}}
			s := &session{cmd: cmd, d: d, home: true}
			for _, line := range tc.lines {
				s.chooseSetting(line)
			}
			if got, err := reportSpec(cmd, d.Config.Report); err != nil || got != tc.want {
				t.Errorf("the next run's report after %v = %+v, %v; want %+v", tc.lines, got, err, tc.want)
			}
			if got := runSettings(cmd, d).Report; got != tc.want {
				t.Errorf("the start screen's report after %v = %+v, want %+v", tc.lines, got, tc.want)
			}
		})
	}
}

// The command that plans from the saved answers was quoted for a Unix shell
// on Windows too: cmd knows no single quotes and split the question at its
// spaces, and PowerShell doubles a quote inside them.
func TestWindowsQuoteIsOneWordInItsShells(t *testing.T) {
	for in, want := range map[string]string{
		`C:\runs\a.json`:       `C:\runs\a.json`,
		`C:\my runs\a.json`:    `"C:\my runs\a.json"`,
		`How do tides work?`:   `"How do tides work?"`,
		`What is Euler's rule`: `"What is Euler's rule"`,
		`a,b`:                  `"a,b"`,
		``:                     `""`,
		`the "$5" gull's egg`:  `'the "$5" gull''s egg'`,
		`a “tide’s” end`:       `'a “tide’’s” end'`,
	} {
		if got := windowsQuote(in); got != want {
			t.Errorf("windowsQuote(%s) = %s, want %s", in, got, want)
		}
	}
}

// cmd replaces %NAME% inside double quotes too, so a question about %PATH%
// pasted there sent the reader's search path to the model. Such a command is
// said to be for PowerShell.
func TestPlanAgainNamesTheShellItIsFor(t *testing.T) {
	const file = `C:\runs\a.json`
	for _, tc := range []struct{ goos, question, answers, want string }{
		{"windows", "How do tides work?", file, `with: drsh -p "How do tides work?" --answers C:\runs\a.json`},
		{"windows", "What is in %PATH%?", file, `in PowerShell with: drsh -p "What is in %PATH%?" --answers C:\runs\a.json`},
		{"windows", "How do tides work?", `C:\%USERNAME%\a.json`, `in PowerShell with: drsh -p "How do tides work?" --answers "C:\%USERNAME%\a.json"`},
		{"windows", "Is $5 enough?", file, `in PowerShell with: drsh -p 'Is $5 enough?' --answers C:\runs\a.json`},
		{"windows", "one\ntwo", file, "in PowerShell with: drsh -p \"one\ntwo\" --answers " + file},
		{"windows", `What is a "neap" in %x%?`, file, `in PowerShell 7.3 or later with: drsh -p 'What is a "neap" in %x%?' --answers C:\runs\a.json`},
		{"windows", `What is in C:\`, file, `in PowerShell 7.3 or later with: drsh -p "What is in C:\" --answers C:\runs\a.json`},
		{"linux", "What is in %PATH%?", "/runs/a.json", `with: drsh -p 'What is in %PATH%?' --answers /runs/a.json`},
	} {
		if got := planAgain(tc.goos, tc.question, tc.answers); got != "plan from them "+tc.want {
			t.Errorf("planAgain(%s) = %s\nwant plan from them %s", tc.goos, got, tc.want)
		}
	}
}

// Edits that could not be read were passed over by /resume and the audits:
// the original was printed, or audited, as if it were the report in effect.
// Each says so on stderr, and /resume in the start screen's note too, which
// comes back over the report at once as its questions cannot open.
func TestUnreadableEditsAreSaid(t *testing.T) {
	const reopened = "warning: the saved edits could not be read, so this is the original report: "
	const audited = "warning: the saved edits could not be read; this audit covers the original report: "
	const noted = "The report printed is the original: its saved edits could not be read"
	damage := func(t *testing.T, path string, _ *ui.Meta) {
		if err := os.WriteFile(ui.EditsPath(path), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save := func(t *testing.T, path string, m *ui.Meta) {
		if _, _, err := ui.SaveRevision(path, m, 0, "Matcha.", "swap"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		edits func(*testing.T, string, *ui.Meta)
		warns bool
	}{
		{"unreadable", damage, true},
		{"readable", save, false},
		{"none", func(*testing.T, string, *ui.Meta) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, m := writeAuditRun(t)
			tc.edits(t, path, m)

			// No chat opens without a key, so every case returns to the
			// start screen: the note must not blame edits that were read.
			s, out, errOut := auditSession(t)
			s.home = true
			s.reopen(path)
			defer s.leave()
			if got := strings.Contains(errOut.String(), reopened); got != tc.warns {
				t.Errorf("/resume warned = %v, want %v; stderr %q", got, tc.warns, errOut)
			}
			if got := strings.Contains(s.note, noted); got != tc.warns {
				t.Errorf("the start note names the original = %v, want %v: %q", got, tc.warns, s.note)
			}
			if tc.warns && (!strings.Contains(out.String(), "Green tea.") || !strings.Contains(s.note, "Questions about this report are unavailable")) {
				t.Errorf("stdout %q, note %q, want the original report and why it takes no questions", out, s.note)
			}

			s, out, errOut = auditSession(t)
			s.run = path
			s.audit()
			if got := strings.Contains(errOut.String(), audited); got != tc.warns || !strings.Contains(out.String(), "NOT ESTABLISHED (1)") {
				t.Errorf("/audit warned = %v, want %v; stderr %q, stdout:\n%s", got, tc.warns, errOut, out)
			}

			cmd := New(func() (Deps, error) { return Deps{}, nil })
			var cmdOut, cmdErr bytes.Buffer
			cmd.SetOut(&cmdOut)
			cmd.SetErr(&cmdErr)
			cmd.SetArgs([]string{"audit", path})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(cmdErr.String(), audited); got != tc.warns || strings.Contains(cmdOut.String(), "warning") {
				t.Errorf("drsh audit warned = %v, want %v; stderr %q, stdout:\n%s", got, tc.warns, &cmdErr, &cmdOut)
			}
		})
	}
}

// An address without a scheme was shown whole, password included, on the
// setup review and in the override warnings. A model's name is no address, and
// must not lose what follows an @ or a long segment.
func TestSetupShowsNoCredentialsOfAnAddressWithoutAScheme(t *testing.T) {
	if got := engineLine(setup.Services{Engine: "searxng", SearXNGURL: "u:passw@h:8888"}); got != "SearXNG at h:8888" {
		t.Errorf("review line = %q", got)
	}
	for _, c := range []struct{ setting, value, want string }{
		{"searxng_url", "u:passw@h:8888", "h:8888"},
		{"searxng_url", "auto", "auto"},
		{"searxng_url", "off", "off"},
		{"degoog_url", "localhost:8888", "localhost:8888"},
		{"openai_base_url", "https://u:pa,ssw@h.example/v1", "https://h.example/v1"},
		{"openai_model", "vendor/model-20250101-preview@v2", "vendor/model-20250101-preview@v2"},
		{"openai_model", "https://u:passw@h.example/v1", "https://h.example/v1"},
	} {
		var b strings.Builder
		writeOverrides(&b, "", []config.Override{{Setting: c.setting, Var: "X", Value: c.value, Source: "your shell"}}, 0)
		if !strings.Contains(b.String(), "X="+c.want+", set in") {
			t.Errorf("%s=%s: got %q, want it shown as %q", c.setting, c.value, b.String(), c.want)
		}
	}
}

// A blank DEEP_RESEARCH_<KEY> hides the address init --docker saves, and it
// said nothing. One without a value would read as "NAME=, set in".
func TestInitDockerWarnsOnBlankVariable(t *testing.T) {
	cfgDir, _ := setupEnv(t)
	envPath := filepath.Join(cfgDir, ".env")
	if err := os.WriteFile(envPath, []byte("DEEP_RESEARCH_SEARXNG_URL=\"  \"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"init", "--docker"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --docker: %v", err)
	}
	if want := "DEEP_RESEARCH_SEARXNG_URL is blank, set in " + envPath + " — remove that line"; !strings.Contains(out.String(), want) {
		t.Errorf("init --docker output lacks %q:\n%s", want, out.String())
	}
}

// A blank variable names no degoog, so it is not why a key would not reach the
// chosen one: setup has to go on and ask for the key.
func TestBlankVariableIsNoKeyOverride(t *testing.T) {
	setupEnv(t)
	t.Setenv("DEEP_RESEARCH_SEARCH_FALLBACK", "  ")
	full := config.SearchSettings{Engine: "degoog", DegoogURL: "http://saved:4444", Fallback: "exa"}
	if len(config.SearchOverrides(full)) != 1 {
		t.Fatalf("overrides = %+v, want the blank fallback", config.SearchOverrides(full))
	}
	if o, ok := keyOverride(full); ok {
		t.Errorf("keyOverride = %+v, want none", o)
	}
}

// An auto picked for a SearXNG fallback was hidden by a blank variable without
// a word: unset reads as auto too, but a fallback on it is refused, so the
// check failed and nothing said which variable to remove.
func TestPickedFallbackAutoHiddenByABlankVariable(t *testing.T) {
	const name = "DEEP_RESEARCH_SEARXNG_URL"
	dir, _ := setupEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-good")
	t.Setenv(name, "  ")
	writeSetupFile(t, dir, "config.yaml", "search_engine: degoog\ndegoog_url: http://dg.example:4444\n")
	st, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d := setupDraft{services: pickSearXNGFallback(t, st, "auto"), asked: sections{search: true}}
	if got := review(st, d, 0); !strings.Contains(got, name+" is blank, set in ") {
		t.Errorf("the review does not name %s:\n%s", name, got)
	}
	if err := saveSetup(io.Discard, st, d); err != nil {
		t.Fatal(err)
	}
	saved, err := loadLoginState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !saved.search.SearXNGUnset {
		t.Error("the load took the saved auto past the blank variable")
	}
	if _, err := agent.New(saved.search.Config); err == nil {
		t.Error("a run took the fallback, so there was nothing to warn about")
	}
}

// With a configuration that does not load, setup's draft starts empty, and it
// took the default a blank DEEP_RESEARCH_SEARXNG_URL leaves for a chosen auto:
// the check asked public instances for a fallback that a run refuses.
func TestSetupRefusesAFallbackWhoseAddressIsBlank(t *testing.T) {
	dir, degoog := setupEnv(t)
	const before = "search_engine: searxng\n"
	writeSetupFile(t, dir, "config.yaml", before)
	t.Setenv("DEEP_RESEARCH_PROVIDER", "typo")
	t.Setenv("DEEP_RESEARCH_SEARXNG_URL", "  ")
	out, err := runLoginCLI(t, "", "setup", "search", "--engine", "degoog", "--url", degoog, "--fallback", "searxng")
	if err == nil || !strings.Contains(err.Error(), "nothing saved") || !strings.Contains(out, "search_fallback searxng: set SEARXNG_URL") {
		t.Errorf("%v\n%s", err, out)
	}
	if got := readConfig(t, dir); got != before {
		t.Errorf("config.yaml changed:\n%s", got)
	}
}
