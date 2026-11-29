package app

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// Usuarios de la consola: alta con contraseña temporal, roles, desactivar y
// restablecer (solo administradores), y la configuración de la propia cuenta.

// TempPasswordTTL es cuánto vale la contraseña temporal de una cuenta nueva o restablecida.
const TempPasswordTTL = 72 * time.Hour

// pendingTOTPTTL es cuánto se guarda un secreto TOTP propuesto hasta confirmarlo.
const pendingTOTPTTL = 10 * time.Minute

var (
	ErrForbidden        = errors.New("solo un administrador puede hacer esto")
	ErrSelf             = errors.New("no puedes hacer esto con tu propia cuenta")
	ErrUserNotFound     = errors.New("el usuario no existe")
	ErrTempExpired      = errors.New("la contraseña temporal venció; pide otra a un administrador")
	ErrSetupDone        = errors.New("la cuenta ya está configurada")
	ErrSetupPending     = errors.New("primero completa la configuración de tu cuenta")
	ErrSamePassword     = errors.New("elige una contraseña distinta de la temporal")
	ErrWrongPassword    = errors.New("la contraseña actual no es correcta")
	ErrNoPendingTOTP    = errors.New("primero genera la clave de la app de autenticación")
	ErrBadTOTPCode      = errors.New("el código de la app de autenticación no coincide")
	ErrPasswordTooShort = errors.New("la contraseña debe tener al menos 12 caracteres")
)

// InvalidError es un dato mal formado que manda el usuario (la capa HTTP lo
// responde con 400 y el mensaje tal cual).
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Invalid crea un InvalidError.
func Invalid(msg string) error { return &InvalidError{Msg: msg} }

type pendingTOTP struct {
	secret  string
	expires time.Time
}

// tempAlphabet no tiene caracteres que se confunden (0/o, 1/l/i).
const tempAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

// newTempPassword genera 16 caracteres en grupos de 4 (unos 79 bits).
func newTempPassword(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	var b strings.Builder
	buf := make([]byte, 1)
	limit := byte(256 - 256%len(tempAlphabet)) // descarta el sesgo del módulo
	for n := 0; n < 16; {
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		if buf[0] >= limit {
			continue
		}
		if n > 0 && n%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(tempAlphabet[int(buf[0])%len(tempAlphabet)])
		n++
	}
	return b.String(), nil
}

func validNewPassword(p string) error {
	if len(p) < auth.MinPasswordLen {
		return ErrPasswordTooShort
	}
	if len(p) > 1024 {
		return Invalid("la contraseña es demasiado larga")
	}
	return nil
}

func actorOf(op *store.Operator) string { return "operator:" + op.Username }

// ---------- Administración (solo administradores) ----------

func (s *Service) target(ctx context.Context, actor *store.Operator, id int64) (*store.Operator, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	if id == actor.ID {
		return nil, ErrSelf
	}
	op, err := s.Store.OperatorByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUserNotFound
	}
	return op, err
}

// ListUsers devuelve todos los usuarios de la consola.
func (s *Service) ListUsers(ctx context.Context, actor *store.Operator) ([]store.OperatorSummary, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	list, err := s.Store.ListOperators(ctx)
	if list == nil {
		list = []store.OperatorSummary{}
	}
	return list, err
}

// CreatedUser es el resultado de un alta: la contraseña temporal se muestra una sola vez.
type CreatedUser struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	TempPassword string    `json:"temp_password"`
	TempUntil    time.Time `json:"temp_until"`
}

// CreateUser da de alta un usuario con contraseña temporal y sin segundo factor.
func (s *Service) CreateUser(ctx context.Context, actor *store.Operator, username, displayName, role, ip string) (*CreatedUser, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	if !ValidUsername(username) {
		return nil, Invalid("usuario inválido: 3-32 caracteres a-z 0-9 . _ -")
	}
	if displayName != "" && !ValidDisplayName(displayName) {
		return nil, Invalid("el nombre visible admite de 1 a 40 caracteres, sin < ni >")
	}
	if !store.ValidRole(role) {
		return nil, Invalid("rol inválido")
	}
	temp, err := newTempPassword(s.Rand)
	if err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(temp, s.passwordParams())
	if err != nil {
		return nil, err
	}
	until := s.now().Add(TempPasswordTTL)
	id, err := s.Store.CreateOperatorTemp(ctx, username, displayName, hash, role, until)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "user_created", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"username": username, "role": role}})
	return &CreatedUser{ID: id, Username: username, TempPassword: temp, TempUntil: until}, nil
}

