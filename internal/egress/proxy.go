// Package egress is the sandbox's way out to the internet: an HTTP proxy on
// the pod listener that every request from a session pod goes through.
//
// It decides where a session may connect (the egress policy), refuses
// anything private (the VPC, the cluster, instance metadata) whatever DNS
// says, and for a host a project secret is bound to, opens the request
// (TLS with a certificate from its own CA, which the sandbox trusts) to put
// the secret in where the sandbox wrote its placeholder. The secret goes to
// that host and no other; the pod never holds it.
package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"

	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Session is the session a request came from.
type Session struct {
	ID       string
	Username string
}

// Policy is the control plane's side of the proxy.
type Policy interface {
	// Session resolves the token in Proxy-Authorization.
	Session(ctx context.Context, token string) (Session, bool)
	// Allowed says whether the session may connect to host.
	Allowed(ctx context.Context, s Session, host string) bool
	// Secrets are the placeholder → value pairs to replace in requests to
	// host; none means the connection is passed through unopened.
	Secrets(ctx context.Context, s Session, host string) map[string]string
	// Refused is told about each refusal, for the audit log.
	Refused(ctx context.Context, s Session, host, why string)
}

type Proxy struct {
	CA     *CA
	Policy Policy
	// AllowPrivate lets connections reach private addresses and any port
	// (tests only).
	AllowPrivate bool
	// RootCAs verifies upstream servers (nil: the system pool).
	RootCAs *x509.CertPool

	once      sync.Once
	transport *http.Transport
}

// isPrivate is every address a sandbox must not reach through the proxy.
func isPrivate(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip) || ip.Equal(net.IPv4bcast)
}

var cgnat = &net.IPNet{IP: net.IP{100, 64, 0, 0}, Mask: net.CIDRMask(10, 32)}

var errPrivate = errors.New("that address is inside the network, which a sandbox can't reach")

func (p *Proxy) dialer() *net.Dialer {
	return &net.Dialer{
		Timeout: 15 * time.Second,
		// Checked on the address actually dialled, after DNS: a public name
		// that resolves to 169.254.169.254 is refused too.
		Control: func(network, address string, _ syscall.RawConn) error {
			if p.AllowPrivate {
				return nil
			}
			// Always a literal address here; one that doesn't parse (or has
			// a zone) is refused rather than waved through.
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return errPrivate
			}
			if isPrivate(net.IP(ap.Addr().WithZone("").Unmap().AsSlice())) {
				return errPrivate
			}
			return nil
		},
	}
}

func (p *Proxy) init() {
	p.once.Do(func() {
		p.transport = &http.Transport{
			DialContext:         p.dialer().DialContext,
			TLSClientConfig:     &tls.Config{RootCAs: p.RootCAs, MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2:   false,
			MaxIdleConns:        100,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 15 * time.Second,
		}
	})
}

func (p *Proxy) session(r *http.Request) (Session, bool) {
	h := r.Header.Get("Proxy-Authorization")
	if !strings.HasPrefix(h, "Basic ") {
		return Session{}, false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
	if err != nil {
		return Session{}, false
	}
	_, token, _ := strings.Cut(string(raw), ":")
	return p.Policy.Session(r.Context(), token)
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.init()
	s, ok := p.session(r)
	if !ok {
		w.Header().Set("Proxy-Authenticate", `Basic realm="garth"`)
		http.Error(w, "garth: unknown or ended session", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.connect(w, r, s)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "garth: the proxy takes CONNECT, or an http:// URL", http.StatusBadRequest)
		return
	}
	host := r.URL.Hostname()
	port := r.URL.Port()
	if port == "" {
		port = "80"
	}
	if strings.Contains(host, "%") {
		http.Error(w, "garth: an address with a zone can't be reached from a sandbox", http.StatusForbidden)
		return
	}
	if port != "80" && !p.AllowPrivate {
		http.Error(w, "garth: plain http:// goes out on port 80 only", http.StatusForbidden)
		return
	}
	if !p.Policy.Allowed(r.Context(), s, host) {
		p.Policy.Refused(r.Context(), s, host, "not on the sandbox's egress list")
		http.Error(w, "garth: "+host+" isn't on this sandbox's egress list (Admin → Sandbox)", http.StatusForbidden)
		return
	}
	// Never a secret over plain http: the placeholder goes out as written.
	p.forward(w, r, s, host, port, "http", nil)
}

func hostPort(r *http.Request) (string, string) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		return r.Host, "443"
	}
	return host, port
}

