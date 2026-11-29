package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"soporte/server/internal/brand"
	"soporte/server/internal/overlay"
	"soporte/server/internal/presence"
	"soporte/server/internal/store"
)

// Marca propia con el agente Rust real (Linux): el instalador la trae en el overlay
// y el servicio recibe por la presencia el nombre y el ícono (y sus cambios).
// Necesita HQ_AGENT_BIN (ver agent/e2e.sh).
func TestRustAgentBrand(t *testing.T) {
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

	ctx := context.Background()
	admin, err := h.svc.Store.OperatorByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// Agente publicado 0.10.0 (firmado por el servidor): el overlay lleva la marca.
	h.withAgentExe()
	if err := os.WriteFile(h.cfg.AgentExePath+".version", []byte("0.10.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.UpdateSigningKey = bytes.Repeat([]byte{7}, 32)
	if _, err := h.svc.UpdateBrand(ctx, admin, brand.Settings{Name: "Soporte Acme"}, ""); err != nil {
		t.Fatal(err)
	}
	b, err := h.svc.SetBrandImage(ctx, admin, app.BrandLogo, testPNG(t, 64, 64), "")
	if err != nil {
		t.Fatal(err)
	}

	origin := "http://" + h.cfg.ConsoleHost
	w := h.do("POST", h.cfg.ConsoleHost, "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(origin))
	if w.Code != 200 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	ck := w.Result().Cookies()[0].Value
	console := func(method, path string, body any) *httptest.ResponseRecorder {
		return h.do(method, h.cfg.ConsoleHost, path, body, withOrigin(origin),
			func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "soporte", Value: ck}) })
	}
	var cl store.Client
	_ = json.Unmarshal(console("POST", "/api/clients", map[string]string{"company": "Acme", "name": "Recepción"}).Body.Bytes(), &cl)
	w = console("POST", fmt.Sprintf("/api/clients/%d/installer", cl.ID), nil)
	if w.Code != 200 {
		t.Fatalf("instalador %d %s", w.Code, w.Body)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "SoporteAcme-Instalador.exe") {
		t.Fatalf("nombre del instalador: %q", cd)
	}
	p, err := overlay.Parse(w.Body.Bytes())
	if err != nil || p.Brand != "Soporte Acme" {
		t.Fatalf("overlay: %+v %v", p, err)
	}

	work := t.TempDir()
	installer := filepath.Join(work, "SoporteAcme-Instalador.exe")
	if err := os.WriteFile(installer, w.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(work, "data")
	env := append(os.Environ(), "HQ_DATA_DIR="+data, "HOME="+work)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	inst := exec.CommandContext(runCtx, bin, installer)
	inst.Env = env
	if out, err := inst.CombinedOutput(); err != nil {
		t.Fatalf("instalador: %v\n%s", err, out)
	}
	readBrand := func() (name, icon string) {
		var v struct {
			Name       string `json:"name"`
			IconSHA256 string `json:"icon_sha256"`
		}
		if js, err := os.ReadFile(filepath.Join(data, "brand.json")); err == nil {
			_ = json.Unmarshal(js, &v)
		}
		return v.Name, v.IconSHA256
	}
	if n, i := readBrand(); n != "Soporte Acme" || i != "" {
		t.Fatalf("marca al instalar: %q %q", n, i)
	}

	svc := exec.CommandContext(runCtx, bin, "--service")
	svc.Env = env
	var svcLog bytes.Buffer
	svc.Stderr = &svcLog
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = svc.Process.Kill()
		_ = svc.Wait()
		if t.Failed() {
			t.Logf("log del servicio:\n%s", svcLog.String())
		}
	}()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; !ok(); i++ {
			if i > 400 {
				t.Fatalf("esperando %s", what)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	// Al conectarse recibe la marca con el ícono, lo baja y comprueba el hash.
	waitFor("el ícono", func() bool { _, i := readBrand(); return i == b.IconSHA })
	ico, err := os.ReadFile(filepath.Join(data, "brand.ico"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(ico); hex.EncodeToString(sum[:]) != b.IconSHA {
		t.Fatal("ícono distinto")
	}

	// Cambiar el nombre llega enseguida a los equipos en línea.
	if _, err := h.svc.UpdateBrand(ctx, admin, brand.Settings{Name: "Otro Soporte"}, ""); err != nil {
		t.Fatal(err)
	}
	waitFor("el nombre nuevo", func() bool { n, _ := readBrand(); return n == "Otro Soporte" })
	// Quitar el logo quita el ícono propio.
	if _, err := h.svc.DeleteBrandImage(ctx, admin, app.BrandLogo, ""); err != nil {
		t.Fatal(err)
	}
	waitFor("quitar el ícono", func() bool {
		_, err := os.Stat(filepath.Join(data, "brand.ico"))
		return os.IsNotExist(err)
	})
	if !strings.Contains(svcLog.String(), "marca aplicada: Otro Soporte") {
		t.Fatalf("log: %s", svcLog.String())
	}
}

// El programa de un código siempre reinstala: una PC con el equipo revocado vuelve
// a quedar con acceso desatendido usando un código nuevo (caso de la VM, 2026-11-29).
func TestRustAgentReinstallAfterRevoke(t *testing.T) {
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
	h.srv = New(h.cfg, discard(), Deps{Service: h.svc, LoginLimits: h.srv.loginLimits})
	h.h = h.srv.Handler()
	ts := httptest.NewUnstartedServer(h.h)
	ts.Listener = ln
	ts.Start()
	defer ts.Close()
	h.withAgentExe()
	ctx := context.Background()
	admin, _ := h.svc.Store.OperatorByUsername(ctx, "admin")
	cl, err := h.svc.Store.CreateClient(ctx, "Test", "VM", "", admin.ID, h.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	env := append(os.Environ(), "HQ_DATA_DIR="+filepath.Join(work, "data"), "HOME="+work)

	// Programa de un código nuevo para la PC: lo baja el cliente y lo corre.
	runCode := func(n int) {
		t.Helper()
		nc, err := h.svc.CreateCode(ctx, admin, "", app.CodeOptions{ClientID: &cl.ID})
		if err != nil {
			t.Fatal(err)
		}
		w := h.do("POST", h.cfg.PublicHost, "/api/public/redeem", map[string]string{"code": nc.Code})
		if w.Code != 200 {
			t.Fatalf("canje %d: %d %s", n, w.Code, w.Body)
		}
		exe := filepath.Join(work, fmt.Sprintf("OpenConnect-%d.exe", n))
		if err := os.WriteFile(exe, w.Body.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, bin, exe)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("programa del código %d: %v\n%s", n, err, out)
		}
	}
	active := func() []*store.Device {
		list, err := h.svc.Store.ListDevices(ctx, &cl.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []*store.Device
		for _, d := range list {
			if d.RevokedAt == nil {
				out = append(out, d)
			}
		}
		return out
	}

	runCode(1)
	first := active()
	if len(first) != 1 {
		t.Fatalf("tras instalar: %d equipos activos", len(first))
	}
	if err := h.svc.RevokeDevice(ctx, admin, first[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	if len(active()) != 0 {
		t.Fatal("el equipo sigue activo")
	}
	// Ya instalado (y revocado): el programa de otro código lo reinstala.
	runCode(2)
	second := active()
	if len(second) != 1 || second[0].ID == first[0].ID {
		t.Fatalf("tras reinstalar: %+v", second)
	}
}
