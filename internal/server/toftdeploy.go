package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// A deploy from a session links the app to the session's project. Garth
// marks every request a session's toft makes with garthDeployHeader, which
// is how Toft knows the app came from Garth and offers Open in Garth on its
// page; when such a deploy is accepted, Garth records the app under the
// project, keyed by its id, so that link finds its way back here.
const garthDeployHeader = "X-Garth-Deploy"

// toftDeployRoute is a request that creates an app or deploys one.
var toftDeployRoute = regexp.MustCompile(`^/api/v1/apps(/upload|/[^/]+/(deploy|upload))$`)

// deployedApp is the app a deploy's answer names: {app, deployment} for one
// that created it, a deployment (app_id at its top) for one that didn't.
func deployedApp(body []byte) (id, slug string) {
	var b struct {
		App *struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"app"`
		AppID string `json:"app_id"`
	}
	if json.Unmarshal(body, &b) != nil {
		return "", ""
	}
	if b.App != nil {
		return b.App.ID, b.App.Slug
	}
	return b.AppID, ""
}

// noteDeploy reads an accepted deploy's answer — putting it back for the
// session — and links its app to the session's project.
func (s *Server) noteDeploy(resp *http.Response, x store.Session, inst ToftInstall, key string) {
	if resp.Request.Method != http.MethodPost || resp.StatusCode/100 != 2 || !toftDeployRoute.MatchString(resp.Request.URL.Path) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), resp.Body), resp.Body}
	if err != nil {
		return
	}
	id, slug := deployedApp(body)
	if id == "" || !toftAppID.MatchString(id) {
		return
	}
	go s.linkDeployed(x, inst, key, id, slug)
}

func (s *Server) linkDeployed(x store.Session, inst ToftInstall, key, id, slug string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if slug == "" {
		app, _, err := readToftAppPage(ctx, inst.URL, "/api/v1/apps/"+url.PathEscape(id), key)
		if err != nil {
			slog.Warn("toft: reading a deployed app", "session", x.ID, "app", id, "err", err)
			return
		}
		slug = app.Slug
	}
	if !toftSlug.MatchString(slug) {
		return
	}
	// A link the owner typed by slug learns the id; otherwise a new one.
	if bound, err := s.store.BindToftApp(ctx, x.ProjectID, inst.ID, slug, id); err != nil || bound {
		return
	}
	err := s.store.AddToftApp(ctx, store.ToftApp{ProjectID: x.ProjectID, InstallID: inst.ID, App: slug, AppID: id, AddedBy: x.Username})
	if errors.Is(err, store.ErrLinked) {
		return // this project's already, or another's: that one keeps it
	}
	if err != nil {
		slog.Warn("toft: linking a deployed app", "session", x.ID, "app", id, "err", err)
		return
	}
	if p, err := s.store.Project(ctx, x.ProjectID); err == nil {
		if p.ToftInstall == "" {
			iid := inst.ID
			_ = s.store.PatchProject(ctx, p.ID, store.ProjectPatch{ToftInstall: &iid})
		}
		_ = s.store.Audit(ctx, x.Username, "project.toft_link", p.Name, inst.Name+": "+slug+" (deployed from session "+x.ID+")")
	}
}
