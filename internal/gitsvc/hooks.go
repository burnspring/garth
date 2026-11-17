package gitsvc

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The hooks hand a push from a session pod to the garth binary (GARTH_HOOK,
// which only Handler sets), so its rules are Go, not shell. A push from
// anywhere else — the control plane's own merges and imports — isn't checked.
const (
	preReceive = `#!/bin/sh
# Installed by garth: a push from a session is checked by garth itself.
[ -z "$GARTH_HOOK" ] && exit 0
exec "$GARTH_HOOK" ` + hookArg + ` pre-receive
`
	postReceive = `#!/bin/sh
# Installed by garth: keeps what a session's push deleted.
[ -z "$GARTH_HOOK" ] && exit 0
exec "$GARTH_HOOK" ` + hookArg + ` post-receive
`
	hookArg = "garth-hook"
)

// DeletedPrefix is where a branch or tag a session deleted is kept, under
// its own name (refs/garth/deleted/heads/<branch>), so it can be put back.
// Pods don't see it: refs/garth/ is hidden from them.
const DeletedPrefix = "refs/garth/deleted/"

// PushRules are what a session's push may do. Anything in refs/heads/ and
// refs/tags/ may be created, moved, forced or deleted — what the person
// pushes is theirs to decide — except as the default branch's rules say.
type PushRules struct {
	// SessionID names the session's own work-in-progress refs, the only
	// ones under refs/garth/ it may see or push.
	SessionID string
	// DefaultBranch is the project's default branch, which a push may not delete.
	DefaultBranch string
	// Upstream, for a project from a git host, is where the default branch
	// lives (host/owner/repo): it follows that, so a push of it here is
	// refused and pointed there.
	Upstream string
	// Guard says what a push may not change on the default branch: "" nothing,
	// GuardInstructions the instruction files (Protect instructions, for
	// someone other than the owner), GuardPolicy the org policy (it is checked
	// as it merges, so it goes through the Merge button).
	Guard string
	// Policy marks the org policy project: policy/ counts as instructions.
	Policy bool
}

const (
	GuardInstructions = "instructions"
	GuardPolicy       = "policy"
)

func (r PushRules) env(hook string) []string {
	if hook == "" {
		return nil
	}
	env := []string{"GARTH_HOOK=" + hook, "GARTH_DEFAULT_BRANCH=" + r.DefaultBranch, "GARTH_UPSTREAM=" + r.Upstream, "GARTH_GUARD=" + r.Guard}
	if r.SessionID != "" {
		env = append(env, "GARTH_WIP_PREFIX="+WIPPrefix(r.SessionID))
	}
	if r.Policy {
		env = append(env, "GARTH_POLICY=1")
	}
	return env
}

// RunHook runs a hook when this process was started as one (the hooks exec
// the garth binary), and exits; otherwise it returns. main calls it first,
// and so does a test binary whose tests push through Handler.
func RunHook() {
	if len(os.Args) < 3 || os.Args[1] != hookArg {
		return
	}
	var code int
	switch os.Args[2] {
	case "pre-receive":
		code = preReceiveCheck(os.Stdin, os.Stderr)
	case "post-receive":
		code = postReceiveKeep(os.Stdin, os.Stderr)
	default:
		code = 1
	}
	os.Exit(code)
}

type refUpdate struct{ old, new, ref string }

func isZero(h string) bool { return strings.Trim(h, "0") == "" }

func readUpdates(in io.Reader) []refUpdate {
	var out []refUpdate
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 3 {
			out = append(out, refUpdate{f[0], f[1], f[2]})
		}
	}
	return out
}

// hookService is the repository a hook runs in (git starts it there).
func hookService() (*Service, string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	return &Service{Root: filepath.Dir(dir)}, strings.TrimSuffix(filepath.Base(dir), ".git"), nil
}

