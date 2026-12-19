package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// dialFunc dials an address, as net.Dialer.DialContext does.
type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// pageProxy is the HTTP proxy one browser read sends every request through.
// The browser resolves and connects on its own, where dialPublicPage cannot
// see, so it is told to use this proxy for everything, loopback included,
// and the proxy dials through dialPublicPage: a page's script, image, API
// call or WebSocket that resolves to a private address is refused like the
// built-in reader's own fetch. The domain list is not applied here; it holds
// the page's navigations (see browserNav), not what a page loads.
type pageProxy struct {
	ln        net.Listener
	srv       *http.Server
	dial      dialFunc
	transport *http.Transport
	// ctx bounds every connection the proxy makes: the read's own.
	ctx context.Context
	// id names the one host the proxy answers itself (CheckURL), and
	// secret is its answer. The secret is in no request: a proxy that
	// echoes what it was asked for (an error page quoting the URL) shows
	// the id, never the secret.
	id, secret string

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

// startPageProxy listens on the loopback interface for one read.
func startPageProxy(ctx context.Context, dial dialFunc) (*pageProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		_ = ln.Close()
		return nil, err
	}
	p := &pageProxy{ln: ln, dial: dial, ctx: ctx, id: hex.EncodeToString(nonce[:16]), secret: hex.EncodeToString(nonce[16:]), conns: map[net.Conn]struct{}{}}
	p.transport = &http.Transport{Proxy: nil, DialContext: dial, DisableCompression: true, ResponseHeaderTimeout: 15 * time.Second}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Addr is where the browser is to send its requests.
func (p *pageProxy) Addr() string { return p.ln.Addr().String() }

// proxyCheckDomain is under .invalid, which no resolver answers: a page
// from it can only have come from this proxy.
const proxyCheckDomain = "drsh-proxy-check.invalid"

// CheckURL is the page that proves the browser sends its requests here: the
// proxy answers it itself with Secret, and nothing else can. A browser
// policy (ProxySettings) outranks the --proxy-server a read starts the
// browser with, and would route the page's requests past dialPublicPage
// without a word; a browser that shows this page's secret is using this
// proxy, at least for it (each request is vetted too: browserNav.vet).
func (p *pageProxy) CheckURL() string { return "http://" + p.id + "." + proxyCheckDomain + "/" }

// Secret is what CheckURL's page holds, and no request carries.
func (p *pageProxy) Secret() string { return p.secret }

func (p *pageProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Hostname() == p.id+"."+proxyCheckDomain {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "drsh proxy check "+p.secret)
		return
	}
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if !r.URL.IsAbs() {
		http.Error(w, "not a proxy request", http.StatusBadRequest)
		return
	}
	p.forward(w, r)
}

// tunnel connects a CONNECT request (https, wss) to its host, checked by
// name here and by address when dialled.
func (p *pageProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	if err := checkScrapeTarget("https://" + r.Host); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "cannot tunnel", http.StatusInternalServerError)
		return
	}
	up, err := p.dial(p.ctx, "tcp", r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	if !p.track(conn, up) {
		return
	}
	defer p.untrack(conn, up)
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		// What the browser sent past the request line is buffered in rw.
		_, _ = io.Copy(up, rw)
		closeWrite(up)
		close(done)
	}()
	_, _ = io.Copy(conn, up)
	closeWrite(conn)
	<-done
}

// closeWrite half-closes c where it can, so the other side sees the end.
func closeWrite(c net.Conn) {
	if tc, ok := c.(interface{ CloseWrite() error }); ok {
		_ = tc.CloseWrite()
	}
}

// hopHeaders are the headers that concern one connection, not the request.
var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// forward sends a plain-http request on. An upgrade (ws://) is not
// forwarded: a page's plain-text WebSocket is no part of its text.
func (p *pageProxy) forward(w http.ResponseWriter, r *http.Request) {
	if err := checkScrapeTarget(r.URL.String()); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if r.Header.Get("Upgrade") != "" {
		http.Error(w, "upgrade not proxied", http.StatusNotImplemented)
		return
	}
	out := r.Clone(p.ctx)
	out.RequestURI = ""
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// track records a tunnel's connections so Close ends them; false, with
// both closed, once the proxy is closed.
func (p *pageProxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, c := range conns {
			_ = c.Close()
		}
		return false
	}
	for _, c := range conns {
		p.conns[c] = struct{}{}
	}
	return true
}

func (p *pageProxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
		delete(p.conns, c)
	}
}

// Close stops the proxy and every connection it holds: http.Server's own
// Close leaves hijacked tunnels open.
func (p *pageProxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	err := p.srv.Close()
	p.transport.CloseIdleConnections()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
