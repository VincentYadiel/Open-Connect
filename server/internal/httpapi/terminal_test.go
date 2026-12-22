package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/terminal"
)

// openTerminal pide una terminal y devuelve su id y la orden que llegó al equipo.
func (u *unattended) openTerminal(devID string, presenceConn *websocket.Conn, shell string) (string, map[string]any) {
	u.t.Helper()
	w := u.console("POST", "/api/devices/"+devID+"/terminal", map[string]string{"shell": shell})
	var out struct{ ID string }
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == "" {
		u.t.Fatalf("abrir terminal: %d %s", w.Code, w.Body)
	}
	cmd := readJSONMsg(u.ctx, u.t, presenceConn)
	if cmd["type"] != "terminal" || cmd["id"] != out.ID || cmd["shell"] != shell {
		u.t.Fatalf("orden de terminal: %v", cmd)
	}
	return out.ID, cmd
}

func (u *unattended) dialTerminalConsole(id string) (*websocket.Conn, error) {
	c, _, err := websocket.Dial(u.ctx, "ws://localhost:"+u.port+"/ws/terminal/"+id, &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {"__Host-soporte=" + u.cookie}, "Origin": {testConsoleOrigin}}})
	return c, err
}

func (u *unattended) dialTerminalAgent(cmd map[string]any) (*websocket.Conn, error) {
	// El servidor anuncia wss://127.0.0.1 (sin puerto, como en producción): la prueba
	// va al servidor de prueba.
	tok, _ := cmd["ws_token"].(string)
	c, _, err := websocket.Dial(u.ctx, "ws://127.0.0.1:"+u.port+"/ws/device/terminal", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	return c, err
}

func writeJSONMsg(u *unattended, c *websocket.Conn, v any) {
	u.t.Helper()
	b, _ := json.Marshal(v)
	if err := c.Write(u.ctx, websocket.MessageText, b); err != nil {
		u.t.Fatal(err)
	}
}

func TestTerminal(t *testing.T) {
	u := newUnattended(t)
	cfg := terminal.DefaultConfig()
	cfg.AttachTimeout = 700 * time.Millisecond
	u.svc.Terminals = terminal.New(cfg, app.TerminalEvents{S: u.svc}, discard())
	t.Cleanup(u.svc.Terminals.Shutdown)

	dev, pc := u.processDevice("Caja terminal", "0.15.0")
	path := "/api/devices/" + dev.id + "/terminal"
	if w := u.do("POST", "localhost", path, map[string]string{"shell": "powershell"}, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := u.console("POST", path, map[string]string{"shell": "bash"}); w.Code != 400 {
		t.Fatalf("shell desconocida: %d", w.Code)
	}
	oldDev, _ := u.processDevice("Caja vieja", "0.13.1")
	if w := u.console("POST", "/api/devices/"+oldDev.id+"/terminal", map[string]string{"shell": "cmd"}); w.Code != 409 {
		t.Fatalf("agente viejo: %d %s", w.Code, w.Body)
	}

	// Una terminal completa: orden al equipo, consola y equipo se unen, comandos y salida.
	id, cmd := u.openTerminal(dev.id, pc, "powershell")
	if url, _ := cmd["ws_url"].(string); url != "wss://127.0.0.1/ws/device/terminal" {
		t.Fatalf("ws_url: %v", cmd["ws_url"])
	}
	con, err := u.dialTerminalConsole(id)
	if err != nil {
		t.Fatal(err)
	}
	defer con.CloseNow()
	// Una segunda ventana de la misma terminal se cierra enseguida.
	if c2, err := u.dialTerminalConsole(id); err == nil {
		if _, _, err := c2.Read(u.ctx); err == nil {
			t.Fatal("segunda ventana de la misma terminal")
		}
	}
	ag, err := u.dialTerminalAgent(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer ag.CloseNow()
	if _, err := u.dialTerminalAgent(cmd); err == nil {
		t.Fatal("el token del equipo se usó dos veces")
	}
	if v := readJSONMsg(u.ctx, t, con); v["type"] != "ready" || v["shell"] != "powershell" || v["hostname"] != "PC-CAJA" {
		t.Fatalf("listo: %v", v)
	}
	writeJSONMsg(u, con, map[string]string{"type": "input", "data": "ipconfig /all"})
	writeJSONMsg(u, con, map[string]string{"type": "input", "data": "   "})
	if v := readJSONMsg(u.ctx, t, ag); v["type"] != "input" || v["data"] != "ipconfig /all" {
		t.Fatalf("al equipo: %v", v)
	}
	readJSONMsg(u.ctx, t, ag)
	writeJSONMsg(u, ag, map[string]string{"type": "output", "data": "Configuración IP de Windows\r\n"})
	writeJSONMsg(u, ag, map[string]string{"type": "prompt", "cwd": "C:\\Windows\\system32\x07"})
	if v := readJSONMsg(u.ctx, t, con); v["type"] != "output" || v["data"] != "Configuración IP de Windows\r\n" {
		t.Fatalf("salida: %v", v)
	}
	if v := readJSONMsg(u.ctx, t, con); v["type"] != "prompt" || v["cwd"] != `C:\Windows\system32` {
		t.Fatalf("prompt: %v", v)
	}
	writeJSONMsg(u, con, map[string]string{"type": "interrupt"})
	if v := readJSONMsg(u.ctx, t, ag); v["type"] != "interrupt" {
		t.Fatalf("interrupción: %v", v)
	}
	writeJSONMsg(u, ag, map[string]any{"type": "exit", "code": 0})
	if v := readJSONMsg(u.ctx, t, con); v["type"] != "exit" || v["code"] != float64(0) {
		t.Fatalf("fin: %v", v)
	}
	if v := readJSONMsg(u.ctx, t, con); v["type"] != "closed" || v["reason"] != terminal.ReasonExit {
		t.Fatalf("cerrada: %v", v)
	}
	if _, ok := u.svc.Terminals.Get(id); ok {
		t.Fatal("la terminal sigue abierta")
	}

	// Nadie se conecta: se cierra sola.
	idle, _ := u.openTerminal(dev.id, pc, "cmd")
	time.Sleep(cfg.AttachTimeout + 300*time.Millisecond)
	if _, ok := u.svc.Terminals.Get(idle); ok {
		t.Fatal("terminal sin conectar no se cerró")
	}

	// Mensaje inválido del equipo: se cierra.
	id3, cmd3 := u.openTerminal(dev.id, pc, "cmd")
	con3, _ := u.dialTerminalConsole(id3)
	defer con3.CloseNow()
	ag3, _ := u.dialTerminalAgent(cmd3)
	defer ag3.CloseNow()
	readJSONMsg(u.ctx, t, con3) // ready
	writeJSONMsg(u, ag3, map[string]any{"type": "output", "data": "x", "extra": 1})
	if v := readJSONMsg(u.ctx, t, con3); v["type"] != "closed" || v["reason"] != terminal.ReasonProtocol {
		t.Fatalf("mensaje inválido: %v", v)
	}

	// El equipo se desconecta de la presencia: se cierran sus terminales.
	id4, cmd4 := u.openTerminal(dev.id, pc, "powershell")
	con4, _ := u.dialTerminalConsole(id4)
	defer con4.CloseNow()
	ag4, _ := u.dialTerminalAgent(cmd4)
	defer ag4.CloseNow()
	readJSONMsg(u.ctx, t, con4) // ready
	pc.CloseNow()
	if v := readJSONMsg(u.ctx, t, con4); v["type"] != "closed" || v["reason"] != terminal.ReasonDeviceOffline {
		t.Fatalf("equipo desconectado: %v", v)
	}
	if w := u.console("POST", path, map[string]string{"shell": "cmd"}); w.Code != 409 {
		t.Fatalf("abrir con el equipo desconectado: %d", w.Code)
	}

	// Auditoría: apertura, el comando (sin salida) y el cierre.
	time.Sleep(100 * time.Millisecond)
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 500)
	var opened, commands int
	closed := map[string]bool{}
	for _, e := range evs {
		switch e.Type {
		case "terminal_opened":
			opened++
		case "terminal_command":
			commands++
			if e.Meta["command"] != "ipconfig /all" || e.Meta["terminal_id"] != id || e.Meta["hostname"] != "PC-CAJA" {
				t.Fatalf("comando auditado: %v", e.Meta)
			}
		case "terminal_closed":
			closed[e.Meta["reason"].(string)] = true
			if e.Meta["terminal_id"] == id && e.Meta["commands"] != float64(1) {
				t.Fatalf("cierre: %v", e.Meta)
			}
		}
		if strings.Contains(e.Type, "terminal") && strings.Contains(strings.Join(metaStrings(e.Meta), " "), "Configuración") {
			t.Fatal("la salida quedó en la auditoría")
		}
	}
	if opened != 4 || commands != 1 || !closed[terminal.ReasonExit] || !closed[terminal.ReasonTimeout] ||
		!closed[terminal.ReasonProtocol] || !closed[terminal.ReasonDeviceOffline] {
		t.Fatalf("auditoría: %d abiertas, %d comandos, cierres %v", opened, commands, closed)
	}
}

func metaStrings(m map[string]any) []string {
	var out []string
	for _, v := range m {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
