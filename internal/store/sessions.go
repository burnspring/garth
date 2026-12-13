package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const sessionCols = `s.id, s.project_id, s.user_id, u.username, s.branch, s.claim, s.token_sealed, s.sign_in, s.state, s.error, s.created_at, s.model, s.ended_at, s.last_activity, s.paused_at, s.pods, s.policy_project, s.policy_commit, s.base, s.fix, s.fix_prompted`

// HashToken is what the sessions table keeps of a session token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func scanSession(sc scanner) (Session, error) {
	var x Session
	var created, last int64
	var ended, paused sql.NullInt64
	var fix string
	err := sc.Scan(&x.ID, &x.ProjectID, &x.UserID, &x.Username, &x.Branch, &x.Claim, &x.TokenSealed, &x.SignIn, &x.State, &x.Error, &created, &x.Model, &ended, &last, &paused, &x.Pods, &x.PolicyProject, &x.PolicyCommit, &x.Base, &fix, &x.FixPrompted)
	if fix != "" {
		var f SessionFix
		if json.Unmarshal([]byte(fix), &f) == nil {
			x.Fix = &f
		}
	}
	if paused.Valid {
		t := time.Unix(paused.Int64, 0)
		x.PausedAt = &t
	}
	x.CreatedAt = time.Unix(created, 0)
	if ended.Valid {
		t := time.Unix(ended.Int64, 0)
		x.EndedAt = &t
	}
	x.LastActivity = time.Unix(max(last, created), 0)
	return x, err
}

func (s *Store) CreateSession(ctx context.Context, x Session) error {
	now := s.now().Unix()
	fix, err := fixJSON(x.Fix)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO sessions (id, project_id, user_id, branch, claim, token, token_sealed, token_hashed, sign_in, state, created_at, model, last_activity, policy_project, policy_commit, base, fix) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.ProjectID, x.UserID, x.Branch, x.Claim, HashToken(x.Token), x.TokenSealed, x.SignIn, x.State, now, x.Model, now, x.PolicyProject, x.PolicyCommit, x.Base, fix)
}

func fixJSON(f *SessionFix) (string, error) {
	if f == nil {
		return "", nil
	}
	b, err := json.Marshal(f)
	return string(b), err
}

// SetSessionFix gives a live session a failure to fix, from a Fix with Garth
// link that found it already running: the agent is told again.
func (s *Store) SetSessionFix(ctx context.Context, id string, f SessionFix) error {
	fix, err := fixJSON(&f)
	if err != nil {
		return err
	}
	return s.exec(ctx, `UPDATE sessions SET fix = ?, fix_prompted = 0 WHERE id = ?`, fix, id)
}

// ClaimFixPrompt marks the session's fix as told to the agent, and reports
// whether this call did it: of two pods (or a reconnect) racing, one tells.
func (s *Store) ClaimFixPrompt(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET fix_prompted = 1 WHERE id = ? AND fix != '' AND fix_prompted = 0`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// HashSessionTokens converts sessions from before tokens were hashed: the
// token becomes its hash, and a live session's is sealed so its pod can be
// handed it again. Run once at start, before any pod connects.
func (s *Store) HashSessionTokens(ctx context.Context, seal func(string) (string, error)) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, token, state FROM sessions WHERE token_hashed = 0`)
	if err != nil {
		return err
	}
	type row struct{ id, token, state string }
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.token, &r.state); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range todo {
		sealed := ""
		if r.state == SessionStarting || r.state == SessionRunning {
			if sealed, err = seal(r.token); err != nil {
				return err
			}
		}
		if err := s.exec(ctx, `UPDATE sessions SET token = ?, token_sealed = ?, token_hashed = 1 WHERE id = ?`, HashToken(r.token), sealed, r.id); err != nil {
			return err
		}
	}
	return nil
}

