package app

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"sync"

	"soporte/server/internal/auth"
	"soporte/server/internal/store"
)

// Asistente de primer arranque: mientras no hay ningún operador, la consola permite
// crear el primer administrador con el código de instalación (SETUP_CODE, que genera
// el script de instalación y nunca se escribe en los logs). En cuanto existe un
// operador, el asistente queda cerrado para siempre.

var (
	ErrSetupClosed  = errors.New("la instalación ya está hecha")
	ErrSetupCode    = errors.New("código de instalación incorrecto")
	ErrSetupNoCode  = errors.New("este servidor no tiene código de instalación; crea el administrador con «server admin create-operator»")
	ErrSetupNoTOTP  = errors.New("primero genera la clave de la app de autenticación")
	ErrSetupBadTOTP = errors.New("el código de la app de autenticación no coincide")
)

// setupState guarda el secreto TOTP propuesto hasta que se confirma.
type setupState struct {
	mu     sync.Mutex
	secret string
}

var setup = &setupState{}

// SetupNeeded dice si falta crear el primer operador.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	n, err := s.Store.CountOperators(ctx)
	return n == 0, err
}

func (s *Service) checkSetup(ctx context.Context, code, ip string, lim LoginLimits) error {
	if lim.PerIP != nil && !lim.PerIP.Allowed(ip) {
		return ErrRateLimited
	}
	needed, err := s.SetupNeeded(ctx)
	if err != nil {
		return err
	}
	if !needed {
		return ErrSetupClosed
	}
	if s.Cfg.SetupCode == "" {
		return ErrSetupNoCode
	}
	norm := func(v string) string { return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(v), "-", "")) }
	if subtle.ConstantTimeCompare([]byte(norm(code)), []byte(norm(s.Cfg.SetupCode))) != 1 {
		if lim.PerIP != nil {
			lim.PerIP.Fail(ip)
		}
		s.audit(ctx, store.AuditEvent{Type: "setup_failed", Actor: "anonymous", IP: optIP(ip)})
		return ErrSetupCode
	}
	return nil
}

// SetupBegin valida el código y propone un secreto TOTP para el administrador.
func (s *Service) SetupBegin(ctx context.Context, lim LoginLimits, code, username, ip string) (secret, uri string, err error) {
	if err := s.checkSetup(ctx, code, ip, lim); err != nil {
		return "", "", err
	}
	if !ValidUsername(username) {
		return "", "", errors.New("usuario inválido: 3-32 caracteres a-z 0-9 . _ -")
	}
	secret, uri, err = auth.NewTOTP(s.Brand(ctx).ProductName(), username)
	if err != nil {
		return "", "", err
	}
	setup.mu.Lock()
	setup.secret = secret
	setup.mu.Unlock()
	return secret, uri, nil
}

// SetupFinish crea el primer administrador si el código TOTP coincide con el secreto
// propuesto (así queda probado que la app de autenticación quedó configurada).
func (s *Service) SetupFinish(ctx context.Context, lim LoginLimits, code, username, name, password, totpCode, ip string) error {
	if err := s.checkSetup(ctx, code, ip, lim); err != nil {
		return err
	}
	setup.mu.Lock()
	secret := setup.secret
	setup.mu.Unlock()
	if secret == "" {
		return ErrSetupNoTOTP
	}
	if _, ok := auth.MatchTOTP(secret, totpCode, s.now()); !ok {
		return ErrSetupBadTOTP
	}
	name = strings.TrimSpace(name)
	if name != "" && !ValidDisplayName(name) {
		return errors.New("el nombre visible admite de 1 a 40 caracteres")
	}
	if err := createOperator(ctx, s.Store, s.Cfg.TOTPEncKey, username, password, secret, store.RoleAdmin, s.passwordParams()); err != nil {
		return err
	}
	if name != "" {
		if err := s.Store.SetOperatorDisplayName(ctx, username, name); err != nil {
			return err
		}
	}
	setup.mu.Lock()
	setup.secret = ""
	setup.mu.Unlock()
	s.audit(ctx, store.AuditEvent{Type: "setup_done", Actor: "operator:" + username, IP: optIP(ip)})
	return nil
}

// PasswordParams permite pruebas más rápidas; nil = parámetros de producción.
func (s *Service) passwordParams() auth.Params {
	if s.FastPasswords {
		return auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}
	}
	return auth.DefaultParams
}
