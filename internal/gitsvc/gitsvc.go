// Package gitsvc owns the bare repositories behind every project.
//
// Every project is a bare repo under Root, whether it was created here or
// imported from an upstream URL, so a session pod has one remote shape and no
// upstream credential. Pods reach it over smart HTTP (Handler) and may push
// any branch or tag, within the rules a pre-receive hook checks (hooks.go):
// the default branch can't be deleted, follows its git host for a project
// from one, and keeps protected instructions to the owner. The Merge button's
// merges happen here, server-side.
package gitsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Service struct {
	Root    string // directory holding <id>.git
	backend string // path to git-http-backend
	// Hook is the garth binary the hooks run to check a session's push
	// (RunHook); empty, a session's push isn't checked.
	Hook string

	// locks holds one lock per project: what writes objects (a push, a
	// merge) holds it shared, a gc with --prune=now exclusively, so a prune
	// never drops an object a ref is about to be pointed at.
	locksMu sync.Mutex
	locks   map[string]*sync.RWMutex
}

func (s *Service) lock(id string) *sync.RWMutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.RWMutex{}
	}
	l, ok := s.locks[id]
	if !ok {
		l = &sync.RWMutex{}
		s.locks[id] = l
	}
	return l
}

var ErrConflict = errors.New("merge conflict")

// WIPPrefix is where a session's unsaved work is kept: <prefix>tree is the
// working tree, <prefix>pi Pi's session files (encrypted).
func WIPPrefix(sessionID string) string { return "refs/garth/wip/" + sessionID + "/" }

// MaxPush caps what one push may send (receive.maxInputSize).
const MaxPush = 512 << 20

const agentsTemplate = `# %s

Instructions for the coding agent working on this project. Everyone who works
on the project shares this file, so keep it to what is true for all of them.

## Memory

Durable facts the agent should keep across sessions live in ` + "`memory/`" + `,
one fact per file, so two people's sessions never edit the same file.
Read ` + "`memory/`" + ` at the start of a session. When you learn something worth
keeping, add a new file there rather than editing an existing one.

## Skills

Project skills live in ` + "`.pi/skills/<name>/SKILL.md`" + `.
`

const memoryReadme = `# Project memory

One fact per file, Markdown, with a short title on the first line.
Files here are committed with the rest of the project and reach the shared
branch only through a merge.
`

func New(root string) (*Service, error) {
	// Absolute, because git-http-backend runs as CGI from its own directory
	// and would read a relative GIT_PROJECT_ROOT against that.
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, err
	}
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return nil, fmt.Errorf("git --exec-path: %w", err)
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		return nil, fmt.Errorf("git-http-backend: %w", err)
	}
	hook, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("finding the garth binary for the hooks: %w", err)
	}
	return &Service{Root: root, backend: backend, Hook: hook}, nil
}

func (s *Service) path(id string) string { return filepath.Join(s.Root, id+".git") }

func run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func identity(name, email string) []string {
	return []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
}

