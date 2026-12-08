package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/juanhuttemann/deep-research/internal/agent"
)

type ResearchResult struct {
	ID string `json:"id"`
	// JSONPath is the absolute path of the run's .json artifact, when saved;
	// absent from legacy records and runs whose artifact write failed.
	JSONPath string `json:"json_path,omitempty"`
	// Depth is the depth tier the run used (quick, standard, deep, instant);
	// absent from legacy records.
	Depth string `json:"depth,omitempty"`
	agent.ResearchResult
}

// UnmarshalJSON accepts both full results and the original history schema,
// which stored analysis as a string and confidence/gaps at the top level.
// Missing verification stays unknown for those legacy records.
func (r *ResearchResult) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID       string `json:"id"`
		JSONPath string `json:"json_path"`
		Depth    string `json:"depth"`
		agent.ResearchResult
		Analysis   json.RawMessage `json:"analysis"`
		Gaps       []string        `json:"gaps"`
		Confidence string          `json:"confidence"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = ResearchResult{ID: wire.ID, JSONPath: wire.JSONPath, Depth: wire.Depth, ResearchResult: wire.ResearchResult}
	if len(wire.Analysis) > 0 {
		if wire.Analysis[0] == '"' {
			var answer string
			if err := json.Unmarshal(wire.Analysis, &answer); err != nil {
				return err
			}
			r.Analysis = &agent.Analysis{Answer: answer, Gaps: wire.Gaps, Confidence: wire.Confidence}
		} else if err := json.Unmarshal(wire.Analysis, &r.Analysis); err != nil {
			return err
		}
	}
	if r.Summary == nil && wire.Confidence != "" {
		r.Summary = &agent.Summary{Confidence: wire.Confidence}
	}
	return nil
}

type Store struct {
	Path string
	mu   sync.Mutex
}

func Open(path string) *Store {
	return &Store{Path: path}
}

// NewID returns a random ID for a run.
func NewID() string { return uuid.NewString() }

// maxStoredContentChars bounds how much of one source's text the history
// keeps. The history is the run index `list` reads — every run appended the
// full text of every source it read to a single file that is read back whole,
// so a few hundred runs turn `list` into a multi-hundred-megabyte read. The
// complete text stays in that run's .json artifact under reports/ (pages),
// which is where a reader goes for the sources themselves.
const maxStoredContentChars = 4000

// trimForHistory returns r with each finding's content bounded. The findings
// slice is copied: the caller still prints and exports the same result, and
// truncating in place would shorten the report it has not written yet.
func trimForHistory(r *ResearchResult) *ResearchResult {
	out := *r
	out.Findings = make([]agent.Finding, len(r.Findings))
	copy(out.Findings, r.Findings)
	for i := range out.Findings {
		out.Findings[i].Content = clipStored(out.Findings[i].Content)
		// Only the run that read the page follows its links.
		out.Findings[i].Links = nil
	}
	return &out
}

// clipStored cuts content to the stored limit on a rune boundary and marks
// the cut, so a reader of the history can tell an excerpt from a short page.
func clipStored(content string) string {
	if len(content) <= maxStoredContentChars {
		return content
	}
	cut := maxStoredContentChars
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return content[:cut] + " …[truncated]"
}

func (s *Store) Save(r *ResearchResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", s.Path, err)
	}
	line, err := json.Marshal(trimForHistory(r))
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("marshal result: %w", err)
	}
	// A record a kill cut short is ended first: appended straight after it,
	// this run was glued to the torn line and lost with it.
	if tornTail(f) {
		line = append([]byte{'\n'}, line...)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", s.Path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", s.Path, err)
	}
	return nil
}

// tornTail reports whether f ends without a newline, the mark of a Save a
// kill or a full disk cut short.
func tornTail(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return false
	}
	last := make([]byte, 1)
	_, err = f.ReadAt(last, fi.Size()-1)
	return err == nil && last[0] != '\n'
}

// Each hands fn the history's records in order, one at a time, and returns
// how many lines it could not read. A caller keeps only what it needs of
// each: drsh list prints six fields of a run, and a list of every
// record whole, findings and report, held the entire history in memory.
//
// The unreadable count is the caller's to surface: history is an
// append-only JSONL file, so a run killed part-way through Save leaves a
// torn final line that can never be parsed again, and skipping it silently
// made the history under-report with nothing to say why.
func (s *Store) Each(fn func(ResearchResult)) (skipped int, err error) {
	f, err := os.Open(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	// Read a record at a time rather than the whole file: history only grows,
	// and `list` held every run ever made in memory at once to print two
	// lines about each of them.
	br := bufio.NewReader(f)
	for {
		line, readErr := br.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			var r ResearchResult
			// null and {} unmarshal without error into a blank record, which
			// list showed as a run and the unreadable count did not see.
			if err := json.Unmarshal([]byte(trimmed), &r); err != nil || (r.ID == "" && r.Question == "") {
				skipped++
			} else {
				fn(r)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return skipped, nil
			}
			return skipped, readErr
		}
	}
}

// Questions are the questions of the runs in the history, newest first,
// each once, at most n: what the start screen's Up brings back. A history
// that cannot be read has none.
func (s *Store) Questions(n int) []string {
	var all []string
	_, _ = s.Each(func(r ResearchResult) {
		if q := strings.TrimSpace(r.Question); q != "" {
			all = append(all, q)
		}
	})
	seen := map[string]bool{}
	var out []string
	for i := len(all) - 1; i >= 0 && len(out) < n; i-- {
		if !seen[all[i]] {
			seen[all[i]] = true
			out = append(out, all[i])
		}
	}
	return out
}
