// Package server is the control plane's HTTP surface.
//
// Two listeners, deliberately separate:
//
//   - UI: the browser API and the session WebSocket. Cookie auth.
//   - Pod: only what a session pod may reach — /git (the project's repo),
//     /bedrock (the model gateway), and the routes that act as the person
//     without handing the pod a credential. Bound to the cluster bridge so
//     session pods can reach it and nothing else can. A pod authenticates
//     with its session token and touches nothing but its own session.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

type Config struct {
	PodURL        string   // how a pod reaches the pod listener, e.g. http://10.42.0.1:8091
	OpenRouterURL string   // OpenRouter's API, for a key saved on Admin → Models; "" is openrouter.DefaultURL
	Model         string   // default model id, used to seed the models table
	Models        []string // models the gateway allows, used to seed the models table
	ShimPort      int      // the shim's port in the pod
	StartTimeout  time.Duration
	// DevSignIn allows the bare-username sign-in. Off once OIDC is set up,
	// unless the administrator keeps it.
	DevSignIn bool
	// PodMaxInFlight is how many requests one pod address may have in
	// flight on the pod listener at once (tunnels through the egress proxy
	// included); 0 is no limit.
	PodMaxInFlight int
	// RepoMaxBytes is the most one project's repository may hold before
	// pushes from sandboxes are refused; 0 is no limit.
	RepoMaxBytes int64
	// RepoReadable overrides how Garth asks a git host whether a person
	// can read a repository (tests).
	RepoReadable func(ctx context.Context, userID int64, repo string) bool
	// PodBind is whether a session token is taken only from its own pod's
	// address: "enforce", "log" (say so and let it through) or "off".
	PodBind string
	// IsolationCanary is an address (host:port) the network policy must
	// keep sandboxes from — the UI listener, as pods would reach it. Each
	// shim tries it; one that gets through means the policy isn't enforced.
	IsolationCanary string
	// TrustedProxies are the peers whose X-Forwarded-For and -Proto are
	// believed (the ingress); nil means loopback only.
	TrustedProxies []*net.IPNet
	// DataDir is reported on the System page.
	DataDir string
	// Version and Commit are the build's, reported on the System page.
	Version, Commit string
	// PublicURL stands in for a learned public address (tests); see publicurl.go.
	PublicURL string
}

// Sandbox is what the control plane needs from the cluster: a pod per
// session, claimed from a warm pool and released when the session ends.
type Sandbox interface {
	Claim(ctx context.Context, name, pool, template string, labels map[string]string) error
	Address(ctx context.Context, name string, timeout time.Duration) (string, error)
	Release(ctx context.Context, name string) error
}

type Server struct {
	cfg     Config
	public  publicAddr
	store   *store.Store
	auth    *auth.Auth
	git     *gitsvc.Service
	sandbox Sandbox
	gateway http.Handler
	// orGateway and orCatalog are OpenRouter's, when it is set up: from the
	// key an administrator saved on Admin → Models, swapped in while Garth runs. Read through openRouter.
	orMu      sync.RWMutex
	orGateway http.Handler
	orCatalog OpenRouterCatalog
	web       fs.FS
	seal      seal.Sealer
	catalog   Catalog
	started   time.Time

	egress   *egress.Proxy
	egressCA *egress.CA
	// The control plane's own git goes out through outbound (lazily started).
	outMu     sync.Mutex
	outbound  *egress.Outbound
	bareGuard *egress.Proxy
	gitTokens GitTokens
	fails     failures

	// What the pod listener and the System page know about pods: each
	// claim's address, and what shims last said of the isolation canary.
	podMu     sync.Mutex
	podAddrs  map[string]string
	bindSaid  map[string]bool
	isoOK     time.Time
	isoBad    time.Time
	isoDetail string
	compactMu sync.Mutex

	toftMu sync.Mutex
	toftBy map[string]*toftSession // sessions' Toft sign-ins, kept in the store too (toftkeys.go)
	shipMu sync.Mutex
	ships  map[string]*shipState // a fix session's Ship, by session (ship.go)
	// revoking is held while Toft keys are being revoked.
	revoking chan struct{}
	iss      issuer // Garth's signing key, as Toft's trusted issuer

	// bg is background work a clean shutdown (or a test) waits for.
	bg sync.WaitGroup

	mu        sync.Mutex
	starting  map[string]bool      // session ids whose pod is being brought up
	startLogs map[string]*startLog // what each start-up has done so far (startlog.go)
	hubs      map[string]*hub      // live sessions' connections to their pods
	pausing   map[string]bool      // sessions the reaper is pausing
}

