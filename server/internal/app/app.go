// Package app contiene los casos de uso: crear códigos, canjearlos, handshake del
// agente y transiciones de la sesión. La capa HTTP solo traduce peticiones.
package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"soporte/server/internal/brand"
	"soporte/server/internal/clock"
	"soporte/server/internal/codes"
	"soporte/server/internal/config"
	"soporte/server/internal/notify"
	"soporte/server/internal/presence"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/relay"
	"soporte/server/internal/store"
	"soporte/server/internal/terminal"
	"soporte/server/internal/tokens"
)

// Errores visibles para la capa HTTP. Son deliberadamente genéricos hacia afuera.
var (
	ErrInvalidCode   = errors.New("código inválido o vencido")
	ErrRateLimited   = errors.New("demasiados intentos")
	ErrTooManyCodes  = errors.New("hay demasiados códigos activos")
	ErrUnknownClient = errors.New("el cliente no existe")
)

// Auditor registra eventos de auditoría.
type Auditor interface {
	Record(ctx context.Context, e store.AuditEvent)
}

type noopAuditor struct{}

func (noopAuditor) Record(context.Context, store.AuditEvent) {}

// Service implementa los casos de uso.
type Service struct {
	Store *store.Store
	Clock clock.Clock
	Cfg   *config.Config
	Audit Auditor
	Log   *slog.Logger
	Rand  io.Reader // nil = crypto/rand
	Relay *relay.Relay
	// Presence tiene las conexiones permanentes de los equipos inscritos (puede ser nil en pruebas).
	Presence *presence.Hub
	// Terminals: terminales remotas abiertas (puede ser nil en pruebas).
	Terminals *terminal.Hub

	// android: la app de Android con la marca, ya firmada, y la clave de firma.
	android androidCache
	// backups: un respaldo o una restauración a la vez.
	backups backupRuntime
	// AfterRestore se llama después de restaurar un respaldo desde la consola: el
	// servidor tiene que reiniciarse (lo pone main).
	AfterRestore func()

	// Límites de fallos para la superficie pública (canje y handshake).
	PublicIPLimit     *ratelimit.Limiter // por IP
	PublicGlobalLimit *ratelimit.Limiter // todas las IPs juntas

	// FastPasswords usa parámetros de argon2id baratos (solo pruebas).
	FastPasswords bool

	// Último registro de device_auth_failed por IP y motivo (ver PresenceBackend.AuthFailed).
	authFailMu sync.Mutex
	authFailAt map[string]time.Time

	// Secretos TOTP propuestos por operador, hasta que se confirman (ver BeginTOTP).
	pendingMu   sync.Mutex
	pendingTOTP map[int64]pendingTOTP

	// WebAuthn (passkeys): verificador y ceremonias en curso (ver passkeys.go).
	waOnce     sync.Once
	wa         *webauthn.WebAuthn
	waErr      error
	ceremonyMu sync.Mutex
	ceremonies map[string]ceremony

	// Marca vigente en memoria (ver brand.go).
	brandMu  sync.RWMutex
	brandCur *brand.Brand

	// Sender manda los avisos por webhook (nil = sin avisos, ver notify.go).
	Sender   *notify.Sender
	notifyWG sync.WaitGroup

	// Ajustes de seguridad en memoria (ver security.go).
	secMu   sync.RWMutex
	secCur  *SecuritySettings
	secAt   time.Time
	secNets []netip.Prefix
}

const globalKey = "*"

// publicAllowed comprueba los límites antes de intentar.
func (s *Service) publicAllowed(ip string) bool {
	if s.PublicIPLimit != nil && !s.PublicIPLimit.Allowed(ip) {
		return false
	}
	if s.PublicGlobalLimit != nil && !s.PublicGlobalLimit.Allowed(globalKey) {
		return false
	}
	return true
}

// PublicAllowed expone el límite público a la capa HTTP (conexión de equipos).
func (s *Service) PublicAllowed(ip string) bool { return s.publicAllowed(ip) }

