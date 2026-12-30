package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/update"
)

// stubUpdateCheck points the notice at a cache in a temp dir holding check,
// and counts cache lookups and background checks instead of making them.
func stubUpdateCheck(t *testing.T, check update.Check) (path string, lookups, refreshes *atomic.Int32, refreshed chan struct{}) {
	t.Helper()
	stubManager(t, update.Manager{})
	path = filepath.Join(t.TempDir(), "update-check.json")
	if !check.Checked.IsZero() {
		b, err := json.Marshal(check)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lookups, refreshes = &atomic.Int32{}, &atomic.Int32{}
	refreshed = make(chan struct{}, 8)
	oldPath, oldRefresh := updateCheckPath, refreshCheck
	updateCheckPath = func() (string, error) { lookups.Add(1); return path, nil }
	refreshCheck = func(string) { refreshes.Add(1); refreshed <- struct{}{} }
	t.Cleanup(func() { updateCheckPath, refreshCheck = oldPath, oldRefresh })
	return path, lookups, refreshes, refreshed
}

func TestUpdateNoticeNamesANewerCachedRelease(t *testing.T) {
	_, _, refreshes, _ := stubUpdateCheck(t, update.Check{Checked: time.Now().Add(-time.Hour), Latest: "v0.48.0"})
	n := newUpdateNotice("v0.47.0", config.Config{})
	want := "drsh v0.48.0 is available (you have v0.47.0): run drsh update"
	if got := n.line(); got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
	if got := n.note(); !strings.HasSuffix(got, want) {
		t.Errorf("note = %q, want it to end with %q", got, want)
	}
	// A fresh cache is the answer: no request on this launch.
	if refreshes.Load() != 0 {
		t.Errorf("fresh cache: %d background checks, want 0", refreshes.Load())
	}
}

func TestUpdateNoticeSilentWhenNothingNewer(t *testing.T) {
	recent := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name, version, latest string
	}{
		{"up to date", "v0.47.0", "v0.47.0"},
		{"newer installed", "v0.48.0", "v0.47.0"},
		{"never answered", "v0.47.0", ""},
	} {
		stubUpdateCheck(t, update.Check{Checked: recent, Latest: c.latest})
		n := newUpdateNotice(c.version, config.Config{})
		if got := n.line() + n.note(); got != "" {
			t.Errorf("%s: notice %q, want none", c.name, got)
		}
	}
}

// A stale or missing cache starts one check in the background, however
// often the start screen opens, and the screen does not wait for it: the
// notice comes from what was cached, here nothing.
func TestUpdateNoticeRefreshesAStaleCacheOnceInTheBackground(t *testing.T) {
	for name, check := range map[string]update.Check{
		"missing": {},
		"stale":   {Checked: time.Now().Add(-2 * update.CheckInterval), Latest: "v0.47.0"},
	} {
		_, _, refreshes, refreshed := stubUpdateCheck(t, check)
		n := newUpdateNotice("v0.47.0", config.Config{})
		for range 3 {
			if got := n.note(); got != "" {
				t.Errorf("%s: notice %q before any newer release is known", name, got)
			}
		}
		select {
		case <-refreshed:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no background check started", name)
		}
		if refreshes.Load() != 1 {
			t.Errorf("%s: %d background checks for three screens, want 1", name, refreshes.Load())
		}
	}
}

// A cache past its day still names the release its last successful check
// found while the next check runs, as the ticket's design asks: the notice
// from the cache at once, the refresh for next time. Holding it back until a
// fresh check answered would hide it from anyone who opens drsh once a day,
// every time. A check that fails clears the answer for the launches after it
// (update.TestFailedRefreshIsStampedAndShowsNoNotice).
func TestStaleCacheStillNamesItsReleaseWhileChecking(t *testing.T) {
	_, _, refreshes, refreshed := stubUpdateCheck(t, update.Check{Checked: time.Now().Add(-2 * update.CheckInterval), Latest: "v0.48.0"})
	n := newUpdateNotice("v0.47.0", config.Config{})
	if got := n.line(); got != "drsh v0.48.0 is available (you have v0.47.0): run drsh update" {
		t.Errorf("line = %q, want the cached v0.48.0", got)
	}
	select {
	case <-refreshed:
	case <-time.After(5 * time.Second):
		t.Fatal("no background check for a stale cache")
	}
	if refreshes.Load() != 1 {
		t.Errorf("%d background checks, want 1", refreshes.Load())
	}
}

// Source builds and update_check: false get no notice and no request: drsh
// update refuses a source build, so the advice would be wrong, and an
// opted-out user asked for no network call at all.
func TestUpdateNoticeOffMakesNoCheck(t *testing.T) {
	_, lookups, refreshes, _ := stubUpdateCheck(t, update.Check{Checked: time.Now().Add(-2 * update.CheckInterval), Latest: "v0.48.0"})
	for _, c := range []struct {
		name, version string
		cfg           config.Config
	}{
		{"dev build", "dev", config.Config{}},
		{"git describe build", "v0.47.0-3-gc8b3b08-dirty", config.Config{}},
		{"update_check: false", "v0.47.0", config.Config{NoUpdateCheck: true}},
	} {
		n := newUpdateNotice(c.version, c.cfg)
		if n != nil {
			t.Errorf("%s: notice made, want nil", c.name)
		}
		if got := n.note() + n.line(); got != "" {
			t.Errorf("%s: notice %q, want none", c.name, got)
		}
	}
	if lookups.Load() != 0 || refreshes.Load() != 0 {
		t.Errorf("off: %d cache lookups and %d checks, want none", lookups.Load(), refreshes.Load())
	}
}

