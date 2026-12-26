package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandsTakeRunFolder(t *testing.T) {
	exportEnv(t)
	for _, suffix := range []string{"", "/"} {
		flat, _, deps := checkedRun(t, nil)
		dir := strings.TrimSuffix(flat, ".json")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, filepath.Base(flat))
		if err := os.Rename(flat, file); err != nil {
			t.Fatal(err)
		}
		arg := dir + suffix
		url, _ := fakeProvider(t, func(int) string { return "A saved answer." })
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
			{"reshape", []string{"--silent"}, "The rewritten report."},
		} {
			cmd := New(func() (Deps, error) { return deps, nil })
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append([]string{tc.name, arg}, tc.flags...))
			if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), tc.want) {
				t.Errorf("%s %q: %v, stdout %q, stderr %q", tc.name, arg, err, out.String(), stderr.String())
			}
		}
		reports, page, err := targetOf(t, arg)
		if err != nil || !isSame(reports, filepath.Dir(dir)) || !strings.Contains(page, "%2F"+filepath.Base(file)) {
			t.Errorf("serve %q: reports %q, page %q, error %v", arg, reports, page, err)
		}
		_, err = deleteRunCmd(t, arg, "--yes")
		wantRefused(t, err, deleteTakes)
		wantKept(t, file)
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
