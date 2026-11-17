package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// GetSetting reads one organization-wide setting into v. A setting never
// written leaves v as it was, so callers pass their defaults in.
func (s *Store) GetSetting(ctx context.Context, key string, v any) error {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), v)
}

func (s *Store) PutSetting(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b))
}

// DeleteSetting removes a setting; one that isn't there is no error.
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	return s.exec(ctx, `DELETE FROM settings WHERE key = ?`, key)
}

// ---- the audit log ----

type AuditEvent struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Detail string    `json:"detail,omitempty"`
	// IP and UserAgent are the request behind the event; empty for what
	// Garth did on its own.
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	// Client is UserAgent as a person would name it ("Chrome on macOS").
	Client string `json:"client,omitempty"`
}

func (s *Store) Audit(ctx context.Context, actor, action, target, detail string) error {
	return s.AuditRequest(ctx, actor, action, target, detail, "", "")
}

// AuditRequest is Audit with the address and browser of the request behind it.
func (s *Store) AuditRequest(ctx context.Context, actor, action, target, detail, ip, userAgent string) error {
	return s.exec(ctx, `INSERT INTO audit (at, actor, action, target, detail, ip, user_agent) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.now().Unix(), actor, action, target, detail, ip, userAgent)
}

type AuditQuery struct {
	Actor  string
	Action string // a prefix: "session." matches every session event
	// Actions are prefixes too, any of which matches (a kind of event).
	Actions []string
	// NotActor leaves one actor out ("garth": what Garth did on its own).
	NotActor string
	Target   string // what it was done to, as written (a project's name)
	// Search matches any part of the actor, action, target or detail.
	Search string
	Since  time.Time
	Before time.Time
	// BeforeID continues a listing: events older than this one.
	BeforeID int64
	Limit    int
}

func (s *Store) AuditEvents(ctx context.Context, q AuditQuery) ([]AuditEvent, error) {
	where := []string{"1=1"}
	args := []any{}
	if q.Actor != "" {
		where = append(where, "actor = ?")
		args = append(args, q.Actor)
	}
	if q.Action != "" {
		where = append(where, "action LIKE ? ESCAPE '\\'")
		args = append(args, strings.NewReplacer("%", `\%`, "_", `\_`).Replace(q.Action)+"%")
	}
	like := func(s string) string { return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s) }
	if len(q.Actions) > 0 {
		var or []string
		for _, a := range q.Actions {
			or = append(or, "action LIKE ? ESCAPE '\\'")
			args = append(args, like(a)+"%")
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	if q.NotActor != "" {
		where = append(where, "actor <> ?")
		args = append(args, q.NotActor)
	}
	if q.Target != "" {
		where = append(where, "target = ? COLLATE NOCASE")
		args = append(args, q.Target)
	}
	if q.Search != "" {
		where = append(where, "(actor || ' ' || action || ' ' || target || ' ' || detail) LIKE ? ESCAPE '\\'")
		args = append(args, "%"+like(q.Search)+"%")
	}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, q.BeforeID)
	}
	if !q.Since.IsZero() {
		where = append(where, "at >= ?")
		args = append(args, q.Since.Unix())
	}
	if !q.Before.IsZero() {
		where = append(where, "at < ?")
		args = append(args, q.Before.Unix())
	}
	if q.Limit <= 0 {
		q.Limit = 200
	}
	if q.Limit > 5000 {
		q.Limit = 5000
	}
	args = append(args, q.Limit)
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, actor, action, target, detail, ip, user_agent FROM audit WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	return collect(rows, err, func(sc scanner) (AuditEvent, error) {
		var e AuditEvent
		var at int64
		err := sc.Scan(&e.ID, &at, &e.Actor, &e.Action, &e.Target, &e.Detail, &e.IP, &e.UserAgent)
		e.At = time.Unix(at, 0)
		return e, err
	})
}
