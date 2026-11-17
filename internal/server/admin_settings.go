package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// ---- secrets kept beside the settings, sealed ----

func (s *Server) putSecret(ctx context.Context, key, value string) error {
	v, err := seal.SealString(s.seal, value)
	if err != nil {
		return err
	}
	return s.store.PutSetting(ctx, "secret:"+key, v)
}

func (s *Server) secret(ctx context.Context, key string) string {
	var v string
	if err := s.store.GetSetting(ctx, "secret:"+key, &v); err != nil || v == "" {
		return ""
	}
	out, err := seal.OpenString(s.seal, v)
	if err != nil {
		slog.Error("open secret", "key", key, "err", err)
		return ""
	}
	return out
}

type testResult struct {
	OK      bool      `json:"ok"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

func result(err error, okMsg string) *testResult {
	if err != nil {
		return &testResult{OK: false, At: time.Now(), Message: err.Error()}
	}
	return &testResult{OK: true, At: time.Now(), Message: okMsg}
}

// ---- policies ----

func (s *Server) savePolicies(w http.ResponseWriter, r *http.Request, u store.User) {
	cur := s.policies(r.Context())
	before := cur
	// Decode onto the current policies: fields absent stay as they were.
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || json.Unmarshal(raw, &cur) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	// A budget sent as null is cleared.
	var nulls map[string]json.RawMessage
	_ = json.Unmarshal(raw, &nulls)
	for k, dst := range map[string]**float64{"default_user_budget": &cur.DefaultUserBudget, "default_user_daily_budget": &cur.DefaultUserDailyBudget, "org_budget": &cur.OrgBudget, "org_daily_budget": &cur.OrgDailyBudget} {
		if v, ok := nulls[k]; ok && string(v) == "null" {
			*dst = nil
		}
		if *dst != nil && **dst < 0 {
			fail(w, http.StatusBadRequest, "a budget is a positive number of dollars, or empty")
			return
		}
	}
	zone, zoneErr := normalizeTimeZone(cur.DisplayTimeZone, false)
	cur.DisplayTimeZone = zone
	name, nameErr := normalizeInstallName(cur.InstallName)
	cur.InstallName = name
	switch {
	case zoneErr != nil:
		fail(w, http.StatusBadRequest, "display_time_zone: "+zoneErr.Error())
	case nameErr != nil:
		fail(w, http.StatusBadRequest, "the install’s name "+nameErr.Error())
	case !slices.Contains([]string{"warn", "block"}, cur.OnBudgetExceeded):
		fail(w, http.StatusBadRequest, "on_budget_exceeded is warn or block")
	case !slices.Contains([]string{"off", "mirrors", "public"}, cur.PackageInstalls):
		fail(w, http.StatusBadRequest, "package_installs is off, mirrors or public")
	case !slices.Contains([]string{"everyone", "admins"}, cur.GroupCreation):
		fail(w, http.StatusBadRequest, "group_creation is everyone or admins")
	case !slices.Contains([]string{"dev", "oidc"}, cur.SignIn):
		fail(w, http.StatusBadRequest, "sign_in is dev or oidc")
	case cur.SignIn == "oidc" && cur.SignIn != before.SignIn && !s.oidcSettings(r.Context()).Enabled && !s.githubSignIn(r.Context()).Enabled:
		fail(w, http.StatusBadRequest, "turn single sign-on on (Admin → Sign-in) before making it the only way in")
	case cur.SessionIdleMinutes < 5 || cur.SessionIdleMinutes > 24*60:
		fail(w, http.StatusBadRequest, "idle sessions pause after 5 minutes to a day")
	case cur.SessionMaxHours < 1 || cur.SessionMaxHours > 24*14:
		fail(w, http.StatusBadRequest, "a session lasts an hour to two weeks")
	case cur.MaxSessionsPerUser < 1 || cur.MaxSessionsPerUser > 50:
		fail(w, http.StatusBadRequest, "a person may have 1 to 50 sessions at once")
	case cur.WarmSandboxes != nil && (*cur.WarmSandboxes < 0 || *cur.WarmSandboxes > maxWarm):
		fail(w, http.StatusBadRequest, fmt.Sprintf("the warm pool keeps 0 to %d idle sandboxes", maxWarm))
	default:
		for _, m := range cur.Mirrors {
			if !strings.HasPrefix(m.URL, "https://") {
				fail(w, http.StatusBadRequest, "a mirror's address starts with https://")
				return
			}
		}
		if err := s.store.PutSetting(r.Context(), "policies", cur); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, u, "policy.change", "policies", policyDiff(before, cur))
		// A new pool size takes effect now, not at the reaper's next turn.
		if cur.WarmSandboxes != nil && (before.WarmSandboxes == nil || *before.WarmSandboxes != *cur.WarmSandboxes) {
			if pc, ok := s.sandbox.(PoolControl); ok {
				if err := pc.SetPoolSize(r.Context(), *cur.WarmSandboxes); err != nil {
					fail(w, http.StatusBadGateway, "saved, but the cluster didn't take the new pool size yet ("+err.Error()+"); Garth keeps trying")
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, cur)
	}
}

// policyDiff names what changed, for the audit log.
func policyDiff(a, b Policies) string {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	var ma, mb map[string]any
	_ = json.Unmarshal(ja, &ma)
	_ = json.Unmarshal(jb, &mb)
	var out []string
	for k, v := range mb {
		if fmt.Sprint(ma[k]) != fmt.Sprint(v) {
			out = append(out, fmt.Sprintf("%s: %v", k, v))
		}
	}
	for k := range ma {
		if _, ok := mb[k]; !ok {
			out = append(out, k+": cleared")
		}
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

// policyRefusal is why the organization's policies refuse a new session.
func (s *Server) policyRefusal(ctx context.Context, u store.User, p store.Project) string {
	pol := s.policies(ctx)
	live, err := s.store.UserLiveSessions(ctx, u.ID)
	if err == nil {
		n := 0
		for _, x := range live {
			if x.State != store.SessionPaused {
				n++
			}
		}
		if n >= pol.MaxSessionsPerUser {
			return fmt.Sprintf("you already have %d sessions running, the most allowed here; end or pause one first", n)
		}
	}
	if pol.OnBudgetExceeded == "block" {
		if why := s.overBudget(ctx, u.ID, p.ID); why != "" {
			return "budget_exceeded: " + why
		}
	}
	return ""
}

// ---- trusted sources: which git URLs may become projects ----

type SourcePolicy struct {
	Mode     string   `json:"mode"` // any | listed | off
	Patterns []string `json:"patterns"`
}

// seedSources writes the trusted sources once: a new install (no projects)
// starts "listed" with the connected git hosts; one from before keeps the
// "any" it had by default.
func (s *Server) seedSources(ctx context.Context) error {
	var cur *SourcePolicy
	if err := s.store.GetSetting(ctx, "sources", &cur); err != nil || cur != nil {
		return err
	}
	ps, err := s.store.AllProjects(ctx)
	if err != nil {
		return err
	}
	p := SourcePolicy{Mode: "any", Patterns: []string{}}
	if len(ps) == 0 {
		p.Mode = "listed"
		for _, h := range s.gitHosts(ctx) {
			p.Patterns = append(p.Patterns, strings.ToLower(hostOf(h.BaseURL))+"/**")
		}
	}
	return s.store.PutSetting(ctx, "sources", p)
}

func (s *Server) sourcePolicy(ctx context.Context) SourcePolicy {
	p := SourcePolicy{Mode: "any", Patterns: []string{}}
	_ = s.store.GetSetting(ctx, "sources", &p)
	if p.Patterns == nil {
		p.Patterns = []string{}
	}
	return p
}

// repoPath turns an upstream URL into host/path without a scheme, user or
// .git suffix: https://github.com/a/b.git and git@github.com:a/b both give
// github.com/a/b.
func repoPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "git@") {
		raw = "ssh://" + strings.Replace(strings.TrimPrefix(raw, "git@"), ":", "/", 1)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Hostname()) + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
}

// sourceAllowed says whether an upstream may be imported, and why not.
func (s *Server) sourceAllowed(ctx context.Context, upstream string) (bool, string) {
	pol := s.policies(ctx)
	if !pol.AllowImports {
		return false, "importing from git is turned off here"
	}
	sp := s.sourcePolicy(ctx)
	switch sp.Mode {
	case "off":
		return false, "importing from git is turned off here"
	case "listed":
		rp := repoPath(upstream)
		// git collapses . and .., so github.com/trusted/../other would
		// match a prefix it doesn't stay under.
		if rp == "" || slices.ContainsFunc(strings.Split(rp, "/"), func(seg string) bool { return seg == "." || seg == ".." }) {
			return false, "that repository isn't on the trusted sources list (Admin → Trusted sources)"
		}
		for _, pat := range sp.Patterns {
			if matchSource(pat, rp) {
				return true, ""
			}
		}
		return false, "that repository isn't on the trusted sources list (Admin → Trusted sources)"
	}
	return true, ""
}

// matchSource matches host/path against a pattern like github.com/org/*,
// where * is one path segment and a trailing /* or /** is everything below.
func matchSource(pattern, rp string) bool {
	rp = strings.ToLower(rp) // the pattern is lowercased below
	pattern = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(pattern), "https://"), "http://"), "/"))
	if strings.HasSuffix(pattern, "/**") || strings.HasSuffix(pattern, "/*") && !strings.Contains(strings.TrimSuffix(pattern, "/*"), "*") {
		prefix := strings.TrimSuffix(strings.TrimSuffix(pattern, "**"), "*")
		return strings.HasPrefix(rp, prefix)
	}
	ok, _ := path.Match(pattern, rp)
	return ok
}

func (s *Server) getSources(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.sourcePolicy(r.Context()))
}

func (s *Server) putSources(w http.ResponseWriter, r *http.Request, u store.User) {
	var p SourcePolicy
	if !decode(w, r, &p) {
		return
	}
	if !slices.Contains([]string{"any", "listed", "off"}, p.Mode) {
		fail(w, http.StatusBadRequest, "mode is any, listed or off")
		return
	}
	clean := []string{}
	for _, pat := range p.Patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if !strings.Contains(pat, ".") || strings.ContainsAny(pat, " \t") {
			fail(w, http.StatusBadRequest, fmt.Sprintf("%q is not host/path, like github.com/your-org/*", pat))
			return
		}
		clean = append(clean, pat)
	}
	p.Patterns = clean
	if err := s.store.PutSetting(r.Context(), "sources", p); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "policy.sources", p.Mode, strings.Join(p.Patterns, ", "))
	writeJSON(w, http.StatusOK, p)
}

// ---- sandbox egress ----

type EgressPolicy struct {
	Mode         string `json:"mode"` // internet | listed
	Destinations []struct {
		Host string `json:"host"`
		Why  string `json:"why"`
	} `json:"destinations"`
}

var hostPattern = regexp.MustCompile(`^(\*\.)?([a-z0-9-]+\.)+[a-z]{2,}$`)

func (s *Server) egressPolicy(ctx context.Context) EgressPolicy {
	p := EgressPolicy{Mode: "listed"}
	if err := s.store.GetSetting(ctx, "egress", &p); err != nil {
		slog.Error("egress", "err", err)
	}
	if p.Destinations == nil {
		// A starting list. The package registries aren't on it: Project
		// dependencies (packageHosts) decides those.
		p.Destinations = append(p.Destinations, struct {
			Host string `json:"host"`
			Why  string `json:"why"`
		}{"github.com", "Read public code"})
	}
	return p
}

// packageHosts are where packages and prebuilt tools are downloaded from:
// the public registries, and GitHub's release and raw downloads (the way a
// `curl | sh` installer or a binary arrives). A subdomain counts too.
var packageHosts = []string{
	"pypi.org", "pypi.python.org", "files.pythonhosted.org", "astral.sh", "python.org",
	"registry.npmjs.org", "registry.yarnpkg.com", "repo.yarnpkg.com", "npm.pkg.github.com", "nodejs.org",
	"proxy.golang.org", "sum.golang.org", "go.dev", "golang.org", "gopkg.in",
	"cloud.r-project.org", "cran.r-project.org", "cran.rstudio.com", "p3m.dev", "packagemanager.posit.co", "r-universe.dev",
	"crates.io", "static.crates.io", "index.crates.io", "static.rust-lang.org", "sh.rustup.rs",
	"rubygems.org", "repo.maven.apache.org", "repo1.maven.org", "plugins.gradle.org", "api.nuget.org",
	"conda.anaconda.org", "repo.anaconda.com", "anaconda.org", "repo.prefix.dev",
	"deb.debian.org", "security.debian.org", "archive.ubuntu.com", "dl-cdn.alpinelinux.org",
	"githubusercontent.com", "codeload.github.com", "ghcr.io", "registry-1.docker.io", "extensions.duckdb.org",
}

func isPackageHost(host string) bool {
	for _, h := range packageHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// waitingHost is a host a project secret is bound to that sandboxes can't
// reach: the secret goes nowhere until an administrator lists it.
type waitingHost struct {
	Host     string   `json:"host"`
	Projects []string `json:"projects"`
}

func (s *Server) getEgress(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	out := struct {
		EgressPolicy
		Waiting []waitingHost `json:"waiting"`
	}{s.egressPolicy(ctx), []waitingHost{}}
	bs, _ := s.store.SecretBindings(ctx)
	idx := map[string]int{}
	for _, b := range bs {
		for _, h := range b.Hosts {
			if s.egressAllowed(ctx, h) {
				continue
			}
			i, ok := idx[h]
			if !ok {
				i = len(out.Waiting)
				idx[h] = i
				out.Waiting = append(out.Waiting, waitingHost{Host: h})
			}
			if ps := out.Waiting[i].Projects; len(ps) == 0 || ps[len(ps)-1] != b.Project {
				out.Waiting[i].Projects = append(ps, b.Project)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putEgress(w http.ResponseWriter, r *http.Request, u store.User) {
	var p EgressPolicy
	if !decode(w, r, &p) {
		return
	}
	if p.Mode != "internet" && p.Mode != "listed" {
		fail(w, http.StatusBadRequest, "mode is internet or listed")
		return
	}
	for i, d := range p.Destinations {
		h := strings.ToLower(strings.TrimSpace(d.Host))
		if !hostPattern.MatchString(h) {
			fail(w, http.StatusBadRequest, fmt.Sprintf("%q is not a host name (a leading *. covers subdomains)", d.Host))
			return
		}
		p.Destinations[i].Host = h
	}
	if p.Destinations == nil {
		// Stored as [], not null: null reads back as the default list.
		p.Destinations = make([]struct {
			Host string `json:"host"`
			Why  string `json:"why"`
		}, 0)
	}
	if err := s.store.PutSetting(r.Context(), "egress", p); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "policy.egress", p.Mode, fmt.Sprintf("%d destinations", len(p.Destinations)))
	writeJSON(w, http.StatusOK, p)
}

// egressAllowed says whether a sandbox may connect to host.
func (s *Server) egressAllowed(ctx context.Context, host string) bool {
	p := s.egressPolicy(ctx)
	// A zone id (fe80::1%eth0, or %x.allowed.com) is free text that would
	// otherwise satisfy a *. suffix while the dial goes to the address.
	if host == "" || strings.ContainsAny(host, "%/\\@[] ") {
		return false
	}
	host = strings.ToLower(host)
	// Where packages come from is Project dependencies' to decide, over the
	// destination list and over "the internet": with it Off, no listing
	// reopens PyPI.
	pol := s.policies(ctx)
	if isPackageHost(host) {
		return pol.PackageInstalls == "public"
	}
	if pol.PackageInstalls == "mirrors" {
		for _, m := range pol.Mirrors {
			if u, err := url.Parse(m.URL); err == nil && strings.EqualFold(u.Hostname(), host) {
				return true
			}
		}
	}
	if p.Mode == "internet" {
		return true
	}
	for _, d := range p.Destinations {
		if d.Host == host || (strings.HasPrefix(d.Host, "*.") && strings.HasSuffix(host, d.Host[1:])) {
			return true
		}
	}
	// The Toft installs an administrator attached, and the apps they serve
	// (apps.<install>): the agent deploys there and checks what it deployed.
	for _, t := range s.toftInstalls(ctx) {
		if u, err := url.Parse(t.URL); err == nil && u.Hostname() != "" {
			th := strings.ToLower(u.Hostname())
			if host == th || strings.HasSuffix(host, "."+th) {
				return true
			}
		}
	}
	return false
}

// ---- messages people see at the door ----

type Messages struct {
	Pending   string `json:"pending"`
	Refused   string `json:"refused"`
	Suspended string `json:"suspended"`
	// Approved is the email someone in the approval queue gets when an
	// administrator lets them in.
	Approved     string        `json:"approved"`
	Announcement *Announcement `json:"announcement,omitempty"`
}

type Announcement struct {
	Text    string     `json:"text"`
	Tone    string     `json:"tone"` // info | attention | danger
	EndsAt  *time.Time `json:"ends_at,omitempty"`
	Enabled bool       `json:"enabled"`
}

func (s *Server) messages(ctx context.Context) Messages {
	m := Messages{
		Pending:   "Thanks for signing in. An administrator approves new accounts; you'll be able to start once they have.",
		Refused:   "Garth here is open to invited people only. Ask an administrator for an invitation.",
		Suspended: "Your account is suspended. If you think that's a mistake, contact an administrator.",
		Approved:  "An administrator approved your account. Sign in again to start.",
	}
	_ = s.store.GetSetting(ctx, "messages", &m)
	return m
}

// getMessages is public: the sign-in page shows them to people not let in.
// An announcement past its end is left out.
func (s *Server) getMessages(w http.ResponseWriter, r *http.Request) {
	m := s.messages(r.Context())
	if a := m.Announcement; a != nil && a.EndsAt != nil && a.EndsAt.Before(time.Now()) {
		m.Announcement = nil
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) putMessages(w http.ResponseWriter, r *http.Request, u store.User) {
	m := s.messages(r.Context())
	if !decode(w, r, &m) {
		return
	}
	for _, t := range []string{m.Pending, m.Refused, m.Suspended, m.Approved} {
		if len(t) > 4000 {
			fail(w, http.StatusBadRequest, "a message is at most 4000 characters")
			return
		}
	}
	if a := m.Announcement; a != nil && !slices.Contains([]string{"info", "attention", "danger"}, a.Tone) {
		fail(w, http.StatusBadRequest, "tone is info, attention or danger")
		return
	}
	if err := s.store.PutSetting(r.Context(), "messages", m); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "settings.messages", "messages", "")
	writeJSON(w, http.StatusOK, m)
}

// ---- who can join: open, approval, invite only ----

func (s *Server) joinMode(ctx context.Context) string {
	m := "open"
	_ = s.store.GetSetting(ctx, "join", &m)
	return m
}

func (s *Server) getJoin(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.joinMode(r.Context()))
}

func (s *Server) putJoin(w http.ResponseWriter, r *http.Request, u store.User) {
	var m string
	if !decode(w, r, &m) {
		return
	}
	if !slices.Contains([]string{"open", "approval", "invite"}, m) {
		fail(w, http.StatusBadRequest, "who can join is open, approval or invite")
		return
	}
	if err := s.store.PutSetting(r.Context(), "join", m); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "settings.join", m, "")
	writeJSON(w, http.StatusOK, m)
}

type Invite struct {
	Email     string    `json:"email"`
	InvitedBy string    `json:"invited_by"`
	At        time.Time `json:"at"`
	Groups    []string  `json:"groups"`
}

func (s *Server) invites(ctx context.Context) []Invite {
	out := []Invite{}
	_ = s.store.GetSetting(ctx, "invites", &out)
	return out
}

// joinStatus is what a person signing in for the first time becomes: open
// lets everyone in; approval puts them in the queue; invite only lets in
// those invited (by email) or already named here (a share, a group).
func (s *Server) joinStatus(r *http.Request, in store.SignIn, existing store.User, known bool) (string, error) {
	ctx := r.Context()
	invited := known && existing.Status == store.StatusInvited
	if in.Email != "" {
		for _, inv := range s.invites(ctx) {
			if strings.EqualFold(inv.Email, in.Email) {
				invited = true
			}
		}
	}
	switch s.joinMode(ctx) {
	case "approval":
		if invited {
			return store.StatusActive, nil
		}
		return store.StatusPending, nil
	case "invite":
		if invited {
			return store.StatusActive, nil
		}
		return store.StatusRefused, nil
	}
	return store.StatusActive, nil
}

// afterJoin runs once a person is let in: an invitation by their email is
// used up and puts them in its groups, and they join Everyone.
func (s *Server) afterJoin(ctx context.Context, u store.User) {
	if u.Email != "" {
		invs := s.invites(ctx)
		keep := invs[:0]
		for _, inv := range invs {
			if !strings.EqualFold(inv.Email, u.Email) {
				keep = append(keep, inv)
				continue
			}
			for _, gname := range inv.Groups {
				if g, err := s.store.GroupByName(ctx, gname); err == nil {
					full, _ := s.store.Group(ctx, g.ID, 0)
					ms := full.Members
					if !slices.ContainsFunc(ms, func(m store.GroupMember) bool { return m.UserID == u.ID }) {
						ms = append(ms, store.GroupMember{Username: u.Username, Role: "member"})
						_ = s.store.SetGroupMembers(ctx, g.ID, ms)
					}
				}
			}
		}
		_ = s.store.PutSetting(ctx, "invites", keep)
	}
	_ = s.store.JoinEveryone(ctx, u.ID)
}

func (s *Server) listInvites(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.invites(r.Context()))
}

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func (s *Server) addInvites(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Emails []string `json:"emails"`
		Groups []string `json:"groups"`
	}
	if !decode(w, r, &in) {
		return
	}
	invs := s.invites(r.Context())
	for _, e := range in.Emails {
		e = strings.ToLower(strings.TrimSpace(e))
		if !emailRe.MatchString(e) {
			fail(w, http.StatusBadRequest, fmt.Sprintf("%q is not an email address", e))
			return
		}
		if slices.ContainsFunc(invs, func(i Invite) bool { return i.Email == e }) {
			continue
		}
		invs = append([]Invite{{Email: e, InvitedBy: u.Username, At: time.Now(), Groups: nonNilStrings(in.Groups)}}, invs...)
		s.audit(r, u, "user.invite", e, strings.Join(in.Groups, ", "))
	}
	if err := s.store.PutSetting(r.Context(), "invites", invs); err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invs)
}

func nonNilStrings(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request, u store.User) {
	e := strings.ToLower(r.PathValue("email"))
	invs := slices.DeleteFunc(s.invites(r.Context()), func(i Invite) bool { return i.Email == e })
	if err := s.store.PutSetting(r.Context(), "invites", invs); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "user.invite_withdrawn", e, "")
	writeJSON(w, http.StatusOK, invs)
}

type pendingOut struct {
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Email       string    `json:"email"`
	SignedInAt  time.Time `json:"signed_in_at"`
	Via         string    `json:"via"`
}

func (s *Server) pendingRows(ctx context.Context) ([]pendingOut, error) {
	us, err := s.store.UsersWithStatus(ctx, store.StatusPending)
	if err != nil {
		return nil, err
	}
	via := "Development sign-in"
	if o := s.oidcSettings(ctx); o.Enabled {
		via = o.DisplayName
	}
	out := []pendingOut{}
	for _, u := range us {
		out = append(out, pendingOut{u.Username, u.DisplayName, u.Email, u.LastSeen, via})
	}
	return out, nil
}

func (s *Server) listPending(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.pendingRows(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// decide approves a person in the queue, or turns them away: their account
// is removed, and signing in again puts them back in the queue.
func (s *Server) decide(w http.ResponseWriter, r *http.Request, admin store.User) {
	ctx := r.Context()
	target, err := s.store.UserByName(ctx, r.PathValue("name"))
	if err != nil || target.Status != store.StatusPending {
		fail(w, http.StatusNotFound, "nobody by that name is waiting")
		return
	}
	var in struct {
		Approve bool `json:"approve"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Approve {
		st := store.StatusActive
		if err := s.store.PatchUser(ctx, target.ID, store.UserPatch{Status: &st}); err != nil {
			internal(w, err)
			return
		}
		s.afterJoin(ctx, target)
		s.audit(r, admin, "user.approve", target.Username, "")
		s.notifyPerson(ctx, target, "You can start using "+s.installName(ctx), s.messages(ctx).Approved+"\n\n"+s.origin(r)+"/login")
	} else {
		if err := s.store.DeleteUser(ctx, target.ID); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, admin, "user.refuse", target.Username, "")
	}
	s.listPending(w, r, admin)
}

