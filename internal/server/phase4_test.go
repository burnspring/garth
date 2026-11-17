package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// The Toft route passes what the agent's toft uses and nothing that manages
// keys, sign-ins or the install.
func TestToftRouteAllowed(t *testing.T) {
	for p, want := range map[string]bool{
		"/api/v1/apps":                          true,
		"/api/v1/apps/hello/deployments/3/logs": true,
		"/api/v1/store/a/b.csv":                 true,
		"/api/v1/auth/me":                       true,
		"/api/v1/me":                            true,
		"/api/v1/me/capabilities":               true,
		"/api/v1/me/api-keys":                   false,
		"/api/v1/me/api-keys/k1":                false,
		"/api/v1/auth/cli/device":               false,
		"/api/v1/auth/token-exchange":           false,
		"/api/v1/admin/api-keys":                false,
		"/api/v1/users/1/api-keys":              false,
		"/api/v1/apps/../me/api-keys":           false,
		"/api/v1/appsx":                         false,
		"/":                                     false,
	} {
		if got := toftRouteAllowed(p); got != want {
			t.Errorf("%s: allowed = %v, want %v", p, got, want)
		}
	}
}

// A push's ref commands are read without holding the pack, and what is
// forwarded is the body exactly as it came.
func TestPushedRefsStreams(t *testing.T) {
	pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	z, a := strings.Repeat("0", 40), strings.Repeat("a", 40)
	pack := bytes.Repeat([]byte("PACKDATA"), 1<<16)
	plain := append([]byte(pkt(z+" "+a+" refs/heads/session/dana/1\x00report-status")+"0000"), pack...)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(plain)
	zw.Close()
	for name, body := range map[string][]byte{"plain": plain, "gzip": gz.Bytes()} {
		src := &countingReader{r: bytes.NewReader(body)}
		refs, replay, err := pushedRefsFrom(src, name == "gzip")
		if err != nil || len(refs) != 1 || refs[0].name != "refs/heads/session/dana/1" || refs[0].delete {
			t.Fatalf("%s: refs = %+v, %v", name, refs, err)
		}
		if name == "plain" && src.n > 8192 {
			t.Errorf("read %d bytes of a %d byte push to find its refs", src.n, len(body))
		}
		got, _ := io.ReadAll(replay)
		if !bytes.Equal(got, body) {
			t.Errorf("%s: the forwarded body differs from the one sent (%d vs %d bytes)", name, len(got), len(body))
		}
	}
	// Commands that never end are refused once the bound is read, not buffered.
	endless := io.MultiReader(strings.NewReader(""), &repeat{[]byte(pkt(z + " " + a + " refs/heads/x"))})
	if _, _, err := pushedRefsFrom(endless, false); err == nil {
		t.Error("an endless command list was accepted")
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

type repeat struct{ b []byte }

func (r *repeat) Read(p []byte) (int, error) { return copy(p, r.b), nil }

// What a pod sends is kept only up to a byte bound.
func TestHubHistoryIsBoundedInBytes(t *testing.T) {
	h := &hub{clients: map[*hubClient]bool{}, waiters: map[string]chan map[string]any{}, tools: map[string]toolCall{}}
	big := []byte(`{"type":"status","text":"` + strings.Repeat("x", 4<<20) + `"}`)
	for i := 0; i < 40; i++ {
		h.fromPod(big)
	}
	if h.histSize > historyBytes+len(big) || len(h.history) > historyBytes/len(big)+1 {
		t.Fatalf("history holds %d MB in %d messages", h.histSize>>20, len(h.history))
	}
	sum := 0
	for _, m := range h.history {
		sum += len(m)
	}
	if sum != h.histSize {
		t.Fatalf("histSize = %d, the history is %d", h.histSize, sum)
	}
	c := &hubClient{out: make(chan []byte, 2048)}
	for i := 0; i < 40; i++ {
		c.offer(big)
	}
	if q := c.queued.Load(); q > clientQueueBytes {
		t.Fatalf("%d MB queued for one browser", q>>20)
	}
}

// A repository someone lists is theirs to read, and one listed before that
// was checked serves only the project's owner.
func TestOtherRepositoriesNeedAReader(t *testing.T) {
	readable := map[string]bool{}
	h := newHarness(t, func(c *Config) {
		c.RepoReadable = func(_ context.Context, _ int64, rp string) bool { return readable[rp] }
	})
	h.srv.store.PutSetting(t.Context(), "sources", SourcePolicy{Mode: "listed", Patterns: []string{"github.com/acme/*"}})
	dana, alice := h.as("dana"), h.as("alice")
	pid := dana.project("Hello")
	set := func(repos ...string) int {
		c, _ := dana.do("PATCH", "/api/projects/"+pid+"/settings", map[string]any{"fetch_repos": repos}, nil)
		return c
	}
	if c := set("github.com/victim/private"); c != 403 {
		t.Fatalf("listing a repository the owner can't read: %d", c)
	}
	if c := set("github.com/acme/lib"); c != 200 {
		t.Fatalf("listing a trusted source: %d", c)
	}
	readable["github.com/dana/mine"] = true
	if c := set("github.com/dana/mine"); c != 200 {
		t.Fatalf("listing a repository the owner can read: %d", c)
	}
	p, _ := h.st.Project(t.Context(), pid)
	du, _ := h.st.UserByName(t.Context(), "dana")
	au, _ := h.st.UserByName(t.Context(), "alice")
	_ = alice
	if !h.srv.mayFetch(t.Context(), p, au.ID, "github.com/dana/mine.git") {
		t.Error("a teammate can't fetch a repository its owner could read")
	}
	// One declared before the check existed: in the list, never verified.
	h.st.PutSetting(t.Context(), "fetch_verified."+pid, []string{})
	if h.srv.mayFetch(t.Context(), p, au.ID, "github.com/dana/mine") {
		t.Error("a teammate's token fetches a repository nobody was checked against")
	}
	if !h.srv.mayFetch(t.Context(), p, du.ID, "github.com/dana/mine") {
		t.Error("the owner can't fetch what they declared")
	}
	if h.srv.mayFetch(t.Context(), p, du.ID, "github.com/victim/private") {
		t.Error("an undeclared repository is fetched")
	}
}

// An unbound name isn't taken by whoever the provider maps to it when it is
// an administrator's or carries someone else's email.
func TestReservedNames(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.st.EnsureUser(ctx, "shared")   // a share before a first visit
	h.st.EnsureUser(ctx, "withmail") // one an administrator gave an email
	wm, _ := h.st.UserByName(ctx, "withmail")
	mail := "sam@corp.example"
	h.st.PatchUser(ctx, wm.ID, store.UserPatch{Email: &mail})
	for _, c := range []struct {
		name, email string
		want        bool
	}{
		{"nobody", "x@other.example", false},
		{"shared", "", false},
		{"root", "root@other.example", true},
		{"root", "", true},
		{"withmail", "sam@other.example", true},
		{"withmail", "", true},
		{"withmail", "SAM@corp.example", false},
	} {
		if got := h.srv.reserved(ctx, c.name, c.email); got != c.want {
			t.Errorf("reserved(%s, %q) = %v, want %v", c.name, c.email, got, c.want)
		}
	}
	if n, _ := h.srv.freeUsername(ctx, "root", "https://idp|123", "root@other.example"); n != "root-2" {
		t.Errorf("a stranger mapped to the administrator's name became %q", n)
	}
}

// Losing access to a project ends the person's session on it at once.
func TestRemovedMemberSessionEnds(t *testing.T) {
	h := newHarness(t)
	dana, alice := h.as("dana"), h.as("alice")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "alice", "role": "editor"}}, nil)
	var x, mine store.Session
	alice.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &mine)
	alice.waitState(x.ID, "running")
	tok := h.live(x.ID).Token
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{}, nil)
	if cur, _ := h.st.Session(t.Context(), x.ID); cur.State != store.SessionStopped {
		t.Fatalf("the removed member's session is %s", cur.State)
	}
	if _, err := h.st.SessionByToken(t.Context(), tok); err == nil {
		t.Error("its token still works")
	}
	if cur, _ := h.st.Session(t.Context(), mine.ID); cur.State == store.SessionStopped {
		t.Error("the owner's own session was ended too")
	}
}

