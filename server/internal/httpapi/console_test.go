package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestLoginCookieAndOrigin(t *testing.T) {
	h := newHarness(t)
	body := map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}

	// Sin Origin o con otro Origin: rechazado.
	if w := h.do("POST", "consola.test", "/api/auth/login", body); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/auth/login", body, withOrigin("https://ayuda.test")); w.Code != 403 {
		t.Fatalf("Origin ajeno: %d", w.Code)
	}
	// El login no existe en el host público.
	if w := h.do("POST", "ayuda.test", "/api/auth/login", body, withOrigin("https://ayuda.test")); w.Code != 404 {
		t.Fatalf("login en host público: %d", w.Code)
	}

	w := h.do("POST", "consola.test", "/api/auth/login", body, withOrigin("https://consola.test"))
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	var ck *http.Cookie
	for _, c := range w.Result().Cookies() {
		ck = c
	}
	if ck == nil || ck.Name != "__Host-soporte" || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" || ck.Domain != "" {
		t.Fatalf("cookie: %+v", ck)
	}

	if w := h.do("GET", "consola.test", "/api/me", nil); w.Code != 401 {
		t.Fatalf("me sin cookie: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck.Value)); w.Code != 200 {
		t.Fatalf("me: %d", w.Code)
	}
	// Logout exige Origin y revoca.
	if w := h.do("POST", "consola.test", "/api/auth/logout", nil, withCookie(ck.Value)); w.Code != 403 {
		t.Fatalf("logout sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/auth/logout", nil, withCookie(ck.Value), withOrigin("https://consola.test")); w.Code != 204 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/me", nil, withCookie(ck.Value)); w.Code != 401 {
		t.Fatalf("me tras logout: %d", w.Code)
	}
}

func TestLoginErrors(t *testing.T) {
	h := newHarness(t)
	o := withOrigin("https://consola.test")
	if w := h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "admin", "password": "x", "totp": "000000"}, o); w.Code != 401 {
		t.Fatalf("credenciales malas: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/auth/login", map[string]any{"username": "admin", "extra": 1}, o); w.Code != 400 {
		t.Fatalf("campo desconocido: %d", w.Code)
	}
	for i := 0; i < 5; i++ {
		h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "admin", "password": "x", "totp": "000000"}, o)
	}
	if w := h.do("POST", "consola.test", "/api/auth/login", map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, o); w.Code != 429 {
		t.Fatalf("límite de login: %d", w.Code)
	}
}

func TestCreateAndListSessions(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	if w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck)); w.Code != 403 {
		t.Fatalf("crear sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/sessions", nil, withOrigin("https://consola.test")); w.Code != 401 {
		t.Fatalf("crear sin cookie: %d", w.Code)
	}
	w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), withOrigin("https://consola.test"))
	if w.Code != 201 {
		t.Fatalf("crear: %d %s", w.Code, w.Body)
	}
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	if len(cs.Code) != 6 || cs.PublicURL != "https://ayuda.test" || !cs.CodeExpiresAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("%+v", cs)
	}
	w = h.do("GET", "consola.test", "/api/sessions", nil, withCookie(ck))
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var list []map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0]["id"] != cs.ID || list[0]["state"] != "pending" {
		t.Fatalf("%v", list)
	}
	if _, leaked := list[0]["code"]; leaked {
		t.Fatal("la lista expone el código")
	}
	if w := h.do("GET", "consola.test", "/api/sessions/"+cs.ID, nil, withCookie(ck)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/sessions/nope", nil, withCookie(ck)); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
