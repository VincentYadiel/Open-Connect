package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/overlay"
	"soporte/server/internal/presence"
	"soporte/server/internal/store"
	"soporte/server/internal/update"
)

// unattended prepara un servidor real (httptest) con presencia, como en
// TestEndToEndOverWebSocket: host público 127.0.0.1 y consola localhost.
type unattended struct {
	*harness
	ts     *httptest.Server
	port   string
	cookie string
	ctx    context.Context
}

const testConsoleOrigin = "https://localhost"

func newUnattended(t *testing.T) *unattended {
	h := newHarness(t)
	h.cfg.PublicHost, h.cfg.ConsoleHost = "127.0.0.1", "localhost"
	h.svc.Presence = presence.New(presence.DefaultConfig(h.cfg.PublicHost), app.PresenceBackend{S: h.svc}, discard())
	t.Cleanup(h.svc.Presence.Shutdown)
	h.srv = New(h.cfg, discard(), Deps{Service: h.svc, LoginLimits: h.srv.loginLimits})
	h.h = h.srv.Handler()
	ts := httptest.NewServer(h.h)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	u := &unattended{harness: h, ts: ts, port: ts.URL[strings.LastIndex(ts.URL, ":")+1:], ctx: ctx}
	w := h.do("POST", "localhost", "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(testConsoleOrigin))
	if w.Code != 200 {
		t.Fatalf("login %d", w.Code)
	}
	u.cookie = w.Result().Cookies()[0].Value
	return u
}

func (u *unattended) console(method, path string, body any) *httptest.ResponseRecorder {
	u.t.Helper()
	return u.do(method, "localhost", path, body, withCookie(u.cookie), withOrigin(testConsoleOrigin))
}

func (u *unattended) newClient(name string) int64 {
	u.t.Helper()
	w := u.console("POST", "/api/clients", map[string]string{"company": "Acme", "name": name})
	var c store.Client
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &c) != nil {
		u.t.Fatalf("cliente: %d %s", w.Code, w.Body)
	}
	return c.ID
}

// installer descarga el instalador del cliente y devuelve el token de inscripción.
func (u *unattended) installer(clientID int64) string {
	u.t.Helper()
	w := u.console("POST", fmt.Sprintf("/api/clients/%d/installer", clientID), nil)
	if w.Code != 200 {
		u.t.Fatalf("instalador: %d %s", w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "OpenConnect-Instalador.exe") {
		u.t.Fatalf("Content-Disposition: %q", cd)
	}
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil || p.Enroll == "" || p.Ticket != "" || p.Server != "https://127.0.0.1" {
		u.t.Fatalf("overlay del instalador: %+v %v", p, err)
	}
	return p.Enroll
}

type testDevice struct {
	id   string
	priv ed25519.PrivateKey
}

func (u *unattended) enroll(token string) (*testDevice, *httptest.ResponseRecorder) {
	u.t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	w := u.do("POST", "127.0.0.1", "/api/device/enroll", enrollReq{Token: token,
		PublicKey: base64.RawURLEncoding.EncodeToString(pub), Hostname: "PC-CAJA", Username: "CAJA\\maria", Version: "0.3.0"})
	var out struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return &testDevice{id: out.DeviceID, priv: priv}, w
}

// dialDevice abre el WebSocket de presencia y responde el desafío con sign.
func (u *unattended) dialDevice(id string, sign func(nonce string) []byte) (*websocket.Conn, error) {
	c, _, err := websocket.Dial(u.ctx, "ws://127.0.0.1:"+u.port+"/ws/device", nil)
	if err != nil {
		return nil, err
	}
	_, b, err := c.Read(u.ctx)
	if err != nil {
		return nil, err
	}
	var ch struct{ Type, Nonce string }
	if json.Unmarshal(b, &ch) != nil || ch.Type != "challenge" || ch.Nonce == "" {
		return nil, fmt.Errorf("desafío inesperado: %s", b)
	}
	auth, _ := json.Marshal(map[string]string{"type": "auth", "device_id": id,
		"sig": base64.RawURLEncoding.EncodeToString(sign(ch.Nonce)), "user": "CAJA\\maria", "version": "0.3.0"})
	if err := c.Write(u.ctx, websocket.MessageText, auth); err != nil {
		return nil, err
	}
	_, b, err = c.Read(u.ctx)
	if err != nil {
		return nil, err
	}
	if string(b) != `{"type":"ok"}` {
		return nil, fmt.Errorf("respuesta inesperada: %s", b)
	}
	// Enseguida llega la marca vigente.
	_, b, err = c.Read(u.ctx)
	if err != nil {
		return nil, err
	}
	var br struct{ Type, Name string }
	if json.Unmarshal(b, &br) != nil || br.Type != "brand" || br.Name == "" {
		return nil, fmt.Errorf("se esperaba la marca: %s", b)
	}
	return c, nil
}

func (d *testDevice) sign(host string) func(string) []byte {
	return func(nonce string) []byte { return ed25519.Sign(d.priv, presence.AuthMessage(host, nonce)) }
}

func (u *unattended) devices() []app.DeviceView {
	u.t.Helper()
	w := u.console("GET", "/api/devices", nil)
	var list []app.DeviceView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		u.t.Fatalf("equipos: %d %s", w.Code, w.Body)
	}
	return list
}

