package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestJoinModesAndApprovals(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	root.must(200, "PUT", "/api/admin/sign-in/join", "approval", nil)
	code, body := h.anon().do("POST", "/api/login", map[string]string{"username": "kenji"}, nil)
	if code != 403 || !strings.Contains(body, `"denied":"pending"`) {
		t.Fatalf("approval mode: %d %s", code, body)
	}
	var pend []pendingOut
	root.must(200, "GET", "/api/admin/approvals", nil, &pend)
	if len(pend) != 1 || pend[0].Username != "kenji" {
		t.Fatalf("queue = %+v", pend)
	}
	root.must(200, "POST", "/api/admin/approvals/kenji", map[string]bool{"approve": true}, &pend)
	h.as("kenji") // now let in
	var rows []adminUserOut
	root.must(200, "GET", "/api/admin/users", nil, &rows)

	root.must(200, "PUT", "/api/admin/sign-in/join", "invite", nil)
	if code, body := h.anon().do("POST", "/api/login", map[string]string{"username": "lena"}, nil); code != 403 || !strings.Contains(body, "refused") {
		t.Fatalf("invite mode let a stranger in: %d %s", code, body)
	}
	// A name someone shared a project with is invited.
	pid := root.project("P")
	root.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "omar", "role": "editor"}}, nil)
	h.as("omar")
	var invs []Invite
	root.must(200, "POST", "/api/admin/invites", map[string]any{"emails": []string{"Sofia@x.dev"}, "groups": []string{}}, &invs)
	if len(invs) != 1 || invs[0].Email != "sofia@x.dev" {
		t.Fatalf("invites = %+v", invs)
	}
	root.must(400, "POST", "/api/admin/invites", map[string]any{"emails": []string{"nope"}}, nil)
	root.must(200, "DELETE", "/api/admin/invites/sofia@x.dev", nil, &invs)
	if len(invs) != 0 {
		t.Fatalf("after withdraw: %+v", invs)
	}
}

func TestPoliciesSourcesAndPrivateProjects(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	var pol Policies
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"max_sessions_per_user": 1, "org_budget": 500, "allow_private_projects": false}, &pol)
	if pol.MaxSessionsPerUser != 1 || *pol.OrgBudget != 500 || pol.SessionIdleMinutes != 60 {
		t.Fatalf("policies = %+v", pol)
	}
	var pol2 Policies
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"org_budget": nil}, &pol2)
	if pol2.OrgBudget != nil || h.srv.policies(t.Context()).OrgBudget != nil {
		t.Fatal("org budget not cleared")
	}
	root.must(400, "PATCH", "/api/admin/policies", map[string]any{"sign_in": "oidc"}, nil)
	// Everyone sees a new project when private projects are off.
	pid := root.project("Shared by default")
	bob := h.as("bob")
	bob.must(200, "GET", "/api/projects/"+pid, nil, nil)
	// One session at a time.
	var x store.Session
	bob.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	other := bob.project("Bob's")
	if code, body := bob.do("POST", "/api/projects/"+other+"/sessions", nil, nil); code != 403 || !strings.Contains(body, "most allowed") {
		t.Fatalf("second session: %d %s", code, body)
	}

	root.must(200, "PUT", "/api/admin/sources", SourcePolicy{Mode: "listed", Patterns: []string{"github.com/acme-labs/*"}}, nil)
	code, body := bob.do("POST", "/api/projects", map[string]string{"name": "x", "upstream_url": "https://github.com/someone/else.git"}, nil)
	if code != 403 || !strings.Contains(body, "trusted sources") {
		t.Fatalf("untrusted import: %d %s", code, body)
	}
	for pat, ok := range map[string]bool{"github.com/acme-labs/billing": true, "github.com/acme-labs": false, "gitlab.com/acme-labs/x": false} {
		if matchSource("github.com/acme-labs/*", pat) != ok {
			t.Errorf("match %s = %v", pat, !ok)
		}
	}
	if repoPath("git@github.com:a/b.git") != "github.com/a/b" || repoPath("https://GitHub.com/a/b/") != "github.com/a/b" {
		t.Error("repoPath")
	}
}

