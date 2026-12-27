package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// meteredStub is a seeingStub whose run counts what the real assistant used.
type meteredStub struct{ seeingStub }

func (s meteredStub) TokensUsed() int { return s.real.TokensUsed() }

// startScreen is a start screen on a provider and a vision cache: turnOn
// turns images on there and returns the refusal shown, and run is the next
// run started from it.
type startScreen struct {
	turnOn func() string
	run    func(t *testing.T, d Deps, dir string)
}

const startQuestion = "How do suspension bridges carry load?"

func servedStartScreen(t *testing.T, load func() (Deps, error)) startScreen {
	s := web.New(t.Context(), fstest.MapFS{}, func(context.Context, web.Request, io.Writer) {})
	s.Vision = func(ctx context.Context) error { return verifyWebVision(ctx, load) }
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return startScreen{
		turnOn: func() string {
			resp, err := http.Post(srv.URL+"/api/vision", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode == http.StatusNoContent {
				return ""
			}
			return string(body)
		},
		run: func(t *testing.T, d Deps, dir string) {
			webRun(func() (Deps, error) { return d, nil }, dir, io.Discard)(t.Context(),
				web.Request{Question: startQuestion, Settings: map[string]string{ui.SettingImages: "on"}}, io.Discard)
		},
	}
}

func terminalStartScreen(t *testing.T, load func() (Deps, error)) startScreen {
	cmd := New(load)
	cmd.SetContext(t.Context())
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	s := newSession(cmd, d, true)
	return startScreen{
		turnOn: func() string {
			s.note = ""
			s.chooseSetting("/images on")
			if on := runSettings(cmd, s.d).Report.Images; on != (s.note == "") {
				t.Errorf("images on = %v with the note %q", on, s.note)
			}
			return s.note
		},
		run: func(t *testing.T, d Deps, dir string) {
			for name, value := range map[string]string{"images": "on", "reports": dir} {
				if err := cmd.Flags().Set(name, value); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := runResearch(cmd, d, startQuestion); err != nil {
				t.Fatal(err)
			}
		},
	}
}

var startScreens = map[string]func(*testing.T, func() (Deps, error)) startScreen{
	"serve": servedStartScreen, "terminal": terminalStartScreen,
}

// runTokens runs from s on a fresh assistant sharing the vision cache, and
// returns the tokens the run's .json counts.
func runTokens(t *testing.T, s startScreen, load func() (Deps, error)) int {
	t.Helper()
	d, err := load()
	if err != nil {
		t.Fatal(err)
	}
	real, err := d.Assistant()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	d.Assistant = always(meteredStub{seeingStub{real: real}})
	d.Config.DataFile = filepath.Join(dir, "r.jsonl")
	s.run(t, d, dir)
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	if len(files) != 1 {
		t.Fatalf("run files: %v", files)
	}
	m, err := ui.LoadMeta(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return m.Tokens
}

// An image check made on a start screen is setup spending: there is no run
// yet, and its cached result serves every later run on the model. The next
// run neither repeats it nor counts it, as docs/usage.md says under
// "Spending caps". A run that makes the check itself does count it.
func TestStartScreenImageCheckIsOutsideTheRun(t *testing.T) {
	for name, open := range startScreens {
		t.Run(name, func(t *testing.T) {
			p := newVisionProvider(t)
			load := reviewLoad(t, p, t.TempDir(), agent.Budget{})
			s := open(t, load)
			if refused := s.turnOn(); refused != "" || p.requests.Load() != 1 {
				t.Fatalf("images on: %q after %d requests; want one request and no refusal", refused, p.requests.Load())
			}
			if used := runTokens(t, s, load); used != 0 || p.requests.Load() != 1 {
				t.Errorf("the next run counts %d tokens, %d requests made in all; want the check neither counted nor repeated", used, p.requests.Load())
			}

			unchecked := newVisionProvider(t)
			load = reviewLoad(t, unchecked, t.TempDir(), agent.Budget{})
			if used := runTokens(t, open(t, load), load); used != 18 || unchecked.requests.Load() != 1 {
				t.Errorf("a run making its own check counts %d tokens after %d requests; want its 18 after 1", used, unchecked.requests.Load())
			}
		})
	}
}

// Like doctor, each start screen checks the configured cap before retrying
// a misread. The next run can still make its own first request under that cap.
func TestStartScreenImageCheckStopsAtItsOwnCap(t *testing.T) {
	for name, open := range startScreens {
		t.Run(name, func(t *testing.T) {
			p := newVisionProvider(t)
			p.misread.Store(true)
			load := reviewLoad(t, p, t.TempDir(), agent.Budget{MaxTokens: 10})
			s := open(t, load)
			for check := int64(1); check <= 2; check++ {
				refused := s.turnOn()
				if !strings.Contains(refused, "18 tokens used, max_tokens is 10") || p.requests.Load() != check {
					t.Fatalf("check %d: %q after %d requests, want one request per check and a cap refusal", check, refused, p.requests.Load())
				}
			}

			p.misread.Store(false)
			if used := runTokens(t, s, load); used != 18 || p.requests.Load() != 3 {
				t.Errorf("next run counted %d tokens after %d requests in all, want only its own 18 after 3", used, p.requests.Load())
			}
		})
	}
}

// A model that cannot see is refused as images are turned on, and each try
// is a new request: only a pass is cached.
func TestStartScreenRefusesAModelThatCannotSee(t *testing.T) {
	for name, open := range startScreens {
		t.Run(name, func(t *testing.T) {
			p := newVisionProvider(t)
			p.wrong.Store(true)
			s := open(t, reviewLoad(t, p, t.TempDir(), agent.Budget{}))
			for try := int64(1); try <= 2; try++ {
				if refused := s.turnOn(); !strings.Contains(refused, "vision-capable") || p.requests.Load() != try {
					t.Errorf("try %d: %q after %d requests; want the refusal after %d", try, refused, p.requests.Load(), try)
				}
			}
		})
	}
}
