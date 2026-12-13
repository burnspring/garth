package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Call is one metered model call, as the gateway saw it.
type Call struct {
	At         time.Time
	SessionID  string
	UserID     int64
	ProjectID  string
	Model      string
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	Cost       float64
	Status     int
	Ms         int64
}

// Day is the UTC day a time falls on, as the usage table keys it.
func Day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// RecordCall stores a call and marks its session active.
func (s *Store) RecordCall(ctx context.Context, c Call) error {
	if c.At.IsZero() {
		c.At = s.now()
	}
	if err := s.exec(ctx, `INSERT INTO usage (at, day, session_id, user_id, project_id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost, status, ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.At.Unix(), Day(c.At), c.SessionID, c.UserID, c.ProjectID, c.Model, c.Input, c.Output, c.CacheRead, c.CacheWrite, c.Cost, c.Status, c.Ms); err != nil {
		return err
	}
	return s.exec(ctx, `UPDATE sessions SET last_activity = ? WHERE id = ?`, c.At.Unix(), c.SessionID)
}

// UsageFilter narrows the calls summed. Zero fields don't filter. Days are
// inclusive YYYY-MM-DD (UTC); Since is a moment, for "the last hour".
type UsageFilter struct {
	UserID    int64
	ProjectID string
	Model     string
	SessionID string
	FromDay   string
	ToDay     string
	Since     time.Time
}

func (f UsageFilter) where() (string, []any) {
	w, args := []string{"1=1"}, []any{}
	if f.UserID != 0 {
		w, args = append(w, "user_id = ?"), append(args, f.UserID)
	}
	if f.ProjectID != "" {
		w, args = append(w, "project_id = ?"), append(args, f.ProjectID)
	}
	if f.Model != "" {
		w, args = append(w, "model = ?"), append(args, f.Model)
	}
	if f.SessionID != "" {
		w, args = append(w, "session_id = ?"), append(args, f.SessionID)
	}
	if f.FromDay != "" {
		w, args = append(w, "day >= ?"), append(args, f.FromDay)
	}
	if f.ToDay != "" {
		w, args = append(w, "day <= ?"), append(args, f.ToDay)
	}
	if !f.Since.IsZero() {
		w, args = append(w, "at >= ?"), append(args, f.Since.Unix())
	}
	return strings.Join(w, " AND "), args
}

// Agg is a sum of calls, keyed by whatever it was grouped by.
type Agg struct {
	Key        map[string]string
	Cost       float64
	Requests   int64
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	Sessions   int64
	LastDay    string
}

// The columns a sum may be grouped by.
var usageGroupCols = map[string]string{
	"day":     "day",
	"month":   "substr(day, 1, 7)",
	"project": "project_id",
	"model":   "model",
	"user":    "CAST(user_id AS TEXT)",
	"session": "session_id",
	"minute":  "CAST(at / 60 AS TEXT)",
}

// SumUsage sums the filtered calls, grouped by the named keys (none: one
// total). Rows come in key order.
func (s *Store) SumUsage(ctx context.Context, f UsageFilter, by ...string) ([]Agg, error) {
	sel := []string{}
	for _, b := range by {
		col, ok := usageGroupCols[b]
		if !ok {
			return nil, fmt.Errorf("usage: can't group by %q", b)
		}
		sel = append(sel, col)
	}
	where, args := f.where()
	q := `SELECT ` + strings.Join(append(sel, `COALESCE(SUM(cost), 0), COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
		COALESCE(SUM(cache_read_tokens), 0), COALESCE(SUM(cache_write_tokens), 0), COUNT(DISTINCT session_id), COALESCE(MAX(day), '')`), ", ") +
		` FROM usage WHERE ` + where
	if len(sel) > 0 {
		q += ` GROUP BY ` + strings.Join(sel, ", ") + ` ORDER BY ` + strings.Join(sel, ", ")
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	return collect(rows, err, func(sc scanner) (Agg, error) {
		keys := make([]string, len(by))
		dest := []any{}
		for i := range keys {
			dest = append(dest, &keys[i])
		}
		var a Agg
		dest = append(dest, &a.Cost, &a.Requests, &a.Input, &a.Output, &a.CacheRead, &a.CacheWrite, &a.Sessions, &a.LastDay)
		if err := sc.Scan(dest...); err != nil {
			return a, err
		}
		a.Key = map[string]string{}
		for i, b := range by {
			a.Key[b] = keys[i]
		}
		return a, nil
	})
}

// Total is SumUsage with no grouping.
func (s *Store) Total(ctx context.Context, f UsageFilter) (Agg, error) {
	rows, err := s.SumUsage(ctx, f)
	if err != nil || len(rows) == 0 {
		return Agg{}, err
	}
	return rows[0], nil
}

// UsageUsers lists the people with any call in the filter, for the people
// a project's spend is split by.
func (s *Store) UsageUsers(ctx context.Context, f UsageFilter) (map[int64]string, error) {
	where, args := f.where()
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT u.id, u.username FROM usage JOIN (SELECT id, username FROM users UNION ALL SELECT id, username FROM deleted_users) u ON u.id = usage.user_id WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}