// UpdateUser cambia el nombre visible y el rol de otro usuario.
func (s *Service) UpdateUser(ctx context.Context, actor *store.Operator, id int64, displayName, role, ip string) error {
	if displayName != "" && !ValidDisplayName(displayName) {
		return Invalid("el nombre visible admite de 1 a 40 caracteres, sin < ni >")
	}
	if !store.ValidRole(role) {
		return Invalid("rol inválido")
	}
	op, err := s.target(ctx, actor, id)
	if err != nil {
		return err
	}
	if err := s.Store.UpdateOperator(ctx, id, displayName, role); err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "user_updated", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"username": op.Username, "role": role}})
	return nil
}

// ResetUser pone una contraseña temporal nueva, borra el segundo factor y cierra
// las sesiones del usuario.
func (s *Service) ResetUser(ctx context.Context, actor *store.Operator, id int64, ip string) (*CreatedUser, error) {
	op, err := s.target(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	temp, err := newTempPassword(s.Rand)
	if err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(temp, s.passwordParams())
	if err != nil {
		return nil, err
	}
	now := s.now()
	until := now.Add(TempPasswordTTL)
	if err := s.Store.ResetOperatorAccess(ctx, id, hash, until, now); err != nil {
		return nil, err
	}
	s.dropPendingTOTP(id)
	s.audit(ctx, store.AuditEvent{Type: "user_reset", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"username": op.Username}})
	return &CreatedUser{ID: id, Username: op.Username, TempPassword: temp, TempUntil: until}, nil
}

// ResetUserCLI es el «restablecer» de la consola para quien ya es root en el servidor
// (server admin reset-password): sirve aunque no quede ningún administrador que pueda
// entrar. Pone una contraseña temporal, borra el segundo factor (TOTP y passkeys) y
// cierra las sesiones; al entrar, la consola pide contraseña y TOTP nuevos.
func ResetUserCLI(ctx context.Context, st *store.Store, username string, params auth.Params, now time.Time) (*CreatedUser, error) {
	op, err := st.OperatorByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, err
	}
	temp, err := newTempPassword(nil)
	if err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(temp, params)
	if err != nil {
		return nil, err
	}
	until := now.Add(TempPasswordTTL)
	if err := st.ResetOperatorAccess(ctx, op.ID, hash, until, now); err != nil {
		return nil, err
	}
	if err := st.InsertAudit(ctx, store.AuditEvent{At: now, Type: "user_reset", Actor: "cli",
		Meta: map[string]any{"username": op.Username, "via": "cli"}}); err != nil {
		return nil, err
	}
	return &CreatedUser{ID: op.ID, Username: op.Username, TempPassword: temp, TempUntil: until}, nil
}

// SetUserDisabled desactiva (cerrando sus sesiones) o reactiva a otro usuario.
func (s *Service) SetUserDisabled(ctx context.Context, actor *store.Operator, id int64, disabled bool, ip string) error {
	op, err := s.target(ctx, actor, id)
	if err != nil {
		return err
	}
	if err := s.Store.SetOperatorDisabled(ctx, id, disabled, s.now()); err != nil {
		return err
	}
	typ := "user_enabled"
	if disabled {
		typ = "user_disabled"
	}
	s.audit(ctx, store.AuditEvent{Type: typ, Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"username": op.Username}})
	return nil
}

// ---------- La propia cuenta ----------

func (s *Service) dropPendingTOTP(id int64) {
	s.pendingMu.Lock()
	delete(s.pendingTOTP, id)
	s.pendingMu.Unlock()
}

// BeginTOTP propone un secreto TOTP nuevo para la cuenta (se confirma con un código).
func (s *Service) BeginTOTP(op *store.Operator) (secret, uri string, err error) {
	secret, uri, err = auth.NewTOTP(s.Brand(context.Background()).ProductName(), op.Username)
	if err != nil {
		return "", "", err
	}
	s.pendingMu.Lock()
	if s.pendingTOTP == nil {
		s.pendingTOTP = map[int64]pendingTOTP{}
	}
	now := s.now()
	for k, v := range s.pendingTOTP {
		if now.After(v.expires) {
			delete(s.pendingTOTP, k)
		}
	}
	s.pendingTOTP[op.ID] = pendingTOTP{secret: secret, expires: now.Add(pendingTOTPTTL)}
	s.pendingMu.Unlock()
	return secret, uri, nil
}

