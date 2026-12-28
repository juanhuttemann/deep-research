package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// maxListedIDs is how many of a server's models a failed check names.
const maxListedIDs = 5

// unlistedFix is the way out of a model its server does not have.
const unlistedFix = "pull or load the model on that server, or pick another with: drsh model"

// listedModel is an entry of an OpenAI-compatible /models list, with the
// fields local servers add that say which other names they answer to.
type listedModel struct {
	ID      string   `json:"id"`
	OwnedBy string   `json:"owned_by"`
	Aliases []string `json:"aliases"`
	// Status is what a llama.cpp router says of each of its models. A
	// llama-server that runs one model gives none.
	Status json.RawMessage `json:"status"`
}

// parseModels reads a /models answer. One in another shape is no list, not an
// error: the endpoint did answer, and a run may well work there.
func parseModels(body []byte) []listedModel {
	var list struct {
		Data []listedModel `json:"data"`
	}
	if json.Unmarshal(body, &list) != nil {
		return nil
	}
	return slices.DeleteFunc(list.Data, func(m listedModel) bool { return strings.TrimSpace(m.ID) == "" })
}

// answersTo reports whether the entry is the model called name.
func (m listedModel) answersTo(name string) bool {
	return m.ID == name || slices.Contains(m.Aliases, name) ||
		m.fromOllama() && ollamaName(m.ID) == ollamaName(name)
}

// fromOllama reports whether the entry looks like Ollama's, which gives a
// model's namespace as its owner. Only there do other spellings name the same
// model: vLLM, for one, refuses an ID in another case.
func (m listedModel) fromOllama() bool {
	namespace := "library"
	if parts := strings.Split(m.ID, "/"); len(parts) > 1 {
		namespace = parts[len(parts)-2]
	}
	return strings.EqualFold(m.OwnedBy, namespace)
}

// modelListed looks the configured model up in the endpoint's list. missing
// is true when the list settles that the endpoint cannot run it, which only a
// local server's does: a hosted provider can take names it does not list, and
// a harness's bridge serves the model it was started for.
func modelListed(ctx context.Context, cfg Config, models []listedModel) (listed, missing bool) {
	name := strings.TrimSpace(cfg.OpenAIModel)
	if slices.ContainsFunc(models, func(m listedModel) bool { return m.answersTo(name) }) {
		return true, false
	}
	local := cfg.harness() == "" && onLocalNetwork(hostname(cfg.OpenAIBaseURL))
	if !local || len(models) == 0 || takesUnlisted(models, name) {
		return false, false
	}
	return false, !lmStudioHas(ctx, cfg, name)
}

// takesUnlisted reports whether a local server may run name without listing
// it: a proxy with a wildcard route, a llama-server with one model, which
// answers to any name, or an Ollama passing a cloud model on.
func takesUnlisted(models []listedModel, name string) bool {
	if len(models) == 1 && models[0].OwnedBy == "llamacpp" && models[0].Status == nil {
		return true
	}
	return ollamaCloud(name) || slices.ContainsFunc(models, func(m listedModel) bool { return strings.Contains(m.ID, "*") })
}

// lmStudioHas reports whether an LM Studio has a model under the key name:
// /models gives a loaded one under its identifier, which can be another.
func lmStudioHas(ctx context.Context, cfg Config, name string) bool {
	var list struct {
		Models []lmStudioModel `json:"models"`
	}
	return askServer(ctx, cfg, diagnoseTimeout, "/api/v1/models", nil, &list) &&
		slices.ContainsFunc(list.Models, func(m lmStudioModel) bool { return m.Key == name })
}

// notListed is the reason a check gives for a model its server does not have.
func notListed(model, host string, models []listedModel) string {
	ids := make([]string, 0, maxListedIDs)
	for _, m := range models[:min(len(models), maxListedIDs)] {
		ids = append(ids, m.ID)
	}
	more := ""
	if n := len(models) - len(ids); n > 0 {
		more = fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("%s is not in the model list of %s, which has %s%s", model, host, strings.Join(ids, ", "), more)
}
