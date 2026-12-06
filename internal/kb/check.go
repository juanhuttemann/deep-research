package kb

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// Run states in a check, a closed set.
const (
	// StateComplete is a run that finished and saved its report.
	StateComplete = "complete"
	// StateFailed is a run saved with an error: its report is incomplete.
	StateFailed = "failed"
	// StateStopped is a run interrupted before its report, left as a
	// checkpoint that --resume continues.
	StateStopped = "stopped"
)

// Head is what a check reads of a run's file: the keys at its head.
type Head struct {
	Question string
	Title    string
	// RunDate is when the run finished; zero when the file has none.
	RunDate time.Time
	State   string
}

// HeadReader reads a Head from the start of a run's .json, or of a
// checkpoint when checkpoint is set, returns ErrIgnored for a known helper
// file, or rejects it (see Rejected). It is the CLI's, which knows the files'
// schemas. It should stop reading once it has what it needs: the pages come
// long after.
type HeadReader func(r io.Reader, checkpoint bool) (Head, error)

// CheckResult is the answer to a check, the JSON envelope as printed.
type CheckResult struct {
	KB       int     `json:"kb"`
	Question string  `json:"question"`
	Root     string  `json:"root"`
	Runs     []Asked `json:"runs"`
	// Total counts every run of the question, Runs only the first limit.
	Total   int    `json:"total"`
	Skipped []Skip `json:"skipped"`
	// Unread counts the skipped files that may be runs (see unread).
	Unread int    `json:"unread"`
	Error  *Error `json:"error"`
}

// Asked is one earlier run of the question.
type Asked struct {
	Path     string     `json:"path"`
	Question string     `json:"question"`
	Title    *string    `json:"title"`
	RunDate  *time.Time `json:"run_date"`
	State    string     `json:"state"`
}

const checkpointSuffix = ".partial.json"

// checkFile is a file a check reads: a run's .json, or a checkpoint.
func checkFile(name string) bool {
	return runFile(name) || strings.HasSuffix(name, checkpointSuffix) && !strings.HasPrefix(name, ".")
}

// SameQuestion reports whether two questions are the same one asked again:
// equal once Unicode case is folded and runs of white space are one space.
// Punctuation, numbers and wording count. "cheaper than" and "more
// expensive than" share nearly every word and ask the opposite, so a
// question reworded is not this one; drsh kb search finds those.
func SameQuestion(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// Check finds the saved runs of question under the root, newest first, at
// most limit; finished, failed and stopped ones alike. It reads only each
// file's head, never the index. A missing root has none.
func (a Base) Check(ctx context.Context, question string, limit int) (*CheckResult, error) {
	res := &CheckResult{KB: Version, Question: question, Root: a.Root, Runs: []Asked{}, Skipped: []Skip{}}
	root, err := os.OpenRoot(a.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot open %s: %v", a.Root, err)
	}
	defer func() { _ = root.Close() }()
	files, skips, err := listFiles(root, checkFile)
	if err != nil {
		return res, errorf(CodeRootUnreadable, "cannot list %s: %v", a.Root, err)
	}
	res.Skipped = append(res.Skipped, skips...)
	var all []Asked
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := a.readHead(root, rel)
		if errors.Is(err, ErrIgnored) {
			continue
		}
		if err != nil {
			res.Skipped = append(res.Skipped, Skip{Path: rel, Reason: headSkip(err)})
			continue
		}
		if SameQuestion(h.Question, question) {
			all = append(all, asked(rel, h))
		}
	}
	slices.SortFunc(all, func(x, y Asked) int {
		return cmp.Or(newerFirst(deref(x.RunDate), deref(y.RunDate)), strings.Compare(x.Path, y.Path))
	})
	res.Total = len(all)
	res.Unread = unread(res.Skipped)
	res.Runs = append(res.Runs, all[:min(limit, len(all))]...)
	return res, nil
}

// readHead reads rel's head. A checkpoint records no finishing time, so
// its date is when it was last written.
func (a Base) readHead(root *os.Root, rel string) (Head, error) {
	dir, name, nested := strings.Cut(rel, "/")
	if nested {
		sub, err := openDir(root, dir)
		if err != nil {
			return Head{}, err
		}
		defer func() { _ = sub.Close() }()
		root = sub
	} else {
		name = dir
	}
	f, info, err := openEntry(root, name)
	if err != nil {
		return Head{}, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxArtifact {
		return Head{}, errTooLarge
	}
	stopped := strings.HasSuffix(name, checkpointSuffix)
	h, err := a.Head(io.LimitReader(f, maxArtifact), stopped)
	if err != nil {
		return Head{}, err
	}
	if stopped {
		h.State, h.RunDate = StateStopped, info.ModTime()
	}
	return h, nil
}

// headSkip is the Skip reason for a head that could not be read: the
// reader's rejection, or the read's failure.
func headSkip(err error) string {
	var r *Reject
	if errors.As(err, &r) {
		return r.Reason
	}
	return skipReason(err)
}

func asked(rel string, h Head) Asked {
	out := Asked{Path: rel, Question: h.Question, Title: optional(h.Title), State: h.State}
	out.RunDate = datePtr(h.RunDate)
	return out
}

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
