package server

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// ---- spend over time: one view, three scopes ----

type spendSeries struct {
	Key          string  `json:"key"`
	Label        string  `json:"label"`
	Cost         float64 `json:"cost"`
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	Sessions     int64   `json:"sessions"`
	LastDay      string  `json:"last_day,omitempty"`
	projectOwner
}

type spendDay struct {
	Day  string             `json:"day"`
	Cost float64            `json:"cost"`
	By   map[string]float64 `json:"by"`
}

type spendMonth struct {
	Month    string   `json:"month"`
	Cost     float64  `json:"cost"`
	Requests int64    `json:"requests"`
	Budget   *float64 `json:"budget,omitempty"`
}

type option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type spendReport struct {
	From          string        `json:"from"`
	To            string        `json:"to"`
	Total         float64       `json:"total"`
	PreviousTotal float64       `json:"previous_total"`
	Series        []spendSeries `json:"series"`
	Daily         []spendDay    `json:"daily"`
	Monthly       []spendMonth  `json:"monthly"`
	Budget        *float64      `json:"budget,omitempty"`
	DailyBudget   *float64      `json:"daily_budget,omitempty"`
	Options       struct {
		Projects []option `json:"projects"`
		Models   []option `json:"models"`
	} `json:"options"`
}

// spendScope is whose spend is asked about, as a filter and its budgets.
type spendScope struct {
	base          store.UsageFilter
	budget, daily *float64
	// tags: the scope may be split by a cost-allocation tag (the
	// organization's, which only administrators see).
	tags bool
}

func parseDay(v string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", v)
	return t, err == nil
}

// labels resolves keys to names for the split: project names, model labels,
// usernames.
type labels struct {
	projects map[string]string
	// owners is each project's owner and whether it's gone, deleted ones included.
	owners map[string]store.ProjectLabel
	models map[string]string
	users  map[string]string
}

// projectOwner fills a row's owner for the project split: a person or a
// group, and whether the project was deleted.
type projectOwner struct {
	Owner        string `json:"owner,omitempty"`
	OwnerIsGroup bool   `json:"owner_is_group,omitempty"`
	Deleted      bool   `json:"deleted,omitempty"`
}

func (l labels) owner(split, key string) projectOwner {
	if split != "project" {
		return projectOwner{}
	}
	o := l.owners[key]
	return projectOwner{Owner: o.Owner, OwnerIsGroup: o.OwnerIsGroup, Deleted: o.Deleted}
}

func (s *Server) labels(ctx context.Context) labels {
	l := labels{projects: map[string]string{}, owners: map[string]store.ProjectLabel{}, models: map[string]string{}, users: map[string]string{}}
	if ps, err := s.store.ProjectLabels(ctx); err == nil {
		for id, p := range ps {
			l.projects[id] = p.Name
			l.owners[id] = p
		}
	}
	if ms, err := s.store.Models(ctx); err == nil {
		for _, m := range ms {
			l.models[m.ID] = m.Label
		}
	}
	if us, err := s.store.Users(ctx); err == nil {
		for _, u := range us {
			l.users[strconv.FormatInt(u.ID, 10)] = u.Username
		}
	}
	return l
}

func (l labels) of(split, key string) string {
	m := map[string]map[string]string{"project": l.projects, "model": l.models, "user": l.users}[split]
	if v, ok := m[key]; ok && v != "" {
		return v
	}
	if split == "project" {
		return "Deleted project"
	}
	return key
}

