package gitsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrBadRef and ErrBadPath refuse names a caller must not pass to git.
var (
	ErrBadRef  = errors.New("not a branch name")
	ErrBadPath = errors.New("not a path in the repository")
	ErrNoPath  = errors.New("no such file or folder")
)

// ValidRef accepts a branch name git would, and nothing that could be read
// as an option or reach outside refs/heads.
func ValidRef(ref string) bool {
	if ref == "" || len(ref) > 200 || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") ||
		strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.HasSuffix(ref, ".lock") {
		return false
	}
	for _, c := range ref {
		if c < 0x21 || c == 0x7f || strings.ContainsRune(`~^:?*[\`, c) {
			return false
		}
	}
	return true
}

// cleanPath turns a path from the browser into one inside the tree: no
// leading slash, no "..", "" for the root.
func cleanPath(p string) (string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(p, "\x00") {
		return "", ErrBadPath
	}
	return c, nil
}

type Entry struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Type     string     `json:"type"` // file | dir
	Size     *int64     `json:"size,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
}

// Tree lists one folder of a branch, folders first.
func (s *Service) Tree(ctx context.Context, id, ref, dir string) ([]Entry, error) {
	if !ValidRef(ref) {
		return nil, ErrBadRef
	}
	dir, err := cleanPath(dir)
	if err != nil {
		return nil, err
	}
	spec := "refs/heads/" + ref
	if dir != "" {
		spec += ":" + dir
	}
	// Check the folder exists and is one.
	if t, err := run(ctx, s.path(id), nil, "cat-file", "-t", spec); err != nil || (dir != "" && t != "tree") {
		return nil, ErrNoPath
	}
	out, err := run(ctx, s.path(id), nil, "ls-tree", "-l", "-z", spec)
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	for _, rec := range strings.Split(out, "\x00") {
		// <mode> SP <type> SP <object> SP+ <size> TAB <name>
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 4 {
			continue
		}
		e := Entry{Name: name, Path: strings.TrimPrefix(dir+"/"+name, "/")}
		switch f[1] {
		case "tree":
			e.Type = "dir"
		case "blob":
			e.Type = "file"
			if n, err := strconv.ParseInt(f[3], 10, 64); err == nil {
				e.Size = &n
			}
		default: // a submodule: shown as a folder you can't open
			e.Type = "dir"
		}
		entries = append(entries, e)
	}
	s.lastChanged(ctx, id, spec[:len("refs/heads/"+ref)], dir, entries)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

// lastChanged fills each entry's Modified with the time of the last commit
// that touched it, from one walk of recent history (the last 500 commits:
// anything older shows no date rather than costing a full walk).
func (s *Service) lastChanged(ctx context.Context, id, ref, dir string, entries []Entry) {
	if len(entries) == 0 {
		return
	}
	want := map[string]*Entry{}
	for i := range entries {
		want[entries[i].Path] = &entries[i]
	}
	args := []string{"log", "-n", "500", "--format=%x00%ct", "--name-only", "--no-renames", ref, "--"}
	if dir != "" {
		args = append(args, dir)
	}
	out, err := run(ctx, s.path(id), nil, args...)
	if err != nil {
		return
	}
	var when time.Time
	left := len(want)
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "\x00") {
			if ts, err := strconv.ParseInt(line[1:], 10, 64); err == nil {
				when = time.Unix(ts, 0)
			}
			continue
		}
		if line == "" {
			continue
		}
		// The entry this path falls under: itself, or the folder it is in.
		rel := strings.TrimPrefix(line, dir+"/")
		if dir == "" {
			rel = line
		}
		top, _, _ := strings.Cut(rel, "/")
		key := strings.TrimPrefix(dir+"/"+top, "/")
		if e, ok := want[key]; ok && e.Modified == nil {
			t := when
			e.Modified = &t
			if left--; left == 0 {
				return
			}
		}
	}
}

type Blob struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// MaxBlobText is how much of a text file the browser is sent.
const MaxBlobText = 1 << 20

// ReadBlob returns a file on a branch: its text if it is text, up to
// MaxBlobText bytes, or only its size if it is binary.
func (s *Service) ReadBlob(ctx context.Context, id, ref, file string) (Blob, error) {
	if !ValidRef(ref) {
		return Blob{}, ErrBadRef
	}
	file, err := cleanPath(file)
	if err != nil || file == "" {
		return Blob{}, ErrBadPath
	}
	spec := "refs/heads/" + ref + ":" + file
	if t, err := run(ctx, s.path(id), nil, "cat-file", "-t", spec); err != nil || t != "blob" {
		return Blob{}, ErrNoPath
	}
	sizeStr, err := run(ctx, s.path(id), nil, "cat-file", "-s", spec)
	if err != nil {
		return Blob{}, err
	}
	size, _ := strconv.ParseInt(sizeStr, 10, 64)
	b := Blob{Path: file, Size: size}
	cmd := exec.CommandContext(ctx, "git", "cat-file", "blob", spec)
	cmd.Dir = s.path(id)
	var buf bytes.Buffer
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return b, err
	}
	if err := cmd.Start(); err != nil {
		return b, err
	}
	_, _ = buf.ReadFrom(io.LimitReader(pipe, MaxBlobText+1))
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	data := buf.Bytes()
	if IsBinary(data) {
		b.Binary = true
		return b, nil
	}
	if len(data) > MaxBlobText {
		data, b.Truncated = data[:MaxBlobText], true
	}
	b.Text = string(data)
	return b, nil
}

