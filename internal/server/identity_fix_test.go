package server

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// B18: only paths on this site are redirect targets.
func TestLocalRedirect(t *testing.T) {
	for in, want := range map[string]string{
		"/projects/x?a=b": "/projects/x?a=b", "/": "/",
		"//evil.example": "/", `/\evil.example`: "/", "https://evil.example": "/", "evil": "/", "/\t/evil.example": "/",
	} {
		if got := localRedirect(in); got != want {
			t.Errorf("localRedirect(%q) = %q", in, got)
		}
	}
}

// B01, B30, B45, B53: egress and trusted-source checks.
func TestEgressAndSourceChecks(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	ctx := t.Context()
	if !h.srv.egressAllowed(ctx, "github.com") {
		t.Fatal("default list")
	}
	root.must(200, "PUT", "/api/admin/sandbox/egress", map[string]any{"mode": "listed", "destinations": []map[string]string{{"host": "*.example.org", "why": "t"}}}, nil)
	if h.srv.egressAllowed(ctx, "::ffff:169.254.169.254%x.example.org") {
		t.Error("a zoned address matched *.example.org")
	}
	// A listed policy saved with no destinations stays empty.
	root.must(200, "PUT", "/api/admin/sandbox/egress", map[string]any{"mode": "listed"}, nil)
	if p := h.srv.egressPolicy(ctx); len(p.Destinations) != 0 || h.srv.egressAllowed(ctx, "github.com") {
		t.Errorf("empty list came back as %v", p.Destinations)
	}
	// The attached Toft install and the apps it serves stay reachable.
	for host, want := range map[string]bool{"toft.example": true, "apps.toft.example": true, "eviltoft.example": false} {
		if got := h.srv.egressAllowed(ctx, host); got != want {
			t.Errorf("egressAllowed(%q) = %v", host, got)
		}
	}

	root.must(200, "PUT", "/api/admin/sources", SourcePolicy{Mode: "listed", Patterns: []string{"github.com/Trusted-Org/*"}}, nil)
	for up, want := range map[string]bool{
		"https://github.com/Trusted-Org/app.git":                  true,
		"https://github.com/trusted-org/../other-org/private.git": false,
		"https://github.com/trusted-org/./x/../../other/p.git":    false,
	} {
		if ok, _ := h.srv.sourceAllowed(ctx, up); ok != want {
			t.Errorf("sourceAllowed(%s) = %v", up, ok)
		}
	}
}

// B21: with single sign-on off, policies and SSO settings can still be
// saved even though the policy says sign-in is by SSO.
func TestPoliciesSavableBeforeSSO(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	pol := h.srv.policies(t.Context())
	pol.SignIn = "oidc"
	if err := h.st.PutSetting(t.Context(), "policies", pol); err != nil {
		t.Fatal(err)
	}
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"max_sessions_per_user": 2}, nil)
	root.must(200, "PUT", "/api/admin/sign-in/oidc", map[string]any{"display_name": "Okta", "enabled": false}, nil)
}

// B57: the subject sent to Toft keeps a | inside the provider's subject.
// B58: a key held for an install's old address is dropped, not reused.
func TestToftSubjectAndMovedInstall(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.PublicURL = "https://garth.example" })
	root := h.as("root")
	if err := h.st.BindSubject(t.Context(), "root", "https://idp.example|auth0|abc"); err != nil {
		t.Fatal(err)
	}
	tok, err := h.srv.idToken(t.Context(), mustUser(t, h, "root"), "https://toft.example")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
	var c map[string]any
	_ = json.Unmarshal(body, &c)
	if c["sub"] != "auth0|abc" {
		t.Errorf("sub = %v", c["sub"])
	}

	pid := root.project("P")
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	inst, _ := h.srv.toftInstallFor(t.Context(), x)
	x, _ = h.st.Session(t.Context(), x.ID)
	h.srv.toftMu.Lock()
	h.srv.toftOf(x.ID).keys[inst.ID] = &toftKey{InstallID: inst.ID, InstallURL: "https://127.0.0.1:1", Key: "toft_old", User: "root"}
	h.srv.toftMu.Unlock()
	if k, _ := h.srv.toftKeyFor(t.Context(), x, inst); k != nil {
		t.Fatalf("key for the old address reused: %+v", k)
	}
	h.srv.toftMu.Lock()
	defer h.srv.toftMu.Unlock()
	if h.srv.toftOf(x.ID).keys[inst.ID] != nil {
		t.Error("old key still held")
	}
}

