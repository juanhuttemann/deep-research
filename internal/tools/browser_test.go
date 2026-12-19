package tools

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBrowserEnv makes the test binary act as a browser: its value is the
// behaviour to fake. Like the fake lit, it is a real process, so the launch,
// its output pipe and the kill run as with a browser.
const fakeBrowserEnv = "DEEP_RESEARCH_FAKE_BROWSER"

// fakeBrowserWSEnv is the debugging endpoint the "ok" mode announces: the
// test's fake CDP server.
const fakeBrowserWSEnv = "DEEP_RESEARCH_FAKE_BROWSER_WS"

// fakeBrowserArgsEnv names the file the fake writes its arguments to.
const fakeBrowserArgsEnv = "DEEP_RESEARCH_FAKE_BROWSER_ARGS"

func fakeBrowser(mode string) int {
	if f := os.Getenv(fakeBrowserArgsEnv); f != "" {
		_ = os.WriteFile(f, []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	}
	switch mode {
	case "ok":
		fmt.Fprintln(os.Stderr, "[0101/000000.000:WARNING] invented start-up noise")
		fmt.Fprintf(os.Stderr, "\nDevTools listening on %s\n", os.Getenv(fakeBrowserWSEnv))
		time.Sleep(time.Minute)
	case "exit":
		fmt.Fprintln(os.Stderr, "[0101/000000.000:ERROR] Running as root without --no-sandbox is not supported.")
		return 1
	case "silent":
		time.Sleep(time.Minute)
	}
	return 0
}

// fakeCDP is a DevTools endpoint that plays a browser rendering pages, and
// the origin drsh fetches the page's requests from (RoundTrip). A
// navigation pauses its document request, as Fetch.enable asks; the answer
// drsh fulfils it with is followed: a redirect to its Location (paused
// again), anything else commits (frameNavigated), loads and serves the
// page's markup, one entry of html per evaluation, the last repeated. The
// proxy check's request is the only one the browser sends itself, when let
// through.
type fakeCDP struct {
	*httptest.Server
	t *testing.T

	mu sync.Mutex
	// redirects and status are the origin's answers: a redirect (status,
	// 302 unless set) or a status (200 unless set). hang holds an answer
	// until the request ends; a host with "private" in it is refused at the
	// dial, as dialPublicPage refuses a name that resolves privately.
	redirects map[string]string
	status    map[string]int
	hang      map[string]bool
	delay     map[string]time.Duration
	html      map[string][]string
	// fills maps a request to the markup the page shows once drsh has
	// handed the browser its answer, as a script filling in an API's data.
	fills map[string]string
	// preload is the browser's effective network_prediction_options on
	// prefsPage: nil for 2 (off), "missing" for a page without it.
	preload any
	// frames are documents a page loads in frames of its own target once
	// loaded.
	frames []string
	// isolatedNav, when set, is where a frame the browser put in a target
	// of its own (session S2) navigates once it is let run.
	isolatedNav string
	// scriptNav is a main-frame navigation the page's script makes once
	// loaded; scriptNavNoLoad leaves the document it commits unloaded.
	scriptNav       string
	scriptNavNoLoad bool
	noLoad          bool
	// bypass plays a browser whose requests skip the read's proxy, as one
	// under a proxy policy does: "dns" fails the check page's name, "other"
	// serves another proxy's page in its place, "reflect" one that quotes
	// the check URL back, as Squid's error pages do, and "portal" redirects
	// it to a sign-in page that calls an intranet API.
	bypass string
	// proxyArgs, when set, is the fake browser's argument file: the check
	// page is then fetched through the --proxy-server it names, as a
	// browser would, so the real proxy's secret is shown.
	proxyArgs string
	// subresources are requests the page makes once committed.
	subresources []pausedReq
	// worker starts a target of that type (session S3) once the page
	// commits; failWorkerHold refuses the script that removes its sockets.
	worker         string
	failWorkerHold bool
	checkBody      string
	continued      []string
	failed         []string
	// fulfilled are the requests answered with drsh's fetch, as "<session>
	// <url>"; fetched are the URLs drsh fetched from the origin.
	fulfilled []string
	fetched   []string
	// calls are the commands received, as "<session> <method>".
	calls   []string
	evals   int
	href    string
	navID   int64
	nextReq int
	paused  map[string]pausedReq
	conn    *fakeWS
}

type pausedReq struct {
	url, frame, session string
	// kind is the resource type; "" is a document.
	kind string
}

func newFakeCDP(t *testing.T) *fakeCDP {
	t.Helper()
	f := &fakeCDP{t: t, redirects: map[string]string{}, html: map[string][]string{}, status: map[string]int{}, hang: map[string]bool{}, delay: map[string]time.Duration{}, fills: map[string]string{}, paused: map[string]pausedReq{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

// endpoint is the ws:// URL a browser would print.
func (f *fakeCDP) endpoint() string {
	return "ws://" + f.Listener.Addr().String() + "/devtools/browser/invented-id"
}

func (f *fakeCDP) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	ws, err := acceptFakeWS(w, r)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conn = ws
	f.mu.Unlock()
	for {
		raw, err := ws.read()
		if err != nil {
			return
		}
		var m cdpMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		f.handle(m)
	}
}

func (f *fakeCDP) handle(m cdpMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, m.SessionID+" "+m.Method)
	var p struct {
		URL       string `json:"url"`
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "Target.createTarget":
		f.reply(m, map[string]any{"targetId": "MAIN"})
	case "Target.attachToTarget":
		f.reply(m, map[string]any{"sessionId": "S1"})
	case "Page.navigate":
		f.navigate(m, p.URL)
	case "Fetch.continueRequest":
		f.reply(m, map[string]any{})
		f.proceed(p.RequestID)
	case "Fetch.failRequest":
		f.reply(m, map[string]any{})
		f.refuse(p.RequestID)
	case "Fetch.fulfillRequest":
		f.reply(m, map[string]any{})
		f.answer(p.RequestID, m.Params)
	case "Runtime.runIfWaitingForDebugger":
		f.reply(m, map[string]any{})
		if m.SessionID == "S2" && f.isolatedNav != "" {
			f.pause(pausedReq{url: f.isolatedNav, frame: "CHILD2", session: "S2"})
		}
	case "Runtime.evaluate":
		f.evaluate(m)
	case "Fetch.enable":
		if m.SessionID == "S3" {
			// As Chrome answers on a worker target.
			f.send(map[string]any{"id": m.ID, "sessionId": m.SessionID, "error": map[string]any{"code": -32601, "message": "'Fetch.enable' wasn't found"}})
			return
		}
		f.reply(m, map[string]any{})
	default:
		f.reply(m, map[string]any{})
	}
}

// navigate starts a navigation, whose document request is paused. The
// preferences page needs no request, and commits and loads at once.
func (f *fakeCDP) navigate(m cdpMessage, target string) {
	if target == prefsPage {
		f.href = target
		f.reply(m, map[string]any{"frameId": "MAIN"})
		f.navigated(true)
		return
	}
	f.navID = m.ID
	f.pause(pausedReq{url: target, frame: "MAIN", session: "S1"})
}

// isCheck reports a URL on the proxy check's domain.
func isCheck(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(u.Hostname(), "."+proxyCheckDomain)
}

// evaluate answers the check's read of the page's text, or the poll's of
// its location and markup.
func (f *fakeCDP) evaluate(m cdpMessage) {
	var p struct {
		Expression string `json:"expression"`
	}
	_ = json.Unmarshal(m.Params, &p)
	if m.SessionID == "S3" {
		if f.failWorkerHold {
			f.send(map[string]any{"id": m.ID, "sessionId": m.SessionID, "error": map[string]any{"code": -32000, "message": "invented: execution context was destroyed"}})
			return
		}
		f.reply(m, map[string]any{"result": map[string]any{"type": "undefined"}})
		return
	}
	if strings.Contains(p.Expression, "network_prediction_options") {
		var v any = 2
		if f.preload == "missing" {
			v = nil
		} else if f.preload != nil {
			v = f.preload
		}
		f.reply(m, map[string]any{"result": map[string]any{"type": "number", "value": v}})
		return
	}
	if !strings.Contains(p.Expression, "location.href") {
		text := "Sign in to the invented corporate network."
		if u, err := url.Parse(f.href); err == nil && isCheck(f.href) {
			text = f.checkText(u)
		}
		f.reply(m, map[string]any{"result": map[string]any{"type": "string", "value": text}})
		return
	}
	pages := f.html[f.href]
	html := ""
	if len(pages) > 0 {
		html = pages[min(f.evals, len(pages)-1)]
	}
	f.evals++
	f.reply(m, map[string]any{"result": map[string]any{"type": "object", "value": []string{f.href, html}}})
}

// checkText is the check page as the browser shows it: the read's proxy's
// answer, or another proxy's page.
func (f *fakeCDP) checkText(u *url.URL) string {
	switch f.bypass {
	case "other":
		return "Access to this site is managed by your organisation's invented proxy."
	case "reflect":
		return "ERROR The requested URL could not be retrieved. While trying to retrieve the URL: " + u.String() +
			" Unable to determine IP address from host name " + u.Hostname() + " The DNS server returned: Name Error."
	}
	return f.checkBody
}

// checkPage loads the proxy check's page the browser was let request, as
// the read's proxy serves it, or as a browser that skips the proxy does:
// failed, another proxy's page, or a portal's redirect. Its commit and load
// are sent as Chrome sends them.
func (f *fakeCDP) checkPage(req pausedReq) {
	switch f.bypass {
	case "dns":
		f.send(map[string]any{"id": f.navID, "sessionId": "S1", "result": map[string]any{"frameId": "MAIN", "errorText": "net::ERR_NAME_NOT_RESOLVED"}})
		f.navID = 0
		return
	case "portal":
		f.pause(pausedReq{url: "http://intranet.corp.example/sso", frame: "MAIN", session: "S1", kind: "XHR"})
		f.pause(pausedReq{url: "http://portal.corp.example/login", frame: "MAIN", session: "S1"})
		return
	}
	f.href = req.url
	f.checkBody = "drsh proxy check " + fakeCheck.secret
	if f.proxyArgs != "" {
		f.checkBody = fetchThroughArgsProxy(f.proxyArgs, req.url)
	}
	f.send(map[string]any{"id": f.navID, "sessionId": "S1", "result": map[string]any{"frameId": "MAIN"}})
	f.navID = 0
	f.navigated(true)
}

// fetchThroughArgsProxy is target as fetched through the proxy the fake
// browser's arguments name, or why not.
func fetchThroughArgsProxy(argsFile, target string) string {
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		return err.Error()
	}
	for _, a := range strings.Split(string(raw), "\n") {
		if addr, ok := strings.CutPrefix(a, "--proxy-server=http://"); ok {
			resp, err := proxiedClient(addr).Get(target)
			if err != nil {
				return err.Error()
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			return string(body)
		}
	}
	return "no --proxy-server"
}

// fakeCheck is a proxy check the fake answers, as the read's proxy would.
var fakeCheck = proxyCheck{url: "http://invented0id." + proxyCheckDomain + "/", secret: "invented0secret"}

// opts holds a render to domains with the fake's check, fetching from the
// fake's origin.
func (f *fakeCDP) opts(domains []string) renderOptions {
	return renderOptions{domains: domains, check: fakeCheck, fetch: newPageClient(f)}
}

// RoundTrip is the origin drsh fetches the page's requests from.
func (f *fakeCDP) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL.String()
	f.mu.Lock()
	f.fetched = append(f.fetched, u)
	next, redirect := f.redirects[u]
	code, hang, delay := f.status[u], f.hang[u], f.delay[u]
	f.mu.Unlock()
	select {
	case <-time.After(delay):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	if hang {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	if strings.Contains(r.URL.Hostname(), "private") {
		return nil, fmt.Errorf("%w: address 10.0.0.8 (host %s)", errBlockedTarget, r.URL.Hostname())
	}
	h := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
	switch {
	case redirect:
		h.Set("Location", next)
		if code == 0 {
			code = http.StatusFound
		}
	case code == 0:
		code = http.StatusOK
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(appShell)), Request: r}, nil
}

// pause announces a request, as the browser does under Fetch.
func (f *fakeCDP) pause(req pausedReq) {
	f.nextReq++
	id := fmt.Sprintf("req-%d", f.nextReq)
	f.paused[id] = req
	kind := req.kind
	if kind == "" {
		kind = "Document"
	}
	headers := map[string]string{"User-Agent": "invented-browser/1.0", "Accept-Encoding": "gzip, deflate, br"}
	params := map[string]any{"requestId": id, "frameId": req.frame, "resourceType": kind,
		"request": map[string]any{"url": req.url, "method": "GET", "headers": headers}}
	f.send(map[string]any{"method": "Fetch.requestPaused", "sessionId": req.session, "params": params})
}

// proceed sends a request the browser was let send itself: the proxy
// check's page loads, anything else is only recorded.
func (f *fakeCDP) proceed(id string) {
	req := f.paused[id]
	f.continued = append(f.continued, req.url)
	if isCheck(req.url) {
		f.checkPage(req)
	}
}

// answer takes the answer drsh fulfilled a request with: a redirect leads
// to its Location, a main-frame document commits.
func (f *fakeCDP) answer(id string, params json.RawMessage) {
	req := f.paused[id]
	f.fulfilled = append(f.fulfilled, req.session+" "+req.url)
	if html, ok := f.fills[req.url]; ok {
		f.html[f.href] = []string{html}
	}
	var p struct {
		ResponseCode    int `json:"responseCode"`
		ResponseHeaders []struct {
			Name, Value string
		} `json:"responseHeaders"`
	}
	_ = json.Unmarshal(params, &p)
	if p.ResponseCode >= 300 && p.ResponseCode <= 399 {
		for _, h := range p.ResponseHeaders {
			if h.Name == "Location" {
				f.pause(pausedReq{url: h.Value, frame: req.frame, session: req.session, kind: req.kind})
				return
			}
		}
	}
	if req.kind == "" {
		f.commit(req)
	}
}

// refuse fails a request; a main frame's fails its navigation or, for a
// script's, leaves the tab on the browser's error page, as Chrome does.
func (f *fakeCDP) refuse(id string) {
	req := f.paused[id]
	f.failed = append(f.failed, req.session+" "+req.url)
	if req.frame != "MAIN" || req.kind != "" {
		return
	}
	if f.navID != 0 {
		f.send(map[string]any{"id": f.navID, "sessionId": "S1", "result": map[string]any{"frameId": "MAIN", "errorText": "net::ERR_BLOCKED_BY_CLIENT"}})
		f.navID = 0
		return
	}
	f.href = chromeError
	f.navigated(true)
}

// commit shows an answered main-frame document.
func (f *fakeCDP) commit(req pausedReq) {
	if req.frame != "MAIN" {
		return
	}
	f.href = req.url
	if f.navID == 0 {
		f.navigated(!f.scriptNavNoLoad)
		return
	}
	f.send(map[string]any{"id": f.navID, "sessionId": "S1", "result": map[string]any{"frameId": "MAIN"}})
	f.navID = 0
	f.send(map[string]any{"method": "Page.frameNavigated", "sessionId": "S1", "params": map[string]any{"frame": map[string]any{"id": "MAIN", "url": req.url}}})
	for _, fr := range f.frames {
		f.pause(pausedReq{url: fr, frame: "CHILD", session: "S1"})
	}
	if f.isolatedNav != "" {
		f.attach("S2", "CHILD2", "iframe")
	}
	if f.worker != "" {
		f.attach("S3", "WORKER", f.worker)
	}
	for _, sub := range f.subresources {
		f.pause(sub)
	}
	if f.scriptNav != "" {
		f.pause(pausedReq{url: f.scriptNav, frame: "MAIN", session: "S1"})
	}
	if !f.noLoad {
		f.send(map[string]any{"method": "Page.loadEventFired", "sessionId": "S1", "params": map[string]any{"timestamp": 1}})
	}
}

// attach announces a target the page started, paused, as auto-attach does.
func (f *fakeCDP) attach(session, target, kind string) {
	f.send(map[string]any{"method": "Target.attachedToTarget", "sessionId": "S1", "params": map[string]any{
		"sessionId": session, "waitingForDebugger": true, "targetInfo": map[string]any{"targetId": target, "type": kind},
	}})
}

// navigated commits a later main-frame document, and loads it if load.
func (f *fakeCDP) navigated(load bool) {
	f.send(map[string]any{"method": "Page.frameNavigated", "sessionId": "S1", "params": map[string]any{"frame": map[string]any{"id": "MAIN", "url": f.href}}})
	if load {
		f.send(map[string]any{"method": "Page.loadEventFired", "sessionId": "S1", "params": map[string]any{"timestamp": 2}})
	}
}

func (f *fakeCDP) reply(m cdpMessage, result any) {
	msg := map[string]any{"id": m.ID, "result": result}
	if m.SessionID != "" {
		msg["sessionId"] = m.SessionID
	}
	f.send(msg)
}

// send writes msg to the client. A failed write is not logged: it is the
// client gone, which its own side reports, and the fake's goroutine can
// outlive the test it would log to.
func (f *fakeCDP) send(msg any) {
	raw, _ := json.Marshal(msg)
	_ = f.conn.write(raw)
}

func (f *fakeCDP) record() (continued, failed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.continued...), append([]string(nil), f.failed...)
}

// answered is what drsh fulfilled and what it fetched from the origin.
func (f *fakeCDP) answered() (fulfilled, fetched []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.fulfilled...), append([]string(nil), f.fetched...)
}

