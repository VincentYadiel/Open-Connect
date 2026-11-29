package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/overlay"
)

func (h *harness) withAgentExe() []byte {
	exe := append([]byte("MZ-fake-exe-"), bytes.Repeat([]byte{1}, 2048)...)
	p := filepath.Join(h.t.TempDir(), "agent.exe")
	if err := os.WriteFile(p, exe, 0o600); err != nil {
		h.t.Fatal(err)
	}
	h.cfg.AgentExePath = p
	return exe
}

func (h *harness) newCode() (id, code string) {
	ck := h.login()
	w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), withOrigin("https://consola.test"))
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	return cs.ID, cs.Code
}

func (h *harness) redeemForm(code string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func TestRedeemDownloadsExeWithOverlay(t *testing.T) {
	h := newHarness(t)
	exe := h.withAgentExe()
	id, code := h.newCode()
	w := h.redeemForm(code)
	if w.Code != 200 {
		t.Fatalf("canje: %d %s", w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="OpenConnect.exe"` {
		t.Fatal(cd)
	}
	body := w.Body.Bytes()
	if !bytes.HasPrefix(body, exe) {
		t.Fatal("el .exe no está al inicio")
	}
	p, err := overlay.Parse(body)
	if err != nil || p.Server != "https://ayuda.test" || len(p.Ticket) != 43 || len(p.Enroll) != 43 {
		t.Fatalf("overlay: %+v %v", p, err)
	}
	if strings.Contains(w.Header().Get("Location"), p.Ticket) {
		t.Fatal("ticket en una URL")
	}
	// Segundo canje: vuelve a la página con error.
	w = h.redeemForm(code)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?e=invalid" {
		t.Fatalf("reuso: %d %s", w.Code, w.Header().Get("Location"))
	}

	// Handshake con el ticket del overlay.
	w = h.do("POST", "ayuda.test", "/api/agent/handshake", handshakeReq{Ticket: p.Ticket, Hostname: "PC-1", Username: "ana"})
	if w.Code != 200 {
		t.Fatalf("handshake: %d %s", w.Code, w.Body)
	}
	var hr handshakeResp
	_ = json.Unmarshal(w.Body.Bytes(), &hr)
	if hr.SessionID != id || hr.WSURL != "wss://ayuda.test/ws/agent" || len(hr.WSToken) != 43 || hr.ExpiresIn != 30 {
		t.Fatalf("%+v", hr)
	}
	w = h.do("POST", "ayuda.test", "/api/agent/handshake", handshakeReq{Ticket: p.Ticket, Hostname: "PC-1", Username: "ana"})
	if w.Code != 401 {
		t.Fatalf("ticket reutilizado: %d", w.Code)
	}
}

func TestRedeemJSONErrorsAndLimit(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	_, code := h.newCode()
	for i := 0; i < 5; i++ {
		w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": "000000"})
		if w.Code != 404 {
			t.Fatalf("código malo: %d", w.Code)
		}
	}
	w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code})
	if w.Code != 429 {
		t.Fatalf("límite: %d", w.Code)
	}
	h.clk.Advance(15 * time.Minute)
	_, code = h.newCode() // el anterior ya venció (10 min)
	if w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code}); w.Code != 200 {
		t.Fatalf("tras la ventana: %d", w.Code)
	}
}

func TestRedeemWithoutAgentDoesNotSpendCode(t *testing.T) {
	h := newHarness(t)
	h.cfg.AgentExePath = filepath.Join(t.TempDir(), "no-existe.exe")
	_, code := h.newCode()
	if w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code}); w.Code != 503 {
		t.Fatalf("sin agente: %d", w.Code)
	}
	h.withAgentExe()
	if w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code}); w.Code != 200 {
		t.Fatalf("el código se gastó: %d", w.Code)
	}
}

func TestRedeemRejectsForeignOriginAndConsoleHost(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	_, code := h.newCode()
	if w := h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code}, withOrigin("https://evil.test")); w.Code != 403 {
		t.Fatalf("origen ajeno: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/public/redeem", map[string]string{"code": code}); w.Code != 404 {
		t.Fatalf("canje en host de consola: %d", w.Code)
	}
}

// Lo que hace el navegador del cliente: POST de formulario con su Origin.
func TestRedeemFormWithBrowserOrigin(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	_, code := h.newCode()
	r := httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://ayuda.test")
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("canje desde el navegador: %d %s", w.Code, w.Body)
	}
}

// Con el reloj del equipo mal, el certificado no vale y Chrome manda «Origin: null»:
// el formulario vuelve a la ayuda con un aviso entendible y el código no se gasta.
func TestRedeemFormBadOriginShowsNotice(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	_, code := h.newCode()
	r := httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "null")
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if w.Code != 303 || w.Header().Get("Location") != "/?e=origin" {
		t.Fatalf("origen null: %d %q", w.Code, w.Header().Get("Location"))
	}
	page := h.do("GET", "ayuda.test", "/?e=origin", nil).Body.String()
	if !strings.Contains(page, "fecha y la hora de tu equipo") {
		t.Fatal("falta el aviso")
	}
	// La página lleva la hora del servidor para el aviso del reloj.
	if !strings.Contains(page, fmt.Sprintf(`data-now="%d"`, h.clk.Now().UnixMilli())) || !strings.Contains(page, "/static/public.js") {
		t.Fatal("falta la hora del servidor")
	}
	// El código sigue sirviendo.
	r = httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://ayuda.test")
	w = httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("canje después: %d", w.Code)
	}
}
