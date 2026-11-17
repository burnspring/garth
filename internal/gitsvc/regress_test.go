package gitsvc

import (
	"context"
	"crypto/rand"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A push over git's 1 MiB http.postBuffer arrives chunked; it must still go
// through (the CGI handler refuses chunked bodies).
func TestLargePushThroughHandler(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(context.Background(), "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Handler("abc", "alice", PushRules{DefaultBranch: "main"}).ServeHTTP(w, r)
	}))
	defer srv.Close()
	work := t.TempDir()
	git(t, work, "clone", "-q", srv.URL+"/git/abc.git", "w")
	w := filepath.Join(work, "w")
	git(t, w, "checkout", "-q", "-b", "session/alice/1")
	big := make([]byte, 3<<20)
	rand.Read(big)
	commitFile(t, w, "big.bin", string(big), "big")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/alice/1")
	if s.BranchHead(context.Background(), "abc", "session/alice/1") == "" {
		t.Fatal("the large push did not land")
	}
}

// A symlinked instruction folder is reported, and so is a change to what
// it points at.
func TestInstructionSymlink(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	git(t, w, "checkout", "-q", "-b", "s")
	os.MkdirAll(filepath.Join(w, "docs/x/skills/a"), 0o755)
	commitFile(t, w, "docs/x/skills/a/SKILL.md", "Do it.\n", "skill")
	if err := os.Symlink("docs/x", filepath.Join(w, ".claude")); err != nil {
		t.Fatal(err)
	}
	git(t, w, "add", ".claude")
	git(t, w, "commit", "-q", "-m", "link")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")
	cs, err := s.InstructionChanges(ctx, "abc", "main", "session/a/1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range cs {
		got[c.Path] = true
	}
	if !got[".claude"] || !got["docs/x/skills/a/SKILL.md"] {
		t.Errorf("changes = %+v", cs)
	}
}

// Text that mentions "Binary files" is still shown.
func TestInstructionDiffMentioningBinary(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	git(t, w, "checkout", "-q", "-b", "s")
	os.WriteFile(filepath.Join(w, "AGENTS.md"), []byte("Binary files go in assets/.\n"), 0o644)
	git(t, w, "commit", "-q", "-am", "agents")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")
	cs, err := s.InstructionChanges(ctx, "abc", "main", "session/a/1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || !strings.Contains(cs[0].Diff, "+Binary files go in assets/.") {
		t.Errorf("changes = %+v", cs)
	}
}

// A branch named like a tag is listed by its own name.
func TestBranchSharingATagName(t *testing.T) {
	s, w := newRepo(t)
	git(t, w, "tag", "v1")
	git(t, w, "push", "-q", "origin", "v1", "HEAD:refs/heads/v1")
	bs, err := s.Branches(context.Background(), "abc", "main")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, b := range bs {
		names[b.Name] = true
	}
	if !names["v1"] || !names["main"] {
		t.Errorf("branches = %+v", bs)
	}
}

// A name with quotes and backticks still gives starters that parse.
func TestStarterNameQuoting(t *testing.T) {
	name := "Dana's \"big\" `app` ${x} \\ <b>"
	files := starterFiles("go", name)
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", files["main.go"], 0); err != nil {
		t.Errorf("go starter does not parse: %v", err)
	}
	py := starterFiles("python", name)["app.py"]
	if !strings.Contains(py, `"APP_TITLE", "Dana's \"big\" `) {
		t.Errorf("python title not quoted:\n%s", py)
	}
	js := starterFiles("node", name)["server.js"]
	if strings.Contains(js, "`app`") || strings.Contains(js, "${x}") {
		t.Errorf("node starter leaks the name into its template literal:\n%s", js)
	}
}

func TestStarterPythonCompiles(t *testing.T) {
	py := starterFiles("python", "Dana's \"big\" `app` ${x} \\ <b>  ")["app.py"]
	f := filepath.Join(t.TempDir(), "app.py")
	os.WriteFile(f, []byte(py), 0o644)
	if out, err := exec.Command("python3", "-I", "-m", "py_compile", f).CombinedOutput(); err != nil {
		if _, lerr := exec.LookPath("python3"); lerr != nil {
			t.Skip("no python3")
		}
		t.Errorf("python starter does not compile: %v\n%s", err, out)
	}
}
