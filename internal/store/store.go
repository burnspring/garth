// Package store holds everything the control plane remembers: people and
// their sign-ins, projects and who they are shared with, sessions, metered
// usage, settings and the audit log.
//
// SQLite is enough for an internal deployment and keeps the binary
// self-contained; every query lives here so moving to Postgres is one package.
// The schema is a list of migrations applied in order and recorded in
// PRAGMA user_version; a migration is never edited once released, only
// followed by another.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

// Project roles. The owner is projects.owner_id and never a members row.
const (
	RoleOwner  = "owner"
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

// Session states.
const (
	SessionStarting = "starting"
	SessionRunning  = "running"
	SessionPaused   = "paused"
	SessionStopped  = "stopped"
	SessionFailed   = "failed"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db  *sql.DB
	now func() time.Time
}

type Session struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	Branch    string `json:"branch"`
	Claim     string `json:"claim"`
	// Token is the credential the pod presents, in the clear only when a
	// session is made or resumed (to store); read back it is empty, and
	// TokenSealed holds it.
	Token       string `json:"-"`
	TokenSealed string `json:"-"`
	// SignIn is how the person signed in when they started the session
	// ("dev", "oidc", …).
	SignIn    string     `json:"-"`
	State     string     `json:"state"`
	Error     string     `json:"error,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	Model     string     `json:"model,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	// LastActivity is the last model call or message from its person.
	LastActivity time.Time  `json:"last_activity"`
	PausedAt     *time.Time `json:"paused_at,omitempty"`
	// Pods counts the pods the session has had; a resume claims a new one.
	Pods int `json:"-"`
	// PolicyProject and PolicyCommit are the org policy the session runs
	// under, fixed when it was made; empty when there was none.
	PolicyProject string `json:"policy_project,omitempty"`
	PolicyCommit  string `json:"policy_commit,omitempty"`
	// Base is the branch the session's branch was cut from, when it is not
	// the project's default: a fix starts from the branch the app deploys
	// from. Empty means the default branch.
	Base string `json:"base,omitempty"`
	// Fix is the failure the session was opened to fix, from Toft's Fix with
	// Garth link; nil for any other session. FixPrompted is whether the agent
	// has been told about it yet.
	Fix         *SessionFix `json:"fix,omitempty"`
	FixPrompted bool        `json:"-"`
}

// SessionFix names a failure on a Toft app by id — never its text — and
// where Ship takes the fix: the install, the app and the branch it deploys
// from.
type SessionFix struct {
	Kind        string `json:"kind"` // deploy, run or event
	ID          string `json:"id"`
	InstallID   string `json:"install_id"`
	InstallName string `json:"install_name,omitempty"`
	App         string `json:"app"`
	AppID       string `json:"app_id"`
	Branch      string `json:"branch"`
}

