package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"soporte/server/internal/app"
)

type setupReq struct {
	Code     string `json:"code"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

// handleSetupStatus dice si falta crear el primer administrador.
func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := s.svc.SetupNeeded(r.Context())
	if err != nil {
		s.internalError(w, "instalación", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needed": needed})
}

func (s *Server) setupErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, app.ErrRateLimited):
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos, espera unos minutos")
	case errors.Is(err, app.ErrSetupClosed):
		writeErr(w, http.StatusGone, err.Error())
	case errors.Is(err, app.ErrSetupCode):
		writeErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, app.ErrSetupNoCode):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusBadRequest, err.Error())
	}
}

// handleSetupBegin valida el código de instalación y propone la clave TOTP.
func (s *Server) handleSetupBegin(w http.ResponseWriter, r *http.Request) {
	var req setupReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	secret, uri, err := s.svc.SetupBegin(r.Context(), s.loginLimits, req.Code, strings.ToLower(strings.TrimSpace(req.Username)), s.clientIP(r))
	if err != nil {
		s.setupErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, totpResp(secret, uri))
}

// handleSetupFinish crea el primer administrador.
func (s *Server) handleSetupFinish(w http.ResponseWriter, r *http.Request) {
	var req setupReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	err := s.svc.SetupFinish(r.Context(), s.loginLimits, req.Code, strings.ToLower(strings.TrimSpace(req.Username)),
		req.Name, req.Password, strings.TrimSpace(req.TOTP), s.clientIP(r))
	if err != nil {
		s.setupErr(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}
