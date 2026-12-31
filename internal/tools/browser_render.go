package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// browserNav is one page's render: the session it runs in, the sessions of
// the frames and workers it started, and what was refused on the way.
type browserNav struct {
	cdp       *cdpClient
	session   string
	mainFrame string
	domains   []string
	check     proxyCheck
	fetch     *http.Client
	turn      documentTurn
	// sessions are the page's session and its frames' and workers', whose
	// requests are all vetted. checking is set until the proxy check has
	// passed: the only request let out then is the check page's. Only the
	// event loop touches them.
	sessions map[string]bool
	checking bool
	// fetches are the page's requests drsh is fetching, at most cap(slots)
	// at once and as many documents; a render waits for them before it returns.
	fetches sync.WaitGroup
	slots   chan struct{}
	// documents are the slots of the documents, apart from slots: waiting for
	// its host's turn in one of those, a frame held up the page's scripts.
	documents chan struct{}
	// pending counts the fetches the page's text may wait on (awaited);
	// the page is not taken while any is running.
	pending atomic.Int32
	// failed is why the main frame's document was refused (off the list,
	// no public page, or answered with an error status), if it was: set by
	// the event loop or a fetch, read by navigate, under mu.
	mu     sync.Mutex
	failed error
	// loaded is set by the main frame's load event and cleared by each
	// main-frame navigation, with last, so a new document settles anew.
	// committed is set by the first main-frame navigation after the proxy
	// check: the check's page is never the page.
	loaded    bool
	committed bool
	last      string
}

// renderOptions are what a render is held to: the domain list (documents
// only), the proxy check to pass first, and the client drsh fetches the
// page's requests with (newPageClient).
type renderOptions struct {
	domains []string
	check   proxyCheck
	fetch   *http.Client
	// turn is asked for before each document is fetched (withDocumentTurns),
	// nil to ask nothing.
	turn documentTurn
}

// pageFetches is how many of a page's requests drsh fetches at once, as a
// browser keeps a handful of connections per page.
const pageFetches = 6

// requestPatterns pause every request a page, a frame or a dedicated worker
// makes before it is sent. None is let out by the browser: drsh fetches it
// (fulfil), dialling through the address check, and hands the browser the
// answer. Checking a host's DNS answer and letting the browser connect would
// not do: a browser policy can route a destination past the proxy
// (ProxyOverrideRules), and the browser's own resolver can answer a name
// differently than drsh's (split-horizon DNS).
var requestPatterns = []map[string]string{
	{"urlPattern": "*", "requestStage": "Request"},
}

// browserSession is the browser's own session, whose Fetch pauses the
// requests a page's does not: the script of a worker that a worker starts.
// The browser's background requests are paused by neither, and are refused
// by the read's proxy (pageProxy).
const browserSession = ""

// autoAttach has a session report the targets it starts (a frame put in a
// process of its own, a worker) paused, so they are held to the same rules
// before they run.
var autoAttach = map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}

// noSockets removes from a page, before any of its scripts run, the ways
// it could reach the network that Fetch cannot pause: WebSockets (the
// browser's URL blocking does not stop them), WebTransport, WebRTC, and the
// shared and service workers no auto-attach reaches. A page read for its
// text needs none of them, and one that builds its text from a WebSocket
// keeps its snippet.
const noSockets = `(() => {
  for (const name of ["WebSocket", "WebSocketStream", "WebTransport", "RTCPeerConnection",
      "webkitRTCPeerConnection", "RTCDataChannel", "SharedWorker"]) {
    try { delete globalThis[name]; } catch (e) {}
    try { Object.defineProperty(globalThis, name, {value: undefined, writable: false, configurable: false}); } catch (e) {}
  }
  for (const proto of [globalThis.Navigator && Navigator.prototype, globalThis.WorkerNavigator && WorkerNavigator.prototype]) {
    if (!proto) continue;
    try { Object.defineProperty(proto, "serviceWorker", {get() { return undefined; }, configurable: false}); } catch (e) {}
  }
})()`

