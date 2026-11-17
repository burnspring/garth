package server

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/password"
	"github.com/burnspring/garth/internal/store"
)

// The local administrator's password sign-in: one account ("admin") that
// gets in without the identity provider, so a Garth whose single sign-on is
// broken or not set up yet can still be administered. It is turned on and
// its password set only with `garth local-admin enable` on the machine
// (only the hash is stored); off, the route answers 404.
//
// Guessing is throttled on the account, not the address: the tenth wrong
// password in a row locks it for 15 minutes.
const (
	localAdminMaxFailures = 10
	localAdminLockFor     = 15 * time.Minute
	localAdminLoginPath   = "/api/auth/local/login"
)

// localAdminMu makes check-verify-count one step: without it, parallel
// guesses all read the same failure count before any is recorded, and far
// more than the limit are tried.
var localAdminMu sync.Mutex

func (s *Server) localAdminLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := s.store.LocalAdminState(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	if !st.Enabled || st.Hash == "" {
		http.NotFound(w, r)
		return
	}
	var in struct{ Username, Password string }
	if !decode(w, r, &in) {
		return
	}
	const refused = "that username and password don't match"
	name := strings.ToLower(strings.TrimSpace(in.Username))
	if name != store.LocalAdminName {
		// Same answer, same work as a wrong password, for any other name.
		password.Verify(st.Hash, in.Password+"\x00")
		fail(w, http.StatusUnauthorized, refused)
		return
	}
	localAdminMu.Lock()
	defer localAdminMu.Unlock()
	// Read again under the lock: a guess just before this one may have
	// locked the account.
	if st, err = s.store.LocalAdminState(ctx); err != nil {
		internal(w, err)
		return
	}
	if !st.Enabled || st.Hash == "" {
		http.NotFound(w, r)
		return
	}
	if time.Now().Before(st.LockedUntil) {
		fail(w, http.StatusTooManyRequests, "too many wrong passwords; the local administrator is locked until "+st.LockedUntil.UTC().Format("15:04 UTC"))
		return
	}
	u, uerr := s.store.UserByName(ctx, store.LocalAdminName)
	if !password.Verify(st.Hash, in.Password) {
		if err := s.store.LocalAdminFailed(ctx, localAdminMaxFailures, localAdminLockFor); err != nil {
			internal(w, err)
			return
		}
		if uerr == nil {
			s.audit(r, u, "user.sign_in_failed", u.Username, "local administrator: wrong password from "+s.clientIP(r))
		}
		fail(w, http.StatusUnauthorized, refused)
		return
	}
	if uerr != nil {
		internal(w, uerr)
		return
	}
	if u.Status != store.StatusActive {
		failWith(w, http.StatusForbidden, deniedMessage(u.Status), map[string]any{"denied": deniedKind(u.Status)})
		return
	}
	if err := s.store.LocalAdminSucceeded(ctx); err != nil {
		internal(w, err)
		return
	}
	if err := s.startSignIn(w, r, u, "local"); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "user.sign_in", u.Username, "local administrator")
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "username": u.Username})
}

// localAdminEnabled is whether the sign-in page offers the password form.
func (s *Server) localAdminEnabled(r *http.Request) bool {
	st, err := s.store.LocalAdminState(r.Context())
	return err == nil && st.Enabled && st.Hash != ""
}
