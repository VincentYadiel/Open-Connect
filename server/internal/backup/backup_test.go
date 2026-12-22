package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/db"
	"soporte/server/internal/dbtest"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var secrets = Secrets{Pepper: []byte("pimienta-de-prueba"), TOTPEncKey: bytes.Repeat([]byte{7}, 32), UpdateSigningKey: []byte("semilla")}

func TestEncryptDecrypt(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 3*chunkSize+5) // varios bloques
	in := Files{"a.txt": []byte("hola"), "db/grande": big}
	now := time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	enc, err := Encrypt(in, "una contraseña larga", now)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("hola")) {
		t.Fatal("el contenido va en claro")
	}
	if c, err := Created(enc); err != nil || !c.Equal(now) {
		t.Fatalf("fecha: %v %v", c, err)
	}
	out, created, err := Decrypt(enc, "una contraseña larga")
	if err != nil || !created.Equal(now) || string(out["a.txt"]) != "hola" || !bytes.Equal(out["db/grande"], big) {
		t.Fatalf("descifrar: %v", err)
	}
	if _, _, err := Decrypt(enc, "otra contraseña larga"); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("contraseña equivocada: %v", err)
	}
	// Cortado (sin el último bloque) o alterado: no se acepta.
	if _, _, err := Decrypt(enc[:len(enc)-chunkSize/2], "una contraseña larga"); err == nil {
		t.Fatal("aceptó un respaldo cortado")
	}
	bad := append([]byte{}, enc...)
	bad[len(bad)-10] ^= 1
	if _, _, err := Decrypt(bad, "una contraseña larga"); err == nil {
		t.Fatal("aceptó un respaldo alterado")
	}
	if _, _, err := Decrypt([]byte("PK\x03\x04"), "x"); !errors.Is(err, ErrNotBackup) {
		t.Fatal(err)
	}
	if _, err := Encrypt(in, "corta", now); err == nil {
		t.Fatal("aceptó una contraseña corta")
	}
}

func TestDumpRestore(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	now := time.Now()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO companies (name, created_at) VALUES ('Acme', $1), ('Beta', $1)`, now)
	exec(`INSERT INTO clients (company, name, created_at) VALUES ('Acme', 'Caja 1', $1), ('Beta', 'Caja ñ', $1)`, now)
	exec(`INSERT INTO settings (key, value, updated_at) VALUES ('x', '{"a":1}', $1)`, now)

	files, err := Dump(ctx, pool, "0.16.0", "ayuda.test", secrets)
	if err != nil {
		t.Fatal(err)
	}
	m, s, err := Read(files)
	if err != nil || m.SchemaVersion < 17 || string(s.Pepper) != "pimienta-de-prueba" || m.PublicHost != "ayuda.test" {
		t.Fatalf("manifiesto: %+v %v", m, err)
	}
	// Padres antes que hijos.
	pos := map[string]int{}
	for i, tb := range m.Tables {
		pos[tb] = i
	}
	if pos["companies"] > pos["clients"] || pos["operators"] > pos["support_sessions"] {
		t.Fatalf("orden: %v", m.Tables)
	}

	// Cambios después del respaldo, que la restauración tiene que deshacer.
	exec(`DELETE FROM clients WHERE name = 'Caja 1'`)
	exec(`INSERT INTO companies (name, created_at) VALUES ('Nueva', $1)`, now)
	if err := Restore(ctx, pool, files); err != nil {
		t.Fatal(err)
	}
	var names string
	if err := pool.QueryRow(ctx, `SELECT string_agg(name, ',' ORDER BY name) FROM clients`).Scan(&names); err != nil || names != "Caja 1,Caja ñ" {
		t.Fatalf("clientes: %q %v", names, err)
	}
	var companies int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM companies`).Scan(&companies)
	if companies != 2 {
		t.Fatalf("empresas: %d", companies)
	}
	// La secuencia sigue después del mayor id.
	exec(`INSERT INTO companies (name, created_at) VALUES ('Después', $1)`, now)
	var v int64
	_ = pool.QueryRow(ctx, `SELECT max(version_id) FROM goose_db_version WHERE is_applied`).Scan(&v)
	if latest, _ := db.LatestVersion(); v != latest {
		t.Fatalf("versión del esquema %d, se esperaba %d", v, latest)
	}
}

// Un respaldo de una versión anterior del esquema se restaura y se migra.
func TestRestoreOlderSchema(t *testing.T) {
	ctx := context.Background()
	old, _ := dbtest.NewWithURL(t, false)
	if err := db.MigrateTo(ctx, old, 14); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(ctx, `INSERT INTO clients (company, name, created_at) VALUES ('Vieja SA', 'PC-1', now())`); err != nil {
		t.Fatal(err)
	}
	files, err := Dump(ctx, old, "0.12.0", "ayuda.test", secrets)
	if err != nil {
		t.Fatal(err)
	}
	pool := dbtest.New(t)
	if err := Restore(ctx, pool, files); err != nil {
		t.Fatal(err)
	}
	// La migración 15 (empresas) corrió sobre los datos restaurados.
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM companies WHERE name = 'Vieja SA'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("empresas migradas: %d %v", n, err)
	}
	// Uno de una versión más nueva, no.
	m, _, _ := Read(files)
	m.SchemaVersion = 9999
	files["manifest.json"] = mustJSON(m)
	if err := Restore(ctx, pool, files); !errors.Is(err, ErrNewer) {
		t.Fatalf("más nuevo: %v", err)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
