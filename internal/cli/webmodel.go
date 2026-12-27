package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/auth"
	"github.com/juanhuttemann/deep-research/internal/catalog"
	"github.com/juanhuttemann/deep-research/internal/config"
	"github.com/juanhuttemann/deep-research/internal/web"
)

// webModels is the page's model menu: /model's own rows, saved as /model
// saves them. Another provider's models take a key, so they stay with
// `drsh model`.
type webModels struct {
	load func() (Deps, error)
	mu   sync.Mutex // a pick reads model.json and writes it back
}

// webModel is one row of the menu. ID stands for the saved selection: its
// endpoint can hold credentials, and the page has no use for it.
type webModel struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Current  bool   `json:"current,omitempty"`
}

// webModelList is the menu, and why a run would not use its current model.
type webModelList struct {
	Models []webModel `json:"models"`
	Note   string     `json:"note,omitempty"`
}

func modelID(s auth.Selection) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{s.Provider, s.Transport, s.BaseURL, s.Model}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func (w *webModels) list() (any, error) {
	dir, err := config.AuthDir()
	if err != nil {
		return nil, err
	}
	sels, current, err := savedModels(dir)
	if err != nil {
		return nil, err
	}
	l := webModelList{Models: make([]webModel, 0, len(sels))}
	for i, s := range sels {
		l.Models = append(l.Models, webModel{ID: modelID(s), Model: s.Model, Provider: s.Provider, Current: current && i == 0})
	}
	// A configuration that does not load still lists: the way out may be
	// another model, when it is the current one's key that fails.
	if d, err := w.load(); err != nil {
		l.Note = "the configuration does not load: " + err.Error()
	} else if current {
		l.Note = overrideNote(d.Config, sels[0])
	}
	return l, nil
}

// pick saves the listed model id names and returns the list after it. It does
// not check that the model reads images: only the page knows whether a plan
// under review pays for that check, or whether images are on at all, so it
// asks for the check its screen needs (checkReviewModel and askSetup in setup.js).
func (w *webModels) pick(id string) (any, error) {
	if err := w.save(id); err != nil {
		return nil, err
	}
	return w.list()
}

func (w *webModels) save(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	dir, err := config.AuthDir()
	if err != nil {
		return err
	}
	sels, current, err := savedModels(dir)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(sels, func(s auth.Selection) bool { return modelID(s) == id })
	switch {
	case i < 0:
		return &web.StatusError{Code: http.StatusBadRequest,
			Err: errors.New("not one of the saved models; add it with: drsh model")}
	case i == 0 && current:
		return nil
	}
	if err := hasKey(dir, sels[i]); err != nil {
		return err
	}
	return auth.SaveSelection(dir, sels[i])
}

// hasKey refuses a model no run could ask: `drsh logout` removes a
// provider's key, and signing out of Claude Code the subscription, and both
// leave the models among the recent ones. No stored key is read, the current
// model's included: that may run a command, and one that fails is a reason
// to switch.
func hasKey(dir string, sel auth.Selection) error {
	store, err := auth.Load(dir, nil)
	if err != nil {
		return err
	}
	// An Ollama not marked keyless was used with a real key, so a "none" left
	// for its address, stored or set, is not the key it needs.
	counts := func(key string) bool {
		return key != "" && (sel.Provider != catalog.Ollama || key != auth.NoKey)
	}
	c, _, stored := store.CredentialFor(sel.BaseURL, sel.Provider)
	if sel.Keyless || counts(c.Key) {
		return nil
	}
	refuse := func(format string, args ...any) error {
		return &web.StatusError{Code: http.StatusBadRequest, Err: fmt.Errorf(format, args...)}
	}
	cfg, err := config.LoadSettings()
	if err != nil {
		// The environment may have one, but saving a default on a guess
		// could leave one that no run can use.
		return refuse("no key stored for %s, and the environment's cannot be read: %w", sel.Provider, err)
	}
	// A run sends the environment's key only with none stored, a "none" too.
	if base, key := cfg.FallbackKey(sel.Transport); !stored && counts(key) && auth.SameEndpoint(base, sel.BaseURL) {
		return nil
	}
	if sel.Provider != catalog.ClaudeSubscription {
		return refuse("no key for %s; add one with: drsh login", sel.Provider)
	}
	signedIn, err := agent.SubscriptionSignedIn(context.Background(), cfg.Config)
	switch {
	case err != nil:
		return refuse("Claude Code's sign-in could not be read: %w", err)
	case !signedIn:
		return refuse("Claude Code is not signed in to a subscription; sign in with: claude auth login")
	}
	return nil
}
