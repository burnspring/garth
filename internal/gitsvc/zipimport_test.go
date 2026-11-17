package gitsvc

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

type zipEntry struct {
	name, body string
	mode       os.FileMode
}

func makeZip(t *testing.T, entries ...zipEntry) *zip.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode == 0 {
			e.mode = 0o644
		}
		h.SetMode(e.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

func TestCreateFromZip(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	zr := makeZip(t,
		zipEntry{name: "epa/", mode: os.ModeDir | 0o755},
		zipEntry{name: "epa/policy/base/SYSTEM.md", body: "be EPA"},
		zipEntry{name: "epa/run.sh", body: "#!/bin/sh\n", mode: 0o755},
		zipEntry{name: "epa/.git/config", body: "[core]"},
		zipEntry{name: "__MACOSX/epa/._run.sh", body: "x"},
		zipEntry{name: "epa/.DS_Store", body: "x"},
	)
	branch, err := s.CreateFromZip(ctx, "p1", "EPA", "ann", zr)
	if err != nil || branch != "main" {
		t.Fatalf("create: %q %v", branch, err)
	}
	ls := git(t, s.path("p1"), "ls-tree", "-r", "--format=%(objectmode) %(path)", "main")
	for _, want := range []string{"100644 policy/base/SYSTEM.md", "100755 run.sh", "100644 AGENTS.md", "100644 memory/README.md", "100644 .pi/skills/.gitkeep"} {
		if !strings.Contains(ls, want) {
			t.Errorf("missing %q in\n%s", want, ls)
		}
	}
	for _, not := range []string{".git/config", "__MACOSX", ".DS_Store"} {
		if strings.Contains(ls, not) {
			t.Errorf("%s was imported:\n%s", not, ls)
		}
	}
	if _, err := os.Stat(s.path("p1") + "/hooks/pre-receive"); err != nil {
		t.Error("no pre-receive hook")
	}

	// The archive's own AGENTS.md is kept, and with no single top folder
	// nothing is taken off.
	zr = makeZip(t, zipEntry{name: "AGENTS.md", body: "mine"}, zipEntry{name: "src/a.go", body: "package a"})
	if _, err := s.CreateFromZip(ctx, "p2", "P2", "ann", zr); err != nil {
		t.Fatal(err)
	}
	if got := git(t, s.path("p2"), "show", "main:AGENTS.md"); got != "mine" {
		t.Errorf("AGENTS.md = %q", got)
	}
	if got := git(t, s.path("p2"), "show", "main:src/a.go"); got != "package a" {
		t.Errorf("src/a.go = %q", got)
	}
}

func TestCreateFromZipRefuses(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, zr := range map[string]*zip.Reader{
		"escape":   makeZip(t, zipEntry{name: "a/../../x", body: "x"}),
		"absolute": makeZip(t, zipEntry{name: "/etc/x", body: "x"}),
		"link":     makeZip(t, zipEntry{name: "l", body: "/etc/passwd", mode: os.ModeSymlink | 0o777}),
		"empty":    makeZip(t, zipEntry{name: "d/", mode: os.ModeDir | 0o755}),
	} {
		_, err := s.CreateFromZip(context.Background(), "x-"+name, "X", "ann", zr)
		var ze *ZipError
		if !errors.As(err, &ze) {
			t.Errorf("%s: err = %v, want a ZipError", name, err)
		}
		if _, statErr := os.Stat(s.path("x-" + name)); statErr == nil {
			t.Errorf("%s: a repo was left behind", name)
		}
	}
}
