package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGitConnectionRoundTrip(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/oauth/access_token":
			r.ParseForm()
			if r.Form.Get("client_secret") != "shh" || r.Form.Get("code") != "c0de" {
				io.WriteString(w, `{"error":"bad_verification_code"}`)
				return
			}
			io.WriteString(w, `{"access_token":"gho_real","token_type":"bearer"}`)
		case "/api/v3/user":
			if r.Header.Get("Authorization") != "Bearer gho_real" {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"login":"dana-w"}`)
		}
	}))
	defer gh.Close()
	h := newHarness(t)
	h.st.PutSetting(t.Context(), "git_hosts", []GitHost{{ID: "ghe", Kind: "github", Name: "GHE", BaseURL: gh.URL, Auth: "github_app", ClientID: "cid", Enabled: true}})
	h.srv.putSecret(t.Context(), "githost.ghe.client_secret", "shh")
	dana := h.as("dana")

	var out struct{ URL string }
	dana.must(200, "POST", "/api/me/git/ghe/connect", nil, &out)
	au, _ := url.Parse(out.URL)
	if !strings.HasPrefix(out.URL, gh.URL+"/login/oauth/authorize") || au.Query().Get("client_id") != "cid" || au.Query().Get("scope") != "" {
		t.Fatalf("authorize url = %s", out.URL)
	}
	// The provider sends the browser back with a code.
	noFollow := *dana.c
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noFollow.Get(h.http.URL + "/auth/git/ghe/callback?code=c0de&state=" + url.QueryEscape(au.Query().Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "/me/connections" {
		t.Fatalf("callback went to %s", loc)
	}
	var conns []gitConnOut
	dana.must(200, "GET", "/api/me/git", nil, &conns)
	if len(conns) != 1 || conns[0].Account != "dana-w" {
		t.Fatalf("connections = %+v", conns)
	}
	u, _ := h.st.UserByName(t.Context(), "dana")
	host := strings.TrimPrefix(gh.URL, "http://")
	user, tok, ok := h.srv.GitToken(t.Context(), u.ID, host)
	if !ok || tok != "gho_real" || user != "x-access-token" {
		t.Fatalf("token = %q %q %v", user, tok, ok)
	}
	raw, _ := json.Marshal(conns)
	if strings.Contains(string(raw), "gho_") {
		t.Fatal("the token reached the browser")
	}
	// Another person can't finish dana's connection.
	bob := h.as("bob")
	if resp, _ := bob.c.Get(h.http.URL + "/auth/git/ghe/callback?code=c0de&state=" + url.QueryEscape(au.Query().Get("state"))); !strings.Contains(resp.Request.URL.RawQuery, "git_error") {
		t.Fatal("bob finished dana's connection")
	}
	var after []gitConnOut
	dana.must(200, "DELETE", "/api/me/git/ghe", nil, &after)
	if after[0].Account != "" {
		t.Fatal("still connected")
	}
}
