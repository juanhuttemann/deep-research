package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// listAndKey is what the check asks a server used without a key: the list, and
// a request that generates nothing.
var listAndKey = []string{"GET /v1/models", "POST /v1/chat/completions {}"}

// Doctor said a model "answers" when its server had only listed others, and
// login saved it: the first call of a run was then the one to fail.
func TestUnlistedModelFailsOnALocalServer(t *testing.T) {
	for name, tc := range map[string]struct{ model, list, detail string }{
		"unknown":                 {"missing", `{"id":"qwen"}`, "missing is not in the model list of 127.0.0.1, which has qwen"},
		"many":                    {"missing", `{"id":"a"},{"id":"b"},{"id":"c"},{"id":"d"},{"id":"e"},{"id":"f"},{"id":"g"}`, "missing is not in the model list of 127.0.0.1, which has a, b, c, d, e and 2 more"},
		"another tag on Ollama":   {"small:1b", `{"id":"small:3b","owned_by":"library"}`, "small:1b is not in"},
		"another case on vLLM":    {"Qwen", `{"id":"qwen","owned_by":"vllm"}`, "Qwen is not in"},
		"no tag outside Ollama":   {"small", `{"id":"small:latest","owned_by":"vllm"}`, "small is not in"},
		"llama.cpp router of one": {"missing", `{"id":"qwen","owned_by":"llamacpp","status":{"value":"unloaded"}}`, "missing is not in"},
	} {
		cfg, asked := modelServer(t, map[string]string{"GET /v1/models": `{"data":[` + tc.list + `]}`})
		cfg.OpenAIModel = tc.model
		c := CheckModel(context.Background(), cfg)
		if c.OK || !c.Missing || !strings.HasPrefix(c.Detail, tc.detail) || !strings.Contains(c.Fix, "drsh model") {
			t.Errorf("%s: check = %+v, want %q", name, c, tc.detail)
		}
		if want := []string{"GET /v1/models", "GET /api/v1/models"}; !slices.Equal(asked(), want) {
			t.Errorf("%s: asked %q, want %q", name, asked(), want)
		}
	}
}

// Servers name one model several ways, and the check asks the same two
// requests for any of them.
func TestListedModelPassesUnderItsOtherNames(t *testing.T) {
	for name, tc := range map[string]struct{ model, list string }{
		"as listed":             {"qwen", `{"id":"other"},{"id":"qwen"}`},
		"alias":                 {"short", `{"id":"/models/long.gguf","aliases":["short"],"owned_by":"llamacpp"},{"id":"other"}`},
		"Ollama's default tag":  {"small", `{"id":"small:latest","owned_by":"library"}`},
		"Ollama's full name":    {"registry.ollama.ai/library/SMALL:3b", `{"id":"small:3b","owned_by":"library"}`},
		"Ollama with namespace": {"me/small", `{"id":"me/small:latest","owned_by":"me"}`},
	} {
		cfg, asked := modelServer(t, map[string]string{"GET /v1/models": `{"data":[` + tc.list + `]}`})
		cfg.OpenAIModel = tc.model
		if c := CheckModel(context.Background(), cfg); !c.OK || c.Detail != "127.0.0.1 lists "+tc.model+"; "+needUnverified || !slices.Equal(asked(), listAndKey) {
			t.Errorf("%s: check = %+v after %q", name, c, asked())
		}
	}
}

// Where the list does not settle it the check passes, and says that the model
// itself was not found.
func TestUnlistedModelPassesWhereTheListDoesNotSettleIt(t *testing.T) {
	const qwen = `{"data":[{"id":"qwen"}]}`
	for name, tc := range map[string]struct{ model, list, lmStudio, harness string }{
		"empty list":                {"m", `{"data":[]}`, "", ""},
		"null list":                 {"m", `{"data":null}`, "", ""},
		"blank IDs":                 {"m", `{"data":[{"id":""}]}`, "", ""},
		"another shape":             {"m", `["qwen"]`, "", ""},
		"wildcard route":            {"m", `{"data":[{"id":"qwen"},{"id":"openai/*"}]}`, "", ""},
		"llama.cpp with one model":  {"m", `{"data":[{"id":"/models/qwen.gguf","owned_by":"llamacpp"}]}`, "", ""},
		"Ollama cloud":              {"big:120b-cloud", qwen, "", ""},
		"LM Studio key":             {"maker/qwen", qwen, `{"models":[{"key":"maker/qwen"}]}`, ""},
		"behind a harness's bridge": {"m", qwen, "", "Pi"},
	} {
		routes := map[string]string{"GET /v1/models": tc.list}
		if tc.lmStudio != "" {
			routes["GET /api/v1/models"] = tc.lmStudio
		}
		cfg, asked := modelServer(t, routes)
		cfg.OpenAIModel, cfg.Harness = tc.model, tc.harness
		want, requests := "127.0.0.1 answers, but does not list "+tc.model+"; only the endpoint was checked; "+needUnverified, listAndKey
		if tc.harness != "" {
			want, requests = "127.0.0.1 answers, but does not list "+tc.model+"; only the endpoint and key were checked", listAndKey[:1]
		}
		if c := CheckModel(context.Background(), cfg); !c.OK || c.Warn || c.Detail != want {
			t.Errorf("%s: check = %+v, want %q", name, c, want)
		}
		if tc.lmStudio == "" && !slices.Equal(asked(), requests) {
			t.Errorf("%s: asked %q, want %q", name, asked(), requests)
		}
	}
}

// A hosted provider takes names it does not list, so there a miss settles
// nothing and nothing more is asked.
func TestUnlistedModelIsNotMissingOnAHostedEndpoint(t *testing.T) {
	cfg := Config{OpenAIBaseURL: "https://api.example.com/v1", OpenAIModel: "alias"}
	if listed, missing := modelListed(context.Background(), cfg, []listedModel{{ID: "qwen"}}); listed || missing {
		t.Errorf("listed = %v, missing = %v", listed, missing)
	}
}
