package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// latestServer answers /releases/latest with a redirect to tag, or with 503
// while down is set, and counts the requests.
func latestServer(t *testing.T, tag string, down *atomic.Bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/releases/latest" || (down != nil && down.Load()) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Location", "/owner/repo/releases/tag/"+tag)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// at is a clock stopped at t.
func at(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestCheckNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current, want string
	}{
		{"v0.48.0", "v0.47.0", "v0.48.0"},
		{"v0.48.0", "0.47.0", "v0.48.0"},
		{"v0.47.0", "v0.47.0", ""},      // up to date
		{"v0.46.0", "v0.47.0", ""},      // a newer build installed
		{"", "v0.47.0", ""},             // never answered
		{"v0.48.0", "dev", ""},          // not a version
		{"garbage", "v0.47.0", ""},      // a cache someone edited
		{"v1.0.0", "v0.47.0", "v1.0.0"}, // a major release
	} {
		if got := (Check{Latest: c.latest}).Newer(c.current); got != c.want {
			t.Errorf("latest %q current %q: Newer = %q, want %q", c.latest, c.current, got, c.want)
		}
	}
}

func TestCheckStale(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		checked time.Time
		want    bool
	}{
		{"never checked", time.Time{}, true},
		{"an hour ago", now.Add(-time.Hour), false},
		{"just under a day", now.Add(-CheckInterval + time.Minute), false},
		{"a day ago", now.Add(-CheckInterval), true},
		{"a week ago", now.Add(-7 * CheckInterval), true},
		// A clock set back would otherwise hold the cache for as long as it
		// is wrong.
		{"in the future", now.Add(time.Hour), true},
	} {
		if got := (Check{Checked: c.checked}).Stale(now); got != c.want {
			t.Errorf("%s: Stale = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRefreshStoresTheLatestTag(t *testing.T) {
	srv, hits := latestServer(t, "v0.48.0", nil)
	path := filepath.Join(t.TempDir(), "nested", checkFile)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	got, err := Client{BaseURL: srv.URL}.Refresh(context.Background(), path, at(now))
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got.Latest != "v0.48.0" || !got.Checked.Equal(now) {
		t.Errorf("Refresh = %+v, want v0.48.0 checked at %v", got, now)
	}
	if kept := ReadCheck(path); kept.Latest != "v0.48.0" || !kept.Checked.Equal(now) {
		t.Errorf("kept %+v, want what Refresh returned", kept)
	}
	if hits.Load() != 1 {
		t.Errorf("requests = %d, want 1", hits.Load())
	}
	// No temporary file is left beside the cache; the lock file stays.
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.Name() != checkFile && e.Name() != checkFile+".lock" {
			t.Errorf("cache dir holds %s, want only %s and its lock", e.Name(), checkFile)
		}
	}
}

// An offline or rate-limited check is stamped, so the next launch does not
// try again until the interval has passed, and it drops the answer before
// it: a failed check shows no notice, even when an earlier one had found a
// newer release, until a check succeeds.
func TestFailedRefreshIsStampedAndShowsNoNotice(t *testing.T) {
	var down atomic.Bool
	srv, _ := latestServer(t, "v0.48.0", &down)
	path := filepath.Join(t.TempDir(), checkFile)
	first := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, at(first)); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}
	if ReadCheck(path).Newer("v0.47.0") != "v0.48.0" {
		t.Fatal("the successful check left no notice")
	}
	down.Store(true)
	later := first.Add(CheckInterval)
	got, err := Client{BaseURL: srv.URL}.Refresh(context.Background(), path, at(later))
	if err == nil {
		t.Fatal("Refresh against a failing server returned no error")
	}
	if got.Latest != "" || !got.Checked.Equal(later) {
		t.Errorf("after a failure: %+v, want no answer, stamped %v", got, later)
	}
	next := ReadCheck(path)
	if next.Stale(later.Add(time.Hour)) {
		t.Error("a failed check left the cache stale: the next launch would ask again at once")
	}
	if n := next.Newer("v0.47.0"); n != "" {
		t.Errorf("the launch after a failed check names %q, want no notice", n)
	}
}

// Launches that start together over one stale cache (several terminals
// opened at once) make one request between them: the first claims the
// check before sending it, and the rest find it claimed.
func TestOverlappingRefreshesMakeOneRequest(t *testing.T) {
	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		<-release // hold the first request while the others start
		w.Header().Set("Location", "/owner/repo/releases/tag/v0.48.0")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), checkFile)
	now := time.Now()
	done := make(chan error, 5)
	for range 5 {
		go func() {
			_, err := Client{BaseURL: srv.URL}.Refresh(context.Background(), path, at(now))
			done <- err
		}()
	}
	// Four return at once, having asked nothing; the fifth waits on the
	// server.
	for range 4 {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("a launch that found the check claimed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a launch waited on another's check")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("the claiming launch: %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("five overlapping launches made %d requests, want 1", hits.Load())
	}
	if got := ReadCheck(path).Latest; got != "v0.48.0" {
		t.Errorf("cached %q, want v0.48.0", got)
	}
}

