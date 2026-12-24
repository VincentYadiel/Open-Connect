package httpapi

import (
	"errors"
	"mime"
	"net/http"

	"soporte/server/internal/app"
)

// Instaladores reutilizables por empresa (ver app/installers.go).

func (s *Server) installerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, app.ErrInstallerNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, app.ErrUnknownCompany):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrInstallerClosed):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		s.userError(w, "instaladores", err)
	}
}

func (s *Server) handleListInstallers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := s.svc.ListInstallers(r.Context(), id)
	if err != nil {
		s.installerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type createInstallerReq struct {
	Days    int `json:"days"`     // 0: no vence
	MaxUses int `json:"max_uses"` // 0: sin límite de PCs
}

func (s *Server) handleCreateInstaller(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req createInstallerReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	v, err := s.svc.CreateInstallerFor(r.Context(), operatorFrom(r), id, req.Days, req.MaxUses, s.clientIP(r))
	if err != nil {
		s.installerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) handleDeleteInstaller(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteInstaller(r.Context(), operatorFrom(r), id, s.clientIP(r)); err != nil {
		s.installerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleInstallerFile baja el programa de un instalador desde la consola.
func (s *Server) handleInstallerFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	tok, err := s.svc.InstallerTokenByID(r.Context(), id)
	if err != nil {
		s.installerError(w, err)
		return
	}
	s.serveInstaller(w, r, func() (string, error) { return tok, nil })
}

// handleInstallPage es la página del enlace: /instalar#<token>. El token va en el
// fragmento, que el navegador no manda; install.js lo pone en el formulario.
func (s *Server) handleInstallPage(w http.ResponseWriter, r *http.Request) {
	lang := s.pickLang(w, r)
	installTmpl.render(w, r, lang, struct {
		Error string
		B     brandView
		Lang  langSwitch
		File  string // nombre del programa que se descarga
	}{tr(lang, publicErrors[r.URL.Query().Get("e")]), viewOf(s.brandOf(r), lang), switchOf(r, lang), installerFileName(s.brandOf(r))})
}

// handlePublicInstaller entrega el programa a quien tiene el enlace o el comando.
func (s *Server) handlePublicInstaller(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	// Un formulario con Origin viene de la página: los errores vuelven a ella. Sin
	// Origin es el comando de PowerShell, que necesita ver el código de error.
	page := origin != "" && mt == "application/x-www-form-urlencoded"
	fail := func(status int, reason, msg string) {
		if page {
			http.Redirect(w, r, "/instalar?e="+reason, http.StatusSeeOther)
			return
		}
		writeErr(w, status, msg)
	}
	if origin != "" && !s.publicOrigin(origin) {
		fail(http.StatusForbidden, "origin", "origen no permitido")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "installer", "pedido inválido")
		return
	}
	tok := r.PostForm.Get("token")
	err := s.svc.CheckInstaller(r.Context(), tok, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrRateLimited):
		w.Header().Set("Retry-After", "900")
		fail(http.StatusTooManyRequests, "limit", "demasiados intentos")
	case errors.Is(err, app.ErrInstallerNotFound), errors.Is(err, app.ErrInstallerClosed):
		fail(http.StatusNotFound, "installer", err.Error())
	case err != nil:
		s.internalError(w, "instalador", err)
	default:
		s.serveInstaller(w, r, func() (string, error) { return tok, nil })
	}
}
