package limit

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// StoreFile is the saved limits' file name in the user cache directory.
const StoreFile = "limits.json"

// MaxAge is how long a saved limit is trusted. A provider's limit is not
// fixed (a plan changes, a free tier resets), and a hint a day old that
// still holds costs one burst of 429s to relearn.
const MaxAge = 24 * time.Hour

// Store keeps, between runs, the limits 429s lowered: a drsh run makes about
// twenty model calls, so a limit learned in one mostly sees its first burst
// of 429s, and without memory every run hit that same burst first. Each
// resource is one entry, keyed by Key, holding nothing about the question,
// the plan or the results.
//
// The file is a cache: losing it costs one burst of 429s. A missing,
// unreadable or broken file reads as no entries, and a write that fails is
// dropped, as the update check's file is. Concurrent drsh processes may lose
// each other's update (last writer wins), which a hint that expires in a day
// can afford.
type Store struct {
	// Path is the file; "" keeps nothing.
	Path string
	// Now is the wall clock when nil.
	Now func() time.Time
}

// storeMu makes each change to the file one read, check and write within
// the process: a run's decreases are saved from the goroutines that saw
// them, outside the limiter's lock, and two that overlapped could each read
// the old file and the later rename win, saving 6 over the 2 an overlapping
// decrease had just saved. Other processes may still overwrite each other
// (see Store).
var storeMu sync.Mutex

// Entry is one resource's saved limit.
type Entry struct {
	Limit   int       `json:"limit"`
	Updated time.Time `json:"updated"`
}

// DefaultPath is the store in the user's cache directory, next to the
// update check's file.
func DefaultPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "deep-research", StoreFile), nil
}

func (s Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s Store) read() map[string]Entry {
	out := map[string]Entry{}
	if s.Path == "" {
		return out
	}
	b, err := os.ReadFile(s.Path)
	// A file holding null decodes to a nil map, which Set would write into.
	if err != nil || json.Unmarshal(b, &out) != nil || out == nil {
		return map[string]Entry{}
	}
	return out
}

// Get is key's entry, when there is one younger than MaxAge.
func (s Store) Get(key string) (Entry, bool) {
	e, ok := s.read()[key]
	if !ok || e.Limit < 1 {
		return Entry{}, false
	}
	age := s.now().Sub(e.Updated)
	if age < 0 || age > MaxAge {
		return Entry{}, false
	}
	return e, true
}

