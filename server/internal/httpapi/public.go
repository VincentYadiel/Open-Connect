package httpapi

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/overlay"
)

// handleRedeem canjea el código y responde con el .exe del agente + overlay con el ticket.
// Acepta un formulario HTML (flujo del navegador) o JSON (curl/pruebas).
func (s *Server) handleRedeem(w http.ResponseWriter, r *http.Request) {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	isForm := mt == "application/x-www-form-urlencoded"
	if o := r.Header.Get("Origin"); o != "" && !s.publicOrigin(o) {
		// Desde la página de ayuda esto pasa sobre todo cuando el certificado no vale
		// en ese equipo (fecha y hora mal): Chrome manda «Origin: null». Se vuelve a la
		// página con un aviso entendible; no se lee el código.
		if isForm {
			http.Redirect(w, r, "/?e=origin", http.StatusSeeOther)
			return
		}
		writeErr(w, http.StatusForbidden, "origen no permitido")
		return
	}
	var code string
	switch {
	case isForm:
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			s.redeemFail(w, r, true, http.StatusBadRequest, "invalid")
			return
		}
		code = r.PostForm.Get("code")
	default:
		var req struct {
			Code string `json:"code"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		code = req.Code
	}

	// Se abre el .exe antes de canjear: si falta, el código no se gasta.
	exe, err := os.Open(s.cfg.AgentExePath)
	if err != nil {
		s.log.Error("agente no disponible", "path", s.cfg.AgentExePath, "err", err)
		s.redeemFail(w, r, isForm, http.StatusServiceUnavailable, "unavailable")
		return
	}
	defer exe.Close()
	st, err := exe.Stat()
	if err != nil || !st.Mode().IsRegular() {
		s.redeemFail(w, r, isForm, http.StatusServiceUnavailable, "unavailable")
		return
	}

	res, err := s.svc.Redeem(r.Context(), code, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		s.redeemFail(w, r, isForm, http.StatusTooManyRequests, "limit")
		return
	case errors.Is(err, app.ErrInvalidCode):
		s.redeemFail(w, r, isForm, http.StatusNotFound, "invalid")
		return
	case err != nil:
		s.internalError(w, "canje", err)
		return
	}
	ov, err := overlay.Build(overlay.Payload{Server: s.cfg.PublicOrigin(), Ticket: res.Ticket, Enroll: res.Enroll,
		UpdateKey: s.svc.UpdatePublicKey(), Brand: s.svc.OverlayBrand(r.Context())})
	if err != nil {
		s.internalError(w, "overlay", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.microsoft.portable-executable")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeFilename(s.downloadName(r))))
	h.Set("Content-Length", strconv.FormatInt(st.Size()+int64(len(ov)), 10))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, exe); err != nil {
		s.log.Warn("descarga interrumpida", "err", err)
		return
	}
	_, _ = w.Write(ov)
}

// redeemFail responde según el origen: el navegador vuelve a la página con un aviso;
// la API devuelve JSON.
func (s *Server) redeemFail(w http.ResponseWriter, r *http.Request, isForm bool, status int, reason string) {
	if isForm {
		http.Redirect(w, r, "/?e="+reason, http.StatusSeeOther)
		return
	}
	msgs := map[string]string{
		"invalid":     "código inválido o vencido",
		"limit":       "demasiados intentos, espera unos minutos",
		"unavailable": "el agente no está disponible en el servidor",
	}
	writeErr(w, status, msgs[reason])
}

func safeFilename(n string) string {
	n = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, n)
	if n == "" {
		return "agente.exe"
	}
	return n
}

type handshakeReq struct {
	Ticket   string `json:"ticket"`
	Hostname string `json:"hostname"`
	Username string `json:"username"`
}

type handshakeResp struct {
	SessionID string `json:"session_id"`
	WSURL     string `json:"ws_url"`
	WSToken   string `json:"ws_token"`
	ExpiresIn int    `json:"expires_in"`
}

func (s *Server) handleHandshake(w http.ResponseWriter, r *http.Request) {
	var req handshakeReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hs, err := s.svc.AgentHandshake(r.Context(), req.Ticket, req.Hostname, req.Username, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrRateLimited):
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos")
	case errors.Is(err, app.ErrBadInput):
		writeErr(w, http.StatusBadRequest, "hostname o usuario inválido")
	case errors.Is(err, app.ErrInvalidTicket):
		writeErr(w, http.StatusUnauthorized, "ticket inválido o vencido")
	case err != nil:
		s.internalError(w, "handshake", err)
	default:
		wsScheme := "wss"
		if s.cfg.Scheme == "http" {
			wsScheme = "ws"
		}
		writeJSON(w, http.StatusOK, handshakeResp{
			SessionID: hs.SessionID, WSURL: wsScheme + "://" + s.cfg.PublicHost + "/ws/agent",
			WSToken: hs.WSToken, ExpiresIn: int(s.cfg.WSTokenTTL.Seconds()),
		})
	}
}

// publicOrigin dice si o es el origen de la página de ayuda (con su nombre actual o
// uno viejo durante una mudanza).
func (s *Server) publicOrigin(o string) bool {
	if o == s.cfg.PublicOrigin() {
		return true
	}
	for _, a := range s.cfg.PublicHostAliases {
		if o == s.cfg.OriginFor(a) {
			return true
		}
	}
	return false
}