// ---- notification settings ----

type NotifySettings struct {
	Email struct {
		Enabled     bool   `json:"enabled"`
		Host        string `json:"host"`
		Port        int    `json:"port"`
		TLS         string `json:"tls"` // starttls | tls | none
		Username    string `json:"username"`
		PasswordSet bool   `json:"password_set"`
		From        string `json:"from"`
		// AdminAddress is where administrator mail goes, as Toft's: a group
		// address (or a few, comma-separated) in place of each
		// administrator's own. Empty sends to each administrator.
		AdminAddress string      `json:"admin_address"`
		LastTest     *testResult `json:"last_test,omitempty"`
	} `json:"email"`
	Slack struct {
		Enabled        bool        `json:"enabled"`
		TokenSet       bool        `json:"token_set"`
		DefaultChannel string      `json:"default_channel"`
		Workspace      string      `json:"workspace,omitempty"`
		LastTest       *testResult `json:"last_test,omitempty"`
	} `json:"slack"`
}

func (s *Server) notifySettings(ctx context.Context) NotifySettings {
	var n NotifySettings
	n.Email.Port, n.Email.TLS, n.Email.From = 587, "starttls", "Garth <garth@localhost>"
	_ = s.store.GetSetting(ctx, "notify", &n)
	n.Email.PasswordSet = s.secret(ctx, "notify.email.password") != ""
	n.Slack.TokenSet = s.secret(ctx, "notify.slack.token") != ""
	return n
}

