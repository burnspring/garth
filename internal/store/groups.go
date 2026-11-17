package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

type GroupMember struct {
	UserID      int64  `json:"-"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"` // manager | member
}

type GroupProject struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Access string `json:"access"` // owner | editor | viewer
}

type Group struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Source      string         `json:"source"` // local | oidc
	CreatedBy   string         `json:"created_by"`
	CreatedAt   time.Time      `json:"created_at"`
	Members     []GroupMember  `json:"members"`
	Projects    []GroupProject `json:"projects"`
	MyRole      string         `json:"my_role,omitempty"`
	// OrgWide groups are managed by every administrator, who also own the
	// projects the group owns. Only administrators set it.
	OrgWide bool `json:"org_wide"`
	// Tags an administrator attached, key to value.
	Tags map[string]string `json:"tags"`
	// Defaults for members, set by an administrator: the model a member's
	// session starts on and their own monthly and daily budgets, where the
	// person has none of their own.
	DefaultModel      string   `json:"default_model,omitempty"`
	MemberBudget      *float64 `json:"member_budget,omitempty"`
	MemberDailyBudget *float64 `json:"member_daily_budget,omitempty"`
}

var ErrGroupOwnsProjects = errors.New("the group owns projects; transfer them first")

func scanGroup(sc scanner, extra ...any) (Group, error) {
	var g Group
	var at int64
	var month, day sql.NullFloat64
	err := sc.Scan(append([]any{&g.ID, &g.Name, &g.Description, &g.Source, &g.CreatedBy, &at, &g.DefaultModel, &month, &day, &g.OrgWide}, extra...)...)
	g.CreatedAt = time.Unix(at, 0)
	g.MemberBudget, g.MemberDailyBudget = floatPtr(month), floatPtr(day)
	return g, err
}

const groupCols = `g.id, g.name, g.description, g.source, g.created_by, g.created_at, g.default_model, g.member_budget, g.member_daily_budget, g.org_wide`

// SetGroupDefaults sets what a group gives its members; a nil budget is none.
func (s *Store) SetGroupDefaults(ctx context.Context, id, model string, month, day *float64) error {
	return s.exec(ctx, `UPDATE groups SET default_model = ?, member_budget = ?, member_daily_budget = ? WHERE id = ?`, model, nullFloat(month), nullFloat(day), id)
}

// CreateGroup makes a group whose creator is its first manager.
func (s *Store) CreateGroup(ctx context.Context, g Group, creatorID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO groups (id, name, description, source, created_by, created_at, org_wide) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		g.ID, strings.TrimSpace(g.Name), strings.TrimSpace(g.Description), g.Source, g.CreatedBy, s.now().Unix(), g.OrgWide); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("there is already a group called %q", g.Name)
		}
		return err
	}
	if creatorID != 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role) VALUES (?, ?, 'manager')`, g.ID, creatorID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Group returns one group with its members and projects, and the caller's
// place in it.
func (s *Store) Group(ctx context.Context, id string, callerID int64) (Group, error) {
	g, err := scanGroup(s.db.QueryRowContext(ctx, `SELECT `+groupCols+` FROM groups g WHERE g.id = ?`, id))
	if err != nil {
		return g, notFound(err)
	}
	return g, s.fillGroup(ctx, &g, callerID)
}

func (s *Store) GroupByName(ctx context.Context, name string) (Group, error) {
	g, err := scanGroup(s.db.QueryRowContext(ctx, `SELECT `+groupCols+` FROM groups g WHERE g.name = ? COLLATE NOCASE`, name))
	return g, notFound(err)
}

func (s *Store) fillGroup(ctx context.Context, g *Group, callerID int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.username, u.display_name, gm.role FROM group_members gm JOIN users u ON u.id = gm.user_id
		WHERE gm.group_id = ? ORDER BY gm.role = 'manager' DESC, u.username`, g.ID)
	g.Members, err = collect(rows, err, func(sc scanner) (GroupMember, error) {
		var m GroupMember
		err := sc.Scan(&m.UserID, &m.Username, &m.DisplayName, &m.Role)
		return m, err
	})
	if err != nil {
		return err
	}
	for _, m := range g.Members {
		if m.UserID == callerID {
			g.MyRole = m.Role
		}
	}
	if g.Tags, err = s.GroupTags(ctx, g.ID); err != nil {
		return err
	}
	// Every administrator manages an org-wide group, member or not.
	if g.OrgWide && g.MyRole != "manager" {
		var admin bool
		if err := s.db.QueryRowContext(ctx, `SELECT admin FROM users WHERE id = ?`, callerID).Scan(&admin); err == nil && admin {
			g.MyRole = "manager"
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	rows, err = s.db.QueryContext(ctx, `SELECT p.id, p.name, 'owner' FROM projects p WHERE p.owner_group_id = ?
		UNION ALL SELECT p.id, p.name, pg.role FROM project_groups pg JOIN projects p ON p.id = pg.project_id
		WHERE pg.group_id = ? AND (pg.expires_at IS NULL OR pg.expires_at > ?) ORDER BY 2`, g.ID, g.ID, s.now().Unix())
	g.Projects, err = collect(rows, err, func(sc scanner) (GroupProject, error) {
		var p GroupProject
		err := sc.Scan(&p.ID, &p.Name, &p.Access)
		return p, err
	})
	return err
}

// Groups lists every group, filled, with the caller's place in each.
func (s *Store) Groups(ctx context.Context, callerID int64) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+groupCols+` FROM groups g ORDER BY g.name COLLATE NOCASE`)
	gs, err := collect(rows, err, func(sc scanner) (Group, error) { return scanGroup(sc) })
	if err != nil {
		return nil, err
	}
	for i := range gs {
		if err := s.fillGroup(ctx, &gs[i], callerID); err != nil {
			return nil, err
		}
	}
	return gs, nil
}

