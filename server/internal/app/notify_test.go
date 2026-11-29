package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/notify"
	"soporte/server/internal/store"
)

// receiver es un destino de webhooks de prueba: guarda lo que recibe por ruta.
type receiver struct {
	mu   sync.Mutex
	got  map[string][]string
	srv  *httptest.Server
	hits map[string]int
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{got: map[string][]string{}, hits: map[string]int{}}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.hits[req.URL.Path]++
		r.got[req.URL.Path] = append(r.got[req.URL.Path], string(b))
		r.mu.Unlock()
		if strings.HasPrefix(req.URL.Path, "/fail") {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) bodies(path string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got[path]...)
}

func (r *receiver) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = map[string][]string{}
}

func notifyEnv(t *testing.T) (*env, *receiver) {
	t.Helper()
	e := usersEnv(t)
	rc := newReceiver(t)
	e.svc.Cfg.WebhookAllowPrivate = true // el receptor de prueba está en 127.0.0.1
	e.svc.Sender = notify.NewSenderClient(rc.srv.Client())
	t.Cleanup(app.SetNotifyRetries(10 * time.Millisecond))
	return e, rc
}

const (
	uaChrome  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	uaChrome2 = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/132.0.0.0 Safari/537.36"
	uaFirefox = "Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0"
)

