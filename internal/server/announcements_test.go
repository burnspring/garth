package server

import (
	"bufio"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// fakeSMTP takes mail and keeps it; a recipient in refuse gets a 550.
type fakeSMTP struct {
	ln     net.Listener
	mu     sync.Mutex
	got    map[string]string // to → the whole message
	refuse map[string]bool
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, got: map[string]string{}, refuse: map[string]bool{}}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	rd := bufio.NewReader(c)
	say := func(s string) { c.Write([]byte(s + "\r\n")) }
	say("220 fake")
	to := ""
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 fake")
		case strings.HasPrefix(cmd, "MAIL"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT"):
			to = strings.Trim(strings.TrimSpace(line[strings.Index(line, ":")+1:]), "<>")
			f.mu.Lock()
			no := f.refuse[to]
			f.mu.Unlock()
			if no {
				say("550 no such mailbox")
			} else {
				say("250 ok")
			}
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.got[to] = b.String()
			f.mu.Unlock()
			say("250 kept")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (f *fakeSMTP) mail(to string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got[to]
}

func useFakeSMTP(t *testing.T, h *harness, f *fakeSMTP) {
	_, port, _ := net.SplitHostPort(f.ln.Addr().String())
	p, _ := strconv.Atoi(port)
	n := NotifySettings{}
	n.Email.Enabled, n.Email.Host, n.Email.Port, n.Email.TLS, n.Email.From = true, "127.0.0.1", p, "none", "Garth <garth@example.com>"
	if err := h.st.PutSetting(t.Context(), "notify", n); err != nil {
		t.Fatal(err)
	}
}

// Toft's announcement emails: a draft, its audience counted, a test to its
// author, the send frozen into one row per person, and failures resent.
func TestAnnouncementEmails(t *testing.T) {
	announcePace, announceBackoff = 0, []time.Duration{time.Millisecond}
	h := newHarness(t)
	root := h.as("root")
	ctx := t.Context()
	for name, email := range map[string]string{"root": "root@example.com", "dana": "dana@example.com", "omar": "omar@example.com", "nomail": "", "sus": "sus@example.com"} {
		h.as(name)
		u, _ := h.st.UserByName(ctx, name)
		e := email
		patch := store.UserPatch{Email: &e}
		if name == "sus" {
			st := store.StatusSuspended
			patch.Status = &st
		}
		if err := h.st.PatchUser(ctx, u.ID, patch); err != nil {
			t.Fatal(err)
		}
	}
	var list struct {
		CanSend       bool                 `json:"can_send"`
		Announcements []store.Announcement `json:"announcements"`
	}
	root.must(200, "GET", "/api/admin/announcement-emails", nil, &list)
	if list.CanSend {
		t.Fatal("can send with no mail set up")
	}
	smtp := newFakeSMTP(t)
	useFakeSMTP(t, h, smtp)
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"install_name": "Garth Playground"}, nil)
	root.must(400, "PATCH", "/api/admin/policies", map[string]any{"install_name": "evil.example.com"}, nil)

	root.must(400, "POST", "/api/admin/announcement-emails", map[string]any{"subject": "s", "link_url": "http://x.example"}, nil)
	var a store.Announcement
	root.must(201, "POST", "/api/admin/announcement-emails", map[string]any{"subject": "Maintenance on Friday", "body": "Garth is down for an hour.", "link_url": "https://status.example.com", "link_text": "Status"}, &a)
	if a.Status != store.AnnouncementDraft || a.Audience != store.AudienceAll {
		t.Fatalf("draft = %+v", a)
	}
	var est struct {
		Deliverable, Total int
		SkippedNoAddress   int `json:"skipped_no_address"`
		SkippedSuspended   int `json:"skipped_suspended"`
	}
	root.must(200, "GET", "/api/admin/announcement-emails/estimate?audience=all", nil, &est)
	if est.Deliverable != 3 || est.SkippedNoAddress != 1 || est.SkippedSuspended != 1 {
		t.Fatalf("estimate = %v", est)
	}
	root.must(200, "POST", "/api/admin/announcement-emails/"+a.ID+"/test", nil, nil)
	if m := smtp.mail("root@example.com"); !strings.Contains(m, "[Test] Maintenance on Friday") || !strings.Contains(m, "Sent by Garth Playground at") && !strings.Contains(m, "Sent by Garth Playground.") || !strings.Contains(m, "Status: https://status.example.com") {
		t.Fatalf("test mail = %q", m)
	}
	smtp.refuse["omar@example.com"] = true
	root.must(200, "POST", "/api/admin/announcement-emails/"+a.ID+"/send", nil, nil)
	root.must(409, "PUT", "/api/admin/announcement-emails/"+a.ID, map[string]any{"subject": "changed"}, nil)
	root.must(409, "DELETE", "/api/admin/announcement-emails/"+a.ID, nil, nil)
	var got struct {
		Announcement store.Announcement `json:"announcement"`
		Recipients   []store.Recipient  `json:"recipients"`
		Resendable   int                `json:"resendable"`
	}
	for i := 0; i < 200; i++ {
		root.must(200, "GET", "/api/admin/announcement-emails/"+a.ID, nil, &got)
		if got.Announcement.Status == store.AnnouncementSent {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	x := got.Announcement
	if x.Status != store.AnnouncementSent || x.Resolved != 5 || x.Delivered != 2 || x.Failed != 1 || x.Skipped != 2 || got.Resendable != 1 {
		t.Fatalf("after send = %+v, recipients %+v", x, got.Recipients)
	}
	if !strings.Contains(smtp.mail("dana@example.com"), "because you have an account on Garth Playground") {
		t.Fatalf("dana's mail = %q", smtp.mail("dana@example.com"))
	}
	// Resend: only to the one it failed for.
	delete(smtp.refuse, "omar@example.com")
	var re struct {
		Announcement store.Announcement `json:"announcement"`
	}
	root.must(200, "POST", "/api/admin/announcement-emails/"+a.ID+"/resend", nil, &re)
	if re.Announcement.ResendOf != a.ID || re.Announcement.Resolved != 1 {
		t.Fatalf("resend = %+v", re.Announcement)
	}
	h.srv.Wait()
	if smtp.mail("omar@example.com") == "" {
		t.Fatal("the resend didn't reach omar")
	}
	// Drafts delete; a duplicate is a fresh draft.
	var dup store.Announcement
	root.must(201, "POST", "/api/admin/announcement-emails/"+a.ID+"/duplicate", nil, &dup)
	root.must(204, "DELETE", "/api/admin/announcement-emails/"+dup.ID, nil, nil)
	// Not for non-administrators.
	h.as("dana").must(403, "GET", "/api/admin/announcement-emails", nil, nil)
}

// A send cut short by a restart is finished as it stands, its pending
// recipients abandoned and resendable, never claimed delivered.
func TestInterruptedSendIsAbandoned(t *testing.T) {
	h := newHarness(t)
	h.as("dana")
	ctx := t.Context()
	u, _ := h.st.UserByName(ctx, "dana")
	e := "dana@example.com"
	h.st.PatchUser(ctx, u.ID, store.UserPatch{Email: &e})
	a, _ := h.st.CreateAnnouncement(ctx, store.Announcement{Subject: "s", Body: "b", Audience: store.AudienceAll})
	if _, err := h.st.BeginAnnouncementSend(ctx, a.ID, "root"); err != nil {
		t.Fatal(err)
	}
	if n, err := h.st.AbandonInterruptedSends(ctx); err != nil || n != 1 {
		t.Fatalf("abandoned %d, %v", n, err)
	}
	a, _ = h.st.Announcement(ctx, a.ID)
	if a.Status != store.AnnouncementSent || a.Abandoned != 1 || a.Delivered != 0 {
		t.Fatalf("after the sweep = %+v", a)
	}
}

// Administrator mail goes to the administrators' address when one is set,
// else to each administrator.
func TestAdministratorsAddress(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	ctx := t.Context()
	u, _ := h.st.UserByName(ctx, "root")
	e := "root@example.com"
	h.st.PatchUser(ctx, u.ID, store.UserPatch{Email: &e})
	if got := h.srv.adminEmails(ctx); len(got) != 1 || got[0] != "root@example.com" {
		t.Fatalf("no group address: %v", got)
	}
	root.must(400, "PUT", "/api/admin/notifications", map[string]any{"email": map[string]any{"admin_address": "not an address"}}, nil)
	root.must(200, "PUT", "/api/admin/notifications", map[string]any{"email": map[string]any{"admin_address": "Admins <admins@example.com>, ops@example.com"}}, nil)
	if got := h.srv.adminEmails(ctx); len(got) != 2 || got[0] != "admins@example.com" || got[1] != "ops@example.com" {
		t.Fatalf("group address: %v", got)
	}
	// A newcomer waiting for approval is told to the group.
	smtp := newFakeSMTP(t)
	useFakeSMTP(t, h, smtp)
	n := h.srv.notifySettings(ctx)
	n.Email.AdminAddress = "admins@example.com"
	h.st.PutSetting(ctx, "notify", n)
	h.st.PutSetting(ctx, "join", "approval")
	h.anon().do("POST", "/api/login", map[string]string{"username": "newbie"}, nil)
	for i := 0; i < 100 && smtp.mail("admins@example.com") == ""; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if m := smtp.mail("admins@example.com"); !strings.Contains(m, "newbie") || smtp.mail("root@example.com") != "" {
		t.Fatalf("group got %q; root got %q", m, smtp.mail("root@example.com"))
	}
}
