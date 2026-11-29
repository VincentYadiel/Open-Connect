package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/store"
)

func sessionAlive(t *testing.T, st *store.Store, token string, now time.Time) bool {
	t.Helper()
	_, err := st.OperatorBySession(context.Background(), h(token), now, time.Time{})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func TestOperatorTempLifecycle(t *testing.T) {
	st, adminID := newStore(t)
	ctx := context.Background()
	until := t0.Add(72 * time.Hour)

	id, err := st.CreateOperatorTemp(ctx, "ana", "Ana", "temp-hash", store.RoleTechnician, until)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOperatorTemp(ctx, "ana", "", "x", store.RoleTechnician, until); !errors.Is(err, store.ErrDuplicateLogin) {
		t.Fatalf("duplicado: %v", err)
	}
	op, err := st.OperatorByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if op.HasTOTP() || op.TempPasswordUntil == nil || !op.TempPasswordUntil.Equal(until) || !op.SetupRequired() || op.Name() != "Ana" || op.IsAdmin() {
		t.Fatalf("recién creado: %+v", op)
	}
	if _, err := st.OperatorByID(ctx, 99999); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	// Completa la configuración.
	if err := st.CompleteOperatorSetup(ctx, id, "hash-propio", []byte("totp"), 77); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if op.SetupRequired() || op.PasswordHash != "hash-propio" || op.TOTPLastStep != 77 {
		t.Fatalf("configurado: %+v", op)
	}
	if ok, _ := st.AdvanceTOTPStep(ctx, id, 77); ok {
		t.Fatal("el paso usado al configurar no debe repetirse")
	}

	// Rol y nombre.
	if err := st.UpdateOperator(ctx, id, "", store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if !op.IsAdmin() || op.Name() != "ana" {
		t.Fatalf("actualizado: %+v", op)
	}

	// Dos sesiones; cambiar la contraseña conserva solo la actual.
	for _, tok := range []string{"s1", "s2"} {
		if err := st.CreateOperatorSession(ctx, h(tok), id, t0, t0.Add(time.Hour), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetOperatorPassword(ctx, id, "otro", h("s1"), t0); err != nil {
		t.Fatal(err)
	}
	if !sessionAlive(t, st, "s1", t0) || sessionAlive(t, st, "s2", t0) {
		t.Fatal("cambio de contraseña: s1 sigue, s2 se cierra")
	}

	// Desactivar cierra todo; reactivar no revive sesiones.
	if err := st.SetOperatorDisabled(ctx, id, true, t0); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if !op.Disabled || sessionAlive(t, st, "s1", t0) {
		t.Fatal("desactivado")
	}
	if err := st.SetOperatorDisabled(ctx, id, false, t0); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if op.Disabled || sessionAlive(t, st, "s1", t0) {
		t.Fatal("reactivado")
	}

	// Restablecer: contraseña temporal, sin TOTP, sin sesiones.
	if err := st.CreateOperatorSession(ctx, h("s3"), id, t0, t0.Add(time.Hour), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.ResetOperatorAccess(ctx, id, "temp2", until, t0); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if op.HasTOTP() || !op.SetupRequired() || op.TOTPLastStep != 0 || sessionAlive(t, st, "s3", t0) {
		t.Fatalf("restablecido: %+v", op)
	}
	if err := st.ResetOperatorAccess(ctx, 99999, "x", until, t0); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	list, err := st.ListOperators(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %v", list, err)
	}
	if list[0].Username != "ana" || !list[0].TempPassword || list[0].HasTOTP || list[0].LastLoginAt == nil {
		t.Fatalf("ana: %+v", list[0])
	}
	if list[1].ID != adminID || !list[1].HasTOTP || list[1].TempPassword || list[1].LastLoginAt != nil {
		t.Fatalf("vincent: %+v", list[1])
	}
}
