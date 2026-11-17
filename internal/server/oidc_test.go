package server

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// fakeIdP is an OpenID provider that signs in whoever it's told to.
type fakeIdP struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	sub    string
	claims map[string]any
	nonces map[string]string // code -> nonce
	// userinfoDown makes userinfo fail, as a timeout would.
	userinfoDown bool
}

func newIdP(t *testing.T) *fakeIdP {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := &fakeIdP{key: key, nonces: map[string]string{}}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	iss := f.srv.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": iss, "authorization_endpoint": iss + "/authorize", "token_endpoint": iss + "/token",
			"jwks_uri": iss + "/jwks", "userinfo_endpoint": iss + "/userinfo", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code := randomID(8)
		f.nonces[code] = q.Get("nonce")
		http.Redirect(w, r, q.Get("redirect_uri")+"?code="+code+"&state="+q.Get("state"), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code_verifier") == "" {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		c := map[string]any{"iss": iss, "sub": f.sub, "aud": "wb", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": f.nonces[r.Form.Get("code")]}
		for k, v := range f.claims {
			c[k] = v
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": f.sign(c)})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if f.userinfoDown {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"sub": f.sub, "groups": []string{"engineering", "garth-admins"}})
	})
	return f
}

func (f *fakeIdP) sign(claims map[string]any) string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	in := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(claims)
	h := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, h[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCSignIn(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.DevSignIn = false })
	idp := newIdP(t)
	h.st.PutSetting(t.Context(), "oidc", OIDCSettings{Enabled: true, DisplayName: "SSO", Issuer: idp.srv.URL, ClientID: "wb", Scopes: "openid email groups",
		UsernameClaim: "preferred_username", GroupsClaim: "groups", AdminGroup: "garth-admins", SyncGroups: true, RedirectURI: h.http.URL + "/auth/callback"})
	h.srv.putSecret(t.Context(), "oidc.client_secret", "s")

	signIn := func(sub, name string) (*client, string) {
		idp.sub, idp.claims = sub, map[string]any{"preferred_username": name, "email": name + "@x.dev", "name": "Dana W"}
		c := h.anon()
		resp, err := c.c.Get(h.http.URL + "/auth/login?redirect=/projects")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return c, resp.Request.URL.String()
	}
	dana, landed := signIn("abc", "Dana.W")
	if !strings.HasSuffix(landed, "/projects") {
		t.Fatalf("landed on %s", landed)
	}
	var me struct {
		User  struct{ Username string }
		Admin bool
	}
	dana.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "dana.w" || !me.Admin {
		t.Fatalf("me = %+v", me)
	}
	gs, _ := h.st.UserGroups(t.Context(), 1)
	_ = gs
	u, _ := h.st.UserByName(t.Context(), "dana.w")
	ug, _ := h.st.UserGroups(t.Context(), u.ID)
	names := []string{}
	for _, g := range ug {
		names = append(names, g.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "engineering") || u.Email != "Dana.W@x.dev" {
		t.Fatalf("groups = %v, user = %+v", names, u)
	}
	// Another subject claiming the same name gets a name of their own.
	other, _ := signIn("xyz", "Dana.W")
	other.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "dana.w-2" {
		t.Fatalf("second subject = %s", me.User.Username)
	}
	// The same subject renamed at the provider keeps their account.
	again, _ := signIn("abc", "dana.renamed")
	again.must(200, "GET", "/api/me", nil, &me)
	if me.User.Username != "dana.w" {
		t.Fatalf("renamed subject = %s", me.User.Username)
	}
	// Invite only: a new subject is turned away at the door.
	h.st.PutSetting(t.Context(), "join", "invite")
	_, landed = signIn("new", "stranger")
	if u, _ := url.Parse(landed); u.Query().Get("denied") != "refused" {
		t.Fatalf("stranger landed on %s", landed)
	}
	var methods map[string]any
	h.anon().must(200, "GET", "/api/auth/methods", nil, &methods)
	if methods["dev"] != false || methods["oidc"] == nil {
		t.Fatalf("methods = %v", methods)
	}
	_ = store.StatusActive
}
