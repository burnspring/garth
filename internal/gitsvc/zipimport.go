package gitsvc

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// A zip upload's limits: what is read off the wire, what it may unpack to,
// and how many files. The unpacked limit is checked against bytes actually
// written, not the sizes the archive claims.
const (
	MaxZipUpload   = 256 << 20
	MaxZipUnpacked = 1 << 30
	MaxZipFiles    = 50000
)

// ZipError is what makes an archive unusable, in words for the person who
// uploaded it.
type ZipError struct{ Msg string }

func (e *ZipError) Error() string { return e.Msg }

func zipErr(format string, a ...any) error { return &ZipError{fmt.Sprintf(format, a...)} }

// CreateFromZip makes a new hosted repo whose first commit is the archive's
// files. A single top-level folder is taken off, .git/ folders and macOS
// clutter are left out, and AGENTS.md, memory/ and .pi/skills/ are added
// where the archive has none. Links and paths that leave the folder refuse
// the whole archive.
func (s *Service) CreateFromZip(ctx context.Context, id, name, author string, zr *zip.Reader) (string, error) {
	files, prefix, err := zipEntries(zr)
	if err != nil {
		return "", err
	}
	repo := s.path(id)
	if _, err := run(ctx, "", nil, "init", "--bare", "-q", "-b", "main", repo); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "garth-zip-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if _, err := run(ctx, "", nil, "clone", "-q", repo, tmp); err != nil {
		return "", err
	}
	var written int64
	for _, f := range files {
		rel := strings.TrimPrefix(f.Name, prefix)
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		mode := os.FileMode(0o644)
		if f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		n, err := unpack(f, full, mode, MaxZipUnpacked-written)
		if err != nil {
			return "", err
		}
		written += n
	}
	defaults := map[string]string{
		"AGENTS.md":           fmt.Sprintf(agentsTemplate, name),
		"memory/README.md":    memoryReadme,
		".pi/skills/.gitkeep": "",
	}
	for p, body := range defaults {
		full := filepath.Join(tmp, p)
		if p == ".pi/skills/.gitkeep" {
			if _, err := os.Stat(filepath.Dir(full)); err == nil {
				continue
			}
		} else if _, err := os.Stat(full); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	id2 := identity(author, author+"@garth.local")
	if _, err := run(ctx, tmp, id2, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := run(ctx, tmp, id2, "commit", "-q", "-m", "Import from a .zip"); err != nil {
		return "", err
	}
	if _, err := run(ctx, tmp, id2, "push", "-q", "origin", "HEAD:refs/heads/main"); err != nil {
		return "", err
	}
	return "main", s.installHook(id)
}

// zipEntries is the archive's files to unpack, checked, and the top-level
// folder to take off their names ("" when there isn't exactly one).
func zipEntries(zr *zip.Reader) ([]*zip.File, string, error) {
	var files []*zip.File
	for _, f := range zr.File {
		name := f.Name
		if strings.Contains(name, `\`) {
			name = strings.ReplaceAll(name, `\`, "/")
			f.Name = name
		}
		clean := path.Clean("/" + name)[1:]
		if strings.HasPrefix(name, "/") || clean != strings.TrimSuffix(name, "/") || clean == "" && !f.FileInfo().IsDir() {
			return nil, "", zipErr("%s: a path in the archive leaves its folder", f.Name)
		}
		if skipZipPath(clean) {
			continue
		}
		m := f.Mode()
		if m&os.ModeSymlink != 0 {
			return nil, "", zipErr("%s: the archive holds a link; only files and folders can be imported", f.Name)
		}
		if m.IsDir() || strings.HasSuffix(name, "/") {
			continue
		}
		if !m.IsRegular() {
			return nil, "", zipErr("%s: only files and folders can be imported", f.Name)
		}
		files = append(files, f)
		if len(files) > MaxZipFiles {
			return nil, "", zipErr("the archive has more than %d files", MaxZipFiles)
		}
	}
	if len(files) == 0 {
		return nil, "", zipErr("the archive has no files")
	}
	// One folder holding everything, as zipping a folder makes: take it off.
	top, _, ok := strings.Cut(files[0].Name, "/")
	for _, f := range files {
		t, _, nested := strings.Cut(f.Name, "/")
		if !nested || t != top {
			ok = false
			break
		}
	}
	if ok {
		return files, top + "/", nil
	}
	return files, "", nil
}

// skipZipPath leaves out what an archive carries by accident: a .git
// folder (the project's history starts here), and macOS's clutter.
func skipZipPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" || seg == "__MACOSX" || seg == ".DS_Store" {
			return true
		}
	}
	return false
}

func unpack(f *zip.File, dst string, mode os.FileMode, room int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, zipErr("%s: %v", f.Name, err)
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		if os.IsExist(err) {
			return 0, zipErr("%s: the archive has this file twice", f.Name)
		}
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, room+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, zipErr("%s: %v", f.Name, err)
	}
	if n > room {
		return n, zipErr("the archive unpacks to more than %d MB", MaxZipUnpacked>>20)
	}
	return n, nil
}
