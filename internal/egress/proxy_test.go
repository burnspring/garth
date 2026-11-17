package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type policy struct{ refused []string }

func (p *policy) Session(_ context.Context, tok string) (Session, bool) {
	return Session{ID: "s1", Username: "dana"}, tok == "good"
}
func (p *policy) Allowed(_ context.Context, _ Session, host string) bool {
	return host != "blocked.example"
}
func (p *policy) Secrets(_ context.Context, _ Session, host string) map[string]string {
	if host == "127.0.0.1" {
		return map[string]string{"garthsecret_s1_API_KEY": "sk-real"}
	}
	return nil
}
func (p *policy) Refused(_ context.Context, _ Session, host, why string) {
	p.refused = append(p.refused, host)
}

func TestSecretsAreAddedOnlyAtTheProxy(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Authorization")+"|"+r.URL.Query().Get("key"))
	}))
	defer up.Close()
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	upPool := x509.NewCertPool()
	upPool.AddCert(up.Certificate())
	pol := &policy{}
	px := httptest.NewServer(&Proxy{CA: ca, Policy: pol, AllowPrivate: true, RootCAs: upPool})
	defer px.Close()

	sandbox := x509.NewCertPool()
	sandbox.AppendCertsFromPEM(ca.PEM)
	client := func(tok string) *http.Client {
		pu, _ := url.Parse(px.URL)
		pu.User = url.UserPassword("session", tok)
		return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: sandbox}}}
	}
	req, _ := http.NewRequest("GET", up.URL+"/v1?key=garthsecret_s1_API_KEY", nil)
	req.Header.Set("Authorization", "Bearer garthsecret_s1_API_KEY")
	resp, err := client("good").Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "Bearer sk-real|sk-real" {
		t.Fatalf("upstream saw %q", body)
	}
	if _, err := client("bad").Get(up.URL); err == nil || !strings.Contains(err.Error(), "Proxy Authentication") {
		t.Errorf("bad token: %v", err)
	}
	// A host with no secret is tunnelled: the sandbox sees the real
	// certificate, which it doesn't trust here.
	resp, err = client("good").Get("https://localhost:" + strings.Split(up.URL, ":")[2])
	if err == nil {
		resp.Body.Close()
		t.Error("expected the real (untrusted) certificate through the tunnel")
	}
}

func TestPrivateAddressesAreRefused(t *testing.T) {
	ca, _ := NewCA()
	pol := &policy{}
	px := httptest.NewServer(&Proxy{CA: ca, Policy: pol})
	defer px.Close()
	pu, _ := url.Parse(px.URL)
	pu.User = url.UserPassword("session", "good")
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	for _, target := range []string{"http://169.254.169.254/latest/meta-data/", "http://10.0.0.5/", "https://127.0.0.1/", "https://blocked.example/"} {
		resp, err := c.Get(target)
		if err == nil {
			code := resp.StatusCode
			resp.Body.Close()
			if code < 400 {
				t.Errorf("%s: %d", target, code)
			}
		}
	}
	if len(pol.refused) != 1 {
		t.Errorf("refusals = %v", pol.refused)
	}
	if !isPrivate(net.ParseIP("100.64.1.1")) || isPrivate(net.ParseIP("8.8.8.8")) {
		t.Error("isPrivate")
	}
}

// The inner request of an opened tunnel can't send the secret to a host
// other than the CONNECT's, and plain http never gets a secret.
func TestSecretStaysWithItsHost(t *testing.T) {
	bound := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "bound:"+r.Header.Get("Authorization"))
	}))
	defer bound.Close()
	var other []string
	otherSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other = append(other, r.Header.Get("Authorization"))
	}))
	defer otherSrv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Authorization"))
	}))
	defer plain.Close()

	ca, _ := NewCA()
	pool := x509.NewCertPool()
	pool.AddCert(bound.Certificate())
	pool.AddCert(otherSrv.Certificate())
	pol := &policy{}
	px := httptest.NewServer(&Proxy{CA: ca, Policy: pol, AllowPrivate: true, RootCAs: pool})
	defer px.Close()
	sandbox := x509.NewCertPool()
	sandbox.AppendCertsFromPEM(ca.PEM)
	pu, _ := url.Parse(px.URL)
	pu.User = url.UserPassword("session", "good")
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: sandbox}}}

	// Tunnel to the bound server (127.0.0.1), inner Host naming the other.
	otherHost := strings.TrimPrefix(otherSrv.URL, "https://")
	otherHost = strings.Replace(otherHost, "127.0.0.1", "localhost", 1)
	req, _ := http.NewRequest("GET", bound.URL+"/x", nil)
	req.Host = otherHost
	req.Header.Set("Authorization", "garthsecret_s1_API_KEY")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("inner Host for another server: %d", resp.StatusCode)
	}
	if len(other) != 0 {
		t.Fatalf("the other server received %v", other)
	}
	if len(pol.refused) != 1 || pol.refused[0] != "localhost" {
		t.Errorf("refusals = %v", pol.refused)
	}

	// The same host is fine.
	req, _ = http.NewRequest("GET", bound.URL+"/x", nil)
	req.Header.Set("Authorization", "garthsecret_s1_API_KEY")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "bound:sk-real" {
		t.Errorf("bound host saw %q", body)
	}

	// Plain http to the bound host: the placeholder arrives as written.
	req, _ = http.NewRequest("GET", plain.URL+"/x", nil)
	req.Header.Set("Authorization", "garthsecret_s1_API_KEY")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "garthsecret_s1_API_KEY" {
		t.Errorf("plain http carried %q", body)
	}
}

func TestPlainHTTPOnlyOnPort80(t *testing.T) {
	ca, _ := NewCA()
	px := httptest.NewServer(&Proxy{CA: ca, Policy: &policy{}})
	defer px.Close()
	pu, _ := url.Parse(px.URL)
	pu.User = url.UserPassword("session", "good")
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := c.Get("http://example.com:8080/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("port 8080: %d", resp.StatusCode)
	}
}
