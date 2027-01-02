package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

type doctorVisionStub struct {
	agent.Assistant
	probes int
	status string
	fail   bool
	err    error
}

func (d *doctorVisionStub) VisionStatus() string { return d.status }
func (d *doctorVisionStub) VerifyVision(context.Context) error {
	d.probes++
	if d.err != nil {
		return d.err
	}
	if d.fail {
		return errors.New("probe rejected")
	}
	d.status = "verified"
	return nil
}
func (d *doctorVisionStub) InspectImage(context.Context, string, []byte, string) (string, error) {
	return "", nil
}

func TestVisionDoctorOnlyProbesWhenImagesEnabled(t *testing.T) {
	stub := &doctorVisionStub{status: "verified"}
	c := visionDoctor(context.Background(), Deps{
		Config: config.Config{},
		Vision: func() (agent.Assistant, error) { return stub, nil },
	}, false)
	if !c.OK || c.Detail != "verified" || stub.probes != 0 {
		t.Fatalf("off with cached status = %+v (probes=%d)", c, stub.probes)
	}

	stub = &doctorVisionStub{status: "unverified", fail: true}
	c = visionDoctor(context.Background(), Deps{
		Config: config.Config{Report: agent.ReportSpec{Images: true}},
		Vision: func() (agent.Assistant, error) { return stub, nil },
	}, true)
	if c.OK || stub.probes != 1 || !strings.Contains(c.Fix, "report_images") {
		t.Fatalf("on with failing probe = %+v (probes=%d)", c, stub.probes)
	}
}

// A misread is the effort's fault before it is the model's, so doctor's fix
// names the effort.
func TestVisionDoctorPointsAMisreadAtTheEffort(t *testing.T) {
	stub := &doctorVisionStub{err: fmt.Errorf("vision probe failed: %w", agent.ErrVisionMisread)}
	c := visionDoctor(context.Background(), Deps{
		Config: config.Config{Report: agent.ReportSpec{Images: true}},
		Vision: func() (agent.Assistant, error) { return stub, nil },
	}, true)
	if c.OK || !strings.Contains(c.Fix, "reasoning_effort.vision") {
		t.Fatalf("misread = %+v", c)
	}
}

// A misread that used up the spending cap stops the second try. Doctor then
// advised another model, though the cap was what ended the check.
func TestVisionDoctorPointsASpentCapAtTheCap(t *testing.T) {
	p := newVisionProvider(t)
	p.misread.Store(true)
	a, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: p.url,
		Budget: agent.Budget{MaxTokens: 10}})
	if err != nil {
		t.Fatal(err)
	}
	c := visionDoctor(context.Background(), Deps{
		Config: config.Config{Report: agent.ReportSpec{Images: true}},
		Vision: func() (agent.Assistant, error) { return a, nil },
	}, true)
	if c.OK || !strings.Contains(c.Fix, "max_tokens") || strings.Contains(c.Fix, "model") {
		t.Errorf("spent cap = %+v", c)
	}
	if n := p.requests.Load(); n != 1 {
		t.Errorf("%d probes, want 1", n)
	}
}

