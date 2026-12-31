package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/limit"
)

// readClock is one page read's time. Waits for a turn at the host or for its
// robots.txt stop it: counted, eight pages of one slow site had the last ones
// time out before they were asked for.
type readClock struct {
	start time.Time
	limit time.Duration // 0 for none
}

func (r *readClock) left() time.Duration { return r.limit - time.Since(r.start) }

// paused runs wait off the clock.
func (r *readClock) paused(wait func() error) error {
	at := time.Now()
	err := wait()
	r.start = r.start.Add(time.Since(at))
	return err
}

func (c *DirectClient) gate() *hostGate {
	if c.hosts != nil {
		return c.hosts
	}
	return pageHosts
}

// turnFunc waits for the turn to fetch u, off clock, and returns what ends it.
type turnFunc func(ctx context.Context, u *url.URL, clock *readClock) (release func(), err error)

// turn is a page's turnFunc: it waits until u may be fetched, allowed by its
// site's robots.txt, where that is asked, and its host's turn come.
func (c *DirectClient) turn(ctx context.Context, u *url.URL, clock *readClock) (release func(), err error) {
	err = clock.paused(func() error {
		gap, err := c.robotsFor(ctx, u)
		if err != nil {
			return err
		}
		release, err = c.gate().acquire(ctx, hostKey(u), gap)
		return err
	})
	return release, err
}

// hostTurn is its host's turn alone. It is a robots.txt's turnFunc, as asking
// for the robots.txt that governs a robots.txt would never end, and reserves a
// browser's first (withDocumentTurns).
func (c *DirectClient) hostTurn(ctx context.Context, u *url.URL, clock *readClock) (release func(), err error) {
	err = clock.paused(func() error {
		release, err = c.gate().acquire(ctx, hostKey(u), 0)
		return err
	})
	return release, err
}

// get requests target and follows its redirects, each hop in its own host's
// turn: followed by the HTTP client, a hop to another host went out whatever
// that host's limit or robots.txt said. The turn of the answer returned ends
// when its body has been read or closed.
func (c *DirectClient) get(ctx context.Context, target, accept string, clock *readClock, turn turnFunc) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	var via []*http.Request
	for {
		req.Header.Set("User-Agent", userAgent)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := c.hop(ctx, req, clock, turn)
		if err != nil {
			return nil, err
		}
		next, err := redirected(ctx, req, resp)
		if next == nil && err == nil {
			return resp, nil
		}
		// Closed first, which ends this host's turn: held while waiting for
		// the next host's, two sites redirecting to each other could wait on
		// one another for good.
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		via = append(via, req)
		if err := c.checkRedirect(next, via); err != nil {
			return nil, err
		}
		req = next
	}
}

// hop makes one request, following nothing.
func (c *DirectClient) hop(ctx context.Context, req *http.Request, clock *readClock, turn turnFunc) (*http.Response, error) {
	release, err := turn(ctx, req.URL, clock)
	if err != nil {
		return nil, err
	}
	client := *c.HTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if clock.limit > 0 {
		// At least a moment, as 0 would be no limit at all.
		client.Timeout = max(clock.left(), time.Millisecond)
	}
	resp, err := client.Do(req)
	if err != nil {
		release()
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		c.restHost(req.URL, resp.Header.Get("Retry-After"))
	}
	resp.Body = &turnBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

// restHost leaves u's host alone after a 429 that gave retryAfter.
func (c *DirectClient) restHost(u *url.URL, retryAfter string) {
	asked := limit.RetryAfter(retryAfter, time.Now())
	c.gate().rest(hostKey(u), min(cmp.Or(asked, hostCooldown), maxHostWait))
}

// checkRedirect asks the HTTP client's own rule about next (directClientIn).
func (c *DirectClient) checkRedirect(next *http.Request, via []*http.Request) error {
	if c.HTTPClient.CheckRedirect != nil {
		return c.HTTPClient.CheckRedirect(next, via)
	}
	if len(via) >= 10 {
		return errors.New("too many page redirects")
	}
	return nil
}

// redirected is the request resp sends req on to, nil when it is the answer.
func redirected(ctx context.Context, req *http.Request, resp *http.Response) (*http.Request, error) {
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, nil
	}
	to := resp.Header.Get("Location")
	if to == "" {
		return nil, nil
	}
	u, err := req.URL.Parse(to)
	if err != nil {
		return nil, fmt.Errorf("unreadable redirect: %w", err)
	}
	next, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	// As the HTTP client sends it: never from https to http, nor with a
	// password.
	if from := *req.URL; from.Scheme != "https" || u.Scheme == "https" {
		from.User = nil
		next.Header.Set("Referer", from.String())
	}
	return next, nil
}

// turnBody ends a host's turn once the body has been read, or closed: what is
// done with the text after that (a PDF is parsed for up to a minute) is not
// the site's load.
type turnBody struct {
	io.ReadCloser
	release func()
}

func (b *turnBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.release()
	}
	return n, err
}

func (b *turnBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

// documentTurn waits until a document a browser asks for may be fetched. done
// ends the turn, with the answer the fetch got or nil.
type documentTurn func(ctx context.Context, address string) (done func(*pageAnswer), err error)

type documentTurnKey struct{}

// withDocumentTurns has every document a browser loads under ctx take its own
// host's turn, and be checked against its robots.txt, as the built-in reader's
// pages are: a redirect, a script or a frame can send the browser to any host.
//
// held is the turn the caller has at at's host (hostTurn). It goes to the first
// document, whose Crawl-delay starts with its fetch: started with the turn, it
// was over before a slow browser had asked for anything. It is
// given back before any other is waited for: two renders of one host, each
// holding a turn while asking for a second, would wait on each other.
// end gives it back when no document took it.
func (c *DirectClient) withDocumentTurns(ctx context.Context, at *url.URL, held func()) (_ context.Context, end func()) {
	var first sync.Once
	turn := func(ctx context.Context, address string) (func(*pageAnswer), error) {
		u, err := url.Parse(strings.TrimSpace(address))
		if err != nil {
			return nil, err
		}
		var release func()
		first.Do(func() {
			if hostKey(u) == hostKey(at) {
				release = held
			} else {
				held()
			}
		})
		if release == nil {
			release, err = c.turn(ctx, u, &readClock{})
		} else if err = c.beginHeld(ctx, u); err != nil {
			release()
		}
		if err != nil {
			return nil, err
		}
		return func(ans *pageAnswer) {
			if ans != nil && ans.code == http.StatusTooManyRequests {
				c.restHost(u, ans.header("Retry-After"))
			}
			release()
		}, nil
	}
	return context.WithValue(ctx, documentTurnKey{}, documentTurn(turn)), held
}

// beginHeld starts u's fetch in a turn its host already gave.
func (c *DirectClient) beginHeld(ctx context.Context, u *url.URL) error {
	gap, err := c.robotsFor(ctx, u)
	if err != nil {
		return err
	}
	return c.gate().begin(ctx, hostKey(u), gap)
}

// documentTurnOf is the documentTurn on ctx, nil for none.
func documentTurnOf(ctx context.Context) documentTurn {
	f, _ := ctx.Value(documentTurnKey{}).(documentTurn)
	return f
}
