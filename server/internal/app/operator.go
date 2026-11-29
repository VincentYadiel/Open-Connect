package app

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"soporte/server/internal/auth"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// ErrBadCredentials es la respuesta genérica de un login fallido.
var ErrBadCredentials = errors.New("usuario, contraseña o código incorrectos")

// ErrUnauthenticated indica que no hay una sesión de operador válida.
var ErrUnauthenticated = errors.New("no autenticado")

var usernameRe = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)

// ValidUsername indica si el nombre cumple el formato permitido.
func ValidUsername(u string) bool { return usernameRe.MatchString(u) }

// LoginLimits agrupa los limitadores de login.
type LoginLimits struct {
	PerIP   *ratelimit.Limiter
	PerUser *ratelimit.Limiter
}

// LoginResult contiene el token de la cookie (en claro, una sola vez).
type LoginResult struct {
	Token    string
	Operator *store.Operator
	// SetupRequired: entró con la contraseña temporal; la sesión solo sirve para
	// elegir su contraseña y registrar el segundo factor.
	SetupRequired bool
}

// loginAttempt acompaña un intento de inicio de sesión: límites, auditoría de fallos
// y creación de la sesión. La comparten el login con TOTP y el login con passkey.
type loginAttempt struct {
	s        *Service
	ctx      context.Context
	lim      LoginLimits
	username string
	ip, ua   string
}

func (s *Service) newAttempt(ctx context.Context, lim LoginLimits, username, ip, ua string) *loginAttempt {
	return &loginAttempt{s: s, ctx: ctx, lim: lim, username: username, ip: ip, ua: ua}
}

func (a *loginAttempt) userKey() string { return "u:" + a.username }

// allowed comprueba los límites antes de intentar.
func (a *loginAttempt) allowed() error {
	if (a.lim.PerIP != nil && !a.lim.PerIP.Allowed(a.ip)) || (a.lim.PerUser != nil && !a.lim.PerUser.Allowed(a.userKey())) {
		a.s.audit(a.ctx, store.AuditEvent{Type: "login_fail", Actor: "anonymous", IP: optIP(a.ip),
			Meta: map[string]any{"username": safeUser(a.username), "reason": "rate_limited"}})
		return ErrRateLimited
	}
	return nil
}

// fail registra el fallo en los límites y la auditoría y devuelve e.
func (a *loginAttempt) fail(e error, reason string, opID *int64) error {
	if a.lim.PerIP != nil {
		a.lim.PerIP.Fail(a.ip)
	}
	if a.lim.PerUser != nil {
		a.lim.PerUser.Fail(a.userKey())
	}
	a.s.audit(a.ctx, store.AuditEvent{Type: "login_fail", Actor: "anonymous", OperatorID: opID, IP: optIP(a.ip),
		Meta: map[string]any{"username": safeUser(a.username), "reason": reason}})
	return e
}

// password verifica usuario y contraseña (argon2id, tiempo parejo si el usuario no
// existe) y que la cuenta esté activa.
func (a *loginAttempt) password(password string) (*store.Operator, error) {
	if !ValidUsername(a.username) || len(password) > 1024 {
		auth.BurnTime(password)
		return nil, a.fail(ErrBadCredentials, "unknown_user", nil)
	}
	op, err := a.s.Store.OperatorByUsername(a.ctx, a.username)
	if errors.Is(err, store.ErrNotFound) {
		auth.BurnTime(password)
		return nil, a.fail(ErrBadCredentials, "unknown_user", nil)
	}
	if err != nil {
		return nil, err
	}
	if err := auth.VerifyPassword(password, op.PasswordHash); err != nil {
		return nil, a.fail(ErrBadCredentials, "bad_password", &op.ID)
	}
	if op.Disabled {
		return nil, a.fail(ErrBadCredentials, "disabled", &op.ID)
	}
	return op, nil
}

// session crea la sesión de consola del operador ya verificado.
func (a *loginAttempt) session(op *store.Operator, method string) (*LoginResult, error) {
	now := a.s.now()
	tok, err := tokens.New()
	if err != nil {
		return nil, err
	}
	th, _ := tokens.Hash(tok)
	if err := a.s.Store.CreateOperatorSession(a.ctx, th, op.ID, now, now.Add(a.s.Cfg.OperatorTTL), a.ip, a.ua); err != nil {
		return nil, err
	}
	if a.lim.PerUser != nil {
		a.lim.PerUser.Reset(a.userKey())
	}
	a.s.checkNewLogin(a.ctx, op, a.ip, a.ua)
	meta := map[string]any{"method": method}
	if op.SetupRequired() {
		meta["setup_required"] = true
	}
	a.s.audit(a.ctx, store.AuditEvent{Type: "login_ok", Actor: "operator:" + op.Username, OperatorID: &op.ID, IP: optIP(a.ip), Meta: meta})
	return &LoginResult{Token: tok, Operator: op, SetupRequired: op.SetupRequired()}, nil
}