// fakeWS is the server half of a WebSocket, for the fake endpoint: frames
// out unmasked and, to check the client masks its own, frames in masked.
type fakeWS struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
}

func acceptFakeWS(w http.ResponseWriter, r *http.Request) (*fakeWS, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "not a websocket", http.StatusBadRequest)
		return nil, errors.New("not a websocket")
	}
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
	return &fakeWS{conn: conn, br: rw.Reader}, nil
}

func (s *fakeWS) read() ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(s.br, h[:]); err != nil {
		return nil, err
	}
	if h[1]&0x80 == 0 {
		return nil, errors.New("client frame not masked")
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(s.br, b[:]); err != nil {
			return nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(s.br, b[:]); err != nil {
			return nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	var mask [4]byte
	if _, err := io.ReadFull(s.br, mask[:]); err != nil {
		return nil, err
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(s.br, p); err != nil {
		return nil, err
	}
	for i := range p {
		p[i] ^= mask[i%4]
	}
	if h[0]&0x0f == wsClose {
		return nil, io.EOF
	}
	return p, nil
}

// write sends p split in two fragments with a ping between them, so the
// client's reassembly and its pong are exercised on every message.
func (s *fakeWS) write(p []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	half := len(p) / 2
	if err := s.frame(wsText, false, p[:half]); err != nil {
		return err
	}
	if err := s.frame(wsPing, true, []byte("hi")); err != nil {
		return err
	}
	return s.frame(wsContinuation, true, p[half:])
}

func (s *fakeWS) frame(op byte, fin bool, p []byte) error {
	b0 := op
	if fin {
		b0 |= 0x80
	}
	hdr := []byte{b0}
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126)
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_, err := s.conn.Write(append(hdr, p...))
	return err
}

// dialFake connects a CDP client to f.
func dialFake(t *testing.T, ctx context.Context, f *fakeCDP) *cdpClient {
	t.Helper()
	ws, err := dialWebSocket(ctx, f.endpoint())
	if err != nil {
		t.Fatal(err)
	}
	c := newCDP(ws)
	t.Cleanup(func() { c.Close() })
	return c
}

const (
	appShell     = `<html><head><title>Invented Tide App</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`
	renderedTide = `<html><head><title>Invented Tide App</title></head><body><main><h1>Tide tables</h1><p>The invented harbour sees two high tides a day, the higher near dawn.</p></main><script src="/app.js"></script></body></html>`
)

func TestRenderPageReadsTheRenderedPage(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
	if err != nil {
		t.Fatal(err)
	}
	if page.Reader != ReaderBrowser || page.FinalURL != "https://tides.example/app" || page.Title != "Invented Tide App" {
		t.Errorf("page = %+v", page)
	}
	if !strings.Contains(page.Content, "two high tides a day") {
		t.Errorf("content = %q", page.Content)
	}
}

// A page that fills in after load shows a placeholder, then its text; the
// read waits for the text to hold still across two polls.
func TestRenderPageWaitsForTextToSettle(t *testing.T) {
	f := newFakeCDP(t)
	changing := strings.Replace(renderedTide, "two high tides", "some tides", 1)
	f.html["https://tides.example/app"] = []string{appShell, changing, renderedTide, renderedTide}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.Content, "two high tides") {
		t.Errorf("took the page before it settled: %q", page.Content)
	}
}

// --domains holds at every hop the browser's navigation takes, the first
// URL included, and a hop to a private address is refused with or without
// a list. A frame off the list is refused without failing the page.
func TestRenderPageHoldsNavigationsToScope(t *testing.T) {
	for name, tc := range map[string]struct {
		start, hop string
		domains    []string
		want       error
	}{
		"redirect off the list":  {"https://tides.example/app", "https://elsewhere.example/app", []string{"tides.example"}, errOffScope},
		"first url off the list": {"https://elsewhere.example/app", "", []string{"tides.example"}, errOffScope},
		"redirect to loopback":   {"https://tides.example/app", "http://127.0.0.1:8080/admin", nil, errBlockedTarget},
		"redirect to metadata":   {"https://tides.example/app", "http://169.254.169.254/latest", []string{"tides.example"}, errBlockedTarget},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			if tc.hop != "" {
				f.redirects[tc.start] = tc.hop
			}
			f.html[tc.hop] = []string{renderedTide}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := renderPage(ctx, dialFake(t, ctx, f), tc.start, f.opts(tc.domains))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			_, failed := f.record()
			refused := tc.hop
			if refused == "" {
				refused = tc.start
			}
			if len(failed) != 1 || failed[0] != "S1 "+refused {
				t.Errorf("failed requests = %v, want %s", failed, refused)
			}
		})
	}
}

