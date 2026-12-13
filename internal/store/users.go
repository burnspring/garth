package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// User statuses. "invited" is a name someone shared a project with, or an
// administrator invited, that has not signed in yet; "pending" signed in
// while joining needs approval; "refused" was turned down.
const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
	StatusInvited   = "invited"
	StatusPending   = "pending"
	StatusRefused   = "refused"
)

type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	// EmailVerified is that the identity provider verified Email, or an
	// administrator set it; only then does Garth vouch for it to Toft.
	EmailVerified        bool   `json:"email_verified"`
	Admin                bool   `json:"admin"`
	Status               string `json:"status"`
	GitName              string `json:"git_name"`
	GitEmail             string `json:"git_email"`
	DefaultModel         string `json:"default_model"`
	NotifyBudget         bool   `json:"notify_budget"`
	PersonalInstructions string `json:"personal_instructions"`
	// TimeZone is the zone the person reads times in: "" follows the
	// install's default, "browser" each browser's own, else an IANA name.
	TimeZone    string    `json:"time_zone"`
	Budget      *float64  `json:"budget,omitempty"`
	DailyBudget *float64  `json:"daily_budget,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	LastSeen    time.Time `json:"last_seen"`
}

// CommitName and CommitEmail are what the person's commits carry.
func (u User) CommitName() string {
	if u.GitName != "" {
		return u.GitName
	}
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Username
}

func (u User) CommitEmail() string {
	if u.GitEmail != "" {
		return u.GitEmail
	}
	if u.Email != "" {
		return u.Email
	}
	return u.Username + "@garth.local"
}

const userCols = `u.id, u.username, u.display_name, u.email, u.admin, u.status, u.git_name, u.git_email, u.default_model,
  u.notify_budget, u.personal_instructions, u.budget, u.daily_budget, u.created_at, u.last_seen, u.email_verified, u.time_zone`

func scanUser(sc scanner) (User, error) {
	var u User
	var created, seen int64
	var budget, daily sql.NullFloat64
	err := sc.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Admin, &u.Status, &u.GitName, &u.GitEmail, &u.DefaultModel,
		&u.NotifyBudget, &u.PersonalInstructions, &budget, &daily, &created, &seen, &u.EmailVerified, &u.TimeZone)
	u.Budget, u.DailyBudget = floatPtr(budget), floatPtr(daily)
	u.CreatedAt, u.LastSeen = unixOrZero(created), unixOrZero(seen)
	return u, err
}

// SignIn is what a sign-in knows about the person: the name, and whatever
// the identity provider said.
type SignIn struct {
	Username    string
	DisplayName string
	Email       string
	// EmailVerified is the identity provider's email_verified claim.
	EmailVerified bool
	Admin         *bool // set by the identity provider's admin group; nil leaves it
	// AvatarURL is the provider's picture of them, an https address; empty
	// leaves the one kept.
	AvatarURL string
}

// UpsertUser returns the user with this name, creating it on first sign-in.
// An invited name becomes active; a status set by an administrator stays.
// Names and emails from the identity provider fill what is still empty.
func (s *Store) UpsertUser(ctx context.Context, username string) (User, error) {
	return s.SignInUser(ctx, SignIn{Username: username}, StatusActive)
}

// SignInUser records a sign-in. newStatus is what a first-time person
// becomes (active, or pending when joining needs approval).
func (s *Store) SignInUser(ctx context.Context, in SignIn, newStatus string) (User, error) {
	now := s.now().Unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO users (username, created_at, status) VALUES (?, ?, ?) ON CONFLICT(username) DO NOTHING`, in.Username, now, newStatus)
	if err != nil {
		return User{}, err
	}
	err = s.exec(ctx, `UPDATE users SET
		status = CASE WHEN status = 'invited' THEN ? ELSE status END,
		display_name = CASE WHEN display_name = '' THEN ? ELSE display_name END,
		email = CASE WHEN email = '' THEN ? ELSE email END,
		last_seen = ?
		WHERE username = ?`, newStatus, in.DisplayName, in.Email, now, in.Username)
	if err != nil {
		return User{}, err
	}
	if in.EmailVerified && in.Email != "" {
		if err := s.exec(ctx, `UPDATE users SET email_verified = 1 WHERE username = ? AND email = ? COLLATE NOCASE`, in.Username, in.Email); err != nil {
			return User{}, err
		}
	}
	if strings.HasPrefix(in.AvatarURL, "https://") && len(in.AvatarURL) < 2000 {
		if err := s.exec(ctx, `UPDATE users SET avatar_url = ? WHERE username = ?`, in.AvatarURL, in.Username); err != nil {
			return User{}, err
		}
	}
	if in.Admin != nil {
		if err := s.exec(ctx, `UPDATE users SET admin = ? WHERE username = ?`, *in.Admin, in.Username); err != nil {
			return User{}, err
		}
	}
	return s.UserByName(ctx, in.Username)
}

