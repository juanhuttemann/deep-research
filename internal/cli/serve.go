package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// serveFolderHint ends the errors of an argument that is no run. The likely
// one is a folder of runs, which was once dropped without a word and the
// default folder served instead.
const serveFolderHint = "to serve a folder of runs, use --reports DIR"

// serveArgs takes at most one run.
func serveArgs(cmd *cobra.Command, args []string) error {
	if err := checkLatestArgs(cmd, args); err != nil {
		return err
	}
	if len(args) > 1 {
		return fmt.Errorf("drsh serve takes at most one run's .json, got %d arguments; %s", len(args), serveFolderHint)
	}
	return nil
}

// serveTarget is the reports directory drsh serve serves and the path of the
// page it opens. With neither a path nor --latest it opens the start screen.
func serveTarget(cmd *cobra.Command, args []string) (reports, page string, err error) {
	reports, _ = cmd.Flags().GetString("reports")
	latest, _ := cmd.Flags().GetBool("latest")
	if len(args) == 0 && !latest {
		return reports, "", nil
	}
	path, err := runArgument(cmd, args)
	if err != nil {
		if latest {
			return "", "", err
		}
		return "", "", fmt.Errorf("%w; %s", err, serveFolderHint)
	}
	asked, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", "", fmt.Errorf("there is no run at %q; %s", path, serveFolderHint)
	case err != nil:
		return "", "", err
	case asked.IsDir():
		return "", "", fmt.Errorf("%q is a folder, not a run's .json; %s", path, serveFolderHint)
	case !asked.Mode().IsRegular():
		// Reading a pipe would wait for its writer.
		return "", "", fmt.Errorf("%q is not a regular file", path)
	}
	paths := runPaths(path)
	if len(paths) == 0 {
		return "", "", fmt.Errorf("%q is not a finished run's .json", path)
	}
	given := reports
	reports, name, ok := servedAs(paths, given, latest || cmd.Flags().Changed("reports"))
	if !ok {
		return "", "", fmt.Errorf("the run %q is not in the reports directory %q; leave --reports out to serve the one it was saved in", path, given)
	}
	if err := checkServed(reports, name, path, asked); err != nil {
		return "", "", err
	}
	return reports, "/?run=" + url.QueryEscape(name), nil
}

// runPaths are the absolute paths of the run at path to look for its reports
// directory from, best first, without those the page could not name. Its real
// one shows the folder it was saved in, which a link to the run or to its
// folder hides. The one typed is for a run the reports directory holds under
// a link's name.
func runPaths(path string) []string {
	var paths []string
	if real, err := realAbs(path); err == nil {
		paths = append(paths, savedPath(real))
	}
	// Another file where a link comes before a "..", which absPath drops with
	// the name before it.
	if abs := absPath(path); isSame(abs, path) {
		paths = append(paths, savedPath(abs))
	}
	return slices.DeleteFunc(paths, func(p string) bool { return !web.IsReportName(filepath.Base(p)) })
}

// realAbs is path made absolute with every link in it followed, those of the
// working folder too: os.Getwd gives $PWD, which may name a link.
func realAbs(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.IsAbs(real) {
		return real, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		return "", err
	}
	return filepath.Join(wd, real), nil
}

// openedPath is the absolute path of the file or folder that opening path
// opens. It is absPath's, as the reader knows it, unless that names another
// one or none: absPath starts from $PWD and drops a ".." with the name before
// it, which may be a link's. Then it is the real path.
func openedPath(path string) string {
	abs := absPath(path)
	if path == "" || isSame(abs, path) {
		return abs
	}
	if real, err := realAbs(path); err == nil {
		return real
	}
	return abs
}

// savedPath is the absolute path with its file and that file's folder named
// as they are on disk: a file system that ignores case opens "Run/run.json"
// too, whose names do not match as those of a run in its own folder do.
func savedPath(path string) string {
	folder := filepath.Dir(path)
	return filepath.Join(filepath.Dir(folder), savedName(folder), savedName(path))
}

