package tools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ReaderBrowser names a page's text read from what a local headless browser
// rendered (browser_path). It is never DirectReader: the same page read out
// of its HTML and out of a browser holds different text, and a revisit
// compares only DirectReader readings. The number moves when how the
// rendered page is taken changes (the settle rule, what is read from it).
const ReaderBrowser = "browser/1"

// renderedLimit caps a rendered page's markup, as bodyLimit caps the HTML a
// page is served with; a rendered page carries its scripts' output too.
const renderedLimit = 8 << 20

// settlePoll is how often a loaded page's text is read until it holds still.
const settlePoll = 300 * time.Millisecond

// Browser reads a page whose text only its scripts build, with a local
// Chromium-family browser driven over the DevTools protocol: no browser is
// linked or bundled, and none is looked for unless browser_path names one.
// Each read starts a browser of its own with a fresh profile and ends it,
// as each PDF gets its own lit, so nothing outlives the read: a browser that
// hangs dies with the read's timeout.
type Browser struct {
	// Path is the browser: a name looked up on PATH, or a path.
	Path string
	// Env is the environment the browser runs in and is looked up by; nil
	// for this process's.
	Env []string
	// dial connects drsh's fetches of the page's requests; nil is
	// dialPublicPage. A test replaces it to reach its own
	// loopback server.
	dial dialFunc
	// certs is the environment whose trusted certificates drsh's fetches of
	// the page's requests use; nil for this process's.
	certs *Env
}

// dialFunc dials an address, as net.Dialer.DialContext does.
type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// NewBrowser is the browser o names, or nil when it names none, which
// leaves the built-in reader as it was.
func NewBrowser(o Options) *Browser {
	path := strings.TrimSpace(o.BrowserPath)
	if path == "" {
		return nil
	}
	return &Browser{Path: path, Env: o.Env.Vars(), certs: o.Env}
}

func (b *Browser) dialer() dialFunc {
	if b.dial != nil {
		return b.dial
	}
	return dialPublicPage
}

// Version checks that the browser can start as it would for a read. Running
// the executable with --version alone would miss sandbox and startup errors.
func (b *Browser) Version(ctx context.Context) (string, error) {
	proxy, err := startPageProxy()
	if err != nil {
		return "", fmt.Errorf("proxy: %w", err)
	}
	defer func() { _ = proxy.Close() }()
	proc, endpoint, err := b.launch(ctx, proxy.Addr())
	if err != nil {
		return "", err
	}
	defer proc.stop()
	ws, err := dialWebSocket(ctx, endpoint)
	if err != nil {
		return "", err
	}
	cdp := newCDP(ws)
	defer func() { _ = cdp.Close() }()
	var version struct {
		Product string `json:"product"`
	}
	if err := cdp.call(ctx, "", "Browser.getVersion", nil, &version); err != nil {
		return "", fmt.Errorf("browser version: %w", err)
	}
	if strings.TrimSpace(version.Product) == "" {
		return "", errors.New("browser reported no version")
	}
	return version.Product, nil
}

// Read renders target and reads the page it shows, under the domain list on
// ctx (WithRedirectScope), within timeout. The caller's stop is returned as
// it is, so a search waiting on this read retries it (see scrapeShared);
// the read's own time running out is the page's failure, and is returned as
// one that is no context error.
func (b *Browser) Read(parent context.Context, target string, timeout time.Duration) (*ScrapedContent, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	page, err := b.read(ctx, target)
	if perr := parent.Err(); perr != nil {
		return nil, perr
	}
	// Any failure once the read's time is up is that time running out,
	// whichever step noticed it first (a connection's deadline is ctx's).
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("gave up after %s: %s", timeout, err.Error())
	}
	return page, err
}

func (b *Browser) read(ctx context.Context, target string) (*ScrapedContent, error) {
	proxy, err := startPageProxy()
	if err != nil {
		return nil, fmt.Errorf("proxy: %w", err)
	}
	defer func() { _ = proxy.Close() }()
	proc, endpoint, err := b.launch(ctx, proxy.Addr())
	if err != nil {
		return nil, err
	}
	defer proc.stop()
	ws, err := dialWebSocket(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	cdp := newCDP(ws)
	defer func() { _ = cdp.Close() }()
	return renderPage(ctx, cdp, target, renderOptions{
		domains: redirectScope(ctx),
		check:   proxyCheck{url: proxy.CheckURL(), secret: proxy.Secret()},
		fetch:   newPageClient(b.transport()),
		turn:    documentTurnOf(ctx),
	})
}

// transport is what drsh fetches the page's requests over: dialled through
// the address check (dialPublicPage) at every connection, never through an
// environment proxy, which would resolve names for itself.
func (b *Browser) transport() *http.Transport {
	tr := Transport(b.certs)
	tr.Proxy = nil
	tr.DialContext = b.dialer()
	return tr
}

// browserArgs starts a headless browser that leaves nothing behind and sends
// every request through proxy. The page's own requests never reach it:
// drsh fetches them (browserNav.vet). What does is the browser's own, sent
// past the DevTools protocol's pausing, and the proxy refuses it: the
// switches below that turn background traffic off leave the component
// updater and the sign-in and search services running, and only
// NetworkTimeServiceQuerying was seen to stop a request (the time query).
// "<-loopback>" takes back the browser's own rule that loopback addresses
// skip the proxy; QUIC and WebRTC's UDP would
// leave by other ways than the proxy, so they are off. Site isolation is
// asked off too, so a page's frames tend to stay in its own target, but
// nothing relies on it: a policy can force it on, and every frame that gets
// a target of its own is attached and held to the list (attachChild).
func browserArgs(profile, proxy string) []string {
	return []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + profile,
		"--proxy-server=http://" + proxy,
		"--proxy-bypass-list=<-loopback>",
		"--disable-quic",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-site-isolation-trials",
		"--disable-features=IsolateOrigins,SitePerProcess,NetworkTimeServiceQuerying",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-default-apps",
		"--disable-sync",
		"--mute-audio",
		"about:blank",
	}
}