func (s *Server) getNotify(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.notifySettings(r.Context()))
}

func (s *Server) putNotify(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	n := s.notifySettings(ctx)
	var in struct {
		Email map[string]json.RawMessage `json:"email"`
		Slack map[string]json.RawMessage `json:"slack"`
	}
	if !decode(w, r, &in) {
		return
	}
	merge := func(dst any, part map[string]json.RawMessage, secretField, secretKey string) error {
		if part == nil {
			return nil
		}
		if v, ok := part[secretField]; ok {
			var sec string
			if err := json.Unmarshal(v, &sec); err != nil {
				return err
			}
			if sec != "" {
				if err := s.putSecret(ctx, secretKey, sec); err != nil {
					return err
				}
			}
			delete(part, secretField)
		}
		b, _ := json.Marshal(part)
		return json.Unmarshal(b, dst)
	}
	if err := merge(&n.Email, in.Email, "password", "notify.email.password"); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := merge(&n.Slack, in.Slack, "token", "notify.slack.token"); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	n.Email.AdminAddress = strings.TrimSpace(n.Email.AdminAddress)
	if n.Email.AdminAddress != "" {
		list, err := mail.ParseAddressList(n.Email.AdminAddress)
		if err != nil || len(list) > 10 {
			fail(w, http.StatusBadRequest, "the administrators’ address is an email address, or up to ten separated by commas")
			return
		}
		addrs := make([]string, len(list))
		for i, a := range list {
			addrs[i] = a.Address
		}
		n.Email.AdminAddress = strings.Join(addrs, ", ")
	}
	if !slices.Contains([]string{"starttls", "tls", "none"}, n.Email.TLS) {
		fail(w, http.StatusBadRequest, "tls is starttls, tls or none")
		return
	}
	if n.Email.Port <= 0 || n.Email.Port > 65535 {
		fail(w, http.StatusBadRequest, "that is not a port")
		return
	}
	if err := s.store.PutSetting(ctx, "notify", n); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "settings.notifications", "notifications", "")
	writeJSON(w, http.StatusOK, s.notifySettings(ctx))
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	var in struct {
		Which string `json:"which"`
		To    string `json:"to"`
	}
	if !decode(w, r, &in) {
		return
	}
	n := s.notifySettings(ctx)
	switch in.Which {
	case "email":
		to := in.To
		if to == "" {
			to = u.Email
		}
		err := s.sendEmail(ctx, to, s.installName(ctx)+" test message", "This is a test from the notification settings. If you can read it, email works.")
		n.Email.LastTest = result(err, fmt.Sprintf("Sent to %s through %s:%d.", to, n.Email.Host, n.Email.Port))
	case "slack":
		ch := in.To
		if ch == "" {
			ch = n.Slack.DefaultChannel
		}
		team, err := s.postSlack(ctx, ch, "This is a test from Garth's notification settings.")
		if team != "" {
			n.Slack.Workspace = team
		}
		n.Slack.LastTest = result(err, fmt.Sprintf("Posted to %s in %s.", ch, team))
	default:
		fail(w, http.StatusBadRequest, "which is email or slack")
		return
	}
	if err := s.store.PutSetting(ctx, "notify", n); err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.notifySettings(ctx))
}

