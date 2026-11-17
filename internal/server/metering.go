package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/bedrock"
	"github.com/burnspring/garth/internal/store"
)

// meter is the control plane's side of the model gateway: it resolves a
// session token, refuses calls the organization does not allow, and records
// what each call cost.
type meter struct{ s *Server }

// GatewayHooks is what the model gateway calls back into.
func (s *Server) GatewayHooks() bedrock.Hooks { return meter{s} }

// SetGateway installs the model gateway on the pod listener; it is built
// after the server, because it calls back into it.
func (s *Server) SetGateway(h http.Handler) { s.gateway = h }

func (m meter) Resolve(ctx context.Context, token string) (bedrock.Caller, bool) {
	x, err := m.s.store.SessionByToken(ctx, token)
	if err != nil {
		return bedrock.Caller{}, false
	}
	return bedrock.Caller{SessionID: x.ID, UserID: x.UserID, Username: x.Username, ProjectID: x.ProjectID}, true
}

func (m meter) Admit(ctx context.Context, c bedrock.Caller, model string) error {
	md, err := m.s.store.Model(ctx, model)
	if err != nil || !md.Enabled {
		return &bedrock.Refusal{Status: http.StatusForbidden, Message: fmt.Sprintf("model %s is not offered here; an administrator enables models on Admin → Models", model)}
	}
	if !m.s.mayUse(ctx, c.UserID, md) {
		return &bedrock.Refusal{Status: http.StatusForbidden, Message: fmt.Sprintf("model %s is limited to some groups; ask an administrator for it on the session's model picker", md.Label)}
	}
	if m.s.policies(ctx).OnBudgetExceeded != "block" {
		return nil
	}
	// The check and the call's slot are taken together, and a person has
	// only so many calls in flight: a burst can't all pass a check that
	// none of them has been metered against yet. The gateway gives the
	// slot back (Release) once the call is recorded.
	k := flightKey{m.s, c.UserID}
	inFlight.Lock()
	defer inFlight.Unlock()
	if why := m.s.overBudget(ctx, c.UserID, c.ProjectID); why != "" {
		return &bedrock.Refusal{Status: http.StatusTooManyRequests, Message: "budget_exceeded: " + why}
	}
	if inFlight.n[k] >= maxInFlightPerPerson {
		return &bedrock.Refusal{Status: http.StatusTooManyRequests, Message: fmt.Sprintf("too many model calls at once: with budgets enforced, a person has at most %d in flight", maxInFlightPerPerson)}
	}
	inFlight.n[k]++
	return nil
}

// maxInFlightPerPerson bounds how far a burst can overshoot a block-mode
// budget: at most this many calls past the line.
const maxInFlightPerPerson = 4

type flightKey struct {
	s    *Server
	user int64
}

// inFlight counts admitted, not yet recorded calls under block mode.
var inFlight = struct {
	sync.Mutex
	n map[flightKey]int
}{n: map[flightKey]int{}}

// Release gives back the slot Admit took, when it took one.
func (m meter) Release(c bedrock.Caller) {
	k := flightKey{m.s, c.UserID}
	inFlight.Lock()
	defer inFlight.Unlock()
	if inFlight.n[k] > 1 {
		inFlight.n[k]--
	} else {
		delete(inFlight.n, k)
	}
}

func (m meter) Record(ctx context.Context, c bedrock.Caller, call bedrock.Call) {
	md, _ := m.s.store.Model(ctx, call.Model)
	u := call.Usage
	cost := md.Cost(u.Input, u.Output, u.CacheRead, u.CacheWrite)
	if call.ReportedCost != nil {
		cost = *call.ReportedCost
	}
	err := m.s.store.RecordCall(ctx, store.Call{
		SessionID: c.SessionID, UserID: c.UserID, ProjectID: c.ProjectID, Model: call.Model,
		Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite,
		Cost: cost, Status: call.Status, Ms: call.Duration.Milliseconds(),
	})
	if err != nil {
		slog.Error("metering", "session", c.SessionID, "err", err)
	}
	if call.Status == http.StatusOK {
		_ = m.s.store.SetSessionModel(ctx, c.SessionID, call.Model)
	}
}

// budgets are the limits that apply to one person on one project. Nil is no
// limit.
type budgets struct {
	UserDay, UserMonth, ProjectDay, ProjectMonth, OrgDay, OrgMonth *float64
}

func (s *Server) budgetsFor(ctx context.Context, u store.User, p store.Project) budgets {
	pol := s.policies(ctx)
	b := budgets{UserDay: u.DailyBudget, UserMonth: u.Budget, ProjectDay: p.DailyBudget, ProjectMonth: p.MonthlyBudget, OrgDay: pol.OrgDailyBudget, OrgMonth: pol.OrgBudget}
	// A person with no budget of their own takes their groups' (the largest,
	// if several give one), then the organization's default.
	if b.UserDay == nil || b.UserMonth == nil {
		gd, gm := s.groupBudgets(ctx, u.ID)
		if b.UserDay == nil {
			b.UserDay = gd
		}
		if b.UserMonth == nil {
			b.UserMonth = gm
		}
	}
	if b.UserDay == nil {
		b.UserDay = pol.DefaultUserDailyBudget
	}
	if b.UserMonth == nil {
		b.UserMonth = pol.DefaultUserBudget
	}
	return b
}

func (s *Server) groupBudgets(ctx context.Context, userID int64) (day, month *float64) {
	gs, _ := s.store.UserGroups(ctx, userID)
	for _, g := range gs {
		if g.MemberDailyBudget != nil && (day == nil || *g.MemberDailyBudget > *day) {
			day = g.MemberDailyBudget
		}
		if g.MemberBudget != nil && (month == nil || *g.MemberBudget > *month) {
			month = g.MemberBudget
		}
	}
	return day, month
}

// userBudgets are a person's own daily and monthly limits, defaults applied.
func (s *Server) userBudgets(ctx context.Context, u store.User) (day, month *float64) {
	b := s.budgetsFor(ctx, u, store.Project{})
	return b.UserDay, b.UserMonth
}

func monthStart(t time.Time) string {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// overBudget says which limit a call by this person on this project would
// go past, or "".
func (s *Server) overBudget(ctx context.Context, userID int64, projectID string) string {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return ""
	}
	p, _ := s.store.Project(ctx, projectID)
	b := s.budgetsFor(ctx, u, p)
	now := time.Now()
	today, month := store.Day(now), monthStart(now)
	checks := []struct {
		limit *float64
		f     store.UsageFilter
		what  string
	}{
		{b.UserDay, store.UsageFilter{UserID: userID, FromDay: today}, "your daily budget"},
		{b.UserMonth, store.UsageFilter{UserID: userID, FromDay: month}, "your monthly budget"},
		{b.ProjectDay, store.UsageFilter{ProjectID: projectID, FromDay: today}, "this project's daily budget"},
		{b.ProjectMonth, store.UsageFilter{ProjectID: projectID, FromDay: month}, "this project's monthly budget"},
		{b.OrgDay, store.UsageFilter{FromDay: today}, "the organization's daily budget"},
		{b.OrgMonth, store.UsageFilter{FromDay: month}, "the organization's monthly budget"},
	}
	for _, c := range checks {
		if c.limit == nil {
			continue
		}
		t, err := s.store.Total(ctx, c.f)
		if err != nil {
			continue
		}
		if t.Cost >= *c.limit {
			return fmt.Sprintf("$%.2f spent of %s of $%.2f.", t.Cost, c.what, *c.limit)
		}
	}
	return ""
}
