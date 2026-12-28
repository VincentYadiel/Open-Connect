package httpapi

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/macapp"
	"soporte/server/internal/overlay"
)

// macAppPath es la app de Mac (agent/build-macos.sh): junto al agente de Windows.
func (s *Server) macAppPath() string {
	return filepath.Join(filepath.Dir(s.cfg.AgentExePath), "OpenConnect-mac.zip")
}

func (s *Server) macPage(w http.ResponseWriter, r *http.Request) {
	lang := s.pickLang(w, r)
	v := viewOf(s.brandOf(r), lang)
	macTmpl.render(w, r, lang, struct {
		Error string
		B     brandView
		File  string // nombre de la app en el Finder
		Lang  langSwitch
	}{tr(lang, publicErrors[r.URL.Query().Get("e")]), v, strings.TrimSuffix(macapp.FolderName(s.svc.Brand(r.Context()).ProductName()), ".app"), switchOf(r, lang)})
}

// redeemMac canjea el código y responde con la app de Mac y el ticket adentro. Sin token
// de inscripción: en Mac todavía no hay acceso permanente.
func (s *Server) redeemMac(w http.ResponseWriter, r *http.Request, isForm bool, code string) {
	fail := func(status int, reason string) {
		if isForm {
			http.Redirect(w, r, "/?p=mac&e="+reason, http.StatusSeeOther)
			return
		}
		s.redeemFail(w, r, false, status, reason)
	}
	// Se abre la app antes de canjear: si falta, el código no se gasta.
	raw, err := os.ReadFile(s.macAppPath())
	if err != nil {
		s.log.Error("app de Mac no disponible", "path", s.macAppPath(), "err", err)
		fail(http.StatusServiceUnavailable, "unavailable")
		return
	}
	src, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		s.log.Error("app de Mac dañada", "path", s.macAppPath(), "err", err)
		fail(http.StatusServiceUnavailable, "unavailable")
		return
	}
	res, err := s.svc.RedeemForMac(r.Context(), code, s.clientIP(r))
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
	b := s.svc.Brand(r.Context())
	data, err := overlay.Build(overlay.Payload{Server: s.cfg.PublicOrigin(), Ticket: res.Ticket, Brand: b.ProductName()})
	if err != nil {
		s.internalError(w, "overlay", err)
		return
	}
	var out bytes.Buffer
	out.Grow(len(raw) + 4096)
	if err := macapp.Write(&out, src, b.ProductName(), data); err != nil {
		s.internalError(w, "app de Mac", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-Mac.zip"`, strings.TrimSuffix(b.ExeName(), ".exe")))
	h.Set("Content-Length", strconv.Itoa(out.Len()))
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(out.Bytes())
}
