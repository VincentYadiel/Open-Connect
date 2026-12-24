package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/coder/websocket"

	"soporte/server/internal/app"
	"soporte/server/internal/overlay"
	"soporte/server/internal/store"
)

// handleInstaller genera el instalador desatendido de un cliente: el .exe del agente
// con un token de inscripción de un solo uso en el overlay.
func (s *Server) handleInstaller(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no existe")
		return
	}
	s.serveInstaller(w, r, func() (string, error) {
		return s.svc.CreateInstaller(r.Context(), operatorFrom(r), id, s.clientIP(r))
	})
}

type companyInstallerReq struct {
	Company string `json:"company"`
}

// handleCompanyInstaller genera el instalador de una empresa: cada equipo que lo use
// aparece como una PC con su propio nombre de Windows.
func (s *Server) handleCompanyInstaller(w http.ResponseWriter, r *http.Request) {
	var req companyInstallerReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Company = strings.TrimSpace(req.Company)
	if !validText(req.Company, 0, 80) || strings.ContainsRune(req.Company, '\n') {
		writeErr(w, http.StatusBadRequest, "la empresa admite hasta 80 caracteres")
		return
	}
	s.serveInstaller(w, r, func() (string, error) {
		return s.svc.CreateCompanyInstaller(r.Context(), operatorFrom(r), req.Company, s.clientIP(r))
	})
}

// serveInstaller manda el .exe del agente con el token de inscripción en el overlay.
func (s *Server) serveInstaller(w http.ResponseWriter, r *http.Request, mkToken func() (string, error)) {
	exe, err := os.Open(s.cfg.AgentExePath)
	if err != nil {
		s.log.Error("agente no disponible", "path", s.cfg.AgentExePath, "err", err)
		writeErr(w, http.StatusServiceUnavailable, "el agente no está disponible en el servidor")
		return
	}
	defer exe.Close()
	st, err := exe.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, http.StatusServiceUnavailable, "el agente no está disponible en el servidor")
		return
	}
	tok, err := mkToken()
	if errors.Is(err, app.ErrUnknownClient) {
		writeErr(w, http.StatusNotFound, "el cliente no existe")
		return
	}
	if err != nil {
		s.internalError(w, "instalador", err)
		return
	}
	b := s.svc.Brand(r.Context())
	ov, err := overlay.Build(overlay.Payload{Server: s.cfg.PublicOrigin(), Enroll: tok, UpdateKey: s.svc.UpdatePublicKey(),
		Brand: s.svc.OverlayBrand(r.Context())})
	if err != nil {
		s.internalError(w, "overlay", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/vnd.microsoft.portable-executable")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, installerFileName(b)))
	h.Set("Content-Length", strconv.FormatInt(st.Size()+int64(len(ov)), 10))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, exe); err != nil {
		s.log.Warn("descarga del instalador interrumpida", "err", err)
		return
	}
	_, _ = w.Write(ov)
}

type enrollReq struct {
	Token     string `json:"token"`
	PublicKey string `json:"public_key"`
	Hostname  string `json:"hostname"`
	Username  string `json:"username"`
	Version   string `json:"version"`
	// Reinstalación en la misma máquina: el equipo anterior y la firma que lo prueba.
	PrevDevice string `json:"prev_device,omitempty"`
	PrevSig    string `json:"prev_sig,omitempty"`
}

// handleEnroll: el instalador inscribe el equipo con su clave pública.
func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req enrollReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dev, err := s.svc.Enroll(r.Context(), app.EnrollRequest{Token: req.Token, PublicKey: req.PublicKey,
		Hostname: req.Hostname, WinUser: req.Username, Version: req.Version,
		PrevDevice: req.PrevDevice, PrevSig: req.PrevSig}, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrRateLimited):
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos")
	case errors.Is(err, app.ErrBadInput):
		writeErr(w, http.StatusBadRequest, "datos del equipo inválidos")
	case errors.Is(err, app.ErrInvalidEnroll):
		writeErr(w, http.StatusUnauthorized, "instalador inválido, usado o vencido")
	case errors.Is(err, app.ErrDuplicateKey):
		writeErr(w, http.StatusConflict, "esa clave ya está inscrita")
	case err != nil:
		s.internalError(w, "inscripción", err)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"device_id": dev.ID})
	}
}

