package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/auth"
)

const consoleOrigin = "https://consola.test"

// loginAs inicia sesión y devuelve la cookie y la respuesta.
func (h *harness) loginAs(user, password, totp string) (string, map[string]any) {
	h.t.Helper()
	w := h.do("POST", "consola.test", "/api/auth/login",
		map[string]string{"username": user, "password": password, "totp": totp}, withOrigin(consoleOrigin))
	if w.Code != 200 {
		h.t.Fatalf("login %s: %d %s", user, w.Code, w.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-soporte" {
			return c.Value, body
		}
	}
	h.t.Fatal("sin cookie")
	return "", nil
}

func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}

type createdUserResp struct {
	ID           int64  `json:"id"`
	TempPassword string `json:"temp_password"`
}

func TestUsersAPI(t *testing.T) {
	h := newHarness(t)
	admin := h.login()
	o := withOrigin(consoleOrigin)

	me := decode[map[string]any](t, h.do("GET", "consola.test", "/api/me", nil, withCookie(admin)).Body.Bytes())
	if me["role"] != "admin" || me["setup_required"] != false || me["has_totp"] != true {
		t.Fatalf("me: %v", me)
	}

	// Alta: exige Origin; valida; no duplica.
	body := map[string]string{"username": "ana", "display_name": "Ana", "role": "technician"}
	if w := h.do("POST", "consola.test", "/api/users", body, withCookie(admin)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/users", map[string]string{"username": "ana", "role": "jefe"}, withCookie(admin), o); w.Code != 400 {
		t.Fatalf("rol inválido: %d %s", w.Code, w.Body)
	}
	w := h.do("POST", "consola.test", "/api/users", body, withCookie(admin), o)
	if w.Code != 201 {
		t.Fatalf("alta: %d %s", w.Code, w.Body)
	}
	cu := decode[createdUserResp](t, w.Body.Bytes())
	if w := h.do("POST", "consola.test", "/api/users", body, withCookie(admin), o); w.Code != 409 {
		t.Fatalf("duplicado: %d", w.Code)
	}

	// Primer login con la temporal: sesión limitada.
	ana, lr := h.loginAs("ana", cu.TempPassword, "")
	if lr["setup_required"] != true {
		t.Fatalf("login: %v", lr)
	}
	if w := h.do("GET", "consola.test", "/api/sessions", nil, withCookie(ana)); w.Code != 403 {
		t.Fatalf("sesión limitada ve sesiones: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/ws/console/x", nil, withCookie(ana)); w.Code != 403 {
		t.Fatalf("sesión limitada abre el visor: %d", w.Code)
	}
	me = decode[map[string]any](t, h.do("GET", "consola.test", "/api/me", nil, withCookie(ana)).Body.Bytes())
	if me["setup_required"] != true || me["role"] != "technician" {
		t.Fatalf("me pendiente: %v", me)
	}
	if w := h.do("POST", "consola.test", "/api/account/password", map[string]string{"current": cu.TempPassword, "new": "otra contraseña larga"}, withCookie(ana), o); w.Code != 403 {
		t.Fatalf("cambiar contraseña pendiente: %d", w.Code)
	}

	// Configurar la cuenta.
	w = h.do("POST", "consola.test", "/api/account/totp/begin", nil, withCookie(ana), o)
	if w.Code != 200 {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	begin := decode[map[string]string](t, w.Body.Bytes())
	secret := begin["secret"]
	if !strings.HasPrefix(begin["qr"], "data:image/png;base64,") {
		t.Fatalf("sin QR: %.60s", begin["qr"])
	}
	if w := h.do("POST", "consola.test", "/api/account/setup", map[string]string{"password": "corta", "totp": "123456"}, withCookie(ana), o); w.Code != 400 {
		t.Fatalf("setup malo: %d", w.Code)
	}
	c, _ := auth.TOTPCode(secret, h.clk.Now())
	if w := h.do("POST", "consola.test", "/api/account/setup", map[string]string{"password": "la nueva de ana!!", "totp": c}, withCookie(ana), o); w.Code != 204 {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "consola.test", "/api/sessions", nil, withCookie(ana)); w.Code != 200 {
		t.Fatalf("tras configurar: %d", w.Code)
	}

	// Un técnico no administra usuarios.
	if w := h.do("GET", "consola.test", "/api/users", nil, withCookie(ana)); w.Code != 403 {
		t.Fatalf("técnico lista usuarios: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/users", map[string]string{"username": "beto", "role": "admin"}, withCookie(ana), o); w.Code != 403 {
		t.Fatalf("técnico crea usuarios: %d", w.Code)
	}

	// Lista.
	list := decode[[]map[string]any](t, h.do("GET", "consola.test", "/api/users", nil, withCookie(admin)).Body.Bytes())
	if len(list) != 2 || list[1]["username"] != "ana" || list[1]["has_totp"] != true || list[1]["temp_password"] != false {
		t.Fatalf("lista: %v", list)
	}
	if _, leaked := list[1]["password_hash"]; leaked {
		t.Fatal("la lista expone secretos")
	}
	adminID := int64(list[0]["id"].(float64))

	// Sobre sí mismo: 403. Id raro: 400. Inexistente: 404.
	if w := h.do("POST", "consola.test", fmt.Sprintf("/api/users/%d/disable", adminID), nil, withCookie(admin), o); w.Code != 403 {
		t.Fatalf("desactivarse: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/users/x/disable", nil, withCookie(admin), o); w.Code != 400 {
		t.Fatalf("id raro: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/users/99999/disable", nil, withCookie(admin), o); w.Code != 404 {
		t.Fatalf("inexistente: %d", w.Code)
	}

	// Editar rol.
	if w := h.do("PUT", "consola.test", fmt.Sprintf("/api/users/%d", cu.ID), map[string]string{"display_name": "Ana L.", "role": "admin"}, withCookie(admin), o); w.Code != 204 {
		t.Fatalf("editar: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "consola.test", "/api/users", nil, withCookie(ana)); w.Code != 200 {
		t.Fatalf("ana ya es admin: %d", w.Code)
	}

	// Desactivar: la sesión de ana cae (401) y no puede volver a entrar.
	if w := h.do("POST", "consola.test", fmt.Sprintf("/api/users/%d/disable", cu.ID), nil, withCookie(admin), o); w.Code != 204 {
		t.Fatalf("desactivar: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ana)); w.Code != 401 {
		t.Fatalf("sesión tras desactivar: %d", w.Code)
	}
	h.clk.Advance(time.Minute)
	c, _ = auth.TOTPCode(secret, h.clk.Now())
	if w := h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "ana", "password": "la nueva de ana!!", "totp": c}, o); w.Code != 401 {
		t.Fatalf("login desactivada: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", fmt.Sprintf("/api/users/%d/enable", cu.ID), nil, withCookie(admin), o); w.Code != 204 {
		t.Fatalf("reactivar: %d", w.Code)
	}

	// Restablecer: devuelve otra temporal, que vuelve a dar sesión limitada.
	w = h.do("POST", "consola.test", fmt.Sprintf("/api/users/%d/reset", cu.ID), nil, withCookie(admin), o)
	if w.Code != 200 {
		t.Fatalf("restablecer: %d", w.Code)
	}
	rs := decode[createdUserResp](t, w.Body.Bytes())
	if rs.TempPassword == "" || rs.TempPassword == cu.TempPassword {
		t.Fatalf("%+v", rs)
	}
	if _, lr := h.loginAs("ana", rs.TempPassword, ""); lr["setup_required"] != true {
		t.Fatalf("tras restablecer: %v", lr)
	}

	// La temporal vencida da un mensaje propio (401 en el login).
	h.clk.Advance(73 * time.Hour)
	w = h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "ana", "password": rs.TempPassword}, o)
	if w.Code != 401 || decode[map[string]string](t, w.Body.Bytes())["error"] == "usuario, contraseña o código incorrectos" {
		t.Fatalf("temporal vencida: %d %s", w.Code, w.Body)
	}
}

func TestAccountPasswordAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin(consoleOrigin)
	if w := h.do("POST", "consola.test", "/api/account/password", map[string]string{"current": "mala", "new": "una contraseña nueva"}, withCookie(ck), o); w.Code != 400 {
		t.Fatalf("actual mala: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/account/password", map[string]string{"current": "una contraseña larga", "new": "una contraseña nueva"}, withCookie(ck), o); w.Code != 204 {
		t.Fatalf("cambiar: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)); w.Code != 200 {
		t.Fatal("la sesión actual debe seguir")
	}
	// Cambiar el TOTP desde la cuenta.
	secret := decode[map[string]string](t, h.do("POST", "consola.test", "/api/account/totp/begin", nil, withCookie(ck), o).Body.Bytes())["secret"]
	c, _ := auth.TOTPCode(secret, h.clk.Now())
	if w := h.do("POST", "consola.test", "/api/account/totp", map[string]string{"password": "una contraseña nueva", "totp": c}, withCookie(ck), o); w.Code != 204 {
		t.Fatalf("cambiar TOTP: %d %s", w.Code, w.Body)
	}
}
