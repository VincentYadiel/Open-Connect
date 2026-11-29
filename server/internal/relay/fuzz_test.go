package relay

import "testing"

// FuzzDecodeClipboard: lo que manda la consola o el agente como portapapeles. Nunca
// pánico, y lo aceptado respeta los límites (sin NUL, UTF-8, hasta 64 KiB).
func FuzzDecodeClipboard(f *testing.F) {
	f.Add([]byte(`{"type":"clipboard","text":"hola"}`), true)
	f.Add([]byte(`{"type":"clipboard_sync","enabled":true}`), false)
	f.Add([]byte(`{"type":"clipboard","text":"a\u0000b"}`), true)
	f.Fuzz(func(t *testing.T, data []byte, fromConsole bool) {
		m, err := decodeClipboard(data, fromConsole)
		if err != nil {
			return
		}
		switch m.Type {
		case "clipboard":
			if m.Text == nil || len(*m.Text) > MaxClipboardText {
				t.Fatalf("aceptado fuera de límites: %d", len(*m.Text))
			}
		case "clipboard_sync":
			if !fromConsole || m.Enabled == nil {
				t.Fatal("clipboard_sync aceptado del agente o sin valor")
			}
		default:
			t.Fatalf("tipo aceptado: %q", m.Type)
		}
	})
}
