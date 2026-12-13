package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/burnspring/garth/internal/store"
)

// maxBrowserMessage caps one message from a browser, as the shim caps
// what it takes (maxPayload).
const maxBrowserMessage = 40 << 20

func (s *Server) upgrader() *websocket.Upgrader {
	return &websocket.Upgrader{
		ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10,
		// Same-origin only: the page is served by this listener.
		CheckOrigin: s.sameOriginOK,
	}
}

// A hub is one live session's connection to its pod's shim, shared by
// everyone in the session: its person, and guests watching or driving. The
// control plane holds the only connection to the shim; browsers never reach
// it, and send only the message families their access allows.
type hub struct {
	s  *Server
	id string

	ready chan struct{} // closed once connected (or failed)
	err   error

	writeMu sync.Mutex
	pod     *websocket.Conn

	mu       sync.Mutex
	clients  map[*hubClient]bool
	history  [][]byte
	histSize int                            // bytes in history
	waiters  map[string]chan map[string]any // control replies by op
	tools    map[string]toolCall            // tool calls seen, for the transcript
	lastSent time.Time                      // the last prompt from a person
	// toftRefused is when the agent's toft was last refused for not being
	// signed in; a sign-in after it tells the agent to carry on.
	toftRefused time.Time
	closed      bool
	// dropped is how many messages have rolled out of history since the
	// hub began: message i of all time is history[i-dropped].
	dropped int
	// readyMsg is the shim's "Ready on branch …" line, and readyAt its
	// place among all messages. It is said once; a browser joining after it
	// rolled out of history is sent it anyway, or its page never enables.
	readyMsg []byte
	readyAt  int
	// terms is which browser opened each terminal: its output goes to that
	// browser alone, and the terminal closes when that browser leaves.
	terms map[string]*hubClient
}

type toolCall struct{ Name, Summary string }

type hubClient struct {
	user  store.User
	login string // the sign-in it came on, so revoking that sign-in drops it
	// session and project are what it joined, to check its access again.
	session, project string
	access           string // owner | drive | watch
	out              chan []byte
	queued           atomic.Int64 // bytes waiting in out
	conn             *websocket.Conn
}

// offer queues a message for the browser, unless it is too far behind: the
// pod decides how much it sends, so what waits for a slow browser is
// bounded in bytes as well as in messages.
func (c *hubClient) offer(b []byte) bool {
	if c.queued.Load()+int64(len(b)) > clientQueueBytes {
		return false
	}
	select {
	case c.out <- b:
		c.queued.Add(int64(len(b)))
		return true
	default:
		return false
	}
}

const (
	historyMax = 5000
	// What a pod sends is the pod's choice, so everything kept from it is
	// bounded in bytes: the history replayed to a browser that joins, what
	// waits for one browser, and one transcript entry.
	historyBytes     = 32 << 20
	clientQueueBytes = 64 << 20
	transcriptText   = 64 << 10
)

// Messages kept for a browser that joins later. Answers to one browser's
// question (git status, file reads) are passed on but not kept, nor is a
// terminal's output: it is its one browser's, and would push the
// conversation out of history.
func keep(typ string) bool {
	switch typ {
	case "git_result", "toft_result", "fs_result", "control_result", "pong", "term_out", "term_exit":
		return false
	}
	return true
}

// hubFor returns the session's hub, connecting to its pod if there is none.
func (s *Server) hubFor(x store.Session) *hub {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.hubs[x.ID]; ok {
		return h
	}
	h := &hub{s: s, id: x.ID, ready: make(chan struct{}), clients: map[*hubClient]bool{}, waiters: map[string]chan map[string]any{}, tools: map[string]toolCall{}, terms: map[string]*hubClient{}}
	s.hubs[x.ID] = h
	go h.run(x)
	return h
}

// liveHub returns the session's hub only if one is connected.
func (s *Server) liveHub(id string) *hub {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hubs[id]
}

func (h *hub) run(x store.Session) {
	ctx := context.Background()
	defer h.shutdown("Sandbox disconnected.")
	conn, err := h.connect(ctx, x)
	if err != nil {
		h.err = err
		close(h.ready)
		return
	}
	close(h.ready)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		h.fromPod(data)
	}
}

