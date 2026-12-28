package httpapi

import (
	"errors"
	"fmt"
	"html/template"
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
	var code, platform string
	switch {
	case isForm:
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			s.redeemFail(w, r, true, http.StatusBadRequest, "invalid")
			return
		}
		code, platform = r.PostForm.Get("code"), r.PostForm.Get("platform")
	default:
		var req struct {
			Code     string `json:"code"`
			Platform string `json:"platform,omitempty"`
		}
		if err := readJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		code, platform = req.Code, req.Platform
	}
	if platform == "android" {
		s.redeemAndroid(w, r, isForm, code)
		return
	}

	if platform == "macos" {
		s.redeemMac(w, r, isForm, code)
		return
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

// AndroidPackage es el paquete de la app de Android (ver android/).
const AndroidPackage = "net.openconnect.soporte"

// redeemAndroid canjea el código para la app: sin .exe ni inscripción. Desde la página
// responde con el botón que abre la app (el servidor y el ticket van en el enlace de
// la app, no en la dirección de la página); por JSON, con el ticket.
func (s *Server) redeemAndroid(w http.ResponseWriter, r *http.Request, isForm bool, code string) {
	fail := func(status int, reason string) {
		if isForm {
			s.androidPage(w, r, publicErrors[reason], "")
			return
		}
		s.redeemFail(w, r, false, status, reason)
	}
	res, err := s.svc.RedeemForApp(r.Context(), code, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		fail(http.StatusTooManyRequests, "limit")
		return
	case errors.Is(err, app.ErrInvalidCode):
		fail(http.StatusNotFound, "invalid")
		return
	case err != nil:
		s.internalError(w, "canje", err)
		return
	}
	server := s.cfg.PublicOrigin()
	if !isForm {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"server": server, "ticket": res.Ticket})
		return
	}
	brand := s.svc.Brand(r.Context()).ProductName()
	s.androidPage(w, r, "", template.URL(androidIntent(server, res.Ticket, brand)))
}

// androidIntent arma el enlace que abre la app con el servidor, el ticket y la marca.
// Si la app no está instalada, el navegador baja el APK.
func androidIntent(server, ticket, brand string) string {
	enc := func(v string) string {
		var b strings.Builder
		for _, c := range []byte(v) {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		return b.String()
	}
	return "intent://connect#Intent;scheme=openconnect;package=" + AndroidPackage +
		";S.server=" + enc(server) + ";S.ticket=" + enc(ticket) + ";S.brand=" + enc(brand) +
		";S.browser_fallback_url=" + enc(server+"/android/app.apk") + ";end"
}

// handleAndroidAPK entrega la app de Android con la marca de este servidor, firmada con
// su clave (se arma a partir de OpenConnect.apk, junto al agente).
func (s *Server) handleAndroidAPK(w http.ResponseWriter, r *http.Request) {
	rd, at, err := s.svc.AndroidAppReader(r.Context())
	if errors.Is(err, app.ErrNoAndroidApp) {
		http.Error(w, "La app de Android no está disponible en este servidor.", http.StatusNotFound)
		return
	}
	if err != nil {
		s.internalError(w, "app de Android", err)
		return
	}
	name := safeFilename(strings.ReplaceAll(s.svc.Brand(r.Context()).ProductName(), " ", "-"))
	if name == "agente.exe" {
		name = "OpenConnect"
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.android.package-archive")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.apk"`, name))
	// Ni el navegador ni Cloudflare la guardan: cambia con la marca y la versión.
	h.Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", at, rd)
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
	Platform string `json:"platform,omitempty"` // "" (Windows), "android" o "macos"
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
	hs, err := s.svc.PlatformHandshake(r.Context(), req.Ticket, req.Hostname, req.Username, req.Platform, s.clientIP(r))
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
