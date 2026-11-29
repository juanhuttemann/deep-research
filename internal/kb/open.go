package kb

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

// maxArtifact caps a sidecar's size. A run's .json is at most about 2 MB
// (ui.Meta's Pages comment); anything near this is not one, and reading it
// whole would hold it all in memory.
const maxArtifact = 16 << 20

var (
	errWrongType = errors.New("not a regular file")
	errTooLarge  = errors.New("larger than 16 MiB")
)

// reserved are .json files the skill and the Pi extension write beside a
// run: never a run, so never reported as one that failed.
var reserved = map[string]bool{"plan.json": true, "questions.json": true, "options.json": true}

// skipDir reports a child directory the knowledge base never enters: a replay's
// runs (they reproduce another run), a report's edit history, and hidden
// ones.
func skipDir(name string) bool {
	return name == "replay" || strings.HasSuffix(name, ".edits") || strings.HasPrefix(name, ".")
}

// runFile reports a file name a finished run's .json can have. A checkpoint
// (.partial.json) and a trace hold no report; a write in progress is a .tmp.
func runFile(name string) bool {
	return strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".") && !reserved[name] &&
		!strings.HasSuffix(name, ".partial.json") && !strings.HasSuffix(name, ".trace.json")
}

// validPath reports whether rel names a file the knowledge base lists: a run file
// in the root or in one of its children, written with forward slashes.
func validPath(rel string) bool {
	if strings.ContainsAny(rel, "\\\x00") {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	switch len(parts) {
	case 1:
		return runFile(parts[0])
	case 2:
		return !skipDir(parts[0]) && runFile(parts[1])
	}
	return false
}

// openDir opens the child directory name of root. os.Root refuses a symlink
// out of the root but follows one inside it, so the entry is checked with
// Lstat first, and the directory opened must be the one checked: a symlink
// swapped in between is refused, not followed.
func openDir(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errWrongType
	}
	sub, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	st, err := sub.Stat(".")
	if err != nil || !os.SameFile(info, st) {
		_ = sub.Close()
		return nil, cmpErr(err, errWrongType)
	}
	return sub, nil
}

// readEntry reads the regular file name of root, under the same check as
// openDir. The open is non-blocking where the platform has it (openFlags),
// so a FIFO swapped in after the check cannot hang the scan.
func readEntry(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errWrongType
	}
	f, err := root.OpenFile(name, openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return nil, cmpErr(err, errWrongType)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxArtifact+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArtifact {
		return nil, errTooLarge
	}
	return data, nil
}

// readPath reads rel, a validPath, from root.
func readPath(root *os.Root, rel string) ([]byte, error) {
	dir, file, nested := strings.Cut(rel, "/")
	if !nested {
		return readEntry(root, rel)
	}
	sub, err := openDir(root, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Close() }()
	return readEntry(sub, file)
}

// listRuns is the run files under root, the root's own first and then each
// child's, in name order, and the child directories that could not be read.
func listRuns(root *os.Root) ([]string, []Skip, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	var files, dirs []string
	for _, e := range entries {
		switch name := e.Name(); {
		case e.Type().IsRegular() && validPath(name):
			files = append(files, name)
		case e.IsDir() && !skipDir(name) && !strings.ContainsAny(name, "\\\x00"):
			dirs = append(dirs, name)
		}
	}
	var skips []Skip
	for _, d := range dirs {
		names, err := childRuns(root, d)
		if err != nil {
			skips = append(skips, Skip{Path: d, Reason: SkipUnreadable})
			continue
		}
		for _, n := range names {
			files = append(files, d+"/"+n)
		}
	}
	return files, skips, nil
}

func childRuns(root *os.Root, dir string) ([]string, error) {
	sub, err := openDir(root, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Close() }()
	entries, err := fs.ReadDir(sub.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		// validPath, as show checks an ID's path: a name search lists must
		// be one its ID resolves.
		if e.Type().IsRegular() && validPath(dir+"/"+e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// skipReason is the Skip reason for a read that failed with err.
func skipReason(err error) string {
	if errors.Is(err, errTooLarge) {
		return SkipTooLarge
	}
	return SkipUnreadable
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}
