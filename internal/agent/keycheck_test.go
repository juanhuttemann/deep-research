package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// policyServer lists its models and answers completions under separate
// policies: each is given the bearer token, "" for none, and returns a status.
func policyServer(t *testing.T, list, complete func(key string) int) (Config, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Basic") {
			t.Errorf("%s %s sent the address's password", r.Method, r.URL.Path)
		}
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		asked = append(asked, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+key+" "+string(body)))
		mu.Unlock()
		policy := list
		if r.Method == http.MethodPost {
			policy = complete
		}
		w.WriteHeader(policy(key))
		_, _ = io.WriteString(w, `{"data":[{"id":"qwen"}]}`)
	}))
	t.Cleanup(srv.Close)
	return Config{OpenAIBaseURL: srv.URL + "/v1", OpenAIModel: "qwen"}, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(asked) }
}

func always(status int) func(string) int { return func(string) int { return status } }

// only answers ok to sk-good, and refused to anything else.
func only(ok, refused int) func(string) int {
	return func(key string) int {
		if key == "sk-good" {
			return ok
		}
		return refused
	}
}

// Doctor said a model "answers" with a wrong key, or none, when the server
// listed its models to anyone: the first call of a run was then refused.
func TestPublicModelListDoesNotProveTheKey(t *testing.T) {
	const list, post = "GET /v1/models", "POST /v1/chat/completions"
	for name, tc := range map[string]struct {
		key            string
		list, complete func(string) int
		ok             bool
		detail         string
		asked          []string
	}{
		"wrong key": {"sk-bad", always(200), only(400, 401), false, "127.0.0.1 lists its models to anyone but refused the key: POST ",
			[]string{list + " sk-bad", list, post + " sk-bad {}"}},
		"forbidden key": {"sk-bad", always(200), only(400, 403), false, "127.0.0.1 lists its models to anyone but refused the key: POST ",
			[]string{list + " sk-bad", list, post + " sk-bad {}"}},
		"no key where one is needed": {noKey, always(200), only(400, 401), false, "127.0.0.1 lists its models to anyone but needs a key: POST ",
			[]string{list + " none", post + " none {}"}},
		"right key, public list": {"sk-good", always(200), only(400, 401), true, "127.0.0.1 lists qwen; the key was not verified",
			[]string{list + " sk-good", list, post + " sk-good {}"}},
		"the body is checked before the key": {"sk-bad", always(200), always(422), true, "127.0.0.1 lists qwen; the key was not verified",
			[]string{list + " sk-bad", list, post + " sk-bad {}"}},
		"keyless server": {noKey, always(200), always(400), true, "127.0.0.1 lists qwen; whether a run needs a key was not verified",
			[]string{list + " none", post + " none {}"}},
		"the list needs the key": {"sk-good", only(200, 401), only(400, 401), true, "qwen via 127.0.0.1 answers",
			[]string{list + " sk-good", list}},
		"the list without a key is a bad request": {"sk-good", only(200, 400), only(400, 401), true, "qwen via 127.0.0.1 answers",
			[]string{list + " sk-good", list}},
		"rate limited without the key": {"sk-good", only(200, 429), always(400), true, "127.0.0.1 lists qwen; the key was not verified",
			[]string{list + " sk-good", list, post + " sk-good {}"}},
		"rate limited, then refused": {"sk-good", only(200, 429), always(401), false, "127.0.0.1 lists its models but refused the key: POST ",
			[]string{list + " sk-good", list, post + " sk-good {}"}},
	} {
		cfg, asked := policyServer(t, tc.list, tc.complete)
		cfg.OpenAIAPIKey = tc.key
		// A run sends the key, never the user and password of the address.
		cfg.OpenAIBaseURL = strings.Replace(cfg.OpenAIBaseURL, "http://", "http://user:pass@", 1)
		c := CheckModel(context.Background(), cfg)
		if c.OK != tc.ok || c.Warn || c.Missing || !strings.HasPrefix(c.Detail, tc.detail) || tc.ok && c.Detail != tc.detail {
			t.Errorf("%s: check = %+v, want %v %q", name, c, tc.ok, tc.detail)
		}
		if strings.Contains(c.Detail, "sk-") || strings.Contains(c.Detail, "pass") {
			t.Errorf("%s: a secret is shown: %s", name, c.Detail)
		}
		if tc.ok && (c.Unverified == "") != strings.HasSuffix(c.Detail, "answers") {
			t.Errorf("%s: unverified %q beside %q", name, c.Unverified, c.Detail)
		}
		if !slices.Equal(asked(), tc.asked) {
			t.Errorf("%s: asked %q, want %q", name, asked(), tc.asked)
		}
	}
}
