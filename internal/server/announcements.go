package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/burnspring/garth/internal/store"
)

// ---- the install's name ----

// defaultInstallName is what an install no administrator has named calls
// itself.
const defaultInstallName = "Garth"

// installName is what this install calls itself in its messages: Admin →
// Settings' name for it, or "Garth".
func (s *Server) installName(ctx context.Context) string {
	if n := strings.TrimSpace(s.policies(ctx).InstallName); n != "" {
		return n
	}
	return defaultInstallName
}

// sentByLine closes every email: who sent it and from where, so a
// recipient can check the one against the other.
func (s *Server) sentByLine() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := s.installName(ctx)
	if pu := s.publicURL(); pu != "" {
		return "Sent by " + name + " at " + pu
	}
	return "Sent by " + name + "."
}

var installNameURLish = regexp.MustCompile(`(?i)(^|[^a-z0-9-])[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,63}($|[^a-z0-9.-])`)

// normalizeInstallName is Toft's rule: one plain line of at most 60
// characters that doesn't look like an address, since every email prints it
// beside the install's real one. Empty restores "Garth".
func normalizeInstallName(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if utf8.RuneCountInString(v) > 60 {
		return "", errors.New("is at most 60 characters")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", errors.New("is one line")
		}
	}
	if strings.ContainsAny(v, "<>") {
		return "", errors.New("can’t contain < or >")
	}
	if strings.Contains(v, "://") || strings.HasPrefix(strings.ToLower(v), "www.") || installNameURLish.MatchString(v) {
		return "", errors.New("can’t look like an address")
	}
	return v, nil
}

// ---- announcement emails (Toft's) ----
//
// A draft is written, its audience counted, tried on its author, then sent:
// the audience is frozen into one recipient row per person at that moment,
// and each row says what happened to them (delivered, failed after retries,
// or skipped: suspended or no address). Failed ones can be sent again.

// The pacing and retries; tests shorten them.
var (
	announcePace    = 200 * time.Millisecond
	announceBackoff = []time.Duration{2 * time.Second, 8 * time.Second, 30 * time.Second}
)

type announcementIn struct {
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	LinkURL  string `json:"link_url"`
	LinkText string `json:"link_text"`
	Audience string `json:"audience"`
}

func (in *announcementIn) check() error {
	in.Subject, in.Body = strings.TrimSpace(in.Subject), strings.TrimSpace(in.Body)
	in.LinkURL, in.LinkText = strings.TrimSpace(in.LinkURL), strings.TrimSpace(in.LinkText)
	if in.Audience == "" {
		in.Audience = store.AudienceAll
	}
	switch {
	case in.Audience != store.AudienceAll && in.Audience != store.AudienceAdmins:
		return errors.New("the audience is all or admins")
	case utf8.RuneCountInString(in.Subject) > 200 || strings.ContainsAny(in.Subject, "\r\n"):
		return errors.New("the subject is one line of at most 200 characters")
	case utf8.RuneCountInString(in.Body) > 10000:
		return errors.New("the message is at most 10,000 characters")
	case utf8.RuneCountInString(in.LinkText) > 80:
		return errors.New("the link's text is at most 80 characters")
	case in.LinkText != "" && in.LinkURL == "":
		return errors.New("the link's text needs a link")
	}
	if in.LinkURL != "" {
		if u, err := url.Parse(in.LinkURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("the link is an https:// address")
		}
	}
	return nil
}

func (s *Server) canSendEmail(ctx context.Context) bool {
	e := s.notifySettings(ctx).Email
	return e.Enabled && e.Host != ""
}

func (s *Server) listAnnouncements(w http.ResponseWriter, r *http.Request, u store.User) {
	as, err := s.store.Announcements(r.Context())
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"can_send": s.canSendEmail(r.Context()), "announcements": as})
}

