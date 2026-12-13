package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// initMsg is what the control plane tells a pod's shim when it connects. It
// never comes from a browser: the hub passes on only the message families a
// person may send. The session token is the only credential in it.
type initMsg struct {
	Type      string `json:"type"`
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	ProjectID string `json:"project_id"`
	RepoURL   string `json:"repo_url"`
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	GitName   string `json:"git_name"`
	GitEmail  string `json:"git_email"`
	Model     string `json:"model"`
	Gateway   string `json:"gateway_url"`
	// Provider is the Pi provider Model is called through: amazon-bedrock
	// or openrouter.
	Provider string `json:"provider"`
	// OpenRouter is where Pi's openrouter provider points and the models the
	// person may switch to on it; nil when OpenRouter isn't set up.
	OpenRouter *struct {
		URL    string    `json:"url"`
		Models []piModel `json:"models"`
	} `json:"openrouter,omitempty"`
	// PersonalInstructions are the person's own, written to Pi's agent
	// directory (outside the repo), so they follow the person, not the project.
	PersonalInstructions string `json:"personal_instructions,omitempty"`
	PodURL               string `json:"pod_url"`
	// UpstreamHosts are rewritten (insteadOf) to go through /upstream.
	UpstreamHosts []string `json:"upstream_hosts"`
	// Env is the project's variables; a secret is its placeholder.
	Env  map[string]string `json:"env"`
	Toft *struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	} `json:"toft"`
	ProxyURL string `json:"proxy_url"`
	// PackageInstalls is Admin → Sandbox → Project dependencies (off,
	// mirrors or public), and Mirrors the mirrors it uses: the shim points
	// pip, uv, npm and go at them, or at nothing.
	PackageInstalls  string   `json:"package_installs"`
	Mirrors          []Mirror `json:"mirrors,omitempty"`
	CAPEM            string   `json:"ca_pem"`
	WIPKey           string   `json:"wip_key"`
	SnapshotMaxBytes int64    `json:"snapshot_max_bytes"`
	// PodIP is the pod this init is for: a shim refuses one meant for
	// another pod.
	PodIP string `json:"pod_ip,omitempty"`
	// IsolationCanary is an address the cluster's network policy must keep
	// a sandbox from (the UI listener); the shim tries it and reports.
	IsolationCanary string `json:"isolation_canary,omitempty"`
	// Policy is the org baseline the session runs under (nil: none), at the
	// commit fixed when the session was made.
	Policy *gitsvc.Policy `json:"policy,omitempty"`
	// Signed is this message (without Signed and Sig) as JSON, and Sig the
	// control plane's signature over it. A shim given the control plane's
	// key (GARTH_INIT_KEY in the template) takes its init from Signed and
	// refuses one that doesn't verify, so reaching the shim's port is not
	// enough to bind or drive a sandbox.
	Signed string `json:"signed,omitempty"`
	Sig    string `json:"sig,omitempty"`
}

// signInit fills Signed and Sig.
func (s *Server) signInit(m *initMsg) error {
	m.Signed, m.Sig = "", ""
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	k, _, err := s.signingKey()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	r, sg, err := ecdsa.Sign(rand.Reader, k, sum[:])
	if err != nil {
		return err
	}
	m.Signed = string(body)
	m.Sig = base64.StdEncoding.EncodeToString(append(pad32(r), pad32(sg)...))
	return nil
}

// InitKey is the public key shims verify an init with, as GARTH_INIT_KEY
// takes it: base64 of its DER (SubjectPublicKeyInfo).
func (s *Server) InitKey() (string, error) {
	k, _, err := s.signingKey()
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// wipKey is the session's key for its saved conversation, made on first use.
func (s *Server) wipKey(ctx context.Context, id string) (string, error) {
	sealed, err := s.store.WIPKey(ctx, id)
	if err != nil {
		return "", err
	}
	if sealed == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		v, err := seal.SealString(s.seal, base64.StdEncoding.EncodeToString(b))
		if err != nil {
			return "", err
		}
		if err := s.store.SetWIPKey(ctx, id, v); err != nil {
			return "", err
		}
		sealed, _ = s.store.WIPKey(ctx, id)
	}
	return seal.OpenString(s.seal, sealed)
}

