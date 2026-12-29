package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// minContext is the smallest context doctor passes without a warning. The
	// longest prompts of a standard run are about 15,000 tokens
	// (docs/local-models.md), so below this one is refused or cut short.
	minContext = 16384
	// adviseContext is what the guides start a server with.
	adviseContext = 32768
	// loadTimeout bounds loading a model into Ollama. Reading it from a slow
	// disk can take longer, and then its context stays unknown.
	loadTimeout = 60 * time.Second
	// maxContextReply bounds a server's answer about its models.
	maxContextReply = 8 << 20
)

// servedContext is what a local server says of the context the configured
// model runs with.
type servedContext struct {
	server string
	// size is the context in use, in tokens, for one call.
	size int
	// max is the most the model supports, 0 when not said. It is never
	// reported as the context in use: it only decides the advice.
	max int
	// slots is how many calls the loaded model takes at once, 0 when not said.
	slots int
	// fix is how this server's context is raised.
	fix string
}

// checkContext reports the context a local server runs the model with. The
// model line only proves that the server answers, so doctor said "ready to
// run" of an Ollama whose default context no fact-checked run fits in. ok is
// false when the server does not say.
func checkContext(ctx context.Context, cfg Config) (c Check, ok bool) {
	s, ok := localContext(ctx, cfg)
	if !ok {
		return Check{}, false
	}
	c = Check{Name: "context", OK: true, Detail: fmt.Sprintf("%d tokens in %s", s.size, s.server)}
	var fixes []string
	if s.size < minContext {
		c.Detail += ": too small for a fact-checked run"
		if s.max > 0 && s.max < minContext {
			s.fix = fmt.Sprintf("use a model with a larger context: this one supports at most %d tokens", s.max)
		}
		fixes = append(fixes, s.fix)
	}
	if s.slots > 1 && cfg.DoctorConcurrency > 1 {
		// The API gives the slots, not whether they share one context.
		c.Detail += fmt.Sprintf("; up to %d calls at once may share it, and drsh's concurrency is %d", s.slots, cfg.DoctorConcurrency)
		fixes = append(fixes, "set concurrency: 1 in config.yaml, or run with --concurrency 1")
	}
	c.Warn, c.Fix = len(fixes) > 0, strings.Join(fixes, "; and ")
	return c, true
}

// asksContext reports whether the model's endpoint may be a local server to
// ask for its context. Behind a harness it is the harness's bridge.
func asksContext(cfg Config) bool {
	return cfg.Provider != "claude" && cfg.harness() == "" && onLocalNetwork(hostname(cfg.OpenAIBaseURL))
}

// localContext asks each kind of server in turn, and stops at the one that
// answers as its kind, whether or not it says the context: another kind's
// request could make it load a model. llama.cpp and LM Studio go first, since
// they answer at once and only Ollama's answer needs a load.
func localContext(ctx context.Context, cfg Config) (servedContext, bool) {
	s, ok := askContext(ctx, cfg, ollamaContext)
	return s, ok && s.size > 0
}

// runningContext is the context of the model as it is loaded now, for a call
// about to be sent: 0 when it is not loaded or the server does not say. Unlike
// localContext it never loads an Ollama model, which the call itself does.
// answered is whether the server is of a kind that says.
func runningContext(ctx context.Context, cfg Config) (size int, answered bool) {
	s, ok := askContext(ctx, cfg, func(ctx context.Context, cfg Config) (servedContext, bool) {
		show, ok := showLocalOllama(ctx, cfg)
		if !ok {
			return servedContext{}, false
		}
		size, _ := ollamaRunning(ctx, cfg, ollamaName(cfg.OpenAIModel), show)
		return servedContext{size: size}, true
	})
	return s.size, ok
}

type contextAsker func(context.Context, Config) (servedContext, bool)

func askContext(ctx context.Context, cfg Config, ollama contextAsker) (servedContext, bool) {
	for _, ask := range []contextAsker{llamaCppContext, lmStudioContext, ollama} {
		if s, ok := ask(ctx, cfg); ok {
			return s, true
		}
	}
	return servedContext{}, false
}

