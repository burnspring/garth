package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/password"
	"github.com/burnspring/garth/internal/store"
)

func enableLocalAdmin(t *testing.T, h *harness, pw string) {
	t.Helper()
	hash, err := password.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.EnableLocalAdmin(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
}

func TestLocalAdminSignIn(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false })
	anon := h.anon()
	login := func(c *client, user, pw string) (int, string) {
		return c.do("POST", "/api/auth/local/login", map[string]string{"username": user, "password": pw}, nil)
	}

	// Off: absent, and not offered.
	if code, _ := login(anon, "admin", "whatever1"); code != 404 {
		t.Fatalf("local sign-in while off: %d", code)
	}
	var m map[string]any
	anon.must(200, "GET", "/api/auth/methods", nil, &m)
	if m["local"] != false {
		t.Fatalf("methods while off = %v", m)
	}

	enableLocalAdmin(t, h, "correct horse battery")
	anon.must(200, "GET", "/api/auth/methods", nil, &m)
	if m["local"] != true {
		t.Fatalf("methods while on = %v", m)
	}
	if code, _ := login(anon, "admin", "wrong password"); code != 401 {
		t.Fatalf("wrong password: %d", code)
	}
	if code, _ := login(anon, "dana", "correct horse battery"); code != 401 {
		t.Fatalf("another name with the admin's password: %d", code)
	}
	admin := h.anon()
	if code, body := login(admin, "Admin ", "correct horse battery"); code != 200 {
		t.Fatalf("sign in: %d %s", code, body)
	}
	var me struct {
		User  struct{ Username string }
		Admin bool
	}
	admin.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "admin" || !me.Admin {
		t.Fatalf("me = %+v", me)
	}
	admin.must(200, "GET", "/api/admin/users", nil, nil)

	// A new password ends the old one's sign-ins.
	enableLocalAdmin(t, h, "another long password")
	if code, _ := admin.do("GET", "/api/me", nil, nil); code != 401 {
		t.Fatalf("a sign-in under the old password survived: %d", code)
	}
	if code, _ := login(h.anon(), "admin", "correct horse battery"); code != 401 {
		t.Fatalf("the old password still works: %d", code)
	}

	// Ten wrong in a row lock it, even for the right password.
	for i := 0; i < localAdminMaxFailures; i++ {
		login(h.anon(), "admin", "guess")
	}
	if code, body := login(h.anon(), "admin", "another long password"); code != 429 || !strings.Contains(body, "locked") {
		t.Fatalf("after ten wrong: %d %s", code, body)
	}

	// Off again: absent, and its sign-ins end.
	if err := h.st.DisableLocalAdmin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if code, _ := login(h.anon(), "admin", "another long password"); code != 404 {
		t.Fatalf("local sign-in after disable: %d", code)
	}
}

func TestLocalAdminNameNotTakenBySSO(t *testing.T) {
	h := newHarness(t)
	enableLocalAdmin(t, h, "correct horse battery")
	got, err := h.srv.freeUsername(context.Background(), "admin", "https://idp|someone", "")
	if err != nil {
		t.Fatal(err)
	}
	if got == store.LocalAdminName {
		t.Fatalf("a single sign-on person was given the local administrator's name")
	}
	// And a name the provider already holds can't become the local admin.
	h2 := newHarness(t)
	if _, err := h2.st.SignInUser(context.Background(), store.SignIn{Username: "admin"}, store.StatusActive); err != nil {
		t.Fatal(err)
	}
	if err := h2.st.BindSubject(context.Background(), "admin", "https://idp|x"); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.st.EnableLocalAdmin(context.Background(), "$pbkdf2-sha512$i=1$AA$AA"); err == nil {
		t.Fatal("enabled the local administrator over a single sign-on person's name")
	}
}

// A Garth that moves to a new address still holds every browser write to
// the old one, and what moves the address is an administrator signing in.
// So the local administrator's sign-in gets through from a page on the host
// it arrived on — and nothing else does until the address has moved.
func TestLocalAdminSignsInAtANewAddress(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false; c.PublicURL = "https://garth.example" })
	enableLocalAdmin(t, h, "correct horse battery")
	// post is a browser's write on garth.new.example, behind the proxy, from
	// a page at origin.
	post := func(path, origin, body string, cookies []*http.Cookie) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("POST", h.http.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", origin)
		req.Host = "garth.new.example"
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	const creds = `{"username":"admin","password":"correct horse battery"}`

	if resp := post(localAdminLoginPath, "https://evil.example", creds, nil); resp.StatusCode != 403 {
		t.Fatalf("sign-in from a page elsewhere: %d", resp.StatusCode)
	}
	if resp := post("/api/projects", "https://garth.new.example", `{"name":"x"}`, nil); resp.StatusCode != 403 {
		t.Fatalf("a write at the new address before it moved: %d", resp.StatusCode)
	}
	resp := post(localAdminLoginPath, "https://garth.new.example", creds, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("sign-in at the new address: %d", resp.StatusCode)
	}
	if got := h.srv.publicURL(); got != "https://garth.new.example" {
		t.Fatalf("public address = %q", got)
	}
	if resp := post("/api/projects", "https://garth.new.example", `{"name":"x"}`, resp.Cookies()); resp.StatusCode != 201 {
		t.Fatalf("a write at the new address after it moved: %d", resp.StatusCode)
	}
	if resp := post("/api/projects", "https://garth.example", `{"name":"y"}`, resp.Cookies()); resp.StatusCode != 403 {
		t.Fatalf("a write from the old address after the move: %d", resp.StatusCode)
	}
}
