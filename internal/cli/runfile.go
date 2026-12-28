package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/replay"
	"github.com/juanhuttemann/deep-research/internal/ui"
)

func addLatestFlag(cmd *cobra.Command) {
	cmd.Flags().Bool("latest", false, "use the finished run most recently saved or asked about in --reports")
}

func checkLatestArgs(cmd *cobra.Command, args []string) error {
	latest, _ := cmd.Flags().GetBool("latest")
	if latest && len(args) > 0 {
		return errors.New("use either --latest or a run path, not both")
	}
	return nil
}

func addRunFlags(cmd *cobra.Command) {
	addLatestFlag(cmd)
	cmd.Flags().String("reports", "reports", "directory to search with --latest")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		latest, _ := cmd.Flags().GetBool("latest")
		if !latest && len(args) != 1 {
			return errors.New("give one run.json or run folder, or use --latest")
		}
		return checkLatestArgs(cmd, args)
	}
}

// runArgument resolves a run path or --latest before any command
// loads settings or connects to a model.
func runArgument(cmd *cobra.Command, args []string) (string, error) {
	if len(args) == 1 {
		return runFile(args[0])
	}
	dir, _ := cmd.Flags().GetString("reports")
	path, err := latestRun(dir, func(path string) error {
		_, err := ui.LoadMeta(path)
		return err
	})
	if err == nil && path == "" {
		return "", fmt.Errorf("no finished runs in %q", dir)
	}
	return path, err
}

// latestRun is the finished run in dir most recently saved or asked about
// that check accepts, "" when there is none.
func latestRun(dir string, check func(path string) error) (string, error) {
	runs, err := ui.Sessions(dir, nil)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("looking for the latest run: %w", err)
	}
	for _, run := range runs {
		if run.Interrupted {
			continue
		}
		// Sessions reads only the head. A truncated run can still look
		// finished there, so check the whole file before selecting it.
		if check(run.Path) == nil {
			return run.Path, nil
		}
	}
	return "", nil
}

func latestCheckpoint(dir string) (string, error) {
	runs, err := ui.Sessions(dir, replay.CheckpointLocked)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("looking for stopped runs in %q: %w", dir, err)
	}
	for _, run := range runs {
		if !run.Interrupted {
			continue
		}
		// A checkpoint can have a readable head and a truncated body.
		// runStart reads it again under lock before using it.
		if _, err := replay.Load(run.Path); err == nil {
			return run.Path, nil
		}
	}
	return "", fmt.Errorf("no stopped runs to resume in %q", dir)
}

// runFile leaves file arguments to the command's own reader. For a folder,
// only the regular file named after it can be the run, as in web.runInFolder.
func runFile(path string) (string, error) {
	return fileInRun(path, ".json", "run")
}

func fileInRun(path, suffix, kind string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return path, nil
	}
	dir := path
	// Cleaning a path can drop a ".." after a link and select another run.
	if !isSame(filepath.Clean(dir), dir) || filepath.Base(dir) == "." || filepath.Base(dir) == ".." {
		dir, err = realAbs(dir)
		if err != nil {
			return "", err
		}
	}
	file := filepath.Join(dir, filepath.Base(dir)+suffix)
	info, err = os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%q is a folder with no %s at %q", path, kind, file)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", file)
	}
	return file, nil
}