func (s *Server) spendReport(ctx context.Context, sc spendScope, from, to, split, project, model string) (spendReport, error) {
	r := spendReport{From: from, To: to, Series: []spendSeries{}, Daily: []spendDay{}, Monthly: []spendMonth{}, Budget: sc.budget, DailyBudget: sc.daily}
	r.Options.Projects, r.Options.Models = []option{}, []option{}
	f := sc.base
	// A narrower project only within the scope: a project's own report
	// never answers for another.
	if project != "" && f.ProjectID == "" {
		f.ProjectID = project
	}
	if model != "" {
		f.Model = model
	}
	f.FromDay, f.ToDay = from, to
	by := split
	tagKey, byTag := strings.CutPrefix(split, "tag:")
	if by == "person" || by == "group" || byTag {
		by = "user"
	}
	l := s.labels(ctx)
	// By group: a person's spend is divided equally between their groups
	// (Everyone aside), so the groups add up to the whole; no group is its own.
	share := func(userKey string) map[string]float64 {
		if byTag {
			id, _ := strconv.ParseInt(userKey, 10, 64)
			if m, err := s.store.TagShares(ctx, id, tagKey); err == nil {
				return m
			}
			return map[string]float64{store.Untagged: 1}
		}
		if split != "group" {
			k := userKey
			if split == "person" {
				k = l.of("user", userKey)
			}
			return map[string]float64{k: 1}
		}
		id, _ := strconv.ParseInt(userKey, 10, 64)
		names := []string{}
		if gs, err := s.store.UserGroups(ctx, id); err == nil {
			for _, g := range gs {
				if g.ID != store.EveryoneGroup {
					names = append(names, g.Name)
				}
			}
		}
		if len(names) == 0 {
			return map[string]float64{"No group": 1}
		}
		out := map[string]float64{}
		for _, n := range names {
			out[n] += 1 / float64(len(names))
		}
		return out
	}
	shares := map[string]map[string]float64{}
	shareOf := func(userKey string) map[string]float64 {
		if shares[userKey] == nil {
			shares[userKey] = share(userKey)
		}
		return shares[userKey]
	}

	rows, err := s.store.SumUsage(ctx, f, "day", by)
	if err != nil {
		return r, err
	}
	days := map[string]*spendDay{}
	ft, _ := parseDay(from)
	tt, _ := parseDay(to)
	for d := ft; !d.After(tt); d = d.AddDate(0, 0, 1) {
		day := &spendDay{Day: d.Format("2006-01-02"), By: map[string]float64{}}
		days[day.Day] = day
		r.Daily = append(r.Daily, *day)
	}
	for _, a := range rows {
		if d := days[a.Key["day"]]; d != nil {
			d.Cost += a.Cost
			if by == "user" {
				for k, f := range shareOf(a.Key[by]) {
					d.By[k] += a.Cost * f
				}
			} else {
				d.By[a.Key[by]] += a.Cost
			}
		}
		r.Total += a.Cost
	}
	for i := range r.Daily {
		r.Daily[i] = *days[r.Daily[i].Day]
	}

	series, err := s.store.SumUsage(ctx, f, by)
	if err != nil {
		return r, err
	}
	if by == "user" {
		agg := map[string]*spendSeries{}
		for _, a := range series {
			for k, f := range shareOf(a.Key[by]) {
				x := agg[k]
				if x == nil {
					x = &spendSeries{Key: k, Label: k}
					agg[k] = x
				}
				x.Cost += a.Cost * f
				x.Requests += int64(float64(a.Requests)*f + 0.5)
				x.InputTokens += int64(float64(a.Input+a.CacheRead+a.CacheWrite)*f + 0.5)
				x.OutputTokens += int64(float64(a.Output)*f + 0.5)
				x.Sessions += int64(float64(a.Sessions)*f + 0.5)
				if a.LastDay > x.LastDay {
					x.LastDay = a.LastDay
				}
			}
		}
		for _, x := range agg {
			r.Series = append(r.Series, *x)
		}
	} else {
		for _, a := range series {
			k := a.Key[by]
			r.Series = append(r.Series, spendSeries{Key: k, Label: l.of(by, k), Cost: a.Cost, Requests: a.Requests,
				InputTokens: a.Input + a.CacheRead + a.CacheWrite, OutputTokens: a.Output, Sessions: a.Sessions, LastDay: a.LastDay, projectOwner: l.owner(by, k)})
		}
	}
	sort.Slice(r.Series, func(i, j int) bool { return r.Series[i].Cost > r.Series[j].Cost })

	n := int(tt.Sub(ft).Hours()/24) + 1
	prev := f
	prev.FromDay, prev.ToDay = ft.AddDate(0, 0, -n).Format("2006-01-02"), ft.AddDate(0, 0, -1).Format("2006-01-02")
	if t, err := s.store.Total(ctx, prev); err == nil {
		r.PreviousTotal = t.Cost
	}

	// Twelve calendar months, whatever the range, with the same filters.
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -11, 0)
	mf := f
	mf.FromDay, mf.ToDay = first.Format("2006-01-02"), ""
	months, err := s.store.SumUsage(ctx, mf, "month")
	if err != nil {
		return r, err
	}
	byMonth := map[string]store.Agg{}
	for _, a := range months {
		byMonth[a.Key["month"]] = a
	}
	for m := first; !m.After(now); m = m.AddDate(0, 1, 0) {
		key := m.Format("2006-01")
		r.Monthly = append(r.Monthly, spendMonth{Month: key, Cost: byMonth[key].Cost, Requests: byMonth[key].Requests, Budget: sc.budget})
	}

	// Filter options: whatever has ever been spent on in this scope.
	all := sc.base
	if ps, err := s.store.SumUsage(ctx, all, "project"); err == nil {
		for _, a := range ps {
			r.Options.Projects = append(r.Options.Projects, option{a.Key["project"], l.of("project", a.Key["project"])})
		}
	}
	if ms, err := s.store.SumUsage(ctx, all, "model"); err == nil {
		for _, a := range ms {
			r.Options.Models = append(r.Options.Models, option{a.Key["model"], l.of("model", a.Key["model"])})
		}
	}
	return r, nil
}

