package gitsvc

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

// MergePreview is the commit that merging head into base would leave base
// at, without moving base: head itself for a fast-forward, otherwise a new
// merge commit that nothing refers to (gc drops it). It is "" when there is
// nothing to merge or the merge conflicts, which MergeAt reports itself.
// What the merge brings can then be checked as it will land, not as the
// branch has it.
func (s *Service) MergePreview(ctx context.Context, id, base, head string) (string, error) {
	repo := s.path(id)
	if head == "" || !isHash(head) {
		return "", nil
	}
	tip, err := run(ctx, repo, nil, "rev-parse", "--verify", "-q", "refs/heads/"+base+"^{commit}")
	if err != nil {
		return "", err
	}
	if _, err := run(ctx, repo, nil, "merge-base", "--is-ancestor", head, tip); err == nil {
		return "", nil
	}
	if _, err := run(ctx, repo, nil, "merge-base", "--is-ancestor", tip, head); err == nil {
		return head, nil
	}
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", tip, head)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", nil
		}
		return "", err
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return run(ctx, repo, identity("Garth", "garth@localhost"), "commit-tree", tree, "-p", tip, "-p", head, "-m", "merge preview")
}
