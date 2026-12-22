// Package terminal une la consola del técnico con una terminal (PowerShell o CMD) que
// abre el servicio del equipo. Todo en memoria: el servidor no guarda la salida, solo
// avisa cada comando (para la auditoría) y el cierre.
//
//	consola  ── GET /ws/terminal/{id} (cookie + Origin) ──┐
//	                                                       ├─ Hub (este paquete)
//	equipo   ── GET /ws/device/terminal (Bearer, 1 uso) ───┘
//
// Consola → servidor → equipo: {"type":"input","data"} (una línea o un bloque) y
// {"type":"interrupt"} (corta lo que corre: el equipo reinicia la terminal).
// Equipo → servidor → consola: {"type":"output","data"}, {"type":"prompt","cwd"} (terminó
// el comando), {"type":"exit","code"} y {"type":"error","message"}.
// Servidor → consola: {"type":"ready","shell","hostname"} cuando el equipo se conecta y
// {"type":"closed","reason"} antes de cerrar.
package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// Motivos de cierre (van a la auditoría y a la consola).
const (
	ReasonConsole       = "console_closed"
	ReasonAgent         = "agent_closed"
	ReasonExit          = "exit"
	ReasonTimeout       = "timeout"
	ReasonIdle          = "idle"
	ReasonDeviceOffline = "device_offline"
	ReasonProtocol      = "protocol_error"
	ReasonAgentError    = "agent_error"
	ReasonShutdown      = "server_shutdown"
)

// Errores.
var (
	ErrNotFound = errors.New("la terminal no existe o ya se cerró")
	ErrTooMany  = errors.New("demasiadas terminales abiertas en el equipo")
	ErrInUse    = errors.New("la terminal ya está abierta en otra ventana")
	ErrNotOwner = errors.New("la terminal es de otro técnico")
)

// Info describe una terminal.
type Info struct {
	ID         string
	DeviceID   string
	Hostname   string
	Shell      string // powershell | cmd
	OperatorID int64
	Operator   string // usuario del técnico (para la auditoría)
	Opened     time.Time
}

// Events recibe lo que pasa en las terminales (auditoría).
type Events interface {
	// Command: el técnico mandó un comando (no vacío) a la terminal.
	Command(t Info, command string)
	// Closed: la terminal se cerró; commands es cuántos se mandaron.
	Closed(t Info, commands int, reason string)
}

// Config son los tiempos y límites.
type Config struct {
	AttachTimeout time.Duration // para que se conecten la consola y el equipo
	IdleTimeout   time.Duration // sin comandos ni salida
	WriteTimeout  time.Duration
	MaxPerDevice  int
	MaxInput      int   // bytes de un comando
	MaxMessage    int64 // bytes de un mensaje del equipo (salida)
	MaxCommandLog int   // bytes del comando que se guardan en la auditoría
}

// DefaultConfig devuelve valores razonables.
func DefaultConfig() Config {
	return Config{AttachTimeout: 60 * time.Second, IdleTimeout: 30 * time.Minute, WriteTimeout: 15 * time.Second,
		MaxPerDevice: 4, MaxInput: 16 << 10, MaxMessage: 256 << 10, MaxCommandLog: 4 << 10}
}

// Hub guarda las terminales abiertas.
type Hub struct {
	cfg Config
	ev  Events
	log *slog.Logger
	now func() time.Time

	mu    sync.Mutex
	terms map[string]*term
}

type term struct {
	Info
	token [32]byte // SHA-256 del token del equipo

	mu        sync.Mutex
	tokenUsed bool
	console   *websocket.Conn
	agent     *websocket.Conn
	commands  int
	last      time.Time
	ready     bool // ya se avisó a la consola que el equipo está conectado

	toConsole chan []byte
	toAgent   chan []byte
	done      chan struct{}
	once      sync.Once
	// consoleOut se cierra cuando el escritor de la consola terminó de vaciar su cola.
	consoleOut chan struct{}
}

