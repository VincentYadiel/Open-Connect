package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"soporte/server/internal/store"
	"soporte/server/internal/terminal"
)

// TerminalMinVersion es la primera versión del agente con terminal remota.
const TerminalMinVersion = "0.15.0"

// Errores de la terminal.
var (
	ErrBadShell         = errors.New("terminal desconocida")
	ErrTooManyTerminals = errors.New("ya hay demasiadas terminales abiertas en el equipo")
	ErrNoTerminals      = errors.New("la terminal no está disponible en este servidor")
)

// TerminalMsg es la orden de abrir una terminal que recibe el servicio del equipo.
type TerminalMsg struct {
	Type     string `json:"type"` // "terminal"
	ID       string `json:"id"`
	WSURL    string `json:"ws_url"`
	WSToken  string `json:"ws_token"`
	Shell    string `json:"shell"` // powershell | cmd
	Operator string `json:"operator"`
}

// OpenTerminal abre una terminal (PowerShell o CMD, como SYSTEM) en el equipo y
// devuelve su id: la consola se conecta a /ws/terminal/{id}. La pueden abrir
// administradores y técnicos (decisión del usuario, 2026-12-21); el cliente no ve
// nada. Cada comando queda en la auditoría (sin la salida).
func (s *Service) OpenTerminal(ctx context.Context, op *store.Operator, deviceID, shell, ip string) (string, error) {
	if s.Terminals == nil {
		return "", ErrNoTerminals
	}
	if shell != "powershell" && shell != "cmd" {
		return "", ErrBadShell
	}
	dev, err := s.Store.Device(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if dev.RevokedAt != nil {
		return "", ErrDeviceRevoked
	}
	if s.Presence == nil || !s.Presence.Online(dev.ID) {
		return "", ErrDeviceOffline
	}
	if dev.AgentVersion == nil || !versionAtLeast(*dev.AgentVersion, TerminalMinVersion) {
		return "", ErrAgentTooOld
	}
	id, tok, err := s.Terminals.Open(terminal.Info{DeviceID: dev.ID, Hostname: dev.Hostname, Shell: shell,
		OperatorID: op.ID, Operator: op.Username})
	if errors.Is(err, terminal.ErrTooMany) {
		return "", ErrTooManyTerminals
	}
	if err != nil {
		return "", err
	}
	url := strings.TrimSuffix(s.Cfg.AgentWSURLFor(s.deviceHost(dev.ID)), "/ws/agent") + "/ws/device/terminal"
	msg := TerminalMsg{Type: "terminal", ID: id, WSURL: url, WSToken: tok, Shell: shell, Operator: op.Name()}
	if !s.Presence.Send(dev.ID, msg) {
		s.Terminals.Close(id, terminal.ReasonDeviceOffline)
		return "", ErrDeviceOffline
	}
	s.audit(ctx, store.AuditEvent{Type: "terminal_opened", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"device_id": dev.ID, "hostname": dev.Hostname, "terminal_id": id, "shell": shell}})
	return id, nil
}

// TerminalEvents audita lo que pasa en las terminales.
type TerminalEvents struct{ S *Service }

var _ terminal.Events = TerminalEvents{}

// Command audita un comando (sin la salida).
func (e TerminalEvents) Command(t terminal.Info, command string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opID := t.OperatorID
	e.S.audit(ctx, store.AuditEvent{Type: "terminal_command", Actor: "operator:" + t.Operator, OperatorID: &opID,
		Meta: map[string]any{"device_id": t.DeviceID, "hostname": t.Hostname, "terminal_id": t.ID, "command": command}})
}

// Closed audita el cierre, con cuántos comandos se mandaron y cuánto duró.
func (e TerminalEvents) Closed(t terminal.Info, commands int, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opID := t.OperatorID
	e.S.audit(ctx, store.AuditEvent{Type: "terminal_closed", Actor: "operator:" + t.Operator, OperatorID: &opID,
		Meta: map[string]any{"device_id": t.DeviceID, "hostname": t.Hostname, "terminal_id": t.ID, "commands": commands,
			"seconds": int(time.Since(t.Opened).Seconds()), "reason": reason}})
}
