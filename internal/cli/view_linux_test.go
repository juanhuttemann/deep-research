package cli

import (
	"strings"
	"testing"
)

// drsh view formats the report on a terminal that takes escape codes and
// prints the Markdown itself everywhere else.
func TestViewFormatsOnlyOnATerminalThatTakesIt(t *testing.T) {
	for _, tc := range escapeCases() {
		if tc.widthless {
			continue // Laid out to a width: the ask tests cover having none.
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TERM", tc.term)
			t.Setenv("GLAMOUR_STYLE", "")
			path, _ := writeAuditRun(t)
			out, text := stream(t, tc.outTTY)
			cmd := New(func() (Deps, error) { return Deps{}, nil })
			cmd.SetOut(out)
			args := []string{"view", path}
			if tc.flag {
				args = append(args, "--no-color")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			got := text()
			if strings.Contains(got, "\x1b[") != tc.colours || strings.Contains(got, "**Confidence:**") == tc.colours {
				t.Errorf("formatted = %v, want %v: %q", !tc.colours, tc.colours, got)
			}
		})
	}
}
