// Package presence mantiene el WebSocket permanente de cada equipo inscrito
// (acceso desatendido): autentica al equipo con un desafío firmado con Ed25519,
// sabe quién está en línea y le manda órdenes de una lista fija.
//
// Protocolo (JSON de texto, ver docs/protocolo.md):
//
//	servidor → equipo  {"type":"challenge","nonce":"<base64url 32 bytes>"}
//	equipo → servidor  {"type":"auth","device_id":"<uuid>","sig":"<base64url 64 bytes>","user":"...","version":"..."}
//	servidor → equipo  {"type":"ok"}                       (o cierre 1008 si falla)
//	equipo → servidor  {"type":"status","user":"...","version":"..."}   (cuando cambia)
//	servidor → equipo  {"type":"connect", ...}             (ver app)
//	equipo → servidor  {"type":"connect_failed","session_id":"...","reason":"no_user|launch_failed"}
//	servidor → equipo  {"type":"update","version","sha256","sig","url","token"}  (el agente verifica la firma)
//	equipo → servidor  {"type":"update_failed","reason":"rejected|download|install"}
//	servidor → equipo  {"type":"sas"}                      (Ctrl+Alt+Supr, lo hace el servicio)
//	equipo → servidor  {"type":"uninstall"}                (se desinstala: el servidor lo revoca y cierra)
//	servidor → equipo  {"type":"brand","name":"...","icon_sha256":"..."}  (marca propia; al conectarse y al cambiar)
//	servidor → equipo  {"type":"move","server":"https://nuevo"}  (se conectó por un nombre viejo: mudarse)
//	servidor → equipo  {"type":"processes","req":n}        (pedido con respuesta, ver Request)
//	equipo → servidor  {"type":"processes_result","req":n,...}
//	servidor → equipo  {"type":"kill","req":n,"pid":p,"started":ms}
//	equipo → servidor  {"type":"kill_result","req":n,...}
//
// La firma cubre AuthMessage(host, nonce), así no sirve para otro servidor ni otro desafío.
package presence

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// ErrUnknownDevice indica un equipo inexistente o revocado.
var ErrUnknownDevice = errors.New("equipo desconocido o revocado")

// ErrOffline: el equipo no está en línea (o se desconectó antes de responder).
var ErrOffline = errors.New("el equipo no está en línea")

// Respuestas a pedidos (Request): el tipo de la respuesta según el del pedido. El
// contenido lo valida quien pidió; acá solo se entrega al que espera ese req.
var replyTypes = map[string]string{"processes": "processes_result", "kill": "kill_result",
	"inventory": "inventory_result", "services": "services_result", "service": "service_result"}

// Status es lo que el equipo reporta de sí mismo.
type Status struct {
	User    string // usuario con sesión en la consola de Windows ("" si no hay)
	Version string
}

// Backend conecta la presencia con la base de datos y la auditoría.
type Backend interface {
	// PublicKey devuelve la clave del equipo, o ErrUnknownDevice si no existe o está revocado.
	PublicKey(ctx context.Context, deviceID string) (ed25519.PublicKey, error)
	// Online se llama tras autenticar; Status, cuando el equipo reporta cambios.
	Online(ctx context.Context, deviceID, ip string, st Status)
	// Ready se llama justo después de mandar "ok": ya se le pueden mandar órdenes.
	Ready(ctx context.Context, deviceID string)
	Status(ctx context.Context, deviceID string, st Status)
	// ConnectFailed: el equipo no pudo abrir la sesión pedida (por ejemplo, nadie
	// inició sesión en Windows).
	ConnectFailed(ctx context.Context, deviceID, sessionID, reason string)
	// UpdateFailed: el equipo no pudo (o no quiso) instalar la actualización.
	UpdateFailed(ctx context.Context, deviceID, reason string)
	// Uninstalled: el equipo avisa que se está desinstalando (su clave deja de valer).
	Uninstalled(ctx context.Context, deviceID string)
	// Offline se llama al cerrar la conexión autenticada.
	Offline(ctx context.Context, deviceID string)
	// AuthFailed registra un intento fallido (para el límite por IP).
	AuthFailed(ctx context.Context, ip, reason string)
}

