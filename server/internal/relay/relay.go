// Package relay une, en memoria, el agente y la consola de cada sesión.
//
// Reglas:
//   - Un agente y una consola por sesión.
//   - Estados: agent_connected → consented → active → ended.
//   - Compuerta de consentimiento del lado del servidor: antes de `consented`, el
//     video del agente y la entrada de la consola se descartan.
//   - Video: frames binarios opacos (JPEG). Contrapresión: hacia la consola solo se
//     guarda el último cuadro (los viejos se descartan).
//   - Control: frames de texto JSON con esquema validado y tamaño máximo. Nunca se
//     descartan: si la cola se llena, la sesión se corta.
//   - Ping cada PingInterval; si un lado no da señales en ReadTimeout, se corta.
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Estados del hub.
const (
	StateWaiting        = "waiting" // la consola espera al agente
	StateAgentConnected = "agent_connected"
	StateConsented      = "consented"
	StateActive         = "active"
	StateEnded          = "ended"
)

// Motivos de fin.
const (
	ReasonOperator          = "operator"
	ReasonAgentEnded        = "agent_ended"
	ReasonAgentDisconnected = "agent_disconnected"
	ReasonConsentDenied     = "consent_denied"
	ReasonSlowPeer          = "slow_peer"
	ReasonProtocol          = "protocol_error"
	ReasonTimeout           = "timeout"
	ReasonShutdown          = "server_shutdown"
)

// Events conecta el relay con la persistencia y la auditoría. Los métodos que
// devuelven error pueden rechazar la transición (por ejemplo, si la sesión ya terminó
// en la base de datos).
type Events interface {
	AgentConnected(ctx context.Context, sessionID string) error
	Consented(ctx context.Context, sessionID string) error
	ConsentDenied(ctx context.Context, sessionID string)
	Activated(ctx context.Context, sessionID string) error
	ConsoleAttached(ctx context.Context, sessionID string, operatorID int64, operator string)
	ConsoleDetached(ctx context.Context, sessionID string, operatorID int64, operator string)
	Ended(ctx context.Context, sessionID, reason, by string)
	// FileEvent audita una transferencia de archivos (nunca su contenido).
	FileEvent(ctx context.Context, sessionID string, operatorID int64, operator, typ string, meta map[string]any)
}

// Config ajusta tiempos y límites.
type Config struct {
	PingInterval    time.Duration
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	MaxVideoBytes   int
	MaxControlBytes int
	ControlQueue    int
}

// DefaultConfig son los valores del plan.
func DefaultConfig() Config {
	return Config{
		PingInterval: 20 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 10 * time.Second,
		MaxVideoBytes: 4 << 20, MaxControlBytes: 4 << 10, ControlQueue: 256,
	}
}

// ErrBusy indica que el lado ya está conectado.
var ErrBusy = errors.New("ya hay una conexión para este lado de la sesión")

// ErrEnded indica que la sesión terminó.
var ErrEnded = errors.New("la sesión terminó")

// Relay administra los hubs de las sesiones activas.
type Relay struct {
	cfg Config
	ev  Events
	log *slog.Logger

	mu   sync.Mutex
	hubs map[string]*hub
}

// New crea un relay.
func New(cfg Config, ev Events, log *slog.Logger) *Relay {
	return &Relay{cfg: cfg, ev: ev, log: log, hubs: map[string]*hub{}}
}

type hub struct {
	id string
	r  *Relay

	mu        sync.Mutex
	state     string
	agent     *peer
	console   *peer
	ended     bool
	transfers map[uint32]*transfer
	// Último operador conectado (para auditar transferencias que terminan sin consola).
	opID int64
	op   string
	// Portapapeles: ráfaga máxima por sentido.
	clipToDevice, clipFromDevice clipRate
	// viewOnly: el cliente aceptó «solo ver» (app de Android): la entrada se descarta.
	viewOnly bool
}

type peer struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	ctrl   chan []byte
	// data lleva los bloques de archivo y los mensajes fs_* en el mismo orden en
	// que llegaron (un fs_upload_done no puede adelantarse al último bloque).
	data   chan dataFrame
	signal chan struct{} // hay un cuadro nuevo
	fmu    sync.Mutex
	frame  []byte
	seen   atomic.Int64 // unix nanos de la última señal de vida
	// Para consolas: quién es el operador.
	opID int64
	op   string // usuario (auditoría)
	name string // nombre para mostrar (lo ve el cliente en la barra)
}

func consoleName(p *peer) string {
	if p == nil {
		return ""
	}
	return p.name
}

