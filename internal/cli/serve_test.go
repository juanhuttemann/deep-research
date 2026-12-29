package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/store"
)

// serve said only "serving on <url>": nothing of the model or search a
// launch from the page would use, or how to stop it.
func TestServeBannerSaysWhatRunsUse(t *testing.T) {
	var b bytes.Buffer
	serveBanner(&b, "http://localhost:7777", "reports",
		agent.Setup{Model: "glm-5", Provider: "openrouter.ai", Search: "searxng", Pages: "firecrawl"}, "", false)
	got := b.String()
	for _, want := range []string{"http://localhost:7777", "glm-5", "openrouter.ai", "searxng", "firecrawl", "reports", "ctrl+c"} {
		if !strings.Contains(got, want) {
			t.Errorf("banner lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("escapes in a banner without colour:\n%q", got)
	}
}

// putRun saves a finished run at the slash path name under dir.
func putRun(t *testing.T, dir, name string) string {
	t.Helper()
	return putFile(t, dir, name, `{"question":"Do otters nap?","timestamp":"2026-01-02T03:04:05Z","report":"Yes."}`)
}

func putFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// targetOf is what drsh serve serves and opens for args.
func targetOf(t *testing.T, args ...string) (reports, page string, err error) {
	t.Helper()
	cmd := serveCmd(func() (Deps, error) { return Deps{}, nil })
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return serveTarget(cmd, cmd.Flags().Args())
}

func TestServeTargetOfARun(t *testing.T) {
	dir := t.TempDir()
	folder := putRun(t, dir, "otters/otters.json")
	flat := putRun(t, dir, "old & dry 1.json")
	replayed := putRun(t, dir, "replay/otters.json")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		link = dir // Windows without the right to make links
	}
	for _, tc := range []struct {
		name          string
		args          []string
		reports, page string
	}{
		{"no run", nil, "reports", ""},
		{"no run, a folder given", []string{"--reports", dir}, dir, ""},
		{"in a folder of its own", []string{folder}, dir, "/?run=otters%2Fotters.json"},
		{"flat, with a name to encode", []string{flat}, dir, "/?run=old+%26+dry+1.json"},
		{"a replay", []string{replayed}, filepath.Join(dir, "replay"), "/?run=otters.json"},
		{"inside --reports", []string{folder, "--reports", dir}, dir, "/?run=otters%2Fotters.json"},
		{"a replay inside --reports", []string{replayed, "--reports", dir}, dir, "/?run=replay%2Fotters.json"},
		{"its own folder as --reports", []string{folder, "--reports", filepath.Dir(folder)}, filepath.Dir(folder), "/?run=otters.json"},
		{"--reports through a link", []string{folder, "--reports", link}, link, "/?run=otters%2Fotters.json"},
	} {
		reports, page, err := targetOf(t, tc.args...)
		if err != nil || (reports != tc.reports && !isSame(reports, tc.reports)) || page != tc.page {
			t.Errorf("%s: serves %q at %q (%v), want %q at %q", tc.name, reports, page, err, tc.reports, tc.page)
		}
	}
}

// Named from inside its own folder, a run has no folder in its path, and was
// taken for a flat one: its folder would be served as the reports directory.
func TestServeTargetFromInsideTheRunsFolder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(filepath.Dir(putRun(t, dir, "otters/otters.json")))
	reports, page, err := targetOf(t, "otters.json")
	if err != nil || !isSame(reports, dir) || page != "/?run=otters%2Fotters.json" {
		t.Errorf("serves %q at %q (%v), want %q", reports, page, err, dir)
	}
}

// Where the file system ignores case, a run typed in another case was taken
// for a flat one: refused with --reports, and without it served from its own
// folder.
func TestServeTargetInAnotherCase(t *testing.T) {
	dir := t.TempDir()
	putRun(t, dir, "otters/otters.json")
	if _, err := os.Stat(filepath.Join(dir, "OTTERS")); err != nil {
		t.Skip("the file system tells case apart")
	}
	for _, typed := range []string{"Otters/otters.json", "otters/Otters.JSON", "OTTERS/OTTERS.JSON"} {
		path := filepath.Join(dir, filepath.FromSlash(typed))
		for _, args := range [][]string{{path}, {path, "--reports", dir}} {
			reports, page, err := targetOf(t, args...)
			if err != nil || !isSame(reports, dir) || page != "/?run=otters%2Fotters.json" {
				t.Errorf("%q: serves %q at %q (%v)", args, reports, page, err)
			}
		}
	}
}

