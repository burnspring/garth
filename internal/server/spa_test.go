package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAServesIndexForAppRoutes(t *testing.T) {
	web := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html>app")},
		"assets/app.js": {Data: []byte("js")},
	}
	h := spa(web)
	for path, want := range map[string]int{
		"/":                   200,
		"/projects/abc/files": 200,
		"/admin/people":       200,
		"/assets/app.js":      200,
		"/assets/missing.js":  404,
		"/api/nope":           404,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: got %d, want %d", path, rec.Code, want)
		}
		if want == 200 && path != "/assets/app.js" && !strings.Contains(rec.Body.String(), "app") {
			t.Errorf("%s: did not get index.html", path)
		}
	}
}