type llamaCppProps struct {
	Role     string `json:"role"`
	Settings struct {
		Context int `json:"n_ctx"`
	} `json:"default_generation_settings"`
	Slots int `json:"total_slots"`
}

// llamaCppContext reads /props, whose n_ctx is one slot's. A router, which
// runs a server per model, gives 0 there and is asked for the model's own:
// without autoload, as asking would otherwise load it.
func llamaCppContext(ctx context.Context, cfg Config) (servedContext, bool) {
	var props llamaCppProps
	if !askServer(ctx, cfg, diagnoseTimeout, "/props", nil, &props) {
		return servedContext{}, false
	}
	router := props.Role == "router"
	if router {
		props = llamaCppProps{}
		query := url.Values{"model": {cfg.OpenAIModel}, "autoload": {"false"}}
		if !askServer(ctx, cfg, diagnoseTimeout, "/props?"+query.Encode(), nil, &props) {
			return servedContext{}, true
		}
	}
	s := servedContext{server: "llama.cpp", size: props.Settings.Context, fix: llamaCppFix(props.Slots)}
	if s.size > 0 && s.size < minContext {
		s.max = llamaCppMaximum(ctx, cfg)
	}
	return s, router || s.size > 0
}

// llamaCppMaximum is the context the model was trained with, 0 when not said:
// llama-server caps each slot there, whatever -c says. A server with one model
// answers to any name, so its only entry is the model's.
func llamaCppMaximum(ctx context.Context, cfg Config) int {
	var list struct {
		Data []struct {
			ID      string   `json:"id"`
			Aliases []string `json:"aliases"`
			Meta    struct {
				Trained int `json:"n_ctx_train"`
			} `json:"meta"`
		} `json:"data"`
	}
	if !askServer(ctx, cfg, diagnoseTimeout, "/v1/models", nil, &list) {
		return 0
	}
	for _, m := range list.Data {
		if len(list.Data) == 1 || m.ID == cfg.OpenAIModel || slices.Contains(m.Aliases, cfg.OpenAIModel) {
			return m.Meta.Trained
		}
	}
	return 0
}

// llamaCppFix is how to give each slot enough context. An explicit -np
// divides -c among the slots, so -c alone can be the setting that was too
// small: -c 32768 -np 4 leaves each slot 8192. A limit per slot holds
// whatever -c is, and /props does not say whether one is set.
func llamaCppFix(slots int) string {
	fix := fmt.Sprintf("restart llama-server with -c %d -np 1", adviseContext)
	if slots > 1 {
		fix += fmt.Sprintf(", or with -c %d -np %d to keep its %d slots, which share out -c", slots*adviseContext, slots, slots)
	}
	return fix + fmt.Sprintf("; if you set --kv-unified-per-slot, remove it or raise it to %d", adviseContext)
}

// lmStudioContext reads the loaded model's context. A model not loaded has
// none yet, and doctor does not load it: LM Studio would pick the settings.
func lmStudioContext(ctx context.Context, cfg Config) (servedContext, bool) {
	s := servedContext{server: "LM Studio"}
	if models, ok := lmStudioModels(ctx, cfg); ok {
		m, in := loadedInstance(models, cfg.OpenAIModel)
		s.size, s.slots, s.max, s.fix = in.Config.Context, in.Config.Parallel, m.Max, lmStudioFix(m.Key, in.ID)
		return s, true
	}
	// Before 0.4.0.
	var v0 struct {
		Data []struct {
			ID     string `json:"id"`
			Loaded int    `json:"loaded_context_length"`
			Max    int    `json:"max_context_length"`
		} `json:"data"`
	}
	if !askServer(ctx, cfg, diagnoseTimeout, "/api/v0/models", nil, &v0) || v0.Data == nil {
		return s, false
	}
	for _, m := range v0.Data {
		if m.ID == cfg.OpenAIModel {
			// This API gives the ID alone, which may not be the key.
			s.size, s.max, s.fix = m.Loaded, m.Max, lmStudioFix("<model key>", m.ID)+" (lms ls shows the key)"
		}
	}
	return s, true
}

