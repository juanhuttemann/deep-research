package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/openai/openai-go/v3/option"
)

const (
	// contextAskTimeout bounds asking a server for its context before a call.
	// One that is slow to say leaves the call as it was.
	contextAskTimeout = 5 * time.Second
	// minAnswerRoom is the least output limit a call is sent with. A phase's
	// JSON or a short answer needs about this much.
	minAnswerRoom = 1024
	// templateTokens is for what the server puts around the messages.
	templateTokens = 256
	// imageTokens is a high estimate for one image.
	imageTokens = 4096
)

// contextCap is how a run asks its server for the context the model is loaded
// with. ask is nil for an endpoint that is not a local server.
//
// The size is not kept between calls: asking takes milliseconds, and the
// model can be reloaded with another context during a run.
type contextCap struct {
	// ask is runningContext on the run's configuration.
	ask func(context.Context) (size int, answered bool)
	// known is set once the server answered as one of the kinds that say their
	// context, and other once it did not: it is not asked again.
	known, other atomic.Bool
}

// size is the context the model has now, 0 when unknown.
func (c *contextCap) size(ctx context.Context) int {
	if c.ask == nil || c.other.Load() {
		return 0
	}
	asking, cancel := context.WithTimeout(ctx, contextAskTimeout)
	defer cancel()
	size, answered := c.ask(asking)
	switch {
	case answered:
		c.known.Store(true)
	case ctx.Err() == nil && !c.known.Load():
		c.other.Store(true)
	}
	return size
}

// capToContext is HTTP middleware that keeps a call's prompt and output limit
// within a local server's context. Every streamed call asks for 64,000 tokens,
// and a server that accepts that on a 32,768 context is left with a limit it
// cannot honour: outputLimitFallback only helps where the server refuses.
//
// The limit is always sent: without one Ollama goes by the model's num_predict,
// which can be shorter than the answer, or on past the context. The prompt's
// size is an estimate with a margin, and a call it leaves too little room to
// answer is refused here, as a limit that small would cut the answer off.
func (a *impl) capToContext(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	served := a.contextOf(req.Context())
	if served == nil || served.ask == nil || req.Body == nil || req.Method != http.MethodPost {
		return next(req)
	}
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	fields, ok := outputLimitFields(body)
	if !ok {
		return next(withBody(req, body))
	}
	size := served.size(req.Context())
	if size <= 0 {
		return next(withBody(req, body))
	}
	prompt := promptTokens(fields)
	room := size - prompt
	if room < minAnswerRoom {
		return nil, &contextTooSmall{size: size, local: true,
			reason: fmt.Sprintf("the prompt is estimated at up to %d tokens, which leaves too little for an answer", prompt)}
	}
	var limit int
	if json.Unmarshal(fields["max_completion_tokens"], &limit) == nil && limit > room {
		body = withOutputLimit(fields, body, room)
	}
	return next(withBody(req, body))
}

// textSize adds up a prompt's estimated tokens, in hundredths, and its images.
type textSize struct{ hundredths, images int }

// promptTokens estimates the tokens in a request's messages and tools, with a
// margin that the real number should stay within.
//
// The weights are fitted to qwen3.5's counts for encyclopedia articles in nine
// languages, documentation, code, JSON and number tables. Characters alone do
// not do: they were 2.3 to 5.4 a token in English and code. Before the margin
// the estimate was mostly 0.9 to 1.1 of the count, and 0.82 for German.
func promptTokens(fields map[string]json.RawMessage) int {
	var s textSize
	for _, name := range []string{"messages", "tools"} {
		var v any
		if json.Unmarshal(fields[name], &v) == nil {
			s.add(v)
		}
	}
	return s.hundredths/100*115/100 + s.images*imageTokens + templateTokens
}

// add counts the text in v, a decoded JSON value, with its keys. An image's
// data is not text.
func (s *textSize) add(v any) {
	switch v := v.(type) {
	case string:
		s.addText(v)
	case []any:
		for _, e := range v {
			s.add(e)
		}
	case map[string]any:
		for k, e := range v {
			if k == "image_url" {
				s.images++
				continue
			}
			s.addText(k)
			s.add(e)
		}
	}
}

// runeKind is what a character's cost depends on.
type runeKind int

const (
	noKind runeKind = iota
	latinKind
	digitKind
	spaceKind
	lineKind
	punctKind
	cyrillicKind
	wideKind // Chinese, Japanese, Korean and emoji
	otherKind
)

func kindOf(r rune) runeKind {
	switch {
	case r == '\n' || r == '\r':
		return lineKind
	case r == ' ' || r == '\t':
		return spaceKind
	case r >= '0' && r <= '9':
		return digitKind
	case r < 0x250 && unicode.IsLetter(r):
		return latinKind
	case r < 0x80:
		return punctKind
	case unicode.Is(unicode.Cyrillic, r):
		return cyrillicKind
	case r >= 0x2E80:
		return wideKind
	}
	return otherKind
}

func (s *textSize) addText(text string) {
	last, at := noKind, 0
	for _, r := range text {
		kind := kindOf(r)
		if at++; kind != last {
			last, at = kind, 0
		}
		s.hundredths += runeCost(kind, r, at)
	}
}

// runeCost is what r adds, in hundredths of a token, as character number at,
// from 0, of a run of its kind.
func runeCost(kind runeKind, r rune, at int) int {
	switch kind {
	case latinKind:
		// A word is a token, a long one several, and an accent splits it.
		cost := 0
		if at%8 == 0 {
			cost = 100
		}
		if r >= 0x80 {
			cost += 100
		}
		return cost
	case digitKind:
		return 100
	case spaceKind: // a single space goes with the word after it
		if at == 1 {
			return 100
		}
		return 0
	case lineKind:
		if at == 0 {
			return 100
		}
		return 0
	case punctKind:
		if at == 0 {
			return 85
		}
		return 25
	case cyrillicKind:
		return 30
	case wideKind:
		return 65
	}
	return 40
}
