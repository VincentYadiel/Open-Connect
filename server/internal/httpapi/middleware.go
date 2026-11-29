package httpapi

import (
	"log/slog"
	"net/http"
	"time"
)

// securityHeaders añade cabeceras defensivas a todas las respuestas.
// CSP estricta: sin scripts ni estilos inline; WebSocket solo a la consola.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	csp := "default-src 'self'; img-src 'self' blob: data:; connect-src 'self' wss://" + s.cfg.ConsoleHost +
		"; style-src 'self'; script-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		// same-origin y no no-referrer: con no-referrer el navegador manda
		// "Origin: null" en los POST de formularios y la verificación de Origin
		// rechaza el canje del código. same-origin no filtra nada a otros sitios.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap permite que http.ResponseController y el upgrade de WebSocket lleguen al writer real.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// accessLog registra método, host, ruta (sin query), estado y duración. Nunca registra
// la query, el cuerpo ni las cabeceras.
func accessLog(log *slog.Logger, ipOf func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info("http",
			"method", r.Method,
			"host", r.Host,
			"path", r.URL.Path,
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
			"ip", ipOf(r),
		)
	})
}