// lmStudioFix is how to reload the instance id with more context. lms load
// takes the downloaded model's key, not the name the API answers to, which
// --identifier keeps. Loaded beside the old one it would get another name.
func lmStudioFix(key, id string) string {
	fix := fmt.Sprintf("run lms unload %s, then lms load %s --context-length %d", id, key, adviseContext)
	if id != key {
		fix += " --identifier " + id
	}
	return fix
}

type lmStudioModel struct {
	Key          string             `json:"key"`
	Max          int                `json:"max_context_length"`
	Instances    []lmStudioInstance `json:"loaded_instances"`
	Capabilities struct {
		Reasoning struct {
			Options []string `json:"allowed_options"`
		} `json:"reasoning"`
	} `json:"capabilities"`
}

// lmStudioModels is every model an LM Studio has, loaded or not; ok is false
// for another server and for one before 0.4.0. LM Studio answers a route it
// does not have with a 200, so only the fields say whether it knew this one.
func lmStudioModels(ctx context.Context, cfg Config) (models []lmStudioModel, ok bool) {
	var list struct {
		Models []lmStudioModel `json:"models"`
	}
	ok = askServer(ctx, cfg, diagnoseTimeout, "/api/v1/models", nil, &list) && list.Models != nil
	return list.Models, ok
}

type lmStudioInstance struct {
	ID     string `json:"id"`
	Config struct {
		Context  int `json:"context_length"`
		Parallel int `json:"parallel"`
	} `json:"config"`
}

// loadedInstance is the loaded instance that answers to name, and its model:
// the one with that ID, else the only one of the model with that key. With
// several, which one answers is not said.
func loadedInstance(models []lmStudioModel, name string) (model lmStudioModel, in lmStudioInstance) {
	for _, m := range models {
		for _, i := range m.Instances {
			if i.ID == name {
				return m, i
			}
		}
		if m.Key == name && len(m.Instances) == 1 {
			model, in = m, m.Instances[0]
		}
	}
	return model, in
}

// ollamaContext loads the model as a run would and reads the context it got.
// Before a load only the model's own settings can be read, not the server's
// OLLAMA_CONTEXT_LENGTH or its default, which depends on the GPU's memory.
func ollamaContext(ctx context.Context, cfg Config) (servedContext, bool) {
	model := cfg.OpenAIModel
	name := ollamaName(model)
	show, ok := showLocalOllama(ctx, cfg)
	if !ok {
		return servedContext{}, false
	}
	s := servedContext{server: "Ollama", max: ollamaMaximum(show.Info),
		fix: ollamaFix(runtime.GOOS, model, isLoopback(hostname(cfg.OpenAIBaseURL)), modelfileContext(show.Parameters))}
	loading, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	// With OLLAMA_KEEP_ALIVE=0 the model is unloaded before it can be listed,
	// so one that is not there is loaded again and kept for a moment. Only
	// then: a keep_alive also replaces that of a model already loaded, and
	// would unload one the user keeps.
	for _, keepAlive := range []string{"", "10s"} {
		if !loadOllama(loading, cfg, keepAlive) {
			return servedContext{}, false
		}
		size, absent := ollamaRunning(ctx, cfg, name, show)
		if s.size = size; !absent {
			break
		}
	}
	return s, true
}

// loadOllama loads the model: a request without a prompt generates nothing.
// It is sent for a loaded model too: one loaded with another context by some
// other program is reloaded here, as it would be for a run. keepAlive is how
// long Ollama then keeps it, "" for its own setting.
func loadOllama(ctx context.Context, cfg Config, keepAlive string) bool {
	body := map[string]any{"model": cfg.OpenAIModel, "stream": false}
	if keepAlive != "" {
		body["keep_alive"] = keepAlive
	}
	var loaded struct {
		Done bool `json:"done"`
	}
	return askServer(ctx, cfg, loadTimeout, "/api/generate", body, &loaded) && loaded.Done
}

