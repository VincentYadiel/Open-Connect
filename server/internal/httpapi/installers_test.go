package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soporte/server/internal/app"
	"soporte/server/internal/overlay"
)

func (u *unattended) company(name string) string {
	u.t.Helper()
	w := u.console("POST", "/api/companies", map[string]string{"name": name})
	if w.Code != 201 {
		u.t.Fatalf("empresa: %d %s", w.Code, w.Body)
	}
	return itoa(decode[map[string]any](u.t, w.Body.Bytes())["id"].(float64))
}

func (u *unattended) newInstaller(company string, days, maxUses int) (v app.InstallerView, token string) {
	u.t.Helper()
	w := u.console("POST", "/api/companies/"+company+"/installers", map[string]int{"days": days, "max_uses": maxUses})
	if w.Code != 201 {
		u.t.Fatalf("instalador: %d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		u.t.Fatal(err)
	}
	_, token, _ = strings.Cut(v.Link, "#")
	return v, token
}

// relogin vuelve a entrar (después de adelantar el reloj, la sesión venció).
func (u *unattended) relogin() {
	u.t.Helper()
	w := u.do("POST", "localhost", "/api/auth/login",
		map[string]string{"username": "admin", "password": "una contraseña larga", "totp": u.totp()}, withOrigin(testConsoleOrigin))
	if w.Code != 200 {
		u.t.Fatalf("login %d", w.Code)
	}
	u.cookie = w.Result().Cookies()[0].Value
}

type machine struct {
	id   string
	pub  string
	priv ed25519.PrivateKey
}

// install inscribe una máquina; prev: su instalación anterior (firma con su clave).
func (u *unattended) install(token, host string, prev *machine, forge bool) (*machine, *httptest.ResponseRecorder) {
	u.t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	m := &machine{pub: base64.RawURLEncoding.EncodeToString(pub), priv: priv}
	req := enrollReq{Token: token, PublicKey: m.pub, Hostname: host, Username: host + `\ana`, Version: "0.18.0"}
	if prev != nil {
		key := prev.priv
		if forge {
			key = priv
		}
		req.PrevDevice = prev.id
		req.PrevSig = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, app.ReinstallMessage(token, m.pub)))
	}
	w := u.do("POST", "127.0.0.1", "/api/device/enroll", req)
	if w.Code == 201 {
		m.id = decode[map[string]string](u.t, w.Body.Bytes())["device_id"]
	}
	return m, w
}

func (u *unattended) pcs() map[string]app.DeviceView {
	out := map[string]app.DeviceView{}
	for _, d := range u.devices() {
		out[d.ID] = d
	}
	return out
}

func (u *unattended) uses(company string) (n int) {
	list := decode[[]app.InstallerView](u.t, u.console("GET", "/api/companies/"+company+"/installers", nil).Body.Bytes())
	for _, i := range list {
		n += i.Uses
	}
	return n
}

