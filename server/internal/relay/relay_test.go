package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// ---------- dobles de prueba ----------

type fakeEvents struct {
	mu     sync.Mutex
	calls  []string
	files  []fileEv
	ended  chan string
	reject bool
}

func newFakeEvents() *fakeEvents { return &fakeEvents{ended: make(chan string, 8)} }

func (f *fakeEvents) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeEvents) list() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func (f *fakeEvents) AgentConnected(context.Context, string) error {
	f.add("agent_connected")
	if f.reject {
		return fmt.Errorf("rechazado")
	}
	return nil
}
func (f *fakeEvents) Consented(context.Context, string) error { f.add("consented"); return nil }
func (f *fakeEvents) ConsentDenied(context.Context, string)   { f.add("consent_denied") }
func (f *fakeEvents) Activated(context.Context, string) error { f.add("active"); return nil }
func (f *fakeEvents) ConsoleAttached(context.Context, string, int64, string) {
	f.add("console_attached")
}
func (f *fakeEvents) ConsoleDetached(context.Context, string, int64, string) {
	f.add("console_detached")
}
func (f *fakeEvents) FileEvent(_ context.Context, _ string, _ int64, _ string, typ string, meta map[string]any) {
	f.mu.Lock()
	f.files = append(f.files, fileEv{typ, meta})
	f.mu.Unlock()
}

type fileEv struct {
	typ  string
	meta map[string]any
}

func (f *fakeEvents) fileTypes() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.files {
		out = append(out, e.typ)
	}
	return strings.Join(out, ",")
}

func (f *fakeEvents) Ended(_ context.Context, _ string, reason, _ string) {
	f.add("ended:" + reason)
	f.ended <- reason
}

func (f *fakeEvents) waitEnded(t *testing.T) string {
	t.Helper()
	select {
	case r := <-f.ended:
		return r
	case <-time.After(3 * time.Second):
		t.Fatalf("la sesión no terminó; eventos: %s", f.list())
		return ""
	}
}

type env struct {
	t   *testing.T
	r   *Relay
	ev  *fakeEvents
	srv *httptest.Server
}

func testConfig() Config {
	return Config{PingInterval: time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 2 * time.Second,
		MaxVideoBytes: 1 << 20, MaxControlBytes: 4 << 10, ControlQueue: 64}
}

func newEnv(t *testing.T, cfg Config) *env {
	ev := newFakeEvents()
	r := New(cfg, ev, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	mux.HandleFunc("/agent", func(w http.ResponseWriter, req *http.Request) {
		c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		_ = r.ServeAgent(c, req.URL.Query().Get("sid"))
	})
	mux.HandleFunc("/console", func(w http.ResponseWriter, req *http.Request) {
		c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		_ = r.ServeConsole(c, req.URL.Query().Get("sid"), 1, "admin", "Técnico Uno")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { r.Shutdown(); srv.Close() })
	return &env{t: t, r: r, ev: ev, srv: srv}
}

func (e *env) dial(path, sid string) *websocket.Conn {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+path+"?sid="+sid, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	c.SetReadLimit(8 << 20)
	e.t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

type msg struct {
	typ  websocket.MessageType
	data []byte
}

func (m msg) json() map[string]any {
	var v map[string]any
	_ = json.Unmarshal(m.data, &v)
	return v
}

func read(t *testing.T, c *websocket.Conn) msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("leer: %v", err)
	}
	return msg{typ, data}
}

// readUntil lee hasta encontrar un mensaje de texto con type=want (y, si se da, state).
func readUntil(t *testing.T, c *websocket.Conn, want, state string) map[string]any {
	t.Helper()
	for i := 0; i < 50; i++ {
		m := read(t, c)
		if m.typ != websocket.MessageText {
			continue
		}
		v := m.json()
		if v["type"] == want && (state == "" || v["state"] == state) {
			return v
		}
	}
	t.Fatalf("no llegó %s/%s", want, state)
	return nil
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	b, _ := json.Marshal(v)
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// sendBin envía un cuadro de video (canal 0x01).
func sendBin(t *testing.T, c *websocket.Conn, b []byte) {
	t.Helper()
	sendRaw(t, c, append([]byte{ChanVideo}, b...))
}

func sendRaw(t *testing.T, c *websocket.Conn, b []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, b); err != nil {
		t.Fatal(err)
	}
}

func mouse(x, y float64) map[string]any {
	return map[string]any{"type": "input", "kind": "mousemove", "x": x, "y": y}
}

// connectAndConsent deja una sesión en estado active.
func (e *env) connectAndConsent(sid string) (agent, console *websocket.Conn) {
	t := e.t
	console = e.dial("/console", sid)
	readUntil(t, console, "state", StateWaiting)
	agent = e.dial("/agent", sid)
	readUntil(t, agent, "state", StateAgentConnected)
	readUntil(t, console, "state", StateAgentConnected)
	send(t, agent, map[string]any{"type": "consent", "granted": true})
	readUntil(t, console, "state", StateActive)
	readUntil(t, agent, "state", StateActive)
	return agent, console
}

// ---------- pruebas ----------

func TestConsentGate(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s1")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s1")
	readUntil(t, agent, "state", StateAgentConnected)
	readUntil(t, console, "state", StateAgentConnected)

	// Antes del consentimiento: video y entrada se descartan en el servidor.
	sendBin(t, agent, []byte("cuadro-antes"))
	send(t, agent, map[string]any{"type": "screen", "width": 1920, "height": 1080})
	send(t, console, mouse(0.1, 0.1))
	time.Sleep(100 * time.Millisecond)

	send(t, agent, map[string]any{"type": "consent", "granted": true})
	readUntil(t, console, "state", StateConsented)
	readUntil(t, console, "state", StateActive)
	readUntil(t, agent, "state", StateConsented)
	readUntil(t, agent, "state", StateActive)

	sendBin(t, agent, []byte("cuadro-despues"))
	m := read(t, console)
	if m.typ != websocket.MessageBinary || string(m.data) != "\x01cuadro-despues" {
		t.Fatalf("la consola recibió %q (tipo %v): el cuadro previo al consentimiento no se descartó", m.data, m.typ)
	}
	send(t, console, mouse(0.5, 0.25))
	in := readUntil(t, agent, "input", "")
	if in["x"] != 0.5 || in["y"] != 0.25 {
		t.Fatalf("el agente recibió %v: la entrada previa al consentimiento no se descartó", in)
	}
	if got := e.ev.list(); got != "console_attached,agent_connected,consented,active" {
		t.Fatal(got)
	}
}

