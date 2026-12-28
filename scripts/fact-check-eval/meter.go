package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// limits are the most a model's request may cost: the prices, in dollars per
// million tokens, go with the request as OpenRouter's provider.max_price,
// which refuses any provider above them, and output is the most tokens a
// request that states no limit of its own can write.
type limits struct {
	prompt, completion float64
	output             int
}

// Set from OpenRouter's endpoint lists on 2026-12-28. The measured model's
// are above every provider listed, so its routing is what a user's is. The
// reviewer's leave out the dearer priority tiers.
var modelLimits = map[string]limits{
	measuredModel: {prompt: 1, completion: 4, output: 943718},
	reviewerModel: {prompt: 3, completion: 15, output: 943718},
}

// spareTokens allows for what a provider's chat template adds to a prompt, and
// as many again for an answer billed past its limit: OpenRouter's documentation
// shows one of 302 tokens for a limit of 300.
const spareTokens = 1024

// most is the highest price of a request of size bytes. A token is at least
// one byte, so the request has no more prompt tokens than bytes. The output is
// only as sure as the provider's respect for the limit, which is why the key
// has a limit of its own (cappedKey).
func (l limits) most(size, output int) float64 {
	return (float64(size+spareTokens)*l.prompt + float64(output+spareTokens)*l.completion) / 1e6
}

// charge is one request in the ledger. It is written before the request is
// sent and again, with its cost, once that is known. One never settled, as
// when the script was killed or the answer was cut off, counts as Reserved.
type charge struct {
	ID       int     `json:"id"`
	For      string  `json:"for"`
	Reserved float64 `json:"reserved_usd"`
	Settled  bool    `json:"settled,omitempty"`
	Cost     float64 `json:"cost_usd,omitempty"`
}

// overrun is an error for a request that cost more than its bound: every other
// open request's bound is then in doubt too.
func (c charge) overrun() error {
	if !c.Settled || c.Cost <= c.Reserved {
		return nil
	}
	return fmt.Errorf("request %d cost $%.4f, more than the $%.4f reserved for it: the limits in meter.go are wrong", c.ID, c.Cost, c.Reserved)
}

func (c charge) usd() float64 {
	if c.Settled {
		return c.Cost
	}
	return c.Reserved
}

// meter sends every paid request, drsh's and the reviewer's, and holds them
// together to meterUSD.
type meter struct {
	next http.RoundTripper
	key  string

	mu      sync.Mutex
	path    string
	charges []charge
	// refused is set once a request did not fit the budget. broken is why
	// the ledger can no longer be trusted: nothing is sent after it.
	refused bool
	broken  error
}

func ledgerPath(work string) string { return filepath.Join(work, "ledger.jsonl") }

func openMeter(work, key string, next http.RoundTripper) (*meter, error) {
	m := &meter{next: next, key: key, path: ledgerPath(work)}
	b, err := os.ReadFile(m.path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	// A line cut short by a crash is a reservation whose request was never
	// sent, or a settlement whose reservation stands.
	whole := b[:bytes.LastIndexByte(b, '\n')+1]
	if len(whole) < len(b) {
		if err := os.Truncate(m.path, int64(len(whole))); err != nil {
			return nil, err
		}
	}
	for line := range bytes.Lines(whole) {
		var c charge
		if err := json.Unmarshal(line, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", m.path, err)
		}
		if c.ID < 0 || c.ID > len(m.charges) {
			return nil, fmt.Errorf("%s: charge %d is out of order", m.path, c.ID)
		}
		if c.ID == len(m.charges) {
			m.charges = append(m.charges, c)
		} else {
			m.charges[c.ID] = c
		}
		m.broken = cmp.Or(m.broken, c.overrun())
	}
	return m, nil
}

// spent is what the requests made for one question or set came to, or all of
// them for "".
func (m *meter) spent(what string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sum(what)
}

func (m *meter) sum(what string) float64 {
	total := 0.0
	for _, c := range m.charges {
		if what == "" || c.For == what {
			total += c.usd()
		}
	}
	return total
}

// stopped is why no more requests can be sent, or nil.
func (m *meter) stopped() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return m.broken
	}
	if m.refused {
		return errBudget
	}
	return nil
}

var errBudget = fmt.Errorf("the $%.0f the meter allows of the budget does not cover another request", meterUSD)

// reserve puts a request in the ledger, on disk, before it is sent.
func (m *meter) reserve(what string, usd float64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return 0, m.broken
	}
	if m.sum("")+usd > meterUSD {
		m.refused = true
		return 0, errBudget
	}
	c := charge{ID: len(m.charges), For: what, Reserved: usd}
	if err := m.write(c); err != nil {
		return 0, err
	}
	m.charges = append(m.charges, c)
	return c.ID, nil
}

