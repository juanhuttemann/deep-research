package tools

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxPerHost is how many pages the built-in reader fetches at once from one
// host. A run searches several sub-topics at a time and reads several pages of
// each, and with a source list (--domains) or linked reads those can all be on
// one site, which answered the burst with 429 or 403.
const maxPerHost = 2

// How long a host that answered 429 is left alone: what its Retry-After asks,
// or hostCooldown without one, and never past maxHostWait. A run has minutes
// for all its reading, so a site asking for more is asked again sooner, and
// refused again keeps its snippets.
const (
	hostCooldown = 2 * time.Second
	maxHostWait  = 5 * time.Second
)

// pageHosts is the gate every built-in reader in the process shares: a run has
// several readers (searches, named pages, revisits, PDFs), and drsh serve
// several runs, and the site cannot tell them apart.
var pageHosts = &hostGate{}

// hostGate bounds and paces the fetches made to each host. Hosts wait apart:
// a slow or resting one holds up no other.
type hostGate struct {
	mu    sync.Mutex
	hosts map[string]*hostState
}

type hostState struct {
	slots chan struct{}
	// users counts the fetches running or waiting, next is when another may
	// start: a host with no users whose next has passed is forgotten.
	users int
	next  time.Time
}

// acquire waits for a turn to fetch from host, and holds the turns after it
// back by gap. The turn lasts until release is called; calling it again does
// nothing.
func (g *hostGate) acquire(ctx context.Context, host string, gap time.Duration) (release func(), err error) {
	st := g.join(host)
	select {
	case st.slots <- struct{}{}:
	case <-ctx.Done():
		g.leave(st)
		return nil, ctx.Err()
	}
	release = sync.OnceFunc(func() {
		<-st.slots
		g.leave(st)
	})
	if err := g.pace(ctx, st, gap); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// begin starts the fetch of a turn acquired with no gap, some time ago: it
// waits for the host's next start as acquire does, and counts gap from now.
func (g *hostGate) begin(ctx context.Context, host string, gap time.Duration) error {
	st := g.join(host)
	defer g.leave(st)
	return g.pace(ctx, st, gap)
}

// pace waits for the host's next start and takes it.
func (g *hostGate) pace(ctx context.Context, st *hostState, gap time.Duration) error {
	for {
		wait := g.start(st, gap)
		if wait <= 0 {
			return nil
		}
		// Asked again after the wait: another 429 may have moved the time,
		// or another fetch taken it.
		if err := sleepFor(ctx, wait); err != nil {
			return err
		}
	}
}

// start takes the host's next start when it has come, else says how long it is
// away.
func (g *hostGate) start(st *hostState, gap time.Duration) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if wait := st.next.Sub(now); wait > 0 {
		return wait
	}
	if gap > 0 {
		st.next = now.Add(gap)
	}
	return 0
}

// rest leaves host alone for d. Fetches already under way go on.
func (g *hostGate) rest(host string, d time.Duration) {
	st := g.join(host)
	defer g.leave(st)
	g.mu.Lock()
	defer g.mu.Unlock()
	if at := time.Now().Add(d); at.After(st.next) {
		st.next = at
	}
}

func (g *hostGate) join(host string) *hostState {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.hosts[host]
	if st == nil {
		g.forgetIdleLocked()
		st = &hostState{slots: make(chan struct{}, maxPerHost)}
		g.hosts[host] = st
	}
	st.users++
	return st
}

func (g *hostGate) leave(st *hostState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st.users--
}

// forgetIdleLocked drops the hosts nothing uses or waits out, as a new one is
// added: drsh serve runs for days and would otherwise keep every host it read.
func (g *hostGate) forgetIdleLocked() {
	if g.hosts == nil {
		g.hosts = map[string]*hostState{}
	}
	now := time.Now()
	for host, st := range g.hosts {
		if st.users == 0 && !st.next.After(now) {
			delete(g.hosts, host)
		}
	}
}

func sleepFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// hostKey is u's host as the gate knows it: http and https on their own ports
// are one site.
func hostKey(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host += ":" + p
	}
	return host
}