// IsBinary is git's own test: a NUL in the first 8000 bytes.
func IsBinary(data []byte) bool {
	n := min(len(data), 8000)
	return bytes.IndexByte(data[:n], 0) >= 0
}

type Branch struct {
	Name    string    `json:"name"`
	Default bool      `json:"default"`
	Updated time.Time `json:"updated"`
}

// Branches lists refs/heads only: the WIP refs under refs/garth are
// never shown, as hideRefs never serves them to anyone but their session.
func (s *Service) Branches(ctx context.Context, id, def string) ([]Branch, error) {
	out, err := run(ctx, s.path(id), nil, "for-each-ref", "--sort=-committerdate", "--format=%(refname)%09%(committerdate:unix)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	bs := []Branch{}
	for _, line := range strings.Split(out, "\n") {
		ref, ts, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		// Not refname:short, which gives heads/<name> when a tag shares it.
		name := strings.TrimPrefix(ref, "refs/heads/")
		n, _ := strconv.ParseInt(ts, 10, 64)
		bs = append(bs, Branch{Name: name, Default: name == def, Updated: time.Unix(n, 0)})
	}
	sort.SliceStable(bs, func(i, j int) bool { return bs[i].Default && !bs[j].Default })
	return bs, nil
}

// HasBranch says whether refs/heads/<ref> exists.
func (s *Service) HasBranch(ctx context.Context, id, ref string) bool {
	if !ValidRef(ref) {
		return false
	}
	_, err := run(ctx, s.path(id), nil, "rev-parse", "--verify", "-q", "refs/heads/"+ref)
	return err == nil
}

// SetDefaultBranch points the repository's HEAD at ref.
func (s *Service) SetDefaultBranch(ctx context.Context, id, ref string) error {
	if !s.HasBranch(ctx, id, ref) {
		return fmt.Errorf("%w: %s", ErrNoPath, ref)
	}
	_, err := run(ctx, s.path(id), nil, "symbolic-ref", "HEAD", "refs/heads/"+ref)
	return err
}

// Archive writes a branch as a zip, every file under prefix/.
func (s *Service) Archive(ctx context.Context, id, ref, prefix string, w io.Writer) error {
	if !ValidRef(ref) {
		return ErrBadRef
	}
	if !s.HasBranch(ctx, id, ref) {
		return ErrNoPath
	}
	cmd := exec.CommandContext(ctx, "git", "archive", "--format=zip", "--prefix="+prefix+"/", "refs/heads/"+ref)
	cmd.Dir = s.path(id)
	cmd.Stdout = w
	return cmd.Run()
}