// ollamaRunning is the context of the loaded model called name, which show
// describes: 0 when Ollama does not say, as older ones do not. absent is true
// only when Ollama listed what is loaded and this model is not in it.
//
// Ollama runs a copy of a loaded model on the same runner and lists it under
// the name it was loaded with first. With no such name, the runner is found
// by the manifest's digest, or by the weights: a model made of the same ones
// with, say, another temperature shares the runner too, and has a digest of
// its own.
func ollamaRunning(ctx context.Context, cfg Config, name string, show ollamaShow) (size int, absent bool) {
	loaded, ok := ollamaModels(ctx, cfg, "/api/ps")
	if !ok || len(loaded) == 0 {
		return 0, ok
	}
	for _, m := range loaded {
		if ollamaName(m.Name) == name {
			return m.Context, false
		}
	}
	digests := show.digests()
	installed, _ := ollamaModels(ctx, cfg, "/api/tags")
	for _, m := range installed {
		if ollamaName(m.Name) == name {
			digests = append(digests, bareDigest(m.Digest))
		}
	}
	for _, m := range loaded {
		if d := bareDigest(m.Digest); d != "" && slices.Contains(digests, d) {
			return m.Context, false
		}
	}
	// MLX models name no weights files, so only GGUF ones get this far.
	weights := show.weights()
	for _, m := range loaded {
		if other, ok := showOllama(ctx, cfg, m.Name); ok && weights != "" && other.weights() == weights {
			return m.Context, false
		}
	}
	return 0, true
}

// ollamaModel is a model as /api/ps and /api/tags list it; only the first
// gives its context.
type ollamaModel struct {
	Name    string `json:"name"`
	Digest  string `json:"digest"`
	Context int    `json:"context_length"`
}

func ollamaModels(ctx context.Context, cfg Config, path string) (models []ollamaModel, ok bool) {
	var list struct {
		Models []ollamaModel `json:"models"`
	}
	ok = askServer(ctx, cfg, diagnoseTimeout, path, nil, &list)
	return list.Models, ok
}

func bareDigest(d string) string { return strings.TrimPrefix(d, "sha256:") }

type ollamaShow struct {
	Modelfile   string                     `json:"modelfile"`
	Parameters  string                     `json:"parameters"`
	Info        map[string]json.RawMessage `json:"model_info"`
	RemoteModel string                     `json:"remote_model"`
	RemoteHost  string                     `json:"remote_host"`
	Manifests   []struct {
		Digest   string `json:"digest"`
		Selected bool   `json:"selected"`
	} `json:"manifests"`
}

func showOllama(ctx context.Context, cfg Config, model string) (show ollamaShow, ok bool) {
	ok = askServer(ctx, cfg, diagnoseTimeout, "/api/show", map[string]string{"model": model}, &show)
	return show, ok && show.Info != nil
}

// showLocalOllama is showOllama for the configured model, not ok for a cloud
// one. That runs on ollama.com: nothing to load, no context to raise. Ollama
// can pass even /api/show on to it, so it is not asked.
func showLocalOllama(ctx context.Context, cfg Config) (ollamaShow, bool) {
	if ollamaCloud(cfg.OpenAIModel) {
		return ollamaShow{}, false
	}
	show, ok := showOllama(ctx, cfg, cfg.OpenAIModel)
	// A local name can stand for a cloud model too.
	return show, ok && show.RemoteModel == "" && show.RemoteHost == ""
}

// digests is the manifest in use of a tag that holds several, empty for one
// that is a single manifest: /api/tags gives that one's.
func (s ollamaShow) digests() []string {
	var in []string
	for _, m := range s.Manifests {
		if m.Selected && m.Digest != "" {
			in = append(in, bareDigest(m.Digest))
		}
	}
	return in
}

// weights names the files the model is made of, from its Modelfile's FROM
// lines, which give their hashes; "" when it has none.
func (s ollamaShow) weights() string {
	var files []string
	for line := range strings.Lines(s.Modelfile) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "FROM ") && strings.Contains(line, "sha256-") {
			files = append(files, line)
		}
	}
	return strings.Join(files, "\n")
}

// ollamaName is a model's name with what Ollama leaves out when it lists it:
// the default registry and namespace and the ":local" that rules out a cloud
// model dropped, the default tag added. Names are compared without case.
func ollamaName(name string) string {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ":local")
	name = strings.TrimPrefix(strings.TrimPrefix(name, "registry.ollama.ai/"), "library/")
	if !strings.Contains(name[strings.LastIndex(name, "/")+1:], ":") {
		name += ":latest"
	}
	return name
}

