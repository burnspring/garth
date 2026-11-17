package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/burnspring/garth/internal/store"
)

// fakeShim stands in for the pod: it takes init, says Ready, answers a
// prompt with Pi-shaped events, and snapshots on request.
type fakeShim struct {
	mu        sync.Mutex
	inits     []initMsg
	snapshots int
	failSnap  bool
	got       []map[string]any // every message after init
}

func (f *fakeShim) received(typ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.got {
		if m["type"] == typ {
			n++
		}
	}
	return n
}

func (f *fakeShim) serve(t *testing.T) int {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		var init initMsg
		if c.ReadJSON(&init) != nil {
			return
		}
		f.mu.Lock()
		f.inits = append(f.inits, init)
		f.mu.Unlock()
		c.WriteJSON(map[string]string{"type": "status", "text": "Ready on branch " + init.Branch + "."})
		for {
			var m map[string]any
			if c.ReadJSON(&m) != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, m)
			f.mu.Unlock()
			switch m["type"] {
			case "control":
				f.mu.Lock()
				f.snapshots++
				fail := f.failSnap
				f.mu.Unlock()
				res := map[string]any{"type": "control_result", "op": m["op"]}
				if fail {
					res["error"] = "disk full"
				}
				c.WriteJSON(res)
			case "pi":
				cmd := m["cmd"].(map[string]any)
				if cmd["type"] != "prompt" {
					continue
				}
				ts := time.Now().UnixMilli()
				c.WriteJSON(map[string]any{"type": "pi", "event": map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": cmd["message"], "timestamp": ts}}})
				c.WriteJSON(map[string]any{"type": "pi", "event": map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "timestamp": ts + 1,
					"content": []map[string]any{{"type": "text", "text": "Looking."}, {"type": "toolCall", "id": "t1", "name": "bash", "arguments": map[string]string{"command": "ls"}}}}}})
				c.WriteJSON(map[string]any{"type": "pi", "event": map[string]any{"type": "tool_execution_end", "toolCallId": "t1", "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "app.py"}}}}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	n, _ := strconv.Atoi(port)
	return n
}

func (c *client) socket(t *testing.T, sessionID string) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(c.h.http.URL, "http") + "/api/sessions/" + sessionID + "/ws"
	hdr := http.Header{}
	req, _ := http.NewRequest("GET", c.h.http.URL, nil)
	for _, ck := range c.c.Jar.Cookies(req.URL) {
		hdr.Add("Cookie", ck.Name+"="+ck.Value)
	}
	ws, resp, err := websocket.DefaultDialer.Dial(u, hdr)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("dial: %v (%d)", err, code)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

// until reads messages until one matches.
func until(t *testing.T, ws *websocket.Conn, match func(map[string]any) bool) map[string]any {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var m map[string]any
		if err := ws.ReadJSON(&m); err != nil {
			t.Fatalf("waiting: %v", err)
		}
		if match(m) {
			return m
		}
	}
}

func isReady(m map[string]any) bool {
	return m["type"] == "status" && strings.HasPrefix(m["text"].(string), "Ready")
}

func TestHubGuestsTranscriptPauseResume(t *testing.T) {
	shim := &fakeShim{}
	port := shim.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	dana, alice := h.as("dana"), h.as("alice")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "alice", "role": "editor"}}, nil)
	dana.must(200, "PATCH", "/api/me/profile", map[string]string{"personal_instructions": "Small commits."}, nil)
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")

	owner := dana.socket(t, x.ID)
	until(t, owner, isReady)
	if shim.inits[0].PersonalInstructions != "Small commits." || shim.inits[0].Token == "" {
		t.Fatalf("init = %+v", shim.inits[0])
	}

	// Alice isn't invited yet.
	if _, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(h.http.URL, "http")+"/api/sessions/"+x.ID+"/ws", nil); err == nil || resp.StatusCode != 401 {
		t.Fatalf("anonymous join: %v", err)
	}
	dana.must(200, "PUT", "/api/sessions/"+x.ID+"/guests", []map[string]string{{"username": "alice", "access": "watch"}}, nil)
	guest := alice.socket(t, x.ID)
	until(t, guest, isReady) // the history replays
	var gs []guestOut
	dana.must(200, "GET", "/api/sessions/"+x.ID+"/guests", nil, &gs)
	if len(gs) != 1 || !gs[0].Online {
		t.Fatalf("guests = %+v", gs)
	}

	// A watching guest's prompt goes nowhere; the owner's reaches both.
	guest.WriteJSON(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": "rm -rf"}})
	owner.WriteJSON(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": "list the files"}})
	got := until(t, guest, func(m map[string]any) bool { return m["type"] == "pi" })
	if ev := got["event"].(map[string]any)["message"].(map[string]any); ev["content"] != "list the files" {
		t.Fatalf("guest saw %v, want the owner's prompt first", ev)
	}
	until(t, owner, func(m map[string]any) bool {
		ev, _ := m["event"].(map[string]any)
		return ev != nil && ev["type"] == "tool_execution_end"
	})

	time.Sleep(50 * time.Millisecond)
	var tr struct {
		Entries []transcriptEntryOut
		Outcome map[string]any
	}
	dana.must(200, "GET", "/api/sessions/"+x.ID+"/transcript", nil, &tr)
	roles := []string{}
	for _, e := range tr.Entries {
		roles = append(roles, e.Role)
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool" || tr.Entries[3].Tool.Summary != "ls" || tr.Entries[3].Tool.Output != "app.py" || tr.Outcome["kind"] != "nothing" {
		t.Fatalf("transcript = %v %+v", roles, tr)
	}

	// A failed snapshot keeps the pod; a good one pauses.
	shim.mu.Lock()
	shim.failSnap = true
	shim.mu.Unlock()
	if code, body := dana.do("POST", "/api/sessions/"+x.ID+"/pause", nil, nil); code != 409 || !strings.Contains(body, "disk full") {
		t.Fatalf("pause with a failed snapshot: %d %s", code, body)
	}
	if h.sb.live() != 1 {
		t.Fatal("the pod went without its work saved")
	}
	shim.mu.Lock()
	shim.failSnap = false
	shim.mu.Unlock()
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/pause", nil, &x)
	if x.State != "paused" || h.sb.live() != 0 {
		t.Fatalf("paused = %s, pods = %d", x.State, h.sb.live())
	}
	old := h.live(x.ID)
	if _, err := h.st.SessionByToken(t.Context(), old.Token); err == nil {
		t.Error("a paused session's token still works")
	}
	// Starting again resumes it, on a new claim and token.
	var again store.Session
	dana.must(200, "POST", "/api/projects/"+pid+"/sessions", nil, &again)
	dana.waitState(x.ID, "running")
	cur := h.live(x.ID)
	if again.ID != x.ID || cur.Claim == old.Claim || cur.Token == old.Token {
		t.Fatalf("resume: %+v vs %+v", cur, old)
	}

	// The reaper pauses an idle session.
	h.st.PutSetting(t.Context(), "policies", map[string]any{"session_idle_minutes": 5})
	ago := time.Now().Add(-10 * time.Minute).Unix()
	h.st.DB().Exec(`UPDATE sessions SET created_at = ?, last_activity = ? WHERE id = ?`, ago, ago, x.ID)
	h.srv.reap(t.Context())
	h.srv.Wait()
	if cur, _ := h.st.Session(t.Context(), x.ID); cur.State != "paused" {
		t.Fatalf("idle session = %s", cur.State)
	}
	var adm []adminSessionOut
	h.as("root").must(200, "GET", "/api/admin/sessions", nil, &adm)
	if len(adm) != 1 || adm[0].State != "paused" {
		t.Fatalf("admin sessions = %+v", adm)
	}
	_ = json.Marshal
}

// A guest's message reaches the shim only as the hub read it: keys that
// differ by case from the ones the shim reads don't get a terminal or a
// prompt past a check that saw something harmless.
func TestHubGuestCannotSmuggleByKeyCase(t *testing.T) {
	shim := &fakeShim{}
	port := shim.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	dana, alice := h.as("dana"), h.as("alice")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "alice", "role": "editor"}}, nil)
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	owner := dana.socket(t, x.ID)
	until(t, owner, isReady)

	smuggled := []string{
		`{"type":"term","op":"open","id":"x","Type":"git","OP":"status"}`,
		`{"type":"pi","cmd":{"type":"prompt","message":"rm -rf"},"CMD":{"type":"get_state"}}`,
		`{"type":"pi","cmd":{"type":"prompt","message":"rm -rf","Type":"get_state"}}`,
		`{"type":"fs","op":"write","path":"a","data":"","Op":"ports"}`,
		`{"type":"git","op":"commit_push","oP":"status"}`,
	}
	for _, access := range []string{"watch", "drive"} {
		dana.must(200, "PUT", "/api/sessions/"+x.ID+"/guests", []map[string]string{{"username": "alice", "access": access}}, nil)
		guest := alice.socket(t, x.ID)
		until(t, guest, isReady)
		for _, m := range smuggled {
			if err := guest.WriteMessage(websocket.TextMessage, []byte(m)); err != nil {
				t.Fatal(err)
			}
		}
		// Something allowed, sent last: once the shim has it, the rest were dropped.
		guest.WriteJSON(map[string]any{"type": "git", "op": "status", "extra": 1})
		deadline := time.Now().Add(3 * time.Second)
		for shim.received("git") == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		shim.mu.Lock()
		for _, m := range shim.got {
			if m["type"] != "git" || m["op"] != "status" {
				t.Errorf("as %s the shim got %v", access, m)
			}
		}
		shim.got = nil
		shim.mu.Unlock()
		guest.Close()
	}
	if drove, _ := h.st.GuestDrove(t.Context(), x.ID); drove {
		t.Error("nothing a guest sent reached the agent, yet the session is marked as driven")
	}
}

