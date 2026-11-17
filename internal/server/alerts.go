package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// A spending alert watches one figure — this month's spend, today's, the
// last hour's, or one session's — for the organization, every person, one
// person, one project, or yourself, and fires once when it crosses the line.
// It fires again only after the figure has dropped back under (a new day,
// a new month).

// subjectFigure is one thing a rule watches and where its figure stands.
type subjectFigure struct {
	key    string // username, project id, or "org"
	label  string
	value  float64
	budget *float64 // for a rule in percent of a budget
	userID int64    // the person, when the subject is one
}

func (s *Server) figure(ctx context.Context, metric string, base store.UsageFilter) float64 {
	now := time.Now().UTC()
	f := base
	switch metric {
	case "month":
		f.FromDay = monthStart(now)
	case "day":
		f.FromDay = store.Day(now)
	case "rate":
		f.Since = now.Add(-time.Hour)
	case "session":
		live, _ := s.store.LiveSessions(ctx)
		best := 0.0
		for _, x := range live {
			if (base.UserID != 0 && x.UserID != base.UserID) || (base.ProjectID != "" && x.ProjectID != base.ProjectID) {
				continue
			}
			t, _ := s.store.Total(ctx, store.UsageFilter{SessionID: x.ID})
			best = max(best, t.Cost)
		}
		return best
	}
	t, _ := s.store.Total(ctx, f)
	return t.Cost
}

func pickBudget(metric string, day, month *float64) *float64 {
	switch metric {
	case "day":
		return day
	case "month":
		return month
	}
	return nil
}

// subjects lists what a rule watches, with their figures now.
func (s *Server) subjects(ctx context.Context, r store.AlertRule) []subjectFigure {
	pol := s.policies(ctx)
	person := func(u store.User) subjectFigure {
		day, month := s.userBudgets(ctx, u)
		return subjectFigure{key: u.Username, label: firstNonEmpty(u.DisplayName, u.Username), value: s.figure(ctx, r.Metric, store.UsageFilter{UserID: u.ID}),
			budget: pickBudget(r.Metric, day, month), userID: u.ID}
	}
	switch r.Scope {
	case "org":
		return []subjectFigure{{key: "org", label: "Organization", value: s.figure(ctx, r.Metric, store.UsageFilter{}), budget: pickBudget(r.Metric, pol.OrgDailyBudget, pol.OrgBudget)}}
	case "each_user":
		us, _ := s.store.Users(ctx)
		var out []subjectFigure
		for _, u := range us {
			if u.Status == store.StatusActive {
				out = append(out, person(u))
			}
		}
		return out
	case "user", "self":
		u, err := s.store.UserByName(ctx, r.Subject)
		if err != nil {
			return nil
		}
		return []subjectFigure{person(u)}
	case "project":
		p, err := s.store.Project(ctx, r.Subject)
		if err != nil {
			return nil
		}
		return []subjectFigure{{key: p.ID, label: p.Name, value: s.figure(ctx, r.Metric, store.UsageFilter{ProjectID: p.ID}), budget: pickBudget(r.Metric, p.DailyBudget, p.MonthlyBudget)}}
	}
	return nil
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func limitOf(r store.AlertRule, f subjectFigure) float64 {
	if r.Unit == "budget_pct" {
		if f.budget == nil {
			return 0
		}
		return *f.budget * r.Threshold / 100
	}
	return r.Threshold
}

type alertRuleOut struct {
	store.AlertRule
	SubjectLabel string     `json:"subject_label,omitempty"`
	Firing       bool       `json:"firing"`
	Current      float64    `json:"current"`
	LimitUSD     float64    `json:"limit_usd"`
	LastFired    *time.Time `json:"last_fired,omitempty"`
}

func (s *Server) ruleOut(ctx context.Context, r store.AlertRule, firing map[string]map[string]time.Time, last map[string]time.Time) alertRuleOut {
	o := alertRuleOut{AlertRule: r, Firing: r.Enabled && len(firing[r.ID]) > 0}
	for _, f := range s.subjects(ctx, r) {
		if f.value >= o.Current {
			o.Current, o.LimitUSD = f.value, limitOf(r, f)
		}
		if r.Scope == "user" || r.Scope == "project" {
			o.SubjectLabel = f.label
		}
	}
	if o.LimitUSD == 0 {
		o.LimitUSD = r.Threshold
		if r.Unit == "budget_pct" {
			o.LimitUSD = 0
		}
	}
	if t, ok := last[r.ID]; ok {
		o.LastFired = &t
	}
	return o
}

func (s *Server) ruleRows(ctx context.Context, keep func(store.AlertRule) bool) ([]alertRuleOut, error) {
	rules, err := s.store.AlertRules(ctx)
	if err != nil {
		return nil, err
	}
	firing, _ := s.store.Firing(ctx)
	last, _ := s.store.LastFired(ctx)
	out := []alertRuleOut{}
	for _, r := range rules {
		if keep(r) {
			out = append(out, s.ruleOut(ctx, r, firing, last))
		}
	}
	return out, nil
}

// alertEval serializes evaluations: the reaper's tick and a saved rule can
// run one at once, and each would otherwise see "not firing" and fire.
var alertEval sync.Mutex

// EvaluateAlerts checks every enabled rule and fires what crossed its line.
func (s *Server) EvaluateAlerts(ctx context.Context) {
	alertEval.Lock()
	defer alertEval.Unlock()
	rules, err := s.store.AlertRules(ctx)
	if err != nil {
		slog.Error("alerts", "err", err)
		return
	}
	firing, _ := s.store.Firing(ctx)
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		for _, f := range s.subjects(ctx, r) {
			limit := limitOf(r, f)
			over := limit > 0 && f.value >= limit
			_, was := firing[r.ID][f.key]
			switch {
			case over && !was:
				// Claim the firing first, so it fires once; give it back
				// when nothing was recorded, so the next look retries.
				if won, err := s.store.StartFiring(ctx, r.ID, f.key); err != nil || !won {
					continue
				}
				if !s.fire(ctx, r, f, limit) {
					_ = s.store.SetFiring(ctx, r.ID, f.key, false)
				}
			case !over && was:
				_ = s.store.SetFiring(ctx, r.ID, f.key, false)
			}
		}
	}
}

