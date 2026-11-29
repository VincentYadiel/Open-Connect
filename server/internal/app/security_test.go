package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

func TestIdleTimeout(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	secret := setupOperator(t, e)
	res, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", "")
	if err != nil {
		t.Fatal(err)
	}
	tok := res.Token
	if d := e.svc.IdleTimeout(ctx); d != 10*time.Minute {
		t.Fatalf("por defecto: %v", d)
	}
	// Mirar sin hacer nada (Authenticate) no cuenta como actividad.
	e.clk.Advance(9 * time.Minute)
	if _, err := e.svc.Authenticate(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.svc.IdleRemaining(ctx, tok); left != time.Minute {
		t.Fatalf("restante: %v", left)
	}
	// Actividad: vuelve a contar desde ahora.
	if err := e.svc.MarkActivity(ctx, tok); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(9 * time.Minute)
	if _, err := e.svc.Authenticate(ctx, tok); err != nil {
		t.Fatal("se cerró con actividad reciente")
	}
	// 10 minutos sin actividad: cerrada, y la actividad posterior no la revive.
	e.clk.Advance(time.Minute)
	if _, err := e.svc.Authenticate(ctx, tok); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatalf("inactiva: %v", err)
	}
	_ = e.svc.MarkActivity(ctx, tok)
	if _, err := e.svc.Authenticate(ctx, tok); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatal("la actividad revivió una sesión cerrada")
	}
	if left, err := e.svc.IdleRemaining(ctx, tok); err != nil || left != 0 {
		t.Fatalf("restante de una cerrada: %v %v", left, err)
	}
}

func TestSecuritySettings(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	tech := &store.Operator{ID: e.op.ID, Role: store.RoleTechnician}
	if _, err := e.svc.UpdateSecurity(ctx, tech, app.SecuritySettings{IdleMinutes: 30}, ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatal(err)
	}
	var inv *app.InvalidError
	for _, m := range []int{0, -1, 721} {
		if _, err := e.svc.UpdateSecurity(ctx, e.op, app.SecuritySettings{IdleMinutes: m}, ""); !errors.As(err, &inv) {
			t.Fatalf("%d: %v", m, err)
		}
	}
	if _, err := e.svc.UpdateSecurity(ctx, e.op, app.SecuritySettings{IdleMinutes: 30}, ""); err != nil {
		t.Fatal(err)
	}
	if e.svc.IdleTimeout(ctx) != 30*time.Minute {
		t.Fatal("caché")
	}
	// Otra instancia lo lee de la BD.
	other := &app.Service{Store: e.store, Clock: e.clk, Cfg: e.svc.Cfg}
	if other.Security(ctx).IdleMinutes != 30 {
		t.Fatal("BD")
	}
}

func TestConsoleNetworks(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	if !e.svc.ConsoleAllowed(ctx, "8.8.8.8") {
		t.Fatal("sin lista: cualquier red")
	}
	var inv *app.InvalidError
	// Inválidas.
	for _, bad := range [][]string{{"no es red"}, {"10.0.0.0/33"}, {"300.1.1.1"}} {
		if _, err := e.svc.UpdateSecurity(ctx, e.op, app.SecuritySettings{IdleMinutes: 10, ConsoleNetworks: bad}, "203.0.113.7"); !errors.As(err, &inv) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	// Una lista que deja afuera a quien la edita, no.
	if _, err := e.svc.UpdateSecurity(ctx, e.op, app.SecuritySettings{IdleMinutes: 10, ConsoleNetworks: []string{"10.0.0.0/8"}}, "203.0.113.7"); !errors.As(err, &inv) {
		t.Fatalf("se dejaría afuera: %v", err)
	}
	set, err := e.svc.UpdateSecurity(ctx, e.op, app.SecuritySettings{IdleMinutes: 10,
		ConsoleNetworks: []string{" 203.0.113.0/24 ", "10.1.2.3", "203.0.113.9/24", "", "2001:db8::/32"}}, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if got := set.ConsoleNetworks; len(got) != 3 || got[0] != "203.0.113.0/24" || got[1] != "10.1.2.3/32" || got[2] != "2001:db8::/32" {
		t.Fatalf("normalizada: %v", got)
	}
	for ip, want := range map[string]bool{"203.0.113.200": true, "10.1.2.3": true, "10.1.2.4": false, "8.8.8.8": false,
		"::ffff:203.0.113.5": true, "2001:db8::1": true, "basura": false} {
		if e.svc.ConsoleAllowed(ctx, ip) != want {
			t.Errorf("%s: quería %v", ip, want)
		}
	}
	// Emergencia: vaciar desde la línea de comandos; otro proceso lo ve enseguida
	// (la caché dura 15 s).
	if err := app.ClearConsoleNetworks(ctx, e.store, e.clk.Now()); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(16 * time.Second)
	if !e.svc.ConsoleAllowed(ctx, "8.8.8.8") {
		t.Fatal("la lista vaciada sigue aplicándose")
	}
	if e.svc.Security(ctx).IdleMinutes != 10 {
		t.Fatal("vaciar las redes cambió el cierre por inactividad")
	}
}
