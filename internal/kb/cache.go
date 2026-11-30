package kb

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// schemaVersion names the cache file. It changes with anything that makes
// an old index wrong for the new code: the tables, the tokenizer, what is
// decoded from a run, why one is skipped or how a URL is canonicalised. A new version is a new
// file, built from the runs; the old one is never read again.
const schemaVersion = 2

// cacheDir is where the index files live; tests point it elsewhere.
var cacheDir = os.UserCacheDir

// cacheError is a failure of the index file itself, not of the runs or the
// query: the search goes on with an index in memory instead.
type cacheError struct {
	path string
	err  error
}

func (e *cacheError) Error() string {
	if e.path == "" {
		return fmt.Sprintf("the search index: %v", e.err)
	}
	return fmt.Sprintf("the search index %s: %v", e.path, e.err)
}

func (e *cacheError) Unwrap() error { return e.err }

// cacheFailure reports whether err is the index file's fault: it could not
// be created or opened, is read-only, damaged or not a database, the disk is
// full, or another drsh held it past the busy timeout. A malformed statement
// or a bad query is not: it would fail in memory too.
func cacheFailure(err error) bool {
	var ce *cacheError
	if errors.As(err, &ce) {
		return true
	}
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	switch se.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_READONLY, sqlite3.SQLITE_IOERR,
		sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_FULL, sqlite3.SQLITE_CANTOPEN, sqlite3.SQLITE_NOTADB,
		sqlite3.SQLITE_PERM, sqlite3.SQLITE_PROTOCOL:
		return true
	}
	return false
}

// resolveRoot is the reports root as one absolute path with its symlinks
// resolved: the search opens that path and names its index by it, so a
// symlink retargeted between the two cannot pair one folder's runs with
// another's index.
func resolveRoot(rootDir string) (string, error) {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// indexPath is the index file for the resolved root: one per root, named
// by the SHA-256 of its path, so two spellings of one folder share an
// index and two folders never do.
func indexPath(canonicalRoot string) (string, error) {
	base, err := cacheDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(canonicalRoot))
	name := "v" + strconv.Itoa(schemaVersion) + "-" + hex.EncodeToString(sum[:]) + ".db"
	return filepath.Join(base, "deep-research", "kb", name), nil
}

// openDisk opens the index file for the resolved root, creating it
// private to this user: it holds the saved text of every run indexed. One
// connection, so the transaction a search holds is the only one this
// process has on it.
//
// SQLite alone opens and creates the file: a descriptor opened and closed
// outside it, even to create the file, would drop the POSIX locks another
// connection in this process holds on it. Privacy comes from the folder,
// made 0700 before the file can exist, and the file is set to 0600 by
// path (in searchIn, once SQLite has created it), which touches no lock. On Windows both take the
// cache folder's access, which is the user's own by default.
func openDisk(canonicalRoot string) (*sql.DB, string, error) {
	path, err := indexPath(canonicalRoot)
	if err != nil {
		return nil, "", &cacheError{err: err}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, path, &cacheError{path: path, err: err}
	}
	if err := makePrivate(dir, 0o700); err != nil {
		return nil, path, &cacheError{path: path, err: err}
	}
	// The default rollback journal: WAL wants shared memory that a network
	// or redirected cache folder may not give. No journal_mode pragma, as
	// the driver runs DSN pragmas on connect with no context to cancel.
	db, err := sql.Open("sqlite", fileURI(path)+"?_txlock=immediate&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, path, &cacheError{path: path, err: err}
	}
	pin(db)
	return db, path, nil
}

// makePrivate sets p to mode and checks that it took: the index holds the
// saved text of every run, and one that cannot be kept private is not
// kept at all. On Windows, where Go reports no unix modes, the cache
// folder's ACL decides, and nothing is checked.
func makePrivate(p string, mode os.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if err := os.Chmod(p, mode); err != nil {
		return err
	}
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is %o and cannot be made private", p, info.Mode().Perm())
	}
	return nil
}

// fileURI is path as an SQLite file: URI, with '?' and '#' escaped so a
// folder named so is not read as the start of the parameters, and a
// Windows drive written as file:///C:/.
func fileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && filepath.VolumeName(path) != "" {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, OmitHost: false}).String()
}

// pin keeps db on one connection that is never closed: a search's
// transaction must own it, and an in-memory database is lost with its
// connection.
func pin(db *sql.DB) {
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
}
