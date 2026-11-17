package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ToftApp is a Toft app a project deploys to, on one of the installs an
// administrator listed.
type ToftApp struct {
	ProjectID string `json:"project_id"`
	InstallID string `json:"install_id"`
	App       string `json:"app"`
	// AppID is the app's id on Toft, or "" for a link made by typing the
	// slug that hasn't learned it yet.
	AppID   string    `json:"app_id,omitempty"`
	AddedAt time.Time `json:"added_at"`
	AddedBy string    `json:"added_by"`
}

// ErrLinked is an app already linked to a project.
var ErrLinked = errors.New("that app is already linked to a project")

func (s *Store) ToftApps(ctx context.Context, projectID string) ([]ToftApp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, install_id, app, app_id, added_at, added_by FROM project_toft_apps WHERE project_id = ? ORDER BY install_id, app`, projectID)
	return collect(rows, err, scanToftApp)
}

// AllToftApps is every link, for the installs page and for removing an install.
func (s *Store) AllToftApps(ctx context.Context) ([]ToftApp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, install_id, app, app_id, added_at, added_by FROM project_toft_apps ORDER BY install_id, app`)
	return collect(rows, err, scanToftApp)
}

func scanToftApp(r scanner) (ToftApp, error) {
	var a ToftApp
	var at int64
	err := r.Scan(&a.ProjectID, &a.InstallID, &a.App, &a.AppID, &at, &a.AddedBy)
	a.AddedAt = time.Unix(at, 0)
	return a, err
}

// ToftAppProject is the project an app is linked to. With the app's id it
// is the link bound to that id, or else a link by slug that has no id yet —
// never one bound to another app that once had the slug. Without an id (a
// link from a Toft that doesn't send one) the slug is all there is to go on.
func (s *Store) ToftAppProject(ctx context.Context, installID, appID, app string) (string, error) {
	var id string
	var err error
	if appID != "" {
		err = s.db.QueryRowContext(ctx, `SELECT project_id FROM project_toft_apps WHERE install_id = ? AND app_id = ?`, installID, appID).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return id, err
		}
		err = s.db.QueryRowContext(ctx, `SELECT project_id FROM project_toft_apps WHERE install_id = ? AND app = ? AND app_id = ''`, installID, app).Scan(&id)
		return id, notFound(err)
	}
	err = s.db.QueryRowContext(ctx, `SELECT project_id FROM project_toft_apps WHERE install_id = ? AND app = ? ORDER BY app_id = '' DESC, added_at DESC LIMIT 1`, installID, app).Scan(&id)
	return id, notFound(err)
}

func (s *Store) AddToftApp(ctx context.Context, a ToftApp) error {
	err := s.exec(ctx, `INSERT INTO project_toft_apps (project_id, install_id, app, app_id, added_at, added_by) VALUES (?, ?, ?, ?, ?, ?)`,
		a.ProjectID, a.InstallID, a.App, a.AppID, s.now().Unix(), a.AddedBy)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrLinked
	}
	return err
}

// BindToftApp records the id Toft gave a link's app, read with the person's
// own key, so a later app under the same slug isn't taken for it. A link
// already bound keeps its id; an app already bound to another link of the
// same id is left to that one.
func (s *Store) BindToftApp(ctx context.Context, projectID, installID, app, appID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE project_toft_apps SET app_id = ? WHERE project_id = ? AND install_id = ? AND app = ? AND app_id = ''`, appID, projectID, installID, app)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) RemoveToftApp(ctx context.Context, projectID, installID, app string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM project_toft_apps WHERE project_id = ? AND install_id = ? AND app = ?`, projectID, installID, app)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