// On WSL explorer.exe opens no page for a URL with a query, as a run's is.
func TestWSLOpensARunsPage(t *testing.T) {
	missing := func(string) (string, error) { return "", errors.New("not found") }
	env := func(k string) string { return map[string]string{"WSL_INTEROP": "/run/WSL/1_interop"}[k] }
	url := "http://localhost:1/?run=otters.json"
	if name, args := browserCommand("linux", env, missing, url); name != "rundll32.exe" || !slices.Equal(args, []string{"url.dll,FileProtocolHandler", url}) {
		t.Errorf("opens with %s %q", name, args)
	}
}

// From a working folder reached through a link, ".." is the parent of the
// folder and not of the link. The path was made absolute from $PWD, which names
// the link, and the run beside the link was opened, or the one asked for was
// said to be missing.
func TestServeTargetFromALinkedFolder(t *testing.T) {
	for _, decoy := range []bool{false, true} {
		real, home := t.TempDir(), t.TempDir()
		current := filepath.Join(real, "current")
		if err := os.Mkdir(current, 0o755); err != nil {
			t.Fatal(err)
		}
		putRun(t, real, "reports/otters/otters.json")
		if decoy {
			putRun(t, home, "reports/otters/otters.json")
		}
		link := filepath.Join(home, "research")
		if err := os.Symlink(current, link); err != nil {
			t.Skip("no right to make links")
		}
		if !isSame(link+"/../reports", filepath.Join(real, "reports")) {
			t.Skip("the system takes .. off a path by its name")
		}
		t.Chdir(link) // sets $PWD to it, as a shell does
		up := filepath.FromSlash("../reports")
		for _, args := range [][]string{
			{up + "/otters/otters.json"},
			{up + "/otters/otters.json", "--reports", up},
			{link + "/../reports/otters/otters.json"},
		} {
			reports, page, err := targetOf(t, args...)
			if err != nil || !isSame(reports, filepath.Join(real, "reports")) || page != "/?run=otters%2Fotters.json" {
				t.Errorf("%q, a run beside the link %v: serves %q at %q (%v)", args, decoy, reports, page, err)
			}
		}
	}
}

// linkedFolder makes home/research a link to real/current, with a reports
// folder in real, and works from the link as a shell does. With decoy, home
// has a reports folder too, where ".." taken off the link's name leads.
func linkedFolder(t *testing.T, decoy bool) (realReports string) {
	t.Helper()
	base := t.TempDir()
	if root, err := filepath.EvalSymlinks(base); err == nil {
		base = root // macOS keeps its temporary folder behind a link
	}
	current, home := filepath.Join(base, "real", "current"), filepath.Join(base, "home")
	realReports = filepath.Join(base, "real", "reports")
	dirs := []string{current, home, realReports}
	if decoy {
		dirs = append(dirs, filepath.Join(home, "reports"))
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "research")
	if err := os.Symlink(current, link); err != nil {
		t.Skip("no right to make links")
	}
	t.Chdir(link) // sets $PWD to it, as a shell does
	if !isSame(filepath.FromSlash("../reports"), realReports) {
		t.Skip("the system takes .. off a path by its name")
	}
	return realReports
}

// bannerReports is the folder the banner names for reports.
func bannerReports(t *testing.T, reports string) string {
	t.Helper()
	var b bytes.Buffer
	serveBanner(&b, "http://localhost:7777", reports, agent.Setup{Model: "m"}, "", false)
	for line := range strings.Lines(b.String()) {
		if named, ok := strings.CutPrefix(strings.TrimSpace(line), "reports "); ok {
			return strings.TrimSpace(named)
		}
	}
	t.Fatalf("banner has no reports row:\n%s", b.String())
	return ""
}

// From a working folder reached through a link, the banner took ".." off the
// link's name, and named a folder that is not the one served.
func TestServeBannerNamesTheServedFolder(t *testing.T) {
	for _, decoy := range []bool{false, true} {
		t.Run(fmt.Sprintf("a folder beside the link %v", decoy), func(t *testing.T) {
			want := linkedFolder(t, decoy)
			if got := bannerReports(t, filepath.FromSlash("../reports")); got != want {
				t.Errorf("banner names %q, want %q", got, want)
			}
		})
	}
}