func TestSecretsAreWriteOnly(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	var got map[string]any
	root.must(200, "PUT", "/api/admin/notifications", map[string]any{"slack": map[string]any{"enabled": true, "token": "xoxb-secret", "default_channel": "#costs"}}, &got)
	if strings.Contains(mustJSON(got), "xoxb") || got["slack"].(map[string]any)["token_set"] != true {
		t.Fatalf("notify = %v", got)
	}
	// The token is sealed at rest.
	var raw string
	h.st.GetSetting(t.Context(), "secret:notify.slack.token", &raw)
	if raw == "" || strings.Contains(raw, "xoxb") {
		t.Fatalf("stored token %q", raw)
	}
	// Slack test against a fake Slack.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxb-secret" {
			w.Write([]byte(`{"ok":false,"error":"invalid_auth"}`))
			return
		}
		io.WriteString(w, `{"ok":true,"team":"acme"}`)
	}))
	defer fake.Close()
	old := slackAPI
	slackAPI = fake.URL
	defer func() { slackAPI = old }()
	root.must(200, "POST", "/api/admin/notifications/test", map[string]string{"which": "slack"}, &got)
	lt := got["slack"].(map[string]any)["last_test"].(map[string]any)
	if lt["ok"] != true || !strings.Contains(lt["message"].(string), "#costs") {
		t.Fatalf("slack test = %v", lt)
	}
	root.must(200, "POST", "/api/admin/notifications/test", map[string]string{"which": "email", "to": "a@b.co"}, &got)
	if lt := got["email"].(map[string]any)["last_test"].(map[string]any); lt["ok"] != false {
		t.Fatalf("email without a server = %v", lt)
	}

	root.must(200, "PUT", "/api/admin/sign-in/oidc", map[string]any{"issuer": "https://idp.example", "client_id": "wb", "client_secret": "s3cret"}, &got)
	if got["secret_set"] != true || strings.Contains(mustJSON(got), "s3cret") {
		t.Fatalf("oidc = %v", got)
	}
}

// Single sign-on can be removed, secret and all, except while it is the
// only way in.
func TestDeleteOIDC(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	root.must(200, "PUT", "/api/admin/sign-in/oidc", map[string]any{"issuer": "https://idp.example", "client_id": "wb", "client_secret": "s3cret", "enabled": true}, nil)
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"sign_in": "oidc"}, nil)
	root.must(409, "DELETE", "/api/admin/sign-in/oidc", nil, nil)
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"sign_in": "dev"}, nil)
	root.must(204, "DELETE", "/api/admin/sign-in/oidc", nil, nil)
	var got map[string]any
	root.must(200, "GET", "/api/admin/sign-in/oidc", nil, &got)
	if got["enabled"] != false || got["issuer"] != "" || got["client_id"] != "" || got["secret_set"] != false {
		t.Fatalf("oidc after removing it = %v", got)
	}
	var m map[string]any
	root.must(200, "GET", "/api/auth/methods", nil, &m)
	if _, ok := m["oidc"]; ok {
		t.Fatalf("sign-in methods after removing single sign-on = %v", m)
	}
	root.must(204, "DELETE", "/api/admin/sign-in/oidc", nil, nil) // already gone
}

func TestToftInstalls(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	var ts []ToftInstall
	root.must(200, "GET", "/api/toft", nil, &ts)
	if len(ts) != 1 || !ts[0].IsDefault || ts[0].URL != "https://toft.example" {
		t.Fatalf("configured install = %+v", ts)
	}
	root.must(200, "POST", "/api/admin/toft", map[string]string{"name": "Prod", "url": "https://toft.prod.example/"}, &ts)
	root.must(400, "POST", "/api/admin/toft", map[string]string{"name": "prod", "url": "https://other.example"}, nil)
	var prod string
	for _, x := range ts {
		if x.Name == "Prod" {
			prod = x.ID
		}
	}
	root.must(200, "PATCH", "/api/admin/toft/"+prod, map[string]bool{"is_default": true}, &ts)
	var me struct {
		ToftURL string `json:"toft_url"`
	}
	root.must(200, "GET", "/api/me", nil, &me)
	if me.ToftURL != "https://toft.prod.example" {
		t.Fatalf("default install = %q", me.ToftURL)
	}
	root.must(400, "DELETE", "/api/admin/toft/"+prod, nil, nil)
	root.must(200, "DELETE", "/api/admin/toft/default", nil, &ts)
	// The last install may go, default or not: Toft is then off.
	root.must(200, "DELETE", "/api/admin/toft/"+prod, nil, &ts)
	root.must(200, "GET", "/api/toft", nil, &ts)
	root.must(200, "GET", "/api/me", nil, &me)
	if len(ts) != 0 || me.ToftURL != "" {
		t.Fatalf("Toft after removing every install: %+v, me %q", ts, me.ToftURL)
	}

}
