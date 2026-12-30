package tools

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// BadAddress stands for an address whose credentials cannot be told apart.
const BadAddress = "[invalid endpoint URL]"

// SafeEndpoint is raw without the parts that can carry a credential: its
// userinfo, its query and fragment, and any path segment that reads as a key.
// ModelInfo keeps only the host so credentials in the URL never reach an
// artifact; an error message is an artifact too, through stderr, --jsonl and
// the run history. A gateway's ?api_key=... or /sk-.../v1 passed through
// with only the userinfo cleared. The path is kept otherwise: a missing /v1
// is the commonest wrong endpoint, and the message has to show it.
//
// A comma-separated list (SearXNG's pool) is redacted address by address. A
// comma can also be part of a password, a query or a fragment: unless every
// part is an address of its own, a list with any of those is read as one
// address.
func SafeEndpoint(raw string) string {
	var parts []string
	bare := false
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
			bare = bare || !strings.Contains(p, "://")
		}
	}
	if bare && strings.ContainsAny(raw, "@?#") {
		return SafeAddress(raw)
	}
	for i, p := range parts {
		parts[i] = SafeAddress(p)
	}
	return strings.Join(parts, ",")
}

// redactURL is one URL, scheme included, without what SafeEndpoint takes out.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return BadAddress
	}
	u.User = nil
	if u.RawQuery != "" || u.ForceQuery {
		u.RawQuery, u.ForceQuery = "redacted", false
	}
	u.Fragment, u.RawFragment = "", ""
	segs := strings.Split(u.Path, "/")
	for i, s := range segs {
		if secretLike(s) {
			segs[i] = "redacted"
		}
	}
	u.Path, u.RawPath = strings.Join(segs, "/"), ""
	return u.String()
}

// SafeAddress is SafeEndpoint for a setting that holds one address, so a comma
// is never the end of it. The userinfo is only found after a scheme:
// user:password@host is given one to be read, and shown without it.
func SafeAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	full, bare := raw, !strings.Contains(raw, "://")
	if bare {
		full = "http://" + raw
	}
	full = strings.ReplaceAll(full, ",", "%2C")
	out := redactURL(full)
	// An @ left over is a userinfo that was not read as one.
	if strings.Contains(out, "@") || splitPassword(full) {
		return BadAddress
	}
	if bare {
		out = strings.TrimPrefix(out, "http://")
	}
	return out
}

// AddressLike reports whether a model ID reads as an address pasted by mistake,
// with a scheme or without (user:password@host). Real IDs have a colon
// (qwen3:32b) or an @ (@cf/meta/llama), but no @ after a colon.
func AddressLike(model string) bool {
	_, rest, colon := strings.Cut(model, ":")
	return strings.Contains(model, "://") || strings.ContainsAny(model, "?#") || colon && strings.Contains(rest, "@")
}

// SafeModel is a model ID as messages show it: an address pasted by mistake
// goes through SafeAddress.
func SafeModel(model string) string {
	if AddressLike(model) {
		return SafeAddress(model)
	}
	return model
}

// ServiceAddress is raw, a SearXNG's or a Firecrawl's address, as messages
// name it: SafeAddress without the path. A gateway's key in the path can look
// like anything, and which server failed, and how, is told without it.
func ServiceAddress(raw string) string {
	safe := SafeAddress(raw)
	if safe == "" || safe == BadAddress {
		return safe
	}
	full, bare := safe, !strings.Contains(safe, "://")
	if bare {
		full = "http://" + safe
	}
	u, err := url.Parse(full)
	if err != nil {
		return BadAddress
	}
	u.Path, u.RawPath = "", ""
	if bare {
		return strings.TrimPrefix(u.String(), "http://")
	}
	return u.String()
}

// splitPassword reports whether raw reads as a password cut by a raw /, ? or #
// after digits: http://user:12#rest@host parses as port 12 of a host "user".
func splitPassword(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.Port() != "" && strings.Contains(u.Path+u.RawQuery+u.Fragment, "@")
}

// secretLike reports whether a path segment reads as a key or a token: a
// known key prefix, or a long run of letters and digits mixed.
func secretLike(s string) bool {
	if strings.HasPrefix(s, "sk-") || strings.HasPrefix(s, "key-") {
		return true
	}
	if len(s) < 20 {
		return false
	}
	return strings.IndexFunc(s, unicode.IsLetter) >= 0 && strings.IndexFunc(s, unicode.IsDigit) >= 0
}

