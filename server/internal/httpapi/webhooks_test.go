package httpapi

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"soporte/server/internal/app"
	"soporte/server/internal/auth"
	"soporte/server/internal/store"
)

func TestWebhooksAPI(t *testing.T) {
	h := newHarness(t)
	admin := h.login()
	o := withOrigin(consoleOrigin)

	// Técnico: no ve ni crea los generales, pero sí su webhook propio.
	_, secret, err := app.CreateOperator(context.Background(), h.svc.Store, h.cfg.TOTPEncKey, "tecnico", "una contraseña larga",
		store.RoleTechnician, auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := auth.TOTPCode(secret, h.clk.Now())
	tech, _ := h.loginAs("tecnico", "una contraseña larga", c)
	if w := h.do("GET", "consola.test", "/api/webhooks", nil, withCookie(tech)); w.Code != 403 {
		t.Fatalf("técnico lista: %d", w.Code)
	}
	body := map[string]string{"name": "Slack", "kind": "slack", "url": "https://hooks.slack.com/services/T/B/SECRETO"}
	if w := h.do("POST", "consola.test", "/api/webhooks", body, withCookie(tech), o); w.Code != 403 {
		t.Fatalf("técnico crea: %d", w.Code)
	}

	// Administrador: sin Origin no; URL privada no; bien.
	if w := h.do("POST", "consola.test", "/api/webhooks", body, withCookie(admin)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/webhooks", map[string]string{"name": "LAN", "kind": "json", "url": "https://10.0.0.1/x"}, withCookie(admin), o); w.Code != 400 {
		t.Fatalf("privada: %d", w.Code)
	}
	w := h.do("POST", "consola.test", "/api/webhooks", body, withCookie(admin), o)
	if w.Code != 201 || strings.Contains(w.Body.String(), "SECRETO") || !strings.Contains(w.Body.String(), `"url_hint":"https://hooks.slack.com/…"`) {
		t.Fatalf("crear: %d %s", w.Code, w.Body)
	}
	id := decode[map[string]any](t, w.Body.Bytes())["id"].(float64)
	list := h.do("GET", "consola.test", "/api/webhooks", nil, withCookie(admin))
	if list.Code != 200 || strings.Contains(list.Body.String(), "SECRETO") {
		t.Fatalf("lista: %s", list.Body)
	}
	// Idioma de los avisos: por defecto español; se cambia a inglés (solo administradores).
	if !strings.Contains(w.Body.String(), `"lang":"es"`) {
		t.Fatalf("idioma por defecto: %s", w.Body)
	}
	if w := h.do("PUT", "consola.test", "/api/webhooks/"+itoa(id)+"/lang", map[string]string{"lang": "en"}, withCookie(tech), o); w.Code != 403 {
		t.Fatalf("idioma, técnico: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/webhooks/"+itoa(id)+"/lang", map[string]string{"lang": "fr"}, withCookie(admin), o); w.Code != 400 {
		t.Fatalf("idioma inválido: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/webhooks/"+itoa(id)+"/lang", map[string]string{"lang": "en"}, withCookie(admin), o); w.Code != 200 || !strings.Contains(w.Body.String(), `"lang":"en"`) {
		t.Fatalf("idioma: %d %s", w.Code, w.Body)
	}
	// Sin envío de avisos en este servidor de prueba: 503 al probar.
	if w := h.do("POST", "consola.test", "/api/webhooks/"+itoa(id)+"/test", nil, withCookie(admin), o); w.Code != 503 {
		t.Fatalf("probar: %d", w.Code)
	}

	// Webhook propio del técnico.
	if w := h.do("GET", "consola.test", "/api/account/webhook", nil, withCookie(tech)); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "null" {
		t.Fatalf("sin propio: %s", w.Body)
	}
	if w := h.do("PUT", "consola.test", "/api/account/webhook", map[string]string{"kind": "discord", "url": "https://discord.com/api/webhooks/1/SECRETO"}, withCookie(tech), o); w.Code != 200 || strings.Contains(w.Body.String(), "SECRETO") {
		t.Fatalf("poner propio: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "consola.test", "/api/account/webhook", nil, withCookie(tech)); !strings.Contains(w.Body.String(), `"kind":"discord"`) {
		t.Fatalf("propio: %s", w.Body)
	}
	if w := h.do("PUT", "consola.test", "/api/account/webhook/lang", map[string]string{"lang": "en"}, withCookie(tech), o); w.Code != 200 || !strings.Contains(w.Body.String(), `"lang":"en"`) {
		t.Fatalf("idioma propio: %d %s", w.Code, w.Body)
	}
	if w := h.do("DELETE", "consola.test", "/api/account/webhook", nil, withCookie(tech), o); w.Code != 204 {
		t.Fatalf("quitar propio: %d", w.Code)
	}
	// El técnico no puede borrar el general.
	if w := h.do("DELETE", "consola.test", "/api/webhooks/"+itoa(id), nil, withCookie(tech), o); w.Code != 403 {
		t.Fatalf("técnico borra: %d", w.Code)
	}
	if w := h.do("DELETE", "consola.test", "/api/webhooks/"+itoa(id), nil, withCookie(admin), o); w.Code != 204 {
		t.Fatalf("borrar: %d", w.Code)
	}
}

func itoa(f float64) string { return strconv.FormatInt(int64(f), 10) }
