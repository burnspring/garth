package server

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

func startedSession(t *testing.T) (*harness, *fakeShim, *client, string, store.Session) {
	t.Helper()
	shim := &fakeShim{}
	port := shim.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	dana := h.as("dana")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "alice", "role": "editor"}}, nil)
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	return h, shim, dana, pid, x
}

// B08, B09: a browser joining a long session gets the newest messages, and
// the Ready line even after it rolled out of history.
func TestHubJoinLongHistory(t *testing.T) {
	h, _, dana, _, x := startedSession(t)
	first := dana.socket(t, x.ID)
	until(t, first, isReady)
	first.Close()
	hb := h.srv.liveHub(x.ID)
	n := historyMax + 100
	for i := 0; i < n; i++ {
		hb.fromPod([]byte(fmt.Sprintf(`{"type":"status","text":"msg %d"}`, i)))
	}
	ws := dana.socket(t, x.ID)
	until(t, ws, isReady)
	last := fmt.Sprintf("msg %d", n-1)
	until(t, ws, func(m map[string]any) bool { return m["text"] == last })
}

// B25, B29, B40: a terminal's output goes to its browser alone and isn't
// kept; it closes when that browser leaves; a guest's refused ask is answered.
func TestHubTerminalsAreTheirBrowsers(t *testing.T) {
	h, shim, dana, _, x := startedSession(t)
	alice := h.as("alice")
	dana.must(200, "PUT", "/api/sessions/"+x.ID+"/guests", []map[string]string{{"username": "alice", "access": "watch"}}, nil)
	owner := dana.socket(t, x.ID)
	until(t, owner, isReady)
	guest := alice.socket(t, x.ID)
	until(t, guest, isReady)

	owner.WriteJSON(map[string]any{"type": "term", "op": "open", "id": "t1", "cols": 80, "rows": 24})
	deadline := time.Now().Add(3 * time.Second)
	for shim.received("term") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	hb := h.srv.liveHub(x.ID)
	hb.fromPod([]byte(`{"type":"term_out","id":"t1","data":"secret"}`))
	hb.fromPod([]byte(`{"type":"status","text":"after"}`))
	until(t, owner, func(m map[string]any) bool { return m["type"] == "term_out" && m["data"] == "secret" })
	until(t, guest, func(m map[string]any) bool {
		if m["type"] == "term_out" {
			t.Fatal("a guest got the owner's terminal output")
		}
		return m["text"] == "after"
	})
	hb.mu.Lock()
	for _, m := range hb.history {
		if strings.Contains(string(m), "term_out") {
			t.Error("terminal output kept in history")
		}
	}
	hb.mu.Unlock()

	// A watching guest's push is answered, not dropped.
	guest.WriteJSON(map[string]any{"type": "git", "op": "commit_push", "message": "x"})
	r := until(t, guest, func(m map[string]any) bool { return m["type"] == "git_result" })
	if r["op"] != "commit_push" || r["error"] == "" {
		t.Fatalf("refusal = %v", r)
	}

	owner.Close()
	deadline = time.Now().Add(3 * time.Second)
	for shim.received("term") < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	shim.mu.Lock()
	defer shim.mu.Unlock()
	last := shim.got[len(shim.got)-1]
	if last["type"] != "term" || last["op"] != "close" || last["id"] != "t1" {
		t.Fatalf("the terminal wasn't closed when its browser left: %v", last)
	}
}

// B14: signing out other sign-ins drops their open session sockets.
func TestHubSignOutOthersDropsSockets(t *testing.T) {
	h, _, dana, _, x := startedSession(t)
	thief := h.as("dana")
	ws := thief.socket(t, x.ID)
	until(t, ws, isReady)
	dana.must(200, "DELETE", "/api/me/sign-ins", nil, nil)
	until(t, ws, func(m map[string]any) bool { return m["type"] == "error" })
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			break
		}
	}
	if hb := h.srv.liveHub(x.ID); hb != nil && len(hb.online()) != 0 {
		t.Fatal("the revoked sign-in is still in the session")
	}
}

// B39: an administrator outside the project can see (and pause) a session.
func TestAdminSeesSessionOutsideProject(t *testing.T) {
	h, _, _, _, x := startedSession(t)
	h.as("root").must(200, "GET", "/api/sessions/"+x.ID, nil, nil)
}

