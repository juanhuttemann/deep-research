package kb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// counting is testDecode that counts its calls: a warm index decodes
// nothing it already has.
type counting struct{ n atomic.Int64 }

func (c *counting) decode(data []byte) (Record, error) {
	c.n.Add(1)
	return testDecode(data)
}

func cachedSearch(t *testing.T, a Base, q string) *SearchResult {
	t.Helper()
	res, err := a.SearchFiltered(context.Background(), q, 10, Filter{})
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	if res.Notice != "" {
		t.Fatalf("search %q fell back: %s", q, res.Notice)
	}
	return res
}

func TestWarmIndexDecodesOnlyWhatChanged(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "quartz vein", "https://a.example/"))
	writeRun(t, filepath.Join(root, "b.json"), run("q", day(2), "quartz sand", "https://b.example/"))
	if err := os.WriteFile(filepath.Join(root, "junk.json"), []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &counting{}
	a := Base{Root: root, Decode: c.decode}
	cachedSearch(t, a, "quartz")
	if got := c.n.Load(); got != 3 {
		t.Fatalf("cold search decoded %d files, want 3", got)
	}
	res := cachedSearch(t, a, "quartz")
	if got := c.n.Load(); got != 3 {
		t.Errorf("warm search decoded %d more files, want none", got-3)
	}
	if len(res.Results) != 2 || len(res.Skipped) != 1 || res.Skipped[0].Reason != SkipNotARun {
		t.Errorf("warm search: %d results, skipped %v", len(res.Results), res.Skipped)
	}
}

// A rewrite to the same size with the old mtime put back is still seen:
// the index trusts digests, never stat.
func TestSameSizeRewriteWithRestoredMtimeIsSeen(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.json")
	writeRun(t, path, run("q", day(1), "basalt", "https://a.example/"))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "basalt")
	writeRun(t, path, run("q", day(1), "gabbro", "https://a.example/"))
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(path); after.Size() != info.Size() {
		t.Fatalf("fixture sizes differ: %d, %d", info.Size(), after.Size())
	}
	if res := cachedSearch(t, a, "gabbro"); len(res.Results) != 1 {
		t.Errorf("the rewritten text was not found")
	}
	if res := cachedSearch(t, a, "basalt"); len(res.Results) != 0 {
		t.Errorf("the old text is still found")
	}
}

func TestDeletedRunLeavesTheIndex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.json")
	writeRun(t, path, run("q", day(1), "pumice", "https://a.example/"))
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "pumice")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if res := cachedSearch(t, a, "pumice"); len(res.Results) != 0 {
		t.Errorf("a deleted run is still found")
	}
	checkConsistent(t, root)
}

// checkConsistent opens the root's index file and checks that no text row
// outlived its source.
func checkConsistent(t *testing.T, root string) {
	t.Helper()
	db := indexDB(t, root)
	for what, q := range map[string]string{
		"text rows without a source": `SELECT count(*) FROM sources_fts f LEFT JOIN sources s ON s.id = f.rowid WHERE s.id IS NULL`,
		"sources without text":       `SELECT count(*) FROM sources s LEFT JOIN sources_fts f ON f.rowid = s.id WHERE f.rowid IS NULL`,
		"sources without a run":      `SELECT count(*) FROM sources s LEFT JOIN artifacts a ON a.path = s.path WHERE a.path IS NULL`,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("index has %d %s", n, what)
		}
	}
}

