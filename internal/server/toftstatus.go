package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// The session's Toft panel shows each app the project is linked to on the
// session's install: where it is served, and how its last deploy went.
// Deploying and fixing a build are the agent's, from a prompt. Garth reads it with the key the session signed in with, as the
// person; without one there is nothing to read and the panel says so.

type toftAppStatus struct {
	App       string `json:"app"`
	InstallID string `json:"install_id"`
	Install   string `json:"install"`
	// Known is false when the app isn't on Toft yet (or the person can't see it).
	Known  bool   `json:"known"`
	URL    string `json:"url,omitempty"`
	Status string `json:"status,omitempty"` // the app's
	Deploy *struct {
		ID        string    `json:"id"`
		Status    string    `json:"status"` // pending | building | success | failed
		Branch    string    `json:"branch,omitempty"`
		CreatedAt time.Time `json:"created_at"`
	} `json:"deploy,omitempty"`
	Error string `json:"error,omitempty"`
}

type toftAppsOut struct {
	SignedIn bool            `json:"signed_in"`
	Install  string          `json:"install,omitempty"`
	Apps     []toftAppStatus `json:"apps"`
}

func (s *Server) sessionToftApps(w http.ResponseWriter, r *http.Request, u store.User) {
	x, err := s.store.Session(r.Context(), r.PathValue("id"))
	if err != nil || x.UserID != u.ID {
		fail(w, http.StatusNotFound, "no such session")
		return
	}
	ctx := r.Context()
	out := toftAppsOut{Apps: []toftAppStatus{}}
	inst, ok := s.toftInstallFor(ctx, x)
	if !ok {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Install = inst.Name
	k, _ := s.toftKeyFor(ctx, x, inst)
	out.SignedIn = k != nil
	links, _ := s.store.ToftApps(ctx, x.ProjectID)
	for _, l := range links {
		if l.InstallID != inst.ID {
			continue
		}
		st := toftAppStatus{App: l.App, InstallID: inst.ID, Install: inst.Name}
		if k != nil {
			id := s.readToftApp(ctx, inst.URL, k.Key, l.AppID, &st)
			// A link typed by slug learns its app's id the first time Toft
			// answers for it, so a later app under the slug isn't this one.
			if l.AppID == "" && id != "" {
				_, _ = s.store.BindToftApp(ctx, l.ProjectID, l.InstallID, l.App, id)
			}
		}
		out.Apps = append(out.Apps, st)
	}
	writeJSON(w, http.StatusOK, out)
}

// readToftApp fills st from Toft and answers the app's id: by id when the
// link has one (an app since deleted is unknown, whoever has its slug now),
// by slug otherwise.
func (s *Server) readToftApp(ctx context.Context, base, key, appID string, st *toftAppStatus) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	path := "/api/v1/apps/by-slug/" + url.PathEscape(st.App)
	if appID != "" {
		path = "/api/v1/apps/" + url.PathEscape(appID)
	}
	app, code, err := readToftAppPage(ctx, base, path, key)
	if code == http.StatusNotFound {
		return ""
	}
	if err != nil {
		st.Error = err.Error()
		return ""
	}
	st.Known, st.URL, st.Status = true, app.PublicURL, app.Status
	if app.ID == "" {
		return ""
	}
	// Toft says when a deploy started (none yet: queued), not when its row
	// was made.
	var deps []struct {
		ID        string     `json:"id"`
		Status    string     `json:"status"`
		Branch    string     `json:"branch"`
		StartedAt *time.Time `json:"started_at"`
	}
	if _, err := toftCall(ctx, "GET", base, "/api/v1/apps/"+url.PathEscape(app.ID)+"/deployments", key, nil, &deps); err != nil {
		st.Error = err.Error()
		return app.ID
	}
	if len(deps) == 0 {
		return app.ID
	}
	last := deps[0]
	for _, d := range deps[1:] {
		switch {
		case d.StartedAt == nil && last.StartedAt != nil:
			last = d
		case d.StartedAt != nil && last.StartedAt != nil && d.StartedAt.After(*last.StartedAt):
			last = d
		}
	}
	var at time.Time
	if last.StartedAt != nil {
		at = *last.StartedAt
	}
	st.Deploy = &struct {
		ID        string    `json:"id"`
		Status    string    `json:"status"`
		Branch    string    `json:"branch,omitempty"`
		CreatedAt time.Time `json:"created_at"`
	}{ID: last.ID, Status: last.Status, Branch: last.Branch, CreatedAt: at}
	return app.ID
}

// toftAppRow is what Garth reads of an app on Toft.
type toftAppRow struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Status    string `json:"status"`
	PublicURL string `json:"public_url"`
}

// readToftAppPage reads an app's page (by id or by slug). Toft answers
// {"app": {…}, …}; a bare app is taken too.
func readToftAppPage(ctx context.Context, base, path, key string) (toftAppRow, int, error) {
	var page struct {
		App *toftAppRow `json:"app"`
	}
	var raw json.RawMessage
	code, err := toftCall(ctx, "GET", base, path, key, nil, &raw)
	if err != nil {
		return toftAppRow{}, code, err
	}
	if err := json.Unmarshal(raw, &page); err == nil && page.App != nil {
		return *page.App, code, nil
	}
	var bare toftAppRow
	if err := json.Unmarshal(raw, &bare); err != nil {
		return bare, code, err
	}
	return bare, code, nil
}
