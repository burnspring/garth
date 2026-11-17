package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// A person connects their own account on a git host, so a session on a
// project from that host fetches, pushes and opens pull requests as them:
// what they may do there is the host's to decide. Their token is sealed
// here and never enters a pod; the pod listener adds it on the way out.
// Opening a pull request is the agent's to do when asked, not a flow here. GitHub (an OAuth app, or a GitHub App's user tokens,
// which reach only the repositories it is installed on) and GitLab.

// hostAPI is the host's REST API base.
func hostAPI(h GitHost) string {
	b := strings.TrimRight(h.BaseURL, "/")
	switch h.Kind {
	case "github":
		if hostOf(b) == "github.com" {
			return "https://api.github.com"
		}
		return b + "/api/v3"
	case "gitlab":
		return b + "/api/v4"
	}
	return b
}

func (s *Server) oauthRedirect(r *http.Request, h GitHost) string {
	return strings.TrimSuffix(s.redirectFor(r), "/auth/callback") + "/auth/git/" + h.ID + "/callback"
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

var hostClient = &http.Client{Timeout: 30 * time.Second}

func hostCall(ctx context.Context, method, u, token string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "garth")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hostClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
			Error   any    `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Message
		if msg == "" {
			msg = fmt.Sprint(firstNonNil(e.Error, resp.Status))
		}
		return resp.StatusCode, errors.New(msg)
	}
	if out != nil {
		return resp.StatusCode, json.Unmarshal(raw, out)
	}
	return resp.StatusCode, nil
}

func firstNonNil(xs ...any) any {
	for _, x := range xs {
		if x != nil {
			return x
		}
	}
	return nil
}

// tokenEndpoint exchanges a code or a refresh token.
func (s *Server) tokenEndpoint(ctx context.Context, h GitHost, form url.Values) (tokenAnswer, error) {
	form.Set("client_id", h.ClientID)
	form.Set("client_secret", s.secret(ctx, "githost."+h.ID+".client_secret"))
	u := strings.TrimRight(h.BaseURL, "/") + "/login/oauth/access_token"
	if h.Kind == "gitlab" {
		u = strings.TrimRight(h.BaseURL, "/") + "/oauth/token"
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", u, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := hostClient.Do(req)
	if err != nil {
		return tokenAnswer{}, err
	}
	defer resp.Body.Close()
	var t tokenAnswer
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return t, fmt.Errorf("%s answered %s", h.Name, resp.Status)
	}
	if t.Error != "" || t.AccessToken == "" {
		return t, fmt.Errorf("%s refused: %s", h.Name, firstNonEmpty(t.ErrorDesc, t.Error, resp.Status))
	}
	return t, nil
}

func (s *Server) whoami(ctx context.Context, h GitHost, token string) (string, error) {
	var me struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	path := "/user"
	if _, err := hostCall(ctx, "GET", hostAPI(h)+path, token, nil, &me); err != nil {
		return "", err
	}
	return firstNonEmpty(me.Login, me.Username), nil
}

// ---- the connection: OAuth round trip ----

type gitConnOut struct {
	HostID      string     `json:"host_id"`
	Account     string     `json:"account,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

func (s *Server) myGit(w http.ResponseWriter, r *http.Request, u store.User) {
	out := []gitConnOut{}
	for _, h := range s.gitHosts(r.Context()) {
		if !h.Enabled {
			continue
		}
		o := gitConnOut{HostID: h.ID}
		if c, err := s.store.GitConnection(r.Context(), u.ID, h.ID); err == nil {
			o.Account, o.ConnectedAt = c.Account, &c.ConnectedAt
		}
		out = append(out, o)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) connectGit(w http.ResponseWriter, r *http.Request, u store.User) {
	h, ok := s.gitHost(r.Context(), r.PathValue("host"))
	if !ok || !h.Enabled {
		fail(w, http.StatusNotFound, "no such git host")
		return
	}
	if h.ClientID == "" || !h.SecretSet {
		fail(w, http.StatusBadRequest, "an administrator hasn't set up "+h.Name+" yet (Admin → Git hosts)")
		return
	}
	st := map[string]any{"u": u.ID, "h": h.ID, "n": randomID(8), "exp": time.Now().Add(10 * time.Minute).Unix()}
	b, _ := json.Marshal(st)
	sealed, err := s.seal.Seal(b)
	if err != nil {
		internal(w, err)
		return
	}
	q := url.Values{"client_id": {h.ClientID}, "redirect_uri": {s.oauthRedirect(r, h)}, "state": {base64.RawURLEncoding.EncodeToString([]byte(sealed))}}
	authURL := strings.TrimRight(h.BaseURL, "/") + "/login/oauth/authorize?"
	switch {
	case h.Kind == "gitlab":
		authURL = strings.TrimRight(h.BaseURL, "/") + "/oauth/authorize?"
		q.Set("response_type", "code")
		// Git over https and who the person is; not `api`, which is
		// everything they can do on the host and nothing here uses.
		q.Set("scope", "read_user read_repository write_repository")
	case h.Auth == "oauth":
		q.Set("scope", "repo") // an OAuth app reads and writes every repo the person has; Admin → Git hosts says so
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": authURL + q.Encode()})
}

func (s *Server) gitCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := func(msg string) {
		http.Redirect(w, r, "/me/connections?git_error="+url.QueryEscape(msg), http.StatusFound)
	}
	h, ok := s.gitHost(ctx, r.PathValue("host"))
	if !ok {
		back("no such git host")
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("state"))
	var st struct {
		U   int64  `json:"u"`
		H   string `json:"h"`
		Exp int64  `json:"exp"`
	}
	if err == nil {
		var opened []byte
		opened, err = s.seal.Open(string(raw))
		if err == nil {
			err = json.Unmarshal(opened, &st)
		}
	}
	if err != nil || st.H != h.ID || st.Exp < time.Now().Unix() {
		back("the connection took too long or didn't match; try again")
		return
	}
	// The browser must still be signed in as the person who started it.
	id, err := s.auth.LoginID(r)
	l, lerr := s.store.Login(ctx, id)
	if err != nil || lerr != nil || l.UserID != st.U {
		back("sign in as the person who started connecting, then try again")
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		back(firstNonEmpty(r.URL.Query().Get("error_description"), e))
		return
	}
	form := url.Values{"code": {r.URL.Query().Get("code")}, "redirect_uri": {s.oauthRedirect(r, h)}}
	if h.Kind == "gitlab" {
		form.Set("grant_type", "authorization_code")
	}
	t, err := s.tokenEndpoint(ctx, h, form)
	if err != nil {
		back(err.Error())
		return
	}
	account, err := s.whoami(ctx, h, t.AccessToken)
	if err != nil {
		back("connected, but couldn't read your account: " + err.Error())
		return
	}
	if err := s.saveConnection(ctx, st.U, h.ID, account, t); err != nil {
		internal(w, err)
		return
	}
	if u, err := s.store.UserByID(ctx, st.U); err == nil {
		s.audit(r, u, "git.connect", h.Name, "as "+account)
	}
	http.Redirect(w, r, "/me/connections", http.StatusFound)
}

func (s *Server) saveConnection(ctx context.Context, userID int64, hostID, account string, t tokenAnswer) error {
	tok, err := seal.SealString(s.seal, t.AccessToken)
	if err != nil {
		return err
	}
	ref, err := seal.SealString(s.seal, t.RefreshToken)
	if err != nil {
		return err
	}
	c := store.GitConnection{UserID: userID, HostID: hostID, Account: account, Token: tok, RefreshToken: ref}
	if t.ExpiresIn > 0 {
		e := time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
		c.ExpiresAt = &e
	}
	return s.store.PutGitConnection(ctx, c)
}

func (s *Server) disconnectGit(w http.ResponseWriter, r *http.Request, u store.User) {
	h, _ := s.gitHost(r.Context(), r.PathValue("host"))
	if err := s.store.DeleteGitConnection(r.Context(), u.ID, r.PathValue("host")); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "git.disconnect", firstNonEmpty(h.Name, r.PathValue("host")), "")
	s.myGit(w, r, u)
}

// tokenFor is the person's working token for a host, refreshed when it is
// about to expire (GitHub App user tokens last eight hours).
func (s *Server) tokenFor(ctx context.Context, userID int64, h GitHost) (store.GitConnection, string, error) {
	c, err := s.store.GitConnection(ctx, userID, h.ID)
	if err != nil {
		return c, "", err
	}
	tok, err := seal.OpenString(s.seal, c.Token)
	if err != nil {
		return c, "", err
	}
	if c.ExpiresAt != nil && time.Until(*c.ExpiresAt) < 5*time.Minute {
		ref, _ := seal.OpenString(s.seal, c.RefreshToken)
		if ref == "" {
			return c, "", errors.New("your " + h.Name + " connection expired; connect again")
		}
		t, err := s.tokenEndpoint(ctx, h, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}})
		if err != nil {
			return c, "", fmt.Errorf("your %s connection couldn't be renewed (%w); connect again", h.Name, err)
		}
		if err := s.saveConnection(ctx, userID, h.ID, c.Account, t); err != nil {
			return c, "", err
		}
		tok = t.AccessToken
	}
	return c, tok, nil
}

