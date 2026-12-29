package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/tools"
	"golang.org/x/net/websocket"
)

const fakeDoctorBrowserEnv = "DEEP_RESEARCH_FAKE_DOCTOR_BROWSER"
const fakeDoctorBrowserWSEnv = "DEEP_RESEARCH_FAKE_DOCTOR_BROWSER_WS"
const fakeDoctorBrowserArgsEnv = "DEEP_RESEARCH_FAKE_DOCTOR_BROWSER_ARGS"

// Like the reader's fake browser, this process exercises the actual launch,
// stderr, DevTools connection and cleanup without needing Chromium.
func fakeDoctorBrowser(mode string) int {
	_ = os.WriteFile(os.Getenv(fakeDoctorBrowserArgsEnv), []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	switch mode {
	case "exit":
		fmt.Fprintln(os.Stderr, "invented startup noise")
		fmt.Fprintln(os.Stderr, "sandbox unavailable")
		return 1
	case "ok":
		fmt.Fprintf(os.Stderr, "DevTools listening on %s\n", os.Getenv(fakeDoctorBrowserWSEnv))
	}
	time.Sleep(time.Minute)
	return 0
}

func fakeDoctorCDP(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			var msg struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if err := websocket.JSON.Receive(ws, &msg); err != nil {
				return
			}
			if msg.Method != "Browser.getVersion" {
				t.Errorf("unexpected DevTools method %q", msg.Method)
				return
			}
			_ = websocket.JSON.Send(ws, map[string]any{
				"id": msg.ID, "result": map[string]string{"product": "Chrome/123.0.0.0"},
			})
			// Keep the connection open until doctor disconnects.
			_ = websocket.JSON.Receive(ws, &msg)
		},
	})
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/browser/invented-id"
}

func doctorBrowserConfig(t *testing.T) Config {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeDoctorBrowserArgsEnv, t.TempDir()+"/args")
	return Config{BrowserPath: self, Scraper: "direct"}
}

func TestDiagnoseBrowserOptional(t *testing.T) {
	cfg := Config{SearXNGURL: "http://127.0.0.1:1", Scraper: "none"}
	for _, c := range Diagnose(context.Background(), cfg, nil) {
		if c.Name == "browser" {
			t.Errorf("browser check without browser_path: %+v", c)
		}
	}
	cfg.BrowserPath = "drsh-invented-missing-browser"
	var steps []string
	c := checkNamed(t, Diagnose(context.Background(), cfg, func(step string) {
		steps = append(steps, step)
	}), "browser")
	if c.OK || !strings.Contains(c.Detail, cfg.BrowserPath) || !strings.Contains(c.Fix, ServicesDoc) {
		t.Errorf("missing browser: %+v", c)
	}
	if got := strings.Join(steps, ","); got != "checking model,checking search,checking scraper,checking pdf,checking browser" {
		t.Errorf("progress: %s", got)
	}
}

func TestDoctorBrowserVersion(t *testing.T) {
	cfg := doctorBrowserConfig(t)
	t.Setenv(fakeDoctorBrowserEnv, "ok")
	t.Setenv(fakeDoctorBrowserWSEnv, fakeDoctorCDP(t))
	if c := checkBrowser(context.Background(), cfg, tools.NewBrowser(cfg.SearchOptions())); !c.OK || c.Warn || !strings.Contains(c.Detail, "Chrome/123.0.0.0") {
		t.Errorf("working browser: %+v", c)
	}
	raw, err := os.ReadFile(os.Getenv(fakeDoctorBrowserArgsEnv))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "--headless=new") || !strings.Contains(string(raw), "--proxy-server=http://127.0.0.1:") {
		t.Errorf("browser launch args: %s", raw)
	}
	for _, arg := range strings.Split(string(raw), "\n") {
		if profile, ok := strings.CutPrefix(arg, "--user-data-dir="); ok {
			if _, err := os.Stat(profile); !os.IsNotExist(err) {
				t.Errorf("profile left behind: %v", err)
			}
			return
		}
	}
	t.Error("browser started without a temporary profile")
}

func TestDoctorBrowserUnused(t *testing.T) {
	cfg := doctorBrowserConfig(t)
	t.Setenv(fakeDoctorBrowserEnv, "ok")
	t.Setenv(fakeDoctorBrowserWSEnv, fakeDoctorCDP(t))
	cfg.Scraper, cfg.FirecrawlURL = "firecrawl", "http://127.0.0.1:1"
	c := checkBrowser(context.Background(), cfg, tools.NewBrowser(cfg.SearchOptions()))
	if !c.OK || !c.Warn || !strings.Contains(c.Detail, "Chrome/123.0.0.0 is installed but unused") || !strings.Contains(c.Detail, "firecrawl") || c.Fix == "" {
		t.Errorf("browser beside another scraper: %+v", c)
	}
	cfg.Scraper = "none"
	c = checkBrowser(context.Background(), cfg, tools.NewBrowser(cfg.SearchOptions()))
	if !c.OK || !c.Warn || !strings.Contains(c.Detail, "installed but unused") {
		t.Errorf("browser without scraper: %+v", c)
	}
}

func TestDoctorBrowserStartupFailures(t *testing.T) {
	cfg := doctorBrowserConfig(t)
	browser := tools.NewBrowser(cfg.SearchOptions())
	t.Setenv(fakeDoctorBrowserEnv, "exit")
	c := checkBrowser(context.Background(), cfg, browser)
	if c.OK || !strings.Contains(c.Detail, "exited: sandbox unavailable") || strings.Contains(c.Detail, "invented startup noise") || !strings.Contains(c.Fix, ServicesDoc) {
		t.Errorf("browser exit: %+v", c)
	}
	t.Setenv(fakeDoctorBrowserEnv, "silent")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c = checkBrowser(ctx, cfg, browser)
	if c.OK || !strings.Contains(c.Detail, "timed out") || !strings.Contains(c.Fix, ServicesDoc) {
		t.Errorf("browser timeout: %+v", c)
	}
}

// DiagnoseScraper is the scraper, the PDF reader and, when one is set, the
// browser, each reported before it runs, with no model or search check.
func TestDiagnoseScraperSteps(t *testing.T) {
	for browser, want := range map[string]string{
		"":                              "checking scraper,checking pdf",
		"drsh-invented-missing-browser": "checking scraper,checking pdf,checking browser",
	} {
		var steps, names []string
		cfg := Config{SearXNGURL: "http://127.0.0.1:1", Scraper: "none", BrowserPath: browser}
		for _, c := range DiagnoseScraper(context.Background(), cfg, func(step string) { steps = append(steps, step) }) {
			names = append(names, "checking "+c.Name)
		}
		if got := strings.Join(steps, ","); got != want || strings.Join(names, ",") != want {
			t.Errorf("browser %q: steps %s, checks %v, want %s", browser, got, names, want)
		}
	}
}
