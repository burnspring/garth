package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

// refParam is ?ref=, defaulting to the project's default branch.
func refParam(r *http.Request, p store.Project) string {
	if ref := r.URL.Query().Get("ref"); ref != "" {
		return ref
	}
	return p.DefaultBranch
}

func browseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gitsvc.ErrBadRef), errors.Is(err, gitsvc.ErrBadPath):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, gitsvc.ErrNoPath):
		fail(w, http.StatusNotFound, err.Error())
	default:
		internal(w, err)
	}
}

func (s *Server) projectTree(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	es, err := s.git.Tree(r.Context(), p.ID, refParam(r, p), r.URL.Query().Get("path"))
	if err != nil {
		browseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, es)
}

func (s *Server) projectBlob(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	b, err := s.git.ReadBlob(r.Context(), p.ID, refParam(r, p), r.URL.Query().Get("path"))
	if err != nil {
		browseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// projectArchive downloads a branch as a zip.
func (s *Server) projectArchive(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	ref := refParam(r, p)
	if !gitsvc.ValidRef(ref) {
		browseError(w, gitsvc.ErrBadRef)
		return
	}
	if !s.git.HasBranch(r.Context(), p.ID, ref) {
		browseError(w, gitsvc.ErrNoPath)
		return
	}
	name := archiveName(p.Name)
	file := name
	if ref != p.DefaultBranch {
		file += "-" + archiveName(ref)
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+file+`.zip"`)
	if err := s.git.Archive(r.Context(), p.ID, ref, name, w); err != nil {
		slog.Warn("archive", "project", p.ID, "ref", ref, "err", err)
	}
}

// archiveName is s with anything but letters, digits, '.', '_' and '-' as '-'.
func archiveName(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			b[i] = '-'
		}
	}
	if out := strings.Trim(string(b), "-."); out != "" {
		return out
	}
	return "project"
}

func (s *Server) projectBranches(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.project(w, r, u)
	if !ok {
		return
	}
	bs, err := s.git.Branches(r.Context(), p.ID, p.DefaultBranch)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bs)
}
