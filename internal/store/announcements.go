package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// Announcement statuses: a draft is edited; sending and sent are records.
const (
	AnnouncementDraft   = "draft"
	AnnouncementSending = "sending"
	AnnouncementSent    = "sent"
)

// Recipient statuses. Abandoned is one Garth was still holding when it
// restarted: the record never claims a send that didn't happen.
const (
	RecipientPending   = "pending"
	RecipientDelivered = "delivered"
	RecipientFailed    = "failed"
	RecipientSkipped   = "skipped"
	RecipientAbandoned = "abandoned"
)

// Audiences: everyone with an account, or the administrators.
const (
	AudienceAll    = "all"
	AudienceAdmins = "admins"
)

type Announcement struct {
	ID          string     `json:"id"`
	Subject     string     `json:"subject"`
	Body        string     `json:"body"`
	LinkURL     string     `json:"link_url"`
	LinkText    string     `json:"link_text"`
	Audience    string     `json:"audience"`
	Status      string     `json:"status"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ResendOf    string     `json:"resend_of,omitempty"`
	SentBy      string     `json:"sent_by,omitempty"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	// Counts over its recipients, once it is sent.
	Resolved  int `json:"resolved"`
	Delivered int `json:"delivered"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
	Abandoned int `json:"abandoned"`
	Pending   int `json:"pending"`
}

type Recipient struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	Email       string     `json:"email,omitempty"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"`
	Attempts    int        `json:"attempts"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// ErrNotDraft is a change to an announcement that has been sent.
var ErrNotDraft = errors.New("that announcement has been sent and can't change")

const announcementCols = `a.id, a.subject, a.body, a.link_url, a.link_text, a.audience, a.status, a.created_by, a.created_at, a.updated_at, a.resend_of, a.sent_by, a.sent_at, a.completed_at,
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id),
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id AND r.status = 'delivered'),
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id AND r.status = 'failed'),
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id AND r.status = 'skipped'),
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id AND r.status = 'abandoned'),
  (SELECT COUNT(*) FROM announcement_recipients r WHERE r.announcement_id = a.id AND r.status = 'pending')`

func scanAnnouncement(row interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var created, updated, sent, done int64
	err := row.Scan(&a.ID, &a.Subject, &a.Body, &a.LinkURL, &a.LinkText, &a.Audience, &a.Status, &a.CreatedBy, &created, &updated, &a.ResendOf, &a.SentBy, &sent, &done,
		&a.Resolved, &a.Delivered, &a.Failed, &a.Skipped, &a.Abandoned, &a.Pending)
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	if sent > 0 {
		t := time.Unix(sent, 0).UTC()
		a.SentAt = &t
	}
	if done > 0 {
		t := time.Unix(done, 0).UTC()
		a.CompletedAt = &t
	}
	return a, err
}

func newAnnouncementID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) CreateAnnouncement(ctx context.Context, a Announcement) (Announcement, error) {
	a.ID = newAnnouncementID()
	now := s.now().Unix()
	if err := s.exec(ctx, `INSERT INTO announcements (id, subject, body, link_url, link_text, audience, status, created_by, created_at, updated_at, resend_of) VALUES (?, ?, ?, ?, ?, ?, 'draft', ?, ?, ?, ?)`,
		a.ID, a.Subject, a.Body, a.LinkURL, a.LinkText, a.Audience, a.CreatedBy, now, now, a.ResendOf); err != nil {
		return Announcement{}, err
	}
	return s.Announcement(ctx, a.ID)
}

func (s *Store) Announcement(ctx context.Context, id string) (Announcement, error) {
	a, err := scanAnnouncement(s.db.QueryRowContext(ctx, `SELECT `+announcementCols+` FROM announcements a WHERE a.id = ?`, id))
	return a, notFound(err)
}

// Announcements is every announcement, newest first.
func (s *Store) Announcements(ctx context.Context) ([]Announcement, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+announcementCols+` FROM announcements a ORDER BY a.updated_at DESC, a.created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAnnouncementDraft changes a draft's content; a sent one is ErrNotDraft.
func (s *Store) UpdateAnnouncementDraft(ctx context.Context, a Announcement) error {
	res, err := s.db.ExecContext(ctx, `UPDATE announcements SET subject = ?, body = ?, link_url = ?, link_text = ?, audience = ?, updated_at = ? WHERE id = ? AND status = 'draft'`,
		a.Subject, a.Body, a.LinkURL, a.LinkText, a.Audience, s.now().Unix(), a.ID)
	return draftChanged(res, err)
}

// DeleteAnnouncementDraft removes a draft; what was sent stays on record.
func (s *Store) DeleteAnnouncementDraft(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM announcements WHERE id = ? AND status = 'draft'`, id)
	return draftChanged(res, err)
}

func draftChanged(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotDraft
	}
	return nil
}

// BeginAnnouncementSend freezes a draft and its recipients in one step:
// whoever the audience is at this moment, one row each. Suspended people and
// people with no address are recorded as skipped, with the reason. A resend
// (ResendOf set) goes to the original's failed and abandoned recipients only.
func (s *Store) BeginAnnouncementSend(ctx context.Context, id, sentBy string) (Announcement, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Announcement{}, err
	}
	defer tx.Rollback()
	var audience, resendOf string
	if err := tx.QueryRowContext(ctx, `SELECT audience, resend_of FROM announcements WHERE id = ? AND status = 'draft'`, id).Scan(&audience, &resendOf); errors.Is(err, sql.ErrNoRows) {
		return Announcement{}, ErrNotDraft
	} else if err != nil {
		return Announcement{}, err
	}
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE announcements SET status = 'sending', sent_by = ?, sent_at = ?, updated_at = ? WHERE id = ?`, sentBy, now, now, id); err != nil {
		return Announcement{}, err
	}
	if resendOf != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO announcement_recipients (announcement_id, username, email, status, reason)