const chromeError = "chrome-error://chromewebdata/"

// A page whose script navigates off the list after load is refused for that
// reason, not read as the browser's error page it is left on.
func TestRenderPageRefusesScriptNavigationOffScope(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{appShell}
	f.html[chromeError] = []string{`<html><head><title>tides.example</title></head><body><main><p>This page has been blocked by the browser, an invented error page.</p></main></body></html>`}
	f.scriptNav = "https://elsewhere.example/app"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts([]string{"tides.example"}))
	if !errors.Is(err, errOffScope) {
		t.Fatalf("err = %v, want off scope", err)
	}
}

// A frame the browser puts in a process of its own gets a session of its
// own. It is held to the list too: its documents are paused before it is
// let run, and one off the list is refused in its session.
func TestRenderPageHoldsIsolatedFramesToScope(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	f.isolatedNav = "https://elsewhere.example/frame"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts([]string{"tides.example"}))
	if err != nil || page == nil {
		t.Fatalf("page %+v, err %v", page, err)
	}
	f.mu.Lock()
	calls, failed := append([]string(nil), f.calls...), append([]string(nil), f.failed...)
	f.mu.Unlock()
	order := map[string]int{}
	for i, c := range calls {
		if _, seen := order[c]; !seen {
			order[c] = i
		}
	}
	fetch, ok1 := order["S2 Fetch.enable"]
	run, ok2 := order["S2 Runtime.runIfWaitingForDebugger"]
	if !ok1 || !ok2 || fetch > run {
		t.Errorf("the isolated frame ran before its documents were vetted: %q", calls)
	}
	if _, ok := order["S2 Target.setAutoAttach"]; !ok {
		t.Errorf("the isolated frame's own frames are not attached: %q", calls)
	}
	if script, ok := order["S2 Page.addScriptToEvaluateOnNewDocument"]; !ok || script > run {
		t.Errorf("the isolated frame ran before its sockets were removed: %q", calls)
	}
	if len(failed) != 1 || failed[0] != "S2 https://elsewhere.example/frame" {
		t.Errorf("failed = %v", failed)
	}
}

