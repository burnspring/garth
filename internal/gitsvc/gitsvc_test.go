package gitsvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/egress"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func gitErr(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func commitFile(t *testing.T, dir, name, body, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", msg)
}

// A session may push any branch or tag, within the default branch's rules,
// over smart HTTP.
func TestPushRules(t *testing.T) {
	ctx := context.Background()
	// A relative root, as the default GARTH_DATA gives: the CGI backend runs
	// from its own directory, so the service must not pass it through.
	dir := t.TempDir()
	t.Chdir(dir)
	s, err := New("repos")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	rules := PushRules{SessionID: "1", DefaultBranch: "main"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Handler("abc", "alice", rules).ServeHTTP(w, r)
	}))
	defer srv.Close()
	repo := s.path("abc")

	work := t.TempDir()
	git(t, work, "clone", "-q", srv.URL+"/git/abc.git", "w")
	w := filepath.Join(work, "w")
	if _, err := os.Stat(filepath.Join(w, "AGENTS.md")); err != nil {
		t.Fatalf("seeded AGENTS.md missing: %v", err)
	}
	refused := func(want string, args ...string) {
		t.Helper()
		if out, err := gitErr(w, append([]string{"push", "-q", "origin"}, args...)...); err == nil || !strings.Contains(out, want) {
			t.Errorf("push %v was not refused with %q: err=%v out=%s", args, want, err, out)
		}
	}

	git(t, w, "checkout", "-q", "-b", "session/alice/1")
	commitFile(t, w, "memory/fact-1.md", "A fact\n", "Remember a fact")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/alice/1")
	// Other branches and tags: created, forced, deleted.
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/feature", "HEAD:refs/tags/v1")
	git(t, w, "push", "-q", "-f", "origin", "HEAD~1:refs/heads/feature")
	tip := git(t, repo, "rev-parse", "feature")
	git(t, w, "push", "-q", "origin", ":refs/heads/feature")
	if kept := git(t, repo, "rev-parse", DeletedPrefix+"heads/feature"); kept != tip {
		t.Errorf("the deleted branch wasn't kept: %s, want %s", kept, tip)
	}
	if refs := git(t, w, "ls-remote", "origin"); strings.Contains(refs, DeletedPrefix) {
		t.Errorf("a session sees the deleted branches:\n%s", refs)
	}
	if log := git(t, repo, "config", "core.logAllRefUpdates"); log != "true" {
		t.Errorf("branch updates aren't logged: %q", log)
	}
	refused("not refs/notes/x", "HEAD:refs/notes/x")

	// The default branch: pushed, but never deleted.
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/main")
	refused("can't be deleted", ":refs/heads/main")

	// Protected instructions: not on main, but on any other branch.
	rules.Guard = GuardInstructions
	commitFile(t, w, "AGENTS.md", "changed\n", "Change the instructions")
	refused("changes AGENTS.md", "HEAD:refs/heads/main")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/alice/1")
	// A forced push that takes an instruction change away is one too.
	git(t, repo, "update-ref", "refs/heads/main", git(t, w, "rev-parse", "HEAD"))
	refused("changes AGENTS.md", "-f", "HEAD~1:refs/heads/main")
	git(t, w, "reset", "-q", "--hard", "HEAD")
	commitFile(t, w, "app.txt", "code\n", "Code")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/main")

	// The policy project's owner: policy/ goes through the merge check.
	rules.Guard, rules.Policy = GuardPolicy, true
	os.MkdirAll(filepath.Join(w, "policy"), 0o755)
	commitFile(t, w, "policy/SYSTEM.md", "be careful\n", "Policy")
	refused("changes policy/SYSTEM.md", "HEAD:refs/heads/main")
	rules.Guard = ""
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/main")

	// A project from a git host: its default branch is pushed there.
	rules.Upstream = "github.com/acme/app"
	commitFile(t, w, "b.txt", "b\n", "b")
	refused("follows github.com/acme/app", "HEAD:refs/heads/main")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/alice/1")
}

