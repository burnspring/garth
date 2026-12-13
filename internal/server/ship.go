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
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// Ship: Fix with Garth's last step. The session's pushed head goes onto the
// branch the Toft app deploys from — on the host, as the person, never
// forced — and the live app is redeployed from that branch with the
// session's Toft key. A failed job run is rerun once the deploy is live.
// There is no review: the person's click is the check, and the host's own
// rules for the person still decide whether the push lands.
//
// This is the one place a session's work reaches a project's upstream branch
// from the control plane. mergeSession's refusal ("merge there") stands for
// the Merge button: its reason is that a merge in Garth's copy would leave
// it apart from the host, and Ship merges nothing here — it pushes to the
// host, and Garth's copy follows as after any push (syncFromUpstream).
//
// What a ship is doing lives in memory, per session; a restart forgets it,
// and Toft's own page still says what was deployed.

// Ship states, in order; failed and rolled_back end one.
const (
	shipPushing     = "pushing"
	shipDeploying   = "deploying"
	shipRerunning   = "rerunning"
	shipShipped     = "shipped"
	shipFailed      = "failed"
	shipRollingBack = "rolling_back"
	shipRolledBack  = "rolled_back"
)

type shipState struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// Commit is what was pushed onto Branch.
	Commit string `json:"commit"`
	Branch string `json:"branch"`
	App    string `json:"app"`
	// Pushed says the commit is on the host's branch, whatever followed.
	Pushed bool `json:"pushed"`
	// Deployment is the one that took the fix; Prior the one serving before,
	// which Roll back returns to.
	Deployment string `json:"deployment,omitempty"`
	Prior      string `json:"prior,omitempty"`
	// Rerun is the run a failed job's fix started, and RerunStatus its end.
	Rerun       string     `json:"rerun,omitempty"`
	RerunStatus string     `json:"rerun_status,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

func (st shipState) busy() bool {
	return st.State == shipPushing || st.State == shipDeploying || st.State == shipRerunning || st.State == shipRollingBack
}

// shipPoll is how often a ship asks Toft how its deploy is going, and
// shipDeployWait and shipRunWait how long it waits for one to end.
var (
	shipPoll       = 3 * time.Second
	shipDeployWait = 40 * time.Minute
	shipRunWait    = 30 * time.Minute
)

func (s *Server) shipOf(id string) (shipState, bool) {
	s.shipMu.Lock()
	defer s.shipMu.Unlock()
	st, ok := s.ships[id]
	if !ok {
		return shipState{}, false
	}
	return *st, true
}

// setShip changes the session's ship under the lock, and tells the
// session's browsers.
func (s *Server) setShip(id string, change func(*shipState)) shipState {
	s.shipMu.Lock()
	if s.ships == nil {
		s.ships = map[string]*shipState{}
	}
	st := s.ships[id]
	if st == nil {
		st = &shipState{}
		s.ships[id] = st
	}
	change(st)
	if !st.busy() && st.FinishedAt == nil {
		now := time.Now()
		st.FinishedAt = &now
	}
	out := *st
	s.shipMu.Unlock()
	if h := s.liveHub(id); h != nil {
		h.broadcast(map[string]any{"type": "ship", "ship": out})
	}
	return out
}

// shipNote is one line in the session's stream, for the person and, when
// tell, for the agent too (as a follow-up, so it reads it after its step).
func (s *Server) shipNote(id, text string, tell bool) {
	h := s.liveHub(id)
	if h == nil {
		return
	}
	h.broadcast(map[string]any{"type": "status", "text": text})
	if tell {
		if err := h.send(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": text, "streamingBehavior": "followUp"}}); err != nil {
			slog.Warn("ship: telling the agent", "session", id, "err", err)
		}
	}
}

func (s *Server) getShip(w http.ResponseWriter, r *http.Request, u store.User) {
	x, _, ok := s.session(w, r, u)
	if !ok {
		return
	}
	st, ok := s.shipOf(x.ID)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"state": ""})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// shipTarget is what a ship needs settled before it touches anything: the
// session's fix, its project's upstream, the head to ship, the install and
// the session's key there.
type shipTarget struct {
	x    store.Session
	p    store.Project
	fix  store.SessionFix
	head string
	inst ToftInstall
	key  *toftKey
}

// shipCheck answers whether the session may ship now, writing the refusal
// when it may not.
func (s *Server) shipCheck(w http.ResponseWriter, r *http.Request, u store.User, wantHead string) (shipTarget, bool) {
	var t shipTarget
	x, p, ok := s.session(w, r, u)
	if !ok {
		return t, false
	}
	t.x, t.p = x, p
	if x.UserID != u.ID {
		fail(w, http.StatusForbidden, "only the session’s person ships it: it pushes and deploys as them")
		return t, false
	}
	if x.Fix == nil {
		fail(w, http.StatusConflict, "this session wasn’t opened from a failure on Toft; Ship is for a fix")
		return t, false
	}
	t.fix = *x.Fix
	if x.State == store.SessionStopped || x.State == store.SessionFailed {
		fail(w, http.StatusConflict, "the session has ended")
		return t, false
	}
	if p.UpstreamURL == "" {
		fail(w, http.StatusConflict, "this project doesn’t follow a repository on a git host, so there is no branch to ship to")
		return t, false
	}
	if st, ok := s.shipOf(x.ID); ok && st.busy() {
		fail(w, http.StatusConflict, "a ship is already going")
		return t, false
	}
	ctx := r.Context()
	t.head = s.git.BranchHead(ctx, p.ID, x.Branch)
	if t.head == "" {
		fail(w, http.StatusConflict, "the session hasn’t pushed anything yet; commit and push its changes first")
		return t, false
	}
	if wantHead != "" && wantHead != t.head {
		failWith(w, http.StatusConflict, "the session’s branch has changed since you looked at it; look again before shipping", map[string]any{"head": t.head})
		return t, false
	}
	if deployed := s.git.BranchHead(ctx, p.ID, t.fix.Branch); deployed != "" && s.git.IsAncestor(ctx, p.ID, t.head, deployed) {
		fail(w, http.StatusConflict, "nothing to ship: "+t.fix.Branch+" already has everything on the session’s branch")
		return t, false
	}
	// What every agent on the project follows is not a fix: the project's
	// ordinary route (a pull request, or Merge where the project allows it).
	var extra []string
	if s.isPolicyProject(ctx, p.ID) {
		extra = []string{gitsvc.PolicyRoot}
	}
	changes, err := s.git.InstructionChangesWith(ctx, p.ID, t.fix.Branch, t.head, extra)
	if err != nil {
		internal(w, err)
		return t, false
	}
	if len(changes) > 0 {
		paths := make([]string, len(changes))
		for i, c := range changes {
			paths[i] = c.Path
		}
		failWith(w, http.StatusConflict, "this changes what every agent on the project follows ("+strings.Join(paths, ", ")+"), which Ship doesn’t take; ask the agent to leave them out, and change them through the project’s usual route",
			map[string]any{"instruction_changes": changes})
		return t, false
	}
	found := false
	for _, i := range s.toftInstalls(ctx) {
		if i.ID == t.fix.InstallID {
			t.inst, found = i, true
		}
	}
	if !found {
		fail(w, http.StatusConflict, "the Toft install this fix came from is no longer attached to Garth")
		return t, false
	}
	// Never a push with no way to deploy after it.
	k, why := s.toftKeyFor(ctx, x, t.inst)
	if k == nil {
		msg := "the session isn’t signed in to " + t.inst.Name + "; sign it in from its Toft tab, then ship"
		if why != "" {
			msg = "Garth couldn’t sign the session in to " + t.inst.Name + " (" + strings.TrimSuffix(why, ".") + "); sign it in from its Toft tab, then ship"
		}
		fail(w, http.StatusConflict, msg)
		return t, false
	}
	if !k.Expires.IsZero() && time.Until(k.Expires) < 10*time.Minute {
		fail(w, http.StatusConflict, "the session’s sign-in to "+t.inst.Name+" is about to expire; sign it in again from its Toft tab, then ship")
		return t, false
	}
	t.key = k
	// The app may have moved to another branch since the link was made.
	var app struct {
		App struct {
			Branch string `json:"branch"`
		} `json:"app"`
	}
	if _, _, err := toftDo(ctx, http.MethodGet, t.inst.URL, "/api/v1/apps/"+url.PathEscape(t.fix.AppID), k.Key, nil, &app); err != nil {
		fail(w, http.StatusBadGateway, "couldn’t read "+t.fix.App+" on "+t.inst.Name+": "+err.Error())
		return t, false
	}
	if app.App.Branch != "" && app.App.Branch != t.fix.Branch {
		fail(w, http.StatusConflict, t.fix.App+" now deploys from "+app.App.Branch+", not "+t.fix.Branch+"; open the fix again from its page on Toft")
		return t, false
	}
	return t, true
}

// shipSession is POST /api/sessions/{id}/ship.
func (s *Server) shipSession(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Head string `json:"head"`
	}
	if err := decodeOptional(r, &in); err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	t, ok := s.shipCheck(w, r, u, in.Head)
	if !ok {
		return
	}
	prior := s.servingDeployment(r.Context(), t.inst, t.key.Key, t.fix.AppID)
	st := s.setShip(t.x.ID, func(st *shipState) {
		*st = shipState{State: shipPushing, Commit: t.head, Branch: t.fix.Branch, App: t.fix.App, Prior: prior, StartedAt: time.Now()}
	})
	s.audit(r, u, "session.ship", t.p.Name, short(t.head)+" onto "+t.fix.Branch+" for "+t.fix.App)
	go s.ship(t, u)
	writeJSON(w, http.StatusAccepted, st)
}

// ship pushes, deploys, watches and reruns, reporting as it goes.
func (s *Server) ship(t shipTarget, u store.User) {
	ctx, cancel := context.WithTimeout(context.Background(), shipDeployWait+shipRunWait+10*time.Minute)
	defer cancel()
	id := t.x.ID
	failed := func(msg string) {
		s.setShip(id, func(st *shipState) { st.State, st.Message = shipFailed, msg })
		s.shipNote(id, msg, true)
	}

	upstream, rm, err := s.upstreamRemote(ctx, t.p, t.x.UserID)
	if err == nil {
		err = s.git.PushUpstreamTo(ctx, t.p.ID, upstream, t.head, t.fix.Branch, rm)
	}
	if err != nil {
		_ = s.store.Audit(ctx, u.Username, "session.ship_refused", t.p.Name, err.Error())
		if gitsvc.IsNonFastForward(err) {
			failed(fmt.Sprintf("Ship: %s moved since the session started, so the fix wasn’t pushed. Rebase the session’s branch onto the host’s %s, push, and ship again.", t.fix.Branch, t.fix.Branch))
		} else {
			failed(fmt.Sprintf("Ship: %s refused the push to %s, so nothing was deployed: %s", repoPath(t.p.UpstreamURL), t.fix.Branch, err))
		}
		return
	}
	s.setShip(id, func(st *shipState) { st.Pushed, st.State = true, shipDeploying })
	// Garth's copy follows the host, as after a session's own push.
	go s.syncFromUpstream(t.x, t.p, []pushRef{{name: "refs/heads/" + t.fix.Branch}})

	dep, err := s.shipDeploy(ctx, t)
	if err != nil {
		failed(fmt.Sprintf("Ship: the fix is on %s, but %s didn’t deploy it: %s. The next deploy from %s will take it.", t.fix.Branch, t.inst.Name, err, t.fix.Branch))
		return
	}
	s.setShip(id, func(st *shipState) { st.Deployment = dep })
	// Deployed through Garth: the app is linked to the project, as a
	// session's own deploy links it.
	go s.linkDeployed(t.x, t.inst, t.key.Key, t.fix.AppID, "")

	status, err := s.waitDeployment(ctx, t, dep)
	switch {
	case err != nil:
		failed(fmt.Sprintf("Ship: pushed %s to %s and started deployment %s, but couldn’t follow it: %s. Toft’s page for %s says how it ended.", short(t.head), t.fix.Branch, dep, err, t.fix.App))
		return
	case status != "success":
		failed(fmt.Sprintf("Ship: deployment %s of %s failed; the release that was serving still is. Read why with toft logs --app %s --deploy %s.", dep, t.fix.App, t.fix.App, dep))
		return
	}

	done := fmt.Sprintf("Shipped to %s at %s: deployment %s is live.", t.fix.App, short(t.head), dep)
	if t.fix.Kind == "run" {
		s.setShip(id, func(st *shipState) { st.State = shipRerunning })
		run, outcome, err := s.rerun(ctx, t)
		s.setShip(id, func(st *shipState) { st.Rerun, st.RerunStatus = run, outcome })
		switch {
		case err != nil:
			done += " Rerunning the failed run didn’t work: " + err.Error() + "."
		default:
			done += fmt.Sprintf(" The rerun of the failed run (%s) ended %s.", run, outcome)
		}
	}
	s.setShip(id, func(st *shipState) { st.State, st.Message = shipShipped, done })
	s.shipNote(id, done, true)
	_ = s.store.Audit(ctx, u.Username, "session.shipped", t.p.Name, done)
}

// shipDeploy starts the git deploy of the app — Toft clones the branch's
// tip — and returns the deployment taking it. A 409 deploy_queued is
// auto-deploy having seen the push first: that deployment takes it.
func (s *Server) shipDeploy(ctx context.Context, t shipTarget) (string, error) {
	var dep struct {
		ID string `json:"id"`
	}
	code, errCode, err := toftDo(ctx, http.MethodPost, t.inst.URL, "/api/v1/apps/"+url.PathEscape(t.fix.AppID)+"/deploy", t.key.Key, nil, &dep)
	if err == nil && dep.ID != "" {
		return dep.ID, nil
	}
	if code == http.StatusConflict && errCode == "deploy_queued" {
		if id := s.newestOpenDeployment(ctx, t); id != "" {
			return id, nil
		}
	}
	if err == nil {
		err = errors.New("its answer named no deployment")
	}
	return "", err
}

type toftDeployment struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Serving bool   `json:"serving"`
	Current bool   `json:"current"`
}

func (s *Server) deployments(ctx context.Context, inst ToftInstall, key, appID string) ([]toftDeployment, error) {
	var out []toftDeployment
	_, _, err := toftDo(ctx, http.MethodGet, inst.URL, "/api/v1/apps/"+url.PathEscape(appID)+"/deployments", key, nil, &out)
	return out, err
}

// servingDeployment is the deployment serving the app now, or "".
func (s *Server) servingDeployment(ctx context.Context, inst ToftInstall, key, appID string) string {
	ds, err := s.deployments(ctx, inst, key, appID)
	if err != nil {
		return ""
	}
	for _, d := range ds {
		if d.Serving {
			return d.ID
		}
	}
	for _, d := range ds {
		if d.Current {
			return d.ID
		}
	}
	return ""
}

// newestOpenDeployment is the newest pending or building deployment (Toft
// lists newest first).
func (s *Server) newestOpenDeployment(ctx context.Context, t shipTarget) string {
	ds, err := s.deployments(ctx, t.inst, t.key.Key, t.fix.AppID)
	if err != nil {
		return ""
	}
	for _, d := range ds {
		if d.Status == "pending" || d.Status == "building" {
			return d.ID
		}
	}
	return ""
}

// waitDeployment waits for a deployment to end and returns how: success or
// failed.
func (s *Server) waitDeployment(ctx context.Context, t shipTarget, dep string) (string, error) {
	deadline := time.Now().Add(shipDeployWait)
	misses := 0
	for time.Now().Before(deadline) {
		var d toftDeployment
		_, _, err := toftDo(ctx, http.MethodGet, t.inst.URL, "/api/v1/apps/"+url.PathEscape(t.fix.AppID)+"/deployments/"+url.PathEscape(dep), t.key.Key, nil, &d)
		switch {
		case err != nil:
			if misses++; misses > 5 {
				return "", err
			}
		case d.Status == "success" || d.Status == "failed":
			return d.Status, nil
		default:
			misses = 0
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(shipPoll):
		}
	}
	return "", errors.New("it was still going after " + shipDeployWait.String())
}

// rerun reruns the failed run the fix was for and waits for the rerun to end.
func (s *Server) rerun(ctx context.Context, t shipTarget) (string, string, error) {
	base := "/api/v1/apps/" + url.PathEscape(t.fix.AppID) + "/job-runs/"
	var run struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if _, _, err := toftDo(ctx, http.MethodPost, t.inst.URL, base+url.PathEscape(t.fix.ID)+"/rerun", t.key.Key, nil, &run); err != nil {
		return "", "", err
	}
	deadline := time.Now().Add(shipRunWait)
	for time.Now().Before(deadline) {
		switch run.Status {
		case "succeeded", "failed", "cancelled", "timed_out", "out_of_memory", "skipped":
			return run.ID, run.Status, nil
		}
		select {
		case <-ctx.Done():
			return run.ID, "", ctx.Err()
		case <-time.After(shipPoll):
		}
		if _, _, err := toftDo(ctx, http.MethodGet, t.inst.URL, base+url.PathEscape(run.ID), t.key.Key, nil, &run); err != nil {
			return run.ID, "", err
		}
	}
	return run.ID, "", errors.New("it was still going after " + shipRunWait.String())
}

// rollbackShip is POST /api/sessions/{id}/ship/rollback: the live app goes
// back to the deployment that was serving before the ship. Git is not
// touched, so the fix is still on the branch.
func (s *Server) rollbackShip(w http.ResponseWriter, r *http.Request, u store.User) {
	x, p, ok := s.session(w, r, u)
	if !ok {
		return
	}
	if x.UserID != u.ID {
		fail(w, http.StatusForbidden, "only the session’s person rolls back its ship")
		return
	}
	st, ok := s.shipOf(x.ID)
	if !ok || x.Fix == nil || st.State != shipShipped || st.Deployment == "" {
		fail(w, http.StatusConflict, "there is no ship to roll back: Roll back follows a ship that deployed")
		return
	}
	if st.Prior == "" {
		fail(w, http.StatusConflict, "nothing was serving before the ship, so there is nothing to go back to")
		return
	}
	var inst ToftInstall
	for _, i := range s.toftInstalls(r.Context()) {
		if i.ID == x.Fix.InstallID {
			inst = i
		}
	}
	k, _ := s.toftKeyFor(r.Context(), x, inst)
	if inst.ID == "" || k == nil {
		fail(w, http.StatusConflict, "the session isn’t signed in to Toft; sign it in from its Toft tab, then roll back")
		return
	}
	var row struct {
		ID      string `json:"id"`
		Rebuild bool   `json:"rebuild"`
	}
	path := "/api/v1/apps/" + url.PathEscape(x.Fix.AppID) + "/deployments/" + url.PathEscape(st.Prior) + "/rollback"
	if _, _, err := toftDo(r.Context(), http.MethodPost, inst.URL, path, k.Key, nil, &row); err != nil {
		fail(w, http.StatusBadGateway, inst.Name+" refused the rollback: "+err.Error())
		return
	}
	out := s.setShip(x.ID, func(st *shipState) { st.State, st.Message, st.FinishedAt = shipRollingBack, "", nil })
	s.audit(r, u, "session.ship_rollback", p.Name, x.Fix.App+" back to "+st.Prior)
	t := shipTarget{x: x, p: p, fix: *x.Fix, inst: inst, key: k}
	go s.watchRollback(t, st.Prior, row.ID, row.Rebuild)
	writeJSON(w, http.StatusAccepted, out)
}

// watchRollback waits for the prior deployment (or, for a rollback that
// rebuilds, the new row) to be the one serving.
func (s *Server) watchRollback(t shipTarget, prior, row string, rebuild bool) {
	ctx, cancel := context.WithTimeout(context.Background(), shipDeployWait)
	defer cancel()
	want := prior
	if rebuild && row != "" {
		want = row
	}
	for ctx.Err() == nil {
		ds, err := s.deployments(ctx, t.inst, t.key.Key, t.fix.AppID)
		if err == nil {
			for _, d := range ds {
				if d.ID == row && d.Status == "failed" {
					msg := "The rollback of " + t.fix.App + " failed; the fixed release is still serving."
					s.setShip(t.x.ID, func(st *shipState) { st.State, st.Message = shipShipped, msg })
					s.shipNote(t.x.ID, msg, false)
					return
				}
				if d.ID == want && d.Serving {
					msg := fmt.Sprintf("Rolled %s back to deployment %s. The fix is still on %s, so the next deploy from it brings the fix back; ask the agent to revert it and ship again to take it out.", t.fix.App, prior, t.fix.Branch)
					s.setShip(t.x.ID, func(st *shipState) { st.State, st.Message = shipRolledBack, msg })
					s.shipNote(t.x.ID, msg, true)
					return
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(shipPoll):
		}
	}
	s.setShip(t.x.ID, func(st *shipState) {
		st.State, st.Message = shipShipped, "Couldn’t tell whether the rollback finished; Toft’s page for "+t.fix.App+" says what is serving."
	})
}

// toftDo is toftCall for Ship: it marks the request as Garth's, as the
// session proxy does (X-Garth-Deploy, which links the app to Garth), and
// returns Toft's error code beside its message.
func toftDo(ctx context.Context, method, base, path, key string, in, out any) (int, string, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "garth")
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set(garthDeployHeader, "1")
	resp, err := toftClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return resp.StatusCode, e.Code, errors.New(e.Error)
	}
	if out != nil && len(raw) > 0 {
		return resp.StatusCode, "", json.Unmarshal(raw, out)
	}
	return resp.StatusCode, "", nil
}
