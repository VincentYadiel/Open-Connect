package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"soporte/server/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{PublicHost: "ayuda.test", ConsoleHost: "consola.test", Scheme: "https"}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestHealthzAndHostRouting(t *testing.T) {
	h := New(testConfig(), discard(), Deps{}).Handler()
	for _, host := range []string{"ayuda.test", "consola.test:443", "localhost:8080"} {
		r := httptest.NewRequest("GET", "/healthz", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "ok\n" {
			t.Fatalf("%s: %d %q", host, w.Code, w.Body.String())
		}
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatal("faltan cabeceras de seguridad")
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "otro.test"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMisdirectedRequest {
		t.Fatalf("host desconocido: %d", w.Code)
	}
}

func TestHostOnly(t *testing.T) {
	cases := map[string]string{"A.test:443": "a.test", "a.test": "a.test", "[::1]:80": "[::1]"}
	for in, want := range cases {
		if got := hostOnly(in); got != want {
			t.Errorf("%s → %s, quería %s", in, got, want)
		}
	}
}

func newReq(method, host, path string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	return r
}

func record(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