// A main-frame document answered with an error status is refused with that
// status, not read: its text is the site's error page.
func TestRenderPageRefusesErrorStatus(t *testing.T) {
	for _, code := range []int{429, 503, 404} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			f := newFakeCDP(t)
			f.status["https://tides.example/app"] = code
			f.html["https://tides.example/app"] = []string{`<html><head><title>Slow down</title></head><body><main><p>Too many requests from your network. Please try again in a few minutes, an invented error page.</p></main></body></html>`}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
			var he *httpError
			if !errors.As(err, &he) || he.Code != code {
				t.Fatalf("page %+v, err %v; want status %d", page, err, code)
			}
		})
	}
}

// A redirect's answer is let through, and the page it leads to is read.
func TestRenderPageFollowsRedirectAnswers(t *testing.T) {
	f := newFakeCDP(t)
	f.status["https://tides.example/old"] = http.StatusMovedPermanently
	f.redirects["https://tides.example/old"] = "https://tides.example/app"
	f.html["https://tides.example/app"] = []string{renderedTide}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/old", f.opts([]string{"tides.example"}))
	if err != nil || page.FinalURL != "https://tides.example/app" {
		t.Fatalf("page %+v, err %v", page, err)
	}
}

// A script that sends the page elsewhere after load starts the wait over:
// the new document is taken only once it has loaded and settled itself,
// never on the old document's load.
func TestRenderPageWaitsForANavigatedDocumentToLoad(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{appShell}
	f.html["https://tides.example/next"] = []string{renderedTide}
	f.scriptNav = "https://tides.example/next"
	f.scriptNavNoLoad = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
	if err == nil || page != nil {
		t.Fatalf("took the navigated document before it loaded: %+v", page)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the page not settling", err)
	}
}

