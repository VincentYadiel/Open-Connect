package clientip

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestResolver(t *testing.T) {
	r := &Resolver{Trusted: []netip.Prefix{netip.MustParsePrefix("172.30.10.0/24")}, Header: "X-Real-IP"}
	cases := []struct {
		name, remote, header, want string
	}{
		{"directo sin cabecera", "203.0.113.5:1234", "", "203.0.113.5"},
		{"directo falsifica cabecera", "203.0.113.5:1234", "1.1.1.1", "203.0.113.5"},
		{"desde caddy", "172.30.10.2:5555", "198.51.100.7", "198.51.100.7"},
		{"desde caddy, lista", "172.30.10.2:5555", "6.6.6.6, 198.51.100.7", "198.51.100.7"},
		{"desde caddy, cabecera basura", "172.30.10.2:5555", "no-es-ip", "172.30.10.2"},
		{"desde caddy sin cabecera", "172.30.10.2:5555", "", "172.30.10.2"},
		{"ipv6", "[2001:db8::1]:443", "", "2001:db8::1"},
		{"ipv4 mapeada", "[::ffff:172.30.10.2]:1", "198.51.100.8", "198.51.100.8"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = c.remote
			if c.header != "" {
				req.Header.Set("X-Real-IP", c.header)
			}
			if got := r.IP(req); got != c.want {
				t.Fatalf("got %s want %s", got, c.want)
			}
		})
	}
}

func TestNoTrustedProxies(t *testing.T) {
	r := &Resolver{Header: "X-Real-IP"}
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.9:1"
	req.Header.Set("X-Real-IP", "1.2.3.4")
	if got := r.IP(req); got != "10.0.0.9" {
		t.Fatal(got)
	}
}