func (u *unattended) waitOnline(id string, want bool) {
	u.t.Helper()
	for i := 0; i < 200; i++ {
		if u.svc.Presence.Online(id) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	u.t.Fatalf("el equipo no quedó online=%v", want)
}

func readJSONMsg(ctx context.Context, t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	for {
		mt, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("leyendo: %v", err)
		}
		if mt != websocket.MessageText {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// Flujo completo del acceso desatendido: instalador → inscripción → presencia →
// conectar → proceso auxiliar por /ws/agent → consola → revocación.
func TestUnattendedEndToEnd(t *testing.T) {
	u := newUnattended(t)
	ctx := u.ctx
	clientID := u.newClient("Caja 1")

	// El instalador exige sesión de operador y Origin.
	if w := u.do("POST", "localhost", fmt.Sprintf("/api/clients/%d/installer", clientID), nil, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("instalador sin Origin: %d", w.Code)
	}
	if w := u.do("POST", "localhost", fmt.Sprintf("/api/clients/%d/installer", clientID), nil, withOrigin(testConsoleOrigin)); w.Code != 401 {
		t.Fatalf("instalador sin sesión: %d", w.Code)
	}
	u.withAgentExe()
	if w := u.console("POST", "/api/clients/999999/installer", nil); w.Code != 404 {
		t.Fatalf("instalador de cliente inexistente: %d", w.Code)
	}
	token := u.installer(clientID)

	// Inscripción: datos inválidos no gastan el token; después, un solo uso.
	if w := u.do("POST", "127.0.0.1", "/api/device/enroll", enrollReq{Token: token, PublicKey: "corta", Hostname: "PC-CAJA"}); w.Code != 400 {
		t.Fatalf("clave inválida: %d", w.Code)
	}
	dev, w := u.enroll(token)
	if w.Code != 201 || dev.id == "" {
		t.Fatalf("inscripción: %d %s", w.Code, w.Body)
	}
	if _, w := u.enroll(token); w.Code != 401 {
		t.Fatalf("token reutilizado: %d", w.Code)
	}
	if w := u.do("POST", "localhost", "/api/device/enroll", enrollReq{Token: token}); w.Code != 404 {
		t.Fatalf("inscripción por el host de la consola: %d", w.Code)
	}

	list := u.devices()
	if len(list) != 1 || list[0].ID != dev.id || list[0].Online || list[0].ClientID != clientID ||
		list[0].Hostname != "PC-CAJA" || list[0].ClientName != "Caja 1" {
		t.Fatalf("lista de equipos: %+v", list)
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/connect", nil); w.Code != 409 {
		t.Fatalf("conectar sin presencia: %d", w.Code)
	}

	// Presencia: firma de otra clave, de otro host o de otro equipo → rechazada.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := u.dialDevice(dev.id, func(n string) []byte { return ed25519.Sign(other, presence.AuthMessage("127.0.0.1", n)) }); err == nil {
		t.Fatal("firma de otra clave aceptada")
	}
	if _, err := u.dialDevice(dev.id, dev.sign("otro.host")); err == nil {
		t.Fatal("firma para otro host aceptada")
	}
	if _, err := u.dialDevice("00000000-0000-0000-0000-000000000000", dev.sign("127.0.0.1")); err == nil {
		t.Fatal("equipo inexistente aceptado")
	}
	devConn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn.CloseNow()
	u.waitOnline(dev.id, true)
	if l := u.devices(); !l[0].Online || l[0].WinUser == nil || *l[0].WinUser != "CAJA\\maria" {
		t.Fatalf("equipo en línea: %+v", l[0])
	}

	// Una segunda conexión del mismo equipo reemplaza a la primera.
	devConn2, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn2.CloseNow()
	if _, _, err := devConn.Read(ctx); err == nil {
		t.Fatal("la conexión vieja siguió abierta")
	}
	devConn = devConn2

	// Conectar: el servicio recibe la orden con un token WS de un solo uso.
	w = u.console("POST", "/api/devices/"+dev.id+"/connect", nil)
	var ss store.SupportSession
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ss) != nil || ss.DeviceID == nil || *ss.DeviceID != dev.id {
		t.Fatalf("conectar: %d %s", w.Code, w.Body)
	}
	cmd := readJSONMsg(ctx, t, devConn)
	if cmd["type"] != "connect" || cmd["session_id"] != ss.ID || cmd["ws_url"] != "wss://127.0.0.1/ws/agent" || cmd["operator"] == "" {
		t.Fatalf("orden conectar: %v", cmd)
	}
	wsTok, _ := cmd["ws_token"].(string)

	// El proceso auxiliar se conecta como cualquier agente; el consentimiento ya se dio al instalar.
	agent, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+u.port+"/ws/agent",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + wsTok}}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.CloseNow()
	if v := readJSONMsg(ctx, t, agent); v["state"] != "agent_connected" {
		t.Fatalf("agente: %v", v)
	}
	_ = agent.Write(ctx, websocket.MessageText, []byte(`{"type":"consent","granted":true}`))
	console, _, err := websocket.Dial(ctx, "ws://localhost:"+u.port+"/ws/console/"+ss.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"__Host-soporte=" + u.cookie}, "Origin": {testConsoleOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer console.CloseNow()
	for {
		if v := readJSONMsg(ctx, t, console); v["state"] == "active" {
			break
		}
	}

	// Volver a "Conectar" con la sesión en curso la retoma.
	// (Antes: un connect_failed de otra sesión o de una sesión ya conectada no hace nada.)
	_ = devConn.Write(ctx, websocket.MessageText, []byte(`{"type":"connect_failed","session_id":"`+ss.ID+`","reason":"no_user"}`))
	w = u.console("POST", "/api/devices/"+dev.id+"/connect", nil)
	var again store.SupportSession
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &again) != nil || again.ID != ss.ID {
		t.Fatalf("retomar: %d %s", w.Code, w.Body)
	}
	if l := u.devices(); l[0].LiveSessionID == nil || *l[0].LiveSessionID != ss.ID {
		t.Fatalf("sesión en curso: %+v", l[0])
	}

	// Revocar: corta la presencia y la sesión; la clave deja de valer.
	if w := u.console("POST", "/api/devices/"+dev.id+"/revoke", nil); w.Code != 204 {
		t.Fatalf("revocar: %d %s", w.Code, w.Body)
	}
	for {
		if v := readJSONMsg(ctx, t, agent); v["type"] == "ended" {
			break
		}
	}
	if _, _, err := devConn.Read(ctx); err == nil {
		t.Fatal("la presencia siguió abierta tras revocar")
	}
	u.waitOnline(dev.id, false)
	if _, err := u.dialDevice(dev.id, dev.sign("127.0.0.1")); err == nil {
		t.Fatal("equipo revocado aceptado")
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/connect", nil); w.Code != 410 {
		t.Fatalf("conectar a un revocado: %d", w.Code)
	}
	if l := u.devices(); l[0].RevokedAt == nil || l[0].Online {
		t.Fatalf("revocado: %+v", l[0])
	}

	// Auditoría: inscripción, conexión y consentimiento "al instalar".
	got := map[string]map[string]any{}
	evs, _ := u.svc.Store.ListAudit(ctx, "", 200)
	for _, e := range evs {
		if _, seen := got[e.Type]; !seen {
			got[e.Type] = e.Meta
		}
	}
	for _, want := range []string{"installer_created", "device_enrolled", "device_online", "device_connect",
		"consent_granted", "device_auth_failed", "device_revoked", "session_ended"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("falta %s en la auditoría", want)
		}
	}
	if got["consent_granted"]["via"] != "install" {
		t.Fatalf("consentimiento: %v", got["consent_granted"])
	}
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), token) || strings.Contains(string(b), wsTok) {
		t.Fatal("la auditoría contiene un token")
	}
}

