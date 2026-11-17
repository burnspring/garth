package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// ---- pausing and resuming ----

// pause saves the session's work and lets its pod go. The shim snapshots
// the workspace and Pi's session files to the control plane first; if it
// can't confirm that, the pod stays (unless force), because the pod's disk
// goes with it.
func (s *Server) pause(ctx context.Context, x store.Session, force bool) error {
	if x.State != store.SessionRunning && x.State != store.SessionStarting {
		return fmt.Errorf("the session is %s", x.State)
	}
	if h := s.liveHub(x.ID); h != nil {
		if _, err := h.control(ctx, "snapshot", 2*time.Minute); err != nil && !force {
			return fmt.Errorf("couldn't save the session's work before pausing: %w", err)
		}
		h.close("The session paused; nothing runs or is spent until it resumes.")
	} else if !force && x.State == store.SessionRunning {
		// Nobody connected: connect to save the work, then go.
		h := s.hubFor(x)
		<-h.ready
		if h.err != nil {
			// Unreached, the pod's work is unsaved: it stays, as when a
			// snapshot fails. Only a forced pause lets it go unsaved.
			return fmt.Errorf("couldn't reach the sandbox to save the session's work before pausing: %w", h.err)
		}
		_, err := h.control(ctx, "snapshot", 2*time.Minute)
		h.close("The session paused.")
		if err != nil {
			return fmt.Errorf("couldn't save the session's work before pausing: %w", err)
		}
	}
	if err := s.sandbox.Release(ctx, x.Claim); err != nil {
		return err
	}
	sessionStateMu.Lock()
	defer sessionStateMu.Unlock()
	return s.store.PauseSession(ctx, x.ID)
}

// resume starts a paused session on a new pod, with a new token; the shim
// restores the saved work onto it.
// signIn is how the person resuming it signed in, which the session takes on.
func (s *Server) resume(ctx context.Context, x store.Session, signIn string) (store.Session, error) {
	claim := fmt.Sprintf("garth-%s-%d", x.ID, x.Pods+1)
	tok, sealed, err := s.newSessionToken()
	if err != nil {
		return x, err
	}
	if err := s.store.ResumeSession(ctx, x.ID, claim, tok, sealed, signIn); err != nil {
		return x, err
	}
	x, err = s.store.Session(ctx, x.ID)
	if err != nil {
		return x, err
	}
	go s.bringUp(x)
	return x, nil
}

// tooOld says whether a session started longer ago than a session may run.
func (s *Server) tooOld(ctx context.Context, x store.Session) bool {
	pol := s.policies(ctx)
	return pol.SessionMaxHours > 0 && time.Since(x.CreatedAt) > time.Duration(pol.SessionMaxHours)*time.Hour
}

// endTooOld ends a paused session past the age limit, which can't resume:
// it would be stopped as soon as it came up. Left paused it would stand in
// the way of its person's next session on the project, so it ends; first
// its saved work that was never pushed goes on a branch of its own, since
// ending drops the saved work. It says what happened, for the person.
func (s *Server) endTooOld(ctx context.Context, x store.Session) (msg string, ended bool) {
	pol := s.policies(ctx)
	why := fmt.Sprintf("it reached the %d-hour limit", pol.SessionMaxHours)
	kept, err := s.git.KeepWIP(ctx, x.ProjectID, x.ID, x.Branch)
	if err != nil {
		// Its work can't be kept: leave it paused rather than drop it.
		slog.Error("keep WIP", "session", x.ID, "err", err)
		return fmt.Sprintf("this session started more than %d hours ago, the longest a session may run, so it can't resume, and its unpushed work couldn't be saved to a branch; an administrator can look at the log", pol.SessionMaxHours), false
	}
	msg = fmt.Sprintf("this session started more than %d hours ago, the longest a session may run, so it has ended; what it pushed is on %s", pol.SessionMaxHours, x.Branch)
	if kept != "" {
		why += "; its unpushed work is on " + kept
		msg += " and its unpushed work is on " + kept
	}
	slog.Info("session too old", "session", x.ID, "kept", kept)
	s.endSession(ctx, x, store.SessionStopped, why)
	_ = s.store.Audit(ctx, "garth", "session.stop", x.ProjectID, x.Branch+": past the age limit")
	return msg, true
}

