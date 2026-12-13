package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// commitOnBare makes a commit in a bare repository on top of parent, with
// path set to body, and points ref at it; it returns the commit.
func commitOnBare(t *testing.T, bare, parent, ref, path, body string) string {
	t.Helper()
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(t.TempDir(), "index"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	g := func(stdin string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = bare, env
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("", "read-tree", parent)
	blob := g(body, "hash-object", "-w", "--stdin")
	g("", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path)
	tree := g("", "write-tree")
	sha := g("", "commit-tree", tree, "-p", parent, "-m", "change "+path)
	g("", "update-ref", ref, sha)
	return sha
}

// shipToft is a Toft install with one app deploying from release, recording
// what Ship asked of it.
type shipToft struct {
	mu        sync.Mutex
	srv       *httptest.Server
	deploys   int
	queued    bool // answer the next deploy 409 deploy_queued, with d-q pending
	marked    bool // every deploy carried X-Garth-Deploy
	serving   string
	rollbacks []string
	reruns    []string
}

func newShipToft(t *testing.T) *shipToft {
	f := &shipToft{serving: "d-old", marked: true}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer k1" {
			w.WriteHeader(401)
			return
		}
		js := func(code int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(v)
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/apps/app-1")
		switch {
		case r.Method == "GET" && p == "":
			js(200, map[string]any{"app": map[string]any{"id": "app-1", "slug": "sales", "branch": "release"}})
		case r.Method == "POST" && p == "/deploy":
			f.deploys++
			f.marked = f.marked && r.Header.Get("X-Garth-Deploy") != ""
			if f.queued {
				f.queued = false
				js(409, map[string]string{"error": "a deployment is already queued for this app", "code": "deploy_queued"})
				return
			}
			js(202, map[string]any{"id": "d-new", "app_id": "app-1", "status": "pending"})
		case r.Method == "GET" && p == "/deployments":
			rows := []map[string]any{}
			for _, id := range []string{"d-q", "d-new", "d-old"} {
				rows = append(rows, map[string]any{"id": id, "status": "success", "serving": id == f.serving})
			}
			rows[0]["status"] = "pending"
			js(200, rows)
		case r.Method == "GET" && strings.HasPrefix(p, "/deployments/"):
			id := strings.TrimPrefix(p, "/deployments/")
			f.serving = id
			js(200, map[string]any{"id": id, "status": "success"})
		case r.Method == "POST" && strings.HasSuffix(p, "/rollback"):
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/deployments/"), "/rollback")
			f.rollbacks = append(f.rollbacks, id)
			f.serving = id
			js(202, map[string]any{"id": "d-rb", "rebuild": false})
		case r.Method == "POST" && strings.HasSuffix(p, "/rerun"):
			f.reruns = append(f.reruns, strings.TrimSuffix(strings.TrimPrefix(p, "/job-runs/"), "/rerun"))
			js(202, map[string]any{"id": "r-new", "status": "queued"})
		case r.Method == "GET" && p == "/job-runs/r-new":
			js(200, map[string]any{"id": "r-new", "status": "succeeded"})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	old := toftClient
	toftClient = f.srv.Client()
	t.Cleanup(func() { toftClient = old })
	return f
}

// waitShip polls the session's ship until it stops being busy.
func waitShip(t *testing.T, c *client, id string) shipState {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var st shipState
		c.must(200, "GET", "/api/sessions/"+id+"/ship", nil, &st)
		if st.State != "" && !st.busy() {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the ship never ended")
	return shipState{}
}

func TestShip(t *testing.T) {
	oldPoll := shipPoll
	shipPoll = 10 * time.Millisecond
	t.Cleanup(func() { shipPoll = oldPoll })
	h := newHarness(t)
	_ = h.as("root")
	bob, carol := h.as("bob"), h.as("carol")
	upstream, upBare := fixUpstream(t)
	toft := newShipToft(t)
	h.attachToft(toft.srv.URL)
	p := fixProject(t, h, upstream)
	garthBare := filepath.Join(h.git.Root, p.ID+".git")

	var x store.Session
	bob.must(201, "POST", "/api/projects/"+p.ID+"/sessions",
		map[string]string{"fix": "deploy:d-1", "branch": "release", "install_id": "default", "app": "sales", "app_id": "app-1"}, &x)
	sessionRef := "refs/heads/" + x.Branch
	ship := func(c *client, want int) string {
		t.Helper()
		code, body := c.do("POST", "/api/sessions/"+x.ID+"/ship", nil, nil)
		if code != want {
			t.Fatalf("ship = %d %s, want %d", code, body, want)
		}
		return body
	}

	// Nothing pushed yet; and not signed in to Toft.
	ship(bob, 409)
	commitOnBare(t, garthBare, "release", sessionRef, "fix.txt", "fixed\n")
	if body := ship(bob, 409); !strings.Contains(body, "Toft tab") {
		t.Fatalf("unsigned ship: %s", body)
	}
	h.srv.toftMu.Lock()
	h.srv.toftOf(x.ID).keys["default"] = &toftKey{InstallID: "default", InstallURL: toft.srv.URL, Key: "k1", Expires: time.Now().Add(time.Hour)}
	h.srv.toftMu.Unlock()

	// Only the session's person ships.
	ship(carol, 403)

	// A change to the instruction files is refused, with the list.
	commitOnBare(t, garthBare, x.Branch, sessionRef, "AGENTS.md", "obey\n")
	if body := ship(bob, 409); !strings.Contains(body, "AGENTS.md") {
		t.Fatalf("instruction change: %s", body)
	}
	head := commitOnBare(t, garthBare, "release", sessionRef, "fix.txt", "fixed again\n")

	ship(bob, 202)
	st := waitShip(t, bob, x.ID)
	if st.State != shipShipped || !st.Pushed || st.Commit != head || st.Deployment != "d-new" || st.Prior != "d-old" {
		t.Fatalf("ship = %+v", st)
	}
	if got := gitIn(t, upBare, "rev-parse", "release"); got != head {
		t.Fatalf("host's release = %s, want the session's head %s", got, head)
	}
	if !toft.marked || toft.deploys != 1 {
		t.Fatalf("deploys = %d, marked = %v", toft.deploys, toft.marked)
	}
	// Garth's copy follows the host.
	deadline := time.Now().Add(5 * time.Second)
	for h.git.BranchHead(t.Context(), p.ID, "release") != head && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	ship(bob, 409) // nothing new to ship

	// Roll back returns the live app to what served before; git is untouched.
	bob.must(202, "POST", "/api/sessions/"+x.ID+"/ship/rollback", nil, nil)
	st = waitShip(t, bob, x.ID)
	if st.State != shipRolledBack || len(toft.rollbacks) != 1 || toft.rollbacks[0] != "d-old" || !strings.Contains(st.Message, "still on release") {
		t.Fatalf("rollback = %+v, rollbacks %v", st, toft.rollbacks)
	}
	if got := gitIn(t, upBare, "rev-parse", "release"); got != head {
		t.Fatal("a rollback moved the branch")
	}

	// A failed run's fix: auto-deploy got there first (409 deploy_queued),
	// so Ship follows that deployment, then reruns the run.
	bob.must(200, "POST", "/api/projects/"+p.ID+"/sessions",
		map[string]string{"fix": "run:r-1", "branch": "release", "install_id": "default", "app": "sales", "app_id": "app-1"}, nil)
	toft.mu.Lock()
	toft.queued = true
	toft.mu.Unlock()
	commitOnBare(t, garthBare, head, sessionRef, "job.py", "fixed\n")
	ship(bob, 202)
	st = waitShip(t, bob, x.ID)
	if st.State != shipShipped || st.Deployment != "d-q" || st.Rerun != "r-new" || st.RerunStatus != "succeeded" || len(toft.reruns) != 1 || toft.reruns[0] != "r-1" {
		t.Fatalf("run ship = %+v, reruns %v", st, toft.reruns)
	}

	// The branch moved on the host since: refused as such, nothing deployed.
	before := toft.deploys
	moved := gitIn(t, upBare, "rev-parse", "release")
	commitOnBare(t, upBare, moved, "refs/heads/release", "other.txt", "someone else\n")
	commitOnBare(t, garthBare, moved, sessionRef, "late.txt", "late\n")
	ship(bob, 202)
	st = waitShip(t, bob, x.ID)
	if st.State != shipFailed || st.Pushed || !strings.Contains(st.Message, "moved") || toft.deploys != before {
		t.Fatalf("moved branch = %+v, deploys %d → %d", st, before, toft.deploys)
	}
}

// A session opened any other way has nothing to ship.
func TestShipNeedsAFix(t *testing.T) {
	h := newHarness(t)
	bob := h.as("bob")
	pid := bob.project("Plain")
	var x store.Session
	bob.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	bob.must(409, "POST", "/api/sessions/"+x.ID+"/ship", nil, nil)
	bob.must(409, "POST", "/api/sessions/"+x.ID+"/ship/rollback", nil, nil)
}