// B26: invalid UTF-8 never goes on to the shim.
func TestParseBrowserRefusesBadUTF8(t *testing.T) {
	if _, ok := parseBrowser([]byte("{\"type\":\"pi\",\"cmd\":{\"type\":\"prompt\",\"message\":\"\xff\"}}")); ok {
		t.Fatal("invalid UTF-8 accepted")
	}
	if _, ok := parseBrowser([]byte("null")); ok {
		t.Fatal("null accepted")
	}
}

// B31: two branches that each make a valid baseline can merge into one that
// isn't; the merge is checked as it would land.
func TestOrgPolicyChecksTheMergeResult(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	pol := root.project("Org policy")
	root.must(200, "PUT", "/api/admin/org-policy", map[string]string{"project_id": pol}, nil)
	files := func(prefix string) map[string]string {
		m := map[string]string{}
		for i := 0; i < gitsvc.MaxPolicyFiles/2+10; i++ {
			m[fmt.Sprintf("policy/base/prompts/%s%d.md", prefix, i)] = "Do it.\n"
		}
		return m
	}
	var x, y store.Session
	root.must(201, "POST", "/api/projects/"+pol+"/sessions", nil, &x)
	h.pushBranch(pol, x.Branch, files("a"))
	root.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	root.must(201, "POST", "/api/projects/"+pol+"/sessions", nil, &y)
	h.pushBranch(pol, y.Branch, files("b"))
	root.must(200, "POST", "/api/sessions/"+y.ID+"/merge", map[string]any{"confirm_instructions": true, "head": h.git.BranchHead(t.Context(), pol, y.Branch)}, nil)
	code, body := root.do("POST", "/api/sessions/"+x.ID+"/merge", map[string]any{"confirm_instructions": true, "head": h.git.BranchHead(t.Context(), pol, x.Branch)}, nil)
	if code != 422 || !strings.Contains(body, "at most") {
		t.Fatalf("merge into a broken baseline = %d %s", code, body)
	}
}

// B23, B24: a resume that can't get a pod leaves the session paused, and a
// paused session past the age limit isn't resumed only to be stopped.
func TestResumeFailureAndAge(t *testing.T) {
	h, _, dana, pid, x := startedSession(t)
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/pause?force=1", nil, nil)
	h.sb.mu.Lock()
	h.sb.fail = errors.New("no capacity")
	h.sb.mu.Unlock()
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/resume", nil, nil)
	dana.waitState(x.ID, "paused")
	h.sb.mu.Lock()
	h.sb.fail = nil
	h.sb.mu.Unlock()

	old := time.Now().Add(-48 * time.Hour).Unix()
	h.st.DB().Exec(`UPDATE sessions SET created_at = ? WHERE id = ?`, old, x.ID)
	// Past the limit it can't resume; it ends instead of standing in the
	// way of the next session, which starts in its place.
	dana.must(409, "POST", "/api/sessions/"+x.ID+"/resume", nil, nil)
	if cur, _ := h.st.Session(t.Context(), x.ID); cur.State != "stopped" {
		t.Fatalf("state = %s", cur.State)
	}
	var next store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &next)
	if next.ID == x.ID || next.State == "paused" {
		t.Fatalf("got %s (%s), want a new session", next.ID, next.State)
	}
}

// A paused session past the age limit ends when its person opens the
// project, and the reaper ends one nobody opens.
func TestTooOldPausedSessionEnds(t *testing.T) {
	h, _, dana, pid, x := startedSession(t)
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/pause?force=1", nil, nil)
	old := time.Now().Add(-48 * time.Hour).Unix()
	h.st.DB().Exec(`UPDATE sessions SET created_at = ? WHERE id = ?`, old, x.ID)
	var next store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &next)
	if next.ID == x.ID {
		t.Fatal("opening the project gave back the session that's too old")
	}
	if cur, _ := h.st.Session(t.Context(), x.ID); cur.State != "stopped" {
		t.Fatalf("old session state = %s", cur.State)
	}

	dana.waitState(next.ID, "running")
	dana.must(200, "POST", "/api/sessions/"+next.ID+"/pause?force=1", nil, nil)
	h.st.DB().Exec(`UPDATE sessions SET created_at = ? WHERE id = ?`, old, next.ID)
	h.srv.reap(t.Context())
	if cur, _ := h.st.Session(t.Context(), next.ID); cur.State != "stopped" {
		t.Fatalf("the reaper left it %s", cur.State)
	}
}

// A running session that reaches the age limit saves its work, as a pause
// does, before it ends.
func TestTooOldRunningSessionSavesThenEnds(t *testing.T) {
	h, shim, dana, _, x := startedSession(t)
	old := time.Now().Add(-48 * time.Hour).Unix()
	h.st.DB().Exec(`UPDATE sessions SET created_at = ? WHERE id = ?`, old, x.ID)
	h.srv.reap(t.Context())
	dana.waitState(x.ID, "stopped")
	shim.mu.Lock()
	n := shim.snapshots
	shim.mu.Unlock()
	if n == 0 {
		t.Error("ended without asking the pod to save its work")
	}
}

