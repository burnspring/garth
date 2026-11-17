package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestSessionToftApps(t *testing.T) {
	toft := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k1" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/apps/by-slug/sales":
			// Toft's page: the app wrapped, beside what the page adds.
			_ = json.NewEncoder(w).Encode(map[string]any{"app": map[string]string{"id": "a1", "slug": "sales", "status": "running", "public_url": "https://toft.example/apps/sales"}, "open_in_garth": ""})
		case "/api/v1/apps/a1/deployments":
			// No created_at on Toft's deployments; the newest is by start.
			_, _ = w.Write([]byte(`[{"id":"d1","status":"success","started_at":"2026-11-09T10:00:00Z"},{"id":"d2","status":"failed","started_at":"2026-11-10T10:00:00Z"}]`))
		case "/api/v1/apps/a1/deployments/d2":
			_ = json.NewEncoder(w).Encode(map[string]string{"build_log": "step 1\nerror: no module named flask\n"})
		default:
			w.WriteHeader(404)
		}
	}))
	defer toft.Close()
	old := toftClient
	toftClient = toft.Client()
	defer func() { toftClient = old }()

	h := newHarness(t)
	h.attachToft(toft.URL)
	root := h.as("root")
	pid := root.project("Sales")
	root.must(200, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": "default", "app": "sales"}, nil)
	root.must(200, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": "default", "app": "not-yet"}, nil)
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)

	var out toftAppsOut
	root.must(200, "GET", "/api/sessions/"+x.ID+"/toft/apps", nil, &out)
	if out.SignedIn || len(out.Apps) != 2 || out.Apps[0].Known {
		t.Fatalf("not signed in: %+v", out)
	}
	h.srv.toftMu.Lock()
	h.srv.toftOf(x.ID).keys["default"] = &toftKey{InstallID: "default", Key: "k1"}
	h.srv.toftMu.Unlock()
	root.must(200, "GET", "/api/sessions/"+x.ID+"/toft/apps", nil, &out)
	var sales, other toftAppStatus
	for _, a := range out.Apps {
		if a.App == "sales" {
			sales = a
		} else {
			other = a
		}
	}
	if !out.SignedIn || !sales.Known || sales.URL == "" || sales.Deploy == nil || sales.Deploy.ID != "d2" {
		t.Fatalf("sales: %+v", sales)
	}
	if other.Known {
		t.Fatalf("an app not on Toft is known: %+v", other)
	}
	h.as("bob").must(404, "GET", "/api/sessions/"+x.ID+"/toft/apps", nil, nil)
}
