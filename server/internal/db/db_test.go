package db_test

import (
	"context"
	"testing"

	"soporte/server/internal/db"
	"soporte/server/internal/dbtest"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

func TestMigrateUpDownUp(t *testing.T) {
	pool, _ := dbtest.NewWithURL(t, false)
	ctx := context.Background()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// Idempotente.
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema='public' AND table_name IN
		('operators','operator_sessions','support_sessions','agent_tickets','ws_tokens','audit_events')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 6 {
		t.Fatalf("tablas creadas: %d", n)
	}
	if err := db.MigrateDownAll(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
}

func TestWithPassword(t *testing.T) {
	got, err := db.WithPassword("postgres://soporte@postgres:5432/soporte?sslmode=disable", "p@ss/word")
	if err != nil {
		t.Fatal(err)
	}
	if got != "postgres://soporte:p%40ss%2Fword@postgres:5432/soporte?sslmode=disable" {
		t.Fatal(got)
	}
	same, _ := db.WithPassword("postgres://a:b@h/d", "x")
	if same != "postgres://a:b@h/d" {
		t.Fatal(same)
	}
}
