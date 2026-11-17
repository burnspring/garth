package server

import (
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// An org-wide group is managed by every administrator, who also own its
// projects; only administrators make a group org-wide, and the rights follow
// the admin flag, not a copy of it.
func TestOrgWideGroups(t *testing.T) {
	h := newHarness(t)
	h.st.SetAdmins(t.Context(), []string{"ada"})
	root, ada, dana, bob := h.as("root"), h.as("ada"), h.as("dana"), h.as("bob")

	// Only administrators make one, at creation or later.
	dana.must(403, "POST", "/api/groups", map[string]any{"name": "Platform", "org_wide": true}, nil)
	var mine store.Group
	dana.must(201, "POST", "/api/groups", map[string]any{"name": "Dana's"}, &mine)
	dana.must(403, "PATCH", "/api/groups/"+mine.ID, map[string]any{"org_wide": true}, nil)

	var g store.Group
	root.must(201, "POST", "/api/groups", map[string]any{"name": "Platform", "org_wide": true}, &g)
	if !g.OrgWide {
		t.Fatalf("created = %+v", g)
	}
	// Another administrator, not a member, manages it.
	ada.must(200, "GET", "/api/groups/"+g.ID, nil, &g)
	if g.MyRole != "manager" {
		t.Fatalf("ada's role = %q", g.MyRole)
	}
	// With no manager of its own, administrators still manage it.
	root.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "dana", "role": "member"}}}, &g)

	// A project it owns: every administrator owns it, members edit, others nothing.
	pid := root.project("Org policy")
	root.must(200, "POST", "/api/projects/"+pid+"/transfer", map[string]string{"group_id": g.ID}, nil)
	var p struct{ Project projectOut }
	ada.must(200, "GET", "/api/projects/"+pid, nil, &p)
	if p.Project.Role != store.RoleOwner {
		t.Fatalf("ada's role on the project = %q", p.Project.Role)
	}
	dana.must(200, "GET", "/api/projects/"+pid, nil, &p)
	if p.Project.Role != store.RoleEditor {
		t.Fatalf("dana's role on the project = %q", p.Project.Role)
	}
	bob.must(404, "GET", "/api/projects/"+pid, nil, nil)

	// A manager who isn't an administrator can't turn it off or delete it.
	root.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "dana", "role": "manager"}}}, nil)
	dana.must(403, "PATCH", "/api/groups/"+g.ID, map[string]any{"org_wide": false}, nil)
	dana.must(403, "DELETE", "/api/groups/"+g.ID, nil, nil)

	// No longer an administrator, no longer an owner.
	root.must(200, "PATCH", "/api/admin/users/ada", map[string]any{"admin": false}, nil)
	ada.must(404, "GET", "/api/projects/"+pid, nil, nil)

	// Off: needs a manager of its own, which dana is; then administrators
	// are owners no more.
	root.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"org_wide": false}, &g)
	if g.OrgWide {
		t.Fatalf("still org-wide: %+v", g)
	}
	root.must(200, "GET", "/api/projects/"+pid, nil, &p)
	if p.Project.Role == store.RoleOwner {
		t.Fatalf("root still owns it")
	}

	// Turning off with no manager is refused.
	var g2 store.Group
	root.must(201, "POST", "/api/groups", map[string]any{"name": "Security", "org_wide": true}, &g2)
	root.must(200, "PATCH", "/api/groups/"+g2.ID, map[string]any{"members": []map[string]string{{"username": "bob", "role": "member"}}}, nil)
	root.must(400, "PATCH", "/api/groups/"+g2.ID, map[string]any{"org_wide": false}, nil)
}
