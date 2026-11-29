package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"soporte/server/internal/dbtest"
	"soporte/server/internal/store"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func h(s string) []byte { b := sha256.Sum256([]byte(s)); return b[:] }

func newStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	st := store.New(dbtest.New(t))
	id, err := st.CreateOperator(context.Background(), "vincent", "hash", []byte("enc"), store.RoleTechnician)
	if err != nil {
		t.Fatal(err)
	}
	return st, id
}

func TestOperatorAndTOTPReplay(t *testing.T) {
	st, id := newStore(t)
	ctx := context.Background()
	if _, err := st.CreateOperator(ctx, "vincent", "x", []byte("y"), store.RoleAdmin); !errors.Is(err, store.ErrDuplicateLogin) {
		t.Fatalf("duplicado: %v", err)
	}
	if _, err := st.OperatorByUsername(ctx, "nadie"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	ok, _ := st.AdvanceTOTPStep(ctx, id, 100)
	if !ok {
		t.Fatal("el primer paso debía aceptarse")
	}
	for _, step := range []int64{100, 99} {
		if ok, _ := st.AdvanceTOTPStep(ctx, id, step); ok {
			t.Fatalf("paso %d repetido/anterior aceptado", step)
		}
	}
}

func TestOperatorSessions(t *testing.T) {
	st, id := newStore(t)
	ctx := context.Background()
	tok := h("cookie")
	if err := st.CreateOperatorSession(ctx, tok, id, t0, t0.Add(time.Hour), "1.2.3.4", "ua"); err != nil {
		t.Fatal(err)
	}
	if o, err := st.OperatorBySession(ctx, tok, t0.Add(time.Minute), time.Time{}); err != nil || o.ID != id {
		t.Fatalf("sesión vigente: %v", err)
	}
	if _, err := st.OperatorBySession(ctx, tok, t0.Add(2*time.Hour), time.Time{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("sesión vencida aceptada")
	}
	_ = st.RevokeOperatorSession(ctx, tok, t0)
	if _, err := st.OperatorBySession(ctx, tok, t0.Add(time.Minute), time.Time{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("sesión revocada aceptada")
	}
}

func TestSupportSessionLifecycle(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	ss, err := st.CreateSupportSession(ctx, h("123456"), op, nil, "", t0, t0.Add(10*time.Minute), 5)
	if err != nil {
		t.Fatal(err)
	}
	if ss.State != store.StatePending {
		t.Fatal(ss.State)
	}
	// Mismo código mientras está activo: colisión.
	if _, err := st.CreateSupportSession(ctx, h("123456"), op, nil, "", t0, t0.Add(10*time.Minute), 5); !errors.Is(err, store.ErrCodeCollision) {
		t.Fatalf("colisión: %v", err)
	}
	// Código equivocado.
	if _, err := st.RedeemCode(ctx, h("000000"), t0, h("tk"), t0.Add(15*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	id, err := st.RedeemCode(ctx, h("123456"), t0.Add(time.Minute), h("tk"), t0.Add(16*time.Minute))
	if err != nil || id != ss.ID {
		t.Fatalf("canje: %v", err)
	}
	// Un solo uso.
	if _, err := st.RedeemCode(ctx, h("123456"), t0.Add(time.Minute), h("tk2"), t0.Add(16*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("canje repetido aceptado")
	}
	// Ticket: un solo uso.
	sid, err := st.ConsumeTicket(ctx, h("tk"), t0.Add(2*time.Minute), "PC-1", "ana", h("ws"), t0.Add(2*time.Minute+30*time.Second))
	if err != nil || sid != ss.ID {
		t.Fatalf("ticket: %v", err)
	}
	if _, err := st.ConsumeTicket(ctx, h("tk"), t0.Add(2*time.Minute), "PC-1", "ana", h("ws2"), t0.Add(3*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("ticket repetido aceptado")
	}
	// Token WS vencido.
	if _, err := st.ConsumeWSToken(ctx, h("ws"), t0.Add(3*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("token WS vencido aceptado")
	}
	if sid, err := st.ConsumeWSToken(ctx, h("ws"), t0.Add(2*time.Minute+10*time.Second)); err != nil || sid != ss.ID {
		t.Fatalf("token WS: %v", err)
	}
	if _, err := st.ConsumeWSToken(ctx, h("ws"), t0.Add(2*time.Minute+10*time.Second)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("token WS repetido aceptado")
	}
	// Transiciones en orden.
	if err := st.Transition(ctx, ss.ID, store.StateConsented, t0); !errors.Is(err, store.ErrBadTransition) {
		t.Fatal("se saltó agent_connected")
	}
	for _, to := range []string{store.StateAgentConnected, store.StateConsented, store.StateActive} {
		if err := st.Transition(ctx, ss.ID, to, t0.Add(3*time.Minute)); err != nil {
			t.Fatalf("%s: %v", to, err)
		}
	}
	ended, err := st.EndSession(ctx, ss.ID, "operator", t0.Add(10*time.Minute))
	if err != nil || ended.State != store.StateEnded || *ended.EndReason != "operator" {
		t.Fatalf("fin: %v", err)
	}
	if _, err := st.EndSession(ctx, ss.ID, "otra", t0.Add(11*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("se terminó dos veces")
	}
	got, err := st.Session(ctx, ss.ID)
	if err != nil || *got.AgentHostname != "PC-1" || *got.AgentUsername != "ana" {
		t.Fatalf("sesión: %+v %v", got, err)
	}
	if _, err := st.Session(ctx, "no-es-uuid"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestCodeExpiryAndReuse(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	ss, err := st.CreateSupportSession(ctx, h("111111"), op, nil, "", t0, t0.Add(10*time.Minute), 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RedeemCode(ctx, h("111111"), t0.Add(10*time.Minute), h("tk"), t0.Add(25*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("código vencido aceptado")
	}
	// Al crear otro con el mismo código después del vencimiento, el viejo pasa a expired.
	if _, err := st.CreateSupportSession(ctx, h("111111"), op, nil, "", t0.Add(11*time.Minute), t0.Add(21*time.Minute), 5); err != nil {
		t.Fatalf("reutilizar código vencido: %v", err)
	}
	old, _ := st.Session(ctx, ss.ID)
	if old.State != store.StateExpired {
		t.Fatal(old.State)
	}
}

func TestMaxActiveCodes(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	for i, c := range []string{"1", "2"} {
		if _, err := st.CreateSupportSession(ctx, h(c), op, nil, "", t0, t0.Add(10*time.Minute), 2); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := st.CreateSupportSession(ctx, h("3"), op, nil, "", t0, t0.Add(10*time.Minute), 2); !errors.Is(err, store.ErrTooManyActive) {
		t.Fatalf("tope: %v", err)
	}
	// Cuando vencen, vuelve a haber lugar.
	if _, err := st.CreateSupportSession(ctx, h("3"), op, nil, "", t0.Add(11*time.Minute), t0.Add(21*time.Minute), 2); err != nil {
		t.Fatal(err)
	}
}

func TestExpireStaleAndOrphans(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	a, _ := st.CreateSupportSession(ctx, h("a"), op, nil, "", t0, t0.Add(10*time.Minute), 5)
	b, _ := st.CreateSupportSession(ctx, h("b"), op, nil, "", t0, t0.Add(10*time.Minute), 5)
	c, _ := st.CreateSupportSession(ctx, h("c"), op, nil, "", t0, t0.Add(10*time.Minute), 5)
	_, _ = st.RedeemCode(ctx, h("b"), t0, h("tb"), t0.Add(15*time.Minute))
	_, _ = st.RedeemCode(ctx, h("c"), t0, h("tc"), t0.Add(15*time.Minute))
	_, _ = st.ConsumeTicket(ctx, h("tc"), t0, "pc", "u", h("wc"), t0.Add(30*time.Second))
	_, _ = st.ConsumeWSToken(ctx, h("wc"), t0)
	_ = st.Transition(ctx, c.ID, store.StateAgentConnected, t0)

	n, err := st.ExpireStale(ctx, t0.Add(5*time.Minute))
	if err != nil || n != 0 {
		t.Fatalf("nada debía vencer aún: %d %v", n, err)
	}
	n, err = st.ExpireStale(ctx, t0.Add(16*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("debían vencer a y b: %d %v", n, err)
	}
	for _, id := range []string{a.ID, b.ID} {
		s, _ := st.Session(ctx, id)
		if s.State != store.StateExpired {
			t.Fatal(id, s.State)
		}
	}
	ids, err := st.EndOrphaned(ctx, t0.Add(17*time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != c.ID {
		t.Fatalf("huérfanas: %v %v", ids, err)
	}
}

func TestAuditAndPurge(t *testing.T) {
	st, op := newStore(t)
	ctx := context.Background()
	ip := "10.0.0.1"
	old := store.AuditEvent{At: t0.Add(-366 * 24 * time.Hour), Type: "login_ok", Actor: "operator:vincent", OperatorID: &op, IP: &ip}
	recent := store.AuditEvent{At: t0, Type: "code_created", Actor: "operator:vincent", OperatorID: &op, Meta: map[string]any{"ttl_s": 600}}
	for _, e := range []store.AuditEvent{old, recent} {
		if err := st.InsertAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Purge(ctx, t0, 365*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	evs, err := st.ListAudit(ctx, "", 10)
	if err != nil || len(evs) != 1 || evs[0].Type != "code_created" || evs[0].Meta["ttl_s"].(float64) != 600 {
		t.Fatalf("auditoría tras purga: %+v %v", evs, err)
	}
}
