package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	// CheckInterval is how long a check's answer stands before the next one
	// asks GitHub again: a launch is often many a day, and a notice a day
	// late costs nothing.
	CheckInterval = 24 * time.Hour
	// checkTimeout bounds the background check. It is short because nothing
	// waits on it, and a check that hangs on a bad network should give up
	// long before the person quits drsh.
	checkTimeout = 5 * time.Second
	checkFile    = "update-check.json"
)

// Check is the last answer to "which release is the latest", kept on disk so
// a launch can say there is a newer one without a network call.
type Check struct {
	// Checked is when GitHub was last asked, answered or not: a check is
	// stamped before it is sent, or an offline machine, or several launches
	// at once, would each ask again.
	Checked time.Time `json:"checked"`
	// Latest is the newest release tag that check found; empty while it is
	// under way and after it failed, so a failed check shows no notice.
	Latest string `json:"latest,omitempty"`
}

// CheckPath is where the last check is kept: the user's cache directory,
// since losing it costs one request and nothing else.
func CheckPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "deep-research", checkFile), nil
}

// ReadCheck is the check kept at path, or the zero Check, which is stale,
// when there is none or it cannot be read: a broken cache file is only a
// reason to ask again.
func ReadCheck(path string) Check {
	var c Check
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return Check{}
	}
	return c
}

// Stale reports whether the check is due again at now. A stamp in the future
// (a clock set back) counts as stale, or the cache would never refresh.
func (c Check) Stale(now time.Time) bool {
	return c.Checked.IsZero() || c.Checked.After(now) || now.Sub(c.Checked) >= CheckInterval
}

// Newer is the cached latest release when it is newer than current, and ""
// otherwise: up to date, a newer build installed, or no answer yet.
func (c Check) Newer(current string) string {
	if c.Latest == "" {
		return ""
	}
	if state, err := CompareVersions(current, c.Latest); err != nil || state != UpgradeAvailable {
		return ""
	}
	return c.Latest
}

// Refresh asks which release is the latest and keeps the answer at path.
// It first claims the day's check for every drsh sharing the cache (see
// claim): when another launch has checked or is checking, it returns what is
// cached and asks nothing. The claim clears the answer, so a check that
// fails, or never finishes because drsh quit, leaves no notice until one
// succeeds. clock is read only once the claim's lock is held. The request is
// the same anonymous HEAD drsh update makes: it carries nothing about the
// user or their research.
func (c Client) Refresh(ctx context.Context, path string, clock func() time.Time) (Check, error) {
	check, claimed, err := claim(path, clock)
	if err != nil || !claimed {
		return check, err
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: checkTimeout}
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	tag, err := c.Latest(ctx)
	if err != nil {
		return check, err
	}
	check.Latest = tag
	return check, writeCheck(path, check)
}

// claim records, before any request, that the check due now is being made,
// so drsh launches that start together (several terminals opened at once)
// make one request between them, not one each. An OS lock on a file beside
// the cache makes the read-and-stamp atomic across processes. Under it the
// cache is read again and only then is the time taken: a launch that read
// its clock before waiting for the lock would see the stamp of the launch
// that held it as one from the future, which Stale counts as due. claimed
// is false when the check is not due or another launch holds the lock; a
// claim that cannot be written is an error, and no request follows it.
func claim(path string, clock func() time.Time) (check Check, claimed bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Check{}, false, fmt.Errorf("update check cache: %w", err)
	}
	release, ok := lock(path + ".lock")
	if !ok {
		return ReadCheck(path), false, nil
	}
	defer release()
	check = ReadCheck(path)
	now := clock()
	if !check.Stale(now) {
		return check, false, nil
	}
	check = Check{Checked: now}
	if err := writeCheck(path, check); err != nil {
		return check, false, err
	}
	return check, true, nil
}

// lock takes the OS's exclusive lock on name without waiting. The OS drops
// it when the holder exits, crashed or not, so a lock is never stale and
// never has to be taken over; the file itself stays, as deleting a lock file
// lets two launches lock two different files of that name. ok is false when
// another launch holds it, or where drsh has no lock to take (lockFile).
func lock(name string) (release func(), ok bool) {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	unlock, ok := lockFile(f)
	if !ok {
		_ = f.Close()
		return nil, false
	}
	return func() {
		unlock()
		_ = f.Close()
	}, true
}

// writeCheck replaces the file whole, through a rename, so two drsh processes
// checking at once never leave half a file for the next launch to read.
func writeCheck(path string, c Check) (err error) {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("update check cache: %w", err)
	}
	f, err := os.CreateTemp(dir, checkFile+".*")
	if err != nil {
		return fmt.Errorf("update check cache: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(b); err != nil {
		_ = f.Close()
		return fmt.Errorf("update check cache: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("update check cache: %w", err)
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("update check cache: %w", err)
	}
	return nil
}
