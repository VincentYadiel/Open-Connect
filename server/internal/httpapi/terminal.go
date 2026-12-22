package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

type openTerminalReq struct {
	Shell string `json:"shell"`
}

// handleOpenTerminal abre una terminal en el equipo; la consola se conecta después a
// /ws/terminal/{id}.
func (s *Server) handleOpenTerminal(w http.ResponseWriter, r *http.Request) {
	var req openTerminalReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	id, err := s.svc.OpenTerminal(r.Context(), operatorFrom(r), r.PathValue("id"), req.Shell, s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrBadShell):
		writeErr(w, http.StatusBadRequest, "terminal desconocida (powershell o cmd)")
	case errors.Is(err, app.ErrDeviceRevoked):
		writeErr(w, http.StatusGone, "el equipo fue revocado")
	case errors.Is(err, app.ErrDeviceOffline):
		writeErr(w, http.StatusConflict, "el equipo no está en línea")
	case errors.Is(err, app.ErrAgentTooOld):
		writeErr(w, http.StatusConflict, "actualiza el agente a "+app.TerminalMinVersion+" o mayor para usar la terminal")
	case errors.Is(err, app.ErrTooManyTerminals):
		writeErr(w, http.StatusConflict, "ya hay demasiadas terminales abiertas en el equipo")
	case errors.Is(err, app.ErrNoTerminals):
		writeErr(w, http.StatusServiceUnavailable, "la terminal no está disponible en este servidor")
	case err != nil:
		s.internalError(w, "abrir terminal", err)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	}
}

// handleTerminalWS: la consola de una terminal. Cookie de operador + Origin exacto;
// solo el técnico que la abrió.
func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		writeErr(w, http.StatusForbidden, "origen no permitido")
		return
	}
	if s.svc.Terminals == nil {
		writeErr(w, http.StatusServiceUnavailable, "la terminal no está disponible en este servidor")
		return
	}
	op := operatorFrom(r)
	info, ok := s.svc.Terminals.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "la terminal no existe o ya se cerró")
		return
	}
	if info.OperatorID != op.ID {
		writeErr(w, http.StatusForbidden, "la terminal es de otro técnico")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.cfg.ConsoleHost}})
	if err != nil {
		return
	}
	_ = s.svc.Terminals.ServeConsole(conn, info.ID, op.ID)
}

// handleDeviceTerminalWS: el equipo se conecta con el token de la orden (un solo uso,
// en Authorization, nunca en la URL).
func (s *Server) handleDeviceTerminalWS(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || s.svc.Terminals == nil {
		writeErr(w, http.StatusUnauthorized, "falta el token")
		return
	}
	id, ok := s.svc.Terminals.TokenFor(strings.TrimSpace(tok))
	if !ok {
		writeErr(w, http.StatusUnauthorized, "token inválido o vencido")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.svc.Terminals.Close(id, "agent_closed")
		return
	}
	_ = s.svc.Terminals.ServeAgent(conn, id)
}