var metricWords = map[string]string{"month": "this month", "day": "today", "rate": "in the last hour", "session": "in one session"}

// fire records the event and delivers it on the rule's channels. It says
// whether the event was recorded.
func (s *Server) fire(ctx context.Context, r store.AlertRule, f subjectFigure, limit float64) bool {
	var to []store.User
	if r.Audience == "admins" || r.Audience == "both" {
		admins, _ := s.store.Admins(ctx)
		to = append(to, admins...)
	}
	if (r.Audience == "person" || r.Audience == "both") && f.userID != 0 {
		if u, err := s.store.UserByID(ctx, f.userID); err == nil && !slices.ContainsFunc(to, func(x store.User) bool { return x.ID == u.ID }) {
			to = append(to, u)
		}
	}
	n := s.notifySettings(ctx)
	slackTo := firstNonEmpty(r.SlackChannel, n.Slack.DefaultChannel)
	email := slices.Contains(r.Channels, "email") && n.Email.Enabled && n.Email.Host != ""
	slack := slices.Contains(r.Channels, "slack") && n.Slack.Enabled && n.Slack.TokenSet && slackTo != ""
	// A channel that is off or not set up doesn't swallow the alert: it is
	// delivered in the app instead.
	inApp := slices.Contains(r.Channels, "in_app") ||
		(slices.Contains(r.Channels, "email") && !email) || (slices.Contains(r.Channels, "slack") && !slack)
	ids := []int64{}
	if inApp {
		for _, u := range to {
			ids = append(ids, u.ID)
		}
	}
	if _, err := s.store.FireAlert(ctx, store.AlertEvent{RuleID: r.ID, Scope: r.Scope, Subject: f.key, Metric: r.Metric, Value: f.value, LimitUSD: limit}, ids); err != nil {
		slog.Error("alert", "rule", r.ID, "err", err)
		return false
	}
	who := f.label
	if r.Scope == "self" {
		who = "You"
	}
	text := fmt.Sprintf("%s spent $%.2f %s, past the alert at $%.2f.", who, f.value, metricWords[r.Metric], limit)
	if email {
		subject := s.installName(ctx) + " spending alert"
		sent := map[string]bool{}
		// Someone who asked not to be emailed about their own spend isn't,
		// even as an administrator.
		if f.userID != 0 {
			if u, err := s.store.UserByID(ctx, f.userID); err == nil && !u.NotifyBudget && u.Email != "" {
				sent[strings.ToLower(u.Email)] = true
			}
		}
		// The administrators' share goes where administrator mail goes: a
		// group address when one is set.
		if r.Audience == "admins" || r.Audience == "both" {
			for _, a := range s.adminEmails(ctx) {
				if !sent[strings.ToLower(a)] {
					sent[strings.ToLower(a)] = true
					s.emailAsync(ctx, a, subject, text)
				}
			}
		}
		if (r.Audience == "person" || r.Audience == "both") && f.userID != 0 {
			if u, err := s.store.UserByID(ctx, f.userID); err == nil && u.NotifyBudget && u.Email != "" && !sent[strings.ToLower(u.Email)] {
				s.emailAsync(ctx, u.Email, subject, text)
			}
		}
	}
	if slack {
		go func() {
			if _, err := s.postSlack(context.Background(), slackTo, ":warning: "+text); err != nil {
				slog.Warn("slack alert", "rule", r.ID, "err", err)
			}
		}()
	}
	_ = s.store.Audit(ctx, "garth", "alert.fire", f.label, text)
	return true
}

