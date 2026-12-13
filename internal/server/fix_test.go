package server

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

func TestParseFix(t *testing.T) {
	for raw, want := range map[string]bool{
		"deploy:d-123": true, "run:Run_9": true, "event:e1": true,
		"": false, "deploy:": false, "build:d1": false, "deploy:../x": false, "deploy:a b": false,
		"deploy:" + strings.Repeat("a", 65): false, "event:x?y": false,
	} {
		if _, _, ok := parseFix(raw); ok != want {
			t.Errorf("parseFix(%q) ok = %v, want %v", raw, ok, want)
		}
	}
}

// The first message names the failure by id and how to read it, and says
// who deploys: never the log itself, which the link never carried.
func TestFixMessage(t *testing.T) {
	f := store.SessionFix{Kind: "deploy", ID: "d-1", App: "sales", AppID: "a1", Branch: "release", InstallName: "Prod"}
	msg := fixMessage(f, "session/bob/x1")
	for _, want := range []string{"sales on Prod", "toft logs --app sales --deploy d-1", "branch release", "session/bob/x1", "Ship"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	run := fixMessage(store.SessionFix{Kind: "run", ID: "r-7", App: "sales"}, "b")
	if !strings.Contains(run, "toft job logs r-7 --app sales") {
		t.Errorf("run message:\n%s", run)
	}
}

// gitIn runs git in dir as a test author.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fixUpstream is a git host serving one repository over https with a main
// and a release branch, release one commit ahead; it returns the URL and the
// bare repository's path, for moving its branches.
func fixUpstream(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	us, err := gitsvc.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := us.Create(context.Background(), "up", "Up", "bob"); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(dir, "up.git")
	sha := gitIn(t, bare, "commit-tree", "main^{tree}", "-p", "main", "-m", "release")
	gitIn(t, bare, "update-ref", "refs/heads/release", sha)
	srv := httptest.NewTLSServer(us.Handler("up", "bob", gitsvc.PushRules{}))
	t.Cleanup(srv.Close)
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	return srv.URL + "/git/up.git", bare
}

// fixProject is a project following upstream, shared with everyone as
// editors, its copy imported from the host.
func fixProject(t *testing.T, h *harness, upstream string) store.Project {
	t.Helper()
	h.srv.bareGuard = &egress.Proxy{AllowPrivate: true}
	p := store.Project{ID: "fixproj", Name: "Sales", OwnerID: 1, UpstreamURL: upstream, DefaultBranch: "main"}
	if err := h.st.CreateProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetProjectGroups(t.Context(), p.ID, []store.GroupGrant{{GroupID: store.EveryoneGroup, Role: store.RoleEditor}}); err != nil {
		t.Fatal(err)
	}
	rm, err := h.srv.remote("", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.git.Import(t.Context(), p.ID, upstream, rm); err != nil {
		t.Fatal(err)
	}
	return p
}

// A fix starts its session from the branch the app deploys from, as the host
// has it now: Garth's copy is fetched first, and the pod is told to cut the
// session's branch from it.
func TestFixSessionStartsOnTheDeployBranch(t *testing.T) {
	h := newHarness(t)
	_ = h.as("root")
	bob := h.as("bob")
	upstream, bare := fixUpstream(t)
	p := fixProject(t, h, upstream)

	// The host's release moves after Garth imported it.
	sha := gitIn(t, bare, "commit-tree", "release^{tree}", "-p", "release", "-m", "broke it")
	gitIn(t, bare, "update-ref", "refs/heads/release", sha)

	body := map[string]string{"fix": "deploy:d-1", "branch": "release", "install_id": "default", "app": "sales", "app_id": "app-1"}
	var x store.Session
	bob.must(201, "POST", "/api/projects/"+p.ID+"/sessions", body, &x)
	if x.Base != "release" || x.Fix == nil || x.Fix.ID != "d-1" || x.Fix.AppID != "app-1" || x.Fix.Branch != "release" {
		t.Fatalf("session = %+v (fix %+v)", x, x.Fix)
	}
	if got := h.git.BranchHead(t.Context(), p.ID, "release"); got != sha {
		t.Fatalf("Garth's release = %q, want the host's %q", got, sha)
	}
	stored := h.live(x.ID)
	init, err := h.srv.initFor(t.Context(), stored)
	if err != nil {
		t.Fatal(err)
	}
	if init.Base != "release" || init.Branch != x.Branch {
		t.Fatalf("init base = %q, branch = %q", init.Base, init.Branch)
	}

	// The same person's next fix goes into the live session, which is not
	// moved; the agent is told again.
	body["fix"] = "run:r-2"
	var again store.Session
	bob.must(200, "POST", "/api/projects/"+p.ID+"/sessions", body, &again)
	if again.ID != x.ID {
		t.Fatalf("a second session %s beside %s", again.ID, x.ID)
	}
	if got, _ := h.st.Session(t.Context(), x.ID); got.Fix == nil || got.Fix.ID != "r-2" || got.FixPrompted || got.Base != "release" {
		t.Fatalf("live session after a second fix: %+v", got)
	}
}

func TestFixSessionRefusals(t *testing.T) {
	h := newHarness(t)
	_ = h.as("root")
	bob := h.as("bob")
	upstream, _ := fixUpstream(t)
	p := fixProject(t, h, upstream)
	good := map[string]string{"fix": "deploy:d-1", "branch": "release", "install_id": "default", "app": "sales", "app_id": "app-1"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	bob.must(400, "POST", "/api/projects/"+p.ID+"/sessions", with("fix", "deploy:../x"), nil)
	bob.must(400, "POST", "/api/projects/"+p.ID+"/sessions", with("branch", "-x"), nil)
	bob.must(400, "POST", "/api/projects/"+p.ID+"/sessions", with("install_id", "elsewhere"), nil)
	bob.must(400, "POST", "/api/projects/"+p.ID+"/sessions", with("app_id", ""), nil)
	// A branch the host doesn't have: the host's answer, and no session.
	if _, msg := bob.do("POST", "/api/projects/"+p.ID+"/sessions", with("branch", "nope"), nil); !strings.Contains(msg, "no branch nope") {
		t.Fatalf("missing branch: %s", msg)
	}
	bu, err := h.st.UserByName(t.Context(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.ActiveSession(t.Context(), p.ID, bu.ID); err == nil {
		t.Fatal("a session started for a branch that isn't there")
	}
	// A project Garth hosts has no host branch to ship to.
	hosted := bob.project("Hosted")
	bob.must(409, "POST", "/api/projects/"+hosted+"/sessions", good, nil)
}

// The landing names the failure from the link and checks what it carries.
func TestOpenFromToftWithAFix(t *testing.T) {
	h := newHarness(t)
	_ = h.as("root")
	bob := h.as("bob")
	h.attachToft("https://toft.example")
	hosted := bob.project("Hosted")
	bob.must(200, "POST", "/api/projects/"+hosted+"/toft-apps", map[string]string{"install_id": "default", "app": "sales", "app_id": "app-1"}, nil)
	q := map[string]string{"toft": "https://toft.example", "app": "sales", "app_id": "app-1", "fix": "event:e-9", "branch": "main"}
	var o struct {
		Match      string `json:"match"`
		Branch     string `json:"branch"`
		FixRefusal string `json:"fix_refusal"`
		Fix        *struct {
			Kind, ID, What string
		} `json:"fix"`
	}
	bob.must(200, "POST", "/api/open/toft", q, &o)
	if o.Match != "linked" || o.Fix == nil || o.Fix.Kind != "event" || o.Fix.ID != "e-9" || o.Branch != "main" || o.FixRefusal == "" {
		t.Fatalf("landing = %+v", o)
	}
	for k, v := range map[string]string{"fix": "deploy:a/b", "branch": "a..b", "app_id": ""} {
		bad := map[string]string{}
		for a, b := range q {
			bad[a] = b
		}
		bad[k] = v
		bob.must(400, "POST", "/api/open/toft", bad, nil)
	}
}
