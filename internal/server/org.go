package server

import (
	"context"
	"log/slog"

	"github.com/burnspring/garth/internal/store"
)

// afterSessionEnd is the cleanup once a session has ended: its Toft keys
// are revoked, and its saved work-in-progress (which only it could read) is
// deleted with the conversation in it. A pause is not an end.
func (s *Server) afterSessionEnd(ctx context.Context, x store.Session) {
	s.endToft(x.ID)
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		if err := s.git.DropWIP(context.Background(), x.ProjectID, x.ID); err != nil {
			slog.Warn("drop WIP", "session", x.ID, "err", err)
		}
	}()
}
