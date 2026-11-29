package httpapi

import (
	"html/template"
	"io/fs"
	"net/http"
	"time"

	"soporte/server/web"
)

var (
	publicTmpl  = template.Must(template.ParseFS(web.FS, "templates/public.html"))
	consoleTmpl = template.Must(template.ParseFS(web.FS, "templates/console.html"))
)

// Mensajes fijos para la página pública: nunca se refleja texto de la URL.
var publicErrors = map[string]string{
	"invalid":     "El código no es válido o ya venció. Pídele al técnico uno nuevo.",
	"limit":       "Demasiados intentos. Espera unos minutos y vuelve a probar.",
	"unavailable": "El programa de soporte no está disponible ahora. Avísale al técnico.",
	"origin": "No se pudo verificar esta página. Revisa que la fecha y la hora de tu equipo sean correctas " +
		"(si el navegador dice «No es seguro», casi siempre es eso) y vuelve a escribir el código.",
}

func (s *Server) handlePublicPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	if s.svc != nil && s.svc.Clock != nil {
		now = s.svc.Clock.Now()
	}
	_ = publicTmpl.Execute(w, struct {
		Error string
		B     brandView
		Now   int64 // hora del servidor (ms): la página avisa si el reloj del equipo está mal
	}{publicErrors[r.URL.Query().Get("e")], viewOf(s.brandOf(r)), now.UnixMilli()})
}

func (s *Server) handleConsolePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = consoleTmpl.Execute(w, struct{ B brandView }{viewOf(s.brandOf(r))})
}

func staticHandler() http.Handler {
	sub, err := fs.Sub(web.FS, "static")
	if err != nil {
		panic(err)
	}
	fsrv := http.StripPrefix("/static/", http.FileServerFS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fsrv.ServeHTTP(w, r)
	})
}
