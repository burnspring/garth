package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/store"
)

func (s *Server) createProject(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Name     string     `json:"name"`
		Upstream string     `json:"upstream_url"`
		Members  []memberIn `json:"members"`
		// Starter seeds a new project with a working Toft app (python,
		// node, go or r); not with an upstream.
		Starter string `json:"starter"`
	}
	// With a .zip, the request is multipart: the fields above as JSON in
	// "project", the archive in "zip".
	var zr *zip.Reader
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		var ok bool
		if zr, ok = s.readZipUpload(w, r, &in); !ok {
			return
		}
	} else if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		fail(w, http.StatusBadRequest, "a project needs a name of at most 80 characters")
		return
	}
	in.Upstream = strings.TrimSpace(in.Upstream)
	if hasUserinfo(in.Upstream) {
		// It would be stored, shown to every member, logged and audited.
		fail(w, http.StatusBadRequest, "leave the credential out of the upstream URL; connect the git host instead (Your profile → Connections)")
		return
	}
	if in.Upstream != "" {
		// Over https only: an ssh:// or git@ address for a connected git host
		// becomes its https one, fetched with the person's connection.
		u, ok := s.httpsUpstream(r.Context(), in.Upstream)
		if !ok {
			fail(w, http.StatusBadRequest, "an upstream is an https:// URL (ssh:// and git@ work only for a connected git host; see Your profile → Connections)")
			return
		}
		in.Upstream = u
	}
	if in.Upstream != "" {
		if ok, why := s.sourceAllowed(r.Context(), in.Upstream); !ok {
			fail(w, http.StatusForbidden, why)
			return
		}
	}
	if in.Starter != "" && in.Upstream != "" || zr != nil && (in.Starter != "" || in.Upstream != "") {
		fail(w, http.StatusBadRequest, "a project starts from one of a starter, an upstream or a .zip")
		return
	}
	if zr != nil {
		if ok, why := s.zipAllowed(r.Context()); !ok {
			fail(w, http.StatusForbidden, why)
			return
		}
	}
	members, err := toMembers(in.Members)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	id := randomID(6)
	var branch string
	switch {
	case in.Upstream != "":
		branch, err = s.importUpstream(r.Context(), id, in.Upstream, u.ID)
	case zr != nil:
		branch, err = s.git.CreateFromZip(r.Context(), id, in.Name, u.Username, zr)
	default:
		branch, err = s.git.Create(r.Context(), id, in.Name, u.Username, in.Starter)
	}
	if err != nil {
		s.git.Remove(id)
		fail(w, http.StatusBadRequest, "could not create the repository: "+err.Error())
		return
	}
	p := store.Project{ID: id, Name: in.Name, OwnerID: u.ID, UpstreamURL: in.Upstream, DefaultBranch: branch}
	if err := s.store.CreateProject(r.Context(), p); err != nil {
		s.git.Remove(id)
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.SetMembers(r.Context(), id, u.ID, members, u.Username); err != nil {
		// Refused as a whole: no project is left behind without its shares.
		if derr := s.store.DeleteProject(r.Context(), id); derr != nil {
			slog.Error("undo project create", "project", id, "err", derr)
		}
		s.git.Remove(id)
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// With private projects off, every new project is shared with everyone.
	if !s.policies(r.Context()).AllowPrivateProjects {
		_ = s.store.JoinEveryone(r.Context(), u.ID)
		if err := s.store.SetProjectGroups(r.Context(), id, []store.GroupGrant{{GroupID: store.EveryoneGroup, Role: store.RoleEditor}}); err != nil {
			slog.Error("share with everyone", "project", id, "err", err)
		}
	}
	slog.Info("project created", "id", id, "owner", u.Username, "upstream", in.Upstream)
	detail := "hosted here"
	if in.Starter != "" {
		detail = "from the " + in.Starter + " starter"
	}
	if in.Upstream != "" {
		detail = "imported from " + in.Upstream
	}
	if zr != nil {
		detail = "imported from a .zip"
	}
	s.audit(r, u, "project.create", in.Name, detail)
	p, _ = s.store.ProjectFor(r.Context(), id, u.ID)
	writeJSON(w, http.StatusCreated, p)
}

// readZipUpload reads a multipart create: the project's fields from
// "project" into in, and the archive from "zip", held in memory (it is at
// most gitsvc.MaxZipUpload).
func (s *Server) readZipUpload(w http.ResponseWriter, r *http.Request, in any) (*zip.Reader, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, gitsvc.MaxZipUpload+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusBadRequest, "bad request: "+err.Error())
		return nil, false
	}
	var data []byte
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				fail(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the .zip may be at most %d MB", gitsvc.MaxZipUpload>>20))
			} else {
				fail(w, http.StatusBadRequest, "bad request: "+err.Error())
			}
			return nil, false
		}
		switch part.FormName() {
		case "project":
			if err := json.NewDecoder(io.LimitReader(part, 1<<20)).Decode(in); err != nil {
				fail(w, http.StatusBadRequest, "bad request: "+err.Error())
				return nil, false
			}
		case "zip":
			data, err = io.ReadAll(io.LimitReader(part, gitsvc.MaxZipUpload+1))
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) || len(data) > gitsvc.MaxZipUpload {
				fail(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the .zip may be at most %d MB", gitsvc.MaxZipUpload>>20))
				return nil, false
			}
			if err != nil {
				fail(w, http.StatusBadRequest, "bad request: "+err.Error())
				return nil, false
			}
		}
		part.Close()
	}
	if data == nil {
		fail(w, http.StatusBadRequest, "attach the .zip as \"zip\"")
		return nil, false
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		fail(w, http.StatusBadRequest, "that file isn’t a .zip archive")
		return nil, false
	}
	return zr, true
}

