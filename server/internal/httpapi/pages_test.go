package httpapi

import (
	"strings"
	"testing"
)

func TestPages(t *testing.T) {
	h := New(testConfig(), discard(), Deps{}).Handler()
	get := func(host, path string) (int, string, string) {
		r := newReq("GET", host, path)
		w := record(h, r)
		return w.Code, w.Body.String(), w.Header().Get("Content-Type")
	}
	code, body, ct := get("ayuda.test", "/")
	if code != 200 || !strings.Contains(body, `action="/api/public/redeem"`) || !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("página pública: %d %s", code, ct)
	}
	// El parámetro e solo elige un mensaje fijo: nunca se refleja.
	_, body, _ = get("ayuda.test", "/?e=<script>alert(1)</script>")
	if strings.Contains(body, "<script>alert") || strings.Contains(body, `class="pub-error"`) {
		t.Fatal("la página refleja la URL")
	}
	_, body, _ = get("ayuda.test", "/?e=invalid")
	if !strings.Contains(body, "no es válido") {
		t.Fatal("falta el mensaje de error")
	}
	code, body, _ = get("consola.test", "/")
	if code != 200 || !strings.Contains(body, `src="/static/console.js?v=`) || strings.Contains(body, "<script>") {
		t.Fatalf("consola: %d", code)
	}
	code, body, ct = get("consola.test", "/static/console.js")
	if code != 200 || !strings.Contains(ct, "javascript") || strings.Contains(body, "innerHTML") {
		t.Fatalf("console.js: %d %s", code, ct)
	}
	if code, _, _ := get("ayuda.test", "/static/style.css"); code != 200 {
		t.Fatal(code)
	}
	if code, _, _ := get("ayuda.test", "/no-existe"); code != 404 {
		t.Fatal(code)
	}
	r := newReq("GET", "consola.test", "/")
	w := record(h, r)
	// Con no-referrer, el navegador envía "Origin: null" en el POST del formulario
	// de canje y el servidor lo rechaza (error visto en la VM).
	if rp := w.Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Fatalf("Referrer-Policy %q rompe la verificación de Origin del formulario", rp)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self' wss://consola.test") || strings.Contains(csp, "unsafe") {
		t.Fatal(csp)
	}
}