// indexDB opens root's index file directly, for a test to look inside.
func indexDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	canonical, err := resolveRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	db, _, err := openDisk(canonical)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func indexFile(t *testing.T, root string) string {
	t.Helper()
	canonical, err := resolveRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	path, err := indexPath(canonical)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// indexedWith counts the indexed sources whose text says word.
func indexedWith(t *testing.T, root, word string) int {
	t.Helper()
	var n int
	if err := indexDB(t, root).QueryRow(`SELECT count(*) FROM sources_fts WHERE sources_fts MATCH ?`, `body : "`+word+`"`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDamagedIndexFileFallsBackToMemory(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "obsidian", "https://a.example/"))
	path := indexFile(t, root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), "obsidian", 10, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 1 || !strings.Contains(res.Notice, path) {
		t.Fatalf("results %d, notice %q: want the hit and a note naming the file", len(res.Results), res.Notice)
	}
	if data, _ := os.ReadFile(path); !strings.HasPrefix(string(data), "not a database") {
		t.Error("the damaged file was changed; it must be left for the user")
	}
}

func TestUnwritableCacheFolderFallsBackToMemory(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("needs unix permissions that bind this user")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	was := cacheDir
	cacheDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { cacheDir = was })
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "chert", "https://a.example/"))
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), "chert", 10, Filter{})
	if err != nil || len(res.Results) != 1 || res.Notice == "" {
		t.Fatalf("err %v, %d results, notice %q: want the hit and a note", err, len(res.Results), res.Notice)
	}
}

func TestSQLErrorsAreNotCacheFailures(t *testing.T) {
	db, err := openMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec(`SELECT * FROM no_such_table`)
	if err == nil || cacheFailure(err) {
		t.Fatalf("a bad statement (%v) would fall back to memory, where it fails again", err)
	}
}

// The lock is taken before the listing: a second search waits for the
// first's transaction, then lists the folder as it is after the first
// commits. A run added while the second waits is in its answer, which it
// could not be had it listed before waiting.
func TestSecondSearchWaitsThenListsAfresh(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "marl", "https://a.example/"))
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "marl")
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(2), "marl clay", "https://a.example/"))
	held, release := make(chan struct{}), make(chan struct{})
	var once, closeOnce sync.Once
	afterRead = func(string) { once.Do(func() { close(held); <-release }) }
	free := func() { closeOnce.Do(func() { close(release) }) }
	first, second := make(chan *SearchResult, 1), make(chan *SearchResult, 1)
	t.Cleanup(func() { free(); <-first; afterRead = nil })
	go func() {
		res, _ := a.SearchFiltered(context.Background(), "marl", 10, Filter{})
		first <- res
	}()
	<-held
	go func() {
		res, _ := a.SearchFiltered(context.Background(), "loess", 10, Filter{})
		second <- res
	}()
	select {
	case <-second:
		t.Fatal("the second search did not wait for the first one's transaction")
	case <-time.After(300 * time.Millisecond):
	}
	writeRun(t, filepath.Join(root, "b.json"), run("q", day(3), "loess", "https://b.example/"))
	free()
	res := <-first
	first <- res
	if res == nil || len(res.Results) != 1 {
		t.Fatalf("first search: %+v", res)
	}
	if res := <-second; res == nil || res.Notice != "" || len(res.Results) != 1 {
		t.Fatalf("second search: %+v, want the run added while it waited, found on disk", res)
	}
	checkConsistent(t, root)
}

// TestHelperSearch is a second process for TestOtherProcessWaitsForTheLock:
// it runs one search when the parent sets the environment.
func TestHelperSearch(t *testing.T) {
	root := os.Getenv("KB_HELPER_ROOT")
	if root == "" {
		t.Skip("run by TestOtherProcessWaitsForTheLock")
	}
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), os.Getenv("KB_HELPER_QUERY"), 10, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("results=%d notice=%q\n", len(res.Results), res.Notice)
}

