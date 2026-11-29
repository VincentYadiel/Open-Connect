package httpapi

import (
	"fmt"
	"testing"
)

// Mudanza de dominio: un equipo conectado por el nombre viejo recibe «move» con el
// nombre nuevo, la consola lo marca y las órdenes usan el nombre por el que está.
func TestDeviceMoveRequested(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	id := u.newClient("Recepción")
	dev, w := u.enroll(u.installer(id))
	if w.Code != 201 {
		t.Fatalf("inscripción: %d", w.Code)
	}
	// Se cambia el nombre de la ayuda; el viejo (127.0.0.1) queda como alias.
	u.cfg.PublicHost = "ayuda-nueva.test"
	u.cfg.PublicHostAliases = []string{"127.0.0.1"}

	conn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	m := readJSONMsg(u.ctx, t, conn)
	if m["type"] != "move" || m["server"] != "https://ayuda-nueva.test" {
		t.Fatalf("mudanza: %v", m)
	}
	u.waitOnline(dev.id, true)
	l := u.devices()
	if len(l) != 1 || !l[0].Moving || l[0].LastHost != "127.0.0.1" {
		t.Fatalf("consola: %+v", l[0])
	}
	// Conectar: la orden va al nombre por el que está conectado.
	if w := u.console("POST", fmt.Sprintf("/api/devices/%s/connect", dev.id), nil); w.Code != 200 && w.Code != 201 {
		t.Fatalf("conectar: %d %s", w.Code, w.Body)
	}
	m = readJSONMsg(u.ctx, t, conn)
	if m["type"] != "connect" || m["ws_url"] != "wss://127.0.0.1/ws/agent" {
		t.Fatalf("orden: %v", m)
	}
	// Firmar con el nombre nuevo por la conexión vieja no sirve (la firma cubre el
	// nombre por el que se conectó).
	if _, err := u.dialDevice(dev.id, dev.sign("ayuda-nueva.test")); err == nil {
		t.Fatal("aceptó una firma de otro nombre")
	}
	// La ayuda sigue respondiendo por el nombre viejo.
	if w := u.do("GET", "127.0.0.1", "/", nil); w.Code != 200 {
		t.Fatalf("ayuda por el nombre viejo: %d", w.Code)
	}
}