// A lock held by a live launch is respected: no request while it holds it,
// and the check goes ahead once it lets go. A lock file left by a drsh that
// died holds no lock, since the OS dropped it with the process, so it never
// blocks a later launch and never has to be taken over.
func TestRefreshLock(t *testing.T) {
	srv, hits := latestServer(t, "v0.48.0", nil)
	path := filepath.Join(t.TempDir(), checkFile)
	release, ok := lock(path + ".lock")
	if !ok {
		t.Fatal("could not take the lock")
	}
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, time.Now); err != nil {
		t.Fatalf("Refresh under a held lock: %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("a held lock: %d requests, want 0", hits.Load())
	}
	release()
	// The file stays behind, as one left by a crashed drsh would.
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("lock file: %v", err)
	}
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, time.Now); err != nil {
		t.Fatalf("Refresh after the lock was let go: %v", err)
	}
	if hits.Load() != 1 || ReadCheck(path).Latest != "v0.48.0" {
		t.Errorf("released lock: %d requests, cached %q; want 1 and v0.48.0", hits.Load(), ReadCheck(path).Latest)
	}
}

// Two launches that read their clocks in one order and got the lock in the
// other made two requests: the second to lock saw the first's stamp as one
// from the future, which Stale counts as due. The time is taken under the
// lock, after the cache is read, so stamps follow the order of the claims.
func TestRefreshReadsTheClockUnderTheLock(t *testing.T) {
	srv, _ := latestServer(t, "v0.48.0", nil)
	path := filepath.Join(t.TempDir(), checkFile)
	reads := 0
	clock := func() time.Time {
		reads++
		if release, ok := lock(path + ".lock"); ok {
			release()
			t.Error("the clock was read without the lock held")
		}
		return time.Now()
	}
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, clock); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if reads != 1 {
		t.Errorf("clock read %d times, want once", reads)
	}
}

// Launches claiming in the reverse of the order they started, each reading
// a clock that only moves forward, make one request between them.
func TestOutOfOrderClaimsMakeOneRequest(t *testing.T) {
	srv, hits := latestServer(t, "v0.48.0", nil)
	path := filepath.Join(t.TempDir(), checkFile)
	base := time.Now()
	var tick atomic.Int64
	clock := func() time.Time { return base.Add(time.Duration(tick.Add(1)) * time.Millisecond) }
	// The later launch's start: its clock reading is reserved before the
	// earlier one claims.
	early := clock()
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, clock); err != nil {
		t.Fatal(err)
	}
	if _, err := (Client{BaseURL: srv.URL}).Refresh(context.Background(), path, clock); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests, want 1", hits.Load())
	}
	// The same pair with the time taken before the lock is what went
	// wrong: a stamp after the reading counts as due.
	if !ReadCheck(path).Stale(early) {
		t.Error("expected a stamp later than an earlier reading to count as due; the test no longer pins the failure")
	}
}

// A check another launch made since this one read the cache is not made
// again.
func TestRefreshSkipsAFreshCache(t *testing.T) {
	srv, hits := latestServer(t, "v0.49.0", nil)
	path := filepath.Join(t.TempDir(), checkFile)
	now := time.Now()
	if err := writeCheck(path, Check{Checked: now.Add(-time.Minute), Latest: "v0.48.0"}); err != nil {
		t.Fatal(err)
	}
	got, err := Client{BaseURL: srv.URL}.Refresh(context.Background(), path, at(now))
	if err != nil || hits.Load() != 0 || got.Latest != "v0.48.0" {
		t.Errorf("fresh cache: %+v, err %v, %d requests; want the cached v0.48.0 and none", got, err, hits.Load())
	}
}

// A cache that cannot be parsed reads as never checked, which the next
// launch then repairs, rather than as an error anyone sees.
func TestReadCheckToleratesABrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), checkFile)
	if got := ReadCheck(path); !got.Stale(time.Now()) || got.Latest != "" {
		t.Errorf("missing file: %+v, want the zero, stale check", got)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadCheck(path); !got.Stale(time.Now()) || got.Latest != "" {
		t.Errorf("broken file: %+v, want the zero, stale check", got)
	}
}

// The background check must give up on its own: a server that never answers
// cannot hold a goroutine for the life of the session.
func TestRefreshGivesUpOnASilentServer(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(func() { close(release); srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Client{BaseURL: srv.URL}.Refresh(ctx, filepath.Join(t.TempDir(), checkFile), at(start))
	if err == nil {
		t.Fatal("Refresh against a silent server returned no error")
	}
	if waited := time.Since(start); waited > checkTimeout+time.Second {
		t.Errorf("Refresh waited %v, longer than its own timeout", waited)
	}
}