// A call that never got the model to answer was reported as a model without
// vision, whatever stopped it: the advice to choose another one stays only
// where the failure may be the model's.
func TestVisionCheckBlamesTheModelOnlyWhenItMayBeAtFault(t *testing.T) {
	const another = "choose a vision-capable API model"
	down := newChatServer(http.NotFoundHandler())
	down.Close()
	for _, tc := range []struct {
		name   string
		url    string
		status int // 0 never answers
		body   string
		detail string
		fix    string
	}{
		{name: "unreachable", url: down.URL, detail: "check OPENAI_BASE_URL and that the server is running",
			fix: "check OPENAI_BASE_URL and that the server is running"},
		{name: "rejected key", status: 401, detail: "set a valid OPENAI_API_KEY", fix: "set a valid API key"},
		{name: "credits", status: 402, detail: "402", fix: "add credits with the provider"},
		{name: "spent quota", status: 429, body: `{"error":{"message":"quota","code":"insufficient_quota"}}`,
			detail: "429", fix: "add credits with the provider"},
		{name: "rate limit", status: 429, detail: "429", fix: "try again later"},
		{name: "overloaded", status: 529, detail: "529", fix: "try again later"},
		{name: "daily limit", status: 429, body: `{"error":{"message":"free-models-per-day","code":429}}`,
			detail: "resets at 00:00 UTC", fix: "try again later"},
		{name: "refused image", status: 400, detail: another, fix: another},
		{name: "no endpoint takes images", status: 404, detail: another, fix: another},
		{name: "forbidden", status: 403, detail: another, fix: another},
		{name: "server error", status: 500, detail: another, fix: another},
		{name: "timeout", detail: another, fix: another},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url := tc.url
			if url == "" {
				srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body) // or a hang-up goes unseen
					if tc.status == 0 {
						<-r.Context().Done()
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					if tc.body == "" {
						fmt.Fprintf(w, `{"error":{"message":"no","code":%d}}`, tc.status)
						return
					}
					fmt.Fprint(w, tc.body)
				}))
				t.Cleanup(srv.Close)
				url = srv.URL
			}
			for on, off := range map[bool]string{false: "leave report_images off", true: "turn report_images off"} {
				a, err := agent.New(agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: url,
					ModelCallTimeout: 200 * time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				c := visionDoctor(t.Context(), Deps{
					Config: config.Config{Report: agent.ReportSpec{Images: on}},
					Vision: func() (agent.Assistant, error) { return a, nil },
				}, true)
				sep := ", or "
				if tc.fix == another {
					sep = " or "
				}
				if c.OK || c.Fix != tc.fix+sep+off {
					t.Errorf("fix = %q, want %q", c.Fix, tc.fix+sep+off)
				}
				if !strings.Contains(c.Detail, tc.detail) || strings.Contains(c.Detail, another) != (tc.fix == another) {
					t.Errorf("detail = %q", c.Detail)
				}
			}
		})
	}
}

// doctorOn is the root command on load, the own load of doctor --only model,
// --only vision and --only scraper included.
func doctorOn(t *testing.T, load func() (Deps, error)) *cobra.Command {
	t.Helper()
	model, scraper := loadModelDeps, loadScraperDeps
	loadModelDeps, loadScraperDeps = load, load
	t.Cleanup(func() { loadModelDeps, loadScraperDeps = model, scraper })
	return New(load)
}

