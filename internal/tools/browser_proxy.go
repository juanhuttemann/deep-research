package tools

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"time"
)

// pageProxy is the HTTP proxy one browser read points its browser at. It
// answers its own check page (CheckURL) and refuses everything else without
// connecting anywhere. The page needs nothing from it: drsh fetches every
// request the page makes (browserNav.vet). What arrives here is the
// browser's own traffic (network time, component updates, sign-in and
// search services), which nobody asked for. The switches that should turn
// it off (browserArgs) leave most of it running, and which hosts it goes
// to changes between browsers and versions, so no list of them is kept.
type pageProxy struct {
	ln  net.Listener
	srv *http.Server
	// id names the one host the proxy answers (CheckURL), and secret is
	// its answer. The secret is in no request: a proxy that echoes what it
	// was asked for (an error page quoting the URL) shows the id, never
	// the secret.
	id, secret string
}

// startPageProxy listens on the loopback interface for one read.
func startPageProxy() (*pageProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		_ = ln.Close()
		return nil, err
	}
	p := &pageProxy{ln: ln, id: hex.EncodeToString(nonce[:16]), secret: hex.EncodeToString(nonce[16:])}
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
// browser with, and would let the browser's own requests out without a
// word; a browser that shows this page's secret is using this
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
	http.Error(w, "drsh's proxy refuses the browser's own requests", http.StatusForbidden)
}

// Close stops the proxy and every connection it holds.
func (p *pageProxy) Close() error { return p.srv.Close() }