func TestMerge(t *testing.T) {
	ctx := context.Background()
	s, _ := New(filepath.Join(t.TempDir(), "repos"))
	if _, err := s.Create(ctx, "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	repo := s.path("abc")
	work := t.TempDir()
	git(t, work, "clone", "-q", repo, "w")
	w := filepath.Join(work, "w")
	push := func(ref string) { git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/heads/"+ref) }

	if r, _ := s.Merge(ctx, "abc", "main", "session/a", "alice", "alice@x"); r.Status != "no_branch" {
		t.Errorf("unpushed branch: %s", r.Status)
	}

	git(t, w, "checkout", "-q", "-b", "a")
	commitFile(t, w, "a.txt", "a\n", "a")
	push("session/a")
	if r, err := s.Merge(ctx, "abc", "main", "session/a", "alice", "alice@x"); err != nil || r.Status != "fast_forward" {
		t.Fatalf("fast-forward: %+v %v", r, err)
	}
	if r, _ := s.Merge(ctx, "abc", "main", "session/a", "alice", "alice@x"); r.Status != "up_to_date" {
		t.Errorf("second merge: %s", r.Status)
	}

	// Two sessions branch from the same main and touch different files.
	base := git(t, w, "rev-parse", "HEAD")
	git(t, w, "checkout", "-q", "-b", "b", base)
	commitFile(t, w, "b.txt", "b\n", "b")
	push("session/b")
	git(t, w, "checkout", "-q", "-b", "c", base)
	commitFile(t, w, "c.txt", "c\n", "c")
	push("session/c")
	if r, _ := s.Merge(ctx, "abc", "main", "session/b", "alice", "alice@x"); r.Status != "fast_forward" {
		t.Fatalf("b: %s", r.Status)
	}
	r, err := s.Merge(ctx, "abc", "main", "session/c", "bob", "bob@x")
	if err != nil || r.Status != "merged" {
		t.Fatalf("c: %+v %v", r, err)
	}
	if files := git(t, repo, "ls-tree", "--name-only", "main"); !strings.Contains(files, "b.txt") || !strings.Contains(files, "c.txt") {
		t.Errorf("merge lost a side: %s", files)
	}

	// Both edit the same line: a conflict, and main does not move.
	git(t, w, "checkout", "-q", "-b", "d", base)
	commitFile(t, w, "AGENTS.md", "mine\n", "d")
	push("session/d")
	git(t, w, "checkout", "-q", "-b", "e", base)
	commitFile(t, w, "AGENTS.md", "theirs\n", "e")
	push("session/e")
	if r, _ := s.Merge(ctx, "abc", "main", "session/d", "alice", "alice@x"); r.Status != "merged" {
		t.Fatalf("d: %s", r.Status)
	}
	before := git(t, repo, "rev-parse", "main")
	r, err = s.Merge(ctx, "abc", "main", "session/e", "bob", "bob@x")
	if err != nil || r.Status != "conflict" || len(r.Conflicts) != 1 || r.Conflicts[0] != "AGENTS.md" {
		t.Fatalf("conflict: %+v %v", r, err)
	}
	if after := git(t, repo, "rev-parse", "main"); after != before {
		t.Error("a conflicted merge moved main")
	}
}

// A session may push its WIP refs and see only its own.
func TestWIPRefsArePrivate(t *testing.T) {
	ctx := context.Background()
	s, _ := New(t.TempDir())
	if _, err := s.Create(ctx, "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	serve := func(user, branch, sid string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.Handler("abc", user, PushRules{SessionID: sid, DefaultBranch: "main"}).ServeHTTP(w, r)
		}))
		t.Cleanup(srv.Close)
		return srv.URL + "/git/abc.git"
	}
	alice, bob := serve("alice", "session/alice/s1", "s1"), serve("bob", "session/bob/s2", "s2")
	w := filepath.Join(t.TempDir(), "w")
	git(t, "", "clone", "-q", alice, w)
	commitFile(t, w, "draft.txt", "unsaved\n", "wip")
	git(t, w, "push", "-q", "origin", "HEAD:refs/garth/wip/s1/tree")
	if out, err := gitErr(w, "push", "-q", "origin", "HEAD:refs/garth/wip/s2/tree"); err == nil {
		t.Errorf("pushed another session's WIP ref: %s", out)
	}
	if out, err := gitErr(w, "push", "-q", "origin", ":refs/garth/wip/s1/tree"); err == nil {
		t.Errorf("deleted the WIP ref: %s", out)
	}
	if refs := git(t, w, "ls-remote", alice); !strings.Contains(refs, "refs/garth/wip/s1/tree") {
		t.Errorf("alice can't see her own WIP ref:\n%s", refs)
	}
	if refs := git(t, w, "ls-remote", bob); strings.Contains(refs, "refs/garth") {
		t.Errorf("bob sees alice's WIP ref:\n%s", refs)
	}
	if _, ok := s.HasWIP(ctx, "abc", "s1"); !ok {
		t.Error("no WIP recorded")
	}
	if err := s.DropWIP(ctx, "abc", "s1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.HasWIP(ctx, "abc", "s1"); ok {
		t.Error("WIP survived the drop")
	}
}