// ---- Toft installs ----

type ToftInstall struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	IsDefault bool      `json:"is_default"`
	Projects  int       `json:"projects"`
	AddedAt   time.Time `json:"added_at"`
	AddedBy   string    `json:"added_by"`
}

// toftInstalls are the Toft installs an administrator attached. Toft is
// theirs to turn on: with none, sessions have no Toft tab, no toft prompts
// and nowhere to deploy.
func (s *Server) toftInstalls(ctx context.Context) []ToftInstall {
	var out []ToftInstall
	_ = s.store.GetSetting(ctx, "toft_installs", &out)
	if out == nil {
		out = []ToftInstall{}
	}
	if ps, err := s.store.AllProjects(ctx); err == nil {
		for i := range out {
			out[i].Projects = 0
			for _, p := range ps {
				if p.ToftInstall == out[i].ID || (p.ToftInstall == "" && out[i].IsDefault) {
					out[i].Projects++
				}
			}
		}
	}
	return out
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}

func (s *Server) defaultToftURL(ctx context.Context) string {
	for _, t := range s.toftInstalls(ctx) {
		if t.IsDefault {
			return t.URL
		}
	}
	return ""
}

func (s *Server) getToftInstalls(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.toftInstalls(r.Context()))
}

func toftRefusal(list []ToftInstall, id, name, rawURL string) string {
	name, rawURL = strings.TrimSpace(name), strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if name == "" {
		return "give it a name"
	}
	if u, err := url.Parse(rawURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return "the address starts with https://"
	}
	for _, t := range list {
		if t.ID == id {
			continue
		}
		if strings.EqualFold(t.Name, name) {
			return fmt.Sprintf("there is already an install called %q", name)
		}
		if t.URL == rawURL {
			return "that install is already attached"
		}
	}
	return ""
}

