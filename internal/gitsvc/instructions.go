package gitsvc

import (
	"context"
	"path"
	"strings"
)

// InstructionPaths are what every agent on a project follows: the shared
// instructions, the project's memory, and Pi's project resources (skills,
// prompts, and extensions that run in every teammate's sandbox).
//
// CLAUDE.md, .agents/ and .claude/ are here because coding agents read
// them as AGENTS.md's and .pi/'s equivalents; a change to one is reviewed
// like the rest rather than trusted not to be loaded.
//
// They are bare names, not "memory/": a pathspec with a trailing slash
// matches only a tree, so a symlink (or a submodule) put there would not be
// reported.
var InstructionPaths = []string{"AGENTS.md", "memory", ".pi", "CLAUDE.md", ".agents", ".claude"}

type InstructionChange struct {
	Path   string `json:"path"`
	Change string `json:"change"` // added | modified | deleted
	Diff   string `json:"diff"`
}

// MaxInstructionDiff caps one file's diff in the confirmation dialog.
const MaxInstructionDiff = 64 << 10

// InstructionChanges lists the instruction files branch changes against
// base since they diverged — what a merge of branch would bring in. A branch
// not pushed yet has none.
func (s *Service) InstructionChanges(ctx context.Context, id, base, branch string) ([]InstructionChange, error) {
	if !ValidRef(base) || !ValidRef(branch) {
		return nil, ErrBadRef
	}
	return s.InstructionChangesAt(ctx, id, base, s.BranchHead(ctx, id, branch))
}

// InstructionChangesAt is InstructionChanges for one commit (a branch head
// resolved once, so the check and the merge see the same thing). An empty
// head has none.
func (s *Service) InstructionChangesAt(ctx context.Context, id, base, head string) ([]InstructionChange, error) {
	return s.InstructionChangesWith(ctx, id, base, head, nil)
}

// InstructionChangesWith is InstructionChangesAt counting extra paths as
// instructions too: on the org policy project, policy/.
func (s *Service) InstructionChangesWith(ctx context.Context, id, base, head string, extra []string) ([]InstructionChange, error) {
	if !ValidRef(base) {
		return nil, ErrBadRef
	}
	out := []InstructionChange{}
	if head == "" {
		return out, nil
	}
	if !isHash(head) {
		return nil, ErrBadRef
	}
	rng := "refs/heads/" + base + "..." + head
	paths := append(append([]string{}, InstructionPaths...), extra...)
	// What a symlink there points at is read as an instruction too, so a
	// change to its target is reviewed like one.
	targets, err := s.linkTargets(ctx, id, head, paths)
	if err != nil {
		return nil, err
	}
	args := append(append([]string{"diff", "--name-status", "--no-renames", "-z", rng, "--"}, paths...), targets...)
	names, err := run(ctx, s.path(id), nil, args...)
	if err != nil {
		return nil, err
	}
	f := strings.Split(strings.Trim(names, "\x00"), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		c := InstructionChange{Path: f[i+1]}
		switch f[i] {
		case "A":
			c.Change = "added"
		case "D":
			c.Change = "deleted"
		default:
			c.Change = "modified"
		}
		diff, err := run(ctx, s.path(id), nil, "diff", "--no-color", "--no-renames", rng, "--", c.Path)
		if err != nil {
			return nil, err
		}
		num, err := run(ctx, s.path(id), nil, "diff", "--numstat", "--no-renames", rng, "--", c.Path)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(num, "-\t-\t") {
			c.Diff = "(a binary file)\n"
		} else {
			c.Diff = hunks(diff)
		}
		if len(c.Diff) > MaxInstructionDiff {
			c.Diff = c.Diff[:MaxInstructionDiff] + "\n… (cut: the rest is in the Changes tab)\n"
		}
		out = append(out, c)
	}
	return out, nil
}

// hunks drops a diff's file header, keeping the @@ hunks. A new or deleted
// file's whole body is one hunk; its header line is dropped as well, so the
// dialog shows only + or - lines for it.
func hunks(diff string) string {
	lines := strings.Split(diff, "\n")
	var out []string
	in := false
	newOrGone := strings.Contains(diff, "\nnew file mode") || strings.Contains(diff, "\ndeleted file mode")
	for _, l := range lines {
		if strings.HasPrefix(l, "@@") {
			in = true
			if newOrGone {
				continue
			}
		}
		if in {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// linkTargets lists, as literal pathspecs inside the repo, what the symlinks
// under paths at commit head point to. Following stops there: a link in a
// target is not followed again.
func (s *Service) linkTargets(ctx context.Context, id, head string, paths []string) ([]string, error) {
	args := append([]string{"ls-tree", "-r", "-z", head, "--"}, paths...)
	out, err := run(ctx, s.path(id), nil, args...)
	if err != nil {
		return nil, err
	}
	var targets []string
	for _, e := range strings.Split(strings.Trim(out, "\x00"), "\x00") {
		meta, p, ok := strings.Cut(e, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[0] != "120000" {
			continue
		}
		dest, err := run(ctx, s.path(id), nil, "cat-file", "blob", f[2])
		if err != nil {
			return nil, err
		}
		if path.IsAbs(dest) {
			continue // outside the repo; the link itself is what is reviewed
		}
		t := path.Clean(path.Join(path.Dir(p), dest))
		if t == "." || t == ".." || strings.HasPrefix(t, "../") {
			continue
		}
		targets = append(targets, ":(literal)"+t)
	}
	return targets, nil
}
