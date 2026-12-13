package server

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// Fix with Garth. A failed deployment, a failed job run or an open failure on
// a Toft app's page links here with the failure's id and the branch the app
// deploys from (Toft's garthFixLink). The landing names the failure and, on
// the person's click, starts a session from that branch — fetched from the
// host first — with the failure as the agent's first message. Ship (ship.go)
// then pushes the session's work onto the branch and redeploys the app.
//
// The link carries ids, never the failure's text: the agent reads the log
// itself, with the session's key.

// fixParam is the link's fix: which failure, by kind and id.
var fixParam = regexp.MustCompile(`^(deploy|run|event):([A-Za-z0-9_-]{1,64})$`)

// parseFix splits a link's fix into kind and id; ok is false for anything
// else, including an empty one.
func parseFix(raw string) (kind, id string, ok bool) {
	m := fixParam.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// fixRequest is what the landing posts to start a session for a fix: the
// failure, the app and the install it is on, and the branch.
type fixRequest struct {
	Fix       string `json:"fix"`
	Branch    string `json:"branch"`
	InstallID string `json:"install_id"`
	App       string `json:"app"`
	AppID     string `json:"app_id"`
}

// sessionFix checks a fix request and returns the session's record of it, or
// why it is refused.
func (s *Server) sessionFix(ctx context.Context, in fixRequest) (store.SessionFix, string) {
	kind, id, ok := parseFix(in.Fix)
	if !ok {
		return store.SessionFix{}, "the link doesn’t name a failure Garth can open"
	}
	if !gitsvc.ValidRef(in.Branch) {
		return store.SessionFix{}, "the link doesn’t name the branch the app deploys from"
	}
	app := strings.ToLower(strings.TrimSpace(in.App))
	if !toftSlug.MatchString(app) || !toftAppID.MatchString(in.AppID) {
		return store.SessionFix{}, "the link doesn’t name a Toft app"
	}
	for _, t := range s.toftInstalls(ctx) {
		if t.ID == in.InstallID {
			return store.SessionFix{Kind: kind, ID: id, InstallID: t.ID, InstallName: t.Name, App: app, AppID: in.AppID, Branch: in.Branch}, ""
		}
	}
	return store.SessionFix{}, "this link came from a Toft install Garth doesn’t know; an administrator adds it in Admin → Toft installs"
}

// upstreamRemote is the project's upstream as https and how to reach it as
// the person: their connection to its git host, if they have one.
func (s *Server) upstreamRemote(ctx context.Context, p store.Project, userID int64) (string, gitsvc.Remote, error) {
	upstream, ok := s.httpsUpstream(ctx, p.UpstreamURL)
	if !ok {
		return "", gitsvc.Remote{}, fmt.Errorf("Garth can’t reach %s over https", repoPath(p.UpstreamURL))
	}
	user, tok := "", ""
	if gh, ok := s.gitHostFor(ctx, p.UpstreamURL); ok {
		if _, t, err := s.tokenFor(ctx, userID, gh); err == nil {
			tok = t
			user, _, _ = s.GitToken(ctx, userID, hostOf(gh.BaseURL))
		}
	}
	rm, err := s.remote(user, tok)
	return upstream, rm, err
}

// fetchDeployBranch brings the host's branch into Garth's copy, as the
// person, so a session starts from what the app deploys rather than from
// whatever Garth last saw. The default branch follows the host outright, as
// after any push (syncFromUpstream); another branch only fast-forwards, so
// commits Garth has on it that the host refused are not dropped — that
// refusal is the answer then.
func (s *Server) fetchDeployBranch(ctx context.Context, p store.Project, userID int64, branch string) error {
	upstream, rm, err := s.upstreamRemote(ctx, p, userID)
	if err != nil {
		return err
	}
	spec := "refs/heads/" + branch + ":refs/heads/" + branch
	if branch == p.DefaultBranch {
		spec = "+" + spec
	}
	if err := s.git.FetchUpstream(ctx, p.ID, upstream, []string{spec}, rm); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "non-fast-forward") || strings.Contains(msg, "rejected") {
			return fmt.Errorf("Garth’s copy of %s has commits %s doesn’t, so a session can’t start from the host’s %s; push them there or delete the branch here first", branch, repoPath(p.UpstreamURL), branch)
		}
		if strings.Contains(msg, "couldn't find remote ref") || strings.Contains(msg, "couldn’t find remote ref") {
			return fmt.Errorf("%s has no branch %s", repoPath(p.UpstreamURL), branch)
		}
		return fmt.Errorf("couldn’t read %s from %s: %s", branch, repoPath(p.UpstreamURL), msg)
	}
	return nil
}