// A browser whose requests skip the read's proxy (a policy setting its own
// proxy outranks --proxy-server) never requests the page: the check page
// does not show the proxy's secret, and the read fails before navigating.
// The check's request is the only one let out: a portal the browser's own
// proxy redirects it to, and what that portal calls, are refused and
// never fetched.
func TestRenderPageRefusesABrowserThatBypassesTheProxy(t *testing.T) {
	for _, bypass := range []string{"dns", "other", "reflect", "portal"} {
		t.Run(bypass, func(t *testing.T) {
			f := newFakeCDP(t)
			f.bypass = bypass
			f.html["https://tides.example/app"] = []string{renderedTide}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
			if !errors.Is(err, errProxyBypassed) || page != nil {
				t.Fatalf("page %+v, err %v", page, err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			navigations := 0
			for _, c := range f.calls {
				if c == "S1 Page.navigate" {
					navigations++
				}
			}
			if navigations != 1 || len(f.continued) != 1 || f.continued[0] != fakeCheck.url || len(f.fetched) != 0 {
				t.Errorf("requests went out past a bypassed proxy: calls %q, continued %q, fetched %q", f.calls, f.continued, f.fetched)
			}
			if bypass == "portal" && len(f.failed) != 2 {
				t.Errorf("the portal's requests were not refused: %q", f.failed)
			}
		})
	}
}

// Every request the page makes is fetched by drsh, never sent by the
// browser, whatever its kind and however the browser would route it: a
// private address is refused before the fetch, a name that resolves to one
// when drsh dials it, and images are refused unfetched. The domain list
// holds documents only, so a CDN's script off the list is fetched.
func TestRenderPageVetsEveryRequestThePageMakes(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	f.subresources = []pausedReq{
		{url: "https://cdn.example/app.js", frame: "MAIN", session: "S1", kind: "Script"},
		{url: "http://intranet.private.example/api", frame: "MAIN", session: "S1", kind: "XHR"},
		{url: "http://10.0.0.9/data", frame: "MAIN", session: "S1", kind: "Fetch"},
		{url: "https://cdn.example/pixel.png", frame: "MAIN", session: "S1", kind: "Image"},
		{url: "data:text/plain,tide", frame: "MAIN", session: "S1", kind: "Fetch"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts([]string{"tides.example"}))
	if err != nil || page == nil {
		t.Fatalf("page %+v, err %v", page, err)
	}
	continued, failed := f.record()
	fulfilled, fetched := f.answered()
	want := []string{"S1 http://intranet.private.example/api", "S1 http://10.0.0.9/data", "S1 https://cdn.example/pixel.png"}
	slices.Sort(failed)
	slices.Sort(want)
	if strings.Join(failed, "|") != strings.Join(want, "|") {
		t.Errorf("failed = %q, want %q", failed, want)
	}
	if !slices.Contains(fulfilled, "S1 https://cdn.example/app.js") {
		t.Errorf("fulfilled = %q", fulfilled)
	}
	if strings.Join(continued, "|") != fakeCheck.url+"|data:text/plain,tide" {
		t.Errorf("the browser sent requests itself: %q", continued)
	}
	if slices.Contains(fetched, "http://10.0.0.9/data") || slices.Contains(fetched, "https://cdn.example/pixel.png") {
		t.Errorf("refused requests were fetched: %q", fetched)
	}
}

// The page's sockets are removed before its first script runs: the script
// is in place before the page is navigated to.
func TestRenderPageRemovesSocketsBeforeThePageRuns(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	calls := append([]string(nil), f.calls...)
	f.mu.Unlock()
	// Before the proxy check too: the check's page, or a portal it is sent
	// to, is held as the page is.
	fetch := slices.Index(calls, "S1 Fetch.enable")
	script := slices.Index(calls, "S1 Page.addScriptToEvaluateOnNewDocument")
	attach := slices.Index(calls, "S1 Target.setAutoAttach")
	navigate := slices.Index(calls, "S1 Page.navigate")
	if fetch < 0 || script < 0 || attach < 0 || navigate < max(fetch, script, attach) {
		t.Errorf("the tab loaded a page before it was held: %q", calls)
	}
	for _, api := range []string{"WebSocket", "WebTransport", "RTCPeerConnection", "SharedWorker", "serviceWorker"} {
		if !strings.Contains(noSockets, `"`+api+`"`) {
			t.Errorf("noSockets leaves %s", api)
		}
	}
}

// A dedicated worker the page starts has its sockets removed before it
// runs; its requests are the page's Fetch's to pause, as a worker target
// has no Fetch. One whose sockets cannot be removed, and a shared or
// service worker, fail the read and are never let run.
func TestRenderPageHoldsWorkers(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	f.worker = "worker"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	calls := strings.Join(f.calls, "|")
	f.mu.Unlock()
	eval, run := strings.Index(calls, "S3 Runtime.evaluate"), strings.Index(calls, "S3 Runtime.runIfWaitingForDebugger")
	if eval < 0 || run < 0 || eval > run {
		t.Errorf("the worker ran before its sockets were removed: %s", calls)
	}
	for name, setup := range map[string]func(*fakeCDP){
		"sockets not removed": func(f *fakeCDP) { f.worker, f.failWorkerHold = "worker", true },
		"service worker":      func(f *fakeCDP) { f.worker = "service_worker" },
		"shared worker":       func(f *fakeCDP) { f.worker = "shared_worker" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.html["https://tides.example/app"] = []string{renderedTide}
			setup(f)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
			if err == nil || !strings.Contains(err.Error(), "worker") {
				t.Fatalf("an unheld worker let the read go on: %v", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if slices.Contains(f.calls, "S3 Runtime.runIfWaitingForDebugger") {
				t.Errorf("an unheld worker was let run: %q", f.calls)
			}
		})
	}
}

func TestRenderPageRefusesFramesOffScope(t *testing.T) {
	f := newFakeCDP(t)
	f.html["https://tides.example/app"] = []string{renderedTide}
	f.frames = []string{"https://ads.example/frame", "https://tides.example/widget"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts([]string{"tides.example"}))
	if err != nil || page == nil {
		t.Fatalf("page %+v, err %v", page, err)
	}
	_, failed := f.record()
	fulfilled, _ := f.answered()
	if len(failed) != 1 || failed[0] != "S1 https://ads.example/frame" {
		t.Errorf("failed = %v", failed)
	}
	if !slices.Contains(fulfilled, "S1 https://tides.example/widget") {
		t.Errorf("fulfilled = %v", fulfilled)
	}
}

// A browser that hangs, one that will not start and one that is missing
// all leave the page to its snippet within the read's time.
func TestBrowserFailuresDegradeToEmpty(t *testing.T) {
	for name, tc := range map[string]struct {
		mode, path string
		want       string
	}{
		"missing":        {"", "drsh-invented-missing-browser", "drsh-invented-missing-browser"},
		"will not start": {"exit", "", "Running as root without --no-sandbox"},
		"never answers":  {"silent", "", "gave up after"},
		"never loads":    {"ok", "", "gave up after"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.noLoad = true
			server := shellServer(t)
			b := fakeBrowserFor(t, f, tc.mode, server)
			if tc.path != "" {
				b.Path = tc.path
			}
			c := publicDirect(server, nil)
			c.HTTPClient.Timeout = 2 * time.Second
			c.Browser = b
			var logged []string
			var mu sync.Mutex
			ctx := WithSearchLog(context.Background(), func(s string) { mu.Lock(); logged = append(logged, s); mu.Unlock() })
			start := time.Now()
			_, err := c.ScrapeURL(ctx, "http://tides.example/app")
			// The HTML fetch and the render share the read's 2s; the
			// margin is for stopping the browser once it is up.
			if took := time.Since(start); took > c.HTTPClient.Timeout+time.Second {
				t.Errorf("degrading took %s of a %s read", took, c.HTTPClient.Timeout)
			}
			if !errors.Is(err, errEmptyScrape) || scrapeCode(err) != "empty" || stoppedErr(err) {
				t.Fatalf("err = %v (code %s)", err, scrapeCode(err))
			}
			mu.Lock()
			defer mu.Unlock()
			if len(logged) != 1 || !strings.Contains(logged[0], "browser") || !strings.Contains(logged[0], tc.want) {
				t.Errorf("log = %q, want a browser line with %q", logged, tc.want)
			}
		})
	}
}

// With a browser set, an empty shell is rendered by a real (fake) browser
// process, read through the proxy it was told to use, and tagged
// ReaderBrowser; the browser's profile is gone afterwards.
func TestDirectClientRendersShellWithBrowser(t *testing.T) {
	f := newFakeCDP(t)
	f.html["http://tides.example/app"] = []string{renderedTide}
	server := shellServer(t)
	b := fakeBrowserFor(t, f, "ok", server)
	argsFile := os.Getenv(fakeBrowserArgsEnv)
	c := publicDirect(server, nil)
	c.Browser = b
	page, err := c.ScrapeURL(context.Background(), "http://tides.example/app")
	if err != nil {
		t.Fatal(err)
	}
	if page.Reader != ReaderBrowser || page.URL != "http://tides.example/app" || !strings.Contains(page.Content, "two high tides") {
		t.Errorf("page = %+v", page)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(string(raw), "\n")
	var profile string
	for _, want := range []string{"--headless=new", "--proxy-server=http://127.0.0.1:", "--proxy-bypass-list=<-loopback>", "--user-data-dir="} {
		found := false
		for _, a := range args {
			if strings.HasPrefix(a, want) {
				found = true
				if want == "--user-data-dir=" {
					profile = strings.TrimPrefix(a, want)
				}
			}
		}
		if !found {
			t.Errorf("args %q lack %s", args, want)
		}
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Errorf("profile %q left behind: %v", profile, err)
	}
}

// An error status from the browser's read keeps its code, as the built-in
// reader's would: a 429 is a site refusing readers, not an empty page.
func TestDirectClientKeepsTheRenderedStatus(t *testing.T) {
	f := newFakeCDP(t)
	f.html["http://tides.example/app"] = []string{renderedTide}
	// The built-in reader's fetch gets the shell; the render's, made by
	// drsh for the browser, gets the site's refusal.
	var served sync.Mutex
	first := true
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Lock()
		shell := first
		first = false
		served.Unlock()
		if !shell {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, appShell)
	}))
	defer limited.Close()
	c := publicDirect(limited, nil)
	c.Browser = fakeBrowserFor(t, f, "ok", limited)
	_, err := c.ScrapeURL(context.Background(), "http://tides.example/app")
	if code := scrapeCode(err); code != "429" {
		t.Fatalf("code %q, err %v", code, err)
	}
}

// The HTML fetch and the render share the read's time: a fetch that spent
// most of it leaves too little to start a browser, which is then never
// started.
func TestDirectClientRendersOnlyWithinTheReadTime(t *testing.T) {
	f := newFakeCDP(t)
	f.html["http://tides.example/app"] = []string{renderedTide}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, appShell)
	}))
	defer slow.Close()
	c := publicDirect(slow, nil)
	c.HTTPClient.Timeout = 2 * time.Second
	c.Browser = fakeBrowserFor(t, f, "ok", slow)
	var logged []string
	ctx := WithSearchLog(context.Background(), func(s string) { logged = append(logged, s) })
	_, err := c.ScrapeURL(ctx, "http://tides.example/app")
	if !errors.Is(err, errEmptyScrape) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(os.Getenv(fakeBrowserArgsEnv)); !os.IsNotExist(statErr) {
		t.Errorf("a browser was started with too little time left: %v", statErr)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "no time left") {
		t.Errorf("log = %q", logged)
	}
}