// visionDoctorRun runs doctor with report_images off against p, the model the
// image check asks. The other checks go to rest.
func visionDoctorRun(t *testing.T, p *visionProvider, rest string, model agent.Config, args ...string) (string, error) {
	t.Helper()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	model.OpenAIAPIKey, model.OpenAIModel, model.OpenAIBaseURL = "k", "test", p.url
	cmd := doctorOn(t, func() (Deps, error) {
		return Deps{
			Config: config.Config{Config: agent.Config{OpenAIAPIKey: "k", OpenAIModel: "test", OpenAIBaseURL: rest,
				SearXNGURL: rest, Scraper: "none", ModelCallTimeout: time.Second}},
			Vision: func() (agent.Assistant, error) { return agent.New(model) },
		}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(append([]string{"doctor"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

// healthyServices answers doctor's model list and search checks.
func healthyServices(t *testing.T) string {
	t.Helper()
	srv := newChatServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"test"}],"results":[{"title":"a","url":"https://a.example","content":"x"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// With report_images off, nothing short of a run with images could check that
// the model sees them. --images and --only vision ask, and each failure keeps
// its own advice, without telling the user to turn off what is off already.
func TestDoctorChecksVisionOnRequest(t *testing.T) {
	other := newChatServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor --only vision called %s", r.URL)
	}))
	defer other.Close()
	healthy := healthyServices(t)
	for _, tc := range []struct {
		name     string
		misread  bool
		model    agent.Config
		requests int64
		line     string
		fix      string
	}{
		{name: "verified", requests: 1, line: "✓ vision   verified\n"},
		{name: "misread", misread: true, requests: 2, line: "✗ vision   vision probe failed: the model misread",
			fix: "→ raise reasoning_effort.vision, choose another vision-capable API model or leave report_images off\n"},
		{name: "unsupported transport", model: agent.Config{Harness: "opencode"}, line: "✗ vision   images require a vision-capable API model",
			fix: "→ choose a vision-capable API model or leave report_images off\n"},
		{name: "budget exceeded", misread: true, model: agent.Config{Budget: agent.Budget{MaxTokens: 10}}, requests: 1,
			line: "✗ vision   vision probe stopped: ", fix: "→ raise max_tokens or max_cost_usd, or leave report_images off\n"},
	} {
		for _, flags := range [][]string{{"--images"}, {"--only", "vision"}, {"--only", "vision", "--images"}} {
			t.Run(tc.name+" "+strings.Join(flags, " "), func(t *testing.T) {
				p := newVisionProvider(t)
				p.misread.Store(tc.misread)
				alone := flags[0] == "--only"
				rest := healthy
				if alone {
					rest = other.URL
				}
				got, err := visionDoctorRun(t, p, rest, tc.model, flags...)
				if (err != nil) != (tc.fix != "") {
					t.Errorf("err = %v", err)
				}
				if !strings.Contains(got, tc.line) || !strings.Contains(got, tc.fix) {
					t.Errorf("printed:\n%s", got)
				}
				if alone != strings.HasPrefix(got, tc.line) || alone == strings.Contains(got, " search ") {
					t.Errorf("%v printed:\n%s", flags, got)
				}
				if n := p.requests.Load(); n != tc.requests {
					t.Errorf("%d probes, want %d", n, tc.requests)
				}
			})
		}
	}
}

// The docs counted one request per test image, when a server error has the same
// image sent again under model_call_retries. Only a misread brings a new image.
func TestDoctorVisionRetriesTheSameImageAfterAServerError(t *testing.T) {
	for _, tc := range []struct {
		name             string
		failures         int64
		retries          int
		misread          bool
		requests, images int
		line             string
	}{
		{name: "retried", failures: 1, retries: 2, requests: 2, images: 1, line: "✓ vision   verified\n"},
		{name: "retries off", failures: 1, retries: 0, requests: 1, images: 1, line: "✗ vision   vision probe failed: "},
		{name: "retried, then misread", failures: 1, retries: 2, misread: true, requests: 3, images: 2, line: "✗ vision   vision probe failed: the model misread"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			p.failures.Store(tc.failures)
			p.misread.Store(tc.misread)
			got, err := visionDoctorRun(t, p, "http://unused.invalid", agent.Config{ModelCallRetries: tc.retries}, "--only", "vision")
			if (err == nil) != strings.HasPrefix(tc.line, "✓") || !strings.HasPrefix(got, tc.line) {
				t.Errorf("err = %v, printed:\n%s", err, got)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if len(p.images) != tc.requests || slices.Contains(p.images, "") {
				t.Errorf("%d requests, want %d, each with an image", len(p.images), tc.requests)
			}
			if n := len(slices.Compact(slices.Clone(p.images))); n != tc.images {
				t.Errorf("%d different images, want %d", n, tc.images)
			}
		})
	}
}

// Doctor's probe is billed, so it is made only when asked for, and once: a
// pass is cached.
func TestDoctorVisionSpendsNothingUnasked(t *testing.T) {
	healthy := healthyServices(t)
	t.Run("not asked", func(t *testing.T) {
		p := newVisionProvider(t)
		got, err := visionDoctorRun(t, p, healthy, agent.Config{})
		if err != nil || !strings.Contains(got, "✓ vision   unverified\n") || p.requests.Load() != 0 {
			t.Errorf("plain doctor: err = %v, %d probes, printed:\n%s", err, p.requests.Load(), got)
		}
	})
	t.Run("cached pass", func(t *testing.T) {
		p := newVisionProvider(t)
		cached := agent.Config{VisionCacheDir: t.TempDir()}
		for _, flags := range [][]string{{"--only", "vision"}, {"--only", "vision"}, {"--images"}} {
			if got, err := visionDoctorRun(t, p, healthy, cached, flags...); err != nil || !strings.Contains(got, "✓ vision   verified\n") {
				t.Errorf("%v: err = %v, printed:\n%s", flags, err, got)
			}
		}
		if n := p.requests.Load(); n != 1 {
			t.Errorf("%d probes, want 1: a cached pass needs no request", n)
		}
	})
}

// A check that was asked for and could not be made is a failure, not a pass
// left unverified.
func TestDoctorVisionFailsWithNoModel(t *testing.T) {
	cmd := doctorOn(t, func() (Deps, error) {
		return Deps{Vision: func() (agent.Assistant, error) { return nil, errors.New("no key") }}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"doctor", "--only", "vision"})
	if err := cmd.Execute(); err == nil || out.String() != "✗ vision   no key\n" {
		t.Errorf("err = %v, printed %q", err, out.String())
	}
}

// A configuration that did not load ended doctor --only vision and --images
// with a bare error and no vision line, so a script reading the line found
// none.
func TestDoctorVisionReportsAModelThatDoesNotLoad(t *testing.T) {
	run := func(t *testing.T, p *visionProvider, want string) {
		t.Helper()
		for _, flags := range [][]string{{"--only", "vision"}, {"--images"}} {
			cmd := New(LoadDeps)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"doctor"}, flags...))
			err := cmd.Execute()
			if err == nil || !strings.HasPrefix(out.String(), "✗ vision   ") || !strings.Contains(out.String(), want) {
				t.Errorf("%v: err = %v, printed %q, want ✗ vision with %q", flags, err, out.String(), want)
			}
		}
		if n := p.requests.Load(); n != 0 {
			t.Errorf("%d probes, want none", n)
		}
	}
	setup := func(t *testing.T) (*visionProvider, string) {
		p, dir := newVisionProvider(t), t.TempDir()
		t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
		t.Setenv("OPENAI_API_KEY", "k")
		t.Setenv("OPENAI_BASE_URL", p.url)
		t.Setenv("OPENAI_MODEL", "test")
		return p, dir
	}
	t.Run("unknown provider", func(t *testing.T) {
		p, _ := setup(t)
		t.Setenv("DEEP_RESEARCH_PROVIDER", "anthropic")
		run(t, p, `provider "anthropic": want openai or claude`)
	})
	t.Run("locked model key", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("uses sh")
		}
		p, dir := setup(t)
		store, err := auth.Load(dir, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set("local", auth.Credential{Type: "api_key", Key: "!exit 1", BaseURL: p.url}); err != nil {
			t.Fatal(err)
		}
		run(t, p, "stored key for local")
	})
}