// migrations[i] takes the schema from version i to i+1.
var migrations = []string{
	// 1: the MVP's schema.
	`
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS projects (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  owner_id INTEGER NOT NULL REFERENCES users(id),
  upstream_url TEXT NOT NULL DEFAULT '',
  default_branch TEXT NOT NULL DEFAULT 'main',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS members (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id),
  role TEXT NOT NULL CHECK (role IN ('editor','viewer')),
  PRIMARY KEY (project_id, user_id)
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id),
  branch TEXT NOT NULL,
  claim TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  state TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);`,
	// 2: people, sign-ins, settings, the audit log.
	`
ALTER TABLE users ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN admin INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE users ADD COLUMN git_name TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN git_email TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN notify_budget INTEGER NOT NULL DEFAULT 1;
ALTER TABLE users ADD COLUMN personal_instructions TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN budget REAL;
ALTER TABLE users ADD COLUMN daily_budget REAL;
ALTER TABLE users ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;
CREATE TABLE logins (
  id TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  method TEXT NOT NULL,
  client TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  last_active INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX logins_user ON logins(user_id);
CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE audit (
  id INTEGER PRIMARY KEY,
  at INTEGER NOT NULL,
  actor TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_at ON audit(at);
CREATE INDEX sessions_user ON sessions(user_id, state);
CREATE INDEX sessions_project ON sessions(project_id, created_at);`,
	// 3: project settings, groups, temporary shares, favorites, variables.
	`
CREATE TABLE groups (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  description TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local','oidc')),
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE group_members (
  group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('manager','member')),
  PRIMARY KEY (group_id, user_id)
);
CREATE INDEX group_members_user ON group_members(user_id);
ALTER TABLE projects ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN monthly_budget REAL;
ALTER TABLE projects ADD COLUMN daily_budget REAL;
ALTER TABLE projects ADD COLUMN fetch_repos TEXT NOT NULL DEFAULT '[]';
ALTER TABLE projects ADD COLUMN template_id TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN owner_group_id TEXT REFERENCES groups(id);
ALTER TABLE projects ADD COLUMN owner_merges_instructions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN toft_install TEXT NOT NULL DEFAULT '';
ALTER TABLE members ADD COLUMN expires_at INTEGER;
ALTER TABLE members ADD COLUMN added_by TEXT NOT NULL DEFAULT '';
CREATE INDEX members_user ON members(user_id);
CREATE TABLE project_groups (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('editor','viewer')),
  expires_at INTEGER,
  PRIMARY KEY (project_id, group_id)
);
CREATE TABLE favorites (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, project_id)
);
CREATE TABLE project_opens (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  at INTEGER NOT NULL,
  PRIMARY KEY (user_id, project_id)
);
CREATE TABLE project_vars (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  secret INTEGER NOT NULL DEFAULT 0,
  value TEXT NOT NULL,
  hosts TEXT NOT NULL DEFAULT '[]',
  updated_at INTEGER NOT NULL,
  updated_by TEXT NOT NULL,
  PRIMARY KEY (project_id, name)
);`,
	// 4: models with their prices, and every metered model call.
	`
CREATE TABLE models (
  id TEXT PRIMARY KEY,
  label TEXT NOT NULL,
  provider TEXT NOT NULL DEFAULT 'Amazon Bedrock',
  enabled INTEGER NOT NULL DEFAULT 1,
  is_default INTEGER NOT NULL DEFAULT 0,
  input_per_mtok REAL NOT NULL DEFAULT 0,
  output_per_mtok REAL NOT NULL DEFAULT 0,
  cache_read_per_mtok REAL NOT NULL DEFAULT 0,
  cache_write_per_mtok REAL NOT NULL DEFAULT 0,
  added_at INTEGER NOT NULL
);
CREATE TABLE usage (
  id INTEGER PRIMARY KEY,
  at INTEGER NOT NULL,
  day TEXT NOT NULL,
  session_id TEXT NOT NULL,
  user_id INTEGER NOT NULL,
  project_id TEXT NOT NULL,
  model TEXT NOT NULL,
  input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens INTEGER NOT NULL DEFAULT 0,
  cost REAL NOT NULL DEFAULT 0,
  status INTEGER NOT NULL DEFAULT 200,
  ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX usage_day ON usage(day);
CREATE INDEX usage_at ON usage(at);
CREATE INDEX usage_user ON usage(user_id, day);
CREATE INDEX usage_project ON usage(project_id, day);
CREATE INDEX usage_session ON usage(session_id);
ALTER TABLE sessions ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN ended_at INTEGER;
ALTER TABLE sessions ADD COLUMN last_activity INTEGER NOT NULL DEFAULT 0;`,
	// 5: pausing, guests in a live session, and the conversation kept.
	`
ALTER TABLE sessions ADD COLUMN paused_at INTEGER;
ALTER TABLE sessions ADD COLUMN pods INTEGER NOT NULL DEFAULT 1;
CREATE TABLE session_guests (
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  access TEXT NOT NULL CHECK (access IN ('watch','drive')),
  added_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, user_id)
);
CREATE TABLE transcript (
  id INTEGER PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  at INTEGER NOT NULL,
  role TEXT NOT NULL,
  author TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  tool_name TEXT NOT NULL DEFAULT '',
  tool_summary TEXT NOT NULL DEFAULT '',
  tool_output TEXT NOT NULL DEFAULT '',
  tool_error INTEGER NOT NULL DEFAULT 0,
  digest TEXT NOT NULL,
  UNIQUE (session_id, digest)
);
CREATE INDEX transcript_session ON transcript(session_id, at, id);`,
	// 6: spending alerts, what they fired, and who has read it.
	`
CREATE TABLE alert_rules (
  id TEXT PRIMARY KEY,
  scope TEXT NOT NULL CHECK (scope IN ('org','each_user','user','project','self')),
  subject TEXT NOT NULL DEFAULT '',
  metric TEXT NOT NULL CHECK (metric IN ('month','day','rate','session')),
  threshold REAL NOT NULL,
  unit TEXT NOT NULL CHECK (unit IN ('usd','budget_pct')),
  channels TEXT NOT NULL DEFAULT '["in_app"]',
  audience TEXT NOT NULL CHECK (audience IN ('admins','person','both')),
  slack_channel TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE alert_state (
  rule_id TEXT NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
  subject TEXT NOT NULL,
  since INTEGER NOT NULL,
  PRIMARY KEY (rule_id, subject)
);
CREATE TABLE alert_events (
  id INTEGER PRIMARY KEY,
  at INTEGER NOT NULL,
  rule_id TEXT NOT NULL,
  scope TEXT NOT NULL,
  subject TEXT NOT NULL,
  metric TEXT NOT NULL,
  value REAL NOT NULL,
  limit_usd REAL NOT NULL
);
CREATE INDEX alert_events_at ON alert_events(at);
CREATE TABLE notifications (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_id INTEGER NOT NULL REFERENCES alert_events(id) ON DELETE CASCADE,
  read INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, event_id)
);`,
	// 7: the key a session's saved conversation is encrypted with (sealed).
	`ALTER TABLE sessions ADD COLUMN wip_key TEXT NOT NULL DEFAULT '';`,
	// 8: who a person is at the identity provider (issuer + subject).
	`ALTER TABLE users ADD COLUMN oidc_sub TEXT;
CREATE UNIQUE INDEX users_oidc_sub ON users(oidc_sub) WHERE oidc_sub IS NOT NULL;`,
	// 9: people's connections to git hosts (tokens sealed).
	`
CREATE TABLE git_connections (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  host_id TEXT NOT NULL,
  account TEXT NOT NULL,
  token TEXT NOT NULL,
  refresh_token TEXT NOT NULL DEFAULT '',
  expires_at INTEGER,
  connected_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, host_id)
);`,
	// 10: the Toft apps a project deploys to, each on a named install. An app
	// belongs to one project, so a link from Toft finds exactly one.
	`
CREATE TABLE project_toft_apps (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  install_id TEXT NOT NULL,
  app TEXT NOT NULL,
  added_at INTEGER NOT NULL,
  added_by TEXT NOT NULL,
  PRIMARY KEY (install_id, app)
);
CREATE INDEX project_toft_apps_project ON project_toft_apps(project_id);`,
	// 11: models offered to some groups only; a bell entry that is a sentence
	// (an access request, a license notice) rather than a spending alert.
	`ALTER TABLE models ADD COLUMN groups TEXT NOT NULL DEFAULT '[]';
ALTER TABLE alert_events ADD COLUMN text TEXT NOT NULL DEFAULT '';
ALTER TABLE alert_events ADD COLUMN link TEXT NOT NULL DEFAULT '';`,
	// 12: what a group gives its members by default: a model and budgets.
	`ALTER TABLE groups ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE groups ADD COLUMN member_budget REAL;
ALTER TABLE groups ADD COLUMN member_daily_budget REAL;`,
	// 13: an archived project: kept, read-only, out of the way.
	`ALTER TABLE projects ADD COLUMN archived_at INTEGER;`,
	// 14: whether the person's email is one Garth can vouch for to Toft:
	// the identity provider said it was verified, or an administrator set it.
	`ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0;`,
	// 15: a session's token is kept as its SHA-256 (token) and sealed
	// (token_sealed, to hand the pod again on reconnect), never in the
	// clear; HashSessionTokens converts rows from before (token_hashed = 0).
	// sign_in is how the session's person signed in when they started it.
	`ALTER TABLE sessions ADD COLUMN token_sealed TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN token_hashed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN sign_in TEXT NOT NULL DEFAULT '';`,
	// 16: the claim (pod) a guest drove: while it is the session's current
	// one, the pod listener doesn't act as the session's person.
	`ALTER TABLE sessions ADD COLUMN guest_drove TEXT NOT NULL DEFAULT '';`,
	// 17: an org-wide group: every administrator manages it and owns the
	// projects it owns, alongside its own managers.
	`ALTER TABLE groups ADD COLUMN org_wide INTEGER NOT NULL DEFAULT 0;`,
	// 18: tags administrators attach to people and groups, one value per key;
	// a cost-allocation key splits spend by its values.
	`
CREATE TABLE tags (
  key TEXT PRIMARY KEY,
  description TEXT NOT NULL DEFAULT '',
  cost_allocation INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE user_tags (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key TEXT NOT NULL REFERENCES tags(key) ON DELETE CASCADE,
  value TEXT NOT NULL,
  PRIMARY KEY (user_id, key)
);
CREATE TABLE group_tags (
  group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  key TEXT NOT NULL REFERENCES tags(key) ON DELETE CASCADE,
  value TEXT NOT NULL,
  PRIMARY KEY (group_id, key)
);
CREATE INDEX group_tags_key ON group_tags(key);
CREATE INDEX user_tags_key ON user_tags(key);`,
	// 19: the org policy a session runs under: the policy project and the
	// commit of it fixed when the session was made.
	`ALTER TABLE sessions ADD COLUMN policy_project TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN policy_commit TEXT NOT NULL DEFAULT '';`,
	// 20: a Toft app is known by its id, not its slug alone: a slug is free
	// again once its app is deleted, and a new app under it is not the old
	// one. A link made by typing the slug has no id until one is learned
	// from Toft; until then it is the only link that slug may have.
	`
CREATE TABLE project_toft_apps_new (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  install_id TEXT NOT NULL,
  app TEXT NOT NULL,
  app_id TEXT NOT NULL DEFAULT '',
  added_at INTEGER NOT NULL,
  added_by TEXT NOT NULL
);
INSERT INTO project_toft_apps_new (project_id, install_id, app, added_at, added_by)
  SELECT project_id, install_id, app, added_at, added_by FROM project_toft_apps;
DROP TABLE project_toft_apps;
ALTER TABLE project_toft_apps_new RENAME TO project_toft_apps;
CREATE INDEX project_toft_apps_project ON project_toft_apps(project_id);
CREATE UNIQUE INDEX project_toft_apps_id ON project_toft_apps(install_id, app_id) WHERE app_id != '';
CREATE UNIQUE INDEX project_toft_apps_unbound ON project_toft_apps(install_id, app) WHERE app_id = '';`,
	// 21: sessions' Toft keys (sealed), kept across a restart; revoke = 1 is
	// one waiting for Toft to revoke it, tried_at its last failed try.
	`
CREATE TABLE toft_keys (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL,
  install_id TEXT NOT NULL,
  install_url TEXT NOT NULL,
  key_sealed TEXT NOT NULL,
  key_name TEXT NOT NULL DEFAULT '',
  user_label TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL DEFAULT 0,
  exchanged INTEGER NOT NULL DEFAULT 0,
  revoke INTEGER NOT NULL DEFAULT 0,
  tried_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX toft_keys_live ON toft_keys(session_id, install_id) WHERE revoke = 0;
CREATE INDEX toft_keys_revoke ON toft_keys(revoke);`,
	// 22: the local administrator's password sign-in (one row; the hash is
	// all that is kept), turned on and off only by `garth local-admin`.
	`
CREATE TABLE local_admin (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  enabled INTEGER NOT NULL DEFAULT 0,
  password_hash TEXT NOT NULL DEFAULT '',
  failures INTEGER NOT NULL DEFAULT 0,
  locked_until INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);`,
	// What a deleted project was called and whose it was, so its spend
	// still names it.
	`CREATE TABLE deleted_projects (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  owner TEXT NOT NULL DEFAULT '',
  owner_is_group INTEGER NOT NULL DEFAULT 0,
  deleted_at INTEGER NOT NULL
);`,
	// The zone a person reads times in, and where an audited request came from.
	`ALTER TABLE users ADD COLUMN time_zone TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';`,
	// Announcement emails (Toft's): a draft, then a send to an audience
	// frozen into one recipient row per person, whatever happened to them.
	`CREATE TABLE announcements (
  id TEXT PRIMARY KEY,
  subject TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  link_url TEXT NOT NULL DEFAULT '',
  link_text TEXT NOT NULL DEFAULT '',
  audience TEXT NOT NULL DEFAULT 'all',
  status TEXT NOT NULL DEFAULT 'draft',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  resend_of TEXT NOT NULL DEFAULT '',
  sent_by TEXT NOT NULL DEFAULT '',
  sent_at INTEGER NOT NULL DEFAULT 0,
  completed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE announcement_recipients (
  id INTEGER PRIMARY KEY,
  announcement_id TEXT NOT NULL REFERENCES announcements(id) ON DELETE CASCADE,
  username TEXT NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  reason TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  completed_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX announcement_recipients_by_announcement ON announcement_recipients(announcement_id, status);`,
	// The picture the identity provider sent (GitHub's avatar, OIDC's
	// picture claim), refreshed at each sign-in.
	`ALTER TABLE users ADD COLUMN avatar_url TEXT NOT NULL DEFAULT '';`,
	// Who a deleted person was, so spend they ran up still names them.
	`CREATE TABLE deleted_users (
  id INTEGER PRIMARY KEY,
  username TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  deleted_at INTEGER NOT NULL
);`,
	// Fix with Garth: the branch a session was cut from when not the
	// default, the failure it was opened to fix (JSON), and whether the
	// agent has been told.
	`ALTER TABLE sessions ADD COLUMN base TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN fix TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN fix_prompted INTEGER NOT NULL DEFAULT 0;`,
}

func Open(path string) (*Store, error) {
	// Owner-only, and so are the -wal and -shm files SQLite makes beside it
	// (it gives them the database's mode). Files from before are tightened.
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Chmod(path+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

// SetClock replaces the store's clock, for tests.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// DB is the handle, for health checks.
func (s *Store) DB() *sql.DB { return s.db }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

type scanner interface{ Scan(...any) error }

func collect[T any](rows *sql.Rows, err error, scan func(scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// unixOrZero is a stored unix time as a time, zero when unset.
func unixOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}

func nullFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func floatPtr(n sql.NullFloat64) *float64 {
	if !n.Valid {
		return nil
	}
	v := n.Float64
	return &v
}

func (s *Store) exec(ctx context.Context, q string, args ...any) error {
	_, err := s.db.ExecContext(ctx, q, args...)
	return err
}