// A path that already names the served folder stays as the reader knows it,
// links included.
func TestServeBannerKeepsAPathThatIsRight(t *testing.T) {
	linkedFolder(t, false)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("reports", 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(wd, "reports")
	for _, reports := range []string{"reports", want} {
		if got := bannerReports(t, reports); got != want {
			t.Errorf("%q: banner names %q, want %q", reports, got, want)
		}
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("reports", 0o755); err != nil {
		t.Fatal(err)
	}
	if want, err = filepath.Abs("reports"); err != nil {
		t.Fatal(err)
	}
	if got := bannerReports(t, "reports"); got != want {
		t.Errorf("ordinary folder: banner names %q, want %q", got, want)
	}
}

// The history named a run saved from such a folder by the same wrong path, and
// drsh list then took its report for a deleted one.
func TestHistoryNamesARunSavedFromALinkedFolder(t *testing.T) {
	for _, decoy := range []bool{false, true} {
		t.Run(fmt.Sprintf("a folder beside the link %v", decoy), func(t *testing.T) {
			reports := linkedFolder(t, decoy)
			history := filepath.Join(t.TempDir(), "r.jsonl")
			deps := Deps{Assistant: always(stub{}),
				Config: config.Config{DataFile: history, Config: agent.Config{ModelCallTimeout: 5 * time.Second}}}
			cmd := New(func() (Deps, error) { return deps, nil })
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetIn(strings.NewReader(""))
			cmd.SetArgs([]string{"-p", "Do otters nap?", "--silent", "--reports", filepath.FromSlash("../reports")})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var saved []store.ResearchResult
			_, _ = store.Open(history).Each(func(r store.ResearchResult) { saved = append(saved, r) })
			if len(saved) != 1 {
				t.Fatalf("history holds %d runs, want one", len(saved))
			}
			path := saved[0].JSONPath
			if !strings.HasPrefix(path, reports+string(filepath.Separator)) || reportGone(path, saved[0].Timestamp) {
				t.Errorf("history names %q, want the run's file in %q", path, reports)
			}
		})
	}
}

// A run without a .json has no path to save, and not the working folder's.
func TestOpenedPathOfNoPath(t *testing.T) {
	if got := openedPath(""); got != "" {
		t.Errorf("openedPath of no path = %q", got)
	}
}

// A link to a run's folder, or to its file, has a name of its own, and hid
// that the run is in a folder: it was refused with --reports, and without it
// the run's folder was served as the reports directory.
func TestServeTargetThroughALinkToTheRun(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	run := putRun(t, dir, "otters/otters.json")
	folder, file := filepath.Join(home, "current-run"), filepath.Join(home, "latest.json")
	if err := errors.Join(os.Symlink(filepath.Dir(run), folder), os.Symlink(run, file)); err != nil {
		t.Skip("no right to make links")
	}
	t.Chdir(folder) // sets $PWD to it, as a shell does
	for _, typed := range []string{"otters.json", filepath.Join(folder, "otters.json"), file} {
		for _, args := range [][]string{{typed}, {typed, "--reports", dir}} {
			reports, page, err := targetOf(t, args...)
			if err != nil || !isSame(reports, dir) || page != "/?run=otters%2Fotters.json" {
				t.Errorf("%q: serves %q at %q (%v)", args, reports, page, err)
			}
		}
	}
}

// A run whose folder in --reports is a link is still found by the link's name.
func TestServeTargetNamedByALinkInReports(t *testing.T) {
	dir := t.TempDir()
	putRun(t, dir, "store/otters.json")
	if err := os.Symlink("store", filepath.Join(dir, "otters")); err != nil {
		t.Skip("no right to make links")
	}
	reports, page, err := targetOf(t, filepath.Join(dir, "otters", "otters.json"), "--reports", dir)
	if err != nil || reports != dir || page != "/?run=otters%2Fotters.json" {
		t.Errorf("serves %q at %q (%v)", reports, page, err)
	}
}

// Whatever is no finished run the page can open is refused before the
// configuration is loaded, so before anything listens.
func TestServeRefusesWhatIsNoRun(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	run := putRun(t, dir, "otters/otters.json")
	outside := putRun(t, other, "seals.json")
	args := map[string]struct {
		args []string
		want string
	}{
		"missing":           {[]string{filepath.Join(dir, "none.json")}, "there is no run"},
		"a folder":          {[]string{dir}, "--reports DIR"},
		"two runs":          {[]string{run, outside}, "at most one"},
		"latest and file":   {[]string{"--latest", run}, "either --latest or a run path"},
		"latest and folder": {[]string{"--latest", filepath.Dir(run)}, "either --latest or a run path"},
		"latest empty":      {[]string{"--latest", "--reports", t.TempDir()}, "no finished runs in"},
		"latest missing":    {[]string{"--latest", "--reports", filepath.Join(dir, "none")}, "no finished runs in"},
		"a checkpoint":      {[]string{putRun(t, dir, "otters.1.partial.json")}, "not a finished run"},
		"a trace":           {[]string{putRun(t, dir, "otters.trace.json")}, "not a finished run"},
		"a report":          {[]string{putFile(t, dir, "otters/otters.md", "Yes.")}, "not a finished run"},
		"other JSON":        {[]string{putFile(t, dir, "plan.json", `{"topics":[]}`)}, "not a run's .json"},
		"broken JSON":       {[]string{putFile(t, dir, "cut.json", `{"question":`)}, "not a run's .json"},
		"outside --reports": {[]string{outside, "--reports", dir}, "not in the reports directory"},
		"no such --reports": {[]string{run, "--reports", filepath.Join(dir, "none")}, "not in the reports directory"},
		"too deep":          {[]string{putRun(t, dir, "a/b/b.json"), "--reports", dir}, "not in the reports directory"},
	}
	link := filepath.Join(dir, "linked.json")
	if err := os.Symlink(outside, link); err == nil {
		args["a link out of the directory"] = struct {
			args []string
			want string
		}{[]string{link, "--reports", dir}, "cannot be read"}
	}
	// As a named pipe, which has no portable call to make one.
	socket := filepath.Join(dir, "socket.json")
	if ln, err := net.Listen("unix", socket); err == nil {
		defer func() { _ = ln.Close() }()
		args["no regular file"] = struct {
			args []string
			want string
		}{[]string{socket}, "not a regular file"}
	}
	for name, tc := range args {
		cmd := serveCmd(func() (Deps, error) { t.Errorf("%s: loaded", name); return Deps{}, errors.New("loaded") })
		cmd.SetArgs(append(tc.args, "--no-open", "--addr", "127.0.0.1:0"))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "none")); !os.IsNotExist(err) {
		t.Errorf("the missing --reports was made: %v", err)
	}
}

// The banner and the browser get the run's own URL, and the bare one with no
// run.
func TestServeOpensTheRunsPage(t *testing.T) {
	saved := openBrowser
	t.Cleanup(func() { openBrowser = saved })
	dir := t.TempDir()
	run := putRun(t, dir, "otters/otters.json")
	for _, tc := range []struct {
		args []string
		page string
	}{
		{[]string{run}, "/?run=otters%2Fotters.json"},
		{[]string{"--latest", "--reports", dir}, "/?run=otters%2Fotters.json"},
		{[]string{"--reports", t.TempDir()}, ""},
	} {
		opened := make(chan string, 1)
		openBrowser = func(url string) (bool, error) {
			opened <- url
			panic(errServed) // the server never returns by itself
		}
		var log bytes.Buffer
		func() {
			defer func() {
				if r := recover(); r != nil && r != errServed {
					panic(r)
				}
			}()
			cmd := serveCmd(func() (Deps, error) { return Deps{Config: config.Config{}}, nil })
			cmd.SetArgs(append(tc.args, "--addr", "127.0.0.1:0"))
			cmd.SetErr(&log)
			cmd.SetOut(io.Discard)
			t.Errorf("serve ended: %v", cmd.ExecuteContext(t.Context()))
		}()
		if len(opened) == 0 {
			t.Fatal("no page was opened")
		}
		url := <-opened
		port, page, _ := strings.Cut(strings.TrimPrefix(url, "http://localhost:"), "/")
		if page != strings.TrimPrefix(tc.page, "/") || port == "" || !strings.Contains(log.String(), "➜ "+url+"\n") {
			t.Errorf("opened %q, want page %q, and in the banner:\n%s", url, tc.page, log.String())
		}
		if c, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
			_ = c.Close()
			t.Error("the listener was left open")
		}
	}
}

