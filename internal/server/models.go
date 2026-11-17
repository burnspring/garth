package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/bedrock"
	"github.com/burnspring/garth/internal/store"
)

// Catalog is what the model provider offers this account.
type Catalog interface {
	Offers(ctx context.Context) ([]bedrock.Offer, error)
}

func (s *Server) SetCatalog(c Catalog) { s.catalog = c }

// seedModels fills an empty models table with the default model, priced
// from the list prices.
func (s *Server) seedModels(ctx context.Context) error {
	ms, err := s.store.Models(ctx)
	if err != nil || len(ms) > 0 {
		return err
	}
	ids := append([]string{s.cfg.Model}, s.cfg.Models...)
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label, p, _ := bedrock.Lookup(id)
		if label == "" {
			label = id
		}
		if err := s.store.PutModel(ctx, store.Model{
			ID: id, Label: label, Provider: "Amazon Bedrock", Enabled: true,
			InputPerMTok: p.Input, OutputPerMTok: p.Output, CacheReadPerMTok: p.CacheRead, CacheWritePerMTok: p.CacheWrite,
		}); err != nil {
			return err
		}
	}
	if s.cfg.Model != "" {
		return s.store.SetDefaultModel(ctx, s.cfg.Model)
	}
	return nil
}

func (s *Server) modelEnabled(ctx context.Context, id string) bool {
	m, err := s.store.Model(ctx, id)
	return err == nil && m.Enabled
}

// mayUse is whether a person may use a model that is enabled: anyone, unless
// it is limited to groups, then their members and administrators.
func (s *Server) mayUse(ctx context.Context, userID int64, m store.Model) bool {
	if len(m.Groups) == 0 {
		return true
	}
	if u, err := s.store.UserByID(ctx, userID); err == nil && u.Admin {
		return true
	}
	gs, _ := s.store.UserGroups(ctx, userID)
	for _, g := range gs {
		if slices.Contains(m.Groups, g.ID) {
			return true
		}
	}
	return false
}

// modelAllowed is enabled and usable by this person.
func (s *Server) modelAllowed(ctx context.Context, userID int64, id string) bool {
	m, err := s.store.Model(ctx, id)
	return err == nil && m.Enabled && s.mayUse(ctx, userID, m)
}

// modelFor picks the model for a person's session: the project's, else
// theirs, else one of their groups', else the organization's default,
// whichever they may use first.
func (s *Server) modelFor(ctx context.Context, u store.User, projectModel string) string {
	cands := []string{projectModel, u.DefaultModel}
	if gs, err := s.store.UserGroups(ctx, u.ID); err == nil {
		for _, g := range gs {
			cands = append(cands, g.DefaultModel)
		}
	}
	for _, m := range cands {
		if m != "" && s.modelAllowed(ctx, u.ID, m) {
			return m
		}
	}
	if m, err := s.store.DefaultModel(ctx); err == nil {
		return m.ID
	}
	return s.cfg.Model
}

type modelOut struct {
	store.Model
	MonthCost float64 `json:"month_cost"`
}

func (s *Server) modelRows(ctx context.Context) ([]modelOut, error) {
	ms, err := s.store.Models(ctx)
	if err != nil {
		return nil, err
	}
	spend, err := s.store.SumUsage(ctx, store.UsageFilter{FromDay: monthStart(time.Now())}, "model")
	if err != nil {
		return nil, err
	}
	cost := map[string]float64{}
	for _, a := range spend {
		cost[a.Key["model"]] = a.Cost
	}
	out := make([]modelOut, len(ms))
	for i, m := range ms {
		out[i] = modelOut{m, cost[m.ID]}
	}
	return out, nil
}

type modelChoice struct {
	store.Model
	// Available is false for a model limited to groups the person isn't in;
	// it is listed so they can ask for it.
	Available bool `json:"available"`
}

