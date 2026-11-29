package app

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// Passkeys (WebAuthn) como segundo factor, en lugar del TOTP: contraseña + passkey.
// El RP es el host de la consola; las ceremonias en curso se guardan en memoria
// (un solo proceso) y vencen a los pocos minutos.

// ceremonyTTL es cuánto se espera la respuesta del navegador a una ceremonia.
const ceremonyTTL = 3 * time.Minute

var (
	ErrNoCeremony      = errors.New("la solicitud de passkey venció; vuelve a intentarlo")
	ErrPasskeyInvalid  = errors.New("el navegador no devolvió una passkey válida")
	ErrPasskeyNotFound = errors.New("la passkey no existe")
)

type ceremony struct {
	opID    int64
	data    webauthn.SessionData
	expires time.Time
}

// webAuthn arma (una vez) el verificador WebAuthn a partir de la configuración.
func (s *Service) webAuthn() (*webauthn.WebAuthn, error) {
	s.waOnce.Do(func() {
		host := s.Cfg.ConsoleHost
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		s.wa, s.waErr = webauthn.New(&webauthn.Config{
			RPID: host, RPDisplayName: "Open Connect", RPOrigins: []string{s.Cfg.ConsoleOrigin()},
		})
	})
	return s.wa, s.waErr
}

func (s *Service) putCeremony(key string, c ceremony) {
	s.ceremonyMu.Lock()
	defer s.ceremonyMu.Unlock()
	if s.ceremonies == nil {
		s.ceremonies = map[string]ceremony{}
	}
	now := s.now()
	for k, v := range s.ceremonies {
		if now.After(v.expires) {
			delete(s.ceremonies, k)
		}
	}
	s.ceremonies[key] = c
}

// takeCeremony saca la ceremonia (un solo uso) si no venció.
func (s *Service) takeCeremony(key string) (ceremony, bool) {
	s.ceremonyMu.Lock()
	defer s.ceremonyMu.Unlock()
	c, ok := s.ceremonies[key]
	delete(s.ceremonies, key)
	if !ok || s.now().After(c.expires) {
		return ceremony{}, false
	}
	return c, true
}

func regKey(opID int64) string {
	return "reg:" + string(binary.BigEndian.AppendUint64(nil, uint64(opID)))
}

// passkeyUser adapta un operador a webauthn.User.
type passkeyUser struct {
	op    *store.Operator
	creds []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte                         { return binary.BigEndian.AppendUint64(nil, uint64(u.op.ID)) }
func (u *passkeyUser) WebAuthnName() string                       { return u.op.Username }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.op.Name() }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Service) passkeyUser(ctx context.Context, op *store.Operator) (*passkeyUser, error) {
	list, err := s.Store.ListPasskeys(ctx, op.ID)
	if err != nil {
		return nil, err
	}
	u := &passkeyUser{op: op}
	for _, p := range list {
		var c webauthn.Credential
		if err := json.Unmarshal(p.Credential, &c); err != nil {
			return nil, err
		}
		u.creds = append(u.creds, c)
	}
	return u, nil
}

// ---------- Registro (desde la propia cuenta) ----------

// BeginPasskeyRegistration devuelve las opciones para navigator.credentials.create.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, op *store.Operator) (*protocol.CredentialCreation, error) {
	w, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	u, err := s.passkeyUser(ctx, op)
	if err != nil {
		return nil, err
	}
	creation, data, err := w.BeginRegistration(u,
		webauthn.WithExclusions(webauthn.Credentials(u.creds).CredentialDescriptors()))
	if err != nil {
		return nil, err
	}
	s.putCeremony(regKey(op.ID), ceremony{opID: op.ID, data: *data, expires: s.now().Add(ceremonyTTL)})
	return creation, nil
}

// FinishPasskeyRegistration verifica la respuesta del navegador y guarda la passkey.
// Una cuenta ya configurada confirma con su contraseña (una cookie robada no alcanza
// para dejar una passkey propia); una cuenta nueva la está configurando.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, op *store.Operator, lim LoginLimits, password, name string, body []byte, ip string) (*store.Passkey, error) {
	if op.SetupRequired() {
		if op.TempPasswordUntil != nil && !s.now().Before(*op.TempPasswordUntil) {
			return nil, ErrTempExpired
		}
	} else if err := s.checkCurrentPassword(op, lim, password); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	if !ValidDisplayName(name) {
		return nil, Invalid("el nombre de la passkey admite de 1 a 40 caracteres, sin < ni >")
	}
	c, ok := s.takeCeremony(regKey(op.ID))
	if !ok {
		return nil, ErrNoCeremony
	}
	w, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return nil, ErrPasskeyInvalid
	}
	u, err := s.passkeyUser(ctx, op)
	if err != nil {
		return nil, err
	}
	cred, err := w.CreateCredential(u, c.data, parsed)
	if err != nil {
		return nil, ErrPasskeyInvalid
	}
	js, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	now := s.now()
	id, err := s.Store.AddPasskey(ctx, op.ID, cred.ID, name, js, now)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "passkey_added", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"name": name}})
	return &store.Passkey{ID: id, Name: name, CreatedAt: now}, nil
}

