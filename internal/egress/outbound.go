package egress

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Outbound is a CONNECT proxy on loopback for the control plane's own git
// (imports, pushes upstream): git runs as a separate process, so its
// connections go through here to get the proxy's dialer, which refuses
// private addresses after DNS. Only port 443 is reached, so only https.
//
// It takes a random credential, so a sandbox (or anything else on the
// machine) can't borrow it.
type Outbound struct {
	URL string // http://garth:<secret>@127.0.0.1:<port>, for http.proxy
	ln  net.Listener
}

// ListenOutbound starts the outbound proxy; Close stops it.
func (p *Proxy) ListenOutbound() (*Outbound, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	secret := hex.EncodeToString(b)
	o := &Outbound{ln: ln, URL: (&url.URL{Scheme: "http", User: url.UserPassword("garth", secret), Host: ln.Addr().String()}).String()}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, pw, ok := parseBasic(r.Header.Get("Proxy-Authorization")); !ok || u != "garth" || pw != secret {
			w.Header().Set("Proxy-Authenticate", `Basic realm="garth"`)
			http.Error(w, "proxy credential required", http.StatusProxyAuthRequired)
			return
		}
		if r.Method != http.MethodConnect {
			http.Error(w, "garth: the control plane's git goes out over https only", http.StatusForbidden)
			return
		}
		host, port := hostPort(r)
		if port != "443" && !p.AllowPrivate {
			http.Error(w, "garth: the control plane's git goes out on port 443 only", http.StatusForbidden)
			return
		}
		up, err := p.dialer().DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
		if err != nil {
			http.Error(w, "garth: "+err.Error(), http.StatusForbidden)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			up.Close()
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		splice(conn, buf, up)
	})}
	go func() { _ = srv.Serve(ln) }()
	return o, nil
}

func (o *Outbound) Close() error { return o.ln.Close() }

func parseBasic(h string) (string, string, bool) {
	r := &http.Request{Header: http.Header{"Authorization": {h}}}
	return r.BasicAuth()
}

// ErrPrivate is the refusal of an address inside the network.
var ErrPrivate = errPrivate

// CheckPublic resolves host and refuses it when any address it has is
// private: an early, readable answer for what the dialer refuses anyway.
func (p *Proxy) CheckPublic(ctx context.Context, host string) error {
	if p.AllowPrivate {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivate(ip) {
			return errPrivate
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("couldn't look up %s: %w", host, err)
	}
	if len(ips) == 0 {
		return errors.New("no address for " + host)
	}
	for _, ip := range ips {
		if isPrivate(ip.IP) {
			return errPrivate
		}
	}
	return nil
}