// App de Android: los botones de navegación pasan; si el cliente aceptó «solo ver», el
// servidor descarta toda la entrada y se lo dice a la consola.
func TestAndroidNavAndViewOnly(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("nav")
	send(t, console, map[string]any{"type": "input", "kind": "nav", "code": "home"})
	if in := readUntil(t, agent, "input", ""); in["kind"] != "nav" || in["code"] != "home" {
		t.Fatalf("nav: %v", in)
	}

	e2 := newEnv(t, testConfig())
	console2 := e2.dial("/console", "vo")
	readUntil(t, console2, "state", StateWaiting)
	agent2 := e2.dial("/agent", "vo")
	readUntil(t, agent2, "state", StateAgentConnected)
	send(t, agent2, map[string]any{"type": "consent", "granted": true, "view_only": true})
	if v := readUntil(t, console2, "state", StateConsented); v["view_only"] != true {
		t.Fatalf("la consola no supo que es solo ver: %v", v)
	}
	readUntil(t, agent2, "state", StateActive)
	send(t, console2, mouse(0.5, 0.5))
	send(t, console2, map[string]any{"type": "input", "kind": "nav", "code": "back"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for {
		typ, data, err := agent2.Read(ctx)
		if err != nil {
			break // nada más llegó: bien
		}
		if typ == websocket.MessageText && strings.Contains(string(data), `"input"`) {
			t.Fatalf("con solo ver llegó entrada al equipo: %s", data)
		}
	}
}

func TestNavValidation(t *testing.T) {
	bad := []Input{{Kind: "nav", Code: "power"}, {Kind: "nav", Code: "back", Key: "x"}, {Kind: "nav"}}
	for _, in := range bad {
		if in.Validate() == nil {
			t.Fatalf("aceptó %+v", in)
		}
	}
	if (&Input{Kind: "nav", Code: "recents"}).Validate() != nil {
		t.Fatal("rechazó recents")
	}
}

func TestConsentDenied(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s")
	readUntil(t, agent, "state", StateAgentConnected)
	send(t, agent, map[string]any{"type": "consent", "granted": false})
	if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonConsentDenied {
		t.Fatal(v)
	}
	if r := e.ev.waitEnded(t); r != ReasonConsentDenied {
		t.Fatal(r)
	}
	if !strings.Contains(e.ev.list(), "consent_denied") {
		t.Fatal(e.ev.list())
	}
}

func TestEitherSideCanEnd(t *testing.T) {
	t.Run("operador", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		send(t, console, map[string]any{"type": "end"})
		if v := readUntil(t, agent, "ended", ""); v["reason"] != ReasonOperator {
			t.Fatal(v)
		}
		if r := e.ev.waitEnded(t); r != ReasonOperator {
			t.Fatal(r)
		}
	})
	t.Run("agente", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		send(t, agent, map[string]any{"type": "end", "reason": "user"})
		if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonAgentEnded {
			t.Fatal(v)
		}
		e.ev.waitEnded(t)
	})
	t.Run("agente se desconecta", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		_ = agent.Close(websocket.StatusNormalClosure, "")
		if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonAgentDisconnected {
			t.Fatal(v)
		}
		e.ev.waitEnded(t)
	})
	t.Run("API (End)", func(t *testing.T) {
		e := newEnv(t, testConfig())
		agent, console := e.connectAndConsent("s")
		if !e.r.End("s", ReasonOperator, "operator:admin") {
			t.Fatal("End devolvió false")
		}
		readUntil(t, agent, "ended", "")
		readUntil(t, console, "ended", "")
		if e.r.Live("s") || e.r.End("s", ReasonOperator, "x") {
			t.Fatal("el hub sigue vivo")
		}
	})
}

