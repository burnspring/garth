package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// PodHandler is the pod-facing listener: everything a session pod may reach.
//
//   - /git/<project>.git: the project's repo, push confined to the session.
//   - /bedrock/…: the model gateway.
//   - /toft/session/…: the person's Toft install, with their key added here.
//   - /upstream/<host>/…: git fetches as the person, limited to what the
//     project may use; the one push is the session branch to its upstream.
//   - CONNECT and http:// URLs: the egress proxy, the way out to the internet.
//
// Each authenticates with the session token, and failed tokens from one pod
// address are slowed down.
func (s *Server) PodHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/bedrock/", s.limited(http.StripPrefix("/bedrock", s.gatewayHandler())))
	mux.Handle("/openrouter/", s.limited(http.StripPrefix("/openrouter", s.openRouterHandler())))
	mux.Handle("/git/", s.limited(http.HandlerFunc(s.gitForPod)))
	mux.Handle("/toft/session/", s.limited(http.HandlerFunc(s.toftForPod)))
	mux.Handle("/upstream/", s.limited(http.HandlerFunc(s.upstreamForPod)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || r.URL.IsAbs() {
			if s.egress == nil {
				http.Error(w, "garth: no egress proxy", http.StatusServiceUnavailable)
				return
			}
			s.limited(s.egress).ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) gatewayHandler() http.Handler {
	if s.gateway == nil {
		return http.NotFoundHandler()
	}
	return s.gateway
}

// ---- failed tokens, per pod address ----

type failures struct {
	mu sync.Mutex
	by map[string]*failCount
	// open is the requests in flight per pod address.
	open map[string]int
}

// enter counts a request from ip in, unless max are already in flight
// (max 0: no limit); the caller calls leave when it is done.
func (f *failures) enter(ip string, max int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if max > 0 && f.open[ip] >= max {
		return false
	}
	if f.open == nil {
		f.open = map[string]int{}
	}
	f.open[ip]++
	return true
}

func (f *failures) leave(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open[ip]--; f.open[ip] <= 0 {
		delete(f.open, ip)
	}
}

type failCount struct {
	n     int
	since time.Time
}

const (
	failWindow = time.Minute
	failMax    = 10
)

func podIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// blocked says whether this address has failed too often lately.
func (f *failures) blocked(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.by[ip]
	return c != nil && time.Since(c.since) < failWindow && c.n >= failMax
}

func (f *failures) fail(ip, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.by[ip]
	if c == nil || time.Since(c.since) > failWindow {
		// Addresses that failed a while ago are forgotten, so the table
		// stays the size of what is failing now.
		if len(f.by) > 4096 {
			for k, v := range f.by {
				if time.Since(v.since) > failWindow {
					delete(f.by, k)
				}
			}
		}
		c = &failCount{since: time.Now()}
		f.by[ip] = c
	}
	c.n++
	if c.n == failMax {
		slog.Warn("pod listener: repeated bad session tokens", "pod", ip, "path", path)
	}
}

// statusRecorder notes the status a handler answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// limited refuses an address that keeps presenting bad tokens, and counts
// the 401s and 407s a handler gives to a request that carried a token. One
// with none is git's or a proxy client's first try, made to be challenged
// before it sends the credentials it has; it guesses nothing, and counting
// it would block a sandbox after ten ordinary git commands in a minute. It also bounds what one pod address
// has in flight (PodMaxInFlight), so one sandbox can't take every
// connection, git process and proxy tunnel the control plane has.
func (s *Server) limited(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := podIP(r)
		if !s.fails.enter(ip, s.cfg.PodMaxInFlight) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "garth: too many requests in flight from this sandbox", http.StatusTooManyRequests)
			return
		}
		defer s.fails.leave(ip)
		if !s.fromOwnPod(r, ip) {
			s.fails.fail(ip, r.URL.Path)
			http.Error(w, "garth: this session token belongs to another sandbox", http.StatusUnauthorized)
			return
		}
		if s.fails.blocked(ip) {
			time.Sleep(time.Second) // slow, as well as refused
			http.Error(w, "garth: too many bad session tokens from this address", http.StatusTooManyRequests)
			return
		}
		if r.Method == http.MethodConnect {
			// A hijacked connection can't be wrapped; the proxy's own refusal counts.
			if !s.proxyTokenOK(r) && len(requestTokens(r)) > 0 {
				s.fails.fail(ip, "CONNECT")
			}
			h.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		if (rec.status == http.StatusUnauthorized || rec.status == http.StatusProxyAuthRequired) && len(requestTokens(r)) > 0 {
			s.fails.fail(ip, r.URL.Path)
		}
	})
}