func newPeer(conn *websocket.Conn, queue int) *peer {
	ctx, cancel := context.WithCancel(context.Background())
	p := &peer{conn: conn, ctx: ctx, cancel: cancel, ctrl: make(chan []byte, queue),
		data: make(chan dataFrame, fileQueue), signal: make(chan struct{}, 1)}
	p.touch()
	return p
}

func (p *peer) touch() { p.seen.Store(time.Now().UnixNano()) }

// send encola un mensaje de control. Devuelve false si la cola está llena.
func (p *peer) send(msg []byte) bool {
	select {
	case p.ctrl <- msg:
		return true
	default:
		return false
	}
}

// sendData encola un frame de archivo. Con la ventana de 4 MiB la cola nunca
// debería llenarse; si se llena, el que envía no respetó el control de flujo.
func (p *peer) sendData(typ websocket.MessageType, b []byte) bool {
	select {
	case p.data <- dataFrame{typ, b}:
		return true
	default:
		return false
	}
}

// setFrame reemplaza el cuadro pendiente: gana el último.
func (p *peer) setFrame(b []byte) {
	p.fmu.Lock()
	p.frame = b
	p.fmu.Unlock()
	select {
	case p.signal <- struct{}{}:
	default:
	}
}

func (p *peer) takeFrame() []byte {
	p.fmu.Lock()
	defer p.fmu.Unlock()
	b := p.frame
	p.frame = nil
	return b
}

func (r *Relay) getHub(id string) *hub {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.hubs[id]
	if !ok {
		h = &hub{id: id, r: r, state: StateWaiting, transfers: map[uint32]*transfer{}}
		r.hubs[id] = h
	}
	return h
}

func (r *Relay) dropHubIfIdle(h *hub) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h.mu.Lock()
	idle := h.agent == nil && h.console == nil
	h.mu.Unlock()
	if idle && r.hubs[h.id] == h {
		delete(r.hubs, h.id)
	}
}

// Live indica si la sesión tiene un hub en memoria.
func (r *Relay) Live(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.hubs[id]
	return ok
}

// End termina una sesión viva. Devuelve false si no estaba en memoria.
func (r *Relay) End(id, reason, by string) bool {
	r.mu.Lock()
	h, ok := r.hubs[id]
	r.mu.Unlock()
	if !ok {
		return false
	}
	h.end(reason, by)
	return true
}

// Shutdown termina todas las sesiones (apagado del servidor).
func (r *Relay) Shutdown() {
	r.mu.Lock()
	hubs := make([]*hub, 0, len(r.hubs))
	for _, h := range r.hubs {
		hubs = append(hubs, h)
	}
	r.mu.Unlock()
	for _, h := range hubs {
		h.end(ReasonShutdown, "system")
	}
}

// ---------- Mensajes ----------

type stateMsg struct {
	Type    string `json:"type"` // "state"
	State   string `json:"state"`
	Agent   *bool  `json:"agent,omitempty"`
	Console *bool  `json:"console,omitempty"`
	// Operator es el nombre del técnico conectado (solo hacia el agente).
	Operator string `json:"operator,omitempty"`
	// ViewOnly: el cliente aceptó solo ver (hacia la consola).
	ViewOnly bool `json:"view_only,omitempty"`
}

type endedMsg struct {
	Type   string `json:"type"` // "ended"
	Reason string `json:"reason"`
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func boolp(b bool) *bool { return &b }

// ---------- Ciclo de vida ----------

// ServeAgent atiende al agente hasta que se desconecta o termina la sesión.
// La conexión ya fue autenticada (token WS de un solo uso).
func (r *Relay) ServeAgent(conn *websocket.Conn, sessionID string) error {
	conn.SetReadLimit(int64(r.cfg.MaxVideoBytes))
	h := r.getHub(sessionID)
	p := newPeer(conn, r.cfg.ControlQueue)

	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		conn.Close(websocket.StatusPolicyViolation, "sesión terminada")
		return ErrEnded
	}
	if h.agent != nil || h.state != StateWaiting {
		h.mu.Unlock()
		conn.Close(websocket.StatusPolicyViolation, "agente ya conectado")
		return ErrBusy
	}
	h.agent = p
	h.mu.Unlock()

	if err := r.ev.AgentConnected(p.ctx, sessionID); err != nil {
		r.log.Warn("agente rechazado", "session_id", sessionID, "err", err)
		h.mu.Lock()
		h.agent = nil
		h.mu.Unlock()
		r.dropHubIfIdle(h)
		conn.Close(websocket.StatusPolicyViolation, "sesión no válida")
		return err
	}

	h.mu.Lock()
	h.state = StateAgentConnected
	console := h.console
	h.mu.Unlock()
	if console != nil {
		h.sendTo(console, stateMsg{Type: "state", State: StateAgentConnected, Agent: boolp(true)})
	}
	h.sendTo(p, stateMsg{Type: "state", State: StateAgentConnected, Console: boolp(console != nil), Operator: consoleName(console)})

	go r.writeLoop(h, p)
	go r.keepalive(h, p, true)
	err := r.readAgent(h, p)
	// Cualquier salida del lector del agente termina la sesión (su ticket ya se gastó).
	reason := ReasonAgentDisconnected
	var re *readErr
	if errors.As(err, &re) {
		reason = re.reason
	}
	h.end(reason, "agent")
	return nil
}

