package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// ---- the org policy: a baseline every session follows ----
//
// One Garth-hosted project, picked by an administrator, holds it in
// policy/base/ (gitsvc.PolicyBase). A session fixes the policy project's
// default-branch commit when it is made and gets the baseline at that commit
// in its init; the sandbox never gets git access to the policy repo.

// orgPolicyKey is the setting naming the policy project ("" for none). The
// role query reads it too, to let everyone signed in read that project.
const orgPolicyKey = "org_policy_project"

// builtins are the skills (/opt/toft/.claude/skills) and slash commands
// (sandbox/garth/prompts) the sandbox image carries; the baseline may not
// take one's name. Keep in step with the image.
var builtins = gitsvc.Builtins{
	Skills:  []string{"toft-cli", "toft-sdk"},
	Prompts: []string{"deploy", "fix-deploy", "toft-logs", "toft-status", "try-app"},
}

// policyCache holds baselines by "project@commit": a commit never changes.
var policyCache sync.Map

func (s *Server) orgPolicyProject(ctx context.Context) string {
	var id string
	if err := s.store.GetSetting(ctx, orgPolicyKey, &id); err != nil {
		slog.Error("org policy setting", "err", err)
	}
	return id
}

func (s *Server) isPolicyProject(ctx context.Context, projectID string) bool {
	id := s.orgPolicyProject(ctx)
	return id != "" && id == projectID
}

// policyAt is the baseline of a project at a commit, checked.
func (s *Server) policyAt(ctx context.Context, projectID, commit string) (gitsvc.Policy, error) {
	key := projectID + "@" + commit
	if v, ok := policyCache.Load(key); ok {
		return v.(gitsvc.Policy), nil
	}
	p, err := s.git.PolicyAt(ctx, projectID, commit, builtins)
	if err != nil {
		return p, err
	}
	policyCache.Store(key, p)
	return p, nil
}

// errPolicyUnreadable is what a person sees when the baseline can't be had.
var errPolicyUnreadable = errors.New("the org policy couldn't be read; tell an administrator")

// pinPolicy is the policy project and its commit a new session will run
// under: none when no policy project is set. The baseline at that commit is
// read (and checked) here, so a session never starts on one it can't have.
func (s *Server) pinPolicy(ctx context.Context) (project, commit string, err error) {
	id := s.orgPolicyProject(ctx)
	if id == "" {
		return "", "", nil
	}
	p, err := s.store.Project(ctx, id)
	if err != nil {
		return "", "", s.policyUnreadable(ctx, id, "", err)
	}
	head := s.git.BranchHead(ctx, id, p.DefaultBranch)
	if head == "" {
		return "", "", s.policyUnreadable(ctx, id, "", errors.New("its default branch has no commits"))
	}
	if _, err := s.policyAt(ctx, id, head); err != nil {
		return "", "", s.policyUnreadable(ctx, id, head, err)
	}
	return id, head, nil
}

var (
	policyAlertMu   sync.Mutex
	policyAlertLast = map[string]time.Time{}
)

