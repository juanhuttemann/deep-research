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

// ErrReplaced is a save or undo refused because another run was written over
// the one the edit was of. drsh names every run apart, but a file can still
// be replaced from outside, or by an older drsh's replay, whose cleared
// edits let an edit of the old report through on their head alone.
var ErrReplaced = errors.New("the report was replaced by a new run of the same question; this edit was of the report it replaced")

// RunID names a run, in a few bytes, by when it was made and what it wrote: the path
// alone cannot tell a run from one written over it.
func RunID(m *Meta) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s", m.Timestamp.UTC().Format(time.RFC3339Nano), m.Question, m.Report))
	return hex.EncodeToString(sum[:12])
}

// runFiles is where a run's files are: by its .json's path, or, with root
// set, by its .json's name in root. The serve page's are in its open reports
// directory: by the path, a directory put there while a question or an edit
// was under way got the revision, its exports and its history.
type runFiles struct {
	root *os.Root
	path string
}

// loadEdits is LoadEdits of the run.
func (f runFiles) loadEdits() (*Edits, error) {
	if f.root != nil {
		return LoadEditsInRoot(f.root, f.path)
	}
	return LoadEdits(f.path)
}

// meta reads the run's .json.
func (f runFiles) meta() (*Meta, error) {
	if f.root == nil {
		return LoadMeta(f.path)
	}
	data, err := f.root.ReadFile(f.path)
	if err != nil {
		return nil, err
	}
	return DecodeMeta(data, f.path)
}

// write writes data to the file named by the run's stem and suffix, as
// "<stem>.edits".
func (f runFiles) write(suffix string, data []byte) error {
	name := strings.TrimSuffix(f.path, ".json") + suffix
	if f.root != nil {
		return writeAtomicInRoot(f.root, name, data)
	}
	return writeAtomic(name, data)
}

// lock is lockEdits of the run.
func (f runFiles) lock(wait time.Duration, fn func() error) error {
	if f.root != nil {
		return lockEditsInRoot(f.root, f.path, wait, fn)
	}
	return lockEdits(f.path, wait, fn)
}

// saveRevision is SaveRevision of the run in f: by its path, or in its root.
func (f runFiles) saveRevision(m *Meta, head int, report, note string) (Revision, *Edits, error) {
	if f.root == nil {
		return SaveRevision(f.path, m, head, report, note)
	}
	return saveRevisionIn(f, m, head, report, note)
}

// undoRevision is UndoRevision of the run in f: by its path, or in its root.
func (f runFiles) undoRevision(m *Meta, head int) (int, *Edits, error) {
	if f.root == nil {
		return UndoRevision(f.path, m, head)
	}
	return undoRevisionIn(f, m, head)
}

// sameRun reports whether the run in f is still the one m was read from,
// ErrReplaced when another was written over it.
func sameRun(f runFiles, m *Meta) error {
	cur, err := f.meta()
	if err != nil {
		return err
	}
	return SameRun(cur, m)
}

