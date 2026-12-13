package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/burnspring/garth/internal/store"
)

// Single sign-on: OpenID Connect's authorization code flow with PKCE.
//
// The person is who the identity provider says (issuer + subject); their
// username is the configured claim, made into a valid name, and stays bound
// to that subject, so a renamed account can't take over someone else's.
// The provider's admin group makes administrators; its groups claim, when
// syncing is on, keeps the person's identity-provider groups here. Who can
// join applies as it does to the development sign-in.

const flowCookie = "garth_oidc"

type oidcClient struct {
	issuer   string
	provider *oidc.Provider
	at       time.Time
}

// firstSignInMu serializes choosing and binding a new person's username.
var firstSignInMu sync.Mutex

var (
	oidcMu    sync.Mutex
	oidcCache *oidcClient
)

func (s *Server) oidcProvider(ctx context.Context, o OIDCSettings) (*oidc.Provider, error) {
	oidcMu.Lock()
	defer oidcMu.Unlock()
	if oidcCache != nil && oidcCache.issuer == o.Issuer && time.Since(oidcCache.at) < time.Hour {
		return oidcCache.provider, nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, &http.Client{Timeout: 15 * time.Second}), o.Issuer)
	if err != nil {
		return nil, err
	}
	oidcCache = &oidcClient{issuer: o.Issuer, provider: p, at: time.Now()}
	return p, nil
}

func (s *Server) oauthConfig(ctx context.Context, r *http.Request, o OIDCSettings, p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID: o.ClientID, ClientSecret: s.secret(ctx, "oidc.client_secret"),
		Endpoint: p.Endpoint(), RedirectURL: firstNonEmpty(o.RedirectURI, s.redirectFor(r)),
		Scopes: strings.Fields(o.Scopes),
	}
}

// signInMethods is public: the sign-in page shows the ways in.
func (s *Server) signInMethods(w http.ResponseWriter, r *http.Request) {
	o := s.oidcSettings(r.Context())
	out := map[string]any{"dev": s.devSignInAllowed(r), "local": s.localAdminEnabled(r)}
	if o.Enabled {
		out["oidc"] = map[string]string{"display_name": o.DisplayName}
	}
	if s.githubSignIn(r.Context()).Enabled {
		out["github"] = true
	}
	writeJSON(w, http.StatusOK, out)
}

