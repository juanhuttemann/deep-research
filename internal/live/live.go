// Package live is the spool through which drsh serve watches runs it did not
// start: a research run under --jsonl, with live_runs on, copies its events
// to <dir>/<id>.jsonl beside a manifest, <id>.json, that says what it asks
// and where its reports go, and holds an OS lock on <id>.lock for as long as
// it runs. The lock, not a pid, says whether the run is live: a pid can be
// reused, and a lock goes with its process however that process ends.
//
// The harness that started the run needs no change: drsh writes the copy,
// and stdout stays as it was. It imports only the standard library and
// x/sys, as both cli (the writer) and web (the reader) use it.
package live

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// PruneAge is how long an ended run stays in the spool after its last
// event: long enough for the page to still open the finished run, short
// enough that the folder does not keep every question asked.
const PruneAge = 24 * time.Hour

// ErrUnsupported is Start's error on a platform with no file lock to tell a
// live run from one that ended.
var ErrUnsupported = errors.New("live runs need a file lock this platform does not have")

// Manifest is what the spool says of a run beside its events.
type Manifest struct {
	ID  string `json:"id"`
	PID int    `json:"pid"`
	// Reports is the absolute folder the run writes its files to, which
	// serve opens to show the finished run.
	Reports  string    `json:"reports"`
	Question string    `json:"question"`
	Started  time.Time `json:"started"`
}

// Entry is a run in the spool.
type Entry struct {
	Manifest
	// Live is whether the run's process still holds its lock.
	Live bool `json:"live"`
	// Modified is when the run last wrote an event.
	Modified time.Time `json:"modified"`
}

// idPattern is a spool id: 32 hex digits, so it can never name a path.
var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidID reports whether id can be a run's in the spool.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Dir is the spool folder, ~/.deep-research/live, beside the run history.
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".deep-research", "live"), nil
}

// Spool is a run's copy of its events, written as the run goes.
type Spool struct {
	mu     sync.Mutex
	id     string
	events *os.File
	lock   *os.File
	unlock func()
	failed bool
}

// Start registers a run in dir and returns its spool: the lock first, so
// the run is live before anyone can see it, then the events file, then the
// manifest, which is what makes it listed. Ended runs older than PruneAge
// go first.
func Start(dir string, m Manifest) (*Spool, error) {
	if !canLock {
		return nil, ErrUnsupported
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	Prune(dir, time.Now(), PruneAge)
	reports, err := filepath.Abs(m.Reports)
	if err != nil {
		return nil, err
	}
	m.Reports, m.ID, m.PID = reports, newID(), os.Getpid()
	if m.Started.IsZero() {
		m.Started = time.Now()
	}
	s := &Spool{id: m.ID}
	if s.lock, err = os.OpenFile(filepath.Join(dir, m.ID+".lock"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600); err != nil {
		return nil, err
	}
	unlock, ok := lockFile(s.lock)
	if !ok {
		_ = s.lock.Close()
		return nil, fmt.Errorf("lock %s: taken", s.lock.Name())
	}
	s.unlock = unlock
	if s.events, err = os.OpenFile(filepath.Join(dir, m.ID+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		s.release(dir)
		return nil, err
	}
	if err := writeManifest(dir, m); err != nil {
		_ = s.events.Close()
		s.release(dir)
		return nil, err
	}
	return s, nil
}

// release lets go of a spool that never got its manifest, and its files.
func (s *Spool) release(dir string) {
	s.unlock()
	_ = s.lock.Close()
	_ = os.Remove(filepath.Join(dir, s.id+".jsonl"))
	_ = os.Remove(filepath.Join(dir, s.id+".lock"))
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// writeManifest writes m whole or not at all: a reader listing the spool
// meanwhile must never find half a manifest.
func writeManifest(dir string, m Manifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, m.ID+".json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, m.ID+".json")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ID is the run's id in the spool.
func (s *Spool) ID() string { return s.id }

// Write appends p to the run's events. After one write fails it drops the
// rest without trying: the copy is for watching, and a run must never stop
// or slow down over it.
func (s *Spool) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return len(p), nil
	}
	if _, err := s.events.Write(p); err != nil {
		s.failed = true
		return len(p), err
	}
	return len(p), nil
}

// Close ends the run in the spool: its events file is closed and its lock
// let go, which is what says it ended. The files stay for a page to open
// the finished run, until Prune.
func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.events.Close()
	s.unlock()
	if cerr := s.lock.Close(); err == nil {
		err = cerr
	}
	return err
}

// List is every run in dir, newest first. A missing dir lists none.
func List(dir string) ([]Entry, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, f := range files {
		id, ok := manifestID(f.Name())
		if !ok || !f.Type().IsRegular() {
			continue
		}
		if e, err := Find(dir, id); err == nil {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return b.Started.Compare(a.Started) })
	return out, nil
}

func manifestID(name string) (string, bool) {
	id, ok := strings.CutSuffix(name, ".json")
	return id, ok && ValidID(id)
}

// Find is the run id in dir. A manifest whose reports folder is not
// absolute, or that names another id, is not a run the spool wrote.
func Find(dir, id string) (Entry, error) {
	if !ValidID(id) {
		return Entry{}, fs.ErrNotExist
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return Entry{}, err
	}
	var e Entry
	if err := json.Unmarshal(data, &e.Manifest); err != nil {
		return Entry{}, err
	}
	if e.ID != id || !filepath.IsAbs(e.Reports) {
		return Entry{}, fmt.Errorf("%s: not a spooled run", id)
	}
	fi, err := os.Stat(filepath.Join(dir, id+".jsonl"))
	if err != nil {
		return Entry{}, err
	}
	e.Modified, e.Live = fi.ModTime(), Live(dir, id)
	return e, nil
}

// Live reports whether run id's process still holds its lock.
func Live(dir, id string) bool {
	if !canLock || !ValidID(id) {
		return false
	}
	f, err := os.OpenFile(filepath.Join(dir, id+".lock"), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	unlock, ok := lockFile(f)
	if ok {
		unlock()
	}
	return !ok
}

// Events opens run id's events for reading from the start.
func Events(dir, id string) (*os.File, error) {
	if !ValidID(id) {
		return nil, fs.ErrNotExist
	}
	return os.Open(filepath.Join(dir, id+".jsonl"))
}

// Prune deletes the ended runs whose last event is older than age at now:
// the manifest first, so a run is never listed with its events gone. A live
// run stays, however old.
func Prune(dir string, now time.Time, age time.Duration) {
	entries, err := List(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Live || now.Sub(e.Modified) < age {
			continue
		}
		if os.Remove(filepath.Join(dir, e.ID+".json")) != nil {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.ID+".jsonl"))
		_ = os.Remove(filepath.Join(dir, e.ID+".lock"))
	}
}