// Through DirectClient, a bypassed proxy is the page's empty read, with the
// reason in the log.
func TestDirectClientDegradesWhenTheProxyIsBypassed(t *testing.T) {
	f := newFakeCDP(t)
	f.bypass = "other"
	f.html["http://tides.example/app"] = []string{renderedTide}
	server := shellServer(t)
	c := publicDirect(server, nil)
	c.Browser = fakeBrowserFor(t, f, "ok", server)
	var logged []string
	ctx := WithSearchLog(context.Background(), func(s string) { logged = append(logged, s) })
	_, err := c.ScrapeURL(ctx, "http://tides.example/app")
	if !errors.Is(err, errEmptyScrape) {
		t.Fatalf("err = %v", err)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "drsh's proxy") {
		t.Errorf("log = %q", logged)
	}
}

// Without a browser the empty shell stays empty, as it always was.
func TestDirectClientWithoutBrowserLeavesShellEmpty(t *testing.T) {
	if NewBrowser(Options{}) != nil || NewBrowser(Options{BrowserPath: "  "}) != nil {
		t.Fatal("a browser was made with no browser_path")
	}
	if c := newDirect(Options{}, 0); c.Browser != nil {
		t.Fatal("the built-in reader has a browser with no browser_path")
	}
	c := publicDirect(shellServer(t), nil)
	if _, err := c.ScrapeURL(context.Background(), "http://tides.example/app"); !errors.Is(err, errEmptyScrape) {
		t.Fatalf("err = %v", err)
	}
}

