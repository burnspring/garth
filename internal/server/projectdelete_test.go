package server

import (
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// Deleting a project stops its sessions, unlinks its Toft apps and leaves
// nothing of it behind.
func TestDeleteProjectCleansUp(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	root.must(200, "POST", "/api/admin/toft", map[string]string{"name": "Prod", "url": "https://toft.prod.example"}, nil)
	var installs []ToftInstall
	root.must(200, "GET", "/api/toft", nil, &installs)
	pid := root.project("Dashboards")
	root.must(200, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": installs[0].ID, "app": "sales"}, nil)
	if err := h.st.PutSetting(t.Context(), "fetch_verified."+pid, []string{"github.com/acme/lib"}); err != nil {
		t.Fatal(err)
	}
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	root.waitState(x.ID, "running")
	if h.sb.live() != 1 {
		t.Fatalf("pods = %d", h.sb.live())
	}

	root.must(204, "DELETE", "/api/projects/"+pid, nil, nil)
	if h.sb.live() != 0 {
		t.Errorf("the session's pod is still claimed: %d", h.sb.live())
	}
	if links, _ := h.st.AllToftApps(t.Context()); len(links) != 0 {
		t.Errorf("Toft links survived: %+v", links)
	}
	var v []string
	if err := h.st.GetSetting(t.Context(), "fetch_verified."+pid, &v); err == nil && len(v) > 0 {
		t.Errorf("the project's setting survived: %v", v)
	}
	body := root.must(200, "GET", "/api/admin/audit?limit=50", nil, nil)
	for _, want := range []string{"project.toft_unlink", "1 sessions stopped, 1 Toft apps unlinked"} {
		if !strings.Contains(body, want) {
			t.Errorf("audit lacks %q", want)
		}
	}
}