func (h *hub) connect(ctx context.Context, x store.Session) (*websocket.Conn, error) {
	// A socket can open the moment a session is created, before bringUp has
	// made its claim; asking for the claim then reads "gone". Wait for
	// bringUp's answer first.
	if err := h.s.awaitStart(ctx, x.ID, h.s.cfg.StartTimeout); err != nil {
		return nil, err
	}
	ip, err := h.s.sandbox.Address(ctx, x.Claim, h.s.cfg.StartTimeout)
	if err != nil {
		return nil, err
	}
	h.s.startNote(x.ID, "Connecting to the sandbox…")
	conn, err := dialShim(ctx, fmt.Sprintf("ws://%s:%d/", ip, h.s.cfg.ShimPort))
	if err != nil {
		return nil, fmt.Errorf("could not reach the sandbox: %w", err)
	}
	init, err := h.s.initFor(ctx, x)
	if err == nil {
		init.PodIP, init.IsolationCanary = ip, h.s.cfg.IsolationCanary
		err = h.s.signInit(&init)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	h.s.notePodAddr(x.Claim, ip)
	// The session may have ended while this connected: then the pod gets
	// nothing, the signed init least of all. Checked and sent under h.mu,
	// so close either comes first and is seen, or comes after and finds
	// the connection to close.
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		conn.Close()
		return nil, errors.New("the session ended")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(podWriteTimeout))
	if err := conn.WriteJSON(init); err != nil {
		conn.Close()
		return nil, err
	}
	h.writeMu.Lock()
	h.pod = conn
	h.writeMu.Unlock()
	return conn, nil
}

// shutdown tells everyone the pod went and drops the hub.
func (h *hub) shutdown(why string) {
	h.s.mu.Lock()
	if h.s.hubs[h.id] == h {
		delete(h.s.hubs, h.id)
	}
	h.s.mu.Unlock()
	h.mu.Lock()
	h.closed = true
	msg, _ := json.Marshal(map[string]string{"type": "status", "text": why})
	for c := range h.clients {
		c.offer(msg)
		close(c.out)
	}
	h.clients = map[*hubClient]bool{}
	h.terms = map[string]*hubClient{}
	for _, w := range h.waiters {
		close(w)
	}
	h.waiters = map[string]chan map[string]any{}
	h.mu.Unlock()
	h.writeMu.Lock()
	pod := h.pod
	h.writeMu.Unlock()
	if pod != nil {
		pod.Close()
	}
}

// close ends the hub from this side (the session paused or stopped). A hub
// still connecting is marked closed, so it never sends the pod its init.
func (h *hub) close(why string) {
	h.shutdown(why)
}

