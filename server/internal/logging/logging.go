// Package logging configura slog con un filtro que redacta campos sensibles.
package logging

import (
	"context"
	"io"
	"log/slog"
	"strings"
)

// Redacted es el valor que reemplaza a los campos sensibles.
const Redacted = "[REDACTADO]"

// sensitive contiene fragmentos de nombres de clave que nunca deben registrarse.
var sensitive = []string{
	"password", "passwd", "contraseña", "secret", "totp", "otp", "token", "ticket",
	"code", "codigo", "código", "cookie", "authorization", "pepper", "key", "hash",
}

// IsSensitiveKey indica si un nombre de campo debe redactarse.
func IsSensitiveKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range sensitive {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// New crea un logger JSON con redacción.
func New(w io.Writer, level slog.Level) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: replace})
	return slog.New(&redactHandler{h})
}

func replace(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && (a.Key == slog.TimeKey || a.Key == slog.LevelKey || a.Key == slog.MessageKey || a.Key == slog.SourceKey) {
		return a
	}
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	return a
}

// redactHandler también redacta atributos dentro de grupos agregados con With/WithGroup
// (ReplaceAttr ya cubre esos casos en el JSONHandler, pero esta capa protege los
// slog.Group pasados como valor, que ReplaceAttr no expande en claves sensibles).
type redactHandler struct{ slog.Handler }

func (h *redactHandler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(redactAttr(a))
		return true
	})
	return h.Handler.Handle(ctx, nr)
}

func (h *redactHandler) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = redactAttr(a)
	}
	return &redactHandler{h.Handler.WithAttrs(out)}
}

func (h *redactHandler) WithGroup(name string) slog.Handler {
	return &redactHandler{h.Handler.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	if a.Value.Kind() == slog.KindGroup {
		attrs := a.Value.Group()
		out := make([]slog.Attr, len(attrs))
		for i, g := range attrs {
			out[i] = redactAttr(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	}
	return a
}