// Another drsh is another process: SQLite's file lock, not anything in
// this process, must make it wait.
func TestOtherProcessWaitsForTheLock(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "marl", "https://a.example/"))
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "marl")
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(2), "marl clay", "https://a.example/"))
	held, release := make(chan struct{}), make(chan struct{})
	var once, closeOnce sync.Once
	afterRead = func(string) { once.Do(func() { close(held); <-release }) }
	free := func() { closeOnce.Do(func() { close(release) }) }
	first := make(chan error, 1)
	t.Cleanup(func() { free(); <-first; afterRead = nil })
	go func() {
		_, err := a.SearchFiltered(context.Background(), "marl", 10, Filter{})
		first <- err
	}()
	<-held
	cache, _ := cacheDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSearch$", "-test.count=1")
	cmd.Env = append(os.Environ(), "KB_HELPER_ROOT="+root, "KB_HELPER_QUERY=loess", "KB_HELPER_CACHE="+cache)
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the other process did not wait (%v): %s", err, out.String())
	case <-time.After(400 * time.Millisecond):
	}
	writeRun(t, filepath.Join(root, "b.json"), run("q", day(3), "loess", "https://b.example/"))
	free()
	err := <-first
	first <- err
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("other process: %v: %s", err, out.String())
	}
	if !strings.Contains(out.String(), `results=1 notice=""`) {
		t.Fatalf("other process: %s, want the run added while it waited, found on disk", out.String())
	}
}

// A search stopped after it has written keeps none of it: the index still
// holds the runs as they were before, with no stray rows, and the next
// search brings it up to date.
func TestStoppedReconciliationRollsBack(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		writeRun(t, filepath.Join(root, n+".json"), run("q", day(1), "tuff "+n, "https://"+n+".example/"))
	}
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "tuff")
	for _, n := range []string{"a", "b", "c"} {
		writeRun(t, filepath.Join(root, n+".json"), run("q", day(2), "scoria "+n, "https://"+n+".example/"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	afterWrite = func(string) { cancel() }
	_, err := a.SearchFiltered(ctx, "scoria", 10, Filter{})
	afterWrite = nil
	if err == nil {
		t.Fatal("a search stopped mid-write succeeded")
	}
	if n, m := indexedWith(t, root, "tuff"), indexedWith(t, root, "scoria"); n != 3 || m != 0 {
		t.Fatalf("after the stop the index has %d old and %d new texts, want 3 and 0", n, m)
	}
	checkConsistent(t, root)
	if res := cachedSearch(t, a, "scoria"); len(res.Results) != 3 {
		t.Errorf("the next search found %d rewritten runs, want 3", len(res.Results))
	}
	checkConsistent(t, root)
}

func TestIndexFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows takes the cache folder's ACL; Go reports no unix modes there")
	}
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "jasper", "https://a.example/"))
	cachedSearch(t, Base{Root: root, Decode: testDecode}, "jasper")
	path := indexFile(t, root)
	for _, p := range []string{path, filepath.Dir(path)} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got&0o077 != 0 {
			t.Errorf("%s is %o, want it private", p, got)
		}
	}
}

// A run folder that turns unreadable leaves the answer, and comes back
// when it is readable again.
func TestUnreadableChildFolderComesBack(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("needs unix permissions that bind this user")
	}
	root := t.TempDir()
	child := filepath.Join(root, "pi-run")
	writeRun(t, filepath.Join(child, "a.json"), run("q", day(1), "flint", "https://a.example/"))
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "flint")
	if err := os.Chmod(child, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(child, 0o755) })
	res := cachedSearch(t, a, "flint")
	if len(res.Results) != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != SkipUnreadable {
		t.Fatalf("unreadable: %d results, skipped %v", len(res.Results), res.Skipped)
	}
	if err := os.Chmod(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := cachedSearch(t, a, "flint"); len(res.Results) != 1 {
		t.Errorf("readable again: %d results, want 1", len(res.Results))
	}
}

// An index path that cannot be opened as a database (here a folder stands
// there) fails the disk attempt wherever it does, and the search goes on in
// memory and says so. A file made read-only is not this case: the search
// makes the folder and file private, and writable by their owner, again.
func TestUnopenableIndexFallsBackToMemory(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "agate", "https://a.example/"))
	if err := os.MkdirAll(indexFile(t, root), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := Base{Root: root, Decode: testDecode}.SearchFiltered(context.Background(), "agate", 10, Filter{})
	if err != nil || len(res.Results) != 1 || res.Notice == "" {
		t.Fatalf("err %v, %d results, notice %q: want the hit and a note", err, len(res.Results), res.Notice)
	}
}