// ServeConsole atiende a la consola del operador. Una desconexión de la consola no
// termina la sesión: el operador puede volver a abrir el visor.
func (r *Relay) ServeConsole(conn *websocket.Conn, sessionID string, operatorID int64, operator, displayName string) error {
	// La consola envía control (<= MaxControlBytes, se comprueba al leer) y
	// bloques de archivo.
	conn.SetReadLimit(int64(max(r.cfg.MaxControlBytes, FileHeader+MaxFileChunk)))
	h := r.getHub(sessionID)
	p := newPeer(conn, r.cfg.ControlQueue)
	p.opID, p.op, p.name = operatorID, operator, displayName

	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		conn.Close(websocket.StatusPolicyViolation, "sesión terminada")
		return ErrEnded
	}
	if h.console != nil {
		h.mu.Unlock()
		conn.Close(websocket.StatusPolicyViolation, "ya hay una consola conectada")
		return ErrBusy
	}
	h.console = p
	h.opID, h.op = operatorID, operator
	state := h.state
	agent := h.agent
	viewOnly := h.viewOnly
	h.mu.Unlock()

	r.ev.ConsoleAttached(p.ctx, sessionID, operatorID, operator)
	h.sendTo(p, stateMsg{Type: "state", State: state, Agent: boolp(agent != nil), ViewOnly: viewOnly})
	if agent != nil {
		h.sendTo(agent, stateMsg{Type: "state", State: state, Console: boolp(true), Operator: displayName})
	}
	h.maybeActivate()

	go r.writeLoop(h, p)
	go r.keepalive(h, p, false)
	_ = r.readConsole(h, p)

	p.cancel()
	h.mu.Lock()
	if h.console == p {
		h.console = nil
	}
	ended := h.ended
	agent = h.agent
	state = h.state
	h.mu.Unlock()
	r.ev.ConsoleDetached(context.Background(), sessionID, operatorID, operator)
	if !ended && agent != nil {
		h.sendTo(agent, stateMsg{Type: "state", State: state, Console: boolp(false)})
	}
	_ = conn.CloseNow()
	r.dropHubIfIdle(h)
	return nil
}

// maybeActivate pasa a `active` cuando hay consentimiento y consola.
func (h *hub) maybeActivate() {
	h.mu.Lock()
	if h.state != StateConsented || h.console == nil || h.ended {
		h.mu.Unlock()
		return
	}
	h.state = StateActive
	console, agent := h.console, h.agent
	h.mu.Unlock()
	if err := h.r.ev.Activated(context.Background(), h.id); err != nil {
		h.r.log.Error("activar sesión", "session_id", h.id, "err", err)
	}
	msg := stateMsg{Type: "state", State: StateActive}
	h.sendTo(console, msg)
	h.sendTo(agent, msg)
}

// sendTo encola un mensaje de control; si la cola está llena, corta la sesión.
func (h *hub) sendTo(p *peer, v any) {
	if p == nil {
		return
	}
	if !p.send(mustJSON(v)) {
		go h.end(ReasonSlowPeer, "system")
	}
}

