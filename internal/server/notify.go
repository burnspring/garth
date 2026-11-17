package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// sendEmail delivers one plain-text message through the configured server.
func (s *Server) sendEmail(ctx context.Context, to, subject, body string) error {
	n := s.notifySettings(ctx)
	e := n.Email
	if e.Host == "" {
		return errNoMail
	}
	if _, err := mail.ParseAddress(to); err != nil {
		return fmt.Errorf("%q is not an email address", to)
	}
	from, err := mail.ParseAddress(e.From)
	if err != nil {
		return fmt.Errorf("the From address %q is not valid", e.From)
	}
	addr := net.JoinHostPort(e.Host, fmt.Sprint(e.Port))
	d := net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	if e.TLS == "tls" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: e.Host})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	c, err := smtp.NewClient(conn, e.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if e.TLS == "starttls" {
		if err := c.StartTLS(&tls.Config{ServerName: e.Host}); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if e.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", e.Username, s.secret(ctx, "notify.email.password"), e.Host)); err != nil {
			return fmt.Errorf("the mail server refused the login: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	wc, err := c.Data()
	if err != nil {
		return err
	}
	msg := "From: " + from.String() + "\r\nTo: " + to + "\r\nSubject: " + mimeHeader(subject) +
		"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		strings.ReplaceAll(strings.TrimRight(body, "\n")+"\n\n--\n"+s.sentByLine(), "\n", "\r\n") + "\r\n"
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func mimeHeader(s string) string {
	for _, r := range s {
		if r > 127 {
			return "=?utf-8?q?" + strings.NewReplacer(" ", "_", "=", "=3D", "?", "=3F").Replace(s) + "?="
		}
	}
	return s
}

// slackAPI is Slack's Web API; tests point it elsewhere.
var slackAPI = "https://slack.com/api"

// postSlack posts text to a channel and returns the workspace's name.
func (s *Server) postSlack(ctx context.Context, channel, text string) (string, error) {
	token := s.secret(ctx, "notify.slack.token")
	if token == "" {
		return "", errors.New("no Slack token is set")
	}
	if channel == "" {
		return "", errors.New("no channel to post to")
	}
	body, _ := json.Marshal(map[string]string{"channel": channel, "text": text})
	req, _ := http.NewRequestWithContext(ctx, "POST", slackAPI+"/chat.postMessage", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("slack answered %s", resp.Status)
	}
	if !out.OK {
		return "", fmt.Errorf("slack refused: %s", out.Error)
	}
	team := ""
	req, _ = http.NewRequestWithContext(ctx, "POST", slackAPI+"/auth.test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req); err == nil {
		var who struct {
			Team string `json:"team"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&who)
		resp.Body.Close()
		team = who.Team
	}
	return team, nil
}

// notifyPerson emails a person when email is set up and they have an
// address; it never fails the caller.
func (s *Server) notifyPerson(ctx context.Context, u store.User, subject, body string) {
	if !s.notifySettings(ctx).Email.Enabled || u.Email == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := s.sendEmail(ctx, u.Email, subject, body); err != nil {
			slog.Warn("email", "to", u.Username, "err", err)
		}
	}()
}

// notifyAdminsWaiting tells the administrators, once, that someone new is
// waiting for approval: by email to each administrator with an address, and
// in the Slack channel when Slack is set up. It never fails the caller.
func (s *Server) notifyAdminsWaiting(r *http.Request, u store.User) {
	ctx := context.WithoutCancel(r.Context())
	who := u.Username
	if u.DisplayName != "" && u.DisplayName != u.Username {
		who = u.DisplayName + " (" + u.Username + ")"
	}
	link := s.origin(r) + "/admin/people"
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		n := s.notifySettings(ctx)
		if n.Email.Enabled {
			body := who + " signed in to " + s.installName(ctx) + " and is waiting for approval.\n\nApprove or turn them away on People: " + link
			for _, to := range s.adminEmails(ctx) {
				if err := s.sendEmail(ctx, to, "Waiting for approval: "+who, body); err != nil {
					slog.Warn("email", "to", to, "err", err)
				}
			}
		}
		if n.Slack.Enabled && n.Slack.DefaultChannel != "" {
			if _, err := s.postSlack(ctx, n.Slack.DefaultChannel, who+" is waiting for approval to use "+s.installName(ctx)+": <"+link+"|People>"); err != nil {
				slog.Warn("slack", "err", err)
			}
		}
	}()
}

// adminEmails is where administrator mail goes: the administrators' address
// on Admin → Email and Slack when one is set, else each active
// administrator's own address.
func (s *Server) adminEmails(ctx context.Context) []string {
	if a := s.notifySettings(ctx).Email.AdminAddress; a != "" {
		var out []string
		for _, x := range strings.Split(a, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
		return out
	}
	admins, err := s.store.Admins(ctx)
	if err != nil {
		slog.Warn("administrators", "err", err)
	}
	var out []string
	for _, u := range admins {
		if u.Status == store.StatusActive && u.Email != "" {
			out = append(out, u.Email)
		}
	}
	return out
}

// emailAsync sends one message in the background; it never fails the caller.
func (s *Server) emailAsync(ctx context.Context, to, subject, body string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := s.sendEmail(ctx, to, subject, body); err != nil {
			slog.Warn("email", "to", to, "err", err)
		}
	}()
}
