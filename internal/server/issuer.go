package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// Garth as an OIDC issuer Toft trusts (Toft ADR §157). With a public
// address (publicurl.go), Garth publishes its discovery document and
// signing keys there and, when a session's agent first needs Toft, signs a
// five-minute identity token for the session's person — audience the Toft
// install's address — and exchanges it at the install for a short-lived
// `toftx_` deploy key. The key is held here like a signed-in one, never in
// the pod, and revoked when the session ends. A Toft administrator trusts
// the issuer once; until then, or for someone Toft can't match, the person
// signs the session in from the Toft tab as before.
//
// Toft finds the account by the token's email, so an email is put in only
// when Garth can vouch for it: the identity provider verified it, or an
// administrator set it.

const (
	discoveryPath = "/.well-known/openid-configuration"
	jwksPath      = "/oauth/jwks.json"
	idTokenTTL    = 5 * time.Minute
)

type issuer struct {
	once sync.Once
	key  *ecdsa.PrivateKey
	kid  string
	err  error
}

func (s *Server) issuerURL() string { return s.publicURL() }

// signingKey loads or makes the issuer's key, kept in the data directory
// sealed like the egress CA key: a copy of the volume without the sealing
// key can't mint identities. A plain PEM file from before is sealed in
// place; its key id, from the public key, stays the same.
func (s *Server) signingKey() (*ecdsa.PrivateKey, string, error) {
	s.iss.once.Do(func() {
		s.iss.key, s.iss.err = s.loadIssuerKey(filepath.Join(s.cfg.DataDir, "issuer.key"))
		if s.iss.key != nil {
			pub, _ := x509.MarshalPKIXPublicKey(&s.iss.key.PublicKey)
			sum := sha256.Sum256(pub)
			s.iss.kid = base64.RawURLEncoding.EncodeToString(sum[:12])
		}
	})
	return s.iss.key, s.iss.kid, s.iss.err
}

// SealIssuerKey seals a plain issuer key left by an older Garth, at start.
func (s *Server) SealIssuerKey() error {
	path := filepath.Join(s.cfg.DataDir, "issuer.key")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	_, err := s.loadIssuerKey(path)
	return err
}

func (s *Server) loadIssuerKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		return k, s.writeIssuerKey(path, k)
	}
	if err != nil {
		return nil, err
	}
	if blk, _ := pem.Decode(b); blk != nil {
		k, err := x509.ParseECPrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		return k, s.writeIssuerKey(path, k)
	}
	der, err := s.seal.Open(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("issuer.key: %w", err)
	}
	return x509.ParseECPrivateKey(der)
}

// writeIssuerKey replaces the key file with the key sealed, in one rename.
func (s *Server) writeIssuerKey(path string, k *ecdsa.PrivateKey) error {
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return err
	}
	sealed, err := s.seal.Seal(der)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sealed), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func pad32(n *big.Int) []byte {
	b := n.Bytes()
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func (s *Server) discovery(w http.ResponseWriter, r *http.Request) {
	iss := s.issuerURL()
	if iss == "" {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                iss,
		"jwks_uri":                              iss + jwksPath,
		"id_token_signing_alg_values_supported": []string{"ES256"},
		"subject_types_supported":               []string{"public"},
		"response_types_supported":              []string{"id_token"},
		"claims_supported":                      []string{"sub", "email", "email_verified", "name", "preferred_username"},
	})
}

func (s *Server) jwks(w http.ResponseWriter, r *http.Request) {
	if s.issuerURL() == "" {
		http.NotFound(w, r)
		return
	}
	k, kid, err := s.signingKey()
	if err != nil {
		internal(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": kid,
		"x": b64(pad32(k.PublicKey.X)), "y": b64(pad32(k.PublicKey.Y)),
	}}})
}

// idToken signs an identity token for a person, for one audience.
func (s *Server) idToken(ctx context.Context, u store.User, audience string) (string, error) {
	k, kid, err := s.signingKey()
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := map[string]any{
		"iss": s.issuerURL(), "aud": audience, "sub": "garth:" + u.Username,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(idTokenTTL).Unix(),
		"preferred_username": u.Username,
	}
	// The identity provider's subject, when the person signs in through one:
	// what Toft matches when its trusted issuer reads `sub`.
	if sub, err := s.store.SubjectOf(ctx, u.Username); err == nil && sub != "" {
		// Stored as issuer|subject; the issuer is a URL with no |, and the
		// subject may hold one (auth0|abc).
		if _, subject, ok := strings.Cut(sub, "|"); ok {
			claims["sub"] = subject
		}
	}
	if u.DisplayName != "" {
		claims["name"] = u.DisplayName
	}
	if u.Email != "" && u.EmailVerified {
		claims["email"], claims["email_verified"] = u.Email, true
	}
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": kid})
	body, _ := json.Marshal(claims)
	signing := b64(head) + "." + b64(body)
	sum := sha256.Sum256([]byte(signing))
	r, sg, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64(append(pad32(r), pad32(sg)...)), nil
}

