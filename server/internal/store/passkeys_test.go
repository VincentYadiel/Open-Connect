package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/store"
)

func TestPasskeysAndLastFactor(t *testing.T) {
	st, id := newStore(t) // "vincent" con TOTP
	ctx := context.Background()

	pk1, err := st.AddPasskey(ctx, id, []byte("cred-1"), "YubiKey", []byte(`{"a":1}`), t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddPasskey(ctx, id, []byte("cred-1"), "Otra", []byte(`{}`), t0); !errors.Is(err, store.ErrDuplicatePasskey) {
		t.Fatalf("duplicada: %v", err)
	}
	op, _ := st.OperatorByID(ctx, id)
	if op.Passkeys != 1 || op.SetupRequired() {
		t.Fatalf("%+v", op)
	}

	// Con passkey se puede quitar el TOTP; la cuenta sigue configurada.
	if err := st.RemoveOperatorTOTP(ctx, id); err != nil {
		t.Fatal(err)
	}
	op, _ = st.OperatorByID(ctx, id)
	if op.HasTOTP() || op.SetupRequired() {
		t.Fatalf("sin TOTP: %+v", op)
	}
	if err := st.RemoveOperatorTOTP(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("TOTP ya quitado: %v", err)
	}
	// La única passkey no se borra.
	if err := st.DeletePasskey(ctx, id, pk1); !errors.Is(err, store.ErrLastFactor) {
		t.Fatalf("último factor: %v", err)
	}
	pk2, err := st.AddPasskey(ctx, id, []byte("cred-2"), "Windows Hello", []byte(`{}`), t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, id, pk1); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, id, pk1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ya borrada: %v", err)
	}
	// Otro operador no borra passkeys ajenas.
	otherID, _ := st.CreateOperator(ctx, "otro", "h", []byte("enc"), store.RoleTechnician)
	if err := st.DeletePasskey(ctx, otherID, pk2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ajena: %v", err)
	}

	// Uso: guarda el credential nuevo y la fecha.
	if err := st.TouchPasskey(ctx, id, []byte("cred-2"), []byte(`{"count":5}`), t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.TouchPasskey(ctx, otherID, []byte("cred-2"), []byte(`{}`), t0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("touch ajena: %v", err)
	}
	list, err := st.ListPasskeys(ctx, id)
	if err != nil || len(list) != 1 || list[0].Name != "Windows Hello" || list[0].LastUsedAt == nil ||
		string(list[0].Credential) != `{"count": 5}` {
		t.Fatalf("%+v %v", list, err)
	}

	// Restablecer borra las passkeys.
	if err := st.ResetOperatorAccess(ctx, id, "temp", t0.Add(72*time.Hour), t0); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListPasskeys(ctx, id); len(list) != 0 {
		t.Fatalf("quedaron passkeys: %v", list)
	}
	ops, _ := st.ListOperators(ctx)
	for _, o := range ops {
		if o.Username == "vincent" && (o.Passkeys != 0 || !o.TempPassword) {
			t.Fatalf("%+v", o)
		}
	}
}