// renderPage opens target in a new tab of the browser cdp drives and reads
// the page once it has loaded and its text has held still for one poll.
// The tab is held to the render's rules before it loads anything, the proxy
// check included; every request the page makes is then checked and fetched
// by drsh (vet).
func renderPage(ctx context.Context, cdp *cdpClient, target string, opts renderOptions) (*ScrapedContent, error) {
	ctx, cancel := context.WithCancel(ctx)
	nav, err := openTab(ctx, cdp, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	// Cancelled before the wait: a fetch still running ends with ctx.
	defer func() { cancel(); nav.fetches.Wait() }()
	return nav.run(ctx, target)
}

// run passes the proxy check, then navigates to target and polls the page
// until it settles.
func (n *browserNav) run(ctx context.Context, target string) (*ScrapedContent, error) {
	step := make(chan error, 1)
	go func() {
		err := n.check.prove(ctx, n.cdp, n.session)
		if err == nil {
			err = preloadOff(ctx, n.cdp, n.session)
		}
		step <- err
	}()
	tick := time.NewTicker(settlePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("page did not settle: %w", ctx.Err())
		case <-n.cdp.done:
			// The connection is closed when ctx ends (dialWebSocket):
			// that is the page not settling, not the browser going away.
			if ctx.Err() != nil {
				return nil, fmt.Errorf("page did not settle: %w", ctx.Err())
			}
			if errors.Is(n.cdp.err, context.DeadlineExceeded) || errors.Is(n.cdp.err, context.Canceled) {
				return nil, fmt.Errorf("page did not settle: %w", n.cdp.err)
			}
			return nil, fmt.Errorf("browser connection lost: %w", n.cdp.err)
		case err := <-step:
			if err := n.stepped(ctx, err, target, step); err != nil {
				return nil, err
			}
		case <-n.cdp.notify:
			if err := n.handleEvents(ctx); err != nil {
				return nil, err
			}
		case <-tick.C:
			if page, err := n.poll(ctx); page != nil || err != nil {
				return page, err
			}
		}
	}
}

// stepped acts on the end of the proxy check or of the navigation: a check
// passed starts the navigation to target.
func (n *browserNav) stepped(ctx context.Context, err error, target string, step chan<- error) error {
	if err != nil || !n.checking {
		return err
	}
	n.checking = false
	go func() { step <- n.navigate(ctx, target) }()
	return nil
}

// openTab creates the tab, attaches to it and holds it to the render's
// rules before it loads anything: the proxy check's page is the first.
func openTab(ctx context.Context, cdp *cdpClient, opts renderOptions) (*browserNav, error) {
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := cdp.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		return nil, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := cdp.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		return nil, err
	}
	nav := &browserNav{cdp: cdp, session: attached.SessionID, mainFrame: created.TargetID, domains: opts.domains,
		check: opts.check, fetch: opts.fetch, turn: opts.turn, sessions: map[string]bool{attached.SessionID: true}, checking: true,
		slots: make(chan struct{}, pageFetches), documents: make(chan struct{}, pageFetches)}
	if err := cdp.call(ctx, browserSession, "Fetch.enable", map[string]any{"patterns": requestPatterns}, nil); err != nil {
		return nil, err
	}
	if err := nav.holdFrame(ctx, nav.session, cdpStep{"Page.enable", nil}); err != nil {
		return nil, err
	}
	return nav, nil
}

// cdpStep is one command in a sequence sent to a session.
type cdpStep struct {
	method string
	params any
}