// publicFail registra un fallo en ambos límites.
func (s *Service) publicFail(ip string) {
	if s.PublicIPLimit != nil {
		s.PublicIPLimit.Fail(ip)
	}
	if s.PublicGlobalLimit != nil {
		s.PublicGlobalLimit.Fail(globalKey)
	}
}

func (s *Service) now() time.Time { return s.Clock.Now() }

func (s *Service) audit(ctx context.Context, e store.AuditEvent) {
	if e.At.IsZero() {
		e.At = s.now()
	}
	if s.Audit == nil {
		noopAuditor{}.Record(ctx, e)
	} else {
		s.Audit.Record(ctx, e)
	}
	if text, ok := eventNotice(e); ok {
		s.notifyEvent(ctx, notice{event: e.Type, data: e.Meta, text: text}, nil)
	}
}

func ptr[T any](v T) *T { return &v }

func optIP(ip string) *string {
	if ip == "" {
		return nil
	}
	return &ip
}

// NewCode es un código recién creado. Code solo existe en memoria y se devuelve una vez.
type NewCode struct {
	Session *store.SupportSession
	Code    string
}

// CodeOptions son datos opcionales de una sesión nueva.
type CodeOptions struct {
	ClientID *int64
	// CompanyID: sin PC elegida, la PC que se instale con el código queda en esta
	// empresa. Con PC, manda la empresa de la PC.
	CompanyID *int64
	Note      string
}

// CreateCode genera un código de 6 dígitos para una sesión nueva.
func (s *Service) CreateCode(ctx context.Context, op *store.Operator, ip string, opts CodeOptions) (*NewCode, error) {
	now := s.now()
	company := ""
	if opts.ClientID != nil {
		if _, err := s.Store.Client(ctx, *opts.ClientID); err != nil {
			return nil, ErrUnknownClient
		}
	} else if opts.CompanyID != nil {
		c, err := s.Store.Company(ctx, *opts.CompanyID)
		if err != nil {
			return nil, ErrUnknownCompany
		}
		company = c.Name
	}
	for attempt := 0; attempt < 8; attempt++ {
		code, err := codes.Generate(s.Rand)
		if err != nil {
			return nil, err
		}
		ss, err := s.Store.CreateCompanySession(ctx, codes.HMAC(s.Cfg.Pepper, code), op.ID, opts.ClientID, company, opts.Note, now, now.Add(s.Cfg.CodeTTL), s.Cfg.MaxActiveCodes)
		if errors.Is(err, store.ErrCodeCollision) {
			continue // otro código activo ya usa esos dígitos: probar otro
		}
		if errors.Is(err, store.ErrTooManyActive) {
			return nil, ErrTooManyCodes
		}
		if err != nil {
			return nil, err
		}
		s.audit(ctx, store.AuditEvent{Type: "code_created", Actor: "operator:" + op.Username, OperatorID: &op.ID,
			SessionID: &ss.ID, IP: optIP(ip), Meta: map[string]any{"ttl_s": int(s.Cfg.CodeTTL.Seconds())}})
		return &NewCode{Session: ss, Code: code}, nil
	}
	return nil, errors.New("no se pudo generar un código libre")
}

// Redeemed es el resultado de un canje: el ticket del agente (en claro, una sola vez).
type Redeemed struct {
	SessionID     string
	Ticket        string
	TicketExpires time.Time
	// Enroll es un token de inscripción para que el mismo programa instale el acceso
	// desatendido (la PC queda con su nombre de Windows en la empresa de la sesión).
	Enroll string
}

// Redeem canjea un código. Cualquier fallo devuelve ErrInvalidCode (sin distinguir
// entre inexistente, vencido o usado).
func (s *Service) Redeem(ctx context.Context, rawCode, ip string) (*Redeemed, error) {
	return s.redeem(ctx, rawCode, ip, "windows", s.Cfg.TicketTTL)
}

