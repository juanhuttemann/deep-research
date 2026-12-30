// Package auth stores the API keys `drsh login` was given, and the
// provider and model it picked, in the user's config directory.
//
// Keys live in auth.json, created 0600 in a 0700 directory and replaced
// atomically, so a crash mid-write never leaves half a file and nothing but
// the owner can read either. The choice of provider and model lives apart in
// model.json: switching models rewrites that file and never touches a secret.
//
// A key that starts with "!" is a command whose output is the key (pi's
// convention), so a key can stay in a password manager or the OS keychain:
//
//	{"openrouter": {"type": "api_key", "key": "!pass show openrouter"}}
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// File names inside the config directory.
const (
	AuthFile  = "auth.json"
	ModelFile = "model.json"
)

// Credential is one provider's stored key. BaseURL is the endpoint the key
// was entered for: a key is only ever sent there (see Store.KeyFor).
type Credential struct {
	Type    string `json:"type"`
	Key     string `json:"key"`
	BaseURL string `json:"base_url,omitempty"`
}

// NoKey is sent to a local server that takes no key. Ollama, vLLM, LM Studio
// and llama.cpp ignore the Authorization header unless started with one, and
// the OpenAI client will not send a request without some key.
const NoKey = "none"

// Selection is the provider and model `login` or `model` last picked.
// Transport is how deep-research reaches it: "openai" for any
// OpenAI-compatible endpoint, "claude" for the Messages API or Claude Code.
type Selection struct {
	Provider  string `json:"provider"`
	Transport string `json:"transport"`
	BaseURL   string `json:"base_url,omitempty"`
	Model     string `json:"model"`
	// Keyless marks an Ollama picked with no key for its address. Behind a
	// proxy it may need one, and once `drsh logout` removed that key nothing
	// else tells the two apart.
	Keyless bool `json:"keyless,omitempty"`
}

// Store is the auth.json of one config directory.
type Store struct {
	dir   string
	creds map[string]Credential
}

