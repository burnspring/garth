package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// startSession returns the caller's live session on the project, or claims a
// pod for a new one. The pod comes up in the background; the page polls.
//
// A body with a fix (Fix with Garth, fix.go) starts the session from the
// branch the app deploys from, fetched from the host first, and gives the
// agent the failure as its first message; a live session is given the
// failure instead, its branch left where it is.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	var in fixRequest
	if err := decodeOptional(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	if p.Role == store.RoleViewer {
		fail(w, http.StatusForbidden, "viewers can read the project but not start a session")
		return
	}
	if p.ArchivedAt != nil {
		fail(w, http.StatusConflict, "this project is archived; its owner can unarchive it to work on it again")
		return
	}
	var fix *store.SessionFix
	if in.Fix != "" {
		f, why := s.sessionFix(r.Context(), in)
		if why != "" {
			fail(w, http.StatusBadRequest, why)
			return
		}
		if p.UpstreamURL == "" {
			fail(w, http.StatusConflict, "Fix with Garth ships to the branch the app deploys from, and this project doesn’t follow a repository on a git host")
			return
		}
		if err := s.fetchDeployBranch(r.Context(), p, u.ID, f.Branch); err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		fix = &f
	}
	// One start at a time per person and project: two at once would each
	// find no live session and make one.
	unlock := startLocks.lock(p.ID + " " + fmt.Sprint(u.ID))
	defer unlock()
	if x, err := s.store.ActiveSession(r.Context(), p.ID, u.ID); err == nil && x.State == store.SessionPaused && s.tooOld(r.Context(), x) {
		// Too old to resume: it ends (its unpushed work kept on a branch)
		// and a new one starts below. If its work couldn't be kept, it stays.
		if msg, ended := s.endTooOld(r.Context(), x); !ended {
			fail(w, http.StatusConflict, msg)
			return
		}
	}
	if x, err := s.store.ActiveSession(r.Context(), p.ID, u.ID); err == nil {
		if fix != nil {
			if err := s.store.SetSessionFix(r.Context(), x.ID, *fix); err != nil {
				internal(w, err)
				return
			}
			x.Fix, x.FixPrompted = fix, false
			s.useToftInstall(x.ID, fix.InstallID)
			s.audit(r, u, "session.fix", p.Name, fix.App+": "+fix.Kind+":"+fix.ID+" (into "+x.Branch+")")
			if h := s.liveHub(x.ID); h != nil && h.isReady() {
				go s.promptFix(h)
			}
		}
		if x.State == store.SessionPaused {
			if why := s.sessionRefusal(r.Context(), u, p); why != "" {
				fail(w, http.StatusForbidden, why)
				return
			}
			if x, err = s.resume(r.Context(), x, loginOf(r).Method); err != nil {
				internal(w, err)
				return
			}
			s.audit(r, u, "session.resume", p.Name, x.Branch)
		}
		writeJSON(w, http.StatusOK, x)
		return
	}
	if why := s.sessionRefusal(r.Context(), u, p); why != "" {
		fail(w, http.StatusForbidden, why)
		return
	}
	polProject, polCommit, err := s.pinPolicy(r.Context())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "Can't start: "+err.Error())
		return
	}
	id := randomID(5)
	tok, sealed, err := s.newSessionToken()
	if err != nil {
		internal(w, err)
		return
	}
	x := store.Session{
		ID: id, ProjectID: p.ID, UserID: u.ID, Username: u.Username,
		Branch: "session/" + u.Username + "/" + id, Claim: "garth-" + id,
		Token: tok, TokenSealed: sealed, SignIn: loginOf(r).Method,
		State: store.SessionStarting, CreatedAt: time.Now(),
		PolicyProject: polProject, PolicyCommit: polCommit,
		Fix: fix,
	}
	if fix != nil {
		x.Base = fix.Branch
	}
	if err := s.store.CreateSession(r.Context(), x); err != nil {
		internal(w, err)
		return
	}
	detail := x.Branch
	if polCommit != "" {
		detail += "; org policy " + short(polCommit)
	}
	if fix != nil {
		detail += "; fix " + fix.App + " " + fix.Kind + ":" + fix.ID + " from " + fix.Branch
		s.useToftInstall(x.ID, fix.InstallID)
	}
	s.audit(r, u, "session.start", p.Name, detail)
	go s.bringUp(x)
	writeJSON(w, http.StatusCreated, x)
}

// keyedLocks is a mutex per key, kept only while someone holds or waits on it.
type keyedLocks struct {
	mu sync.Mutex
	m  map[string]*keyedLock
}

type keyedLock struct {
	sync.Mutex
	n int
}

func (k *keyedLocks) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyedLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyedLock{}
		k.m[key] = l
	}
	l.n++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		if l.n--; l.n == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}

var startLocks keyedLocks

