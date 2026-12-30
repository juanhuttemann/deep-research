package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/update"
)

// runUpdateWith executes `update args...` on a binary stamped version, with
// selfUpdate replaced by fake. It never loads config.
func runUpdateWith(t *testing.T, version string, fake func(context.Context, string, bool, func(update.Step)) (update.Result, error), args ...string) (string, error) {
	t.Helper()
	stubManager(t, update.Manager{})
	return runManagedUpdate(t, version, fake, args...)
}

// stubManager answers which package manager installed this drsh.
func stubManager(t *testing.T, m update.Manager) {
	t.Helper()
	orig := managedBy
	managedBy = func() update.Manager { return m }
	t.Cleanup(func() { managedBy = orig })
}

// runManagedUpdate is runUpdateWith under the manager stubManager named.
func runManagedUpdate(t *testing.T, version string, fake func(context.Context, string, bool, func(update.Step)) (update.Result, error), args ...string) (string, error) {
	t.Helper()
	orig := selfUpdate
	selfUpdate = fake
	t.Cleanup(func() { selfUpdate = orig })
	cmd := New(func() (Deps, error) {
		t.Error("update loaded the config")
		return Deps{}, nil
	})
	cmd.Version = version
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(append([]string{"update"}, args...))
	err := cmd.Execute()
	return buf.String(), err
}

func TestUpdateRefusesASourceBuild(t *testing.T) {
	for _, v := range []string{"dev", "v0.5.0-3-gc8b3b08-dirty"} {
		_, err := runUpdateWith(t, v, func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
			t.Errorf("%s: a source build reached the network", v)
			return update.Result{}, nil
		})
		if err == nil || !strings.Contains(err.Error(), "source build") {
			t.Errorf("%s: got %v, want a source-build refusal", v, err)
		}
	}
}

func TestUpdateCheckReportsLatestOnSourceBuild(t *testing.T) {
	for _, v := range []string{"dev", "v0.50.0-3-gc8b3b08-dirty"} {
		t.Run(v, func(t *testing.T) {
			var gotVersion string
			var gotCheck bool
			out, err := runUpdateWith(t, v, func(_ context.Context, version string, check bool, _ func(update.Step)) (update.Result, error) {
				gotVersion, gotCheck = version, check
				return update.Result{Current: version, Latest: "v0.6.0", State: update.SourceBuild}, nil
			}, "--check")
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", v, err)
			}
			if gotVersion != v || !gotCheck {
				t.Errorf("selfUpdate(%q, %v), want (%q, true)", gotVersion, gotCheck, v)
			}
			want := "latest release: v0.6.0 (current: " + v + ", source build; rebuild from source or reinstall a release to update)\n"
			if out != want {
				t.Errorf("output = %q, want %q", out, want)
			}
		})
	}
}

func TestUpdatePassesCheckAndVersionThrough(t *testing.T) {
	var gotVersion string
	var gotCheck bool
	out, err := runUpdateWith(t, "0.5.0", func(_ context.Context, v string, check bool, _ func(update.Step)) (update.Result, error) {
		gotVersion, gotCheck = v, check
		return update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable}, nil
	}, "--check")
	if err != nil {
		t.Fatal(err)
	}
	if gotVersion != "0.5.0" || !gotCheck {
		t.Errorf("selfUpdate(%q, %v), want (0.5.0, true)", gotVersion, gotCheck)
	}
	if !strings.Contains(out, "update available: v0.6.0") {
		t.Errorf("output %q does not name the new release", out)
	}
}

func TestUpdateReportsEachOutcome(t *testing.T) {
	for _, tc := range []struct {
		result update.Result
		want   string
	}{
		{update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable, Updated: true}, "updated v0.5.0 -> v0.6.0"},
		{update.Result{Current: "v0.6.0", Latest: "v0.6.0", State: update.UpToDate}, "up to date (v0.6.0)"},
		{update.Result{Current: "v0.7.0", Latest: "v0.6.0", State: update.NewerInstalled}, "newer than the latest release v0.6.0"},
		{update.Result{Current: "dev", Latest: "v0.6.0", State: update.SourceBuild}, "latest release: v0.6.0 (current: dev, source build; rebuild from source or reinstall a release to update)"},
		{update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable, Updated: true,
			LeftoverBackup: `C:\bin\drsh.exe.old-1`}, `left at C:\bin\drsh.exe.old-1`},
		{update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable, Updated: true,
			Notes: "## [0.6.0]\n\n- the new thing"}, "What's new:\n\n  v0.6.0\n    the new thing"},
		{update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable,
			Notes: "## [0.6.0]\n\n- the new thing"}, "What's new:\n\n  v0.6.0\n    the new thing"},
	} {
		out, err := runUpdateWith(t, "0.5.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
			return tc.result, nil
		})
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("got %q, %v; want it to say %q", out, err, tc.want)
		}
	}
}