var errServed = errors.New("served")

// A serve another program runs gives its address as JSON on stdout, opens no
// page by itself, and ends when that program's end of stdin closes: a Pi
// that was killed left its server running for good.
func TestManagedServeEndsWithItsStdin(t *testing.T) {
	saved := openBrowser
	t.Cleanup(func() { openBrowser = saved })
	openBrowser = func(url string) (bool, error) { t.Errorf("opened %s", url); return true, nil }
	in, hold := io.Pipe()
	out, stdout := io.Pipe()
	cmd := serveCmd(func() (Deps, error) { return Deps{Config: config.Config{}}, nil })
	cmd.SetArgs([]string{"--managed", "--no-open", "--addr", "127.0.0.1:0", "--reports", t.TempDir()})
	cmd.SetIn(in)
	cmd.SetOut(stdout)
	cmd.SetErr(io.Discard)
	ended := make(chan error, 1)
	go func() { ended <- cmd.ExecuteContext(t.Context()) }()
	var at struct {
		URL    string
		Opened *bool
	}
	if err := json.NewDecoder(out).Decode(&at); err != nil || !strings.HasPrefix(at.URL, "http://localhost:") || at.Opened != nil {
		t.Fatalf("stdout = %+v, %v; want the address", at, err)
	}
	resp, err := http.Get(at.URL + "/api/live")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_ = hold.Close()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("serve ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve outlived its stdin")
	}
}

