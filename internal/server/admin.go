package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/store"
)

type adminUserOut struct {
	Username     string     `json:"username"`
	DisplayName  string     `json:"display_name"`
	Admin        bool       `json:"admin"`
	Status       string     `json:"status"`
	Projects     int        `json:"projects"`
	LiveSessions int        `json:"live_sessions"`
	MonthCost    float64    `json:"month_cost"`
	TodayCost    float64    `json:"today_cost"`
	RatePerHour  float64    `json:"rate_per_hour"`
	Budget       *float64   `json:"budget,omitempty"`
	DailyBudget  *float64   `json:"daily_budget,omitempty"`
	LastSeen     *time.Time `json:"last_seen,omitempty"`
}

// adminUserRows is the People table: everyone but the approval queue, which
// has its own page.
func (s *Server) adminUserRows(ctx context.Context) ([]adminUserOut, error) {
	users, err := s.store.Users(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.UserCounts(ctx)
	if err != nil {
		return nil, err
	}
	spend, err := s.spendByUser(ctx)
	if err != nil {
		return nil, err
	}
	out := []adminUserOut{}
	for _, u := range users {
		if u.Status == store.StatusPending || u.Status == store.StatusRefused {
			continue
		}
		c := counts[u.ID]
		sp := spend[u.ID]
		row := adminUserOut{
			Username: u.Username, DisplayName: u.DisplayName, Admin: u.Admin, Status: u.Status,
			Projects: c.Projects, LiveSessions: c.Live,
			MonthCost: sp.Month, TodayCost: sp.Today, RatePerHour: sp.Rate,
			Budget: u.Budget, DailyBudget: u.DailyBudget,
		}
		if !u.LastSeen.IsZero() {
			t := u.LastSeen
			row.LastSeen = &t
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) adminUsers(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.adminUserRows(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// adminPatchUser changes a person's standing: administrator, suspended,
// budgets, name. Suspending ends their sign-ins and sessions at once, so
// nothing they started keeps acting as them.
func (s *Server) adminPatchUser(w http.ResponseWriter, r *http.Request, admin store.User) {
	target, err := s.store.UserByName(r.Context(), r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such person")
		return
	}
	var p store.UserPatch
	if !decode(w, r, &p) {
		return
	}
	if target.ID == admin.ID {
		if p.Admin != nil && !*p.Admin {
			fail(w, http.StatusBadRequest, "you can't remove your own administrator role; ask another administrator")
			return
		}
		if p.Status != nil && *p.Status != store.StatusActive {
			fail(w, http.StatusBadRequest, "you can't suspend yourself")
			return
		}
	}
	for _, b := range []*float64{p.Budget, p.DailyBudget} {
		if b != nil && *b > 1e6 {
			fail(w, http.StatusBadRequest, "that budget is too large")
			return
		}
	}
	if err := s.store.PatchUser(r.Context(), target.ID, p); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// An address an administrator sets is one Garth vouches for (to Toft).
	if p.Email != nil && strings.TrimSpace(*p.Email) != "" {
		if err := s.store.SetEmailVerified(r.Context(), target.ID, true); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, admin, "user.email", target.Username, strings.TrimSpace(*p.Email))
	}
	var what []string
	if p.Admin != nil {
		if *p.Admin {
			s.audit(r, admin, "user.admin", target.Username, "made an administrator")
		} else {
			s.audit(r, admin, "user.admin", target.Username, "no longer an administrator")
		}
	}
	if p.Status != nil && *p.Status != target.Status {
		switch *p.Status {
		case store.StatusSuspended:
			n := s.endUserSessions(r.Context(), target, "the person was suspended")
			_ = s.store.RevokeLogins(r.Context(), target.ID, "")
			// Their browsers in others' sessions, too: each was let in once.
			s.dropUserClients(target.ID, "", "your account was suspended")
			s.audit(r, admin, "user.suspend", target.Username, fmt.Sprintf("%d session(s) ended", n))
		case store.StatusActive:
			s.audit(r, admin, "user.reinstate", target.Username, "")
		}
	}
	if p.Budget != nil {
		what = append(what, "monthly "+budgetText(*p.Budget))
	}
	if p.DailyBudget != nil {
		what = append(what, "daily "+budgetText(*p.DailyBudget))
	}
	if len(what) > 0 {
		s.audit(r, admin, "user.budget", target.Username, strings.Join(what, ", "))
	}
	rows, err := s.adminUserRows(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	for _, row := range rows {
		if row.Username == target.Username {
			writeJSON(w, http.StatusOK, row)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"username": target.Username})
}

func budgetText(v float64) string {
	if v < 0 {
		return "budget back to the default"
	}
	return "budget $" + strconv.FormatFloat(v, 'f', -1, 64)
}

// endUserSessions stops every session the person has, pod and all.
func (s *Server) endUserSessions(ctx context.Context, u store.User, why string) int {
	xs, err := s.store.UserLiveSessions(ctx, u.ID)
	if err != nil {
		slog.Error("ending sessions", "user", u.Username, "err", err)
		return 0
	}
	for _, x := range xs {
		s.endSession(ctx, x, store.SessionStopped, why)
	}
	return len(xs)
}

// auditKinds are the Activity page's kinds of event, as action prefixes.
var auditKinds = map[string][]string{
	"sessions": {"session."},
	"projects": {"project.", "git."},
	"sign_ins": {"user.sign_in", "user.sign_out_others"},
	"toft":     {"toft."},
	"sandbox":  {"sandbox."},
	"settings": {"settings.", "policy.", "model.", "openrouter.", "template.", "tag.", "alert.", "local_admin."},
	"people": {"user.admin", "user.approve", "user.budget", "user.email", "user.invite", "user.refuse",
		"user.reinstate", "user.suspend", "user.tags", "group."},
}

func (s *Server) adminAudit(w http.ResponseWriter, r *http.Request, u store.User) {
	v := r.URL.Query()
	q := store.AuditQuery{Actor: v.Get("actor"), Action: v.Get("action"), Target: v.Get("target"), Search: strings.TrimSpace(v.Get("q"))}
	for _, k := range strings.Split(v.Get("kind"), ",") {
		q.Actions = append(q.Actions, auditKinds[k]...)
	}
	if v.Get("automatic") == "hide" {
		q.NotActor = "garth"
	}
	if n, err := strconv.ParseInt(v.Get("before_id"), 10, 64); err == nil {
		q.BeforeID = n
	}
	if b := v.Get("since"); b != "" {
		if t, err := time.Parse(time.RFC3339, b); err == nil {
			q.Since = t
		}
	}
	if b := v.Get("before"); b != "" {
		if t, err := time.Parse(time.RFC3339, b); err == nil {
			q.Before = t
		}
	}
	// from and to are days, to inclusive.
	if d, ok := parseDay(v.Get("from")); ok {
		q.Since = d
	}
	if d, ok := parseDay(v.Get("to")); ok {
		q.Before = d.AddDate(0, 0, 1)
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		q.Limit = n
	}
	evs, err := s.store.AuditEvents(r.Context(), q)
	if err != nil {
		internal(w, err)
		return
	}
	for i := range evs {
		if evs[i].UserAgent != "" {
			evs[i].Client = auth.ClientName(evs[i].UserAgent)
		}
	}
	writeJSON(w, http.StatusOK, evs)
}

// adminDeleteUser removes a person who owns no projects of their own. Their
// live sessions end and their sign-ins stop at once.
func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request, admin store.User) {
	ctx := r.Context()
	target, err := s.store.UserByName(ctx, r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "nobody by that name")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	switch {
	case target.ID == admin.ID:
		fail(w, http.StatusBadRequest, "you can't delete yourself")
		return
	case target.Username == store.LocalAdminName:
		fail(w, http.StatusBadRequest, "the local administrator is turned off on the control plane (garth local-admin disable), not deleted")
		return
	}
	if ps, err := s.store.ProjectsOwnedBy(ctx, target.ID); err != nil {
		internal(w, err)
		return
	} else if len(ps) > 0 {
		fail(w, http.StatusConflict, fmt.Sprintf("%s owns %d project(s); delete them or transfer them to someone else first", target.Username, len(ps)))
		return
	}
	n := s.endUserSessions(ctx, target, "the person was deleted")
	_ = s.store.RevokeLogins(ctx, target.ID, "")
	s.dropUserClients(target.ID, "", "your account was deleted")
	if err := s.store.RemoveUser(ctx, target.ID, admin.ID); errors.Is(err, store.ErrOwnsProjects) {
		fail(w, http.StatusConflict, target.Username+" owns projects; delete them or transfer them first")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, admin, "user.delete", target.Username, fmt.Sprintf("%d session(s) ended", n))
	w.WriteHeader(http.StatusNoContent)
}