// browser_path reaches every built-in reader: the search scraper, the reader
// of model-named URLs and the revisit reader.
func TestBrowserPathReachesEveryDirectReader(t *testing.T) {
	o := Options{Scraper: ScraperDirect, BrowserPath: "chromium"}
	st, err := NewSearchToolsFrom(o, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := st.Scraper.(*DirectClient); !ok || d.Browser == nil || d.Browser.Path != "chromium" {
		t.Errorf("scraper = %#v", st.Scraper)
	}
	if st.Direct == nil || st.Direct.Browser == nil {
		t.Errorf("revisit reader = %#v", st.Direct)
	}
	o.Scraper = ScraperNone
	reader, err := NewReader(o)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := reader.Named.(*DirectClient); !ok || d.Browser == nil {
		t.Errorf("named reader = %#v", reader.Named)
	}
}

// shellServer serves the app's empty shell at every path.
func shellServer(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, appShell)
	}))
	t.Cleanup(s.Close)
	return s
}

// fakeBrowserFor is a Browser running the test binary in mode, announcing
// f's endpoint, whose fetches of the page's requests reach origin.
func fakeBrowserFor(t *testing.T, f *fakeCDP, mode string, origin *httptest.Server) *Browser {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeBrowserEnv, mode)
	t.Setenv(fakeBrowserWSEnv, f.endpoint())
	t.Setenv(fakeBrowserArgsEnv, t.TempDir()+"/args")
	f.proxyArgs = os.Getenv(fakeBrowserArgsEnv)
	return &Browser{Path: self, dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
	}}
}

// The proxy refuses a page's request to a private address, by literal or by
// name, whether tunnelled or plain.
func TestPageProxyRefusesPrivateTargets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := startPageProxy(ctx, dialPublicPage)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, target := range []string{"127.0.0.1:443", "[::1]:443", "10.0.0.8:443", "169.254.169.254:80", "localhost:443"} {
		if code := proxyConnect(t, p.Addr(), target); code != http.StatusForbidden {
			t.Errorf("CONNECT %s answered %d", target, code)
		}
	}
	client := proxiedClient(p.Addr())
	for _, target := range []string{"http://127.0.0.1/", "http://192.168.1.1/admin", "http://metadata.google.internal/"} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s answered %d", target, resp.StatusCode)
		}
	}
}

// A name that passes the literal checks is still dialled through the
// address check: here one the proxy's dialer refuses as dialPublicPage
// refuses a name resolving to a private address.
func TestPageProxyDialsThroughTheAddressCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refusing := func(context.Context, string, string) (net.Conn, error) {
		return nil, fmt.Errorf("%w: address 10.0.0.8", errBlockedTarget)
	}
	p, err := startPageProxy(ctx, refusing)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if code := proxyConnect(t, p.Addr(), "rebinding.example:443"); code != http.StatusBadGateway {
		t.Errorf("CONNECT answered %d", code)
	}
	resp, err := proxiedClient(p.Addr()).Get("http://rebinding.example/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("GET answered %d", resp.StatusCode)
	}
}

// The proxy answers its own check page, for its token only, without
// dialling; any other name under the check's domain is a request like any
// other.
func TestPageProxyAnswersItsCheckPage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialled := 0
	refusing := func(context.Context, string, string) (net.Conn, error) {
		dialled++
		return nil, errors.New("invented: no such host")
	}
	p, err := startPageProxy(ctx, refusing)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if !strings.HasSuffix(p.CheckURL(), "."+proxyCheckDomain+"/") || len(p.Secret()) != 32 || strings.Contains(p.CheckURL(), p.Secret()) {
		t.Fatalf("check %q, secret %q: the secret must be in no request", p.CheckURL(), p.Secret())
	}
	resp, err := proxiedClient(p.Addr()).Get(p.CheckURL())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), p.Secret()) || dialled != 0 {
		t.Errorf("check page: %d %q, dialled %d", resp.StatusCode, body, dialled)
	}
	resp, err = proxiedClient(p.Addr()).Get("http://0123456789abcdef." + proxyCheckDomain + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || dialled != 1 {
		t.Errorf("another token's page answered %d, dialled %d", resp.StatusCode, dialled)
	}
}

// A public page's requests go through, tunnelled and plain.
func TestPageProxyForwardsPublicRequests(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "tide data for "+r.URL.Path)
	}))
	defer origin.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	toOrigin := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
	}
	p, err := startPageProxy(ctx, toOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	resp, err := proxiedClient(p.Addr()).Get("http://tides.example/api")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "tide data for /api" {
		t.Errorf("plain body = %q", body)
	}
	conn, err := net.Dial("tcp", p.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "CONNECT tides.example:443 HTTP/1.1\r\nHost: tides.example:443\r\n\r\n")
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v %v", resp, err)
	}
	fmt.Fprintf(conn, "GET /tunnelled HTTP/1.1\r\nHost: tides.example\r\nConnection: close\r\n\r\n")
	resp, err = http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	if string(body) != "tide data for /tunnelled" {
		t.Errorf("tunnelled body = %q", body)
	}
}

func proxyConnect(t *testing.T, proxy, target string) int {
	t.Helper()
	conn, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func proxiedClient(proxy string) *http.Client {
	u := &url.URL{Scheme: "http", Host: proxy}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}
}

