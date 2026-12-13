package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Project struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	OwnerID       int64     `json:"owner_id"`
	Owner         string    `json:"owner"` // the owner's username, or the owning group's name
	UpstreamURL   string    `json:"upstream_url,omitempty"`
	DefaultBranch string    `json:"default_branch"`
	CreatedAt     time.Time `json:"created_at"`
	// Role is the caller's role, filled by queries that take a user.
	Role string `json:"role,omitempty"`
	// Shared is true when anyone besides the owner has access.
	Shared bool `json:"shared"`

	// Settings, served by the project settings endpoint, not the list.
	Description             string   `json:"-"`
	DefaultModel            string   `json:"-"`
	MonthlyBudget           *float64 `json:"-"`
	DailyBudget             *float64 `json:"-"`
	FetchRepos              []string `json:"-"`
	TemplateID              string   `json:"-"`
	OwnerGroupID            string   `json:"-"`
	OwnerGroupName          string   `json:"-"`
	OwnerMergesInstructions bool     `json:"-"`
	ToftInstall             string   `json:"-"`
	// ArchivedAt is when the project was put away: still readable, no new
	// sessions, out of the project list until someone looks for it.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

type Member struct {
	UserID    int64      `json:"user_id"`
	Username  string     `json:"username"`
	Role      string     `json:"role"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	AddedBy   string     `json:"-"`
}

func (s *Store) CreateProject(ctx context.Context, p Project) error {
	repos, _ := json.Marshal(nonNil(p.FetchRepos))
	return s.exec(ctx, `INSERT INTO projects (id, name, owner_id, upstream_url, default_branch, created_at, description, template_id, fetch_repos, owner_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.OwnerID, p.UpstreamURL, p.DefaultBranch, s.now().Unix(), p.Description, p.TemplateID, string(repos), nullString(p.OwnerGroupID))
}

func nonNil(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// DeleteProject removes a project, keeping its name and owner in
// deleted_projects for the spend reports.
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	if err := s.exec(ctx, `INSERT OR REPLACE INTO deleted_projects (id, name, owner, owner_is_group, deleted_at)
		SELECT p.id, p.name,
		       COALESCE((SELECT g.name FROM groups g WHERE g.id = p.owner_group_id), (SELECT u.username FROM users u WHERE u.id = p.owner_id), ''),
		       p.owner_group_id IS NOT NULL, ?
		FROM projects p WHERE p.id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	return s.exec(ctx, `DELETE FROM projects WHERE id = ?`, id)
}

// ProjectLabel is a project's name and owner for a report, deleted or not.
type ProjectLabel struct {
	Name         string
	Owner        string
	OwnerIsGroup bool
	Deleted      bool
}

// ProjectLabels names every project that has existed: the ones here, then
// the deleted ones.
func (s *Store) ProjectLabels(ctx context.Context) (map[string]ProjectLabel, error) {
	out := map[string]ProjectLabel{}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.name,
		COALESCE((SELECT g.name FROM groups g WHERE g.id = p.owner_group_id), (SELECT u.username FROM users u WHERE u.id = p.owner_id), ''),
		p.owner_group_id IS NOT NULL, 0 FROM projects p
		UNION ALL SELECT id, name, owner, owner_is_group, 1 FROM deleted_projects`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var l ProjectLabel
		if err := rows.Scan(&id, &l.Name, &l.Owner, &l.OwnerIsGroup, &l.Deleted); err != nil {
			return nil, err
		}
		if _, live := out[id]; !live {
			out[id] = l
		}
	}
	return out, rows.Err()
}

