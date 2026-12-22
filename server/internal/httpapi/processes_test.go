package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
)

// processDevice inscribe un equipo, lo conecta a la presencia y le hace reportar la
// versión version.
func (u *unattended) processDevice(name, version string) (*testDevice, *websocket.Conn) {
	u.t.Helper()
	t := u.t
	u.withAgentExe()
	dev, w := u.enroll(u.installer(u.newClient(name)))
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	c, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	u.waitOnline(dev.id, true)
	st, _ := json.Marshal(map[string]string{"type": "status", "user": "CAJA\\maria", "version": version})
	if err := c.Write(u.ctx, websocket.MessageText, st); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		d, err := u.svc.Store.Device(u.ctx, dev.id)
		if err == nil && d.AgentVersion != nil && *d.AgentVersion == version {
			break
		}
		if i > 200 {
			t.Fatal("el equipo no reportó la versión")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return dev, c
}

// async hace el pedido a la consola en otra goroutine (el equipo tiene que responder).
func (u *unattended) async(method, path string, body any) chan *httptest.ResponseRecorder {
	ch := make(chan *httptest.ResponseRecorder, 1)
	go func() { ch <- u.console(method, path, body) }()
	return ch
}

// reply lee el pedido que llegó al equipo (del tipo want) y responde con fill(req).
func reply(u *unattended, c *websocket.Conn, want string, fill func(req float64) string) map[string]any {
	u.t.Helper()
	v := readJSONMsg(u.ctx, u.t, c)
	if v["type"] != want {
		u.t.Fatalf("pedido: %v", v)
	}
	req, _ := v["req"].(float64)
	if req <= 0 {
		u.t.Fatalf("pedido sin req: %v", v)
	}
	if err := c.Write(u.ctx, websocket.MessageText, []byte(fill(req))); err != nil {
		u.t.Fatal(err)
	}
	return v
}

const okProcesses = `{"type":"processes_result","req":%v,"summary":{"cpu":12.5,"mem_used":4000,"mem_total":8000,"cpus":4},` +
	`"processes":[{"pid":4,"ppid":0,"name":"System","session":0,"memory":100,"cpu":0.5,"started":1700000000000},` +
	`{"pid":900,"ppid":4,"name":"note\u0007pad.exe","path":"C:\\Windows\\notepad.exe","user":"CAJA\\maria","session":1,"memory":2048,"cpu":3,"started":1700000001000}]}`

func TestDeviceProcesses(t *testing.T) {
	u := newUnattended(t)
	old := app.ProcessTimeout
	app.ProcessTimeout = time.Second
	t.Cleanup(func() { app.ProcessTimeout = old })

	// Agente viejo: no sabe de procesos.
	oldDev, _ := u.processDevice("Caja vieja", "0.13.1")
	if w := u.console("GET", "/api/devices/"+oldDev.id+"/processes", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "0.15.0") {
		t.Fatalf("agente viejo: %d %s", w.Code, w.Body)
	}

	dev, c := u.processDevice("Caja procesos", "0.15.0")
	path := "/api/devices/" + dev.id + "/processes"

	// Lista válida: llega a la consola, sin caracteres de control.
	ch := u.async("GET", path, nil)
	reply(u, c, "processes", func(req float64) string { return fmt.Sprintf(okProcesses, req) })
	w := <-ch
	var list app.ProcessList
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("procesos: %d %s", w.Code, w.Body)
	}
	if len(list.Processes) != 2 || list.Processes[1].Name != "notepad.exe" || list.Processes[1].User != `CAJA\maria` ||
		list.Summary.CPUs != 4 || list.Summary.MemTotal != 8000 || list.Processes[1].Started != 1700000001000 {
		t.Fatalf("lista: %+v", list)
	}

	// Respuestas inválidas: 422, y la presencia sigue abierta.
	for _, bad := range []string{
		`{"type":"processes_result","req":%v,"summary":{"cpu":500,"mem_used":1,"mem_total":2,"cpus":1},"processes":[]}`,
		`{"type":"processes_result","req":%v,"summary":{"cpu":1,"mem_used":1,"mem_total":2,"cpus":1},"processes":[{"pid":1,"name":""}]}`,
		`{"type":"processes_result","req":%v,"summary":{"cpu":1,"mem_used":1,"mem_total":2,"cpus":1},"processes":[],"extra":1}`,
		`{"type":"processes_result","req":%v,"summary":{"cpu":1,"mem_used":3,"mem_total":2,"cpus":1},"processes":[]}`,
		`{"type":"processes_result","req":%v,"error":"sin permiso"}`,
	} {
		ch := u.async("GET", path, nil)
		reply(u, c, "processes", func(req float64) string { return fmt.Sprintf(bad, req) })
		if w := <-ch; w.Code != 422 {
			t.Fatalf("respuesta inválida %s: %d %s", bad, w.Code, w.Body)
		}
	}

	// Sin respuesta: 422. La que llega tarde se descarta sin cortar la presencia.
	ch = u.async("GET", path, nil)
	late := readJSONMsg(u.ctx, t, c)
	if w := <-ch; w.Code != 422 {
		t.Fatalf("sin respuesta: %d %s", w.Code, w.Body)
	}
	_ = c.Write(u.ctx, websocket.MessageText, []byte(fmt.Sprintf(okProcesses, late["req"])))
	ch = u.async("GET", path, nil)
	reply(u, c, "processes", func(req float64) string { return fmt.Sprintf(okProcesses, req) })
	if w := <-ch; w.Code != 200 {
		t.Fatalf("después de una respuesta tardía: %d %s", w.Code, w.Body)
	}

	// Terminar: exige Origin; el equipo recibe pid y started; se audita con el nombre
	// que dice el equipo.
	kill := path + "/kill"
	body := map[string]any{"pid": 900, "started": 1700000001000}
	if w := u.do("POST", "localhost", kill, body, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	ch = u.async("POST", kill, body)
	v := reply(u, c, "kill", func(req float64) string {
		return fmt.Sprintf(`{"type":"kill_result","req":%v,"ok":true,"name":"notepad.exe","path":"C:\\Windows\\notepad.exe"}`, req)
	})
	if v["pid"] != float64(900) || v["started"] != float64(1700000001000) {
		t.Fatalf("orden de terminar: %v", v)
	}
	if w := <-ch; w.Code != 204 {
		t.Fatalf("terminar: %d %s", w.Code, w.Body)
	}

	// Proceso crítico: 403 y queda en la auditoría como intento fallido.
	ch = u.async("POST", kill, map[string]any{"pid": 600, "started": 1700000000500})
	reply(u, c, "kill", func(req float64) string {
		return fmt.Sprintf(`{"type":"kill_result","req":%v,"ok":false,"reason":"critical","name":"csrss.exe"}`, req)
	})
	if w := <-ch; w.Code != 403 || !strings.Contains(w.Body.String(), "crítico") {
		t.Fatalf("crítico: %d %s", w.Code, w.Body)
	}
	ch = u.async("POST", kill, body)
	reply(u, c, "kill", func(req float64) string {
		return fmt.Sprintf(`{"type":"kill_result","req":%v,"ok":false,"reason":"not_found"}`, req)
	})
	if w := <-ch; w.Code != 404 {
		t.Fatalf("ya no existe: %d %s", w.Code, w.Body)
	}
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 200)
	var killed, failed int
	for _, e := range evs {
		switch e.Type {
		case "process_killed":
			killed++
			if e.Meta["name"] != "notepad.exe" || e.Meta["path"] != `C:\Windows\notepad.exe` || e.Meta["hostname"] != "PC-CAJA" {
				t.Fatalf("auditoría: %v", e.Meta)
			}
		case "process_kill_failed":
			failed++
		}
	}
	if killed != 1 || failed != 2 {
		t.Fatalf("auditoría: %d terminados, %d fallidos", killed, failed)
	}

	// PID 0: no se manda al equipo.
	if w := u.console("POST", kill, map[string]any{"pid": 0, "started": 1}); w.Code != 404 {
		t.Fatalf("pid 0: %d", w.Code)
	}

	// Equipo desconectado: 409.
	c.CloseNow()
	u.waitOnline(dev.id, false)
	if w := u.console("GET", path, nil); w.Code != 409 {
		t.Fatalf("desconectado: %d %s", w.Code, w.Body)
	}
	if w := u.console("GET", "/api/devices/00000000-0000-0000-0000-000000000000/processes", nil); w.Code != 404 {
		t.Fatalf("inexistente: %d", w.Code)
	}
}
