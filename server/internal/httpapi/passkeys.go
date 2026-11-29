package httpapi

import (
	"encoding/json"
	"net/http"
)

// Passkeys: login con contraseña + passkey y gestión desde la propia cuenta.

// maxPasskeyBody: la respuesta de registro puede traer certificados de atestación.
const maxPasskeyBody = 64 << 10

type passkeyBeginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	var req passkeyBeginReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ch, err := s.svc.BeginPasskeyLogin(r.Context(), s.loginLimits, req.Username, req.Password, s.clientIP(r), r.UserAgent())
	if err != nil {
		s.loginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

type passkeyFinishReq struct {
	Ticket     string          `json:"ticket"`
	Credential json.RawMessage `json:"credential"`
}

func (s *Server) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var req passkeyFinishReq
	if err := readJSONLimit(w, r, &req, maxPasskeyBody); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.svc.FinishPasskeyLogin(r.Context(), s.loginLimits, req.Ticket, req.Credential, s.clientIP(r), r.UserAgent())
	if err != nil {
		s.loginError(w, err)
		return
	}
	s.setSessionCookie(w, res.Token)
	writeJSON(w, http.StatusOK, map[string]any{"username": res.Operator.Username, "setup_required": res.SetupRequired})
}

func (s *Server) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListPasskeys(r.Context(), operatorFrom(r))
	if err != nil {
		s.internalError(w, "passkeys", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	creation, err := s.svc.BeginPasskeyRegistration(r.Context(), operatorFrom(r))
	if err != nil {
		s.internalError(w, "registrar passkey", err)
		return
	}
	writeJSON(w, http.StatusOK, creation)
}

type passkeyRegisterReq struct {
	Name       string          `json:"name"`
	Password   string          `json:"password"`
	Credential json.RawMessage `json:"credential"`
}

func (s *Server) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	var req passkeyRegisterReq
	if err := readJSONLimit(w, r, &req, maxPasskeyBody); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	pk, err := s.svc.FinishPasskeyRegistration(r.Context(), operatorFrom(r), s.loginLimits, req.Password, req.Name, req.Credential, s.clientIP(r))
	if err != nil {
		s.userError(w, "registrar passkey", err)
		return
	}
	writeJSON(w, http.StatusCreated, pk)
}

func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeletePasskey(r.Context(), operatorFrom(r), id, s.clientIP(r)); err != nil {
		s.userError(w, "borrar passkey", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type passwordReq struct {
	Password string `json:"password"`
}

func (s *Server) handleRemoveTOTP(w http.ResponseWriter, r *http.Request) {
	var req passwordReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.svc.RemoveTOTP(r.Context(), operatorFrom(r), s.loginLimits, req.Password, s.clientIP(r)); err != nil {
		s.userError(w, "quitar TOTP", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