// EnsureUser returns the user, creating an invited one for a name nobody
// has signed in as yet (a share before a first visit).
func (s *Store) EnsureUser(ctx context.Context, username string) (User, error) {
	if err := s.exec(ctx, `INSERT INTO users (username, created_at, status) VALUES (?, ?, 'invited') ON CONFLICT(username) DO NOTHING`, username, s.now().Unix()); err != nil {
		return User{}, err
	}
	return s.UserByName(ctx, username)
}

func (s *Store) UserByName(ctx context.Context, username string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.username = ?`, username))
	return u, notFound(err)
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = ?`, id))
	return u, notFound(err)
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE lower(u.email) = lower(?) LIMIT 1`, email))
	return u, notFound(err)
}

// Users lists everyone, by name.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users u ORDER BY u.username`)
	return collect(rows, err, scanUser)
}

// UsersWithStatus lists the people in one status, newest first.
func (s *Store) UsersWithStatus(ctx context.Context, status string) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.status = ? ORDER BY u.last_seen DESC`, status)
	return collect(rows, err, scanUser)
}

// Admins lists the administrators.
func (s *Store) Admins(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.admin = 1 AND u.status = 'active' ORDER BY u.username`)
	return collect(rows, err, scanUser)
}

// UserPatch is a partial update; nil fields are left alone. A budget set to
// a negative number is cleared (back to the organization's default).
type UserPatch struct {
	DisplayName          *string  `json:"display_name"`
	Email                *string  `json:"email"`
	GitName              *string  `json:"git_name"`
	GitEmail             *string  `json:"git_email"`
	DefaultModel         *string  `json:"default_model"`
	NotifyBudget         *bool    `json:"notify_budget"`
	PersonalInstructions *string  `json:"personal_instructions"`
	TimeZone             *string  `json:"time_zone"`
	Admin                *bool    `json:"admin"`
	Status               *string  `json:"status"`
	Budget               *float64 `json:"budget"`
	DailyBudget          *float64 `json:"daily_budget"`
}

// UnmarshalJSON lets `"budget": null` mean "clear it", which a plain
// *float64 cannot tell apart from the field being absent.
func (p *UserPatch) UnmarshalJSON(b []byte) error {
	type plain UserPatch
	if err := json.Unmarshal(b, (*plain)(p)); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	clear := -1.0
	for k, dst := range map[string]**float64{"budget": &p.Budget, "daily_budget": &p.DailyBudget} {
		if v, ok := raw[k]; ok && strings.TrimSpace(string(v)) == "null" {
			*dst = &clear
		}
	}
	return nil
}

