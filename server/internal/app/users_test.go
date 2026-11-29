package app_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/store"
)

func usersEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.svc.Cfg.TOTPEncKey = []byte(strings.Repeat("k", 32))
	e.svc.Cfg.OperatorTTL = 12 * time.Hour
	e.svc.FastPasswords = true
	e.op.Role = store.RoleAdmin
	return e
}

var tempRe = regexp.MustCompile(`^[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}$`)

// setupAccount completa la configuración de una cuenta que entró con la contraseña temporal.
func setupAccount(t *testing.T, e *env, op *store.Operator, newPassword string) string {
	t.Helper()
	secret, _, err := e.svc.BeginTOTP(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CompleteSetup(context.Background(), op, newPassword, code(t, secret, e.clk.Now()), "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestCreateUserAndFirstLogin(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	lim := app.LoginLimits{}

	cu, err := e.svc.CreateUser(ctx, e.op, "ana", "Ana López", store.RoleTechnician, "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if !tempRe.MatchString(cu.TempPassword) || !cu.TempUntil.Equal(t0.Add(app.TempPasswordTTL)) {
		t.Fatalf("%+v", cu)
	}
	if _, err := e.svc.CreateUser(ctx, e.op, "ana", "", store.RoleTechnician, ""); !errors.Is(err, store.ErrDuplicateLogin) {
		t.Fatalf("duplicado: %v", err)
	}
	for _, bad := range [][3]string{{"A", "", store.RoleTechnician}, {"beto", "<b>", store.RoleTechnician}, {"beto", "", "root"}} {
		if _, err := e.svc.CreateUser(ctx, e.op, bad[0], bad[1], bad[2], ""); err == nil {
			t.Fatalf("aceptó %v", bad)
		}
	}

	// Primer login: solo con la contraseña temporal (el TOTP se ignora).
	res, err := e.svc.Login(ctx, lim, "ana", cu.TempPassword, "", "1.1.1.1", "ua")
	if err != nil || !res.SetupRequired {
		t.Fatalf("login temporal: %v %+v", err, res)
	}
	op, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || !op.SetupRequired() || op.Role != store.RoleTechnician {
		t.Fatalf("%v %+v", err, op)
	}
	// No puede cambiar la contraseña por la vía normal mientras esté pendiente.
	if err := e.svc.ChangePassword(ctx, op, lim, res.Token, cu.TempPassword, "otra contraseña larga", ""); !errors.Is(err, app.ErrSetupPending) {
		t.Fatal(err)
	}

	// Errores de la configuración.
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", "123456", ""); !errors.Is(err, app.ErrNoPendingTOTP) {
		t.Fatalf("sin TOTP propuesto: %v", err)
	}
	secret, _, _ := e.svc.BeginTOTP(op)
	if err := e.svc.CompleteSetup(ctx, op, "corta", code(t, secret, e.clk.Now()), ""); !errors.Is(err, app.ErrPasswordTooShort) {
		t.Fatalf("corta: %v", err)
	}
	if err := e.svc.CompleteSetup(ctx, op, cu.TempPassword, code(t, secret, e.clk.Now()), ""); !errors.Is(err, app.ErrSamePassword) {
		t.Fatalf("misma: %v", err)
	}
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", "000000", ""); !errors.Is(err, app.ErrBadTOTPCode) {
		t.Fatalf("código malo: %v", err)
	}
	// El secreto propuesto vence (con actividad en el medio: si no, la sesión se
	// cerraría por inactividad a los 10 minutos).
	e.clk.Advance(6 * time.Minute)
	if err := e.svc.MarkActivity(ctx, res.Token); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(5 * time.Minute)
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", code(t, secret, e.clk.Now()), ""); !errors.Is(err, app.ErrNoPendingTOTP) {
		t.Fatalf("propuesto vencido: %v", err)
	}

	secret = setupAccount(t, e, op, "la nueva de ana!!")
	op, err = e.svc.Authenticate(ctx, res.Token)
	if err != nil || op.SetupRequired() {
		t.Fatalf("tras configurar: %v %+v", err, op)
	}
	if err := e.svc.CompleteSetup(ctx, op, "otra cosa larga!!", "123456", ""); !errors.Is(err, app.ErrSetupDone) {
		t.Fatal(err)
	}
	// La temporal ya no sirve; la nueva con TOTP sí (el paso usado al configurar no).
	if _, err := e.svc.Login(ctx, lim, "ana", cu.TempPassword, "", "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("temporal tras configurar: %v", err)
	}
	if _, err := e.svc.Login(ctx, lim, "ana", "la nueva de ana!!", code(t, secret, e.clk.Now()), "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("replay del paso de configuración: %v", err)
	}
	e.clk.Advance(30 * time.Second)
	if _, err := e.svc.Login(ctx, lim, "ana", "la nueva de ana!!", code(t, secret, e.clk.Now()), "", ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.aud.types(), ","); !strings.Contains(got, "user_created") || !strings.Contains(got, "account_setup") {
		t.Fatalf("auditoría: %s", got)
	}
}

