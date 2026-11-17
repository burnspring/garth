package store

import (
	"context"
	"encoding/json"
	"time"
)

type AlertRule struct {
	ID           string    `json:"id"`
	Scope        string    `json:"scope"`
	Subject      string    `json:"subject,omitempty"`
	Metric       string    `json:"metric"`
	Threshold    float64   `json:"threshold"`
	Unit         string    `json:"unit"`
	Channels     []string  `json:"channels"`
	Audience     string    `json:"audience"`
	SlackChannel string    `json:"slack_channel,omitempty"`
	Enabled      bool      `json:"enabled"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"-"`
}

const ruleCols = `id, scope, subject, metric, threshold, unit, channels, audience, slack_channel, enabled, created_by, created_at`

func scanRule(sc scanner) (AlertRule, error) {
	var r AlertRule
	var ch string
	var at int64
	err := sc.Scan(&r.ID, &r.Scope, &r.Subject, &r.Metric, &r.Threshold, &r.Unit, &ch, &r.Audience, &r.SlackChannel, &r.Enabled, &r.CreatedBy, &at)
	_ = json.Unmarshal([]byte(ch), &r.Channels)
	r.Channels = nonNil(r.Channels)
	r.CreatedAt = time.Unix(at, 0)
	return r, err
}

func (s *Store) AlertRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ruleCols+` FROM alert_rules ORDER BY created_at, id`)
	return collect(rows, err, scanRule)
}

func (s *Store) AlertRule(ctx context.Context, id string) (AlertRule, error) {
	r, err := scanRule(s.db.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM alert_rules WHERE id = ?`, id))
	return r, notFound(err)
}

func (s *Store) PutAlertRule(ctx context.Context, r AlertRule) error {
	ch, _ := json.Marshal(nonNil(r.Channels))
	return s.exec(ctx, `INSERT INTO alert_rules (`+ruleCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET scope = excluded.scope, subject = excluded.subject, metric = excluded.metric, threshold = excluded.threshold,
		unit = excluded.unit, channels = excluded.channels, audience = excluded.audience, slack_channel = excluded.slack_channel, enabled = excluded.enabled`,
		r.ID, r.Scope, r.Subject, r.Metric, r.Threshold, r.Unit, string(ch), r.Audience, r.SlackChannel, r.Enabled, r.CreatedBy, s.now().Unix())
}

func (s *Store) DeleteAlertRule(ctx context.Context, id string) error {
	return s.exec(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
}

// Firing is, per rule, the subjects over the line and since when.
func (s *Store) Firing(ctx context.Context) (map[string]map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT rule_id, subject, since FROM alert_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]time.Time{}
	for rows.Next() {
		var id, subj string
		var since int64
		if err := rows.Scan(&id, &subj, &since); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]time.Time{}
		}
		out[id][subj] = time.Unix(since, 0)
	}
	return out, rows.Err()
}

func (s *Store) SetFiring(ctx context.Context, ruleID, subject string, on bool) error {
	if on {
		return s.exec(ctx, `INSERT INTO alert_state (rule_id, subject, since) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, ruleID, subject, s.now().Unix())
	}
	return s.exec(ctx, `DELETE FROM alert_state WHERE rule_id = ? AND subject = ?`, ruleID, subject)
}

// StartFiring marks a subject over a rule's line and says whether this call
// did it (false: it was already firing).
func (s *Store) StartFiring(ctx context.Context, ruleID, subject string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO alert_state (rule_id, subject, since) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, ruleID, subject, s.now().Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClearFiring forgets a rule's firing state, for every subject.
func (s *Store) ClearFiring(ctx context.Context, ruleID string) error {
	return s.exec(ctx, `DELETE FROM alert_state WHERE rule_id = ?`, ruleID)
}

type AlertEvent struct {
	ID       int64     `json:"-"`
	At       time.Time `json:"at"`
	RuleID   string    `json:"rule_id"`
	Scope    string    `json:"scope"`
	Subject  string    `json:"subject"`
	Metric   string    `json:"metric"`
	Value    float64   `json:"value"`
	LimitUSD float64   `json:"limit_usd"`
	Read     bool      `json:"read"`
	// Text and Link make a notice: a sentence for the bell and where it
	// leads, in place of a spending alert's figures.
	Text string `json:"text,omitempty"`
	Link string `json:"link,omitempty"`
}

// FireAlert records an event and delivers it in-app to these people.
func (s *Store) FireAlert(ctx context.Context, e AlertEvent, to []int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO alert_events (at, rule_id, scope, subject, metric, value, limit_usd, text, link) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.now().Unix(), e.RuleID, e.Scope, e.Subject, e.Metric, e.Value, e.LimitUSD, e.Text, e.Link)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	for _, uid := range to {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notifications (user_id, event_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, uid, id); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func scanEvent(sc scanner) (AlertEvent, error) {
	var e AlertEvent
	var at int64
	err := sc.Scan(&e.ID, &at, &e.RuleID, &e.Scope, &e.Subject, &e.Metric, &e.Value, &e.LimitUSD, &e.Read, &e.Text, &e.Link)
	e.At = time.Unix(at, 0)
	return e, err
}

// AlertEvents lists everything that fired, newest first.
func (s *Store) AlertEvents(ctx context.Context, limit int) ([]AlertEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, rule_id, scope, subject, metric, value, limit_usd, 1, text, link FROM alert_events WHERE text = '' ORDER BY at DESC, id DESC LIMIT ?`, limit)
	return collect(rows, err, scanEvent)
}

// Notifications lists what was delivered to one person.
func (s *Store) Notifications(ctx context.Context, userID int64, limit int) ([]AlertEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.at, e.rule_id, e.scope, e.subject, e.metric, e.value, e.limit_usd, n.read, e.text, e.link
		FROM notifications n JOIN alert_events e ON e.id = n.event_id WHERE n.user_id = ? ORDER BY e.at DESC, e.id DESC LIMIT ?`, userID, limit)
	return collect(rows, err, scanEvent)
}

func (s *Store) MarkNotificationsRead(ctx context.Context, userID int64) error {
	return s.exec(ctx, `UPDATE notifications SET read = 1 WHERE user_id = ?`, userID)
}

// LastFired is when each rule last fired.
func (s *Store) LastFired(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT rule_id, MAX(at) FROM alert_events GROUP BY rule_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = time.Unix(at, 0)
	}
	return out, rows.Err()
}
