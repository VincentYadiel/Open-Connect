package httpapi

import (
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/brand"
	"soporte/server/internal/store"
)

// Marca propia: hoja de estilos, imágenes y la API del panel (solo administradores).

// brandView son los datos de la marca que usan las plantillas.
type brandView struct {
	Name, Initials, LogoURL string
	HelpTitle, HelpIntro    string
	HelpFooter, ExeName     string
	Credit                  bool
	Default                 bool // sin marca propia: el logo de Open Connect
}

// Los textos de la ayuda que siguen con su valor por defecto se muestran en el idioma
// del pedido; los que escribió el administrador, tal cual.
func viewOf(b brand.Brand, lang string) brandView {
	v := brandView{
		Name: b.ProductName(), Initials: b.Initials(), HelpTitle: tr(lang, b.HelpTitleText()), HelpIntro: tr(lang, b.HelpIntroText()),
		HelpFooter: tr(lang, b.HelpFooterText()), ExeName: b.ExeName(), Credit: b.CreditVisible(),
		Default: !b.Custom(),
	}
	if b.LogoSHA != "" {
		v.LogoURL = "/brand/logo?v=" + b.LogoSHA
	}
	return v
}

// brandOf es la marca vigente (la de por defecto si el servidor no tiene servicio,
// como en algunas pruebas).
func (s *Server) brandOf(r *http.Request) brand.Brand {
	if s.svc == nil {
		return brand.Brand{}
	}
	return s.svc.Brand(r.Context())
}

// handleBrandInitials es el ícono de la pestaña con un nombre propio y sin logo: las
// iniciales (solo letras y números) sobre el color de la marca.
func (s *Server) handleBrandInitials(w http.ResponseWriter, r *http.Request) {
	b := s.brandOf(r)
	color := b.Color
	if color == "" {
		color = brand.DefaultColor
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="%s"/>`+
		`<text x="32" y="42" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-weight="700" font-size="28" fill="#fff">%s</text></svg>`,
		html.EscapeString(color), html.EscapeString(b.Initials()))
}

// handleBrandCSS sirve las reglas de color y fondo (la CSP no permite estilos inline).
func (s *Server) handleBrandCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, s.svc.Brand(r.Context()).CSS())
}

// serveAsset sirve una imagen de la marca. Con ?v=<sha256 vigente> se puede guardar
// en caché para siempre (la URL cambia con la imagen).
func (s *Server) serveAsset(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, err := s.svc.BrandAsset(r.Context(), kind)
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			s.internalError(w, "imagen de la marca", err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", a.ContentType)
		h.Set("Content-Length", strconv.Itoa(len(a.Data)))
		h.Set("ETag", `"`+a.SHA256+`"`)
		// Abierta sola (no dentro de una página) no puede hacer nada.
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if r.URL.Query().Get("v") == a.SHA256 {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if r.Header.Get("If-None-Match") == `"`+a.SHA256+`"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(a.Data)
	}
}

// brandResp es lo que ve el panel: los datos guardados, los valores por defecto (para
// mostrarlos como sugerencia) y las imágenes vigentes.
type brandResp struct {
	brand.Settings
	LogoURL       string `json:"logo_url,omitempty"`
	BackgroundURL string `json:"background_url,omitempty"`
	ExeName       string `json:"exe_name"`
	PublicURL     string `json:"public_url"`
	Defaults      struct {
		Name       string `json:"name"`
		Color      string `json:"color"`
		HelpTitle  string `json:"help_title"`
		HelpIntro  string `json:"help_intro"`
		HelpFooter string `json:"help_footer"`
	} `json:"defaults"`
	// Límites de las imágenes (la consola los muestra y los revisa antes de subir).
	Limits struct {
		MaxBytes       int `json:"max_bytes"`
		MaxSide        int `json:"max_side"`
		LogoSide       int `json:"logo_side"`
		BackgroundSide int `json:"background_side"`
	} `json:"limits"`
}

func (s *Server) brandResponse(b brand.Brand) brandResp {
	r := brandResp{Settings: b.Settings, ExeName: b.ExeName(), PublicURL: s.cfg.PublicOrigin()}
	if b.LogoSHA != "" {
		r.LogoURL = "/brand/logo?v=" + b.LogoSHA
	}
	if b.BackgroundSHA != "" {
		r.BackgroundURL = "/brand/background?v=" + b.BackgroundSHA
	}
	r.Defaults.Name, r.Defaults.Color = brand.DefaultName, brand.DefaultColor
	r.Defaults.HelpTitle, r.Defaults.HelpIntro, r.Defaults.HelpFooter = brand.DefaultHelpTitle, brand.DefaultHelpIntro, brand.DefaultHelpFooter
	r.Limits.MaxBytes, r.Limits.MaxSide = brand.MaxUploadBytes, brand.MaxSide
	r.Limits.LogoSide, r.Limits.BackgroundSide = brand.LogoMaxSide, brand.BackgroundMaxSide
	return r
}

func (s *Server) handleGetBrand(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.brandResponse(s.svc.Brand(r.Context())))
}

func (s *Server) handleUpdateBrand(w http.ResponseWriter, r *http.Request) {
	var set brand.Settings
	if err := readJSON(w, r, &set); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	b, err := s.svc.UpdateBrand(r.Context(), operatorFrom(r), set, s.clientIP(r))
	if err != nil {
		s.userError(w, "guardar la marca", err)
		return
	}
	writeJSON(w, http.StatusOK, s.brandResponse(b))
}

func brandKind(r *http.Request) (string, bool) {
	k := r.PathValue("kind")
	return k, k == app.BrandLogo || k == app.BrandBackground
}

// handleSetBrandImage recibe la imagen como cuerpo crudo (image/png o image/jpeg).
func (s *Server) handleSetBrandImage(w http.ResponseWriter, r *http.Request) {
	kind, ok := brandKind(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "image/png" && mt != "image/jpeg" && mt != "image/webp" {
		writeErr(w, http.StatusUnsupportedMediaType, brand.ErrImage.Error())
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, brand.MaxUploadBytes))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("la imagen pasa de %d MB", brand.MaxUploadBytes>>20))
		return
	}
	b, err := s.svc.SetBrandImage(r.Context(), operatorFrom(r), kind, data, s.clientIP(r))
	if err != nil {
		s.userError(w, "imagen de la marca", err)
		return
	}
	writeJSON(w, http.StatusOK, s.brandResponse(b))
}

func (s *Server) handleDeleteBrandImage(w http.ResponseWriter, r *http.Request) {
	kind, ok := brandKind(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := s.svc.DeleteBrandImage(r.Context(), operatorFrom(r), kind, s.clientIP(r))
	if err != nil {
		s.userError(w, "imagen de la marca", err)
		return
	}
	writeJSON(w, http.StatusOK, s.brandResponse(b))
}

// downloadName es el nombre del programa del código: el de la marca propia o, sin
// marca, AGENT_DOWNLOAD_NAME (OpenConnect.exe).
func (s *Server) downloadName(r *http.Request) string {
	if b := s.svc.Brand(r.Context()); b.ProductName() != brand.DefaultName {
		return b.ExeName()
	}
	return s.cfg.AgentDownloadName
}

// installerFileName: «SoporteAcme.exe» → «SoporteAcme-Instalador.exe».
func installerFileName(b brand.Brand) string {
	return strings.TrimSuffix(b.ExeName(), ".exe") + "-Instalador.exe"
}