// UserGroups lists the groups a person is in, with their role in each.
func (s *Store) UserGroups(ctx context.Context, userID int64) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+groupCols+`, gm.role FROM groups g JOIN group_members gm ON gm.group_id = g.id WHERE gm.user_id = ? ORDER BY g.name`, userID)
	return collect(rows, err, func(sc scanner) (Group, error) {
		var role string
		g, err := scanGroup(sc, &role)
		g.MyRole = role
		return g, err
	})
}

func (s *Store) PatchGroup(ctx context.Context, id string, name, description *string) error {
	if name != nil {
		if err := s.exec(ctx, `UPDATE groups SET name = ? WHERE id = ?`, strings.TrimSpace(*name), id); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return fmt.Errorf("there is already a group called %q", *name)
			}
			return err
		}
	}
	if description != nil {
		return s.exec(ctx, `UPDATE groups SET description = ? WHERE id = ?`, strings.TrimSpace(*description), id)
	}
	return nil
}

// SetGroupMembers replaces the members. Names nobody has signed in as are
// created invited. A group keeps at least one manager, unless it is
// org-wide: the administrators manage that one.
func (s *Store) SetGroupMembers(ctx context.Context, id string, members []GroupMember) error {
	var orgWide bool
	if err := s.db.QueryRowContext(ctx, `SELECT org_wide FROM groups WHERE id = ?`, id).Scan(&orgWide); err != nil {
		return notFound(err)
	}
	managers := 0
	for _, m := range members {
		if m.Role != "manager" && m.Role != "member" {
			return fmt.Errorf("role %q: must be manager or member", m.Role)
		}
		if m.Role == "manager" {
			managers++
		}
	}
	if managers == 0 && !orgWide {
		return errors.New("a group needs at least one manager")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ?`, id); err != nil {
		return err
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, created_at, status) VALUES (?, ?, 'invited') ON CONFLICT(username) DO NOTHING`, m.Username, s.now().Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role) SELECT ?, id, ? FROM users WHERE username = ?
			ON CONFLICT DO UPDATE SET role = excluded.role`, id, m.Role, m.Username); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetGroupOrgWide turns org-wide on or off. Turning a local group off needs
// a manager of its own, or nobody but administrators could change it and they
// would lose its projects. A group from the identity provider is changed
// there and needs none.
func (s *Store) SetGroupOrgWide(ctx context.Context, id string, on bool) error {
	if !on {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM group_members WHERE group_id = ? AND role = 'manager')
			+ (SELECT COUNT(*) FROM groups WHERE id = ? AND source = 'oidc')`, id, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errors.New("make someone a manager of the group first: once it isn't org-wide, it needs one")
		}
	}
	return s.exec(ctx, `UPDATE groups SET org_wide = ? WHERE id = ?`, on, id)
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE owner_group_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrGroupOwnsProjects
	}
	return s.exec(ctx, `DELETE FROM groups WHERE id = ?`, id)
}