// An index whose own record is not this code's (a schema it does not
// know) is not read: the search goes on in memory.
func TestForeignSchemaRecordFallsBackToMemory(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "beryl", "https://a.example/"))
	a := Base{Root: root, Decode: testDecode}
	cachedSearch(t, a, "beryl")
	if _, err := indexDB(t, root).Exec(`UPDATE meta SET value = '999' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	res, err := a.SearchFiltered(context.Background(), "beryl", 10, Filter{})
	if err != nil || len(res.Results) != 1 || res.Notice == "" {
		t.Fatalf("err %v, %d results, notice %q: want the hit and a note", err, len(res.Results), res.Notice)
	}
}

// Two searches meeting a missing index both get it: one creates the file
// through SQLite and the other waits its turn, and neither falls back.
func TestColdIndexCreatedByTwoSearchesAtOnce(t *testing.T) {
	root := t.TempDir()
	for i := range 20 {
		writeRun(t, filepath.Join(root, fmt.Sprintf("r%d.json", i)), run("q", day(1+i%5), "garnet schist", fmt.Sprintf("https://p%d.example/", i)))
	}
	a := Base{Root: root, Decode: testDecode}
	var wg sync.WaitGroup
	results := make([]*SearchResult, 4)
	for i := range results {
		wg.Go(func() {
			res, err := a.SearchFiltered(context.Background(), "garnet", 50, Filter{})
			if err != nil {
				t.Error(err)
			}
			results[i] = res
		})
	}
	wg.Wait()
	for i, res := range results {
		if res == nil || res.Notice != "" || len(res.Results) != 20 {
			t.Errorf("search %d: %+v", i, res)
		}
	}
	checkConsistent(t, root)
}

func TestIgnoredHelpersAreCachedByDigest(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "feldspar vein", "https://a.example/"))
	if err := os.WriteFile(filepath.Join(root, "plan2.json"), []byte(`{"helper":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &counting{}
	a := Base{Root: root, Decode: c.decode}
	res := cachedSearch(t, a, "feldspar")
	if got := c.n.Load(); got != 2 || len(res.Results) != 1 || len(res.Skipped) != 0 || res.Unread != 0 {
		t.Fatalf("cold search: decoded=%d results=%d skipped=%v unread=%d", got, len(res.Results), res.Skipped, res.Unread)
	}
	var state string
	if err := indexDB(t, root).QueryRow(`SELECT state FROM artifacts WHERE path = 'plan2.json'`).Scan(&state); err != nil || state != stateIgnored {
		t.Fatalf("artifacts state = %q (%v), want %q", state, err, stateIgnored)
	}
	// Warm search reuses the cached digest without re-decoding or reporting a skip.
	res = cachedSearch(t, a, "feldspar")
	if got := c.n.Load(); got != 2 || len(res.Results) != 1 || len(res.Skipped) != 0 {
		t.Errorf("warm search: decoded=%d results=%d skipped=%v", got, len(res.Results), res.Skipped)
	}
}

func TestIgnoredHelperRewritesInvalidateCache(t *testing.T) {
	root := t.TempDir()
	runPath := filepath.Join(root, "a.json")
	helperPath := filepath.Join(root, "plan2.json")
	writeRun(t, runPath, run("q", day(1), "feldspar vein", "https://a.example/"))
	if err := os.WriteFile(helperPath, []byte(`{"helper":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &counting{}
	a := Base{Root: root, Decode: c.decode}
	cachedSearch(t, a, "feldspar")
	// Overwriting the ignored file with unrelated JSON invalidates the cached state.
	if err := os.WriteFile(helperPath, []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := cachedSearch(t, a, "feldspar")
	if got := c.n.Load(); got != 3 || len(res.Skipped) != 1 || res.Skipped[0].Path != "plan2.json" || res.Skipped[0].Reason != SkipNotARun {
		t.Errorf("after rewrite: decoded=%d skipped=%v, want 3 and plan2.json not_a_run", got, res.Skipped)
	}
	// Overwriting a previously indexed run with a helper removes its sources cleanly.
	if err := os.WriteFile(runPath, []byte(`{"helper":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := cachedSearch(t, a, "feldspar"); len(res.Results) != 0 {
		t.Errorf("after replacing run with helper: got %d results, want 0", len(res.Results))
	}
	checkConsistent(t, root)
}

func TestShowFullIDSkipsIndexAndOtherFiles(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "a.json")
	writeRun(t, pathA, run("q", day(1), "granite", "https://a.example/"))
	writeRun(t, filepath.Join(root, "b.json"), run("q", day(2), "basalt", "https://b.example/"))
	data, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	fullID := captureID("a.json", digest(data), "https://a.example/")
	c := &counting{}
	got, err := Base{Root: root, Decode: c.decode}.Show(context.Background(), fullID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Capture == nil || got.Capture.ID != fullID || got.Capture.ShortID != shortID(fullID) {
		t.Fatalf("capture = %+v", got.Capture)
	}
	if c.n.Load() != 1 {
		t.Errorf("full-ID show decoded %d files, want 1", c.n.Load())
	}
	if _, err := os.Stat(indexFile(t, root)); !os.IsNotExist(err) {
		t.Errorf("full-ID show created or touched the index file: %v", err)
	}
}

func TestShowShortIDResolvesOnColdIndexAndAmbiguousPrefix(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "a.json")
	pathB := filepath.Join(root, "b.json")
	writeRun(t, pathA, run("q1", day(1), "quartz", "https://a.example/"))
	writeRun(t, pathB, run("q2", day(2), "mica", "https://b.example/"))
	dataA, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	fullA := captureID("a.json", digest(dataA), "https://a.example/")
	shortA := shortID(fullA)

	// Cold index: Show builds the index on demand and resolves the short ID.
	a := Base{Root: root, Decode: testDecode}
	got, err := a.Show(context.Background(), shortA[:minShortIDPrefix])
	if err != nil || got.Notice != "" {
		t.Fatalf("cold short-ID show: %v (notice %q)", err, got.Notice)
	}
	if got.Capture.ID != fullA || got.Capture.ShortID != shortA {
		t.Fatalf("capture = (%q, %q), want (%q, %q)", got.Capture.ID, got.Capture.ShortID, fullA, shortA)
	}

	// Simulate an 8-char prefix collision in the warm SQLite index without
	// changing the files on disk, so reconcile keeps both rows intact.
	db := indexDB(t, root)
	if _, err := db.Exec(`UPDATE sources SET short_id = 'deadbeef1111' WHERE path = 'a.json'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sources SET short_id = 'deadbeef2222' WHERE path = 'b.json'`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Show(context.Background(), "deadbeef"); code(err) != CodeAmbiguousID || !strings.Contains(err.Error(), "deadbeef1111") || !strings.Contains(err.Error(), "deadbeef2222") {
		t.Fatalf("ambiguous prefix = %v, want ambiguous_id naming both short IDs", err)
	}
	// A 9-char prefix disambiguates and still verifies a.json via os.Root.
	got, err = a.Show(context.Background(), "deadbeef1")
	if err != nil || got.Capture == nil || got.Capture.ID != fullA {
		t.Fatalf("disambiguated prefix = %+v, %v; want %q", got, err, fullA)
	}
}

func TestShowShortIDFallsBackToMemoryOnDamagedIndex(t *testing.T) {
	root := t.TempDir()
	pathA := filepath.Join(root, "a.json")
	writeRun(t, pathA, run("q", day(1), "obsidian", "https://a.example/"))
	dataA, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	fullA := captureID("a.json", digest(dataA), "https://a.example/")
	shortA := shortID(fullA)

	idx := indexFile(t, root)
	if err := os.MkdirAll(filepath.Dir(idx), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idx, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Base{Root: root, Decode: testDecode}.Show(context.Background(), shortA[:minShortIDPrefix])
	if err != nil {
		t.Fatalf("show on damaged index: %v", err)
	}
	if got.Capture == nil || got.Capture.ID != fullA || !strings.Contains(got.Notice, idx) {
		t.Fatalf("capture=%+v notice=%q, want %q and notice naming %s", got.Capture, got.Notice, fullA, idx)
	}
}

func TestSchemaUpgradeRebuildsNewCacheVersionWithShortIDs(t *testing.T) {
	root := t.TempDir()
	writeRun(t, filepath.Join(root, "a.json"), run("q", day(1), "andesite", "https://a.example/"))
	newPath := indexFile(t, root)
	oldPath := strings.Replace(newPath, fmt.Sprintf("v%d-", schemaVersion), fmt.Sprintf("v%d-", schemaVersion-1), 1)
	if oldPath == newPath {
		t.Fatalf("index path %q did not carry v%d-", newPath, schemaVersion)
	}
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("old v3 schema bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := cachedSearch(t, Base{Root: root, Decode: testDecode}, "andesite")
	if len(res.Results) != 1 || res.Results[0].Best.ShortID == nil {
		t.Fatalf("search after upgrade = %+v", res.Results)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new cache file %s missing: %v", newPath, err)
	}
	var sid string
	if err := indexDB(t, root).QueryRow(`SELECT short_id FROM sources WHERE path = 'a.json'`).Scan(&sid); err != nil || sid != *res.Results[0].Best.ShortID {
		t.Fatalf("indexed short_id = %q (%v), want %q", sid, err, *res.Results[0].Best.ShortID)
	}
	if got, err := os.ReadFile(oldPath); err != nil || string(got) != "old v3 schema bytes" {
		t.Errorf("old cache file was altered: %q (%v)", string(got), err)
	}
}

// Runs of one origin hold the same pages. A second in the index, even left
// out of the results, changed which of the other pages ranked first.
func TestOneRunOfAnOriginIsRanked(t *testing.T) {
	root := t.TempDir()
	twin := run("rescued", day(2), "barnacles on the rock", "https://b.example/")
	twin.Origin = "failed-1"
	writeRun(t, filepath.Join(root, "r-2.json"), twin)
	writeRun(t, filepath.Join(root, "z.json"), run("other", day(1), "limpets on the rock", "https://l.example/"))
	a := Base{Root: root, Decode: testDecode}
	ranks := func() string {
		var s strings.Builder
		for _, g := range cachedSearch(t, a, "barnacles limpets rock").Results {
			fmt.Fprintf(&s, "%s from %s x%d; ", *g.URL, g.Best.Run.Path, g.CapturesTotal)
		}
		checkConsistent(t, root)
		return s.String()
	}
	one := ranks()
	if !strings.Contains(one, "b.example") || !strings.Contains(one, "l.example") {
		t.Fatalf("found %q, want both pages", one)
	}
	// r-10 sorts ahead of r-2, which stays the one indexed.
	for _, name := range []string{"r-3.json", "r-10.json"} {
		writeRun(t, filepath.Join(root, name), twin)
		if got := ranks(); got != one {
			t.Errorf("with %s: %s\nwant %s", name, got, one)
		}
	}
	if n := indexedWith(t, root, "barnacles"); n != 1 {
		t.Errorf("%d rows hold the shared page, want 1", n)
	}
	for _, gone := range []string{"r-2.json", "r-10.json"} {
		if err := os.Remove(filepath.Join(root, gone)); err != nil {
			t.Fatal(err)
		}
		if got := ranks(); strings.Count(got, "b.example") != 1 || !strings.Contains(got, "x1") {
			t.Errorf("without %s the shared page is not found: %s", gone, got)
		}
	}
}