// Set saves n as key's limit; n < 1 removes the entry.
func (s Store) Set(key string, n int) {
	if s.Path == "" {
		return
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	s.setLocked(key, n)
}

// Lower saves n as key's limit, or keeps a saved entry already below it: it
// never raises one. Either way the entry's age starts over, as a 429 just
// confirmed it.
func (s Store) Lower(key string, n int) {
	if s.Path == "" {
		return
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	if e, ok := s.Get(key); ok && e.Limit < n {
		n = e.Limit
	}
	s.setLocked(key, n)
}

// Raise replaces key's entry with n (n < 1 removes it), but only while the
// entry is still opened, the one a run started from: a clean run's step up
// must not undo a decrease another run in this process saved meanwhile,
// or a newer entry's age.
func (s Store) Raise(key string, opened Entry, n int) {
	if s.Path == "" {
		return
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	cur, ok := s.Get(key)
	if !ok || cur.Limit != opened.Limit || !cur.Updated.Equal(opened.Updated) {
		return
	}
	s.setLocked(key, n)
}

func (s Store) setLocked(key string, n int) {
	all := s.read()
	now := s.now()
	for k, e := range all {
		// Expired entries are dropped while the file is being written anyway.
		if now.Sub(e.Updated) > MaxAge {
			delete(all, k)
		}
	}
	if n < 1 {
		delete(all, key)
	} else {
		all[key] = Entry{Limit: n, Updated: now}
	}
	_ = s.write(all)
}

// write replaces the file in one rename, so a reader never sees half of it.
func (s Store) write(all map[string]Entry) error {
	if len(all) == 0 {
		err := os.Remove(s.Path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), StoreFile+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path)
}

// Key is a resource's entry name: kind ("model", "search"), where the calls
// go, and what they ask for. where is a URL reduced by Endpoint, a harness,
// or a transport's name.
func Key(kind, where, what string) string {
	return kind + " " + where + " " + what
}

// Endpoint is u reduced to scheme, host, port and path: no userinfo, query
// or fragment, so no credential a URL carries is ever written.
func Endpoint(u string) string {
	p, err := url.Parse(strings.TrimSpace(u))
	if err != nil || p.Host == "" {
		return ""
	}
	return p.Scheme + "://" + p.Host + strings.TrimSuffix(p.Path, "/")
}

// Remembered is a run's limiter for one resource tied to its saved entry:
// it starts from the entry, saves a lowered limit the moment it falls, and
// at the run's end raises the entry by one when the run saw no 429.
type Remembered struct {
	*Limiter
	store Store
	key   string
	// saved is the limit of the entry the run started from, opened; 0 for
	// none.
	saved  int
	opened Entry
	// top is the limit at which an entry stops mattering: the ceiling of a
	// run at the configured concurrency.
	top int
}

// Open starts the limiter o describes for the resource key, at the least of
// its own start and key's saved limit. top is the ceiling a run at the
// configured concurrency has, where a recovered entry is removed: a run
// throttled by its own lower setting has a lower one, and removing the entry
// at that would send the next default run into the same 429s. With a saved
// limit below where it would have started, notice is given that change
// before any call.
func Open(store Store, key string, top int, o Options, notice func(Change)) *Remembered {
	r := &Remembered{store: store, key: key, top: max(top, o.Ceiling, 1)}
	ceiling := max(o.Ceiling, 1)
	start := o.Start
	if start <= 0 || start > ceiling {
		start = ceiling
	}
	var since time.Duration
	if e, ok := store.Get(key); ok {
		r.saved, r.opened = e.Limit, e
		since = store.now().Sub(e.Updated)
		o.Start = min(start, e.Limit)
	}
	save := o.Save
	o.Save = func(c Change) {
		// A 429 at the floor lowers nothing: its cooldown and its event
		// stand, but a run held at 1 by its own setting must not save 1
		// for runs that start higher. Saved at once, not behind the
		// change's event (Options.Save).
		if c.Reason == ReasonRateLimited && c.To < c.From {
			r.lowered(c.To)
		}
		if save != nil {
			save(c)
		}
	}
	r.Limiter = New(o)
	if r.saved > 0 && r.saved < start && notice != nil {
		notice(Change{Resource: o.Name, From: start, To: r.saved, Reason: ReasonSaved, Since: since})
	}
	return r
}

// lowered saves n at once, so a run cancelled or killed after the 429 still
// leaves it for the next. It never raises an entry: a run that a lower
// --concurrency held under the saved limit learned nothing above it.
func (r *Remembered) lowered(n int) {
	r.store.Lower(r.key, n)
}

// Close settles the entry once the run is over. A run with no call to the
// resource leaves it alone, as does one with a 429 (it was saved when the
// limit fell). A clean run that started from the saved limit raises it by
// one, one step of additive increase per run, and removes it once that
// reaches top. A run started below the entry by its own lower
// setting says nothing about the entry, and leaves it, as does one whose
// entry another run (a serve page's question about an older report, a
// second launch) changed after it started.
func (r *Remembered) Close() {
	if r == nil {
		return
	}
	st := r.Stats()
	// A run lowered below its saved limit after it started (Lower) ran
	// under it, as a run started there does, and learned nothing above it.
	if !st.Used || st.RateLimited > 0 || r.saved == 0 || st.Start != r.saved || st.Ceiling < r.saved {
		return
	}
	next := r.saved + 1
	if next >= r.top {
		next = 0
	}
	r.store.Raise(r.key, r.opened, next)
}
