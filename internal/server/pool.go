package server

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/burnspring/garth/internal/sandbox"
	"github.com/burnspring/garth/internal/store"
)

// The warm pool: idle sandboxes kept ready so a session starts in seconds.
// Garth looks after it rather than a deploy step: the size an administrator
// sets on Admin → Settings is kept in the database and put back whenever
// the cluster's differs (a manifest applied again resets it), and an idle
// sandbox made from an older template is replaced, one a minute, since the
// pool keeps the ones it has when its template changes. A claimed sandbox
// is never touched: it is someone's session.

// maxWarm caps the pool: each idle sandbox holds its memory while it waits.
const maxWarm = 10

// PoolControl is optional on a Sandbox: what the warm pool's upkeep needs.
type PoolControl interface {
	SetPoolSize(ctx context.Context, n int) error
	IdleSandboxes(ctx context.Context) ([]sandbox.Idle, string, error)
	DeleteSandbox(ctx context.Context, name string) error
}

// tendPool is the reaper's turn at the pool.
func (s *Server) tendPool(ctx context.Context) {
	pc, ok := s.sandbox.(PoolControl)
	if !ok {
		return
	}
	if want := s.policies(ctx).WarmSandboxes; want != nil {
		if ps, ok := s.sandbox.(PoolStatus); ok {
			if have, _, err := ps.Pool(ctx); err == nil && have != *want {
				if err := pc.SetPoolSize(ctx, *want); err != nil {
					slog.Warn("warm pool: size", "want", *want, "err", err)
				} else {
					slog.Info("warm pool: size", "was", have, "now", *want)
				}
			}
		}
	}
	idle, image, err := pc.IdleSandboxes(ctx)
	if err != nil || image == "" {
		return
	}
	for _, sb := range idle {
		if sb.Image != "" && sb.Image != image {
			if err := pc.DeleteSandbox(ctx, sb.Name); err != nil {
				slog.Warn("warm pool: replace", "sandbox", sb.Name, "err", err)
				return
			}
			slog.Info("warm pool: replaced an idle sandbox on an old image", "sandbox", sb.Name, "image", sb.Image, "template", image)
			_ = s.store.Audit(ctx, "garth", "sandbox.replace", sb.Name, sb.Image+" → "+image)
			return // one a minute, so the pool is never emptied at once
		}
	}
}

// poolOut is the warm pool on Admin → Sandbox.
type poolOut struct {
	Size    int       `json:"size"`
	Ready   int       `json:"ready"`
	Setting *int      `json:"setting"`
	Image   string    `json:"image"`
	Idle    []idleOut `json:"idle"`
	Max     int       `json:"max"`
}

type idleOut struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	Ready bool   `json:"ready"`
	Stale bool   `json:"stale"`
}

func (s *Server) adminPool(w http.ResponseWriter, r *http.Request, u store.User) {
	ctx := r.Context()
	out := poolOut{Setting: s.policies(ctx).WarmSandboxes, Idle: []idleOut{}, Max: maxWarm}
	if ps, ok := s.sandbox.(PoolStatus); ok {
		out.Size, out.Ready, _ = ps.Pool(ctx)
	}
	if pc, ok := s.sandbox.(PoolControl); ok {
		idle, image, err := pc.IdleSandboxes(ctx)
		if err != nil {
			fail(w, http.StatusBadGateway, "the cluster's warm pool couldn't be read: "+err.Error())
			return
		}
		out.Image = image
		for _, sb := range idle {
			out.Idle = append(out.Idle, idleOut{Name: sb.Name, Image: sb.Image, Ready: sb.Ready, Stale: sb.Image != "" && image != "" && sb.Image != image})
		}
	}
	writeJSON(w, http.StatusOK, out)
}
