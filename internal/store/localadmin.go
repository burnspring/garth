package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LocalAdminName is the local administrator's username: the one person who
// signs in with a password instead of the identity provider.
const LocalAdminName = "admin"

// LocalAdmin is the local administrator's password sign-in.
type LocalAdmin struct {
	Enabled     bool
	Hash        string
	Failures    int
	LockedUntil time.Time
	UpdatedAt   time.Time
}

// LocalAdminState returns the sign-in's state; never set up is disabled.
func (s *Store) LocalAdminState(ctx context.Context) (LocalAdmin, error) {
	var a LocalAdmin
	var locked, updated int64
	err := s.db.QueryRowContext(ctx, `SELECT enabled, password_hash, failures, locked_until, updated_at FROM local_admin WHERE id = 1`).
		Scan(&a.Enabled, &a.Hash, &a.Failures, &locked, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return LocalAdmin{}, nil
	}
	if err != nil {
		return a, err
	}
	if locked > 0 {
		a.LockedUntil = time.Unix(locked, 0)
	}
	if updated > 0 {
		a.UpdatedAt = time.Unix(updated, 0)
	}
	return a, nil
}

// EnableLocalAdmin turns the sign-in on with a new password hash, makes
// sure the admin account exists as an active administrator, and ends its
// earlier sign-ins (an old password's sessions die with it). It refuses
// when an identity-provider person already holds the name.
func (s *Store) EnableLocalAdmin(ctx context.Context, hash string) (User, error) {
	sub, err := s.SubjectOf(ctx, LocalAdminName)
	if err != nil {
		return User{}, err
	}
	if sub != "" {
		return User{}, fmt.Errorf("the username %q belongs to a person who signs in with the identity provider (%s); rename them first", LocalAdminName, sub)
	}
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO users (username, created_at, status) VALUES (?, ?, 'active') ON CONFLICT(username) DO NOTHING`, LocalAdminName, now); err != nil {
		return User{}, err
	}
	if err := s.exec(ctx, `UPDATE users SET admin = 1, status = 'active', display_name = CASE WHEN display_name = '' THEN 'Local administrator' ELSE display_name END WHERE username = ?`, LocalAdminName); err != nil {
		return User{}, err
	}
	if err := s.exec(ctx, `INSERT INTO local_admin (id, enabled, password_hash, failures, locked_until, updated_at) VALUES (1, 1, ?, 0, 0, ?)
		ON CONFLICT(id) DO UPDATE SET enabled = 1, password_hash = excluded.password_hash, failures = 0, locked_until = 0, updated_at = excluded.updated_at`, hash, now); err != nil {
		return User{}, err
	}
	u, err := s.UserByName(ctx, LocalAdminName)
	if err != nil {
		return u, err
	}
	return u, s.RevokeLogins(ctx, u.ID, "")
}

// DisableLocalAdmin turns the sign-in off, forgets the password and ends
// the admin account's sign-ins. The account itself stays (its projects and
// history are kept).
func (s *Store) DisableLocalAdmin(ctx context.Context) error {
	if err := s.exec(ctx, `UPDATE local_admin SET enabled = 0, password_hash = '', failures = 0, locked_until = 0, updated_at = ? WHERE id = 1`, s.now().Unix()); err != nil {
		return err
	}
	u, err := s.UserByName(ctx, LocalAdminName)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.RevokeLogins(ctx, u.ID, "")
}

// LocalAdminFailed counts a wrong password; the tenth in a row locks the
// sign-in until lockFor has passed.
func (s *Store) LocalAdminFailed(ctx context.Context, max int, lockFor time.Duration) error {
	until := s.now().Add(lockFor).Unix()
	return s.exec(ctx, `UPDATE local_admin SET
		failures = CASE WHEN failures + 1 >= ? THEN 0 ELSE failures + 1 END,
		locked_until = CASE WHEN failures + 1 >= ? THEN ? ELSE locked_until END
		WHERE id = 1`, max, max, until)
}

// LocalAdminSucceeded clears the failure count.
func (s *Store) LocalAdminSucceeded(ctx context.Context) error {
	return s.exec(ctx, `UPDATE local_admin SET failures = 0, locked_until = 0 WHERE id = 1`)
}