// Scripts and the Pi extension read drsh's output: a bare drsh into a pipe,
// -p --silent and --jsonl print no notice and never look at the cache or the
// network, even on a released build with a newer release cached.
func TestNoUpdateNoticeWithoutATerminal(t *testing.T) {
	_, lookups, refreshes, _ := stubUpdateCheck(t, update.Check{Checked: time.Now().Add(-2 * update.CheckInterval), Latest: "v9.0.0"})
	for _, args := range [][]string{
		nil,
		{"-p", "q", "--silent"},
		{"-p", "q", "--jsonl"},
	} {
		dir := t.TempDir()
		deps := Deps{
			Assistant: always(stub{}),
			Config: config.Config{DataFile: filepath.Join(dir, "runs.jsonl"),
				Config: agent.Config{ModelCallTimeout: time.Second}},
		}
		cmd := New(func() (Deps, error) { return deps, nil })
		cmd.Version = "v0.47.0"
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetIn(strings.NewReader(""))
		if args != nil {
			args = append(args, "--reports", dir)
		}
		cmd.SetArgs(args)
		_ = cmd.Execute()
		if all := out.String() + errOut.String(); strings.Contains(all, "is available") || strings.Contains(all, "v9.0.0") {
			t.Errorf("args %q: notice in headless output:\n%s", args, all)
		}
	}
	if lookups.Load() != 0 || refreshes.Load() != 0 {
		t.Errorf("headless: %d cache lookups and %d checks, want none", lookups.Load(), refreshes.Load())
	}
}

// serve names a newer release only with both its streams on a terminal:
// stdout piped (a script) or stderr redirected (a service's log) gets no
// notice and makes no check.
func TestServeNoticeNeedsBothStreamsOnATerminal(t *testing.T) {
	_, lookups, refreshes, _ := stubUpdateCheck(t, update.Check{Checked: time.Now().Add(-2 * update.CheckInterval), Latest: "v0.48.0"})
	var stdout, stderr bytes.Buffer
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.Version = "v0.47.0"
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	old := streamIsTerminal
	t.Cleanup(func() { streamIsTerminal = old })
	for _, c := range []struct {
		name     string
		terminal map[any]bool
		want     bool
	}{
		{"stdout piped", map[any]bool{&stderr: true}, false},
		{"stderr redirected", map[any]bool{&stdout: true}, false},
		{"neither", map[any]bool{}, false},
		{"both", map[any]bool{&stdout: true, &stderr: true}, true},
	} {
		streamIsTerminal = func(w any) bool { return c.terminal[w] }
		if got := serveNotice(cmd, config.Config{}) != nil; got != c.want {
			t.Errorf("%s: notice made = %v, want %v", c.name, got, c.want)
		}
		if !c.want && (lookups.Load() != 0 || refreshes.Load() != 0) {
			t.Errorf("%s: %d cache lookups, %d checks; want none", c.name, lookups.Load(), refreshes.Load())
		}
	}
}

func TestServeBannerShowsTheNoticeAsARow(t *testing.T) {
	var b bytes.Buffer
	line := "drsh v0.48.0 is available (you have v0.47.0): run drsh update"
	serveBanner(&b, "http://localhost:7777", "reports", agent.Setup{Model: "m"}, line, false)
	if !strings.Contains(b.String(), "update   "+line) {
		t.Errorf("banner lacks the update row:\n%s", b.String())
	}
	b.Reset()
	serveBanner(&b, "http://localhost:7777", "reports", agent.Setup{Model: "m"}, "", false)
	if strings.Contains(b.String(), "update") {
		t.Errorf("banner has an update row with nothing to say:\n%s", b.String())
	}
}

// On a packaged drsh the notice names the manager's command, since drsh
// update refuses there. The manager is asked once however often the start
// screen opens, and not at all with nothing newer to name.
func TestUpdateNoticeNamesTheManagersCommand(t *testing.T) {
	recent := time.Now().Add(-time.Hour)
	for latest, want := range map[string]struct {
		asked int
		line  string
	}{
		"v0.48.0": {1, "drsh v0.48.0 is available (you have v0.47.0): run brew upgrade drsh"},
		"v0.47.0": {0, ""},
	} {
		stubUpdateCheck(t, update.Check{Checked: recent, Latest: latest})
		asked := 0
		managedBy = func() update.Manager {
			asked++
			return update.Manager{Name: "Homebrew", Upgrade: "brew upgrade drsh"}
		}
		n := newUpdateNotice("v0.47.0", config.Config{})
		n.note()
		if got := n.line(); got != want.line || asked != want.asked {
			t.Errorf("latest %s: line %q after asking %d times, want %q after %d", latest, got, asked, want.line, want.asked)
		}
	}
}
