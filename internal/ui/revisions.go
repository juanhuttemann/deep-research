package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Edits is the saved history of a run's report edits, kept beside its .json
// as <stem>.edits. The run's own files are never rewritten: the original
// report, its audit and its exports stay as the research left them, and each
// saved revision has exports of its own.
type Edits struct {
	// Head counts the saves and undos made. A proposal remembers the head it
	// was made at, and a save at any other is refused as stale: comparing
	// the revision in effect alone let a proposal through after another
	// session saved and undid in between.
	Head      int        `json:"head"`
	Revisions []Revision `json:"revisions"`
	// Stack is the revisions in effect, the latest last; empty is the
	// original. An undo pops it, so it goes back to what was in effect
	// before the save it undoes.
	Stack []int `json:"stack"`
}

// Revision is one saved edit of the report.
type Revision struct {
	N      int       `json:"n"`
	Time   time.Time `json:"time"`
	Note   string    `json:"note,omitempty"`
	Report string    `json:"report"`
	// MD and PDF are the revision's exports, file names in the reports
	// directory; PDF is empty when it could not be written, and then no
	// PDF is offered for it rather than the original's.
	MD  string `json:"md,omitempty"`
	PDF string `json:"pdf,omitempty"`
	// Digest identifies the proposal saved, so saving it twice saves it once.
	Digest string `json:"digest"`
}

// ErrStale is a save or undo refused because the report changed since the
// edit was proposed, in another session or by this one.
var ErrStale = errors.New("the report was changed in another session since this edit was proposed")

// ErrReplaced is a save or undo refused because the same question was run
// again and its run written over the one the edit was of. The rerun clears
// the edits, so their head alone let an edit of the old report through onto
// the new one.
var ErrReplaced = errors.New("the report was replaced by a new run of the same question; this edit was of the report it replaced")

// runIdentity names a run by when it was made and what it wrote: a rerun of
// the question writes to the same path, and the path alone cannot tell the
// two apart.
func runIdentity(m *Meta) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s", m.Timestamp.UTC().Format(time.RFC3339Nano), m.Question, m.Report))
	return hex.EncodeToString(sum[:12])
}

// sameRun reports whether the run at path is still the one m was read
// from, ErrReplaced when a rerun wrote over it.
func sameRun(path string, m *Meta) error {
	cur, err := LoadMeta(path)
	if err != nil {
		return err
	}
	if runIdentity(cur) != runIdentity(m) {
		return ErrReplaced
	}
	return nil
}

// EditsPath is where the edits of the run whose .json is at path are kept.
func EditsPath(path string) string { return strings.TrimSuffix(path, ".json") + ".edits" }

// LoadEdits reads a run's edits; a run never edited has none.
func LoadEdits(path string) (*Edits, error) {
	data, err := os.ReadFile(EditsPath(path))
	if errors.Is(err, fs.ErrNotExist) {
		return &Edits{}, nil
	}
	if err != nil {
		return nil, err
	}
	var e Edits
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("%s: %w", EditsPath(path), err)
	}
	return &e, nil
}

// LoadEditsInRoot reads a run's saved edit history through an open os.Root.
func LoadEditsInRoot(root *os.Root, name string) (*Edits, error) {
	data, err := root.ReadFile(EditsPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return &Edits{}, nil
	}
	if err != nil {
		return nil, err
	}
	var e Edits
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("%s: %w", EditsPath(name), err)
	}
	return &e, nil
}

// Active is the revision in effect, nil for the original.
func (e *Edits) Active() *Revision {
	if len(e.Stack) == 0 {
		return nil
	}
	return e.revision(e.Stack[len(e.Stack)-1])
}

func (e *Edits) revision(n int) *Revision {
	for i := range e.Revisions {
		if e.Revisions[i].N == n {
			return &e.Revisions[i]
		}
	}
	return nil
}

// ActiveReport is the report in effect: the revision's, or the run's own.
func (e *Edits) ActiveReport(m *Meta) string {
	if r := e.Active(); r != nil {
		return r.Report
	}
	return m.Report
}

