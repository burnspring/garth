package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// A socket that opens before bringUp has claimed a pod waits for the start
// instead of reading the not-yet-made claim as gone.
func TestAwaitStart(t *testing.T) {
	h := newHarness(t)
	bob := h.as("bob")
	pid := bob.project("Bob's")
	u, err := h.st.UserByName(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mk := func(id string) {
		t.Helper()
		if err := h.st.CreateSession(ctx, store.Session{ID: id, ProjectID: pid, UserID: u.ID, Username: "bob", Branch: "session/bob/" + id, Claim: "garth-" + id, Token: "tok-" + id, State: store.SessionStarting, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}

	mk("s-runs")
	go func() {
		time.Sleep(400 * time.Millisecond)
		_ = h.st.SetSessionState(ctx, "s-runs", store.SessionRunning, "")
	}()
	if err := h.srv.awaitStart(ctx, "s-runs", 5*time.Second); err != nil {
		t.Fatalf("a session that started: %v", err)
	}

	mk("s-fails")
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = h.st.SetSessionState(ctx, "s-fails", store.SessionFailed, "no pod for you")
	}()
	if err := h.srv.awaitStart(ctx, "s-fails", 5*time.Second); err == nil || !strings.Contains(err.Error(), "no pod for you") {
		t.Fatalf("a session that failed to start: %v", err)
	}

	mk("s-slow")
	if err := h.srv.awaitStart(ctx, "s-slow", 600*time.Millisecond); err == nil || !strings.Contains(err.Error(), "didn't start") {
		t.Fatalf("a session still starting at the deadline: %v", err)
	}
}
