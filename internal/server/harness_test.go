package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/burnspring/garth/internal/auth"
	"github.com/burnspring/garth/internal/gitsvc"
	"github.com/burnspring/garth/internal/seal"
	"github.com/burnspring/garth/internal/store"
)

// fakeSandbox hands out pods instantly and remembers which are claimed.
type fakeSandbox struct {
	mu      sync.Mutex
	claimed map[string]map[string]string
	fail    error
}

func (f *fakeSandbox) Claim(_ context.Context, name, pool, template string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.claimed[name] = labels
	return nil
}

func (f *fakeSandbox) Address(context.Context, string, time.Duration) (string, error) {
	return "127.0.0.1", nil
}

func (f *fakeSandbox) Release(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.claimed, name)
	return nil
}

func (f *fakeSandbox) live() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.claimed)
}

type harness struct {
	t    *testing.T
	srv  *Server
	st   *store.Store
	git  *gitsvc.Service
	sb   *fakeSandbox
	http *httptest.Server
}

func newHarness(t *testing.T, mod ...func(*Config)) *harness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, err := gitsvc.New(filepath.Join(dir, "repos"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		PodURL: "http://pod", Model: "m-default", Models: []string{"m-default", "m-other"},
		ShimPort: 7681, StartTimeout: time.Second, DevSignIn: true, DataDir: dir,
	}
	cfg.RepoReadable = func(context.Context, int64, string) bool { return true }
	for _, m := range mod {
		m(&cfg)
	}
	sb := &fakeSandbox{claimed: map[string]map[string]string{}}
	web := fstest.MapFS{"index.html": {Data: []byte("app")}}
	srv := New(cfg, st, auth.New(make([]byte, 32)), g, sb, http.NotFoundHandler(), web, seal.Static(make([]byte, 32)))
	if err := srv.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	// root is the administrator, as `garth local-admin` would make one.
	if err := st.SetAdmins(context.Background(), []string{"root"}); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, srv: srv, st: st, git: g, sb: sb, http: httptest.NewServer(srv.UIHandler())}
	t.Cleanup(func() { h.http.Close(); srv.Wait() })
	h.attachToft("https://toft.example")
	return h
}

// attachToft makes rawURL the one Toft install, as an administrator would
// (id "default"); "" leaves Toft off.
func (h *harness) attachToft(rawURL string) {
	h.t.Helper()
	list := []ToftInstall{}
	if rawURL != "" {
		list = append(list, ToftInstall{ID: "default", Name: hostOf(rawURL), URL: strings.TrimRight(rawURL, "/"), IsDefault: true, AddedBy: "test"})
	}
	if err := h.st.PutSetting(context.Background(), "toft_installs", list); err != nil {
		h.t.Fatal(err)
	}
}

// client is one browser.
type client struct {
	h *harness
	c *http.Client
}

func (h *harness) anon() *client {
	jar, _ := cookiejar.New(nil)
	return &client{h: h, c: &http.Client{Jar: jar}}
}

// as signs in with the development sign-in.
func (h *harness) as(name string) *client {
	c := h.anon()
	if code, body := c.do("POST", "/api/login", map[string]string{"username": name}, nil); code != 200 {
		h.t.Fatalf("sign in %s: %d %s", name, code, body)
	}
	return c
}

// do sends a request and decodes a JSON answer into out (when non-nil).
func (c *client) do(method, path string, in, out any) (int, string) {
	c.h.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.h.http.URL+path, body)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.c.Do(req)
	if err != nil {
		c.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			c.h.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, string(raw)
}

// must is do, failing the test unless the status is want.
func (c *client) must(want int, method, path string, in, out any) string {
	c.h.t.Helper()
	code, body := c.do(method, path, in, out)
	if code != want {
		c.h.t.Fatalf("%s %s: got %d, want %d: %s", method, path, code, want, body)
	}
	return body
}

// project creates a hosted project and returns its id.
func (c *client) project(name string) string {
	var p store.Project
	c.must(201, "POST", "/api/projects", map[string]any{"name": name}, &p)
	return p.ID
}

// waitState polls a session until it reaches state.
func (c *client) waitState(id, state string) {
	c.h.t.Helper()
	for i := 0; i < 100; i++ {
		var d struct{ Session store.Session }
		c.must(200, "GET", "/api/sessions/"+id, nil, &d)
		if d.Session.State == state {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.h.t.Fatalf("session %s never reached %s", id, state)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// live is a session as the store has it, with its token opened.
func (h *harness) live(id string) store.Session {
	h.t.Helper()
	x, err := h.st.Session(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	if x.TokenSealed != "" {
		if x.Token, err = h.srv.sessionToken(x); err != nil {
			h.t.Fatal(err)
		}
	}
	return x
}
