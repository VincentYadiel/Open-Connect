// Package config carga la configuración desde variables de entorno.
//
// Los secretos se pueden pasar como NOMBRE o como NOMBRE_FILE (ruta a un archivo),
// que es lo que usa Docker Compose con `secrets:`.
package config

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config es la configuración completa del servidor.
type Config struct {
	ListenAddr string

	DatabaseURL string
	DBPassword  string // opcional: se inyecta en DatabaseURL si la URL no trae contraseña

	PublicHost  string // ej. ayuda.example.com
	ConsoleHost string // ej. consola.example.com
	// PublicHostAliases: nombres viejos del host público que se siguen aceptando
	// mientras las PCs instaladas se mudan al nombre nuevo (PUBLIC_HOST_ALIASES).
	PublicHostAliases []string
	Scheme            string // https (por defecto); http solo para pruebas locales

	Pepper     []byte // >= 32 bytes, para HMAC de los códigos
	TOTPEncKey []byte // exactamente 32 bytes, AES-256-GCM

	// UpdateSigningKey: semilla Ed25519 (32 bytes) con la que este servidor firma el
	// agente para las actualizaciones. Si falta, no hay actualizaciones desde la consola.
	UpdateSigningKey []byte
	// SetupCode: código del asistente de primer arranque (crear el administrador).
	SetupCode string
	// ConsoleAllowed: si no está vacío, solo esas redes pueden abrir la consola.
	ConsoleAllowed []netip.Prefix

	CodeTTL           time.Duration
	TicketTTL         time.Duration
	WSTokenTTL        time.Duration
	EnrollTTL         time.Duration // vida del token de inscripción (instalador desatendido)
	OperatorTTL       time.Duration
	MaxActiveCodes    int
	AuditRetention    time.Duration
	TrustedProxies    []netip.Prefix
	ClientIPHeader    string
	AgentExePath      string
	AgentDownloadName string
	// BackupDir: carpeta del servidor para respaldos (BACKUP_DIR; vacía = no hay).
	BackupDir string
	// WebhookAllowPrivate permite avisos a webhooks en la red local (WEBHOOK_ALLOW_PRIVATE=1).
	WebhookAllowPrivate bool

	RedeemFailsPerIP     int
	RedeemIPWindow       time.Duration
	RedeemFailsGlobal    int
	RedeemGlobalWindow   time.Duration
	LoginFailsPerIP      int
	LoginFailsPerUser    int
	LoginWindow          time.Duration
	MaxVideoFrameBytes   int
	MaxControlFrameBytes int
}

// Getenv permite inyectar el entorno en pruebas.
type Getenv func(string) string

