package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// OIDCSettings is how Garth signs people in with the organization's
// identity provider. The client secret is sealed separately and write-only.
type OIDCSettings struct {
	Enabled       bool        `json:"enabled"`
	DisplayName   string      `json:"display_name"`
	Issuer        string      `json:"issuer"`
	ClientID      string      `json:"client_id"`
	SecretSet     bool        `json:"secret_set"`
	Scopes        string      `json:"scopes"`
	UsernameClaim string      `json:"username_claim"`
	GroupsClaim   string      `json:"groups_claim"`
	AdminGroup    string      `json:"admin_group"`
	SyncGroups    bool        `json:"sync_groups"`
	RedirectURI   string      `json:"redirect_uri"`
	LastTest      *testResult `json:"last_test,omitempty"`
}

func (s *Server) oidcSettings(ctx context.Context) OIDCSettings {
	o := OIDCSettings{DisplayName: "Single sign-on", Scopes: "openid profile email groups", UsernameClaim: "preferred_username", GroupsClaim: "groups", SyncGroups: true}
	_ = s.store.GetSetting(ctx, "oidc", &o)
	o.SecretSet = s.secret(ctx, "oidc.client_secret") != ""
	return o
}

// redirectFor is the callback this listener answers, as the browser sees it.
func (s *Server) redirectFor(r *http.Request) string {
	return s.origin(r) + "/auth/callback"
}

func (s *Server) getOIDC(w http.ResponseWriter, r *http.Request, u store.User) {
	o := s.oidcSettings(r.Context())
	if o.RedirectURI == "" {
		o.RedirectURI = s.redirectFor(r)
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) putOIDC(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	o := s.oidcSettings(ctx)
	wasEnabled := o.Enabled
	var raw map[string]json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	if v, ok := raw["client_secret"]; ok {
		var sec string
		_ = json.Unmarshal(v, &sec)
		if sec != "" {
			if err := s.putSecret(ctx, "oidc.client_secret", sec); err != nil {
				internal(w, err)
				return
			}
		}
		delete(raw, "client_secret")
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &o); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	o.Issuer = strings.TrimRight(strings.TrimSpace(o.Issuer), "/")
	if o.Issuer != "" {
		if iu, err := url.Parse(o.Issuer); err != nil || iu.Scheme != "https" || iu.Host == "" {
			fail(w, http.StatusBadRequest, "the issuer is an https:// address")
			return
		}
	}
	if o.Enabled && (o.Issuer == "" || o.ClientID == "" || s.secret(ctx, "oidc.client_secret") == "") {
		fail(w, http.StatusBadRequest, "set the issuer, client id and secret before turning single sign-on on")
		return
	}
	if !strings.Contains(" "+o.Scopes+" ", " openid ") {
		o.Scopes = "openid " + o.Scopes
	}
	// Only turning it off is refused: settings saved while it's still off
	// (setting it up) are fine whatever the policy says.
	if wasEnabled && !o.Enabled && s.policies(ctx).SignIn == "oidc" {
		fail(w, http.StatusBadRequest, "single sign-on is the only way in (Admin → Settings); allow the development sign-in first")
		return
	}
	if o.RedirectURI == "" {
		o.RedirectURI = s.redirectFor(r)
	}
	o.SecretSet = false
	if err := s.store.PutSetting(ctx, "oidc", o); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "settings.oidc", o.Issuer, map[bool]string{true: "on", false: "off"}[o.Enabled])
	s.getOIDC(w, r, u)
}

// deleteOIDC removes single sign-on: its settings and its sealed client
// secret, as if it had never been set up. Refused while it is the only way
// in, as turning it off is.
func (s *Server) deleteOIDC(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	if s.policies(ctx).SignIn == "oidc" {
		fail(w, http.StatusConflict, "single sign-on is the only way in (Admin → Settings); allow the development sign-in first")
		return
	}
	o := s.oidcSettings(ctx)
	for _, k := range []string{"oidc", "secret:oidc.client_secret"} {
		if err := s.store.DeleteSetting(ctx, k); err != nil {
			internal(w, err)
			return
		}
	}
	s.audit(r, u, "settings.oidc", o.Issuer, "removed")
	w.WriteHeader(http.StatusNoContent)
}

// discovery is the part of an issuer's discovery document Garth uses.
type discovery struct {
	Issuer   string `json:"issuer"`
	AuthURL  string `json:"authorization_endpoint"`
	TokenURL string `json:"token_endpoint"`
	JWKSURL  string `json:"jwks_uri"`
	UserInfo string `json:"userinfo_endpoint"`
}

func discover(ctx context.Context, issuer string) (discovery, error) {
	var d discovery
	req, _ := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", nil)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return d, fmt.Errorf("couldn't reach the issuer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return d, fmt.Errorf("the discovery document answered %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return d, fmt.Errorf("the discovery document isn't JSON: %w", err)
	}
	if strings.TrimRight(d.Issuer, "/") != strings.TrimRight(issuer, "/") {
		return d, fmt.Errorf("the document names issuer %q, not %q", d.Issuer, issuer)
	}
	if d.AuthURL == "" || d.TokenURL == "" || d.JWKSURL == "" {
		return d, errors.New("the discovery document lacks an authorization, token or keys endpoint")
	}
	return d, nil
}

// testOIDC reads the discovery document and sends the client credentials to
// the token endpoint with a dummy code: "invalid_grant" means the client was
// accepted and only the code was wrong; "invalid_client" means it wasn't.
func (s *Server) testOIDC(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	o := s.oidcSettings(ctx)
	err := func() error {
		if o.Issuer == "" || o.ClientID == "" {
			return errors.New("set the issuer and client id first")
		}
		d, err := discover(ctx, o.Issuer)
		if err != nil {
			return err
		}
		form := url.Values{"grant_type": {"authorization_code"}, "code": {"garth-test"}, "redirect_uri": {o.RedirectURI}}
		req, _ := http.NewRequestWithContext(ctx, "POST", d.TokenURL, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(s.secret(ctx, "oidc.client_secret")))
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			return fmt.Errorf("couldn't reach the token endpoint: %w", err)
		}
		defer resp.Body.Close()
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "invalid_client" || e.Error == "unauthorized_client" {
			return errors.New("the identity provider refused the client id and secret")
		}
		return nil
	}()
	o.LastTest = result(err, fmt.Sprintf("Discovery document read from %s/.well-known/openid-configuration; the client credentials were accepted.", o.Issuer))
	o.SecretSet = false
	_ = s.store.PutSetting(ctx, "oidc", o)
	s.getOIDC(w, r, u)
}

// devSignInAllowed says whether the bare-username sign-in is on: the
// configuration allows it, and the policy hasn't made single sign-on the
// only way in.
func (s *Server) devSignInAllowed(r *http.Request) bool {
	return s.cfg.DevSignIn && s.policies(r.Context()).SignIn != "oidc"
}
