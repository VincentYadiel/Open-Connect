package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/overlay"
	"soporte/server/internal/store"
)

// Flujo completo sobre HTTP y WebSocket reales: login → código → canje → handshake →
// agente WS → consola WS → consentimiento → video y entrada → fin por la API.
// Para que el enrutamiento por host funcione con httptest, el host público es
// 127.0.0.1 y el de la consola, localhost (ambos llegan al mismo servidor).
func TestEndToEndOverWebSocket(t *testing.T) {
	h := newHarness(t)
	h.cfg.PublicHost, h.cfg.ConsoleHost = "127.0.0.1", "localhost"
	h.srv = New(h.cfg, discard(), Deps{Service: h.svc, LoginLimits: h.srv.loginLimits})
	h.h = h.srv.Handler()
	ts := httptest.NewServer(h.h)
	defer ts.Close()
	port := ts.URL[strings.LastIndex(ts.URL, ":")+1:]
	consoleOrigin := "https://localhost"

	// Login, código y canje por las mismas funciones del harness (sin red).
	w := h.do("POST", "localhost", "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(consoleOrigin))
	if w.Code != 200 {
		t.Fatalf("login %d", w.Code)
	}
	cookie := w.Result().Cookies()[0].Value
	w = h.do("POST", "localhost", "/api/sessions", nil, withCookie(cookie), withOrigin(consoleOrigin))
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	h.withAgentExe()
	w = h.do("POST", "127.0.0.1", "/api/public/redeem", map[string]string{"code": cs.Code})
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil {
		t.Fatalf("canje %d: %v", w.Code, err)
	}
	w = h.do("POST", "127.0.0.1", "/api/agent/handshake", handshakeReq{Ticket: p.Ticket, Hostname: "PC-ANA", Username: "ana"})
	var hr handshakeResp
	_ = json.Unmarshal(w.Body.Bytes(), &hr)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Consola: sin Origin correcto o sin cookie, rechazada.
	consoleURL := "ws://localhost:" + port + "/ws/console/" + cs.ID
	if _, resp, err := websocket.Dial(ctx, consoleURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Cookie": {"__Host-soporte=" + cookie}, "Origin": {"https://evil.test"}}}); err == nil || resp.StatusCode != 403 {
		t.Fatalf("consola con Origin ajeno aceptada: %v", err)
	}
	if _, resp, err := websocket.Dial(ctx, consoleURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Origin": {consoleOrigin}}}); err == nil || resp.StatusCode != 401 {
		t.Fatalf("consola sin cookie aceptada: %v", err)
	}
	console, _, err := websocket.Dial(ctx, consoleURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Cookie": {"__Host-soporte=" + cookie}, "Origin": {consoleOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer console.CloseNow()

	// Agente: sin token o con token inventado, rechazado. El token no va en la URL.
	agentURL := "ws://127.0.0.1:" + port + "/ws/agent"
	if _, resp, err := websocket.Dial(ctx, agentURL, nil); err == nil || resp.StatusCode != 401 {
		t.Fatal("agente sin token aceptado")
	}
	if _, resp, err := websocket.Dial(ctx, agentURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + strings.Repeat("A", 43)}}}); err == nil || resp.StatusCode != 401 {
		t.Fatal("agente con token inventado aceptado")
	}
	agent, _, err := websocket.Dial(ctx, agentURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + hr.WSToken}}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.CloseNow()
	// El token es de un solo uso.
	if _, resp, err := websocket.Dial(ctx, agentURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + hr.WSToken}}}); err == nil || resp.StatusCode != 401 {
		t.Fatal("token WS reutilizado")
	}

	waitFor := func(c *websocket.Conn, typ, state string) map[string]any {
		t.Helper()
		for {
			mt, data, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("esperando %s/%s: %v", typ, state, err)
			}
			if mt != websocket.MessageText {
				continue
			}
			var v map[string]any
			_ = json.Unmarshal(data, &v)
			if v["type"] == typ && (state == "" || v["state"] == state) {
				return v
			}
		}
	}
	waitFor(agent, "state", "agent_connected")
	_ = agent.Write(ctx, websocket.MessageText, []byte(`{"type":"consent","granted":true}`))
	waitFor(console, "state", "active")
	waitFor(agent, "state", "active")

	_ = agent.Write(ctx, websocket.MessageBinary, []byte("\x01\xff\xd8jpeg"))
	if mt, data, err := console.Read(ctx); err != nil || mt != websocket.MessageBinary || string(data) != "\x01\xff\xd8jpeg" {
		t.Fatalf("video: %v %q", err, data)
	}
	_ = console.Write(ctx, websocket.MessageText, []byte(`{"type":"input","kind":"mousemove","x":0.5,"y":0.5}`))
	waitFor(agent, "input", "")

	ss, _ := h.svc.Store.Session(ctx, cs.ID)
	if ss.State != store.StateActive || *ss.AgentHostname != "PC-ANA" {
		t.Fatalf("estado en la base: %+v", ss)
	}

	// Fin por la API.
	if w := h.do("POST", "localhost", "/api/sessions/"+cs.ID+"/end", nil, withCookie(cookie), withOrigin(consoleOrigin)); w.Code != 204 {
		t.Fatalf("fin: %d", w.Code)
	}
	if v := waitFor(agent, "ended", ""); v["reason"] != "operator" {
		t.Fatal(v)
	}
	ss, _ = h.svc.Store.Session(ctx, cs.ID)
	if ss.State != store.StateEnded || *ss.EndReason != "operator" {
		t.Fatalf("fin en la base: %+v", ss)
	}
	evs, _ := h.svc.Store.ListAudit(ctx, cs.ID, 50)
	var types []string
	for i := len(evs) - 1; i >= 0; i-- {
		types = append(types, evs[i].Type)
		if evs[i].Type == "session_ended" {
			if _, ok := evs[i].Meta["duration_s"]; !ok || evs[i].Meta["reason"] != "operator" || evs[i].Meta["hostname"] != "PC-ANA" {
				t.Fatalf("session_ended sin metadatos: %v", evs[i].Meta)
			}
		}
	}
	for _, want := range []string{"agent_connected", "console_connected", "consent_granted", "session_active", "session_ended"} {
		if !strings.Contains(strings.Join(types, ","), want) {
			t.Fatalf("falta %s en %v", want, types)
		}
	}

	// Ya terminada: la consola no puede volver a abrirla.
	if _, resp, err := websocket.Dial(ctx, consoleURL, &websocket.DialOptions{HTTPHeader: http.Header{
		"Cookie": {"__Host-soporte=" + cookie}, "Origin": {consoleOrigin}}}); err == nil || resp.StatusCode != 410 {
		t.Fatal("consola reabrió una sesión terminada")
	}
}

func TestEndPendingSessionViaAPI(t *testing.T) {
	h := newHarness(t)
	id, _ := h.newCode()
	h.clk.Advance(30 * time.Second) // nuevo paso TOTP (anti-replay)
	ck := h.login()
	if w := h.do("POST", "consola.test", "/api/sessions/"+id+"/end", nil, withCookie(ck), withOrigin("https://consola.test")); w.Code != 204 {
		t.Fatalf("fin: %d", w.Code)
	}
	if w := h.do("POST", "consola.test", "/api/sessions/"+id+"/end", nil, withCookie(ck), withOrigin("https://consola.test")); w.Code != 404 {
		t.Fatalf("fin repetido: %d", w.Code)
	}
}