// ollamaCloud reports whether name is tagged as one of Ollama's cloud models.
func ollamaCloud(name string) bool {
	name = ollamaName(name)
	tag := name[strings.LastIndex(name, ":")+1:]
	return tag == "cloud" || strings.HasSuffix(tag, "-cloud")
}

// ollamaMaximum is the most the model supports: "<architecture>.context_length".
func ollamaMaximum(info map[string]json.RawMessage) int {
	var arch string
	_ = json.Unmarshal(info["general.architecture"], &arch)
	var n int
	_ = json.Unmarshal(info[arch+".context_length"], &n)
	return n
}

// modelfileContext is the num_ctx in a model's parameters, 0 when it sets none.
func modelfileContext(parameters string) int {
	for line := range strings.Lines(parameters) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "num_ctx" {
			n, _ := strconv.Atoi(f[1])
			return n
		}
	}
	return 0
}

// ollamaFix is how to raise Ollama's context. A num_ctx in the Modelfile wins
// over the server's setting. The steps for goos are Ollama's own
// (https://docs.ollama.com/faq), given only when Ollama is on this machine.
// The macOS and Windows app puts its own Context length, once set, over the
// variable, so there the variable alone may change nothing.
func ollamaFix(goos, model string, here bool, numCtx int) string {
	setting := fmt.Sprintf("OLLAMA_CONTEXT_LENGTH=%d", adviseContext)
	app := fmt.Sprintf("in the Ollama app, open Settings and move Context length to %dk (the app restarts its server by itself);"+
		" or, if you never moved it, ", adviseContext/1024)
	switch {
	case numCtx > 0:
		return fmt.Sprintf("raise num_ctx, which the model's Modelfile sets to %d: put FROM %s and PARAMETER num_ctx %d in a Modelfile,"+
			" run ollama create <new name> -f Modelfile, and use that model", numCtx, model, adviseContext)
	case !here:
		return "set " + setting + " for the Ollama server and restart it"
	case goos == "darwin":
		return app + fmt.Sprintf("run launchctl setenv OLLAMA_CONTEXT_LENGTH %d, then restart the Ollama app", adviseContext)
	case goos == "windows":
		return app + fmt.Sprintf("set the user environment variable OLLAMA_CONTEXT_LENGTH to %d, quit Ollama from the taskbar"+
			" and start it again from the Start menu", adviseContext)
	case goos == "linux":
		return "run sudo systemctl edit ollama.service, add Environment=\"" + setting + "\" under [Service]," +
			" then run sudo systemctl daemon-reload and sudo systemctl restart ollama;" +
			" if you start Ollama yourself: " + setting + " ollama serve"
	}
	return "restart Ollama with " + setting + " ollama serve"
}

// askServer reads the JSON a local server answers at path, beside its /v1 and
// with a query or none, into out: a GET, or a POST of body when there is one. Every failure is the
// same to doctor, a server that does not say.
func askServer(ctx context.Context, cfg Config, timeout time.Duration, path string, body, out any) bool {
	u, err := url.Parse(strings.TrimSpace(cfg.OpenAIBaseURL))
	if err != nil {
		return false
	}
	path, query, _ := strings.Cut(path, "?")
	u.Path, u.RawPath = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")+path, ""
	u.RawQuery = strings.Trim(u.RawQuery+"&"+query, "&")
	method, payload := http.MethodGet, []byte(nil)
	if body != nil {
		method = http.MethodPost
		if payload, err = json.Marshal(body); err != nil {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+cfg.OpenAIAPIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := providerHTTPClient(cfg.Env).Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, maxContextReply)).Decode(out) == nil
}

// onLocalNetwork reports whether host is this machine or one on its network:
// a loopback, private or link-local address, or a name only a local network
// resolves.
func onLocalNetwork(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return host != "" && (isLoopback(host) || !strings.Contains(host, ".") ||
		strings.HasSuffix(host, ".local") || host == "host.docker.internal")
}