// The Sessions page: a person's sessions that are going, then the ended ones.
func TestMySessions(t *testing.T) {
	_, _, dana, _, x := startedSession(t)
	type rows struct {
		Active []sessionRow `json:"active"`
		Ended  []sessionRow `json:"ended"`
	}
	var got rows
	dana.must(200, "GET", "/api/me/sessions", nil, &got)
	if len(got.Active) != 1 || got.Active[0].SessionID != x.ID || got.Active[0].Branch != x.Branch || len(got.Ended) != 0 {
		t.Fatalf("while running: %+v", got)
	}
	dana.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	got = rows{}
	dana.must(200, "GET", "/api/me/sessions", nil, &got)
	if len(got.Active) != 0 || len(got.Ended) != 1 || got.Ended[0].State != "stopped" {
		t.Fatalf("after ending: %+v", got)
	}
}

// Deleting a session: only an ended one, by those who may end it; its
// record and transcript go, its usage stays, its branch only when asked.
func TestDeleteSession(t *testing.T) {
	h, _, dana, _, x := startedSession(t)
	alice := h.as("alice") // an editor on the project, not the session's person
	dana.must(409, "POST", "/api/sessions/"+x.ID+"/delete", nil, nil)
	dana.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	alice.must(403, "POST", "/api/sessions/"+x.ID+"/delete", nil, nil)
	h.st.DB().Exec(`INSERT INTO usage (at, day, session_id, user_id, project_id, model, cost) SELECT 1, '2026-11-11', id, user_id, project_id, 'm-default', 1.5 FROM sessions WHERE id = ?`, x.ID)

	dana.must(204, "POST", "/api/sessions/"+x.ID+"/delete", nil, nil)
	if _, err := h.st.Session(t.Context(), x.ID); err == nil {
		t.Fatal("the session is still there")
	}
	var n int
	h.st.DB().QueryRow(`SELECT count(*) FROM usage WHERE session_id = ?`, x.ID).Scan(&n)
	if n != 1 {
		t.Errorf("usage rows = %d, want the one kept", n)
	}
	dana.must(404, "POST", "/api/sessions/"+x.ID+"/delete", nil, nil)
}

// With ?branch=1 the session's branches go too; without, they stay.
func TestDeleteSessionBranch(t *testing.T) {
	h, _, dana, pid, x := startedSession(t)
	p, _ := h.st.Project(t.Context(), pid)
	head := h.git.BranchHead(t.Context(), pid, p.DefaultBranch)
	repo := filepath.Join(h.srv.cfg.DataDir, "repos", pid+".git")
	for _, b := range []string{x.Branch, x.Branch + "-unpushed"} {
		if out, err := exec.Command("git", "-C", repo, "update-ref", "refs/heads/"+b, head).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	dana.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	dana.must(204, "POST", "/api/sessions/"+x.ID+"/delete?branch=1", nil, nil)
	for _, b := range []string{x.Branch, x.Branch + "-unpushed"} {
		if h.git.BranchHead(t.Context(), pid, b) != "" {
			t.Errorf("%s survived", b)
		}
	}
	if h.git.BranchHead(t.Context(), pid, p.DefaultBranch) == "" {
		t.Error("the default branch went too")
	}
}

// A Toft sign-in after the agent's toft was refused tells the agent to carry
// on, once; one with no refusal before it says nothing.
func TestToftSignInResumesTheAgent(t *testing.T) {
	h, shim, dana, _, x := startedSession(t)
	until(t, dana.socket(t, x.ID), isReady)
	hb := h.srv.liveHub(x.ID)
	before := shim.received("pi")
	h.srv.resumeAfterToftSignIn(hb, "trytoft.dev", "dana@corp.example")
	hb.mu.Lock()
	hb.toftRefused = time.Now()
	hb.mu.Unlock()
	h.srv.resumeAfterToftSignIn(hb, "trytoft.dev", "dana@corp.example")
	h.srv.resumeAfterToftSignIn(hb, "trytoft.dev", "dana@corp.example")
	deadline := time.Now().Add(2 * time.Second)
	for shim.received("pi") < before+1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := shim.received("pi") - before; got != 1 {
		t.Fatalf("prompts to the agent = %d, want 1", got)
	}
}
