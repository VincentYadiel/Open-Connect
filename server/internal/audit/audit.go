// Package audit guarda eventos de auditoría (solo metadatos) en Postgres.
//
// Qué se guarda: momento, tipo, actor, operador, sesión, IP y metadatos JSON.
// Qué no: códigos, tickets, tokens, contraseñas, TOTP ni cookies. Las claves de
// metadatos con nombres sensibles se descartan antes de guardar, por si algún
// llamador se equivoca.
package audit

import (
	"context"
	"log/slog"
	"time"
	"unicode/utf8"

	"soporte/server/internal/logging"
	"soporte/server/internal/store"
)

const (
	maxMetaKeys   = 16
	maxStringRune = 260 // MAX_PATH de Windows: las rutas de archivos entran completas
)

// Writer es lo que necesita el auditor de la base de datos.
type Writer interface {
	InsertAudit(ctx context.Context, e store.AuditEvent) error
}

// DB escribe eventos en la base. Un fallo de auditoría no rompe la operación,
// pero queda en el log como error.
type DB struct {
	W   Writer
	Log *slog.Logger
}

// Record guarda el evento con un contexto propio (el de la petición puede haberse
// cancelado ya, por ejemplo al cerrarse un WebSocket).
func (a *DB) Record(_ context.Context, e store.AuditEvent) {
	e.Meta = Sanitize(e.Meta)
	if e.IP != nil && len(*e.IP) > 64 {
		ip := (*e.IP)[:64]
		e.IP = &ip
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.W.InsertAudit(ctx, e); err != nil && a.Log != nil {
		a.Log.Error("auditoría", "type", e.Type, "err", err)
	}
}

// Sanitize descarta claves sensibles, limita la cantidad de claves y el largo de
// los textos, y solo deja valores escalares.
func Sanitize(meta map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range meta {
		if len(out) >= maxMetaKeys {
			break
		}
		if logging.IsSensitiveKey(k) || len(k) > 32 {
			continue
		}
		switch x := v.(type) {
		case string:
			out[k] = truncate(x)
		case int, int32, int64, float64, bool:
			out[k] = x
		}
	}
	return out
}

func truncate(s string) string {
	if !utf8.ValidString(s) {
		return "(no utf-8)"
	}
	if utf8.RuneCountInString(s) <= maxStringRune {
		return s
	}
	return string([]rune(s)[:maxStringRune]) + "…"
}
