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
func openCodeCost(raw any) float64 { return balanceCost(rawUsage(raw)) }

// rawUsage is the native completion usage retained by the agent framework,
// as JSON, "" for none. Streams carry it in their final usage chunk.
func rawUsage(raw any) string {
	if chunks, ok := raw.([]any); ok {
		for i := len(chunks) - 1; i >= 0; i-- {
			if usage := completionUsage(chunks[i]); usage != "" {
				return usage
			}
		}
		return ""
	}
	return completionUsage(raw)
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