SELECT ?, r.username, COALESCE(u.email, r.email),
  CASE WHEN u.id IS NULL THEN 'skipped' WHEN u.status = 'suspended' THEN 'skipped' WHEN COALESCE(u.email, '') = '' THEN 'skipped' ELSE 'pending' END,
  CASE WHEN u.id IS NULL THEN 'gone' WHEN u.status = 'suspended' THEN 'suspended' WHEN COALESCE(u.email, '') = '' THEN 'no_address' ELSE '' END
FROM announcement_recipients r LEFT JOIN users u ON u.username = r.username
WHERE r.announcement_id = ? AND r.status IN ('failed', 'abandoned') ORDER BY r.id`, id, resendOf)
	} else {
		adminsOnly := 0
		if audience == AudienceAdmins {
			adminsOnly = 1
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO announcement_recipients (announcement_id, username, email, status, reason)
SELECT ?, u.username, u.email,
  CASE WHEN u.status = 'suspended' THEN 'skipped' WHEN u.email = '' THEN 'skipped' ELSE 'pending' END,
  CASE WHEN u.status = 'suspended' THEN 'suspended' WHEN u.email = '' THEN 'no_address' ELSE '' END
FROM users u WHERE u.status IN ('active', 'suspended') AND (? = 0 OR u.admin = 1) ORDER BY u.username`, id, adminsOnly)
	}
	if err != nil {
		return Announcement{}, err
	}
	if err := tx.Commit(); err != nil {
		return Announcement{}, err
	}
	return s.Announcement(ctx, id)
}

// EstimateAudience counts who an audience is right now and how many of them
// can't be reached. Nothing is frozen by counting.
func (s *Store) EstimateAudience(ctx context.Context, audience string) (total, deliverable, suspended, noAddress int, err error) {
	adminsOnly := 0
	if audience == AudienceAdmins {
		adminsOnly = 1
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*),
  COALESCE(SUM(CASE WHEN status = 'active' AND email <> '' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'suspended' THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN status = 'active' AND email = '' THEN 1 ELSE 0 END), 0)
FROM users WHERE status IN ('active', 'suspended') AND (? = 0 OR admin = 1)`, adminsOnly).Scan(&total, &deliverable, &suspended, &noAddress)
	return
}

// PendingRecipients are those of an announcement still to be sent.
func (s *Store) PendingRecipients(ctx context.Context, id string) ([]Recipient, error) {
	return s.recipients(ctx, `WHERE announcement_id = ? AND status = 'pending'`, id)
}

func (s *Store) Recipients(ctx context.Context, id string) ([]Recipient, error) {
	return s.recipients(ctx, `WHERE announcement_id = ?`, id)
}

func (s *Store) recipients(ctx context.Context, where string, args ...any) ([]Recipient, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, email, status, reason, attempts, completed_at FROM announcement_recipients `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Recipient{}
	for rows.Next() {
		var r Recipient
		var done int64
		if err := rows.Scan(&r.ID, &r.Username, &r.Email, &r.Status, &r.Reason, &r.Attempts, &done); err != nil {
			return nil, err
		}
		if done > 0 {
			t := time.Unix(done, 0).UTC()
			r.CompletedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CompleteRecipient(ctx context.Context, id int64, status, reason string, attempts int) error {
	return s.exec(ctx, `UPDATE announcement_recipients SET status = ?, reason = ?, attempts = ?, completed_at = ? WHERE id = ?`, status, reason, attempts, s.now().Unix(), id)
}

// FinishAnnouncement marks a send done once nobody is pending.
func (s *Store) FinishAnnouncement(ctx context.Context, id string) error {
	now := s.now().Unix()
	return s.exec(ctx, `UPDATE announcements SET status = 'sent', completed_at = ?, updated_at = ? WHERE id = ? AND status = 'sending'
AND NOT EXISTS (SELECT 1 FROM announcement_recipients WHERE announcement_id = ? AND status = 'pending')`, now, now, id, id)
}

// AbandonInterruptedSends is the startup sweep: a send that was under way
// when Garth stopped is finished as it stands, its pending recipients
// abandoned (never claimed delivered, and resendable).
func (s *Store) AbandonInterruptedSends(ctx context.Context) (int, error) {
	now := s.now().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE announcement_recipients SET status = 'abandoned', reason = 'interrupted', completed_at = ?
WHERE status = 'pending' AND announcement_id IN (SELECT id FROM announcements WHERE status = 'sending')`, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := s.exec(ctx, `UPDATE announcements SET status = 'sent', completed_at = ?, updated_at = ? WHERE status = 'sending'`, now, now); err != nil {
		return 0, err
	}
	return int(n), nil
}

// ResendableCount is how many of a sent announcement's recipients a resend
// would try again.
func (s *Store) ResendableCount(ctx context.Context, id string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM announcement_recipients WHERE announcement_id = ? AND status IN ('failed', 'abandoned')`, id).Scan(&n)
	return n, err
}