func TestWebhooksAdmin(t *testing.T) {
	e, rc := notifyEnv(t)
	ctx := context.Background()
	tech := &store.Operator{ID: 999, Username: "x", Role: store.RoleTechnician}
	if _, err := e.svc.AddWebhook(ctx, tech, "Slack", notify.KindSlack, rc.srv.URL+"/g", ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("técnico: %v", err)
	}
	var inv *app.InvalidError
	for _, bad := range []struct{ name, kind, url string }{
		{"", notify.KindJSON, rc.srv.URL + "/g"}, {"X", "email", rc.srv.URL + "/g"}, {"X", notify.KindJSON, "http://example.com/x"},
	} {
		if _, err := e.svc.AddWebhook(ctx, e.op, bad.name, bad.kind, bad.url, ""); !errors.As(err, &inv) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	// Sin WEBHOOK_ALLOW_PRIVATE, una IP local no se acepta.
	e.svc.Cfg.WebhookAllowPrivate = false
	if _, err := e.svc.AddWebhook(ctx, e.op, "LAN", notify.KindJSON, "https://192.168.1.10/x", ""); !errors.As(err, &inv) {
		t.Fatalf("LAN: %v", err)
	}
	e.svc.Cfg.WebhookAllowPrivate = true

	w, err := e.svc.AddWebhook(ctx, e.op, "Equipo", notify.KindJSON, rc.srv.URL+"/g?token=SECRETO", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.URLHint, "SECRETO") || strings.Contains(w.URLHint, "/g") {
		t.Fatalf("la pista muestra la URL: %q", w.URLHint)
	}
	js, _ := json.Marshal(w)
	if strings.Contains(string(js), "SECRETO") {
		t.Fatal("el JSON expone la URL")
	}
	// Probar: llega el aviso de prueba.
	if err := e.svc.TestWebhook(ctx, e.op, w.ID, false); err != nil {
		t.Fatal(err)
	}
	if b := rc.bodies("/g"); len(b) != 1 || !strings.Contains(b[0], `"event":"test"`) || !strings.Contains(b[0], `"product":"Open Connect"`) {
		t.Fatalf("prueba: %v", b)
	}
	// Un webhook que falla: el error queda anotado (sin la URL).
	bad, _ := e.svc.AddWebhook(ctx, e.op, "Roto", notify.KindSlack, rc.srv.URL+"/fail?token=SECRETO", "")
	if err := e.svc.TestWebhook(ctx, e.op, bad.ID, false); !errors.As(err, &inv) || strings.Contains(err.Error(), "SECRETO") {
		t.Fatalf("falla: %v", err)
	}
	got, _ := e.store.Webhook(ctx, bad.ID)
	if got.LastError == nil || !strings.Contains(*got.LastError, "500") || got.LastOKAt != nil {
		t.Fatalf("resultado: %+v", got)
	}

	// Los eventos de usuarios y equipos llegan al general (con reintentos al roto).
	rc.reset()
	if _, err := e.svc.CreateUser(ctx, e.op, "ana", "", store.RoleTechnician, ""); err != nil {
		t.Fatal(err)
	}
	e.svc.WaitNotifications()
	if b := rc.bodies("/g"); len(b) != 1 || !strings.Contains(b[0], "Usuario nuevo") || !strings.Contains(b[0], "dio de alta a ana") {
		t.Fatalf("alta: %v", b)
	}
	if n := len(rc.bodies("/fail")); n != 2 {
		t.Fatalf("reintentos al roto: %d", n)
	}
	// Borrar.
	if err := e.svc.DeleteWebhook(ctx, e.op, bad.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteWebhook(ctx, e.op, bad.ID, ""); !errors.Is(err, app.ErrWebhookNotFound) {
		t.Fatal(err)
	}
	list, _ := e.svc.ListWebhooks(ctx, e.op)
	if len(list) != 1 {
		t.Fatalf("lista: %d", len(list))
	}
}

func TestNewLoginNotices(t *testing.T) {
	e, rc := notifyEnv(t)
	ctx := context.Background()
	secret := setupOperator(t, e) // "admin"
	if _, err := e.svc.AddWebhook(ctx, e.op, "General", notify.KindJSON, rc.srv.URL+"/g", ""); err != nil {
		t.Fatal(err)
	}
	admin, _ := e.store.OperatorByUsername(ctx, "admin")
	// Webhook propio del usuario (Slack).
	if _, err := e.svc.SetMyWebhook(ctx, admin, notify.KindSlack, rc.srv.URL+"/mine", ""); err != nil {
		t.Fatal(err)
	}
	login := func(ip, ua string) {
		t.Helper()
		e.clk.Advance(31 * time.Second)
		if _, err := e.svc.Login(ctx, app.LoginLimits{}, "admin", "una contraseña larga", code(t, secret, e.clk.Now()), ip, ua); err != nil {
			t.Fatal(err)
		}
		e.svc.WaitNotifications()
	}
	expect := func(what string, wantGeneral, wantMine int, contains string) {
		t.Helper()
		g, m := rc.bodies("/g"), rc.bodies("/mine")
		if len(g) != wantGeneral || len(m) != wantMine {
			t.Fatalf("%s: general %d, propio %d", what, len(g), len(m))
		}
		if contains != "" && (!strings.Contains(g[len(g)-1], contains) || !strings.Contains(m[len(m)-1], contains)) {
			t.Fatalf("%s: falta %q en %s / %s", what, contains, g[len(g)-1], m[len(m)-1])
		}
		rc.reset()
	}

	login("24.138.237.107", uaChrome)
	expect("primer inicio", 1, 1, "primer inicio de sesión")
	login("24.138.237.107", uaChrome)
	expect("mismo origen", 0, 0, "")
	login("24.138.237.9", uaChrome2) // misma red, Chrome actualizado
	expect("misma red y navegador", 0, 0, "")
	login("8.8.8.8", uaChrome)
	expect("red nueva", 1, 1, "red nueva")
	login("8.8.8.8", uaFirefox)
	expect("navegador nuevo", 1, 1, "navegador nuevo")
	if b := rc.bodies("/g"); len(b) != 0 {
		t.Fatal("quedaron avisos")
	}

	// El webhook propio no recibe los avisos de otros eventos.
	if _, err := e.svc.CreateUser(ctx, e.op, "beto", "", store.RoleTechnician, ""); err != nil {
		t.Fatal(err)
	}
	e.svc.WaitNotifications()
	expect("alta de usuario", 1, 0, "")

	// Quitar el webhook propio.
	if err := e.svc.DeleteMyWebhook(ctx, admin, ""); err != nil {
		t.Fatal(err)
	}
	if w, _ := e.svc.MyWebhook(ctx, admin); w != nil {
		t.Fatal("sigue el webhook propio")
	}
	if err := e.svc.DeleteMyWebhook(ctx, admin, ""); !errors.Is(err, app.ErrWebhookNotFound) {
		t.Fatal(err)
	}
}
