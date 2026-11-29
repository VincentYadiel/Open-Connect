package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func fileFrame(id uint32, off uint64, data []byte) []byte {
	b := make([]byte, FileHeader, FileHeader+len(data))
	b[0] = ChanFile
	binary.LittleEndian.PutUint32(b[1:5], id)
	binary.LittleEndian.PutUint64(b[5:13], off)
	return append(b, data...)
}

// readBin lee hasta el próximo frame binario de archivo.
func readFile(t *testing.T, c *websocket.Conn) []byte {
	t.Helper()
	for i := 0; i < 50; i++ {
		m := read(t, c)
		if m.typ == websocket.MessageBinary && len(m.data) > 0 && m.data[0] == ChanFile {
			return m.data
		}
	}
	t.Fatal("no llegó un frame de archivo")
	return nil
}

func TestFileListAndGate(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s")
	readUntil(t, agent, "state", StateAgentConnected)

	// Antes del consentimiento, la consola no puede pedir nada.
	send(t, console, map[string]any{"type": "fs_list", "req": 1, "path": `C:\Users`})
	time.Sleep(100 * time.Millisecond)
	send(t, agent, map[string]any{"type": "consent", "granted": true})
	readUntil(t, agent, "state", StateActive)

	send(t, console, map[string]any{"type": "fs_list", "req": 2, "path": ""})
	got := readUntil(t, agent, "fs_list", "")
	if got["req"] != float64(2) {
		t.Fatalf("el fs_list previo al consentimiento no se descartó: %v", got)
	}
	send(t, agent, map[string]any{"type": "fs_list_result", "req": 2, "path": "", "entries": []map[string]any{
		{"name": "C:", "dir": true, "size": 0, "mtime": 0, "path": `C:\`},
		{"name": "Escritorio", "dir": true, "size": 0, "mtime": 1700000000, "path": `C:\Users\ana\Desktop`},
	}})
	res := readUntil(t, console, "fs_list_result", "")
	if len(res["entries"].([]any)) != 2 {
		t.Fatal(res)
	}
}

func TestFileDownloadFlowAndAudit(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")

	send(t, console, map[string]any{"type": "fs_download", "id": 7, "path": `C:\Users\ana\informe.pdf`, "offset": 0})
	if m := readUntil(t, agent, "fs_download", ""); m["path"] != `C:\Users\ana\informe.pdf` {
		t.Fatal(m)
	}
	send(t, agent, map[string]any{"type": "fs_download_start", "id": 7, "name": "informe.pdf", "size": 6, "offset": 0, "zip": false})
	readUntil(t, console, "fs_download_start", "")
	sendRaw(t, agent, fileFrame(7, 0, []byte("abc")))
	sendRaw(t, agent, fileFrame(7, 3, []byte("def")))
	var got []byte
	for len(got) < 6 {
		f := readFile(t, console)
		got = append(got, f[FileHeader:]...)
	}
	if string(got) != "abcdef" {
		t.Fatalf("%q", got)
	}
	send(t, console, map[string]any{"type": "fs_ack", "id": 7, "offset": 6})
	readUntil(t, agent, "fs_ack", "")
	sha := strings.Repeat("ab", 32)
	send(t, agent, map[string]any{"type": "fs_download_done", "id": 7, "sha256": sha})
	readUntil(t, console, "fs_download_done", "")
	waitFor(t, func() bool { return e.ev.fileTypes() == "file_download,file_transfer_done" }, e.ev.fileTypes)
	e.ev.mu.Lock()
	done := e.ev.files[1].meta
	e.ev.mu.Unlock()
	if done["sha256"] != sha || done["path"] != `C:\Users\ana\informe.pdf` || done["size"] != int64(6) {
		t.Fatalf("auditoría: %v", done)
	}
}

func TestFileUploadFlowAndAudit(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	send(t, console, map[string]any{"type": "fs_upload", "id": 3, "dir": `C:\Users\ana\Downloads`, "name": "parche.exe", "size": 4, "overwrite": false})
	readUntil(t, agent, "fs_upload", "")
	send(t, agent, map[string]any{"type": "fs_upload_ready", "id": 3, "offset": 0})
	readUntil(t, console, "fs_upload_ready", "")
	sendRaw(t, console, fileFrame(3, 0, []byte("MZ!!")))
	if f := readFile(t, agent); !bytes.Equal(f[FileHeader:], []byte("MZ!!")) {
		t.Fatalf("%q", f)
	}
	sha := strings.Repeat("cd", 32)
	send(t, console, map[string]any{"type": "fs_upload_done", "id": 3, "sha256": sha})
	readUntil(t, agent, "fs_upload_done", "")
	send(t, agent, map[string]any{"type": "fs_upload_result", "id": 3, "ok": true, "path": `C:\Users\ana\Downloads\parche.exe`})
	readUntil(t, console, "fs_upload_result", "")
	waitFor(t, func() bool { return e.ev.fileTypes() == "file_upload,file_transfer_done" }, e.ev.fileTypes)
	e.ev.mu.Lock()
	done := e.ev.files[1].meta
	e.ev.mu.Unlock()
	if done["sha256"] != sha || done["path"] != `C:\Users\ana\Downloads\parche.exe` {
		t.Fatalf("auditoría: %v", done)
	}
}

func TestFileFailuresAreAudited(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	send(t, console, map[string]any{"type": "fs_upload", "id": 1, "dir": `C:\x`, "name": "a.txt", "size": 1, "overwrite": false})
	readUntil(t, agent, "fs_upload", "")
	send(t, agent, map[string]any{"type": "fs_error", "id": 1, "error": "ya existe", "code": "exists"})
	if m := readUntil(t, console, "fs_error", ""); m["code"] != "exists" {
		t.Fatal(m)
	}
	send(t, console, map[string]any{"type": "fs_download", "id": 2, "path": `C:\y.bin`, "offset": 0})
	readUntil(t, agent, "fs_download", "")
	send(t, console, map[string]any{"type": "fs_cancel", "id": 2})
	readUntil(t, agent, "fs_cancel", "")
	waitFor(t, func() bool {
		return e.ev.fileTypes() == "file_upload,file_transfer_failed,file_download,file_transfer_failed"
	}, e.ev.fileTypes)
	// Bloques de una transferencia cancelada: se descartan sin cortar nada.
	sendRaw(t, agent, fileFrame(2, 0, []byte("tarde")))
	send(t, agent, map[string]any{"type": "screen", "width": 10, "height": 10})
	if m := read(t, console); m.typ == websocket.MessageBinary {
		t.Fatal("llegó un bloque de una transferencia cancelada")
	}
}

func TestFileWindowIsEnforced(t *testing.T) {
	cfg := testConfig()
	cfg.WriteTimeout = 30 * time.Second
	e := newEnv(t, cfg)
	agent, console := e.connectAndConsent("s")
	// La consola lee todo, pero nunca confirma.
	go func() {
		for {
			if _, _, err := console.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	send(t, console, map[string]any{"type": "fs_download", "id": 9, "path": `C:\grande.iso`, "offset": 0})
	readUntil(t, agent, "fs_download", "")
	chunk := make([]byte, MaxFileChunk)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for off := 0; off < FileWindow+3*MaxFileChunk; off += MaxFileChunk {
		if err := agent.Write(ctx, websocket.MessageBinary, fileFrame(9, uint64(off), chunk)); err != nil {
			break
		}
	}
	if r := e.ev.waitEnded(t); r != ReasonSlowPeer {
		t.Fatalf("se esperaba slow_peer, fue %s", r)
	}
}

func TestInvalidFileMessages(t *testing.T) {
	bad := map[string]any{
		"nombre con ruta":     map[string]any{"type": "fs_upload", "id": 1, "dir": `C:\x`, "name": `..\..\Windows\evil.dll`, "size": 1, "overwrite": false},
		"nombre reservado .":  map[string]any{"type": "fs_upload", "id": 1, "dir": `C:\x`, "name": "..", "size": 1, "overwrite": false},
		"tamaño negativo":     map[string]any{"type": "fs_upload", "id": 1, "dir": `C:\x`, "name": "a", "size": -5, "overwrite": false},
		"campo extra":         map[string]any{"type": "fs_list", "req": 1, "path": "", "cmd": "del"},
		"descarga sin ruta":   map[string]any{"type": "fs_download", "id": 1, "path": "", "offset": 0},
		"hash inválido":       map[string]any{"type": "fs_upload_done", "id": 1, "sha256": "xyz"},
		"tipo desconocido fs": map[string]any{"type": "fs_exec", "cmd": "calc"},
	}
	for name, m := range bad {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testConfig())
			agent, console := e.connectAndConsent("s")
			send(t, console, m)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for {
				if _, _, err := console.Read(ctx); err != nil {
					break // consola cerrada
				}
			}
			if v := readUntil(t, agent, "state", ""); v["console"] != false {
				t.Fatalf("el agente recibió algo distinto del aviso de consola: %v", v)
			}
		})
	}
	t.Run("binario sin canal desde la consola", func(t *testing.T) {
		e := newEnv(t, testConfig())
		_, console := e.connectAndConsent("s")
		sendRaw(t, console, []byte{0x01, 1, 2, 3})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for {
			if _, _, err := console.Read(ctx); err != nil {
				return
			}
		}
	})
	t.Run("ruta en un listado que no es raíz", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		send(t, agent, map[string]any{"type": "fs_list_result", "req": 1, "path": `C:\x`, "entries": []map[string]any{
			{"name": "a", "dir": false, "size": 1, "mtime": 0, "path": `C:\otra`},
		}})
		if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonProtocol {
			t.Fatal(v)
		}
	})
	t.Run("listado con demasiadas entradas", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		entries := make([]map[string]any, MaxListEntries+1)
		for i := range entries {
			entries[i] = map[string]any{"name": "f", "dir": false, "size": 1, "mtime": 0}
		}
		send(t, agent, map[string]any{"type": "fs_list_result", "req": 1, "path": "", "entries": entries})
		if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonProtocol {
			t.Fatal(v)
		}
	})
}

func TestParseFileFrame(t *testing.T) {
	if _, _, _, ok := parseFileFrame([]byte{ChanFile, 1, 2}); ok {
		t.Fatal("frame corto aceptado")
	}
	if _, _, _, ok := parseFileFrame(fileFrame(1, 0, make([]byte, MaxFileChunk+1))); ok {
		t.Fatal("bloque demasiado grande aceptado")
	}
	id, off, n, ok := parseFileFrame(fileFrame(42, 1<<33, []byte("xy")))
	if !ok || id != 42 || off != 1<<33 || n != 2 {
		t.Fatal(id, off, n, ok)
	}
	if lastElem(`C:\Users\ana\`) != "ana" || lastElem(`informe.pdf`) != "informe.pdf" {
		t.Fatal("lastElem")
	}
}

func waitFor(t *testing.T, cond func() bool, show func() string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no se cumplió la condición; estado: %s", show())
}

// Los mensajes fs_* no pueden adelantarse a los bloques de archivo: si
// fs_upload_done llega antes que el último bloque, el agente ve datos faltantes
// (error real encontrado con la consola web).
func TestFileMessagesKeepOrderWithChunks(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	send(t, console, map[string]any{"type": "fs_upload", "id": 4, "dir": `C:\x`, "name": "a.bin", "size": 16 * MaxFileChunk, "overwrite": false})
	readUntil(t, agent, "fs_upload", "")
	send(t, agent, map[string]any{"type": "fs_upload_ready", "id": 4, "offset": 0})
	readUntil(t, console, "fs_upload_ready", "")
	chunk := make([]byte, MaxFileChunk)
	for i := 0; i < 16; i++ {
		sendRaw(t, console, fileFrame(4, uint64(i*MaxFileChunk), chunk))
	}
	send(t, console, map[string]any{"type": "fs_upload_done", "id": 4, "sha256": strings.Repeat("0", 64)})
	chunks := 0
	for {
		m := read(t, agent)
		if m.typ == websocket.MessageBinary {
			chunks++
			continue
		}
		if m.json()["type"] == "fs_upload_done" {
			if chunks != 16 {
				t.Fatalf("fs_upload_done llegó después de %d de 16 bloques", chunks)
			}
			return
		}
	}
}
