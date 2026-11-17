package server

import (
	"strings"
	"testing"
)

// The control plane's own git can't be pointed inside the network, and
// imports are https only.
func TestImportsStayOutsideTheNetwork(t *testing.T) {
	h := newHarness(t)
	h.st.PutSetting(t.Context(), "sources", SourcePolicy{Mode: "any", Patterns: []string{}})
	dana := h.as("dana")
	for _, u := range []string{"https://169.254.169.254/x/y", "https://localhost/x/y", "https://10.0.0.5/x/y"} {
		code, body := dana.do("POST", "/api/projects", map[string]string{"name": "P", "upstream_url": u}, nil)
		if code != 400 || !strings.Contains(body, "inside the network") {
			t.Errorf("import of %s: %d %s", u, code, body)
		}
	}
	for _, u := range []string{"ssh://git@git.internal.example/a/b", "git@git.internal.example:a/b", "http://example.com/a/b", "file:///etc"} {
		if code, body := dana.do("POST", "/api/projects", map[string]string{"name": "P", "upstream_url": u}, nil); code != 400 {
			t.Errorf("import of %s: %d %s", u, code, body)
		}
	}
}

func TestSSHUpstreamOfAConnectedHostIsRewritten(t *testing.T) {
	h := newHarness(t)
	h.st.PutSetting(t.Context(), "git_hosts", []GitHost{{ID: "github", Kind: "github", Name: "GitHub", BaseURL: "https://github.com", Auth: "oauth", Enabled: true}})
	for in, want := range map[string]string{
		"git@github.com:acme/app.git":     "https://github.com/acme/app.git",
		"ssh://git@github.com/acme/app":   "https://github.com/acme/app.git",
		"https://github.com/acme/app.git": "https://github.com/acme/app.git",
	} {
		if got, ok := h.srv.httpsUpstream(t.Context(), in); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
	if _, ok := h.srv.httpsUpstream(t.Context(), "git@gitlab.com:acme/app"); ok {
		t.Error("an unconnected host's ssh address was accepted")
	}
}

func TestNewInstallsTrustListedSources(t *testing.T) {
	h := newHarness(t) // Init seeds it
	if sp := h.srv.sourcePolicy(t.Context()); sp.Mode != "listed" || len(sp.Patterns) != 1 || sp.Patterns[0] != "github.com/**" {
		t.Fatalf("new install: %+v", sp)
	}
	// One with projects keeps "any".
	h2 := newHarness(t)
	h2.as("dana").project("P")
	h2.st.DB().Exec(`DELETE FROM settings WHERE key = 'sources'`) // as before the setting existed
	_ = h2.srv.seedSources(t.Context())
	if sp := h2.srv.sourcePolicy(t.Context()); sp.Mode != "any" {
		t.Fatalf("existing install: %+v", sp)
	}
}
