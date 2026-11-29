package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/clock"
	"soporte/server/internal/config"
	"soporte/server/internal/dbtest"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/store"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

type memAudit struct {
	mu  sync.Mutex
	evs []store.AuditEvent
}

func (m *memAudit) Record(_ context.Context, e store.AuditEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evs = append(m.evs, e)
}

func (m *memAudit) types() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.evs {
		out = append(out, e.Type)
	}
	return out
}

type env struct {
	svc   *app.Service
	clk   *clock.Fake
	aud   *memAudit
	op    *store.Operator
	store *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st := store.New(dbtest.New(t))
	ctx := context.Background()
	id, err := st.CreateOperator(ctx, "vincent", "hash", []byte("enc"), store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Pepper: []byte(strings.Repeat("p", 32)), CodeTTL: 10 * time.Minute, TicketTTL: 15 * time.Minute,
		WSTokenTTL: 30 * time.Second, MaxActiveCodes: 20, PublicHost: "ayuda.test", Scheme: "https",
	}
	clk := clock.NewFake(t0)
	aud := &memAudit{}
	return &env{
		svc: &app.Service{Store: st, Clock: clk, Cfg: cfg, Audit: aud},
		clk: clk, aud: aud, store: st,
		op: &store.Operator{ID: id, Username: "vincent"},
	}
}

func TestCreateAndRedeem(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, err := e.svc.CreateCode(ctx, e.op, "10.0.0.1", app.CodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(nc.Code) != 6 {
		t.Fatal(nc.Code)
	}
	// Con espacios, como lo escribiría una persona.
	r, err := e.svc.Redeem(ctx, nc.Code[:3]+" "+nc.Code[3:], "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if r.SessionID != nc.Session.ID || len(r.Ticket) != 43 || !r.TicketExpires.Equal(t0.Add(15*time.Minute)) {
		t.Fatalf("%+v", r)
	}
	if _, err := e.svc.Redeem(ctx, nc.Code, "1.1.1.1"); !errors.Is(err, app.ErrInvalidCode) {
		t.Fatal("segundo canje aceptado")
	}
	got := strings.Join(e.aud.types(), ",")
	if got != "code_created,code_redeemed,redeem_failed" {
		t.Fatal(got)
	}
}

func TestRedeemExpiryWithFakeClock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	e.clk.Advance(10*time.Minute - time.Second)
	nc2, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	if _, err := e.svc.Redeem(ctx, nc.Code, ""); err != nil {
		t.Fatalf("un segundo antes del vencimiento debía funcionar: %v", err)
	}
	e.clk.Advance(10 * time.Minute)
	if _, err := e.svc.Redeem(ctx, nc2.Code, ""); !errors.Is(err, app.ErrInvalidCode) {
		t.Fatal("código vencido aceptado")
	}
}

func TestRedeemBadFormat(t *testing.T) {
	e := newEnv(t)
	for _, c := range []string{"", "abc", "1234567", "12345"} {
		if _, err := e.svc.Redeem(context.Background(), c, ""); !errors.Is(err, app.ErrInvalidCode) {
			t.Fatalf("%q: %v", c, err)
		}
	}
}

// Canje concurrente: exactamente un éxito.
func TestConcurrentRedeemExactlyOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nc, err := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const n = 40
	var ok, fail atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := e.svc.Redeem(ctx, nc.Code, "")
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, app.ErrInvalidCode):
				fail.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if ok.Load() != 1 || fail.Load() != n-1 {
		t.Fatalf("éxitos=%d fallos=%d", ok.Load(), fail.Load())
	}
}

func TestTooManyCodes(t *testing.T) {
	e := newEnv(t)
	e.svc.Cfg.MaxActiveCodes = 2
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{}); !errors.Is(err, app.ErrTooManyCodes) {
		t.Fatal(err)
	}
}

// Fuente "aleatoria" que repite el mismo código: obliga a reintentar por colisión.
type fixedReader struct{ calls atomic.Int32 }

func (f *fixedReader) Read(p []byte) (int, error) {
	// Las primeras lecturas producen siempre los mismos bytes; después, otros.
	v := byte(1)
	if f.calls.Add(1) > 2 {
		v = byte(7)
	}
	for i := range p {
		p[i] = v
	}
	return len(p), nil
}

func TestCodeCollisionRetries(t *testing.T) {
	e := newEnv(t)
	e.svc.Rand = &fixedReader{}
	ctx := context.Background()
	a, err := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Code == b.Code {
		t.Fatal("dos códigos activos iguales")
	}
}

func TestRedeemRateLimitPerIP(t *testing.T) {
	e := newEnv(t)
	e.svc.PublicIPLimit = ratelimit.New(5, 15*time.Minute, e.clk)
	ctx := context.Background()
	nc, _ := e.svc.CreateCode(ctx, e.op, "", app.CodeOptions{})
	for i := 0; i < 5; i++ {
		if _, err := e.svc.Redeem(ctx, "000000", "6.6.6.6"); !errors.Is(err, app.ErrInvalidCode) {
			t.Fatal(i, err)
		}
	}
	// Bloqueada incluso con el código correcto.
	if _, err := e.svc.Redeem(ctx, nc.Code, "6.6.6.6"); !errors.Is(err, app.ErrRateLimited) {
		t.Fatalf("IP no bloqueada: %v", err)
	}
	// Otra IP sí puede.
	if _, err := e.svc.Redeem(ctx, nc.Code, "7.7.7.7"); err != nil {
		t.Fatal(err)
	}
	// Al terminar la ventana, la IP vuelve a poder intentar.
	e.clk.Advance(15 * time.Minute)
	if _, err := e.svc.Redeem(ctx, "000000", "6.6.6.6"); !errors.Is(err, app.ErrInvalidCode) {
		t.Fatal(err)
	}
}

func TestRedeemGlobalLimit(t *testing.T) {
	e := newEnv(t)
	e.svc.PublicIPLimit = ratelimit.New(5, 15*time.Minute, e.clk)
	e.svc.PublicGlobalLimit = ratelimit.New(10, time.Minute, e.clk)
	ctx := context.Background()
	// Ataque distribuido: 10 IPs con un fallo cada una.
	for i := 0; i < 10; i++ {
		_, _ = e.svc.Redeem(ctx, "000000", fmt.Sprintf("10.0.0.%d", i))
	}
	if _, err := e.svc.Redeem(ctx, "000000", "10.0.1.1"); !errors.Is(err, app.ErrRateLimited) {
		t.Fatalf("límite global no aplicado: %v", err)
	}
	e.clk.Advance(time.Minute)
	if _, err := e.svc.Redeem(ctx, "000000", "10.0.1.1"); !errors.Is(err, app.ErrInvalidCode) {
		t.Fatal(err)
	}
}