// Config son los tiempos y límites de la presencia.
type Config struct {
	Host         string        // host público, entra en la firma
	AuthTimeout  time.Duration // para responder el desafío
	PingInterval time.Duration
	PingTimeout  time.Duration
	MaxMessage   int64 // hasta autenticarse
	MaxReply     int64 // después: las respuestas (lista de procesos) son más grandes
}

// DefaultConfig devuelve valores razonables.
func DefaultConfig(host string) Config {
	return Config{Host: host, AuthTimeout: 10 * time.Second, PingInterval: 30 * time.Second,
		PingTimeout: 15 * time.Second, MaxMessage: 4096, MaxReply: 2 << 20}
}

// AuthMessage es lo que firma el equipo.
func AuthMessage(host, nonce string) []byte {
	return []byte("OpenConnect-device-auth-v1\n" + host + "\n" + nonce)
}

// Hub guarda la conexión de cada equipo en línea.
type Hub struct {
	cfg Config
	be  Backend
	log *slog.Logger

	mu     sync.Mutex
	conns  map[string]*conn
	closed bool
	reqSeq atomic.Uint64
}

type conn struct {
	host string // nombre del servidor por el que se conectó (entra en la firma)
	ws   *websocket.Conn
	out  chan []byte
	done chan struct{}
	once sync.Once

	pmu     sync.Mutex
	pending map[uint64]pendingReq // pedidos esperando respuesta
}

type pendingReq struct {
	reply string // tipo de respuesta esperado
	ch    chan []byte
}

func (c *conn) stop() { c.once.Do(func() { close(c.done) }) }

// New crea el hub.
func New(cfg Config, be Backend, log *slog.Logger) *Hub {
	return &Hub{cfg: cfg, be: be, log: log, conns: map[string]*conn{}}
}

// Online dice si el equipo tiene su conexión abierta.
func (h *Hub) Online(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.conns[id]
	return ok
}

// OnlineIDs devuelve los equipos en línea.
func (h *Hub) OnlineIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.conns))
	for id := range h.conns {
		ids = append(ids, id)
	}
	return ids
}

// HostOf devuelve el nombre del servidor por el que está conectado el equipo ("" si
// no está en línea).
func (h *Hub) HostOf(id string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.conns[id]; c != nil {
		return c.host
	}
	return ""
}

// Send manda un mensaje al equipo. Devuelve false si no está en línea o su cola está llena.
func (h *Hub) Send(id string, v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	h.mu.Lock()
	c := h.conns[id]
	h.mu.Unlock()
	if c == nil {
		return false
	}
	select {
	case c.out <- b:
		return true
	case <-c.done:
		return false
	default:
		return false
	}
}

