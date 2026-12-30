package ui

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/juanhuttemann/deep-research/internal/agent"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// chartsLock is held while a run's charts and the .json naming them are
// written, and while a deleted run's charts are looked for in the others.
const chartsLock = ".charts.lock"

// noWait is a wait for a lock that is over once it is found taken. A delete
// that waited for a save of the run's edits then took the revision just
// saved: it is refused instead, and whoever is at the page presses it again.
const noWait = -time.Second

// Expected is what a page knows of the run it asks to delete: a run saved
// since under the same name is another, and is not what the reader chose.
// Either may be left empty.
type Expected struct {
	ID string // RunID
	// Written is its .json's modification time.
	Written time.Time
}

// ErrAsked is a delete refused because a question about the run is being
// answered or an edit of it made, in this process or another.
var ErrAsked = errors.New("a question about this report, or an edit of it, is under way; try again when it is done")

// errDeleting is a question or an edit refused because its run is being deleted.
var errDeleting = errors.New("this report is being deleted")

// HoldRun keeps the run whose .json is name in root from being deleted while
// a question about it is answered or an edit of it saved and noted, until
// release. They hold it together.
// The lock is the system's, on the .json itself: one a crash leaves goes with
// its process, and there is no other file to clean up. Where the file cannot
// be opened or locked they go on all the same, unguarded.
func HoldRun(root *os.Root, name string) (release func(), err error) {
	release, err = lockRun(root, name, true)
	if errors.Is(err, errChatLocked) {
		return nil, errDeleting
	}
	if err != nil {
		return func() {}, nil
	}
	return release, nil
}

// lockRun locks the .json name in root, shared or alone, without waiting.
func lockRun(root *os.Root, name string, shared bool) (release func(), err error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	unlock, err := flock(f, shared)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return func() {
		unlock()
		_ = f.Close()
	}, nil
}

// BesideRun runs write, which adds a file to the saved run whose .json is at
// path, holding the lock a delete of that run needs: the file is there for
// the delete to take, or write finds the run gone and adds none.
func BesideRun(path string, write func() error) error {
	return lockEdits(path, saveLockWait, write)
}

// DeleteRun deletes the finished run whose .json is name in root: every file
// saved at its stem, its revisions' exports, and the charts no other run
// there names. It is ErrReplaced when the run is not the one expected,
// ErrEditsBusy while another session writes there, ErrAsked while one answers
// a question about it or edits it, and ErrNotARun for a file that is no run.
//
// The .json goes last: it is what lists the run, so a delete that fails
// partway leaves a run that can be deleted again, not files nothing lists.
//
// A run in a folder of its own (InRunDir) takes the folder with it once
// it is empty: a file put there by hand is left, and so is the folder.
func DeleteRun(root *os.Root, name string, want Expected) error {
	err := deleteRun(root, name, want)
	if err == nil && InRunDir(name) {
		// After the edits lock, whose file is in the folder, is let go.
		_ = root.Remove(filepath.Dir(name))
	}
	return err
}

func deleteRun(root *os.Root, name string, want Expected) error {
	// The charts lock first, as a run being saved takes them.
	return lockFileInRoot(root, chartsLock, noWait, func() error {
		// Looked for before the edits lock, which would be made for a run
		// that is not there.
		if _, err := root.Lstat(name); err != nil {
			return err
		}
		return lockEditsInRoot(root, name, noWait, func() error {
			m, err := expectedRun(root, name, want)
			if err != nil {
				return err
			}
			release, err := lockRun(root, name, false)
			switch {
			case errors.Is(err, errChatLocked):
				return ErrAsked
			case errors.Is(err, errors.ErrUnsupported): // a disk without locks
			case err != nil:
				return err
			default:
				defer release()
			}
			owned, err := ownedFiles(root, name)
			if err != nil {
				return err
			}
			charts, err := deletedCharts(root, name, m)
			if err != nil {
				return err
			}
			if err := deleteImages(root, name, m.Images); err != nil {
				return err
			}
			// The chat log again at the end: a question answered in another
			// session is saved until the .json is gone.
			for _, f := range append(append(owned, charts...), name, ChatLog(name)) {
				if err := root.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
			return nil
		})
	})
}

// expectedRun reads the run at name, ErrReplaced when it is not want.
func expectedRun(root *os.Root, name string, want Expected) (*Meta, error) {
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, err
	}
	m, err := DecodeMeta(data, name)
	if err != nil {
		return nil, err
	}
	if !want.Written.IsZero() && !want.Written.Equal(fi.ModTime()) || want.ID != "" && want.ID != RunID(m) {
		return nil, ErrReplaced
	}
	return m, nil
}

// ownedFiles are the files of the run at name but its .json.
func ownedFiles(root *os.Root, name string) ([]string, error) {
	var out []string
	for _, suffix := range runSuffixes {
		if suffix != ".json" {
			out = append(out, strings.TrimSuffix(name, ".json")+suffix)
		}
	}
	dir := filepath.Dir(name)
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		// By name, not from the .edits, which may be unreadable or gone.
		if isRevisionExport(name, e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

// chartFile matches chartFileName's names. A .json is not trusted to say
// which other files to delete.
var chartFile = regexp.MustCompile(`^chart-[0-9a-f]{16}\.svg$`)

// deletedCharts are the charts a delete of the run m, at name, takes: those
// in its folder, which are its own, or, for a run saved flat, those no
// other run beside it names (unsharedCharts).
func deletedCharts(root *os.Root, name string, m *Meta) ([]string, error) {
	if !InRunDir(name) {
		return unsharedCharts(root, name, m)
	}
	var out []string
	for file := range runCharts(m) {
		out = append(out, filepath.Join(filepath.Dir(name), file))
	}
	return out, nil
}

// runCharts are the chart files the run m names, by chartFile's names only.
func runCharts(m *Meta) map[string]bool {
	charts := map[string]bool{}
	for file := range drawnCharts(m.Analysis) {
		if chartFile.MatchString(file) {
			charts[file] = true
		}
	}
	return charts
}

// unsharedCharts are the charts of the run m, at name, that no other run in
// root names. A run that cannot be read might name any, so none are then.
func unsharedCharts(root *os.Root, name string, m *Meta) ([]string, error) {
	charts := runCharts(m)
	if len(charts) == 0 {
		return nil, nil
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("looking for the runs that share its charts: %w", err)
	}
	for _, e := range entries {
		other := e.Name()
		if other == name || e.IsDir() || !strings.HasSuffix(other, ".json") || strings.HasSuffix(other, ".trace.json") || strings.HasSuffix(other, ReceiptSuffix) {
			continue
		}
		data, err := root.ReadFile(other)
		if err != nil {
			return nil, nil
		}
		// The bytes, not the decoded run: one whose .json no longer parses
		// still has a report that shows the chart.
		for file := range charts {
			if bytes.Contains(data, []byte(file)) {
				delete(charts, file)
			}
		}
	}
	var out []string
	for file := range charts {
		out = append(out, file)
	}
	return out, nil
}

// Only manifest-named files are removed, so a user file in an asset
// directory is retained just like one in the run directory.
func deleteImages(root *os.Root, name string, sel *agent.ImageSelection) error {
	if sel == nil {
		return nil
	}
	stem := strings.TrimSuffix(name, ".json")
	for _, im := range sel.Approved {
		if !ValidImageFile(im.File, im.Hash) || im.File != filepath.Base(stem)+".assets/image-"+im.Hash+".png" {
			continue
		}
		if err := root.Remove(filepath.Join(filepath.Dir(name), im.File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_ = root.Remove(stem + ".assets")
	return nil
}