func (s *Server) pauseSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID && !canManage(p, u) {
		fail(w, http.StatusForbidden, "only the session's person or the project's owner can pause it")
		return
	}
	if err := s.pause(r.Context(), x, r.URL.Query().Get("force") == "1"); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r, u, "session.pause", p.Name, x.Branch)
	x, _ = s.store.Session(r.Context(), x.ID)
	writeJSON(w, http.StatusOK, x)
}

func (s *Server) resumeSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID && !u.Admin {
		fail(w, http.StatusForbidden, "only the session's person can resume it")
		return
	}
	if x.State != store.SessionPaused {
		writeJSON(w, http.StatusOK, x)
		return
	}
	if s.tooOld(r.Context(), x) {
		msg, _ := s.endTooOld(r.Context(), x)
		fail(w, http.StatusConflict, msg)
		return
	}
	owner, err := s.store.UserByID(r.Context(), x.UserID)
	if err != nil || owner.Status != store.StatusActive {
		fail(w, http.StatusForbidden, "the session's person can't sign in now, so it can't resume")
		return
	}
	if why := s.sessionRefusal(r.Context(), owner, p); why != "" {
		fail(w, http.StatusForbidden, why)
		return
	}
	x, err = s.resume(r.Context(), x, loginOf(r).Method)
	if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "session.resume", p.Name, x.Branch)
	writeJSON(w, http.StatusOK, x)
}

// ---- the reaper ----