// Load lee la configuración del entorno del proceso.
func Load() (*Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom lee la configuración usando getenv.
func LoadFrom(getenv Getenv) (*Config, error) {
	l := loader{getenv: getenv}
	c := &Config{
		ListenAddr:          l.str("LISTEN_ADDR", ":8080"),
		DatabaseURL:         l.secret("DATABASE_URL", true),
		DBPassword:          l.secret("DB_PASSWORD", false),
		PublicHost:          l.str("PUBLIC_HOST", ""),
		ConsoleHost:         l.str("CONSOLE_HOST", ""),
		Scheme:              l.str("PUBLIC_SCHEME", "https"),
		CodeTTL:             l.dur("CODE_TTL", 10*time.Minute),
		TicketTTL:           l.dur("TICKET_TTL", 15*time.Minute),
		WSTokenTTL:          l.dur("WS_TOKEN_TTL", 30*time.Second),
		EnrollTTL:           l.dur("ENROLL_TTL", 24*time.Hour),
		OperatorTTL:         l.dur("OPERATOR_SESSION_TTL", 12*time.Hour),
		MaxActiveCodes:      l.int("MAX_ACTIVE_CODES", 20),
		AuditRetention:      l.dur("AUDIT_RETENTION", 365*24*time.Hour),
		ClientIPHeader:      l.str("CLIENT_IP_HEADER", "X-Real-IP"),
		AgentExePath:        l.str("AGENT_EXE_PATH", "/agent/OpenConnect.exe"),
		BackupDir:           l.str("BACKUP_DIR", ""),
		AgentDownloadName:   l.str("AGENT_DOWNLOAD_NAME", "OpenConnect.exe"),
		WebhookAllowPrivate: l.str("WEBHOOK_ALLOW_PRIVATE", "") == "1",

		RedeemFailsPerIP:     l.int("REDEEM_FAILS_PER_IP", 5),
		RedeemIPWindow:       l.dur("REDEEM_IP_WINDOW", 15*time.Minute),
		RedeemFailsGlobal:    l.int("REDEEM_FAILS_GLOBAL", 30),
		RedeemGlobalWindow:   l.dur("REDEEM_GLOBAL_WINDOW", time.Minute),
		LoginFailsPerIP:      l.int("LOGIN_FAILS_PER_IP", 10),
		LoginFailsPerUser:    l.int("LOGIN_FAILS_PER_USER", 5),
		LoginWindow:          l.dur("LOGIN_WINDOW", 15*time.Minute),
		MaxVideoFrameBytes:   l.int("MAX_VIDEO_FRAME_BYTES", 4<<20),
		MaxControlFrameBytes: l.int("MAX_CONTROL_FRAME_BYTES", 4<<10),
	}
	c.Pepper = l.key("PEPPER", 32, 0)
	c.TOTPEncKey = l.key("TOTP_ENC_KEY", 32, 32)
	c.TrustedProxies = l.prefixes("TRUSTED_PROXY_CIDRS")
	c.ConsoleAllowed = l.prefixes("CONSOLE_ALLOWED_CIDRS")
	if raw := l.secret("UPDATE_SIGNING_KEY", false); raw != "" {
		if b, err := decodeKey(raw); err != nil || len(b) != 32 {
			l.errs = append(l.errs, errors.New("UPDATE_SIGNING_KEY: debe ser una clave de 32 bytes en base64 o hex"))
		} else {
			c.UpdateSigningKey = b
		}
	}
	c.SetupCode = l.secret("SETUP_CODE", false)

	if c.PublicHost == "" {
		l.errs = append(l.errs, errors.New("PUBLIC_HOST es obligatorio"))
	}
	if c.ConsoleHost == "" {
		l.errs = append(l.errs, errors.New("CONSOLE_HOST es obligatorio"))
	}
	for _, a := range splitList(l.str("PUBLIC_HOST_ALIASES", "")) {
		switch {
		case strings.ContainsAny(a, "/ @"):
			l.errs = append(l.errs, fmt.Errorf("PUBLIC_HOST_ALIASES: %q no es un nombre de host", a))
		case strings.EqualFold(hostOnly(a), hostOnly(c.PublicHost)) || strings.EqualFold(hostOnly(a), hostOnly(c.ConsoleHost)):
			l.errs = append(l.errs, fmt.Errorf("PUBLIC_HOST_ALIASES: %q es el nombre actual de la ayuda o de la consola", a))
		default:
			c.PublicHostAliases = append(c.PublicHostAliases, a)
		}
	}
	if c.PublicHost != "" && c.PublicHost == c.ConsoleHost {
		l.errs = append(l.errs, errors.New("PUBLIC_HOST y CONSOLE_HOST deben ser distintos"))
	}
	if c.Scheme != "https" && c.Scheme != "http" {
		l.errs = append(l.errs, errors.New("PUBLIC_SCHEME debe ser https o http"))
	}
	if c.MaxActiveCodes < 1 {
		l.errs = append(l.errs, errors.New("MAX_ACTIVE_CODES debe ser >= 1"))
	}
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return c, nil
}

// LoadDBOnly carga solo lo necesario para comandos que tocan la base de datos
// (migrate, admin). No exige hosts.
func LoadDBOnly(getenv Getenv) (dbURL, dbPassword string, totpKey []byte, err error) {
	l := loader{getenv: getenv}
	dbURL = l.secret("DATABASE_URL", true)
	dbPassword = l.secret("DB_PASSWORD", false)
	totpKey = l.key("TOTP_ENC_KEY", 32, 32)
	return dbURL, dbPassword, totpKey, errors.Join(l.errs...)
}

// PublicOrigin devuelve el origen del host público, ej. https://ayuda.example.
func (c *Config) PublicOrigin() string { return c.Scheme + "://" + c.PublicHost }

// AgentWSURL es la URL del WebSocket del agente, ej. wss://ayuda.example/ws/agent.
func (c *Config) AgentWSURL() string { return c.AgentWSURLFor(c.PublicHost) }

// AgentWSURLFor es AgentWSURL con otro nombre del host público (uno viejo, durante una mudanza).
func (c *Config) AgentWSURLFor(host string) string {
	scheme := "wss"
	if c.Scheme == "http" {
		scheme = "ws"
	}
	return scheme + "://" + host + "/ws/agent"
}

// OriginFor es el origen de un nombre del host público.
func (c *Config) OriginFor(host string) string { return c.Scheme + "://" + host }

// PublicHostFor devuelve el nombre configurado (el actual o uno viejo) que corresponde
// al host de una petición (sin distinguir mayúsculas ni puerto), o "" si no es público.
func (c *Config) PublicHostFor(reqHost string) string {
	h := hostOnly(reqHost)
	if h == "" {
		return ""
	}
	if h == hostOnly(c.PublicHost) {
		return c.PublicHost
	}
	for _, a := range c.PublicHostAliases {
		if h == hostOnly(a) {
			return a
		}
	}
	return ""
}

// hostOnly quita el puerto y pasa a minúsculas.
func hostOnly(h string) string {
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return strings.ToLower(h)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// DeviceWSTokenTTL es la vida del token WS de una sesión desatendida: el servicio
// tiene que lanzar el proceso auxiliar antes de usarlo, así que es un poco más larga.
func (c *Config) DeviceWSTokenTTL() time.Duration { return max(c.WSTokenTTL, time.Minute) }

// ConsoleOrigin devuelve el origen de la consola, ej. https://consola.example.
func (c *Config) ConsoleOrigin() string { return c.Scheme + "://" + c.ConsoleHost }

type loader struct {
	getenv Getenv
	errs   []error
}

func (l *loader) str(name, def string) string {
	if v := strings.TrimSpace(l.getenv(name)); v != "" {
		return v
	}
	return def
}

func (l *loader) int(name string, def int) int {
	v := l.getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s: entero inválido", name))
		return def
	}
	return n
}

func (l *loader) dur(name string, def time.Duration) time.Duration {
	v := l.getenv(name)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		l.errs = append(l.errs, fmt.Errorf("%s: duración inválida", name))
		return def
	}
	return d
}

