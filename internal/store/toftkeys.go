package store

import (
	"context"
	"time"
)

// ToftKey is a session's key for a Toft install, kept so a restart neither
// forgets it nor leaves it unrevoked. The key is sealed by the caller. A
// session holds at most one live key per install; a replaced key, or every
// key of a session that ended, is marked to revoke and deleted once Toft
// has revoked it.
type ToftKey struct {
	ID         int64
	SessionID  string
	InstallID  string
	InstallURL string
	KeySealed  string
	KeyName    string
	User       string
	Expires    time.Time // zero: Toft gave no expiry
	Exchanged  bool
}

const toftKeyCols = `id, session_id, install_id, install_url, key_sealed, key_name, user_label, expires_at, exchanged`

func scanToftKey(sc interface{ Scan(...any) error }) (ToftKey, error) {
	var k ToftKey
	var exp int64
	err := sc.Scan(&k.ID, &k.SessionID, &k.InstallID, &k.InstallURL, &k.KeySealed, &k.KeyName, &k.User, &exp, &k.Exchanged)
	if exp > 0 {
		k.Expires = time.Unix(exp, 0)
	}
	return k, err
}

// PutToftKey makes k the session's live key for its install, marking the
// one it replaces to revoke.
func (s *Store) PutToftKey(ctx context.Context, k ToftKey) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE toft_keys SET revoke = 1 WHERE session_id = ? AND install_id = ? AND revoke = 0`, k.SessionID, k.InstallID); err != nil {
		return err
	}
	var exp int64
	if !k.Expires.IsZero() {
		exp = k.Expires.Unix()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO toft_keys (session_id, install_id, install_url, key_sealed, key_name, user_label, expires_at, exchanged, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, k.SessionID, k.InstallID, k.InstallURL, k.KeySealed, k.KeyName, k.User, exp, k.Exchanged, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// LiveToftKeys are the keys sessions hold now, for loading at start.
func (s *Store) LiveToftKeys(ctx context.Context) ([]ToftKey, error) {
	return s.toftKeys(ctx, `SELECT `+toftKeyCols+` FROM toft_keys WHERE revoke = 0`)
}

// EndToftKeys marks every key of a session to revoke.
func (s *Store) EndToftKeys(ctx context.Context, sessionID string) error {
	return s.exec(ctx, `UPDATE toft_keys SET revoke = 1 WHERE session_id = ?`, sessionID)
}

// ToftKeysToRevoke are the keys marked to revoke that weren't tried in the
// last `wait`: those of ended sessions are marked first, for a session that
// ended while Garth wasn't running to see it, and expired keys, which need
// no revoking, are dropped.
func (s *Store) ToftKeysToRevoke(ctx context.Context, wait time.Duration) ([]ToftKey, error) {
	now := s.now()
	if err := s.exec(ctx, `DELETE FROM toft_keys WHERE expires_at > 0 AND expires_at <= ?`, now.Unix()); err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `UPDATE toft_keys SET revoke = 1 WHERE revoke = 0
		AND session_id NOT IN (SELECT id FROM sessions WHERE state IN ('starting','running','paused'))`); err != nil {
		return nil, err
	}
	return s.toftKeys(ctx, `SELECT `+toftKeyCols+` FROM toft_keys WHERE revoke = 1 AND tried_at <= ?`, now.Add(-wait).Unix())
}

// ToftKeyTried records a failed revocation, to try again later.
func (s *Store) ToftKeyTried(ctx context.Context, id int64) error {
	return s.exec(ctx, `UPDATE toft_keys SET tried_at = ? WHERE id = ?`, s.now().Unix(), id)
}

// DeleteToftKey forgets a key Toft has revoked.
func (s *Store) DeleteToftKey(ctx context.Context, id int64) error {
	return s.exec(ctx, `DELETE FROM toft_keys WHERE id = ?`, id)
}

func (s *Store) toftKeys(ctx context.Context, q string, args ...any) ([]ToftKey, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToftKey
	for rows.Next() {
		k, err := scanToftKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