func (h *hub) fromPod(data []byte) {
	var m struct {
		Type  string          `json:"type"`
		Op    string          `json:"op"`
		ID    string          `json:"id"`
		Text  string          `json:"text"`
		Event json.RawMessage `json:"event"`
	}
	_ = json.Unmarshal(data, &m)
	if m.Type == "control_result" {
		var full map[string]any
		_ = json.Unmarshal(data, &full)
		h.mu.Lock()
		if w, ok := h.waiters[m.Op]; ok {
			delete(h.waiters, m.Op)
			w <- full
		}
		h.mu.Unlock()
		return
	}
	if m.Type == "isolation" {
		// The shim's answer to the canary: for the System page, not browsers.
		var r struct {
			OK     bool   `json:"ok"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(data, &r)
		h.s.noteIsolation(h.id, r.OK, r.Detail)
		return
	}
	if m.Type == "pi" {
		h.record(m.Event)
	}
	if m.Type == "git_result" && m.Op == "commit_push" {
		var r struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &r) == nil && r.Error == "" {
			if x, err := h.s.store.Session(context.Background(), h.id); err == nil {
				go h.s.pushUpstream(h, x)
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if m.Type == "term_out" || m.Type == "term_exit" {
		// A terminal's output is the browser's that opened it, no one else's.
		c := h.terms[m.ID]
		if m.Type == "term_exit" {
			delete(h.terms, m.ID)
		}
		if c != nil && h.clients[c] && !c.offer(data) {
			h.dropLocked(c)
		}
		return
	}
	if keep(m.Type) {
		if m.Type == "status" && strings.HasPrefix(m.Text, "Ready") {
			h.readyMsg, h.readyAt = data, h.dropped+len(h.history)
			// A fix the agent hasn't been told about yet (fix.go).
			go h.s.promptFix(h)
		}
		h.history = append(h.history, data)
		h.histSize += len(data)
		drop := 0
		for len(h.history)-drop > historyMax || (h.histSize > historyBytes && len(h.history)-drop > 1) {
			h.histSize -= len(h.history[drop])
			drop++
		}
		if drop > 0 {
			h.history = append([][]byte(nil), h.history[drop:]...)
			h.dropped += drop
		}
	}
	for c := range h.clients {
		if !c.offer(data) { // too slow: let it go rather than hold up everyone
			slog.Info("dropping browser: too far behind", "session", h.id, "user", c.user.Username, "queued", c.queued.Load(), "len", len(c.out))
			delete(h.clients, c)
			close(c.out)
		}
	}
}

const podWriteTimeout = 10 * time.Second

// send writes to the shim.
func (h *hub) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return h.write(b)
}

// write is every write to the shim: each with a fresh deadline (a deadline
// is absolute, and a write that missed one fails for good), and a failed
// write ends the hub rather than leave a session that reads but can't send.
func (h *hub) write(b []byte) error {
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if h.pod == nil {
		return errors.New("not connected")
	}
	_ = h.pod.SetWriteDeadline(time.Now().Add(podWriteTimeout))
	err := h.pod.WriteMessage(websocket.TextMessage, b)
	if err != nil {
		slog.Warn("hub: write to the sandbox failed", "session", h.id, "err", err)
		h.pod.Close() // run's read fails, and it shuts the hub down
	}
	return err
}

// control asks the shim to do something only the control plane may ask
// (a snapshot before a pause) and waits for its answer.
func (h *hub) control(ctx context.Context, op string, timeout time.Duration) (map[string]any, error) {
	w := make(chan map[string]any, 1)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, errors.New("the sandbox is not connected")
	}
	h.waiters[op] = w
	h.mu.Unlock()
	if err := h.send(map[string]string{"type": "control", "op": op}); err != nil {
		return nil, err
	}
	select {
	case r, ok := <-w:
		if !ok {
			return nil, errors.New("the sandbox went away")
		}
		if e, _ := r["error"].(string); e != "" {
			return r, errors.New(e)
		}
		return r, nil
	case <-time.After(timeout):
		h.mu.Lock()
		delete(h.waiters, op)
		h.mu.Unlock()
		return nil, fmt.Errorf("the sandbox didn't answer %s within %s", op, timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// join adds a browser. It returns what to send it before anything queued:
// the session's state (the Ready line, when history no longer has it) and
// the history so far. The caller's writer sends that first, then drains the
// queue, so a long history isn't cut to the queue's length.
func (h *hub) join(c *hubClient) ([][]byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	snap := make([][]byte, 0, len(h.history)+1)
	if h.readyMsg != nil && h.readyAt < h.dropped {
		snap = append(snap, h.readyMsg)
	}
	snap = append(snap, h.history...)
	h.clients[c] = true
	return snap, true
}

// leave takes a browser out, and closes the terminals it opened: nobody
// else can reach them, and the shim allows only a few.
func (h *hub) leave(c *hubClient) {
	h.mu.Lock()
	if h.clients[c] {
		delete(h.clients, c)
		close(c.out)
	}
	var ids []string
	for id, o := range h.terms {
		if o == c {
			ids = append(ids, id)
			delete(h.terms, id)
		}
	}
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return
	}
	for _, id := range ids {
		_ = h.send(map[string]string{"type": "term", "op": "close", "id": id})
	}
}

// dropLocked disconnects a browser; h.mu is held. Its reader then leaves,
// which closes its terminals.
func (h *hub) dropLocked(c *hubClient) {
	if h.clients[c] {
		delete(h.clients, c)
		close(c.out)
	}
}

// drop disconnects every browser that matches, telling it why first.
func (h *hub) drop(match func(*hubClient) bool, why string) int {
	msg, _ := json.Marshal(map[string]string{"type": "error", "message": why})
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.clients {
		if match(c) {
			slog.Info("dropping browser", "session", h.id, "user", c.user.Username, "why", why)
			c.offer(msg)
			h.dropLocked(c)
			n++
		}
	}
	return n
}

// dropClients disconnects matching browsers from every live session: a
// browser's access is checked when it connects, so whatever takes it away
// (a suspension, a revoked sign-in, losing the project) must also do this.
func (s *Server) dropClients(match func(*hubClient) bool, why string) int {
	s.mu.Lock()
	hs := make([]*hub, 0, len(s.hubs))
	for _, h := range s.hubs {
		hs = append(hs, h)
	}
	s.mu.Unlock()
	n := 0
	for _, h := range hs {
		n += h.drop(match, why)
	}
	return n
}

// dropUserClients disconnects the person's browsers from every session,
// theirs and those they are a guest in, except on keepLogin (may be "").
func (s *Server) dropUserClients(userID int64, keepLogin, why string) int {
	return s.dropClients(func(c *hubClient) bool {
		return c.user.ID == userID && (keepLogin == "" || c.login != keepLogin)
	}, why)
}

// dropLoginClients disconnects the browsers that came on one sign-in.
func (s *Server) dropLoginClients(loginID, why string) int {
	return s.dropClients(func(c *hubClient) bool { return c.login == loginID }, why)
}

// dropProjectClients disconnects guests and people on the project's
// sessions (projectID "" is every project) who may no longer be there: what
// a change to who has access calls, after the change.
func (s *Server) dropProjectClients(ctx context.Context, projectID string) int {
	n := 0
	for _, c := range s.allClients() {
		if (projectID == "" || c.project == projectID) && !s.clientAllowed(ctx, c) {
			c := c
			n += s.dropClients(func(o *hubClient) bool { return o == c }, "you no longer have access to this session")
		}
	}
	return n
}

// recheckClients disconnects every browser that may no longer be in its
// session; the reaper runs it each minute, behind what drops them at once.
func (s *Server) recheckClients(ctx context.Context) { s.dropProjectClients(ctx, "") }

// allClients lists every browser connected to any session.
func (s *Server) allClients() []*hubClient {
	s.mu.Lock()
	hs := make([]*hub, 0, len(s.hubs))
	for _, h := range s.hubs {
		hs = append(hs, h)
	}
	s.mu.Unlock()
	var out []*hubClient
	for _, h := range hs {
		h.mu.Lock()
		for c := range h.clients {
			out = append(out, c)
		}
		h.mu.Unlock()
	}
	return out
}

// clientAllowed says whether a connected browser may still be there: its
// sign-in live, its person active, the project still theirs to work on,
// and (for a guest) still invited at the same access. A failed lookup other
// than "not found" keeps it.
func (s *Server) clientAllowed(ctx context.Context, c *hubClient) bool {
	gone := func(err error) bool { return errors.Is(err, store.ErrNotFound) }
	if c.login != "" {
		if _, err := s.store.Login(ctx, c.login); gone(err) {
			return false
		}
	}
	u, err := s.store.UserByID(ctx, c.user.ID)
	if gone(err) || (err == nil && u.Status != store.StatusActive) {
		return false
	}
	if c.project != "" {
		if _, err := s.store.ProjectFor(ctx, c.project, c.user.ID); gone(err) {
			return false
		}
	}
	if c.access != "owner" && c.session != "" {
		g, err := s.store.Guest(ctx, c.session, c.user.ID)
		if gone(err) || (err == nil && g.Access != c.access) {
			return false
		}
	}
	return true
}

// online lists who is connected, by username.
func (h *hub) online() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]bool{}
	for c := range h.clients {
		out[c.user.Username] = true
	}
	return out
}

// guestDriving says whether someone other than the session's person can
// send it prompts right now: the pod listener then refuses to act as the
// person (fetching their repos, deploying as them).
func (h *hub) guestDriving() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.access == "drive" {
			return true
		}
	}
	return false
}

// browserMsg is a browser's message as the shim will read it: its keys
// exactly as written. The hub decides on these and sends the shim a message
// rebuilt from them, never the browser's own bytes — Go's struct decoding
// matches keys whatever their case and the shim's doesn't, so a check on one
// reading of the bytes says nothing about the other.
type browserMsg struct {
	fields map[string]json.RawMessage
	cmd    map[string]json.RawMessage // fields["cmd"], when it is an object
}

func lowerKey(k string) bool {
	if k == "" {
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// parseBrowser reads a browser's message. Every key the shim reads is
// lowercase, so a message with any other top-level key (or a variant of
// "type" inside cmd) is refused outright.
func parseBrowser(raw []byte) (browserMsg, bool) {
	var m browserMsg
	// Go's decoder lets invalid UTF-8 through in raw values; the shim's
	// reader doesn't, so such a message never goes on.
	if !utf8.Valid(raw) {
		return m, false
	}
	if json.Unmarshal(raw, &m.fields) != nil || m.fields == nil {
		return m, false
	}
	for k := range m.fields {
		if !lowerKey(k) {
			return m, false
		}
	}
	if c, ok := m.fields["cmd"]; ok {
		if json.Unmarshal(c, &m.cmd) != nil || m.cmd == nil {
			return m, false
		}
		for k := range m.cmd {
			if k != "type" && strings.EqualFold(k, "type") {
				return m, false
			}
		}
		b, err := json.Marshal(m.cmd)
		if err != nil {
			return m, false
		}
		m.fields["cmd"] = b
	}
	return m, true
}

func rawString(m map[string]json.RawMessage, k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}

func (m browserMsg) typ() string     { return rawString(m.fields, "type") }
func (m browserMsg) op() string      { return rawString(m.fields, "op") }
func (m browserMsg) cmdType() string { return rawString(m.cmd, "type") }

// bytes is the message to send the shim: the fields that were checked.
func (m browserMsg) bytes() []byte {
	b, _ := json.Marshal(m.fields)
	return b
}

// allowed says whether a browser with this access may send the message.
func allowed(access string, m browserMsg) bool {
	typ := m.typ()
	gitRead := typ == "git" && (m.op() == "status" || m.op() == "diff")
	switch access {
	case "owner":
		return typ == "pi" || typ == "git" || typ == "fs" || typ == "term"
	case "drive":
		// The agent, and reading the workspace; not the person's git, Toft or shell.
		if typ == "fs" {
			return m.op() == "list" || m.op() == "read" || m.op() == "ports"
		}
		return typ == "pi" || gitRead
	case "watch":
		// Only questions that change nothing.
		if typ == "pi" {
			t := m.cmdType()
			return t == "get_state" || t == "get_session_stats" || t == "get_messages"
		}
		if typ == "fs" {
			return m.op() == "ports" // what the preview can show
		}
		return gitRead
	}
	return false
}

// fromBrowser passes a browser's message on, if its access allows it.
func (h *hub) fromBrowser(c *hubClient, raw []byte) {
	m, ok := parseBrowser(raw)
	if !ok {
		return
	}
	typ := m.typ()
	// "Keep working": the person is here; the idle clock starts again.
	if typ == "keepalive" && c.access != "watch" {
		_ = h.s.store.TouchSession(context.Background(), h.id)
		return
	}
	// Toft is the control plane's to talk to, as the person: never the pod's.
	if typ == "toft" {
		if c.access == "owner" {
			if x, err := h.s.store.Session(context.Background(), h.id); err == nil {
				go h.s.onToft(h, x, m.bytes())
			}
		} else {
			h.refuse(c, m)
		}
		return
	}
	if !allowed(c.access, m) {
		h.refuse(c, m)
		return
	}
	if typ == "term" && !h.claimTerm(c, m) {
		return
	}
	if typ == "pi" && c.access != "owner" && c.access != "watch" {
		// Whatever a guest starts can outlast their connection (a command
		// that waits, a background process), so from here this pod doesn't
		// act as its person, whoever is connected.
		h.s.markGuestDrove(h, c.user)
	}
	if t := m.cmdType(); typ == "pi" && (t == "prompt" || t == "steer" || t == "follow_up") {
		_ = h.s.store.TouchSession(context.Background(), h.id)
		h.mu.Lock()
		h.lastSent = time.Now()
		h.mu.Unlock()
		if c.access != "owner" {
			h.recordEntry(store.TranscriptEntry{At: time.Now(), Role: "system", Text: c.user.Username + " is driving"}, "drive:"+c.user.Username+time.Now().Format(time.RFC3339))
		}
	}
	_ = h.write(m.bytes())
}

// claimTerm records which browser a terminal is: the one that opens an id
// owns it, and only it may type into, resize or close it. A terminal's id
// is a string, as the shim reads it.
func (h *hub) claimTerm(c *hubClient, m browserMsg) bool {
	var id string
	if json.Unmarshal(m.fields["id"], &id) != nil || id == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	o, ok := h.terms[id]
	if m.op() == "open" {
		if ok && o != c {
			b, _ := json.Marshal(map[string]any{"type": "term_exit", "id": id, "code": -1, "error": "That terminal is already open."})
			c.offer(b)
			return false
		}
		h.terms[id] = c
		return true
	}
	return ok && o == c
}

// refuse answers a message this browser's access doesn't allow, in the
// shape its page waits on, rather than leave it waiting.
func (h *hub) refuse(c *hubClient, m browserMsg) {
	why := "You're watching this session; only its person can do that."
	if c.access == "drive" {
		why = "You're driving the agent in this session; only its person can do that."
	}
	var v map[string]any
	switch m.typ() {
	case "git":
		v = map[string]any{"type": "git_result", "op": m.op(), "error": why}
	case "fs":
		v = map[string]any{"type": "fs_result", "op": m.op(), "ok": false, "error": why}
		if id, ok := m.fields["id"]; ok {
			v["id"] = id
		}
	case "toft":
		v = map[string]any{"type": "toft_result", "op": m.op(), "error": why, "output": why}
	case "term":
		v = map[string]any{"type": "term_exit", "code": -1, "error": why}
		if id, ok := m.fields["id"]; ok {
			v["id"] = id
		}
	case "pi":
		v = map[string]any{"type": "status", "text": why}
	default:
		return
	}
	b, _ := json.Marshal(v)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[c] && !c.offer(b) {
		h.dropLocked(c)
	}
}

// broadcast sends a message from the control plane to every browser.
func (h *hub) broadcast(v any) {
	b, _ := json.Marshal(v)
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.offer(b)
	}
}

// ---- the transcript, from Pi's events as they pass ----

func textOf(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(content, &blocks)
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func (h *hub) recordEntry(e store.TranscriptEntry, key string) {
	e.Digest = digest(key)
	e.Text = truncate(e.Text, transcriptText)
	if err := h.s.store.AddTranscript(context.Background(), h.id, e); err != nil {
		slog.Warn("transcript", "session", h.id, "err", err)
	}
}

// summarize turns a tool call's arguments into the line a transcript shows.
func summarize(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	for _, k := range []string{"command", "path", "file_path", "pattern", "url", "query"} {
		if v, ok := m[k].(string); ok && v != "" {
			return truncate(v, 300)
		}
	}
	b, _ := json.Marshal(m)
	return truncate(string(b), 300)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (h *hub) record(raw json.RawMessage) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Timestamp int64           `json:"timestamp"`
			Stop      string          `json:"stopReason"`
			Error     string          `json:"errorMessage"`
		} `json:"message"`
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		IsError    bool   `json:"isError"`
		Result     struct {
			Content json.RawMessage `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	at := time.Now()
	if ev.Message.Timestamp > 0 {
		at = time.UnixMilli(ev.Message.Timestamp)
	}
	switch ev.Type {
	case "message_end":
		switch ev.Message.Role {
		case "user":
			t := textOf(ev.Message.Content)
			h.recordEntry(store.TranscriptEntry{At: at, Role: "user", Text: t}, fmt.Sprint("u", ev.Message.Timestamp, t))
		case "assistant":
			var blocks []struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(ev.Message.Content, &blocks)
			h.mu.Lock()
			for _, b := range blocks {
				if b.Type == "toolCall" {
					h.tools[b.ID] = toolCall{b.Name, summarize(b.Arguments)}
				}
			}
			h.mu.Unlock()
			t := textOf(ev.Message.Content)
			if ev.Message.Stop == "error" && ev.Message.Error != "" {
				t = strings.TrimSpace(t + "\n" + ev.Message.Error)
			}
			if t != "" {
				h.recordEntry(store.TranscriptEntry{At: at, Role: "assistant", Text: t}, fmt.Sprint("a", ev.Message.Timestamp, t))
			}
		}
	case "tool_execution_end":
		h.mu.Lock()
		tc := h.tools[ev.ToolCallID]
		h.mu.Unlock()
		if tc.Name == "" {
			tc.Name = ev.ToolName
		}
		h.recordEntry(store.TranscriptEntry{At: at, Role: "tool", ToolName: tc.Name, ToolSummary: tc.Summary,
			ToolOutput: truncate(textOf(ev.Result.Content), 20000), ToolError: ev.IsError}, "t"+ev.ToolCallID)
	}
}

// ---- the browser end ----

// relay joins a browser to the session: its person drives it; a guest
// watches or drives, as invited.
func (s *Server) relay(w http.ResponseWriter, r *http.Request, u store.User) {
	x, _, ok := s.session(w, r, u)
	if !ok {
		return
	}
	access := "owner"
	if x.UserID != u.ID {
		g, err := s.store.Guest(r.Context(), x.ID, u.ID)
		if err != nil {
			fail(w, http.StatusForbidden, "only the person who started a session, or someone they invited, can join it")
			return
		}
		access = g.Access
	}
	browser, err := s.upgrader().Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer browser.Close()
	browser.SetReadLimit(maxBrowserMessage)
	say := func(v any) { _ = browser.WriteJSON(v) }

	switch x.State {
	case store.SessionStarting, store.SessionRunning:
	case store.SessionPaused:
		say(map[string]string{"type": "error", "message": "this session is paused; resume it to carry on"})
		return
	default:
		say(map[string]string{"type": "error", "message": "this session has ended (" + x.State + ")"})
		return
	}
	// The start-up so far, then each step as it happens, until the sandbox
	// answers and the shim's own history and steps follow.
	h := s.hubFor(x)
	lg := s.startLogFor(x.ID)
	if notes, _ := lg.since(0); len(notes) == 0 && x.State == store.SessionStarting {
		say(map[string]string{"type": "status", "step": startStepSandbox, "text": "Waiting for the sandbox…", "at": time.Now().UTC().Format(time.RFC3339Nano)})
	}
	for sent, up := 0, false; ; {
		notes, wake := lg.since(sent)
		for _, m := range notes {
			if browser.WriteMessage(websocket.TextMessage, m) != nil {
				return
			}
		}
		sent += len(notes)
		if up {
			break
		}
		select {
		case <-h.ready:
			up = true // one more pass for a note made just before
		case <-wake:
		case <-r.Context().Done():
			return
		}
	}
	if h.err != nil {
		say(map[string]string{"type": "error", "message": h.err.Error()})
		return
	}
	c := &hubClient{user: u, login: loginOf(r).ID, session: x.ID, project: x.ProjectID, access: access, out: make(chan []byte, 2048), conn: browser}
	snap, ok := h.join(c)
	if !ok {
		say(map[string]string{"type": "status", "text": "Sandbox disconnected."})
		return
	}
	defer h.leave(c)
	if access != "owner" {
		say(map[string]string{"type": "status", "text": fmt.Sprintf("You joined %s's session to %s.", x.Username, access)})
	}

	done := make(chan struct{})
	var whyMu sync.Mutex
	whyText := ""
	why := func(t string) {
		whyMu.Lock()
		if whyText == "" {
			whyText = t
		}
		whyMu.Unlock()
	}
	go func() {
		defer close(done)
		for _, msg := range snap {
			_ = browser.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if err := browser.WriteMessage(websocket.TextMessage, msg); err != nil {
				why("writing history: " + err.Error())
				h.leave(c)
				return
			}
		}
		snap = nil
		for msg := range c.out {
			c.queued.Add(-int64(len(msg)))
			_ = browser.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if err := browser.WriteMessage(websocket.TextMessage, msg); err != nil {
				why("writing: " + err.Error())
				return
			}
		}
		why("dropped by the hub")
	}()
	go func() {
		for {
			_, data, err := browser.ReadMessage()
			if err != nil {
				why("reading: " + err.Error())
				h.leave(c)
				return
			}
			h.fromBrowser(c, data)
		}
	}()
	<-done
	whyMu.Lock()
	reason := whyText
	whyMu.Unlock()
	slog.Info("relay closed", "session", x.ID, "user", u.Username, "why", reason)
}

// dialShim retries briefly: a pod reported Ready may not be listening yet.
func dialShim(ctx context.Context, url string) (*websocket.Conn, error) {
	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second, ReadBufferSize: 32 << 10, WriteBufferSize: 32 << 10}
	var last error
	for i := 0; i < 20; i++ {
		c, _, err := d.DialContext(ctx, url, nil)
		if err == nil {
			c.SetReadLimit(16 << 20)
			return c, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, last
}

// awaitStart waits while the session is starting: nil once it is running,
// the reason when its start failed or it ended, an error after timeout.
func (s *Server) awaitStart(ctx context.Context, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		x, err := s.store.Session(ctx, id)
		if err != nil {
			return err
		}
		switch x.State {
		case store.SessionRunning:
			return nil
		case store.SessionStarting:
		default:
			if x.Error != "" {
				return errors.New(x.Error)
			}
			return fmt.Errorf("the session is %s", x.State)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the sandbox didn't start within %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
