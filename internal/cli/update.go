package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/update"
)

// selfUpdate is swapped out by tests, which must not replace the test binary.
var selfUpdate = update.Run

// managedBy is swapped out by tests, whose answer must not depend on how the
// machine they run on installs its programs.
var managedBy = update.ManagedBy

// upgradeCommand is what installs a newer drsh over this one: a package
// manager's file is the manager's to replace.
func upgradeCommand() string {
	if m := managedBy(); m.Upgrade != "" {
		return m.Upgrade
	}
	return "drsh update"
}

func updateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update",
		Short: "install the latest release over this binary",
		// "drsh update <version>" must be refused, not install the latest.
		Args: cobra.NoArgs,
		// No config load: a broken config or a missing key is no reason to
		// refuse the release that may fix it.
		RunE: runUpdate,
	}
	cmd.Flags().Bool("check", false, "only report whether a newer release exists; change nothing")
	// The root's --no-color is not persistent, so update needs its own.
	cmd.Flags().Bool("no-color", false, "disable ANSI colour")
	return cmd
}

func runUpdate(cmd *cobra.Command, _ []string) error {
	version := cmd.Root().Version
	check, _ := cmd.Flags().GetBool("check")
	if !check {
		if m := managedBy(); m.Name != "" {
			return fmt.Errorf("update: %s installed this drsh, so nothing was changed; upgrade it with: %s", m.Name, m.Upgrade)
		}
	}
	if !check && !update.Released(version) {
		return fmt.Errorf("update: %q is a source build, not a release; rebuild from source or reinstall with the install script", version)
	}
	noColor, _ := cmd.Flags().GetBool("no-color")
	progress, stop := updateSpinner(cmd.ErrOrStderr(), noColor)
	result, err := selfUpdate(cmd.Context(), version, check, progress)
	// Stopped before anything is printed, so no frame is left on a line
	// the result shares.
	stop()
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	out := cmd.OutOrStdout()
	color := wantsColor(out, noColor)
	outcome, command := updateOutcome(result), ""
	if outcome == ui.UpdateAvailable {
		command = upgradeCommand()
	}
	fmt.Fprintln(out, ui.UpdateStatus(outcome, result.Current, result.Latest, command, color))
	if result.Updated && result.LeftoverBackup != "" {
		// Windows locks the running executable, so the update cannot
		// delete its own backup. Saying so beats failing an update that
		// worked; the next update removes the file.
		fmt.Fprintf(out, "the previous version is still running and was left at %s; the next update removes it\n", result.LeftoverBackup)
	}
	if result.Updated && result.Warning != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", result.Warning)
	}
	if notes := ui.ReleaseNotes(result.Notes, update.ChangelogURL(result.Latest), termWidth(out), color); notes != "" {
		fmt.Fprintf(out, "\nWhat's new:\n\n%s\n", notes)
	}
	return nil
}

func updateOutcome(r update.Result) ui.UpdateOutcome {
	switch {
	case r.Updated:
		return ui.UpdateInstalled
	case r.State == update.UpgradeAvailable:
		return ui.UpdateAvailable
	case r.State == update.NewerInstalled:
		return ui.UpdateNewerInstalled
	case r.State == update.SourceBuild:
		return ui.UpdateSourceBuild
	default:
		return ui.UpdateUpToDate
	}
}

// updateSpinner names each step of the update on a terminal's stderr, so a
// slow network reads as a step taking long rather than a hang. Anywhere else
// it prints nothing: StatusSpinner's line-per-status mode would put new lines
// on the stderr of every script that runs an update. Nor does it where escape
// codes are off, since each frame starts with an erase-line escape.
func updateSpinner(w io.Writer, noColor bool) (progress func(update.Step), stop func()) {
	if !ui.CanAnimate(w, noColor) {
		return nil, func() {}
	}
	set, stop := ui.StatusSpinner(w, "drsh update", noColor)
	return func(s update.Step) { set(stepText(s)) }, stop
}

func stepText(s update.Step) string {
	switch s {
	case update.StepLatest:
		return "checking the latest release"
	case update.StepNotes:
		return "reading the changelog"
	case update.StepDownload:
		return "downloading"
	case update.StepInstall:
		return "installing"
	default:
		return ""
	}
}

// termWidth is w's terminal width, or 0 when w is no terminal.
func termWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok || !isTerminal(f) {
		return 0
	}
	width, _, err := term.GetSize(f.Fd())
	if err != nil {
		return 0
	}
	return width
}