// proposalDigest names a proposal by what it would save and where: two
// different texts never share one, so a duplicate save is recognised and
// a changed proposal is not mistaken for one already saved.
func proposalDigest(head int, report string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s", head, report))
	return hex.EncodeToString(sum[:12])
}

// SaveRevision saves report as the run's next revision, made at head, and
// writes its exports. It returns the revision saved; a proposal already
// saved returns the revision it became while that revision is in effect.
func SaveRevision(path string, m *Meta, head int, report, note string) (Revision, error) {
	var saved Revision
	err := withEditsLock(path, func(e *Edits) (bool, error) {
		if err := sameRun(path, m); err != nil {
			return false, err
		}
		digest := proposalDigest(head, report)
		if i := slices.IndexFunc(e.Revisions, func(r Revision) bool { return r.Digest == digest }); i >= 0 {
			// Saved already: a repeat is that save, while it stands. One
			// undone since is not in effect, and a success said "it is the
			// report now" over the original.
			if a := e.Active(); a != nil && a.N == e.Revisions[i].N {
				saved = *a
				return false, nil
			}
			return false, ErrStale
		}
		if e.Head != head {
			return false, ErrStale
		}
		n := 1
		for _, r := range e.Revisions {
			n = max(n, r.N+1)
		}
		saved = Revision{N: n, Time: time.Now(), Note: note, Report: report, Digest: digest}
		// The exports are written first, under names no other revision
		// has, so a revision is never recorded with files that are not its.
		saved.MD, saved.PDF = writeRevisionExports(path, m, saved)
		e.Revisions = append(e.Revisions, saved)
		e.Stack = append(e.Stack, n)
		e.Head++
		return true, nil
	})
	return saved, err
}

// UndoRevision takes back the last save, made at head, and returns the
// revision now in effect, nil for the original. The undone revision is kept
// in the history, as its exports are.
func UndoRevision(path string, m *Meta, head int) (undone int, now *Revision, err error) {
	err = withEditsLock(path, func(e *Edits) (bool, error) {
		if err := sameRun(path, m); err != nil {
			return false, err
		}
		if e.Head != head {
			return false, ErrStale
		}
		if len(e.Stack) == 0 {
			return false, errors.New("no saved edit to undo: the original report is in effect")
		}
		undone = e.Stack[len(e.Stack)-1]
		e.Stack = e.Stack[:len(e.Stack)-1]
		e.Head++
		if r := e.Active(); r != nil {
			c := *r
			now = &c
		}
		return true, nil
	})
	return undone, now, err
}

// editsLockWait bounds waiting for another session's save, and an older
// lock is one a crash left behind.
const (
	editsLockWait  = 10 * time.Second
	editsLockStale = time.Minute
)

// withEditsLock runs fn on the run's edits under the edits lock; the edits
// are written back when fn says they changed.
func withEditsLock(path string, fn func(*Edits) (bool, error)) error {
	return lockEdits(path, editsLockWait, func() error {
		e, err := LoadEdits(path)
		if err != nil {
			return err
		}
		changed, err := fn(e)
		if err != nil || !changed {
			return err
		}
		data, err := json.MarshalIndent(e, "", "  ")
		if err != nil {
			return err
		}
		return writeAtomic(EditsPath(path), data)
	})
}

// errEditsBusy is the edits lock still held when the wait is over.
var errEditsBusy = errors.New("another session is saving an edit to this report; try again")

