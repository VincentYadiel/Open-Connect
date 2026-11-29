package httpapi

import (
	"net/http"
	"testing"
	"time"
)

func TestIdleTimeoutAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin(consoleOrigin)

	if me := decode[map[string]any](t, h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)).Body.Bytes()); me["idle_minutes"] != float64(10) {
		t.Fatalf("me: %v", me)
	}
	// Los GET (el sondeo de las listas) no cuentan como actividad.
	h.clk.Advance(6 * time.Minute)
	for _, p := range []string{"/api/sessions", "/api/devices", "/api/me"} {
		if w := h.do("GET", "consola.test", p, nil, withCookie(ck)); w.Code != 200 {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
	st := decode[map[string]int](t, h.do("GET", "consola.test", "/api/session", nil, withCookie(ck)).Body.Bytes())
	if st["idle_seconds"] != 240 || st["idle_minutes"] != 10 {
		t.Fatalf("estado: %v", st)
	}
	// La señal de la consola sí (exige Origin).
	if w := h.do("POST", "consola.test", "/api/activity", nil, withCookie(ck)); w.Code != 403 {
		t.Fatalf("señal sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/activity", nil, withCookie(ck), o); w.Code != 204 {
		t.Fatalf("señal: %d", w.Code)
	}
	h.clk.Advance(9 * time.Minute)
	// Una acción también cuenta (crear una sesión con código).
	if w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), o); w.Code != 201 {
		t.Fatalf("acción: %d", w.Code)
	}
	h.clk.Advance(9 * time.Minute)
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)); w.Code != 200 {
		t.Fatalf("tras la acción: %d", w.Code)
	}
	// 10 minutos sin actividad: 401 en todo, y la señal no la revive.
	h.clk.Advance(time.Minute)
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)); w.Code != 401 {
		t.Fatalf("inactiva: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/activity", nil, withCookie(ck), o); w.Code != 401 {
		t.Fatalf("señal tras cerrar: %d", w.Code)
	}

	// Ajuste del administrador.
	ck = h.loginAt()
	if w := h.do("PUT", "consola.test", "/api/security", map[string]int{"idle_minutes": 0}, withCookie(ck), o); w.Code != 400 {
		t.Fatalf("0 minutos: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/security", map[string]int{"idle_minutes": 30}, withCookie(ck), o); w.Code != 200 {
		t.Fatalf("30 minutos: %d %s", w.Code, w.Body)
	}
	h.clk.Advance(20 * time.Minute)
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)); w.Code != 200 {
		t.Fatalf("con 30 minutos: %d", w.Code)
	}
}

// loginAt inicia sesión de nuevo con el próximo código TOTP (el anterior ya se usó).
func (h *harness) loginAt() string {
	h.t.Helper()
	h.clk.Advance(31 * time.Second)
	return h.login()
}

func TestConsoleNetworksAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin(consoleOrigin)
	// httptest manda desde 192.0.2.1.
	got := decode[map[string]any](t, h.do("GET", "consola.test", "/api/security", nil, withCookie(ck)).Body.Bytes())
	if got["your_ip"] != "192.0.2.1" {
		t.Fatalf("ip: %v", got)
	}
	if w := h.do("PUT", "consola.test", "/api/security", map[string]any{"idle_minutes": 10, "console_networks": []string{"10.0.0.0/8"}}, withCookie(ck), o); w.Code != 400 {
		t.Fatalf("dejarse afuera: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/security", map[string]any{"idle_minutes": 10, "console_networks": []string{"192.0.2.0/24"}}, withCookie(ck), o); w.Code != 200 {
		t.Fatalf("guardar: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)); w.Code != 200 {
		t.Fatalf("desde la red permitida: %d", w.Code)
	}
	// Desde otra red: la consola no se abre (ni la página).
	other := func(r *http.Request) { r.RemoteAddr = "198.51.100.4:1234" }
	if w := h.do("GET", "consola.test", "/", nil, other); w.Code != 403 {
		t.Fatalf("página desde otra red: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck), other); w.Code != 403 {
		t.Fatalf("API desde otra red: %d", w.Code)
	}
	// La página de ayuda sigue abierta para todos.
	if w := h.do("GET", "ayuda.test", "/", nil, other); w.Code != 200 {
		t.Fatalf("ayuda desde otra red: %d", w.Code)
	}
}
