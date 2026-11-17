package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// Deploying to Toft from a session, with no Toft key in the pod.
//
// The agent's toft is pointed at <pod-url>/toft/session/ with a stand-in
// token (toftgarth_<session token>). The person signs the session in from the
// Toft tab; the control plane runs Toft's device flow itself, as them, and
// keeps the key it gets in memory, for this session only. The pod listener
// swaps the stand-in for that key on the way to the install the person
// chose. When the session ends the key is revoked.
//
// Toft is to issue short-lived keys to an issuer it trusts (Toft
// work-remaining §9); until it does, the device flow's key, held here and
// revoked at the end, is the closest to it.

type toftKey struct {
	InstallID  string
	InstallURL string
	Key        string
	KeyName    string
	User       string
	Expires    time.Time
	// Exchanged is a toftx_ key Garth got by vouching for the person, not
	// one they signed in for; it is revoked by Toft's revoke route.
	Exchanged bool
}

type toftSession struct {
	install string              // the install the agent's toft goes to
	keys    map[string]*toftKey // by install id
	cancel  context.CancelFunc  // a device flow in progress
	// exchangeFail is the last refused exchange per install, retried after a minute.
	exchangeFail map[string]*exchangeFailure
}

func (s *Server) toftInstallFor(ctx context.Context, x store.Session) (ToftInstall, bool) {
	s.toftMu.Lock()
	want := s.toftOf(x.ID).install
	s.toftMu.Unlock()
	list := s.toftInstalls(ctx)
	if want == "" {
		if p, err := s.store.Project(ctx, x.ProjectID); err == nil {
			want = p.ToftInstall
		}
	}
	for _, t := range list {
		if t.ID == want {
			return t, true
		}
	}
	for _, t := range list {
		if t.IsDefault {
			return t, true
		}
	}
	return ToftInstall{}, false
}

// toftOf is the session's Toft state; the caller holds toftMu.
func (s *Server) toftOf(id string) *toftSession {
	if s.toftBy[id] == nil {
		s.toftBy[id] = &toftSession{keys: map[string]*toftKey{}, exchangeFail: map[string]*exchangeFailure{}}
	}
	return s.toftBy[id]
}

