package cli

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/juanhuttemann/deep-research/internal/ui"
	"github.com/juanhuttemann/deep-research/internal/update"
)

// Swapped out by tests, which must touch neither the user's cache nor GitHub,
// and have no terminal to give serve.
var (
	streamIsTerminal = isTerminal
	updateCheckPath  = update.CheckPath
	refreshCheck     = func(path string) {
		// Best effort and unheard: a check that fails is stamped and tried
		// again tomorrow, and nobody is waiting for it.
		_, _ = update.Client{HTTP: &http.Client{Transport: tools.Transport(nil)}}.Refresh(context.Background(), path, time.Now)
	}
)

// updateNotice says, at the start screen and in serve's banner, that a newer
// release exists. It never asks anything and never waits on the network:
// it reads the last check from the cache, and when that is a day old it
// starts the next check in the background, which this launch does not wait
// for. The answer shows the next time the start screen opens, or the next
// launch.
type updateNotice struct {
	version string
	path    string
	now     func() time.Time
	once    sync.Once
	// command is asked only when there is a release to name: finding the
	// package manager runs its commands. Its answer is kept, as the start
	// screen opens after every run.
	command func() string
}

// newUpdateNotice is nil, and checks nothing, when update_check is off, when
// this is a source build (drsh update refuses those too, so the advice would
// be wrong), or when there is no cache directory to keep the answer in.
// Callers make one only for a person at a terminal: under -p, --jsonl or a
// pipe there is no notice and no request.
func newUpdateNotice(version string, c config.Config) *updateNotice {
	if c.NoUpdateCheck || !update.Released(version) {
		return nil
	}
	path, err := updateCheckPath()
	if err != nil {
		return nil
	}
	return &updateNotice{version: "v" + strings.TrimPrefix(version, "v"), path: path, now: time.Now, command: sync.OnceValue(upgradeCommand)}
}

// latest is the newer release to name, or "" when there is none known yet.
func (n *updateNotice) latest() string {
	if n == nil {
		return ""
	}
	check := update.ReadCheck(n.path)
	if check.Stale(n.now()) {
		// Once per process: the start screen opens after every run.
		n.once.Do(func() { go refreshCheck(n.path) })
	}
	return check.Newer(n.version)
}

// note is the notice as a start-screen note paragraph, or "".
func (n *updateNotice) note() string {
	latest := n.latest()
	if latest == "" {
		return ""
	}
	return ui.UpdateNote(n.version, latest, n.command())
}

// line is the notice for serve's banner, or "".
func (n *updateNotice) line() string {
	latest := n.latest()
	if latest == "" {
		return ""
	}
	return ui.UpdateNotice(n.version, latest, n.command())
}

// serveNotice is serve's notice, or nil. Its banner goes to stderr, but the
// notice is for a person at the terminal: with stdout or stderr redirected
// (a service's log, a script) there is no notice and no check.
func serveNotice(cmd *cobra.Command, c config.Config) *updateNotice {
	if !streamIsTerminal(cmd.OutOrStdout()) || !streamIsTerminal(cmd.ErrOrStderr()) {
		return nil
	}
	return newUpdateNotice(cmd.Root().Version, c)
}

// joinNotes puts the notice under whatever the start screen already has to
// say, one paragraph each.
func joinNotes(note, notice string) string {
	if notice == "" {
		return note
	}
	return strings.TrimPrefix(note+"\n"+notice, "\n")
}