func New(cfg Config, st *store.Store, a *auth.Auth, g *gitsvc.Service, sb Sandbox, gw http.Handler, web fs.FS, sl seal.Sealer) *Server {
	s := &Server{cfg: cfg, store: st, auth: a, git: g, sandbox: sb, gateway: gw, web: web, seal: sl, started: time.Now(), starting: map[string]bool{}, hubs: map[string]*hub{}, pausing: map[string]bool{},
		toftBy: map[string]*toftSession{}, revoking: make(chan struct{}, 1), fails: failures{by: map[string]*failCount{}}}
	s.gitTokens = s
	return s
}

// Init runs once at start.
func (s *Server) Init(ctx context.Context) error {
	if err := s.seedSources(ctx); err != nil {
		return err
	}
	s.loadPublicURL(ctx)
	// A send under way when Garth stopped is finished as it stands.
	if n, err := s.store.AbandonInterruptedSends(ctx); err != nil {
		slog.Warn("announcements", "err", err)
	} else if n > 0 {
		slog.Warn("announcements: recipients abandoned by a restart; resend them from Admin → Messages", "count", n)
	}
	// Repos made before the hook learned WIP refs get the new one.
	if ps, err := s.store.AllProjects(ctx); err == nil {
		for _, p := range ps {
			if err := s.git.EnsureHook(p.ID); err != nil {
				slog.Warn("hook", "project", p.ID, "err", err)
			}
		}
	}
	if err := s.SealIssuerKey(); err != nil {
		return fmt.Errorf("issuer key: %w", err)
	}
	if err := s.LoadToftKeys(ctx); err != nil {
		return fmt.Errorf("toft keys: %w", err)
	}
	// Session tokens from before they were hashed.
	if err := s.store.HashSessionTokens(ctx, func(t string) (string, error) { return seal.SealString(s.seal, t) }); err != nil {
		return fmt.Errorf("hash session tokens: %w", err)
	}
	return s.seedModels(ctx)
}

// Wait waits for background clean-up to finish.
func (s *Server) Wait() { s.bg.Wait() }

// ResolveToken is the gateway's view of a session token.
func ResolveToken(st *store.Store) func(context.Context, string) (store.Session, bool) {
	return func(ctx context.Context, token string) (store.Session, bool) {
		x, err := st.SessionByToken(ctx, token)
		return x, err == nil
	}
}

// newSessionToken is a fresh pod credential and its sealed copy, which is
// all the database keeps of it besides its hash.
func (s *Server) newSessionToken() (string, string, error) {
	tok := randomID(24)
	sealed, err := seal.SealString(s.seal, tok)
	return tok, sealed, err
}

// sessionToken is a live session's token, for its pod.
func (s *Server) sessionToken(x store.Session) (string, error) {
	if x.Token != "" {
		return x.Token, nil
	}
	if x.TokenSealed == "" {
		return "", errors.New("this session has no live token")
	}
	return seal.OpenString(s.seal, x.TokenSealed)
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// failWith is fail with extra fields the UI reads (a refusal's reason).
func failWith(w http.ResponseWriter, status int, msg string, extra map[string]any) {
	body := map[string]any{"error": msg}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, status, body)
}

// internal answers a server-side failure with a reference only; the detail
// (paths, queries, upstream replies) goes to the log under that reference.
func internal(w http.ResponseWriter, err error) {
	ref := randomID(4)
	slog.Error("internal error", "ref", ref, "err", err)
	failWith(w, http.StatusInternalServerError, "something went wrong on the server (reference "+ref+")", map[string]any{"ref": ref})
}

// decode reads a JSON body of at most 1 MiB.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return false
	}
	return true
}

