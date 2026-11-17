package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// A session's Toft keys are kept in the store, sealed, as well as in memory:
// a restart picks them up again rather than exchanging new ones, and a key
// is never forgotten before Toft has revoked it. A key replaced by a new one,
// and every key of a session that ended, waits in the store until Toft
// confirms the revocation; one that can't be revoked is tried again every
// revokeRetry until it expires.

const revokeRetry = 10 * time.Minute

// keepToftKey makes k the session's key for its install, in memory and in
// the store; the key it replaces is revoked. The caller holds toftMu.
func (s *Server) keepToftKey(ctx context.Context, sessionID string, k *toftKey) {
	ts := s.toftOf(sessionID)
	old := ts.keys[k.InstallID]
	ts.keys[k.InstallID] = k
	sealed, err := seal.SealString(s.seal, k.Key)
	if err == nil {
		err = s.store.PutToftKey(ctx, store.ToftKey{SessionID: sessionID, InstallID: k.InstallID, InstallURL: k.InstallURL,
			KeySealed: sealed, KeyName: k.KeyName, User: k.User, Expires: k.Expires, Exchanged: k.Exchanged})
	}
	if err != nil {
		// Held in memory only, as before; the old key can't wait in the store.
		slog.Warn("toft: keeping key", "session", sessionID, "err", err)
		if old != nil {
			go func() { _ = revokeToftKey(*old) }()
		}
		return
	}
	s.kickRevoke()
}

// LoadToftKeys puts the keys sessions held before a restart back in memory.
func (s *Server) LoadToftKeys(ctx context.Context) error {
	keys, err := s.store.LiveToftKeys(ctx)
	if err != nil {
		return err
	}
	s.toftMu.Lock()
	defer s.toftMu.Unlock()
	for _, k := range keys {
		raw, err := seal.OpenString(s.seal, k.KeySealed)
		if err != nil {
			slog.Warn("toft: unsealing key", "session", k.SessionID, "err", err)
			continue
		}
		s.toftOf(k.SessionID).keys[k.InstallID] = &toftKey{InstallID: k.InstallID, InstallURL: k.InstallURL, Key: raw,
			KeyName: k.KeyName, User: k.User, Expires: k.Expires, Exchanged: k.Exchanged}
	}
	return nil
}

// kickRevoke revokes what is waiting now, in the background.
func (s *Server) kickRevoke() {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		s.revokeDue(context.Background(), 0)
	}()
}

// revokeDue revokes the keys waiting to be, skipping those that failed in
// the last `wait`. One run at a time; a run that finds one going leaves it
// to that run, and the reaper's next one.
func (s *Server) revokeDue(ctx context.Context, wait time.Duration) {
	select {
	case s.revoking <- struct{}{}:
		defer func() { <-s.revoking }()
	default:
		return
	}
	keys, err := s.store.ToftKeysToRevoke(ctx, wait)
	if err != nil {
		slog.Warn("toft: keys to revoke", "err", err)
		return
	}
	for _, k := range keys {
		raw, err := seal.OpenString(s.seal, k.KeySealed)
		if err == nil {
			err = revokeToftKey(toftKey{InstallID: k.InstallID, InstallURL: k.InstallURL, Key: raw, KeyName: k.KeyName, Exchanged: k.Exchanged})
		}
		if err != nil {
			slog.Warn("toft: revoke, will retry", "install", k.InstallURL, "session", k.SessionID, "err", err)
			_ = s.store.ToftKeyTried(ctx, k.ID)
			continue
		}
		_ = s.store.DeleteToftKey(ctx, k.ID)
	}
}
