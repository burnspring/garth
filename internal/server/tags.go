package server

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/burnspring/garth/internal/store"
)

// ---- tags: administrators attach them to people and groups ----

func (s *Server) listTags(w http.ResponseWriter, r *http.Request, u store.User) {
	ts, err := s.store.Tags(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	if ts == nil {
		ts = []store.Tag{}
	}
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) createTag(w http.ResponseWriter, r *http.Request, u store.User) {
	var in struct {
		Key            string `json:"key"`
		Description    string `json:"description"`
		CostAllocation bool   `json:"cost_allocation"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Key = strings.TrimSpace(in.Key)
	if len(in.Description) > 200 {
		fail(w, http.StatusBadRequest, "a tag's description is at most 200 characters")
		return
	}
	if err := s.store.CreateTag(r.Context(), store.Tag{Key: in.Key, Description: in.Description, CostAllocation: in.CostAllocation, CreatedBy: u.Username}); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	detail := ""
	if in.CostAllocation {
		detail = "cost allocation"
	}
	s.audit(r, u, "tag.create", in.Key, detail)
	s.listTags(w, r, u)
}

func (s *Server) patchTag(w http.ResponseWriter, r *http.Request, u store.User) {
	key := r.PathValue("key")
	var in struct {
		Description    *string `json:"description"`
		CostAllocation *bool   `json:"cost_allocation"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Description != nil && len(*in.Description) > 200 {
		fail(w, http.StatusBadRequest, "a tag's description is at most 200 characters")
		return
	}
	if err := s.store.UpdateTag(r.Context(), key, in.Description, in.CostAllocation); errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such tag")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	if in.CostAllocation != nil {
		s.audit(r, u, "tag.cost_allocation", key, map[bool]string{true: "on", false: "off"}[*in.CostAllocation])
	}
	if in.Description != nil {
		s.audit(r, u, "tag.update", key, "description")
	}
	s.listTags(w, r, u)
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request, u store.User) {
	key := r.PathValue("key")
	if err := s.store.DeleteTag(r.Context(), key); errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such tag")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "tag.delete", key, "")
	w.WriteHeader(http.StatusNoContent)
}

// tagDetail is a tag map as one line for the audit log: "a=1, b=2".
func tagDetail(m map[string]string) string {
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// putUserTags replaces a person's tags: PUT {"key": "value", …}.
func (s *Server) putUserTags(w http.ResponseWriter, r *http.Request, admin store.User) {
	p, err := s.store.UserByName(r.Context(), r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such person")
		return
	}
	var in map[string]string
	if !decode(w, r, &in) {
		return
	}
	if err := s.store.SetUserTags(r.Context(), p.ID, in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	out, _ := s.store.UserTags(r.Context(), p.ID)
	s.audit(r, admin, "user.tags", p.Username, tagDetail(out))
	writeJSON(w, http.StatusOK, out)
}

// putGroupTags replaces a group's tags: PUT {"key": "value", …}.
func (s *Server) putGroupTags(w http.ResponseWriter, r *http.Request, admin store.User) {
	g, err := s.store.Group(r.Context(), r.PathValue("id"), admin.ID)
	if err != nil {
		fail(w, http.StatusNotFound, "no such group")
		return
	}
	var in map[string]string
	if !decode(w, r, &in) {
		return
	}
	if err := s.store.SetGroupTags(r.Context(), g.ID, in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	g, _ = s.store.Group(r.Context(), g.ID, admin.ID)
	s.audit(r, admin, "group.tags", g.Name, tagDetail(g.Tags))
	writeJSON(w, http.StatusOK, g)
}