// New crea el hub.
func New(cfg Config, ev Events, log *slog.Logger) *Hub {
	return &Hub{cfg: cfg, ev: ev, log: log, now: time.Now, terms: map[string]*term{}}
}

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// Open registra una terminal nueva y devuelve su id y el token (un solo uso) con el
// que se conecta el equipo. Si nadie se conecta en AttachTimeout, se cierra sola.
func (h *Hub) Open(info Info) (string, string, error) {
	id, err := randomID()
	if err != nil {
		return "", "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	info.ID = id
	info.Opened = h.now()
	t := &term{Info: info, token: sha256.Sum256([]byte(tok)), last: info.Opened,
		toConsole: make(chan []byte, 256), toAgent: make(chan []byte, 64), done: make(chan struct{}),
		consoleOut: make(chan struct{})}
	h.mu.Lock()
	n := 0
	for _, o := range h.terms {
		if o.DeviceID == info.DeviceID {
			n++
		}
	}
	if n >= h.cfg.MaxPerDevice {
		h.mu.Unlock()
		return "", "", ErrTooMany
	}
	h.terms[id] = t
	h.mu.Unlock()
	go h.watch(t)
	return id, tok, nil
}

// Get devuelve la información de una terminal abierta.
func (h *Hub) Get(id string) (Info, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.terms[id]
	if t == nil {
		return Info{}, false
	}
	return t.Info, true
}

// Close cierra una terminal (si existe).
func (h *Hub) Close(id, reason string) {
	h.mu.Lock()
	t := h.terms[id]
	h.mu.Unlock()
	if t != nil {
		h.close(t, reason)
	}
}

// CloseDevice cierra todas las terminales de un equipo (se desconectó o se revocó).
func (h *Hub) CloseDevice(deviceID, reason string) {
	h.mu.Lock()
	var list []*term
	for _, t := range h.terms {
		if t.DeviceID == deviceID {
			list = append(list, t)
		}
	}
	h.mu.Unlock()
	for _, t := range list {
		h.close(t, reason)
	}
}

// Shutdown cierra todas.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	var list []*term
	for _, t := range h.terms {
		list = append(list, t)
	}
	h.mu.Unlock()
	for _, t := range list {
		h.close(t, ReasonShutdown)
	}
}

func (h *Hub) close(t *term, reason string) {
	t.once.Do(func() {
		h.mu.Lock()
		delete(h.terms, t.ID)
		h.mu.Unlock()
		t.mu.Lock()
		console, agent, commands := t.console, t.agent, t.commands
		t.mu.Unlock()
		// El aviso va por la misma cola que la salida, así llega después de lo último.
		b, _ := json.Marshal(map[string]string{"type": "closed", "reason": reason})
		select {
		case t.toConsole <- b:
		default:
		}
		close(t.done)
		if h.ev != nil {
			h.ev.Closed(t.Info, commands, reason)
		}
		// El cierre ordenado espera la respuesta del otro lado: en segundo plano.
		go func() {
			if agent != nil {
				_ = agent.Close(websocket.StatusNormalClosure, reason)
			}
			if console != nil {
				// El escritor vacía la cola (con el aviso al final) antes de cortar.
				select {
				case <-t.consoleOut:
				case <-time.After(3 * time.Second):
				}
				_ = console.Close(websocket.StatusNormalClosure, reason)
			}
		}()
	})
}

// watch cierra la terminal si no se conectan los dos a tiempo o si queda inactiva.
func (h *Hub) watch(t *term) {
	attach := time.NewTimer(h.cfg.AttachTimeout)
	defer attach.Stop()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-attach.C:
			t.mu.Lock()
			ok := t.console != nil && t.agent != nil
			t.mu.Unlock()
			if !ok {
				h.close(t, ReasonTimeout)
				return
			}
		case <-tick.C:
			t.mu.Lock()
			idle := h.now().Sub(t.last) > h.cfg.IdleTimeout
			t.mu.Unlock()
			if idle {
				h.close(t, ReasonIdle)
				return
			}
		}
	}
}

func (t *term) touch(now time.Time) {
	t.mu.Lock()
	t.last = now
	t.mu.Unlock()
}

func strictUnmarshal(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("datos sobrantes")
	}
	return nil
}