// fixWhat is the failure in words, for the landing and the first message.
func fixWhat(f store.SessionFix) string {
	switch f.Kind {
	case "deploy":
		return "a failed deployment (" + f.ID + ")"
	case "run":
		return "a failed job run (" + f.ID + ")"
	default:
		return "a failure Toft recorded (event " + f.ID + ")"
	}
}

// fixMessage is the agent's first message for a fix: which failure, where,
// and how to read it — ids and commands, never the log itself, which the
// agent fetches with the session's key.
func fixMessage(f store.SessionFix, sessionBranch string) string {
	app := "--app " + f.App
	var reads []string
	switch f.Kind {
	case "deploy":
		reads = []string{
			"toft logs " + app + " --deploy " + f.ID + "   (the build's log)",
			"toft events " + app + " --kind deploy_failed",
		}
	case "run":
		reads = []string{
			"toft job runs " + f.ID + " " + app + "   (the run, and what to try next)",
			"toft job logs " + f.ID + " " + app + "   (what it printed)",
		}
	default:
		reads = []string{
			"toft events " + app + " --json   (find id " + f.ID + "; its kind, summary and detail)",
			"If it names a deployment_id: toft logs " + app + " --deploy <deployment_id>",
			"If it is a job_run_failed: toft job runs " + app + " for the job's recent runs, then toft job logs <runID>",
			"Otherwise: toft logs " + app + " --since <a few minutes before it occurred>",
		}
	}
	install := f.InstallName
	if install == "" {
		install = "Toft"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Fix with Garth: %s of the app %s on %s.\n\n", fixWhat(f), f.App, install)
	fmt.Fprintf(&b, "The app deploys from the branch %s, and this session (%s) started from its head.\n\n", f.Branch, sessionBranch)
	b.WriteString("Start by reading the failure with toft:\n")
	for _, r := range reads {
		b.WriteString("  " + r + "\n")
	}
	b.WriteString("\nThen find the cause, fix it in the code, and commit and push the fix to this session's branch. ")
	fmt.Fprintf(&b, "Don't deploy it yourself: when it is ready the person presses Ship, which pushes it onto %s and redeploys %s. ", f.Branch, f.App)
	b.WriteString("If the cause isn't in the code — a setting, a credential, a limit — say so rather than changing code. ")
	b.WriteString("Leave AGENTS.md, memory/ and .pi/ alone: Ship refuses a change to them.")
	return b.String()
}

// promptFix tells the agent about the session's fix, once: on the pod's
// Ready, or at once when a fix reaches a session that is already running.
func (s *Server) promptFix(h *hub) {
	ctx := context.Background()
	x, err := s.store.Session(ctx, h.id)
	if err != nil || x.Fix == nil || x.FixPrompted {
		return
	}
	claimed, err := s.store.ClaimFixPrompt(ctx, x.ID)
	if err != nil || !claimed {
		return
	}
	msg := fixMessage(*x.Fix, x.Branch)
	if err := h.send(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": msg, "streamingBehavior": "followUp"}}); err != nil {
		// Not told: the next Ready tries again.
		slog.Warn("fix: telling the agent", "session", x.ID, "err", err)
		_ = s.store.SetSessionFix(ctx, x.ID, *x.Fix)
	}
}

// hubReady says whether the session's pod has said it is ready.
func (h *hub) isReady() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.readyMsg != nil && !h.closed
}

// useToftInstall points the session's toft at the install a fix came from.
func (s *Server) useToftInstall(sessionID, installID string) {
	s.toftMu.Lock()
	s.toftOf(sessionID).install = installID
	s.toftMu.Unlock()
}