// holdFrame puts a page's or frame's session under the render's rules:
// its requests paused for vetting, its sockets removed before its scripts
// run, and the targets it starts attached paused. extra runs after Fetch
// and before the socket script, which needs the Page domain.
func (n *browserNav) holdFrame(ctx context.Context, session string, extra ...cdpStep) error {
	steps := append([]cdpStep{{"Fetch.enable", map[string]any{"patterns": requestPatterns}}}, extra...)
	steps = append(steps,
		cdpStep{"Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noSockets, "runImmediately": true}},
		cdpStep{"Target.setAutoAttach", autoAttach},
	)
	for _, step := range steps {
		if err := n.cdp.call(ctx, session, step.method, step.params, nil); err != nil {
			return err
		}
	}
	return nil
}

// holdWorker removes a dedicated worker's sockets before it runs. Its
// requests need no Fetch of their own, which a worker target does not
// offer: the page's Fetch pauses them, as it does the page's. A worker it
// starts in turn has its script paused by the browser's Fetch
// (browserSession); a socket that one opens is refused by the proxy.
func (n *browserNav) holdWorker(ctx context.Context, session string) error {
	return n.cdp.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": noSockets}, nil)
}

// errUnheldWorker is a shared or service worker: noSockets removes the
// ways to start one, and the page's Fetch is not known to pause its
// requests, so one that appears anyway ends the read.
var errUnheldWorker = errors.New("its requests are not paused for checking")

// proxyCheck is the page that proves the browser's requests go through the
// read's proxy (pageProxy.CheckURL) and the secret it holds, which is in
// no request.
type proxyCheck struct {
	url, secret string
}

// errProxyBypassed is a browser whose requests do not reach the read's
// proxy, which is what a browser policy setting its own proxy does: the
// requests the browser sends for itself, past the DevTools protocol's
// pausing, would go out instead of being refused, so it is not rendered.
var errProxyBypassed = errors.New("the browser's requests do not go through drsh's proxy (a policy may set its own); not rendering")

// prove loads the check page in session and reads it until it shows the
// secret. A navigation that fails, or a page without the secret (another
// proxy's page, even one quoting the check URL, or a portal it redirects
// to), is a browser that does not use the proxy, and the target is never
// requested. While it runs, vet lets out the check page's request alone.
func (c proxyCheck) prove(ctx context.Context, cdp *cdpClient, session string) error {
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if err := cdp.call(ctx, session, "Page.navigate", map[string]any{"url": c.url}, &res); err != nil {
		return err
	}
	if res.ErrorText != "" {
		return fmt.Errorf("%w (%s)", errProxyBypassed, res.ErrorText)
	}
	for range 40 {
		var text struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		expr := `document.body ? document.body.textContent : ""`
		err := cdp.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &text)
		var cerr *cdpError
		if err != nil && !errors.As(err, &cerr) {
			return err
		}
		if strings.Contains(text.Result.Value, c.secret) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errProxyBypassed
}

// prefsPage lists the browser's effective preferences, each with its
// value and where it comes from ("managed" for a policy's).
const prefsPage = "chrome://prefs-internals/"

// errPreloading is a browser that preloads pages despite the profile's
// profilePrefs, which a policy (NetworkPredictionOptions) can force: a
// preconnect is a connection no request pause sees, so it is not rendered.
var errPreloading = errors.New("the browser preloads pages (a policy may turn it on), which skips drsh's checks; not rendering")

// preloadExpr is the effective net.network_prediction_options on
// prefsPage, or null when the page does not show it.
const preloadExpr = `(() => { try {
  const p = JSON.parse(document.body.textContent).net.network_prediction_options;
  return typeof p.value === "number" ? p.value : null;
} catch (e) { return null; } })()`

// preloadOff loads prefsPage in session, as part of the proxy check, and
// passes only when preloading is off (2, never). A value a policy sets, or
// a page that cannot be read (a policy can block it too), fails the read.
func preloadOff(ctx context.Context, cdp *cdpClient, session string) error {
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if err := cdp.call(ctx, session, "Page.navigate", map[string]any{"url": prefsPage}, &res); err != nil {
		return err
	}
	if res.ErrorText != "" {
		return fmt.Errorf("%w (%s: %s)", errPreloading, prefsPage, res.ErrorText)
	}
	for range 40 {
		var v struct {
			Result struct {
				Value *float64 `json:"value"`
			} `json:"result"`
		}
		err := cdp.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": preloadExpr, "returnByValue": true}, &v)
		var cerr *cdpError
		if err != nil && !errors.As(err, &cerr) {
			return err
		}
		if v.Result.Value != nil {
			if *v.Result.Value == 2 {
				return nil
			}
			return fmt.Errorf("%w (network_prediction_options %v)", errPreloading, *v.Result.Value)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("%w (%s does not show it)", errPreloading, prefsPage)
}

// navigate sends the tab to target. Its reply comes only once the document
// request is answered, so it runs beside the event loop that does that.
func (n *browserNav) navigate(ctx context.Context, target string) error {
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if err := n.cdp.call(ctx, n.session, "Page.navigate", map[string]any{"url": target}, &res); err != nil {
		return err
	}
	if res.ErrorText == "" {
		return nil
	}
	if err := n.failure(); err != nil {
		return err
	}
	return fmt.Errorf("navigation failed: %s", res.ErrorText)
}

// failure reads failed after the navigate reply that its failRequest
// caused: the reply cannot come before it.
func (n *browserNav) failure() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.failed
}

// fail records why the main frame's document was refused; the first
// reason stands.
func (n *browserNav) fail(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failed == nil {
		n.failed = err
	}
}

// handleEvents acts on the events queued so far.
func (n *browserNav) handleEvents(ctx context.Context) error {
	for _, ev := range n.cdp.drain() {
		held := n.sessions[ev.SessionID] || ev.SessionID == browserSession && ev.Method == "Fetch.requestPaused"
		if !held {
			continue
		}
		if err := n.handleEvent(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

func (n *browserNav) handleEvent(ctx context.Context, ev cdpMessage) error {
	main := ev.SessionID == n.session
	switch ev.Method {
	case "Fetch.requestPaused":
		return n.vet(ctx, ev.SessionID, ev.Params)
	case "Target.attachedToTarget":
		return n.attachChild(ctx, ev.Params)
	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(ev.Params, &p) == nil && p.SessionID != n.session {
			delete(n.sessions, p.SessionID)
		}
	case "Page.frameNavigated":
		if main && n.commits(ev.Params) {
			n.loaded, n.last, n.committed = false, "", true
		}
	case "Page.loadEventFired":
		if main {
			n.loaded = true
		}
	case "Inspector.targetCrashed", "Inspector.detached":
		if main {
			return errors.New("the page's tab crashed or closed")
		}
	}
	return nil
}

// commits reports a frameNavigated that is the page's: in the top frame,
// after the check. The check's pages are never the page, even when their
// events are read after the check has passed.
func (n *browserNav) commits(params json.RawMessage) bool {
	at, top := mainFrameURL(params)
	return top && !n.checking && at != n.check.url && at != prefsPage
}

// mainFrameURL is the URL of a frameNavigated, and whether it is for the
// top frame: one with no parent.
func mainFrameURL(params json.RawMessage) (string, bool) {
	var p struct {
		Frame struct {
			ParentID string `json:"parentId"`
			URL      string `json:"url"`
		} `json:"frame"`
	}
	if json.Unmarshal(params, &p) != nil {
		return "", false
	}
	return p.Frame.URL, p.Frame.ParentID == ""
}

// attachChild takes a target the page started paused and holds it to the
// render's rules before it runs: a frame in a process of its own as the
// page is held (holdFrame), a dedicated worker by its sockets
// (holdWorker). A target that cannot be held fails the read: left
// running, it would be a way past the checks.
func (n *browserNav) attachChild(ctx context.Context, params json.RawMessage) error {
	var p struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			Type string `json:"type"`
		} `json:"targetInfo"`
		WaitingForDebugger bool `json:"waitingForDebugger"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	n.sessions[p.SessionID] = true
	var err error
	switch p.TargetInfo.Type {
	case "iframe":
		err = n.holdFrame(ctx, p.SessionID)
	case "worker":
		err = n.holdWorker(ctx, p.SessionID)
	case "shared_worker", "service_worker":
		err = errUnheldWorker
	}
	if err != nil {
		return fmt.Errorf("could not hold the page's %s to the checks: %w", p.TargetInfo.Type, err)
	}
	if !p.WaitingForDebugger {
		return nil
	}
	return n.cdp.call(ctx, p.SessionID, "Runtime.runIfWaitingForDebugger", nil, nil)
}

// vet answers a paused request. During the proxy check only the check
// page's request goes out, from the browser, through the proxy: a portal
// the browser's own proxy redirects it to loads nothing. Afterwards no
// request leaves the browser: one that is no http(s) URL, names a private
// address, or is a document off the domain list, whatever frame or worker
// asked for it, is failed; images, media and fonts, which hold no text, are
// failed unfetched; any other drsh fetches and answers (fulfil). A failed
// main frame fails the navigation, and the read with it.
func (n *browserNav) vet(ctx context.Context, session string, params json.RawMessage) error {
	var p pausedRequest
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	if n.checking {
		// It pauses twice: the page's Fetch lets it on to the browser's.
		if p.Request.URL == n.check.url {
			return n.cdp.call(ctx, session, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}, nil)
		}
		return n.refuse(ctx, session, p.RequestID)
	}
	// The main frame's document, not any request it makes: a refused
	// tracker or API call carries the main frame's id too, and fails only
	// itself.
	main := session == n.session && p.FrameID == n.mainFrame && p.ResourceType == "Document"
	if u, err := url.Parse(p.Request.URL); err == nil && (u.Scheme == "data" || u.Scheme == "blob") {
		// Never leaves the browser.
		return n.cdp.call(ctx, session, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}, nil)
	}
	if refused := n.refusal(p); refused != nil {
		if main {
			n.fail(refused)
		}
		return n.refuse(ctx, session, p.RequestID)
	}
	if textless[p.ResourceType] {
		return n.refuse(ctx, session, p.RequestID)
	}
	waits := awaited[p.ResourceType]
	if waits {
		n.pending.Add(1)
	}
	n.fetches.Add(1)
	go func() {
		defer n.fetches.Done()
		if waits {
			defer n.pending.Add(-1)
		}
		n.fulfil(ctx, session, p, main)
	}()
	return nil
}

// textless are the resource types a page's text never comes from.
var textless = map[string]bool{"Image": true, "Media": true, "Font": true}

// awaited are the requests a page's text can wait on: a document, a script,
// an API call and the preflight before one. A page is not taken while one
// is being fetched, so a placeholder shown until an API answers is not
// read as the page; one that never answers leaves the page unsettled. A
// stream (EventSource) stays open by design and a beacon never feeds the
// text, so neither is waited on.
var awaited = map[string]bool{"Document": true, "Script": true, "XHR": true, "Fetch": true, "Preflight": true}

func (n *browserNav) refuse(ctx context.Context, session, id string) error {
	return n.cdp.call(ctx, session, "Fetch.failRequest", map[string]any{"requestId": id, "errorReason": "BlockedByClient"}, nil)
}

// refusal is why p may not be fetched, or nil: the target rules, and the
// domain list for documents. A name's addresses are judged when drsh
// dials it (dialPublicPage).
func (n *browserNav) refusal(p pausedRequest) error {
	refused := checkScrapeTarget(p.Request.URL)
	if refused == nil && p.ResourceType == "Document" && len(n.domains) > 0 && !InDomains(p.Request.URL, n.domains) {
		refused = errOffScope
	}
	if refused != nil {
		return fmt.Errorf("%w: %s", refused, p.Request.URL)
	}
	return nil
}

// fulfil fetches p and hands the browser the answer. The main frame's
// document is failed unless it is a 200 or a redirect, as the built-in
// reader takes no other status and an error page's text is no evidence. A
// redirect is handed over as it came: the browser's request for where it
// leads is paused and vetted in turn.
func (n *browserNav) fulfil(ctx context.Context, session string, p pausedRequest, main bool) {
	ans, err := n.answer(ctx, p)
	if err == nil && main && ans.code != http.StatusOK && (ans.code < 300 || ans.code > 399) {
		err = &httpError{Code: ans.code}
	}
	// A reply that fails is the connection going, which the event loop
	// sees for itself.
	if err != nil {
		if main {
			n.fail(err)
		}
		_ = n.refuse(ctx, session, p.RequestID)
		return
	}
	_ = n.cdp.call(ctx, session, "Fetch.fulfillRequest", ans.params(p.RequestID), nil)
}

// answer fetches p, a document in its host's turn. The turn comes last, so that
// the fetch starts with it and a Crawl-delay counts from there.
func (n *browserNav) answer(ctx context.Context, p pausedRequest) (ans *pageAnswer, err error) {
	document := p.ResourceType == "Document"
	slots := n.slots
	if document {
		slots = n.documents
	}
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-slots }()
	if document && n.turn != nil {
		done, err := n.turn(ctx, p.Request.URL)
		if err != nil {
			return nil, err
		}
		defer func() { done(ans) }()
	}
	return fetchPaused(ctx, n.fetch, p)
}

// poll reads the loaded page. It is taken once no awaited request is being
// fetched and its text is the same at two polls in a row: a page that
// fetches its content after load shows a placeholder first. A page with no
// text yet, or one the browser cannot evaluate in mid-navigation, is polled
// again.
func (n *browserNav) poll(ctx context.Context) (*ScrapedContent, error) {
	if !n.loaded || !n.committed {
		return nil, nil
	}
	if n.pending.Load() > 0 {
		// Two quiet polls after the last answer, so the text it brings
		// is in place before it is compared.
		n.last = ""
		return nil, nil
	}
	var res struct {
		Result struct {
			Value []string `json:"value"`
		} `json:"result"`
	}
	expr := `[location.href, document.documentElement ? document.documentElement.outerHTML : ""]`
	err := n.cdp.call(ctx, n.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &res)
	var cerr *cdpError
	if errors.As(err, &cerr) || err == nil && len(res.Result.Value) != 2 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return n.settled(res.Result.Value[0], res.Result.Value[1])
}

// settled reads html, the page at href, and returns it when its text has
// not changed since the last poll.
func (n *browserNav) settled(href, html string) (*ScrapedContent, error) {
	if len(html) > renderedLimit {
		return nil, errors.New("rendered page exceeds extraction limit")
	}
	at, err := url.Parse(href)
	if err != nil {
		return nil, err
	}
	page, err := readMarkup(html, at)
	if errors.Is(err, errEmptyScrape) {
		n.last = ""
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if page.Content != n.last {
		n.last = page.Content
		return nil, nil
	}
	// Where the page ended is checked as each hop was: a navigation the
	// browser made without a request (a history change, an about: page)
	// was never paused.
	if err := checkFinalURL(href, n.domains); err != nil {
		// A navigation the list refused leaves the tab on the browser's
		// error page: the refusal is the reason, not that page's scheme.
		if failed := n.failure(); failed != nil {
			return nil, failed
		}
		return nil, err
	}
	page.FinalURL, page.Reader = href, ReaderBrowser
	return page, nil
}
