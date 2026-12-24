package app_test

import (
	"testing"

	"soporte/server/internal/app"
)

// Igual que device::reinstall_message en el agente (reinstall_message_matches_server).
func TestReinstallMessage(t *testing.T) {
	if got := string(app.ReinstallMessage("TOK", "CLAVE")); got != "OpenConnect-device-reinstall-v1\nTOK\nCLAVE" {
		t.Fatalf("%q", got)
	}
}