// installHook writes the hooks and has git log every branch update, so a
// forced push can be undone from the reflog.
func (s *Service) installHook(id string) error {
	for name, body := range map[string]string{"pre-receive": preReceive, "post-receive": postReceive} {
		if err := os.WriteFile(filepath.Join(s.path(id), "hooks", name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	_, err := run(context.Background(), s.path(id), nil, "config", "core.logAllRefUpdates", "true")
	return err
}

// Create makes a new hosted repo seeded with AGENTS.md and memory/.
func (s *Service) Create(ctx context.Context, id, name, author string, starter ...string) (string, error) {
	if len(starter) > 0 && starter[0] != "" && !validStarter(starter[0]) {
		return "", fmt.Errorf("no starter is called %q", starter[0])
	}
	repo := s.path(id)
	if _, err := run(ctx, "", nil, "init", "--bare", "-q", "-b", "main", repo); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "garth-seed-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	id2 := identity(author, author+"@garth.local")
	if _, err := run(ctx, "", nil, "clone", "-q", repo, tmp); err != nil {
		return "", err
	}
	files := map[string]string{
		"AGENTS.md":           fmt.Sprintf(agentsTemplate, name),
		"memory/README.md":    memoryReadme,
		".pi/skills/.gitkeep": "",
	}
	if len(starter) > 0 && starter[0] != "" {
		for p, body := range starterFiles(starter[0], name) {
			if p == "AGENTS.toft.md" {
				files["AGENTS.md"] += body
				continue
			}
			files[p] = body
		}
	}
	for p, body := range files {
		full := filepath.Join(tmp, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	if _, err := run(ctx, tmp, id2, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := run(ctx, tmp, id2, "commit", "-q", "-m", "Create project"); err != nil {
		return "", err
	}
	if _, err := run(ctx, tmp, id2, "push", "-q", "origin", "HEAD:refs/heads/main"); err != nil {
		return "", err
	}
	return "main", s.installHook(id)
}

// Remote is how the control plane's own git reaches an upstream: through
// Proxy (the egress proxy's outbound side, which refuses private
// addresses), over https only, never following a redirect, as User/Token
// when set.
type Remote struct {
	Proxy       string
	User, Token string
}

// ErrEmptyUpstream refuses an upstream with no commits on its default branch.
var ErrEmptyUpstream = errors.New("the upstream has no commits on its default branch; push one there first, or create the project here")

// ErrNotHTTPS refuses an upstream that isn't https://.
var ErrNotHTTPS = errors.New("the control plane reaches git upstreams over https:// only")

func (rm Remote) env() []string {
	cfg := [][2]string{{"http.followRedirects", "false"}}
	if rm.Proxy != "" {
		cfg = append(cfg, [2]string{"http.proxy", rm.Proxy})
	}
	if rm.Token != "" {
		hdr := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(firstNonEmpty(rm.User, "x-access-token")+":"+rm.Token))
		cfg = append(cfg, [2]string{"http.extraHeader", hdr})
	}
	// No ssh, file, ext or plain http, whatever the URL or a submodule says,
	// and no SSH identity the control plane happens to have.
	env := []string{"GIT_ALLOW_PROTOCOL=https", "GIT_SSH_COMMAND=false", "GIT_PROTOCOL_FROM_USER=0", fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(cfg))}
	for i, kv := range cfg {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return env
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// Import clones an upstream repo as this project's bare repo and returns its
// default branch.
func (s *Service) Import(ctx context.Context, id, url string, rm Remote) (string, error) {
	if !strings.HasPrefix(url, "https://") {
		return "", ErrNotHTTPS
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	repo := s.path(id)
	if _, err := run(ctx, "", rm.env(), "clone", "--bare", "-q", url, repo); err != nil {
		os.RemoveAll(repo)
		return "", err
	}
	// Not --short: a branch sharing its name with a tag would come back as
	// heads/<name>.
	head, err := run(ctx, repo, nil, "symbolic-ref", "HEAD")
	head = strings.TrimPrefix(head, "refs/heads/")
	if err != nil || head == "" || !ValidRef(head) {
		head = "main"
	}
	// An empty upstream has no default branch to merge into, ever.
	if _, err := run(ctx, repo, nil, "rev-parse", "--verify", "-q", "refs/heads/"+head+"^{commit}"); err != nil {
		os.RemoveAll(repo)
		return "", ErrEmptyUpstream
	}
	return head, s.installHook(id)
}

func isHash(h string) bool {
	if len(h) != 40 && len(h) != 64 {
		return false
	}
	for _, c := range h {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *Service) Remove(id string) error { return os.RemoveAll(s.path(id)) }

type Commit struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	When    string `json:"when"`
	Subject string `json:"subject"`
}

// Log returns recent commits on a ref.
func (s *Service) Log(ctx context.Context, id, ref string, n int) ([]Commit, error) {
	out, err := run(ctx, s.path(id), nil, "log", "-n", fmt.Sprint(n), "--format=%h%x1f%an%x1f%cr%x1f%s", "refs/heads/"+ref, "--")
	if err != nil {
		return nil, err
	}
	var cs []Commit
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) == 4 {
			cs = append(cs, Commit{f[0], f[1], f[2], f[3]})
		}
	}
	return cs, nil
}

type MergeResult struct {
	Status    string   `json:"status"` // up_to_date | fast_forward | merged | conflict | no_branch
	Commit    string   `json:"commit,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
}

// BranchHead is the commit a branch points at now ("" when it doesn't exist).
func (s *Service) BranchHead(ctx context.Context, id, branch string) string {
	if !ValidRef(branch) {
		return ""
	}
	head, err := run(ctx, s.path(id), nil, "rev-parse", "--verify", "-q", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return ""
	}
	return head
}

// Merge brings branch into base inside the bare repo, without a worktree.
func (s *Service) Merge(ctx context.Context, id, base, branch, name, email string) (MergeResult, error) {
	return s.MergeAt(ctx, id, base, branch, s.BranchHead(ctx, id, branch), name, email)
}

// MergeAt brings commit head — branch as it was when it was checked — into
// base. A push to branch since then is not merged.
func (s *Service) MergeAt(ctx context.Context, id, base, branch, head, name, email string) (MergeResult, error) {
	l := s.lock(id)
	l.RLock()
	defer l.RUnlock()
	repo := s.path(id)
	if head == "" || !isHash(head) {
		return MergeResult{Status: "no_branch"}, nil
	}
	tip, err := run(ctx, repo, nil, "rev-parse", "refs/heads/"+base)
	if err != nil {
		return MergeResult{}, err
	}
	if _, err := run(ctx, repo, nil, "merge-base", "--is-ancestor", head, tip); err == nil {
		return MergeResult{Status: "up_to_date"}, nil
	}
	if _, err := run(ctx, repo, nil, "merge-base", "--is-ancestor", tip, head); err == nil {
		if _, err := run(ctx, repo, nil, "update-ref", "refs/heads/"+base, head, tip); err != nil {
			return MergeResult{}, err
		}
		return MergeResult{Status: "fast_forward", Commit: head[:12]}, nil
	}
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", "--name-only", tip, head)
	cmd.Dir = repo
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			// With --name-only the conflicted paths follow the tree id, up to
			// the blank line that starts the informational messages.
			var files []string
			for _, l := range lines[1:] {
				if l == "" {
					break
				}
				files = append(files, l)
			}
			return MergeResult{Status: "conflict", Conflicts: files}, nil
		}
		return MergeResult{}, fmt.Errorf("merge-tree: %w", err)
	}
	tree := lines[0]
	commit, err := run(ctx, repo, identity(name, email), "commit-tree", tree, "-p", tip, "-p", head, "-m", "Merge "+branch)
	if err != nil {
		return MergeResult{}, err
	}
	if _, err := run(ctx, repo, nil, "update-ref", "refs/heads/"+base, commit, tip); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{Status: "merged", Commit: commit[:12]}, nil
}

// Handler serves smart HTTP for one project. rules are what a push may do
// (checked by the hooks); rules.SessionID is the only session whose WIP refs
// it can see. remoteUser names the pusher for the backend, which enables
// receive-pack only when REMOTE_USER is present.
func (s *Service) Handler(id, remoteUser string, rules PushRules) http.Handler {
	env := append([]string{
		"GIT_PROJECT_ROOT=" + s.Root,
		"GIT_HTTP_EXPORT_ALL=1",
		"REMOTE_USER=" + remoteUser,
	}, rules.env(s.Hook)...)
	// Every WIP ref is hidden but the session's own: a teammate's pod can't
	// fetch your unsaved work or your conversation.
	cfg := [][2]string{
		{"uploadpack.hideRefs", "refs/garth/"},
		{"receive.hideRefs", "refs/garth/"},
		{"receive.maxInputSize", fmt.Sprint(MaxPush)},
		{"uploadpack.allowAnySHA1InWant", "false"},
		// hideRefs binds only the smart protocol: without this a plain GET
		// of objects/info/packs and the pack files downloads every object,
		// teammates' work in progress included.
		{"http.getanyfile", "false"},
	}
	if rules.SessionID != "" {
		p := WIPPrefix(rules.SessionID)
		cfg = append(cfg, [2]string{"uploadpack.hideRefs", "!" + p}, [2]string{"receive.hideRefs", "!" + p})
	}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(cfg)))
	for i, kv := range cfg {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	h := &cgi.Handler{Path: s.backend, Root: "/git", Env: env}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			h.ServeHTTP(w, r)
			return
		}
		// git sends a body over http.postBuffer (1 MiB) chunked, and the
		// CGI handler refuses a chunked body: spool it, up to MaxPush, so
		// it has a length.
		if r.ContentLength < 0 || len(r.TransferEncoding) > 0 {
			f, n, err := spool(r.Body, MaxPush)
			if f != nil {
				defer func() { f.Close(); os.Remove(f.Name()) }()
			}
			if errors.Is(err, errTooLarge) {
				http.Error(w, fmt.Sprintf("garth: a push may send at most %d MB", MaxPush>>20), http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil {
				http.Error(w, "garth: reading the request: "+err.Error(), http.StatusBadRequest)
				return
			}
			r = r.Clone(r.Context())
			r.Body, r.ContentLength, r.TransferEncoding = f, n, nil
			r.Header.Del("Transfer-Encoding")
		}
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			l := s.lock(id)
			l.RLock()
			defer l.RUnlock()
		}
		h.ServeHTTP(w, r)
	})
}

var errTooLarge = errors.New("request body too large")

// spool copies body to a temporary file, refusing more than max bytes, and
// returns the file rewound with its length.
func spool(body io.Reader, max int64) (*os.File, int64, error) {
	f, err := os.CreateTemp("", "garth-push-")
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(f, io.LimitReader(body, max+1))
	if err == nil && n > max {
		err = errTooLarge
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	return f, n, err
}

// Size is what the repository holds on disk, in bytes: loose objects and
// packs, garbage included.
func (s *Service) Size(ctx context.Context, id string) (int64, error) {
	out, err := run(ctx, s.path(id), nil, "count-objects", "-v")
	if err != nil {
		return 0, err
	}
	var kib int64
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, ": ")
		if k == "size" || k == "size-pack" || k == "size-garbage" {
			var n int64
			fmt.Sscan(v, &n)
			kib += n
		}
	}
	return kib << 10, nil
}

// Compact drops what no ref reaches (replaced snapshots, refused pushes).
func (s *Service) Compact(ctx context.Context, id string) error {
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()
	_, err := run(ctx, s.path(id), nil, "gc", "--prune=now", "--quiet")
	return err
}

// DropWIP deletes a session's WIP refs and lets git reclaim their objects.
func (s *Service) DropWIP(ctx context.Context, id, sessionID string) error {
	// The project may be gone already (deleted as its last session ended).
	if _, err := os.Stat(s.path(id)); err != nil {
		return nil
	}
	p := WIPPrefix(sessionID)
	for _, r := range []string{p + "tree", p + "pi"} {
		_, _ = run(ctx, s.path(id), nil, "update-ref", "-d", r)
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()
	_, err := run(ctx, s.path(id), nil, "gc", "--prune=now", "--quiet")
	return err
}

// KeepWIP puts a session's saved work that its branch doesn't already hold
// on a branch of its own, <branch>-unpushed, so it outlives the session:
// uncommitted changes and commits that were never pushed. It returns that
// branch, or "" when there was nothing the branch lacks.
func (s *Service) KeepWIP(ctx context.Context, id, sessionID, branch string) (string, error) {
	if !ValidRef(branch) {
		return "", fmt.Errorf("bad branch %q", branch)
	}
	dir := s.path(id)
	wip, err := run(ctx, dir, nil, "rev-parse", "-q", "--verify", WIPPrefix(sessionID)+"tree^{commit}")
	if err != nil || wip == "" {
		return "", nil
	}
	// The snapshot is a commit on the pod's HEAD; nothing is lost when its
	// tree is HEAD's and HEAD is on the branch already.
	if parent, err := run(ctx, dir, nil, "rev-parse", "-q", "--verify", wip+"^1"); err == nil && parent != "" {
		if _, err := run(ctx, dir, nil, "diff-tree", "--quiet", parent, wip); err == nil {
			if head := s.BranchHead(ctx, id, branch); head != "" {
				if _, err := run(ctx, dir, nil, "merge-base", "--is-ancestor", parent, head); err == nil {
					return "", nil
				}
			}
		}
	}
	keep := branch + "-unpushed"
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()
	if _, err := run(ctx, dir, nil, "update-ref", "refs/heads/"+keep, wip); err != nil {
		return "", err
	}
	return keep, nil
}

// DeleteBranch removes a branch; one that isn't there is no error.
func (s *Service) DeleteBranch(ctx context.Context, id, branch string) error {
	if !ValidRef(branch) {
		return fmt.Errorf("bad branch %q", branch)
	}
	l := s.lock(id)
	l.Lock()
	defer l.Unlock()
	if _, err := run(ctx, s.path(id), nil, "rev-parse", "-q", "--verify", "refs/heads/"+branch); err != nil {
		return nil
	}
	_, err := run(ctx, s.path(id), nil, "update-ref", "-d", "refs/heads/"+branch)
	return err
}

// HasWIP says whether a session has saved work.
func (s *Service) HasWIP(ctx context.Context, id, sessionID string) (time.Time, bool) {
	out, err := run(ctx, s.path(id), nil, "log", "-1", "--format=%ct", WIPPrefix(sessionID)+"tree", "--")
	if err != nil || out == "" {
		return time.Time{}, false
	}
	var ts int64
	fmt.Sscan(out, &ts)
	return time.Unix(ts, 0), true
}

// EnsureHook (re)installs the pre-receive hook, for repos made before it changed.
func (s *Service) EnsureHook(id string) error { return s.installHook(id) }

// PushUpstream pushes a branch from the project's repo to its upstream,
// as rm says. The credential goes to git in its environment (an extra
// header), never into a URL or a file.
func (s *Service) PushUpstream(ctx context.Context, id, upstream, branch string, rm Remote) error {
	if !ValidRef(branch) {
		return ErrBadRef
	}
	if !strings.HasPrefix(upstream, "https://") {
		return ErrNotHTTPS
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ref := "refs/heads/" + branch
	_, err := run(ctx, s.path(id), rm.env(), "push", "-q", upstream, ref+":"+ref)
	return err
}

// PushUpstreamTo pushes one commit of the project's repo onto a branch of
// its upstream, as rm says: Fix with Garth's Ship, which puts a session's
// head onto the branch an app deploys from. Never forced — a branch that
// moved since is refused by the host as non-fast-forward, and so is anything
// the host's own rules for the person refuse.
func (s *Service) PushUpstreamTo(ctx context.Context, id, upstream, head, branch string, rm Remote) error {
	if !ValidRef(branch) || !isHash(head) {
		return ErrBadRef
	}
	if !strings.HasPrefix(upstream, "https://") {
		return ErrNotHTTPS
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	l := s.lock(id)
	l.RLock()
	defer l.RUnlock()
	_, err := run(ctx, s.path(id), rm.env(), "push", "-q", upstream, head+":refs/heads/"+branch)
	return err
}

// IsNonFastForward says whether a push failed because the branch has commits
// the pushed one doesn't: somebody pushed to it since.
func IsNonFastForward(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	return strings.Contains(m, "non-fast-forward") || strings.Contains(m, "fetch first") || strings.Contains(m, "[rejected]")
}

// IsAncestor says whether commit a is on b's history (or is b).
func (s *Service) IsAncestor(ctx context.Context, id, a, b string) bool {
	if !isHash(a) || !isHash(b) {
		return false
	}
	_, err := run(ctx, s.path(id), nil, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// FetchUpstream updates refs in the project's repo from its upstream, as rm
// says: specs are git refspecs (src:dst, + to force).
func (s *Service) FetchUpstream(ctx context.Context, id, upstream string, specs []string, rm Remote) error {
	if !strings.HasPrefix(upstream, "https://") {
		return ErrNotHTTPS
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	l := s.lock(id)
	l.RLock()
	defer l.RUnlock()
	_, err := run(ctx, s.path(id), rm.env(), append([]string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", upstream}, specs...)...)
	return err
}
