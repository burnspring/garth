package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// project loads the project in the path for the caller. Administrators can
// reach any project; one who has no role of their own reads it as a viewer
// and manages it as an administrator (which the audit log records).
func (s *Server) project(w http.ResponseWriter, r *http.Request, u store.User) (store.Project, bool) {
	p, err := s.store.ProjectFor(r.Context(), r.PathValue("id"), u.ID)
	if errors.Is(err, store.ErrNotFound) && u.Admin {
		p, err = s.store.Project(r.Context(), r.PathValue("id"))
		p.Role = store.RoleViewer
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such project")
		return p, false
	}
	if err != nil {
		internal(w, err)
		return p, false
	}
	return p, true
}

// canManage is who changes access, settings, ownership: the owner (a
// manager of an owning group) or an administrator.
func canManage(p store.Project, u store.User) bool { return p.Role == store.RoleOwner || u.Admin }

// managed is project + canManage, answering the refusal itself.
func (s *Server) managed(w http.ResponseWriter, r *http.Request, u store.User) (store.Project, bool) {
	p, ok := s.project(w, r, u)
	if !ok {
		return p, false
	}
	if !canManage(p, u) {
		fail(w, http.StatusForbidden, "only the project's owner can change that")
		return p, false
	}
	return p, true
}

type projectOut struct {
	store.Project
	Via        store.Via  `json:"via"`
	LastOpened *time.Time `json:"last_opened,omitempty"`
	Favorite   bool       `json:"favorite"`
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request, u store.User) {
	ps, err := s.store.ProjectsFor(r.Context(), u.ID)
	if err != nil {
		internal(w, err)
		return
	}
	reach, err := s.store.ReachFor(r.Context(), u.ID)
	if err != nil {
		internal(w, err)
		return
	}
	out := make([]projectOut, len(ps))
	for i, p := range ps {
		rc := reach[p.ID]
		if rc.Via.Kind == "" {
			rc.Via = store.Via{Kind: "direct", SharedBy: p.Owner}
		}
		out[i] = projectOut{p, rc.Via, rc.LastOpened, rc.Favorite}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	_ = s.store.TouchProject(r.Context(), u.ID, p.ID)
	members, _ := s.store.Members(r.Context(), p.ID)
	sessions, _ := s.store.Sessions(r.Context(), p.ID)
	log, _ := s.git.Log(r.Context(), p.ID, p.DefaultBranch, 15)
	if members == nil {
		members = []store.Member{}
	}
	if sessions == nil {
		sessions = []store.Session{}
	}
	reach, _ := s.store.ReachFor(r.Context(), u.ID)
	rc := reach[p.ID]
	writeJSON(w, http.StatusOK, map[string]any{"project": projectOut{p, rc.Via, rc.LastOpened, rc.Favorite}, "members": members, "sessions": sessions, "log": log})
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	s.removeProject(w, r, u, p)
}

// adminDeleteProject is an administrator deleting anyone's project, from
// Admin → Projects, whether or not they can open it.
func (s *Server) adminDeleteProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, err := s.store.Project(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such project")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.removeProject(w, r, u, p)
}

// removeProject deletes a project for whoever may: its sessions stop, its
// Toft links go, then the project and its repository.
func (s *Server) removeProject(w http.ResponseWriter, r *http.Request, u store.User, p store.Project) {
	if s.isPolicyProject(r.Context(), p.ID) {
		fail(w, http.StatusConflict, "this is the org policy project; pick another or clear it under Admin → Settings first")
		return
	}
	ctx := r.Context()
	// Every session stops: its pod is released, anyone watching is told,
	// and a start under way gives its claim back (bringUp finds the session
	// gone). One that ended already may still have a page open on it.
	sessions, _ := s.store.Sessions(ctx, p.ID)
	for _, x := range sessions {
		switch x.State {
		case store.SessionRunning, store.SessionStarting, store.SessionPaused:
			s.endSession(ctx, x, store.SessionStopped, "the project was deleted")
		default:
			if h := s.liveHub(x.ID); h != nil {
				h.close("The session ended: the project was deleted.")
			}
		}
	}
	// The links to Toft apps go with the project (the apps stay on Toft);
	// each is recorded as an unlink, as when it is removed by hand.
	links, _ := s.store.ToftApps(ctx, p.ID)
	if err := s.store.DeleteProject(ctx, p.ID); err != nil {
		internal(w, err)
		return
	}
	for _, a := range links {
		s.audit(r, u, "project.toft_unlink", p.Name, a.InstallID+": "+a.App+" (the project was deleted)")
	}
	_ = s.store.DeleteSetting(ctx, "fetch_verified."+p.ID)
	if err := s.git.Remove(p.ID); err != nil {
		slog.Warn("project delete: repository", "project", p.ID, "err", err)
	}
	s.dropProjectClients(ctx, p.ID)
	s.audit(r, u, "project.delete", p.Name, fmt.Sprintf("%d sessions stopped, %d Toft apps unlinked", stopped(sessions), len(links)))
	w.WriteHeader(http.StatusNoContent)
}

type memberIn struct {
	Username  string     `json:"username"`
	Role      string     `json:"role"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func toMembers(in []memberIn) ([]store.Member, error) {
	var out []store.Member
	for _, m := range in {
		name := strings.ToLower(strings.TrimSpace(m.Username))
		if name == "" {
			continue
		}
		if !auth.ValidUsername(name) {
			return nil, fmt.Errorf("%q is not a valid username", m.Username)
		}
		role := m.Role
		if role == "" {
			role = store.RoleEditor
		}
		out = append(out, store.Member{Username: name, Role: role, ExpiresAt: m.ExpiresAt})
	}
	return out, nil
}

func (s *Server) putMembers(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in []memberIn
	if !decode(w, r, &in) {
		return
	}
	members, err := toMembers(in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SetMembers(r.Context(), p.ID, p.OwnerID, members, u.Username); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	out, _ := s.store.Members(r.Context(), p.ID)
	names := make([]string, len(out))
	for i, m := range out {
		names[i] = m.Username
		if m.ExpiresAt != nil {
			names[i] += " until " + m.ExpiresAt.UTC().Format("2006-01-02 15:04")
		}
	}
	detail := strings.Join(names, ", ")
	if p.Role != store.RoleOwner {
		detail += " (as an administrator)"
	}
	s.audit(r, u, "project.share", p.Name, detail)
	s.endOrphanSessions(r.Context(), p.ID)
	s.dropProjectClients(r.Context(), p.ID)
	if out == nil {
		out = []store.Member{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	on := r.Method == http.MethodPut
	if err := s.store.SetFavorite(r.Context(), u.ID, p.ID, on); err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"favorite": on})
}

// ---- owning group, group grants, template ----

type ownerGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type extrasOut struct {
	OwnerGroup  *ownerGroup        `json:"owner_group,omitempty"`
	GroupGrants []store.GroupGrant `json:"group_grants"`
	TemplateID  string             `json:"template_id"`
}

func (s *Server) extras(ctx context.Context, p store.Project) (extrasOut, error) {
	gs, err := s.store.ProjectGroups(ctx, p.ID)
	if err != nil {
		return extrasOut{}, err
	}
	out := extrasOut{GroupGrants: gs, TemplateID: s.templateFor(ctx, p)}
	if p.OwnerGroupID != "" {
		out.OwnerGroup = &ownerGroup{p.OwnerGroupID, p.OwnerGroupName}
	}
	return out, nil
}

func (s *Server) getExtras(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	e, err := s.extras(r.Context(), p)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) putProjectGroups(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in []store.GroupGrant
	if !decode(w, r, &in) {
		return
	}
	if err := s.store.SetProjectGroups(r.Context(), p.ID, in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	names := []string{}
	for _, g := range in {
		names = append(names, g.GroupID+" ("+g.Role+")")
	}
	s.audit(r, u, "project.share_groups", p.Name, strings.Join(names, ", "))
	s.endOrphanSessions(r.Context(), p.ID)
	s.dropProjectClients(r.Context(), p.ID)
	p, _ = s.store.Project(r.Context(), p.ID)
	e, _ := s.extras(r.Context(), p)
	writeJSON(w, http.StatusOK, e)
}

// transferProject hands the project to a group the caller manages, or to a
// person. The previous owner keeps nothing they don't have another way.
func (s *Server) transferProject(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in struct {
		GroupID  string `json:"group_id"`
		Username string `json:"username"`
	}
	if !decode(w, r, &in) {
		return
	}
	switch {
	case in.GroupID != "":
		g, err := s.store.Group(ctx, in.GroupID, u.ID)
		if err != nil {
			fail(w, http.StatusNotFound, "no such group")
			return
		}
		if g.MyRole != "manager" && !u.Admin {
			fail(w, http.StatusForbidden, "you can transfer a project only to a group you manage")
			return
		}
		if err := s.store.TransferProject(ctx, p.ID, u.ID, g.ID); err != nil {
			internal(w, err)
			return
		}
		s.endOrphanSessions(ctx, p.ID)
		s.dropProjectClients(ctx, p.ID)
		s.audit(r, u, "project.transfer", p.Name, "to the group "+g.Name)
	case in.Username != "":
		to, err := s.store.UserByName(ctx, strings.ToLower(in.Username))
		if err != nil || to.Status != store.StatusActive {
			fail(w, http.StatusNotFound, "nobody active by that name")
			return
		}
		if err := s.store.TransferProject(ctx, p.ID, to.ID, ""); err != nil {
			internal(w, err)
			return
		}
		s.endOrphanSessions(ctx, p.ID)
		s.dropProjectClients(ctx, p.ID)
		s.audit(r, u, "project.transfer", p.Name, "to "+to.Username)
	default:
		fail(w, http.StatusBadRequest, "transfer to a group_id or a username")
		return
	}
	p, _ = s.store.Project(ctx, p.ID)
	e, _ := s.extras(ctx, p)
	writeJSON(w, http.StatusOK, e)
}

var templateID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// patchProject sets the project's sandbox template.
func (s *Server) patchProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in struct {
		Template *string `json:"template"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Template != nil {
		if !templateID.MatchString(*in.Template) || !s.templateAllowed(r.Context(), *in.Template, u) {
			fail(w, http.StatusBadRequest, "no such template, or it isn't offered to you")
			return
		}
		if err := s.store.PatchProject(r.Context(), p.ID, store.ProjectPatch{TemplateID: in.Template}); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, u, "project.template", p.Name, *in.Template)
	}
	p, _ = s.store.Project(r.Context(), p.ID)
	e, _ := s.extras(r.Context(), p)
	writeJSON(w, http.StatusOK, e)
}