// The image check built a whole run's assistant, so a search engine without
// its key, or a scraper that cannot work, failed it before the model was
// asked. It goes through LoadDeps, which is where the check is wired.
func TestDoctorVisionIgnoresBrokenSearchSettings(t *testing.T) {
	for _, tc := range []struct{ name, engine, scraper string }{
		{"engine without a key", "exa", "none"},
		{"scraper without a key", "off", "tavily"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			for k, v := range map[string]string{
				"DEEP_RESEARCH_CONFIG_DIR": t.TempDir(), "OPENAI_API_KEY": "k", "OPENAI_BASE_URL": p.url, "OPENAI_MODEL": "test",
				"DEEP_RESEARCH_SEARCH_ENGINE": tc.engine, "DEEP_RESEARCH_SCRAPER": tc.scraper, "EXA_API_KEY": "", "TAVILY_API_KEY": "",
			} {
				t.Setenv(k, v)
			}
			d, err := LoadDeps()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.Assistant(); !errors.Is(err, agent.ErrSearchConfig) {
				t.Fatalf("a run's assistant: %v, want its search settings refused", err)
			}
			cmd := New(LoadDeps)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"doctor", "--only", "vision"})
			if err := cmd.Execute(); err != nil || out.String() != "✓ vision   verified\n" {
				t.Errorf("err = %v, printed %q", err, out.String())
			}
			if n := p.requests.Load(); n != 1 {
				t.Errorf("%d probes, want 1", n)
			}
		})
	}
}

