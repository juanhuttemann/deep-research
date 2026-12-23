package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"strings"

	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

// contextTooSmall is a call the server's context cannot hold, whatever output
// limit it asks for. The same prompt is refused every time, so it is not
// retried (finalError). size is the context the server named, 0 when none.
type contextTooSmall struct {
	reason string
	size   int
	// local is an endpoint on the user's own machine or network, whose
	// context is a setting they can raise.
	local bool
}

func (e *contextTooSmall) Error() string {
	what, fix := "the model's context is too small for this call", "use a model with a larger context"
	if e.local {
		what = "the server's context is too small for this call"
		// Which server answers is not something the endpoint says.
		fix = "raise it (Ollama: OLLAMA_CONTEXT_LENGTH or num_ctx; LM Studio: lms load --context-length;" +
			" llama.cpp: -c) or use a model with a larger one"
	}
	if e.size > 0 {
		what += fmt.Sprintf(": it is %d tokens", e.size)
	}
	return fmt.Sprintf("%s (%s) — %s", what, strings.TrimSuffix(e.reason, "."), fix)
}

// contextRefusal is HTTP middleware outside outputLimitFallback: a context
// refusal that reaches it is one that asking for less output did not get past.
// It is read here, from the body, because the SDK's error loses the message
// when "error" is a plain string, as LM Studio sends it.
func (a *impl) contextRefusal(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	head, ok := peekRefusal(resp, err)
	if !ok {
		return resp, err
	}
	msg, code := refusalText(head)
	if !contextCodes[code] && !contextWords.MatchString(msg) {
		return resp, err
	}
	_ = resp.Body.Close()
	return nil, a.contextError(msg)
}

// streamedContextRefusal is a context refusal sent as an error event in a 200
// stream, as LM Studio's MLX engine does, or nil. Only one about the prompt
// counts: llama.cpp also says "Context size has been exceeded" of an answer
// that outgrew the context, and a second answer may be shorter.
func (a *impl) streamedContextRefusal(err error) error {
	se, ok := errors.AsType[*ssestream.StreamError](err)
	if !ok {
		return nil
	}
	msg, code := refusalText(se.Event.Data)
	if !contextCodes[code] && (!contextWords.MatchString(msg) || !promptWords.MatchString(msg)) {
		return nil
	}
	return a.contextError(msg)
}

// contextError redacts the endpoint, which a proxy's message can name.
func (a *impl) contextError(msg string) error {
	return endpointError(a.baseURL, &contextTooSmall{
		reason: clip(msg, 240), size: firstInt(contextSize, msg), local: localEndpoint(a.contextEndpoint)})
}

// contextCodes are the error codes and types that say it outright: OpenAI's,
// which vLLM and gateways copy, and llama.cpp's.
var contextCodes = map[string]bool{"context_length_exceeded": true, "exceed_context_size_error": true}

var (
	// contextWords are the refusals' wordings. A mention of the context is
	// not enough: a 400 about something else can state its size.
	contextWords = regexp.MustCompile(`(?i)(exceed|longer than|greater than|larger than|too (long|large)|maximum)[^.]{0,80}context[ _](length|size|window)` +
		`|context[ _](length|size|window)[^.]{0,80}(exceed|not enough)`)
	promptWords = regexp.MustCompile(`(?i)prompt|input|messages|request`)
	// contextSize is the context's size as vLLM and OpenAI, llama.cpp, and
	// LM Studio (two wordings) name it.
	contextSize = regexp.MustCompile(`(?:maximum context length is |available context size \(|context length of only |n_ctx: )(\d+)`)
)

// refusalText is an error body's message and its code, or its type when the
// code is not text. A body with neither gives nothing: one that echoes the
// request can quote a prompt about context windows.
func refusalText(body []byte) (msg, code string) {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return "", ""
	}
	return refusalFields(e.Error)
}

// refusalFields is refusalText of an error itself: a string or an object.
func refusalFields(raw json.RawMessage) (msg, code string) {
	if s := unquote(raw); s != "" {
		return unwrapRefusal(s, "")
	}
	var fields struct {
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Code    json.RawMessage `json:"code"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return "", ""
	}
	if code = unquote(fields.Code); code == "" {
		code = fields.Type
	}
	return unwrapRefusal(fields.Message, code)
}

// relayedStatus is the HTTP status Pi puts before the error it relays.
var relayedStatus = regexp.MustCompile(`^[45]\d\d:? `)

// unwrapRefusal is the provider's own message and code where msg is a status
// and the provider's error as JSON, which is how Pi's bridge relays one:
// `400: {"message":...}`, or `400 "..."` for an error that is a plain string.
// For OpenRouter, Pi adds the upstream provider's error on a second line: that
// one has the reason, the first only "Provider returned error". Any other msg
// is returned as it is.
func unwrapRefusal(msg, code string) (string, string) {
	inner := relayedStatus.ReplaceAllString(msg, "")
	if len(inner) == len(msg) {
		return msg, code
	}
	inner, upstream, _ := strings.Cut(inner, "\n")
	if !json.Valid([]byte(inner)) {
		return msg, code
	}
	if upstream = strings.TrimSpace(upstream); upstream != "" {
		if !json.Valid([]byte(upstream)) {
			return upstream, code
		}
		if m, c := refusalText([]byte(upstream)); m != "" {
			return m, c
		}
		if m, c := refusalFields([]byte(upstream)); m != "" {
			return m, c
		}
	}
	if m, c := refusalFields([]byte(inner)); m != "" {
		return m, c
	}
	return msg, code
}

// localEndpoint reports whether raw is on the user's machine or network:
// loopback, a private or link-local address, or a name only a local network
// resolves.
func localEndpoint(raw string) bool {
	host := strings.ToLower(strings.TrimSuffix(hostname(raw), "."))
	if host == "" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return isLoopback(host) || !strings.Contains(host, ".") ||
		strings.HasSuffix(host, ".local") || host == "host.docker.internal"
}
