package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/burnspring/garth/internal/store"
)

// Sign in with GitHub, as Toft offers it: for an install with no identity
// provider of its own, such as a public playground. GitHub's OAuth predates
// OIDC (no discovery, no ID token, the email behind a second request), so it
// is its own flow rather than bent into the OIDC one. Who may join is still
// Admin → Sign-in → Who can join, so with approval on, a newcomer from GitHub
// waits in the queue and sees the Waiting for approval message.

// GitHubSignIn is the OAuth app Garth signs people in through. Its client
// secret is sealed separately and write-only.
type GitHubSignIn struct {
	Enabled     bool   `json:"enabled"`
	ClientID    string `json:"client_id"`
	SecretSet   bool   `json:"secret_set"`
	CallbackURL string `json:"callback_url"`
}

const githubSecretKey = "github_signin.client_secret"

// githubOAuth is GitHub's endpoints; tests point them elsewhere.
var githubOAuth = struct{ Auth, Token, API string }{
	"https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token", "https://api.github.com",
}

func (s *Server) githubSignIn(ctx context.Context) GitHubSignIn {
	var g GitHubSignIn
	_ = s.store.GetSetting(ctx, "github_signin", &g)
	g.SecretSet = s.secret(ctx, githubSecretKey) != ""
	g.Enabled = g.Enabled && g.ClientID != "" && g.SecretSet
	return g
}

func (s *Server) githubCallbackFor(r *http.Request) string {
	return s.origin(r) + "/auth/github/callback"
}

func (s *Server) getGitHubSignIn(w http.ResponseWriter, r *http.Request, u store.User) {
	g := s.githubSignIn(r.Context())
	g.CallbackURL = s.githubCallbackFor(r)
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) putGitHubSignIn(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	var in struct {
		Enabled      *bool   `json:"enabled"`
		ClientID     *string `json:"client_id"`
		ClientSecret string  `json:"client_secret"`
	}
	if !decode(w, r, &in) {
		return
	}
	var g GitHubSignIn
	_ = s.store.GetSetting(ctx, "github_signin", &g)
	before := g.Enabled
	if in.ClientID != nil {
		g.ClientID = strings.TrimSpace(*in.ClientID)
	}
	if in.ClientSecret != "" {
		if err := s.putSecret(ctx, githubSecretKey, strings.TrimSpace(in.ClientSecret)); err != nil {
			internal(w, err)
			return
		}
	}
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	if g.Enabled && (g.ClientID == "" || s.secret(ctx, githubSecretKey) == "") {
		fail(w, http.StatusBadRequest, "set the OAuth app's client ID and secret before turning GitHub sign-in on")
		return
	}
	if !g.Enabled && s.policies(ctx).SignIn == "oidc" && !s.oidcSettings(ctx).Enabled && !s.localAdminEnabled(r) {
		fail(w, http.StatusBadRequest, "GitHub is the only way in; turn on single sign-on or the local administrator first")
		return
	}
	g.SecretSet, g.CallbackURL = false, ""
	if err := s.store.PutSetting(ctx, "github_signin", g); err != nil {
		internal(w, err)
		return
	}
	detail := "settings"
	if g.Enabled != before {
		detail = map[bool]string{true: "on", false: "off"}[g.Enabled]
	}
	s.audit(r, u, "settings.github_sign_in", "github", detail)
	s.getGitHubSignIn(w, r, u)
}