func TestAgentLearnsOperatorName(t *testing.T) {
	e := newEnv(t, testConfig())
	agent := e.dial("/agent", "s")
	if v := readUntil(t, agent, "state", StateAgentConnected); v["operator"] != nil {
		t.Fatalf("sin consola no debería haber nombre: %v", v)
	}
	_ = e.dial("/console", "s")
	v := readUntil(t, agent, "state", "")
	for v["console"] != true {
		v = readUntil(t, agent, "state", "")
	}
	if v["operator"] != "Técnico Uno" {
		t.Fatalf("el agente no recibió el nombre del técnico: %v", v)
	}
}

func TestConsoleReconnectKeepsSession(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	_ = console.Close(websocket.StatusNormalClosure, "")
	v := readUntil(t, agent, "state", "")
	for v["console"] != false {
		v = readUntil(t, agent, "state", "")
	}
	console2 := e.dial("/console", "s")
	if v := readUntil(t, console2, "state", ""); v["state"] != StateActive || v["agent"] != true {
		t.Fatal(v)
	}
	sendBin(t, agent, []byte("cuadro"))
	if m := read(t, console2); string(m.data) != "\x01cuadro" {
		t.Fatalf("%q", m.data)
	}
	select {
	case r := <-e.ev.ended:
		t.Fatalf("la sesión terminó: %s", r)
	default:
	}
}

func TestOnlyOnePeerPerSide(t *testing.T) {
	e := newEnv(t, testConfig())
	e.connectAndConsent("s")
	for _, path := range []string{"/agent", "/console"} {
		c := e.dial(path, "s")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _, err := c.Read(ctx)
		cancel()
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("%s: se esperaba rechazo, error %v", path, err)
		}
	}
}