// Si nadie inició sesión en Windows, el equipo avisa y la sesión termina enseguida,
// también para el visor que ya estaba esperando.
func TestUnattendedConnectFailed(t *testing.T) {
	u := newUnattended(t)
	ctx := u.ctx
	u.withAgentExe()
	dev, w := u.enroll(u.installer(u.newClient("Caja 3")))
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	devConn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn.CloseNow()
	u.waitOnline(dev.id, true)
	w = u.console("POST", "/api/devices/"+dev.id+"/connect", nil)
	var ss store.SupportSession
	_ = json.Unmarshal(w.Body.Bytes(), &ss)
	if cmd := readJSONMsg(ctx, t, devConn); cmd["type"] != "connect" {
		t.Fatal(cmd)
	}
	console, _, err := websocket.Dial(ctx, "ws://localhost:"+u.port+"/ws/console/"+ss.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"__Host-soporte=" + u.cookie}, "Origin": {testConsoleOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer console.CloseNow()
	_ = devConn.Write(ctx, websocket.MessageText, []byte(`{"type":"connect_failed","session_id":"`+ss.ID+`","reason":"no_user"}`))
	for {
		if v := readJSONMsg(ctx, t, console); v["type"] == "ended" {
			if v["reason"] != "device_no_user" {
				t.Fatal(v)
			}
			break
		}
	}
	// Motivo desconocido: el servidor corta la presencia.
	_ = devConn.Write(ctx, websocket.MessageText, []byte(`{"type":"connect_failed","session_id":"`+ss.ID+`","reason":"x"}`))
	if _, _, err := devConn.Read(ctx); err == nil {
		t.Fatal("motivo inválido aceptado")
	}
	got, _ := u.svc.Store.Session(ctx, ss.ID)
	if got.State != store.StateEnded || *got.EndReason != "device_no_user" {
		t.Fatalf("%+v", got)
	}
}

func TestEnrollmentExpires(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	token := u.installer(u.newClient("Caja 2"))
	u.clk.Advance(24*time.Hour + time.Second)
	if _, w := u.enroll(token); w.Code != 401 {
		t.Fatalf("token vencido: %d", w.Code)
	}
}

func TestEnrollRateLimited(t *testing.T) {
	u := newUnattended(t)
	for i := 0; i < 5; i++ {
		if _, w := u.enroll(strings.Repeat("A", 43)); w.Code != 401 {
			t.Fatalf("intento %d: %d", i, w.Code)
		}
	}
	if _, w := u.enroll(strings.Repeat("A", 43)); w.Code != 429 {
		t.Fatalf("sin límite: %d", w.Code)
	}
}

// activeDeviceSession inscribe un equipo, lo pone en línea y abre una sesión de
// control activa (auxiliar + visor). Devuelve la presencia, el auxiliar y el visor.
func (u *unattended) activeDeviceSession(name string) (dev *testDevice, ssID string, devConn, agent, console *websocket.Conn) {
	u.t.Helper()
	t, ctx := u.t, u.ctx
	u.withAgentExe()
	dev, w := u.enroll(u.installer(u.newClient(name)))
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	devConn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devConn.CloseNow() })
	u.waitOnline(dev.id, true)
	w = u.console("POST", "/api/devices/"+dev.id+"/connect", nil)
	var ss store.SupportSession
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ss) != nil {
		t.Fatalf("conectar: %d %s", w.Code, w.Body)
	}
	cmd := readJSONMsg(ctx, t, devConn)
	wsTok, _ := cmd["ws_token"].(string)
	agent, _, err = websocket.Dial(ctx, "ws://127.0.0.1:"+u.port+"/ws/agent",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + wsTok}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.CloseNow() })
	readJSONMsg(ctx, t, agent)
	_ = agent.Write(ctx, websocket.MessageText, []byte(`{"type":"consent","granted":true}`))
	console, _, err = websocket.Dial(ctx, "ws://localhost:"+u.port+"/ws/console/"+ss.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"__Host-soporte=" + u.cookie}, "Origin": {testConsoleOrigin}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { console.CloseNow() })
	for {
		if v := readJSONMsg(ctx, t, console); v["state"] == "active" {
			break
		}
	}
	return dev, ss.ID, devConn, agent, console
}