// RedeemForApp canjea el código para la app de Android: solo el ticket de la sesión,
// sin inscripción (un teléfono no queda instalado como una PC).
func (s *Service) RedeemForApp(ctx context.Context, rawCode, ip string) (*Redeemed, error) {
	return s.redeem(ctx, rawCode, ip, "android", s.Cfg.TicketTTL)
}

// macTicketTTL: la primera vez, el usuario de una Mac tiene que autorizar la app y dos
// permisos en Ajustes antes de que el programa use el ticket.
const macTicketTTL = 30 * time.Minute

// RedeemForMac canjea el código para la app de Mac (tampoco queda instalada).
func (s *Service) RedeemForMac(ctx context.Context, rawCode, ip string) (*Redeemed, error) {
	return s.redeem(ctx, rawCode, ip, "macos", max(s.Cfg.TicketTTL, macTicketTTL))
}

func (s *Service) redeem(ctx context.Context, rawCode, ip, platform string, ttl time.Duration) (*Redeemed, error) {
	now := s.now()
	if !s.publicAllowed(ip) {
		return nil, ErrRateLimited
	}
	code, err := codes.Normalize(rawCode)
	if err != nil {
		s.publicFail(ip)
		s.audit(ctx, store.AuditEvent{Type: "redeem_failed", Actor: "client", IP: optIP(ip), Meta: map[string]any{"reason": "format"}})
		return nil, ErrInvalidCode
	}
	ticket, err := tokens.New()
	if err != nil {
		return nil, err
	}
	th, _ := tokens.Hash(ticket)
	exp := now.Add(ttl)
	id, err := s.Store.RedeemCode(ctx, codes.HMAC(s.Cfg.Pepper, code), now, th, exp)
	if errors.Is(err, store.ErrNotFound) {
		s.publicFail(ip)
		s.audit(ctx, store.AuditEvent{Type: "redeem_failed", Actor: "client", IP: optIP(ip), Meta: map[string]any{"reason": "no_match"}})
		return nil, ErrInvalidCode
	}
	if err != nil {
		return nil, err
	}
	if platform != "windows" {
		s.audit(ctx, store.AuditEvent{Type: "code_redeemed", Actor: "client", SessionID: &id, IP: optIP(ip),
			Meta: map[string]any{"platform": platform}})
		return &Redeemed{SessionID: id, Ticket: ticket, TicketExpires: exp}, nil
	}
	s.audit(ctx, store.AuditEvent{Type: "code_redeemed", Actor: "client", SessionID: &id, IP: optIP(ip)})
	enroll, err := s.sessionEnrollment(ctx, id, now)
	if err != nil {
		return nil, err
	}
	return &Redeemed{SessionID: id, Ticket: ticket, TicketExpires: exp, Enroll: enroll}, nil
}

// sessionEnrollment crea el token de inscripción que viaja junto al ticket: la PC se
// inscribe con su hostname en la empresa del cliente de la sesión (o sin empresa).
func (s *Service) sessionEnrollment(ctx context.Context, sessionID string, now time.Time) (string, error) {
	ss, err := s.Store.Session(ctx, sessionID)
	if err != nil {
		return "", err
	}
	company := ""
	if ss.ClientCompany != nil {
		company = *ss.ClientCompany
	}
	tok, err := tokens.New()
	if err != nil {
		return "", err
	}
	h, _ := tokens.Hash(tok)
	if err := s.Store.CreateCompanyEnrollment(ctx, h, company, ss.ID, ss.CreatedBy, now, now.Add(s.Cfg.EnrollTTL)); err != nil {
		return "", err
	}
	return tok, nil
}

// AuditClient registra el alta o el cambio de un cliente (sin las notas).
func (s *Service) AuditClient(ctx context.Context, op *store.Operator, typ string, clientID int64, ip string) {
	s.audit(ctx, store.AuditEvent{Type: typ, Actor: "operator:" + op.Username, OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"client_id": clientID}})
}