// A search key kept in a password manager is a command, run as the
// configuration loads: locked, it stopped the image check, and a slow one
// held it up for a key the check has no use for.
func TestDoctorVisionRunsNoSearchKeyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	for _, tc := range []struct{ name, engine, scraper string }{
		{"engine", "exa", "none"},
		{"scraper", "searxng", "exa"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newVisionProvider(t)
			dir := t.TempDir()
			ran := filepath.Join(dir, "ran")
			for k, v := range map[string]string{
				"DEEP_RESEARCH_CONFIG_DIR": dir, "OPENAI_API_KEY": "k", "OPENAI_BASE_URL": p.url, "OPENAI_MODEL": "test",
				"DEEP_RESEARCH_SEARCH_ENGINE": tc.engine, "DEEP_RESEARCH_SCRAPER": tc.scraper, "EXA_API_KEY": "",
				"SEARXNG_URL": "https://search.example", "DRSH_TEST_RAN": ran,
			} {
				t.Setenv(k, v)
			}
			store, err := auth.Load(dir, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetService("exa", `!echo > "$DRSH_TEST_RAN"; exit 1`, agent.ExaURL); err != nil {
				t.Fatal(err)
			}
			cmd := New(LoadDeps)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"doctor", "--only", "vision"})
			if err := cmd.Execute(); err != nil || out.String() != "✓ vision   verified\n" {
				t.Errorf("err = %v, printed %q", err, out.String())
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the search key's command ran")
			}
			// The same key does stop what searches, or this proves nothing.
			if _, err := LoadDeps(); err == nil || !strings.Contains(err.Error(), "stored exa key") {
				t.Errorf("a run's load: %v, want the locked key's error", err)
			}
			// The full doctor needs that key, and its error is not the model's.
			cmd = New(LoadDeps)
			out.Reset()
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"doctor", "--images"})
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "stored exa key") || strings.Contains(out.String(), "vision") {
				t.Errorf("--images with the search key locked: err = %v, printed %q", err, out.String())
			}
		})
	}
}

// Checks that run alone refuse another beside them, and "--images off", as a
// run takes it, is refused rather than probing with "off" ignored.
func TestDoctorRefusesVisionBesideOtherChecks(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--only", "vision", "--domains", "go.dev"}, "--only vision checks vision alone"},
		{[]string{"--only", "search", "--domains", "go.dev"}, "--only search checks search alone"},
		{[]string{"--only", "search", "--images"}, "use --only vision"},
		{[]string{"--pdf", "https://docs.example/widget.pdf", "--images"}, "without --only, --images and --domains"},
		{[]string{"--pdf", "https://docs.example/widget.pdf", "--only", "vision"}, "without --only, --images and --domains"},
		{[]string{"--only", "model", "--domains", "go.dev"}, "--only model checks model alone"},
		{[]string{"--only", "model", "--images"}, "use --only vision"},
		{[]string{"--pdf", "https://docs.example/widget.pdf", "--only", "model"}, "without --only, --images and --domains"},
		{[]string{"--only", "scraper", "--domains", "go.dev"}, "--only scraper checks scraper alone"},
		{[]string{"--only", "scraper", "--images"}, "use --only vision"},
		{[]string{"--pdf", "https://docs.example/widget.pdf", "--only", "scraper"}, "without --only, --images and --domains"},
		{[]string{"--only", "pages"}, "want model, search, scraper or vision"},
		{[]string{"--images", "off"}, `"off"`},
	} {
		cmd := doctorOn(t, func() (Deps, error) {
			t.Errorf("%v: loaded the configuration", tc.args)
			return Deps{}, errors.New("loaded")
		})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"doctor"}, tc.args...))
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestInstantModeRefusesExplicitImagesFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "test-key")
	var out, errOut bytes.Buffer
	cmd := New(func() (Deps, error) {
		return Deps{
			Config:    config.Config{Config: agent.Config{SearchEngine: "searxng", SearXNGURL: "https://search.example"}},
			Assistant: func() (agent.Assistant, error) { return &doctorVisionStub{}, nil },
		}, nil
	})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"-p", "What is Go?", "--mode", "instant", "--images", "on", "--reports", dir})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "text-only") {
		t.Fatalf("err = %v, want text-only refusal", err)
	}
	// The warning said the run went on without images, above the refusal.
	if strings.Contains(errOut.String(), "ignoring") {
		t.Errorf("stderr says a flag is ignored in a refused run: %q", errOut.String())
	}
}

