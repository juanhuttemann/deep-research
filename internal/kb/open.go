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

// skipDir reports a child directory the knowledge base never enters: a replay's
// runs (they reproduce another run), a report's edit history, and hidden
// ones.
func skipDir(name string) bool {
	return name == "replay" || strings.HasSuffix(name, ".edits") || strings.HasPrefix(name, ".")
}

// runFile reports a file name a finished run's .json can have. A checkpoint
// (.partial.json), a trace and a drsh verify receipt hold no report; a write in progress is a .tmp.
// Known drsh helper JSON files (plans, clarifications, settings) are
// classified by content in the decoder rather than by filename.
func runFile(name string) bool {
	return strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".") &&
		!strings.HasSuffix(name, ".partial.json") && !strings.HasSuffix(name, ".trace.json") &&
		!strings.HasSuffix(name, ".verify.json")
}

// validPath reports whether rel names a file the knowledge base lists: a run file
// in the root or in one of its children, or in a run's own folder in one of
// them ("<child>/<stem>/<stem>.json"), written with forward slashes. A
// folder per run is how drsh saves a run, and a harness that gives each of
// its runs a reports directory of its own (the Pi extension) puts that
// folder one level further down.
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
	case 3:
		return !skipDir(parts[0]) && runFolderFile(parts[1], parts[2])
	}
	return false
}

// runFolderFile reports whether file in the child directory dir is the
// .json of a run saved in a folder of its own: the folder is named after it.
func runFolderFile(dir, file string) bool {
	return !skipDir(dir) && file == dir+".json" && runFile(file)
}

// plainName reports whether name is one path element validPath accepts.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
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

// openEntry opens the regular file name of root, under the same check as
// openDir. The open is non-blocking where the platform has it (openFlags),
// so a FIFO swapped in after the check cannot hang the scan.
func openEntry(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errWrongType
	}
	f, err := root.OpenFile(name, openFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
		_ = f.Close()
		return nil, nil, cmpErr(err, errWrongType)
	}
	return f, st, nil
}

// readEntry reads the regular file name of root (see openEntry), whole.
func readEntry(root *os.Root, name string) ([]byte, error) {
	f, _, err := openEntry(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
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
	dir, name, done, err := openParent(root, rel)
	if err != nil {
		return nil, err
	}
	defer done()
	return readEntry(dir, name)
}

// openParent opens the directory rel is in under root, each level checked as
// openDir checks one, and returns it with rel's last element and the func
// that closes what was opened.
func openParent(root *os.Root, rel string) (*os.Root, string, func(), error) {
	dir, rest, nested := strings.Cut(rel, "/")
	if !nested {
		return root, rel, func() {}, nil
	}
	sub, err := openDir(root, dir)
	if err != nil {
		return nil, "", nil, err
	}
	in, name, done, err := openParent(sub, rest)
	if err != nil {
		_ = sub.Close()
		return nil, "", nil, err
	}
	return in, name, func() { done(); _ = sub.Close() }, nil
}

// listRuns is the run files under root, the root's own first and then each
// child's, in name order, and the child directories that could not be read.
func listRuns(root *os.Root) ([]string, []Skip, error) { return listFiles(root, runFile) }

// listFiles is listRuns for the file names keep accepts.
func listFiles(root *os.Root, keep func(string) bool) ([]string, []Skip, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	var files, dirs []string
	for _, e := range entries {
		switch name := e.Name(); {
		case e.Type().IsRegular() && plainName(name) && keep(name):
			files = append(files, name)
		case e.IsDir() && !skipDir(name) && !strings.ContainsAny(name, "\\\x00"):
			dirs = append(dirs, name)
		}
	}
	var skips []Skip
	for _, d := range dirs {
		names, err := childFiles(root, d, keep)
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

func childFiles(root *os.Root, dir string, keep func(string) bool) ([]string, error) {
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
		// The checks validPath makes of an ID's path, so a name search
		// lists is one its ID resolves.
		switch name := e.Name(); {
		case e.Type().IsRegular() && plainName(name) && keep(name):
			out = append(out, name)
		case e.IsDir() && plainName(name) && runFolderFile(name, name+".json") && keep(name+".json"):
			if fi, err := sub.Lstat(name + "/" + name + ".json"); err == nil && fi.Mode().IsRegular() {
				out = append(out, name+"/"+name+".json")
			}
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
