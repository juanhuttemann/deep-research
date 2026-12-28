package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answered(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// post sends one request through m and reads its answer.
func post(t *testing.T, m *meter, body string) error {
	t.Helper()
	c := &http.Client{Transport: metered{m, "q01"}}
	resp, err := c.Post("https://openrouter.example/api/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return errors.Join(err, resp.Body.Close())
}

const smallRequest = `{"model":"` + reviewerModel + `","max_tokens":1000}`

func TestBoundCoversTheRequest(t *testing.T) {
	for _, c := range []struct {
		body   string
		output int
	}{
		{smallRequest, 1000},
		{`{"model":"` + reviewerModel + `","max_completion_tokens":64000,"max_tokens":10}`, 64000},
		{`{"model":"` + reviewerModel + `"}`, modelLimits[reviewerModel].output},
	} {
		out, most, err := bounded([]byte(c.body))
		if err != nil {
			t.Fatal(err)
		}
		if want := (float64(len(out)+spareTokens)*3 + float64(c.output+spareTokens)*15) / 1e6; math.Abs(most-want) > 1e-12 {
			t.Errorf("%s: bound $%v, want $%v", c.body, most, want)
		}
		if !strings.Contains(string(out), `"max_price":{"completion":15,"prompt":3,"request":0}`) {
			t.Errorf("the prices are not capped: %s", out)
		}
	}
	out, _, err := bounded([]byte(`{"model":"` + measuredModel + `","seed":12345678901234567,"provider":{"sort":"price"}}`))
	if err != nil || !strings.Contains(string(out), `"seed":12345678901234567`) || !strings.Contains(string(out), `"sort":"price"`) {
		t.Errorf("the request was changed: %s, %v", out, err)
	}
	if _, _, err := bounded([]byte(`{"model":"another/model"}`)); err == nil {
		t.Error("a model with no known price was let through")
	}
}

// Killed with requests open, a review started again must count what they may
// have cost.
func TestInterruptedRequestsStayReserved(t *testing.T) {
	work := t.TempDir()
	var onDisk []byte
	m := testMeter(t, work, roundTrip(func(*http.Request) (*http.Response, error) {
		onDisk, _ = os.ReadFile(ledgerPath(work))
		return nil, errors.New("connection lost")
	}))
	if err := post(t, m, smallRequest); err == nil {
		t.Fatal("a lost connection was no error")
	}
	if !strings.Contains(string(onDisk), `"reserved_usd"`) {
		t.Error("the request was sent before its reservation was on disk")
	}
	_, most, err := bounded([]byte(smallRequest))
	if err != nil {
		t.Fatal(err)
	}
	// And a crash in the middle of writing the next line.
	f, err := os.OpenFile(ledgerPath(work), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":1,"for":"q0`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	again := testMeter(t, work, roundTrip(func(*http.Request) (*http.Response, error) {
		return answered(200, `{"usage":{"cost":0.001}}`), nil
	}))
	if got := again.spent(""); got != most {
		t.Errorf("$%v counted after the restart, want the $%v reserved", got, most)
	}
	if err := post(t, again, smallRequest); err != nil {
		t.Fatal(err)
	}
	if got := testMeter(t, work, nil).spent("q01"); math.Abs(got-most-0.001) > 1e-12 {
		t.Errorf("$%v after a settled request, want $%v", got, most+0.001)
	}
}

func TestBudgetHoldsWithRequestsOpen(t *testing.T) {
	work := t.TempDir()
	_, most, err := bounded([]byte(smallRequest))
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan struct{}, 20)
	release := make(chan struct{})
	m := testMeter(t, work, roundTrip(func(*http.Request) (*http.Response, error) {
		sent <- struct{}{}
		<-release
		return answered(200, fmt.Sprintf(`{"usage":{"cost":%v}}`, most)), nil
	}))
	// Room for three requests and a half.
	if _, err := m.reserve("before", meterUSD-3.5*most); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused := 0
	for range 10 {
		wg.Go(func() {
			if err := post(t, m, smallRequest); err != nil {
				mu.Lock()
				refused++
				mu.Unlock()
			}
		})
	}
	for range 3 {
		<-sent
	}
	close(release)
	wg.Wait()
	if refused != 7 || len(sent) != 0 || m.spent("") > meterUSD || !errors.Is(m.stopped(), errBudget) {
		t.Errorf("%d refused, %d more sent, $%v spent, stopped: %v", refused, len(sent), m.spent(""), m.stopped())
	}
}

func TestMeterSettlesByWhatIsKnown(t *testing.T) {
	_, most, err := bounded([]byte(smallRequest))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		status int
		body   string
		want   float64
	}{
		"cost":         {200, `{"usage":{"cost":0.002}}`, 0.002},
		"stream":       {200, "data: {\"choices\":[]}\n\ndata: {\"usage\":{\"cost\":0.003}}\n\ndata: [DONE]\n\n", 0.003},
		"cut off":      {200, "data: {\"choices\":[]}\n\n", most},
		"no usage":     {200, `{"choices":[]}`, most},
		"refused":      {429, `{"error":{}}`, 0},
		"over reserve": {200, `{"usage":{"cost":1}}`, 1},
	} {
		work, sent := t.TempDir(), 0
		send := roundTrip(func(*http.Request) (*http.Response, error) {
			sent++
			return answered(c.status, c.body), nil
		})
		m := testMeter(t, work, send)
		if err := post(t, m, smallRequest); err != nil {
			t.Fatal(err)
		}
		if got := m.spent(""); got != c.want {
			t.Errorf("%s: $%v, want $%v", name, got, c.want)
		}
		// Started again, it must refuse after an overrun as it did before.
		for _, m := range []*meter{m, testMeter(t, work, send)} {
			before := sent
			stopped := post(t, m, smallRequest) != nil && sent == before
			if want := name == "over reserve"; stopped != want || (m.stopped() != nil) != want {
				t.Errorf("%s: the next request was refused: %v (%v)", name, stopped, m.stopped())
			}
		}
	}
}

func TestBridgeMetersDrshsCalls(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/api/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" || !strings.Contains(string(b), "max_price") {
			t.Errorf("upstream got %s %v %s", r.URL.Path, r.Header, b)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[]}\n\ndata: {\"usage\":{\"cost\":0.004}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	m := testMeter(t, t.TempDir(), http.DefaultTransport)
	b, err := m.bridge("q07", upstream.URL+"/api/v1")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	send := func() (int, string) {
		resp, err := http.Post(b.url+"/chat/completions", "application/json", strings.NewReader(`{"model":"`+measuredModel+`","stream":true,"max_completion_tokens":64000}`))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, body := send(); code != 200 || !strings.HasSuffix(body, "[DONE]\n\n") {
		t.Errorf("HTTP %d: %s", code, body)
	}
	if got := m.spent("q07"); got != 0.004 {
		t.Errorf("$%v metered for the question, want $0.004", got)
	}
	if _, err := m.reserve("other", meterUSD-0.01); err != nil {
		t.Fatal(err)
	}
	if code, body := send(); code != http.StatusPaymentRequired || !strings.Contains(body, "budget") {
		t.Errorf("past the budget: HTTP %d: %s", code, body)
	}
}

func TestOnlyACappedKeyIsAccepted(t *testing.T) {
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/key" || r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	useOpenRouter(t, srv.URL)
	t.Setenv(keyEnv, "test-key")
	for body, ok := range map[string]bool{
		`{"data":{"limit":20,"limit_reset":null}}`:      true,
		`{"data":{"limit":5}}`:                          true,
		`{"data":{"limit":20.01,"limit_reset":null}}`:   false,
		`{"data":{"limit":20,"limit_reset":"monthly"}}`: false,
		`{"data":{"limit":null}}`:                       false,
		`{}`:                                            false,
	} {
		answer = body
		key, err := cappedKey(t.Context())
		if (err == nil) != ok || ok && key != "test-key" {
			t.Errorf("%s: error %v", body, err)
		}
		if err != nil && strings.Contains(err.Error(), "test-key") {
			t.Error("the key is in the error")
		}
	}
	t.Setenv(keyEnv, "wrong")
	if _, err := cappedKey(t.Context()); err == nil {
		t.Error("a refused key was accepted")
	}
	t.Setenv(keyEnv, "")
	if _, err := cappedKey(t.Context()); err == nil {
		t.Error("no key was accepted")
	}
}

func useOpenRouter(t *testing.T, url string) {
	t.Helper()
	old := openRouterURL
	openRouterURL = url
	t.Cleanup(func() { openRouterURL = old })
}
