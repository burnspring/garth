package store

import (
	"context"
	"database/sql"
	"time"
)

// GitConnection is a person's link to a git host. Tokens are sealed by the
// caller.
type GitConnection struct {
	UserID       int64
	HostID       string
	Account      string
	Token        string
	RefreshToken string
	ExpiresAt    *time.Time
	ConnectedAt  time.Time
}

func (s *Store) PutGitConnection(ctx context.Context, c GitConnection) error {
	var exp any
	if c.ExpiresAt != nil {
		exp = c.ExpiresAt.Unix()
	}
	return s.exec(ctx, `INSERT INTO git_connections (user_id, host_id, account, token, refresh_token, expires_at, connected_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET account = excluded.account, token = excluded.token, refresh_token = excluded.refresh_token, expires_at = excluded.expires_at`,
		c.UserID, c.HostID, c.Account, c.Token, c.RefreshToken, exp, s.now().Unix())
}

func (s *Store) GitConnection(ctx context.Context, userID int64, hostID string) (GitConnection, error) {
	var c GitConnection
	var exp sql.NullInt64
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, host_id, account, token, refresh_token, expires_at, connected_at FROM git_connections WHERE user_id = ? AND host_id = ?`, userID, hostID).
		Scan(&c.UserID, &c.HostID, &c.Account, &c.Token, &c.RefreshToken, &exp, &at)
	if exp.Valid {
		t := time.Unix(exp.Int64, 0)
		c.ExpiresAt = &t
	}
	c.ConnectedAt = time.Unix(at, 0)
	return c, notFound(err)
}

func (s *Store) DeleteGitConnection(ctx context.Context, userID int64, hostID string) error {
	return s.exec(ctx, `DELETE FROM git_connections WHERE user_id = ? AND host_id = ?`, userID, hostID)
}

func (s *Store) CountGitConnections(ctx context.Context, hostID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM git_connections WHERE host_id = ?`, hostID).Scan(&n)
	return n, err
}