func (s *Server) createAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	var in announcementIn
	if !decode(w, r, &in) {
		return
	}
	if err := in.check(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	a, err := s.store.CreateAnnouncement(r.Context(), store.Announcement{Subject: in.Subject, Body: in.Body, LinkURL: in.LinkURL, LinkText: in.LinkText, Audience: in.Audience, CreatedBy: u.Username})
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) announcementOr404(w http.ResponseWriter, r *http.Request) (store.Announcement, bool) {
	a, err := s.store.Announcement(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(w, http.StatusNotFound, "no such announcement")
		return a, false
	} else if err != nil {
		internal(w, err)
		return a, false
	}
	return a, true
}

func (s *Server) getAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.announcementOr404(w, r)
	if !ok {
		return
	}
	rs, err := s.store.Recipients(r.Context(), a.ID)
	if err != nil {
		internal(w, err)
		return
	}
	n, _ := s.store.ResendableCount(r.Context(), a.ID)
	writeJSON(w, http.StatusOK, map[string]any{"announcement": a, "recipients": rs, "resendable": n, "can_send": s.canSendEmail(r.Context())})
}

func (s *Server) updateAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.announcementOr404(w, r)
	if !ok {
		return
	}
	var in announcementIn
	if !decode(w, r, &in) {
		return
	}
	if err := in.check(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.ResendOf != "" {
		in.Audience = a.Audience // a resend's audience is the original's failures
	}
	a.Subject, a.Body, a.LinkURL, a.LinkText, a.Audience = in.Subject, in.Body, in.LinkURL, in.LinkText, in.Audience
	if err := s.store.UpdateAnnouncementDraft(r.Context(), a); errors.Is(err, store.ErrNotDraft) {
		fail(w, http.StatusConflict, err.Error())
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.getAnnouncement(w, r, u)
}

func (s *Server) deleteAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	if err := s.store.DeleteAnnouncementDraft(r.Context(), r.PathValue("id")); errors.Is(err, store.ErrNotDraft) {
		fail(w, http.StatusConflict, "only a draft can be deleted; what was sent stays on record")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) estimateAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	aud := r.URL.Query().Get("audience")
	if aud != store.AudienceAll && aud != store.AudienceAdmins {
		fail(w, http.StatusBadRequest, "the audience is all or admins")
		return
	}
	total, ok, susp, noAddr, err := s.store.EstimateAudience(r.Context(), aud)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audience": aud, "total": total, "deliverable": ok, "skipped_suspended": susp, "skipped_no_address": noAddr})
}

// announcementText is the email: the message, its link, why the person is
// getting it. sendEmail adds who sent it.
func (s *Server) announcementText(ctx context.Context, a store.Announcement) string {
	var b strings.Builder
	b.WriteString(a.Body)
	if a.LinkURL != "" {
		b.WriteString("\n\n")
		if a.LinkText != "" {
			b.WriteString(a.LinkText + ": ")
		}
		b.WriteString(a.LinkURL)
	}
	who := "you have an account on " + s.installName(ctx)
	if a.Audience == store.AudienceAdmins {
		who = "you are an administrator of " + s.installName(ctx)
	}
	b.WriteString("\n\nYou’re getting this because " + who + ".")
	return b.String()
}

func (s *Server) sendReady(w http.ResponseWriter, r *http.Request, a store.Announcement) bool {
	switch {
	case !s.canSendEmail(r.Context()):
		fail(w, http.StatusBadRequest, "email isn't set up; set it up on Admin → Email and Slack first")
	case a.Subject == "" || a.Body == "":
		fail(w, http.StatusBadRequest, "an announcement needs a subject and a message")
	default:
		return true
	}
	return false
}

// testAnnouncement sends the draft as it stands to its author alone.
func (s *Server) testAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.announcementOr404(w, r)
	if !ok || !s.sendReady(w, r, a) {
		return
	}
	if u.Email == "" {
		fail(w, http.StatusBadRequest, "your account has no email address to send the test to")
		return
	}
	if err := s.sendEmail(r.Context(), u.Email, "[Test] "+a.Subject, s.announcementText(r.Context(), a)); err != nil {
		fail(w, http.StatusBadGateway, "the test didn't send: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sent_to": u.Email})
}