// Request manda un pedido al equipo y espera su respuesta (el mensaje del tipo que
// corresponde, con el mismo "req"), hasta que venza ctx. msg no lleva "req": lo pone
// Request. Devuelve el mensaje crudo, sin validar, o ErrOffline si el equipo no está o
// se desconecta antes de responder.
func (h *Hub) Request(ctx context.Context, id string, msg map[string]any) ([]byte, error) {
	typ, _ := msg["type"].(string)
	reply, ok := replyTypes[typ]
	if !ok {
		return nil, errors.New("pedido desconocido: " + typ)
	}
	h.mu.Lock()
	c := h.conns[id]
	h.mu.Unlock()
	if c == nil {
		return nil, ErrOffline
	}
	req := h.reqSeq.Add(1)
	ch := make(chan []byte, 1)
	c.pmu.Lock()
	if c.pending == nil {
		c.pending = map[uint64]pendingReq{}
	}
	c.pending[req] = pendingReq{reply: reply, ch: ch}
	c.pmu.Unlock()
	defer func() {
		c.pmu.Lock()
		delete(c.pending, req)
		c.pmu.Unlock()
	}()
	out := make(map[string]any, len(msg)+1)
	for k, v := range msg {
		out[k] = v
	}
	out["req"] = req
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	select {
	case c.out <- b:
	case <-c.done:
		return nil, ErrOffline
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case r := <-ch:
		return r, nil
	case <-c.done:
		return nil, ErrOffline
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// deliver entrega una respuesta al pedido que la espera. Las que llegan tarde (el
// pedido ya venció) o sin pedido se descartan.
func (c *conn) deliver(typ string, req uint64, b []byte) {
	c.pmu.Lock()
	p, ok := c.pending[req]
	if ok && p.reply == typ {
		delete(c.pending, req)
	}
	c.pmu.Unlock()
	if ok && p.reply == typ {
		p.ch <- b // con lugar para una: nunca bloquea
	}
}

// Kick cierra la conexión del equipo (por ejemplo, al revocarlo).
func (h *Hub) Kick(id string) {
	h.mu.Lock()
	c := h.conns[id]
	h.mu.Unlock()
	if c != nil {
		_ = c.ws.Close(websocket.StatusPolicyViolation, "equipo revocado")
		c.stop()
	}
}

// Shutdown cierra todas las conexiones.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	h.closed = true
	all := make([]*conn, 0, len(h.conns))
	for _, c := range h.conns {
		all = append(all, c)
	}
	h.mu.Unlock()
	for _, c := range all {
		_ = c.ws.Close(websocket.StatusGoingAway, "el servidor se reinicia")
		c.stop()
	}
}

type inMsg struct {
	Type     string `json:"type"`
	DeviceID string `json:"device_id,omitempty"`
	Sig      string `json:"sig,omitempty"`
	User     string `json:"user"`
	Version  string `json:"version"`
	// connect_failed
	SessionID string `json:"session_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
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

// Serve atiende un WebSocket de equipo ya aceptado, hasta que se cierre. host es el
// nombre del servidor por el que entró ("" = el de la configuración).
func (h *Hub) Serve(ctx context.Context, ws *websocket.Conn, ip, host string) error {
	ws.SetReadLimit(h.cfg.MaxMessage)
	if host == "" {
		host = h.cfg.Host
	}
	id, st, err := h.authenticate(ctx, ws, ip, host)
	if err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "no autorizado")
		return err
	}

	c := &conn{host: host, ws: ws, out: make(chan []byte, 8), done: make(chan struct{})}
	// Ya autenticado: se aceptan respuestas grandes (la lista de procesos).
	if h.cfg.MaxReply > h.cfg.MaxMessage {
		ws.SetReadLimit(h.cfg.MaxReply)
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = ws.Close(websocket.StatusGoingAway, "el servidor se reinicia")
		return errors.New("hub cerrado")
	}
	old := h.conns[id]
	h.conns[id] = c
	h.mu.Unlock()
	if old != nil {
		// Una sola conexión por equipo: la nueva reemplaza a la vieja.
		_ = old.ws.Close(websocket.StatusPolicyViolation, "reemplazada por otra conexión")
		old.stop()
	}
	h.be.Online(ctx, id, ip, st)
	if h.log != nil {
		h.log.Info("equipo en línea", "device_id", id)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.done:
		case <-ctx.Done():
		}
		cancel()
	}()
	go h.writeLoop(ctx, c)
	c.out <- []byte(`{"type":"ok"}`)
	h.be.Ready(ctx, id)

	err = h.readLoop(ctx, id, c)
	c.stop()
	_ = ws.Close(websocket.StatusNormalClosure, "")

	h.mu.Lock()
	still := h.conns[id] == c
	if still {
		delete(h.conns, id)
	}
	h.mu.Unlock()
	if still {
		// Con un contexto propio: el de la petición ya puede estar cancelado.
		bctx, bcancel := context.WithTimeout(context.Background(), 5*time.Second)
		h.be.Offline(bctx, id)
		bcancel()
		if h.log != nil {
			h.log.Info("equipo desconectado", "device_id", id)
		}
	}
	return err
}

func (h *Hub) authenticate(ctx context.Context, ws *websocket.Conn, ip, host string) (string, Status, error) {
	actx, cancel := context.WithTimeout(ctx, h.cfg.AuthTimeout)
	defer cancel()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", Status{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	ch, _ := json.Marshal(map[string]string{"type": "challenge", "nonce": nonce})
	if err := ws.Write(actx, websocket.MessageText, ch); err != nil {
		return "", Status{}, err
	}
	typ, b, err := ws.Read(actx)
	if err != nil {
		h.be.AuthFailed(ctx, ip, "timeout")
		return "", Status{}, err
	}
	var m inMsg
	if typ != websocket.MessageText || strictUnmarshal(b, &m) != nil || m.Type != "auth" {
		h.be.AuthFailed(ctx, ip, "format")
		return "", Status{}, errors.New("respuesta al desafío mal formada")
	}
	st := Status{User: m.User, Version: m.Version}
	if !validStatus(st) {
		h.be.AuthFailed(ctx, ip, "format")
		return "", Status{}, errors.New("estado inválido")
	}
	sig, err := base64.RawURLEncoding.DecodeString(m.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		h.be.AuthFailed(ctx, ip, "format")
		return "", Status{}, errors.New("firma mal formada")
	}
	pk, err := h.be.PublicKey(ctx, m.DeviceID)
	if err != nil {
		h.be.AuthFailed(ctx, ip, "unknown_device")
		return "", Status{}, err
	}
	if !ed25519.Verify(pk, AuthMessage(host, nonce), sig) {
		h.be.AuthFailed(ctx, ip, "bad_signature")
		return "", Status{}, errors.New("firma inválida")
	}
	return m.DeviceID, st, nil
}

func (h *Hub) writeLoop(ctx context.Context, c *conn) {
	t := time.NewTicker(h.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.out:
			wctx, cancel := context.WithTimeout(ctx, h.cfg.PingTimeout)
			err := c.ws.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.stop()
				return
			}
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, h.cfg.PingTimeout)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				c.stop()
				return
			}
		}
	}
}

func (h *Hub) readLoop(ctx context.Context, id string, c *conn) error {
	for {
		typ, b, err := c.ws.Read(ctx)
		if err != nil {
			return err
		}
		if typ == websocket.MessageText {
			if rt, req, ok := replyOf(b); ok {
				c.deliver(rt, req, b)
				continue
			}
		}
		if int64(len(b)) > h.cfg.MaxMessage {
			return errors.New("mensaje del equipo demasiado grande")
		}
		var m inMsg
		if typ != websocket.MessageText || strictUnmarshal(b, &m) != nil || m.DeviceID != "" || m.Sig != "" {
			return errors.New("mensaje del equipo inválido")
		}
		if m.Type == "connect_failed" {
			if m.SessionID == "" || len(m.SessionID) > 36 || (m.Reason != "no_user" && m.Reason != "launch_failed") {
				return errors.New("connect_failed inválido")
			}
			h.be.ConnectFailed(ctx, id, m.SessionID, m.Reason)
			continue
		}
		if m.Type == "update_failed" {
			if m.SessionID != "" || (m.Reason != "rejected" && m.Reason != "download" && m.Reason != "install") {
				return errors.New("update_failed inválido")
			}
			h.be.UpdateFailed(ctx, id, m.Reason)
			continue
		}
		if m.Type == "uninstall" {
			if m.SessionID != "" || m.Reason != "" {
				return errors.New("uninstall inválido")
			}
			h.be.Uninstalled(ctx, id)
			return nil
		}
		if m.Type != "status" || m.SessionID != "" || m.Reason != "" {
			return errors.New("mensaje del equipo inválido")
		}
		st := Status{User: m.User, Version: m.Version}
		if !validStatus(st) {
			return errors.New("estado inválido")
		}
		h.be.Status(ctx, id, st)
	}
}

// replyOf reconoce una respuesta a un pedido: su tipo y su req (mayor que 0).
func replyOf(b []byte) (string, uint64, bool) {
	var m struct {
		Type string `json:"type"`
		Req  uint64 `json:"req"`
	}
	if json.Unmarshal(b, &m) != nil || m.Req == 0 {
		return "", 0, false
	}
	for _, rt := range replyTypes {
		if m.Type == rt {
			return rt, m.Req, true
		}
	}
	return "", 0, false
}

func validStatus(st Status) bool {
	if len(st.Version) > 32 || len(st.User) > 4*104 {
		return false
	}
	for _, r := range st.Version {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '+') {
			return false
		}
	}
	return true
}