// roleExpr is the caller's role on project p, computed in one place:
//
//   - owner: the person who owns it, or a manager of the group that owns it,
//     or any administrator when that group is org-wide;
//   - editor: a direct share, a group grant, or membership of the owning group;
//   - viewer: a direct or group share as viewer, or anyone signed in when it
//     is the org policy project (everyone may read what their agent follows);
//
// the strongest wins, and a share past its end date counts for nothing.
const roleExpr = `CASE
  WHEN (p.owner_group_id IS NULL AND p.owner_id = :uid)
    OR (p.owner_group_id IS NOT NULL AND EXISTS (SELECT 1 FROM group_members og WHERE og.group_id = p.owner_group_id AND og.user_id = :uid AND og.role = 'manager'))
    OR (p.owner_group_id IS NOT NULL AND EXISTS (SELECT 1 FROM groups owg WHERE owg.id = p.owner_group_id AND owg.org_wide = 1)
        AND EXISTS (SELECT 1 FROM users au WHERE au.id = :uid AND au.admin = 1))
    THEN 'owner'
  WHEN EXISTS (SELECT 1 FROM members m WHERE m.project_id = p.id AND m.user_id = :uid AND m.role = 'editor' AND (m.expires_at IS NULL OR m.expires_at > :now))
    OR EXISTS (SELECT 1 FROM project_groups pg JOIN group_members gm ON gm.group_id = pg.group_id
               WHERE pg.project_id = p.id AND gm.user_id = :uid AND pg.role = 'editor' AND (pg.expires_at IS NULL OR pg.expires_at > :now))
    OR (p.owner_group_id IS NOT NULL AND EXISTS (SELECT 1 FROM group_members og WHERE og.group_id = p.owner_group_id AND og.user_id = :uid))
    THEN 'editor'
  WHEN EXISTS (SELECT 1 FROM members m WHERE m.project_id = p.id AND m.user_id = :uid AND (m.expires_at IS NULL OR m.expires_at > :now))
    OR EXISTS (SELECT 1 FROM project_groups pg JOIN group_members gm ON gm.group_id = pg.group_id
               WHERE pg.project_id = p.id AND gm.user_id = :uid AND (pg.expires_at IS NULL OR pg.expires_at > :now))
    OR p.id = (SELECT json_extract(st.value, '$') FROM settings st WHERE st.key = 'org_policy_project')
    THEN 'viewer'
END`

// implicitPolicyRead is whether a viewer's only way to the project is its
// being the org policy project.
const implicitPolicyRead = `(p.id = (SELECT json_extract(st.value, '$') FROM settings st WHERE st.key = 'org_policy_project')
  AND NOT (p.owner_group_id IS NULL AND p.owner_id = :uid)
  AND NOT EXISTS (SELECT 1 FROM members m WHERE m.project_id = p.id AND m.user_id = :uid AND (m.expires_at IS NULL OR m.expires_at > :now))
  AND NOT EXISTS (SELECT 1 FROM project_groups pg JOIN group_members gm ON gm.group_id = pg.group_id
                  WHERE pg.project_id = p.id AND gm.user_id = :uid AND (pg.expires_at IS NULL OR pg.expires_at > :now))
  AND NOT (p.owner_group_id IS NOT NULL AND EXISTS (SELECT 1 FROM group_members og WHERE og.group_id = p.owner_group_id AND og.user_id = :uid))
  AND NOT (p.owner_group_id IS NOT NULL AND EXISTS (SELECT 1 FROM groups owg WHERE owg.id = p.owner_group_id AND owg.org_wide = 1)
           AND EXISTS (SELECT 1 FROM users au WHERE au.id = :uid AND au.admin = 1)))`

const projectCols = `p.id, p.name, p.owner_id, COALESCE(g.name, u.username), p.upstream_url, p.default_branch, p.created_at,
  EXISTS (SELECT 1 FROM members m2 WHERE m2.project_id = p.id AND (m2.expires_at IS NULL OR m2.expires_at > :now))
    OR EXISTS (SELECT 1 FROM project_groups pg2 WHERE pg2.project_id = p.id AND (pg2.expires_at IS NULL OR pg2.expires_at > :now))
    OR p.owner_group_id IS NOT NULL,
  p.description, p.default_model, p.monthly_budget, p.daily_budget, p.fetch_repos, p.template_id,
  COALESCE(p.owner_group_id, ''), COALESCE(g.name, ''), p.owner_merges_instructions, p.toft_install, p.archived_at`

const projectFrom = `FROM projects p JOIN users u ON u.id = p.owner_id LEFT JOIN groups g ON g.id = p.owner_group_id`

