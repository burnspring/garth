package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/store"
)

// previewCSP puts every preview page in an opaque origin: whatever the
// sandbox serves (it is the agent's, and so untrusted) runs scripts and
// forms, but can't act as this origin — no cookies, no API calls as the
// person viewing it.
const previewCSP = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"

// previewToken is the preview's capability: a sealed (session, person,
// expiry). A preview page can't carry the sign-in cookie (its origin is
// opaque), so its address does: relative links keep it, and it reaches only
// this session's preview, for 12 hours, while the person still has access.
type previewToken struct {
	S string `json:"s"`
	U int64  `json:"u"`
	E int64  `json:"e"`
}

// previewBase hands the session page the preview's address.
func (s *Server) previewBase(w http.ResponseWriter, r *http.Request, u store.User) {
	x, _, ok := s.session(w, r, u)
	if !ok {
		return
	}
	b, _ := json.Marshal(previewToken{x.ID, u.ID, time.Now().Add(12 * time.Hour).Unix()})
	sealed, err := s.seal.Seal(b)
	if err != nil {
		internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"base": "/p/" + base64.RawURLEncoding.EncodeToString([]byte(sealed)) + "/"})
}

// preview is /p/{token}/{port}/…: an app running in the session's sandbox,
// seen by people with access to the project. Never on the internet.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", previewCSP)
	raw, err := base64.RawURLEncoding.DecodeString(r.PathValue("token"))
	var tok previewToken
	if err == nil {
		var opened []byte
		if opened, err = s.seal.Open(string(raw)); err == nil {
			err = json.Unmarshal(opened, &tok)
		}
	}
	if err != nil || tok.E < time.Now().Unix() {
		http.Error(w, "This preview link has expired; open the preview from the session again.", http.StatusUnauthorized)
		return
	}
	u, err := s.store.UserByID(r.Context(), tok.U)
	x, serr := s.store.Session(r.Context(), tok.S)
	if err != nil || serr != nil || u.Status != store.StatusActive {
		http.Error(w, "This preview isn't available.", http.StatusNotFound)
		return
	}
	if _, err := s.store.ProjectFor(r.Context(), x.ProjectID, u.ID); err != nil && !u.Admin {
		http.Error(w, "This preview isn't available.", http.StatusNotFound)
		return
	}
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || port < 1024 || port > 65535 || port == s.cfg.ShimPort {
		http.Error(w, "A preview is a port from 1024 up, other than the shim's.", http.StatusBadRequest)
		return
	}
	if x.State != store.SessionRunning {
		http.Error(w, "The session isn't running.", http.StatusConflict)
		return
	}
	ip, err := s.sandbox.Address(r.Context(), x.Claim, 5*time.Second)
	if err != nil {
		http.Error(w, "The sandbox isn't reachable.", http.StatusBadGateway)
		return
	}
	prefix := "/p/" + r.PathValue("token") + "/" + strconv.Itoa(port)
	target := &url.URL{Scheme: "http", Host: ip + ":" + strconv.Itoa(port)}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")
			pr.Out.URL.RawPath = ""
			// The viewer's credentials are Garth's, never the app's.
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			resp.Header.Set("Content-Security-Policy", previewCSP)
			resp.Header.Set("Referrer-Policy", "no-referrer")
			resp.Header.Del("X-Frame-Options")
			if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, "/") {
				resp.Header.Set("Location", prefix+loc)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Security-Policy", previewCSP)
			http.Error(w, "Nothing is answering on port "+strconv.Itoa(port)+" in the sandbox yet.", http.StatusBadGateway)
		},
		FlushInterval: 100 * time.Millisecond,
	}
	rp.ServeHTTP(w, r)
}