func TestTempPasswordExpires(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	cu, err := e.svc.CreateUser(ctx, e.op, "ana", "", store.RoleTechnician, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Login(ctx, app.LoginLimits{}, "ana", cu.TempPassword, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := e.svc.Authenticate(ctx, res.Token)
	e.clk.Advance(app.TempPasswordTTL)
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "ana", cu.TempPassword, "", "", ""); !errors.Is(err, app.ErrTempExpired) {
		t.Fatalf("login vencido: %v", err)
	}
	secret, _, _ := e.svc.BeginTOTP(op)
	if err := e.svc.CompleteSetup(ctx, op, "la nueva de ana!!", code(t, secret, e.clk.Now()), ""); !errors.Is(err, app.ErrTempExpired) {
		t.Fatalf("configurar vencido: %v", err)
	}
	// Una contraseña incorrecta no revela que la temporal venció.
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "ana", "otra cosa", "", "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal(err)
	}
}

func TestAdminActionsOnUsers(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	cu, _ := e.svc.CreateUser(ctx, e.op, "ana", "", store.RoleTechnician, "")
	res, _ := e.svc.Login(ctx, app.LoginLimits{}, "ana", cu.TempPassword, "", "", "")
	ana, _ := e.svc.Authenticate(ctx, res.Token)
	setupAccount(t, e, ana, "la nueva de ana!!")

	// Un técnico no administra usuarios.
	ana, _ = e.svc.Authenticate(ctx, res.Token)
	if _, err := e.svc.ListUsers(ctx, ana); !errors.Is(err, app.ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateUser(ctx, ana, "beto", "", store.RoleAdmin, ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatal(err)
	}
	if err := e.svc.SetUserDisabled(ctx, ana, e.op.ID, true, ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatal(err)
	}

	// El administrador no actúa sobre sí mismo.
	if err := e.svc.UpdateUser(ctx, e.op, e.op.ID, "", store.RoleTechnician, ""); !errors.Is(err, app.ErrSelf) {
		t.Fatal(err)
	}
	if err := e.svc.SetUserDisabled(ctx, e.op, e.op.ID, true, ""); !errors.Is(err, app.ErrSelf) {
		t.Fatal(err)
	}
	if _, err := e.svc.ResetUser(ctx, e.op, e.op.ID, ""); !errors.Is(err, app.ErrSelf) {
		t.Fatal(err)
	}
	if err := e.svc.UpdateUser(ctx, e.op, 99999, "", store.RoleTechnician, ""); !errors.Is(err, app.ErrUserNotFound) {
		t.Fatal(err)
	}

	// Rol y nombre: efecto inmediato en la sesión abierta.
	if err := e.svc.UpdateUser(ctx, e.op, ana.ID, "Ana", store.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	if op, _ := e.svc.Authenticate(ctx, res.Token); !op.IsAdmin() || op.Name() != "Ana" {
		t.Fatalf("%+v", op)
	}

	// Desactivar cierra la sesión y bloquea el login; reactivar lo devuelve.
	if err := e.svc.SetUserDisabled(ctx, e.op, ana.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, res.Token); !errors.Is(err, app.ErrUnauthenticated) {
		t.Fatal("la sesión sigue tras desactivar")
	}
	if err := e.svc.SetUserDisabled(ctx, e.op, ana.ID, false, ""); err != nil {
		t.Fatal(err)
	}

	// Restablecer: contraseña temporal nueva y sin TOTP.
	rs, err := e.svc.ResetUser(ctx, e.op, ana.ID, "")
	if err != nil || !tempRe.MatchString(rs.TempPassword) || rs.TempPassword == cu.TempPassword {
		t.Fatalf("%v %+v", err, rs)
	}
	res2, err := e.svc.Login(ctx, app.LoginLimits{}, "ana", rs.TempPassword, "", "", "")
	if err != nil || !res2.SetupRequired {
		t.Fatalf("login tras restablecer: %v", err)
	}
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "ana", "la nueva de ana!!", "", "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal("la contraseña vieja sigue sirviendo")
	}
	list, err := e.svc.ListUsers(ctx, e.op)
	if err != nil || len(list) != 2 {
		t.Fatal(err)
	}
	want := []string{"user_updated", "user_disabled", "user_enabled", "user_reset"}
	got := strings.Join(e.aud.types(), ",")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("falta %s en %s", w, got)
		}
	}
}