// onToft handles the session page's Toft messages: status, choosing the
// install, signing in. Only the session's person sends them.
func (s *Server) onToft(h *hub, x store.Session, raw []byte) {
	var m struct {
		Op        string `json:"op"`
		InstallID string `json:"install_id"`
		URL       string `json:"url"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	ctx := context.Background()
	s.toftMu.Lock()
	ts := s.toftOf(x.ID)
	s.toftMu.Unlock()
	switch m.Op {
	case "use":
		s.toftMu.Lock()
		ts.install = m.InstallID
		s.toftMu.Unlock()
		s.toftStatus(h, x)
	case "status":
		s.toftStatus(h, x)
	case "login":
		inst, ok := s.toftInstallFor(ctx, x)
		if m.InstallID != "" {
			for _, t := range s.toftInstalls(ctx) {
				if t.ID == m.InstallID {
					inst, ok = t, true
				}
			}
		} else if m.URL != "" {
			for _, t := range s.toftInstalls(ctx) {
				if strings.TrimRight(m.URL, "/") == t.URL {
					inst, ok = t, true
				}
			}
		}
		if !ok {
			h.broadcast(map[string]any{"type": "toft_result", "op": "login", "state": "failed", "output": "No Toft install is attached; an administrator adds one under Admin → Toft installs."})
			return
		}
		// Signed in through Garth already: a sign-in would only add a
		// personal key at Toft that this one makes needless.
		if k, _ := s.toftKeyFor(ctx, x, inst); k != nil && k.Exchanged {
			s.toftStatus(h, x)
			return
		}
		s.toftMu.Lock()
		if ts.cancel != nil {
			ts.cancel()
		}
		fctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		ts.cancel = cancel
		ts.install = inst.ID
		s.toftMu.Unlock()
		go s.toftDeviceFlow(fctx, h, x, inst)
	}
}

func (s *Server) toftStatus(h *hub, x store.Session) {
	inst, ok := s.toftInstallFor(context.Background(), x)
	out := "No Toft install is attached."
	viaGarth := false
	if ok {
		// Garth vouches for the person where Toft trusts it; no sign-in then.
		k, why := s.toftKeyFor(context.Background(), x, inst)
		switch {
		case k != nil && k.Exchanged:
			viaGarth = true
			out = fmt.Sprintf("Signed in to %s as %s, through Garth.", inst.Name, k.User)
		case k != nil:
			out = fmt.Sprintf("Signed in to %s as %s.", inst.Name, k.User)
		case why != "":
			out = fmt.Sprintf("Not signed in to %s. Garth couldn’t sign you in: %s.", inst.Name, strings.TrimSuffix(why, "."))
		default:
			out = fmt.Sprintf("Not signed in to %s.", inst.Name)
		}
	}
	h.broadcast(map[string]any{"type": "toft_result", "op": "status", "output": out, "install": inst.ID, "via_garth": viaGarth})
}

// toftClient is how the control plane talks to Toft installs.
var toftClient = &http.Client{Timeout: 30 * time.Second}

func toftCall(ctx context.Context, method, base, path, key string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "garth")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := toftClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return resp.StatusCode, fmt.Errorf("%s", e.Error)
	}
	if out != nil {
		return resp.StatusCode, json.Unmarshal(raw, out)
	}
	return resp.StatusCode, nil
}

// toftDeviceFlow signs the session in to inst as its person: ask for a
// code, show it, wait for them to approve it in their browser.
func (s *Server) toftDeviceFlow(ctx context.Context, h *hub, x store.Session, inst ToftInstall) {
	failed := func(msg string) {
		h.broadcast(map[string]any{"type": "toft_result", "op": "login", "state": "failed", "install": inst.ID, "output": msg})
	}
	var started struct {
		DeviceCode       string `json:"device_code"`
		UserCode         string `json:"user_code"`
		VerificationURI  string `json:"verification_uri"`
		VerificationFull string `json:"verification_uri_complete"`
		Interval         int    `json:"interval"`
	}
	if code, err := toftCall(ctx, "POST", inst.URL, "/api/v1/auth/cli/device", "", map[string]string{"hostname": "garth session " + x.ID, "version": "garth"}, &started); err != nil {
		if code == http.StatusNotFound {
			failed(inst.Name + " doesn't offer API keys, so a session can't sign in to it; an administrator there turns them on.")
		} else {
			failed("Couldn't start signing in to " + inst.Name + ": " + err.Error())
		}
		return
	}
	link := firstNonEmpty(started.VerificationFull, started.VerificationURI)
	h.broadcast(map[string]any{"type": "toft_result", "op": "login", "state": "waiting", "install": inst.ID, "code": started.UserCode, "link": link})
	wait := time.Duration(max(started.Interval, 2)) * time.Second
	for {
		select {
		case <-ctx.Done():
			failed("The code expired before it was approved.")
			return
		case <-time.After(wait):
		}
		var ans struct {
			Status string `json:"status"`
			Token  string `json:"token"`
			User   struct {
				Login string `json:"login"`
				Email string `json:"email"`
			} `json:"user"`
			Key struct {
				Name      string    `json:"name"`
				ExpiresAt time.Time `json:"expires_at"`
			} `json:"key"`
		}
		_, err := toftCall(ctx, "POST", inst.URL, "/api/v1/auth/cli/device/token", "", map[string]string{"device_code": started.DeviceCode}, &ans)
		if err != nil && strings.Contains(err.Error(), "slow") {
			wait += time.Second
			continue
		}
		if err != nil {
			failed("Signing in failed: " + err.Error())
			return
		}
		switch ans.Status {
		case "pending":
			continue
		case "denied":
			failed("That sign-in was refused in the browser.")
			return
		case "expired":
			failed("The code expired before it was approved.")
			return
		case "approved":
			who := firstNonEmpty(ans.User.Email, ans.User.Login)
			// The key it replaces, a sign-in's or an exchanged one, is revoked.
			s.toftMu.Lock()
			s.keepToftKey(context.Background(), x.ID, &toftKey{InstallID: inst.ID, InstallURL: inst.URL, Key: ans.Token, KeyName: ans.Key.Name, User: who, Expires: ans.Key.ExpiresAt})
			s.toftMu.Unlock()
			_ = s.store.Audit(context.Background(), x.Username, "toft.sign_in", inst.URL, "as "+who+" from session "+x.ID)
			h.broadcast(map[string]any{"type": "toft_result", "op": "login", "state": "signed_in", "install": inst.ID, "output": "Signed in as " + who})
			h.broadcast(map[string]any{"type": "status", "text": fmt.Sprintf("Signed in to %s; the agent's toft now deploys as %s there.", inst.Name, who)})
			s.toftStatus(h, x)
			s.resumeAfterToftSignIn(h, inst.Name, who)
			return
		default:
			failed("Toft answered " + ans.Status)
			return
		}
	}
}

// endToft revokes the session's Toft keys and forgets them. Each waits in
// the store until Toft confirms it is revoked.
func (s *Server) endToft(sessionID string) {
	s.toftMu.Lock()
	ts := s.toftBy[sessionID]
	delete(s.toftBy, sessionID)
	s.toftMu.Unlock()
	if ts != nil && ts.cancel != nil {
		ts.cancel()
	}
	if err := s.store.EndToftKeys(context.Background(), sessionID); err != nil {
		slog.Warn("toft: ending keys", "session", sessionID, "err", err)
		if ts != nil {
			for _, k := range ts.keys {
				go func(k toftKey) { _ = revokeToftKey(k) }(*k)
			}
		}
		return
	}
	s.kickRevoke()
}

// revokeToftKey revokes a key at its install, the holder's way: RFC 7009's
// revocation, possession being the authority, for an exchanged key and a
// sign-in's personal key alike. A key may not list or delete keys at Toft,
// so this is the only way a key Garth holds can end before it expires.
//
// The route answers 200 whatever it was given, and a Toft from before a key
// could end itself answers 200 for a personal key and ends nothing; so a
// personal key is asked afterwards whether it still works, and one that does
// is an error, tried again until the key expires. An error is one worth
// trying again; a key Toft no longer accepts is as good as revoked.
func revokeToftKey(k toftKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(k.InstallURL, "/")+"/api/v1/auth/token-exchange/revoke", strings.NewReader(url.Values{"token": {k.Key}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "garth")
	res, err := toftClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 500 {
		return fmt.Errorf("revoking: %s", res.Status)
	}
	if k.Exchanged {
		return nil
	}
	code, err := toftCall(ctx, "GET", k.InstallURL, "/api/v1/auth/me", k.Key, nil, nil)
	switch {
	case gone(code):
		return nil
	case err != nil:
		return fmt.Errorf("checking the key ended: %w", err)
	}
	return fmt.Errorf("the key still works after its revocation: %s doesn't let a key end itself yet (Toft 582a8d80), so it lasts until it expires", k.InstallURL)
}

// gone: Toft refused the key itself, so it is revoked or expired already.
func gone(code int) bool { return code == http.StatusUnauthorized || code == http.StatusNotFound }

// toftForPod is the agent's toft, reaching the chosen install as the person.
func (s *Server) toftForPod(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(tok, "toftgarth_") {
		writeToftError(w, http.StatusUnauthorized, "invalid_key", "this is Garth's Toft route; it takes the session's TOFT_TOKEN", "")
		return
	}
	x, ok := s.podSession(w, r, strings.TrimPrefix(tok, "toftgarth_"))
	if !ok {
		writeToftError(w, http.StatusUnauthorized, "invalid_key", "this session has ended", "")
		return
	}
	if s.guestDriving(x.ID) {
		writeToftError(w, http.StatusForbidden, "forbidden", "a guest is driving this session, so it can't deploy as "+x.Username+" until they stop", "")
		return
	}
	inst, ok := s.toftInstallFor(r.Context(), x)
	if !ok {
		writeToftError(w, http.StatusServiceUnavailable, "no_install", "no Toft install is attached to Garth", "an administrator adds one under Admin → Toft installs")
		return
	}
	k, why := s.toftKeyFor(r.Context(), x, inst)
	if k == nil {
		hint := "ask the person to sign the session in from the Toft tab; no key is kept in the sandbox"
		if why != "" {
			hint = "Garth couldn't sign them in (" + why + "); " + hint
		}
		if h := s.liveHub(x.ID); h != nil {
			h.mu.Lock()
			h.toftRefused = time.Now()
			h.mu.Unlock()
		}
		writeToftError(w, http.StatusUnauthorized, "not_signed_in", fmt.Sprintf("this session isn't signed in to %s", inst.Name), hint)
		return
	}
	target, err := url.Parse(inst.URL)
	if err != nil {
		writeToftError(w, http.StatusBadGateway, "internal", "the install's address is not valid", "")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/toft/session")
	if !toftRouteAllowed(rest) {
		_ = s.store.Audit(r.Context(), x.Username, "toft.request_refused", inst.URL, r.Method+" "+rest+" (session "+x.ID+")")
		writeToftError(w, http.StatusForbidden, "forbidden", "a session reaches Toft to deploy and to read what it deployed; "+rest+" isn't part of that", "")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		_ = s.store.Audit(r.Context(), x.Username, "toft.request", inst.URL, r.Method+" "+rest+" (session "+x.ID+")")
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimRight(target.Path, "/") + rest
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			pr.Out.Header.Set("Authorization", "Bearer "+k.Key)
			pr.Out.Header.Del("Cookie")
			// Tells Toft the app is deployed from Garth, which turns on
			// Open in Garth on its page.
			pr.Out.Header.Set(garthDeployHeader, "1")
		},
		ModifyResponse: func(resp *http.Response) error {
			s.noteDeploy(resp, x, inst, k.Key)
			return nil
		},
		FlushInterval: 100 * time.Millisecond,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeToftError(w, http.StatusBadGateway, "internal", "couldn't reach "+inst.Name+": "+err.Error(), "")
		},
	}
	rp.ServeHTTP(w, r)
}

// toftRoutes are what the agent's toft uses: apps and their deploys, logs,
// jobs and environment; stored files; the install's configuration; and who
// the key is. Nothing that manages keys, sign-ins, people or the install.
var toftRoutes = []string{"/api/v1/apps", "/api/v1/store", "/api/v1/config", "/api/v1/groups", "/api/v1/sdk",
	"/api/v1/auth/me", "/api/v1/me/capabilities", "/api/v1/me/storage", "/api/v1/me"}

// toftRouteAllowed says whether a path the pod asked for is one of them:
// the route itself or something under it. /api/v1/me is itself only, so
// /api/v1/me/api-keys isn't reached through it.
func toftRouteAllowed(p string) bool {
	if strings.Contains(p, "..") || strings.Contains(p, "//") {
		return false
	}
	for _, rt := range toftRoutes {
		if p == rt || (rt != "/api/v1/me" && rt != "/api/v1/auth/me" && strings.HasPrefix(p, rt+"/")) {
			return true
		}
	}
	return false
}

// openSecret unseals a stored secret.
func openSecret(s *Server, v string) (string, error) {
	if v == "" {
		return "", errors.New("empty")
	}
	return seal.OpenString(s.seal, v)
}

// resumeAfterToftSignIn tells the agent the session is signed in when its
// toft was refused for not being, within the last half hour: it stopped to
// ask the person, and would otherwise wait for them to say so. The note is
// a follow-up, so an agent still working reads it after its current step.
func (s *Server) resumeAfterToftSignIn(h *hub, install, who string) {
	h.mu.Lock()
	refused := h.toftRefused
	h.toftRefused = time.Time{}
	h.mu.Unlock()
	if refused.IsZero() || time.Since(refused) > 30*time.Minute {
		return
	}
	msg := fmt.Sprintf("The person signed this session in to %s (as %s), so toft works now. Carry on with what you were doing when it wasn't signed in.", install, who)
	if err := h.send(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": msg, "streamingBehavior": "followUp"}}); err != nil {
		slog.Warn("toft: telling the agent it's signed in", "session", h.id, "err", err)
	}
}