// GitToken is the pod listener's way to the person's credential for a host.
func (s *Server) GitToken(ctx context.Context, userID int64, host string) (string, string, bool) {
	for _, h := range s.gitHosts(ctx) {
		if h.Enabled && strings.EqualFold(hostOf(h.BaseURL), host) {
			c, tok, err := s.tokenFor(ctx, userID, h)
			if err != nil {
				return "", "", false
			}
			user := "x-access-token"
			if h.Kind == "gitlab" {
				user = "oauth2"
			}
			_ = c
			return user, tok, true
		}
	}
	return "", "", false
}

// pushUpstream carries a session's pushed branch on to its project's
// upstream, as the person: for a project from a git host, "commit and
// push" ends there, where the person (or the agent, asked to) opens a pull
// request.
func (s *Server) pushUpstream(h *hub, x store.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	p, err := s.store.Project(ctx, x.ProjectID)
	if err != nil || p.UpstreamURL == "" {
		return
	}
	say := func(text string) { h.broadcast(map[string]string{"type": "status", "text": text}) }
	gh, ok := s.gitHostFor(ctx, p.UpstreamURL)
	user, tok := "", ""
	if ok {
		var err error
		if _, tok, err = s.tokenFor(ctx, x.UserID, gh); err != nil {
			say(fmt.Sprintf("Pushed to Garth. To push %s to %s too, connect your %s account (Your profile → Connections).", x.Branch, gh.Name, gh.Name))
			return
		}
		user, _, _ = s.GitToken(ctx, x.UserID, hostOf(gh.BaseURL))
	}
	upstream, ok := s.httpsUpstream(ctx, p.UpstreamURL)
	if !ok {
		say("Pushed to Garth. " + hostOf(p.UpstreamURL) + " is reached over https only, and isn't a connected git host.")
		return
	}
	if pu, err := url.Parse(upstream); err != nil || s.guard().CheckPublic(ctx, pu.Hostname()) != nil {
		say("Pushed to Garth, but " + hostOf(upstream) + " is inside the network, which Garth doesn't push to.")
		return
	}
	rm, err := s.remote(user, tok)
	if err != nil {
		say("Pushed to Garth, but couldn't push on: " + err.Error())
		return
	}
	if err := s.git.PushUpstream(ctx, p.ID, upstream, x.Branch, rm); err != nil {
		slog.Warn("push upstream", "session", x.ID, "err", err)
		say("Pushed to Garth, but " + hostOf(p.UpstreamURL) + " refused " + x.Branch + ": " + lastLine(err.Error()))
		return
	}
	_ = s.store.Audit(ctx, x.Username, "git.upstream_push", repoPath(p.UpstreamURL), x.Branch+" (session "+x.ID+")")
	say("Pushed " + x.Branch + " to " + repoPath(p.UpstreamURL) + ".")
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
