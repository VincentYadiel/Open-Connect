package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"soporte/server/internal/app"
	"soporte/server/internal/passkeytest"
	"soporte/server/internal/store"
)

func passkeyEnv(t *testing.T) *env {
	t.Helper()
	e := usersEnv(t)
	e.svc.Cfg.ConsoleHost = "consola.test"
	return e
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// registerPasskey registra una passkey nueva para op (password: la actual, si hace falta).
func registerPasskey(t *testing.T, e *env, op *store.Operator, a *passkeytest.Authenticator, password string) error {
	t.Helper()
	creation, err := e.svc.BeginPasskeyRegistration(context.Background(), op)
	if err != nil {
		t.Fatal(err)
	}
	body, err := a.Register(mustJSON(t, creation))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.FinishPasskeyRegistration(context.Background(), op, app.LoginLimits{}, password, "Llave", body, "")
	return err
}

func passkeyLogin(t *testing.T, e *env, user, password string, a *passkeytest.Authenticator) (*app.LoginResult, error) {
	t.Helper()
	ch, err := e.svc.BeginPasskeyLogin(context.Background(), app.LoginLimits{}, user, password, "", "")
	if err != nil {
		return nil, err
	}
	body, err := a.Assert(mustJSON(t, ch.Options))
	if err != nil {
		t.Fatal(err)
	}
	return e.svc.FinishPasskeyLogin(context.Background(), app.LoginLimits{}, ch.Ticket, body, "", "")
}

func TestPasskeyRegisterAndLogin(t *testing.T) {
	e := passkeyEnv(t)
	ctx := context.Background()
	secret := setupOperator(t, e) // "admin" con TOTP
	res, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", "")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := e.svc.Authenticate(ctx, res.Token)

	// Sin passkeys, el login con passkey da el error genérico.
	if _, err := e.svc.BeginPasskeyLogin(ctx, app.LoginLimits{}, "admin", "una contraseña larga", "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("sin passkeys: %v", err)
	}

	key := passkeytest.New("consola.test", "https://consola.test")
	// Una cuenta configurada confirma con su contraseña.
	if err := registerPasskey(t, e, op, key, "mala"); !errors.Is(err, app.ErrWrongPassword) {
		t.Fatalf("contraseña mala: %v", err)
	}
	if err := registerPasskey(t, e, op, key, "una contraseña larga"); err != nil {
		t.Fatal(err)
	}
	// La misma passkey no se registra dos veces.
	if err := registerPasskey(t, e, op, key, "una contraseña larga"); err == nil {
		t.Fatal("passkey duplicada aceptada")
	}
	// Desde otro origen no vale.
	evil := passkeytest.New("consola.test", "https://otro.test")
	if err := registerPasskey(t, e, op, evil, "una contraseña larga"); !errors.Is(err, app.ErrPasskeyInvalid) {
		t.Fatalf("otro origen: %v", err)
	}
	// Sin ceremonia en curso.
	if _, err := e.svc.FinishPasskeyRegistration(ctx, op, app.LoginLimits{}, "una contraseña larga", "", []byte(`{}`), ""); !errors.Is(err, app.ErrNoCeremony) {
		t.Fatalf("sin ceremonia: %v", err)
	}

	// Login con contraseña + passkey.
	lr, err := passkeyLogin(t, e, "admin", "una contraseña larga", key)
	if err != nil || lr.SetupRequired {
		t.Fatalf("login: %v", err)
	}
	if _, err := passkeyLogin(t, e, "admin", "mala", key); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("contraseña mala: %v", err)
	}
	// Otra passkey (no registrada) no entra.
	other := passkeytest.New("consola.test", "https://consola.test")
	if _, err := passkeyLogin(t, e, "admin", "una contraseña larga", other); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("passkey ajena: %v", err)
	}
	// El ticket es de un solo uso.
	ch, _ := e.svc.BeginPasskeyLogin(ctx, app.LoginLimits{}, "admin", "una contraseña larga", "", "")
	body, _ := key.Assert(mustJSON(t, ch.Options))
	if _, err := e.svc.FinishPasskeyLogin(ctx, app.LoginLimits{}, ch.Ticket, body, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.FinishPasskeyLogin(ctx, app.LoginLimits{}, ch.Ticket, body, "", ""); !errors.Is(err, app.ErrNoCeremony) {
		t.Fatalf("ticket repetido: %v", err)
	}
	// Contador de firmas hacia atrás: posible copia.
	key.Rewind()
	if _, err := passkeyLogin(t, e, "admin", "una contraseña larga", key); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("clon: %v", err)
	}

	// Con passkey se puede quitar el TOTP; entonces la passkey es el último factor.
	list, _ := e.svc.ListPasskeys(ctx, op)
	if len(list) != 1 || list[0].Name != "Llave" || list[0].LastUsedAt == nil {
		t.Fatalf("%+v", list)
	}
	if err := e.svc.RemoveTOTP(ctx, op, app.LoginLimits{}, "una contraseña larga", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal("el TOTP quitado sigue sirviendo")
	}
	if err := e.svc.DeletePasskey(ctx, op, list[0].ID, ""); !errors.Is(err, store.ErrLastFactor) {
		t.Fatalf("último factor: %v", err)
	}
	if err := e.svc.DeletePasskey(ctx, op, 99999, ""); !errors.Is(err, app.ErrPasskeyNotFound) {
		t.Fatalf("inexistente: %v", err)
	}
}

func TestPasskeyOnFirstLogin(t *testing.T) {
	e := passkeyEnv(t)
	ctx := context.Background()
	cu, err := e.svc.CreateUser(ctx, e.op, "ana", "", store.RoleTechnician, "")
	if err != nil {
		t.Fatal(err)
	}
	res, _ := e.svc.Login(ctx, app.LoginLimits{}, "ana", cu.TempPassword, "", "", "")
	op, _ := e.svc.Authenticate(ctx, res.Token)

	// Con la contraseña temporal no se entra con passkey.
	key := passkeytest.New("consola.test", "https://consola.test")
	if _, err := e.svc.BeginPasskeyLogin(ctx, app.LoginLimits{}, "ana", cu.TempPassword, "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("temporal: %v", err)
	}
	// Sin passkey ni TOTP, el código vacío no completa la configuración.
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", "", ""); !errors.Is(err, app.ErrNoPendingTOTP) {
		t.Fatalf("sin factor: %v", err)
	}
	// Registra la passkey (sin contraseña: está configurando la cuenta).
	if err := registerPasskey(t, e, op, key, ""); err != nil {
		t.Fatal(err)
	}
	op, _ = e.svc.Authenticate(ctx, res.Token)
	if !op.SetupRequired() || op.Passkeys != 1 {
		t.Fatalf("falta la contraseña propia: %+v", op)
	}
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", "", ""); err != nil {
		t.Fatal(err)
	}
	op, _ = e.svc.Authenticate(ctx, res.Token)
	if op.SetupRequired() || op.HasTOTP() {
		t.Fatalf("configurada con passkey: %+v", op)
	}
	if _, err := passkeyLogin(t, e, "ana", "la nueva de ana!!", key); err != nil {
		t.Fatal(err)
	}
	// Restablecer borra la passkey.
	if _, err := e.svc.ResetUser(ctx, e.op, op.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := passkeyLogin(t, e, "ana", "la nueva de ana!!", key); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("tras restablecer: %v", err)
	}
}
