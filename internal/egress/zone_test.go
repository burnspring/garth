package egress

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// B01: a zone id must not smuggle a private address past the checks.
func TestZonedAddressesAreRefused(t *testing.T) {
	ca, _ := NewCA()
	p := &Proxy{CA: ca, Policy: &policy{}}
	ctl := p.dialer().Control
	for _, a := range []string{"127.0.0.1:80", "[::ffff:169.254.169.254]:80", "[fe80::1%eth0]:443", "[::ffff:127.0.0.1%x.githubusercontent.com]:80", "nonsense"} {
		if ctl("tcp", a, nil) == nil {
			t.Errorf("dial to %s allowed", a)
		}
	}
	if err := ctl("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public: %v", err)
	}

	px := httptest.NewServer(p)
	defer px.Close()
	c, err := net.Dial("tcp", strings.TrimPrefix(px.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Basic session:good
	fmt.Fprintf(c, "CONNECT [::ffff:169.254.169.254%%25x.githubusercontent.com]:80 HTTP/1.1\r\nHost: x\r\nProxy-Authorization: Basic c2Vzc2lvbjpnb29k\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode < 400 {
		t.Fatalf("zoned CONNECT answered %d", resp.StatusCode)
	}
}
