// Package clientip obtiene la IP real del cliente.
//
// La cabecera (X-Real-IP por defecto, la pone Caddy a partir de CF-Connecting-IP)
// solo se cree si la conexión viene de un proxy confiable. En cualquier otro caso se
// usa la IP de la conexión TCP: un cliente directo no puede falsificar su IP.
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Resolver resuelve la IP del cliente.
type Resolver struct {
	Trusted []netip.Prefix
	Header  string
}

// IP devuelve la IP del cliente en texto.
func (r *Resolver) IP(req *http.Request) string {
	remote := remoteAddr(req.RemoteAddr)
	if !remote.IsValid() {
		return ""
	}
	if r.Header != "" && r.trusted(remote) {
		if v := strings.TrimSpace(req.Header.Get(r.Header)); v != "" {
			// Si llega una lista (X-Forwarded-For), se toma el último valor: lo
			// agregó el proxy confiable, los anteriores los pudo escribir el cliente.
			if i := strings.LastIndexByte(v, ','); i >= 0 {
				v = strings.TrimSpace(v[i+1:])
			}
			if ip, err := netip.ParseAddr(v); err == nil {
				return ip.Unmap().String()
			}
		}
	}
	return remote.String()
}

func (r *Resolver) trusted(ip netip.Addr) bool {
	for _, p := range r.Trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteAddr(s string) netip.Addr {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}
