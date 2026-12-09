package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

type ctxKey int

const operatorKey ctxKey = 1

func operatorFrom(r *http.Request) *store.Operator {
	op, _ := r.Context().Value(operatorKey).(*store.Operator)
	return op
}

// cookieName usa el prefijo __Host- (exige Secure, Path=/ y sin Domain: la cookie
// queda atada a consola.<dominio> y no la ve ayuda.<dominio>).
func (s *Server) cookieName() string {
	if s.cfg.Scheme == "https" {
		return "__Host-soporte"
	}
	return "soporte" // solo pruebas locales por http
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: token, Path: "/",
		MaxAge: int(s.cfg.OperatorTTL.Seconds()), HttpOnly: true,
		Secure: s.cfg.Scheme == "https", SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.cfg.Scheme == "https", SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) sessionToken(r *http.Request) string {
	c, err := r.Cookie(s.cookieName())
	if err != nil {
		return ""
	}
	return c.Value
}

// sameOrigin exige que el Origin sea exactamente el de la consola. Se aplica a todo
// lo que cambia estado y al WebSocket (defensa CSRF además de SameSite=Strict).
func (s *Server) sameOrigin(r *http.Request) bool {
	return r.Header.Get("Origin") == s.cfg.ConsoleOrigin()
}

// requireOrigin envuelve handlers que cambian estado.
func (s *Server) requireOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.sameOrigin(r) {
			writeErr(w, http.StatusForbidden, "origen no permitido")
			return
		}
		next(w, r)
	}
}

// requireSession exige una sesión de operador válida, aunque la cuenta todavía
// deba completar su configuración (solo para /api/me, logout y /api/account/setup).
func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		op, err := s.svc.Authenticate(r.Context(), s.sessionToken(r))
		if err != nil {
			if !errors.Is(err, app.ErrUnauthenticated) {
				s.log.Error("autenticación", "err", err)
			}
			writeErr(w, http.StatusUnauthorized, "no autenticado")
			return
		}
		// Cualquier acción cuenta como actividad (cierre por inactividad); los GET no,
		// porque la consola refresca las listas sola cada pocos segundos.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if err := s.svc.MarkActivity(r.Context(), s.sessionToken(r)); err != nil {
				s.log.Error("actividad de la sesión", "err", err)
			}
		}
		next(w, r.WithContext(context.WithValue(r.Context(), operatorKey, op)))
	}
}

// requireOperator exige una sesión de operador válida de una cuenta ya configurada
// (contraseña propia y segundo factor). Las cuentas con contraseña temporal reciben
// 403 y no 401: la consola trata 401 como «sesión vencida».
func (s *Server) requireOperator(next http.HandlerFunc) http.HandlerFunc {
	return s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		if operatorFrom(r).SetupRequired() {
			writeErr(w, http.StatusForbidden, app.ErrSetupPending.Error())
			return
		}
		next(w, r)
	})
}

// requireAdmin exige además el rol de administrador (va dentro de requireOperator).
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireOperator(func(w http.ResponseWriter, r *http.Request) {
		if !operatorFrom(r).IsAdmin() {
			writeErr(w, http.StatusForbidden, "solo un administrador puede hacer esto")
			return
		}
		next(w, r)
	})
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.svc.Login(r.Context(), s.loginLimits, req.Username, req.Password, req.TOTP, s.clientIP(r), r.UserAgent())
	if err != nil {
		s.loginError(w, err)
		return
	}
	s.setSessionCookie(w, res.Token)
	writeJSON(w, http.StatusOK, map[string]any{"username": res.Operator.Username, "setup_required": res.SetupRequired})
}

// loginError traduce los errores de inicio de sesión (contraseña + TOTP o passkey).
func (s *Server) loginError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, app.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos, espera unos minutos")
	case errors.Is(err, app.ErrBadCredentials), errors.Is(err, app.ErrTempExpired), errors.Is(err, app.ErrNoCeremony):
		writeErr(w, http.StatusUnauthorized, err.Error())
	default:
		s.internalError(w, "login", err)
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Logout(r.Context(), operatorFrom(r), s.sessionToken(r), s.clientIP(r)); err != nil {
		s.internalError(w, "logout", err)
		return
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	op := operatorFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{"username": op.Username, "display_name": op.Name(), "role": op.Role,
		"setup_required": op.SetupRequired(), "has_totp": op.HasTOTP(), "passkeys": op.Passkeys,
		"idle_minutes": s.svc.Security(r.Context()).IdleMinutes})
}

type createdSession struct {
	ID            string    `json:"id"`
	Code          string    `json:"code"`
	CodeExpiresAt time.Time `json:"code_expires_at"`
	PublicURL     string    `json:"public_url"`
}

type createSessionReq struct {
	ClientID  *int64 `json:"client_id"`
	CompanyID *int64 `json:"company_id"` // sin PC: la PC que se instale queda en esta empresa
	Note      string `json:"note"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionReq
	// El cuerpo es opcional (curl puede crear una sesión sin cliente).
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	req.Note = strings.TrimSpace(req.Note)
	if !validText(req.Note, 0, 200) {
		writeErr(w, http.StatusBadRequest, "la nota admite hasta 200 caracteres")
		return
	}
	nc, err := s.svc.CreateCode(r.Context(), operatorFrom(r), s.clientIP(r), app.CodeOptions{ClientID: req.ClientID, CompanyID: req.CompanyID, Note: req.Note})
	if errors.Is(err, app.ErrTooManyCodes) {
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if errors.Is(err, app.ErrUnknownClient) || errors.Is(err, app.ErrUnknownCompany) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.internalError(w, "crear sesión", err)
		return
	}
	writeJSON(w, http.StatusCreated, createdSession{
		ID: nc.Session.ID, Code: nc.Code, CodeExpiresAt: nc.Session.CodeExpiresAt, PublicURL: s.cfg.PublicOrigin(),
	})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	f := store.SessionFilter{Limit: queryLimit(r, 100, 500)}
	switch c := r.URL.Query().Get("client"); c {
	case "":
	case "none":
		f.NoClient = true
	default:
		id, err := strconv.ParseInt(c, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "client inválido")
			return
		}
		f.ClientID = &id
	}
	list, err := s.svc.Store.ListSessions(r.Context(), f)
	if err != nil {
		s.internalError(w, "listar sesiones", err)
		return
	}
	if list == nil {
		list = []*store.SupportSession{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	ss, err := s.svc.Store.Session(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "no existe")
		return
	}
	if err != nil {
		s.internalError(w, "sesión", err)
		return
	}
	writeJSON(w, http.StatusOK, ss)
}

func queryLimit(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func (s *Server) internalError(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "err", err)
	writeErr(w, http.StatusInternalServerError, "error interno")
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	evs, err := s.svc.Store.ListAudit(r.Context(), r.URL.Query().Get("session"), queryLimit(r, 100, 500))
	if err != nil {
		s.internalError(w, "auditoría", err)
		return
	}
	if evs == nil {
		evs = []store.AuditEvent{}
	}
	writeJSON(w, http.StatusOK, evs)
}