func (p *Proxy) connect(w http.ResponseWriter, r *http.Request, s Session) {
	host, port := hostPort(r)
	if strings.Contains(host, "%") {
		http.Error(w, "garth: an address with a zone can't be reached from a sandbox", http.StatusForbidden)
		return
	}
	if port != "443" && port != "80" && !p.AllowPrivate {
		http.Error(w, "garth: a sandbox connects out on ports 80 and 443 only", http.StatusForbidden)
		return
	}
	if !p.Policy.Allowed(r.Context(), s, host) {
		p.Policy.Refused(r.Context(), s, host, "not on the sandbox's egress list")
		http.Error(w, "garth: "+host+" isn't on this sandbox's egress list (Admin → Sandbox)", http.StatusForbidden)
		return
	}
	secrets := p.Policy.Secrets(r.Context(), s, host)
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack", http.StatusInternalServerError)
		return
	}
	if len(secrets) == 0 || (port == "80" && !p.AllowPrivate) {
		up, err := p.dialer().DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
		if err != nil {
			http.Error(w, "garth: "+err.Error(), http.StatusBadGateway)
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			up.Close()
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		splice(conn, buf, up)
		return
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	p.open(conn, buf, s, host, port)
}

// splice copies both ways until either side closes.
func splice(client net.Conn, buf *bufio.ReadWriter, up net.Conn) {
	defer client.Close()
	defer up.Close()
	done := make(chan struct{}, 2)
	go func() {
		if n := buf.Reader.Buffered(); n > 0 {
			b, _ := buf.Reader.Peek(n)
			_, _ = up.Write(b)
		}
		_, _ = io.Copy(up, client)
		done <- struct{}{}
	}()
	go func() { _, _ = io.Copy(client, up); done <- struct{}{} }()
	<-done
}

// open terminates TLS for host with a CA-signed certificate and serves the
// requests inside, adding the secrets on the way out.
//
// Every request inside goes to the host and port of the CONNECT, whatever
// its Host header or URL says: a request naming another host is refused,
// so a secret bound to one host can't be sent to another.
func (p *Proxy) open(conn net.Conn, buf *bufio.ReadWriter, s Session, host, port string) {
	defer conn.Close()
	leaf, err := p.CA.Leaf(host)
	if err != nil {
		slog.Error("egress leaf", "host", host, "err", err)
		return
	}
	raw := &bufConn{Conn: conn, r: buf.Reader}
	tconn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*leaf}, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
	if err := tconn.Handshake(); err != nil {
		return
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if inner := requestHost(r); !strings.EqualFold(inner, host) {
				p.Policy.Refused(r.Context(), s, inner, "request inside the tunnel to "+host+" named another host")
				http.Error(w, "garth: this connection is to "+host+"; a request inside it can't go to "+inner, http.StatusMisdirectedRequest)
				return
			}
			p.forward(w, r, s, host, port, "https", p.Policy.Secrets(r.Context(), s, host))
		}),
		ReadHeaderTimeout: 30 * time.Second,
	}
	_ = srv.Serve(&oneConn{c: tconn})
}

// requestHost is the host a request names: its absolute URL's if it has
// one, else its Host header's.
func requestHost(r *http.Request) string {
	h := r.URL.Host
	if h == "" {
		h = r.Host
	}
	if hn, _, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(hn, "[]")
	}
	return strings.Trim(h, "[]")
}

// forward sends the request to host:port — never anywhere the request
// itself names — with secrets put in.
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, s Session, host, port, scheme string, secrets map[string]string) {
	out := r.Clone(r.Context())
	out.RequestURI = ""
	u := *r.URL
	u.Scheme = scheme
	u.Host = host
	if strings.Contains(host, ":") || !(scheme == "https" && port == "443") && !(scheme == "http" && port == "80") {
		u.Host = net.JoinHostPort(host, port)
	}
	out.Host = u.Host
	u.RawQuery = replaceAll(u.RawQuery, secrets, url.QueryEscape)
	out.URL = &u
	out.Header.Del("Proxy-Authorization")
	out.Header.Del("Proxy-Connection")
	for k, vs := range out.Header {
		for i, v := range vs {
			out.Header[k][i] = replaceAll(v, secrets, nil)
		}
	}
	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		http.Error(w, "garth: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	f, _ := w.(http.Flusher)
	b := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(b)
		if n > 0 {
			if _, werr := w.Write(b[:n]); werr != nil {
				return
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func replaceAll(v string, secrets map[string]string, esc func(string) string) string {
	for ph, val := range secrets {
		if !strings.Contains(v, ph) {
			continue
		}
		if esc != nil {
			val = esc(val)
		}
		v = strings.ReplaceAll(v, ph, val)
	}
	return v
}

// bufConn reads first what the hijack had already buffered.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// oneConn is a listener that hands out one connection, then waits for it
// to close.
type oneConn struct {
	c    net.Conn
	once sync.Once
	done chan struct{}
	mu   sync.Mutex
}

func (o *oneConn) Accept() (net.Conn, error) {
	o.mu.Lock()
	if o.done == nil {
		o.done = make(chan struct{})
	}
	o.mu.Unlock()
	var c net.Conn
	o.once.Do(func() { c = &closeNotify{Conn: o.c, done: o.done} })
	if c != nil {
		return c, nil
	}
	<-o.done
	return nil, net.ErrClosed
}

func (o *oneConn) Close() error   { return nil }
func (o *oneConn) Addr() net.Addr { return o.c.LocalAddr() }

type closeNotify struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *closeNotify) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// Transport is the proxy's own way out — no private addresses — for the
// control plane's requests on a sandbox's behalf (git fetches as the person).
func (p *Proxy) Transport() http.RoundTripper {
	p.init()
	return p.transport
}