// confirmPendingTOTP comprueba el código contra el secreto propuesto y devuelve el
// secreto cifrado y el paso usado.
func (s *Service) confirmPendingTOTP(op *store.Operator, code string) (enc []byte, step int64, err error) {
	now := s.now()
	s.pendingMu.Lock()
	p, ok := s.pendingTOTP[op.ID]
	s.pendingMu.Unlock()
	if !ok || now.After(p.expires) {
		return nil, 0, ErrNoPendingTOTP
	}
	step, ok = auth.MatchTOTP(p.secret, code, now)
	if !ok {
		return nil, 0, ErrBadTOTPCode
	}
	enc, err = auth.Seal(s.Cfg.TOTPEncKey, []byte(p.secret), []byte(op.Username))
	return enc, step, err
}

// CompleteSetup termina la configuración de una cuenta nueva o restablecida:
// contraseña propia y segundo factor: TOTP confirmado con un código o, con el
// código vacío, una passkey ya registrada.
func (s *Service) CompleteSetup(ctx context.Context, op *store.Operator, newPassword, totpCode, ip string) error {
	if !op.SetupRequired() {
		return ErrSetupDone
	}
	if op.TempPasswordUntil != nil && !s.now().Before(*op.TempPasswordUntil) {
		return ErrTempExpired
	}
	if err := validNewPassword(newPassword); err != nil {
		return err
	}
	if auth.VerifyPassword(newPassword, op.PasswordHash) == nil {
		return ErrSamePassword
	}
	var enc []byte
	var step int64
	if totpCode != "" || op.Passkeys == 0 {
		var err error
		if enc, step, err = s.confirmPendingTOTP(op, totpCode); err != nil {
			return err
		}
	}
	hash, err := auth.HashPassword(newPassword, s.passwordParams())
	if err != nil {
		return err
	}
	if err := s.Store.CompleteOperatorSetup(ctx, op.ID, hash, enc, step); err != nil {
		return err
	}
	s.dropPendingTOTP(op.ID)
	s.audit(ctx, store.AuditEvent{Type: "account_setup", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}

// checkCurrentPassword verifica la contraseña actual con el límite por usuario.
func (s *Service) checkCurrentPassword(op *store.Operator, lim LoginLimits, password string) error {
	key := "u:" + op.Username
	if lim.PerUser != nil && !lim.PerUser.Allowed(key) {
		return ErrRateLimited
	}
	if len(password) > 1024 || auth.VerifyPassword(password, op.PasswordHash) != nil {
		if lim.PerUser != nil {
			lim.PerUser.Fail(key)
		}
		return ErrWrongPassword
	}
	return nil
}

// ChangePassword cambia la contraseña de la cuenta y cierra sus demás sesiones.
func (s *Service) ChangePassword(ctx context.Context, op *store.Operator, lim LoginLimits, sessionToken, current, newPassword, ip string) error {
	if op.SetupRequired() {
		return ErrSetupPending
	}
	if err := s.checkCurrentPassword(op, lim, current); err != nil {
		return err
	}
	if err := validNewPassword(newPassword); err != nil {
		return err
	}
	hash, err := auth.HashPassword(newPassword, s.passwordParams())
	if err != nil {
		return err
	}
	keep, _ := tokens.Hash(sessionToken)
	if err := s.Store.SetOperatorPassword(ctx, op.ID, hash, keep, s.now()); err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "password_changed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}

// ReplaceTOTP cambia la app de autenticación de la cuenta (pide la contraseña).
func (s *Service) ReplaceTOTP(ctx context.Context, op *store.Operator, lim LoginLimits, password, code, ip string) error {
	if op.SetupRequired() {
		return ErrSetupPending
	}
	if err := s.checkCurrentPassword(op, lim, password); err != nil {
		return err
	}
	enc, step, err := s.confirmPendingTOTP(op, code)
	if err != nil {
		return err
	}
	if err := s.Store.ReplaceOperatorTOTP(ctx, op.ID, enc, step); err != nil {
		return err
	}
	s.dropPendingTOTP(op.ID)
	s.audit(ctx, store.AuditEvent{Type: "totp_changed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}