// A session token is taken only from its own pod's address.
func TestTokenBoundToItsPod(t *testing.T) {
	for _, mode := range []string{"enforce", "log", "off"} {
		h := newHarness(t, func(c *Config) { c.PodBind = mode })
		pod := httptest.NewServer(h.srv.PodHandler())
		dana := h.as("dana")
		pid := dana.project("Hello")
		var x store.Session
		dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
		dana.waitState(x.ID, "running")
		full := h.live(x.ID)
		get := func() int {
			req, _ := http.NewRequest("GET", pod.URL+"/git/"+pid+".git/info/refs?service=git-upload-pack", nil)
			req.SetBasicAuth("session", full.Token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		if c := get(); c != 200 { // the fake sandbox's pod is 127.0.0.1, where this comes from
			t.Fatalf("%s: from its own pod: %d", mode, c)
		}
		h.srv.notePodAddr(full.Claim, "10.9.9.9")
		want := 200
		if mode == "enforce" {
			want = 401
		}
		if c := get(); c != want {
			t.Errorf("%s: from another address: %d, want %d", mode, c, want)
		}
		pod.Close()
	}
}

// The init a shim is sent verifies under the key GARTH_INIT_KEY carries, and
// names the pod it is for.
func TestInitIsSigned(t *testing.T) {
	h := newHarness(t)
	m := initMsg{Type: "init", Token: "tok", SessionID: "s1", PodIP: "10.1.2.3"}
	if err := h.srv.signInit(&m); err != nil {
		t.Fatal(err)
	}
	k, _, _ := h.srv.signingKey()
	sig, _ := base64.StdEncoding.DecodeString(m.Sig)
	sum := sha256.Sum256([]byte(m.Signed))
	if len(sig) != 64 || !ecdsa.Verify(&k.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature doesn't verify")
	}
	var inner initMsg
	if json.Unmarshal([]byte(m.Signed), &inner) != nil || inner.Token != "tok" || inner.PodIP != "10.1.2.3" || inner.Sig != "" {
		t.Fatalf("signed = %s", m.Signed)
	}
	// For the shim's own test of the same bytes (sandbox/shim/test).
	if out := os.Getenv("GARTH_INIT_FIXTURE"); out != "" {
		key, _ := h.srv.InitKey()
		b, _ := json.Marshal(map[string]any{"key": key, "msg": m})
		os.WriteFile(out, b, 0o600)
	}
}

// A project's repository stops taking pushes at its size limit.
func TestRepositorySizeLimit(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.RepoMaxBytes = 1 })
	dana := h.as("dana")
	pid := dana.project("Hello")
	x := store.Session{ID: "s1", ProjectID: pid, Username: "dana"}
	if !h.srv.repoFull(t.Context(), x) {
		t.Error("a repository over its limit isn't full")
	}
	h.srv.cfg.RepoMaxBytes = 1 << 30
	if h.srv.repoFull(t.Context(), x) {
		t.Error("a small repository is full")
	}
	_ = time.Second
}