// Work a session never pushed outlives it on <branch>-unpushed; work its
// branch already has needs no copy.
func TestKeepWIP(t *testing.T) {
	ctx := context.Background()
	s, _ := New(t.TempDir())
	if _, err := s.Create(ctx, "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	branch := "session/alice/s1"
	srv := httptest.NewServer(s.Handler("abc", "alice", PushRules{SessionID: "s1", DefaultBranch: "main"}))
	t.Cleanup(srv.Close)
	url := srv.URL + "/git/abc.git"
	w := filepath.Join(t.TempDir(), "w")
	git(t, "", "clone", "-q", url, w)

	if kept, err := s.KeepWIP(ctx, "abc", "s1", branch); err != nil || kept != "" {
		t.Fatalf("no WIP: kept %q, %v", kept, err)
	}
	commitFile(t, w, "done.txt", "pushed\n", "pushed")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
	snap := git(t, w, "commit-tree", git(t, w, "rev-parse", "HEAD^{tree}"), "-p", "HEAD", "-m", "snapshot")
	git(t, w, "push", "-q", "origin", snap+":refs/garth/wip/s1/tree")
	if kept, err := s.KeepWIP(ctx, "abc", "s1", branch); err != nil || kept != "" {
		t.Fatalf("WIP the branch has: kept %q, %v", kept, err)
	}

	commitFile(t, w, "draft.txt", "unpushed\n", "local only")
	git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/garth/wip/s1/tree")
	kept, err := s.KeepWIP(ctx, "abc", "s1", branch)
	if err != nil || kept != branch+"-unpushed" {
		t.Fatalf("kept %q, %v", kept, err)
	}
	if err := s.DropWIP(ctx, "abc", "s1"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, s.path("abc"), "show", "refs/heads/"+kept+":draft.txt"); got != "unpushed" {
		t.Errorf("draft.txt on %s = %q", kept, got)
	}
}

// httpsUpstream serves another Service's repo "up" over https, as a git
// host would, and returns its URL.
func httpsUpstream(t *testing.T) string {
	t.Helper()
	us, _ := New(t.TempDir())
	if _, err := us.Create(context.Background(), "up", "Up", "bob"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(us.Handler("up", "bob", PushRules{}))
	t.Cleanup(srv.Close)
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	return srv.URL + "/git/up.git"
}

func TestPushUpstream(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	up := httpsUpstream(t)
	px := &egress.Proxy{AllowPrivate: true}
	out, err := px.ListenOutbound()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	rm := Remote{Proxy: out.URL}
	git(t, w, "checkout", "-q", "-b", "session/a/1")
	commitFile(t, w, "x.txt", "x\n", "x")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")
	if err := s.PushUpstream(ctx, "abc", up, "session/a/1", rm); err != nil {
		t.Fatal(err)
	}
	commitFile(t, w, "y.txt", "y\n", "y")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")
	if err := s.PushUpstream(ctx, "abc", up, "session/a/1", rm); err != nil {
		t.Fatalf("second push: %v", err)
	}
	// Import comes back the same way.
	if _, err := s.Import(ctx, "copy", up, rm); err != nil {
		t.Fatal(err)
	}
	if got := git(t, s.path("copy"), "log", "--format=%s", "session/a/1", "-1"); got != "y" {
		t.Fatalf("upstream has %q", got)
	}
	// Anything but https is refused before git runs.
	for _, u := range []string{"ssh://git@example.com/a/b", "git@example.com:a/b", "file:///etc", t.TempDir()} {
		if err := s.PushUpstream(ctx, "abc", u, "session/a/1", rm); err != ErrNotHTTPS {
			t.Errorf("push to %s: %v", u, err)
		}
		if _, err := s.Import(ctx, "x", u, rm); err != ErrNotHTTPS {
			t.Errorf("import of %s: %v", u, err)
		}
	}
}

// Through the outbound proxy, git can't reach a private address.
func TestOutboundGitRefusesPrivateAddresses(t *testing.T) {
	ctx := context.Background()
	s, _ := New(t.TempDir())
	up := httpsUpstream(t)
	out, err := (&egress.Proxy{}).ListenOutbound()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := s.Import(ctx, "x", up, Remote{Proxy: out.URL}); err == nil {
		t.Fatal("imported from 127.0.0.1 through the proxy")
	}
	if _, err := os.Stat(s.path("x")); err == nil {
		t.Error("a failed import left a repo")
	}
}

func TestStarters(t *testing.T) {
	ctx := context.Background()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "bad", "X", "alice", "cobol"); err == nil {
		t.Fatal("unknown starter accepted")
	}
	for _, st := range Starters {
		id := "p" + st.ID
		if _, err := s.Create(ctx, id, "Sales Dashboard!", "alice", st.ID); err != nil {
			t.Fatal(st.ID, err)
		}
		out, err := run(ctx, s.path(id), nil, "show", "main:toft.toml")
		if err != nil || !strings.Contains(out, `slug = "sales-dashboard"`) {
			t.Fatalf("%s toft.toml: %q %v", st.ID, out, err)
		}
		agents, _ := run(ctx, s.path(id), nil, "show", "main:AGENTS.md")
		if !strings.Contains(agents, "toft create --yes --link") {
			t.Fatalf("%s AGENTS.md lacks the deploy section", st.ID)
		}
	}
}

// The dumb protocol is off: a plain GET can't download objects, so hidden
// refs stay hidden. Clone and push still work.
func TestNoPlainGetOfObjects(t *testing.T) {
	ctx := context.Background()
	s, _ := New(t.TempDir())
	if _, err := s.Create(ctx, "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Handler("abc", "bob", PushRules{SessionID: "s2", DefaultBranch: "main"}).ServeHTTP(w, r)
	}))
	defer srv.Close()
	repo := filepath.Join(s.Root, "abc.git")
	git(t, repo, "gc", "-q")
	head := git(t, repo, "rev-parse", "HEAD")
	pack := strings.TrimSpace(git(t, repo, "rev-parse", "--git-path", "objects/pack"))
	if !filepath.IsAbs(pack) {
		pack = filepath.Join(repo, pack)
	}
	ents, _ := os.ReadDir(pack)
	var packPath string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".pack") {
			packPath = "objects/pack/" + e.Name()
		}
	}
	if packPath == "" {
		t.Fatal("no pack after gc")
	}
	// A loose object too.
	w := filepath.Join(t.TempDir(), "w")
	git(t, "", "clone", "-q", srv.URL+"/git/abc.git", w)
	commitFile(t, w, "x.txt", "x\n", "x")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/bob/s2")
	loose := git(t, repo, "rev-parse", "session/bob/s2")
	for _, p := range []string{"objects/info/packs", packPath, "objects/" + loose[:2] + "/" + loose[2:], "objects/" + head[:2] + "/" + head[2:], "HEAD", "info/refs"} {
		resp, err := http.Get(srv.URL + "/git/abc.git/" + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 && resp.StatusCode != 404 {
			t.Errorf("GET %s: %d", p, resp.StatusCode)
		}
	}
}