func waitEnded(ctx context.Context, t *testing.T, c *websocket.Conn, reason string) {
	t.Helper()
	for {
		if v := readJSONMsg(ctx, t, c); v["type"] == "ended" {
			if v["reason"] != reason {
				t.Fatalf("motivo: %v", v)
			}
			return
		}
	}
}

// Si el servicio del equipo se desconecta (detenido o desinstalado sin avisar), la
// sesión en curso termina y "Conectar" no la retoma aunque el auxiliar siga vivo.
func TestUnattendedOfflineEndsSession(t *testing.T) {
	u := newUnattended(t)
	dev, ssID, devConn, agent, console := u.activeDeviceSession("Caja 4")
	devConn.CloseNow()
	waitEnded(u.ctx, t, agent, "device_offline")
	waitEnded(u.ctx, t, console, "device_offline")
	u.waitOnline(dev.id, false)
	if w := u.console("POST", "/api/devices/"+dev.id+"/connect", nil); w.Code != 409 {
		t.Fatalf("conectar sin presencia: %d %s", w.Code, w.Body)
	}
	got, _ := u.svc.Store.Session(u.ctx, ssID)
	if got.State != store.StateEnded || *got.EndReason != "device_offline" {
		t.Fatalf("%+v", got)
	}
}

// Ctrl+Alt+Supr: solo en sesiones de equipos instalados y en curso; llega al servicio.
func TestUnattendedSAS(t *testing.T) {
	u := newUnattended(t)
	_, ssID, devConn, _, _ := u.activeDeviceSession("Caja 6")
	if w := u.do("POST", "localhost", "/api/sessions/"+ssID+"/sas", nil, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := u.console("POST", "/api/sessions/"+ssID+"/sas", nil); w.Code != 204 {
		t.Fatalf("sas: %d %s", w.Code, w.Body)
	}
	if v := readJSONMsg(u.ctx, t, devConn); v["type"] != "sas" {
		t.Fatalf("orden: %v", v)
	}
	if w := u.console("POST", "/api/sessions/00000000-0000-0000-0000-000000000000/sas", nil); w.Code != 404 {
		t.Fatalf("sesión inexistente: %d", w.Code)
	}
	w := u.console("POST", "/api/sessions", nil)
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	if w := u.console("POST", "/api/sessions/"+cs.ID+"/sas", nil); w.Code != 400 {
		t.Fatalf("sesión con código: %d", w.Code)
	}
	if w := u.console("POST", "/api/sessions/"+ssID+"/end", nil); w.Code != 204 {
		t.Fatalf("fin: %d", w.Code)
	}
	if w := u.console("POST", "/api/sessions/"+ssID+"/sas", nil); w.Code != 409 {
		t.Fatalf("sesión terminada: %d", w.Code)
	}
}

// El desinstalador avisa por la presencia: el equipo queda revocado y la sesión cortada.
func TestUnattendedUninstallRevokes(t *testing.T) {
	u := newUnattended(t)
	dev, _, devConn, agent, console := u.activeDeviceSession("Caja 5")
	if err := devConn.Write(u.ctx, websocket.MessageText, []byte(`{"type":"uninstall"}`)); err != nil {
		t.Fatal(err)
	}
	waitEnded(u.ctx, t, agent, "device_uninstalled")
	waitEnded(u.ctx, t, console, "device_uninstalled")
	if _, _, err := devConn.Read(u.ctx); err == nil {
		t.Fatal("la presencia siguió abierta tras desinstalar")
	}
	u.waitOnline(dev.id, false)
	if _, err := u.dialDevice(dev.id, dev.sign("127.0.0.1")); err == nil {
		t.Fatal("equipo desinstalado aceptado")
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/connect", nil); w.Code != 410 {
		t.Fatalf("conectar a un desinstalado: %d", w.Code)
	}
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 200)
	found := false
	for _, e := range evs {
		found = found || e.Type == "device_uninstalled"
	}
	if !found {
		t.Fatal("falta device_uninstalled en la auditoría")
	}
}

