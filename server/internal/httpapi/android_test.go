package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"soporte/server/internal/apk"
)

const androidUA = "Mozilla/5.0 (Linux; Android 14; Pixel 7) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36"

func withUA(ua string) reqOpt { return func(r *http.Request) { r.Header.Set("User-Agent", ua) } }

func (h *harness) redeemAndroidForm(code string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("platform=android&code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("User-Agent", androidUA)
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

var intentRe = regexp.MustCompile(`href="(intent://connect#Intent;[^"]+)"`)

func TestAndroidFlow(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()
	ck := h.login()
	newCode := func() (string, string) {
		w := h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), withOrigin("https://consola.test"))
		var cs createdSession
		_ = json.Unmarshal(w.Body.Bytes(), &cs)
		return cs.ID, cs.Code
	}

	// La ayuda en un teléfono: la página de Android (sin .exe); ?p=pc da la de Windows.
	w := h.do("GET", "ayuda.test", "/", nil, withUA(androidUA))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `name="platform" value="android"`) {
		t.Fatalf("página para Android: %d", w.Code)
	}
	if w := h.do("GET", "ayuda.test", "/?p=pc", nil, withUA(androidUA)); strings.Contains(w.Body.String(), `value="android"`) {
		t.Fatal("?p=pc mostró la página de Android")
	}
	if w := h.do("GET", "ayuda.test", "/", nil); strings.Contains(w.Body.String(), `value="android"`) {
		t.Fatal("una PC recibió la página de Android")
	}

	// Código inválido: la misma página con el aviso.
	if w := h.redeemAndroidForm("000000"); w.Code != 200 || !strings.Contains(w.Body.String(), "no es válido") {
		t.Fatalf("código inválido: %d %s", w.Code, w.Body)
	}

	// Canje: página con el botón que abre la app (servidor, ticket y marca en el enlace).
	id, code := newCode()
	w = h.redeemAndroidForm(code)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("canje Android: %d %s", w.Code, w.Header())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("la página con el ticket se puede cachear")
	}
	m := intentRe.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("sin enlace a la app: %s", w.Body)
	}
	link := strings.ReplaceAll(m[1], "&amp;", "&")
	for _, want := range []string{"scheme=openconnect;", "package=net.openconnect.soporte;",
		"S.server=https%3A%2F%2Fayuda.test;", "S.browser_fallback_url=https%3A%2F%2Fayuda.test%2Fandroid%2Fapp.apk;", ";end"} {
		if !strings.Contains(link, want) {
			t.Fatalf("al enlace le falta %q: %s", want, link)
		}
	}
	tm := regexp.MustCompile(`S\.ticket=([^;]+);`).FindStringSubmatch(link)
	if tm == nil {
		t.Fatal("sin ticket")
	}
	ticket, _ := url.PathUnescape(tm[1])

	// La app se identifica como Android: la sesión queda marcada.
	w = h.do("POST", "ayuda.test", "/api/agent/handshake", map[string]string{"ticket": ticket, "hostname": "Pixel-7",
		"username": "android", "platform": "android"})
	if w.Code != 200 {
		t.Fatalf("handshake: %d %s", w.Code, w.Body)
	}
	w = h.do("GET", "consola.test", "/api/sessions/"+id, nil, withCookie(ck))
	var ss struct {
		Platform      string `json:"platform"`
		AgentHostname string `json:"agent_hostname"`
	}
	if json.Unmarshal(w.Body.Bytes(), &ss) != nil || ss.Platform != "android" || ss.AgentHostname != "Pixel-7" {
		t.Fatalf("sesión: %s", w.Body)
	}
	if w := h.do("POST", "ayuda.test", "/api/agent/handshake", map[string]string{"ticket": "x", "hostname": "a",
		"username": "b", "platform": "ios"}); w.Code != 400 {
		t.Fatalf("plataforma desconocida: %d", w.Code)
	}

	// Por JSON (la app con el código adentro): servidor y ticket.
	_, code2 := newCode()
	w = h.do("POST", "ayuda.test", "/api/public/redeem", map[string]string{"code": code2, "platform": "android"})
	var out struct{ Server, Ticket string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Server != "https://ayuda.test" || len(out.Ticket) != 43 {
		t.Fatalf("canje JSON: %d %s", w.Code, w.Body)
	}

	// El APK: 404 hasta que se publica; después, con el tipo de Android.
	if w := h.do("GET", "ayuda.test", "/android/app.apk", nil); w.Code != 404 {
		t.Fatalf("sin APK: %d", w.Code)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(h.cfg.AgentExePath), "OpenConnect.apk"), apk.MinimalAPK(), 0o644); err != nil {
		t.Fatal(err)
	}
	w = h.do("GET", "ayuda.test", "/android/app.apk", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/vnd.android.package-archive" ||
		!strings.Contains(w.Header().Get("Content-Disposition"), ".apk") {
		t.Fatalf("APK: %d %v", w.Code, w.Header())
	}
	// Con la marca del servidor y firmado (bloque v2 antes del directorio central).
	first := w.Body.Bytes()
	if !bytes.Contains(first, []byte("APK Sig Block 42")) {
		t.Fatal("el APK no está firmado")
	}
	zr, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "META-INF/CERT.SF" {
			t.Fatal("quedó la firma vieja")
		}
	}
	// La misma clave la segunda vez (Android solo actualiza con la misma firma).
	w2 := h.do("GET", "ayuda.test", "/android/app.apk", nil)
	if !bytes.Equal(w2.Body.Bytes(), first) {
		t.Fatal("la app cambió sin que cambiara nada")
	}
}

func TestAndroidIntentEscapes(t *testing.T) {
	got := androidIntent("https://a.b", "tk_-1", "Soporte Ñ;x")
	if !strings.Contains(got, "S.brand=Soporte%20%C3%91%3Bx;") || strings.Count(got, ";end") != 1 {
		t.Fatal(got)
	}
}