// end termina la sesión una sola vez: avisa a ambos lados, cierra y persiste.
func (h *hub) end(reason, by string) {
	h.mu.Lock()
	if h.ended {
		h.mu.Unlock()
		return
	}
	h.ended = true
	prev := h.state
	h.state = StateEnded
	agent, console := h.agent, h.console
	open := h.transfers
	h.transfers = map[uint32]*transfer{}
	opID, op := h.opID, h.op
	h.mu.Unlock()

	for _, t := range open {
		meta := t.meta()
		meta["error"] = "la sesión terminó"
		h.r.ev.FileEvent(context.Background(), h.id, opID, op, "file_transfer_failed", meta)
	}

	// Si solo había una consola esperando y el servidor se apaga, el código sigue
	// siendo válido: no se termina la sesión en la base de datos.
	if !(prev == StateWaiting && reason == ReasonShutdown) {
		h.r.ev.Ended(context.Background(), h.id, reason, by)
	}
	msg := mustJSON(endedMsg{Type: "ended", Reason: reason})
	for _, p := range []*peer{agent, console} {
		if p == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = p.conn.Write(ctx, websocket.MessageText, msg)
		cancel()
		p.cancel()
		go p.conn.Close(websocket.StatusNormalClosure, reason)
	}
	h.r.mu.Lock()
	if h.r.hubs[h.id] == h {
		delete(h.r.hubs, h.id)
	}
	h.r.mu.Unlock()
}

// writeLoop escribe primero los mensajes de control y después el último cuadro.
func (r *Relay) writeLoop(h *hub, p *peer) {
	write := func(typ websocket.MessageType, b []byte) bool {
		ctx, cancel := context.WithTimeout(p.ctx, r.cfg.WriteTimeout)
		defer cancel()
		if err := p.conn.Write(ctx, typ, b); err != nil {
			p.cancel()
			_ = p.conn.CloseNow()
			return false
		}
		return true
	}
	for {
		select {
		case <-p.ctx.Done():
			return
		case m := <-p.ctrl:
			if !write(websocket.MessageText, m) {
				return
			}
		case d := <-p.data:
			// Antes de cada bloque de archivo, el control de sesión pendiente.
			for len(p.ctrl) > 0 {
				if !write(websocket.MessageText, <-p.ctrl) {
					return
				}
			}
			if !write(d.typ, d.b) {
				return
			}
		case <-p.signal:
			// Vaciar el control pendiente antes de enviar video.
		drain:
			for {
				select {
				case m := <-p.ctrl:
					if !write(websocket.MessageText, m) {
						return
					}
				default:
					break drain
				}
			}
			if f := p.takeFrame(); f != nil {
				if !write(websocket.MessageBinary, f) {
					return
				}
			}
		}
	}
}

// keepalive envía pings y corta si el lado no da señales en ReadTimeout.
func (r *Relay) keepalive(h *hub, p *peer, isAgent bool) {
	t := time.NewTicker(r.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(p.ctx, r.cfg.PingInterval)
		if err := p.conn.Ping(ctx); err == nil {
			p.touch()
		}
		cancel()
		if time.Since(time.Unix(0, p.seen.Load())) > r.cfg.ReadTimeout {
			if isAgent {
				h.end(ReasonTimeout, "system")
			} else {
				p.cancel()
				_ = p.conn.CloseNow()
			}
			return
		}
	}
}

type readErr struct {
	reason string
	err    error
}

func (e *readErr) Error() string { return e.reason + ": " + e.err.Error() }

// ---------- Agente ----------

type agentMsg struct {
	Type    string `json:"type"`
	Granted *bool  `json:"granted,omitempty"` // consent
	// ViewOnly (consent, app de Android): el cliente aceptó solo ver.
	ViewOnly *bool  `json:"view_only,omitempty"`
	Width    int    `json:"width,omitempty"`  // screen
	Height   int    `json:"height,omitempty"` // screen
	Reason   string `json:"reason,omitempty"` // end
}

