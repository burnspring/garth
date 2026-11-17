// Package auth is the browser's credential: a signed cookie naming one
// sign-in (a row in the store's logins table), so a sign-in can be listed and
// revoked, and suspending a person ends every one of theirs at once.
//
// How the person proved who they are — the development sign-in (a bare
// username, acceptable only behind the loopback listener) or OIDC — happens
// before SetCookie; everything downstream reads the sign-in id from the
// cookie and the person from the store.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const cookieName = "garth_session"

// TTL is how long a sign-in lasts.
const TTL = 12 * time.Hour

var validName = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,31}$`)

type Auth struct {
	key []byte
}

func New(key []byte) *Auth { return &Auth{key: key} }

func ValidUsername(name string) bool { return validName.MatchString(name) }

// NewLoginID is a fresh, unguessable sign-in id.
func NewLoginID() string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (a *Auth) sign(v string) string {
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(v))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// SetCookie hands the browser its sign-in; secure when the page is https.
func (a *Auth) SetCookie(w http.ResponseWriter, loginID string, expires time.Time, secure bool) {
	v := loginID + "|" + strconv.FormatInt(expires.Unix(), 10)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: v + "|" + a.sign(v), Path: "/",
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
		MaxAge: int(time.Until(expires).Seconds()),
	})
}

func ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
}

var errNoSession = errors.New("not signed in")

// LoginID returns the sign-in the cookie names, if it is genuine and
// unexpired. Whether it is still valid (not revoked) is the store's answer.
func (a *Auth) LoginID(r *http.Request) (string, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return "", errNoSession
	}
	parts := strings.Split(c.Value, "|")
	if len(parts) != 3 {
		return "", errNoSession
	}
	v := parts[0] + "|" + parts[1]
	if !hmac.Equal([]byte(a.sign(v)), []byte(parts[2])) {
		return "", errNoSession
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", errNoSession
	}
	return parts[0], nil
}

// ClientName turns a User-Agent into "Chrome on macOS".
func ClientName(ua string) string {
	browser := "A browser"
	switch {
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/"):
		browser = "Opera"
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	case strings.HasPrefix(ua, "curl/"):
		return "curl"
	}
	os := ""
	switch {
	case strings.Contains(ua, "iPhone"):
		os = "iPhone"
	case strings.Contains(ua, "iPad"):
		os = "iPad"
	case strings.Contains(ua, "Android"):
		os = "Android"
	case strings.Contains(ua, "Mac OS X"), strings.Contains(ua, "Macintosh"):
		os = "macOS"
	case strings.Contains(ua, "Windows"):
		os = "Windows"
	case strings.Contains(ua, "CrOS"):
		os = "ChromeOS"
	case strings.Contains(ua, "Linux"):
		os = "Linux"
	}
	if os == "" {
		return browser
	}
	return browser + " on " + os
}
