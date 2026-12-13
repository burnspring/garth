package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// fakeGitHub is GitHub's OAuth and API for one person at a time.
type fakeGitHub struct {
	srv           *httptest.Server
	id            int64
	login, email  string
	emailVerified bool
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code_challenge") == "" || !strings.Contains(q.Get("scope"), "user:email") {
			http.Error(w, "bad authorize", 400)
			return
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=c1&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_secret") != "gs" || r.Form.Get("code_verifier") == "" {
			http.Error(w, "bad token request", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"t1","token_type":"bearer"}`))
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"id": g.id, "login": g.login, "name": "Sofia R", "avatar_url": "https://avatars.githubusercontent.com/u/" + strconv.FormatInt(g.id, 10)})
	})
	mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]map[string]any{{"email": g.email, "primary": true, "verified": g.emailVerified}})
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	old := githubOAuth
	githubOAuth.Auth, githubOAuth.Token, githubOAuth.API = g.srv.URL+"/login/oauth/authorize", g.srv.URL+"/login/oauth/access_token", g.srv.URL
	t.Cleanup(func() { githubOAuth = old })
	return g
}

// A newcomer signs in with GitHub while new accounts need approval: they
// wait in the queue, see the waiting message, and get in once approved, as
// on Toft.
func TestGitHubSignInWaitsForApproval(t *testing.T) {
	h := newHarness(t)
	gh := newFakeGitHub(t)
	root := h.as("root")
	h.srv.cfg.DevSignIn = false // GitHub is the way in from here
	var methods map[string]any
	h.anon().must(200, "GET", "/api/auth/methods", nil, &methods)
	if methods["github"] != nil {
		t.Fatal("GitHub offered before it is set up")
	}
	root.must(400, "PUT", "/api/admin/sign-in/github", map[string]any{"enabled": true, "client_id": "gid"}, nil)
	var g GitHubSignIn
	root.must(200, "PUT", "/api/admin/sign-in/github", map[string]any{"enabled": true, "client_id": "gid", "client_secret": "gs"}, &g)
	if !g.Enabled || !g.SecretSet || !strings.HasSuffix(g.CallbackURL, "/auth/github/callback") {
		t.Fatalf("settings = %+v", g)
	}
	h.anon().must(200, "GET", "/api/auth/methods", nil, &methods)
	if methods["github"] != true {
		t.Fatalf("methods = %v", methods)
	}
	h.st.PutSetting(t.Context(), "join", "approval")

	signIn := func() (*client, *url.URL) {
		c := h.anon()
		resp, err := c.c.Get(h.http.URL + "/auth/github/login?redirect=/projects")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return c, resp.Request.URL
	}
	gh.id, gh.login, gh.email, gh.emailVerified = 4242, "Sofia-R", "sofia@example.com", true
	_, landed := signIn()
	if landed.Query().Get("denied") != "pending" {
		t.Fatalf("a newcomer landed on %s", landed)
	}
	if landed.Query().Get("via") != "github" {
		t.Fatalf("no way back named: %s", landed)
	}
	u, err := h.st.UserByName(t.Context(), "sofia-r")
	if err != nil || u.Status != store.StatusPending || u.Email != "sofia@example.com" {
		t.Fatalf("waiting user = %+v, %v", u, err)
	}
	if sub, _ := h.st.SubjectOf(t.Context(), "sofia-r"); sub != "github|4242" {
		t.Fatalf("waiting name bound to %q", sub)
	}
	// Someone else whose GitHub login is now Sofia-R (a rename) doesn't
	// take her place in the queue.
	gh.id, gh.emailVerified = 9999, false
	signIn()
	if _, err := h.st.UserByName(t.Context(), "sofia-r-2"); err != nil {
		t.Fatalf("a second GitHub account took the waiting name: %v", err)
	}
	var waiting []pendingOut
	root.must(200, "GET", "/api/admin/approvals", nil, &waiting)
	if len(waiting) != 2 {
		t.Fatalf("queue = %+v", waiting)
	}
	root.must(200, "POST", "/api/admin/approvals/sofia-r", map[string]any{"approve": true}, nil)
	gh.id, gh.emailVerified = 4242, true
	c, landed := signIn()
	if landed.Path != "/projects" {
		t.Fatalf("approved, landed on %s", landed)
	}
	var me struct{ User struct{ Username string } }
	c.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "sofia-r" {
		t.Fatalf("me = %+v", me)
	}
	// Her GitHub picture is where her avatar comes from; someone without
	// one gets a 404 and their initials.
	nr := &http.Client{Jar: c.c.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := nr.Get(h.http.URL + "/api/users/sofia-r/avatar")
	if err != nil || resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "https://avatars.githubusercontent.com/u/4242" {
		t.Fatalf("avatar: %v %v", resp, err)
	}
	if resp, _ := nr.Get(h.http.URL + "/api/users/root/avatar"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no picture answered %d", resp.StatusCode)
	}
	// While it is the only way in, it can't be switched off.
	root.must(400, "PUT", "/api/admin/sign-in/github", map[string]any{"enabled": false}, nil)
	h.srv.cfg.DevSignIn = true
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"sign_in": "dev"}, nil)
	root.must(200, "PUT", "/api/admin/sign-in/github", map[string]any{"enabled": false}, &g)
	methods = nil
	h.anon().must(200, "GET", "/api/auth/methods", nil, &methods)
	if methods["github"] != nil || g.Enabled {
		t.Fatalf("methods after off = %v, settings %+v", methods, g)
	}
}

// The approval email says what an administrator wrote.
func TestApprovedMessageIsEditable(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	var m Messages
	root.must(200, "GET", "/api/messages", nil, &m)
	if !strings.Contains(m.Approved, "approved") {
		t.Fatalf("default approved message = %q", m.Approved)
	}
	root.must(200, "PUT", "/api/admin/messages", map[string]any{"approved": "Welcome to the playground."}, &m)
	if h.srv.messages(t.Context()).Approved != "Welcome to the playground." {
		t.Fatal("approved message not saved")
	}
}