// SetSessionState moves a session on; an ended one records when.
func (s *Store) SetSessionState(ctx context.Context, id, state, errMsg string) error {
	if state == SessionStopped || state == SessionFailed {
		return s.exec(ctx, `UPDATE sessions SET state = ?, error = ?, ended_at = COALESCE(ended_at, ?) WHERE id = ?`, state, errMsg, s.now().Unix(), id)
	}
	return s.exec(ctx, `UPDATE sessions SET state = ?, error = ? WHERE id = ?`, state, errMsg, id)
}

// TouchSession records activity in a session (a message from its person).
func (s *Store) TouchSession(ctx context.Context, id string) error {
	return s.exec(ctx, `UPDATE sessions SET last_activity = ? WHERE id = ?`, s.now().Unix(), id)
}

// MarkGuestDrove records that a guest drove the session's current pod, and
// says whether this is the first time for that pod.
func (s *Store) MarkGuestDrove(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET guest_drove = claim WHERE id = ? AND guest_drove <> claim`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GuestDrove says whether a guest drove the session's current pod.
func (s *Store) GuestDrove(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id = ? AND guest_drove <> '' AND guest_drove = claim`, id).Scan(&n)
	return n > 0, err
}

// SetSessionModel records the model a session runs.
func (s *Store) SetSessionModel(ctx context.Context, id, model string) error {
	return s.exec(ctx, `UPDATE sessions SET model = ? WHERE id = ?`, model, id)
}

func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// SessionByToken resolves the credential a pod presents to the git service
// and the model gateway. Only a live session's token is accepted.
func (s *Store) SessionByToken(ctx context.Context, token string) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token = ? AND s.token_hashed = 1 AND s.state IN ('starting','running')`, HashToken(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// ActiveSession is the user's live session on a project, if any: one per
// user per project, so reopening the page resumes rather than forks.
func (s *Store) ActiveSession(ctx context.Context, projectID string, userID int64) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.project_id = ? AND s.user_id = ? AND s.state IN ('starting','running','paused') ORDER BY s.created_at DESC LIMIT 1`, projectID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// Sessions lists a project's sessions, newest first.
func (s *Store) Sessions(ctx context.Context, projectID string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.project_id = ? ORDER BY s.created_at DESC LIMIT 50`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// LiveSessions lists every session not yet stopped, for the idle reaper.
func (s *Store) LiveSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.state IN ('starting','running')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// UserLiveSessions lists a person's sessions that hold a pod or a paused
// workspace: what suspending them must end.
func (s *Store) UserLiveSessions(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.user_id = ? AND s.state IN ('starting','running','paused')`, userID)
	return collect(rows, err, scanSession)
}

// UserSessions lists a person's most recent sessions.
func (s *Store) UserSessions(ctx context.Context, userID int64, n int) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.user_id = ? ORDER BY s.created_at DESC LIMIT ?`, userID, n)
	return collect(rows, err, scanSession)
}

func (s *Store) CountUserSessionsSince(ctx context.Context, userID int64, t time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ? AND created_at >= ?`, userID, t.Unix()).Scan(&n)
	return n, err
}

// PauseSession records that the session's pod went and its work is saved.
func (s *Store) PauseSession(ctx context.Context, id string) error {
	return s.exec(ctx, `UPDATE sessions SET state = 'paused', paused_at = ? WHERE id = ? AND state IN ('starting','running')`, s.now().Unix(), id)
}

// ResumeSession gives a paused session a new claim and token; it starts
// again. A paused session's old token is dead, so a lingering pod can't use it.
//
// tokenSealed is the token sealed; signIn how the person resuming it signed in.
func (s *Store) ResumeSession(ctx context.Context, id, claim, token, tokenSealed, signIn string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET state = 'starting', paused_at = NULL, claim = ?, token = ?, token_sealed = ?, token_hashed = 1, sign_in = ?, pods = pods + 1, last_activity = ?, error = ''
		WHERE id = ? AND state = 'paused'`, claim, HashToken(token), tokenSealed, signIn, s.now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- guests in a live session ----

type Guest struct {
	UserID      int64  `json:"-"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Access      string `json:"access"` // watch | drive
}