func preReceiveCheck(in io.Reader, msg io.Writer) int {
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(msg, "garth: "+format+"\n", a...)
		return 1
	}
	wip := os.Getenv("GARTH_WIP_PREFIX")
	def := "refs/heads/" + os.Getenv("GARTH_DEFAULT_BRANCH")
	for _, u := range readUpdates(in) {
		switch {
		case wip != "" && (u.ref == wip+"tree" || u.ref == wip+"pi"):
			if isZero(u.new) {
				return refuse("deleting %s is not allowed", u.ref)
			}
			continue
		case strings.HasPrefix(u.ref, "refs/heads/"), strings.HasPrefix(u.ref, "refs/tags/"):
		default:
			return refuse("a session pushes branches and tags, not %s", u.ref)
		}
		if u.ref != def {
			continue
		}
		branch := strings.TrimPrefix(def, "refs/heads/")
		if up := os.Getenv("GARTH_UPSTREAM"); up != "" {
			return refuse("%s follows %s; push it there instead: git push https://%s HEAD:%s", branch, up, up, branch)
		}
		if isZero(u.new) {
			return refuse("%s is the project's default branch, so it can't be deleted", branch)
		}
		guard := os.Getenv("GARTH_GUARD")
		if guard == "" {
			continue
		}
		touched, err := guardedChanges(u.old, u.new, os.Getenv("GARTH_POLICY") == "1")
		if err != nil {
			return refuse("checking the push: %v", err)
		}
		if guard == GuardPolicy {
			var p []string
			for _, f := range touched {
				if strings.HasPrefix(f, PolicyRoot) {
					p = append(p, f)
				}
			}
			touched = p
		}
		if len(touched) > 0 {
			why := "on this project only the owner changes these on " + branch
			if guard == GuardPolicy {
				why = "the org policy is checked as it merges"
			}
			return refuse("this push changes %s; %s, so merge it from the session page instead", strings.Join(touched, ", "), why)
		}
	}
	return 0
}

// guardedChanges lists the instruction files (and what symlinks among them
// point to) that differ between old and new: a fast-forward's additions,
// and on a forced push what it takes away as well.
func guardedChanges(old, new string, policy bool) ([]string, error) {
	s, id, err := hookService()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	paths := append([]string{}, InstructionPaths...)
	if policy {
		paths = append(paths, PolicyRoot)
	}
	sides := []string{new}
	if !isZero(old) {
		sides = append(sides, old)
	}
	spec := append([]string{}, paths...)
	for _, c := range sides {
		t, err := s.linkTargets(ctx, id, c, paths)
		if err != nil {
			return nil, err
		}
		spec = append(spec, t...)
	}
	var out string
	if isZero(old) {
		out, err = run(ctx, s.path(id), nil, append([]string{"ls-tree", "-r", "-z", "--name-only", new, "--"}, spec...)...)
	} else {
		out, err = run(ctx, s.path(id), nil, append([]string{"diff", "--name-only", "--no-renames", "-z", old, new, "--"}, spec...)...)
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(strings.Trim(out, "\x00"), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// postReceiveKeep keeps the tip of each branch or tag a push deleted, so
// nothing a session deletes is gone for good.
func postReceiveKeep(in io.Reader, msg io.Writer) int {
	s, id, err := hookService()
	if err != nil {
		fmt.Fprintln(msg, "garth:", err)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, u := range readUpdates(in) {
		if !isZero(u.new) || isZero(u.old) || !(strings.HasPrefix(u.ref, "refs/heads/") || strings.HasPrefix(u.ref, "refs/tags/")) {
			continue
		}
		keep := DeletedPrefix + strings.TrimPrefix(u.ref, "refs/")
		if _, err := run(ctx, s.path(id), nil, "update-ref", keep, u.old); err != nil {
			fmt.Fprintln(msg, "garth: keeping deleted", u.ref+":", err)
			continue
		}
		fmt.Fprintf(msg, "garth: %s was deleted; an administrator can restore it from %s\n", u.ref, keep)
	}
	return 0
}