// companyInstaller descarga el instalador de una empresa y devuelve el token.
func (u *unattended) companyInstaller(company string) string {
	u.t.Helper()
	w := u.console("POST", "/api/installer", map[string]string{"company": company})
	if w.Code != 200 {
		u.t.Fatalf("instalador de empresa: %d %s", w.Code, w.Body)
	}
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil || p.Enroll == "" {
		u.t.Fatalf("overlay: %+v %v", p, err)
	}
	return p.Enroll
}

// Instalador por empresa: el equipo aparece como una PC con su nombre de Windows;
// reinstalar en la misma PC reemplaza la inscripción anterior.
func TestCompanyInstallerUsesHostname(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	if w := u.console("POST", "/api/installer", map[string]string{"company": "a\nb"}); w.Code != 400 {
		t.Fatalf("empresa inválida: %d", w.Code)
	}
	first, w := u.enroll(u.companyInstaller("Óptica Sur"))
	if w.Code != 201 {
		t.Fatalf("inscripción: %d %s", w.Code, w.Body)
	}
	list := u.devices()
	if len(list) != 1 || list[0].ClientName != "PC-CAJA" || list[0].ClientCompany == nil || *list[0].ClientCompany != "Óptica Sur" {
		t.Fatalf("equipo: %+v", list)
	}
	pcID := list[0].ClientID

	// Las notas se editan en la PC.
	if w := u.console("PUT", fmt.Sprintf("/api/clients/%d", pcID),
		map[string]string{"company": "Óptica Sur", "name": "PC-CAJA", "notes": "Caja de la entrada"}); w.Code != 200 {
		t.Fatalf("notas: %d %s", w.Code, w.Body)
	}

	// Reinstalación (mismo hostname, misma empresa): misma PC, la inscripción vieja queda revocada.
	second, w := u.enroll(u.companyInstaller("óptica sur"))
	if w.Code != 201 {
		t.Fatalf("reinstalación: %d %s", w.Code, w.Body)
	}
	byID := map[string]app.DeviceView{}
	for _, d := range u.devices() {
		byID[d.ID] = d
	}
	if byID[first.id].RevokedAt == nil || byID[second.id].RevokedAt != nil || byID[second.id].ClientID != pcID {
		t.Fatalf("reinstalación: %+v", byID)
	}
	c, _ := u.svc.Store.Client(u.ctx, pcID)
	if c.Notes == nil || *c.Notes != "Caja de la entrada" {
		t.Fatalf("se perdieron las notas: %+v", c)
	}

	// Sin empresa también vale.
	if _, w := u.enroll(u.companyInstaller("")); w.Code != 201 {
		t.Fatalf("sin empresa: %d %s", w.Code, w.Body)
	}
}