// writer manda a ws lo que llega por ch, en orden. Al cerrarse la terminal vacía lo
// que quedó en la cola y cierra finished (si no es nil).
func (h *Hub) writer(t *term, ws *websocket.Conn, ch chan []byte, finished chan struct{}) {
	if finished != nil {
		defer close(finished)
	}
	write := func(b []byte) bool {
		ctx, cancel := context.WithTimeout(context.Background(), h.cfg.WriteTimeout)
		defer cancel()
		return ws.Write(ctx, websocket.MessageText, b) == nil
	}
	for {
		select {
		case b := <-ch:
			if !write(b) {
				return
			}
		case <-t.done:
			for {
				select {
				case b := <-ch:
					if !write(b) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

// send encola un mensaje (espera si la cola está llena: así un equipo que manda mucha
// salida va al ritmo de la consola).
func send(t *term, ch chan []byte, v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	select {
	case ch <- b:
		return true
	case <-t.done:
		return false
	}
}

type consoleMsg struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
}

// ServeConsole atiende el WebSocket de la consola de la terminal id (ya aceptado).
// Solo el técnico que la abrió, y una sola ventana.
func (h *Hub) ServeConsole(ws *websocket.Conn, id string, operatorID int64) error {
	h.mu.Lock()
	t := h.terms[id]
	h.mu.Unlock()
	if t == nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "no existe")
		return ErrNotFound
	}
	if t.OperatorID != operatorID {
		_ = ws.Close(websocket.StatusPolicyViolation, "de otro técnico")
		return ErrNotOwner
	}
	t.mu.Lock()
	if t.console != nil {
		t.mu.Unlock()
		_ = ws.Close(websocket.StatusPolicyViolation, "ya abierta")
		return ErrInUse
	}
	t.console = ws
	t.mu.Unlock()
	ws.SetReadLimit(int64(h.cfg.MaxInput) + 1024)
	go h.writer(t, ws, t.toConsole, t.consoleOut)
	h.readyIfBoth(t)
	reason := ReasonConsole
	for {
		typ, b, err := ws.Read(context.Background())
		if err != nil {
			break
		}
		var m consoleMsg
		if typ != websocket.MessageText || strictUnmarshal(b, &m) != nil {
			reason = ReasonProtocol
			break
		}
		if m.Type == "interrupt" && m.Data == "" {
			send(t, t.toAgent, map[string]string{"type": "interrupt"})
			continue
		}
		if m.Type != "input" || len(m.Data) > h.cfg.MaxInput || !utf8.ValidString(m.Data) {
			reason = ReasonProtocol
			break
		}
		t.touch(h.now())
		if cmd := strings.TrimSpace(m.Data); cmd != "" {
			t.mu.Lock()
			t.commands++
			t.mu.Unlock()
			if h.ev != nil {
				h.ev.Command(t.Info, clip(cmd, h.cfg.MaxCommandLog))
			}
		}
		if !send(t, t.toAgent, map[string]string{"type": "input", "data": m.Data}) {
			break
		}
	}
	h.close(t, reason)
	return nil
}

// clip corta a n bytes sin partir un carácter.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

type agentMsg struct {
	Type    string `json:"type"`
	Data    string `json:"data,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Code    *int   `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// TokenFor busca la terminal del token del equipo y lo gasta (un solo uso). Se llama
// antes de aceptar el WebSocket.
func (h *Hub) TokenFor(token string) (string, bool) {
	sum := sha256.Sum256([]byte(token))
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, t := range h.terms {
		if subtle.ConstantTimeCompare(sum[:], t.token[:]) == 1 {
			t.mu.Lock()
			used := t.tokenUsed
			t.tokenUsed = true
			t.mu.Unlock()
			if used {
				return "", false
			}
			return id, true
		}
	}
	return "", false
}

// ServeAgent atiende el WebSocket del equipo para la terminal id (token ya gastado).
func (h *Hub) ServeAgent(ws *websocket.Conn, id string) error {
	h.mu.Lock()
	t := h.terms[id]
	h.mu.Unlock()
	if t == nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "no existe")
		return ErrNotFound
	}
	t.mu.Lock()
	if t.agent != nil {
		t.mu.Unlock()
		_ = ws.Close(websocket.StatusPolicyViolation, "ya conectado")
		return ErrInUse
	}
	t.agent = ws
	t.mu.Unlock()
	ws.SetReadLimit(h.cfg.MaxMessage)
	go h.writer(t, ws, t.toAgent, nil)
	h.readyIfBoth(t)
	reason := ReasonAgent
	for {
		typ, b, err := ws.Read(context.Background())
		if err != nil {
			break
		}
		var m agentMsg
		if typ != websocket.MessageText || strictUnmarshal(b, &m) != nil || !utf8.ValidString(m.Data) {
			reason = ReasonProtocol
			break
		}
		t.touch(h.now())
		var out any
		switch {
		case m.Type == "output" && m.Data != "" && m.Cwd == "" && m.Code == nil && m.Message == "":
			out = map[string]string{"type": "output", "data": m.Data}
		case m.Type == "prompt" && len(m.Cwd) <= 1024 && utf8.ValidString(m.Cwd) && m.Data == "" && m.Code == nil:
			out = map[string]string{"type": "prompt", "cwd": strings.Map(noControl, m.Cwd)}
		case m.Type == "exit" && m.Code != nil && m.Data == "":
			send(t, t.toConsole, map[string]any{"type": "exit", "code": *m.Code})
			reason = ReasonExit
		case m.Type == "error" && len(m.Message) <= 500 && utf8.ValidString(m.Message) && m.Data == "":
			send(t, t.toConsole, map[string]string{"type": "error", "message": strings.Map(noControl, m.Message)})
			reason = ReasonAgentError
		default:
			reason = ReasonProtocol
		}
		if out == nil {
			break
		}
		if !send(t, t.toConsole, out) {
			break
		}
	}
	h.close(t, reason)
	return nil
}

// readyIfBoth avisa a la consola, una sola vez, cuando ya están los dos lados.
func (h *Hub) readyIfBoth(t *term) {
	t.mu.Lock()
	ok := t.console != nil && t.agent != nil && !t.ready
	if ok {
		t.ready = true
	}
	t.mu.Unlock()
	if ok {
		send(t, t.toConsole, map[string]string{"type": "ready", "shell": t.Shell, "hostname": t.Hostname})
	}
}

func noControl(r rune) rune {
	if r < 0x20 || r == 0x7f {
		return -1
	}
	return r
}