// The client refuses an endpoint that is not on this machine: only the
// browser a read started is ever driven.
func TestWebSocketDialsOnlyLoopback(t *testing.T) {
	for _, raw := range []string{"ws://tides.example:9222/devtools/browser/x", "wss://127.0.0.1:9222/x", "ws://10.0.0.8:9222/x"} {
		if _, err := dialWebSocket(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "not a local debugging endpoint") {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// The check's page commits and loads in the tab before the page does; it
// is never read as the page, even when the page's own answer never comes.
func TestRenderPageNeverReadsTheCheckPage(t *testing.T) {
	f := newFakeCDP(t)
	f.html[fakeCheck.url] = []string{renderedTide}
	f.hang["https://tides.example/app"] = true
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
	if page != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("page %+v, err %v; want the page not settling", page, err)
	}
}

// drsh fetches a paused request as the browser would have sent it, its
// method, body and headers, but those of one connection or encoding;
// hands back the answer decoded, with its cookies, and a redirect as it
// came.
func TestFetchPausedCarriesTheRequest(t *testing.T) {
	var got struct {
		method, body, ua, encoding string
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.body, got.ua, got.encoding = r.Method, string(b), r.UserAgent(), r.Header.Get("Accept-Encoding")
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		io.WriteString(gz, "invented tide data")
		gz.Close()
	}))
	defer origin.Close()
	client := newPageClient(http.DefaultTransport)
	var p pausedRequest
	p.Request.URL, p.Request.Method = origin.URL+"/api", http.MethodPost
	p.Request.Headers = map[string]string{"User-Agent": "invented-browser/1.0", "Accept-Encoding": "br", "Connection": "keep-alive"}
	p.Request.HasPostData = true
	p.Request.PostDataEntries = []struct {
		Bytes string `json:"bytes"`
	}{{Bytes: base64.StdEncoding.EncodeToString([]byte("q=tides"))}}
	ans, err := fetchPaused(context.Background(), client, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.body != "q=tides" || got.ua != "invented-browser/1.0" || got.encoding != "gzip" {
		t.Errorf("origin got %+v", got)
	}
	if ans.code != http.StatusOK || string(ans.body) != "invented tide data" {
		t.Errorf("answer %d %q", ans.code, ans.body)
	}
	var cookies int
	for _, h := range ans.headers {
		switch h["name"] {
		case "Content-Encoding", "Content-Length":
			t.Errorf("answer keeps %s: the body handed over is decoded", h["name"])
		case "Set-Cookie":
			cookies++
		}
	}
	if cookies != 2 {
		t.Errorf("headers = %v", ans.headers)
	}
	p.Request.URL, p.Request.Method, p.Request.PostDataEntries, p.Request.HasPostData = origin.URL+"/old", http.MethodGet, nil, false
	ans, err = fetchPaused(context.Background(), client, p)
	if err != nil || ans.code != http.StatusFound {
		t.Fatalf("redirect answer %+v, err %v; want it handed back unfollowed", ans, err)
	}
}

// drsh's fetches dial through the address check at every connection and
// never through an environment proxy: a page's name that resolves to a
// private address is refused when it is dialled, whatever it resolved to
// when vetted.
func TestBrowserFetchesDialThroughTheAddressCheck(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a private address was reached: %s", r.URL)
	}))
	defer origin.Close()
	t.Setenv("HTTP_PROXY", origin.URL)
	tr := (&Browser{}).transport()
	if tr.Proxy != nil {
		t.Error("the page's fetches go through an environment proxy")
	}
	_, err := tr.DialContext(context.Background(), "tcp", origin.Listener.Addr().String())
	if !errors.Is(err, errBlockedTarget) {
		t.Fatalf("dial err = %v, want blocked", err)
	}
}

// A page that shows a placeholder until its API answers is taken with the
// API's text, however long the answer takes within the read: the page is
// not taken while a request its text waits on is being fetched. One that
// never answers leaves the page unsettled, never read as its placeholder;
// a stream that stays open is not waited on.
func TestRenderPageWaitsForTheRequestsItsTextNeeds(t *testing.T) {
	placeholder := strings.Replace(renderedTide, "The invented harbour sees two high tides a day, the higher near dawn.", "Loading the invented tide tables for the harbour, please wait a moment.", 1)
	for name, tc := range map[string]struct {
		kind       string
		delay      time.Duration
		hang       bool
		wantFilled bool
	}{
		"slow api":       {kind: "XHR", delay: 1200 * time.Millisecond, wantFilled: true},
		"hanging api":    {kind: "Fetch", hang: true},
		"open stream":    {kind: "EventSource", hang: true},
		"slow script":    {kind: "Script", delay: 1200 * time.Millisecond, wantFilled: true},
		"slow preflight": {kind: "Preflight", delay: 1200 * time.Millisecond, wantFilled: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.html["https://tides.example/app"] = []string{placeholder}
			api := "https://api.tides.example/today"
			f.subresources = []pausedReq{{url: api, frame: "MAIN", session: "S1", kind: tc.kind}}
			f.delay[api], f.hang[api] = tc.delay, tc.hang
			f.fills[api] = renderedTide
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
			switch {
			case tc.wantFilled:
				if err != nil || !strings.Contains(page.Content, "two high tides") {
					t.Fatalf("page %+v, err %v; want the API's text", page, err)
				}
			case tc.kind == "EventSource":
				if err != nil || !strings.Contains(page.Content, "Loading the invented tide tables") {
					t.Fatalf("page %+v, err %v; an open stream held the page", page, err)
				}
			default:
				if page != nil || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("page %+v, err %v; want the page not settling", page, err)
				}
			}
		})
	}
}

// A browser whose preloading a policy turns back on, or whose preferences
// cannot be read, is not used: a preconnect skips the request pauses. The
// page is never requested.
func TestRenderPageRefusesABrowserThatPreloads(t *testing.T) {
	for name, preload := range map[string]any{"policy sets standard": 1, "policy sets wifi only": 0, "unreadable": "missing"} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.preload = preload
			f.html["https://tides.example/app"] = []string{renderedTide}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			page, err := renderPage(ctx, dialFake(t, ctx, f), "https://tides.example/app", f.opts(nil))
			if !errors.Is(err, errPreloading) || page != nil {
				t.Fatalf("page %+v, err %v", page, err)
			}
			if _, fetched := f.answered(); len(fetched) != 0 {
				t.Errorf("the page was requested: %q", fetched)
			}
		})
	}
}