// policyUnreadable logs why, records it, and tells the administrators by
// email at most once an hour for the same commit. It returns the error a
// person is shown.
func (s *Server) policyUnreadable(ctx context.Context, project, commit string, cause error) error {
	slog.Error("org policy unreadable", "project", project, "commit", commit, "err", cause)
	key := project + "@" + commit
	policyAlertMu.Lock()
	recent := time.Since(policyAlertLast[key]) < time.Hour
	if !recent {
		policyAlertLast[key] = time.Now()
	}
	policyAlertMu.Unlock()
	if recent {
		return errPolicyUnreadable
	}
	_ = s.store.Audit(ctx, "garth", "policy.unreadable", project, short(commit)+": "+cause.Error())
	if s.notifySettings(ctx).Email.Enabled {
		body := "Sessions can't start because the org policy couldn't be read.\n\n" + cause.Error() +
			"\n\nFix the policy project's policy/base/ folder, or clear the policy project under Admin → Settings.\n"
		for _, to := range s.adminEmails(ctx) {
			s.emailAsync(ctx, to, s.installName(ctx)+": the org policy couldn't be read", body)
		}
	}
	return errPolicyUnreadable
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

// instructionChangesFor is what a merge of head would change in what agents
// follow; on the policy project, policy/ counts too.
func (s *Server) instructionChangesFor(ctx context.Context, p store.Project, head string) ([]gitsvc.InstructionChange, error) {
	var extra []string
	if s.isPolicyProject(ctx, p.ID) {
		extra = []string{gitsvc.PolicyRoot}
	}
	return s.git.InstructionChangesWith(ctx, p.ID, p.DefaultBranch, head, extra)
}

// ---- Admin → Settings, "Org policy" ----

type orgPolicyOut struct {
	Project *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"project"`
	Commit     string               `json:"commit,omitempty"`
	LastChange *gitsvc.PolicyChange `json:"last_change,omitempty"`
	Skills     []string             `json:"skills"`
	Prompts    []string             `json:"prompts"`
	System     bool                 `json:"system"` // it has a SYSTEM.md
	Bytes      int64                `json:"bytes"`
	// Error is why the baseline can't be used: sessions don't start until
	// it is fixed or the project cleared.
	Error string `json:"error,omitempty"`
	// Candidates are the projects that may be picked: Garth-hosted, not archived.
	Candidates []candidate `json:"candidates"`
}

type candidate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Server) orgPolicyState(ctx context.Context) orgPolicyOut {
	out := orgPolicyOut{Skills: []string{}, Prompts: []string{}, Candidates: []candidate{}}
	if ps, err := s.store.AllProjects(ctx); err == nil {
		for _, p := range ps {
			if p.UpstreamURL == "" && p.ArchivedAt == nil {
				out.Candidates = append(out.Candidates, candidate{p.ID, p.Name})
			}
		}
		sort.Slice(out.Candidates, func(i, j int) bool {
			return strings.ToLower(out.Candidates[i].Name) < strings.ToLower(out.Candidates[j].Name)
		})
	}
	id := s.orgPolicyProject(ctx)
	if id == "" {
		return out
	}
	p, err := s.store.Project(ctx, id)
	if err != nil {
		out.Error = "the policy project no longer exists"
		return out
	}
	out.Project = &struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{p.ID, p.Name}
	out.Commit = s.git.BranchHead(ctx, id, p.DefaultBranch)
	if out.Commit == "" {
		out.Error = "its default branch has no commits"
		return out
	}
	if c, err := s.git.LastPolicyChange(ctx, id, out.Commit); err == nil && c.Hash != "" {
		out.LastChange = &c
	}
	pol, err := s.policyAt(ctx, id, out.Commit)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Skills, out.Prompts, out.System, out.Bytes = pol.Skills, pol.Prompts, pol.System != "", pol.Bytes
	return out
}

func (s *Server) getOrgPolicy(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, s.orgPolicyState(r.Context()))
}

// putOrgPolicy picks the policy project, or clears it with "".
func (s *Server) putOrgPolicy(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	var in struct {
		ProjectID string `json:"project_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	before := s.orgPolicyProject(ctx)
	if in.ProjectID != "" {
		p, err := s.store.Project(ctx, in.ProjectID)
		if err != nil {
			fail(w, http.StatusNotFound, "no such project")
			return
		}
		if p.UpstreamURL != "" {
			fail(w, http.StatusBadRequest, "the policy project must be hosted in Garth: a project from a git host merges there, where Garth's review can't apply")
			return
		}
		if p.ArchivedAt != nil {
			fail(w, http.StatusBadRequest, "that project is archived")
			return
		}
		// Only its owner merges what every agent follows, for as long as it
		// is the policy project.
		on := true
		if err := s.store.PatchProject(ctx, p.ID, store.ProjectPatch{OwnerMergesInstructions: &on}); err != nil {
			internal(w, err)
			return
		}
		if err := s.store.PutSetting(ctx, orgPolicyKey, p.ID); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, u, "policy.project", p.Name, "set")
	} else if before != "" {
		if err := s.store.PutSetting(ctx, orgPolicyKey, ""); err != nil {
			internal(w, err)
			return
		}
		name := before
		if p, err := s.store.Project(ctx, before); err == nil {
			name = p.Name
		}
		s.audit(r, u, "policy.project", name, "cleared")
	}
	writeJSON(w, http.StatusOK, s.orgPolicyState(ctx))
}

// ---- a session's "Instructions in effect" ----

type instructionsOut struct {
	// Org is the baseline the session runs under, or nil for none.
	Org *struct {
		ProjectID   string   `json:"project_id"`
		ProjectName string   `json:"project_name"`
		Commit      string   `json:"commit"`
		System      bool     `json:"system"`
		Skills      []string `json:"skills"`
		Prompts     []string `json:"prompts"`
		// Shadowed are project skills with an org skill's name: the org's applies.
		Shadowed []string `json:"shadowed"`
	} `json:"org"`
	Personal bool `json:"personal"` // the person has personal instructions
}

func (s *Server) sessionInstructions(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	ctx := r.Context()
	out := instructionsOut{}
	if owner, err := s.store.UserByID(ctx, x.UserID); err == nil {
		out.Personal = strings.TrimSpace(owner.PersonalInstructions) != ""
	}
	if x.PolicyCommit != "" {
		pol, err := s.policyAt(ctx, x.PolicyProject, x.PolicyCommit)
		if err != nil {
			internal(w, err)
			return
		}
		name := x.PolicyProject
		if pp, err := s.store.Project(ctx, x.PolicyProject); err == nil {
			name = pp.Name
		}
		out.Org = &struct {
			ProjectID   string   `json:"project_id"`
			ProjectName string   `json:"project_name"`
			Commit      string   `json:"commit"`
			System      bool     `json:"system"`
			Skills      []string `json:"skills"`
			Prompts     []string `json:"prompts"`
			Shadowed    []string `json:"shadowed"`
		}{x.PolicyProject, name, x.PolicyCommit, pol.System != "", pol.Skills, pol.Prompts, []string{}}
		if es, err := s.git.Tree(ctx, p.ID, p.DefaultBranch, ".pi/skills"); err == nil {
			for _, e := range es {
				for _, k := range pol.Skills {
					if e.Name == k {
						out.Org.Shadowed = append(out.Org.Shadowed, k)
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}