func (s *Server) sendAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	a, ok := s.announcementOr404(w, r)
	if !ok || !s.sendReady(w, r, a) {
		return
	}
	s.beginSend(w, r, u, a.ID)
}

func (s *Server) beginSend(w http.ResponseWriter, r *http.Request, u store.User, id string) {
	a, err := s.store.BeginAnnouncementSend(r.Context(), id, u.Username)
	if errors.Is(err, store.ErrNotDraft) {
		fail(w, http.StatusConflict, "that announcement has already been sent")
		return
	} else if err != nil {
		internal(w, err)
		return
	}
	s.audit(r, u, "announcement.send", a.ID, fmt.Sprintf("%q to %s: %d people", a.Subject, a.Audience, a.Pending))
	s.runSend(a)
	s.getAnnouncement(w, r, u)
}

// resendAnnouncement sends a sent announcement again to those it failed
// for or abandoned, as a new record pointing at the first.
func (s *Server) resendAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	orig, ok := s.announcementOr404(w, r)
	if !ok || !s.sendReady(w, r, orig) {
		return
	}
	if orig.Status != store.AnnouncementSent {
		fail(w, http.StatusConflict, "only a finished send can be sent again")
		return
	}
	if n, _ := s.store.ResendableCount(r.Context(), orig.ID); n == 0 {
		fail(w, http.StatusConflict, "nobody is left to send it to: every recipient got it or was skipped")
		return
	}
	a, err := s.store.CreateAnnouncement(r.Context(), store.Announcement{Subject: orig.Subject, Body: orig.Body, LinkURL: orig.LinkURL, LinkText: orig.LinkText, Audience: orig.Audience, CreatedBy: u.Username, ResendOf: orig.ID})
	if err != nil {
		internal(w, err)
		return
	}
	r.SetPathValue("id", a.ID)
	s.beginSend(w, r, u, a.ID)
}

func (s *Server) duplicateAnnouncement(w http.ResponseWriter, r *http.Request, u store.User) {
	orig, ok := s.announcementOr404(w, r)
	if !ok {
		return
	}
	a, err := s.store.CreateAnnouncement(r.Context(), store.Announcement{Subject: orig.Subject, Body: orig.Body, LinkURL: orig.LinkURL, LinkText: orig.LinkText, Audience: orig.Audience, CreatedBy: u.Username})
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

// runSend delivers a frozen send in the background, one recipient at a
// time, paced, each tried up to four times before it is failed.
func (s *Server) runSend(a store.Announcement) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx := context.Background()
		rs, err := s.store.PendingRecipients(ctx, a.ID)
		if err != nil {
			slog.Error("announcement", "id", a.ID, "err", err)
			return
		}
		text := s.announcementText(ctx, a)
		for i, rec := range rs {
			if i > 0 {
				time.Sleep(announcePace)
			}
			status, reason, attempts := store.RecipientDelivered, "", 0
			for try := 0; try <= len(announceBackoff); try++ {
				if try > 0 {
					time.Sleep(announceBackoff[try-1])
				}
				attempts++
				sctx, cancel := context.WithTimeout(ctx, time.Minute)
				err := s.sendEmail(sctx, rec.Email, a.Subject, text)
				cancel()
				if err == nil {
					status, reason = store.RecipientDelivered, ""
					break
				}
				status, reason = store.RecipientFailed, err.Error()
			}
			if err := s.store.CompleteRecipient(ctx, rec.ID, status, reason, attempts); err != nil {
				slog.Error("announcement recipient", "id", a.ID, "err", err)
			}
		}
		if err := s.store.FinishAnnouncement(ctx, a.ID); err != nil {
			slog.Error("announcement finish", "id", a.ID, "err", err)
		}
	}()
}
