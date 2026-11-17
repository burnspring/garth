package server

import (
	"strings"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

func TestGroupsGrantsTransferAndExpiry(t *testing.T) {
	h := newHarness(t)
	dana, bob, carol := h.as("dana"), h.as("bob"), h.as("carol")
	pid := dana.project("Warehouse")
	carol.must(404, "GET", "/api/projects/"+pid, nil, nil)

	var g store.Group
	dana.must(201, "POST", "/api/groups", map[string]string{"name": "Data platform"}, &g)
	if g.MyRole != "manager" || len(g.Members) != 1 {
		t.Fatalf("new group = %+v", g)
	}
	dana.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "dana", "role": "manager"}, {"username": "carol", "role": "member"}}}, &g)
	bob.must(403, "PATCH", "/api/groups/"+g.ID, map[string]any{"name": "mine"}, nil)
	dana.must(400, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "carol", "role": "member"}}}, nil)

	// A group grant reaches carol, as a viewer.
	dana.must(200, "PUT", "/api/projects/"+pid+"/groups", []map[string]string{{"group_id": g.ID, "role": "viewer"}}, nil)
	var list []projectOut
	carol.must(200, "GET", "/api/projects", nil, &list)
	if len(list) != 1 || list[0].Role != "viewer" || list[0].Via.Kind != "group" || list[0].Via.Group != "Data platform" {
		t.Fatalf("carol's list = %+v", list)
	}
	carol.must(403, "POST", "/api/projects/"+pid+"/sessions", nil, nil)

	// A temporary direct share ends.
	soon := time.Now().Add(time.Hour)
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]any{{"username": "bob", "role": "editor", "expires_at": soon}}, nil)
	bob.must(200, "GET", "/api/projects", nil, &list)
	if len(list) != 1 || list[0].Via.SharedBy != "dana" || list[0].Via.ExpiresAt == nil {
		t.Fatalf("bob's list = %+v", list)
	}
	h.st.SetClock(func() time.Time { return time.Now().Add(2 * time.Hour) })
	bob.must(404, "GET", "/api/projects/"+pid, nil, nil)
	h.st.SetClock(time.Now)

	// Transfer to the group: its managers own it, its members edit it.
	var ex extrasOut
	dana.must(200, "POST", "/api/projects/"+pid+"/transfer", map[string]string{"group_id": g.ID}, &ex)
	if ex.OwnerGroup == nil || ex.OwnerGroup.Name != "Data platform" || len(ex.GroupGrants) != 0 {
		t.Fatalf("after transfer: %+v", ex)
	}
	carol.must(200, "GET", "/api/projects", nil, &list)
	if list[0].Role != "editor" || list[0].Owner != "Data platform" {
		t.Fatalf("carol after transfer: %+v", list[0])
	}
	dana.must(400, "DELETE", "/api/groups/"+g.ID, nil, nil)

	// Favorites and last opened.
	dana.must(200, "PUT", "/api/me/favorites/"+pid, nil, nil)
	dana.must(200, "GET", "/api/projects/"+pid, nil, nil)
	dana.must(200, "GET", "/api/projects", nil, &list)
	if !list[0].Favorite || list[0].LastOpened == nil {
		t.Fatalf("favorite/opened: %+v", list[0])
	}
	// Administrators see every project.
	var all []adminProjectOut
	h.as("root").must(200, "GET", "/api/admin/projects", nil, &all)
	if len(all) != 1 || all[0].OwnerKind != "group" || all[0].Template != "Default" {
		t.Fatalf("admin projects = %+v", all)
	}
}

func TestProjectSettingsAndVars(t *testing.T) {
	h := newHarness(t)
	dana, bob := h.as("dana"), h.as("bob")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "bob", "role": "editor"}}, nil)
	bob.must(403, "GET", "/api/projects/"+pid+"/settings", nil, nil)

	var st settingsOut
	dana.must(200, "PATCH", "/api/projects/"+pid+"/settings", map[string]any{"description": "A page", "monthly_budget": 120, "fetch_repos": []string{"https://github.com/acme/tokens.git"}, "owner_merges_instructions": true}, &st)
	if st.Description != "A page" || *st.MonthlyBudget != 120 || st.FetchRepos[0] != "github.com/acme/tokens" || !st.OwnerMergesInstructions {
		t.Fatalf("settings = %+v", st)
	}
	var st2 settingsOut
	dana.must(200, "PATCH", "/api/projects/"+pid+"/settings", map[string]any{"monthly_budget": nil}, &st2)
	if st2.MonthlyBudget != nil {
		t.Fatal("budget not cleared")
	}
	dana.must(400, "PATCH", "/api/projects/"+pid+"/settings", map[string]any{"default_branch": "nope"}, nil)

	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/HOME", map[string]any{"value": "x"}, nil)
	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "k"}, nil) // no hosts
	h.st.PutSetting(t.Context(), "egress", map[string]any{"mode": "internet"})
	dana.must(200, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "sk-live-1", "hosts": []string{"api.openweathermap.org"}}, &st)
	dana.must(200, "PUT", "/api/projects/"+pid+"/vars/GREETING", map[string]any{"value": "Hello"}, &st)
	body := dana.must(200, "GET", "/api/projects/"+pid+"/settings", nil, &st)
	if strings.Contains(body, "sk-live-1") || len(st.Vars) != 2 || st.Vars[1].Value != "Hello" {
		t.Fatalf("vars = %s", body)
	}
	// Moving a secret to other hosts needs its value; the same hosts don't.
	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "hosts": []string{"api.example.com"}}, nil)
	dana.must(200, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "hosts": []string{"api.openweathermap.org"}}, &st)
	dana.must(200, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "sk-live-2", "hosts": []string{"api.example.com"}}, &st)
	vs, _ := h.st.ProjectVars(t.Context(), pid)
	if vs[0].Value == "" || strings.Contains(vs[0].Value, "sk-live") || vs[0].Hosts[0] != "api.example.com" {
		t.Fatalf("stored = %+v", vs[0])
	}
	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": false, "value": "plain"}, nil)
	dana.must(200, "DELETE", "/api/projects/"+pid+"/vars/GREETING", nil, &st)
}
