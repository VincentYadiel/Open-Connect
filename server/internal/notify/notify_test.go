package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestBodies(t *testing.T) {
	m := Message{Event: "login_new", Product: "Soporte Acme", Title: "Inicio de sesión nuevo", Text: "ana desde 1.2.3.4",
		At: time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC), Data: map[string]any{"username": "ana"}}
	for kind, check := range map[string]func(map[string]any) bool{
		KindSlack: func(v map[string]any) bool {
			return strings.Contains(v["text"].(string), "Soporte Acme · Inicio de sesión nuevo\nana")
		},
		KindDiscord: func(v map[string]any) bool {
			return strings.HasPrefix(v["content"].(string), "Soporte Acme") && v["allowed_mentions"] != nil
		},
		KindTeams: func(v map[string]any) bool {
			a := v["attachments"].([]any)[0].(map[string]any)
			return v["type"] == "message" && a["contentType"] == "application/vnd.microsoft.card.adaptive"
		},
		KindJSON: func(v map[string]any) bool {
			return v["event"] == "login_new" && v["data"].(map[string]any)["username"] == "ana" && v["at"] == "2026-11-29T06:00:00Z"
		},
	} {
		b, err := Body(kind, m)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil || !check(v) {
			t.Errorf("%s: %s", kind, b)
		}
	}
	if _, err := Body("smtp", m); err == nil {
		t.Fatal("tipo desconocido")
	}
}

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"https://hooks.slack.com/services/T/B/X", "https://example.com:8443/x?y=1", "https://[2606:4700::1]/h"} {
		if _, err := CheckURL(ok, false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://example.com/x", "ftp://x", "https://", "https://u:p@example.com/", "https://example.com/#f",
		"https://127.0.0.1/x", "https://10.0.0.5/x", "https://192.168.1.50/x", "https://[::1]/x", "https://169.254.169.254/latest",
		"https://100.100.1.1/", "javascript:alert(1)", "https://" + strings.Repeat("a", 2100)} {
		if _, err := CheckURL(bad, false); err == nil {
			t.Errorf("aceptó %s", bad)
		}
	}
	if _, err := CheckURL("https://192.168.1.50/x", true); err != nil {
		t.Fatal("con WEBHOOK_ALLOW_PRIVATE vale la LAN")
	}
	u, _ := CheckURL("https://hooks.slack.com/services/T/B/SECRET", false)
	if Hint(u) != "https://hooks.slack.com/…" {
		t.Fatal(Hint(u))
	}
	if Public(netip.MustParseAddr("::ffff:10.0.0.1")) || !Public(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("Public")
	}
}

func TestSenderBlocksPrivateAndRedirects(t *testing.T) {
	var got []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redir":
			http.Redirect(w, r, "https://example.com/", http.StatusFound)
		case "/fail":
			w.WriteHeader(http.StatusBadRequest)
		default:
			got = make([]byte, r.ContentLength)
			_, _ = r.Body.Read(got)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	// La prueba corre en 127.0.0.1: sin permiso de red privada se bloquea al conectar.
	if err := NewSender(false, 5*time.Second).Post(ctx, srv.URL+"/ok", []byte(`{}`)); !errors.Is(err, ErrURL) {
		t.Fatalf("loopback: %v", err)
	}
	s := NewSender(true, 5*time.Second)
	s.client.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
	if err := s.Post(ctx, srv.URL+"/ok", []byte(`{"a":1}`)); err != nil || string(got) != `{"a":1}` {
		t.Fatalf("envío: %v %s", err, got)
	}
	if err := s.Post(ctx, srv.URL+"/redir", []byte(`{}`)); err == nil || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("redirección: %v", err)
	}
	if err := s.Post(ctx, srv.URL+"/fail", []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("400: %v", err)
	}
	// Un error de conexión no muestra la URL (puede llevar secretos).
	if err := s.Post(ctx, "https://127.0.0.1:1/secreto", []byte(`{}`)); err == nil || strings.Contains(err.Error(), "secreto") {
		t.Fatalf("error con la URL: %v", err)
	}
}

func TestBrowserAndNetwork(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":           "Chrome en Windows",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0": "Edge en Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_1) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.1 Safari/605.1.15":        "Safari en macOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0 Mobile":        "Chrome en iOS",
		"Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0":                                                    "Firefox en Linux",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36":                  "Chrome en Android",
		"curl/8.5": "Otro navegador en otro sistema",
	} {
		if got := Browser(ua); got != want {
			t.Errorf("%q → %q, quería %q", ua, got, want)
		}
	}
	// Una versión nueva del mismo navegador no cuenta como navegador nuevo.
	if Browser("Mozilla/5.0 (Windows NT 10.0) Chrome/130.0 Safari/537.36") != Browser("Mozilla/5.0 (Windows NT 10.0) Chrome/131.0 Safari/537.36") {
		t.Fatal("versiones")
	}
	if Network("24.138.237.107") != "24.138.237.0/24" || Network("24.138.237.9") != Network("24.138.237.107") ||
		Network("2001:db8:1:2::5") != "2001:db8:1::/48" || Network("::ffff:1.2.3.4") != "1.2.3.0/24" || Network("x") != "x" {
		t.Fatal("redes")
	}
}
