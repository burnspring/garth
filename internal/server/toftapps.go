package server

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// A project records the Toft apps it deploys to, each on one of the installs
// an administrator listed; an app belongs to one project. "Open in Garth" on
// a Toft app's page lands on /open/toft, which finds that project (or one on
// the same repository, or imports it) and starts a session. The link only
// navigates: every step after it is a POST from Garth's own page.

// toftSlug is Toft's app slug: lowercase letters, digits and hyphens.
var toftSlug = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// toftAppID is an app's id on Toft as a link carries it. It is what a link
// is matched on: a slug is free again once its app is deleted.
var toftAppID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type toftAppOut struct {
	InstallID   string `json:"install_id"`
	InstallName string `json:"install_name,omitempty"` // empty once the install is gone
	App         string `json:"app"`
	AppID       string `json:"app_id,omitempty"`
	URL         string `json:"url,omitempty"` // the install's address
	AddedAt     string `json:"added_at"`
	AddedBy     string `json:"added_by"`
}

func (s *Server) toftAppsOut(r *http.Request, projectID string) ([]toftAppOut, error) {
	apps, err := s.store.ToftApps(r.Context(), projectID)
	if err != nil {
		return nil, err
	}
	installs := s.toftInstalls(r.Context())
	out := []toftAppOut{}
	for _, a := range apps {
		o := toftAppOut{InstallID: a.InstallID, App: a.App, AppID: a.AppID, AddedAt: a.AddedAt.UTC().Format("2006-01-02T15:04:05Z"), AddedBy: a.AddedBy}
		for _, t := range installs {
			if t.ID == a.InstallID {
				o.InstallName, o.URL = t.Name, t.URL
			}
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Server) listToftApps(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	out, err := s.toftAppsOut(r, p.ID)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// addToftApp links an app to the project. The owner's to change, like the
// rest of the settings. Linked from Open in Garth it carries the app's id;
// typed in the settings it is the slug alone, until a session learns the id.
func (s *Server) addToftApp(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	var in struct {
		InstallID string `json:"install_id"`
		App       string `json:"app"`
		AppID     string `json:"app_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.App = strings.ToLower(strings.TrimSpace(in.App))
	if in.AppID = strings.TrimSpace(in.AppID); in.AppID != "" && !toftAppID.MatchString(in.AppID) {
		fail(w, http.StatusBadRequest, "that isn’t an app id from Toft")
		return
	}
	if !toftSlug.MatchString(in.App) {
		fail(w, http.StatusBadRequest, "an app’s name on Toft is lowercase letters, digits and hyphens, as in its address")
		return
	}
	var inst *ToftInstall
	for _, t := range s.toftInstalls(r.Context()) {
		if t.ID == in.InstallID {
			inst = &t
		}
	}
	if inst == nil {
		fail(w, http.StatusBadRequest, "pick one of the Toft installs an administrator listed")
		return
	}
	err := s.store.AddToftApp(r.Context(), store.ToftApp{ProjectID: p.ID, InstallID: inst.ID, App: in.App, AppID: in.AppID, AddedBy: u.Username})
	if errors.Is(err, store.ErrLinked) {
		other, _ := s.store.ToftAppProject(r.Context(), inst.ID, in.AppID, in.App)
		if other == p.ID {
			fail(w, http.StatusConflict, "this project is already linked to that app")
		} else if op, err := s.store.ProjectFor(r.Context(), other, u.ID); err == nil {
			fail(w, http.StatusConflict, "that app is linked to “"+op.Name+"”; unlink it there first")
		} else {
			fail(w, http.StatusConflict, "that app is linked to a project you can’t open; its owner can unlink it")
		}
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	// The first link names the install the project's sessions deploy to.
	if p.ToftInstall == "" {
		id := inst.ID
		_ = s.store.PatchProject(r.Context(), p.ID, store.ProjectPatch{ToftInstall: &id})
	}
	s.audit(r, u, "project.toft_link", p.Name, inst.Name+": "+in.App)
	s.listToftApps(w, r, u)
}

func (s *Server) removeToftApp(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	install, app := r.PathValue("install"), r.PathValue("app")
	if err := s.store.RemoveToftApp(r.Context(), p.ID, install, app); errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "that app isn’t linked to this project")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "project.toft_unlink", p.Name, install+": "+app)
	s.listToftApps(w, r, u)
}

// openFromToft answers what /open/toft should offer for a link from a Toft
// app. It changes nothing. A Fix with Garth link adds fix and branch: the
// answer names the failure, and says when the project found can't take a fix.
func (s *Server) openFromToft(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Toft   string `json:"toft"`
		App    string `json:"app"`
		AppID  string `json:"app_id"`
		Repo   string `json:"repo"`
		Fix    string `json:"fix"`
		Branch string `json:"branch"`
	}
	if !decode(w, r, &in) {
		return
	}
	type projectRef struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Role      string `json:"role"`
		CanManage bool   `json:"can_manage"`
	}
	var out struct {
		Install struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"install"`
		App   string `json:"app"`
		AppID string `json:"app_id,omitempty"`
		Repo  string `json:"repo,omitempty"`
		// Match is linked (the app's project), repo (a project on the same
		// repository, not linked yet) or none.
		Match   string      `json:"match"`
		Project *projectRef `json:"project,omitempty"`
		// Import is whether the repository may be imported as a new project;
		// ImportRefusal says why not.
		Import        bool   `json:"import"`
		ImportRefusal string `json:"import_refusal,omitempty"`
		// Hidden is an app linked to a project the person can't open.
		Hidden bool `json:"hidden,omitempty"`
		// Fix is the failure a Fix with Garth link names, and Branch the
		// branch the app deploys from; FixRefusal is why the project found
		// can't take it.
		Fix *struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
			What string `json:"what"`
		} `json:"fix,omitempty"`
		Branch     string `json:"branch,omitempty"`
		FixRefusal string `json:"fix_refusal,omitempty"`
	}
	origin := originOf(in.Toft)
	found := false
	for _, t := range s.toftInstalls(r.Context()) {
		if origin != "" && originOf(t.URL) == origin {
			out.Install.ID, out.Install.Name, out.Install.URL = t.ID, t.Name, t.URL
			found = true
		}
	}
	if !found {
		fail(w, http.StatusNotFound, "this link came from a Toft install Garth doesn’t know; an administrator adds it in Admin → Toft installs")
		return
	}
	out.App = strings.ToLower(strings.TrimSpace(in.App))
	if !toftSlug.MatchString(out.App) {
		fail(w, http.StatusBadRequest, "the link doesn’t name a Toft app")
		return
	}
	if out.AppID = strings.TrimSpace(in.AppID); out.AppID != "" && !toftAppID.MatchString(out.AppID) {
		fail(w, http.StatusBadRequest, "the link doesn’t name a Toft app")
		return
	}
	out.Repo = cleanRepo(in.Repo)
	if in.Fix != "" || in.Branch != "" {
		kind, id, ok := parseFix(in.Fix)
		if !ok {
			fail(w, http.StatusBadRequest, "the link doesn’t name a failure Garth can open")
			return
		}
		if !gitsvc.ValidRef(in.Branch) {
			fail(w, http.StatusBadRequest, "the link doesn’t name the branch the app deploys from")
			return
		}
		if out.AppID == "" {
			fail(w, http.StatusBadRequest, "the link doesn’t name a Toft app")
			return
		}
		out.Fix = &struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
			What string `json:"what"`
		}{kind, id, fixWhat(store.SessionFix{Kind: kind, ID: id})}
		out.Branch = in.Branch
	}
	out.Match = "none"
	var matched store.Project
	ref := func(p store.Project) *projectRef {
		return &projectRef{ID: p.ID, Name: p.Name, Role: p.Role, CanManage: canManage(p, u)}
	}
	if id, err := s.store.ToftAppProject(r.Context(), out.Install.ID, out.AppID, out.App); err == nil {
		if p, err := s.store.ProjectFor(r.Context(), id, u.ID); err == nil {
			out.Match, out.Project = "linked", ref(p)
			matched = p
		} else {
			out.Hidden = true
		}
	} else if out.Repo != "" {
		if ps, err := s.store.ProjectsFor(r.Context(), u.ID); err == nil {
			want := repoPath(out.Repo)
			for _, p := range ps {
				if want != "" && strings.EqualFold(repoPath(p.UpstreamURL), want) {
					out.Match, out.Project = "repo", ref(p)
					matched = p
					break
				}
			}
		}
	}
	// A fix ships to the host's branch: a project Garth hosts itself has none.
	if out.Fix != nil && out.Project != nil && matched.UpstreamURL == "" {
		out.FixRefusal = "“" + matched.Name + "” doesn’t follow a repository on a git host, so a fix can’t ship from it to the branch the app deploys from"
	}
	if out.Match == "none" && !out.Hidden {
		switch {
		case out.Repo == "":
			out.ImportRefusal = "the app on Toft doesn’t name a repository; link it from a project’s settings instead"
		default:
			if ok, why := s.sourceAllowed(r.Context(), out.Repo); ok {
				out.Import = true
			} else {
				out.ImportRefusal = why
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return "https://" + strings.ToLower(u.Host)
}

// cleanRepo is a repository address from a link with any credentials
// removed, or "" when it isn't one Garth imports.
func cleanRepo(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "git@") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || u.Host == "" {
		return ""
	}
	u.User = nil
	if u.Scheme == "ssh" {
		u.User = url.User("git")
	}
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}
