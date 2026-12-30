package agent

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/tools"
)

// redactModel takes the credentials of an address set as a backup's model out
// of the backup's response. A provider repeats the model it was asked for, in
// an error above all, and that text reaches the log, the run's error and the
// saved list of models. Redacting it here covers each of them, and leaves the
// error's type and status as they are for the retry to go by.
func redactModel(resp *http.Response, model string) {
	if resp.Body == nil || !tools.AddressLike(model) {
		return
	}
	resp.Body = &redactedBody{Closer: resp.Body, lines: bufio.NewReader(resp.Body), redact: modelRedactor(model)}
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
}

// modelRedactor replaces model, and the parts of it that hold a credential: a
// provider can cut the model at a / or a colon and name one half.
func modelRedactor(model string) *strings.Replacer {
	var pairs []string
	add := func(old, shown string) {
		quoted, _ := json.Marshal(old)
		escaped := string(quoted[1 : len(quoted)-1])
		for _, form := range []string{old, escaped, strings.ReplaceAll(old, "/", `\/`), strings.ReplaceAll(escaped, "/", `\/`)} {
			pairs = append(pairs, form, shown)
		}
	}
	add(model, tools.SafeModel(model))
	rest := model
	if _, after, ok := strings.Cut(rest, "://"); ok {
		rest = after
	}
	if i := strings.LastIndex(rest, "@"); i > 0 {
		add(rest[:i], "redacted")
		if _, password, _ := strings.Cut(rest[:i], ":"); password != "" {
			add(password+"@", "redacted@")
		}
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 && i+1 < len(rest) {
		add(rest[i:], "?redacted")
	}
	return strings.NewReplacer(pairs...)
}

// redactedBody is a body redacted line by line, so a stream still arrives
// event by event.
type redactedBody struct {
	io.Closer
	lines  *bufio.Reader
	redact *strings.Replacer
	left   string
	err    error
}

func (b *redactedBody) Read(p []byte) (int, error) {
	for b.left == "" {
		if b.err != nil {
			return 0, b.err
		}
		var line string
		line, b.err = b.lines.ReadString('\n')
		b.left = b.redact.Replace(line)
	}
	n := copy(p, b.left)
	b.left = b.left[n:]
	return n, nil
}
