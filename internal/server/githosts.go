package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/burnspring/garth/internal/store"
)

// GitHost is a git host this install talks to, set up by an administrator:
// projects import from it, and people connect their own account so pushes
// and pull requests are theirs.
type GitHost struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"` // github | gitlab | bitbucket | azure
	Name            string `json:"name"`
	BaseURL         string `json:"base_url"`
	Auth            string `json:"auth"` // github_app | oauth
	AppName         string `json:"app_name,omitempty"`
	ClientID        string `json:"client_id,omitempty"`
	SecretSet       bool   `json:"secret_set"`
	Enabled         bool   `json:"enabled"`
	Projects        int    `json:"projects"`
	PeopleConnected int    `json:"people_connected"`
	Installations   []struct {
		Org   string `json:"org"`
		Repos any    `json:"repos"`
	} `json:"installations,omitempty"`
}

func (s *Server) gitHosts(ctx context.Context) []GitHost {
	var hs []GitHost
	_ = s.store.GetSetting(ctx, "git_hosts", &hs)
	if hs == nil {
		hs = []GitHost{{ID: "github", Kind: "github", Name: "GitHub", BaseURL: "https://github.com", Auth: "oauth"}}
	}
	ps, _ := s.store.AllProjects(ctx)
	for i := range hs {
		h := &hs[i]
		h.SecretSet = s.secret(ctx, "githost."+h.ID+".client_secret") != ""
		host := hostOf(h.BaseURL)
		h.Projects = 0
		for _, p := range ps {
			if p.UpstreamURL != "" && strings.HasPrefix(repoPath(p.UpstreamURL), strings.ToLower(host)+"/") {
				h.Projects++
			}
		}
		h.PeopleConnected, _ = s.store.CountGitConnections(ctx, h.ID)
	}
	return hs
}

func (s *Server) gitHost(ctx context.Context, id string) (GitHost, bool) {
	for _, h := range s.gitHosts(ctx) {
		if h.ID == id {
			return h, true
		}
	}
	return GitHost{}, false
}

// gitHostFor is the enabled host an upstream URL is on, if any.
func (s *Server) gitHostFor(ctx context.Context, upstream string) (GitHost, bool) {
	rp := repoPath(upstream)
	for _, h := range s.gitHosts(ctx) {
		if h.Enabled && rp != "" && strings.HasPrefix(rp, strings.ToLower(hostOf(h.BaseURL))+"/") {
			return h, true
		}
	}
	return GitHost{}, false
}

func (s *Server) getGitHosts(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.gitHosts(r.Context()))
}

// patchGitHost changes or adds (an unknown id) a git host.
func (s *Server) patchGitHost(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	id := r.PathValue("id")
	var raw map[string]json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	hs := s.gitHosts(ctx)
	i := slices.IndexFunc(hs, func(h GitHost) bool { return h.ID == id })
	if i < 0 {
		hs = append(hs, GitHost{ID: id, Auth: "oauth"})
		i = len(hs) - 1
	}
	if v, ok := raw["client_secret"]; ok {
		var sec string
		_ = json.Unmarshal(v, &sec)
		if sec != "" {
			if err := s.putSecret(ctx, "githost."+id+".client_secret", sec); err != nil {
				internal(w, err)
				return
			}
		}
		delete(raw, "client_secret")
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &hs[i]); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	h := &hs[i]
	h.ID = id
	if !slices.Contains([]string{"github", "gitlab", "bitbucket", "azure"}, h.Kind) {
		fail(w, http.StatusBadRequest, "kind is github, gitlab, bitbucket or azure")
		return
	}
	if bu, err := url.Parse(h.BaseURL); err != nil || bu.Scheme != "https" || bu.Host == "" {
		fail(w, http.StatusBadRequest, "the host's address starts with https://")
		return
	}
	if h.Name == "" {
		h.Name = hostOf(h.BaseURL)
	}
	for j := range hs {
		hs[j].Projects, hs[j].PeopleConnected, hs[j].SecretSet = 0, 0, false
	}
	if err := s.store.PutSetting(ctx, "git_hosts", hs); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "settings.git_host", h.Name, map[bool]string{true: "enabled", false: "disabled"}[h.Enabled])
	writeJSON(w, http.StatusOK, s.gitHosts(ctx))
}