// Si la sesión del código es para una PC ya creada, el equipo queda en esa PC (no se
// crea otra con el hostname).
func TestCodeProgramKeepsChosenPC(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	pc := u.newClient("Recepción")
	w := u.console("POST", "/api/sessions", map[string]any{"client_id": pc})
	var cs createdSession
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &cs) != nil {
		t.Fatalf("sesión: %d %s", w.Code, w.Body)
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
	if len(l) != 1 || l[0].ClientID != pc || l[0].ClientName != "Recepción" || l[0].Hostname != "PC-CAJA" {
		t.Fatalf("equipo: %+v", l)
	}
	clients, _ := u.svc.Store.ListClients(u.ctx)
	if len(clients) != 1 {
		t.Fatalf("se creó otra PC: %+v", clients)
	}
}

// El programa del código se instala: la sesión del código la atiende el servicio
// (como SYSTEM) en cuanto queda en línea, no el programa del usuario.
func TestCodeProgramHandsOffToService(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	w := u.console("POST", "/api/sessions", nil)
	var cs createdSession
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &cs) != nil {
		t.Fatalf("sesión: %d %s", w.Code, w.Body)
	}
	w = u.do("POST", "127.0.0.1", "/api/public/redeem", map[string]string{"code": cs.Code})
	p, err := overlay.Parse(w.Body.Bytes())
	if w.Code != 200 || err != nil || p.Ticket == "" || p.Enroll == "" {
		t.Fatalf("canje: %d %v", w.Code, err)
	}
	dev, w := u.enroll(p.Enroll)
	if w.Code != 201 {
		t.Fatalf("inscripción: %d %s", w.Code, w.Body)
	}
	devConn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn.CloseNow()
	cmd := readJSONMsg(u.ctx, t, devConn)
	if cmd["type"] != "connect" || cmd["session_id"] != cs.ID {
		t.Fatalf("orden: %v", cmd)
	}
	// Sin PC elegida, la PC se crea con el nombre de Windows.
	if l := u.devices(); len(l) != 1 || l[0].ClientName != "PC-CAJA" {
		t.Fatalf("PC del equipo: %+v", l)
	}
	// El ticket ya no sirve: la sesión es del servicio.
	if w := u.do("POST", "127.0.0.1", "/api/agent/handshake", handshakeReq{Ticket: p.Ticket, Hostname: "PC-CAJA", Username: "maria"}); w.Code != 401 {
		t.Fatalf("ticket después de entregar: %d", w.Code)
	}
	wsTok, _ := cmd["ws_token"].(string)
	agent, _, err := websocket.Dial(u.ctx, "ws://127.0.0.1:"+u.port+"/ws/agent",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + wsTok}}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.CloseNow()
	if v := readJSONMsg(u.ctx, t, agent); v["state"] != "agent_connected" {
		t.Fatalf("auxiliar: %v", v)
	}
	// Una reconexión del servicio no vuelve a entregar nada.
	devConn2, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn2.CloseNow()
	rctx, cancel := context.WithTimeout(u.ctx, 300*time.Millisecond)
	defer cancel()
	if _, b, err := devConn2.Read(rctx); err == nil {
		t.Fatalf("orden repetida: %s", b)
	}
}

