package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/burnspring/garth/internal/sandbox"
	"github.com/burnspring/garth/internal/store"
)

// DefaultTemplate is the sandbox template sessions use when nothing says
// otherwise (deploy/k8s/garth.yaml, single-node.yaml).
const DefaultTemplate = "garth-session"

// templateFor is the template a project's sessions start from.
func (s *Server) templateFor(ctx context.Context, p store.Project) string {
	if p.TemplateID != "" {
		return p.TemplateID
	}
	for _, t := range s.templateList(ctx) {
		if t.IsDefault {
			return t.ID
		}
	}
	return DefaultTemplate
}

// templateAllowed says whether u may put a project on template id.
func (s *Server) templateAllowed(ctx context.Context, id string, u store.User) bool {
	for _, t := range s.templateList(ctx) {
		if t.ID != id {
			continue
		}
		if t.Who == "everyone" || u.Admin {
			return true
		}
		gs, _ := s.store.UserGroups(ctx, u.ID)
		for _, g := range gs {
			for _, allowed := range t.Groups {
				if g.Name == allowed || g.ID == allowed {
					return true
				}
			}
		}
		return false
	}
	return false
}

func (s *Server) templateNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	for _, t := range s.templateList(ctx) {
		out[t.ID] = t.Name
	}
	return out
}

// TemplateSource is optional on a Sandbox: the templates in the cluster.
type TemplateSource interface {
	Templates(ctx context.Context) ([]sandbox.Template, error)
}

// templateOut is a template as Admin → Templates shows it: what the
// cluster says, and who an administrator offered it to.
type templateOut struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Image         string   `json:"image"`
	CPU           string   `json:"cpu"`
	Memory        string   `json:"memory"`
	Disk          string   `json:"disk"`
	Warm          int      `json:"warm"`
	WarmReady     int      `json:"warm_ready"`
	Tools         []string `json:"tools"`
	IsDefault     bool     `json:"is_default"`
	Status        string   `json:"status"`
	StatusMessage string   `json:"status_message,omitempty"`
	Who           string   `json:"who"`
	Groups        []string `json:"groups"`
	Projects      int      `json:"projects"`
	Live          int      `json:"live"`
	Pool          string   `json:"-"`
	Runtime       string   `json:"-"`
}

type templatePolicy struct {
	IsDefault bool     `json:"is_default"`
	Who       string   `json:"who"`
	Groups    []string `json:"groups"`
}

func (s *Server) templatePolicies(ctx context.Context) map[string]templatePolicy {
	m := map[string]templatePolicy{}
	_ = s.store.GetSetting(ctx, "templates", &m)
	return m
}

// templateList merges the cluster's templates with the administrators'
// choices. Without a cluster to ask, the default template is the only one.
func (s *Server) templateList(ctx context.Context) []templateOut {
	var found []sandbox.Template
	if ts, ok := s.sandbox.(TemplateSource); ok {
		var err error
		found, err = ts.Templates(ctx)
		if err != nil {
			slog.Warn("templates", "err", err)
		}
	}
	if len(found) == 0 {
		found = []sandbox.Template{{ID: DefaultTemplate, Name: "Default", Description: "The session image every project starts from."}}
	}
	pol := s.templatePolicies(ctx)
	hasDefault := false
	for _, t := range found {
		hasDefault = hasDefault || pol[t.ID].IsDefault
	}
	out := []templateOut{}
	for i, t := range found {
		p := pol[t.ID]
		if p.Who == "" {
			p.Who = "everyone"
		}
		o := templateOut{ID: t.ID, Name: t.Name, Description: t.Description, Image: t.Image, CPU: t.CPU, Memory: t.Memory, Disk: t.Disk,
			Warm: t.Warm, WarmReady: t.WarmReady, Tools: nonNilStrings(t.Tools), IsDefault: p.IsDefault || (!hasDefault && (t.ID == DefaultTemplate || i == 0 && !slices.ContainsFunc(found, func(x sandbox.Template) bool { return x.ID == DefaultTemplate }))),
			Who: p.Who, Groups: nonNilStrings(p.Groups), Pool: t.Pool, Runtime: t.Runtime, Status: "ready"}
		if t.Warm > 0 && t.WarmReady == 0 {
			o.Status, o.StatusMessage = "pulling", "No warm pod is ready yet; the first session waits for one to start."
		}
		out = append(out, o)
	}
	if ps, err := s.store.AllProjects(ctx); err == nil {
		def := ""
		for _, t := range out {
			if t.IsDefault {
				def = t.ID
			}
		}
		live, _ := s.store.LiveSessions(ctx)
		liveBy := map[string]int{}
		for _, x := range live {
			liveBy[x.ProjectID]++
		}
		for i := range out {
			for _, p := range ps {
				if p.TemplateID == out[i].ID || (p.TemplateID == "" && out[i].ID == def) {
					out[i].Projects++
					out[i].Live += liveBy[p.ID]
				}
			}
		}
	}
	return out
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.templateList(r.Context()))
}

func (s *Server) patchTemplate(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	id := r.PathValue("id")
	list := s.templateList(ctx)
	if !slices.ContainsFunc(list, func(t templateOut) bool { return t.ID == id }) {
		fail(w, http.StatusNotFound, "no such template")
		return
	}
	var in struct {
		IsDefault *bool    `json:"is_default"`
		Who       *string  `json:"who"`
		Groups    []string `json:"groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	pol := s.templatePolicies(ctx)
	p := pol[id]
	if in.Who != nil {
		if *in.Who != "everyone" && *in.Who != "groups" {
			fail(w, http.StatusBadRequest, "who is everyone or groups")
			return
		}
		p.Who = *in.Who
	}
	if in.Groups != nil {
		p.Groups = in.Groups
	}
	if in.IsDefault != nil && *in.IsDefault {
		for k, v := range pol {
			v.IsDefault = false
			pol[k] = v
		}
		p.IsDefault = true
		p.Who = "everyone"
	}
	pol[id] = p
	if err := s.store.PutSetting(ctx, "templates", pol); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "template.change", id, fmt.Sprintf("default=%v who=%s", p.IsDefault, p.Who))
	s.listTemplates(w, r, u)
}
