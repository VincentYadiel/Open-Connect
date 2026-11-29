package notify

import (
	"net/netip"
	"strings"
	"testing"
)

// FuzzCheckURL: la dirección de un webhook la escribe un usuario. Lo aceptado es
// https, con host y, si es una IP literal, pública.
func FuzzCheckURL(f *testing.F) {
	for _, s := range []string{"https://hooks.slack.com/x", "https://10.0.0.1/", "https://[::1]/", "http://x", "https://u:p@h/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := CheckURL(raw, false)
		if err != nil {
			return
		}
		if u.Scheme != "https" || u.Host == "" || u.User != nil {
			t.Fatalf("aceptó %q", raw)
		}
		if ip, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil && !Public(ip) {
			t.Fatalf("aceptó una IP privada: %q", raw)
		}
		_ = Hint(u)
	})
}

// FuzzNetworkBrowser: IP y User-Agent vienen del cliente.
func FuzzNetworkBrowser(f *testing.F) {
	f.Add("1.2.3.4", "Mozilla/5.0 (Windows NT 10.0) Chrome/131.0")
	f.Fuzz(func(t *testing.T, ip, ua string) {
		_ = Network(ip)
		if b := Browser(ua); !strings.Contains(b, " en ") {
			t.Fatalf("navegador: %q", b)
		}
	})
}