// GroupGrant is a group's access to a project.
type GroupGrant struct {
	GroupID   string     `json:"group_id"`
	Name      string     `json:"name"`
	Role      string     `json:"role"`
	Members   int        `json:"members"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (s *Store) ProjectGroups(ctx context.Context, projectID string) ([]GroupGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.name, pg.role, (SELECT COUNT(*) FROM group_members gm WHERE gm.group_id = g.id), pg.expires_at
		FROM project_groups pg JOIN groups g ON g.id = pg.group_id WHERE pg.project_id = ? AND (pg.expires_at IS NULL OR pg.expires_at > ?) ORDER BY g.name`, projectID, s.now().Unix())
	return collect(rows, err, func(sc scanner) (GroupGrant, error) {
		var g GroupGrant
		var exp sql.NullInt64
		err := sc.Scan(&g.GroupID, &g.Name, &g.Role, &g.Members, &exp)
		if exp.Valid {
			t := time.Unix(exp.Int64, 0)
			g.ExpiresAt = &t
		}
		return g, err
	})
}

// SetProjectGroups replaces the groups a project is shared with. The group
// that owns the project is never also granted it.
func (s *Store) SetProjectGroups(ctx context.Context, projectID string, grants []GroupGrant) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_groups WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	for _, g := range grants {
		if g.Role != RoleEditor && g.Role != RoleViewer {
			return fmt.Errorf("role %q: must be editor or viewer", g.Role)
		}
		var exp any
		if g.ExpiresAt != nil {
			if !g.ExpiresAt.After(s.now()) {
				return errors.New("a share can't end in the past")
			}
			exp = g.ExpiresAt.Unix()
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO project_groups (project_id, group_id, role, expires_at)
			SELECT ?, g.id, ?, ? FROM groups g JOIN projects p ON p.id = ? WHERE g.id = ? AND (p.owner_group_id IS NULL OR p.owner_group_id != g.id)`,
			projectID, g.Role, exp, projectID, g.GroupID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("no such group %q, or it already owns the project", g.GroupID)
		}
	}
	return tx.Commit()
}

// SyncOIDCGroups makes the person a member of exactly these identity
// provider groups, creating them (source oidc) as needed. Local groups are
// untouched.
func (s *Store) SyncOIDCGroups(ctx context.Context, userID int64, names []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE user_id = ? AND group_id IN (SELECT id FROM groups WHERE source = 'oidc')`, userID); err != nil {
		return err
	}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO groups (id, name, description, source, created_by, created_at) VALUES (?, ?, 'From the identity provider.', 'oidc', 'sign-in', ?)
			ON CONFLICT DO NOTHING`, oidcGroupID(n), n, s.now().Unix()); err != nil {
			return err
		}
		// Joined by name, not id: a group made before ids carried a hash
		// keeps the id it has (and the shares that name it).
		if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role) SELECT id, ?, 'member' FROM groups WHERE name = ? COLLATE NOCASE AND source = 'oidc'
			ON CONFLICT DO NOTHING`, userID, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// oidcGroupID is a readable id for an identity provider group, made unique
// by a hash of its exact name: eng.admins and eng-admins, or two non-ASCII
// names, must not become one group.
func oidcGroupID(name string) string {
	slug := strings.Trim(strings.ToLower(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, name)), "-")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	sum := sha256.Sum256([]byte(name))
	if slug == "" {
		return "oidc-" + hex.EncodeToString(sum[:6])
	}
	return "oidc-" + slug + "-" + hex.EncodeToString(sum[:6])
}

// EveryoneGroup is the group every active person is in, used to share a
// project with everyone when private projects are off.
const EveryoneGroup = "everyone"

func (s *Store) JoinEveryone(ctx context.Context, userID int64) error {
	if err := s.exec(ctx, `INSERT INTO groups (id, name, description, source, created_by, created_at) VALUES (?, 'Everyone', 'Everyone who can sign in.', 'local', 'garth', ?)
		ON CONFLICT DO NOTHING`, EveryoneGroup, s.now().Unix()); err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO group_members (group_id, user_id, role) VALUES (?, ?, 'member') ON CONFLICT DO NOTHING`, EveryoneGroup, userID)
}
