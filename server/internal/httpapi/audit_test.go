package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"soporte/server/internal/overlay"
)

// El flujo deja los eventos esperados y ningún secreto en la tabla de auditoría.
func TestAuditTrailHasNoSecrets(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	ctx := context.Background()

	// Un login fallido con contraseña y TOTP visibles.
	h.do("POST", "consola.test", "/api/auth/login",
		map[string]string{"username": "admin", "password": "contraseña-secreta-mala", "totp": "999999"},
		withOrigin("https://consola.test"))
	ck := h.login()
	w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), withOrigin("https://consola.test"))
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": "000000"})
	w = h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": cs.Code})
	p, _ := overlay.Parse(w.Body.Bytes())
	w = h.do("POST", "ayuda.test", "/api/agent/handshake", handshakeReq{Ticket: p.Ticket, Hostname: "PC-1", Username: "ana"})
	var hr handshakeResp
	_ = json.Unmarshal(w.Body.Bytes(), &hr)

	var dump string
	if err := h.svc.Store.Pool().QueryRow(ctx,
		`SELECT coalesce(string_agg(type || ' ' || actor || ' ' || coalesce(ip,'') || ' ' || meta::text, E'\n' ORDER BY id), '') FROM audit_events`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for name, secret := range map[string]string{
		"código": cs.Code, "ticket": p.Ticket, "token ws": hr.WSToken, "cookie": ck,
		"contraseña": "contraseña-secreta-mala", "totp": "999999", "contraseña real": "una contraseña larga",
	} {
		if strings.Contains(dump, secret) {
			t.Errorf("la auditoría contiene el %s:\n%s", name, dump)
		}
	}
	for _, typ := range []string{"login_fail", "login_ok", "code_created", "redeem_failed", "code_redeemed", "agent_handshake"} {
		if !strings.Contains(dump, typ) {
			t.Errorf("falta el evento %s:\n%s", typ, dump)
		}
	}

	// La API de auditoría exige sesión y filtra por sesión.
	if w := h.do("GET", "consola.test", "/api/audit", nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w = h.do("GET", "consola.test", "/api/audit?session="+cs.ID, nil, withCookie(ck))
	var evs []map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &evs)
	if w.Code != 200 || len(evs) != 3 { // code_created, code_redeemed, agent_handshake
		t.Fatalf("%d %v", w.Code, evs)
	}
}