func TestManagedServeReportsSavedRunsPageAndBrowserStatus(t *testing.T) {
	saved := openBrowser
	t.Cleanup(func() { openBrowser = saved })
	dir := t.TempDir()
	run := putRun(t, dir, "otters/otters.json")
	for _, tc := range []struct {
		name   string
		args   []string
		opened bool
		err    error
	}{
		{"opened", []string{run}, true, nil},
		{"headless", []string{run}, false, nil},
		{"failed", []string{run}, false, errors.New("browser unavailable")},
		{"suppressed", []string{run, "--no-open"}, false, nil},
		{"latest", []string{"--latest", "--reports", dir}, true, nil},
		{"latest suppressed", []string{"--latest", "--reports", dir, "--no-open"}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var target string
			openBrowser = func(url string) (bool, error) {
				target = url
				return tc.opened, tc.err
			}
			cmd := serveCmd(func() (Deps, error) { return Deps{Config: config.Config{}}, nil })
			cmd.SetArgs(append([]string{"--managed", "--addr=127.0.0.1:0"}, tc.args...))
			in, hold := io.Pipe()
			defer hold.Close()
			out, stdout := io.Pipe()
			defer out.Close()
			cmd.SetIn(in)
			cmd.SetOut(stdout)
			cmd.SetErr(io.Discard)
			ended := make(chan error, 1)
			go func() {
				ended <- cmd.ExecuteContext(t.Context())
				_ = stdout.Close()
			}()
			var ready struct {
				URL    string
				Opened *bool
			}
			if err := json.NewDecoder(out).Decode(&ready); err != nil {
				t.Fatal(err)
			}
			_ = hold.Close()
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(ready.URL, "http://localhost:") || !strings.HasSuffix(ready.URL, "/?run=otters%2Fotters.json") || ready.Opened == nil || *ready.Opened != tc.opened {
				t.Errorf("ready = %+v, want the report URL and opened=%v", ready, tc.opened)
			}
			wantTarget := ready.URL
			if slices.Contains(tc.args, "--no-open") {
				wantTarget = ""
			}
			if target != wantTarget {
				t.Errorf("browser target = %q, ready URL = %q", target, ready.URL)
			}
		})
	}
}

func TestServeOnATakenPortSaysTheWayOn(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	addr := ln.Addr().String()
	want := addr + " is already in use, perhaps by another drsh serve: stop it, or use --addr 127.0.0.1:0 for any free port"

	dir := t.TempDir()
	run := putRun(t, dir, "otters/otters.json")
	for _, tc := range []struct {
		name string
		args []string
		demo bool
	}{
		{"serve", []string{"--no-open", "--addr", addr, "--reports", dir}, false},
		{"serve run", []string{"--no-open", "--addr", addr, run}, false},
		{"serve latest", []string{"--no-open", "--addr", addr, "--latest", "--reports", dir}, false},
		{"demo serve", []string{"--serve", "--no-open", "--addr", addr}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := serveCmd(func() (Deps, error) { return Deps{Config: config.Config{}}, nil })
			if tc.demo {
				cmd = demoCmd()
			}
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			err := cmd.ExecuteContext(t.Context())
			if err == nil {
				t.Fatalf("%s succeeded on taken port %s", tc.name, addr)
			}
			if err.Error() != want {
				t.Errorf("%s error = %q, want %q", tc.name, err.Error(), want)
			}
		})
	}
}
