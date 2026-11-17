package gitsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyAt(t *testing.T) {
	ctx := context.Background()
	s, _ := New(filepath.Join(t.TempDir(), "repos"))
	if _, err := s.Create(ctx, "pol", "Policy", "alice"); err != nil {
		t.Fatal(err)
	}
	w := filepath.Join(t.TempDir(), "w")
	git(t, filepath.Dir(w), "clone", "-q", s.path("pol"), w)
	builtin := Builtins{Skills: []string{"toft-cli"}, Prompts: []string{"deploy"}}
	// at commits the tree as it is in w and reads the baseline there.
	at := func(files map[string]string) (Policy, error) {
		t.Helper()
		os.RemoveAll(filepath.Join(w, "policy"))
		for p, body := range files {
			os.MkdirAll(filepath.Dir(filepath.Join(w, p)), 0o755)
			os.WriteFile(filepath.Join(w, p), []byte(body), 0o644)
		}
		git(t, w, "add", "-A")
		git(t, w, "commit", "-q", "--allow-empty", "-m", "x")
		git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/heads/t")
		return s.PolicyAt(ctx, "pol", git(t, w, "rev-parse", "HEAD"), builtin)
	}
	refused := func(files map[string]string, why string) {
		t.Helper()
		_, err := at(files)
		var pe *PolicyError
		if !errors.As(err, &pe) || !strings.Contains(pe.Msg, why) {
			t.Fatalf("%v: got %v, want a refusal saying %q", files, err, why)
		}
	}

	// No policy/base/ at all: an empty baseline.
	p, err := at(nil)
	if err != nil || p.System != "" || len(p.Files) != 0 {
		t.Fatalf("empty = %+v %v", p, err)
	}
	// A full one, a logo included.
	p, err = at(map[string]string{
		"policy/base/SYSTEM.md":               "Be careful.\n",
		"policy/base/skills/look/SKILL.md":    "---\nname: look\ndescription: Our look.\n---\nUse it.\n",
		"policy/base/skills/look/logo.png":    "\x89PNG\x00\x01",
		"policy/base/skills/look/fonts/a.ttf": "\x00\x01\x00\x00",
		"policy/base/prompts/review.md":       "Review.\n",
		"policy/README.md":                    "outside base: not sent",
	})
	if err != nil || p.System != "Be careful.\n" || len(p.Files) != 4 || p.Skills[0] != "look" || p.Prompts[0] != "review" {
		t.Fatalf("full = %+v %v", p, err)
	}

	refused(map[string]string{"policy/base/SYSTEM.md": strings.Repeat("x", MaxPolicySystem+1)}, "at most 64 KB")
	refused(map[string]string{"policy/base/skills/look/a.md": "x"}, "has no SKILL.md")
	refused(map[string]string{"policy/base/skills/toft-cli/SKILL.md": "---\ndescription: mine\n---\n"}, "built-in skill")
	refused(map[string]string{"policy/base/prompts/deploy.md": "x"}, "built-in command")
	refused(map[string]string{"policy/base/skills/look/SKILL.md": "---\nname: look\n---\nno description\n"}, "needs a description")
	refused(map[string]string{"policy/base/skills/look/SKILL.md": "---\nname: Look_Bad\ndescription: d\n---\n"}, "lowercase letters, digits and single hyphens")
	refused(map[string]string{"policy/base/skills/a/SKILL.md": "---\nname: same\ndescription: d\n---\n", "policy/base/skills/b/SKILL.md": "---\nname: same\ndescription: d\n---\n"}, "already called")
	// The declared name is the skill's name, whatever the folder.
	if p, err := at(map[string]string{"policy/base/skills/folder/SKILL.md": "---\nname: \"org-look\"\ndescription: d\n---\n"}); err != nil || p.Skills[0] != "org-look" || p.SkillDirs[0] != "folder" {
		t.Fatalf("declared name: %+v %v", p, err)
	}
	refused(map[string]string{"policy/base/skills/look/SKILL.md": "---\nname: look\ndescription: Our look.\n---\nUse it.\n", "policy/base/skills/look/run.bin": "\x00\x7fELF"}, "only text, image and font")
	refused(map[string]string{"policy/base/notes.txt": "x"}, "SYSTEM.md, skills/<name>/ and prompts/<name>.md only")
	refused(map[string]string{"policy/base/skills/look/SKILL.md": "---\nname: look\ndescription: Our look.\n---\nUse it.\n", "policy/base/skills/look/big.png": strings.Repeat("\x00", MaxPolicyBytes)}, "over 2 MB")

	// A link is refused.
	os.RemoveAll(filepath.Join(w, "policy"))
	os.MkdirAll(filepath.Join(w, "policy/base/skills/look"), 0o755)
	os.WriteFile(filepath.Join(w, "policy/base/skills/look/SKILL.md"), []byte("---\nname: look\ndescription: Our look.\n---\nUse it.\n"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(w, "policy/base/skills/look/p"))
	git(t, w, "add", "-A")
	git(t, w, "commit", "-q", "-m", "link")
	git(t, w, "push", "-q", "-f", "origin", "HEAD:refs/heads/t")
	if _, err := s.PolicyAt(ctx, "pol", git(t, w, "rev-parse", "HEAD"), builtin); err == nil || !strings.Contains(err.Error(), "not links") {
		t.Fatalf("link: %v", err)
	}

	if _, err := s.PolicyAt(ctx, "pol", "main", builtin); !errors.Is(err, ErrBadRef) {
		t.Fatalf("a branch name is not a commit: %v", err)
	}
}
