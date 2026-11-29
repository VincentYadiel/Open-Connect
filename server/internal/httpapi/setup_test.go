package httpapi

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"testing"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/overlay"
	"soporte/server/internal/update"
)

// Asistente de primer arranque: código de instalación, clave TOTP confirmada y, una vez
// creado el administrador, cerrado para siempre.
func TestSetupWizard(t *testing.T) {
	h := newEmptyHarness(t)
	org := withOrigin("https://consola.test")
	status := func() bool {
		w := h.do("GET", "consola.test", "/api/setup", nil)
		var v struct{ Needed bool }
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		return v.Needed
	}
	if !status() {
		t.Fatal("debería faltar la instalación")
	}
	// Sin código configurado, el asistente no se puede usar.
	if w := h.do("POST", "consola.test", "/api/setup/begin", setupReq{Code: "x", Username: "vincent"}, org); w.Code != 409 {
		t.Fatalf("sin código: %d %s", w.Code, w.Body)
	}
	h.cfg.SetupCode = "ABCD-EFGH-JKLM"
	if w := h.do("POST", "consola.test", "/api/setup/begin", setupReq{Code: "ABCD-EFGH-JKLM", Username: "vincent"}); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/setup/begin", setupReq{Code: "mal", Username: "vincent"}, org); w.Code != 401 {
		t.Fatalf("código malo: %d", w.Code)
	}
	w := h.do("POST", "consola.test", "/api/setup/begin", setupReq{Code: "abcdefghjklm", Username: "Vincent"}, org)
	var begin struct{ Secret, URI string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &begin) != nil || begin.Secret == "" {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	req := setupReq{Code: "ABCD-EFGH-JKLM", Username: "vincent", Name: "Vincent", Password: "una contraseña larga", TOTP: "000000"}
	if w := h.do("POST", "consola.test", "/api/setup", req, org); w.Code != 400 {
		t.Fatalf("TOTP malo: %d %s", w.Code, w.Body)
	}
	req.TOTP, _ = auth.TOTPCode(begin.Secret, h.clk.Now())
	if w := h.do("POST", "consola.test", "/api/setup", req, org); w.Code != 201 {
		t.Fatalf("crear administrador: %d %s", w.Code, w.Body)
	}
	if status() {
		t.Fatal("la instalación sigue abierta")
	}
	// Cerrado: ni con el código correcto.
	if w := h.do("POST", "consola.test", "/api/setup/begin", setupReq{Code: "ABCD-EFGH-JKLM", Username: "otro"}, org); w.Code != 410 {
		t.Fatalf("segunda instalación: %d", w.Code)
	}
	// El administrador entra con su TOTP (paso siguiente, sin repetir el código usado).
	h.clk.Advance(31 * time.Second)
	code, _ := auth.TOTPCode(begin.Secret, h.clk.Now())
	w = h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "vincent", "password": "una contraseña larga", "totp": code}, org)
	if w.Code != 200 {
		t.Fatalf("login del administrador: %d %s", w.Code, w.Body)
	}
}

// CONSOLE_ALLOWED_CIDRS: la consola solo responde a esas redes; ayuda. no cambia.
func TestConsoleAllowedCIDRs(t *testing.T) {
	h := newHarness(t)
	h.cfg.ConsoleAllowed = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	// Sin proxy de confianza, la IP es la de la conexión (192.0.2.1 en httptest).
	if w := h.do("GET", "consola.test", "/api/setup", nil); w.Code != 403 {
		t.Fatalf("consola desde otra red: %d", w.Code)
	}
	if w := h.do("GET", "ayuda.test", "/", nil); w.Code != 200 {
		t.Fatalf("ayuda: %d", w.Code)
	}
	h.cfg.ConsoleAllowed = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	if w := h.do("GET", "consola.test", "/api/setup", nil); w.Code != 200 {
		t.Fatalf("consola desde la red permitida: %d", w.Code)
	}
}

// Con UPDATE_SIGNING_KEY, el servidor firma el agente con la versión de
// OpenConnect.exe.version y manda su clave pública en el instalador.
func TestServerSignsAgent(t *testing.T) {
	u := newUnattended(t)
	exe := u.withAgentExe()
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i)
	}
	u.cfg.UpdateSigningKey = seed
	if err := os.WriteFile(u.cfg.AgentExePath+".version", []byte("1.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := u.svc.LatestAgent()
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if err != nil || m.Version != "1.2.3" || !update.Verify(pub, exe, m) {
		t.Fatalf("manifiesto: %+v %v", m, err)
	}
	if u.svc.UpdatePublicKey() != hex.EncodeToString(pub) {
		t.Fatal("clave pública distinta")
	}
	w := u.console("POST", "/api/installer", map[string]string{"company": "Acme"})
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil || p.UpdateKey != hex.EncodeToString(pub) {
		t.Fatalf("overlay sin la clave de actualización: %+v %v", p, err)
	}
}