// serveSpend answers GET …/spend?from=&to=&split=&project=&model=[&format=csv].
func (s *Server) serveSpend(w http.ResponseWriter, r *http.Request, sc spendScope) {
	q := r.URL.Query()
	now := time.Now().UTC()
	from, to := q.Get("from"), q.Get("to")
	if from == "" {
		from = monthStart(now)
	}
	if to == "" {
		to = store.Day(now)
	}
	ft, ok1 := parseDay(from)
	tt, ok2 := parseDay(to)
	if !ok1 || !ok2 || tt.Before(ft) || tt.Sub(ft) > 731*24*time.Hour {
		fail(w, http.StatusBadRequest, "from and to are YYYY-MM-DD, from no later than to, at most two years apart")
		return
	}
	split := q.Get("split")
	switch split {
	case "", "project":
		split = "project"
	case "model", "person", "group":
	default:
		key, ok := strings.CutPrefix(split, "tag:")
		if !ok {
			fail(w, http.StatusBadRequest, "split is project, model, person, group or tag:<key>")
			return
		}
		if !sc.tags || !s.costTag(r.Context(), key) {
			fail(w, http.StatusBadRequest, "split by tag needs a tag marked for cost allocation, on the organization's spend")
			return
		}
	}
	rep, err := s.spendReport(r.Context(), sc, from, to, split, q.Get("project"), q.Get("model"))
	if err != nil {
		internal(w, err)
		return
	}
	if q.Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="spend-%s-%s.csv"`, from, to))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"day", strings.TrimPrefix(split, "tag:"), "cost_usd"})
		label := map[string]string{}
		for _, x := range rep.Series {
			label[x.Key] = x.Label
		}
		for _, d := range rep.Daily {
			keys := make([]string, 0, len(d.By))
			for k := range d.By {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				_ = cw.Write([]string{d.Day, label[k], strconv.FormatFloat(d.By[k], 'f', 6, 64)})
			}
		}
		cw.Flush()
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) mySpend(w http.ResponseWriter, r *http.Request, u store.User) {
	day, month := s.userBudgets(r.Context(), u)
	s.serveSpend(w, r, spendScope{base: store.UsageFilter{UserID: u.ID}, budget: month, daily: day})
}

func (s *Server) projectSpend(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	s.serveSpend(w, r, spendScope{base: store.UsageFilter{ProjectID: p.ID}, budget: p.MonthlyBudget, daily: p.DailyBudget})
}

// orgSpend is everyone's, against the organization's monthly budget.
func (s *Server) orgSpend(w http.ResponseWriter, r *http.Request, u store.User) {
	s.serveSpend(w, r, spendScope{budget: s.policies(r.Context()).OrgBudget, tags: true})
}

// costTag says whether key is a tag marked for cost allocation.
func (s *Server) costTag(ctx context.Context, key string) bool {
	ts, err := s.store.Tags(ctx)
	if err != nil {
		return false
	}
	for _, t := range ts {
		if t.Key == key {
			return t.CostAllocation
		}
	}
	return false
}

func (s *Server) userSpend(w http.ResponseWriter, r *http.Request, admin store.User) {
	u, err := s.store.UserByName(r.Context(), r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such person")
		return
	}
	day, month := s.userBudgets(r.Context(), u)
	s.serveSpend(w, r, spendScope{base: store.UsageFilter{UserID: u.ID}, budget: month, daily: day})
}

// ---- your usage (the cards and the recent sessions) ----

type breakdown struct {
	Key          string  `json:"key"`
	Label        string  `json:"label"`
	Cost         float64 `json:"cost"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	Requests     int64   `json:"requests"`
	projectOwner
}

