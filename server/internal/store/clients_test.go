package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/store"
)

func TestClients(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	a, err := st.CreateClient(ctx, "Acme", "Ana Pérez", "PC de recepción", op, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateClient(ctx, "ACME", "ana pérez", "", op, t0); !errors.Is(err, store.ErrDuplicateClient) {
		t.Fatalf("duplicado sin distinguir mayúsculas: %v", err)
	}
	// Mismo nombre en otra empresa o sin empresa: permitido.
	b, err := st.CreateClient(ctx, "", "Ana Pérez", "", op, t0)
	if err != nil || b.Company != nil {
		t.Fatalf("sin empresa: %+v %v", b, err)
	}
	// Sesiones del cliente: conteos y filtro.
	if _, err := st.CreateSupportSession(ctx, h("1"), op, &a.ID, "impresora", t0, t0.Add(10*time.Minute), 5); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSupportSession(ctx, h("2"), op, nil, "", t0.Add(time.Minute), t0.Add(11*time.Minute), 5); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListClients(ctx)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if list[0].Company != nil || list[1].Sessions != 1 || list[1].LiveSessions != 1 || list[1].LastSessionAt == nil {
		t.Fatalf("orden o conteos: %+v %+v", list[0], list[1])
	}
	ss, err := st.ListSessions(ctx, store.SessionFilter{ClientID: &a.ID})
	if err != nil || len(ss) != 1 || *ss[0].ClientName != "Ana Pérez" || *ss[0].ClientCompany != "Acme" || *ss[0].Note != "impresora" || ss[0].OperatorName != "vincent" {
		t.Fatalf("filtro por cliente: %+v %v", ss, err)
	}
	ss, _ = st.ListSessions(ctx, store.SessionFilter{NoClient: true})
	if len(ss) != 1 || ss[0].ClientID != nil {
		t.Fatalf("sin cliente: %+v", ss)
	}
	ss, _ = st.ListSessions(ctx, store.SessionFilter{})
	if len(ss) != 2 {
		t.Fatal(len(ss))
	}
	// Editar.
	u, err := st.UpdateClient(ctx, a.ID, "Acme SA", "Ana Pérez", "")
	if err != nil || *u.Company != "Acme SA" || u.Notes != nil {
		t.Fatalf("editar: %+v %v", u, err)
	}
	if _, err := st.UpdateClient(ctx, 9999, "", "X", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := st.UpdateClient(ctx, b.ID, "Acme SA", "ana pérez", ""); !errors.Is(err, store.ErrDuplicateClient) {
		t.Fatal(err)
	}
}
