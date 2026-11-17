package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// GitTokens gives the person's own credential for a git host, from their
// connection to it (Profile → Connections). No connection: fetch anonymously.
type GitTokens interface {
	GitToken(ctx context.Context, userID int64, host string) (username, token string, ok bool)
}

// upstreamForPod is /upstream/<host>/<owner>/<repo>[.git]/<git smart-HTTP
// path>: a git fetch, as the person, of a repository the project may use,
// or a push to the project's own upstream — any branch or tag; the git host's
// rules for the person decide what lands.
// Nothing but git's protocol passes: no host API, no other path.
func (s *Server) upstreamForPod(w http.ResponseWriter, r *http.Request) {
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
	host, repo, op, ok := splitUpstream(r.URL.Path)
	if !ok {
		http.Error(w, "garth: only git's smart HTTP protocol passes through here", http.StatusForbidden)
		return
	}
	service := op
	if op == "info/refs" {
		service = r.URL.Query().Get("service")
	}
	ctx := r.Context()
	p, err := s.store.Project(ctx, x.ProjectID)
	if err != nil {
		http.Error(w, "no project", http.StatusForbidden)
		return
	}
	rp := host + "/" + repo
	if !s.upstreamHostOK(ctx, host) {
		_ = s.store.Audit(ctx, x.Username, "git.upstream_refused", rp, "host not on the sandbox's egress list (session "+x.ID+")")
		http.Error(w, "garth: "+host+" isn't on this sandbox's egress list (Admin → Sandbox)", http.StatusForbidden)
		return
	}
	own := p.UpstreamURL != "" && repoPath(p.UpstreamURL) == strings.TrimSuffix(rp, ".git")
	switch service {
	case "git-upload-pack":
		if !own && !s.mayFetch(ctx, p, x.UserID, rp) {
			_ = s.store.Audit(ctx, x.Username, "git.upstream_refused", rp, "not a trusted source or one of the project's repositories (session "+x.ID+")")
			http.Error(w, fmt.Sprintf("garth: %s isn't a trusted source or one of this project's repositories (Project settings → Other repositories)", rp), http.StatusForbidden)
			return
		}
	case "git-receive-pack":
		if !own {
			http.Error(w, "garth: a session pushes only to its project's own upstream", http.StatusForbidden)
			return
		}
		if op == "git-receive-pack" {
			// Only the ref commands at the start are read here; the pack
			// behind them is passed through as it arrives, never held.
			refs, replay, err := pushedRefsFrom(r.Body, r.Header.Get("Content-Encoding") == "gzip")
			if err != nil {
				http.Error(w, "garth: "+err.Error(), http.StatusBadRequest)
				return
			}
			if len(refs) == 0 {
				http.Error(w, "garth: that push names no branch", http.StatusBadRequest)
				return
			}
			var names []string
			for _, ref := range refs {
				if !strings.HasPrefix(ref.name, "refs/heads/") && !strings.HasPrefix(ref.name, "refs/tags/") {
					http.Error(w, fmt.Sprintf("garth: a session pushes branches and tags upstream, not %s", ref.name), http.StatusForbidden)
					return
				}
				n := strings.TrimPrefix(strings.TrimPrefix(ref.name, "refs/heads/"), "refs/")
				if ref.delete {
					n += " (deleted)"
				}
				names = append(names, n)
			}
			r.Body = struct {
				io.Reader
				io.Closer
			}{replay, r.Body}
			_ = s.store.Audit(ctx, x.Username, "git.upstream_push", rp, strings.Join(names, ", ")+" (session "+x.ID+")")
			// Garth's copy follows what the host now has, whatever it accepted.
			defer func() { go s.syncFromUpstream(x, p, refs) }()
		}
	default:
		http.Error(w, "garth: only git fetch and push pass through here", http.StatusForbidden)
		return
	}
	if op == "git-upload-pack" {
		_ = s.store.Audit(ctx, x.Username, "git.upstream_fetch", rp, "session "+x.ID)
	}
	user, tok := "", ""
	if s.gitTokens != nil {
		user, tok, _ = s.gitTokens.GitToken(ctx, x.UserID, host)
	}
	target := &url.URL{Scheme: "https", Host: host}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/" + repo + "/" + op
			pr.Out.URL.RawPath = ""
			pr.Out.Host = host
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
			if tok != "" {
				pr.Out.SetBasicAuth(firstNonEmpty(user, "x-access-token"), tok)
			}
		},
		Transport:     s.upstreamTransport(),
		FlushInterval: 100 * time.Millisecond,
	}
	proxy.ServeHTTP(w, r)
}

