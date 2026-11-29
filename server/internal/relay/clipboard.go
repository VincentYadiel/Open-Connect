package relay

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Portapapeles de texto en ambos sentidos (decisión del usuario, 2026-11-29): lo que
// copia el técnico se pega en el equipo y lo que copia el usuario del equipo le llega
// al técnico, mientras la consola tenga la sincronización encendida. La auditoría
// registra la dirección y el tamaño, nunca el contenido (puede ser una contraseña).
const (
	// MaxClipboardText es el tamaño máximo del texto (bytes UTF-8).
	MaxClipboardText = 64 << 10
	// MaxClipboardMsg es el tamaño máximo del mensaje JSON (con los escapes).
	MaxClipboardMsg = 200 << 10
	clipboardBurst  = 20
	clipboardWindow = 10 * time.Second
)

// ClipboardMsg: {"type":"clipboard","text":…} en ambos sentidos y
// {"type":"clipboard_sync","enabled":…} de la consola al agente.
type ClipboardMsg struct {
	Type    string  `json:"type"`
	Text    *string `json:"text,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

func isClipboard(mtype string) bool { return mtype == "clipboard" || mtype == "clipboard_sync" }

// decodeClipboard valida el esquema; clipboard_sync solo puede venir de la consola.
func decodeClipboard(data []byte, fromConsole bool) (ClipboardMsg, error) {
	var m ClipboardMsg
	if len(data) > MaxClipboardMsg {
		return m, errors.New("portapapeles demasiado grande")
	}
	if err := strictUnmarshal(data, &m); err != nil {
		return m, err
	}
	switch m.Type {
	case "clipboard":
		if m.Text == nil || m.Enabled != nil || len(*m.Text) > MaxClipboardText ||
			!utf8.ValidString(*m.Text) || strings.ContainsRune(*m.Text, 0) {
			return m, errors.New("portapapeles inválido")
		}
	case "clipboard_sync":
		if !fromConsole || m.Enabled == nil || m.Text != nil {
			return m, errors.New("clipboard_sync inválido")
		}
	default:
		return m, errors.New("tipo de portapapeles desconocido")
	}
	return m, nil
}

// clipRate limita los mensajes de portapapeles de un sentido (lo que pase de la
// ráfaga se descarta: ni se reenvía ni se audita).
type clipRate struct {
	mu    sync.Mutex
	start time.Time
	n     int
}

func (c *clipRate) allow(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.start) > clipboardWindow {
		c.start, c.n = now, 0
	}
	c.n++
	return c.n <= clipboardBurst
}

// clipboardFromConsole reenvía al agente lo que mandó la consola (ya validado).
func (h *hub) clipboardFromConsole(p *peer, m ClipboardMsg) {
	h.mu.Lock()
	agent := h.agent
	h.mu.Unlock()
	if m.Type == "clipboard_sync" {
		h.sendTo(agent, m)
		return
	}
	if agent == nil || !h.clipToDevice.allow(time.Now()) {
		return
	}
	h.sendTo(agent, m)
	h.r.ev.FileEvent(context.Background(), h.id, p.opID, p.op, "clipboard_to_device",
		map[string]any{"bytes": len(*m.Text)})
}

// clipboardFromAgent reenvía a la consola lo que copió el usuario del equipo.
func (h *hub) clipboardFromAgent(m ClipboardMsg) {
	h.mu.Lock()
	console := h.console
	h.mu.Unlock()
	if console == nil || !h.clipFromDevice.allow(time.Now()) {
		return
	}
	h.sendTo(console, m)
	h.r.ev.FileEvent(context.Background(), h.id, console.opID, console.op, "clipboard_from_device",
		map[string]any{"bytes": len(*m.Text)})
}