// lockEdits runs fn holding the run's edits lock, a lock file which the
// terminal and the serve page, separate processes on one reports directory,
// both take, as a rerun writing over the run does. It waits up to wait, and
// fn does not run when the lock is not taken.
func lockEdits(path string, wait time.Duration, fn func() error) error {
	lock := EditsPath(path) + ".lock"
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_ = f.Close()
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if fi, err := os.Stat(lock); err == nil && time.Since(fi.ModTime()) > editsLockStale {
			// A lock that cannot be removed (a directory in its way) was
			// retried forever.
			if err := os.Remove(lock); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if time.Now().After(deadline) {
			return errEditsBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = os.Remove(lock) }()
	return fn()
}

// lockEditsInRoot is lockEdits bound to an open os.Root directory handle.
func lockEditsInRoot(root *os.Root, name string, wait time.Duration, fn func() error) error {
	lock := strings.TrimSuffix(name, ".json") + ".edits.lock"
	deadline := time.Now().Add(wait)
	for {
		f, err := root.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_ = f.Close()
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		if fi, err := root.Stat(lock); err == nil && time.Since(fi.ModTime()) > editsLockStale {
			if err := root.Remove(lock); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if time.Now().After(deadline) {
			return errEditsBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = root.Remove(lock) }()
	return fn()
}

// writeRevisionExports writes a revision's Markdown and PDF beside the run's
// and returns their names, empty for one that could not be written.
func writeRevisionExports(path string, m *Meta, r Revision) (md, pdf string) {
	stem := strings.TrimSuffix(path, ".json") + fmt.Sprintf(".r%d", r.N)
	doc := RevisedMarkdown(m, r)
	if writeAtomic(stem+".md", []byte(doc)) == nil {
		md = filepath.Base(stem + ".md")
	}
	_, sub := ReportTitle(m.Title, m.Question)
	if writeAtomic(stem+".pdf", buildReportPDF(doc, sub, drawnCharts(m.Analysis))) == nil {
		pdf = filepath.Base(stem + ".pdf")
	}
	return md, pdf
}

// RevisedMarkdown is a revision as a Markdown document: the original's
// header, the revised report, and the original's fact-check and sources,
// with a note saying which is which. The fact-check checked the original;
// read under the revised text unlabelled, it vouched for prose it never saw.
func RevisedMarkdown(m *Meta, r Revision) string {
	var sb strings.Builder
	writeTitle(&sb, m.Title, m.Question)
	// An instant run has no fact-check to name.
	originals := "The confidence, the fact-check and the sources"
	if FactCheckCounts(m.Analysis) == "" {
		originals = "The confidence and the sources"
	}
	fmt.Fprintf(&sb, "_Revision %d, edited in conversation on %s. %s are the original report's; the edits were not checked against the sources._\n\n",
		r.N, r.Time.Format("2006-01-02"), originals)
	fmt.Fprintf(&sb, "**Confidence (original):** %s\n\n", m.Confidence)
	if m.Model != "" {
		fmt.Fprintf(&sb, "**Model:** %s\n\n", m.Model)
	}
	if len(m.Domains) > 0 {
		fmt.Fprintf(&sb, "**Sources limited to:** %s\n\n", strings.Join(m.Domains, ", "))
	}
	sb.WriteString(ReadingMarkdown(m.Clarifications))
	sb.WriteString(strings.TrimSpace(r.Report))
	sb.WriteString("\n\n")
	writeFactCheck(&sb, m.Analysis, true)
	cits := slices.Clone(m.Citations)
	for i := range cits {
		cits[i].Cited = cits[i].URL != "" && strings.Contains(r.Report, cits[i].URL)
	}
	writeCitations(&sb, citedOnly(cits))
	return sb.String()
}

// isRevisionExport reports whether name is one of the export names
// writeRevisionExports gives the run at path: "<stem>.r<N>.md" or ".pdf".
func isRevisionExport(path, name string) bool {
	rest, ok := strings.CutPrefix(name, filepath.Base(strings.TrimSuffix(path, ".json"))+".r")
	if !ok || filepath.Base(name) != name {
		return false
	}
	n, ext, _ := strings.Cut(rest, ".")
	_, err := strconv.Atoi(n)
	return err == nil && (ext == "md" || ext == "pdf")
}

// removeEdits deletes a run's edits and their exports: a replay writes a
// new run over this one, and its edits were of the report it replaces.
func removeEdits(path string) error {
	e, err := LoadEdits(path)
	if err != nil {
		return os.Remove(EditsPath(path))
	}
	dir := filepath.Dir(path)
	var errs []error
	for _, r := range e.Revisions {
		for _, name := range []string{r.MD, r.PDF} {
			// Only the files a revision is written as: the names come from a
			// file anyone can edit, and "../x" there removed x.
			if name == "" || !isRevisionExport(path, name) {
				continue
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	if err := os.Remove(EditsPath(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