// Ship's push: a commit onto a named branch, fast-forward only.
func TestPushUpstreamTo(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	up := httpsUpstream(t)
	out, err := (&egress.Proxy{AllowPrivate: true}).ListenOutbound()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	rm := Remote{Proxy: out.URL}
	// The upstream's main, as the session's branch starts from it.
	if err := s.FetchUpstream(ctx, "abc", up, []string{"+refs/heads/main:refs/heads/deployed"}, rm); err != nil {
		t.Fatal(err)
	}
	git(t, w, "fetch", "-q", "origin", "deployed")
	git(t, w, "checkout", "-q", "-b", "session/a/1", "FETCH_HEAD")
	commitFile(t, w, "fix.txt", "fixed\n", "fix")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")
	head := s.BranchHead(ctx, "abc", "session/a/1")
	if err := s.PushUpstreamTo(ctx, "abc", up, head, "main", rm); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(ctx, "copy", up, rm); err != nil {
		t.Fatal(err)
	}
	if got := s.BranchHead(ctx, "copy", "main"); got != head {
		t.Fatalf("upstream main = %q, want the session's head %q", got, head)
	}
	// A head that isn't ahead of the branch is refused, not forced.
	git(t, w, "checkout", "-q", "-b", "other", "FETCH_HEAD")
	commitFile(t, w, "other.txt", "x\n", "other")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/other")
	other := s.BranchHead(ctx, "abc", "other")
	err = s.PushUpstreamTo(ctx, "abc", up, other, "main", rm)
	if !IsNonFastForward(err) {
		t.Fatalf("a push behind the branch: %v", err)
	}
	if !s.IsAncestor(ctx, "abc", s.BranchHead(ctx, "abc", "deployed"), head) || s.IsAncestor(ctx, "abc", head, other) {
		t.Fatal("IsAncestor")
	}
	for _, bad := range [][2]string{{"HEAD", "main"}, {head, "-x"}} {
		if err := s.PushUpstreamTo(ctx, "abc", up, bad[0], bad[1], rm); err != ErrBadRef {
			t.Errorf("push %v: %v", bad, err)
		}
	}
}