// El mismo instalador agrega muchas PCs a la empresa; el nombre de Windows no alcanza
// para ocupar el lugar de otra: eso exige la clave de la instalación anterior.
func TestCompanyInstallerManyPCs(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	k := u.company("Óptica Sur")
	_, tok := u.newInstaller(k, 30, 0)

	a, w := u.install(tok, "CAJA", nil, false)
	if w.Code != 201 {
		t.Fatalf("a: %d %s", w.Code, w.Body)
	}
	b, _ := u.install(tok, "OFICINA", nil, false)
	// Otra máquina que dice llamarse CAJA: entra aparte y no desplaza a la de verdad.
	x, _ := u.install(tok, "caja", nil, false)
	// Y con una firma falsa, tampoco.
	y, w := u.install(tok, "CAJA", a, true)
	if w.Code != 201 {
		t.Fatalf("firma falsa: %d %s", w.Code, w.Body)
	}
	pcs := u.pcs()
	for id, want := range map[string]string{a.id: "CAJA", b.id: "OFICINA", x.id: "caja (2)", y.id: "CAJA (3)"} {
		d := pcs[id]
		if d.ClientName != want || d.RevokedAt != nil || d.ClientCompany == nil || *d.ClientCompany != "Óptica Sur" {
			t.Fatalf("%s: %+v", want, d.Device)
		}
	}
	if n := u.uses(k); n != 4 {
		t.Fatalf("usos: %d", n)
	}

	// Reinstalar en la misma máquina (con su clave): la misma PC, y no cuenta de nuevo.
	a2, w := u.install(tok, "CAJA", a, false)
	if w.Code != 201 {
		t.Fatalf("reinstalar: %d %s", w.Code, w.Body)
	}
	pcs = u.pcs()
	if pcs[a.id].RevokedAt == nil || pcs[a2.id].ClientID != pcs[a.id].ClientID || pcs[a2.id].ClientName != "CAJA" || u.uses(k) != 4 {
		t.Fatalf("reinstalar: %+v usos %d", pcs[a2.id].Device, u.uses(k))
	}
	// Una firma para otra clave nueva no sirve (no se puede repetir un pedido ajeno).
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	other := base64.RawURLEncoding.EncodeToString(pub)
	w = u.do("POST", "127.0.0.1", "/api/device/enroll", enrollReq{Token: tok, PublicKey: other, Hostname: "CAJA", Version: "0.18.0",
		PrevDevice: a2.id, PrevSig: base64.RawURLEncoding.EncodeToString(ed25519.Sign(a2.priv, app.ReinstallMessage(tok, a2.pub)))})
	if w.Code != 201 || u.pcs()[a2.id].RevokedAt != nil {
		t.Fatalf("firma repetida: %d, la PC quedó revocada", w.Code)
	}

	// PC revocada: su nombre queda libre y se retoma esa PC.
	if w := u.console("POST", "/api/devices/"+b.id+"/revoke", nil); w.Code >= 300 {
		t.Fatalf("revocar: %d", w.Code)
	}
	b2, _ := u.install(tok, "OFICINA", nil, false)
	if pcs = u.pcs(); pcs[b2.id].ClientID != pcs[b.id].ClientID {
		t.Fatalf("retomar: %+v", pcs[b2.id].Device)
	}

	// Con el instalador de otra empresa, la máquina pasa a esa empresa.
	k2 := u.company("Beta")
	_, tok2 := u.newInstaller(k2, 1, 0)
	b3, _ := u.install(tok2, "OFICINA", b2, false)
	if pcs = u.pcs(); *pcs[b3.id].ClientCompany != "Beta" || pcs[b2.id].RevokedAt == nil {
		t.Fatalf("otra empresa: %+v", pcs[b3.id].Device)
	}

	// La auditoría dice con qué instalador entró.
	evs, _ := u.svc.Store.ListAudit(u.ctx, "", 200)
	n := 0
	for _, e := range evs {
		if e.Type == "device_enrolled" && e.Meta["installer_id"] != nil {
			n++
		}
		if raw, _ := json.Marshal(e.Meta); strings.Contains(string(raw), tok) {
			t.Fatal("la auditoría guarda el token")
		}
	}
	if n != 8 {
		t.Fatalf("altas con instalador en la auditoría: %d", n)
	}
}