// exchangeToft trades the person's identity token for a short-lived Toft key
// at the install. A refusal is in Toft's words.
func (s *Server) exchangeToft(ctx context.Context, x store.Session, inst ToftInstall) (*toftKey, error) {
	if s.issuerURL() == "" {
		return nil, errors.New("Garth has no public address to vouch from")
	}
	if !vouchable(x) {
		return nil, errNoVouch
	}
	u, err := s.store.UserByID(ctx, x.UserID)
	if err != nil {
		return nil, err
	}
	tok, err := s.idToken(ctx, u, inst.URL)
	if err != nil {
		return nil, err
	}
	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:id_token"},
		"subject_token":      {tok},
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, inst.URL+"/api/v1/auth/token-exchange", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "garth")
	res, err := toftClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't reach %s", inst.Name)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		AccessToken string    `json:"access_token"`
		ExpiresAt   time.Time `json:"expires_at"`
		ExpiresIn   int       `json:"expires_in"`
		KeyID       string    `json:"key_id"`
		Error       string    `json:"error"`
		Code        string    `json:"code"`
	}
	_ = json.Unmarshal(raw, &out)
	if res.StatusCode != http.StatusOK || out.AccessToken == "" {
		why := out.Error
		if why == "" {
			why = res.Status
		}
		if out.Code == "issuer_not_trusted" {
			why = inst.Name + " doesn’t trust Garth yet; an administrator there adds it as a trusted issuer"
		}
		return nil, errors.New(why)
	}
	exp := out.ExpiresAt
	if exp.IsZero() {
		exp = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return &toftKey{InstallID: inst.ID, InstallURL: inst.URL, Key: out.AccessToken, KeyName: out.KeyID, User: u.Username, Expires: exp, Exchanged: true}, nil
}

// errNoVouch: Garth doesn't vouch for a person who signed in by typing a name.
var errNoVouch = errors.New("Garth doesn't vouch for a development sign-in")

// vouchable says whether Garth may sign an identity for the session's
// person: not when they signed in by the development method, where whoever
// typed the name is that person.
func vouchable(x store.Session) bool { return x.SignIn != "dev" }

// toftKeyFor is the session's key for the install: the one it holds while
// it is good, else one exchanged now. A failed exchange is not retried for a
// minute, and its reason is kept for the Toft tab and the agent.
func (s *Server) toftKeyFor(ctx context.Context, x store.Session, inst ToftInstall) (*toftKey, string) {
	s.toftMu.Lock()
	ts := s.toftOf(x.ID)
	k := ts.keys[inst.ID]
	if k != nil && k.InstallURL != "" && strings.TrimRight(k.InstallURL, "/") != strings.TrimRight(inst.URL, "/") {
		// The install's address changed: the key was issued by the old one
		// and is never sent to the new. Drop it (revoked where it came from).
		delete(ts.keys, inst.ID)
		go func(old toftKey) { _ = revokeToftKey(old) }(*k)
		k = nil
	}
	if k != nil && (k.Expires.IsZero() || time.Until(k.Expires) > time.Minute) {
		s.toftMu.Unlock()
		return k, ""
	}
	if s.issuerURL() == "" {
		s.toftMu.Unlock()
		return nil, ""
	}
	if !vouchable(x) {
		s.toftMu.Unlock()
		return nil, errNoVouch.Error()
	}
	if f := ts.exchangeFail[inst.ID]; f != nil && time.Since(f.at) < time.Minute {
		s.toftMu.Unlock()
		return nil, f.why
	}
	s.toftMu.Unlock()

	nk, err := s.exchangeToft(ctx, x, inst)
	s.toftMu.Lock()
	defer s.toftMu.Unlock()
	ts = s.toftOf(x.ID)
	if err != nil {
		ts.exchangeFail[inst.ID] = &exchangeFailure{at: time.Now(), why: err.Error()}
		return nil, err.Error()
	}
	delete(ts.exchangeFail, inst.ID)
	s.keepToftKey(ctx, x.ID, nk)
	_ = s.store.Audit(ctx, x.Username, "toft.key_exchanged", inst.URL, "session "+x.ID+", until "+nk.Expires.UTC().Format(time.RFC3339))
	return nk, ""
}

type exchangeFailure struct {
	at  time.Time
	why string
}

// adminIssuer is what a Toft administrator enters to trust Garth.
func (s *Server) adminIssuer(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":        s.issuerURL(),
		"enabled":       s.issuerURL() != "",
		"subject_claim": "email",
		"discovery":     s.issuerURL() + discoveryPath,
	})
}
