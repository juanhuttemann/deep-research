package agent

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/openai/openai-go/v3"
)

// openCodeGo identifies both the bundled legacy gateway and the Console
// inference gateway. Other OpenCode endpoints charge at catalog rates.
func openCodeGo(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || !strings.EqualFold(u.Hostname(), "opencode.ai") {
		return false
	}
	switch strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1") {
	case "/zen/go", "/inference/go", "/inference/go/openai":
		return true
	}
	return false
}

// openCodeCost is the balance charge a Go answer reports. The plan's list
// cost and allowance measure quota, not money charged.
// See https://opencode.ai/docs/console/api/inference#cost.
func openCodeCost(raw any) float64 {
	var total float64
	for _, u := range rawUsages(raw) {
		total += balanceCost(u)
	}
	return total
}

// rawUsages is the native usage of each completion the agent framework
// retained, as JSON: an answer that called tools is several. A stream carries
// its own in its final usage chunk.
func rawUsages(raw any) []string {
	parts, ok := raw.([]any)
	if !ok {
		parts = []any{raw}
	}
	var out []string
	at := map[string]int{} // a stream's completion ID, to its place in out
	for _, part := range parts {
		usage := completionUsage(part)
		if usage == "" {
			continue
		}
		if chunk, ok := part.(openai.ChatCompletionChunk); ok {
			if i, seen := at[chunk.ID]; seen {
				out[i] = usage
				continue
			}
			at[chunk.ID] = len(out)
		}
		out = append(out, usage)
	}
	return out
}

func completionUsage(raw any) string {
	switch r := raw.(type) {
	case *openai.ChatCompletion:
		if r.JSON.Usage.Valid() {
			return r.Usage.RawJSON()
		}
	case openai.ChatCompletionChunk:
		if r.JSON.Usage.Valid() {
			return r.Usage.RawJSON()
		}
	}
	return ""
}

func balanceCost(raw string) float64 {
	var usage struct {
		Cost     float64 `json:"cost"`
		OpenCode struct {
			BillingSource string `json:"billing_source"`
		} `json:"opencode"`
	}
	if json.Unmarshal([]byte(raw), &usage) != nil || usage.OpenCode.BillingSource != "balance" || usage.Cost <= 0 {
		return 0
	}
	return usage.Cost
}