// sessionStateMu orders the writes that move a session between states
// here, so a check of the state and the write that follows it are one step:
// a start finishing can't overwrite a pause or a stop made meanwhile.
var sessionStateMu sync.Mutex

// sessionRefusal is why the person may not start another session now, or "".
func (s *Server) sessionRefusal(ctx context.Context, u store.User, p store.Project) string {
	return s.policyRefusal(ctx, u, p)
}

// bringUp claims a pod for the session from its project's template and
// waits for it. The page polls the session until it is running.
func (s *Server) bringUp(x store.Session) {
	ctx := context.Background()
	s.mu.Lock()
	s.starting[x.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starting, x.ID)
		s.mu.Unlock()
	}()
	pool, template := "", ""
	if p, err := s.store.Project(ctx, x.ProjectID); err == nil {
		template = s.templateFor(ctx, p)
		for _, t := range s.templateList(ctx) {
			if t.ID == template {
				pool = t.Pool
			}
		}
	}
	defer s.forgetStart(x.ID)
	err := s.claimNoting(ctx, x.ID, x.Claim, pool, template, map[string]string{"garth/project": x.ProjectID, "garth/user": x.Username, "garth/session": x.ID})
	// Stopped or paused while it was starting, or deleted with its project:
	// that stands, and the pod goes. The check and the write are one step.
	sessionStateMu.Lock()
	cur, cerr := s.store.Session(ctx, x.ID)
	moved := errors.Is(cerr, store.ErrNotFound) || (cerr == nil && cur.State != store.SessionStarting)
	switch {
	case moved:
	case err == nil:
		_ = s.store.SetSessionState(ctx, x.ID, store.SessionRunning, "")
	case x.Pods > 1:
		// A resume: the saved work is still there for the next try.
		_ = s.store.PauseSession(ctx, x.ID)
		_ = s.store.SetSessionState(ctx, x.ID, store.SessionPaused, "couldn't resume: "+err.Error())
	default:
		_ = s.store.SetSessionState(ctx, x.ID, store.SessionFailed, err.Error())
	}
	sessionStateMu.Unlock()
	if err != nil {
		slog.Error("session start", "session", x.ID, "err", err)
	}
	if moved || err != nil {
		_ = s.sandbox.Release(ctx, x.Claim)
		return
	}
	slog.Info("session running", "session", x.ID, "user", x.Username, "project", x.ProjectID)
}

// endSession releases the session's pod and records how it ended. Its token
// stops resolving at once, so the git service and the gateway refuse it.
func (s *Server) endSession(ctx context.Context, x store.Session, state, why string) {
	if h := s.liveHub(x.ID); h != nil {
		msg := "The session ended."
		if why != "" {
			msg = "The session ended: " + why + "."
		}
		h.close(msg)
	}
	if err := s.sandbox.Release(ctx, x.Claim); err != nil {
		slog.Error("release", "session", x.ID, "err", err)
	}
	sessionStateMu.Lock()
	err := s.store.SetSessionState(ctx, x.ID, state, why)
	sessionStateMu.Unlock()
	if err != nil {
		slog.Error("session state", "session", x.ID, "err", err)
	}
	s.afterSessionEnd(ctx, x)
}

// session loads a session the caller may see: anyone with a role on its
// project may read it; only its owner may drive it.
func (s *Server) session(w http.ResponseWriter, r *http.Request, u store.User) (store.Session, store.Project, bool) {
	x, err := s.store.Session(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such session")
		return x, store.Project{}, false
	}
	p, err := s.store.ProjectFor(r.Context(), x.ProjectID, u.ID)
	if errors.Is(err, store.ErrNotFound) && u.Admin {
		// As s.project: an administrator sees every project, as a viewer.
		p, err = s.store.Project(r.Context(), x.ProjectID)
		p.Role = store.RoleViewer
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such session")
		return x, p, false
	}
	if err != nil {
		internal(w, err)
		return x, p, false
	}
	return x, p, true
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": x, "project": p, "mine": x.UserID == u.ID})
}

func (s *Server) stopSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID && p.Role != store.RoleOwner && !u.Admin {
		fail(w, http.StatusForbidden, "only the session's owner or the project owner can stop it")
		return
	}
	s.endSession(r.Context(), x, store.SessionStopped, "")
	s.audit(r, u, "session.stop", p.Name, x.Branch)
	w.WriteHeader(http.StatusNoContent)
}

