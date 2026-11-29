package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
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

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/presence"
)

// Prueba de punta a punta con el agente Rust real (compilado para Linux, con la
// plataforma simulada pero el explorador y las transferencias de verdad):
//
//	cd agent && cargo build && HQ_AGENT_BIN=$PWD/target/debug/OpenConnect \
//	  go -C ../server test -run TestRustAgent ./internal/httpapi
//
// Sin HQ_AGENT_BIN se salta (o falla con REQUIRE_AGENT=1).
func TestRustAgentEndToEnd(t *testing.T) {
	bin := os.Getenv("HQ_AGENT_BIN")
	if bin == "" {
		if os.Getenv("REQUIRE_AGENT") == "1" {
			t.Fatal("falta HQ_AGENT_BIN")
		}
		t.Skip("define HQ_AGENT_BIN con el agente compilado (ver comentario)")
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

	// Login, código y canje.
	w := h.do("POST", h.cfg.ConsoleHost, "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()}, withOrigin(origin))
	if w.Code != 200 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	ck := w.Result().Cookies()[0].Value
	w = h.do("POST", h.cfg.ConsoleHost, "/api/sessions", nil, cookie(ck), withOrigin(origin))
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	h.withAgentExe()
	h.cfg.UpdateSigningKey = make([]byte, 32) // el servidor manda su clave pública en el programa
	w = h.do("POST", h.cfg.PublicHost, "/api/public/redeem", map[string]string{"code": cs.Code})
	if w.Code != 200 {
		t.Fatalf("canje %d", w.Code)
	}
	work := t.TempDir()
	exe := filepath.Join(work, "OpenConnect.exe")
	if err := os.WriteFile(exe, w.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Carpeta "personal" del agente con archivos de prueba.
	home := filepath.Join(work, "home")
	docs := filepath.Join(home, "Documents")
	_ = os.MkdirAll(filepath.Join(docs, "Proyecto", "sub"), 0o755)
	big := bytes.Repeat([]byte("0123456789abcdef"), 400_000) // 6,4 MB: más que la ventana
	_ = os.WriteFile(filepath.Join(docs, "grande.bin"), big, 0o644)
	_ = os.WriteFile(filepath.Join(docs, "Proyecto", "léeme.txt"), []byte("hola"), 0o644)
	_ = os.WriteFile(filepath.Join(docs, "Proyecto", "sub", "b.txt"), []byte("chau"), 0o644)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// El programa del código se instala y termina; la sesión la atiende el servicio
	// (su proceso auxiliar), que el servidor recibe en cuanto se conecta.
	env := append(os.Environ(), "HOME="+home, "HQ_DATA_DIR="+filepath.Join(work, "data"))
	var agentLog bytes.Buffer
	inst := exec.CommandContext(ctx, bin, exe)
	inst.Env = env
	inst.Stderr = &agentLog
	if err := inst.Run(); err != nil {
		t.Fatalf("programa del código: %v\n%s", err, agentLog.String())
	}
	agent := exec.CommandContext(ctx, bin, "--service")
	agent.Env = env
	agent.Stderr = &agentLog
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = agent.Process.Kill()
		_ = agent.Wait()
		if t.Failed() {
			t.Logf("log del agente:\n%s", agentLog.String())
		}
	}()

	console, _, err := websocket.Dial(ctx, "ws://"+h.cfg.ConsoleHost+"/ws/console/"+cs.ID, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"soporte=" + ck}, "Origin": {origin}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer console.CloseNow()
	console.SetReadLimit(8 << 20)

	// next devuelve el próximo mensaje de texto del tipo pedido (ignora video).
	next := func(typ string) map[string]any {
		t.Helper()
		for {
			mt, data, err := console.Read(ctx)
			if err != nil {
				t.Fatalf("esperando %s: %v", typ, err)
			}
			if mt != websocket.MessageText {
				continue
			}
			var v map[string]any
			_ = json.Unmarshal(data, &v)
			if v["type"] == typ {
				return v
			}
			if v["type"] == "fs_error" || v["type"] == "ended" {
				t.Fatalf("esperando %s llegó %v", typ, v)
			}
		}
	}
	sendJSON := func(v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if err := console.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	for {
		v := next("state")
		if v["state"] == "active" {
			break
		}
	}

	// El mismo programa del código quedó instalado: la PC aparece con su nombre.
	devs, err := h.svc.ListDevices(ctx, nil)
	if err != nil || len(devs) != 1 || devs[0].Hostname != "RUST-FAKE" || devs[0].ClientName != "RUST-FAKE" {
		t.Fatalf("equipo inscrito por el programa del código: %+v %v", devs, err)
	}
	if _, err := os.Stat(filepath.Join(work, "data", "device.key")); err != nil {
		t.Fatalf("sin clave del equipo: %v", err)
	}
	if cfgJSON, _ := os.ReadFile(filepath.Join(work, "data", "device.json")); !strings.Contains(string(cfgJSON), h.svc.UpdatePublicKey()) {
		t.Fatalf("el equipo no guardó la clave de actualización: %s", cfgJSON)
	}

	// Raíz y listado.
	sendJSON(map[string]any{"type": "fs_list", "req": 1, "path": ""})
	root := next("fs_list_result")
	var docsPath string
	for _, e := range root["entries"].([]any) {
		m := e.(map[string]any)
		if m["name"] == "Documentos" {
			docsPath = m["path"].(string)
		}
	}
	if docsPath != docs {
		t.Fatalf("raíz sin Documentos: %v", root)
	}
	sendJSON(map[string]any{"type": "fs_list", "req": 2, "path": docs})
	lst := next("fs_list_result")
	names := []string{}
	for _, e := range lst["entries"].([]any) {
		names = append(names, e.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "Proyecto,grande.bin" {
		t.Fatalf("listado: %v", names)
	}

	// download recibe una transferencia completa confirmando como la consola web.
	download := func(id uint32, path string) (map[string]any, []byte, string) {
		t.Helper()
		sendJSON(map[string]any{"type": "fs_download", "id": id, "path": path, "offset": 0})
		start := next("fs_download_start")
		var body []byte
		for {
			mt, data, err := console.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if mt == websocket.MessageBinary {
				if data[0] != 0x02 {
					continue // video
				}
				if binary.LittleEndian.Uint32(data[1:5]) != id || binary.LittleEndian.Uint64(data[5:13]) != uint64(len(body)) {
					t.Fatal("bloque fuera de orden")
				}
				body = append(body, data[13:]...)
				sendJSON(map[string]any{"type": "fs_ack", "id": id, "offset": len(body)})
				continue
			}
			var v map[string]any
			_ = json.Unmarshal(data, &v)
			switch v["type"] {
			case "fs_download_done":
				return start, body, v["sha256"].(string)
			case "fs_error", "ended":
				t.Fatalf("descarga: %v", v)
			}
		}
	}
	start, body, sha := download(10, filepath.Join(docs, "grande.bin"))
	sum := sha256.Sum256(big)
	if !bytes.Equal(body, big) || sha != hex.EncodeToString(sum[:]) || start["size"] != float64(len(big)) {
		t.Fatalf("descarga de archivo: %d bytes, sha %s", len(body), sha)
	}
	_, zbody, zsha := download(11, filepath.Join(docs, "Proyecto"))
	zsum := sha256.Sum256(zbody)
	if zsha != hex.EncodeToString(zsum[:]) {
		t.Fatal("sha del zip")
	}
	zr, err := zip.NewReader(bytes.NewReader(zbody), int64(len(zbody)))
	if err != nil {
		t.Fatal(err)
	}
	var zn []string
	for _, f := range zr.File {
		zn = append(zn, f.Name)
	}
	if strings.Join(zn, ",") != "léeme.txt,sub/,sub/b.txt" {
		t.Fatalf("zip: %v", zn)
	}

	// Subida de 1,5 MB en bloques de 256 KiB.
	up := bytes.Repeat([]byte("subida!"), 220_000)
	upSum := sha256.Sum256(up)
	sendJSON(map[string]any{"type": "fs_upload", "id": 20, "dir": docs, "name": "subido.bin", "size": len(up), "overwrite": false})
	if r := next("fs_upload_ready"); r["offset"] != float64(0) {
		t.Fatal(r)
	}
	for off := 0; off < len(up); off += 256 << 10 {
		end := min(off+256<<10, len(up))
		f := make([]byte, 13, 13+end-off)
		f[0] = 0x02
		binary.LittleEndian.PutUint32(f[1:5], 20)
		binary.LittleEndian.PutUint64(f[5:13], uint64(off))
		f = append(f, up[off:end]...)
		if err := console.Write(ctx, websocket.MessageBinary, f); err != nil {
			t.Fatal(err)
		}
	}
	sendJSON(map[string]any{"type": "fs_upload_done", "id": 20, "sha256": hex.EncodeToString(upSum[:])})
	if r := next("fs_upload_result"); r["ok"] != true || r["path"] != filepath.Join(docs, "subido.bin") {
		t.Fatalf("subida: %v", r)
	}
	if got, _ := os.ReadFile(filepath.Join(docs, "subido.bin")); !bytes.Equal(got, up) {
		t.Fatal("el archivo subido no coincide")
	}
	// Ya existe: el agente avisa con code=exists.
	sendJSON(map[string]any{"type": "fs_upload", "id": 21, "dir": docs, "name": "subido.bin", "size": 1, "overwrite": false})
	for {
		mt, data, err := console.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if mt == websocket.MessageText && strings.Contains(string(data), `"fs_error"`) {
			if !strings.Contains(string(data), `"code":"exists"`) {
				t.Fatalf("%s", data)
			}
			break
		}
	}

	// Auditoría de las transferencias.
	time.Sleep(200 * time.Millisecond)
	evs, _ := h.svc.Store.ListAudit(ctx, cs.ID, 100)
	count := map[string]int{}
	for _, e := range evs {
		count[e.Type]++
	}
	if count["file_download"] != 2 || count["file_upload"] != 2 || count["file_transfer_done"] != 3 || count["file_transfer_failed"] != 1 {
		t.Fatalf("auditoría: %v", count)
	}
}
