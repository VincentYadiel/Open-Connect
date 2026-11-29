package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/auth"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/store"
)

var fastParams = auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}

func setupOperator(t *testing.T, e *env) string {
	t.Helper()
	e.svc.Cfg.TOTPEncKey = []byte(strings.Repeat("k", 32))
	e.svc.Cfg.OperatorTTL = 12 * time.Hour
	_, secret, err := app.CreateOperator(context.Background(), e.store, e.svc.Cfg.TOTPEncKey, "admin", "una contraseña larga", store.RoleAdmin, fastParams)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

func code(t *testing.T, secret string, at time.Time) string {
	c, err := auth.TOTPCode(secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoginFlowAndReplay(t *testing.T) {
	e := newEnv(t)
	secret := setupOperator(t, e)
	ctx := context.Background()
	lim := app.LoginLimits{}

	res, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "1.1.1.1", "ua")
	if err != nil {
		t.Fatal(err)
	}
	op, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || op.Username != "admin" {
		t.Fatal(err)
	}
	// El mismo código TOTP no sirve dos veces.
	if _, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "1.1.1.1", "ua"); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal("replay TOTP aceptado")
	}
	// Ni el del paso anterior.
	if _, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now().Add(-30*time.Second)), "1.1.1.1", "ua"); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal("paso TOTP anterior aceptado")
	}
	// El siguiente paso sí.
	e.clk.Advance(30 * time.Second)
	if _, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "1.1.1.1", "ua"); err != nil {
		t.Fatal(err)
	}
	// La sesión vence.
	e.clk.Advance(12 * time.Hour)
	if _, err := e.svc.Authenticate(ctx, res.Token); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatal("sesión vencida aceptada")
	}
}

func TestLoginFailures(t *testing.T) {
	e := newEnv(t)
	secret := setupOperator(t, e)
	ctx := context.Background()
	c := code(t, secret, e.clk.Now())
	cases := map[string][3]string{
		"usuario inexistente": {"nadie", "una contraseña larga", c},
		"contraseña mala":     {"admin", "otra contraseña larga", c},
		"totp malo":           {"admin", "una contraseña larga", "000000"},
		"usuario inválido":    {"ADMIN; drop", "x", c},
	}
	for name, in := range cases {
		if _, err := e.svc.Login(ctx, app.LoginLimits{}, in[0], in[1], in[2], "", ""); !errors.Is(err, app.ErrBadCredentials) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Authenticate(ctx, "basura"); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatal(err)
	}
}

func TestLoginRateLimitAndLogout(t *testing.T) {
	e := newEnv(t)
	secret := setupOperator(t, e)
	ctx := context.Background()
	lim := app.LoginLimits{PerIP: ratelimit.New(10, 15*time.Minute, e.clk), PerUser: ratelimit.New(5, 15*time.Minute, e.clk)}
	for i := 0; i < 5; i++ {
		_, _ = e.svc.Login(ctx, lim, "admin", "mala", "000000", "9.9.9.9", "")
	}
	// Bloqueado por usuario aunque venga de otra IP y con todo correcto.
	if _, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "8.8.8.8", ""); !errors.Is(err, app.ErrRateLimited) {
		t.Fatalf("usuario no bloqueado: %v", err)
	}
	e.clk.Advance(15 * time.Minute)
	res, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "8.8.8.8", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Logout(ctx, res.Operator, res.Token, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, res.Token); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatal("sesión sigue viva tras logout")
	}
}

func TestCreateOperatorValidation(t *testing.T) {
	e := newEnv(t)
	key := []byte(strings.Repeat("k", 32))
	if _, _, err := app.CreateOperator(context.Background(), e.store, key, "ok_user", "corta", store.RoleAdmin, fastParams); err == nil {
		t.Fatal("contraseña corta aceptada")
	}
	if _, _, err := app.CreateOperator(context.Background(), e.store, key, "Mal Usuario", "una contraseña larga", store.RoleAdmin, fastParams); err == nil {
		t.Fatal("usuario inválido aceptado")
	}
}

func TestDisplayName(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, bad := range []string{" con espacio", strings.Repeat("a", 41), "<b>x</b>", "a\nb"} {
		if app.ValidDisplayName(bad) {
			t.Errorf("%q debía rechazarse", bad)
		}
	}
	if err := app.SetDisplayName(ctx, e.store, "vincent", "Vincent G. — Soporte"); err != nil {
		t.Fatal(err)
	}
	op, _ := e.store.OperatorByUsername(ctx, "vincent")
	if op.Name() != "Vincent G. — Soporte" {
		t.Fatal(op.Name())
	}
	_ = app.SetDisplayName(ctx, e.store, "vincent", "")
	op, _ = e.store.OperatorByUsername(ctx, "vincent")
	if op.Name() != "vincent" {
		t.Fatal("sin nombre visible debía usarse el usuario")
	}
	if err := app.SetDisplayName(ctx, e.store, "nadie", "X"); err == nil {
		t.Fatal("operador inexistente aceptado")
	}
}