func (m *meter) settle(id int, usd float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.charges[id]
	if c.Settled {
		return
	}
	c.Settled, c.Cost = true, usd
	m.broken = cmp.Or(m.broken, c.overrun())
	// Kept even if it cannot be written, when it is the higher figure.
	if m.write(c) == nil || usd > c.Reserved {
		m.charges[id] = c
	}
}

// write appends c to the ledger and waits for the disk.
func (m *meter) write(c charge) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(m.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if err != nil {
		m.broken = fmt.Errorf("the ledger cannot be written: %w", err)
	}
	return err
}

// metered sends one question's or set's requests through the meter.
type metered struct {
	*meter
	what string
}

// RoundTrip reserves the most a request can cost, sends it with the prices
// that hold it to that, and settles it from the answer's usage.
func (t metered) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	body, most, err := bounded(body)
	if err != nil {
		return nil, err
	}
	id, err := t.reserve(t.what, most)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	out.Header.Set("Content-Length", fmt.Sprint(len(body)))
	out.Header.Set("Authorization", "Bearer "+t.key)
	// Left to the transport, which then also undoes the compression: the
	// cost is read from the body.
	out.Header.Del("Accept-Encoding")
	resp, err := t.next.RoundTrip(out)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			t.settle(id, 0) // never reached OpenRouter
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		t.settle(id, 0) // OpenRouter does not charge for an error
		return resp, nil
	}
	resp.Body = &billed{ReadCloser: resp.Body, settle: func(usd float64) { t.settle(id, usd) }}
	return resp, nil
}

// bounded is a request with its prices capped, and the most it can cost.
func bounded(body []byte) ([]byte, float64, error) {
	var req map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return nil, 0, fmt.Errorf("a paid request that is not JSON: %w", err)
	}
	model, _ := req["model"].(string)
	l, ok := modelLimits[model]
	if !ok {
		return nil, 0, fmt.Errorf("a request for %q, which is not part of the measurement", model)
	}
	stated := 0
	for _, name := range []string{"max_tokens", "max_completion_tokens"} {
		if n, ok := req[name].(json.Number); ok {
			if v, err := n.Int64(); err == nil && v > 0 {
				stated = max(stated, int(min(v, int64(l.output))))
			}
		}
	}
	output := cmp.Or(stated, l.output)
	provider, _ := req["provider"].(map[string]any)
	if provider == nil {
		provider = map[string]any{}
	}
	provider["max_price"] = map[string]float64{"prompt": l.prompt, "completion": l.completion, "request": 0}
	req["provider"] = provider
	out, err := json.Marshal(req)
	return out, l.most(len(out), output), err
}

// billed is an answer's body, whose cost is settled once it is read whole.
type billed struct {
	io.ReadCloser
	seen   bytes.Buffer
	settle func(usd float64)
}

func (b *billed) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.seen.Write(p[:n])
	if errors.Is(err, io.EOF) {
		b.finish()
	}
	return n, err
}

func (b *billed) Close() error {
	b.finish()
	return b.ReadCloser.Close()
}

// finish settles the cost, when the answer has said it. A reader may stop at
// the last event, before the end of the body.
func (b *billed) finish() {
	if usd, ok := costOf(b.seen.Bytes()); ok {
		b.settle(usd)
	}
}

// costOf is the usage.cost of an answer, whole or streamed as events.
func costOf(body []byte) (float64, bool) {
	usage := func(b []byte) (float64, bool) {
		var c completion
		if json.Unmarshal(b, &c) != nil || c.Usage == nil || c.Usage.Cost == nil {
			return 0, false
		}
		return *c.Usage.Cost, true
	}
	if usd, ok := usage(body); ok {
		return usd, true
	}
	cost, found := 0.0, false
	for line := range bytes.Lines(body) {
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if usd, ok := usage(data); ok {
				cost, found = usd, true
			}
		}
	}
	return cost, found
}

// bridge answers drsh's model calls on this machine and sends them on through
// the meter. Close stops it.
type bridge struct {
	url string
	srv *http.Server
}

func (m *meter) bridge(what, upstream string) (*bridge, error) {
	up, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = up.Scheme, up.Host, up.Host
			r.Out.URL.Path = strings.TrimSuffix(up.Path, "/") + strings.TrimPrefix(r.In.URL.Path, "/v1")
			r.Out.URL.RawPath = ""
		},
		Transport:     metered{m, what},
		FlushInterval: -1, // a streamed answer goes through as it comes
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			code := http.StatusBadGateway
			if m.stopped() != nil {
				code = http.StatusPaymentRequired
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": err.Error()}})
		},
	}
	mux := http.NewServeMux()
	mux.Handle("POST /v1/chat/completions", proxy) // the only paid path drsh uses
	b := &bridge{url: "http://" + ln.Addr().String() + "/v1", srv: &http.Server{Handler: mux}}
	go func() { _ = b.srv.Serve(ln) }()
	return b, nil
}

func (b *bridge) Close() { _ = b.srv.Close() }
