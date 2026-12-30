package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

// deleteTakes ends the errors of a file that is neither.
const deleteTakes = "drsh delete takes a finished run's .json or a stopped run's .partial.json"

// deleteCmd is drsh delete: what the serve page's delete and Discard do, for
// one file named. Like view it loads no configuration.
func deleteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <run.json | checkpoint.partial.json>",
		Short: "delete a finished run with its files, or a stopped run's checkpoint",
		Long: "Deletes a finished run: its .json, report, PDF, trace, questions, edits, charts and images, and\n" +
			"its folder unless you put files of your own there. Given a .partial.json, deletes that checkpoint,\n" +
			"and the stopped run can no longer be resumed. It asks first; --yes does not, and is needed where\n" +
			"there is no terminal to ask on. A run or checkpoint in use is refused. The history keeps the run,\n" +
			"which drsh list --all shows as [deleted].",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			yes, _ := cmd.Flags().GetBool("yes")
			if !yes && !isTerminal(cmd.InOrStdin()) {
				return errors.New("there is no terminal to ask on; pass --yes to delete without being asked")
			}
			return deleteSaved(cmd, args[0], yes)
		},
	}
	cmd.Flags().BoolP("yes", "y", false, "delete without asking")
	return cmd
}

// deleteSaved deletes the run or the checkpoint at path.
func deleteSaved(cmd *cobra.Command, path string, yes bool) error {
	real, err := deletePath(path)
	if err != nil {
		return err
	}
	remove := deleteFinished
	if strings.HasSuffix(real, ".partial.json") {
		remove = deleteCheckpoint
	}
	deleted, err := remove(real, func(what, question string) bool {
		return yes || confirmDelete(cmd, what, question, path)
	})
	switch {
	case err != nil:
		return err
	case !deleted:
		fmt.Fprintln(cmd.ErrOrStderr(), "not deleted")
		return nil
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "deleted "+path)
	return err
}

// deletePath is path as it is on disk, which says whether a run is in a
// folder of its own: typed from inside that folder, or through a link to it,
// it does not.
func deletePath(path string) (string, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("there is no file at %q", path)
	case err != nil:
		return "", err
	case fi.Mode()&fs.ModeSymlink != 0:
		// Its run's other files are beside the file it names, not here.
		return "", fmt.Errorf("%q is a link; name the file it points to", path)
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("%q is not a file; %s", path, deleteTakes)
	}
	real, err := realAbs(path)
	if err != nil {
		return "", err
	}
	real = savedPath(real)
	if !strings.HasSuffix(real, ".json") || strings.HasSuffix(real, ".trace.json") || strings.HasSuffix(real, ui.ReceiptSuffix) {
		return "", fmt.Errorf("%q is not a run; %s", path, deleteTakes)
	}
	return real, nil
}

// deleteFinished deletes the finished run whose .json is at path, if confirm
// says so.
func deleteFinished(path string, confirm func(what, question string) bool) (bool, error) {
	root, err := os.OpenRoot(ui.ReportsDir(path))
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	name := filepath.FromSlash(ui.RunName(path))
	fi, err := root.Lstat(name)
	if err != nil {
		return false, err
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return false, err
	}
	m, err := ui.DecodeMeta(data, name)
	if err != nil {
		return false, fmt.Errorf("%w; %s", err, deleteTakes)
	}
	if !confirm("run", m.Question) {
		return false, nil
	}
	// The run asked about: another can be saved there before the answer.
	err = ui.DeleteRun(root, name, ui.Expected{ID: ui.RunID(m), Written: fi.ModTime()})
	switch {
	case errors.Is(err, ui.ErrReplaced):
		return false, errors.New("the run changed while it was being deleted, so it was kept; try again")
	case errors.Is(err, ui.ErrEditsBusy):
		return false, errors.New("another session is saving an edit of this report, or a run; try again")
	}
	return err == nil, err
}

// deleteCheckpoint deletes the checkpoint at path, if confirm says so. It is
// locked before the question, so that no run resumes it, and saves more work
// to it, while the answer is awaited.
func deleteCheckpoint(path string, confirm func(what, question string) bool) (bool, error) {
	lk, err := replay.LockExistingCheckpoint(path)
	if err != nil {
		return false, err
	}
	question, err := checkpointQuestion(path)
	if err != nil {
		lk.ReleaseAndRemoveLock()
		return false, err
	}
	if !confirm("checkpoint", question) {
		lk.ReleaseAndRemoveLock()
		return false, nil
	}
	err = lk.Discard()
	return err == nil, err
}

// checkpointQuestion reads no more than the lists of stopped runs do: one too
// damaged to resume is listed there, and can still be deleted.
func checkpointQuestion(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	question, ok := ui.CheckpointQuestion(f)
	if !ok {
		return "", fmt.Errorf("%s is not a run's checkpoint; %s", filepath.Base(path), deleteTakes)
	}
	return question, nil
}

// confirmDelete asks on the terminal. The question is quoted, as one from a
// run copied from elsewhere may hold escape codes.
func confirmDelete(cmd *cobra.Command, what, question, path string) bool {
	fmt.Fprintf(cmd.ErrOrStderr(), "%q\nDelete this %s, %s? [y/N] ", ui.OneLine(question), what, path)
	answer, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil {
		// Ctrl-D leaves the cursor after the question.
		fmt.Fprintln(cmd.ErrOrStderr())
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}
