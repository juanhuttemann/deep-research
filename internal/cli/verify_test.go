package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

func writeVerifyRun(t *testing.T, url, text string) string {
	t.Helper()
	raw, err := json.Marshal(&ui.Meta{Version: "1", Question: "How long does tea steep?", Timestamp: time.Unix(1700000000, 0),
		Report: "Two minutes ([Tea](" + url + ")).", Citations: []ui.MetaCitation{{URL: url, Title: "Tea", Status: "ok"}},
		Pages: map[string]string{url: text}, Passages: []ui.MetaPassage{{Page: url, Quote: "Tea steeps for two minutes.", Located: true}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tea.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runVerifyCmd(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := New(func() (Deps, error) { t.Fatal("drsh verify loaded the configuration"); return Deps{}, nil })
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"verify"}, args...))
	err = cmd.Execute()
	return out.String(), errOut.String(), err
}

// drsh verify needs no configuration, fails only under --strict, and saves
// nothing it was not asked to.
func TestVerifyCommand(t *testing.T) {
	good := writeVerifyRun(t, "https://tea.example/a", "Tea steeps for two minutes.")
	bad := writeVerifyRun(t, "https://tea.example/a", "Tea steeps for ten minutes.")
	for _, tc := range []struct {
		args []string
		want string
		err  string
	}{
		{[]string{good}, "1 verified", ""},
		{[]string{good, "--strict"}, "1 verified", ""},
		{[]string{bad}, "1 mismatch", ""},
		{[]string{bad, "--strict"}, "1 mismatch", "1 mismatch, 0 unreachable"},
	} {
		out, _, err := runVerifyCmd(t, tc.args...)
		if !strings.Contains(out, tc.want) || (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%v: error %v\n%s", tc.args[1:], err, out)
		}
	}
	receipt := strings.TrimSuffix(bad, ".json") + ui.ReceiptSuffix
	if _, err := os.Stat(receipt); !os.IsNotExist(err) {
		t.Fatalf("a receipt was saved without --save: %v", err)
	}
	// The receipt is saved even when the strict check fails.
	before, _ := os.ReadFile(bad)
	out, stderr, err := runVerifyCmd(t, bad, "--json", "--save", "--strict")
	saved, readErr := os.ReadFile(receipt)
	if err == nil || readErr != nil || string(saved) != out || !strings.Contains(stderr, receipt) {
		t.Errorf("error %v, %v; stderr %q\nstdout %s\nsaved %s", err, readErr, stderr, out, saved)
	}
	if after, _ := os.ReadFile(bad); !bytes.Equal(before, after) {
		t.Error("the run's .json changed")
	}
	if _, _, err := runVerifyCmd(t, receipt); err == nil {
		t.Error("a receipt was verified as a run")
	}
}

// A run file naming a private address does not make --live reach it.
func TestVerifyLiveRefusesPrivateAddresses(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	out, _, err := runVerifyCmd(t, writeVerifyRun(t, srv.URL+"/a", "Tea steeps for two minutes."), "--live", "--json")
	if err != nil || hits.Load() != 0 || strings.Count(out, `"reason": "target_rejected"`) != 2 {
		t.Errorf("error %v, %d requests\n%s", err, hits.Load(), out)
	}
}

// --live keeps to respect_robots, so it does not go on without the setting
// when the configuration cannot be read; a check offline needs none.
func TestVerifyLiveReadsTheRobotsSetting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEEP_RESEARCH_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("respect_robots: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := writeVerifyRun(t, "https://tea.example/a", "Tea steeps for two minutes.")
	if _, _, err := runVerifyCmd(t, run, "--live"); err == nil || !strings.Contains(err.Error(), "respect_robots") {
		t.Errorf("--live: err = %v, want the unread setting", err)
	}
	if _, _, err := runVerifyCmd(t, run); err != nil {
		t.Errorf("offline: %v", err)
	}
}
