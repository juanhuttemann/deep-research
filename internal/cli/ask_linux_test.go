//go:build linux

package cli

import (
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// Someone typing questions is told the model has earlier ones they cannot
// see here; a redirected stderr, --fresh and a run never asked about are
// told nothing.
func TestAskSaysItContinuesAConversation(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, tc := range []struct {
		name   string
		turns  int
		errTTY bool
		fresh  bool
		want   string
	}{
		{"terminal", 2, true, false, "continuing after 2 earlier questions; /history shows them, --fresh starts without them"},
		{"one", 1, true, false, "continuing after 1 earlier question; /history shows them, --fresh"},
		{"none", 0, true, false, ""},
		{"fresh", 2, true, true, ""},
		{"redirected", 2, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, _ := editCmdRun(t)
			for range tc.turns {
				if err := appendTurn(path, agent.Turn{Question: "q", Answer: "a"}, ""); err != nil {
					t.Fatal(err)
				}
			}
			cmd := New(func() (Deps, error) { return editCmdDeps("http://127.0.0.1:0"), nil })
			keys, in := openDoctorPTY(t)
			if _, err := keys.WriteString("\n"); err != nil {
				t.Fatal(err)
			}
			out, _ := stream(t, true)
			errOut, errText := stream(t, tc.errTTY)
			cmd.SetIn(in)
			cmd.SetOut(out)
			cmd.SetErr(errOut)
			args := []string{"ask", path}
			if tc.fresh {
				args = append(args, "--fresh")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			got := errText()
			if tc.want == "" && strings.Contains(got, "continuing") || !strings.Contains(got, tc.want) {
				t.Errorf("stderr = %q, want %q", got, tc.want)
			}
		})
	}
}