type screenMsg struct {
	Type   string `json:"type"` // "screen"
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func (r *Relay) readAgent(h *hub, p *peer) error {
	for {
		typ, data, err := p.conn.Read(p.ctx)
		if err != nil {
			if websocket.CloseStatus(err) == websocket.StatusMessageTooBig {
				return &readErr{ReasonProtocol, err}
			}
			return err
		}
		p.touch()
		h.mu.Lock()
		state, console := h.state, h.console
		h.mu.Unlock()

		allowed := state == StateConsented || state == StateActive
		if typ == websocket.MessageBinary {
			if len(data) == 0 {
				return &readErr{ReasonProtocol, errors.New("frame vacío")}
			}
			switch data[0] {
			case ChanVideo:
				// Compuerta de consentimiento: sin consentimiento, el video se descarta.
				if allowed && console != nil {
					console.setFrame(data)
				}
			case ChanFile:
				if !allowed {
					return &readErr{ReasonProtocol, errors.New("archivo antes del consentimiento")}
				}
				if err := h.forwardChunk(data, false); err != nil {
					return &readErr{ReasonSlowPeer, err}
				}
			default:
				return &readErr{ReasonProtocol, errors.New("canal binario desconocido")}
			}
			continue
		}
		mtype := peekType(data)
		if isClipboard(mtype) {
			m, err := decodeClipboard(data, false)
			if err != nil {
				return &readErr{ReasonProtocol, err}
			}
			if !allowed {
				return &readErr{ReasonProtocol, errors.New("portapapeles antes del consentimiento")}
			}
			h.clipboardFromAgent(m)
			continue
		}
		if strings.HasPrefix(mtype, "fs_") {
			limit := r.cfg.MaxControlBytes
			if mtype == "fs_list_result" {
				limit = MaxListBytes
			}
			if len(data) > limit {
				return &readErr{ReasonProtocol, errors.New("mensaje de archivos demasiado grande")}
			}
			msg, err := decodeAgentFS(mtype, data)
			if err != nil {
				return &readErr{ReasonProtocol, err}
			}
			if !allowed {
				return &readErr{ReasonProtocol, errors.New("archivos antes del consentimiento")}
			}
			h.fromAgentFS(msg)
			continue
		}
		if len(data) > r.cfg.MaxControlBytes {
			return &readErr{ReasonProtocol, errors.New("mensaje de control demasiado grande")}
		}
		if mtype == "screens" {
			m, err := decodeScreens(data)
			if err != nil {
				return &readErr{ReasonProtocol, err}
			}
			if !allowed {
				return &readErr{ReasonProtocol, errors.New("pantallas antes del consentimiento")}
			}
			h.sendTo(console, m) // se re-serializa: solo viajan campos validados
			continue
		}
		var m agentMsg
		if err := strictUnmarshal(data, &m); err != nil {
			return &readErr{ReasonProtocol, err}
		}
		switch m.Type {
		case "consent":
			if m.Granted == nil || state != StateAgentConnected {
				return &readErr{ReasonProtocol, errors.New("consentimiento fuera de lugar")}
			}
			if !*m.Granted {
				r.ev.ConsentDenied(p.ctx, h.id)
				return &readErr{ReasonConsentDenied, errors.New("consentimiento denegado")}
			}
			if err := r.ev.Consented(p.ctx, h.id); err != nil {
				return &readErr{ReasonProtocol, err}
			}
			viewOnly := m.ViewOnly != nil && *m.ViewOnly
			h.mu.Lock()
			h.state = StateConsented
			h.viewOnly = viewOnly
			console = h.console
			h.mu.Unlock()
			msg := stateMsg{Type: "state", State: StateConsented}
			h.sendTo(console, stateMsg{Type: "state", State: StateConsented, ViewOnly: viewOnly})
			h.sendTo(p, msg)
			h.maybeActivate()
		case "screen":
			if m.Width <= 0 || m.Height <= 0 || m.Width > 16384 || m.Height > 16384 {
				return &readErr{ReasonProtocol, errors.New("pantalla inválida")}
			}
			if state == StateConsented || state == StateActive {
				h.sendTo(console, screenMsg{Type: "screen", Width: m.Width, Height: m.Height})
			}
		case "end":
			return &readErr{ReasonAgentEnded, errors.New("el usuario cortó")}
		default:
			return &readErr{ReasonProtocol, errors.New("tipo de mensaje desconocido")}
		}
	}
}

// ---------- Consola ----------

// Input es un evento de mouse o teclado con coordenadas normalizadas 0..1.
type Input struct {
	Type   string   `json:"type"` // "input"
	Kind   string   `json:"kind"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Button *int     `json:"button,omitempty"`
	DX     *float64 `json:"dx,omitempty"`
	DY     *float64 `json:"dy,omitempty"`
	Code   string   `json:"code,omitempty"`
	Key    string   `json:"key,omitempty"`
}

// Validate comprueba el esquema de cada tipo de entrada.
func (in *Input) Validate() error {
	unit := func(v *float64) bool { return v != nil && *v >= 0 && *v <= 1 }
	switch in.Kind {
	case "mousemove":
		if !unit(in.X) || !unit(in.Y) || in.Button != nil || in.Code != "" || in.Key != "" {
			return errors.New("mousemove inválido")
		}
	case "mousedown", "mouseup":
		if !unit(in.X) || !unit(in.Y) || in.Button == nil || *in.Button < 0 || *in.Button > 2 || in.Code != "" || in.Key != "" {
			return errors.New("clic inválido")
		}
	case "wheel":
		ok := func(v *float64) bool { return v == nil || (*v >= -10000 && *v <= 10000) }
		if (in.DX == nil && in.DY == nil) || !ok(in.DX) || !ok(in.DY) || in.Code != "" || in.Key != "" {
			return errors.New("rueda inválida")
		}
		if (in.X != nil && !unit(in.X)) || (in.Y != nil && !unit(in.Y)) {
			return errors.New("rueda inválida")
		}
	case "nav":
		// Botones de Android: Atrás, Inicio y Recientes.
		if in.Code != "back" && in.Code != "home" && in.Code != "recents" || in.X != nil || in.Y != nil ||
			in.Button != nil || in.Key != "" || in.DX != nil || in.DY != nil {
			return errors.New("navegación inválida")
		}
	case "keydown", "keyup":
		if in.Code == "" || len(in.Code) > 32 || in.Key == "" || len([]rune(in.Key)) > 32 || in.X != nil || in.Y != nil {
			return errors.New("tecla inválida")
		}
		for _, c := range in.Code {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return errors.New("code inválido")
			}
		}
	default:
		return errors.New("tipo de entrada desconocido")
	}
	return nil
}

func (r *Relay) readConsole(h *hub, p *peer) error {
	for {
		typ, data, err := p.conn.Read(p.ctx)
		if err != nil {
			return err
		}
		p.touch()
		h.mu.Lock()
		allowed := h.state == StateConsented || h.state == StateActive
		h.mu.Unlock()
		if typ != websocket.MessageText {
			if len(data) == 0 || data[0] != ChanFile {
				p.conn.Close(websocket.StatusUnsupportedData, "binario no permitido")
				return errors.New("binario desde la consola")
			}
			if !allowed {
				continue
			}
			if err := h.forwardChunk(data, true); err != nil {
				p.conn.Close(websocket.StatusPolicyViolation, err.Error())
				return err
			}
			continue
		}
		if isClipboard(peekType(data)) {
			m, err := decodeClipboard(data, true)
			if err != nil {
				p.conn.Close(websocket.StatusPolicyViolation, "portapapeles inválido")
				return err
			}
			// Compuerta de consentimiento: sin consentimiento, se descarta.
			if allowed {
				h.clipboardFromConsole(p, m)
			}
			continue
		}
		if len(data) > r.cfg.MaxControlBytes {
			p.conn.Close(websocket.StatusMessageTooBig, "mensaje demasiado grande")
			return errors.New("mensaje de control demasiado grande")
		}
		if peekType(data) == "select_screen" {
			m, err := decodeSelectScreen(data)
			if err != nil {
				p.conn.Close(websocket.StatusPolicyViolation, "mensaje inválido")
				return err
			}
			if allowed {
				h.mu.Lock()
				agent := h.agent
				h.mu.Unlock()
				h.sendTo(agent, m)
			}
			continue
		}
		if mtype := peekType(data); strings.HasPrefix(mtype, "fs_") {
			msg, err := decodeConsoleFS(mtype, data)
			if err != nil {
				p.conn.Close(websocket.StatusPolicyViolation, "mensaje inválido")
				return err
			}
			// Compuerta de consentimiento: sin consentimiento no hay archivos.
			if allowed {
				h.fromConsoleFS(p, msg)
			}
			continue
		}
		var m Input // "input" o "end" (sin más campos)
		if err := strictUnmarshal(data, &m); err != nil {
			p.conn.Close(websocket.StatusPolicyViolation, "mensaje inválido")
			return err
		}
		switch m.Type {
		case "end":
			h.end(ReasonOperator, "operator:"+p.op)
			return nil
		case "input":
			if err := m.Validate(); err != nil {
				p.conn.Close(websocket.StatusPolicyViolation, "entrada inválida")
				return err
			}
			h.mu.Lock()
			state, agent, viewOnly := h.state, h.agent, h.viewOnly
			h.mu.Unlock()
			// Compuerta de consentimiento: sin consentimiento, la entrada se descarta.
			// Tampoco pasa si el cliente aceptó solo ver.
			if (state != StateConsented && state != StateActive) || viewOnly {
				continue
			}
			h.sendTo(agent, m) // se re-serializa: solo viajan campos validados
		default:
			p.conn.Close(websocket.StatusPolicyViolation, "tipo desconocido")
			return errors.New("tipo de mensaje desconocido")
		}
	}
}

func strictUnmarshal(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("JSON inválido")
	}
	if dec.More() {
		return errors.New("JSON inválido")
	}
	return nil
}