// ListPasskeys devuelve las passkeys de la cuenta.
func (s *Service) ListPasskeys(ctx context.Context, op *store.Operator) ([]store.Passkey, error) {
	return s.Store.ListPasskeys(ctx, op.ID)
}

// DeletePasskey borra una passkey de la cuenta (nunca el último segundo factor).
func (s *Service) DeletePasskey(ctx context.Context, op *store.Operator, id int64, ip string) error {
	err := s.Store.DeletePasskey(ctx, op.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrPasskeyNotFound
	}
	if err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "passkey_removed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}

// RemoveTOTP quita la app de autenticación (solo si hay al menos una passkey).
func (s *Service) RemoveTOTP(ctx context.Context, op *store.Operator, lim LoginLimits, password, ip string) error {
	if op.SetupRequired() {
		return ErrSetupPending
	}
	if err := s.checkCurrentPassword(op, lim, password); err != nil {
		return err
	}
	err := s.Store.RemoveOperatorTOTP(ctx, op.ID)
	if errors.Is(err, store.ErrNotFound) {
		return Invalid("no tienes una app de autenticación registrada")
	}
	if err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "totp_removed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip)})
	return nil
}

// ---------- Login con contraseña + passkey ----------

// PasskeyChallenge es el primer paso del login con passkey: el ticket identifica la
// ceremonia (un solo uso) y Options va a navigator.credentials.get.
type PasskeyChallenge struct {
	Ticket  string                        `json:"ticket"`
	Options *protocol.CredentialAssertion `json:"options"`
}

func loginKey(ticket string) (string, bool) {
	th, err := tokens.Hash(ticket)
	if err != nil {
		return "", false
	}
	return "login:" + hex.EncodeToString(th), true
}

// BeginPasskeyLogin verifica usuario y contraseña y pide la passkey. Si la cuenta no
// tiene passkeys el error es el genérico (no revela que la contraseña era correcta).
func (s *Service) BeginPasskeyLogin(ctx context.Context, lim LoginLimits, username, password, ip, userAgent string) (*PasskeyChallenge, error) {
	a := s.newAttempt(ctx, lim, username, ip, userAgent)
	if err := a.allowed(); err != nil {
		return nil, err
	}
	op, err := a.password(password)
	if err != nil {
		return nil, err
	}
	if op.TempPasswordUntil != nil || op.Passkeys == 0 {
		return nil, a.fail(ErrBadCredentials, "no_passkey", &op.ID)
	}
	w, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	u, err := s.passkeyUser(ctx, op)
	if err != nil {
		return nil, err
	}
	assertion, data, err := w.BeginLogin(u)
	if err != nil {
		return nil, err
	}
	ticket, err := tokens.New()
	if err != nil {
		return nil, err
	}
	key, _ := loginKey(ticket)
	s.putCeremony(key, ceremony{opID: op.ID, data: *data, expires: s.now().Add(ceremonyTTL)})
	return &PasskeyChallenge{Ticket: ticket, Options: assertion}, nil
}

// FinishPasskeyLogin verifica la firma de la passkey y crea la sesión.
func (s *Service) FinishPasskeyLogin(ctx context.Context, lim LoginLimits, ticket string, body []byte, ip, userAgent string) (*LoginResult, error) {
	key, ok := loginKey(ticket)
	var c ceremony
	if ok {
		c, ok = s.takeCeremony(key)
	}
	if !ok {
		return nil, s.newAttempt(ctx, lim, "", ip, userAgent).fail(ErrNoCeremony, "passkey_ticket", nil)
	}
	op, err := s.Store.OperatorByID(ctx, c.opID)
	if err != nil {
		return nil, err
	}
	a := s.newAttempt(ctx, lim, op.Username, ip, userAgent)
	if err := a.allowed(); err != nil {
		return nil, err
	}
	if op.Disabled {
		return nil, a.fail(ErrBadCredentials, "disabled", &op.ID)
	}
	w, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return nil, a.fail(ErrBadCredentials, "bad_passkey", &op.ID)
	}
	u, err := s.passkeyUser(ctx, op)
	if err != nil {
		return nil, err
	}
	cred, err := w.ValidateLogin(u, c.data, parsed)
	if err != nil {
		return nil, a.fail(ErrBadCredentials, "bad_passkey", &op.ID)
	}
	if cred.Authenticator.CloneWarning {
		// El contador de firmas retrocedió: puede ser una copia de la passkey.
		return nil, a.fail(ErrBadCredentials, "passkey_clone", &op.ID)
	}
	js, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	if err := s.Store.TouchPasskey(ctx, op.ID, cred.ID, js, s.now()); err != nil {
		return nil, err
	}
	return a.session(op, "passkey")
}
