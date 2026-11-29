package audit

import (
	"context"
	"strings"
	"testing"

	"soporte/server/internal/store"
)

func TestSanitize(t *testing.T) {
	in := map[string]any{
		"reason": "no_match", "duration_s": 42, "hostname": "PC-1",
		"code": "123456", "ticket": "abc", "ws_token": "x", "password": "p", "totp": "1",
		"nested":   map[string]any{"a": 1},
		"largo":    strings.Repeat("á", 500),
		"username": "admin",
	}
	out := Sanitize(in)
	for _, k := range []string{"code", "ticket", "ws_token", "password", "totp", "nested"} {
		if _, ok := out[k]; ok {
			t.Errorf("%s no debía guardarse", k)
		}
	}
	if out["reason"] != "no_match" || out["duration_s"] != 42 || out["username"] != "admin" {
		t.Fatal(out)
	}
	if n := len([]rune(out["largo"].(string))); n != 261 {
		t.Fatalf("no se truncó: %d", n)
	}
}

type memWriter struct{ evs []store.AuditEvent }

func (m *memWriter) InsertAudit(_ context.Context, e store.AuditEvent) error {
	m.evs = append(m.evs, e)
	return nil
}

func TestRecordSanitizes(t *testing.T) {
	w := &memWriter{}
	a := &DB{W: w}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // aunque el contexto de la petición esté cancelado, se guarda
	a.Record(ctx, store.AuditEvent{Type: "x", Actor: "y", Meta: map[string]any{"code": "1", "ok": true}})
	if len(w.evs) != 1 || len(w.evs[0].Meta) != 1 {
		t.Fatal(w.evs)
	}
}
