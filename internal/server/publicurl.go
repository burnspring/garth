package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
)

// Garth's public address is where browsers and Toft reach it, and the
// issuer Toft trusts to vouch for people. Nothing configures it: it is
// wherever an administrator last signed in over https, kept in the
// database. Until one has, Garth vouches for nobody and every session
// signs in to Toft from its Toft tab.

const publicURLKey = "public_url"

type publicAddr struct {
	mu  sync.RWMutex
	url string
}

// publicURL is Garth's public address ("https://host"), or "" before an
// administrator has signed in over https.
func (s *Server) publicURL() string {
	s.public.mu.RLock()
	defer s.public.mu.RUnlock()
	return s.public.url
}

// loadPublicURL reads the address kept; a test's Config.PublicURL stands
// in for one learned.
func (s *Server) loadPublicURL(ctx context.Context) {
	var u string
	_ = s.store.GetSetting(ctx, publicURLKey, &u)
	if u == "" {
		u = strings.TrimRight(s.cfg.PublicURL, "/")
	}
	s.public.mu.Lock()
	s.public.url = u
	s.public.mu.Unlock()
}

// requestOrigin is the scheme and host this request came in on: https
// when it came over TLS, or through a trusted proxy that says so.
func (s *Server) requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (s.trustedPeer(r) && r.Header.Get("X-Forwarded-Proto") == "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// learnPublicURL keeps the address an administrator signed in on, when it
// is https and not the one kept. Only an administrator's sign-in counts:
// the address is what Toft trusts, so nobody else may move it.
func (s *Server) learnPublicURL(r *http.Request, admin bool, username string) {
	o := s.requestOrigin(r)
	if !admin || !strings.HasPrefix(o, "https://") || r.Host == "" || o == s.publicURL() {
		return
	}
	ctx := r.Context()
	if err := s.store.PutSetting(ctx, publicURLKey, o); err != nil {
		slog.Error("public address", "err", err)
		return
	}
	old := s.publicURL()
	s.public.mu.Lock()
	s.public.url = o
	s.public.mu.Unlock()
	slog.Info("public address", "url", o, "was", old, "by", username)
	_ = s.store.Audit(ctx, username, "settings.public_url", "", o)
}
