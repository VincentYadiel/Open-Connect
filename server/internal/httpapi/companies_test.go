package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"soporte/server/internal/overlay"
)

func TestCompaniesAPI(t *testing.T) {
	h := newHarness(t)
	ck := h.login()
	o := withOrigin("https://consola.test")
	c := withCookie(ck)

	if w := h.do("POST", "consola.test", "/api/companies", map[string]string{"name": "Acme"}, c); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	for _, bad := range []string{"", "  ", strings.Repeat("x", 81), "a\nb"} {
		if w := h.do("POST", "consola.test", "/api/companies", map[string]string{"name": bad}, c, o); w.Code != 400 {
			t.Fatalf("%q: %d", bad, w.Code)
		}
	}
	var acme struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	w := h.do("POST", "consola.test", "/api/companies", map[string]string{"name": " Acme "}, c, o)
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &acme) != nil || acme.Name != "Acme" {
		t.Fatalf("crear: %d %s", w.Code, w.Body)
	}
	if w := h.do("POST", "consola.test", "/api/companies", map[string]string{"name": "acme"}, c, o); w.Code != 409 {
		t.Fatalf("duplicada: %d", w.Code)
	}
	path := fmt.Sprintf("/api/companies/%d", acme.ID)
	if w := h.do("PUT", "consola.test", path, map[string]string{"name": "Acme SA"}, c, o); w.Code != 200 {
		t.Fatalf("renombrar: %d %s", w.Code, w.Body)
	}
	if w := h.do("PUT", "consola.test", "/api/companies/999", map[string]string{"name": "X"}, c, o); w.Code != 404 {
		t.Fatalf("renombrar inexistente: %d", w.Code)
	}

	// Una PC sin empresa se mueve a Acme SA.
	w = h.do("POST", "consola.test", "/api/clients", map[string]string{"name": "Caja"}, c, o)
	var pc struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pc)
	move := func(body any) int {
		return h.do("POST", "consola.test", "/api/clients/move", body, c, o).Code
	}
	if code := move(map[string]any{"client_ids": []int64{}}); code != 400 {
		t.Fatalf("sin PCs: %d", code)
	}
	if code := move(map[string]any{"client_ids": []int64{pc.ID}, "company_id": 999}); code != 400 {
		t.Fatalf("empresa inexistente: %d", code)
	}
	if code := move(map[string]any{"client_ids": []int64{999}, "company_id": acme.ID}); code != 404 {
		t.Fatalf("PC inexistente: %d", code)
	}
	if code := move(map[string]any{"client_ids": []int64{pc.ID, pc.ID}, "company_id": acme.ID}); code != 204 {
		t.Fatalf("mover: %d", code)
	}
	var list []map[string]any
	_ = json.Unmarshal(h.do("GET", "consola.test", "/api/companies", nil, c).Body.Bytes(), &list)
	if len(list) != 1 || list[0]["name"] != "Acme SA" || list[0]["pcs"] != float64(1) {
		t.Fatalf("lista: %v", list)
	}
	if w := h.do("DELETE", "consola.test", path, nil, c, o); w.Code != 409 {
		t.Fatalf("borrar con PCs: %d", w.Code)
	}
	if code := move(map[string]any{"client_ids": []int64{pc.ID}, "company_id": nil}); code != 204 {
		t.Fatalf("sacar de la empresa: %d", code)
	}
	if w := h.do("DELETE", "consola.test", path, nil, c, o); w.Code != 204 {
		t.Fatalf("borrar vacía: %d %s", w.Code, w.Body)
	}
	if w := h.do("POST", "consola.test", "/api/sessions", map[string]any{"company_id": acme.ID}, c, o); w.Code != 400 {
		t.Fatalf("sesión con empresa borrada: %d", w.Code)
	}

	// Todo queda en la auditoría.
	var events []map[string]any
	_ = json.Unmarshal(h.do("GET", "consola.test", "/api/audit?limit=100", nil, c).Body.Bytes(), &events)
	seen := map[string]bool{}
	for _, e := range events {
		seen[e["type"].(string)] = true
	}
	for _, typ := range []string{"company_created", "company_renamed", "clients_moved", "company_deleted"} {
		if !seen[typ] {
			t.Fatalf("falta %s en la auditoría", typ)
		}
	}
}

// Una sesión con código para una empresa (sin PC): la PC que se instala queda en esa
// empresa con su nombre de Windows.
func TestCodeProgramGoesToCompany(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	w := u.console("POST", "/api/companies", map[string]string{"name": "Cacao Pharmacy"})
	var k struct {
		ID int64 `json:"id"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &k) != nil {
		t.Fatalf("empresa: %d %s", w.Code, w.Body)
	}
	w = u.console("POST", "/api/sessions", map[string]any{"company_id": k.ID})
	var cs createdSession
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &cs) != nil {
		t.Fatalf("sesión: %d %s", w.Code, w.Body)
	}
	ss, _ := u.svc.Store.Session(u.ctx, cs.ID)
	if ss.ClientCompany == nil || *ss.ClientCompany != "Cacao Pharmacy" {
		t.Fatalf("la sesión no muestra la empresa: %+v", ss)
	}
	w = u.do("POST", "127.0.0.1", "/api/public/redeem", map[string]string{"code": cs.Code})
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, w := u.enroll(p.Enroll); w.Code != 201 {
		t.Fatalf("inscripción: %d %s", w.Code, w.Body)
	}
	l := u.devices()
	if len(l) != 1 || l[0].ClientCompany == nil || *l[0].ClientCompany != "Cacao Pharmacy" || l[0].ClientName != "PC-CAJA" {
		t.Fatalf("equipo: %+v", l)
	}
	// La sesión del código queda en el historial de la PC nueva.
	ss, _ = u.svc.Store.Session(u.ctx, cs.ID)
	if ss.ClientID == nil || *ss.ClientID != l[0].ClientID {
		t.Fatalf("la sesión no quedó en la PC: %+v", ss)
	}
}