// ---- groups ----

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request, u store.User) {
	gs, err := s.store.Groups(r.Context(), u.ID)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, gs)
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request, u store.User) {
	g, err := s.store.Group(r.Context(), r.PathValue("id"), u.ID)
	if err != nil {
		fail(w, http.StatusNotFound, "no such group")
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.policies(r.Context()).GroupCreation == "admins" && !u.Admin {
		fail(w, http.StatusForbidden, "only administrators create groups here; ask one")
		return
	}
	var in struct {
		Name, Description string
		OrgWide           bool `json:"org_wide"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.OrgWide && !u.Admin {
		fail(w, http.StatusForbidden, "only administrators make org-wide groups")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 60 {
		fail(w, http.StatusBadRequest, "a group needs a name of at most 60 characters")
		return
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(in.Name), "-"), "-")
	if len(slug) > 20 {
		slug = slug[:20]
	}
	g := store.Group{ID: "g-" + slug + "-" + randomID(2), Name: in.Name, Description: in.Description, Source: "local", CreatedBy: u.Username, OrgWide: in.OrgWide}
	if err := s.store.CreateGroup(r.Context(), g, u.ID); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	detail := ""
	if in.OrgWide {
		detail = "org-wide"
	}
	s.audit(r, u, "group.create", in.Name, detail)
	g, _ = s.store.Group(r.Context(), g.ID, u.ID)
	writeJSON(w, http.StatusCreated, g)
}

// managedGroup loads a group the caller may change: a manager, or an
// administrator. Groups from the identity provider are changed there.
func (s *Server) managedGroup(w http.ResponseWriter, r *http.Request, u store.User) (store.Group, bool) {
	g, err := s.store.Group(r.Context(), r.PathValue("id"), u.ID)
	if err != nil {
		fail(w, http.StatusNotFound, "no such group")
		return g, false
	}
	if g.MyRole != "manager" && !u.Admin {
		fail(w, http.StatusForbidden, "only the group's managers can change it")
		return g, false
	}
	return g, true
}

func (s *Server) patchGroup(w http.ResponseWriter, r *http.Request, u store.User) {
	g, ok := s.managedGroup(w, r, u)
	if !ok {
		return
	}
	var in struct {
		Name        *string             `json:"name"`
		Description *string             `json:"description"`
		Members     []store.GroupMember `json:"members"`
		OrgWide     *bool               `json:"org_wide"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.OrgWide != nil && *in.OrgWide != g.OrgWide && !u.Admin {
		fail(w, http.StatusForbidden, "only administrators make a group org-wide or not")
		return
	}
	if g.Source == "oidc" && (in.Members != nil || in.Name != nil) {
		fail(w, http.StatusBadRequest, "this group comes from the identity provider; change its name and members there")
		return
	}
	if g.ID == store.EveryoneGroup && (in.Members != nil || in.Name != nil) {
		fail(w, http.StatusBadRequest, "everyone who signs in is in Everyone")
		return
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		fail(w, http.StatusBadRequest, "a group needs a name")
		return
	}
	if err := s.store.PatchGroup(r.Context(), g.ID, in.Name, in.Description); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// Turned on before members change (an org-wide group may have no manager
	// of its own) and off after (turning off needs one).
	setOrgWide := func() bool {
		if err := s.store.SetGroupOrgWide(r.Context(), g.ID, *in.OrgWide); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return false
		}
		if !*in.OrgWide {
			s.endOrphanSessions(r.Context(), "")
			s.dropProjectClients(r.Context(), "")
		}
		s.audit(r, u, "group.org_wide", g.Name, map[bool]string{true: "on", false: "off"}[*in.OrgWide])
		return true
	}
	if in.OrgWide != nil && *in.OrgWide && !g.OrgWide && !setOrgWide() {
		return
	}
	if in.Members != nil {
		for i := range in.Members {
			in.Members[i].Username = strings.ToLower(strings.TrimSpace(in.Members[i].Username))
			if !auth.ValidUsername(in.Members[i].Username) {
				fail(w, http.StatusBadRequest, fmt.Sprintf("%q is not a valid username", in.Members[i].Username))
				return
			}
		}
		if err := s.store.SetGroupMembers(r.Context(), g.ID, in.Members); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		names := []string{}
		for _, m := range in.Members {
			names = append(names, m.Username+" ("+m.Role+")")
		}
		// Whoever left the group may have lost projects it gave them.
		s.endOrphanSessions(r.Context(), "")
		s.dropProjectClients(r.Context(), "")
		s.audit(r, u, "group.members", g.Name, strings.Join(names, ", "))
	}
	if in.OrgWide != nil && !*in.OrgWide && g.OrgWide && !setOrgWide() {
		return
	}
	g, _ = s.store.Group(r.Context(), g.ID, u.ID)
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request, u store.User) {
	g, ok := s.managedGroup(w, r, u)
	if !ok {
		return
	}
	if g.ID == store.EveryoneGroup {
		fail(w, http.StatusBadRequest, "Everyone can't be deleted")
		return
	}
	if g.OrgWide && !u.Admin {
		fail(w, http.StatusForbidden, "only administrators delete an org-wide group")
		return
	}
	if err := s.store.DeleteGroup(r.Context(), g.ID); errors.Is(err, store.ErrGroupOwnsProjects) {
		fail(w, http.StatusBadRequest, fmt.Sprintf("%q owns projects; transfer them first", g.Name))
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.endOrphanSessions(r.Context(), "")
	s.dropProjectClients(r.Context(), "")
	s.audit(r, u, "group.delete", g.Name, "")
	w.WriteHeader(http.StatusNoContent)
}

// ---- project settings and variables ----

type varOut struct {
	Name   string   `json:"name"`
	Secret bool     `json:"secret"`
	Value  string   `json:"value,omitempty"`
	Hosts  []string `json:"hosts"`
	// Blocked are bound hosts sandboxes can't reach (not under Admin →
	// Sandbox): the secret is kept but goes nowhere until one is listed.
	Blocked   []string  `json:"blocked,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

type settingsOut struct {
	Name                    string   `json:"name"`
	Description             string   `json:"description"`
	DefaultBranch           string   `json:"default_branch"`
	DefaultModel            string   `json:"default_model,omitempty"`
	MonthlyBudget           *float64 `json:"monthly_budget,omitempty"`
	DailyBudget             *float64 `json:"daily_budget,omitempty"`
	FetchRepos              []string `json:"fetch_repos"`
	OwnerMergesInstructions bool     `json:"owner_merges_instructions"`
	ToftInstall             string   `json:"toft_install,omitempty"`
	Vars                    []varOut `json:"vars"`
}

func (s *Server) settingsOf(ctx context.Context, p store.Project) (settingsOut, error) {
	vs, err := s.store.ProjectVars(ctx, p.ID)
	if err != nil {
		return settingsOut{}, err
	}
	out := settingsOut{Name: p.Name, Description: p.Description, DefaultBranch: p.DefaultBranch, DefaultModel: p.DefaultModel,
		MonthlyBudget: p.MonthlyBudget, DailyBudget: p.DailyBudget, FetchRepos: p.FetchRepos, OwnerMergesInstructions: p.OwnerMergesInstructions,
		ToftInstall: p.ToftInstall, Vars: []varOut{}}
	for _, v := range vs {
		o := varOut{Name: v.Name, Secret: v.Secret, Hosts: v.Hosts, UpdatedAt: v.UpdatedAt, UpdatedBy: v.UpdatedBy}
		if !v.Secret {
			o.Value = v.Value
		}
		if v.Secret {
			for _, h := range v.Hosts {
				if !s.egressAllowed(ctx, h) {
					o.Blocked = append(o.Blocked, h)
				}
			}
		}
		out.Vars = append(out.Vars, o)
	}
	return out, nil
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	out, err := s.settingsOf(r.Context(), p)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) patchSettings(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in struct {
		Name                    *string   `json:"name"`
		Description             *string   `json:"description"`
		DefaultBranch           *string   `json:"default_branch"`
		DefaultModel            *string   `json:"default_model"`
		MonthlyBudget           *float64  `json:"monthly_budget"`
		DailyBudget             *float64  `json:"daily_budget"`
		FetchRepos              *[]string `json:"fetch_repos"`
		OwnerMergesInstructions *bool     `json:"owner_merges_instructions"`
		ToftInstall             *string   `json:"toft_install"`
	}
	raw := map[string]any{}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	if !unmarshalBoth(w, body, &in, &raw) {
		return
	}
	if in.OwnerMergesInstructions != nil && !*in.OwnerMergesInstructions && s.isPolicyProject(ctx, p.ID) {
		fail(w, http.StatusBadRequest, "on the org policy project only the owner merges instruction changes; it can't be turned off")
		return
	}
	patch := store.ProjectPatch{Name: in.Name, Description: in.Description, DefaultModel: in.DefaultModel,
		FetchRepos: in.FetchRepos, OwnerMergesInstructions: in.OwnerMergesInstructions, ToftInstall: in.ToftInstall,
		MonthlyBudget: in.MonthlyBudget, DailyBudget: in.DailyBudget}
	clear := -1.0
	for k, dst := range map[string]**float64{"monthly_budget": &patch.MonthlyBudget, "daily_budget": &patch.DailyBudget} {
		if v, ok := raw[k]; ok && v == nil {
			*dst = &clear
		} else if *dst != nil && **dst < 0 {
			fail(w, http.StatusBadRequest, "a budget is a positive number of dollars, or empty")
			return
		}
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 80) {
		fail(w, http.StatusBadRequest, "a project needs a name of at most 80 characters")
		return
	}
	if v, ok := raw["default_model"]; ok && v == nil {
		empty := ""
		patch.DefaultModel = &empty
	}
	if patch.DefaultModel != nil && *patch.DefaultModel != "" && !s.modelEnabled(ctx, *patch.DefaultModel) {
		fail(w, http.StatusBadRequest, "that model is not offered here")
		return
	}
	if in.ToftInstall != nil && *in.ToftInstall != "" && !slices.ContainsFunc(s.toftInstalls(ctx), func(t ToftInstall) bool { return t.ID == *in.ToftInstall }) {
		fail(w, http.StatusBadRequest, "no such Toft install")
		return
	}
	if in.FetchRepos != nil {
		clean := []string{}
		for _, rp := range *in.FetchRepos {
			rp = repoPath("https://" + strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(rp), "https://"), "http://"))
			if rp == "" || !strings.Contains(rp, "/") {
				fail(w, http.StatusBadRequest, "a repository is host/owner/name, like github.com/your-org/lib")
				return
			}
			if !slices.Contains(clean, rp) {
				clean = append(clean, rp)
			}
		}
		// A session fetches these with its own person's token, so a
		// repository is added only by someone who can read it themselves
		// (or when every project may use it anyway).
		verified := []string{}
		was := s.fetchVerified(ctx, p.ID)
		for _, rp := range clean {
			switch {
			case slices.Contains(was, rp) && slices.Contains(p.FetchRepos, rp):
				verified = append(verified, rp)
			case s.trustedSource(ctx, rp):
			case s.repoReadable(ctx, u.ID, rp):
				verified = append(verified, rp)
				s.audit(r, u, "project.fetch_repo", p.Name, rp+" (they can read it)")
			default:
				fail(w, http.StatusForbidden, rp+" isn't one you can read from here: connect your account on its git host (Your profile → Connections), or ask an administrator to add it to the trusted sources")
				return
			}
		}
		if err := s.store.PutSetting(ctx, "fetch_verified."+p.ID, verified); err != nil {
			internal(w, err)
			return
		}
		patch.FetchRepos = &clean
	}
	if in.DefaultBranch != nil && *in.DefaultBranch != p.DefaultBranch {
		if err := s.git.SetDefaultBranch(ctx, p.ID, *in.DefaultBranch); err != nil {
			fail(w, http.StatusBadRequest, "no such branch")
			return
		}
		patch.DefaultBranch = in.DefaultBranch
	}
	if err := s.store.PatchProject(ctx, p.ID, patch); err != nil {
		internal(w, err)
		return
	}
	keys := []string{}
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	s.audit(r, u, "project.settings", p.Name, strings.Join(keys, ", "))
	p, _ = s.store.Project(ctx, p.ID)
	out, _ := s.settingsOf(ctx, p)
	writeJSON(w, http.StatusOK, out)
}

var (
	varName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	// Set by the sandbox, or the way a pod reaches anything credentialed.
	reservedVars = []string{"HOME", "PATH", "USER", "SHELL", "GARTH_TOKEN", "GARTH_SESSION_TOKEN", "TOFT_URL", "TOFT_TOKEN",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK", "AWS_REGION",
		"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "GIT_CONFIG_GLOBAL", "PI_CODING_AGENT_DIR"}
)

// putVar adds or changes a variable. A secret must name the hosts it is for:
// the pod holds a placeholder, and the pod listener puts the value into
// requests to those hosts only.
func (s *Server) putVar(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var in struct {
		Secret bool     `json:"secret"`
		Value  *string  `json:"value"`
		Hosts  []string `json:"hosts"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !varName.MatchString(name) || len(name) > 100 {
		fail(w, http.StatusBadRequest, "names are capital letters, digits and underscores, not starting with a digit")
		return
	}
	if slices.Contains(reservedVars, name) || strings.HasPrefix(name, "GARTH_") {
		fail(w, http.StatusBadRequest, name+" is set by the sandbox and can't be overridden")
		return
	}
	vs, _ := s.store.ProjectVars(ctx, p.ID)
	i := slices.IndexFunc(vs, func(v store.ProjectVar) bool { return v.Name == name })
	var existing *store.ProjectVar
	if i >= 0 {
		existing = &vs[i]
	}
	if existing != nil && existing.Secret && !in.Secret {
		fail(w, http.StatusBadRequest, "once it's secret it stays secret; remove it and add it back to make it plain")
		return
	}
	if (in.Value == nil || *in.Value == "") && (existing == nil || existing.Secret != in.Secret) {
		fail(w, http.StatusBadRequest, "a new variable needs a value")
		return
	}
	if in.Value != nil && len(*in.Value) > 32<<10 {
		fail(w, http.StatusBadRequest, "a value is at most 32 KB")
		return
	}
	hosts := []string{}
	if in.Secret {
		for _, h := range in.Hosts {
			h = strings.ToLower(strings.TrimSpace(h))
			if h == "" {
				continue
			}
			if strings.HasPrefix(h, "*.") {
				fail(w, http.StatusBadRequest, fmt.Sprintf("%q: a secret goes to named hosts, not a wildcard", h))
				return
			}
			if !hostPattern.MatchString(h) {
				fail(w, http.StatusBadRequest, fmt.Sprintf("%q is not a host name", h))
				return
			}
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
		newValue := in.Value != nil && *in.Value != ""
		if len(hosts) == 0 && existing != nil {
			hosts = existing.Hosts
		} else if existing != nil && existing.Secret && !newValue && !sameHosts(hosts, existing.Hosts) {
			// Else whoever manages the project could send a secret someone
			// else entered to a host they control.
			fail(w, http.StatusBadRequest, "changing where a secret is sent needs its value again")
			return
		}
		if len(hosts) == 0 {
			fail(w, http.StatusBadRequest, "a secret names the hosts it is sent to (api.example.com); nothing else can carry it")
			return
		}
		if !sameHosts(hosts, existingHosts(existing)) {
			for _, h := range hosts {
				if !s.egressAllowed(ctx, h) {
					fail(w, http.StatusForbidden, h+" isn't reachable from sandboxes; an administrator adds it under Admin → Sandbox, then the secret can be bound to it")
					return
				}
			}
		}
	}
	v := store.ProjectVar{Name: name, Secret: in.Secret, Hosts: hosts, UpdatedBy: u.Username}
	switch {
	case in.Value != nil && *in.Value != "" && in.Secret:
		sealed, err := seal.SealString(s.seal, *in.Value)
		if err != nil {
			internal(w, err)
			return
		}
		v.Value = sealed
	case in.Value != nil && *in.Value != "":
		v.Value = *in.Value
	default:
		v.Value = existing.Value
	}
	if err := s.store.PutProjectVar(ctx, p.ID, v); err != nil {
		internal(w, err)
		return
	}
	kind := "variable"
	if in.Secret {
		kind = "secret for " + strings.Join(hosts, ", ")
	}
	s.audit(r, u, "project.var", p.Name, name+" ("+kind+")")
	out, _ := s.settingsOf(ctx, p)
	writeJSON(w, http.StatusOK, out)
}

func existingHosts(v *store.ProjectVar) []string {
	if v == nil || !v.Secret {
		return nil
	}
	return v.Hosts
}

// sameHosts compares two host lists as sets.
func sameHosts(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, h := range a {
		if !slices.Contains(b, h) {
			return false
		}
	}
	return true
}

func (s *Server) deleteVar(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := s.store.DeleteProjectVar(r.Context(), p.ID, name); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "project.var_removed", p.Name, name)
	out, _ := s.settingsOf(r.Context(), p)
	writeJSON(w, http.StatusOK, out)
}

// ---- every project, for administrators ----

type adminProjectOut struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Owner        string     `json:"owner"`
	OwnerKind    string     `json:"owner_kind"`
	People       int        `json:"people"`
	Groups       int        `json:"groups"`
	Sessions30d  int        `json:"sessions_30d"`
	Live         int        `json:"live"`
	MonthCost    float64    `json:"month_cost"`
	LastActivity *time.Time `json:"last_activity,omitempty"`
	Template     string     `json:"template"`
	Source       string     `json:"source"`
	Shared       bool       `json:"shared"`
	ArchivedAt   *time.Time `json:"archived_at,omitempty"`
	// Idle is no session for 90 days (or none since it was made).
	Idle bool `json:"idle"`
}

func lastOr(t, def time.Time) time.Time {
	if t.IsZero() {
		return def
	}
	return t
}

func (s *Server) adminProjects(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	ps, err := s.store.AllProjects(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	cost := map[string]float64{}
	if rows, err := s.store.SumUsage(ctx, store.UsageFilter{FromDay: monthStart(time.Now())}, "project"); err == nil {
		for _, a := range rows {
			cost[a.Key["project"]] = a.Cost
		}
	}
	stats, _ := s.store.ProjectStats(ctx, time.Now().AddDate(0, 0, -30))
	templates := s.templateNames(ctx)
	out := []adminProjectOut{}
	for _, p := range ps {
		st := stats[p.ID]
		row := adminProjectOut{ID: p.ID, Name: p.Name, Owner: p.Owner, OwnerKind: "user", People: st.People, Groups: st.Groups,
			Sessions30d: st.Sessions30d, Live: st.Live, MonthCost: cost[p.ID], Shared: p.Shared, Source: "Hosted here", ArchivedAt: p.ArchivedAt,
			Idle: p.ArchivedAt == nil && time.Since(lastOr(st.LastActivity, p.CreatedAt)) > staleAfter}
		if p.OwnerGroupID != "" {
			row.OwnerKind = "group"
		}
		if p.UpstreamURL != "" {
			row.Source = repoPath(p.UpstreamURL)
		}
		tid := s.templateFor(ctx, p)
		row.Template = templates[tid]
		if row.Template == "" {
			row.Template = tid
		}
		if !st.LastActivity.IsZero() {
			t := st.LastActivity
			row.LastActivity = &t
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

// stopped counts the sessions a project's deletion stopped.
func stopped(xs []store.Session) int {
	n := 0
	for _, x := range xs {
		if x.State == store.SessionRunning || x.State == store.SessionStarting || x.State == store.SessionPaused {
			n++
		}
	}
	return n
}