func (s *Server) githubConfig(ctx context.Context, r *http.Request, g GitHubSignIn) *oauth2.Config {
	return &oauth2.Config{
		ClientID: g.ClientID, ClientSecret: s.secret(ctx, githubSecretKey),
		Endpoint:    oauth2.Endpoint{AuthURL: githubOAuth.Auth, TokenURL: githubOAuth.Token, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL: s.githubCallbackFor(r),
		// The profile and the addresses, to read the primary one and whether
		// GitHub verified it. Nothing of the person's repositories.
		Scopes: []string{"read:user", "user:email"},
	}
}

func (s *Server) githubLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	g := s.githubSignIn(ctx)
	if !g.Enabled {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	st := flowState{State: randomID(16), Verifier: oauth2.GenerateVerifier(), Redirect: localRedirect(r.URL.Query().Get("redirect")), Exp: time.Now().Add(10 * time.Minute).Unix()}
	b, _ := json.Marshal(st)
	sealed, err := s.seal.Seal(b)
	if err != nil {
		internal(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Value: sealed, Path: "/auth/", HttpOnly: true, Secure: s.secureCookie(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, s.githubConfig(ctx, r, g).AuthCodeURL(st.State, oauth2.S256ChallengeOption(st.Verifier)), http.StatusFound)
}

// githubProfile is who the token belongs to. The numeric id is the
// identity: a login can be renamed and then claimed by someone else.
type githubProfile struct {
	ID            int64
	Login, Name   string
	AvatarURL     string
	Email         string
	EmailVerified bool
}

func githubWho(ctx context.Context, c *http.Client) (githubProfile, error) {
	get := func(path string, out any) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, githubOAuth.API+path, nil)
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("GitHub answered %s for %s", resp.Status, path)
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	var u struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := get("/user", &u); err != nil {
		return githubProfile{}, err
	}
	if u.ID == 0 || u.Login == "" {
		return githubProfile{}, errors.New("GitHub named no user")
	}
	p := githubProfile{ID: u.ID, Login: u.Login, Name: u.Name, AvatarURL: u.AvatarURL}
	// Only /user/emails says whether an address is verified, and a private
	// primary address is only there.
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if get("/user/emails", &emails) == nil {
		for _, e := range emails {
			if e.Primary {
				p.Email, p.EmailVerified = e.Email, e.Verified
			}
		}
	}
	return p, nil
}

func (s *Server) githubCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := func(msg string) {
		http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(msg), http.StatusFound)
	}
	g := s.githubSignIn(ctx)
	if !g.Enabled {
		back("GitHub sign-in is off")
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
	cfg := s.githubConfig(ctx, r, g)
	hc := &http.Client{Timeout: 15 * time.Second}
	tok, err := cfg.Exchange(context.WithValue(ctx, oauth2.HTTPClient, hc), r.URL.Query().Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		slog.Warn("github exchange", "err", err)
		back("GitHub refused the sign-in")
		return
	}
	p, err := githubWho(ctx, cfg.Client(context.WithValue(ctx, oauth2.HTTPClient, hc), tok))
	if err != nil {
		slog.Warn("github profile", "err", err)
		back("couldn't read who you are from GitHub")
		return
	}
	sub := "github|" + strconv.FormatInt(p.ID, 10)
	// Only an address GitHub verified matches an invitation or an
	// administrator named by email.
	matchEmail := ""
	if p.EmailVerified {
		matchEmail = p.Email
	}
	in := store.SignIn{DisplayName: firstNonEmpty(p.Name, p.Login), Email: matchEmail, EmailVerified: p.EmailVerified, AvatarURL: p.AvatarURL}
	firstSignInMu.Lock()
	defer firstSignInMu.Unlock()
	if u, err := s.store.UserBySubject(ctx, sub); err == nil {
		in.Username = u.Username
	} else if in.Username, err = s.freeUsername(ctx, usernameFrom(p.Login), sub, matchEmail); err != nil {
		internal(w, err)
		return
	}
	u, ok := s.admitOIDC(w, r, in, "github")
	if !ok {
		s.bindPending(ctx, in.Username, sub)
		return
	}
	if err := s.store.BindSubject(ctx, u.Username, sub); errors.Is(err, store.ErrSubjectTaken) {
		back("someone else signed in with that name at the same moment; try again")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	if err := s.startSignIn(w, r, u, "github"); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "user.sign_in", u.Username, "GitHub")
	http.Redirect(w, r, st.Redirect, http.StatusFound)
}

// bindPending ties a name that is waiting for approval to the GitHub
// account that asked for it, so the same person comes back to the same
// place in the queue and nobody else can sign in to it.
func (s *Server) bindPending(ctx context.Context, name, sub string) {
	u, err := s.store.UserByName(ctx, name)
	if err != nil || u.Status != store.StatusPending {
		return
	}
	if err := s.store.BindSubject(ctx, name, sub); err != nil && !errors.Is(err, store.ErrSubjectTaken) {
		slog.Warn("github pending bind", "user", name, "err", err)
	}
}
