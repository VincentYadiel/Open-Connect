package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"

	"soporte/server/internal/store"
)

// Eliminar una PC: revoca su equipo (cierra la presencia), termina sus códigos sin
// usar, invalida sus instaladores, la saca de las listas y deja el historial.
func TestDeleteClient(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	id := u.newClient("Recepción")
	dev, w := u.enroll(u.installer(id))
	if w.Code != 201 {
		t.Fatalf("inscripción: %d %s", w.Code, w.Body)
	}
	conn, err := u.dialDevice(dev.id, dev.sign("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	u.waitOnline(dev.id, true)

	// Un código sin usar y un instalador sin usar de esa PC.
	w = u.console("POST", "/api/sessions", map[string]any{"client_id": id})
	if w.Code != 201 {
		t.Fatalf("código: %d %s", w.Code, w.Body)
	}
	var cs createdSession
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	pendingToken := u.installer(id)

	// Sin Origin: no. Inexistente: 404.
	if w := u.do("DELETE", "localhost", fmt.Sprintf("/api/clients/%d", id), nil, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := u.console("DELETE", "/api/clients/99999", nil); w.Code != 404 {
		t.Fatalf("inexistente: %d", w.Code)
	}
	if w := u.console("DELETE", fmt.Sprintf("/api/clients/%d", id), nil); w.Code != 204 {
		t.Fatalf("eliminar: %d %s", w.Code, w.Body)
	}

	// La presencia se corta y el equipo queda revocado.
	if _, _, err := conn.Read(u.ctx); err == nil {
		t.Fatal("la presencia siguió abierta")
	}
	if d, err := u.svc.Store.Device(u.ctx, dev.id); err != nil || d.RevokedAt == nil {
		t.Fatalf("equipo: %+v %v", d, err)
	}
	if _, err := u.dialDevice(dev.id, dev.sign("127.0.0.1")); err == nil {
		t.Fatal("el equipo de una PC eliminada se conectó")
	}
	// Desaparece de PCs y equipos; ya no se la puede editar ni pedirle códigos.
	var clients []store.Client
	_ = json.Unmarshal(u.console("GET", "/api/clients", nil).Body.Bytes(), &clients)
	if len(clients) != 0 {
		t.Fatalf("PCs: %+v", clients)
	}
	if l := u.devices(); len(l) != 0 {
		t.Fatalf("equipos: %+v", l)
	}
	if w := u.console("PUT", fmt.Sprintf("/api/clients/%d", id), map[string]string{"name": "X"}); w.Code != 404 {
		t.Fatalf("editar eliminada: %d", w.Code)
	}
	if w := u.console("POST", "/api/sessions", map[string]any{"client_id": id}); w.Code != 400 {
		t.Fatalf("código para eliminada: %d", w.Code)
	}
	if w := u.console("POST", fmt.Sprintf("/api/clients/%d/installer", id), nil); w.Code != 404 {
		t.Fatalf("instalador para eliminada: %d", w.Code)
	}
	if w := u.console("DELETE", fmt.Sprintf("/api/clients/%d", id), nil); w.Code != 404 {
		t.Fatalf("eliminar dos veces: %d", w.Code)
	}
	// El instalador que ya estaba descargado deja de servir.
	if _, w := u.enroll(pendingToken); w.Code == 201 {
		t.Fatal("el instalador de una PC eliminada sirvió")
	}
	// El historial queda: el código pendiente terminó y la sesión se marca como eliminada.
	var sessions []store.SupportSession
	_ = json.Unmarshal(u.console("GET", "/api/sessions", nil).Body.Bytes(), &sessions)
	if len(sessions) != 1 || sessions[0].ID != cs.ID || sessions[0].State != "ended" || !sessions[0].ClientDeleted ||
		sessions[0].ClientName == nil || *sessions[0].ClientName != "Recepción" {
		t.Fatalf("historial: %+v", sessions)
	}
	// El nombre queda libre.
	if id2 := u.newClient("Recepción"); id2 == id {
		t.Fatal("reusó el id")
	}
	// Auditoría.
	var evs []store.AuditEvent
	_ = json.Unmarshal(u.console("GET", "/api/audit", nil).Body.Bytes(), &evs)
	found := false
	for _, e := range evs {
		if e.Type == "client_deleted" && e.Meta["name"] == "Recepción" && e.Meta["devices_revoked"] == float64(1) {
			found = true
		}
	}
	if !found {
		t.Fatal("falta client_deleted en la auditoría")
	}
}
