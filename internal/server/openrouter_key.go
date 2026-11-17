package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/openrouter"
	"github.com/burnspring/garth/internal/store"
)

// OpenRouter's key, set on Admin → Models. It is sealed with the other
// stored secrets and never shown again: the page sees its last four
// characters, who set it and when.

const openRouterSecret = "openrouter.key"

// openRouterKeyMeta is what is shown about a saved key.
type openRouterKeyMeta struct {
	Last4 string    `json:"last4"`
	SetBy string    `json:"set_by"`
	SetAt time.Time `json:"set_at"`
}

type openRouterKeyOut struct {
	// Source is "settings", or "" for no key.
	Source string             `json:"source"`
	Key    *openRouterKeyMeta `json:"key,omitempty"`
}

// LoadOpenRouterKey installs the key saved on Admin → Models, at start.
func (s *Server) LoadOpenRouterKey(ctx context.Context) {
	if k := s.secret(ctx, openRouterSecret); k != "" {
		s.installOpenRouterKey(k)
		slog.Info("openrouter", "key", "saved on Admin → Models")
	}
}

// installOpenRouterKey puts a saved key in use, or takes OpenRouter away for "".
func (s *Server) installOpenRouterKey(key string) {
	s.orMu.Lock()
	defer s.orMu.Unlock()
	if key == "" {
		s.orGateway, s.orCatalog = nil, nil
		return
	}
	s.orGateway = openrouter.New(key, s.cfg.OpenRouterURL, s.GatewayHooks())
	s.orCatalog = openrouter.NewCatalog(key, s.cfg.OpenRouterURL)
}

func (s *Server) openRouterKeyState(ctx context.Context) openRouterKeyOut {
	if s.secret(ctx, openRouterSecret) == "" {
		return openRouterKeyOut{}
	}
	var m openRouterKeyMeta
	_ = s.store.GetSetting(ctx, "openrouter_key_meta", &m)
	return openRouterKeyOut{Source: "settings", Key: &m}
}

func (s *Server) openRouterKey(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.openRouterKeyState(r.Context()))
}

// putOpenRouterKey saves a key once OpenRouter accepts it, and puts it in use.
func (s *Server) putOpenRouterKey(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &in) {
		return
	}
	key := strings.TrimSpace(in.Key)
	if !strings.HasPrefix(key, "sk-or-") || len(key) < 20 || len(key) > 200 || strings.ContainsAny(key, " \t\r\n") {
		fail(w, http.StatusBadRequest, "an OpenRouter key starts with sk-or-")
		return
	}
	if err := openrouter.CheckKey(r.Context(), key, s.cfg.OpenRouterURL); errors.Is(err, openrouter.ErrKeyRefused) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	replaced := s.secret(r.Context(), openRouterSecret) != ""
	if err := s.putSecret(r.Context(), openRouterSecret, key); err != nil {
		internal(w, err)
		return
	}
	meta := openRouterKeyMeta{Last4: key[len(key)-4:], SetBy: u.Username, SetAt: time.Now().UTC()}
	if err := s.store.PutSetting(r.Context(), "openrouter_key_meta", meta); err != nil {
		internal(w, err)
		return
	}
	s.installOpenRouterKey(key)
	action := "openrouter.key_set"
	if replaced {
		action = "openrouter.key_replace"
	}
	s.audit(r, u, action, "OpenRouter", "…"+meta.Last4)
	writeJSON(w, http.StatusOK, s.openRouterKeyState(r.Context()))
}

// deleteOpenRouterKey removes the saved key. OpenRouter models stay listed
// but can't be called until a key is added again.
func (s *Server) deleteOpenRouterKey(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := s.store.PutSetting(r.Context(), "secret:"+openRouterSecret, ""); err != nil {
		internal(w, err)
		return
	}
	_ = s.store.PutSetting(r.Context(), "openrouter_key_meta", openRouterKeyMeta{})
	s.installOpenRouterKey("")
	s.audit(r, u, "openrouter.key_remove", "OpenRouter", "")
	writeJSON(w, http.StatusOK, s.openRouterKeyState(r.Context()))
}
