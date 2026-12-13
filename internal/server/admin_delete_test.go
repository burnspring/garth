package server

import (
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// An administrator deletes a person who owns no projects: their sessions
// in others' projects go with them, and anyone's project can be deleted
// from Admin → Projects, open to the administrator or not.
func TestAdminDeletesPeopleAndProjects(t *testing.T) {
	h := newHarness(t)
	root, dana, omar := h.as("root"), h.as("dana"), h.as("omar")
	ctx := t.Context()

	// Dana owns a project, so she can't be deleted yet.
	danas := dana.project("Dana's app")
	root.must(409, "DELETE", "/api/admin/users/dana", nil, nil)

	// Omar owns nothing but has worked in a project shared with him.
	shared := root.project("Shared")
	root.must(200, "PUT", "/api/projects/"+shared+"/members", []map[string]any{{"username": "omar", "role": "editor"}}, nil)
	var x store.Session
	omar.must(201, "POST", "/api/projects/"+shared+"/sessions", nil, &x)
	omar.waitState(x.ID, store.SessionRunning)

	dana.must(403, "DELETE", "/api/admin/users/omar", nil, nil)
	root.must(400, "DELETE", "/api/admin/users/root", nil, nil)
	root.must(204, "DELETE", "/api/admin/users/omar", nil, nil)
	if _, err := h.st.UserByName(ctx, "omar"); err == nil {
		t.Fatal("omar is still there")
	}
	if code, _ := omar.do("GET", "/api/me", nil, nil); code != 401 {
		t.Fatalf("omar's sign-in still works: %d", code)
	}
	if _, err := h.st.Session(ctx, x.ID); err == nil {
		t.Fatal("omar's session is still there")
	}

	// Root deletes Dana's project, which isn't shared with root; then Dana.
	root.must(204, "DELETE", "/api/admin/projects/"+danas, nil, nil)
	dana.must(404, "GET", "/api/projects/"+danas, nil, nil)
	dana.must(403, "DELETE", "/api/admin/projects/"+shared, nil, nil)
	root.must(204, "DELETE", "/api/admin/users/dana", nil, nil)
	root.must(404, "DELETE", "/api/admin/users/dana", nil, nil)
}