// listModels is what a person may choose from: the enabled models, with the
// ones limited to other groups marked.
func (s *Server) listModels(w http.ResponseWriter, r *http.Request, u store.User) {
	ms, err := s.store.Models(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	out := []modelChoice{}
	for _, m := range ms {
		if m.Enabled {
			out = append(out, modelChoice{m, s.mayUse(r.Context(), u.ID, m)})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// requestModel asks the administrators for a model limited to other groups:
// a notice in their bell, which leads to the model's groups.
func (s *Server) requestModel(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	m, err := s.store.Model(ctx, r.PathValue("id"))
	if err != nil || !m.Enabled {
		fail(w, http.StatusNotFound, "no such model")
		return
	}
	if s.mayUse(ctx, u.ID, m) {
		fail(w, http.StatusConflict, "you can already use it")
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	_ = decodeOptional(r, &in)
	text := u.Username + " asks to use " + m.Label
	if why := strings.TrimSpace(in.Reason); why != "" {
		text += ": “" + truncate(why, 200) + "”"
	}
	s.notice(ctx, "model_request:"+m.ID+":"+u.Username, text, "/admin/models")
	s.audit(r, u, "model.request", m.Label, strings.TrimSpace(in.Reason))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// notice puts a sentence in every administrator's bell.
func (s *Server) notice(ctx context.Context, subject, text, link string) {
	admins, _ := s.store.Admins(ctx)
	ids := make([]int64, 0, len(admins))
	for _, a := range admins {
		ids = append(ids, a.ID)
	}
	if _, err := s.store.FireAlert(ctx, store.AlertEvent{Scope: "notice", Subject: subject, Metric: "notice", Text: text, Link: link}, ids); err != nil {
		slog.Warn("notice", "err", err)
	}
}

func (s *Server) adminModels(w http.ResponseWriter, r *http.Request, u store.User) {
	rows, err := s.modelRows(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

type modelPatch struct {
	Label             *string  `json:"label"`
	Enabled           *bool    `json:"enabled"`
	IsDefault         *bool    `json:"is_default"`
	InputPerMTok      *float64 `json:"input_per_mtok"`
	OutputPerMTok     *float64 `json:"output_per_mtok"`
	CacheReadPerMTok  *float64 `json:"cache_read_per_mtok"`
	CacheWritePerMTok *float64 `json:"cache_write_per_mtok"`
	// Groups limits the model to their members; [] is everyone.
	Groups *[]string `json:"groups"`
}

func (s *Server) adminPatchModel(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	m, err := s.store.Model(ctx, r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such model")
		return
	}
	var p modelPatch
	if !decode(w, r, &p) {
		return
	}
	if p.Enabled != nil && !*p.Enabled && m.IsDefault {
		fail(w, http.StatusBadRequest, store.ErrDefaultModel.Error())
		return
	}
	limited := m.Groups
	if p.Groups != nil {
		limited = *p.Groups
	}
	if len(limited) > 0 && (m.IsDefault || (p.IsDefault != nil && *p.IsDefault)) {
		fail(w, http.StatusBadRequest, "the default model is everyone’s; make another the default before limiting this one to groups")
		return
	}
	if p.Groups != nil {
		for _, g := range *p.Groups {
			if _, err := s.store.Group(ctx, g, u.ID); err != nil {
				fail(w, http.StatusBadRequest, "one of those groups doesn’t exist")
				return
			}
		}
	}
	for _, v := range []*float64{p.InputPerMTok, p.OutputPerMTok, p.CacheReadPerMTok, p.CacheWritePerMTok} {
		if v != nil && (*v < 0 || *v > 10000) {
			fail(w, http.StatusBadRequest, "a price is dollars per million tokens, from 0 to 10000")
			return
		}
	}
	set := func(dst *float64, v *float64) {
		if v != nil {
			*dst = *v
		}
	}
	if p.Label != nil && strings.TrimSpace(*p.Label) != "" {
		m.Label = strings.TrimSpace(*p.Label)
	}
	if p.Enabled != nil {
		m.Enabled = *p.Enabled
	}
	set(&m.InputPerMTok, p.InputPerMTok)
	set(&m.OutputPerMTok, p.OutputPerMTok)
	set(&m.CacheReadPerMTok, p.CacheReadPerMTok)
	set(&m.CacheWritePerMTok, p.CacheWritePerMTok)
	if err := s.store.PutModel(ctx, m); err != nil {
		internal(w, err)
		return
	}
	if p.Groups != nil {
		if err := s.store.SetModelGroups(ctx, m.ID, *p.Groups); err != nil {
			internal(w, err)
			return
		}
	}
	switch {
	case p.Groups != nil:
		names := []string{}
		for _, g := range *p.Groups {
			if gr, err := s.store.Group(ctx, g, u.ID); err == nil {
				names = append(names, gr.Name)
			}
		}
		detail := "everyone"
		if len(names) > 0 {
			detail = strings.Join(names, ", ")
		}
		s.audit(r, u, "model.groups", m.Label, detail)
	case p.IsDefault != nil && *p.IsDefault:
		if err := s.store.SetDefaultModel(ctx, m.ID); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, u, "model.default", m.Label, "")
	case p.Enabled != nil && *p.Enabled:
		s.audit(r, u, "model.enable", m.Label, "")
	case p.Enabled != nil:
		s.audit(r, u, "model.disable", m.Label, "")
	default:
		s.audit(r, u, "model.price", m.Label, "")
	}
	s.adminModels(w, r, u)
}

func (s *Server) adminAddModel(w http.ResponseWriter, r *http.Request, u store.User) {
	var m store.Model
	if !decode(w, r, &m) {
		return
	}
	m.ID = strings.TrimSpace(m.ID)
	for _, v := range []float64{m.InputPerMTok, m.OutputPerMTok, m.CacheReadPerMTok, m.CacheWritePerMTok} {
		if v < 0 || v > 10000 {
			fail(w, http.StatusBadRequest, "a price is dollars per million tokens, from 0 to 10000")
			return
		}
	}
	// Adding a model that is already here updates it, but never turns off
	// the default (the switch on its row refuses that too).
	if cur, err := s.store.Model(r.Context(), m.ID); err == nil && cur.IsDefault && !m.Enabled {
		fail(w, http.StatusBadRequest, store.ErrDefaultModel.Error())
		return
	}
	if m.Provider == ProviderOpenRouter {
		if !s.addOpenRouterModel(w, r, &m) {
			return
		}
		if err := s.store.PutModel(r.Context(), m); err != nil {
			internal(w, err)
			return
		}
		s.audit(r, u, "model.add", m.Label, "openrouter "+m.ID)
		s.adminModels(w, r, u)
		return
	}
	if m.ID == "" || strings.ContainsAny(m.ID, "/ ") {
		fail(w, http.StatusBadRequest, "a model id is a Bedrock model or inference profile id")
		return
	}
	if m.Label == "" {
		label, p, ok := bedrock.Lookup(m.ID)
		m.Label = label
		if ok && m.InputPerMTok == 0 && m.OutputPerMTok == 0 {
			m.InputPerMTok, m.OutputPerMTok, m.CacheReadPerMTok, m.CacheWritePerMTok = p.Input, p.Output, p.CacheRead, p.CacheWrite
		}
	}
	if m.Label == "" {
		m.Label = m.ID
	}
	if m.Provider == "" {
		m.Provider = "Amazon Bedrock"
	}
	if s.catalog != nil {
		if offers, err := s.catalog.Offers(r.Context()); err == nil {
			for _, o := range offers {
				if o.ID == m.ID && o.Access != "granted" {
					fail(w, http.StatusBadRequest, "this account has no access to that model yet; request it in the Bedrock console")
					return
				}
			}
		}
	}
	if err := s.store.PutModel(r.Context(), m); err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "model.add", m.Label, m.ID)
	s.adminModels(w, r, u)
}

func (s *Server) adminRemoveModel(w http.ResponseWriter, r *http.Request, u store.User) {
	m, err := s.store.Model(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, "no such model")
		return
	}
	if err := s.store.DeleteModel(r.Context(), m.ID); errors.Is(err, store.ErrDefaultModel) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "model.remove", m.Label, m.ID)
	s.adminModels(w, r, u)
}

type catalogOut struct {
	ID                string  `json:"id"`
	Label             string  `json:"label"`
	Provider          string  `json:"provider"`
	Access            string  `json:"access"`
	Context           string  `json:"context"`
	InputPerMTok      float64 `json:"input_per_mtok"`
	OutputPerMTok     float64 `json:"output_per_mtok"`
	CacheReadPerMTok  float64 `json:"cache_read_per_mtok"`
	CacheWritePerMTok float64 `json:"cache_write_per_mtok"`
	Added             bool    `json:"added"`
}

func (s *Server) modelCatalog(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.catalog == nil {
		fail(w, http.StatusServiceUnavailable, "the model catalog is not configured")
		return
	}
	offers, err := s.catalog.Offers(r.Context())
	if err != nil {
		slog.Error("catalog", "err", err)
		fail(w, http.StatusBadGateway, "couldn't read what Bedrock offers: "+err.Error())
		return
	}
	ms, _ := s.store.Models(r.Context())
	have := map[string]bool{}
	for _, m := range ms {
		have[m.ID] = true
	}
	out := []catalogOut{}
	for _, o := range offers {
		out = append(out, catalogOut{
			ID: o.ID, Label: o.Label, Provider: "Anthropic", Access: o.Access, Context: o.Price.Context,
			InputPerMTok: o.Price.Input, OutputPerMTok: o.Price.Output, CacheReadPerMTok: o.Price.CacheRead, CacheWritePerMTok: o.Price.CacheWrite,
			Added: have[o.ID],
		})
	}
	writeJSON(w, http.StatusOK, out)
}