func (s *Server) saveToft(ctx context.Context, list []ToftInstall) error {
	for i := range list {
		list[i].Projects = 0
	}
	return s.store.PutSetting(ctx, "toft_installs", list)
}

func (s *Server) addToftInstall(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct{ Name, URL string }
	if !decode(w, r, &in) {
		return
	}
	list := s.toftInstalls(r.Context())
	if why := toftRefusal(list, "", in.Name, in.URL); why != "" {
		fail(w, http.StatusBadRequest, why)
		return
	}
	list = append(list, ToftInstall{ID: "t" + randomID(4), Name: strings.TrimSpace(in.Name), URL: strings.TrimRight(strings.TrimSpace(in.URL), "/"),
		IsDefault: len(list) == 0, AddedAt: time.Now(), AddedBy: u.Username})
	if err := s.saveToft(r.Context(), list); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "toft.attach", in.Name, in.URL)
	writeJSON(w, http.StatusOK, s.toftInstalls(r.Context()))
}

func (s *Server) patchToftInstall(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Name      *string `json:"name"`
		URL       *string `json:"url"`
		IsDefault *bool   `json:"is_default"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	list := s.toftInstalls(r.Context())
	i := slices.IndexFunc(list, func(t ToftInstall) bool { return t.ID == id })
	if i < 0 {
		fail(w, http.StatusNotFound, "that install is gone")
		return
	}
	name, addr := list[i].Name, list[i].URL
	if in.Name != nil {
		name = *in.Name
	}
	if in.URL != nil {
		addr = *in.URL
	}
	if why := toftRefusal(list, id, name, addr); why != "" {
		fail(w, http.StatusBadRequest, why)
		return
	}
	list[i].Name, list[i].URL = strings.TrimSpace(name), strings.TrimRight(strings.TrimSpace(addr), "/")
	if in.IsDefault != nil && *in.IsDefault {
		for j := range list {
			list[j].IsDefault = j == i
		}
	}
	if err := s.saveToft(r.Context(), list); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "toft.change", list[i].Name, list[i].URL)
	writeJSON(w, http.StatusOK, s.toftInstalls(r.Context()))
}

func (s *Server) removeToftInstall(w http.ResponseWriter, r *http.Request, u store.User) {
	id := r.PathValue("id")
	list := s.toftInstalls(r.Context())
	i := slices.IndexFunc(list, func(t ToftInstall) bool { return t.ID == id })
	if i < 0 {
		fail(w, http.StatusNotFound, "that install is gone")
		return
	}
	// The last one may go: that turns Toft off.
	if list[i].IsDefault && len(list) > 1 {
		fail(w, http.StatusBadRequest, "make another install the default first")
		return
	}
	if apps, err := s.store.AllToftApps(r.Context()); err == nil {
		if n := len(slices.DeleteFunc(apps, func(a store.ToftApp) bool { return a.InstallID != id })); n > 0 {
			fail(w, http.StatusBadRequest, fmt.Sprintf("%d Toft app%s on this install %s linked to projects; unlink %s in the projects’ settings first", n, map[bool]string{true: "", false: "s"}[n == 1], map[bool]string{true: "is", false: "are"}[n == 1], map[bool]string{true: "it", false: "them"}[n == 1]))
			return
		}
	}
	name := list[i].Name
	list = slices.Delete(list, i, i+1)
	if err := s.saveToft(r.Context(), list); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "toft.detach", name, "")
	writeJSON(w, http.StatusOK, s.toftInstalls(r.Context()))
}

var errNoMail = errors.New("no mail server is set")