// B19: parallel wrong guesses are counted one by one; no more than the
// limit are verified before the lock.
func TestLocalAdminLockoutUnderParallelGuesses(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false })
	enableLocalAdmin(t, h, "correct horse battery")
	var wg sync.WaitGroup
	var wrong atomic.Int32
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, _ := h.anon().do("POST", "/api/auth/local/login", map[string]string{"username": "admin", "password": "nope nope"}, nil); code == 401 {
				wrong.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := wrong.Load(); n > localAdminMaxFailures {
		t.Fatalf("%d wrong passwords verified; the limit is %d", n, localAdminMaxFailures)
	}
}

// B20: a sign-in whose groups couldn't be read keeps the admin role and
// the provider groups.
func TestOIDCGroupsKeptWhenUnread(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false })
	idp := newIdP(t)
	h.st.PutSetting(t.Context(), "oidc", OIDCSettings{Enabled: true, DisplayName: "SSO", Issuer: idp.srv.URL, ClientID: "wb", Scopes: "openid email groups",
		UsernameClaim: "preferred_username", GroupsClaim: "groups", AdminGroup: "garth-admins", SyncGroups: true, RedirectURI: h.http.URL + "/auth/callback"})
	h.srv.putSecret(t.Context(), "oidc.client_secret", "s")
	idp.sub, idp.claims = "abc", map[string]any{"preferred_username": "dana"}
	signIn := func() {
		resp, err := h.anon().c.Get(h.http.URL + "/auth/login?redirect=/")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	signIn()
	idp.userinfoDown = true
	signIn()
	u, err := h.st.UserByName(t.Context(), "dana")
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := h.st.UserGroups(t.Context(), u.ID)
	if !u.Admin || len(gs) < 2 {
		t.Fatalf("after an unread groups claim: admin %v, groups %v", u.Admin, gs)
	}
}

// Project dependencies decides the package registries, over the destination
// list and over "the internet".
func TestPackageInstallsDecideTheRegistries(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	ctx := t.Context()
	registries := []string{"pypi.org", "files.pythonhosted.org", "registry.npmjs.org", "proxy.golang.org", "p3m.dev", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "extensions.duckdb.org"}
	if got := h.srv.policies(ctx).PackageInstalls; got != "off" {
		t.Fatalf("a new install's package installs = %q, want off", got)
	}
	root.must(200, "PUT", "/api/admin/sandbox/egress", map[string]any{"mode": "listed", "destinations": []map[string]string{{"host": "pypi.org", "why": "t"}, {"host": "*.githubusercontent.com", "why": "t"}}}, nil)
	for _, mode := range []string{"listed", "internet"} {
		root.must(200, "PUT", "/api/admin/sandbox/egress", map[string]any{"mode": mode, "destinations": []map[string]string{{"host": "pypi.org", "why": "t"}}}, nil)
		for _, r := range registries {
			if h.srv.egressAllowed(ctx, r) {
				t.Errorf("%s: %s reachable with installs off", mode, r)
			}
		}
	}
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"package_installs": "mirrors", "mirrors": []map[string]string{{"kind": "pypi", "url": "https://pypi.corp.example/simple"}}}, nil)
	if !h.srv.egressAllowed(ctx, "pypi.corp.example") || h.srv.egressAllowed(ctx, "pypi.org") {
		t.Error("mirrors: the mirror and only the mirror")
	}
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"package_installs": "public"}, nil)
	for _, r := range registries {
		if !h.srv.egressAllowed(ctx, r) {
			t.Errorf("public: %s refused", r)
		}
	}
}
