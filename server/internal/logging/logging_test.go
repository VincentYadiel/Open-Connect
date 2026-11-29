package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactsSensitiveFields(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelDebug)
	log.With("ws_token", "tok-123").Info("hola",
		"code", "482913",
		"password", "hunter2",
		"username", "vincent",
		slog.Group("req", "Authorization", "Bearer abc", "path", "/api/x"),
	)
	out := buf.String()
	for _, leak := range []string{"482913", "hunter2", "tok-123", "Bearer abc"} {
		if strings.Contains(out, leak) {
			t.Fatalf("se filtró %q en %s", leak, out)
		}
	}
	for _, keep := range []string{"vincent", "/api/x", Redacted} {
		if !strings.Contains(out, keep) {
			t.Fatalf("falta %q en %s", keep, out)
		}
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for _, k := range []string{"TOTP", "agent_ticket", "pepper", "Cookie", "code_hmac"} {
		if !IsSensitiveKey(k) {
			t.Errorf("%s debería ser sensible", k)
		}
	}
	for _, k := range []string{"username", "session_id", "ip", "hostname"} {
		if IsSensitiveKey(k) {
			t.Errorf("%s no debería ser sensible", k)
		}
	}
}