// deleteSession removes an ended session: its record, transcript and guest
// list, and with ?branch=1 its branches too (the session's and the
// -unpushed one an age-limit end kept). Its usage and audit entries stay.
// The same people who may end a session may delete it.
func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID && p.Role != store.RoleOwner && !u.Admin {
		fail(w, http.StatusForbidden, "only the session's person or the project owner can delete it")
		return
	}
	if x.State != store.SessionStopped && x.State != store.SessionFailed {
		fail(w, http.StatusConflict, "the session is "+x.State+"; end it first")
		return
	}
	ctx := r.Context()
	branches := r.URL.Query().Get("branch") == "1"
	if branches {
		if x.Branch == p.DefaultBranch {
			fail(w, http.StatusConflict, "the session's branch is the project's default branch")
			return
		}
		for _, b := range []string{x.Branch, x.Branch + "-unpushed"} {
			if err := s.git.DeleteBranch(ctx, p.ID, b); err != nil {
				internal(w, err)
				return
			}
		}
	}
	if err := s.store.DeleteSession(ctx, x.ID); err != nil {
		internal(w, err)
		return
	}
	detail := x.Branch + ": session deleted"
	if branches {
		detail += ", with its branch"
	}
	s.audit(r, u, "session.delete", p.Name, detail)
	w.WriteHeader(http.StatusNoContent)
}

// instructionChanges lists what a merge of the session's branch would change
// in AGENTS.md, memory/ and .pi/: what every agent on the project follows.
func (s *Server) instructionChanges(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	head := s.git.BranchHead(r.Context(), p.ID, x.Branch)
	cs, err := s.instructionChangesFor(r.Context(), p, head)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"head": head, "changes": cs})
}

// mergeSession merges the session's branch into the default branch, here in
// the bare repo. A branch that changes instruction files merges only with
// confirm_instructions (the person ticked that they read them), and only by
// the owner when the project says so.
//
// The branch is resolved to a commit once; the check and the merge both use
// it, so a push in between is never merged unseen. A confirmation names the
// commit the dialog showed (head), and is refused when the branch has moved.
func (s *Server) mergeSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if p.Role == store.RoleViewer {
		fail(w, http.StatusForbidden, "viewers cannot merge")
		return
	}
	// Its default branch is the git host's: a merge here would leave Garth's
	// copy apart from it. The host merges (a pull request, or a push there).
	if p.UpstreamURL != "" {
		fail(w, http.StatusConflict, p.DefaultBranch+" follows "+repoPath(p.UpstreamURL)+"; merge there")
		return
	}
	var in struct {
		ConfirmInstructions bool   `json:"confirm_instructions"`
		Head                string `json:"head"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	head := s.git.BranchHead(r.Context(), p.ID, x.Branch)
	changes, err := s.instructionChangesFor(r.Context(), p, head)
	if err != nil {
		internal(w, err)
		return
	}
	if len(changes) > 0 {
		policy := s.isPolicyProject(r.Context(), p.ID)
		if (p.OwnerMergesInstructions || policy) && p.Role != store.RoleOwner {
			failWith(w, http.StatusForbidden, "this branch changes AGENTS.md, memory/ or .pi/, and on this project only the owner merges those",
				map[string]any{"instruction_changes": changes})
			return
		}
		// A baseline every session must read is checked before it lands.
		// It is checked as the merge would leave it: two branches that each
		// pass can merge into one that doesn't.
		if policy && gitsvc.TouchesPolicy(changes) {
			merged, err := s.git.MergePreview(r.Context(), p.ID, p.DefaultBranch, head)
			if err != nil {
				internal(w, err)
				return
			}
			if merged == "" {
				merged = head // nothing to merge, or a conflict: MergeAt says which
			}
			if _, err := s.git.PolicyAt(r.Context(), p.ID, merged, builtins); err != nil {
				var pe *gitsvc.PolicyError
				if errors.As(err, &pe) {
					fail(w, http.StatusUnprocessableEntity, "this would break the org policy: "+pe.Msg)
					return
				}
				internal(w, err)
				return
			}
		}
		if !in.ConfirmInstructions {
			failWith(w, http.StatusConflict, "this branch changes what every agent on the project follows; read the changes and confirm",
				map[string]any{"instruction_changes": changes, "head": head, "needs_confirmation": true})
			return
		}
		if in.Head != head {
			failWith(w, http.StatusConflict, "the branch has changed since you read its changes; read them again and confirm",
				map[string]any{"instruction_changes": changes, "head": head, "needs_confirmation": true, "branch_moved": true})
			return
		}
	}
	res, err := s.git.MergeAt(r.Context(), p.ID, p.DefaultBranch, x.Branch, head, u.CommitName(), u.CommitEmail())
	if err != nil {
		internal(w, err)
		return
	}
	slog.Info("merge", "session", x.ID, "by", u.Username, "status", res.Status)
	if res.Status == "merged" || res.Status == "fast_forward" {
		detail := res.Status + " to " + res.Commit + " from " + x.Branch
		if len(changes) > 0 {
			paths := make([]string, len(changes))
			for i, c := range changes {
				paths[i] = c.Path
			}
			detail += "; instructions confirmed: " + strings.Join(paths, ", ")
		}
		s.audit(r, u, "project.merge", p.Name, detail)
	}
	writeJSON(w, http.StatusOK, res)
}