func TestInvalidConsoleMessagesCloseConsoleOnly(t *testing.T) {
	cases := map[string]any{
		"x fuera de rango":  mouse(2, 0.5),
		"campo extra":       map[string]any{"type": "input", "kind": "mousemove", "x": 0.1, "y": 0.1, "evil": 1},
		"tipo desconocido":  map[string]any{"type": "exec", "cmd": "calc"},
		"botón inválido":    map[string]any{"type": "input", "kind": "mousedown", "x": 0.1, "y": 0.1, "button": 9},
		"code con símbolos": map[string]any{"type": "input", "kind": "keydown", "code": "Key<A>", "key": "a"},
		"demasiado grande":  map[string]any{"type": "input", "kind": "keydown", "code": "KeyA", "key": strings.Repeat("a", 5000)},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testConfig())
			agent, console := e.connectAndConsent("s")
			send(t, console, bad)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for {
				if _, _, err := console.Read(ctx); err != nil {
					break // la consola fue cerrada
				}
			}
			// El agente no recibe nada salvo el aviso de que la consola se fue.
			v := readUntil(t, agent, "state", "")
			if v["console"] != false {
				t.Fatal(v)
			}
			select {
			case r := <-e.ev.ended:
				t.Fatalf("la sesión terminó: %s", r)
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

func TestValidInputKinds(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	inputs := []map[string]any{
		{"type": "input", "kind": "mousedown", "x": 0, "y": 1, "button": 0},
		{"type": "input", "kind": "mouseup", "x": 0.3, "y": 0.3, "button": 2},
		{"type": "input", "kind": "wheel", "dy": -120},
		{"type": "input", "kind": "keydown", "code": "KeyA", "key": "á"},
		{"type": "input", "kind": "keyup", "code": "Enter", "key": "Enter"},
	}
	for _, in := range inputs {
		send(t, console, in)
		got := readUntil(t, agent, "input", "")
		if got["kind"] != in["kind"] {
			t.Fatalf("%v → %v", in, got)
		}
	}
}

func TestAgentProtocolErrorEndsSession(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	send(t, agent, map[string]any{"type": "shell", "cmd": "x"})
	if v := readUntil(t, console, "ended", ""); v["reason"] != ReasonProtocol {
		t.Fatal(v)
	}
	e.ev.waitEnded(t)
}

func TestOversizedVideoEndsSession(t *testing.T) {
	cfg := testConfig()
	cfg.MaxVideoBytes = 64 << 10
	e := newEnv(t, cfg)
	agent, console := e.connectAndConsent("s")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = agent.Write(ctx, websocket.MessageBinary, make([]byte, 65<<10))
	readUntil(t, console, "ended", "")
	e.ev.waitEnded(t)
}

func TestBackpressureLatestFrameWins(t *testing.T) {
	cfg := testConfig()
	// La consola no lee mientras el agente envía: con -race y carga, eso puede tardar
	// más que el timeout de escritura de prueba, y el servidor la cortaría por lenta.
	cfg.WriteTimeout = 30 * time.Second
	e := newEnv(t, cfg)
	agent, console := e.connectAndConsent("s")
	const n = 150
	frame := func(i int) []byte {
		b := bytes.Repeat([]byte{byte(i)}, 256<<10)
		copy(b, fmt.Sprintf("frame-%03d", i))
		return b
	}
	// La consola no lee mientras el agente envía todo.
	for i := 0; i < n; i++ {
		sendBin(t, agent, frame(i))
	}
	// Un mensaje de control después del video: no debe perderse.
	send(t, agent, map[string]any{"type": "screen", "width": 800, "height": 600})

	got, last, sawScreen := 0, "", false
	for !(sawScreen && last == "frame-149") {
		m := read(t, console)
		if m.typ == websocket.MessageBinary {
			got++
			last = string(m.data[1:10])
		} else if m.json()["type"] == "screen" {
			sawScreen = true
		}
	}
	if got >= n {
		t.Fatalf("no se descartó ningún cuadro (%d de %d)", got, n)
	}
	t.Logf("cuadros entregados: %d de %d", got, n)
}

func TestPingTimeoutEndsSession(t *testing.T) {
	cfg := testConfig()
	cfg.PingInterval = 50 * time.Millisecond
	cfg.ReadTimeout = 300 * time.Millisecond
	e := newEnv(t, cfg)
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	// Un agente que no lee nunca no responde los pings.
	_ = e.dial("/agent", "s")
	if r := e.ev.waitEnded(t); r != ReasonTimeout {
		t.Fatal(r)
	}
}

func TestPingKeepsIdleSessionAlive(t *testing.T) {
	cfg := testConfig()
	cfg.PingInterval = 50 * time.Millisecond
	cfg.ReadTimeout = 300 * time.Millisecond
	e := newEnv(t, cfg)
	agent, console := e.connectAndConsent("s")
	// Ambos lados leen (y por lo tanto responden pings) pero no envían nada.
	for _, c := range []*websocket.Conn{agent, console} {
		go func(c *websocket.Conn) {
			for {
				if _, _, err := c.Read(context.Background()); err != nil {
					return
				}
			}
		}(c)
	}
	select {
	case r := <-e.ev.ended:
		t.Fatalf("la sesión terminó estando viva: %s", r)
	case <-time.After(time.Second):
	}
}

func TestAgentRejectedByEvents(t *testing.T) {
	e := newEnv(t, testConfig())
	e.ev.reject = true
	agent := e.dial("/agent", "s")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := agent.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal(err)
	}
	if e.r.Live("s") {
		t.Fatal("quedó un hub colgado")
	}
}

func TestInputValidateTable(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	i := func(v int) *int { return &v }
	ok := []Input{
		{Kind: "mousemove", X: f(0), Y: f(1)},
		{Kind: "wheel", DX: f(10)},
		{Kind: "keydown", Code: "Digit1", Key: "1"},
	}
	bad := []Input{
		{Kind: "mousemove", X: f(-0.1), Y: f(0)},
		{Kind: "mousemove", X: f(0.5)},
		{Kind: "mousedown", X: f(0.5), Y: f(0.5)},
		{Kind: "mousedown", X: f(0.5), Y: f(0.5), Button: i(3)},
		{Kind: "wheel"},
		{Kind: "wheel", DY: f(1e9)},
		{Kind: "keydown", Code: "", Key: "a"},
		{Kind: "keydown", Code: "KeyA"},
		{Kind: "keyup", Code: strings.Repeat("A", 33), Key: "a"},
		{Kind: "drag"},
	}
	for _, in := range ok {
		if err := in.Validate(); err != nil {
			t.Errorf("%+v: %v", in, err)
		}
	}
	for _, in := range bad {
		if err := in.Validate(); err == nil {
			t.Errorf("%+v debía rechazarse", in)
		}
	}
}
