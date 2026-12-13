package server

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/store"
)

// clientIP is the address the request came from: the hop a trusted proxy
// (GARTH_TRUSTED_PROXIES; loopback by default) says it saw, else the peer.
// Hops are read from the right, past every trusted proxy, so a client can't
// put its own address first.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !s.trustedPeer(r) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		h := strings.TrimSpace(hops[i])
		if h == "" {
			continue
		}
		ip := net.ParseIP(h)
		if ip == nil {
			return host
		}
		if !s.trustedPeer(&http.Request{RemoteAddr: net.JoinHostPort(h, "0")}) {
			return h
		}
		host = h
	}
	return host
}

// startSignIn records a sign-in for u and hands the browser its cookie.
func (s *Server) startSignIn(w http.ResponseWriter, r *http.Request, u store.User, method string) error {
	l := store.Login{
		ID: auth.NewLoginID(), UserID: u.ID, Method: method,
		Client: auth.ClientName(r.UserAgent()), IP: s.clientIP(r),
		ExpiresAt: time.Now().Add(auth.TTL),
	}
	if err := s.store.CreateLogin(r.Context(), l); err != nil {
		return err
	}
	s.learnPublicURL(r, u.Admin, u.Username)
	s.auth.SetCookie(w, l.ID, l.ExpiresAt, s.secureCookie(r))
	return nil
}

// secureCookie says whether cookies go out Secure: when Garth is reached
// over https, which its public address or the request itself says.
func (s *Server) secureCookie(r *http.Request) bool {
	return strings.HasPrefix(s.publicURL(), "https://") || strings.HasPrefix(s.requestOrigin(r), "https://")
}

// login is the development sign-in: whoever types a name is that person.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.devSignInAllowed(r) {
		fail(w, http.StatusForbidden, "development sign-in is off; use single sign-on")
		return
	}
	var in struct{ Username string }
	if !decode(w, r, &in) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	if !auth.ValidUsername(name) {
		fail(w, http.StatusBadRequest, "a username is 2-32 characters: lowercase letters, digits, '.', '_' or '-', starting with a letter")
		return
	}
	u, ok := s.admit(w, r, store.SignIn{Username: name})
	if !ok {
		return
	}
	if err := s.startSignIn(w, r, u, "dev"); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "user.sign_in", u.Username, "development sign-in")
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "username": u.Username})
}

// admit applies who-can-join to a person signing in and records them.
// It answers the refusal itself and returns false when they may not.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, in store.SignIn) (store.User, bool) {
	ctx := r.Context()
	existing, err := s.store.UserByName(ctx, in.Username)
	known := err == nil
	newStatus := store.StatusActive
	if !known || existing.Status == store.StatusInvited {
		switch st, err := s.joinStatus(r, in, existing, known); {
		case err != nil:
			internal(w, err)
			return store.User{}, false
		default:
			newStatus = st
		}
	}
	if newStatus == store.StatusRefused {
		failWith(w, http.StatusForbidden, deniedMessage(store.StatusRefused), map[string]any{"denied": "refused"})
		return store.User{}, false
	}
	u, err := s.store.SignInUser(ctx, in, newStatus)
	if err != nil {
		internal(w, err)
		return u, false
	}
	if u.Status == store.StatusPending && (!known || existing.Status != store.StatusPending) {
		s.notifyAdminsWaiting(r, u)
	}
	if u.Status != store.StatusActive {
		failWith(w, http.StatusForbidden, deniedMessage(u.Status), map[string]any{"denied": deniedKind(u.Status)})
		return u, false
	}
	s.afterJoin(ctx, u)
	return u, true
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if id, err := s.auth.LoginID(r); err == nil {
		if l, err := s.store.Login(r.Context(), id); err == nil {
			_ = s.store.RevokeLogin(r.Context(), l.UserID, l.ID)
			s.dropLoginClients(l.ID, "you signed out")
		}
	}
	auth.ClearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         map[string]any{"id": u.ID, "username": u.Username},
		"display_name": u.DisplayName,
		"model":        s.modelFor(r.Context(), u, ""),
		"toft_url":     s.defaultToftURL(r.Context()),
		"admin":        u.Admin,
		// The release, so the Documentation page links to its notes.
		"version": s.cfg.Version,
		// The two layers of the display zone; the browser resolves them,
		// because only it knows its own zone.
		"time_zone": map[string]string{"user": u.TimeZone, "install": s.policies(r.Context()).DisplayTimeZone},
	})
}

