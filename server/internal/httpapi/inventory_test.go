package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
)

const okInventory = `{"type":"inventory_result","req":%v,"inventory":{"os":"Windows 11 Pro","os_version":"24H2",` +
	`"os_build":"26100.2605","model":"Dell Inc. Latitude 5420","cpu":"Intel(R) Core(TM) i5","cores":8,"ram":17179869184,` +
	`"disks":[{"drive":"C:","total":256000000000,"free":100000000000}],` +
	`"antivirus":[{"name":"Windows Defender","enabled":true,"up_to_date":true}],"boot":1766300000000,"local_ip":"192.168.1.20"}}`

func TestInventoryAndServices(t *testing.T) {
	u := newUnattended(t)
	old := app.InventoryTimeout
	app.InventoryTimeout = time.Second
	t.Cleanup(func() { app.InventoryTimeout = old })

	oldDev, _ := u.processDevice("Caja vieja", "0.15.0")
	if w := u.console("POST", "/api/devices/"+oldDev.id+"/inventory", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "0.16.0") {
		t.Fatalf("agente viejo: %d %s", w.Code, w.Body)
	}

	dev, c := u.processDevice("Caja inventario", "0.16.0")
	// Al reportar la versión nueva no se pide solo (eso pasa al conectarse): se pide a mano.
	ch := u.async("POST", "/api/devices/"+dev.id+"/inventory", nil)
	reply(u, c, "inventory", func(req float64) string { return fmt.Sprintf(okInventory, req) })
	w := <-ch
	var d struct {
		Inventory   app.Inventory `json:"inventory"`
		InventoryAt *string       `json:"inventory_at"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Inventory.OS != "Windows 11 Pro" ||
		d.Inventory.Disks[0].Free != 100000000000 || d.Inventory.LocalIP != "192.168.1.20" || d.InventoryAt == nil {
		t.Fatalf("inventario: %d %s", w.Code, w.Body)
	}
	// Queda guardado: la lista de equipos lo trae aunque el equipo se desconecte.
	found := false
	for _, x := range u.devices() {
		if x.ID == dev.id && strings.Contains(string(x.Inventory), "Latitude") {
			found = true
		}
	}
	if !found {
		t.Fatal("el inventario no quedó en el equipo")
	}

	// Respuestas inválidas: 422 y no se guarda.
	for _, bad := range []string{
		`{"type":"inventory_result","req":%v,"inventory":{"os":"x","os_version":"","os_build":"","model":"","cpu":"","cores":1,"ram":1,"disks":[{"drive":"C:","total":1,"free":5}],"antivirus":[],"boot":0,"local_ip":""}}`,
		`{"type":"inventory_result","req":%v,"inventory":{"os":"x","os_version":"","os_build":"","model":"","cpu":"","cores":1,"ram":1,"disks":[],"antivirus":[],"boot":0,"local_ip":"no-es-ip"}}`,
		`{"type":"inventory_result","req":%v,"error":"sin permiso"}`,
	} {
		ch := u.async("POST", "/api/devices/"+dev.id+"/inventory", nil)
		reply(u, c, "inventory", func(req float64) string { return fmt.Sprintf(bad, req) })
		if w := <-ch; w.Code != 422 {
			t.Fatalf("inventario inválido %s: %d", bad, w.Code)
		}
	}

	// Servicios: lista y acciones (técnicos también), con auditoría.
	ch = u.async("GET", "/api/devices/"+dev.id+"/services", nil)
	reply(u, c, "services", func(req float64) string {
		return fmt.Sprintf(`{"type":"services_result","req":%v,"services":[{"name":"Spooler","display":"Cola de impresión",`+
			`"state":"running","start":"auto","pid":1234},{"name":"Fax","display":"Fax","state":"stopped","start":"disabled","pid":0}]}`, req)
	})
	var list []app.WinService
	if w := <-ch; w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 2 || list[0].Display != "Cola de impresión" {
		t.Fatalf("servicios: %d %s", w.Code, w.Body)
	}
	path := "/api/devices/" + dev.id + "/services"
	if w := u.do("POST", "localhost", path, map[string]string{"name": "Spooler", "action": "restart"}, withCookie(u.cookie)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := u.console("POST", path, map[string]string{"name": "Spooler", "action": "delete"}); w.Code != 400 {
		t.Fatalf("acción inválida: %d", w.Code)
	}
	if w := u.console("POST", path, map[string]string{"name": `a\b`, "action": "stop"}); w.Code != 400 {
		t.Fatalf("nombre inválido: %d", w.Code)
	}
	ch = u.async("POST", path, map[string]string{"name": "Spooler", "action": "restart"})
	v := reply(u, c, "service", func(req float64) string {
		return fmt.Sprintf(`{"type":"service_result","req":%v,"ok":true,"state":"running"}`, req)
	})
	if v["name"] != "Spooler" || v["action"] != "restart" {
		t.Fatalf("orden: %v", v)
	}
	if w := <-ch; w.Code != 200 || !strings.Contains(w.Body.String(), "running") {
		t.Fatalf("reiniciar: %d %s", w.Code, w.Body)
	}
	ch = u.async("POST", path, map[string]string{"name": "OpenConnect", "action": "stop"})
	reply(u, c, "service", func(req float64) string {
		return fmt.Sprintf(`{"type":"service_result","req":%v,"ok":false,"reason":"protected"}`, req)
	})
	if w := <-ch; w.Code != 403 || !strings.Contains(w.Body.String(), "Open Connect") {
		t.Fatalf("protegido: %d %s", w.Code, w.Body)
	}
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 200)
	var ok, failed int
	for _, e := range evs {
		switch e.Type {
		case "service_action":
			ok++
			if e.Meta["service"] != "Spooler" || e.Meta["action"] != "restart" || e.Meta["state"] != "running" {
				t.Fatalf("auditoría: %v", e.Meta)
			}
		case "service_action_failed":
			failed++
		}
	}
	if ok != 1 || failed != 1 {
		t.Fatalf("auditoría: %d bien, %d mal", ok, failed)
	}
}
