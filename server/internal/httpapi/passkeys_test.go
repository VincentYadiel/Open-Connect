package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"

	"soporte/server/internal/passkeytest"
)

func TestPasskeysAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin(consoleOrigin)
	key := passkeytest.New("consola.test", consoleOrigin)

	// Registro desde Mi cuenta.
	w := h.do("POST", "consola.test", "/api/account/passkeys/begin", nil, withCookie(ck), o)
	if w.Code != 200 {
		t.Fatalf("begin: %d %s", w.Code, w.Body)
	}
	var creation map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &creation)
	pk := creation["publicKey"].(map[string]any)
	if pk["rp"].(map[string]any)["id"] != "consola.test" {
		t.Fatalf("rp: %v", pk["rp"])
	}
	cred, err := key.Register(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": "YubiKey", "password": "mala", "credential": json.RawMessage(cred)}
	if w := h.do("POST", "consola.test", "/api/account/passkeys", body, withCookie(ck), o); w.Code != 400 {
		t.Fatalf("contraseña mala: %d %s", w.Code, w.Body)
	}
	body["password"] = "una contraseña larga"
	if w := h.do("POST", "consola.test", "/api/account/passkeys", body, withCookie(ck), o); w.Code != 201 {
		t.Fatalf("registrar: %d %s", w.Code, w.Body)
	}
	list := decode[[]map[string]any](t, h.do("GET", "consola.test", "/api/account/passkeys", nil, withCookie(ck)).Body.Bytes())
	if len(list) != 1 || list[0]["name"] != "YubiKey" {
		t.Fatalf("lista: %v", list)
	}
	if _, leaked := list[0]["credential"]; leaked {
		t.Fatal("la lista expone la credencial")
	}
	if me := decode[map[string]any](t, h.do("GET", "consola.test", "/api/me", nil, withCookie(ck)).Body.Bytes()); me["passkeys"] != float64(1) {
		t.Fatalf("me: %v", me)
	}

	// Login con contraseña + passkey (sin Origin: rechazado).
	lb := map[string]string{"username": "admin", "password": "una contraseña larga"}
	if w := h.do("POST", "consola.test", "/api/auth/passkey/begin", lb); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/auth/passkey/begin", map[string]string{"username": "admin", "password": "mala"}, o); w.Code != 401 {
		t.Fatalf("contraseña mala: %d", w.Code)
	}
	w = h.do("POST", "consola.test", "/api/auth/passkey/begin", lb, o)
	if w.Code != 200 {
		t.Fatalf("login begin: %d %s", w.Code, w.Body)
	}
	var ch struct {
		Ticket  string          `json:"ticket"`
		Options json.RawMessage `json:"options"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ch)
	assertion, err := key.Assert(ch.Options)
	if err != nil {
		t.Fatal(err)
	}
	fb := map[string]any{"ticket": ch.Ticket, "credential": json.RawMessage(assertion)}
	w = h.do("POST", "consola.test", "/api/auth/passkey/finish", fb, o)
	if w.Code != 200 {
		t.Fatalf("login finish: %d %s", w.Code, w.Body)
	}
	var ck2 string
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-soporte" {
			ck2 = c.Value
		}
	}
	if w := h.do("GET", "consola.test", "/api/sessions", nil, withCookie(ck2)); w.Code != 200 {
		t.Fatalf("sesión por passkey: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/auth/passkey/finish", fb, o); w.Code != 401 {
		t.Fatalf("ticket repetido: %d", w.Code)
	}

	// Quitar el TOTP (hay passkey) y luego la passkey no se puede borrar.
	if w := h.do("POST", "consola.test", "/api/account/totp/remove", map[string]string{"password": "una contraseña larga"}, withCookie(ck), o); w.Code != 204 {
		t.Fatalf("quitar TOTP: %d %s", w.Code, w.Body)
	}
	id := int64(list[0]["id"].(float64))
	if w := h.do("DELETE", "consola.test", fmt.Sprintf("/api/account/passkeys/%d", id), nil, withCookie(ck), o); w.Code != 409 {
		t.Fatalf("último factor: %d %s", w.Code, w.Body)
	}
	if w := h.do("DELETE", "consola.test", "/api/account/passkeys/99999", nil, withCookie(ck), o); w.Code != 404 {
		t.Fatalf("inexistente: %d", w.Code)
	}
}
