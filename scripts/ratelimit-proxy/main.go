// Command ratelimit-proxy stands in front of a real model provider and
// answers 429 to any call arriving while k are already in flight, as a
// provider with a low concurrency limit does. It reproduces a rate limit for
// the live A/B of docs/evaluation.md without depending on a provider's own,
// which is not known and changes.
//
//	go run ./scripts/ratelimit-proxy -upstream https://openrouter.ai/api/v1 -k 2
//
// then point drsh at it: OPENAI_BASE_URL=http://127.0.0.1:8429/v1. The
// request, its key included, goes to the upstream as it came; nothing is
// logged but counts. Every second while calls run, and on exit, it prints
// how many it forwarded and refused.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"
)

func main() {
	upstream := flag.String("upstream", "https://openrouter.ai/api/v1", "the provider's base URL")
	k := flag.Int64("k", 2, "calls in flight above which a call is refused with 429")
	retryAfter := flag.Int("retry-after", 2, "the Retry-After of a refusal, in seconds; 0 sends none")
	addr := flag.String("listen", "127.0.0.1:8429", "address to listen on; serves /v1")
	flag.Parse()
	up, err := url.Parse(*upstream)
	if err != nil || up.Scheme == "" || up.Host == "" {
		log.Fatalf("-upstream %q: not a URL", *upstream)
	}
	p := newProxy(up, *k, *retryAfter)
	go p.report()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() {
		<-stop
		fmt.Println(p.counts())
		os.Exit(0)
	}()
	log.Printf("forwarding http://%s/v1 to %s, refusing above %d in flight", *addr, up, *k)
	log.Fatal(http.ListenAndServe(*addr, p))
}

type proxy struct {
	rp                           *httputil.ReverseProxy
	k                            int64
	retryAfter                   int
	inFlight, forwarded, refused atomic.Int64
	peak                         atomic.Int64
}

func newProxy(up *url.URL, k int64, retryAfter int) *proxy {
	base := strings.TrimSuffix(up.Path, "/")
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = up.Scheme, up.Host, up.Host
			// /v1/chat/completions here is <upstream path>/chat/completions there.
			r.Out.URL.Path = base + strings.TrimPrefix(r.In.URL.Path, "/v1")
			r.Out.URL.RawPath = ""
		},
		// A streamed answer goes through as it comes: buffered, the model's
		// silence timer would fire on a call that is writing.
		FlushInterval: -1,
	}
	return &proxy{rp: rp, k: k, retryAfter: retryAfter}
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := p.inFlight.Add(1)
	defer p.inFlight.Add(-1)
	for peak := p.peak.Load(); n > peak && !p.peak.CompareAndSwap(peak, n); peak = p.peak.Load() {
	}
	if n > p.k {
		p.refused.Add(1)
		if p.retryAfter > 0 {
			w.Header().Set("Retry-After", fmt.Sprint(p.retryAfter))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"Too Many Requests (ratelimit-proxy)","code":429}}`)
		return
	}
	p.forwarded.Add(1)
	p.rp.ServeHTTP(w, r)
}

func (p *proxy) counts() string {
	return fmt.Sprintf("forwarded %d, refused %d (429), peak in flight %d",
		p.forwarded.Load(), p.refused.Load(), p.peak.Load())
}

// report prints the counts each second something changed.
func (p *proxy) report() {
	last := ""
	for range time.Tick(time.Second) {
		if c := p.counts(); c != last {
			log.Print(c)
			last = c
		}
	}
}