// EndpointFailure preserves errors.Is/As without exposing HTTP client URLs
// through the wrapped cause's Error method.
type EndpointFailure struct {
	Detail string
	Cause  error
}

func (e *EndpointFailure) Error() string { return e.Detail }
func (e *EndpointFailure) Unwrap() error { return e.Cause }

// EndpointError redacts endpoint wherever err's text names it. The HTTP
// client's own url.Error masks only the password, so its URL is redacted too.
func EndpointError(endpoint string, err error) error {
	if err == nil {
		return nil
	}
	detail := strings.ReplaceAll(err.Error(), endpoint, SafeEndpoint(endpoint))
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		detail = strings.ReplaceAll(detail, urlErr.URL, SafeEndpoint(urlErr.URL))
	}
	// A request URL the error names is the endpoint with a route spliced in
	// before its query, so the endpoint is no substring of it: the secrets
	// themselves are taken out wherever they appear.
	return &EndpointFailure{Detail: cutSecrets(endpointSecrets(endpoint), detail), Cause: err}
}

// requestError is err, of a request to the service configured at raw, without
// raw's credentials. shown is raw as messages name it. What Go says of an
// address it cannot use quotes pieces of it (invalid port ":pa…", unsupported
// protocol scheme "user"), so none of that is kept.
func requestError(raw, shown string, err error) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	switch {
	case shown == BadAddress || !httpAddress(raw) || ok && urlErr.Op == "parse":
		return &EndpointFailure{Detail: "the address is not a valid http:// or https:// URL", Cause: err}
	case !ok:
		return &EndpointFailure{Detail: withoutSecrets(raw, err.Error()), Cause: err}
	}
	detail := fmt.Sprintf("%s %q: %s", urlErr.Op, ServiceAddress(urlErr.URL), withoutSecrets(raw, urlErr.Err.Error()))
	return &EndpointFailure{Detail: detail, Cause: err}
}

// minCutSecret is the least of a secret's start that is taken for one at the
// end of a text cut short.
const minCutSecret = 4

// minSecret is the least length of a value taken out wherever it appears. A
// shorter one ("v1", "true") is no key, and would garble the message.
const minSecret = 8

// withoutSecrets is text, an error or an answer of the service configured at
// raw, without raw's credentials: a server's 404 page repeats the path asked
// for. As in ServiceAddress, none of raw's path is kept.
func withoutSecrets(raw, text string) string {
	secrets := endpointSecrets(raw)
	if u, err := url.Parse(raw); err == nil {
		for _, path := range []string{u.Path, u.EscapedPath()} {
			if path = strings.Trim(path, "/"); path == "" {
				continue
			}
			// The slash tells a short path ("/v1") from a word.
			text = strings.ReplaceAll(text, "/"+path, "/redacted")
			secrets = append(secrets, "/"+path)
			for seg := range strings.SplitSeq(path, "/") {
				if len(seg) >= minSecret {
					secrets = append(secrets, seg)
				}
			}
		}
	}
	return cutSecrets(secrets, text)
}

// cutSecrets is text without secrets. An answer is read only so far, so the
// start of a secret at its very end goes too.
func cutSecrets(secrets []string, text string) string {
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, "redacted")
	}
	for _, secret := range secrets {
		for n := len(secret) - 1; n >= minCutSecret; n-- {
			if head, cut := strings.CutSuffix(text, secret[:n]); cut {
				return head + "redacted"
			}
		}
	}
	return text
}

// endpointSecrets are the parts of endpoint SafeEndpoint redacts: the
// userinfo, the query's values and the path segments that read as keys. The
// longest come first, so that one holding another goes whole.
func endpointSecrets(endpoint string) []string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil
	}
	var out []string
	add := func(v string) {
		if len(v) >= minSecret {
			out = append(out, v, url.QueryEscape(v), url.PathEscape(v))
		}
	}
	p, _ := u.User.Password()
	add(p)
	add(u.User.Username())
	for k, vs := range u.Query() {
		for _, v := range vs {
			add(v)
			// A short one is still told by its name.
			if v != "" {
				out = append(out, k+"="+v, url.QueryEscape(k)+"="+url.QueryEscape(v))
			}
		}
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if secretLike(seg) { // whatever its length
			out = append(out, seg, url.PathEscape(seg))
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return out
}