// decodeOptional reads a JSON body that may be empty.
func decodeOptional(r *http.Request, v any) error {
	err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// UIHandler is the browser-facing mux.
func (s *Server) UIHandler() http.Handler {
	mux := http.NewServeMux()
	u, a := s.withUser, s.withAdmin

	// Signing in and who you are.
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST "+localAdminLoginPath, s.localAdminLogin)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/auth/methods", s.signInMethods)
	mux.HandleFunc("GET /auth/login", s.oidcLogin)
	mux.HandleFunc("GET /auth/callback", s.oidcCallback)
	mux.HandleFunc("GET /auth/github/login", s.githubLogin)
	mux.HandleFunc("GET /auth/github/callback", s.githubCallback)
	mux.HandleFunc("GET /api/me", u(s.me))
	mux.HandleFunc("GET /api/me/profile", u(s.getProfile))
	mux.HandleFunc("PATCH /api/me/profile", u(s.patchProfile))
	mux.HandleFunc("GET /api/me/sign-ins", u(s.signIns))
	mux.HandleFunc("GET /api/users/{name}/avatar", u(s.userAvatar))
	mux.HandleFunc("DELETE /api/me/sign-ins/{id}", u(s.revokeSignIn))
	mux.HandleFunc("DELETE /api/me/sign-ins", u(s.revokeOtherSignIns))

	// Projects and sessions.
	mux.HandleFunc("GET /api/projects", u(s.listProjects))
	mux.HandleFunc("POST /api/projects", u(s.createProject))
	mux.HandleFunc("GET /api/projects/{id}", u(s.getProject))
	mux.HandleFunc("DELETE /api/projects/{id}", u(s.deleteProject))
	mux.HandleFunc("PUT /api/projects/{id}/members", u(s.putMembers))
	mux.HandleFunc("PATCH /api/projects/{id}", u(s.patchProject))
	mux.HandleFunc("GET /api/projects/{id}/extras", u(s.getExtras))
	mux.HandleFunc("PUT /api/projects/{id}/groups", u(s.putProjectGroups))
	mux.HandleFunc("POST /api/projects/{id}/transfer", u(s.transferProject))
	mux.HandleFunc("GET /api/projects/{id}/settings", u(s.getSettings))
	mux.HandleFunc("GET /api/projects/{id}/toft-apps", u(s.listToftApps))
	mux.HandleFunc("POST /api/projects/{id}/toft-apps", u(s.addToftApp))
	mux.HandleFunc("DELETE /api/projects/{id}/toft-apps/{install}/{app}", u(s.removeToftApp))
	mux.HandleFunc("POST /api/open/toft", u(s.openFromToft))
	mux.HandleFunc("PATCH /api/projects/{id}/settings", u(s.patchSettings))
	mux.HandleFunc("PUT /api/projects/{id}/vars/{name}", u(s.putVar))
	mux.HandleFunc("DELETE /api/projects/{id}/vars/{name}", u(s.deleteVar))
	mux.HandleFunc("PUT /api/me/favorites/{id}", u(s.setFavorite))
	mux.HandleFunc("DELETE /api/me/favorites/{id}", u(s.setFavorite))
	mux.HandleFunc("GET /api/groups", u(s.listGroups))
	mux.HandleFunc("POST /api/groups", u(s.createGroup))
	mux.HandleFunc("GET /api/groups/{id}", u(s.getGroup))
	mux.HandleFunc("PATCH /api/groups/{id}", u(s.patchGroup))
	mux.HandleFunc("DELETE /api/groups/{id}", u(s.deleteGroup))
	mux.HandleFunc("POST /api/groups/{id}/members", u(s.addGroupMembers))
	mux.HandleFunc("PUT /api/admin/groups/{id}/defaults", a(s.putGroupDefaults))
	mux.HandleFunc("GET /api/admin/tags", a(s.listTags))
	mux.HandleFunc("GET /api/admin/org-policy", a(s.getOrgPolicy))
	mux.HandleFunc("PUT /api/admin/org-policy", a(s.putOrgPolicy))
	mux.HandleFunc("POST /api/admin/tags", a(s.createTag))
	mux.HandleFunc("PATCH /api/admin/tags/{key}", a(s.patchTag))
	mux.HandleFunc("DELETE /api/admin/tags/{key}", a(s.deleteTag))
	mux.HandleFunc("PUT /api/admin/users/{name}/tags", a(s.putUserTags))
	mux.HandleFunc("PUT /api/admin/groups/{id}/tags", a(s.putGroupTags))
	mux.HandleFunc("GET /api/sandbox/templates", u(s.listTemplates))
	mux.HandleFunc("GET /api/projects/{id}/tree", u(s.projectTree))
	mux.HandleFunc("GET /api/projects/{id}/blob", u(s.projectBlob))
	mux.HandleFunc("GET /api/projects/{id}/archive", u(s.projectArchive))
	mux.HandleFunc("GET /api/projects/{id}/branches", u(s.projectBranches))
	mux.HandleFunc("POST /api/projects/{id}/sessions", u(s.startSession))
	mux.HandleFunc("GET /api/starters", u(s.listStarters))
	mux.HandleFunc("POST /api/projects/{id}/archive", u(s.archiveProject))
	mux.HandleFunc("DELETE /api/projects/{id}/archive", u(s.unarchiveProject))
	mux.HandleFunc("GET /api/sessions/{id}", u(s.getSession))
	mux.HandleFunc("DELETE /api/sessions/{id}", u(s.stopSession))
	mux.HandleFunc("POST /api/sessions/{id}/delete", u(s.deleteSession))
	mux.HandleFunc("POST /api/sessions/{id}/merge", u(s.mergeSession))
	mux.HandleFunc("GET /api/sessions/{id}/ship", u(s.getShip))
	mux.HandleFunc("POST /api/sessions/{id}/ship", u(s.shipSession))
	mux.HandleFunc("POST /api/sessions/{id}/ship/rollback", u(s.rollbackShip))
	mux.HandleFunc("GET /api/sessions/{id}/instruction-changes", u(s.instructionChanges))
	mux.HandleFunc("GET /api/sessions/{id}/instructions", u(s.sessionInstructions))
	mux.HandleFunc("GET /api/sessions/{id}/ws", u(s.relay))
	mux.HandleFunc("POST /api/sessions/{id}/pause", u(s.pauseSession))
	mux.HandleFunc("POST /api/sessions/{id}/resume", u(s.resumeSession))
	mux.HandleFunc("GET /api/sessions/{id}/guests", u(s.getGuests))
	mux.HandleFunc("PUT /api/sessions/{id}/guests", u(s.putGuests))
	mux.HandleFunc("GET /api/sessions/{id}/transcript", u(s.transcript))
	mux.HandleFunc("GET /api/sessions/{id}/toft/apps", u(s.sessionToftApps))

	// Spend, models and policies.
	mux.HandleFunc("GET /api/me/usage", u(s.myUsage))
	mux.HandleFunc("GET /api/me/sessions", u(s.mySessions))
	mux.HandleFunc("GET /api/me/spend", u(s.mySpend))
	mux.HandleFunc("GET /api/projects/{id}/spend", u(s.projectSpend))
	mux.HandleFunc("GET /api/models", u(s.listModels))
	mux.HandleFunc("POST /api/models/{id}/request", u(s.requestModel))
	mux.HandleFunc("GET /api/policies", u(s.getPolicies))
	mux.HandleFunc("GET /api/admin/overview", a(s.adminOverview))
	mux.HandleFunc("GET /api/admin/users/{name}", a(s.adminUser))
	mux.HandleFunc("GET /api/admin/users/{name}/spend", a(s.userSpend))
	mux.HandleFunc("GET /api/admin/spend", a(s.orgSpend))
	mux.HandleFunc("GET /api/admin/models", a(s.adminModels))
	mux.HandleFunc("GET /api/admin/models/catalog", a(s.modelCatalog))
	mux.HandleFunc("GET /api/admin/models/openrouter", a(s.openRouterCatalog))
	mux.HandleFunc("GET /api/admin/openrouter/key", a(s.openRouterKey))
	mux.HandleFunc("PUT /api/admin/openrouter/key", a(s.putOpenRouterKey))
	mux.HandleFunc("DELETE /api/admin/openrouter/key", a(s.deleteOpenRouterKey))
	mux.HandleFunc("POST /api/admin/models", a(s.adminAddModel))
	mux.HandleFunc("PATCH /api/admin/models/{id}", a(s.adminPatchModel))
	mux.HandleFunc("DELETE /api/admin/models/{id}", a(s.adminRemoveModel))

	// Organization settings. What any page needs to read is outside /admin.
	mux.HandleFunc("GET /api/messages", s.getMessages)
	mux.HandleFunc("GET /api/toft", u(s.getToftInstalls))
	mux.HandleFunc("GET /api/git-hosts", u(s.getGitHosts))
	// The trusted sources, read-only: the new-project dialog says what it will
	// refuse. Saving them stays an administrator's; importing re-checks them.
	mux.HandleFunc("GET /api/sources", u(s.getSources))
	mux.HandleFunc("PATCH /api/admin/policies", a(s.savePolicies))
	mux.HandleFunc("GET /api/admin/sources", a(s.getSources))
	mux.HandleFunc("PUT /api/admin/sources", a(s.putSources))
	mux.HandleFunc("GET /api/admin/sandbox/egress", a(s.getEgress))
	mux.HandleFunc("PUT /api/admin/sandbox/egress", a(s.putEgress))
	mux.HandleFunc("PUT /api/admin/messages", a(s.putMessages))
	mux.HandleFunc("GET /api/admin/sign-in/join", a(s.getJoin))
	mux.HandleFunc("PUT /api/admin/sign-in/join", a(s.putJoin))
	mux.HandleFunc("GET /api/admin/sign-in/oidc", a(s.getOIDC))
	mux.HandleFunc("PUT /api/admin/sign-in/oidc", a(s.putOIDC))
	mux.HandleFunc("DELETE /api/admin/sign-in/oidc", a(s.deleteOIDC))
	mux.HandleFunc("POST /api/admin/sign-in/oidc/test", a(s.testOIDC))
	mux.HandleFunc("GET /api/admin/sign-in/github", a(s.getGitHubSignIn))
	mux.HandleFunc("PUT /api/admin/sign-in/github", a(s.putGitHubSignIn))
	mux.HandleFunc("GET /api/admin/announcement-emails", a(s.listAnnouncements))
	mux.HandleFunc("POST /api/admin/announcement-emails", a(s.createAnnouncement))
	mux.HandleFunc("GET /api/admin/announcement-emails/estimate", a(s.estimateAnnouncement))
	mux.HandleFunc("GET /api/admin/announcement-emails/{id}", a(s.getAnnouncement))
	mux.HandleFunc("PUT /api/admin/announcement-emails/{id}", a(s.updateAnnouncement))
	mux.HandleFunc("DELETE /api/admin/announcement-emails/{id}", a(s.deleteAnnouncement))
	mux.HandleFunc("POST /api/admin/announcement-emails/{id}/test", a(s.testAnnouncement))
	mux.HandleFunc("POST /api/admin/announcement-emails/{id}/send", a(s.sendAnnouncement))
	mux.HandleFunc("POST /api/admin/announcement-emails/{id}/resend", a(s.resendAnnouncement))
	mux.HandleFunc("POST /api/admin/announcement-emails/{id}/duplicate", a(s.duplicateAnnouncement))
	mux.HandleFunc("GET /api/admin/invites", a(s.listInvites))
	mux.HandleFunc("POST /api/admin/invites", a(s.addInvites))
	mux.HandleFunc("DELETE /api/admin/invites/{email}", a(s.revokeInvite))
	mux.HandleFunc("GET /api/admin/approvals", a(s.listPending))
	mux.HandleFunc("POST /api/admin/approvals/{name}", a(s.decide))
	mux.HandleFunc("GET /api/admin/notifications", a(s.getNotify))
	mux.HandleFunc("PUT /api/admin/notifications", a(s.putNotify))
	mux.HandleFunc("POST /api/admin/notifications/test", a(s.testNotify))
	mux.HandleFunc("GET /api/admin/toft", a(s.getToftInstalls))
	mux.HandleFunc("GET /api/admin/toft/issuer", a(s.adminIssuer))
	// Public: what Toft reads to verify the identity tokens Garth signs.
	mux.HandleFunc("GET "+discoveryPath, s.discovery)
	mux.HandleFunc("GET "+jwksPath, s.jwks)
	mux.HandleFunc("POST /api/admin/toft", a(s.addToftInstall))
	mux.HandleFunc("PATCH /api/admin/toft/{id}", a(s.patchToftInstall))
	mux.HandleFunc("DELETE /api/admin/toft/{id}", a(s.removeToftInstall))
	mux.HandleFunc("GET /api/me/git", u(s.myGit))
	mux.HandleFunc("POST /api/me/git/{host}/connect", u(s.connectGit))
	mux.HandleFunc("DELETE /api/me/git/{host}", u(s.disconnectGit))
	mux.HandleFunc("GET /auth/git/{host}/callback", s.gitCallback)
	mux.HandleFunc("GET /api/admin/git-hosts", a(s.getGitHosts))
	mux.HandleFunc("PATCH /api/admin/git-hosts/{id}", a(s.patchGitHost))

	// Spending alerts and the bell.
	mux.HandleFunc("GET /api/admin/alerts", a(s.adminAlerts))
	mux.HandleFunc("GET /api/admin/alerts/events", a(s.alertEvents))
	mux.HandleFunc("GET /api/me/alerts", u(s.myAlerts))
	mux.HandleFunc("POST /api/alerts", u(s.saveAlert))
	mux.HandleFunc("PUT /api/alerts/{id}", u(s.saveAlert))
	mux.HandleFunc("DELETE /api/alerts/{id}", u(s.deleteAlert))
	mux.HandleFunc("GET /api/me/notifications", u(s.myNotifications))
	mux.HandleFunc("POST /api/me/notifications/read", u(s.readNotifications))

	// Administration.
	mux.HandleFunc("GET /api/admin/users", a(s.adminUsers))
	mux.HandleFunc("PATCH /api/admin/users/{name}", a(s.adminPatchUser))
	mux.HandleFunc("DELETE /api/admin/users/{name}", a(s.adminDeleteUser))
	mux.HandleFunc("DELETE /api/admin/projects/{id}", a(s.adminDeleteProject))
	mux.HandleFunc("GET /api/admin/audit", a(s.adminAudit))
	mux.HandleFunc("GET /api/admin/projects", a(s.adminProjects))
	mux.HandleFunc("GET /api/admin/system", a(s.systemInfo))
	mux.HandleFunc("GET /api/admin/sandbox/pool", a(s.adminPool))
	mux.HandleFunc("POST /api/admin/system/check", a(s.systemInfo))
	mux.HandleFunc("GET /api/admin/storage", a(s.storageReport))
	mux.HandleFunc("GET /api/admin/sandbox", a(s.sandboxInfo))
	mux.HandleFunc("GET /api/admin/sessions", a(s.adminSessions))
	mux.HandleFunc("DELETE /api/admin/sessions/{id}", a(s.adminStopSession))
	mux.HandleFunc("PATCH /api/admin/sandbox/templates/{id}", a(s.patchTemplate))

	mux.HandleFunc("GET /api/sessions/{id}/preview", u(s.previewBase))
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		mux.HandleFunc(m+" /p/{token}/{port}/", s.preview)
	}
	mux.Handle("GET /", spa(s.web))
	return s.securityHeaders(s.sameOrigin(mux))
}