func scanProject(sc scanner, withRole bool) (Project, error) {
	var p Project
	var created int64
	var monthly, daily sql.NullFloat64
	var repos string
	var archived sql.NullInt64
	dest := []any{&p.ID, &p.Name, &p.OwnerID, &p.Owner, &p.UpstreamURL, &p.DefaultBranch, &created, &p.Shared,
		&p.Description, &p.DefaultModel, &monthly, &daily, &repos, &p.TemplateID, &p.OwnerGroupID, &p.OwnerGroupName, &p.OwnerMergesInstructions, &p.ToftInstall, &archived}
	var role sql.NullString
	if withRole {
		dest = append(dest, &role)
	}
	if err := sc.Scan(dest...); err != nil {
		return p, err
	}
	p.CreatedAt = time.Unix(created, 0)
	if archived.Valid {
		t := time.Unix(archived.Int64, 0)
		p.ArchivedAt = &t
	}
	p.Role = role.String
	p.MonthlyBudget, p.DailyBudget = floatPtr(monthly), floatPtr(daily)
	_ = json.Unmarshal([]byte(repos), &p.FetchRepos)
	p.FetchRepos = nonNil(p.FetchRepos)
	return p, nil
}

func scanProjectRole(sc scanner) (Project, error) { return scanProject(sc, true) }
func scanProjectBare(sc scanner) (Project, error) { return scanProject(sc, false) }

func (s *Store) nowArg() sql.NamedArg { return sql.Named("now", s.now().Unix()) }

// ProjectsFor lists every project the user can reach, with their role.
//
// The org policy project is readable by everyone signed in, so anyone can
// look at the baseline their sessions follow (the session's Instructions
// panel links to it), but it is listed only for those it is shared with or
// who own it: for everyone else it isn't a project they work in.
func (s *Store) ProjectsFor(ctx context.Context, userID int64) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT `+projectCols+`, `+roleExpr+` AS role `+projectFrom+` WHERE NOT `+implicitPolicyRead+`) WHERE role IS NOT NULL ORDER BY name COLLATE NOCASE`,
		sql.Named("uid", userID), s.nowArg())
	return collect(rows, err, scanProjectRole)
}

// ProjectFor returns the project and the user's role on it; ErrNotFound when
// the user has no role, so a private project and a missing one look the same.
func (s *Store) ProjectFor(ctx context.Context, id string, userID int64) (Project, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+projectCols+`, `+roleExpr+` AS role `+projectFrom+` WHERE p.id = :id`,
		sql.Named("id", id), sql.Named("uid", userID), s.nowArg())
	p, err := scanProject(row, true)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && p.Role == "") {
		return Project{}, ErrNotFound
	}
	return p, err
}

func (s *Store) Project(ctx context.Context, id string) (Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectCols+` `+projectFrom+` WHERE p.id = :id`, sql.Named("id", id), s.nowArg()), false)
	return p, notFound(err)
}

// AllProjects is every project, for administrators.
func (s *Store) AllProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectCols+` `+projectFrom+` ORDER BY p.name COLLATE NOCASE`, s.nowArg())
	return collect(rows, err, scanProjectBare)
}

// ProjectPatch is a partial update of a project's settings. A budget below
// zero clears it.
type ProjectPatch struct {
	Name                    *string
	Description             *string
	DefaultBranch           *string
	DefaultModel            *string
	MonthlyBudget           *float64
	DailyBudget             *float64
	FetchRepos              *[]string
	TemplateID              *string
	OwnerMergesInstructions *bool
	ToftInstall             *string
}

func (s *Store) PatchProject(ctx context.Context, id string, p ProjectPatch) error {
	set, args := []string{}, []any{}
	add := func(col string, v any) {
		set = append(set, col+" = ?")
		args = append(args, v)
	}
	if p.Name != nil {
		add("name", strings.TrimSpace(*p.Name))
	}
	if p.Description != nil {
		add("description", strings.TrimSpace(*p.Description))
	}
	if p.DefaultBranch != nil {
		add("default_branch", *p.DefaultBranch)
	}
	if p.DefaultModel != nil {
		add("default_model", *p.DefaultModel)
	}
	if p.TemplateID != nil {
		add("template_id", *p.TemplateID)
	}
	if p.ToftInstall != nil {
		add("toft_install", *p.ToftInstall)
	}
	if p.OwnerMergesInstructions != nil {
		add("owner_merges_instructions", *p.OwnerMergesInstructions)
	}
	if p.FetchRepos != nil {
		b, _ := json.Marshal(nonNil(*p.FetchRepos))
		add("fetch_repos", string(b))
	}
	for col, v := range map[string]*float64{"monthly_budget": p.MonthlyBudget, "daily_budget": p.DailyBudget} {
		if v == nil {
			continue
		}
		if *v < 0 {
			add(col, nil)
		} else {
			add(col, *v)
		}
	}
	if len(set) == 0 {
		return nil
	}
	args = append(args, id)
	return s.exec(ctx, `UPDATE projects SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...)
}

