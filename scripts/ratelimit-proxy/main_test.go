package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// The proxy is what the live A/B's rate-limited condition rests on: it must
// refuse exactly above k in flight, with the Retry-After drsh reads, and
// forward the rest to the upstream's own path, the key header included.
func TestProxyRefusesAboveKAndForwardsTheRest(t *testing.T) {
	release := make(chan struct{})
	var (
		mu    sync.Mutex
		paths []string
		auth  []string
	)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths, auth = append(paths, r.URL.Path), append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		<-release
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL + "/api/v1")
	srv := httptest.NewServer(newProxy(u, 2, 3))
	defer srv.Close()

	call := func() *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions", nil)
		req.Header.Set("Authorization", "Bearer k")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return nil
		}
		return resp
	}
	var wg sync.WaitGroup
	held := make(chan *http.Response, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); held <- call() }()
	}
	// Both held calls are in flight once the upstream has seen them.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		n := len(paths)
		mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the upstream never saw two calls")
		}
	}
	third := call()
	if third.StatusCode != http.StatusTooManyRequests || third.Header.Get("Retry-After") != "3" {
		t.Errorf("third call: %d, Retry-After %q; want 429 and 3", third.StatusCode, third.Header.Get("Retry-After"))
	}
	third.Body.Close()
	close(release)
	wg.Wait()
	close(held)
	for r := range held {
		if b, _ := io.ReadAll(r.Body); r.StatusCode != 200 || string(b) != "ok" {
			t.Errorf("held call: %d %q", r.StatusCode, b)
		}
		r.Body.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	for i := range paths {
		if paths[i] != "/api/v1/chat/completions" || auth[i] != "Bearer k" {
			t.Errorf("forwarded %q with %q; want the upstream's path and the key", paths[i], auth[i])
		}
	}
}