type usagePoint struct {
	Day  string  `json:"day"`
	Cost float64 `json:"cost"`
}

type sessionRow struct {
	SessionID    string  `json:"session_id"`
	Project      string  `json:"project"`
	ProjectID    string  `json:"project_id"`
	Username     string  `json:"username,omitempty"`
	Branch       string  `json:"branch"`
	Model        string  `json:"model"`
	Started      string  `json:"started"`
	Ended        string  `json:"ended,omitempty"`
	Error        string  `json:"error,omitempty"`
	State        string  `json:"state"`
	Cost         float64 `json:"cost"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
}

func (s *Server) breakdowns(ctx context.Context, f store.UsageFilter, by string, l labels) []breakdown {
	out := []breakdown{}
	rows, err := s.store.SumUsage(ctx, f, by)
	if err != nil {
		return out
	}
	for _, a := range rows {
		out = append(out, breakdown{Key: a.Key[by], Label: l.of(by, a.Key[by]), Cost: a.Cost, InputTokens: a.Input + a.CacheRead + a.CacheWrite, OutputTokens: a.Output, Requests: a.Requests, projectOwner: l.owner(by, a.Key[by])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cost > out[j].Cost })
	return out
}

func (s *Server) dailyPoints(ctx context.Context, f store.UsageFilter, from, to time.Time) []usagePoint {
	f.FromDay, f.ToDay = store.Day(from), store.Day(to)
	rows, _ := s.store.SumUsage(ctx, f, "day")
	cost := map[string]float64{}
	for _, a := range rows {
		cost[a.Key["day"]] = a.Cost
	}
	out := []usagePoint{}
	for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.AddDate(0, 0, 1) {
		out = append(out, usagePoint{Day: store.Day(d), Cost: cost[store.Day(d)]})
	}
	return out
}

// sessionRows are recent sessions with what each cost.
func (s *Server) sessionRows(ctx context.Context, xs []store.Session, l labels, withUser bool) []sessionRow {
	out := []sessionRow{}
	for _, x := range xs {
		t, _ := s.store.Total(ctx, store.UsageFilter{SessionID: x.ID})
		row := sessionRow{SessionID: x.ID, ProjectID: x.ProjectID, Project: l.of("project", x.ProjectID), Branch: x.Branch, Error: x.Error, Model: x.Model,
			Started: x.CreatedAt.UTC().Format(time.RFC3339), State: x.State, Cost: t.Cost, InputTokens: t.Input + t.CacheRead + t.CacheWrite, OutputTokens: t.Output}
		if x.EndedAt != nil {
			row.Ended = x.EndedAt.UTC().Format(time.RFC3339)
		}
		if withUser {
			row.Username = x.Username
		}
		out = append(out, row)
	}
	return out
}

// mySessions is the Sessions page: the person's sessions that are still
// going (running, starting, paused), and the last ones that ended.
func (s *Server) mySessions(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	l := s.labels(ctx)
	live, err := s.store.UserLiveSessions(ctx, u.ID)
	if err != nil {
		internal(w, err)
		return
	}
	all, err := s.store.UserSessions(ctx, u.ID, 50)
	if err != nil {
		internal(w, err)
		return
	}
	var ended []store.Session
	for _, x := range all {
		if (x.State == store.SessionStopped || x.State == store.SessionFailed) && len(ended) < 20 {
			ended = append(ended, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active": s.sessionRows(ctx, live, l, false),
		"ended":  s.sessionRows(ctx, ended, l, false),
	})
}

func (s *Server) myUsage(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	now := time.Now().UTC()
	l := s.labels(ctx)
	me := store.UsageFilter{UserID: u.ID}
	today, _ := s.store.Total(ctx, store.UsageFilter{UserID: u.ID, FromDay: store.Day(now)})
	monthF := store.UsageFilter{UserID: u.ID, FromDay: monthStart(now)}
	month, _ := s.store.Total(ctx, monthF)
	hour, _ := s.store.Total(ctx, store.UsageFilter{UserID: u.ID, Since: now.Add(-time.Hour)})
	day, mon := s.userBudgets(ctx, u)
	live, _ := s.store.UserLiveSessions(ctx, u.ID)
	nLive := 0
	for _, x := range live {
		if x.State == store.SessionRunning || x.State == store.SessionStarting {
			nLive++
		}
	}
	recent, _ := s.store.UserSessions(ctx, u.ID, 10)
	first, _ := parseDay(monthStart(now))
	writeJSON(w, http.StatusOK, map[string]any{
		"currency": "USD", "today": today.Cost, "month": month.Cost, "budget": mon, "daily_budget": day,
		"live_sessions": nLive, "rate_per_hour": hour.Cost,
		"daily":      s.dailyPoints(ctx, me, first, now),
		"by_project": s.breakdowns(ctx, monthF, "project", l),
		"by_model":   s.breakdowns(ctx, monthF, "model", l),
		"recent":     s.sessionRows(ctx, recent, l, false),
	})
}

// spendByUser is each person's spend this month, today and over the last hour.
func (s *Server) spendByUser(ctx context.Context) (map[int64]userSpend, error) {
	now := time.Now().UTC()
	out := map[int64]userSpend{}
	add := func(f store.UsageFilter, set func(*userSpend, float64)) error {
		rows, err := s.store.SumUsage(ctx, f, "user")
		if err != nil {
			return err
		}
		for _, a := range rows {
			id, _ := strconv.ParseInt(a.Key["user"], 10, 64)
			v := out[id]
			set(&v, a.Cost)
			out[id] = v
		}
		return nil
	}
	if err := add(store.UsageFilter{FromDay: monthStart(now)}, func(v *userSpend, c float64) { v.Month = c }); err != nil {
		return nil, err
	}
	if err := add(store.UsageFilter{FromDay: store.Day(now)}, func(v *userSpend, c float64) { v.Today = c }); err != nil {
		return nil, err
	}
	if err := add(store.UsageFilter{Since: now.Add(-time.Hour)}, func(v *userSpend, c float64) { v.Rate = c }); err != nil {
		return nil, err
	}
	return out, nil
}

type userSpend struct{ Month, Today, Rate float64 }

// ---- the administrator's overview ----

// PoolStatus is optional on a Sandbox: how many warm pods it keeps and how
// many are ready.
type PoolStatus interface {
	Pool(ctx context.Context) (replicas, ready int, err error)
}

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	now := time.Now().UTC()
	today, _ := s.store.Total(ctx, store.UsageFilter{FromDay: store.Day(now)})
	month, _ := s.store.Total(ctx, store.UsageFilter{FromDay: monthStart(now)})
	hourF := store.UsageFilter{Since: now.Add(-time.Hour)}
	hour, _ := s.store.Total(ctx, hourF)
	live, _ := s.store.LiveSessions(ctx)
	nLive := 0
	for _, x := range live {
		if x.State == store.SessionRunning {
			nLive++
		}
	}
	warm := 0
	if ps, ok := s.sandbox.(PoolStatus); ok {
		_, warm, _ = ps.Pool(ctx)
	}
	active, _ := s.store.ActiveUsersSince(ctx, now.Truncate(24*time.Hour))
	pol := s.policies(ctx)

	mins, _ := s.store.SumUsage(ctx, hourF, "minute")
	perMin := map[string]float64{}
	for _, a := range mins {
		perMin[a.Key["minute"]] = a.Cost
	}
	type minute struct {
		T    string  `json:"t"`
		Cost float64 `json:"cost"`
	}
	perMinute := []minute{}
	for i := 59; i >= 0; i-- {
		t := now.Add(-time.Duration(i) * time.Minute).Truncate(time.Minute)
		perMinute = append(perMinute, minute{T: t.Format(time.RFC3339), Cost: perMin[strconv.FormatInt(t.Unix()/60, 10)]})
	}

	spend, _ := s.spendByUser(ctx)
	l := s.labels(ctx)
	type top struct {
		Username    string  `json:"username"`
		Today       float64 `json:"today"`
		RatePerHour float64 `json:"rate_per_hour"`
	}
	tops := []top{}
	for id, sp := range spend {
		if sp.Today > 0 {
			tops = append(tops, top{l.of("user", strconv.FormatInt(id, 10)), sp.Today, sp.Rate})
		}
	}
	sort.Slice(tops, func(i, j int) bool { return tops[i].Today > tops[j].Today })
	if len(tops) > 5 {
		tops = tops[:5]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today": today.Cost, "month": month.Cost, "rate_per_hour": hour.Cost,
		"live_sessions": nLive, "warm_pods": warm, "users_active_today": active,
		"org_budget": pol.OrgBudget, "org_daily_budget": pol.OrgDailyBudget,
		"per_minute": perMinute, "top_users": tops,
		"daily": s.dailyPoints(ctx, store.UsageFilter{}, now.AddDate(0, 0, -29), now),
	})
}

// ---- one person, for administrators ----

func (s *Server) adminUser(w http.ResponseWriter, r *http.Request, admin store.User) {
	ctx := r.Context()
	u, err := s.store.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such person")
		return
	}
	now := time.Now().UTC()
	l := s.labels(ctx)
	me := store.UsageFilter{UserID: u.ID}
	today, _ := s.store.Total(ctx, store.UsageFilter{UserID: u.ID, FromDay: store.Day(now)})
	monthF := store.UsageFilter{UserID: u.ID, FromDay: monthStart(now)}
	month, _ := s.store.Total(ctx, monthF)
	d30 := store.UsageFilter{UserID: u.ID, FromDay: store.Day(now.AddDate(0, 0, -29))}
	t30, _ := s.store.Total(ctx, d30)
	day, mon := s.userBudgets(ctx, u)

	type proj struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		Role      string  `json:"role"`
		Via       string  `json:"via,omitempty"`
		MonthCost float64 `json:"month_cost"`
	}
	projects := []proj{}
	ps, _ := s.store.ProjectsFor(ctx, u.ID)
	reach, _ := s.store.ReachFor(ctx, u.ID)
	pc := map[string]float64{}
	if rows, err := s.store.SumUsage(ctx, monthF, "project"); err == nil {
		for _, a := range rows {
			pc[a.Key["project"]] = a.Cost
		}
	}
	for _, p := range ps {
		role, via := p.Role, ""
		if v := reach[p.ID].Via; v.Kind == "group" {
			via = v.Group
			if p.OwnerGroupID == v.GroupID {
				role = "group"
			}
		}
		projects = append(projects, proj{p.ID, p.Name, role, via, pc[p.ID]})
	}
	groups, _ := s.store.UserGroups(ctx, u.ID)
	type grp struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Role string `json:"role"`
	}
	gs := []grp{}
	for _, g := range groups {
		gs = append(gs, grp{g.ID, g.Name, g.MyRole})
	}
	n30, _ := s.store.CountUserSessionsSince(ctx, u.ID, now.AddDate(0, 0, -30))
	recent, _ := s.store.UserSessions(ctx, u.ID, 10)
	tags, _ := s.store.UserTags(ctx, u.ID)
	var lastSeen *time.Time
	if !u.LastSeen.IsZero() {
		lastSeen = &u.LastSeen
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username": u.Username, "display_name": u.DisplayName, "email": u.Email, "email_verified": u.EmailVerified, "admin": u.Admin, "status": u.Status,
		"joined": u.CreatedAt, "last_seen": lastSeen, "budget": mon, "daily_budget": day,
		"month_cost": month.Cost, "today_cost": today.Cost, "sessions_30d": n30,
		"tokens_30d": t30.Input + t30.Output + t30.CacheRead + t30.CacheWrite,
		"daily":      s.dailyPoints(ctx, me, now.AddDate(0, 0, -29), now),
		"by_model":   s.breakdowns(ctx, monthF, "model", l),
		"projects":   projects, "groups": gs, "tags": tags,
		"recent": s.sessionRows(ctx, recent, l, true),
	})
}
