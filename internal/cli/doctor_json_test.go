package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// execDoctorJSON runs doctor --json with args, requires stdout to be one JSON
// document with the keys every mode has, and returns it with its raw keys.
func execDoctorJSON(t *testing.T, cmd *cobra.Command, args ...string) (doctorReport, map[string]json.RawMessage, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append([]string{"doctor", "--json"}, args...))
	err := cmd.Execute()
	var raw map[string]json.RawMessage
	if e := json.Unmarshal(out.Bytes(), &raw); e != nil {
		t.Fatalf("%v: stdout is not one JSON document: %v\n%s", args, e, out.String())
	}
	for _, k := range []string{"checks", "problems", "warnings", "ready"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("%v: no %q in:\n%s", args, k, out.String())
		}
	}
	var checks []map[string]any
	if e := json.Unmarshal(raw["checks"], &checks); e != nil || checks == nil {
		t.Errorf("%v: checks is not an array: %s", args, raw["checks"])
	}
	for _, c := range checks {
		for _, k := range []string{"name", "ok", "warn", "detail", "fix"} {
			if _, ok := c[k]; !ok {
				t.Errorf("%v: a check has no %q: %v", args, k, c)
			}
		}
	}
	var r doctorReport
	if e := json.Unmarshal(out.Bytes(), &r); e != nil {
		t.Fatal(e)
	}
	if r.Ready != (r.Problems == 0) || (err != nil) != (r.Problems > 0) {
		t.Errorf("%v: ready %v with %d problem(s), err = %v", args, r.Ready, r.Problems, err)
	}
	return r, raw, err
}

func checkNamed(t *testing.T, r doctorReport, name string) doctorCheck {
	t.Helper()
	i := slices.IndexFunc(r.Checks, func(c doctorCheck) bool { return c.Name == name })
	if i < 0 {
		t.Fatalf("no %s check in %+v", name, r.Checks)
	}
	return r.Checks[i]
}

func TestDoctorReportCounts(t *testing.T) {
	got := newDoctorReport([]agent.Check{
		{Name: "a", OK: true, Detail: "fine", Fix: "unused"},
		{Name: "b", OK: true, Warn: true, Detail: "slow", Fix: "do b"},
		{Name: "c", Warn: true, Detail: "broken", Fix: "do c"},
	})
	want := doctorReport{Problems: 1, Warnings: 1, Checks: []doctorCheck{
		{Name: "a", OK: true, Detail: "fine"},
		{Name: "b", OK: true, Warn: true, Detail: "slow", Fix: "do b"},
		{Name: "c", Detail: "broken", Fix: "do c"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// fullDoctorJSON runs the full doctor in an empty folder against a healthy
// setup, as change left it.
func fullDoctorJSON(t *testing.T, change func(*agent.Config), args ...string) (doctorReport, map[string]json.RawMessage) {
	t.Helper()
	healthy := healthyServices(t)
	cfg := agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: healthy, SearXNGURL: healthy,
		Scraper: "none", ModelCallTimeout: time.Second}
	if change != nil {
		change(&cfg)
	}
	r, raw, _ := execDoctorJSON(t, New(func() (Deps, error) { return Deps{Config: config.Config{Config: cfg}}, nil }), args...)
	if r.Config == nil || r.Budget != callBudget(true, ui.MaxRunCalls, resolvesAt(config.Config{})) {
		t.Fatalf("%v: config %s, budget %q", args, raw["config"], r.Budget)
	}
	return r, raw
}

func TestDoctorJSONFull(t *testing.T) {
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Chdir(t.TempDir())

	r, raw := fullDoctorJSON(t, nil)
	if m := checkNamed(t, r, "model"); !r.Ready || !m.OK || m.Warn || m.Fix != "" || m.Detail == "" {
		t.Errorf("a healthy setup: %+v", r)
	}
	if !strings.HasPrefix(r.Config.Source, "embedded defaults") || !strings.Contains(string(raw["config"]), `"warnings": []`) {
		t.Errorf("config = %s", raw["config"])
	}

	r, _ = fullDoctorJSON(t, nil, "--domains", "a.example")
	checkNamed(t, r, "model")
	checkNamed(t, r, "domain")

	r, _ = fullDoctorJSON(t, func(c *agent.Config) { c.OpenAIAPIKey = "" })
	if m := checkNamed(t, r, "model"); r.Problems != 1 || m.OK || m.Detail == "" {
		t.Errorf("without a key: %+v", r)
	}
}

// A settings file no run reads is a warning, counted with the checks'.
func TestDoctorJSONStraySettings(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfgDir)
	t.Chdir(t.TempDir())
	before, _ := fullDoctorJSON(t, nil)
	if err := os.WriteFile(".env", []byte("SEARXNG_URL=http://localhost:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := fullDoctorJSON(t, nil)
	if !r.Ready || len(r.Config.Warnings) != 1 || r.Warnings != before.Warnings+1 {
		t.Fatalf("%d warning(s) after %d, config %+v", r.Warnings, before.Warnings, r.Config)
	}
	if w := r.Config.Warnings[0]; !strings.Contains(w.Detail, "is not read") || !strings.Contains(w.Fix, filepath.Join(cfgDir, ".env")) {
		t.Errorf("stray .env warning = %+v", w)
	}
}

// A search that answers with nothing is a warning, and a refused one a
// failure. Neither prints the full doctor's fields.
func TestDoctorJSONOnlySearch(t *testing.T) {
	body, status := `{"results":[{"title":"a","url":"https://a.example","content":"x"}]}`, http.StatusOK
	sx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer sx.Close()
	run := func() doctorCheck {
		t.Helper()
		r, raw, _ := execDoctorJSON(t, New(func() (Deps, error) {
			return Deps{Config: config.Config{Config: agent.Config{SearXNGURL: sx.URL, ModelCallTimeout: time.Second}}}, nil
		}), "--only", "search")
		if len(r.Checks) != 1 || raw["config"] != nil || raw["budget"] != nil {
			t.Errorf("--only search printed %+v", r)
		}
		return checkNamed(t, r, "search")
	}
	if c := run(); !c.OK || c.Warn || c.Fix != "" {
		t.Errorf("working search = %+v", c)
	}
	body = `{"results":[]}`
	if c := run(); !c.OK || !c.Warn || c.Fix == "" {
		t.Errorf("empty search = %+v", c)
	}
	status = http.StatusTooManyRequests
	if c := run(); c.OK || c.Warn || !strings.Contains(c.Detail, "429") {
		t.Errorf("refused search = %+v", c)
	}
}

func TestDoctorJSONVision(t *testing.T) {
	healthy := healthyServices(t)
	for _, flags := range [][]string{{"--images"}, {"--only", "vision"}} {
		for _, misread := range []bool{false, true} {
			p := newVisionProvider(t)
			p.misread.Store(misread)
			t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
			r, _, _ := execDoctorJSON(t, doctorOn(t, func() (Deps, error) {
				return Deps{
					Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: healthy,
						SearXNGURL: healthy, Scraper: "none", ModelCallTimeout: time.Second}},
					Vision: func() (agent.Assistant, error) {
						return agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: p.url})
					},
				}, nil
			}), flags...)
			c := checkNamed(t, r, "vision")
			if c.OK == misread || (c.Fix != "") != misread {
				t.Errorf("%v, misread %v: %+v", flags, misread, c)
			}
			if full := flags[0] == "--images"; full != (r.Config != nil) || full != (r.Budget != "") || full != (len(r.Checks) > 1) {
				t.Errorf("%v printed %+v", flags, r)
			}
		}
	}
}