// splitUpstream reads host, repository path and git operation from a path.
func splitUpstream(p string) (host, repo, op string, ok bool) {
	rest := strings.TrimPrefix(p, "/upstream/")
	host, rest, found := strings.Cut(rest, "/")
	if !found || !hostPattern.MatchString(strings.ToLower(host)) || strings.Contains(rest, "..") {
		return "", "", "", false
	}
	for _, suffix := range []string{"/info/refs", "/git-upload-pack", "/git-receive-pack"} {
		if strings.HasSuffix(rest, suffix) {
			repo = strings.TrimSuffix(rest, suffix)
			op = strings.TrimPrefix(suffix, "/")
			repo = strings.TrimSuffix(repo, ".git")
			if strings.Count(repo, "/") < 1 || strings.HasPrefix(repo, "/") {
				return "", "", "", false
			}
			return strings.ToLower(host), repo + ".git", op, true
		}
	}
	return "", "", "", false
}

// mayFetch: the trusted sources, or one of the project's declared
// repositories. A declared repository is fetched with the token of whoever
// runs the session, so it counts only once someone who could read it
// themselves declared it (fetchVerified); one declared before that was
// checked serves its project's owner alone.
func (s *Server) mayFetch(ctx context.Context, p store.Project, userID int64, rp string) bool {
	rp = strings.TrimSuffix(rp, ".git")
	if s.trustedSource(ctx, rp) {
		return true
	}
	declared := false
	for _, f := range p.FetchRepos {
		if strings.EqualFold(f, rp) {
			declared = true
		}
	}
	if !declared {
		return false
	}
	if userID == p.OwnerID {
		return true
	}
	for _, v := range s.fetchVerified(ctx, p.ID) {
		if strings.EqualFold(v, rp) {
			return true
		}
	}
	return false
}

// trustedSource says whether a repository (host/owner/name) is one an
// administrator lets every project use.
func (s *Server) trustedSource(ctx context.Context, rp string) bool {
	sp := s.sourcePolicy(ctx)
	switch sp.Mode {
	case "any":
		return true
	case "listed":
		for _, pat := range sp.Patterns {
			if matchSource(pat, rp) {
				return true
			}
		}
	}
	return false
}

// fetchVerified are the project's declared repositories that the person
// who declared them could read at the time.
func (s *Server) fetchVerified(ctx context.Context, projectID string) []string {
	var out []string
	_ = s.store.GetSetting(ctx, "fetch_verified."+projectID, &out)
	return out
}

// repoReadable says whether the person can read a repository themselves:
// git's own ref listing answers, with their connection to its host if they
// have one (so a public repository is readable by anyone). It is what stops
// a project's owner from listing a repository only a teammate can read and
// having the teammate's session fetch it for them.
func (s *Server) repoReadable(ctx context.Context, userID int64, rp string) bool {
	if s.cfg.RepoReadable != nil {
		return s.cfg.RepoReadable(ctx, userID, rp)
	}
	host, repo, ok := strings.Cut(rp, "/")
	if !ok || !hostPattern.MatchString(host) || strings.Contains(repo, "..") || !s.upstreamHostOK(ctx, host) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, (&url.URL{Scheme: "https", Host: host, Path: "/" + repo + ".git/info/refs", RawQuery: "service=git-upload-pack"}).String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "git/2.0 (garth)")
	if s.gitTokens != nil {
		if user, tok, ok := s.gitTokens.GitToken(ctx, userID, host); ok && tok != "" {
			req.SetBasicAuth(firstNonEmpty(user, "x-access-token"), tok)
		}
	}
	// No redirects: the answer must be this host's, about this repository.
	c := &http.Client{Transport: s.upstreamTransport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK && strings.Contains(resp.Header.Get("Content-Type"), "git-upload-pack")
}