// Load reads dir/auth.json. A missing file is an empty store. warn receives
// a note when the file is readable by others; the store still loads, as a
// refusal would lock the user out of their own key over a chmod.
func Load(dir string, warn io.Writer) (*Store, error) {
	s := &Store{dir: dir, creds: map[string]Credential{}}
	p := filepath.Join(dir, AuthFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	warnPermissive(p, warn)
	if len(bytes.TrimSpace(b)) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(b, &s.creds); err != nil {
		// The error never quotes the file: its text is the keys.
		return nil, fmt.Errorf("%s is not valid JSON; fix or delete it and run `drsh login`", p)
	}
	if s.creds == nil { // the file said null
		s.creds = map[string]Credential{}
	}
	return s, nil
}

// Empty is a store with no keys and no file behind it, for a machine with no
// user config directory.
func Empty() *Store { return &Store{creds: map[string]Credential{}} }

// warnPermissive notes a group- or world-readable key file. Windows has no
// such mode bits, so there is nothing to check.
func warnPermissive(p string, warn io.Writer) {
	if runtime.GOOS == "windows" || warn == nil {
		return
	}
	if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o077 != 0 {
		_, _ = fmt.Fprintf(warn, "warning: %s is readable by other users; run: chmod 600 %s\n", p, p)
	}
}

// Service keys — Exa, Tavily, Brave, degoog, hosted Firecrawl — sit beside the providers'
// as flat "service:<name>" entries of type "service". A nested "services"
// object would load in an older binary as one empty credential and be dropped
// on its next save; a flat entry survives it, though an older binary's KeyFor
// does not know to skip it.
const (
	TypeService   = "service"
	servicePrefix = "service:"
)

// ServiceID is the auth.json entry of the named service.
func ServiceID(name string) string { return servicePrefix + name }

func isService(id string, c Credential) bool {
	return c.Type == TypeService || strings.HasPrefix(id, servicePrefix)
}

// Path is the auth.json this store reads and writes.
func (s *Store) Path() string { return filepath.Join(s.dir, AuthFile) }

// Get returns the credential stored for provider.
func (s *Store) Get(provider string) (Credential, bool) {
	c, ok := s.creds[provider]
	return c, ok && c.Key != ""
}

// Providers lists the model providers with a stored key, never a service:
// a model endpoint is not sent an Exa key however its URL is spelled.
func (s *Store) Providers() []string {
	var ids []string
	for id, c := range s.creds {
		if c.Key != "" && !isService(id, c) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Services lists the services with a stored key, by name ("exa").
func (s *Store) Services() []string {
	var names []string
	for id, c := range s.creds {
		if name, ok := strings.CutPrefix(id, servicePrefix); ok && c.Key != "" && c.Type == TypeService {
			names = append(names, name)
		}
	}
	return names
}

// Service returns the named service's stored credential.
func (s *Store) Service(name string) (Credential, bool) {
	c, ok := s.creds[ServiceID(name)]
	return c, ok && c.Key != "" && c.Type == TypeService
}

// SetService stores key for the named service at baseURL and saves the file.
func (s *Store) SetService(name, key, baseURL string) error {
	return s.Set(ServiceID(name), Credential{Type: TypeService, Key: key, BaseURL: baseURL})
}

// ServiceKey returns the named service's stored key when it was entered for
// baseURL, else "". A hosted Firecrawl key does not follow FIRECRAWL_URL to
// another server.
func (s *Store) ServiceKey(name, baseURL string) (string, error) {
	c, ok := s.Service(name)
	if !ok || !SameEndpoint(c.BaseURL, baseURL) {
		return "", nil
	}
	return Resolve(c.Key)
}

// typeFallbackHome is an entry that holds no key: the address a service's key
// in the environment or config.yaml was meant for. It is an entry of its own
// so that recording it leaves the service's stored key as it was, and one
// that Services and Providers do not list.
const typeFallbackHome = "fallback_home"

// Where a fallback key is. Each has its own address: the two can hold keys of
// different servers.
const (
	FromEnv    = "env"
	FromConfig = "config"
)

func fallbackHomeID(name, from string) string { return ServiceID(name) + ":" + from }

// FallbackHome is the only address the named service's key in from may be
// sent to, or "" when none was recorded.
func (s *Store) FallbackHome(name, from string) string {
	return s.creds[fallbackHomeID(name, from)].BaseURL
}

// SetFallbackHome records baseURL as FallbackHome and saves the file.
func (s *Store) SetFallbackHome(name, from, baseURL string) error {
	return s.Set(fallbackHomeID(name, from), Credential{Type: typeFallbackHome, BaseURL: baseURL})
}

// ForgetFallbackHomes lets the service's fallback keys go to any address
// again. It reports whether one was recorded.
func (s *Store) ForgetFallbackHomes(name string) (bool, error) {
	env, err := s.Delete(fallbackHomeID(name, FromEnv))
	if err != nil {
		return env, err
	}
	config, err := s.Delete(fallbackHomeID(name, FromConfig))
	return env || config, err
}

// Set stores c for provider and saves the file.
func (s *Store) Set(provider string, c Credential) error {
	if c.Type == "" {
		c.Type = "api_key"
	}
	s.creds[provider] = c
	return s.save()
}

// With is s as Set would leave it, without saving anything.
func (s *Store) With(provider string, c Credential) *Store {
	creds := maps.Clone(s.creds)
	creds[provider] = c
	return &Store{dir: s.dir, creds: creds}
}

// Delete removes provider's key and saves the file. It reports whether there
// was one.
func (s *Store) Delete(provider string) (bool, error) {
	if _, ok := s.creds[provider]; !ok {
		return false, nil
	}
	delete(s.creds, provider)
	return true, s.save()
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.creds, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(s.Path(), append(b, '\n'))
}

// KeyFor returns a stored key entered for baseURL, preferring provider's,
// and the provider it belongs to. Keys bound to another endpoint are never
// returned: with OPENAI_BASE_URL pointed somewhere else for a run, the
// OpenRouter key would otherwise be sent to whatever host that is.
func (s *Store) KeyFor(baseURL, provider string) (key, from string, err error) {
	c, id, ok := s.CredentialFor(baseURL, provider)
	if !ok {
		return "", "", nil
	}
	key, err = Resolve(c.Key)
	return key, id, err
}

// CredentialFor is the credential KeyFor takes its key from, and its
// provider, without running a command that prints the key.
func (s *Store) CredentialFor(baseURL, provider string) (c Credential, from string, ok bool) {
	ids := s.Providers()
	slices.Sort(ids)
	if i := slices.Index(ids, provider); i > 0 {
		ids = append([]string{provider}, slices.Delete(ids, i, i+1)...)
	}
	for _, id := range ids {
		if c := s.creds[id]; SameEndpoint(c.BaseURL, baseURL) {
			return c, id, true
		}
	}
	return Credential{}, "", false
}

// SameEndpoint compares two base URLs, ignoring a trailing slash and case
// in the scheme and host. An empty stored URL matches nothing.
func SameEndpoint(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "/")) }
	return norm(a) != "" && norm(a) == norm(b)
}

// modelFile is model.json: the selection, and the ones picked before it,
// newest first, which a session's /model offers. An older binary reads the
// selection alone and drops the rest on its next save.
type modelFile struct {
	Selection
	Recent []Selection `json:"recent,omitempty"`
}

// maxRecent bounds the models /model lists.
const maxRecent = 10

func loadModelFile(dir string) (modelFile, error) {
	var f modelFile
	p := filepath.Join(dir, ModelFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return modelFile{}, fmt.Errorf("read %s: %w", p, err)
	}
	return f, nil
}

// LoadSelection reads dir/model.json; ok is false when there is none.
func LoadSelection(dir string) (sel Selection, ok bool, err error) {
	f, err := loadModelFile(dir)
	return f.Selection, f.Model != "" || f.Transport != "", err
}

// Recent lists the selections picked before the current one, newest first.
func Recent(dir string) ([]Selection, error) {
	f, err := loadModelFile(dir)
	return f.Recent, err
}