type profileOut struct {
	Username             string    `json:"username"`
	DisplayName          string    `json:"display_name"`
	Email                string    `json:"email"`
	GitName              string    `json:"git_name"`
	GitEmail             string    `json:"git_email"`
	DefaultModel         string    `json:"default_model"`
	ToftURL              string    `json:"toft_url"`
	CreatedAt            time.Time `json:"created_at"`
	LastSeen             time.Time `json:"last_seen"`
	Admin                bool      `json:"admin"`
	NotifyBudget         bool      `json:"notify_budget"`
	PersonalInstructions string    `json:"personal_instructions"`
	TimeZone             string    `json:"time_zone"`
}

func (s *Server) profile(r *http.Request, u store.User) profileOut {
	return profileOut{
		Username: u.Username, DisplayName: u.DisplayName, Email: u.Email,
		GitName: u.CommitName(), GitEmail: u.CommitEmail(),
		DefaultModel: s.modelFor(r.Context(), u, ""), ToftURL: s.defaultToftURL(r.Context()),
		CreatedAt: u.CreatedAt, LastSeen: u.LastSeen, Admin: u.Admin,
		NotifyBudget: u.NotifyBudget, PersonalInstructions: u.PersonalInstructions,
		TimeZone: u.TimeZone,
	}
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.profile(r, u))
}

// patchProfile changes what a person may change about themselves. Admin,
// status and budgets are an administrator's (PATCH /api/admin/users/{name}).
func (s *Server) patchProfile(w http.ResponseWriter, r *http.Request, u store.User) {
	var p store.UserPatch
	if !decode(w, r, &p) {
		return
	}
	p.Admin, p.Status, p.Budget, p.DailyBudget = nil, nil, nil, nil
	if p.DisplayName != nil && len(*p.DisplayName) > 80 {
		fail(w, http.StatusBadRequest, "a display name is at most 80 characters")
		return
	}
	for _, e := range []*string{p.Email, p.GitEmail} {
		if e != nil && *e != "" && !strings.Contains(*e, "@") {
			fail(w, http.StatusBadRequest, "that is not an email address")
			return
		}
	}
	if p.PersonalInstructions != nil && len(*p.PersonalInstructions) > 32<<10 {
		fail(w, http.StatusBadRequest, "personal instructions are at most 32 KB")
		return
	}
	if p.TimeZone != nil {
		z, err := normalizeTimeZone(*p.TimeZone, true)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		p.TimeZone = &z
	}
	if p.DefaultModel != nil && *p.DefaultModel != "" && !s.modelAllowed(r.Context(), u.ID, *p.DefaultModel) {
		fail(w, http.StatusBadRequest, "that model is not offered here")
		return
	}
	if err := s.store.PatchUser(r.Context(), u.ID, p); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	u, _ = s.store.UserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, s.profile(r, u))
}

type signInOut struct {
	store.Login
	Current bool `json:"current"`
}

func (s *Server) listSignIns(w http.ResponseWriter, r *http.Request, u store.User) {
	ls, err := s.store.Logins(r.Context(), u.ID)
	if err != nil {
		internal(w, err)
		return
	}
	cur := loginOf(r).ID
	out := make([]signInOut, len(ls))
	for i, l := range ls {
		out[i] = signInOut{l, l.ID == cur}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) signIns(w http.ResponseWriter, r *http.Request, u store.User) {
	s.listSignIns(w, r, u)
}

func (s *Server) revokeSignIn(w http.ResponseWriter, r *http.Request, u store.User) {
	id := r.PathValue("id")
	if id == loginOf(r).ID {
		fail(w, http.StatusBadRequest, "that is this sign-in; sign out instead")
		return
	}
	if err := s.store.RevokeLogin(r.Context(), u.ID, id); err != nil {
		internal(w, err)
		return
	}
	s.dropClients(func(c *hubClient) bool { return c.user.ID == u.ID && c.login == id }, "this sign-in was signed out")
	s.listSignIns(w, r, u)
}

func (s *Server) revokeOtherSignIns(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := s.store.RevokeLogins(r.Context(), u.ID, loginOf(r).ID); err != nil {
		internal(w, err)
		return
	}
	s.dropUserClients(u.ID, loginOf(r).ID, "this sign-in was signed out")
	s.audit(r, u, "user.sign_out_others", u.Username, "")
	s.listSignIns(w, r, u)
}

// userAvatar sends the browser to a person's picture from their identity
// provider, or answers 404 so the page draws their initials. Every place a
// person is drawn knows their name, so this is the one way to a picture.
func (s *Server) userAvatar(w http.ResponseWriter, r *http.Request, u store.User) {
	pic, err := s.store.AvatarURL(r.Context(), r.PathValue("name"))
	if err != nil {
		internal(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if !strings.HasPrefix(pic, "https://") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	http.Redirect(w, r, pic, http.StatusFound)
}