func TestCompanyInstallerLimits(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	k := u.company("Acme")
	for _, bad := range []map[string]int{{"days": -1}, {"days": 4000}, {"max_uses": -1}, {"max_uses": 20000}} {
		if w := u.console("POST", "/api/companies/"+k+"/installers", bad); w.Code != 400 {
			t.Fatalf("%v: %d", bad, w.Code)
		}
	}
	if w := u.console("POST", "/api/companies/999/installers", map[string]int{"days": 1}); w.Code != 404 {
		t.Fatalf("sin empresa: %d", w.Code)
	}

	// Límite de PCs: la segunda no entra; reinstalar la primera, sí.
	v, tok := u.newInstaller(k, 7, 1)
	a, _ := u.install(tok, "PC1", nil, false)
	if _, w := u.install(tok, "PC2", nil, false); w.Code != 401 {
		t.Fatalf("pasó el límite: %d", w.Code)
	}
	a2, w := u.install(tok, "PC1", a, false)
	if w.Code != 201 {
		t.Fatalf("reinstalar con el límite lleno: %d", w.Code)
	}
	file := "/api/installers/" + fmt.Sprint(v.ID) + "/file"
	if w := u.console("GET", file, nil); w.Code != 409 {
		t.Fatalf("bajar uno lleno: %d", w.Code)
	}

	// Vencido: no inscribe, ni deja revocada la instalación que ya estaba. Muchos
	// intentos no bloquean la IP de la oficina.
	_, tok = u.newInstaller(k, 1, 0)
	u.clk.Advance(25 * time.Hour)
	u.relogin()
	for range 30 {
		if _, w := u.install(tok, "PC1", a2, false); w.Code != 401 {
			t.Fatalf("vencido: %d", w.Code)
		}
	}
	if u.pcs()[a2.id].RevokedAt != nil {
		t.Fatal("un instalador vencido revocó la PC")
	}

	// Sin vencimiento, anulado: deja de servir; la PC sigue.
	v, tok = u.newInstaller(k, 0, 0)
	if v.ExpiresAt != nil || !v.Open {
		t.Fatalf("%+v", v)
	}
	c, w := u.install(tok, "PC3", nil, false)
	if w.Code != 201 {
		t.Fatalf("sin vencimiento: %d %s", w.Code, w.Body)
	}
	if w := u.console("DELETE", "/api/installers/"+fmt.Sprint(v.ID), nil); w.Code != 204 {
		t.Fatalf("anular: %d", w.Code)
	}
	if w := u.console("DELETE", "/api/installers/"+fmt.Sprint(v.ID), nil); w.Code != 404 {
		t.Fatalf("anular dos veces: %d", w.Code)
	}
	if _, w := u.install(tok, "PC4", nil, false); w.Code != 401 || u.pcs()[c.id].RevokedAt != nil {
		t.Fatalf("anulado: %d", w.Code)
	}

	// Al renombrar la empresa el instalador la sigue; al borrarla, se va con ella.
	k2 := u.company("Vacía")
	_, tok = u.newInstaller(k2, 1, 0)
	if w := u.console("PUT", "/api/companies/"+k2, map[string]string{"name": "Nueva"}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if list := u.console("GET", "/api/companies/"+k2+"/installers", nil); !strings.Contains(list.Body.String(), `"company":"Nueva"`) {
		t.Fatalf("renombrada: %s", list.Body)
	}
	if w := u.console("DELETE", "/api/companies/"+k2, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if _, w := u.install(tok, "PC5", nil, false); w.Code != 401 {
		t.Fatalf("empresa borrada: %d", w.Code)
	}
}

func TestPublicInstaller(t *testing.T) {
	u := newUnattended(t)
	u.withAgentExe()
	k := u.company("Acme")
	v, tok := u.newInstaller(k, 7, 0)
	post := func(token, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/public/installer", strings.NewReader(url.Values{"token": {token}}.Encode()))
		r.Host = "127.0.0.1"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		u.h.ServeHTTP(w, r)
		return w
	}
	origin := u.cfg.PublicOrigin()
	for _, o := range []string{"", origin} {
		w := post(tok, o)
		p, err := overlay.Parse(w.Body.Bytes())
		if w.Code != 200 || err != nil || p.Enroll != tok || p.Ticket != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%q: %d %+v %v", o, w.Code, p, err)
		}
	}
	bad := strings.Repeat("A", 43)
	if w := post(bad, origin); w.Code != 303 || w.Header().Get("Location") != "/instalar?e=installer" {
		t.Fatalf("página, inválido: %d %s", w.Code, w.Header().Get("Location"))
	}
	// El comando de PowerShell necesita el código de error, no una página.
	if w := post(bad, ""); w.Code != 404 {
		t.Fatalf("comando, inválido: %d", w.Code)
	}
	if w := post(tok, "https://otro.example"); w.Code == 200 {
		t.Fatal("aceptó otro origen")
	}
	w := u.do("GET", "127.0.0.1", "/instalar?e=installer", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Este instalador venció") || strings.Contains(w.Body.String(), "Acme") {
		t.Fatalf("página: %d", w.Code)
	}
	if !strings.Contains(v.Command, "'"+tok+"'") || !strings.HasPrefix(v.Link, origin+"/instalar#") {
		t.Fatal("enlace o comando")
	}
	// Desde la consola, con sesión.
	file := "/api/installers/" + fmt.Sprint(v.ID) + "/file"
	if w := u.do("GET", "localhost", file, nil); w.Code != 401 {
		t.Fatalf("sin sesión: %d", w.Code)
	}
	if p, err := overlay.Parse(u.console("GET", file, nil).Body.Bytes()); err != nil || p.Enroll != tok {
		t.Fatalf("consola: %+v %v", p, err)
	}
}

// Con el agente Rust de verdad: dos máquinas con el mismo archivo, reinstalar una, y un
// instalador anulado que no rompe la instalación que ya estaba.
func TestRustAgentCompanyInstaller(t *testing.T) {
	bin := os.Getenv("HQ_AGENT_BIN")
	if bin == "" {
		if os.Getenv("REQUIRE_AGENT") == "1" {
			t.Fatal("falta HQ_AGENT_BIN")
		}
		t.Skip("define HQ_AGENT_BIN")
	}
	u := newUnattended(t)
	u.withAgentExe()
	k := u.company("Acme")
	v, tok := u.newInstaller(k, 7, 0)
	exe, err := os.ReadFile(u.cfg.AgentExePath)
	if err != nil {
		t.Fatal(err)
	}
	ov, err := overlay.Build(overlay.Payload{Server: "http://127.0.0.1:" + u.port, Enroll: tok})
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	file := filepath.Join(work, "instalador.exe")
	if err := os.WriteFile(file, append(exe, ov...), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(data string, args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, bin, append(args, file)...)
		c.Env = append(os.Environ(), "HQ_DATA_DIR="+filepath.Join(work, data), "HOME="+work)
		out, _ := c.CombinedOutput()
		return c.ProcessState.ExitCode(), string(out)
	}
	device := func(data string) string {
		b, err := os.ReadFile(filepath.Join(work, data, "device.json"))
		if err != nil {
			t.Fatal(err)
		}
		return decode[map[string]any](t, b)["device_id"].(string)
	}
	for _, m := range []string{"m1", "m2"} {
		if code, out := run(m, "--install"); code != 0 {
			t.Fatalf("%s: %d\n%s", m, code, out)
		}
	}
	d1, d2 := device("m1"), device("m2")
	if code, out := run("m1"); code != 0 {
		t.Fatalf("reinstalar: %d\n%s", code, out)
	}
	pcs, d1b := u.pcs(), device("m1")
	if len(pcs) != 3 || pcs[d1].RevokedAt == nil || pcs[d1b].ClientID != pcs[d1].ClientID || pcs[d2].ClientID == pcs[d1].ClientID || pcs[d2].RevokedAt != nil {
		t.Fatalf("PCs: %+v", pcs)
	}
	if w := u.console("DELETE", "/api/installers/"+fmt.Sprint(v.ID), nil); w.Code != http.StatusNoContent {
		t.Fatal(w.Code)
	}
	if code, out := run("m1", "--install"); code != 4 || device("m1") != d1b {
		t.Fatalf("anulado: %d, equipo %s\n%s", code, device("m1"), out)
	}
	if code, out := run("m1"); code == 0 || !strings.Contains(out, "aviso: Este instalador") {
		t.Fatalf("anulado, con aviso: %d\n%s", code, out)
	}
}