// update's verifyVersion accepts a downloaded binary only if the last word of
// its --version output is the release tag; a changed version template would
// make every update fail verification.
func TestVersionOutputEndsWithTheVersion(t *testing.T) {
	cmd := New(func() (Deps, error) { return Deps{}, nil })
	cmd.Version = "0.6.0"
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--version"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if fields := strings.Fields(buf.String()); len(fields) == 0 || fields[len(fields)-1] != "0.6.0" {
		t.Errorf("--version printed %q; its last word must be the version", buf.String())
	}
}

func TestUpdateWarnsWhenTheSwapWasNotSynced(t *testing.T) {
	out, err := runUpdateWith(t, "0.5.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
		return update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable,
			Updated: true, Warning: "directory could not be synced"}, nil
	})
	if err != nil || !strings.Contains(out, "updated v0.5.0 -> v0.6.0") || !strings.Contains(out, "warning: directory could not be synced") {
		t.Errorf("got %q, %v; want the update and the warning", out, err)
	}
}

// The notes are a glance: one line per bullet in the section's word, and a
// link to the whole changelog instead of the rest of it. Rendered as
// Markdown, three releases printed about ninety lines and pushed the answer
// off the screen.
func TestUpdatePrintsShortNotesAndTheChangelogLink(t *testing.T) {
	notes := "## [0.6.0] - 2026-10-21\n\n### Fixed\n\n- a `long` bullet\n  wrapped over two lines\n  - a nested detail\n"
	out, err := runUpdateWith(t, "0.5.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
		return update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable, Updated: true, Notes: notes}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"updated v0.5.0 -> v0.6.0\n",
		"  v0.6.0  2026-10-21\n    fixed  a long bullet wrapped over two lines\n",
		"full changelog: " + update.ChangelogURL("v0.6.0"),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q does not say %q", out, want)
		}
	}
	if strings.Contains(out, "nested detail") || strings.Contains(out, "\x1b[") {
		t.Errorf("output %q holds a nested bullet or a colour escape on a non-terminal", out)
	}
}

// update had no --no-color of its own, and the root's is not persistent:
// `drsh update --no-color` failed as an unknown flag.
func TestUpdateAcceptsNoColor(t *testing.T) {
	out, err := runUpdateWith(t, "0.6.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
		return update.Result{Current: "v0.6.0", Latest: "v0.6.0", State: update.UpToDate}, nil
	}, "--no-color")
	if err != nil || out != "up to date (v0.6.0)\n" {
		t.Errorf("got %q, %v; want the plain status line", out, err)
	}
}

// update would overwrite a file Homebrew, dpkg, rpm or pacman keeps a record
// of. It refuses before any request, and names the command that works.
func TestUpdateLeavesAPackagedBinaryToItsManager(t *testing.T) {
	stubManager(t, update.Manager{Name: "Homebrew", Upgrade: "brew upgrade drsh"})
	_, err := runManagedUpdate(t, "0.5.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
		t.Error("a packaged binary reached the updater")
		return update.Result{}, nil
	})
	want := "update: Homebrew installed this drsh, so nothing was changed; upgrade it with: brew upgrade drsh"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestUpdateCheckNamesTheManagersCommand(t *testing.T) {
	stubManager(t, update.Manager{Name: "Homebrew", Upgrade: "brew upgrade drsh"})
	out, err := runManagedUpdate(t, "0.5.0", func(context.Context, string, bool, func(update.Step)) (update.Result, error) {
		return update.Result{Current: "v0.5.0", Latest: "v0.6.0", State: update.UpgradeAvailable}, nil
	}, "--check")
	want := "update available: v0.6.0 (current: v0.5.0); run `brew upgrade drsh` to install it\n"
	if err != nil || out != want {
		t.Errorf("got %q, %v; want %q", out, err, want)
	}
}