func (s *Store) PatchUser(ctx context.Context, id int64, p UserPatch) error {
	set := []string{}
	args := []any{}
	str := func(col string, v *string) {
		if v != nil {
			set = append(set, col+" = ?")
			args = append(args, strings.TrimSpace(*v))
		}
	}
	str("display_name", p.DisplayName)
	str("email", p.Email)
	// A changed address is the person's word until an administrator or the
	// identity provider vouches for it.
	if p.Email != nil {
		set = append(set, "email_verified = CASE WHEN email = ? COLLATE NOCASE THEN email_verified ELSE 0 END")
		args = append(args, strings.TrimSpace(*p.Email))
	}
	str("git_name", p.GitName)
	str("git_email", p.GitEmail)
	str("default_model", p.DefaultModel)
	str("time_zone", p.TimeZone)
	if p.PersonalInstructions != nil {
		set = append(set, "personal_instructions = ?")
		args = append(args, *p.PersonalInstructions)
	}
	if p.NotifyBudget != nil {
		set = append(set, "notify_budget = ?")
		args = append(args, *p.NotifyBudget)
	}
	if p.Admin != nil {
		set = append(set, "admin = ?")
		args = append(args, *p.Admin)
	}
	if p.Status != nil {
		switch *p.Status {
		case StatusActive, StatusSuspended, StatusInvited, StatusPending, StatusRefused:
		default:
			return errors.New("status must be active, suspended, invited, pending or refused")
		}
		set = append(set, "status = ?")
		args = append(args, *p.Status)
	}
	for col, v := range map[string]*float64{"budget": p.Budget, "daily_budget": p.DailyBudget} {
		if v == nil {
			continue
		}
		set = append(set, col+" = ?")
		if *v < 0 {
			args = append(args, nil)
		} else {
			args = append(args, *v)
		}
	}
	if len(set) == 0 {
		return nil
	}
	args = append(args, id)
	return s.exec(ctx, `UPDATE users SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...)
}

// SetAdmins makes these names administrators.
func (s *Store) SetAdmins(ctx context.Context, names []string) error {
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		if _, err := s.EnsureUser(ctx, n); err != nil {
			return err
		}
		if err := s.exec(ctx, `UPDATE users SET admin = 1 WHERE username = ?`, n); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUser removes a person who never did anything here (a refused or
// withdrawn invitation). One who owns projects or ran sessions is suspended
// instead, so the history stays readable.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const free = `NOT EXISTS (SELECT 1 FROM projects WHERE owner_id = ?) AND NOT EXISTS (SELECT 1 FROM sessions WHERE user_id = ?)`
	// A project shared with them meanwhile holds a member row, which would
	// otherwise refuse the delete.
	if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE user_id = ? AND `+free, id, id, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ? AND `+free, id, id, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- sign-ins ----

type Login struct {
	ID         string    `json:"id"`
	UserID     int64     `json:"-"`
	Method     string    `json:"method"`
	Client     string    `json:"client"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"signed_in_at"`
	LastActive time.Time `json:"last_active"`
	ExpiresAt  time.Time `json:"-"`
}

const loginCols = `id, user_id, method, client, ip, created_at, last_active, expires_at`

func scanLogin(sc scanner) (Login, error) {
	var l Login
	var c, a, e int64
	err := sc.Scan(&l.ID, &l.UserID, &l.Method, &l.Client, &l.IP, &c, &a, &e)
	l.CreatedAt, l.LastActive, l.ExpiresAt = time.Unix(c, 0), time.Unix(a, 0), time.Unix(e, 0)
	return l, err
}

func (s *Store) CreateLogin(ctx context.Context, l Login) error {
	now := s.now().Unix()
	return s.exec(ctx, `INSERT INTO logins (`+loginCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.UserID, l.Method, l.Client, l.IP, now, now, l.ExpiresAt.Unix())
}

// Login returns a sign-in that is neither revoked nor expired.
func (s *Store) Login(ctx context.Context, id string) (Login, error) {
	l, err := scanLogin(s.db.QueryRowContext(ctx, `SELECT `+loginCols+` FROM logins WHERE id = ? AND revoked = 0 AND expires_at > ?`, id, s.now().Unix()))
	return l, notFound(err)
}

// TouchLogin records activity, at most once a minute per sign-in.
func (s *Store) TouchLogin(ctx context.Context, l Login) error {
	now := s.now().Unix()
	if now-l.LastActive.Unix() < 60 {
		return nil
	}
	if err := s.exec(ctx, `UPDATE logins SET last_active = ? WHERE id = ?`, now, l.ID); err != nil {
		return err
	}
	return s.exec(ctx, `UPDATE users SET last_seen = ? WHERE id = ?`, now, l.UserID)
}

func (s *Store) Logins(ctx context.Context, userID int64) ([]Login, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+loginCols+` FROM logins WHERE user_id = ? AND revoked = 0 AND expires_at > ? ORDER BY last_active DESC`, userID, s.now().Unix())
	return collect(rows, err, scanLogin)
}

// RevokeLogin ends one of the person's sign-ins.
func (s *Store) RevokeLogin(ctx context.Context, userID int64, id string) error {
	return s.exec(ctx, `UPDATE logins SET revoked = 1 WHERE user_id = ? AND id = ?`, userID, id)
}

// RevokeLogins ends every sign-in of the person except keep (may be "").
func (s *Store) RevokeLogins(ctx context.Context, userID int64, keep string) error {
	return s.exec(ctx, `UPDATE logins SET revoked = 1 WHERE user_id = ? AND id != ?`, userID, keep)
}

// PruneLogins deletes sign-ins that ended more than a month ago.
func (s *Store) PruneLogins(ctx context.Context) error {
	cut := s.now().Add(-30 * 24 * time.Hour).Unix()
	return s.exec(ctx, `DELETE FROM logins WHERE expires_at < ? OR (revoked = 1 AND last_active < ?)`, cut, cut)
}

// ActiveUsersSince counts people who signed in or were active since t.
func (s *Store) ActiveUsersSince(ctx context.Context, t time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE last_seen >= ? AND status = 'active'`, t.Unix()).Scan(&n)
	return n, err
}

// UserCounts is, per person, the projects they reach directly and their
// live sessions.
type UserCount struct{ Projects, Live int }

func (s *Store) UserCounts(ctx context.Context) (map[int64]UserCount, error) {
	out := map[int64]UserCount{}
	rows, err := s.db.QueryContext(ctx, `SELECT u.id,
		(SELECT COUNT(*) FROM projects p WHERE p.owner_id = u.id) + (SELECT COUNT(*) FROM members m WHERE m.user_id = u.id),
		(SELECT COUNT(*) FROM sessions x WHERE x.user_id = u.id AND x.state IN ('starting','running'))
		FROM users u`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var c UserCount
		if err := rows.Scan(&id, &c.Projects, &c.Live); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// UserBySubject finds the person an identity provider subject belongs to.
func (s *Store) UserBySubject(ctx context.Context, sub string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users u WHERE u.oidc_sub = ?`, sub))
	return u, notFound(err)
}

// SubjectOf is the subject a username is bound to, "" when none.
func (s *Store) SubjectOf(ctx context.Context, username string) (string, error) {
	var sub sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT oidc_sub FROM users WHERE username = ?`, username).Scan(&sub)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sub.String, err
}

// BindSubject ties a username to an identity provider subject.
// ErrSubjectTaken is BindSubject finding the name bound to another subject
// (two first sign-ins raced for it).
var ErrSubjectTaken = errors.New("that username is bound to another sign-in")

// BindSubject ties a username to an identity provider subject, or returns
// ErrSubjectTaken when another subject holds it.
func (s *Store) BindSubject(ctx context.Context, username, sub string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET oidc_sub = ? WHERE username = ? AND (oidc_sub IS NULL OR oidc_sub = ?)`, sub, username, sub)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrSubjectTaken
	}
	return nil
}

// SetEmailVerified records that an administrator vouches for a person's email.
func (s *Store) SetEmailVerified(ctx context.Context, id int64, on bool) error {
	return s.exec(ctx, `UPDATE users SET email_verified = ? WHERE id = ?`, on, id)
}

// AvatarURL is the picture kept for a person, "" when there is none.
func (s *Store) AvatarURL(ctx context.Context, username string) (string, error) {
	var u string
	err := s.db.QueryRowContext(ctx, `SELECT avatar_url FROM users WHERE username = ?`, username).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return u, err
}

// ErrOwnsProjects is a person who still owns projects of their own: they
// are deleted or transferred first.
var ErrOwnsProjects = errors.New("they still own projects")

// RemoveUser deletes a person an administrator removes: their sessions
// (with their transcripts), sign-ins, shares and group places go; their
// name is kept for the spend they ran up. A project their group owns, which
// they happened to create, is recorded as created by actorID instead. Their
// live sessions must have been ended first.
func (s *Store) RemoveUser(ctx context.Context, id, actorID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var own int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE owner_id = ? AND owner_group_id IS NULL`, id).Scan(&own); err != nil {
		return err
	}
	if own > 0 {
		return ErrOwnsProjects
	}
	for _, q := range []string{
		`INSERT OR REPLACE INTO deleted_users (id, username, display_name, deleted_at) SELECT id, username, display_name, ? FROM users WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, s.now().Unix(), id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE projects SET owner_id = ? WHERE owner_id = ? AND owner_group_id IS NOT NULL`, actorID, id); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM sessions WHERE user_id = ?`,
		`DELETE FROM members WHERE user_id = ?`,
		`DELETE FROM users WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ProjectsOwnedBy is the projects a person owns themselves (not through a
// group).
func (s *Store) ProjectsOwnedBy(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM projects WHERE owner_id = ? AND owner_group_id IS NULL ORDER BY name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
