package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// noKey is auth.NoKey, which this package does not import: the key sent to a
// local server that was given none.
const noKey = "none"

// What a passed check says of a key nothing proved, on doctor's line and
// after a login.
const (
	keyUnverified  = "the key was not verified"
	needUnverified = "whether a run needs a key was not verified"
)

// checkKey finds out, for free, whether the endpoint at base takes the key
// for more than the model list it has just answered: a server can list its
// models to anyone and still refuse a completion. unverified is what stays
// unproven, "" when the key was checked.
func checkKey(ctx context.Context, cfg Config, base, host string) (unverified string, err error) {
	key := strings.TrimSpace(cfg.OpenAIAPIKey)
	public, refusal, unverified := true, "needs a key", needUnverified
	if key != noKey {
		// A list refused without the key has proved the key. A 5xx, a rate
		// limit or no answer has not, and does not show a public list either.
		status, err := keyProbe(ctx, cfg.Env, http.MethodGet, base+"/models", "")
		if err == nil && status >= 400 && status < 500 &&
			status != http.StatusRequestTimeout && status != http.StatusTooManyRequests {
			return "", nil
		}
		public, refusal, unverified = err == nil && status == http.StatusOK, "refused the key", keyUnverified
	}
	// With no model and no messages there is nothing to generate, so this
	// spends nothing. A server that checks the key first refuses it here; any
	// other answer, a 400 above all, can come before the key was looked at.
	u := base + "/chat/completions"
	status, err := keyProbe(ctx, cfg.Env, http.MethodPost, u, cfg.OpenAIAPIKey)
	if err != nil || status != http.StatusUnauthorized && status != http.StatusForbidden {
		return unverified, nil
	}
	lists := "lists its models"
	if public {
		lists += " to anyone"
	}
	return "", &statusError{status, fmt.Sprintf("%s %s but %s: POST %s: %d %s", host, lists, refusal, SafeEndpoint(u), status, http.StatusText(status))}
}

// keyProbe sends one request, a POST with an empty JSON object, and returns
// the status alone. An empty key sends no credentials at all.
func keyProbe(ctx context.Context, env *tools.Env, method, u, key string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		// Go sends a user and password in the address when no header is set.
		req.URL.User = nil
	}
	resp, err := providerHTTPClient(env).Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
