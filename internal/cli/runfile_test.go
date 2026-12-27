package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

func TestCommandsTakeRunFolder(t *testing.T) {
	exportEnv(t)
	for _, suffix := range []string{"", "/", "--latest"} {
		flat, _, deps := checkedRun(t, nil)
		dir := strings.TrimSuffix(flat, ".json")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, filepath.Base(flat))
		if err := os.Rename(flat, file); err != nil {
			t.Fatal(err)
		}
		args := []string{dir + suffix}
		if suffix == "--latest" {
			args = []string{"--latest", "--reports", filepath.Dir(dir)}
			older := putRun(t, filepath.Dir(dir), "older.json")
			earlier := time.Now().Add(-time.Hour)
			if err := os.Chtimes(older, earlier, earlier); err != nil {
				t.Fatal(err)
			}
		}
		url, bodies := fakeProvider(t, func(int) string { return "A saved answer." })
		deps.Config.OpenAIBaseURL = url
		deps.Config.OpenAIAPIKey = "k"
		deps.Config.OpenAIModel = "test"
		for _, tc := range []struct {
			name  string
			flags []string
			want  string
		}{
			{"view", nil, "Acme is fast."},
			{"audit", nil, "Acme is fast"},
			{"ask", []string{"-p", "How fast?"}, "A saved answer."},
			{"ask", []string{"--history"}, "A saved answer."},
			{"export", []string{"--md", filepath.Join(dir, "copy.md")}, "copy.md"},
			{"reshape", []string{"--format", "brief", "--silent"}, "The rewritten report."},
		} {
			cmd := New(func() (Deps, error) { return deps, nil })
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append(append([]string{tc.name}, args...), tc.flags...))
			if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), tc.want) {
				t.Errorf("%s %q: %v, stdout %q, stderr %q", tc.name, args, err, out.String(), stderr.String())
			}
		}
		if len(*bodies) != 1 || !strings.Contains((*bodies)[0], "Is Acme worth it?") {
			t.Errorf("ask sent the wrong run: %v", *bodies)
		}
		if suffix == "--latest" {
			continue
		}
		arg := args[0]
		reports, page, err := targetOf(t, arg)
		if err != nil || !isSame(reports, filepath.Dir(dir)) || !strings.Contains(page, "%2F"+filepath.Base(file)) {
			t.Errorf("serve %q: reports %q, page %q, error %v", arg, reports, page, err)
		}
		_, err = deleteRunCmd(t, arg, "--yes")
		wantRefused(t, err, deleteTakes)
		wantKept(t, file)
	}
}

func TestLatestUsesFinishedSessionsInDefaultReports(t *testing.T) {
	t.Chdir(t.TempDir())
	older := putFile(t, "reports", "older.json", `{"question":"Old?","report":"Asked about last."}`)
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, earlier, earlier); err != nil {
		t.Fatal(err)
	}
	putRun(t, "reports", "new/new.json")
	checkLatest := func(want, page string) {
		t.Helper()
		cmd := New(func() (Deps, error) { t.Fatal("loaded configuration"); return Deps{}, nil })
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"view", "--latest"})
		if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("view --latest: %v, stdout %q, want %q", err, out.String(), want)
		}
		if dir, got, err := targetOf(t, "--latest"); err != nil || dir != "reports" || got != page {
			t.Errorf("serve --latest: directory %q, page %q, error %v, want reports and %q", dir, got, err, page)
		}
	}
	checkLatest("Do otters nap?", "/?run=new%2Fnew.json")
	if err := appendTurn(older, agent.Turn{Question: "Why?", Answer: "Because."}, ""); err != nil {
		t.Fatal(err)
	}
	putFile(t, "reports", "cut.partial.json", `{"version":1,"question":"Cut short?","plan":[{"name":"topic"}]}`)
	putRun(t, "reports", "new.trace.json")
	putRun(t, "reports", "replay/run.json")
	putFile(t, "reports", "helper.json", `{"question":"Plan?","plan":[]}`)
	putFile(t, "reports", "broken.json", `{"question":"Broken?","timestamp":"2026-01-02T03:04:05Z",`)
	checkLatest("Asked about last.", "/?run=older.json")
}

func TestRunSelectionFailsBeforeSettings(t *testing.T) {
	exportEnv(t)
	putFile(t, os.Getenv("DEEP_RESEARCH_CONFIG_DIR"), "config.yaml", "invalid: [")
	dir := t.TempDir()
	for _, name := range []string{"view", "audit", "ask", "export", "reshape"} {
		for _, tc := range []struct {
			args []string
			want string
		}{
			{nil, "or use --latest"},
			{[]string{"run.json", "--latest"}, "either --latest or a run path"},
			{[]string{"--latest", "--reports", dir}, "no finished runs in"},
			{[]string{"--latest", "--reports", filepath.Join(dir, "missing")}, "no finished runs in"},
		} {
			cmd := New(func() (Deps, error) { t.Fatal("loaded configuration"); return Deps{}, nil })
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(append([]string{name}, tc.args...))
			wantRefused(t, cmd.Execute(), tc.want)
		}
	}
}

func TestCommandsRefuseFoldersWithoutMatchingRun(t *testing.T) {
	dir := t.TempDir()
	putRun(t, dir, "one/one.json")
	putRun(t, dir, "two/two.json")
	bad := filepath.Join(dir, "bad")
	if err := os.MkdirAll(filepath.Join(bad, "bad.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{dir: "folder with no run", bad: "not a regular file"} {
		for _, name := range []string{"view", "audit", "ask", "export", "reshape", "serve"} {
			cmd := New(func() (Deps, error) { t.Fatal("loaded configuration"); return Deps{}, nil })
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs([]string{name, folder})
			err := cmd.Execute()
			wantRefused(t, err, want)
			if name == "serve" {
				wantRefused(t, err, "--reports DIR")
			}
		}
	}
}
