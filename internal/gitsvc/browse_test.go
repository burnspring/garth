package gitsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// newRepo creates project "abc" and returns a clone to commit in.
func newRepo(t *testing.T) (*Service, string) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(context.Background(), "abc", "Demo", "alice"); err != nil {
		t.Fatal(err)
	}
	w := filepath.Join(t.TempDir(), "w")
	git(t, "", "clone", "-q", s.path("abc"), w)
	return s, w
}

func TestBrowse(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	os.MkdirAll(filepath.Join(w, "src"), 0o755)
	commitFile(t, w, "src/app.py", "print('hi')\n", "Add app")
	commitFile(t, w, "logo.png", "\x89PNG\x00\x00binary", "Add logo")
	git(t, w, "push", "-q", "origin", "HEAD:main")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/bob/x1")
	git(t, w, "push", "-q", "origin", "HEAD:refs/garth/wip/x1")

	root, err := s.Tree(ctx, "abc", "main", "")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range root {
		names = append(names, e.Type+":"+e.Name)
		if e.Modified == nil {
			t.Errorf("%s has no last-changed time", e.Name)
		}
	}
	want := "dir:.pi dir:memory dir:src file:AGENTS.md file:logo.png"
	if got := join(names); got != want {
		t.Errorf("root = %s, want %s", got, want)
	}
	src, _ := s.Tree(ctx, "abc", "main", "/src/")
	if len(src) != 1 || src[0].Path != "src/app.py" || *src[0].Size != 12 {
		t.Errorf("src = %+v", src)
	}
	if _, err := s.Tree(ctx, "abc", "main", "../etc"); !errors.Is(err, ErrBadPath) {
		t.Errorf("escape: %v", err)
	}
	if _, err := s.Tree(ctx, "abc", "main", "nope"); !errors.Is(err, ErrNoPath) {
		t.Errorf("missing: %v", err)
	}
	if _, err := s.Tree(ctx, "abc", "--upload-pack=x", ""); !errors.Is(err, ErrBadRef) {
		t.Errorf("option as ref: %v", err)
	}

	b, err := s.ReadBlob(ctx, "abc", "main", "src/app.py")
	if err != nil || b.Text != "print('hi')\n" || b.Binary {
		t.Errorf("blob = %+v %v", b, err)
	}
	if b, _ := s.ReadBlob(ctx, "abc", "main", "logo.png"); !b.Binary || b.Text != "" || b.Size != 12 {
		t.Errorf("binary = %+v", b)
	}
	if _, err := s.ReadBlob(ctx, "abc", "main", "src"); !errors.Is(err, ErrNoPath) {
		t.Errorf("a folder read as a file: %v", err)
	}

	bs, _ := s.Branches(ctx, "abc", "main")
	if len(bs) != 2 || bs[0].Name != "main" || !bs[0].Default || bs[1].Name != "session/bob/x1" {
		t.Errorf("branches = %+v (the WIP ref must not be listed)", bs)
	}
}

func join(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}
