package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/store"
)

func TestCompanies(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()

	acme, err := st.CreateCompany(ctx, "Acme", op, t0)
	if err != nil || acme.Name != "Acme" || acme.PCs != 0 {
		t.Fatalf("crear: %+v %v", acme, err)
	}
	if _, err := st.CreateCompany(ctx, "ACME", op, t0); !errors.Is(err, store.ErrDuplicateCompany) {
		t.Fatalf("duplicada sin distinguir mayúsculas: %v", err)
	}
	// Una PC con la empresa escrita de otra forma usa la que ya existe; una empresa
	// nueva escrita en la PC se crea.
	a, err := st.CreateClient(ctx, "acme", "Caja", "", op, t0)
	if err != nil || *a.Company != "Acme" {
		t.Fatalf("PC en Acme: %+v %v", a, err)
	}
	b, err := st.CreateClient(ctx, "Beta", "Caja", "", op, t0)
	if err != nil || *b.Company != "Beta" {
		t.Fatalf("PC en Beta: %+v %v", b, err)
	}
	list, err := st.ListCompanies(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "Acme" || list[0].PCs != 1 || list[1].Name != "Beta" {
		t.Fatalf("lista: %+v %v", list, err)
	}

	// Renombrar se propaga a las PCs.
	c, old, err := st.RenameCompany(ctx, acme.ID, "Acme SA")
	if err != nil || old != "Acme" || c.Name != "Acme SA" {
		t.Fatalf("renombrar: %+v %q %v", c, old, err)
	}
	if got, _ := st.Client(ctx, a.ID); *got.Company != "Acme SA" {
		t.Fatalf("la PC no siguió el nombre: %+v", got)
	}
	if _, _, err := st.RenameCompany(ctx, acme.ID, "beta"); !errors.Is(err, store.ErrDuplicateCompany) {
		t.Fatalf("renombrar a una existente: %v", err)
	}
	if _, _, err := st.RenameCompany(ctx, acme.ID, "ACME SA"); err != nil {
		t.Fatalf("cambiar solo mayúsculas: %v", err)
	}
	if _, _, err := st.RenameCompany(ctx, 9999, "X"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	// Mover: el mismo nombre en el destino choca; todas o ninguna.
	if _, err := st.MoveClients(ctx, []int64{b.ID}, &acme.ID); !errors.Is(err, store.ErrDuplicateClient) {
		t.Fatalf("mover con nombre repetido: %v", err)
	}
	d, _ := st.CreateClient(ctx, "Beta", "Oficina", "", op, t0)
	if _, err := st.MoveClients(ctx, []int64{d.ID, 9999}, &acme.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PC inexistente: %v", err)
	}
	if got, _ := st.Client(ctx, d.ID); *got.Company != "Beta" {
		t.Fatalf("se movió a medias: %+v", got)
	}
	bad := int64(9999)
	if _, err := st.MoveClients(ctx, []int64{d.ID}, &bad); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empresa inexistente: %v", err)
	}
	name, err := st.MoveClients(ctx, []int64{d.ID}, &acme.ID)
	if err != nil || name != "ACME SA" {
		t.Fatalf("mover: %q %v", name, err)
	}
	if name, err := st.MoveClients(ctx, []int64{b.ID}, nil); err != nil || name != "" {
		t.Fatalf("sin empresa: %q %v", name, err)
	}
	if got, _ := st.Client(ctx, b.ID); got.Company != nil {
		t.Fatalf("no quedó sin empresa: %+v", got)
	}

	// Solo se borran las vacías; una PC eliminada o un código pendiente no la frenan.
	if _, err := st.DeleteCompany(ctx, acme.ID); !errors.Is(err, store.ErrCompanyNotEmpty) {
		t.Fatalf("borrar con PCs: %v", err)
	}
	beta := list[1]
	ss, err := st.CreateCompanySession(ctx, h("9"), op, nil, "Beta", "", t0, t0.Add(10*time.Minute), 5)
	if err != nil || ss.ClientCompany == nil || *ss.ClientCompany != "Beta" {
		t.Fatalf("sesión con empresa: %+v %v", ss, err)
	}
	if name, err := st.DeleteCompany(ctx, beta.ID); err != nil || name != "Beta" {
		t.Fatalf("borrar vacía: %q %v", name, err)
	}
	if got, _ := st.Session(ctx, ss.ID); got.ClientCompany != nil {
		t.Fatalf("la sesión sigue apuntando a la empresa borrada: %+v", got)
	}
	if _, err := st.DeleteCompany(ctx, beta.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.DeleteClient(ctx, a.ID, op, t0); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteClient(ctx, d.ID, op, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteCompany(ctx, acme.ID); err != nil {
		t.Fatalf("borrar con PCs eliminadas: %v", err)
	}

	// Con PC elegida, la empresa de la sesión es la de la PC (no la que se pase).
	e, _ := st.CreateClient(ctx, "Gamma", "Caja", "", op, t0)
	ss, err = st.CreateCompanySession(ctx, h("8"), op, &e.ID, "Gamma", "", t0, t0.Add(10*time.Minute), 5)
	if err != nil || *ss.ClientCompany != "Gamma" {
		t.Fatalf("sesión con PC: %+v %v", ss, err)
	}
}
