package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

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
