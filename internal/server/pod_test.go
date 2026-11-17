package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/egress"
	"github.com/burnspring/garth/internal/store"
)

// fakeToft is a Toft install: a device flow that approves on the second
// poll, an echo of who called, and key revocation.
type fakeToft struct {
	mu      sync.Mutex
	polls   int
	seen    []string
	marked  []string // requests that carried X-Garth-Deploy
	revoked []string
}

func (f *fakeToft) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/auth/cli/device":
			json.NewEncoder(w).Encode(map[string]any{"device_code": "dc", "user_code": "ABCD-1234", "verification_uri_complete": "https://toft/approve", "interval": 1})
		case "/api/v1/auth/cli/device/token":
			f.polls++
			if f.polls < 1 {
				json.NewEncoder(w).Encode(map[string]string{"status": "pending"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": "approved", "token": "toftu_real", "user": map[string]string{"email": "dana@x.dev"}, "key": map[string]string{"name": "garth k1"}})
		case "/api/v1/me/api-keys", "/api/v1/me/api-keys/k1":
			// As at Toft: a key may not list or delete keys.
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"code":"session_required"}`)
		case "/api/v1/auth/token-exchange/revoke":
			// The holder's revocation, which ends a personal key too.
			r.ParseForm()
			f.revoked = append(f.revoked, r.Form.Get("token"))
			io.WriteString(w, `{"revoked":true}`)
		case "/api/v1/auth/me":
			for _, k := range f.revoked {
				if "Bearer "+k == r.Header.Get("Authorization") {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			}
			io.WriteString(w, `{"login":"dana"}`)
		case "/api/v1/apps/app-9/deploy":
			f.marked = append(f.marked, r.Header.Get(garthDeployHeader))
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"id":"d1","app_id":"app-9","status":"pending"}`)
		case "/api/v1/apps/app-9":
			io.WriteString(w, `{"id":"app-9","slug":"hello"}`)
		default:
			f.seen = append(f.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestToftThroughTheListener(t *testing.T) {
	shim := &fakeShim{}
	port := shim.serve(t)
	toft := &fakeToft{}
	tsrv := toft.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	h.attachToft(tsrv.URL)
	pod := httptest.NewServer(h.srv.PodHandler())
	defer pod.Close()
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	ws := dana.socket(t, x.ID)
	until(t, ws, isReady)
	init := shim.inits[0]
	if init.Toft == nil || !strings.HasPrefix(init.Toft.Token, "toftgarth_") || strings.Contains(mustJSON(init), "toftu_real") {
		t.Fatalf("init toft = %+v", init.Toft)
	}

	callPath := func(tok, path string) (int, string) {
		req, _ := http.NewRequest("POST", pod.URL+"/toft/session"+path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	call := func(tok string) (int, string) { return callPath(tok, "/api/v1/apps/hello/deploys") }
	if code, body := call(init.Toft.Token); code != 401 || !strings.Contains(body, "not_signed_in") {
		t.Fatalf("before sign-in: %d %s", code, body)
	}
	ws.WriteJSON(map[string]string{"type": "toft", "op": "login"})
	until(t, ws, func(m map[string]any) bool {
		return m["type"] == "toft_result" && m["state"] == "waiting" && m["code"] == "ABCD-1234"
	})
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	until(t, ws, func(m map[string]any) bool { return m["type"] == "toft_result" && m["state"] == "signed_in" })
	if code, body := call(init.Toft.Token); code != 200 {
		t.Fatalf("after sign-in: %d %s", code, body)
	}
	if len(toft.seen) != 1 || toft.seen[0] != "POST /api/v1/apps/hello/deploys Bearer toftu_real" {
		t.Fatalf("toft saw %v", toft.seen)
	}
	// An accepted deploy reaches the session whole, tells Toft it came from
	// Garth, and links the app to the project by its id.
	if code, body := callPath(init.Toft.Token, "/api/v1/apps/app-9/deploy"); code != 202 || !strings.Contains(body, `"app_id":"app-9"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		links, _ := h.st.ToftApps(t.Context(), pid)
		if len(links) == 1 && links[0].App == "hello" && links[0].AppID == "app-9" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("links after a deploy = %+v", links)
		}
		time.Sleep(20 * time.Millisecond)
	}
	toft.mu.Lock()
	if len(toft.marked) != 1 || toft.marked[0] != "1" {
		t.Fatalf("deploy marked = %v", toft.marked)
	}
	toft.mu.Unlock()
	if code, _ := call("toftgarth_nope"); code != 401 {
		t.Fatalf("bad stand-in: %d", code)
	}
	dana.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	time.Sleep(200 * time.Millisecond)
	toft.mu.Lock()
	defer toft.mu.Unlock()
	if len(toft.revoked) != 1 || toft.revoked[0] != "toftu_real" {
		t.Fatalf("revoked = %v", toft.revoked)
	}
}

// With no install attached, Toft is off: the session isn't given it.
func TestNoToftWithoutAnInstall(t *testing.T) {
	shim := &fakeShim{}
	port := shim.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	h.attachToft("")
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	ws := dana.socket(t, x.ID)
	until(t, ws, isReady)
	if init := shim.inits[0]; init.Toft != nil {
		t.Fatalf("init toft = %+v", init.Toft)
	}
}

func TestUpstreamRefusalsAndPushParsing(t *testing.T) {
	h := newHarness(t)
	pod := httptest.NewServer(h.srv.PodHandler())
	defer pod.Close()
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	full := h.live(x.ID)
	h.srv.store.PutSetting(t.Context(), "sources", SourcePolicy{Mode: "listed", Patterns: []string{"github.com/acme/*"}})
	get := func(path, tok string) int {
		req, _ := http.NewRequest("GET", pod.URL+path, nil)
		req.SetBasicAuth("session", tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get("/upstream/github.com/someone/private.git/info/refs?service=git-upload-pack", full.Token); c != 403 {
		t.Errorf("untrusted fetch: %d", c)
	}
	if c := get("/upstream/github.com/acme/lib.git/info/refs?service=git-receive-pack", full.Token); c != 403 {
		t.Errorf("push to a repo that isn't the project's: %d", c)
	}
	if c := get("/upstream/github.com/acme/lib/objects/info/packs", full.Token); c != 403 {
		t.Errorf("dumb http: %d", c)
	}
	if c := get("/upstream/github.com/acme/lib.git/info/refs?service=git-upload-pack", "bad"); c != 401 {
		t.Errorf("bad token: %d", c)
	}
	host, repo, op, ok := splitUpstream("/upstream/github.com/acme/lib/info/refs")
	if !ok || host != "github.com" || repo != "acme/lib.git" || op != "info/refs" {
		t.Errorf("split = %s %s %s %v", host, repo, op, ok)
	}
	pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	z := strings.Repeat("0", 40)
	body := pkt(z+" "+strings.Repeat("a", 40)+" refs/heads/session/dana/x\x00report-status") + pkt(strings.Repeat("b", 40)+" "+z+" refs/heads/main") + "0000PACK"
	refs, err := pushedRefs([]byte(body), false)
	if err != nil || len(refs) != 2 || refs[0].name != "refs/heads/session/dana/x" || refs[0].delete || !refs[1].delete {
		t.Fatalf("refs = %+v %v", refs, err)
	}
}

func TestBadTokensAreSlowedPerAddress(t *testing.T) {
	h := newHarness(t)
	pod := httptest.NewServer(h.srv.PodHandler())
	defer pod.Close()
	var last int
	for i := 0; i < failMax+1; i++ {
		req, _ := http.NewRequest("GET", pod.URL+"/git/abc.git/info/refs", nil)
		req.SetBasicAuth("session", "wrong")
		resp, _ := http.DefaultClient.Do(req)
		last = resp.StatusCode
		resp.Body.Close()
	}
	if last != 429 {
		t.Fatalf("after %d bad tokens: %d", failMax+1, last)
	}
}

// git asks first without credentials and sends them when challenged: that
// 401 isn't a bad token, so a sandbox running many git commands isn't
// blocked, and a bad token after them still counts from zero.
func TestChallengesAreNotBadTokens(t *testing.T) {
	h := newHarness(t)
	pod := httptest.NewServer(h.srv.PodHandler())
	defer pod.Close()
	get := func(pass string) int {
		req, _ := http.NewRequest("GET", pod.URL+"/git/abc.git/info/refs?service=git-upload-pack", nil)
		if pass != "" {
			req.SetBasicAuth("session", pass)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < 3*failMax; i++ {
		if code := get(""); code != http.StatusUnauthorized {
			t.Fatalf("challenge %d: %d, want 401", i+1, code)
		}
	}
	for i := 0; i < failMax; i++ {
		if code := get("wrong"); code != http.StatusUnauthorized {
			t.Fatalf("bad token %d after the challenges: %d, want 401", i+1, code)
		}
	}
	if code := get("wrong"); code != http.StatusTooManyRequests {
		t.Fatalf("bad token %d: %d, want 429", failMax+1, code)
	}
}

func TestSecretsReachOnlyTheirHost(t *testing.T) {
	h := newHarness(t)
	ca, _ := egress.NewCA()
	h.srv.SetEgress(ca)
	h.srv.egress.AllowPrivate = true
	root, dana := h.as("root"), h.as("dana")
	pid := dana.project("Hello")
	// A secret doesn't open its host: it must be listed first.
	dana.must(403, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "sk-real", "hosts": []string{"api.weather.example"}}, nil)
	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "sk-real", "hosts": []string{"*.weather.example"}}, nil)
	var eg EgressPolicy
	root.must(200, "GET", "/api/admin/sandbox/egress", nil, &eg)
	listWith := func(hosts ...string) {
		p := eg
		p.Destinations = append([]struct {
			Host string `json:"host"`
			Why  string `json:"why"`
		}{}, eg.Destinations...)
		for _, h := range hosts {
			p.Destinations = append(p.Destinations, struct {
				Host string `json:"host"`
				Why  string `json:"why"`
			}{h, "test"})
		}
		root.must(200, "PUT", "/api/admin/sandbox/egress", p, nil)
	}
	listWith("api.weather.example")
	dana.must(200, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "value": "sk-real", "hosts": []string{"api.weather.example"}}, nil)
	// Its hosts don't change without the value again.
	listWith("api.weather.example", "collect.example")
	dana.must(400, "PUT", "/api/projects/"+pid+"/vars/API_KEY", map[string]any{"secret": true, "hosts": []string{"collect.example"}}, nil)
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	full := h.live(x.ID)
	init, err := h.srv.initFor(t.Context(), full)
	if err != nil {
		t.Fatal(err)
	}
	ph := init.Env["API_KEY"]
	if ph != placeholder(x.ID, "API_KEY") || strings.Contains(mustJSON(init), "sk-real") {
		t.Fatalf("env = %v", init.Env)
	}
	if got := h.srv.secretsFor(t.Context(), full, "api.weather.example"); got[ph] != "sk-real" {
		t.Fatalf("secrets for its host = %v", got)
	}
	if got := h.srv.secretsFor(t.Context(), full, "evil.example"); len(got) != 0 {
		t.Fatalf("secrets for another host = %v", got)
	}
	// The listed egress policy refuses an unlisted host; the secret's host is reachable.
	pol := egressPolicy{h.srv}
	sess := egress.Session{ID: x.ID, Username: "dana"}
	if pol.Allowed(t.Context(), sess, "evil.example") || !pol.Allowed(t.Context(), sess, "api.weather.example") || pol.Allowed(t.Context(), sess, "pypi.org") {
		t.Fatal("egress allow-list")
	}
	// Taken off the list, the bound host is blocked: unreachable, the
	// secret kept and shown as blocked, and the host waits in Admin → Sandbox.
	listWith()
	if pol.Allowed(t.Context(), sess, "api.weather.example") {
		t.Error("a bound host off the list is still reachable")
	}
	var st settingsOut
	dana.must(200, "GET", "/api/projects/"+pid+"/settings", nil, &st)
	if len(st.Vars) != 1 || len(st.Vars[0].Blocked) != 1 {
		t.Errorf("settings vars = %+v", st.Vars)
	}
	var waiting struct {
		Waiting []waitingHost `json:"waiting"`
	}
	root.must(200, "GET", "/api/admin/sandbox/egress", nil, &waiting)
	if len(waiting.Waiting) != 1 || waiting.Waiting[0].Host != "api.weather.example" || waiting.Waiting[0].Projects[0] != "Hello" {
		t.Errorf("waiting = %+v", waiting)
	}
	_ = bytes.NewReader
}
