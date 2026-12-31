package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
)

// pausedRequest is a Fetch.requestPaused at the request stage: what the
// browser would have sent.
type pausedRequest struct {
	RequestID    string `json:"requestId"`
	FrameID      string `json:"frameId"`
	ResourceType string `json:"resourceType"`
	Request      struct {
		URL             string            `json:"url"`
		Method          string            `json:"method"`
		Headers         map[string]string `json:"headers"`
		PostData        string            `json:"postData"`
		HasPostData     bool              `json:"hasPostData"`
		PostDataEntries []struct {
			Bytes string `json:"bytes"`
		} `json:"postDataEntries"`
	} `json:"request"`
}

// body is the request's body, from its entries (base64) or its text.
func (p pausedRequest) body() ([]byte, error) {
	var b []byte
	for _, e := range p.Request.PostDataEntries {
		part, err := base64.StdEncoding.DecodeString(e.Bytes)
		if err != nil {
			return nil, err
		}
		b = append(b, part...)
	}
	switch {
	case len(b) > 0:
		return b, nil
	case p.Request.PostData != "":
		return []byte(p.Request.PostData), nil
	case p.Request.HasPostData:
		return nil, errors.New("the request's body is not available")
	}
	return nil, nil
}

// newPageClient is what drsh fetches a page's requests with, one per read:
// over rt, which for a real read dials through the address check
// (Browser.transport), with a cookie jar of the read's own, and following no
// redirect, which goes back to the browser so its next hop is vetted.
func newPageClient(rt http.RoundTripper) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Transport: rt, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// pageAnswer is a fetched answer, as Fetch.fulfillRequest takes it.
type pageAnswer struct {
	code    int
	headers []map[string]string
	body    []byte
}

func (a *pageAnswer) params(requestID string) map[string]any {
	return map[string]any{
		"requestId":       requestID,
		"responseCode":    a.code,
		"responseHeaders": a.headers,
		"body":            base64.StdEncoding.EncodeToString(a.body),
	}
}

// header is the answer's header name, in its canonical spelling, or "".
func (a *pageAnswer) header(name string) string {
	for _, h := range a.headers {
		if h["name"] == name {
			return h["value"]
		}
	}
	return ""
}

// fetchPaused makes the request p paused, with the browser's headers but
// those that describe one connection or its encoding: Go asks for and
// undoes gzip itself, and the answer goes back with the length of what is
// handed over.
func fetchPaused(ctx context.Context, client *http.Client, p pausedRequest) (*pageAnswer, error) {
	body, err := p.body()
	if err != nil {
		return nil, err
	}
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	method := p.Request.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, p.Request.URL, r)
	if err != nil {
		return nil, err
	}
	for k, v := range p.Request.Headers {
		if !connectionHeaders[http.CanonicalHeaderKey(k)] {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, renderedLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > renderedLimit {
		return nil, fmt.Errorf("answer exceeds extraction limit: %s", p.Request.URL)
	}
	ans := &pageAnswer{code: resp.StatusCode, body: data}
	for k, vs := range resp.Header {
		if connectionHeaders[k] || k == "Content-Encoding" && resp.Uncompressed {
			continue
		}
		for _, v := range vs {
			ans.headers = append(ans.headers, map[string]string{"name": k, "value": v})
		}
	}
	return ans, nil
}

// connectionHeaders describe one HTTP connection, or the encoding and
// length of a body, and are never carried across from the browser's
// request or to its answer.
var connectionHeaders = map[string]bool{
	"Host": true, "Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authorization": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true, "Content-Length": true, "Accept-Encoding": true,
}