// Login verifica usuario, contraseña (argon2id) y TOTP (con anti-replay) y crea una
// sesión. Con la contraseña temporal de una cuenta nueva o restablecida no hace falta
// el TOTP: la sesión solo sirve para completar la configuración (ver requireOperator).
func (s *Service) Login(ctx context.Context, lim LoginLimits, username, password, totpCode, ip, userAgent string) (*LoginResult, error) {
	a := s.newAttempt(ctx, lim, username, ip, userAgent)
	if err := a.allowed(); err != nil {
		return nil, err
	}
	op, err := a.password(password)
	if err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case op.TempPasswordUntil != nil:
		if !now.Before(*op.TempPasswordUntil) {
			return nil, a.fail(ErrTempExpired, "temp_expired", &op.ID)
		}
		return a.session(op, "temp_password")
	case !op.HasTOTP():
		return nil, a.fail(ErrBadCredentials, "no_totp", &op.ID)
	}
	secret, err := auth.Open(s.Cfg.TOTPEncKey, op.TOTPSecretEnc, []byte(op.Username))
	if err != nil {
		return nil, errors.New("no se pudo descifrar el secreto TOTP (¿TOTP_ENC_KEY cambió?)")
	}
	step, ok := auth.MatchTOTP(string(secret), totpCode, now)
	if !ok {
		return nil, a.fail(ErrBadCredentials, "bad_totp", &op.ID)
	}
	fresh, err := s.Store.AdvanceTOTPStep(ctx, op.ID, step)
	if err != nil {
		return nil, err
	}
	if !fresh {
		return nil, a.fail(ErrBadCredentials, "totp_replay", &op.ID)
	}
	return a.session(op, "totp")
}

// Authenticate devuelve el operador de un token de cookie vigente.
func (s *Service) Authenticate(ctx context.Context, token string) (*store.Operator, error) {
	th, err := tokens.Hash(token)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	now := s.now()
	op, err := s.Store.OperatorBySession(ctx, th, now, now.Add(-s.IdleTimeout(ctx)))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthenticated
	}
	return op, err
}

// Logout revoca la sesión del token.
func (s *Service) Logout(ctx context.Context, op *store.Operator, token, ip string) error {
	th, err := tokens.Hash(token)
	if err != nil {
		return nil
	}
	if err := s.Store.RevokeOperatorSession(ctx, th, s.now()); err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "logout", Actor: "operator:" + op.Username, OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}

// CreateOperator crea un operador y devuelve el URI otpauth:// y el secreto TOTP
// para cargarlo en la app de autenticación. Solo lo usa la CLI de administración.
func CreateOperator(ctx context.Context, st *store.Store, totpKey []byte, username, password, role string, params auth.Params) (uri, secret string, err error) {
	if !store.ValidRole(role) {
		return "", "", errors.New("rol inválido: admin o technician")
	}
	if !ValidUsername(username) {
		return "", "", errors.New("usuario inválido: 3-32 caracteres a-z 0-9 . _ -")
	}
	if len(password) < auth.MinPasswordLen {
		return "", "", errors.New("la contraseña debe tener al menos 12 caracteres")
	}
	secret, uri, err = auth.NewTOTP("Open Connect", username)
	if err != nil {
		return "", "", err
	}
	if err := createOperator(ctx, st, totpKey, username, password, secret, role, params); err != nil {
		return "", "", err
	}
	return uri, secret, nil
}

// createOperator guarda el operador con un secreto TOTP ya generado.
func createOperator(ctx context.Context, st *store.Store, totpKey []byte, username, password, secret, role string, params auth.Params) error {
	if !ValidUsername(username) {
		return errors.New("usuario inválido: 3-32 caracteres a-z 0-9 . _ -")
	}
	if len(password) < auth.MinPasswordLen {
		return errors.New("la contraseña debe tener al menos 12 caracteres")
	}
	hash, err := auth.HashPassword(password, params)
	if err != nil {
		return err
	}
	enc, err := auth.Seal(totpKey, []byte(secret), []byte(username))
	if err != nil {
		return err
	}
	_, err = st.CreateOperator(ctx, username, hash, enc, role)
	return err
}

// ResetTOTP genera un secreto TOTP nuevo para un operador existente.
func ResetTOTP(ctx context.Context, st *store.Store, totpKey []byte, username string) (uri, secret string, err error) {
	secret, uri, err = auth.NewTOTP("Open Connect", username)
	if err != nil {
		return "", "", err
	}
	enc, err := auth.Seal(totpKey, []byte(secret), []byte(username))
	if err != nil {
		return "", "", err
	}
	return uri, secret, st.SetOperatorTOTP(ctx, username, enc)
}

// SetRole cambia el rol de un operador (CLI).
func SetRole(ctx context.Context, st *store.Store, username, role string) error {
	if !store.ValidRole(role) {
		return errors.New("rol inválido: admin o technician")
	}
	return st.SetOperatorRole(ctx, username, role)
}

// ValidDisplayName: 1 a 40 caracteres imprimibles (se muestra al cliente en la barra).
func ValidDisplayName(n string) bool {
	if !utf8.ValidString(n) || n != strings.TrimSpace(n) {
		return false
	}
	c := utf8.RuneCountInString(n)
	if c < 1 || c > 40 {
		return false
	}
	for _, r := range n {
		if unicode.IsControl(r) || r == '<' || r == '>' {
			return false
		}
	}
	return true
}

// SetDisplayName cambia el nombre que ve el cliente (vacío = usar el usuario).
func SetDisplayName(ctx context.Context, st *store.Store, username, name string) error {
	if name != "" && !ValidDisplayName(name) {
		return errors.New("nombre inválido: 1-40 caracteres, sin < ni >")
	}
	return st.SetOperatorDisplayName(ctx, username, name)
}

// safeUser evita guardar en la auditoría texto arbitrario largo (por ejemplo, una
// contraseña pegada por error en el campo de usuario).
func safeUser(u string) string {
	if ValidUsername(u) {
		return u
	}
	return "(inválido)"
}
