package gitsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstructionChanges(t *testing.T) {
	ctx := context.Background()
	s, w := newRepo(t)
	git(t, w, "checkout", "-q", "-b", "s")
	os.MkdirAll(filepath.Join(w, ".pi/skills/rel"), 0o755)
	commitFile(t, w, "memory/new-fact.md", "We deploy to Production.\n", "fact")
	commitFile(t, w, ".pi/skills/rel/SKILL.md", "Push tags.\n", "skill")
	commitFile(t, w, "app.py", "x = 1\n", "code") // not an instruction
	os.WriteFile(filepath.Join(w, "AGENTS.md"), []byte("# Changed\n"), 0o644)
	git(t, w, "commit", "-q", "-am", "agents")
	git(t, w, "rm", "-q", "memory/README.md")
	git(t, w, "commit", "-q", "-m", "drop")
	git(t, w, "push", "-q", "origin", "HEAD:refs/heads/session/a/1")

	cs, err := s.InstructionChanges(ctx, "abc", "main", "session/a/1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]InstructionChange{}
	for _, c := range cs {
		got[c.Path] = c
	}
	if len(cs) != 4 {
		t.Fatalf("changes = %+v", cs)
	}
	if c := got["memory/new-fact.md"]; c.Change != "added" || c.Diff != "+We deploy to Production.\n" {
		t.Errorf("added: %+v", c)
	}
	if c := got["AGENTS.md"]; c.Change != "modified" || !strings.HasPrefix(c.Diff, "@@") || !strings.Contains(c.Diff, "+# Changed") {
		t.Errorf("modified: %+v", c)
	}
	if got["memory/README.md"].Change != "deleted" || got[".pi/skills/rel/SKILL.md"].Change != "added" {
		t.Errorf("got %+v", got)
	}
	// A teammate's merge to main after the branch began is not this branch's change.
	none, _ := s.InstructionChanges(ctx, "abc", "main", "session/never-pushed")
	if len(none) != 0 {
		t.Errorf("unpushed: %+v", none)
	}
}
