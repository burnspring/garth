package server

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// With a public address, the origin check ignores the request's Host: a
// forged Host with a matching Origin is refused.
func TestForgedHostIsRefused(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.PublicURL = "https://garth.example.com" })
	req := httptest.NewRequest("POST", "/api/projects", strings.NewReader(`{"name":"x"}`))
	req.Host = "evil.example"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.srv.UIHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "cross-origin") {
		t.Fatalf("forged host: %d %s", rec.Code, rec.Body)
	}
	if got := h.srv.redirectFor(req); got != "https://garth.example.com/auth/callback" {
		t.Errorf("redirect = %s", got)
	}
	req.Header.Set("Origin", "https://garth.example.com")
	if !h.srv.sameOriginOK(req) {
		t.Error("the public origin was refused")
	}
	for k, want := range map[string]string{"Content-Security-Policy": "frame-ancestors 'none'", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer"} {
		if rec.Header().Get(k) != want {
			t.Errorf("%s = %q", k, rec.Header().Get(k))
		}
	}
}

func TestForwardedForOnlyFromTrustedProxies(t *testing.T) {
	_, ingress, _ := net.ParseCIDR("10.1.0.0/16")
	h := newHarness(t, func(c *Config) { c.TrustedProxies = []*net.IPNet{ingress} })
	req := func(peer, xff string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = peer + ":5555"
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return r
	}
	for _, c := range []struct{ peer, xff, want string }{
		{"203.0.113.9", "1.2.3.4", "203.0.113.9"},             // untrusted peer: header ignored
		{"10.1.2.3", "198.51.100.7", "198.51.100.7"},          // the ingress says who it saw
		{"10.1.2.3", "1.2.3.4, 198.51.100.7", "198.51.100.7"}, // a client-supplied first hop is not believed
		{"127.0.0.1", "1.2.3.4", "127.0.0.1"},                 // loopback isn't trusted once a list is set
	} {
		if got := h.srv.clientIP(req(c.peer, c.xff)); got != c.want {
			t.Errorf("%s with %q: %s, want %s", c.peer, c.xff, got, c.want)
		}
	}
	// X-Forwarded-Proto from an untrusted peer doesn't make the origin https.
	r := req("203.0.113.9", "")
	r.Header.Set("X-Forwarded-Proto", "https")
	if o := h.srv.origin(r); !strings.HasPrefix(o, "http://") {
		t.Errorf("origin = %s", o)
	}
}

func TestInternalErrorsCarryOnlyAReference(t *testing.T) {
	rec := httptest.NewRecorder()
	internal(rec, errors.New("open /var/lib/garth/garth.db: permission denied"))
	if strings.Contains(rec.Body.String(), "/var/lib") || !strings.Contains(rec.Body.String(), "reference") {
		t.Fatalf("body = %s", rec.Body)
	}
}