// SameRun is ErrReplaced when cur is another run than m, read from the same
// place before.
func SameRun(cur, m *Meta) error {
	if RunID(cur) != RunID(m) {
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
// On success it also returns the edits as the save left them, read under
// its lock: an editor that cannot read them back after goes on from these,
// not from the head it had plus one, which a repeat of a save made since
// other saves and undos is not.
func SaveRevision(path string, m *Meta, head int, report, note string) (Revision, *Edits, error) {
	return saveRevisionIn(runFiles{path: path}, m, head, report, note)
}

// saveRevisionIn is SaveRevision of the run in f.
func saveRevisionIn(f runFiles, m *Meta, head int, report, note string) (Revision, *Edits, error) {
	var saved Revision
	var snap *Edits
	err := withEditsLock(f, func(e *Edits) (bool, error) {
		if err := sameRun(f, m); err != nil {
			return false, err
		}
		digest := proposalDigest(head, report)
		if i := slices.IndexFunc(e.Revisions, func(r Revision) bool { return r.Digest == digest }); i >= 0 {
			// Saved already: a repeat is that save, while it stands. One
			// undone since is not in effect, and a success said "it is the
			// report now" over the original.
			if a := e.Active(); a != nil && a.N == e.Revisions[i].N {
				saved, snap = *a, e.clone()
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
		saved.MD, saved.PDF = writeRevisionExports(f, m, saved)
		e.Revisions = append(e.Revisions, saved)
		e.Stack = append(e.Stack, n)
		e.Head++
		snap = e.clone()
		return true, nil
	})
	if err != nil {
		return Revision{}, nil, err
	}
	return saved, snap, nil
}

// clone is a copy of e that shares nothing with it.
func (e *Edits) clone() *Edits {
	c := *e
	c.Revisions, c.Stack = slices.Clone(e.Revisions), slices.Clone(e.Stack)
	return &c
}

// UndoRevision takes back the last save, made at head, and returns the
// revision it undid and, on success, the edits as the undo left them, read
// under its lock (see SaveRevision): their Active is the revision now in
// effect. The undone revision is kept in the history, as its exports are.
func UndoRevision(path string, m *Meta, head int) (undone int, snap *Edits, err error) {
	return undoRevisionIn(runFiles{path: path}, m, head)
}

// undoRevisionIn is UndoRevision of the run in f.
func undoRevisionIn(f runFiles, m *Meta, head int) (undone int, snap *Edits, err error) {
	err = withEditsLock(f, func(e *Edits) (bool, error) {
		if err := sameRun(f, m); err != nil {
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
		snap = e.clone()
		return true, nil
	})
	if err != nil {
		return 0, nil, err
	}
	return undone, snap, nil
}

// editsLockWait bounds waiting for another session's save, and an older
// lock is one a crash left behind.
const (
	editsLockWait  = 10 * time.Second
	editsLockStale = time.Minute
)

// withEditsLock runs fn on the run's edits under the edits lock; the edits
// are written back when fn says they changed.
func withEditsLock(f runFiles, fn func(*Edits) (bool, error)) error {
	return f.lock(editsLockWait, func() error {
		e, err := f.loadEdits()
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
		return f.write(".edits", data)
	})
}

// ErrEditsBusy is the edits lock still held when the wait is over.
var ErrEditsBusy = errors.New("another session is saving an edit to this report; try again")

// lockEdits runs fn holding the run's edits lock, a lock file which the
// terminal and the serve page, separate processes on one reports directory,
// both take, as a rerun writing over the run does. It waits up to wait, and
// fn does not run when the lock is not taken.
func lockEdits(path string, wait time.Duration, fn func() error) error {
	return lockFile(EditsPath(path)+".lock", wait, fn)
}

// lockFile is lockEdits for the lock file at lock.
func lockFile(lock string, wait time.Duration, fn func() error) error {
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
			return ErrEditsBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = os.Remove(lock) }()
	return fn()
}

// lockEditsInRoot is lockEdits bound to an open os.Root directory handle.
func lockEditsInRoot(root *os.Root, name string, wait time.Duration, fn func() error) error {
	return lockFileInRoot(root, EditsPath(name)+".lock", wait, fn)
}

// lockFileInRoot is lockFile bound to an open os.Root directory handle.
func lockFileInRoot(root *os.Root, lock string, wait time.Duration, fn func() error) error {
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
			return ErrEditsBusy
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = root.Remove(lock) }()
	return fn()
}

// writeRevisionExports writes a revision's Markdown and PDF beside the run's
// and returns their names, empty for one that could not be written.
func writeRevisionExports(f runFiles, m *Meta, r Revision) (md, pdf string) {
	rev := fmt.Sprintf(".r%d", r.N)
	stem := filepath.Base(strings.TrimSuffix(f.path, ".json")) + rev
	doc := RevisedMarkdown(m, r)
	if f.write(rev+".md", []byte(doc)) == nil {
		md = stem + ".md"
	}
	_, sub := ReportTitle(m.Title, m.Question)
	if f.write(rev+".pdf", buildReportPDF(doc, sub, drawnCharts(m.Analysis))) == nil {
		pdf = stem + ".pdf"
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
