package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestClientsAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin("https://consola.test")
	c := withCookie(ck)

	if w := h.do("POST", "consola.test", "/api/clients", map[string]string{"name": "Ana"}, c); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	for _, bad := range []map[string]string{{"name": ""}, {"name": strings.Repeat("x", 81)}, {"name": "a\nb"}, {"name": "x", "company": strings.Repeat("e", 81)}} {
		if w := h.do("POST", "consola.test", "/api/clients", bad, c, o); w.Code != 400 {
			t.Fatalf("%v: %d", bad, w.Code)
		}
	}
	w := h.do("POST", "consola.test", "/api/clients", map[string]string{"company": " Acme ", "name": " Ana Pérez ", "notes": "recepción"}, c, o)
	if w.Code != 201 {
		t.Fatalf("crear: %d %s", w.Code, w.Body)
	}
	var cl struct {
		ID      int64  `json:"id"`
		Company string `json:"company"`
		Name    string `json:"name"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cl)
	if cl.Company != "Acme" || cl.Name != "Ana Pérez" {
		t.Fatalf("no se recortaron espacios: %+v", cl)
	}
	if w := h.do("POST", "consola.test", "/api/clients", map[string]string{"company": "acme", "name": "ana pérez"}, c, o); w.Code != 409 {
		t.Fatalf("duplicado: %d", w.Code)
	}

	// Sesión con cliente y nota; cliente inexistente; nota larga.
	w = h.do("POST", "consola.test", "/api/sessions", map[string]any{"client_id": cl.ID, "note": "no imprime"}, c, o)
	if w.Code != 201 {
		t.Fatalf("sesión con cliente: %d %s", w.Code, w.Body)
	}
	if w := h.do("POST", "consola.test", "/api/sessions", map[string]any{"client_id": 999999}, c, o); w.Code != 400 {
		t.Fatalf("cliente inexistente: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/sessions", map[string]any{"note": strings.Repeat("n", 201)}, c, o); w.Code != 400 {
		t.Fatalf("nota larga: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/sessions", nil, c, o); w.Code != 201 {
		t.Fatalf("sesión sin cuerpo (curl): %d", w.Code)
	}

	var list []map[string]any
	w = h.do("GET", "consola.test", fmt.Sprintf("/api/sessions?client=%d", cl.ID), nil, c)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0]["client_name"] != "Ana Pérez" || list[0]["client_company"] != "Acme" || list[0]["note"] != "no imprime" || list[0]["operator_name"] != "admin" {
		t.Fatalf("filtro: %v", list)
	}
	list = nil
	w = h.do("GET", "consola.test", "/api/sessions?client=none", nil, c)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0]["client_id"] != nil {
		t.Fatalf("sin cliente: %v", list)
	}
	if w := h.do("GET", "consola.test", "/api/sessions?client=abc", nil, c); w.Code != 400 {
		t.Fatal(w.Code)
	}

	var clients []map[string]any
	w = h.do("GET", "consola.test", "/api/clients", nil, c)
	_ = json.Unmarshal(w.Body.Bytes(), &clients)
	if len(clients) != 1 || clients[0]["sessions"] != float64(1) || clients[0]["live_sessions"] != float64(1) {
		t.Fatalf("lista: %v", clients)
	}

	// Editar.
	path := fmt.Sprintf("/api/clients/%d", cl.ID)
	if w := h.do("PUT", "consola.test", path, map[string]string{"company": "Acme SA", "name": "Ana Pérez"}, c, o); w.Code != 200 {
		t.Fatalf("editar: %d %s", w.Code, w.Body)
	}
	if w := h.do("PUT", "consola.test", "/api/clients/999999", map[string]string{"name": "X"}, c, o); w.Code != 404 {
		t.Fatalf("editar inexistente: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/clients", nil); w.Code != 401 {
		t.Fatalf("sin sesión: %d", w.Code)
	}
}
