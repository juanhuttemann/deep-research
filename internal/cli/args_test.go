package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/update"
)

// These commands once dropped an argument without a word: "serve old-runs"
// served the default folder, and "update 0.5.0" installed the latest release.
// Each must refuse it before it loads the config, listens, fetches or writes.
func TestCommandsWithoutArgumentsRefuseOne(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"serve", "old-runs", "--no-open", "--addr", "127.0.0.1:0"}, "--reports"},
		{[]string{"doctor", "x"}, `unknown command "x" for "drsh doctor"`},
		{[]string{"config", "x"}, `unknown command "x" for "drsh config"`},
		{[]string{"init", "x"}, `unknown command "x" for "drsh init"`},
		{[]string{"update", "x"}, `unknown command "x" for "drsh update"`},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			work, cfg := t.TempDir(), filepath.Join(t.TempDir(), "config")
			t.Chdir(work)
			t.Setenv("DEEP_RESEARCH_CONFIG_DIR", cfg)
			orig := selfUpdate
			selfUpdate = func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
				t.Error("the updater ran")
				return update.Result{}, nil
			}
			t.Cleanup(func() { selfUpdate = orig })
			// An error, so that a serve that got past its arguments ends here
			// instead of listening until the test times out.
			cmd := New(func() (Deps, error) {
				t.Error("the config was loaded")
				return Deps{}, errors.New("loaded")
			})
			cmd.Version = "0.5.0"
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want one naming %q", err, tc.want)
			}
			if _, err := os.Stat(cfg); !os.IsNotExist(err) {
				t.Errorf("the config folder was written (stat: %v)", err)
			}
			if entries, err := os.ReadDir(work); err != nil || len(entries) > 0 {
				t.Errorf("files written to the working folder: %v (%v)", entries, err)
			}
		})
	}
}
