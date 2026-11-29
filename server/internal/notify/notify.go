// Package notify manda avisos por webhook (Slack, Microsoft Teams, Discord o JSON
// genérico) y tiene las reglas para reconocer un inicio de sesión nuevo (navegador
// y red). No toca la base de datos.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Tipos de webhook (cómo se arma el mensaje).
const (
	KindSlack   = "slack"
	KindTeams   = "teams"
	KindDiscord = "discord"
	KindJSON    = "json"
)

// ValidKind indica si el tipo existe.
func ValidKind(k string) bool {
	return k == KindSlack || k == KindTeams || k == KindDiscord || k == KindJSON
}

// Message es un aviso. Text es una línea para personas; Data va en el JSON genérico.
type Message struct {
	Event   string         `json:"event"`
	Product string         `json:"product"`
	Title   string         `json:"title"`
	Text    string         `json:"text"`
	At      time.Time      `json:"at"`
	Data    map[string]any `json:"data,omitempty"`
}

// Body arma el cuerpo del POST según el tipo de webhook.
func Body(kind string, m Message) ([]byte, error) {
	line := m.Product + " · " + m.Title
	if m.Text != "" {
		line += "\n" + m.Text
	}
	switch kind {
	case KindSlack:
		return json.Marshal(map[string]string{"text": line})
	case KindDiscord:
		if len(line) > 1900 {
			line = line[:1900]
		}
		return json.Marshal(map[string]any{"content": line, "allowed_mentions": map[string]any{"parse": []string{}}})
	case KindTeams:
		// Flujos de trabajo de Teams («Publicar en un canal cuando se recibe una solicitud
		// de webhook»): una tarjeta adaptable.
		card := map[string]any{
			"type": "AdaptiveCard", "version": "1.4",
			"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
			"body": []map[string]any{
				{"type": "TextBlock", "text": m.Product + " · " + m.Title, "weight": "Bolder", "wrap": true},
				{"type": "TextBlock", "text": m.Text, "wrap": true},
			},
		}
		return json.Marshal(map[string]any{
			"type":        "message",
			"attachments": []map[string]any{{"contentType": "application/vnd.microsoft.card.adaptive", "content": card}},
		})
	case KindJSON:
		return json.Marshal(m)
	}
	return nil, fmt.Errorf("tipo de webhook desconocido %q", kind)
}

// ---------- URL y envío ----------

// ErrURL es el error de una URL de webhook no aceptada.
var ErrURL = errors.New("la dirección del webhook debe empezar con https:// y apuntar a un servidor de Internet")

// CheckURL valida la URL: https, con host, sin usuario y contraseña, sin fragmento.
// Si el host es una IP literal, la revisa contra las redes privadas.
func CheckURL(raw string, allowPrivate bool) (*url.URL, error) {
	if len(raw) > 2048 {
		return nil, ErrURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, ErrURL
	}
	if ip, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil && !allowPrivate && !Public(ip) {
		return nil, ErrURL
	}
	return u, nil
}

// Hint es lo que la consola muestra de una URL guardada (el resto es secreto).
func Hint(u *url.URL) string { return u.Scheme + "://" + u.Host + "/…" }

// Public indica si la IP es de Internet (no loopback, privada, enlace local, etc.).
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT (Tailscale, operadoras)
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
}

// Sender manda los POST. Revisa la IP a la que se conecta de verdad (después de
// resolver el nombre): así un DNS que apunta a la red interna no sirve para
// alcanzarla desde el servidor.
type Sender struct {
	client *http.Client
}

// NewSender crea un Sender (allowPrivate: WEBHOOK_ALLOW_PRIVATE, para webhooks en la LAN).
func NewSender(allowPrivate bool, timeout time.Duration) *Sender {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			if !allowPrivate && !Public(ip) {
				return ErrURL
			}
			return nil
		},
	}
	tr := &http.Transport{
		DialContext: dialer.DialContext, Proxy: nil, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: timeout, MaxIdleConns: 4,
	}
	return &Sender{client: &http.Client{
		Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// NewSenderClient usa otro cliente HTTP (pruebas: un servidor de prueba con su
// certificado). No revisa las IPs: el cliente decide.
func NewSenderClient(c *http.Client) *Sender { return &Sender{client: c} }

// Post manda el cuerpo. Solo un 2xx es éxito (una redirección es un error). El
// error nunca incluye la URL (lleva secretos).
func (s *Sender) Post(ctx context.Context, rawURL string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(string(body)))
	if err != nil {
		return errors.New("dirección inválida")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Open Connect")
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // sin la URL
		}
		if errors.Is(err, ErrURL) {
			return ErrURL
		}
		return fmt.Errorf("no se pudo conectar: %s", short(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("el destino respondió %d", resp.StatusCode)
	}
	return nil
}

func short(s string) string {
	if len(s) > 160 {
		return s[:160]
	}
	return s
}

// ---------- Inicio de sesión nuevo ----------

// Browser resume el User-Agent en «navegador en sistema» (sin versiones: una
// actualización del navegador no es un navegador nuevo).
func Browser(ua string) string {
	b := "Otro navegador"
	switch {
	case strings.Contains(ua, "Edg/"):
		b = "Edge"
	case strings.Contains(ua, "OPR/"):
		b = "Opera"
	case strings.Contains(ua, "Firefox/"):
		b = "Firefox"
	case strings.Contains(ua, "Chrome/") || strings.Contains(ua, "CriOS/"):
		b = "Chrome"
	case strings.Contains(ua, "Safari/"):
		b = "Safari"
	}
	o := "otro sistema"
	switch {
	case strings.Contains(ua, "Windows"):
		o = "Windows"
	case strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPad"):
		o = "iOS"
	case strings.Contains(ua, "Mac OS X"):
		o = "macOS"
	case strings.Contains(ua, "Android"):
		o = "Android"
	case strings.Contains(ua, "CrOS"):
		o = "ChromeOS"
	case strings.Contains(ua, "Linux"):
		o = "Linux"
	}
	return b + " en " + o
}

// Network agrupa la IP en su red (/24 en IPv4, /48 en IPv6): un cambio de IP dentro
// de la misma red del proveedor no es un lugar nuevo.
func Network(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	bits := 48
	if a.Is4() {
		bits = 24
	}
	p, _ := a.Prefix(bits)
	return p.String()
}