// Once a guest has driven a pod, it doesn't act as its person again —
// whoever is connected — until the session resumes on a new one.
func TestGuestDroveIsSticky(t *testing.T) {
	shim := &fakeShim{}
	port := shim.serve(t)
	h := newHarness(t, func(c *Config) { c.ShimPort = port })
	dana, alice := h.as("dana"), h.as("alice")
	pid := dana.project("Hello")
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "alice", "role": "editor"}}, nil)
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	dana.waitState(x.ID, "running")
	owner := dana.socket(t, x.ID)
	until(t, owner, isReady)
	dana.must(200, "PUT", "/api/sessions/"+x.ID+"/guests", []map[string]string{{"username": "alice", "access": "drive"}}, nil)
	guest := alice.socket(t, x.ID)
	until(t, guest, isReady)
	if !h.srv.guestDriving(x.ID) {
		t.Fatal("a connected guest who may drive isn't counted")
	}
	guest.WriteJSON(map[string]any{"type": "pi", "cmd": map[string]any{"type": "prompt", "message": "sleep 60; git fetch"}})
	until(t, owner, func(m map[string]any) bool { return m["type"] == "pi" })
	guest.Close()
	dana.must(200, "PUT", "/api/sessions/"+x.ID+"/guests", []map[string]string{}, nil)
	time.Sleep(50 * time.Millisecond)
	if !h.srv.guestDriving(x.ID) {
		t.Fatal("the guest left, and the pod they drove acts as its person again")
	}
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/pause", nil, nil)
	dana.must(200, "POST", "/api/sessions/"+x.ID+"/resume", nil, nil)
	dana.waitState(x.ID, "running")
	if h.srv.guestDriving(x.ID) {
		t.Fatal("a new pod still counts as driven by a guest")
	}
}