// TransferProject hands the project to a person (groupID "") or a group.
// The person is recorded as owner_id either way: for a group-owned project
// it is who transferred it, kept so the history reads.
func (s *Store) TransferProject(ctx context.Context, id string, ownerID int64, groupID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE projects SET owner_id = ?, owner_group_id = ? WHERE id = ?`, ownerID, nullString(groupID), id); err != nil {
		return err
	}
	// The new owner no longer needs a share of their own.
	if groupID == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE project_id = ? AND user_id = ?`, id, ownerID); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `DELETE FROM project_groups WHERE project_id = ? AND group_id = ?`, id, groupID); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- direct shares ----

func (s *Store) Members(ctx context.Context, projectID string) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.user_id, u.username, m.role, m.expires_at, m.added_by FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = ? AND (m.expires_at IS NULL OR m.expires_at > ?) ORDER BY u.username`, projectID, s.now().Unix())
	return collect(rows, err, func(sc scanner) (Member, error) {
		var m Member
		var exp sql.NullInt64
		err := sc.Scan(&m.UserID, &m.Username, &m.Role, &exp, &m.AddedBy)
		if exp.Valid {
			t := time.Unix(exp.Int64, 0)
			m.ExpiresAt = &t
		}
		return m, err
	})
}

// SetMembers replaces the direct shares. Usernames that have never signed
// in are created as invited, so a project can be shared before a teammate's
// first visit. The owner listing themselves is ignored, unless a group owns
// the project: then the recorded owner is no owner and may be shared with. addedBy is kept for
// a share that is new, and the "shared by" the list shows.
func (s *Store) SetMembers(ctx context.Context, projectID string, ownerID int64, members []Member, addedBy ...string) error {
	by := ""
	if len(addedBy) > 0 {
		by = addedBy[0]
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var groupOwned bool
	if err := tx.QueryRowContext(ctx, `SELECT owner_group_id IS NOT NULL FROM projects WHERE id = ?`, projectID).Scan(&groupOwned); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	prev := map[int64]string{}
	rows, err := tx.QueryContext(ctx, `SELECT user_id, added_by FROM members WHERE project_id = ?`, projectID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var a string
		if err := rows.Scan(&id, &a); err != nil {
			rows.Close()
			return err
		}
		prev[id] = a
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	for _, m := range members {
		if m.Role != RoleEditor && m.Role != RoleViewer {
			return fmt.Errorf("role %q: must be editor or viewer", m.Role)
		}
		if m.ExpiresAt != nil && !m.ExpiresAt.After(s.now()) {
			return fmt.Errorf("the share with %s ends in the past", m.Username)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, created_at, status) VALUES (?, ?, 'invited') ON CONFLICT(username) DO NOTHING`, m.Username, s.now().Unix()); err != nil {
			return err
		}
		var uid int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, m.Username).Scan(&uid); err != nil {
			return err
		}
		if uid == ownerID && !groupOwned {
			continue
		}
		who := by
		if a, ok := prev[uid]; ok && a != "" {
			who = a
		}
		var exp any
		if m.ExpiresAt != nil {
			exp = m.ExpiresAt.Unix()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO members (project_id, user_id, role, expires_at, added_by) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET role = excluded.role, expires_at = excluded.expires_at`, projectID, uid, m.Role, exp, who); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneShares deletes direct and group shares that ended.
func (s *Store) PruneShares(ctx context.Context) error {
	now := s.now().Unix()
	if err := s.exec(ctx, `DELETE FROM members WHERE expires_at IS NOT NULL AND expires_at <= ?`, now); err != nil {
		return err
	}
	return s.exec(ctx, `DELETE FROM project_groups WHERE expires_at IS NOT NULL AND expires_at <= ?`, now)
}

// ---- how a project reaches a person, favorites, last opened ----

// Via is why a person can see a project.
type Via struct {
	Kind      string     `json:"kind"` // own | group | direct
	Group     string     `json:"group,omitempty"`
	GroupID   string     `json:"group_id,omitempty"`
	SharedBy  string     `json:"shared_by,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Reach is, for each project the person can see, how it reaches them,
// whether they starred it, and when they last opened it.
type Reach struct {
	Via        Via
	Favorite   bool
	LastOpened *time.Time
}

func (s *Store) ReachFor(ctx context.Context, userID int64) (map[string]Reach, error) {
	now := s.now().Unix()
	out := map[string]Reach{}
	set := func(id string, f func(*Reach)) {
		r := out[id]
		f(&r)
		out[id] = r
	}
	// Direct shares first, then groups, then ownership: the last write wins,
	// so the strongest reason is the one shown.
	rows, err := s.db.QueryContext(ctx, `SELECT m.project_id, COALESCE(NULLIF(m.added_by, ''), ou.username), m.expires_at
		FROM members m JOIN projects p ON p.id = m.project_id JOIN users ou ON ou.id = p.owner_id
		WHERE m.user_id = ? AND (m.expires_at IS NULL OR m.expires_at > ?)`, userID, now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, by string
		var exp sql.NullInt64
		if err := rows.Scan(&id, &by, &exp); err != nil {
			rows.Close()
			return nil, err
		}
		v := Via{Kind: "direct", SharedBy: by}
		if exp.Valid {
			t := time.Unix(exp.Int64, 0)
			v.ExpiresAt = &t
		}
		set(id, func(r *Reach) { r.Via = v })
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT pg.project_id, g.id, g.name, pg.expires_at FROM project_groups pg
		JOIN groups g ON g.id = pg.group_id JOIN group_members gm ON gm.group_id = g.id
		WHERE gm.user_id = ? AND (pg.expires_at IS NULL OR pg.expires_at > ?)
		UNION ALL
		SELECT p.id, g.id, g.name, NULL FROM projects p JOIN groups g ON g.id = p.owner_group_id JOIN group_members gm ON gm.group_id = g.id
		WHERE gm.user_id = ?`, userID, now, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, gid, gname string
		var exp sql.NullInt64
		if err := rows.Scan(&id, &gid, &gname, &exp); err != nil {
			rows.Close()
			return nil, err
		}
		v := Via{Kind: "group", Group: gname, GroupID: gid}
		if exp.Valid {
			t := time.Unix(exp.Int64, 0)
			v.ExpiresAt = &t
		}
		set(id, func(r *Reach) {
			// A permanent reason beats one that ends.
			if r.Via.Kind == "group" && r.Via.ExpiresAt == nil {
				return
			}
			r.Via = v
		})
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT id FROM projects WHERE owner_id = ? AND owner_group_id IS NULL`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		set(id, func(r *Reach) { r.Via = Via{Kind: "own"} })
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT project_id FROM favorites WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		set(id, func(r *Reach) { r.Favorite = true })
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT project_id, at FROM project_opens WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		t := time.Unix(at, 0)
		set(id, func(r *Reach) { r.LastOpened = &t })
	}
	return out, rows.Err()
}

func (s *Store) SetFavorite(ctx context.Context, userID int64, projectID string, on bool) error {
	if on {
		return s.exec(ctx, `INSERT INTO favorites (user_id, project_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, userID, projectID)
	}
	return s.exec(ctx, `DELETE FROM favorites WHERE user_id = ? AND project_id = ?`, userID, projectID)
}

func (s *Store) TouchProject(ctx context.Context, userID int64, projectID string) error {
	return s.exec(ctx, `INSERT INTO project_opens (user_id, project_id, at) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET at = excluded.at`, userID, projectID, s.now().Unix())
}

// ---- variables ----

// ProjectVar is a variable sessions on the project get. A secret's Value is
// sealed by the caller and never returned to a browser; Hosts are the only
// destinations the pod listener adds it to.
type ProjectVar struct {
	Name      string    `json:"name"`
	Secret    bool      `json:"secret"`
	Value     string    `json:"value,omitempty"`
	Hosts     []string  `json:"hosts"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

func (s *Store) ProjectVars(ctx context.Context, projectID string) ([]ProjectVar, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, secret, value, hosts, updated_at, updated_by FROM project_vars WHERE project_id = ? ORDER BY name`, projectID)
	return collect(rows, err, func(sc scanner) (ProjectVar, error) {
		var v ProjectVar
		var hosts string
		var at int64
		err := sc.Scan(&v.Name, &v.Secret, &v.Value, &hosts, &at, &v.UpdatedBy)
		_ = json.Unmarshal([]byte(hosts), &v.Hosts)
		v.Hosts = nonNil(v.Hosts)
		v.UpdatedAt = time.Unix(at, 0)
		return v, err
	})
}

// SecretBinding is a project secret and the hosts it is bound to.
type SecretBinding struct {
	ProjectID, Project, Name string
	Hosts                    []string
}

// SecretBindings lists every project secret, for the hosts they wait on.
func (s *Store) SecretBindings(ctx context.Context) ([]SecretBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.project_id, p.name, v.name, v.hosts FROM project_vars v JOIN projects p ON p.id = v.project_id WHERE v.secret = 1 ORDER BY p.name, v.name`)
	return collect(rows, err, func(sc scanner) (SecretBinding, error) {
		var b SecretBinding
		var hosts string
		err := sc.Scan(&b.ProjectID, &b.Project, &b.Name, &hosts)
		_ = json.Unmarshal([]byte(hosts), &b.Hosts)
		return b, err
	})
}

func (s *Store) PutProjectVar(ctx context.Context, projectID string, v ProjectVar) error {
	hosts, _ := json.Marshal(nonNil(v.Hosts))
	return s.exec(ctx, `INSERT INTO project_vars (project_id, name, secret, value, hosts, updated_at, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET secret = excluded.secret, value = excluded.value, hosts = excluded.hosts, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		projectID, v.Name, v.Secret, v.Value, string(hosts), s.now().Unix(), v.UpdatedBy)
}

func (s *Store) DeleteProjectVar(ctx context.Context, projectID, name string) error {
	return s.exec(ctx, `DELETE FROM project_vars WHERE project_id = ? AND name = ?`, projectID, name)
}

// ProjectStat is what the administrators' project list counts.
type ProjectStat struct {
	People, Groups, Sessions30d, Live int
	LastActivity                      time.Time
}

func (s *Store) ProjectStats(ctx context.Context, since time.Time) (map[string]ProjectStat, error) {
	now := s.now().Unix()
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,
		(SELECT COUNT(*) FROM members m WHERE m.project_id = p.id AND (m.expires_at IS NULL OR m.expires_at > ?)) + 1,
		(SELECT COUNT(*) FROM project_groups pg WHERE pg.project_id = p.id AND (pg.expires_at IS NULL OR pg.expires_at > ?)) + (p.owner_group_id IS NOT NULL),
		(SELECT COUNT(*) FROM sessions x WHERE x.project_id = p.id AND x.created_at >= ?),
		(SELECT COUNT(*) FROM sessions x WHERE x.project_id = p.id AND x.state IN ('starting','running')),
		COALESCE((SELECT MAX(x.last_activity) FROM sessions x WHERE x.project_id = p.id), 0)
		FROM projects p`, now, now, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProjectStat{}
	for rows.Next() {
		var id string
		var st ProjectStat
		var last int64
		if err := rows.Scan(&id, &st.People, &st.Groups, &st.Sessions30d, &st.Live, &last); err != nil {
			return nil, err
		}
		st.LastActivity = unixOrZero(last)
		out[id] = st
	}
	return out, rows.Err()
}

// SetArchived puts a project away or brings it back.
func (s *Store) SetArchived(ctx context.Context, id string, on bool) error {
	if on {
		return s.exec(ctx, `UPDATE projects SET archived_at = ? WHERE id = ?`, s.now().Unix(), id)
	}
	return s.exec(ctx, `UPDATE projects SET archived_at = NULL WHERE id = ?`, id)
}