// Actualización: orden firmada por la presencia y descarga de un solo uso.
func TestUnattendedUpdate(t *testing.T) {
	u := newUnattended(t)
	exe := u.withAgentExe()
	dev, w := u.enroll(u.companyInstaller("Acme"))
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	devConn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer devConn.CloseNow()
	u.waitOnline(dev.id, true)

	// Sin versión publicada no hay nada que mandar.
	if w := u.console("GET", "/api/agent/latest", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "null") {
		t.Fatalf("sin manifiesto: %d", w.Code)
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/update", nil); w.Code != 503 {
		t.Fatalf("actualizar sin manifiesto: %d", w.Code)
	}
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	m, err := update.Sign(seed, exe, "0.9.0")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(u.cfg.AgentExePath+".json", b, 0o644); err != nil {
		t.Fatal(err)
	}
	if w := u.console("GET", "/api/agent/latest", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"0.9.0"`) {
		t.Fatalf("última versión: %d %s", w.Code, w.Body)
	}
	if w := u.do("POST", "localhost", "/api/devices/"+dev.id+"/update", nil, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/update", nil); w.Code != 202 {
		t.Fatalf("actualizar: %d %s", w.Code, w.Body)
	}
	// Una segunda orden mientras la primera está en curso se rechaza.
	if w := u.console("POST", "/api/devices/"+dev.id+"/update", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "actualizando") {
		t.Fatalf("segunda orden: %d %s", w.Code, w.Body)
	}
	if l := u.devices(); len(l) != 1 || !l[0].Updating {
		t.Fatalf("en curso: %+v", l)
	}
	// Si el equipo avisa que falló, se puede volver a pedir.
	_ = readJSONMsg(u.ctx, t, devConn)
	_ = devConn.Write(u.ctx, websocket.MessageText, []byte(`{"type":"update_failed","reason":"download"}`))
	for i := 0; u.svc.UpdatePending(dev.id); i++ {
		if i > 200 {
			t.Fatal("el aviso de falla no liberó la actualización")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/update", nil); w.Code != 202 {
		t.Fatalf("reintento: %d %s", w.Code, w.Body)
	}
	cmd := readJSONMsg(u.ctx, t, devConn)
	if cmd["type"] != "update" || cmd["version"] != "0.9.0" || cmd["sig"] != m.Sig ||
		cmd["url"] != "https://127.0.0.1/api/device/agent" {
		t.Fatalf("orden: %v", cmd)
	}
	tok, _ := cmd["token"].(string)

	get := func(host, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://"+host+"/api/device/agent", nil)
		req.Host = host
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		u.h.ServeHTTP(rec, req)
		return rec
	}
	if w := get("127.0.0.1", ""); w.Code != 401 {
		t.Fatalf("sin permiso: %d", w.Code)
	}
	if w := get("localhost", "Bearer "+tok); w.Code != 404 {
		t.Fatalf("por la consola: %d", w.Code)
	}
	if w := get("127.0.0.1", "Bearer "+tok); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), exe) {
		t.Fatalf("descarga: %d", w.Code)
	}
	if w := get("127.0.0.1", "Bearer "+tok); w.Code != 401 {
		t.Fatalf("permiso reutilizado: %d", w.Code)
	}
	// Ya actualizado: el equipo reporta la versión nueva.
	_ = devConn.Write(u.ctx, websocket.MessageText, []byte(`{"type":"status","user":"CAJA\\maria","version":"0.9.0"}`))
	for i := 0; ; i++ {
		d, _ := u.svc.Store.Device(u.ctx, dev.id)
		if d.AgentVersion != nil && *d.AgentVersion == "0.9.0" {
			break
		}
		if i > 200 {
			t.Fatal("no se anotó la versión")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if l := u.devices(); l[0].Updating {
		t.Fatal("sigue en curso tras reportar la versión nueva")
	}
	if w := u.console("POST", "/api/devices/"+dev.id+"/update", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "última versión") {
		t.Fatalf("ya actualizado: %d %s", w.Code, w.Body)
	}
}

// Los fallos de autenticación de equipos (una PC vieja o revocada que reintenta) no
// bloquean la IP: ni a los clientes que canjean códigos ni a las demás PCs.
func TestDeviceAuthFailuresDoNotBlockIP(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	for i := 0; i < 10; i++ {
		if _, err := u.dialDevice("00000000-0000-0000-0000-000000000000", func(n string) []byte {
			return ed25519.Sign(other, presence.AuthMessage("127.0.0.1", n))
		}); err == nil {
			t.Fatal("equipo inexistente aceptado")
		}
	}
	dev, w := u.enroll(u.companyInstaller("Acme"))
	if w.Code != 201 {
		t.Fatalf("inscripción tras fallos de equipos: %d", w.Code)
	}
	if _, err := u.dialDevice(dev.id, dev.sign("127.0.0.1")); err != nil {
		t.Fatalf("otra PC de la misma IP: %v", err)
	}
	n := 0
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 200)
	for _, e := range evs {
		if e.Type == "device_auth_failed" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("auditoría de fallos: %d eventos, se esperaba 1", n)
	}
}