func (s *Store) Guests(ctx context.Context, sessionID string) ([]Guest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.username, u.display_name, g.access FROM session_guests g JOIN users u ON u.id = g.user_id WHERE g.session_id = ? ORDER BY u.username`, sessionID)
	return collect(rows, err, func(sc scanner) (Guest, error) {
		var g Guest
		err := sc.Scan(&g.UserID, &g.Username, &g.DisplayName, &g.Access)
		return g, err
	})
}

func (s *Store) Guest(ctx context.Context, sessionID string, userID int64) (Guest, error) {
	var g Guest
	err := s.db.QueryRowContext(ctx, `SELECT u.id, u.username, u.display_name, g.access FROM session_guests g JOIN users u ON u.id = g.user_id WHERE g.session_id = ? AND g.user_id = ?`, sessionID, userID).
		Scan(&g.UserID, &g.Username, &g.DisplayName, &g.Access)
	return g, notFound(err)
}

func (s *Store) SetGuests(ctx context.Context, sessionID string, gs []Guest) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_guests WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	for _, g := range gs {
		if g.Access != "watch" && g.Access != "drive" {
			return errors.New("access is watch or drive")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_guests (session_id, user_id, access, added_at) VALUES (?, ?, ?, ?)`, sessionID, g.UserID, g.Access, s.now().Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- the conversation, kept ----

type TranscriptEntry struct {
	At          time.Time `json:"at"`
	Role        string    `json:"role"` // user | assistant | tool | system
	Author      string    `json:"author,omitempty"`
	Text        string    `json:"text"`
	ToolName    string    `json:"-"`
	ToolSummary string    `json:"-"`
	ToolOutput  string    `json:"-"`
	ToolError   bool      `json:"-"`
	// Digest identifies the entry, so a replayed history adds nothing twice.
	Digest string `json:"-"`
}

func (s *Store) AddTranscript(ctx context.Context, sessionID string, e TranscriptEntry) error {
	return s.exec(ctx, `INSERT INTO transcript (session_id, at, role, author, text, tool_name, tool_summary, tool_output, tool_error, digest)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		sessionID, e.At.Unix(), e.Role, e.Author, e.Text, e.ToolName, e.ToolSummary, e.ToolOutput, e.ToolError, e.Digest)
}

func (s *Store) Transcript(ctx context.Context, sessionID string) ([]TranscriptEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, role, author, text, tool_name, tool_summary, tool_output, tool_error FROM transcript WHERE session_id = ? ORDER BY at, id`, sessionID)
	return collect(rows, err, func(sc scanner) (TranscriptEntry, error) {
		var e TranscriptEntry
		var at int64
		err := sc.Scan(&at, &e.Role, &e.Author, &e.Text, &e.ToolName, &e.ToolSummary, &e.ToolOutput, &e.ToolError)
		e.At = time.Unix(at, 0)
		return e, err
	})
}

func (s *Store) SessionsInStates(ctx context.Context, states ...string) ([]Session, error) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")
	args := make([]any, len(states))
	for i, st := range states {
		args[i] = st
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.state IN (`+ph+`) ORDER BY s.created_at DESC`, args...)
	return collect(rows, err, scanSession)
}

// WIPKey is the sealed key for the session's saved conversation; set once.
func (s *Store) WIPKey(ctx context.Context, id string) (string, error) {
	var k string
	err := s.db.QueryRowContext(ctx, `SELECT wip_key FROM sessions WHERE id = ?`, id).Scan(&k)
	return k, notFound(err)
}

func (s *Store) SetWIPKey(ctx context.Context, id, sealed string) error {
	return s.exec(ctx, `UPDATE sessions SET wip_key = ? WHERE id = ? AND wip_key = ''`, sealed, id)
}

// DeleteSession removes an ended session's record; its transcript and guest
// list go with it. Its usage stays: spend is history, and budgets count it.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	return s.exec(ctx, `DELETE FROM sessions WHERE id = ? AND state IN ('stopped','failed')`, id)
}
