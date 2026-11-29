package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/presence"
	"soporte/server/internal/store"
	"soporte/server/internal/update"
)

// Acceso desatendido de punta a punta con el agente Rust real (Linux, plataforma
// simulada): instalador → servicio (presencia) → Conectar → proceso auxiliar →
// video en la consola → fin. Igual que TestRustAgentEndToEnd, necesita HQ_AGENT_BIN.
func TestRustAgentUnattended(t *testing.T) {
	bin := os.Getenv("HQ_AGENT_BIN")
	if bin == "" {
		if os.Getenv("REQUIRE_AGENT") == "1" {
			t.Fatal("falta HQ_AGENT_BIN")
		}
		t.Skip("define HQ_AGENT_BIN con el agente compilado (ver rustagent_test.go)")
	}

	h := newHarness(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	h.cfg.Scheme = "http"
	h.cfg.PublicHost = fmt.Sprintf("127.0.0.1:%d", port)
	h.cfg.ConsoleHost = fmt.Sprintf("localhost:%d", port)
	h.svc.Presence = presence.New(presence.DefaultConfig(h.cfg.PublicHost), app.PresenceBackend{S: h.svc}, discard())
	t.Cleanup(h.svc.Presence.Shutdown)
	h.srv = New(h.cfg, discard(), Deps{Service: h.svc, LoginLimits: h.srv.loginLimits})
	h.h = h.srv.Handler()
	ts := httptest.NewUnstartedServer(h.h)
	ts.Listener = ln
	ts.Start()
	defer ts.Close()
	origin := "http://" + h.cfg.ConsoleHost
	cookie := func(v string) reqOpt {
		return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "soporte", Value: v}) }
	}

	w := h.do("POST", h.cfg.ConsoleHost, "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(origin))
	if w.Code != 200 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	ck := w.Result().Cookies()[0].Value
	console := func(method, path string, body any) *httptest.ResponseRecorder {
		return h.do(method, h.cfg.ConsoleHost, path, body, cookie(ck), withOrigin(origin))
	}
	w = console("POST", "/api/clients", map[string]string{"company": "Acme", "name": "Recepción"})
	var c store.Client
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	h.withAgentExe()
	w = console("POST", fmt.Sprintf("/api/clients/%d/installer", c.ID), nil)
	if w.Code != 200 {
		t.Fatalf("instalador %d %s", w.Code, w.Body)
	}
	work := t.TempDir()
	installer := filepath.Join(work, "OpenConnect-Instalador.exe")
	if err := os.WriteFile(installer, w.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(work, "data")
	env := append(os.Environ(), "HQ_DATA_DIR="+data, "HOME="+work)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Instalador: inscribe el equipo y guarda clave y configuración.
	inst := exec.CommandContext(ctx, bin, installer)
	inst.Env = env
	if out, err := inst.CombinedOutput(); err != nil {
		t.Fatalf("instalador: %v\n%s", err, out)
	}
	for _, f := range []string{"device.json", "device.key"} {
		st, err := os.Stat(filepath.Join(data, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, st, err)
		}
	}
	// El mismo instalador no sirve dos veces.
	inst = exec.CommandContext(ctx, bin, installer)
	inst.Env = append(os.Environ(), "HQ_DATA_DIR="+filepath.Join(work, "otro"))
	if err := inst.Run(); err == nil {
		t.Fatal("el instalador se usó dos veces")
	}

	var devs []app.DeviceView
	w = console("GET", "/api/devices", nil)
	_ = json.Unmarshal(w.Body.Bytes(), &devs)
	if len(devs) != 1 || devs[0].ClientID != c.ID || devs[0].Hostname != "RUST-FAKE" {
		t.Fatalf("equipos: %s", w.Body)
	}
	dev := devs[0]

	// 2. Servicio: se conecta y queda en línea.
	// Clave de firma de prueba: el agente de depuración acepta HQ_UPDATE_PUBKEY.
	updSeed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(updSeed)
	updPub := ed25519.NewKeyFromSeed(updSeed).Public().(ed25519.PublicKey)
	svc := exec.CommandContext(ctx, bin, "--service")
	svc.Env = append(env, "HQ_UPDATE_PUBKEY="+hex.EncodeToString(updPub))
	var svcLog bytes.Buffer
	svc.Stderr = &svcLog
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = svc.Process.Kill()
		_ = svc.Wait()
		if t.Failed() {
			t.Logf("log del servicio y del auxiliar:\n%s", svcLog.String())
		}
	}()
	for i := 0; !h.svc.Presence.Online(dev.ID); i++ {
		if i > 200 {
			t.Fatal("el servicio no se conectó")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 3. Conectar: el servicio lanza el auxiliar, que se une sin ventana de permiso.
	w = console("POST", "/api/devices/"+dev.ID+"/connect", nil)
	var ss store.SupportSession
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ss) != nil {
		t.Fatalf("conectar %d %s", w.Code, w.Body)
	}
	cw, _, err := websocket.Dial(ctx, "ws://"+h.cfg.ConsoleHost+"/ws/console/"+ss.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"soporte=" + ck}, "Origin": {origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cw.CloseNow()
	cw.SetReadLimit(8 << 20)
	active, video := false, false
	for !active || !video {
		mt, b, err := cw.Read(ctx)
		if err != nil {
			t.Fatalf("esperando video: %v", err)
		}
		if mt == websocket.MessageBinary && len(b) > 3 && b[0] == 0x01 && b[1] == 0xff && b[2] == 0xd8 {
			video = true
			continue
		}
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		if v["type"] == "state" && v["state"] == "active" {
			active = true
		}
		if v["type"] == "ended" {
			t.Fatalf("terminó: %v", v)
		}
	}

	// 4. Fin por la API; el servicio sigue en línea para la próxima vez.
	if w := console("POST", "/api/sessions/"+ss.ID+"/end", nil); w.Code != 204 {
		t.Fatalf("fin %d", w.Code)
	}
	time.Sleep(200 * time.Millisecond)
	if !h.svc.Presence.Online(dev.ID) {
		t.Fatal("el servicio se desconectó al terminar la sesión")
	}
	evs, _ := h.svc.Store.ListAudit(ctx, ss.ID, 50)
	found := false
	for _, e := range evs {
		if e.Type == "consent_granted" && e.Meta["via"] == "install" {
			found = true
		}
	}
	if !found {
		t.Fatalf("sin consentimiento al instalar en la auditoría: %+v", evs)
	}

	// 4b. Actualizar desde la consola. Primero una firma de otra clave: el agente la
	// rechaza y avisa (se puede volver a pedir); después la buena se instala.
	exeBytes, _ := os.ReadFile(h.cfg.AgentExePath)
	publish := func(seed []byte, version string) {
		t.Helper()
		m, err := update.Sign(seed, exeBytes, version)
		if err != nil {
			t.Fatal(err)
		}
		mb, _ := json.Marshal(m)
		if err := os.WriteFile(h.cfg.AgentExePath+".json", mb, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	publish(otherPriv.Seed(), "9.9.10")
	if w := console("POST", "/api/devices/"+dev.ID+"/update", nil); w.Code != 202 {
		t.Fatalf("actualizar (firma ajena) %d %s", w.Code, w.Body)
	}
	for i := 0; h.svc.UpdatePending(dev.ID); i++ {
		if i > 400 {
			t.Fatalf("la firma ajena no se rechazó:\n%s", svcLog.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(data, "OpenConnect.updated")); err == nil {
		t.Fatal("se instaló un binario con firma ajena")
	}
	publish(updSeed, "9.9.9")
	if w := console("POST", "/api/devices/"+dev.ID+"/update", nil); w.Code != 202 {
		t.Fatalf("actualizar %d %s", w.Code, w.Body)
	}
	if w := console("POST", "/api/devices/"+dev.ID+"/update", nil); w.Code != 409 {
		t.Fatalf("segunda orden en curso: %d", w.Code)
	}
	for i := 0; ; i++ {
		got, err := os.ReadFile(filepath.Join(data, "OpenConnect.updated"))
		if err == nil && bytes.Equal(got, exeBytes) {
			break
		}
		if i > 400 {
			t.Fatalf("no se instaló la actualización:\n%s", svcLog.String())
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 5. Desinstalar con una sesión abierta: el desinstalador avisa al servidor, que
	// revoca el equipo y corta la sesión; la clave se borra y el servicio no vuelve.
	w = console("POST", "/api/devices/"+dev.ID+"/connect", nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ss) != nil {
		t.Fatalf("conectar %d %s", w.Code, w.Body)
	}
	cw2, _, err := websocket.Dial(ctx, "ws://"+h.cfg.ConsoleHost+"/ws/console/"+ss.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"soporte=" + ck}, "Origin": {origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cw2.CloseNow()
	cw2.SetReadLimit(8 << 20)
	for active = false; !active; {
		_, b, err := cw2.Read(ctx)
		if err != nil {
			t.Fatalf("esperando la segunda sesión: %v", err)
		}
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		active = v["type"] == "state" && v["state"] == "active"
	}
	un := exec.CommandContext(ctx, bin, "--uninstall")
	un.Env = env
	if out, err := un.CombinedOutput(); err != nil {
		t.Fatalf("desinstalar: %v\n%s", err, out)
	}
	for {
		_, b, err := cw2.Read(ctx)
		if err != nil {
			t.Fatalf("esperando el fin: %v", err)
		}
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		if v["type"] == "ended" {
			if v["reason"] != "device_uninstalled" {
				t.Fatalf("motivo: %v", v)
			}
			break
		}
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("la carpeta de datos sigue ahí: %v", err)
	}
	if d, _ := h.svc.Store.Device(ctx, dev.ID); d.RevokedAt == nil {
		t.Fatal("el equipo desinstalado no quedó revocado")
	}
	time.Sleep(3 * time.Second) // el servicio reintenta a los 2 s y debe ser rechazado
	if h.svc.Presence.Online(dev.ID) {
		t.Fatal("un equipo desinstalado volvió a entrar")
	}
}