// zipAllowed says whether code may come in as a .zip: unless importing is
// turned off. The trusted sources list doesn't apply; it guards which git
// remotes are pulled from, and a .zip is the person's own files, which they
// could as well paste into a session.
func (s *Server) zipAllowed(ctx context.Context) (bool, string) {
	if !s.policies(ctx).AllowImports || s.sourcePolicy(ctx).Mode == "off" {
		return false, "importing is turned off here"
	}
	return true, ""
}

// hasUserinfo says whether an https:// upstream URL carries a user or
// password (https://user:token@host/...).
func hasUserinfo(raw string) bool {
	rest, ok := strings.CutPrefix(raw, "https://")
	if !ok {
		return false
	}
	authority, _, _ := strings.Cut(rest, "/")
	pu, err := url.Parse(raw)
	return strings.Contains(authority, "@") || err == nil && pu.User != nil
}

// archiveProject puts a project away: still readable by everyone with
// access, no new sessions, out of the project list. The owner's or an
// administrator's; refused while a session on it is live.
func (s *Server) archiveProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	if s.isPolicyProject(r.Context(), p.ID) {
		fail(w, http.StatusConflict, "this is the org policy project; pick another or clear it under Admin → Settings first")
		return
	}
	if live, err := s.store.LiveSessions(r.Context()); err == nil {
		for _, x := range live {
			if x.ProjectID == p.ID && x.State != store.SessionPaused {
				fail(w, http.StatusConflict, "a session on it is running; it can be archived once that ends")
				return
			}
		}
	}
	if err := s.store.SetArchived(r.Context(), p.ID, true); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "project.archive", p.Name, "")
	p, _ = s.store.Project(r.Context(), p.ID)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) unarchiveProject(w http.ResponseWriter, r *http.Request, u store.User) {
	p, ok := s.managed(w, r, u)
	if !ok {
		return
	}
	if err := s.store.SetArchived(r.Context(), p.ID, false); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "project.unarchive", p.Name, "")
	p, _ = s.store.Project(r.Context(), p.ID)
	writeJSON(w, http.StatusOK, p)
}

// staleAfter is when Admin -> Projects calls a project idle.
const staleAfter = 90 * 24 * time.Hour

func (s *Server) listStarters(w http.ResponseWriter, r *http.Request, u store.User) {
	writeJSON(w, http.StatusOK, gitsvc.Starters)
}