// SaveSelection writes sel to dir/model.json, the selection it replaces
// first among the recent ones.
func SaveSelection(dir string, sel Selection) error {
	// A model.json that does not parse is replaced, as it was before it
	// kept recent selections.
	old, _ := loadModelFile(dir)
	f := modelFile{Selection: sel}
	for _, s := range append([]Selection{old.Selection}, old.Recent...) {
		if s.Provider == sel.Provider && SameEndpoint(s.BaseURL, sel.BaseURL) {
			// The latest pick says what the address asks for now.
			s.Keyless = sel.Keyless
		}
		if s.Model != "" && !slices.ContainsFunc(append(f.Recent, sel), s.same) && len(f.Recent) < maxRecent {
			f.Recent = append(f.Recent, s)
		}
	}
	return writeModelFile(dir, f)
}

// UnmarkKeyless clears Keyless from the saved models at baseURL, whichever
// provider they were picked under: a key was used there, so a server that
// ran without one has since been put behind something that wants it.
func UnmarkKeyless(dir, baseURL string) error {
	f, err := loadModelFile(dir)
	if err != nil {
		return nil // SaveSelection replaces a model.json that does not parse
	}
	changed := false
	unmark := func(s *Selection) {
		if s.Keyless && SameEndpoint(s.BaseURL, baseURL) {
			s.Keyless, changed = false, true
		}
	}
	unmark(&f.Selection)
	for i := range f.Recent {
		unmark(&f.Recent[i])
	}
	if !changed {
		return nil
	}
	return writeModelFile(dir, f)
}

func writeModelFile(dir string, f modelFile) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(filepath.Join(dir, ModelFile), append(b, '\n'))
}

// same reports whether s and o run the same model at the same endpoint.
func (s Selection) same(o Selection) bool {
	return s.Provider == o.Provider && s.Model == o.Model &&
		strings.EqualFold(strings.TrimRight(s.BaseURL, "/"), strings.TrimRight(o.BaseURL, "/"))
}

// WriteFile replaces p with data, readable by the owner only. It writes a
// temporary file beside p and renames it over p, so a reader sees the old
// file or the new one and never a truncated key. The temporary file is
// created 0600, not chmod-ed after, so the key is never briefly readable.
func WriteFile(p string, data []byte) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // a no-op once renamed
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// commandTimeout bounds a "!command" key: a password manager waiting on a
// prompt nobody sees should fail the run, not hang it.
const commandTimeout = 10 * time.Second

// resolvedFor is how long a "!command" key is reused. A run reads its config
// a few times and makes many model calls, so the command is not run for
// each; kept for the whole process, a token command's answer outlived the
// token, and drsh serve, which loads the config for every run, sent the
// expired one until it was restarted.
const resolvedFor = 5 * time.Minute

type resolvedKey struct {
	key string
	at  time.Time
}

var (
	resolvedMu sync.Mutex
	resolved   = map[string]resolvedKey{}
)

// Resolve returns key, or for "!command" the command's trimmed output. A
// command runs at most once every resolvedFor. Its errors never include the
// output, which may be the key.
func Resolve(key string) (string, error) {
	key = strings.TrimSpace(key)
	cmd, ok := strings.CutPrefix(key, "!")
	if !ok {
		return key, nil
	}
	resolvedMu.Lock()
	defer resolvedMu.Unlock()
	if v, ok := resolved[cmd]; ok && time.Since(v.at) < resolvedFor {
		return v.key, nil
	}
	v, err := runKeyCommand(cmd)
	if err != nil {
		return "", err
	}
	resolved[cmd] = resolvedKey{v, time.Now()}
	return v, nil
}

// ForgetCommands drops what key commands printed, so each runs again when
// its key is next needed.
func ForgetCommands() {
	resolvedMu.Lock()
	defer resolvedMu.Unlock()
	clear(resolved)
}

// ForgetCommand is ForgetCommands for key alone; one that is no command is
// left as it is.
func ForgetCommand(key string) {
	cmd, ok := strings.CutPrefix(strings.TrimSpace(key), "!")
	if !ok {
		return
	}
	resolvedMu.Lock()
	defer resolvedMu.Unlock()
	delete(resolved, cmd)
}

func runKeyCommand(command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		c = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		c = exec.CommandContext(ctx, "sh", "-c", command)
	}
	c.Stderr = io.Discard
	// Output waits for stdout to close, and a grandchild that inherited it
	// (a helper left running in the background) kept it open past the
	// timeout's kill: the wait was unbounded.
	c.WaitDelay = time.Second
	out, err := c.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		// The command itself exited 0; only the child's pipe was cut.
		err = nil
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("key command did not finish within %s", commandTimeout)
	}
	if err != nil {
		return "", fmt.Errorf("key command failed: %v", exitStatus(err))
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", errors.New("key command printed nothing")
	}
	return v, nil
}

// exitStatus is err without anything the command printed.
func exitStatus(err error) string {
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.String()
	}
	return err.Error()
}
