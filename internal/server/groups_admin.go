package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/store"
)

// putGroupDefaults sets what a group gives its members: the model their
// sessions start on and their budgets where they have none of their own.
// An administrator's to set, since it moves money.
func (s *Server) putGroupDefaults(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	g, err := s.store.Group(ctx, r.PathValue("id"), u.ID)
	if err != nil {
		fail(w, http.StatusNotFound, "no such group")
		return
	}
	var in struct {
		DefaultModel      string   `json:"default_model"`
		MemberBudget      *float64 `json:"member_budget"`
		MemberDailyBudget *float64 `json:"member_daily_budget"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.DefaultModel != "" && !s.modelEnabled(ctx, in.DefaultModel) {
		fail(w, http.StatusBadRequest, "that model isn’t offered")
		return
	}
	for _, b := range []*float64{in.MemberBudget, in.MemberDailyBudget} {
		if b != nil && *b < 0 {
			fail(w, http.StatusBadRequest, "a budget is a positive number of dollars, or empty")
			return
		}
	}
	if err := s.store.SetGroupDefaults(ctx, g.ID, in.DefaultModel, in.MemberBudget, in.MemberDailyBudget); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "group.defaults", g.Name, strings.TrimSpace(strings.Join([]string{
		"model " + orDash(in.DefaultModel), "month " + moneyOrDash(in.MemberBudget), "day " + moneyOrDash(in.MemberDailyBudget)}, ", ")))
	g, _ = s.store.Group(ctx, g.ID, u.ID)
	writeJSON(w, http.StatusOK, g)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func moneyOrDash(v *float64) string {
	if v == nil {
		return "—"
	}
	return "$" + strconv.FormatFloat(*v, 'f', -1, 64)
}

// addGroupMembers adds people to a group in one go, from usernames or
// email addresses pasted in any order, keeping the members it has. A name
// nobody has signed in as yet is added invited; an address nobody has is
// reported, not guessed at.
func (s *Server) addGroupMembers(w http.ResponseWriter, r *http.Request, u store.User) {
	g, ok := s.managedGroup(w, r, u)
	if !ok {
		return
	}
	if g.Source == "oidc" || g.ID == store.EveryoneGroup {
		fail(w, http.StatusBadRequest, "this group’s members aren’t set here")
		return
	}
	var in struct {
		Names string `json:"names"`
	}
	if !decode(w, r, &in) {
		return
	}
	type skip struct {
		Name string `json:"name"`
		Why  string `json:"why"`
	}
	out := struct {
		Added   []string    `json:"added"`
		Skipped []skip      `json:"skipped"`
		Group   store.Group `json:"group"`
	}{Added: []string{}, Skipped: []skip{}}
	members := g.Members
	have := map[string]bool{}
	for _, m := range members {
		have[m.Username] = true
	}
	for _, raw := range strings.FieldsFunc(in.Names, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t' }) {
		name := strings.ToLower(strings.Trim(raw, "<>\"'"))
		if name == "" {
			continue
		}
		if strings.Contains(name, "@") {
			p, err := s.store.UserByEmail(r.Context(), name)
			if err != nil {
				out.Skipped = append(out.Skipped, skip{raw, "nobody has that address yet"})
				continue
			}
			name = p.Username
		}
		if !auth.ValidUsername(name) {
			out.Skipped = append(out.Skipped, skip{raw, "not a username or an address"})
			continue
		}
		if have[name] {
			out.Skipped = append(out.Skipped, skip{raw, "already a member"})
			continue
		}
		have[name] = true
		members = append(members, store.GroupMember{Username: name, Role: "member"})
		out.Added = append(out.Added, name)
	}
	if len(out.Added) > 0 {
		if err := s.store.SetGroupMembers(r.Context(), g.ID, members); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.audit(r, u, "group.members_add", g.Name, strings.Join(out.Added, ", "))
	}
	out.Group, _ = s.store.Group(r.Context(), g.ID, u.ID)
	writeJSON(w, http.StatusOK, out)
}