// upstreamHosts are the git hosts a session's git goes to through the
// listener: the connected hosts, the project's upstream, its declared
// repositories, and the trusted sources'.
func (s *Server) upstreamHosts(ctx context.Context, p store.Project) []string {
	var out []string
	add := func(h string) {
		h = strings.ToLower(h)
		if h != "" && hostPattern.MatchString(h) && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	for _, h := range s.gitHosts(ctx) {
		if h.Enabled {
			add(hostOf(h.BaseURL))
		}
	}
	if p.UpstreamURL != "" {
		add(strings.SplitN(repoPath(p.UpstreamURL), "/", 2)[0])
	}
	for _, r := range p.FetchRepos {
		add(strings.SplitN(r, "/", 2)[0])
	}
	for _, pat := range s.sourcePolicy(ctx).Patterns {
		add(strings.SplitN(strings.TrimPrefix(pat, "https://"), "/", 2)[0])
	}
	if len(out) == 0 {
		add("github.com")
	}
	return out
}

func (s *Server) initFor(ctx context.Context, x store.Session) (initMsg, error) {
	u, err := s.store.UserByID(ctx, x.UserID)
	if err != nil {
		return initMsg{}, err
	}
	p, err := s.store.Project(ctx, x.ProjectID)
	if err != nil {
		return initMsg{}, err
	}
	key, err := s.wipKey(ctx, x.ID)
	if err != nil {
		return initMsg{}, err
	}
	env := map[string]string{}
	if vs, err := s.store.ProjectVars(ctx, p.ID); err == nil {
		for _, v := range vs {
			if v.Secret {
				env[v.Name] = placeholder(x.ID, v.Name)
			} else {
				env[v.Name] = v.Value
			}
		}
	}
	tok, err := s.sessionToken(x)
	if err != nil {
		return initMsg{}, err
	}
	pol := s.policies(ctx)
	var mirrors []Mirror
	if pol.PackageInstalls == "mirrors" {
		mirrors = pol.Mirrors
	}
	pod, _ := url.Parse(s.cfg.PodURL)
	proxy := *pod
	proxy.User = url.UserPassword("session", tok)
	m := initMsg{
		Type: "init", Token: tok, SessionID: x.ID, ProjectID: p.ID,
		RepoURL: fmt.Sprintf("%s/git/%s.git", s.cfg.PodURL, p.ID),
		Branch:  x.Branch, Base: firstNonEmpty(x.Base, p.DefaultBranch),
		GitName: u.CommitName(), GitEmail: u.CommitEmail(),
		Model: s.modelFor(ctx, u, p.DefaultModel), Gateway: s.cfg.PodURL + "/bedrock",
		PersonalInstructions: u.PersonalInstructions,
		PodURL:               s.cfg.PodURL,
		UpstreamHosts:        s.upstreamHosts(ctx, p),
		Env:                  env,
		ProxyURL:             proxy.String(),
		PackageInstalls:      pol.PackageInstalls,
		Mirrors:              mirrors,
		WIPKey:               key,
		SnapshotMaxBytes:     gitsvc.MaxPush / 2,
	}
	m.Provider = "amazon-bedrock"
	if md, err := s.store.Model(ctx, m.Model); err == nil {
		m.Provider = piProvider(md)
	}
	if gw, _ := s.openRouter(); gw != nil {
		m.OpenRouter = &struct {
			URL    string    `json:"url"`
			Models []piModel `json:"models"`
		}{s.cfg.PodURL + "/openrouter", s.openRouterModels(ctx, u.ID)}
	}
	if x.PolicyCommit != "" {
		pol, err := s.policyAt(ctx, x.PolicyProject, x.PolicyCommit)
		if err != nil {
			return initMsg{}, s.policyUnreadable(ctx, x.PolicyProject, x.PolicyCommit, err)
		}
		m.Policy = &pol
	}
	if s.egressCA != nil {
		m.CAPEM = string(s.egressCA.PEM)
	}
	if len(s.toftInstalls(ctx)) > 0 {
		m.Toft = &struct {
			URL   string `json:"url"`
			Token string `json:"token"`
		}{s.cfg.PodURL + "/toft/session", "toftgarth_" + tok}
	}
	return m, nil
}