// requestTokens is every session token a pod request carries, wherever a
// route may take one from: the proxy's or git's basic password, the
// gateway's bearer (or the bare header, which the gateways also accept),
// Toft's stand-in. All are checked, so a decoy in one header can't pass the
// check for the token the route reads from another.
func requestTokens(r *http.Request) []string {
	var out []string
	add := func(t string) {
		if t != "" {
			out = append(out, t)
		}
	}
	if _, pass, ok := parseProxyAuth(r.Header.Get("Proxy-Authorization")); ok {
		add(pass)
	}
	if _, pass, ok := r.BasicAuth(); ok {
		add(pass)
	}
	if a := r.Header.Get("Authorization"); a != "" {
		b := strings.TrimPrefix(a, "Bearer ")
		add(b)
		if t := strings.TrimPrefix(b, "toftgarth_"); t != b {
			add(t)
		}
	}
	return out
}

// notePodAddr remembers the address a claim's pod has.
func (s *Server) notePodAddr(claim, ip string) {
	s.podMu.Lock()
	defer s.podMu.Unlock()
	if s.podAddrs == nil {
		s.podAddrs = map[string]string{}
	}
	if len(s.podAddrs) > 10000 {
		clear(s.podAddrs)
	}
	s.podAddrs[claim] = ip
}

// fromOwnPod says whether a request's session token comes from that
// session's own pod (PodBind): a token read out of one sandbox is then no
// use from another. A request with no token, or one that resolves to no
// session, is the route's to refuse. Where the cluster rewrites pod
// addresses on the way to the listener this can't hold, hence "log".
func (s *Server) fromOwnPod(r *http.Request, ip string) bool {
	mode := s.cfg.PodBind
	if mode != "enforce" && mode != "log" {
		return true
	}
	for _, tok := range requestTokens(r) {
		x, err := s.store.SessionByToken(r.Context(), tok)
		if err == nil && !s.boundTo(r, x, ip) {
			return false
		}
	}
	return true
}

// boundTo says whether a request from ip may use session x's token (PodBind).
func (s *Server) boundTo(r *http.Request, x store.Session, ip string) bool {
	mode := s.cfg.PodBind
	if mode != "enforce" && mode != "log" {
		return true
	}
	s.podMu.Lock()
	want := s.podAddrs[x.Claim]
	s.podMu.Unlock()
	if want == "" {
		// Not seen yet (the control plane restarted): ask the cluster once.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		a, err := s.sandbox.Address(ctx, x.Claim, 2*time.Second)
		cancel()
		if err != nil {
			return true
		}
		want = a
		s.notePodAddr(x.Claim, a)
	}
	a, b := net.ParseIP(want), net.ParseIP(ip)
	if a == nil || b == nil || a.Equal(b) {
		return true
	}
	s.podMu.Lock()
	said := s.bindSaid[x.Claim+" "+ip]
	if s.bindSaid == nil || len(s.bindSaid) > 10000 {
		s.bindSaid = map[string]bool{}
	}
	s.bindSaid[x.Claim+" "+ip] = true
	s.podMu.Unlock()
	if !said {
		slog.Warn("pod listener: a session token came from an address that isn't its pod's", "session", x.ID, "pod", want, "from", ip, "mode", mode)
		_ = s.store.Audit(r.Context(), x.Username, "sandbox.token_elsewhere", x.ProjectID, fmt.Sprintf("session %s's token came from %s; its pod is %s (%s)", x.ID, ip, want, mode))
	}
	return mode != "enforce"
}