func TestChangePasswordAndTOTP(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	secret := setupOperator(t, e) // "admin" con TOTP
	res, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", "")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now().Add(30*time.Second)), "", "")
	op, _ := e.svc.Authenticate(ctx, res.Token)
	lim := app.LoginLimits{PerUser: ratelimit.New(3, 15*time.Minute, e.clk)}

	if err := e.svc.ChangePassword(ctx, op, lim, res.Token, "mala", "una nueva contraseña", ""); !errors.Is(err, app.ErrWrongPassword) {
		t.Fatal(err)
	}
	if err := e.svc.ChangePassword(ctx, op, lim, res.Token, "una contraseña larga", "corta", ""); !errors.Is(err, app.ErrPasswordTooShort) {
		t.Fatal(err)
	}
	if err := e.svc.ChangePassword(ctx, op, lim, res.Token, "una contraseña larga", "una nueva contraseña", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, res.Token); err != nil {
		t.Fatal("la sesión actual debe seguir")
	}
	if other != nil {
		if _, err := e.svc.Authenticate(ctx, other.Token); !errors.Is(err, app.ErrUnauthenticated) {
			t.Fatal("las demás sesiones deben cerrarse")
		}
	}

	// Cambiar la app de autenticación.
	op, _ = e.svc.Authenticate(ctx, res.Token)
	newSecret, _, _ := e.svc.BeginTOTP(op)
	if err := e.svc.ReplaceTOTP(ctx, op, lim, "una contraseña larga", code(t, newSecret, e.clk.Now()), ""); !errors.Is(err, app.ErrWrongPassword) {
		t.Fatal(err)
	}
	if err := e.svc.ReplaceTOTP(ctx, op, lim, "una nueva contraseña", code(t, newSecret, e.clk.Now()), ""); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(time.Minute)
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una nueva contraseña", code(t, secret, e.clk.Now()), "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatal("el TOTP viejo sigue sirviendo")
	}
	if _, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una nueva contraseña", code(t, newSecret, e.clk.Now()), "", ""); err != nil {
		t.Fatal(err)
	}

	// Tres contraseñas actuales malas: límite por usuario.
	op, _ = e.svc.Authenticate(ctx, res.Token)
	_ = e.svc.ChangePassword(ctx, op, lim, res.Token, "mala", "una contraseña más", "")
	_ = e.svc.ChangePassword(ctx, op, lim, res.Token, "mala", "una contraseña más", "")
	if err := e.svc.ChangePassword(ctx, op, lim, res.Token, "una nueva contraseña", "una contraseña más", ""); !errors.Is(err, app.ErrRateLimited) {
		t.Fatalf("límite: %v", err)
	}
}

// El comando del servidor (admin reset-password) recupera una cuenta aunque no quede
// ningún administrador que pueda entrar: contraseña temporal, sin segundo factor y
// sin sesiones; luego se configura como una cuenta nueva.
func TestResetUserCLI(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	lim := app.LoginLimits{}
	secret := setupOperator(t, e)
	res, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.ResetUserCLI(ctx, e.store, "nadie", fastParams, e.clk.Now()); !errors.Is(err, app.ErrUserNotFound) {
		t.Fatalf("usuario inexistente: %v", err)
	}
	cu, err := app.ResetUserCLI(ctx, e.store, "admin", fastParams, e.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !tempRe.MatchString(cu.TempPassword) || !cu.TempUntil.Equal(e.clk.Now().Add(app.TempPasswordTTL)) {
		t.Fatalf("%+v", cu)
	}
	// Se cerró la sesión abierta y la contraseña vieja ya no sirve.
	if _, err := e.svc.Authenticate(ctx, res.Token); err == nil {
		t.Fatal("la sesión siguió abierta")
	}
	e.clk.Advance(30 * time.Second)
	if _, err := e.svc.Login(ctx, lim, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), "", ""); !errors.Is(err, app.ErrBadCredentials) {
		t.Fatalf("contraseña vieja: %v", err)
	}
	// Con la temporal entra a configurar; el TOTP viejo ya no existe.
	res, err = e.svc.Login(ctx, lim, "admin", cu.TempPassword, "", "", "")
	if err != nil || !res.SetupRequired {
		t.Fatalf("login temporal: %v %+v", err, res)
	}
	op, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil || !op.SetupRequired() || op.Role != store.RoleAdmin {
		t.Fatalf("%v %+v", err, op)
	}
	setupAccount(t, e, op, "la contraseña nueva")

	evs, err := e.store.ListAudit(ctx, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range evs {
		if ev.Type == "user_reset" && ev.Actor == "cli" && ev.Meta["username"] == "admin" {
			found = true
		}
	}
	if !found {
		t.Fatal("falta el evento user_reset del CLI en la auditoría")
	}
}