type flowState struct {
	State, Nonce, Verifier, Redirect string
	Exp                              int64
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o := s.oidcSettings(ctx)
	if !o.Enabled {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	p, err := s.oidcProvider(ctx, o)
	if err != nil {
		slog.Error("oidc discovery", "err", err)
		http.Redirect(w, r, "/login?sso_error="+url.QueryEscape("couldn't reach the identity provider"), http.StatusFound)
		return
	}
	redirect := localRedirect(r.URL.Query().Get("redirect"))
	st := flowState{State: randomID(16), Nonce: randomID(16), Verifier: oauth2.GenerateVerifier(), Redirect: redirect, Exp: time.Now().Add(10 * time.Minute).Unix()}
	b, _ := json.Marshal(st)
	sealed, err := s.seal.Seal(b)
	if err != nil {
		internal(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: sealed, Path: "/auth/", HttpOnly: true, Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	cfg := s.oauthConfig(ctx, r, o, p)
	http.Redirect(w, r, cfg.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

// localRedirect is v when it is a path on this site, else "/". Browsers
// read \ as /, so /\evil.example is another host too.
func localRedirect(v string) string {
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\r\n\t") {
		return "/"
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return v
}

var nameCleaner = regexp.MustCompile(`[^a-z0-9._-]+`)

// usernameFrom makes a valid username from a claim ("Dana.W@example.com" →
// "dana.w").
func usernameFrom(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v, _, _ = strings.Cut(v, "@")
	v = strings.Trim(nameCleaner.ReplaceAllString(v, "-"), "-._")
	if v == "" || v[0] < 'a' || v[0] > 'z' {
		v = "u" + v
	}
	if len(v) > 32 {
		v = v[:32]
	}
	if len(v) < 2 {
		v += "0"
	}
	return v
}

func claimString(claims map[string]any, k string) string {
	switch v := claims[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(v)
	}
	return ""
}

func claimList(claims map[string]any, k string) []string {
	var out []string
	switch v := claims[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		out = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	return out
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := func(msg string) {
		http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(msg), http.StatusFound)
	}
	o := s.oidcSettings(ctx)
	if !o.Enabled {
		back("single sign-on is off")
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		back("the sign-in took too long or started in another browser; try again")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: "", Path: "/auth/", MaxAge: -1})
	raw, err := s.seal.Open(c.Value)
	var st flowState
	if err != nil || json.Unmarshal(raw, &st) != nil || st.Exp < time.Now().Unix() || r.URL.Query().Get("state") != st.State {
		back("the sign-in didn't match the one that was started; try again")
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		back(firstNonEmpty(r.URL.Query().Get("error_description"), e))
		return
	}
	p, err := s.oidcProvider(ctx, o)
	if err != nil {
		back("couldn't reach the identity provider")
		return
	}
	cfg := s.oauthConfig(ctx, r, o, p)
	tok, err := cfg.Exchange(oidc.ClientContext(ctx, &http.Client{Timeout: 15 * time.Second}), r.URL.Query().Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		slog.Warn("oidc exchange", "err", err)
		back("the identity provider refused the sign-in")
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	idt, err := p.Verifier(&oidc.Config{ClientID: o.ClientID}).Verify(ctx, rawID)
	if err != nil || idt.Nonce != st.Nonce {
		slog.Warn("oidc verify", "err", err)
		back("the identity provider's answer couldn't be verified")
		return
	}
	claims := map[string]any{}
	_ = idt.Claims(&claims)
	// Groups and names are often only in userinfo.
	if ui, err := p.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil {
		extra := map[string]any{}
		if ui.Claims(&extra) == nil {
			for k, v := range extra {
				if _, ok := claims[k]; !ok {
					claims[k] = v
				}
			}
		}
	}
	sub := idt.Issuer + "|" + idt.Subject
	verified, said := claims["email_verified"].(bool)
	in := store.SignIn{DisplayName: claimString(claims, "name"), Email: claimString(claims, "email"), EmailVerified: verified, AvatarURL: claimString(claims, "picture")}
	// The address Garth matches people by (an administrator named by email,
	// a name that already carries one, an invitation): the provider's, unless
	// it says outright that it hasn't verified it. Providers that never send
	// the claim (Entra ID) manage the address themselves.
	matchEmail := ""
	if in.Email != "" && (verified || !said) {
		matchEmail = in.Email
	}
	// One first sign-in at a time from picking a name to binding it: two at
	// once would otherwise both pick the same free name and share an account.
	firstSignInMu.Lock()
	defer firstSignInMu.Unlock()
	if u, err := s.store.UserBySubject(ctx, sub); err == nil {
		in.Username = u.Username
	} else {
		in.Username, err = s.freeUsername(ctx, usernameFrom(firstNonEmpty(claimString(claims, o.UsernameClaim), claimString(claims, "preferred_username"), claimString(claims, "email"), idt.Subject)), sub, matchEmail)
		if err != nil {
			internal(w, err)
			return
		}
	}
	groups := claimList(claims, o.GroupsClaim)
	// No groups claim at all (userinfo failed or timed out, or the provider
	// left it out) says nothing about membership: leave the admin role and
	// groups as they are rather than take them away.
	_, haveGroups := claims[o.GroupsClaim]
	if o.AdminGroup != "" && haveGroups {
		isAdmin := false
		for _, g := range groups {
			if strings.EqualFold(g, o.AdminGroup) {
				isAdmin = true
			}
		}
		in.Admin = &isAdmin
	}
	if matchEmail == "" {
		// Not an address to let anyone in by, or to match an invitation.
		in.Email = ""
	}
	u, ok := s.admitOIDC(w, r, in, "oidc")
	if !ok {
		return
	}
	if err := s.store.BindSubject(ctx, u.Username, sub); errors.Is(err, store.ErrSubjectTaken) {
		back("someone else signed in with that name at the same moment; try again")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	if o.SyncGroups && o.GroupsClaim != "" && haveGroups {
		if err := s.store.SyncOIDCGroups(ctx, u.ID, groups); err != nil {
			slog.Warn("oidc groups", "err", err)
		}
	}
	if err := s.startSignIn(w, r, u, "oidc"); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "user.sign_in", u.Username, o.DisplayName)
	http.Redirect(w, r, st.Redirect, http.StatusFound)
}

// freeUsername is want, or want-2, want-3… when it is someone else's:
// another subject has it, or it is a name nobody has signed in to through
// the provider yet and it isn't this person's to take (reserved).
func (s *Server) freeUsername(ctx context.Context, want, sub, email string) (string, error) {
	name := want
	for i := 2; i < 100; i++ {
		owner, err := s.store.SubjectOf(ctx, name)
		if err != nil {
			return "", err
		}
		if owner == sub || (owner == "" && !s.reserved(ctx, name, email)) {
			return name, nil
		}
		suffix := fmt.Sprintf("-%d", i)
		name = want
		if len(name)+len(suffix) > 32 {
			name = name[:32-len(suffix)]
		}
		name += suffix
	}
	return "", fmt.Errorf("no free username for %q", want)
}

// reserved says whether an unbound name is kept from a person arriving
// with this (matchable) email. A name exists unbound when an administrator
// was named at start, a project was shared with it before a first visit, or
// someone used the development sign-in. Usernames come from a claim two
// people can share (the part of an address before the @, across domains) or
// choose, so:
//
//   - a name that carries an email is its owner's alone: the email must match;
//   - an administrator's name is never taken on the name alone.
//
// A plain name with no email on it goes to the first person it maps to, as
// a share before a first visit needs.
func (s *Server) reserved(ctx context.Context, name, email string) bool {
	u, err := s.store.UserByName(ctx, name)
	if err != nil {
		return false // nobody's yet
	}
	if u.Email != "" {
		return email == "" || !strings.EqualFold(u.Email, email)
	}
	return u.Admin
}

// admitOIDC is admit for a browser on a redirect: a refusal goes back to
// the sign-in page with the reason, not as JSON.
//
// via is how they signed in ("oidc", "github"), so the page can offer the
// same way back in once they're approved.
func (s *Server) admitOIDC(w http.ResponseWriter, r *http.Request, in store.SignIn, via string) (store.User, bool) {
	rec := &captureWriter{header: http.Header{}}
	u, ok := s.admit(rec, r, in)
	if ok {
		return u, true
	}
	var body struct {
		Error  string `json:"error"`
		Denied string `json:"denied"`
	}
	_ = json.Unmarshal(rec.body, &body)
	if body.Denied != "" {
		http.Redirect(w, r, "/login?denied="+body.Denied+"&via="+url.QueryEscape(via), http.StatusFound)
	} else {
		http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(firstNonEmpty(body.Error, "the sign-in failed")), http.StatusFound)
	}
	return u, false
}

type captureWriter struct {
	header http.Header
	body   []byte
	status int
}

func (c *captureWriter) Header() http.Header { return c.header }
func (c *captureWriter) Write(b []byte) (int, error) {
	c.body = append(c.body, b...)
	return len(b), nil
}
func (c *captureWriter) WriteHeader(s int) { c.status = s }
