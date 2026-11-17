package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// A Toft that trusts Garth: it reads Garth's discovery and keys, checks the
// token's signature, issuer, audience and email, and mints a toftx_ key.
func TestToftKeyByExchange(t *testing.T) {
	var garthURL string
	var revoked atomic.Int32
	var verifiedEmail atomic.Value
	toft := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/token-exchange":
			_ = r.ParseForm()
			claims, err := verifyES256(garthURL, r.Form.Get("subject_token"))
			if err != nil || claims["iss"] != garthURL || claims["aud"] != "https://"+r.Host || claims["email_verified"] != true {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"code":"no_account","error":"no account matches"}`))
				return
			}
			verifiedEmail.Store(claims["email"])
			_, _ = w.Write([]byte(`{"access_token":"toftx_abc","expires_in":28800,"key_id":"k1","token_type":"Bearer"}`))
		case "/api/v1/auth/token-exchange/revoke":
			_ = r.ParseForm()
			if r.Form.Get("token") == "toftx_abc" {
				revoked.Add(1)
			}
		case "/api/v1/apps":
			if r.Header.Get("Authorization") != "Bearer toftx_abc" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer toft.Close()
	old := toftClient
	toftClient = toft.Client()
	defer func() { toftClient = old }()

	var h *harness
	garth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.srv.UIHandler().ServeHTTP(w, r) }))
	defer garth.Close()
	garthURL = garth.URL
	h = newHarness(t, func(c *Config) { c.PublicURL = garth.URL })
	h.attachToft(toft.URL)
	root := h.as("root")

	var disc map[string]any
	root.must(200, "GET", discoveryPath, nil, &disc)
	if disc["issuer"] != garth.URL || disc["jwks_uri"] != garth.URL+jwksPath {
		t.Fatalf("discovery = %v", disc)
	}
	pid := root.project("P")
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	inst, _ := h.srv.toftInstallFor(t.Context(), x)

	// The harness signs in by the development method: Garth vouches for no one.
	x, _ = h.st.Session(t.Context(), x.ID)
	if k, why := h.srv.toftKeyFor(t.Context(), x, inst); k != nil || !strings.Contains(why, "development sign-in") {
		t.Fatalf("a development sign-in was vouched for: %v %q", k, why)
	}
	// From here, as if they had signed in with single sign-on.
	x.SignIn = "oidc"

	// No vouched-for email yet: Toft refuses, and the reason is kept.
	if k, why := h.srv.toftKeyFor(t.Context(), x, inst); k != nil || !strings.Contains(why, "no account") {
		t.Fatalf("without an email: %v %q", k, why)
	}
	// The person setting their own address isn't enough; an administrator's is.
	ru := mustUser(t, h, "root")
	_ = h.st.PatchUser(t.Context(), ru.ID, store.UserPatch{Email: ptr("root@example.com")})
	if u := mustUser(t, h, "root"); u.EmailVerified {
		t.Fatal("a self-set address is verified")
	}
	root.must(200, "PATCH", "/api/admin/users/root", map[string]string{"email": "root@example.com"}, nil)
	h.srv.toftMu.Lock()
	h.srv.toftOf(x.ID).exchangeFail = map[string]*exchangeFailure{}
	h.srv.toftMu.Unlock()
	k, why := h.srv.toftKeyFor(t.Context(), x, inst)
	if k == nil || k.Key != "toftx_abc" || !k.Exchanged || verifiedEmail.Load() != "root@example.com" {
		t.Fatalf("exchange: %v %q", k, why)
	}
	h.srv.endToft(x.ID)
	for i := 0; i < 100 && revoked.Load() == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if revoked.Load() != 1 {
		t.Fatal("the exchanged key wasn't revoked at the end of the session")
	}
}

// verifyES256 is what Toft does with the token: keys from the issuer's
// discovery, an ES256 signature over header.payload.
func verifyES256(iss, tok string) (map[string]any, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, errBad
	}
	res, err := http.Get(iss + jwksPath)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var set struct{ Keys []struct{ Kid, X, Y string } }
	_ = json.NewDecoder(res.Body).Decode(&set)
	if len(set.Keys) != 1 {
		return nil, errBad
	}
	dec := base64.RawURLEncoding.DecodeString
	xb, _ := dec(set.Keys[0].X)
	yb, _ := dec(set.Keys[0].Y)
	pub := ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)}
	sig, _ := dec(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, errBad
	}
	body, _ := dec(parts[1])
	var c map[string]any
	return c, json.Unmarshal(body, &c)
}

var errBad = &json.UnsupportedValueError{Str: "bad token"}

// A plain issuer.key from before is sealed at start and keeps its key id.
func TestIssuerKeyIsSealed(t *testing.T) {
	h := newHarness(t)
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalECPrivateKey(k)
	path := filepath.Join(h.srv.cfg.DataDir, "issuer.key")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SealIssuerKey(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if blk, _ := pem.Decode(b); blk != nil || strings.Contains(string(b), "PRIVATE KEY") {
		t.Fatal("issuer.key is still PEM")
	}
	got, kid, err := h.srv.signingKey()
	if err != nil || !got.Equal(k) {
		t.Fatalf("sealed key: %v", err)
	}
	pub, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	sum := sha256.Sum256(pub)
	if kid != base64.RawURLEncoding.EncodeToString(sum[:12]) {
		t.Error("the key id changed")
	}
}

// A session's Toft keys outlive a restart, a replaced key is revoked, and a
// revocation Toft couldn't take is tried again until it does.
func TestToftKeysKeptAndRevoked(t *testing.T) {
	var minted, down atomic.Int32
	revoked := map[string]bool{}
	var mu sync.Mutex
	toft := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/api/v1/auth/token-exchange":
			n := minted.Add(1)
			_, _ = fmt.Fprintf(w, `{"access_token":"toftx_%d","expires_in":28800,"key_id":"k%d"}`, n, n)
		case "/api/v1/auth/token-exchange/revoke":
			if down.Load() == 1 {
				w.WriteHeader(503)
				return
			}
			mu.Lock()
			revoked[r.Form.Get("token")] = true
			mu.Unlock()
		case "/api/v1/auth/me":
			// What a key's revocation is checked by: a revoked key is refused.
			mu.Lock()
			dead := revoked[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			mu.Unlock()
			if dead {
				w.WriteHeader(401)
				return
			}
			_, _ = io.WriteString(w, `{"login":"root"}`)
		}
	}))
	defer toft.Close()
	old := toftClient
	toftClient = toft.Client()
	defer func() { toftClient = old }()

	h := newHarness(t, func(c *Config) { c.PublicURL = "https://garth.example" })
	h.attachToft(toft.URL)
	root := h.as("root")
	pid := root.project("P")
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	x, _ = h.st.Session(t.Context(), x.ID)
	x.SignIn = "oidc"
	inst, _ := h.srv.toftInstallFor(t.Context(), x)
	isRevoked := func(tok string) bool {
		for i := 0; i < 100; i++ {
			mu.Lock()
			ok := revoked[tok]
			mu.Unlock()
			if ok {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}

	if k, why := h.srv.toftKeyFor(t.Context(), x, inst); k == nil || k.Key != "toftx_1" {
		t.Fatalf("exchange: %v %q", k, why)
	}
	// A restart: memory is gone, the key is loaded again, nothing is exchanged.
	h.srv.toftMu.Lock()
	h.srv.toftBy = map[string]*toftSession{}
	h.srv.toftMu.Unlock()
	if err := h.srv.LoadToftKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	if k, _ := h.srv.toftKeyFor(t.Context(), x, inst); k == nil || k.Key != "toftx_1" || minted.Load() != 1 {
		t.Fatalf("after a restart: %v, %d exchanges", k, minted.Load())
	}
	// Signing in again replaces the key; the old one is revoked.
	h.srv.toftMu.Lock()
	h.srv.keepToftKey(t.Context(), x.ID, &toftKey{InstallID: inst.ID, InstallURL: inst.URL, Key: "toftu_signed", KeyName: "garth session", User: "root"})
	h.srv.toftMu.Unlock()
	if !isRevoked("toftx_1") {
		t.Fatal("the replaced key wasn't revoked")
	}
	// The session ends while Toft is down: the key waits, then goes.
	h.srv.toftMu.Lock()
	h.srv.keepToftKey(t.Context(), x.ID, &toftKey{InstallID: inst.ID, InstallURL: inst.URL, Key: "toftx_9", Exchanged: true})
	h.srv.toftMu.Unlock()
	h.srv.Wait()
	down.Store(1)
	h.srv.endToft(x.ID)
	h.srv.Wait() // the revocation endToft started, which fails
	if live, _ := h.st.LiveToftKeys(t.Context()); len(live) != 0 {
		t.Fatalf("an ended session still holds keys: %v", live)
	}
	if due, _ := h.st.ToftKeysToRevoke(t.Context(), revokeRetry); len(due) != 0 {
		t.Fatalf("a failed revocation was retried at once: %d", len(due))
	}
	down.Store(0)
	h.srv.revokeDue(t.Context(), 0)
	if !isRevoked("toftx_9") || !isRevoked("toftu_signed") {
		t.Fatal("the revocations weren't tried again")
	}
	if due, _ := h.st.ToftKeysToRevoke(t.Context(), 0); len(due) != 0 {
		t.Fatalf("left to revoke: %v", due)
	}
}

// A sign-in's personal key ends itself on the holder's revocation, the one
// way a key may end at Toft (listing and deleting keys are refused to a
// key). A Toft from before that answers 200 and ends nothing: the key still
// works, which is an error, so it is tried again until it expires.
func TestPersonalToftKeyEndsItself(t *testing.T) {
	var mu sync.Mutex
	dead := map[string]bool{}
	var listed atomic.Int32
	selfRevoke := true
	toft := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/api/v1/auth/token-exchange/revoke":
			if selfRevoke || strings.HasPrefix(r.Form.Get("token"), "toftx_") {
				dead[r.Form.Get("token")] = true
			}
			_, _ = io.WriteString(w, `{"revoked":true}`)
		case "/api/v1/auth/me":
			if dead[tok] {
				w.WriteHeader(401)
				return
			}
			_, _ = io.WriteString(w, `{"login":"dana"}`)
		case "/api/v1/me/api-keys":
			// As at Toft: a key may not inspect keys.
			listed.Add(1)
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"code":"session_required"}`)
		}
	}))
	defer toft.Close()

	if err := revokeToftKey(toftKey{InstallURL: toft.URL, Key: "toftu_a", KeyName: "toft on garth session s1"}); err != nil {
		t.Fatalf("revoking on a Toft that lets a key end itself: %v", err)
	}
	if !dead["toftu_a"] {
		t.Fatal("the key wasn't revoked")
	}
	mu.Lock()
	selfRevoke = false
	mu.Unlock()
	if err := revokeToftKey(toftKey{InstallURL: toft.URL, Key: "toftu_b"}); err == nil || !strings.Contains(err.Error(), "still works") {
		t.Fatalf("on a Toft that ignores it: %v, want an error to retry", err)
	}
	if err := revokeToftKey(toftKey{InstallURL: toft.URL, Key: "toftx_c", Exchanged: true}); err != nil || !dead["toftx_c"] {
		t.Fatalf("an exchanged key: %v", err)
	}
	if listed.Load() != 0 {
		t.Fatal("revoking asked Toft for the key list, which a key may not read")
	}
}
