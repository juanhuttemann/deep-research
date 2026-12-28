package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/juanhuttemann/deep-research/internal/ui"
)

// What the reviewer may answer.
const (
	answerSupported    = "supported"
	answerNotSupported = "not_supported"
	answerCantTell     = "cant_tell"
)

// Outcomes of one request.
const (
	outcomeAnswered = "answered"
	// outcomeInvalid is a reply that is not the answer asked for. It is
	// final: asking again until a usable one comes would be choosing.
	outcomeInvalid = "invalid"
	// outcomeError is a request no answer came back from, asked again.
	outcomeError = "error"
)

// reviewers is how many requests are open at once, maxOutputTokens what one
// may write, its reasoning included.
const (
	reviewers       = 4
	maxOutputTokens = 16000
)

// reply is one line of a set's answers file.
type reply struct {
	Item    string    `json:"item"`
	Time    time.Time `json:"time"`
	Outcome string    `json:"outcome"`
	Answer  string    `json:"answer,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Quote   string    `json:"quote,omitempty"`
	// QuoteFound is whether the quote is in the text the reviewer was given.
	QuoteFound bool   `json:"quote_found"`
	Model      string `json:"model,omitempty"`
	Error      string `json:"error,omitempty"`
}

// prompt is what the reviewer reads: only the ask, never the item around it.
func (a ask) prompt() string {
	var sb strings.Builder
	scope := func(s string) {
		if s != "" {
			sb.WriteString("\nScope: " + s)
		}
	}
	if len(a.Pages) > 0 {
		sb.WriteString(claimPrompt + "\n<CLAIM>\n" + a.Text)
		scope(a.Scope)
		sb.WriteString("\n</CLAIM>\n")
		for i, p := range a.Pages {
			fmt.Fprintf(&sb, "\n<PAGE %d>\nURL: %s\nTitle: %s\n\n%s\n</PAGE %d>\n", i+1, p.URL, p.Title, p.Text, i+1)
		}
		return sb.String()
	}
	sb.WriteString(statementPrompt + "\n<STATEMENT>\n" + a.Text + "\n</STATEMENT>\n")
	for i, p := range a.Premises {
		fmt.Fprintf(&sb, "\n<CLAIM %d>\n%s", i+1, p.Text)
		scope(p.Scope)
		fmt.Fprintf(&sb, "\n</CLAIM %d>\n", i+1)
	}
	return sb.String()
}

// holds reports whether quote is a passage of what the reviewer was given.
func (a ask) holds(quote string) bool {
	return slices.ContainsFunc(a.Pages, func(p page) bool { return ui.QuoteOnPage(quote, p.Text, p.Title) }) ||
		slices.ContainsFunc(a.Premises, func(p premise) bool { return ui.QuoteOnPage(quote, p.Text, p.Scope) })
}

func repliesPath(work, set string) string { return filepath.Join(work, "answers-"+set+".jsonl") }

func loadReplies(work, set string) ([]reply, error) {
	b, err := os.ReadFile(repliesPath(work, set))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []reply
	for line := range bytes.Lines(b) {
		var r reply
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", repliesPath(work, set), err)
		}
		out = append(out, r)
	}
	return out, nil
}

// finalReplies are the answers by item, without the failed requests.
func finalReplies(work, set string) (map[string]reply, error) {
	all, err := loadReplies(work, set)
	if err != nil {
		return nil, err
	}
	out := map[string]reply{}
	for _, r := range all {
		if r.Outcome != outcomeError {
			out[r.Item] = r
		}
	}
	return out, nil
}

// reviewAll asks the reviewer about the labelled cases, then the sample.
func reviewAll(ctx context.Context, work, cases string) error {
	// Read first: without a sample there is nothing the labelled cases'
	// score would stand beside.
	var s sample
	if err := readJSON(samplePath(work), &s); err != nil {
		return fmt.Errorf("draw the sample first: %w", err)
	}
	labelled, _, _, err := labelledItems(cases)
	if err != nil {
		return err
	}
	key, err := cappedKey(ctx)
	if err != nil {
		return err
	}
	m, err := openMeter(work, key, http.DefaultTransport)
	if err != nil {
		return err
	}
	if err := reviewSet(ctx, work, labelledSet, labelled, m, openRouterURL); err != nil {
		return err
	}
	return reviewSet(ctx, work, sampledSet, s.Items, m, openRouterURL)
}

// answers appends replies to a set's file.
type answers struct {
	mu   sync.Mutex
	path string
}

func (a *answers) add(r reply) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// reviewSet asks about every item with no answer yet, and fails when any is
// left without one.
func reviewSet(ctx context.Context, work, set string, items []item, m *meter, url string) error {
	have, err := finalReplies(work, set)
	if err != nil {
		return err
	}
	c := &client{url: url, http: &http.Client{Transport: metered{m, set}, Timeout: 10 * time.Minute}}
	file := &answers{path: repliesPath(work, set)}
	todo := make(chan item)
	errs := make([]error, reviewers)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			for it := range todo {
				errs[i] = errors.Join(errs[i], reviewOne(ctx, file, it, c))
			}
		})
	}
	for _, it := range items {
		if _, ok := have[it.ID]; !ok {
			todo <- it
		}
	}
	close(todo)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%s: some items have no answer, run review again to ask them: %w", set, err)
	}
	fmt.Printf("%s: %d items answered, $%.2f spent in total\n", set, len(items), m.spent(""))
	return nil
}

func reviewOne(ctx context.Context, file *answers, it item, c *client) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r := c.review(ctx, it.prompt())
	r.Item, r.Time = it.ID, time.Now().UTC()
	r.QuoteFound = r.Quote != "" && it.holds(r.Quote)
	if err := file.add(r); err != nil {
		return err
	}
	if r.Outcome == outcomeError {
		return fmt.Errorf("%s: %s", it.ID, r.Error)
	}
	return nil
}

// client asks the reviewer over OpenRouter's chat completions. The meter
// under http adds the key.
type client struct {
	url  string
	http *http.Client
}

var answerSchema = map[string]any{
	"type": "object", "additionalProperties": false, "required": []string{"reason", "quote", "answer"},
	"properties": map[string]any{
		"reason": map[string]any{"type": "string"},
		"quote":  map[string]any{"type": "string"},
		"answer": map[string]any{"type": "string", "enum": []string{answerSupported, answerNotSupported, answerCantTell}},
	},
}

type completion struct {
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *struct {
		Cost *float64 `json:"cost"`
	} `json:"usage"`
}

// review asks once.
func (c *client) review(ctx context.Context, prompt string) reply {
	failed := func(err error) reply { return reply{Outcome: outcomeError, Error: err.Error()} }
	body, err := json.Marshal(map[string]any{
		"model":      reviewerModel,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"reasoning":  map[string]string{"effort": reviewerEffort},
		"max_tokens": maxOutputTokens,
		"provider":   map[string]bool{"require_parameters": true},
		"response_format": map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "review", "strict": true, "schema": answerSchema}},
	})
	if err != nil {
		return failed(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return failed(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return failed(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return failed(err)
	}
	if resp.StatusCode != http.StatusOK {
		return failed(fmt.Errorf("HTTP %d: %.300s", resp.StatusCode, raw))
	}
	var got completion
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Choices) == 0 {
		return failed(fmt.Errorf("no completion in the response: %.300s", raw))
	}
	return got.reply()
}

// reply reads the answer out of a completion.
func (c completion) reply() reply {
	r := reply{Outcome: outcomeInvalid, Model: c.Model}
	choice := c.Choices[0]
	var a struct{ Answer, Reason, Quote string }
	if err := json.Unmarshal([]byte(choice.Message.Content), &a); err != nil {
		r.Error = fmt.Sprintf("not the JSON asked for (finish reason %q)", choice.FinishReason)
		return r
	}
	r.Answer, r.Reason, r.Quote = a.Answer, a.Reason, a.Quote
	switch {
	case c.Model != reviewerModel && !strings.HasPrefix(c.Model, reviewerModel+"-"):
		r.Error = "answered by another model"
	case !slices.Contains([]string{answerSupported, answerNotSupported, answerCantTell}, a.Answer):
		r.Error = "not one of the three answers"
	default:
		r.Outcome = outcomeAnswered
	}
	return r
}
