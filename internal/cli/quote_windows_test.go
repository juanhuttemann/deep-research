package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// argsFile names where a copy of the test binary, run in drsh's place by
// TestThePrintedCommandArrivesUnchanged, writes the arguments it was given.
const argsFile = "DRSH_TEST_ARGS_FILE"

func init() {
	if path := os.Getenv(argsFile); path != "" {
		data, _ := json.Marshal(os.Args[1:])
		if err := os.WriteFile(path, data, 0o600); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// The command printed for the reader is run in each shell it is said to be
// for: the question and the answers path have to arrive as they were.
func TestThePrintedCommandArrivesUnchanged(t *testing.T) {
	t.Setenv("DRSH_TEST_SECRET", "expanded")
	for _, args := range [][2]string{
		{"How do tides work?", `C:\runs\a.json`},
		{"Is it 50% & (more) | less ^ than Euler's?", `C:\my runs\a.json`},
		{"Is it (more) | less ^ & than Euler's <2!>", `C:\my runs\a.json`},
		{"What is in %DRSH_TEST_SECRET%?", `C:\runs\a.json`},
		{"How do tides work?", `C:\%DRSH_TEST_SECRET%\a.json`},
		{"Is $env:DRSH_TEST_SECRET the reader's `n?", `C:\my runs\a.json`},
		{"Why “tide’s”?", `C:\runs\a.json`},
		{"What is a \"neap\" tide?", `C:\runs\a.json`},
		{`What is in C:\my dir\`, `C:\runs\a.json`},
	} {
		line := planAgain("windows", args[0], args[1])
		label, command, ok := strings.Cut(line, "with: drsh ")
		if !ok {
			t.Fatalf("no command in %q", line)
		}
		shells := []string{"powershell"}
		switch strings.TrimSpace(strings.TrimPrefix(label, "plan from them")) {
		case "":
			shells = []string{"cmd", "powershell"}
		case "in PowerShell 7.3 or later":
			shells = []string{"pwsh"}
		}
		for _, shell := range shells {
			t.Run(shell+" "+args[0], func(t *testing.T) {
				want := []string{"-p", args[0], "--answers", args[1]}
				if got := argsThrough(t, shell, command); !slices.Equal(got, want) {
					t.Errorf("%s got %q from %s, want %q", shell, got, command, want)
				}
			})
		}
	}
}

// argsThrough is what a program is given when shell runs it with the
// arguments in command.
func argsThrough(t *testing.T, shell, command string) (args []string) {
	t.Helper()
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skipf("no %s here", shell)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "args.json")
	run := exec.Command(path, "-NoProfile", "-Command", "& '"+self+"' "+command)
	if shell == "cmd" {
		run = exec.Command(path)
		run.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /d /s /c ""` + self + `" ` + command + `"`}
	}
	run.Env = append(os.Environ(), argsFile+"="+out)
	if msg, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", shell, err, msg)
	}
	data, err := os.ReadFile(out)
	if err == nil {
		err = json.Unmarshal(data, &args)
	}
	if err != nil {
		t.Fatal(err)
	}
	return args
}