// savedName is the name on disk of the file or folder at path, and the one it
// was given by when its directory cannot be listed.
func savedName(path string) string {
	name := filepath.Base(path)
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
		return name
	}
	at, err := os.Lstat(path)
	if err != nil {
		return name
	}
	for _, e := range entries {
		fi, err := os.Lstat(filepath.Join(filepath.Dir(path), e.Name()))
		if err == nil && os.SameFile(at, fi) {
			return e.Name()
		}
	}
	return name
}

// servedAs is the reports directory a run is served from and its name there,
// as the page takes it, given its paths (runPaths): the directory it was saved
// in or, when one is given, that one, if the page can name the run in it.
func servedAs(paths []string, given string, isGiven bool) (reports, name string, ok bool) {
	for _, path := range paths {
		for _, at := range placesOf(path) {
			if !isGiven {
				return at.dir, at.name, true
			}
			if isSame(at.dir, given) {
				return given, at.name, true
			}
		}
	}
	return "", "", false
}

// place is a run by its name in a reports directory.
type place struct{ dir, name string }

// placesOf are the reports directories in which the page can name the run at
// path, the one it was saved in first.
func placesOf(path string) []place {
	flat, file := filepath.Dir(path), filepath.Base(path)
	return slices.DeleteFunc([]place{
		{ui.ReportsDir(path), ui.RunName(path)},
		{flat, file},
		// A replay, "replay/<file>" in the directory of the runs it replays.
		{filepath.Dir(flat), filepath.Base(flat) + "/" + file},
	}, func(p place) bool { return !web.IsReportName(p.name) })
}

// isSame reports whether a and b are one file or folder, however each is spelled:
// through a link, or in another case where the file system ignores it.
func isSame(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// checkServed reads the run as the page will, within the reports directory:
// a link out of it is refused here and not by an empty page. asked is the file
// the page must show, and path names it in an error.
func checkServed(reports, name, path string, asked fs.FileInfo) error {
	root, err := os.OpenRoot(reports)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if fi, err := root.Stat(name); err == nil && !os.SameFile(asked, fi) {
		return fmt.Errorf("the run %q cannot be served: %s in %s is another file", path, name, reports)
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return fmt.Errorf("the run %q cannot be read from %s: %w", path, reports, err)
	}
	_, err = ui.DecodeMeta(data, path)
	return err
}

// wantsColor is whether output to w may use colour: on a terminal, unless
// --no-color (noColor), NO_COLOR or a dumb terminal says not to. The output
// of serve, update and ask is often redirected to a file or a script, where
// escapes are noise.
func wantsColor(w io.Writer, noColor bool) bool {
	return isTerminal(w) && !ui.EscapesOff(noColor)
}

// serveBanner says where the page is and what its runs will use. It was
// one bare "serving on" line, which said nothing of which model or search
// a launch from the page would get, or how to stop the server.
func serveBanner(w io.Writer, url, reports string, s agent.Setup, notice string, color bool) {
	paint := func(code, text string) string {
		if !color {
			return text
		}
		return code + text + "\x1b[0m"
	}
	link := url
	if color {
		// OSC 8: a terminal that knows it opens the page on click.
		link = "\x1b]8;;" + url + "\x1b\\" + url + "\x1b]8;;\x1b\\"
	}
	reports = openedPath(reports)
	model := s.Model
	switch {
	case s.Harness != "":
		model = s.Line
	case s.Provider != "":
		model += paint("\x1b[2m", " · "+s.Provider)
	}
	search := s.Search
	if s.Pages != "" {
		search += paint("\x1b[2m", " · pages: "+s.Pages)
	}
	row := func(label, value string) {
		_, _ = fmt.Fprintf(w, "    %s %s\n", paint("\x1b[2m", fmt.Sprintf("%-8s", label)), value)
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[1;36m", "deep-research")+paint("\x1b[2m", " · serve"))
	_, _ = fmt.Fprintf(w, "  %s %s\n\n", paint("\x1b[32m", "➜"), paint("\x1b[1m", link))
	row("model", model)
	row("search", search)
	row("reports", reports)
	if notice != "" {
		// A row like the others, not a question: serve starts all the same.
		row("update", paint("\x1b[33m", notice))
	}
	_, _ = fmt.Fprintf(w, "\n  %s\n\n", paint("\x1b[2m", "ctrl+c to stop"))
}
