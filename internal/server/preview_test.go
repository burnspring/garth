package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestPreviewIsSandboxedAndCookieless(t *testing.T) {
	var sawCookie string
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawCookie = r.Header.Get("Cookie")
		http.SetCookie(w, &http.Cookie{Name: "garth_session", Value: "planted"})
		io.WriteString(w, "hello from "+r.URL.Path)
	}))
	defer app.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(app.URL, "http://"))
	h := newHarness(t)
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	var pb struct{ Base string }
	dana.must(200, "GET", "/api/sessions/"+x.ID+"/preview", nil, &pb)
	resp, err := dana.c.Get(h.http.URL + pb.Base + port + "/about")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello from /about" || sawCookie != "" {
		t.Fatalf("body %q, app saw cookie %q", body, sawCookie)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "sandbox") || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("headers = %v", resp.Header)
	}
	h.as("eve").must(404, "GET", "/api/sessions/"+x.ID+"/preview", nil, nil)
	// The link works without the cookie (a sandboxed page can't send it)…
	anon := h.anon()
	if code, _ := anon.do("GET", pb.Base+port+"/", nil, nil); code != 200 {
		t.Fatalf("anonymous preview: %d", code)
	}
	anon.must(400, "GET", pb.Base+"7681/", nil, nil)
	anon.must(401, "GET", "/p/forged/"+port+"/", nil, nil)
	// …and stops when the person loses access.
	h.st.PatchUser(t.Context(), x.UserID, store.UserPatch{Status: ptr("suspended")})
	anon.must(404, "GET", pb.Base+port+"/", nil, nil)
}