// noteIsolation records a shim's report on the isolation canary.
func (s *Server) noteIsolation(sessionID string, ok bool, detail string) {
	s.podMu.Lock()
	defer s.podMu.Unlock()
	if ok {
		s.isoOK = time.Now()
		return
	}
	if s.isoBad.IsZero() || time.Since(s.isoBad) > time.Hour {
		slog.Error("a sandbox reached an address the network policy should keep it from: the cluster isn't enforcing NetworkPolicy", "session", sessionID, "detail", detail)
	}
	s.isoBad, s.isoDetail = time.Now(), truncate(detail, 200)
}

// podSession resolves a request's session token. The caller answers a
// failure with 401, which limited counts against the pod's address. The
// session it resolves is bind-checked too: this is the token the route acts
// on, whatever else the request carries.
func (s *Server) podSession(w http.ResponseWriter, r *http.Request, token string) (store.Session, bool) {
	x, err := s.store.SessionByToken(r.Context(), token)
	if token == "" || err != nil {
		return store.Session{}, false
	}
	if !s.boundTo(r, x, podIP(r)) {
		return store.Session{}, false
	}
	return x, true
}

// ---- the project's repo ----

var gitPath = regexp.MustCompile(`^/git/([a-f0-9]+)\.git(/.*)?$`)

func (s *Server) gitForPod(w http.ResponseWriter, r *http.Request) {
	m := gitPath.FindStringSubmatch(r.URL.Path)
	if m == nil {
		http.NotFound(w, r)
		return
	}
	_, token, ok := r.BasicAuth()
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="garth"`)
		http.Error(w, "session token required", http.StatusUnauthorized)
		return
	}
	x, ok := s.podSession(w, r, token)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="garth"`)
		http.Error(w, "unknown or ended session", http.StatusUnauthorized)
		return
	}
	if x.ProjectID != m[1] {
		http.Error(w, "not this session's project", http.StatusForbidden)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/git-receive-pack") && r.Method == http.MethodPost && s.repoFull(r.Context(), x) {
		http.Error(w, "garth: this project's repository is at its size limit here; an administrator can raise it (GARTH_REPO_MAX_BYTES)", http.StatusInsufficientStorage)
		return
	}
	rules, ok := s.pushRules(r.Context(), x)
	if !ok {
		http.Error(w, "garth: you no longer have access to this project", http.StatusForbidden)
		return
	}
	s.git.Handler(x.ProjectID, x.Username, rules).ServeHTTP(w, r)
}

// pushRules are what the session's person may push to the project: any
// branch or tag, but the default branch stays the project's (not deleted),
// follows its git host for a project from one, and keeps the instructions to
// the owner where the project protects them — as the Merge button does.
func (s *Server) pushRules(ctx context.Context, x store.Session) (gitsvc.PushRules, bool) {
	p, err := s.store.ProjectFor(ctx, x.ProjectID, x.UserID)
	if err != nil || p.Role == store.RoleViewer {
		return gitsvc.PushRules{}, false
	}
	rules := gitsvc.PushRules{SessionID: x.ID, DefaultBranch: p.DefaultBranch, Policy: s.isPolicyProject(ctx, p.ID)}
	if p.UpstreamURL != "" {
		rules.Upstream = repoPath(p.UpstreamURL)
	}
	switch {
	case (p.OwnerMergesInstructions || rules.Policy) && p.Role != store.RoleOwner:
		rules.Guard = gitsvc.GuardInstructions
	case rules.Policy:
		rules.Guard = gitsvc.GuardPolicy
	}
	return rules, true
}

