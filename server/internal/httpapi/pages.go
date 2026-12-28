package httpapi

import (
	"html/template"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"soporte/server/web"
)

var (
	tmplFuncs   = template.FuncMap{"asset": assetURL}
	publicTmpl  = parsePage("public.html")
	consoleTmpl = parsePage("console.html")
	androidTmpl = parsePage("android.html")
	installTmpl = parsePage("install.html")
	macTmpl     = parsePage("mac.html")
)

// Mensajes fijos para la página pública: nunca se refleja texto de la URL.
var publicErrors = map[string]string{
	"invalid":     "El código no es válido o ya venció. Pídele al técnico uno nuevo.",
	"limit":       "Demasiados intentos. Espera unos minutos y vuelve a probar.",
	"installer":   "Este instalador venció, se anuló o llegó a su límite. Pídele al técnico uno nuevo.",
	"unavailable": "El programa de soporte no está disponible ahora. Avísale al técnico.",
	"origin": "No se pudo verificar esta página. Revisa que la fecha y la hora de tu equipo sean correctas " +
		"(si el navegador dice «No es seguro», casi siempre es eso) y vuelve a escribir el código.",
}

// helpPage dice qué página de ayuda toca («android», «mac» o «pc»): por el navegador,
// salvo que se pida otra con ?p=.
func helpPage(r *http.Request) string {
	switch p := r.URL.Query().Get("p"); p {
	case "android", "mac", "pc":
		return p
	}
	switch ua := r.UserAgent(); {
	case strings.Contains(ua, "Android"):
		return "android"
	case strings.Contains(ua, "Macintosh"):
		return "mac"
	}
	return "pc"
}

// androidPage es la página de ayuda para Android: el código o, ya canjeado, el botón
// que abre la app (openURL).
func (s *Server) androidPage(w http.ResponseWriter, r *http.Request, errMsg string, openURL template.URL) {
	lang := s.pickLang(w, r)
	androidTmpl.render(w, r, lang, struct {
		Error   string
		B       brandView
		Open    bool
		OpenURL template.URL
		Lang    langSwitch
	}{tr(lang, errMsg), viewOf(s.brandOf(r), lang), openURL != "", openURL, switchOf(r, lang)})
}

func (s *Server) handlePublicPage(w http.ResponseWriter, r *http.Request) {
	switch helpPage(r) {
	case "android":
		s.androidPage(w, r, publicErrors[r.URL.Query().Get("e")], "")
		return
	case "mac":
		s.macPage(w, r)
		return
	}
	now := time.Now()
	if s.svc != nil && s.svc.Clock != nil {
		now = s.svc.Clock.Now()
	}
	lang := s.pickLang(w, r)
	publicTmpl.render(w, r, lang, struct {
		Error string
		B     brandView
		Now   int64 // hora del servidor (ms): la página avisa si el reloj del equipo está mal
		Lang  langSwitch
	}{tr(lang, publicErrors[r.URL.Query().Get("e")]), viewOf(s.brandOf(r), lang), now.UnixMilli(), switchOf(r, lang)})
}

func (s *Server) handleConsolePage(w http.ResponseWriter, r *http.Request) {
	lang := s.pickLang(w, r)
	consoleTmpl.render(w, r, lang, struct {
		B    brandView
		Lang langSwitch
	}{viewOf(s.brandOf(r), lang), switchOf(r, lang)})
}

func staticHandler() http.Handler {
	sub, err := fs.Sub(web.FS, "static")
	if err != nil {
		panic(err)
	}
	fsrv := http.StripPrefix("/static/", http.FileServerFS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Con la huella vigente (ver assets.go) la dirección es única para este
		// contenido: se cachea un año. Sin huella, el navegador vuelve a preguntar.
		name := strings.TrimPrefix(r.URL.Path, "/static/")
		if v := r.URL.Query().Get("v"); v != "" && v == assetVersions[name] {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fsrv.ServeHTTP(w, r)
	})
}
