package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/backup"
)

func TestBackups(t *testing.T) {
	h := newHarness(t)
	h.cfg.BackupDir = t.TempDir()
	h.cfg.Pepper = bytes.Repeat([]byte("p"), 32)
	ck := h.login()
	admin := func(method, path string, body any) *httptest.ResponseRecorder {
		return h.do(method, "consola.test", path, body, withCookie(ck), withOrigin("https://consola.test"))
	}

	// Por defecto: sin configurar, carpeta del servidor disponible.
	w := admin("GET", "/api/backups/settings", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"local_dir":true`) {
		t.Fatalf("ajustes: %d %s", w.Code, w.Body)
	}
	if w := admin("POST", "/api/backups/run", nil); w.Code != 409 {
		t.Fatalf("sin configurar: %d", w.Code)
	}
	cfg := map[string]any{"enabled": true, "hour": 3, "keep": 2, "dest": map[string]any{"kind": "local"}, "password": "corta"}
	if w := admin("PUT", "/api/backups/settings", cfg); w.Code != 400 {
		t.Fatalf("contraseña corta: %d %s", w.Code, w.Body)
	}
	cfg["password"] = "la contraseña de los respaldos"
	w = admin("PUT", "/api/backups/settings", cfg)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"has_password":true`) || strings.Contains(w.Body.String(), "la contraseña de los") {
		t.Fatalf("guardar: %d %s", w.Code, w.Body)
	}
	// Sin cambiar la contraseña (vacía = la de antes).
	delete(cfg, "password")
	if w := admin("PUT", "/api/backups/settings", cfg); w.Code != 200 || !strings.Contains(w.Body.String(), `"has_password":true`) {
		t.Fatalf("guardar sin contraseña: %d %s", w.Code, w.Body)
	}
	if w := admin("POST", "/api/backups/test", cfg); w.Code != 200 {
		t.Fatalf("probar: %d %s", w.Code, w.Body)
	}

	// Respaldo, lista y descarga.
	w = admin("POST", "/api/backups/run", nil)
	var st struct {
		OK   bool
		Name string
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || !st.OK || !backup.ValidName(st.Name) {
		t.Fatalf("respaldo: %d %s", w.Code, w.Body)
	}
	w = admin("GET", "/api/backups/file/"+st.Name, nil)
	if w.Code != 200 || !bytes.HasPrefix(w.Body.Bytes(), []byte("OCBAK1\n")) {
		t.Fatalf("descarga: %d", w.Code)
	}
	file := w.Body.Bytes()
	// Retención: con keep=2, el tercero borra el primero.
	for i := 0; i < 2; i++ {
		h.clk.Advance(time.Minute)
		if w := admin("POST", "/api/backups/run", nil); w.Code != 200 {
			t.Fatalf("respaldo %d: %d %s", i, w.Code, w.Body)
		}
	}
	var list []backup.Entry
	w = admin("GET", "/api/backups", nil)
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 2 || list[1].Name == st.Name {
		t.Fatalf("lista: %s", w.Body)
	}

	// Algo cambia después; restaurar lo deshace y pide reiniciar.
	if w := admin("POST", "/api/companies", map[string]string{"name": "Después del respaldo"}); w.Code != 201 {
		t.Fatalf("empresa: %d %s", w.Code, w.Body)
	}
	restarted := false
	h.svc.AfterRestore = func() { restarted = true }
	if w := admin("POST", "/api/backups/restore", map[string]string{"name": list[0].Name, "password": "otra contraseña larga"}); w.Code != 400 {
		t.Fatalf("contraseña equivocada: %d %s", w.Code, w.Body)
	}
	w = admin("POST", "/api/backups/restore", map[string]string{"name": list[0].Name, "password": "la contraseña de los respaldos"})
	if w.Code != 200 || !restarted {
		t.Fatalf("restaurar: %d %s", w.Code, w.Body)
	}
	if cs, _ := h.svc.Store.ListCompanies(context.Background()); len(cs) != 0 {
		t.Fatalf("la empresa nueva siguió después de restaurar: %v", cs)
	}

	// Subido desde la consola: de este servidor sí; de otro (otras claves), no.
	upload := func(data []byte, password string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "respaldo.ocbak")
		fw.Write(data)
		mw.WriteField("password", password)
		mw.Close()
		r := httptest.NewRequest("POST", "/api/backups/restore", &body)
		r.Host = "consola.test"
		r.Header.Set("Content-Type", mw.FormDataContentType())
		withCookie(ck)(r)
		withOrigin("https://consola.test")(r)
		rec := httptest.NewRecorder()
		h.h.ServeHTTP(rec, r)
		return rec
	}
	ck = h.login() // la restauración volvió la base al momento del respaldo (antes de este inicio de sesión)
	if w := upload(file, "la contraseña de los respaldos"); w.Code != 200 {
		t.Fatalf("subido: %d %s", w.Code, w.Body)
	}
	ck = h.login()
	files, _, _ := backup.Decrypt(file, "la contraseña de los respaldos")
	other := backup.Secrets{Pepper: []byte("otra pimienta"), TOTPEncKey: bytes.Repeat([]byte{9}, 32)}
	sj, _ := json.Marshal(other)
	files["secrets.json"] = sj
	foreign, _ := backup.Encrypt(files, "la contraseña de los respaldos", time.Now())
	if w := upload(foreign, "la contraseña de los respaldos"); w.Code != 409 || !strings.Contains(w.Body.String(), "otro servidor") {
		t.Fatalf("de otro servidor: %d %s", w.Code, w.Body)
	}
	if w := upload([]byte("no es un respaldo"), "x"); w.Code != 400 {
		t.Fatalf("basura: %d", w.Code)
	}

	// Automático: a la hora configurada (3 UTC) se hace uno solo.
	h.clk.Advance(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC).Sub(h.clk.Now()))
	before, _ := h.svc.ListBackups(context.Background())
	h.svc.BackupTick(context.Background())
	h.svc.BackupTick(context.Background()) // la segunda no repite
	after, _ := h.svc.ListBackups(context.Background())
	if len(before) != 2 || len(after) != 2 || after[0].Name != backup.FileName(h.clk.Now()) {
		t.Fatalf("automático: antes %v, después %v", before, after)
	}
}