// guard is the egress proxy's dialer rules for the control plane's own
// connections: the sandboxes' proxy when there is one.
func (s *Server) guard() *egress.Proxy {
	if s.egress != nil {
		return s.egress
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.bareGuard == nil {
		s.bareGuard = &egress.Proxy{}
	}
	return s.bareGuard
}

// remote is how the control plane's git reaches upstream as the person:
// through the outbound proxy, which refuses private addresses.
func (s *Server) remote(user, token string) (gitsvc.Remote, error) {
	s.outMu.Lock()
	out := s.outbound
	s.outMu.Unlock()
	if out == nil {
		o, err := s.guard().ListenOutbound()
		if err != nil {
			return gitsvc.Remote{}, err
		}
		s.outMu.Lock()
		if s.outbound == nil {
			s.outbound = o
		} else {
			o.Close()
		}
		out = s.outbound
		s.outMu.Unlock()
	}
	return gitsvc.Remote{Proxy: out.URL, User: user, Token: token}, nil
}

// httpsUpstream is an upstream's https address: an ssh:// or git@ one for a
// connected git host is rewritten (and fetched with the person's
// connection); any other is refused.
func (s *Server) httpsUpstream(ctx context.Context, raw string) (string, bool) {
	if strings.HasPrefix(raw, "https://") {
		return raw, true
	}
	if !strings.HasPrefix(raw, "ssh://") && !strings.HasPrefix(raw, "git@") {
		return "", false
	}
	gh, ok := s.gitHostFor(ctx, raw)
	if !ok {
		return "", false
	}
	rp := repoPath(raw)
	host := strings.ToLower(hostOf(gh.BaseURL))
	if !strings.HasPrefix(rp, host+"/") {
		return "", false
	}
	return strings.TrimRight(gh.BaseURL, "/") + strings.TrimPrefix(rp, host) + ".git", true
}

// upstreamHostOK says whether the control plane may reach an upstream's
// host: a public address, and — for /upstream — on the egress list or a
// git host an administrator connected.
func (s *Server) upstreamHostOK(ctx context.Context, host string) bool {
	if s.egressAllowed(ctx, host) {
		return true
	}
	for _, h := range s.gitHosts(ctx) {
		if h.Enabled && strings.EqualFold(hostOf(h.BaseURL), host) {
			return true
		}
	}
	return false
}

func (s *Server) upstreamTransport() http.RoundTripper {
	if s.egress != nil {
		// The proxy's dialer: no private addresses, whatever DNS says.
		return s.egress.Transport()
	}
	return http.DefaultTransport
}

type pushRef struct {
	name   string
	delete bool
}

// maxPushCommands bounds the ref commands read from a push before any of it
// is forwarded.
const maxPushCommands = 1 << 20

// pushedRefs reads the ref updates at the start of a receive-pack request:
// pkt-lines "<old> <new> <ref>[\0caps]" up to a flush packet.
func pushedRefs(body []byte, gz bool) ([]pushRef, error) {
	refs, _, err := pushedRefsFrom(bytes.NewReader(body), gz)
	return refs, err
}

// pushedRefsFrom reads the ref updates from the start of a push and returns
// them with a reader that gives the whole body again — what was read to find
// them, then the rest, untouched — so the pack is streamed, not buffered.
func pushedRefsFrom(body io.Reader, gz bool) ([]pushRef, io.Reader, error) {
	var seen bytes.Buffer
	var rd io.Reader = io.TeeReader(body, &seen)
	if gz {
		z, err := gzip.NewReader(rd)
		if err != nil {
			return nil, nil, fmt.Errorf("not a push request")
		}
		rd = z
	}
	// Whatever is read ahead of the commands is in seen, and replayed.
	br := bufio.NewReader(io.LimitReader(rd, maxPushCommands))
	var out []pushRef
	for {
		var lenHex [4]byte
		if _, err := io.ReadFull(br, lenHex[:]); err != nil {
			return nil, nil, fmt.Errorf("not a push request")
		}
		var n int
		if _, err := fmt.Sscanf(string(lenHex[:]), "%04x", &n); err != nil {
			return nil, nil, fmt.Errorf("not a push request")
		}
		if n == 0 {
			break
		}
		if n < 4 || n > 65520 {
			return nil, nil, fmt.Errorf("not a push request")
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(br, line); err != nil {
			return nil, nil, fmt.Errorf("not a push request")
		}
		s := string(line)
		if i := strings.IndexByte(s, 0); i >= 0 {
			s = s[:i]
		}
		// Split as git does, on single ASCII spaces: strings.Fields would
		// also trim Unicode spaces git keeps in a ref name, letting
		// "<branch>\u00a0" pass as the session's branch.
		f := strings.Split(strings.TrimSuffix(s, "\n"), " ")
		if len(f) != 3 || f[0] == "" || f[1] == "" || f[2] == "" {
			if strings.HasPrefix(s, "shallow ") || strings.HasPrefix(s, "push-cert") {
				continue
			}
			return nil, nil, fmt.Errorf("not a push request")
		}
		out = append(out, pushRef{name: f[2], delete: strings.Trim(f[1], "0") == ""})
	}
	return out, io.MultiReader(&seen, body), nil
}

// syncFromUpstream brings what a push through /upstream changed into the
// project's own repo, so Garth's copy matches the host: the default branch
// as the host has it (Garth never moves it for a project from a host), any
// other branch or tag only when that is a fast-forward, so work pushed here
// and refused there isn't lost. What the push deleted stays here.
func (s *Server) syncFromUpstream(x store.Session, p store.Project, refs []pushRef) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var specs []string
	for _, ref := range refs {
		if ref.delete || !gitsvc.ValidRef(strings.TrimPrefix(ref.name, "refs/")) {
			continue
		}
		spec := ref.name + ":" + ref.name
		if ref.name == "refs/heads/"+p.DefaultBranch {
			spec = "+" + spec
		}
		specs = append(specs, spec)
	}
	if len(specs) == 0 {
		return
	}
	upstream, ok := s.httpsUpstream(ctx, p.UpstreamURL)
	if !ok {
		return
	}
	user, tok := "", ""
	if gh, ok := s.gitHostFor(ctx, p.UpstreamURL); ok {
		if _, t, err := s.tokenFor(ctx, x.UserID, gh); err == nil {
			tok = t
			user, _, _ = s.GitToken(ctx, x.UserID, hostOf(gh.BaseURL))
		}
	}
	rm, err := s.remote(user, tok)
	if err != nil {
		slog.Warn("sync from upstream", "session", x.ID, "err", err)
		return
	}
	if err := s.git.FetchUpstream(ctx, p.ID, upstream, specs, rm); err != nil {
		slog.Warn("sync from upstream", "session", x.ID, "err", err)
	}
}

// importUpstream clones an https upstream as the person (their connection
// to its git host, if they have one), refusing private addresses.
func (s *Server) importUpstream(ctx context.Context, id, upstream string, userID int64) (string, error) {
	pu, err := url.Parse(upstream)
	if err != nil || pu.Hostname() == "" {
		return "", fmt.Errorf("%q is not a URL", upstream)
	}
	if err := s.guard().CheckPublic(ctx, pu.Hostname()); err != nil {
		return "", err
	}
	user, tok := "", ""
	if gh, ok := s.gitHostFor(ctx, upstream); ok {
		if _, t, err := s.tokenFor(ctx, userID, gh); err == nil {
			tok = t
			user, _, _ = s.GitToken(ctx, userID, hostOf(gh.BaseURL))
		}
	}
	rm, err := s.remote(user, tok)
	if err != nil {
		return "", err
	}
	return s.git.Import(ctx, id, upstream, rm)
}
