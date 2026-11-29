package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/presence"
	"soporte/server/internal/store"
)

// Mudanza de dominio con el agente real: instalado con el nombre viejo (localhost),
// el servidor pasa a 127.0.0.1 con localhost como alias; el agente vuelve por el
// nombre viejo, recibe «move», prueba el nuevo, lo guarda y queda conectado por él.
// Necesita HQ_AGENT_BIN (ver agent/e2e.sh).
func TestRustAgentMove(t *testing.T) {
	bin := os.Getenv("HQ_AGENT_BIN")
	if bin == "" {
		if os.Getenv("REQUIRE_AGENT") == "1" {
			t.Fatal("falta HQ_AGENT_BIN")
		}
		t.Skip("define HQ_AGENT_BIN con el agente compilado (ver rustagent_test.go)")
	}
	h := newHarness(t)
	ln, err := net.Listen("tcp", ":0") // los dos nombres (localhost y 127.0.0.1) llegan acá
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	oldHost, newHost := fmt.Sprintf("localhost:%d", port), fmt.Sprintf("127.0.0.1:%d", port)
	h.cfg.Scheme = "http"
	h.cfg.PublicHost = oldHost
	h.cfg.ConsoleHost = "consola.test"
	h.svc.Presence = presence.New(presence.DefaultConfig(h.cfg.PublicHost), app.PresenceBackend{S: h.svc}, discard())
	t.Cleanup(h.svc.Presence.Shutdown)
	h.srv = New(h.cfg, discard(), Deps{Service: h.svc, LoginLimits: h.srv.loginLimits})
	h.h = h.srv.Handler()
	ts := httptest.NewUnstartedServer(h.h)
	ts.Listener = ln
	ts.Start()
	defer ts.Close()
	h.withAgentExe()

	origin := "http://consola.test"
	w := h.do("POST", "consola.test", "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(origin))
	if w.Code != 200 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	ck := w.Result().Cookies()[0].Value
	console := func(method, path string, body any) *httptest.ResponseRecorder {
		return h.do(method, "consola.test", path, body, withOrigin(origin),
			func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "soporte", Value: ck}) })
	}
	var cl store.Client
	_ = json.Unmarshal(console("POST", "/api/clients", map[string]string{"company": "Acme", "name": "Caja"}).Body.Bytes(), &cl)
	w = console("POST", fmt.Sprintf("/api/clients/%d/installer", cl.ID), nil)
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
	inst := exec.CommandContext(ctx, bin, installer)
	inst.Env = env
	if out, err := inst.CombinedOutput(); err != nil {
		t.Fatalf("instalador: %v\n%s", err, out)
	}
	serverIn := func() string {
		var v struct {
			Server string `json:"server"`
		}
		b, _ := os.ReadFile(filepath.Join(data, "device.json"))
		_ = json.Unmarshal(b, &v)
		return v.Server
	}
	if serverIn() != "http://"+oldHost {
		t.Fatalf("servidor al instalar: %q", serverIn())
	}

	svc := exec.CommandContext(ctx, bin, "--service")
	svc.Env = env
	var log bytes.Buffer
	svc.Stderr = &log
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = svc.Process.Kill()
		_ = svc.Wait()
		if t.Failed() {
			t.Logf("log del servicio:\n%s", log.String())
		}
	}()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; !ok(); i++ {
			if i > 600 {
				t.Fatalf("esperando %s", what)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	devs, _ := h.svc.ListDevices(context.Background(), &cl.ID)
	if len(devs) != 1 {
		t.Fatalf("equipos: %d", len(devs))
	}
	id := devs[0].ID
	waitFor("en línea por el nombre viejo", func() bool { return h.svc.Presence.HostOf(id) == oldHost })

	// Cambio de nombre: el viejo queda como alias. Se corta la conexión para que vuelva.
	h.cfg.PublicHost, h.cfg.PublicHostAliases = newHost, []string{oldHost}
	h.svc.Presence.Kick(id)
	waitFor("la mudanza guardada", func() bool { return serverIn() == "http://"+newHost })
	waitFor("en línea por el nombre nuevo", func() bool { return h.svc.Presence.HostOf(id) == newHost })
	if d, _ := h.svc.Store.Device(context.Background(), id); d.LastHost != newHost {
		t.Fatalf("último nombre: %q", d.LastHost)
	}
	if !strings.Contains(log.String(), "mudado a http://"+newHost) {
		t.Fatalf("log: %s", log.String())
	}
	evs, _ := h.svc.Store.ListAudit(context.Background(), "", 50)
	moved := false
	for _, e := range evs {
		if e.Type == "device_moved" && e.Meta["from"] == oldHost && e.Meta["to"] == newHost {
			moved = true
		}
	}
	if !moved {
		t.Fatal("falta device_moved en la auditoría")
	}

	// Un «move» hacia otro servidor (que no tiene la clave del equipo) se rechaza:
	// el agente prueba antes de guardar.
	other := newHarness(t)
	oln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	otherHost := oln.Addr().String()
	other.cfg.Scheme, other.cfg.PublicHost, other.cfg.ConsoleHost = "http", otherHost, "consola-otra.test"
	other.svc.Presence = presence.New(presence.DefaultConfig(otherHost), app.PresenceBackend{S: other.svc}, discard())
	t.Cleanup(other.svc.Presence.Shutdown)
	other.srv = New(other.cfg, discard(), Deps{Service: other.svc, LoginLimits: other.srv.loginLimits})
	ots := httptest.NewUnstartedServer(other.srv.Handler())
	ots.Listener = oln
	ots.Start()
	defer ots.Close()
	if !h.svc.Presence.Send(id, app.MoveMsg{Type: "move", Server: "http://" + otherHost}) {
		t.Fatal("no se pudo mandar el move")
	}
	waitFor("el rechazo", func() bool { return strings.Contains(log.String(), "mudanza a http://"+otherHost+" rechazada") })
	if serverIn() != "http://"+newHost {
		t.Fatalf("guardó otro servidor: %q", serverIn())
	}
}
