package httpapi

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"testing"

	"soporte/server/internal/app"
	"soporte/server/internal/auth"
	"soporte/server/internal/store"
)

// Clasificación de TODAS las rutas de la consola. Una ruta nueva que no esté en
// ninguna lista hace fallar TestEveryConsoleRouteIsProtected: hay que decidir a
// propósito quién puede usarla.
var (
	// Sin sesión (login, asistente, página y recursos).
	routesOpen = []string{
		"GET /healthz", "GET /{$}", "GET /static/", "GET /brand.css", "GET /brand/logo", "GET /brand/background", "GET /brand/initials.svg",
		"POST /api/auth/login", "POST /api/auth/passkey/begin", "POST /api/auth/passkey/finish",
		"GET /api/setup", "POST /api/setup/begin", "POST /api/setup",
	}
	// Con sesión aunque la cuenta tenga la contraseña temporal (configurarla).
	routesSession = []string{
		"POST /api/auth/logout", "GET /api/me", "POST /api/activity", "GET /api/session",
		"POST /api/account/totp/begin", "POST /api/account/setup",
		"POST /api/account/passkeys/begin", "POST /api/account/passkeys",
	}
	// Solo administradores.
	routesAdmin = []string{
		"GET /api/users", "POST /api/users", "PUT /api/users/{id}", "POST /api/users/{id}/reset",
		"POST /api/users/{id}/disable", "POST /api/users/{id}/enable",
		"GET /api/brand", "PUT /api/brand", "PUT /api/brand/{kind}", "DELETE /api/brand/{kind}",
		"GET /api/webhooks", "POST /api/webhooks", "DELETE /api/webhooks/{id}", "POST /api/webhooks/{id}/test", "PUT /api/webhooks/{id}/lang",
		"GET /api/security", "PUT /api/security",
		"POST /api/devices/{id}/processes/kill",
		"GET /api/backups/settings", "PUT /api/backups/settings", "POST /api/backups/test", "POST /api/backups/run",
		"GET /api/backups", "GET /api/backups/file/{name}", "POST /api/backups/restore",
	}
	// El resto: cualquier técnico con la cuenta configurada.
)

// concrete arma una ruta de prueba a partir del patrón.
func concrete(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	r := strings.NewReplacer("{$}", "", "{id}", "1", "{kind}", "logo")
	path = r.Replace(path)
	if strings.HasSuffix(path, "/static/") {
		path += "console.css"
	}
	return method, path
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestEveryConsoleRouteIsProtected(t *testing.T) {
	h := newHarness(t)
	admin := h.login()
	o := withOrigin(consoleOrigin)
	params := auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}

	// Un técnico configurado y una cuenta con la contraseña temporal.
	_, secret, err := app.CreateOperator(context.Background(), h.svc.Store, h.cfg.TOTPEncKey, "tecnico", "una contraseña larga", store.RoleTechnician, params)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := auth.TOTPCode(secret, h.clk.Now())
	tech, _ := h.loginAs("tecnico", "una contraseña larga", c)
	adminOp, _ := h.svc.Store.OperatorByUsername(context.Background(), "admin")
	cu, err := h.svc.CreateUser(context.Background(), adminOp, "nueva", "", store.RoleTechnician, "")
	if err != nil {
		t.Fatal(err)
	}
	pending, _ := h.loginAs("nueva", cu.TempPassword, "")

	patterns := append([]string(nil), h.srv.console.patterns...)
	sort.Strings(patterns)
	if len(patterns) < 40 {
		t.Fatalf("muy pocas rutas registradas: %d", len(patterns))
	}
	for _, p := range patterns {
		method, path := concrete(p)
		open, session, adminOnly := contains(routesOpen, p), contains(routesSession, p), contains(routesAdmin, p)
		isWS := strings.HasPrefix(path, "/ws/")
		t.Run(p, func(t *testing.T) {
			// 1. Todo lo que cambia algo exige el Origin de la consola, también con sesión.
			if method != http.MethodGet && method != http.MethodHead {
				if w := h.do(method, "consola.test", path, nil, withCookie(admin)); w.Code != http.StatusForbidden {
					t.Errorf("sin Origin: %d (quería 403)", w.Code)
				}
			}
			if open {
				return
			}
			// 2. Sin sesión: 401.
			if w := h.do(method, "consola.test", path, nil, o); w.Code != http.StatusUnauthorized {
				t.Errorf("sin sesión: %d (quería 401)", w.Code)
			}
			// El logout cerraría las sesiones de prueba (tiene su propia prueba).
			if p == "POST /api/auth/logout" {
				return
			}
			// 3. Cuenta con la contraseña temporal: solo las rutas de configurar la cuenta.
			w := h.do(method, "consola.test", path, nil, withCookie(pending), o)
			if session {
				if w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
					t.Errorf("cuenta pendiente en una ruta de sesión: %d", w.Code)
				}
			} else if w.Code != http.StatusForbidden {
				t.Errorf("cuenta pendiente: %d (quería 403)", w.Code)
			}
			// 4. Técnico en una ruta de administrador: 403.
			if adminOnly {
				if w := h.do(method, "consola.test", path, nil, withCookie(tech), o); w.Code != http.StatusForbidden {
					t.Errorf("técnico: %d (quería 403)", w.Code)
				}
			} else if !isWS {
				// Y una ruta de técnico no le responde 401/403 a un técnico configurado.
				if w := h.do(method, "consola.test", path, nil, withCookie(tech), o); w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
					t.Errorf("técnico en una ruta suya: %d", w.Code)
				}
			}
		})
	}
	// Las listas no nombran rutas que no existen (se borró o renombró una).
	for _, list := range [][]string{routesOpen, routesSession, routesAdmin} {
		for _, p := range list {
			if !contains(patterns, p) {
				t.Errorf("la lista nombra una ruta que no existe: %s", p)
			}
		}
	}
	// Ninguna ruta de la consola existe en el host público.
	for _, p := range patterns {
		method, path := concrete(p)
		if contains([]string{"GET /healthz", "GET /{$}", "GET /static/", "GET /brand.css", "GET /brand/logo", "GET /brand/background", "GET /brand/initials.svg"}, p) {
			continue
		}
		if w := h.do(method, "ayuda.test", path, nil, withOrigin("https://ayuda.test")); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s responde en el host público: %d", p, w.Code)
		}
	}
}
