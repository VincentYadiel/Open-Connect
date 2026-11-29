package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
)

func TestHandshakeFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	r, err := e.svc.Redeem(ctx, nc.Code, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AgentHandshake(ctx, r.Ticket, "PC<script>", "ana", ""); !errors.Is(err, app.ErrBadInput) {
		t.Fatal("hostname inválido aceptado")
	}
	hs, err := e.svc.AgentHandshake(ctx, r.Ticket, "PC-ANA", `OFICINA\ana`, "")
	if err != nil {
		t.Fatal(err)
	}
	if hs.SessionID != nc.Session.ID || !hs.ExpiresAt.Equal(t0.Add(30*time.Second)) {
		t.Fatalf("%+v", hs)
	}
	if _, err := e.svc.AgentHandshake(ctx, r.Ticket, "PC-ANA", "ana", ""); !errors.Is(err, app.ErrInvalidTicket) {
		t.Fatal("ticket reutilizado")
	}
	// Token WS: vence a los 30 s.
	e.clk.Advance(31 * time.Second)
	if _, err := e.svc.ConsumeWSToken(ctx, hs.WSToken); !errors.Is(err, app.ErrInvalidTicket) {
		t.Fatal("token WS vencido aceptado")
	}
}

func TestTicketExpiry(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	r, _ := e.svc.Redeem(ctx, nc.Code, "")
	e.clk.Advance(15 * time.Minute)
	if _, err := e.svc.AgentHandshake(ctx, r.Ticket, "PC", "u", ""); !errors.Is(err, app.ErrInvalidTicket) {
		t.Fatal("ticket vencido aceptado")
	}
}

func TestWSTokenSingleUse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	r, _ := e.svc.Redeem(ctx, nc.Code, "")
	hs, _ := e.svc.AgentHandshake(ctx, r.Ticket, "PC", "u", "")
	if id, err := e.svc.ConsumeWSToken(ctx, hs.WSToken); err != nil || id != nc.Session.ID {
		t.Fatal(err)
	}
	if _, err := e.svc.ConsumeWSToken(ctx, hs.WSToken); !errors.Is(err, app.ErrInvalidTicket) {
		t.Fatal("token WS reutilizado")
	}
	if _, err := e.svc.ConsumeWSToken(ctx, strings.Repeat("A", 43)); !errors.Is(err, app.ErrInvalidTicket) {
		t.Fatal("token inventado aceptado")
	}
}
