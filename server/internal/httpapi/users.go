package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/auth"
	"soporte/server/internal/store"
)

// Usuarios de la consola (solo administradores) y la propia cuenta.

// userError traduce los errores de usuarios y cuentas a respuestas HTTP.
func (s *Server) userError(w http.ResponseWriter, what string, err error) {
	var inv *app.InvalidError
	switch {
	case errors.As(err, &inv):
		writeErr(w, http.StatusBadRequest, inv.Msg)
	case errors.Is(err, app.ErrForbidden), errors.Is(err, app.ErrSelf), errors.Is(err, app.ErrSetupPending):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, app.ErrUserNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, app.ErrPasskeyNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrDuplicateLogin), errors.Is(err, store.ErrDuplicatePasskey), errors.Is(err, store.ErrLastFactor):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, app.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos, espera unos minutos")
	case errors.Is(err, app.ErrSetupDone), errors.Is(err, app.ErrTempExpired), errors.Is(err, app.ErrSamePassword),
		errors.Is(err, app.ErrWrongPassword), errors.Is(err, app.ErrNoPendingTOTP), errors.Is(err, app.ErrBadTOTPCode),
		errors.Is(err, app.ErrPasswordTooShort), errors.Is(err, app.ErrNoCeremony), errors.Is(err, app.ErrPasskeyInvalid):
		// 400 y no 401: la consola trata cualquier 401 como «sesión vencida».
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		s.internalError(w, what, err)
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "id inválido")
		return 0, false
	}
	return id, true
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListUsers(r.Context(), operatorFrom(r))
	if err != nil {
		s.userError(w, "usuarios", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type userReq struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req userReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cu, err := s.svc.CreateUser(r.Context(), operatorFrom(r), strings.TrimSpace(req.Username),
		strings.TrimSpace(req.DisplayName), req.Role, s.clientIP(r))
	if err != nil {
		s.userError(w, "crear usuario", err)
		return
	}
	writeJSON(w, http.StatusCreated, cu)
}

type updateUserReq struct {
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req updateUserReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.svc.UpdateUser(r.Context(), operatorFrom(r), id, strings.TrimSpace(req.DisplayName), req.Role, s.clientIP(r)); err != nil {
		s.userError(w, "editar usuario", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResetUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	cu, err := s.svc.ResetUser(r.Context(), operatorFrom(r), id, s.clientIP(r))
	if err != nil {
		s.userError(w, "restablecer usuario", err)
		return
	}
	writeJSON(w, http.StatusOK, cu)
}

func (s *Server) handleSetUserDisabled(disabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if err := s.svc.SetUserDisabled(r.Context(), operatorFrom(r), id, disabled, s.clientIP(r)); err != nil {
			s.userError(w, "desactivar usuario", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---------- La propia cuenta ----------

func (s *Server) handleBeginTOTP(w http.ResponseWriter, r *http.Request) {
	secret, uri, err := s.svc.BeginTOTP(operatorFrom(r))
	if err != nil {
		s.internalError(w, "totp", err)
		return
	}
	writeJSON(w, http.StatusOK, totpResp(secret, uri))
}

// totpResp es la clave TOTP propuesta: escrita, como URI y como QR.
func totpResp(secret, uri string) map[string]string {
	out := map[string]string{"secret": secret, "uri": uri}
	if qr, err := auth.QRDataURL(uri); err == nil {
		out["qr"] = qr
	}
	return out
}

type setupAccountReq struct {
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

func (s *Server) handleSetupAccount(w http.ResponseWriter, r *http.Request) {
	var req setupAccountReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.svc.CompleteSetup(r.Context(), operatorFrom(r), req.Password, req.TOTP, s.clientIP(r)); err != nil {
		s.userError(w, "configurar cuenta", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type changePasswordReq struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.svc.ChangePassword(r.Context(), operatorFrom(r), s.loginLimits, s.sessionToken(r), req.Current, req.New, s.clientIP(r)); err != nil {
		s.userError(w, "cambiar contraseña", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReplaceTOTP(w http.ResponseWriter, r *http.Request) {
	var req setupAccountReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.svc.ReplaceTOTP(r.Context(), operatorFrom(r), s.loginLimits, req.Password, req.TOTP, s.clientIP(r)); err != nil {
		s.userError(w, "cambiar TOTP", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
