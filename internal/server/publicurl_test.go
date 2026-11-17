package server

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Garth's public address is learned, not configured: wherever an
// administrator signs in over https. Nobody else's sign-in moves it, nor
// one over plain http.
func TestPublicURLIsLearned(t *testing.T) {
	h := newHarness(t)
	signIn := func(name, host, proto string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("POST", h.http.URL+"/api/login", bytes.NewReader([]byte(`{"username":"`+name+`"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Host = host
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("sign in %s: %d", name, resp.StatusCode)
		}
		return resp
	}
	if signIn("root", "garth.example", ""); h.srv.publicURL() != "" {
		t.Fatalf("learned %q from plain http", h.srv.publicURL())
	}
	if signIn("dana", "evil.example", "https"); h.srv.publicURL() != "" {
		t.Fatalf("learned %q from someone who isn't an administrator", h.srv.publicURL())
	}
	resp := signIn("root", "garth.example", "https")
	if got := h.srv.publicURL(); got != "https://garth.example" {
		t.Fatalf("public address = %q", got)
	}
	if c := resp.Header.Get("Set-Cookie"); !strings.Contains(c, "Secure") {
		t.Errorf("cookie over https isn't Secure: %s", c)
	}
	// Kept across a restart, and it moves with the administrator.
	h.srv.public.url = ""
	h.srv.loadPublicURL(t.Context())
	if got := h.srv.publicURL(); got != "https://garth.example" {
		t.Fatalf("after restart = %q", got)
	}
	signIn("root", "garth.new.example", "https")
	if got := h.srv.publicURL(); got != "https://garth.new.example" {
		t.Fatalf("after a move = %q", got)
	}
}

// An administrator signed in before the address was known teaches it on
// their next https request, without signing in again.
func TestPublicURLLearnedFromASignedInAdmin(t *testing.T) {
	h := newHarness(t)
	root := h.as("root") // over plain http: nothing learned
	if h.srv.publicURL() != "" {
		t.Fatalf("learned %q at sign-in over http", h.srv.publicURL())
	}
	req, _ := http.NewRequest("GET", h.http.URL+"/api/me", nil)
	req.Host = "garth.example"
	req.Header.Set("X-Forwarded-Proto", "https")
	// A browser sends its cookie for the host it is on; Go's client drops the
	// jar's once Host is overridden, so it goes by hand.
	for _, c := range root.c.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if got := h.srv.publicURL(); got != "https://garth.example" {
		t.Fatalf("public address = %q (status %d: %s)", got, resp.StatusCode, body)
	}
}