// handleDeviceWS: conexión permanente del servicio. La autenticación (desafío
// firmado) ocurre dentro del WebSocket, ver paquete presence.
func (s *Server) handleDeviceWS(w http.ResponseWriter, r *http.Request) {
	if s.svc.Presence == nil {
		writeErr(w, http.StatusServiceUnavailable, "no disponible")
		return
	}
	// Sin límite por IP: los fallos de autenticación de equipos no bloquean la IP (ver
	// PresenceBackend.AuthFailed) y los del canje de códigos no deben dejar sin conexión
	// a las PCs de esa oficina.
	ip := s.clientIP(r)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	// La firma del equipo cubre el nombre por el que se conectó (el actual o uno viejo).
	_ = s.svc.Presence.Serve(r.Context(), conn, ip, s.cfg.PublicHostFor(r.Host))
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	var clientID *int64
	if v := r.URL.Query().Get("client"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "cliente inválido")
			return
		}
		clientID = &id
	}
	list, err := s.svc.ListDevices(r.Context(), clientID)
	if err != nil {
		s.internalError(w, "equipos", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleConnectDevice(w http.ResponseWriter, r *http.Request) {
	ss, err := s.svc.ConnectDevice(r.Context(), operatorFrom(r), r.PathValue("id"), s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrDeviceRevoked):
		writeErr(w, http.StatusGone, "el equipo fue revocado")
	case errors.Is(err, app.ErrDeviceOffline):
		writeErr(w, http.StatusConflict, "el equipo no está en línea")
	case err != nil:
		s.internalError(w, "conectar equipo", err)
	default:
		writeJSON(w, http.StatusOK, ss)
	}
}

func (s *Server) handleSessionSAS(w http.ResponseWriter, r *http.Request) {
	err := s.svc.SendSAS(r.Context(), operatorFrom(r), r.PathValue("id"), s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrNotDevice):
		writeErr(w, http.StatusBadRequest, "Ctrl+Alt+Supr solo está disponible en equipos instalados")
	case errors.Is(err, app.ErrNotLive):
		writeErr(w, http.StatusConflict, "la sesión no está en curso")
	case errors.Is(err, app.ErrDeviceOffline):
		writeErr(w, http.StatusConflict, "el equipo no está en línea")
	case err != nil:
		s.internalError(w, "ctrl+alt+supr", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleLatestAgent(w http.ResponseWriter, r *http.Request) {
	// Sin versión publicada: {"version": null} (no es un error para la consola).
	m, err := s.svc.LatestAgent()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"version": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": m.Version})
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	err := s.svc.UpdateDevice(r.Context(), operatorFrom(r), r.PathValue("id"), s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrDeviceRevoked):
		writeErr(w, http.StatusGone, "el equipo fue revocado")
	case errors.Is(err, app.ErrNoUpdate):
		writeErr(w, http.StatusServiceUnavailable, "no hay una versión publicada del agente")
	case errors.Is(err, app.ErrUpdatePending):
		writeErr(w, http.StatusConflict, "el equipo ya se está actualizando")
	case errors.Is(err, app.ErrUpToDate):
		writeErr(w, http.StatusConflict, "el equipo ya tiene la última versión")
	case errors.Is(err, app.ErrDeviceOffline):
		writeErr(w, http.StatusConflict, "el equipo no está en línea")
	case err != nil:
		s.internalError(w, "actualizar equipo", err)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

// handleAgentDownload entrega el .exe publicado (sin overlay) al servicio que recibió
// la orden de actualizar. El permiso va en Authorization (nunca en la URL).
func (s *Server) handleAgentDownload(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	err := app.ErrInvalidDLToken
	if ok {
		err = s.svc.ConsumeDownload(tok, s.clientIP(r))
	}
	switch {
	case errors.Is(err, app.ErrRateLimited):
		writeErr(w, http.StatusTooManyRequests, "demasiados intentos")
		return
	case err != nil:
		writeErr(w, http.StatusUnauthorized, "descarga no autorizada")
		return
	}
	exe, err := os.Open(s.cfg.AgentExePath)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "el agente no está disponible en el servidor")
		return
	}
	defer exe.Close()
	st, err := exe.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeErr(w, http.StatusServiceUnavailable, "el agente no está disponible en el servidor")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, exe); err != nil {
		s.log.Warn("descarga de actualización interrumpida", "err", err)
	}
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	err := s.svc.RevokeDevice(r.Context(), operatorFrom(r), r.PathValue("id"), s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe o ya estaba revocado")
	case err != nil:
		s.internalError(w, "revocar equipo", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