// profilePrefs turn off the browser's preloading: a preconnect, a DNS
// prefetch or a prefetched page is a connection the browser opens itself,
// which the DevTools protocol's pausing never sees (see browserNav.vet). A
// policy outranks the profile, so preloadOff reads the value in effect
// before anything is rendered.
const profilePrefs = `{"net":{"network_prediction_options":2}}`

// newProfile is a fresh profile directory holding profilePrefs.
func newProfile() (string, error) {
	profile, err := os.MkdirTemp("", "drsh-browser-")
	if err != nil {
		return "", err
	}
	def := filepath.Join(profile, "Default")
	err = os.Mkdir(def, 0o700)
	if err == nil {
		err = os.WriteFile(filepath.Join(def, "Preferences"), []byte(profilePrefs), 0o600)
	}
	if err != nil {
		_ = os.RemoveAll(profile)
		return "", err
	}
	return profile, nil
}

// browserProc is a browser a read started, and what to clean up after it.
type browserProc struct {
	cmd     *exec.Cmd
	tree    *procTree
	stderr  *os.File
	profile string
	scanned chan struct{}
}

// devToolsLine is the line a browser prints once its debugging endpoint
// listens.
var devToolsLine = regexp.MustCompile(`DevTools listening on (ws://\S+)`)

// launch starts the browser and waits for its debugging endpoint. A
// browser that is missing, exits, or says nothing before ctx ends is the
// page's failure, with the browser's last words when it had any.
func (b *Browser) launch(ctx context.Context, proxy string) (*browserProc, string, error) {
	bin, err := LookPathIn(b.Path, b.Env)
	if err != nil {
		return nil, "", fmt.Errorf("browser %s: %w", b.Path, err)
	}
	profile, err := newProfile()
	if err != nil {
		return nil, "", fmt.Errorf("browser profile: %w", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(profile)
		return nil, "", err
	}
	cmd := exec.Command(bin, browserArgs(profile, proxy)...)
	cmd.Env = b.Env
	cmd.Stderr = w
	p := &browserProc{cmd: cmd, tree: prepareTree(cmd), stderr: r, profile: profile, scanned: make(chan struct{})}
	err = cmd.Start()
	_ = w.Close()
	if err == nil {
		err = p.tree.started(cmd.Process)
	}
	if err != nil {
		p.stop()
		return nil, "", fmt.Errorf("browser %s did not start: %w", b.Path, err)
	}
	endpoint, err := p.endpoint(ctx)
	if err != nil {
		p.stop()
		return nil, "", fmt.Errorf("browser %s: %w", b.Path, err)
	}
	return p, endpoint, nil
}

// endpoint reads the browser's output until it names its debugging
// endpoint, and keeps draining it afterwards so a chatty browser never
// blocks on a full pipe.
func (p *browserProc) endpoint(ctx context.Context) (string, error) {
	found := make(chan string, 1)
	var last string
	go func() {
		defer close(p.scanned)
		sc := bufio.NewScanner(p.stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if m := devToolsLine.FindStringSubmatch(line); m != nil {
				found <- m[1]
				_, _ = io.Copy(io.Discard, p.stderr)
				return
			}
			if line != "" {
				last = line
			}
		}
	}()
	select {
	case ws := <-found:
		return ws, nil
	case <-p.scanned:
		if last == "" {
			return "", errors.New("exited without opening its debugging endpoint")
		}
		return "", fmt.Errorf("exited: %s", truncateUTF8Bare(last, 300))
	case <-ctx.Done():
		return "", fmt.Errorf("did not start: %w", ctx.Err())
	}
}

// stop ends the browser and everything it started, and removes its profile.
func (p *browserProc) stop() {
	if p.cmd.Process != nil {
		_ = p.tree.kill(p.cmd.Process)
		_ = p.cmd.Wait()
	}
	p.tree.release()
	_ = p.stderr.Close()
	if p.cmd.Process != nil {
		select {
		case <-p.scanned:
		case <-time.After(2 * time.Second):
		}
	}
	_ = os.RemoveAll(p.profile)
}