// repoFull says whether the session's project repository has reached the
// size limit, after dropping what nothing refers to. Every sandbox pushes
// into the one volume the control plane's own data is on, so a repository
// can't grow without bound.
func (s *Server) repoFull(ctx context.Context, x store.Session) bool {
	max := s.cfg.RepoMaxBytes
	if max <= 0 {
		return false
	}
	n, err := s.git.Size(ctx, x.ProjectID)
	if err != nil || n < max {
		return false
	}
	// Replaced snapshots are garbage until a gc; reclaim before refusing,
	// one repository at a time.
	s.compactMu.Lock()
	defer s.compactMu.Unlock()
	if err := s.git.Compact(ctx, x.ProjectID); err != nil {
		slog.Warn("compact", "project", x.ProjectID, "err", err)
	}
	if n, err = s.git.Size(ctx, x.ProjectID); err != nil || n < max {
		return false
	}
	slog.Warn("push refused: repository at its size limit", "project", x.ProjectID, "session", x.ID, "bytes", n, "limit", max)
	_ = s.store.Audit(ctx, x.Username, "git.push_refused", x.ProjectID, fmt.Sprintf("repository is %d MB, the limit is %d MB (session %s)", n>>20, max>>20, x.ID))
	return true
}

// ---- the egress proxy's view of the control plane ----

type egressPolicy struct{ s *Server }

func (s *Server) SetEgress(ca *egress.CA) {
	s.egressCA = ca
	s.egress = &egress.Proxy{CA: ca, Policy: egressPolicy{s}}
}

func (s *Server) proxyTokenOK(r *http.Request) bool {
	user, pass, ok := parseProxyAuth(r.Header.Get("Proxy-Authorization"))
	_ = user
	if !ok {
		return false
	}
	_, err := s.store.SessionByToken(r.Context(), pass)
	return err == nil
}

func parseProxyAuth(h string) (string, string, bool) {
	r := &http.Request{Header: http.Header{"Authorization": {h}}}
	return r.BasicAuth()
}

func (p egressPolicy) Session(ctx context.Context, token string) (egress.Session, bool) {
	x, err := p.s.store.SessionByToken(ctx, token)
	if err != nil {
		return egress.Session{}, false
	}
	return egress.Session{ID: x.ID, Username: x.Username}, true
}

func (p egressPolicy) Allowed(ctx context.Context, sess egress.Session, host string) bool {
	// A project secret doesn't open its host: anyone can make a project,
	// so only Admin → Sandbox's list decides where a sandbox goes.
	return p.s.egressAllowed(ctx, host)
}

func (p egressPolicy) Secrets(ctx context.Context, sess egress.Session, host string) map[string]string {
	x, err := p.s.store.Session(ctx, sess.ID)
	if err != nil {
		return nil
	}
	return p.s.secretsFor(ctx, x, host)
}

func (p egressPolicy) Refused(ctx context.Context, sess egress.Session, host, why string) {
	_ = p.s.store.Audit(ctx, sess.Username, "sandbox.egress_refused", host, why+" (session "+sess.ID+")")
}

// placeholder is what a sandbox holds instead of a secret's value.
func placeholder(sessionID, name string) string { return "garthsecret_" + sessionID + "_" + name }

func hostMatches(pattern, host string) bool {
	pattern, host = strings.ToLower(pattern), strings.ToLower(host)
	return pattern == host || (strings.HasPrefix(pattern, "*.") && strings.HasSuffix(host, pattern[1:]))
}

// secretsFor is, for a request from this session to host, each placeholder
// to replace and its value.
func (s *Server) secretsFor(ctx context.Context, x store.Session, host string) map[string]string {
	vs, err := s.store.ProjectVars(ctx, x.ProjectID)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, v := range vs {
		if !v.Secret {
			continue
		}
		for _, h := range v.Hosts {
			if hostMatches(h, host) {
				if val, err := openSecret(s, v.Value); err == nil {
					out[placeholder(x.ID, v.Name)] = val
				}
			}
		}
	}
	return out
}

func writeToftError(w http.ResponseWriter, status int, code, msg, hint string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code, "hint": hint})
}

// SetGitTokens installs where the person's git host tokens come from.
func (s *Server) SetGitTokens(g GitTokens) { s.gitTokens = g }