func TestDoctorJSONPDF(t *testing.T) {
	broken := false
	fc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true,
			"data": map[string]any{"markdown": "Title\u202e\n\n" + strings.Repeat("line <b>\n", 20)}})
	}))
	defer fc.Close()
	run := func() (doctorReport, map[string]json.RawMessage) {
		r, raw, _ := execDoctorJSON(t, New(func() (Deps, error) {
			return Deps{Config: config.Config{Config: agent.Config{FirecrawlURL: fc.URL, ModelCallTimeout: time.Second}}}, nil
		}), "--pdf", "https://docs.example/widget.pdf")
		return r, raw
	}
	r, raw := run()
	if !r.Ready || !checkNamed(t, r, "pdf").OK || len(r.Preview) != 10 || r.Preview[0] != "Title" || r.Preview[1] != "line <b>" {
		t.Errorf("a read PDF: %+v", r)
	}
	if raw["config"] != nil || raw["budget"] != nil {
		t.Errorf("--pdf printed the full doctor's fields: %v", raw)
	}
	broken = true
	if r, raw = run(); r.Ready || checkNamed(t, r, "pdf").OK || raw["preview"] != nil {
		t.Errorf("an unreadable PDF: %+v", r)
	}
}

// A configuration that does not load still gets a document, so a program
// reading stdout finds the reason there; flags that do not go together are a
// mistake in the call and get none.
func TestDoctorJSONWithoutAConfiguration(t *testing.T) {
	load := func() (Deps, error) { return Deps{}, errors.New("bad <setting>") }
	for _, tc := range []struct {
		args   []string
		checks int
	}{
		{nil, 0}, {[]string{"--only", "search"}, 0}, {[]string{"--pdf", "https://docs.example/a.pdf"}, 0},
		{[]string{"--images"}, 1}, {[]string{"--only", "vision"}, 1}, {[]string{"--only", "model"}, 1},
		{[]string{"--only", "scraper"}, 1},
	} {
		r, _, err := execDoctorJSON(t, doctorOn(t, load), tc.args...)
		if err == nil || r.Error != "bad <setting>" || r.Problems != 1 || len(r.Checks) != tc.checks {
			t.Errorf("%v: err = %v, %+v", tc.args, err, r)
		}
		name := "vision"
		if len(tc.args) == 2 {
			name = tc.args[1]
		}
		if tc.checks == 1 && checkNamed(t, r, name).Detail != r.Error {
			t.Errorf("%v: %+v", tc.args, r.Checks)
		}
	}
	for _, args := range [][]string{{"--only", "pages"}, {"--only", "scraper", "--images"}, {"--only", "model", "--images"}, {"--only", "search", "--images"}, {"--pdf", "a.pdf"}, {"--domains", "127.0.0.1"}} {
		cmd := doctorOn(t, load)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"doctor", "--json"}, args...))
		if err := cmd.Execute(); err == nil || out.Len() != 0 {
			t.Errorf("%v: err = %v, printed %q", args, err, out.String())
		}
	}
}
