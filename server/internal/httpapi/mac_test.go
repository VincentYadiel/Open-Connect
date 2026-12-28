package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"soporte/server/internal/macapp"
	"soporte/server/internal/overlay"
)

const macUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15"

func (h *harness) redeemMacForm(code string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/public/redeem", strings.NewReader("platform=macos&code="+code))
	r.Host = "ayuda.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("User-Agent", macUA)
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

func TestMacFlow(t *testing.T) {
	h := newHarness(t)
	h.withAgentExe()

	// La ayuda en una Mac: su página, y enlaces entre las tres.
	w := h.do("GET", "ayuda.test", "/", nil, withUA(macUA))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `name="platform" value="macos"`) {
		t.Fatalf("página para Mac: %d %s", w.Code, w.Body)
	}
	for _, link := range []string{"/?p=pc", "/?p=android"} {
		if !strings.Contains(w.Body.String(), link) {
			t.Fatalf("sin enlace a %s", link)
		}
	}
	if w := h.do("GET", "ayuda.test", "/?p=pc", nil, withUA(macUA)); strings.Contains(w.Body.String(), `value="macos"`) ||
		!strings.Contains(w.Body.String(), "/?p=mac") {
		t.Fatal("?p=pc mostró la página de Mac o no ofrece volver")
	}
	if w := h.do("GET", "ayuda.test", "/?p=mac", nil); !strings.Contains(w.Body.String(), `value="macos"`) {
		t.Fatal("?p=mac no mostró la página de Mac")
	}

	// Sin la app en el servidor: aviso, y el código no se gasta.
	ck := h.login()
	var cs createdSession
	_ = json.Unmarshal(h.do("POST", "consola.test", "/api/sessions", nil, withCookie(ck), withOrigin("https://consola.test")).Body.Bytes(), &cs)
	id, code := cs.ID, cs.Code
	if w := h.redeemMacForm(code); w.Code != 303 || w.Header().Get("Location") != "/?p=mac&e=unavailable" {
		t.Fatalf("sin app: %d %v", w.Code, w.Header())
	}
	var src bytes.Buffer
	zw := zip.NewWriter(&src)
	fh := &zip.FileHeader{Name: "Open Connect.app/Contents/MacOS/OpenConnect", Method: zip.Deflate}
	fh.SetMode(0o755)
	f, _ := zw.CreateHeader(fh)
	_, _ = f.Write([]byte("programa"))
	_ = zw.Close()
	if err := os.WriteFile(filepath.Join(filepath.Dir(h.cfg.AgentExePath), "OpenConnect-mac.zip"), src.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := h.redeemMacForm("000000"); w.Header().Get("Location") != "/?p=mac&e=invalid" {
		t.Fatalf("código inválido: %d %v", w.Code, w.Header())
	}

	w = h.redeemMacForm(code)
	if w.Code != 200 || w.Header().Get("Content-Disposition") != `attachment; filename="OpenConnect-Mac.zip"` ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("canje: %d %v", w.Code, w.Header())
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	in, err := zr.Open("Open Connect.app/" + macapp.DataPath)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(in)
	p, err := overlay.Parse(data)
	if err != nil || p.Server != "https://ayuda.test" || p.Ticket == "" || p.Enroll != "" {
		t.Fatalf("datos: %+v %v", p, err)
	}

	// La app se identifica como Mac y la sesión queda marcada.
	w = h.do("POST", "ayuda.test", "/api/agent/handshake", map[string]string{"ticket": p.Ticket, "hostname": "iMac-de-Ana",
		"username": "ana", "platform": "macos"})
	if w.Code != 200 {
		t.Fatalf("handshake: %d %s", w.Code, w.Body)
	}
	w = h.do("GET", "consola.test", "/api/sessions/"+id, nil, withCookie(ck))
	var ss struct{ Platform string }
	if json.Unmarshal(w.Body.Bytes(), &ss) != nil || ss.Platform != "macos" {
		t.Fatalf("sesión: %s", w.Body)
	}
}