// ---- endpoints ----

func (s *Server) adminAlerts(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.ruleRows(r.Context(), func(x store.AlertRule) bool { return x.Scope != "self" })
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) myAlerts(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.ruleRows(r.Context(), func(x store.AlertRule) bool { return x.Scope == "self" && x.Subject == u.Username })
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// mayChange says whether u may create or change rule r: a person their own
// (scope self), an administrator any other.
func mayChange(u store.User, r store.AlertRule) bool {
	if r.Scope == "self" {
		return r.Subject == u.Username
	}
	return u.Admin
}

func (s *Server) saveAlert(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	var in, cur store.AlertRule
	raw := map[string]any{}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if id != "" {
		var err error
		cur, err = s.store.AlertRule(ctx, id)
		if err != nil {
			fail(w, http.StatusNotFound, "no such alert")
			return
		}
		if !mayChange(u, cur) {
			fail(w, http.StatusForbidden, "that alert isn't yours to change")
			return
		}
		// An edit changes what it names and keeps the rest ({id, enabled}
		// is the on/off switch).
		in = cur
	}
	if !unmarshalBoth(w, body, &in, &raw) {
		return
	}
	if id != "" {
		in.ID, in.CreatedBy = cur.ID, cur.CreatedBy
	} else {
		if _, set := raw["enabled"]; !set {
			in.Enabled = true // a new rule is on unless it says otherwise
		}
		in.ID, in.CreatedBy = "a"+randomID(4), u.Username
	}
	if in.Scope == "self" {
		in.Subject, in.Audience = u.Username, "person"
	}
	if err := s.validRule(ctx, in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if !mayChange(u, in) {
		fail(w, http.StatusForbidden, "only administrators set alerts on others' spending")
		return
	}
	if err := s.store.PutAlertRule(ctx, in); err != nil {
		internal(w, err)
		return
	}
	// A rule that now watches something else starts afresh: its old
	// firing state is for a line or subjects it no longer has.
	if id != "" && (in.Scope != cur.Scope || in.Subject != cur.Subject || in.Metric != cur.Metric || in.Unit != cur.Unit || in.Threshold != cur.Threshold) {
		_ = s.store.ClearFiring(ctx, in.ID)
	}
	if in.Scope != "self" {
		s.audit(r, u, "alert.save", in.Scope+" "+in.Subject, fmt.Sprintf("%s ≥ %v %s", in.Metric, in.Threshold, in.Unit))
	}
	// A changed line may already be crossed.
	s.EvaluateAlerts(ctx)
	firing, _ := s.store.Firing(ctx)
	last, _ := s.store.LastFired(ctx)
	writeJSON(w, http.StatusOK, s.ruleOut(ctx, in, firing, last))
}

func (s *Server) validRule(ctx context.Context, r store.AlertRule) error {
	switch {
	case !slices.Contains([]string{"org", "each_user", "user", "project", "self"}, r.Scope):
		return errors.New("scope is org, each_user, user, project or self")
	case !slices.Contains([]string{"month", "day", "rate", "session"}, r.Metric):
		return errors.New("metric is month, day, rate or session")
	case r.Unit != "usd" && r.Unit != "budget_pct":
		return errors.New("unit is usd or budget_pct")
	case r.Unit == "budget_pct" && (r.Metric == "rate" || r.Metric == "session"):
		return errors.New("a rate or a session has no budget; give the line in dollars")
	case r.Unit == "budget_pct" && r.Scope == "project" && r.Subject != "" && func() bool {
		p, err := s.store.Project(ctx, r.Subject)
		return err != nil || (r.Metric == "month" && p.MonthlyBudget == nil) || (r.Metric == "day" && p.DailyBudget == nil)
	}():
		return errors.New("that project has no budget for this period; give the line in dollars")
	case r.Unit == "budget_pct" && r.Scope != "project" && !s.anyBudget(ctx, r):
		return errors.New("there is no budget for this period to take a percent of; give the line in dollars")
	case r.Threshold <= 0 || (r.Unit == "budget_pct" && r.Threshold > 1000):
		return errors.New("the line is a positive number")
	case !slices.Contains([]string{"admins", "person", "both"}, r.Audience):
		return errors.New("audience is admins, person or both")
	case (r.Scope == "org" || r.Scope == "project") && r.Audience != "admins":
		return errors.New("an organization or project alert goes to administrators")
	}
	for _, c := range r.Channels {
		if !slices.Contains([]string{"in_app", "email", "slack"}, c) {
			return fmt.Errorf("unknown channel %q", c)
		}
	}
	if len(r.Channels) == 0 {
		return errors.New("an alert goes somewhere: in the app, by email or to Slack")
	}
	if r.Scope == "user" {
		if _, err := s.store.UserByName(ctx, r.Subject); err != nil {
			return fmt.Errorf("nobody is called %q", r.Subject)
		}
	}
	if r.Scope == "project" {
		if _, err := s.store.Project(ctx, r.Subject); err != nil {
			return errors.New("no such project")
		}
	}
	return nil
}

// anyBudget says whether some subject of a percent-of-budget rule has a
// budget for its period; without one the rule could never fire.
func (s *Server) anyBudget(ctx context.Context, r store.AlertRule) bool {
	for _, f := range s.subjects(ctx, r) {
		if f.budget != nil && *f.budget > 0 {
			return true
		}
	}
	return false
}

func (s *Server) deleteAlert(w http.ResponseWriter, r *http.Request, u store.User) {
	cur, err := s.store.AlertRule(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such alert")
		return
	}
	if !mayChange(u, cur) {
		fail(w, http.StatusForbidden, "that alert isn't yours to remove")
		return
	}
	if err := s.store.DeleteAlertRule(r.Context(), cur.ID); err != nil {
		internal(w, err)
		return
	}
	if cur.Scope != "self" {
		s.audit(r, u, "alert.remove", cur.Scope+" "+cur.Subject, cur.Metric)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) alertEvents(w http.ResponseWriter, r *http.Request, u store.User) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 1000 {
		n = 200
	}
	evs, err := s.store.AlertEvents(r.Context(), n)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.eventRows(r.Context(), evs))
}

// eventRows labels subjects: a username stays, a project id becomes its name.
func (s *Server) eventRows(ctx context.Context, evs []store.AlertEvent) []map[string]any {
	l := s.labels(ctx)
	out := []map[string]any{}
	for _, e := range evs {
		subj := e.Subject
		switch {
		case e.Scope == "project":
			subj = l.of("project", e.Subject)
		case e.Subject == "org":
			subj = "Organization"
		}
		row := map[string]any{"id": strconv.FormatInt(e.ID, 10), "at": e.At, "rule_id": e.RuleID, "scope": e.Scope, "subject": subj,
			"metric": e.Metric, "value": e.Value, "limit_usd": e.LimitUSD, "read": e.Read}
		if e.Text != "" {
			row["text"], row["link"] = e.Text, e.Link
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) myNotifications(w http.ResponseWriter, r *http.Request, u store.User) {
	evs, err := s.store.Notifications(r.Context(), u.ID, 100)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.eventRows(r.Context(), evs))
}

func (s *Server) readNotifications(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := s.store.MarkNotificationsRead(r.Context(), u.ID); err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