// secret lee NAME o, si no existe, el contenido del archivo NAME_FILE.
// Nunca incluye el valor en los mensajes de error.
func (l *loader) secret(name string, required bool) string {
	v := l.getenv(name)
	if v == "" {
		if path := l.getenv(name + "_FILE"); path != "" {
			b, err := os.ReadFile(path)
			if err != nil {
				l.errs = append(l.errs, fmt.Errorf("%s_FILE: no se pudo leer el archivo", name))
				return ""
			}
			v = string(b)
		}
	}
	v = strings.TrimSpace(v)
	if v == "" && required {
		l.errs = append(l.errs, fmt.Errorf("%s (o %s_FILE) es obligatorio", name, name))
	}
	return v
}

// key decodifica una clave en base64 (estándar o URL) o hex, con longitud mínima y,
// si exact > 0, exacta.
func (l *loader) key(name string, min, exact int) []byte {
	raw := l.secret(name, true)
	if raw == "" {
		return nil
	}
	b, err := decodeKey(raw)
	if err != nil {
		l.errs = append(l.errs, fmt.Errorf("%s: debe ser base64 o hex", name))
		return nil
	}
	if exact > 0 && len(b) != exact {
		l.errs = append(l.errs, fmt.Errorf("%s: debe tener exactamente %d bytes", name, exact))
		return nil
	}
	if len(b) < min {
		l.errs = append(l.errs, fmt.Errorf("%s: debe tener al menos %d bytes", name, min))
		return nil
	}
	return b
}

func decodeKey(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil {
		return b, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("formato de clave inválido")
}

func (l *loader) prefixes(name string) []netip.Prefix {
	v := strings.TrimSpace(l.getenv(name))
	if v == "" {
		return nil
	}
	var out []netip.Prefix
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			l.errs = append(l.errs, fmt.Errorf("%s: CIDR inválido %q", name, part))
			continue
		}
		out = append(out, p.Masked())
	}
	return out
}