// RunReaper looks after sessions and stale state once a minute until ctx
// ends: idle sessions are warned and then paused, sessions past the
// longest allowed are stopped, pods that never came up are failed, and
// ended shares and sign-ins are pruned.
func (s *Server) RunReaper(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		s.reap(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

const idleWarning = 5 * time.Minute

func (s *Server) reap(ctx context.Context) {
	pol := s.policies(ctx)
	idle := time.Duration(pol.SessionIdleMinutes) * time.Minute
	maxAge := time.Duration(pol.SessionMaxHours) * time.Hour
	now := time.Now()
	live, err := s.store.LiveSessions(ctx)
	if err != nil {
		slog.Error("reaper", "err", err)
		return
	}
	for _, x := range live {
		switch {
		case now.Sub(x.CreatedAt) > maxAge:
			// Save its work first, as a pause does, then end it as a paused
			// one past the limit ends: unpushed work goes on a branch.
			if !s.claimPause(x.ID) {
				continue
			}
			s.bg.Add(1)
			go func(x store.Session) {
				defer s.bg.Done()
				defer s.releasePause(x.ID)
				ctx := context.Background()
				slog.Info("reaper: session too old", "session", x.ID)
				err := s.pause(ctx, x, false)
				if err != nil {
					// Unsaved, it still mustn't run past the limit: the last
					// snapshot (if any) is what's kept.
					slog.Warn("reaper: save before age limit", "session", x.ID, "err", err)
					err = s.pause(ctx, x, true)
				}
				if err != nil {
					slog.Error("reaper: pause at age limit", "session", x.ID, "err", err)
					s.endSession(ctx, x, store.SessionStopped, fmt.Sprintf("it reached the %d-hour limit", pol.SessionMaxHours))
					_ = s.store.Audit(ctx, "garth", "session.stop", x.ProjectID, x.Branch+": past the age limit")
					return
				}
				if cur, err := s.store.Session(ctx, x.ID); err == nil {
					s.endTooOld(ctx, cur)
				}
			}(x)
		case x.State == store.SessionStarting && now.Sub(x.LastActivity) > 3*s.cfg.StartTimeout && !s.isStarting(x.ID):
			s.endSession(ctx, x, store.SessionFailed, "the sandbox never came up")
		case x.State == store.SessionRunning && now.Sub(x.LastActivity) > idle && !s.busy(x.ID):
			// Saving the work can take a while (or wait on a pod that's
			// gone); one session's pause mustn't hold up the rest.
			if !s.claimPause(x.ID) {
				continue
			}
			s.bg.Add(1)
			go func(x store.Session) {
				defer s.bg.Done()
				defer s.releasePause(x.ID)
				slog.Info("reaper: pausing idle session", "session", x.ID)
				if err := s.pause(context.Background(), x, false); err != nil {
					slog.Warn("reaper: pause", "session", x.ID, "err", err)
					return
				}
				_ = s.store.Audit(context.Background(), "garth", "session.pause", x.ProjectID, x.Branch+": idle")
			}(x)
		case x.State == store.SessionRunning && now.Sub(x.LastActivity) > idle-idleWarning:
			if h := s.liveHub(x.ID); h != nil {
				h.broadcast(map[string]any{"type": "idle_warning", "pause_at": x.LastActivity.Add(idle).UTC().Format(time.RFC3339)})
			}
		}
	}
	// Paused past the age limit: nothing can resume them, and each would
	// keep its person from starting another on the project.
	if paused, err := s.store.SessionsInStates(ctx, store.SessionPaused); err == nil {
		for _, x := range paused {
			if now.Sub(x.CreatedAt) > maxAge && maxAge > 0 {
				s.endTooOld(ctx, x)
			}
		}
	}
	s.tendPool(ctx)
	s.EvaluateAlerts(ctx)
	s.revokeDue(ctx, revokeRetry)
	if now.Minute() == 0 {
		_ = s.store.PruneShares(ctx)
		_ = s.store.PruneLogins(ctx)
	}
	s.endOrphanSessions(ctx, "")
	s.recheckClients(ctx)
}

// endOrphanSessions ends live sessions whose person can no longer work on
// the project (projectID "" is every project): removed from it, a share
// that ran out, out of the group that gave it, made a viewer. Otherwise the
// pod keeps the project's repository and secrets until it idles out. The
// reaper runs it each minute; a change to who has access runs it at once.
func (s *Server) endOrphanSessions(ctx context.Context, projectID string) {
	live, err := s.store.LiveSessions(ctx)
	if err != nil {
		return
	}
	for _, x := range live {
		if projectID != "" && x.ProjectID != projectID {
			continue
		}
		p, err := s.store.ProjectFor(ctx, x.ProjectID, x.UserID)
		if err == nil && p.Role != store.RoleViewer {
			continue
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			continue // a failed lookup ends nothing
		}
		slog.Info("ending session: its person lost access to the project", "session", x.ID, "user", x.Username)
		s.endSession(ctx, x, store.SessionStopped, "its person no longer has access to the project")
		_ = s.store.Audit(ctx, "garth", "session.stop", x.ProjectID, x.Branch+": "+x.Username+" no longer has access")
	}
}

func (s *Server) isStarting(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starting[id]
}

// busy says whether the agent is mid-turn: the gateway answered a call in
// the last two minutes. The idle clock is the person's, not the agent's,
// but a turn in progress isn't cut off.
func (s *Server) busy(id string) bool {
	t, err := s.store.Total(context.Background(), store.UsageFilter{SessionID: id, Since: time.Now().Add(-2 * time.Minute)})
	return err == nil && t.Requests > 0
}

// ---- guests ----

type guestOut struct {
	store.Guest
	Online bool `json:"online"`
}

func (s *Server) guestRows(ctx context.Context, x store.Session) ([]guestOut, error) {
	gs, err := s.store.Guests(ctx, x.ID)
	if err != nil {
		return nil, err
	}
	online := map[string]bool{}
	if h := s.liveHub(x.ID); h != nil {
		online = h.online()
	}
	out := []guestOut{}
	for _, g := range gs {
		out = append(out, guestOut{g, online[g.Username]})
	}
	return out, nil
}

func (s *Server) getGuests(w http.ResponseWriter, r *http.Request, u store.User) {
	x, _, ok := s.session(w, r, u)
	if !ok {
		return
	}
	rows, err := s.guestRows(r.Context(), x)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// putGuests sets who may join the session. A guest must have access to the
// project. Removing one disconnects them.
func (s *Server) putGuests(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID {
		fail(w, http.StatusForbidden, "only the session's person invites people into it")
		return
	}
	var in []struct {
		Username string `json:"username"`
		Access   string `json:"access"`
	}
	if !decode(w, r, &in) {
		return
	}
	var gs []store.Guest
	var names []string
	for _, g := range in {
		gu, err := s.store.UserByName(ctx, strings.ToLower(strings.TrimSpace(g.Username)))
		if err != nil || gu.Status != store.StatusActive {
			fail(w, http.StatusBadRequest, fmt.Sprintf("nobody active is called %q", g.Username))
			return
		}
		if gu.ID == u.ID {
			continue
		}
		if _, err := s.store.ProjectFor(ctx, p.ID, gu.ID); err != nil {
			fail(w, http.StatusBadRequest, fmt.Sprintf("%s doesn't have access to %s; share the project with them first", gu.Username, p.Name))
			return
		}
		gs = append(gs, store.Guest{UserID: gu.ID, Access: g.Access})
		names = append(names, gu.Username+" ("+g.Access+")")
	}
	if err := s.store.SetGuests(ctx, x.ID, gs); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// Anyone connected whose invitation changed reconnects with the new access.
	if h := s.liveHub(x.ID); h != nil {
		keep := map[int64]string{}
		for _, g := range gs {
			keep[g.UserID] = g.Access
		}
		h.mu.Lock()
		for c := range h.clients {
			if c.access != "owner" && keep[c.user.ID] != c.access {
				delete(h.clients, c)
				close(c.out)
			}
		}
		h.mu.Unlock()
	}
	s.audit(r, u, "session.share", p.Name, strings.Join(names, ", "))
	rows, _ := s.guestRows(ctx, x)
	writeJSON(w, http.StatusOK, rows)
}

// guestDriving says whether the session's pod can't be trusted to act as
// its person: a guest who may drive is in the session now, or one has sent
// the agent something since this pod started (what they began may still be
// running after they leave). A new pod — a resume — starts clean.
func (s *Server) guestDriving(sessionID string) bool {
	if h := s.liveHub(sessionID); h != nil && h.guestDriving() {
		return true
	}
	drove, err := s.store.GuestDrove(context.Background(), sessionID)
	return err == nil && drove
}

// markGuestDrove records, once per pod, that a guest drove it.
func (s *Server) markGuestDrove(h *hub, guest store.User) {
	ctx := context.Background()
	first, err := s.store.MarkGuestDrove(ctx, h.id)
	if err != nil {
		slog.Error("guest drove", "session", h.id, "err", err)
		return
	}
	if !first {
		return
	}
	x, err := s.store.Session(ctx, h.id)
	if err != nil {
		return
	}
	_ = s.store.Audit(ctx, guest.Username, "session.guest_drove", x.ProjectID, "session "+x.ID+" ("+x.Username+"'s): it no longer deploys as them until it resumes on a new sandbox")
	go h.broadcast(map[string]string{"type": "status", "text": fmt.Sprintf("%s is driving. Until this session is paused and resumed, it won't fetch or push to a git host or deploy to Toft as %s.", guest.Username, x.Username)})
}

// ---- every live session, for administrators ----

// PodInfo is optional on a Sandbox: where a claim's pod runs and what it uses.
type PodInfo interface {
	PodInfo(ctx context.Context, claim string) (pod, node string, cpuMilli, memMi int, err error)
}

type adminSessionOut struct {
	SessionID    string    `json:"session_id"`
	Username     string    `json:"username"`
	Project      string    `json:"project"`
	ProjectID    string    `json:"project_id"`
	Model        string    `json:"model"`
	Started      time.Time `json:"started"`
	State        string    `json:"state"`
	Pod          string    `json:"pod"`
	Node         string    `json:"node"`
	CPUm         int       `json:"cpu_m"`
	MemMi        int       `json:"mem_mi"`
	Cost         float64   `json:"cost"`
	RatePerHour  float64   `json:"rate_per_hour"`
	LastActivity time.Time `json:"last_activity"`
}

func (s *Server) adminSessions(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	xs, err := s.store.SessionsInStates(ctx, store.SessionStarting, store.SessionRunning, store.SessionPaused)
	if err != nil {
		internal(w, err)
		return
	}
	l := s.labels(ctx)
	info, _ := s.sandbox.(PodInfo)
	out := []adminSessionOut{}
	for _, x := range xs {
		t, _ := s.store.Total(ctx, store.UsageFilter{SessionID: x.ID})
		hour, _ := s.store.Total(ctx, store.UsageFilter{SessionID: x.ID, Since: time.Now().Add(-time.Hour)})
		row := adminSessionOut{SessionID: x.ID, Username: x.Username, Project: l.of("project", x.ProjectID), ProjectID: x.ProjectID,
			Model: x.Model, Started: x.CreatedAt, State: x.State, Pod: "—", Node: "—", Cost: t.Cost, RatePerHour: hour.Cost, LastActivity: x.LastActivity}
		if info != nil && x.State == store.SessionRunning {
			if pod, node, cpu, mem, err := info.PodInfo(ctx, x.Claim); err == nil {
				row.Pod, row.Node, row.CPUm, row.MemMi = pod, node, cpu, mem
			}
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminStopSession(w http.ResponseWriter, r *http.Request, u store.User) {
	x, err := s.store.Session(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such session")
		return
	}
	s.endSession(r.Context(), x, store.SessionStopped, "an administrator stopped it")
	s.audit(r, u, "session.stop", x.ProjectID, x.Branch+" (as an administrator)")
	w.WriteHeader(http.StatusNoContent)
}

// ---- an ended session's conversation ----

type transcriptEntryOut struct {
	At     time.Time `json:"at"`
	Role   string    `json:"role"`
	Author string    `json:"author,omitempty"`
	Text   string    `json:"text"`
	Tool   *struct {
		Name    string `json:"name"`
		Summary string `json:"summary"`
		Output  string `json:"output,omitempty"`
		Error   bool   `json:"error,omitempty"`
	} `json:"tool,omitempty"`
}

func (s *Server) transcript(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID && !canManage(p, u) {
		if _, err := s.store.Guest(ctx, x.ID, u.ID); err != nil {
			fail(w, http.StatusForbidden, "a session's conversation is its person's, its guests' and the project owner's")
			return
		}
	}
	es, err := s.store.Transcript(ctx, x.ID)
	if err != nil {
		internal(w, err)
		return
	}
	entries := []transcriptEntryOut{{At: x.CreatedAt, Role: "system", Text: "Session started on " + x.Branch + " from " + p.DefaultBranch + "."}}
	for _, e := range es {
		o := transcriptEntryOut{At: e.At, Role: e.Role, Author: e.Author, Text: e.Text}
		if e.Role == "tool" {
			o.Tool = &struct {
				Name    string `json:"name"`
				Summary string `json:"summary"`
				Output  string `json:"output,omitempty"`
				Error   bool   `json:"error,omitempty"`
			}{e.ToolName, e.ToolSummary, e.ToolOutput, e.ToolError}
		}
		entries = append(entries, o)
	}
	if x.Error != "" {
		entries = append(entries, transcriptEntryOut{At: x.LastActivity, Role: "system", Text: x.Error})
	}
	t, _ := s.store.Total(ctx, store.UsageFilter{SessionID: x.ID})
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": x.ID, "project_id": p.ID, "project": p.Name, "username": x.Username, "branch": x.Branch,
		"model": x.Model, "state": x.State, "started": x.CreatedAt, "ended": x.EndedAt,
		"cost": t.Cost, "input_tokens": t.Input + t.CacheRead + t.CacheWrite, "output_tokens": t.Output,
		"outcome": s.outcome(ctx, p, x), "entries": entries,
	})
}

// outcome is what became of a session's branch.
func (s *Server) outcome(ctx context.Context, p store.Project, x store.Session) map[string]any {
	evs, _ := s.store.AuditEvents(ctx, store.AuditQuery{Action: "project.merge", Limit: 1000})
	n := 0
	for _, e := range evs {
		if strings.Contains(e.Detail, "from "+x.Branch) {
			n++
		}
	}
	// The kind is the headline; a detail only where it adds to it.
	if n == 1 {
		return map[string]any{"kind": "merged", "detail": "Into " + p.DefaultBranch}
	}
	if n > 1 {
		return map[string]any{"kind": "merged", "detail": fmt.Sprintf("Into %s, %d times", p.DefaultBranch, n)}
	}
	if s.git.HasBranch(ctx, p.ID, x.Branch) {
		return map[string]any{"kind": "pushed", "detail": "The branch is kept"}
	}
	return map[string]any{"kind": "nothing"}
}

func (s *Server) claimPause(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pausing[id] {
		return false
	}
	s.pausing[id] = true
	return true
}

func (s *Server) releasePause(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pausing, id)
}