// securityHeaders: Garth's pages can't be framed, sniffed, or leak their
// address. A preview keeps its own sandbox policy, set by the preview proxy.
func (s *Server) securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Content-Type-Options", "nosniff")
		if !strings.HasPrefix(r.URL.Path, "/p/") {
			hd.Set("Content-Security-Policy", "frame-ancestors 'none'")
		}
		h.ServeHTTP(w, r)
	})
}

// trustedPeer says whether the request came straight from a proxy in
// TrustedProxies, whose X-Forwarded-* headers are believed.
func (s *Server) trustedPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if s.cfg.TrustedProxies == nil {
		return ip.IsLoopback()
	}
	for _, n := range s.cfg.TrustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// origin is where browsers reach Garth: the public address when one is
// set, whatever the request's Host says; else the request's own.
func (s *Server) origin(r *http.Request) string {
	if pu := s.publicURL(); pu != "" {
		if u, err := url.Parse(pu); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return s.requestOrigin(r)
}

// sameOriginOK says whether a browser request's Origin, if any, is Garth's.
func (s *Server) sameOriginOK(r *http.Request) bool {
	if s.publicURL() == "" {
		// Without a public address the scheme can't be known for sure
		// behind a proxy; the host must match.
		return hostOriginOK(r)
	}
	o := r.Header.Get("Origin")
	return o == "" || strings.EqualFold(o, s.origin(r))
}

// hostOriginOK says whether a browser request's Origin, if any, is the host
// the request arrived on, over either scheme.
func hostOriginOK(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return o == "" || strings.EqualFold(o, "http://"+r.Host) || strings.EqualFold(o, "https://"+r.Host)
}

// sameOrigin refuses cross-site writes; the cookie is SameSite=Lax too.
func (s *Server) sameOrigin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A preview acts on the sandbox's app, never on Garth, and its
		// pages have an opaque origin.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasPrefix(r.URL.Path, "/p/") {
			ok := s.sameOriginOK(r)
			// The local administrator's sign-in is what teaches a moved
			// install its new address (learnPublicURL), so it can't be held
			// to the one kept: its page need only be on the host it arrived
			// on. A page anywhere else still can't sign a browser in, and
			// every other write waits for the address to move.
			if !ok && r.URL.Path == localAdminLoginPath {
				ok = hostOriginOK(r)
			}
			if !ok {
				fail(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

type ctxKey int

const loginKey ctxKey = 0

// loginOf is the sign-in a request came with, set by withUser.
func loginOf(r *http.Request) store.Login {
	l, _ := r.Context().Value(loginKey).(store.Login)
	return l
}

type userHandler func(http.ResponseWriter, *http.Request, store.User)

// withUser admits a request whose cookie names a live sign-in of an active
// person. A suspended or pending person is told so (403 with "denied"), and
// the UI shows the administrator's message for it.
func (s *Server) withUser(h userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := s.auth.LoginID(r)
		if err != nil {
			fail(w, http.StatusUnauthorized, "not signed in")
			return
		}
		l, err := s.store.Login(r.Context(), id)
		if err != nil {
			fail(w, http.StatusUnauthorized, "not signed in")
			return
		}
		u, err := s.store.UserByID(r.Context(), l.UserID)
		if err != nil {
			fail(w, http.StatusUnauthorized, "not signed in")
			return
		}
		if u.Status != store.StatusActive {
			auth.ClearCookie(w)
			failWith(w, http.StatusForbidden, deniedMessage(u.Status), map[string]any{"denied": deniedKind(u.Status)})
			return
		}
		_ = s.store.TouchLogin(r.Context(), l)
		// Not known yet: an administrator already signed in teaches it too,
		// not only one signing in (a move still waits for a sign-in).
		if u.Admin && s.publicURL() == "" {
			s.learnPublicURL(r, true, u.Username)
		}
		h(w, r.WithContext(context.WithValue(r.Context(), loginKey, l)), u)
	}
}

func (s *Server) withAdmin(h userHandler) http.HandlerFunc {
	return s.withUser(func(w http.ResponseWriter, r *http.Request, u store.User) {
		if !u.Admin {
			fail(w, http.StatusForbidden, "administrators only")
			return
		}
		h(w, r, u)
	})
}

func deniedKind(status string) string {
	switch status {
	case store.StatusPending:
		return "pending"
	case store.StatusSuspended:
		return "suspended"
	default:
		return "refused"
	}
}

func deniedMessage(status string) string {
	switch status {
	case store.StatusPending:
		return "your account is waiting for an administrator's approval"
	case store.StatusSuspended:
		return "your account is suspended"
	default:
		return "you need an invitation to sign in here"
	}
}

func (s *Server) audit(r *http.Request, u store.User, action, target, detail string) {
	if err := s.store.AuditRequest(r.Context(), u.Username, action, target, detail, s.clientIP(r), r.UserAgent()); err != nil {
		slog.Error("audit", "err", err, "action", action)
	}
}

// spa serves the built UI: a file that exists is served as itself, and any
// other path is the app's own route (/projects/…, /admin/…), answered with
// index.html so a reload or a pasted link lands on the right page.
func spa(web fs.FS) http.Handler {
	files := http.FileServerFS(web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" {
			if _, err := fs.Stat(web, name); err == nil {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "api/") || strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, web, "index.html")
	})
}

var errForbidden = errors.New("forbidden")

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return nil, false
	}
	return b, true
}

// unmarshalBoth decodes a body into a typed value and into a map, so a
// handler can tell a field sent as null (clear it) from one left out.
func unmarshalBoth(w http.ResponseWriter, body []byte, typed, raw any) bool {
	if err := json.Unmarshal(body, typed); err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return false
	}
	if err := json.Unmarshal(body, raw); err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return false
	}
	return true
}
