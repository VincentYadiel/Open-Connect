package relay

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Ambos sentidos, compuerta de consentimiento y auditoría sin el contenido.
func TestClipboardBothWaysAndAudit(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s")
	readUntil(t, agent, "state", StateAgentConnected)

	// Antes del consentimiento, lo de la consola se descarta.
	send(t, console, map[string]any{"type": "clipboard", "text": "antes"})
	time.Sleep(100 * time.Millisecond)
	send(t, agent, map[string]any{"type": "consent", "granted": true})
	readUntil(t, agent, "state", StateActive)
	readUntil(t, console, "state", StateActive)

	send(t, console, map[string]any{"type": "clipboard_sync", "enabled": true})
	if got := readUntil(t, agent, "clipboard_sync", ""); got["enabled"] != true {
		t.Fatal(got)
	}
	send(t, console, map[string]any{"type": "clipboard", "text": "contraseña secreta"})
	if got := readUntil(t, agent, "clipboard", ""); got["text"] != "contraseña secreta" {
		t.Fatalf("el portapapeles previo al consentimiento no se descartó: %v", got)
	}
	send(t, agent, map[string]any{"type": "clipboard", "text": "línea 1\nlínea 2"})
	if got := readUntil(t, console, "clipboard", ""); got["text"] != "línea 1\nlínea 2" {
		t.Fatal(got)
	}
	time.Sleep(50 * time.Millisecond)
	if got := e.ev.fileTypes(); got != "clipboard_to_device,clipboard_from_device" {
		t.Fatalf("auditoría: %s", got)
	}
	e.ev.mu.Lock()
	defer e.ev.mu.Unlock()
	for _, f := range e.ev.files {
		if len(f.meta) != 1 || f.meta["bytes"] == nil {
			t.Fatalf("la auditoría debe tener solo el tamaño: %v", f.meta)
		}
	}
	if e.ev.files[0].meta["bytes"] != len("contraseña secreta") {
		t.Fatal(e.ev.files[0].meta)
	}
}

func TestClipboardRejectsBadMessages(t *testing.T) {
	big := strings.Repeat("a", MaxClipboardText+1)
	for name, m := range map[string]map[string]any{
		"demasiado largo": {"type": "clipboard", "text": big},
		"con NUL":         {"type": "clipboard", "text": "a\x00b"},
		"sin texto":       {"type": "clipboard"},
		"campo extra":     {"type": "clipboard", "text": "a", "html": "<b>"},
		"sync sin valor":  {"type": "clipboard_sync"},
	} {
		t.Run(name, func(t *testing.T) {
			// Como cualquier mensaje inválido de la consola: se cierra la consola y nada
			// llega al agente.
			e := newEnv(t, testConfig())
			agent, console := e.connectAndConsent("s")
			send(t, console, m)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for {
				if _, _, err := console.Read(ctx); err != nil {
					if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
						t.Fatalf("se esperaba rechazo: %v", err)
					}
					break
				}
			}
			if v := readUntil(t, agent, "state", ""); v["console"] != false {
				t.Fatal(v)
			}
		})
	}
	// El agente no puede encender ni apagar la sincronización.
	e := newEnv(t, testConfig())
	agent, _ := e.connectAndConsent("s")
	send(t, agent, map[string]any{"type": "clipboard_sync", "enabled": true})
	if r := e.ev.waitEnded(t); r != ReasonProtocol {
		t.Fatalf("razón %q", r)
	}
}

// Una ráfaga se corta: ni se reenvía ni llena la auditoría.
func TestClipboardRateLimit(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	for i := 0; i < clipboardBurst+5; i++ {
		send(t, console, map[string]any{"type": "clipboard", "text": "x"})
	}
	send(t, console, mouse(0.5, 0.5)) // marca: después de esto ya no viene nada del portapapeles
	got := 0
	for {
		v := readUntilAny(t, agent, "clipboard", "input")
		if v["type"] == "input" {
			break
		}
		got++
	}
	if got != clipboardBurst {
		t.Fatalf("reenviados %d, se esperaban %d", got, clipboardBurst)
	}
	if n := strings.Count(e.ev.fileTypes(), "clipboard_to_device"); n != clipboardBurst {
		t.Fatalf("auditados %d", n)
	}
}

// readUntilAny lee hasta un mensaje de texto de alguno de los tipos dados.
func readUntilAny(t *testing.T, c *websocket.Conn, types ...string) map[string]any {
	t.Helper()
	for i := 0; i < 100; i++ {
		m := read(t, c)
		if m.typ != websocket.MessageText {
			continue
		}
		v := m.json()
		for _, typ := range types {
			if v["type"] == typ {
				return v
			}
		}
	}
	t.Fatalf("no llegó ninguno de %v", types)
	return nil
}

func TestClipboardFromAgentBeforeConsentEndsSession(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s")
	readUntil(t, agent, "state", StateAgentConnected)
	send(t, agent, map[string]any{"type": "clipboard", "text": "x"})
	if r := e.ev.waitEnded(t); r != ReasonProtocol {
		t.Fatalf("razón %q", r)
	}
}
