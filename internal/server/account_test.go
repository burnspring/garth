package server

import (
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestSignInProfileAndSignIns(t *testing.T) {
	h := newHarness(t)
	dana := h.as("dana")
	var me struct {
		User  struct{ Username string }
		Admin bool
		Model string
	}
	dana.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "dana" || me.Admin || me.Model != "m-default" {
		t.Fatalf("me = %+v", me)
	}
	var p profileOut
	dana.must(200, "PATCH", "/api/me/profile", map[string]any{"display_name": "Dana W", "email": "dana@x.dev", "default_model": "m-other", "admin": true}, &p)
	if p.DisplayName != "Dana W" || p.GitEmail != "dana@x.dev" || p.DefaultModel != "m-other" || p.Admin {
		t.Fatalf("profile = %+v (admin must not be self-granted)", p)
	}
	if code, _ := dana.do("PATCH", "/api/me/profile", map[string]any{"default_model": "nope"}, nil); code != 400 {
		t.Errorf("an unoffered model was accepted: %d", code)
	}

	// A second browser; the first lists both and ends the other.
	other := h.as("dana")
	var ins []signInOut
	dana.must(200, "GET", "/api/me/sign-ins", nil, &ins)
	if len(ins) != 2 {
		t.Fatalf("sign-ins = %+v", ins)
	}
	var otherID string
	for _, i := range ins {
		if !i.Current {
			otherID = i.ID
		}
	}
	dana.must(200, "DELETE", "/api/me/sign-ins/"+otherID, nil, &ins)
	if code, _ := other.do("GET", "/api/me", nil, nil); code != 401 {
		t.Errorf("a revoked sign-in still works: %d", code)
	}
	dana.must(200, "GET", "/api/me", nil, nil)
	dana.must(204, "POST", "/api/logout", nil, nil)
	if code, _ := dana.do("GET", "/api/me", nil, nil); code != 401 {
		t.Errorf("signed out but still in: %d", code)
	}
}

func TestDevSignInOff(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false })
	if code, _ := h.anon().do("POST", "/api/login", map[string]string{"username": "dana"}, nil); code != 403 {
		t.Errorf("dev sign-in while off: %d", code)
	}
}

func TestAdminSuspendEndsEverything(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	bob := h.as("bob")
	if code, _ := bob.do("GET", "/api/admin/users", nil, nil); code != 403 {
		t.Fatalf("a non-admin read the people list: %d", code)
	}
	pid := bob.project("Bob's")
	var x store.Session
	bob.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	bob.waitState(x.ID, "running")
	if h.sb.live() != 1 {
		t.Fatalf("pods = %d", h.sb.live())
	}

	var rows []adminUserOut
	root.must(200, "GET", "/api/admin/users", nil, &rows)
	var found bool
	for _, r := range rows {
		if r.Username == "bob" {
			found = r.Projects == 1 && r.LiveSessions == 1
		}
	}
	if !found {
		t.Fatalf("bob's row: %+v", rows)
	}
	root.must(200, "PATCH", "/api/admin/users/bob", map[string]any{"status": "suspended", "budget": 20}, nil)
	if h.sb.live() != 0 {
		t.Error("suspending left the pod running")
	}
	code, body := bob.do("GET", "/api/me", nil, nil)
	if code != 401 && !(code == 403 && strings.Contains(body, "suspended")) {
		t.Errorf("suspended bob: %d %s", code, body)
	}
	if code, body := h.anon().do("POST", "/api/login", map[string]string{"username": "bob"}, nil); code != 403 || !strings.Contains(body, `"denied":"suspended"`) {
		t.Errorf("suspended sign-in: %d %s", code, body)
	}
	u, _ := h.st.UserByName(t.Context(), "bob")
	if u.Budget == nil || *u.Budget != 20 {
		t.Errorf("budget = %v", u.Budget)
	}
	root.must(200, "PATCH", "/api/admin/users/bob", map[string]any{"budget": nil}, nil)
	u, _ = h.st.UserByName(t.Context(), "bob")
	if u.Budget != nil {
		t.Errorf("budget not cleared: %v", *u.Budget)
	}
	if code, _ := root.do("PATCH", "/api/admin/users/root", map[string]any{"admin": false}, nil); code != 400 {
		t.Errorf("an administrator demoted themselves: %d", code)
	}

	var evs []store.AuditEvent
	root.must(200, "GET", "/api/admin/audit?action=user.", nil, &evs)
	var actions []string
	for _, e := range evs {
		actions = append(actions, e.Action)
	}
	if !strings.Contains(strings.Join(actions, ","), "user.suspend") {
		t.Errorf("audit = %v", actions)
	}
}
