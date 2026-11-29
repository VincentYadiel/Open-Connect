package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

// handleAgentWS: el token WS (30 s, un solo uso) llega en Authorization: Bearer,
// nunca en la URL. Se valida antes del upgrade.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		writeErr(w, http.StatusUnauthorized, "falta el token")
		return
	}
	id, err := s.svc.ConsumeWSToken(r.Context(), strings.TrimSpace(tok))
	if errors.Is(err, app.ErrInvalidTicket) {
		writeErr(w, http.StatusUnauthorized, "token inválido o vencido")
		return
	}
	if err != nil {
		s.internalError(w, "token ws", err)
		return
	}
	// Un navegador no puede poner Authorization en un WebSocket; si trae Origin,
	// Accept exige que coincida con el host.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	_ = s.svc.Relay.ServeAgent(conn, id)
}

// handleConsoleWS: cookie de operador + Origin exacto de la consola.
func (s *Server) handleConsoleWS(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		writeErr(w, http.StatusForbidden, "origen no permitido")
		return
	}
	op := operatorFrom(r)
	ss, err := s.svc.Store.Session(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "no existe")
		return
	}
	if err != nil {
		s.internalError(w, "sesión", err)
		return
	}
	if ss.CreatedBy != op.ID {
		writeErr(w, http.StatusForbidden, "la sesión es de otro operador")
		return
	}
	if ss.State == store.StateEnded || ss.State == store.StateExpired {
		writeErr(w, http.StatusGone, "la sesión terminó")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.cfg.ConsoleHost}})
	if err != nil {
		return
	}
	_ = s.svc.Relay.ServeConsole(conn, ss.ID, op.ID, op.Username, op.Name())
}

func (s *Server) handleEndSession(w http.ResponseWriter, r *http.Request) {
	op := operatorFrom(r)
	err := s.svc.EndSession(r.Context(), op, r.PathValue("id"), s.clientIP(r))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "no existe o ya terminó")
		return
	}
	if err != nil {
		s.internalError(w, "terminar sesión", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
