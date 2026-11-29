package httpapi

import (
	"net/http"

	"soporte/server/internal/app"
)

// handleActivity es la señal de actividad de la consola (clics, teclas o un visor
// abierto). La actividad ya la anota requireSession por ser un POST.
func (s *Server) handleActivity(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// handleSessionStatus dice cuánto falta para el cierre por inactividad (no cuenta
// como actividad: es un GET).
func (s *Server) handleSessionStatus(w http.ResponseWriter, r *http.Request) {
	left, err := s.svc.IdleRemaining(r.Context(), s.sessionToken(r))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "no autenticado")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"idle_seconds": int(left.Seconds()), "idle_minutes": s.svc.Security(r.Context()).IdleMinutes,
	})
}

// securityResp agrega lo que el panel necesita mostrar: la IP de quien edita y la
// lista fija del servidor (CONSOLE_ALLOWED_CIDRS), que no se edita desde acá.
type securityResp struct {
	app.SecuritySettings
	YourIP         string   `json:"your_ip"`
	ServerNetworks []string `json:"server_networks"`
}

func (s *Server) securityResponse(r *http.Request, set app.SecuritySettings) securityResp {
	out := securityResp{SecuritySettings: set, YourIP: s.clientIP(r), ServerNetworks: []string{}}
	if out.ConsoleNetworks == nil {
		out.ConsoleNetworks = []string{}
	}
	for _, p := range s.cfg.ConsoleAllowed {
		out.ServerNetworks = append(out.ServerNetworks, p.String())
	}
	return out
}

func (s *Server) handleGetSecurity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.securityResponse(r, s.svc.Security(r.Context())))
}

func (s *Server) handleUpdateSecurity(w http.ResponseWriter, r *http.Request) {
	var set app.SecuritySettings
	if err := readJSON(w, r, &set); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.svc.UpdateSecurity(r.Context(), operatorFrom(r), set, s.clientIP(r))
	if err != nil {
		s.userError(w, "ajustes de seguridad", err)
		return
	}
	writeJSON(w, http.StatusOK, s.securityResponse(r, out))
}