func writeImageRunFixture(t *testing.T, dir string) (path, rel string, data []byte, m *ui.Meta) {
	t.Helper()
	para := "A suspension bridge carries the deck from vertical hangers connected to the main cables, which pass over towers."
	data = []byte("valid-png-bytes-fixture")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	rel = "bridge.assets/image-" + hash + ".png"
	if err := os.MkdirAll(filepath.Join(dir, "bridge.assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rel), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m = &ui.Meta{
		Version:   "1",
		Question:  "How do suspension bridges carry load?",
		Timestamp: time.Now(),
		Report:    para,
		Images: &agent.ImageSelection{Approved: []agent.ReportImage{{
			CommonsImage: tools.CommonsImage{
				Title:      "Bridge.png",
				Artist:     "Example author",
				Source:     "https://commons.wikimedia.org/wiki/File:Bridge.png",
				Asset:      "https://upload.wikimedia.org/full.png",
				License:    "CC BY 4.0",
				LicenseURL: "https://creativecommons.org/licenses/by/4.0/",
			},
			File:    rel,
			Hash:    hash,
			Anchor:  para,
			Caption: "Bridge cable geometry",
			Alt:     "Suspension bridge diagram",
			Verdict: "approved",
		}}},
	}
	path = filepath.Join(dir, "bridge.json")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, rel, data, m
}

func TestReopenedRunShowsValidatedImagesAndOmitsTampered(t *testing.T) {
	dir := t.TempDir()
	path, rel, data, m := writeImageRunFixture(t, dir)
	reopenOut := func() string {
		cmd := New(func() (Deps, error) { return Deps{}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		newSession(cmd, Deps{}, false).reopen(path)
		return out.String()
	}

	got := reopenOut()
	for _, want := range []string{rel, "Bridge cable geometry", "Example author", "CC BY 4.0", "1 approved"} {
		if !strings.Contains(got, want) {
			t.Fatalf("reopened report missing %q:\n%s", want, got)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, rel), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	tampered := reopenOut()
	if strings.Contains(tampered, rel) || strings.Contains(tampered, "Bridge cable geometry") {
		t.Fatalf("tampered asset remained in reopened report:\n%s", tampered)
	}
	if !strings.Contains(tampered, "some captured images are missing or invalid") {
		t.Fatalf("tampered asset status missing:\n%s", tampered)
	}

	if err := os.WriteFile(filepath.Join(dir, rel), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ui.SaveRevision(path, m, 0, "A revised summary without the original paragraph.", "rewrote"); err != nil {
		t.Fatal(err)
	}
	revised := reopenOut()
	if strings.Contains(revised, rel) || strings.Contains(revised, "Bridge cable geometry") {
		t.Fatalf("unanchored image remained in revised reopened report:\n%s", revised)
	}
	if !strings.Contains(revised, "0 approved; some captured image anchors changed") {
		t.Fatalf("revised anchor omission status missing:\n%s", revised)
	}
}

func TestReopenPreservesManifestAcrossRevisionUndo(t *testing.T) {
	dir := t.TempDir()
	path, rel, _, m := writeImageRunFixture(t, dir)
	if _, _, err := ui.SaveRevision(path, m, 0, "A revised summary without the original paragraph.", "rewrote"); err != nil {
		t.Fatal(err)
	}
	d := editCmdDeps("https://example.invalid/v1")
	sess := newSession(New(func() (Deps, error) { return d, nil }), d, false)
	var out bytes.Buffer
	sess.cmd.SetOut(&out)
	sess.cmd.SetErr(&bytes.Buffer{})
	defer sess.leave() // closes the run's folder, which Windows does not remove open
	sess.reopen(path)
	if sess.chat == nil {
		t.Fatal("reopen did not open conversation editor")
	}
	if len(sess.chat.m.Images.Approved) != 1 || sess.chat.m.Images.Reason != "" {
		t.Fatalf("reopen mutated editor manifest: %+v", sess.chat.m.Images)
	}
	sess.editCommand("/undo")
	if _, _, err := ui.SaveRevision(path, sess.chat.m, 2, m.Report, "restored"); err != nil {
		t.Fatal(err)
	}
	restoredMD, err := os.ReadFile(filepath.Join(dir, "bridge.r2.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restoredMD), rel) || !strings.Contains(string(restoredMD), "Bridge cable geometry") {
		t.Fatalf("restored revision export omitted valid image:\n%s", restoredMD)
	}
}

func TestActiveViewValidatesDiskAssetsAndRevisionAnchors(t *testing.T) {
	dir := t.TempDir()
	path, rel, _, m := writeImageRunFixture(t, dir)
	if _, _, err := ui.SaveRevision(path, m, 0, "A revised summary without the original paragraph.", "rewrote"); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	talks := &webTalks{reports: dir}
	md, viewRaw, _, err := talks.active(root, "bridge.json")
	if err != nil {
		t.Fatal(err)
	}
	view := viewRaw.(revisionView)
	if strings.Contains(md, rel) || view.Images == nil || len(view.Images.Approved) != 0 || !strings.Contains(view.Images.Reason, "anchors changed") {
		t.Fatalf("active view after revision = %+v md=%q", view.Images, md)
	}
}

func TestWebPlanRejectsUnverifiedImages(t *testing.T) {
	stub := &doctorVisionStub{status: "unverified", fail: true}
	load := func() (Deps, error) {
		return Deps{Assistant: func() (agent.Assistant, error) { return stub, nil }}, nil
	}
	raw := json.RawMessage(`{"question":"Bridge mechanics","depth":{"key":"standard"},"sub_topics":[{"name":"Mechanics"}]}`)
	if _, err := webPlan(context.Background(), load, raw, ui.SettingImages, "on"); err == nil {
		t.Fatal("accepted unverified images=on in serve brief")
	}
	if stub.probes != 1 {
		t.Fatalf("probes = %d, want 1", stub.probes)
	}

	// The check is made on every setting's edit while images are on, and its
	// refusal says it is the check's; the edit's own refusal does not.
	withImages := json.RawMessage(strings.Replace(string(raw), `"sub_topics"`, `"report":{"images":true},"sub_topics"`, 1))
	var unseen web.ImageCheckError
	if _, err := webPlan(context.Background(), load, withImages, ui.SettingMode, "quick"); !errors.As(err, &unseen) {
		t.Errorf("the depth's edit with images on: %v; want the image check's refusal", err)
	}
	if _, err := webPlan(context.Background(), load, withImages, ui.SettingMode, "bogus"); err == nil || errors.As(err, &unseen) {
		t.Errorf("an unknown depth: %v; want a refusal that is not the image check's", err)
	}

	stub.fail = false
	got, err := webPlan(context.Background(), load, raw, ui.SettingImages, "on")
	if err != nil {
		t.Fatalf("verified model rejected: %v", err)
	}
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), `"images":true`) {
		t.Fatalf("expected images enabled in plan: %s", b)
	}
}
