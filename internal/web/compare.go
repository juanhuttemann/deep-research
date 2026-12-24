package web

import (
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

// compare lists the other finished runs of the named run's question, newest
// first: its reruns and reshapes, and the replays of it. The page reads
// each one's facts and report by name.
func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !IsReportName(name) {
		http.Error(w, "compare takes a run's .json name from the reports directory", http.StatusBadRequest)
		return
	}
	if code, msg := s.checkRun(name); code != 0 {
		http.Error(w, msg, code)
		return
	}
	h, _ := s.runHead(name)
	out := []run{}
	w.Header().Set("Content-Type", "application/json")
	if !s.hasReport(name) {
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	for _, dir := range []string{".", replayDir} {
		runs, err := s.runsAsking(dir, h.question)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = append(out, runs...)
	}
	out = slices.DeleteFunc(out, func(o run) bool { return o.Name == name })
	slices.SortFunc(out, func(a, b run) int { return b.Modified.Compare(a.Modified) })
	_ = json.NewEncoder(w).Encode(out)
}

// incompletePrefix opens the error of a run whose report was written, though
// its evidence was thin (ui's incompletePrefix). Any other error is of a run
// that ended before its report, which holds a notice in its place.
const incompletePrefix = "incomplete research: "

// hasReport is whether the run's report was written.
func (s *Server) hasReport(name string) bool {
	raw, err := fs.ReadFile(s.reports, name)
	if err != nil {
		return false
	}
	var m struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(raw, &m) == nil && (m.Error == "" || strings.HasPrefix(m.Error, incompletePrefix))
}

// runsAsking is the finished runs of question in dir, numbered; none when
// there is no such directory.
func (s *Server) runsAsking(dir, question string) ([]run, error) {
	entries, err := fs.ReadDir(s.reports, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []run
	for _, e := range entries {
		base, info, ok := s.runEntry(dir, e)
		if !ok {
			continue
		}
		name := base
		if dir != "." {
			name = dir + "/" + name
		}
		h, ok := s.runHead(name)
		if !ok || h.question != question {
			continue
		}
		out = append(out, run{Name: base, Modified: info.ModTime(), Title: h.title})
	}
	// Numbered by the file's own name, as Recent runs numbers them, then
	// named by where it is.
	numberRuns(out)
	if dir != "." {
		for i := range out {
			out[i].Name, out[i].Replay = dir+"/"+out[i].Name, true
		}
	}
	return slices.DeleteFunc(out, func(o run) bool { return !s.hasReport(o.Name) }), nil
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
	return name, info, err == nil && isRunName(name)
}
