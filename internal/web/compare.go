package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"strings"
)

// replayDir is the directory in the reports directory a --replay saves in
// (cli's runStart). Its runs are not listed among the past ones, but a
// report can be compared with them.
const replayDir = "replay"

// IsReportName is isRunName, for a replay's run as well: "replay/x.json".
// A replay is saved flat, never in a folder of its own. It is what the page
// can open as "/?run=<name>".
func IsReportName(name string) bool {
	if rest, ok := strings.CutPrefix(name, replayDir+"/"); ok {
		return !strings.Contains(rest, "/") && isRunName(rest)
	}
	return isRunName(name)
}

// Only the comparison needs to send each question, including its original whitespace.
type comparison struct {
	run
	Question string `json:"question"`
	Model    string `json:"model,omitempty"`
}

// compare lists all other reports, newest first within each group of exact
// matches and other questions. Replays take their place by question and time.
func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !IsReportName(name) {
		http.Error(w, "compare takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	}
	h, code, msg := s.checkedHead(name)
	if code != 0 {
		http.Error(w, msg, code)
		return
	}
	out := []comparison{}
	if h.hasReport() {
		for _, dir := range []string{".", replayDir} {
			runs, err := s.comparisons(dir, name)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			out = append(out, runs...)
		}
		slices.SortStableFunc(out, func(a, b comparison) int {
			if match := cmp.Compare(matchRank(a.Question, h.rawQuestion), matchRank(b.Question, h.rawQuestion)); match != 0 {
				return match
			}
			return b.Modified.Compare(a.Modified)
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func matchRank(question, open string) int {
	if question == open {
		return 0
	}
	return 1
}

// incompletePrefix opens the error of a run whose report was written, though
// its evidence was thin (ui's incompletePrefix). Any other error is of a run
// that ended before its report, which holds a notice in its place.
const incompletePrefix = "incomplete research: "

func (h head) hasReport() bool {
	return h.hasBody && (h.failure == "" || strings.HasPrefix(h.failure, incompletePrefix))
}

func (s *Server) comparisons(dir, open string) ([]comparison, error) {
	entries, err := fs.ReadDir(s.reports, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []run
	var heads []head
	for _, e := range entries {
		name, info, ok := s.runEntry(dir, e)
		if !ok {
			continue
		}
		if dir != "." {
			name = dir + "/" + name
		}
		h, code, _ := s.checkedHead(name)
		if code != 0 {
			continue
		}
		runs = append(runs, run{Name: name, Modified: info.ModTime(), Title: h.title})
		heads = append(heads, h)
	}
	// Count before filtering so even a failed first attempt keeps its number.
	numberRuns(runs)
	var out []comparison
	for i, r := range runs {
		if r.Name != open && heads[i].hasReport() {
			// Not dir == replayDir: the served root can be the replay
			// directory itself, and its runs then have bare names.
			r.Replay = s.replays(r.Name)
			out = append(out, comparison{run: r, Question: heads[i].rawQuestion, Model: heads[i].model})
		}
	}
	return out, nil
}

// runEntry is the finished run e is in dir, by its name there, and its
// file's info: a .json saved flat, or, in the reports directory itself, the
// run in a folder of its own (runInFolder). A replay is never in one.
func (s *Server) runEntry(dir string, e fs.DirEntry) (string, fs.FileInfo, bool) {
	name := e.Name()
	if e.IsDir() {
		if dir != "." {
			return "", nil, false
		}
		name = runInFolder(s.reports, e)
		if name == "" {
			return "", nil, false
		}
		info, err := fs.Stat(s.reports, name)
		return name, info, err == nil
	}
	info, err := e.Info()
	return name, info, err == nil && info.Mode().IsRegular() && isRunName(name)
}
