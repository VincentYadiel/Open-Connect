// Package httpapi expone la API HTTP, el relay WebSocket y la web embebida.
package httpapi

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/clientip"
	"soporte/server/internal/config"
)

// Server agrupa las dependencias de los handlers.
type Server struct {
	cfg *config.Config
	log *slog.Logger
	ips *clientip.Resolver
	svc *app.Service

	loginLimits app.LoginLimits

	public  *routeMux // ayuda.<dominio>
	console *routeMux // consola.<dominio>
}

// routeMux es un http.ServeMux que anota los patrones registrados (la prueba de
// permisos recorre todas las rutas y exige que cada una esté clasificada).
type routeMux struct {
	*http.ServeMux
	patterns []string
}

func newRouteMux() *routeMux { return &routeMux{ServeMux: http.NewServeMux()} }

func (m *routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, h)
}

func (m *routeMux) Handle(pattern string, h http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, h)
}

// Deps son las dependencias del servidor HTTP.
type Deps struct {
	Service     *app.Service
	LoginLimits app.LoginLimits
}

// New crea el servidor HTTP.
func New(cfg *config.Config, log *slog.Logger, d Deps) *Server {
	s := &Server{
		cfg: cfg, log: log, svc: d.Service, loginLimits: d.LoginLimits,
		ips:    &clientip.Resolver{Trusted: cfg.TrustedProxies, Header: cfg.ClientIPHeader},
		public: newRouteMux(), console: newRouteMux(),
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.public.HandleFunc("GET /healthz", s.healthz)
	s.console.HandleFunc("GET /healthz", s.healthz)

	static := staticHandler()
	s.public.HandleFunc("GET /{$}", s.handlePublicPage)
	s.public.Handle("GET /static/", static)
	s.console.HandleFunc("GET /{$}", s.handleConsolePage)
	s.console.Handle("GET /static/", static)
	// Marca propia: estilos e imágenes (en los dos hosts).
	for _, mux := range []*routeMux{s.public, s.console} {
		mux.HandleFunc("GET /brand.css", s.handleBrandCSS)
		mux.HandleFunc("GET /brand/initials.svg", s.handleBrandInitials)
		mux.HandleFunc("GET /brand/logo", s.serveAsset(app.BrandLogo))
		mux.HandleFunc("GET /brand/background", s.serveAsset(app.BrandBackground))
	}
	// El agente baja el ícono de la marca (comprueba el hash que le dio la presencia).
	s.public.HandleFunc("GET /api/device/brand-icon", s.serveAsset("icon"))

	// Público: canje de código y handshake del agente.
	s.public.HandleFunc("POST /api/public/redeem", s.handleRedeem)
	s.public.HandleFunc("GET /android/app.apk", s.handleAndroidAPK)
	s.public.HandleFunc("GET /instalar", s.handleInstallPage)
	s.public.HandleFunc("POST /api/public/installer", s.handlePublicInstaller)
	s.public.HandleFunc("POST /api/agent/handshake", s.handleHandshake)
	s.public.HandleFunc("GET /ws/agent", s.handleAgentWS)
	// Acceso desatendido: inscripción del equipo y conexión permanente del servicio.
	s.public.HandleFunc("POST /api/device/enroll", s.handleEnroll)
	s.public.HandleFunc("GET /ws/device", s.handleDeviceWS)
	s.public.HandleFunc("GET /ws/device/terminal", s.handleDeviceTerminalWS)
	s.public.HandleFunc("GET /api/device/agent", s.handleAgentDownload)

	// Consola del operador.
	s.console.HandleFunc("POST /api/auth/login", s.requireOrigin(s.handleLogin))
	s.console.HandleFunc("POST /api/auth/passkey/begin", s.requireOrigin(s.handlePasskeyLoginBegin))
	s.console.HandleFunc("POST /api/auth/passkey/finish", s.requireOrigin(s.handlePasskeyLoginFinish))
	s.console.HandleFunc("GET /api/setup", s.handleSetupStatus)
	s.console.HandleFunc("POST /api/setup/begin", s.requireOrigin(s.handleSetupBegin))
	s.console.HandleFunc("POST /api/setup", s.requireOrigin(s.handleSetupFinish))
	s.console.HandleFunc("POST /api/auth/logout", s.requireOrigin(s.requireSession(s.handleLogout)))
	s.console.HandleFunc("GET /api/me", s.requireSession(s.handleMe))
	// Cierre por inactividad: señal de actividad y tiempo restante.
	s.console.HandleFunc("POST /api/activity", s.requireOrigin(s.requireSession(s.handleActivity)))
	s.console.HandleFunc("GET /api/session", s.requireSession(s.handleSessionStatus))
	s.console.HandleFunc("GET /api/backups/settings", s.requireAdmin(s.handleGetBackupSettings))
	s.console.HandleFunc("PUT /api/backups/settings", s.requireOrigin(s.requireAdmin(s.handleSaveBackupSettings)))
	s.console.HandleFunc("POST /api/backups/test", s.requireOrigin(s.requireAdmin(s.handleTestBackup)))
	s.console.HandleFunc("POST /api/backups/run", s.requireOrigin(s.requireAdmin(s.handleRunBackup)))
	s.console.HandleFunc("GET /api/backups", s.requireAdmin(s.handleListBackups))
	s.console.HandleFunc("GET /api/backups/file/{name}", s.requireAdmin(s.handleDownloadBackup))
	s.console.HandleFunc("POST /api/backups/restore", s.requireOrigin(s.requireAdmin(s.handleRestoreBackup)))
	s.console.HandleFunc("GET /api/security", s.requireAdmin(s.handleGetSecurity))
	s.console.HandleFunc("PUT /api/security", s.requireOrigin(s.requireAdmin(s.handleUpdateSecurity)))
	// Propia cuenta: configurar (con la contraseña temporal), contraseña y TOTP.
	s.console.HandleFunc("POST /api/account/totp/begin", s.requireOrigin(s.requireSession(s.handleBeginTOTP)))
	s.console.HandleFunc("POST /api/account/setup", s.requireOrigin(s.requireSession(s.handleSetupAccount)))
	s.console.HandleFunc("POST /api/account/password", s.requireOrigin(s.requireOperator(s.handleChangePassword)))
	s.console.HandleFunc("POST /api/account/totp", s.requireOrigin(s.requireOperator(s.handleReplaceTOTP)))
	s.console.HandleFunc("POST /api/account/totp/remove", s.requireOrigin(s.requireOperator(s.handleRemoveTOTP)))
	s.console.HandleFunc("GET /api/account/passkeys", s.requireOperator(s.handleListPasskeys))
	s.console.HandleFunc("POST /api/account/passkeys/begin", s.requireOrigin(s.requireSession(s.handlePasskeyRegisterBegin)))
	s.console.HandleFunc("POST /api/account/passkeys", s.requireOrigin(s.requireSession(s.handlePasskeyRegisterFinish)))
	s.console.HandleFunc("DELETE /api/account/passkeys/{id}", s.requireOrigin(s.requireOperator(s.handleDeletePasskey)))
	// Usuarios (solo administradores).
	s.console.HandleFunc("GET /api/brand", s.requireAdmin(s.handleGetBrand))
	s.console.HandleFunc("PUT /api/brand", s.requireOrigin(s.requireAdmin(s.handleUpdateBrand)))
	s.console.HandleFunc("PUT /api/brand/{kind}", s.requireOrigin(s.requireAdmin(s.handleSetBrandImage)))
	s.console.HandleFunc("DELETE /api/brand/{kind}", s.requireOrigin(s.requireAdmin(s.handleDeleteBrandImage)))
	// Avisos por webhook: generales (administradores) y el propio de cada usuario.
	s.console.HandleFunc("GET /api/webhooks", s.requireAdmin(s.handleListWebhooks))
	s.console.HandleFunc("POST /api/webhooks", s.requireOrigin(s.requireAdmin(s.handleAddWebhook)))
	s.console.HandleFunc("DELETE /api/webhooks/{id}", s.requireOrigin(s.requireAdmin(s.handleDeleteWebhook)))
	s.console.HandleFunc("POST /api/webhooks/{id}/test", s.requireOrigin(s.requireAdmin(s.handleTestWebhook)))
	s.console.HandleFunc("PUT /api/webhooks/{id}/lang", s.requireOrigin(s.requireAdmin(s.handleWebhookLang(false))))
	s.console.HandleFunc("GET /api/account/webhook", s.requireOperator(s.handleGetMyWebhook))
	s.console.HandleFunc("PUT /api/account/webhook", s.requireOrigin(s.requireOperator(s.handleSetMyWebhook)))
	s.console.HandleFunc("DELETE /api/account/webhook", s.requireOrigin(s.requireOperator(s.handleDeleteMyWebhook)))
	s.console.HandleFunc("POST /api/account/webhook/test", s.requireOrigin(s.requireOperator(s.handleTestMyWebhook)))
	s.console.HandleFunc("PUT /api/account/webhook/lang", s.requireOrigin(s.requireOperator(s.handleWebhookLang(true))))
	s.console.HandleFunc("GET /api/users", s.requireAdmin(s.handleListUsers))
	s.console.HandleFunc("POST /api/users", s.requireOrigin(s.requireAdmin(s.handleCreateUser)))
	s.console.HandleFunc("PUT /api/users/{id}", s.requireOrigin(s.requireAdmin(s.handleUpdateUser)))
	s.console.HandleFunc("POST /api/users/{id}/reset", s.requireOrigin(s.requireAdmin(s.handleResetUser)))
	s.console.HandleFunc("POST /api/users/{id}/disable", s.requireOrigin(s.requireAdmin(s.handleSetUserDisabled(true))))
	s.console.HandleFunc("POST /api/users/{id}/enable", s.requireOrigin(s.requireAdmin(s.handleSetUserDisabled(false))))
	s.console.HandleFunc("GET /api/sessions", s.requireOperator(s.handleListSessions))
	s.console.HandleFunc("POST /api/sessions", s.requireOrigin(s.requireOperator(s.handleCreateSession)))
	s.console.HandleFunc("GET /api/sessions/{id}", s.requireOperator(s.handleGetSession))
	s.console.HandleFunc("POST /api/sessions/{id}/end", s.requireOrigin(s.requireOperator(s.handleEndSession)))
	s.console.HandleFunc("GET /api/agent/latest", s.requireOperator(s.handleLatestAgent))
	s.console.HandleFunc("POST /api/devices/{id}/update", s.requireOrigin(s.requireOperator(s.handleUpdateDevice)))
	s.console.HandleFunc("GET /api/devices/{id}/processes", s.requireOperator(s.handleListProcesses))
	s.console.HandleFunc("POST /api/devices/{id}/processes/kill", s.requireOrigin(s.requireAdmin(s.handleKillProcess)))
	s.console.HandleFunc("POST /api/devices/{id}/inventory", s.requireOrigin(s.requireOperator(s.handleRefreshInventory)))
	s.console.HandleFunc("GET /api/devices/{id}/services", s.requireOperator(s.handleListServices))
	s.console.HandleFunc("POST /api/devices/{id}/services", s.requireOrigin(s.requireOperator(s.handleServiceAction)))
	s.console.HandleFunc("POST /api/devices/{id}/terminal", s.requireOrigin(s.requireOperator(s.handleOpenTerminal)))
	s.console.HandleFunc("GET /ws/terminal/{id}", s.requireOperator(s.handleTerminalWS))
	s.console.HandleFunc("POST /api/sessions/{id}/sas", s.requireOrigin(s.requireOperator(s.handleSessionSAS)))
	s.console.HandleFunc("GET /ws/console/{id}", s.requireOperator(s.handleConsoleWS))
	s.console.HandleFunc("GET /api/audit", s.requireOperator(s.handleAudit))
	s.console.HandleFunc("GET /api/clients", s.requireOperator(s.handleListClients))
	s.console.HandleFunc("POST /api/clients", s.requireOrigin(s.requireOperator(s.handleCreateClient)))
	s.console.HandleFunc("PUT /api/clients/{id}", s.requireOrigin(s.requireOperator(s.handleUpdateClient)))
	s.console.HandleFunc("DELETE /api/clients/{id}", s.requireOrigin(s.requireOperator(s.handleDeleteClient)))
	s.console.HandleFunc("POST /api/clients/{id}/installer", s.requireOrigin(s.requireOperator(s.handleInstaller)))
	s.console.HandleFunc("POST /api/installer", s.requireOrigin(s.requireOperator(s.handleCompanyInstaller)))
	s.console.HandleFunc("GET /api/companies", s.requireOperator(s.handleListCompanies))
	s.console.HandleFunc("POST /api/companies", s.requireOrigin(s.requireOperator(s.handleCreateCompany)))
	s.console.HandleFunc("PUT /api/companies/{id}", s.requireOrigin(s.requireOperator(s.handleRenameCompany)))
	s.console.HandleFunc("DELETE /api/companies/{id}", s.requireOrigin(s.requireOperator(s.handleDeleteCompany)))
	s.console.HandleFunc("GET /api/companies/{id}/installers", s.requireOperator(s.handleListInstallers))
	s.console.HandleFunc("POST /api/companies/{id}/installers", s.requireOrigin(s.requireOperator(s.handleCreateInstaller)))
	s.console.HandleFunc("DELETE /api/installers/{id}", s.requireOrigin(s.requireOperator(s.handleDeleteInstaller)))
	s.console.HandleFunc("GET /api/installers/{id}/file", s.requireOperator(s.handleInstallerFile))
	s.console.HandleFunc("POST /api/clients/move", s.requireOrigin(s.requireOperator(s.handleMoveClients)))
	s.console.HandleFunc("GET /api/devices", s.requireOperator(s.handleListDevices))
	s.console.HandleFunc("POST /api/devices/{id}/connect", s.requireOrigin(s.requireOperator(s.handleConnectDevice)))
	s.console.HandleFunc("POST /api/devices/{id}/revoke", s.requireOrigin(s.requireOperator(s.handleRevokeDevice)))
}

// consoleAllowed aplica CONSOLE_ALLOWED_CIDRS (vacío = cualquier red).
// consoleAllowed aplica las dos listas de redes: CONSOLE_ALLOWED_CIDRS (del servidor)
// y la del panel Seguridad. Si las dos tienen redes, la IP tiene que estar en ambas.
func (s *Server) consoleAllowed(r *http.Request) bool {
	if s.svc != nil && !s.svc.ConsoleAllowed(r.Context(), s.clientIP(r)) {
		return false
	}
	if len(s.cfg.ConsoleAllowed) == 0 {
		return true
	}
	ip, err := netip.ParseAddr(s.clientIP(r))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range s.cfg.ConsoleAllowed {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Handler devuelve el handler raíz, que enruta por host.
func (s *Server) Handler() http.Handler {
	root := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Los hosts configurados pueden llevar puerto (pruebas locales: 127.0.0.1:PUERTO).
		// El host público incluye sus nombres viejos (mudanza de dominio).
		if s.cfg.PublicHostFor(r.Host) != "" {
			s.public.ServeHTTP(w, r)
			return
		}
		switch hostOnly(r.Host) {
		case hostOnly(s.cfg.ConsoleHost):
			if !s.consoleAllowed(r) {
				writeErr(w, http.StatusForbidden, "la consola no está disponible desde esta red")
				return
			}
			s.console.ServeHTTP(w, r)
		default:
			// /healthz responde en cualquier host para el healthcheck del contenedor.
			if r.URL.Path == "/healthz" {
				s.healthz(w, r)
				return
			}
			http.Error(w, "host desconocido", http.StatusMisdirectedRequest)
		}
	})
	return accessLog(s.log, s.clientIP, s.securityHeaders(root))
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok\n"))
}

// clientIP devuelve la IP real del cliente (ver paquete clientip).
func (s *Server) clientIP(r *http.Request) string { return s.ips.IP(r) }

func hostOnly(h string) string {
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return strings.ToLower(h)
}
