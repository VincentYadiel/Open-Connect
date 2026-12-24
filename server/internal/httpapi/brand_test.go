package httpapi

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"soporte/server/internal/app"
	"soporte/server/internal/auth"
	"soporte/server/internal/store"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// putRaw manda un cuerpo crudo (la imagen) con su Content-Type.
func (h *harness) putRaw(path, contentType string, body []byte, opts ...reqOpt) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest("PUT", path, bytes.NewReader(body))
	r.Host = "consola.test"
	r.Header.Set("Content-Type", contentType)
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func TestBrandAPIAndPages(t *testing.T) {
	h := newHarness(t)
	admin := h.login()
	o := withOrigin(consoleOrigin)

	// Sin marca: Open Connect, sin crédito, sin logo.
	page := h.do("GET", "ayuda.test", "/", nil).Body.String()
	if !strings.Contains(page, "<title>Open Connect · Soporte remoto</title>") || strings.Contains(page, "con tecnología") ||
		!strings.Contains(page, `<img class="brand-icon" src="/static/icon.svg`) || !strings.Contains(page, `rel="icon" type="image/svg+xml" href="/static/icon.svg`) ||
		!strings.Contains(page, `class="pub-logo"`) || !strings.Contains(page, "OpenConnect.exe") {
		t.Fatal("página por defecto")
	}
	if w := h.do("GET", "ayuda.test", "/brand.css", nil); w.Code != 200 || w.Body.Len() != 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("brand.css: %d %q", w.Code, w.Body)
	}
	if w := h.do("GET", "ayuda.test", "/brand/logo", nil); w.Code != 404 {
		t.Fatalf("sin logo: %d", w.Code)
	}

	// Un técnico no edita la marca.
	_, secret, err := app.CreateOperator(context.Background(), h.svc.Store, h.cfg.TOTPEncKey, "tecnico", "una contraseña larga",
		store.RoleTechnician, auth.Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := auth.TOTPCode(secret, h.clk.Now())
	tech, _ := h.loginAs("tecnico", "una contraseña larga", c)
	if w := h.do("GET", "consola.test", "/api/brand", nil, withCookie(tech)); w.Code != 403 {
		t.Fatalf("técnico lee: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/brand", map[string]string{"name": "X"}, withCookie(tech), o); w.Code != 403 {
		t.Fatalf("técnico edita: %d", w.Code)
	}

	// Datos.
	set := map[string]any{"name": "Soporte Acme", "color": "#1a7f37", "bg_color": "#eef3ee", "help_title": "Hola de Acme",
		"help_intro": "Escribe el código <b>", "help_footer": "Acme S.A."}
	if w := h.do("PUT", "consola.test", "/api/brand", set, withCookie(admin)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	if w := h.do("PUT", "consola.test", "/api/brand", set, withCookie(admin), o); w.Code != 400 {
		t.Fatalf("texto con <: %d", w.Code)
	}
	set["help_intro"] = "Escribe el código que te dio Acme."
	w := h.do("PUT", "consola.test", "/api/brand", set, withCookie(admin), o)
	if w.Code != 200 {
		t.Fatalf("guardar: %d %s", w.Code, w.Body)
	}
	br := decode[map[string]any](t, w.Body.Bytes())
	if br["exe_name"] != "SoporteAcme.exe" || br["defaults"].(map[string]any)["name"] != "Open Connect" {
		t.Fatalf("%v", br)
	}
	page = h.do("GET", "ayuda.test", "/", nil).Body.String()
	for _, want := range []string{"<title>Soporte Acme · Soporte remoto</title>", "Hola de Acme", "Escribe el código que te dio Acme.",
		"Soporte Acme · Acme S.A.", "con tecnología de Open Connect", "SoporteAcme.exe", "«Soporte Acme se instaló correctamente»",
		`<span class="brand-mark">SA</span>`, `href="/brand.css"`, `rel="icon" type="image/svg+xml" href="/brand/initials.svg"`} {
		if !strings.Contains(page, want) {
			t.Errorf("falta %q en la ayuda", want)
		}
	}
	cons := h.do("GET", "consola.test", "/", nil).Body.String()
	if !strings.Contains(cons, `data-brand="Soporte Acme"`) || !strings.Contains(cons, "<title>Soporte Acme · Consola</title>") {
		t.Fatal("consola sin la marca")
	}
	css := h.do("GET", "ayuda.test", "/brand.css", nil).Body.String()
	if !strings.Contains(css, "--blue: #1a7f37") || !strings.Contains(css, "background-color: #eef3ee") {
		t.Fatalf("css: %s", css)
	}
	if got := h.srv.downloadName(httptest.NewRequest("GET", "/", nil)); got != "SoporteAcme.exe" {
		t.Fatalf("descarga: %q", got)
	}

	// Logo: tipo y contenido válidos.
	if w := h.putRaw("/api/brand/logo", "image/gif", []byte("GIF89a"), withCookie(admin), o); w.Code != 415 {
		t.Fatalf("gif: %d", w.Code)
	}
	if w := h.putRaw("/api/brand/logo", "image/png", []byte("no es png"), withCookie(admin), o); w.Code != 400 {
		t.Fatalf("basura: %d", w.Code)
	}
	if w := h.putRaw("/api/brand/favicon", "image/png", testPNG(t, 8, 8), withCookie(admin), o); w.Code != 404 {
		t.Fatalf("tipo raro: %d", w.Code)
	}
	if w := h.putRaw("/api/brand/logo", "image/png", testPNG(t, 8, 8), withCookie(admin)); w.Code != 403 {
		t.Fatalf("sin Origin: %d", w.Code)
	}
	// Más de 5 MB: 413 con un mensaje que dice el límite.
	if w := h.putRaw("/api/brand/logo", "image/png", make([]byte, 5<<20+1), withCookie(admin), o); w.Code != 413 ||
		!strings.Contains(w.Body.String(), "5 MB") {
		t.Fatalf("grande: %d %s", w.Code, w.Body)
	}
	// WebP se acepta (se guarda como PNG).
	webp, err := os.ReadFile("../brand/testdata/sample.webp")
	if err != nil {
		t.Fatal(err)
	}
	if w := h.putRaw("/api/brand/logo", "image/webp", webp, withCookie(admin), o); w.Code != 200 {
		t.Fatalf("webp: %d %s", w.Code, w.Body)
	}
	// Los límites llegan a la consola para mostrarlos junto a «Subir».
	lim := decode[map[string]any](t, h.do("GET", "consola.test", "/api/brand", nil, withCookie(admin)).Body.Bytes())["limits"].(map[string]any)
	if lim["max_bytes"] != float64(5<<20) || lim["max_side"] != float64(8000) || lim["logo_side"] != float64(512) || lim["background_side"] != float64(2560) {
		t.Fatalf("límites: %v", lim)
	}
	w = h.putRaw("/api/brand/logo", "image/png", testPNG(t, 600, 200), withCookie(admin), o)
	if w.Code != 200 {
		t.Fatalf("logo: %d %s", w.Code, w.Body)
	}
	logoURL := decode[map[string]any](t, w.Body.Bytes())["logo_url"].(string)
	lw := h.do("GET", "ayuda.test", logoURL, nil)
	if lw.Code != 200 || lw.Header().Get("Content-Type") != "image/png" || !strings.Contains(lw.Header().Get("Cache-Control"), "immutable") ||
		!strings.Contains(lw.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("logo servido: %d %v", lw.Code, lw.Header())
	}
	if w := h.do("GET", "ayuda.test", "/brand/logo?v=viejo", nil); w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatal("versión vieja no debe quedar en caché")
	}
	page = h.do("GET", "ayuda.test", "/", nil).Body.String()
	if !strings.Contains(page, `<img class="brand-logo" src="`+logoURL) || !strings.Contains(page, `<link rel="icon" href="`+logoURL) {
		t.Fatal("la ayuda no muestra el logo")
	}
	// Con marca propia, el logo de Open Connect no aparece en ninguna página.
	for _, host := range []string{"ayuda.test", "consola.test"} {
		for _, path := range []string{"/", "/instalar", "/?p=android"} {
			if b := h.do("GET", host, path, nil).Body.String(); strings.Contains(b, "/static/icon.svg") || strings.Contains(b, "/static/icon-192.png") || strings.Contains(b, "/static/logo.svg") {
				t.Fatalf("%s%s muestra el logo de Open Connect", host, path)
			}
		}
	}
	if w := h.do("GET", "ayuda.test", "/brand/initials.svg", nil); w.Code != 200 || !strings.Contains(w.Body.String(), ">SA</text>") ||
		w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("iniciales: %d %s", w.Code, w.Body)
	}
	if w := h.do("GET", "ayuda.test", "/api/device/brand-icon", nil); w.Code != 200 || w.Header().Get("Content-Type") != "image/x-icon" {
		t.Fatalf("ícono: %d", w.Code)
	}
	if w := h.do("GET", "consola.test", "/api/device/brand-icon", nil); w.Code != 404 {
		t.Fatalf("ícono en la consola: %d", w.Code)
	}

	// Fondo y borrado.
	if w := h.putRaw("/api/brand/background", "image/png", testPNG(t, 50, 50), withCookie(admin), o); w.Code != 200 {
		t.Fatalf("fondo: %d", w.Code)
	}
	if !strings.Contains(h.do("GET", "ayuda.test", "/brand.css", nil).Body.String(), "/brand/background?v=") {
		t.Fatal("css sin el fondo")
	}
	if w := h.do("DELETE", "consola.test", "/api/brand/logo", nil, withCookie(admin), o); w.Code != 200 {
		t.Fatalf("borrar logo: %d", w.Code)
	}
	if w := h.do("GET", "ayuda.test", "/api/device/brand-icon", nil); w.Code != 404 {
		t.Fatalf("ícono tras borrar el logo: %d", w.Code)
	}
	// Quitar el crédito.
	set["hide_credit"] = true
	h.do("PUT", "consola.test", "/api/brand", set, withCookie(admin), o)
	if strings.Contains(h.do("GET", "ayuda.test", "/", nil).Body.String(), "con tecnología") {
		t.Fatal("el crédito sigue")
	}
}
