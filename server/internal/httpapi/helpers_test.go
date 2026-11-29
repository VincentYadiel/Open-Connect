package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/audit"
	"soporte/server/internal/auth"
	"soporte/server/internal/clock"
	"soporte/server/internal/config"
	"soporte/server/internal/dbtest"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/relay"
	"soporte/server/internal/store"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

type harness struct {
	t      *testing.T
	cfg    *config.Config
	clk    *clock.Fake
	svc    *app.Service
	srv    *Server
	h      http.Handler
	secret string
}

func fullConfig() *config.Config {
	return &config.Config{
		PublicHost: "ayuda.test", ConsoleHost: "consola.test", Scheme: "https",
		Pepper: []byte(strings.Repeat("p", 32)), TOTPEncKey: []byte(strings.Repeat("k", 32)),
		CodeTTL: 10 * time.Minute, TicketTTL: 15 * time.Minute, WSTokenTTL: 30 * time.Second, EnrollTTL: 24 * time.Hour,
		OperatorTTL: 12 * time.Hour, MaxActiveCodes: 20, ClientIPHeader: "X-Real-IP",
		AgentDownloadName:  "OpenConnect.exe",
		MaxVideoFrameBytes: 1 << 20, MaxControlFrameBytes: 4 << 10,
	}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := newEmptyHarness(t)
	_, secret, err := app.CreateOperator(context.Background(), h.svc.Store, h.cfg.TOTPEncKey, "admin", "una contraseña larga", store.RoleAdmin,
		auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16})
	if err != nil {
		t.Fatal(err)
	}
	h.secret = secret
	return h
}

// newEmptyHarness: servidor sin ningún operador (asistente de primer arranque).
func newEmptyHarness(t *testing.T) *harness {
	t.Helper()
	st := store.New(dbtest.New(t))
	cfg := fullConfig()
	clk := clock.NewFake(t0)
	svc := &app.Service{Store: st, Clock: clk, Cfg: cfg,
		PublicIPLimit: ratelimit.New(5, 15*time.Minute, clk), PublicGlobalLimit: ratelimit.New(30, time.Minute, clk)}
	svc.Audit = &audit.DB{W: st, Log: discard()}
	rc := relay.DefaultConfig()
	svc.Relay = relay.New(rc, app.RelayEvents{S: svc}, discard())
	t.Cleanup(svc.Relay.Shutdown)
	svc.FastPasswords = true
	srv := New(cfg, discard(), Deps{Service: svc, LoginLimits: app.LoginLimits{
		PerIP: ratelimit.New(10, 15*time.Minute, clk), PerUser: ratelimit.New(5, 15*time.Minute, clk)}})
	return &harness{t: t, cfg: cfg, clk: clk, svc: svc, srv: srv, h: srv.Handler()}
}

type reqOpt func(*http.Request)

func withOrigin(o string) reqOpt { return func(r *http.Request) { r.Header.Set("Origin", o) } }
func withCookie(v string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "__Host-soporte", Value: v}) }
}

func (h *harness) do(method, host, path string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	h.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, rd)
	r.Host = host
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func (h *harness) totp() string {
	c, err := auth.TOTPCode(h.secret, h.clk.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

// login devuelve el valor de la cookie de sesión.
func (h *harness) login() string {
	h.t.Helper()
	w := h.do("POST", "consola.test", "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": h.totp()},
		withOrigin("https://consola.test"))
	if w.Code != 200 {
		h.t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-soporte" {
			return c.Value
		}
	}
	h.t.Fatal("sin cookie")
	return ""
}
